#!/usr/bin/env python3
"""실제 회차 요약(2026-11-30 사용자 '회차마다 볼 것'): 회차 폴더의 감시 출력·진단 로그·state 파일·llm_records·계정 상태·비밀 건수를
읽어 숫자와 고정 코드만 낸다. 값(비밀번호·토큰·세션·키·응답 원문)은 내지 않는다.
사용: python3 -I summarize_run.py <회차 폴더>"""
import collections
import glob
import json
import os
import re
import sys

O = sys.argv[1]
CODE = re.compile(r"^[a-z0-9_]{1,48}$")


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


out = {}
run = [r for r in jl(f"{O}/run.out") if "final" in r]
out["final"] = run[-1]["final"] if run else None
out["start"] = [r for r in jl(f"{O}/run.out") if "start" in r or "create" in r][:2]
flow = jl(f"{O}/e2flow.out")
last = [r for r in flow if r.get("target_requests")]
out["target_requests_last"] = last[-1]["target_requests"] if last else None
auth = [r for r in jl(f"{O}/acctauth.out") if r.get("auth")]
out["account_auth_last"] = auth[-1]["auth"].get(".draft.account_auth") if auth else None
acc = [r for r in jl(f"{O}/accounts-after.out") if "accounts" in r or "login_empty" in r]
out["accounts_after"] = acc

# 진단 로그
diag = []
for p in sorted(glob.glob(f"{O}/diaglog-*.jsonl")):
    diag += jl(p)
# 설치 하나에 회차 여럿(11/30): RUN_TASK가 있으면 그 작업 번호 사건만 센다(task_id 없는 시작 사건은 뺀다)
if os.environ.get("RUN_TASK"):
    diag = [r for r in diag if str(r.get("task_id")) == os.environ["RUN_TASK"]]
out["diag_rows"] = len(diag)
denied = collections.Counter(f"{r.get('component')}|{r.get('reason_code')}|{r.get('protected_kind')}"
                             for r in diag if r.get("event") == "model_request_denied")
out["model_request_denied"] = dict(denied)
prov = collections.Counter(); r429 = collections.Counter()
for r in diag:
    if r.get("component") == "openrouter" and r.get("event") == "model_request_finished":
        prov[f"{r.get('provider_name') or '(없음)'}|{r.get('status')}|{r.get('reason_code')}"] += 1
        if r.get("http_status") == 429:
            r429[r.get("provider_name") or "(없음)"] += 1
out["model_requests_by_provider"] = dict(prov)
out["http_429_by_provider"] = dict(r429)
# 범위 밖·정책 거부(E²·탐색 경계), 로그인 상한
pol = collections.Counter()
for r in diag:
    rc = str(r.get("reason_code") or "")
    if r.get("status") in ("denied", "refused", "blocked") or re.search(r"scope|not_approved|outside|exhausted|policy", rc):
        pol[f"{r.get('component')}|{r.get('event')}|{rc}"] += 1
out["denied_or_policy_events"] = dict(pol.most_common(25))
fin = [r for r in diag if r.get("event") in ("run_finished", "diagnosis_finished", "run_summary")]
out["diag_finish"] = [f"{r.get('component')}|{r.get('event')}|{r.get('status')}|{r.get('reason_code')}" for r in fin]
e3 = collections.Counter(f"{r.get('component')}|{r.get('event')}|{r.get('status')}|{r.get('reason_code')}" for r in diag
                         if "e3" in str(r.get("component")) or "confirm" in str(r.get("stage")) or "e3" in str(r.get("stage")))
out["e3_events"] = dict(e3.most_common(15))

# 로그인 시도 기록(계약 model-login-attempts §3): 시도별 마지막 행, 아이디별 결과·연속 실패 최대·상한 거부
files = sorted(os.path.basename(p) for p in glob.glob(f"{O}/st_*"))
out["state_files"] = [re.sub(r"^st_p_runs_[^_]+_", "", f)[:90] for f in files if "openrouter" not in f]
att_files = [p for p in files if p.endswith("login-attempts.jsonl")]
rows = []
for p in att_files:
    rows += jl(f"{O}/{p}")
key_attempt = next((k for k in ("attempt_ref", "attempt_id", "attempt") if rows and k in rows[0]), None)
final = {}
for i, r in enumerate(rows):
    final[r.get(key_attempt) if key_attempt else i] = r
acct_key = next((k for k in ("account", "account_label", "label", "account_ref") if rows and k in rows[0]), None)
per = collections.defaultdict(collections.Counter); maxfail = collections.Counter(); after_three = 0
for r in final.values():
    a = str(r.get(acct_key)) if acct_key else "?"
    per[a][f"{r.get('stage') or r.get('phase')}|{r.get('transport')}|{r.get('outcome')}|{r.get('refusal') or ''}"] += 1
    cf = r.get("consecutive_failures")
    if isinstance(cf, int):
        maxfail[a] = max(maxfail[a], cf)
        if cf > 3 and r.get("transport") == "sent":
            after_three += 1
out["login_attempts"] = {"files": len(att_files), "rows": len(rows), "attempts": len(final), "account_key": acct_key,
                         "row_keys": sorted(rows[0].keys()) if rows else [], "per_account": {k: dict(v) for k, v in per.items()},
                         "max_consecutive_failures": dict(maxfail), "sent_with_more_than_3_failures": after_three}
out["login_attempts_unavailable"] = any(p.endswith("login-attempts.unavailable") for p in files)
summ = [p for p in files if p.endswith("login-summary.json")]
try:
    out["login_summary"] = json.load(open(f"{O}/{summ[0]}")).get("exploration") if summ else None
except (OSError, ValueError):
    out["login_summary"] = "unreadable"

# llm_records: 행 수·상태·error 코드(고정 코드만)·봉투 형식
lr = jl(f"{O}/llm_records.jsonl")
status = collections.Counter(str(r.get("status")) for r in lr)
errors = collections.Counter(); bad = 0; fmt = collections.Counter()
for r in lr:
    e = r.get("error")
    if e:
        if CODE.match(e):
            errors[e] += 1
        else:
            bad += 1
    for col in ("request_body", "response_body"):
        v = r.get(col)
        if v:
            try:
                fmt[f"{col}:{json.loads(v).get('format')}"] += 1
            except (ValueError, AttributeError):
                fmt[f"{col}:not_json"] += 1
out["llm_records"] = {"rows": len(lr), "status": dict(status), "error_codes": dict(errors), "error_not_code": bad,
                      "http_rate_limited": errors.get("http_rate_limited", 0), "envelopes": dict(fmt)}
try:
    out["excluded_hits"] = json.load(open(f"{O}/excluded-hits.json"))
except (OSError, ValueError):
    out["excluded_hits"] = "unreadable"
try:
    out["secret_counts"] = json.load(open(f"{O}/secret-counts.json"))
except (OSError, ValueError):
    out["secret_counts"] = "unreadable"
print(json.dumps(out, ensure_ascii=False, indent=1, default=str))
