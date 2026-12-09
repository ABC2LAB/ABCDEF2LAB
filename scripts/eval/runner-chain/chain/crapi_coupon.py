#!/usr/bin/env python3
"""crAPI 쿠폰 시드 점검(민준 12/9): A 계정으로 로그인해 시드 쿠폰 하나로 validate-coupon을 보내 200인지 본다(쿠폰 저장소·시드가 살아 있는지).
없는 임의 코드 하나도 보내 상태만 기록한다 — 원본 crAPI는 없는 코드에 500으로 답한다(원래 동작, 판정에 안 씀).
대상 쪽 준비라 crapi-workshop 컨테이너 안 python으로 내부 서비스에 보낸다(회차 전 준비 구간만). 자격은 stdin으로 넘기고,
토큰·쿠폰 응답 내용은 출력하지 않는다(상태 코드와 '응답 코드가 보낸 시드와 같은지'만).
회차 기록 밖(민준 12/9 — 모델이 시드 코드를 알면 c12 결과가 오염된다): 회차 시작 전에, 제품(E²·탐색 경계·제품 API)을 거치지 않고
대상 내부 주소로 직접 보낸다. 그래서 E² 저널·Host 저널·llm_records·e2-observations에 안 남는다. 시드 코드는 출력·결과 파일에도
쓰지 않는다(시험이 봄). validate-coupon은 조회만 해서 대상 상태를 바꾸지 않는다(crAPI FindOne).
설정: config/crapi-coupon-check.json(JINDO_CRAPI_COUPON_CONFIG로 바꿈, 시험용). docker 명령은 JINDO_DOCKER(시험용).
사용: crapi_coupon.py <compose 프로젝트> <login.txt> <A 라벨>   종료: 0 시드 200 · 1 아님(멈춤)"""
import json
import os
import re
import shlex
import subprocess
import sys

LINE = re.compile(r"시험 계정 (\S+): 아이디 (\S+) / 비밀번호 (\S+)")
HERE = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
CONFIG = os.environ.get("JINDO_CRAPI_COUPON_CONFIG", os.path.join(HERE, "config", "crapi-coupon-check.json"))
DOCKER = shlex.split(os.environ.get("JINDO_DOCKER", "docker"))
TIMEOUT_SECONDS = 120
IN_CONTAINER = r'''
import json, secrets, sys, urllib.request, urllib.error
cfg = json.loads(sys.stdin.read())
def call(url, body, token=None):
    req = urllib.request.Request(url, method="POST", data=json.dumps(body).encode())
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
        return st, None
out = {}
st, b = call(cfg["identity_url"] + "/identity/api/auth/login", {"email": cfg["username"], "password": cfg["password"]})
out["login"] = st
tok = b.get("token") if isinstance(b, dict) else None
url = cfg["community_url"] + "/community/api/v2/coupon/validate-coupon"
if tok:
    st, b = call(url, {"coupon_code": cfg["seed_code"]}, tok)
    out["seed"] = {"status": st, "code_matches": isinstance(b, dict) and b.get("coupon_code") == cfg["seed_code"]}
    st, _ = call(url, {"coupon_code": "JINDO" + secrets.token_hex(6).upper()}, tok)
    out["random"] = {"status": st, "note": "원본 crAPI는 없는 코드에 500(원래 동작, 기록만)"}
print(json.dumps(out))
'''


def main() -> int:
    if len(sys.argv) != 4:
        print("사용: crapi_coupon.py <compose 프로젝트> <login.txt> <A 라벨>", file=sys.stderr)
        return 2
    project, login_txt, label = sys.argv[1:4]
    cfg = json.load(open(CONFIG, encoding="utf-8"))
    acct = None
    for line in open(login_txt, encoding="utf-8"):
        m = LINE.match(line.strip())
        if m and m.group(1) == label:
            acct = {"username": m.group(2), "password": m.group(3)}
    if acct is None:
        print(json.dumps({"error": "account_missing", "label": label}))
        return 1
    payload = {**acct, **{k: cfg[k] for k in ("seed_code", "identity_url", "community_url")}}
    try:
        done = subprocess.run(DOCKER + ["exec", "-i", f"{project}-crapi-workshop-1", "python3", "-c", IN_CONTAINER],
                              input=json.dumps(payload), capture_output=True, text=True, timeout=TIMEOUT_SECONDS)
    except subprocess.TimeoutExpired:
        print(json.dumps({"error": "exec_timeout"}))
        return 1
    payload = acct = None
    if done.returncode != 0 or not done.stdout.strip():
        print(json.dumps({"error": "exec_failed", "rc": done.returncode, "stderr_lines": len(done.stderr.splitlines())}))
        return 1
    try:
        res = json.loads(done.stdout.strip().splitlines()[-1])
    except ValueError:
        print(json.dumps({"error": "output_not_json"}))
        return 1
    seed = res.get("seed") or {}
    ok = seed.get("status") == 200 and seed.get("code_matches") is True  # 시드 요청은 로그인 토큰이 있을 때만 보낸다
    res["seed_ok"] = ok
    print(json.dumps(res, ensure_ascii=False))
    return 0 if ok else 1


if __name__ == "__main__":
    sys.exit(main())
