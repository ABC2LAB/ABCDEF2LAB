#!/bin/bash
# 무거운 작업(회차·빌드) 시작 조건 — 메모리만(gates/resources.py memory). 한 줄로 결과를 내고 통과면 0, 아니면 75.
# WSL이면 Windows 커밋 여유 MIN_COMMIT_GB(기본 4) + WSL 안 MemAvailable MIN_AVAIL_GB(기본 3), 아니면 MemAvailable MIN_COMMIT_GB.
set -u
OUT=$(python3 -I "$(dirname "$0")/resources.py" memory); RC=$?
echo "heavy_ok: $([ $RC = 0 ] && echo yes || echo no) $OUT"
[ $RC = 0 ] || exit 75
