#!/usr/bin/env python3
"""B(원본) 회차만 돌리는 래퍼(사용자 2026-12-06 확인 회차). official_session 그대로, 교대 순서만 B로 바꾼다(--repeats N이면 B N번).
공식 절차(B·O 교대)에는 쓰지 않는다. 사용: b_only.py <저장소 작업 트리> [official_session 인자 …]"""
import sys
from pathlib import Path
tree = Path(sys.argv[1]).resolve()
sys.argv = [str(tree / "scripts/eval/official_session.py")] + sys.argv[2:]
sys.path.insert(0, str(tree / "scripts/eval"))
import official_session as session  # noqa: E402
session.expected_order = lambda repeats: ["B"] * repeats
raise SystemExit(session.main(sys.argv[1:]))
