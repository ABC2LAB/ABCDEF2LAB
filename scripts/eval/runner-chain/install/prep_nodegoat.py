"""리허설 준비 NodeGoat 판(up.sh가 REHEARSAL_TARGET=nodegoat일 때 부름, 11/26): 모델 키를 제품에 넣고, 시드 시험 계정 user1·user2를
private/login.txt(0600)에 적는다. NodeGoat는 시작마다 db-reset.js가 시드 계정을 다시 만들므로 가입하지 않는다(가입 계정은 재시작에
지워짐). 시드 비밀번호는 NodeGoat 소스의 공개 기본값이지만 저장소에 두지 않는다(절대 규칙 2) — jindo_paths.nodegoat_seed_passwords()가
환경변수 JINDO_NG_USER1_PASSWORD·JINDO_NG_USER2_PASSWORD 또는 $JINDO_SECRETS/nodegoat-accounts.json(0600)에서 읽는다. 값은 출력하지 않는다."""
import json, os, sys, urllib.error, urllib.request
sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
import jindo_paths as jp  # noqa: E402
R = jp.STATE; PRIV = jp.PRIV
BASE = "http://127.0.0.1:" + os.environ["PRODUCT_PORT"]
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
seeds = jp.nodegoat_seed_passwords()
lines = [f"화면: http://localhost:{os.environ['PRODUCT_PORT']}", "관리자 아이디: ABC2LAB", f"관리자 비밀번호: {install['admin_password']}", ""]
lines += [f"시험 계정 {name}: 아이디 {name} / 비밀번호 {seeds[name]}" for name in ("user1", "user2")]
fd = os.open(PRIV + "/login.txt", os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
with os.fdopen(fd, "w", encoding="utf-8") as f:
    f.write("\n".join(lines) + "\n")
print(json.dumps({"step": "nodegoat_seed_accounts", "accounts": ["user1", "user2"], "login_file": "private/login.txt"}))
