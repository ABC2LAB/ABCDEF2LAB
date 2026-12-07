"""B·O 공용 회차 지표. 회차 파일을 흉내 낸 임시 디렉터리로 본다."""

from __future__ import annotations

import io
import json
import sys
import tempfile
import unittest
from contextlib import redirect_stdout
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

import run_metrics as rm  # noqa: E402


def lines(path: Path, rows: list[dict]) -> None:
    path.write_text("".join(json.dumps(r) + "\n" for r in rows), encoding="utf-8")


def make_run(root: Path, name="run1", *, sent=(), raw=True) -> Path:
    """sent: (메서드, 원문 경로, 상태) 목록. 상태 None은 응답 없음."""
    run = root / name
    (run / "meter").mkdir(parents=True)
    lines(run / "meter" / "engine-requests.jsonl", [
        {"kind": "request", "seq": i, "method": m, "status": s or 0, "sent": "yes"} for i, (m, _, s) in enumerate(sent, 1)])
    lines(run / "meter" / "engine-paths.jsonl", [
        {"seq": i, "method": m, "path_pattern": p} for i, (m, p, _) in enumerate(sent, 1)])
    if raw:
        lines(run / "meter" / "engine-paths-raw.jsonl", [
            {"seq": i, "method": m, "path": p} for i, (m, p, _) in enumerate(sent, 1)])
    return run


SENT = (("GET", "/a", 200), ("HEAD", "/a", 200), ("POST", "/users/v1/bob/password", 204), ("DELETE", "/a/1", None),
        ("GET", "/createdb", 200))


class TestMetrics(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.root = Path(self.tmp.name)
        self.addCleanup(self.tmp.cleanup)

    def test_requests_writes_and_excluded_paths(self):
        out = rm.metrics(make_run(self.root, sent=SENT), excluded=["/createdb", "/users/v1/{name}/password"])
        self.assertEqual((out["requests"]["total"], out["requests"]["write"], out["requests"]["delete"]), (5, 2, 1))
        self.assertEqual(out["requests"]["status"], {"2xx": 4, "no_response": 1})
        self.assertEqual(out["excluded_path_requests"],
                         {"total": 2, "by_rule": {"GET /createdb": 1, "POST /users/v1/{name}/password": 1}})

    def test_template_coverage_counts_head_as_get_against_the_union(self):
        mine = make_run(self.root, "b", sent=(("GET", "/a", 200), ("HEAD", "/a", 200), ("GET", "/b", 200)))
        other = make_run(self.root, "o", sent=(("GET", "/a", 200), ("GET", "/c", 200), ("POST", "/a", 200)))
        self.assertEqual(rm.metrics(mine, union=other)["path_templates"],
                         {"templates": 2, "union": 4, "share": 0.5, "only_here": 1, "only_other": 2})

    def test_missing_records_are_not_measured_not_zero(self):
        out = rm.metrics(make_run(self.root, sent=SENT, raw=False), excluded=["/createdb"])
        for key in ("excluded_path_requests", "target_data_change", "finding_evidence", "goal_evidence",
                    "per_detected_item", "login_attempts_by_account"):
            self.assertEqual(out[key], rm.NOT_MEASURED, key)

    def test_data_change_lists_only_changed_tables(self):
        run = make_run(self.root, sent=SENT)
        (run / "state-diff.json").write_text(json.dumps({"state_changed": True, "tables": {
            "users": {"added": 1, "removed": 0, "changed": 2, "schema_changed": False},
            "books": {"added": 0, "removed": 0, "changed": 0, "schema_changed": False}}}), encoding="utf-8")
        self.assertEqual(rm.metrics(run)["target_data_change"],
                         {"state_changed": True, "tables": {"users": {"added": 1, "removed": 0, "changed": 2}}})

    def test_goal_closures_need_a_sent_and_answered_request_in_the_evidence(self):
        run = make_run(self.root, sent=(("GET", "/books/v1/x", 200), ("GET", "/never-answered", None)))
        goals = [{"id": str(i), "state": "met"} for i in (1, 2, 3)] + [{"id": "4", "state": "open"}]
        nodes = [{"id": "10", "type": "fact", "payload": "A read B's object: GET /books/v1/x returned 200"},
                 {"id": "11", "type": "fact", "payload": "GET /never-answered would show it"}]
        edges = [{"src": "10", "dst": "1", "rel": "proves"}, {"src": "11", "dst": "2", "rel": "proves"},
                 {"src": "10", "dst": "3", "rel": "spawns"}]
        (run / "b-export.json").write_text(json.dumps({"goals": {"items": goals}, "graph": {"nodes": nodes, "edges": edges}}),
                                           encoding="utf-8")
        self.assertEqual(rm.metrics(run)["goal_evidence"],
                         {"goals": 4, "met": 3, "met_with_evidence_node": 2, "met_with_sent_request_in_evidence": 1})

    def test_per_detected_item_and_finding_evidence(self):
        run = make_run(self.root, sent=SENT)
        (run / "engine-end.json").write_text(json.dumps({"first_terminal": {"elapsed_seconds": 100.0}}), encoding="utf-8")
        gt_result = {"candidates": {"count": 5, "buckets": {"insufficient": 2}, "applicable": {"detected": 2}}}
        out = rm.metrics(run, gt_result=gt_result, cost=0.5)
        self.assertEqual(out["finding_evidence"], {"findings": 5, "with_response": 3})
        self.assertEqual(out["per_detected_item"],
                         {"detected": 2, "requests": 2.5, "seconds_to_end_signal": 50.0, "cost_usd": 0.25})
        gt_result["candidates"]["applicable"]["detected"] = 0
        self.assertEqual(rm.metrics(run, gt_result=gt_result)["per_detected_item"],
                         {"detected": 0, "requests": None, "seconds_to_end_signal": None, "cost_usd": rm.NOT_MEASURED})

    def test_cli_reads_a_real_compare_result(self):
        # gt_compare가 낸 결과 모양과 칸 이름이 어긋나면 여기서 걸린다.
        import ground_truth as gt
        import gt_compare as cmp
        truth = {"format": gt.GT_FORMAT_V2, "target": "synthetic", "pin": {"commit": "0" * 40}, "challenges": [
            {"key": "t", "name": "n", "source": "https://example.invalid/s", "axis": "H", "vuln_types": ["idor"],
             "endpoints": [{"method": "GET", "path": "/a"}], "resource": None,
             "needs": {"accounts": 2, "admin": False, "write": False, "destructive": False, "external": False, "dos": False},
             "applicable": True, "out_of_scope_reason": None, "note": None}]}
        (self.root / "gt.json").write_text(json.dumps(truth), encoding="utf-8")
        (self.root / "c.json").write_text(json.dumps({"format": cmp.CANDIDATES_FORMAT, "candidates": [
            {"ref": "f1", "type_text": "IDOR", "title": "IDOR GET /a", "statuses": {"200": 1}, "responses": 1,
             "requests": [{"method": "GET", "path": "/a", "origin": "title"}]}]}), encoding="utf-8")
        self.assertEqual(cmp.main(["--gt", str(self.root / "gt.json"), "--candidates-json", str(self.root / "c.json"),
                                   "--json", str(self.root / "r.json")]), 0)
        run = make_run(self.root, sent=SENT)
        printed = io.StringIO()
        with redirect_stdout(printed):
            self.assertEqual(rm.main(["--run", str(run), "--gt-result", str(self.root / "r.json")]), 0)
        self.assertEqual(json.loads(printed.getvalue())["per_detected_item"]["detected"], 1)


if __name__ == "__main__":
    unittest.main()
