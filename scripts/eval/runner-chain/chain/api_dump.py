#!/usr/bin/env python3
"""회차 하나의 제품 API 응답을 회차 폴더에 0600으로 남기고 건수·고정 코드만 출력한다(12/1 오후 사용자 보고 항목).
남기는 것: 초안 상태·흐름·diagnosis-run·진단 후보·E③ 판정 목록(product-verdicts)·e2-flow·e2-flow 요청 전체·보고서 review-json.
파일에는 대상 응답이 들어 있을 수 있어 내부 기록(0600, 레포 밖)으로만 둔다. 출력은 건수와 짧은 코드 값뿐이다.
사용: venv python -I api_dump.py <task> <draft> <회차 폴더>"""
import collections
import json
import os
import re
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.dirname(os.path.abspath(__file__))), "install"))
import rh_ui  # noqa: E402
import urllib.error  # noqa: E402
import urllib.request  # noqa: E402
from map_evidence import BASE  # noqa: E402


def api(method, path, token=None):
    req = urllib.request.Request(BASE + path, method=method)
    if token:
        req.add_header("Authorization", "Bearer " + token)
    try:
        with urllib.request.urlopen(req, timeout=60) as r:
            raw = r.read()
            return r.status, (json.loads(raw) if raw[:1] in b"{[" else {})
    except urllib.error.HTTPError as e:
        raw = e.read()
        try:
            return e.code, json.loads(raw)
        except ValueError:
            return e.code, {}
    except (urllib.error.URLError, TimeoutError, OSError):
        return 0, {}

TASK, DRAFT, OUT = sys.argv[1], sys.argv[2], sys.argv[3]
CODE = re.compile(r"^[A-Za-z0-9_.:-]{1,48}$")
KEYS = ("state", "status", "outcome", "verdict", "oracle_value", "record_status", "kind", "vuln_class", "severity",
        "result", "stage", "account_label", "account", "account_ref", "assessment", "decision")


def save(name, status, body):
    fd = os.open(os.path.join(OUT, f"api-{name}.json"), os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(fd, "w", encoding="utf-8") as f:
        json.dump({"status": status, "body": body}, f, ensure_ascii=False)


def code(v):
    if isinstance(v, bool) or v is None or isinstance(v, (int, float)):
        return str(v)
    if isinstance(v, str):
        return v if CODE.match(v) else "(글)"
    return type(v).__name__


def lists(body, prefix=""):
    """dict 안(두 단계까지)의 dict 목록마다 길이와 KEYS 값 분포."""
    out = {}
    if isinstance(body, list) and body and all(isinstance(x, dict) for x in body):
        c = collections.Counter()
        for x in body:
            for k in KEYS:
                if k in x and not isinstance(x[k], (dict, list)):
                    c[f"{k}={code(x[k])}"] += 1
        out[prefix or "."] = {"n": len(body), "values": dict(c.most_common(30))}
    elif isinstance(body, dict) and prefix.count(".") < 2:
        for k, v in body.items():
            if isinstance(v, (dict, list)):
                out.update(lists(v, f"{prefix}.{k}" if prefix else k))
    return out


t = rh_ui.admin_token(rh_ui.login_values())
summary = {}
for name, path in (("draft-status", f"/api/diagnoses/v2/drafts/{DRAFT}/status"),
                   ("workflow", f"/api/product/workflows/{DRAFT}"),
                   ("diagnosis-run", f"/api/tasks/{TASK}/diagnosis-run"),
                   ("diagnostic-candidates", f"/api/tasks/{TASK}/diagnostic-candidates"),
                   ("product-verdicts", f"/api/tasks/{TASK}/product-verdicts"),
                   ("e2-flow", f"/api/tasks/{TASK}/e2-flow"),
                   ("report-review", f"/api/report/diagnostic?task={TASK}&audience=internal&format=review-json")):
    st, b = api("GET", path, token=t)
    save(name, st, b)
    summary[name] = {"status": st, "lists": lists(b) if st == 200 else None,
                     "error": code(b.get("error")) if isinstance(b, dict) and b.get("error") else None}
# 확정 목록: 확정 단계 상태와 판정 값
st, b = 0, {}
try:
    b = json.load(open(os.path.join(OUT, "api-product-verdicts.json")))["body"]
except (OSError, ValueError, KeyError):
    pass
if isinstance(b, dict):
    conf = b.get("confirmation") or {}
    summary["e3"] = {"confirmation_status": code(conf.get("status")), "confirmation_reason": code(conf.get("reason")),
                     "items": len(b.get("items") or []),
                     "oracle_value": dict(collections.Counter(code(i.get("oracle_value")) for i in b.get("items") or [])),
                     "record_status": dict(collections.Counter(code(i.get("record_status")) for i in b.get("items") or [])),
                     # 사용자 12/1 밤: 보고에 VAmPI 1회차 E③ 결과(확정·의심·판단불가와 사유)를 먼저. 항목마다 종류·판정·사유 코드만(값 없음).
                     "by_item": [{"resource_type": code(i.get("resource_type")), "oracle_value": code(i.get("oracle_value")),
                                  "record_status": code(i.get("record_status")),
                                  "oracle_reason_codes": [code(x) for x in i.get("oracle_reason_codes") or []][:8],
                                  "product_reason_codes": [code(x) for x in i.get("product_reason_codes") or []][:8]}
                                 for i in (b.get("items") or [])[:32]]}
# diagnosis-run 검증 요약
try:
    dr = json.load(open(os.path.join(OUT, "api-diagnosis-run.json")))["body"]
    ver = (dr or {}).get("verification") or {}
    res = (dr or {}).get("result") or {}
    summary["diagnosis_run"] = {"execution": code((dr or {}).get("execution")), "outcome": code(res.get("outcome")),
                                "closing_reason": code(res.get("closing_reason")),
                                "non_idor_confirmed": ver.get("non_idor_confirmed"), "non_idor_negative": ver.get("non_idor_negative"),
                                "verification_pending": ver.get("verification_pending"),
                                "assessed_candidates": len(ver.get("candidates") or [])}
except (OSError, ValueError, KeyError, AttributeError):
    summary["diagnosis_run"] = "unreadable"
# e2-flow 요청 전체(진단·로그인·확정 요청이 어느 계정으로 나갔는지 칸이 있으면 센다)
rows, cursor, pages = [], None, 0
while pages < 500:
    st, b = api("GET", f"/api/tasks/{TASK}/e2-flow/requests?limit=50" + (f"&cursor={cursor}" if cursor is not None else ""), token=t)
    pages += 1
    if st != 200 or not isinstance(b, dict):
        break
    rows += b.get("rows") or []
    cursor = b.get("next_cursor")
    if cursor is None:
        break
save("e2-flow-requests", st, rows)
acct_keys = sorted({k for r in rows if isinstance(r, dict) for k in r if "account" in k})
by = collections.Counter()
for r in rows:
    if isinstance(r, dict):
        by["|".join([code(r.get("kind"))] + [f"{k}={code(r.get(k))}" for k in acct_keys])] += 1
summary["e2_flow_requests"] = {"rows": len(rows), "account_keys": acct_keys, "by_kind_account": dict(by.most_common(30))}
print(json.dumps(summary, ensure_ascii=False))
