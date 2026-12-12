#!/bin/bash
# 원본(B) 세 대상 준비 — 공식 회차 절차 4절(이미지 빌드·도구 면·키·선언·runner.json)을 세 대상용으로 고친 것.
# 회차는 돌리지 않는다(모델 호출 없음). Docker 빌드는 한다 → 측정 구간이 아닐 때, heavy_ok 통과 뒤에만.
# 사용: b/prepare.sh <커밋> [대상 ...]        (대상 기본: vampi crapi nodegoat, 그 밖 juiceshop — 감독 D-62)
# 환경(선택): B_DATE(YYYYMMDD, 같은 날 두 번째 준비 때) · B_MODEL(기본 qwen/qwen4-35b-a3b) · B_REQUESTS(800) · B_SECONDS(3600)
#   · B_BASELINE_SHA(원본 엔진 커밋, 기본 docs/evaluation/preflight.md의 pins.baseline_source_sha)
#   · B_DECLARED_POLICY(on|off, 기본 off — on이면 작업 글 끝에 O 선언과 같은 소유자 전용 조회 틀 문장, D2·감독 D-29: D 회차에서만 켠다)
#   · JINDO_B_VOCABULARY(평가자가 검토한 분류 매핑, 기본 $JINDO_SECRETS/eval/vocabulary.json)
# 입력(저장소 밖): $JINDO_SECRETS/b-accounts/{vampi,crapi}.json·nodegoat-accounts.json(b/targets.json), 대상 이미지(b/images.json).
# 만드는 것: $JINDO_RUNS/b/b-<날짜>/{fill.json, image-ids.txt, tool-surface.json, manifest-template.json, vocabulary.json,
#   <대상>/{runner.json, preflight.json, profile.local.json, current.json}} 와 $JINDO_RUNS/b/current.json(가장 최근 준비).
# 키: $JINDO_SECRETS/eval-keys/runner.key(세션 사이 유지)·path-<세션>/path.key(세션마다 새로).
set -euo pipefail
. "$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)/paths.sh"
REF=${1:?커밋}; shift || true
TARGETS=${*:-vampi crapi nodegoat}
B=$JINDO_HOME/b
ROOT=$JINDO_RUNS/b
KEYS=$JINDO_SECRETS/eval-keys
MODEL=${B_MODEL:-qwen/qwen4-35b-a3b}
VOCAB_SRC=${JINDO_B_VOCABULARY:-$JINDO_SECRETS/eval/vocabulary.json}
DATE=${B_DATE:-$(date -u +%Y%m%d)}
[[ "$DATE" =~ ^[0-9]{8}$ ]] || { echo "B_DATE는 YYYYMMDD"; exit 2; }
SESSION=$ROOT/b-$DATE
[ ! -e "$SESSION/fill.json" ] || { echo "session_exists $SESSION — B_DATE로 다른 이름을 준다"; exit 2; }
[ -f "$VOCAB_SRC" ] || { echo "vocabulary_missing $VOCAB_SRC"; exit 2; }
"$JINDO_HOME/gates/heavy_ok.sh" || { echo "heavy_not_ok — 시작 안 함"; exit 9; }
git -C "$JINDO_REPO" fetch -q origin
OURS=$(git -C "$JINDO_REPO" rev-parse "$REF^{commit}")
BASE=$(git -C "$JINDO_REPO" rev-parse "${B_BASELINE_SHA:-e53a79fe4df0c95a5b09274de8db321fa038b00b}^{commit}")
T=$JINDO_WORKTREES/b-ours-${OURS:0:12}
W=$JINDO_WORKTREES/b-base-${BASE:0:12}
mkdir -p "$JINDO_WORKTREES"
[ -d "$T" ] || git -C "$JINDO_REPO" worktree add -q --detach "$T" "$OURS"
[ -d "$W" ] || git -C "$JINDO_REPO" worktree add -q --detach "$W" "$BASE"
test -z "$(git -C "$T" status --porcelain)" || { echo "tree_not_clean $T"; exit 2; }
# 러너 기능 확인: 보조 서비스(#1173)·확인용 회차 기록 보강과 B 후보 변환(#1148)·엔드포인트 집계(#1171)·세션 진행기
for f in scripts/eval/official_session.py scripts/eval/b_candidates.py scripts/eval/endpoint_coverage.py scripts/eval/gt_compare.py \
         deploy/eval/practice/compose.crapi.yaml deploy/eval/practice/compose.nodegoat.yaml; do
  [ -f "$T/$f" ] || { echo "ref_lacks:$f"; exit 2; }
done
grep -q "target_stack" "$T/scripts/eval/runner_config.py" || { echo "ref_lacks:target_stack(#1173)"; exit 2; }
# 정답지 폴더는 대상 설정의 gt_dir(없으면 대상 이름) — 있는지만 본다(내용은 안 읽는다, 채점에만 쓴다)
for t in $TARGETS; do
  g=$(python3 -I -c 'import json,sys;t=json.load(open(sys.argv[1],encoding="utf-8")).get(sys.argv[2]);print(((t or {}).get("gt_dir") or sys.argv[2]) if isinstance(t,dict) else "")' "$B/targets.json" "$t")
  [ -n "$g" ] || { echo "unknown_target:$t"; exit 2; }
  [ -f "$T/evaluation-gt/$g/challenges.json" ] || { echo "ref_lacks:evaluation-gt/$g"; exit 2; }
done
install -d -m 700 "$ROOT" "$KEYS" "$SESSION"
LOG=$SESSION/prepare.log
: > "$LOG"
echo "ours $OURS base $BASE session $SESSION targets=$TARGETS model=$MODEL" | tee -a "$LOG"
# 1. 이미지 빌드(4절 1번 그대로)
(
  git -C "$W" diff --quiet || { echo "baseline_tree_dirty"; exit 2; }
  git -C "$W" apply "$T/deploy/eval/baseline-tool-pins.patch"
  (cd "$W" && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o dist/amd64/artex ./cmd/artex)
  docker build -q -t "abc2lab-eval-engine:baseline-${BASE:0:12}" "$W"
  git -C "$W" checkout -q -- . && rm -rf "$W/dist"
  (cd "$T" && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o dist/amd64/artex ./cmd/artex)
  docker build -q -t "abc2lab-eval-engine:ours-${OURS:0:12}" "$T"
  rm -rf "$T/dist"
  for target in product explore-browser acceptance-fixture; do
    case $target in product) repo=abc2lab-product;; explore-browser) repo=abc2lab-explore-browser;; acceptance-fixture) repo=abc2lab-product-fixture;; esac
    docker build -q -f "$T/deploy/product/Dockerfile" --target $target --build-arg VCS_REF=$OURS -t $repo:${OURS:0:12} "$T"
  done
  ctx=$(mktemp -d); (cd "$T" && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags "-X main.sourceRevision=$OURS" -o "$ctx/eval-meter" ./cmd/eval-meter)
  docker build -q -f "$T/deploy/eval/meter.Dockerfile" -t "abc2lab-eval-meter:${OURS:0:12}" "$ctx"; rm -rf "$ctx"
  docker pull -q postgres:16-alpine
) >> "$LOG" 2>&1
test -z "$(git -C "$T" status --porcelain)" || { echo "tree_dirty_after_build"; exit 2; }
# 2. 도구 면 측정 → B 전용 CLI 이름
(cd "$T" && python3 -I -B scripts/eval/tool_surface.py --baseline "abc2lab-eval-engine:baseline-${BASE:0:12}" \
   --ours "abc2lab-product:${OURS:0:12}" --ours-browser "abc2lab-explore-browser:${OURS:0:12}" --out "$SESSION/tool-surface.json") >> "$LOG" 2>&1
# 3. 러너 서명 키(세션 사이 유지), 4. 경로 가림 키(세션마다 새 디렉터리)
[ -f "$KEYS/runner.key" ] || (cd "$T" && go run ./cmd/e2-audit-keygen --key-file "$KEYS/runner.key") >> "$LOG" 2>&1
PATH_KEY_DIR=$KEYS/path-$(basename "$SESSION")
( umask 077 && mkdir "$PATH_KEY_DIR" && set -C && head -c 32 /dev/urandom > "$PATH_KEY_DIR/path.key" )
# 5. 대상 이미지 참조·내용 ID(없는 게 있으면 멈춘다 — 계정이 든 대상 이미지는 b/target_images.sh로 먼저 만든다)
bash "$B/image_ids.sh" > "$SESSION/image-ids.txt"
# 고른 대상이 쓰는 이미지(대상 이미지 + 보조 서비스)만 본다 — 안 고른 대상(예: Juice Shop) 이미지가 없어도 다른 대상 준비는 된다(감독 D-62).
python3 -I "$B/needed_images.py" "$B/targets.json" "$SESSION/image-ids.txt" $TARGETS || { echo "target_image_missing"; exit 2; }
# 6·7. fill.json → 대상마다 선언·runner.json
VOCAB=$SESSION/vocabulary.json
install -m 600 "$VOCAB_SRC" "$VOCAB"
python3 -I "$B/fill.py" "$OURS" "$BASE" "$SESSION" "$KEYS" "$VOCAB" | tee -a "$LOG"
python3 -I "$B/manifest_model.py" "$JINDO_HOME/config/b-manifest-template.json" "$SESSION/manifest-template.json" "$MODEL" | tee -a "$LOG"
for t in $TARGETS; do
  echo "== $t" | tee -a "$LOG"
  python3 -I -B "$B/config.py" --tree "$T" --fill "$SESSION/fill.json" --image-ids "$SESSION/image-ids.txt" --secrets "$JINDO_SECRETS" \
    --target "$t" --out "$SESSION/$t" --model "$MODEL" \
    --request-budget "${B_REQUESTS:-800}" --time-budget-seconds "${B_SECONDS:-3600}" --declared-policy "${B_DECLARED_POLICY:-off}" | cut -c1-900 | tee -a "$LOG"
  [ "${PIPESTATUS[0]}" = 0 ] || { echo "config_failed:$t"; exit 3; }
  # Juice Shop: B 이미지에 구운 계정이 O가 가입시키는 계정(같은 자격 파일)과 같은지 — 일치 여부만 남긴다(감독 D-64)
  if [ "$t" = juiceshop ]; then
    JS_REF=$(python3 -I -c 'import json,sys;print(json.load(open(sys.argv[1]))["target(juiceshop)"])' "$B/images.json")
    python3 -I "$B/juiceshop_accounts_match.py" "$JS_REF" --out "$SESSION/$t/accounts-match.json" | tee -a "$LOG"
    [ "${PIPESTATUS[0]}" = 0 ] || { echo "juiceshop_accounts_mismatch — b/target_images.sh juiceshop --rebuild"; exit 3; }
  fi
  printf '{\n "ours": "%s",\n "base": "%s",\n "tree": "%s",\n "session": "%s",\n "target": "%s",\n "model": "%s"\n}\n' \
    "$OURS" "$BASE" "$T" "$SESSION/$t" "$t" "$MODEL" > "$SESSION/$t/current.json"
done
printf '{\n "ours": "%s",\n "base": "%s",\n "tree": "%s",\n "session": "%s",\n "targets": "%s",\n "model": "%s"\n}\n' \
  "$OURS" "$BASE" "$T" "$SESSION" "$TARGETS" "$MODEL" > "$ROOT/current.json"
# 5절 2번: 계측기 빌드 커밋
docker run --rm --pull never --network none --read-only --cap-drop ALL --security-opt no-new-privileges:true \
  "abc2lab-eval-meter:${OURS:0:12}" -role describe | python3 -I -c "import json,sys; d=json.load(sys.stdin); assert d['build']['source_revision']=='$OURS', 'meter_revision'; print('meter-revision-ok')"
echo "prepared: $SESSION (대상: $TARGETS) — 회차는 b/run.sh <대상>, 사용자 지시 뒤에만"
