#!/bin/bash
# 합성 회차 하나(무료, 스크립트 모델 — 모델 키·외부 송신 없음): 커밋 하나의 제품을 실제로 끝까지 한 번 돌린다.
#   준비(prepare_synth.sh) → 설정 채우기(fill_config.py) → 러너(그 커밋 트리의 scripts/eval/runner.py, keep_wrapper.py로 감쌈) → 판정.
# 판정(VREF_PASS_RULE):
#   same(기본) : 러너 complete + 제품 completed + 기준선과 비교(compare_runs.py) 전부 SAME
#   base       : 러너 complete + 제품 completed(기준선을 새로 만들 때 — 비교할 기준선이 없다)
#   conc       : 그 커밋 트리의 synthetic_concurrency_check.py 종료 코드 0(동시 실행 계획)
# 실패 회차만 진단 로그·Host 저널·컨테이너 로그 사본을 <출력>/keep/<회차>/에 남긴다(통과면 지운다). 저장소 밖.
# 회차 중 그 회차 컨테이너에 exec·inspect·logs를 하지 않는다(회차 경계 기록이 무효가 된다).
# 사용: verify_ref.sh <커밋> <이름> [기준선 회차 디렉터리]
#   환경(선택): VREF_PLAN(합성 계획 경로, 기본 그 커밋의 deploy/eval/synthetic/vampi.json) · VREF_PASS_RULE ·
#     VREF_REQUEST_BUDGET · VREF_SPLIT_LLM_RECORDS=1 · JINDO_HOST_LISTEN(fill_config.py)
set -euo pipefail
. "$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)/paths.sh"
SY=$JINDO_HOME/synth
SHA=$(git -C "$JINDO_REPO" rev-parse --verify "${1:?커밋}^{commit}"); NAME=${2:?이름}; BASE=${3:-}
S12=${SHA:0:12}
RULE=${VREF_PASS_RULE:-same}
case "$RULE" in same|base|conc) ;; *) echo "VREF_PASS_RULE은 same·base·conc"; exit 2;; esac
[ "$RULE" != same ] || [ -f "$BASE/runner-result.json" ] || { echo "baseline_missing — 기준선이 없으면 dev_synth.sh --make-baseline 먼저"; exit 2; }
bash "$SY/prepare_synth.sh" "$SHA"
IMG=$JINDO_RUNS/synth/images-$S12.json
WT=$(python3 -I -c 'import json,sys;print(json.load(open(sys.argv[1]))["worktree"])' "$IMG")
OUT=$JINDO_RUNS/synth/vref/$NAME
install -d -m 700 "$JINDO_RUNS/synth/vref" "$OUT" "$OUT/runs"
PLAN=${VREF_PLAN:-$WT/deploy/eval/synthetic/vampi.json}
[ -f "$PLAN" ] || { echo "plan_missing $PLAN"; exit 2; }
echo "commit $SHA name $NAME rule $RULE out $OUT base ${BASE:-none} plan ${PLAN#$WT/}"
python3 -I "$SY/fill_config.py" "$IMG" "$OUT" "$PLAN" > /dev/null
# 이번 호출이 만든 회차 디렉터리만 판정한다: 같은 이름으로 다시 돌리면 전에 통과한 회차가 남아 있을 수 있다(그걸 읽으면 거짓 통과).
BEFORE=$(ls -d "$OUT"/runs/ours-* 2>/dev/null | sort || true)
cd "$WT"
set +e
python3 -I -B "$SY/keep_wrapper.py" "$WT" "$OUT/keep" -- --config "$OUT/runner.json" --preflight "$OUT/preflight.json" \
  --side ours --condition "vref-$NAME" --repeat 1 > "$OUT/run.stdout" 2> "$OUT/run.stderr"
echo "runner exit $?"
AFTER=$(ls -d "$OUT"/runs/ours-* 2>/dev/null | sort)
NEW=$(comm -13 <(printf '%s\n' "$BEFORE" | sed '/^$/d') <(printf '%s\n' "$AFTER" | sed '/^$/d'))
NNEW=$(printf '%s' "$NEW" | grep -c .)
set -e
[ "$NNEW" = 1 ] || { echo "FAIL rule=$RULE new_run_dirs=$NNEW — 이번 호출이 만든 회차가 하나가 아님(러너 오류는 $OUT/run.stderr)"; exit 1; }
RUN=$NEW
# 비교기 종료 코드로 판정한다: 0 전부 SAME · 1 DIFF · 그 밖은 비교기 오류(통과 아님)
CMP_RC=0
: > "$OUT/compare.txt"
if [ "$RULE" = same ]; then
  set +e; python3 -I "$SY/compare_runs.py" "$BASE" "$RUN" > "$OUT/compare.txt" 2>&1; CMP_RC=$?; set -e
  grep -E '^[a-z0-9_]+ (SAME|DIFF)' "$OUT/compare.txt" | cut -c1-300 || true
  echo "compare rc=$CMP_RC"
fi
KEEP="$OUT/keep/$(basename "$RUN")"
STATES=$(python3 -I -c 'import json,sys
def r(p, *k):
    try:
        v = json.load(open(p))
        for x in k: v = v[x]
        return v
    except Exception: return "missing"
print(r(sys.argv[1]+"/runner-result.json","status"), r(sys.argv[1]+"/product-end.json","final","state"))' "$RUN")
PASS=0
case "$RULE" in
  same) [ "$STATES" = "complete completed" ] && [ "$CMP_RC" = 0 ] && grep -q '^compare SAME$' "$OUT/compare.txt" && PASS=1 ;;
  base) [ "$STATES" = "complete completed" ] && PASS=1 ;;
  conc) python3 -I -B "$WT/scripts/eval/synthetic_concurrency_check.py" "$RUN" > "$OUT/concurrency-check.json" 2>&1 && PASS=1
        cut -c1-700 "$OUT/concurrency-check.json" ;;
esac
# 지우기 전에 요약만 남긴다: E² 요청별 지연·마지막 모델 요청까지 시간, 모델 도구 오류 수·Host 근거 상한
# 요약은 판정에 쓰지 않는다: 실패해도 FAIL/pass 줄까지 간다(set -e로 빠지지 않게).
python3 -I -B "$SY/synth_timing.py" "$RUN" "$KEEP" > "$OUT/timing-summary.json" 2>&1 || true; echo "timing $(cut -c1-400 "$OUT/timing-summary.json")"
python3 -I -B "$SY/proof_summary.py" "$KEEP" > "$OUT/proof-summary.json" 2>&1 || true; echo "proof $(cut -c1-600 "$OUT/proof-summary.json")"
if [ "$PASS" = 1 ]; then rm -rf "$KEEP"; echo "pass rule=$RULE states=$STATES run=$RUN keep=removed"
else echo "FAIL rule=$RULE states=$STATES run=$RUN keep=$KEEP ($(find "$KEEP" -type f 2>/dev/null | wc -l) files)"; exit 1; fi
