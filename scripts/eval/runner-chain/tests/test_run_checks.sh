#!/bin/bash
# 유료 회차 전 검사 두 개의 회귀 시험(네트워크·Docker 없이 가짜 입력만): gates/roles_ok.py(역할 진술), gates/key_limit.py(키 남은 한도).
# 둘 다 닫힌 쪽 실패여야 한다 — 실패·빈 출력·모르는 값은 멈춤(종료 3). 사용: bash tests/test_run_checks.sh
set -u
G=$(cd "$(dirname "$0")/../gates" && pwd)
T=$(mktemp -d); trap 'rm -rf "$T"' EXIT
FAIL=0
expect() {  # expect <기대 종료 코드> <설명> <명령...>
  local want=$1 what=$2; shift 2
  "$@" > "$T/last" 2>&1; local got=$?
  if [ "$got" = "$want" ]; then echo "ok   $what (종료 $got)"; else echo "FAIL $what: 기대 $want, 실제 $got — $(head -c 200 "$T/last")"; FAIL=1; fi
}

# --- roles_ok.py
printf '{"accounts": ["rh_tester_a", "rh_tester_b"]}' > "$T/plan.json"
good='{"roles": [{"label": "rh_tester_a", "status": 200, "role": "member", "error": null}, {"label": "rh_tester_b", "status": 200, "role": "member", "error": null}]}'
echo "$good" > "$T/good"; : > "$T/empty"
echo 'Traceback (most recent call last):' > "$T/trace"
echo '{"roles": [{"label": "rh_tester_a", "status": 200, "role": "member"}]}' > "$T/one"
echo '{"roles": [{"label": "rh_tester_a", "status": 200, "role": "member"}, {"label": "rh_tester_b", "status": 302, "role": null}]}' > "$T/redirect"
echo '{"roles": [{"label": "rh_tester_a", "status": 200, "role": "member"}, {"label": "rh_tester_b", "status": 200, "role": "admin"}]}' > "$T/admin"
echo '{"roles": [{"label": "rh_tester_a", "status": 200, "role": "member"}, {"label": "rh_tester_b", "status": 200}]}' > "$T/norole"
echo '{"roles": [{"label": "rh_tester_a", "status": 200, "role": "member"}, {"label": "rh_tester_b", "status": true, "role": "member"}]}' > "$T/boolstatus"
expect 0 "역할: 둘 다 200·member" python3 -I "$G/roles_ok.py" "$T/good" "$T/plan.json" 0
expect 3 "역할: 출력은 좋아도 종료 1" python3 -I "$G/roles_ok.py" "$T/good" "$T/plan.json" 1
expect 3 "역할: 시간 초과(124)" python3 -I "$G/roles_ok.py" "$T/empty" "$T/plan.json" 124
expect 3 "역할: 빈 출력" python3 -I "$G/roles_ok.py" "$T/empty" "$T/plan.json" 0
expect 3 "역할: 예외 traceback" python3 -I "$G/roles_ok.py" "$T/trace" "$T/plan.json" 0
expect 3 "역할: 계정 하나 빠짐" python3 -I "$G/roles_ok.py" "$T/one" "$T/plan.json" 0
expect 3 "역할: 3xx 응답" python3 -I "$G/roles_ok.py" "$T/redirect" "$T/plan.json" 0
expect 3 "역할: member 아님" python3 -I "$G/roles_ok.py" "$T/admin" "$T/plan.json" 0
expect 3 "역할: 역할 칸 없음" python3 -I "$G/roles_ok.py" "$T/norole" "$T/plan.json" 0
expect 3 "역할: status가 숫자 아님" python3 -I "$G/roles_ok.py" "$T/boolstatus" "$T/plan.json" 0
expect 3 "역할: 출력 파일 없음" python3 -I "$G/roles_ok.py" "$T/nofile" "$T/plan.json" 0

# --- key_limit.py (usage.py spent 출력을 표준 입력으로, 그 종료 코드를 인자로)
kl() { printf '%s' "$1" | python3 -I "$G/key_limit.py" "$2" 0.30; }
expect 0 "키: 남은 한도 38.97" kl '{"spent_usd": 0.1, "limit_remaining": 38.97}' 0
expect 3 "키: 조회 실패(종료 1)" kl '' 1
expect 3 "키: 출력은 있어도 종료 1" kl '{"limit_remaining": 38.97}' 1
expect 3 "키: 빈 출력" kl '' 0
expect 3 "키: JSON 아님" kl 'Traceback' 0
expect 3 "키: limit_remaining 없음" kl '{"spent_usd": 0.1}' 0
expect 3 "키: None(한도 없는 키)" kl '{"limit_remaining": null}' 0
expect 3 "키: 숫자 아님" kl '{"limit_remaining": "38"}' 0
expect 3 "키: 기준 이하" kl '{"limit_remaining": 0.30}' 0
expect 3 "키: 음수" kl '{"limit_remaining": -1}' 0

[ $FAIL = 0 ] && echo "test_run_checks: 전부 통과" || { echo "test_run_checks: 실패 있음"; exit 1; }
