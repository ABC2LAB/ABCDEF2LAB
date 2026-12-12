#!/bin/bash
# 원본(B) 한 회차 — 대상 하나. **유료(모델 호출). 사용자 지시 뒤에만 돌린다.** 준비는 b/prepare.sh.
# 사용: b/run.sh <vampi|crapi|nodegoat|juiceshop> [official_session 인자 …]     점검만(모델 호출 없음): DRY=1 b/run.sh <대상>
# 환경(선택): B_CURRENT(기본 $JINDO_RUNS/b/current.json) · B_USAGE_CAP_USD(기본 4) · B_RUN_TIMEOUT(회차 대기 시한 초, 기본 4800 —
#   시간 예산 3600 + 대상 기동·끝 처리. crAPI는 기동만 1분 30초쯤) · MIN_COMMIT_GB(gates/heavy_ok.sh가 읽음)
# 하는 일: 시작 전 검사(호스트 시계 70초에 0.5초 이하 · 키 한도 · 다른 컨테이너 없음) → official_session(B만 1회, b/b_only.py)
#   + 멈춤 처리·비밀 파일 정리. 화면 관찰은 없다(B에는 화면이 없다). 제공자 점검은 준비한 manifest 틀(모델만 바꾼 것)로 한다.
# 측정 구간 시작·끝 알림은 부르는 세션이 다른 세션에 한다. 끝나면 b/after.sh <대상>으로 정답 비교·엔드포인트 집계.
# 멈추기: 이 대본에 Ctrl-C 또는 SIGINT·SIGTERM(PID로). 진행 중 회차는 러너가 정리해 시도로 세고, 다음 회차는 시작하지 않는다.
set -u
# 뒤에서 띄우면(`cmd &`, nohup) 셸이 SIGINT를 무시(SIG_IGN)한 채 시작하고, bash는 그 상태에서 INT trap을 걸 수 없다(2026-11-23 검사).
# 무시 상태면 SIGINT를 기본으로 되돌린 채 이 대본을 한 번 다시 띄운다 — 멈춤(Ctrl-C·SIGINT·SIGTERM)이 늘 아래 순서를 탄다.
if [ -z "${RUN_SH_SIGNALS_RESET:-}" ] && [ $(( 0x$(awk '/^SigIgn:/{print $2}' /proc/$$/status) & 2 )) -ne 0 ]; then
  export RUN_SH_SIGNALS_RESET=1
  exec python3 -I -c 'import os, signal, sys; signal.signal(signal.SIGINT, signal.SIG_DFL); os.execv("/bin/bash", ["bash", *sys.argv[1:]])' "$0" "$@"
fi
. "$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)/paths.sh"
B=$JINDO_HOME/b; G=$JINDO_HOME/gates
TARGET=${1:?대상}; shift
ALL=${B_CURRENT:-$JINDO_RUNS/b/current.json}
[ -f "$ALL" ] || { echo "b/prepare.sh 먼저"; exit 2; }
SESSION_ROOT=$(python3 -I -c 'import json,sys;print(json.load(open(sys.argv[1]))["session"])' "$ALL")
S=$SESSION_ROOT/$TARGET
for f in runner.json preflight.json current.json; do [ -f "$S/$f" ] || { echo "b/prepare.sh 먼저($S/$f 없음)"; exit 2; }; done
[ -f "$SESSION_ROOT/manifest-template.json" ] || { echo "manifest_template_missing"; exit 2; }
TREE=$(python3 -I -c 'import json,sys;print(json.load(open(sys.argv[1]))["tree"])' "$S/current.json")
KEY_FILE=$JINDO_SECRETS/openrouter.key
CAP=${B_USAGE_CAP_USD:-4}
STAMP=$(date -u +%Y%m%dt%H%M%Sz)
SESSION_ARGS=(--repeats 1 --o-manifest-template "$SESSION_ROOT/manifest-template.json" --run-timeout "${B_RUN_TIMEOUT:-4800}")
if [ "${DRY:-0}" = 1 ]; then
  exec python3 -I -B "$B/b_only.py" "$TREE" --repeats 1 --session-dir "$S/dry-$STAMP" --dry-run "$@"
fi
[ -f "$KEY_FILE" ] || { echo "key_file_missing — $KEY_FILE"; exit 2; }
python3 -I "$G/clock_drift.py" 70 0.5 || { echo "clock_drift — 시작 안 함"; exit 2; }
NEED=$(python3 -I -c 'import sys;print(float(sys.argv[1])+1)' "$CAP")
CREDIT=$(python3 -I "$G/credit_check.py" "$NEED"); CRC=$?
echo "credit $CREDIT"; [ $CRC = 0 ] || { echo "credit_below_need_or_unknown — 시작 안 함"; exit 3; }
[ "$(docker ps -q | wc -l)" = 0 ] || { echo "containers_running — 시작 안 함(다른 세션 컨테이너면 확인)"; exit 9; }
# Juice Shop: 준비 뒤 자격 파일이 바뀌었으면 B 이미지 계정과 O 계정이 어긋난다 → 회차 직전에 한 번 더(일치 여부만, 감독 D-64)
if [ "$TARGET" = juiceshop ]; then
  JS_ID=$(python3 -I -c 'import json,sys;print(json.load(open(sys.argv[1]))["target_image_id"])' "$S/runner.json")
  python3 -I "$B/juiceshop_accounts_match.py" "$JS_ID" || { echo "juiceshop_accounts_mismatch — 시작 안 함"; exit 3; }
fi
echo "b_start $(date -u +%FT%TZ) target=$TARGET session=$S cap_usd=$CAP $(python3 -I -c 'import json,sys;d=json.load(open(sys.argv[1]));print("model="+d["model"],"ours="+d["ours"][:8],"base="+d["base"][:8])' "$S/current.json")"
OUT=$S/run-b-$STAMP.out
# 기록 사본: tee는 INT·TERM을 무시하게 띄운다(Ctrl-C가 tee를 먼저 죽여 이 셸이 SIGPIPE로 정리 없이 끝나지 않게).
exec > >(trap "" INT TERM; exec tee "$OUT") 2>&1
SESSION=$S/session-$STAMP
MEM_PID=""; SESSION_PID=""; MEM=$S/mem-$STAMP.log
export RUN_STOP_MARK="$S/stop-$STAMP.mark"   # b/heavy_gate.sh가 본다(멈춤 요청 뒤 새 회차 시작 막기)
# 러너는 official_session이 자기 세션으로 띄워 PID를 모른다. 설정 파일 경로로 찾는다(앞 글자를 [ ]로 감싸 이 셸·pgrep 자신과 안 겹침).
RUNNER_PATTERN="[s]cripts/eval/runner.py --config $S/runner.json"
RUNS_ROOT=$(python3 -I -c "import json,sys;print(json.load(open(sys.argv[1]))['runs_root'])" "$S/runner.json")
RUNS_BEFORE=$(ls -A "$RUNS_ROOT" 2>/dev/null | wc -l)
echo "session=$SESSION run_sh_sha256=$(sha256sum "$0" | cut -c1-64)"
# 세션 폴더에 run-meta.json(민준 12/10): 짝인 O 커밋의 'O만 가진 자원'(공개 JWT 비밀 목록 등)을 적되 side B·o_only_resources_in_run
# false라 이 회차(B)엔 없다는 게 보인다. official_session은 있는 세션 폴더를 그대로 쓴다(세션 기록 파일이 있을 때만 거절).
OURS=$(python3 -I -c 'import json,sys;print(json.load(open(sys.argv[1]))["ours"])' "$S/current.json")
# D2(감독 D-29): 준비 때 작업 글에 선언 정책 문장을 붙였으면(declared-policy.json in_task) run-meta에도 표시한다. 파일이 없으면(옛 준비) 안 붙인 것.
DPFLAG=(); python3 -I -c 'import json,sys;sys.exit(0 if json.load(open(sys.argv[1])).get("in_task") is True else 1)' "$S/declared-policy.json" 2>/dev/null \
  && DPFLAG=(--declared-policy-in-task)
mkdir -p -m 0700 "$SESSION" && python3 -I "$G/run_meta.py" "$SESSION" "$OURS" compare --side B "${DPFLAG[@]}" \
  || { echo "run_meta_failed — 시작 안 함"; exit 2; }
# 끝나면(정상·SIGINT·SIGTERM 모두) 비밀 파일을 지우고, 메모리 기록을 끝내고, 남은 러너 프로세스 수를 적는다
cleanup() {
  rm -f "$S/eval.secrets.env" "$S/manifest.json" "$S/admin.password"
  [ -n "$MEM_PID" ] && { pkill -P "$MEM_PID" 2>/dev/null; kill "$MEM_PID" 2>/dev/null; }
  echo "leftover_runner_processes=$(pgrep -f "$RUNNER_PATTERN" | wc -l)"
  rm -f "$RUN_STOP_MARK"
  echo "b_exit_at=$(date -u +%FT%TZ) newest_run=$(ls -1t "$RUNS_ROOT" 2>/dev/null | head -1)"
  true
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
python3 -I "$B/session_secrets.py" "$S" "$KEY_FILE" || exit 2
# 실행 중 여유 메모리 1분 간격 기록. 판정에는 안 쓴다
( trap - INT TERM; while true; do echo "$(date -u +%H:%M:%S) $(MIN_AVAIL_GB=0 MIN_COMMIT_GB=0 "$G/heavy_ok.sh" 2>&1 | tail -1)" >> "$MEM"; sleep 60; done ) &
MEM_PID=$!
# 멈춤(운영자 Ctrl-C·SIGTERM): 러너는 자기 세션(start_new_session)이라 그룹 SIGINT가 닿지 않고, official_session만 받으면 시도 줄을
# 못 쓰고 끝나 러너가 혼자 계속 돈다(2026-11-23 검사). 그래서 세션도 자기 세션으로 띄우고, 신호는 이 셸이 받아 순서대로 멈춘다:
# ① 멈춤 표시(b/heavy_gate.sh가 다음 회차 시작을 막음) ② 진행 중 러너 그룹에 SIGINT → 러너가 정리하고 결과를 쓰면 세션이 시도로 센다
# ③ 세션이 다음 회차 앞(heavy_wait stop_requested)에서 멈추면 세션에 SIGINT. 두 번째 Ctrl-C는 곧바로 세션에 SIGINT(강제).
STOPPING=0
on_stop() {
  if [ "$STOPPING" = 1 ]; then echo "stop_forced_at=$(date -u +%H:%M:%S)"; [ -n "$SESSION_PID" ] && kill -INT "$SESSION_PID" 2>/dev/null; return; fi
  STOPPING=1; touch "$RUN_STOP_MARK"; echo "stop_requested_at=$(date -u +%H:%M:%S)"
  R=$(pgrep -f "$RUNNER_PATTERN" | head -1)
  if [ -n "$R" ]; then echo "runner_sigint pid=$R"; kill -INT -- -"$R" 2>/dev/null; fi
}
trap on_stop INT TERM
setsid python3 -I -B "$B/b_only.py" "$TREE" "${SESSION_ARGS[@]}" --session-dir "$SESSION" --tree "$TREE" \
  --config "$S/runner.json" --preflight "$S/preflight.json" --admin-password-file "$S/admin.password" \
  --grace 120 --post-timeout 300 --key-file "$KEY_FILE" --usage-cap-usd "$CAP" --min-remaining-usd 0.30 \
  --provider-probe --heavy-check "$B/heavy_gate.sh" "$@" &
SESSION_PID=$!
SESSION_EXIT=""
while [ -z "$SESSION_EXIT" ]; do
  wait "$SESSION_PID"; rc=$?
  if ! kill -0 "$SESSION_PID" 2>/dev/null; then SESSION_EXIT=$rc; break; fi
  # 신호로 wait가 깼다(세션은 아직 돎). 멈춤 중이면 세션이 다음 회차 앞에서 막히거나(시도 줄 다 씀) 끝날 때까지 본다
  if [ "$STOPPING" = 1 ]; then
    # 이 세션에서 아직 회차가 하나도 시작되지 않았으면(시작 점검·429 대기 중) 셀 시도가 없으니 곧바로 세션을 멈춘다
    started=$(( $(ls -A "$RUNS_ROOT" 2>/dev/null | wc -l) - RUNS_BEFORE ))
    if [ "$started" -le 0 ] && ! pgrep -f "$RUNNER_PATTERN" >/dev/null; then kill -INT "$SESSION_PID" 2>/dev/null; continue; fi
    for _ in $(seq 1 "${STOP_WAIT_STEPS:-180}"); do
      kill -0 "$SESSION_PID" 2>/dev/null || break
      if ! pgrep -f "$RUNNER_PATTERN" >/dev/null && grep -q 'stop_requested' "$SESSION/session-log.jsonl" 2>/dev/null; then break; fi
      sleep 5
    done
    if kill -0 "$SESSION_PID" 2>/dev/null; then
      if pgrep -f "$RUNNER_PATTERN" >/dev/null; then echo "stop_wait_timeout_runner_alive"; fi
      kill -INT "$SESSION_PID" 2>/dev/null
    fi
  fi
done
echo "session_exit=$SESSION_EXIT"
exit "$SESSION_EXIT"
