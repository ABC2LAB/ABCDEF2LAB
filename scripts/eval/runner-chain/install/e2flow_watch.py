#!/usr/bin/env python3
"""#929·#931 확인(11/25): 점검 하나의 e2-flow target_requests 칸 변화(exploration_state·수)를 2초마다 읽어 바뀔 때만 남기고,
점검이 끝나면 e2-flow/requests를 페이지로 끝까지 읽어 줄 수·중복·순서를 본다. 값(본문)은 출력하지 않는다.
사용: e2flow_watch.py <초안 ID> [--max 분]"""
import json, os, sys, time
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from map_evidence import api, token
draft = sys.argv[1]; deadline = time.time() + 60 * (int(sys.argv[3]) if len(sys.argv) > 3 else 25)
t = token(); last = None; task = None; state = None
def run_row():
    st, b = api("GET", "/api/diagnoses/v2/runs", token=t)
    return next((r for r in (b.get("page") or {}).get("runs", []) if r.get("id") == draft), {})
while time.time() < deadline:
    r = run_row(); task = r.get("task_id") or task; state = r.get("state")
    row = {"state": state, "phase": r.get("phase")}
    if task:
        st, f = api("GET", f"/api/tasks/{task}/e2-flow", token=t)
        tr = (f or {}).get("target_requests") if isinstance(f, dict) else None
        row["e2flow_status"] = st
        if isinstance(f, dict):  # 11/27 #983: 저널 상태와 호출 수
            row["journal"] = f.get("journal")
            calls = f.get("calls")
            row["calls"] = len(calls) if isinstance(calls, list) else calls
        if st != 200 and isinstance(f, dict):
            # 11/27 기존 세션 요청: 404 원인을 가르려고 오류 문구(고정 안내 글, 값 없음)를 같이 남긴다.
            row["e2flow_error"] = str(f.get("error") or f.get("message") or "")[:120]
        row["target_requests"] = {k: tr.get(k) for k in sorted(tr) if not isinstance(tr.get(k), (dict, list))} if isinstance(tr, dict) else tr
    if row != last:
        print(json.dumps({"at": time.strftime("%H:%M:%S"), **row}, ensure_ascii=False), flush=True); last = row
    if state in ("completed", "failed", "cancelled", "unknown"):
        break
    time.sleep(2)
if task:
    # #931 요청 상세 전체 기록을 페이지 끝까지: rows[].index·kind, next_cursor. 줄 수·중복·순서(index 오름차순)를 본다.
    idx, kinds, cursor, pages, total = [], {}, None, 0, None
    while pages < 500:
        q = f"/api/tasks/{task}/e2-flow/requests?limit=50" + (f"&cursor={cursor}" if cursor is not None else "")
        st, b = api("GET", q, token=t); pages += 1
        if st != 200 or not isinstance(b, dict):
            print(json.dumps({"requests_api_status": st})); break
        total = b.get("total")
        for r in b.get("rows") or []:
            idx.append(r.get("index")); kinds[r.get("kind")] = kinds.get(r.get("kind"), 0) + 1
        cursor = b.get("next_cursor")
        if cursor is None:
            break
    print(json.dumps({"requests_rows": len(idx), "unique_index": len(set(idx)), "ascending": idx == sorted(idx),
                      "total": total, "pages": pages, "kinds": kinds}, ensure_ascii=False))
