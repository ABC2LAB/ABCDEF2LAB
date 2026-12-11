#!/usr/bin/env python3
"""chain/session_candidates.py 시험(가짜 제품 API, 합성 값 — 실제 설치·대상·모델 없음).
고르는 조건(선택 검증 대기 후보만·id 순서·받은 것만 상한), 세션 요청 모양, 라운드 계획·승인 반복, 업무 질문에서 취소, 라운드 상한,
계획 거절, 거절 사유별 집계, 시한 초과(송신 전이면 닫고 넘어감·송신 단계면 더 열지 않음), 출력에 값(경로·digest)이 안 나오는지 본다.
사용: python3 -I -B tests/session_candidates_test.py"""
import contextlib
import io
import json
import os
import stat
import sys
import tempfile

H = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
sys.path.insert(0, os.path.join(H, "chain"))
import session_candidates as sc  # noqa: E402

TASK = 7
FAILS = []
SUPPORTED = [("analysis_ready", "plan_round", "rev-a"), ("completed", "model_supported")]
ACCOUNT = [("completed", "insufficient", "candidate_account_verification_unavailable")]  # 계정 붙은 원본(서버 실제 모양)
USAGE = {"rounds": 1, "target_requests": 1, "model_calls": 2, "input_tokens": 900, "output_tokens": 120, "cost_usd_micros": 1500,
         "elapsed_seconds": 40}


class Fake:
    """후보마다 세션 단계 목록(stages)을 승인할 때마다 한 칸씩 넘긴다. 취소하면 cancelled."""

    def __init__(self, candidates, post_errors=None, plan_status=200, plan_error="", list_status=200):
        self.candidates = candidates  # cid → (automatic reason, stages)
        self.post_errors = post_errors or {}
        self.plan_status, self.plan_error, self.list_status = plan_status, plan_error, list_status
        self.sessions, self.posts, self.plans, self.decisions, self.cancels, self.calls = {}, [], [], [], [], []

    def item(self, cid):
        s = self.sessions[cid]
        if s["cancelled"]:
            return {"id": s["id"], "request_id": s["key"], "method": "llm/v2", "latest": {"process_state": "cancelled", "reason": "user_cancelled"},
                    "session": {"usage": dict(USAGE, rounds=s["i"])}}
        stage = s["stages"][min(s["i"], len(s["stages"]) - 1)]
        state = stage[0]
        if state == "completed":
            # 셋째 칸이 있으면 프로그램이 세션을 끝낸 고정 사유다(계정 붙은 원본: 서버 candidate_session_round_test.go account-bound —
            # 생성 2xx → 모델 한 번 → completed·insufficient·candidate_account_verification_unavailable, final_verdict.blocked_reason 같은 값).
            reason = stage[2] if len(stage) > 2 else "session_concluded"
            final = {"verdict": stage[1], "model_verdict": stage[1], "evidence_gate": "passed",
                     "claim": "secret claim text /api/secret-path", "sources": [{}, {}]}
            if len(stage) > 2:
                final = {"verdict": stage[1], "model_verdict": stage[1], "blocked_reason": reason, "sources": []}
            return {"id": s["id"], "request_id": s["key"], "method": "llm/v2",
                    "latest": {"process_state": "completed", "verdict": stage[1], "reason": reason},
                    "session": {"usage": dict(USAGE, rounds=s["i"], model_calls=1) if len(stage) > 2 else USAGE,
                                "review_digest": "rev-final", "final_verdict": final}}
        session = {"usage": dict(USAGE, rounds=s["i"])}
        if state == "analysis_ready":
            session.update(next=stage[1], review_digest=stage[2], business_questions=["q?"] if stage[1] == "await_operator" else [])
        latest = {"process_state": state}
        if state in sc.TERMINAL and len(stage) > 2:
            latest["reason"] = stage[2]
        return {"id": s["id"], "request_id": s["key"], "method": "llm/v2", "latest": latest, "session": session}

    def __call__(self, method, path, body=None, tok=None):
        self.calls.append((method, path))
        if path.startswith("/api/report/diagnostic/remediation"):
            entries = [{"entry_id": f"candidate-{c}"} for c in self.candidates] + [{"entry_id": "other-1"}]
            return self.list_status, {"entries": entries} if self.list_status == 200 else {"error": "report_unavailable"}
        cid = int(path.split("/candidates/")[1].split("/")[0])
        reason, stages = self.candidates[cid]
        if path.endswith("/verifications") and method == "GET":
            page = {"evidence_digest": f"ev-secret-{cid}", "automatic": {"reason": reason}, "verifications": []}
            if cid in self.sessions:
                page["verifications"] = [self.item(cid)]
            return 200, page
        if path.endswith("/verifications") and method == "POST":
            self.posts.append((cid, body))
            if cid in self.post_errors:
                return 409, {"error": self.post_errors[cid]}
            self.sessions[cid] = {"id": f"9{cid:03d}", "key": body["request_id"], "stages": stages, "i": 0, "cancelled": False}
            return 201, {"verifications": [self.item(cid)]}
        s = self.sessions[cid]
        if path.endswith("/plan"):
            self.plans.append((cid, body))
            if self.plan_status != 200:
                return self.plan_status, {"error": self.plan_error}
            return 200, {"process_state": "awaiting_approval", "plan_digest": "plan-secret-digest",
                         "plan": {"actions": [{"path": "/api/secret-path", "query": {"q": "secret-value"}}], "max_requests": 1}}
        if path.endswith("/decision"):
            self.decisions.append((cid, body))
            s["i"] += 1
            return 200, {"process_state": "approved"}
        if path.endswith("/cancel"):
            self.cancels.append((cid, body))
            s["cancelled"] = True
            return 200, {"process_state": "cancelled"}
        raise AssertionError(f"모르는 호출 {method} {path}")


def run(fake, clock=None, directory=None):
    d = directory or tempfile.mkdtemp()
    buf = io.StringIO()
    with contextlib.redirect_stdout(buf):
        rc = sc.run(TASK, os.path.join(d, "s"), call=fake, tok="t", clock=clock or (lambda: 0), sleep=lambda s: None)
    path = os.path.join(d, "s", "sessions.json")
    data = json.load(open(path)) if os.path.exists(path) else None
    return rc, (data or {}).get("summary"), (data or {}).get("rows"), buf.getvalue()


def check(name, cond, detail=""):
    print(("ok   " if cond else "FAIL ") + name + ("" if cond else f" — {detail}"))
    if not cond:
        FAILS.append(name)


def no_values(name, out):
    leaked = [v for v in ("ev-secret", "plan-secret", "secret-path", "secret-value", "rev-a", "secret claim",
                          "input_tokens", "output_tokens") if v in out]
    check(name + " no values in stdout", not leaked, leaked)


# 1. 한 라운드 계획·승인 뒤 모델 권고로 끝남: 요청 모양, 계획·승인 본문, 결과 칸
f = Fake({3: (sc.SELECTION_REASON, SUPPORTED)})
rc, s, rows, out = run(f)
check("supported rc", rc == 0, rc)
check("supported post body", f.posts == [(3, {"request_id": f"rh-v2-{TASK}-0003", "method": "llm/v2", "evidence_digest": "ev-secret-3"})], f.posts)
check("supported plan body", f.plans == [(3, {"review_digest": "rev-a"})], f.plans)
check("supported decision body", f.decisions == [(3, {"plan_digest": "plan-secret-digest", "decision": "approved"})], f.decisions)
check("supported row", rows[0]["verdict"] == "model_supported" and rows[0]["rounds_approved"] == 1 and rows[0]["final"]["sources"] == 2
      and rows[0]["usage"]["model_calls"] == 2 and rows[0]["planned_requests"] == [{"actions": 1, "max_requests": 1}] and not f.cancels, rows)
check("supported summary", s["accepted"] == 1 and s["model_supported"] == 1 and s["verdicts"] == {"model_supported": 1}
      and s["usage_total"]["cost_usd_micros"] == 1500 and s["odd"] == [], s)
no_values("supported", out)
no_values("supported sessions.json", json.dumps({"rows": rows, "summary": s}))
with tempfile.TemporaryDirectory() as directory:
    run(Fake({3: (sc.SELECTION_REASON, SUPPORTED)}), directory=directory)
    files = [os.path.join(directory, "s", name) for name in os.listdir(os.path.join(directory, "s"))]
    check("response files mode 0600", bool(files) and all(stat.S_IMODE(os.stat(path).st_mode) == 0o600 for path in files), files)

# 2. 고르기: 선택 검증 대기가 아닌 후보는 보내지 않고 사유별로 세며, 거절은 사유별로 세고 다음으로 넘어가고, 받은 것만 상한까지.
#    계정 붙은 원본(2)은 409가 아니라 2xx로 열려 completed·insufficient로 끝나고, 상한에 세지 않고 blocked_by_reason에 센다.
f = Fake({1: ("access_review_required", SUPPORTED), 2: (sc.SELECTION_REASON, ACCOUNT), 4: (sc.SELECTION_REASON, SUPPORTED),
          5: (sc.SELECTION_REASON, SUPPORTED), 6: (sc.SELECTION_REASON, SUPPORTED), 8: (sc.SELECTION_REASON, SUPPORTED),
          9: (sc.SELECTION_REASON, SUPPORTED), 10: (None, SUPPORTED)},
         post_errors={5: "candidate_session_disabled"})
rc, s, rows, _ = run(f)
check("select rc", rc == 0, rc)
check("select order and cap", [c for c, _ in f.posts] == [2, 4, 5, 6, 8] and s["accepted"] == 3 and s["cap_hit"], f.posts)
check("select refused by reason", s["refused_by_reason"] == {"candidate_session_disabled": 1}, s)
check("select blocked by reason", s["blocked_by_reason"] == {sc.BLOCKED_REASON: 1} and not s["blocked_cap_hit"], s)
check("select not selected by reason", s["not_selected_by_reason"] == {"access_review_required": 1}, s)
check("select never posts unselected", all(c not in (1, 9, 10) for c, _ in f.posts), f.posts)

# 3. 업무 질문(await_operator): 답을 꾸미지 않고 빈 본문으로 취소, '운영자 질문에서 멈춤'
f = Fake({3: (sc.SELECTION_REASON, [("analysis_ready", "await_operator", "rev-a")])})
rc, s, rows, out = run(f)
check("operator rc", rc == 0, rc)
check("operator cancel", f.cancels == [(3, {})] and not f.plans and not f.decisions, (f.cancels, f.plans))
check("operator row", rows[0]["stopped_at"] == "operator_question" and rows[0]["questions"] == 1 and rows[0]["final_state"] == "cancelled", rows)
check("operator summary", s["stopped_by_reason"] == {"operator_question": 1} and s["verdicts"] == {"cancelled:": 1}, s)
no_values("operator", out)

# 4. 두 라운드: 새 검토 digest마다 계획·승인
f = Fake({3: (sc.SELECTION_REASON, [("analysis_ready", "plan_round", "rev-a"), ("analysis_ready", "plan_round", "rev-b"),
                                     ("completed", "model_refuted")])})
rc, s, rows, _ = run(f)
check("two rounds", rc == 0 and rows[0]["rounds_approved"] == 2 and [b["review_digest"] for _, b in f.plans] == ["rev-a", "rev-b"]
      and s["model_refuted"] == 1, (rows, f.plans))

# 5. 라운드 상한: 상한만큼 승인한 뒤 또 계획을 물으면 승인하지 않고 취소
old = sc.MAX_ROUNDS
sc.MAX_ROUNDS = 1
f = Fake({3: (sc.SELECTION_REASON, [("analysis_ready", "plan_round", "rev-a"), ("analysis_ready", "plan_round", "rev-b")])})
rc, s, rows, _ = run(f)
sc.MAX_ROUNDS = old
check("round guard", rc == 0 and len(f.decisions) == 1 and f.cancels == [(3, {})] and rows[0]["stopped_at"] == "round_guard", (rows, f.decisions))

# 6. 계획 거절(예산 등): 사유를 적고 취소, 이상으로 세지 않음
f = Fake({3: (sc.SELECTION_REASON, SUPPORTED)}, plan_status=409, plan_error="candidate_session_budget_exhausted")
rc, s, rows, _ = run(f)
check("plan refused", rc == 0 and not f.decisions and f.cancels == [(3, {})]
      and rows[0]["stopped_at"] == "plan_refused:409:candidate_session_budget_exhausted", (rc, rows))


# 7. 시한 초과: 송신 단계면 결과 불명일 수 있어 다음 세션을 열지 않고 종료 9, 송신 전이면 닫고 다음 후보로
class Ticking:
    def __init__(self, step):
        self.t, self.step = 0, step

    def __call__(self):
        self.t += self.step
        return self.t


f = Fake({3: (sc.SELECTION_REASON, [("analysis_ready", "plan_round", "rev-a"), ("running",)]), 4: (sc.SELECTION_REASON, SUPPORTED)})
rc, s, rows, _ = run(f, clock=Ticking(sc.WAIT_SECONDS))
check("timeout sending rc 9", rc == 9, rc)
check("timeout sending stops", [c for c, _ in f.posts] == [3] and not f.cancels and rows[0]["timeout"] and rows[0]["stop"], (f.posts, rows))
check("timeout sending odd", s["odd"] == ["timeout:3:running"], s)

f = Fake({3: (sc.SELECTION_REASON, [("requested",)]), 4: (sc.SELECTION_REASON, SUPPORTED)})
rc, s, rows, _ = run(f, clock=Ticking(sc.WAIT_SECONDS))
check("timeout before send closes and continues", rc == 9 and f.cancels == [(3, {})] and [c for c, _ in f.posts] == [3, 4]
      and rows[1].get("verdict") == "model_supported", (rc, f.cancels, rows))

# 8. 목록을 못 읽으면 종료 9, 아무것도 보내지 않음
f = Fake({3: (sc.SELECTION_REASON, SUPPORTED)}, list_status=503)
rc, s, rows, _ = run(f)
check("list failed", rc == 9 and not f.posts, rc)

# 9. 받은 응답에서 세션을 찾지 못하면 더 열지 않음
f = Fake({3: (sc.SELECTION_REASON, SUPPORTED), 4: (sc.SELECTION_REASON, SUPPORTED)})
orig = f.__call__


def broken(method, path, body=None, tok=None):
    st, b = orig(method, path, body, tok)
    if method == "POST" and path.endswith("/verifications") and st == 201:
        return st, {"verifications": []}
    if method == "GET" and path.endswith("/verifications") and "/candidates/3/" in path + "/":
        b = dict(b, verifications=[])
    return st, b


rc, s, rows, _ = run(broken)
check("created unreadable stops", rc == 9 and [c for c, _ in f.posts] == [3] and s["odd"] == ["created_unreadable:3"], (rc, s))

# 10. 생성 커밋 뒤 예약 실패(503)일 수 있다. 결과 불명 생성 뒤 다음 세션을 열지 않는다.
f = Fake({3: (sc.SELECTION_REASON, SUPPORTED), 4: (sc.SELECTION_REASON, SUPPORTED)})
orig = f.__call__


def post_unknown(method, path, body=None, tok=None):
    st, response = orig(method, path, body, tok)
    if method == "POST" and "/candidates/3/" in path and path.endswith("/verifications"):
        return 503, {"error": "analysis_schedule_unavailable"}
    return st, response


rc, s, rows, _ = run(post_unknown)
check("post unknown stops", rc == 9 and [c for c, _ in f.posts] == [3] and s["odd"] == ["post_unconfirmed:3:503"]
      and s["refused_by_reason"] == {}, (rc, s))
rc, s, rows, _ = run(post_unknown)
check("post unknown resumed by history", rc == 0 and [c for c, _ in f.posts] == [3, 4] and rows[0]["reused"]
      and rows[0]["verdict"] == "model_supported", (rc, rows, f.posts))

# 11. 송신 전 시한 초과와 업무 질문에서 취소 결과가 확인되지 않으면 다음 세션을 열지 않는다.
for stages, tick in [([("requested",)], Ticking(sc.WAIT_SECONDS)),
                     ([("analysis_ready", "await_operator", "rev-a")], None)]:
    f = Fake({3: (sc.SELECTION_REASON, stages), 4: (sc.SELECTION_REASON, SUPPORTED)})
    orig = f.__call__

    def cancel_unknown(method, path, body=None, tok=None):
        if path.endswith("/cancel"):
            return 503, {"error": "verification_cancel_unavailable"}
        return orig(method, path, body, tok)

    rc, s, rows, _ = run(cancel_unknown, clock=tick)
    check("unconfirmed cancel stops " + stages[0][0], rc == 9 and [c for c, _ in f.posts] == [3]
          and rows[0]["stop"] and rows[0]["cancel_status"] == 503, (rc, rows))

# 12. 결정 응답을 잃어도 취소 완료가 확인되면 뒤 후보를 열 수 있다(이상은 종료 9로 남김).
f = Fake({3: (sc.SELECTION_REASON, SUPPORTED), 4: (sc.SELECTION_REASON, SUPPORTED)})
orig = f.__call__


def decision_unknown(method, path, body=None, tok=None):
    st, response = orig(method, path, body, tok)
    if "/candidates/3/" in path and path.endswith("/decision"):
        return 503, {"error": "verification_storage_unavailable"}
    return st, response


rc, s, rows, _ = run(decision_unknown)
check("decision unknown cancelled before next", rc == 9 and [c for c, _ in f.posts] == [3, 4]
      and rows[0]["cancel_state"] == "cancelled" and rows[1]["verdict"] == "model_supported", (rc, rows))

# 13. 서버 오류 원문이나 모델 주장 모양 값은 공개 출력에 싣지 않는다.
f = Fake({3: (sc.SELECTION_REASON, SUPPORTED)}, post_errors={3: "secret-path?token=abc"})
rc, s, rows, out = run(f)
check("unsafe error redacted", rc == 0 and s["refused_by_reason"] == {"unclassified": 1} and "secret-path" not in out,
      (rc, s, out))

# 14. 이력이 잘렸으면 같은 요청 키의 기존 세션을 배제할 수 없어 생성하지 않는다.
f = Fake({3: (sc.SELECTION_REASON, SUPPORTED), 4: (sc.SELECTION_REASON, SUPPORTED)})
orig = f.__call__


def truncated_history(method, path, body=None, tok=None):
    st, response = orig(method, path, body, tok)
    if method == "GET" and "/candidates/3/" in path and path.endswith("/verifications"):
        response = dict(response, truncated=True)
    return st, response


rc, s, rows, _ = run(truncated_history)
check("truncated history stops before post", rc == 9 and not f.posts and s["odd"] == ["history_truncated:3"], (rc, s, f.posts))

# 15. 다른 요청 키의 활성 검토가 있으면 다음 후보를 열지 않는다.
f = Fake({3: (sc.SELECTION_REASON, SUPPORTED), 4: (sc.SELECTION_REASON, SUPPORTED)},
         post_errors={3: "verification_already_pending"})
rc, s, rows, _ = run(f)
check("other pending stops", rc == 9 and [c for c, _ in f.posts] == [3]
      and s["refused_by_reason"] == {"verification_already_pending": 1}
      and s["odd"] == ["other_verification_pending:3"], (rc, s, f.posts))

# 16. 계정 붙은 원본으로 끝난 세션(completed·insufficient·candidate_account_verification_unavailable·승인 0)은 상한에 세지 않는다:
#     막힌 셋을 지나 받은 셋까지 연다. 모델 권고 집계(verdicts)에는 안 넣고 blocked_by_reason에 세며, 사용량에는 모델 호출을 센다.
f = Fake({2: (sc.SELECTION_REASON, ACCOUNT), 3: (sc.SELECTION_REASON, ACCOUNT), 4: (sc.SELECTION_REASON, ACCOUNT),
          5: (sc.SELECTION_REASON, SUPPORTED), 6: (sc.SELECTION_REASON, SUPPORTED), 7: (sc.SELECTION_REASON, SUPPORTED),
          8: (sc.SELECTION_REASON, SUPPORTED)})
rc, s, rows, out = run(f)
check("blocked not counted rc", rc == 0 and s["odd"] == [], (rc, s))
check("blocked not counted opens past blocked", [c for c, _ in f.posts] == [2, 3, 4, 5, 6, 7] and s["accepted"] == 3 and s["cap_hit"], f.posts)
check("blocked not counted summary", s["blocked_by_reason"] == {sc.BLOCKED_REASON: 3} and not s["blocked_cap_hit"]
      and s["verdicts"] == {"model_supported": 3} and s["usage_total"]["model_calls"] == 3 * 2 + 3 * 1, s)
check("blocked rows marked", [r.get("blocked", False) for r in rows] == [True, True, True, False, False, False]
      and all(c not in (2, 3, 4) for c, _ in f.plans) and not f.cancels, (rows, f.plans))
no_values("blocked", out)

check("blocked cap default 10", "SESSION_BLOCKED_CAP" in os.environ or sc.BLOCKED_CAP == 10, sc.BLOCKED_CAP)

# 17. 막힌 세션 수가 SESSION_BLOCKED_CAP에 닿으면 그 대상은 멈춘다(이상 아님, 종료 0).
old = sc.BLOCKED_CAP
sc.BLOCKED_CAP = 2
f = Fake({2: (sc.SELECTION_REASON, ACCOUNT), 3: (sc.SELECTION_REASON, ACCOUNT), 4: (sc.SELECTION_REASON, ACCOUNT),
          5: (sc.SELECTION_REASON, SUPPORTED)})
rc, s, rows, _ = run(f)
sc.BLOCKED_CAP = old
check("blocked cap stops", rc == 0 and [c for c, _ in f.posts] == [2, 3] and s["blocked_cap_hit"]
      and s["blocked_by_reason"] == {sc.BLOCKED_REASON: 2} and s["accepted"] == 0 and not s["cap_hit"] and s["odd"] == [], (rc, s, f.posts))

# 18. 막힘으로 보는 조건 셋은 다 맞아야 한다: 라운드를 승인한 뒤 같은 사유로 끝남·다른 끝 상태(failed)·다른 사유로 승인 0 끝남은 상한에 센다.
f = Fake({2: (sc.SELECTION_REASON, [("analysis_ready", "plan_round", "rev-a"), ACCOUNT[0]]),
          3: (sc.SELECTION_REASON, [("failed", None, sc.BLOCKED_REASON)]),
          4: (sc.SELECTION_REASON, [("completed", "insufficient", "candidate_session_budget_exhausted")]),
          5: (sc.SELECTION_REASON, SUPPORTED)})
rc, s, rows, _ = run(f)
check("blocked needs all three", [c for c, _ in f.posts] == [2, 3, 4] and s["accepted"] == 3 and s["blocked_by_reason"] == {}
      and not any(r.get("blocked") for r in rows), (s, rows))
check("blocked needs all three rows", rows[0]["rounds_approved"] == 1 and rows[0]["reason"] == sc.BLOCKED_REASON
      and rows[1]["final_state"] == "failed" and rows[1]["reason"] == sc.BLOCKED_REASON
      and rows[2]["final_state"] == "completed" and rows[2]["rounds_approved"] == 0, rows)

# 19. 따로 둔 상한이 0이면 첫 막힌 세션에서 멈추지만, 막히지 않은 세션 뒤에는 멈추지 않는다.
old = sc.BLOCKED_CAP
sc.BLOCKED_CAP = 0
f = Fake({2: (sc.SELECTION_REASON, SUPPORTED), 3: (sc.SELECTION_REASON, ACCOUNT), 4: (sc.SELECTION_REASON, SUPPORTED)})
rc, s, rows, _ = run(f)
sc.BLOCKED_CAP = old
check("blocked cap zero", rc == 0 and [c for c, _ in f.posts] == [2, 3] and s["blocked_cap_hit"] and s["accepted"] == 1, (rc, s, f.posts))

print("FAIL", len(FAILS)) if FAILS else print("all ok")
sys.exit(1 if FAILS else 0)
