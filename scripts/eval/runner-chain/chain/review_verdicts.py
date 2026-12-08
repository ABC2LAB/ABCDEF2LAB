#!/usr/bin/env python3
"""후속 검토 하나의 확정 여부를 읽는다(12/7 사용자: 접근통제 후속 검토는 후보 검증 기록과 판정 행으로 읽고, 판정을 못 읽을 때만 멈춘다).

후속 검토 작업(task 2 같은)은 관리 작업에 묶이지 않아 GET /api/tasks/<후속>/product-verdicts가 403(product_verdicts_forbidden)이다.
화면은 원래 작업의 /product-access-map/followups로 본다. 그래서 여기서는 셋을 읽는다:
  1) 후보 검증 기록 GET /api/product/tasks/<원래>/candidates/<후보>/verifications — 화면 후보 칸의 판정·사유(요약).
  2) 판정 행: 설치 DB의 e3_verdict_issuances(task_id=<후속>) ⋈ e3_oracle_verdicts — 종류·값·판정 사유 코드(읽기 전용 SELECT).
  3) 원래 작업의 후속 검토 지도 GET /api/tasks/<원래>/product-access-map/followups — 기록용(실패해도 멈추지 않음).
확정 수 = 판정 행 CONFIRMED 수(행을 못 읽으면 후보 기록 verdict confirmed로 셈, 둘이 어긋나면 멈춤). 1)과 2)를 둘 다 못 읽으면 9.
crapi_confirm_check.py가 읽는 api-product-verdicts.json은 판정 행으로 같은 모양(items[].resource_type·oracle_value)을 만든다.
원래 작업 번호는 <폴더>/../readiness.json의 task, 후보 번호는 폴더 이름 candidate-<번호>. 값(표식·ID·응답 원문)은 내지 않는다.
사용(LOGIN_TXT=로그인 파일, RR_PROJ=compose 프로젝트 기본 JINDO_PROJECT): review_verdicts.py <후속 작업> <폴더>   종료: 0 · 9 못 읽음"""
import json
import os
import re
import subprocess
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from followup_run import api, keep, out, token

SQL = ("select row_to_json(v) from (select i.task_id, i.candidate_refs, i.execution_ref, i.purpose, v.id as verdict_id, "
       "v.oracle_value, v.payload->>'resource_type' as resource_type, v.payload->'oracle_reason_codes' as oracle_reason_codes, "
       "v.payload->'product_reason_codes' as product_reason_codes, v.payload->>'data_check' as data_check, "
       "v.payload->>'identity_check' as identity_check, v.payload->>'policy_check' as policy_check "
       "from e3_verdict_issuances i join e3_oracle_verdicts v on v.id=i.verdict_id where i.task_id=%d order by v.id) v")


def verdict_rows(ftask):
    proj = os.environ.get("RR_PROJ") or os.environ.get("JINDO_PROJECT") or "jindo-runner"
    try:
        r = subprocess.run(["docker", "exec", f"{proj}-postgres-1", "psql", "-U", "postgres", "-d", "abc2lab", "-Atc", SQL % ftask],
                           capture_output=True, text=True, timeout=60)
    except (OSError, subprocess.TimeoutExpired):
        return None
    if r.returncode != 0:
        return None
    try:
        return [json.loads(line) for line in r.stdout.splitlines() if line.strip()]
    except ValueError:
        return None


def main(ftask, folder):
    ftask = int(ftask)
    m = re.search(r"candidate-(\d+)$", os.path.abspath(folder))
    task = (json.load(open(os.path.join(folder, "..", "readiness.json"))) or {}).get("task")
    tok = token()
    rec = None
    if m and task:
        st, body = api("GET", f"/api/product/tasks/{task}/candidates/{m.group(1)}/verifications", tok=tok)
        keep(folder, "candidate-verifications.json", {"status": st, "body": body})
        if st == 200 and isinstance(body, dict):
            mine = [v for v in body.get("verifications") or [] if v.get("method") == "e3/v1"]
            rec = (mine[-1].get("latest") or {}) if mine else {}
        fst, fbody = api("GET", f"/api/tasks/{task}/product-access-map/followups", tok=tok)
        keep(folder, "api-product-access-map-followups.json", {"status": fst, "body": fbody})
    rows = verdict_rows(ftask)
    keep(folder, "verdict-rows.json", {"followup_task": ftask, "rows": rows})
    items = [{"resource_type": r.get("resource_type"), "oracle_value": r.get("oracle_value")} for r in rows or []]
    keep(folder, "api-product-verdicts.json", {"status": 200 if rows is not None else None, "source": "verdict_rows", "body": {"items": items}})
    confirmed = sum(1 for r in rows or [] if str(r.get("oracle_value") or "").upper() == "CONFIRMED")
    rec_verdict = (rec or {}).get("verdict")
    if rows is None and rec_verdict == "confirmed":
        # 판정 행을 못 읽어도 후보 기록이 확정이면 확정으로 센다(줄여 세지 않는다). crAPI 확인 검사는 행이 없어 멈춘다.
        confirmed = 1
    mismatch = rows is not None and rec is not None and (rec_verdict == "confirmed") != (confirmed > 0)
    # #1169 뒤: 완료 기록에 E③ 결과(access_result: 오라클 값·관찰/송신 여부·사유 코드)가 실린다. 있으면 그대로 싣는다(코드뿐, 값 없음).
    access = (rec or {}).get("access_result")
    access = {k: access.get(k) for k in ("oracle_value", "target_observed", "target_sent", "oracle_reasons", "product_reasons")} if isinstance(access, dict) else None
    out(candidate_record={"verdict": rec_verdict, "reason": (rec or {}).get("reason"), "state": (rec or {}).get("process_state"),
                          "access_result": access} if rec is not None else None,
        verdicts=sorted(f"{r.get('resource_type')}:{r.get('oracle_value')}:{','.join(r.get('oracle_reason_codes') or [])}" for r in rows or []),
        rows_readable=rows is not None, confirmed=confirmed, record_row_mismatch=mismatch,
        unreadable=rec is None and rows is None)
    if rec is None and rows is None:
        return 9
    return 9 if mismatch else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1], sys.argv[2]))
