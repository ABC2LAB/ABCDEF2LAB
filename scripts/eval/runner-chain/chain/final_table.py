#!/usr/bin/env python3
"""실제 회차 묶음 표(2026-12-01 사용자): 회차마다 탐색/진단/확정/로그인 요청 수, 탐색 끝 사유, 진단 단계 계정 결속, 끝 상태·사유,
진단 로그 run_finished, 비용, 429, 제외 경로 닿음, llm_records를 한 줄씩. 고친 뒤 같은 구성으로 다시 돌려 비교하려고 남긴다.
값(토큰·응답 원문)은 내지 않는다. 사용: final_table.py <multi 폴더>  → 표준 출력에 JSON 줄, 폴더에 table.json(0600)"""
import glob
import json
import os
import re
import sys
import urllib.error
import urllib.request

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
import jindo_paths as jp  # noqa: E402

S = sys.argv[1]
BASE = "http://127.0.0.1:" + (os.environ.get("JINDO_PRODUCT_PORT") or os.environ.get("PRODUCT_PORT") or "48787")
ADMIN = re.search(r"관리자 비밀번호: (\S+)", open(jp.LOGIN_TXT, encoding="utf-8").read()).group(1)


def api(method, path, body=None, tok=None):
    req = urllib.request.Request(BASE + path, method=method, data=None if body is None else json.dumps(body).encode())
    req.add_header("Content-Type", "application/json")
    if tok:
        req.add_header("Authorization", "Bearer " + tok)
    try:
        with urllib.request.urlopen(req, timeout=30) as r:
            return r.status, json.loads(r.read() or b"{}")
    except urllib.error.HTTPError as e:
        return e.code, {}


tok = api("POST", "/api/auth/login", {"username": "ABC2LAB", "password": ADMIN})[1].get("token")
rows = []
for d in sorted(glob.glob(f"{S}/run[0-9]*-*")):
    name = os.path.basename(d)
    try:
        s = json.load(open(f"{d}/summary.json"))
    except (OSError, ValueError):
        rows.append({"run": name, "summary": "missing"})
        continue
    draft = open(f"{d}/draft.id").read().strip() if os.path.exists(f"{d}/draft.id") else ""
    _, st = api("GET", f"/api/diagnoses/v2/drafts/{draft}/status", tok=tok) if draft else (0, {})
    dr = st.get("draft") or {}
    _, wf = api("GET", f"/api/product/workflows/{draft}", tok=tok) if draft else (0, {})
    w = wf.get("workflow") or wf or {}
    fin = s.get("final") or {}
    tr = s.get("target_requests_last") or {}
    usage = dr.get("model_usage") or {}
    ex = s.get("excluded_hits") if isinstance(s.get("excluded_hits"), dict) else {}
    lr = s.get("llm_records") or {}
    la = s.get("login_attempts") or {}
    rows.append({
        "run": name, "task": dr.get("task_id"), "started_at": dr.get("started_at"), "finished_at": dr.get("finished_at"),
        "state": fin.get("state"), "outcome": fin.get("outcome"), "closing_reason": fin.get("closing_reason"), "reason_code": fin.get("reason_code"),
        "run_finished": [x for x in s.get("diag_finish") or [] if "run_finished" in x],
        "requests": {k: tr.get(k) for k in ("exploration", "model", "confirmation", "login", "total")},
        "exploration_end": {"status": w.get("exploration_status"), "reason": w.get("exploration_reason"),
                            "workflow_count": (w.get("counts") or {}).get("exploration_requests")},
        "account_auth_diagnosis": s.get("account_auth_last"), "login_summary_exploration": s.get("login_summary"),
        "login_attempts": {"attempts": la.get("attempts"), "per_account": la.get("per_account"),
                           "sent_with_more_than_3_failures": la.get("sent_with_more_than_3_failures")},
        "presend_denied": sum((s.get("model_request_denied") or {}).values()),
        "cost_usd": round((usage.get("cost_usd_micros") or 0) / 1e6, 4), "model_calls": usage.get("requests"),
        "http_429": s.get("http_429_by_provider"), "providers": s.get("model_requests_by_provider"),
        "excluded": {"input_same": (ex.get("draft_input") or {}).get("same_as_plan"),
                     "e2_written": (ex.get("e2_requests") or {}).get("excluded_written"),
                     "e2_not_written": (ex.get("e2_requests") or {}).get("excluded_not_written"),
                     "target_received": (ex.get("target_receipt") or {}).get("excluded_received"),
                     "target_log_lines": (ex.get("target_receipt") or {}).get("parsed_lines")},
        "llm_records": {"rows": lr.get("rows"), "error_codes": lr.get("error_codes"), "error_not_code": lr.get("error_not_code"),
                        "http_rate_limited": lr.get("http_rate_limited")},
        "e3_events": s.get("e3_events"),
        "control_secret_total": (s.get("secret_counts") or {}).get("control_secret_total") if isinstance(s.get("secret_counts"), dict) else None,
    })
fd = os.open(f"{S}/table.json", os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
with os.fdopen(fd, "w") as f:
    json.dump(rows, f, ensure_ascii=False, indent=1)
for r in rows:
    print(json.dumps(r, ensure_ascii=False))
