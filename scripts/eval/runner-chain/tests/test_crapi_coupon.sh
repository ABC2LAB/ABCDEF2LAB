#!/bin/bash
# crAPI 쿠폰 시드 점검(chain/crapi_coupon.py) 회귀 시험 — 가짜 crAPI(tests/fake_crapi_coupon.py)와 가짜 docker exec만 쓴다.
# 시드 쿠폰이 200·같은 코드일 때만 0, 그 밖(시드 500·로그인 실패·다른 코드·JSON 아님·exec 실패·계정 없음)은 1.
# 임의 코드 상태는 기록만 하고 판정에 쓰지 않는다. 자격·토큰은 출력에 안 나온다. 사용: bash tests/test_crapi_coupon.sh
set -u
H=$(cd "$(dirname "$0")/.." && pwd)
T=$(mktemp -d); SRV=""
trap '[ -n "$SRV" ] && kill $SRV 2>/dev/null; rm -rf "$T"' EXIT
FAIL=0
export JINDO_DOCKER="python3 -I $H/tests/fake_docker_exec.py" FAKE_CALLS=$T/calls.jsonl JINDO_CRAPI_COUPON_CONFIG=$T/cfg.json
PW="Pw-$(head -c 6 /dev/urandom | od -An -tx1 | tr -d ' \n')"
printf '관리자 줄\n시험 계정 crapi_a: 아이디 a@example.test / 비밀번호 %s\n시험 계정 crapi_b: 아이디 b@example.test / 비밀번호 %s\n' "$PW" "$PW" > "$T/login.txt"
start() {  # start <모드>: 가짜 crAPI를 띄우고 설정 파일을 그 포트로
  [ -n "$SRV" ] && kill $SRV 2>/dev/null && wait $SRV 2>/dev/null
  rm -f "$T/port" "$T/requests.jsonl"
  python3 -I "$H/tests/fake_crapi_coupon.py" "$T/port" "$1" & SRV=$!
  for _ in $(seq 1 50); do [ -s "$T/port" ] && break; sleep 0.1; done
  local p; p=$(cat "$T/port")
  python3 -I -c 'import json,sys; c=json.load(open(sys.argv[1])); c["identity_url"]=c["community_url"]="http://127.0.0.1:"+sys.argv[2]; json.dump(c,open(sys.argv[3],"w"))' \
    "$H/config/crapi-coupon-check.json" "$p" "$T/cfg.json"
}
expect() {  # expect <기대 종료> <설명> <python 조건(d=마지막 JSON 줄)> [라벨]
  local want=$1 what=$2 cond=$3 label=${4:-crapi_a}
  python3 -I "$H/chain/crapi_coupon.py" jindo-runner "$T/login.txt" "$label" > "$T/out" 2>&1; local got=$?
  if [ "$got" != "$want" ]; then echo "FAIL $what: 기대 $want, 실제 $got — $(head -c 300 "$T/out")"; FAIL=1; return; fi
  if grep -q -e "$PW" -e t0k "$T/out"; then echo "FAIL $what: 비밀번호·토큰이 출력에 나옴"; FAIL=1; return; fi
  if python3 -I -c "import json,sys; d=json.loads(open(sys.argv[1]).read().strip().splitlines()[-1]); sys.exit(0 if ($cond) else 1)" "$T/out"; then
    echo "ok   $what (종료 $got)"
  else echo "FAIL $what: 조건 안 맞음 — $(head -c 300 "$T/out")"; FAIL=1; fi
}

start normal
expect 0 "시드 200·같은 코드, 임의 코드 500은 기록만" 'd["seed_ok"] and d["login"]==200 and d["seed"]["status"]==200 and d["random"]["status"]==500'
if python3 -I -c '
import json,sys
rows=[json.loads(l) for l in open(sys.argv[1])]
v=[r for r in rows if r["path"].endswith("validate-coupon")]
sys.exit(0 if len(v)==2 and all(r["auth"] and r["keys"]==["coupon_code"] for r in v) else 1)' "$T/requests.jsonl"; then
  echo "ok   validate-coupon 두 번(시드·임의), 둘 다 A 토큰·본문 coupon_code 하나"; else echo "FAIL 보낸 요청 모양"; FAIL=1; fi
# 회차 기록 밖: 시드 코드가 출력(체인이 결과 폴더에 남기는 crapi-coupon.out)에 안 나오고, 요청은 설정의 대상 내부 주소로만 간다
SEED=$(python3 -I -c 'import json,sys; print(json.load(open(sys.argv[1]))["seed_code"])' "$H/config/crapi-coupon-check.json")
grep -q "$SEED" "$T/out" && { echo "FAIL 시드 코드가 출력에 나옴"; FAIL=1; } || echo "ok   시드 코드가 출력에 안 나옴"
python3 -I -c '
import json,sys
c=json.load(open(sys.argv[1]))
ok = all(c[k].startswith(("http://crapi-identity:","http://crapi-community:")) for k in ("identity_url","community_url")) and "proxy" not in json.dumps(c).lower()
sys.exit(0 if ok else 1)' "$H/config/crapi-coupon-check.json" && echo "ok   기본 주소는 대상 내부 서비스(제품·프록시 안 거침)" || { echo "FAIL 기본 주소"; FAIL=1; }
grep -q -i 'PRODUCT_PORT\|proxy\|/api/product' "$H/chain/crapi_coupon.py" && { echo "FAIL 점검이 제품·프록시 주소를 씀"; FAIL=1; } || echo "ok   점검 대본에 제품 API·프록시 주소 없음"
grep -q '"container": "jindo-runner-crapi-workshop-1"' "$FAKE_CALLS" && echo "ok   workshop 컨테이너 안에서 보냄" || { echo "FAIL 컨테이너 이름"; FAIL=1; }

start random_200
expect 0 "임의 코드가 200이어도 시드만 보고 통과(임의 코드는 판정에 안 씀)" 'd["seed_ok"] and d["random"]["status"]==200'
start seed_missing
expect 1 "시드도 500 → 멈춤" 'not d["seed_ok"] and d["seed"]["status"]==500'
start login_fail
expect 1 "로그인 401 → 쿠폰 요청 안 함·멈춤" 'd["login"]==401 and "seed" not in d and not d["seed_ok"]'
start wrong_code
expect 1 "200인데 응답 코드가 시드와 다름 → 멈춤" 'd["seed"]["status"]==200 and d["seed"]["code_matches"] is False'
start not_json
expect 1 "200인데 JSON 아님 → 멈춤" 'd["seed"]["code_matches"] is False'
start error_echo
expect 1 "500인데 본문에 보낸 코드가 있음 → 멈춤(상태도 봄)" 'd["seed"]["status"]==500 and d["seed"]["code_matches"] is True'
start normal
FAKE_EXEC_RC=1 expect 1 "출력은 좋은데 exec 종료 1 → 멈춤" 'd["error"]=="exec_failed" and d["rc"]==1'
start normal
expect 1 "login.txt에 라벨 없음 → 멈춤" 'd["error"]=="account_missing"' crapi_z
FAKE_EXEC_FAIL=1 expect 1 "컨테이너 exec 실패 → 멈춤(stderr 줄 수만)" 'd["error"]=="exec_failed" and d["rc"]==1'
JINDO_CRAPI_COUPON_CONFIG=$H/config/crapi-coupon-check.json python3 -I -c '
import json,sys; c=json.load(open(sys.argv[1])); sys.exit(0 if c["seed_code"] and c["community_url"].startswith("http://crapi-community:") else 1)' "$H/config/crapi-coupon-check.json" \
  && echo "ok   기본 설정: 시드 코드·내부 community 주소" || { echo "FAIL 기본 설정"; FAIL=1; }

# 체인: 주문 준비 뒤·선언 전에 부르고, 실패면 exit 3
M=$H/chain/real_multi3.sh
if python3 -I -c '
import sys
t=open(sys.argv[1],encoding="utf-8").read()
o=t.find("crapi_order.py $PROJ"); c=t.find("crapi_coupon.py $PROJ"); d=t.find("crapi_declaration.py $PROJ")
sys.exit(0 if 0 <= o < c < d else 1)' "$M"; then echo "ok   체인: 주문 준비 뒤·선언 전"; else echo "FAIL 체인 자리"; FAIL=1; fi
grep -q 'crapi_coupon_seed_not_200 — 멈춤.*exit 3' "$M" && echo "ok   체인: 시드 실패면 exit 3" || { echo "FAIL 체인 멈춤 없음"; FAIL=1; }

[ $FAIL = 0 ] && echo "test_crapi_coupon: 전부 통과" || { echo "test_crapi_coupon: 실패 있음"; exit 1; }
