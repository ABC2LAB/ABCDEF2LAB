#!/usr/bin/env python3
"""체인 비용 상한(사용자 12/2 새벽): 이번 체인의 회차들 제품 기록 모델 비용 합(초안 상태 model_usage.cost_usd_micros)이 상한을 넘으면 1.
값(토큰·자격)은 내지 않는다. 출력: 회차별 비용·합·상한 JSON 한 줄.
사용: cost_check.py <multi 폴더> [상한 USD, 기본 8]"""
import glob
import json
import os
import re
import sys
import urllib.error
import urllib.request

S = sys.argv[1]
CAP = float(sys.argv[2]) if len(sys.argv) > 2 else 8.0
BASE = "http://127.0.0.1:" + (os.environ.get("JINDO_PRODUCT_PORT") or os.environ.get("PRODUCT_PORT") or "48787")
sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
import jindo_paths as jp  # noqa: E402
LOGIN = jp.LOGIN_TXT


def api(method, path, body=None, tok=None):
    req = urllib.request.Request(BASE + path, method=method, data=None if body is None else json.dumps(body).encode())
    req.add_header("Content-Type", "application/json")
    if tok:
        req.add_header("Authorization", "Bearer " + tok)
    try:
        with urllib.request.urlopen(req, timeout=30) as r:
            return r.status, json.loads(r.read() or b"{}")
    except (urllib.error.URLError, ValueError) as e:
        return getattr(e, "code", 0), {}


admin = re.search(r"관리자 비밀번호: (\S+)", open(LOGIN, encoding="utf-8").read()).group(1)
st, b = api("POST", "/api/auth/login", {"username": "ABC2LAB", "password": admin})
admin = None
tok = b.get("token") if st == 200 else None
rows, total, unknown = [], 0, []
for d in sorted(glob.glob(f"{S}/run[0-9]*-*")):
    p = f"{d}/draft.id"
    draft = open(p).read().strip() if os.path.exists(p) else ""
    if not draft:
        continue
    st, s = api("GET", f"/api/diagnoses/v2/drafts/{draft}/status", tok=tok)
    micros = ((s.get("draft") or {}).get("model_usage") or {}).get("cost_usd_micros")
    if micros is None:
        unknown.append(os.path.basename(d))
    total += micros or 0
    rows.append({"run": os.path.basename(d), "status": st, "cost_usd": None if micros is None else round(micros / 1e6, 4)})
out = {"runs": rows, "total_usd": round(total / 1e6, 4), "cap_usd": CAP, "unknown_runs": unknown, "over_cap": total / 1e6 > CAP}
print(json.dumps(out, ensure_ascii=False))
# 비용을 못 읽은 회차가 있으면 상한을 지켰는지 알 수 없으므로 멈춘다(2)
sys.exit(1 if out["over_cap"] else (2 if unknown else 0))
