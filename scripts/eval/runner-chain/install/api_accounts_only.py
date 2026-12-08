#!/usr/bin/env python3
"""실제 회차 준비(2026-11-30 사용자): 대상에 시험 계정 둘을 아이디·비밀번호만으로 등록하고 로그인 방식(9칸)은 넣지 않는다.
api_accounts.py 사본에서 PUT …/login을 뺐다. 마지막에 GET …/login을 읽어 비어 있는지(9칸 없음)를 확인한다 — 남아 있으면 E③가 9칸으로
몰래 로그인한다. 계정 분류 폐지(11/26) 뒤라 mark-test도 부르지 않는다. 값(아이디·비밀번호·토큰)은 출력하지 않는다.
사용: python3 -I api_accounts_only.py <ui-plan.json> [check-only]"""
import json
import os
import re
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import rh_ui  # noqa: E402
from map_evidence import api  # noqa: E402

plan = json.load(open(sys.argv[1], encoding="utf-8"))
check_only = len(sys.argv) > 2 and sys.argv[2] == "check-only"
values = rh_ui.login_values()
tok = rh_ui.admin_token(values)
origin = re.match(r"https?://[^/]+", plan["target_url"]).group(0)
tid = rh_ui.target_id(tok, origin)
base = f"/api/product/targets/{tid}"
if not check_only:
    for label in plan["accounts"]:
        acct = values["accounts"][label]
        if acct["username"] != acct["username"].strip():
            raise SystemExit("username_has_whitespace")
        s1, _ = api("POST", base + "/accounts", {"label": label}, token=tok)
        s3, r3 = api("PUT", f"{base}/accounts/{label}/credential", {"username": acct["username"], "password": acct["password"]}, token=tok)
        ok = isinstance(r3, dict) and isinstance(r3.get("account"), dict) and r3["account"].get("credential_configured") is True
        print(json.dumps({"label": label, "register": s1, "credential": s3, "credential_configured": ok}))
st, b = api("GET", base + "/accounts", token=tok)
accounts = [{k: a.get(k) for k in ("label", "credential_configured", "login_method")} for a in ((b or {}).get("accounts") or [])]
print(json.dumps({"accounts_status": st, "accounts": accounts}, ensure_ascii=False))
# 9칸(대상 로그인 방식)이 비어 있는지: 응답 코드와 칸 이름·비어 있음만 남긴다(값 없음)
st, b = api("GET", base + "/login", token=tok)
fields = sorted(b.keys()) if isinstance(b, dict) else type(b).__name__
login = (b or {}).get("login") if isinstance(b, dict) else None
empty = st == 404 or not b or login in (None, {}, "") or (isinstance(b, dict) and not any(b.get(k) for k in ("path", "method", "format")) and not login)
print(json.dumps({"login_get_status": st, "login_fields": fields, "login_empty": bool(empty)}, ensure_ascii=False))
