#!/bin/bash
# chain/crapi_confirm_check.py 회귀 시험(합성 입력, Docker·실제 저널 없음). 읽기 기반 규칙 a~g는 조건마다 그 조건 하나만 깨진
# 입력으로 의심(13)이 나는지, 표식 방식 규칙은 그대로인지, 두 규칙 어디에도 안 맞으면 의심인지 본다.
# 사용: bash tests/test_crapi_confirm_check.sh
set -u
H=$(cd "$(dirname "$0")/.." && pwd)
T=$(mktemp -d); trap 'rm -rf "$T"' EXIT
FAIL=0
expect() {  # expect <기대 종료> <경우>
  local d=$T/$2; mkdir -p "$d"
  python3 -I "$H/tests/crapi_confirm_fixture.py" "$d" "$2" || { echo "FAIL $2: 입력 만들기 실패"; FAIL=1; return; }
  local decl=(); [ -f "$d/declaration.out" ] && decl=(--declaration "$d/declaration.out")
  python3 -I -B "$H/chain/crapi_confirm_check.py" "$d" "${decl[@]}" > "$d/out" 2>&1; local got=$?
  local v; v=$(python3 -I -c 'import json,sys; print(json.load(open(sys.argv[1]))["verdict"])' "$d/out" 2>/dev/null || echo unreadable)
  if [ "$got" = "$1" ]; then echo "ok   $2 (종료 $got, $v)"; else echo "FAIL $2: 기대 $1, 실제 $got ($v) — $(head -c 200 "$d/out")"; FAIL=1; fi
}
expect 0 read_ok
expect 13 a_type_not_declared
expect 13 a_no_declaration
expect 13 b_cross_403
expect 13 b_owner_missing
expect 13 b_body_incomplete
expect 13 b_same_binding
expect 13 b_no_label
expect 13 c_same_identity
expect 13 c_owner_two_identities
expect 13 c_identity_empty
expect 13 d_cross_reads_own
expect 13 e_data_differs
expect 13 e_data_absent
expect 13 f_anonymous_200
expect 13 f_no_anonymous
expect 13 f_anonymous_500
expect 13 f_anonymous_302
expect 13 f_anonymous_no_status
expect 0 f_anonymous_403
expect 13 e_data_reflected
expect 13 g_write
expect 0 g_auth_prep_post
expect 13 g_unknown_login_named_write
expect 0 marker_ok
expect 13 marker_absent
expect 0 no_confirmation
expect 13 mixed_read_broken
[ $FAIL = 0 ] && echo "test_crapi_confirm_check: 전부 통과" || { echo "test_crapi_confirm_check: 실패 있음"; exit 1; }
