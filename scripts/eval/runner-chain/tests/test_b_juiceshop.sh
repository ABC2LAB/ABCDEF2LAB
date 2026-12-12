#!/bin/bash
# Juice Shop 계정 대본 시험(감독 D-62·D-64, 가짜 docker = tests/fake_docker_bimg.py, 진짜 Docker·모델 호출 없음):
#   b/target_images.py juiceshop — users.yml 끝에 시험 계정 둘을 덧붙여 굽고(원래 항목 그대로·겹치면 멈춤), 망 없이 띄워 확인,
#     라벨의 계정 지문까지 맞아야 남김(실패면 새 태그 지움), 컨테이너·작업 폴더 지움, 값이 화면·기록에 안 나옴
#   b/juiceshop_accounts_match.py — B 이미지 계정 지문과 지금 자격 파일이 같으면 0, 바뀌었으면 1, 못 읽으면 2(값·지문 출력 없음)
#   b/needed_images.py — 고른 대상 이미지만 본다(Juice Shop 이미지가 없어도 VAmPI 준비는 됨)
#   install/prep_juiceshop.py --accounts-only — 자격 파일을 처음에 0600으로 만들고 가입·확인, 실패면 1, 값 출력 없음
#   install/juiceshop_js.ok — 로그인·신원 이메일·토큰 이메일·역할 중 하나라도 틀리면 거짓
# 사용: bash tests/test_b_juiceshop.sh
set -u
H=$(cd "$(dirname "$0")/.." && pwd)
REPO=$(git -C "$H" rev-parse --show-toplevel)
T=$(mktemp -d); trap 'rm -rf "$T"' EXIT
FAIL_N=0
ok() { echo "ok   $1"; }
bad() { echo "FAIL $1"; FAIL_N=1; }
mkdir -p "$T/bin"
printf '#!/bin/bash\nexec python3 -I %q "$@"\n' "$H/tests/fake_docker_bimg.py" > "$T/bin/docker"; chmod +x "$T/bin/docker"
SECRETS=$T/secrets; install -d -m 700 "$SECRETS"
# 계정 값은 화면·기록에 나오면 안 되므로 눈에 띄는 글자로 만든다
write_accounts() {
  ( umask 077; cat > "$SECRETS/juiceshop-accounts.json" <<EOF
{"juiceshop_a": {"email": "zz.js.a@example.com", "password": "zzJsPwA#1${1:-}", "security_answer": "zzAnsA"},
 "juiceshop_b": {"email": "zz.js.b@example.com", "password": "zzJsPwB#2", "security_answer": "zzAnsB"}}
EOF
  ); chmod 600 "$SECRETS/juiceshop-accounts.json"
}
write_accounts
VALUES='zz\.js\.|zzJsPw|zzAns'
FROM=$(python3 -I -c 'import json,sys; print(json.load(open(sys.argv[1]+"/b/image_build.json"))["juiceshop"]["from"])' "$H")
OUT_REF=$(python3 -I -c 'import json,sys; print(json.load(open(sys.argv[1]+"/b/images.json"))["target(juiceshop)"])' "$H")
USERS_PATH=$(python3 -I -c 'import json,sys; print(json.load(open(sys.argv[1]+"/b/image_build.json"))["juiceshop"]["users_path"])' "$H")
# 가짜 원래 사용자 목록(실제 내용 아님): 키·이메일이 다른 두 항목
ORIG_USERS='- email: "fake.admin"
  password: "fake-admin-pw"
  key: "fakeAdmin"
  role: "admin"
  securityQuestion:
    id: 2
    answer: "fake"
- email: "fake.user@example.org"
  customDomain: true
  password: "fake-user-pw"
  key: "fakeUser"
  role: "customer"'
reset_fake() { rm -rf "$T/fake" "$T/runs"; mkdir -p "$T/fake"; echo "$FROM" > "$T/fake/images.txt"; printf '%s' "${1:-$ORIG_USERS}" > "$T/fake/juice-users.yml"; }
run_case() {
  PATH="$T/bin:$PATH" FAKE_DIR=$T/fake JINDO_HOME=$H JINDO_REPO=$REPO JINDO_RUNS=$T/runs JINDO_SECRETS=$SECRETS \
    python3 -I "$H/b/target_images.py" "$@" > "$T/out" 2>&1
}
match_case() {  # match_case <참조> → 종료 코드, 화면은 $T/mout
  PATH="$T/bin:$PATH" FAKE_DIR=$T/fake JINDO_HOME=$H JINDO_REPO=$REPO JINDO_RUNS=$T/runs JINDO_SECRETS=$SECRETS \
    python3 -I "$H/b/juiceshop_accounts_match.py" "$@" > "$T/mout" 2>&1
}
calls() { python3 -I -c 'import json,sys
for l in open(sys.argv[1]): print(" ".join(json.loads(l)["args"]))' "$T/fake/calls.jsonl"; }
has_image() { grep -qxF "$1" "$T/fake/images.txt"; }
no_values() { ! grep -qE "$VALUES" "$T/out" && ! grep -rqE "$VALUES" "$T/runs/b/target-images/"*.json "$T/runs/b/target-images/"*.log 2>/dev/null; }
no_work() { [ -z "$(ls -d "$T/runs/b/target-images/work-"* 2>/dev/null)" ]; }
safe() { echo "$1" | tr '/:' '__'; }

# ---- 파생 이미지 만들기
reset_fake; run_case juiceshop; rc=$?
if [ $rc = 0 ] && has_image "$OUT_REF" && calls | grep -q "^create --name jindo-bimg-juiceshop --network none $FROM$" \
   && calls | grep -q "^cp jindo-bimg-juiceshop:$USERS_PATH -$" \
   && calls | grep -q "^run -d --name jindo-bimg-juiceshop-check --network none $OUT_REF$" \
   && calls | grep -q '^rm -f jindo-bimg-juiceshop$' && calls | grep -q '^rm -f jindo-bimg-juiceshop-check$' \
   && ! calls | grep -qE '^(start|commit) ' && no_values && no_work && [ -f "$T/runs/b/target-images/juiceshop.json" ]; then
  ok "juiceshop 통과 → 실행 안 한 컨테이너에서 꺼내 굽고 망 없이 확인·컨테이너·작업 폴더 지움·값 안 나옴"
else bad "juiceshop 통과 rc=$rc"; sed -n 1,20p "$T/out"; fi
python3 -I - "$T/fake" "$(safe "$OUT_REF")" "$FROM" "$USERS_PATH" "$SECRETS/juiceshop-accounts.json" "$H" <<'PY' \
  && ok "구운 users.yml = 원래 항목 그대로 + 자격 파일 계정 둘(customer·가입 계정과 같은 lastLoginIp), Dockerfile·라벨 지문" || bad "구운 내용"
import json, sys, yaml
d, tag, base, path, secrets, home = sys.argv[1:7]
sys.path.insert(0, home + "/install")
import juiceshop_js as js
users = yaml.safe_load(open(f"{d}/users-{tag}.yml"))
orig = yaml.safe_load(open(f"{d}/juice-users.yml"))
acc = json.load(open(secrets))
assert users[:len(orig)] == orig and len(users) == len(orig) + 2, len(users)
for row, label, key in zip(users[len(orig):], ("juiceshop_a", "juiceshop_b"), ("jindoTesterA", "jindoTesterB")):
    a = acc[label]
    assert row == {"email": a["email"], "customDomain": True, "key": key, "password": a["password"], "role": "customer",
                   "lastLoginIp": "0.0.0.0", "securityQuestion": {"id": 1, "answer": a["security_answer"]}}, row
lines = open(f"{d}/Dockerfile-{tag}").read().splitlines()
assert lines == [f"FROM {base}", f"COPY --chown=65532:0 users.yml {path}", f'LABEL {js.LABEL}="{js.fingerprint(acc)}"'], lines
assert open(f"{d}/context-{tag}.txt").read().split() == ["Dockerfile", "users.yml"]
PY
n_before=$(wc -l < "$T/fake/calls.jsonl"); run_case juiceshop; rc=$?
[ $rc = 0 ] && ! calls | tail -n +$((n_before + 1)) | grep -qE '^(create|build|run) ' && grep -q '"step": "exists"' "$T/out" \
  && ok "juiceshop 이미 있음 → 건너뜀" || bad "juiceshop 이미 있음 rc=$rc"

# ---- 계정 일치(O 자격 파일 대 B 이미지 라벨)
match_case "$OUT_REF"; rc=$?
[ $rc = 0 ] && grep -q '"juiceshop_accounts_match": true' "$T/mout" && ! grep -qE "$VALUES|[0-9a-f]{64}" "$T/mout" \
  && ok "계정 일치 → 0·지문·값 출력 없음" || { bad "계정 일치 rc=$rc"; cat "$T/mout"; }
ID=$(PATH="$T/bin:$PATH" FAKE_DIR=$T/fake docker image inspect --format '{{.Id}}' "$OUT_REF")
match_case "$ID" --out "$T/match.json"; rc=$?
[ $rc = 0 ] && [ "$(stat -c %a "$T/match.json")" = 600 ] && grep -q '"juiceshop_accounts_match": true' "$T/match.json" \
  && ok "내용 ID로도 일치·--out 0600" || bad "내용 ID 일치 rc=$rc"
write_accounts X; match_case "$OUT_REF"; rc=$?; write_accounts
[ $rc = 1 ] && grep -q '"juiceshop_accounts_match": false' "$T/mout" && ! grep -qE "$VALUES" "$T/mout" \
  && ok "빌드 뒤 비밀번호가 바뀜 → 1(어긋남)" || bad "비밀번호 바뀜 rc=$rc"
FAIL=juice_label match_case "$OUT_REF"; rc=$?
[ $rc = 1 ] && ok "라벨이 다른 지문 → 1" || bad "라벨 다름 rc=$rc"
match_case "no-such:image"; rc=$?
[ $rc = 2 ] && grep -q image_unreadable "$T/mout" && ok "이미지 없음 → 2" || bad "이미지 없음 rc=$rc"
match_case; rc=$?
[ $rc = 2 ] && ok "인자 없음 → 2" || bad "인자 없음 rc=$rc"

# ---- 실패하면 새 태그·컨테이너·작업 폴더가 안 남는다
reset_fake; FAIL=juice_check run_case juiceshop; rc=$?
[ $rc = 3 ] && ! has_image "$OUT_REF" && calls | grep -q "^image rm $OUT_REF" && grep -q juiceshop_check_login_failed "$T/out" \
  && calls | grep -q '^rm -f jindo-bimg-juiceshop-check$' && no_work && no_values && ok "확인 로그인 실패 → 3·새 태그 지움" || bad "확인 실패 rc=$rc"
reset_fake; FAIL=juice_label run_case juiceshop; rc=$?
[ $rc = 3 ] && ! has_image "$OUT_REF" && grep -q juiceshop_label_mismatch "$T/out" && no_work && ok "라벨 지문 다름 → 3·새 태그 지움" || bad "라벨 rc=$rc"
reset_fake; FAIL=juice_cp run_case juiceshop; rc=$?
[ $rc = 3 ] && ! calls | grep -q '^build ' && calls | grep -q '^rm -f jindo-bimg-juiceshop$' && no_work && ok "원래 목록 못 꺼냄 → 3·안 구움" || bad "cp 실패 rc=$rc"
for case in email key; do
  if [ $case = email ]; then extra='
- email: "zz.js.b@example.com"
  password: "x"
  key: "other"'; else extra='
- email: "other@example.org"
  password: "x"
  key: "jindoTesterA"'; fi
  reset_fake "$ORIG_USERS$extra"; run_case juiceshop; rc=$?
  [ $rc = 3 ] && grep -q juiceshop_user_overlap "$T/out" && ! calls | grep -q '^build ' && no_values && no_work \
    && ok "원래 목록과 $case 겹침 → 3·안 구움" || { bad "$case 겹침 rc=$rc"; sed -n 1,5p "$T/out"; }
done
reset_fake 'admin: {email: x}'; run_case juiceshop; rc=$?
[ $rc = 3 ] && grep -q juiceshop_users_not_list "$T/out" && ! calls | grep -q '^build ' && ok "원래 파일이 목록이 아님 → 3" || bad "목록 아님 rc=$rc"
reset_fake; chmod 644 "$SECRETS/juiceshop-accounts.json"; run_case juiceshop; rc=$?; chmod 600 "$SECRETS/juiceshop-accounts.json"
[ $rc = 3 ] && grep -q accounts_file_mode "$T/out" && ! calls | grep -qE '^(create|run) ' && ok "자격 파일 0644 → 3·안 띄움" || bad "권한 rc=$rc"
reset_fake; : > "$T/fake/images.txt"; run_case juiceshop; rc=$?
[ $rc = 3 ] && grep -q base_image_missing "$T/out" && ! calls | grep -qE '^(create|run) ' && ok "고정 이미지 없음 → 3" || bad "기준 없음 rc=$rc"
# 원래 파일 끝에 줄바꿈이 없어도 덧붙인 목록이 바르다
reset_fake "$(printf '%s' "$ORIG_USERS")"; run_case juiceshop; rc=$?
[ $rc = 0 ] && ok "끝 줄바꿈 없는 원래 파일 → 통과" || bad "끝 줄바꿈 rc=$rc"

# ---- 고른 대상 이미지만 본다
printf '%s\n' "target(vampi) fake/vampi:t sha256:$(printf 'a%.0s' $(seq 64))" "target(juiceshop) $OUT_REF MISSING" > "$T/ids.txt"
python3 -I "$H/b/needed_images.py" "$H/b/targets.json" "$T/ids.txt" vampi > "$T/nout"; rc=$?
[ $rc = 0 ] && ok "VAmPI만 고름 → Juice Shop 이미지 없어도 0" || bad "VAmPI만 rc=$rc"
python3 -I "$H/b/needed_images.py" "$H/b/targets.json" "$T/ids.txt" vampi juiceshop > "$T/nout"; rc=$?
[ $rc = 1 ] && grep -qx 'MISSING target(juiceshop)' "$T/nout" && ok "Juice Shop 고름·이미지 없음 → 1" || bad "Juice Shop 없음 rc=$rc"
python3 -I "$H/b/needed_images.py" "$H/b/targets.json" "$T/ids.txt" crapi > "$T/nout"; rc=$?
[ $rc = 1 ] && [ "$(grep -c '^MISSING ' "$T/nout")" = 8 ] && ok "crAPI 고름 → 대상·보조 서비스 여덟 다 봄" || bad "crAPI rc=$rc $(grep -c '^MISSING ' "$T/nout")"
python3 -I "$H/b/needed_images.py" "$H/b/targets.json" "$T/ids.txt" dvwa > "$T/nout"; rc=$?
[ $rc = 2 ] && grep -q unknown_target:dvwa "$T/nout" && ok "모르는 대상 → 2" || bad "모르는 대상 rc=$rc"

# ---- O 가입 대본(리셋 뒤 계정만)
S2=$T/secrets2; install -d -m 700 "$S2"; mkdir -p "$T/state"
prep() { PATH="$T/bin:$PATH" FAKE_DIR=$T/fake JINDO_HOME=$H JINDO_REPO=$REPO JINDO_RUNS=$T/runs JINDO_SECRETS=$S2 JINDO_STATE=$T/state \
  JINDO_PROJECT=jindo-test JUICESHOP_READY_SECONDS=1 python3 -I "$H/install/prep_juiceshop.py" --accounts-only > "$T/pout" 2>&1; }
reset_fake; prep; rc=$?
VALS2=$(python3 -I -c 'import json,re,sys; d=json.load(open(sys.argv[1])); print("|".join(re.escape(v) for a in d.values() for v in a.values()))' "$S2/juiceshop-accounts.json" 2>/dev/null)
[ $rc = 0 ] && [ "$(stat -c %a "$S2/juiceshop-accounts.json")" = 600 ] && [ -n "$VALS2" ] && ! grep -qE "$VALS2" "$T/pout" \
  && calls | grep -q '^exec -i jindo-test-juiceshop-1 /nodejs/bin/node -e // jindo:juiceshop-accounts' && [ ! -e "$T/state/private/login.txt" ] \
  && ok "가입 대본: 자격 파일 0600으로 만들고 가입·확인, 값 출력 없음, login.txt 안 만듦" || { bad "가입 대본 rc=$rc"; cat "$T/pout"; }
cp "$S2/juiceshop-accounts.json" "$T/acc-before.json"; reset_fake; prep; rc=$?
[ $rc = 0 ] && cmp -s "$S2/juiceshop-accounts.json" "$T/acc-before.json" && ok "자격 파일 있으면 그대로 씀(리셋마다 같은 계정)" || bad "자격 파일 재사용 rc=$rc"
reset_fake; FAIL=juice_register prep; rc=$?
[ $rc = 1 ] && ok "가입 실패 → 1" || bad "가입 실패 rc=$rc"
reset_fake; FAIL=juice_check prep; rc=$?
[ $rc = 1 ] && ok "가입 뒤 로그인 실패 → 1" || bad "로그인 실패 rc=$rc"

# ---- 확인 판정(ok)
python3 -I - "$H/install" <<'PY' && ok "확인 판정: 역할·신원 이메일·토큰 이메일·보안 답·계정 수 하나만 틀려도 거짓" || bad "확인 판정"
import copy, sys
sys.path.insert(0, sys.argv[1])
import juiceshop_js as js
row = {"register": 201, "user_id": True, "security_answer": 201, "login": 200, "token": True, "identity": 200,
       "identity_email_matches": True, "token_email_matches": True, "role_matches": True}
good = {"ready": True, "accounts": {"a": dict(row), "b": dict(row)}}
assert js.ok(good, ["a", "b"], register=True) and js.ok(good, ["a", "b"], register=False)
for key, value in (("role_matches", False), ("identity_email_matches", False), ("token_email_matches", False), ("login", 401),
                   ("identity", 401), ("token", False)):
    bad = copy.deepcopy(good); bad["accounts"]["b"][key] = value
    assert not js.ok(bad, ["a", "b"], register=False), key
bad = copy.deepcopy(good); del bad["accounts"]["b"]["security_answer"]
assert js.ok(bad, ["a", "b"], register=False) and not js.ok(bad, ["a", "b"], register=True)
assert not js.ok(good, ["a", "b", "c"], register=False) and not js.ok({"ready": False}, ["a"], register=False)
assert not js.ok(dict(good, ready=None), ["a", "b"], register=False)
fp = js.fingerprint({"a": {"email": "e", "password": "p", "security_answer": "x"}})
assert fp != js.fingerprint({"a": {"email": "e", "password": "q", "security_answer": "x"}})
assert fp != js.fingerprint({"a": {"email": "e2", "password": "p", "security_answer": "x"}})
assert fp != js.fingerprint({"a": {"email": "e", "password": "p", "security_answer": "x"}}, role="admin")
assert fp == js.fingerprint({"a": {"email": "e", "password": "p", "security_answer": "other"}})  # 보안 답은 견주지 않음
PY
# ---- 응답 모양 판정(chain/juiceshop_shapes.judge): 선언대로 읽히는지만, 하나만 어긋나도 이름이 남음
python3 -I - "$H/chain" "$H" <<'PY' && ok "응답 모양 판정: 신원·익명 막힘·소유자 칸·소유자 전용 칸 비었는지·비밀번호 칸 하나만 틀려도 어긋남" || bad "응답 모양 판정"
import copy, sys
sys.path.insert(0, sys.argv[1])
import juiceshop_shapes as s
acc = {"login": 200, "identity": 200, "identity_content_type": "application/json", "identity_email_matches": True, "user_id_in_token": True}
read = {"status": 200, "content_type": "application/json", "data": True, "owner_matches": True, "createdAt": True, "lastLoginIp": True,
        "password_field": False}
good = {"accounts": {"a": dict(acc), "b": dict(acc)}, "identity_anonymous": 401, "owner_read": dict(read),
        "cross_read": dict(read, owner_matches=True), "anonymous_read": 401}
assert s.judge(good) == []
assert s.judge(dict(good, cross_read=dict(read, status=403))) == []   # 교차 읽기 열림 여부는 판정 안 함
cases = [(("accounts", "b", "identity_email_matches"), False, "identity:b"), (("accounts", "a", "identity_content_type"), "text/html", "identity:a"),
         (("accounts", "a", "user_id_in_token"), False, "identity:a"), (("identity_anonymous",), 200, "identity_anonymous_not_blocked"),
         (("owner_read", "lastLoginIp"), False, "owner_read"), (("owner_read", "createdAt"), False, "owner_read"),
         (("owner_read", "owner_matches"), False, "owner_read"), (("owner_read", "content_type"), "text/html", "owner_read"),
         (("owner_read", "password_field"), True, "owner_read_has_password_field")]
for path, value, want in cases:
    r = copy.deepcopy(good); node = r
    for k in path[:-1]:
        node = node[k]
    node[path[-1]] = value
    assert s.judge(r) == [want], (path, s.judge(r))
assert "owner_read" in s.judge({k: v for k, v in good.items() if k != "owner_read"})
PY
[ $FAIL_N = 0 ] && echo "test_b_juiceshop: 전부 통과" || { echo "test_b_juiceshop: 실패 있음"; exit 1; }
