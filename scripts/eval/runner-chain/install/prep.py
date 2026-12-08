"""리허설 준비(up.sh가 부름): 모델 키를 제품에 넣고, VAmPI를 초기화(/createdb)한 뒤 시험 계정 둘을 새로 가입시킨다(rh_accounts.py:
비관리자, 24자 무작위 비밀번호 — 기본 계정 name1·name2는 비밀번호 5바이트라 제품이 로그인하지 않음, 2026-11-21 사용자).
대상 등록·승인·선언·제품 시험 계정은 넣지 않는다(사용자가 화면으로). 관리자·시험 계정 값은 private/login.txt(0600)에만 쓰고 출력하지 않는다."""
import json, os, subprocess, sys, urllib.error, urllib.request
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
import jindo_paths as jp  # noqa: E402

from rh_accounts import login_lines, new_accounts, register_and_login
R = jp.STATE; PRIV = jp.PRIV
BASE = "http://127.0.0.1:" + os.environ["PRODUCT_PORT"]
PROJECT = os.environ["COMPOSE_PROJECT_NAME"]
install = json.load(open(PRIV + "/install.json"))

class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *_a, **_k):
        return None
opener = urllib.request.build_opener(NoRedirect)

def call(method, path, body=None, token=None, expect=(200,)):
    req = urllib.request.Request(BASE + path, data=None if body is None else json.dumps(body).encode(), method=method)
    req.add_header("Content-Type", "application/json")
    if token:
        req.add_header("Authorization", "Bearer " + token)
    try:
        with opener.open(req, timeout=60) as r:
            status, raw = r.status, r.read()
    except urllib.error.HTTPError as e:
        status, raw = e.code, e.read()
    if status not in expect:
        print(json.dumps({"step": "error", "path": path.split("?")[0], "status": status})); sys.exit(1)
    return json.loads(raw) if raw else {}

def vampi(path, body=None):
    """VAmPI 안에서 요청 하나(body가 있으면 POST, 없으면 GET). 상태 코드만 돌려준다."""
    code = ("import json,sys,urllib.request,urllib.error\nb=sys.stdin.read().encode() or None\n"
            "r=urllib.request.Request('http://127.0.0.1:5000'+sys.argv[1],data=b,method='POST' if b else 'GET',headers={'Content-Type':'application/json'})\n"
            "try:\n r=urllib.request.urlopen(r,timeout=20); s=r.status\nexcept urllib.error.HTTPError as e:\n s=e.code\nprint(s)\n")
    done = subprocess.run(["docker", "exec", "-i", PROJECT + "-vampi-1", "python", "-c", code, path],
                          input="" if body is None else json.dumps(body), capture_output=True, text=True, timeout=60)
    return int(done.stdout.strip().splitlines()[-1]) if done.returncode == 0 else None

token = call("POST", "/api/auth/login", {"username": "ABC2LAB", "password": install["admin_password"]})["token"]
if os.environ.get("REHEARSAL_SKIP_MODEL_KEY") == "1":
    # 12/8: 설치만 띄워 등록·선언을 확인할 때(회차 없음)는 모델 키를 넣지 않는다 → 제품이 외부 모델을 부를 수 없다.
    print(json.dumps({"step": "model_credential", "status": "skipped_no_key"}))
elif "openrouter_manifest" in install:   # 합성 로컬 모델 설치에는 키가 없다
    key = jp.openrouter_key()
    call("POST", "/api/product/model-credentials", {"profile_id": "product-model-openrouter", "model": install["openrouter_manifest"]["model"],
                                                    "api_key": key}, token=token, expect=(200, 204))
    key = None
    print(json.dumps({"step": "model_credential", "status": "set"}))
else:
    print(json.dumps({"step": "model_credential", "status": "local_model"}))
createdb = vampi("/createdb")
accounts = new_accounts()
login = register_and_login(PROJECT + "-vampi-1", accounts)
print(json.dumps({"step": "vampi_users", "createdb": createdb, "accounts": [a["username"] for a in accounts], "result": login}))
lines = [f"화면: http://localhost:{os.environ['PRODUCT_PORT']}", "관리자 아이디: ABC2LAB", f"관리자 비밀번호: {install['admin_password']}", ""]
lines += login_lines(accounts)
fd = os.open(PRIV + "/login.txt", os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
with os.fdopen(fd, "w", encoding="utf-8") as f:
    f.write("\n".join(lines) + "\n")
if any(v != 200 for v in login.values()):  # 가입 'exists'도 실패
    sys.exit(1)
