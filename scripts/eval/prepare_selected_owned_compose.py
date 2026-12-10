#!/usr/bin/env python3
"""Make disposable Compose copies with an isolated owned Docker subnet.

Run from a dedicated worktree. Generated files remain beside the source
Compose files so relative seccomp and build paths retain their meaning.
"""

import argparse
from pathlib import Path


SOURCES = {
    "base": "compose.yaml",
    "acceptance": "compose.acceptance.yaml",
    "selected": "compose.selected-acceptance.yaml",
}
MODES = {
    "S01": "selected-model-stored-nosniff",
    "S02": "selected-model-nosniff",
    "S03": "selected-model-auth-nosniff",
    "S04": "selected-model-auth-nosniff",
    # S03A(9칸-1): S02와 같은 모델 · 대상. 수용 대본이 시험 계정 자격만 등록한다(로그인 방식 없음).
    "S03A": "selected-model-nosniff",
    "S05": "selected-model-structured-nosniff",
    "S06": "selected-model-unsupported-write",
    "S07": "selected-model-nosniff",
    "S07B": "selected-model-nosniff",
    "S07P": "selected-model-nosniff",
    "S07R": "selected-model-structured-nosniff",
    "S08": "selected-model-overconfident-nosniff",
    "S09": "selected-model-nosniff",
    "S09C": "selected-model-structured-nosniff",
    "S09R": "selected-model-structured-nosniff",
    "S09M": "selected-model-nosniff",
    "S10": "selected-model-control-citation-nosniff",
    # llm/v2 세션 수용(selected_session_product_acceptance.py). 원 진단 회차는 nosniff 후보 모델이, 세션 모델 단계는 대본이 맡는다.
    "V01": "selected-model-session-confirm",
    "V02": "selected-model-session-refute",
    "V03": "selected-model-session-unsupported",
    "V04": "selected-model-session-ask",
    "V05": "selected-model-session-confirm",
    "V06": "selected-model-session-confirm",
    "V07": "selected-model-session-auth",
    "V08": "selected-model-session-overconfident",
}
# 모델 로그인 원 회차(인증 후보)를 쓰는 시나리오다. 대상은 로그인 POST·인증 읽기 합성 대상이다.
AUTH_TARGET_SCENARIOS = ("S03", "S04", "V07")
# llm/v2 세션 시나리오다. 관리 API 켜기 설정(JINDO_SELECTED_VERIFY_SESSION, 기본 꺼짐)은 이 생성 사본에만 넣는다(커밋 Compose 불변).
SESSION_SCENARIOS = tuple(scenario for scenario in MODES if scenario.startswith("V"))
SESSION_ENABLE_ENV = "JINDO_SELECTED_VERIFY_SESSION"


def scenario_overlay(scenario):
    """시나리오 overlay(Compose YAML) 본문이다."""
    services = ["services:"]
    if scenario in AUTH_TARGET_SCENARIOS:
        services += ["  target-front:", "    command: [-mode, selected-target-auth-nosniff, -hosts, synthetic.test=10.93.253.20]"]
    # 인증 후보 시나리오의 합성 모델은 지침의 등록 계정 줄로 대상 로그인 API에 직접 로그인한다(경로만 여기서 준다).
    login = ", -login-path, /login" if scenario in AUTH_TARGET_SCENARIOS else ""
    services += ["  synthetic-model:",
                 f"    command: [-mode, {MODES[scenario]}, -target, https://synthetic.test:9443{login}]"]
    if scenario in SESSION_SCENARIOS:
        services += ["  api:", "    environment:", f"      {SESSION_ENABLE_ENV}: '1'"]
    return "\n".join(services) + "\n"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("scenario", choices=MODES)
    parser.add_argument("--network-prefix", default="10.93", choices=("10.93",))
    args = parser.parse_args()
    directory = Path(__file__).resolve().parents[2] / "deploy" / "product"
    paths = []
    for part, source in SOURCES.items():
        output = directory / f".compose.pr950-{part}-local.yaml"
        output.write_text((directory / source).read_text(encoding="utf-8").replace("172.31.",
                          args.network_prefix + "."), encoding="utf-8")
        paths.append(output)
    scenario = directory / ".compose.pr950-scenario-local.yaml"
    scenario.write_text(scenario_overlay(args.scenario), encoding="utf-8")
    paths.append(scenario)
    print(" ".join(str(path) for path in paths))


if __name__ == "__main__":
    main()
