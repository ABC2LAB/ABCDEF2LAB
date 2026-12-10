"""분리 배치 O 합성 모델(OpenAI 호환). 제품의 로컬 모델 설치(local_model)에 붙어, 계획 파일의 요청을 도구 호출로 돌려준다.

평가 overlay(deploy/eval/compose.split-synthetic.yaml)에서만 띄운다. 제품 설치 화면·기본 설정에는 없다. API 키 없이 제품
흐름(탐색 → 진단 계획 → Worker → E②)을 끝까지 돌려 러너·계측기·경계 원자료 배선을 확인하는 용도다.

- **판단하는 모델이 아니다.** 요청 수·발견 수를 효과 수치로 쓰지 않는다. 이 회차 기록은 `execution_source=synthetic_fixture`로
  서명되고 채점기·비교 표·보존율 계산이 모두 거부한다.
- 대상 앱의 경로·계정은 이 코드에 없다. 계획 파일(리뷰받은 고정 목록)이 담고, 대상 origin은 `--origin`으로 받아 `{origin}`
  자리에 넣는다. 평가 정답(챌린지 목록)은 계획에도 넣지 않는다.
- 요청 본문을 저장하지 않는다. 외부로 보내는 요청은 없다(이 서버는 받기만 한다).

역할은 요청에 실린 도구 이름으로 가른다(제품 도구 이름, agent/exploration.go·진단 Planner·Worker):
- 탐색(`report_discovery`가 있음): 계획 `exploration`의 단계를 그 대화의 도구 결과 수만큼 진행한다. 단계는 브라우저 이동
  (`navigate`, 도구 `mcp__explore_browser__browser_navigate`) 또는 직접 Bash(`bash`)다. 그 도구가 없으면 그 단계를 건너뛴다.
- 진단 Planner(`add_intent`가 있고 `Bash`는 없음): 마지막 메시지가 도구 결과가 아니면 다음 의도 하나를 낸다. 의도는 프로세스
  전체에서 한 번씩만 낸다(계획 라운드가 몇 번이든 같은 의도를 되풀이하지 않는다).
- Worker(`Bash`가 있고 `add_intent`·`report_discovery`는 없음): 계획 `commands`를 프로세스 전체 순서로 하나씩 낸다.
- 그 밖(목표 분해·압축·마무리 턴 등): 고정 문장으로 끝낸다. 목표 분해가 0개면 제품은 원래 목표로 계속한다(C11).

계획 `finish: "prove_goals"`(선택)면 목표 달성 선언 도구(C26)로 끝을 낸다. 제품이 빈 계획에서 바로 마감하지 않고 원본처럼
알림·심장박동 때 다시 계획하게 되면(마감 규칙 변경), 스크립트 회차가 빈 계획 뒤 오래 기다리지 않게 하려는 것이다.
- Worker: 계획 명령을 다 낸 뒤 그 대화에서 한 번 `record_fact`로 고정 관찰 사실 하나를 남긴다(의도 번호는 Worker 메시지의
  `Intent id: N`에서 읽는다. 제품은 다른 의도 번호의 사실을 거부한다). 이 대화에서 Bash를 한 번 이상 불렀고 그 결과가 모두
  E② 신뢰 결과 `classification: completed`·`exit_code: 0`일 때만 남긴다. 거부·실패·불명이나 명령을 하나도 안 낸 Worker는
  사실을 남기지 않아, 실패한 회차가 목표 달성으로 끝나지 않는다(#797 리뷰).
- Planner: 의도를 다 낸 뒤 `list_goals` → 열린 목표가 있으면 `list_facts` → 사실이 있으면 열린 목표 하나에 `prove_goal` →
  다시 `list_goals`를 되풀이한다. 목표마다 한 번만 증명을 시도한다. 열린 목표나 사실이 없으면 이번 라운드를 끝낸다.
  계획의 명령 항목마다 완료된 호출이 있고(위 Worker 기준, 같은 명령이 두 번이면 호출 둘 다) 실패한 호출이 없을 때만 이 순서를
  시작한다. 호출은 (대화, 그 대화 안 Bash 순번)으로 가린다. 하나라도 거부·실패·대기면 목표를 open으로 남겨 회차가 상한까지 가게
  한다.
  모든 목표가 met가 되면 엔진이 작업을 자동 완료한다(`agent/tools.go` prove_goal).
- 시험 범위 기록(계획 `coverage_tried`, 선택, #1240 그 밖 유형 목표 확인): 그 밖 유형 목표는 `record_coverage` 기록이 작업
  범위의 endpoint 자산을 빠짐없이 덮고, 시도함으로 적은 자산에 이 회차 E② 요청이 있어야 닫힌다(계약
  `docs/contracts/diagnostic-coverage-record.md` §4). 그래서 Bash를 모두 완료한 Worker 대화마다, 사실을 남기기 전에
  그 대화가 실제로 보낸 계획 명령의 끝점(명령 안 `{origin}` URL과 curl 메서드에서 꺼냄, 질의 뺌)을 `insert_assets`로
  endpoint 자산에 넣고, 그 자산을 `record_coverage`에 적는다. 시도함은 계획 `coverage_tried` 유형이고, 나머지 유형은
  고정 이유로 해당 없음이다. 유형 목록은 제품 도구 스키마의 enum에서 읽는다(이 코드에 목록을 두지 않는다). 계획 칸이 없거나
  제품이 `record_coverage`를 주지 않으면(원본·#1240 전 제품) 예전처럼 사실만 남긴다.
  Planner는 기록을 시작한 대화가 모두 기록을 마칠 때까지(그리고 하나 이상 성공할 때까지) 목표 증명을 시작하지 않는다. 자산을
  넣지 못했거나 기록이 거절되면 그 회차는 목표를 증명하지 않아 open으로 남는다(배선 고장이 합성 실패로 드러나게).
  #1273부터 흐름 모드 제품은 탐색이 고른 끝점도 작업 endpoint 자산(목표 확인의 분모)에 올린다. 이 끝점은 Worker가 보내지
  않으면 Worker 기록에 없다. 그래서 Planner는 `list_goals`에서 열린 목표를 본 뒤 `list_assets`(endpoint)로 작업 자산을 읽고,
  Worker가 기록한 자산을 뺀 나머지만 `record_coverage`에 모든 유형 해당 없음(고정 이유)으로 적는다. 한 번에 제품 한 호출
  상한만큼 적고 다시 읽어, 남은 것이 없을 때 `list_facts` → `prove_goal`로 간다. Worker 기록은 덮지 않고 E② 송신도 늘지
  않는다(합성은 배선 확인용, 감독 12/10). 자산을 읽지 못했거나 기록이 거절되면 증명하지 않는다. Planner에 `list_assets`가
  없으면 예전처럼 바로 사실을 읽는다.

계획 `planner_error_status`(선택, 429·500·502·503 중 하나)면 진단 Planner 요청(`add_intent`가 있고 `Bash`는 없음)에 도구 호출 대신 그
HTTP 상태와 OpenAI 모양 오류 본문을 돌려준다. 제공자 오류로 계획이 실패해 제품이 러너 상한 전에 일찍 끝나는 회차(평가 프로토콜 §5.1
'러너 상한 전에 일찍 끝난 회차', 고정 초안 §26)를 무료 합성 회차로 확인하려는 것이다. 합성 O는 제품 로컬 모델 설치로 돌아
OpenRouter 호출 기록이 없으므로 이 회차는 '근거 없음'으로 분류돼야 한다. 탐색·Worker 요청은 그대로 응답한다.
계획 `intents`와 `commands`를 둘 다 빈 목록으로 두면 진단 Planner가 의도를 하나도 내지 않고 계획 라운드를 정상으로 끝낸다
(둘 중 하나만 비우는 것은 계획 오류다). 계획은 정상인데 의도가 0인 회차가 실패가 아니라 `no_intents`로 마감하는지 무료 합성
회차로 확인하려는 것이다(2026-11-22). 사실이 없어 목표 달성 선언은 일어나지 않고, 회차는 시간 상한에서 끝난다.
`planner_error_after`(선택, 0~64, 기본 0)면 진단 Planner 요청 그 수만큼은 정상으로 답하고 그 뒤부터 오류를 돌려준다. 준비 단계
계획은 통과하고 실행 단계에서 계획이 실패하는 회차를 흉내 내려는 것이다.
`intents_per_call`(선택, 1~64, 기본 1)이면 진단 Planner가 의도를 한 번의 `add_intent` 호출에 그 수만큼 묶어 낸다(제품 도구처럼
`intents` 목록을 받는 스키마일 때만, 원본 도구는 하나씩). 기본 1은 계획 라운드마다 의도 하나라 진단 Worker가 차례로 하나씩
돈다. 여러 의도를 한 라운드에 내면 제품이 Worker 여럿(기본 3)에 같이 나눠 줘서, 같은 대상에 진단 요청이 겹치는 동시 실행
회차를 무료 합성으로 만들 수 있다(2026-12-01 사용자: crAPI 감사 Host 경합이 유료 실제 회차에서 처음 터졌다, #1041).

실행: python3 -I -B scripts/eval/scripted_product_llm.py --host <주소> --port <포트> --plan <계획 JSON> --origin <대상 origin>
종료 코드: 2 계획·인자 오류.
"""

from __future__ import annotations

import argparse
import hashlib
import json
import re
import sys
import threading
from collections import Counter
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

PLAN_FORMAT = "abc2lab.scripted-product-plan/v1"
PLAN_FIELDS = frozenset({"format", "model", "exploration", "intents", "commands", "timeout_ms"})
PLAN_OPTIONAL = frozenset({"finish", "planner_error_status", "planner_error_after", "intents_per_call", "coverage_tried"})
PROVIDER_ERROR_STATUSES = frozenset({429, 500, 502, 503})
FINISH_PROVE_GOALS = "prove_goals"
STEP_KINDS = frozenset({"navigate", "bash"})
EXPLORATION_TOOL = "report_discovery"
NAVIGATE_TOOL = "mcp__explore_browser__browser_navigate"
PLANNER_TOOL = "add_intent"
WORKER_TOOL = "Bash"
GOALS_TOOL, FACTS_TOOL, PROVE_TOOL, FACT_TOOL = "list_goals", "list_facts", "prove_goal", "record_fact"
ASSETS_TOOL, COVERAGE_TOOL, LIST_ASSETS_TOOL = "insert_assets", "record_coverage", "list_assets"
FINISH_TOOLS = frozenset({GOALS_TOOL, FACTS_TOOL, PROVE_TOOL, FACT_TOOL, ASSETS_TOOL, COVERAGE_TOOL, LIST_ASSETS_TOOL})
COVERAGE_REASON = "scripted fixture: this synthetic run only reads the endpoint, so no other kind is tested"
INVENTORY_REASON = "scripted fixture: discovery selected this endpoint, but this synthetic run sends no diagnostic request to it"
# Planner가 읽는 작업 endpoint 자산 수 상한. 합성 계획의 탐색 끝점은 몇 개뿐이다. 이 수만큼 오면 다 읽었는지 몰라 증명하지 않는다.
INVENTORY_LIST_LIMIT = 500
# url은 늘 '/'를 담으므로 'url=/'(부분 일치)는 범위 안 endpoint 자산 전부다. list_assets는 조건 없는 조회를 받지 않는다.
INVENTORY_QUERY = {"dsl": "url=/", "type": "endpoint", "limit": INVENTORY_LIST_LIMIT}
COVERAGE_CHUNK = 100  # record_coverage 한 호출에 적을 수 있는 자산 수(제품 db.MaxTaskAssetMutationCount)
COVERAGE_RECORDED = "coverage recorded"  # record_coverage 성공 결과의 앞부분(agent/diagnostic_coverage.go)
_CURL_METHOD = re.compile(r"(?:^|\s)(?:-X|--request)(?:\s+|=)?['\"]?([A-Za-z]+)")
_CURL_HEAD = re.compile(r"(?:^|\s)(?:-I|--head)(?=\s|$)")
_CURL_DATA = re.compile(r"(?:^|\s)(?:-d|-F|--data(?:-raw|-binary|-urlencode|-ascii)?|--form|--json)(?=[\s=]|$)")
_URL_STOP = "\\s'\";|&()<>`"
FACT_FIELDS = {"summary": "합성 회차 고정 관찰: 이 의도의 계획 명령이 모두 완료됨", "detail": "scripted fixture (not a model judgment)",
               "evidence": "scripted fixture", "confidence": "observed"}
PROVE_REASON = "scripted fixture: plan finished"
_INTENT_ID = re.compile(r"Intent id: ([1-9][0-9]{0,18})\b")
DONE_TEXT = "No further action."
MAX_PLAN_BYTES = 256 * 1024
MAX_REQUEST_BYTES = 64 * 1024 * 1024
MAX_ITEMS = 64
MAX_TEXT = 4096
MAX_TIMEOUT_MS = 600_000
INTENT_PRIORITY = 5
ORIGIN_SLOT = "{origin}"
COMPLETION_ID = "gen-scripted-product"
USAGE = {"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2}
_ORIGIN = re.compile(r"https?://[a-z0-9](?:[a-z0-9.-]{0,251}[a-z0-9])?(?::[0-9]{1,5})?\Z")


class PlanError(ValueError):
    """계획 파일·인자가 형식에 맞지 않는다. 고정 code만 담는다."""


def _text(value: object) -> bool:
    return isinstance(value, str) and 0 < len(value) <= MAX_TEXT and "\x00" not in value


def load_plan(path: str | Path, origin: str) -> dict:
    """계획을 읽고 `{origin}` 자리를 채운다. 칸·모양이 다르면 PlanError."""
    if not isinstance(origin, str) or not _ORIGIN.fullmatch(origin):
        raise PlanError("origin_invalid")
    try:
        data = Path(path).read_bytes()
    except OSError:
        raise PlanError("plan_unreadable") from None
    try:
        if len(data) > MAX_PLAN_BYTES:
            raise ValueError
        plan = json.loads(data.decode("utf-8"))
    except (UnicodeError, ValueError, RecursionError):
        raise PlanError("plan_invalid") from None
    if (not isinstance(plan, dict) or not PLAN_FIELDS <= set(plan) <= PLAN_FIELDS | PLAN_OPTIONAL
            or plan["format"] != PLAN_FORMAT or not _text(plan["model"]) or plan.get("finish", FINISH_PROVE_GOALS) != FINISH_PROVE_GOALS):
        raise PlanError("plan_invalid")
    steps, intents, commands = plan["exploration"], plan["intents"], plan["commands"]
    if (not isinstance(steps, list) or not isinstance(intents, list) or not isinstance(commands, list)
            or bool(intents) != bool(commands) or any(len(items) > MAX_ITEMS for items in (steps, intents, commands))
            or not all(isinstance(step, dict) and len(step) == 1 and set(step) <= STEP_KINDS and _text(next(iter(step.values())))
                       for step in steps)
            or not all(_text(item) for item in intents + commands)
            or type(plan["timeout_ms"]) is not int or not 1 <= plan["timeout_ms"] <= MAX_TIMEOUT_MS
            or ("planner_error_status" in plan and (type(plan["planner_error_status"]) is not int
                                                    or plan["planner_error_status"] not in PROVIDER_ERROR_STATUSES))
            or ("planner_error_after" in plan and ("planner_error_status" not in plan or type(plan["planner_error_after"]) is not int
                                                   or not 0 <= plan["planner_error_after"] <= MAX_ITEMS))
            or ("intents_per_call" in plan and (type(plan["intents_per_call"]) is not int
                                                or not 1 <= plan["intents_per_call"] <= MAX_ITEMS))
            # 시험 범위 기록은 목표 증명(finish)이 있는 계획에서만 쓴다. 유형 이름 자체는 제품 스키마 enum으로 실행 때 본다.
            or ("coverage_tried" in plan and ("finish" not in plan or not isinstance(plan["coverage_tried"], list)
                                              or not 1 <= len(plan["coverage_tried"]) <= MAX_ITEMS
                                              or not all(_text(kind) for kind in plan["coverage_tried"])
                                              or len(set(plan["coverage_tried"])) != len(plan["coverage_tried"])))):
        raise PlanError("plan_invalid")

    def fill(value: str) -> str:
        return value.replace(ORIGIN_SLOT, origin)
    return {"model": plan["model"], "timeout_ms": plan["timeout_ms"], "finish": "finish" in plan,
            "planner_error_status": plan.get("planner_error_status"), "planner_error_after": plan.get("planner_error_after", 0),
            "intents_per_call": plan.get("intents_per_call", 1), "coverage_tried": list(plan.get("coverage_tried", [])),
            "intents": [fill(i) for i in intents],
            "commands": [fill(c) for c in commands],
            "exploration": [{kind: fill(value) for kind, value in step.items()} for step in steps]}


def _tools(body: dict) -> dict[str, dict]:
    """요청의 도구 이름 → 매개변수 스키마."""
    found = {}
    for tool in body.get("tools") or []:
        function = tool.get("function") if isinstance(tool, dict) else None
        if isinstance(function, dict) and isinstance(function.get("name"), str):
            found[function["name"]] = function.get("parameters") if isinstance(function.get("parameters"), dict) else {}
    return found


def _messages(body: dict) -> list[dict]:
    return [m for m in body.get("messages") or [] if isinstance(m, dict)]


def _properties(schema: dict) -> dict:
    properties = schema.get("properties")
    return properties if isinstance(properties, dict) else {}


def _content(message: dict) -> str:
    content = message.get("content")
    if isinstance(content, str):
        return content
    if isinstance(content, list):
        return "".join(part.get("text", "") for part in content if isinstance(part, dict) and isinstance(part.get("text"), str))
    return ""


def _calls(messages: list[dict]) -> list[tuple[str, str]]:
    """이 대화에서 모델이 부른 도구 (호출 ID, 이름), 순서대로."""
    found = []
    for message in messages:
        if message.get("role") != "assistant":
            continue
        for call in message.get("tool_calls") or []:
            function = call.get("function") if isinstance(call, dict) else None
            if isinstance(function, dict) and isinstance(function.get("name"), str):
                found.append((call.get("id") if isinstance(call.get("id"), str) else "", function["name"]))
    return found


def _last_result(messages: list[dict], name: str) -> str | None:
    """그 이름의 가장 최근 도구 호출에 대한 결과 글. 호출 바로 뒤의 도구 결과로 짝짓는다. 이 서버는 호출 ID를 늘 같은 값으로
    내므로(completion) ID로 찾으면 다른 도구의 결과가 잡힌다(2026-11-19 실제 제품 합성 회차)."""
    found = None
    for index, message in enumerate(messages):
        if message.get("role") != "assistant":
            continue
        names = [call.get("function", {}).get("name") for call in message.get("tool_calls") or [] if isinstance(call, dict)]
        if name in names:
            following = messages[index + 1] if index + 1 < len(messages) else None
            found = _content(following) if isinstance(following, dict) and following.get("role") == "tool" else None
    return found


def _last_arguments(messages: list[dict], name: str) -> object:
    """그 이름의 가장 최근 도구 호출 인자(JSON). 읽지 못하면 None."""
    found = None
    for message in messages:
        if message.get("role") != "assistant":
            continue
        for call in message.get("tool_calls") or []:
            function = call.get("function") if isinstance(call, dict) else None
            if isinstance(function, dict) and function.get("name") == name:
                arguments = function.get("arguments")
                found = _json(arguments) if isinstance(arguments, str) else None
    return found


def _json(text: str | None) -> object:
    try:
        return json.loads(text) if text else None
    except (ValueError, RecursionError):
        return None


def _ids(items: object, state: str | None = None) -> list[int]:
    out = []
    for item in items if isinstance(items, list) else []:
        if not isinstance(item, dict) or (state is not None and item.get("state") != state):
            continue
        value = item.get("id")
        if type(value) is int and value > 0:
            out.append(value)
        elif isinstance(value, str) and value.isdigit() and int(value) > 0:
            out.append(int(value))
    return out


def bash_outcomes(messages: list[dict]) -> list[tuple[str | None, bool | None]]:
    """이 대화의 Bash 호출마다 (명령, 성공). 성공은 호출 바로 뒤 도구 결과가 E② 신뢰 결과로 완료·종료 코드 0인지이고, 결과가
    아직 없으면 None이다."""
    outcomes = []
    for index, message in enumerate(messages):
        if message.get("role") != "assistant":
            continue
        for call in message.get("tool_calls") or []:
            function = call.get("function") if isinstance(call, dict) else None
            if not isinstance(function, dict) or function.get("name") != WORKER_TOOL:
                continue
            arguments = _json(function.get("arguments")) if isinstance(function.get("arguments"), str) else None
            command = arguments.get("command") if isinstance(arguments, dict) and isinstance(arguments.get("command"), str) else None
            following = messages[index + 1] if index + 1 < len(messages) else None
            if not isinstance(following, dict) or following.get("role") != "tool":
                outcomes.append((command, None))
                continue
            value = _json(_content(following))
            trusted = value.get("trusted") if isinstance(value, dict) else None
            outcomes.append((command, isinstance(trusted, dict) and trusted.get("classification") == "completed"
                             and type(trusted.get("exit_code")) is int and trusted["exit_code"] == 0))
    return outcomes


def conversation_key(messages: list[dict]) -> str:
    """대화를 가리는 값: 첫 모델 응답 앞의 메시지(system·첫 user, 의도 번호가 든 곳)의 지문. 같은 대화는 요청마다 이 앞부분이
    같다. 다른 대화가 같은 값을 가지면(같은 의도를 다시 보냄) 호출이 덜 세어져 목표를 증명하지 않는 쪽으로만 틀린다."""
    head = []
    for message in messages:
        if message.get("role") == "assistant":
            break
        head.append(message)
    return hashlib.sha256(json.dumps(head, sort_keys=True, ensure_ascii=False).encode("utf-8")).hexdigest()


def bash_succeeded(messages: list[dict]) -> bool:
    """이 대화의 Bash 호출이 하나 이상이고, 그 결과가 모두 E② 신뢰 결과로 완료·종료 코드 0인지."""
    outcomes = bash_outcomes(messages)
    return bool(outcomes) and all(ok is True for _, ok in outcomes)


def open_goal_ids(text: str | None) -> list[int]:
    """list_goals 결과(목표 노드 배열 또는 {goals: [...]})의 열린 목표 번호."""
    value = _json(text)
    return sorted(_ids(value.get("goals") if isinstance(value, dict) else value, "open"))


def fact_ids(text: str | None) -> list[int]:
    """list_facts 결과({facts: [...]})의 사실 번호."""
    value = _json(text)
    return _ids(value.get("facts") if isinstance(value, dict) else None)


def command_endpoints(command: str, origin: str) -> list[tuple[str, str]]:
    """명령 안 대상 origin URL마다 (메서드, 질의 뺀 URL). 메서드는 curl 인자에서 읽는다: -X/--request, 없으면 -I/--head는
    HEAD, 본문 인자(-d·--data*·-F·--form·--json)는 POST, 그 밖은 GET. 같은 끝점은 한 번만 넣는다."""
    found = _CURL_METHOD.search(command)
    method = (found.group(1).upper() if found else "HEAD" if _CURL_HEAD.search(command)
              else "POST" if _CURL_DATA.search(command) else "GET")
    endpoints = []
    for path in re.findall(re.escape(origin) + f"([^{_URL_STOP}]*)", command):
        if path and path[0] not in "/?#":
            continue  # 다른 호스트(origin 뒤에 글자가 이어짐, 예: origin.evil)는 대상 끝점이 아니다
        path = re.split(r"[?#]", path, maxsplit=1)[0] or "/"
        endpoint = (method, origin + path)
        if endpoint not in endpoints:
            endpoints.append(endpoint)
    return endpoints


def coverage_kinds(schema: dict) -> list[str]:
    """record_coverage 스키마의 유형 목록(entries.items.tried.items.enum). 읽지 못하면 빈 목록."""
    entries = _properties(schema).get("entries")
    items = entries.get("items") if isinstance(entries, dict) else None
    tried = _properties(items).get("tried") if isinstance(items, dict) else None
    kinds = (tried.get("items") or {}).get("enum") if isinstance(tried, dict) and isinstance(tried.get("items"), dict) else None
    return [k for k in kinds if isinstance(k, str)] if isinstance(kinds, list) else []


def inserted_asset_ids(text: str | None, count: int) -> list[int] | None:
    """insert_assets 결과에서 넘긴 순서대로의 자산 번호. 오류가 하나라도 있거나 번호가 빠지면 None."""
    value = _json(text)
    if not isinstance(value, dict) or value.get("errors") or not isinstance(value.get("results"), list):
        return None
    by_index = {}
    for row in value["results"]:
        if (isinstance(row, dict) and type(row.get("index")) is int and type(row.get("id")) is int and row["id"] > 0
                and 0 <= row["index"] < count):
            by_index[row["index"]] = row["id"]
    return [by_index[i] for i in range(count)] if len(by_index) == count else None


def listed_endpoint_ids(text: str | None, limit: int = INVENTORY_LIST_LIMIT) -> list[int] | None:
    """list_assets 결과({count, assets: [...]})의 endpoint 자산 번호(작은 순). 모양이 다르거나, 번호가 이상한 endpoint 행이
    있거나, 상한만큼 와서 다 읽었는지 모르면 None."""
    value = _json(text)
    assets = value.get("assets") if isinstance(value, dict) else None
    if not isinstance(assets, list) or len(assets) >= limit:
        return None
    ids = set()
    for row in assets:
        if not isinstance(row, dict) or row.get("type") != "endpoint":
            continue  # 유형 조건을 넘겼으므로 오지 않는다. 와도 목표 확인 분모(endpoint)가 아니다
        if type(row.get("id")) is not int or row["id"] <= 0:
            return None
        ids.add(row["id"])
    return sorted(ids)


def recorded_asset_ids(arguments: object) -> list[int] | None:
    """record_coverage 호출 인자의 자산 번호 전부. 모양이 다르면 None."""
    entries = arguments.get("entries") if isinstance(arguments, dict) else None
    if not isinstance(entries, list) or not entries:
        return None
    ids = []
    for entry in entries:
        asset_ids = entry.get("asset_ids") if isinstance(entry, dict) else None
        if not isinstance(asset_ids, list) or not asset_ids or not all(type(i) is int and i > 0 for i in asset_ids):
            return None
        ids.extend(asset_ids)
    return ids


class Script:
    """프로세스 전체 진행 상태(의도·명령 순번). 요청이 여러 스레드로 와도 한 번씩만 낸다."""

    def __init__(self, plan: dict, origin: str = ""):
        # origin은 시험 범위 기록에서 명령의 대상 끝점을 가리는 데만 쓴다(계획 사본에 넣지 않는다: 계획 요청 목록 고정 시험이 계획
        # 안 URL을 모두 요청으로 본다).
        self.plan, self.origin, self.lock = plan, origin, threading.Lock()
        self.intents_sent = self.commands_sent = 0
        self.proved: set[int] = set()
        self.planner_passed = 0  # planner_error_after까지 정상으로 답한 진단 Planner 요청 수
        # 프로세스 전체의 계획 명령 결과(Worker 대화에서 본 것). 호출 하나를 (대화, 그 대화 안 Bash 순번)으로 가린다. Planner는
        # 계획의 명령 항목마다 완료된 호출이 있고 실패한 호출이 하나도 없을 때만 목표를 증명한다(#797 리뷰: 일부 Worker만 성공한
        # 회차나, 같은 명령이 계획에 두 번 있는데 한 번만 완료된 회차가 목표 달성으로 끝나 거부·대기 중인 요청을 가리지 않게).
        self.command_results: dict[tuple[str, int], tuple[str, bool]] = {}
        self.failed_commands: set[str] = set()  # 한 번이라도 실패하면 남는다(같은 자리를 다른 대화가 덮어도 지워지지 않게)
        # 시험 범위 기록(계획 coverage_tried): 기록을 시작한 대화·마친 대화·실패한 대화(대화 지문). Planner는 시작한 대화가 모두
        # 마치고 실패가 없을 때만 목표를 증명한다.
        self.coverage_pending: set[str] = set()
        self.coverage_done: set[str] = set()
        self.coverage_failed: set[str] = set()
        # 기록을 마친 자산 번호(Worker 기록과 Planner가 채운 것). Planner는 이 밖의 작업 endpoint 자산만 채운다(Worker 기록을
        # 덮지 않게).
        self.coverage_assets: set[int] = set()
        self.counts = {"requests": 0, "exploration": 0, "planner": 0, "worker": 0, "finish": 0, "done": 0, "skipped": 0,
                       "provider_error": 0}

    def planner_error(self, body: dict) -> int | None:
        """계획 planner_error_status가 있고 이 요청이 진단 Planner 요청이면 돌려줄 HTTP 상태. 아니면 None."""
        status, tools = self.plan.get("planner_error_status"), _tools(body)
        if status is None or PLANNER_TOOL not in tools or WORKER_TOOL in tools or EXPLORATION_TOOL in tools:
            return None
        with self.lock:
            if self.planner_passed < self.plan.get("planner_error_after", 0):
                self.planner_passed += 1  # 그 수만큼은 정상 응답(decide가 답한다)
                return None
            self.counts["requests"] += 1
            self.counts["provider_error"] += 1
        return status

    def decide(self, body: dict) -> tuple[str, dict] | None:
        tools, messages = _tools(body), _messages(body)
        last_is_result = bool(messages) and messages[-1].get("role") == "tool"
        with self.lock:
            self.counts["requests"] += 1
            if EXPLORATION_TOOL in tools:
                call = self._exploration(tools, sum(1 for m in messages if m.get("role") == "tool"))
            elif PLANNER_TOOL in tools and WORKER_TOOL not in tools:
                if self.intents_sent < len(self.plan["intents"]):
                    call = None if last_is_result else self._planner(tools[PLANNER_TOOL])
                else:
                    call = self._finish_planner(tools, messages, last_is_result)
            elif WORKER_TOOL in tools:
                key = conversation_key(messages)
                for position, (command, ok) in enumerate(bash_outcomes(messages)):
                    if command is not None and ok is not None:
                        self.command_results[(key, position)] = (command, ok)
                        if not ok:
                            self.failed_commands.add(command)
                call = self._worker(tools[WORKER_TOOL])
                if call is None:
                    call = self._finish_worker(tools, messages)
            else:
                call = None
            self.counts["done" if call is None else ("exploration" if EXPLORATION_TOOL in tools else
                                                      "finish" if call[0] in FINISH_TOOLS else
                                                      "planner" if call[0] == PLANNER_TOOL else "worker")] += 1
            return call

    def plan_commands_completed(self) -> bool:
        """계획의 명령 항목마다(같은 명령이 두 번이면 두 번) 완료된 호출이 있고 실패한 호출이 없는지."""
        done = Counter(command for command, ok in self.command_results.values() if ok)
        return not self.failed_commands and all(done[command] >= need for command, need in Counter(self.plan["commands"]).items())

    def _finish_planner(self, tools: dict, messages: list[dict], last_is_result: bool) -> tuple[str, dict] | None:
        """의도를 다 낸 뒤 목표 달성 선언으로 끝낸다(계획 finish). 도구가 없거나 할 일이 없으면 이번 라운드를 끝낸다."""
        if not self.plan["finish"] or not {GOALS_TOOL, FACTS_TOOL, PROVE_TOOL} <= set(tools):
            return None
        if not self.plan_commands_completed():
            return None  # 계획 명령이 아직 다 끝나지 않았거나 실패가 있다: 목표를 open으로 둔다
        if self.plan.get("coverage_tried") and COVERAGE_TOOL in tools and (
                self.coverage_pending or self.coverage_failed or not self.coverage_done):
            return None  # 시험 범위 기록이 아직 끝나지 않았거나 실패했다: 그 밖 유형 목표가 거절되니 증명하지 않는다
        calls = _calls(messages)
        last = calls[-1][1] if last_is_result and calls else None
        if not last_is_result or last == PROVE_TOOL:
            return GOALS_TOOL, {}
        goals = [goal for goal in open_goal_ids(_last_result(messages, GOALS_TOOL)) if goal not in self.proved]
        read_facts = (FACTS_TOOL, {"limit": 1} if "limit" in _properties(tools[FACTS_TOOL]) else {})
        # 탐색 끝점 채우기(#1273): 시험 범위를 기록하는 계획이고 Planner에 자산 읽기·기록 도구가 둘 다 있을 때만
        inventory = bool(self.plan.get("coverage_tried")) and {LIST_ASSETS_TOOL, COVERAGE_TOOL} <= set(tools)
        if last == GOALS_TOOL:
            if not goals:
                return None
            return (LIST_ASSETS_TOOL, dict(INVENTORY_QUERY)) if inventory else read_facts
        if last in (LIST_ASSETS_TOOL, COVERAGE_TOOL):
            return self._inventory_step(tools, messages, last, read_facts) if inventory and goals else None
        if last == FACTS_TOOL:
            facts = fact_ids(_last_result(messages, FACTS_TOOL))
            if not goals or not facts:
                return None
            self.proved.add(goals[0])
            arguments = {"goal_id": goals[0], "evidence_id": facts[0]}
            if "reason" in _properties(tools[PROVE_TOOL]):
                arguments["reason"] = PROVE_REASON
            return PROVE_TOOL, arguments
        return None

    def _inventory_step(self, tools: dict, messages: list[dict], last: str,
                        read_facts: tuple[str, dict]) -> tuple[str, dict] | None:
        """Planner의 탐색 끝점 채우기 다음 호출. list_assets 뒤면 기록 안 된 자산을 record_coverage로(없으면 사실 읽기로),
        record_coverage 뒤면 적은 자산을 기억하고 다시 읽는다. 읽지 못했거나 기록이 거절되면 None(목표를 증명하지 않음)."""
        if last == COVERAGE_TOOL:
            recorded = recorded_asset_ids(_last_arguments(messages, COVERAGE_TOOL))
            if recorded is None or not (_last_result(messages, COVERAGE_TOOL) or "").lstrip().startswith(COVERAGE_RECORDED):
                return None
            self.coverage_assets.update(recorded)
            return LIST_ASSETS_TOOL, dict(INVENTORY_QUERY)  # 상한을 넘겨 남은 것이 있을 수 있어 다시 읽는다
        listed = listed_endpoint_ids(_last_result(messages, LIST_ASSETS_TOOL))
        if listed is None:
            return None
        missing = [asset for asset in listed if asset not in self.coverage_assets]
        if not missing:
            return read_facts
        kinds = coverage_kinds(tools[COVERAGE_TOOL])
        if not kinds:
            return None
        # tried는 제품 스키마의 필수 칸이다(빈 목록이어도 넣어야 호출이 실행된다, 동찬 #1277 리뷰).
        return COVERAGE_TOOL, {"entries": [{"asset_ids": missing[:COVERAGE_CHUNK], "tried": [],
                                            "not_applicable": [{"kinds": kinds, "reason": INVENTORY_REASON}]}]}

    def _finish_worker(self, tools: dict, messages: list[dict]) -> tuple[str, dict] | None:
        """명령을 다 낸 Worker가 (계획 coverage_tried면 시험 범위를 먼저 기록하고) 그 의도로 고정 관찰 사실 하나를 남긴다(대화마다
        한 번)."""
        if not self.plan["finish"] or not bash_succeeded(messages):
            return None
        if self.plan.get("coverage_tried") and COVERAGE_TOOL in tools:
            step = self._coverage_step(tools, messages)
            if step is not None:
                return step
        if FACT_TOOL not in tools or any(name == FACT_TOOL for _, name in _calls(messages)):
            return None
        match = next((m for m in (_INTENT_ID.search(_content(message)) for message in messages
                                  if message.get("role") in ("system", "user")) if m), None)
        if match is None:
            return None
        properties = _properties(tools[FACT_TOOL])
        arguments = {"intent_id": int(match.group(1))}
        arguments.update({key: value for key, value in FACT_FIELDS.items() if key in properties})
        return FACT_TOOL, arguments

    def _sent_endpoints(self, messages: list[dict]) -> list[tuple[str, str]]:
        """이 대화에서 완료된 Bash 명령이 실제로 보낸 끝점(메서드, URL), 처음 나온 순서."""
        endpoints = []
        for command, ok in bash_outcomes(messages):
            for endpoint in command_endpoints(command, self.origin) if ok and command and self.origin else []:
                if endpoint not in endpoints:
                    endpoints.append(endpoint)
        return endpoints

    def _coverage_finished(self, key: str, ok: bool) -> None:
        self.coverage_pending.discard(key)
        (self.coverage_done if ok else self.coverage_failed).add(key)

    def _coverage_step(self, tools: dict, messages: list[dict]) -> tuple[str, dict] | None:
        """시험 범위 기록의 다음 도구 호출(insert_assets → record_coverage). 끝났거나 실패했으면 None(사실 기록으로 넘어감)."""
        key = conversation_key(messages)
        names = [name for _, name in _calls(messages)]
        endpoints = self._sent_endpoints(messages)
        if ASSETS_TOOL not in names:
            if ASSETS_TOOL not in tools or not endpoints:
                self._coverage_finished(key, False)  # 끝점을 넣을 길이 없다: 목표는 open으로 남는다
                return None
            self.coverage_pending.add(key)
            return ASSETS_TOOL, {"assets": [{"type": "endpoint", "url": url, "method": method} for method, url in endpoints]}
        if COVERAGE_TOOL not in names:
            ids = inserted_asset_ids(_last_result(messages, ASSETS_TOOL), len(endpoints))
            kinds, tried = coverage_kinds(tools[COVERAGE_TOOL]), self.plan["coverage_tried"]
            if ids is None or not set(tried) <= set(kinds):
                self._coverage_finished(key, False)
                return None
            entry = {"asset_ids": sorted(set(ids)), "tried": list(tried)}
            rest = [kind for kind in kinds if kind not in tried]
            if rest:
                entry["not_applicable"] = [{"kinds": rest, "reason": COVERAGE_REASON}]
            return COVERAGE_TOOL, {"entries": [entry]}
        ok = (_last_result(messages, COVERAGE_TOOL) or "").lstrip().startswith(COVERAGE_RECORDED)
        if ok:
            self.coverage_assets.update(recorded_asset_ids(_last_arguments(messages, COVERAGE_TOOL)) or [])
        self._coverage_finished(key, ok)
        return None

    def _exploration(self, tools: dict, results: int) -> tuple[str, dict] | None:
        # 그 대화의 도구 결과 수가 진행 위치다. 쓸 수 없는 단계(도구 없음)는 건너뛰고 센다.
        position = 0
        for step in self.plan["exploration"]:
            (kind, value), = step.items()
            tool = NAVIGATE_TOOL if kind == "navigate" else WORKER_TOOL
            if tool not in tools:
                continue
            if position == results:
                if kind == "navigate":
                    return NAVIGATE_TOOL, {"url": value}
                return WORKER_TOOL, self._bash_arguments(tools[WORKER_TOOL], value)
            position += 1
        return None

    def _planner(self, schema: dict) -> tuple[str, dict] | None:
        if self.intents_sent >= len(self.plan["intents"]):
            return None
        # 제품 Planner는 의도 목록(`intents`)을 받고, 원본 도구는 의도 하나를 받는다. 스키마에 있는 모양으로 낸다.
        # 목록을 받는 스키마면 계획 `intents_per_call`만큼 한 호출에 묶는다(동시 실행 회차). 원본 도구는 늘 하나씩.
        batch = self.plan.get("intents_per_call", 1) if "intents" in _properties(schema) else 1
        summaries = self.plan["intents"][self.intents_sent:self.intents_sent + batch]
        self.intents_sent += len(summaries)
        intents = [{"summary": summary, "priority": INTENT_PRIORITY} for summary in summaries]
        return PLANNER_TOOL, ({"intents": intents} if "intents" in _properties(schema) else intents[0])

    def _worker(self, schema: dict) -> tuple[str, dict] | None:
        if self.commands_sent >= len(self.plan["commands"]):
            return None
        command = self.plan["commands"][self.commands_sent]
        self.commands_sent += 1
        return WORKER_TOOL, self._bash_arguments(schema, command)

    def _bash_arguments(self, schema: dict, command: str) -> dict:
        """도구 스키마에 있는 칸만 보낸다(E② Bash는 모르는 칸을 입력 오류로 거절한다)."""
        properties = _properties(schema)
        arguments = {"command": command}
        if "description" in properties:
            arguments["description"] = "scripted"
        if "timeout_ms" in properties:
            arguments["timeout_ms"] = self.plan["timeout_ms"]
        return arguments


def completion(call: tuple[str, dict] | None, model: str) -> dict:
    if call is None:
        message: dict = {"role": "assistant", "content": DONE_TEXT}
    else:
        message = {"role": "assistant", "content": None, "tool_calls": [
            {"id": "call_scripted", "type": "function", "function": {"name": call[0], "arguments": json.dumps(call[1])}}]}
    return {"id": COMPLETION_ID, "object": "chat.completion", "model": model, "usage": USAGE,
            "choices": [{"index": 0, "finish_reason": "stop" if call is None else "tool_calls", "message": message}]}


def stream_chunks(call: tuple[str, dict] | None, model: str) -> list[dict]:
    reply = completion(call, model)["choices"][0]
    delta = dict(reply["message"])
    if call is not None:
        delta["tool_calls"] = [dict(delta["tool_calls"][0], index=0)]
    base = {"id": COMPLETION_ID, "object": "chat.completion.chunk", "model": model}
    return [dict(base, choices=[{"index": 0, "delta": delta, "finish_reason": None}]),
            dict(base, choices=[{"index": 0, "delta": {}, "finish_reason": reply["finish_reason"]}], usage=USAGE)]


def make_server(host: str, port: int, script: Script) -> ThreadingHTTPServer:
    model = script.plan["model"]

    class Handler(BaseHTTPRequestHandler):
        def log_message(self, *_args):
            return

        def _json(self, status: int, payload: dict) -> None:
            data = json.dumps(payload).encode()
            self.send_response(status)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)

        def do_GET(self):
            self._json(200, {"object": "list", "data": [{"id": model, "object": "model"}]})

        def do_POST(self):
            try:
                length = int(self.headers.get("Content-Length") or 0)
                if not 0 <= length <= MAX_REQUEST_BYTES:
                    raise ValueError
                body = json.loads(self.rfile.read(length) or b"{}")
                if not isinstance(body, dict):
                    raise ValueError
            except ValueError:
                self._json(400, {"error": {"message": "invalid request"}})
                return
            error = script.planner_error(body)
            if error is not None:
                self._json(error, {"error": {"message": "scripted provider error", "code": error}})
                return
            call = script.decide(body)
            if not body.get("stream"):
                self._json(200, completion(call, model))
                return
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream")
            self.end_headers()
            for chunk in stream_chunks(call, model):
                self.wfile.write(b"data: " + json.dumps(chunk).encode() + b"\n\n")
            self.wfile.write(b"data: [DONE]\n\n")
            self.wfile.flush()

    return ThreadingHTTPServer((host, port), Handler)


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="분리 배치 O 합성 모델(평가 overlay 전용)")
    parser.add_argument("--host", required=True)
    parser.add_argument("--port", required=True, type=int)
    parser.add_argument("--plan", required=True)
    parser.add_argument("--origin", required=True)
    args = parser.parse_args(argv)
    try:
        plan = load_plan(args.plan, args.origin)
    except PlanError as exc:
        print(str(exc), file=sys.stderr)
        return 2
    make_server(args.host, args.port, Script(plan, args.origin)).serve_forever()
    return 0


if __name__ == "__main__":
    sys.exit(main())
