#!/usr/bin/env python3
"""chain/check/function_stops.py(D3) 시험: 가짜 후속 검토 폴더(정책 조회 원문·실행 목록·판정 줄). 파일만.
확인: 기능 수준 후보만 세고, 멈춤 분류 다섯(준비됨·정책 질문만·정책+그 밖·그 밖만·사유 없음), 실행·확정 수, 경로·ID 값 없음,
정책 조회 폴더가 없으면 2. 사용: python3 -I -B tests/function_stops_test.py"""
import json
import os
import subprocess
import sys
import tempfile

H = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
sys.path.insert(0, os.path.join(H, "chain", "check"))
import function_stops as fs  # noqa: E402

FAILS = []


def check(name, ok, detail=None):
    print(("ok   " if ok else "FAIL ") + name + ("" if ok else f" :: {detail}"))
    if not ok:
        FAILS.append(name)


def policy(kind, status, missing, ready=False, path="/synthetic/admin/report-77"):
    return {"status": 200, "body": {"kind": kind, "status": status, "missing": missing, "verification_ready": ready,
                                    "observation": {"method": "GET", "path": path, "template": path}}}


def folder(policies, executions=(), verdicts=None):
    d = tempfile.mkdtemp(prefix="review2-crapi-")
    os.makedirs(os.path.join(d, "access-policy"))
    for cid, doc in policies.items():
        with open(os.path.join(d, "access-policy", f"access-policy-{cid}.json"), "w", encoding="utf-8") as f:
            f.write(doc if isinstance(doc, str) else json.dumps(doc))
    with open(os.path.join(d, "executions.txt"), "w", encoding="utf-8") as f:
        f.write("".join(f"{c} 9 run-e3-review-{c}\n" for c in executions))
    for cid, (name, confirmed) in (verdicts or {}).items():
        os.makedirs(os.path.join(d, name))
        with open(os.path.join(d, name, "verdicts.out"), "w", encoding="utf-8") as f:
            f.write("log line\n" + json.dumps({"confirmed": confirmed}) + "\n")
    return d


d = folder({
    "11": policy("function", "policy_needed", ["policy_unresolved", "admin_account_missing"]),
    "12": policy("function", "policy_needed", ["policy_unresolved"]),
    "13": policy("function", "observation_unavailable", ["followup_review_not_available"]),
    "14": policy("function", "policy_available", [], ready=True),
    "15": policy("function", "policy_available", [], ready=True),
    "16": policy("function", "policy_needed", []),
    "21": policy("object", "policy_needed", ["policy_unresolved"]),
    "22": policy(None, "not_access_control", []),
    "23": "{not json",
}, executions=("14", "15", "21"), verdicts={"14": ("candidate-14", 1), "15": ("candidate-15-answered", 0)})
rows, summary = fs.stops(d)
by = {r["candidate"]: r for r in rows}
check("only function candidates counted", sorted(by) == ["11", "12", "13", "14", "15", "16"], sorted(by))
check("classes", [by[c]["class"] for c in ("11", "12", "13", "14", "15", "16")]
      == ["policy_and_other", "policy_only", "other_only", "ready", "ready", "no_reason"], [r["class"] for r in rows])
check("missing sorted, method kept", by["11"]["missing"] == ["admin_account_missing", "policy_unresolved"] and by["11"]["method"] == "GET")
check("executed and confirmed read from executions and verdicts (answered folder too)",
      [by[c]["executed"] for c in ("12", "14", "15")] == [False, True, True] and by["14"]["confirmed"] == 1 and by["15"]["confirmed"] == 0
      and by["12"]["confirmed"] is None)
check("summary", summary["function_candidates"] == 6 and summary["by_class"] == {"no_reason": 1, "other_only": 1, "policy_and_other": 1,
                                                                                  "policy_only": 1, "ready": 2}
      and summary["admin_account_missing"] == 1 and summary["executed"] == 2 and summary["confirmed"] == 1 and summary["unreadable_files"] == 1, summary)
p = subprocess.run([sys.executable, "-I", "-B", os.path.join(H, "chain", "check", "function_stops.py"), d], capture_output=True, text=True, timeout=30)
check("cli prints rows + summary, no path values", p.returncode == 0 and len(p.stdout.splitlines()) == 7 and "/synthetic/" not in p.stdout
      and json.loads(p.stdout.splitlines()[-1])["summary"]["function_candidates"] == 6, (p.returncode, p.stdout[-300:]))
# 정책 조회 폴더가 없으면 그 폴더는 오류 줄, 하나도 없으면 2. 하나라도 있으면 0.
empty = tempfile.mkdtemp()
p = subprocess.run([sys.executable, "-I", "-B", os.path.join(H, "chain", "check", "function_stops.py"), empty], capture_output=True, text=True, timeout=30)
check("no access-policy folder → 2", p.returncode == 2 and "access_policy_folder_missing" in p.stdout, p.stdout)
p = subprocess.run([sys.executable, "-I", "-B", os.path.join(H, "chain", "check", "function_stops.py"), empty, d], capture_output=True, text=True, timeout=30)
check("one folder missing, one present → 0", p.returncode == 0 and p.stdout.count('"summary"') == 1)
p = subprocess.run([sys.executable, "-I", "-B", os.path.join(H, "chain", "check", "function_stops.py")], capture_output=True, text=True, timeout=30)
check("cli usage → 1", p.returncode == 1 and "function_stops.py <후속 검토 폴더>" in p.stdout)
# 체인이 정책 조회를 받은 바로 뒤에 센다(정적 확인)
chain = open(os.path.join(H, "chain", "real_multi3.sh"), encoding="utf-8").read()
check("real_multi3 runs function_stops after access_policy_dump",
      chain.index("$RR/check/access_policy_dump.py") < chain.index("$RR/check/function_stops.py $V > $V/function-stops.jsonl"))

print("function_stops_test: " + ("전부 통과" if not FAILS else f"실패 {len(FAILS)}"))
sys.exit(1 if FAILS else 0)
