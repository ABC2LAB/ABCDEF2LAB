"""합성 O 회차 둘(기준선, 확인 대상)의 E③ 상태·흔적·E② 저널 사건 수 비교. 근거 파일만 읽고 원문은 없다.

비교하는 것(하나라도 다르면 DIFF): describe()의 칸 전부(회차 이름 빼고 — 러너 결과·목표 상태·구간 사유·전후 검사·
E③ 확인값·E③ 상한·격리 행·E③ 흔적 수)와 e3-traces.json의 E② Host·제품 저널·선언(시각 칸 빼고).
같은 합성 계획이면 이 칸들이 회차마다 같다(12/8 dev-2c79edd7·dev-b0aaf998 두 통과 회차로 확인). 필수 파일
(runner-result.json·e3-traces.json)이 어느 쪽에든 없으면 DIFF다.
종료: 0 전부 SAME · 1 DIFF 있음 · 2 비교기 오류(예외) — 부르는 쪽은 0일 때만 통과로 본다.

사용: python3 -I compare_runs.py <기준선 회차 디렉터리> <확인 회차 디렉터리>
"""

import json
import sys
from pathlib import Path


def load(run: Path, name: str):
    try:
        return json.loads((run / name).read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return None


def describe(run: Path) -> dict:
    result = load(run, "runner-result.json") or {}
    task_end = (load(run, "product-task-end.json") or {}).get("task") or {}
    rows = (load(run, "isolation-evidence.json") or {}).get("rows") or []
    files = load(run, "product-files.json") or {}
    window = load(run, "window-watch.json") or {}
    pre, post = load(run, "pre-checks.json") or {}, load(run, "post-checks.json") or {}
    probes = [(load(run, f"{phase}-probe.json") or {}).get("status") for phase in ("pre", "post")]
    return {
        "run": run.name,
        "status": result.get("status"), "reasons": result.get("reasons"), "signed": bool(result.get("signature")),
        "first_limit": (result.get("first_limit") or {}).get("value"),
        "goal_states": task_end.get("goal_states"), "task_status": task_end.get("status"),
        "window_reasons": window.get("reasons"), "pre_post_violations": (pre.get("violations"), post.get("violations")),
        "probes": probes,
        "e3_confirmation": result.get("e3_confirmation"),
        "e3_limits": {k: v for k, v in (files.get("limits") or {}).items() if k.startswith("e3_")},
        "isolation_e3_rows": [(r.get("status"), r.get("reason")) for r in rows if r.get("kind") == "e3_confirmation"],
        "e3_traces": result.get("e3_traces"),
    }


TIME_KEYS = ("timeline", "timeline_truncated")
REQUIRED_FILES = ("runner-result.json", "e3-traces.json")


def without_time(value):
    return {k: v for k, v in value.items() if k not in TIME_KEYS} if isinstance(value, dict) else value


def after_goal_met(run: Path) -> dict:
    """목표 달성(task done 전환, 초 단위로 잘린 completed_at) 이후의 모델 쪽(의도 번호 > 0) E② 사건 수. 잘린 시각을 쓰므로
    같은 초 안의 앞선 사건도 '뒤'로 셀 수 있다(보수적). 첫 닫힘(control/closed) 시각과 마지막 모델 쪽 사건 시각도 둔다."""
    from datetime import datetime
    def ts(v):
        # 참고 정보라 판정에 쓰지 않는다: 읽지 못하는 시각은 시각 없음으로 센다(model_untimed).
        try:
            return datetime.fromisoformat(v.replace("Z", "+00:00")) if isinstance(v, str) and v else None
        except ValueError:
            return None
    task = ((load(run, "product-task-end.json") or {}).get("task") or {})
    goal_met = ts(task.get("completed_at"))
    out = {"goal_met_at": task.get("completed_at")}
    for key in ("e2_host_journal", "e2_product_journal"):
        timeline = ((load(run, "e3-traces.json") or {}).get(key) or {}).get("timeline")
        if not isinstance(timeline, list) or goal_met is None:
            out[key] = None
            continue
        model = [e for e in timeline if e.get("model") and e.get("stage") in ("intent", "result")]
        closed = [e["at"] for e in timeline if e.get("stage") == "control" and e.get("reason") == "closed" and ts(e.get("at"))]
        untimed = sum(1 for e in model if ts(e.get("at")) is None)
        out[key] = {"model_intent_result": len(model),
                    "model_after_goal_met": sum(1 for e in model if ts(e.get("at")) is not None and ts(e["at"]) >= goal_met),
                    "model_untimed": untimed,
                    "last_model_at": max((e["at"] for e in model if ts(e.get("at"))), default=None, key=ts),
                    "first_closed_at": min(closed, default=None, key=ts),
                    "last_event_at": max((e["at"] for e in timeline if ts(e.get("at"))), default=None, key=ts),
                    "events": len(timeline)}
    return out


def main() -> int:
    base, new = Path(sys.argv[1]), Path(sys.argv[2])
    diff = False
    for run in (base, new):
        for name in REQUIRED_FILES:
            if load(run, name) is None:
                print("missing", "DIFF", json.dumps({"run": run.name, "file": name}, ensure_ascii=False))
                diff = True
    described = [describe(run) for run in (base, new)]
    for item in described:
        print(json.dumps(item, ensure_ascii=False))
    for key in described[0]:
        if key == "run":
            continue
        a, b = described[0][key], described[1][key]
        diff |= a != b
        print(key, "SAME" if a == b else "DIFF", "" if a == b else json.dumps({"base": a, "new": b}, ensure_ascii=False))
    traces = [load(run, "e3-traces.json") or {} for run in (base, new)]
    for key in ("e2_host_journal", "e2_product_journal", "declarations"):
        a, b = without_time(traces[0].get(key)), without_time(traces[1].get(key))
        diff |= a != b
        print(key, "SAME" if a == b else "DIFF", "" if a == b else json.dumps({"base": a, "new": b}, ensure_ascii=False))
    for key in ("host_seal_checks", "host_evidence_checkpoints"):
        print(key, json.dumps(traces[1].get(key), ensure_ascii=False))
    print("after_goal_met", json.dumps(after_goal_met(new), ensure_ascii=False))
    print("compare", "DIFF" if diff else "SAME")
    return 1 if diff else 0


COMPARE_ERROR = 2  # 비교기 자체 오류(DIFF의 1과 구별, 통과 아님)

if __name__ == "__main__":
    try:
        sys.exit(main())
    except Exception as exc:  # noqa: BLE001 — 어떤 예외든 통과로 새지 않게 별도 코드로 끝낸다
        print("compare ERROR", type(exc).__name__, str(exc)[:300])
        sys.exit(COMPARE_ERROR)
