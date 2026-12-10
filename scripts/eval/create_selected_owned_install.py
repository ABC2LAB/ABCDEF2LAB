#!/usr/bin/env python3
"""Create private, disposable inputs for the selected candidate Compose fixture.

`--scenario <ID>` derives the install conditions a scenario needs, so a run cannot forget them: S03·S04·V07 approve the
owned target's login POST, S07B uses a single-run installation (`max_runs=1`) to exhaust the installation budget.
Every install carries the exploration flow (`target_policy.workflow`) because the product only installs with it
(fixed flow: exploration → diagnosis → reproduction). Without login POST it is the product default
(`deploy/product/workflow-defaults.json`).
The older trailing `allow-login-post` argument still works. `--llm-records` turns on the product's model call records
(install input `llm_records.enabled`, products with DLP removal step 6-2c); without it the install input has no such field.
"""

import json
import os
import pathlib
import secrets
import sys

# `python3 -I`는 스크립트 폴더를 sys.path에 넣지 않는다. 시나리오 목록은 compose 준비 스크립트와 같은 것을 쓴다.
sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
from prepare_selected_owned_compose import MODES  # noqa: E402

USAGE = ("usage: create_selected_owned_install.py <new-private-directory> [network-prefix] [allow-login-post] "
         "[--scenario <ID>] [--llm-records]")
NETWORK_PREFIXES = ("172.31", "10.93")
DEFAULT_NETWORK_PREFIX = "172.31"
ALLOW_LOGIN_POST = "allow-login-post"
# 제품 모델 호출 기록(⑥-2c llm_records, 2026-11-30 사용자 — 합성·실제 확인 회차에서 기록을 켤 때). 없으면 칸을 넣지 않는다.
LLM_RECORDS = "--llm-records"
# 설치 회차 한도. 시나리오는 설치마다 한 회차라 기본은 여유를 두고, S07B만 첫 회차가 한도를 다 써서 후보 예약이
# budget_unavailable로 실패하는지 본다(수용 문서 S07B).
DEFAULT_MAX_RUNS = 8
SINGLE_RUN_MAX_RUNS = 1
LOGIN_POST_SCENARIOS = frozenset({"S03", "S04", "V07"})
SINGLE_RUN_SCENARIOS = frozenset({"S07B"})
# 탐색 흐름 기본값 정본. 제품은 탐색 흐름 없는 새 설치를 받지 않는다(사용자 결정 2026-12-07: 실배포와 로컬 시험의 흐름을 같게).
WORKFLOW_DEFAULTS = pathlib.Path(__file__).resolve().parents[2] / "deploy" / "product" / "workflow-defaults.json"


def workflow_defaults():
    """제품 탐색 흐름 기본값(deploy/product/workflow-defaults.json)."""
    return json.loads(WORKFLOW_DEFAULTS.read_text(encoding="utf-8"))


def scenario_options(scenario):
    """시나리오가 요구하는 설치 조건(로그인 POST 승인, 설치 회차 한도)."""
    if scenario not in MODES:
        raise SystemExit("scenario must be one of " + ", ".join(sorted(MODES)))
    return {"allow_login_post": scenario in LOGIN_POST_SCENARIOS,
            "max_runs": SINGLE_RUN_MAX_RUNS if scenario in SINGLE_RUN_SCENARIOS else DEFAULT_MAX_RUNS}


def parse_args(argv):
    """argv(프로그램 이름 뺀 것) → (디렉터리, 망 앞부분, 로그인 POST 승인, 설치 회차 한도, 모델 호출 기록)."""
    args = list(argv)
    llm_records = LLM_RECORDS in args
    if llm_records:
        args.remove(LLM_RECORDS)
    scenario = None
    if "--scenario" in args:
        at = args.index("--scenario")
        if at + 1 >= len(args) or args.count("--scenario") != 1:
            raise SystemExit(USAGE)
        scenario = args[at + 1]
        del args[at:at + 2]
    if len(args) not in (1, 2, 3):
        raise SystemExit(USAGE)
    network_prefix = args[1] if len(args) >= 2 else DEFAULT_NETWORK_PREFIX
    if len(args) == 3 and args[2] != ALLOW_LOGIN_POST:
        raise SystemExit("last argument must be allow-login-post")
    if network_prefix not in NETWORK_PREFIXES:
        raise SystemExit("network-prefix must be 172.31 or 10.93")
    allow_login_post, max_runs = len(args) == 3, DEFAULT_MAX_RUNS
    if scenario is not None:
        options = scenario_options(scenario)
        if allow_login_post and not options["allow_login_post"]:
            raise SystemExit(f"allow-login-post is not part of scenario {scenario}")
        allow_login_post, max_runs = options["allow_login_post"], options["max_runs"]
    return args[0], network_prefix, allow_login_post, max_runs, llm_records


def build_config(network_prefix, allow_login_post, max_runs, llm_records=False):
    config = {
        "format": "abc2lab.product-install/v2",
        "database_host": f"{network_prefix}.252.10",
        "database_name": "abc2lab",
        "admin_password": secrets.token_urlsafe(28),
        "upstream_ca_file": "/target-tls/ca.pem",
        "target_policy": {
            "format": "abc2lab.product-target-policy/v1",
            "private_cidrs": [f"{network_prefix}.253.0/24"],
            "allowed_ports": [9443],
            "max_requests": 64,
            "max_targets": 2,
            "resolver_address": f"{network_prefix}.252.40:5353",
        },
        "valid_for_hours": 2,
        "max_runs": max_runs,
        "local_model": {
            "model": "owned-synthetic-selected",
            "base_url": f"http://{network_prefix}.252.30:8080/v1",
            "addresses": [f"{network_prefix}.252.30"],
            "context_window_k": 128,
            "max_tokens": 2048,
        },
    }
    if allow_login_post:
        config["target_policy"]["workflow"] = {
            "format": "abc2lab.workbench-flow/v1", "max_pages": 8,
            "max_endpoints": 32, "max_response_bytes": 65536,
            "allow_reversible_writes": True,
        }
    else:
        config["target_policy"]["workflow"] = workflow_defaults()
    if llm_records:
        config["llm_records"] = {"enabled": True}
    return config


def main(argv=None):
    directory, network_prefix, allow_login_post, max_runs, llm_records = parse_args(sys.argv[1:] if argv is None else argv)
    root = pathlib.Path(directory).resolve()
    root.mkdir(mode=0o700)
    config = build_config(network_prefix, allow_login_post, max_runs, llm_records)
    for name, contents in (("install.json", json.dumps(config)), ("postgres-password", secrets.token_urlsafe(32))):
        path = root / name
        fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
        with os.fdopen(fd, "w", encoding="utf-8") as file:
            file.write(contents)


if __name__ == "__main__":
    main()
