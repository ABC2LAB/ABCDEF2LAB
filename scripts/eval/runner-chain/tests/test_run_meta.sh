#!/bin/bash
# run_meta.py 'O만 가진 자원' 시험(민준 12/10, 동찬 #1267 리뷰 반영):
# - 제품 Dockerfile의 한 명령 안에 고정 출처 커밋·설치 경로·sha256 확인이 다 있을 때만 o_only_resources에 판(@고정 커밋 앞 8자)과 함께 적는다.
# - 격리 쪽 경로 상수 파일(e2sandbox/reference_lists.go)만 있으면 근거에만 남기고 목록은 비운다.
# - Dockerfile이 목록을 말하는데 셋 중 하나라도 빠지거나 다른 명령에 흩어져 있으면, 목록을 비우고 o_only_resources_unverified에 적는다.
# - 커밋을 못 읽으면 멈추고 파일을 안 쓴다. --side B면 같은 목록에 o_only_resources_in_run이 false다. 검사 결과 JSONL 읽기는 그대로다.
# 가짜 저장소(임시 git)만 쓴다. 네트워크·Docker를 쓰지 않는다. 사용: bash tests/test_run_meta.sh
set -u
H=$(cd "$(dirname "$0")/.." && pwd)
T=$(mktemp -d); trap 'rm -rf "$T"' EXIT
R=$T/repo; mkdir -p "$R/e2sandbox" "$R/deploy/product" "$T/home"
PIN=99e2360ba3357d5d2ddac1f054f003945e82b9bc
FAIL=0
DF=$R/deploy/product/Dockerfile
g() { git -C "$R" -c user.name=t -c user.email=t@example.invalid "$@" > /dev/null; }
commit() { g add -A; g commit -q --allow-empty -m "$1"; git -C "$R" rev-parse HEAD; }
g init -q
printf 'FROM debian\nRUN echo base\n' > "$DF"
C_NONE=$(commit none)
# #1261과 같은 모양: 한 RUN(줄 이음) 안에 고정 출처·sha256 확인·설치 경로
cat > "$DF" <<'EOF'
FROM debian
# 공개 JWT 서명 비밀 목록(jwt-secrets)
RUN set -eu; \
    src=https://raw.githubusercontent.com/wallarm/jwt-secrets/99e2360ba3357d5d2ddac1f054f003945e82b9bc; \
    dir=/usr/share/jindo/wordlists; tmp=$(mktemp -d); \
    curl -fsSL -o "$tmp/list" "$src/jwt.secrets.list"; \
    printf '%s  %s\n' d9aaae732134c7603189e7f4745ab806efaa12863c9da1c6523fe7d1424306c0 "$tmp/list" | sha256sum -c -; \
    mkdir -p "$dir"; cp "$tmp/list" "$dir/jwt-secrets.txt"
RUN echo next
EOF
C_FULL=$(commit full)
# #1261과 같은 RUN인데 sha256sum -c로는 LICENSE만 확인(목록 해시·목록 경로 검사를 뺌) — 같은 명령에 64자 해시가 있어도 목록은 확인 안 됨
cat > "$DF" <<'EOF'
FROM debian
RUN set -eu; \
    src=https://raw.githubusercontent.com/wallarm/jwt-secrets/99e2360ba3357d5d2ddac1f054f003945e82b9bc; \
    dir=/usr/share/jindo/wordlists; tmp=$(mktemp -d); \
    curl -fsSL --proto =https -o "$tmp/list" "$src/jwt.secrets.list"; \
    curl -fsSL --proto =https -o "$tmp/LICENSE" "$src/LICENSE"; \
    printf '%s  %s\n' 8f74e68f4e0c30b5396cff3ce49fcf28ec71b59d6d5a1bbe7c67ec5bc96f430d "$tmp/LICENSE" | sha256sum -c -; \
    mkdir -p "$dir"; sed 's/\r$//' "$tmp/list" > "$dir/jwt-secrets.txt"; cp "$tmp/LICENSE" "$dir/jwt-secrets.LICENSE"
EOF
C_LICENSE_ONLY=$(commit docker-license-only)
# 목록 해시는 있는데 다른 경로와 짝지음(받은 경로가 아닌 파일을 검사)
cat > "$DF" <<'EOF'
FROM debian
RUN src=https://raw.githubusercontent.com/wallarm/jwt-secrets/99e2360ba3357d5d2ddac1f054f003945e82b9bc; dir=/usr/share/jindo/wordlists; \
    curl -o /tmp/list "$src/jwt.secrets.list" && \
    printf '%s  %s\n' d9aaae732134c7603189e7f4745ab806efaa12863c9da1c6523fe7d1424306c0 /tmp/other | sha256sum -c - && \
    cp /tmp/list "$dir/jwt-secrets.txt"
EOF
C_OTHER_PATH=$(commit docker-hash-other-path)
# 받은 경로를 검사하지만 설치는 다른 파일로(받은 목록이 jwt-secrets.txt로 안 놓임)
cat > "$DF" <<'EOF'
FROM debian
RUN src=https://raw.githubusercontent.com/wallarm/jwt-secrets/99e2360ba3357d5d2ddac1f054f003945e82b9bc; dir=/usr/share/jindo/wordlists; \
    curl -o /tmp/list "$src/jwt.secrets.list" && \
    printf '%s  %s\n' d9aaae732134c7603189e7f4745ab806efaa12863c9da1c6523fe7d1424306c0 /tmp/list | sha256sum -c - && \
    cp /tmp/elsewhere "$dir/jwt-secrets.txt"
EOF
C_INSTALL_OTHER=$(commit docker-install-other)
# 설치 경로로 바로 받고 그 파일을 검사('해시  경로' 한 단어·&& 이음) — 셋 다 맞음
cat > "$DF" <<'EOF'
FROM debian
RUN curl -fsSL --output /usr/share/jindo/wordlists/jwt-secrets.txt https://raw.githubusercontent.com/wallarm/jwt-secrets/99e2360ba3357d5d2ddac1f054f003945e82b9bc/jwt.secrets.list \
    && echo "d9aaae732134c7603189e7f4745ab806efaa12863c9da1c6523fe7d1424306c0  /usr/share/jindo/wordlists/jwt-secrets.txt" | sha256sum --check
EOF
C_DIRECT=$(commit docker-direct)
# '해시  경로' 한 단어 꼴인데 경로가 받은 파일이 아님
cat > "$DF" <<'EOF'
FROM debian
RUN curl -fsSL --output /usr/share/jindo/wordlists/jwt-secrets.txt https://raw.githubusercontent.com/wallarm/jwt-secrets/99e2360ba3357d5d2ddac1f054f003945e82b9bc/jwt.secrets.list \
    && echo "d9aaae732134c7603189e7f4745ab806efaa12863c9da1c6523fe7d1424306c0  /tmp/other" | sha256sum --check
EOF
C_ONEWORD_OTHER=$(commit docker-oneword-other)
# 고정 출처에서 목록이 아닌 파일(README)을 받아 검사·설치 — 목록 파일을 받은 게 아님
cat > "$DF" <<'EOF'
FROM debian
RUN src=https://raw.githubusercontent.com/wallarm/jwt-secrets/99e2360ba3357d5d2ddac1f054f003945e82b9bc; dir=/usr/share/jindo/wordlists; \
    curl -o /tmp/a "$src/README.md" && \
    printf '%s  %s\n' d9aaae732134c7603189e7f4745ab806efaa12863c9da1c6523fe7d1424306c0 /tmp/a | sha256sum -c - && \
    cp /tmp/a "$dir/jwt-secrets.txt"
EOF
C_WRONG_FILE=$(commit docker-wrong-file)
# 셋 다 맞고, 설치 줄의 sed 식 따옴표 안에 ; 가 있음(따옴표 안은 명령 단위로 안 자름)
cat > "$DF" <<'EOF'
FROM debian
RUN set -eu; \
    src=https://raw.githubusercontent.com/wallarm/jwt-secrets/99e2360ba3357d5d2ddac1f054f003945e82b9bc; \
    dir=/usr/share/jindo/wordlists; tmp=$(mktemp -d); \
    curl -fsSL -o "$tmp/list" "$src/jwt.secrets.list"; \
    printf '%s  %s\n' d9aaae732134c7603189e7f4745ab806efaa12863c9da1c6523fe7d1424306c0 "$tmp/list" | sha256sum -c -; \
    mkdir -p "$dir"; sed 's/\r$//;s/[[:space:]]*$//' "$tmp/list" > "$dir/jwt-secrets.txt"
EOF
C_SEDQUOTE=$(commit docker-sed-quote)
printf 'FROM debian\nRUN echo base\n' > "$DF"
printf 'package e2sandbox\n\nconst ReferenceListDir = "/usr/share/jindo/wordlists"\n' > "$R/e2sandbox/reference_lists.go"
C_GO=$(commit go-only)
git -C "$R" rm -q e2sandbox/reference_lists.go
# 고정 출처 없음(다른 곳에서 받음)
cat > "$DF" <<'EOF'
FROM debian
RUN curl -o /usr/share/jindo/wordlists/jwt-secrets.txt https://example.invalid/list \
    && printf '%s  %s\n' d9aaae732134c7603189e7f4745ab806efaa12863c9da1c6523fe7d1424306c0 /usr/share/jindo/wordlists/jwt-secrets.txt | sha256sum -c -
EOF
C_UNPIN=$(commit docker-unpinned)
# 고정 출처·설치 경로는 있는데 sha256 확인 없음
cat > "$DF" <<'EOF'
FROM debian
RUN src=https://raw.githubusercontent.com/wallarm/jwt-secrets/99e2360ba3357d5d2ddac1f054f003945e82b9bc; \
    curl -o /usr/share/jindo/wordlists/jwt-secrets.txt "$src/jwt.secrets.list"
EOF
C_NOHASH=$(commit docker-nohash)
# sha256sum은 부르지만 고정 해시와 대조하지 않음(값만 찍음)
cat > "$DF" <<'EOF'
FROM debian
RUN src=https://raw.githubusercontent.com/wallarm/jwt-secrets/99e2360ba3357d5d2ddac1f054f003945e82b9bc; \
    curl -o /usr/share/jindo/wordlists/jwt-secrets.txt "$src/jwt.secrets.list"; sha256sum /usr/share/jindo/wordlists/jwt-secrets.txt
EOF
C_NOHEX=$(commit docker-nohex)
# 해시·경로를 짝지어 sha256sum에 넘기지만 -c가 없음(값만 계산, 대조 안 함)
cat > "$DF" <<'EOF'
FROM debian
RUN src=https://raw.githubusercontent.com/wallarm/jwt-secrets/99e2360ba3357d5d2ddac1f054f003945e82b9bc; dir=/usr/share/jindo/wordlists; \
    curl -o "$dir/jwt-secrets.txt" "$src/jwt.secrets.list"; \
    printf '%s  %s\n' d9aaae732134c7603189e7f4745ab806efaa12863c9da1c6523fe7d1424306c0 "$dir/jwt-secrets.txt" | sha256sum
EOF
C_NOCHECK=$(commit docker-nocheck)
# 고정 출처·sha256 확인은 있는데 다른 폴더의 같은 이름 파일로 설치(설치 경로 문자열은 주석에만)
cat > "$DF" <<'EOF'
FROM debian
# 원래는 /usr/share/jindo/wordlists 에 둠
RUN src=https://raw.githubusercontent.com/wallarm/jwt-secrets/99e2360ba3357d5d2ddac1f054f003945e82b9bc; \
    curl -o /opt/lists/jwt-secrets.txt "$src/jwt.secrets.list"; \
    printf '%s  %s\n' d9aaae732134c7603189e7f4745ab806efaa12863c9da1c6523fe7d1424306c0 /opt/lists/jwt-secrets.txt | sha256sum -c -
EOF
C_NOPATH=$(commit docker-nopath)
# 셋이 다 있지만 sha256 확인이 다른 명령(다른 내려받기)에 있음 — 한 명령으로 묶어 봐야 걸린다
cat > "$DF" <<'EOF'
FROM debian
RUN printf '%s  %s\n' 8f74e68f4e0c30b5396cff3ce49fcf28ec71b59d6d5a1bbe7c67ec5bc96f430d /tmp/other | sha256sum -c -
RUN src=https://raw.githubusercontent.com/wallarm/jwt-secrets/99e2360ba3357d5d2ddac1f054f003945e82b9bc; \
    dir=/usr/share/jindo/wordlists; curl -o "$dir/jwt-secrets.txt" "$src/jwt.secrets.list"
EOF
C_SPLIT=$(commit docker-split)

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
# listed <폴더 이름> — [목록, 확정 못 한 것]
listed() { field "$1" '[m["o_only_resources"], m["o_only_resources_unverified"]]'; }

run none "$C_NONE" compare
expect "목록 없는 커밋 = 빈 목록·확정 못 한 것 없음" "$(listed none)" '[[], []]'
expect "목록 없는 커밋 근거 다 없음" "$(field none 'm["o_only_resources_evidence"]')" '{"reference_lists_go": false, "dockerfile_jwt_list": false, "dockerfile_pin": null, "dockerfile_list_download": false, "dockerfile_install_path": false, "dockerfile_sha256_check": false}'
expect "기본 side = O" "$(field none '[m["side"], m["o_only_resources_in_run"]]')" '["O", true]'

run full "$C_FULL" compare
expect "Dockerfile 한 명령에 셋 다 = 판 8자" "$(listed full)" '[["jwt_public_secret_list@99e2360b"], []]'
expect "Dockerfile 근거(고정 커밋 전체·설치 경로·sha256)" "$(field full '[m["o_only_resources_evidence"][k] for k in ("dockerfile_pin","dockerfile_install_path","dockerfile_sha256_check")]')" "[\"$PIN\", true, true]"

run licenseonly "$C_LICENSE_ONLY" compare
expect "같은 RUN에서 LICENSE만 sha256 확인 = 확정 못 함(동찬 리뷰 회귀)" "$(listed licenseonly)" '[[], ["jwt_public_secret_list"]]'
expect "LICENSE만 확인: 내려받기·설치는 참, 목록 확인은 거짓" "$(field licenseonly '[m["o_only_resources_evidence"][k] for k in ("dockerfile_list_download","dockerfile_install_path","dockerfile_sha256_check")]')" '[true, true, false]'
run otherpath "$C_OTHER_PATH" compare
expect "목록 해시를 다른 경로와 짝지음 = 확정 못 함" "$(listed otherpath)" '[[], ["jwt_public_secret_list"]]'
run installother "$C_INSTALL_OTHER" compare
expect "검사한 파일이 아닌 다른 파일을 설치 = 확정 못 함" "$(listed installother)" '[[], ["jwt_public_secret_list"]]'
run direct "$C_DIRECT" compare
expect "설치 경로로 바로 받고 그 파일 검사('해시  경로' 한 단어) = 판 8자" "$(listed direct)" '[["jwt_public_secret_list@99e2360b"], []]'

run onewordother "$C_ONEWORD_OTHER" compare
expect "'해시  경로' 한 단어인데 다른 경로 = 확정 못 함" "$(listed onewordother)" '[[], ["jwt_public_secret_list"]]'
run wrongfile "$C_WRONG_FILE" compare
expect "고정 출처의 다른 파일을 받아 설치 = 확정 못 함" "$(listed wrongfile)" '[[], ["jwt_public_secret_list"]]'
run sedquote "$C_SEDQUOTE" compare
expect "설치 줄 따옴표 안 ; = 판 8자" "$(listed sedquote)" '[["jwt_public_secret_list@99e2360b"], []]'

run go "$C_GO" compare
expect "격리 경로 상수 파일만 = 빈 목록(이미지엔 없음)" "$(listed go)" '[[], []]'
expect "격리 경로 상수 파일은 근거에만" "$(field go '[m["o_only_resources_evidence"]["reference_lists_go"], m["o_only_resources_evidence"]["dockerfile_jwt_list"]]')" '[true, false]'

run unpin "$C_UNPIN" compare
expect "고정 출처 없음 = 확정 못 함" "$(listed unpin)" '[[], ["jwt_public_secret_list"]]'
run nohash "$C_NOHASH" compare
expect "sha256 확인 없음 = 확정 못 함" "$(listed nohash)" '[[], ["jwt_public_secret_list"]]'
run nohex "$C_NOHEX" compare
expect "sha256sum만 있고 고정 해시 없음 = 확정 못 함" "$(listed nohex)" '[[], ["jwt_public_secret_list"]]'
run nocheck "$C_NOCHECK" compare
expect "sha256sum에 -c 없음 = 확정 못 함" "$(listed nocheck)" '[[], ["jwt_public_secret_list"]]'
run nopath "$C_NOPATH" compare
expect "설치 경로 다름 = 확정 못 함" "$(listed nopath)" '[[], ["jwt_public_secret_list"]]'
run split "$C_SPLIT" compare
expect "sha256 확인이 다른 명령 = 확정 못 함" "$(listed split)" '[[], ["jwt_public_secret_list"]]'

run bside "$C_FULL" compare --side B
expect "B: 짝 O 커밋 목록 그대로·이 회차엔 없음" "$(field bside '[m["side"], m["o_only_resources"], m["o_only_resources_in_run"]]')" '["B", ["jwt_public_secret_list@99e2360b"], false]'
run bgo "$C_GO" compare --side B
expect "B: 짝 O 커밋에 경로 상수 파일만 = 빈 목록(선언할 차이 없음)" "$(listed bgo)" '[[], []]'

# 검사 결과 JSONL: --side 앞뒤 어디 있어도 파일로 읽고 --side 값은 파일로 안 본다
printf '{"gate":"clock","ok":true}\nnot json\n' > "$T/g1.jsonl"; printf '{"gate":"disk","ok":true}\n' > "$T/g2.jsonl"
run gates "$C_NONE" compare "$T/g1.jsonl" --side B "$T/g2.jsonl"
expect "검사 결과 두 파일 읽음(--side 사이)" "$(field gates '[g["gate"] for g in m["gates"]]')" '["clock", "disk"]'
expect "검사 결과 사이 --side B" "$(field gates 'm["side"]')" '"B"'

# 정책 질문 대본 답 표시(결정안 §6): 흐름 확인용·비교 회차(D2, 감독 D-29)에서 받고 칸이 참, 기본은 거짓, 합성·B면 멈춤(아래)
run answer "$C_NONE" flowcheck "$T/g1.jsonl" --declared-policy-answer
expect "flowcheck + --declared-policy-answer = 표시 참, 검사 결과 그대로" "$(field answer '[m["declared_policy_answer"], m["purpose"], [g["gate"] for g in m["gates"]]]')" '[true, "flowcheck", ["clock"]]'
run answer_compare "$C_NONE" compare --declared-policy-answer
expect "compare + --declared-policy-answer = 표시 참(D2)" "$(field answer_compare '[m["declared_policy_answer"], m["purpose"], m["side"]]')" '[true, "compare", "O"]'
expect "표시 없으면 거짓" "$(field none 'm["declared_policy_answer"]')" 'false'
# 선언이 모델에 들어가는지(감독 D-29, 프로토콜 §2): O는 늘 안 들어감·E③ 확인에만, B는 작업 글 문장을 켠 회차에만
expect "O: 선언은 모델 입력 아님, E③ 확인에만" "$(field answer_compare '[m["declaration_in_model_input"], m["declaration_use"], m["declared_policy_in_task"]]')" '[false, "e3_verification_only", false]'
run b_policy "$C_NONE" compare --side B --declared-policy-in-task
expect "B + --declared-policy-in-task = 작업 글로 모델이 봄" "$(field b_policy '[m["side"], m["declared_policy_in_task"], m["declaration_in_model_input"], m["declaration_use"], m["declared_policy_answer"]]')" '["B", true, true, "task_text", false]'
expect "B 표시 없으면 모델 입력 아님" "$(field bside '[m["declared_policy_in_task"], m["declaration_in_model_input"], m["declaration_use"]]')" '[false, false, "none"]'
# 검증 전용 특권 계정(D3, 감독 D-31): 대상마다 하나, 대상 쪽 역할 이름과 제품 역할 대응, 모델 입력 아님. 없으면 빈 목록(B도).
run vadmin "$C_NONE" compare --verification-only-account vampi:rh_verifier:admin:admin:after_initial "$T/g1.jsonl" --verification-only-account crapi:crapi_mechanic:admin:mechanic:before_initial
expect "검증 전용 계정 두 대상(사이에 검사 결과 파일)" "$(field vadmin '[[a["target"], a["label"], a["product_role"], a["target_role"], a["declared"], a["model_input"], a["use"]] for a in m["verification_only_accounts"]] + [[g["gate"] for g in m["gates"]]]')" \
  '[["vampi", "rh_verifier", "admin", "admin", "after_initial", false, "e3_program_runs"], ["crapi", "crapi_mechanic", "admin", "mechanic", "before_initial", false, "e3_program_runs"], ["clock"]]'
expect "검증 전용 계정 없으면 빈 목록(O·B)" "$(field none 'm["verification_only_accounts"]')$(field bside 'm["verification_only_accounts"]')" '[][]'

# 멈춤: 못 읽는 커밋·잘못된 --side·합성 회차의 대본 답·B의 대본 답·O의 작업 글 문장 표시는 종료 0이 아니고 run-meta.json을 안 쓴다
# 검증 전용 계정: B 회차·칸 수가 넷이 아님·빈 칸·허용 밖 글자·같은 대상 둘·값 없음도 멈춘다
for c in "bad_commit|0000000000000000000000000000000000000000 compare" "bad_side|$C_NONE compare --side X" "no_side_value|$C_NONE compare --side" \
         "answer_synth|$C_NONE synth --declared-policy-answer" "answer_other|$C_NONE other --declared-policy-answer" \
         "answer_b|$C_NONE compare --side B --declared-policy-answer" "in_task_o|$C_NONE compare --declared-policy-in-task" \
         "vadmin_b|$C_NONE compare --side B --verification-only-account vampi:rh_verifier:admin:admin:after_initial" \
         "vadmin_four|$C_NONE compare --verification-only-account vampi:rh_verifier:admin:admin" \
         "vadmin_when|$C_NONE compare --verification-only-account vampi:rh_verifier:admin:admin:during_run" \
         "vadmin_empty|$C_NONE compare --verification-only-account vampi::admin:admin:after_initial" \
         "vadmin_chars|$C_NONE compare --verification-only-account vampi:rh/verifier:admin:admin:after_initial" \
         "vadmin_dup|$C_NONE compare --verification-only-account vampi:a1:admin:admin:after_initial --verification-only-account vampi:a2:admin:admin:before_initial" \
         "vadmin_novalue|$C_NONE compare --verification-only-account"; do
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

# B 대본이 준비 때 붙인 선언 정책 문장(declared-policy.json in_task)을 run-meta 표시로 넘기는지(정적 확인)
if grep -qF '"$S/declared-policy.json"' "$H/b/run.sh" && grep -qF 'DPFLAG=(--declared-policy-in-task)' "$H/b/run.sh" &&
   grep -qF 'compare --side B "${DPFLAG[@]}"' "$H/b/run.sh" && grep -qF -- '--declared-policy "${B_DECLARED_POLICY:-off}"' "$H/b/prepare.sh"; then
  echo "ok   b/prepare.sh가 B_DECLARED_POLICY(기본 off)를 넘기고 b/run.sh가 붙인 회차만 run-meta에 표시"
else
  echo "FAIL b 대본에 선언 정책 문장 설정·run-meta 표시 없음"; FAIL=1
fi

# 체인 두 대본: D2(감독 D-29)부터 비교 회차도 대본 답을 막지 않고(기본 1) run-meta에 표시를 넘긴다(정적 확인)
if ! grep -qF 'declared_policy_answer_needs_flowcheck' "$H/chain/chain_e3flow.sh" "$H/chain/real_multi3.sh" &&
   grep -qF 'ANSWER_POLICY=${CHAIN_ANSWER_DECLARED_POLICY:-1}' "$H/chain/real_multi3.sh" &&
   grep -qF 'declared_policy_answer=${CHAIN_ANSWER_DECLARED_POLICY:-1}' "$H/chain/chain_e3flow.sh" &&
   grep -qF 'run_meta.py $S "$SHA" "$PURPOSE" $GATES "${MFLAGS[@]}"' "$H/chain/real_multi3.sh"; then
  echo "ok   chain_e3flow.sh·real_multi3.sh가 비교 회차도 대본 답(기본 켬)·run-meta에 표시를 넘김"
else
  echo "FAIL 체인 대본에 비교 회차 막음이 남았거나 기본값·run-meta 표시가 다름"; FAIL=1
fi

[ $FAIL = 0 ] && echo "test_run_meta: 전부 통과" || { echo "test_run_meta: 실패 있음"; exit 1; }
