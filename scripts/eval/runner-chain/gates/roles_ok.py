#!/usr/bin/env python3
"""시험 계정 역할 진술 결과 검사(닫힌 쪽 실패). api_account_roles.py가 종료 0이고, 계획(ui-plan)의 계정 하나하나에 대해
2xx 응답과 실제 저장된 역할 member가 있을 때만 통과한다. 종료 코드가 0이 아니거나(시간 초과 124·예외 포함) 출력이 비었거나
JSON이 아니거나, 계정이 빠졌거나 3xx·4xx·5xx이거나 역할이 member가 아니면 멈춘다. 값(아이디·비밀번호)은 다루지 않는다.
사용: roles_ok.py <api_account_roles.py 출력 파일> <ui-plan.json> <api_account_roles.py 종료 코드>   종료: 0 통과 · 3 멈춤"""
import json
import sys

out_file, plan_file, rc = sys.argv[1], sys.argv[2], sys.argv[3]
ROLE = "member"


def stop(reason, **extra):
    print(json.dumps({"roles_ok": False, "reason": reason, **extra}, ensure_ascii=False))
    sys.exit(3)


if rc != "0":
    stop(f"roles_script_rc_{rc or 'missing'}")
try:
    want = json.load(open(plan_file, encoding="utf-8"))["accounts"]
except (OSError, ValueError, KeyError) as exc:
    stop(f"plan_unreadable_{type(exc).__name__}")
if not isinstance(want, list) or not want or not all(isinstance(x, str) for x in want):
    stop("plan_accounts_invalid")
try:
    lines = [l for l in open(out_file, encoding="utf-8").read().splitlines() if l.strip()]
except OSError:
    stop("roles_output_missing")
if not lines:
    stop("roles_output_empty")
try:
    data = json.loads(lines[-1])
except ValueError:
    stop("roles_output_not_json")
rows = data.get("roles") if isinstance(data, dict) else None
if not isinstance(rows, list):
    stop("roles_output_no_roles")
by_label = {}
for row in rows:
    if isinstance(row, dict) and isinstance(row.get("label"), str):
        by_label.setdefault(row["label"], row)
bad = []
for label in want:
    row = by_label.get(label)
    if row is None:
        bad.append({"label": label, "why": "missing"})
        continue
    status = row.get("status")
    if not isinstance(status, int) or isinstance(status, bool) or not 200 <= status < 300:
        bad.append({"label": label, "why": f"status_{status}"})
    elif row.get("role") != ROLE:
        bad.append({"label": label, "why": f"role_{row.get('role')}"})
if bad:
    stop("roles_not_member", accounts=bad)
print(json.dumps({"roles_ok": True, "accounts": want}, ensure_ascii=False))
