"""소유 선택 후보 수용 설치 입력 생성기: 시나리오별 설치 조건(2026-11-30 러너 합성 #1005 S07B에서 max_runs 누락)."""

from __future__ import annotations

import json
import os
import re
import stat
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

EVAL = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(EVAL))

import create_selected_owned_install as installer  # noqa: E402
from prepare_selected_owned_compose import MODES  # noqa: E402

ACCEPTANCE = EVAL / "selected_candidate_product_acceptance.py"


def built(*argv):
    _, prefix, login_post, max_runs, llm_records = installer.parse_args(["/unused", *argv])
    return prefix, installer.build_config(prefix, login_post, max_runs, llm_records)


class TestScenarioOptions(unittest.TestCase):
    def test_single_run_only_for_s07b(self):
        _, config = built("10.93", "--scenario", "S07B")
        self.assertEqual(config["max_runs"], 1)
        self.assertEqual(config["target_policy"]["workflow"], installer.workflow_defaults())
        for scenario in sorted(set(MODES) - {"S07B"}):
            with self.subTest(scenario=scenario):
                self.assertEqual(built("10.93", "--scenario", scenario)[1]["max_runs"], installer.DEFAULT_MAX_RUNS)

    def test_login_post_scenarios(self):
        for scenario in ("S03", "S04"):
            with self.subTest(scenario=scenario):
                _, config = built("10.93", "--scenario", scenario)
                self.assertTrue(config["target_policy"]["workflow"]["allow_reversible_writes"])
                self.assertEqual(config["max_runs"], installer.DEFAULT_MAX_RUNS)
        # 옛 위치 인자도 같은 설치를 만든다(--scenario와 함께 줘도 맞으면 받는다)
        self.assertEqual(built("10.93", "allow-login-post")[1]["target_policy"]["workflow"],
                         built("10.93", "--scenario", "S03")[1]["target_policy"]["workflow"])
        self.assertIn("workflow", built("10.93", "allow-login-post", "--scenario", "S04")[1]["target_policy"])

    def test_without_scenario_keeps_the_old_defaults(self):
        prefix, config = built()
        self.assertEqual((prefix, config["max_runs"]), ("172.31", installer.DEFAULT_MAX_RUNS))
        # 제품은 탐색 흐름 없는 새 설치를 받지 않는다. 로그인 POST가 없으면 제품 기본값(쓰기 끔)이다.
        self.assertEqual(config["target_policy"]["workflow"], installer.workflow_defaults())
        self.assertFalse(config["target_policy"]["workflow"]["allow_reversible_writes"])

    def test_llm_records_flag(self):
        # 2026-11-30 사용자: 기록 켠 설치는 정식 옵션으로 만든다. 없으면 칸이 없어 설치 입력이 전과 같다.
        self.assertNotIn("llm_records", built("10.93", "--scenario", "S02")[1])
        for argv in (("10.93", "--scenario", "S02", "--llm-records"), ("10.93", "--llm-records", "--scenario", "S07B"),
                     ("10.93", "allow-login-post", "--llm-records"), ("--llm-records",)):
            with self.subTest(argv=argv):
                prefix, config = built(*argv)
                self.assertEqual(config["llm_records"], {"enabled": True})
                plain = built(*[a for a in argv if a != "--llm-records"])
                self.assertEqual(({k: v for k, v in config.items() if k not in ("llm_records", "admin_password")}, prefix),
                                 ({k: v for k, v in plain[1].items() if k != "admin_password"}, plain[0]))
        with self.assertRaises(SystemExit):  # 두 번 주면 남은 하나가 위치 인자 자리에 걸려 거부된다
            installer.parse_args(["/unused", "10.93", "--llm-records", "--llm-records"])

    def test_bad_arguments_are_refused(self):
        for argv in (["10.93", "--scenario", "S99"], ["10.93", "--scenario"], ["10.93", "--scenario", "S01", "--scenario", "S02"],
                     ["10.93", "allow-login-post", "--scenario", "S07B"], ["10.93", "single-run"], ["192.168"],
                     ["10.93", "allow-login-post", "extra"]):
            with self.subTest(argv=argv), self.assertRaises(SystemExit):
                installer.parse_args(["/unused", *argv])

    def test_acceptance_budget_scenarios_get_a_single_run_install(self):
        # 수용 대본이 설치 회차 한도 소진(budget_unavailable)을 기대하는 시나리오는 모두 max_runs=1 설치여야 한다.
        # 새 시나리오가 그 검사를 더하면 이 시험이 생성기 목록도 고치게 한다.
        source = ACCEPTANCE.read_text(encoding="utf-8")
        expecting = set()
        for match in re.finditer(r'if args\.scenario == "(S\d+[A-Z]?)":\n((?:        .*\n)+)', source):
            if "budget_unavailable" in match.group(2):
                expecting.add(match.group(1))
        self.assertEqual(expecting, {"S07B"})
        self.assertEqual(expecting, set(installer.SINGLE_RUN_SCENARIOS))


class TestFiles(unittest.TestCase):
    def test_private_files_from_the_command_line(self):
        # 수용 문서와 같은 부르기(`python3 -I`, 레포 루트)로 옆 모듈 import가 되는지 본다
        with tempfile.TemporaryDirectory() as scratch:
            root = Path(scratch) / "inst"
            done = subprocess.run([sys.executable, "-I", "-B", str(EVAL / "create_selected_owned_install.py"), str(root), "10.93",
                                   "--scenario", "S07B"], cwd=EVAL.parents[1], capture_output=True, text=True, timeout=60)
            self.assertEqual(done.returncode, 0, done.stderr)
            self.assertEqual(stat.S_IMODE(root.stat().st_mode), 0o700)
            for name in ("install.json", "postgres-password"):
                self.assertEqual(stat.S_IMODE((root / name).stat().st_mode), 0o600)
            config = json.loads((root / "install.json").read_text(encoding="utf-8"))
            self.assertEqual((config["max_runs"], config["database_host"]), (1, "10.93.252.10"))
            self.assertEqual(done.stdout, "")  # 자격값을 출력하지 않는다
            self.assertNotIn("llm_records", config)
            lit = Path(scratch) / "lit"
            done = subprocess.run([sys.executable, "-I", "-B", str(EVAL / "create_selected_owned_install.py"), str(lit), "10.93",
                                   "--scenario", "S02", "--llm-records"], cwd=EVAL.parents[1], capture_output=True, text=True, timeout=60)
            self.assertEqual(done.returncode, 0, done.stderr)
            self.assertEqual(json.loads((lit / "install.json").read_text(encoding="utf-8"))["llm_records"], {"enabled": True})
            # 이미 있는 디렉터리에는 쓰지 않는다
            again = subprocess.run([sys.executable, "-I", "-B", str(EVAL / "create_selected_owned_install.py"), str(root)],
                                   cwd=EVAL.parents[1], capture_output=True, text=True, timeout=60)
            self.assertNotEqual(again.returncode, 0)
            self.assertEqual(sorted(os.listdir(root)), ["install.json", "postgres-password"])
            self.assertEqual(json.loads((root / "install.json").read_text(encoding="utf-8"))["max_runs"], 1)  # 덮어쓰지 않았다


if __name__ == "__main__":
    unittest.main()
