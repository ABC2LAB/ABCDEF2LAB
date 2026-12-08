#!/bin/bash
# 시작 전 시계 검사(70초에 벽시계와 단조 시계 차이 ≤ 0.5초). 결과를 한 줄 JSON으로 GATES 파일에 더한다.
# 기준을 넘으면 종료 2. 단, 흐름 확인용 회차(CHAIN_PURPOSE=flowcheck)에서 사람이 이유를 적어 넘긴 경우
# (CHAIN_CLOCK_OVERRIDE_NOTE="<이유>")만 기록을 남기고 진행한다. 비교 회차(compare)는 넘길 수 없다.
# 사용: clock_gate.sh <GATES 파일>
set -u
GATES=${1:?GATES 파일}
CLK=$(python3 -I "$(dirname "$0")/clock_drift.py" 70 0.5); CRC=$?; echo "$CLK"
NOTE=${CHAIN_CLOCK_OVERRIDE_NOTE:-}
PRIOR=${CHAIN_CLOCK_PRIOR:-}   # 다시 켠 뒤 점검 등 앞서 잰 값(기록만)
if [ $CRC = 0 ]; then
  printf '{"gate":"clock","rc":0,"line":"%s","prior":"%s"}\n' "$CLK" "$PRIOR" >> "$GATES"; exit 0
fi
if [ -n "$NOTE" ] && [ "${CHAIN_PURPOSE:-compare}" = flowcheck ]; then
  printf '{"gate":"clock","rc":%d,"line":"%s","prior":"%s","override":true,"note":"%s"}\n' $CRC "$CLK" "$PRIOR" "$NOTE" >> "$GATES"
  echo "clock_over_but_override (flowcheck): $NOTE"; exit 0
fi
printf '{"gate":"clock","rc":%d,"line":"%s","prior":"%s"}\n' $CRC "$CLK" "$PRIOR" >> "$GATES"
echo "clock_drift — 시작 안 함"; exit 2
