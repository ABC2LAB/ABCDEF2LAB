#!/bin/bash
# E③ 새 흐름 체인(12/7 사용자, 12/8 마무리): dev 합성 둘 → VAmPI → crAPI → NodeGoat
# (최초 회차 → 후보 고르기 → 후속 검토 → 원본 보고서 투영 → 조치·이행점검). NodeGoat는 E③ 선언이 JSON 응답만 받아 후속 검토가
# 안 되면 결과로 적고 넘어간다. 후속 검토가 두 번째부터 거절돼도 리셋하지 않는다. 막히면 거기서 멈춘다(설치는 둔다).
# 조건: Qwen4(primeintellect/fp8, 기본 — E3F_MODEL_ID로 바꿈), 시험 계정 둘, 요청 800 · 3600초 · 회차 $4 · 체인 $10.
#
# 사용: chain_e3flow.sh <dev 커밋>
# 환경(선택): E3F_TARGETS(기본 "vampi crapi nodegoat") · E3F_MAX_REQUESTS(기본 800) · E3F_INITIAL_ONLY=1(고르기·후속 검토 뺌) ·
#   E3F_D_MIN(디스크 여유 GB 기준, 기본 50) · MIN_COMMIT_GB(메모리 기준 GB, 기본 4 — 낮추려면 사용자 결정이 있어야 한다) ·
#   CHAIN_PURPOSE(compare = 비교 회차, 기본 · flowcheck = 흐름 확인용) · CHAIN_FOLLOWUP_PLAN_UNAVAILABLE_OK=1(README) ·
#   E3F_SYNTH_PASSED(합성 대본이 없을 때만) · CHAIN_VAMPI_IMAGE(VAmPI 이미지 ID 고정, 비우면 저장소에서 빌드) ·
#   CHAIN_ANSWER_DECLARED_POLICY(기본 1 — 선언이 활성인 대상의 '인증 없이 열림' 정책 질문에 대본이 선언과 같은 답, 비교 회차에서도.
#   D2·감독 D-29. 0이면 답하지 않음 — README) ·
#   E3F_MODEL_ID·E3F_PROVIDER_SLUG·E3F_PROVIDER_NAME(기본 Qwen4·primeintellect/fp8·PrimeIntellect. 같은 빌드로 모델만 바꿔 제품 결함과
#   모델 한계를 가르는 확인 회차용 — AGENTS.md 기준 모델 절. 제공자 tag와 이름은 같이 주거나 같이 비운다)
# 시작 전 검사(하나라도 걸리면 돈 드는 호출 전에 멈춘다): 디스크 여유 · 호스트 시계 어긋남(70초에 0.5초 이하) · 키·계정 한도 $6 이상 ·
#   메모리(30초마다 최대 60분 기다림) · 다른 컨테이너 없음 · dev 합성 둘 통과(이미 통과한 커밋이면 다시 안 돌림).
# 측정 구간 시작·끝 알림은 돌리는 사람이 같은 기계를 쓰는 사람에게 한다(그 사이 Docker·빌드·무거운 시험을 쉬게). 도는 동안 $JINDO_RUNS/MEASURING 파일을 둔다.
# 판정 읽기: real_multi3.sh의 후속 검토 단계가 review_verdicts.py(후보 검증 기록 + 판정 행)로 확정 여부를 읽고, 둘 다 못 읽거나
#   둘이 어긋날 때만 멈춘다(12/7 사용자).
set -u
. "$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)/paths.sh"
MODEL_ID=${E3F_MODEL_ID:-qwen/qwen4-35b-a3b}
PROVIDER_SLUG=${E3F_PROVIDER_SLUG:-}; PROVIDER_NAME=${E3F_PROVIDER_NAME:-}
if { [ -z "$PROVIDER_SLUG" ] && [ -n "$PROVIDER_NAME" ]; } || { [ -n "$PROVIDER_SLUG" ] && [ -z "$PROVIDER_NAME" ]; }; then
  echo "provider_slug_name_pair — 제공자 tag와 이름은 같이 준다. 시작 안 함"; exit 2
fi
PROVIDER_SLUG=${PROVIDER_SLUG:-primeintellect/fp8}; PROVIDER_NAME=${PROVIDER_NAME:-PrimeIntellect}
RR=$JINDO_HOME/chain; I=$JINDO_HOME/install; G=$JINDO_HOME/gates
mkdir -p -m 700 "$JINDO_RUNS" "$JINDO_CHAIN_OUT"
touch $JINDO_RUNS/MEASURING; trap 'rm -f $JINDO_RUNS/MEASURING' EXIT
SHA=$(git -C "$JINDO_REPO" rev-parse --verify "${1:?dev 커밋}^{commit}") || { echo "bad_sha"; exit 2; }
S8=${SHA:0:8}; OUT=$JINDO_RUNS/synth/dev_synth-$S8.out
TG=${E3F_TARGETS:-vampi crapi nodegoat}; MR=${E3F_MAX_REQUESTS:-800}; IO=${E3F_INITIAL_ONLY:-0}
echo "chain_start $(date -u +%FT%TZ) sha=$S8 targets=$TG requests=$MR initial_only=$IO purpose=${CHAIN_PURPOSE:-compare} declared_policy_answer=${CHAIN_ANSWER_DECLARED_POLICY:-1}"
# 12/10 민준은 비교 회차에서 대본 답을 막았다. D2(감독 D-29)부터 비교 회차에서도 켠다(기본 1) — 막음을 뺐다.
# 시작 전 검사 결과(어느 방식으로 읽었는지 포함)를 한 줄 JSON으로 모아 결과 폴더 run-meta.json에 넘긴다.
GATES=$(mktemp); export CHAIN_GATES_FILE=$GATES
# 디스크: WSL이면 Windows 드라이브(JINDO_WIN_DRIVE, 기본 D), 아니면 Docker 데이터 폴더 df. 기준 E3F_D_MIN(기본 50GB). 못 읽으면 시작 안 함.
# 모델 호출 기록(llm_records)은 회차당 최대 1GiB까지 커질 수 있어 대상 수만큼 디스크 기준에 더한다(#1196).
NT=$(echo $TG | wc -w); DNEED=$(( ${E3F_D_MIN:-50} + NT * ${E3F_LLM_RECORDS_GB_PER_RUN:-1} ))
DISK=$(MIN_DISK_GB=$DNEED python3 -I $G/resources.py disk); DRC=$?
echo "disk $DISK"; echo "$DISK" >> $GATES
[ $DRC = 0 ] || { echo "disk_low_or_unknown — 시작 안 함"; exit 2; }
bash $G/clock_gate.sh $GATES || exit 2
CREDIT=$(python3 -I $G/credit_check.py 6); CRC=$?
echo "credit $CREDIT"; [ $CRC = 0 ] || { echo "credit_below_6_or_unknown — 시작 안 함"; exit 3; }
gate() { # 기준은 그대로(heavy_ok.sh), 통과할 때까지 30초마다 최대 60분 기다린다(Windows 여유 메모리가 오르내린다)
  local W=0
  until $G/heavy_ok.sh >/dev/null; do W=$((W+1)); [ $W -lt 120 ] || { python3 -I $G/resources.py memory | tee -a $GATES; return 1; }; sleep 30; done
  # run-meta.json은 JSON 줄만 읽으므로 heavy_ok.sh 줄 대신 resources.py memory JSON(읽은 방식 포함)을 그대로 붙인다
  echo "gate_ok after_wait=$((W*30))s $(python3 -I $G/resources.py memory | tee -a $GATES)"
}
gate || { echo "heavy_not_ok 60분 — 시작 안 함"; exit 9; }
# 이 설치(JINDO_PROJECT)만 볼륨까지 내린다(합성과 고정 IP가 겹친다). 다른 프로젝트는 건드리지 않는다.
if [ -n "$(docker ps -aq --filter label=com.docker.compose.project=$JINDO_PROJECT)$(docker volume ls -q --filter label=com.docker.compose.project=$JINDO_PROJECT)" ]; then
  bash $I/down.sh > $JINDO_STATE/down-chain.out 2>&1; echo "install_down rc=$?"
fi
LEFT="$(docker ps -aq --filter label=com.docker.compose.project=$JINDO_PROJECT | wc -l)/$(docker volume ls -q --filter label=com.docker.compose.project=$JINDO_PROJECT | wc -l)"
echo "install_left containers/volumes=$LEFT"; [ "$LEFT" = "0/0" ] || { echo "install_not_clean — 멈춤"; exit 2; }
[ "$(docker ps -q | wc -l)" = 0 ] || { echo "containers_running — 시작 안 함(다른 세션 컨테이너면 확인)"; exit 9; }
# 유료 회차는 dev 합성(기본+동시 두 회차)을 통과한 커밋에서만 돈다(공통 규칙). 합성 대본은 synth/dev_synth.sh(러너 대본 PR 2).
# 합성 대본이 아직 없는 저장소에서는 다른 곳에서 합성을 통과한 커밋일 때만 E3F_SYNTH_PASSED=<그 커밋>으로 넘긴다(run-meta.json에 남는다).
SYNTH=$JINDO_HOME/synth/dev_synth.sh
mkdir -p -m 700 "$JINDO_RUNS/synth"
if grep -q "^exit=0 " "$OUT" 2>/dev/null && [ "$(grep -c '^pass ' "$OUT")" = 2 ]; then
  echo "synth_already_passed $S8"
elif [ ! -f "$SYNTH" ]; then
  [ -n "${E3F_SYNTH_PASSED:-}" ] && [ "$(git -C "$JINDO_REPO" rev-parse --verify "${E3F_SYNTH_PASSED}^{commit}" 2>/dev/null)" = "$SHA" ] ||
    { echo "synth_script_missing — 합성 대본(synth/dev_synth.sh)이 없음. 다른 곳에서 합성을 통과한 커밋이면 E3F_SYNTH_PASSED=$SHA"; exit 8; }
  echo "synth_passed_elsewhere $S8 (E3F_SYNTH_PASSED, 운영자 진술)"
  printf '{"gate":"synth","state":"passed_elsewhere_stated","commit":"%s"}\n' "$SHA" >> $GATES
else
  echo "synth_start $(date -u +%TZ) $SHA"
  bash "$SYNTH" "$SHA" > "$OUT" 2>&1; echo "synth_rc=$?"
  grep -E "^(runner exit|e2_host_journal|e2_product_journal|declarations|pass |FAIL |conc |base vref|conc vref|exit=)" "$OUT" | cut -c1-200
  grep -q "^exit=0 " "$OUT" && [ "$(grep -c '^pass ' "$OUT")" = 2 ] || { echo "synth_not_passed — 실제 회차 시작 안 함"; exit 8; }
  gate || { echo "heavy_not_ok 60분 — 실제 회차 시작 안 함"; exit 9; }
  [ "$(docker ps -q | wc -l)" = 0 ] || { echo "containers_running — 실제 회차 시작 안 함"; exit 9; }
fi
echo "real_start $(date -u +%TZ) targets=$TG model=$MODEL_ID provider=$PROVIDER_SLUG requests=$MR initial_only=$IO run_seconds=3600 run_cost_cap=4 chain_cap=10"
# 12/8 사용자: VAmPI가 이행점검까지 못 가면 crAPI로 넘어가지 않고 멈춘다(E3F_VAMPI_MUST_FINISH=0이면 예전처럼 넘어감).
CHAIN_VAMPI_MUST_FINISH=${E3F_VAMPI_MUST_FINISH:-1} \
CHAIN_TARGETS="$TG" CHAIN_INITIAL_ONLY=$IO CHAIN_MODEL_ID="$MODEL_ID" CHAIN_PROVIDER_SLUG="$PROVIDER_SLUG" CHAIN_PROVIDER_NAME="$PROVIDER_NAME" CHAIN_PROVIDER_ROUTING=pinned4 CHAIN_MAX_REQUESTS=$MR CHAIN_RUN_SECONDS=3600 \
  CHAIN_RUN_COST_CAP_USD=4 COST_CAP_USD=10 bash $RR/real_multi3.sh "$SHA" 65
RC=$?
echo "real_exit=$RC $(date -u +%TZ)"
# 끝난 뒤 볼 것(설치가 떠 있을 때만 된다): bash $RR/after_chain.sh <multi 폴더> $SHA
exit $RC
