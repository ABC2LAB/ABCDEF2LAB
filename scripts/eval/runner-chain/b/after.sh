#!/bin/bash
# 원본(B) 회차 뒤 집계 — 회차 파일만 읽는다(docs/evaluation/runner.md '확인용 회차의 추가 기록' 명령 그대로). 모델 호출·Docker 없음.
# 사용: b/after.sh <vampi|crapi|nodegoat|juiceshop> [회차 폴더]        (회차 폴더 기본: 그 대상의 가장 최근 baseline-* 폴더)
# 환경(선택): B_CURRENT(기본 $JINDO_RUNS/b/current.json) · B_COST_USD(세션 기록의 키 사용 증가분, 사람이 넣는다)
# 만드는 것(회차 폴더 안): b-candidates.json · b-gt.json · b-gt.md · b-endpoints.md · b-metrics.out, 다 끝나면 b-after.ok
# 한 단계라도 실패하면 그 단계 이름과 종료 코드를 내고 곧바로 비정상 종료한다. 시작할 때 앞선 산출물을 지우고, 실패하면 이번에 만든
# 산출물도 지운다 — 다시 돌렸다가 실패했을 때 앞선 결과를 이번 결과로 잘못 읽지 않게. b-after.ok가 있는 폴더만 다 끝난 결과다.
# 정답지(evaluation-gt/<대상 설정 gt_dir, 없으면 대상 이름>)는 채점에만 쓴다.
set -u
. "$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)/paths.sh"
TARGET=${1:?대상}
ALL=${B_CURRENT:-$JINDO_RUNS/b/current.json}
[ -f "$ALL" ] || { echo "b/prepare.sh 먼저"; exit 2; }
SESSION=$(python3 -I -c 'import json,sys;print(json.load(open(sys.argv[1]))["session"])' "$ALL") || exit 2
TREE=$(python3 -I -c 'import json,sys;print(json.load(open(sys.argv[1]))["tree"])' "$ALL") || exit 2
RUN=${2:-$(ls -1dt "$SESSION/$TARGET/runs"/baseline-* 2>/dev/null | head -1)}
[ -n "$RUN" ] && [ -d "$RUN" ] || { echo "run_missing"; exit 2; }
GT=evaluation-gt/$(python3 -I -c 'import json,sys;t=json.load(open(sys.argv[1],encoding="utf-8")).get(sys.argv[2]);print(((t or {}).get("gt_dir") or sys.argv[2]) if isinstance(t,dict) else "")' "$JINDO_HOME/b/targets.json" "$TARGET")
[ "$GT" != evaluation-gt/ ] || { echo "unknown_target:$TARGET"; exit 2; }
OUTPUTS=(b-candidates.json b-gt.json b-gt.md b-endpoints.md b-metrics.out b-after.ok)
clear_outputs() { for f in "${OUTPUTS[@]}"; do rm -f "$RUN/$f"; done; }
step() {  # step <이름> <명령…> — 실패하면 산출물을 지우고 그 종료 코드로 끝낸다
  local name=$1; shift
  "$@"; local rc=$?
  echo "$name rc=$rc"
  if [ $rc != 0 ]; then clear_outputs; echo "after_failed step=$name rc=$rc — 산출물 지움"; exit $rc; fi
}
cd "$TREE" || exit 2
echo "run=$RUN tree=$(git rev-parse --short HEAD) gt=$GT"
clear_outputs
[ -s "$RUN/b-export.json" ] || { echo "b_export_missing — 확인용 회차(purpose=wiring_check)가 아니거나 끝까지 못 감"; exit 3; }
step b_candidates python3 -I scripts/eval/b_candidates.py --export "$RUN/b-export.json" --meter "$RUN/meter" --out "$RUN/b-candidates.json"
step gt_compare bash -c 'python3 -I scripts/eval/gt_compare.py --gt "$1/challenges.json" --judgments "$1/judgments.json" \
  --candidates-json "$2/b-candidates.json" --json "$2/b-gt.json" --markdown > "$2/b-gt.md"' _ "$GT" "$RUN"
step endpoint_coverage bash -c 'python3 -I scripts/eval/endpoint_coverage.py --endpoints "$1/endpoints.json" --gt "$1/challenges.json" \
  --gt-result "$2/b-gt.json" --b-run "$2" --markdown > "$2/b-endpoints.md"' _ "$GT" "$RUN"
# 경로 틀·쓰기/삭제·데이터 변화·정답 하나당 요청/시간(비용은 세션 기록의 키 사용 증가분을 사람이 넣는다: B_COST_USD)
step run_metrics bash -c 'python3 -I scripts/eval/run_metrics.py --run "$1" --gt-result "$1/b-gt.json" --candidates "$1/b-candidates.json" \
  ${B_COST_USD:+--cost-usd "$B_COST_USD"} > "$1/b-metrics.out" 2>&1' _ "$RUN"
date -u +%FT%TZ > "$RUN/b-after.ok"
head -40 "$RUN/b-gt.md" | cut -c1-220
head -30 "$RUN/b-endpoints.md" | cut -c1-220
