#!/usr/bin/env python3
"""요청별 관찰(e2-observations.jsonl)의 계정 판(request_account_ref)에 라벨을 붙인다.
제품은 계정 판 ↔ 라벨 대응표를 밖으로 주지 않는다. 그래서 제품의 계정별 현황(account-coverage, 라벨별 진단 요청 수)과
계정 판별 보낸 요청 수를 큰 순서로 맞춘다 — **추정**이고, 수가 뚜렷이 갈릴 때만 붙인다(같거나 순서가 뒤집힐 만큼 가까우면 ambiguous).
사용: account_ref_labels.py <회차 폴더> <account-coverage JSON>   출력: <회차 폴더>/account-ref-labels.json + 한 줄 요약"""
import collections
import json
import os
import sys

folder, coverage = sys.argv[1], sys.argv[2]
rows = [json.loads(line) for line in open(os.path.join(folder, "e2-observations.jsonl"), encoding="utf-8")]
by_ref = collections.Counter(r["account_ref"] for r in rows if r["account_ref"] and r["forward_attempted"] is not False)
body = json.load(open(coverage, encoding="utf-8")).get("body") or {}
by_label = {a["label"]: (a.get("diagnosis") or {}).get("requests", 0) for a in body.get("accounts") or []}
refs = by_ref.most_common()
labels = sorted(by_label.items(), key=lambda kv: -kv[1])
result = {"method": "count_order_inferred", "refs": [{"ref": r, "sent": n} for r, n in refs],
          "labels": [{"label": l, "diagnosis_requests": n} for l, n in labels], "mapping": {}, "state": "ambiguous"}
distinct = len(refs) == len(labels) and all(refs[i][1] != refs[i + 1][1] for i in range(len(refs) - 1)) \
    and all(labels[i][1] != labels[i + 1][1] for i in range(len(labels) - 1))
# 빠진 호출 몇 건으로 수가 조금 다를 수 있다. 같은 자리끼리 차이가 이웃 자리와의 간격보다 작을 때만 맞춘다.
if distinct and refs:
    ok = True
    for i, (ref, n) in enumerate(refs):
        gap = min([abs(n - refs[j][1]) for j in range(len(refs)) if j != i] or [n])
        if abs(n - labels[i][1]) * 2 >= max(gap, 1):
            ok = False
    if ok:
        result["mapping"] = {ref: labels[i][0] for i, (ref, _) in enumerate(refs)}
        result["state"] = "matched"
old = os.umask(0o077)
with open(os.path.join(folder, "account-ref-labels.json"), "w", encoding="utf-8") as f:
    json.dump(result, f, ensure_ascii=False, indent=1)
os.umask(old)
print(json.dumps({"state": result["state"], "mapping": {k[:12]: v for k, v in result["mapping"].items()},
                  "refs": [(r[:12], n) for r, n in refs], "labels": labels}, ensure_ascii=False))
