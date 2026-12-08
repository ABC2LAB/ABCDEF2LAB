# 러너 대본 공통 경로(모든 셸 대본이 source한다). 값은 환경변수로 덮을 수 있다. 비밀 값은 없다.
#   JINDO_HOME       이 폴더(scripts/eval/runner-chain) — 대본 위치에서 자동으로 찾는다
#   JINDO_REPO       저장소 루트 — 대본 위치에서 자동으로 찾는다
#   JINDO_RUNS       결과·설치 상태를 둘 곳(기본 ~/jindo-runs). 저장소 밖이어야 한다
#   JINDO_SECRETS    키·관리자 비밀번호 파일 폴더(기본 ~/jindo-secrets, 0700). openrouter.key · admin-password · crapi-keys/
#   JINDO_WORKTREES  커밋별 빌드 작업 트리를 둘 곳(기본 ~/jindo-worktrees)
#   JINDO_PY_BROWSER 화면 자동화용 파이썬(playwright가 깔린 venv, 기본 python3)
#   JINDO_PROJECT    설치의 compose 프로젝트 이름(기본 jindo-runner). 다른 설치와 겹치지 않게 바꿀 수 있다
#   JINDO_PRODUCT_PORT 제품 화면·API 포트(기본 48787)
JINDO_HOME=${JINDO_HOME:-$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)}
JINDO_REPO=${JINDO_REPO:-$(git -C "$JINDO_HOME" rev-parse --show-toplevel)}
JINDO_RUNS=${JINDO_RUNS:-$HOME/jindo-runs}
JINDO_SECRETS=${JINDO_SECRETS:-$HOME/jindo-secrets}
JINDO_WORKTREES=${JINDO_WORKTREES:-$HOME/jindo-worktrees}
JINDO_PY_BROWSER=${JINDO_PY_BROWSER:-python3}
JINDO_PROJECT=${JINDO_PROJECT:-jindo-runner}
JINDO_PRODUCT_PORT=${JINDO_PRODUCT_PORT:-48787}
# 파생 경로: 설치 상태(보호 입력·로그인 파일·서버 로그)와 체인 결과 폴더
JINDO_STATE=${JINDO_STATE:-$JINDO_RUNS/install}
JINDO_CHAIN_OUT=${JINDO_CHAIN_OUT:-$JINDO_RUNS/chain}
JINDO_CRAPI_KEYS=${JINDO_CRAPI_KEYS:-$JINDO_SECRETS/crapi-keys}
# 결과·설치 상태·비밀 파일 폴더는 저장소 밖이어야 한다(대상 응답·관리자 비밀번호·키가 실수로 커밋되지 않게).
# 상대 경로·심볼릭 링크·하위 경로 덮어쓰기까지 막으려고 절대 정준 경로(realpath -m, 있는 부분의 링크는 따라감)로 바꾼 뒤
# 저장소 정준 경로와 비교한다. 바꾼 절대 경로를 그대로 내보내서 대본이 폴더를 옮겨도 뜻이 바뀌지 않게 한다.
_jindo_repo_real=$(realpath -m -- "$JINDO_REPO")
for _jindo_var in JINDO_RUNS JINDO_STATE JINDO_CHAIN_OUT JINDO_SECRETS JINDO_CRAPI_KEYS; do
  _jindo_real=$(realpath -m -- "${!_jindo_var}") || { echo "$_jindo_var 경로를 해석할 수 없다" >&2; exit 2; }
  case "$_jindo_real/" in "$_jindo_repo_real"/*) echo "$_jindo_var는 저장소 밖이어야 한다(결과·비밀이 커밋되지 않게): $_jindo_real" >&2; exit 2;; esac
  printf -v "$_jindo_var" '%s' "$_jindo_real"
done
unset _jindo_var _jindo_real _jindo_repo_real
export JINDO_HOME JINDO_REPO JINDO_RUNS JINDO_SECRETS JINDO_WORKTREES JINDO_PY_BROWSER JINDO_PROJECT JINDO_PRODUCT_PORT \
  JINDO_STATE JINDO_CHAIN_OUT JINDO_CRAPI_KEYS
