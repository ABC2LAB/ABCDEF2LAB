#!/usr/bin/env python3
"""E③ 새 흐름 2·3단계(e3-new-flow-runner.md — 러너 개인 메모, 저장소에 없음, 12/7 사용자): 최초 회차가 끝난 작업에서 후보를 골라 후속 검토(e3/v1)를 보내고 기다린다.

고르는 규칙은 기계 규칙이고 정답지를 보지 않는다(12/7 사용자): 먼저 후보마다 정책 조회(access-policy)를 읽어 제품이 운영자에게
보이는 verification_ready가 참인 후보만 id 오름차순으로 e3/v1을 보내서 제품이 받은(2xx) 것만, 대상마다 최대 3개.
준비 안 된 후보는 보내지 않고 수를 상태·사유별로 세어 summary.readiness에 따로 남긴다(제품이 고칠 거리라 가리지 않는다).
준비 안 된 후보를 보내면 제품은 requested로 받아 두고 운영자 답을 기다릴 뿐 실행하지 않는다. 1~3바퀴(12/12) 미준비 접수 14건이
모두 requested에 머물렀고, 후보마다 HELD_SECONDS를 기다려 회차만 늘었다. 예전처럼 미준비도 보내려면 SELECT_INCLUDE_UNREADY=1.
하나를 받으면 그 요청이 끝날 때까지 기다린 뒤 다음 후보로 간다(E② Host는 실행 하나만 연다).

값(비밀번호·토큰·객체 ID·응답 원문)은 출력하지 않는다. 원래 응답은 <폴더>/*.json(0600).
사용(LOGIN_TXT=로그인 파일, PRODUCT_PORT 기본 48787): select_candidates.py <작업> <폴더>
출력: 후보마다 한 줄 + 마지막 요약 한 줄(JSON). <폴더>/select.json에 같은 내용.
종료: 0 끝(받은 것이 0개여도) · 9 이상(목록을 못 읽음, 실행 중인 검토가 시한 안에 안 끝남)"""
import json
import os
import re
import sys
import time

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from followup_run import api, err, keep, out, token  # 같은 설치의 API 도우미

CAP = int(os.environ.get("SELECT_CAP", "3"))
WAIT_SECONDS = int(os.environ.get("SELECT_WAIT_SECONDS", "600"))
HELD_SECONDS = int(os.environ.get("SELECT_HELD_SECONDS", "120"))  # step 1(선택 기록)에 이만큼 머물고 대기 사유가 있으면 다음 후보로
POLL_SECONDS = 3
# 1이면 준비된 후보 뒤에 미준비 후보도 id 순으로 보낸다(12/12 전 동작, 제품의 대기 상태를 일부러 볼 때).
INCLUDE_UNREADY = os.environ.get("SELECT_INCLUDE_UNREADY", "0") == "1"
TERMINAL = ("completed", "failed", "cancelled", "expired")
# 제품이 E③ 대상으로 받지 않는 후보(기록이 남지 않음). 그 밖의 거절은 이상으로 적는다.
SKIP_ERRORS = ("access_review_not_applicable", "access_kind_ambiguous", "selected_verification_method_required")


def candidate_ids(entries):
    """원본 작업 조치 목록의 후보 항목(candidate-N)을 id 오름차순으로. 실행 중 후보 API는 끝난 회차에서 409라 쓸 수 없다."""
    ids = set()
    for e in entries or []:
        m = re.fullmatch(r"candidate-([1-9][0-9]*)", str(e.get("entry_id", "")))
        if m:
            ids.add(int(m.group(1)))
    return sorted(ids)


def readiness(task, ids, folder, tok, call=api):
    """후보마다 정책 조회를 읽는다. (준비된 id 목록, 요약). 조회 실패도 사유로 센다."""
    ready, by_status, by_missing, rows = [], {}, {}, []
    for cid in ids:
        st, body = call("GET", f"/api/tasks/{task}/candidates/{cid}/access-policy", tok=tok)
        body = body if isinstance(body, dict) else {}
        status = body.get("status") if st == 200 else f"access_policy_http_{st}"
        missing = list(body.get("missing") or []) if st == 200 else []
        ok = st == 200 and body.get("verification_ready") is True
        rows.append({"id": cid, "status": status, "kind": body.get("kind"), "verification_ready": ok, "missing": missing})
        if ok:
            ready.append(cid)
            continue
        by_status[status] = by_status.get(status, 0) + 1
        for m in missing:
            by_missing[m] = by_missing.get(m, 0) + 1
    keep(folder, "readiness.json", {"task": int(task), "rows": rows})
    return ready, {"checked": len(ids), "ready": len(ready), "not_ready": len(ids) - len(ready),
                   "not_ready_by_status": dict(sorted(by_status.items())), "not_ready_by_missing": dict(sorted(by_missing.items())),
                   "ready_ids": ready}


def request_view(page, key):
    return next((v for v in (page or {}).get("verifications") or [] if v.get("request_id") == key), None)


def wait(task, cid, key, tok, clock=time.time, sleep=time.sleep, call=api):
    """요청 하나를 끝까지 본다. (최신 상태, 대기 사유, 시한 초과 여부)를 돌려준다."""
    path = f"/api/product/tasks/{task}/candidates/{cid}/verifications"
    start, last, missing = clock(), {}, None
    while True:
        st, page = call("GET", path, tok=tok)
        view = request_view(page, key) if st == 200 else None
        latest = (view or {}).get("latest") or {}
        if latest:
            last = latest
        state = last.get("process_state")
        if state in TERMINAL:
            return last, missing, False
        waited = clock() - start
        if state == "requested" and waited >= HELD_SECONDS:
            pst, policy = call("GET", f"/api/tasks/{task}/candidates/{cid}/access-policy", tok=tok)
            missing = policy.get("missing") if pst == 200 and isinstance(policy, dict) else [f"access_policy_http_{pst}"]
            if missing:
                return last, missing, False
        if waited >= WAIT_SECONDS:
            return last, missing, True
        sleep(POLL_SECONDS)


def select(task, folder, call=api, tok=None, clock=time.time, sleep=time.sleep):
    tok = tok or token()
    st, body = call("GET", f"/api/report/diagnostic/remediation?task={task}&audience=internal", tok=tok)
    keep(folder, "candidates-before.json", {"status": st, "body": body})
    if st != 200:
        out(select="list_failed", status=st, error=err(body))
        return 9
    ids = candidate_ids((body or {}).get("entries"))
    ready, ready_summary = readiness(task, ids, folder, tok, call=call)
    out(readiness=ready_summary)
    order = ready + ([c for c in ids if c not in ready] if INCLUDE_UNREADY else [])  # 준비된 후보만(설정 시 나머지도 id 오름차순)
    rows, skipped, accepted, odd = [], {}, 0, []
    for cid in order:
        if accepted >= CAP:
            break
        path = f"/api/product/tasks/{task}/candidates/{cid}/verifications"
        gst, page = call("GET", path, tok=tok)
        keep(folder, f"candidate-{cid}-before.json", {"status": gst, "body": page})
        if gst != 200:
            row = {"id": cid, "get_status": gst, "error": err(page)}
            odd.append(f"get:{cid}:{gst}")
            rows.append(row)
            out(**row)
            continue
        key = f"rh-e3-{task}-{cid:04d}"  # 회차·후보로 고정: 다시 돌려도 같은 키(멱등)
        pst, posted = call("POST", path, {"request_id": key, "method": "e3/v1", "evidence_digest": page.get("evidence_digest")}, tok)
        keep(folder, f"candidate-{cid}-post.json", {"status": pst, "body": posted})
        row = {"id": cid, "ready": cid in ready, "automatic_reason": (page.get("automatic") or {}).get("reason"), "post_status": pst}
        if not 200 <= pst < 300:
            row["error"] = err(posted)
            if row["error"] in SKIP_ERRORS:
                skipped[row["error"]] = skipped.get(row["error"], 0) + 1
            else:
                odd.append(f"post:{cid}:{pst}:{row['error']}")
            rows.append(row)
            out(**row)
            continue
        accepted += 1
        latest, missing, timed_out = wait(task, cid, key, tok, clock=clock, sleep=sleep, call=call)
        fst, final = call("GET", path, tok=tok)
        keep(folder, f"candidate-{cid}-final.json", {"status": fst, "body": final})
        row.update(request_id=key, final_state=latest.get("process_state"), verdict=latest.get("verdict"),
                   reason=latest.get("reason"), execution_ref=latest.get("execution_ref"), missing=missing)
        rows.append(row)
        out(**row)
        if timed_out:
            odd.append(f"timeout:{cid}:{latest.get('process_state')}")
            if latest.get("process_state") != "requested":
                break  # 실행 중인 검토가 남았으면 더 보내지 않는다
    verdicts = {}
    for r in rows:
        if r.get("request_id"):
            k = r.get("verdict") or f"{r.get('final_state')}:{r.get('reason')}"
            verdicts[k] = verdicts.get(k, 0) + 1
    summary = {"candidates": len(ids), "readiness": ready_summary, "tried": len(rows), "accepted": accepted,
               "accepted_ready": sum(1 for r in rows if r.get("request_id") and r.get("ready")), "cap_hit": accepted >= CAP,
               "include_unready": INCLUDE_UNREADY,
               "skipped_by_reason": skipped, "verdicts": verdicts,
               "confirmed": sum(1 for r in rows if r.get("verdict") == "confirmed"), "odd": odd}
    keep(folder, "select.json", {"task": int(task), "rows": rows, "summary": summary})
    out(summary=summary)
    return 9 if any(o.startswith("timeout:") and not o.endswith(":requested") for o in odd) else 0


if __name__ == "__main__":
    if len(sys.argv) != 3:
        print(__doc__)
        sys.exit(1)
    sys.exit(select(sys.argv[1], sys.argv[2]))
