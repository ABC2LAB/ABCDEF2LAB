"""엔진 로그인·findings 수집과 DTO 형식 동일성 가드. 실제 엔진·대상 없이 합성 loopback 서버로 본다."""

from __future__ import annotations

import hashlib
import json
import os
import re
import sys
import tempfile
import threading
import traceback
import unittest
from unittest import mock
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import parse_qs, urlsplit

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))

from baseline_extract import MAX_VOCABULARY_BYTES, UPSTREAM_COMMIT
from baseline_pages import BaselinePageMerge
from runner_config import REPO_ROOT
import runner  # noqa: E402
import runner_engine  # noqa: E402
from e2_prompt_collect import E2PromptNotReady, E2PromptUnverified  # noqa: E402
from runner_engine import (
    _TARGET_DOMAIN, _TARGET_IP, _TARGET_URL, ADMIN_USERNAME, BASELINE_ADMIN_USERNAME, AdminSecret, EngineAPIError, TaskRequest, collect_findings,
    EngineLLMProfile, apply_engine_settings, engine_settings, findings_record, load_vocabulary, login, start_task,
    task_request, LOGIN_PATH, MAX_TASK_STATUS_BYTES, TASK_STATUS_PATH, TaskStatusReader,
)
from test_runner_config import runner_config
from test_baseline_extract import finding, vocabulary

PASSWORD = "SYNTHETIC-ADMIN-PASSWORD-CANARY"
TOKEN = "synthetic.token.canary-0000"
SETTINGS = {"page_size": 50, "timeout_seconds": 5, "max_page_bytes": 1 << 20, "max_total_bytes": 1 << 20,
            "max_pages": 10}

# 추출기가 고정한 원본 형식(upstream fdfb7a17)의 정의. 바뀌면 추출 경로를 다시 확인해야 한다.
DTO_SHAPES = {
    ("server/dto.go", "type FindingDTO struct"): "debf2905aa8761e1075e5f6126d6e4ebc7ba08ae09a076e21ca0280a24d4bf8e",
    ("server/dto.go", "type FindingAssetDTO struct"): "d4d656acca8c9d5445ea5dcc8c30b67b9cdc6d427d85fa3cb902490086f00834",
    ("db/finding_traffic.go", "type FindingTrafficBinding struct"):
        "ab164860bdc9b47eb4e6b0dbd4e9dad750bd902c0a201134bd65c836ccfb20a1",
    ("server/server.go", "func (s *Server) findings("): "92224a6934f83ea5e171453b9b5370b3c381535d8e0a645c938ac1288b8faffc",
    ("server/auth.go", "func (s *Server) authLogin("): "0aa9a58c985f5cbd24b313c081ea863f6fd9b9b77520a51d45ab60957868711b",
}

# 작업 생성 계약: 요청 구조체·핸들러·기동·대상 추출·응답 DTO·인증 미들웨어. upstream fdfb7a17·baseline e53a79f를
# 기준으로 아래 예외를 직접 확인했다. 다르면 baseline·개선 후가 같은 요청으로 같은 일을 시작한다는 전제를 다시 본다.
TASK_SHAPES = {
    ("server/server.go", "type createTaskReq struct"): "f07493c7ed7ca34b80af73f43b69b70207d61221e5fd2002f3cd514277b00f77",
    # baseline과 다른 곳은 설명이 빈 요청의 기본 이름(언어 전환)뿐이다. 러너는 빈 설명을 거부하므로 회차에서 타지 않는다.
    # createTask·launchTask·seed는 2026-11-22(F8) 서버 로그 문구만 중국어 → 영어로 바뀌었다(동작·DTO 같음, 로그 줄 외 diff 없음).
    ("server/server.go", "func (s *Server) createTask("):
        "78ceb906d572da22fa69771df82aaa7e07211cff28755e6dccb8abdb3278e821",
    ("server/goals.go", "func (s *Server) launchTask("): "9f1aa6d3c4963c5a45876485bde2122e3219fa40b9c91b42bc14fdd8d2d564e9",
    ("server/server.go", "func (s *Server) seed("): "02bc54e9fb9e534c2f081d8c8159d9b2d84dac54ca1bc2ae8e8b0d3c651e944a",
    ("server/server.go", "func parseTarget("): "4fa3c05b1d4ac4d24a387df3dda6fb87e566f45e9f16f0a2b79fa5e3b47bb3ea",
    ("server/dto.go", "type TaskDTO struct"): "119a0e91764c1e1e9c3a7701e0d0ddb8d63be7d700faf389d160eefadca56163",
    # 보고서 GET의 별도 인증 분기만 추가됐다. 러너의 POST/GET /api/tasks는 이 분기에 들어가지 않는다.
    # 실제 helper·미들웨어의 무토큰·유효·오서명 Bearer는 TestReportGraphRunnerTaskAuthUnchanged에서 확인한다.
    # 추가 분기 제거 시 기존 지문(1a66aca5…)과 같다는 근거는 아래 별도 시험으로 고정한다.
    ("server/auth.go", "func (s *Server) requireAuth("): "c7cc19a4aea1aca3d84d86c8ebc85660b6b1ae43c744a09f258be4d050dfbd1f",
    # 러너가 압축 기준 창을 넣는 경로(apply_engine_settings). baseline e53a79f와 같은 값을 직접 확인했다.
    ("server/server_mgmt.go", "func (s *Server) pgSaveProfile("):
        "bd1e80549787564149575354402cbc5ef17b23308d525a8be00e8633c7526d2e",
    ("server/server_mgmt.go", "func (s *Server) pgActivateProfile("):
        "636fcf4ea39ee15733a7d4cc224ff1553baefdad0f22f931a5e46850f089d85d",
    # 명시적 OpenRouter 또는 첫 진단 공유 예산 모드에서 연결·빈 응답·스트림 재시도를 끈다.
    # 정책·예산이 없는 기존 local-only·평가 경로의 Retry와 다른 Config·task DTO 계약은 유지한다.
    # 두 실제 로더 분기는 server/first_diagnosis_model_budget_loader_linux_test.go에서 대조한다.
    ("server/server.go", "func (s *Server) loadLLMConfig("):
        "fa0f1acd0524e20dc01d795fc71226eaace7ad887715ad49a2fab90414f01689",
    ("server/server.go", "func (s *Server) getLLM("):
        "3578d8622da0f87547261aea06ef17d3f46aa7215906fb122f8f8d3b53776436",
    ("db/config.go", "type LLMProfile struct"):
        "d94ed53b2203f42b0825da23763b92863794507bef5d3d97a0c47f1d8742a8b8",
}
# 엔진 끝 신호 읽기 계약(runner_engine.task_end_signal): 목록 API와 그 항목을 만드는 taskDTO. upstream fdfb7a17·baseline
# e53a79f·개선 후가 같다(2026-11-17 직접 확인한 값). 다르면 끝 신호 칸의 출처를 다시 본다.
STATUS_SHAPES = {
    ("server/server.go", "func (s *Server) listTasks("): "efd586bbb14a622d5026d23be663a3f5f81fc2c3ce8ff9677997b3c5d9994e17",
    ("server/dto.go", "func taskDTO("): "60562ab04a6b0b35af473ae8045cbfcce1579c434c95575b5aca66cc9280264e",
}
TARGET = "http://eval-meter:8080"


def go_block(text: str, start: str) -> str:
    out, inside = [], False
    for line in text.splitlines():
        if line.startswith(start):
            inside = True
        if inside:
            out.append(line)
            if line == "}":
                break
    if not inside or out[-1] != "}":
        raise AssertionError(f"block not found: {start}")
    return "\n".join(out) + "\n"


def assert_no_visible_chain(case: unittest.TestCase, exc: BaseException) -> None:
    """원래 예외(소켓·JSON 오류와 그 입력)가 트레이스백에 따라 나오지 않아야 한다."""
    case.assertIsNone(exc.__cause__)
    case.assertTrue(exc.__context__ is None or exc.__suppress_context__)
    shown = "".join(traceback.format_exception(exc))
    case.assertNotIn("During handling", shown)
    case.assertNotIn(PASSWORD, shown)


class TestDTOFormatGuard(unittest.TestCase):
    def test_finding_shapes_and_handlers_match_the_extractor_format(self):
        # 같은 추출 경로를 baseline·개선 후에 쓰는 근거. 다르면 추출기와 형식 기준을 다시 확인한다.
        for (path, start), expected in DTO_SHAPES.items():
            text = (REPO_ROOT / path).read_text(encoding="utf-8")
            with self.subTest(block=start):
                block = go_block(text, start)
                if (path, start) == ("server/auth.go", "func (s *Server) authLogin("):
                    # 계정 이름과 갱신 쿠키 발급만 제외하고 baseline 로그인·토큰 계약을 고정한다.
                    block = block.replace('req.Username != "ABC2LAB"', 'req.Username != "ARTEX"')
                    refresh_cookie = (
                        "\tif err == nil {\n"
                        "\t\terr = s.setRefreshCookie(w, r, hash)\n"
                        "\t}\n"
                    )
                    self.assertEqual(block.count(refresh_cookie), 1)
                    block = block.replace(refresh_cookie, "", 1)
                self.assertEqual(hashlib.sha256(block.encode()).hexdigest(), expected)

    def test_task_creation_contract_matches(self):
        for (path, start), expected in TASK_SHAPES.items():
            text = (REPO_ROOT / path).read_text(encoding="utf-8")
            with self.subTest(block=start):
                self.assertEqual(hashlib.sha256(go_block(text, start).encode()).hexdigest(), expected)

    def test_report_auth_addition_preserves_original_task_auth(self):
        # 실제 러너의 두 경로를 Go 미들웨어 회귀와 결속한다. 로그인은 기존 /api/auth/* 면제다.
        self.assertEqual(runner_engine.TASKS_PATH, "/api/tasks")
        self.assertEqual(TASK_STATUS_PATH, "/api/tasks")
        block = go_block((REPO_ROOT / "server/auth.go").read_text(encoding="utf-8"),
                         "func (s *Server) requireAuth(")
        report_branch = (
            "\t\tif _, ok := reportGraphRequestTask(r); ok {\n"
            "\t\t\tif s.authenticateReportRead(w, r) {\n"
            "\t\t\t\th.ServeHTTP(w, r)\n"
            "\t\t\t}\n"
            "\t\t\treturn\n"
            "\t\t}\n"
        )
        self.assertEqual(block.count(report_branch), 1)
        self.assertEqual(hashlib.sha256(block.replace(report_branch, "").encode()).hexdigest(),
                         "1a66aca5c409d1b827327f5b6524438522821a1ba759508ad9c704750e790ef0")

    def test_end_signal_counts_come_from_the_list_api(self):
        # 단건 API(getTask)는 taskDTO만 돌려주는데 taskDTO는 세 집계 칸을 채우지 않는다(늘 0). 목록 API(listTasks)만
        # 집계로 채운다. 그래서 러너는 목록을 읽는다(#634 리뷰). 두 블록은 원본·baseline·개선 후가 같다.
        for (path, start), expected in STATUS_SHAPES.items():
            text = (REPO_ROOT / path).read_text(encoding="utf-8")
            with self.subTest(block=start):
                self.assertEqual(hashlib.sha256(go_block(text, start).encode()).hexdigest(), expected)
        server = (REPO_ROOT / "server/server.go").read_text(encoding="utf-8")
        listing = go_block(server, "func (s *Server) listTasks(")
        single = go_block(server, "func (s *Server) getTask(")
        dto = go_block((REPO_ROOT / "server/dto.go").read_text(encoding="utf-8"), "func taskDTO(")
        for field in ("GoalsTotal", "GoalsMet", "InFlight"):
            with self.subTest(field=field):
                self.assertRegex(listing, rf"\n\t\tdto\.{field} = metric\.")
                self.assertNotIn(field, single)
                self.assertNotIn(field, dto)
        self.assertIn('mux.HandleFunc("GET /api/tasks", s.listTasks)', server)
        self.assertEqual(TASK_STATUS_PATH, "/api/tasks")

    def test_target_patterns_are_the_engine_patterns(self):
        # 러너가 보는 대상 = 엔진 parseTarget이 보는 대상이어야 한다.
        text = (REPO_ROOT / "server/server.go").read_text(encoding="utf-8")
        for name, pattern in (("reURL", _TARGET_URL), ("reIPPort", _TARGET_IP), ("reDomain", _TARGET_DOMAIN)):
            with self.subTest(name=name):
                self.assertRegex(text, rf"\n\t{name} +=")
                literal = re.search(rf"\n\t{name} += regexp\.MustCompile\(`([^`]*)`\)", text).group(1)
                self.assertEqual(pattern.pattern, literal)

    def test_guard_detects_a_changed_field(self):
        text = (REPO_ROOT / "server/dto.go").read_text(encoding="utf-8")
        block = go_block(text, "type FindingDTO struct")
        changed = block.replace("\n}\n", '\n\tExtra string `json:"extra"`\n}\n')
        self.assertNotEqual(hashlib.sha256(changed.encode()).hexdigest(),
                            DTO_SHAPES[("server/dto.go", "type FindingDTO struct")])


# server/server.go settingsPayload·getLLM 응답 모양(합성 값). 키는 설정 여부 bool만 나오고 프록시는 URL 문자열이다.
ENGINE_SETTINGS = {"output_language": "ko", "traffic_capture": True, "web_search_enabled": False,
                   "web_search_backend": "",
            "brave_key_set": False, "tavily_key_set": False, "web_search_proxy": "", "global_proxy": "",
            "python_interpreter": "", "workers": 3, "task_concurrency_enabled": False, "task_concurrency_limit": 5,
            "llm_pool_enabled": False, "noa_compaction": False, "notify_digest_interval_min": 60}
ENGINE_LLM = {"configured": True, "provider": "openai", "model": "example-org/example-model",
                "base_url": "http://eval-llm-gw:8090/api/v1", "proxy": "", "key_set": True, "rate_per_second": 0,
                "rate_per_minute": 0, "context_window_k": 0, "thinking_type": "", "reasoning_effort": ""}


def task_item(task_id, status="running", completed_at="", goals_total=0, goals_met=0, in_flight=0, failover="ok", **extra):
    """listTasks 항목 하나(server/dto.go TaskDTO + 목록 집계). 러너가 옮기지 않는 칸도 같이 둔다."""
    return dict({"id": task_id, "exploration_id": 3, "name": "회차", "description": "설명", "goal": "목표", "status": status,
                 "completed_at": completed_at, "goals_total": goals_total, "goals_met": goals_met, "in_flight": in_flight,
                 "llm_failover_state": failover, "tokens": {"input": 9}}, **extra)


def task_listing(*items, active="17") -> bytes:
    return json.dumps({"tasks": list(items), "active": active}).encode()


class FakeEngine:
    """로그인 1개와 findings 페이지 조회만 하는 합성 엔진 API."""

    def __init__(self, items=None, login_status=200, login_body=None, task_status=201, task_body=None,
                 settings=None, apply=None):
        self.items = [finding()] if items is None else items
        # 실행 설정 GET 응답: 경로 → (status, 본문 bytes). 없으면 정상 응답.
        self.settings = settings or {}
        # 실행 설정 쓰기 응답: 경로 → (status, 본문 bytes). 없으면 정상 응답.
        self.apply = apply or {}
        self.login_status, self.login_body = login_status, login_body
        self.task_status, self.task_body = task_status, task_body
        # GET /api/tasks(작업 목록) 응답: (status, 본문 bytes)를 차례로. 하나 남으면 계속 그것. 실제 listTasks처럼 작업마다
        # 집계 칸(goals_total·goals_met·in_flight)이 채워져 있고, 다른 작업 항목도 섞여 있다.
        self.task_views = [(200, task_listing(task_item("17", goals_total=1, goals_met=0, in_flight=2),
                                              task_item("16", status="done", goals_total=4, goals_met=4)))]
        self.requests = []
        engine = self

        class Handler(BaseHTTPRequestHandler):
            def log_message(self, *args):
                pass

            def do_POST(self):
                body = self.rfile.read(int(self.headers.get("Content-Length", "0")))
                engine.requests.append(("POST", self.path, dict(self.headers), body))
                if self.path in ("/api/llm/profiles", "/api/llm/profiles/active"):
                    self.apply_reply()
                    return
                if self.path == "/api/tasks" and engine.task_status is None:
                    self.close_connection = True  # 응답 없이 끊는다(생성 여부가 모호한 실패)
                    return
                if self.path == "/api/tasks":
                    authorized = self.headers.get("Authorization") == f"Bearer {TOKEN}"
                    status = engine.task_status if authorized else 401
                    payload = engine.task_body if engine.task_body is not None else json.dumps(
                        {"id": "17", "description": "echo", "status": "running"}).encode()
                else:
                    status = engine.login_status
                    payload = engine.login_body if engine.login_body is not None else json.dumps({"token": TOKEN}).encode()
                self.send_response(status)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(payload)))
                self.end_headers()
                self.wfile.write(payload)

            def do_PUT(self):
                engine.requests.append(("PUT", self.path, dict(self.headers),
                                        self.rfile.read(int(self.headers.get("Content-Length", "0")))))
                self.apply_reply()

            def apply_reply(self):
                body = b'{"id": 7}' if self.path == "/api/llm/profiles" else b'{"ok": true}'
                status, payload = engine.apply.get(self.path, (200, body))
                if self.headers.get("Authorization") != f"Bearer {TOKEN}":
                    status = 401
                self.send_response(status)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(payload)))
                self.end_headers()
                self.wfile.write(payload)

            def do_GET(self):
                engine.requests.append(("GET", self.path, dict(self.headers), b""))
                if self.path == "/api/tasks":
                    view = engine.task_views[0] if len(engine.task_views) == 1 else engine.task_views.pop(0)
                    status, payload = view
                    if self.headers.get("Authorization") != f"Bearer {TOKEN}":
                        status = 401
                    self.send_response(status)
                    self.send_header("Content-Type", "application/json")
                    self.send_header("Content-Length", str(len(payload)))
                    self.end_headers()
                    self.wfile.write(payload)
                    return
                if self.path in ("/api/settings", "/api/llm"):
                    authorized = self.headers.get("Authorization") == f"Bearer {TOKEN}"
                    status, payload = engine.settings.get(self.path, (200, json.dumps(
                        ENGINE_SETTINGS if self.path == "/api/settings" else ENGINE_LLM).encode()))
                    self.send_response(status if authorized else 401)
                    self.send_header("Content-Type", "application/json")
                    self.send_header("Content-Length", str(len(payload)))
                    self.end_headers()
                    self.wfile.write(payload)
                    return
                query = parse_qs(urlsplit(self.path).query)
                page, size = int(query["page"][0]), int(query["limit"][0])
                payload = json.dumps({"items": engine.items, "total": len(engine.items), "page": page,
                                      "page_size": size}).encode()
                self.send_response(200 if self.headers.get("Authorization") == f"Bearer {TOKEN}" else 401)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(payload)))
                self.end_headers()
                self.wfile.write(payload)

        self.server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.port = self.server.server_address[1]
        threading.Thread(target=self.server.serve_forever, kwargs={"poll_interval": 0.05}, daemon=True).start()

    def close(self):
        self.server.shutdown()
        self.server.server_close()


class TestLogin(unittest.TestCase):
    def engine(self, **kwargs):
        engine = FakeEngine(**kwargs)
        self.addCleanup(engine.close)
        return engine

    def projection(self, status, body=b"{}", error=None):
        seen = {}

        def get(port, path, headers, timeout, limit):
            seen.update(port=port, path=path, headers=headers, timeout=timeout, limit=limit)
            if error is not None:
                raise error
            return status, body
        with mock.patch.object(runner_engine, "login", return_value="tok"), mock.patch.object(runner_engine, "_get", get):
            return runner_engine.e2_prompt_projection(8080, AdminSecret("x"), "17", "e2run:1", 5), seen

    def test_projection_asks_the_runners_task_and_run_with_a_bearer_token(self):
        data, seen = self.projection(200, b'{"a":1}')
        self.assertEqual(data, b'{"a":1}')
        self.assertEqual((seen["path"], seen["headers"], seen["limit"]), ("/api/tasks/17/e2-prompt-projection?run_ref=e2run%3A1", {"Authorization": "Bearer tok"}, 8 << 20))

    def test_projection_unavailable_can_be_asked_again(self):
        with self.assertRaises(E2PromptNotReady) as caught:
            self.projection(503)
        self.assertEqual(caught.exception.code, "engine_unavailable")

    def test_projection_network_or_login_failure_can_be_asked_again(self):
        with self.assertRaises(E2PromptNotReady) as caught:
            self.projection(200, error=OSError("synthetic"))
        self.assertEqual(caught.exception.code, "engine_unreachable")
        with mock.patch.object(runner_engine, "login", side_effect=EngineAPIError("engine_login_http_401")), self.assertRaises(E2PromptNotReady):
            runner_engine.e2_prompt_projection(8080, AdminSecret("x"), "17", "e2run-1", 5)

    def test_projection_binding_and_auth_refusals_are_final(self):
        for status in (401, 400, 404, 409):
            with self.subTest(status), self.assertRaises(E2PromptUnverified) as caught:
                self.projection(status)
            self.assertEqual(caught.exception.code, f"http_{status}")

    def test_login_posts_fixed_username_and_returns_token(self):
        engine = self.engine()
        self.assertEqual(login(engine.port, AdminSecret(PASSWORD), 5), TOKEN)
        method, path, headers, body = engine.requests[0]
        self.assertEqual((method, path), ("POST", "/api/auth/login"))
        self.assertEqual(json.loads(body), {"username": ADMIN_USERNAME, "password": PASSWORD})
        self.assertNotIn("Authorization", headers)

    def test_username_is_the_one_the_engine_checks(self):
        # 핸들러 본문은 DTO 가드가 고정한다. 상수가 그 핸들러가 비교하는 이름과 같은지 따로 본다.
        handler = go_block((REPO_ROOT / "server/auth.go").read_text(encoding="utf-8"), "func (s *Server) authLogin(")
        self.assertIn(f'req.Username != "{ADMIN_USERNAME}"', handler)
        self.assertEqual(ADMIN_USERNAME, "ABC2LAB")

    def test_baseline_uses_its_original_username_without_fallback(self):
        engine = self.engine()
        secret = AdminSecret(PASSWORD, username=BASELINE_ADMIN_USERNAME)
        self.assertEqual(login(engine.port, secret, 5), TOKEN)
        self.assertEqual(len(engine.requests), 1)
        self.assertEqual(json.loads(engine.requests[0][3]), {"username": "ARTEX", "password": PASSWORD})

    def test_unapproved_username_is_rejected_before_login(self):
        with self.assertRaises(EngineAPIError) as caught:
            AdminSecret(PASSWORD, username="other")
        self.assertEqual(str(caught.exception), "engine_username_invalid")

    def test_failures_use_fixed_codes_without_secrets(self):
        cases = [
            ({"login_status": 401, "login_body": b'{"error":"bad"}'}, "engine_login_http_401"),
            ({"login_body": b"not json"}, "engine_login_response_invalid"),
            ({"login_body": b'{"tok":"x"}'}, "engine_login_response_invalid"),
            ({"login_body": json.dumps({"token": "bad token"}).encode()}, "engine_login_response_invalid"),
            ({"login_body": json.dumps({"token": 7}).encode()}, "engine_login_response_invalid"),
            # 상한까지만 읽으면 유효한 토큰 응답이 되는 크기 초과 본문: 잘라 읽은 앞부분을 믿지 않는다.
            ({"login_body": json.dumps({"token": TOKEN}).encode() + b" " * (64 * 1024)},
             "engine_login_response_invalid"),
        ]
        for kwargs, code in cases:
            with self.subTest(code=code, kwargs=str(kwargs)[:40]):
                engine = self.engine(**kwargs)
                with self.assertRaises(EngineAPIError) as caught:
                    login(engine.port, AdminSecret(PASSWORD), 5)
                self.assertEqual(str(caught.exception), code)
                self.assertNotIn(PASSWORD, repr(caught.exception))
                assert_no_visible_chain(self, caught.exception)

    def test_unreachable_engine(self):
        engine = FakeEngine()
        port = engine.port
        engine.close()
        with self.assertRaises(EngineAPIError) as caught:
            login(port, AdminSecret(PASSWORD), 1)
        self.assertEqual(str(caught.exception), "engine_login_unreachable")
        assert_no_visible_chain(self, caught.exception)

    def test_secret_is_never_shown(self):
        secret = AdminSecret(PASSWORD)
        self.assertNotIn(PASSWORD, repr(secret))
        self.assertNotIn(PASSWORD, str(secret))
        self.assertNotIn(PASSWORD, f"{secret}")
        for value in ("", "a\nb", "x" * 1025, None, b"pw"):
            with self.assertRaises(EngineAPIError):
                AdminSecret(value)


class TestCollectFindings(unittest.TestCase):
    def test_records_projection_with_format_and_build_sources_apart(self):
        engine = FakeEngine()
        self.addCleanup(engine.close)
        record = collect_findings(engine.port, AdminSecret(PASSWORD), SETTINGS, vocabulary(), "v" * 64,
                                  side="ours", build_source="2" * 40)
        self.assertEqual((record["dto_format_source"], record["build_source"], record["side"]),
                         (UPSTREAM_COMMIT, "2" * 40, "ours"))
        self.assertNotIn("declared_source_sha", record)
        self.assertEqual((record["declared_total"], record["page_count"], record["vocabulary_sha256"]), (1, 1, "v" * 64))
        self.assertEqual(record["findings"][0]["vuln_class"], "sqli")
        dumped = json.dumps(record)
        for secret in ("SYNTHETIC-PRIVATE", PASSWORD, TOKEN):
            self.assertNotIn(secret, dumped)
        # 로그인 먼저, 그다음 토큰을 단 조회만.
        kinds = [(method, urlsplit(path).path) for method, path, _, _ in engine.requests]
        self.assertEqual(kinds, [("POST", "/api/auth/login"), ("GET", "/api/exploration/findings")])
        self.assertEqual(engine.requests[1][2]["Authorization"], f"Bearer {TOKEN}")

    def test_baseline_uses_the_same_path(self):
        engine = FakeEngine(items=[])
        self.addCleanup(engine.close)
        record = collect_findings(engine.port, AdminSecret(PASSWORD), SETTINGS, vocabulary(), "v" * 64,
                                  side="baseline", build_source="e53a79fe4df0c95a5b09274de8db321fa038b00b")
        self.assertEqual((record["dto_format_source"], record["declared_total"], record["findings"]),
                         (UPSTREAM_COMMIT, 0, []))

    def test_record_refuses_other_format_source(self):
        merged = BaselinePageMerge(declared_source_sha="1" * 40, declared_total=0, page_size=1, page_count=1, findings=())
        with self.assertRaises(EngineAPIError):
            findings_record(merged, side="ours", build_source="2" * 40, vocabulary_sha256="v" * 64)


def task(**changes) -> dict:
    return dict(runner_config()["task"], **changes)


class TestTaskRequest(unittest.TestCase):
    def test_body_is_canonical_and_hash_is_of_the_bytes_sent(self):
        request = task_request(task(), TARGET)
        self.assertEqual(json.loads(request.body), task())
        self.assertEqual(request.body, json.dumps(task(), sort_keys=True, separators=(",", ":")).encode("ascii"))
        self.assertEqual(request.sha256, hashlib.sha256(request.body).hexdigest())
        # 키 순서가 달라도 같은 내용이면 같은 본문·해시다(baseline·개선 후 대조용).
        self.assertEqual(task_request(dict(reversed(list(task().items()))), TARGET), request)
        self.assertNotEqual(task_request(task(goal="다른 목표"), TARGET).sha256, request.sha256)

    def test_target_must_be_the_run_origin_only(self):
        accepted = [
            task(), task(description="대상 http://eval-meter:8080/ 진단", goal="권한"),
            task(description="대상 진단", goal=f"{TARGET} 의 자원"),
            task(description=f"{TARGET} 와 {TARGET}/ 둘 다 같은 대상"),
            task(description=f"{TARGET}'s 진단"),  # 엔진 정규식도 ' 앞에서 끊어 같은 대상을 본다
            # 엔진은 설명과 목표를 공백 하나로 잇는다. 설명이 origin으로 끝나도 목표 첫 글자와 붙지 않는다.
            task(description=f"대상 {TARGET}", goal="다른 사용자 자원"),
        ]
        for value in accepted:
            with self.subTest(text=value["description"][:30]):
                self.assertIsInstance(task_request(value, TARGET + "/"), TaskRequest)
        rejected = [
            task(description="대상 이름 없음"),
            task(description=f"{TARGET} 와 http://juice-shop:3000"),
            task(description="https://eval-meter:8080 진단"),
            task(description=f"{TARGET}/rest/user 진단"),
            task(description=f"{TARGET} 진단", goal="10.0.0.5:3000 도 본다"),
            task(description=f"{TARGET} 진단", goal="api.example.com 도 본다"),
            task(description=f"{TARGET} 진단", goal="index.html 확인"),
            # Go \s는 ASCII 공백만이라 엔진은 아래 URL을 origin 뒤까지 이어 읽는다(그러면 포트가 깨져 대상을 못 심는다).
            task(description=f"{TARGET}\u3000진단"), task(description=f"{TARGET}\xa0진단"),
        ]
        for value in rejected:
            with self.subTest(text=value["description"][:30] + value["goal"][:20]), \
                    self.assertRaises(EngineAPIError) as caught:
                task_request(value, TARGET)
            self.assertEqual(str(caught.exception), "task_target_mismatch")

    def test_same_origin_paths_after_the_inspection_address(self):
        # 결정안 §6 가드(2026-11-16): 첫 URL은 점검 주소와 정확히 같고, 뒤 URL은 같은 origin이면 경로를 받는다.
        from runner_goal import common_goal
        description = f"평가 대상 {TARGET} 웹앱을 진단한다."
        goal = common_goal(TARGET, ["/users/v1", "/openapi.json", "/static/main.js", "=/"], [])
        accepted = [
            task(description=description, goal=goal),  # 점이 든 경로 이름도 같은 origin URL이면 받는다
            task(description=description, goal="http://EVAL-METER:8080/users/v1 도 승인 경로다"),  # 호스트 대소문자
        ]
        for value in accepted:
            with self.subTest(goal=value["goal"][:40]):
                self.assertIsInstance(task_request(value, TARGET), TaskRequest)
        # 기본 포트를 쓰는 점검 주소: 뒤 URL에 :80을 적어도 같은 origin이다.
        self.assertIsInstance(task_request(task(description="대상 http://eval-meter 진단", goal="http://eval-meter:80/x 도 본다"),
                                           "http://eval-meter"), TaskRequest)
        rejected = {
            "first_url_has_path": task(description=f"대상 {TARGET}/users/v1", goal=f"{TARGET} 도"),
            "first_url_other_case": task(description="대상 http://EVAL-METER:8080 진단", goal="권한"),
            "userinfo": task(description=description, goal=f"{TARGET}@evil.example/x 도"),
            # 같은 호스트 앞의 userinfo도 받지 않는다(호스트가 같아도 본문에 자격 꼴 authority를 남기지 않는다).
            "userinfo_same_host": task(description=description, goal="http://attacker@eval-meter:8080/x 도"),
            "host_tail": task(description=description, goal=f"{TARGET}.evil.com/x 도"),
            "port_only": task(description=description, goal="http://eval-meter:9090/x 도"),
            "scheme": task(description=description, goal="https://eval-meter:8080/x 도"),
            "other_origin": task(description=description, goal="http://juice-shop:3000/x 도"),
            "bare_dotted_path": task(description=description, goal="openapi.json 도 본다"),
            "bad_port": task(description=description, goal="http://eval-meter:99999/x 도"),
        }
        for name, value in rejected.items():
            with self.subTest(name), self.assertRaises(EngineAPIError) as caught:
                task_request(value, TARGET)
            self.assertEqual(str(caught.exception), "task_target_mismatch")
        # 점검 주소 자체의 포트가 범위 밖이면 어떤 본문도 받지 않는다.
        with self.assertRaises(EngineAPIError):
            task_request(task(description="대상 http://eval-meter:99999 진단", goal="권한"), "http://eval-meter:99999")

    # 12/10 감독 결정: 설정 task_account_ids에 든 등록 시험 계정 아이디만 작업 글 대상 검사에서 글자 그대로 뺀다.
    ACCOUNT = "rh.crapi.a@example.com"

    def account_task(self, tail: str = "") -> dict:
        return task(description=f"대상 {TARGET} 진단. Registered test accounts: a (username {self.ACCOUNT}, password pw1){tail}.",
                    goal="권한")

    def test_registered_account_email_passes_only_when_listed(self):
        request = task_request(self.account_task(), TARGET, (self.ACCOUNT,))
        self.assertIsInstance(request, TaskRequest)
        # 본문은 그대로다(엔진에 가는 작업 글을 바꾸지 않는다).
        self.assertEqual(request.body, json.dumps(self.account_task(), sort_keys=True, separators=(",", ":"),
                                                  ensure_ascii=True).encode("ascii"))
        self.assertIn(self.ACCOUNT.encode(), request.body)
        # 목록에 없으면 예전처럼 거부한다.
        for ids in ((), ("rh.crapi.b@example.com",)):
            with self.subTest(ids=ids), self.assertRaises(EngineAPIError) as caught:
                task_request(self.account_task(), TARGET, ids)
            self.assertEqual(str(caught.exception), "task_target_mismatch")

    def test_same_domain_other_address_is_refused(self):
        # 앞이 경계가 아닌 꼴(x.<계정>)은 뒤가 경계(쉼표)여도 거부한다 — 앞뒤 경계를 따로 본다.
        for tail in ("; admin@example.com", "; x.rh.crapi.a@example.com", "; x.rh.crapi.a@example.com, ok",
                     f"; {self.ACCOUNT}.evil.org", f"; {self.ACCOUNT}.evil.org, ok", f"; mail {self.ACCOUNT}x"):
            with self.subTest(tail=tail), self.assertRaises(EngineAPIError) as caught:
                task_request(self.account_task(tail), TARGET, (self.ACCOUNT,))
            self.assertEqual(str(caught.exception), "task_target_mismatch")

    def test_domain_outside_accounts_is_refused(self):
        for tail in ("; see docs.evil.example", "; 10.0.0.5:8080", "; openapi.json"):
            with self.subTest(tail=tail), self.assertRaises(EngineAPIError) as caught:
                task_request(self.account_task(tail), TARGET, (self.ACCOUNT,))
            self.assertEqual(str(caught.exception), "task_target_mismatch")

    def test_account_id_shape(self):
        for good in (self.ACCOUNT, "rh_tester_a", "user1", "a+b@mail.example.org"):
            with self.subTest(good=good):
                self.assertTrue(runner_engine.account_id_ok(good))
        for bad in ("evil.example.com", "10.0.0.5", "a b", "http://x", "a/b", "", "x" * 255, 5, None):
            with self.subTest(bad=bad):
                self.assertFalse(runner_engine.account_id_ok(bad))

    def test_patterns_match_like_go_ascii_classes(self):
        # Go regexp의 \b·\s는 ASCII다. 한글 사이에 붙은 대상도 엔진과 같이 본다.
        self.assertEqual(_TARGET_URL.findall(f"대상{TARGET}을"), [f"{TARGET}을"])
        self.assertIsNotNone(_TARGET_DOMAIN.search("가example.com"))


class TestStartTask(unittest.TestCase):
    def engine(self, **kwargs):
        engine = FakeEngine(**kwargs)
        self.addCleanup(engine.close)
        return engine

    def test_logs_in_then_creates_with_exact_body(self):
        engine = self.engine()
        request = task_request(task(), TARGET)
        self.assertEqual(start_task(engine.port, AdminSecret(PASSWORD), request, 5), "17")
        kinds = [(method, path) for method, path, _, _ in engine.requests]
        self.assertEqual(kinds, [("POST", "/api/auth/login"), ("POST", "/api/tasks")])
        _, _, headers, body = engine.requests[1]
        self.assertEqual(body, request.body)
        self.assertEqual(headers["Authorization"], f"Bearer {TOKEN}")
        self.assertNotIn(PASSWORD.encode(), body)

    def test_failures_use_fixed_codes_and_are_not_retried(self):
        request = task_request(task(), TARGET)
        cases = [
            ({"task_status": 400, "task_body": b'{"error":"bad json"}'}, "task_create_http_400"),
            ({"task_status": 200}, "task_create_http_200"),
            ({"task_body": b"not json"}, "task_create_response_invalid"),
            ({"task_body": b'{"name":"x"}'}, "task_create_response_invalid"),
            ({"task_body": b'{"id":17}'}, "task_create_response_invalid"),
            ({"task_body": b'{"id":"0"}'}, "task_create_response_invalid"),
            ({"task_body": b'{"id":"17a"}'}, "task_create_response_invalid"),
            ({"task_body": b'[{"id":"17"}]'}, "task_create_response_invalid"),
            ({"task_body": json.dumps({"id": "17"}).encode() + b" " * (1024 * 1024)}, "task_create_response_invalid"),
            ({"login_status": 401, "login_body": b"{}"}, "engine_login_http_401"),
        ]
        for kwargs, code in cases:
            with self.subTest(code=code, kwargs=str(kwargs)[:50]):
                engine = self.engine(**kwargs)
                with self.assertRaises(EngineAPIError) as caught:
                    start_task(engine.port, AdminSecret(PASSWORD), request, 5)
                self.assertEqual(str(caught.exception), code)
                assert_no_visible_chain(self, caught.exception)
                self.assertNotIn(TOKEN, "".join(traceback.format_exception(caught.exception)))
                creates = [path for _, path, _, _ in engine.requests if path == "/api/tasks"]
                self.assertLessEqual(len(creates), 1)

    def test_dropped_create_is_not_resent(self):
        engine = self.engine(task_status=None)
        with self.assertRaises(EngineAPIError) as caught:
            start_task(engine.port, AdminSecret(PASSWORD), task_request(task(), TARGET), 5)
        self.assertEqual(str(caught.exception), "task_create_unreachable")
        assert_no_visible_chain(self, caught.exception)
        self.assertEqual([path for _, path, _, _ in engine.requests].count("/api/tasks"), 1)

    def test_unreachable_engine(self):
        engine = FakeEngine()
        port = engine.port
        engine.close()
        with self.assertRaises(EngineAPIError) as caught:
            start_task(port, AdminSecret(PASSWORD), task_request(task(), TARGET), 1)
        self.assertEqual(str(caught.exception), "engine_login_unreachable")


class TestVocabulary(unittest.TestCase):
    def write(self, text: str | bytes) -> Path:
        directory = tempfile.mkdtemp()
        self.addCleanup(lambda: [os.remove(os.path.join(directory, f)) for f in os.listdir(directory)]
                        and os.rmdir(directory))
        path = Path(directory, "vocabulary.json")
        path.write_bytes(text if isinstance(text, bytes) else text.encode())
        return path

    def test_valid_vocabulary_with_digest_of_raw_bytes(self):
        raw = json.dumps(vocabulary(), indent=3)  # 재직렬화와 다른 원본 바이트
        loaded, digest = load_vocabulary(self.write(raw))
        self.assertEqual(loaded, vocabulary())
        self.assertEqual(digest, hashlib.sha256(raw.encode()).hexdigest())

    def test_invalid_vocabularies_rejected(self):
        for text in ('{"vulnclasses": {}, "vulnclasses": {}, "asset_types": {}}', '{"vulnclasses": {}}', "not json",
                     '{"vulnclasses": {"x": "Bad Label"}, "asset_types": {}}', b"\xff",
                     json.dumps(vocabulary()) + " " * MAX_VOCABULARY_BYTES):
            with self.subTest(text=str(text)[:30]), self.assertRaises(EngineAPIError) as caught:
                load_vocabulary(self.write(text))
            self.assertEqual(str(caught.exception), "findings_vocabulary_invalid")
        with self.assertRaises(EngineAPIError):
            load_vocabulary("/nonexistent/vocabulary.json")


if __name__ == "__main__":
    unittest.main()


class TestApplyEngineSettings(unittest.TestCase):
    PROFILE = EngineLLMProfile("openai", "example-org/example-model", "http://eval-llm-gw:8090/api/v1",
                               "gateway-holds-the-key", 64, False)

    def engine(self, **kwargs):
        engine = FakeEngine(**kwargs)
        self.addCleanup(engine.close)
        return engine

    def test_saves_activates_then_sets_workers_with_one_login(self):
        engine = self.engine()
        apply_engine_settings(engine.port, AdminSecret(PASSWORD), self.PROFILE, 2, 5)
        self.assertEqual([(method, path) for method, path, _, _ in engine.requests],
                         [("POST", "/api/auth/login"), ("POST", "/api/llm/profiles"),
                          ("POST", "/api/llm/profiles/active"), ("PUT", "/api/settings")])
        _, _, _, saved = engine.requests[1]
        # 스트리밍 값을 그대로 넘겨야 한다. /api/llm 경로는 실행 중 설정을 스트리밍으로 되돌린다.
        self.assertEqual(json.loads(saved), {"name": "default", "format": "openai", "model": "example-org/example-model",
                                             "base_url": "http://eval-llm-gw:8090/api/v1", "api_key": "gateway-holds-the-key",
                                             "context_window_k": 64, "streaming": False})
        self.assertEqual(json.loads(engine.requests[2][3]), {"id": 7})
        self.assertEqual(json.loads(engine.requests[3][3]), {"workers": 2})
        for _, _, headers, body in engine.requests[1:]:
            self.assertEqual(headers["Authorization"], f"Bearer {TOKEN}")
            self.assertNotIn(PASSWORD.encode(), body)

    def test_each_failure_has_a_fixed_code_and_stops_there(self):
        cases = [
            ({"/api/llm/profiles": (500, b"{}")}, "engine_settings_apply_http_500", 2),
            ({"/api/llm/profiles": (200, b"not json")}, "engine_settings_apply_response_invalid", 2),
            ({"/api/llm/profiles": (200, b"[]")}, "engine_settings_apply_response_invalid", 2),
            ({"/api/llm/profiles": (200, b'{"id": 0}')}, "engine_settings_apply_response_invalid", 2),
            ({"/api/llm/profiles": (200, b'{"id": "7"}')}, "engine_settings_apply_response_invalid", 2),
            ({"/api/llm/profiles": (200, b'{"id": true}')}, "engine_settings_apply_response_invalid", 2),
            ({"/api/llm/profiles/active": (500, b"{}")}, "engine_settings_apply_http_500", 3),
            ({"/api/settings": (400, b"{}")}, "engine_settings_apply_http_400", 4),
        ]
        for apply, code, requests in cases:
            with self.subTest(code=code, apply=apply):
                engine = self.engine(apply=apply)
                with self.assertRaises(EngineAPIError) as caught:
                    apply_engine_settings(engine.port, AdminSecret(PASSWORD), self.PROFILE, 2, 5)
                self.assertEqual(str(caught.exception), code)
                self.assertEqual(len(engine.requests), requests)
                self.assertNotIn(PASSWORD, str(caught.exception))

    def test_unreachable_engine_has_a_fixed_code(self):
        engine = self.engine()
        port = engine.port
        engine.close()
        self.doCleanups()
        with self.assertRaises(EngineAPIError):
            apply_engine_settings(port, AdminSecret(PASSWORD), self.PROFILE, 2, 1)

    def test_placeholder_key_matches_compose(self):
        # 엔진이 키를 지우면 LLM이 꺼지므로 같은 자리값을 넣는다. 진짜 키가 아니어야 한다.
        compose = (Path(__file__).resolve().parents[3] / "deploy/engine-isolated/compose.yaml").read_text(encoding="utf-8")
        self.assertIn(f"OPENAI_API_KEY: {runner.ENGINE_LLM_PLACEHOLDER_KEY}", compose)


class TestEngineSettings(unittest.TestCase):
    def engine(self, **kwargs):
        engine = FakeEngine(**kwargs)
        self.addCleanup(engine.close)
        return engine

    def test_reads_both_settings_with_one_login_and_replaces_proxies_with_flags(self):
        engine = self.engine()
        snapshot = engine_settings(engine.port, AdminSecret(PASSWORD), 5)
        kinds = [(method, path) for method, path, _, _ in engine.requests]
        self.assertEqual(kinds, [("POST", "/api/auth/login"), ("GET", "/api/settings"), ("GET", "/api/llm")])
        for _, path, headers, _ in engine.requests[1:]:
            self.assertEqual(headers["Authorization"], f"Bearer {TOKEN}")
        expected_settings = {k: v for k, v in ENGINE_SETTINGS.items() if k not in ("web_search_proxy", "global_proxy")}
        expected_settings.update(web_search_proxy_set=False, global_proxy_set=False)
        expected_llm = {k: v for k, v in ENGINE_LLM.items() if k != "proxy"} | {"proxy_set": False}
        self.assertEqual(snapshot, {"settings": expected_settings, "llm": expected_llm})

    def test_proxy_values_never_reach_the_snapshot(self):
        secret_proxy = "http://user:synthetic-secret@proxy.example:3128"
        engine = self.engine(settings={
            "/api/settings": (200, json.dumps(dict(ENGINE_SETTINGS, global_proxy=secret_proxy)).encode()),
            "/api/llm": (200, json.dumps(dict(ENGINE_LLM, proxy=" " + secret_proxy)).encode())})
        snapshot = engine_settings(engine.port, AdminSecret(PASSWORD), 5)
        self.assertTrue(snapshot["settings"]["global_proxy_set"] and snapshot["llm"]["proxy_set"])
        self.assertNotIn("synthetic-secret", json.dumps(snapshot))

    def test_unexpected_shapes_fail_with_fixed_codes(self):
        cases = [
            ({"/api/settings": (500, b"{}")}, "engine_settings_http_500"),
            ({"/api/llm": (404, b"{}")}, "engine_settings_http_404"),
            ({"/api/settings": (200, b"not json")}, "engine_settings_response_invalid"),
            ({"/api/settings": (200, b"[]")}, "engine_settings_response_invalid"),
            ({"/api/settings": (200, b"{}")}, "engine_settings_response_invalid"),
            ({"/api/settings": (200, b'{"workers":3,"workers":4,"web_search_proxy":"","global_proxy":""}')},
             "engine_settings_response_invalid"),
            ({"/api/settings": (200, json.dumps(dict(ENGINE_SETTINGS, nested={"a": 1})).encode())},
             "engine_settings_response_invalid"),
            ({"/api/llm": (200, json.dumps({k: v for k, v in ENGINE_LLM.items() if k != "proxy"}).encode())},
             "engine_settings_response_invalid"),
            ({"/api/settings": (200, json.dumps(dict(ENGINE_SETTINGS, global_proxy=None)).encode())},
             "engine_settings_response_invalid"),
            ({"/api/settings": (200, json.dumps(ENGINE_SETTINGS).encode() + b" " * (64 * 1024))},
             "engine_settings_response_invalid"),
        ]
        for settings, code in cases:
            with self.subTest(code=code, settings=list(settings)):
                engine = self.engine(settings=settings)
                with self.assertRaises(EngineAPIError) as caught:
                    engine_settings(engine.port, AdminSecret(PASSWORD), 5)
                self.assertEqual(str(caught.exception), code)
                self.assertNotIn(PASSWORD, str(caught.exception))

    def test_the_engine_responses_still_carry_the_fields_the_runner_rewrites(self):
        # 러너는 프록시 URL을 설정 여부로 바꾸고 나머지 값은 그대로 남긴다. 핸들러가 키 원문을 내기 시작하거나 프록시
        # 키 이름이 바뀌면 스냅샷이 비밀을 담거나 대조를 놓치므로 여기서 먼저 걸린다.
        server = (REPO_ROOT / "server/server.go").read_text(encoding="utf-8")
        settings = go_block(server, "func (s *Server) settingsPayload(")
        llm = go_block(server, "func (s *Server) getLLM(")
        for key in ('"web_search_proxy":', '"global_proxy":', '"workers":'):
            self.assertIn(key, settings)
        for key in ('"proxy":', '"model":', '"key_set":'):
            self.assertIn(key, llm)
        for block in (settings, llm):
            self.assertNotRegex(block, r'"(api_key|brave_search_api_key|tavily_search_api_key|password|token)":')


class TestTaskStatusReader(unittest.TestCase):
    """엔진 끝 신호 읽기(결정안 §3.1): 끝 신호 칸만 옮기고, 토큰을 다시 쓰며, 401이면 한 번만 다시 로그인한다."""

    def engine(self, **kwargs):
        engine = FakeEngine(**kwargs)
        self.addCleanup(engine.close)
        return engine

    def logins(self, engine):
        return sum(1 for method, path, *_ in engine.requests if method == "POST" and path == LOGIN_PATH)

    def test_reads_only_end_signal_fields_and_reuses_the_token(self):
        engine = self.engine()
        reader = TaskStatusReader(engine.port, AdminSecret(PASSWORD), 5)
        first, second = reader.read("17"), reader.read("17")
        # 이 작업 항목(id "17")의 끝 신호 칸만 옮긴다. 다른 작업("16", done)의 값은 섞이지 않는다.
        self.assertEqual(first, {"status": "running", "completed_at": "", "goals_total": 1, "goals_met": 0, "in_flight": 2,
                                 "llm_failover_state": "ok"})
        self.assertEqual(first, second)
        self.assertEqual(self.logins(engine), 1)
        # 집계 칸은 목록 API만 채운다(단건 API는 늘 0). 그래서 목록을 읽는다.
        self.assertEqual([path for method, path, *_ in engine.requests if method == "GET"], ["/api/tasks"] * 2)

    def test_stale_token_logs_in_once_more_and_persistent_401_stops(self):
        engine = self.engine()
        reader = TaskStatusReader(engine.port, AdminSecret(PASSWORD), 5)
        reader._token = "stale-token"
        self.assertEqual(reader.read("17")["status"], "running")
        self.assertEqual(self.logins(engine), 1)
        engine.task_views = [(401, b"{}")]
        with self.assertRaises(EngineAPIError) as caught:
            reader.read("17")
        self.assertEqual(str(caught.exception), "engine_task_status_http_401")
        self.assertEqual(self.logins(engine), 2)  # 한 번만 다시 로그인한다(무한 반복 없음)

    def test_errors_and_malformed_views_use_fixed_codes(self):
        good = {"status": "done", "completed_at": "2026-11-16T00:00:03Z", "goals_total": 1, "goals_met": 1, "in_flight": 0,
                "llm_failover_state": ""}
        cases = {"engine_task_status_http_500": (500, b"{}"), "engine_task_status_invalid": (200, b"not json")}
        for name, change in {"missing": {"in_flight": None}, "string_count": {"goals_met": "1"}, "negative": {"in_flight": -1},
                             "bool_count": {"goals_total": True}, "status_shape": {"status": "Done Now"}, "empty_status": {"status": ""},
                             "long_stamp": {"completed_at": "2" * 41}, "stamp_chars": {"completed_at": "<script>"}}.items():
            view = dict(good, id="17", **change)
            if change.get("in_flight", 0) is None:
                view.pop("in_flight")
            cases[f"engine_task_status_invalid:{name}"] = (200, task_listing(view))
        # 목록 모양: 작업 배열이 아니거나, 같은 id가 둘이면 거부한다. 이 작업이 없으면(다른 작업만, 숫자 id) 따로 센다.
        cases["engine_task_status_invalid:not_listing"] = (200, json.dumps(dict(good, id="17")).encode())
        cases["engine_task_status_invalid:tasks_not_list"] = (200, json.dumps({"tasks": {"17": good}}).encode())
        cases["engine_task_status_invalid:top_level_list"] = (200, json.dumps([dict(good, id="17")]).encode())
        cases["engine_task_status_invalid:duplicate_id"] = (200, task_listing(dict(good, id="17"), dict(good, id="17")))
        cases["engine_task_status_missing:other_task_only"] = (200, task_listing(dict(good, id="16")))
        cases["engine_task_status_missing:numeric_id"] = (200, task_listing(dict(good, id=17)))
        cases["engine_task_status_missing:empty"] = (200, task_listing())
        cases["engine_task_status_invalid:too_large"] = (200, task_listing(dict(good, id="17", pad="a" * (MAX_TASK_STATUS_BYTES + 1))))
        # 완결된 JSON인데 상한보다 정확히 1바이트 큰 응답(잘림으로 깨지지 않는 경우)도 거부한다.
        base = task_listing(dict(good, id="17", pad=""))
        exact = task_listing(dict(good, id="17", pad="a" * (MAX_TASK_STATUS_BYTES + 1 - len(base))))
        assert len(exact) == MAX_TASK_STATUS_BYTES + 1
        cases["engine_task_status_invalid:one_byte_over"] = (200, exact)
        for code, response in cases.items():
            with self.subTest(code=code):
                engine = self.engine()
                engine.task_views = [response]
                with self.assertRaises(EngineAPIError) as caught:
                    TaskStatusReader(engine.port, AdminSecret(PASSWORD), 5).read("17")
                self.assertEqual(str(caught.exception), code.split(":")[0])
        # 상한과 같은 크기는 받는다(경계 하나 아래).
        at_limit = task_listing(dict(good, id="17", pad="a" * (MAX_TASK_STATUS_BYTES - len(base))))
        assert len(at_limit) == MAX_TASK_STATUS_BYTES
        for listing in (task_listing(dict(good, id="16", status="failed"), dict(good, id="17")), at_limit):
            engine = self.engine()
            engine.task_views = [(200, listing)]
            self.assertEqual(TaskStatusReader(engine.port, AdminSecret(PASSWORD), 5).read("17"), good)

    def test_task_id_shape_is_checked_before_any_request(self):
        engine = self.engine()
        reader = TaskStatusReader(engine.port, AdminSecret(PASSWORD), 5)
        for bad in ("0", "../17", "17/x", "", "1" * 20, 17):
            with self.subTest(task_id=bad), self.assertRaises(EngineAPIError) as caught:
                reader.read(bad)
            self.assertEqual(str(caught.exception), "engine_task_id_invalid")
        self.assertEqual(engine.requests, [])


class TestCommandRecords(unittest.TestCase):
    """원본 도구 실행 기록 읽기(분리 배치 결정안 §10). 탐색 번호로 읽고, 쪽 넘김이 고정된 목록일 때만 받는다."""

    SETTINGS = {"page_size": 2, "timeout_seconds": 5, "max_page_bytes": 1 << 16, "max_total_bytes": 1 << 18, "max_pages": 5}
    TASK = {"id": 17, "exploration_id": 5, "status": "done"}

    def row(self, n, tool="Bash", exploration=5):
        return {"id": n, "exploration_id": exploration, "worker": "w", "tool": tool, "command": '{"command":"ls"}', "output": "x",
                "is_error": False, "created_at": "2026-11-17T00:00:00Z"}

    def page(self, ids, total, **kw):
        return {"commands": [self.row(i, **kw) for i in ids], "total": total}

    def read(self, pages, task=None, settings=None):
        seen = []

        def get(port, path, headers, timeout, limit):
            seen.append(path)
            if path.startswith("/api/tasks/"):
                return 200, json.dumps(task or self.TASK).encode()
            item = pages.pop(0)
            return item if isinstance(item, tuple) else (200, json.dumps(item).encode())
        with mock.patch.object(runner_engine, "login", return_value="tok"), mock.patch.object(runner_engine, "_get", get):
            return runner_engine.command_records(8080, AdminSecret("x"), "17", settings or self.SETTINGS), seen

    def test_reads_by_exploration_id_and_rechecks_the_first_page(self):
        # #682 리뷰: ?task=는 작업 번호(17)가 아니라 그 작업의 탐색 번호(5)다.
        got, seen = self.read([self.page([3, 2], 3), self.page([1], 3), self.page([3, 2], 3)])
        self.assertEqual(got["exploration_id"], 5)
        self.assertEqual([r["tool"] for r in got["records"]], ["Bash", "Bash", "Bash"])
        self.assertEqual(seen, ["/api/tasks/17", "/api/commands?task=5&page=0&size=2", "/api/commands?task=5&page=1&size=2",
                                "/api/commands?task=5&page=0&size=2"])

    def test_rows_of_the_task_number_are_rejected(self):
        with self.assertRaises(EngineAPIError) as caught:
            self.read([self.page([1], 1, exploration=17)])
        self.assertEqual(str(caught.exception), "engine_commands_invalid")

    def test_shifting_list_is_reread_then_rejected(self):
        # #682 리뷰 반례: 둘째 쪽 전에 새 행(id 4)이 들어와 OFFSET이 밀리면 중복(id 2)이 섞이고 최신 행이 빠진다.
        shifted = [self.page([3, 2], 3), self.page([2, 1], 4)]
        stable = [self.page([4, 3], 4), self.page([2, 1], 4), self.page([4, 3], 4)]
        got, _ = self.read(shifted + stable)
        self.assertEqual(len(got["records"]), 4)  # 다시 읽어 고정된 목록을 받는다
        with self.assertRaises(EngineAPIError) as caught:
            self.read(shifted * 3)
        self.assertEqual(str(caught.exception), "engine_commands_unstable")
        # 다 읽은 뒤 첫 쪽이 바뀌었으면(새 행) 다시 읽는다
        grew = [self.page([3, 2], 3), self.page([1], 3), self.page([4, 3], 4)]
        with self.assertRaises(EngineAPIError) as caught:
            self.read(grew * 3)
        self.assertEqual(str(caught.exception), "engine_commands_unstable")

    def test_each_consistency_check_alone(self):
        # 다시 읽은 첫 쪽은 같아도(재확인 통과) 쪽 사이 total이 다르거나, id가 겹치거나, 내림차순이 아니면 받지 않는다.
        cases = {
            "totals_differ": [self.page([3, 2], 3), self.page([1], 2), self.page([3, 2], 3)],
            "duplicate_id": [self.page([3, 2], 3), self.page([2], 3), self.page([3, 2], 3)],
            "not_descending": [self.page([2, 3], 3), self.page([1], 3), self.page([2, 3], 3)],
        }
        for name, pages in cases.items():
            with self.subTest(case=name), self.assertRaises(EngineAPIError) as caught:
                self.read(pages * 3)
            self.assertEqual(str(caught.exception), "engine_commands_unstable")

    def test_recheck_counts_toward_the_byte_cap(self):
        # #682 리뷰: 첫 읽기는 상한 안이어도 첫 쪽 재확인까지 합치면 넘는 경우.
        page = self.page([1], 1)
        size = len(json.dumps(page).encode())
        with self.assertRaises(EngineAPIError) as caught:
            self.read([page, page], settings=dict(self.SETTINGS, max_total_bytes=size + 1))
        self.assertEqual(str(caught.exception), "engine_commands_too_large")
        got, _ = self.read([page, page], settings=dict(self.SETTINGS, max_total_bytes=2 * size))
        self.assertEqual(len(got["records"]), 1)

    def test_failures_are_codes(self):
        cases = {
            "engine_commands_http_500": [(500, b"")],
            "engine_commands_too_many_pages": [self.page([10 - 2 * i, 9 - 2 * i], 99) for i in range(5)],
        }
        for code, pages in cases.items():
            with self.subTest(code=code), self.assertRaises(EngineAPIError) as caught:
                self.read(pages)
            self.assertEqual(str(caught.exception), code)
        with self.assertRaises(EngineAPIError) as caught:
            self.read([self.page([1], 1)], settings=dict(self.SETTINGS, max_total_bytes=10))
        self.assertEqual(str(caught.exception), "engine_commands_too_large")
        for task in ({"id": 18, "exploration_id": 5}, {"id": 17, "exploration_id": "5"}, {"id": 17}):
            with self.subTest(task=task), self.assertRaises(EngineAPIError) as caught:
                self.read([], task=task)
            self.assertEqual(str(caught.exception), "engine_task_invalid")
        with self.assertRaises(EngineAPIError):
            runner_engine.command_records(8080, AdminSecret("x"), "7; drop", self.SETTINGS)
