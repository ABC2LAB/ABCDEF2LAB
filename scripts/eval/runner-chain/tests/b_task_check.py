#!/usr/bin/env python3
"""b/config.py가 만든 runner.json의 작업 글이 러너 작업 생성 검사(plan_task → task_request)를 통과하는지 본다.
12/10 밤 B crAPI가 이메일 계정 아이디 때문에 task_target_mismatch로 멈췄는데, 설정 시험은 설정 검사(config-ok)만 보고
작업 생성 검사는 안 거쳐서 못 잡았다 — 그 회귀 시험. Docker·엔진 없음(분리 배치 B와 같은 대상 이름 origin으로 본다).
--without-account-ids: task_account_ids를 빼고 본다(이메일 계정 대상은 거부돼야 이 시험이 그 경우를 잡는다는 뜻).
출력: task-ok 또는 task-refused:<코드>. 사용: b_task_check.py <레포> <runner.json> [--without-account-ids]"""
import json
import sys
from pathlib import Path

repo, path = Path(sys.argv[1]), Path(sys.argv[2])
without = "--without-account-ids" in sys.argv[3:]
sys.path.insert(0, str(repo / "scripts" / "eval"))
from runner import plan_task  # noqa: E402
from runner_config import RunPlan, parse_runner_config  # noqa: E402
from runner_engine import EngineAPIError  # noqa: E402

doc = json.loads(path.read_text(encoding="utf-8"))
if without:
    doc.pop("task_account_ids", None)
config = parse_runner_config(doc)
# 점검 주소 포트는 사전 점검의 target_origin(공식 프로파일 http://eval-meter:8080)에서 온다(runner_config.plan_run).
METER_ORIGIN = "http://eval-meter:8080"
meter_port = int(METER_ORIGIN.rsplit(":", 1)[1])
plan = RunPlan(side="baseline", run_id="r", project="eval-r", source_sha="0" * 40, llm={}, target_image=None,
               engine_image=None, images={}, meter_port=meter_port, compose_files=(), secrets_env_file=Path("/x"),
               compose_env={}, e2_mode="none", task_origin=f"http://{config.split.target_name}:{meter_port}")
try:
    plan_task(config.task, plan, METER_ORIGIN, config.task_account_ids)
except EngineAPIError as exc:
    print(f"task-refused:{exc}")
    sys.exit(1)
print("task-ok")
