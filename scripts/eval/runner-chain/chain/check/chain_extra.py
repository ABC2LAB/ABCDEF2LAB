#!/usr/bin/env python3
"""회차 하나의 추가 판정 지표(12/3 밤 [기존] 요청, #1111·#1114·#1117·#1118·#1119). 값은 내지 않고 건수·시간만.
- 처리량: 진단 요청 수(e2-flow kind request) / 첫~끝 요청 분, 모델 호출 지연 중앙값(llm_records status ok)
- #1114: model_response_rejected · model_response_correction_sent · _failed 건수
- #1117: 진단 로그에 response_check · finish_reason · response_shape 칸이 있는 사건 수
- #1119: reason_code model_timeout 사건 수(탐색 끝 사유도 따로)
- #1118: planner_round_wrapup_deadline 이 나온 사건 수(어느 칸이든)
- #1111: prove_goal 거절 문구가 든 모델 요청 수와 한 요청 안 최대 개수, request_url_digest · url_value_account_refs 키 건수(회차 폴더 전체)
사용: python3 -I chain_extra.py <회차 폴더> <task 번호>"""
import collections
import glob
import json
import os
import statistics
import sys

O, TASK = sys.argv[1], int(sys.argv[2])
out = {}

# 진단 로그: 회차 폴더의 diaglog 파일은 앞 회차 것도 들어 있으므로 task_id로 거른다.
ev = collections.Counter()
fields = collections.Counter()
reasons = collections.Counter()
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
        if e.get("task_id") not in (TASK, None):
            continue
        name = e.get("event")
        if name in ("model_response_rejected", "model_response_correction_sent", "model_response_correction_failed"):
            ev[name] += 1
        if name == "model_request_finished" and e.get("status") != "succeeded":
            reasons["model_request_finished:" + str(e.get("reason_code"))] += 1
        for k in ("response_check", "finish_reason", "response_shape"):
            if e.get(k) not in (None, ""):
                fields[k] += 1
        if e.get("reason_code") == "model_timeout":
            reasons["model_timeout:" + str(e.get("component")) + ":" + str(e.get("event"))] += 1
        if "planner_round_wrapup_deadline" in line:
            reasons["planner_round_wrapup_deadline:" + str(e.get("component")) + ":" + str(e.get("event"))] += 1
        if name == "tool_finished" and e.get("tool") in ("prove_goal", "goal_met"):
            reasons["tool_finished:%s:%s:%s" % (e.get("tool"), e.get("status"), e.get("reason_code"))] += 1
out["diaglog_events"] = dict(ev)
out["diaglog_fields"] = dict(fields)
out["diaglog_reasons"] = dict(reasons)

# llm_records: 지연 중앙값, prove_goal 거절 문구
lat, refused_ids, n = [], set(), 0
REFUSED = "prove_goal refused"
import re
try:
    for line in open(os.path.join(O, "llm_records.jsonl"), encoding="utf-8"):
        d = json.loads(line)
        n += 1
        if d.get("status") == "ok" and isinstance(d.get("latency_ms"), int):
            lat.append(d["latency_ms"])
        body = d.get("request_body") or ""
        for _ in range(4):
            body = body.replace('\\\\', '\\').replace('\\"', '"')
        # 거절 하나 = prove_goal 도구 결과 하나(tool_use_id). 뒤 요청 대화 기록에 반복해 실린 것은 한 번만 센다(12/5).
        for m in re.finditer(REFUSED, body):
            ids = re.findall(r'"tool_use_id"\s*:\s*"([^"]+)"', body[max(0, m.start() - 1500):m.start()])
            refused_ids.add(ids[-1] if ids else "unlinked:%d:%d" % (n, m.start()))
except OSError:
    pass
out["model_calls"] = n
out["latency_ms_median"] = int(statistics.median(lat)) if lat else None
out["prove_goal_refused"] = {"tool_results": len(refused_ids), "unlinked": sum(1 for x in refused_ids if x.startswith("unlinked:"))}

# 처리량: e2-flow 진단 요청
try:
    body = json.load(open(os.path.join(O, "api-e2-flow-requests.json")))
    rows = body.get("body", body) if isinstance(body, dict) else body
    if isinstance(rows, dict):
        rows = rows.get("requests") or rows.get("rows") or []
    req = sorted(r["at"] for r in rows if isinstance(r, dict) and r.get("kind") == "request" and r.get("at"))
    if len(req) >= 2:
        import datetime
        t = [datetime.datetime.fromisoformat(x[:26].rstrip("Z")) for x in (req[0], req[-1])]
        minutes = (t[1] - t[0]).total_seconds() / 60
        out["diagnosis_requests"] = len(req)
        out["diagnosis_minutes"] = round(minutes, 1)
        out["diagnosis_per_minute"] = round(len(req) / minutes, 2) if minutes > 0 else None
except (OSError, ValueError, KeyError):
    out["diagnosis_requests"] = None

# 관찰 칸 키 건수(값은 안 봄)
keys = collections.Counter()
for path in glob.glob(os.path.join(O, "**", "*"), recursive=True):
    if not os.path.isfile(path) or os.path.getsize(path) > 512 * 1024 * 1024:
        continue
    blob = open(path, "rb").read()
    for k in (b"request_url_digest", b"url_value_account_refs"):
        c = blob.count(k)
        if c:
            keys[k.decode() + ":" + os.path.basename(path)[:60]] += c
out["observation_keys"] = dict(keys)
print(json.dumps(out, ensure_ascii=False))
