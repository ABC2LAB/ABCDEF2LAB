"""확인용 회차 B 원문 기록 내보내기. 실제 엔진·Docker 없이 API 응답을 흉내 낸다."""

from __future__ import annotations

import json
import sys
import unittest
from pathlib import Path
from urllib.parse import parse_qs, urlsplit

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

import runner_confirm_export as cx  # noqa: E402
from runner_engine import AdminSecret, EngineAPIError  # noqa: E402

PASSWORD = "admin-password-sentinel"
TOKEN = "token-sentinel-value"


def fake_engine(overrides: dict | None = None):
    """고정 baseline API의 모양. overrides는 경로(질의 제외) → (상태, 본문)."""
    calls = []
    activity = [
        {"seq": 1, "kind": "tool_use", "tool": "Bash", "tool_use_id": "u1", "ts": "t1", "summary": "curl"},
        {"seq": 2, "kind": "tool_use", "tool": "prove_goal", "tool_use_id": "u2", "ts": "t2", "summary": "prove"},
        {"seq": 3, "kind": "tool_result", "tool": "prove_goal", "tool_use_id": "u2", "ts": "t3", "summary": "met"},
        {"seq": 4, "kind": "tool_result", "tool": "Bash", "tool_use_id": "u1", "ts": "t4", "summary": "ok"},
    ]
    bodies = {
        "/api/tasks/7/goals": {"goals": [{"id": "2", "payload": "find IDOR", "state": "met", "ts": "t0"}]},
        "/api/exploration/findings": [{"id": "9", "finding_id": "4", "name": "IDOR", "vulnclass": "idor"},
                                      {"id": "10", "name": "no table row"}],
        "/api/exploration/findings/4": {"id": "4", "report": "full report", "traffic_bindings": [{"id": "1"}]},
        "/api/exploration/graph": {"nodes": [{"id": "2", "type": "goal"}], "edges": [{"src": "5", "dst": "2", "rel": "proves"}]},
        "/api/exploration/activity/2": {"detail": '{"goal_id":2}'},
        "/api/exploration/activity/3": {"detail": "goal 2 marked met"},
    }

    def get(path, headers, timeout):
        calls.append((path, headers))
        parts = urlsplit(path)
        if overrides and parts.path in overrides:
            status, body = overrides[parts.path]
        elif parts.path == "/api/exploration/activity":
            since = int(parse_qs(parts.query)["since"][0])
            items = [r for r in activity if r["seq"] > since][:3]  # 두 쪽으로 나뉜다
            status, body = 200, {"items": items, "cursor": items[-1]["seq"] if items else since}
        elif parts.path in bodies:
            status, body = 200, bodies[parts.path]
        else:
            status, body = 404, {}
        return status, body if isinstance(body, bytes) else json.dumps(body).encode()

    return get, calls


def run(overrides=None, task="7", sign_in=lambda *a: TOKEN):
    get, calls = fake_engine(overrides)
    record = cx.export(1, AdminSecret(PASSWORD), task, 5.0, get=get, sign_in=sign_in)
    return record, calls


class TestExport(unittest.TestCase):
    def test_goals_findings_graph_and_activity(self):
        record, calls = run()
        self.assertEqual(record["format"], cx.FORMAT)
        self.assertEqual(record["goals"]["items"][0]["payload"], "find IDOR")
        first, second = record["findings"]["items"]
        self.assertEqual(first["detail"]["finding"]["report"], "full report")
        self.assertNotIn("detail", second)  # 발견 표 번호가 없으면 상세를 읽지 않는다
        self.assertEqual(record["graph"]["edges"][0]["rel"], "proves")
        activity = record["activity"]
        self.assertFalse(activity["truncated"])
        self.assertEqual([r["seq"] for r in activity["items"]], [1, 2, 3, 4])
        # 목표 닫기 도구의 입력과 결과만 상세를 읽는다. Bash 본문은 읽지 않는다.
        self.assertEqual(activity["details_read"], 2)
        self.assertEqual(activity["items"][1]["detail"], '{"goal_id":2}')
        self.assertEqual(activity["items"][2]["detail"], "goal 2 marked met")
        self.assertNotIn("detail", activity["items"][0])
        self.assertTrue(all(h == {"Authorization": f"Bearer {TOKEN}"} for _, h in calls))

    def test_record_never_carries_admin_password_or_token(self):
        record, _ = run()
        text = json.dumps(record)
        self.assertNotIn(PASSWORD, text)
        self.assertNotIn(TOKEN, text)

    def test_one_failing_section_keeps_the_others(self):
        record, _ = run({"/api/exploration/graph": (500, {})})
        self.assertEqual(record["graph"], {"error": "export_http_500"})
        self.assertEqual(len(record["findings"]["items"]), 2)
        self.assertEqual(len(record["activity"]["items"]), 4)

    def test_detail_failures_are_marked_on_the_row(self):
        record, _ = run({"/api/exploration/activity/2": (404, {}), "/api/exploration/findings/4": (200, b"not json")})
        self.assertEqual(record["activity"]["items"][1]["detail_error"], "export_http_404")
        self.assertEqual(record["findings"]["items"][0]["detail"], {"error": "export_invalid"})

    def test_wrong_shapes_are_errors_not_exceptions(self):
        record, _ = run({"/api/tasks/7/goals": (200, {"nope": 1}), "/api/exploration/findings": (200, {"items": []}),
                         "/api/exploration/activity": (200, {"items": [{"seq": 1}], "cursor": 0})})
        for name in ("goals", "findings", "activity"):
            self.assertEqual(record[name], {"error": "export_invalid"}, name)

    def test_login_failure_and_bad_task_do_not_raise(self):
        def refused(*args):
            raise EngineAPIError("engine_login_http_401")

        record, calls = run(sign_in=refused)
        self.assertEqual((record["error"], calls), ("engine_login_http_401", []))
        record, calls = run(task="../7")
        self.assertEqual((record["error"], calls), ("export_task_invalid", []))


if __name__ == "__main__":
    unittest.main()
