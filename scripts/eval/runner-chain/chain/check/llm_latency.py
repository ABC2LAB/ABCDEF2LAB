#!/usr/bin/env python3
"""회차의 모델 호출당 시간을 센다(llm_records.jsonl의 latency_ms, 값·글은 안 냄). 두 회차를 주면 나란히 낸다.
12/8 사용자: #1196 뒤 기록 쓰기가 호출이 돌아오기 전 동기 쓰기라 행이 커진 만큼 호출마다 늘 수 있다 — 이전 회차와 비교.
사용: llm_latency.py <회차 폴더(run1-vampi 등)> [비교할 회차 폴더]"""
import json
import os
import statistics
import sys


def summary(folder):
    lat, sizes, status = [], [], {}
    with open(os.path.join(folder, "llm_records.jsonl"), encoding="utf-8", errors="replace") as f:
        for line in f:
            try:
                d = json.loads(line)
            except ValueError:
                continue
            st = str(d.get("status"))
            status[st] = status.get(st, 0) + 1
            if isinstance(d.get("latency_ms"), (int, float)):
                lat.append(d["latency_ms"])
            sizes.append(len(d.get("request_body") or "") + len(d.get("response_body") or ""))
    lat.sort()
    q = lambda p: lat[min(len(lat) - 1, int(p * len(lat)))] if lat else None  # noqa: E731
    return {"folder": os.path.basename(os.path.dirname(folder.rstrip("/"))) + "/" + os.path.basename(folder.rstrip("/")),
            "calls": len(lat), "status": status, "latency_ms": {"median": q(0.5), "p90": q(0.9), "max": lat[-1] if lat else None,
            "mean": round(statistics.mean(lat)) if lat else None, "total_s": round(sum(lat) / 1000)},
            "record_bytes": {"median": sorted(sizes)[len(sizes) // 2] if sizes else None, "total_mb": round(sum(sizes) / 1048576, 1)}}


for folder in sys.argv[1:3]:
    print(json.dumps(summary(folder), ensure_ascii=False))
