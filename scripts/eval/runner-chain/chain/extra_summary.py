#!/usr/bin/env python3
"""12/1 오후 사용자 보고 항목 중 summarize_run.py에 없던 것을 회차 폴더에서 숫자·코드·계정 이름표만으로 낸다.
  - request_split: 진단 로그 run_summary(cli·supervisor)의 회차 몫·확정 몫·탐색 상한과 쓴 수
  - 로그인: 로그인 시도 기록(시도별 마지막 행)을 단계(탐색·진단·확정)×계정으로, followup·session_ended·session_sent_as 종류
  - 탐색 계정 세션: 제품은 탐색 요청마다 계정을 남기지 않는다(경계 기록은 has_auth_header뿐). 그래서
      (1) 계정별 성공 로그인의 followup(authenticated_contrast = 그 세션을 실은 뒤 요청이 있었음)
      (2) 모델의 switch_browser_account 호출(llm_records 응답, 계정 이름표)
      (3) 시간순 추정: 성공 로그인·문맥 바꾸기 시각으로 구간을 나누고 e2-flow 표본(2초)의 탐색 요청 수 차이를 구간에 붙인다
          (브라우저 문맥 기준 추정, curl 같은 직접 요청은 어느 세션을 실었는지 구분 못 함)
값(아이디·비밀번호·세션·응답 원문)은 내지 않는다. 사용: python3 -I extra_summary.py <회차 폴더> (RUN_TASK=작업 번호)"""
import collections
import datetime as dt
import glob
import json
import os
import re
import sys

O = sys.argv[1]
TASK = os.environ.get("RUN_TASK")
LABEL = re.compile(r"^[A-Za-z0-9_.-]{1,40}$")


def jl(path):
    rows = []
    try:
        for line in open(path, encoding="utf-8", errors="replace"):
            line = line.strip()
            if line:
                try:
                    rows.append(json.loads(line))
                except ValueError:
                    pass
    except OSError:
        pass
    return rows


def ts(v):
    if not isinstance(v, str) or not v:
        return None
    v = re.sub(r"(\.\d{6})\d+", r"\1", v.replace("Z", "+00:00"))
    try:
        t = dt.datetime.fromisoformat(v)
        return t if t.tzinfo else t.replace(tzinfo=dt.timezone.utc)
    except ValueError:
        return None


out = {}
diag = []
for p in sorted(glob.glob(f"{O}/diaglog-*.jsonl")):
    diag += jl(p)
if TASK:
    diag = [r for r in diag if str(r.get("task_id")) == TASK]
out["request_split"] = [{"component": r.get("component"), "status": r.get("status"), "reason_code": r.get("reason_code"),
                         **(r.get("request_split") or {})} for r in diag if r.get("event") == "run_summary" and r.get("request_split")]
out["run_summary_rows"] = [f"{r.get('component')}|{r.get('status')}|{r.get('reason_code')}" for r in diag if r.get("event") == "run_summary"]
expl = collections.Counter(f"{r.get('component')}|{r.get('event')}|{r.get('status')}|{r.get('reason_code')}" for r in diag
                           if "explor" in str(r.get("component")) + str(r.get("event")) + str(r.get("stage")))
out["exploration_events"] = dict(expl.most_common(20))

# 흐름: 탐색 끝 상태·사유
try:
    wf = json.load(open(f"{O}/api-workflow.json"))["body"]
    w = wf.get("workflow") or wf
    out["exploration_end"] = {"status": w.get("exploration_status"), "reason": w.get("exploration_reason"),
                              "partial": w.get("exploration_partial"), "counts": w.get("counts"), "stage": w.get("stage")}
except (OSError, ValueError, KeyError, AttributeError):
    out["exploration_end"] = "unreadable"
try:
    ds = json.load(open(f"{O}/api-draft-status.json"))["body"]
    d = ds.get("draft") or {}
    started = ts(d.get("started_at"))
    out["draft_end"] = {k: d.get(k) for k in ("state", "phase", "outcome", "closing_reason", "reason_code", "drain_complete", "result_ready",
                                               "started_at", "finished_at")}
    out["account_auth_diagnosis"] = d.get("account_auth")
except (OSError, ValueError, KeyError, AttributeError):
    started = None

# 로그인 시도: 시도별 첫 행 시각·마지막 행 값
rows = []
for p in sorted(glob.glob(f"{O}/st_*login-attempts.jsonl")):
    rows += jl(p)
first, last = {}, {}
for r in rows:
    k = r.get("attempt_ref")
    first.setdefault(k, r)
    last[k] = r
per = collections.defaultdict(collections.Counter)
for k, r in last.items():
    a = r.get("account_label") or ""
    a = (a if LABEL.match(a) else "(이름표 아님)") if a else "(계정 없음)"
    sent_as = str(r.get("session_sent_as") or "")
    sent_as = "cookie" if sent_as == "cookie" else (sent_as.split(":")[0] if sent_as else "")
    per[f"{r.get('stage')}|{a}"][f"{r.get('actor')}|{r.get('transport')}|{r.get('outcome')}|followup={r.get('followup')}"
                                 f"|ended={r.get('session_ended')}|sent_as={sent_as}|refusal={r.get('refusal') or ''}"] += 1
out["login_by_stage_account"] = {k: dict(v) for k, v in sorted(per.items())}

# 탐색 로그인 요약 v2(#1052 뒤): 경계가 계정별로 센 요청·확인 요청·경로 수와 상태. v1이면 exploration 칸만 있다.
out["login_summary"] = None
for p in sorted(glob.glob(f"{O}/st_*login-summary.json")):
    try:
        ls = json.load(open(p, encoding="utf-8"))
    except (OSError, ValueError):
        continue
    accts = ls.get("accounts") if isinstance(ls.get("accounts"), dict) else {}
    out["login_summary"] = {
        "format": ls.get("format"), "exploration": ls.get("exploration"),
        "accounts": {k: {f: v.get(f) for f in ("role", "auth", "state", "requests", "confirmed_requests", "paths", "paths_capped")}
                     for k, v in accts.items() if isinstance(v, dict) and LABEL.match(k)},
        "anonymous": {f: (ls.get("anonymous") or {}).get(f) for f in ("requests", "paths")} if isinstance(ls.get("anonymous"), dict) else None,
        "mixed_sessions": ls.get("mixed_sessions")}

# 모델의 브라우저 계정 바꾸기 호출(응답 쪽에서만 센다 — 요청 본문에는 앞 대화가 다시 들어 있어 겹친다)
switch = []
pat = re.compile(r"switch_browser_account.{0,600}?account\\*\"\s*:\s*\\*\"([A-Za-z0-9_.-]{0,40})", re.S)
for r in jl(f"{O}/llm_records.jsonl"):
    body = r.get("response_body") or ""
    if "switch_browser_account" in body:
        for m in pat.finditer(body):
            switch.append({"at": r.get("ts"), "account": m.group(1) or "(빈 값 = 로그인 없이)", "worker": r.get("worker")})
out["switch_browser_account_calls"] = {"n": len(switch), "by_account": dict(collections.Counter(s["account"] for s in switch))}

# #1062(사용자 12/1 밤 보고 항목): 진단 Worker 지침에 '탐색에서 성공한 로그인 모양' 줄이 들어갔는지. 있음/없음과 줄의 계정 이름표만
# 센다(경로·칸 이름·값은 내지 않음). 그 줄은 같은 회차 탐색에서 판정기가 성공으로 본 로그인이 있을 때만 생기므로 기대 여부도 같이 둔다.
LL_HEAD = "Login requests the target accepted during this run"
LL_LINE = re.compile(r"(?:\\n|\n)- ([A-Za-z0-9_.-]{1,64}): (?:POST|PUT) /")
ll_calls, ll_labels = 0, set()
for r in jl(f"{O}/llm_records.jsonl"):
    body = r.get("request_body") or ""
    i = body.find(LL_HEAD)
    if i < 0:
        continue
    ll_calls += 1
    for m in LL_LINE.finditer(body[i:i + 4000]):
        ll_labels.add(m.group(1))
expl_ok = sorted({(last[k].get("account_label") or "?") for k in last
                  if last[k].get("stage") == "exploration" and last[k].get("transport") == "sent" and last[k].get("outcome") == "succeeded"})
out["learned_login_guidance"] = {"present": ll_calls > 0, "model_calls_with_line": ll_calls,
                                 "accounts_in_lines": sorted(l for l in ll_labels if LABEL.match(l)),
                                 "exploration_succeeded_logins": [a for a in expl_ok if LABEL.match(a)], "expected": bool(expl_ok)}

# 시간순 추정
events = []
for k, r in first.items():
    # 성공·미확인(대조 못 세움) 로그인 모두 그 뒤 브라우저 문맥을 그 계정 세션으로 본다(12/1 NodeGoat 3·crAPI 5는 미확인 로그인 뒤 탐색)
    if r.get("stage") == "exploration" and last[k].get("transport") == "sent" and last[k].get("outcome") in ("succeeded", "unconfirmed") and ts(r.get("at")):
        a = last[k].get("account_label") or "?"
        events.append((ts(r.get("at")), (a if LABEL.match(a) else "?") + "(" + last[k].get("outcome") + ")"))
for s in switch:
    if ts(s["at"]):
        events.append((ts(s["at"]), "(문맥 바꿈: 로그인 전)"))
events.sort(key=lambda x: x[0])
samples = []
local = dt.datetime.now().astimezone().tzinfo
if started:
    day = started.astimezone(local).date()
    prev = None
    for r in jl(f"{O}/e2flow.out"):
        tr = r.get("target_requests")
        if not isinstance(tr, dict) or not isinstance(tr.get("exploration"), int) or not r.get("at"):
            continue
        hh = dt.datetime.combine(day, dt.time.fromisoformat(r["at"]), tzinfo=local)
        if prev and hh < prev - dt.timedelta(hours=1):
            day += dt.timedelta(days=1)
            hh += dt.timedelta(days=1)
        prev = hh
        samples.append((hh, tr["exploration"]))


def count_at(t):
    c = 0
    for when, n in samples:
        if when <= t:
            c = n
    return c


segs = collections.Counter()
if samples:
    bounds = [(samples[0][0] - dt.timedelta(seconds=1), "(로그인 전·정적 크롤)")] + events
    for i, (t0, who) in enumerate(bounds):
        t1 = bounds[i + 1][0] if i + 1 < len(bounds) else samples[-1][0] + dt.timedelta(seconds=1)
        segs[who] += max(0, count_at(t1) - count_at(t0))
out["exploration_requests_by_browser_account_estimate"] = {
    "segments": dict(segs), "samples": len(samples), "exploration_logins": [e[1] for e in events if not e[1].startswith("(")],
    "total_last_sample": samples[-1][1] if samples else None}
print(json.dumps(out, ensure_ascii=False, indent=1, default=str))
