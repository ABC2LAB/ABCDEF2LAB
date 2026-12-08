#!/usr/bin/env python3
"""대상 승인 남은 시간 확인(12/4 감독·[기존]: 대상 승인 4시간 만료가 체인 중간에 걸리지 않게).
ui-plan의 대상 주소와 같은 origin의 approved 대상 중 가장 늦게 끝나는 승인의 남은 분을 내고, <필요 분>보다 적으면 종료 7.
값(토큰)은 출력하지 않는다. 사용: check_target_expiry.py <ui-plan.json> <필요 분>"""
import datetime, json, os, re, sys
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from register_target_api import api, R

plan = json.load(open(sys.argv[1], encoding="utf-8")); need = int(sys.argv[2])
origin = re.match(r"https?://[^/]+", plan["target_url"]).group(0)
pw = re.search(r"관리자 비밀번호: (\S+)", open(f"{R}/private/login.txt", encoding="utf-8").read()).group(1)
st, b = api("POST", "/api/auth/login", {"username": "ABC2LAB", "password": pw}); pw = None
if st != 200:
    print(json.dumps({"admin_login": st})); sys.exit(3)
st, b = api("GET", "/api/product/targets", None, b["token"])
items = b.get("targets") if isinstance(b, dict) else b
now = datetime.datetime.now(datetime.timezone.utc)
left = []
for t in items or []:
    if t.get("origin") == origin and t.get("state") == "approved" and t.get("expires_at"):
        e = datetime.datetime.fromisoformat(t["expires_at"][:26].rstrip("Z") + "+00:00")
        left.append(round((e - now).total_seconds() / 60, 1))
best = max(left) if left else None
print(json.dumps({"list_status": st, "origin_approved": len(left), "minutes_left": best, "need_minutes": need}))
sys.exit(0 if best is not None and best >= need else 7)
