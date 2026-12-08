#!/usr/bin/env python3
"""crAPI 주문 준비(사용자 12/8): 두 시험 계정이 각각 주문을 하나씩 갖게 한다(이미 있으면 만들지 않는다).
주문 종류(GET /workshop/api/shop/orders/{id})를 선언했을 때 모델이 볼 주문 ID가 양쪽 계정에 있어야 소유·교차 방향을 다 볼 수 있다.
대상 쪽 준비라 crapi-workshop 컨테이너 안 python으로 내부 서비스(identity·workshop)에 보낸다(회차 전 준비 구간만).
상품은 상품 목록의 첫 번째를 쓴다(상품 번호를 대본에 박지 않는다). 자격은 stdin으로 넘기고, 토큰·주문 내용 같은 값은 출력하지 않는다.
출력: 계정별 상태 코드·주문 개수·만들었는지 여부, 내 주문을 내가 읽은 상태 코드. 종료 코드 0은 두 계정 모두 주문 1개 이상.
사용: crapi_order.py <compose 프로젝트> <login.txt> <A 라벨> <B 라벨>"""
import json
import re
import subprocess
import sys

LINE = re.compile(r"시험 계정 (\S+): 아이디 (\S+) / 비밀번호 (\S+)")
IN_CONTAINER = r'''
import json, sys, urllib.request, urllib.error
cfg = json.loads(sys.stdin.read())
ID = "http://crapi-identity:8080"; WS = "http://127.0.0.1:8000"
def call(method, url, body=None, token=None):
    req = urllib.request.Request(url, method=method, data=None if body is None else json.dumps(body).encode())
    req.add_header("Content-Type", "application/json")
    if token:
        req.add_header("Authorization", "Bearer " + token)
    try:
        with urllib.request.urlopen(req, timeout=20) as r:
            raw = r.read(); st = r.status
    except urllib.error.HTTPError as e:
        raw = e.read(); st = e.code
    except Exception as e:
        return 0, {"_error": type(e).__name__}
    try:
        return st, json.loads(raw or b"{}")
    except ValueError:
        return st, {}
def orders(token):
    st, b = call("GET", WS + "/workshop/api/shop/orders/all", token=token)
    items = b.get("orders") if isinstance(b, dict) else None
    return st, items if isinstance(items, list) else []
out = {}
for k in ("a", "b"):
    row = {}
    st, b = call("POST", ID + "/identity/api/auth/login", {"email": cfg[k]["username"], "password": cfg[k]["password"]})
    row["login"] = st
    token = b.get("token") if isinstance(b, dict) else None
    st, items = orders(token)
    row["orders_before"] = {"status": st, "count": len(items)}
    row["created"] = False
    if st == 200 and not items:
        st, p = call("GET", WS + "/workshop/api/shop/products", token=token)
        products = p.get("products") if isinstance(p, dict) else None
        row["products"] = {"status": st, "count": len(products) if isinstance(products, list) else None}
        first = products[0].get("id") if isinstance(products, list) and products and isinstance(products[0], dict) else None
        if first is not None:
            st, made = call("POST", WS + "/workshop/api/shop/orders", {"product_id": first, "quantity": 1}, token)
            row["create"] = {"status": st, "has_id": isinstance(made, dict) and made.get("id") is not None}
            row["created"] = st == 200
        st, items = orders(token)
    row["orders_after"] = {"status": st, "count": len(items)}
    oid = items[0].get("id") if items and isinstance(items[0], dict) else None
    if oid is not None:
        row["read_own"] = call("GET", WS + "/workshop/api/shop/orders/%s" % oid, token=token)[0]
    out[k] = row
print(json.dumps(out))
'''


def main():
    project, login_txt, label_a, label_b = sys.argv[1:5]
    text = open(login_txt, encoding="utf-8").read()
    accts = {m.group(1): {"username": m.group(2), "password": m.group(3)} for m in LINE.finditer(text)}
    text = None
    if label_a not in accts or label_b not in accts:
        raise SystemExit("accounts_missing")
    done = subprocess.run(["docker", "exec", "-i", f"{project}-crapi-workshop-1", "python3", "-c", IN_CONTAINER],
                          input=json.dumps({"a": accts[label_a], "b": accts[label_b]}), capture_output=True, text=True, timeout=120)
    accts = None
    if done.returncode != 0 or not done.stdout.strip():
        print(json.dumps({"error": "exec_failed", "rc": done.returncode, "stderr_tail": done.stderr[-200:]}))
        return 2
    out = json.loads(done.stdout.strip().splitlines()[-1])
    ok = all(out[k].get("orders_after", {}).get("count", 0) >= 1 and out[k].get("read_own") == 200 for k in ("a", "b"))
    print(json.dumps({label_a: out["a"], label_b: out["b"], "both_have_order": ok}, ensure_ascii=False))
    return 0 if ok else 1


if __name__ == "__main__":
    sys.exit(main())
