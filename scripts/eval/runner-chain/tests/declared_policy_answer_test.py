#!/usr/bin/env python3
"""chain/declared_policy_answer.py 시험(가짜 제품 API, 합성 값 — 실제 설치·대상 없음).
답하는 조건 하나하나(정책 상태·종류·다시 연 사유·메서드·선언 종류 맞춤 0/1/2·공유 방식·선언 못 읽음), 답·다시 고르기 요청 모양,
대본 표시(note), 상한, 거절·시한 초과 때 종료 9, 출력에 값(경로·digest)이 안 나오는지 본다.
사용: python3 -I -B tests/declared_policy_answer_test.py"""
import contextlib
import io
import json
import os
import sys
import tempfile

H = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
sys.path.insert(0, os.path.join(H, "chain"))
import declared_policy_answer as dpa  # noqa: E402

TASK = 5
REOPEN_NAME = "anonymous_open_policy_needed"
TYPES = [
    {"type": "mechanic_report", "sharing": "owner_only", "read": {"path_template": "/w/mechanic_report", "id_query": "report_id"}},
    {"type": "order", "sharing": "owner_only", "read": {"path_template": "/w/orders/{id}"}},
    {"type": "location", "sharing": "owner_only", "read": {"path_template": "/i/vehicle/{id}/location"}},
]
FAILS = []


def reopen(template, path=None, method="GET", status="policy_needed", kind="object", missing=None):
    return {"status": status, "kind": kind, "evidence_digest": "ev-secret-digest",
            "missing": ["policy_unresolved", "anonymous_open_policy_needed"] if missing is None else missing,
            "observation": {"method": method, "template": template, "path": path or template.replace("{id}", "obj-value-77")}}


class Fake:
    def __init__(self, policies, answer_status=200, answer_choice="owner_only", reselect_status=201, final_state="completed",
                 verdict="confirmed", list_status=200):
        self.policies, self.answer_status, self.answer_choice = policies, answer_status, answer_choice
        self.reselect_status, self.final_state, self.verdict, self.list_status = reselect_status, final_state, verdict, list_status
        self.answers, self.reselects, self.calls = [], [], []

    def __call__(self, method, path, body=None, tok=None):
        self.calls.append((method, path))
        if path.startswith("/api/report/diagnostic/remediation"):
            return self.list_status, {"entries": [{"entry_id": f"candidate-{c}"} for c in self.policies] + [{"entry_id": "other-1"}]}
        cid = int(path.split("/candidates/")[1].split("/")[0])
        if path.endswith("/access-policy") and method == "GET":
            return 200, self.policies[cid]
        if path.endswith("/access-policy") and method == "POST":
            self.answers.append((cid, body))
            return self.answer_status, {"policy": {"choice": self.answer_choice}} if self.answer_status == 200 else {"error": "access_policy_conflict"}
        if path.endswith("/verifications") and method == "GET":
            vs = [{"request_id": k, "latest": {"process_state": self.final_state, "verdict": self.verdict, "reason": "e3_confirmed"}}
                  for (c, k) in self.reselects if c == cid]
            return 200, {"evidence_digest": f"cand-ev-{cid}", "verifications": vs}
        if path.endswith("/verifications") and method == "POST":
            self.reselects.append((cid, body["request_id"]))
            self.last_reselect_body = body
            return self.reselect_status, {} if self.reselect_status < 300 else {"error": "verification_already_pending"}
        raise AssertionError(f"모르는 호출 {method} {path}")


def run(fake, types=TYPES, decl=True, clock=None, select_rc=0):
    d = tempfile.mkdtemp()
    dp = os.path.join(d, "decl.out")
    if decl:
        with open(dp, "w") as f:
            f.write("앞 줄\n" + json.dumps({"structure": {"types": types}}) + "\n")
    buf = io.StringIO()
    with contextlib.redirect_stdout(buf):
        rc = dpa.run(TASK, os.path.join(d, "v"), dp, call=fake, tok="t", clock=clock, sleep=lambda s: None, select_rc=select_rc)
    summary = json.load(open(os.path.join(d, "v", "declared-policy-answers.json")))["summary"] if rc in (0, 9) and fake.list_status == 200 else None
    return rc, summary, buf.getvalue()


def check(name, cond, detail=""):
    print(("ok   " if cond else "FAIL ") + name + ("" if cond else f" — {detail}"))
    if not cond:
        FAILS.append(name)


# 1. 답함: 경로 ID 틀 맞춤, 답·다시 고르기 요청 모양, 대본 표시, 값이 출력에 없음
f = Fake({3: reopen("/w/orders/{id}")})
rc, s, out = run(f)
check("answer_ok rc", rc == 0, rc)
check("answer_ok answered", s["answered"] == 1 and s["answered_ids"] == [3] and s["confirmed_after_script_answer"] == 1, s)
check("answer_ok body", f.answers and f.answers[0][1]["choice"] == "owner_only" and f.answers[0][1]["evidence_digest"] == "ev-secret-digest", f.answers)
check("answer_ok note marks script", "러너 대본" in f.answers[0][1]["note"] and "order" in f.answers[0][1]["note"] and len(f.answers[0][1]["note"]) <= 500)
check("answer_ok reselect key", f.reselects == [(3, f"rh-e3a-{TASK}-0003")] and f.last_reselect_body["method"] == "e3/v1"
      and f.last_reselect_body["evidence_digest"] == "cand-ev-3", f.reselects)
check("answer_ok no values in stdout", "obj-value-77" not in out and "ev-secret-digest" not in out and "/w/orders" not in out, out[:300])

# 2. 답하지 않음: 조건 하나씩
cases = {
    "not_policy_needed": reopen("/w/orders/{id}", status="policy_available"),
    "not_object": reopen("/w/orders/{id}", kind="function"),
    "not_anonymous_open_reopen": reopen("/w/orders/{id}", missing=["policy_unresolved"]),
    "not_get": reopen("/w/orders/{id}", method="POST"),
    "declared_type_matches_0": reopen("/w/products/{id}"),
    "declared_type_matches_0 (extra segment)": reopen("/w/orders/{id}/items"),
    "declared_type_matches_0 (literal mismatch)": reopen("/w/order/{id}"),
}
for why, body in cases.items():
    f = Fake({4: body})
    rc, s, out = run(f)
    key = why.split(" ")[0]
    check(f"skip {why}", rc == 0 and s["answered"] == 0 and not f.answers and not f.reselects and s["by_reason"].get(key) == 1, s)

f = Fake({4: dict(reopen("/w/orders/{id}"), evidence_digest="")})
rc, s, _ = run(f)
check("skip evidence_digest_missing", rc == 0 and not f.answers and s["by_reason"].get("evidence_digest_missing") == 1, s)
f = Fake({4: reopen("/w/orders/{id}")})
rc, s, _ = run(f, decl=False)
check("skip declaration_unreadable", rc == 0 and not f.answers and s["by_reason"].get("declaration_unreadable") == 1 and s["declaration_read"] is False, s)
two = TYPES + [{"type": "order_copy", "sharing": "owner_only", "read": {"path_template": "/w/orders/{oid}"}}]
f = Fake({4: reopen("/w/orders/{id}")})
rc, s, _ = run(f, types=two)
check("skip declared_type_matches_2", rc == 0 and not f.answers and s["by_reason"].get("declared_type_matches_2") == 1, s)
shared = [dict(TYPES[1], sharing="public")]
f = Fake({4: reopen("/w/orders/{id}")})
rc, s, _ = run(f, types=shared)
check("skip declared_not_owner_only", rc == 0 and not f.answers and s["by_reason"].get("declared_not_owner_only") == 1, s)

# 3. 다른 맞춤: 질의 ID 종류(고정 경로), 관찰 경로로 맞춤(틀 추정이 낱말 ID를 못 바꾼 경우), 자리표시 둘 이상 틀은 경로 맞춤 안 함
f = Fake({6: reopen("/w/mechanic_report", path="/w/mechanic_report?report_id=9")})
rc, s, _ = run(f)
check("match query-id type", rc == 0 and s["answered_ids"] == [6] and "mechanic_report" in f.answers[0][1]["note"], s)
f = Fake({7: reopen("/i/vehicle/word-id/location", path="/i/vehicle/word-id/location")})
rc, s, _ = run(f)
check("match by observed path", rc == 0 and s["answered_ids"] == [7] and "location" in f.answers[0][1]["note"], s)
f = Fake({9: dict(reopen("/x"), observation={"method": "GET", "template": "", "path": "/w/mechanic_report?report_id=9"})})
rc, s, _ = run(f)
check("match query-id type by path without query", rc == 0 and s["answered_ids"] == [9], s)
f = Fake({9: dict(reopen("/x"), observation={"method": "GET", "template": "", "path": "/w/mechanic_report?report_id=9"})})
rc, s, _ = run(f, types=TYPES + [{"type": "no_read_path", "sharing": "owner_only"}])
check("type without read path never matches", rc == 0 and s["answered_ids"] == [9] and "mechanic_report" in f.answers[0][1]["note"], s)
f = Fake({10: dict(reopen("/x"), observation={"method": "GET", "template": "", "path": "/i/vehicle//location"})})
rc, s, _ = run(f)
check("no path match with empty id segment", rc == 0 and not f.answers and s["by_reason"].get("declared_type_matches_0") == 1, s)
two_holes = [{"type": "nested", "sharing": "owner_only", "read": {"path_template": "/n/{a}/x/{b}"}}]
f = Fake({8: reopen("/n/p/x/q", path="/n/p/x/q")})
rc, s, _ = run(f, types=two_holes)
check("no path match with two holes", rc == 0 and not f.answers and s["by_reason"].get("declared_type_matches_0") == 1, s)

# 4. 상한
f = Fake({c: reopen("/w/orders/{id}") for c in (11, 12, 13, 14)})
rc, s, _ = run(f)
check("answer cap 3", rc == 0 and s["answered"] == 3 and len(f.answers) == 3 and s["by_reason"].get("answer_cap") == 1, s)

# 5. 이상 → 9
f = Fake({3: reopen("/w/orders/{id}")}, answer_status=409)
rc, s, _ = run(f)
check("answer refused → 9, no reselect", rc == 9 and not f.reselects and s["odd"] and s["answered"] == 0, s)
f = Fake({3: reopen("/w/orders/{id}")}, answer_choice="public")
rc, s, _ = run(f)
check("saved choice differs → 9, not counted as answered", rc == 9 and not f.reselects and s["answered_ids"] == [] and s["answered"] == 0, s)
f = Fake({3: reopen("/w/orders/{id}")}, reselect_status=409)
rc, s, _ = run(f)
check("reselect refused → 9, answer still recorded", rc == 9 and s["answered"] == 1 and s["answered_ids"] == [3] and s["reselected"] == 0, s)


class PolicyGetFails(Fake):
    def __call__(self, method, path, body=None, tok=None):
        if path.endswith("/access-policy") and method == "GET":
            return 500, {"error": "internal"}
        return super().__call__(method, path, body, tok)


f = PolicyGetFails({3: reopen("/w/orders/{id}")})
rc, s, _ = run(f)
check("policy read failed → 9, no answer", rc == 9 and not f.answers and any(o.startswith("policy_get:3:") for o in s["odd"]), s)
ticks = iter(range(0, 100000, 400))
f = Fake({3: reopen("/w/orders/{id}")}, final_state="running", verdict=None)
rc, s, _ = run(f, clock=lambda: next(ticks))
check("review timeout → 9", rc == 9 and any(o.startswith("timeout:3:") for o in s["odd"]), s)
# 동찬 #1275 리뷰 1: 다시 고른 검토가 정책 대기(requested + missing)로 돌아오면 끝난 게 아니다 → 9
ticks = iter(range(0, 100000, 400))
f = Fake({3: reopen("/w/orders/{id}")}, final_state="requested", verdict=None)
rc, s, _ = run(f, clock=lambda: next(ticks))
check("reselect held on policy (requested + missing) → 9", rc == 9 and s["reselected"] == 1
      and any(o.startswith("reselect_not_completed:3:requested:") and REOPEN_NAME in o for o in s["odd"]), s)
for state in dpa.TERMINAL_STATES:
    if state == "completed":
        continue
    ticks = iter(range(0, 100000, 400))
    f = Fake({3: reopen("/w/orders/{id}")}, final_state=state, verdict=None)
    rc, s, _ = run(f, clock=lambda: next(ticks))
    check(f"reselect ended {state} → 9", rc == 9 and any(o.startswith(f"reselect_not_completed:3:{state}") for o in s["odd"]), s)
# 동찬 #1275 리뷰 2: 첫 고르기가 0으로 안 끝났으면 제품 API를 하나도 안 부른다(정책 POST·재검증 POST 0건) → 9
for src in (9, 1):
    f = Fake({3: reopen("/w/orders/{id}")})
    rc, s, _ = run(f, select_rc=src)
    check(f"first select rc={src} → 9, no API call", rc == 9 and f.calls == [] and not f.answers and not f.reselects
          and s["skipped"] == "first_select_failed" and s["answered_ids"] == [], (rc, f.calls, s))
# 동찬·jsang #1275 재검토: 이상이 나면 거기서 멈춘다 — 두 번째 후보(4)엔 어떤 호출도(정책 GET·POST, 재검증 GET·POST) 안 간다
def touched(fake, cid):
    return [c for c in fake.calls if f"/candidates/{cid}/" in c[1]]


two = {3: reopen("/w/orders/{id}"), 4: reopen("/w/orders/{id}")}
stop_cases = [("reselect held (requested + missing)", dict(final_state="requested", verdict=None), "reselect_not_completed:3:requested"),
              ("reselect timed out", dict(final_state="running", verdict=None), "timeout:3:running"),
              ("reselect failed", dict(final_state="failed", verdict=None), "reselect_not_completed:3:failed"),
              ("answer refused", dict(answer_status=409), "answer:3:409"),
              ("reselect refused", dict(reselect_status=409), "reselect:3:409")]
for label, kw, mark in stop_cases:
    ticks = iter(range(0, 100000, 400))
    f = Fake(dict(two), **kw)
    rc, s, _ = run(f, clock=lambda: next(ticks))
    check(f"stop after {label}: candidate 4 untouched", rc == 9 and touched(f, 4) == [] and [c for c, _ in f.answers] in ([3], [])
          and [c for c, _ in f.reselects] in ([3], []) and any(o.startswith(mark) for o in s["odd"])
          and s["by_reason"].get("stopped_after_odd") == 1, (rc, touched(f, 4), s))
f = PolicyGetFails(dict(two))
rc, s, _ = run(f)
check("stop after policy read failed: candidate 4 untouched", rc == 9 and touched(f, 4) == [] and not f.answers, (rc, touched(f, 4), s))
f = Fake(dict(two))
rc, s, _ = run(f)
check("no odd: both candidates answered", rc == 0 and s["answered_ids"] == [3, 4] and [c for c, _ in f.reselects] == [3, 4], s)

# 명령 줄: --select-rc 없거나 숫자가 아니면 쓰는 법만 찍고 1(API 안 부름), 체인은 첫 고르기 종료 코드를 넘긴다
import subprocess  # noqa: E402
for argv in (["5", "/nonexistent", "--declaration", "x"], ["5", "/nonexistent", "--declaration", "x", "--select-rc", "nine"]):
    p = subprocess.run([sys.executable, "-I", "-B", os.path.join(H, "chain", "declared_policy_answer.py"), *argv],
                       capture_output=True, text=True, timeout=30)
    check(f"cli usage {' '.join(argv[4:]) or 'no --select-rc'} → 1", p.returncode == 1 and "Traceback" not in p.stderr
          and "--select-rc <첫 고르기 종료 코드>" in p.stdout, (p.returncode, p.stderr[-200:]))
chain = open(os.path.join(H, "chain", "real_multi3.sh"), encoding="utf-8").read()
check("real_multi3 passes first select rc", '--declaration $S/$T-declaration-api.out --select-rc "$SEL"' in chain
      and chain.index('$RR/select_candidates.py "$TASK" $V') < chain.index("$RR/declared_policy_answer.py"))
# D2(감독 D-29): 답 대본은 대상 이름을 보지 않고, 선언 API에서 활성 선언을 읽은(종료 0) 대상에만 돈다. 선언 읽기는 회차 전(설치 준비 뒤).
check("real_multi3 answers any target whose declaration dump rc=0",
      '[ "$ANSWER_POLICY" = 1 ] && [ "${DECL_RC[$T]:-none}" = 0 ]' in chain and "[ $T = crapi ]; then\n    LOGIN_TXT" not in chain
      and chain.index("$RR/declaration_dump.py") < chain.index('if [ "$SETUP_ONLY" = 1 ]; then echo "setup_only_done'))
check("real_multi3 passes the plan target URL (not a bare host) to declaration_dump",
      'python3 -I $RR/declaration_dump.py "$TURL"' in chain and '["target_url"])\' $I/ui-plan.$T.json)' in chain and "declaration_dump.py \"$HOST\"" not in chain)
# 확정 근거 검사: crAPI는 확정 전부, 그 밖 대상은 대본이 답한 후보의 확정만(표식 규칙이 정비 보고서 전용이라)
check("real_multi3 checks answered confirmations of other targets",
      '{ [ $T = crapi ] || [[ " $ANSWERED " == *" $CID "* ]]; }' in chain and "DECL_OUT=$S/$T-declaration-api.out" in chain)

f = Fake({3: reopen("/w/orders/{id}")}, list_status=500)
rc, _, _ = run(f)
check("list failed → 9", rc == 9 and not f.answers)
f = Fake({3: reopen("/w/orders/{id}")}, verdict="insufficient")
rc, s, _ = run(f)
check("reselected undecidable counted apart", rc == 0 and s["reselected"] == 1 and s["confirmed_after_script_answer"] == 0, s)

# declaration_dump.py(D2): 제품 선언 API에서 그 대상의 활성 선언만 값 없는 구조로 — 답 대본이 그 출력을 그대로 읽는다
import declaration_dump as dd  # noqa: E402

VURL = "https://vampi.test:9443/"  # 계획의 대상 URL 꼴(install/ui-plan.vampi.json target_url과 같은 모양)
STORED = {"identity": {"path": "/me", "subject_id_path": "data.username"}, "owner_account_label": "acct-a-label",
          "types": [{"type": "book", "sharing": "owner_only", "owner_only_fields": ["secret"],
                     "create": {"path": "/books/v1", "body_template": "{\"secret\":\"marker-value-91\"}"},
                     "read": {"path_template": "/books/v1/{id}", "data_path": ".", "owner_path": "owner", "id_query": ""}},
                    {"type": "post", "sharing": "shared", "read": {"path_template": "/posts/{id}"}}]}


class DeclApi:
    def __init__(self, targets=None, state="active", decl=STORED, list_status=200, get_status=200):
        self.targets = [{"id": 7, "origin": "https://vampi.test:9443"}, {"id": 8, "origin": "https://crapi.test:9443"}] if targets is None else targets
        self.state, self.decl, self.list_status, self.get_status, self.calls = state, decl, list_status, get_status, []

    def __call__(self, method, path, body=None, tok=None):
        self.calls.append((method, path))
        if path == "/api/product/targets":
            return self.list_status, {"targets": self.targets}
        if path.endswith("/declaration") and method == "GET":
            return self.get_status, {"state": self.state, "declaration": self.decl if self.state != "none" else None}
        raise AssertionError(f"모르는 호출 {method} {path}")


api = DeclApi()
rc, doc = dd.dump(VURL, call=api, tok="t")
types = doc["structure"]["types"]
check("dump active → 0, picks the one target by exact origin", rc == 0 and api.calls[-1] == ("GET", "/api/product/targets/7/declaration")
      and doc["target_origin"] == "https://vampi.test:9443", (rc, api.calls, doc))
check("dump keeps type·sharing·read names only (no values, empty read keys dropped)",
      types == [{"type": "book", "sharing": "owner_only", "read": {"path_template": "/books/v1/{id}", "data_path": ".", "owner_path": "owner"}},
                {"type": "post", "sharing": "shared", "read": {"path_template": "/posts/{id}"}}]
      and "marker-value-91" not in json.dumps(doc) and "acct-a-label" not in json.dumps(doc) and "data.username" not in json.dumps(doc), doc)
for state in ("none", "invalid"):
    rc, doc = dd.dump(VURL, call=DeclApi(state=state), tok="t")
    check(f"dump state {state} → 3, structure null", rc == 3 and doc["structure"] is None and doc["state"] == state, (rc, doc))
for label, api in (("no target", DeclApi(targets=[{"id": 8, "origin": "https://crapi.test:9443"}])),
                   ("two targets same origin", DeclApi(targets=[{"id": 7, "origin": "https://vampi.test:9443"}, {"id": 9, "origin": "https://vampi.test:9443"}])),
                   ("list 500", DeclApi(list_status=500)), ("get 403", DeclApi(get_status=403))):
    rc, doc = dd.dump(VURL, call=api, tok="t")
    check(f"dump {label} → 9, no structure", rc == 9 and "structure" not in doc and doc.get("error"), (rc, doc))
# origin은 스킴·호스트·포트까지 정확히(#1318 동찬 P2 재현: 목록에 vampi.test-old 하나뿐이면 그것을 고르면 안 됨)
for label, targets in (("similar host only (review repro)", [{"id": "wrong", "origin": "https://vampi.test-old:9443"}]),
                       ("host suffix", [{"id": "wrong", "origin": "https://old-vampi.test:9443"}]),
                       ("subdomain", [{"id": "wrong", "origin": "https://a.vampi.test:9443"}]),
                       ("other port", [{"id": "wrong", "origin": "https://vampi.test:8443"}]),
                       ("default port vs 9443", [{"id": "wrong", "origin": "https://vampi.test"}]),
                       ("other scheme", [{"id": "wrong", "origin": "http://vampi.test:9443"}]),
                       ("origin with userinfo", [{"id": "wrong", "origin": "https://u@vampi.test:9443"}]),
                       ("origin missing", [{"id": "wrong"}]),
                       ("two same origins (case·slash differ)", [{"id": 7, "origin": "https://vampi.test:9443"}, {"id": 9, "origin": "https://VAMPI.test:9443/"}])):
    api = DeclApi(targets=targets)
    rc, doc = dd.dump(VURL, call=api, tok="t")
    check(f"dump origin exact: {label} → 9, no declaration read", rc == 9 and doc["error"].startswith("target_matches_")
          and not [c for c in api.calls if c[1].endswith("/declaration")], (rc, doc, api.calls))
api = DeclApi(targets=[{"id": "wrong", "origin": "https://vampi.test-old:9443"}, {"id": 8, "origin": "https://crapi.test:9443"},
                       {"id": 7, "origin": "https://VAMPI.TEST:9443"}, {"id": "wrong2", "origin": "https://vampi.test:8443"}])
rc, doc = dd.dump(VURL, call=api, tok="t")
check("dump picks the exact origin among similar ones (host case-insensitive)", rc == 0 and api.calls[-1] == ("GET", "/api/product/targets/7/declaration"), (rc, api.calls))
api = DeclApi(targets=[{"id": 7, "origin": "https://vampi.test"}])
rc, doc = dd.dump("https://vampi.test:443/", call=api, tok="t")
check("dump default port equals omitted port", rc == 0 and api.calls[-1] == ("GET", "/api/product/targets/7/declaration"), (rc, api.calls))
api = DeclApi()
rc, doc = dd.dump("vampi.test", call=api, tok="t")
check("dump bad target url → 9 before any API call", rc == 9 and doc["error"] == "target_url_invalid" and not api.calls, (rc, doc))
import target_origin as to  # noqa: E402
check("origin_key", [to.origin_key(u) for u in ("https://Vampi.test:9443/x?y", "http://h", "ftp://h", "https://", "https://h:99999", "https://u:p@h", None)]
      == [("https", "vampi.test", 9443), ("http", "h", 80), None, None, None, None, None])
check("matching_targets skips non-dict entries", to.matching_targets(["x", None, {"id": 7, "origin": "https://vampi.test:9443"}], VURL) == [{"id": 7, "origin": "https://vampi.test:9443"}])
check("matching_targets: unreadable expected URL matches nothing (not unreadable origins)",
      to.matching_targets([{"id": 1, "origin": None}, {"id": 2, "origin": "ftp://x"}, {"id": 3}], "vampi.test") == [])
# 답 대본이 덤프 출력(마지막 줄)을 그대로 읽어 같은 판단을 하는지: 활성이면 맞는 owner_only 종류에 답하고, 무효면 답하지 않는다
d = tempfile.mkdtemp()
for state, want in (("active", ["book"]), ("invalid", None)):
    rc, doc = dd.dump(VURL, call=DeclApi(state=state), tok="t")
    path = os.path.join(d, f"decl-{state}.out")
    with open(path, "w") as fh:
        fh.write(json.dumps(doc) + "\n")
    got = dpa.load_types(path)
    check(f"answer script reads dump output ({state})", (got is None) if want is None else [t["type"] for t in got if t["sharing"] == "owner_only"] == want, got)
f = Fake({3: reopen("/books/v1/{id}")})
rc, s, _ = run(f, types=dd.dump(VURL, call=DeclApi(), tok="t")[1]["structure"]["types"])
check("dump types → answers matching owner_only type", rc == 0 and s["answered_ids"] == [3] and "book" in f.answers[0][1]["note"], s)
f = Fake({3: reopen("/posts/{id}")})
rc, s, _ = run(f, types=dd.dump(VURL, call=DeclApi(), tok="t")[1]["structure"]["types"])
check("dump types → shared type not answered", rc == 0 and not f.answers and s["by_reason"].get("declared_not_owner_only") == 1, s)
for argv in ([], ["a", "b"], ["vampi.test"], ["ftp://vampi.test/"], ["https://"]):
    p = subprocess.run([sys.executable, "-I", "-B", os.path.join(H, "chain", "declaration_dump.py"), *argv], capture_output=True, text=True, timeout=30)
    check(f"dump cli usage {argv} → 1", p.returncode == 1 and "Traceback" not in p.stderr and "declaration_dump.py <계획의 대상 URL" in p.stdout, (p.returncode, p.stderr[-200:]))

print("declared_policy_answer_test: " + ("전부 통과" if not FAILS else f"실패 {len(FAILS)}"))
sys.exit(1 if FAILS else 0)
