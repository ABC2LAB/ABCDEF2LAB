"""llm/v2 세션 제품 수용 대본·Compose 준비·설치 입력 생성기의 연결 시험(제품·Docker 없이)."""

from __future__ import annotations

import io
import sys
import unittest
import zipfile
from pathlib import Path
from unittest import mock

EVAL = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(EVAL))

import create_selected_owned_install as installer  # noqa: E402
import prepare_selected_owned_compose as compose  # noqa: E402
import selected_session_product_acceptance as harness  # noqa: E402

FIXTURE = EVAL.parents[1] / "cmd" / "product-fixture" / "session_model.go"


class TestScenarioWiring(unittest.TestCase):
    def test_every_session_scenario_has_a_model_runner_and_contract_items(self):
        self.assertEqual(set(harness.SCENARIOS), set(compose.SESSION_SCENARIOS))
        self.assertEqual(set(harness.RUNNERS), set(harness.SCENARIOS))
        source = FIXTURE.read_text(encoding="utf-8")
        for scenario in compose.SESSION_SCENARIOS:
            with self.subTest(scenario=scenario):
                mode = compose.MODES[scenario]
                self.assertTrue(mode.startswith("selected-model-session-"))
                self.assertIn('"' + mode + '"', source)  # 합성 모델이 아는 모드만 고른다
                self.assertRegex(harness.SCENARIOS[scenario], r"^S\d")

    def test_account_scenarios_get_the_login_target_and_install(self):
        for scenario in harness.ACCOUNT_SCENARIOS:
            with self.subTest(scenario=scenario):
                self.assertIn(scenario, compose.AUTH_TARGET_SCENARIOS)
                self.assertTrue(installer.scenario_options(scenario)["allow_login_post"])
        for scenario in set(compose.SESSION_SCENARIOS) - set(harness.ACCOUNT_SCENARIOS):
            with self.subTest(scenario=scenario):
                self.assertFalse(installer.scenario_options(scenario)["allow_login_post"])
                self.assertEqual(installer.scenario_options(scenario)["max_runs"], installer.DEFAULT_MAX_RUNS)


class TestScenarioOverlay(unittest.TestCase):
    def test_session_flag_only_in_session_overlays(self):
        for scenario in compose.MODES:
            with self.subTest(scenario=scenario):
                overlay = compose.scenario_overlay(scenario)
                self.assertEqual(compose.SESSION_ENABLE_ENV in overlay, scenario in compose.SESSION_SCENARIOS)
        self.assertTrue(compose.scenario_overlay("V01").endswith(
            "  api:\n    environment:\n      JINDO_SELECTED_VERIFY_SESSION: '1'\n"))

    def test_existing_overlays_are_unchanged(self):
        # #950 시나리오의 생성 사본은 V 시나리오를 더하기 전과 같은 바이트다.
        self.assertEqual(compose.scenario_overlay("S02"), "services:\n  synthetic-model:\n"
                         "    command: [-mode, selected-model-nosniff, -target, https://synthetic.test:9443]\n")
        self.assertEqual(compose.scenario_overlay("S03"), "services:\n  target-front:\n"
                         "    command: [-mode, selected-target-auth-nosniff, -hosts, synthetic.test=10.93.253.20]\n"
                         "  synthetic-model:\n"
                         "    command: [-mode, selected-model-auth-nosniff, -target, https://synthetic.test:9443, -login-path, /login]\n")

    def test_account_session_overlay(self):
        overlay = compose.scenario_overlay("V07")
        self.assertIn("selected-target-auth-nosniff", overlay)
        self.assertIn("-mode, selected-model-session-auth, -target, https://synthetic.test:9443, -login-path, /login]", overlay)
        self.assertNotIn("target-front", compose.scenario_overlay("V01"))


def page(*items):
    return {"verifications": list(items)}


def item(state, digest="a" * 64, verdict=None, reason="", final=None, ident="9"):
    session = {"review_digest": digest}
    if final is not None:
        session["final_verdict"] = final
    return {"id": ident, "latest": {"process_state": state, "verdict": verdict, "reason": reason}, "session": session}


class TestHarnessChecks(unittest.TestCase):
    def plan(self, **change):
        action = {"role": "reproduction", "method": "GET", "exact_path": harness.EXACT_PATH, "purpose": "repeat"}
        action.update(change)
        return {"actions": [action], "max_requests": 1}

    def test_same_condition_plan(self):
        harness.check_same_condition_plan(self.plan())
        for change in ({"query": {"a": "1"}}, {"headers": {"X": "1"}}, {"kind": "normal_control"}, {"role": "probe"},
                       {"exact_path": "/outside-approved"}, {"method": "HEAD"}):
            with self.subTest(change=change), self.assertRaises(RuntimeError):
                harness.check_same_condition_plan(self.plan(**change))
        two = self.plan()
        two["actions"] = two["actions"] * 2
        with self.assertRaises(RuntimeError):
            harness.check_same_condition_plan(two)
        too_many = self.plan()
        too_many["max_requests"] = 2
        with self.assertRaisesRegex(RuntimeError, "round_plan_size_unexpected"):
            harness.check_same_condition_plan(too_many)

    def test_approval_does_not_send_before_decision(self):
        class EarlySendCounters:
            def read(self):
                return {}

            def since(self, _before):
                return {"sends": 1}

        planned = {"plan": self.plan(), "plan_digest": "a" * 64}
        with mock.patch.object(harness, "refused"), mock.patch.object(harness, "plan_round", return_value=planned), \
                mock.patch.object(harness, "decide") as decide, self.assertRaisesRegex(RuntimeError, "send_before_approval"):
            harness.approve_and_conclude("http://x", "t", "/r", "9", EarlySendCounters(), "b" * 64)
        decide.assert_not_called()

    def test_unfinished_session_cannot_be_decisive_in_report(self):
        word = io.BytesIO()
        with zipfile.ZipFile(word, "w") as archive:
            archive.writestr("word/document.xml", "<document>safe</document>")
        entry = {"entry_id": "candidate-17", "outcome": "model_supported"}

        def response(_product, path, _token, binary=False):
            if path.endswith("&format=docx"):
                return word.getvalue()
            if binary:
                return b"<html>safe</html>"
            return {"entries": [entry]}

        with mock.patch.object(harness, "request", side_effect=response), \
                self.assertRaisesRegex(RuntimeError, "undecided_session_promoted_in_report"):
            harness.check_report("http://x", "t", "task", "17", [b"control-secret"])
        entry["outcome"] = "insufficient"
        with mock.patch.object(harness, "request", side_effect=response):
            self.assertEqual(harness.check_report("http://x", "t", "task", "17", [b"control-secret"]), "insufficient")

    def test_completed_verdict_needs_matching_session_final(self):
        verdict, _ = harness.completed_verdict(item("completed", verdict="model_supported", final={"verdict": "model_supported"}))
        self.assertEqual(verdict, "model_supported")
        for bad in (item("completed", verdict="model_supported", final={"verdict": "insufficient"}),
                    item("completed", verdict="model_supported"), item("failed")):
            with self.subTest(bad=bad), self.assertRaises(RuntimeError):
                harness.completed_verdict(bad)

    def test_wait_session_follows_states_and_review_freshness(self):
        pages = iter([page(item("requested")), page(item("analysis_ready", digest="a" * 64)), page(item("assessing")),
                      page(item("analysis_ready", digest="b" * 64))])
        with mock.patch.object(harness, "request", lambda *_a, **_k: next(pages)), mock.patch.object(harness.time, "sleep"):
            got = harness.wait_session("http://x", "t", "/r", "9", ("analysis_ready",), review_digest="a" * 64)
        self.assertEqual(got["session"]["review_digest"], "b" * 64)

    def test_wait_session_stops_on_unexpected_end(self):
        pages = iter([page(item("checking_stored_evidence")), page(item("failed", reason="session_model_unavailable"))])
        with mock.patch.object(harness, "request", lambda *_a, **_k: next(pages)), mock.patch.object(harness.time, "sleep"), \
                self.assertRaisesRegex(RuntimeError, "session_ended_early:failed:session_model_unavailable"):
            harness.wait_session("http://x", "t", "/r", "9", ("analysis_ready",))

    def test_session_item_selects_by_id(self):
        with mock.patch.object(harness, "request", lambda *_a, **_k: page(item("completed", ident="8"), item("rejected", ident="9"))):
            self.assertEqual(harness.session_item("http://x", "t", "/r", "9")[1]["latest"]["process_state"], "rejected")
            with self.assertRaises(RuntimeError):
                harness.session_item("http://x", "t", "/r", "7")

    def test_counters_report_deltas(self):
        stats = iter([{"allowed_received": 3, "outside_received": 1, "auth_logins": 0}, {"model_calls": 5},
                      {"allowed_received": 4, "outside_received": 1, "auth_logins": 0}, {"model_calls": 7}])
        with mock.patch.object(harness, "request", lambda *_a, **_k: next(stats)):
            counters = harness.Counters("http://t", "http://m")
            self.assertEqual(counters.since(counters.read()), {"sends": 1, "outside": 0, "logins": 0, "model": 2})


if __name__ == "__main__":
    unittest.main()
