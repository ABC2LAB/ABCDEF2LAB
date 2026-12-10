#!/usr/bin/env python3
"""B2 재현 층(llm/v2 세션) 회차: 선택 검증 회차가 끝난 작업에서 후보를 골라 세션을 하나씩 열고 끝까지 진행한다(작업 76, 12/11 민준 요청).

설치 조건: api 컨테이너 환경에 JINDO_SELECTED_VERIFY_SESSION=1(기본 꺼짐, 꺼져 있으면 POST가 409 candidate_session_disabled).
상한(라운드 3·대상 요청 9·모델 호출 6·900초·같은 요청 반복 2)은 제품이 preparation 환경 JINDO_SELECTED_VERIFY_MAX_*로 지킨다.

고르는 규칙은 기계 규칙이고 정답지를 보지 않는다(select_candidates.py와 같다): 원본 작업 조치 목록의 후보(candidate-N)를 id 오름차순으로
보며, 이력 조회의 automatic.reason이 selected_verification_required인 후보에만 llm/v2를 보낸다. 제품이 받은(2xx) 것만 세서 대상마다
최대 SESSION_CAP개(기본 3). 거절은 사유(error)별로 센다(접근통제 후보는 e3/v1 쪽이라 409 등).
계정 붙은 원본은 생성 단계에서 거절되지 않는다: 2xx로 열리고 분석 모델을 한 번 부른 뒤 completed·insufficient·사유
candidate_account_verification_unavailable로 끝난다(계정 검사는 계획·승인 처리에만 있다). 이렇게 끝난 세션(승인 라운드 0)은
SESSION_CAP에서 빼고 요약 blocked_by_reason에 따로 센다. 모델 호출이 한 번씩 들므로 그 수에 따로 상한 SESSION_BLOCKED_CAP(기본 10)을
두고, 닿으면 그 대상은 멈춘다(요약 blocked_cap_hit, 이상이 아닌 정상 종료).
세션 하나가 끝날 때까지 기다린 뒤 다음 후보로 간다(E② Host는 실행 하나만 연다).

세션 진행(scripts/eval/selected_session_product_acceptance.py의 wait_session·plan_round·approve_and_conclude와 같은 순서):
  분석 준비(analysis_ready, 앞 검토와 다른 검토 digest) 또는 끝 상태가 될 때까지 기다린다.
  - session.next = plan_round: 라운드 계획(POST …/plan {review_digest}) → 승인(POST …/decision {plan_digest, approved}) → 다시 기다림.
    SESSION_MAX_ROUNDS(기본 3, 제품 상한과 같게 둔다)번 승인한 뒤에도 계획을 묻으면 더 승인하지 않고 취소한다(round_guard).
  - session.next = await_operator(업무 질문): 답을 꾸미지 않고 취소(POST …/cancel {})하고 "운영자 질문에서 멈춤"(operator_question)으로 적는다.
  - 계획이 거절되면(예산·검토 바뀜 등) 그 사유를 적고 취소한다.
  - completed면 latest.verdict(모델 권고 표시: model_supported·model_refuted 등)와 session.final_verdict 요약, 사용량(session.usage)을 남긴다.
    모델 권고는 E③ 확정이 아니다.
결과 불명 요청을 다시 보내지 않는다: 생성 응답이 불명확하거나 취소 완료가 확인되지 않으면 더 열지 않는다.
시한 안에 안 끝난 세션이 송신 단계(approved·running·evidence_ready·assessing)에 있어도 더 열지 않고 멈춘다.

값(비밀번호·토큰·경로·질의·digest·응답 원문·토큰 수)은 공개 출력·요약에 남기지 않는다. 원래 응답은 <폴더>/*.json(0600).
사용(LOGIN_TXT=로그인 파일, PRODUCT_PORT 기본 48787): session_candidates.py <작업> <폴더>
출력: 후보마다 한 줄 + 마지막 요약 한 줄(JSON). <폴더>/sessions.json에 같은 내용.
종료: 0 끝(받은 것이 0개여도) · 9 이상(목록을 못 읽음, 생성·취소 결과 불명, 송신 단계 시한 초과, 세션 진행 API 예상 밖 거절)"""
import os
import re
import sys
import time

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from followup_run import api, err, keep, out, token  # 같은 설치의 API 도우미
from select_candidates import candidate_ids  # 후보 목록 규칙은 e3/v1 고르기와 같다

METHOD = "llm/v2"
CAP = min(3, max(0, int(os.environ.get("SESSION_CAP", "3"))))
# 계정 붙은 원본이라 계획 없이 끝난 세션 수의 상한(감독 D-7). 이런 세션은 재현 라운드가 없어 CAP에서 빼지만 모델 호출은 한 번씩 든다.
BLOCKED_CAP = max(0, int(os.environ.get("SESSION_BLOCKED_CAP", "10")))
BLOCKED_REASON = "candidate_account_verification_unavailable"
MAX_ROUNDS = min(3, max(0, int(os.environ.get("SESSION_MAX_ROUNDS", "3"))))
WAIT_SECONDS = int(os.environ.get("SESSION_WAIT_SECONDS", "900"))  # 한 번 기다리는 시한(세션 기본 상한 900초와 같다)
POLL_SECONDS = 3
SELECTION_REASON = "selected_verification_required"
TERMINAL = ("completed", "failed", "cancelled", "expired", "rejected")
# 시한을 넘겨도 닫고 다음 후보로 갈 수 있는 송신 전 상태. 그 밖(송신 단계 approved·running·evidence_ready·assessing, 못 읽음)은
# 송신이 끝났는지 모르므로(결과 불명) 다음 세션을 열지 않는다.
BEFORE_SEND = ("analysis_ready", "requested", "checking_stored_evidence")
SAFE_LABEL = re.compile(r"[a-z][a-z0-9_]{0,79}\Z")


def label(value):
    """공개 집계에는 제품의 짧은 상태 코드만 싣는다. 원문은 0600 응답 파일에 남긴다."""
    return value if isinstance(value, str) and SAFE_LABEL.fullmatch(value) else "unclassified"


def error_code(body):
    return label(err(body))


def session_path(task, cid):
    return f"/api/product/tasks/{task}/candidates/{cid}/verifications"


def find_item(page, key=None, vid=None):
    """이력 조회의 세션 항목: vid를 주면 서버 id로, 아니면 우리 요청 키(request_id)로 찾는다."""
    items = page.get("verifications") if isinstance(page, dict) else None
    for item in items if isinstance(items, list) else []:
        if not isinstance(item, dict):
            continue
        if (vid is not None and item.get("id") == vid) or (vid is None and item.get("request_id") == key):
            return item
    return None


def wait_session(task, cid, vid, tok, seen_review, clock=time.monotonic, sleep=time.sleep, call=api):
    """세션이 새 분석 준비(앞 검토 digest와 다름) 또는 끝 상태가 될 때까지 본다. (항목, 시한 초과 여부)."""
    start, last = clock(), None
    while True:
        st, page = call("GET", session_path(task, cid), tok=tok)
        item = find_item(page, vid=vid) if st == 200 else None
        if item:
            last = item
            state = (item.get("latest") or {}).get("process_state")
            review = (item.get("session") or {}).get("review_digest")
            if state in TERMINAL or state == "analysis_ready" and review and review != seen_review:
                return item, False
        if clock() - start >= WAIT_SECONDS:
            return last or {}, True
        sleep(POLL_SECONDS)


def usage_of(item):
    u = (item.get("session") or {}).get("usage") or {}
    # 원래 응답 파일에는 토큰 수가 있지만 표준 출력과 sessions.json에는 남기지 않는다.
    return {k: u[k] for k in ("rounds", "target_requests", "model_calls", "cost_usd_micros", "elapsed_seconds")
            if isinstance(u.get(k), int) and not isinstance(u[k], bool)}


def final_of(item):
    f = (item.get("session") or {}).get("final_verdict") or {}
    return {k: label(f[k]) for k in ("verdict", "model_verdict", "blocked_reason", "evidence_gate") if f.get(k)} | (
        {"sources": len(f.get("sources") or [])} if f else {})


def cancel(task, cid, vid, folder, tok, call, n):
    st, body = call("POST", f"{session_path(task, cid)}/{vid}/cancel", {}, tok)
    keep(folder, f"candidate-{cid}-cancel-{n}.json", {"status": st, "body": body})
    return st, label(body.get("process_state")) if isinstance(body, dict) and body.get("process_state") else None


def drive(task, cid, vid, folder, tok, call, clock, sleep):
    """세션 하나를 끝까지 진행한다. 결과 칸(dict)을 돌려준다. stop=True면 다음 세션을 열지 않는다."""
    row, seen, approved, n = {"rounds_approved": 0}, None, 0, 0
    while True:
        item, timed_out = wait_session(task, cid, vid, tok, seen, clock=clock, sleep=sleep, call=call)
        n += 1
        keep(folder, f"candidate-{cid}-wait-{n}.json", item)
        latest, session = item.get("latest") or {}, item.get("session") or {}
        state = latest.get("process_state")
        if timed_out:
            row.update(final_state=label(state) if state else None, timeout=True, usage=usage_of(item), stop=state not in BEFORE_SEND)
            if not row["stop"]:
                row["cancel_status"], row["cancel_state"] = cancel(task, cid, vid, folder, tok, call, n)
                row["stop"] = row["cancel_status"] != 200 or row["cancel_state"] != "cancelled"
            return row
        if state in TERMINAL:
            row.update(final_state=state, reason=label(latest["reason"]) if latest.get("reason") else None,
                       verdict=label(latest["verdict"]) if latest.get("verdict") else None, final=final_of(item),
                       usage=usage_of(item))
            return row
        seen = session.get("review_digest")
        nxt = session.get("next")
        if nxt == "await_operator":
            row.update(stopped_at="operator_question", questions=len(session.get("business_questions") or []))
        elif nxt != "plan_round":
            row.update(stopped_at="unexpected_next", odd=True)
        elif approved >= MAX_ROUNDS:
            row.update(stopped_at="round_guard")
        else:
            pst, planned = call("POST", f"{session_path(task, cid)}/{vid}/plan", {"review_digest": seen}, tok)
            keep(folder, f"candidate-{cid}-plan-{approved + 1}.json", {"status": pst, "body": planned})
            plan = (planned or {}) if isinstance(planned, dict) else {}
            if pst != 200 or plan.get("process_state") != "awaiting_approval" or not plan.get("plan_digest"):
                row.update(stopped_at=f"plan_refused:{pst}:{error_code(planned)}")
            else:
                actions = (plan.get("plan") or {}).get("actions") or []
                dst, decided = call("POST", f"{session_path(task, cid)}/{vid}/decision",
                                    {"plan_digest": plan["plan_digest"], "decision": "approved"}, tok)
                keep(folder, f"candidate-{cid}-decision-{approved + 1}.json", {"status": dst, "body": decided})
                if dst != 200 or (decided or {}).get("process_state") != "approved":
                    row.update(stopped_at=f"decision_refused:{dst}:{error_code(decided)}", odd=True)
                else:
                    approved += 1
                    row["rounds_approved"] = approved
                    row.setdefault("planned_requests", []).append({"actions": len(actions),
                                                                   "max_requests": (plan.get("plan") or {}).get("max_requests")})
                    continue
        # 여기 오면 분석 준비에서 멈춘다: 닫고 결과를 남긴다.
        row["cancel_status"], row["cancel_state"] = cancel(task, cid, vid, folder, tok, call, n)
        fst, page = call("GET", session_path(task, cid), tok=tok)
        final = find_item(page, vid=vid) if fst == 200 else None
        observed_state = ((final or {}).get("latest") or {}).get("process_state")
        row.update(final_state=label(observed_state) if observed_state else row["cancel_state"],
                   usage=usage_of(final or item))
        row["stop"] = (row["cancel_status"] != 200 or row["cancel_state"] != "cancelled" or
                       fst == 200 and row["final_state"] != "cancelled")
        if row["stop"]:
            row["odd"] = True
        return row


def account_blocked(row):
    """계정 붙은 원본이라 계획 없이 끝난 세션인가: completed + 사유 candidate_account_verification_unavailable + 승인 라운드 0."""
    return row.get("final_state") == "completed" and row.get("reason") == BLOCKED_REASON and row.get("rounds_approved") == 0


def run(task, folder, call=api, tok=None, clock=time.monotonic, sleep=time.sleep):
    if not re.fullmatch(r"[1-9][0-9]*", str(task)):
        out(sessions="invalid_task")
        return 9
    tok = tok or token()
    st, body = call("GET", f"/api/report/diagnostic/remediation?task={task}&audience=internal", tok=tok)
    keep(folder, "candidates-before.json", {"status": st, "body": body})
    if st != 200:
        out(sessions="list_failed", status=st, error=error_code(body))
        return 9
    ids = candidate_ids((body or {}).get("entries"))
    rows, not_selected, refused, odd, accepted = [], {}, {}, [], 0
    blocked, blocked_cap_hit = {}, False
    for cid in ids:
        if accepted >= CAP:
            break
        gst, page = call("GET", session_path(task, cid), tok=tok)
        keep(folder, f"candidate-{cid}-before.json", {"status": gst, "body": page})
        if gst != 200 or not isinstance(page, dict):
            odd.append(f"get:{cid}:{gst}")
            rows.append({"id": cid, "get_status": gst, "error": error_code(page)})
            out(**rows[-1])
            continue
        reason = label((page.get("automatic") or {}).get("reason") or "none")
        if reason != SELECTION_REASON:
            not_selected[reason] = not_selected.get(reason, 0) + 1
            continue
        key = f"rh-v2-{task}-{cid:04d}"  # 회차·후보로 고정: 다시 돌려도 같은 키(멱등)
        item = find_item(page, key=key)
        row = {"id": cid}
        if item:
            row["reused"] = True  # 이전 응답을 잃었어도 같은 생성 요청을 다시 보내지 않는다.
        elif page.get("truncated"):
            odd.append(f"history_truncated:{cid}")
            row["error"] = "history_truncated"
            rows.append(row)
            out(**row)
            break  # 이력 밖의 같은 키를 배제할 수 없다.
        else:
            pst, posted = call("POST", session_path(task, cid), {"request_id": key, "method": METHOD,
                                                                "evidence_digest": page.get("evidence_digest")}, tok)
            keep(folder, f"candidate-{cid}-post.json", {"status": pst, "body": posted})
            row["post_status"] = pst
            if not 200 <= pst < 300:
                row["error"] = error_code(posted)
                rows.append(row)
                out(**row)
                if pst == 0 or pst >= 500:
                    # 서버는 생성 커밋 뒤 예약 실패에도 503을 돌릴 수 있다. 다음 세션을 열지 않는다.
                    odd.append(f"post_unconfirmed:{cid}:{pst}")
                    break
                refused[row["error"]] = refused.get(row["error"], 0) + 1
                if row["error"] == "verification_already_pending":
                    odd.append(f"other_verification_pending:{cid}")
                    break  # 다른 요청 키의 활성 검토가 남았을 수 있다.
                continue
            item = find_item(posted, key=key)
            if not item or not item.get("id"):
                fst, again = call("GET", session_path(task, cid), tok=tok)
                item = find_item(again, key=key) if fst == 200 else None
        if not item or not item.get("id") or item.get("method") != METHOD:
            odd.append(f"created_unreadable:{cid}")
            row["error"] = "created_unreadable"
            rows.append(row)
            out(**row)
            break  # 연 세션을 못 찾으면 진행 중일 수 있어 더 열지 않는다
        row.update(request_id=key, **drive(task, cid, item["id"], folder, tok, call, clock, sleep))
        if account_blocked(row):
            row["blocked"] = True  # 재현 라운드 없이 끝남: 상한(CAP)에 세지 않는다
            blocked[BLOCKED_REASON] = blocked.get(BLOCKED_REASON, 0) + 1
            # 모델 호출만 쓰고 라운드가 없는 세션이 따로 둔 상한에 닿으면 이 대상은 여기서 멈춘다(이상 아닌 정상 종료).
            blocked_cap_hit = sum(blocked.values()) >= BLOCKED_CAP
        else:
            accepted += 1
        rows.append(row)
        out(**row)
        if row.get("odd"):
            odd.append(f"session:{cid}:{row.get('stopped_at') or row.get('final_state')}")
        if row.get("timeout"):
            odd.append(f"timeout:{cid}:{row.get('final_state')}")
        if row.get("stop"):
            if not row.get("timeout"):
                odd.append(f"cancel_unconfirmed:{cid}")
            break  # 취소 또는 종료가 확인되지 않은 세션이 남았으면 더 열지 않는다
        if blocked_cap_hit:
            break
    opened = [r for r in rows if r.get("request_id")]
    sessions = [r for r in opened if not r.get("blocked")]
    verdicts, stopped = {}, {}
    for r in sessions:
        k = r.get("verdict") or f"{r.get('final_state')}:{r.get('reason') or ''}"
        verdicts[k] = verdicts.get(k, 0) + 1
        if r.get("stopped_at"):
            stopped[r["stopped_at"]] = stopped.get(r["stopped_at"], 0) + 1
    total = {}
    for r in opened:  # 사용량은 막힌 세션의 모델 호출까지 센다
        for k, v in (r.get("usage") or {}).items():
            if isinstance(v, int):
                total[k] = total.get(k, 0) + v
    summary = {"candidates": len(ids), "not_selected_by_reason": dict(sorted(not_selected.items())), "accepted": accepted,
               "cap_hit": accepted >= CAP, "refused_by_reason": dict(sorted(refused.items())),
               "blocked_by_reason": dict(sorted(blocked.items())), "blocked_cap_hit": blocked_cap_hit, "verdicts": verdicts,
               "stopped_by_reason": stopped, "model_supported": sum(1 for r in sessions if r.get("verdict") == "model_supported"),
               "model_refuted": sum(1 for r in sessions if r.get("verdict") == "model_refuted"), "usage_total": total, "odd": odd}
    keep(folder, "sessions.json", {"task": int(task), "rows": rows, "summary": summary})
    out(summary=summary)
    return 9 if odd else 0


if __name__ == "__main__":
    if len(sys.argv) != 3:
        print(__doc__)
        sys.exit(1)
    sys.exit(run(sys.argv[1], sys.argv[2]))
