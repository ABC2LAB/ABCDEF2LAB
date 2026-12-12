#!/bin/bash
# 원본(B) 대상 이미지(계정이 미리 든 VAmPI·계정과 A 차량이 든 crAPI DB·계정을 users.yml에 구운 Juice Shop) 만들기 — b/target_images.py 앞단.
# Docker 빌드·컨테이너가 있다 → 측정 구간이 아닐 때, 다른 세션에 Docker 사용을 알리고 heavy_ok 통과 뒤에만. 모델 호출 없음.
# 사용: b/target_images.sh <vampi|crapi|juiceshop> [--rebuild]      (만든 뒤 b/prepare.sh가 b/image_ids.sh로 내용 ID를 읽는다)
set -euo pipefail
. "$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)/paths.sh"
"$JINDO_HOME/gates/heavy_ok.sh" || { echo "heavy_not_ok — 시작 안 함"; exit 9; }
exec python3 -I "$JINDO_HOME/b/target_images.py" "$@"
