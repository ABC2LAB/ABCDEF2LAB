#!/usr/bin/env python3
"""대상 이름 → 정답지 폴더 이름(evaluation-gt/<이것>). b/targets.json의 gt_dir, 없으면 대상 이름(감독 D-64: Juice Shop은 juice-shop-v15).
폴더 이름만 돌려준다 — 정답지 안은 읽지 않는다(채점에만 쓴다). b/prepare.sh·b/after.sh·chain/after_chain.sh가 같이 쓴다.
사용: gt_dir.py <대상>    종료: 0(이름 출력) · 2(모르는 대상 — unknown_target:<대상>)"""
import json
import sys
from pathlib import Path

TARGETS = Path(__file__).resolve().parent / "targets.json"


def gt_dir(target: str, targets_file: Path = TARGETS) -> str | None:
    t = json.loads(targets_file.read_text(encoding="utf-8")).get(target)
    if target.startswith("_") or not isinstance(t, dict):
        return None
    return t.get("gt_dir") or target


if __name__ == "__main__":
    if len(sys.argv) != 2:
        print(__doc__.strip().splitlines()[-1])
        sys.exit(2)
    name = gt_dir(sys.argv[1])
    if name is None:
        print(f"unknown_target:{sys.argv[1]}")
        sys.exit(2)
    print(name)
