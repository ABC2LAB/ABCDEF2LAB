#!/bin/bash
# b/after.sh 시험(가짜 작업 트리, Docker·모델 호출 없음): 단계가 하나라도 실패하면 곧바로 비정상 종료하고 뒤 단계를 부르지 않는지,
# 다시 돌렸다가 실패하면 앞선 산출물이 남지 않는지(b-after.ok 포함), 다 통과하면 산출물과 b-after.ok가 생기는지 본다.
# 가짜 트리의 scripts/eval/*.py는 FAIL_STEP 이름이면 종료 2, 아니면 자기 출력 파일을 쓰고 부른 순서를 calls.log에 남긴다.
# 사용: bash tests/test_b_after.sh
set -u
H=$(cd "$(dirname "$0")/.." && pwd)
T=$(mktemp -d); trap 'rm -rf "$T"' EXIT
FAIL=0
ok() { echo "ok   $1"; }
bad() { echo "FAIL $1"; FAIL=1; }
TREE=$T/tree; RUN=$T/session/vampi/runs/baseline-x
mkdir -p "$TREE/scripts/eval" "$RUN"
git -C "$TREE" init -q && git -C "$TREE" -c user.email=t@t -c user.name=t commit -q --allow-empty -m t
for s in b_candidates gt_compare endpoint_coverage run_metrics; do
  cat > "$TREE/scripts/eval/$s.py" <<EOF
import os, sys
open(os.environ["CALLS"], "a").write("$s\n")
if os.environ.get("FAIL_STEP") == "$s":
    sys.exit(2)
args = sys.argv[1:]
if "--gt" in args and os.environ.get("GTLOG"):
    open(os.environ["GTLOG"], "a").write(args[args.index("--gt") + 1] + "\n")
for flag in ("--out", "--json"):
    if flag in args:
        open(args[args.index(flag) + 1], "w").write("{}")
print("# $s")
EOF
done
printf '{"session":"%s","tree":"%s"}' "$T/session" "$TREE" > "$T/current.json"
run_after() {  # run_after <FAIL_STEP 또는 빈 값> → 종료 코드
  : > "$T/calls.log"
  CALLS=$T/calls.log FAIL_STEP=$1 JINDO_RUNS=$T/runs B_CURRENT=$T/current.json bash "$H/b/after.sh" vampi > "$T/out" 2>&1
}
outputs() { ls "$RUN" | grep -E '^b-(candidates|gt|endpoints|metrics|after)' | tr '\n' ' '; }
# 1) b-export.json 없음·비어 있음 → 3, 아무 단계도 부르지 않음
run_after ""; rc=$?
[ $rc = 3 ] && [ ! -s "$T/calls.log" ] && ok "b-export 없음 → 3" || bad "b-export 없음 rc=$rc"
: > "$RUN/b-export.json"; run_after ""; rc=$?
[ $rc = 3 ] && [ ! -s "$T/calls.log" ] && ok "빈 b-export → 3" || bad "빈 b-export rc=$rc"
echo '{}' > "$RUN/b-export.json"
# 2) 다 통과 → 0, 네 단계 순서대로, 산출물·b-after.ok
run_after ""; rc=$?
[ $rc = 0 ] && [ "$(tr '\n' ' ' < "$T/calls.log")" = "b_candidates gt_compare endpoint_coverage run_metrics " ] && [ -f "$RUN/b-after.ok" ] \
  && ok "다 통과 → 0·b-after.ok" || bad "다 통과 rc=$rc calls=$(tr '\n' ' ' < "$T/calls.log") $(outputs)"
# 3) 단계마다 실패: 그 단계에서 멈추고(뒤 단계 안 부름) 종료 2, 앞선 산출물(앞 회차 통과분 포함)이 하나도 안 남음
for s in b_candidates gt_compare endpoint_coverage run_metrics; do
  run_after "" >/dev/null; [ -f "$RUN/b-after.ok" ] || bad "$s 앞 통과 준비 실패"
  run_after "$s"; rc=$?
  last=$(tail -1 "$T/calls.log")
  left=$(outputs)
  if [ $rc = 2 ] && [ "$last" = "$s" ] && [ -z "$left" ] && grep -q "after_failed step=$s rc=2" "$T/out"; then ok "$s 실패 → 2·뒤 단계 없음·산출물 없음"
  else bad "$s 실패 rc=$rc last=$last left=[$left]"; fi
done
# 4) 정답 비교·엔드포인트 집계가 받는 정답지 폴더(둘 다)는 대상 설정의 gt_dir(없으면 대상 이름) — Juice Shop은 juice-shop-v15, 모르는 대상은 2·단계 안 부름(감독 D-64)
JRUN=$T/session/juiceshop/runs/baseline-x; mkdir -p "$JRUN"; echo '{}' > "$JRUN/b-export.json"
gt_of() {  # gt_of <대상> → 종료 코드, gt_compare가 받은 --gt는 $T/gt.log
  : > "$T/calls.log"; : > "$T/gt.log"
  CALLS=$T/calls.log GTLOG=$T/gt.log FAIL_STEP= JINDO_RUNS=$T/runs B_CURRENT=$T/current.json bash "$H/b/after.sh" "$1" > "$T/out" 2>&1
}
gt_of vampi; rc=$?
[ $rc = 0 ] && [ "$(sort -u "$T/gt.log")" = evaluation-gt/vampi/challenges.json ] && [ "$(wc -l < "$T/gt.log")" = 2 ] && ok "vampi 정답지 폴더 = 대상 이름" || bad "vampi 정답지 rc=$rc $(cat "$T/gt.log")"
gt_of juiceshop; rc=$?
[ $rc = 0 ] && [ "$(sort -u "$T/gt.log")" = evaluation-gt/juice-shop-v15/challenges.json ] && [ "$(wc -l < "$T/gt.log")" = 2 ] && ok "juiceshop 정답지 폴더 = gt_dir" || bad "juiceshop 정답지 rc=$rc $(cat "$T/gt.log")"
mkdir -p "$T/session/dvwa/runs/baseline-x"; echo '{}' > "$T/session/dvwa/runs/baseline-x/b-export.json"
gt_of dvwa; rc=$?
[ $rc = 2 ] && grep -q unknown_target:dvwa "$T/out" && [ ! -s "$T/calls.log" ] && ok "모르는 대상 → 2·단계 안 부름" || bad "모르는 대상 rc=$rc"
[ $FAIL = 0 ] && echo "test_b_after: 전부 통과" || { echo "test_b_after: 실패 있음"; exit 1; }
