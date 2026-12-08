#!/usr/bin/env python3
"""#936 확인(11/25): 점검 하나의 초안 상태(GET /api/diagnoses/v2/drafts/{id}/status)를 2초마다 읽어 account_auth·
account_auth_updated_at(어디에 있든)과 상태·단계가 바뀔 때만 남긴다. 계정 라벨과 고정 상태 값만 낸다.
사용: acctauth_watch.py <초안 ID> [분]"""
import json, os, sys, time
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from map_evidence import api, token
draft = sys.argv[1]; deadline = time.time() + 60 * (int(sys.argv[2]) if len(sys.argv) > 2 else 25)
t = token(); last = None
def find(o, path=""):
    out = {}
    if isinstance(o, dict):
        for k, v in o.items():
            if k in ("account_auth", "account_auth_updated_at"):
                out[path + "." + k] = v
            else:
                out.update(find(v, path + "." + k))
    elif isinstance(o, list):
        for i, v in enumerate(o):
            out.update(find(v, f"{path}[{i}]"))
    return out
while time.time() < deadline:
    st, b = api("GET", f"/api/diagnoses/v2/drafts/{draft}/status", token=t)
    d = b.get("draft") if isinstance(b, dict) and isinstance(b.get("draft"), dict) else (b or {})
    row = {"status": st, "state": d.get("state"), "phase": d.get("phase"), "auth": find(b)}
    if row != last:
        print(json.dumps({"at": time.strftime("%H:%M:%S"), **row}, ensure_ascii=False), flush=True); last = row
    if d.get("state") in ("completed", "failed", "cancelled", "unknown"):
        time.sleep(4)
        st, b = api("GET", f"/api/diagnoses/v2/drafts/{draft}/status", token=t)
        print(json.dumps({"at": time.strftime("%H:%M:%S"), "final": True, "auth": find(b)}, ensure_ascii=False)); break
    time.sleep(2)
