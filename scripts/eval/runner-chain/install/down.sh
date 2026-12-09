#!/bin/bash
# 리허설 끝: 내리고(볼륨 포함) 보호 입력·로그인 파일을 지우고 컨테이너 0을 확인한다.
set -u
. "$(dirname "$0")/env.sh"
# 비교 회차 설치면(real_multi3.sh가 dump-pending에 회차 폴더를 적어 둠) 내리기 전에 PG·Mongo DB를 그 폴더에 덤프한다(12/9 민준).
# 덤프가 실패하면 볼륨을 지우지 않고 멈춘다. 덤프 없이 내리려면 JINDO_DOWN_WITHOUT_DUMP=1(사람이 정할 때만).
if [ -f "$R/dump-pending" ]; then
  DS=$(head -1 "$R/dump-pending")
  if python3 -I -B "$JINDO_HOME/chain/db_dump.py" "$DS"; then rm -f "$R/dump-pending"
  elif [ "${JINDO_DOWN_WITHOUT_DUMP:-0}" = 1 ]; then echo "db_dump_skipped JINDO_DOWN_WITHOUT_DUMP=1 — 덤프 없이 내림"; rm -f "$R/dump-pending"
  else echo "db_dump_failed — 내리지 않음(볼륨 그대로). 원인은 $DS/db-dump/manifest.json, 덤프 없이 내리려면 JINDO_DOWN_WITHOUT_DUMP=1"; exit 3
  fi
fi
dc down -v --timeout 60 > "$R/down.log" 2>&1; echo "down exit=$?"
# 서버 로그 받기를 멈춘다(컨테이너가 내려가면 스스로 끝나지만 남았으면 끊는다). 로그 파일은 남긴다(원인 찾기용, 레포 밖).
if [ -n "${LOGD:-}" ]; then
  for f in "$LOGD"/*.pid; do [ -f "$f" ] && { kill "$(cat "$f")" 2>/dev/null || true; rm -f "$f"; }; done
  echo "서버 로그 남김: $LOGD"
fi
[ -f "$R/usage-base.json" ] && python3 -I -B "$I/usage.py" spent
rm -rf "$PRIV" "$R/current.env" "$R/usage-base.json"
n=$(docker ps -q | wc -l); echo "실행 중 컨테이너 $n개"; [ "$n" = 0 ]
