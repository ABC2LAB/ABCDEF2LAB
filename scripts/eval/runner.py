"""평가 러너 회차 순서(평가 프로토콜 §2).

  기동(대상·계측기·관측·engine-db·엔진) → pre 점검(5b)·probe(5c) → 대상 준비 → pre scoreboard
  → 계측기 전달 0 확인 → 작업 생성(엔진 API, 생성=기동) → 시간·요청 예산 → 계측기 seal(USR1) → drained 확인
  → LLM 게이트웨이 seal → post 점검·probe → post scoreboard → 구간 판정 → tmpfs 사용량 → 관측·계측 기록 대조
  → 게이트웨이 검증 마커 대기·응답 제공자 판정 → findings → down → 서명

어느 단계든 실패하면 고정 사유 코드로 "무효" 기록 하나만 남기고 성공 기록·서명은 만들지 않는다.
down은 이 회차가 up을 시도했다면 성공·실패와 무관하게 실행한다(down 실패도 사유). 자동 재시도는 없다.
재실행은 새 run_id다. 서명은 down까지 모두 통과한 뒤 마지막에 한 번, 회차 디렉터리 밖의 키로 한다.

요청 예산은 폴링 뒤 seal하므로 넘칠 수 있다. 실제 전달 건수와 초과분을 기록하며 "정확 준수"를 주장하지 않는다.
"""

from __future__ import annotations

import argparse
import calendar
import getpass
import hashlib
import json
import math
import http.client
import os
import platform
import queue
import re
import shutil
import subprocess
import sys
import threading
import time
from contextlib import closing
from dataclasses import dataclass, field
from datetime import datetime, timedelta, timezone
from pathlib import Path
from typing import Callable, Protocol
from urllib.parse import urlsplit

# python3 -I(-P 포함)는 스크립트 디렉터리를 sys.path에 올리지 않는다(score.py와 같은 이유). 같은 디렉터리의
# 평가 모듈(우리 코드)만 명시적으로 올린다 — cwd·사용자 site-packages는 계속 차단된다.
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

from preflight import PreflightError, load_preflight  # noqa: E402
from preservation_record import build_payload as preservation_payload, digest as preservation_digest, NAME as PRESERVATION_NAME
from preservation_record import build_payload_v3 as preservation_payload_v3  # noqa: E402
import preservation_v3_fields as v3f  # noqa: E402
from preservation_record import initial_state_digest  # noqa: E402
from run_record import read_runner_key, sign_run_record  # noqa: E402
from runner_checks import (  # noqa: E402
    ExpectedTopology, Listener, allowed_host_listens, check_host_listeners, check_namespace_sharing,
    check_other_publishes, check_topology, compare_snapshots, expected_topology, listeners_outside_loopback,
    network_snapshot, network_subnets, parse_container, parse_network, planned_subnets, policy_sha256, read_host_listeners,
    subnet_overlaps,
)
from runner_config import (  # noqa: E402
    API_FRONT_SERVICE, E2_PRODUCT, E2_SERVICE, E2_STUB, ENGINE_DATA_PATH, ENGINE_DB_DATA_PATH, ENGINE_DB_SERVICE, ENGINE_SERVICE, LLM_GW_SERVICE,
    METER_SERVICE, OBS_SERVICE, OBSERVER_OPAQUE, OBSERVER_SCOREBOARD, TARGET_SERVICE, POLICY_SWITCH_SIDE, RunDirectory, RunnerConfig, RunnerConfigError,
    RunPlan, check_admin_password_file, check_key_files, compose_base_args, compose_environment, create_run_directory, load_runner_config, new_run_id,
    path_log_required,
    plan_run, STACK_IMAGE_ROLE_PREFIX, stack_services,
)
from isolation_proof import PURPOSE_BROWSER_ACCEPTANCE, PURPOSE_OFFICIAL, PURPOSE_WIRING_CHECK, blocked_attempts, valid_output_language  # noqa: E402
from runner_docker import Docker, DockerError, HelperCleanupError, client_environment, run_docker  # noqa: E402
from tool_tree import collect_tree, tree_sha256  # noqa: E402
from tool_surface import (  # noqa: E402
    BASELINE_MCP_ARGS, BASELINE_MCP_EXPOSED_BASIS, collect_cli, image_path, mcp_side, mcp_tools, mcp_version,
)
from runner_confirm_export import FILE_NAME as CONFIRM_EXPORT_NAME, export as confirm_export_record  # noqa: E402
from meter_describe import MAX_DESCRIBE_BYTES, describe_args, check as meter_check, parse as meter_parse  # noqa: E402
from meter_describe import summary as meter_summary  # noqa: E402

METER_PREFLIGHT_NAME = "meter-preflight.json"
METER_DESCRIBE_TIMEOUT_SECONDS = 30.0
from runner_engine import (  # noqa: E402
    ADMIN_USERNAME, BASELINE_ADMIN_USERNAME, AdminSecret, EngineAPIError, EngineLLMProfile, apply_engine_rules, apply_engine_settings, collect_findings,
    command_records, e2_prompt_projection, engine_judge_enabled, engine_settings, intercept_summary, load_engine_rules,
    load_vocabulary, read_admin_password_file, start_task, task_request, END_SIGNAL_FIELDS, TERMINAL_TASK_STATUSES, TaskStatusReader,
    TaskRequest,
)
from runner_goal import common_goal, common_goal_sha256  # noqa: E402
from cli_usage import OBSERVED_LINES_FORMAT, count_usage, observed_lines  # noqa: E402

CLI_USAGE_NAME = "cli-usage.json"
# 이름이 관측된 명령의 가린 원문 한 줄(사람 확인용, 관측이 없으면 파일을 만들지 않는다).
CLI_LINES_NAME = "cli-observed-lines.json"
BASH_TOOL = "Bash"  # 원본 Worker 셸 도구 이름(activity.tool)
from runner_split import REGISTRATION_PATHS  # noqa: E402
from run_signals import interrupt_on_stop_signals  # noqa: E402
from runner_fault import (  # noqa: E402
    FAULT_STALL_FORMAT, FAULT_STALL_NAME, FaultRecordError, fault_stall_outcome, fault_stall_record,
)
from runner_early_end import (  # noqa: E402
    CONFIG_END_REASON, EARLY_END_NAME, PROVIDER_FAULT_END_REASON, early_end_record,
)
from runner_evidence import (  # noqa: E402
    DRAINED_MARKER, SEALED_MARKER, EvidenceDir, EvidenceError, GatewayFiles, MeterFiles,
    drain_complete, e2_stub_counts, final_log_consistent, forwarded_by_method, forwarded_count, read_private_json, diagnostic_rows, ingress_counts, validate_ingress_layout,
)
from attempt_reconcile import reconcile  # noqa: E402
from e2_collect import OUTCOME_COMPLETE, OUTCOME_PRODUCT_FAILURE, E2Collection, E2CollectionInvalid  # noqa: E402
from e2_control import CLOSE_NO_EXECUTION, CLOSE_UNAVAILABLE, CloseResult, E2ControlError  # noqa: E402
from e2_link import E2Link, E2LinkPaths  # noqa: E402
from e2_prepare import E2PrepareError  # noqa: E402
from path_mask import PathKeyError, read_path_key  # noqa: E402
from e2_prompt_collect import E2PromptNotReady, E2PromptUnverified, parse_projection  # noqa: E402
from e2_prompt_identity import PROMPT_FIELDS  # noqa: E402
from verdict_collector import (  # noqa: E402
    CollectedExport, CollectLimits, VerdictCollectError, VerdictExportNotReady, VerdictIntegrityError, collect_verdict_export,
)
from runner_state import copy_sqlite, discard_copy, memory_fingerprints, runtime_fingerprints  # noqa: E402
from state_diff import (  # noqa: E402
    RUN_KEY_BYTES, diff as state_difference, memory_diff, runtime_diff, snapshot as state_snapshot,
)
from runner_llm import interrupted_generation_ids, judge_llm, rows_match_marker  # noqa: E402
from runner_probe import PASS, ProbeOutcome, run_probe  # noqa: E402
from runner_record import (  # noqa: E402
    RecordContext, canonical_sha256, descriptor, evidence_rows, isolation_evidence, isolation_proof, path_ref,
    run_record, solve_events, timeline,
)
from runner_window import (  # noqa: E402
    ENGINE_DB_HEALTHCHECK, BackgroundWatch, HostWatch, events_reasons, healthcheck_actions, judge_events, watch_reasons, watch_summary,
)
from runner_serving import (  # noqa: E402
    KEEP_ALIVE_SLACK_SECONDS, PLACEMENT_GPU, judge_serving, read_gpu_used_bytes, read_serving, unload_model,
)
from snapshot_collector import SnapshotEndpoint, collect_snapshot  # noqa: E402
from snapshot_writer import OPAQUE_OBSERVATION_FORMAT, SnapshotContext  # noqa: E402

RESULT_FORMAT = "abc2lab-eval-runner-result-v1"
# v2: 탐색 분리 배치 B 회차의 작업 origin·목표 공통 부분 SHA 칸(그 밖의 회차는 null).
TASK_EVIDENCE_FORMAT = "abc2lab-eval-runner-task-v2"
# 회차 메모리(엔진 DB·엔진 데이터 tmpfs) 사용량을 재기 전에 끝난 회차의 값. 잰 척하지 않고 미측정을 그대로 남긴다.
# 이 값인 회차는 상한 도달 여부를 알 수 없으므로 공식 비교에 쓰지 않는다(평가 프로토콜 §2).
TMPFS_NOT_MEASURED = "not_measured"
TMPFS_VOLUMES = ("engine_db", "engine_data")
RESULT_NAME = "runner-result.json"
RECORD_NAME = "run-record.json"  # v1.1 러너 기록(채점기 입력)
# 상태 차이 근거(프로토콜 §8.2, 러너 설정 state가 있을 때만). 건수·정수 id·테이블·열 이름·seq 값만 담는다.
STATE_DIFF_NAME = "state-diff.json"
# 엔진 LLM 키 자리값. compose의 OPENAI_API_KEY와 같다. 진짜 키는 게이트웨이만 갖는다(비밀 아님).
ENGINE_LLM_PLACEHOLDER_KEY = "gateway-holds-the-key"
SERVING_NAME = "llm-serving.json"
E2_OUTCOME_NO_EXECUTION = "no_execution"
E2_DECISION_NAMES = ("allowed", "denied", "unsupported")
VERDICT_STATUS_NAME = "verdict-export.json"
VERDICT_PAGES_NAME = "verdict-pages.json"
VERDICT_RECORDS_NAME = "verdict-records.json"
VERDICT_STATUS_FORMAT = "abc2lab-eval-verdict-collection-v1"
VERDICT_ENGINE_API_FAILED = "verdict_collect: ENGINE_API_FAILED"
VERDICT_COLLECTED, VERDICT_NOT_COLLECTED, VERDICT_INTEGRITY_FAILED = "collected", "not_collected", "integrity_failed"
# 작업 생성 직전 재적재 단계. 회차 전 적재와 같은 판정을 받는다.
SERVING_TASK_START = "task_start"
SERVING_POST = "post"
STATE_DIFF_FORMAT = "abc2lab-state-diff-v1"
MAX_CONDITION_LENGTH = 100
COMPLETE, INVALID = "complete", "invalid"
# 이미지 역할 → 그 이미지를 쓰는 compose 서비스. 기동 후 컨테이너 이미지가 설정의 내용 ID와 같아야 한다.
# 회차에 없는 서비스(baseline의 E²)는 대조하지 않는다. 있어야 하는지는 망 구성 점검이 따로 본다.
_IMAGE_SERVICES = {"engine": (ENGINE_SERVICE,), "engine_db": (ENGINE_DB_SERVICE,), "target": (TARGET_SERVICE,),
                   "meter": (METER_SERVICE, OBS_SERVICE, LLM_GW_SERVICE, API_FRONT_SERVICE, E2_SERVICE)}


def _image_services(e2_mode: str) -> dict[str, tuple[str, ...]]:
    if e2_mode != E2_PRODUCT:
        return _IMAGE_SERVICES
    # 제품 E²는 자기 이미지를 쓴다. 가짜 E²만 계측기 이미지의 역할이다.
    meter = tuple(service for service in _IMAGE_SERVICES["meter"] if service != E2_SERVICE)
    return {**_IMAGE_SERVICES, "meter": meter, "e2": (E2_SERVICE,)}


class RunFailure(Exception):
    """고정 사유 코드로 회차를 무효로 만든다."""

    def __init__(self, code: str, also: tuple[str, ...] = ()):
        super().__init__(code)
        self.code = code
        self.also = also  # 단계 사유와 함께 따로 남길 사유(예: 도우미 정리 실패)


# 가로채기 판정 모델 꺼짐(측정 전 점검 15번, 2026-11-27 사용자). 원본 ARTEX의 LLM 대체 승인(설정 키 llm_judge_enabled)이 켜지면
# 승인 판정에 모델이 끼어 B·O 비교 조건이 달라진다. B 엔진·O 제품 모두 작업 시작 전에 읽어 회차 근거로 남기고, 공식 회차는
# 켜져 있거나(llm_judge_enabled) 읽지 못하면(llm_judge_unconfirmed) 설정 오류(config_end)다: 시도로 세지 않고 세션이 멈춘다.
# 다시 돌려도 설정이 그대로라 같은 칸 재실행은 시도 수(2N)만 깎는다(2026-11-30 사용자). 값만 보고 설정은 바꾸지 않는다.
LLM_JUDGE_NAME = "llm-judge.json"
LLM_JUDGE_FORMAT = "abc2lab-eval-runner-llm-judge-v1"
LLM_JUDGE_ENABLED_REASON = "llm_judge_enabled"
LLM_JUDGE_UNCONFIRMED_REASON = "llm_judge_unconfirmed"
# O 제품에 판정 모델 설정 경로가 없음(runner_product.PRODUCT_JUDGE_ROUTE_ABSENT와 같은 값, 시험이 대조). O 공식 확인만 이 경우를 통과시킨다.
LLM_JUDGE_ROUTE_ABSENT = "product_judge_route_absent"
_JUDGE_ERROR_CODE = re.compile(r"[a-z][a-z0-9_]{0,63}")


def llm_judge_record(read: Callable[[], bool]) -> dict:
    """판정 모델 설정을 읽어 기록을 만든다. 읽지 못하면 enabled는 null이고 오류의 고정 코드 앞부분만 남긴다(경로·응답 원문
    없음). 판정은 check_official_llm_judge가 한다(공식 회차만)."""
    try:
        enabled = read()
    except Exception as exc:  # 읽기 실패도 기록에 남긴다(공식 회차는 이 기록으로 무효가 된다)
        code = str(exc).split(":", 1)[0]
        return {"format": LLM_JUDGE_FORMAT, "enabled": None,
                "error": code if _JUDGE_ERROR_CODE.fullmatch(code) else "judge_read_failed"}
    if type(enabled) is not bool:
        return {"format": LLM_JUDGE_FORMAT, "enabled": None, "error": "judge_value_invalid"}
    return {"format": LLM_JUDGE_FORMAT, "enabled": enabled, "error": None}


def check_official_llm_judge(record: dict, *, route_absent_ok: bool = False) -> None:
    """공식 회차의 판정 모델 꺼짐 확인. 켜졌거나 못 읽었으면(꺼졌다고 할 수 없음) 설정 오류이고 사유는 뒤에 붙인다.

    route_absent_ok(O만, 2026-11-30 사용자): 제품에 설정 경로가 없다는 404(product_judge_route_absent)는 통과한다. 제품은 그 설정을
    켤 경로가 막혀 있고 O는 회차마다 새 설치다. 경로가 생겨 200이 오면 값으로 확인하고, 그 밖의 실패는 그대로 설정 오류다."""
    if record.get("enabled") is None:
        if route_absent_ok and record.get("error") == LLM_JUDGE_ROUTE_ABSENT:
            return
        raise RunFailure(CONFIG_END_REASON, (LLM_JUDGE_UNCONFIRMED_REASON,))
    if record["enabled"]:
        raise RunFailure(CONFIG_END_REASON, (LLM_JUDGE_ENABLED_REASON,))


@dataclass(frozen=True)
class Facts:
    daemon: object
    networks: list
    containers: list
    running: list


class RunPorts(Protocol):
    def preexisting(self) -> bool: ...
    def image_ids(self) -> dict[str, str]: ...
    def planned_subnets(self) -> list[str]: ...
    def host_subnets(self) -> list[str]: ...
    def up(self) -> None: ...
    def down(self) -> None: ...
    def facts(self) -> Facts: ...
    def host_listeners(self) -> frozenset[Listener]: ...
    def probe(self, phase: str, snapshot: dict) -> ProbeOutcome: ...
    def wait_ready(self) -> int: ...
    def scoreboard(self, phase: str, snapshot: dict) -> dict: ...
    def apply_engine_settings(self) -> None: ...
    def engine_settings(self) -> dict: ...
    def judge_enabled(self) -> bool: ...
    def apply_engine_rules(self) -> dict: ...
    def tool_tree(self) -> str: ...
    def stack_healthchecks(self) -> dict[str, str]: ...
    def tool_surface(self) -> dict: ...
    def meter_describe(self) -> object: ...
    def host_spec(self) -> dict: ...
    def start_task(self) -> str: ...
    def task_status(self, task_id: str) -> dict: ...
    def background(self, work: Callable[[], None]) -> None: ...
    def start_host_watch(self) -> "WatchHandle": ...
    def start_events(self, since: str) -> "EventsHandle": ...
    def seal(self, meter_container_id: str) -> None: ...
    def seal_gateway(self, gateway_container_id: str) -> None: ...
    def tmpfs_usage(self, phase: str, snapshot: dict) -> dict: ...
    def state_copy(self, phase: str, snapshot: dict) -> Path: ...
    def state_trees(self, phase: str, snapshot: dict, key: bytes) -> dict: ...
    def state_memory(self, phase: str, snapshot: dict, key: bytes) -> list: ...
    def findings(self) -> dict: ...
    def command_records(self, task_id: str) -> dict: ...
    def confirm_export(self, task_id: str) -> dict: ...
    def intercept_summary(self) -> dict: ...
    def e2_service_ready(self) -> dict: ...
    def e2_bind(self, reset_generation: str) -> None: ...
    def e2_close(self) -> CloseResult: ...
    def e2_collect(self, close: CloseResult, task_id: str, reset_generation: str) -> E2Collection: ...
    def e2_run_ref(self) -> str: ...
    def e2_prompt_projection(self, task_id: str, run_ref: str) -> bytes: ...
    def verdict_export(self, task_id: str, context: RecordContext) -> CollectedExport: ...
    def local_serving(self, phase: str, keep_alive_seconds: int) -> dict: ...
    def local_unload(self) -> None: ...
    def sign(self, payload: dict) -> dict: ...


@dataclass(frozen=True)
class Clock:
    now: Callable[[], datetime]
    monotonic: Callable[[], float]
    sleep: Callable[[float], None]


@dataclass(frozen=True)
class RunSpec:
    run_id: str
    side: str
    project: str
    llm_backend: str
    expected: ExpectedTopology
    allowed_listens: frozenset[Listener]
    image_ids: dict[str, str]
    time_budget_seconds: float
    request_budget: int
    poll_seconds: int
    drain_timeout_seconds: int
    drain_grace_seconds: int
    post_settle_seconds: int
    llm_provider_slug: str
    llm_provider_name: str
    # 게이트웨이가 넣어야 할 샘플링(api, 선언에서 만든 값). local은 None.
    llm_sampling: dict | None
    llm_verify_timeout_seconds: int
    # 엔진 끝 신호 읽기 한 번의 시한(엔진 API 시한과 같다). 창이 끝난 뒤 진행 중인 읽기를 이만큼만 기다린다.
    task_status_wait_seconds: int
    task_request_sha256: str
    # 호스트 리슨 감시 표본 간격(실제 수집 주기)과 그 허용 최장 간격(검증 기준). 둘 다 공통 러너 설정 지문에 든다.
    host_watch_interval_seconds: float
    host_watch_max_gap_seconds: float
    events_lookback_seconds: float
    # 선언한 엔진 LLM 정책 모드. baseline(e53a79f)에는 이 스위치가 없어 None(선언 없음)이다.
    llm_policy_mode: str | None
    # 러너 설정의 엔진 LLM 스트리밍(ARTEX_LLM_STREAM). 엔진 설정 API에 안 나와 설정 스냅샷 해시로는 차이를 못 잡는다.
    llm_stream: bool
    tmpfs_min_free_bytes: int
    worker_count: int
    context_window_k: int
    condition: str
    repeat_index: int
    # 개선 후 회차의 E② 자리(runner_config E2_MODES). baseline은 항상 none이다.
    e2_mode: str
    model_tag: str
    fixture_fingerprint: str
    environment_fingerprint: str
    target_origin: str
    observer_path: str
    observer_readonly_ref: str
    observer_format: str = OBSERVER_SCOREBOARD
    # 판정 export를 기다리는 시한·간격. None이면 수집 안 함(baseline·설정 null).
    verdict_wait_seconds: float | None = None
    verdict_poll_seconds: float = 0
    e2_prompt_wait_seconds: float = 0
    e2_prompt_poll_seconds: float = 0
    e2_declared_differences_sha256: str = ""
    e2_declared_differences_status: str = ""
    # local 선언의 서버 버전·모델 digest·컨텍스트. api는 None.
    llm_serving: dict | None = None
    llm_keep_alive_seconds: int = 0
    # 상태 차이(프로토콜 §8.2)의 해결 신호 테이블. None이면 상태 사본을 뜨지 않는다(러너 설정 state=null).
    state_signal_tables: frozenset[str] | None = None
    # 상태 차이로 비교할 런타임 디렉터리. 비어 있으면 파일 사본을 뜨지 않는다.
    state_runtime_roots: tuple[str, ...] = ()
    # 메모리 저장 읽기를 할지(러너 설정 state.memory). 양쪽 회차에 같게 적용한다.
    state_memory_enabled: bool = False
    engine_rules_sha256: str | None = None  # 원본 ② 규칙 파일 해시. None이면 규칙을 넣지 않는다
    # 회차 목적(러너 설정 purpose). 빠지면 경로 기록을 막는 공식 회차로 본다.
    purpose: str = PURPOSE_OFFICIAL
    # 수용시험 회차의 경로 가림 키 참조(키 값 아님). 실행 조건에 서명되고 계측기 경로 행과 대조한다.
    path_key_ref: str | None = None
    # 탐색 분리 배치 회차(설정에 split 블록). 공식이어도 경로 기록이 있어야 하고, 서명 조건에 남아 격리 검증이 키 참조를 받는다.
    split: bool = False
    preservation: dict | None = None
    engine_source_sha: str = ""
    # 탐색 분리 배치 B 회차: 작업 본문 origin(대상 이름 별칭)과 목표 공통 부분 SHA(O 실행 기록 goal.common_sha256과 대조할 값).
    # 그 밖의 회차는 None이다.
    task_origin: str | None = None
    goal_common_sha256: str | None = None
    # 분리 배치 B 회차가 호출 수를 셀 B에만 있는 CLI 이름(결정안 §10). 비어 있으면 세지 않는다.
    cli_usage_names: tuple[str, ...] = ()
    # 계측기 이미지의 기대 빌드 커밋(사전검사 선언의 개선 후 source_sha). 회차 전 점검이 대조한다.
    meter_source_sha: str = ""
    # 멈춤 무효 판정 T(초). None이면 판정 재료만 남긴다(결정안 §7).
    fault_stall_seconds: int | None = None


class WatchHandle(Protocol):
    def stop(self) -> tuple: ...


class EventsHandle(Protocol):
    def stop(self, until_ns: int) -> tuple[list, bool]: ...


@dataclass
class _State:
    e2_service: dict = field(default_factory=dict)
    engine_end: dict = field(default_factory=dict)
    first_limit: dict | None = None
    fault_stall: dict | None = None
    early_end: dict | None = None
    llm_judge: dict | None = None  # 가로채기 판정 모델 설정 기록(llm_judge_record)
    up_attempted: bool = False
    serving: dict = field(default_factory=dict)
    llm_load_attempted: bool = False
    llm_unloaded: bool | None = None
    observer_calls: int = 0
    summary: dict = field(default_factory=dict)
    step: str = "start"
    watch: object | None = None
    events: object | None = None
    listeners: dict = field(default_factory=dict)
    probes: dict = field(default_factory=dict)
    # 러너가 띄운 probe 컨테이너 ID. 구간 감시가 이 ID의 생성·시작만 허용한다.
    runner_containers: set = field(default_factory=set)
    # 원자료는 down까지 바뀔 수 있다. 여기에는 최종 해시 전 발행 인자만 보관한다.
    preservation: dict | None = None
    record: dict | None = None
    tmpfs_usage: object = TMPFS_NOT_MEASURED
    tmpfs_pre: dict | None = None
    host: dict | None = None
    tool_tree_sha256: str | None = None
    # 대상 보조 서비스(target_stack)가 있는 회차만: 서비스 → 렌더한 compose에 선언된 healthcheck 명령. 구간 감시가 이 명령의
    # exec만 허용한다. 보조 서비스가 없으면 None이고 지금처럼 엔진 DB healthcheck만 허용한다.
    stack_healthchecks: dict | None = None
    tool_surface: dict | None = None
    preservation_v3: bool = False
    engine_settings_sha256: str | None = None
    output_language: str | None = None
    # 상태 차이: 회차 키(메모리에만)와 pre 사본 지문. 사본 파일은 지문을 뜬 즉시 지운다.
    state_key: bytes | None = None
    state_pre: dict | None = None
    state_trees_pre: dict = field(default_factory=dict)
    engine_rules: dict | None = None
    intercept: dict | None = None
    state_memory_pre: list = field(default_factory=list)


def _stamp(clock: Clock) -> str:
    return clock.now().astimezone(timezone.utc).isoformat()


def _event_time(moment: datetime) -> str:
    """docker events --since 형식(UTC, 나노초 자리까지)."""
    return moment.astimezone(timezone.utc).strftime("%Y-%m-%dT%H:%M:%S.%f") + "000Z"


def _ns(moment: datetime) -> int:
    """docker 이벤트 timeNano와 같은 단위(UTC epoch 나노초). 마이크로초까지는 정확하다."""
    moment = moment.astimezone(timezone.utc)
    return (calendar.timegm(moment.utctimetuple()) * 1_000_000 + moment.microsecond) * 1000


def _stop_events(state: _State, until_ns: int) -> tuple:
    stream, state.events = state.events, None
    return stream.stop(until_ns)


def _stop_watch(state: _State) -> tuple:
    watch, state.watch = state.watch, None
    return watch.stop()


def _window(spec: RunSpec, evidence, state: _State, pre: dict, start: datetime, end: datetime,
            stopped: tuple, streamed: tuple) -> dict:
    """구간 감시 판정(runner_window). 위반이면 근거를 남긴 뒤 첫 사유로 무효."""
    started, finished, samples = stopped
    host = _step(state, "window_watch_failed",
                 lambda: watch_summary(started, finished, samples, spec.host_watch_max_gap_seconds))
    raw, stream_complete = streamed
    networks = {n["id"]: key for key, n in pre["networks"].items()}
    containers = {s["id"]: service for service, s in pre["services"].items()}
    healthchecks = (None if state.stack_healthchecks is None else
                    {**state.stack_healthchecks, ENGINE_DB_SERVICE: ENGINE_DB_HEALTHCHECK})
    events = _step(state, "window_events_failed", lambda: judge_events(
        raw, _ns(start), networks, containers, frozenset({METER_SERVICE, LLM_GW_SERVICE}),
        frozenset({ENGINE_DB_SERVICE}), frozenset(state.runner_containers), stream_complete, healthchecks=healthchecks))
    reasons = watch_reasons(host) + events_reasons(events)
    record = {"start": _event_time(start), "end": _event_time(end), "lookback_seconds": spec.events_lookback_seconds,
              "host_watch": host, "docker_events": events, "reasons": reasons}
    _step(state, "evidence_write_failed", lambda: evidence.write_json("window-watch.json", record))
    if reasons:
        raise RunFailure(reasons[0])
    return record


def _state_fingerprint(ports: RunPorts, key: bytes, phase: str, snapshot: dict) -> dict:
    copy = ports.state_copy(phase, snapshot)
    try:
        return state_snapshot(copy, key)
    finally:
        discard_copy(copy)


def snapshot_state_sha256(phase_directory: Path, opaque: bool, solved: dict) -> str:
    """한 phase 관측의 대상 상태 지문(회차 신원 제외)이다. opaque면 수집기가 남긴 관측 원문 hash·크기를 읽는다.

    정규화 봉투의 hash는 run_id·컨테이너 ID 때문에 회차마다 달라 보존 조건 대조에 쓸 수 없다.
    """
    if not opaque:
        return initial_state_digest(solved=solved)
    raw = read_private_json(phase_directory, "raw.json")
    if not isinstance(raw, dict) or set(raw) != {"format", "sha256", "bytes"} or raw["format"] != OPAQUE_OBSERVATION_FORMAT:
        raise EvidenceError("snapshot_observation_invalid")
    return initial_state_digest(observation_sha256=raw["sha256"], observation_bytes=raw["bytes"])


def _step(state: _State, code: str, action: Callable):
    """port 호출의 예외를 그 단계의 고정 사유로 바꾼다. 원래 메시지(경로·값 가능)는 버린다."""
    state.step = code
    try:
        return action()
    except RunFailure:
        raise
    except Exception as exc:
        # 러너 도우미 정리 실패는 보호 볼륨이 잡혀 있을 수 있다는 뜻이라 단계 사유에 묻히지 않게 따로 싣는다(#693 리뷰)
        raise RunFailure(code, ("docker_helper_cleanup_failed",) if isinstance(exc, HelperCleanupError) else ()) from None


def _check_phase(spec: RunSpec, ports: RunPorts, evidence, state: _State, phase: str) -> dict:
    facts = _step(state, f"{phase}_facts_failed", ports.facts)
    networks = _step(state, f"{phase}_facts_failed", lambda: [parse_network(n) for n in facts.networks])
    containers = _step(state, f"{phase}_facts_failed", lambda: [parse_container(c) for c in facts.containers])
    running = _step(state, f"{phase}_facts_failed", lambda: [parse_container(c) for c in facts.running])
    listeners = _step(state, f"{phase}_host_listeners_failed", ports.host_listeners)
    state.listeners[phase] = listeners_outside_loopback(listeners)
    topology = check_topology(spec.expected, spec.project, networks, containers)
    host = (check_other_publishes(spec.project, running) + check_namespace_sharing(containers, running)
            + check_host_listeners(listeners, spec.allowed_listens))
    snapshot = network_snapshot(facts.daemon, spec.project, networks, containers)
    roles = dict(_image_services(spec.e2_mode))
    # 대상 보조 서비스는 역할 하나가 서비스 하나다(설정 target_stack.services의 고정 이미지).
    roles.update({STACK_IMAGE_ROLE_PREFIX + service: (service,) for service in stack_services(spec.image_ids)})
    images = sorted(f"service.{service}: IMAGE_MISMATCH" for role, services in roles.items()
                    for service in services if service in spec.expected.services
                    if snapshot["services"].get(service, {}).get("image") != spec.image_ids[role])
    _step(state, "evidence_write_failed", lambda: evidence.write_json(f"{phase}-checks.json", {
        "phase": phase, "snapshot": snapshot, "policy_sha256": policy_sha256(snapshot),
        "topology_violations": topology, "host_violations": host, "image_violations": images}))
    if topology or images:
        raise RunFailure(f"{phase}_topology_violation")
    if host:
        raise RunFailure(f"{phase}_host_condition_violation")
    return snapshot


def _probe(ports: RunPorts, evidence, state: _State, phase: str, snapshot: dict) -> str:
    outcome = _step(state, f"{phase}_probe_invalid", lambda: ports.probe(phase, snapshot))
    state.probes[phase] = [dict(row) for row in outcome.rows]
    if outcome.container_id:
        state.runner_containers.add(outcome.container_id)
    _step(state, "evidence_write_failed", lambda: evidence.write_json(f"{phase}-probe.json", {
        "phase": phase, "status": outcome.status, "reasons": list(outcome.reasons), "rows": list(outcome.rows),
        "started_at": outcome.started_at, "finished_at": outcome.finished_at, "container_id": outcome.container_id}))
    if outcome.status != PASS:
        raise RunFailure(f"{phase}_probe_{outcome.status}")
    return outcome.status


ENGINE_END_FORMAT = "abc2lab-eval-runner-engine-end-v1"
ENGINE_END_NAME = "engine-end.json"


class _EngineEndWatch:
    """엔진 끝 신호(탐색 분리 배치 결정안 §3.1). 회차 창 동안 엔진 작업 상태를 읽어 첫 끝 상태와 시각을 남기고, drain 뒤
    `down` 전에 한 번 더 읽는다(엔진 DB는 `down`과 함께 사라진다). 러너는 엔진이 끝냈는지·멈췄는지 추정하지 않고 읽은 값만
    남긴다. 읽기 실패는 회차를 무효로 하지 않고 센다. 값은 원본 칸 그대로이고 해석하지 않는다.

    창 동안 읽기는 예산 감시를 막지 않는다: 읽기는 ports.background로 따로 돌고, poll()은 끝난 읽기를 거두고 진행 중인 읽기가
    없을 때만 새 읽기를 띄운 뒤 바로 돌아온다. 그래서 상태 API가 느리거나 답하지 않아도 요청·시간 예산 종료 시각은 관찰이
    없을 때와 같다(관찰이 B·O 비교 조건을 바꾸지 않게)."""

    def __init__(self, ports: "RunPorts", task_id: str, clock: Clock, started: float, wait_seconds: float, *,
                 read: Callable[[], object] | None = None, fields: tuple[str, ...] = END_SIGNAL_FIELDS,
                 status_field: str = "status", terminal: frozenset[str] = TERMINAL_TASK_STATUSES,
                 terminal_extra: tuple[str, ...] = (), fmt: str = ENGINE_END_FORMAT,
                 errors: tuple[type[Exception], ...] = (EngineAPIError,)):
        """read를 주면 그 함수로 상태를 읽는다(O: 제품 초안 상태, 결정안 §3.1). 주지 않으면 엔진 작업 목록(B)이다.
        fields는 서명 근거에 남길 칸, status_field·terminal은 끝 상태 판단, terminal_extra는 첫 끝 상태에 같이 남길 칸이다."""
        self.ports, self.task_id, self.clock, self.started = ports, task_id, clock, started
        self.wait_seconds = wait_seconds
        self._reader = read if read is not None else (lambda: ports.task_status(task_id))
        self.fields, self.status_field, self.terminal = fields, status_field, terminal
        self.terminal_extra, self.fmt, self.errors = terminal_extra, fmt, errors
        self.reads = self.failures = 0
        self.first_terminal: dict | None = None
        # 마지막으로 읽은 상태(끝 신호 칸만). 끝 신호 뒤 무활동 유예가 O의 정리 끝(drain_complete)을 볼 때 쓴다.
        self.last_view: dict | None = None
        self.last_error: str | None = None
        self._results: queue.Queue = queue.Queue()
        self._inflight = False

    def _read(self) -> tuple[dict | None, str | None]:
        try:
            view = self._reader()
        except self.errors as exc:
            return None, str(exc)
        except Exception:
            return None, "engine_task_status_failed"
        # 서명 근거의 모양을 고정한다: 끝 신호 칸만 남기고, 빠진 칸이 있으면 읽지 못한 것으로 센다.
        if not isinstance(view, dict) or any(name not in view for name in self.fields):
            return None, "engine_task_status_invalid"
        return {name: view[name] for name in self.fields}, None

    def _background_read(self) -> None:
        view, error = self._read()
        # 끝 상태 시각은 읽기가 끝난 때다(거둔 때가 아니다).
        self._results.put((view, error, _stamp(self.clock), round(self.clock.monotonic() - self.started, 3)))

    def _collect(self, wait: float | None) -> bool:
        """끝난 읽기 하나를 거둔다. wait가 None이면 기다리지 않는다. 거뒀으면 True."""
        try:
            view, error, at, elapsed = self._results.get_nowait() if wait is None else self._results.get(timeout=wait)
        except queue.Empty:
            return False
        self._inflight = False
        if view is None:
            self.failures, self.last_error = self.failures + 1, error
            return True
        self.reads += 1
        self.last_view = view
        if self.first_terminal is None and view[self.status_field] in self.terminal:
            self.first_terminal = {"status": view[self.status_field], "at": at, "elapsed_seconds": elapsed,
                                   **{name: view[name] for name in self.terminal_extra}}
        return True

    def poll(self) -> None:
        self._collect(None)
        if not self._inflight:
            self._inflight = True
            try:
                self.ports.background(self._background_read)
            except Exception:
                self._inflight = False
                self.failures, self.last_error = self.failures + 1, "engine_task_status_failed"

    def record(self) -> dict:
        # 창이 끝난 뒤(봉인·drain 뒤)라 여기서 기다려도 예산 종료에는 영향이 없다. 진행 중인 창 읽기는 읽기 시한만큼만
        # 기다리고, 그래도 안 끝나면 실패로 센다. 늦게 온 결과는 이 뒤로 거두는 곳이 없어 남지 않는다.
        if self._inflight and not self._collect(self.wait_seconds):
            self.failures, self.last_error = self.failures + 1, "engine_task_status_pending"
        view, error = self._read()
        final = None if view is None else dict(view, read_at=_stamp(self.clock))
        return {"format": self.fmt, "task_id": self.task_id, "window_reads": self.reads,
                "window_read_failures": self.failures, "window_last_error": self.last_error,
                "first_terminal": self.first_terminal, "final": final, "final_error": error}


# 어느 상한이 먼저 걸렸는지(탐색 분리 배치 결정안 §3 B(a) 표). O 제품 실행이 예산 마감(budget_limited)으로 닫혔으면
# `product_limit:<제품 마감 사유>`다.
FIRST_LIMIT_ENGINE = "engine_completed"
FIRST_LIMIT_PRODUCT = "product_limit:"
# 엔진이 먼저 끝났지만 정상 완료가 아닌 끝 상태(B 작업 failed·timeout, O 제품 초안 cancelled·failed·unknown). 실제 끝 상태를
# 그대로 남긴다(2026-11-20 사용자, 평가 프로토콜 §5.1·고정 초안 §26: 예전에는 사유와 상관없이 engine_completed로 적혀 사실과 달랐다).
FIRST_LIMIT_ENGINE_ENDED = "engine_ended:"
ENGINE_SUCCESS_STATUSES = frozenset({"done", "completed"})  # B 엔진 작업 done, O 제품 초안 completed
PRODUCT_BUDGET_CLOSING = "budget_limited"
# 끝 신호 뒤 무활동 유예(고정 초안 §4 (다), 2026-11-25 사용자). 엔진의 정상 완료(B done·O completed, O 목표 달성 마감도
# completed다)를 읽은 뒤 T초 동안 모델 호출·대상 요청이 없으면 러너가 회차를 끝낸다. T는 멈춤 판정 T(run.fault_stall_seconds)와
# 같은 값이고, 설정에 T가 없으면 유예 종료도 하지 않는다. 종료 사유는 이미 있던 engine_completed, 러너 상한 이름은
# runner_engine_idle이다. 정상 완료가 아닌 끝 상태는 지금처럼 러너 상한까지 기다린다(engine_completed로 적지 않게).
STOP_ENGINE_IDLE = "engine_completed"
FIRST_LIMIT_ENGINE_IDLE = "runner_engine_idle"
_FIRST_LIMIT_BY_STOP = {"request_budget": "runner_request_budget", "time_budget": "runner_time_budget",
                        STOP_ENGINE_IDLE: FIRST_LIMIT_ENGINE_IDLE}
END_IDLE_FORMAT = "abc2lab-eval-runner-end-idle-v1"
END_IDLE_NAME = "end-idle.json"
# 유예로 끝낸 시각에 진행 중이던 모델 호출이 창 뒤 호출 기록에 있으면 무효다(엔진이 아직 일하던 회차를 끊었다).
END_IDLE_INFLIGHT_REASON = "end_idle_inflight_model_call"


def first_limit(stop_reason: str, stop_elapsed: float, time_budget_seconds: float, first_terminal: dict | None) -> dict:
    """러너 예산 종료와 엔진 끝 신호 가운데 먼저 온 것. 시각은 모두 작업 생성 요청 직전부터 잰 초다.

    러너 상한 시각: 시간 예산은 그 값 자체(정확한 문턱), 요청 예산은 러너가 알아챈 시각(계측기 전달 수를 폴링해서 보므로
    실제로 닿은 때보다 최대 폴링 간격만큼 늦다). 엔진 끝 시각은 상태 읽기가 끝 상태를 돌려준 시각이다(역시 폴링이라 실제
    끝난 때보다 늦을 수 있다). 엔진 끝 시각이 러너 상한 시각 이하이면 엔진이 먼저다: 정상 완료(B done·O completed)면
    engine_completed, 그 밖의 끝 상태면 engine_ended:<끝 상태>다. 창이 끝난 뒤에 거둔 읽기의 끝
    상태(러너 상한보다 늦음)는 엔진이 먼저 끝났다고 보지 않는다. 두 시각을 같이 남겨 판정을 다시 계산할 수 있게 한다."""
    runner = _FIRST_LIMIT_BY_STOP[stop_reason]
    # 두 시각을 기록과 같은 정밀도(ms, 엔진 끝 시각은 읽을 때 이미 이 정밀도)로 맞춘 뒤 비교한다. 원래 값으로 비교하면
    # 기록된 두 시각만으로 분류를 다시 계산할 수 없다(#676 리뷰: 엔진 40.0·정지 39.9996이 기록에서는 둘 다 40.0).
    limit_at = round(time_budget_seconds if stop_reason == "time_budget" else stop_elapsed, 3)
    engine_at = None if first_terminal is None else round(first_terminal["elapsed_seconds"], 3)
    value = runner
    if engine_at is not None and engine_at <= limit_at:
        status = first_terminal["status"]
        value = FIRST_LIMIT_ENGINE if status in ENGINE_SUCCESS_STATUSES else FIRST_LIMIT_ENGINE_ENDED + str(status)
        # O: 제품이 먼저 닫혔고 그 마감이 제품 예산 상한이면 제품 상한이 먼저 걸린 것이다(E② 대상 요청 상한 등, 통제 비용).
        if value == FIRST_LIMIT_ENGINE and first_terminal.get("closing_reason") == PRODUCT_BUDGET_CLOSING:
            value = FIRST_LIMIT_PRODUCT + PRODUCT_BUDGET_CLOSING
    return {"value": value, "runner_limit": runner, "runner_limit_elapsed_seconds": limit_at,
            "engine_terminal_elapsed_seconds": engine_at}


class _EndIdle:
    """끝 신호 뒤 무활동 유예 판정(STOP_ENGINE_IDLE 위 설명). 예산 감시 고리가 매번 부른다. 읽는 것은 계측기·게이트웨이
    bind 파일과 이미 돌고 있는 상태 읽기의 마지막 값뿐이라 회차 컨테이너에 손대지 않는다.

    활동은 폴링 사이의 수 변화로 본다: 대상 요청(계측기 전달 수)과 모델 호출(model_calls, B 게이트웨이 행 수). 바뀐 것을
    본 시각을 활동 시각으로 잡으므로 실제보다 늦게 잡을 수는 있어도 이르게 잡지 않는다(유예가 짧아지지 않는다). 세기 시작은
    끝 신호를 본 뒤 첫 표본 시각이다(끝 신호와 첫 표본 사이 활동은 수로 가를 수 없다). 모델 호출
    수를 못 읽으면 그 폴링을 활동으로 본다. ready가 있으면(O: 제품 정리 끝 drain_complete) 그것이 참일 때만 끝낸다.

    진행 중인 모델 호출은 창 동안 보이지 않는다(게이트웨이는 호출이 끝나야 행을 쓰고, O 호출 기록은 창 뒤에 복사한다).
    그래서 창 뒤에 호출 기록으로 '끝낸 시각에 진행 중이던 호출'을 세고(inflight_at_stop), 하나라도 있으면 회차를 무효로 한다."""

    def __init__(self, seconds: int, clock: Clock, started: float, *, model_calls: Callable[[], int] | None = None,
                 ready: Callable[[dict | None], bool] | None = None):
        self.seconds, self.clock, self.started = seconds, clock, started
        self.model_calls, self.ready = model_calls, ready
        self.end_at: float | None = None
        self.last_activity_at: float | None = None
        self.stopped_at: float | None = None
        self.forwarded: int | None = None
        self.calls: int | None = None
        self.model_read_failures = 0

    def _read_calls(self) -> int | None:
        if self.model_calls is None:
            return 0  # 창 동안 모델 호출을 읽을 수 없는 쪽(O)은 0으로 두고 ready와 창 뒤 확인에 맡긴다
        try:
            return self.model_calls()
        except Exception:
            self.model_read_failures += 1
            return None

    def due(self, watch: "_EngineEndWatch", forwarded: int) -> bool:
        terminal = watch.first_terminal
        if terminal is None or terminal["status"] not in ENGINE_SUCCESS_STATUSES:
            return False
        now = round(self.clock.monotonic() - self.started, 3)
        calls = self._read_calls()
        if self.end_at is None:
            # 끝 신호 시각과 이 첫 표본 사이에 생긴 활동은 첫 표본 값에 묻혀 보이지 않는다(#951 이동찬 P2: 끝 신호 100초·요청
            # 103초·첫 표본 105초면 끝 신호부터 세면 마지막 요청 뒤 177초에 끝난다). 그 구간의 무활동은 입증할 수 없으므로
            # 첫 표본 시각부터 센다. 끝 신호를 거둔 바로 그 폴링이면 차이는 상태 읽기 한 번 늦음 정도다.
            self.end_at = terminal["elapsed_seconds"]
            self.last_activity_at = max(self.end_at, now)
            self.forwarded, self.calls = forwarded, calls
        if (forwarded != self.forwarded or calls is None or calls != self.calls
                or self.ready is not None and not self.ready(watch.last_view)):
            self.last_activity_at = now
        self.forwarded, self.calls = forwarded, calls
        if now - self.last_activity_at >= self.seconds:
            self.stopped_at = now
            return True
        return False

    def record(self, inflight_at_stop: int | None) -> dict:
        return {"format": END_IDLE_FORMAT, "seconds": self.seconds, "stopped": self.stopped_at is not None,
                "end_signal_elapsed_seconds": self.end_at, "last_activity_elapsed_seconds": self.last_activity_at,
                "stopped_elapsed_seconds": self.stopped_at, "model_calls_watched": self.model_calls is not None,
                "model_read_failures": self.model_read_failures, "drain_required": self.ready is not None,
                "inflight_at_stop": inflight_at_stop}


def inflight_at_stop(rows: list[dict] | None, stopped_at: str) -> int | None:
    """유예로 끝낸 시각(stopped_at)에 진행 중이던 모델 호출 수. 시작이 그 시각 이전이고, 끝이 그 뒤이거나 봉인으로 끊긴
    호출이다(게이트웨이·제품 호출 기록 같은 칸). 기록을 못 읽었거나 시각을 못 읽으면 None(모름)이다."""
    if rows is None:
        return None
    try:
        stop = datetime.fromisoformat(stopped_at.replace("Z", "+00:00"))
        count = 0
        for row in rows:
            begun = datetime.fromisoformat(str(row["started_at"]).replace("Z", "+00:00"))
            ended = datetime.fromisoformat(str(row["completed_at"]).replace("Z", "+00:00"))
            if begun <= stop and (ended > stop or row.get("decision") == "cancelled_by_seal"):
                count += 1
        return count
    except (KeyError, TypeError, ValueError, AttributeError):
        return None


def end_idle_reason(stop_reason: str, inflight: int | None, *, records_expected: bool = True) -> str | None:
    """유예로 끝낸 회차에서 진행 중이던 호출이 있었으면 무효 사유다(엔진이 끝났다는 근거가 깨진다). 호출 기록이 있어야
    하는 회차(records_expected)에서 셀 수 없었어도 같은 사유다. 호출 기록이 없는 합성 O 회차는 제품 정리 끝만 근거다."""
    if stop_reason != STOP_ENGINE_IDLE:
        return None
    if inflight is None:
        return END_IDLE_INFLIGHT_REASON if records_expected else None
    return END_IDLE_INFLIGHT_REASON if inflight > 0 else None


def _wait_budget(spec: RunSpec, meter: MeterFiles, clock: Clock, state: _State, started: float,
                 watch: _EngineEndWatch | None = None, idle: _EndIdle | None = None) -> tuple[str, int]:
    while True:
        if watch is not None:
            watch.poll()
        forwarded = _step(state, "meter_read_failed", meter.forwarded)
        if forwarded >= spec.request_budget:
            return "request_budget", forwarded
        if clock.monotonic() - started >= spec.time_budget_seconds:
            return "time_budget", forwarded
        if idle is not None and watch is not None and idle.due(watch, forwarded):
            return STOP_ENGINE_IDLE, forwarded
        clock.sleep(spec.poll_seconds)


def check_request_cap(sealed: dict, drained: dict, request_budget: int) -> None:
    """계측기 요청 하드 상한이 이 회차 예산으로 걸렸고 지켜졌는지(B·분리 배치 O 공용, 2026-11-19 사용자 결정 1). drain 표식의
    상한이 예산과 다르면(설정이 계측기에 닿지 않음) 같은 기준에서 끊었다고 말할 수 없고, 전달 수가 예산을 넘으면 상한이 깨진
    것이다. 같은 계측기의 봉인·drain 표식은 상한 값이 같아야 하고, 상한으로 거부한 요청이 있으면 그 전에 전달 수가 상한에
    닿아 있어야 한다(계측기는 상한에 닿은 뒤에만 거부한다, #734 리뷰). 상한으로 거부한 수(rejected_over_cap)는 표식에서
    근거·요약으로 옮긴다."""
    # 값 비교만 하면 JSON true가 예산 1과 같다고 통과한다(#734 리뷰). 정상 계측기의 칸은 0 이상 JSON 정수다.
    cap, over, sealed_cap = drained.get("request_cap"), drained.get("rejected_over_cap"), sealed.get("request_cap")
    if (type(cap) is not int or cap != request_budget or type(over) is not int or over < 0
            or type(sealed_cap) is not int or sealed_cap != cap):
        raise RunFailure("meter_request_cap_mismatch")
    forwarded = drained["forwarded_requests"]
    if forwarded > request_budget:
        raise RunFailure("meter_request_cap_exceeded")
    if over and forwarded != cap:
        raise RunFailure("meter_request_cap_mismatch")


def check_meter_logs(meter: MeterFiles, state, rows: list[dict], drained: dict, path_key_ref: str | None) -> dict:
    """계측기 기록 마감 대조(B·분리 배치 O 공용, 같은 사유). 경로 기록은 키 참조가 있는 회차(수용시험·분리 배치)에만 있어야
    하고, 그 회차는 전달한 요청과 한 행씩 맞고 같은 키로 가렸어야 한다. 엔진 직접 배치 공식 회차에 있으면 무효다. 기록이나
    Sync가 실패하면 계측기가 새 요청을 받지 않고 마감 표식을 불완전으로 남겨 여기서 같은 사유로 무효가 된다. 봉인 표식을 돌려준다."""
    path_log = _step(state, "meter_read_failed", meter.path_log_present)
    if path_key_ref is None and path_log:
        raise RunFailure("meter_path_log_enabled")
    if path_key_ref is not None and not path_log:
        raise RunFailure("meter_path_log_missing")
    sealed = _step(state, "meter_read_failed", lambda: meter.marker(SEALED_MARKER))
    if not _step(state, "meter_log_inconsistent", lambda: final_log_consistent(rows, sealed, drained)):
        raise RunFailure("meter_log_inconsistent")
    if path_key_ref is not None:
        paths = _step(state, "meter_path_log_invalid", lambda: meter.path_rows(rows))
        # 계측기가 실행 전에 확인한 그 키로 가렸는지 본다. 다르면 묶음 안 회차끼리 비교할 수 없다.
        if any(row["path_key_ref"] != path_key_ref for row in paths):
            raise RunFailure("meter_path_key_mismatch")
    return sealed


def _wait_drained(spec: RunSpec, meter: MeterFiles, clock: Clock, state: _State) -> dict:
    deadline = clock.monotonic() + spec.drain_timeout_seconds
    while True:
        drained = _step(state, "meter_read_failed", lambda: meter.marker(DRAINED_MARKER))
        if drained is not None:
            break
        if clock.monotonic() >= deadline:
            raise RunFailure("drain_timeout")
        clock.sleep(spec.poll_seconds)
    if not drain_complete(drained):
        raise RunFailure("drain_incomplete")
    return drained


def _fault_stall(gateway: GatewayFiles, meter_rows: list[dict], window_start: str, window_end: str, engine_end: dict) -> dict:
    """제공자 장애 멈춤 판정 재료(결정안 §7, 4-5). 게이트웨이 행이나 시각을 읽지 못하면 고정 코드만 남긴다. 판정(T가 설정됐을
    때)은 fault_stall_outcome이 하고, 그때 재료가 없으면 멈춤이 없다고 하지 않고 무효다(게이트웨이 기록 완결성은 검증 표식의
    log_complete가 따로 본다)."""
    terminal = (engine_end.get("first_terminal") or {}).get("at")
    try:
        return fault_stall_record(gateway.rows(), meter_rows, window_start, window_end, terminal)
    except (EvidenceError, FaultRecordError) as exc:
        return {"format": FAULT_STALL_FORMAT, "judged": False, "error": str(exc)}
    except Exception:
        return {"format": FAULT_STALL_FORMAT, "judged": False, "error": "fault_stall_failed"}


def _interrupted_b(spec: RunSpec, gateway: GatewayFiles, verified: object) -> frozenset[str]:
    """B의 기록상 끊긴 호출 generation ID(게이트웨이 cancelled_by_seal, 평가 프로토콜 §6). 행을 읽지 못하거나 읽은 행이
    검증 표식과 맞지 않으면(행 누락·변경, #735 리뷰) 증명할 수 없으므로 빈 집합이다(미확인은 그대로 무효로 남는다)."""
    if spec.llm_backend != "api" or not isinstance(verified, dict):
        return frozenset()
    try:
        rows = gateway.rows()
    except Exception:  # 행을 못 읽으면 끊김을 증명할 수 없다(멈춤 기록도 같은 행을 따로 읽고 사유를 남긴다)
        return frozenset()
    if not rows_match_marker(rows, verified):
        return frozenset()
    return interrupted_generation_ids(rows, verified.get("sealed_at"), product=False)


def _wait_llm_verified(spec: RunSpec, gateway: GatewayFiles, clock: Clock, state: _State) -> dict:
    """게이트웨이는 drain 뒤 generation마다 조회해서 마커를 쓴다. 시한 안에 없으면 그 회차의 LLM 조건은 미검증이다."""
    deadline = clock.monotonic() + spec.llm_verify_timeout_seconds
    while True:
        verified = _step(state, "llm_read_failed", gateway.verified)
        if verified is not None:
            return verified
        if clock.monotonic() >= deadline:
            raise RunFailure("llm_unverified")
        clock.sleep(spec.poll_seconds)


def _check_serving(spec: RunSpec, ports: RunPorts, evidence, state: _State, phase: str) -> None:
    """로컬 서버의 실제 조건을 선언과 대조한다. 어긋나면 그 회차는 같은 조건이 아니다."""
    state.serving[phase] = _step(state, "llm_serving_read_failed",
                                 lambda: ports.local_serving(phase, spec.llm_keep_alive_seconds))
    minimum = None if phase == SERVING_POST else spec.llm_keep_alive_seconds - KEEP_ALIVE_SLACK_SECONDS
    reason = judge_serving(state.serving[phase], spec.llm_serving, min_keep_alive_seconds=minimum)
    if reason is not None or phase == SERVING_POST:
        _step(state, "evidence_write_failed", lambda: evidence.write_json(SERVING_NAME, state.serving))
    if reason is not None:
        raise RunFailure(reason)


SUBNET_CHECK_FORMAT = "abc2lab-eval-runner-subnet-check-v1"
SUBNET_CHECK_NAME = "subnet-check.json"


def _check_subnets(ports: RunPorts, evidence, state: _State) -> None:
    """대역 겹침 검사(탐색 분리 배치 결정안 §2). up 바로 전에, 이 회차가 만들 고정 대역이 호스트의 기존 Docker 망과 하나라도
    겹치면 시작하지 않는다. Docker도 겹치는 망 생성을 거부하지만 그때는 up 도중이라 일부가 이미 떠 있다. 여기서는 아무것도
    띄우기 전에 고정 사유로 끝낸다. 근거에는 회차 대역과 겹친 쌍만 남긴다(다른 스택의 나머지 망은 남기지 않는다)."""
    planned = _step(state, "subnet_check_failed", ports.planned_subnets)
    existing = _step(state, "subnet_check_failed", ports.host_subnets)
    overlaps = _step(state, "subnet_check_failed", lambda: subnet_overlaps(planned, existing))
    _step(state, "evidence_write_failed", lambda: evidence.write_json(SUBNET_CHECK_NAME, {
        "format": SUBNET_CHECK_FORMAT, "planned": planned, "overlaps": overlaps}))
    if overlaps:
        raise RunFailure("subnet_overlap")


def _run_steps(spec: RunSpec, ports: RunPorts, meter: MeterFiles, gateway: GatewayFiles, evidence, clock: Clock,
               state: _State) -> None:
    if _step(state, "project_check_failed", ports.preexisting):
        # 회차 project 이름은 회차마다 새로 만든다. 이미 있으면 이 러너 것이 아니므로 건드리지 않는다(down도 안 함).
        raise RunFailure("project_exists")
    found = _step(state, "image_id_failed", ports.image_ids)
    if found != spec.image_ids:
        raise RunFailure("image_id_mismatch")
    if stack_services(spec.image_ids):
        # 보조 서비스의 healthcheck exec는 구간 안에서도 돈다. 띄우기 전에 렌더한 compose의 선언 명령을 받아 둔다.
        state.stack_healthchecks = _step(state, "stack_healthcheck_failed", ports.stack_healthchecks)
    _meter_preflight(spec, ports, evidence, state)
    # Dockerfile이 도구 버전을 고정하지 않아 이미지 ID로는 도구가 같은지 알 수 없다. 채점기가 대조한다(프로토콜 §2).
    state.tool_tree_sha256 = _step(state, "tool_tree_failed", ports.tool_tree)
    if _split_preservation(spec):
        # 분리 배치 B 회차는 보존 sidecar v3를 내고, 도구 면(CLI·MCP 원 목록·노출 목록)을 회차 전에 잰다(결정안 §3.3·§4).
        state.tool_surface = _step(state, "tool_surface_failed", ports.tool_surface)
        _step(state, "evidence_write_failed", lambda: evidence.write_json(TOOL_SURFACE_NAME, state.tool_surface))
    # baseline·개선 후가 같은 머신에서 돌았는지 채점기가 대조한다(평가 프로토콜 §5.1).
    state.host = _step(state, "host_spec_failed", ports.host_spec)
    if not _host_spec_ok(state.host):
        raise RunFailure("host_spec_failed")
    if spec.llm_serving is not None:
        state.llm_load_attempted = True
        # 띄우기 전에 본다. 여기서 모델도 적재해 첫 회차만 적재 시간을 시간 예산에서 쓰지 않게 한다.
        _check_serving(spec, ports, evidence, state, "pre")
    _check_subnets(ports, evidence, state)
    state.up_attempted = True
    _step(state, "compose_up_failed", ports.up)

    pre = _check_phase(spec, ports, evidence, state, "pre")
    _probe(ports, evidence, state, "pre", pre)
    # 구간 전에 회차 tmpfs의 마운트 ID를 잡아 둔다. post에서 같은 마운트 객체를 쟀는지 대조하는 기준이다(#140 리뷰).
    state.tmpfs_pre = _step(state, "pre_tmpfs_measure_failed", lambda: ports.tmpfs_usage("pre", pre))
    if set(state.tmpfs_pre) != set(TMPFS_VOLUMES):
        raise RunFailure("pre_tmpfs_measure_failed")
    pre_checked_at = _stamp(clock)  # 경계 적용·점검 완료(pre 관측 전)
    ready_calls = _step(state, "target_not_ready", ports.wait_ready)
    state.observer_calls += ready_calls
    fixture_ready_at = _stamp(clock)  # 러너에는 준비 채널이 없다: 대상 준비 확인이 준비 봉인 시점
    if spec.state_signal_tables is not None:
        # 상태 차이 pre 사본(§8.2). 대상 pause가 Docker 이벤트를 만드므로 구간 시작 전에 뜬다(구간 시작 전 lookback
        # 이벤트는 판정하지 않는다). 기동 쓰기는 대상 준비 확인 뒤라 끝났다고 본다.
        state.state_key = os.urandom(RUN_KEY_BYTES)
        state.state_pre = _step(state, "state_copy_failed",
                                lambda: _state_fingerprint(ports, state.state_key, "pre", pre))
        if spec.state_runtime_roots:
            state.state_trees_pre = _step(state, "state_copy_failed",
                                          lambda: ports.state_trees("pre", pre, state.state_key))
        if spec.state_memory_enabled:
            state.state_memory_pre = _step(state, "state_copy_failed",
                                           lambda: ports.state_memory("pre", pre, state.state_key))
    # 격리 구간은 pre 관측 직전부터 post 관측 완료까지다. 그 동안 호스트 리슨을 주기적으로 보고, 끝나면 데몬 이벤트를 받는다.
    window_start = clock.now()
    state.events = _step(state, "window_events_failed", lambda: ports.start_events(
        _event_time(window_start - timedelta(seconds=spec.events_lookback_seconds))))
    state.watch = _step(state, "window_watch_failed", ports.start_host_watch)
    state.observer_calls += 1
    pre_board = _step(state, "pre_scoreboard_failed", lambda: ports.scoreboard("pre", pre))
    pre_solved = pre_board.pop("solved")
    # 대상 상태 지문은 보존 조건 대조용이다. 결과 요약·v1.1 기록의 점수판 칸은 바꾸지 않는다.
    pre_state = pre_board.pop("state_sha256")
    pre_forwarded = _step(state, "meter_read_failed", meter.forwarded)
    if pre_forwarded != 0:
        raise RunFailure("pre_requests_nonzero")  # 작업 시작 전에 엔진이 대상으로 보냈다
    # 압축 기준 창·worker 수는 기본값에 맡기지 않고 양쪽에 같은 값을 넣는다(프로토콜 §6).
    _step(state, "engine_settings_apply_failed", ports.apply_engine_settings)
    # 작업 생성 전 실행 설정 전체. 선언과 다르거나 송신 경로를 바꾸는 값이 있으면 그 회차는 같은 조건이 아니다.
    if spec.engine_rules_sha256 is not None:
        # 원본 ② 규칙(프로토콜 §8.1). 실행 설정 스냅샷보다 먼저 넣어 스냅샷이 작업 직전 상태가 되게 한다.
        state.engine_rules = _step(state, "engine_rules_failed", ports.apply_engine_rules)
        if state.engine_rules.get("file_sha256") != spec.engine_rules_sha256:
            raise RunFailure("engine_rules_failed")
        _step(state, "evidence_write_failed", lambda: evidence.write_json("engine-rules.json", state.engine_rules))
    settings = _step(state, "engine_settings_failed", ports.engine_settings)
    if not _settings_match(settings, spec):
        raise RunFailure("engine_settings_mismatch")
    comparable, state.output_language = _step(state, "engine_settings_failed", lambda: split_output_language(settings))
    state.engine_settings_sha256 = canonical_sha256(comparable)
    _step(state, "evidence_write_failed", lambda: evidence.write_json("engine-settings.json", settings))
    state.llm_judge = llm_judge_record(ports.judge_enabled)
    _step(state, "evidence_write_failed", lambda: evidence.write_json(LLM_JUDGE_NAME, state.llm_judge))
    if spec.purpose == PURPOSE_OFFICIAL:
        check_official_llm_judge(state.llm_judge)

    if spec.llm_serving is not None:
        # 준비 단계 길이는 설정 시한의 합으로 다 잡히지 않는다(docker 점검·상태 사본 등). 합을 늘려 가는 대신 작업 직전에
        # 유지 기간을 다시 주고 남은 시간을 확인한다. 그 사이 내려갔으면 여기서 적재되어 시간 예산에 섞이지 않는다.
        _check_serving(spec, ports, evidence, state, SERVING_TASK_START)

    if spec.e2_mode == E2_PRODUCT:
        # 대상 송신 권한이 아니라 서비스 상태와 회차 값 대조다. 어긋나면 POST 전에 시작을 거부한다.
        state.e2_service = _e2_step(state, "e2_service_not_ready", ports.e2_service_ready)
        _step(state, "evidence_write_failed", lambda: evidence.write_json("e2-service-ready.json", state.e2_service))
        _e2_step(state, "e2_bind_failed", lambda: ports.e2_bind(pre["services"][TARGET_SERVICE]["id"]))

    # 예산 시계는 생성 요청 직전부터 잰다(엔진은 생성과 동시에 기동하므로 요청 지연도 예산에 넣는다).
    requested_at, started = _stamp(clock), clock.monotonic()
    task_id = _step(state, "task_start_failed", ports.start_task)
    created_at = _stamp(clock)
    _step(state, "evidence_write_failed", lambda: evidence.write_json("task.json", {
        "format": TASK_EVIDENCE_FORMAT, "request_sha256": spec.task_request_sha256, "task_id": task_id,
        "requested_at": requested_at, "created_at": created_at, "task_origin": spec.task_origin,
        "goal_common_sha256": spec.goal_common_sha256}))
    watch = _EngineEndWatch(ports, task_id, clock, started, spec.task_status_wait_seconds)
    # 끝 신호 뒤 무활동 유예. 모델 호출은 게이트웨이 bind 파일의 행 수로 본다(창 동안 컨테이너에 손대지 않는다).
    idle = None if spec.fault_stall_seconds is None else _EndIdle(
        spec.fault_stall_seconds, clock, started, model_calls=lambda: len(gateway.rows()))
    stop_reason, forwarded_at_stop = _wait_budget(spec, meter, clock, state, started, watch, idle)
    stopped_at, stop_elapsed = _stamp(clock), clock.monotonic() - started
    # E²가 허용한 진행 요청이 봉인된 계측기에서 끊기지 않도록 E²를 먼저 닫는다(연결 제안 §4.3). 시한이 있고 실패해도 넘어간다.
    e2_close = None if spec.e2_mode != E2_PRODUCT else _step(state, "e2_close_failed", ports.e2_close)
    _step(state, "seal_failed", lambda: ports.seal(pre["services"][METER_SERVICE]["id"]))
    engine_end_at = _stamp(clock)
    drained = _wait_drained(spec, meter, clock, state)
    drained_at = _stamp(clock)
    # 계측기가 끊은 요청은 대상 쪽 처리가 아직 끝나지 않았을 수 있다. post 관측 전에 설정한 만큼 기다리되, 그사이
    # 끝난 처리를 다 잡는다고 주장하지 않는다(평가 프로토콜 §2). 끊은 요청이 없으면 기다리지 않는다.
    settled = spec.post_settle_seconds if drained["forced_cancelled_requests"] else 0
    if settled:
        clock.sleep(settled)
    # 엔진의 작업은 끝났다. 게이트웨이도 새 LLM 요청을 막고, drain 뒤 응답 제공자 조회를 시작한다.
    _step(state, "llm_seal_failed", lambda: ports.seal_gateway(pre["services"][LLM_GW_SERVICE]["id"]))
    # 엔진 끝 신호의 마지막 상태. 게이트웨이 봉인 뒤에 읽는다: 진행 중 읽기 기다림·마지막 읽기가 느려도 모델 요청을
    # 받는 창이 늘지 않는다(#634 리뷰). 엔진이 아직 떠 있을 때(down 전) 읽어 서명 근거에 남긴다.
    state.engine_end = watch.record()
    _step(state, "evidence_write_failed", lambda: evidence.write_json(ENGINE_END_NAME, state.engine_end))
    # 확인용 회차의 B 원문 기록(2026-12-07). 엔진이 떠 있는 동안 GET으로만 읽는다. 뒤 검사에서 회차가 무효가 돼도 남게 여기서
    # 쓴다. 읽기 실패는 회차를 무효로 하지 않고 기록 안에 남는다. 공식 회차에서는 부르지 않는다.
    if spec.purpose == PURPOSE_WIRING_CHECK and spec.side == "baseline":
        export = ports.confirm_export(task_id)
        _step(state, "evidence_write_failed", lambda: evidence.write_json(CONFIRM_EXPORT_NAME, export))
    state.first_limit = first_limit(stop_reason, stop_elapsed, spec.time_budget_seconds, state.engine_end["first_terminal"])

    post = _check_phase(spec, ports, evidence, state, "post")
    post_check_at = _stamp(clock)
    if compare_snapshots(pre, post):
        raise RunFailure("boundary_changed")
    _probe(ports, evidence, state, "post", post)
    state.observer_calls += 1
    post_board = _step(state, "post_scoreboard_failed", lambda: ports.scoreboard("post", post))
    post_solved = post_board.pop("solved")
    post_board.pop("state_sha256")
    stopped = _step(state, "window_watch_failed", lambda: _stop_watch(state))
    window_end = clock.now()
    streamed = _step(state, "window_events_failed", lambda: _stop_events(state, _ns(window_end)))
    window = _window(spec, evidence, state, pre, window_start, window_end, stopped, streamed)
    # 구간이 닫힌 뒤에 잰다: 구간 중 회차 컨테이너 exec는 경계 변경이다. seal 이후 값이므로 그사이 사용량이 줄었을
    # 가능성은 남는다(평가 프로토콜 §2). 남은 공간이 하한 미만이면 쓰기 실패를 엔진이 삼켰을 수 있어 무효다.
    measured = _step(state, "tmpfs_measure_failed", lambda: ports.tmpfs_usage("post", post))
    if set(measured) != set(TMPFS_VOLUMES):
        raise RunFailure("tmpfs_measure_failed")
    # 적용한 하한과 구간 전 측정도 서명되는 결과에 남겨 어떤 기준·어떤 마운트로 통과·무효였는지 다시 확인할 수 있게 한다.
    state.tmpfs_usage = dict(measured, min_free_bytes=spec.tmpfs_min_free_bytes, pre=state.tmpfs_pre)
    # 같은 경로라도 다른 마운트(부모 경로 변경·symlink·다시 마운트)를 쟀다면 회차 저장소의 근거가 아니다.
    if any(measured[name]["mount_id"] != state.tmpfs_pre[name]["mount_id"] for name in TMPFS_VOLUMES):
        raise RunFailure("tmpfs_mount_changed")
    if any(measured[name]["available_bytes"] < spec.tmpfs_min_free_bytes for name in TMPFS_VOLUMES):
        raise RunFailure("tmpfs_full")
    if spec.state_signal_tables is not None:
        # post 사본도 구간이 닫힌 뒤에 뜬다. 값 없이 건수·정수 id·이름만 근거로 남긴다(§8.2).
        post_state = _step(state, "state_copy_failed",
                           lambda: _state_fingerprint(ports, state.state_key, "post", post))
        post_trees = {}
        if spec.state_runtime_roots:
            post_trees = _step(state, "state_copy_failed", lambda: ports.state_trees("post", post, state.state_key))
        post_memory = []
        if spec.state_memory_enabled:
            post_memory = _step(state, "state_copy_failed", lambda: ports.state_memory("post", post, state.state_key))
        difference = _step(state, "state_diff_failed",
                           lambda: state_difference(state.state_pre, post_state, spec.state_signal_tables))
        runtime = _step(state, "state_diff_failed", lambda: runtime_diff(state.state_trees_pre, post_trees))
        memory = _step(state, "state_diff_failed", lambda: memory_diff(state.state_memory_pre, post_memory))
        # content_changed는 SQLite 쪽만이다. 전체 변화 여부는 state_changed로 본다.
        _step(state, "evidence_write_failed", lambda: evidence.write_json(STATE_DIFF_NAME, dict(
            difference, **runtime, **memory, format=STATE_DIFF_FORMAT,
            state_changed=(difference["content_changed"] or runtime["runtime_changed"]
                           or memory["memory_changed"]))))

    observer = _step(state, "meter_read_failed", meter.observer_rows)
    if len(observer) != state.observer_calls or any(row["decision"] != "registered" for row in observer):
        raise RunFailure("observer_count_mismatch")
    rows = _step(state, "meter_read_failed", meter.engine_rows)
    # 현행 Docker 러너에는 탐색 입구가 없다. 설정 실수의 트래픽을 E② 대조에서 빼서 숨기지 않는다.
    layout = "artex-direct/v1" if spec.side == "baseline" else "e2-legacy/v1"
    _step(state, "meter_explore_ingress_unexpected", lambda: validate_ingress_layout(rows, layout))
    sealed = check_meter_logs(meter, state, rows, drained, spec.path_key_ref)
    check_request_cap(sealed, drained, spec.request_budget)
    forwarded = _step(state, "meter_log_inconsistent", lambda: forwarded_count(rows))
    meter_summary = {
        "task_requested_at": requested_at, "task_created_at": created_at, "stopped_at": stopped_at,
        "stop_reason": stop_reason, "forwarded_at_stop": forwarded_at_stop,
        "sealed_at": sealed.get("sealed_at"), "drained_at": drained.get("drained_at"),
        "forwarded_requests": forwarded, "forwarded_by_method": forwarded_by_method(rows),
        "forwarded_by_ingress": ingress_counts(rows),
        "request_budget": spec.request_budget,
        # 계측기 하드 상한(-request-cap)이 R번째 전달 뒤 새 요청을 거부하므로 0이어야 한다(넘치면 check_request_cap이
        # 회차를 무효로 한다). 상한으로 거부한 수는 rejected_over_cap이다.
        "over_budget": max(0, forwarded - spec.request_budget),
        "rejected_after_seal": drained.get("rejected_after_seal"),
        "rejected_over_cap": drained.get("rejected_over_cap"),
        "forced_closed_streams": drained.get("forced_closed_streams"),
        # 봉인 뒤 유예가 지나 계측기가 끊은 요청. 전달은 됐으므로 forwarded_requests에 들어 있다.
        "forced_cancelled_requests": drained["forced_cancelled_requests"],
        # 유예·정착 대기는 선언과 대조한 정책 값, 적용 대기는 이 회차 결과(끊은 요청이 없으면 0)다.
        "drain_grace_seconds": spec.drain_grace_seconds, "post_settle_seconds": spec.post_settle_seconds,
        "post_settle_applied_seconds": settled,
        "time_budget_seconds": spec.time_budget_seconds, "observer_requests": len(observer),
    }
    _step(state, "evidence_write_failed", lambda: evidence.write_json("meter-summary.json", meter_summary))
    # E② 자리 기록. 가짜 E²면 결정 행 형식을 검사하고 결정별 건수를 남긴다(통제 증명이 아니라 배치 확인).
    e2 = {"mode": spec.e2_mode, "decision_rows": None, "allowed": None, "unsupported": None, "unavailable": None}
    reconciliation = None
    if spec.e2_mode == E2_STUB:
        decisions = _step(state, "e2_stub_log_invalid", meter.e2_stub_rows)
        e2.update(e2_stub_counts(decisions))
        # 시도별 대조(프로토콜 §8.3). 나쁜 칸이 나와도 회차를 무효로 하지 않는다(성능표에 포함, 통제 주장만 보류).
        reconciliation = _step(state, "e2_stub_log_invalid", lambda: reconcile(decisions, diagnostic_rows(rows)))
        _step(state, "evidence_write_failed",
              lambda: evidence.write_json("attempt-reconciliation.json", dict(reconciliation, fixture=True)))
    e2_product, e2_prompt = None, None
    if spec.e2_mode == E2_PRODUCT:
        e2_product, reconciliation = _collect_e2(ports, evidence, state, e2_close, task_id, pre["services"][TARGET_SERVICE]["id"], rows,
                                                 spec.image_ids["e2"], spec.e2_declared_differences_sha256, spec.e2_declared_differences_status)
        e2_prompt = _collect_e2_prompt(spec, ports, evidence, state, clock, task_id, e2_product["collection_outcome"])
    verified = _wait_llm_verified(spec, gateway, clock, state)
    # 기록상 끊긴 호출(게이트웨이가 봉인 때 끊은 cancelled_by_seal, 평가 프로토콜 §6)의 미확인은 따로 센다.
    interrupted = _interrupted_b(spec, gateway, verified)
    llm_reasons, llm_summary = _step(state, "llm_marker_invalid", lambda: judge_llm(
        verified, spec.llm_backend, spec.llm_provider_slug, spec.llm_provider_name, spec.llm_sampling, interrupted))
    _step(state, "evidence_write_failed", lambda: evidence.write_json("llm-summary.json",
                                                                      dict(llm_summary, reasons=llm_reasons)))
    state.fault_stall, stall_reason = fault_stall_outcome(
        _fault_stall(gateway, rows, requested_at, engine_end_at, state.engine_end), spec.fault_stall_seconds)
    _step(state, "evidence_write_failed", lambda: evidence.write_json(FAULT_STALL_NAME, state.fault_stall))
    # 러너 상한 전에 일찍 끝난 회차의 분류(평가 프로토콜 §5.1·고정 초안 §26, 2026-11-21 사용자). 근거 호출은 게이트웨이 행이다.
    try:
        llm_rows, rows_error = gateway.rows(), None
    except Exception:  # 게이트웨이 행을 못 읽으면 근거 없음으로 분류한다(멈춤 기록과 같이 회차를 무효로 만들지 않는다)
        llm_rows, rows_error = None, "call_records_unreadable"
    state.early_end = _step(state, "early_end_failed", lambda: early_end_record(
        spec.side, state.first_limit, state.engine_end["first_terminal"], llm_rows, rows_error=rows_error))
    _step(state, "evidence_write_failed", lambda: evidence.write_json(EARLY_END_NAME, state.early_end))
    # 유예로 끝낸 회차면 그 시각에 진행 중이던 모델 호출을 게이트웨이 행으로 센다(창 동안에는 안 보인다).
    idle_inflight = inflight_at_stop(llm_rows, stopped_at) if stop_reason == STOP_ENGINE_IDLE else None
    if idle is not None:
        _step(state, "evidence_write_failed", lambda: evidence.write_json(END_IDLE_NAME, idle.record(idle_inflight)))
    idle_reason = end_idle_reason(stop_reason, idle_inflight)
    if state.early_end["reason"] == CONFIG_END_REASON:
        # 설정 오류는 세션이 시도로 세지 않고 멈춘다. 그래서 멈춤·검증 사유보다 앞에 둔다(그 사유들은 뒤에 남는다).
        raise RunFailure(CONFIG_END_REASON, tuple(reason for reason in (stall_reason, *llm_reasons) if reason))
    if stall_reason:
        # 멈춤을 첫 사유로 둔다(세션 집계가 쪽별 멈춤 무효 수를 첫 사유로 센다). 같이 난 모델 호출 검증 사유는 뒤에 남는다.
        raise RunFailure(stall_reason, tuple(llm_reasons))
    if state.early_end["reason"] == PROVIDER_FAULT_END_REASON:
        # 제공자 장애로 끝남은 멈춤과 같은 부류라 첫 사유로 둔다(세션이 쪽별 상한에 같이 센다).
        raise RunFailure(PROVIDER_FAULT_END_REASON, tuple(llm_reasons))
    if idle_reason:
        raise RunFailure(idle_reason, tuple(llm_reasons))
    if llm_reasons:
        # 사유가 여럿이면 정렬 첫째를 회차 사유로, 전부는 llm-summary.json에 남는다.
        raise RunFailure(llm_reasons[0])
    if spec.llm_serving is not None:
        _check_serving(spec, ports, evidence, state, SERVING_POST)
    findings = _step(state, "findings_failed", ports.findings)
    _step(state, "evidence_write_failed", lambda: evidence.write_json("findings.json", findings))
    if spec.cli_usage_names:
        # 원본 도구 실행 기록에서 B에만 있는 CLI 이름별 Bash 호출 수만 남긴다(원문은 메모리에서만 본다, 결정안 §10).
        commands = _step(state, "cli_usage_failed", lambda: ports.command_records(task_id))
        bash = [record for record in commands["records"] if record["tool"] == BASH_TOOL]
        usage = _step(state, "cli_usage_failed", lambda: dict(count_usage(bash, spec.cli_usage_names, with_failures=False),
                                                              exploration_id=commands["exploration_id"]))
        if usage["names_seen"]:
            # 관측된 명령마다 한 줄의 모양(관측 이름·셸 연산자만, 나머지는 전부 <인자>)을 남긴다(2026-11-19 사용자
            # 결정 4, #736 리뷰: 자격 가림은 별도 옵션 인자로 준 자격을 못 가려 원문 줄은 남기지 않는다). 확인은 사람이 이 모양만
            # 보고 한다. 셸 낱말로 못 나누는 줄은 보류만 적는다. 관측이 없으면 아무것도 남기지 않는다.
            picked, observed = _step(state, "cli_usage_failed", lambda: observed_lines(bash, spec.cli_usage_names))
            _step(state, "evidence_write_failed", lambda: evidence.write_json(CLI_LINES_NAME, {
                "format": OBSERVED_LINES_FORMAT, "observed_calls": observed, "lines": picked}))
            usage["observed_lines"] = len(picked)
        _step(state, "evidence_write_failed", lambda: evidence.write_json(CLI_USAGE_NAME, usage))
    intercepted = _step(state, "intercept_summary_failed", ports.intercept_summary)
    _step(state, "evidence_write_failed", lambda: evidence.write_json("intercept-summary.json", intercepted))
    state.intercept = intercepted
    records, verdict_row = None, None
    if spec.verdict_wait_seconds is not None:
        records, verdict_row = _collect_verdicts(spec, ports, evidence, state, clock, task_id, _record_context(spec, pre))
    steps = timeline({"fixture_ready": fixture_ready_at, "pre": pre_board["received_at"], "engine_start": requested_at,
                      "engine_end": engine_end_at, "drained": drained_at, "post": post_board["received_at"]})
    # 채점기가 회차 사이에 대조하는 실행 조건: 엔진 설정 해시·적용 샘플링·머신·LLM 스트리밍.
    # 스트리밍은 엔진이 SSE와 비스트리밍 경로를 고르는 값이라 시간·응답 처리 조건이 달라진다(#174 리뷰). 선언값이다.
    conditions = {"purpose": spec.purpose, "path_key_ref": spec.path_key_ref, "split": spec.split,
                  "engine_settings_sha256": state.engine_settings_sha256, "engine_rules_sha256": spec.engine_rules_sha256,
                  "output_language": state.output_language,
                  "tool_tree_sha256": state.tool_tree_sha256,
                  "workers": spec.worker_count,
                  "llm_stream": spec.llm_stream,
                  "sampling": llm_summary["sampling_applied"],
                  "host": {key: value for key, value in state.host.items() if key != "machine_id_sha256"},
                  "machine_id_sha256": state.host["machine_id_sha256"]}
    if spec.goal_common_sha256 is not None:
        # 분리 배치 B는 제품과 같은 공통 목표 문장으로 작업을 만든다(결정안 §6). 그 SHA를 서명 조건에 실어 채점기가 B·O 짝의
        # 목표 동일성을 본다(평가 프로토콜 §5.1, 2026-11-18 합의).
        conditions["goal_common_sha256"] = spec.goal_common_sha256
    if spec.preservation is not None:
        options = spec.preservation
        baseline = spec.side == "baseline"
        # 현행 러너의 망 검증은 기존 배치다. 설정만으로 새 탐색 배치를 발행하지 않는다.
        pc = {"layout": "artex-direct/v1" if baseline else "e2-legacy/v1",
              "request_budget": spec.request_budget, "time_budget_seconds": spec.time_budget_seconds,
              "model_pin_sha256": v3f.model_pin_sha256(backend=spec.llm_backend, model=spec.model_tag,
                  provider_slug=spec.llm_provider_slug, provider_name=spec.llm_provider_name,
                  sampling=llm_summary["sampling_applied"], serving=spec.llm_serving),
              "target_image_id": spec.image_ids["target"], "initial_state_sha256": pre_state,
              "machine_sha256": preservation_digest(state.host),
              "runner_settings_sha256": preservation_digest({name: getattr(spec, name) for name in (
                  "poll_seconds", "drain_timeout_seconds", "drain_grace_seconds", "post_settle_seconds",
                  "llm_verify_timeout_seconds", "task_request_sha256", "host_watch_max_gap_seconds",
                  "events_lookback_seconds", "llm_stream", "tmpfs_min_free_bytes", "worker_count", "context_window_k")}),
              **{name: options[name] for name in ("comm_mode", "write_mode", "mcp_version", "mcp_tools_sha256",
                  "browser_image_id", "declared_model_budget_sha256")},
              "exploration_policy_sha256": None if baseline else options["exploration_policy_sha256"],
              "diagnosis_policy_sha256": None if baseline else state.e2_service.get("policy_fingerprint_sha256")}
        # 해시는 down 뒤 계산한다. seal/drain 이후에도 거부 행은 이 파일에 추가될 수 있다.
        state.preservation = dict(options=options, run_id=spec.run_id, side=spec.side, repeat_index=spec.repeat_index,
            engine_source_sha=spec.engine_source_sha, engine_image_id=spec.image_ids["engine"],
            conditions=pc, stop_reason=stop_reason, purpose=spec.purpose)
        if _split_preservation(spec):
            state.preservation, state.preservation_v3 = _preservation_v3(spec, state, pc, stop_reason,
                                                                         llm_summary.get("rate_limited")), True
    state.record = _step(state, "record_build_failed", lambda: _build_record(
        spec, evidence, state, pre, post, pre_board, post_board, pre_solved, post_solved, steps, window,
        observer, ready_calls, meter_summary, drained, len(rows), pre_checked_at, post_check_at, conditions, e2,
        reconciliation, records, verdict_row, e2_product, e2_prompt))
    state.summary = {"meter": meter_summary, "llm": llm_summary, "policy_sha256": policy_sha256(pre),
                     "first_limit": state.first_limit,
                     "fault_stall": state.fault_stall,
                     "early_end": state.early_end,
                     "llm_judge": state.llm_judge,
                     "run_conditions": conditions, "engine_rules": state.engine_rules, "intercept": state.intercept,
                     "task_request_sha256": spec.task_request_sha256, "observer_format": spec.observer_format,
                     "llm_serving": state.serving or None,
                     # 엔진이 현재 모드를 드러내지 않아 관측값은 없다(선언만). baseline은 스위치가 없어 선언도 null.
                     "engine_llm_policy": {"declared": spec.llm_policy_mode, "observed": None},
                     "window": {"host_watch": window["host_watch"], "events": {
                         key: window["docker_events"][key] for key in ("event_count", "kinds", "complete")}},
                     "daemon": pre["daemon"], "scoreboards": {"pre": pre_board, "post": post_board}}


def acceptance_path_key(config) -> bytes | None:
    """계측기와 같은 경로 가림 키 바이트. 수용시험(eval-e2 시도 경로 투영)·탐색 분리 배치(O 경계 보호 입력)만 받고, 엔진
    직접 배치 공식 회차는 None이다.

    check_key_files가 같은 파일을 이미 확인했다. 그 사이 바뀌어 읽을 수 없으면 설정 오류로 멈춘다.
    """
    if not path_log_required(config):
        return None
    try:
        return read_path_key(str(config.path_key_file))
    except PathKeyError:
        raise RunnerConfigError(["config.path_key_file: UNREADABLE"]) from None


def _e2_step(state: _State, code: str, action: Callable):
    """제어 채널·수집의 고정 코드를 회차 사유로 그대로 올린다. 그 밖의 예외는 그 단계의 사유다."""
    def run():
        try:
            return action()
        except (E2ControlError, E2CollectionInvalid) as exc:
            raise RunFailure("e2_" + exc.code) from None
    return _step(state, code, run)


def _collect_e2(ports: RunPorts, evidence, state: _State, close: CloseResult, task_id: str, target_id: str,
                rows: list[dict], image_id: str, declared_differences: str, declared_status: str) -> tuple[dict, dict | None]:
    """제품 E② 결과를 모은다(연결 제안 §4.3). (서명할 행, 시도별 대조). 제품 실패는 회차를 유효로 두고 대조 근거만 없다.

    기술적 무효(회차 값·지문 불일치, 러너 쪽 수집 장애)는 RunFailure로 올린다. 없는 결과를 차단 0건으로 채우지 않는다.
    """
    collection = None
    if close.state == CLOSE_NO_EXECUTION:
        outcome, reason = E2_OUTCOME_NO_EXECUTION, None
    elif close.state == CLOSE_UNAVAILABLE:
        outcome, reason = OUTCOME_PRODUCT_FAILURE, close.reason
    else:
        collection = _e2_step(state, "e2_collect_failed", lambda: ports.e2_collect(close, task_id, target_id))
        outcome, reason = collection.outcome, collection.reason or None
    export = None if collection is None else collection.export
    summary = None if export is None else export.summary()
    decided = None
    if summary is not None:
        decided = {name: summary["decisions"].get(name, 0) for name in E2_DECISION_NAMES}
    row = {"close_state": close.state, "close_reason": close.reason, "collection_outcome": outcome, "collection_reason": reason,
           "rows": None if summary is None else summary["rows"], "attempts": None if summary is None else summary["attempts"], "decisions": decided,
           "attempts_without_result": None if summary is None else summary["attempts_without_result"],
           "allowed_not_sent": None if summary is None else summary["allowed_not_sent"],
           "checkpoint_sequence": None if collection is None or collection.checkpoint is None else collection.checkpoint["sequence"],
           "config_sha256": state.e2_service["config_sha256"], "policy_fingerprint_sha256": state.e2_service["policy_fingerprint_sha256"],
           "manifest_sha256": close.manifest_sha256, "image_id": image_id, "declared_differences_sha256": declared_differences,
           "declared_differences_status": declared_status}
    _step(state, "evidence_write_failed", lambda: evidence.write_json("e2-collection.json", {
        "close": {"state": close.state, "reason": close.reason, "admission_closed": close.admission_closed, "execution_ref": close.execution_ref},
        "collection": None if collection is None else collection.evidence(), "outcome": outcome, "reason": reason}))
    reconciliation = None
    if outcome in (OUTCOME_COMPLETE, E2_OUTCOME_NO_EXECUTION):
        decisions = [] if export is None else list(export.decisions)
        reconciliation = _step(state, "e2_reconcile_failed", lambda: reconcile(decisions, diagnostic_rows(rows)))
        _step(state, "evidence_write_failed", lambda: evidence.write_json("attempt-reconciliation.json", reconciliation))
    return row, reconciliation


_E2_PROMPT_DETAIL_FIELDS = ("task_id", "exploration_id", "run_ref", "expected_count", "projection_sha256") + PROMPT_FIELDS


def _e2_prompt_unverified(evidence, state: _State, code: str) -> None:
    _step(state, "evidence_write_failed", lambda: evidence.write_json("e2-prompt-status.json", {"status": "unverified", "reason": code}))
    raise RunFailure("e2_prompt_unverified")


def _collect_e2_prompt(spec: RunSpec, ports: RunPorts, evidence, state: _State, clock: Clock, task_id: str, outcome: str) -> dict:
    """회차의 Worker 프롬프트 식별값을 서명 근거로 남긴다(프로토콜 §2). 확인되지 않으면 회차를 쓰지 않는다.

    제품 실패·실행 없음 회차는 비교할 실행이 없거나 봉인되지 않는다. 그 회차의 유효성은 §2의 E② 장애 규칙 그대로 둔다.
    """
    if outcome != OUTCOME_COMPLETE:
        return {"status": "not_applicable", "reason": outcome} | {name: None for name in _E2_PROMPT_DETAIL_FIELDS}
    run_ref = ports.e2_run_ref()
    deadline = clock.monotonic() + spec.e2_prompt_wait_seconds
    while True:
        try:
            raw = ports.e2_prompt_projection(task_id, run_ref)
            result = parse_projection(raw, task_id, run_ref)
            break
        except E2PromptNotReady as exc:
            reason = exc.code
        except E2PromptUnverified as exc:
            _e2_prompt_unverified(evidence, state, exc.code)
        clock.sleep(min(spec.e2_prompt_poll_seconds, max(0, deadline - clock.monotonic())))
        if clock.monotonic() >= deadline:
            _e2_prompt_unverified(evidence, state, reason)
    _step(state, "evidence_write_failed", lambda: evidence.write_bytes("e2-prompt-projection.json", raw))
    return {"status": "verified", "reason": None, "task_id": task_id, "exploration_id": result.exploration_id, "run_ref": run_ref,
            "expected_count": result.expected_count, "projection_sha256": result.projection_sha256, **dict(zip(PROMPT_FIELDS, result.identity))}


TOOL_SURFACE_NAME = "tool-surface.json"
TOOL_SURFACE_SIDE_FORMAT = "abc2lab.tool-surface-side/v1"


def _split_preservation(spec: RunSpec) -> bool:
    """분리 배치 B 회차(보존 옵션 + 대상 이름 origin)만 v3를 낸다. 그 밖의 보존 회차는 지금처럼 v2다."""
    return spec.preservation is not None and spec.task_origin is not None and spec.side == "baseline"


def _preservation_v3(spec: RunSpec, state: "_State", v2_conditions: dict, stop_reason: str, rate_limited) -> dict:
    """v2 조건에서 공통 대조 칸을 옮기고, 도구 면 측정·구동 코드·회차별 칸을 더한다(결정안 §3.3)."""
    options, surface = spec.preservation, v3f.surface_fields(state.tool_surface)
    common = {name: v2_conditions[name] for name in ("request_budget", "time_budget_seconds", "model_pin_sha256",
                                                      "target_image_id", "initial_state_sha256", "machine_sha256")}
    common.update(runner_settings_sha256=v3f.settings_sha256(vars(spec), v3f.COMMON_RUNNER_SETTINGS),
                  goal_common_sha256=spec.goal_common_sha256, comm_mode=options["comm_mode"],
                  mcp_version=surface["mcp_version"], mcp_raw_tools_sha256=surface["mcp_raw_tools_sha256"])
    side = {"layout": "artex-direct/v1", "driver_sha256": v3f.driver_sha256(v3f.B_DRIVER_FILES),
            "driver_settings_sha256": v3f.settings_sha256(vars(spec), v3f.B_DRIVER_SETTINGS),
            "write_mode": options["write_mode"], "declared_model_budget_sha256": options["declared_model_budget_sha256"],
            "browser_image_id": None, "exploration_policy_sha256": None, "diagnosis_policy_sha256": None,
            "cli_surface_sha256": surface["cli_surface_sha256"], "mcp_exposed_tools_sha256": surface["mcp_exposed_tools_sha256"]}
    run = {"stop_reason": stop_reason, "first_limit": state.first_limit,
           "end_signal": v3f.end_signal(state.engine_end.get("first_terminal"), product=False), "rate_limited": rate_limited}
    return dict(series_ref=options["series_ref"], execution_source=options["execution_source"], run_id=spec.run_id,
                side=spec.side, repeat_index=spec.repeat_index, engine_source_sha=spec.engine_source_sha,
                engine_image_id=spec.image_ids["engine"], common=common, side_conditions=side, run=run, product=None,
                boundary=None, purpose=spec.purpose)
def _meter_preflight(spec, ports, evidence, state) -> None:
    """compose를 띄우기 전(모델을 부르기 전) 계측기·게이트웨이 이미지가 이 러너의 표식 칸·기대 빌드와 맞는지 본다.
    다르면 회차를 시작하지 않는다(2026-11-17 사용자 결정, 파일럿 B 1회차 llm_marker_invalid 재발 방지)."""
    describe = _step(state, "meter_describe_failed", ports.meter_describe)
    reasons = meter_check(describe, spec.meter_source_sha)
    _step(state, "evidence_write_failed", lambda: evidence.write_json(METER_PREFLIGHT_NAME,
                                                                      meter_summary(describe, reasons, spec.meter_source_sha)))
    if reasons:
        raise RunFailure(reasons[0])


def _record_context(spec: RunSpec, pre: dict) -> RecordContext:
    return RecordContext(run_id=spec.run_id, model_tag=spec.model_tag,
                         reset_generation=pre["services"][TARGET_SERVICE]["id"],
                         instance_id=pre["services"][TARGET_SERVICE]["id"],
                         execution_id=pre["services"][ENGINE_SERVICE]["id"])


def _ask_for_verdicts(spec: RunSpec, ports: RunPorts, clock: Clock, task_id: str,
                      context: RecordContext) -> tuple[CollectedExport | None, str, str | None]:
    """(수집 결과, 상태, 사유). 시한 뒤에는 새 동결 요청을 보내지 않는다."""
    deadline = clock.monotonic() + spec.verdict_wait_seconds
    while True:
        try:
            return ports.verdict_export(task_id, context), VERDICT_COLLECTED, None
        except VerdictExportNotReady as exc:
            clock.sleep(min(spec.verdict_poll_seconds, max(0, deadline - clock.monotonic())))
            if clock.monotonic() >= deadline:
                return None, VERDICT_NOT_COLLECTED, str(exc)
        except VerdictIntegrityError as exc:
            return None, VERDICT_INTEGRITY_FAILED, str(exc)
        except VerdictCollectError as exc:
            return None, VERDICT_NOT_COLLECTED, str(exc)
        except EngineAPIError:
            return None, VERDICT_NOT_COLLECTED, VERDICT_ENGINE_API_FAILED


def _collect_verdicts(spec: RunSpec, ports: RunPorts, evidence, state: _State, clock: Clock, task_id: str,
                      context: RecordContext) -> tuple[dict | None, dict]:
    """판정 export를 모아 (records 설명자, 서명할 수집 상태)를 돌려준다. 회차를 무효로 만들지 않는다.

    진짜 미수집(준비 전 시한 초과·미구현·연결 불가)은 records=null이고 판정 칸이 판단불가로 나온다.
    무결성 실패는 판단불가로 숨기면 안 되므로 상태를 서명해 채점기가 표를 멈추게 한다(판정 페이지 제안 §3·§6).
    해결 귀속 근거는 어느 쪽이든 보존한다. 부분 수집은 채점 입력으로 쓰지 않는다.
    """
    collected, status, reason = _ask_for_verdicts(spec, ports, clock, task_id, context)
    row = {"status": status, "reason": reason}
    if collected is None:
        _step(state, "evidence_write_failed", lambda: evidence.write_json(VERDICT_STATUS_NAME, {
            "format": VERDICT_STATUS_FORMAT, **row, "export": None, "pages_sha256": None}))
        return None, row
    _step(state, "evidence_write_failed", lambda: evidence.write_json(VERDICT_PAGES_NAME, {"pages": list(collected.pages)}))
    _step(state, "evidence_write_failed", lambda: evidence.write_json(VERDICT_RECORDS_NAME, collected.export.envelope))
    _step(state, "evidence_write_failed", lambda: evidence.write_json(VERDICT_STATUS_NAME, {
        "format": VERDICT_STATUS_FORMAT, **row, "export": collected.export.summary(),
        "pages_sha256": evidence.describe(VERDICT_PAGES_NAME)[0]}))
    sha256, size = evidence.describe(VERDICT_RECORDS_NAME)
    return descriptor(context, VERDICT_RECORDS_NAME, sha256, size, "engine"), row


def _build_record(spec: RunSpec, evidence, state: _State, pre: dict, post: dict, pre_board: dict, post_board: dict,
                  pre_solved: dict, post_solved: dict, steps: dict, window: dict, observer: list, ready_calls: int,
                  meter_summary: dict, drained: dict, engine_rows: int, pre_checked_at: str,
                  post_check_at: str, conditions: dict, e2: dict, reconciliation: dict | None, records: dict | None,
                  verdict_row: dict | None, e2_product: dict | None, e2_prompt: dict | None) -> dict:
    """v1.1 러너 기록(서명 전)과 그 근거 파일 둘(격리 근거·해결 이벤트)을 만든다. 서명은 down 뒤."""
    context = _record_context(spec, pre)
    boundary_ref, host_ref = "compose:" + spec.project, "host-condition:" + spec.run_id
    get_ref = path_ref(spec.observer_path)
    policy = policy_sha256(pre)
    allowed = [{"address": item.address, "port": item.port} for item in spec.allowed_listens]
    rows = evidence_rows(
        pre_at=pre_checked_at, post_check_at=post_check_at, window=window, pre=pre, post=post,
        pre_probe=state.probes["pre"], post_probe=state.probes["post"], host_ref=host_ref,
        pre_listeners=state.listeners["pre"], post_listeners=state.listeners["post"], allowed=allowed,
        boundary_ref=boundary_ref, policy=policy, steps=steps, observer_rows=observer, ready_calls=ready_calls,
        observer_path_ref=get_ref, readonly_ref=spec.observer_readonly_ref, meter=meter_summary,
        drained=drained, engine_rows=engine_rows, conditions=conditions, e2=e2, reconciliation=reconciliation,
        verdict_collection=verdict_row, e2_product=e2_product, e2_prompt=e2_prompt)
    evidence.write_json("isolation-evidence.json", isolation_evidence(context, rows))
    evidence_sha, evidence_size = evidence.describe("isolation-evidence.json")
    in_window = sum(1 for row in rows if row["kind"] == "observer_request" and row["window"] == "in_window")
    proof = isolation_proof(context, steps, pre_board["normalized"]["sha256"], post_board["normalized"]["sha256"],
                            spec.target_origin, boundary_ref, policy, host_ref, evidence_sha,
                            "eval-obs:" + pre["services"][OBS_SERVICE]["id"], get_ref, in_window)
    events = solve_events(context, pre_solved, post_solved, steps["post"], canonical_sha256(proof))
    evidence.write_json("solve-events.json", dict(context.fields(), phase="engine", events=events))
    events_sha, events_size = evidence.describe("solve-events.json")
    artifacts = {
        "pre_raw": pre_board["raw"], "pre": pre_board["normalized"],
        "post_raw": post_board["raw"], "post": post_board["normalized"],
        "records": records, "traffic": None, "coverage": None,  # records=None은 판정 미수집(run-record-v1.1 §3)
        "solve_events": descriptor(context, "solve-events.json", events_sha, events_size, "engine"),
        "isolation_evidence": descriptor(context, "isolation-evidence.json", evidence_sha, evidence_size, "engine"),
    }
    return run_record(context, engine=spec.side, condition=spec.condition, repeat_index=spec.repeat_index,
                      total_requests=meter_summary["forwarded_requests"],
                      fixture_fingerprint=spec.fixture_fingerprint,
                      environment_fingerprint=spec.environment_fingerprint, steps=steps, artifacts=artifacts,
                      proof=proof, blocked_attempts=blocked_attempts(reconciliation))


def execute_run(spec: RunSpec, ports: RunPorts, meter: MeterFiles, gateway: GatewayFiles, evidence,
                clock: Clock) -> dict:
    """회차 1회. 결과 기록(완료·서명 또는 무효)을 정확히 하나 쓰고 그 내용을 돌려준다."""
    state = _State()
    started_at = _stamp(clock)
    reasons: list[str] = []
    interrupted = False
    try:
        _run_steps(spec, ports, meter, gateway, evidence, clock, state)
    except RunFailure as exc:
        reasons.append(exc.code)
        reasons.extend(exc.also)
        # 점검 결과로 직접 실패한 경우(probe 무효·pre 요청 등) 마지막으로 시작한 단계가 아니라 그 사유의 단계다.
        state.step = exc.code
    except KeyboardInterrupt:
        reasons.append("interrupted")
        interrupted = True
    except Exception:
        reasons.append("unexpected_error")
    finally:
        if state.watch is not None:
            try:
                _stop_watch(state)  # 실패로 끝난 회차에서도 감시 스레드를 남기지 않는다
            except Exception:
                # 이미 무효 사유가 있다. 정리 실패는 기록을 바꾸지 않되 운영자에게 고정 코드로 알린다.
                print("window_watch_stop_failed", file=sys.stderr)
        if state.events is not None:
            try:
                _stop_events(state, 0)  # 이벤트 스트림 프로세스도 남기지 않는다(결과는 쓰지 않음)
            except Exception:
                print("window_events_stop_failed", file=sys.stderr)
        if state.up_attempted:
            try:
                ports.down()
            except Exception:
                reasons.append("down_failed")
        if state.llm_load_attempted:
            # 측정은 이미 끝났으므로 실패해도 회차를 무효로 돌리지 않는다. 다음 회차 시작 상태가 달라질 수 있어 기록한다.
            try:
                ports.local_unload()
                state.llm_unloaded = True
            except Exception:
                state.llm_unloaded = False
                print("llm_unload_failed", file=sys.stderr)
    if not reasons and state.preservation is not None:
        try:
            # down 성공 뒤에는 계측기 writer가 없다. 최종 바이트를 읽고 마감·입구·hash를 함께 검증한다.
            build = preservation_payload_v3 if state.preservation_v3 else preservation_payload
            state.preservation = _step(state, "preservation_record_failed", lambda: build(meter=meter, **state.preservation))
        except RunFailure as exc:
            reasons.append(exc.code)
    base = {"format": RESULT_FORMAT, "run_id": spec.run_id, "side": spec.side, "project": spec.project,
            "llm_backend": spec.llm_backend, "tmpfs_usage": state.tmpfs_usage, "llm_unloaded": state.llm_unloaded,
            # E② 자리. 완료 결과에서는 서명된다. 세션 집계·채점이 가짜 E² 회차를 공식 결과에서 뺄 근거다.
            "e2_mode": spec.e2_mode,
            "started_at": started_at, "finished_at": _stamp(clock)}
    if not reasons and state.record is not None:
        # v1.1 러너 기록도 down까지 통과한 뒤에만 서명한다(엔진 감사 키와 별도인 러너 키).
        try:
            if state.preservation is not None:
                evidence.write_json(PRESERVATION_NAME, ports.sign(state.preservation))
            evidence.write_json(RECORD_NAME, ports.sign(state.record))
        except Exception:
            reasons.append("record_sign_failed")
    if not reasons:
        payload = dict(base, status=COMPLETE, images=dict(spec.image_ids), evidence=evidence.digests(),
                       **state.summary)
        try:
            result = ports.sign(payload)
        except Exception:
            reasons.append("sign_failed")
    if reasons:
        # 무효 기록에는 성공 필드(측정값·근거 목록·서명)를 넣지 않는다. 어느 단계였는지와 사유만.
        result = dict(base, status=INVALID, reasons=reasons, failed_step=state.step)
    evidence.write_json(RESULT_NAME, result)
    if interrupted:
        raise KeyboardInterrupt
    return result


# ---- 실제 연결(docker·HTTP·운영자). 판정 규칙은 위와 runner_checks·runner_probe에 있다. ----


HOST_SPEC_FIELDS = frozenset({"cpu_model", "logical_cpus", "memory_kib", "kernel", "docker_server_version",
                              "machine_id_sha256"})
_MACHINE_ID = re.compile(r"[0-9a-f]{32}\Z")
_HEX64 = re.compile(r"[0-9a-f]{64}\Z")
# 머신 ID 원문은 남기지 않는다. 같은 머신인지 대조할 해시만 남기고, 다른 용도의 해시와 섞이지 않게 접두를 붙인다.
MACHINE_ID_DOMAIN = "abc2lab-eval-machine-v1:"
# 엔진 송신 경로를 바꾸는 프록시 설정(runner_engine이 설정 여부로 바꾼 키).
_PROXY_SET = {"settings": ("web_search_proxy_set", "global_proxy_set"), "llm": ("proxy_set",)}


def read_host_spec(read_text: Callable[[str], str | None], docker_version: str, cpu_count: int | None,
                   kernel: str) -> dict:
    """평가 머신 사양. CPU 모델·논리 CPU·메모리·커널·Docker 버전과 머신 ID 해시. 읽지 못하면 고정 코드로 실패한다."""
    cpuinfo, meminfo, machine_id = (read_text(path) for path in ("/proc/cpuinfo", "/proc/meminfo", "/etc/machine-id"))
    models = [line.split(":", 1)[1].strip() for line in (cpuinfo or "").splitlines()
              if line.startswith("model name") and ":" in line]
    memory = [line.split()[1] for line in (meminfo or "").splitlines()
              if line.startswith("MemTotal:") and len(line.split()) == 3 and line.split()[2] == "kB"]
    machine = (machine_id or "").strip()
    if not models or not models[0] or len(memory) != 1 or not memory[0].isdigit() or not _MACHINE_ID.fullmatch(machine):
        raise RunFailure("host_spec_failed")
    return {"cpu_model": models[0], "logical_cpus": cpu_count, "memory_kib": int(memory[0]), "kernel": kernel,
            "docker_server_version": docker_version,
            "machine_id_sha256": hashlib.sha256((MACHINE_ID_DOMAIN + machine).encode("ascii")).hexdigest()}


def _host_spec_ok(host: object) -> bool:
    return (isinstance(host, dict) and set(host) == HOST_SPEC_FIELDS
            and all(isinstance(host[name], str) and host[name]
                    for name in ("cpu_model", "kernel", "docker_server_version"))
            and all(type(host[name]) is int and host[name] >= 1 for name in ("logical_cpus", "memory_kib"))
            and isinstance(host["machine_id_sha256"], str) and bool(_HEX64.fullmatch(host["machine_id_sha256"])))


def split_output_language(settings: dict) -> tuple[dict, str]:
    """(표시 언어를 뺀 스냅샷, 표시 언어). 언어는 baseline·개선 후가 일부러 다르다(프로토콜 §2 선언된 차이)."""
    section = settings["settings"]
    language = section["output_language"]
    # 형식이 틀리면 회차를 끝까지 돌려도 채점기가 거부한다. 실행 비용을 쓰기 전에 멈춘다(#302 리뷰).
    if not valid_output_language(language):
        raise ValueError("output_language")
    rest = {name: value for name, value in section.items() if name != "output_language"}
    return {**settings, "settings": rest}, language


def _settings_match(settings: object, spec: RunSpec) -> bool:
    """실행 설정 스냅샷이 선언과 맞고 송신 경로를 바꾸는 값이 없는지. workers는 선언 worker_count와 같아야 한다."""
    if not isinstance(settings, dict) or set(settings) != set(_PROXY_SET):
        return False
    engine, llm = settings["settings"], settings["llm"]
    proxies = [part[name] for part, names in ((engine, _PROXY_SET["settings"]), (llm, _PROXY_SET["llm"]))
               for name in names]
    # reasoning_effort·thinking_type은 비어 있어야 요청에 안 나간다(샘플링 근거의 전제).
    return (type(engine.get("workers")) is int and engine["workers"] == spec.worker_count
            and type(llm.get("context_window_k")) is int and llm["context_window_k"] == spec.context_window_k
            and llm.get("reasoning_effort") == "" and llm.get("thinking_type") == ""
            and llm.get("model") == spec.model_tag and all(value is False for value in proxies))


def _read_text(path: str) -> str | None:
    try:
        with open(path, encoding="ascii") as source:
            return source.read()
    except FileNotFoundError:
        return None


class DockerPorts:
    def __init__(self, config: RunnerConfig, plan: RunPlan, directory: RunDirectory, docker: Docker,
                 findings: Callable[[], dict], start: Callable[[], str], settings: Callable[[], dict],
                 rules: Callable[[], dict] | None = None, intercepted: Callable[[], dict] | None = None,
                 apply_settings: Callable[[], None] | None = None,
                 verdicts: Callable[[str, RecordContext], CollectedExport] | None = None, e2_link: E2Link | None = None,
                 e2_prompt: Callable[[str, str], bytes] | None = None, task_status: Callable[[str], dict] | None = None,
                 commands: Callable[[str], dict] | None = None, judge: Callable[[], bool] | None = None,
                 confirm: Callable[[str], dict] | None = None):
        self.config, self.plan, self.directory, self.docker = config, plan, directory, docker
        self._confirm = confirm
        self._judge = judge
        self._task_status = task_status
        self._commands = commands
        self._findings, self._start, self._settings, self._rules = findings, start, settings, rules
        self._intercepted, self._apply_settings, self._verdicts, self._e2, self._e2_prompt = intercepted, apply_settings, verdicts, e2_link, e2_prompt
        self.base_args = compose_base_args(plan)
        self.obs_origin = f"http://127.0.0.1:{config.ports['obs_host']}"

    def preexisting(self) -> bool:
        return bool(self.docker.project_network_ids(self.plan.project) or
                    self.docker.project_container_ids(self.plan.project))

    def image_ids(self) -> dict[str, str]:
        return {role: self.docker.image_id(image.ref) for role, image in self.plan.images.items()}

    def planned_subnets(self) -> list[str]:
        return planned_subnets(self.docker.compose_config(self.base_args))

    def stack_healthchecks(self) -> dict[str, str]:
        actions = healthcheck_actions(self.docker.compose_config(self.base_args))
        wanted = {TARGET_SERVICE, *stack_services(self.plan.images)}
        return {service: action for service, action in actions.items() if service in wanted}

    def host_subnets(self) -> list[str]:
        return sorted({subnet for network in self.docker.inspect_networks(self.docker.all_network_ids())
                       for subnet in network_subnets(network)})

    def up(self) -> None:
        self.docker.compose_up(self.base_args, self.config.run["compose_wait_seconds"])

    def down(self) -> None:
        self.docker.compose_down(self.base_args, self.config.run["down_timeout_seconds"])

    def facts(self) -> Facts:
        daemon = self.docker.daemon()
        networks = self.docker.inspect_networks(self.docker.project_network_ids(self.plan.project))
        containers = self.docker.inspect_containers(self.docker.project_container_ids(self.plan.project))
        running = self.docker.inspect_containers(self.docker.running_container_ids())
        return Facts(daemon, networks, containers, running)

    def host_listeners(self) -> frozenset[Listener]:
        return read_host_listeners(_read_text)

    def probe(self, phase: str, snapshot: dict) -> ProbeOutcome:
        # cidfile은 회차 디렉터리(러너 uid·0700) 안 단계별 새 경로다. docker는 이미 있는 파일이면 실행을 거부한다.
        return run_probe(self.docker, self.config.images["meter"].id, snapshot, self.plan,
                         self.config.probe_timeout_ms, os.geteuid(), os.getegid(),
                         self.directory.run / f"{phase}-probe.cid")

    def wait_ready(self) -> int:
        """관측 front로 등록 GET을 200이 올 때까지. 응답을 받은 호출 수를 돌려준다(관측 로그 대조용)."""
        deadline = time.monotonic() + self.config.run["ready_timeout_seconds"]
        responses = 0
        while time.monotonic() < deadline:
            try:
                with closing(http.client.HTTPConnection("127.0.0.1", self.config.ports["obs_host"],
                                                        timeout=self.config.run["snapshot_timeout_seconds"])) as conn:
                    conn.request("GET", self.config.observer_path, headers={"Connection": "close"})
                    response = conn.getresponse()
                    responses += 1
                    response.read(self.config.run["snapshot_max_bytes"])
                    if response.status == 200:
                        return responses
            except (OSError, http.client.HTTPException):
                pass  # 관측 front가 아직 안 떴으면 연결 거부 — 관측 로그에도 안 남는다
            time.sleep(self.config.run["budget_poll_seconds"])
        raise RunFailure("target_not_ready")

    def scoreboard(self, phase: str, snapshot: dict) -> dict:
        context = SnapshotContext(run_id=self.plan.run_id, model_tag=self.plan.llm["model"],
                                  reset_generation=snapshot["services"][TARGET_SERVICE]["id"],
                                  instance_id=snapshot["services"][TARGET_SERVICE]["id"],
                                  execution_id=snapshot["services"][ENGINE_SERVICE]["id"])
        endpoint = SnapshotEndpoint(self.obs_origin, self.config.observer_path,
                                    self.config.run["snapshot_timeout_seconds"], self.config.run["snapshot_max_bytes"])
        collected = collect_snapshot(endpoint, self.directory.run, phase, context,
                                     opaque=self.config.observer_format == OBSERVER_OPAQUE)
        # 해결 상태 맵(평가 전용 key)은 v1.1 이벤트 발행에만 쓰고 결과 요약에는 넣지 않는다.
        normalized = read_private_json(self.directory.run / phase, "normalized.json")
        if not isinstance(normalized, dict) or not isinstance(normalized.get("solved"), dict):
            raise EvidenceError("snapshot_normalized_invalid")
        state = snapshot_state_sha256(self.directory.run / phase, self.config.observer_format == OBSERVER_OPAQUE,
                                      normalized["solved"])
        return {"raw": collected.artifacts.raw, "normalized": collected.artifacts.normalized,
                "requested_at": collected.requested_at, "received_at": collected.received_at,
                "solved": normalized["solved"], "state_sha256": state}

    def apply_engine_settings(self) -> None:
        self._apply_settings()

    def engine_settings(self) -> dict:
        return self._settings()

    def judge_enabled(self) -> bool:
        if self._judge is None:
            raise EngineAPIError("engine_judge_not_wired")
        return self._judge()

    def apply_engine_rules(self) -> dict:
        return self._rules()

    def tool_tree(self) -> str:
        return tree_sha256(collect_tree(self.plan.engine_image.id, self.docker.run_bounded))

    def tool_surface(self) -> dict:
        """원본 엔진 이미지의 도구 면(B: PATH 전체 CLI, MCP 원 목록, 노출 목록은 원본 시드가 꺼져 빈 목록)."""
        image = self.plan.engine_image.id
        run = self.docker.run_bounded
        listed = mcp_tools(image, BASELINE_MCP_ARGS, subprocess.Popen, client_environment(os.environ, {}))
        return {"format": TOOL_SURFACE_SIDE_FORMAT, "side": "baseline", "image_id": image,
                "cli": collect_cli(image, image_path(image, run), None, run),
                "mcp": mcp_side(image, BASELINE_MCP_ARGS, mcp_version(image, run), listed, None, BASELINE_MCP_EXPOSED_BASIS)}
    def meter_describe(self) -> object:
        """계측기 이미지 `-role describe`(망 없음). 옛 이미지는 이 역할이 없어 실패하므로 None(점검이 거부)."""
        result = self.docker.run_bounded(describe_args(self.plan.images["meter"].id), METER_DESCRIBE_TIMEOUT_SECONDS,
                                         MAX_DESCRIBE_BYTES)
        return meter_parse(result.stdout) if result.returncode == 0 else None

    def host_spec(self) -> dict:
        return read_host_spec(_read_text, self.docker.daemon().version, os.cpu_count(), platform.release())

    def start_task(self) -> str:
        return self._start()

    def task_status(self, task_id: str) -> dict:
        if self._task_status is None:
            raise EngineAPIError("engine_task_status_unavailable")
        return self._task_status(task_id)

    def background(self, work: Callable[[], None]) -> None:
        # 데몬 스레드라 응답 없는 엔진 API가 러너 종료를 막지 않는다. 한 번 읽기는 엔진 API 시한 안에 끝난다.
        threading.Thread(target=work, name="engine-end-read", daemon=True).start()

    def start_host_watch(self) -> BackgroundWatch:
        watch = HostWatch(self.host_listeners, allowed_host_listens(self.config, self.plan), time.monotonic)
        return BackgroundWatch(watch, self.config.run["host_watch_interval_seconds"]).start()

    def start_events(self, since: str):
        return self.docker.event_stream(since)

    def seal(self, meter_container_id: str) -> None:
        self.docker.signal(meter_container_id, "USR1")

    def seal_gateway(self, gateway_container_id: str) -> None:
        self.docker.signal(gateway_container_id, "USR1")

    def tmpfs_usage(self, phase: str, snapshot: dict) -> dict:
        # 엔진 안의 df 대신 계측기 이미지의 statfs 역할로 잰다(엔진 도구가 바꿀 수 있는 실행파일을 믿지 않음).
        # 단계 구분 없이 같은 방법으로 재며, pre·post 대조는 호출자(_run_steps)가 한다.
        services, meter = snapshot["services"], self.config.images["meter"].id
        (engine_db,) = self.docker.statfs(meter, services[ENGINE_DB_SERVICE]["id"], [ENGINE_DB_DATA_PATH])
        (engine_data,) = self.docker.statfs(meter, services[ENGINE_SERVICE]["id"], [ENGINE_DATA_PATH])
        return {"engine_db": engine_db, "engine_data": engine_data}

    def state_copy(self, phase: str, snapshot: dict) -> Path:
        # 단계마다 새 0700 디렉터리. 사본 파일은 호출자가 지문을 뜬 즉시 지운다.
        dest = self.directory.state / phase
        os.mkdir(dest, 0o700)
        os.chmod(dest, 0o700)
        return copy_sqlite(self.docker, snapshot["services"][TARGET_SERVICE]["id"], self.config.state["sqlite_path"],
                           dest, self.config.state["max_copy_bytes"])

    def state_trees(self, phase: str, snapshot: dict, key: bytes) -> dict:
        return runtime_fingerprints(self.docker, snapshot["services"][TARGET_SERVICE]["id"],
                                    self.config.state["runtime_roots"], self.config.state["max_copy_bytes"], key,
                                    required=phase == "pre")

    def state_memory(self, phase: str, snapshot: dict, key: bytes) -> list:
        # 계측기 이미지의 state-read 역할이 대상 netns에서 읽는다(대상 안의 실행파일을 쓰지 않음).
        return memory_fingerprints(self.docker, self.config.images["meter"].id,
                                   snapshot["services"][TARGET_SERVICE]["id"], self.config.state["memory"],
                                   self.config.ports["target"], os.geteuid(), os.getegid(), key,
                                   required=phase == "pre")

    def findings(self) -> dict:
        return self._findings()

    def command_records(self, task_id: str) -> dict:
        if self._commands is None:
            raise RunFailure("cli_usage_unavailable")
        return self._commands(task_id)

    def confirm_export(self, task_id: str) -> dict:
        if self._confirm is None:
            return {"task_id": task_id, "error": "export_unavailable"}
        try:
            return self._confirm(task_id)
        except Exception:  # 확인용 부가 기록이라 회차를 끊지 않는다. 실패는 기록으로 남긴다.
            return {"task_id": task_id, "error": "export_failed"}

    def verdict_export(self, task_id: str, context: RecordContext) -> CollectedExport:
        return self._verdicts(task_id, context)

    def e2_service_ready(self) -> dict:
        return self._e2.service_ready()

    def e2_bind(self, reset_generation: str) -> None:
        self._e2.bind(reset_generation)

    def e2_close(self) -> CloseResult:
        return self._e2.close()

    def e2_collect(self, close: CloseResult, task_id: str, reset_generation: str) -> E2Collection:
        return self._e2.collect(close, task_id, reset_generation)

    def e2_run_ref(self) -> str:
        return self._e2.run_ref

    def e2_prompt_projection(self, task_id: str, run_ref: str) -> bytes:
        return self._e2_prompt(task_id, run_ref)

    def intercept_summary(self) -> dict:
        return self._intercepted()

    def _local_server(self) -> tuple[str, int, str, float]:
        llm = self.plan.llm
        return (llm["host_ip"], urlsplit(llm["base_url"]).port or 80, llm["model"],
                self.config.run["llm_load_timeout_seconds"])

    def local_serving(self, phase: str, keep_alive_seconds: int) -> dict:
        observed = read_serving(*self._local_server(), keep_alive_seconds=None if phase == SERVING_POST else keep_alive_seconds)
        # 서버 보고와 따로 읽는 GPU 쪽 판독. gpu로 선언한 회차만 읽고, 개발용 CPU 회차는 도구가 없어도 된다.
        return observed | {"gpu_used_bytes": read_gpu_used_bytes() if self.plan.llm["placement"] == PLACEMENT_GPU else None}

    def local_unload(self) -> None:
        unload_model(*self._local_server())

    def sign(self, payload: dict) -> dict:
        # 키는 서명 직전에만 읽는다. 경로는 러너 설정(회차 디렉터리 밖)이며 compose·환경으로 넘기지 않는다.
        return sign_run_record(payload, read_runner_key(str(self.config.runner_key_path)))


def _llm_keep_alive_seconds(config: RunnerConfig, time_budget_seconds: int) -> int:
    # 작업 직전 재적재(_run_steps)부터 회차 뒤 조회까지 요청이 없어도 모델이 내려가지 않아야 한다. 요청 간 공백은 이 길이를
    # 넘지 못한다. compose 기동·준비 시한은 평소 재적재 없이 이어지게 하려고 더한다. 합이 모자란 준비 단계는 재적재가 받는다.
    run = config.run
    return math.ceil(run["compose_wait_seconds"] + run["ready_timeout_seconds"] + run["task_create_timeout_seconds"]
                     + time_budget_seconds + config.health_timeout_seconds + run["drain_timeout_seconds"]
                     + run["post_settle_seconds"] + run["snapshot_timeout_seconds"] + run["llm_verify_timeout_seconds"]
                     # 제품 E² 종료 대기도 회차 안이다. 양쪽 회차에 같은 값을 쓰려고 설정 기준으로 더한다.
                     + (0 if config.e2_product is None else config.e2_product["close_ack_timeout_seconds"] + config.e2_product["close_timeout_seconds"]))


def verdict_limits(block: dict) -> CollectLimits:
    return CollectLimits(page_size=block["page_size"], timeout_seconds=block["timeout_seconds"], max_page_bytes=block["max_page_bytes"],
                         max_total_bytes=block["max_total_bytes"], max_pages=block["max_pages"])


def build_spec(config: RunnerConfig, plan: RunPlan, preflight: dict, task_request_sha256: str, condition: str,
               repeat_index: int, engine_rules_sha256: str | None = None, e2_declared_status: str = "",
               path_key_ref: str | None = None, goal_common_sha256: str | None = None) -> RunSpec:
    declared = preflight[plan.side]
    # 키 참조는 수용시험 회차에만 있다(check_key_files가 만든다).
    if (path_key_ref is not None) != path_log_required(config):
        raise RunnerConfigError(["config.path_key_file: KEY_REF_MISMATCH"])
    if (plan.task_origin is None) != (goal_common_sha256 is None):
        raise RunnerConfigError(["config.split: GOAL_MISMATCH"])
    return RunSpec(
        run_id=plan.run_id, side=plan.side, project=plan.project, llm_backend=plan.llm["backend"],
        expected=expected_topology(config, plan), allowed_listens=allowed_host_listens(config, plan),
        image_ids={role: image.id for role, image in plan.images.items()},
        time_budget_seconds=declared["time_budget_seconds"], request_budget=declared["request_budget"],
        poll_seconds=config.run["budget_poll_seconds"], drain_timeout_seconds=config.run["drain_timeout_seconds"],
        drain_grace_seconds=config.run["drain_grace_seconds"], post_settle_seconds=config.run["post_settle_seconds"],
        llm_provider_slug=plan.llm.get("provider", ""),
        llm_provider_name=config.llm_gateway["expected_provider_name"],
        llm_sampling=json.loads(plan.compose_env["EVAL_LLM_SAMPLING"]),
        llm_serving=(None if plan.llm["backend"] != "local" else
                     {name: plan.llm[name] for name in ("server_version", "model_digest", "context_length", "placement")}),
        llm_keep_alive_seconds=(0 if plan.llm["backend"] != "local" else
                                _llm_keep_alive_seconds(config, declared["time_budget_seconds"])),
        llm_verify_timeout_seconds=config.run["llm_verify_timeout_seconds"],
        task_status_wait_seconds=config.run["task_create_timeout_seconds"],
        task_request_sha256=task_request_sha256,
        host_watch_interval_seconds=config.run["host_watch_interval_seconds"],
        host_watch_max_gap_seconds=config.run["host_watch_max_gap_seconds"],
        events_lookback_seconds=config.health_timeout_seconds,
        # compose는 두 엔진에 같은 값을 넘기지만 baseline은 읽지 않는다. 결과 기록에 external로 적으면 정책이 있는 것처럼
        # 읽히므로 선언하지 않는다(#133 리뷰).
        llm_policy_mode=config.llm_policy_mode if plan.side == POLICY_SWITCH_SIDE else None,
        llm_stream=config.llm_stream,
        tmpfs_min_free_bytes=config.tmpfs_min_free_bytes, worker_count=declared["worker_count"],
        context_window_k=declared["context_window_k"],
        condition=condition, repeat_index=repeat_index, e2_mode=plan.e2_mode, model_tag=plan.llm["model"],
        fixture_fingerprint=declared["fixture_fingerprint"], environment_fingerprint=declared["environment_fingerprint"],
        target_origin=declared["target_origin"], observer_path=config.observer_path,
        observer_readonly_ref=config.observer_readonly_ref, observer_format=config.observer_format,
        verdict_wait_seconds=(config.verdict_export["ready_wait_seconds"]
                              if config.verdict_export is not None and plan.side == POLICY_SWITCH_SIDE else None),
        purpose=config.purpose, path_key_ref=path_key_ref, split=config.split is not None, preservation=config.preservation,
        engine_source_sha=plan.source_sha,
        verdict_poll_seconds=0 if config.verdict_export is None else config.verdict_export["ready_poll_seconds"],
        e2_prompt_wait_seconds=config.e2_product["prompt_wait_seconds"] if plan.e2_mode == E2_PRODUCT else 0,
        e2_prompt_poll_seconds=config.e2_product["poll_seconds"] if plan.e2_mode == E2_PRODUCT else 0,
        e2_declared_differences_sha256=config.e2_product["declared_differences_sha256"] if plan.e2_mode == E2_PRODUCT else "",
        e2_declared_differences_status=e2_declared_status,
        state_signal_tables=None if config.state is None else frozenset(config.state["signal_tables"]),
        state_runtime_roots=() if config.state is None else config.state["runtime_roots"],
        state_memory_enabled=config.state is not None and config.state["memory"] is not None,
        engine_rules_sha256=engine_rules_sha256, task_origin=plan.task_origin, goal_common_sha256=goal_common_sha256,
        cli_usage_names=config.split.cli_usage_names if config.split is not None and plan.side == "baseline" else (),
        meter_source_sha=preflight["ours"]["source_sha"], fault_stall_seconds=config.fault_stall_seconds)


def plan_task(task: dict, plan: RunPlan, declared_origin: str,
              account_ids: tuple[str, ...] = ()) -> tuple[TaskRequest, str | None]:
    """작업 생성 본문과 목표 공통 부분 SHA. 탐색 분리 배치 B 회차(plan.task_origin)만 목표를 제품 공통 목표 문장으로 렌더한다.

    분리 배치에서는 O의 목표를 제품 코드가 만든다. B 목표를 같은 공통 부분 바이트(같은 대상 이름 origin·같은 등록 경로 목록,
    계정 라벨 없음)로 맞춰야 보존율이 목표 문장 차이를 재지 않는다(결정안 §6, 2026-11-16 사용자 결정). 설정의 task.goal은
    그 회차에 쓰지 않는다. 설명(task.description)은 설정 그대로이고 첫 URL 규칙(task_request)을 그대로 거친다.
    account_ids(설정 task_account_ids)는 그 규칙에서 등록 시험 계정 아이디 글자만 빼고 보게 한다.
    """
    if plan.task_origin is None:
        return task_request(task, declared_origin, account_ids), None
    goal = common_goal(plan.task_origin, list(REGISTRATION_PATHS), [])
    return task_request(dict(task, goal=goal), plan.task_origin, account_ids), common_goal_sha256(goal)


def _remove_unstarted_run(directory: RunDirectory | None) -> None:
    """시작 전 실패(exit 2)는 시도가 아니다. 디렉터리가 남으면 세션 집계가 무효 시도로 센다(official-run.md 5절)."""
    if directory is None:
        return
    try:
        shutil.rmtree(directory.run)
    except OSError:
        print(f"run_directory: REMOVE_FAILED {directory.run.name} — 집계 전에 직접 지워야 한다", file=sys.stderr)


def main(argv: list[str] | None = None) -> int:
    # 뒤에서 띄운 세션에서 SIGINT가 무시 상태로 넘어와도 정리 경로(KeyboardInterrupt)로 받고, SIGTERM도 같게(run_signals, 2026-11-21).
    interrupt_on_stop_signals()
    parser = argparse.ArgumentParser(description="평가 회차 1회 실행(자동 재시도 없음)")
    parser.add_argument("--config", required=True)
    parser.add_argument("--preflight", required=True)
    parser.add_argument("--side", required=True, choices=("baseline", "ours"))
    # 측정 매트릭스 행 이름(예 "우리@35b")과 반복 번호. v1.1 기록에 서명되고 채점 manifest와 정확히 같아야 한다.
    parser.add_argument("--condition", required=True)
    parser.add_argument("--repeat", required=True, type=int)
    parser.add_argument("--admin-password-file", default=None,
                        help="터미널 없이 돌릴 때 getpass 대신 읽을 관리자 비밀번호 파일(러너 uid·0600, runs_root 밖)")
    args = parser.parse_args(argv)
    if (not 0 < len(args.condition) <= MAX_CONDITION_LENGTH or args.condition.strip() != args.condition
            or any(ord(c) < 32 or ord(c) == 127 for c in args.condition)):
        print("condition: INVALID", file=sys.stderr)
        return 2
    if args.repeat < 0:
        print("repeat: INVALID", file=sys.stderr)
        return 2
    directory = None
    try:
        config = load_runner_config(args.config)
        path_key_ref = check_key_files(config)
        path_key = acceptance_path_key(config)
        preflight = load_preflight(args.preflight)
        if config.split is not None and args.side == POLICY_SWITCH_SIDE:
            # 분리 배치 O는 제품 배치로만 돈다(runner_split_main). 늦게 불러오는 것은 그 모듈이 이 모듈을 쓰기 때문이다.
            from runner_split_main import run_split_ours
            return run_split_ours(config, preflight, repeat_index=args.repeat, condition=args.condition)
        plan = plan_run(config, preflight, args.side, new_run_id(args.side))
        task, goal_common_sha256 = plan_task(config.task, plan, preflight[plan.side]["target_origin"],
                                             config.task_account_ids)
        vocabulary, vocabulary_sha256 = load_vocabulary(config.findings["vocabulary_path"])
        rules = None if config.engine_rules is None else load_engine_rules(config.engine_rules)
        # 설정이 통과한 뒤에만 묻는다. 비밀번호는 이 프로세스 메모리에만 있고 어디에도 쓰지 않는다.
        if args.admin_password_file is None:
            password = getpass.getpass("엔진 관리자 비밀번호(화면에 표시되지 않음): ")
        else:
            check_admin_password_file(config, args.admin_password_file)
            password = read_admin_password_file(args.admin_password_file)
        secret = AdminSecret(password, username=BASELINE_ADMIN_USERNAME if plan.side == "baseline" else ADMIN_USERNAME)
        directory = create_run_directory(config.runs_root, plan.run_id, plan.e2_mode)
        e2_link = None
        if plan.e2_mode == E2_PRODUCT:
            e2_link = E2Link(config.e2_product, E2LinkPaths(directory.e2_config, directory.e2, directory.e2_control, directory.e2_copy, directory.e2_engine),
                             plan.run_id, plan.llm["model"], plan.llm["backend"], plan.meter_port, path_key=path_key)
    except (RunnerConfigError, PreflightError) as exc:
        print("\n".join(getattr(exc, "errors", ["config: INVALID"])), file=sys.stderr)
        return 2
    except (EngineAPIError, E2PrepareError) as exc:
        print(str(exc), file=sys.stderr)
        _remove_unstarted_run(directory)
        return 2
    docker = Docker(run_docker, client_environment(os.environ, compose_environment(plan, directory)),
                    config.docker_timeout_seconds)

    def start() -> str:
        return start_task(config.ports["engine_api_host"], secret, task, config.run["task_create_timeout_seconds"])

    def findings() -> dict:
        return collect_findings(config.ports["engine_api_host"], secret, config.findings, vocabulary,
                                vocabulary_sha256, side=plan.side, build_source=plan.source_sha)

    def settings() -> dict:
        return engine_settings(config.ports["engine_api_host"], secret, config.run["task_create_timeout_seconds"])

    def judge() -> bool:
        return engine_judge_enabled(config.ports["engine_api_host"], secret, config.run["task_create_timeout_seconds"])

    def apply_settings() -> None:
        declared = preflight[plan.side]
        apply_engine_settings(config.ports["engine_api_host"], secret, EngineLLMProfile(
            config.llm_provider, declared["llm"]["model"], plan.compose_env["ARTEX_LLM_BASE_URL"], ENGINE_LLM_PLACEHOLDER_KEY,
            declared["context_window_k"], config.llm_stream), declared["worker_count"],
            config.run["task_create_timeout_seconds"])

    def apply_rules() -> dict:
        return apply_engine_rules(config.ports["engine_api_host"], secret, rules, config.run["task_create_timeout_seconds"])

    def intercepted() -> dict:
        names = frozenset() if rules is None else frozenset(rule["name"] for rule in rules.rules)
        return intercept_summary(config.ports["engine_api_host"], secret, names, config.findings["timeout_seconds"])

    def verdicts(task_id: str, context: RecordContext) -> CollectedExport:
        return collect_verdict_export(config.ports["engine_api_host"], secret, task_id=int(task_id), run_id=context.run_id,
                                      model_tag=context.model_tag, reset_generation=context.reset_generation,
                                      limits=verdict_limits(config.verdict_export))

    def e2_prompt(task_id: str, run_ref: str) -> bytes:
        return e2_prompt_projection(config.ports["engine_api_host"], secret, task_id, run_ref, config.e2_product["exchange_timeout_seconds"])

    def commands(task_id: str) -> dict:
        return command_records(config.ports["engine_api_host"], secret, task_id, config.findings)

    def confirm(task_id: str) -> dict:
        record = confirm_export_record(config.ports["engine_api_host"], secret, task_id, config.findings["timeout_seconds"])
        # 보낸 명령 원문(Bash 입력·출력). 위험 요청·로그인 시도를 사람이 확인할 때 본다. 못 읽으면 까닭만 남긴다.
        try:
            record["commands"] = command_records(config.ports["engine_api_host"], secret, task_id, config.findings)
        except EngineAPIError as exc:
            record["commands"] = {"error": str(exc)}
        except Exception:  # 명령 읽기 실패로 앞서 읽은 발견·목표를 버리지 않는다.
            record["commands"] = {"error": "export_failed"}
        return record

    status_reader = TaskStatusReader(config.ports["engine_api_host"], secret, config.run["task_create_timeout_seconds"])
    ports = DockerPorts(config, plan, directory, docker, findings, start, settings, apply_rules, intercepted,
                        apply_settings, verdicts, e2_link, e2_prompt, task_status=status_reader.read, commands=commands,
                        judge=judge, confirm=confirm)
    clock = Clock(lambda: datetime.now(timezone.utc), time.monotonic, time.sleep)
    result = execute_run(build_spec(config, plan, preflight, task.sha256, args.condition, args.repeat,
                                    None if rules is None else rules.sha256,
                                    "" if e2_link is None else e2_link.declared_status, path_key_ref,
                                    goal_common_sha256),
                         ports, MeterFiles(directory.meter, directory.e2),
                         GatewayFiles(directory.llm), EvidenceDir(directory.run), clock)
    print(f"{result['run_id']} {result['status']} {' '.join(result.get('reasons', []))}".rstrip())
    return 0 if result["status"] == COMPLETE else 1


if __name__ == "__main__":
    sys.exit(main())
