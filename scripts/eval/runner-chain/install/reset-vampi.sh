#!/bin/bash
# 다음 점검 전 대상 리셋(리셋 확인 진술이 사실이 되게): VAmPI 컨테이너를 새로 만들고(앱 DB 초기화, 지난 E③ 시험 책이 없어짐)
# /createdb로 테이블을 다시 만든 뒤, login.txt의 시험 계정 둘(rh_accounts.py, 비관리자·24자 비밀번호)을 같은 값으로 다시
# 가입시키고 로그인되는지 본다. 값은 출력하지 않는다.
set -euo pipefail
. "$(dirname "$0")/env.sh"
dc up -d --force-recreate --no-deps vampi > "$R/reset.log" 2>&1
for i in $(seq 1 30); do
  docker exec "$COMPOSE_PROJECT_NAME-vampi-1" python -c "import urllib.request;urllib.request.urlopen('http://127.0.0.1:5000/',timeout=3)" >/dev/null 2>&1 && break
  sleep 1
done
python3 -I - "$PRIV/login.txt" "$COMPOSE_PROJECT_NAME-vampi-1" "$I" <<'PY'
import json, sys
sys.path.insert(0, sys.argv[3])
from rh_accounts import read_accounts, register_and_login, vampi
path, container = sys.argv[1:3]
accounts = read_accounts(path)
out = {"createdb": vampi(container, "/createdb")[0], "accounts": len(accounts), **register_and_login(container, accounts)}
print(json.dumps({"vampi_reset": "recreated", "users": out}))
sys.exit(0 if len(accounts) == 2 and all(v == 200 for k, v in out.items() if k != "accounts") else 1)
PY
