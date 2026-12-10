#!/bin/bash
# 원본(B) 대본 시험(합성 입력, Docker·모델 호출 없음): b/config.py가 세 대상 설정을 만들고 검사를 통과하는지, 계정 값이 표준 출력에
# 안 나오고 설정 파일(0600)에만 들어가는지, 입력이 모자라면 멈추는지, b/run.sh 모의 진행(DRY=1)이 B 한 번 순서로 끝나는지 본다.
# 사용: bash tests/test_b_config.sh
set -u
H=$(cd "$(dirname "$0")/.." && pwd)
REPO=$(git -C "$H" rev-parse --show-toplevel)
T=$(mktemp -d); trap 'rm -rf "$T"' EXIT
FAIL=0
ok() { echo "ok   $1"; }
bad() { echo "FAIL $1"; FAIL=1; }
config() {  # config <폴더> <대상> → 종료 코드, 출력은 <폴더>/<대상>.out
  python3 -I -B "$H/b/config.py" --tree "$REPO" --fill "$2/fill.json" --image-ids "$2/image-ids.txt" --secrets "$1/secrets" \
    --target "$3" --out "$2/$3" --model test/model > "$2/$3.out" 2>&1
}
D=$T/ok; S=$(python3 -I "$H/tests/b_config_fixture.py" "$D")
for t in vampi crapi nodegoat; do
  config "$D" "$S" "$t"; rc=$?
  if [ $rc = 0 ] && grep -q '^config-ok' "$S/$t.out"; then ok "$t 설정·검사 통과"; else bad "$t 설정 rc=$rc $(tail -c 300 "$S/$t.out")"; fi
  grep -q 'fake-.*-pw' "$S/$t.out" && bad "$t 계정 비밀번호가 표준 출력에 나옴" || ok "$t 비밀번호 출력 없음"
  [ "$(stat -c %a "$S/$t/runner.json")" = 600 ] && ok "$t runner.json 0600" || bad "$t runner.json 권한"
  python3 -I - "$S/$t/runner.json" "$t" <<'EOF' && ok "$t 목적·계정 문장·보조 서비스" || bad "$t 설정 칸"
import json, sys
d, t = json.load(open(sys.argv[1])), sys.argv[2]
desc = d["task"]["description"]
assert d["purpose"] == "wiring_check", d["purpose"]
assert "Registered test accounts:" in desc and desc.count("(username ") == 2
assert "observer_password_file" not in d["split"]
assert d["preservation"]["series_ref"] == f"b3-{t}-20990101"
stack = d.get("target_stack")
want = {"vampi": None, "crapi": 7, "nodegoat": 1}[t]
assert (stack is None) if want is None else len(stack["services"]) == want, stack
assert (d["state"] is not None) == (t == "vampi")
EOF
  # 작업 생성 검사(plan_task → task_request)까지 거친다 — 12/10 밤 B crAPI가 이메일 계정 아이디로 task_target_mismatch에
  # 멈춘 것을 설정 검사만으로는 못 잡았다(회귀 시험). 계정 아이디는 task_account_ids에 있어야 하고 작업 글에 그대로 있다.
  out=$(python3 -I -B "$H/tests/b_task_check.py" "$REPO" "$S/$t/runner.json" 2>&1)
  [ "$out" = task-ok ] && ok "$t 작업 생성 검사 통과" || bad "$t 작업 생성 검사: $out"
  python3 -I -c 'import json,sys; d=json.load(open(sys.argv[1])); assert d["task_account_ids"] and all(a in d["task"]["description"] for a in d["task_account_ids"])' \
    "$S/$t/runner.json" && ok "$t 계정 아이디 목록이 작업 글과 맞음" || bad "$t task_account_ids"
done
# 이메일 계정(crAPI)은 계정 아이디 목록이 없으면 거부된다 — 이 시험이 그 경우를 실제로 잡는다는 확인
out=$(python3 -I -B "$H/tests/b_task_check.py" "$REPO" "$S/crapi/runner.json" --without-account-ids 2>&1)
[ "$out" = task-refused:task_target_mismatch ] && ok "crapi 계정 아이디 목록 없으면 작업 생성 거부" || bad "crapi 목록 없음: $out"
python3 -I -c 'import json,sys; d=json.load(open(sys.argv[1])); assert d["environment"]["llm"]["model"]=="test/model"' "$S/vampi/profile.local.json" \
  && ok "프로파일 사본 모델만 바뀜" || bad "프로파일 모델"
# 입력이 모자라면 멈춘다(설정 파일을 만들지 않음)
for case in crapi_image_missing:crapi:image_missing vampi_image_missing:vampi:image_missing vampi_one_account:vampi:accounts_missing vampi_space_password:vampi:accounts_missing; do
  name=${case%%:*}; rest=${case#*:}; t=${rest%%:*}; want=${rest#*:}
  D=$T/$name; S=$(python3 -I "$H/tests/b_config_fixture.py" "$D" "$name")
  config "$D" "$S" "$t"; rc=$?
  if [ $rc != 0 ] && grep -q "$want" "$S/$t.out" && [ ! -f "$S/$t/runner.json" ]; then ok "$name → 멈춤($want)"; else bad "$name rc=$rc $(tail -c 200 "$S/$t.out")"; fi
done
D=$T/ok; S=$D/b-20990101
config "$D" "$S" juiceshop; rc=$?
[ $rc != 0 ] && grep -q unknown_target "$S/juiceshop.out" && ok "모르는 대상 → 멈춤" || bad "모르는 대상 rc=$rc"
# 모의 진행: 준비된 세션을 가리키는 current.json으로 run.sh DRY=1 → 세션 요약이 B 한 번
printf '{"ours":"x","base":"y","tree":"%s","session":"%s","target":"vampi","model":"m"}' "$REPO" "$S/vampi" > "$S/vampi/current.json"
printf '{"session":"%s","tree":"%s"}' "$S" "$REPO" > "$D/current.json"
: > "$S/manifest-template.json"
JINDO_RUNS=$D/runs JINDO_SECRETS=$D/secrets B_CURRENT=$D/current.json DRY=1 bash "$H/b/run.sh" vampi > "$D/dry.out" 2>&1; rc=$?
if [ $rc = 0 ] && grep -q '"event": "summary".*"order": \["B"\].*"complete": true' "$D/dry.out"; then ok "run.sh 모의 진행 B 한 번"; else bad "run.sh DRY rc=$rc $(tail -c 300 "$D/dry.out")"; fi
JINDO_RUNS=$D/runs B_CURRENT=$T/none.json bash "$H/b/run.sh" vampi > "$D/noprep.out" 2>&1; rc=$?
[ $rc = 2 ] && grep -q 'prepare.sh 먼저' "$D/noprep.out" && ok "준비 없으면 run.sh 멈춤" || bad "run.sh 준비 없음 rc=$rc"
find "$H" -name __pycache__ -prune -exec rm -rf {} + 2>/dev/null
[ $FAIL = 0 ] && echo "test_b_config: 전부 통과" || { echo "test_b_config: 실패 있음"; exit 1; }
