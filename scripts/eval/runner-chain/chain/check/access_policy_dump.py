#!/usr/bin/env python3
"""끝난 작업의 후보마다 정책 조회(access-policy)를 읽어, 후보가 선언의 어느 조회 틀에 묶였는지와 준비 여부를 표로 낸다.
제품 API GET만 쓴다(대상에는 아무것도 안 보냄, 컨테이너 명령 없음). 원래 응답은 <폴더>/access-policy-<후보>.json(0600)에 두고,
화면에는 경로 원문(객체 ID가 들어 있다) 대신 조회 틀·메서드·상태만 낸다.
사용: LOGIN_TXT=<login.txt> access_policy_dump.py <작업> <폴더>"""
import collections
import json
import os
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), ".."))
from followup_run import api, keep, token  # noqa: E402
from select_candidates import candidate_ids  # noqa: E402

task, folder = sys.argv[1], sys.argv[2]
os.makedirs(folder, mode=0o700, exist_ok=True)
tok = token()
st, body = api("GET", f"/api/report/diagnostic/remediation?task={task}&audience=internal", tok=tok)
if st != 200:
    print(json.dumps({"list_status": st}))
    sys.exit(1)
ids = candidate_ids((body or {}).get("entries"))
by_template, by_status, rows = collections.Counter(), collections.Counter(), []
for cid in ids:
    pst, p = api("GET", f"/api/tasks/{task}/candidates/{cid}/access-policy", tok=tok)
    keep(folder, f"access-policy-{cid}.json", {"status": pst, "body": p})
    p = p if isinstance(p, dict) else {}
    obs, pol = p.get("observation") or {}, p.get("policy") or {}
    row = {"id": cid, "http": pst, "status": p.get("status"), "kind": p.get("kind"), "ready": p.get("verification_ready") is True,
           "missing": p.get("missing") or [], "method": obs.get("method"), "template": obs.get("template"),
           "auth": obs.get("auth_context"), "role": obs.get("account_role"), "code": obs.get("status_code"),
           "policy_choice": pol.get("choice"), "policy_read_only": pol.get("read_only"), "policy_reused": p.get("reused"),
           "stated_by": pol.get("stated_by")}
    rows.append(row)
    by_status[str(row["status"])] += 1
    if row["template"]:
        by_template[(row["method"], row["template"], "ready" if row["ready"] else "not_ready")] += 1
    print(json.dumps(row, ensure_ascii=False))
print(json.dumps({"summary": {"candidates": len(ids), "ready": sum(1 for r in rows if r["ready"]),
                              "by_status": dict(by_status),
                              "bound_templates": [{"method": m, "template": t, "state": s, "n": n} for (m, t, s), n in sorted(by_template.items(), key=str)]}},
                 ensure_ascii=False))
