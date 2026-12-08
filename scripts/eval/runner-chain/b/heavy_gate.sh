#!/bin/bash
# official_session --heavy-check 자리(회차마다 시작 전): run.sh가 멈춤을 요청했으면(RUN_STOP_MARK 파일) 새 회차를 시작하지 않게
# '아니오'를 돌려주고, 아니면 gates/heavy_ok.sh 그대로다. 진행 중 회차는 러너가 정리해 시도로 세고, 그다음 회차는 여기서 막힌다.
if [ -n "${RUN_STOP_MARK:-}" ] && [ -f "$RUN_STOP_MARK" ]; then echo "heavy_ok: no stop_requested"; exit 75; fi
exec "$(cd "$(dirname "$0")/.." && pwd)/gates/heavy_ok.sh"
