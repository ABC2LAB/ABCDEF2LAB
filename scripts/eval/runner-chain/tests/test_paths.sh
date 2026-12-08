#!/bin/bash
# paths.sh 회귀 시험: 결과·설치 상태·비밀 폴더가 저장소 안이면(상대 경로·심볼릭 링크·하위 경로 덮어쓰기 포함) 종료 2로 거절하고,
# 저장소 밖이면 절대 정준 경로로 내보내는지 본다. 네트워크·Docker를 쓰지 않는다. 사용: bash tests/test_paths.sh
set -u
H=$(cd "$(dirname "$0")/.." && pwd)
REPO=$(git -C "$H" rev-parse --show-toplevel)
T=$(mktemp -d); trap 'rm -rf "$T"' EXIT
mkdir -p "$T/out" "$T/home"
ln -s "$REPO" "$T/link-into-repo"
ln -s "$T/out" "$T/link-outside"
FAIL=0

# check <기대 종료 코드> <설명> <env 할당...> — 저장소 루트에서 paths.sh를 부른다(상대 경로 해석 기준)
check() {
  local want=$1 what=$2; shift 2
  local got
  ( cd "$REPO" && env -i PATH="$PATH" HOME="$T/home" "$@" bash -c '. "$0"' "$H/paths.sh" ) > /dev/null 2>&1
  got=$?
  if [ "$got" = "$want" ]; then echo "ok   $what (종료 $got)"; else echo "FAIL $what: 기대 $want, 실제 $got"; FAIL=1; fi
}

check 0 "기본값(HOME 아래)"
check 0 "저장소 밖 절대 경로" JINDO_RUNS="$T/out"
check 0 "저장소 밖을 가리키는 링크" JINDO_RUNS="$T/link-outside"
check 2 "JINDO_RUNS=. (저장소 루트, 상대 경로)" JINDO_RUNS=.
check 2 "JINDO_RUNS=저장소 하위 상대 경로" JINDO_RUNS=scripts/tmp-runs
check 2 "JINDO_RUNS=저장소를 가리키는 링크" JINDO_RUNS="$T/link-into-repo"
check 2 "JINDO_RUNS=저장소를 가리키는 링크 아래 하위 경로" JINDO_RUNS="$T/link-into-repo/x/y"
check 2 "JINDO_RUNS=저장소 밖에서 ..로 돌아 들어옴" JINDO_RUNS="$T/../../$(realpath --relative-to=/ "$REPO")"
check 2 "JINDO_STATE만 저장소 안" JINDO_RUNS="$T/out" JINDO_STATE="$REPO/state"
check 2 "JINDO_CHAIN_OUT만 저장소 안(링크)" JINDO_RUNS="$T/out" JINDO_CHAIN_OUT="$T/link-into-repo/chain"
check 2 "JINDO_SECRETS가 저장소 안" JINDO_SECRETS="$REPO/secrets"
check 2 "JINDO_CRAPI_KEYS가 저장소 안" JINDO_CRAPI_KEYS=keys

# 저장소 밖이면 절대 정준 경로로 내보낸다(링크를 풀고, 하위 파생 경로도 따라온다)
GOT=$(cd "$REPO" && env -i PATH="$PATH" HOME="$T/home" JINDO_RUNS="$T/link-outside" bash -c '. "$0"; echo "$JINDO_RUNS|$JINDO_STATE"' "$H/paths.sh")
WANT="$(realpath "$T/out")|$(realpath "$T/out")/install"
if [ "$GOT" = "$WANT" ]; then echo "ok   링크를 푼 절대 경로로 내보냄"; else echo "FAIL 내보낸 경로: $GOT (기대 $WANT)"; FAIL=1; fi

# 파이썬 쪽(jindo_paths.py)도 같은 규칙: 저장소 안이면 SystemExit(종료 1), 밖이면 통과
pycheck() {
  local want=$1 what=$2; shift 2
  local got
  ( cd "$REPO" && env -i PATH="$PATH" HOME="$T/home" "$@" python3 -I -c 'import sys; sys.path.insert(0, sys.argv[1]); import jindo_paths' "$H" ) > /dev/null 2>&1
  got=$?
  if [ "$got" = "$want" ]; then echo "ok   (py) $what (종료 $got)"; else echo "FAIL (py) $what: 기대 $want, 실제 $got"; FAIL=1; fi
}
pycheck 0 "기본값"
pycheck 1 "JINDO_RUNS=." JINDO_RUNS=.
pycheck 1 "JINDO_RUNS=저장소를 가리키는 링크" JINDO_RUNS="$T/link-into-repo"
pycheck 1 "JINDO_STATE만 저장소 안" JINDO_RUNS="$T/out" JINDO_STATE=scripts/x
pycheck 1 "JINDO_SECRETS가 저장소 안" JINDO_SECRETS="$REPO/s"

[ $FAIL = 0 ] && echo "test_paths: 전부 통과" || { echo "test_paths: 실패 있음"; exit 1; }
