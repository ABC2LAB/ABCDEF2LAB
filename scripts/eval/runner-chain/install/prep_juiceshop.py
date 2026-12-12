#!/usr/bin/env python3
"""리허설 준비 Juice Shop 판(up.sh가 REHEARSAL_TARGET=juiceshop이거나 multi + JINDO_MULTI_JUICESHOP=1일 때 부름, 감독 D-62·D-64):
모델 키를 제품에 넣고, Juice Shop에 시험 계정 둘(juiceshop_a·juiceshop_b)을 가입 API로 만들어 확인한 뒤 private/login.txt(0600)에 적는다.
  - 자격은 $JINDO_SECRETS/juiceshop-accounts.json(0600, jindo_paths.juiceshop_accounts) — 없으면 처음에 만든다. 원본(B)의 계정이 든
    파생 이미지(b/target_images.py juiceshop)도 같은 파일로 굽는다.
  - Juice Shop은 시작마다 DB를 새로 채운다 → 가입 계정은 리셋마다 사라진다. 그래서 설치·리셋(install/reset-juiceshop.sh)마다 다시 가입한다.
  - 가입은 화면 가입과 같은 두 요청(POST /api/Users → POST /api/SecurityAnswers), 확인은 install/juiceshop_js.py(로그인 → 비밀번호,
    신원 경로 email·토큰 email → 이메일, 토큰 역할 → customer). B와 같은 대본으로 확인한다(감독 D-64: O·B 계정이 같은 이메일·역할·비밀번호).
  - 요청은 대상 망 안의 juiceshop 컨테이너에서 node로 127.0.0.1:3000에 보낸다(distroless라 셸·curl 없음). 자격은 표준 입력으로만.
    출력은 상태 코드·참거짓뿐이다(회차 전 준비라 컨테이너 명령 허용 구간).
사용: prep_juiceshop.py                 (설치 때: 모델 키 + 계정 + login.txt)
      prep_juiceshop.py --accounts-only (리셋 뒤: 계정 가입·확인만, login.txt·모델 키 안 건드림)"""
import json
import os
import subprocess
import sys
import urllib.error
import urllib.request

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import jindo_paths as jp  # noqa: E402
import juiceshop_js as js  # noqa: E402

PRIV = jp.PRIV
CONTAINER = f"{jp.PROJECT}-juiceshop-1"
WAIT_SECONDS = int(os.environ.get("JUICESHOP_READY_SECONDS", "240"))  # 시작 때 DB를 채우느라 수십 초 걸린다


def call(method, path, body=None, token=None, expect=(200,)):
    req = urllib.request.Request("http://127.0.0.1:" + os.environ["PRODUCT_PORT"] + path,
                                 data=None if body is None else json.dumps(body).encode(), method=method)
    req.add_header("Content-Type", "application/json")
    if token:
        req.add_header("Authorization", "Bearer " + token)
    try:
        with urllib.request.urlopen(req, timeout=60) as r:
            status, raw = r.status, r.read()
    except urllib.error.HTTPError as e:
        status, raw = e.code, e.read()
    if status not in expect:
        print(json.dumps({"step": "error", "path": path.split("?")[0], "status": status}))
        sys.exit(1)
    return json.loads(raw) if raw else {}


def register(accounts: dict) -> dict:
    """컨테이너 안 node로 가입·확인. 자격은 표준 입력으로만. 결과는 상태 코드·참거짓."""
    done = subprocess.run(["docker", "exec", "-i", CONTAINER, js.NODE, "-e", js.SCRIPT],
                          input=json.dumps({"wait_seconds": WAIT_SECONDS, "register": True, "role": js.EXPECTED_ROLE, "accounts": accounts}),
                          capture_output=True, text=True, timeout=WAIT_SECONDS + 120)
    return js.last_json(done.stdout) or {"ready": None, "exec_rc": done.returncode}


def main() -> int:
    only_accounts = "--accounts-only" in sys.argv[1:]
    accounts = jp.juiceshop_accounts(create=True)
    if not only_accounts:
        install = json.load(open(PRIV + "/install.json"))
        token = call("POST", "/api/auth/login", {"username": "ABC2LAB", "password": install["admin_password"]})["token"]
        if os.environ.get("REHEARSAL_SKIP_MODEL_KEY") == "1":
            # 설치만 띄워 등록·선언을 확인할 때(회차 없음)는 모델 키를 넣지 않는다 → 제품이 외부 모델을 부를 수 없다.
            print(json.dumps({"step": "model_credential", "status": "skipped_no_key"}))
        elif "openrouter_manifest" in install:
            key = jp.openrouter_key()
            call("POST", "/api/product/model-credentials", {"profile_id": "product-model-openrouter",
                                                            "model": install["openrouter_manifest"]["model"], "api_key": key},
                 token=token, expect=(200, 204))
            key = None
            print(json.dumps({"step": "model_credential", "status": "set"}))
        else:
            print(json.dumps({"step": "model_credential", "status": "local_model"}))
    result = register(accounts)
    print(json.dumps({"step": "juiceshop_accounts", "result": result, "accounts_file": os.path.basename(jp.JUICESHOP_ACCOUNTS_FILE),
                      "role": js.EXPECTED_ROLE}))
    if not js.ok(result, jp.JUICESHOP_LABELS, register=True):
        return 1
    if only_accounts:
        return 0
    lines = [f"화면: http://localhost:{os.environ['PRODUCT_PORT']}", "관리자 아이디: ABC2LAB", f"관리자 비밀번호: {install['admin_password']}", ""]
    lines += [f"시험 계정 {label}: 아이디 {accounts[label]['email']} / 비밀번호 {accounts[label]['password']}" for label in jp.JUICESHOP_LABELS]
    fd = os.open(PRIV + "/login.txt", os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    with os.fdopen(fd, "w", encoding="utf-8") as f:
        f.write("\n".join(lines) + "\n")
    print(json.dumps({"step": "juiceshop_login_file", "accounts": list(jp.JUICESHOP_LABELS), "login_file": "private/login.txt"}))
    return 0


if __name__ == "__main__":
    sys.exit(main())
