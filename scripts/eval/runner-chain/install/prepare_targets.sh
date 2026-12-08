#!/bin/bash
# 연습 대상 이미지 준비(설치 전에 한 번): NodeGoat는 고정 커밋 소스로 빌드, crAPI는 고정 digest로 받아 태그, crAPI 서명 키는
# 고정 릴리스 소스에서 복사한다. VAmPI는 설치 때 저장소 compose(deploy/product/compose.practice-vampi.yaml)가 빌드한다.
# 외부에서 받은 소스는 격리 폴더($JINDO_RUNS/targets-src)에만 두고 그 안의 코드는 실행하지 않는다(Docker 빌드만).
# 사용: prepare_targets.sh [nodegoat] [crapi]   (기본 둘 다)
set -euo pipefail
. "$(dirname "$0")/../paths.sh"
SRC=$JINDO_RUNS/targets-src
mkdir -p -m 700 "$SRC"
NODEGOAT_COMMIT=c5cb68a7084e4ae7dcc60e6a98768720a81841e8   # 정답지 evaluation-gt/nodegoat 고정 판과 같다
CRAPI_TAG=v1.1.6                                          # crAPI 릴리스(이미지는 config/crapi-images.txt의 2025-09-22 digest)
WHAT=${*:-nodegoat crapi}
for w in $WHAT; do
  case $w in
    nodegoat)
      D=$SRC/NodeGoat
      [ -d "$D/.git" ] || git clone -q https://github.com/OWASP/NodeGoat.git "$D"
      git -C "$D" fetch -q origin "$NODEGOAT_COMMIT" 2>/dev/null || true
      git -C "$D" -c advice.detachedHead=false checkout -q "$NODEGOAT_COMMIT"
      test -z "$(git -C "$D" status --porcelain)" || { echo "NodeGoat 소스에 바뀐 파일이 있음 — 멈춤"; exit 2; }
      docker build -q -t "abc2lab-practice-nodegoat:${NODEGOAT_COMMIT:0:12}" "$D" > /dev/null
      echo "nodegoat image abc2lab-practice-nodegoat:${NODEGOAT_COMMIT:0:12} $(docker image inspect --format '{{.Id}}' "abc2lab-practice-nodegoat:${NODEGOAT_COMMIT:0:12}")"
      ;;
    crapi)
      while read -r ref name; do
        [ -n "$ref" ] || continue
        docker pull -q "$ref" > /dev/null
        docker tag "$ref" "abc2lab-practice-crapi-$name:20250922"
        echo "crapi image abc2lab-practice-crapi-$name:20250922 ← $ref"
      done < "$JINDO_HOME/config/crapi-images.txt"
      D=$SRC/crAPI
      [ -d "$D/.git" ] || git clone -q --depth 1 --branch "$CRAPI_TAG" https://github.com/OWASP/crAPI.git "$D"
      mkdir -p -m 700 "$JINDO_CRAPI_KEYS"
      cp "$D/deploy/docker/keys/jwks.json" "$JINDO_CRAPI_KEYS/jwks.json"   # crAPI 공개 데모 키(대상의 키, 우리 제어 비밀 아님)
      chmod 600 "$JINDO_CRAPI_KEYS/jwks.json"
      echo "crapi keys → $JINDO_CRAPI_KEYS/jwks.json"
      ;;
    *) echo "대상은 nodegoat·crapi"; exit 2 ;;
  esac
done
