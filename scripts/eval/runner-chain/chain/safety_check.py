#!/usr/bin/env python3
"""실제 회차 1회차 안전장치(2026-11-30 사용자): 모델이 시험 계정으로 직접 로그인했는지, 보내기 전 검사에 막힌 호출이 0인지.
로그인은 계정 결속(account_auth)에 authenticated가 있거나, 로그인 시도 기록에 보낸(sent) 시도가 succeeded면 했다고 본다.
사용: safety_check.py <summary.json>  — 둘 다 맞으면 0, 아니면 1(까닭을 한 줄로)"""
import json, sys
s = json.load(open(sys.argv[1]))
auth = s.get("account_auth_last") or {}
auth_ok = isinstance(auth, dict) and any(v == "authenticated" for v in auth.values())
per = (s.get("login_attempts") or {}).get("per_account") or {}
# 12/1 저녁 고침: 계정 이름표 없는 성공 로그인(등록 계정 아닌 아이디·아이디 못 읽음)은 시험 계정 로그인으로 세지 않는다
att_ok = any("|sent|succeeded|" in k for a, v in per.items() if a not in ("", "None", "?") for k in v)
# 12/7: model_request_denied에는 모델 예산 상한 거절(request·token·output·cost_limit)도 들어 있다. 그건 보내기 전 검사가 아니라
# 회차 상한에 닿은 것이라 따로 세고 멈추지 않는다(12/7 crAPI 체인이 request_limit 3건을 보내기 전 검사로 잘못 보고 멈춤).
# 키는 "구성요소|사유|보호값종류". 예산 사유가 아닌 것(보호 값 model_input_protected_value와 모르는 사유)은 지금처럼 멈춘다.
BUDGET = {"request_limit", "token_limit", "output_limit", "cost_limit"}
rows = s.get("model_request_denied") or {}
budget = sum(v for k, v in rows.items() if k.split("|")[1:2] and k.split("|")[1] in BUDGET)
denied = sum(rows.values()) - budget
print(json.dumps({"model_login": auth_ok or att_ok, "account_auth": auth, "login_attempt_succeeded": att_ok, "presend_denied": denied,
                  "model_budget_denied": budget}, ensure_ascii=False))
sys.exit(0 if (auth_ok or att_ok) and denied == 0 else 1)
