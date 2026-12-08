#!/usr/bin/env python3
"""12/1 오후 실제 회차 표: final_table.py의 table.json 줄에 사용자 추가 항목을 붙인다(회차 폴더의 파일만 읽음).
  request_split(회차 몫·확정 몫·탐색 상한·쓴 수) · 단계별 요청 수 · 진단 후보 수 · 발견 수(보고서 review-json 목록) · E③ 판정(product-verdicts)
  · 계정별 로그인(탐색·진단·확정 단계) · 진단 단계 account_auth · 탐색 계정 세션(followup·문맥 바꾸기·시간순 추정) · 이행점검 판정
값(아이디·비밀번호·세션·응답 원문)은 내지 않는다. 사용: final_table2.py <multi 폴더>  → table2.json(0600) + 표준 출력 JSON 줄"""
import glob
import json
import os
import sys

S = sys.argv[1]


def load(path, default=None):
    try:
        return json.load(open(path, encoding="utf-8"))
    except (OSError, ValueError):
        return default


base = {r.get("run"): r for r in load(f"{S}/table.json", []) or []}
rows = []
for d in sorted(glob.glob(f"{S}/run[0-9]*-*")):
    name = os.path.basename(d)
    row = dict(base.get(name) or {"run": name})
    x = load(f"{d}/extra.json", {}) or {}
    a = load(f"{d}/api-summary.json", {}) or {}
    rs = [r for r in x.get("request_split") or [] if r.get("component") == "cli"] or x.get("request_split") or []
    row["request_split"] = {k: rs[0].get(k) for k in ("run_requests", "confirmation_cap", "exploration_cap", "exploration_requests",
                                                       "diagnosis_requests", "confirmation_requests")} if rs else None
    row["request_split_components"] = [r.get("component") for r in x.get("request_split") or []]
    cand = (a.get("diagnostic-candidates") or {})
    row["candidates"] = {"status": cand.get("status"), "lists": cand.get("lists")}
    rep = (a.get("report-review") or {})
    row["report_review"] = {"status": rep.get("status"), "lists": rep.get("lists")}
    row["e3"] = a.get("e3")
    row["diagnosis_run"] = a.get("diagnosis_run")
    row["e2_flow_requests"] = a.get("e2_flow_requests")
    row["exploration_end2"] = x.get("exploration_end")
    row["draft_end"] = x.get("draft_end")
    row["login_by_stage_account"] = x.get("login_by_stage_account")
    row["account_auth_diagnosis2"] = x.get("account_auth_diagnosis")
    row["switch_browser_account"] = x.get("switch_browser_account_calls")
    row["login_summary_v2"] = x.get("login_summary")  # 계정별 탐색 요청·확인 요청·경로(#1052 뒤 v2)
    row["learned_login_guidance"] = x.get("learned_login_guidance")  # #1062 진단 Worker 지침의 탐색 로그인 모양 줄 있음/없음
    row["exploration_by_account_estimate"] = x.get("exploration_requests_by_browser_account_estimate")
    row["stop_check"] = load(f"{d}/stop-check.json")
    row["login_skip"] = load(f"{d}/login-skip.json")  # 로그인만 실패해 후속 단계를 건너뛴 대상(12/7)
    rows.append(row)
# 12/2 위임 체인: 이행점검은 프로그램 후속 실행(#1073). followup-vampi/의 save.out·run.out(JSON 줄)만 읽는다.
def jlines(path):
    try:
        return [json.loads(l) for l in open(path, encoding="utf-8") if l.strip().startswith("{")]
    except (OSError, ValueError):
        return []


# 12/7 E③ 새 흐름: 최초 회차(E③ 꺼짐·사유)와 후속 검토(선택·확정·부정·판단불가·대기 사유), 대상별 이행점검을 나눠 적는다.
initial = {r["run"]: {k: (r.get("e3") or {}).get(k) for k in ("confirmation_status", "confirmation_reason", "oracle_value")} for r in rows}
reviews = {}
for d in sorted(glob.glob(f"{S}/review[0-9]*-*")):
    sel = load(f"{d}/select.json", {}) or {}
    verdicts = {}
    for e in sorted(glob.glob(f"{d}/candidate-*/verdicts.out")):
        verdicts[os.path.basename(os.path.dirname(e))] = next((l for l in reversed(jlines(e)) if "verdicts" in l), None)
    reviews[os.path.basename(d)] = {
        "summary": sel.get("summary"),
        "rows": [{k: r.get(k) for k in ("id", "automatic_reason", "post_status", "error", "final_state", "verdict", "reason", "missing")}
                 for r in sel.get("rows") or []],
        "followup_task_verdicts": verdicts}
follow = {}
for d in sorted(glob.glob(f"{S}/followup-*")):
    sv = jlines(f"{d}/save.out")
    fr = jlines(f"{d}/run.out")
    lst = next((l for l in sv if "list_status" in l), {})
    fin = next((l for l in reversed(fr) if "final" in l), {})
    follow[os.path.basename(d)[len("followup-"):]] = {
        "remediation_list": {k: lst.get(k) for k in ("list_status", "product_verdicts", "product_confirmed", "product_confirmed_available",
                                                     "outcomes", "unavailable_reasons")} if lst else None,
        "remediation_saved": [{k: l.get(k) for k in ("saved", "status", "ok", "error", "technologies_retry")} for l in sv if "saved" in l],
        "save_no_followup_reason": next((l.get("no_followup_reason") for l in sv if "no_followup_reason" in l), None),
        "steps": [{k: l.get(k) for k in ("step", "status", "state", "reason", "error", "max_requests", "request_timeout_ms")} for l in fr if "step" in l],
        "states": [{k: l.get(k) for k in ("at", "state", "reason")} for l in fr if "at" in l],
        "final": {k: fin.get(k) for k in ("final", "final_reason", "items", "results", "counts", "report_status", "report_projection", "odd")}
                 if fin else None}
out = {"initial_e3": initial, "reviews": reviews, "runs": rows, "followup": follow}
fd = os.open(f"{S}/table2.json", os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
with os.fdopen(fd, "w") as f:
    json.dump(out, f, ensure_ascii=False, indent=1)
print(json.dumps({"initial_e3": initial}, ensure_ascii=False))
print(json.dumps({"reviews": reviews}, ensure_ascii=False))
for r in rows:
    print(json.dumps(r, ensure_ascii=False))
print(json.dumps({"followup": follow}, ensure_ascii=False))
