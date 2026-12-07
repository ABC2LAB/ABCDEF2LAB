"""B 발견 → 정답 비교 후보 변환. 발견의 요청과 계측기가 실제로 보낸 요청을 맞춘다."""

from __future__ import annotations

import json
import os
import stat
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


def req(seq, status, *, kind="request", sent="yes", response="complete"):
    """계측기 요청 행(engine-requests.jsonl)의 판정에 쓰는 칸."""
    return {"kind": kind, "seq": seq, "status": status, "sent": sent, "response": response}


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
            (meter / bc.REQUESTS).write_text(json.dumps(req(1, 200)) + "\n", encoding="utf-8")
            with self.assertRaisesRegex(bc.InputError, "raw_path_log_missing"):
                bc.sent_requests(meter)
            (meter / bc.RAW_PATHS).write_text('{"seq":1,"method":"GET","path":"/a"}\n{"seq":2,"method":"GET","path":"/b"}\n',
                                              encoding="utf-8")
            # seq 2는 요청 행이 없다(끝까지 기록되지 않음) → 보낸 요청으로 세지 않는다.
            self.assertEqual(bc.sent_requests(meter), [{"method": "GET", "path": "/a", "reached": True, "status": 200}])
            (meter / bc.REQUESTS).unlink()
            with self.assertRaisesRegex(bc.InputError, "requests_log_unreadable"):
                bc.sent_requests(meter)

    def test_only_target_answers_count_and_unsent_paths_are_dropped(self):
        # #1148 리뷰: 대상에 닿기 전 계측기가 쓴 502(response none)는 응답이 아니다. 대상이 돌려준 502는 응답이다.
        # 경로 행은 대상에 넘기기 전에 쓰이므로 sent=no·봉인 뒤 거부 행의 경로는 보낸 요청이 아니다.
        with tempfile.TemporaryDirectory() as root:
            meter = Path(root)
            rows = [req(1, 502, response="none"), req(2, 502), req(3, 0, sent="no", response="none"),
                    req(4, 503, kind="rejected", sent="no", response="none"), req(5, 200, sent="uncertain")]
            (meter / bc.REQUESTS).write_text("".join(json.dumps(r) + "\n" for r in rows), encoding="utf-8")
            (meter / bc.RAW_PATHS).write_text("".join(json.dumps({"seq": i, "method": "GET", "path": f"/p{i}"}) + "\n"
                                                      for i in range(1, 6)), encoding="utf-8")
            # #1148 리뷰: sent=uncertain은 응답 칸이 있어도 실제 도달이 아니다(따로 남지만 근거로 세지 않는다).
            self.assertEqual(bc.sent_requests(meter), [{"method": "GET", "path": "/p1", "reached": True, "status": None},
                                                       {"method": "GET", "path": "/p2", "reached": True, "status": 502},
                                                       {"method": "GET", "path": "/p5", "reached": False, "status": None}])
            claims = export(finding("1", name="X on GET /p1"), finding("2", name="X on GET /p2"), finding("5", name="X on GET /p5"))
            self.assertEqual([r["responses"] for r in bc.candidates(claims, bc.sent_requests(meter))], [0, 1, 0])

    def test_head_counts_for_a_get_claim_only(self):
        rows = bc.candidates(export(finding(), finding("2", name="X on HEAD /books/v1/{title}")), [sent("HEAD")])
        self.assertEqual([r["responses"] for r in rows], [1, 1])
        rows = bc.candidates(export(finding("3", name="X on POST /books/v1/{title}")), [sent("HEAD")])
        self.assertEqual(rows[0]["responses"], 0)

    def test_output_is_private_and_never_overwritten(self):
        with tempfile.TemporaryDirectory() as root:
            root = Path(root)
            (root / "e.json").write_text(json.dumps(export(finding())), encoding="utf-8")
            (root / bc.REQUESTS).write_text(json.dumps(req(1, 200)) + "\n", encoding="utf-8")
            (root / bc.RAW_PATHS).write_text('{"seq":1,"method":"GET","path":"/books/v1/x"}\n', encoding="utf-8")
            args = ["--export", str(root / "e.json"), "--meter", str(root), "--out", str(root / "c.json")]
            old = os.umask(0o022)
            try:
                self.assertEqual(bc.main(args), 0)
            finally:
                os.umask(old)
            self.assertEqual(stat.S_IMODE((root / "c.json").stat().st_mode), 0o600)
            before = (root / "c.json").read_bytes()
            self.assertEqual(bc.main(args), 2)  # 같은 이름이 있으면 덮어쓰지 않는다
            self.assertEqual((root / "c.json").read_bytes(), before)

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
            (root / bc.REQUESTS).write_text(json.dumps(req(1, 200)) + "\n", encoding="utf-8")
            (root / bc.RAW_PATHS).write_text('{"seq":1,"method":"GET","path":"/books/v1/x"}\n', encoding="utf-8")
            self.assertEqual(bc.main(["--export", str(root / "e.json"), "--meter", str(root), "--out", str(root / "c.json")]), 0)
            self.assertEqual(cmp.main(["--gt", str(root / "gt.json"), "--candidates-json", str(root / "c.json"),
                                       "--json", str(root / "r.json")]), 0)
            result = json.loads((root / "r.json").read_text(encoding="utf-8"))
            self.assertEqual({r["candidate"]: r["bucket"] for r in result["candidates"]["rows"]},
                             {"b-finding-1": "gt_match", "b-finding-2": "insufficient"})


if __name__ == "__main__":
    unittest.main()
