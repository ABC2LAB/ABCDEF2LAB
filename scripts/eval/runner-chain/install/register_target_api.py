#!/usr/bin/env python3
"""대상 하나를 요청 예산을 정해 등록·소유 확인·승인한다(사용자 12/2: 대상별 예산 — 다음 체인 NodeGoat 400).
화면 등록(rh_ui.py 단계 2~4)은 요청 수 칸이 없고 설치 상한(target_policy.max_requests)을 그대로 보낸다. 그래서 이 대상만 화면과 같은
본문(TargetApprovalPanel register: 주소 경로 · 메서드 · 되돌릴 수 있는 쓰기 · 점검 근거 진술 · 4시간)에 requests만 바꿔 API로 보낸다.
회차의 요청 예산은 대상의 requests다(product_runtime.go derived.Budget.Requests = Target.Requests), 설치 상한 이하만 받는다.
시간 상한(runtime_limits.workflow.run_seconds)은 설치 전체 값 하나라 여기서 못 바꾼다.
값(토큰·소유 확인 값)은 출력하지 않는다.
사용: register_target_api.py <ui-plan.json> <requests>"""
import json
import os
import re
import subprocess
import sys
import time
import urllib.error
import urllib.request

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
import jindo_paths as jp  # noqa: E402
R = jp.STATE
BASE = "http://127.0.0.1:" + (os.environ.get("JINDO_PRODUCT_PORT") or os.environ.get("PRODUCT_PORT") or "48787")
# web/src/workbench/views/live/TargetApprovalPanel.tsx TARGET_READONLY_STATEMENT · TARGET_APPROVAL_HOURS (dev 2d17c151)
READONLY = "이 대상의 점검 권한이 있고, 승인 경로는 조회(GET · HEAD)해도 데이터가 바뀌지 않습니다"
HOURS = 4


def api(method, path, body=None, tok=None):
    req = urllib.request.Request(BASE + path, method=method, data=None if body is None else json.dumps(body).encode())
    req.add_header("Content-Type", "application/json")
    if tok:
        req.add_header("Authorization", "Bearer " + tok)
    try:
        with urllib.request.urlopen(req, timeout=120) as r:
            raw = r.read()
            return r.status, (json.loads(raw) if raw[:1] in b"{[" else {})
    except urllib.error.HTTPError as e:
        raw = e.read()
        try:
            return e.code, json.loads(raw)
        except ValueError:
            return e.code, {}


def main():
    plan = json.load(open(sys.argv[1], encoding="utf-8"))
    requests = int(sys.argv[2])
    url = plan["target_url"]
    origin = re.match(r"https?://[^/]+", url).group(0)
    path = re.sub(r"^https?://[^/]+", "", url) or "/"
    pw = re.search(r"관리자 비밀번호: (\S+)", open(f"{R}/private/login.txt", encoding="utf-8").read()).group(1)
    st, b = api("POST", "/api/auth/login", {"username": "ABC2LAB", "password": pw})
    pw = None
    if st != 200:
        print(json.dumps({"admin_login": st})); return 3
    tok = b["token"]
    reversible = bool(plan.get("reversible"))
    body = {"url": url, "path_prefixes": [path],
            "methods": ["GET", "HEAD", "POST", "PUT", "PATCH"] if reversible else ["GET", "HEAD"],
            "readonly_basis": READONLY, "requests": requests, "valid_hours": HOURS}
    if reversible:
        body["reversible_writes"] = True
    st, b = api("POST", "/api/product/targets", body, tok)
    t = (b or {}).get("target") or {}
    print(json.dumps({"register": st, "state": t.get("state"), "requests": t.get("requests"), "reason": (b or {}).get("reason")}, ensure_ascii=False))
    if st >= 300 or t.get("state") != "pending" or t.get("origin") != origin or t.get("requests") != requests:
        return 4
    out = subprocess.run([f"{jp.INSTALL}/dns.sh", t.get("challenge_name", ""), t.get("challenge_value", "")], capture_output=True, text=True, timeout=60)
    print(json.dumps({"dns_rc": out.returncode, "dns": out.stdout.strip()[-120:]}, ensure_ascii=False))
    if out.returncode != 0:
        return 5
    for i in range(6):  # 화면은 'TXT 레코드 확인'을 누른 뒤 8초 기다린다. DNS 반영이 늦으면 몇 번 더
        st, b = api("POST", f"/api/product/targets/{t['id']}/approve", {}, tok)
        a = (b or {}).get("target") or {}
        if st < 300 and a.get("state") == "approved":
            break
        time.sleep(5)
    print(json.dumps({"approve": st, "state": a.get("state"), "requests": a.get("requests"), "methods": a.get("methods"),
                      "reason": (b or {}).get("reason")}, ensure_ascii=False))
    return 0 if a.get("state") == "approved" and a.get("requests") == requests else 6


if __name__ == "__main__":
    sys.exit(main())
