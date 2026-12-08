#!/bin/bash
# dev 합성(무료, 모델 호출 없음): dev 커밋 하나로 기본 회차 + 동시 실행 회차를 차례로 돌린다(CONTRIBUTING 7번).
#   기본: 그 커밋의 deploy/eval/synthetic/vampi.json, 판정 = 러너 complete + 제품 completed + 기준선과 비교 전부 SAME
#   동시: 그 커밋의 deploy/eval/synthetic/vampi-concurrent.json, 판정 = synthetic_concurrency_check.py 종료 0
# 기준선: 기계마다 하나 만든다(--make-baseline). 기준선 회차 경로는 $JINDO_RUNS/synth/baseline.json에 남고, 다음 합성부터 그것과 비교한다.
#   기준선은 합성이 통과한 커밋(또는 지금 dev)에서 만든다. 합성 계획·제품 흐름이 일부러 바뀐 PR이 머지되면 새로 만든다(PR에 적는다).
# 사용: dev_synth.sh <dev 커밋>                       → 출력 끝 줄 exit=0이면 통과(두 회차 모두 pass)
#       dev_synth.sh --make-baseline <커밋>            → 기본 회차 하나를 돌려 complete·completed면 기준선으로 등록
# 결과 기록: 표준 출력을 $JINDO_RUNS/synth/dev_synth-<커밋 8자>.out으로 받아 두면 체인(chain_e3flow.sh)이 통과 기록으로 읽는다.
#   bash synth/dev_synth.sh <커밋> | tee $JINDO_RUNS/synth/dev_synth-<커밋 8자>.out
# 측정 구간 시작·끝 알림은 돌리는 사람이 같은 기계를 쓰는 사람에게 한다.
set -u
. "$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)/paths.sh"
SY=$JINDO_HOME/synth; G=$JINDO_HOME/gates
MODE=check
[ "${1:-}" = --make-baseline ] && { MODE=baseline; shift; }
SHA=$(git -C "$JINDO_REPO" rev-parse --verify "${1:?dev 커밋}^{commit}") || { echo "bad_sha"; exit 2; }
S8=${SHA:0:8}
BASEFILE=$JINDO_RUNS/synth/baseline.json
mkdir -p -m 700 "$JINDO_RUNS/synth"
wait_heavy() { local i; for i in $(seq 1 30); do "$G/heavy_ok.sh" > /dev/null && return 0; sleep 60; done; "$G/heavy_ok.sh"; }
[ "$(docker ps -q | wc -l)" = 0 ] || { echo "containers_running — 합성 시작 안 함(다른 설치·회차가 떠 있다)"; exit 9; }
echo "dev $SHA mode $MODE start $(date -u +%FT%TZ)"
if [ $MODE = baseline ]; then
  wait_heavy || { echo "heavy_not_ok"; exit 3; }
  NAME=baseline-$S8-$(date -u +%Y%m%dt%H%M%Sz)
  VREF_PASS_RULE=base timeout 3600 bash "$SY/verify_ref.sh" "$SHA" "$NAME" > "$JINDO_RUNS/synth/vref-$NAME.out" 2>&1; echo "baseline vref rc=$?"
  grep -E "^(runner exit|pass |FAIL )" "$JINDO_RUNS/synth/vref-$NAME.out"
  RUN=$(sed -n 's/^pass rule=base states=complete completed run=\([^ ]*\) .*/\1/p' "$JINDO_RUNS/synth/vref-$NAME.out")
  [ -n "$RUN" ] || { echo "baseline_not_made — 기준선 회차가 complete·completed가 아니다"; echo "exit=1 $(date -u +%FT%TZ)"; exit 1; }
  python3 -I -c 'import json,sys; json.dump({"run": sys.argv[2], "commit": sys.argv[3], "made_at": sys.argv[4]}, open(sys.argv[1], "w"), indent=2)' \
    "$BASEFILE" "$RUN" "$SHA" "$(date -u +%FT%TZ)"
  echo "baseline registered $BASEFILE"
  echo "exit=0 $(date -u +%FT%TZ)"; exit 0
fi
BASE=$(python3 -I -c 'import json,sys; print(json.load(open(sys.argv[1]))["run"])' "$BASEFILE" 2>/dev/null) || true
[ -n "$BASE" ] && [ -f "$BASE/runner-result.json" ] || { echo "baseline_missing — 먼저 bash synth/dev_synth.sh --make-baseline <합성 통과 커밋>"; echo "exit=2 $(date -u +%FT%TZ)"; exit 2; }
echo "base $(basename "$BASE") (commit $(python3 -I -c 'import json,sys; print(json.load(open(sys.argv[1]))["commit"][:8])' "$BASEFILE"))"
RC=0
wait_heavy || { echo "base heavy_not_ok"; exit 3; }
timeout 3600 bash "$SY/verify_ref.sh" "$SHA" "dev-$S8" "$BASE" > "$JINDO_RUNS/synth/vref-dev-$S8.out" 2>&1; echo "base vref rc=$?"
grep -E "^(runner exit|pass |FAIL )" "$JINDO_RUNS/synth/vref-dev-$S8.out"
grep -q "^pass " "$JINDO_RUNS/synth/vref-dev-$S8.out" || RC=1
WT=$JINDO_WORKTREES/synth-${SHA:0:12}
PLAN=$WT/deploy/eval/synthetic/vampi-concurrent.json
if [ ! -f "$PLAN" ]; then echo "conc plan_missing"; RC=1; else
  wait_heavy || { echo "conc heavy_not_ok"; exit 3; }
  VREF_PLAN=$PLAN VREF_PASS_RULE=conc timeout 3600 bash "$SY/verify_ref.sh" "$SHA" "conc-dev$S8" > "$JINDO_RUNS/synth/vref-conc-dev$S8.out" 2>&1; echo "conc vref rc=$?"
  grep -E "^(runner exit|pass |FAIL )" "$JINDO_RUNS/synth/vref-conc-dev$S8.out"
  grep -q "^pass " "$JINDO_RUNS/synth/vref-conc-dev$S8.out" || RC=1
fi
echo "exit=$RC $(date -u +%FT%TZ)"
exit $RC
