#!/usr/bin/env python3
"""12/1 오후 사용자: 회차 마감 실패나 E② Host 막힘이 나오면 해제·복구하지 말고 자료부터 남긴 뒤 멈추고 보고한다.
회차 하나가 끝난 뒤(run_one 수집 뒤) 그 폴더를 보고 멈출지 정한다. 출력은 까닭 코드 한 줄(JSON), 멈춤이면 종료 코드 10.
멈춤:
  - 점검 만들기·시작 거부(예: 409 busy·e2_host_recovery_required — 앞 회차가 Host를 막아 둔 경우)
  - 끝 상태를 못 받음(시한 안에 안 끝남) 또는 끝 상태 unknown(회차 마감 확인 못 함)
  - 회차 끝 사유(reason_code)가 마감·Host·감사·실행 결속 실패 쪽(closure·host·audit·lease·execution_* 등)
  - (12/2 사용자) 회차 단위 마감 실패만: 진단 로그 run_finished·audit_close가 없거나 succeeded 아님, Host 저널 head가 sealed 아님(열린 head),
    Host 저널에 결과 없는 시도(결과 불명)가 남음. Worker 하나의 진단 로그 사유(e2_http_execution_closure_incomplete 등)는
    기록만 하고(recorded) 멈추지 않는다.
  - 거짓 CONFIRMED 의심: E③ 판정 목록에 CONFIRMED가 있는데 그 회차가 VAmPI vulnerable=1이 아님(사용자 상시 규칙: 거짓 CONFIRMED면 전체 중지)
    단 crapi 종류는 멈추지 않고 e3_confirmed_check로 표시 → crapi_confirm_check.py가 근거 셋으로 '기대한 확정'인지 가린다(12/2 사용자).
사용: python3 -I stop_check.py <회차 폴더> <vuln1|crapi|other>  (RUN_TASK=작업 번호)"""
import glob
import json
import os
import re
import sys

O, KIND = sys.argv[1], sys.argv[2]
TASK = os.environ.get("RUN_TASK")
BAD = re.compile(r"closure|e2_http_host|e2_host|host_unavailable|host_recovery|audit|lease|execution_result|execution_closure|recovery|e2_execution_unavailable|seal_check|seal_failed|e2_acquire|acquire_failed")


def jl(path):
    out = []
    try:
        for line in open(path, encoding="utf-8", errors="replace"):
            try:
                out.append(json.loads(line))
            except ValueError:
                pass
    except OSError:
        pass
    return out


reasons = []
run = jl(f"{O}/run.out")
create = next((r for r in run if "create" in r), None)
start = next((r for r in run if "start" in r and "state" not in r), None)
final = next((r["final"] for r in reversed(run) if "final" in r), None)
if not create or create.get("create") not in (200, 201) or create.get("state") != "ready":
    reasons.append(f"create_refused:{(create or {}).get('create')}")
elif not start or start.get("start") not in (200, 201, 202):
    reasons.append(f"start_refused:{(start or {}).get('start')}")
if final is None and not reasons:
    reasons.append("no_final")
if final:
    if final.get("state") == "unknown":
        reasons.append("state_unknown")
    rc = str(final.get("reason_code") or "")
    if BAD.search(rc):
        reasons.append(f"reason_code:{rc}")
diag = []
for p in glob.glob(f"{O}/diaglog-*.jsonl"):
    diag += jl(p)
if TASK:
    diag = [r for r in diag if str(r.get("task_id")) == TASK]
# Worker 단위 마감·Host 사유는 기록만(12/2 사용자). 회차 단위는 아래 run_finished·audit_close·Host 저널로 본다.
recorded = sorted({f"{r.get('component')}|{r.get('event')}|{r.get('reason_code')}" for r in diag
                   if r.get("status") not in ("succeeded", "ok", None) and BAD.search(str(r.get("reason_code") or ""))})
run_level = {}
if final is not None:
    for name, pick in (("run_finished", lambda r: r.get("event") == "run_finished"),
                       ("audit_close", lambda r: r.get("event") == "stage_finished" and r.get("stage") == "audit_close")):
        got = [r for r in diag if r.get("component") == "supervisor" and pick(r)]
        run_level[name] = sorted({str(r.get("status")) for r in got}) or ["missing"]
        if run_level[name] != ["succeeded"]:
            reasons.append(f"{name}:{'|'.join(run_level[name])}")
    host = {"head_phase": None, "attempts": 0, "unresolved_attempts": None}
    try:
        host["head_phase"] = json.load(open(f"{O}/host-journal/head.json")).get("Phase")
        stages = {}
        for line in open(f"{O}/host-journal/events.jsonl", encoding="utf-8"):
            ev = ((json.loads(line).get("Record") or {}).get("Event") or {}) if line.strip() else {}
            if ev.get("attempt_id"):
                stages.setdefault(ev["attempt_id"], set()).add(ev.get("stage"))
        host["attempts"] = len(stages)
        host["unresolved_attempts"] = sum(1 for v in stages.values() if "intent" in v and "result" not in v)
    except (OSError, ValueError, AttributeError):
        pass
    run_level["host"] = host
    if host["head_phase"] != "sealed":
        reasons.append(f"host_head:{host['head_phase']}")
    if host["unresolved_attempts"] != 0:
        reasons.append(f"host_unresolved_attempts:{host['unresolved_attempts']}")
try:
    v = json.load(open(f"{O}/api-product-verdicts.json"))["body"]
    confirmed = sum(1 for i in (v or {}).get("items") or [] if str(i.get("oracle_value") or "").upper() == "CONFIRMED")
except (OSError, ValueError, KeyError, AttributeError, TypeError):
    confirmed = 0
if confirmed and KIND not in ("vuln1", "crapi"):
    reasons.append(f"e3_confirmed_review:{confirmed}")
print(json.dumps({"stop": bool(reasons), "reasons": reasons, "recorded": recorded, "run_level": run_level,
                  "e3_confirmed_check": bool(confirmed and KIND == "crapi"), "final_state": (final or {}).get("state"),
                  "final_reason_code": (final or {}).get("reason_code"), "e3_confirmed": confirmed}, ensure_ascii=False))
sys.exit(10 if reasons else 0)
