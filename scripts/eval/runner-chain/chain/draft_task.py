#!/usr/bin/env python3
"""초안 ID → 작업 번호(리허설 설치 48787 제품 API). 값은 출력하지 않는다. 사용: draft_task.py <draft id>"""
import json, os, re, sys, urllib.request
sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
import jindo_paths as jp  # noqa: E402
BASE = "http://127.0.0.1:" + (os.environ.get("JINDO_PRODUCT_PORT") or os.environ.get("PRODUCT_PORT") or "48787")
admin = re.search(r"관리자 비밀번호: (\S+)", open(jp.LOGIN_TXT, encoding="utf-8").read()).group(1)
def api(method, path, body=None, tok=None):
    req = urllib.request.Request(BASE + path, method=method, data=None if body is None else json.dumps(body).encode())
    req.add_header("Content-Type", "application/json")
    if tok:
        req.add_header("Authorization", "Bearer " + tok)
    with urllib.request.urlopen(req, timeout=30) as r:
        return json.loads(r.read() or b"{}")
tok = api("POST", "/api/auth/login", {"username": "ABC2LAB", "password": admin})["token"]
print(api("GET", f"/api/diagnoses/v2/drafts/{sys.argv[1]}/status", tok=tok).get("draft", {}).get("task_id") or "")
