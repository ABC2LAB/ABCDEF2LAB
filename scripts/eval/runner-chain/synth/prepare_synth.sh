#!/bin/bash
# 합성 회차 준비(커밋마다 한 번, 무료·모델 호출 없음): 보호 입력과 이미지를 만든다. 이미 있으면 다시 만들지 않는다.
#   보호 입력($JINDO_SECRETS/synth, 0700 — 저장소 밖):
#     runner.key        러너 서명 키(e2-audit-keygen, 0600). 엔진 감사 키와 따로다
#     path.key          경로 가림 키(32바이트 무작위, 0600)
#     eval.secrets.env  러너 설정이 요구하는 비밀 env 파일. 합성은 모델 키를 읽지 않으므로 무작위 관리자·DB 비밀번호만 넣는다
#   입력($JINDO_RUNS/synth/inputs): vocabulary.json(분류 매핑, 비밀 아님 — 러너가 저장소 밖 파일만 받는다)
#   작업 트리: $JINDO_WORKTREES/synth-<커밋 12자>(분리 HEAD, 그 커밋의 합성 계획·러너 코드를 쓴다)
#   이미지(태그 synth-<커밋 12자>): abc2lab-product · abc2lab-explore-browser · abc2lab-product-fixture · abc2lab-eval-meter
#   대상: abc2lab-practice-vampi:synth (deploy/eval/practice/vampi.Dockerfile — 원본 이미지가 digest로 고정돼 있다. 커밋마다 다시 만들지 않는다)
#   결과: $JINDO_RUNS/synth/images-<커밋 12자>.json (이미지 ID)
# 사용: prepare_synth.sh <커밋>   종료: 0 준비됨 · 2 입력 오류 · 4 빌드 실패
set -u
. "$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)/paths.sh"
SHA=$(git -C "$JINDO_REPO" rev-parse --verify "${1:?커밋}^{commit}") || { echo "bad_sha"; exit 2; }
S12=${SHA:0:12}
SEC=$JINDO_SECRETS/synth; IN=$JINDO_RUNS/synth/inputs; WT=$JINDO_WORKTREES/synth-$S12; TAG=synth-$S12
TARGET_IMAGE=${JINDO_SYNTH_TARGET_IMAGE:-abc2lab-practice-vampi:synth}
install -d -m 700 "$JINDO_SECRETS" "$SEC" "$JINDO_RUNS" "$JINDO_RUNS/synth" "$IN"
mkdir -p "$JINDO_WORKTREES"
[ -d "$WT" ] || git -C "$JINDO_REPO" worktree add -q --detach "$WT" "$SHA" || { echo "worktree_failed $WT"; exit 2; }
[ "$(git -C "$WT" rev-parse HEAD)" = "$SHA" ] || { echo "worktree_head_mismatch $WT"; exit 2; }
# 1. 보호 입력(값은 출력하지 않는다)
if [ ! -f "$SEC/runner.key" ]; then
  ( cd "$WT" && go run ./cmd/e2-audit-keygen --key-file "$SEC/runner.key" ) > /dev/null || { echo "runner_key_failed"; exit 4; }
  echo "runner_key created"
fi
if [ ! -f "$SEC/path.key" ]; then
  ( umask 077 && set -C && head -c 32 /dev/urandom > "$SEC/path.key" ) || { echo "path_key_failed"; exit 4; }
  echo "path_key created"
fi
if [ ! -f "$SEC/eval.secrets.env" ]; then
  ( umask 077 && set -C && {
      printf 'EVAL_ENGINE_ADMIN_PASSWORD=%s\n' "$(head -c 24 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | head -c 24)"
      printf 'EVAL_ENGINE_DB_PASSWORD=%s\n' "$(head -c 24 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | head -c 24)"
      printf 'EVAL_LLM_API_KEY=\n'
    } > "$SEC/eval.secrets.env" ) || { echo "secrets_env_failed"; exit 4; }
  echo "secrets_env created (합성 전용 무작위 값, 모델 키 없음)"
fi
for f in runner.key path.key eval.secrets.env; do
  [ "$(stat -L -c %a "$SEC/$f")" = 600 ] || { echo "protected_input_mode_not_600 $f"; exit 2; }
done
cp "$JINDO_HOME/synth/config/vocabulary.json" "$IN/vocabulary.json"; chmod 600 "$IN/vocabulary.json"
# 2. 이미지
build_log=$JINDO_RUNS/synth/build-$S12.log
( cd "$WT"
  for target in product explore-browser acceptance-fixture; do
    case $target in product) repo=abc2lab-product;; explore-browser) repo=abc2lab-explore-browser;; acceptance-fixture) repo=abc2lab-product-fixture;; esac
    docker image inspect "$repo:$TAG" > /dev/null 2>&1 && continue
    docker build -q -f deploy/product/Dockerfile --target $target --build-arg VCS_REF=$SHA -t $repo:$TAG . > /dev/null || exit 4
  done
  if ! docker image inspect "abc2lab-eval-meter:$TAG" > /dev/null 2>&1; then
    ctx=$(mktemp -d)
    # 계측기 빌드 커밋을 넣는다: 러너가 회차 전에 -role describe로 선언의 개선 후 커밋과 대조한다
    CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags "-X main.sourceRevision=$SHA" -o "$ctx/eval-meter" ./cmd/eval-meter || exit 4
    cp deploy/eval/meter.Dockerfile "$ctx/Dockerfile"
    docker build -q -t "abc2lab-eval-meter:$TAG" "$ctx" > /dev/null || exit 4
    rm -rf "$ctx"
  fi
  if ! docker image inspect "$TARGET_IMAGE" > /dev/null 2>&1; then
    docker build -q -f deploy/eval/practice/vampi.Dockerfile -t "$TARGET_IMAGE" deploy/eval/practice > /dev/null || exit 4
  fi ) > "$build_log" 2>&1 || { echo "build_failed (기록 $build_log)"; exit 4; }
iid() { docker image inspect --format '{{.Id}}' "$1"; }
python3 -I -c 'import json, sys; keys = sys.argv[2::2]; vals = sys.argv[3::2]; json.dump(dict(zip(keys, vals)), open(sys.argv[1], "w"), indent=2)' \
  "$JINDO_RUNS/synth/images-$S12.json" \
  commit "$SHA" tag "$TAG" worktree "$WT" target_image "$TARGET_IMAGE" \
  product "$(iid abc2lab-product:$TAG)" explore_browser "$(iid abc2lab-explore-browser:$TAG)" \
  fixture "$(iid abc2lab-product-fixture:$TAG)" meter "$(iid abc2lab-eval-meter:$TAG)" target "$(iid "$TARGET_IMAGE")"
echo "prepared $S12 images=$JINDO_RUNS/synth/images-$S12.json"
