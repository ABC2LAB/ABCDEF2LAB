#!/usr/bin/env python3
"""#871 제품 접근통제 지도 실측 근거(계약 product-access-map §4 수용): 점검(task)마다 지도 API와 제품 판정 목록을 읽어
건수·칸 상태를 요약하고, 지도 칸과 판정 목록을 대조한다. 값(판정 ID 말고 요청·자격·표식)은 옮기지 않는다.

사용: map_evidence.py <task_id> [<task_id> ...]   (task_id를 모르면 인자 없이: 지금 보이는 실행 목록의 task_id를 모두)
결과: e2e/map-<task>.json + 화면에 요약.
"""
import json
import os
import re
import sys
import urllib.error
import urllib.request
from collections import Counter
from pathlib import Path

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
import jindo_paths as jp  # noqa: E402
R = Path(jp.STATE)
OUT = R / "map-evidence"
BASE = "http://127.0.0.1:" + (os.environ.get("JINDO_PRODUCT_PORT") or os.environ.get("PRODUCT_PORT") or "48787")


def api(method, path, body=None, token=None):
    req = urllib.request.Request(BASE + path, method=method, data=None if body is None else json.dumps(body).encode())
    req.add_header("Content-Type", "application/json")
    if token:
        req.add_header("Authorization", "Bearer " + token)
    try:
        with urllib.request.urlopen(req, timeout=30) as r:
            raw = r.read()
            return r.status, (json.loads(raw) if raw and raw[:1] in b"{[" else {})
    except urllib.error.HTTPError as e:
        raw = e.read()
        try:
            return e.code, json.loads(raw)
        except ValueError:
            return e.code, {}


def token():
    cache = R / "private" / "map-token"
    if cache.exists():
        t = cache.read_text().strip()
        if api("GET", "/api/diagnoses/v2/runs", token=t)[0] == 200:
            return t
    password = re.search(r"관리자 비밀번호: (\S+)", (R / "private/login.txt").read_text(encoding="utf-8")).group(1)
    st, body = api("POST", "/api/auth/login", {"username": "ABC2LAB", "password": password})
    if st != 200:
        raise SystemExit(f"로그인 {st}")
    cache.write_text(body["token"])
    cache.chmod(0o600)
    return body["token"]


def summarize(task: str, t: str) -> dict:
    ms, m = api("GET", f"/api/tasks/{task}/product-access-map", token=t)
    vs, v = api("GET", f"/api/tasks/{task}/product-verdicts", token=t)
    out = {"task": task, "map_status": ms, "map_error": m.get("error") if ms != 200 else None, "verdicts_status": vs}
    if ms == 200:
        cells = m.get("cells") or []
        out.update({
            "format": m.get("format"), "confirmation": m.get("confirmation"), "hidden_records": m.get("hidden_records"),
            "principals": [p.get("role") for p in m.get("principals") or []],
            "resources": [(r.get("resource_type"), r.get("sharing"), r.get("confirmable")) for r in m.get("resources") or []],
            "cells_total": len(cells),
            "cells_by_state": dict(Counter(c.get("state") for c in cells)),
            "cells": [{"type": c.get("resource_type"), "role": "owner" if (m.get("principals") or [{}])[0].get("label") == c.get("principal") else "cross",
                       "state": c.get("state"), "na_basis": c.get("na_basis"), "verdict_id": c.get("verdict_id"),
                       "oracle_value": c.get("oracle_value"), "projection_error": c.get("projection_error"),
                       "seal": (c.get("evidence_seal") or {}).get("status")} for c in cells],
        })
    if vs == 200:
        items = v.get("verdicts") or v.get("items") or []
        out["verdicts_total"] = len(items)
        out["verdicts"] = [{"id": str(i.get("verdict_id") or i.get("id")), "type": i.get("resource_type"), "oracle_value": i.get("oracle_value"),
                            "record_status": i.get("record_status")} for i in items]
        # 대조: 지도 칸의 판정 ID·값이 목록과 같은지
        by_id = {x["id"]: x for x in out["verdicts"]}
        mism = []
        for c in out.get("cells", []):
            if c["verdict_id"]:
                x = by_id.get(str(c["verdict_id"]))
                if not x or x["oracle_value"] != c["oracle_value"] or x["type"] != c["type"]:
                    mism.append(c["verdict_id"])
        out["map_vs_list_mismatch"] = mism
        out["list_verdicts_not_on_map"] = sorted(set(by_id) - {str(c["verdict_id"]) for c in out.get("cells", []) if c["verdict_id"]})
    OUT.mkdir(mode=0o700, exist_ok=True)
    (OUT / f"map-{task}.json").write_text(json.dumps(out, ensure_ascii=False, indent=1), encoding="utf-8")
    return out


def main() -> int:
    t = token()
    tasks = sys.argv[1:]
    if not tasks:
        st, body = api("GET", "/api/diagnoses/v2/runs", token=t)
        tasks = [r["task_id"] for r in (body.get("page") or {}).get("runs", []) if r.get("task_id")]
    for task in tasks:
        s = summarize(task, t)
        print(json.dumps({k: s.get(k) for k in ("task", "map_status", "map_error", "confirmation", "hidden_records", "resources", "cells_total",
                                                 "cells_by_state", "verdicts_total", "map_vs_list_mismatch", "list_verdicts_not_on_map")}, ensure_ascii=False))
    return 0


if __name__ == "__main__":
    sys.exit(main())
