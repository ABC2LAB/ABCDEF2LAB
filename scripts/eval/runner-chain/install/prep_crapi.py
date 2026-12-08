#!/usr/bin/env python3
"""리허설 준비 crAPI 판(up.sh가 REHEARSAL_TARGET=crapi일 때 부름, 11/27): 모델 키를 제품에 넣고, crAPI에 시험 계정 둘을 새로 가입시켜
로그인이 되는지 본 뒤 private/login.txt(0600)와 phase2/private/crapi-accounts.json(0600)에 적는다.
가입·로그인은 대상 망 안의 crapi-web 컨테이너 curl로 identity(내부 http)에 보낸다(회차 전 준비라 컨테이너 명령 허용 구간).
비밀번호는 curl 표준 입력(-d @-)으로만 넘기고 출력하지 않는다. crAPI 비밀번호 규칙(대·소문자·숫자·특수문자, 8~16자)에 맞춘다."""
import json, os, secrets, string, subprocess, sys, urllib.error, urllib.request
sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
import jindo_paths as jp  # noqa: E402
R = jp.STATE; PRIV = jp.PRIV
BASE = "http://127.0.0.1:" + os.environ["PRODUCT_PORT"]
PROJECT = jp.PROJECT
WEB = f"{PROJECT}-crapi-web-1"
IDENTITY = "http://crapi-identity:8080/identity/api/auth"
LABELS = ("crapi_a", "crapi_b")
install = json.load(open(PRIV + "/install.json"))


def call(method, path, body=None, token=None, expect=(200,)):
    req = urllib.request.Request(BASE + path, data=None if body is None else json.dumps(body).encode(), method=method)
    req.add_header("Content-Type", "application/json")
    if token:
        req.add_header("Authorization", "Bearer " + token)
    try:
        with urllib.request.urlopen(req, timeout=60) as r:
            status, raw = r.status, r.read()
    except urllib.error.HTTPError as e:
        status, raw = e.code, e.read()
    if status not in expect:
        print(json.dumps({"step": "error", "path": path.split("?")[0], "status": status})); sys.exit(1)
    return json.loads(raw) if raw else {}


def crapi(path: str, body: dict) -> tuple[int, dict]:
    """crapi-web 안에서 identity로 JSON POST. 본문은 표준 입력으로만 넘긴다. 상태 코드와 JSON(안 되면 빈 dict)."""
    p = subprocess.run(["docker", "exec", "-i", WEB, "curl", "-s", "-o", "/dev/stdout", "-w", "\n%{http_code}", "-H",
                        "Content-Type: application/json", "-d", "@-", f"{IDENTITY}/{path}"],
                       input=json.dumps(body).encode(), capture_output=True, timeout=60)
    out = p.stdout.decode("utf-8", "replace").rsplit("\n", 1)
    code = int(out[-1]) if out and out[-1].isdigit() else 0
    try:
        data = json.loads(out[0]) if len(out) > 1 and out[0] else {}
    except ValueError:
        data = {}
    return code, data if isinstance(data, dict) else {}


def password() -> str:
    pools = (string.ascii_lowercase, string.ascii_uppercase, string.digits, "!@#")
    chars = [secrets.choice(pool) for pool in pools] + [secrets.choice(string.ascii_letters + string.digits) for _ in range(10)]
    secrets.SystemRandom().shuffle(chars)
    return "".join(chars)  # 14자


token = call("POST", "/api/auth/login", {"username": "ABC2LAB", "password": install["admin_password"]})["token"]
if os.environ.get("REHEARSAL_SKIP_MODEL_KEY") == "1":
    # 12/8: 설치만 띄워 등록·선언을 확인할 때(회차 없음)는 모델 키를 넣지 않는다 → 제품이 외부 모델을 부를 수 없다.
    print(json.dumps({"step": "model_credential", "status": "skipped_no_key"}))
elif "openrouter_manifest" in install:
    key = jp.openrouter_key()
    call("POST", "/api/product/model-credentials", {"profile_id": "product-model-openrouter", "model": install["openrouter_manifest"]["model"],
                                                    "api_key": key}, token=token, expect=(200, 204))
    key = None
    print(json.dumps({"step": "model_credential", "status": "set"}))
else:
    print(json.dumps({"step": "model_credential", "status": "local_model"}))
accounts, result = {}, {}
for i, label in enumerate(LABELS):
    suffix = secrets.token_hex(3)
    acct = {"name": f"rh crapi {chr(97 + i)}", "email": f"rh.crapi.{chr(97 + i)}.{suffix}@example.com",
            "number": "9" + "".join(secrets.choice(string.digits) for _ in range(9)), "password": password()}
    s1, _ = crapi("signup", acct)
    s2, body = crapi("login", {"email": acct["email"], "password": acct["password"]})
    result[label] = {"signup": s1, "login": s2, "token": isinstance(body.get("token"), str) and len(body["token"]) > 20}
    accounts[label] = acct
print(json.dumps({"step": "crapi_accounts", "result": result}))
if not all(r["login"] == 200 and r["token"] for r in result.values()):
    sys.exit(1)
fd = os.open(os.path.join(jp.STATE, "crapi-accounts.json"), os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
with os.fdopen(fd, "w", encoding="utf-8") as f:
    json.dump(accounts, f)
lines = [f"화면: http://localhost:{os.environ['PRODUCT_PORT']}", "관리자 아이디: ABC2LAB", f"관리자 비밀번호: {install['admin_password']}", ""]
lines += [f"시험 계정 {label}: 아이디 {accounts[label]['email']} / 비밀번호 {accounts[label]['password']}" for label in LABELS]
fd = os.open(PRIV + "/login.txt", os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
with os.fdopen(fd, "w", encoding="utf-8") as f:
    f.write("\n".join(lines) + "\n")
print(json.dumps({"step": "crapi_login_file", "accounts": list(LABELS), "login_file": "private/login.txt"}))
