#!/usr/bin/env python3
"""chain/select_candidates.py 시험(가짜 제품 API, 합성 값 — 실제 설치·대상 없음).
기본은 정책 조회 verification_ready가 참인 후보만 e3/v1을 보내고, 미준비 후보는 보내지 않고 상태·사유별로만 센다.
SELECT_INCLUDE_UNREADY=1이면 준비된 후보 뒤에 미준비 후보도 id 순으로 보낸다(12/12 전 동작). 상한·출력에 값이 없는지도 본다.
사용: python3 -I -B tests/select_candidates_test.py"""
import contextlib
import importlib
import io
import json
import os
import sys
import tempfile

H = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
sys.path.insert(0, os.path.join(H, "chain"))
import select_candidates as sc  # noqa: E402

TASK = 7
FAILS = []


def ready(kind="object"):
    return {"status": "ready", "kind": kind, "verification_ready": True, "missing": [], "evidence_digest": "ev-secret-digest"}


def unready(*missing, status="policy_needed"):
    return {"status": status, "kind": "object", "verification_ready": False, "missing": list(missing),
            "evidence_digest": "ev-secret-digest"}


class Fake:
    def __init__(self, policies, verdict="confirmed"):
        self.policies, self.verdict = policies, verdict
        self.posts = []

    def __call__(self, method, path, body=None, tok=None):
        if path.startswith("/api/report/diagnostic/remediation"):
            return 200, {"entries": [{"entry_id": f"candidate-{c}"} for c in self.policies] + [{"entry_id": "other-1"}]}
        cid = int(path.split("/candidates/")[1].split("/")[0])
        if path.endswith("/access-policy") and method == "GET":
            return 200, self.policies[cid]
        if path.endswith("/verifications") and method == "GET":
            vs = [{"request_id": k, "latest": {"process_state": "completed", "verdict": self.verdict, "reason": "e3_confirmed"}}
                  for (c, k) in self.posts if c == cid]
            return 200, {"evidence_digest": f"cand-ev-{cid}", "automatic": {"reason": None}, "verifications": vs}
        if path.endswith("/verifications") and method == "POST":
            self.posts.append((cid, body["request_id"]))
            return 201, {}
        raise AssertionError(f"모르는 호출 {method} {path}")


def run(fake, include_unready=None, cap=None):
    env = {"SELECT_INCLUDE_UNREADY": include_unready, "SELECT_CAP": cap}
    saved = {k: os.environ.get(k) for k in env}
    for k, v in env.items():
        if v is None:
            os.environ.pop(k, None)
        else:
            os.environ[k] = v
    try:
        mod = importlib.reload(sc)
        d = tempfile.mkdtemp()
        buf = io.StringIO()
        with contextlib.redirect_stdout(buf):
            rc = mod.select(TASK, os.path.join(d, "v"), call=fake, tok="t", sleep=lambda s: None)
        summary = json.load(open(os.path.join(d, "v", "select.json")))["summary"]
        return rc, summary, buf.getvalue()
    finally:
        for k, v in saved.items():
            if v is None:
                os.environ.pop(k, None)
            else:
                os.environ[k] = v


def check(name, cond, detail=""):
    print(("ok   " if cond else "FAIL ") + name + ("" if cond else f" — {detail}"))
    if not cond:
        FAILS.append(name)


# 1. 기본: 준비된 후보만 보낸다. 미준비는 보내지 않고 사유별로 센다.
f = Fake({1: unready("policy_unresolved"), 2: ready(), 3: unready("declaration_missing", "admin_account_missing"), 4: ready()})
rc, s, outp = run(f)
check("default posts ready only", rc == 0 and [c for c, _ in f.posts] == [2, 4], f.posts)
check("default accepted counts", s["accepted"] == 2 and s["accepted_ready"] == 2 and s["tried"] == 2 and not s["cap_hit"], s)
check("default reports unready reasons", s["readiness"]["not_ready"] == 2
      and s["readiness"]["not_ready_by_missing"] == {"admin_account_missing": 1, "declaration_missing": 1, "policy_unresolved": 1}
      and s["readiness"]["not_ready_by_status"] == {"policy_needed": 2}, s["readiness"])
check("default summary marks setting", s["include_unready"] is False, s)
check("output has no digest value", "ev-secret-digest" not in outp and "cand-ev-" not in outp, outp[-300:])

# 2. 준비된 후보가 없으면 아무것도 보내지 않고 0으로 끝난다.
f = Fake({1: unready("policy_unresolved"), 2: unready("followup_review_not_available", status="review_unavailable")})
rc, s, _ = run(f)
check("no ready → no post, rc 0", rc == 0 and not f.posts and s["accepted"] == 0 and s["readiness"]["ready"] == 0, (rc, f.posts, s))

# 3. 상한: 준비된 후보가 상한보다 많으면 id 순으로 상한까지만.
f = Fake({i: ready() for i in range(1, 6)})
rc, s, _ = run(f, cap="3")
check("cap applies to ready", [c for c, _ in f.posts] == [1, 2, 3] and s["cap_hit"], f.posts)

# 4. 설정 1: 예전 동작 — 준비된 후보 먼저, 그다음 미준비를 id 순으로 상한까지.
f = Fake({1: unready("policy_unresolved"), 2: ready(), 3: unready("declaration_missing")})
rc, s, _ = run(f, include_unready="1")
check("include_unready posts ready then rest", [c for c, _ in f.posts] == [2, 1, 3] and s["include_unready"] is True
      and s["accepted_ready"] == 1 and s["accepted"] == 3, (f.posts, s))

# 5. 설정 0·다른 값은 기본과 같다.
for v in ("0", "yes"):
    f = Fake({1: unready("policy_unresolved"), 2: ready()})
    rc, s, _ = run(f, include_unready=v)
    check(f"include_unready={v} → ready only", [c for c, _ in f.posts] == [2] and s["include_unready"] is False, f.posts)

importlib.reload(sc)
print("select_candidates_test: " + ("전부 통과" if not FAILS else f"실패 {len(FAILS)}"))
sys.exit(1 if FAILS else 0)
