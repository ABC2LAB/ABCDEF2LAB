#!/bin/bash
# run_meta.py 'O만 가진 자원' 시험(민준 12/10): 빌드 커밋 트리에 격리 참조 목록 파일이나 제품 Dockerfile의 공개 JWT 비밀 목록이 있으면
# o_only_resources에 판(@고정 커밋 앞 8자)과 함께 적고, 없으면 빈 목록, 커밋을 못 읽으면 멈추고 파일을 안 쓰는지,
# --side B면 같은 목록에 o_only_resources_in_run이 false인지, 검사 결과 JSONL 읽기가 그대로인지 본다.
# 가짜 저장소(임시 git)만 쓴다. 네트워크·Docker를 쓰지 않는다. 사용: bash tests/test_run_meta.sh
set -u
H=$(cd "$(dirname "$0")/.." && pwd)
T=$(mktemp -d); trap 'rm -rf "$T"' EXIT
R=$T/repo; mkdir -p "$R/e2sandbox" "$R/deploy/product" "$T/home"
PIN=99e2360ba3357d5d2ddac1f054f003945e82b9bc
FAIL=0
g() { git -C "$R" -c user.name=t -c user.email=t@example.invalid "$@" > /dev/null; }
g init -q
printf 'FROM debian\nRUN echo base\n' > "$R/deploy/product/Dockerfile"
g add -A; g commit -q -m none; C_NONE=$(git -C "$R" rev-parse HEAD)
printf 'FROM debian\nRUN src=https://raw.githubusercontent.com/wallarm/jwt-secrets/%s; curl "$src/jwt.secrets.list" > /usr/share/jindo/wordlists/jwt-secrets.txt\n' $PIN > "$R/deploy/product/Dockerfile"
g add -A; g commit -q -m docker; C_DOCKER=$(git -C "$R" rev-parse HEAD)
printf 'FROM debian\nRUN echo base\n' > "$R/deploy/product/Dockerfile"
printf 'package e2sandbox\n\nconst ReferenceListDir = "/usr/share/jindo/wordlists"\n' > "$R/e2sandbox/reference_lists.go"
g add -A; g commit -q -m go-only; C_GO=$(git -C "$R" rev-parse HEAD)
printf 'FROM debian\nRUN curl -o /usr/share/jindo/wordlists/jwt-secrets.txt https://example.invalid/list\n' > "$R/deploy/product/Dockerfile"
git -C "$R" rm -q e2sandbox/reference_lists.go
g add -A; g commit -q -m docker-unpinned; C_UNPIN=$(git -C "$R" rev-parse HEAD)

# run <폴더 이름> <run_meta.py 인자...> — 가짜 저장소를 JINDO_REPO로, 결과·비밀 경로는 임시 HOME 아래(저장소 밖)
run() {
  local d=$T/out/$1; shift; mkdir -p "$d"
  ( cd "$T/out" && env -i PATH="$PATH" HOME="$T/home" JINDO_REPO="$R" python3 -I "$H/gates/run_meta.py" "$d" "$@" > "$d.stdout" 2> "$d.stderr" )
}
# 실행 폴더에 이름이 B인 검사 결과 파일을 둔다: --side 값을 인자에서 빼지 않으면 검사 결과로 읽혀 아래 시험에서 드러난다
mkdir -p "$T/out"; printf '{"gate":"side_value_read_as_file"}\n' > "$T/out/B"
# field <폴더 이름> <파이썬 식(m = run-meta)> — 값을 JSON으로 찍는다
field() { python3 -I -c 'import json,sys; m=json.load(open(sys.argv[1])); print(json.dumps(eval(sys.argv[2]), ensure_ascii=False))' "$T/out/$1/run-meta.json" "$2"; }
expect() {
  local what=$1 got=$2 want=$3
  if [ "$got" = "$want" ]; then echo "ok   $what"; else echo "FAIL $what: 기대 $want, 실제 $got"; FAIL=1; fi
}

run none "$C_NONE" compare
expect "목록 없는 커밋 = 빈 목록" "$(field none 'm["o_only_resources"]')" '[]'
expect "목록 없는 커밋 근거 셋 다 없음" "$(field none '[m["o_only_resources_evidence"][k] for k in ("reference_lists_go","dockerfile_jwt_list","dockerfile_pin")]')" '[false, false, null]'
expect "기본 side = O" "$(field none '[m["side"], m["o_only_resources_in_run"]]')" '["O", true]'

run docker "$C_DOCKER" compare
expect "Dockerfile 고정 커밋 = 판 8자" "$(field docker 'm["o_only_resources"]')" '["jwt_public_secret_list@99e2360b"]'
expect "Dockerfile 근거에 고정 커밋 전체" "$(field docker 'm["o_only_resources_evidence"]["dockerfile_pin"]')" "\"$PIN\""

run go "$C_GO" compare
expect "격리 참조 목록 파일만 = unpinned" "$(field go 'm["o_only_resources"]')" '["jwt_public_secret_list@unpinned"]'
expect "격리 참조 목록 파일 근거" "$(field go '[m["o_only_resources_evidence"]["reference_lists_go"], m["o_only_resources_evidence"]["dockerfile_jwt_list"]]')" '[true, false]'

run unpin "$C_UNPIN" compare
expect "Dockerfile에 목록만(고정 커밋 없음) = unpinned" "$(field unpin 'm["o_only_resources"]')" '["jwt_public_secret_list@unpinned"]'

run bside "$C_DOCKER" compare --side B
expect "B: 짝 O 커밋 목록 그대로·이 회차엔 없음" "$(field bside '[m["side"], m["o_only_resources"], m["o_only_resources_in_run"]]')" '["B", ["jwt_public_secret_list@99e2360b"], false]'

# 검사 결과 JSONL: --side 앞뒤 어디 있어도 파일로 읽고 --side 값은 파일로 안 본다
printf '{"gate":"clock","ok":true}\nnot json\n' > "$T/g1.jsonl"; printf '{"gate":"disk","ok":true}\n' > "$T/g2.jsonl"
run gates "$C_NONE" compare "$T/g1.jsonl" --side B "$T/g2.jsonl"
expect "검사 결과 두 파일 읽음(--side 사이)" "$(field gates '[g["gate"] for g in m["gates"]]')" '["clock", "disk"]'
expect "검사 결과 사이 --side B" "$(field gates 'm["side"]')" '"B"'

# 멈춤: 못 읽는 커밋·잘못된 --side는 종료 0이 아니고 run-meta.json을 안 쓴다
for c in "bad_commit|0000000000000000000000000000000000000000 compare" "bad_side|$C_NONE compare --side X" "no_side_value|$C_NONE compare --side"; do
  name=${c%%|*}; args=${c#*|}
  # shellcheck disable=SC2086
  run "$name" $args; rc=$?
  if [ $rc != 0 ] && [ ! -e "$T/out/$name/run-meta.json" ]; then echo "ok   멈춤 $name (종료 $rc, 파일 없음)"; else echo "FAIL 멈춤 $name: 종료 $rc, 파일 $( [ -e "$T/out/$name/run-meta.json" ] && echo 있음 || echo 없음)"; FAIL=1; fi
done

# B 대본이 세션 폴더에 --side B로 run-meta를 쓰고, 실패하면 시작하지 않는지(정적 확인 — b/run.sh는 시계 70초·키 한도 검사 뒤라 여기서 못 돌림)
if grep -q 'run_meta.py" "$SESSION" "$OURS" compare --side B' "$H/b/run.sh" && grep -q 'run_meta_failed — 시작 안 함"; exit 2' "$H/b/run.sh"; then
  echo "ok   b/run.sh가 --side B run-meta를 쓰고 실패면 멈춤"
else
  echo "FAIL b/run.sh에 --side B run-meta 호출·실패 멈춤 없음"; FAIL=1
fi

[ $FAIL = 0 ] && echo "test_run_meta: 전부 통과" || { echo "test_run_meta: 실패 있음"; exit 1; }
