#!/bin/bash
# E③ 새 흐름 체인(chain_e3flow.sh)이 끝난 뒤(설치는 떠 있음) 볼 것을 한 번에: 표, 보고서 받기, 목표 닫힌 근거, Worker 멈춤,
# IDOR 짝, 정답지 비교(dev 커밋의 gt_compare·evaluation-gt). 대상에는 아무것도 보내지 않는다(보고서 GET만).
# 사용: after_chain.sh <multi 폴더> <dev 커밋>   결과: <multi 폴더>/after/
set -u
S=${1:?multi 폴더}; SHA=${2:?dev 커밋}
. "$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)/paths.sh"
RR=$JINDO_HOME/chain; PY=$JINDO_PY_BROWSER; A=$S/after; LOGIN=$JINDO_STATE/private/login.txt
umask 077; mkdir -p $A
python3 -I $RR/final_table.py $S > $A/table1.out 2>&1; echo "table rc=$?"
python3 -I $RR/final_table2.py $S > $A/table2.out 2>&1; echo "table2 rc=$?"
G=$A/gt; mkdir -p $G/scripts/eval
for f in gt_compare.py ground_truth.py; do git -C "$JINDO_REPO" show $SHA:scripts/eval/$f > $G/scripts/eval/$f || { echo "gt_extract_failed"; exit 2; }; done
git -C "$JINDO_REPO" archive $SHA evaluation-gt | tar -x -C $G || { echo "gt_extract_failed"; exit 2; }
for D in $S/run[0-9]*-*; do
  NAME=$(basename $D); N=${NAME#run}; N=${N%%-*}; T=${NAME#*-}
  TASK=$(tr -dc '0-9' < $D/task.txt 2>/dev/null)
  [ -n "$TASK" ] || { echo "$NAME task_unknown"; continue; }
  echo "== $NAME task=$TASK"
  python3 -I -B $RR/check/goal_close.py $D/llm_records.jsonl > $A/$T-goals.out 2>&1; echo "  goals rc=$? $(tail -1 $A/$T-goals.out)"
  python3 -I -B $RR/check/worker_stop.py $D $TASK > $A/$T-worker.out 2>&1; echo "  worker $(cut -c1-400 $A/$T-worker.out)"
  python3 -I -B $RR/check/idor_pairs.py $D $TASK > $A/$T-idor.out 2>&1; echo "  idor rc=$? $(head -c 500 $A/$T-idor.out)"
  python3 -I -B $RR/check/chain_extra.py $D $TASK > $A/$T-extra.out 2>&1; echo "  extra rc=$?"
  # 12/7: 엔드포인트 채점(endpoint_coverage.py)의 계정 A·B 이름은 계정별 현황 API로만 붙는다. 설치를 내리기 전에 저장한다(읽기만).
  mkdir -p $A/coverage; LOGIN_TXT=$LOGIN python3 -I -c 'import json,sys;sys.path.insert(0,sys.argv[1]);from followup_run import api,token;st,b=api("GET","/api/tasks/%s/account-coverage"%sys.argv[2],tok=token());json.dump({"status":st,"body":b},open(sys.argv[3],"w"));print(st)' $RR $TASK $A/coverage/account-coverage-task$TASK.json > $A/$T-coverage.out 2>&1; echo "  coverage $(cut -c1-60 $A/$T-coverage.out)"
  # 12/8: 요청별 관찰(e2-observations.jsonl, 체인이 회차 뒤 뽑아 둠 — 없으면 여기서 뽑는다)의 계정 판에 라벨을 붙인다(계정별 현황과 수를 맞춘 추정).
  [ -s $D/e2-observations.jsonl ] || python3 -I -B $RR/check/e2_obs_extract.py $D $TASK > $D/e2-observations.out 2>&1
  python3 -I -B $RR/check/account_ref_labels.py $D $A/coverage/account-coverage-task$TASK.json > $A/$T-account-refs.out 2>&1; echo "  account_refs $(cut -c1-300 $A/$T-account-refs.out)"
  LOGIN_TXT=$LOGIN $PY -I -B $RR/check/fetch_reports.py $A $TASK > $A/$T-report.out 2>&1; echo "  report $(cat $A/$T-report.out | cut -c1-100)"
  # 확정 판정은 후속 검토 작업에 있다: 그 대상의 후속 검토 판정 목록을 하나로 합친다(최초 회차 목록은 비어 있어야 정상).
  python3 -I -c 'import glob,json,sys
items=[]
for p in glob.glob(sys.argv[1]+"/review[0-9]*-"+sys.argv[2]+"/candidate-*/api-product-verdicts.json"):
    b=(json.load(open(p)).get("body") or {})
    items+=b.get("items") or []
json.dump({"body":{"items":items}},open(sys.argv[3],"w"))' $S $T $A/$T-verdicts.json
  E3=""
  [ $T = vampi ] && E3="--e3-read book=GET:/books/v1/{id}"
  # 12/8: crAPI 선언이 full(종류 다섯)이라 선언의 조회 경로를 종류마다 넘긴다(경로는 crapi_declaration.py의 선언 그대로, 정답지 아님).
  # Juice Shop(감독 D-62): 선언 종류 users 하나(chain/juiceshop_declaration.py 그대로, 정답지 아님)
  [ $T = juiceshop ] && E3="--e3-read users=GET:/api/Users/{id}"
  [ $T = crapi ] && E3="--e3-read mechanic_report=GET:/workshop/api/mechanic/mechanic_report --e3-read order=GET:/workshop/api/shop/orders/{id} --e3-read service_request=GET:/workshop/api/mechanic/service_request/{id} --e3-read vehicle_location=GET:/identity/api/v2/vehicle/{id}/location --e3-read vehicle_service_requests=GET:/workshop/api/merchant/service_requests/{id}"
  # 정답지 폴더 이름은 대상 설정 gt_dir(Juice Shop juice-shop-v15, 그 밖 대상 이름) — b/gt_dir.py
  GTD=$(python3 -I $JINDO_HOME/b/gt_dir.py $T) || { echo "  gt $GTD"; continue; }
  python3 -I -B $G/scripts/eval/gt_compare.py --gt $G/evaluation-gt/$GTD/challenges.json --judgments $G/evaluation-gt/$GTD/judgments.json \
    --report $A/report-check/task$TASK.html --verdicts $A/$T-verdicts.json $E3 --json $A/$T-gt.json --markdown > $A/$T-gt.md 2>&1
  echo "  gt rc=$? $A/$T-gt.md"
done
