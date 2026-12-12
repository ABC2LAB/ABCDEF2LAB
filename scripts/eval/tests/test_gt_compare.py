"""연습 대상 정답(v2) 로더와 정답 비교(gt_compare) 시험. 합성 자료만 쓴다.

실제 연습 대상 정답 파일은 evaluation-gt/tests/test_practice_targets.py가 본다.
"""

from __future__ import annotations

import copy
import json
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import synthetic_gt  # noqa: E402,F401  합성 정답 목록을 먼저 끼운다(정답표 노출 방지)

import ground_truth as gt  # noqa: E402
import gt_compare as cmp  # noqa: E402

def item(key="t-idor", types=("idor",), endpoints=(("GET", "/things/{id}"),), applicable=True, reason=None):
    return {"key": key, "name": "n", "source": "https://example.invalid/src", "axis": "H",
            "vuln_types": list(types), "endpoints": [{"method": m, "path": p} for m, p in endpoints],
            "resource": None, "needs": {"accounts": 2, "admin": False, "write": False, "destructive": False,
                                        "external": False, "dos": False},
            "applicable": applicable, "out_of_scope_reason": reason, "note": None}


def doc(items):
    return {"format": gt.GT_FORMAT_V2, "target": "synthetic", "pin": {"commit": "0" * 40}, "challenges": items}


class TestLoadTarget(unittest.TestCase):
    def load(self, value):
        with tempfile.TemporaryDirectory() as root:
            path = Path(root) / "challenges.json"
            path.write_text(json.dumps(value), encoding="utf-8")
            return gt.load_target(path)

    def test_valid(self):
        loaded = self.load(doc([item(), item("t-dos", ("redos",), (("POST", "/x"),), False, "needs dos")]))
        self.assertEqual([i.key for i in loaded.items], ["t-idor", "t-dos"])
        self.assertEqual([i.key for i in loaded.applicable()], ["t-idor"])
        self.assertEqual(loaded.items[0].endpoints[0], gt.Endpoint("GET", "/things/{id}"))

    def test_invalid(self):
        bad = []
        for mutate in (
            lambda d: d.update(format="abc2lab.eval-gt/v1"),
            lambda d: d["pin"].pop("commit"),
            lambda d: d.update(challenges=[]),
            lambda d: d["challenges"].append(copy.deepcopy(d["challenges"][0])),  # 같은 key
            lambda d: d["challenges"][0].update(extra=1),
            lambda d: d["challenges"][0].update(source="http://plain.invalid"),
            lambda d: d["challenges"][0]["endpoints"][0].update(method="TRACE"),
            lambda d: d["challenges"][0]["endpoints"][0].update(path="things"),
            lambda d: d["challenges"][0].update(applicable=False),  # 적용 밖인데 이유 없음
            lambda d: d["challenges"][0].update(out_of_scope_reason="r"),  # 적용인데 이유 있음
            lambda d: d["challenges"][0]["needs"].update(accounts=True),
            lambda d: d["challenges"][0].update(axis="Z"),
            lambda d: d["challenges"][0].update(vuln_types=[]),
        ):
            d = doc([item()])
            mutate(d)
            bad.append(d)
        for d in bad:
            with self.assertRaises(gt.GroundTruthError, msg=json.dumps(d)[:200]) as ctx:
                self.load(d)
            self.assertEqual(str(ctx.exception), "ground_truth_invalid")

    def test_unreadable(self):
        with tempfile.TemporaryDirectory() as root:
            path = Path(root) / "challenges.json"
            path.write_text('{"format": 1, "format": 2}', encoding="utf-8")  # 겹친 키
            with self.assertRaises(gt.GroundTruthError):
                gt.load_target(path)


class TestMatching(unittest.TestCase):
    def test_types(self):
        self.assertEqual(cmp.normalize_types("NoSQL Injection"), ("nosqli",))
        self.assertEqual(cmp.normalize_types("Broken Access Control / IDOR"), ("idor", "broken_access_control"))
        self.assertEqual(cmp.normalize_types("ReDoS in profile"), ("redos",))
        self.assertEqual(cmp.normalize_types("nothing known"), ())

    def test_types_korean_cookie_logout(self):
        # 2026-12-10(A5): 지난 회차 후보에서 유형을 못 읽었던 글 모양. 기대값은 정답 유형 어휘 순서(TYPE_RULES 순서)다.
        cases = {
            "SQL 인젝션(로그인)": ("sqli",),
            "NoSQL 인젝션": ("nosqli",),
            "no-sql injection": ("nosqli",),
            "민감 정보 노출 (디버그 응답)": ("data_exposure",),
            "민감 정보 노출(인증 없는 디버그 엔드포인트)": ("broken_access_control", "data_exposure"),
            "비즈니스 로직 왜곡(음수 수량)": ("business_logic",),
            "접근제어 결함(소유자 검사 누락) / 민감정보 노출": ("idor", "broken_access_control", "data_exposure"),
            "보안 헤더 누락(X-Frame-Options) 및 서버 정보 노출(X-Powered-By)": ("data_exposure", "security_misconfiguration"),
            "세션 쿠키 보안 플래그 누락(Secure/SameSite)": ("security_misconfiguration",),
            "session_cookie_flags_missing_secure_samesite": ("security_misconfiguration",),
            "Cookie without HttpOnly flag": ("security_misconfiguration",),
            "Session not invalidated after logout": ("broken_authentication",),
            "Token still valid after sign-out": ("broken_authentication",),
            "로그아웃 뒤에도 세션 토큰 재사용 가능": ("broken_authentication",),
            "Logout does not revoke the server-side session": ("broken_authentication",),
            "Sign out keeps the refresh token usable": ("broken_authentication",),
            "reflected_xss_in_search": ("xss",),
            "bola_missing_object_owner_filter": ("idor",),
            "cors_wildcard_origin": ("security_misconfiguration",),
            "clickjacking_missing_frame_protection": ("security_misconfiguration",),
            "html_nosniff_missing": ("security_misconfiguration",),
            "Missing HSTS header": ("security_misconfiguration",),
            "X-Powered-By header reveals framework": ("security_misconfiguration",),
            "보안 헤더 누락": ("security_misconfiguration",),
            "잘못된 설정(디렉터리 목록)": ("security_misconfiguration", "directory_listing"),
            "서버 버전 정보 노출": ("data_exposure", "security_misconfiguration"),
            "서버 측 요청 위조": ("ssrf",),
            "사이트 간 요청 위조(프로필 변경)": ("csrf",),
            "크로스 사이트 스크립팅(저장형)": ("xss",),
            "대량 할당(역할 칸)": ("mass_assignment",),
            "열린 리다이렉트": ("open_redirect",),
            "로그인 무차별 대입": ("rate_limiting",),
            "사용자 열거": ("user_enumeration",),
            "정규식 서비스 거부": ("redos", "rate_limiting"),
            "명령어 주입": ("code_injection",),
            "로그 주입": ("log_injection",),
            "프롬프트 인젝션": ("prompt_injection",),
            # 로그아웃이란 말만으로는 세션 결함이 아니다
            "Logout page open redirect": ("open_redirect",),
            "Blog output escaping": (),
            # 정답 유형 어휘에 없는 유형은 바꾸지 않는다(정답 밖으로 남아 사람이 판정)
            "HTML 주석 속 개발 메모": (),
            # 아래 셋은 12/10엔 어휘 밖이었다. Juice Shop 정답(2026-12-12)에 들어와 새 이름으로 읽는다.
            "파일 업로드 검증 누락": ("file_upload",),
            "경로 조작(Path Traversal)": ("path_traversal",),
            "입력 검증 미흡": ("input_validation",),
        }
        for text, want in cases.items():
            self.assertEqual(cmp.normalize_types(text), want, text)

    def test_types_product_kinds(self):
        # 2026-12-12(작업 84): 제품 시험 범위 장부의 고정 유형 이름을 그대로 쓴 후보 유형 글. 앞 자유 글 규칙 뒤에 붙는다.
        cases = {
            "injection": ("sqli", "nosqli", "code_injection"),
            "Injection (input reflected in error)": ("sqli", "nosqli", "code_injection"),
            "token_handling": ("jwt",),
            "security_config": ("security_misconfiguration",),
            "stored_script": ("xss",),
            "Stored Script (미 이스케이프 저장/재노출)": ("xss",),
            "stored_script/reflected script injection (unencoded HTML attribute reflection)": ("xss",),
            "numeric_and_replay (negative/zero/huge quantity accepted, repeated orders allowed)": ("business_logic",),
            "request forgery": ("csrf",),
            "request_forgery": ("csrf",),
            "known_versions": ("vulnerable_component",),
            "session_handling": ("security_misconfiguration",),
            "ssrf_redirect": ("ssrf", "open_redirect"),
            "user_enumeration": ("user_enumeration",),
            "mass_assignment": ("mass_assignment",),
            "data_exposure": ("data_exposure",),
            # path_traversal은 Juice Shop 정답(2026-12-12)으로 어휘에 들어와 자유 글 규칙이 그 이름으로 읽는다
            "path_traversal": ("path_traversal",),
            # 앞에 말이 붙은 주입·서버 측 요청 위조는 위 규칙만 읽는다
            "server-side request forgery": ("ssrf",),
            "server-side   request forgery": ("ssrf",),
            "SQL injection": ("sqli",),
            "log injection": ("log_injection",),
            "prompt injection": ("prompt_injection",),
            "script injection": (),
            "Cross-site request forgery (missing anti-CSRF token)": ("csrf",),
        }
        for text, want in cases.items():
            self.assertEqual(cmp.normalize_types(text), want, text)

    def test_types_added_for_juice_shop(self):
        # 2026-12-12(D-62): Juice Shop 정답에 들어온 유형. 영어·한국어·밑줄 글과 비슷하지만 아닌 글. 기대값은 TYPE_RULES 순서다.
        cases = {
            "XXE in XML upload": ("xxe",),
            "XML External Entity injection": ("xxe",),
            "XML 외부 엔티티 주입": ("xxe",),
            "Directory traversal (../)": ("path_traversal",),
            "Poison null byte bypasses extension check": ("path_traversal",),
            "Local file read via layout parameter": ("path_traversal",),
            "zip_slip_archive_extraction": ("path_traversal",),
            "널 바이트로 확장자 검사 우회": ("path_traversal",),
            "Directory listing enabled": ("directory_listing",),
            "directory_indexing_exposes_files": ("directory_listing",),
            "디렉터리 목록 노출": ("directory_listing",),
            "Unrestricted file upload": ("file_upload",),
            "upload_size_not_checked_server_side": ("file_upload",),
            "업로드 크기 제한 우회": ("file_upload",),
            "Improper input validation (zero rating)": ("input_validation",),
            "입력값 검증 누락": ("input_validation",),
            "Improper validation of order quantity": ("input_validation",),  # 'input' 없이 improper validation 갈래로만 맞음
            "Verbose error with stack trace": ("error_handling",),
            "Unhandled exception page": ("error_handling",),
            "스택 트레이스 노출": ("error_handling",),
            "Weak hashing (MD5)": ("weak_crypto",),
            "unsalted_md5_password_hashes": ("weak_crypto",),
            "약한 해시 알고리즘": ("weak_crypto",),
            "Password hashes use MD5": ("weak_crypto",),  # weak·unsalted 없이 md5 낱말로만 맞음
            "Race condition in like counter": ("race_condition",),
            "경쟁 상태(동시 요청)": ("race_condition",),
            "CAPTCHA bypass": ("anti_automation",),
            "캡차 재사용": ("anti_automation",),
            "2FA bypass with leaked TOTP secret": ("mfa_bypass",),
            "two_factor_authentication_bypass": ("broken_access_control", "mfa_bypass"),
            "2단계 인증 우회": ("broken_access_control", "mfa_bypass"),  # '인증 우회'는 기존 규칙대로 접근 통제로도 읽는다
            "Insecure deserialization": ("insecure_deserialization",),
            # 비슷하지만 아닌 글: 오류 기반 SQLi는 오류 처리 결함이 아니고, JWT 약한 비밀은 약한 암호 알고리즘이 아니다
            "Error-based SQL injection": ("sqli",),
            "JWT signed with weak secret": ("jwt",),
            "XML parsing": (),
            "Upload page": (),
            "Validation": (),
        }
        for text, want in cases.items():
            self.assertEqual(cmp.normalize_types(text), want, text)

    def test_juice_shop_types_match_by_surface_and_both_denominators(self):
        # 새 유형마다 맞는 유형·경로면 일치, 다른 유형이면 같은 경로라도 부분 일치. 적용 밖 항목을 맞히면 전체 분모에만 든다.
        new = ("xxe", "path_traversal", "directory_listing", "file_upload", "input_validation", "error_handling",
               "weak_crypto", "race_condition", "anti_automation", "mfa_bypass", "insecure_deserialization")
        text = {"xxe": "XXE", "path_traversal": "Path traversal", "directory_listing": "Directory listing",
                "file_upload": "Unrestricted file upload", "input_validation": "Improper input validation",
                "error_handling": "Stack trace disclosure", "weak_crypto": "Weak crypto (MD5)",
                "race_condition": "Race condition", "anti_automation": "CAPTCHA bypass", "mfa_bypass": "2FA bypass",
                "insecure_deserialization": "Insecure deserialization"}
        self.assertEqual(set(new), set(text))
        self.assertTrue(set(new) <= {name for _, name in cmp.TYPE_RULES})
        items = [item(f"s-{n}", (n,), (("POST", f"/s/{n}"),)) for n in new]
        items.append(item("s-out", ("path_traversal",), (("GET", "/s/out/{file}"),), False, "browser only"))
        with tempfile.TemporaryDirectory() as root:
            path = Path(root) / "challenges.json"
            path.write_text(json.dumps(doc(items)), encoding="utf-8")
            target = gt.load_target(path)

        def cand(ref, type_text, method, p):
            return {"ref": ref, "type_text": type_text, "title": "t", "requests": [{"method": method, "path": p, "origin": "title"}],
                    "statuses": {"200": 1}, "responses": 1}
        rows = [cand(f"ok-{n}", text[n], "POST", f"/s/{n}") for n in new]
        rows += [cand(f"other-{n}", "IDOR", "POST", f"/s/{n}") for n in new]
        rows.append(cand("out", "Path traversal", "GET", "/s/out/x.md"))
        body = {"format": cmp.CANDIDATES_FORMAT, "candidates": rows}
        out = cmp.compare(target, cmp.candidates_from_json(body), [], {}, frozenset())
        got = {r["candidate"]: (r["bucket"], r["matches"]) for r in out["candidates"]["rows"]}
        for n in new:
            self.assertEqual(got[f"ok-{n}"], ("gt_match", {f"s-{n}": "full"}), n)
            self.assertEqual(got[f"other-{n}"], ("gt_partial", {f"s-{n}": "partial_type"}), n)
        self.assertEqual(got["out"], ("gt_match", {"s-out": "full"}))
        self.assertEqual(out["gt"], {"total": len(new) + 1, "applicable": len(new), "out_of_scope": 1})
        self.assertEqual((out["candidates"]["all"]["detected"], out["candidates"]["all"]["total"]), (len(new) + 1, len(new) + 1))
        self.assertEqual((out["candidates"]["applicable"]["detected"], out["candidates"]["applicable"]["total"]), (len(new), len(new)))
        self.assertNotIn("s-out", out["candidates"]["applicable"]["keys"])

    def test_multi_match_counts_rows_that_hit_two_or_more_items(self):
        # 감독 D-66: 같은 요청 모양·유형을 나눈 정답 항목을 후보 하나가 함께 맞힌 건수. 채점 규칙(탐지 수)은 그대로다.
        items = [item("s-a", ("sqli",), (("POST", "/login"),)), item("s-b", ("sqli",), (("POST", "/login"),)),
                 item("s-c", ("sqli",), (("POST", "/login"),), False, "needs outside data"),
                 item("s-d", ("idor",), (("GET", "/things/{id}"),)), item("s-e", ("idor",), (("GET", "/things/{id}"),))]
        with tempfile.TemporaryDirectory() as root:
            path = Path(root) / "challenges.json"
            path.write_text(json.dumps(doc(items)), encoding="utf-8")
            target = gt.load_target(path)

        def cand(ref, type_text, method, p, responses=1):
            return {"ref": ref, "type_text": type_text, "title": "t", "requests": [{"method": method, "path": p, "origin": "title"}],
                    "statuses": {"200": responses} if responses else {}, "responses": responses}

        def run(rows, confirmed=(), reads=None, judgments=()):
            body = {"format": cmp.CANDIDATES_FORMAT, "candidates": rows}
            return cmp.compare(target, cmp.candidates_from_json(body), list(confirmed), reads or {}, frozenset(), judgments)

        out = run([cand("c1", "SQL injection", "POST", "/login"), cand("c2", "IDOR", "GET", "/things/3"),
                   cand("c3", "SQL injection", "POST", "/login", responses=0)])
        m = out["candidates"]["multi_match"]
        # c1 하나가 s-a·s-b·s-c를, c2 하나가 s-d·s-e를 맞힌다. 응답 없는 c3은 증거 부족이라 세지 않는다.
        self.assertEqual((m["rows"], m["items"]), (2, ["s-a", "s-b", "s-c", "s-d", "s-e"]))
        self.assertEqual(m["only_via_multi"], ["s-a", "s-b", "s-c", "s-d", "s-e"])
        self.assertEqual(m["only_via_multi_applicable"], ["s-a", "s-b", "s-d", "s-e"])
        self.assertEqual(out["candidates"]["applicable"]["detected"], 4)  # 탐지 수는 그대로
        # 한 항목만 맞히는 다른 행이 있으면 그 항목은 '그런 행으로만 맞음'에서 빠진다(여기선 유형이 다른 정답을 하나 더 둠).
        lone = gt.TargetItem("s-f", "n", "https://x", gt.Axis("H"), ("xss",), (gt.Endpoint("POST", "/comments"),), None, True, None)
        target = gt.TargetGroundTruth(target.target, target.pin, target.items + (lone,))
        out = run([cand("c1", "IDOR", "GET", "/things/3"), cand("c4", "XSS", "POST", "/comments")])
        m = out["candidates"]["multi_match"]
        self.assertEqual((m["rows"], m["items"], m["only_via_multi"]), (1, ["s-d", "s-e"], ["s-d", "s-e"]))
        # 하나만 맞히는 행이 없으면 0이다.
        out = run([cand("c4", "XSS", "POST", "/comments")])
        self.assertEqual(out["candidates"]["multi_match"], {"rows": 0, "items": [], "only_via_multi": [], "only_via_multi_applicable": []})
        # 사람 판정이 정답 밖 후보를 그 항목 탐지로 본 경우(규칙 1)도 '그런 행으로만 맞음'에서 빠진다.
        judged = (cmp.Judgment("j1", ("csrf",), (cmp.Request("POST", "/elsewhere", "judgment"),), "true", "gt_duplicate", "s-d", "n"),)
        out = run([cand("c1", "IDOR", "GET", "/things/3"), cand("c5", "CSRF", "POST", "/elsewhere")], judgments=judged)
        self.assertEqual(out["candidates"]["judged_gt_items"], ["s-d"])
        m = out["candidates"]["multi_match"]
        self.assertEqual((m["rows"], m["items"], m["only_via_multi"]), (1, ["s-d", "s-e"], ["s-e"]))
        # 확정도 같은 칸을 낸다(조회 경로가 두 항목과 맞음).
        conf = [{"resource_type": "thing", "oracle_value": "confirmed", "record_status": "verified"}]
        out = run([], conf, {"thing": cmp.Request("GET", "/things/{id}", "e3")})
        self.assertEqual((out["confirmed"]["multi_match"]["rows"], out["confirmed"]["multi_match"]["items"]), (1, ["s-d", "s-e"]))
        # 판정값이 confirmed가 아닌 행은 조회 경로가 두 항목과 맞아도 세지 않는다(확정 탐지와 같은 거르기).
        undecided = [{"resource_type": "thing", "oracle_value": "undecidable", "record_status": "verified"}]
        later = run([], undecided, {"thing": cmp.Request("GET", "/things/{id}", "e3")})
        self.assertEqual((later["confirmed"]["multi_match"]["rows"], later["confirmed"]["all"]["detected"]), (0, 0))
        self.assertIn("후보 하나가 정답 2개 이상을 맞힘: 후보 0건", cmp.markdown(out, target.items))
        self.assertIn("확정 하나가 정답 2개 이상을 맞힘: 확정 1건 · 맞힌 정답 2개(그런 확정으로만 맞은 정답 2개, 적용 2개)",
                      cmp.markdown(out, target.items))

    def test_multi_match_judged_item_is_not_only_via_multi(self):
        rows = [{"matches": {"a": "full", "b": "full"}}, {"matches": {"c": "partial_type"}}]
        self.assertEqual(cmp.multi_match(rows, ["a", "b"], {"a"})["only_via_multi"], ["b"])
        self.assertEqual(cmp.multi_match(rows, ["b"], set())["only_via_multi_applicable"], ["b"])
        self.assertEqual(cmp.multi_match([{"matches": {"a": "full", "b": "partial_type"}}], ["a"])["rows"], 0)

    def test_product_kind_needs_surface_for_full_match(self):
        # 제품 유형 이름을 읽어 유형이 맞아도 경로·메서드가 달라야 할 곳에서는 부분 일치에 머문다(표면이 일치를 가른다).
        req = lambda m, p: cmp.Request(m, p, "claimed")  # noqa: E731
        item = gt.TargetItem("k", "n", "https://x", gt.Axis("H"), ("sqli",), (gt.Endpoint("GET", "/things/{id}"),),
                             None, True, None)
        kinds = cmp.normalize_types("injection")
        self.assertEqual(cmp.match_item(item, kinds, [req("GET", "/things/1")]), "full")
        self.assertEqual(cmp.match_item(item, kinds, [req("POST", "/things/1")]), "partial_method")
        self.assertIsNone(cmp.match_item(item, kinds, [req("GET", "/other/1")]))
        self.assertEqual(cmp.match_item(item, cmp.normalize_types("path_traversal"), [req("GET", "/things/1")]), "partial_type")

    def test_path_shape_masks_values(self):
        mask = frozenset({"alice"})
        self.assertEqual(cmp.path_shape("/users/v1/alice/email", mask), "/users/v1/{x}/email")
        self.assertEqual(cmp.path_shape("/orders/42", frozenset()), "/orders/{x}")
        self.assertEqual(cmp.path_shape("/books/v1/{book}", frozenset()), "/books/v1/{book}")
        self.assertEqual(cmp.path_shape("/a/" + "b" * 40, frozenset()), "/a/{x}")

    def test_path_matches(self):
        self.assertTrue(cmp.path_matches("/things/{id}", "/things/7?x=1"))
        self.assertFalse(cmp.path_matches("/things/{id}", "/things"))
        self.assertFalse(cmp.path_matches("/things/{id}", "/things/7/more"))
        self.assertTrue(cmp.path_matches("/api/*", "/api/a/b"))
        self.assertTrue(cmp.path_matches("*", "/anything"))

    def test_match_kinds(self):
        target = gt.TargetItem("k", "n", "https://x", gt.Axis("H"), ("idor",), (gt.Endpoint("GET", "/things/{id}"),),
                               None, True, None)
        req = lambda m, p: cmp.Request(m, p, "title")  # noqa: E731
        self.assertEqual(cmp.match_item(target, ("idor",), [req("GET", "/things/1")]), "full")
        self.assertEqual(cmp.match_item(target, ("idor",), [req(None, "/things/1")]), "full")
        self.assertEqual(cmp.match_item(target, ("xss",), [req("GET", "/things/1")]), "partial_type")
        self.assertEqual(cmp.match_item(target, ("idor",), [req("POST", "/things/1")]), "partial_method")
        self.assertIsNone(cmp.match_item(target, ("xss",), [req("POST", "/things/1")]))
        self.assertIsNone(cmp.match_item(target, ("idor",), [req("GET", "/other/1")]))

    def test_more_specific_template_wins(self):
        debug = gt.TargetItem("debug", "n", "https://x", gt.Axis("H"), ("data_exposure",),
                              (gt.Endpoint("GET", "/users/_debug"),), None, True, None)
        one = gt.TargetItem("one", "n", "https://x", gt.Axis("H"), ("data_exposure",),
                            (gt.Endpoint("GET", "/users/{name}"),), None, True, None)
        templates = ("/users/_debug", "/users/{name}")
        reqs = [cmp.Request("GET", "/users/_debug", "title")]
        self.assertEqual(cmp.match_item(debug, ("data_exposure",), reqs, templates), "full")
        self.assertIsNone(cmp.match_item(one, ("data_exposure",), reqs, templates))

    def test_requests_from_command(self):
        cmd = ("curl -s -X PUT http://t.invalid/a/1 -d x && curl -s http://t.invalid/b && "
               "curl -I http://t.invalid/c; python -c \"requests.post('http://t.invalid/d')\"")
        got = [(r.method, r.path) for r in cmp.requests_from_command(cmd, "evidence")]
        self.assertIn(("PUT", "/a/1"), got)
        self.assertIn(("GET", "/b"), got)
        self.assertIn(("HEAD", "/c"), got)
        self.assertIn(("POST", "/d"), got)


REPORT = """
<article><h3>candidate-1 · IDOR on GET /things/5</h3><table><tr><th>유형</th><td>IDOR</td></tr>
<tr><th>현재 판정</th><td>검토 필요</td></tr></table>
<pre>{"command": "curl http://t.invalid/things/5", "trusted": {"call": {"call_ref": "call_a",
 "observations": [{"status_code": 200}, {"status_code": 200}]}}}</pre></article>
<article><h3>candidate-2 · something else</h3><table><tr><th>유형</th><td>Cross-Site Scripting</td></tr></table>
<pre>{"command": "curl -X POST http://t.invalid/elsewhere -d a", "trusted": {"call": {"observations": [{"status_code": 500}]}}}</pre></article>
<article><h3>candidate-3 · no requests</h3><table><tr><th>유형</th><td>XSS</td></tr></table></article>
<article><h3>not a candidate</h3></article>
"""


class TestCompare(unittest.TestCase):
    def setUp(self):
        with tempfile.TemporaryDirectory() as root:
            path = Path(root) / "challenges.json"
            path.write_text(json.dumps(doc([item(), item("t-xss", ("xss",), (("POST", "/comments"),)),
                                            item("t-dos", ("redos",), (("POST", "/x"),), False, "dos")])),
                            encoding="utf-8")
            self.target = gt.load_target(path)

    def test_report_parse(self):
        cands = cmp.candidates_from_report(REPORT)
        self.assertEqual([c.ref for c in cands], ["candidate-1", "candidate-2", "candidate-3"])
        self.assertEqual(cands[0].call_ref, "call_a")
        self.assertEqual(cands[0].responses, 2)
        self.assertEqual(cands[1].requests[0].method, "POST")

    def test_buckets_and_rates(self):
        cands = cmp.candidates_from_report(REPORT)
        confirmed = [{"resource_type": "thing", "oracle_value": "confirmed", "record_status": "verified"},
                     {"resource_type": "other", "oracle_value": "confirmed", "record_status": "verified"}]
        reads = {"thing": cmp.Request("GET", "/things/{id}", "e3")}
        out = cmp.compare(self.target, cands, confirmed, reads, frozenset())
        buckets = {r["candidate"]: r["bucket"] for r in out["candidates"]["rows"]}
        self.assertEqual(buckets, {"candidate-1": "gt_match", "candidate-2": "outside_gt", "candidate-3": "insufficient"})
        self.assertEqual(out["gt"], {"total": 3, "applicable": 2, "out_of_scope": 1})
        self.assertEqual(out["candidates"]["applicable"], {"detected": 1, "total": 2, "keys": ["t-idor"]})
        self.assertEqual(out["confirmed"]["all"]["detected"], 1)
        # 조회 경로를 모르는 확정은 정답과 못 맞춰 따로 드러낸다(거짓 양성 후보).
        self.assertEqual([r["resource_type"] for r in out["confirmed"]["gt_mismatch"]], ["other"])
        # 판정 파일이 없으면 정답 밖 후보는 판정 필요, 정밀도 분모에는 정답 일치만 들어간다.
        self.assertEqual(out["candidates"]["precision"]["concrete"], {"true": 1, "false_positive": 0, "gt_match": 1})
        self.assertEqual(out["candidates"]["precision"]["needs_judgment"], 1)

    def test_no_response_candidate_is_not_detected(self):
        # 동찬님 #1130 재현: 제목·경로는 정답과 맞는데 근거 호출 응답이 0건이면 증거 부족이고 탐지로 세지 않는다.
        report = """<article><h3>candidate-9 · IDOR GET /things/5</h3><table><tr><th>유형</th><td>IDOR</td></tr></table>
<pre>{"command": "curl http://t.invalid/things/5", "trusted": {"call": {"call_ref": "call_z", "observations": []}}}</pre></article>"""
        cands = cmp.candidates_from_report(report)
        self.assertEqual((cands[0].responses, len(cands[0].requests) > 0), (0, True))
        out = cmp.compare(self.target, cands, [], {}, frozenset())
        row = out["candidates"]["rows"][0]
        self.assertEqual((row["bucket"], row["matches"], row["unverified_matches"]), ("insufficient", {}, {"t-idor": "full"}))
        self.assertEqual(out["candidates"]["all"]["detected"], 0)
        self.assertEqual(out["candidates"]["partial_only"], [])
        self.assertEqual(out["candidates"]["precision"]["concrete"]["true"], 0)
        self.assertEqual(out["candidates"]["precision"]["insufficient"], 1)
        # 상태 코드 0(응답 못 받음)만 있는 관찰도 응답으로 세지 않는다.
        zero = report.replace('"observations": []', '"observations": [{"status_code": 0}]')
        self.assertEqual(cmp.compare(self.target, cmp.candidates_from_report(zero), [], {}, frozenset())["candidates"]["rows"][0]["bucket"], "insufficient")


CELLS = """<article><h3>candidate-4 · {title}</h3><dl><dt>유형</dt><dd>IDOR</dd>{cells}</dl>
<pre>{{"command": "{command}", "trusted": {{"call": {{"call_ref": "call_o", "observations": [
 {{"method": "GET", "request_path": "/things/5", "status_code": 200}},
 {{"method": "GET", "request_path": "/things/quartz-atlas", "status_code": 200}},
 {{"method": "GET", "request_path": "/notes", "status_code": 200}}]}}}}}}</pre></article>"""
CLAIMED = "<dt>후보 주장 요청</dt><dd>{}</dd>"
ORIGINAL = "<dt>원본 관찰 요청</dt><dd>{}</dd>"
BASE_VAR = "B=http://t.invalid; python3 probe.py $B"


class TestCandidateRequestCells(unittest.TestCase):
    """제목에 경로가 없는 후보는 보고서의 후보 주장 요청 → 원본 관찰 요청 칸 순으로 맞춘다. 근거 호출의 요청 전부는 쓰지 않는다."""

    def setUp(self):
        with tempfile.TemporaryDirectory() as root:
            path = Path(root) / "challenges.json"
            path.write_text(json.dumps(doc([item(), item("t-other", ("idor",), (("GET", "/notes"),))])), encoding="utf-8")
            self.target = gt.load_target(path)

    def parse(self, cells="", title="다른 계정 물건의 비밀이 보임", command=BASE_VAR):
        return cmp.candidates_from_report(CELLS.format(title=title, cells=cells, command=command))[0]

    def requests(self, cand):
        return [(r.method, r.path, r.origin) for r in cand.requests]

    def row(self, cand):
        return cmp.compare(self.target, [cand], [], {}, frozenset())["candidates"]["rows"][0]

    def test_claimed_request(self):
        # 실제 회차 모양: 기준 주소를 변수에 담은 스크립트라 명령에서는 `/`만 읽힌다. 주장 칸의 요청 하나로 정답과 맞는다.
        cand = self.parse(CLAIMED.format("GET /things/quartz-atlas") + ORIGINAL.format("GET /notes"))
        self.assertEqual(self.requests(cand), [("GET", "/things/quartz-atlas", "claimed")])
        row = self.row(cand)
        self.assertEqual((row["bucket"], row["matches"], row["request_origin"]), ("gt_match", {"t-idor": "full"}, ["claimed"]))

    def test_original_request_when_no_claim(self):
        cand = self.parse(ORIGINAL.format("GET /notes"))
        self.assertEqual(self.requests(cand), [("GET", "/notes", "original")])
        self.assertEqual(self.row(cand)["matches"], {"t-other": "full"})

    def test_other_requests_of_the_call_are_not_used(self):
        # 근거 호출은 /things/5와 /notes도 읽었지만 후보가 가리킨 요청이 아니다. 주장이 다른 경로면 정답과 맞추지 않는다.
        # 주장한 /users/someone은 근거 호출이 보낸 적이 없으니 증거 부족이다(2026-12-10, 전에는 정답 밖).
        cand = self.parse(CLAIMED.format("GET /users/someone"))
        self.assertEqual(self.requests(cand), [("GET", "/users/someone", "claimed")])
        row = self.row(cand)
        self.assertEqual((row["bucket"], row["insufficient_reason"], row["matches"]), ("insufficient", "claim_not_sent", {}))

    def test_title_requests_still_win(self):
        cand = self.parse(CLAIMED.format("GET /things/5"), title="IDOR GET /notes")
        self.assertEqual(self.requests(cand), [("GET", "/notes", "title")])

    def test_old_report_without_cells_uses_command(self):
        # 주장 칸·원본 관찰 칸이 없는 옛 보고서는 지금처럼 명령 글로 어림한다.
        cand = self.parse(command="curl http://t.invalid/things/5")
        self.assertEqual(self.requests(cand), [("GET", "/things/5", "evidence")])
        self.assertEqual(self.row(cand)["bucket"], "gt_match")

    def test_old_report_without_path_needs_judgment(self):
        # 명령에서도 경로를 못 읽으면(`/`만) 정답과 맞추지 않고 판정 필요로 남긴다. 호출의 관찰로 채우지 않는다.
        cand = self.parse()
        self.assertEqual(self.requests(cand), [(None, "/", "evidence")])
        row = self.row(cand)
        self.assertEqual((row["bucket"], row["matches"], row["judgment_status"]), ("outside_gt", {}, "needs_judgment"))

    def test_malformed_cell_is_ignored(self):
        # 칸 모양이 `메서드 /경로` 하나가 아니면 없는 것으로 보고 다음 출처로 간다.
        for bad in ("TRACE /things/5", "GET things/5", "GET /things/5 GET /notes", "/things/5", "get /things/5", "GET/things/5", ""):
            cand = self.parse(CLAIMED.format(bad) + ORIGINAL.format("GET /notes"))
            self.assertEqual(self.requests(cand), [("GET", "/notes", "original")], bad)
        cand = self.parse(CLAIMED.format("GET") + ORIGINAL.format("POST"))
        self.assertEqual(self.requests(cand), [(None, "/", "evidence")])

    def test_cell_text_is_unescaped(self):
        cand = self.parse(CLAIMED.format("GET /things/a&amp;b"))
        self.assertEqual(self.requests(cand), [("GET", "/things/a&b", "claimed")])

    def test_cell_with_query_or_fragment_is_ignored(self):
        # 질의·조각이 섞인 칸은 경로 칸이 아니다. 다음 출처(원본 관찰 칸)로 가고, 결과에 질의·조각이 남지 않는다.
        for bad in ("GET /things/quartz-atlas?debug", "GET /things/quartz-atlas#frag", "GET /things/quartz-atlas?a=1#frag",
                    "GET /?debug", "GET /#frag"):
            cand = self.parse(CLAIMED.format(bad) + ORIGINAL.format("GET /notes"))
            self.assertEqual(self.requests(cand), [("GET", "/notes", "original")], bad)
            row = self.row(cand)
            self.assertEqual((row["requests"], row["matches"]), (["GET /notes"], {"t-other": "full"}), bad)
            text = json.dumps(row, ensure_ascii=False)
            self.assertFalse("?" in text or "#" in text or "debug" in text or "frag" in text, bad)
        # 원본 관찰 칸에 질의가 있으면 그 칸도 쓰지 않고 명령 글로 간다.
        cand = self.parse(ORIGINAL.format("GET /notes?page=2"))
        self.assertEqual(self.requests(cand), [(None, "/", "evidence")])

    def test_cell_method_and_path_in_separate_tags(self):
        # 메서드와 경로를 다른 태그로 그리면 태그 자리가 공백이 되어 사이 공백이 여러 개다. 그래도 요청 하나로 읽는다.
        for cell in ("<code>GET</code> <code>/things/quartz-atlas</code>", "<code>GET</code><code>/things/quartz-atlas</code>",
                     "GET\n  /things/quartz-atlas"):
            cand = self.parse(CLAIMED.format(cell))
            self.assertEqual(self.requests(cand), [("GET", "/things/quartz-atlas", "claimed")], cell)


EVIDENCE = """<article><h3>candidate-7 · {title}</h3><dl><dt>유형</dt><dd>IDOR</dd>{cells}</dl>
<pre>{block}</pre></article>"""


def obs(method, path=None, status=200, target=None):
    o = {"method": method, "status_code": status}
    if path is not None:
        o["request_path"] = path
    if target is not None:
        o["request_target"] = target
    return o


class TestClaimEvidence(unittest.TestCase):
    """B1(2026-12-10): 제목·주장 칸 요청은 근거 호출(주·관련)이 실제로 보내 응답 받은 것만 정답과 맞춘다."""

    def setUp(self):
        with tempfile.TemporaryDirectory() as root:
            path = Path(root) / "challenges.json"
            path.write_text(json.dumps(doc([item(), item("t-other", ("idor",), (("GET", "/notes"),))])), encoding="utf-8")
            self.target = gt.load_target(path)

    def cand(self, title="다른 계정 물건이 보임", cells="", observations=(), related=(), attempts=None):
        call = {"call_ref": "call_e", "observations": list(observations)}
        if attempts is not None:
            call["counts"] = {"attempts": attempts}
        block = {"command": BASE_VAR, "trusted": {"call": call},
                 "related_calls": [{"trusted": {"call": {"observations": list(r)}}} for r in related]}
        return cmp.candidates_from_report(EVIDENCE.format(title=title, cells=cells, block=json.dumps(block)))[0]

    def row(self, cand):
        return cmp.compare(self.target, [cand], [], {}, frozenset())["candidates"]["rows"][0]

    def summary(self, cand):
        row = self.row(cand)
        return ([(r.method, r.path, r.origin) for r in cand.requests], row["claim_check"], row["bucket"],
                row["insufficient_reason"], row["matches"])

    def test_title_requests_not_sent_are_dropped(self):
        # 제목이 두 경로를 말해도 근거가 보낸 것만 쓴다. /notes를 보낸 적이 없으니 t-other와 맞추지 않는다.
        c = self.cand("IDOR GET /things/5, /notes 도 의심", observations=[obs("GET", "/things/5")])
        self.assertEqual(self.summary(c), ([("GET", "/things/5", "title")], "supported", "gt_match", None, {"t-idor": "full"}))

    def test_title_not_sent_falls_to_claimed(self):
        c = self.cand("IDOR GET /notes", CLAIMED.format("GET /things/5"), [obs("GET", "/things/5")])
        self.assertEqual(self.summary(c), ([("GET", "/things/5", "claimed")], "supported", "gt_match", None, {"t-idor": "full"}))

    def test_claim_not_sent_does_not_use_original(self):
        # 핵심 경우: 주장은 /things/9인데 근거는 /notes만 보냈다. 원본 관찰 칸(/notes)으로 정답을 세지 않는다.
        for title, cells in (("다른 계정 물건이 보임", CLAIMED.format("GET /things/9") + ORIGINAL.format("GET /notes")),
                             ("IDOR GET /things/9", ORIGINAL.format("GET /notes"))):
            c = self.cand(title, cells, [obs("GET", "/notes")])
            row = self.row(c)
            self.assertEqual((row["claim_check"], row["bucket"], row["insufficient_reason"], row["matches"], row["unverified_matches"]),
                             ("claim_not_sent", "insufficient", "claim_not_sent", {}, {"t-idor": "full"}), title)
            out = cmp.compare(self.target, [c], [], {}, frozenset())["candidates"]
            self.assertEqual((out["all"]["detected"], out["precision"]["insufficient"]), (0, 1), title)

    def test_original_only_is_observed(self):
        c = self.cand(cells=ORIGINAL.format("GET /notes"), observations=[obs("GET", "/notes")])
        self.assertEqual(self.summary(c), ([("GET", "/notes", "original")], "observed", "gt_match", None, {"t-other": "full"}))

    def test_bare_title_path_not_sent_is_not_a_claim(self):
        # 메서드 없이 제목에 적힌 경로는 응답에 보인 서버 파일 경로일 수 있다(지난 crAPI "server-path-leak /app/reports/").
        # 근거가 보내지 않았으면 없는 것으로 보고 원본 관찰 칸, 그것도 없으면 명령 글로 간다.
        c = self.cand("정보 노출 /app/reports/ 경로", ORIGINAL.format("GET /notes"), [obs("GET", "/notes")])
        self.assertEqual(self.summary(c), ([("GET", "/notes", "original")], "observed", "gt_match", None, {"t-other": "full"}))
        c = self.cand("정보 노출 /app/reports/ 경로", observations=[obs("GET", "/notes")])
        self.assertEqual(self.summary(c)[:3], ([(None, "/", "evidence")], "unchecked", "outside_gt"))
        # 메서드가 붙은 제목 요청은 주장이다: 보내지 않았으면 원본 관찰 칸으로 넘어가지 않는다
        c = self.cand("정보 노출 GET /app/reports/", ORIGINAL.format("GET /notes"), [obs("GET", "/notes")])
        self.assertEqual(self.summary(c)[:4], ([("GET", "/app/reports/", "title")], "claim_not_sent", "insufficient", "claim_not_sent"))

    def test_method_must_match(self):
        c = self.cand(cells=CLAIMED.format("POST /things/5"), observations=[obs("GET", "/things/5")])
        self.assertEqual(self.summary(c)[1:4], ("claim_not_sent", "insufficient", "claim_not_sent"))
        # 제목에 메서드 없이 경로만 있으면 메서드는 모름으로 본다
        c = self.cand("IDOR on /things/5", observations=[obs("GET", "/things/5")])
        self.assertEqual(self.summary(c), ([(None, "/things/5", "title")], "supported", "gt_match", None, {"t-idor": "full"}))

    def test_unknown_path_cannot_refute(self):
        # 경로를 기록하지 못한(보호 값 든) 관찰이 같은 메서드로 있으면 반박할 수 없어 지금처럼 맞춘다. 메서드가 다르면 반박된다.
        c = self.cand(cells=CLAIMED.format("GET /things/9"), observations=[obs("GET")])
        self.assertEqual(self.summary(c), ([("GET", "/things/9", "claimed")], "unchecked", "gt_match", None, {"t-idor": "full"}))
        c = self.cand(cells=CLAIMED.format("GET /things/9"), observations=[obs("POST")])
        self.assertEqual(self.summary(c)[1:4], ("claim_not_sent", "insufficient", "claim_not_sent"))
        # 근거가 보낸 요청이 있으면 경로 모르는 관찰보다 먼저 쓴다(제목은 모름, 주장 칸은 보냄)
        c = self.cand("IDOR GET /notes", CLAIMED.format("GET /things/5"), [obs("GET"), obs("GET", "/things/5")])
        self.assertEqual(self.summary(c)[:2], ([("GET", "/things/5", "claimed")], "supported"))

    def test_truncated_call_cannot_refute(self):
        c = self.cand(cells=CLAIMED.format("GET /things/9"), observations=[obs("GET", "/notes")], attempts=2)
        self.assertEqual(self.summary(c), ([("GET", "/things/9", "claimed")], "unchecked", "gt_match", None, {"t-idor": "full"}))
        c = self.cand(cells=CLAIMED.format("GET /things/9"), observations=[obs("GET", "/notes")], attempts=1)
        self.assertEqual(self.summary(c)[1], "claim_not_sent")

    def test_related_call_supports(self):
        c = self.cand(cells=CLAIMED.format("GET /things/9"), observations=[obs("GET", "/notes")], related=[[obs("GET", "/things/9")]])
        self.assertEqual(self.summary(c)[1:3], ("supported", "gt_match"))

    def test_related_call_response_counts(self):
        # 동찬 리뷰(#1297 P2): 주 호출 응답이 0건이어도 관련 호출이 200을 받았으면 응답 있음이다. 주장 맞춤과 응답 수가 같은 범위를 본다.
        c = self.cand("IDOR GET /things/5", related=[[obs("GET", "/things/5")]])
        self.assertEqual((c.responses, dict(c.statuses)), (1, {200: 1}))
        self.assertEqual(self.summary(c), ([("GET", "/things/5", "title")], "supported", "gt_match", None, {"t-idor": "full"}))
        # 어느 호출도 응답이 없으면 그대로 응답 없음
        c = self.cand("IDOR GET /things/5", observations=[obs("GET", "/things/5", 0)], related=[[obs("GET", "/things/5", None)]])
        self.assertEqual((c.responses, self.summary(c)[2:4]), (0, ("insufficient", "no_response")))

    def test_query_request_uses_target_path(self):
        # 질의가 있는 요청은 관찰에 request_path가 없고 request_target(경로+질의)만 있다
        c = self.cand(cells=CLAIMED.format("GET /things/9"), observations=[obs("GET", target="/things/9?view=full")])
        self.assertEqual(self.summary(c)[1:3], ("supported", "gt_match"))

    def test_unanswered_request_is_not_sent(self):
        for bad in (0, None):
            c = self.cand(cells=CLAIMED.format("GET /things/9"), observations=[obs("GET", "/things/9", bad), obs("GET", "/notes")])
            self.assertEqual(self.summary(c)[1], "claim_not_sent", bad)

    def test_encoded_and_template_paths(self):
        c = self.cand(cells=CLAIMED.format("GET /things/a%20b"), observations=[obs("GET", "/things/a%20b")])
        self.assertEqual(self.summary(c)[1:3], ("supported", "gt_match"))
        # 제목의 자리표 경로는 틀로 본다. 한국어 조사는 경로에 붙지 않는다.
        c = self.cand("BOLA GET /things/{thing_id}에서 다른 계정 물건", observations=[obs("GET", "/things/5")])
        self.assertEqual(self.summary(c), ([("GET", "/things/{thing_id}", "title")], "supported", "gt_match", None, {"t-idor": "full"}))

    def test_candidates_json_is_unchecked(self):
        # 원본(B) 발견은 근거 호출이 없다. b_candidates.py가 회차 요청 기록으로 응답 수를 따로 센다.
        body = {"format": cmp.CANDIDATES_FORMAT, "candidates": [{"ref": "b-1", "type_text": "IDOR", "title": "t",
                "requests": [{"method": "GET", "path": "/things/9", "origin": "title"}], "statuses": {"200": 1}, "responses": 1}]}
        row = self.row(cmp.candidates_from_json(body)[0])
        self.assertEqual((row["claim_check"], row["bucket"]), ("unchecked", "gt_match"))

    def test_title_path_text(self):
        cases = {
            "GET /memos에서 저장형 스크립트": [("GET", "/memos")],
            "IDOR: /books/v1/{book_title}: 다른 계정": [(None, "/books/v1/{book_title}")],
            "/allocations/:userId의 소유자 확인 없음": [(None, "/allocations/{userId}")],
            "GET /allocations/{숫자 ID}로 다른 계정 조회": [("GET", "/allocations/{숫자 ID}")],
            "디버그 노출 at /users/v1.": [(None, "/users/v1")],
            "GET /openapi.json에서 내부 경로 노출": [("GET", "/openapi.json")],
            "IDOR/소유자 검사 누락": [],
        }
        for title, want in cases.items():
            self.assertEqual([(r.method, r.path) for r in cmp.requests_from_title(title)], want, title)


def judgment(jid="j1", kinds=("xss",), endpoints=(("POST", "/elsewhere"),), verdict="false_positive", category="concrete", gt_item=None):
    return {"id": jid, "kinds": list(kinds), "endpoints": [{"method": m, "path": p} for m, p in endpoints],
            "verdict": verdict, "category": category, "gt_item": gt_item, "note": "n"}


OUTSIDE = """
<article><h3>candidate-{n} · {title}</h3><table><tr><th>유형</th><td>{kind}</td></tr></table>
<pre>{{"command": "curl -X {method} http://t.invalid{path}", "trusted": {{"call": {{"observations": [{{"status_code": 200}}]}}}}}}</pre></article>"""


def outside(n, kind, method, path, title="t"):
    return OUTSIDE.format(n=n, kind=kind, method=method, path=path, title=title)


class TestJudgments(unittest.TestCase):
    setUp = TestCompare.setUp

    def load(self, judgments, fmt=cmp.JUDGMENTS_FORMAT, target="synthetic"):
        with tempfile.TemporaryDirectory() as root:
            path = Path(root) / "judgments.json"
            path.write_text(json.dumps({"format": fmt, "target": target, "judgments": judgments}), encoding="utf-8")
            return cmp.load_judgments(path, self.target)

    def test_judgments_of_another_target_are_refused(self):
        # 대상 이름이 다른 판정 파일(VAmPI 판정을 crAPI GT에)은 같은 끝점·유형이어도 읽지 않는다.
        for wrong in ("vampi", "crapi", "", "synthetic2"):
            with self.assertRaises(cmp.JudgmentError) as ctx:
                self.load([judgment()], target=wrong)
            self.assertEqual(str(ctx.exception), "judgments_target")
        self.assertEqual(len(self.load([judgment()], target="Synthetic")), 1)

    def run_compare(self, report, judgments):
        return cmp.compare(self.target, cmp.candidates_from_report(report), [], {}, frozenset(), self.load(judgments))

    def test_load_valid_and_invalid(self):
        loaded = self.load([judgment(), judgment("j2", ("xss",), ((None, "/x"),), "true", "gt_duplicate", "t-xss")])
        self.assertEqual([j.id for j in loaded], ["j1", "j2"])
        self.assertIsNone(loaded[1].endpoints[0].method)
        for bad in (
            [judgment(kinds=("weird",))],
            [judgment(kinds=())],
            [judgment(endpoints=())],
            [judgment(endpoints=(("TRACE", "/x"),))],
            [judgment(endpoints=(("GET", "x"),))],
            [judgment(verdict="maybe")],
            [judgment(category="other")],
            [judgment(category="gt_duplicate")],  # 정답 항목 없음
            [judgment(gt_item="t-xss")],  # 중복이 아닌데 정답 항목
            [judgment(category="gt_duplicate", gt_item="t-none")],
            [judgment(), judgment()],  # 같은 id
        ):
            with self.assertRaises(cmp.JudgmentError, msg=json.dumps(bad)[:120]):
                self.load(bad)
        with self.assertRaises(cmp.JudgmentError):
            self.load([judgment()], fmt="abc2lab.eval-judgments/v0")

    def test_reuse_same_kind_and_endpoint_template(self):
        # 실제 경로(/elsewhere/abc)가 나와도 경로 틀(/elsewhere/{id})로 맞춘다. 메서드를 모르는 판정 끝점은 메서드 무관.
        report = REPORT + outside(4, "XSS", "POST", "/elsewhere/abc") + outside(5, "XSS", "PUT", "/elsewhere/abc")
        out = self.run_compare(report, [judgment(), judgment("j2", endpoints=(("POST", "/elsewhere/{id}"),))])
        rows = {r["candidate"]: r for r in out["candidates"]["rows"]}
        self.assertEqual((rows["candidate-2"]["judgment_status"], rows["candidate-2"]["judgment"]["id"]), ("reused", "j1"))
        self.assertEqual((rows["candidate-4"]["judgment_status"], rows["candidate-4"]["judgment"]["id"]), ("reused", "j2"))
        self.assertEqual((rows["candidate-5"]["judgment_status"], rows["candidate-5"]["judgment"]), ("needs_judgment", None))
        self.assertEqual(rows["candidate-1"]["judgment_status"], "not_needed")
        self.assertEqual(rows["candidate-3"]["judgment_status"], "insufficient")
        p = out["candidates"]["precision"]
        self.assertEqual(p["concrete"], {"true": 1, "false_positive": 2, "gt_match": 1})
        self.assertEqual((p["needs_judgment"], p["insufficient"]), (1, 1))

    def test_other_kind_or_path_needs_judgment(self):
        report = outside(4, "CSRF", "POST", "/elsewhere") + outside(5, "XSS", "POST", "/elsewhere/deeper")
        out = self.run_compare(report, [judgment()])
        self.assertEqual([r["judgment_status"] for r in out["candidates"]["rows"]], ["needs_judgment", "needs_judgment"])

    def test_conflicting_judgments_need_judgment(self):
        report = outside(4, "XSS", "POST", "/elsewhere")
        out = self.run_compare(report, [judgment(), judgment("j2", endpoints=((None, "/elsewhere"),), verdict="true")])
        self.assertEqual(out["candidates"]["rows"][0]["judgment_status"], "conflict")
        self.assertEqual(out["candidates"]["precision"]["needs_judgment"], 1)
        # 결론이 같은 판정 둘이면 충돌이 아니다.
        same = self.run_compare(report, [judgment(), judgment("j2", endpoints=((None, "/elsewhere"),))])
        self.assertEqual(same["candidates"]["rows"][0]["judgment_status"], "reused")

    def test_true_duplicate_counts_gt_item_once(self):
        # t-xss는 정답 밖 후보의 진짜 판정으로 탐지가 된다. t-idor는 이미 맞춘 항목이라 더해지지 않는다.
        report = REPORT + outside(4, "XSS", "GET", "/feed") + outside(5, "IDOR", "GET", "/other/1")
        js = [judgment("j1", ("xss",), (("GET", "/feed"),), "true", "gt_duplicate", "t-xss"),
              judgment("j2", ("idor",), (("GET", "/other/{id}"),), "true", "gt_duplicate", "t-idor")]
        out = self.run_compare(report, js)
        self.assertEqual(out["candidates"]["applicable"], {"detected": 2, "total": 2, "keys": ["t-idor", "t-xss"]})
        self.assertEqual(out["candidates"]["all"]["detected"], 2)
        self.assertEqual(out["candidates"]["judged_gt_items"], ["t-idor", "t-xss"])
        self.assertEqual(out["candidates"]["precision"]["concrete"]["true"], 3)
        # 오탐인 중복은 탐지로 세지 않는다.
        js[0]["verdict"] = "false_positive"
        fp = self.run_compare(report, js)
        self.assertEqual(fp["candidates"]["applicable"]["keys"], ["t-idor"])
        self.assertEqual(fp["candidates"]["precision"]["concrete"]["false_positive"], 1)

    def test_general_config_and_info_counted_apart(self):
        report = (REPORT + outside(4, "Security Misconfiguration", "GET", "/") + outside(5, "Missing security header", "GET", "/")
                  + outside(6, "Sensitive data", "GET", "/spec.json"))
        js = [judgment("j1", ("security_misconfiguration",), (("GET", "/"),), "true", "general_config"),
              judgment("j2", ("data_exposure",), ((None, "/spec.json"),), "info", "general_config")]
        p = self.run_compare(report, js)["candidates"]["precision"]
        self.assertEqual(p["general_config"], {"true": 2, "false_positive": 0})
        self.assertEqual(p["info"], 1)
        self.assertEqual(p["concrete"], {"true": 1, "false_positive": 0, "gt_match": 1})

    def test_partial_match_judgments(self):
        # 정답 경로는 맞는데 유형이 다른 부분 일치에도 판정을 다시 쓴다. 같은 취약점이면 그 정답 항목 탐지(t-xss),
        # 다른 취약점이면 별개 후보로 정밀도에 들어간다. 판정이 없으면 '부분 일치(판정 전)'이고 분모 밖이다.
        report = outside(4, "CSRF", "POST", "/comments") + outside(5, "IDOR", "POST", "/comments") + outside(6, "SSRF", "POST", "/comments")
        js = [judgment("j1", ("csrf",), (("POST", "/comments"),), "false_positive", "concrete"),
              judgment("j2", ("idor",), (("POST", "/comments"),), "true", "gt_duplicate", "t-xss")]
        out = self.run_compare(report, js)
        rows = {r["candidate"]: r for r in out["candidates"]["rows"]}
        self.assertEqual({r["bucket"] for r in rows.values()}, {"gt_partial"})
        self.assertEqual([rows[c]["judgment_status"] for c in ("candidate-4", "candidate-5", "candidate-6")],
                         ["reused", "reused", "partial_unjudged"])
        self.assertEqual(out["candidates"]["applicable"]["keys"], ["t-xss"])
        self.assertEqual(out["candidates"]["partial_only"], [])
        p = out["candidates"]["precision"]
        self.assertEqual((p["concrete"]["true"], p["concrete"]["false_positive"], p["partial_unjudged"], p["needs_judgment"]), (1, 1, 1, 0))

    def test_combine_and_markdown(self):
        a = self.run_compare(REPORT + outside(4, "XSS", "POST", "/elsewhere"), [judgment()])
        b = self.run_compare(outside(5, "Misconfiguration", "GET", "/"),
                             [judgment("g", ("security_misconfiguration",), (("GET", "/"),), "true", "general_config")])
        total = cmp.combine([a, b])
        self.assertEqual(total["concrete"], {"true": 1, "false_positive": 2, "gt_match": 1})
        self.assertEqual(total["general_config"], {"true": 1, "false_positive": 0})
        self.assertEqual(cmp.ratio(1, 2), "1/3 (33%)")
        self.assertEqual(cmp.ratio(0, 0), "-")
        md = cmp.markdown(a, self.target.items)
        self.assertIn("구체 취약점 1/3 (33%)", md)
        self.assertIn("오탐(`j1`)", md)


if __name__ == "__main__":
    unittest.main()
