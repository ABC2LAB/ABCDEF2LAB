#!/usr/bin/env python3
"""선언에 있는 종류의 '인증 없이 열림' 정책 질문에 선언과 같은 답을 넣고 그 후보를 다시 고른다.
근거: docs/unauthenticated-owner-data-decision.md §6(대본이 답해도 되는 것은 "선언에 있는 종류의 질문에, 선언과 같은 답"뿐).
범위: 처음(12/10)에는 crAPI 흐름 확인용 회차에서만 켰다. D2(감독 D-29, 12/11)부터는 비교 회차에서도 켜고, 선언이 있는 대상 전부
(VAmPI·crAPI)에 쓴다. 선언 없는 대상(NodeGoat)·선언에 없는 종류·기능 수준 질문에는 답하지 않는다(조건·답은 12/10 그대로).

답하는 조건(전부 참일 때만, 하나라도 아니면 넣지 않고 까닭만 센다):
  1. 정책 조회 status=policy_needed · kind=object · missing에 anonymous_open_policy_needed(선언 재사용으로 돈 검토가 세션 없는
     요청에도 열려 제품이 운영자 답을 다시 묻는 경우, 계약 access-policy-confirmation §6)
  2. 관찰 메서드 GET
  3. 관찰 틀(또는 관찰 경로)이 이 회차 선언(--declaration, declaration_dump.py가 제품 선언 API에서 읽은 출력의 마지막 줄
     structure.types — crapi_declaration.py 출력도 같은 꼴)의 종류 하나에만 맞고,
     그 종류의 sharing이 owner_only
답: choice=owner_only(선언과 같은 답), note=대본이 답했다는 표시(NOTE). 선언에 없는 종류·기능 수준 질문·선언과 다른 답은 넣지 않는다.
정답지(evaluation-gt)를 보지 않는다. 정책 메모는 모델 입력에 들어가지 않는다(정책 저널·화면·API만).
다시 고르기: 답한 후보마다 새 요청 키 rh-e3a-<작업>-<후보 4자리>로 e3/v1을 보내 끝까지 기다린다(select_candidates.wait, 시한 같음).
기록: <폴더>/declared-policy-answers.json(후보별 답 여부·까닭·다시 고른 판정, 값 없음) + 후보별 원래 응답 *.json(0600).
값(비밀번호·토큰·객체 ID·경로 원문·응답 원문)은 출력하지 않는다.
첫 고르기(select_candidates.py)가 0으로 안 끝났으면(--select-rc) 제품 API를 하나도 부르지 않고 9로 끝낸다 — 한 번에 후속 검토
하나만 연다는 조건이 깨지지 않게(동찬 #1275 리뷰).
다시 고른 검토는 process_state=completed까지 가야 한다. 시한 초과는 물론, 정책 대기(requested + missing)로 돌아와도 끝나지 않은
것이라 9다(동찬 #1275 리뷰 — 미완료 검토를 지나 이행점검으로 넘어가지 않게).
사용(LOGIN_TXT=로그인 파일, PRODUCT_PORT 기본 48787):
  declared_policy_answer.py <작업> <폴더> --declaration <declaration_dump.py 출력> --select-rc <첫 고르기 종료 코드>
종료: 0 끝(답할 것이 없어도) · 9 이상(첫 고르기 실패, 목록·정책 조회 실패, 답 저장 거절, 다시 고르기 거절·미완료·시한 초과)"""
import json
import os
import re
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from followup_run import api, err, keep, out, token  # 같은 설치의 API 도우미
from select_candidates import TERMINAL as TERMINAL_STATES, candidate_ids, wait

ANSWER_CAP = int(os.environ.get("DECLARED_POLICY_ANSWER_CAP", "3"))
REOPEN = "anonymous_open_policy_needed"
NOTE = ("러너 대본 답(결정안 unauthenticated-owner-data-decision §6): 선언 종류 {type}의 선언과 같은 답 owner_only. "
        "사람이 이 경로를 따져 답한 것이 아니다(평가 회차 러너 대본).")
PLACEHOLDER = re.compile(r"\{[^{}/]+\}")


def load_types(path):
    """선언 출력 마지막 JSON 줄의 structure.types. 못 읽으면 None(답하지 않음)."""
    try:
        last = [ln for ln in open(path, encoding="utf-8").read().splitlines() if ln.strip()][-1]
        types = (json.loads(last).get("structure") or {}).get("types")
    except (OSError, ValueError, IndexError, AttributeError, TypeError):
        return None
    return [t for t in types if isinstance(t, dict)] if isinstance(types, list) else None


def segments(path):
    return str(path or "").split("?", 1)[0].strip("/").split("/")


def is_placeholder(seg):
    return bool(PLACEHOLDER.fullmatch(seg))


def type_matches(obs, t):
    """관찰이 선언 종류 t의 조회 틀에 맞는지(대본 쪽 보수적 맞춤 — 맞는 종류가 정확히 하나일 때만 답한다).
    질의 ID 종류: 관찰 틀이나 관찰 경로(질의 뺌)가 고정 조회 경로와 같음. 경로 ID 종류: 관찰 틀이 칸마다 같거나 둘 다 자리표시({…}),
    아니면 관찰 경로가 자리표시 하나만 있는 조회 틀에 그 자리만 다른 낱말 하나로 맞음."""
    read = t.get("read") if isinstance(t.get("read"), dict) else {}
    tpl = str(read.get("path_template") or "")
    if not tpl.startswith("/"):
        return False
    if read.get("id_query"):
        return obs.get("template") == tpl or str(obs.get("path") or "").split("?", 1)[0] == tpl
    ts = segments(tpl)
    ot = segments(obs.get("template"))
    if len(ot) == len(ts) and all(a == b or (is_placeholder(a) and is_placeholder(b)) for a, b in zip(ot, ts)):
        return True
    op = segments(obs.get("path"))
    holes = sum(1 for b in ts if is_placeholder(b))
    return (holes == 1 and len(op) == len(ts)
            and all(a == b or (is_placeholder(b) and a != "" and not is_placeholder(a)) for a, b in zip(op, ts)))


def decide(body, types):
    """(답할 종류 이름 또는 None, 까닭). 까닭은 고정 낱말(값 없음)."""
    if body.get("status") != "policy_needed":
        return None, "not_policy_needed"
    if body.get("kind") != "object":
        return None, "not_object"
    if REOPEN not in (body.get("missing") or []):
        return None, "not_anonymous_open_reopen"
    obs = body.get("observation") if isinstance(body.get("observation"), dict) else {}
    if obs.get("method") != "GET":
        return None, "not_get"
    if not body.get("evidence_digest"):
        return None, "evidence_digest_missing"
    if types is None:
        return None, "declaration_unreadable"
    matched = [t for t in types if type_matches(obs, t)]
    if len(matched) != 1:
        return None, f"declared_type_matches_{min(len(matched), 2)}"
    if matched[0].get("sharing") != "owner_only":
        return None, "declared_not_owner_only"
    return str(matched[0].get("type") or ""), "declared_owner_only"


def run(task, folder, decl_path, call=api, tok=None, clock=None, sleep=None, select_rc=0):
    if select_rc != 0:  # 첫 고르기가 안 끝난 검토를 남겼을 수 있다 — 답·다시 고르기를 보내지 않는다
        summary = {"skipped": "first_select_failed", "select_rc": select_rc, "answered": 0, "answered_ids": [],
                   "reselected": 0, "confirmed_after_script_answer": 0, "odd": [f"first_select_rc:{select_rc}"]}
        keep(folder, "declared-policy-answers.json", {"task": int(task), "rows": [], "summary": summary})
        out(summary=summary)
        return 9
    tok = tok or token()
    types = load_types(decl_path)
    st, report = call("GET", f"/api/report/diagnostic/remediation?task={task}&audience=internal", tok=tok)
    if st != 200:
        out(answer="list_failed", status=st, error=err(report))
        return 9
    ids = candidate_ids((report or {}).get("entries"))
    rows, by_reason, odd = [], {}, []
    answered = 0
    # 이상이 하나라도 나면(조회 실패·답 거절·다시 고르기 거절·다시 고른 검토가 completed로 안 끝남) 거기서 멈춘다 — 열린 검토가 남았을 수
    # 있으니 뒤 후보에는 정책 POST도 재검증 POST도 보내지 않는다(동찬·jsang #1275 재검토: 한 번에 후속 검토 하나). 이상이면 어차피 9다.
    for cid in ids:
        if odd:
            by_reason["stopped_after_odd"] = by_reason.get("stopped_after_odd", 0) + 1
            continue
        pst, body = call("GET", f"/api/tasks/{task}/candidates/{cid}/access-policy", tok=tok)
        if pst != 200 or not isinstance(body, dict):
            odd.append(f"policy_get:{cid}:{pst}")
            continue
        name, why = decide(body, types)
        by_reason[why] = by_reason.get(why, 0) + 1
        if name is None:
            continue
        if answered >= ANSWER_CAP:
            by_reason["answer_cap"] = by_reason.get("answer_cap", 0) + 1
            continue
        keep(folder, f"candidate-{cid}-policy-before.json", {"status": pst, "body": body})
        row = {"id": cid, "declared_type": name, "choice": "owner_only", "by": "runner_script"}
        ast, saved = call("POST", f"/api/tasks/{task}/candidates/{cid}/access-policy",
                          {"evidence_digest": body["evidence_digest"], "choice": "owner_only", "note": NOTE.format(type=name)}, tok)
        keep(folder, f"candidate-{cid}-policy-answer.json", {"status": ast, "body": saved})
        row["answer_status"] = ast
        policy = (saved or {}).get("policy") if isinstance(saved, dict) else None
        if ast != 200 or not isinstance(policy, dict) or policy.get("choice") != "owner_only":
            row["error"] = err(saved)
            odd.append(f"answer:{cid}:{ast}:{row['error']}")
            rows.append(row)
            out(**row)
            continue
        answered += 1
        row["answered"] = True  # 제품이 대본 답(owner_only)을 저장함 — 다시 고르기가 실패해도 이 후보의 뒤 확정은 대본 답으로 난 것
        path = f"/api/product/tasks/{task}/candidates/{cid}/verifications"
        gst, page = call("GET", path, tok=tok)
        key = f"rh-e3a-{task}-{cid:04d}"  # 답 뒤 다시 고르기: 첫 고르기(rh-e3-)와 다른 키, 다시 돌려도 같은 키(멱등)
        vst, posted = call("POST", path, {"request_id": key, "method": "e3/v1", "evidence_digest": (page or {}).get("evidence_digest")}, tok) \
            if gst == 200 else (gst, page)
        keep(folder, f"candidate-{cid}-reselect-post.json", {"status": vst, "body": posted})
        row["reselect_status"] = vst
        if not 200 <= vst < 300:
            row["error"] = err(posted)
            odd.append(f"reselect:{cid}:{vst}:{row['error']}")
            rows.append(row)
            out(**row)
            continue
        kw = {k: v for k, v in (("clock", clock), ("sleep", sleep)) if v is not None}
        latest, missing, timed_out = wait(task, cid, key, tok, call=call, **kw)
        fst, final = call("GET", path, tok=tok)
        keep(folder, f"candidate-{cid}-reselect-final.json", {"status": fst, "body": final})
        row.update(request_id=key, final_state=latest.get("process_state"), verdict=latest.get("verdict"),
                   reason=latest.get("reason"), execution_ref=latest.get("execution_ref"), missing=missing)
        if timed_out:
            odd.append(f"timeout:{cid}:{latest.get('process_state')}")
        elif latest.get("process_state") != "completed":  # 정책 대기로 돌아옴·실패 등 — 끝나지 않았거나 실패한 검토(뒤 후보는 위에서 멈춤)
            odd.append(f"reselect_not_completed:{cid}:{latest.get('process_state')}:{','.join(map(str, missing or []))}")
        rows.append(row)
        out(**row)
    summary = {"candidates": len(ids), "declaration_read": types is not None, "by_reason": dict(sorted(by_reason.items())),
               "answered": answered, "answered_ids": [r["id"] for r in rows if r.get("answered")],
               "reselected": sum(1 for r in rows if r.get("request_id")),
               "confirmed_after_script_answer": sum(1 for r in rows if r.get("verdict") == "confirmed"), "odd": odd}
    keep(folder, "declared-policy-answers.json", {"task": int(task), "rows": rows, "summary": summary})
    out(summary=summary)
    return 9 if odd else 0


if __name__ == "__main__":
    args = sys.argv[1:]
    if len(args) != 6 or args[2] != "--declaration" or args[4] != "--select-rc" or not re.fullmatch(r"[0-9]+", args[5]):
        print(__doc__)
        sys.exit(1)
    sys.exit(run(args[0], args[1], args[3], select_rc=int(args[5])))
