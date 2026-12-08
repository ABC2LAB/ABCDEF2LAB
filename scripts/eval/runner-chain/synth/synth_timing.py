#!/usr/bin/env python3
"""합성 회차 시간 요약(사용자 12/4 밤: 보관 사본을 지우기 전에 남김). 값은 없고 시각·지연만.
- E② 요청별 지연: Host 저널(보관 사본 e2-host-state/journals/*/events.jsonl) intent → result, 프로그램별 n·중앙값·최대(ms)
- 회차 시작(runner-result started_at)부터 마지막 모델 요청(program model intent)까지 초, 첫 E② 요청부터 마지막 모델 요청까지 초
사용: synth_timing.py <회차 폴더> <보관 사본 폴더>"""
import collections, datetime, glob, json, os, statistics, sys

RUN, KEEP = sys.argv[1], sys.argv[2]


def ts(s):
    s = s.replace("+00:00", "").rstrip("Z")
    return datetime.datetime.fromisoformat(s[:26])


ev = []
for path in glob.glob(os.path.join(KEEP, "e2-host-state", "journals", "*", "events.jsonl")):
    for line in open(path, encoding="utf-8", errors="replace"):
        if line.strip():
            try:
                ev.append(((json.loads(line).get("Record") or {}).get("Event") or {}))
            except ValueError:
                pass
start = {e.get("attempt_id"): ts(e["at"]) for e in ev if e.get("stage") == "intent" and e.get("at")}
lat = collections.defaultdict(list)
for e in ev:
    if e.get("stage") == "result" and e.get("attempt_id") in start and e.get("at"):
        lat[e.get("program") or "model"].append((ts(e["at"]) - start[e["attempt_id"]]).total_seconds() * 1000)
out = {"journal_events": len(ev),
       "e2_latency_ms": {k: {"n": len(v), "median": round(statistics.median(v), 1), "max": round(max(v), 1)} for k, v in lat.items()}}
model_intents = sorted(ts(e["at"]) for e in ev if e.get("stage") == "intent" and (e.get("program") or "model") == "model" and e.get("at"))
try:
    started = ts(json.load(open(os.path.join(RUN, "runner-result.json")))["started_at"])
except (OSError, ValueError, KeyError):
    started = None
if model_intents:
    out["first_e2_to_last_model_s"] = round((model_intents[-1] - min(start.values())).total_seconds(), 1)
    if started:
        out["run_start_to_last_model_s"] = round((model_intents[-1] - started).total_seconds(), 1)
print(json.dumps(out, ensure_ascii=False))
