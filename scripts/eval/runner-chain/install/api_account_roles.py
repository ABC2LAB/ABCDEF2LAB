#!/usr/bin/env python3
"""시험 계정 역할 진술(12/7): 계획의 계정을 모두 일반 회원(member)으로 진술한다(docs/contracts/multi-account-authorization.md §2).
E③ 후속 검토는 선언의 소유·교차 계정이 지금 자격 판에 member로 진술돼 있어야 연다(accounts_unconfirmed 대기). 진술은 그때
저장된 자격에 묶이므로 자격 등록(api_accounts_only.py) 뒤에 부른다. 연습 대상 시험 계정은 둘 다 일반 회원이다(관리자 아님).
값(아이디·비밀번호·토큰)은 출력하지 않는다. 사용: python3 -I api_account_roles.py <ui-plan.json>   종료: 0 다 진술됨 · 1 아님"""
import json
import os
import re
import sys
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import rh_ui  # noqa: E402
from map_evidence import api  # noqa: E402

ROLE = "member"
plan = json.load(open(sys.argv[1], encoding="utf-8"))
tok = rh_ui.admin_token(rh_ui.login_values())
origin = re.match(r"https?://[^/]+", plan["target_url"]).group(0)
base = f"/api/product/targets/{rh_ui.target_id(tok, origin)}"
results = []
for label in plan["accounts"]:
    st, body = api("PUT", f"{base}/accounts/{label}/role", {"role": ROLE}, token=tok)
    account = (body or {}).get("account") if isinstance(body, dict) else None
    role = (account or {}).get("role") if isinstance(account, dict) else None
    results.append({"label": label, "status": st, "role": role,
                    "error": (body or {}).get("error") if isinstance(body, dict) and st >= 400 else None})
print(json.dumps({"roles": results}, ensure_ascii=False))
sys.exit(0 if all(r["status"] < 300 for r in results) else 1)
