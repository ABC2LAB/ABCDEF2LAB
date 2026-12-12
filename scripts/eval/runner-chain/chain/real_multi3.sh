#!/bin/bash
# 다음 실제 회차(사용자 12/1 밤 구성): 고친 것이 머지된 뒤 사용자가 주는 dev 커밋, dev 합성(기본+동시) 통과 뒤.
# real_multi2.sh(12/1 저녁)과 달라진 것:
#   - 설치 대본 install/(프로젝트 JINDO_PROJECT). 다른 compose 설치가 떠 있으면 시작하지 않는다.
#   - VAmPI 앱 DB를 볼륨(vampi-db)에 둔다. 준비 단계에서 A가 고정 제목 책 하나를 만든다(vampi_book.py). vulnerable을 바꿀 때
#     /createdb·계정 다시 가입을 하지 않고(switch_vampi_vuln.sh), 바꾼 뒤 B가 A의 책을 읽으면 200(1)/404(0)인지 확인한다.
#   - 이행점검 대상은 1회차 E③가 확정한 책 BOLA(E③가 만든 표식 책)다(사용자 12/1 밤, §21 후속 실행 v1은 E③ 확정 항목만). 조치 저장도
#     그 확정 항목으로(remediation_steps.py save-e3-confirmed — 후속 실행 구현 뒤 맞춤). 확정이 없으면 후속 실행할 게 없고 그 이유를 보고한다.
#     고정 제목 책 준비(vampi_book.py)는 두지만 이행점검엔 쓰지 않는다.
#   - crAPI 준비: A가 가입 메일의 VIN·PIN으로 차량 하나 등록, 정비 보고서 하나 만들고 조회 모양 확인(crapi_vehicle.py, 값 기록 안 함).
#     그 뒤 정비 보고서 E③ 선언을 제품 선언 API로 넣는다(crapi_declaration.py, #1057 안 1 read.id_query — 서버 구현이 머지돼야 저장됨,
#     화면 입력 칸은 아직 없어 화면 단계 7 대신 API).
#     12/8 사용자: 선언 기본은 full(경로에 ID가 있는 소유자 전용 자원 전부 — 주문·정비 접수·차량 위치·차량별 접수 목록 + 정비 보고서).
#     두 계정 주문 하나씩 준비(crapi_order.py). 선언이 거절되거나 넣은 것과 다르게 저장되면 **멈춘다**(다른 모양으로 되돌려 넣지 않는다).
#     12/9 민준: 쿠폰 시드 점검(crapi_coupon.py) — 시드 쿠폰이 200이 아니면 멈춘다. 임의 코드 500은 원래 동작이라 기록만.
#   - CHAIN_SETUP_ONLY=1: 설치·대상 등록·준비·선언 저장까지만 하고 끝낸다(회차 없음, 모델 키 넣지 않음, 시계 검사 건너뜀).
#   - 보고: 회차마다 탐색 계정 전환 도구 호출 수, 계정별 로그인 뒤 탐색 요청 수(login-summary v2 + 시간순 추정).
#   - 정비 접수 주소(mechanic_api)는 설치 환경마다 다른 값이다. 기본은 리허설 multi overlay의 내부 주소, 다른 설치는 CRAPI_MECHANIC_API.
# 12/2 위임 체인(사용자, [기존] 넘김 dev a96a14aa = #1068·#1073(①③⑤)·#1078(④) 머지): VAmPI 전체 2회차와 옛 이행점검 판정을 빼고
#   프로그램 이행점검 후속 실행(#1073 API)으로 바꿨다. 순서: 1 VAmPI(vulnerable=1) → E③ 확정 항목(product-verdict-*, outcome confirmed·
#   available, 실행당 8개까지)으로 조치 저장 → vulnerable=0(/createdb 없음, DB 볼륨) → 후속 실행(요청 → 계획 → 승인 → 끝까지 조회, 기대 fixed)
#   → 2 NodeGoat(한 회차, 조치·옛 이행점검 없음) → 3 crAPI(정비 보고서 E③ 선언). 클라이언트 followup_run.py(⑦ accept_followup.py 사본).
#   확정 항목이 없으면 후속 실행 없이(그 이유를 표에) NodeGoat로 넘어간다. 후속 실행이 이상하게 끝나면(끝 상태 completed 아님·900초 시한·
#   API 거부·결과 수 다름) 또는 vulnerable=0인데 reproduced면, 조치 저장이 확정 항목을 못 저장하면 해제·복구 없이 자료 남기고 멈춘다.
#   리셋 안 하고 리셋 확인만 누르는 것은 하지 않는다. 옛 판은 real_multi3.sh.bak-1202handoff.
# 12/2 사용자(위임 체인 뒤): 세 회차 다 요청 예산 전에 시간 상한(제품 기본 run_seconds 1800)으로 끝났다. 다음 체인부터 요청 예산 800
#   (탐색 상한 50% = 400) + run_seconds 3600(제품 최대) + 러너 회차당 65분(chain_next.sh). 이번 속도로 800건 ≈ 3300초. 공식 측정 설정은 별개.
#   멈춤 규칙은 회차 단위만(stop_check.py 12/2), crAPI 확정은 run_one 종류 crapi + crapi_confirm_check.py.
# 아래는 12/1 저녁 머리말(설치 줄은 위로 대체):
#   구성은 12/1 오전과 같다: 대상 셋 한 설치, 제품 기본 넘김(fallback), 단가 상한 = 재조회 ×1.5, 점검당 $2, llm_records 켬,
#   대상별 시험 계정 둘(로그인 방식 비움), 회차당 최대 50분(인자).
#   순서: 1 VAmPI(vulnerable=1) → 조치 저장 → vulnerable=0 다시 켬 → 2 VAmPI 다시 → 이행점검 판정(본 대로, 안전한 응답이면 fixed)
#         → 3 NodeGoat → 조치 저장 → 4 NodeGoat 다시 → 이행점검 판정(본 대로, fixed 없음) → 5 crAPI
#   멈춤(사용자): 회차 마감 실패·E② Host 막힘이면 해제·복구하지 않고 자료(진단 로그·Host 저널·컨테이너 로그·API 응답)부터 남기고 멈춘다.
#   1회차 안전장치(오전과 같음): 모델이 시험 계정으로 로그인 못 했거나 보내기 전 검사 막힘이 있으면 멈춘다. 거짓 CONFIRMED 의심도 멈춘다.
# 회차 도중에는 제품 API로만 본다(컨테이너 명령은 회차와 회차 사이에만). 값은 출력하지 않는다. 끝나도 설치는 둔다.
# 12/2 사용자(두 번째 체인 뒤, 옛 판 .bak-1202c):
#   - 회차 모델 비용 상한 $4(REHEARSAL_COST_CAP_USD, CHAIN_RUN_COST_CAP_USD로 바꿈). 체인 상한 $8(cost_check)은 그대로.
#   - 반복 회차(고친 것 확인)는 VAmPI → 조치 저장 → vulnerable=0 → 후속 실행 → crAPI만. NodeGoat 뺌. 대상 목록 CHAIN_TARGETS(기본 "vampi crapi",
#     vampi는 늘 맨 앞). VAmPI·crAPI가 기준을 다 통과하면 그다음 체인에 NodeGoat 한 번: CHAIN_TARGETS="vampi crapi nodegoat".
#   - 대상별 요청 예산 CHAIN_REQ_<대상>(예 CHAIN_REQ_nodegoat=400): 그 대상만 화면 등록 대신 register_target_api.py로 requests를 정해 등록·승인
#     (회차 요청 예산 = 대상 requests, 설치 상한 이하). 없으면 화면 등록(설치 상한 그대로).
#   - 시간 상한은 제품이 설치 전체 값 하나(runtime_limits.workflow.run_seconds)라 대상별로 못 준다. 러너 대기 분 CHAIN_MIN_<대상>은 줄 수 있지만
#     제품 시간 상한보다 짧으면 러너가 먼저 끊으므로 run_seconds/60+3분보다 짧으면 시작하지 않는다.
# 12/7 E③ 새 흐름(e3-new-flow-runner.md — 러너 개인 메모, 저장소에 없음): 최초 회차는 E③ 없음(initial_run_no_e3 정상) → 대상마다
#   select_candidates.py(정책 조회로 준비된 후보만 id 순서로 e3/v1, 제품이 받은 것만 최대 3개 — 미준비는 사유만 셈) → 후속 검토 자료(후속 작업 판정·Host 저널) → 원본 보고서
#   candidate-N 확정 항목 조치 저장 → 이행점검. VAmPI는 저장 뒤 vulnerable=0(기대 fixed), crAPI는 되돌리지 않음(기대 reproduced).
#   확정 검사(crapi_confirm_check)는 후속 작업 기준. 최초 회차에 확정이 나오면 이상(멈춤). 리셋 없이 리셋 확인만 누르지 않으므로
#   첫 후속 검토가 쓰기를 남기면 다음 검토는 reset_confirmation_missing으로 거절될 수 있다(제품 동작, 그대로 보고).
#   모델은 CHAIN_MODEL_ID(기본 qwen/qwen4-35b-a3b). 한 대상이 로그인만 실패하면 login-skip.json을 남기고 다음 대상으로(12/7 사용자).
#   계정 등록 뒤 두 시험 계정을 일반 회원(member)으로 진술한다(api_account_roles.py, 후속 검토 accounts_unconfirmed 방지).
# 사용: real_multi3.sh <build sha> <회차당 최대 분>
set -u
SHA_IN=${1:?sha}; MAXMIN=${2:?minutes}; MAXMIN_ALL=$MAXMIN
MODEL_ID=${CHAIN_MODEL_ID:-qwen/qwen4-35b-a3b}
# 12/8: 제공자(고정 tag·이름)를 설정으로 받는다. 기본은 지금까지와 같은 PrimeIntellect fp8. 모델만 바꾼 확인 회차(DeepSeek → DeepInfra)에서 쓴다.
PROVIDER_SLUG=${CHAIN_PROVIDER_SLUG:-primeintellect/fp8}; PROVIDER_NAME=${CHAIN_PROVIDER_NAME:-PrimeIntellect}
. "$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)/paths.sh"
I=$JINDO_HOME/install; R=$JINDO_STATE; RR=$JINDO_HOME/chain; G=$JINDO_HOME/gates; PY=$JINDO_PY_BROWSER
PROJ=$JINDO_PROJECT
SHA=$(git -C "$JINDO_REPO" rev-parse --verify "$SHA_IN^{commit}") || { echo "bad_sha"; exit 2; }
TARGETS=${CHAIN_TARGETS:-vampi crapi}; RUNSEC=${CHAIN_RUN_SECONDS:-3600}
# 12/2 밤 사용자: NodeGoat 최종 점검은 NodeGoat 하나만(CHAIN_TARGETS=nodegoat). VAmPI가 들어 있으면 맨 앞이어야 한다(조치·후속 실행 순서).
case " $TARGETS " in *" vampi "*) [ "${TARGETS%% *}" = vampi ] || { echo "chain_targets_vampi_not_first — 시작 안 함"; exit 2; };; esac
for T in $TARGETS; do
  case $T in vampi|crapi|nodegoat|juiceshop) ;; *) echo "unknown_target $T — 시작 안 함"; exit 2;; esac
  RQ=$(eval echo "\${CHAIN_REQ_$T:-}"); MN=$(eval echo "\${CHAIN_MIN_$T:-$MAXMIN}")
  [ -z "$RQ" ] || { [ "$RQ" -ge 1 ] && [ "$RQ" -le "${CHAIN_MAX_REQUESTS:-800}" ]; } || { echo "bad_requests $T=$RQ — 시작 안 함"; exit 2; }
  [ "$MN" -ge $(( RUNSEC / 60 + 3 )) ] || { echo "runner_minutes_below_product_time $T=$MN (run_seconds $RUNSEC) — 시작 안 함"; exit 2; }
  echo "target $T requests=${RQ:-install_max} runner_min=$MN"
done
has_target() { case " $TARGETS " in *" $1 "*) return 0;; esac; return 1; }
# 감독 D-62: Juice Shop은 대상 목록에 있을 때만 설치에 넣는다(없으면 설치·준비가 넣기 전과 같다). ALL_T = 설치에 들어 있는 대상 앱.
ALL_T="nodegoat crapi vampi"; JUICE=0
has_target juiceshop && { ALL_T="$ALL_T juiceshop"; JUICE=1; }
# 12/8: 호스트 벽시계가 뒤로 가는 동안에는 탐색 관찰의 '1초 넘게 미래' 검사에 걸려 회차가 깨진다(A/B 6번째 회차). 설치를 올리기 전에
# 70초 재서 0.5초 넘게 어긋나면 시작하지 않는다(ab_sampling.sh와 같은 기준). 돈 드는 호출 전이라 멈춰도 비용이 없다.
# 12/8 CHAIN_SETUP_ONLY=1: 설치만 띄워 대상 등록·준비·선언 저장까지만 하고 끝낸다(회차 없음). 모델 키를 넣지 않아 제품이 외부 모델을
# 부를 수 없다. 회차가 없으니 시계 검사는 건너뛴다(시계 어긋남은 탐색 관찰 검사에만 걸린다). 설치는 떠 있는 채로 둔다.
SETUP_ONLY=${CHAIN_SETUP_ONLY:-0}
[ "$SETUP_ONLY" = 1 ] && echo "setup_only — 회차 없음, 모델 키 넣지 않음, 시계 검사 건너뜀"
GATES=${CHAIN_GATES_FILE:-$(mktemp)}
if [ "$SETUP_ONLY" != 1 ]; then
  bash $G/clock_gate.sh $GATES || exit 2
fi
# 회차 목적(CHAIN_PURPOSE): compare = 비교 회차(발표·비교 숫자에 쓴다, 기본) · flowcheck = 흐름 확인용(숫자에 섞지 않는다).
# 폴더 이름 앞머리와 run-meta.json의 purpose 칸으로 구분한다(사용자 12/8).
PURPOSE=${CHAIN_PURPOSE:-compare}
case "$PURPOSE" in compare|flowcheck) ;; *) echo "CHAIN_PURPOSE는 compare·flowcheck"; exit 2;; esac
# 정책 질문 대본 답(CHAIN_ANSWER_DECLARED_POLICY, 결정안 unauthenticated-owner-data-decision §6): 후속 검토 뒤 선언에 있는 종류의
# '인증 없이 열림' 정책 질문에 선언과 같은 답(owner_only)을 넣고 그 후보를 다시 고른다(chain/declared_policy_answer.py).
# 12/10 민준: 비교 회차는 답하지 않음(흐름 확인용 crAPI에서만). D2(감독 D-29, 12/11): 비교 회차에서도 켜고(기본 1), 선언이 활성인
# 대상 전부(VAmPI·crAPI)에 쓴다. 선언 종류는 제품 선언 API에서 읽는다(chain/declaration_dump.py). 0이면 예전처럼 답하지 않는다.
ANSWER_POLICY=${CHAIN_ANSWER_DECLARED_POLICY:-1}
case "$ANSWER_POLICY" in 0|1) ;; *) echo "CHAIN_ANSWER_DECLARED_POLICY는 0·1"; exit 2;; esac
# 검증 전용 특권 계정(CHAIN_VERIFICATION_ADMIN, D3·감독 D-31·D-34): 대상 계획(ui-plan.<대상>.json)에 verification_admin 칸이 있는 대상만
# 그 계정을 대상에 준비하고 제품에 검증 전용·그 역할로 진술한다(chain/verification_admin.py). 시점은 계획의 when: before_initial(시드 계정,
# 계정 진술 단계) · after_initial(대상에 새 사용자를 만드는 계정, 최초 회차 뒤·후보 고르기 전 — 모델이 도는 동안 대상 상태를 B와 같게).
# 모델 실행에는 안 실리고 E③ 프로그램 실행(후속 검토·이행점검)에만 결속된다. 기본 1, 0이면 넣지 않는다(D 이전 회차와 같은 계정 구성).
VERIFY_ADMIN=${CHAIN_VERIFICATION_ADMIN:-1}
case "$VERIFY_ADMIN" in 0|1) ;; *) echo "CHAIN_VERIFICATION_ADMIN은 0·1"; exit 2;; esac
VADMIN=()
if [ "$VERIFY_ADMIN" = 1 ]; then
  for T in $TARGETS; do
    VA=$(python3 -I -c 'import json,sys
v=json.load(open(sys.argv[1],encoding="utf-8")).get("verification_admin")
print(":".join([sys.argv[2],v["label"],v["product_role"],v["target_role"],v["when"]]) if isinstance(v,dict) else "")' $I/ui-plan.$T.json $T) ||
      { echo "verification_admin_plan_unreadable $T — 시작 안 함"; exit 2; }
    [ -n "$VA" ] && VADMIN+=(--verification-only-account "$VA")
  done
fi
mkdir -p -m 700 "$JINDO_CHAIN_OUT"
S=$JINDO_CHAIN_OUT/$PURPOSE-$(date -u +%m%dt%H%M%S); mkdir -m 700 $S
[ "$PURPOSE" = flowcheck ] && echo "흐름 확인용 회차 — 비교 회차 숫자에 넣지 않는다." > $S/PURPOSE.txt
[ "$ANSWER_POLICY" = 1 ] && echo "선언이 있는 대상의 '인증 없이 열림' 정책 질문에 러너 대본이 선언과 같은 답을 넣는다(결정안 §6, D2) — 그 답으로 난 확정은 따로 센다(review*-<대상>/declared-policy-answers.json)." >> $S/PURPOSE.txt
# 결과 폴더에 빌드 커밋·기계 이름·돌린 사람·시작 전 검사(어느 방식으로 읽었는지 포함)를 남긴다.
MFLAGS=(); [ "$ANSWER_POLICY" = 1 ] && MFLAGS=(--declared-policy-answer)
MFLAGS+=("${VADMIN[@]}")
python3 -I $G/run_meta.py $S "$SHA" "$PURPOSE" $GATES "${MFLAGS[@]}" || { echo "run_meta_failed — 시작 안 함"; exit 2; }
echo "start $(date -u +%FT%TZ) build=$SHA ($(git -C "$JINDO_REPO" log -1 --format=%s $SHA | cut -c1-80)) out=$S project=$PROJ"
CAPS=$(curl -s --max-time 20 "https://openrouter.ai/api/v1/models/$MODEL_ID/endpoints" | python3 -I -c '
import json,sys
e=[x for x in json.load(sys.stdin)["data"]["endpoints"] if x.get("tag")==sys.argv[1]][0]["pricing"]
print("%d,%d" % (round(float(e["prompt"])*1e12*1.5), round(float(e["completion"])*1e12*1.5)))' "$PROVIDER_SLUG") || { echo "price_lookup_failed"; exit 2; }
echo "model=$MODEL_ID provider=$PROVIDER_SLUG price_caps_micros_per_million=$CAPS"
# 12/2 밤 사용자: 다음 체인부터 설치 관리자 비밀번호 고정. 값은 비밀 파일에서만 읽고 출력·기록하지 않는다(없거나 12자 미만이면 시작 안 함).
ADMIN_PW_FILE=$JINDO_SECRETS/admin-password
[ "$(stat -L -c %a "$ADMIN_PW_FILE" 2>/dev/null)" = 600 ] && [ "$(wc -c < "$ADMIN_PW_FILE")" -ge 12 ] || { echo "admin_password_file_missing — 시작 안 함"; exit 2; }
# 12/3: 시험 계정이 관리자 비밀번호를 같이 쓰지 않게(rh_accounts.py는 이 변수가 있으면 시험 계정에도 씀)
unset REHEARSAL_SIMPLE_PASSWORD
cd $I
JINDO_MULTI_JUICESHOP=$JUICE REHEARSAL_SKIP_MODEL_KEY=$SETUP_ONLY REHEARSAL_PROVIDER_SLUG="$PROVIDER_SLUG" REHEARSAL_PROVIDER_NAME="$PROVIDER_NAME" \
REHEARSAL_ADMIN_PASSWORD_FILE="$ADMIN_PW_FILE" REHEARSAL_MODEL_ID="$MODEL_ID" REHEARSAL_TARGET=multi REHEARSAL_VAMPI_IMAGE="${CHAIN_VAMPI_IMAGE:-}" REHEARSAL_PROVIDER_ROUTING=${CHAIN_PROVIDER_ROUTING:-pinned4} REHEARSAL_TIMEOUT_SECONDS=${CHAIN_TIMEOUT_SECONDS:-170} \
  REHEARSAL_PRICE_CAPS=$CAPS REHEARSAL_COST_CAP_USD=${CHAIN_RUN_COST_CAP_USD:-4} REHEARSAL_LLM_RECORDS=1 REHEARSAL_TARGET_MAX_REQUESTS=${CHAIN_MAX_REQUESTS:-800} REHEARSAL_RUN_SECONDS=$RUNSEC bash ./up.sh "$SHA" > $S/up.out 2>&1; UPRC=$?; echo "up_rc=$UPRC"
grep -E '"install"|login_file|VAmPI 이미지' $S/up.out | cut -c1-300
[ $UPRC = 0 ] || { echo "up_failed — 멈춤"; exit 4; }
# 12/8 샘플링 비교: 설치 입력에 들어간 샘플링을 적고, presence_penalty를 지정했으면 그 값으로 들어갔는지 회차 전에 본다.
grep -m1 '^sampling=' $S/up.out | cut -c1-200
if [ -n "${REHEARSAL_PRESENCE_PENALTY:-}" ]; then
  python3 -I -c 'import json,sys
line=[l for l in open(sys.argv[1],encoding="utf-8") if l.startswith("sampling=")]
ok=bool(line) and json.loads(line[0][len("sampling="):]).get("presence_penalty")==float(sys.argv[2])
sys.exit(0 if ok else 1)' $S/up.out "$REHEARSAL_PRESENCE_PENALTY" || { echo "sampling_not_applied — 회차 시작 안 함(설치는 둠)"; exit 4; }
fi
# 12/3: 시험 계정 비밀번호가 관리자 비밀번호와 같으면 모델로 나가므로 회차 전에 멈춤(값은 출력 안 함, 참/거짓만)
python3 -I -c 'import re,sys;t=open(sys.argv[1],encoding="utf-8").read();a=re.search(r"관리자 비밀번호: (\S+)",t).group(1);u=re.findall(r"시험 계정 \S+: 아이디 \S+ / 비밀번호 (\S+)",t);print("test_accounts=%d same_as_admin=%s"%(len(u),any(x==a for x in u)));sys.exit(1 if any(x==a for x in u) else 0)' $R/private/login.txt || { echo "test_account_uses_admin_password — 회차 시작 안 함(설치는 둠)"; exit 4; }
echo "vampi_vulnerable_env=$(docker inspect --format '{{range .Config.Env}}{{println .}}{{end}}' $PROJ-vampi-1 | grep '^vulnerable=' | cut -d= -f2)"
# 12/8: Windows 값 읽기(powershell)가 가끔 실패(windows_commit_unreadable)해서 10초 간격 세 번까지 다시 본다(기준은 그대로).
{ $G/heavy_ok.sh || { sleep 10; $G/heavy_ok.sh; } || { sleep 10; $G/heavy_ok.sh; }; } || { echo "heavy_not_ok after up — 멈춤(설치는 둠)"; exit 4; }
has_target nodegoat && { bash ./ng_login_check.sh $S/ng-login-check.json > $S/ng-login-check.out 2>&1; echo "nodegoat_seed_login_rc=$?"; }
FIRST=1
for T in $ALL_T; do
  has_target $T || continue
  STEPS=2,3,4; [ $T = vampi ] && STEPS=2,3,4,7
  RQ=$(eval echo "\${CHAIN_REQ_$T:-}")
  if [ -n "$RQ" ]; then  # 대상별 요청 예산: 등록·TXT·승인은 API로(requests=RQ), 화면 단계는 나머지만
    timeout 300 python3 -I register_target_api.py ui-plan.$T.json "$RQ" > $S/register-$T.out 2>&1; RG=$?
    echo "register_$T requests=$RQ rc=$RG"; cut -c1-300 $S/register-$T.out
    [ $RG = 0 ] || { echo "register_failed $T — 멈춤"; exit 3; }
    STEPS=$(echo "$STEPS" | sed 's/^2,3,4,\{0,1\}//')
  fi
  [ $FIRST = 1 ] && STEPS=1${STEPS:+,$STEPS}; FIRST=0   # 단계 1(관리자 로그인)은 첫 대상에서 한 번(옛 판은 nodegoat에서)
  if [ -n "$STEPS" ]; then
    timeout 900 $PY -I rh_ui.py --plan ui-plan.$T.json --steps $STEPS --shots $S/setup-$T > $S/setup-$T.out 2>&1; echo "setup_$T steps=$STEPS rc=$?"
    grep "→" $S/setup-$T.out | cut -c1-200
  fi
  timeout 300 $PY -I api_accounts_only.py ui-plan.$T.json > $S/accounts-$T.out 2>&1; echo "accounts_$T rc=$?"
  grep -q '"login_empty": true' $S/accounts-$T.out || { echo "login_method_not_empty $T — 멈춤"; exit 3; }
  [ "$(grep -c '"credential_configured": true' $S/accounts-$T.out)" -ge 2 ] || { echo "accounts_not_ready $T — 멈춤"; exit 3; }
  # 12/7: E③ 후속 검토는 소유·교차 계정이 일반 회원으로 진술돼 있어야 연다(accounts_unconfirmed). 자격 등록 뒤에 진술한다.
  timeout 120 $PY -I api_account_roles.py ui-plan.$T.json > $S/roles-$T.out 2>&1; RRC=$?; echo "roles_$T rc=$RRC $(cut -c1-300 $S/roles-$T.out)"
  # 닫힌 쪽 실패: 종료 0 + 계획의 모든 계정이 2xx·실제 member일 때만 넘어간다(시간 초과·예외·빈 출력·3xx도 멈춤, 유료 회차 전)
  python3 -I $G/roles_ok.py $S/roles-$T.out ui-plan.$T.json $RRC || { echo "account_roles_failed $T — 멈춤"; exit 3; }
  # D3(감독 D-31): 검증 전용 특권 계정 중 회차 전에 진술하는 것(계획 when=before_initial, 대상 상태를 안 바꾸는 시드 계정). 계획에 칸이
  # 없거나 when이 after_initial이면 종료 2(아무것도 안 함). 닫힌 쪽 실패 — 진술·목록 확인이 어긋나면 유료 회차 전에 멈춘다.
  if [ "$VERIFY_ADMIN" = 1 ]; then
    LOGIN_TXT=$R/private/login.txt timeout 300 python3 -I $RR/verification_admin.py ui-plan.$T.json $PROJ before_initial > $S/verification-admin-$T.out 2>&1; VA=$?
    echo "verification_admin_$T rc=$VA $(tail -1 $S/verification-admin-$T.out | cut -c1-400)"
    [ $VA = 0 ] || [ $VA = 2 ] || { echo "verification_admin_failed $T — 멈춤"; exit 3; }
  fi
done
# 이행점검 준비(VAmPI): A의 고정 제목 책. vulnerable=1이라 B도 200이어야 한다.
if has_target vampi; then
python3 -I $RR/vampi_book.py create $PROJ-vampi-1 $R/private/login.txt rh_tester_a rh_tester_b > $S/vampi-book-create.out 2>&1; VB=$?; cat $S/vampi-book-create.out
python3 -I -c 'import json,sys;d=json.loads(open(sys.argv[1]).read().strip().splitlines()[-1]);sys.exit(0 if d.get("read_as_b")==200 else 1)' $S/vampi-book-create.out && [ $VB = 0 ] || { echo "vampi_book_prep_failed — 멈춤"; exit 3; }
fi
# crAPI 준비(12/8 사용자): A 차량 등록·정비 보고서 하나, 두 시험 계정 주문 하나씩(값 기록 안 함), 그리고 E③ 선언.
# 선언 기본은 full(경로에 ID가 있는 소유자 전용 자원 전부, crapi-선언-점검-1208.md — 러너 개인 메모, 저장소에 없음). 선언이 거절되거나 넣으려던 모양과 다르게 저장됐으면
# 여기서 멈춘다 — 12/1 모양으로 조용히 되돌려 넣지 않는다. 주문 준비가 안 돼도 멈춘다(주문 종류를 볼 객체가 없다). 설치는 둔다.
has_target crapi && {
python3 -I $RR/crapi_vehicle.py $PROJ $R/private/login.txt crapi_a crapi_b > $S/crapi-vehicle.out 2>&1; echo "crapi_vehicle_prep rc=$? $(cut -c1-300 $S/crapi-vehicle.out)"
python3 -I $RR/crapi_order.py $PROJ $R/private/login.txt crapi_a crapi_b > $S/crapi-order.out 2>&1; CO=$?; echo "crapi_order_prep rc=$CO $(cut -c1-600 $S/crapi-order.out)"
[ $CO = 0 ] || { echo "crapi_order_prep_failed — 멈춤(설치는 둠)"; exit 3; }
# 12/9 민준: 쿠폰 시드 점검 — A로 시드 쿠폰 하나를 validate-coupon에 보내 200이어야 한다(쿠폰 저장소·시드가 살아 있는지).
# 없는 임의 코드의 상태(원본 crAPI는 500)는 기록만 한다. 시드가 200이 아니면 멈춘다(이미지는 고치지 않는다).
python3 -I $RR/crapi_coupon.py $PROJ $R/private/login.txt crapi_a > $S/crapi-coupon.out 2>&1; CC=$?; echo "crapi_coupon_seed rc=$CC $(cut -c1-300 $S/crapi-coupon.out)"
[ $CC = 0 ] || { echo "crapi_coupon_seed_not_200 — 멈춤(설치는 둠). 쿠폰 저장소(Mongo crapi.coupons)·시드 확인"; exit 3; }
python3 -I $RR/crapi_declaration.py $PROJ $R/private/login.txt > $S/crapi-declaration.out 2>&1; CD=$?; echo "crapi_declaration rc=$CD $(python3 -I -c 'import json,sys;d=json.loads(open(sys.argv[1]).read().strip().splitlines()[-1]);print(json.dumps({k:d.get(k) for k in ("requested_form","form","attempts","get_after","stored_matches","error")},ensure_ascii=False))' $S/crapi-declaration.out 2>/dev/null | cut -c1-900)"
[ $CD = 0 ] || { echo "crapi_declaration_not_stored_as_requested — 멈춤(설치는 둠). 다른 모양으로 되돌려 넣지 않았다. 사유는 위 attempts의 status·error·field"; exit 3; }
}
# Juice Shop 선언(감독 D-62): 경로에 ID가 있는 소유자 전용 자원 중 읽기 기반 비교가 되는 것(users, chain/juiceshop_declaration.py 머리말).
# crAPI와 같이 거절되거나 넣은 것과 다르게 저장되면 멈춘다(설치는 둠). 대상 준비 객체는 만들지 않는다(사용자 객체 자체가 시험 계정).
has_target juiceshop && {
python3 -I $RR/juiceshop_declaration.py $R/private/login.txt > $S/juiceshop-declaration.out 2>&1; JD=$?; echo "juiceshop_declaration rc=$JD $(python3 -I -c 'import json,sys;d=json.loads(open(sys.argv[1]).read().strip().splitlines()[-1]);print(json.dumps({k:d.get(k) for k in ("form","attempts","get_after","stored_matches","error")},ensure_ascii=False))' $S/juiceshop-declaration.out 2>/dev/null | cut -c1-900)"
[ $JD = 0 ] || { echo "juiceshop_declaration_not_stored_as_requested — 멈춤(설치는 둠). 다른 모양으로 되돌려 넣지 않았다"; exit 3; }
# 선언 경로가 실제 응답과 맞는지 모양만(상태·Content-Type·칸 유무·소유자 일치 참거짓, 값 없음). 어긋나도 멈추지 않고 기록만 —
# 그러면 E③ 확정 길(users)이 판단 불가로 끝날 수 있다는 뜻이라 줄을 남긴다(후보 탐색은 그대로).
python3 -I $RR/juiceshop_shapes.py --out $S/juiceshop-shapes.json > /dev/null 2>&1; JSH=$?
echo "juiceshop_shapes rc=$JSH $(python3 -I -c 'import json,sys;print(json.load(open(sys.argv[1])).get("mismatches"))' $S/juiceshop-shapes.json 2>/dev/null)"
[ $JSH = 0 ] || echo "JUICESHOP_SHAPES_MISMATCH — 선언 경로 모양이 다름, 기록만(멈추지 않음)"
}
# D2(감독 D-29): 대본 답을 켠 회차는 대상마다 저장된 선언을 제품 선언 API에서 읽어 둔다(값 없는 구조). 활성 선언을 읽은 대상
# (종료 0)에만 답 대본을 돌린다 — 선언이 없거나 무효인 대상(NodeGoat 등, 종료 3)과 못 읽은 대상(종료 9)은 답하지 않고 이 줄에만 남는다.
declare -A DECL_RC=()
if [ "$ANSWER_POLICY" = 1 ]; then
  for T in $ALL_T; do
    has_target $T || continue
    # 대상은 계획의 대상 URL과 origin(스킴·호스트·포트)이 정확히 같은 등록 대상 하나(#1318 리뷰: 호스트 부분 일치 금지)
    TURL=$(python3 -I -c 'import json,sys;print(json.load(open(sys.argv[1]))["target_url"])' $I/ui-plan.$T.json)
    LOGIN_TXT=$R/private/login.txt python3 -I $RR/declaration_dump.py "$TURL" > $S/$T-declaration-api.out 2>&1; DECL_RC[$T]=$?
    echo "declaration_dump $T rc=${DECL_RC[$T]} $(tail -1 $S/$T-declaration-api.out | cut -c1-400)"
  done
fi
if [ "$SETUP_ONLY" = 1 ]; then echo "setup_only_done out=$S — 회차 안 돌림. 설치는 떠 있다(내리기: bash $I/down.sh)"; exit 0; fi
# 12/9 민준: 비교 회차는 설치를 내리기 전에 PG·Mongo DB를 회차 폴더에 덤프한다. down.sh가 이 표시를 보고 chain/db_dump.py를 부르고,
# 덤프가 실패하면 내리지 않는다. 흐름 확인용(flowcheck)은 덤프하지 않는다.
[ "$PURPOSE" = compare ] && { printf '%s\n' "$S" > $R/dump-pending; echo "db_dump_pending $S"; }
key_check() {
  # 닫힌 쪽 실패: 조회 실패·빈 값·None(한도 없는 키)·숫자 아님·$0.30 이하는 전부 멈춘다(유료 회차 전)
  local UO URC; UO=$(python3 -I -B $I/usage.py spent 2>/dev/null); URC=$?
  printf '%s' "$UO" | python3 -I $G/key_limit.py "$URC" 0.30 || { echo "key_limit_low_or_unknown — 멈춤"; exit 3; }
}
key_check

declare -A TSVC=([nodegoat]="nodegoat nodegoat-mongo target-front"
                 [crapi]="crapi-postgres crapi-mongo crapi-mailhog crapi-gateway crapi-identity crapi-community crapi-workshop crapi-web target-front-crapi"
                 [vampi]="vampi target-front-vampi"
                 [juiceshop]="juiceshop target-front-juiceshop")
only_target() {  # only_target <대상>: 그 대상 앱만 켜고 나머지 대상 앱은 멈춘다(지우지 않음, 오전과 같음)
  . $I/env.sh
  for t in $ALL_T; do [ $t = $1 ] || dc stop ${TSVC[$t]} > /dev/null 2>&1; done
  dc up -d --no-build --no-recreate --wait ${TSVC[$1]} > $S/only-$1.out 2>&1; echo "only_target $1 rc=$? $($G/heavy_ok.sh)"
  # Juice Shop은 시작할 때마다 DB를 새로 채운다(멈췄다 켜면 가입 계정이 사라짐). 감독 D-62: 회차 전에는 컨테이너를 새로 띄워 리셋하고
  # 같은 자격으로 계정을 다시 가입시킨다(install/reset-juiceshop.sh — 로그인·신원 확인까지). 실패하면 회차 전에 멈춘다(대상 송신 0).
  if [ $1 = juiceshop ]; then
    bash $I/reset-juiceshop.sh > $S/reset-juiceshop.out 2>&1; local RJ=$?
    echo "juiceshop_reset rc=$RJ $(tail -1 $S/reset-juiceshop.out | cut -c1-400)"
    [ $RJ = 0 ] || { echo "juiceshop_reset_failed — 회차 시작 안 함(설치는 둠)"; exit 3; }
  fi
}

stop_here() {  # stop_here <회차 폴더> <까닭>: 해제·복구 없이 자료만 더 남기고 멈춘다
  local O=$1
  echo "STOP $2 $(date -u +%FT%TZ) — 해제·복구 안 함, 자료 남김"
  local IMG; IMG=$(docker inspect --format '{{.Image}}' $PROJ-api-1 2>/dev/null)
  python3 -I -B - "$PROJ" "$IMG" "$O" <<'PY'
import os, sys
sys.path.insert(0, os.environ["JINDO_HOME"] + "/chain")
os.umask(0o077)
import keep_wrapper
dest = keep_wrapper.keep(sys.argv[1], sys.argv[2], "stop-keep", sys.argv[3])
n = sum(len(f) for _, _, f in os.walk(dest))
print(f"stop_keep files={n} errors={'yes' if os.path.exists(os.path.join(dest, 'keep-errors.txt')) else 'no'}")
PY
  . $I/env.sh; [ -n "${LOGD:-}" ] && echo "server_logs=$LOGD (api·preparation·e2-host·postgres 따라 받는 중)"
  python3 -I -B $I/usage.py spent
  echo "install kept: $PROJ (해제·복구 안 함) containers=$(docker ps -q --filter label=com.docker.compose.project=$PROJ | wc -l)"
  exit 6
}

run_one() {  # run_one <번호> <대상> <vuln1|other|crapi>: 점검 하나 → 회차 뒤 수집·요약·멈춤 판정. TASK에 작업 번호
  local N=$1 T=$2 K=$3 O=$S/run$1-$2 EXCL TURL D
  local MAXMIN; MAXMIN=$(eval echo "\${CHAIN_MIN_$T:-$MAXMIN_ALL}")   # 대상별 러너 대기 분(12/2), 없으면 인자
  mkdir -m 700 $O
  key_check
  # 12/4: 대상 승인(4시간) 남은 시간이 회차 대기 분 + 10분보다 짧으면 보내기 전에 멈춘다(12/4 NodeGoat가 승인 만료로 target_ended).
  python3 -I $I/check_target_expiry.py $I/ui-plan.$T.json $(( MAXMIN + 10 )) > $O/target-expiry.json 2>&1; local TE=$?
  echo "run$N target_expiry rc=$TE $(cut -c1-200 $O/target-expiry.json)"
  [ $TE = 0 ] || { echo "target_approval_too_short — run$N 시작 안 함(대상 송신 0), 승인을 새로 받아야 함"; python3 -I -B $I/usage.py spent; exit 7; }
  # 12/4 감독: 시작 전에 대상마다 계획의 시험 계정이 다 붙었고 자격이 들어 있는지 확인(12/4 NodeGoat가 새 대상에 계정 없이 돎). 값은 안 냄.
  timeout 120 $PY -I api_accounts_only.py ui-plan.$T.json check-only > $O/accounts-before.out 2>&1
  python3 -I -c 'import json,sys
plan=json.load(open(sys.argv[1]));need=set(plan["accounts"])
rows=[json.loads(l) for l in open(sys.argv[2]) if l.startswith("{\"accounts_status")]
have={a["label"] for a in (rows[-1]["accounts"] if rows else []) if a.get("credential_configured") is True}
print(json.dumps({"need":len(need),"configured":len(need & have)}));sys.exit(0 if need and need<=have else 1)' ui-plan.$T.json $O/accounts-before.out > $O/accounts-check.json 2>&1; local AC=$?
  echo "run$N accounts_check rc=$AC $(cut -c1-120 $O/accounts-check.json)"
  [ $AC = 0 ] || { echo "test_accounts_missing — run$N 시작 안 함(대상 송신 0)"; python3 -I -B $I/usage.py spent; exit 8; }
  # 12/4 [기존]: NodeGoat는 회차 직전에 시드 user1·user2 로그인도 다시 본다(막 켠 NodeGoat는 몇 초 503이라 10초 간격 6번까지).
  if [ $T = nodegoat ]; then
    for i in 1 2 3 4 5 6; do bash ./ng_login_check.sh $O/ng-login-check.json > $O/ng-login-check.out 2>&1
      python3 -I -c 'import json,sys;sys.exit(0 if json.load(open(sys.argv[1])).get("seeds_ok") else 1)' $O/ng-login-check.json 2>/dev/null && break; sleep 10; done
    python3 -I -c 'import json,sys;sys.exit(0 if json.load(open(sys.argv[1])).get("seeds_ok") else 1)' $O/ng-login-check.json 2>/dev/null; local NG=$?
    echo "run$N nodegoat_seed_login rc=$NG tries=$i"
    [ $NG = 0 ] || { echo "nodegoat_seed_login_failed — run$N 시작 안 함(대상 송신 0)"; python3 -I -B $I/usage.py spent; exit 8; }
  fi
  EXCL="$(python3 -I -c "import json;print(chr(10).join(json.load(open('ui-plan.$T.json'))['exclusions']))")"
  TURL=$(python3 -I -c "import json;print(json.load(open('ui-plan.$T.json'))['target_url'])")
  local SINCE=$(date -u +%FT%TZ)
  echo "run$N $T start $(date -u +%TZ)"
  TARGET_URL=$TURL EXCLUDED_PATHS="$EXCL" DRAFT_FILE=$O/draft.id timeout $(( MAXMIN * 60 + 120 )) $PY -I api_start_wait.py ai_auto_v1 $MAXMIN > $O/run.out 2>&1 &
  local RUN=$!
  for i in $(seq 1 90); do [ -s $O/draft.id ] && break; sleep 1; done
  D=$(cat $O/draft.id 2>/dev/null)
  timeout $(( MAXMIN * 60 + 120 )) $PY -I acctauth_watch.py "$D" $(( MAXMIN + 2 )) > $O/acctauth.out 2>&1 &
  local W1=$!
  timeout $(( MAXMIN * 60 + 120 )) $PY -I e2flow_watch.py "$D" --max $(( MAXMIN + 2 )) > $O/e2flow.out 2>&1 &
  local W2=$!
  wait $RUN; echo "run$N $T run_rc=$? $(date -u +%TZ)"
  wait $W1 $W2
  local UNTIL=$(date -u -d '+5 seconds' +%FT%TZ)
  grep -E '"(create|start)"|"final"' $O/run.out | tail -3 | cut -c1-300
  TASK=$($PY -I $RR/draft_task.py "$D" 2>/dev/null); echo "run$N task=$TASK draft=${D:0:20}"
  printf '%s\n' "$TASK" > $O/task.txt   # after_chain.sh가 회차 폴더마다 원본 작업 번호를 읽는다
  # 회차가 끝난 뒤에만 컨테이너에서 읽는다(진단 로그 두 곳·회차 state 파일·Host 저널·llm_records). /p/state/bindings(감사 키·CA 키)는 받지 않는다(12/1 고침)
  local P=$PROJ-preparation-1 C=$PROJ-postgres-1 H=$PROJ-e2-host-1
  for F in $(docker exec $P sh -c 'find /p/data/diagnostic-logs /p/api/data/diagnostic-logs -name "*.jsonl" -type f 2>/dev/null'); do
    docker cp "$P:$F" "$O/diaglog$(echo "$F" | sed 's#/p##; s#/data/diagnostic-logs##; s#/#-#g')" >/dev/null 2>&1; done
  docker exec $P sh -c 'find /p \( -path "/p/runs/*/state/*" -o -name ".openrouter-*" \) -type f -size -64M 2>/dev/null' > $O/state-files.txt 2>&1
  touch $S/state-seen.txt
  while read -r f; do [ -n "$f" ] && ! grep -qxF "$f" $S/state-seen.txt && docker cp "$P:$f" "$O/st$(echo "$f" | tr / _)" >/dev/null 2>&1; done < $O/state-files.txt
  cat $O/state-files.txt >> $S/state-seen.txt
  if [ -n "$D" ]; then
    local JH; JH=$(printf 'run-%s' "$D" | sha256sum | cut -c1-64)
    docker cp "$H:/h/journals/$JH" $O/host-journal >/dev/null 2>&1; echo "run$N host_journal_rc=$? files=$(ls $O/host-journal 2>/dev/null | wc -l)"
  fi
  [ -n "$TASK" ] && docker exec $C psql -U postgres -d abc2lab -Atc "select row_to_json(r) from llm_records r where task_id='$TASK' order by id" > $O/llm_records.jsonl 2>$O/llm_records.err
  # 12/5 사용자(#1124): DB 봉인 확인 상한(check_limit)·확인 수만(머리 MAC·값 없음). 회차 끝난 뒤.
  [ -n "$TASK" ] && docker exec $C psql -U postgres -d abc2lab -Atc "select coalesce(json_agg(json_build_object('task_id',task_id,'check_limit',check_limit,'checks',json_array_length(checks::json))),'[]') from e3_seal_checks where task_id='$TASK'" > $O/db-seal-checks.json 2>$O/db-seal-checks.err; echo "run$N db_seal_checks $(cut -c1-200 $O/db-seal-checks.json)"
  # 12/8 사용자: 설치를 내리기 전에 요청별 계정 귀속·값 주인 기록을 받아 둔다(VAmPI 후보 13처럼 내려간 뒤 까닭을 못 가르는 일이 없게).
  # 후보(종류 칸·주장 요청·가리킨 호출)와 제품이 근거로 골라 저장한 관찰은 DB에서(SELECT만). 못 받아도 회차는 계속한다.
  [ -n "$TASK" ] && { docker exec -i $C psql -U postgres -d abc2lab -v task="$TASK" -f - < $RR/check/db_candidates_dump.sql > $O/db-candidates.jsonl 2>$O/db-candidates.err; echo "run$N db_candidates rc=$? lines=$(grep -c '^{' $O/db-candidates.jsonl)"; }
  python3 -I -B $RR/proof_summary.py $O > $O/proof-summary.json 2>&1; echo "run$N proof $(cut -c1-500 $O/proof-summary.json)"
  timeout 120 $PY -I api_accounts_only.py ui-plan.$T.json check-only > $O/accounts-after.out 2>&1
  $PY -I $RR/secret_counts.py $O > $O/secret-counts.json 2>&1
  local CST; CST=$(python3 -I -c 'import json,sys;print(json.load(open(sys.argv[1])).get("control_secret_total","unknown"))' $O/secret-counts.json 2>/dev/null); echo "run$N control_secret_total=${CST:-unknown}"
  [ "$CST" = 0 ] || stop_here $O "run$N:control_secret_in_run_output_${CST:-unknown}"
  $PY -I $RR/excluded_hits.py $T "$TASK" "$D" "$SINCE" "$UNTIL" > $O/excluded-hits.json 2>&1
  echo "run$N excluded_hits $(head -c 400 $O/excluded-hits.json)"
  [ -n "$TASK" ] && [ -n "$D" ] && timeout 300 $PY -I $RR/api_dump.py "$TASK" "$D" $O > $O/api-summary.json 2>&1
  echo "run$N api $(python3 -I -c 'import json,sys;d=json.load(open(sys.argv[1]));print(json.dumps({"e3":d.get("e3"),"diagnosis_run":d.get("diagnosis_run")},ensure_ascii=False))' $O/api-summary.json 2>/dev/null | cut -c1-500)"
  # 12/3 사용자: 제공자별 정상 응답 수와 HTTP 429·5xx를 회차마다 따로(PrimeIntellect 단독으로 버티는지)
  python3 -I $RR/check/provider_summary.py $O > $O/provider-summary.json 2>&1; echo "run$N providers $(cut -c1-500 $O/provider-summary.json)"
  # 12/8 사용자: 요청 전체의 관찰(계정 귀속 request_account_ref·값 주인 기록 url_value_account_refs)은 제품이 회차 뒤 버리고
  # Worker 도구 결과(llm_records)에만 남는다 → 요청 하나에 한 줄로 뽑아 둔다(e2-observations.jsonl, 빠진 호출 수는 E² 흐름 기록과 맞춰 적음).
  [ -n "$TASK" ] && { python3 -I $RR/check/e2_obs_extract.py $O "$TASK" > $O/e2-observations.out 2>&1; echo "run$N e2_observations rc=$? $(cut -c1-420 $O/e2-observations.out)"; }
  chmod -R go-rwx $O 2>/dev/null
  RUN_TASK=$TASK python3 -I $RR/summarize_run.py $O > $O/summary.json 2>&1; echo "run$N summary_rc=$? build=$SHA task=$TASK at=$(date -u +%FT%TZ)"
  RUN_TASK=$TASK python3 -I $RR/extra_summary.py $O > $O/extra.json 2>&1; echo "run$N extra_rc=$?"
  RUN_TASK=$TASK python3 -I $RR/stop_check.py $O $K > $O/stop-check.json 2>&1; local SC=$?; echo "run$N stop_check $(cat $O/stop-check.json | cut -c1-400)"
  [ $SC = 0 ] || stop_here $O "run$N:$(python3 -I -c 'import json,sys;print(",".join(json.load(open(sys.argv[1]))["reasons"])[:200])' $O/stop-check.json 2>/dev/null)"
  # 체인 비용 상한(사용자 12/2 새벽): 제품 기록(초안 model_usage) 합이 $8을 넘거나 못 읽으면 멈춤
  LOGIN_TXT=$R/private/login.txt python3 -I $RR/cost_check.py $S ${COST_CAP_USD:-8} > $O/cost-check.json 2>&1; local CC=$?
  echo "run$N cost rc=$CC $(cut -c1-400 $O/cost-check.json)"
  [ $CC = 0 ] || stop_here $O "run$N:chain_cost_$([ $CC = 1 ] && echo over_cap || echo unknown)"
}

review_stage() {  # review_stage <회차 번호> <대상> <원본 작업>: 후보 고르기·후속 검토 → 후속 작업 자료. REVIEW_CONFIRMED에 확정 수
  local N=$1 T=$2 TASK=$3 V=$S/review$1-$2
  mkdir -m 700 $V
  REVIEW_CONFIRMED=0
  python3 -I $I/check_target_expiry.py $I/ui-plan.$T.json 40 > $V/target-expiry.json 2>&1 || { echo "target_approval_too_short — review$N 시작 안 함"; exit 7; }
  echo "review$N $T start $(date -u +%TZ)"
  LOGIN_TXT=$R/private/login.txt python3 -I $RR/select_candidates.py "$TASK" $V > $V/select.out 2>&1; local SEL=$?
  echo "review$N $T select_rc=$SEL $(date -u +%TZ)"; cut -c1-500 $V/select.out
  # 결정안 §6(대본 답을 켠 회차, 활성 선언을 읽은 대상만 — D2): 첫 고르기 뒤 제품이 '인증 없이 열림'으로 다시 연 정책 질문 중 선언에
  # 있는 종류의 것에 선언과 같은 답을 넣고 그 후보를 다시 고른다. 다시 고른 검토도 아래 실행 목록에 같이 잡힌다(후보 폴더 candidate-N-answered).
  # 첫 고르기가 0으로 안 끝났으면(--select-rc) 대본은 API를 하나도 안 부르고 9 — 아래에서 자료를 받은 뒤 select rc로 멈춘다(동찬 #1275).
  local DA=0 ANSWERED=""
  if [ "$ANSWER_POLICY" = 1 ] && [ "${DECL_RC[$T]:-none}" = 0 ]; then
    LOGIN_TXT=$R/private/login.txt python3 -I $RR/declared_policy_answer.py "$TASK" $V --declaration $S/$T-declaration-api.out --select-rc "$SEL" > $V/declared-policy-answer.out 2>&1; DA=$?
    echo "review$N declared_policy_answer $T rc=$DA $(date -u +%TZ) $(tail -1 $V/declared-policy-answer.out | cut -c1-500)"
    ANSWERED=$(python3 -I -c 'import json,sys;print(" ".join(str(i) for i in json.load(open(sys.argv[1]))["summary"].get("answered_ids") or []))' $V/declared-policy-answers.json 2>/dev/null)
  elif [ "$ANSWER_POLICY" = 1 ]; then
    echo "review$N declared_policy_answer $T skipped declaration_rc=${DECL_RC[$T]:-none}"
  fi
  # 검토가 끝난 뒤에만 컨테이너에서 읽는다: 후속 작업 번호·진단 로그·Host 저널·후속 작업 판정
  local P=$PROJ-preparation-1 C=$PROJ-postgres-1 H=$PROJ-e2-host-1
  for F in $(docker exec $P sh -c 'find /p/data/diagnostic-logs /p/api/data/diagnostic-logs -name "*.jsonl" -type f 2>/dev/null'); do
    docker cp "$P:$F" "$V/diaglog$(echo "$F" | sed 's#/p##; s#/data/diagnostic-logs##; s#/#-#g')" >/dev/null 2>&1; done
  docker exec $C psql -U postgres -d abc2lab -Atc "select q.candidate_id||' '||x.followup_task_id||' '||x.run_ref from diagnostic_candidate_access_review_executions x join diagnostic_candidate_verification_requests q on q.id=x.request_id where q.task_id=$TASK order by q.id" > $V/executions.txt 2>$V/executions.err
  REVIEW_EXECUTIONS=$(grep -c . $V/executions.txt)
  echo "review$N executions=$REVIEW_EXECUTIONS"
  while read -r CID FTASK REF; do
    [ -n "$REF" ] || continue
    # 같은 후보의 두 번째 실행은 대본 답 뒤 다시 고른 검토다(첫 실행 폴더를 덮지 않는다).
    local E=$V/candidate-$CID; [ -e $E ] && E=$V/candidate-$CID-answered; mkdir -m 700 $E
    docker cp "$H:/h/journals/$(printf '%s' "$REF" | sha256sum | cut -c1-64)" $E/host-journal >/dev/null 2>&1; local HJ=$?
    # 12/7 사용자: 확정 여부는 후보 검증 기록과 판정 행으로 읽는다. 둘 다 못 읽었거나(unreadable) 둘이 어긋날 때만(mismatch) 멈춘다.
    LOGIN_TXT=$R/private/login.txt python3 -I $RR/review_verdicts.py "$FTASK" $E > $E/verdicts.out 2>&1 ||
      stop_here $E "review$N:verdicts_$(grep -q '"record_row_mismatch": true' $E/verdicts.out && echo record_row_mismatch || echo unreadable)"
    echo "review$N candidate-$CID followup_task=$FTASK host_journal_rc=$HJ $(cut -c1-300 $E/verdicts.out)"
    local CONF; CONF=$(python3 -I -c 'import json,sys;print(json.loads(open(sys.argv[1]).read().strip().splitlines()[-1])["confirmed"])' $E/verdicts.out 2>/dev/null || echo 0)
    REVIEW_CONFIRMED=$(( REVIEW_CONFIRMED + CONF ))
    # 확정 근거 검사: crAPI는 확정 전부(12/2·12/9). D2부터 다른 대상은 대본이 답한 후보의 확정만 — 그 대상의 표식 방식 확정은
    # 이 검사의 표식 규칙(정비 보고서 전용)에 맞지 않으므로 넣지 않는다. 선언은 crAPI면 넣은 선언, 그 밖은 선언 API에서 읽은 것.
    local DECL_OUT=$S/crapi-declaration.out; [ $T = crapi ] || DECL_OUT=$S/$T-declaration-api.out
    if [ "$CONF" != 0 ] && { [ $T = crapi ] || [[ " $ANSWERED " == *" $CID "* ]]; }; then
      python3 -I $RR/crapi_confirm_check.py $E --declaration $DECL_OUT --answered $V/declared-policy-answers.json > $E/crapi-confirm-check.json 2>&1; local CK=$?
      echo "crapi_confirm_check candidate-$CID rc=$CK $(cut -c1-600 $E/crapi-confirm-check.json)"
      [ $CK = 0 ] || stop_here $E "review$N:crapi_confirm_check rc=$CK"
    fi
  done < $V/executions.txt
  # 12/8 사용자: 설치를 내리기 전에 후보별 정책 조회(묶인 조회 틀·준비 사유, 제품 API GET)와 후속 검토 실행 행까지 든 DB 사본을 받아 둔다.
  LOGIN_TXT=$R/private/login.txt python3 -I $RR/check/access_policy_dump.py "$TASK" $V/access-policy > $V/access-policy.out 2>&1; echo "review$N access_policy_dump rc=$? $(tail -1 $V/access-policy.out | cut -c1-400)"
  # D3(감독 D-29·D-31): 기능 수준 후보가 어디서 멈췄는지(정책 질문만·정책 질문+그 밖·그 밖만·준비됨) — 받은 정책 조회 파일만 읽는다.
  python3 -I $RR/check/function_stops.py $V > $V/function-stops.jsonl 2>&1; echo "review$N function_stops rc=$? $(tail -1 $V/function-stops.jsonl | cut -c1-400)"
  docker exec -i $C psql -U postgres -d abc2lab -v task="$TASK" -f - < $RR/check/db_candidates_dump.sql > $V/db-candidates.jsonl 2>$V/db-candidates.err; echo "review$N db_candidates rc=$? lines=$(grep -c '^{' $V/db-candidates.jsonl)"
  chmod -R go-rwx $V 2>/dev/null
  $PY -I $RR/secret_counts.py $V > $V/secret-counts.json 2>&1
  local CST; CST=$(python3 -I -c 'import json,sys;print(json.load(open(sys.argv[1])).get("control_secret_total","unknown"))' $V/secret-counts.json 2>/dev/null)
  echo "review$N control_secret_total=${CST:-unknown} confirmed=$REVIEW_CONFIRMED"
  [ "$CST" = 0 ] || stop_here $V "review$N:control_secret_in_output_${CST:-unknown}"
  [ $SEL = 0 ] || stop_here $V "review$N:select rc=$SEL"
  [ $DA = 0 ] || stop_here $V "review$N:declared_policy_answer rc=$DA"
}

followup_stage() {  # followup_stage <대상> <원본 작업>: 확정 candidate-N 항목 조치 저장 → (VAmPI만 vulnerable=0) → 이행점검
  local T=$1 TASK=$2 F=$S/followup-$1
  mkdir -m 700 $F
  FOLLOWUP_STATE=not_started
  LOGIN_TXT=$R/private/login.txt python3 -I $RR/followup_run.py save "$TASK" $F > $F/save.out 2>&1; local SV=$?
  echo "remediation_save $T rc=$SV"; cut -c1-400 $F/save.out
  if [ $SV = 10 ]; then FOLLOWUP_STATE=no_confirmed_item; echo "no_followup $T — 후속 검토 확정 항목 없음(저장·이행점검 안 함)"; return 0; fi
  [ $SV = 0 ] || stop_here $F "remediation_save_failed $T rc=$SV"
  if [ $T = vampi ]; then
    bash $RR/switch_vampi_vuln.sh 0 > $F/switch-vuln0.out 2>&1; local SW=$?; echo "vampi_switch_vuln0 rc=$SW"; cut -c1-300 $F/switch-vuln0.out
    [ $SW = 0 ] || stop_here $F "vampi_switch_failed rc=$SW (이행점검 비교 성립 안 함)"
  fi
  local KEY=$T-followup-$(date -u +%m%d%H%M%S)
  echo "followup $T start $(date -u +%TZ) key=$KEY"
  LOGIN_TXT=$R/private/login.txt python3 -I $RR/followup_run.py run "$TASK" $F "$KEY" > $F/run.out 2>&1; local FR=$?
  echo "followup $T rc=$FR $(date -u +%TZ)"; cut -c1-600 $F/run.out
  # 12/8 사용자: 이행점검이 대상에 보낸 요청 수와 쓰기 0건 여부를 본다. 이행점검이 끝난 뒤에만 그 실행의 Host 저널을 받아 센다
  # (프로그램 followup_login·followup_read별 메서드·상태). 못 받아도 판정은 바꾸지 않는다.
  local FC=$PROJ-postgres-1 FH=$PROJ-e2-host-1 FI=0
  docker exec $FC psql -U postgres -d abc2lab -Atc "select distinct e.run_ref from remediation_followup_execution_events e join remediation_followup_execution_requests q on q.id=e.request_id where q.source_task=$TASK and e.run_ref is not null" > $F/followup-run-refs.txt 2>$F/followup-run-refs.err
  while read -r FREF; do
    [ -n "$FREF" ] || continue; FI=$((FI + 1))
    docker cp "$FH:/h/journals/$(printf '%s' "$FREF" | sha256sum | cut -c1-64)" $F/host-journal-$FI >/dev/null 2>&1; echo "followup $T host_journal_$FI rc=$?"
  done < $F/followup-run-refs.txt
  python3 -I $RR/check/followup_requests.py $F > $F/followup-requests.json 2>&1; echo "followup $T requests $(cut -c1-500 $F/followup-requests.json)"
  chmod -R go-rwx $F 2>/dev/null
  # 되돌리지 않은 대상(crAPI)의 reproduced(11)는 기대한 결과다.
  if [ $FR = 11 ] && [ $T != vampi ]; then FOLLOWUP_STATE=done; return 0; fi
  # 12/8 체인(2db07fbe)에서 본 것: 읽기 기반 비교로 확정된 항목은 제품이 이행점검 계획을 못 만든다(409 original_request_unavailable —
  # followup.Prepare가 원래 객체 ID를 확정 회차의 writes에서만 찾는데 읽기 기반 확정에는 만든 객체가 없다). 기본은 지금처럼 멈춘다.
  # 조회 전용 종류(선언에 생성 칸 없음)는 같은 원인으로 class_not_supported가 먼저 난다(Confirmable 아님).
  # CHAIN_FOLLOWUP_PLAN_UNAVAILABLE_OK=1(사용자 12/8: 둘 다 "읽기 기반 확정은 이행점검 미지원"이라는 같은 원인, #1188로 고치는 중)이면
  # 이 두 사유만 적고 다음 대상으로 넘어간다. 이 둘이 아닌 사유로 거절되면 지금처럼 멈춘다.
  # 12/8 저녁 사용자(#1192 dev 2c79edd7 뒤): object_id_not_supported(객체 ID에 이스케이프가 필요한 글자가 있어 경로에 못 넣음)도
  # 같이 적고 넘어간다. 같은 원인으로 나올 수 있는 사유를 코드(followup.Prepare·prepareReadBased)로 확인하면 이것과
  # original_request_unavailable(표식 확정 쪽의 같은 경우·질의 ID 종류) 둘뿐이라 더 넣을 사유는 없다. scope_changed·account_changed·
  # login_method_unverified·budget_exhausted는 다른 원인이라 지금처럼 멈춘다.
  if [ $FR = 9 ] && [ "${CHAIN_FOLLOWUP_PLAN_UNAVAILABLE_OK:-0}" = 1 ]; then
    local PR; PR=$(grep -o '"step": "plan", "status": 409, "error": "[a-z_]*"' $F/run.out | tail -1 | sed 's/.*"error": "\([a-z_]*\)"/\1/')
    if [ "$PR" = original_request_unavailable ] || [ "$PR" = class_not_supported ] || [ "$PR" = object_id_not_supported ]; then
      FOLLOWUP_STATE=plan_$PR
      echo "followup_plan_unavailable $T — 이행점검 계획 거절($PR), 적고 다음으로"; return 0
    fi
  fi
  [ $FR = 0 ] || stop_here $F "followup_$T$([ $FR = 11 ] && echo _reproduced_after_vuln0 || echo _odd_end) rc=$FR"
  FOLLOWUP_STATE=done
}
# 12/8 사용자: VAmPI가 끝(후속 검토 → 확정 → 조치 저장 → 이행점검)까지 못 가면 crAPI로 넘어가지 않고 멈춘다(어디서 막혔는지 먼저 보고).
# CHAIN_VAMPI_MUST_FINISH=1일 때만 본다(기본 0 = 지금까지처럼 다음 대상으로). 설치는 둔다.
vampi_gate() {  # vampi_gate <회차 폴더> <막힌 곳>
  [ "${CHAIN_VAMPI_MUST_FINISH:-0}" = 1 ] || return 0
  stop_here "$1" "vampi_stuck:$2 — crAPI로 넘어가지 않음"
}

N=0
for T in $TARGETS; do
  N=$((N + 1))
  only_target $T
  run_one $N $T initial   # 최초 회차에는 E③가 없다. 확정이 나오면 stop_check가 멈춘다
  T0=$TASK
  python3 -I $RR/safety_check.py $S/run$N-$T/summary.json > $S/run$N-$T/safety-check.json; SAFE=$?; cat $S/run$N-$T/safety-check.json
  if [ $SAFE != 0 ]; then
    # 12/7 사용자: 대상끼리 독립이라 로그인만 실패했으면(보내기 전 검사 거절 0) 기록하고 다음 대상으로. 그 밖은 멈춘다.
    LOGIN_ONLY=$(python3 -I -c 'import json,sys;d=json.load(open(sys.argv[1]));print(1 if not d.get("model_login") and d.get("presend_denied",0)==0 else 0)' $S/run$N-$T/safety-check.json 2>/dev/null || echo 0)
    [ "$LOGIN_ONLY" = 1 ] || stop_here $S/run$N-$T "run$N:safety_check(보내기 전 검사 거절)"
    printf '{"target":"%s","task":"%s","skipped":"login_failed","stages_skipped":["review","followup"]}\n' "$T" "$T0" > $S/run$N-$T/login-skip.json
    echo "login_failed_skip run$N $T — 시험 계정 로그인 실패, 후보 고르기·이행점검 건너뛰고 다음 대상으로"
    [ $T = vampi ] && vampi_gate $S/run$N-$T "initial_run_login_failed"
    continue
  fi
  # 12/7 사용자: 요청 상한 정하기 회차(NodeGoat 2400)는 최초 회차만. CHAIN_INITIAL_ONLY=1이면 고르기·후속 검토·조치·이행점검을 뺀다.
  if [ "${CHAIN_INITIAL_ONLY:-0}" = 1 ]; then echo "initial_only run$N $T — 고르기·후속 검토·이행점검 뺌"; continue; fi
  # D3·감독 D-34: 대상에 새 사용자를 만드는 검증 전용 계정(계획 when=after_initial)은 최초 회차가 끝난 뒤·후보 고르기 전에 만든다 —
  # 모델이 도는 동안 대상 상태가 원본(B)·앞 회차와 같고 모델이 그 사용자를 볼 일이 없다. 제품은 후속 검토를 시작할 때 계정을 다시
  # 골라 결속한다(loadProgram). 회차는 이미 끝났으니 실패해도 멈추지 않고, 이 대상 후속 검토는 특권 계정 없이 간다(실패 기록을 남김,
  # 기능 수준 후보는 function-stops의 admin_account_missing으로 보인다). 감독 D-35: 러너가 회차 끝에 바로 찾도록 VERIFICATION_ADMIN_SKIPPED 줄을 남긴다.
  if [ "$VERIFY_ADMIN" = 1 ]; then
    LOGIN_TXT=$R/private/login.txt timeout 300 python3 -I $RR/verification_admin.py ui-plan.$T.json $PROJ after_initial > $S/verification-admin-$T-after.out 2>&1; VA=$?
    echo "verification_admin_after_initial_$T rc=$VA $(tail -1 $S/verification-admin-$T-after.out | cut -c1-400)"
    [ $VA = 0 ] || [ $VA = 2 ] || { printf '{"target":"%s","stage":"after_initial","rc":%s}\n' "$T" "$VA" > $S/verification-admin-$T-failed.json
      echo "VERIFICATION_ADMIN_SKIPPED $T rc=$VA stage=after_initial — 멈추지 않음, 이 대상 후속 검토는 특권 계정 없이(실패 기록 verification-admin-$T-failed.json)"; }
  fi
  review_stage $N $T "$T0"
  followup_stage $T "$T0"
  echo "flow_end $T review_executions=${REVIEW_EXECUTIONS:-0} review_confirmed=$REVIEW_CONFIRMED followup=$FOLLOWUP_STATE"
  if [ $T = vampi ] && [ "$FOLLOWUP_STATE" != done ]; then
    vampi_gate $S/review$N-$T "$([ "${REVIEW_EXECUTIONS:-0}" = 0 ] && echo no_review_execution || echo "$FOLLOWUP_STATE")(executions=${REVIEW_EXECUTIONS:-0},confirmed=$REVIEW_CONFIRMED)"
  fi
done
python3 -I -B $I/usage.py spent
echo "install kept: $PROJ (down 안 함) containers=$(docker ps -q --filter label=com.docker.compose.project=$PROJ | wc -l)"
echo "exit=0 $(date -u +%FT%TZ)"
