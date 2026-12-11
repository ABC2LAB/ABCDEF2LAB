"""후보 생성 시각표(candidate_times) 시험. 합성 자료만 쓴다(DB·pg_restore 없이 COPY 글을 넣는다)."""

from __future__ import annotations

import contextlib
import datetime
import io
import json
import shutil
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import synthetic_gt  # noqa: E402,F401  합성 정답 목록을 먼저 끼운다(정답표 노출 방지)

import candidate_times as ct  # noqa: E402

TASKS = """--
-- PostgreSQL database dump
--
COPY public.tasks (id, name, exploration_id, status, created_at, updated_at) FROM stdin;
1\t첫 작업\t11\tcompleted\t2026-12-11 00:53:13.062015+00\t2026-12-11 01:10:00+00
5\t둘째\t55\tcompleted\t2026-12-11 01:14:41.255537+00\t\\N
\\.
"""

NODES = """COPY public.exploration_nodes (id, exploration_id, kind, payload, origin, created_at) FROM stdin;
15\t11\tfact\t{"diagnostic_candidate_v1": {"name": "a\\tb\\\\c", "observed_at": "2026-12-11T00:50:00Z"}}\te2_diagnostic_candidate_v1\t2026-12-11 00:56:03.30429+00
17\t11\tfact\t{}\te2_diagnostic_candidate_v1\t2026-12-11 01:53:13.062015+00
18\t11\tintent\t{}\te2_diagnostic_candidate_v1\t2026-12-11 00:57:00+00
19\t11\tfact\t{}\tplanner\t2026-12-11 00:58:00+00
20\t55\tfact\t{}\te2_diagnostic_candidate_v1\t2026-12-11 01:20:00+00
21\t11\tfact\t\\N\te2_diagnostic_candidate_v1\t2026-12-11 02:53:14.062015+00
\\.
"""


def fake_reader(tables):
    def read(dump, table):
        return tables[table]
    return read


class TestParse(unittest.TestCase):
    def test_timestamps(self):
        utc = datetime.timezone.utc
        cases = {
            "2026-12-11 00:53:13.062015+00": datetime.datetime(2026, 12, 11, 0, 53, 13, 62015, utc),
            "2026-12-11T00:55:56.521859169Z": datetime.datetime(2026, 12, 11, 0, 55, 56, 521859, utc),  # 나노초는 자름
            "2026-12-10T11:15:34Z": datetime.datetime(2026, 12, 10, 11, 15, 34, 0, utc),
            "2026-12-11T09:53:13+09:00": datetime.datetime(2026, 12, 11, 0, 53, 13, 0, utc),
            "2026-12-11 09:53:13.5+0900": datetime.datetime(2026, 12, 11, 0, 53, 13, 500000, utc),
            "2026-12-10T20:00:00-05:00": datetime.datetime(2026, 12, 11, 1, 0, 0, 0, utc),
        }
        for raw, want in cases.items():
            with self.subTest(raw=raw):
                self.assertEqual(ct.parse_ts(raw), want)
        for bad in ("2026-12-11 00:53:13", "", None, "어제", "2026-12-11T00:53:13Zx"):
            with self.subTest(bad=bad), self.assertRaises(ct.TimesError):
                ct.parse_ts(bad)

    def test_copy_rows(self):
        rows = list(ct.parse_copy(NODES, "exploration_nodes"))
        self.assertEqual(len(rows), 6)
        # COPY 이스케이프(\\t·\\\\)는 칸을 나누지 않고 글자로 돌아온다. \\N은 None.
        self.assertIn("a\tb\\c", rows[0]["payload"])
        self.assertIsNone(rows[5]["payload"])
        self.assertEqual(list(ct.parse_copy(TASKS, "tasks"))[1]["updated_at"], None)
        with self.assertRaises(ct.TimesError):
            list(ct.parse_copy(TASKS, "exploration_nodes"))  # 표 없음
        with self.assertRaises(ct.TimesError):
            list(ct.parse_copy(NODES.replace("\\.\n", ""), "exploration_nodes"))  # 끝 표시 없음(잘린 덤프)
        with self.assertRaises(ct.TimesError):
            list(ct.parse_copy(NODES.replace("\tplanner\t", "\t"), "exploration_nodes"))  # 칸 수 어긋남


class TestO(unittest.TestCase):
    def setUp(self):
        self.root = Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, self.root)

    def test_dump(self):
        out = ct.o_from_dump(1, Path("unused.dump"), fake_reader({"tasks": TASKS, "exploration_nodes": NODES}))
        self.assertEqual((out["format"], out["side"], out["task"], out["basis"], out["source"]),
                         (ct.FORMAT, "O", 1, "task_created_at", "db_dump"))
        # 그 작업 탐색 그래프(11)의 진단 후보 fact만: 18(intent)·19(다른 origin)·20(다른 작업)은 뺀다.
        # 기준은 tasks.created_at이고 후보 payload의 observed_at(근거 관찰 시각)은 보지 않는다.
        self.assertEqual([(i["ref"], i["seconds"], i["basis"]) for i in out["items"]],
                         [("candidate-15", 170.242, "task_created_at"), ("candidate-17", 3600.0, "task_created_at"),
                          ("candidate-21", 7201.0, "task_created_at")])
        self.assertEqual(out["base_at"], "2026-12-11T00:53:13.062015+00:00")
        with self.assertRaises(ct.TimesError) as ctx:
            ct.o_from_dump(9, Path("x"), fake_reader({"tasks": TASKS, "exploration_nodes": NODES}))
        self.assertEqual(str(ctx.exception), "dump_task_missing")
        no_expl = TASKS.replace("\t11\tcompleted", "\t\\N\tcompleted")
        with self.assertRaises(ct.TimesError):
            ct.o_from_dump(1, Path("x"), fake_reader({"tasks": no_expl, "exploration_nodes": NODES}))

    def write_diag(self, events, tail=""):
        path = self.root / "diaglog-preparation-x.jsonl"
        path.write_text("".join(json.dumps(e) + "\n" for e in events) + tail, encoding="utf-8")

    def ev(self, at, event, task=1, seq=0, status=None):
        return {"timestamp": f"2026-12-11T00:{at}Z", "sequence": seq, "task_id": task, "event": event, "status": status}

    def test_diag_log_pairs_saved_events_with_ids(self):
        # 그 작업의 첫 사건이 기준이다. candidate_validated succeeded가 하나 빠져도(실제 eee3769e VAmPI) saved로 짝짓는다.
        self.write_diag([
            self.ev("53:20.000000", "candidate_saved", seq=9),            # 순서가 섞여 있어도 시각으로 늘어놓는다
            self.ev("53:13.000000", "task_started", seq=1),
            self.ev("50:00.000000", "planner_round", task=5, seq=1),     # 다른 작업은 기준이 아니다
            self.ev("53:15.000000", "candidate_validated", seq=2, status="succeeded"),
            self.ev("53:15.100000", "candidate_saved", seq=3),
            self.ev("53:18.000000", "candidate_saved", task=5, seq=4),   # 다른 작업의 저장
            self.ev("53:19.000000", "candidate_validated", seq=5, status="failed"),
        ], tail='{"timestamp": "2026-12')                                 # 잘린 마지막 줄은 사건이 아니다
        out = ct.o_from_diag_log(1, self.root, ["candidate-42", "candidate-7"])
        self.assertEqual((out["basis"], out["source"]), ("task_first_diag_event", "diag_log_saved_order"))
        self.assertEqual([(i["ref"], i["seconds"]) for i in out["items"]], [("candidate-7", 2.1), ("candidate-42", 7.0)])
        with self.assertRaises(ct.TimesError) as ctx:
            ct.o_from_diag_log(1, self.root, ["candidate-7"])
        self.assertEqual(str(ctx.exception), "diag_log_saved_count_mismatch")
        with self.assertRaises(ct.TimesError):
            ct.o_from_diag_log(2, self.root, [])
        with self.assertRaises(ct.TimesError):
            ct.o_from_diag_log(1, self.root, ["candidate-7", "b-finding-1"])

    def test_task_of_and_cli_without_dump(self):
        run = self.root / "run1-synthetic"
        run.mkdir()
        (run / "api-diagnosis-run.json").write_text(json.dumps({"status": 201, "body": {"task_id": 1}}), encoding="utf-8")
        self.assertEqual(ct.task_of(run), 1)
        (run / "api-diagnosis-run.json").unlink()
        (run / "task.txt").write_text("1\n", encoding="utf-8")
        self.assertEqual(ct.task_of(run), 1)
        (run / "task.txt").unlink()
        with self.assertRaises(ct.TimesError):
            ct.task_of(run)
        (run / "diaglog-a.jsonl").write_text("".join(json.dumps(e) + "\n" for e in [
            self.ev("53:13.000000", "task_started"), self.ev("54:13.000000", "candidate_saved")]), encoding="utf-8")
        report = self.root / "r.html"
        report.write_text("<article><h3>candidate-3 · t</h3></article>", encoding="utf-8")
        out = self.root / "t.json"
        with contextlib.redirect_stdout(io.StringIO()):
            self.assertEqual(ct.main(["o", "--run-dir", str(run), "--task", "1", "--report", str(report), "--out", str(out)]), 0)
        body = json.loads(out.read_text(encoding="utf-8"))
        self.assertEqual([(i["ref"], i["seconds"]) for i in body["items"]], [("candidate-3", 60.0)])
        # 같은 이름이 있으면 덮어쓰지 않는다. 덤프·보고서가 둘 다 없으면 쓰지 않는다.
        err = io.StringIO()
        with contextlib.redirect_stderr(err):
            self.assertEqual(ct.main(["o", "--run-dir", str(run), "--task", "1", "--report", str(report), "--out", str(out)]), 2)
            with self.assertRaises(SystemExit):
                ct.main(["o", "--run-dir", str(run), "--task", "1", "--out", str(self.root / "n.json")])
        self.assertIn("out_exists", err.getvalue())


class TestB(unittest.TestCase):
    def setUp(self):
        self.root = Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, self.root)

    def make(self, items, fmt=ct.B_EXPORT_FORMAT, created="2026-12-10T11:13:15.588993+00:00"):
        (self.root / "task.json").write_text(json.dumps({"format": "t", "task_id": 7, "created_at": created}), encoding="utf-8")
        (self.root / "b-export.json").write_text(json.dumps({"format": fmt, "findings": {"items": items}}), encoding="utf-8")

    def test_b_findings(self):
        self.make([{"id": "30", "finding_id": 12, "ts": "2026-12-10T11:15:34Z"},
                   {"id": "31", "ts": "2026-12-10T12:13:16Z"}])
        out = ct.b_times(self.root)
        self.assertEqual((out["side"], out["task"], out["basis"], out["source"]), ("B", 7, "task_created_at", "b_export_ts"))
        # ref는 b_candidates.py와 같다: finding_id가 있으면 그것, 없으면 id.
        self.assertEqual([(i["ref"], i["seconds"]) for i in out["items"]], [("b-finding-12", 138.411), ("b-finding-31", 3600.411)])
        out_file = self.root / "times.json"
        with contextlib.redirect_stdout(io.StringIO()) as buf:
            self.assertEqual(ct.main(["b", "--run-dir", str(self.root), "--out", str(out_file)]), 0)
        self.assertEqual(json.loads(buf.getvalue()), {"side": "B", "source": "b_export_ts", "candidates": 2, "max_seconds": 3600.411})

    def test_b_invalid(self):
        for items, fmt, code in (([], "other", "export_format"), (None, ct.B_EXPORT_FORMAT, "export_findings_unavailable"),
                                 ([{"id": "1", "ts": "어제"}], ct.B_EXPORT_FORMAT, "timestamp_invalid"),
                                 ([{"id": "1", "ts": "2026-12-10T11:15:34Z"}, {"finding_id": 1, "ts": "2026-12-10T11:15:35Z"}],
                                  ct.B_EXPORT_FORMAT, "candidate_ref_duplicate")):
            with self.subTest(code=code):
                self.make(items, fmt)
                with self.assertRaises(ct.TimesError) as ctx:
                    ct.b_times(self.root)
                self.assertEqual(str(ctx.exception), code)


if __name__ == "__main__":
    unittest.main()
