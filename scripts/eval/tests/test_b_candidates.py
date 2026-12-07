"""B 발견 → 정답 비교 후보 변환. 발견의 요청과 계측기가 실제로 보낸 요청을 맞춘다."""

from __future__ import annotations

import json
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

import b_candidates as bc  # noqa: E402
import ground_truth as gt  # noqa: E402
import gt_compare as cmp  # noqa: E402


def finding(ref="1", name="IDOR on GET /books/v1/{title}", vulnclass="IDOR", evidence="", summary="", **extra):
    return {"id": ref, "finding_id": ref, "name": name, "vulnclass": vulnclass, "evidence": evidence, "summary": summary,
            "status": "pending", **extra}


def export(*items):
    return {"format": bc.EXPORT_FORMAT, "findings": {"items": list(items)}}


def sent(method="GET", path="/books/v1/abc", status=200):
    return {"method": method, "path": path, "status": status}


class TestCandidates(unittest.TestCase):
    def test_title_request_is_matched_to_what_was_sent(self):
        rows = bc.candidates(export(finding()), [sent(), sent(status=404), sent("DELETE"), sent(path="/books/v1")])
        self.assertEqual(rows[0]["requests"], [{"method": "GET", "path": "/books/v1/{title}", "origin": "title"}])
        self.assertEqual((rows[0]["responses"], rows[0]["statuses"]), (2, {"200": 1, "404": 1}))
        self.assertEqual(rows[0]["type_text"], "IDOR · IDOR on GET /books/v1/{title}")

    def test_a_claim_never_sent_has_no_response(self):
        rows = bc.candidates(export(finding(name="XSS on POST /comments", vulnclass="XSS")),
                             [sent(), sent("GET", "/comments"), sent("POST", "/comments", status=None)])
        self.assertEqual((rows[0]["responses"], rows[0]["statuses"]), (0, {}))

    def test_requests_fall_back_to_evidence_then_summary(self):
        rows = bc.candidates(export(
            finding("1", name="Broken access", evidence="$ curl -X DELETE http://target:5000/users/v1/bob"),
            finding("2", name="Leak", evidence="no command", summary="Data returned by GET /users/v1/_debug to anyone"),
            finding("3", name="Vague", evidence="", summary="something is wrong"),
        ), [sent("DELETE", "/users/v1/bob", 204), sent("GET", "/users/v1/_debug")])
        self.assertEqual([(r["requests"][:1], r["responses"]) for r in rows], [
            ([{"method": "DELETE", "path": "/users/v1/bob", "origin": "evidence"}], 1),
            ([{"method": "GET", "path": "/users/v1/_debug", "origin": "related"}], 1),
            ([], 0)])

    def test_missing_raw_log_is_an_error_not_zero_evidence(self):
        with tempfile.TemporaryDirectory() as root:
            meter = Path(root)
            (meter / bc.REQUESTS).write_text('{"kind":"request","seq":1,"status":200}\n', encoding="utf-8")
            with self.assertRaisesRegex(bc.InputError, "raw_path_log_missing"):
                bc.sent_requests(meter)
            (meter / bc.RAW_PATHS).write_text('{"seq":1,"method":"GET","path":"/a"}\n{"seq":2,"method":"GET","path":"/b"}\n',
                                              encoding="utf-8")
            self.assertEqual(bc.sent_requests(meter),
                             [{"method": "GET", "path": "/a", "status": 200}, {"method": "GET", "path": "/b", "status": None}])

    def test_failed_export_is_not_zero_findings(self):
        with self.assertRaisesRegex(bc.InputError, "export_findings_unavailable"):
            bc.candidates({"format": bc.EXPORT_FORMAT, "findings": {"error": "export_http_500"}}, [])

    def test_output_is_scored_like_report_candidates(self):
        with tempfile.TemporaryDirectory() as root:
            root = Path(root)
            truth = {"format": gt.GT_FORMAT_V2, "target": "synthetic", "pin": {"commit": "0" * 40}, "challenges": [
                {"key": "t-idor", "name": "n", "source": "https://example.invalid/src", "axis": "H", "vuln_types": ["idor"],
                 "endpoints": [{"method": "GET", "path": "/books/v1/{title}"}], "resource": None,
                 "needs": {"accounts": 2, "admin": False, "write": False, "destructive": False, "external": False, "dos": False},
                 "applicable": True, "out_of_scope_reason": None, "note": None}]}
            (root / "gt.json").write_text(json.dumps(truth), encoding="utf-8")
            (root / "e.json").write_text(json.dumps(export(finding(), finding("2", name="IDOR on GET /never", vulnclass="IDOR"))),
                                         encoding="utf-8")
            (root / bc.REQUESTS).write_text('{"kind":"request","seq":1,"status":200}\n', encoding="utf-8")
            (root / bc.RAW_PATHS).write_text('{"seq":1,"method":"GET","path":"/books/v1/x"}\n', encoding="utf-8")
            self.assertEqual(bc.main(["--export", str(root / "e.json"), "--meter", str(root), "--out", str(root / "c.json")]), 0)
            self.assertEqual(cmp.main(["--gt", str(root / "gt.json"), "--candidates-json", str(root / "c.json"),
                                       "--json", str(root / "r.json")]), 0)
            result = json.loads((root / "r.json").read_text(encoding="utf-8"))
            self.assertEqual({r["candidate"]: r["bucket"] for r in result["candidates"]["rows"]},
                             {"b-finding-1": "gt_match", "b-finding-2": "insufficient"})


if __name__ == "__main__":
    unittest.main()
