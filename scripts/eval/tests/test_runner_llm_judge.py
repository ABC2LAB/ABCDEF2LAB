"""가로채기 판정 모델 꺼짐 확인(측정 전 점검 15번, 2026-11-27 사용자): 엔진·제품 읽기, 기록, B·O 회차 흐름."""

from __future__ import annotations

import json
import os
import sys
import unittest
from unittest import mock

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))

import runner_engine  # noqa: E402
from runner import (  # noqa: E402
    LLM_JUDGE_ENABLED_REASON, LLM_JUDGE_FORMAT, LLM_JUDGE_NAME, LLM_JUDGE_UNCONFIRMED_REASON, RunFailure,
    check_official_llm_judge, llm_judge_record,
)
from runner_engine import JUDGE_CONFIG_PATH, AdminSecret, EngineAPIError, engine_judge_enabled  # noqa: E402
from runner_early_end import CONFIG_END_REASON  # noqa: E402
from official_session import Outcome, Schedule  # noqa: E402
from runner_product import JUDGE_CONFIG_PATH as PRODUCT_JUDGE_PATH, ProductAPIError  # noqa: E402
import test_runner as b_harness  # noqa: E402
import test_runner_product as product_harness  # noqa: E402
import test_runner_split_execute as o_harness  # noqa: E402

# 실제 GET /api/intercept/judge 응답 모양(server interceptGetJudgeConfig = intercept.JudgeConfig). 지침은 길 수 있다.
JUDGE_BODY = {"enabled": False, "profile_id": 0, "prompt": "judge prompt " * 200, "timeout_seconds": 15, "fail_action": "allow",
              "ask_timeout_seconds": 300, "ask_timeout_action": "deny"}


class TestEngineRead(unittest.TestCase):
    def read(self, status, body=None, error=None):
        seen = {}

        def get(port, path, headers, timeout, limit):
            seen.update(port=port, path=path, headers=headers, timeout=timeout)
            if error is not None:
                raise error
            return status, body if isinstance(body, bytes) else json.dumps(body).encode()
        with mock.patch.object(runner_engine, "login", return_value="tok"), mock.patch.object(runner_engine, "_get", get):
            return engine_judge_enabled(8080, AdminSecret("x"), 5), seen

    def test_reads_only_the_enabled_flag_with_a_bearer_token(self):
        for enabled in (False, True):
            with self.subTest(enabled=enabled):
                value, seen = self.read(200, dict(JUDGE_BODY, enabled=enabled))
                self.assertIs(value, enabled)
                self.assertEqual((seen["port"], seen["path"], seen["headers"]), (8080, JUDGE_CONFIG_PATH, {"Authorization": "Bearer tok"}))
        self.assertEqual(JUDGE_CONFIG_PATH, "/api/intercept/judge")

    def test_failures_are_fixed_codes(self):
        cases = [((404, {"error": "not_found"}), "engine_judge_http_404"), ((200, b"not json"), "engine_judge_response_invalid"),
                 ((200, {"enabled": "false"}), "engine_judge_response_invalid"), ((200, {"enabled": 0}), "engine_judge_response_invalid"),
                 ((200, ["enabled"]), "engine_judge_response_invalid"), ((200, {}), "engine_judge_response_invalid")]
        for (status, body), code in cases:
            with self.subTest(status=status, body=body), self.assertRaises(EngineAPIError) as caught:
                self.read(status, body)
            self.assertEqual(str(caught.exception), code)
        with self.assertRaises(EngineAPIError) as caught:
            self.read(200, error=OSError("refused"))
        self.assertEqual(str(caught.exception), "engine_judge_unreachable")


class TestProductRead(unittest.TestCase):
    def read(self, override):
        fake = product_harness.FakeProduct()
        fake.overrides[PRODUCT_JUDGE_PATH] = override
        driver = product_harness.driver(fake)
        driver.login(AdminSecret(product_harness.PASSWORD))
        try:
            return driver.judge_enabled()
        finally:
            call = fake.calls[-1]
            self.assertEqual((call["method"], call["name"], call["headers"].get("Authorization")),
                             ("GET", "/api/intercept/judge", "Bearer product-token-1"))

    def test_reads_only_the_enabled_flag(self):
        self.assertIs(self.read((200, dict(JUDGE_BODY))), False)
        self.assertIs(self.read((200, dict(JUDGE_BODY, enabled=True))), True)

    def test_failures_are_fixed_codes(self):
        for override, code in (((403, {"error": "forbidden"}), "product_http_403:"), ((200, {"enabled": 1}), "product_judge_invalid"),
                               ((200, {}), "product_judge_invalid")):
            with self.subTest(override=override), self.assertRaises(ProductAPIError) as caught:
                self.read(override)
            self.assertTrue(str(caught.exception).startswith(code), str(caught.exception))


class TestSplitPorts(unittest.TestCase):
    def test_real_ports_ask_the_logged_in_product_driver(self):
        # 실제 O 포트는 prepare_round가 로그인한 구동기에 그대로 묻는다(값을 만들지 않는다)
        from types import SimpleNamespace
        from runner_split_ports import DockerSplitPorts
        for enabled in (False, True):
            asked = []
            driver = SimpleNamespace(judge_enabled=lambda enabled=enabled: asked.append(1) or enabled)
            with self.subTest(enabled=enabled):
                self.assertIs(DockerSplitPorts.judge_enabled(SimpleNamespace(driver=driver)), enabled)
                self.assertEqual(asked, [1])


class TestRecord(unittest.TestCase):
    def test_values_and_read_failures(self):
        self.assertEqual(llm_judge_record(lambda: False), {"format": LLM_JUDGE_FORMAT, "enabled": False, "error": None})
        self.assertEqual(llm_judge_record(lambda: True)["enabled"], True)

        def fail(error):
            def read():
                raise error
            return read
        # 오류는 고정 코드 앞부분만 남긴다(경로·사유·원문 없음)
        for error, code in ((ProductAPIError("product_http_403:/api/intercept/judge:forbidden"), "product_http_403"),
                            (EngineAPIError("engine_judge_http_404"), "engine_judge_http_404"),
                            (RuntimeError("Connection refused to 10.0.0.1 with secret"), "judge_read_failed"),
                            (RuntimeError(""), "judge_read_failed")):
            with self.subTest(error=error):
                self.assertEqual(llm_judge_record(fail(error)), {"format": LLM_JUDGE_FORMAT, "enabled": None, "error": code})
        self.assertEqual(llm_judge_record(lambda: "false"), {"format": LLM_JUDGE_FORMAT, "enabled": None, "error": "judge_value_invalid"})
        self.assertEqual(llm_judge_record(lambda: 0)["error"], "judge_value_invalid")

    def test_official_check(self):
        check_official_llm_judge(llm_judge_record(lambda: False))
        for record, reason in ((llm_judge_record(lambda: True), LLM_JUDGE_ENABLED_REASON),
                               ({"format": LLM_JUDGE_FORMAT, "enabled": None, "error": "x"}, LLM_JUDGE_UNCONFIRMED_REASON)):
            with self.subTest(record=record), self.assertRaises(RunFailure) as caught:
                check_official_llm_judge(record)
            self.assertEqual((caught.exception.code, caught.exception.also), (CONFIG_END_REASON, (reason,)))


class TestBRound(unittest.TestCase):
    def run_b(self, judge, purpose=None):
        def mutate(ports, meter, clock):
            ports.judge = judge
            meter.path_log = purpose == "browser_acceptance"  # 브라우저 수용 회차는 경로 가림 기록이 있어야 완료다
        return b_harness.run(mutate=mutate, spec=b_harness.make_spec(purpose=purpose))

    def test_official_round_needs_the_judge_off(self):
        result, ports, _, evidence = self.run_b(False)
        self.assertEqual(result["status"], b_harness.COMPLETE, result)
        self.assertEqual(evidence.files[LLM_JUDGE_NAME], {"format": LLM_JUDGE_FORMAT, "enabled": False, "error": None})
        self.assertEqual(result["llm_judge"], evidence.files[LLM_JUDGE_NAME])
        # 작업 시작 전에 읽는다
        self.assertLess(ports.calls.index("judge_enabled"), ports.calls.index("start_task"))
        for judge, reason in ((True, LLM_JUDGE_ENABLED_REASON), (EngineAPIError("engine_judge_http_404"), LLM_JUDGE_UNCONFIRMED_REASON)):
            with self.subTest(judge=judge):
                result, ports, _, evidence = self.run_b(judge)
                self.assertEqual((result["status"], result["reasons"]), (b_harness.INVALID, [CONFIG_END_REASON, reason]), result)
                self.assertNotIn("start_task", ports.calls)
                self.assertIn("down", ports.calls)
                self.assertEqual(evidence.files[LLM_JUDGE_NAME]["enabled"], None if isinstance(judge, Exception) else True)

    def test_other_purposes_only_record(self):
        for judge, enabled in ((True, True), (EngineAPIError("engine_judge_unreachable"), None)):
            with self.subTest(judge=judge):
                result, _, _, evidence = self.run_b(judge, purpose="browser_acceptance")
                self.assertEqual(result["status"], b_harness.COMPLETE, result)
                self.assertEqual(evidence.files[LLM_JUDGE_NAME]["enabled"], enabled)


class TestORound(unittest.TestCase):
    def run_o(self, judge, **spec_changes):
        def mutate(ports):
            ports.judge = judge
        return o_harness.run(mutate, **spec_changes)

    def test_official_round_needs_the_judge_off(self):
        result, ports, evidence = self.run_o(False, purpose="official")
        self.assertEqual(result["status"], "complete", result)
        self.assertEqual(evidence.files[LLM_JUDGE_NAME], {"format": LLM_JUDGE_FORMAT, "enabled": False, "error": None})
        self.assertEqual(result["llm_judge"], evidence.files[LLM_JUDGE_NAME])
        # 제품 로그인(준비) 뒤, 시작 요청 전에 읽는다
        self.assertEqual(ports.calls[ports.calls.index("prepare_round") + 1], "judge_enabled")
        self.assertLess(ports.calls.index("judge_enabled"), ports.calls.index("start_round"))
        for judge, reason in ((True, LLM_JUDGE_ENABLED_REASON),
                              (ProductAPIError("product_http_403:/api/intercept/judge"), LLM_JUDGE_UNCONFIRMED_REASON)):
            with self.subTest(judge=judge):
                result, ports, evidence = self.run_o(judge, purpose="official")
                self.assertEqual((result["status"], result["reasons"]), ("invalid", [CONFIG_END_REASON, reason]), result)
                self.assertNotIn("start_round", ports.calls)
                self.assertIn("down", ports.calls)
                self.assertEqual(evidence.files[LLM_JUDGE_NAME]["enabled"], None if isinstance(judge, Exception) else True)

    def test_other_purposes_only_record(self):
        for judge, enabled in ((True, True), (ProductAPIError("product_unreachable:/api/intercept/judge"), None)):
            with self.subTest(judge=judge):
                result, _, evidence = self.run_o(judge)
                self.assertEqual(result["status"], "complete", result)
                self.assertEqual(evidence.files[LLM_JUDGE_NAME]["enabled"], enabled)
        result, _, evidence = self.run_o(True, synthetic=True)
        self.assertEqual((result["status"], evidence.files[LLM_JUDGE_NAME]["enabled"]), ("complete", True), result)



class TestSession(unittest.TestCase):
    def test_judge_and_e3_share_ends_are_not_attempts_and_stop_the_session(self):
        # 설정 오류는 시도로 세지 않고 세션을 멈춘다(같은 칸 재실행으로 2N을 깎지 않는다)
        for side, detail in (("baseline", LLM_JUDGE_ENABLED_REASON), ("ours", LLM_JUDGE_UNCONFIRMED_REASON), ("ours", "e3_share_not_zero")):
            with self.subTest(side=side, detail=detail):
                schedule = Schedule(3)
                if side == "ours":
                    schedule.record("baseline", Outcome("complete", run_id="b1"))
                schedule.record(side, Outcome("invalid", [CONFIG_END_REASON, detail], "r1"))
                self.assertEqual((schedule.attempts[side], schedule.stop_reason), (0, f"config_end:{side}"))


if __name__ == "__main__":
    unittest.main()
