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
# 인증 없이 열림(결정안 §3-1·§6): 후보 폴더 이름 candidate-7, 대본 답 기록은 그 위 answers.json(--answered)
expect_anon() {  # expect_anon <기대 종료> <경우> [후보 폴더 이름, 기본 candidate-7]
  local d=$T/$2/${3:-candidate-7}; mkdir -p "$d"
  python3 -I "$H/tests/crapi_confirm_fixture.py" "$d" "$2" || { echo "FAIL $2: 입력 만들기 실패"; FAIL=1; return; }
  local extra=(--declaration "$d/declaration.out"); [ -f "$T/$2/answers.json" ] && extra+=(--answered "$T/$2/answers.json")
  python3 -I -B "$H/chain/crapi_confirm_check.py" "$d" "${extra[@]}" > "$d/out" 2>&1; local got=$?
  local v; v=$(python3 -I -c 'import json,sys; d=json.load(open(sys.argv[1])); print(d["verdict"], d["rule_per_confirmation"])' "$d/out" 2>/dev/null || echo unreadable)
  if [ "$got" = "$1" ]; then echo "ok   $2 (종료 $got, $v)"; else echo "FAIL $2: 기대 $1, 실제 $got ($v) — $(head -c 200 "$d/out")"; FAIL=1; fi
}
expect_anon 0 anon_ok
expect_anon 0 anon_ok candidate-7-answered  # 대본 답 뒤 다시 고른 검토 폴더(real_multi3.sh)
expect_anon 13 anon_ok candidate-17  # 다른 후보 번호면 대본이 답한 후보가 아님(h)
expect_anon 13 anon_not_answered
expect_anon 13 anon_no_answers_file
expect_anon 13 anon_owner_is_cross
expect_anon 13 anon_data_differs
expect_anon 13 anon_data_absent
expect_anon 13 anon_reflected
expect_anon 13 anon_labelled
expect_anon 13 anon_body_incomplete
expect_anon 13 anon_status_401
expect_anon 13 anon_status_302
expect_anon 13 anon_missing
expect_anon 13 anon_cross_missing
expect_anon 13 anon_not_declared
expect_anon 13 anon_write
expect_anon 13 anon_reason_absent
expect_anon 13 anon_rows_missing
expect_anon 13 anon_row_not_confirmed
expect_anon 0 read_ok_with_answers
[ $FAIL = 0 ] && echo "test_crapi_confirm_check: 전부 통과" || { echo "test_crapi_confirm_check: 실패 있음"; exit 1; }
