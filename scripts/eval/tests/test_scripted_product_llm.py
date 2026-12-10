"""분리 배치 O 합성 모델(scripted_product_llm): 계획 검사와 역할별 도구 호출."""

from __future__ import annotations

import json
import sys
import tempfile
import threading
import unittest
import urllib.request
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from scripted_product_llm import (  # noqa: E402
    ASSETS_TOOL, COVERAGE_CHUNK, COVERAGE_REASON, COVERAGE_TOOL, DONE_TEXT, EXPLORATION_TOOL, FACT_TOOL, FACTS_TOOL, GOALS_TOOL,
    INVENTORY_LIST_LIMIT, INVENTORY_QUERY, INVENTORY_REASON, LIST_ASSETS_TOOL, NAVIGATE_TOOL, PLAN_FORMAT, PLANNER_TOOL,
    PROVE_REASON, PROVE_TOOL, WORKER_TOOL, PlanError, Script, command_endpoints, coverage_kinds, fact_ids, inserted_asset_ids,
    listed_endpoint_ids, load_plan, make_server, open_goal_ids, recorded_asset_ids,
)

ORIGIN = "http://vampi.eval.test:8080"


def plan(**changes) -> dict:
    value = {"format": PLAN_FORMAT, "model": "scripted/product:v1", "timeout_ms": 60000,
             "exploration": [{"navigate": "{origin}/"}, {"bash": "curl -s {origin}/a"}],
             "intents": ["Check {origin}/b", "Check {origin}/c"], "commands": ["curl -s {origin}/b", "curl -s {origin}/c"]}
    value.update(changes)
    return value


def tool(name: str, properties: dict | None = None, required: list[str] | None = None) -> dict:
    parameters = {"type": "object", "properties": properties or {}}
    if required:
        parameters["required"] = list(required)
    return {"type": "function", "function": {"name": name, "parameters": parameters}}


def schema_problems(schema: dict, value: object, path: str = "$") -> list[str]:
    """제품이 도구를 실행하기 전 입력 검사(agent validOpenRouterSchemaInput → actool.ValidateInput)처럼 required·type·enum을
    본다. 합성 모델이 낸 인자가 제품에서 실제로 실행되는지 시험에서 가린다(#1277 리뷰: tried 빠진 기록이 실행 안 됨)."""
    kind = schema.get("type")
    if kind == "object":
        if not isinstance(value, dict):
            return [f"{path}: not an object"]
        problems = [f"{path}.{key}: required" for key in schema.get("required", []) if key not in value]
        for key, sub in schema.get("properties", {}).items():
            if key in value:
                problems += schema_problems(sub, value[key], f"{path}.{key}")
        return problems
    if kind == "array":
        if not isinstance(value, list):
            return [f"{path}: not an array"]
        return [p for index, item in enumerate(value) for p in schema_problems(schema.get("items", {}), item, f"{path}[{index}]")]
    if kind == "integer":
        return [] if type(value) is int else [f"{path}: not an integer"]
    if kind == "string":
        if not isinstance(value, str):
            return [f"{path}: not a string"]
        return [] if "enum" not in schema or value in schema["enum"] else [f"{path}: not in enum"]
    return []


def body(*tools: dict, results: int = 0, last_tool: bool | None = None) -> dict:
    messages = [{"role": "system", "content": "x"}, {"role": "user", "content": "go"}]
    for _ in range(results):
        messages += [{"role": "assistant", "content": None}, {"role": "tool", "content": "r"}]
    if last_tool is False:
        messages.append({"role": "user", "content": "next round"})
    return {"messages": messages, "tools": list(tools)}


class TestPlan(unittest.TestCase):
    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory()
        self.root = Path(self._tmp.name)

    def tearDown(self):
        self._tmp.cleanup()

    def write(self, value) -> Path:
        path = self.root / "plan.json"
        path.write_text(json.dumps(value), encoding="utf-8")
        return path

    def test_origin_is_filled_into_every_item(self):
        loaded = load_plan(self.write(plan()), ORIGIN)
        self.assertEqual(loaded["intents"], [f"Check {ORIGIN}/b", f"Check {ORIGIN}/c"])
        self.assertEqual(loaded["commands"], [f"curl -s {ORIGIN}/b", f"curl -s {ORIGIN}/c"])
        self.assertEqual(loaded["exploration"], [{"navigate": f"{ORIGIN}/"}, {"bash": f"curl -s {ORIGIN}/a"}])
        self.assertNotIn("{origin}", json.dumps(loaded))

    def test_empty_intents_and_commands_plan(self):
        # 의도·명령을 둘 다 비운 계획은 받는다(계획은 정상인데 의도 0인 회차). 그 계획의 진단 Planner는 의도를 내지 않고 끝낸다.
        loaded = load_plan(self.write(plan(intents=[], commands=[])), ORIGIN)
        self.assertEqual((loaded["intents"], loaded["commands"]), ([], []))
        script = Script(loaded)
        self.assertIsNone(script.decide(body(tool(PLANNER_TOOL, {"intents": {}}))))
        self.assertEqual(script.counts["planner"], 0)

    def test_closed_plan_shape(self):
        bad = [plan(extra=1), {k: v for k, v in plan().items() if k != "commands"}, plan(format="v0"), plan(model=""),
               plan(intents=[]), plan(commands=[]), plan(commands=[""]), plan(commands=["a\x00b"]), plan(intents=[1]),
               plan(exploration=[{"click": "x"}]), plan(exploration=[{"navigate": "a", "bash": "b"}]), plan(exploration=[{}]),
               plan(exploration={"navigate": "a"}), plan(timeout_ms=0), plan(timeout_ms=600_001), plan(timeout_ms=True),
               plan(commands=["c"] * 65), [plan()], plan(finish="goal_met"), plan(finish=True),
               plan(intents_per_call=0), plan(intents_per_call=65), plan(intents_per_call=True), plan(intents_per_call="2")]
        for value in bad:
            with self.subTest(value=str(value)[:60]), self.assertRaisesRegex(PlanError, "plan_invalid"):
                load_plan(self.write(value), ORIGIN)
        for origin in ("ftp://x", "http://X.test", "http://a.test/path", "http://a.test:8080?x", ""):
            with self.subTest(origin=origin), self.assertRaisesRegex(PlanError, "origin_invalid"):
                load_plan(self.write(plan()), origin)
        (self.root / "big.json").write_bytes(b" " * (256 * 1024 + 1))
        with self.assertRaisesRegex(PlanError, "plan_invalid"):
            load_plan(self.root / "big.json", ORIGIN)
        with self.assertRaisesRegex(PlanError, "plan_unreadable"):
            load_plan(self.root / "missing.json", ORIGIN)


class TestRoles(unittest.TestCase):
    def script(self, **changes) -> Script:
        with tempfile.TemporaryDirectory() as root:
            path = Path(root) / "p.json"
            path.write_text(json.dumps(plan(**changes)), encoding="utf-8")
            return Script(load_plan(path, ORIGIN))

    def test_exploration_follows_the_conversation_and_skips_missing_tools(self):
        script = self.script()
        tools = (tool(EXPLORATION_TOOL), tool(NAVIGATE_TOOL), tool(WORKER_TOOL, {"command": {}, "timeout_ms": {}}))
        self.assertEqual(script.decide(body(*tools)), (NAVIGATE_TOOL, {"url": f"{ORIGIN}/"}))
        self.assertEqual(script.decide(body(*tools, results=1)),
                         (WORKER_TOOL, {"command": f"curl -s {ORIGIN}/a", "timeout_ms": 60000}))
        self.assertIsNone(script.decide(body(*tools, results=2)))
        # 브라우저 도구가 없는 탐색(직접 Bash만)은 이동 단계를 건너뛴다
        only_bash = (tool(EXPLORATION_TOOL), tool(WORKER_TOOL, {"command": {}}))
        self.assertEqual(script.decide(body(*only_bash)), (WORKER_TOOL, {"command": f"curl -s {ORIGIN}/a"}))
        self.assertIsNone(script.decide(body(*only_bash, results=1)))
        # 마무리 턴(report_discovery만)은 끝낸다
        self.assertIsNone(script.decide(body(tool(EXPLORATION_TOOL))))

    def test_planner_sends_each_intent_once_in_the_schema_shape(self):
        script = self.script()
        product = tool(PLANNER_TOOL, {"intents": {}})
        self.assertEqual(script.decide(body(product)),
                         (PLANNER_TOOL, {"intents": [{"summary": f"Check {ORIGIN}/b", "priority": 5}]}))
        self.assertIsNone(script.decide(body(product, results=1)))  # 도구 결과 뒤에는 이번 라운드를 끝낸다
        original = tool(PLANNER_TOOL, {"summary": {}, "priority": {}})
        self.assertEqual(script.decide(body(original, results=1, last_tool=False)),
                         (PLANNER_TOOL, {"summary": f"Check {ORIGIN}/c", "priority": 5}))
        self.assertIsNone(script.decide(body(product)))  # 다 냈으면 같은 의도를 되풀이하지 않는다

    def test_planner_batches_intents_per_call_for_concurrent_workers(self):
        # 동시 실행 회차(2026-12-01): 목록 스키마면 한 호출에 intents_per_call만큼 묶는다. 남은 것이 적으면 남은 만큼만.
        script = self.script(intents=["Check {origin}/b", "Check {origin}/c", "Check {origin}/d"], intents_per_call=2,
                             commands=["curl -s {origin}/b"])
        product = tool(PLANNER_TOOL, {"intents": {}})
        self.assertEqual(script.decide(body(product)), (PLANNER_TOOL, {"intents": [
            {"summary": f"Check {ORIGIN}/b", "priority": 5}, {"summary": f"Check {ORIGIN}/c", "priority": 5}]}))
        self.assertEqual(script.decide(body(product, results=1, last_tool=False)),
                         (PLANNER_TOOL, {"intents": [{"summary": f"Check {ORIGIN}/d", "priority": 5}]}))
        self.assertIsNone(script.decide(body(product)))
        # 원본 도구(의도 하나)는 묶지 않고 하나씩 낸다
        single = self.script(intents=["Check {origin}/b", "Check {origin}/c"], intents_per_call=2)
        original = tool(PLANNER_TOOL, {"summary": {}, "priority": {}})
        self.assertEqual(single.decide(body(original)), (PLANNER_TOOL, {"summary": f"Check {ORIGIN}/b", "priority": 5}))
        self.assertEqual(single.intents_sent, 1)

    def test_repository_concurrent_plan_batches_all_intents(self):
        root = Path(__file__).resolve().parents[3]
        loaded = load_plan(root / "deploy/eval/synthetic/vampi-concurrent.json", ORIGIN)
        self.assertGreaterEqual(loaded["intents_per_call"], 2)
        self.assertEqual(loaded["intents_per_call"], len(loaded["intents"]))
        sent = Script(loaded).decide(body(tool(PLANNER_TOOL, {"intents": {}})))
        self.assertEqual(len(sent[1]["intents"]), len(loaded["intents"]))

    def test_worker_sends_each_command_once_with_schema_fields_only(self):
        script = self.script()
        bash = tool(WORKER_TOOL, {"command": {}, "description": {}, "timeout_ms": {}})
        self.assertEqual(script.decide(body(bash)),
                         (WORKER_TOOL, {"command": f"curl -s {ORIGIN}/b", "description": "scripted", "timeout_ms": 60000}))
        self.assertEqual(script.decide(body(tool(WORKER_TOOL, {"command": {}}), results=1)),
                         (WORKER_TOOL, {"command": f"curl -s {ORIGIN}/c"}))
        self.assertIsNone(script.decide(body(bash, results=2)))
        # Bash와 add_intent가 같이 있으면 Planner가 아니라 Worker다(원본 루프 규칙)
        self.assertIsNone(script.decide(body(bash, tool(PLANNER_TOOL))))

    def test_other_requests_end_with_the_fixed_text(self):
        script = self.script()
        self.assertIsNone(script.decide(body(tool("set_goals"))))
        self.assertIsNone(script.decide({"messages": "x", "tools": "y"}))
        self.assertEqual(script.counts["requests"], 2)
        self.assertEqual(script.counts["done"], 2)


def conversation(*tools: dict, turns=(), user: str = "go", tail_user: bool = False, same_ids: bool = False) -> dict:
    """turns: (도구 이름, 결과 글) 순서. 모델이 부른 도구와 그 결과를 호출 ID로 짝지어 넣는다. same_ids면 이 서버처럼 모든
    호출 ID가 같다."""
    messages = [{"role": "system", "content": "x"}, {"role": "user", "content": user}]
    for index, (name, result) in enumerate(turns):
        call_id = "call_scripted" if same_ids else f"call_{index}"
        messages.append({"role": "assistant", "content": None,
                         "tool_calls": [{"id": call_id, "type": "function", "function": {"name": name, "arguments": "{}"}}]})
        messages.append({"role": "tool", "tool_call_id": call_id, "content": result})
    if tail_user:
        messages.append({"role": "user", "content": "next round"})
    return {"messages": messages, "tools": list(tools)}


OK_BASH = json.dumps({"tool_output": "status=200", "trusted": {"classification": "completed", "exit_code": 0, "final": True}})
GOALS = json.dumps([{"id": 3, "kind": "goal", "state": "open"}, {"id": 4, "kind": "goal", "state": "met"},
                    {"id": 5, "kind": "goal", "state": "open"}])
FACTS = json.dumps({"facts": [{"id": 9, "summary": "s"}, {"id": 8, "summary": "t"}], "total": 2, "has_more": False})


class TestFinishWithGoals(unittest.TestCase):
    """계획 finish=prove_goals: 의도를 다 낸 뒤 목표 달성 선언 도구(C26)로 끝낸다(빈 계획 마감 규칙이 빠져도 오래 기다리지 않게)."""

    PLANNER = (tool(PLANNER_TOOL, {"intents": {}}), tool(GOALS_TOOL), tool(FACTS_TOOL, {"limit": {}, "before": {}, "q": {}}),
               tool(PROVE_TOOL, {"goal_id": {}, "evidence_id": {}, "reason": {}}))

    def script(self, **changes) -> Script:
        with tempfile.TemporaryDirectory() as root:
            path = Path(root) / "p.json"
            path.write_text(json.dumps(plan(finish="prove_goals", **changes)), encoding="utf-8")
            loaded = load_plan(path, ORIGIN)
        script = Script(loaded)
        script.intents_sent = len(loaded["intents"])  # 의도는 다 냈다
        script.command_results = {("given", index): (command, True) for index, command in enumerate(loaded["commands"])}  # 모두 완료
        return script

    def test_planner_proves_each_open_goal_once_then_stops(self):
        script = self.script()
        self.assertEqual(script.decide(conversation(*self.PLANNER, tail_user=True)), (GOALS_TOOL, {}))
        self.assertEqual(script.decide(conversation(*self.PLANNER, turns=[(GOALS_TOOL, GOALS)])), (FACTS_TOOL, {"limit": 1}))
        self.assertEqual(script.decide(conversation(*self.PLANNER, turns=[(GOALS_TOOL, GOALS), (FACTS_TOOL, FACTS)])),
                         (PROVE_TOOL, {"goal_id": 3, "evidence_id": 9, "reason": PROVE_REASON}))
        done = [(GOALS_TOOL, GOALS), (FACTS_TOOL, FACTS), (PROVE_TOOL, "goal 3 marked met")]
        self.assertEqual(script.decide(conversation(*self.PLANNER, turns=done)), (GOALS_TOOL, {}))
        # 목표 3은 이미 증명을 시도했다: 아직 열려 있어도 다시 하지 않고 남은 목표 5로 간다
        again = done + [(GOALS_TOOL, GOALS), (FACTS_TOOL, FACTS)]
        self.assertEqual(script.decide(conversation(*self.PLANNER, turns=again))[1]["goal_id"], 5)
        met = json.dumps([{"id": 3, "state": "met"}, {"id": 5, "state": "met"}])
        self.assertIsNone(script.decide(conversation(*self.PLANNER, turns=[(GOALS_TOOL, met)])))  # 열린 목표 없음
        self.assertEqual(script.counts["finish"], 5)

    def test_results_are_paired_by_position_when_call_ids_repeat(self):
        # 2026-11-19 실제 제품 합성 회차: 이 서버는 호출 ID를 늘 call_scripted로 내서, ID로 찾으면 list_goals 결과 자리에
        # list_facts 결과가 잡혀 열린 목표가 0개로 읽혔다(prove_goal을 부르지 못함).
        script = self.script()
        turns = [(GOALS_TOOL, GOALS), (FACTS_TOOL, FACTS)]
        self.assertEqual(script.decide(conversation(*self.PLANNER, turns=turns, same_ids=True)),
                         (PROVE_TOOL, {"goal_id": 3, "evidence_id": 9, "reason": PROVE_REASON}))
        # 같은 도구를 두 번 불렀으면 가장 최근 결과를 쓴다: 두 번째 list_goals에서 3은 met, 5만 열려 있다
        later = json.dumps([{"id": 3, "state": "met"}, {"id": 5, "state": "open"}])
        turns = [(GOALS_TOOL, GOALS), (FACTS_TOOL, FACTS), (PROVE_TOOL, "ok"), (GOALS_TOOL, later), (FACTS_TOOL, FACTS)]
        self.assertEqual(self.script().decide(conversation(*self.PLANNER, turns=turns, same_ids=True))[1]["goal_id"], 5)

    def test_planner_stops_without_facts_tools_or_finish(self):
        script = self.script()
        self.assertIsNone(script.decide(conversation(*self.PLANNER, turns=[(GOALS_TOOL, GOALS), (FACTS_TOOL, '{"facts": []}')])))
        self.assertIsNone(script.decide(conversation(*self.PLANNER, turns=[(PLANNER_TOOL, "ok")])))  # 의도 결과 뒤는 라운드 끝
        self.assertIsNone(script.decide(conversation(tool(PLANNER_TOOL), tool(GOALS_TOOL), tail_user=True)))  # prove_goal 없음
        plain = Script(dict(script.plan, finish=False))
        plain.intents_sent = len(plain.plan["intents"])
        plain.command_results = {("given", index): (command, True) for index, command in enumerate(plain.plan["commands"])}
        self.assertIsNone(plain.decide(conversation(*self.PLANNER, tail_user=True)))  # finish 없는 계획은 지금처럼

    def test_worker_records_one_fact_for_its_intent_after_the_commands(self):
        script = self.script()
        script.commands_sent = len(script.plan["commands"])
        worker = (tool(WORKER_TOOL, {"command": {}}), tool(FACT_TOOL, {"intent_id": {}, "summary": {}, "confidence": {}}))
        message = "go\n\n[Your intent]:\n{}\nIntent id: 12 (pass it to record_fact / report_finding when writing back)"
        ran = [(WORKER_TOOL, OK_BASH), (WORKER_TOOL, OK_BASH)]
        self.assertEqual(script.decide(conversation(*worker, user=message, turns=ran)),
                         (FACT_TOOL, {"intent_id": 12, "summary": "합성 회차 고정 관찰: 이 의도의 계획 명령이 모두 완료됨",
                                      "confidence": "observed"}))
        self.assertIsNone(script.decide(conversation(*worker, user=message, turns=ran + [(FACT_TOOL, "ok")])))  # 대화마다 한 번
        self.assertIsNone(script.decide(conversation(*worker, user="no id here", turns=ran)))
        self.assertIsNone(script.decide(conversation(tool(WORKER_TOOL, {"command": {}}), user=message, turns=ran)))  # record_fact 없음

    def test_worker_records_nothing_unless_its_bash_calls_completed(self):
        # #797 리뷰: E② 거부·실패·불명이나 명령을 하나도 안 낸 Worker가 '완료' 사실을 남기면 실패 회차가 목표 달성으로 끝난다.
        script = self.script()
        script.commands_sent = len(script.plan["commands"])
        worker = (tool(WORKER_TOOL, {"command": {}}), tool(FACT_TOOL, {"intent_id": {}, "summary": {}}))
        message = "Intent id: 12 (pass it as intent_id to record_fact)."
        bad = {
            "denied_text": "error: request denied",
            "policy": json.dumps({"tool_output": "x", "trusted": {"classification": "policy_not_executed", "exit_code": 0}}),
            "exit": json.dumps({"tool_output": "x", "trusted": {"classification": "completed", "exit_code": 7}}),
            "unknown": json.dumps({"tool_output": "x", "trusted": {"classification": "result_unknown", "exit_code": 0}}),
            "exit_text": json.dumps({"tool_output": "x", "trusted": {"classification": "completed", "exit_code": "0"}}),
            "no_trusted": json.dumps({"tool_output": "completed"}),
        }
        for name, result in bad.items():
            with self.subTest(name=name):
                self.assertIsNone(script.decide(conversation(*worker, user=message, turns=[(WORKER_TOOL, OK_BASH), (WORKER_TOOL, result)])))
        # 다른 의도가 명령을 다 가져가 이 대화에서 Bash를 하나도 안 냈다
        self.assertIsNone(script.decide(conversation(*worker, user=message)))

    def test_goals_stay_open_unless_every_plan_command_completed(self):
        # #797 리뷰: Worker A 성공·Worker B 거부인 혼합 회차는 A의 사실 하나로 목표를 증명하면 안 된다.
        script = self.script()
        script.command_results = {}
        commands = script.plan["commands"]
        worker = (tool(WORKER_TOOL, {"command": {}}), tool(FACT_TOOL, {"intent_id": {}, "summary": {}}))
        denied = json.dumps({"tool_output": "x", "trusted": {"classification": "policy_not_executed", "exit_code": 0}})

        def bash_turns(*pairs):
            body = conversation(*worker, user="Intent id: 12", turns=[(WORKER_TOOL, result) for _, result in pairs])
            for message, (command, _) in zip([m for m in body["messages"] if m.get("tool_calls")], pairs):
                message["tool_calls"][0]["function"]["arguments"] = json.dumps({"command": command})
            return body

        script.decide(bash_turns((commands[0], OK_BASH)))   # Worker A: 성공(사실을 남긴다)
        script.decide(bash_turns((commands[1], denied)))    # Worker B: 거부
        finishing = conversation(*self.PLANNER, turns=[(GOALS_TOOL, GOALS), (FACTS_TOOL, FACTS)])
        self.assertIsNone(script.decide(finishing))  # 사실이 있어도 증명하지 않는다
        self.assertIsNone(script.decide(conversation(*self.PLANNER, tail_user=True)))  # 목표 조회도 시작하지 않는다
        # 아직 다 실행되지 않았을 때도 같다
        partial = self.script()
        partial.command_results = {("given", 0): (commands[0], True)}
        self.assertIsNone(partial.decide(conversation(*self.PLANNER, tail_user=True)))
        # 둘 다 완료되면 증명한다(Worker 대화에서 본 결과로 기억한다)
        done = self.script()
        done.command_results = {}
        done.decide(bash_turns((commands[0], OK_BASH), (commands[1], OK_BASH)))
        self.assertEqual(sorted(command for command, ok in done.command_results.values() if ok), sorted(commands))
        self.assertEqual(done.decide(finishing)[0], PROVE_TOOL)
        # 같은 명령이 계획에 두 번 있어 한 번은 성공·한 번은 거부면 증명하지 않는다(실패가 하나라도 있으면 open)
        twice = self.script()
        twice.command_results = {}
        twice.decide(bash_turns((commands[0], OK_BASH), (commands[1], OK_BASH), (commands[0], denied)))
        self.assertIsNone(twice.decide(finishing))
        # 결과가 아직 없는 호출은 실패로 세지 않는다(뒤에 완료 결과가 오면 증명한다)
        pending = self.script()
        pending.command_results = {}
        body = bash_turns((commands[0], OK_BASH), (commands[1], OK_BASH))
        cut = body["messages"][:-1] + [{"role": "user", "content": "still running"}]  # 마지막 Bash 결과가 아직 없다
        pending.decide(dict(body, messages=cut))
        self.assertEqual(pending.failed_commands, set())
        pending.decide(body)
        self.assertEqual(pending.decide(finishing)[0], PROVE_TOOL)

    def test_duplicate_plan_command_needs_each_call_completed(self):
        # #797 2차 리뷰: 계획에 같은 명령이 두 번이면 호출도 둘이다. 한 호출의 완료로 두 항목을 채우면 안 된다.
        same = "echo same"
        script = self.script(commands=[same, same])
        script.command_results = {}
        worker = (tool(WORKER_TOOL, {"command": {}}), tool(FACT_TOOL, {"intent_id": {}, "summary": {}}))
        denied = json.dumps({"tool_output": "x", "trusted": {"classification": "policy_not_executed", "exit_code": 0}})

        def worker_turn(intent: int, *results):
            body = conversation(*worker, user=f"Intent id: {intent}", turns=[(WORKER_TOOL, result) for result in results])
            for message in body["messages"]:
                if message.get("tool_calls"):
                    message["tool_calls"][0]["function"]["arguments"] = json.dumps({"command": same})
            return body

        finishing = conversation(*self.PLANNER, turns=[(GOALS_TOOL, GOALS), (FACTS_TOOL, FACTS)])
        a_done = worker_turn(12, OK_BASH)
        b_waiting = worker_turn(13, OK_BASH)
        b_waiting["messages"] = b_waiting["messages"][:-1] + [{"role": "user", "content": "still running"}]  # B 결과 대기
        script.decide(a_done)
        script.decide(b_waiting)
        script.decide(a_done)  # 같은 대화를 다시 보내도 한 호출로 센다
        a_later = dict(a_done, messages=a_done["messages"] + [  # 그 대화가 이어져(사실 기록) 길어져도 같은 호출이다
            {"role": "assistant", "content": None, "tool_calls": [{"id": "call_scripted", "type": "function",
                                                                   "function": {"name": FACT_TOOL, "arguments": "{}"}}]},
            {"role": "tool", "tool_call_id": "call_scripted", "content": "{}"}])
        script.decide(a_later)
        self.assertFalse(script.plan_commands_completed())
        self.assertIsNone(script.decide(finishing))  # 동찬님 반례: A 완료·B 대기면 open
        script.decide(worker_turn(13, OK_BASH))  # B도 완료
        self.assertTrue(script.plan_commands_completed())
        self.assertEqual(script.decide(finishing)[0], PROVE_TOOL)
        # 한 대화 안에서 같은 명령을 두 번 냈고 둘째가 거부면 open
        one = self.script(commands=[same, same])
        one.command_results = {}
        one.decide(worker_turn(12, OK_BASH, denied))
        self.assertIsNone(one.decide(finishing))
        # 두 대화에서 하나는 완료·하나는 거부면 open
        mixed = self.script(commands=[same, same])
        mixed.command_results = {}
        mixed.decide(worker_turn(12, OK_BASH))
        mixed.decide(worker_turn(13, denied))
        self.assertIsNone(mixed.decide(finishing))

    def test_result_parsers(self):
        self.assertEqual(open_goal_ids(GOALS), [3, 5])
        self.assertEqual(open_goal_ids(json.dumps({"goals": [{"id": "7", "state": "open"}, {"id": 0, "state": "open"}]})), [7])
        self.assertEqual(open_goal_ids("not json"), [])
        self.assertEqual(fact_ids(FACTS), [9, 8])
        self.assertEqual(fact_ids(json.dumps([{"id": 1}])), [])


KINDS = ["kind_a", "known_versions", "kind_c"]  # 제품 enum 대신 쓰는 시험 목록(코드는 스키마 enum을 읽는다)
# 제품 record_coverage 스키마(agent/diagnostic_coverage.go newCoverageTool)와 같은 모양·필수 칸. 유형 목록만 시험용이다.
_KIND_LIST = {"type": "array", "items": {"type": "string", "enum": KINDS}}
_REASONED = {"type": "array", "items": {"type": "object", "properties": {"kinds": _KIND_LIST, "reason": {"type": "string"}},
                                        "required": ["kinds", "reason"]}}
COVERAGE_SCHEMA = {"entries": {"type": "array", "items": {"type": "object", "properties": {
    "asset_ids": {"type": "array", "items": {"type": "integer"}}, "tried": _KIND_LIST,
    "not_applicable": _REASONED, "untested": _REASONED}, "required": ["asset_ids", "tried"]}}}
COVERAGE_PARAMETERS = {"type": "object", "properties": COVERAGE_SCHEMA, "required": ["entries"]}


def call_turn(name: str, arguments: dict, result: str) -> list[dict]:
    """이 서버처럼 호출 ID가 같은 도구 호출 하나와 그 결과."""
    return [{"role": "assistant", "content": None, "tool_calls": [{"id": "call_scripted", "type": "function",
                                                                   "function": {"name": name, "arguments": json.dumps(arguments)}}]},
            {"role": "tool", "tool_call_id": "call_scripted", "content": result}]


class TestCoverageRecord(unittest.TestCase):
    """#1240 그 밖 유형 목표: Worker가 실제 보낸 끝점을 자산으로 넣고 시험 범위를 기록한 뒤에만 Planner가 증명한다."""

    WORKER = (tool(WORKER_TOOL, {"command": {}}), tool(FACT_TOOL, {"intent_id": {}, "summary": {}}),
              tool(ASSETS_TOOL, {"assets": {}}), tool(COVERAGE_TOOL, COVERAGE_SCHEMA, ["entries"]))
    PLANNER = TestFinishWithGoals.PLANNER + (tool(COVERAGE_TOOL, COVERAGE_SCHEMA, ["entries"]),)

    def script(self, **changes) -> Script:
        with tempfile.TemporaryDirectory() as root:
            path = Path(root) / "p.json"
            path.write_text(json.dumps(plan(**{"finish": "prove_goals", "coverage_tried": ["known_versions"], **changes})),
                            encoding="utf-8")
            loaded = load_plan(path, ORIGIN)
        script = Script(loaded, ORIGIN)
        script.intents_sent = len(loaded["intents"])
        script.commands_sent = len(loaded["commands"])
        return script

    def worker(self, script: Script, *extra: list[dict], tools=None, intent: int = 12, results=None) -> dict:
        messages = [{"role": "system", "content": "x"}, {"role": "user", "content": f"Intent id: {intent}"}]
        for command, result in zip(script.plan["commands"], results or [OK_BASH] * len(script.plan["commands"])):
            messages += call_turn(WORKER_TOOL, {"command": command}, result)
        for turn in extra:
            messages += turn
        return {"messages": messages, "tools": list(tools or self.WORKER)}

    def test_endpoints_come_from_the_sent_commands(self):
        o = ORIGIN
        self.assertEqual(command_endpoints(f"curl -s -o /dev/null {o}/users/v1?x=1#f", o), [("GET", f"{o}/users/v1")])
        self.assertEqual(command_endpoints(f"curl -s {o}", o), [("GET", f"{o}/")])
        self.assertEqual(command_endpoints(f"for i in 1 2; do curl -s '{o}/books/v1'; done; curl {o}/books/v1", o),
                         [("GET", f"{o}/books/v1")])
        self.assertEqual(command_endpoints(f"curl -X post {o}/a", o), [("POST", f"{o}/a")])
        self.assertEqual(command_endpoints(f"curl --request=PUT {o}/a", o), [("PUT", f"{o}/a")])
        self.assertEqual(command_endpoints(f"curl -XDELETE {o}/a", o), [("DELETE", f"{o}/a")])
        self.assertEqual(command_endpoints(f"curl -I {o}/a", o), [("HEAD", f"{o}/a")])
        self.assertEqual(command_endpoints(f"curl -d 'k=v' {o}/a", o), [("POST", f"{o}/a")])
        self.assertEqual(command_endpoints(f"curl --json '{{}}' {o}/a", o), [("POST", f"{o}/a")])
        self.assertEqual(command_endpoints(f"curl -s {o}.evil.test/a http://other.test/b", o), [])  # 다른 호스트는 끝점이 아님
        self.assertEqual(command_endpoints("echo hi", o), [])

    def test_schema_and_result_parsers(self):
        self.assertEqual(coverage_kinds(tool(COVERAGE_TOOL, COVERAGE_SCHEMA)["function"]["parameters"]), KINDS)
        # 시험의 입력 검사가 제품처럼 필수 칸을 잡는지(#1277 P2: tried 없는 기록은 제품이 실행하지 않는다)
        entry = {"asset_ids": [1], "not_applicable": [{"kinds": KINDS, "reason": "r"}]}
        self.assertEqual(schema_problems(COVERAGE_PARAMETERS, {"entries": [entry]}), ["$.entries[0].tried: required"])
        self.assertEqual(schema_problems(COVERAGE_PARAMETERS, {"entries": [dict(entry, tried=[])]}), [])
        self.assertEqual(schema_problems(COVERAGE_PARAMETERS, {}), ["$.entries: required"])
        self.assertEqual(schema_problems(COVERAGE_PARAMETERS, {"entries": [{"asset_ids": ["1"], "tried": ["x"],
                                                                            "untested": [{"kinds": KINDS}]}]}),
                         ["$.entries[0].asset_ids[0]: not an integer", "$.entries[0].tried[0]: not in enum",
                          "$.entries[0].untested[0].reason: required"])
        for bad in ({}, {"properties": {"entries": {"items": {}}}}, {"properties": {"entries": "x"}}):
            self.assertEqual(coverage_kinds(bad), [])
        ok = json.dumps({"results": [{"index": 1, "id": 8, "type": "endpoint"}, {"index": 0, "id": 7, "type": "endpoint"}],
                         "errors": None})
        self.assertEqual(inserted_asset_ids(ok, 2), [7, 8])
        self.assertIsNone(inserted_asset_ids(ok, 3))  # 번호가 빠짐
        self.assertIsNone(inserted_asset_ids(json.dumps({"results": [{"index": 0, "id": 7}], "errors": [{"index": 1}]}), 1))
        self.assertIsNone(inserted_asset_ids(json.dumps({"results": [{"index": 0, "id": 0}]}), 1))
        self.assertIsNone(inserted_asset_ids("error: x", 1))

    def test_worker_records_coverage_of_its_sent_endpoints_before_the_fact(self):
        script = self.script()
        first = script.decide(self.worker(script))
        self.assertEqual(first, (ASSETS_TOOL, {"assets": [{"type": "endpoint", "url": f"{ORIGIN}/b", "method": "GET"},
                                                          {"type": "endpoint", "url": f"{ORIGIN}/c", "method": "GET"}]}))
        self.assertEqual(len(script.coverage_pending), 1)
        inserted = call_turn(ASSETS_TOOL, first[1], json.dumps({"results": [{"index": 0, "id": 41}, {"index": 1, "id": 42}],
                                                                "errors": []}))
        second = script.decide(self.worker(script, inserted))
        self.assertEqual(second, (COVERAGE_TOOL, {"entries": [{
            "asset_ids": [41, 42], "tried": ["known_versions"],
            "not_applicable": [{"kinds": ["kind_a", "kind_c"], "reason": COVERAGE_REASON}]}]}))
        self.assertEqual(schema_problems(COVERAGE_PARAMETERS, second[1]), [])  # 제품 입력 검사를 통과하는 모양
        recorded = call_turn(COVERAGE_TOOL, second[1], "coverage recorded for 2 endpoint assets (fact 9); 0 of 2 ...")
        self.assertEqual(script.decide(self.worker(script, inserted, recorded))[0], FACT_TOOL)
        self.assertEqual((len(script.coverage_pending), len(script.coverage_done), script.coverage_failed), (0, 1, set()))
        self.assertEqual(script.coverage_assets, {41, 42})  # Planner가 덮지 않을 Worker 기록
        fact = call_turn(FACT_TOOL, {}, "ok")
        self.assertIsNone(script.decide(self.worker(script, inserted, recorded, fact)))  # 대화마다 한 번
        self.assertEqual(len(script.coverage_done), 1)
        # 기록이 거절된 대화의 자산은 기록을 마친 자산으로 세지 않는다
        refused = self.script()
        refused.decide(self.worker(refused))
        refused.decide(self.worker(refused, inserted))
        refused.decide(self.worker(refused, inserted, call_turn(COVERAGE_TOOL, second[1], "entries[0]: kind \"x\" appears more than once")))
        self.assertEqual((refused.coverage_assets, len(refused.coverage_failed)), (set(), 1))

    def test_worker_without_the_coverage_tool_only_records_the_fact(self):
        # 원본·#1240 전 제품: Worker 도구에 record_coverage가 없으면 자산을 넣지 않고 예전처럼 사실만 남긴다
        script = self.script()
        tools = [t for t in self.WORKER if t["function"]["name"] != COVERAGE_TOOL]
        self.assertEqual(script.decide(self.worker(script, tools=tools))[0], FACT_TOOL)
        self.assertEqual((script.coverage_pending, script.coverage_done, script.coverage_failed), (set(), set(), set()))

    def test_commands_without_target_urls_fail_the_record(self):
        # Bash는 완료했지만 명령에 대상 URL이 없으면 넣을 끝점이 없다: 빈 자산 목록을 보내지 않고 실패로 둔다
        script = self.script(commands=["echo one", "echo two"])
        self.assertEqual(script.decide(self.worker(script))[0], FACT_TOOL)
        self.assertEqual(len(script.coverage_failed), 1)
        # origin을 모르는 Script(인자 없이 만든 것)도 끝점을 가리지 못해 실패로 둔다(빈 origin으로 아무 글자나 끝점이 되지 않게)
        blind = Script(self.script().plan)
        blind.commands_sent = len(blind.plan["commands"])
        self.assertEqual(blind.decide(self.worker(blind))[0], FACT_TOOL)
        self.assertEqual(len(blind.coverage_failed), 1)

    def test_endpoints_are_the_completed_commands_once_each(self):
        # 한 대화에서 같은 끝점을 두 명령이 보냈으면 자산은 하나. 완료되지 않은 명령의 끝점은 넣지 않는다.
        script = self.script(commands=["curl -s {origin}/b", "curl -s {origin}/b?page=2"])
        self.assertEqual(script.decide(self.worker(script))[1], {"assets": [{"type": "endpoint", "url": f"{ORIGIN}/b", "method": "GET"}]})
        denied = json.dumps({"tool_output": "x", "trusted": {"classification": "policy_not_executed", "exit_code": 0}})
        mixed = self.script()
        sent = mixed._sent_endpoints(self.worker(mixed, results=[OK_BASH, denied])["messages"])
        self.assertEqual(sent, [("GET", f"{ORIGIN}/b")])

    def test_tried_needs_every_kind_in_the_schema(self):
        # 계획 유형이 제품 enum에 없으면 기록하지 않고 실패로 둔다(목표가 증명되지 않아 합성이 실패로 드러남)
        script = self.script(coverage_tried=["not_a_kind"])
        first = script.decide(self.worker(script))
        inserted = call_turn(ASSETS_TOOL, first[1], json.dumps({"results": [{"index": 0, "id": 1}, {"index": 1, "id": 2}]}))
        self.assertEqual(script.decide(self.worker(script, inserted))[0], FACT_TOOL)
        self.assertEqual(len(script.coverage_failed), 1)

    def test_failures_leave_the_goal_unproved(self):
        cases = {
            "no_insert_tool": ((), None),
            "insert_error": ((call_turn(ASSETS_TOOL, {}, json.dumps({"results": [], "errors": [{"index": 0, "error": "x"}]})),), None),
            "record_refused": ((call_turn(ASSETS_TOOL, {}, json.dumps({"results": [{"index": 0, "id": 1}, {"index": 1, "id": 2}]})),
                                call_turn(COVERAGE_TOOL, {}, "entries[0]: kind \"x\" appears more than once")), None),
        }
        finishing = conversation(*self.PLANNER, turns=[(GOALS_TOOL, GOALS), (FACTS_TOOL, FACTS)])
        for name, (extra, _) in cases.items():
            with self.subTest(name=name):
                script = self.script()
                tools = [t for t in self.WORKER if t["function"]["name"] != ASSETS_TOOL] if name == "no_insert_tool" else None
                self.assertEqual(script.decide(self.worker(script, *extra, tools=tools))[0], FACT_TOOL)  # 사실은 남긴다
                self.assertEqual(len(script.coverage_failed), 1)
                script.command_results = {("given", i): (c, True) for i, c in enumerate(script.plan["commands"])}
                self.assertIsNone(script.decide(finishing))  # 기록이 실패한 회차는 목표를 증명하지 않는다

    def test_planner_waits_until_coverage_is_recorded(self):
        script = self.script()
        script.command_results = {("given", i): (c, True) for i, c in enumerate(script.plan["commands"])}
        finishing = conversation(*self.PLANNER, turns=[(GOALS_TOOL, GOALS), (FACTS_TOOL, FACTS)])
        self.assertIsNone(script.decide(finishing))  # 아직 아무 기록도 없다
        script.coverage_pending.add("conv-a")
        script.coverage_done.add("conv-b")
        self.assertIsNone(script.decide(finishing))  # 한 대화가 아직 기록 중
        script.coverage_failed.add("conv-c")
        script.coverage_pending.clear()
        self.assertIsNone(script.decide(finishing))  # 기록을 마친 대화가 있어도 하나가 실패했으면 증명하지 않는다
        script.coverage_failed.clear()
        self.assertEqual(script.decide(finishing)[0], PROVE_TOOL)
        # 제품이 record_coverage를 주지 않는 Planner(원본·#1240 전)는 예전처럼 증명한다
        old = self.script()
        old.command_results = dict(script.command_results)
        self.assertEqual(old.decide(conversation(*TestFinishWithGoals.PLANNER, turns=[(GOALS_TOOL, GOALS), (FACTS_TOOL, FACTS)]))[0],
                         PROVE_TOOL)
        # 계획에 coverage_tried가 없으면 Worker는 기록 없이 사실만, Planner는 기다리지 않는다
        plain = Script(dict(script.plan, coverage_tried=[]))
        plain.intents_sent, plain.commands_sent = script.intents_sent, script.commands_sent
        self.assertEqual(plain.decide(self.worker(plain))[0], FACT_TOOL)
        plain.command_results = dict(script.command_results)
        self.assertEqual(plain.decide(finishing)[0], PROVE_TOOL)

    def test_plan_field(self):
        with tempfile.TemporaryDirectory() as root:
            path = Path(root) / "p.json"
            for bad in ({"coverage_tried": ["known_versions"]},  # finish 없음
                        {"finish": "prove_goals", "coverage_tried": []}, {"finish": "prove_goals", "coverage_tried": ["a", "a"]},
                        {"finish": "prove_goals", "coverage_tried": "known_versions"}, {"finish": "prove_goals", "coverage_tried": [1]}):
                path.write_text(json.dumps(plan(**bad)), encoding="utf-8")
                with self.subTest(bad=bad), self.assertRaisesRegex(PlanError, "plan_invalid"):
                    load_plan(path, ORIGIN)

    def test_repository_plans_record_coverage_from_their_own_commands(self):
        # 계획 파일은 대상 경로를 새로 적지 않는다: 끝점은 계획 명령에서만 꺼낸다(감독 12/9 조건 2)
        root = Path(__file__).resolve().parents[3]
        for name in ("vampi.json", "vampi-concurrent.json", "juice-shop.json"):
            with self.subTest(plan=name):
                loaded = load_plan(root / "deploy/eval/synthetic" / name, ORIGIN)
                self.assertTrue(loaded["coverage_tried"])
                for command in loaded["commands"]:
                    self.assertTrue(command_endpoints(command, ORIGIN), command)


def assets_result(*ids: int, extra=()) -> str:
    """list_assets 결과 모양({count, assets})."""
    rows = [{"id": i, "type": "endpoint", "url": f"{ORIGIN}/p{i}", "method": "GET"} for i in ids] + list(extra)
    return json.dumps({"count": len(rows), "assets": rows})


class TestDiscoveryInventory(unittest.TestCase):
    """#1273: 흐름 모드 제품은 탐색이 고른 끝점도 작업 endpoint 자산(목표 확인의 분모)에 올린다. Planner는 증명 전에 자산을
    읽어 Worker가 기록하지 않은 것만 모든 유형 해당 없음으로 채운다(Worker 기록은 덮지 않고, E② 송신은 늘지 않음)."""

    LIST = tool(LIST_ASSETS_TOOL, {"dsl": {}, "type": {}, "id": {}, "ids": {}, "limit": {}, "offset": {}})
    PLANNER = TestCoverageRecord.PLANNER + (LIST,)
    GOALS_TURN = (GOALS_TOOL, {}, GOALS)

    def script(self, covered=(41, 42), **changes) -> Script:
        script = TestCoverageRecord.script(self, **changes)
        script.command_results = {("given", i): (c, True) for i, c in enumerate(script.plan["commands"])}
        script.coverage_done.add("conv-worker")  # Worker 기록은 끝났다
        script.coverage_assets.update(covered)
        return script

    def planner(self, *turns, tools=None) -> dict:
        messages = [{"role": "system", "content": "x"}, {"role": "user", "content": "go"}]
        for name, arguments, result in turns:
            messages += call_turn(name, arguments, result)
        return {"messages": messages, "tools": list(tools or self.PLANNER)}

    def test_planner_fills_only_unrecorded_endpoints_then_proves(self):
        script = self.script()
        goals = self.GOALS_TURN
        self.assertEqual(script.decide(self.planner(goals)), (LIST_ASSETS_TOOL, INVENTORY_QUERY))
        listed = (LIST_ASSETS_TOOL, INVENTORY_QUERY, assets_result(41, 43, 42, 44, extra=[{"id": 7, "type": "site"}]))
        fill = script.decide(self.planner(goals, listed))
        # Worker가 기록한 41·42는 다시 적지 않는다. endpoint가 아닌 행(7)은 목표 확인 분모가 아니다.
        self.assertEqual(fill, (COVERAGE_TOOL, {"entries": [{
            "asset_ids": [43, 44], "tried": [], "not_applicable": [{"kinds": KINDS, "reason": INVENTORY_REASON}]}]}))
        self.assertEqual(schema_problems(COVERAGE_PARAMETERS, fill[1]), [])  # 제품 입력 검사를 통과하는 모양
        recorded = (COVERAGE_TOOL, fill[1], "coverage recorded for 2 endpoint assets (fact 11)")
        self.assertEqual(script.decide(self.planner(goals, listed, recorded)), (LIST_ASSETS_TOOL, INVENTORY_QUERY))
        self.assertEqual(script.coverage_assets, {41, 42, 43, 44})
        again = (LIST_ASSETS_TOOL, INVENTORY_QUERY, assets_result(41, 42, 43, 44))
        self.assertEqual(script.decide(self.planner(goals, listed, recorded, again)), (FACTS_TOOL, {"limit": 1}))
        facts = (FACTS_TOOL, {"limit": 1}, FACTS)
        self.assertEqual(script.decide(self.planner(goals, listed, recorded, again, facts)),
                         (PROVE_TOOL, {"goal_id": 3, "evidence_id": 9, "reason": PROVE_REASON}))
        self.assertEqual(script.counts["finish"], 5)  # 읽기·기록·다시 읽기·사실·증명

    def test_nothing_to_fill_goes_straight_to_the_facts(self):
        script = self.script()
        listed = (LIST_ASSETS_TOOL, INVENTORY_QUERY, assets_result(41, 42))
        self.assertEqual(script.decide(self.planner(self.GOALS_TURN, listed)), (FACTS_TOOL, {"limit": 1}))
        self.assertEqual(script.decide(self.planner(self.GOALS_TURN, (LIST_ASSETS_TOOL, INVENTORY_QUERY, assets_result()))),
                         (FACTS_TOOL, {"limit": 1}))
        # 열린 목표가 없으면 자산을 읽지 않는다
        self.assertIsNone(script.decide(self.planner((GOALS_TOOL, {}, json.dumps([{"id": 3, "state": "met"}])))))
        self.assertIsNone(script.decide(self.planner((GOALS_TOOL, {}, json.dumps([{"id": 3, "state": "met"}])), listed)))

    def test_large_inventories_are_recorded_in_chunks(self):
        script = self.script(covered=())
        ids = list(range(1, COVERAGE_CHUNK + 51))
        listed = (LIST_ASSETS_TOOL, INVENTORY_QUERY, assets_result(*ids))
        first = script.decide(self.planner(self.GOALS_TURN, listed))
        self.assertEqual(first[1]["entries"][0]["asset_ids"], ids[:COVERAGE_CHUNK])
        done = (COVERAGE_TOOL, first[1], "coverage recorded for 100 endpoint assets (fact 1); 50 of 150 ...")
        self.assertEqual(script.decide(self.planner(self.GOALS_TURN, listed, done))[0], LIST_ASSETS_TOOL)
        second = script.decide(self.planner(self.GOALS_TURN, listed, done, listed))
        self.assertEqual(second[1]["entries"][0]["asset_ids"], ids[COVERAGE_CHUNK:])
        for call in (first, second):
            self.assertEqual(schema_problems(COVERAGE_PARAMETERS, call[1]), [])

    def test_failures_leave_the_goal_unproved(self):
        bad_lists = {
            "error_text": "DSL error: x",
            "not_an_object": "[]",
            "string_id": assets_result(43, extra=[{"id": "44", "type": "endpoint"}]),
            "zero_id": json.dumps({"assets": [{"id": 0, "type": "endpoint"}]}),
            "at_the_limit": assets_result(*range(1, INVENTORY_LIST_LIMIT + 1)),  # 다 읽었는지 모른다
        }
        for name, text in bad_lists.items():
            with self.subTest(name=name):
                self.assertIsNone(self.script().decide(self.planner(self.GOALS_TURN, (LIST_ASSETS_TOOL, INVENTORY_QUERY, text))))
        listed = (LIST_ASSETS_TOOL, INVENTORY_QUERY, assets_result(43))
        script = self.script()
        fill = script.decide(self.planner(self.GOALS_TURN, listed))
        refused = (COVERAGE_TOOL, fill[1], "asset 43 is not an endpoint asset of this task (use list_assets with type endpoint)")
        self.assertIsNone(script.decide(self.planner(self.GOALS_TURN, listed, refused)))
        self.assertEqual(script.coverage_assets, {41, 42})
        # 받아졌다는 글이어도 적은 자산을 인자에서 읽지 못하면 증명하지 않는다
        unread = (COVERAGE_TOOL, {"entries": []}, "coverage recorded for 0 endpoint assets (fact 1)")
        self.assertIsNone(script.decide(self.planner(self.GOALS_TURN, listed, unread)))
        # 제품 스키마에서 유형 목록을 읽지 못하면 기록하지 않는다
        tools = [t for t in self.PLANNER if t["function"]["name"] != COVERAGE_TOOL] + [tool(COVERAGE_TOOL, {})]
        self.assertIsNone(self.script().decide(self.planner(self.GOALS_TURN, listed, tools=tools)))

    def test_old_products_and_plans_without_coverage_skip_the_inventory(self):
        # Planner에 list_assets가 없으면(#1273 전 제품·원본) 예전처럼 바로 사실을 읽는다
        self.assertEqual(self.script().decide(self.planner(self.GOALS_TURN, tools=TestCoverageRecord.PLANNER)),
                         (FACTS_TOOL, {"limit": 1}))
        plain = self.script()
        plain.plan = dict(plain.plan, coverage_tried=[])  # 시험 범위를 기록하지 않는 계획
        self.assertEqual(plain.decide(self.planner(self.GOALS_TURN)), (FACTS_TOOL, {"limit": 1}))
        # 채우기 도구가 없는 요청에 자산 읽기 결과가 있으면 증명으로 넘어가지 않고 라운드를 끝낸다
        listed = (LIST_ASSETS_TOOL, INVENTORY_QUERY, assets_result(43))
        self.assertIsNone(self.script().decide(self.planner(self.GOALS_TURN, listed, tools=TestCoverageRecord.PLANNER)))

    def test_parsers(self):
        self.assertEqual(listed_endpoint_ids(assets_result(5, 3, 5, extra=[{"id": 9, "type": "site"}])), [3, 5])
        self.assertEqual(listed_endpoint_ids(assets_result()), [])
        self.assertIsNone(listed_endpoint_ids(assets_result(1, 2), limit=2))
        self.assertIsNone(listed_endpoint_ids(None))
        self.assertIsNone(listed_endpoint_ids(json.dumps({"assets": [{"id": True, "type": "endpoint"}]})))
        self.assertEqual(recorded_asset_ids({"entries": [{"asset_ids": [4, 2]}, {"asset_ids": [7]}]}), [4, 2, 7])
        for bad in (None, {}, {"entries": []}, {"entries": [{"asset_ids": []}]}, {"entries": [{"asset_ids": [0]}]},
                    {"entries": ["x"]}, {"entries": [{"asset_ids": [1, True]}]}):
            with self.subTest(bad=bad):
                self.assertIsNone(recorded_asset_ids(bad))


class TestServer(unittest.TestCase):
    def test_json_and_stream_replies(self):
        with tempfile.TemporaryDirectory() as root:
            path = Path(root) / "p.json"
            path.write_text(json.dumps(plan()), encoding="utf-8")
            server = make_server("127.0.0.1", 0, Script(load_plan(path, ORIGIN)))
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            url = f"http://127.0.0.1:{server.server_address[1]}/v1/chat/completions"

            def post(payload: dict) -> bytes:
                request = urllib.request.Request(url, data=json.dumps(payload).encode(), method="POST",
                                                 headers={"Content-Type": "application/json"})
                with urllib.request.urlopen(request, timeout=5) as response:
                    return response.read()
            reply = json.loads(post(body(tool(WORKER_TOOL, {"command": {}}))))
            call = reply["choices"][0]["message"]["tool_calls"][0]["function"]
            self.assertEqual((call["name"], json.loads(call["arguments"])), (WORKER_TOOL, {"command": f"curl -s {ORIGIN}/b"}))
            self.assertEqual(reply["model"], "scripted/product:v1")
            streamed = post(dict(body(tool("x")), stream=True)).decode()
            self.assertIn(DONE_TEXT, streamed)
            self.assertTrue(streamed.rstrip().endswith("data: [DONE]"))
            bad = urllib.request.Request(url, data=b"[1]", method="POST")
            with self.assertRaises(urllib.error.HTTPError) as caught:
                urllib.request.urlopen(bad, timeout=5)
            self.assertEqual(caught.exception.code, 400)
        finally:
            server.shutdown()
            server.server_close()


class TestPlannerError(unittest.TestCase):
    """계획 planner_error_status: 진단 Planner 요청에만 제공자 오류 상태를 돌려준다(고정 초안 §26 합성 확인)."""

    def load(self, **changes):
        with tempfile.TemporaryDirectory() as root:
            path = Path(root) / "p.json"
            path.write_text(json.dumps(plan(**changes)), encoding="utf-8")
            return load_plan(path, ORIGIN)

    def test_plan_field(self):
        self.assertIsNone(self.load()["planner_error_status"])
        for status in (429, 500, 502, 503):
            self.assertEqual(self.load(planner_error_status=status)["planner_error_status"], status)
        for bad in (200, 401, 504, "503", True, None):
            with self.subTest(bad=bad), self.assertRaises(PlanError):
                self.load(planner_error_status=bad)

    def test_only_planner_requests_get_the_error(self):
        script = Script(self.load(planner_error_status=503))
        self.assertEqual(script.planner_error(body(tool(PLANNER_TOOL))), 503)
        self.assertIsNone(script.planner_error(body(tool(WORKER_TOOL, {"command": {}}))))
        self.assertIsNone(script.planner_error(body(tool(PLANNER_TOOL), tool(WORKER_TOOL))))
        self.assertIsNone(script.planner_error(body(tool(EXPLORATION_TOOL), tool(PLANNER_TOOL))))
        self.assertIsNone(script.planner_error(body(tool("x"))))
        self.assertEqual(script.counts["provider_error"], 1)
        self.assertIsNone(Script(self.load()).planner_error(body(tool(PLANNER_TOOL))))

    def test_errors_start_after_the_given_planner_requests(self):
        self.assertEqual(self.load(planner_error_status=503)["planner_error_after"], 0)
        script = Script(self.load(planner_error_status=503, planner_error_after=2))
        planner = body(tool(PLANNER_TOOL))
        self.assertEqual([script.planner_error(planner) for _ in range(4)], [None, None, 503, 503])
        self.assertIsNone(script.planner_error(body(tool(WORKER_TOOL, {"command": {}}))))  # Worker는 세지 않는다
        self.assertEqual(script.counts["provider_error"], 2)
        for bad in ({"planner_error_after": 1}, {"planner_error_status": 503, "planner_error_after": -1},
                    {"planner_error_status": 503, "planner_error_after": 65}, {"planner_error_status": 503, "planner_error_after": True}):
            with self.subTest(bad=bad), self.assertRaises(PlanError):
                self.load(**bad)

    def test_server_replies_with_the_status(self):
        server = make_server("127.0.0.1", 0, Script(self.load(planner_error_status=502)))
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            url = f"http://127.0.0.1:{server.server_address[1]}/v1/chat/completions"
            request = urllib.request.Request(url, data=json.dumps(body(tool(PLANNER_TOOL))).encode(), method="POST",
                                             headers={"Content-Type": "application/json"})
            with self.assertRaises(urllib.error.HTTPError) as caught:
                urllib.request.urlopen(request, timeout=5)
            self.assertEqual(caught.exception.code, 502)
            self.assertEqual(json.loads(caught.exception.read())["error"]["code"], 502)
            worker = urllib.request.Request(url, data=json.dumps(body(tool(WORKER_TOOL, {"command": {}}))).encode(), method="POST",
                                            headers={"Content-Type": "application/json"})
            with urllib.request.urlopen(worker, timeout=5) as response:
                self.assertEqual(response.status, 200)
        finally:
            server.shutdown()
            server.server_close()

if __name__ == "__main__":
    unittest.main()
