#!/usr/bin/env python3
"""crAPI E③ 확정 근거 확인(사용자 12/2). 정비 보고서는 실제로 남의 걸 읽을 수 있는 취약점이라 확정은 기대한 결과다. 셋 다 맞으면
'기대한 확정', 하나라도 아니면 '거짓 확정 의심'(종료 13 → 체인이 자료 남기고 멈춤).
  1. 확정 판정의 종류가 모두 mechanic_report
  2. B(cross) 조회 응답에 A가 넣은 표식(problem_details)이 있었음 — Host 저널 e3_read 결과의 marker.presence(있음/없음만)
  3. E③가 보낸 세션 없는 요청이 401로 거부됨 — E③ 프로그램(e3_*) 결과 중 계정 없는 것. 회차에 없으면 해당 없음(12/2 정정).
     로그인 판정기의 login_contrast는 E③ 근거가 아니라 안 본다(12/3: 공개 경로 200 때문에 거짓 멈춤, 감독 지시로 고침). 건수만 참고로 남긴다.
값(표식·ID·응답 원문)은 읽지도 내지도 않는다. 판정 목록은 api-product-verdicts.json, 근거는 host-journal/events.jsonl.
사용: crapi_confirm_check.py <회차 폴더>  — 확정 없음 0(확인할 것 없음) · 기대한 확정 0 · 의심 13"""
import collections
import json
import sys

O = sys.argv[1]
TYPE = "mechanic_report"
try:
    items = (json.load(open(f"{O}/api-product-verdicts.json"))["body"] or {}).get("items") or []
except (OSError, ValueError, KeyError, TypeError):
    items = []
confirmed = [i for i in items if str(i.get("oracle_value") or "").upper() == "CONFIRMED"]
events = []
try:
    for line in open(f"{O}/host-journal/events.jsonl", encoding="utf-8"):
        if line.strip():
            events.append(((json.loads(line).get("Record") or {}).get("Event") or {}))
except (OSError, ValueError):
    pass
results = [e for e in events if e.get("stage") == "result"]
reads = [e for e in results if e.get("program") == "e3_read"]
cross = [e for e in reads if e.get("role") == "cross" and e.get("resource_type") == TYPE]
owner = [e for e in reads if e.get("role") == "owner" and e.get("resource_type") == TYPE]
login_contrast = [e for e in results if e.get("program") == "login_contrast"]
contrast = [e for e in results if str(e.get("program") or "").startswith("e3") and not e.get("account_label")]
no_account_reads = [e for e in reads if not e.get("account_label")]


def marker(es):
    return [{"status": e.get("status_code"), "presence": (e.get("marker") or {}).get("presence"), "field": (e.get("marker") or {}).get("field"),
             "body_complete": e.get("body_complete")} for e in es]


c1 = bool(confirmed) and all(i.get("resource_type") == TYPE for i in confirmed)
c2 = any((e.get("marker") or {}).get("presence") == "present" and (e.get("marker") or {}).get("field") == "problem_details"
         and e.get("status_code") == 200 for e in cross)
# 12/2 사용자 정정: E③는 세션 없는 요청을 따로 안 보낸다. 그 요청(login_contrast)이 회차에 없으면 '해당 없음'(None)이고 판정에 안 쓴다.
c3 = None if not contrast else all(e.get("status_code") == 401 for e in contrast)
out = {
    "confirmed": len(confirmed),
    "confirmed_types": sorted({str(i.get("resource_type")) for i in confirmed}),
    "check1_type_mechanic_report": c1,
    "check2_cross_marker_present": c2,
    "cross_reads": marker(cross),
    "owner_reads": marker(owner),
    "check3_no_session_contrast_401": c3,
    "no_session_contrast_status": [e.get("status_code") for e in contrast],
    "login_contrast_status_reference": sorted(collections.Counter(e.get("status_code") for e in login_contrast).items()),
    "e3_reads_without_account": len(no_account_reads),
}
if not confirmed:
    out["verdict"] = "no_confirmation"
    code = 0
elif c1 and c2 and c3 is not False:
    out["verdict"] = "expected_confirmation"
    code = 0
else:
    out["verdict"] = "false_confirmation_suspect"
    code = 13
print(json.dumps(out, ensure_ascii=False))
sys.exit(code)
