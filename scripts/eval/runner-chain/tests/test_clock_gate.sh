#!/bin/bash
# gates/clock_gate.sh 회귀 시험(실제 시계를 재지 않음): clock_drift.py를 가짜로 바꾼 사본으로 통과·넘김·멈춤과
# GATES 줄이 늘 올바른 JSON인지(넘김 이유에 따옴표·역슬래시·줄바꿈이 있어도) 본다. 사용: bash tests/test_clock_gate.sh
set -u
G=$(cd "$(dirname "$0")/../gates" && pwd)
T=$(mktemp -d); trap 'rm -rf "$T"' EXIT
FAIL=0
cp "$G/clock_gate.sh" "$T/clock_gate.sh"
fake() {  # fake <종료 코드>: 가짜 clock_drift.py(한 줄 찍고 그 코드로 끝남)
  printf 'import sys\nprint("clock_drift seconds=70 drift=+%s worst=%s allowed=0.5")\nsys.exit(%d)\n' "$2" "$2" "$1" > "$T/clock_drift.py"
}
check() {  # check <기대 종료> <설명> <기대 override(true/false/none)> [환경 VAR=값...]
  local want=$1 what=$2 ov=$3; shift 3
  : > "$T/gates"
  env "$@" bash "$T/clock_gate.sh" "$T/gates" > "$T/out" 2>&1; local got=$?
  local row
  row=$(python3 -I -c 'import json,sys
lines = open(sys.argv[1], encoding="utf-8").read().splitlines()
assert len(lines) == 1, f"줄 수 {len(lines)}"
r = json.loads(lines[0])
assert r["gate"] == "clock"
print("none" if "override" not in r else str(r["override"]).lower(), r.get("note", ""), sep="|")' "$T/gates" 2>&1) || { echo "FAIL $what: GATES 줄이 JSON이 아님 — $row"; FAIL=1; return; }
  if [ "$got" = "$want" ] && [ "${row%%|*}" = "$ov" ]; then echo "ok   $what (종료 $got, override $ov)"
  else echo "FAIL $what: 기대 종료 $want·override $ov, 실제 $got·${row%%|*} — $(head -c 200 "$T/out")"; FAIL=1; fi
}
NASTY='흐름 확인 "따옴표" \역슬래시\ 끝'

fake 0 0.000s
check 0 "통과, 이유 없음" none
check 0 "통과, 이유 있음(기록만)" false CHAIN_PURPOSE=flowcheck "CHAIN_CLOCK_OVERRIDE_NOTE=$NASTY"
fake 1 0.534s
check 2 "넘음, 비교 회차" none CHAIN_PURPOSE=compare
check 2 "넘음, 비교 회차에 이유를 줘도 멈춤" false CHAIN_PURPOSE=compare "CHAIN_CLOCK_OVERRIDE_NOTE=$NASTY"
check 2 "넘음, 흐름 확인인데 이유 없음" none CHAIN_PURPOSE=flowcheck
check 0 "넘음, 흐름 확인 + 이유(따옴표·역슬래시)" true CHAIN_PURPOSE=flowcheck "CHAIN_CLOCK_OVERRIDE_NOTE=$NASTY" 'CHAIN_CLOCK_PRIOR=앞 "값" +0.534s'
check 0 "넘음, 흐름 확인 + 줄바꿈 든 이유" true CHAIN_PURPOSE=flowcheck "CHAIN_CLOCK_OVERRIDE_NOTE=$(printf '첫 줄\n둘째 줄')"
# 이유 글이 그대로 남는지
: > "$T/gates"; env CHAIN_PURPOSE=flowcheck "CHAIN_CLOCK_OVERRIDE_NOTE=$NASTY" bash "$T/clock_gate.sh" "$T/gates" > /dev/null 2>&1
if python3 -I -c 'import json,sys; sys.exit(0 if json.loads(open(sys.argv[1]).read())["note"] == sys.argv[2] else 1)' "$T/gates" "$NASTY"; then echo "ok   이유 글이 그대로 남음"; else echo "FAIL 이유 글이 바뀜"; FAIL=1; fi
# 기록을 못 쓰면 멈춤
fake 0 0.000s
if bash "$T/clock_gate.sh" "$T/no-such-dir/gates" > /dev/null 2>&1; then echo "FAIL 기록 실패인데 통과"; FAIL=1; else echo "ok   기록을 못 쓰면 멈춤"; fi
[ $FAIL = 0 ] && echo "test_clock_gate: 전부 통과" || { echo "test_clock_gate: 실패 있음"; exit 1; }
