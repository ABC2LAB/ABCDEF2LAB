#!/usr/bin/env python3
"""#1111 확인(12/4 사용자): IDOR prove_goal 거절 수·사유, 교차 계정 짝(엔진 규칙 idorCrossAccountRequests와 같은 계산)과
그 짝이 메뉴·페이지 번호 같은 거짓 짝으로 보이는지, E② 처리 지연(Host 저널 intent → result).
값은 내지 않는다: 경로는 숫자 → {n}, 긴 값 → {v} 로 바꾼 틀만, 계정은 이름표만.
사용: python3 -I idor_pairs.py <회차 폴더> <task 번호>"""
import collections
import datetime
import glob
import json
import os
import re
import statistics
import sys

O, TASK = sys.argv[1], int(sys.argv[2])
out = {}

REFUSALS = {
    "no_cross_account": "prove_goal refused for the IDOR goal: this run's E2 request records show no cross-account object request",
    "records_unavailable": "prove_goal refused for the IDOR goal: this run's E2 request records could not be read",
}


def unescape(s):
    # 모델 입력 기록 안의 도구 결과는 JSON 문자열이 몇 겹 이스케이프되어 있다.
    for _ in range(4):
        s = s.replace('\\\\', '\\').replace('\\"', '"')
    return s


def field(chunk, name, kind="str"):
    if kind == "str":
        m = re.search(r'"%s"\s*:\s*"([^"]*)"' % name, chunk)
        return m.group(1) if m else None
    if kind == "int":
        m = re.search(r'"%s"\s*:\s*(\d+)' % name, chunk)
        return int(m.group(1)) if m else None
    if kind == "list":
        m = re.search(r'"%s"\s*:\s*\[([^\]]*)\]' % name, chunk)
        return re.findall(r'"([^"]+)"', m.group(1)) if m else []
    if kind == "bool":
        m = re.search(r'"%s"\s*:\s*(true|false)' % name, chunk)
        return (m.group(1) == "true") if m else None


def template(path):
    path = (path or "").split("?")[0]
    segs = []
    for s in path.split("/"):
        if not s:
            continue
        if s.isdigit():
            segs.append("{n}" if int(s) > 20 else "{small:%s}" % s)
        elif re.fullmatch(r"[A-Za-z_\-]{1,24}", s):
            segs.append(s)
        else:
            segs.append("{v}")
    return "/" + "/".join(segs)


# 거절은 prove_goal 도구 결과 하나에 한 번이다. 같은 결과가 뒤 요청의 대화 기록에 반복해 실리므로(12/5 사용자 지적: NodeGoat 54 → 실제 8)
# 문구 앞쪽 가장 가까운 tool_use_id로 한 번씩만 센다.
refused_ids = collections.defaultdict(set)
obs = {}
for line in open(os.path.join(O, "llm_records.jsonl"), encoding="utf-8"):
    d = json.loads(line)
    body = unescape(d.get("request_body") or "")
    for k, text in REFUSALS.items():
        for m in re.finditer(re.escape(text), body):
            ids = re.findall(r'"tool_use_id"\s*:\s*"([^"]+)"', body[max(0, m.start() - 1500):m.start()])
            refused_ids[k].add(ids[-1] if ids else "unlinked:%d" % m.start())
    for m in re.finditer(r'"request_url_digest"', body):
        # 관찰 하나 = 앞쪽 가장 가까운 "attempt_ref"부터 이 칸 뒤 첫 '}'까지(관찰 안에 다른 객체가 있어 중괄호로 못 자름)
        i = m.start()
        j = body.rfind('"attempt_ref"', max(0, i - 4000), i)
        k = body.find("}", i)
        if j < 0 or k < 0:
            continue
        c = body[j:k + 1]
        key = (field(c, "attempt_ref"), field(c, "call_ref"), field(c, "sequence", "int"))
        obs[key] = {
            "method": field(c, "method"),
            "path": template(field(c, "request_path")),
            "url": field(c, "request_url_digest"),
            "account": field(c, "request_account_ref"),
            "refs": field(c, "url_value_account_refs", "list"),
            "status": field(c, "status_code", "int"),
            "fwd": field(c, "forward_attempted", "bool"),
            "complete": field(c, "response_complete", "bool"),
            "login": '"login_attempt"' in c,
            "raw_path": (field(c, "request_path") or "").split("?")[0],
        }
out["prove_goal_refused"] = {k: len(v) for k, v in refused_ids.items()}
out["prove_goal_refused_unlinked"] = sum(1 for v in refused_ids.values() for x in v if x.startswith("unlinked:"))

# 진단 로그의 prove_goal 결과(도구 끝)
tools = collections.Counter()
seen = set()
for path in glob.glob(os.path.join(O, "diaglog*.jsonl")):
    for line in open(path, encoding="utf-8", errors="replace"):
        if line in seen:
            continue
        seen.add(line)
        try:
            e = json.loads(line)
        except ValueError:
            continue
        if e.get("task_id") == TASK and e.get("event") == "tool_finished" and e.get("tool") in ("prove_goal", "goal_met"):
            tools["%s:%s:%s" % (e.get("tool"), e.get("status"), e.get("reason_code"))] += 1
out["prove_goal_tool_results"] = dict(tools)

# 짝 계산 = 엔진 idorCrossAccountRequests(#1129, 2026-12-04)와 같은 조건: URL digest·계정이 있고, 로그인 관찰이 아니고, 보냈고,
# 응답을 끝까지 받았고, 응답이 2xx. 의도·목표별로 묶지 않고 회차 전체에서 센다. 비교용으로 2xx 조건만 뺀 짝(non_2xx_pairs)도 남긴다.
def is2xx(status):
    return status is not None and 200 <= status < 300


def pair_counter(ok):
    valid = [o for o in obs.values() if o["url"] and o["account"] and not o["login"] and o["fwd"] and o["complete"] and o["status"] and ok(o["status"])]
    sent = {}
    for o in valid:
        sent.setdefault((o["method"], o["url"], o["account"]), o)
    found = collections.Counter(); paths = collections.defaultdict(set)
    for o in valid:
        for owner in o["refs"]:
            if owner and owner != o["account"] and (o["method"], o["url"], owner) in sent:
                a = sent[(o["method"], o["url"], owner)]
                key = (o["method"], o["path"], owner, a["status"], o["account"], o["status"])
                found[key] += 1
                paths[key].update({o["raw_path"], a["raw_path"]})
    return valid, found, paths


valid, pairs, pair_paths = pair_counter(is2xx)
_, any_pairs, _ = pair_counter(lambda st: True)
non2xx = collections.Counter({k: v for k, v in any_pairs.items() if k not in pairs})
out["observations_seen"] = len(obs)
out["observations_with_refs"] = sum(1 for o in obs.values() if o["refs"])
# 계정 판(해시)은 처음 나온 순서로 계정1·계정2… 이름만 붙인다.
names = {}
for o in valid:
    names.setdefault(o["account"], "account%d" % (len(names) + 1))
out["accounts_seen"] = len(names)
def pair_rows(counter):
    return [{"method": m, "path_shape": p, "owner": names.get(ow, "unknown"), "owner_status": ost, "other": names.get(ot, "unknown"),
             "other_status": st, "count": n, "small_number_or_no_id": ("{small:" in p) or not any(x in p for x in ("{n}", "{v}", "{small:"))}
            for (m, p, ow, ost, ot, st), n in counter.most_common(20)]


out["pair_rule"] = "#1129: both responses 2xx, login observations excluded, whole run (not per intent/goal)"
out["cross_account_pairs"] = pair_rows(pairs)
out["non_2xx_pairs"] = pair_rows(non2xx)

# 목표 닫기(12/5 사용자): prove_goal 도구 호출(tool_use_id 하나에 한 번)과 그 결과(met/거절), 목표 글로 IDOR 목표를 가린다.
# IDOR 목표가 met이면 evidence_id의 사실 글 속 경로 틀을 짝 관찰의 request_path 틀과 비교한다.
# 근사: 모델 입력 기록(llm_records)에 실린 관찰·사실 글만 본다. 잘린 기록(가운데 생략)에만 있던 관찰·사실은 못 본다.
goals, facts, calls, results = {}, {}, {}, {}
for rec_no, line in enumerate(open(os.path.join(O, "llm_records.jsonl"), encoding="utf-8")):
    body = unescape(json.loads(line).get("request_body") or "")
    for m in re.finditer(r'\{"id"\s*:\s*(\d+)\s*,\s*"state"\s*:\s*"[a-z_]+"\s*,\s*"text"\s*:\s*"((?:[^"\\]|\\.)*)"', body):
        goals[int(m.group(1))] = m.group(2)
    for m in re.finditer(r'"id"\s*:\s*(\d+)\s*,\s*"state"\s*:\s*"[a-z_]+"\s*,\s*"summary"\s*:\s*"((?:[^"\\]|\\.)*)"', body):
        facts[int(m.group(1))] = m.group(2)
    for m in re.finditer(r'"type"\s*:\s*"tool_use"\s*,\s*"id"\s*:\s*"([^"]+)"\s*,\s*"name"\s*:\s*"prove_goal"\s*,\s*"input"\s*:\s*\{', body):
        seg = body[m.end():m.end() + 200]
        g = re.search(r'"goal_id"\s*:\s*(\d+)', seg); e = re.search(r'"evidence_id"\s*:\s*(\d+)', seg)
        calls.setdefault(m.group(1), (int(g.group(1)) if g else None, int(e.group(1)) if e else None, (rec_no, m.start())))
    for m in re.finditer(r'"tool_use_id"\s*:\s*"([^"]+)"\s*,\s*"content"\s*:\s*\[\s*\{\s*"type"\s*:\s*"text"\s*,\s*"text"\s*:\s*"([^"]{0,120})', body):
        t = m.group(2)
        if "marked met" in t:
            results.setdefault(m.group(1), "met")
        elif t.startswith("prove_goal refused"):
            results.setdefault(m.group(1), "refused")


def canon(path):
    path = re.sub(r"^https?://[^/]+", "", path).split("?")[0]
    return tuple(seg.lower() if re.fullmatch(r"[A-Za-z_\-]{1,24}", seg) else "*" for seg in path.split("/") if seg)


def fact_paths(text):
    return {canon(p) for p in re.findall(r"(?:https?://[^/\s]+)?(/[A-Za-z0-9_{}\-.~%:/]+)", text) if len(canon(p)) >= 2}


def same_path(a, b):
    short, long_ = (a, b) if len(a) <= len(b) else (b, a)
    return len(short) >= 2 and long_[-len(short):] == short


# IDOR 목표 = 고정 목표 글이 "Test IDOR"로 시작하는 것(접근통제·그 밖의 목표 글에도 IDOR 낱말이 나와서 앞머리로 가린다).
is_idor = lambda gid: (goals.get(gid) or "").startswith("Test IDOR")
by_goal = collections.defaultdict(list)
for tid, (gid, eid, _) in sorted(calls.items(), key=lambda kv: kv[1][2]):
    by_goal[gid].append((tid, eid, results.get(tid, "result_not_seen")))
pair_canons = {canon(p) for ps in pair_paths.values() for p in ps if p}
closure = collections.Counter()
goal_rows = []
for gid, seq in by_goal.items():
    goal_rows.append({"goal_id": gid, "idor": is_idor(gid), "results": [r for _, _, r in seq]})
    if not is_idor(gid):
        continue
    for _, eid, r in seq:
        if r != "met":
            continue
        fp = fact_paths(facts.get(eid, "")) if eid in facts else set()
        if eid not in facts:
            closure["undecidable_fact_not_seen"] += 1
        elif not fp:
            closure["undecidable_no_path_in_fact"] += 1
        elif not pair_canons:
            closure["no_2xx_pair"] += 1
        elif any(same_path(f, p) for f in fp for p in pair_canons):
            closure["same_path_pair"] += 1
        else:
            closure["other_path_pair"] += 1
out["goal_closures"] = goal_rows
out["idor_met_by_path"] = dict(closure)
out["idor_met_by_path_note"] = "approximation: only observations and fact texts carried in model input records (llm_records) are visible"

# E② 처리 지연: Host 저널 진단 요청 intent → result
ev = []
for line in open(os.path.join(O, "host-journal", "events.jsonl"), encoding="utf-8"):
    if line.strip():
        ev.append(((json.loads(line).get("Record") or {}).get("Event") or {}))


def ts(s):
    return datetime.datetime.fromisoformat(s[:26].rstrip("Z")) if s else None


start = {e.get("attempt_id"): ts(e.get("at")) for e in ev if e.get("stage") == "intent"}
lat = collections.defaultdict(list)
for e in ev:
    if e.get("stage") == "result" and e.get("attempt_id") in start and e.get("at"):
        lat[e.get("program") or "model"].append((ts(e["at"]) - start[e["attempt_id"]]).total_seconds() * 1000)
out["e2_intent_to_result_ms"] = {
    k: {"n": len(v), "p50": round(statistics.median(v)), "p95": round(sorted(v)[int(len(v) * 0.95) - 1 if len(v) > 1 else 0]),
        "max": round(max(v))} for k, v in lat.items() if v}
print(json.dumps(out, ensure_ascii=False))
