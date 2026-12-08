"""리허설 시험 계정(2026-11-21 사용자): VAmPI 기본 계정(name1·name2)은 비밀번호가 5바이트라 제품이 로그인하지 않는다
(e2proxy minProtectedValueBytes=6, 기존 세션 S01-3도 이걸로 멈춤). 그래서 VAmPI에 비관리자 사용자 둘을 긴 무작위 비밀번호로
새로 가입시킨다(가입 본문에 admin 칸을 넣지 않음 → 비관리자). 제외 경로(/createdb, /users/v1/*/password)가 초기화·비밀번호
변경을 막으니 회차 중에도 살아남는다. 값은 private/login.txt(0600)에만 두고 출력하지 않는다."""
import json, os, re, secrets, string, subprocess

USERNAMES = ("rh_tester_a", "rh_tester_b")
PASSWORD_LENGTH = 24   # 16자 이상(사용자), 영문·숫자만(따옴표·공백 없는 값)
LINE = re.compile(r"시험 계정 (\S+): 아이디 (\S+) / 비밀번호 (\S+)$")
_IN_CONTAINER = ("import json,sys,urllib.request,urllib.error\nb=sys.stdin.read().encode() or None\n"
                 "r=urllib.request.Request('http://127.0.0.1:5000'+sys.argv[1],data=b,method='POST' if b else 'GET',headers={'Content-Type':'application/json'})\n"
                 "try:\n r=urllib.request.urlopen(r,timeout=20); s=r.status; t=r.read()\nexcept urllib.error.HTTPError as e:\n s=e.code; t=e.read()\n"
                 "m=json.loads(t or b'{}').get('message','') if t[:1]==b'{' else ''\nprint(s, 'exists' if 'already exists' in m else 'ok')\n")


def vampi(container: str, path: str, body=None) -> tuple:
    """VAmPI 안에서 요청 하나(body가 있으면 POST). (상태 코드, 'exists'|'ok')만 돌려준다."""
    done = subprocess.run(["docker", "exec", "-i", container, "python", "-c", _IN_CONTAINER, path],
                          input="" if body is None else json.dumps(body), capture_output=True, text=True, timeout=60)
    if done.returncode != 0 or not done.stdout.strip():
        return (None, "error")
    status, note = done.stdout.strip().splitlines()[-1].split()
    return (int(status), note)


def new_accounts() -> list:
    simple = os.environ.get("REHEARSAL_SIMPLE_PASSWORD")
    if simple:
        # 사용자 11/23: 고정 값. E② 보호 최소 6바이트를 지켜야 인증 준비가 된다.
        assert len(simple.encode()) >= 6
        return [{"username": u, "password": simple} for u in USERNAMES]
    alphabet = string.ascii_letters + string.digits
    return [{"username": u, "password": "".join(secrets.choice(alphabet) for _ in range(PASSWORD_LENGTH))} for u in USERNAMES]


def read_accounts(login_txt: str) -> list:
    out = []
    for line in open(login_txt, encoding="utf-8"):
        m = LINE.match(line.strip())
        if m:
            out.append({"username": m.group(2), "password": m.group(3)})
    return out


def register_and_login(container: str, accounts: list) -> dict:
    """가입(이미 있으면 'exists' — 그때는 비밀번호가 바뀌지 않으므로 실패로 본다) 뒤 로그인 상태 코드."""
    result = {}
    for a in accounts:
        status, note = vampi(container, "/users/v1/register", {"username": a["username"], "password": a["password"],
                                                               "email": a["username"] + "@rehearsal.test"})
        result[a["username"] + ".register"] = status if note == "ok" else f"{status}:{note}"
        result[a["username"] + ".login"] = vampi(container, "/users/v1/login", {"username": a["username"], "password": a["password"]})[0]
    return result


def login_lines(accounts: list) -> list:
    return [f"시험 계정 {a['username']}: 아이디 {a['username']} / 비밀번호 {a['password']}" for a in accounts]
