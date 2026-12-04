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
        self.assertIsNone(out["candidates"]["precision"]["outside_gt_true"])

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
        self.assertEqual(out["candidates"]["precision"]["gt_match"], 0)
        # 상태 코드 0(응답 못 받음)만 있는 관찰도 응답으로 세지 않는다.
        zero = report.replace('"observations": []', '"observations": [{"status_code": 0}]')
        self.assertEqual(cmp.compare(self.target, cmp.candidates_from_report(zero), [], {}, frozenset())["candidates"]["rows"][0]["bucket"], "insufficient")


if __name__ == "__main__":
    unittest.main()
