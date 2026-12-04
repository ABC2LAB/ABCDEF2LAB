"""연습 대상 정답(형식 v2: VAmPI·crAPI·NodeGoat)이 로더를 통과하고 사람용 표와 맞는지 본다(2026-12-04).

실패해도 정답 내용을 출력하지 않는다: 참·거짓과 건수만 보인다.
실행: python3 -I -B -m unittest discover -s evaluation-gt/tests
"""

from __future__ import annotations

import sys
import unittest
from pathlib import Path

REPO = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(REPO / "scripts" / "eval"))

import ground_truth as gt  # noqa: E402

TARGETS = ("vampi", "crapi", "nodegoat")


class TestPracticeTargets(unittest.TestCase):
    def test_files_load(self):
        for target in TARGETS:
            loaded = gt.load_target(REPO / "evaluation-gt" / target / "challenges.json")
            self.assertTrue(loaded.target, target)
            self.assertTrue(loaded.applicable(), target)
            self.assertEqual(len(loaded.pin["commit"]), 40, target)

    def test_human_table_and_machine_list_agree(self):
        for target in TARGETS:
            loaded = gt.load_target(REPO / "evaluation-gt" / target / "challenges.json")
            table = (REPO / "evaluation-gt" / target / "challenges.md").read_text(encoding="utf-8")
            missing = sum(1 for item in loaded.items if f"`{item.key}`" not in table)
            self.assertEqual(missing, 0, f"{target} 표에 없는 정답 수")


if __name__ == "__main__":
    unittest.main()
