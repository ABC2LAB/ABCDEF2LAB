#!/bin/bash
# 대상 등록 화면의 소유 확인 TXT를 fixture DNS에 게시한다(운영자의 DNS 관리 대신). 사용: dns.sh <화면의 이름> <화면의 값>
set -euo pipefail
. "$(dirname "$0")/env.sh"
TOKEN=$(docker exec "$COMPOSE_PROJECT_NAME-fixture-dns-1" cat /target-tls/control-token)
python3 -I - "$1" "$2" "$TOKEN" "$PRODUCT_DNS_CONTROL_PORT" <<'PY'
import json, sys, urllib.request, urllib.error
name, value, token, port = sys.argv[1:]
req = urllib.request.Request(f"http://127.0.0.1:{port}/control", data=json.dumps({"name": name, "values": [value]}).encode(),
                             headers={"Content-Type": "application/json", "X-Fixture-Control": token}, method="POST")
try:
    with urllib.request.urlopen(req, timeout=20) as r:
        print(json.dumps({"dns_txt": r.status, "name": name}))
except urllib.error.HTTPError as e:
    print(json.dumps({"dns_txt": e.code, "name": name, "hint": "이름은 _abc2lab-challenge.vampi.test 꼴"})); sys.exit(1)
PY
