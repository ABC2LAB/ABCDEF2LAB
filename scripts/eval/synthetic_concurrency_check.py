#!/usr/bin/env python3
"""동시 실행 합성 회차 판정(2026-12-01 사용자): 진단 Worker 둘 이상이 같은 대상에 요청을 겹쳐 보낸 회차가 끝까지 정상으로 끝났는지 본다.

crAPI 실제 회차에서 감사 Host 경합(호출이 닫히는 순간 다른 시도가 송신 중)이 처음 터졌는데, 합성 회차는 의도를 하나씩 내서 늘
동시 1이었다. 계획 `deploy/eval/synthetic/vampi-concurrent.json`(`intents_per_call`)으로 돈 러너 회차 디렉터리를 읽어 판정한다.

겹침 근거는 러너 계측기 기록이다(제품 기록이 아니라 대상 앞에서 본 요청).
- `meter/engine-requests.jsonl`: 진단 송신(ingress main)의 완료 요청과 시각
- `meter/engine-paths.jsonl`: 같은 seq의 경로 모양(path_pattern)
대상 응답이 몇 ms라 요청 시간 구간은 거의 겹치지 않는다. 그래서 '경로 끼어듦'으로 본다. 동시 실행 계획은 반복 명령마다 다른
경로를 쓰므로, Worker가 하나씩 돌면 반복 경로 하나는 seq 순서에서 한 덩어리다. 반복 경로(요청 MIN_LOOP 이상)가 다른 경로에
끊겨 두 덩어리 이상이면 다른 Worker 요청이 그 반복 도중에 끼어든 것이다.

통과 조건: 러너 회차 complete, 제품 끝 상태 completed, 진단 완료 요청 1건 이상, 끼어든 반복 경로 1개 이상.
출력은 건수·경로 모양·상태 코드만(값 없음). 사용: synthetic_concurrency_check.py <러너 회차 디렉터리>
종료 코드: 0 통과, 1 불통과, 2 입력 오류."""

from __future__ import annotations

import json
import sys
from collections import Counter
from pathlib import Path

FORMAT = "abc2lab.synthetic-concurrency-check/v1"
MIN_LOOP = 5  # 계획의 반복 명령(10번)보다 작고 단발 명령보다 큰 수. 이만큼 이상 나온 경로만 반복 경로로 본다.
MAIN, REQUEST, COMPLETED = "main", "request", "completed"


class InputError(ValueError):
    """회차 디렉터리 파일이 없거나 모양이 틀렸다. 고정 code만 담는다."""


def _json(path: Path) -> dict:
    try:
        value = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        raise InputError(f"unreadable:{path.name}") from None
    if not isinstance(value, dict):
        raise InputError(f"invalid:{path.name}")
    return value


def _lines(path: Path) -> list[dict]:
    try:
        text = path.read_text(encoding="utf-8")
    except OSError:
        raise InputError(f"unreadable:{path.name}") from None
    rows = []
    for line in text.splitlines():
        if line.strip():
            try:
                row = json.loads(line)
            except ValueError:
                raise InputError(f"invalid:{path.name}") from None
            if not isinstance(row, dict):
                raise InputError(f"invalid:{path.name}")
            rows.append(row)
    return rows


def blocks(paths: list[str]) -> Counter:
    """seq 순서 경로 목록에서 경로마다 연속 덩어리 수."""
    out: Counter = Counter()
    previous = None
    for path in paths:
        if path != previous:
            out[path] += 1
        previous = path
    return out


def check(run: Path) -> dict:
    result = _json(run / "runner-result.json")
    final = _json(run / "product-end.json").get("final") or {}
    requests = _lines(run / "meter" / "engine-requests.jsonl")
    shapes = {row.get("seq"): row.get("path_pattern") for row in _lines(run / "meter" / "engine-paths.jsonl")}
    main = sorted((row for row in requests if row.get("ingress") == MAIN and row.get("kind") == REQUEST
                   and row.get("outcome") == COMPLETED and isinstance(row.get("seq"), int)), key=lambda row: row["seq"])
    paths = []
    for row in main:
        path = shapes.get(row["seq"])
        # 완료된 진단 요청의 경로 근거가 빠지면 끼어듦을 판정할 수 없다. "?"로
        # 채우면 그 빈칸 자체가 반복 경로가 되거나 실제 경로를 여러 덩어리로 쪼갠다.
        if not isinstance(path, str) or not path:
            raise InputError("missing:engine-paths.jsonl")
        paths.append(path)
    counts, runs = Counter(paths), blocks(paths)
    loops = {path: {"requests": counts[path], "blocks": runs[path]} for path in counts if counts[path] >= MIN_LOOP}
    interleaved = sorted(path for path, value in loops.items() if value["blocks"] >= 2)
    failures = []
    if result.get("status") != "complete":
        failures.append("runner_not_complete")
    if final.get("state") != "completed":
        failures.append("product_not_completed")
    if not main:
        failures.append("no_diagnosis_requests")
    if not interleaved:
        failures.append("no_interleaving")
    return {"format": FORMAT, "pass": not failures, "failures": failures, "runner_status": result.get("status"),
            "product_state": final.get("state"), "product_outcome": final.get("outcome"), "reason_code": final.get("reason_code"),
            "main_requests": len(main), "loop_paths": loops, "interleaved_loop_paths": interleaved}


def main(argv: list[str]) -> int:
    if len(argv) != 1:
        print(json.dumps({"format": FORMAT, "error": "usage"}))
        return 2
    try:
        report = check(Path(argv[0]))
    except InputError as exc:
        print(json.dumps({"format": FORMAT, "error": str(exc)}))
        return 2
    print(json.dumps(report, ensure_ascii=False))
    return 0 if report["pass"] else 1


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
