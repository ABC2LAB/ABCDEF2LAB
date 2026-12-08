#!/bin/bash
# 시작 전 시계 검사(70초에 벽시계와 단조 시계 차이 ≤ 0.5초). 결과를 한 줄 JSON으로 GATES 파일에 더한다.
# 기준을 넘으면 종료 2. 단, 흐름 확인용 회차(CHAIN_PURPOSE=flowcheck)에서 사람이 이유를 적어 넘긴 경우
# (CHAIN_CLOCK_OVERRIDE_NOTE="<이유>")만 기록을 남기고 진행한다. 비교 회차(compare)는 넘길 수 없다.
# 넘김 이유는 통과했을 때도 기록한다(앞서 잰 값 CHAIN_CLOCK_PRIOR와 같이 run-meta.json에 남는다).
# JSON 줄은 python json.dumps로 만든다: 이유 글에 따옴표·역슬래시가 있어도 줄이 깨지지 않는다(깨지면 run_meta.py가 건너뛴다).
# 사용: clock_gate.sh <GATES 파일>
set -u
GATES=${1:?GATES 파일}
CLK=$(python3 -I "$(dirname "$0")/clock_drift.py" 70 0.5); CRC=$?; echo "$CLK"
NOTE=${CHAIN_CLOCK_OVERRIDE_NOTE:-}
PRIOR=${CHAIN_CLOCK_PRIOR:-}   # 다시 켠 뒤 점검 등 앞서 잰 값(기록만)
OVERRIDE=0
[ $CRC != 0 ] && [ -n "$NOTE" ] && [ "${CHAIN_PURPOSE:-compare}" = flowcheck ] && OVERRIDE=1
python3 -I -c 'import json, sys
gates, rc, line, prior, note, override = sys.argv[1:7]
row = {"gate": "clock", "rc": int(rc), "line": line, "prior": prior}
if note:
    row["note"] = note
    row["override"] = override == "1"
with open(gates, "a", encoding="utf-8") as f:
    f.write(json.dumps(row, ensure_ascii=False) + "\n")' "$GATES" "$CRC" "$CLK" "$PRIOR" "$NOTE" "$OVERRIDE" || { echo "clock_gate_record_failed — 시작 안 함"; exit 2; }
[ $CRC = 0 ] && exit 0
[ $OVERRIDE = 1 ] && { echo "clock_over_but_override (flowcheck): $NOTE"; exit 0; }
echo "clock_drift — 시작 안 함"; exit 2
