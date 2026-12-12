#!/bin/bash
# Juice Shop 리셋(감독 D-62: 회차 전에는 컨테이너를 새로 띄워 리셋): juiceshop 컨테이너를 새로 만든다 — Juice Shop은 시작할 때 DB
# (SQLite·메모리 저장소)를 새로 채우므로 지난 회차의 쓰기가 다 없어진다. 가입 계정도 사라지므로 같은 자격($JINDO_SECRETS/juiceshop-accounts.json)
# 으로 다시 가입시키고 로그인·신원 확인(GET /rest/2fa/status)이 되는지 본다(prep_juiceshop.py --accounts-only). 값은 출력하지 않는다.
# 제품 쪽(대상 등록·시험 계정 등록·선언)은 그대로다. 회차 도중에는 부르지 않는다(체인이 회차 시작 전에만 부름).
# 사용: install/reset-juiceshop.sh      종료 0 = 리셋·계정 확인 통과
set -euo pipefail
. "$(dirname "$0")/env.sh"
dc up -d --force-recreate --no-deps juiceshop > "$R/reset-juiceshop.log" 2>&1
python3 -I -B "$I/prep_juiceshop.py" --accounts-only
