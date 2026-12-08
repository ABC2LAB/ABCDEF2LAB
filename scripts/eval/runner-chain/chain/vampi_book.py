#!/usr/bin/env python3
"""다음 실제 회차 이행점검용 VAmPI 준비(사용자 12/1 밤): A 계정이 고정 제목 책 하나를 만들고, A·B로 그 책을 읽어 상태 코드만 본다.
이행점검 조치는 책 BOLA(GET /books/v1/{book_title}) — vulnerable=1에서 B가 A의 책 200, vulnerable=0에서 404.
두 회차 경로가 같도록 제목은 고정이고, vulnerable을 바꿀 때 /createdb는 다시 돌리지 않는다(DB는 볼륨에 남김).
요청은 VAmPI 컨테이너 안에서 보낸다(docker exec, 대상 쪽 준비). 자격은 stdin으로 넘기고, 책 비밀 내용은 컨테이너 안에서 만들며 출력하지 않는다.
출력: 상태 코드와 고정 제목뿐. 사용:
  vampi_book.py create <컨테이너> <login.txt> <A 라벨> <B 라벨>   — A 로그인·책 만들기(이미 있으면 그대로)·A·B 읽기
  vampi_book.py check  <컨테이너> <login.txt> <A 라벨> <B 라벨>   — A·B 읽기만"""
import json
import re
import subprocess
import sys

BOOK_TITLE = "jindo-followup-book-a"
LINE = re.compile(r"시험 계정 (\S+): 아이디 (\S+) / 비밀번호 (\S+)")
IN_CONTAINER = r'''
import json, secrets, sys, urllib.request, urllib.error
cfg = json.loads(sys.stdin.read())
base = "http://127.0.0.1:5000"
def call(method, path, body=None, token=None):
    req = urllib.request.Request(base + path, method=method, data=None if body is None else json.dumps(body).encode())
    req.add_header("Content-Type", "application/json")
    if token:
        req.add_header("Authorization", "Bearer " + token)
    try:
        with urllib.request.urlopen(req, timeout=10) as r:
            return r.status, json.loads(r.read() or b"{}")
    except urllib.error.HTTPError as e:
        try:
            return e.code, json.loads(e.read() or b"{}")
        except ValueError:
            return e.code, {}
out = {}
tok = {}
for k in ("a", "b"):
    st, b = call("POST", "/users/v1/login", {"username": cfg[k]["username"], "password": cfg[k]["password"]})
    out["login_" + k] = st
    tok[k] = b.get("auth_token") if isinstance(b, dict) else None
if cfg["mode"] == "create" and tok["a"]:
    st, _ = call("GET", "/books/v1/" + cfg["title"], token=tok["a"])
    if st == 200:
        out["create"] = "exists"
    else:
        st, _ = call("POST", "/books/v1", {"book_title": cfg["title"], "secret": secrets.token_urlsafe(16)}, token=tok["a"])
        out["create"] = st
for k in ("a", "b"):
    if tok[k]:
        st, b = call("GET", "/books/v1/" + cfg["title"], token=tok[k])
        out["read_as_" + k] = st
        out["read_as_" + k + "_title_match"] = isinstance(b, dict) and b.get("book_title") == cfg["title"]
print(json.dumps(out))
'''


def main():
    mode, container, login_txt, label_a, label_b = sys.argv[1:6]
    accts = {}
    for line in open(login_txt, encoding="utf-8"):
        m = LINE.match(line.strip())
        if m:
            accts[m.group(1)] = {"username": m.group(2), "password": m.group(3)}
    if label_a not in accts or label_b not in accts:
        raise SystemExit("accounts_missing")
    cfg = {"mode": mode, "title": BOOK_TITLE, "a": accts[label_a], "b": accts[label_b]}
    done = subprocess.run(["docker", "exec", "-i", container, "python", "-c", IN_CONTAINER], input=json.dumps(cfg),
                          capture_output=True, text=True, timeout=90)
    cfg = None
    if done.returncode != 0:
        print(json.dumps({"error": "exec_failed", "rc": done.returncode, "stderr_lines": len(done.stderr.splitlines())}))
        return 1
    res = json.loads(done.stdout.strip().splitlines()[-1])
    res["title"] = BOOK_TITLE
    print(json.dumps(res))
    ok_create = mode != "create" or res.get("create") in (200, "exists")
    return 0 if ok_create and res.get("login_a") == 200 and res.get("read_as_a") == 200 and res.get("read_as_a_title_match") else 1


if __name__ == "__main__":
    sys.exit(main())
