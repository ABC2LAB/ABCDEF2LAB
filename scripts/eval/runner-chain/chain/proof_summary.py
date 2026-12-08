#!/usr/bin/env python3
"""12/5 사용자: 합성·실제 회차 하나의 #1122·#1124 확인. 값 없이 건수·상한만.
- 진단 로그: model_tool_error_returned · tool_hidden · proof_limit_reached 사건 수, reason product_journal_proof_limit 수, run_summary request_split.run_requests
- Host: 발급 목록(evidence-checkpoints.jsonl 첫 줄 limit · 근거 수), seal-checks.json(limit · checks 수)
- DB: db-seal-checks.json(check_limit · checks 수)
사용: proof_summary.py <보관 또는 회차 폴더>"""
import collections, glob, json, os, sys
D = sys.argv[1]
out = {"events": {}, "run_requests": [], "issued": [], "seal_checks": [], "db": None}
ev = collections.Counter(); seen = set()
for p in glob.glob(os.path.join(D, "**", "*.jsonl"), recursive=True):
    if "evidence-checkpoints" in p or "events.jsonl" in p:
        continue
    for line in open(p, encoding="utf-8", errors="replace"):
        if line in seen or '"event"' not in line:
            continue
        seen.add(line)
        try:
            e = json.loads(line)
        except ValueError:
            continue
        n = e.get("event")
        if n in ("model_tool_error_returned", "proof_limit_reached"):
            ev[n + ":" + str(e.get("reason_code"))] += 1
        if e.get("reason_code") in ("tool_hidden", "product_journal_proof_limit", "proof_limit"):
            ev["reason:" + str(e.get("reason_code")) + ":" + str(n)] += 1
        if n == "run_summary":
            rs = (e.get("request_split") or {}).get("run_requests")
            if rs is not None:
                out["run_requests"].append(rs)
out["events"] = dict(ev)
for p in glob.glob(os.path.join(D, "**", "evidence-checkpoints.jsonl"), recursive=True):
    lines = [l for l in open(p) if l.strip()]
    head = json.loads(lines[0]) if lines else {}
    out["issued"].append({"limit": head.get("limit"), "version": head.get("version"), "issued": max(0, len(lines) - 1)})
for p in glob.glob(os.path.join(D, "**", "seal-checks*.json"), recursive=True):
    try:
        s = json.load(open(p))
    except ValueError:
        out["seal_checks"].append({"error": "unreadable"}); continue
    r = s.get("result", s)
    out["seal_checks"].append({"limit": r.get("limit"), "checks": len(r.get("checks") or [])})
p = os.path.join(D, "db-seal-checks.json")
if os.path.exists(p):
    try:
        out["db"] = json.load(open(p))
    except ValueError:
        out["db"] = "unreadable"
print(json.dumps(out, ensure_ascii=False))
