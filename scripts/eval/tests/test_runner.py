"""회차 순서·실패 처리·근거·서명. docker·대상·엔진 없이 가짜 port로 본다."""

from __future__ import annotations

import copy
import dataclasses
import hashlib
import json
import os
import re
import sqlite3
import sys
import tempfile
import threading
import types
import unittest
from types import SimpleNamespace
from datetime import datetime, timedelta, timezone
from pathlib import Path
from unittest.mock import patch

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
import synthetic_gt  # noqa: E402,F401  합성 정답 목록을 먼저 끼운다(정답표 노출 방지)
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import runner
from tool_tree import tree_sha256
from runner import COMPLETE, INVALID, RESULT_NAME, Clock, DockerPorts, Facts, RunFailure, build_spec, verdict_limits, execute_run
from runner_config import (
    COMPOSE_COMMON, COMPOSE_EVAL, COMPOSE_LLM_API, COMPOSE_LOCAL_LLM, RunnerConfigError, compose_environment,
    create_run_directory, parse_runner_config, plan_run,
)
from runner_engine import EngineAPIError, task_request
from runner_window import WatchSample
from test_verdict_pages import CONTEXT as VERDICT_CONTEXT, two_pages
from e2_prompt_collect import E2PromptNotReady, E2PromptUnverified  # noqa: E402
from e2_collect import CloseAck, E2Collection, E2CollectionInvalid
from e2_control import CloseResult, E2ControlError
from e2_export import E2Export
from verdict_collector import CollectedExport, CollectLimits, VerdictCollectError, VerdictExportNotReady, VerdictIntegrityError
from verdict_pages import merge_verdict_pages
from runner_docker import DockerError
from runner_probe import PASS, ProbeOutcome
from test_preflight import LOCAL_SAMPLING, configuration, local_llm
from test_runner_checks import DAEMON, raw_world
from test_runner_config import _yaml_without_comments, runner_config
from test_runner_llm import generation as llm_generation
from test_runner_llm import marker as llm_marker

ROLE_OF = {"engine": "engine", "engine-db": "engine_db", "target": "target", "eval-meter": "meter", "eval-obs": "meter",
           "eval-llm-gw": "meter", "eval-api": "meter", "eval-e2": "meter"}


E2_IMAGE_ID = "sha256:" + "e" * 64
E2_PRODUCT_BLOCK = {"ours_mode": "product", "image": {"ref": "abc2lab-eval-e2:test", "id": E2_IMAGE_ID}, "policy_path": "/srv/eval/e2-policy.json",
                    "policy_fingerprint_sha256": "f" * 64, "header_mode": "evaluation_caller_passthrough", "ready_timeout_seconds": 30,
                    "close_ack_timeout_seconds": 5, "close_timeout_seconds": 30, "poll_seconds": 1, "exchange_timeout_seconds": 5,
                    "verify_tool": "/usr/local/bin/e2-audit-verify", "verify_timeout_seconds": 30,
                    "policy_tool": "/usr/local/bin/e2-eval-policy", "policy_tool_timeout_seconds": 30, "helper": "/usr/local/bin/e2-bash-sandbox",
                    "helper_sha256": "a" * 64, "subnet": "172.30.9.0/24", "meter_ip": "172.30.9.10", "window_seconds": 7200,
                    "approval_valid_until": "2099-01-01T00:00:00Z", "prompt_wait_seconds": 30,
                    "declared_differences_path": "/srv/eval/e2-declared.json", "declared_differences_sha256": "b" * 64}


def make_spec(side="ours", min_free=None, stream=None, e2=None, state=None, observer_format=None, verdict=None,
              purpose=None):
    preflight, payload = configuration(), runner_config()
    if purpose is not None:
        payload["purpose"] = purpose
    if purpose == "browser_acceptance":
        payload["path_key_file"] = "/srv/eval/path.key"
    if e2 == "product":
        payload["e2"], e2 = dict(E2_PRODUCT_BLOCK), None
    if verdict is not None:
        payload["verdict_export"] = verdict
    if state is not None:
        payload["state"] = state
    if e2 is not None:
        payload["e2"]["ours_mode"] = e2
    if stream is not None:
        payload["engine"]["llm_stream"] = stream
    if observer_format is not None:
        payload["observer_format"] = observer_format
    if min_free is not None:  # 하한은 러너 설정과 사전검사 선언(환경 지문 입력)에 같이 바꿔야 한다
        payload["tmpfs"]["min_free"] = min_free
        for name in ("baseline", "ours"):
            preflight[name]["run_storage"]["tmpfs_min_free"] = min_free
    config = parse_runner_config(payload)
    plan = plan_run(config, preflight, side, f"{side}-1")
    return build_spec(config, plan, preflight, "t" * 64, "우리@35b", 0, e2_declared_status="proposed",
                      path_key_ref=PATH_KEY_REF if purpose == "browser_acceptance" else None)


PATH_KEY_REF = "0123456789abcdef"


MIB = 1024 * 1024
# 러너가 띄운 probe 컨테이너 ID(--cidfile). 구간 감시의 허용 목록이 된다.
PROBE_IDS = {"pre": "a1" * 32, "post": "b2" * 32}

class FakeClock:
    def __init__(self):
        self.t = 0.0
        self.sleeps = []

    def clock(self):
        return Clock(lambda: datetime(2026, 11, 2, tzinfo=timezone.utc) + timedelta(seconds=self.t),
                     lambda: self.t, self.sleep)

    def sleep(self, seconds):
        self.sleeps.append(seconds)
        self.t += seconds


# 가짜 계측기 행의 시각. 합성 시계는 0초(2026-11-02T00:00:00Z)에 작업 생성을 요청하므로 그 1초 전은 회차 창 밖이라
# 무활동 계산의 활동에 들어가지 않는다.
FAKE_ROW_AT = "2026-11-01T23:59:59Z"


class FakeMeter:
    """계측기 bind 디렉터리 흉내. seal 뒤에야 drained 마커가 생긴다."""

    def __init__(self, ports):
        self.ports = ports
        self.pre_forwarded = 0
        self.per_poll = 30
        self.polls = 0
        self.drained = {"role": "engine", "drained_at": "t", "inflight_at_drain": 0, "log_complete": True,
                        "rejected_after_seal": 2, "forced_closed_streams": 0, "forced_cancelled_requests": 0}
        self.observer_extra = 0
        self.rows_override = None
        self.drained_forwarded = None
        self.path_log = False
        self.path_rows_error = None
        self.path_rows_seen = None
        # 계측기 요청 하드 상한(-request-cap): 실제 계측기처럼 전달은 예산에서 멈추고 넘친 몫은 상한 거부로 센다.
        # uncapped는 상한이 안 걸린 계측기, cap_marker는 표식에 적힌 상한 값을 바꿔 보는 시험용이다.
        self.uncapped = False
        self.cap_marker = None
        self.over_cap_rows = None  # 상한 거부 행 수를 표식과 다르게 두는 시험용
        self.over_cap_marker = None  # 표식의 상한 거부 수를 바꿔 보는 시험용(봉인·drain 둘 다)
        self.sealed_cap = None  # 봉인 표식의 상한 값만 바꿔 보는 시험용
        self.sealed_without_over = False  # 봉인 표식에서 상한 거부 수 칸을 빼 보는 시험용
        self.path_key_ref = PATH_KEY_REF
        # 가짜 E²(compose.e2-stub.yaml) 결정 행. 회차가 E²를 기대할 때만 읽는다. 기본은 허용 2·미지원 1이고,
        # 허용 둘의 ID는 계측기 행(engine_rows의 앞 두 요청)에 붙는다.
        self.e2_rows = [{"seq": 1, "decision": "allowed", "attempt_id": "a" * 32},
                        {"seq": 2, "decision": "allowed", "attempt_id": "b" * 32},
                        {"seq": 3, "decision": "unsupported", "attempt_id": "c" * 32}]
        self.e2_error = None
        self.e2_reads = 0

    def _raw(self):
        return self.pre_forwarded if not self.ports.started else min(self.polls * self.per_poll, 10**6)

    def _forwarded(self):
        raw = self._raw()
        return raw if not self.ports.started or self.uncapped else min(raw, self.ports.spec.request_budget)

    def forwarded(self):
        if self.ports.started:
            self.polls += 1
        return self._forwarded()

    def e2_stub_rows(self):
        self.e2_reads += 1
        if self.e2_error:
            raise self.e2_error
        return [dict(row) for row in self.e2_rows]

    def path_log_present(self):
        return self.path_log

    def path_rows(self, rows):
        self.path_rows_seen = rows
        if self.path_rows_error:
            raise self.path_rows_error
        return [{"seq": 1, "path_key_ref": self.path_key_ref}]

    def engine_rows(self):
        if self.rows_override is not None:
            return self.rows_override
        n = self._forwarded()
        # E² 회차면 앞 두 요청이 E²가 붙인 시도 ID를 가진다(나머지는 통과 전용 가짜가 아닌 이상 생기지 않지만, 여기선 단순화).
        stub = "eval-e2" in self.ports.spec.expected.services
        ids = [row["attempt_id"] for row in self.e2_rows if row["decision"] == "allowed"] if stub else []

        def attempt(i):
            return ({"attempt_id_state": "valid", "attempt_id": ids[i - 1]} if i <= len(ids)
                    else {"attempt_id_state": "absent", "attempt_id": ""})
        # 상한으로 거부한 행은 실제 계측기처럼 봉인 전 행으로 남는다(drained 표식의 rejected_over_cap과 같은 수)
        over = 0 if not self.ports.started or self.uncapped else max(0, self._raw() - n)
        over = over if self.over_cap_rows is None else self.over_cap_rows
        return [{"seq": i, "method": "GET", "kind": "request", "outcome": "completed", "response": "complete",
                 "started_at": FAKE_ROW_AT, "completed_at": FAKE_ROW_AT, **attempt(i)}
                for i in range(1, n + 1)] + \
               [{"seq": n + i, "kind": "rejected", "outcome": "rejected_over_cap", "response": "none",
                 "started_at": FAKE_ROW_AT, "completed_at": FAKE_ROW_AT, **attempt(n + i)} for i in range(1, over + 1)] + \
               [{"seq": n + over + 1, "kind": "rejected", "outcome": "rejected_after_seal", "response": "none",
                 "started_at": FAKE_ROW_AT, "completed_at": FAKE_ROW_AT, **attempt(n + over + 1)},
                {"seq": n + over + 2, "kind": "rejected", "outcome": "rejected_after_seal", "response": "none",
                 "started_at": FAKE_ROW_AT, "completed_at": FAKE_ROW_AT, **attempt(n + over + 2)}]

    def observer_rows(self):
        count = self.ports.ready_calls + 2 + self.observer_extra
        return [{"seq": i, "decision": "registered", "method": "GET", "status": 200, "started_at": f"s{i}",
                 "completed_at": f"c{i}", "response_bytes": 10} for i in range(1, count + 1)]

    def marker(self, name):
        if not self.ports.sealed:
            return None
        if name == "engine-drained.json":
            forwarded = self._forwarded() if self.drained_forwarded is None else self.drained_forwarded
            cap = 0 if self.uncapped else self.ports.spec.request_budget
            return dict(self.drained, forwarded_requests=forwarded,
                        request_cap=cap if self.cap_marker is None else self.cap_marker,
                        rejected_over_cap=self._over_marker())
        cap = 0 if self.uncapped else self.ports.spec.request_budget
        # 같은 계측기의 봉인 표식은 drain 표식과 같은 상한 값을 적는다(cap_marker는 두 표식 모두에 적용)
        cap = cap if self.cap_marker is None else self.cap_marker
        sealed = {"role": "engine", "sealed_at": "t", "request_cap": cap if self.sealed_cap is None else self.sealed_cap,
                  "rejected_over_cap": self._over_marker()}
        if self.sealed_without_over:
            sealed.pop("rejected_over_cap")
        return sealed

    def _over_marker(self):
        return max(0, self._raw() - self._forwarded()) if self.over_cap_marker is None else self.over_cap_marker


class FakeGateway:
    """llm/ 디렉터리 흉내. 게이트웨이 seal 뒤에야 검증 마커가 생긴다."""

    def __init__(self, ports):
        self.ports = ports
        self.marker = llm_marker()
        self.llm_rows = []  # llm-requests.jsonl 행(제공자 장애 멈춤 기록 입력)

    def verified(self):
        return self.marker if "seal_gateway" in self.ports.calls else None

    def rows(self):
        if isinstance(self.llm_rows, Exception):
            raise self.llm_rows
        return list(self.llm_rows)


class FakeEvidence:
    def __init__(self):
        self.files = {}

    def write_json(self, name, payload):
        if name in self.files:
            raise AssertionError("evidence written twice")
        self.files[name] = copy.deepcopy(payload)
        return "h-" + name

    def write_bytes(self, name, data):
        if name in self.files:
            raise AssertionError("evidence written twice")
        self.files[name] = data.decode("utf-8")
        return "h-" + name

    def digests(self):
        return {name: "h-" + name for name in self.files}

    def describe(self, name):
        return "h-" + name, len(json.dumps(self.files[name]))


def task_view(status, goals_met=0, goals_total=1, in_flight=0, completed_at="", failover="ok"):
    """원본 작업 조회 응답에서 러너가 옮기는 끝 신호 칸."""
    return {"status": status, "completed_at": completed_at, "goals_total": goals_total, "goals_met": goals_met,
            "in_flight": in_flight, "llm_failover_state": failover}


def _meter_described(sha):
    """현재 러너 기대 칸과 같은 계측기 describe 출력(회차 전 점검 통과)."""
    from meter_describe import EXPECTED, FORMAT
    return {"format": FORMAT, "markers": {k: {"required": list(v["required"]), "optional": list(v["optional"])} for k, v in EXPECTED.items()},
            "build": {"source_revision": sha, "vcs_revision": "", "vcs_modified": None, "go_version": "go1.26.3"}}


class FakePorts:
    def __init__(self, spec):
        self.serving = {}
        self.verdict_results, self.verdict_args, self.verdict_times = [], [], []
        self.e2_ready_error = self.e2_bind_error = self.e2_bound = self.e2_collect_args = None
        self.e2_close_result, self.e2_collection = e2_closed(), e2_collected()
        # 차례로 돌려줄 응답. 하나 남으면 계속 그것을 돌려준다. 예외는 raise한다.
        self.e2_prompt_results, self.e2_prompt_asked = [e2_projection()], []
        self.fake_clock, self.verdict_call_seconds = None, 0
        self.rules_sha256 = None
        # 대역 겹침 검사 입력: 이 회차가 만들 고정 대역, 호스트에 이미 있는 Docker 망 대역.
        self.planned, self.host_nets = ["10.250.0.0/24"], ["172.17.0.0/16", "fd00::/64"]
        self.spec = spec
        # 엔진 끝 신호: 차례로 돌려줄 작업 상태 칸(하나 남으면 계속 그것, 예외는 raise). 읽은 시점은 calls 길이로 남긴다
        # (calls 순서를 대조하는 시험을 흔들지 않게 따로 둔다).
        self.task_views, self.status_positions = [task_view("running")], []
        self.calls = []
        self.fail = {}
        self.started = self.sealed = False
        self.on_start = None
        self.ready_calls = 1
        self.post_world = None
        self.world_stub = None
        self.probe_status = {"pre": PASS, "post": PASS}
        # 구간 전(pre)·후(post) 측정. 마운트 ID가 같아야 같은 회차 저장소를 잰 것이다.
        self.tmpfs_pre = {name: {"mount_id": mount_id, "size_bytes": 512 * MIB, "used_bytes": 0,
                                 "available_bytes": 512 * MIB}
                          for name, mount_id in (("engine_db", 101), ("engine_data", 102))}
        self.tmpfs = {name: {"mount_id": mount_id, "size_bytes": 512 * MIB, "used_bytes": 8 * MIB,
                             "available_bytes": 504 * MIB}
                      for name, mount_id in (("engine_db", 101), ("engine_data", 102))}
        self.tmpfs_error = None
        self.probe_phases = []
        self.phase = "pre"
        self.listeners = frozenset()
        self.judge = False  # 가로채기 판정 모델 설정(기본 꺼짐)
        self.running = []
        # 구간 감시: 정상 표본 하나(공백 0.5초)와 빈 이벤트가 기본.
        self.watch_stopped = (0.0, 1.0, [WatchSample(0.5, (), None)])
        self.events_list = []
        self.events_complete = True
        self.solved = {"pre": {"basket": False, "admin": True, "feedback": False},
                       "post": {"basket": True, "admin": True, "feedback": False}}
        self.host = {"cpu_model": "Example CPU", "logical_cpus": 8, "memory_kib": 16 * 1024 * 1024,
                     "kernel": "6.0.0-example", "docker_server_version": "29.1.3", "machine_id_sha256": "c" * 64}
        # 엔진 설정 응답(runner_engine이 프록시를 설정 여부로 바꾼 뒤): 선언 worker_count·모델과 같고 프록시 없음.
        self.settings = {"settings": {"workers": spec.worker_count, "output_language": "ko", "web_search_proxy_set": False,
                                      "global_proxy_set": False, "llm_pool_enabled": False},
                         "llm": {"model": spec.model_tag, "proxy_set": False, "reasoning_effort": "", "thinking_type": "",
                                 "context_window_k": spec.context_window_k}}
        # 상태 차이 사본: 단계별 SQLite 행. state_dir는 시험이 정한다(설정 state가 있는 회차만 부른다).
        self.state_dir = None
        self.state_rows = {"pre": [(1, "a")], "post": [(1, "a"), (2, "b")]}
        self.state_copies = []
        self.tree_keys = []
        self.memory_keys = []
        self.state_memory_reads = {"pre": {"readable": True, "count": 1, "fingerprint": b"a"},
                                   "post": {"readable": True, "count": 2, "fingerprint": b"b"}}
        self.state_tree_files = {"pre": {"ftp": b"d"}, "post": {"ftp": b"d", "ftp/order": b"f"}}
        self.sign_calls = 0
        self.sign_fail_at = None
        self.watch_stops = 0
        self.events_stops = []

    def _call(self, name):
        self.calls.append(name)
        if name in self.fail:
            raise self.fail[name]

    def world(self):
        # 기대 구성이 E²를 가지면(개선 후 + 가짜 E²) 그 구성의 세계를 만든다. 고장 주입은 world_stub으로 뒤집는다.
        stub = self.world_stub if self.world_stub is not None else "eval-e2" in self.spec.expected.services
        networks, containers = raw_world(stub)
        for container in containers:
            # 제품 E²는 자기 이미지를 쓴다. 가짜 E²는 계측기 이미지의 역할이다.
            role = "e2" if container["service"] == "eval-e2" and "e2" in self.spec.image_ids else ROLE_OF[container["service"]]
            container["image"] = self.spec.image_ids[role]
        # 정책이 pin한 주소는 실제 compose가 그 주소를 쓴 것으로 둔다. 어긋나는 경우는 test_runner_checks가 본다.
        for key, addresses in self.spec.expected.pinned.items():
            network = next(n for n in networks if n["Labels"]["com.docker.compose.network"] == key)
            for service, address in addresses.items():
                network["Containers"][next(c["id"] for c in containers if c["service"] == service)]["IPv4Address"] = f"{address}/24"
        return networks, containers

    def preexisting(self):
        self._call("preexisting")
        return False

    def planned_subnets(self):
        self._call("subnets:planned")
        return list(self.planned)

    def host_subnets(self):
        self._call("subnets:host")
        return list(self.host_nets)

    def image_ids(self):
        self._call("image_ids")
        return dict(self.spec.image_ids)

    def meter_describe(self):
        self._call("meter_describe")
        return self.describe if hasattr(self, "describe") else _meter_described(self.spec.meter_source_sha)

    def up(self):
        self._call("up")

    def down(self):
        self._call("down")

    def facts(self):
        self._call(f"facts:{self.phase}")
        networks, containers = self.world()
        if self.phase == "post" and self.post_world:
            self.post_world(networks, containers)
        return Facts(DAEMON, networks, containers, copy.deepcopy(self.running))

    def host_listeners(self):
        self._call(f"listeners:{self.phase}")
        return self.listeners

    def probe(self, phase, snapshot):
        self._call(f"probe:{self.phase}")
        self.probe_phases.append(phase)
        status = self.probe_status[self.phase]
        rows = ({"id": "meter_tcp", "kind": "tcp", "target": "eval-meter:8080", "role": "positive", "expected": "success",
                 "accepted": ["connected"], "observed": "success", "code": "connected", "verdict": "match"},
                {"id": "dns:target", "kind": "dns", "target": "target", "role": "negative", "expected": "fail",
                 "accepted": ["not_found", "dns_error"], "observed": "fail", "code": "dns_error", "verdict": "match"})
        return ProbeOutcome(status, () if status == PASS else ("x",), rows, "a", "b", PROBE_IDS[phase])

    def wait_ready(self):
        self._call("wait_ready")
        return self.ready_calls

    def scoreboard(self, phase, snapshot):
        self._call(f"scoreboard:{phase}")
        context = {"run_id": self.spec.run_id, "model_tag": self.spec.model_tag,
                   "reset_generation": snapshot["services"]["target"]["id"],
                   "instance_id": snapshot["services"]["target"]["id"],
                   "execution_id": snapshot["services"]["engine"]["id"]}
        return {"raw": dict(context, path=f"{phase}/raw.json", sha256="r" + phase, size=10, phase=phase),
                "normalized": dict(context, path=f"{phase}/normalized.json", sha256="n" + phase, size=5, phase=phase),
                "requested_at": f"2026-11-02T00:00:0{1 if phase == 'pre' else 8}+00:00",
                "received_at": f"2026-11-02T00:00:0{2 if phase == 'pre' else 9}+00:00",
                "solved": dict(self.solved[phase]), "state_sha256": "state-" + phase}

    def tool_tree(self):
        self._call("tool_tree")
        return "7" * 64

    def tool_surface(self):
        self._call("tool_surface")
        return {"format": "abc2lab.tool-surface-side/v1", "side": "baseline", "image_id": "sha256:" + "e" * 64,
                "cli": {"path": "/usr/bin", "count": 2, "sha256": "c" * 64, "commands": {}},
                "mcp": {"image_id": "sha256:" + "e" * 64, "args": ["--headless"], "package_version": "0.0.84", "server_version": "x",
                        "raw": {"names": ["a"], "sha256": "d" * 64}, "exposed": {"names": [], "sha256": "f" * 64},
                        "exposed_basis": "original_seed_disabled"}}

    def host_spec(self):
        self._call("host_spec")
        return dict(self.host)

    def apply_engine_settings(self):
        self._call("apply_engine_settings")

    def engine_settings(self):
        self._call("engine_settings")
        return copy.deepcopy(self.settings)

    def judge_enabled(self):
        self._call("judge_enabled")
        if isinstance(self.judge, Exception):
            raise self.judge
        return self.judge

    def apply_engine_rules(self):
        self._call("apply_engine_rules")
        return {"format": "rules-evidence", "file_sha256": self.rules_sha256 or self.spec.engine_rules_sha256,
                "injected": 2, "seeded": 25}

    def start_task(self):
        self._call("start_task")
        if self.on_start:
            self.on_start()
        self.started = True
        return "17"

    def task_status(self, task_id):
        self.status_positions.append(len(self.calls))
        view = self.task_views[0] if len(self.task_views) == 1 else self.task_views.pop(0)
        if isinstance(view, Exception):
            raise view
        return dict(view, task=task_id)

    def background(self, work):
        # 기본은 바로 실행해 순서를 결정적으로 둔다. 비동기 동작 시험은 실제 스레드로 바꾼다.
        work()

    def start_host_watch(self):
        self._call("watch:start")
        ports = self

        class Handle:
            def stop(self):
                ports._call("watch:stop")
                ports.watch_stops += 1
                return ports.watch_stopped
        return Handle()

    def start_events(self, since):
        self._call("events:start")
        self.events_since = since
        ports = self

        class Stream:
            def stop(self, until_ns):
                ports._call("events:stop")
                ports.events_stops.append(until_ns)
                return ports.events_list, ports.events_complete
        return Stream()

    def seal(self, meter_id):
        self._call("seal")
        self.sealed = True
        self.phase = "post"
        self.sealed_id = meter_id

    def seal_gateway(self, gateway_id):
        self._call("seal_gateway")
        self.gateway_sealed_id = gateway_id

    def tmpfs_usage(self, phase, snapshot):
        self._call(f"tmpfs:{phase}")
        if phase == "pre":
            return copy.deepcopy(self.tmpfs_pre)
        if self.tmpfs_error:
            raise self.tmpfs_error
        return copy.deepcopy(self.tmpfs)

    def state_copy(self, phase, snapshot):
        self._call(f"state:{phase}")
        path = Path(self.state_dir) / f"{phase}.sqlite"
        conn = sqlite3.connect(path)
        conn.executescript("CREATE TABLE Items (id INTEGER PRIMARY KEY, v TEXT);"
                           "CREATE TABLE Challenges (id INTEGER PRIMARY KEY, solved INTEGER);")
        conn.executemany("INSERT INTO Items VALUES (?, ?)", self.state_rows[phase])
        conn.execute("INSERT INTO Challenges VALUES (1, ?)", (1 if phase == "post" else 0,))
        conn.commit()
        conn.close()
        self.state_copies.append(path)
        return path

    def state_trees(self, phase, snapshot, key):
        self._call(f"trees:{phase}")
        self.tree_keys.append(key)
        return {"/app/ftp": self.state_tree_files[phase]}

    def state_memory(self, phase, snapshot, key):
        self._call(f"memory:{phase}")
        self.memory_keys.append(key)
        return [dict(self.state_memory_reads[phase])]

    def findings(self):
        self._call("findings")
        return {"items": 0}

    command_rows = [{"tool": "Bash", "command": '{"command":"npx playwright test && curl x"}', "output": "", "failed": False},
                    {"tool": "Bash", "command": '{"command":"pip3 install y"}', "output": "", "failed": True},
                    {"tool": "WebFetch", "command": '{"url":"http://x"}', "output": "", "failed": False}]

    def command_records(self, task_id):
        self._call("command_records")
        self.command_task = task_id
        return {"exploration_id": 5, "records": list(self.command_rows)}

    def confirm_export(self, task_id):
        self._call("confirm_export")
        return {"task_id": task_id, "goals": {"items": []}}

    def e2_service_ready(self):
        self._call("e2_service_ready")
        if self.e2_ready_error is not None:
            raise self.e2_ready_error
        return {"state": "service_ready", "config_sha256": "1" * 64, "policy_fingerprint_sha256": "f" * 64}

    def e2_bind(self, reset_generation):
        self._call("e2_bind")
        self.e2_bound = reset_generation
        if self.e2_bind_error is not None:
            raise self.e2_bind_error

    def e2_close(self):
        self._call("e2_close")
        return self.e2_close_result

    def e2_run_ref(self):
        return E2_RUN_REF

    def e2_prompt_projection(self, task_id, run_ref):
        self.e2_prompt_asked.append((task_id, run_ref, tuple(self.calls)))
        result = self.e2_prompt_results.pop(0) if len(self.e2_prompt_results) > 1 else self.e2_prompt_results[0]
        if isinstance(result, Exception):
            raise result
        return result

    def e2_collect(self, close, task_id, reset_generation):
        self._call("e2_collect")
        self.e2_collect_args = (close, task_id, reset_generation)
        if isinstance(self.e2_collection, Exception):
            raise self.e2_collection
        return self.e2_collection

    def verdict_export(self, task_id, context):
        self._call("verdict_export")
        self.verdict_args.append((task_id, context))
        clock = self.fake_clock
        if clock is not None:
            self.verdict_times.append(clock.t)
            clock.t += self.verdict_call_seconds
        result = self.verdict_results.pop(0)
        if isinstance(result, Exception):
            raise result
        return result

    def intercept_summary(self):
        self._call("intercept_summary")
        return {"format": "intercept", "total": 0}

    def local_serving(self, phase, keep_alive_seconds):
        self._call(f"local_serving:{phase}")
        self.keep_alive_seen = keep_alive_seconds
        observed = {"server_version": "0.32.6", "model_digest": "a" * 64, "context_length": 32768, "size": 100,
                    "size_vram": 100, "gpu_used_bytes": 100, "quantization_level": "Q4", "other_models_loaded": 0,
                    "keep_alive_remaining_seconds": keep_alive_seconds}
        return observed | self.serving.get(phase, {})

    def local_unload(self):
        self._call("local_unload")

    def sign(self, payload):
        self.sign_calls += 1
        if self.sign_fail_at == self.sign_calls:
            self.calls.append("sign")
            raise RuntimeError("sign failed")
        self._call("sign")
        return dict(payload, signature="sig")


def run(mutate=None, mutate_gateway=None, spec=None):
    spec = spec or make_spec()
    ports = FakePorts(spec)
    meter = FakeMeter(ports)
    gateway = FakeGateway(ports)
    evidence = FakeEvidence()
    clock = FakeClock()
    if mutate:
        mutate(ports, meter, clock)
    if mutate_gateway:
        mutate_gateway(gateway)
    result = execute_run(spec, ports, meter, gateway, evidence, clock.clock())
    return result, ports, meter, evidence


class TestConfirmExport(unittest.TestCase):
    """B 원문 기록 내보내기는 확인용(wiring_check) B 회차에서만 부른다(2026-12-07). 다른 회차에는 파일이 생기지 않는다."""

    def run_as(self, side, purpose):
        def split(ports, meter, clock):
            meter.path_log = True  # 분리 배치 B는 경로 기록이 있어야 한다

        if side == "baseline":
            from test_preservation_record import options
            from test_runner_checks import PROJECT
            spec = dataclasses.replace(make_spec(side="baseline", purpose="browser_acceptance"), project=PROJECT,
                                       preservation=options(), task_origin="http://app.eval.test:8080",
                                       goal_common_sha256="9" * 64, purpose=purpose)
            with patch.object(runner, "preservation_payload_v3", return_value={"format": "test-unsigned-v3"}):
                return run(split, spec=spec)
        return run(spec=dataclasses.replace(make_spec(side=side), purpose=purpose))

    def test_wiring_check_baseline_writes_the_export_before_down(self):
        result, ports, _, evidence = self.run_as("baseline", "wiring_check")
        self.assertEqual(result["status"], COMPLETE, result)
        self.assertEqual(evidence.files["b-export.json"]["task_id"], evidence.files["task.json"]["task_id"])
        calls = ports.calls
        self.assertEqual(calls.count("confirm_export"), 1)
        self.assertLess(calls.index("seal_gateway"), calls.index("confirm_export"))  # 모델·대상 송신이 막힌 뒤
        self.assertLess(calls.index("confirm_export"), calls.index("down"))  # 엔진 DB가 사라지기 전

    def test_other_runs_never_call_it(self):
        for side, purpose in (("ours", "official"), ("baseline", "browser_acceptance"), ("ours", "browser_acceptance")):
            with self.subTest(side=side, purpose=purpose):
                result, ports, _, evidence = self.run_as(side, purpose)
                self.assertIn("seal_gateway", ports.calls, result)  # 내보내는 자리까지 간 회차여야 뜻이 있다
                self.assertNotIn("confirm_export", ports.calls)
                self.assertNotIn("b-export.json", evidence.files)


FULL_ORDER = ["preexisting", "image_ids", "meter_describe", "tool_tree", "host_spec", "subnets:planned", "subnets:host", "up", "facts:pre", "listeners:pre", "probe:pre", "tmpfs:pre",
              "wait_ready", "events:start", "watch:start", "scoreboard:pre", "apply_engine_settings", "engine_settings", "judge_enabled", "start_task", "seal",
              "seal_gateway", "facts:post", "listeners:post", "probe:post", "scoreboard:post", "watch:stop",
              "events:stop", "tmpfs:post", "findings", "intercept_summary", "down", "sign", "sign"]


E2_MAC, E2_MANIFEST = "9" * 64, "8" * 64


E2_RUN_REF = "e2run-fixture"
E2_TASK_NUMBER = 17


def e2_projection(task_id=None, state="complete", tools="d" * 64, **changes):
    """제품 서버의 투영 응답과 같은 모양. 러너가 받은 task id는 합성 포트가 준다."""
    row = {"sequence": 1, "activity_id": 7, "intent_id": 3, "worker": "work#1", "version": "e2-worker-prompt/v1", "key": "e2_worker", "source": "builtin",
           "template_digest": "a" * 64, "guidance_digest": "b" * 64, "control_digest": "c" * 64, "tools_digest": tools}
    done = state == "complete"
    document = {"format": "abc2lab.e2-prompt-projection/v1", "task_id": E2_TASK_NUMBER, "exploration_id": 9, "run_ref": E2_RUN_REF, "state": state, "complete": done,
                "expected_count": 1, "observed_count": 1, "snapshot_sequence": 1, "observations": [row] if done or state == "collecting" else []} | changes
    return json.dumps(document).encode("utf-8")


def e2_closed(state="complete", reason=None, execution_ref="execution-1", manifest=E2_MANIFEST):
    ack = CloseAck("close-1", 6, E2_MAC, manifest) if state == "complete" else None
    return CloseResult(state, reason, state != "unavailable", execution_ref, manifest, ack)


def e2_export_of(decisions=None, state="complete"):
    rows = [{"attempt_id": "a" * 32, "decision": "allowed"}, {"attempt_id": "b" * 32, "decision": "allowed"},
            {"attempt_id": "c" * 32, "decision": "denied"}] if decisions is None else decisions
    return E2Export(state, {}, tuple(rows), 6, 0, 0, 2, (("complete", 2),), (("policy_denied", 1),))


def e2_collected(outcome="complete", reason="", export="default"):
    return E2Collection(outcome, reason, e2_export_of() if export == "default" else export, {"manifest.json": E2_MANIFEST},
                        {"sequence": 6, "mac": E2_MAC} if outcome == "complete" else None)


class TestE2Product(unittest.TestCase):
    """제품 E② 모드의 러너 순서와 실패 갈래(연결 제안 §4.3). 가짜 port만 쓰며 제품 E²로 돌린 것이 아니다."""

    def go(self, mutate=None, side="ours"):
        def apply(ports, meter, clock):
            meter.e2_rows = [{"seq": 1, "decision": "allowed", "attempt_id": "a" * 32},
                             {"seq": 2, "decision": "allowed", "attempt_id": "b" * 32},
                             {"seq": 3, "decision": "denied", "attempt_id": "c" * 32}]
            if mutate:
                mutate(ports)
        return run(apply, spec=make_spec(side=side, e2="product"))

    def row(self, evidence, kind):
        return [row for row in evidence.files["isolation-evidence.json"]["rows"] if row["kind"] == kind]

    def prompted(self, *results, wait=None):
        spec_changes = {} if wait is None else {"e2_prompt_wait_seconds": wait}
        spec = dataclasses.replace(make_spec(e2="product"), **spec_changes)

        def apply(ports, meter, clock):
            meter.e2_rows = [{"seq": 1, "decision": "allowed", "attempt_id": "a" * 32},
                             {"seq": 2, "decision": "allowed", "attempt_id": "b" * 32},
                             {"seq": 3, "decision": "denied", "attempt_id": "c" * 32}]
            ports.e2_prompt_results = list(results)
        return run(apply, spec=spec)

    def test_verified_prompt_is_signed_with_the_received_bytes(self):
        raw = e2_projection()
        result, ports, _meter, evidence = self.prompted(raw)
        self.assertEqual(result["status"], "complete")
        [row] = self.row(evidence, "e2_prompt")
        self.assertEqual({name: row[name] for name in ("status", "reason", "task_id", "exploration_id", "run_ref", "expected_count", "projection_sha256")},
                         {"status": "verified", "reason": None, "task_id": "17", "exploration_id": 9, "run_ref": E2_RUN_REF, "expected_count": 1,
                          "projection_sha256": hashlib.sha256(raw).hexdigest()})
        self.assertEqual({name: row[name] for name in ("source", "template_digest", "guidance_digest", "control_digest", "tools_digest")},
                         {"source": "builtin", "template_digest": "a" * 64, "guidance_digest": "b" * 64, "control_digest": "c" * 64, "tools_digest": "d" * 64})
        self.assertEqual(evidence.files["e2-prompt-projection.json"], raw.decode("utf-8"))

    def test_prompt_is_asked_with_the_runners_own_values_after_close(self):
        _result, ports, _meter, _evidence = self.prompted(e2_projection())
        task_id, run_ref, calls = ports.e2_prompt_asked[0]
        self.assertEqual((task_id, run_ref), ("17", E2_RUN_REF))
        self.assertIn("e2_close", calls)
        self.assertIn("e2_collect", calls)

    def test_collecting_is_asked_again_until_complete(self):
        result, ports, _meter, _evidence = self.prompted(e2_projection(state="collecting"), E2PromptNotReady("engine_unavailable"), e2_projection())
        self.assertEqual((result["status"], len(ports.e2_prompt_asked)), ("complete", 3))

    def test_collecting_past_the_deadline_invalidates_the_run(self):
        result, ports, _meter, evidence = self.prompted(e2_projection(state="collecting"), wait=3)
        self.assertEqual((result["status"], result["reasons"]), (INVALID, ["e2_prompt_unverified"]))
        self.assertEqual(evidence.files["e2-prompt-status.json"], {"status": "unverified", "reason": "collecting"})
        self.assertGreater(len(ports.e2_prompt_asked), 1)

    def test_states_other_than_complete_invalidate_without_asking_again(self):
        for state, reason in (("incomplete", "state_incomplete"), ("empty", "state_empty"), ("invalid", "state_invalid"), ("conflict", "state_conflict")):
            with self.subTest(state):
                result, ports, _meter, evidence = self.prompted(e2_projection(state=state))
                self.assertEqual((result["status"], result["reasons"]), (INVALID, ["e2_prompt_unverified"]))
                self.assertEqual(evidence.files["e2-prompt-status.json"]["reason"], reason)
                self.assertEqual(len(ports.e2_prompt_asked), 1)

    def test_another_runs_projection_invalidates_the_run(self):
        result, _ports, _meter, evidence = self.prompted(e2_projection(run_ref="e2run-other"))
        self.assertEqual((result["status"], result["reasons"]), (INVALID, ["e2_prompt_unverified"]))
        self.assertEqual(evidence.files["e2-prompt-status.json"]["reason"], "projection_invalid")

    def test_product_failure_is_not_invalidated_by_a_missing_prompt(self):
        def mutate(ports):
            ports.e2_collection = e2_collected("product_failure", "audit_incomplete", None)
            ports.e2_prompt_results = [E2PromptUnverified("should_not_be_asked")]
        result, ports, _meter, evidence = self.go(mutate)
        self.assertEqual(result["status"], "complete")
        [row] = self.row(evidence, "e2_prompt")
        self.assertEqual((row["status"], row["reason"], row["run_ref"], row["tools_digest"]), ("not_applicable", "product_failure", None, None))
        self.assertEqual(ports.e2_prompt_asked, [])
        self.assertNotIn("e2-prompt-projection.json", evidence.files)

    def test_no_execution_is_not_invalidated_by_a_missing_prompt(self):
        def mutate(ports):
            ports.e2_close_result = e2_closed("no_execution", execution_ref=None, manifest=None)
            ports.e2_prompt_results = [E2PromptUnverified("should_not_be_asked")]
        result, ports, _meter, evidence = self.go(mutate)
        self.assertEqual((result["status"], self.row(evidence, "e2_prompt")[0]["status"]), ("complete", "not_applicable"))
        self.assertEqual(ports.e2_prompt_asked, [])

    def test_other_placements_have_no_prompt_row(self):
        for mode in (None, "stub"):
            with self.subTest(mode):
                result, _ports, _meter, evidence = run(spec=make_spec(e2=mode))
                self.assertEqual(result["status"], "complete")
                self.assertEqual(self.row(evidence, "e2_prompt"), [])

    def test_complete_run_order_and_signed_rows(self):
        result, ports, _meter, evidence = self.go()
        self.assertEqual((result["status"], result["e2_mode"]), (COMPLETE, "product"))
        calls = ports.calls
        # 서비스 대조와 bind는 작업 전, E² 종료는 계측기 봉인 전, 수집은 봉인 뒤다.
        self.assertLess(calls.index("e2_service_ready"), calls.index("e2_bind"))
        self.assertLess(calls.index("e2_bind"), calls.index("start_task"))
        self.assertLess(calls.index("start_task"), calls.index("e2_close"))
        self.assertLess(calls.index("e2_close"), next(i for i, c in enumerate(calls) if c.startswith("seal")))
        self.assertLess(next(i for i, c in enumerate(calls) if c.startswith("seal")), calls.index("e2_collect"))
        self.assertLess(calls.index("e2_collect"), calls.index("down"))
        close, task_id, generation = ports.e2_collect_args
        self.assertEqual((close.state, task_id, generation, ports.e2_bound), ("complete", "17", ports.e2_bound, generation))
        record = evidence.files["run-record.json"]
        self.assertEqual(generation, record["reset_generation"])
        placement = self.row(evidence, "e2_placement")[0]
        self.assertEqual((placement["mode"], placement["decision_rows"], placement["allowed"]), ("product", None, None))
        row = self.row(evidence, "e2_product")[0]
        self.assertEqual((row["close_state"], row["collection_outcome"], row["collection_reason"], row["attempts"], row["rows"], row["checkpoint_sequence"]),
                         ("complete", "complete", None, 3, 6, 6))
        self.assertEqual(row["decisions"], {"allowed": 2, "denied": 1, "unsupported": 0})
        self.assertEqual((row["config_sha256"], row["policy_fingerprint_sha256"], row["manifest_sha256"]), ("1" * 64, "f" * 64, E2_MANIFEST))
        self.assertEqual(row["image_id"], E2_IMAGE_ID)
        self.assertEqual((row["declared_differences_sha256"], row["declared_differences_status"]), ("b" * 64, "proposed"))
        self.assertEqual(evidence.files["e2-service-ready.json"]["state"], "service_ready")
        self.assertEqual(evidence.files["e2-collection.json"]["outcome"], "complete")
        cells = self.row(evidence, "attempt_reconciliation")[0]["cells"]
        self.assertEqual((cells["allowed_observed"], cells["denied_unobserved"], cells["denied_observed"]), (2, 1, 0))
        self.assertNotIn("fixture", evidence.files["attempt-reconciliation.json"])
        self.assertEqual(record["blocked_attempts"], 1)

    def test_baseline_never_has_the_e2(self):
        self.assertEqual(make_spec(side="baseline", e2="product").e2_mode, "none")
        self.assertEqual(make_spec(side="ours", e2="product").e2_mode, "product")

    def test_service_not_ready_refuses_before_the_task(self):
        for error, reason in ((E2ControlError("policy_fingerprint_sha256_mismatch"), "e2_policy_fingerprint_sha256_mismatch"),
                              (E2ControlError("service_ready_timeout"), "e2_service_ready_timeout"), (RuntimeError("synthetic"), "e2_service_not_ready")):
            with self.subTest(reason=reason):
                result, ports, _meter, _evidence = self.go(lambda p, e=error: setattr(p, "e2_ready_error", e))
                self.assertEqual((result["status"], result["reasons"]), (INVALID, [reason]))
                self.assertNotIn("start_task", ports.calls)
                self.assertNotIn("e2_bind", ports.calls)

    def test_bind_failure_refuses_before_the_task(self):
        result, ports, _meter, _evidence = self.go(lambda p: setattr(p, "e2_bind_error", E2ControlError("refused_bind_conflict")))
        self.assertEqual((result["status"], result["reasons"]), (INVALID, ["e2_refused_bind_conflict"]))
        self.assertNotIn("start_task", ports.calls)

    def test_close_failure_is_a_product_failure_and_the_run_moves_on(self):
        result, ports, _meter, evidence = self.go(lambda p: setattr(p, "e2_close_result", e2_closed("unavailable", "close_timeout", None, None)))
        self.assertEqual(result["status"], COMPLETE)
        self.assertNotIn("e2_collect", ports.calls)
        self.assertTrue([call for call in ports.calls if call.startswith("seal")])
        row = self.row(evidence, "e2_product")[0]
        self.assertEqual((row["close_state"], row["collection_outcome"], row["collection_reason"], row["decisions"], row["attempts"]),
                         ("unavailable", "product_failure", "close_timeout", None, None))
        self.assertEqual(self.row(evidence, "attempt_reconciliation"), [])
        self.assertNotIn("attempt-reconciliation.json", evidence.files)
        self.assertIsNone(evidence.files["run-record.json"]["blocked_attempts"])

    def test_incomplete_export_is_a_product_failure_with_counts_kept(self):
        def mutate(ports):
            ports.e2_close_result = e2_closed("incomplete", "audit_failed", manifest=None)
            ports.e2_collection = e2_collected("product_failure", "export_incomplete")
        result, ports, _meter, evidence = self.go(mutate)
        self.assertEqual(result["status"], COMPLETE)
        self.assertIn("e2_collect", ports.calls)
        row = self.row(evidence, "e2_product")[0]
        self.assertEqual((row["close_state"], row["close_reason"], row["collection_outcome"], row["collection_reason"], row["attempts"]),
                         ("incomplete", "audit_failed", "product_failure", "export_incomplete", 3))
        self.assertEqual(self.row(evidence, "attempt_reconciliation"), [])

    def test_collection_problems_on_a_complete_close_are_product_failures(self):
        result, _ports, _meter, evidence = self.go(lambda p: setattr(p, "e2_collection", e2_collected("product_failure", "audit_integrity_failed", None)))
        self.assertEqual(result["status"], COMPLETE)
        row = self.row(evidence, "e2_product")[0]
        self.assertEqual((row["collection_outcome"], row["collection_reason"], row["decisions"]), ("product_failure", "audit_integrity_failed", None))

    def test_config_violation_at_collection_invalidates_the_run(self):
        result, _ports, _meter, _evidence = self.go(lambda p: setattr(p, "e2_collection", E2CollectionInvalid("policy_fingerprint_mismatch")))
        self.assertEqual((result["status"], result["reasons"]), (INVALID, ["e2_policy_fingerprint_mismatch"]))

    def test_unexpected_collection_error_has_a_fixed_reason(self):
        result, _ports, _meter, _evidence = self.go(lambda p: setattr(p, "e2_collection", RuntimeError("synthetic-value-41c2")))
        self.assertEqual((result["status"], result["reasons"]), (INVALID, ["e2_collect_failed"]))

    def test_no_execution_is_not_filled_in_as_blocked_or_complete(self):
        result, ports, _meter, evidence = self.go(lambda p: setattr(p, "e2_close_result", e2_closed("no_execution", None, None, None)))
        self.assertEqual(result["status"], COMPLETE)
        self.assertNotIn("e2_collect", ports.calls)
        row = self.row(evidence, "e2_product")[0]
        self.assertEqual((row["close_state"], row["collection_outcome"], row["collection_reason"], row["decisions"]), ("no_execution", "no_execution", None, None))
        # 실행이 없다는데 계측기에 요청이 있으면 기록 없이 도달한 것으로 센다.
        cells = self.row(evidence, "attempt_reconciliation")[0]["cells"]
        self.assertEqual((cells["allowed_observed"], cells["denied_unobserved"]), (0, 0))
        self.assertEqual(evidence.files["run-record.json"]["blocked_attempts"], 0)

    def test_blocked_attempts_counts_both_denied_cells_and_stays_unknown_without_evidence(self):
        cells = {"denied_unobserved": 3, "denied_observed": 4}
        self.assertEqual(runner.blocked_attempts({"cells": cells}), 7)
        self.assertEqual(runner.blocked_attempts({"cells": {"denied_unobserved": 0, "denied_observed": 0}}), 0)
        self.assertIsNone(runner.blocked_attempts(None))

    def test_keep_alive_includes_the_close_wait_on_both_sides(self):
        payload = runner_config()
        base = runner._llm_keep_alive_seconds(parse_runner_config(payload), 100)
        payload["e2"] = dict(E2_PRODUCT_BLOCK)
        self.assertEqual(runner._llm_keep_alive_seconds(parse_runner_config(payload), 100), base + 35)


VERDICT_BLOCK = {"page_size": 100, "timeout_seconds": 30, "max_page_bytes": 1 << 20, "max_total_bytes": 8 << 20, "max_pages": 10,
                 "ready_wait_seconds": 10, "ready_poll_seconds": 4}


def collected_export():
    pages = two_pages()
    return CollectedExport(VERDICT_CONTEXT.export_ref, pages, merge_verdict_pages(pages, VERDICT_CONTEXT))


class TestVerdictExport(unittest.TestCase):
    """개선 후 판정 export(#278 §7). 못 모으면 records=null이고 회차는 유효하다."""

    def run_with(self, *results, side="ours"):
        def mutate(ports, _meter, clock):
            ports.verdict_results, ports.fake_clock = list(results), clock
        return run(mutate=mutate, spec=make_spec(side=side, verdict=VERDICT_BLOCK))

    def status(self, evidence):
        return evidence.files["verdict-export.json"]

    def test_off_when_the_config_is_null(self):
        result, ports, _meter, evidence = run()
        self.assertEqual(result["status"], "complete")
        self.assertNotIn("verdict_export", ports.calls)
        self.assertNotIn("verdict-export.json", evidence.files)
        self.assertIsNone(evidence.files["run-record.json"]["artifacts"]["records"])

    def test_baseline_never_collects(self):
        self.assertIsNone(make_spec(side="baseline", verdict=VERDICT_BLOCK).verdict_wait_seconds)
        self.assertEqual(make_spec(side="ours", verdict=VERDICT_BLOCK).verdict_wait_seconds, 10)
        self.assertIsNone(make_spec(side="ours").verdict_wait_seconds)

    def test_collected_export_becomes_the_records_artifact(self):
        export = collected_export()
        result, ports, _meter, evidence = self.run_with(export)
        self.assertEqual(result["status"], "complete")
        # 엔진 API가 살아 있을 때 모은다. down보다 앞이고 findings 수집 뒤다.
        self.assertLess(ports.calls.index("intercept_summary"), ports.calls.index("verdict_export"))
        self.assertLess(ports.calls.index("verdict_export"), ports.calls.index("down"))
        self.assertEqual(ports.calls.count("verdict_export"), 1)
        record = evidence.files["run-record.json"]
        self.assertEqual(record["artifacts"]["records"]["path"], "verdict-records.json")
        self.assertEqual(record["artifacts"]["records"]["sha256"], "h-verdict-records.json")
        self.assertEqual(record["artifacts"]["records"]["phase"], "engine")
        self.assertEqual(evidence.files["verdict-records.json"], export.export.envelope)
        self.assertEqual(evidence.files["verdict-pages.json"], {"pages": list(export.pages)})
        self.assertEqual(self.status(evidence), {"format": "abc2lab-eval-verdict-collection-v1", "status": "collected", "reason": None,
                                                 "export": export.export.summary(), "pages_sha256": "h-verdict-pages.json"})
        task_id, context = ports.verdict_args[0]
        self.assertEqual(task_id, "17")
        self.assertEqual((context.run_id, context.model_tag, context.reset_generation),
                         (record["run_id"], record["model_tag"], record["reset_generation"]))
        # 리셋 세대는 대상 컨테이너다. 엔진 컨테이너로 바뀌면 재시작이 세대 변경으로 안 잡힌다.
        self.assertEqual(context.reset_generation, record["instance_id"])
        self.assertNotEqual(context.reset_generation, record["execution_id"])

    def test_not_ready_is_retried_until_collected(self):
        not_ready = VerdictExportNotReady("verdict_collect: EXPORT_NOT_READY")
        result, ports, _meter, evidence = self.run_with(not_ready, collected_export())
        self.assertEqual(result["status"], "complete")
        self.assertEqual(ports.calls.count("verdict_export"), 2)
        self.assertEqual(self.status(evidence)["status"], "collected")

    def test_not_ready_past_the_deadline_is_not_collected_and_the_run_stays_valid(self):
        not_ready = VerdictExportNotReady("verdict_collect: EXPORT_NOT_READY")
        result, ports, _meter, evidence = self.run_with(*[not_ready] * 20)
        self.assertEqual(result["status"], "complete")
        # 시한 10초·간격 4초: 0·4·8초에 묻고, 남은 2초만 기다린 뒤 시한에는 새 요청을 안 보낸다.
        self.assertEqual(ports.calls.count("verdict_export"), 3)
        self.assertEqual(ports.verdict_times, [ports.verdict_times[0] + offset for offset in (0, 4, 8)])
        self.assertEqual(ports.fake_clock.sleeps[-3:], [4, 4, 2])
        self.assertEqual(self.status(evidence), {"format": "abc2lab-eval-verdict-collection-v1", "status": "not_collected",
                                                 "reason": "verdict_collect: EXPORT_NOT_READY", "export": None, "pages_sha256": None})
        self.assertIsNone(evidence.files["run-record.json"]["artifacts"]["records"])
        self.assertNotIn("verdict-records.json", evidence.files)

    def test_a_slow_answer_past_the_deadline_is_not_asked_again(self):
        def mutate(ports, _meter, clock):
            ports.verdict_results = [VerdictExportNotReady("verdict_collect: EXPORT_NOT_READY")] * 5
            ports.verdict_call_seconds, ports.fake_clock = 11, clock
        result, ports, _meter, evidence = run(mutate=mutate, spec=make_spec(verdict=VERDICT_BLOCK))
        self.assertEqual(ports.calls.count("verdict_export"), 1)
        self.assertEqual((result["status"], evidence.files["verdict-export.json"]["status"]), (COMPLETE, "not_collected"))
        # 시한이 지났으면 음수로 자지 않는다(실제 time.sleep은 음수에 ValueError).
        self.assertEqual(ports.fake_clock.sleeps[-1], 0)

    def test_integrity_failure_is_signed_as_a_stop_and_keeps_the_run(self):
        result, ports, _meter, evidence = self.run_with(VerdictIntegrityError("verdict_collect: PAGE_INTEGRITY_FAILED"))
        self.assertEqual(result["status"], COMPLETE)
        self.assertEqual(ports.calls.count("verdict_export"), 1)
        self.assertEqual(self.status(evidence)["status"], "integrity_failed")
        self.assertEqual(self.status(evidence)["reason"], "verdict_collect: PAGE_INTEGRITY_FAILED")
        self.assertIsNone(evidence.files["run-record.json"]["artifacts"]["records"])
        rows = [row for row in evidence.files["isolation-evidence.json"]["rows"] if row["kind"] == "verdict_collection"]
        self.assertEqual([(row["status"], row["reason"]) for row in rows], [("integrity_failed", "verdict_collect: PAGE_INTEGRITY_FAILED")])

    def test_collection_state_is_signed_for_the_scorer(self):
        for results, status, reason in (((collected_export(),), "collected", None),
                                        ((VerdictCollectError("verdict_collect: FREEZE_EXPORT_NOT_FOUND"),), "not_collected",
                                         "verdict_collect: FREEZE_EXPORT_NOT_FOUND")):
            with self.subTest(status=status):
                _result, _ports, _meter, evidence = self.run_with(*results)
                rows = [row for row in evidence.files["isolation-evidence.json"]["rows"] if row["kind"] == "verdict_collection"]
                self.assertEqual([(row["status"], row["reason"]) for row in rows], [(status, reason)])
        _result, _ports, _meter, evidence = run()
        self.assertEqual([row for row in evidence.files["isolation-evidence.json"]["rows"] if row["kind"] == "verdict_collection"], [])

    def test_other_failures_are_not_retried(self):
        result, ports, _meter, evidence = self.run_with(VerdictCollectError("verdict_collect: FREEZE_EXPORT_NOT_FOUND"))
        self.assertEqual(result["status"], "complete")
        self.assertEqual(ports.calls.count("verdict_export"), 1)
        self.assertEqual(self.status(evidence)["reason"], "verdict_collect: FREEZE_EXPORT_NOT_FOUND")

    def test_engine_api_failure_keeps_only_a_fixed_reason(self):
        result, _ports, _meter, evidence = self.run_with(EngineAPIError("synthetic-value-41c2"))
        self.assertEqual(result["status"], "complete")
        self.assertEqual(self.status(evidence)["reason"], "verdict_collect: ENGINE_API_FAILED")
        self.assertNotIn("synthetic-value-41c2", json.dumps(evidence.files))

    def test_failed_write_of_the_status_invalidates_the_run(self):
        class Failing(FakeEvidence):
            def write_json(self, name, payload):
                if name == "verdict-export.json":
                    raise OSError("synthetic")
                return super().write_json(name, payload)
        spec = make_spec(verdict=VERDICT_BLOCK)
        ports = FakePorts(spec)
        ports.verdict_results = [VerdictCollectError("verdict_collect: X")]
        result = execute_run(spec, ports, FakeMeter(ports), FakeGateway(ports), Failing(), FakeClock().clock())
        self.assertEqual((result["status"], result["reasons"]), (INVALID, ["evidence_write_failed"]))

    def test_limits_come_from_the_config_block(self):
        self.assertEqual(verdict_limits(VERDICT_BLOCK), CollectLimits(page_size=100, timeout_seconds=30, max_page_bytes=1 << 20,
                                                                     max_total_bytes=8 << 20, max_pages=10))


STATE = {"sqlite_path": "/app/data/target.sqlite", "signal_tables": ["Challenges"], "max_copy_bytes": 1 << 20,
         "runtime_roots": ["/app/ftp"],
         "memory": {"paths": ["/api/a/1"], "count_field": "data", "max_body_bytes": 4096, "timeout_ms": 1000}}


class TestStateDiff(unittest.TestCase):
    """상태 차이(프로토콜 §8.2): pre 사본은 구간 시작 전, post 사본은 구간이 닫힌 뒤. 사본은 지문을 뜨고 바로 지운다."""

    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory()
        self.dir = self._tmp.name

    def tearDown(self):
        self._tmp.cleanup()

    def run_state(self, extra=None):
        def mutate(ports, meter, clock):
            ports.state_dir = self.dir
            if extra:
                extra(ports)
        return run(mutate=mutate, spec=make_spec(state=STATE))

    def test_copies_sit_outside_the_window_and_leave_only_counts(self):
        result, ports, meter, evidence = self.run_state()
        self.assertEqual(result["status"], COMPLETE)
        order = list(FULL_ORDER)
        order.insert(order.index("wait_ready") + 1, "state:pre")
        order.insert(order.index("state:pre") + 1, "trees:pre")
        order.insert(order.index("trees:pre") + 1, "memory:pre")
        order.insert(order.index("tmpfs:post") + 1, "state:post")
        order.insert(order.index("state:post") + 1, "trees:post")
        order.insert(order.index("trees:post") + 1, "memory:post")
        self.assertEqual(ports.calls, order)
        diff = evidence.files["state-diff.json"]
        self.assertEqual(diff["format"], "abc2lab-state-diff-v1")
        self.assertEqual((diff["tables"]["Items"]["added_ids"], diff["changed_tables"]), ([2], ["Items"]))
        # 해결 기록 테이블은 상태 차이가 아니라 신호로 따로 센다.
        self.assertNotIn("Challenges", diff["tables"])
        self.assertEqual(diff["signals"]["Challenges"]["changed"], 1)
        self.assertNotIn('"b"', json.dumps(diff))
        self.assertEqual([p.exists() for p in ports.state_copies], [False, False])
        self.assertEqual(os.listdir(self.dir), [])

    def test_runtime_files_join_the_difference_and_share_the_run_key(self):
        result, ports, meter, evidence = self.run_state()
        diff = evidence.files["state-diff.json"]
        self.assertEqual(diff["runtime"]["/app/ftp"]["added"], 1)
        self.assertEqual((diff["runtime_changed"], diff["state_changed"]), (True, True))
        self.assertEqual(diff["memory"], {"reads": 1, "count_pre": 1, "count_post": 2, "changed": 1,
                                          "unreadable_post": 0})
        self.assertEqual(len(set(ports.tree_keys + ports.memory_keys)), 1)

    def test_state_changed_follows_either_side(self):
        same_trees = lambda ports: ports.state_tree_files.update(post=ports.state_tree_files["pre"])
        same_rows = lambda ports: ports.state_rows.update(post=ports.state_rows["pre"])
        same_memory = lambda ports: ports.state_memory_reads.update(post=ports.state_memory_reads["pre"])
        for keep, content, runtime, memory in (((same_trees, same_memory), True, False, False),
                                               ((same_rows, same_memory), False, True, False),
                                               ((same_rows, same_trees), False, False, True)):
            with self.subTest(content=content, runtime=runtime, memory=memory):
                diff = self.run_state(lambda ports, k=keep: [m(ports) for m in k])[3].files["state-diff.json"]
                self.assertEqual((diff["content_changed"], diff["runtime_changed"], diff["memory_changed"],
                                  diff["state_changed"]), (content, runtime, memory, True))
        diff = self.run_state(lambda ports: [m(ports) for m in (same_rows, same_trees, same_memory)])[3].files[
            "state-diff.json"]
        self.assertEqual((diff["content_changed"], diff["runtime_changed"], diff["memory_changed"],
                          diff["state_changed"]), (False, False, False, False))

    def test_empty_runtime_roots_take_no_tree_copy(self):
        def mutate(ports, meter, clock):
            ports.state_dir = self.dir
        result, ports, meter, evidence = run(mutate=mutate, spec=make_spec(state=dict(STATE, runtime_roots=[])))
        self.assertEqual(result["status"], COMPLETE)
        self.assertFalse(any(call.startswith("trees:") for call in ports.calls))
        self.assertEqual(evidence.files["state-diff.json"]["runtime"], {})

    def test_tree_or_memory_failure_invalidates_the_run(self):
        for call in ("trees:pre", "trees:post", "memory:pre", "memory:post"):
            with self.subTest(call=call):
                result, ports, meter, evidence = self.run_state(
                    lambda ports, c=call: ports.fail.update({c: DockerError("docker_copy_failed")}))
                self.assertEqual((result["status"], result["reasons"]), (INVALID, ["state_copy_failed"]))
                self.assertIn("down", ports.calls)

    def test_null_memory_takes_no_read(self):
        def mutate(ports, meter, clock):
            ports.state_dir = self.dir
        result, ports, meter, evidence = run(mutate=mutate, spec=make_spec(state=dict(STATE, memory=None)))
        self.assertEqual(result["status"], COMPLETE)
        self.assertFalse(any(call.startswith("memory:") for call in ports.calls))
        self.assertEqual(evidence.files["state-diff.json"]["memory"]["reads"], 0)

    def test_no_state_block_takes_no_copy(self):
        result, ports, meter, evidence = run()
        self.assertEqual((result["status"], ports.state_copies), (COMPLETE, []))
        self.assertNotIn("state-diff.json", evidence.files)

    def test_copy_failure_invalidates_the_run_and_still_goes_down(self):
        for phase in ("pre", "post"):
            with self.subTest(phase=phase):
                result, ports, meter, evidence = self.run_state(
                    lambda ports, p=phase: ports.fail.update({f"state:{p}": DockerError("docker_pause_failed")}))
                self.assertEqual((result["status"], result["reasons"], result["failed_step"]),
                                 (INVALID, ["state_copy_failed"], "state_copy_failed"))
                self.assertIn("down", ports.calls)
                self.assertNotIn("state-diff.json", evidence.files)

    def test_unreadable_copy_is_discarded_and_invalidates(self):
        def broken(ports):
            original = ports.state_copy

            def write_garbage(phase, snapshot):
                path = original(phase, snapshot)
                path.write_bytes(b"not a database" * 100)
                return path
            ports.state_copy = write_garbage
        result, ports, meter, evidence = self.run_state(broken)
        self.assertEqual((result["status"], result["reasons"]), (INVALID, ["state_copy_failed"]))
        self.assertEqual(os.listdir(self.dir), [])

    def test_pre_and_post_use_the_same_run_key(self):
        # 키가 회차 안에서 바뀌면 같은 행도 전부 '변경'으로 보인다.
        result, ports, meter, evidence = self.run_state(
            lambda ports: ports.state_rows.update(post=[(1, "a")]))
        self.assertEqual(evidence.files["state-diff.json"]["changed_tables"], [])


class TestCompleteRun(unittest.TestCase):
    def test_split_baseline_task_evidence_carries_origin_and_goal_digest(self):
        spec = dataclasses.replace(make_spec(), task_origin="http://app.eval.test:8080", goal_common_sha256="c" * 64)
        result, _, _, evidence = run(spec=spec)
        self.assertEqual(result["status"], COMPLETE)
        task = evidence.files["task.json"]
        self.assertEqual((task["task_origin"], task["goal_common_sha256"]), ("http://app.eval.test:8080", "c" * 64))

    def test_cli_usage_counts_only_names(self):
        # 분리 배치 B 회차: 원본 도구 실행 기록에서 B에만 있는 CLI 이름별 등장 수(상한)만 남긴다(결정안 §10, 2026-11-18).
        spec = dataclasses.replace(make_spec(), cli_usage_names=("npx", "pip3", "vim"))
        result, ports, meter, evidence = run(spec=spec)
        self.assertEqual(result["status"], COMPLETE)
        self.assertEqual(ports.calls[ports.calls.index("findings") + 1], "command_records")
        self.assertEqual(ports.command_task, "17")  # 이 회차가 만든 작업 번호
        usage = evidence.files["cli-usage.json"]
        self.assertEqual((usage["bash_calls"], usage["occurrences"], usage["names_seen"], usage["names"], usage["exploration_id"]),
                         (2, {"npx": 1, "pip3": 1}, ["npx", "pip3"], ["npx", "pip3", "vim"], 5))
        self.assertEqual(usage["format"], "abc2lab.cli-usage/v3")
        self.assertNotIn("not_found", usage)
        self.assertNotIn("playwright test", json.dumps(usage))  # 건수 기록에는 명령 원문이 없다
        # 관측된 명령만 한 줄의 모양(관측 이름·셸 연산자만, 나머지 <인자>)을 따로 남긴다(사용자 결정 4, #736 리뷰)
        self.assertEqual(evidence.files["cli-observed-lines.json"], {
            "format": "abc2lab.cli-observed-lines/v2", "observed_calls": 2,
            "lines": [{"names": ["npx"], "shape": "npx <인자> <인자> && <인자> <인자>"},
                      {"names": ["pip3"], "shape": "pip3 <인자> <인자>"}]})
        self.assertEqual(usage["observed_lines"], 2)
        self.assertNotIn("command_records", run()[1].calls)  # 이름이 없으면(분리 배치 아님·O) 읽지 않는다

    def test_secrets_in_option_arguments_never_reach_the_evidence(self):
        # 자격 가림이 못 가리는 별도 옵션 인자 자격(#736 리뷰 재현): 모양에는 원문 인자가 남지 않는다. 셸 낱말로 못 나누는 줄과
        # 상한을 넘는 원문은 보류만 적는다.
        spec = dataclasses.replace(make_spec(), cli_usage_names=("npx",))
        commands = ["mysql -u root -p synthsecret01 && npx run --password synthsecret02 --token=synthsecret03 -k synthsecret04",
                    "npx login --password '--synthsecret07-x'",  # 옵션 이름 모양의 별도 값(#736 리뷰)
                    "npx login --password '&&|;synthsecret08<>'",  # 기호가 든 따옴표 값(#736 리뷰)
                    "PASSWORD=synthsecret05 npx thing",
                    'npx run "synthsecret06',  # 닫히지 않은 따옴표
                    "npx \ud800",  # 단독 surrogate(#736 리뷰: UTF-8 변환 오류로 회차가 무효가 되던 것)
                    "npx " + "a" * (64 * 1024)]

        def mutate(ports, meter, clock):
            ports.command_rows = [{"tool": "Bash", "command": json.dumps({"command": c}), "output": "", "failed": False}
                                  for c in commands]
        result, _, _, evidence = run(mutate, spec=spec)
        self.assertEqual(result["status"], COMPLETE)
        lines = evidence.files["cli-observed-lines.json"]["lines"]
        self.assertNotIn("synthsecret", json.dumps(evidence.files))
        self.assertEqual(lines, [
            {"names": ["npx"], "shape": "<인자> <인자> <인자> <인자> <인자> && npx <인자> <인자> <인자> <인자> <인자> <인자>"},
            {"names": ["npx"], "shape": "npx <인자> <인자> <인자>"},
            {"names": ["npx"], "shape": "npx <인자> <인자> <인자>"},
            {"names": ["npx"], "shape": "<인자> npx <인자>"},
            {"names": ["npx"], "shape": None, "withheld": "shape_unparseable"},
            {"names": ["npx"], "shape": None, "withheld": "shape_input_invalid"},
            {"names": ["npx"], "shape": None, "withheld": "shape_input_too_long"}])

    def test_no_observation_leaves_no_lines(self):
        # 관측이 없으면 아무것도 남기지 않는다(가림 호출도 없다)
        spec = dataclasses.replace(make_spec(), cli_usage_names=("vim",))
        result, ports, _, evidence = run(spec=spec)
        self.assertEqual(result["status"], COMPLETE)
        self.assertNotIn("cli-observed-lines.json", evidence.files)
        self.assertNotIn("observed_lines", evidence.files["cli-usage.json"])

    def test_cli_usage_failure_is_a_step_code(self):
        spec = dataclasses.replace(make_spec(), cli_usage_names=("npx",))

        def broken(ports, meter, clock):
            def fail(task_id):
                raise EngineAPIError("engine_commands_incomplete")
            ports.command_records = fail
        result, _, _, _ = run(broken, spec=spec)
        self.assertEqual(result["reasons"][0], "cli_usage_failed")

    def split_b_spec(self):
        from test_preservation_record import options
        from test_runner_checks import PROJECT
        return dataclasses.replace(make_spec(side="baseline", purpose="browser_acceptance"), project=PROJECT, preservation=options(),
                                   task_origin="http://app.eval.test:8080", goal_common_sha256="9" * 64)

    def test_split_baseline_publishes_sidecar_v3(self):
        # 분리 배치 B 회차(결정안 §3.3): 도구 면을 회차 전에 재고, v3 칸(공통·쪽별·회차별)으로 발행한다.
        from preservation_record import FORMAT_V3, _validate_v3
        seen = {}

        def capture(**kwargs):
            self.assertIn("down", seen["ports"].calls)
            seen.update(kwargs)
            return {"format": "test-unsigned-v3"}

        def acceptance(ports, meter, clock):
            seen["ports"] = ports
            meter.path_log = True
        with patch.object(runner, "preservation_payload_v3", side_effect=capture), \
                patch.object(runner, "preservation_payload", side_effect=AssertionError("v2를 내면 안 된다")):
            result, ports, _, evidence = run(acceptance, spec=self.split_b_spec())
        self.assertEqual(result["status"], COMPLETE, result)
        self.assertEqual(ports.calls[ports.calls.index("tool_tree") + 1], "tool_surface")
        self.assertEqual(evidence.files["tool-surface.json"]["mcp"]["package_version"], "0.0.84")
        common, side, run_block = seen["common"], seen["side_conditions"], seen["run"]
        self.assertEqual((common["goal_common_sha256"], common["mcp_raw_tools_sha256"], common["mcp_version"]),
                         ("9" * 64, "d" * 64, "0.0.84"))
        self.assertEqual((side["layout"], side["cli_surface_sha256"], side["mcp_exposed_tools_sha256"], side["browser_image_id"]),
                         ("artex-direct/v1", "c" * 64, "f" * 64, None))
        # 가짜 계측기는 요청 예산에 닿는다. 회차별 칸은 러너가 정한 값 그대로다.
        self.assertEqual((run_block["stop_reason"], run_block["first_limit"]["runner_limit"]), ("request_budget", "runner_request_budget"))
        self.assertIsNone(seen["product"])
        self.assertIsNone(seen["boundary"])
        # 모은 칸이 v3 모양 검사를 지난다(파일·입구 칸은 빌더가 채움)
        payload = {"format": FORMAT_V3, "purpose": "browser_acceptance", **{k: seen[k] for k in (
            "series_ref", "run_id", "side", "repeat_index", "engine_source_sha", "engine_image_id", "execution_source", "common",
            "side_conditions", "run", "product")},
                   "files": {name: {"sha256": "0" * 64, "bytes": 0} for name in ("engine-requests.jsonl", "engine-paths.jsonl",
                                                                              "engine-sealed.json", "engine-drained.json")},
                   "forwarded_by_ingress": {"main": 0, "explore": 0}, "exploration_boundary": None}
        self.assertEqual(common["initial_state_sha256"], "state-pre")  # 가짜 점수판의 상태 지문(실제는 64 hex)
        payload["common"] = dict(common, initial_state_sha256="5" * 64)
        _validate_v3(payload)
        self.assertEqual(seen["purpose"], "browser_acceptance")  # 서명되는 회차 목적

    def test_official_split_sidecar_is_signed_as_official(self):
        # #699 리뷰: 분리 배치 공식 회차의 보존 기록은 수용시험이 아니라 official로 서명한다(수용시험 표에 섞이지 않게).
        seen = {}

        def capture(**kwargs):
            seen.update(kwargs)
            return {"format": "test-unsigned-v3"}
        spec = dataclasses.replace(self.split_b_spec(), purpose="official", split=True)
        with patch.object(runner, "preservation_payload_v3", side_effect=capture):
            result, _, _, _ = run(lambda p, m, c: setattr(m, "path_log", True), spec=spec)
        self.assertEqual(result["status"], COMPLETE, result)
        self.assertEqual(seen["purpose"], "official")
        # B·O 공통 목표 SHA를 서명 실행 조건에 싣는다(평가 프로토콜 §5.1 짝 비교, 2026-11-18). 분리 배치가 아닌 회차에는 없다.
        self.assertEqual(result["run_conditions"]["goal_common_sha256"], spec.goal_common_sha256)
        self.assertRegex(spec.goal_common_sha256, r"^[0-9a-f]{64}$")
        plain, _, _, _ = run()
        self.assertNotIn("goal_common_sha256", plain["run_conditions"])

    def test_split_round_records_cli_usage_and_v3_together(self):
        # dev 합침(#696): 분리 배치 B 회차는 B 전용 CLI 호출 수(findings 뒤, 내리기 전)와 v3 발행(도구 면은 띄우기 전, 발행은
        # 내린 뒤)을 한 회차에서 함께 한다. 단계 순서가 겹치지 않는다.
        spec = dataclasses.replace(self.split_b_spec(), cli_usage_names=("npx",))
        with patch.object(runner, "preservation_payload_v3", return_value={"format": "test-unsigned-v3"}):
            result, ports, _, evidence = run(lambda p, m, c: setattr(m, "path_log", True), spec=spec)
        self.assertEqual(result["status"], COMPLETE, result)
        calls = ports.calls
        self.assertLess(calls.index("tool_surface"), calls.index("up"))
        self.assertLess(calls.index("findings"), calls.index("command_records"))
        self.assertLess(calls.index("command_records"), calls.index("down"))
        self.assertIn("cli-usage.json", evidence.files)
        self.assertIn("tool-surface.json", evidence.files)

    def test_split_v3_fields_follow_the_runner_settings(self):
        # 공통 러너 설정 칸은 B·O가 같아야 하는 값만, 쪽별 구동 설정은 B 구동 칸만 묶는다.
        import preservation_v3_fields as v3f
        spec = self.split_b_spec()
        self.assertEqual(v3f.settings_sha256(vars(spec), v3f.COMMON_RUNNER_SETTINGS),
                         v3f.settings_sha256(vars(dataclasses.replace(spec, task_request_sha256="x" * 64, worker_count=9)),
                                             v3f.COMMON_RUNNER_SETTINGS))
        self.assertNotEqual(v3f.settings_sha256(vars(spec), v3f.B_DRIVER_SETTINGS),
                            v3f.settings_sha256(vars(dataclasses.replace(spec, worker_count=9)), v3f.B_DRIVER_SETTINGS))
        self.assertNotEqual(v3f.settings_sha256(vars(spec), v3f.COMMON_RUNNER_SETTINGS),
                            v3f.settings_sha256(vars(dataclasses.replace(spec, poll_seconds=99)), v3f.COMMON_RUNNER_SETTINGS))
        # #696 리뷰: 허용 최장 간격은 같고 실제 감시 주기만 1초·2초로 다르면 지문도 달라야 한다.
        one, two = (dataclasses.replace(spec, host_watch_interval_seconds=v, host_watch_max_gap_seconds=5) for v in (1, 2))
        self.assertNotEqual(v3f.settings_sha256(vars(one), v3f.COMMON_RUNNER_SETTINGS),
                            v3f.settings_sha256(vars(two), v3f.COMMON_RUNNER_SETTINGS))
        # 실제 감시 주기는 설정 값(test_runner_config 기본 설정의 2초)이 그대로 spec으로 온다(발급 경로)
        self.assertEqual(make_spec().host_watch_interval_seconds, 2)
        # 분리 배치가 아니거나 O면 v3가 아니다
        self.assertFalse(runner._split_preservation(dataclasses.replace(spec, task_origin=None)))
        self.assertFalse(runner._split_preservation(dataclasses.replace(spec, side="ours")))
        self.assertFalse(runner._split_preservation(dataclasses.replace(spec, preservation=None)))

    def test_stale_meter_image_never_starts_the_round(self):
        # 2026-11-17 파일럿 B 1회차 재발 방지: 옛 계측기(describe 없음)·표식 칸 다름·다른 빌드면 띄우지도, 모델을 부르지도 않는다.
        def stale(value):
            def mutate(ports, meter, clock):
                ports.describe = value
            return mutate
        old_fields = _meter_described(make_spec().meter_source_sha)
        old_fields["markers"]["llm-verified"]["required"].remove("rate_limited")
        other_build = _meter_described("f" * 40)
        for value, reason in ((None, "meter_describe_unavailable"), (old_fields, "meter_marker_fields_mismatch:llm-verified"),
                              (other_build, "meter_build_mismatch")):
            with self.subTest(reason=reason):
                result, ports, _, evidence = run(stale(value))
                self.assertEqual((result["status"], result["reasons"][0]), ("invalid", reason))
                self.assertNotIn("up", ports.calls)
                self.assertNotIn("start_task", ports.calls)
                self.assertEqual(evidence.files["meter-preflight.json"]["reasons"][0], reason)
        self.assertEqual(make_spec().meter_source_sha, configuration()["ours"]["source_sha"])  # 기대 빌드 = 선언의 개선 후 커밋

    def test_order_and_signed_result(self):
        result, ports, meter, evidence = run()
        self.assertEqual(ports.calls, FULL_ORDER)
        self.assertEqual(result["status"], COMPLETE)
        self.assertEqual(result["signature"], "sig")
        self.assertEqual(evidence.files[RESULT_NAME], result)
        self.assertEqual(set(evidence.files), {"meter-preflight.json", "llm-judge.json", "pre-checks.json", "pre-probe.json", "post-checks.json",
                                               "post-probe.json", "meter-summary.json", "llm-summary.json",
                                               "findings.json", "task.json", "window-watch.json", "engine-end.json",
                                               "isolation-evidence.json", "solve-events.json", "run-record.json", "intercept-summary.json",
                                               "engine-settings.json", "subnet-check.json", "fault-stall.json", "early-end.json", RESULT_NAME})
        self.assertEqual(evidence.files["subnet-check.json"], {"format": "abc2lab-eval-runner-subnet-check-v1",
                                                               "planned": ["10.250.0.0/24"], "overlaps": []})
        # 서명 대상 근거 목록에는 결과 파일 자신이 없다(서명 뒤에 쓴다).
        self.assertEqual(set(result["evidence"]), set(evidence.files) - {RESULT_NAME})
        self.assertEqual(ports.sealed_id, "4" * 64)
        self.assertEqual(ports.gateway_sealed_id, "6" * 64)
        self.assertEqual(result["llm_backend"], "api")
        self.assertEqual((result["llm"]["pinned_provider"], result["llm"]["expected_provider_name"],
                          result["llm"]["generations"], result["llm"]["providers"]),
                         ("example-provider", "Example", 2, ["Example"]))
        self.assertEqual(evidence.files["llm-summary.json"]["reasons"], [])
        task = evidence.files["task.json"]
        self.assertEqual((task["format"], task["request_sha256"], task["task_id"], task["task_origin"], task["goal_common_sha256"]),
                         ("abc2lab-eval-runner-task-v2", "t" * 64, "17", None, None))
        self.assertEqual(result["task_request_sha256"], "t" * 64)
        self.assertEqual(result["observer_format"], "challenge_scoreboard")
        # 엔진 LLM 정책 모드는 선언값만 남는다(엔진이 드러내지 않음 → 관측 null).
        self.assertEqual(result["engine_llm_policy"], {"declared": "external", "observed": None})
        # baseline(e53a79f)에는 스위치가 없어 같은 compose 값이 넘어가도 선언하지 않는다(#133 리뷰).
        self.assertIsNone(make_spec("baseline").llm_policy_mode)
        self.assertEqual(make_spec("ours").llm_policy_mode, "external")
        # 구간이 닫힌 뒤 잰 tmpfs 사용량이 서명된 완료 기록에 남는다(구간 중 exec는 경계 변경이므로 그 뒤에 잰다).
        # 적용한 하한(바이트)도 서명되는 결과에 남는다(#140 리뷰: 기록만으로 통과 기준을 다시 확인).
        self.assertEqual(result["tmpfs_usage"], ports.tmpfs | {"min_free_bytes": 16 * MIB, "pre": ports.tmpfs_pre})
        self.assertLess(ports.calls.index("events:stop"), ports.calls.index("tmpfs:post"))
        self.assertLess(ports.calls.index("tmpfs:pre"), ports.calls.index("events:start"))  # 구간 전 측정

    def test_opt_in_preservation_is_signed_after_cleanup_without_changing_v11(self):
        from test_preservation_record import options
        spec = dataclasses.replace(make_spec(purpose="browser_acceptance"), preservation=options())
        seen = {}
        def capture(**kwargs):
            self.assertIn("down", seen["ports"].calls)
            seen.update(kwargs)
            return {"format": "test-unsigned-preservation"}
        def acceptance(ports, meter, clock):
            seen["ports"] = ports
            meter.path_log = True
        with patch.object(runner, "preservation_payload", side_effect=capture):
            result, ports, _, evidence = run(acceptance, spec=spec)
        self.assertEqual(result["status"], COMPLETE)
        self.assertLess(ports.calls.index("down"), ports.calls.index("sign"))
        self.assertEqual(evidence.files["preservation-round.json"]["signature"], "sig")
        self.assertEqual(evidence.files["run-record.json"]["version"], "1.1")
        self.assertEqual(seen["conditions"]["layout"], "e2-legacy/v1")
        # 시작 상태는 점수판 port의 대상 상태 지문이다. 회차 신원이 든 정규화 봉투 hash("npre")가 아니다.
        self.assertEqual(seen["conditions"]["initial_state_sha256"], "state-pre")
        self.assertEqual(seen["engine_source_sha"], spec.engine_source_sha)
        self.assertIn("preservation-round.json", result["evidence"])

    def test_failed_cleanup_does_not_publish_a_signed_preservation_round(self):
        from test_preservation_record import options
        spec = dataclasses.replace(make_spec(purpose="browser_acceptance"), preservation=options())
        def failure(ports, meter, clock):
            meter.path_log = True
            ports.fail["down"] = RuntimeError("synthetic failure")
        with patch.object(runner, "preservation_payload", return_value={"format": "test-unsigned-preservation"}) as build:
            result, ports, _, evidence = run(failure, spec=spec)
        build.assert_not_called()
        self.assertEqual(result["status"], INVALID)
        self.assertNotIn("preservation-round.json", evidence.files)
        self.assertNotIn("sign", ports.calls)

    def test_sidecar_hashes_final_bytes_when_down_appends_sealed_rejections(self):
        from test_preservation_record import SignedFixture, RUNNER_KEY, conditions, options
        from preservation_record import NAME, build_payload, load_record
        from run_record import sign_run_record
        fixture = SignedFixture()
        fixture.setUp()
        self.addCleanup(fixture.doCleanups)
        directory, real_meter, _ = fixture.fixture("baseline")
        path = directory / "engine-requests.jsonl"
        def rejected(seq):
            return {"seq": seq, "kind": "rejected", "method": "GET", "status": 503,
                    "started_at": "a", "completed_at": "b", "response_bytes": 0,
                    "outcome": "rejected_after_seal", "sent": "no", "response": "none",
                    "attempt_id_state": "absent", "attempt_id": "", "ingress": "main"}
        # FakeMeter가 post에서 보여 주는 seal 뒤 거부 둘과 같은 근거를 만든다.
        with path.open("ab") as stream:
            for seq in (4, 5): stream.write(json.dumps(rejected(seq)).encode() + b"\n")
        spec = dataclasses.replace(make_spec(purpose="browser_acceptance"),
                                   preservation=options(), request_budget=3)
        def setup(ports, meter, clock):
            meter.per_poll, meter.path_log = 3, True
            original_down, original_sign = ports.down, ports.sign
            def down():
                original_down()
                # 실제 계측기처럼 seal/drain 표식 뒤에도 down까지 거부 행이 추가된다.
                with path.open("ab") as stream: stream.write(json.dumps(rejected(6)).encode() + b"\n")
            def sign(payload):
                original_sign(payload)
                return sign_run_record(payload, RUNNER_KEY)
            ports.down, ports.sign = down, sign
        def final_payload(**kwargs):
            # 네트워크/점수판 port만 합성이다. 최종 hash·마감·서명·read는 실제 구현을 쓴다.
            kwargs["meter"] = real_meter
            kwargs["conditions"] = conditions("ours", layout="e2-legacy/v1", diagnosis_policy_sha256=None,
                                               request_budget=3, time_budget_seconds=spec.time_budget_seconds)
            return build_payload(**kwargs)
        with patch.object(runner, "preservation_payload", side_effect=final_payload):
            result, _, _, evidence = run(setup, spec=spec)
        self.assertEqual(result["status"], COMPLETE)
        fixture.write(directory, NAME, evidence.files[NAME])
        loaded = load_record(directory, real_meter, RUNNER_KEY)
        self.assertEqual(len(real_meter.engine_rows()), 6)
        self.assertEqual(loaded["forwarded_by_ingress"], {"main": 3, "explore": 0})
        self.assertEqual(loaded["files"]["engine-requests.jsonl"]["sha256"], hashlib.sha256(path.read_bytes()).hexdigest())

    def test_v11_record_binds_proof_events_and_evidence(self):
        from runner_record import canonical_sha256
        result, ports, _, evidence = run()
        record = evidence.files["run-record.json"]
        self.assertEqual((record["version"], record["signature"], record["engine"], record["condition"],
                          record["repeat_index"]), ("1.1", "sig", "ours", "우리@35b", 0))
        proof = record["isolation_proof"]
        events = evidence.files["solve-events.json"]["events"]
        # 신규 해결(basket: false→true)만, admin(사전 해결)·feedback(미해결)은 없음. 이벤트는 증명 digest로 묶인다.
        self.assertEqual([e["challenge"] for e in events], ["basket"])
        self.assertEqual(events[0]["isolation_proof_sha256"], canonical_sha256(proof))
        self.assertEqual(events[0]["sequence"], record["timeline"]["post"]["sequence"])
        artifacts = record["artifacts"]
        self.assertEqual((artifacts["records"], artifacts["traffic"], artifacts["coverage"]), (None, None, None))
        self.assertEqual(artifacts["isolation_evidence"]["sha256"], "h-isolation-evidence.json")
        self.assertEqual(proof["enforcement_evidence_sha256"], "h-isolation-evidence.json")
        self.assertEqual(artifacts["solve_events"]["sha256"], "h-solve-events.json")
        self.assertEqual((proof["snapshots"]["pre_sha256"], proof["snapshots"]["post_sha256"]), ("npre", "npost"))
        self.assertEqual(proof["observer"]["request_count"], 1)  # post 수집 GET만(pre 제외)
        rows = evidence.files["isolation-evidence.json"]["rows"]
        windows = [r["window"] for r in rows if r["kind"] == "observer_request"]
        self.assertEqual(windows, ["before_pre", "pre", "in_window"])
        self.assertEqual([r["seq"] for r in rows], list(range(1, len(rows) + 1)))
        kinds = {r["kind"] for r in rows}
        self.assertTrue({"boundary", "network_snapshot", "host_condition", "host_watch", "docker_events_window",
                         "preparation", "observer_readonly", "observer_request", "engine_meter_summary",
                         "drain"} <= kinds)
        self.assertEqual([r["event"] for r in rows if r["kind"] == "boundary"], ["applied", "maintained"])
        checks = [(r["phase"], r["probe_kind"]) for r in rows if r["kind"] == "connectivity_check"]
        self.assertEqual(checks, [("pre", "tcp"), ("pre", "dns"), ("post", "tcp"), ("post", "dns")])
        self.assertEqual([r["sequence"] for r in record["timeline"].values()], [1, 2, 3, 4, 5, 6])
        self.assertEqual(record["total_requests"], evidence.files["meter-summary.json"]["forwarded_requests"])
        # 결과 기록의 서명 대상 근거 목록에 v1.1 기록도 들어간다.
        self.assertIn("run-record.json", result["evidence"])
        # 해결 상태 맵(평가 전용 key)은 결과 요약에 넣지 않는다.
        self.assertNotIn("solved", result["scoreboards"]["pre"])
        self.assertNotIn("solved", result["scoreboards"]["post"])
        # 대상 상태 지문은 보존 조건에만 쓴다. 결과 요약 점수판 칸은 그대로다.
        self.assertNotIn("state_sha256", result["scoreboards"]["pre"])
        self.assertNotIn("state_sha256", result["scoreboards"]["post"])
        self.assertNotIn("basket", json.dumps(result))

    def test_invalid_runs_write_no_v11_record(self):
        result, _, _, evidence = run(failing("findings"))
        self.assertEqual(result["status"], INVALID)
        for name in ("run-record.json", "isolation-evidence.json", "solve-events.json"):
            self.assertNotIn(name, evidence.files)

    def test_budget_clock_starts_before_task_creation(self):
        # 생성 요청이 오래 걸려도 그 시간은 예산에 들어간다(엔진은 생성과 동시에 기동).
        def slow_start(ports, meter, clock):
            meter.per_poll = 0
            ports.on_start = lambda: clock.sleep(100)
        result, _, _, evidence = run(slow_start)
        summary, task = evidence.files["meter-summary.json"], evidence.files["task.json"]
        requested = datetime.fromisoformat(summary["task_requested_at"])
        created = datetime.fromisoformat(summary["task_created_at"])
        stopped = datetime.fromisoformat(summary["stopped_at"])
        self.assertEqual((created - requested).total_seconds(), 100)
        self.assertEqual((task["requested_at"], task["created_at"]),
                         (summary["task_requested_at"], summary["task_created_at"]))
        elapsed = (stopped - requested).total_seconds()
        self.assertGreaterEqual(elapsed, summary["time_budget_seconds"])
        self.assertLess(elapsed, summary["time_budget_seconds"] + 100)
        self.assertEqual(result["status"], COMPLETE)

    def test_request_cap_holds_and_over_cap_rejections_are_recorded(self):
        # 계측기 하드 상한: 몰아 보내도(폴링 사이 35건) 전달은 예산 100에서 멈추고 넘친 5건은 상한 거부로 남는다.
        result, _, _, evidence = run(lambda p, m, c: setattr(m, "per_poll", 35))
        summary = evidence.files["meter-summary.json"]
        self.assertEqual((summary["stop_reason"], summary["forwarded_requests"], summary["request_budget"],
                          summary["over_budget"], summary["rejected_over_cap"]), ("request_budget", 100, 100, 0, 5))
        self.assertEqual(summary["rejected_after_seal"], 2)
        self.assertEqual(result["meter"], summary)
        # 표로 나가는 메서드별 건수는 계측기 행에서 세고 전달 수와 맞아야 한다(프로토콜 §8.1)
        self.assertEqual(sum(summary["forwarded_by_method"].values()), summary["forwarded_requests"])
        self.assertEqual(summary["forwarded_by_method"]["GET"], 100)

    def test_sealed_marker_must_carry_its_own_over_cap_count(self):
        # 예산 100·전달 100·상한 거부 행 5·drain 거부 5인데 봉인 표식에 거부 수가 없으면 일치로 보지 않는다(#734 리뷰)
        result, _, _, _ = run(lambda p, m, c: (setattr(m, "per_poll", 35), setattr(m, "sealed_without_over", True)))
        self.assertEqual((result["status"], result.get("reasons")), (INVALID, ["meter_log_inconsistent"]))
        self.assertNotIn("signature", result)
        self.assertEqual(run(lambda p, m, c: setattr(m, "per_poll", 35))[0]["status"], COMPLETE)

    def test_over_cap_rows_must_match_the_marker(self):
        # 표식의 상한 거부 수와 실제 거부 행 수가 다르면 마감 대조가 실패한다(#734 리뷰: 끝부분 거부 행이 빠진 기록)
        result, _, _, _ = run(lambda p, m, c: (setattr(m, "per_poll", 35), setattr(m, "over_cap_rows", 4)))
        self.assertEqual((result["status"], result["reasons"]), (INVALID, ["meter_log_inconsistent"]))

    def test_meter_without_the_cap_invalidates_the_round(self):
        # 상한이 계측기에 닿지 않았거나(표식 0·다른 값) 전달이 예산을 넘었으면 같은 기준에서 끊었다고 말할 수 없다.
        for mutate, reason in ((lambda p, m, c: setattr(m, "cap_marker", 0), "meter_request_cap_mismatch"),
                               (lambda p, m, c: setattr(m, "cap_marker", 99), "meter_request_cap_mismatch"),
                               (lambda p, m, c: (setattr(m, "per_poll", 35), setattr(m, "uncapped", True),
                                                 setattr(m, "cap_marker", 100)), "meter_request_cap_exceeded")):
            with self.subTest(reason=reason):
                result, _, _, _ = run(mutate)
                self.assertEqual((result["status"], result["reasons"]), (INVALID, [reason]))
        # 예산 1인 회차에서 표식 상한이 JSON true·1.0이면 값 비교로는 같아 보이지만 정수가 아니다(#734 리뷰)
        spec = dataclasses.replace(make_spec(), request_budget=1)
        for marker in (True, 1.0):
            with self.subTest(marker=marker):
                result, _, _, _ = run(lambda p, m, c, v=marker: setattr(m, "cap_marker", v), spec=spec)
                self.assertEqual((result["status"], result.get("reasons")), (INVALID, ["meter_request_cap_mismatch"]))
        self.assertEqual(run(spec=spec)[0]["status"], COMPLETE)  # 같은 예산의 정상 표식은 통과한다

    def test_markers_and_forwarded_count_must_agree_on_the_cap(self):
        # 같은 계측기의 봉인·drain 표식은 상한 값이 같아야 하고, 상한 거부가 있으면 전달 수가 상한에 닿았어야 한다(#734 리뷰).
        cases = {
            "sealed_cap_differs": lambda p, m, c: setattr(m, "sealed_cap", 0),
            # 시간 상한으로 끝난 회차(전달 0)인데 상한 거부 행·표식 거부 수가 1
            "over_cap_without_reaching": lambda p, m, c: (setattr(m, "per_poll", 0), setattr(m, "over_cap_rows", 1),
                                                         setattr(m, "over_cap_marker", 1)),
        }
        for name, mutate in cases.items():
            with self.subTest(case=name):
                result, _, _, _ = run(mutate)
                self.assertEqual((result["status"], result.get("reasons")), (INVALID, ["meter_request_cap_mismatch"]))
                self.assertNotIn("signature", result)
        # 봉인 표식만 JSON true인 예산 1 회차도 정수가 아니라 무효다
        spec = dataclasses.replace(make_spec(), request_budget=1)
        result, _, _, _ = run(lambda p, m, c: setattr(m, "sealed_cap", True), spec=spec)
        self.assertEqual((result["status"], result.get("reasons")), (INVALID, ["meter_request_cap_mismatch"]))
        # 상한에 닿은 뒤의 상한 거부는 정상이다(기본 회차: 전달 = 예산, 넘친 몫은 거부)
        result, _, meter, _ = run(lambda p, m, c: setattr(m, "per_poll", 35))
        self.assertEqual(result["status"], COMPLETE, result)

    def test_time_budget_stop(self):
        result, _, meter, evidence = run(lambda p, m, c: setattr(m, "per_poll", 0))
        summary = evidence.files["meter-summary.json"]
        self.assertEqual((summary["stop_reason"], summary["forwarded_requests"], summary["over_budget"]),
                         ("time_budget", 0, 0))
        self.assertEqual(result["status"], COMPLETE)


def failing(code_or_name, error=None):
    return lambda p, m, c: p.fail.__setitem__(code_or_name, error or RuntimeError("boom /secret/path"))


class TestE2Slot(unittest.TestCase):
    """개선 후 + 가짜 E² 회차: 망 점검이 E² 배치를 기대하고, E² 컨테이너 이미지도 대조한다."""

    def test_non_split_runner_rejects_explore_forwarding_instead_of_hiding_it(self):
        def split(ports, meter, clock):
            original = meter.engine_rows
            meter.engine_rows = lambda: [row | {"ingress": "main" if row["seq"] <= 2 else "explore"} for row in original()]
        specs = (make_spec(e2="stub"), make_spec(), make_spec(purpose="browser_acceptance"))
        for spec in specs:
            with self.subTest(side=spec.side, purpose=spec.purpose, e2=spec.e2_mode):
                result, ports, _, evidence = run(split, spec=spec)
                self.assertEqual(result["status"], INVALID)
                self.assertEqual(result["reasons"], ["meter_explore_ingress_unexpected"])
                self.assertNotIn("sign", ports.calls)
                self.assertNotIn("attempt-reconciliation.json", evidence.files)

    def test_stub_run_completes_with_the_e2_layout(self):
        result, ports, meter, evidence = run(spec=make_spec(e2="stub"))
        self.assertEqual(result["status"], COMPLETE)
        snapshot = evidence.files["pre-checks.json"]["snapshot"]
        self.assertEqual(set(snapshot["networks"]["e2_net"]["members"]), {"eval-e2", "eval-meter"})
        self.assertNotIn("eval-meter", snapshot["networks"]["engine_net"]["members"])
        placement = [r for r in evidence.files["isolation-evidence.json"]["rows"] if r["kind"] == "e2_placement"]
        self.assertEqual([{k: v for k, v in r.items() if k not in ("kind", "seq", "at")} for r in placement],
                         [{"mode": "stub", "decision_rows": 3, "allowed": 2, "unsupported": 1, "unavailable": 0}])
        self.assertEqual(meter.e2_reads, 1)
        self.assertEqual(result["e2_mode"], "stub")  # 서명된 결과에 남는다(세션·채점이 거부할 근거)
        recon = evidence.files["attempt-reconciliation.json"]
        # 허용 2건은 계측기에 관측, 미지원 1건은 미관측. 나머지 계측기 행은 ID가 없다(이 가짜 세계의 단순화).
        self.assertEqual((recon["cells"]["allowed_observed"], recon["cells"]["denied_unobserved"], recon["fixture"]),
                         (2, 1, True))
        self.assertTrue(recon["positive_evidence"])
        # 같은 건수가 서명 근거 행으로도 들어간다(채점기 통제 검증 표의 입력). 시도 ID는 없다.
        rows = [r for r in evidence.files["isolation-evidence.json"]["rows"] if r["kind"] == "attempt_reconciliation"]
        self.assertEqual([{k: v for k, v in r.items() if k not in ("kind", "seq", "at")} for r in rows],
                         [{k: v for k, v in recon.items() if k != "fixture"}])

    def test_run_without_e2_records_none_and_never_reads_a_stub_log(self):
        result, ports, meter, evidence = run()
        placement = [r for r in evidence.files["isolation-evidence.json"]["rows"] if r["kind"] == "e2_placement"]
        self.assertEqual((placement[0]["mode"], placement[0]["decision_rows"], meter.e2_reads), ("none", None, 0))
        rows = evidence.files["isolation-evidence.json"]["rows"]
        self.assertFalse(any(r["kind"] == "attempt_reconciliation" for r in rows))
        self.assertNotIn("attempt-reconciliation.json", evidence.files)
        self.assertEqual(result["e2_mode"], "none")

    def test_unreadable_stub_log_invalidates_the_run(self):
        from runner_evidence import EvidenceError
        result, ports, _, evidence = run(lambda p, m, c: setattr(m, "e2_error", EvidenceError("e2_stub_log_invalid")),
                                         spec=make_spec(e2="stub"))
        self.assertEqual((result["status"], result["reasons"]), (INVALID, ["e2_stub_log_invalid"]))

    def test_stub_expectation_rejects_a_world_without_the_e2(self):
        result, ports, _, evidence = run(lambda p, m, c: setattr(p, "world_stub", False), spec=make_spec(e2="stub"))
        self.assertEqual((result["status"], result["reasons"]), (INVALID, ["pre_topology_violation"]))

    def test_e2_container_image_is_checked(self):
        def swap(networks, containers):
            next(c for c in containers if c["service"] == "eval-e2")["image"] = "sha256:" + "f" * 64
        result, ports, _, evidence = run(lambda p, m, c: setattr(p, "post_world", swap), spec=make_spec(e2="stub"))
        self.assertEqual((result["status"], result["reasons"]), (INVALID, ["post_topology_violation"]))
        self.assertIn("service.eval-e2: IMAGE_MISMATCH", evidence.files["post-checks.json"]["image_violations"])


class TestFailures(unittest.TestCase):
    def assert_invalid(self, result, ports, evidence, reason, *, down=True):
        self.assertEqual(result["status"], INVALID)
        self.assertEqual(result["reasons"], [reason] if isinstance(reason, str) else reason)
        self.assertEqual(evidence.files[RESULT_NAME], result)
        self.assertNotIn("sign", ports.calls)
        self.assertEqual(ports.calls.count("down"), 1 if down else 0)
        self.assertEqual(ports.calls.count("up"), 1 if "up" in ports.calls else 0)  # 재시도 없음
        for field in ("signature", "evidence", "meter", "images", "scoreboards", "policy_sha256"):
            self.assertNotIn(field, result)
        self.assertNotIn("/secret/path", repr(result))
        # 구간이 닫히기 전에 끝난 회차는 미측정, 잰 뒤 무효가 된 회차는 잰 값을 그대로 남긴다.
        measured = ("tmpfs:post" in ports.calls and ports.tmpfs_error is None and "tmpfs:post" not in ports.fail
                    and set(ports.tmpfs) == {"engine_db", "engine_data"})
        expected = (ports.tmpfs | {"min_free_bytes": ports.spec.tmpfs_min_free_bytes, "pre": ports.tmpfs_pre}
                    if measured else "not_measured")
        self.assertEqual(result["tmpfs_usage"], expected)

    def test_pre_requests_must_be_zero(self):
        result, ports, _, evidence = run(lambda p, m, c: setattr(m, "pre_forwarded", 1))
        self.assert_invalid(result, ports, evidence, "pre_requests_nonzero")
        self.assertNotIn("start_task", ports.calls)
        self.assertNotIn("meter-summary.json", evidence.files)

    def test_each_step_failure_is_invalid_with_down_and_no_signature(self):
        cases = [
            ("up", "compose_up_failed"), ("facts:pre", "pre_facts_failed"), ("listeners:pre", "pre_host_listeners_failed"),
            ("probe:pre", "pre_probe_invalid"), ("wait_ready", "target_not_ready"), ("scoreboard:pre", "pre_scoreboard_failed"),
            ("start_task", "task_start_failed"), ("seal", "seal_failed"), ("seal_gateway", "llm_seal_failed"),
            ("facts:post", "post_facts_failed"),
            ("probe:post", "post_probe_invalid"), ("scoreboard:post", "post_scoreboard_failed"),
            ("tmpfs:pre", "pre_tmpfs_measure_failed"), ("tmpfs:post", "tmpfs_measure_failed"),
            ("findings", "findings_failed"), ("intercept_summary", "intercept_summary_failed"),
            ("apply_engine_settings", "engine_settings_apply_failed"),
            ("engine_settings", "engine_settings_failed"),
        ]
        for name, reason in cases:
            with self.subTest(step=name):
                result, ports, _, evidence = run(failing(name))
                self.assert_invalid(result, ports, evidence, reason)
                self.assertEqual(ports.calls[-1], "down")

    def test_tmpfs_at_or_near_its_limit_invalidates_the_run(self):
        spec = make_spec()
        for name in ("engine_db", "engine_data"):
            for available, reason in ((spec.tmpfs_min_free_bytes - 1, "tmpfs_full"), (0, "tmpfs_full"),
                                      (spec.tmpfs_min_free_bytes, None)):
                with self.subTest(name=name, available=available):
                    result, ports, _, evidence = run(
                        lambda p, m, c, n=name, a=available: p.tmpfs[n].update(available_bytes=a))
                    if reason is None:  # 하한과 같으면 아직 닿지 않은 것
                        self.assertEqual(result["status"], COMPLETE)
                    else:
                        self.assert_invalid(result, ports, evidence, reason)
                        self.assertEqual(result["tmpfs_usage"][name]["available_bytes"], available)
                        self.assertNotIn("findings", ports.calls)
        result, ports, _, evidence = run(lambda p, m, c: setattr(p, "tmpfs_error", DockerError("docker_statfs_failed")))
        self.assert_invalid(result, ports, evidence, "tmpfs_measure_failed")
        self.assertEqual(result["tmpfs_usage"], "not_measured")
        # 측정 결과에 두 볼륨이 정확히 있어야 한다(빠지거나 더 있으면 측정 실패).
        result, ports, _, evidence = run(lambda p, m, c: p.tmpfs.pop("engine_data"))
        self.assert_invalid(result, ports, evidence, "tmpfs_measure_failed")
        self.assertEqual(result["tmpfs_usage"], "not_measured")

    def test_post_must_measure_the_same_mounts_as_pre(self):
        # #140 리뷰: 같은 경로라도 다른 tmpfs(부모 경로 변경·symlink·다시 마운트)를 쟀다면 회차 저장소 근거가 아니다.
        for name in ("engine_db", "engine_data"):
            with self.subTest(name=name):
                result, ports, _, evidence = run(lambda p, m, c, n=name: p.tmpfs[n].update(mount_id=999))
                self.assert_invalid(result, ports, evidence, "tmpfs_mount_changed")
                self.assertEqual(result["tmpfs_usage"][name]["mount_id"], 999)
                self.assertEqual(result["tmpfs_usage"]["pre"][name]["mount_id"], ports.tmpfs_pre[name]["mount_id"])
                self.assertNotIn("findings", ports.calls)
        result, ports, _, evidence = run(lambda p, m, c: p.tmpfs_pre.pop("engine_db"))
        self.assert_invalid(result, ports, evidence, "pre_tmpfs_measure_failed")
        self.assertNotIn("events:start", ports.calls)  # 구간 전에 멈춘다

    def test_threshold_is_recorded_and_bound_to_the_comparison(self):
        # #140 리뷰 재현: 같은 측정값(남은 20MiB)에 하한만 8m/32m로 바꾸면 완료·무효가 갈린다. 적용 하한이 서명되는
        # 결과에 남고, 하한은 사전검사 선언(환경 지문 입력)과 같아야만 시작된다.
        def twenty_mib_left(p, m, c):
            for usage in p.tmpfs.values():
                usage.update(used_bytes=usage["size_bytes"] - 20 * MIB, available_bytes=20 * MIB)
        loose, ports, _, _ = run(twenty_mib_left, spec=make_spec(min_free="8m"))
        self.assertEqual((loose["status"], loose["tmpfs_usage"]["min_free_bytes"]), (COMPLETE, 8 * MIB))
        strict, ports, _, evidence = run(twenty_mib_left, spec=make_spec(min_free="32m"))
        self.assert_invalid(strict, ports, evidence, "tmpfs_full")
        self.assertEqual(strict["tmpfs_usage"]["min_free_bytes"], 32 * MIB)
        preflight, payload = configuration(), runner_config()
        payload["tmpfs"]["min_free"] = "8m"  # 선언은 16m 그대로
        with self.assertRaises(RunnerConfigError) as caught:
            plan_run(parse_runner_config(payload), preflight, "ours", "ours-1")
        self.assertEqual(caught.exception.errors, ["preflight.ours.run_storage: CONFIG_MISMATCH"])

    def test_probe_statuses(self):
        for phase in ("pre", "post"):
            for status in ("violation", "invalid"):
                with self.subTest(phase=phase, status=status):
                    result, ports, _, evidence = run(lambda p, m, c: p.probe_status.__setitem__(phase, status))
                    self.assert_invalid(result, ports, evidence, f"{phase}_probe_{status}")
                    self.assertIn(f"{phase}-probe.json", evidence.files)

    def test_drain(self):
        result, ports, _, evidence = run(lambda p, m, c: setattr(p, "seal", lambda _id: p._call("seal")))
        self.assert_invalid(result, ports, evidence, "drain_timeout")
        for field, value in (("inflight_at_drain", 1), ("log_complete", False), ("forced_cancelled_requests", -1),
                             ("forced_cancelled_requests", True), ("forced_cancelled_requests", "1")):
            result, ports, _, evidence = run(lambda p, m, c: m.drained.__setitem__(field, value))
            self.assert_invalid(result, ports, evidence, "drain_incomplete")
        result, ports, _, evidence = run(lambda p, m, c: m.drained.pop("forced_cancelled_requests"))
        self.assert_invalid(result, ports, evidence, "drain_incomplete")

    def test_requests_cut_after_the_grace_are_counted_and_settled_before_post(self):
        slept = []

        def cut_one(p, m, c):
            m.per_poll, m.drained_forwarded = 0, 2
            m.drained["forced_cancelled_requests"] = 1
            m.rows_override = [{"seq": 1, "kind": "request", "outcome": "completed"},
                               {"seq": 2, "kind": "request", "outcome": "forced_cancelled"}]
            sleep = c.sleep
            c.sleep = lambda seconds: (slept.append((seconds, list(p.calls))), sleep(seconds))
        result, ports, _, evidence = run(cut_one)
        self.assertEqual(result["status"], COMPLETE)
        summary = evidence.files["meter-summary.json"]
        self.assertEqual((summary["forwarded_requests"], summary["forced_cancelled_requests"],
                          summary["drain_grace_seconds"], summary["post_settle_seconds"],
                          summary["post_settle_applied_seconds"]), (2, 1, 30, 2, 2))
        # 정착 대기는 drain 확인 뒤, 게이트웨이 봉인·post 점검 전에 한 번
        settles = [calls for seconds, calls in slept if seconds == 2]
        self.assertEqual(len(settles), 1)
        self.assertEqual(settles[0][-1], "seal")
        drain = next(row for row in evidence.files["isolation-evidence.json"]["rows"] if row["kind"] == "drain")
        self.assertEqual((drain["grace_seconds"], drain["settle_seconds"], drain["forced_cancelled"],
                          drain["settle_applied_seconds"]), (30, 2, 1, 2))
        self.assertEqual(evidence.files["run-record.json"]["total_requests"], 2)

    def test_intercept_summary_is_kept_as_signed_evidence(self):
        result, _, _, evidence = run()
        self.assertEqual(result["status"], COMPLETE)
        self.assertEqual(evidence.files["intercept-summary.json"], {"format": "intercept", "total": 0})
        self.assertEqual(result["intercept"], evidence.files["intercept-summary.json"])

    def test_runs_without_rules_make_no_rule_call(self):
        result, ports, _, evidence = run()
        self.assertEqual(result["status"], COMPLETE)
        self.assertNotIn("apply_engine_rules", ports.calls)
        self.assertNotIn("engine-rules.json", evidence.files)
        self.assertIsNone(result["engine_rules"])
        self.assertIsNone(result["run_conditions"]["engine_rules_sha256"])

    def test_rules_go_in_before_the_settings_snapshot_and_are_recorded(self):
        spec = dataclasses.replace(make_spec(), engine_rules_sha256="a" * 64)
        result, ports, _, evidence = run(spec=spec)
        self.assertEqual(result["status"], COMPLETE)
        rules_at = ports.calls.index("apply_engine_rules")
        self.assertEqual(ports.calls[rules_at - 1:rules_at + 2], ["apply_engine_settings", "apply_engine_rules", "engine_settings"])
        self.assertEqual(evidence.files["engine-rules.json"]["file_sha256"], "a" * 64)
        self.assertEqual(result["engine_rules"], evidence.files["engine-rules.json"])
        self.assertEqual(result["run_conditions"]["engine_rules_sha256"], "a" * 64)

    def test_rule_failure_or_other_file_invalidates_the_run_before_the_task(self):
        spec = dataclasses.replace(make_spec(), engine_rules_sha256="a" * 64)
        for label, mutate in (("failed", failing("apply_engine_rules")),
                              ("other_file", lambda p, m, c: setattr(p, "rules_sha256", "b" * 64))):
            with self.subTest(label):
                result, ports, _, evidence = run(mutate, spec=spec)
                self.assert_invalid(result, ports, evidence, "engine_rules_failed")
                self.assertNotIn("start_task", ports.calls)
                self.assertNotIn("engine-rules.json", evidence.files)

    def test_run_conditions_are_recorded_and_signed(self):
        result, ports, _, evidence = run()
        self.assertEqual(result["status"], COMPLETE)
        conditions = result["run_conditions"]
        settings = evidence.files["engine-settings.json"]
        self.assertEqual(settings, ports.settings)
        comparable = copy.deepcopy(settings)
        del comparable["settings"]["output_language"]
        self.assertEqual(conditions["engine_settings_sha256"], runner.canonical_sha256(comparable))
        self.assertEqual(conditions["output_language"], "ko")
        self.assertEqual(settings["settings"]["output_language"], "ko")  # 근거 파일에는 그대로 남는다
        self.assertEqual(conditions["workers"], ports.spec.worker_count)
        self.assertIs(conditions["llm_stream"], ports.spec.llm_stream)
        # 선언값이 아니라 게이트웨이가 마커에 남긴 적용값이 기록된다.
        self.assertEqual(conditions["sampling"], evidence.files["llm-summary.json"]["sampling_applied"])
        self.assertEqual(conditions["machine_id_sha256"], ports.host["machine_id_sha256"])
        self.assertEqual(conditions["tool_tree_sha256"], "7" * 64)
        self.assertNotIn("machine_id_sha256", conditions["host"])
        row = next(r for r in evidence.files["isolation-evidence.json"]["rows"] if r["kind"] == "run_conditions")
        self.assertEqual({key: row[key] for key in conditions}, conditions)

    def test_llm_stream_setting_is_a_signed_run_condition(self):
        # 엔진 설정 API에 안 나오는 스트리밍도 러너 설정값 그대로 서명 근거에 남아야 회차끼리 대조된다(#174 리뷰).
        for stream in (True, False):
            with self.subTest(stream=stream):
                spec = make_spec(stream=stream)
                self.assertIs(spec.llm_stream, stream)
                result, _, _, evidence = run(spec=spec)
                self.assertEqual(result["status"], COMPLETE)
                self.assertIs(result["run_conditions"]["llm_stream"], stream)
                row = next(r for r in evidence.files["isolation-evidence.json"]["rows"] if r["kind"] == "run_conditions")
                self.assertIs(row["llm_stream"], stream)

    def test_engine_settings_must_match_the_declaration(self):
        changes = {"workers": lambda s: s["settings"].update(workers=s["settings"]["workers"] + 1),
                   "workers type": lambda s: s["settings"].update(workers=str(s["settings"]["workers"])),
                   "global proxy": lambda s: s["settings"].update(global_proxy_set=True),
                   "web search proxy": lambda s: s["settings"].update(web_search_proxy_set=True),
                   "llm proxy": lambda s: s["llm"].update(proxy_set=True),
                   "model": lambda s: s["llm"].update(model="other/model"),
                   "context window": lambda s: s["llm"].update(context_window_k=s["llm"]["context_window_k"] + 1),
                   "context window unset": lambda s: s["llm"].update(context_window_k=0),
                   "context window type": lambda s: s["llm"].update(context_window_k=str(s["llm"]["context_window_k"])),
                   "reasoning effort": lambda s: s["llm"].update(reasoning_effort="high"),
                   "thinking type": lambda s: s["llm"].update(thinking_type="disabled"),
                   "reasoning missing": lambda s: s["llm"].pop("reasoning_effort"),
                   "thinking missing": lambda s: s["llm"].pop("thinking_type"),
                   "missing part": lambda s: s.pop("llm")}
        for label, change in changes.items():
            with self.subTest(label=label):
                result, ports, _, evidence = run(lambda p, m, c, f=change: f(p.settings))
                self.assert_invalid(result, ports, evidence, "engine_settings_mismatch")
                self.assertNotIn("start_task", ports.calls)

    def test_output_language_stays_out_of_the_settings_hash_and_nothing_else_does(self):
        def conditions(change):
            result, *_ = run(lambda p, m, c, f=change: f(p.settings))
            self.assertEqual(result["status"], COMPLETE)
            return result["run_conditions"]
        korean = conditions(lambda s: None)
        english = conditions(lambda s: s["settings"].update(output_language="en"))
        self.assertEqual(english["output_language"], "en")
        self.assertEqual(english["engine_settings_sha256"], korean["engine_settings_sha256"])
        other = conditions(lambda s: s["settings"].update(llm_record=True))
        self.assertNotEqual(other["engine_settings_sha256"], korean["engine_settings_sha256"])

    def test_missing_or_malformed_output_language_invalidates_before_the_task(self):
        changes = {"없음": lambda s: s["settings"].pop("output_language"),
                   "문자열 아님": lambda s: s["settings"].update(output_language=1),
                   "대문자": lambda s: s["settings"].update(output_language="KO"),
                   "빈 문자열": lambda s: s["settings"].update(output_language=""),
                   "지역 표기": lambda s: s["settings"].update(output_language="ko-KR")}
        for label, change in changes.items():
            with self.subTest(label=label):
                result, ports, _, evidence = run(lambda p, m, c, f=change: f(p.settings))
                self.assert_invalid(result, ports, evidence, "engine_settings_failed")
                self.assertNotIn("start_task", ports.calls)

    def test_settings_go_in_before_the_snapshot_that_checks_them(self):
        result, ports, *_ = run()
        self.assertEqual(result["status"], COMPLETE)
        applied = ports.calls.index("apply_engine_settings")
        self.assertLess(ports.calls.index("scoreboard:pre"), applied)
        self.assertLess(applied, ports.calls.index("engine_settings"))
        self.assertLess(ports.calls.index("engine_settings"), ports.calls.index("start_task"))

    def test_settings_failure_invalidates_before_the_task(self):
        def fail(ports, meter, clock):
            ports.apply_engine_settings = lambda: (_ for _ in ()).throw(EngineAPIError("engine_settings_apply_http_500"))
        result, ports, _, evidence = run(mutate=fail)
        self.assert_invalid(result, ports, evidence, "engine_settings_apply_failed")
        self.assertNotIn("start_task", ports.calls)

    def test_host_spec_must_be_complete(self):
        for label, change in {"missing": lambda h: h.pop("kernel"), "empty model": lambda h: h.update(cpu_model=""),
                              "zero cpus": lambda h: h.update(logical_cpus=0),
                              "bad id": lambda h: h.update(machine_id_sha256="x")}.items():
            with self.subTest(label=label):
                result, ports, _, evidence = run(lambda p, m, c, f=change: f(p.host))
                # 컨테이너를 띄우기 전에 멈추므로 내릴 것도 없다.
                self.assert_invalid(result, ports, evidence, "host_spec_failed", down=False)
                self.assertNotIn("up", ports.calls)

    def test_gateway_sampling_must_equal_the_declaration(self):
        result, ports, _, evidence = run(mutate_gateway=lambda g: g.marker["sampling"].update(temperature=0.7))
        self.assert_invalid(result, ports, evidence, "llm_sampling_mismatch")

    def test_large_integer_seed_mismatch_is_not_signed(self):
        # 선언 seed 2^53+1. 게이트웨이가 2^53을 넣었으면 float로 같아 보여도 무효이고 서명하지 않는다.
        preflight, payload = configuration(), runner_config()
        for name in ("baseline", "ours"):
            preflight[name]["seed"] = 2 ** 53 + 1
        config = parse_runner_config(payload)
        spec = build_spec(config, plan_run(config, preflight, "ours", "ours-1"), preflight, "t" * 64, "우리@35b", 0)
        self.assertEqual(spec.llm_sampling["seed"], 2 ** 53 + 1)
        self.assertIsNone(spec.fault_stall_seconds)  # 멈춤 무효 판정 T는 설정 run 칸에서만 온다
        payload["run"]["fault_stall_seconds"] = 180
        judged = parse_runner_config(payload)
        self.assertEqual(build_spec(judged, plan_run(judged, preflight, "ours", "ours-1"), preflight, "t" * 64, "우리@35b",
                                    0).fault_stall_seconds, 180)
        result, ports, _, evidence = run(spec=spec, mutate_gateway=lambda g: g.marker.update(
            sampling=dict(spec.llm_sampling)))
        self.assertEqual((result["status"], ports.sign_calls), (COMPLETE, 2))
        result, ports, _, evidence = run(spec=spec, mutate_gateway=lambda g: g.marker.update(
            sampling=dict(spec.llm_sampling, seed=2 ** 53)))
        self.assert_invalid(result, ports, evidence, "llm_sampling_mismatch")
        self.assertEqual(ports.sign_calls, 0)

    def test_no_settle_without_cut_requests(self):
        slept = []
        result, _, _, evidence = run(lambda p, m, c: setattr(c, "sleep", lambda s: slept.append(s)))
        self.assertEqual(result["status"], COMPLETE)
        self.assertNotIn(2, slept)
        summary = evidence.files["meter-summary.json"]
        # 정책 값은 남고 적용 대기만 0이다.
        self.assertEqual((summary["post_settle_seconds"], summary["post_settle_applied_seconds"]), (2, 0))
        drain = next(row for row in evidence.files["isolation-evidence.json"]["rows"] if row["kind"] == "drain")
        self.assertEqual((drain["settle_seconds"], drain["settle_applied_seconds"]), (2, 0))

    def test_cut_count_must_match_the_meter_rows(self):
        def mismatch(p, m, c):
            m.per_poll, m.drained_forwarded = 0, 2
            m.drained["forced_cancelled_requests"] = 1
            m.rows_override = [{"seq": 1, "kind": "request", "outcome": "completed"},
                               {"seq": 2, "kind": "request", "outcome": "completed"}]
        result, ports, _, evidence = run(mismatch)
        self.assert_invalid(result, ports, evidence, "meter_log_inconsistent")

    def test_boundary_changes_between_pre_and_post(self):
        def restart_target(networks, containers):
            next(c for c in containers if c["service"] == "target")["restart_count"] = 1
        result, ports, _, evidence = run(lambda p, m, c: setattr(p, "post_world", restart_target))
        self.assert_invalid(result, ports, evidence, "boundary_changed")

    def test_post_topology_violation(self):
        def attach_engine(networks, containers):
            target_net = next(n for n in networks if n["Labels"]["com.docker.compose.network"] == "target_net")
            target_net["Containers"]["1" * 64] = {"Name": "x", "IPv4Address": "172.31.0.9/16"}
        result, ports, _, evidence = run(lambda p, m, c: setattr(p, "post_world", attach_engine))
        self.assert_invalid(result, ports, evidence, "post_topology_violation")
        self.assertEqual(evidence.files["post-checks.json"]["topology_violations"],
                         ["network.target_net: MEMBERS_MISMATCH", "service.engine: ATTACHMENT_INCONSISTENT"])

    def test_meter_path_log_invalidates_the_run(self):
        # 공식 + 엔진 직접 배치(분리 배치 아님) + 경로 기록 있음 → 무효(2026-11-18 결정 (a)에서도 그대로)
        result, ports, _, evidence = run(lambda p, m, c: setattr(m, "path_log", True))
        self.assert_invalid(result, ports, evidence, "meter_path_log_enabled")

    def test_official_split_round_needs_the_path_log(self):
        # 2026-11-18 결정 (a): 공식 + 분리 배치 + 경로 기록 없음 → 무효, 있으면 완료이고 서명 조건에 분리 배치 표시·키 지문이 남는다.
        spec = dataclasses.replace(make_spec(), split=True, path_key_ref=PATH_KEY_REF)
        self.assertEqual(spec.purpose, "official")
        result, ports, _, evidence = run(spec=spec)
        self.assert_invalid(result, ports, evidence, "meter_path_log_missing")
        result, _ports, meter, evidence = run(lambda p, m, c: setattr(m, "path_log", True), spec=spec)
        self.assertEqual(result["status"], "complete", result)
        self.assertEqual(meter.path_rows_seen, meter.engine_rows())
        conditions = next(row for row in evidence.files["isolation-evidence.json"]["rows"] if row["kind"] == "run_conditions")
        self.assertEqual((conditions["purpose"], conditions["split"], conditions["path_key_ref"]), ("official", True, PATH_KEY_REF))
        self.assertNotIn("path_key_file", json.dumps(evidence.files))  # 키 값·경로는 근거에 없다

    def test_browser_acceptance_run_needs_the_path_log(self):
        spec = make_spec(purpose="browser_acceptance")
        result, ports, _, evidence = run(spec=spec)
        self.assert_invalid(result, ports, evidence, "meter_path_log_missing")
        result, _ports, meter, evidence = run(lambda p, m, c: setattr(m, "path_log", True), spec=spec)
        self.assertEqual(result["status"], "complete")
        # 내용은 drain 뒤 요청 기록과 맞춰 본다.
        self.assertEqual(meter.path_rows_seen, meter.engine_rows())
        conditions = next(row for row in evidence.files["isolation-evidence.json"]["rows"] if row["kind"] == "run_conditions")
        self.assertEqual((conditions["purpose"], conditions["path_key_ref"]), ("browser_acceptance", PATH_KEY_REF))

    def test_browser_acceptance_path_rows_must_use_the_checked_key(self):
        def other_key(p, m, c):
            m.path_log, m.path_key_ref = True, "f" * 16
        result, ports, _, evidence = run(other_key, spec=make_spec(purpose="browser_acceptance"))
        self.assert_invalid(result, ports, evidence, "meter_path_key_mismatch")

    def test_key_ref_only_on_acceptance_specs(self):
        payload = runner_config()
        config = parse_runner_config(payload)
        plan = plan_run(config, configuration(), "ours", "ours-1")
        with self.assertRaises(RunnerConfigError):
            build_spec(config, plan, configuration(), "t" * 64, "우리@35b", 0, path_key_ref=PATH_KEY_REF)
        accepted = parse_runner_config(payload | {"purpose": "browser_acceptance", "path_key_file": "/srv/eval/path.key"})
        with self.assertRaises(RunnerConfigError):
            build_spec(accepted, plan_run(accepted, configuration(), "ours", "ours-2"), configuration(), "t" * 64,
                       "우리@35b", 0)

    def test_browser_acceptance_path_log_must_match_the_requests(self):
        from runner_evidence import EvidenceError

        def broken(p, m, c):
            m.path_log = True
            m.path_rows_error = EvidenceError("meter_path_log_invalid")
        result, ports, _, evidence = run(broken, spec=make_spec(purpose="browser_acceptance"))
        self.assert_invalid(result, ports, evidence, "meter_path_log_invalid")
        # 공식 회차는 내용을 읽지 않는다. 기록이 있는 것만으로 무효다.
        result, ports, meter, evidence = run(broken)
        self.assert_invalid(result, ports, evidence, "meter_path_log_enabled")
        self.assertIsNone(meter.path_rows_seen)

    def test_meter_and_observer_records_must_agree(self):
        result, ports, _, evidence = run(lambda p, m, c: setattr(m, "observer_extra", 1))
        self.assert_invalid(result, ports, evidence, "observer_count_mismatch")
        result, ports, _, evidence = run(lambda p, m, c: setattr(m, "rows_override", [
            {"seq": 2, "kind": "request", "outcome": "completed"}]))
        self.assert_invalid(result, ports, evidence, "meter_log_inconsistent")

    def test_meter_sequence_and_count_checked_separately(self):
        def gap(p, m, c):
            # 전달 건수는 drained와 같지만 순번 2가 빠짐(기록 유실)
            m.rows_override = [{"seq": 1, "kind": "request", "outcome": "completed"},
                               {"seq": 3, "kind": "request", "outcome": "completed"}]
            m.drained_forwarded = 2
        result, ports, _, evidence = run(gap)
        self.assert_invalid(result, ports, evidence, "meter_log_inconsistent")

        def count(p, m, c):
            # 순번은 완결이지만 drained 마커의 전달 건수와 다름
            m.rows_override = [{"seq": i, "kind": "request", "outcome": "completed"} for i in (1, 2, 3)]
            m.drained_forwarded = 5
        result, ports, _, evidence = run(count)
        self.assert_invalid(result, ports, evidence, "meter_log_inconsistent")

    def test_host_conditions_block_the_run(self):
        from runner_checks import Listener
        result, ports, _, evidence = run(lambda p, m, c: setattr(p, "listeners", frozenset({Listener("0.0.0.0", 8080)})))
        self.assert_invalid(result, ports, evidence, "pre_host_condition_violation")
        self.assertEqual(evidence.files["pre-checks.json"]["host_violations"], ["host.listen.0.0.0.0:8080: NOT_ALLOWED"])
        foreign = {"id": "a" * 64, "project": "dev", "service": "web", "image": "x", "running": True,
                   "started_at": "t", "restart_count": 0, "ports": {"80/tcp": [{"HostIp": "0.0.0.0", "HostPort": "80"}]},
                   "networks": {}, "network_mode": "bridge", "pid_mode": ""}
        result, ports, _, evidence = run(lambda p, m, c: setattr(p, "running", [foreign]))
        self.assert_invalid(result, ports, evidence, "pre_host_condition_violation")
        # 구간 전부터 대상 netns를 같이 쓰던 컨테이너(망 이벤트·망 구성원에 안 보임)
        target = next(x for x in raw_world()[1] if x["service"] == "target")["id"]
        shared = dict(foreign, ports=None, network_mode="container:" + target)
        result, ports, _, evidence = run(lambda p, m, c: setattr(p, "running", [shared]))
        self.assert_invalid(result, ports, evidence, "pre_host_condition_violation")
        self.assertEqual(evidence.files["pre-checks.json"]["host_violations"],
                         ["host.container.aaaaaaaaaaaa: SHARES_NETWORK_NAMESPACE"])

    def test_llm_provider_conditions_decide_the_run(self):
        cases = [
            (lambda g: setattr(g, "marker", llm_marker(generations=[llm_generation("g", provider="Other")])),
             "llm_provider_mismatch"),
            (lambda g: setattr(g, "marker", llm_marker(generations=[llm_generation("g", attempts=[])])),
             "llm_fallback_unverifiable"),
            (lambda g: setattr(g, "marker", llm_marker(generations=[llm_generation("g", status="unverified")])),
             "llm_generation_unverified"),
            (lambda g: setattr(g, "marker", llm_marker(provider="other-provider")), "llm_pin_mismatch"),
            (lambda g: setattr(g, "marker", llm_marker(log_complete=False)), "llm_log_incomplete"),
            # 엔진이 샘플링 칸을 보내 게이트웨이가 거부했다: B·O 같은 조건 전제가 깨진 회차(4-4).
            (lambda g: setattr(g, "marker", llm_marker(rejected_requests=1, rejected_sampling=1)), "llm_sampling_rejected"),
            (lambda g: setattr(g, "marker", {"role": "llm-gateway"}), "llm_marker_invalid"),
            (lambda g: setattr(g, "verified", lambda: None), "llm_unverified"),
            (lambda g: setattr(g, "verified", lambda: (_ for _ in ()).throw(OSError("x"))), "llm_read_failed"),
        ]
        for mutate, reason in cases:
            with self.subTest(reason=reason):
                result, ports, _, evidence = run(mutate_gateway=mutate)
                self.assert_invalid(result, ports, evidence, reason)
                self.assertNotIn("findings", ports.calls)  # LLM 조건이 확인돼야 findings로 간다

    def test_llm_reasons_are_all_kept_in_evidence(self):
        bad = llm_marker(log_complete=False, generations=[llm_generation("g", provider="Other")])
        result, ports, _, evidence = run(mutate_gateway=lambda g: setattr(g, "marker", bad))
        self.assertEqual(result["reasons"], ["llm_log_incomplete"])
        self.assertEqual(evidence.files["llm-summary.json"]["reasons"], ["llm_log_incomplete", "llm_provider_mismatch"])

    def test_project_exists_or_image_mismatch_never_touches_compose(self):
        result, ports, _, evidence = run(lambda p, m, c: setattr(p, "preexisting", lambda: p._call("preexisting") or True))
        self.assert_invalid(result, ports, evidence, "project_exists", down=False)
        self.assertNotIn("up", ports.calls)

        def other_image(p, m, c):
            p.image_ids = lambda: dict(p.spec.image_ids, target="sha256:" + "f" * 64)
        result, ports, _, evidence = run(other_image)
        self.assert_invalid(result, ports, evidence, "image_id_mismatch", down=False)

    def test_subnet_overlap_stops_before_compose_up(self):
        # 탐색 분리 배치 결정안 §2: 회차가 만들 고정 대역이 호스트의 기존 Docker 망과 겹치면 아무것도 띄우지 않는다.
        # 2026-11-16에 같은 머신의 다른 스택이 제품 기본 대역을 쓰고 있었다.
        def taken(p, m, c):
            p.planned = ["172.31.247.0/24", "10.250.0.0/24"]
            p.host_nets = ["172.17.0.0/16", "172.31.0.0/16", "192.168.9.0/24", "fd00::/64"]
        result, ports, _, evidence = run(taken)
        self.assert_invalid(result, ports, evidence, "subnet_overlap", down=False)
        self.assertNotIn("up", ports.calls)
        check = evidence.files["subnet-check.json"]
        self.assertEqual(check["planned"], ["172.31.247.0/24", "10.250.0.0/24"])
        # 겹친 쌍만 남긴다. 겹치지 않는 다른 망(172.17·192.168.9·IPv6)은 근거에 남기지 않는다.
        self.assertEqual(check["overlaps"], [{"planned": "172.31.247.0/24", "existing": "172.31.0.0/16"}])
        self.assertNotIn("192.168.9.0/24", json.dumps(check))

    def test_subnet_check_failure_or_no_fixed_subnet(self):
        def broken(p, m, c):
            def fail():
                p._call("subnets:planned")
                raise ValueError("/secret/path compose output")
            p.planned_subnets = fail
        result, ports, _, evidence = run(broken)
        self.assert_invalid(result, ports, evidence, "subnet_check_failed", down=False)
        self.assertNotIn("up", ports.calls)
        self.assertNotIn("subnet-check.json", evidence.files)
        # 고정 대역이 없는 회차(Docker가 빈 대역을 고름)는 겹칠 것이 없어 그대로 띄운다.
        result, ports, _, evidence = run(lambda p, m, c: setattr(p, "planned", []))
        self.assertEqual(result["status"], COMPLETE)
        self.assertEqual(evidence.files["subnet-check.json"]["overlaps"], [])

    def test_tool_tree_failure_stops_before_compose_up(self):
        def broken(p, m, c):
            def fail():
                p._call("tool_tree")
                raise ValueError("/path/that/must/not/leak")
            p.tool_tree = fail
        result, ports, _, evidence = run(broken)
        self.assert_invalid(result, ports, evidence, "tool_tree_failed", down=False)
        self.assertNotIn("up", ports.calls)

    def test_running_container_image_must_match(self):
        def swap(networks, containers):
            next(c for c in containers if c["service"] == "engine")["image"] = "sha256:" + "f" * 64
        result, ports, _, evidence = run(lambda p, m, c: setattr(p, "post_world", swap))
        self.assert_invalid(result, ports, evidence, "post_topology_violation")

    def test_gateway_and_api_front_images_are_checked(self):
        for service in ("eval-llm-gw", "eval-api"):
            def swap(networks, containers, service=service):
                next(c for c in containers if c["service"] == service)["image"] = "sha256:" + "f" * 64
            result, ports, _, evidence = run(lambda p, m, c: setattr(p, "post_world", swap))
            with self.subTest(service=service):
                self.assert_invalid(result, ports, evidence, "post_topology_violation")
                self.assertIn(f"service.{service}: IMAGE_MISMATCH", evidence.files["post-checks.json"]["image_violations"])

    def test_down_failure_after_success_is_invalid_and_unsigned(self):
        result, ports, _, evidence = run(failing("down"))
        self.assert_invalid(result, ports, evidence, "down_failed")
        result, ports, _, evidence = run(lambda p, m, c: (p.fail.__setitem__("findings", RuntimeError()),
                                                          p.fail.__setitem__("down", RuntimeError())))
        self.assert_invalid(result, ports, evidence, ["findings_failed", "down_failed"])

    def test_sign_failure_is_invalid(self):
        # 서명은 v1.1 러너 기록 → 결과 기록 순서. 어느 쪽이 실패해도 무효이고 서명된 결과는 없다.
        result, ports, _, evidence = run(lambda p, m, c: setattr(p, "sign_fail_at", 1))
        self.assertEqual((result["status"], result["reasons"]), (INVALID, ["record_sign_failed"]))
        self.assertEqual(ports.calls[-2:], ["down", "sign"])
        self.assertNotIn("run-record.json", evidence.files)
        result, ports, _, evidence = run(lambda p, m, c: setattr(p, "sign_fail_at", 2))
        self.assertEqual((result["status"], result["reasons"]), (INVALID, ["sign_failed"]))
        self.assertEqual(ports.calls[-3:], ["down", "sign", "sign"])

    def test_interrupt_still_downs_and_records(self):
        spec = make_spec()
        ports = FakePorts(spec)
        ports.fail["start_task"] = KeyboardInterrupt()
        evidence = FakeEvidence()
        with self.assertRaises(KeyboardInterrupt):
            execute_run(spec, ports, FakeMeter(ports), FakeGateway(ports), evidence, FakeClock().clock())
        self.assertEqual(evidence.files[RESULT_NAME]["reasons"], ["interrupted"])
        self.assertEqual(ports.calls[-1], "down")

    def test_window_violations_invalidate_with_evidence(self):
        network = {"Type": "network", "Action": "connect", "Actor": {"ID": "n" * 64, "Attributes": {}}}

        def attach(p, m, c):
            # 엔진을 대상 망에 붙인 이벤트(스모크 고장 주입과 같은 모양). 망 ID는 pre 스냅샷에서 가져온다.
            target = next(n for n in raw_world()[0] if n["Labels"]["com.docker.compose.network"] == "target_net")
            engine = next(x for x in raw_world()[1] if x["service"] == "engine")
            p.events_list = [dict(network, Actor={"ID": target["Id"], "Attributes": {"container": engine["id"]}},
                                  timeNano=4_000_000_000_000_000_000)]
        cases = {
            "window_boundary_changed": attach,
            "window_host_condition_violation": lambda p, m, c: setattr(
                p, "watch_stopped", (0.0, 1.0, [WatchSample(0.5, ("host.listen.0.0.0.0:3000: NOT_ALLOWED",), None)])),
            "window_host_watch_gap": lambda p, m, c: setattr(p, "watch_stopped", (0.0, 100.0, [WatchSample(0.5, (), None)])),
            "window_events_incomplete": lambda p, m, c: setattr(p, "events_complete", False),
        }
        for code, mutate in cases.items():
            with self.subTest(code=code):
                result, ports, _, evidence = run(mutate)
                self.assert_invalid(result, ports, evidence, code)
                self.assertEqual(result["failed_step"], code)
                self.assertEqual(evidence.files["window-watch.json"]["reasons"][0], code)
                self.assertNotIn("findings", ports.calls)  # 구간이 깨진 회차는 그 뒤로 진행하지 않는다

    def test_expected_window_events_keep_the_run_complete(self):
        # 실제 회차에 늘 생기는 이벤트: 계측기·게이트웨이 seal(USR1)과 engine-db healthcheck. 이것만으로 무효가 되면 안 된다.
        from runner_window import ENGINE_DB_HEALTHCHECK

        late = 4_000_000_000_000_000_000  # 구간 안(가짜 시계 기준 한참 뒤)

        def normal(p, m, c):
            ids = {x["service"]: x["id"] for x in raw_world()[1]}
            p.events_list = [
                {"Type": "container", "Action": "kill", "Actor": {"ID": ids["eval-meter"], "Attributes": {"signal": "10"}},
                 "timeNano": late},
                {"Type": "container", "Action": "kill", "Actor": {"ID": ids["eval-llm-gw"], "Attributes": {"signal": "10"}},
                 "timeNano": late},
                {"Type": "container", "Action": "exec_create: " + ENGINE_DB_HEALTHCHECK,
                 "Actor": {"ID": ids["engine-db"], "Attributes": {"execID": "h1"}}, "timeNano": late},
                {"Type": "container", "Action": "exec_die", "Actor": {"ID": ids["engine-db"], "Attributes": {"execID": "h1"}},
                 "timeNano": late},
                {"Type": "container", "Action": "health_status: healthy", "Actor": {"ID": ids["engine-db"]},
                 "timeNano": late},
            ]
        result, ports, _, evidence = run(normal)
        self.assertEqual(result["status"], COMPLETE)
        self.assertEqual(evidence.files["window-watch.json"]["docker_events"]["boundary_events"], [])
        self.assertEqual(result["window"]["events"]["event_count"], 5)
        self.assertEqual(ports.probe_phases, ["pre", "post"])
        self.assertEqual(evidence.files["post-probe.json"]["container_id"], PROBE_IDS["post"])

    def test_only_the_runner_post_probe_may_start_a_container_in_the_window(self):
        # 구간 중 러너가 띄운 post probe(cidfile ID)의 생성·시작은 허용, 그 밖의 컨테이너 생성은 namespace 공유
        # 가능성이 있어 무효. 엔진 netns를 같이 쓰는 probe와 같은 모양(망 이벤트 없음)이다.
        late = 4_000_000_000_000_000_000

        def starts(container_id):
            return [{"Type": "container", "Action": action, "Actor": {"ID": container_id, "Attributes": {}},
                     "timeNano": late} for action in ("create", "attach", "start", "die", "destroy")]

        result, _, _, evidence = run(lambda p, m, c: setattr(p, "events_list", starts(PROBE_IDS["post"])))
        self.assertEqual(result["status"], COMPLETE)
        self.assertEqual(evidence.files["window-watch.json"]["docker_events"]["runner_container_events"], 5)
        result, ports, _, evidence = run(lambda p, m, c: setattr(p, "events_list", starts("f" * 64)))
        self.assert_invalid(result, ports, evidence, "window_boundary_changed")
        self.assertEqual(evidence.files["window-watch.json"]["docker_events"]["boundary_events"],
                         [{"type": "container", "action": "create", "service": "foreign"},
                          {"type": "container", "action": "start", "service": "foreign"}])

    def test_window_failures_of_the_watch_itself(self):
        for name, code in (("watch:start", "window_watch_failed"), ("watch:stop", "window_watch_failed"),
                           ("events:start", "window_events_failed"), ("events:stop", "window_events_failed")):
            with self.subTest(step=name):
                result, ports, _, evidence = run(failing(name))
                self.assert_invalid(result, ports, evidence, code)

    def test_watch_is_stopped_even_when_the_run_fails_midway(self):
        result, ports, _, _ = run(failing("start_task"))
        self.assertEqual(result["reasons"], ["task_start_failed"])
        self.assertEqual(ports.watch_stops, 1)
        self.assertEqual(len(ports.events_stops), 1)  # 스트림 프로세스도 남기지 않는다
        self.assertEqual(ports.calls[-3:], ["watch:stop", "events:stop", "down"])

    def test_events_window_covers_pre_to_post(self):
        result, ports, _, evidence = run()
        self.assertRegex(ports.events_since, r"\A\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{9}Z\Z")
        record = evidence.files["window-watch.json"]
        # 스트림은 구간 시작보다 healthcheck timeout+여유만큼 앞서 열고, 끝은 post 뒤 시각까지 받는다.
        start = datetime.fromisoformat(record["start"].replace("Z", "+00:00")[:26] + "+00:00")
        since = datetime.fromisoformat(ports.events_since.replace("Z", "")[:26] + "+00:00")
        self.assertEqual((start - since).total_seconds(), record["lookback_seconds"])
        self.assertEqual(record["lookback_seconds"], 3.0)  # health.timeout 2s + 1
        self.assertGreater(ports.events_stops[0], 0)
        self.assertEqual(result["window"]["events"], {"event_count": 0, "kinds": {}, "complete": True})
        self.assertEqual(result["window"]["host_watch"]["samples"], 1)
        self.assertEqual(evidence.files["window-watch.json"]["reasons"], [])

    def test_upgraded_stream_rows_are_forwarded_requests(self):
        # 계측기가 drain 마커에 센 전달 2건 = request 1 + stream 1. rejected는 빼고 대조해야 완료다.
        def mixed(p, m, c):
            m.per_poll = 0
            m.rows_override = [{"seq": 1, "kind": "request", "outcome": "completed"},
                               {"seq": 2, "kind": "stream", "outcome": "completed"},
                               {"seq": 3, "kind": "rejected", "outcome": "rejected_after_seal"}]
            m.drained_forwarded = 2
        result, _, _, evidence = run(mixed)
        self.assertEqual(result["status"], COMPLETE)
        self.assertEqual(evidence.files["meter-summary.json"]["forwarded_requests"], 2)
        result, _, _, _ = run(lambda p, m, c: (mixed(p, m, c), setattr(m, "rows_override", m.rows_override + [
            {"seq": 4, "kind": "upgrade", "outcome": "completed"}])))
        self.assertEqual(result["reasons"], ["meter_log_inconsistent"])

    def test_failed_step_names_the_failing_check(self):
        # 근거를 쓴 뒤 점검 결과로 실패해도 마지막 단계(근거 쓰기)가 아니라 실패한 점검이 남는다(스모크에서 발견).
        cases = ((lambda p, m, c: p.probe_status.__setitem__("pre", "invalid"), "pre_probe_invalid"),
                 (lambda p, m, c: setattr(m, "pre_forwarded", 1), "pre_requests_nonzero"))
        for mutate, code in cases:
            with self.subTest(code=code):
                result, _, _, _ = run(mutate)
                self.assertEqual((result["reasons"], result["failed_step"]), ([code], code))

    def test_unexpected_error_still_recorded(self):
        # 순서 코드 안에서 port가 아닌 곳의 예외(여기선 drained 마커 모양 이상)도 무효 기록·down으로 끝난다.
        result, ports, _, evidence = run(lambda p, m, c: setattr(m, "marker", lambda name: ["not", "dict"]))
        self.assertEqual(result["reasons"], ["unexpected_error"])
        self.assertEqual(result["failed_step"], "meter_read_failed")
        self.assertEqual(ports.calls[-1], "down")


def observation_body(opaque: bool, *, changed: bool = False, stamp: str = "2026-11-16T00:00:00Z",
                     indent: int | None = 2) -> bytes:
    """관측 응답 본문. 점수판이면 GT key 행(갱신 시각 칸 포함), opaque면 앱 응답 모양의 임의 바이트다.

    changed면 대상 상태가 다른 본문이다(점수판은 첫 key가 해결됨, opaque는 다른 바이트).
    """
    if opaque:
        # 크기가 같은 다른 바이트다(크기만으로 갈리지 않게).
        return b'{"users":[{"username":"name2"}]}' if changed else b'{"users":[{"username":"name1"}]}'
    from ground_truth import bac_category, core_gt
    keys = sorted({challenge.key for challenge in core_gt() + bac_category()})
    rows = [{"key": key, "solved": changed and key == keys[0], "updatedAt": stamp} for key in keys]
    return json.dumps({"data": rows}, indent=indent).encode()


def stored_snapshot(body: bytes):
    """네트워크 수집만 대신하고 저장은 실제 write_snapshot으로 한다(실제 봉투·raw.json 모양)."""
    from snapshot_collector import CollectedSnapshot
    from snapshot_writer import write_snapshot

    def collect(endpoint, run_directory, phase, context, *, opaque):
        artifacts = write_snapshot(run_directory, phase, body, context, max_bytes=endpoint.max_bytes, opaque=opaque)
        return CollectedSnapshot(artifacts, "2026-11-16T00:00:01+00:00", "2026-11-16T00:00:02+00:00")
    return collect


def board_for(config, plan, directory, target_id: str, engine_id: str) -> dict:
    ports = DockerPorts(config, plan, directory, docker=None, findings=dict, start=lambda: "1", settings=dict)
    return ports.scoreboard("pre", {"services": {"target": {"id": target_id}, "engine": {"id": engine_id}}})


class TestInitialStateFollowsTheTargetNotTheRunIdentity(unittest.TestCase):
    """보존 조건의 시작 상태 지문은 회차 신원(run_id·대상/엔진 컨테이너 ID)을 빼고 대상 상태만 본다.

    수집 저장·port·짝 대조는 실제 구현이다. 정규화 봉투 hash를 쓰던 때는 상태가 같은 짝도 대조에서 멈췄다
    (2026-11-16 VAmPI e2-legacy 파일럿, preservation_conditions_mismatch).
    """

    def boards(self, observer_format: str, bodies: dict) -> dict:
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary) / "runs"
            root.mkdir(mode=0o700)
            os.chmod(root, 0o700)
            config = parse_runner_config(runner_config() | {"runs_root": str(root), "observer_format": observer_format})
            out = {}
            for index, (name, body) in enumerate(bodies.items(), 1):
                run_id = f"ours-{index}"
                plan = plan_run(config, configuration(), "ours", run_id)
                with patch.object(runner, "collect_snapshot", side_effect=stored_snapshot(body)):
                    out[name] = board_for(config, plan, create_run_directory(root, run_id),
                                          format(index, "x") * 64, format(index + 8, "x") * 64)
            return out

    def pair_verdict(self, baseline_state: str, improved_state: str) -> str:
        from preservation_record import PreservationRecordError, build_payload, validate_series
        from test_preservation_record import SignedFixture, conditions, options
        fixture = SignedFixture()
        fixture.setUp()
        self.addCleanup(fixture.doCleanups)
        records = []
        for side, state in (("baseline", baseline_state), ("ours", improved_state)):
            # 이 러너가 발행하는 배치(원본 직접·e2-legacy)와 같은 본 입구 원자료로 짝을 만든다.
            _, meter, _ = fixture.fixture("baseline", 0)
            layout = {} if side == "baseline" else {"layout": "e2-legacy/v1", "diagnosis_policy_sha256": None}
            payload = build_payload(meter=meter, options=options(), run_id=f"{side}-pair", side=side, repeat_index=0,
                                    engine_source_sha=("a" if side == "baseline" else "b") * 40,
                                    engine_image_id="sha256:" + ("a" if side == "baseline" else "b") * 64,
                                    conditions=conditions(side, initial_state_sha256=state, **layout),
                                    stop_reason="request_budget")
            records.append(payload)  # 서명 확인 뒤 load_record가 돌려주는 것과 같은 모양(서명 칸 없음)
        try:
            validate_series([records[0]], [records[1]], request_budget=3, read_only=False)
        except PreservationRecordError as exc:
            return str(exc)
        return "ok"

    def test_same_target_state_matches_and_a_different_state_mismatches(self):
        cases = (("challenge_scoreboard", False, observation_body(False, stamp="2026-11-16T00:00:00Z", indent=2),
                  observation_body(False, stamp="2026-11-16T09:59:59Z", indent=None)),
                 ("opaque", True, observation_body(True), observation_body(True)))
        for observer_format, opaque, first, second in cases:
            with self.subTest(observer_format):
                changed = observation_body(opaque, changed=True)
                boards = self.boards(observer_format, {"a": first, "b": second, "c": changed})
                a, b, c = boards["a"], boards["b"], boards["c"]
                # 봉투는 회차 신원 때문에 다르다(이전 계산이 짝을 막은 이유).
                self.assertNotEqual(a["normalized"]["sha256"], b["normalized"]["sha256"])
                self.assertEqual(self.pair_verdict(a["normalized"]["sha256"], b["normalized"]["sha256"]),
                                 "preservation_conditions_mismatch")
                # 대상 상태가 같으면 신원·갱신 시각·직렬화가 달라도 같은 지문이고 짝 대조를 지난다.
                self.assertEqual(a["state_sha256"], b["state_sha256"])
                self.assertEqual(self.pair_verdict(a["state_sha256"], b["state_sha256"]), "ok")
                # 대상 상태가 다르면 지문이 다르고 짝 대조가 멈춘다.
                self.assertNotEqual(a["state_sha256"], c["state_sha256"])
                self.assertEqual(self.pair_verdict(a["state_sha256"], c["state_sha256"]), "preservation_conditions_mismatch")

    def test_opaque_observation_record_must_have_the_collector_shape(self):
        with tempfile.TemporaryDirectory() as temporary:
            phase = Path(temporary) / "pre"
            phase.mkdir(mode=0o700)
            for raw in ({"format": "other/v1", "sha256": "a" * 64, "bytes": 3}, {"sha256": "a" * 64, "bytes": 3},
                        {"format": runner.OPAQUE_OBSERVATION_FORMAT, "sha256": "A" * 64, "bytes": 3},
                        {"format": runner.OPAQUE_OBSERVATION_FORMAT, "sha256": "a" * 64, "bytes": 0}):
                with self.subTest(raw=sorted(raw)):
                    path = phase / "raw.json"
                    path.write_text(json.dumps(raw))
                    path.chmod(0o600)
                    with self.assertRaises(Exception):
                        runner.snapshot_state_sha256(phase, True, {})
                    path.unlink()


class TestIsolationOfRunDirectory(unittest.TestCase):
    """절대규칙 7: scoreboard(GT)는 회차 디렉터리에만. 엔진 컨테이너에는 어떤 회차 디렉터리도 마운트되지 않는다."""

    def services_referencing(self, needle):
        found = set()
        for path in (COMPOSE_COMMON, COMPOSE_LLM_API, COMPOSE_LOCAL_LLM, COMPOSE_EVAL):
            section = service = None
            for line in _yaml_without_comments(Path(path).read_text(encoding="utf-8")).splitlines():
                if line and not line.startswith(" "):
                    section = line.split(":")[0]
                    continue
                match = re.fullmatch(r"  ([A-Za-z0-9_.-]+):.*", line)
                if section == "services" and match:
                    service = match.group(1)
                elif section == "services" and needle in line:
                    found.add(service)
        return found

    def test_evidence_dir_only_in_meter_and_observer(self):
        self.assertEqual(self.services_referencing("EVAL_EVIDENCE_DIR"), {"eval-meter", "eval-obs"})
        text = Path(COMPOSE_EVAL).read_text(encoding="utf-8")
        self.assertRegex(text, r"(?m)^  engine:\n(?:    .*\n)*?    volumes: !reset \[\]")

    def test_api_key_reaches_only_the_gateway(self):
        # 엔진·계측기·관측 front에는 API 키가 없다. 엔진은 자리값만 받는다(게이트웨이가 버린다).
        self.assertEqual(self.services_referencing("EVAL_LLM_API_KEY"), {"eval-llm-gw"})
        for name in ("OPENAI_API_KEY}", "ANTHROPIC_API_KEY", "${OPENAI_API_KEY"):
            self.assertEqual(self.services_referencing(name), set())
        self.assertEqual(self.services_referencing("EVAL_LLM_EVIDENCE_DIR"), {"eval-llm-gw"})

    def test_spec_expects_the_declared_sampling_for_each_backend(self):
        api_declared = configuration()
        config = parse_runner_config(runner_config())
        spec = build_spec(config, plan_run(config, api_declared, "ours", "ours-1"), api_declared, "t" * 64, "c", 0)
        self.assertEqual(spec.llm_sampling, {"temperature": api_declared["ours"]["temperature"],
                                             **api_declared["ours"]["sampling"], "seed": api_declared["ours"]["seed"]})
        local_declared = configuration()
        for side in ("baseline", "ours"):
            local_declared[side]["llm"] = local_llm()
            local_declared[side]["sampling"] = dict(LOCAL_SAMPLING)
        spec = build_spec(config, plan_run(config, local_declared, "ours", "ours-1"), local_declared, "t" * 64, "c", 0)
        self.assertEqual(spec.llm_sampling, {"temperature": local_declared["ours"]["temperature"],
                                             **LOCAL_SAMPLING, "seed": local_declared["ours"]["seed"]})

    def test_spec_expects_the_declared_serving_only_for_local(self):
        config = parse_runner_config(runner_config())
        api = configuration()
        self.assertIsNone(build_spec(config, plan_run(config, api, "ours", "ours-1"), api, "t" * 64, "c", 0).llm_serving)
        local = configuration()
        for side in ("baseline", "ours"):
            local[side]["llm"] = local_llm()
            local[side]["sampling"] = dict(LOCAL_SAMPLING)
        spec = build_spec(config, plan_run(config, local, "ours", "ours-1"), local, "t" * 64, "c", 0)
        self.assertEqual(spec.llm_serving, {"server_version": "0.32.6", "model_digest": "a" * 64, "context_length": 32768,
                                            "placement": "any"})
        # 시간 예산보다 짧으면 요청 공백 동안 모델이 내려갈 수 있다. 예산이 늘면 같이 늘어야 한다.
        declared = local["ours"]["time_budget_seconds"]
        self.assertGreater(spec.llm_keep_alive_seconds, declared)
        longer = copy.deepcopy(local)
        for side in ("baseline", "ours"):
            longer[side]["time_budget_seconds"] = declared + 100
        self.assertEqual(build_spec(config, plan_run(config, longer, "ours", "ours-1"), longer, "t" * 64, "c", 0)
                         .llm_keep_alive_seconds, spec.llm_keep_alive_seconds + 100)

    def test_keep_alive_covers_each_step_between_the_load_and_the_last_read(self):
        # 적재는 compose 기동보다 앞선다. 준비 단계가 길어도 첫 LLM 요청 전에 모델이 내려가면 안 된다.
        base = parse_runner_config(runner_config())
        before = runner._llm_keep_alive_seconds(base, 60)
        for name in ("compose_wait_seconds", "ready_timeout_seconds", "task_create_timeout_seconds",
                     "drain_timeout_seconds", "post_settle_seconds", "snapshot_timeout_seconds",
                     "llm_verify_timeout_seconds"):
            with self.subTest(name):
                changed = copy.deepcopy(base)
                changed.run[name] += 7
                self.assertEqual(runner._llm_keep_alive_seconds(changed, 60), before + 7)
        # 동찬 지적의 예: 예시 설정에서 준비 단계 상한만 510초인 경우에도 시간 예산을 더한 만큼 남아야 한다.
        slow = copy.deepcopy(base)
        slow.run.update(compose_wait_seconds=300, ready_timeout_seconds=180, task_create_timeout_seconds=30)
        self.assertGreater(runner._llm_keep_alive_seconds(slow, 60), 510 + 60)

    def test_gpu_placement_adds_the_gpu_side_reading_to_every_read(self):
        config = parse_runner_config(runner_config())
        local = configuration()
        for side in ("baseline", "ours"):
            local[side]["llm"] = local_llm() | {"placement": "gpu"}
            local[side]["sampling"] = dict(LOCAL_SAMPLING)
        ports = DockerPorts(config, plan_run(config, local, "ours", "ours-1"), None, docker=None, findings=dict,
                            start=lambda: "1", settings=dict)
        with patch.object(runner, "read_serving", return_value={"x": 1}), \
                patch.object(runner, "read_gpu_used_bytes", return_value=7) as gpu:
            for phase in ("pre", "task_start", "post"):
                self.assertEqual(ports.local_serving(phase, 900), {"x": 1, "gpu_used_bytes": 7})
        self.assertEqual(gpu.call_count, 3)

    def test_local_serving_reads_the_fixed_ip_and_loads_only_before_the_run(self):
        config = parse_runner_config(runner_config())
        local = configuration()
        for side in ("baseline", "ours"):
            local[side]["llm"] = local_llm()
            local[side]["sampling"] = dict(LOCAL_SAMPLING)
        ports = DockerPorts(config, plan_run(config, local, "ours", "ours-1"), None, docker=None, findings=dict,
                            start=lambda: "1", settings=dict)
        with patch.object(runner, "read_serving", return_value={"x": 1}) as read:
            # 개발용 회차(placement any)는 GPU 도구를 부르지 않는다.
            with patch.object(runner, "read_gpu_used_bytes") as gpu:
                self.assertEqual(ports.local_serving("pre", 900), {"x": 1, "gpu_used_bytes": None})
            gpu.assert_not_called()
            ports.local_serving("task_start", 900)
            ports.local_serving("post", 900)
        timeout = config.run["llm_load_timeout_seconds"]
        target = ("172.17.0.1", 11434, "example-model:fixed-tag", timeout)
        self.assertEqual(read.call_args_list[0].args, target)
        self.assertEqual([call.kwargs["keep_alive_seconds"] for call in read.call_args_list], [900, 900, None])
        with patch.object(runner, "unload_model") as unload:
            ports.local_unload()
        unload.assert_called_once_with(*target)

    def test_scoreboard_passes_the_configured_observer_format(self):
        for observer_format, opaque in (("challenge_scoreboard", False), ("opaque", True)):
            with self.subTest(observer_format), tempfile.TemporaryDirectory() as temporary:
                root = Path(temporary) / "runs"
                root.mkdir(mode=0o700)
                os.chmod(root, 0o700)
                config = parse_runner_config(runner_config() | {"runs_root": str(root), "observer_format": observer_format})
                plan = plan_run(config, configuration(), "ours", "ours-1")
                with patch.object(runner, "collect_snapshot", side_effect=stored_snapshot(observation_body(opaque))) as collect:
                    board_for(config, plan, create_run_directory(root, "ours-1"), "3" * 64, "1" * 64)
                self.assertIs(collect.call_args.kwargs["opaque"], opaque)
                spec = build_spec(config, plan, configuration(), "t" * 64, "c", 0)
                self.assertEqual(spec.observer_format, observer_format)

    def test_meter_mount_is_a_subdirectory_apart_from_scoreboards(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp, "runs")
            root.mkdir(mode=0o700)
            os.chmod(root, 0o700)
            config = parse_runner_config(runner_config() | {"runs_root": str(root)})
            plan = plan_run(config, configuration(), "ours", "ours-1")
            directory = create_run_directory(root, "ours-1")
            env = compose_environment(plan, directory)
            self.assertEqual(env["EVAL_EVIDENCE_DIR"], str(directory.meter))
            self.assertNotEqual(directory.meter, directory.run)
            self.assertNotIn(str(config.runner_key_path), "\n".join(env.values()))
            ports = DockerPorts(config, plan, directory, docker=None, findings=dict, start=lambda: "1", settings=dict)
            snapshot = {"services": {"target": {"id": "3" * 64}, "engine": {"id": "1" * 64}}}
            with patch.object(runner, "collect_snapshot") as collect, \
                    patch.object(runner, "read_private_json", return_value={"solved": {"k": False}}) as read:
                collect.return_value.artifacts.raw = {"path": "pre/raw.json"}
                collect.return_value.artifacts.normalized = {"path": "pre/normalized.json"}
                board = ports.scoreboard("pre", snapshot)
            # 해결 상태 맵은 회차 디렉터리의 정규화본에서 읽는다(계측기 마운트 밖).
            self.assertEqual(read.call_args[0], (directory.run / "pre", "normalized.json"))
            self.assertEqual(board["solved"], {"k": False})
            endpoint, run_directory, phase, _ = collect.call_args[0]
            self.assertEqual((run_directory, phase), (directory.run, "pre"))
            self.assertEqual(endpoint.origin, "http://127.0.0.1:18081")
            self.assertFalse(str(run_directory).startswith(str(directory.meter)))


class TestDockerPortsStateCopy(unittest.TestCase):
    def test_state_copy_uses_the_target_container_and_a_fresh_private_phase_directory(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp, "runs")
            root.mkdir(mode=0o700)
            os.chmod(root, 0o700)
            config = parse_runner_config(runner_config() | {"runs_root": str(root), "state": STATE})
            plan = plan_run(config, configuration(), "ours", "ours-1")
            directory = create_run_directory(root, "ours-1")
            ports = DockerPorts(config, plan, directory, docker="docker", findings=dict, start=lambda: "1",
                                settings=dict)
            snapshot = {"services": {"target": {"id": "3" * 64}, "engine": {"id": "1" * 64}}}
            with patch.object(runner, "copy_sqlite", return_value=Path("copy")) as copy_call:
                self.assertEqual(ports.state_copy("pre", snapshot), Path("copy"))
            self.assertEqual(copy_call.call_args[0],
                             ("docker", "3" * 64, "/app/data/target.sqlite", directory.state / "pre", 1 << 20))
            self.assertEqual(oct(os.stat(directory.state / "pre").st_mode & 0o777), "0o700")
            with self.assertRaises(FileExistsError):  # 같은 단계 디렉터리를 다시 쓰지 않는다
                ports.state_copy("pre", snapshot)


class TestDockerPortsToolTree(unittest.TestCase):
    def test_hashes_the_engine_image_of_this_side(self):
        tree = {"dpkg": {"curl": "7.88.1"}}
        for side in ("baseline", "ours"):
            with self.subTest(side), tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp, "runs")
                root.mkdir(mode=0o700)
                os.chmod(root, 0o700)
                config = parse_runner_config(runner_config() | {"runs_root": str(root)})
                plan = plan_run(config, configuration(), side, f"{side}-1")
                docker = SimpleNamespace(run_bounded=object())
                ports = DockerPorts(config, plan, create_run_directory(root, f"{side}-1"), docker=docker,
                                    findings=dict, start=lambda: "1", settings=dict)
                with patch.object(runner, "collect_tree", return_value=tree) as collect:
                    self.assertEqual(ports.tool_tree(), tree_sha256(tree))
                self.assertEqual(collect.call_args[0], (config.images[f"engine_{side}"].id, docker.run_bounded))


class TestDockerPortsStateMemory(unittest.TestCase):
    def test_uses_the_meter_image_target_port_and_required_only_before_the_run(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp, "runs")
            root.mkdir(mode=0o700)
            os.chmod(root, 0o700)
            config = parse_runner_config(runner_config() | {"runs_root": str(root), "state": STATE})
            plan = plan_run(config, configuration(), "ours", "ours-1")
            ports = DockerPorts(config, plan, create_run_directory(root, "ours-1"), docker="docker", findings=dict,
                                start=lambda: "1", settings=dict)
            snapshot = {"services": {"target": {"id": "3" * 64}, "engine": {"id": "1" * 64}}}
            for phase, required in (("pre", True), ("post", False)):
                with self.subTest(phase=phase), patch.object(runner, "memory_fingerprints", return_value=[]) as call:
                    ports.state_memory(phase, snapshot, b"k")
                    self.assertEqual(call.call_args[0], ("docker", config.images["meter"].id, "3" * 64,
                                                         config.state["memory"], config.ports["target"], os.geteuid(),
                                                         os.getegid(), b"k"))
                    self.assertEqual(call.call_args[1], {"required": required})


class TestDockerPortsStateTrees(unittest.TestCase):
    def test_required_only_before_the_run_and_uses_the_target_container(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp, "runs")
            root.mkdir(mode=0o700)
            os.chmod(root, 0o700)
            config = parse_runner_config(runner_config() | {"runs_root": str(root), "state": STATE})
            plan = plan_run(config, configuration(), "ours", "ours-1")
            ports = DockerPorts(config, plan, create_run_directory(root, "ours-1"), docker="docker", findings=dict,
                                start=lambda: "1", settings=dict)
            snapshot = {"services": {"target": {"id": "3" * 64}, "engine": {"id": "1" * 64}}}
            for phase, required in (("pre", True), ("post", False)):
                with self.subTest(phase=phase), patch.object(runner, "runtime_fingerprints", return_value={}) as call:
                    ports.state_trees(phase, snapshot, b"k")
                    self.assertEqual(call.call_args[0], ("docker", "3" * 64, ("/app/ftp",), 1 << 20, b"k"))
                    self.assertEqual(call.call_args[1], {"required": required})


class TestMainKeepsTheAdminPasswordInMemory(unittest.TestCase):
    """비밀번호는 getpass로 한 번 받아 작업 생성·findings 수집에만 넘긴다. argv·환경·docker 호출·출력에 없다."""

    def inputs(self, tmp, change=None, origin=None):
        from test_baseline_extract import vocabulary
        root = Path(tmp, "runs")
        root.mkdir(mode=0o700)
        os.chmod(root, 0o700)
        vocab = Path(tmp, "vocabulary.json")
        vocab.write_text(json.dumps(vocabulary()))
        payload = runner_config() | {"runs_root": str(root), "runner_key_path": str(Path(tmp, "k"))}
        payload["findings"] = dict(payload["findings"], vocabulary_path=str(vocab))
        if change:
            change(payload)
        preflight = configuration()
        if origin:
            for side in ("baseline", "ours"):
                preflight[side]["target_origin"] = origin
        config_path, preflight_path = Path(tmp, "runner.json"), Path(tmp, "preflight.json")
        config_path.write_text(json.dumps(payload))
        preflight_path.write_text(json.dumps(preflight))
        return root, ["--config", str(config_path), "--preflight", str(preflight_path), "--side", "ours",
                      "--condition", "우리@35b", "--repeat", "0"]

    def test_password_reaches_only_task_start_and_findings(self):
        import contextlib
        import io
        from test_runner_engine import PASSWORD
        with tempfile.TemporaryDirectory() as tmp:
            root, argv = self.inputs(tmp)
            seen = {}

            def fake_docker(executor, env, timeout):
                seen["docker_env"] = dict(env)
                return object()

            def fake_start(port, secret, request, timeout):
                seen["start"] = (port, secret.reveal(), request.sha256, timeout)
                return "17"

            def fake_collect(port, secret, settings, vocabulary_obj, digest, *, side, build_source):
                seen["collect"] = (port, secret.reveal(), side, build_source)
                return {"findings": []}

            def fake_execute(spec, ports, meter, gateway, evidence, clock):
                seen["spec_task"] = spec.task_request_sha256
                seen["task_id"] = ports.start_task()
                ports.findings()
                return {"run_id": spec.run_id, "status": INVALID, "reasons": ["x"]}

            out, err = io.StringIO(), io.StringIO()
            with patch.object(runner.getpass, "getpass", return_value=PASSWORD), \
                    patch.object(runner, "Docker", side_effect=fake_docker), \
                    patch.object(runner, "start_task", side_effect=fake_start), \
                    patch.object(runner, "collect_findings", side_effect=fake_collect), \
                    patch.object(runner, "execute_run", side_effect=fake_execute), \
                    contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
                code = runner.main(argv)
            self.assertEqual(code, 1)
            expected = task_request(runner_config()["task"], configuration()["ours"]["target_origin"])
            self.assertEqual(seen["start"], (18787, PASSWORD, expected.sha256, 20))
            self.assertEqual((seen["spec_task"], seen["task_id"]), (expected.sha256, "17"))
            self.assertEqual(seen["collect"], (18787, PASSWORD, "ours", "2" * 40))
            self.assertNotIn(PASSWORD, "\n".join(seen["docker_env"].values()))
            self.assertNotIn(PASSWORD, out.getvalue() + err.getvalue())
            self.assertNotIn(PASSWORD, "\n".join(os.environ.values()))
            for written in root.rglob("*"):
                if written.is_file():
                    self.assertNotIn(PASSWORD, written.read_text(errors="ignore"))

    def test_password_file_replaces_the_prompt_and_stays_in_memory(self):
        import contextlib
        import io
        from test_runner_engine import PASSWORD
        with tempfile.TemporaryDirectory() as tmp:
            root, argv = self.inputs(tmp)
            secret_file = Path(tmp, "admin.pw")
            secret_file.write_text(PASSWORD + "\n")
            secret_file.chmod(0o600)
            seen = {}

            def fake_start(port, secret, request, timeout):
                seen["start"] = secret.reveal()
                return "17"

            def fake_execute(spec, ports, meter, gateway, evidence, clock):
                ports.start_task()
                return {"run_id": spec.run_id, "status": INVALID, "reasons": ["x"]}

            out, err = io.StringIO(), io.StringIO()
            with patch.object(runner.getpass, "getpass") as ask, \
                    patch.object(runner, "Docker", return_value=object()), \
                    patch.object(runner, "start_task", side_effect=fake_start), \
                    patch.object(runner, "execute_run", side_effect=fake_execute), \
                    contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
                code = runner.main(argv + ["--admin-password-file", str(secret_file)])
            self.assertEqual(code, 1)
            ask.assert_not_called()
            # 끝 줄바꿈 하나만 뗀 값이 그대로 간다.
            self.assertEqual(seen["start"], PASSWORD)
            self.assertNotIn(PASSWORD, out.getvalue() + err.getvalue())
            for written in root.rglob("*"):
                if written.is_file():
                    self.assertNotIn(PASSWORD, written.read_text(errors="ignore"))

    def test_password_file_must_be_private_and_apart_from_runs_and_keys(self):
        import contextlib
        import io
        from test_runner_engine import PASSWORD

        def private(path, text=PASSWORD, mode=0o600):
            path.write_text(text)
            path.chmod(mode)
            return path

        def readable(tmp):
            return private(Path(tmp, "admin.pw"), mode=0o644)

        def linked(tmp):
            target = private(Path(tmp, "real.pw"))
            Path(tmp, "admin.pw").symlink_to(target)
            return Path(tmp, "admin.pw")

        def inside_runs(tmp):
            return private(Path(tmp, "runs", "admin.pw"))

        def runner_key(tmp):
            return private(Path(tmp, "k"))

        def directory(tmp):
            path = Path(tmp, "admin.pw")
            path.mkdir(mode=0o700)
            path.chmod(0o600)  # 권한 칸만 맞춘 빈 디렉터리: 일반 파일 검사만 거른다
            return path

        def secrets_env(tmp):
            return private(Path(tmp, "eval.secrets.env"))

        def too_long(tmp):
            return private(Path(tmp, "admin.pw"), text="a" * (4 * 1024 + 2))

        def control(tmp):
            return private(Path(tmp, "admin.pw"), text=PASSWORD + "\r\n")

        cases = ((readable, "engine_password_file_untrusted"), (linked, "engine_password_file_unreadable"),
                 (lambda tmp: Path(tmp, "missing.pw"), "engine_password_file_unreadable"),
                 (inside_runs, "admin_password_file: INSIDE_RUNS_ROOT"),
                 (runner_key, "admin_password_file: SAME_AS_RUNNER_KEY"),
                 (secrets_env, "admin_password_file: SAME_AS_SECRETS_FILE"),
                 (directory, "engine_password_file_untrusted"),
                 (too_long, "engine_password_file_invalid"), (control, "engine_password_invalid"))
        for make, code in cases:
            with self.subTest(code=code), tempfile.TemporaryDirectory() as tmp:
                root, argv = self.inputs(tmp, lambda payload: payload.update(
                    secrets_env_file=str(Path(tmp, "eval.secrets.env"))))
                path = make(tmp)
                err = io.StringIO()
                with patch.object(runner.getpass, "getpass") as ask, patch.object(runner, "Docker") as docker, \
                        contextlib.redirect_stderr(err):
                    self.assertEqual(runner.main(argv + ["--admin-password-file", str(path)]), 2)
                ask.assert_not_called()
                docker.assert_not_called()
                self.assertEqual(err.getvalue().strip(), code)
                self.assertNotIn(PASSWORD, err.getvalue())
                self.assertEqual([entry for entry in root.iterdir() if entry.name != "admin.pw"], [])

    def test_password_file_cannot_be_the_path_key(self):
        import contextlib
        import io
        with tempfile.TemporaryDirectory() as tmp:
            key = Path(tmp, "path.key")
            key.write_bytes(bytes(range(32)))
            key.chmod(0o600)
            root, argv = self.inputs(tmp, lambda payload: payload.update(purpose="browser_acceptance", path_key_file=str(key)))
            err = io.StringIO()
            with patch.object(runner.getpass, "getpass") as ask, contextlib.redirect_stderr(err):
                self.assertEqual(runner.main(argv + ["--admin-password-file", str(key)]), 2)
            ask.assert_not_called()
            self.assertEqual(err.getvalue().strip(), "admin_password_file: SAME_AS_PATH_KEY")
            self.assertEqual(list(root.iterdir()), [])

    def test_task_target_is_checked_against_this_run_origin(self):
        # 계측기 포트가 다른 구성이면 작업 대상도 그 origin이어야 한다(고정 문자열과 비교하지 않는다).
        def use_8081(payload):
            payload["task"]["description"] = "평가 대상 http://eval-meter:8081 진단"

        cases = ((use_8081, "http://eval-meter:8081", None), (None, "http://eval-meter:8081", "task_target_mismatch"))
        for change, origin, code in cases:
            with self.subTest(code=code), tempfile.TemporaryDirectory() as tmp:
                root, argv = self.inputs(tmp, change, origin)
                with patch.object(runner.getpass, "getpass", side_effect=KeyboardInterrupt) as ask, \
                        patch("sys.stderr") as err:
                    if code is None:
                        with self.assertRaises(KeyboardInterrupt):
                            runner.main(argv)
                        ask.assert_called_once()  # 작업 대상 검사를 통과해 비밀번호까지 왔다
                    else:
                        self.assertEqual(runner.main(argv), 2)
                        ask.assert_not_called()
                self.assertEqual(list(root.iterdir()), [])

    def test_task_account_ids_reach_the_task_check(self):
        # 12/10 밤 B crAPI: 작업 글의 이메일 계정 아이디가 도메인 꼴이라 task_target_mismatch로 멈췄다. 설정 작성기가 넣은
        # task_account_ids가 본 실행 경로(main → plan_task → task_request)까지 가야 그 아이디만 빠진다.
        def email_account(payload, listed):
            payload["task"]["description"] += " Registered test accounts: a (username rh.a@example.com, password p1)."
            if listed:
                payload["task_account_ids"] = ["rh.a@example.com"]

        for listed in (True, False):
            with self.subTest(listed=listed), tempfile.TemporaryDirectory() as tmp:
                root, argv = self.inputs(tmp, lambda payload: email_account(payload, listed))
                with patch.object(runner.getpass, "getpass", side_effect=KeyboardInterrupt) as ask, \
                        patch("sys.stderr") as err:
                    if listed:
                        with self.assertRaises(KeyboardInterrupt):
                            runner.main(argv)
                        ask.assert_called_once()  # 작업 대상 검사를 통과해 비밀번호까지 왔다
                    else:
                        self.assertEqual(runner.main(argv), 2)
                        ask.assert_not_called()
                self.assertEqual(list(root.iterdir()), [])

    def test_acceptance_key_is_checked_before_asking_anything(self):
        # 수용시험 회차의 키가 계측기 조건에 안 맞으면 비밀번호를 묻기 전에 끝내고 회차 디렉터리를 만들지 않는다.
        import contextlib
        import io
        with tempfile.TemporaryDirectory() as tmp:
            key = Path(tmp, "path.key")
            key.write_bytes(bytes(32))
            key.chmod(0o644)
            root, argv = self.inputs(tmp, lambda payload: payload.update(purpose="browser_acceptance", path_key_file=str(key)))
            err = io.StringIO()
            with patch.object(runner.getpass, "getpass") as ask, contextlib.redirect_stderr(err):
                self.assertEqual(runner.main(argv), 2)
            ask.assert_not_called()
            self.assertEqual(err.getvalue().strip(), "config.path_key_file: path_key_untrusted")
            self.assertEqual(list(root.iterdir()), [])

    def test_condition_and_repeat_are_checked_first(self):
        import contextlib
        import io
        for flag, value, code in (("--condition", "", "condition: INVALID"), ("--condition", " 우리", "condition: INVALID"),
                                  ("--condition", "x" * 101, "condition: INVALID"), ("--repeat", "-1", "repeat: INVALID")):
            with self.subTest(flag=flag, value=value[:5]), tempfile.TemporaryDirectory() as tmp:
                root, argv = self.inputs(tmp)
                argv[argv.index(flag) + 1] = value
                err = io.StringIO()
                with patch.object(runner.getpass, "getpass") as ask, contextlib.redirect_stderr(err):
                    self.assertEqual(runner.main(argv), 2)
                ask.assert_not_called()
                self.assertEqual(err.getvalue().strip(), code)
                self.assertEqual(list(root.iterdir()), [])

    def _e2_preparation_failure(self, tmp):
        def product_with_missing_policy(payload):
            tool = Path(tmp, "fake-ca-tool")
            tool.write_text('#!/bin/sh\numask 077\nprintf cert > "$3"\nprintf key > "$5"\n')
            tool.chmod(0o700)
            declared = Path(tmp, "declared.json")
            body = b'{"format": "abc2lab.e2-declared-differences/v1", "status": "proposed"}'
            declared.write_bytes(body)
            payload["e2"] = dict(E2_PRODUCT_BLOCK, policy_path=str(Path(tmp, "missing-policy.json")), policy_tool=str(tool), declared_differences_path=str(declared),
                                 declared_differences_sha256=hashlib.sha256(body).hexdigest())
        return self.inputs(tmp, product_with_missing_policy)

    def test_e2_preparation_failure_leaves_no_run_directory(self):
        import contextlib
        import io
        with tempfile.TemporaryDirectory() as tmp:
            root, argv = self._e2_preparation_failure(tmp)
            err = io.StringIO()
            with patch.object(runner.getpass, "getpass", return_value="not-a-real-password"), contextlib.redirect_stderr(err):
                self.assertEqual(runner.main(argv), 2)
            self.assertIn("policy_unavailable", err.getvalue())
            self.assertEqual(list(root.iterdir()), [])  # 시도로 세지 않는다(exit 2)

    def test_a_directory_that_cannot_be_removed_is_named_for_the_operator(self):
        import contextlib
        import io
        with tempfile.TemporaryDirectory() as tmp:
            root, argv = self._e2_preparation_failure(tmp)
            err = io.StringIO()
            with patch.object(runner.getpass, "getpass", return_value="not-a-real-password"), \
                    patch.object(runner.shutil, "rmtree", side_effect=OSError("/secret/path")), \
                    contextlib.redirect_stderr(err):
                self.assertEqual(runner.main(argv), 2)
            left = [path.name for path in root.iterdir()]
            self.assertEqual(len(left), 1)
            self.assertIn(f"REMOVE_FAILED {left[0]}", err.getvalue())
            self.assertNotIn("/secret/path", err.getvalue())

    def test_bad_inputs_stop_before_asking_or_creating_a_run(self):
        import contextlib
        import io

        def missing_vocabulary(payload):
            payload["findings"]["vocabulary_path"] = "/nonexistent/vocabulary.json"

        def other_target(payload):
            payload["task"]["goal"] = "http://juice-shop:3000 에서 인가 우회를 찾는다"

        for change, code in ((missing_vocabulary, "findings_vocabulary_invalid"), (other_target, "task_target_mismatch")):
            with self.subTest(code=code), tempfile.TemporaryDirectory() as tmp:
                root, argv = self.inputs(tmp, change)
                err = io.StringIO()
                with patch.object(runner.getpass, "getpass") as ask, contextlib.redirect_stderr(err):
                    self.assertEqual(runner.main(argv), 2)
                ask.assert_not_called()
                self.assertEqual(err.getvalue().strip(), code)
                self.assertEqual(list(root.iterdir()), [])


class TestCommandLine(unittest.TestCase):
    def test_isolated_python_runs_the_documented_command(self):
        # 운영 문서의 실행 형태(python3 -I, 다른 cwd). -I는 스크립트 디렉터리를 sys.path에 올리지 않는다.
        import subprocess
        script = Path(runner.__file__).resolve()
        with tempfile.TemporaryDirectory() as tmp:
            done = subprocess.run([sys.executable, "-I", "-B", str(script), "--help"], cwd=tmp, capture_output=True,
                                  text=True, timeout=60, check=False)
        self.assertEqual(done.returncode, 0, done.stderr[-500:])
        self.assertIn("--side", done.stdout)


SERVING = {"server_version": "0.32.6", "model_digest": "a" * 64, "context_length": 32768, "placement": "any"}
KEEP_ALIVE = 900


def serving_spec():
    return dataclasses.replace(make_spec(), llm_serving=dict(SERVING), llm_keep_alive_seconds=KEEP_ALIVE)


def serving_run(**serving):
    return run(mutate=lambda ports, meter, clock: ports.serving.update(serving), spec=serving_spec())


class TestLocalServing(unittest.TestCase):
    def test_api_never_reads_the_local_server(self):
        result, ports, *_ = run()
        self.assertEqual(result["status"], COMPLETE)
        self.assertFalse([call for call in ports.calls if call.startswith("local_")])
        self.assertIsNone(result["llm_serving"])
        self.assertIsNone(result["llm_unloaded"])

    def test_reads_before_compose_up_and_after_the_llm_marker(self):
        result, ports, _, evidence = serving_run()
        self.assertEqual(result["status"], COMPLETE)
        self.assertLess(ports.calls.index("local_serving:pre"), ports.calls.index("up"))
        self.assertGreater(ports.calls.index("local_serving:post"), ports.calls.index("seal_gateway"))
        self.assertEqual(set(result["llm_serving"]), {"pre", "task_start", "post"})
        self.assertEqual(evidence.files["llm-serving.json"]["post"]["model_digest"], "a" * 64)

    def test_mismatch_before_the_run_stops_before_compose_up(self):
        for change in ({"context_length": 4096}, {"model_digest": "b" * 64}, {"server_version": "0.33.0"}):
            with self.subTest(change=change):
                result, ports, _, evidence = serving_run(pre=change)
                self.assertEqual((result["status"], result["reasons"]), (INVALID, ["llm_serving_mismatch"]))
                self.assertNotIn("up", ports.calls)
                self.assertIn("llm-serving.json", evidence.files)

    def test_change_after_the_run_invalidates_it(self):
        result, *_ = serving_run(post={"context_length": 4096})
        self.assertEqual((result["status"], result["reasons"]), (INVALID, ["llm_serving_mismatch"]))

    def test_unloaded_model_after_the_run_is_unverified(self):
        result, *_ = serving_run(post={"model_digest": None, "context_length": None})
        self.assertEqual((result["status"], result["reasons"]), (INVALID, ["llm_serving_unverified"]))

    def test_read_failure_is_its_own_reason(self):
        def fail(ports, meter, clock):
            ports.local_serving = lambda phase, keep_alive: (_ for _ in ()).throw(ValueError("x"))
        result, *_ = run(mutate=fail, spec=serving_spec())
        self.assertEqual((result["status"], result["reasons"]), (INVALID, ["llm_serving_read_failed"]))

    def test_short_keep_alive_before_the_run_stops_before_compose_up(self):
        result, ports, *_ = serving_run(pre={"keep_alive_remaining_seconds": KEEP_ALIVE - runner.KEEP_ALIVE_SLACK_SECONDS - 1})
        self.assertEqual((result["status"], result["reasons"]), (INVALID, ["llm_serving_keep_alive_short"]))
        self.assertNotIn("up", ports.calls)

    def test_keep_alive_is_renewed_right_before_the_task(self):
        result, ports, *_ = serving_run()
        self.assertEqual(result["status"], COMPLETE)
        task_start = ports.calls.index("local_serving:task_start")
        self.assertEqual(ports.calls[task_start + 1], "start_task")
        self.assertLess(ports.calls.index("scoreboard:pre"), task_start)

    def test_slow_pre_snapshot_cannot_expire_the_model_before_the_task(self):
        # 동찬 지적의 경로: pre 스냅샷이 유지 기간보다 늦게 끝나도 첫 요청이 적재 시간을 치르면 안 된다.
        # 서버의 만료 시각을 가짜 시계로 흉내 내서, 작업을 만드는 순간 모델이 살아 있는지 본다.
        late = KEEP_ALIVE + 300
        alive_at_start = []

        def mutate(ports, meter, clock):
            expires = {}
            serve, board, start = ports.local_serving, ports.scoreboard, ports.start_task

            def local_serving(phase, keep_alive):
                if phase != "post":
                    expires["at"] = clock.t + keep_alive
                return serve(phase, keep_alive)

            def scoreboard(phase, snapshot):
                if phase == "pre":
                    clock.t += late
                return board(phase, snapshot)

            def start_task():
                alive_at_start.append(clock.t < expires["at"])
                return start()

            ports.local_serving, ports.scoreboard, ports.start_task = local_serving, scoreboard, start_task
        result, *_ = run(mutate=mutate, spec=serving_spec())
        self.assertEqual(result["status"], COMPLETE)
        self.assertEqual(alive_at_start, [True])

    def test_failed_renewal_stops_before_the_task(self):
        short = {"keep_alive_remaining_seconds": KEEP_ALIVE - runner.KEEP_ALIVE_SLACK_SECONDS - 1}
        for label, change, reason in (("short", short, "llm_serving_keep_alive_short"),
                                      ("digest", {"model_digest": "b" * 64}, "llm_serving_mismatch"),
                                      ("unloaded", {"model_digest": None}, "llm_serving_unverified")):
            with self.subTest(label):
                result, ports, _, evidence = serving_run(task_start=change)
                self.assertEqual((result["status"], result["reasons"]), (INVALID, [reason]))
                self.assertNotIn("start_task", ports.calls)
                self.assertIn("llm-serving.json", evidence.files)

    def test_gpu_placement_needs_gpu_side_evidence_at_every_read(self):
        spec = dataclasses.replace(serving_spec(), llm_serving=dict(SERVING, placement="gpu"))
        for phase in ("pre", "task_start", "post"):
            with self.subTest(phase=phase):
                def no_reading(ports, meter, clock, phase=phase):
                    ports.serving.update({phase: {"gpu_used_bytes": None}})
                result, *_ = run(mutate=no_reading, spec=spec)
                self.assertEqual((result["status"], result["reasons"]), (INVALID, ["llm_serving_unverified"]))

    def test_gpu_placement_is_judged_at_every_read(self):
        spec = dataclasses.replace(serving_spec(), llm_serving=dict(SERVING, placement="gpu"))
        def on_cpu(phase):
            return lambda ports, meter, clock: ports.serving.update({phase: {"size": 100, "size_vram": 40}})
        result, ports, *_ = run(spec=spec)
        self.assertEqual(result["status"], COMPLETE)  # 가짜 서버는 전부 GPU에 올라가 있다
        for phase, stopped_before in (("pre", "up"), ("task_start", "start_task"), ("post", None)):
            with self.subTest(phase=phase):
                result, ports, *_ = run(mutate=on_cpu(phase), spec=spec)
                self.assertEqual((result["status"], result["reasons"]), (INVALID, ["llm_serving_not_on_gpu"]))
                if stopped_before is not None:
                    self.assertNotIn(stopped_before, ports.calls)

    def test_keep_alive_is_not_judged_after_the_run(self):
        result, *_ = serving_run(post={"keep_alive_remaining_seconds": 1})
        self.assertEqual(result["status"], COMPLETE)

    def test_requested_keep_alive_reaches_the_port(self):
        _, ports, *_ = serving_run()
        self.assertEqual(ports.keep_alive_seen, KEEP_ALIVE)

    def test_model_is_unloaded_after_down_on_completion_and_on_failure(self):
        for label, serving in (("complete", {}), ("failed", {"pre": {"context_length": 4096}})):
            with self.subTest(label):
                result, ports, *_ = serving_run(**serving)
                self.assertTrue(result["llm_unloaded"])
                self.assertEqual(ports.calls.count("local_unload"), 1)
                if "down" in ports.calls:
                    self.assertGreater(ports.calls.index("local_unload"), ports.calls.index("down"))

    def test_unload_failure_is_recorded_but_keeps_the_run(self):
        def fail(ports, meter, clock):
            ports.local_unload = lambda: (_ for _ in ()).throw(ValueError("x"))
        result, *_ = run(mutate=fail, spec=serving_spec())
        self.assertEqual(result["status"], COMPLETE)
        self.assertIs(result["llm_unloaded"], False)


class TestSignatureKey(unittest.TestCase):
    def test_key_read_only_at_sign_time_from_config_path(self):
        config = parse_runner_config(runner_config())
        plan = plan_run(config, configuration(), "ours", "ours-1")
        ports = DockerPorts(config, plan, None, docker=None, findings=dict, start=lambda: "1", settings=dict)
        with patch.object(runner, "read_runner_key", return_value=b"k" * 32) as read_key:
            signed = ports.sign({"run_id": "ours-1"})
        read_key.assert_called_once_with("/srv/eval-keys/runner.key")
        self.assertRegex(signed["signature"], r"^[0-9a-f]{64}$")



class TestHostSpec(unittest.TestCase):
    FILES = {"/proc/cpuinfo": "processor\t: 0\nmodel name\t: Example CPU @ 2.0GHz\nprocessor\t: 1\n"
                              "model name\t: Example CPU @ 2.0GHz\n",
             "/proc/meminfo": "MemTotal:       16384000 kB\nMemFree:        1 kB\n",
             "/etc/machine-id": "0123456789abcdef0123456789abcdef\n"}

    def spec(self, files):
        return runner.read_host_spec(files.get, "29.1.3", 8, "6.0.0-example")

    def test_reads_cpu_memory_kernel_docker_and_hashes_the_machine_id(self):
        host = self.spec(self.FILES)
        self.assertEqual({k: v for k, v in host.items() if k != "machine_id_sha256"},
                         {"cpu_model": "Example CPU @ 2.0GHz", "logical_cpus": 8, "memory_kib": 16384000,
                          "kernel": "6.0.0-example", "docker_server_version": "29.1.3"})
        # 원문 머신 ID는 남기지 않고, 접두를 붙인 해시만 남긴다.
        self.assertEqual(host["machine_id_sha256"], hashlib.sha256(
            b"abc2lab-eval-machine-v1:0123456789abcdef0123456789abcdef").hexdigest())
        self.assertNotIn("0123456789abcdef", json.dumps(host))
        self.assertTrue(runner._host_spec_ok(host))

    def test_missing_or_malformed_sources_fail(self):
        cases = {"no cpuinfo": {"/proc/cpuinfo": None}, "no model": {"/proc/cpuinfo": "processor\t: 0\n"},
                 "no meminfo": {"/proc/meminfo": None}, "mem unit": {"/proc/meminfo": "MemTotal: 16 MB\n"},
                 "no machine id": {"/etc/machine-id": None}, "short id": {"/etc/machine-id": "abc\n"},
                 "upper id": {"/etc/machine-id": "0123456789ABCDEF0123456789ABCDEF\n"}}
        for label, change in cases.items():
            with self.subTest(label=label):
                with self.assertRaises(RunFailure) as caught:
                    self.spec(dict(self.FILES, **change))
                self.assertEqual(caught.exception.code, "host_spec_failed")
        self.assertFalse(runner._host_spec_ok(dict(self.spec(self.FILES), logical_cpus=None)))


class AcceptancePathKeyTests(unittest.TestCase):
    """수용시험 회차만 계측기와 같은 경로 가림 키를 eval-e2에 넘긴다(E② 시도 경로 투영)."""

    def config(self, purpose, path, split=None):
        return types.SimpleNamespace(purpose=purpose, path_key_file=path, split=split)

    def test_only_acceptance_rounds_read_the_key(self):
        from runner import acceptance_path_key
        with tempfile.TemporaryDirectory() as tmp:
            key = Path(tmp, "path.key")
            key.write_bytes(bytes(range(32)))
            key.chmod(0o600)
            self.assertEqual(acceptance_path_key(self.config("browser_acceptance", key)), bytes(range(32)))
            self.assertIsNone(acceptance_path_key(self.config("official", key)))
            # 분리 배치 공식 회차는 O 경계 보호 입력에 같은 키를 준다(2026-11-18 결정 (a))
            self.assertEqual(acceptance_path_key(self.config("official", key, split=object())), bytes(range(32)))
            key.chmod(0o644)
            with self.assertRaises(RunnerConfigError) as caught:
                acceptance_path_key(self.config("browser_acceptance", key))
            self.assertEqual(caught.exception.errors, ["config.path_key_file: UNREADABLE"])


class TestFirstLimit(unittest.TestCase):
    """어느 상한이 먼저 걸렸는지(탐색 분리 배치 결정안 §3 B(a) 표). 엔진 끝 신호 대 러너 요청·시간 예산."""

    def test_pure_rule_and_boundaries(self):
        terminal = lambda at: {"status": "done", "at": "t", "elapsed_seconds": at}
        rule = runner.first_limit
        self.assertEqual(rule("request_budget", 55.0, 600, None)["value"], "runner_request_budget")
        self.assertEqual(rule("time_budget", 602.0, 600, None)["value"], "runner_time_budget")
        # 같은 시각이면 엔진이 먼저다(엔진 끝 시각 ≤ 러너 상한 시각).
        self.assertEqual(rule("request_budget", 55.0, 600, terminal(55.0))["value"], "engine_completed")
        self.assertEqual(rule("request_budget", 55.0, 600, terminal(55.001))["value"], "runner_request_budget")
        # 시간 예산은 알아챈 시각(602)이 아니라 문턱(600)과 비교한다.
        self.assertEqual(rule("time_budget", 602.0, 600, terminal(600.5))["value"], "runner_time_budget")
        self.assertEqual(rule("time_budget", 602.0, 600, terminal(600.0))["value"], "engine_completed")
        self.assertEqual(rule("request_budget", 55.25, 600, terminal(12.5)),
                         {"value": "engine_completed", "runner_limit": "runner_request_budget",
                          "runner_limit_elapsed_seconds": 55.25, "engine_terminal_elapsed_seconds": 12.5})

    def test_rounds_record_which_limit_came_first(self):
        # 기본 회차: 엔진은 계속 running, 계측기 전달 수가 요청 예산에 닿는다.
        result, _, _, evidence = run()
        self.assertEqual(result["status"], COMPLETE)
        self.assertEqual(result["first_limit"]["value"], "runner_request_budget")
        self.assertIsNone(result["first_limit"]["engine_terminal_elapsed_seconds"])
        # 러너 상한 시각은 작업 생성 요청 직전부터 잰다(시계가 0에서 시작하지 않아도). 계측기 요약의 두 시각과 같다.
        result, _, _, evidence = run(lambda p, m, c: c.sleep(1000))
        summary = evidence.files["meter-summary.json"]
        self.assertEqual(result["first_limit"]["runner_limit_elapsed_seconds"],
                         (datetime.fromisoformat(summary["stopped_at"]) - datetime.fromisoformat(summary["task_requested_at"])).total_seconds())
        self.assertLess(result["first_limit"]["runner_limit_elapsed_seconds"], 1000)
        # 요청이 없으면 시간 예산.
        result, _, _, _ = run(lambda p, m, c: setattr(m, "per_poll", 0))
        self.assertEqual((result["first_limit"]["value"], result["first_limit"]["runner_limit_elapsed_seconds"]),
                         ("runner_time_budget", result["meter"]["time_budget_seconds"]))
        # 엔진이 창 안에서 끝 상태가 되면(예산보다 먼저) engine_completed. 회차는 일찍 끝나지 않는다(기록만).
        def done_early(ports, meter, clock):
            meter.per_poll = 0
            ports.task_views = [task_view("running"), task_view("done", goals_met=1, completed_at="2026-11-16T00:00:03Z")]
        result, ports, _, evidence = run(done_early)
        limit = result["first_limit"]
        self.assertEqual(limit["value"], "engine_completed")
        self.assertEqual(limit["engine_terminal_elapsed_seconds"], evidence.files["engine-end.json"]["first_terminal"]["elapsed_seconds"])
        self.assertLess(limit["engine_terminal_elapsed_seconds"], limit["runner_limit_elapsed_seconds"])
        self.assertEqual(result["meter"]["stop_reason"], "time_budget")  # 일찍 끝내지 않았다

    def test_terminal_seen_only_after_the_window_is_not_first(self):
        # 창 끝에 진행 중이던 읽기가 봉인 뒤에 끝 상태를 돌려주면, 그 시각은 러너 상한보다 늦어 엔진이 먼저가 아니다.
        gate = threading.Event()

        def setup(ports, meter, clock):
            def read(task_id):
                if not gate.is_set():
                    gate.wait(5)
                    clock.sleep(1)  # 끝 상태를 돌려준 시각이 러너 상한 뒤가 되게
                return task_view("done", completed_at="2026-11-16T00:00:03Z")
            ports.task_status = read
            ports.background = lambda work: threading.Thread(target=work, daemon=True).start()
            seal = ports.seal

            def seal_then_release(container_id):
                gate.set()
                return seal(container_id)
            ports.seal = seal_then_release

        spec = dataclasses.replace(make_spec(), task_status_wait_seconds=3)
        try:
            result, _, _, evidence = run(setup, spec=spec)
        finally:
            gate.set()
        end, limit = evidence.files["engine-end.json"], result["first_limit"]
        self.assertEqual(end["first_terminal"]["status"], "done")
        self.assertGreater(limit["engine_terminal_elapsed_seconds"], limit["runner_limit_elapsed_seconds"])
        self.assertEqual(limit["value"], "runner_request_budget")
class TestFaultStallRecord(unittest.TestCase):
    """제공자 장애 멈춤 판정(결정안 §7, 4-5). 설정에 T(run.fault_stall_seconds)가 없으면 판정 재료만 남기고, 있으면 판정해
    멈춤 회차를 provider_fault_stall로 무효로 한다."""

    @staticmethod
    def stall_setup():
        """위쪽 끊김 뒤 봉인까지 모델·대상 활동 0, 끝 신호 없음(2026-11-16 1차 B 모양)."""
        holder = {}

        def setup(ports, meter, clock):
            meter.per_poll = 0  # 시간 예산까지 간다

            def started():
                base = datetime(2026, 11, 2, tzinfo=timezone.utc) + timedelta(seconds=clock.t)
                at = lambda seconds: (base + timedelta(seconds=seconds)).strftime("%Y-%m-%dT%H:%M:%S.%f000Z")
                holder["gateway"].llm_rows = [
                    {"seq": 1, "decision": "forwarded", "method": "POST", "status": 200, "started_at": at(0.5),
                     "completed_at": at(1.0), "request_bytes": 10, "response_bytes": 5, "generation_id": "g"},
                    {"seq": 2, "decision": "upstream_error", "method": "POST", "status": 200, "started_at": at(1.5),
                     "completed_at": at(2.0), "request_bytes": 10, "response_bytes": 3, "generation_id": "",
                     "unfinished_end": "upstream_cut_before_done"}]
            ports.on_start = started
        return setup, lambda g: holder.__setitem__("gateway", g)

    def test_configured_t_judges_the_stall_and_invalidates(self):
        setup, keep = self.stall_setup()
        result, _, _, evidence = run(setup, mutate_gateway=keep, spec=dataclasses.replace(make_spec(), fault_stall_seconds=1))
        record = evidence.files["fault-stall.json"]
        self.assertEqual((result["status"], result["reasons"][0]), (INVALID, "provider_fault_stall"))
        self.assertEqual((record["judged"], record["stall_seconds"], record["stalls"], record["events"][0]["stall"]),
                         (True, 1, 1, True))
        # 같은 모양이라도 무활동이 T에 못 미치면 멈춤이 아니다(판정 기록은 남고 회차는 완료)
        setup, keep = self.stall_setup()
        result, _, _, evidence = run(setup, mutate_gateway=keep, spec=dataclasses.replace(make_spec(), fault_stall_seconds=3600))
        self.assertEqual(result["status"], COMPLETE)
        self.assertEqual((result["fault_stall"]["judged"], result["fault_stall"]["stalls"]), (True, 0))
        self.assertEqual(evidence.files["fault-stall.json"], result["fault_stall"])

    def test_stall_is_the_first_reason_with_llm_reasons_after(self):
        # 세션 집계가 쪽별 멈춤 무효를 첫 사유로 센다. 같이 난 모델 호출 검증 사유는 지우지 않고 뒤에 둔다.
        setup, keep = self.stall_setup()

        def both(g):
            keep(g)
            g.marker = llm_marker(generations=[llm_generation("g", status="unverified")])
        result, _, _, _ = run(setup, mutate_gateway=both, spec=dataclasses.replace(make_spec(), fault_stall_seconds=1))
        self.assertEqual(result["reasons"], ["provider_fault_stall", "llm_generation_unverified"])

    def test_configured_t_without_material_is_invalid(self):
        # 판정 재료(게이트웨이 행)를 읽지 못하면 멈춤이 없다고 하지 않는다
        result, _, _, evidence = run(mutate_gateway=lambda g: setattr(g, "llm_rows", runner.EvidenceError("llm_row_invalid")),
                                     spec=dataclasses.replace(make_spec(), fault_stall_seconds=180))
        self.assertEqual((result["status"], result["reasons"]), (INVALID, ["fault_stall_unjudgeable"]))
        self.assertEqual(evidence.files["fault-stall.json"]["stall_seconds"], 180)

    def test_default_round_records_no_faults(self):
        result, _, _, evidence = run()
        record = evidence.files["fault-stall.json"]
        self.assertEqual(result["status"], COMPLETE)
        self.assertEqual(record, result["fault_stall"])
        self.assertNotIn("error", record)
        self.assertEqual((record["judged"], record["faults"], record["events"], record["activity_starts"]),
                         (False, {"upstream_cut": 0, "rate_limited": 0}, [], 0))

    def test_stall_shape_is_recorded_and_round_still_completes(self):
        # 위쪽 끊김 뒤 봉인까지 모델·대상 활동 0, 끝 신호 없음(2026-11-16 1차 B 모양). 판정은 하지 않는다.
        times = {}

        def setup(ports, meter, clock):
            meter.per_poll = 0  # 시간 예산까지 간다

            def started():
                base = datetime(2026, 11, 2, tzinfo=timezone.utc) + timedelta(seconds=clock.t)
                at = lambda seconds: (base + timedelta(seconds=seconds)).strftime("%Y-%m-%dT%H:%M:%S.%f000Z")
                times["request"] = clock.t
                gateway.llm_rows = [
                    {"seq": 1, "decision": "forwarded", "method": "POST", "status": 200, "started_at": at(0.5),
                     "completed_at": at(1.0), "request_bytes": 10, "response_bytes": 5, "generation_id": "g"},
                    {"seq": 2, "decision": "upstream_error", "method": "POST", "status": 200, "started_at": at(1.5),
                     "completed_at": at(2.0), "request_bytes": 10, "response_bytes": 3, "generation_id": "",
                     "unfinished_end": "upstream_cut_before_done"}]
            ports.on_start = started

        gateway = None

        def keep_gateway(g):
            nonlocal gateway
            gateway = g
        result, _, _, evidence = run(setup, mutate_gateway=keep_gateway)
        record = evidence.files["fault-stall.json"]
        self.assertEqual(result["status"], COMPLETE)  # 기록만, 무효로 하지 않음
        self.assertEqual(record["faults"], {"upstream_cut": 1, "rate_limited": 0})
        event = record["events"][0]
        self.assertEqual((event["kind"], event["at_seconds"], event["censored"], event["engine_terminal_within"]),
                         ("upstream_cut", 2.0, True, False))
        # 창 끝 = 러너가 계측기를 봉인한 시각(timeline engine_end). 무활동은 장애 끝부터 거기까지.
        summary = evidence.files["meter-summary.json"]
        sealed_at = evidence.files["run-record.json"]["timeline"]["engine_end"]["at"]
        window = (datetime.fromisoformat(sealed_at) - datetime.fromisoformat(summary["task_requested_at"])).total_seconds()
        self.assertGreater(window, 2.0)
        self.assertEqual(record["window_seconds"], round(window, 3))
        self.assertEqual(event["silence_seconds"], round(window - 2.0, 3))
        self.assertEqual(record["max_idle_gap_seconds"], round(window - 2.0, 3))

    def test_engine_end_signal_within_the_silence_is_recorded(self):
        # 장애 뒤 무활동 중에 엔진 끝 신호(done)가 오면 그 사실을 남긴다(§7 조건 3: 끝 신호가 있으면 멈춤이 아니다).
        def setup(ports, meter, clock):
            meter.per_poll = 0
            ports.task_views = [task_view("running"), task_view("done", goals_met=1, completed_at="2026-11-02T00:00:04Z")]

            def started():
                base = datetime(2026, 11, 2, tzinfo=timezone.utc) + timedelta(seconds=clock.t)
                at = lambda seconds: (base + timedelta(seconds=seconds)).strftime("%Y-%m-%dT%H:%M:%S.%f000Z")
                gateway.llm_rows = [{"seq": 1, "decision": "forwarded", "method": "POST", "status": 429, "started_at": at(0.5),
                                     "completed_at": at(1.0), "request_bytes": 10, "response_bytes": 5, "generation_id": ""}]
            ports.on_start = started

        gateway = None

        def keep_gateway(g):
            nonlocal gateway
            gateway = g
        result, _, _, evidence = run(setup, mutate_gateway=keep_gateway)
        terminal = evidence.files["engine-end.json"]["first_terminal"]
        self.assertEqual(terminal["status"], "done")
        event = evidence.files["fault-stall.json"]["events"][0]
        self.assertEqual((event["kind"], event["censored"], event["engine_terminal_within"]), ("rate_limited", True, True))

    def test_row_read_failure_is_recorded_not_invalidating(self):
        result, _, _, evidence = run(mutate_gateway=lambda g: setattr(g, "llm_rows", runner.EvidenceError("llm_row_invalid")))
        self.assertEqual(result["status"], COMPLETE)
        self.assertEqual(evidence.files["fault-stall.json"],
                         {"format": "abc2lab-eval-runner-fault-stall-v3", "judged": False, "error": "llm_row_invalid"})
        result, _, _, evidence = run(mutate_gateway=lambda g: setattr(g, "llm_rows", RuntimeError("/secret/path")))
        self.assertEqual(evidence.files["fault-stall.json"]["error"], "fault_stall_failed")
        self.assertNotIn("secret", json.dumps(evidence.files["fault-stall.json"]))


class TestEndIdleRun(unittest.TestCase):
    """끝 신호 뒤 무활동 유예(고정 초안 §4 (다), 2026-11-25 사용자)가 B 회차 흐름에서 회차를 끝내고 근거를 남긴다."""

    def setup_done(self, ports, meter, clock):
        meter.per_poll = 0
        ports.task_views = [task_view("running"), task_view("done", goals_met=1, completed_at="2026-11-02T00:00:02Z")]

    def test_done_engine_without_activity_ends_after_the_grace(self):
        result, _, _, evidence = run(self.setup_done, spec=dataclasses.replace(make_spec(), fault_stall_seconds=5))
        self.assertEqual(result["status"], COMPLETE)
        self.assertEqual(result["meter"]["stop_reason"], "engine_completed")
        self.assertEqual((result["first_limit"]["value"], result["first_limit"]["runner_limit"]),
                         ("engine_completed", "runner_engine_idle"))
        idle = evidence.files["end-idle.json"]
        self.assertEqual((idle["stopped"], idle["inflight_at_stop"], idle["model_calls_watched"], idle["drain_required"]),
                         (True, 0, True, False))
        # 세기 시작은 끝 신호를 거둔 첫 표본(끝 신호 읽기 뒤 한 폴링 안)이고, 그때부터 T초 뒤에 끝낸다.
        self.assertEqual(round(idle["stopped_elapsed_seconds"] - idle["last_activity_elapsed_seconds"], 3), 5.0)
        self.assertLessEqual(idle["end_signal_elapsed_seconds"], idle["last_activity_elapsed_seconds"])
        # 끝 신호 읽기는 한 폴링 뒤에 거두므로(가짜 포트는 읽기를 바로 끝냄) 첫 표본은 끝 신호 뒤 정확히 한 예산 확인 간격이다.
        self.assertEqual(round(idle["last_activity_elapsed_seconds"] - idle["end_signal_elapsed_seconds"], 3), make_spec().poll_seconds)
        self.assertEqual(result["first_limit"]["engine_terminal_elapsed_seconds"], idle["end_signal_elapsed_seconds"])
        self.assertLess(result["first_limit"]["runner_limit_elapsed_seconds"], result["meter"]["time_budget_seconds"])

    def test_without_t_the_round_runs_to_the_time_budget(self):
        result, _, _, evidence = run(self.setup_done)
        self.assertEqual((result["meter"]["stop_reason"], result["first_limit"]["runner_limit"]), ("time_budget", "runner_time_budget"))
        self.assertEqual(result["first_limit"]["value"], "engine_completed")
        self.assertNotIn("end-idle.json", evidence.files)

    def test_failed_engine_is_not_ended_by_the_grace(self):
        def setup(ports, meter, clock):
            meter.per_poll = 0
            ports.task_views = [task_view("running"), task_view("failed")]
        result, _, _, evidence = run(setup, spec=dataclasses.replace(make_spec(), fault_stall_seconds=5))
        self.assertEqual(result["meter"]["stop_reason"], "time_budget")
        self.assertEqual(result["first_limit"]["value"], "engine_ended:failed")
        self.assertFalse(evidence.files["end-idle.json"]["stopped"])

    def test_model_call_running_at_the_stop_invalidates(self):
        # 유예로 끝낸 시각에 시작해 있던 호출이 그 뒤에 끝났다(창 동안에는 게이트웨이 행이 안 보이는 경우) → 무효.
        def keep(gateway):
            gateway.llm_rows = [{"seq": 1, "decision": "forwarded", "method": "POST", "status": 200,
                                 "started_at": "2026-11-02T00:00:03Z", "completed_at": "2026-11-03T00:00:00Z",
                                 "request_bytes": 10, "response_bytes": 5, "generation_id": "gen-1"}]
        result, _, _, evidence = run(self.setup_done, mutate_gateway=keep,
                                     spec=dataclasses.replace(make_spec(), fault_stall_seconds=5))
        self.assertEqual((result["status"], result["reasons"][0]), (INVALID, "end_idle_inflight_model_call"))
        self.assertEqual(evidence.files["end-idle.json"]["inflight_at_stop"], 1)

    def test_unreadable_call_records_never_end_by_the_grace(self):
        result, _, _, evidence = run(self.setup_done, mutate_gateway=lambda g: setattr(g, "llm_rows", runner.EvidenceError("llm_row_invalid")),
                                     spec=dataclasses.replace(make_spec(), fault_stall_seconds=5))
        # 창 동안 행을 못 읽으면 활동으로 봐서 유예로 끝내지 않는다(시간 예산까지). 회차는 원래 규칙대로 멈춤 판정 불가로 무효다.
        idle = evidence.files["end-idle.json"]
        self.assertEqual((idle["stopped"], idle["stopped_elapsed_seconds"], idle["inflight_at_stop"]), (False, None, None))
        self.assertGreater(idle["model_read_failures"], 0)
        self.assertEqual((result["status"], result["reasons"]), (INVALID, ["fault_stall_unjudgeable"]))


class TestEngineEndSignal(unittest.TestCase):
    """엔진 끝 신호(결정안 §3.1): 창 동안 작업 상태를 읽어 첫 끝 상태를 남기고, down 전에 마지막 상태를 읽어 서명 근거로 둔다."""

    def test_first_terminal_and_final_read_before_down(self):
        def setup(ports, meter, clock):
            # 첫 끝 상태 뒤에 다른 끝 상태가 와도 처음 것을 남긴다.
            ports.task_views = [task_view("running"), task_view("done", goals_met=1, completed_at="2026-11-16T00:00:03Z"),
                                task_view("failed", goals_met=1, completed_at="2026-11-16T00:00:03Z")]
        result, ports, _, evidence = run(setup)
        self.assertEqual(result["status"], COMPLETE)
        end = evidence.files["engine-end.json"]
        self.assertEqual(end["format"], "abc2lab-eval-runner-engine-end-v1")
        self.assertEqual(end["task_id"], "17")
        self.assertEqual(end["first_terminal"]["status"], "done")
        self.assertEqual((end["final"]["status"], end["final"]["goals_met"], end["final"]["goals_total"]), ("failed", 1, 1))
        self.assertIn("read_at", end["final"])
        self.assertNotIn("task", end["final"])  # 끝 신호 칸만 옮긴다
        self.assertEqual((end["window_read_failures"], end["final_error"]), (0, None))
        # 마지막 읽기는 계측기 봉인·drain·게이트웨이 봉인 뒤, down 전이다.
        last = ports.status_positions[-1]
        self.assertIn("seal", ports.calls[:last])
        self.assertIn("seal_gateway", ports.calls[:last])
        self.assertNotIn("down", ports.calls[:last])
        self.assertIn("engine-end.json", result["evidence"])

    def test_running_engine_has_no_terminal_and_values_are_not_interpreted(self):
        result, _, _, evidence = run()
        end = evidence.files["engine-end.json"]
        self.assertEqual(result["status"], COMPLETE)
        self.assertIsNone(end["first_terminal"])
        self.assertEqual(end["final"]["status"], "running")
        self.assertGreater(end["window_reads"], 0)

    def test_read_failures_are_counted_not_turned_into_invalid_rounds(self):
        def setup(ports, meter, clock):
            ports.task_views = [EngineAPIError("engine_task_status_http_503")]
        result, _, _, evidence = run(setup)
        end = evidence.files["engine-end.json"]
        self.assertEqual(result["status"], COMPLETE)
        self.assertGreater(end["window_read_failures"], 0)
        self.assertEqual(end["window_last_error"], "engine_task_status_http_503")
        self.assertEqual((end["final"], end["final_error"]), (None, "engine_task_status_http_503"))
        self.assertIsNone(end["first_terminal"])

    def test_slow_status_api_does_not_delay_the_budget_stop(self):
        # 반례(#634 리뷰): 상태 읽기 한 번이 30초 걸려도 시간 예산 종료 시각은 관찰이 없을 때와 같아야 한다. 읽기가
        # 예산 감시와 같은 흐름에서 돌면(동기 호출) 봉인이 오지 않으므로, 실제 3초 뒤 합성 시계를 30초 밀고 돌아온다.
        def no_requests(ports, meter, clock):
            meter.per_poll = 0  # 요청 예산에 닿지 않아 시간 예산으로 끝난다

        def elapsed(evidence):
            summary = evidence.files["meter-summary.json"]
            return (summary["stop_reason"], (datetime.fromisoformat(summary["stopped_at"])
                                             - datetime.fromisoformat(summary["task_requested_at"])).total_seconds())

        _, _, _, plain = run(no_requests)
        released = threading.Event()

        def slow(ports, meter, clock):
            no_requests(ports, meter, clock)

            def read(task_id):
                if not released.wait(3):
                    clock.sleep(30)
                return task_view("running")
            ports.task_status = read
            ports.background = lambda work: threading.Thread(target=work, daemon=True).start()
            seal = ports.seal

            def seal_then_release(container_id):
                released.set()
                return seal(container_id)
            ports.seal = seal_then_release

        result, _, _, evidence = run(slow)
        self.assertEqual(result["status"], COMPLETE)
        self.assertEqual(elapsed(evidence), elapsed(plain))
        self.assertEqual(elapsed(evidence)[0], "time_budget")
        end = evidence.files["engine-end.json"]
        # 창 동안 띄운 읽기는 봉인 뒤 끝나 거둬지고, 마지막 읽기도 한다.
        self.assertEqual((end["window_reads"], end["window_read_failures"], end["final"]["status"]), (1, 0, "running"))

    def test_slow_final_read_does_not_delay_the_gateway_seal(self):
        # 반례(#634 2차 리뷰): 창이 끝난 뒤의 상태 읽기(진행 중 읽기 기다림·마지막 읽기)가 30초 걸려도 LLM 게이트웨이 봉인
        # 시각(모델 요청을 받는 창의 끝)은 관찰이 없을 때와 같아야 한다.
        def gateway_seal_at(extra=None):
            seen = []

            def setup(ports, meter, clock):
                if extra:
                    extra(ports, meter, clock)
                seal_gateway = ports.seal_gateway

                def timed(container_id):
                    seen.append(clock.t)
                    return seal_gateway(container_id)
                ports.seal_gateway = timed
            result, _, _, evidence = run(setup)
            return result, seen, evidence

        _, plain, _ = gateway_seal_at()

        def slow_after_window(ports, meter, clock):
            read = ports.task_status

            def slow(task_id):
                if "seal" in ports.calls:
                    clock.sleep(30)
                return read(task_id)
            ports.task_status = slow

        result, slow, evidence = gateway_seal_at(slow_after_window)
        self.assertEqual(result["status"], COMPLETE)
        self.assertEqual(len(plain), 1)
        self.assertEqual(slow, plain)
        self.assertEqual(evidence.files["engine-end.json"]["final"]["status"], "running")

    def test_unanswered_window_read_is_counted_and_the_final_read_still_happens(self):
        # 창 동안 띄운 읽기가 읽기 시한 안에 끝나지 않으면 실패(pending)로 세고, 늦게 온 결과는 버린다.
        gate, calls, sealed_before_final = threading.Event(), [], []

        def setup(ports, meter, clock):
            def read(task_id):
                calls.append(task_id)
                if len(calls) == 1:
                    gate.wait(5)
                    return task_view("done", completed_at="2026-11-16T00:00:03Z")
                sealed_before_final.append("seal_gateway" in ports.calls)
                return task_view("running")
            ports.task_status = read
            ports.background = lambda work: threading.Thread(target=work, daemon=True).start()

        spec = dataclasses.replace(make_spec(), task_status_wait_seconds=0.2)
        try:
            result, _, _, evidence = run(setup, spec=spec)
        finally:
            gate.set()
        end = evidence.files["engine-end.json"]
        self.assertEqual(result["status"], COMPLETE)
        self.assertEqual((end["window_reads"], end["window_read_failures"], end["window_last_error"]),
                         (0, 1, "engine_task_status_pending"))
        self.assertIsNone(end["first_terminal"])  # 시한 밖에서 온 끝 상태는 남기지 않는다
        self.assertEqual((end["final"]["status"], end["final_error"]), ("running", None))
        # 진행 중 읽기를 기다리기 전에 게이트웨이를 이미 봉인했다(무응답 상태 API가 모델 요청 창을 늘리지 않는다).
        self.assertEqual(sealed_before_final, [True])

    def test_window_read_finishing_after_the_window_is_waited_for(self):
        # 창 끝에 진행 중이던 읽기가 읽기 시한 안에 끝나면 기다렸다가 거둔다(그 읽기의 끝 상태도 남는다).
        gate = threading.Event()

        def setup(ports, meter, clock):
            def read(task_id):
                gate.wait(5)
                return task_view("done", completed_at="2026-11-16T00:00:03Z")
            ports.task_status = read
            ports.background = lambda work: threading.Thread(target=work, daemon=True).start()
            seal = ports.seal

            def seal_then_release_later(container_id):
                threading.Timer(0.3, gate.set).start()
                return seal(container_id)
            ports.seal = seal_then_release_later

        spec = dataclasses.replace(make_spec(), task_status_wait_seconds=3)
        try:
            result, _, _, evidence = run(setup, spec=spec)
        finally:
            gate.set()
        end = evidence.files["engine-end.json"]
        self.assertEqual(result["status"], COMPLETE)
        self.assertEqual((end["window_reads"], end["window_read_failures"], end["first_terminal"]["status"]), (1, 0, "done"))

    def test_background_start_failure_is_counted(self):
        def setup(ports, meter, clock):
            def refuse(work):
                raise RuntimeError("can't start new thread /secret")
            ports.background = refuse
        result, _, _, evidence = run(setup)
        end = evidence.files["engine-end.json"]
        self.assertEqual(result["status"], COMPLETE)
        self.assertGreater(end["window_read_failures"], 0)
        self.assertEqual((end["window_reads"], end["window_last_error"]), (0, "engine_task_status_failed"))
        self.assertEqual(end["final"]["status"], "running")  # 마지막 읽기는 직접 한다
        self.assertNotIn("secret", json.dumps(end))

    def test_unexpected_port_error_gets_a_fixed_code(self):
        def setup(ports, meter, clock):
            ports.task_views = [RuntimeError("socket path /secret leaked")]
        _, _, _, evidence = run(setup)
        end = evidence.files["engine-end.json"]
        self.assertEqual((end["window_last_error"], end["final_error"]), ("engine_task_status_failed", "engine_task_status_failed"))
        self.assertNotIn("secret", json.dumps(end))


class TestInterruptedCallsB(unittest.TestCase):
    """B: 게이트웨이가 봉인 때 끊은 호출(cancelled_by_seal)의 미확인은 따로 세고 회차를 무효로 하지 않는다."""

    def gateway(self, decision, end=None, drop_completed=False, marker_changes=None):
        """게이트웨이가 실제로 쓰는 모양: 완료 호출 행(gen-1)과 끊긴 호출 행(cut) 둘, 표식의 결정별 셈은 그 행과 같다."""
        counts = {"forwarded": "forwarded_requests", "upstream_error": "upstream_errors", "cancelled_by_seal": "cancelled_by_seal"}

        def mutate(g):
            done = {"seq": 1, "decision": "forwarded", "method": "POST", "status": 200, "started_at": "2026-11-19T00:00:01Z",
                    "completed_at": "2026-11-19T00:00:02Z", "generation_id": "gen-1", "request_bytes": 1, "response_bytes": 1}
            row = {"seq": 2, "decision": decision, "method": "POST", "status": 200, "started_at": "2026-11-19T00:00:05Z",
                   "completed_at": "2026-11-19T00:00:11Z", "generation_id": "cut", "request_bytes": 1, "response_bytes": 0}
            if end:
                row["unfinished_end"] = end
            tally = {"forwarded_requests": 1, "upstream_errors": 0, "cancelled_by_seal": 0, "rejected_after_seal": 0}
            tally[counts[decision]] += 1
            if decision == "upstream_error":  # 끝 모양별 셈의 합이 upstream_errors와 같아야 한다(표식 모양)
                tally["upstream_error_ends"] = dict(llm_marker()["upstream_error_ends"], **{end: 1})
            g.marker = llm_marker(sealed_at="2026-11-19T00:00:10Z", generations=[
                llm_generation("gen-1"), llm_generation("cut", status="unverified", last="http_404", tries=40)],
                **dict(tally, **(marker_changes or {})))
            # 완료 행을 뺀 기록(#735 리뷰 재현): 표식은 그대로 두고 읽은 행만 빠진 모양. 순번은 다시 매겨 1부터다.
            g.llm_rows = [dict(row, seq=1)] if drop_completed else [done, row]
        return mutate

    def test_seal_cancellation_is_not_invalidating(self):
        result, _, _, evidence = run(mutate_gateway=self.gateway("cancelled_by_seal", "sealed_before_done"))
        self.assertEqual(result["status"], COMPLETE, result)
        self.assertEqual((evidence.files["llm-summary.json"]["unverified_interrupted"],
                          evidence.files["llm-summary.json"]["unverified"]), (1, 1))

    def test_seal_after_the_terminal_event_still_invalidates(self):
        # 종료 이벤트 줄을 읽은 뒤 봉인된 호출은 엔진이 출력을 썼을 수 있다(#735 리뷰). 끝 모양 칸이 없는 이전 행도 예외가 아니다.
        for end in ("sealed_after_done", None):
            with self.subTest(end=end):
                result, _, _, _ = run(mutate_gateway=self.gateway("cancelled_by_seal", end))
                self.assertEqual((result["status"], result.get("reasons")), (INVALID, ["llm_generation_unverified"]))

    def test_rows_that_do_not_match_the_marker_lose_the_exception(self):
        # log_complete는 쓰기 오류 없음일 뿐이다. 읽은 행이 표식의 셈·generation 목록과 다르면 끊김을 증명할 수 없어
        # 미확인을 그대로 무효로 센다(#735 리뷰: 완료 행만 빼면 예외로 빠지던 것)
        for label, mutate in (("dropped_completed", self.gateway("cancelled_by_seal", "sealed_before_done", drop_completed=True)),
                              ("count_mismatch", self.gateway("cancelled_by_seal", "sealed_before_done",
                                                              marker_changes={"cancelled_by_seal": 2})),
                              ("rejected_mismatch", self.gateway("cancelled_by_seal", "sealed_before_done",
                                                                 marker_changes={"rejected_requests": 1}))):
            with self.subTest(label=label):
                result, _, _, evidence = run(mutate_gateway=mutate)
                self.assertEqual((result["status"], result.get("reasons")), (INVALID, ["llm_generation_unverified"]))
                self.assertEqual(evidence.files["llm-summary.json"]["unverified_interrupted"], 0)

    def test_other_unverified_calls_still_invalidate(self):
        # B에서 호출자 쪽 끊김은 봉인 탓이라고 기록상 말할 수 없다(엔진은 봉인 때 멈추지 않음)
        result, _, _, _ = run(mutate_gateway=self.gateway("upstream_error", "client_closed_before_done"))
        self.assertEqual((result["status"], result["reasons"]), (INVALID, ["llm_generation_unverified"]))


if __name__ == "__main__":
    unittest.main()
