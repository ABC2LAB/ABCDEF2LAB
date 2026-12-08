#!/bin/bash
# b/target_images.py 시험(가짜 docker = tests/fake_docker_bimg.py, 진짜 Docker·모델 호출 없음).
# 실제 레포의 리허설 overlay·레포 crAPI overlay·b/images.json·b/image_build.json·chain/crapi_vehicle.py를 그대로 쓴다.
# 본다: 만들 이미지가 있으면 건너뜀 · 계정 파일 권한 · 가입/확인 실패면 커밋·DB 이미지가 안 남음 · 실패해도 컨테이너·스택을 내림
#       · 구운 환경 = 리허설에만 있는 이름(레포 overlay 이름은 안 구움) · identity에 서명 키 · 스택은 내부 망만·포트 없음
#       · 확인 스택은 씨앗 덤프 이미지를 씀 · 화면 출력·결과 기록에 계정 값이 없음 · 작업 폴더가 지워짐
# 사용: bash tests/test_b_target_images.sh
set -u
H=$(cd "$(dirname "$0")/.." && pwd)
REPO=$(git -C "$H" rev-parse --show-toplevel)
T=$(mktemp -d); trap 'rm -rf "$T"' EXIT
FAIL_N=0
ok() { echo "ok   $1"; }
bad() { echo "FAIL $1"; FAIL_N=1; }
mkdir -p "$T/bin" "$T/keys"
printf '#!/bin/bash\nexec python3 -I %q "$@"\n' "$H/tests/fake_docker_bimg.py" > "$T/bin/docker"; chmod +x "$T/bin/docker"
echo fake-key > "$T/keys/jwks.json"
SECRETS=$T/secrets; install -d -m 700 "$SECRETS/b-accounts"
# 계정 값은 화면·기록에 나오면 안 되므로 눈에 띄는 글자로 만든다
cat > "$SECRETS/b-accounts/vampi.json" <<'EOF'
{"rh_tester_a": {"username": "zzUserAlpha", "password": "zzPwAlpha#1"}, "rh_tester_b": {"username": "zzUserBeta", "password": "zzPwBeta#2"}}
EOF
cat > "$SECRETS/b-accounts/crapi.json" <<'EOF'
{"crapi_a": {"name": "zzName A", "email": "zz.mail.a@example.com", "number": "9000000001", "password": "zzPwCa#1"},
 "crapi_b": {"name": "zzName B", "email": "zz.mail.b@example.com", "number": "9000000002", "password": "zzPwCb#2"}}
EOF
chmod 600 "$SECRETS/b-accounts/"*.json
VALUES='zzUserAlpha|zzPwAlpha|zzUserBeta|zzPwBeta|zz\.mail|zzPwC|9000000001|9000000002|zzName'
# 기준 이미지(가짜 docker에 '있음'): VAmPI 기준, 리허설 overlay의 crAPI 이미지, 손대지 않는 게이트웨이
BASES=$(python3 -I - "$H" <<'PY'
import json, sys, yaml
h = sys.argv[1]
b = json.load(open(h + "/b/image_build.json"))
imgs = json.load(open(h + "/b/images.json"))
class L(yaml.SafeLoader): pass
for tag in ("!override", "!reset"):
    L.add_constructor(tag, lambda l, n: l.construct_mapping(n, deep=True) if isinstance(n, yaml.MappingNode)
                      else l.construct_sequence(n, deep=True) if isinstance(n, yaml.SequenceNode) else l.construct_scalar(n))
r = yaml.load(open(h + "/install/compose.rehearsal-crapi.yaml"), Loader=L)["services"]
refs = {b["vampi"]["from"], imgs["crapi-gateway"]}
refs |= {r[s]["image"] for s in [*b["crapi"]["env_images"], *b["crapi"]["seed_images"]]}
print(" ".join(sorted(refs)))
PY
)
VAMPI_OUT=$(python3 -I -c 'import json,sys; i=json.load(open(sys.argv[1]+"/b/images.json")); print(i["target(vampi)"])' "$H")
SEED_REFS=$(python3 -I -c 'import json,sys; i=json.load(open(sys.argv[1]+"/b/images.json")); print(i["crapi-postgres"], i["crapi-mongo"])' "$H")
# run_case <대상> [인자…] — 환경 FAIL·BUSY는 부르는 쪽이 준다. 결과: $T/out(화면), $T/fake(가짜 docker 상태), rc
reset_fake() { rm -rf "$T/fake" "$T/runs"; mkdir -p "$T/fake"; printf '%s\n' $BASES > "$T/fake/images.txt"; }
run_case() {
  PATH="$T/bin:$PATH" FAKE_DIR=$T/fake JINDO_HOME=$H JINDO_REPO=$REPO JINDO_RUNS=$T/runs JINDO_SECRETS=$SECRETS JINDO_CRAPI_KEYS=$T/keys \
    python3 -I "$H/b/target_images.py" "$@" > "$T/out" 2>&1
}
calls() { python3 -I -c 'import json,sys
for l in open(sys.argv[1]): print(" ".join(json.loads(l)["args"]))' "$T/fake/calls.jsonl"; }
has_image() { grep -qxF "$1" "$T/fake/images.txt"; }
no_values() { ! grep -qE "$VALUES" "$T/out" && ! grep -rqE "$VALUES" "$T/runs/b/target-images/"*.json 2>/dev/null; }
no_work() { [ -z "$(ls -d "$T/runs/b/target-images/work-"* 2>/dev/null)" ]; }

# ---- VAmPI
reset_fake; run_case vampi; rc=$?
if [ $rc = 0 ] && has_image "$VAMPI_OUT" && calls | grep -q "^run -d --name jindo-bimg-vampi --network none" \
   && calls | grep -q "^commit jindo-bimg-vampi $VAMPI_OUT" && calls | grep -q "^run -d --name jindo-bimg-vampi-check --network none $VAMPI_OUT" \
   && [ "$(calls | grep -c '^rm -f jindo-bimg-vampi')" -ge 2 ] && no_values && [ -f "$T/runs/b/target-images/vampi.json" ]; then
  ok "vampi 통과 → 망 없이 가입·커밋·다시 띄워 확인·컨테이너 지움·값 안 나옴"
else bad "vampi 통과 rc=$rc"; sed -n 1,20p "$T/out"; fi
n_before=$(wc -l < "$T/fake/calls.jsonl"); run_case vampi; rc=$?
[ $rc = 0 ] && ! calls | tail -n +$((n_before + 1)) | grep -q '^run ' && grep -q '"step": "exists"' "$T/out" \
  && ok "vampi 이미 있음 → 건너뜀" || bad "vampi 이미 있음 rc=$rc"
run_case vampi --rebuild; rc=$?
[ $rc = 0 ] && [ "$(calls | grep -c '^commit ')" = 2 ] && ok "vampi --rebuild → 다시 만듦" || bad "vampi --rebuild rc=$rc"
reset_fake; FAIL=vampi_seed run_case vampi; rc=$?
[ $rc = 3 ] && ! calls | grep -q '^commit ' && ! has_image "$VAMPI_OUT" && calls | grep -q '^rm -f jindo-bimg-vampi$' \
  && grep -q vampi_seed_login_failed "$T/out" && no_values && ok "vampi 가입 실패 → 3·커밋 없음·컨테이너 지움" || bad "vampi 가입 실패 rc=$rc"
reset_fake; FAIL=vampi_check run_case vampi; rc=$?
[ $rc = 3 ] && ! has_image "$VAMPI_OUT" && calls | grep -q "^image rm $VAMPI_OUT" && grep -q vampi_check_login_failed "$T/out" \
  && ok "vampi 재확인 실패 → 3·새 태그 지움" || bad "vampi 재확인 실패 rc=$rc"
reset_fake; chmod 644 "$SECRETS/b-accounts/vampi.json"; run_case vampi; rc=$?; chmod 600 "$SECRETS/b-accounts/vampi.json"
[ $rc = 3 ] && grep -q accounts_file_mode "$T/out" && ! calls | grep -q '^run ' && ok "vampi 계정 파일 0644 → 3·안 띄움" || bad "vampi 계정 권한 rc=$rc"
reset_fake; grep -vxF "abc2lab-practice-vampi:pilot1116" "$T/fake/images.txt" > "$T/i" && mv "$T/i" "$T/fake/images.txt"; run_case vampi; rc=$?
[ $rc = 3 ] && grep -q base_image_missing "$T/out" && ! calls | grep -q '^run ' && ok "vampi 기준 이미지 없음 → 3" || bad "vampi 기준 없음 rc=$rc"

# ---- crAPI
reset_fake; run_case crapi; rc=$?
cf() { cat "$T/fake/Dockerfile-$(echo "$1" | tr '/:' '__')" 2>/dev/null; }
identity_ref=$(python3 -I -c 'import json,sys; print(json.load(open(sys.argv[1]+"/b/images.json"))["crapi-identity"])' "$H")
pg_ref=${SEED_REFS% *}; mongo_ref=${SEED_REFS#* }
pg_mid=${pg_ref%-accts}-env
if [ $rc = 0 ] && has_image "$pg_ref" && has_image "$mongo_ref" && has_image "$identity_ref" && no_values && no_work \
   && [ -f "$T/runs/b/target-images/crapi.json" ]; then ok "crapi 통과 → 환경·DB 이미지·기록, 값 안 나옴, 작업 폴더 지움"
else bad "crapi 통과 rc=$rc"; sed -n 1,30p "$T/out"; fi
# 구운 환경: identity는 DB_PASSWORD·JWT_SECRET·SMTP_PASS만(레포 overlay에 있는 DB_NAME 등은 안 구움) + 서명 키
envs=$(cf "$identity_ref" | sed -n 's/^ENV \([A-Z_]*\)=.*/\1/p' | tr '\n' ' ')
[ "$envs" = "DB_PASSWORD JWT_SECRET SMTP_PASS " ] && cf "$identity_ref" | grep -qx 'COPY keys/ /app/keys/' \
  && grep -qx 'keys/jwks.json' "$T/fake/context-$(echo "$identity_ref" | tr '/:' '__').txt" \
  && ok "identity 환경 이미지 = 리허설에만 있는 이름 셋 + 서명 키" || bad "identity 환경 이미지 envs=[$envs]"
cf "$pg_ref" | grep -qx "FROM $pg_mid" && cf "$pg_ref" | grep -q '10-seed.sql.gz' && cf "$mongo_ref" | grep -q '10-seed.sh' \
  && ok "DB 이미지 = 환경 이미지 위에 덤프 복원" || bad "DB 이미지 Dockerfile"
python3 -I - "$T/fake" "$pg_mid" "$pg_ref" <<'PY' && ok "씨앗·확인 스택: 내부 망만·포트·볼륨 없음, 씨앗은 환경 DB·확인은 덤프 DB, 확인 identity 환경엔 구운 이름 없음" || bad "스택 compose"
import json, sys
d, mid, final = sys.argv[1:4]
seed, check = (json.load(open(f"{d}/compose-up-{i}.json")) for i in (0, 1))
for c in (seed, check):
    assert c["networks"] == {"bimg": {"internal": True}}, c["networks"]
    for s in c["services"].values():
        assert "ports" not in s and "volumes" not in s, s
assert seed["services"]["crapi-postgres"]["image"] == mid and check["services"]["crapi-postgres"]["image"] == final
assert "DB_PASSWORD" not in check["services"]["crapi-identity"].get("environment", {})
assert check["services"]["crapi-postgres"]["networks"] == {"bimg": {"aliases": ["postgresdb"]}}
PY
[ "$(calls | grep -c '^compose -p jindo-bimg-crapi .* down --volumes')" = 2 ] && ok "crapi 스택 두 번 다 내림(--volumes)" || bad "crapi 내림 횟수"
run_case crapi; rc=$?
[ $rc = 0 ] && grep -q '"step": "exists"' "$T/out" && ok "crapi 다 있음 → 건너뜀" || bad "crapi 다 있음 rc=$rc"
reset_fake; echo "$pg_ref" >> "$T/fake/images.txt"; run_case crapi; rc=$?
[ $rc = 3 ] && grep -q partial_exists "$T/out" && ! calls | grep -q '^build ' && ok "crapi 일부만 있음 → 3·안 만듦" || bad "crapi 일부 rc=$rc"
for f in crapi_signup crapi_vehicle pg_empty compose_up; do
  reset_fake; FAIL=$f run_case crapi; rc=$?
  if [ $rc = 3 ] && ! has_image "$pg_ref" && ! has_image "$mongo_ref" && calls | grep -q '^compose -p jindo-bimg-crapi .* down' && no_values && no_work; then
    ok "crapi $f → 3·DB 이미지 없음·스택 내림·작업 폴더 지움"
  else bad "crapi $f rc=$rc"; sed -n 1,10p "$T/out"; fi
done
for f in crapi_check crapi_check_login; do
  reset_fake; FAIL=$f run_case crapi; rc=$?
  [ $rc = 3 ] && ! has_image "$pg_ref" && ! has_image "$mongo_ref" && calls | grep -q "^image rm $pg_ref" && grep -q crapi_check_failed "$T/out" \
    && [ "$(calls | grep -c '^compose -p jindo-bimg-crapi .* down')" -ge 2 ] && ok "crapi 확인 실패($f) → 3·DB 이미지 지움" || bad "crapi $f rc=$rc"
done
reset_fake; BUSY=1 run_case crapi; rc=$?
[ $rc = 3 ] && grep -q project_busy "$T/out" && ! calls | grep -q '^build ' && ok "crapi 프로젝트에 컨테이너 있음 → 3·안 만듦" || bad "crapi busy rc=$rc"
reset_fake; mv "$T/keys" "$T/keys.off"; mkdir "$T/keys"; run_case crapi; rc=$?; rmdir "$T/keys"; mv "$T/keys.off" "$T/keys"
[ $rc = 3 ] && grep -q crapi_keys_missing "$T/out" && ! calls | grep -q '^build ' && ok "crapi 서명 키 없음 → 3" || bad "crapi 키 없음 rc=$rc"
# 두 overlay 값이 다르거나 구울 값에 compose 치환('$')이 있으면 만들지 않는다(가짜 레포에 고친 사본)
FAKE_REPO=$T/repo; mkdir -p "$FAKE_REPO/deploy/eval/practice" "$FAKE_REPO/scripts/eval/runner-chain/install"
for case in differs dollar; do
  cp "$REPO/deploy/eval/practice/compose.crapi.yaml" "$FAKE_REPO/deploy/eval/practice/"
  cp "$H/install/compose.rehearsal-crapi.yaml" "$FAKE_REPO/scripts/eval/runner-chain/install/"
  if [ $case = differs ]; then sed -i 's/^\(      DB_NAME: \)crapi$/\1crapi_other/' "$FAKE_REPO/deploy/eval/practice/compose.crapi.yaml"; want=overlay_env_differs
  else sed -i 's/^\(      JWT_SECRET: \)crapi$/\1"$${X}"/' "$FAKE_REPO/scripts/eval/runner-chain/install/compose.rehearsal-crapi.yaml"; want=baked_env_has_variable; fi
  reset_fake; REPO_SAVE=$REPO; REPO=$FAKE_REPO; run_case crapi; rc=$?; REPO=$REPO_SAVE
  [ $rc = 3 ] && grep -q "$want:crapi-identity" "$T/out" && ! calls | grep -q '^build ' && ok "crapi $case → 3($want)" || { bad "crapi $case rc=$rc"; sed -n 1,5p "$T/out"; }
done
# overlay에 포트·볼륨·컨테이너 이름이 생겨도 씨앗·확인 스택에는 넣지 않는다(호스트 경로·포트가 열리지 않게)
cp "$REPO/deploy/eval/practice/compose.crapi.yaml" "$FAKE_REPO/deploy/eval/practice/"
cp "$H/install/compose.rehearsal-crapi.yaml" "$FAKE_REPO/scripts/eval/runner-chain/install/"
sed -i 's/^\(  crapi-identity:\)$/\1\n    ports: ["127.0.0.1:18080:8080"]\n    volumes: ["\/tmp:\/host-tmp"]\n    container_name: fixed-identity/' \
  "$FAKE_REPO/deploy/eval/practice/compose.crapi.yaml"
grep -q 'host-tmp' "$FAKE_REPO/deploy/eval/practice/compose.crapi.yaml" || bad "가짜 overlay에 볼륨을 못 넣음"
reset_fake; REPO_SAVE=$REPO; REPO=$FAKE_REPO; run_case crapi; rc=$?; REPO=$REPO_SAVE
python3 -I - "$T/fake" <<'PY' && [ $rc = 0 ] && ok "overlay의 포트·볼륨·컨테이너 이름은 스택에 안 넣음" || bad "overlay 포트·볼륨 rc=$rc"
import json, sys
for i in (0, 1):
    s = json.load(open(f"{sys.argv[1]}/compose-up-{i}.json"))["services"]["crapi-identity"]
    assert not {"ports", "volumes", "container_name"} & set(s), sorted(s)
PY
run_case nodegoat; rc=$?
[ $rc = 2 ] && ok "모르는 대상 → 2" || bad "모르는 대상 rc=$rc"
[ $FAIL_N = 0 ] && echo "test_b_target_images: 전부 통과" || { echo "test_b_target_images: 실패 있음"; exit 1; }
