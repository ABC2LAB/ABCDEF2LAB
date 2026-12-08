#!/bin/bash
# 이행점검 회차(사용자 12/1 밤): VAmPI vulnerable만 바꾼다. 앱 DB는 볼륨(vampi-db)에 남으므로 /createdb·계정 다시 가입은 하지 않는다.
# 바꾼 뒤 A의 고정 제목 책을 A·B로 읽어 상태 코드로 확인한다(vulnerable=1: B 200, vulnerable=0: B 404, A는 늘 200). 값은 출력하지 않는다.
# 사용: switch_vampi_vuln.sh <0|1>  — 맞으면 0
set -uo pipefail
VULN=${1:?vulnerable 0|1}
. "$(dirname "$0")/../install/env.sh"
VAMPI_VULNERABLE=$VULN dc up -d --force-recreate --no-deps vampi > "$R/switch-vampi.log" 2>&1 || { echo "recreate_failed"; exit 2; }
for i in $(seq 1 30); do
  docker exec "$COMPOSE_PROJECT_NAME-vampi-1" python -c "import urllib.request;urllib.request.urlopen('http://127.0.0.1:5000/',timeout=3)" >/dev/null 2>&1 && break
  sleep 1
done
GOT=$(docker inspect --format '{{range .Config.Env}}{{println .}}{{end}}' "$COMPOSE_PROJECT_NAME-vampi-1" | grep '^vulnerable=' | cut -d= -f2)
echo "vampi env vulnerable=$GOT"
[ "$GOT" = "$VULN" ] || { echo "vulnerable_not_applied"; exit 3; }
OUT=$(python3 -I "$JINDO_HOME/chain/vampi_book.py" check "$COMPOSE_PROJECT_NAME-vampi-1" "$PRIV/login.txt" rh_tester_a rh_tester_b); RC=$?
echo "$OUT"
WANT_B=200; [ "$VULN" = 0 ] && WANT_B=404
python3 -I -c 'import json,sys;d=json.loads(sys.argv[1]);sys.exit(0 if d.get("read_as_a")==200 and d.get("read_as_b")==int(sys.argv[2]) else 1)' "$OUT" "$WANT_B" && [ $RC = 0 ] || { echo "book_bola_state_unexpected (want B $WANT_B)"; exit 4; }
echo "switch_ok vulnerable=$VULN"
