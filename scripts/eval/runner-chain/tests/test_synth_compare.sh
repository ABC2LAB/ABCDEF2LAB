#!/bin/bash
# synth/compare_runs.py 회귀 시험(가짜 회차 폴더, Docker 없음): 같은 회차는 SAME·종료 0, 판정에 쓰는 칸이 하나라도 다르거나
# 필수 파일이 없으면 DIFF·종료 1인지 본다. 동찬님 #1203 재현(기준선 confirmed, 새 회차 inconclusive)을 포함한다.
# 사용: bash tests/test_synth_compare.sh
set -u
SY=$(cd "$(dirname "$0")/../synth" && pwd)
T=$(mktemp -d); trap 'rm -rf "$T"' EXIT
FAIL=0
make_run() {  # make_run <폴더> [키=값 덮어쓰기(JSON 경로는 파일:칸.칸)]...
  python3 -I - "$@" <<'EOF'
import json, os, sys
d = sys.argv[1]
os.makedirs(d, exist_ok=True)
files = {
  "runner-result.json": {"status": "complete", "reasons": [], "signature": "s", "first_limit": {"value": "engine_completed"},
                         "e3_confirmation": {"status": "confirmed", "reason": "e3_confirmed", "requests": 3, "sha256": "a" * 64},
                         "e3_traces": {"e3_events": 4, "result_writes": 1}},
  "product-task-end.json": {"task": {"goal_states": {"met": 1}, "status": "done", "completed_at": "2026-12-09T00:00:00Z"}},
  "isolation-evidence.json": {"rows": [{"kind": "e3_confirmation", "status": "confirmed", "reason": "e3_confirmed"}]},
  "product-files.json": {"limits": {"e3_confirmation_requests": 3}},
  "window-watch.json": {"reasons": []},
  "pre-checks.json": {"violations": []}, "post-checks.json": {"violations": []},
  "pre-probe.json": {"status": "pass"}, "post-probe.json": {"status": "pass"},
  "e3-traces.json": {"e2_host_journal": {"events": 5, "timeline": [{"at": "2026-12-09T00:00:01Z", "model": True, "stage": "intent"}]}, "e2_product_journal": {"events": 2}, "declarations": {"n": 1}},
}
drop = []
for arg in sys.argv[2:]:
    path, _, value = arg.partition("=")
    if value == "DROP":
        drop.append(path); continue
    name, _, keys = path.partition(":")
    node = files[name]
    *head, last = keys.split(".")
    for k in head:
        node = node[k]
    node[last] = json.loads(value)
for name, body in files.items():
    if name not in drop:
        json.dump(body, open(os.path.join(d, name), "w"))
EOF
}
expect() {  # expect <기대 종료> <설명> <기준선> <새 회차> — 종료 코드와 끝 줄(compare SAME/DIFF/ERROR)을 같이 본다
  python3 -I "$SY/compare_runs.py" "$3" "$4" > "$T/out" 2>&1; local got=$?
  local last want_last; last=$(tail -1 "$T/out" | cut -d' ' -f1-2)
  case $1 in 0) want_last="compare SAME";; 1) want_last="compare DIFF";; *) want_last="compare ERROR";; esac
  if [ "$got" = "$1" ] && [ "$last" = "$want_last" ]; then echo "ok   $2 (종료 $got, $last)"
  else echo "FAIL $2: 기대 $1·$want_last, 실제 $got·$last — $(grep -E 'DIFF|ERROR|Error' "$T/out" | head -2 | cut -c1-200)"; FAIL=1; fi
}
make_run "$T/base"
make_run "$T/same"
make_run "$T/same_time" 'e3-traces.json:e2_host_journal.timeline=[{"at": "2026-12-09T00:00:09Z", "model": true, "stage": "result"}]'
make_run "$T/inconclusive" 'runner-result.json:e3_confirmation.status="inconclusive"' 'runner-result.json:e3_confirmation.reason="e3_undecidable"'
make_run "$T/goal" 'product-task-end.json:task.goal_states={"met": 0}'
make_run "$T/iso" 'isolation-evidence.json:rows=[{"kind": "e3_confirmation", "status": "disabled", "reason": "declaration_missing"}]'
make_run "$T/limit" 'product-files.json:limits={"e3_confirmation_requests": 0}'
make_run "$T/journal" 'e3-traces.json:e2_host_journal.events=6'
make_run "$T/noresult" 'runner-result.json=DROP'
make_run "$T/notraces" 'e3-traces.json=DROP'

expect 0 "같은 회차" "$T/base" "$T/same"
expect 0 "시각 칸만 다름" "$T/base" "$T/same_time"
expect 1 "E③ 확인값 confirmed → inconclusive(동찬님 재현)" "$T/base" "$T/inconclusive"
expect 1 "목표 상태 다름" "$T/base" "$T/goal"
expect 1 "격리 행 다름" "$T/base" "$T/iso"
expect 1 "E③ 상한 다름" "$T/base" "$T/limit"
expect 1 "Host 저널 사건 수 다름" "$T/base" "$T/journal"
expect 1 "새 회차에 runner-result.json 없음" "$T/base" "$T/noresult"
expect 1 "기준선에 e3-traces.json 없음" "$T/notraces" "$T/same"
# 참고 칸(목표 뒤 사건)의 시각이 읽히지 않아도 판정은 그대로(오류로 빠지지 않음)
make_run "$T/badtime" 'e3-traces.json:e2_host_journal.timeline=[{"at": "not-a-time", "model": true, "stage": "intent"}]'
expect 0 "참고 칸 시각을 못 읽음" "$T/base" "$T/badtime"
# e3-traces v1(사건 종류 키 네 칸)과 v2(#1199, 다섯째 칸 denial_detail)를 섞어 비교: v1 쪽 키에만 빈 다섯째 칸을 붙인다
K4='{"intent|-|allowed|complete": 2, "control|-|-|closed": 1}'
K5='{"intent|-|allowed|complete|-": 2, "control|-|-|closed|-": 1}'
make_run "$T/v1" 'e3-traces.json:format="abc2lab.e3-traces/v1"' "e3-traces.json:e2_host_journal.by_kind=$K4"
make_run "$T/v2" 'e3-traces.json:format="abc2lab.e3-traces/v2"' "e3-traces.json:e2_host_journal.by_kind=$K5"
make_run "$T/v2_detail" 'e3-traces.json:format="abc2lab.e3-traces/v2"' 'e3-traces.json:e2_host_journal.by_kind={"intent|-|allowed|complete|-": 2, "control|-|-|closed|path_not_allowed": 1}'
make_run "$T/v2_count" 'e3-traces.json:format="abc2lab.e3-traces/v2"' 'e3-traces.json:e2_host_journal.by_kind={"intent|-|allowed|complete|-": 3, "control|-|-|closed|-": 1}'
make_run "$T/v2_four" 'e3-traces.json:format="abc2lab.e3-traces/v2"' "e3-traces.json:e2_host_journal.by_kind=$K4"
make_run "$T/v3" 'e3-traces.json:format="abc2lab.e3-traces/v3"' "e3-traces.json:e2_host_journal.by_kind=$K5"
expect 0 "v1 기준선·v2 새 회차, 다섯째 칸 비어 있음" "$T/v1" "$T/v2"
expect 0 "v2 기준선·v1 새 회차(거꾸로)" "$T/v2" "$T/v1"
expect 1 "v1·v2, v2에 거부 세부 사유 있음" "$T/v1" "$T/v2_detail"
expect 1 "v1·v2, 사건 수 다름" "$T/v1" "$T/v2_count"
expect 1 "같은 v2끼리는 키를 맞추지 않음(네 칸 키는 DIFF)" "$T/v2_four" "$T/v2"
expect 1 "모르는 판(v3)과 v1은 맞추지 않음" "$T/v1" "$T/v3"
make_run "$T/v1_three" 'e3-traces.json:format="abc2lab.e3-traces/v1"' 'e3-traces.json:e2_host_journal.by_kind={"intent|-|allowed": 2}'
make_run "$T/v2_three" 'e3-traces.json:format="abc2lab.e3-traces/v2"' 'e3-traces.json:e2_host_journal.by_kind={"intent|-|allowed|-": 2}'
expect 1 "v1의 네 칸이 아닌 키(모양 이상)는 맞추지 않음" "$T/v1_three" "$T/v2_three"
# 비교기 오류는 DIFF(1)와 다른 코드(2) — 칸 모양이 이상해 describe()가 예외
make_run "$T/broken" 'isolation-evidence.json:rows=["not-a-row"]'
expect 2 "비교기 오류(행 모양 이상)" "$T/base" "$T/broken"
[ $FAIL = 0 ] && echo "test_synth_compare: 전부 통과" || { echo "test_synth_compare: 실패 있음"; exit 1; }
