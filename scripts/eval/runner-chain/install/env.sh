# 설치 compose 환경(경로·포트·태그뿐, 비밀 값 없음). up.sh·dns.sh·down.sh·체인 대본이 읽는다.
# I = 이 폴더(설치 대본), R = 설치 상태 폴더(보호 입력 private/·로그인 파일·서버 로그 — 저장소 밖, JINDO_STATE).
. "$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)/paths.sh"
I=$JINDO_HOME/install
R=$JINDO_STATE
mkdir -p -m 700 "$R"
PRIV=$R/private
CUR=$R/current.env   # up.sh가 쓴 SHA·작업 트리
[ -f "$CUR" ] && . "$CUR"
export COMPOSE_PROJECT_NAME=$JINDO_PROJECT
# 한 기계에서 설치는 하나만 띄운다(제품 compose의 고정 망 주소와 아래 포트가 겹친다).
export PRODUCT_PORT=$JINDO_PRODUCT_PORT PRODUCT_DNS_CONTROL_PORT=48083 PRODUCT_TARGET_STATS_PORT=48081 PRODUCT_TARGET_B_STATS_PORT=48084 PRODUCT_MODEL_STATS_PORT=48082
export PRODUCT_INSTALL_FILE=$PRIV/install.json PRODUCT_POSTGRES_PASSWORD_FILE=$PRIV/pg.pass
export EXPLORE_BOUNDARY_CONFIG_FILE=$PRIV/explore/boundary.json EXPLORE_CA_CERT_FILE=$PRIV/explore/ca.pem EXPLORE_CA_KEY_FILE=$PRIV/explore/ca.key EXPLORE_PATH_KEY_FILE=$PRIV/explore/path.key
# VAmPI는 원본 기본값 그대로 둔다(BOLA 있음·토큰 60초, 2026-11-20 사용자: 대상 설정을 우리 편하게 바꾸면 리허설이 실제를
# 가린다. 짧은 토큰에서 확정 단계가 다시 로그인으로 살아나는지가 오늘 고친 경로다).
unset VAMPI_VULNERABLE VAMPI_TOKEN_TTL
# 11/28 #987: EXTRA_OVERLAY가 있으면 learned overlay 뒤에 얹는다(CSRF 합성 대상).
# 11/27 #996: LEARNED=1이면 학습 로그인 합성(compose.learned-login-acceptance.yaml, 탐색 수용 overlay·exploration 프로필 없이)
dc() { if [ "${LEARNED:-0}" = 1 ]; then
  docker compose -f "$WT/deploy/product/compose.yaml" -f "$WT/deploy/product/compose.acceptance.yaml" \
    -f "${TARGET_OVERLAY:-$WT/deploy/product/compose.practice-vampi.yaml}" -f "$WT/deploy/product/compose.learned-login-acceptance.yaml" ${EXTRA_OVERLAY:+-f "$EXTRA_OVERLAY"} -f "$I/compose.rehearsal-pglog.yaml" "$@"
  else docker compose -f "$WT/deploy/product/compose.yaml" -f "$WT/deploy/product/compose.acceptance.yaml" \
  -f "$WT/deploy/product/compose.exploration-acceptance.yaml" -f "${TARGET_OVERLAY:-$WT/deploy/product/compose.practice-vampi.yaml}" -f "$I/compose.rehearsal-pglog.yaml" --profile exploration "$@"; fi; }
