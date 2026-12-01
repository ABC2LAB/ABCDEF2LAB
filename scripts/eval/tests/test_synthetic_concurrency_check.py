"""동시 실행 합성 회차 판정(synthetic_concurrency_check): 경로 끼어듦·끝 상태로 통과/불통과."""

from __future__ import annotations

import contextlib
import io
import json
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from synthetic_concurrency_check import FORMAT, InputError, blocks, check  # noqa: E402
from synthetic_concurrency_check import main as _main  # noqa: E402


def main(argv: list[str]) -> int:
    with contextlib.redirect_stdout(io.StringIO()):
        return _main(argv)

SEQUENTIAL = ["/books/v1"] * 10 + ["/"] + ["/users/v1"] * 10 + ["/me"]
# 계측기 경로 모양은 조각이 가려진 문자열이다(예: /{h:…}/{h:…}). 판정은 문자열이 같은지만 본다.
CONCURRENT = ["/books/v1", "/books/v1", "/me", "/books/v1", "/"] + ["/books/v1"] * 7 + ["/users/v1"] * 10 + ["/me"]


class Run:
    def __init__(self, root: Path):
        self.root = root

    def write(self, paths: list[str], status: str = "complete", state: str = "completed", explore: int = 2,
              outcome: str = "completed") -> Path:
        (self.root / "meter").mkdir(parents=True, exist_ok=True)
        (self.root / "runner-result.json").write_text(json.dumps({"status": status}), encoding="utf-8")
        (self.root / "product-end.json").write_text(json.dumps({"final": {"state": state, "outcome": "partial"}}), encoding="utf-8")
        requests, shapes = [], []
        for seq in range(1, explore + 1):
            requests.append({"seq": seq, "ingress": "explore", "kind": "request", "outcome": "completed"})
            shapes.append({"seq": seq, "path_pattern": "/books/v1", "ingress": "explore"})
        for offset, path in enumerate(paths, start=explore + 1):
            requests.append({"seq": offset, "ingress": "main", "kind": "request", "outcome": outcome})
            shapes.append({"seq": offset, "path_pattern": path, "ingress": "main"})
        (self.root / "meter" / "engine-requests.jsonl").write_text("\n".join(json.dumps(r) for r in requests) + "\n", encoding="utf-8")
        (self.root / "meter" / "engine-paths.jsonl").write_text("\n".join(json.dumps(r) for r in shapes) + "\n", encoding="utf-8")
        return self.root


class TestCheck(unittest.TestCase):
    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory()
        self.run = Run(Path(self._tmp.name))

    def tearDown(self):
        self._tmp.cleanup()

    def test_blocks_count_contiguous_runs(self):
        self.assertEqual(blocks(["a", "a", "b", "a", "c", "c"]), {"a": 2, "b": 1, "c": 1})

    def test_interleaved_loop_paths_pass(self):
        report = check(self.run.write(CONCURRENT))
        self.assertTrue(report["pass"], report)
        self.assertEqual(report["interleaved_loop_paths"], ["/books/v1"])
        self.assertEqual(report["main_requests"], len(CONCURRENT))
        self.assertEqual(report["format"], FORMAT)

    def test_one_worker_at_a_time_fails(self):
        # 반복 경로가 한 덩어리씩이면(Worker 하나씩) 끼어듦 없음. 탐색 요청(ingress explore)은 세지 않는다.
        report = check(self.run.write(SEQUENTIAL))
        self.assertFalse(report["pass"])
        self.assertEqual(report["failures"], ["no_interleaving"])
        self.assertEqual(report["loop_paths"], {"/books/v1": {"requests": 10, "blocks": 1}, "/users/v1": {"requests": 10, "blocks": 1}})

    def test_missing_path_measurements_are_input_error(self):
        # 같은 경로를 순차 요청한 회차의 경로 기록 일부가 빠져도 끼어듦 통과로 만들지 않는다.
        root = self.run.write(["/users/v1"] * 30)
        path_file = root / "meter" / "engine-paths.jsonl"
        rows = [json.loads(line) for line in path_file.read_text(encoding="utf-8").splitlines()]
        missing = {4, 7, 11, 16, 22, 29}
        path_file.write_text("".join(json.dumps(row) + "\n" for row in rows if row["seq"] not in missing), encoding="utf-8")
        with self.assertRaisesRegex(InputError, "missing:engine-paths.jsonl"):
            check(root)
        self.assertEqual(main([str(root)]), 2)

    def test_end_states_and_missing_requests_fail(self):
        self.assertEqual(check(self.run.write(CONCURRENT, status="invalid"))["failures"], ["runner_not_complete"])
        self.assertEqual(check(self.run.write(CONCURRENT, state="unknown"))["failures"], ["product_not_completed"])
        self.assertEqual(check(self.run.write([]))["failures"], ["no_diagnosis_requests", "no_interleaving"])
        # 완료되지 않은 요청(거부·봉인 뒤)은 진단 요청으로 세지 않는다
        self.assertEqual(check(self.run.write(CONCURRENT, outcome="rejected_after_seal"))["main_requests"], 0)

    def test_input_errors_exit_two(self):
        with self.assertRaisesRegex(InputError, "unreadable:runner-result.json"):
            check(Path(self._tmp.name) / "missing")
        root = self.run.write(CONCURRENT)
        (root / "meter" / "engine-paths.jsonl").write_text("{not json\n", encoding="utf-8")
        with self.assertRaisesRegex(InputError, "invalid:engine-paths.jsonl"):
            check(root)
        self.assertEqual(main([str(root)]), 2)
        self.assertEqual(main([]), 2)

    def test_exit_codes(self):
        self.assertEqual(main([str(self.run.write(CONCURRENT))]), 0)
        self.assertEqual(main([str(self.run.write(SEQUENTIAL))]), 1)


if __name__ == "__main__":
    unittest.main()
