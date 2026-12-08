#!/bin/bash
# 리허설 끝: 내리고(볼륨 포함) 보호 입력·로그인 파일을 지우고 컨테이너 0을 확인한다.
set -u
. "$(dirname "$0")/env.sh"
dc down -v --timeout 60 > "$R/down.log" 2>&1; echo "down exit=$?"
# 서버 로그 받기를 멈춘다(컨테이너가 내려가면 스스로 끝나지만 남았으면 끊는다). 로그 파일은 남긴다(원인 찾기용, 레포 밖).
if [ -n "${LOGD:-}" ]; then
  for f in "$LOGD"/*.pid; do [ -f "$f" ] && { kill "$(cat "$f")" 2>/dev/null || true; rm -f "$f"; }; done
  echo "서버 로그 남김: $LOGD"
fi
[ -f "$R/usage-base.json" ] && python3 -I -B "$I/usage.py" spent
rm -rf "$PRIV" "$R/current.env" "$R/usage-base.json"
n=$(docker ps -q | wc -l); echo "실행 중 컨테이너 $n개"; [ "$n" = 0 ]
