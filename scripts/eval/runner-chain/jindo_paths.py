"""러너 대본 공통 경로(파이썬 쪽). paths.sh와 같은 환경변수·같은 기본값이다. 비밀 값은 없다."""
import json
import os
import subprocess

HOME = os.environ.get("JINDO_HOME") or os.path.dirname(os.path.abspath(__file__))
INSTALL = os.path.join(HOME, "install")
CHAIN = os.path.join(HOME, "chain")


def _repo() -> str:
    if os.environ.get("JINDO_REPO"):
        return os.environ["JINDO_REPO"]
    done = subprocess.run(["git", "-C", HOME, "rev-parse", "--show-toplevel"], capture_output=True, text=True)
    return done.stdout.strip()


REPO = _repo()


def _outside_repo(name: str, path: str) -> str:
    """paths.sh와 같은 규칙: 절대 정준 경로(링크 풀기)로 바꿔 저장소 안이면 멈춘다(결과·비밀이 커밋되지 않게)."""
    real = os.path.realpath(path)
    repo = os.path.realpath(REPO) if REPO else None
    if repo and (real == repo or real.startswith(repo + os.sep)):
        raise SystemExit(f"{name}는 저장소 밖이어야 한다(결과·비밀이 커밋되지 않게): {real}")
    return real


RUNS = _outside_repo("JINDO_RUNS", os.environ.get("JINDO_RUNS") or os.path.expanduser("~/jindo-runs"))
SECRETS = _outside_repo("JINDO_SECRETS", os.environ.get("JINDO_SECRETS") or os.path.expanduser("~/jindo-secrets"))
STATE = _outside_repo("JINDO_STATE", os.environ.get("JINDO_STATE") or os.path.join(RUNS, "install"))
PRIV = os.path.join(STATE, "private")
LOGIN_TXT = os.environ.get("LOGIN_TXT") or os.path.join(PRIV, "login.txt")
PROJECT = os.environ.get("JINDO_PROJECT") or os.environ.get("COMPOSE_PROJECT_NAME") or "jindo-runner"
PRODUCT_PORT = os.environ.get("JINDO_PRODUCT_PORT") or os.environ.get("PRODUCT_PORT") or "48787"
OPENROUTER_KEY_FILE = os.path.join(SECRETS, "openrouter.key")
CONFIG = os.path.join(HOME, "config")


def openrouter_key() -> str:
    """OpenRouter 키(값은 출력하지 않는다). 파일은 0600이어야 한다."""
    if not os.path.isfile(OPENROUTER_KEY_FILE):
        raise SystemExit(f"OpenRouter 키 파일이 없음: {OPENROUTER_KEY_FILE} (README '키 넣기')")
    if os.stat(OPENROUTER_KEY_FILE).st_mode & 0o077:
        raise SystemExit(f"{OPENROUTER_KEY_FILE} 권한은 600이어야 한다")
    return open(OPENROUTER_KEY_FILE, encoding="utf-8").read().strip()


NODEGOAT_ACCOUNTS_FILE = os.path.join(SECRETS, "nodegoat-accounts.json")
NODEGOAT_SEEDS = ("user1", "user2")


def nodegoat_seed_passwords() -> dict:
    """NodeGoat 시드 계정 비밀번호(값은 출력하지 않는다). 저장소에 두지 않는다(절대 규칙 2).
    환경변수 JINDO_NG_USER1_PASSWORD·JINDO_NG_USER2_PASSWORD가 있으면 그것을, 없으면 $JINDO_SECRETS/nodegoat-accounts.json
    (0600, {"user1": "...", "user2": "..."})을 읽는다. 값은 NodeGoat 고정 커밋 소스의 시드(artifacts/db-reset.js) 공개 기본값이다."""
    env = {u: os.environ.get(f"JINDO_NG_{u.upper()}_PASSWORD") for u in NODEGOAT_SEEDS}
    if all(env.values()):
        return env
    if any(env.values()):
        raise SystemExit("JINDO_NG_USER1_PASSWORD·JINDO_NG_USER2_PASSWORD는 둘 다 넣거나 둘 다 비운다")
    if not os.path.isfile(NODEGOAT_ACCOUNTS_FILE):
        raise SystemExit(f"NodeGoat 시드 비밀번호가 없음: 환경변수 JINDO_NG_USER1_PASSWORD·JINDO_NG_USER2_PASSWORD 또는 "
                         f"{NODEGOAT_ACCOUNTS_FILE} (README 'NodeGoat 시드 비밀번호')")
    if os.stat(NODEGOAT_ACCOUNTS_FILE).st_mode & 0o077:
        raise SystemExit(f"{NODEGOAT_ACCOUNTS_FILE} 권한은 600이어야 한다")
    seeds = json.load(open(NODEGOAT_ACCOUNTS_FILE, encoding="utf-8"))
    if not isinstance(seeds, dict) or not all(isinstance(seeds.get(u), str) and seeds[u] for u in NODEGOAT_SEEDS):
        raise SystemExit(f"{NODEGOAT_ACCOUNTS_FILE}에 user1·user2 비밀번호가 다 있어야 한다")
    return {u: seeds[u] for u in NODEGOAT_SEEDS}


# Juice Shop 시험 계정(감독 D-62): 가입 API로 만드는 계정 둘. Juice Shop은 시작마다 DB를 새로 채워 가입 계정이 사라지므로, 같은 자격으로
# 설치·리셋마다 다시 가입한다. 자격은 $JINDO_SECRETS/juiceshop-accounts.json(0600) 하나 — 제품 회차(O)와 원본(B)이 같은 파일을 읽는다.
# 모양: {"juiceshop_a": {"email": …, "password": …, "security_answer": …}, "juiceshop_b": {…}}. 값은 출력하지 않는다.
JUICESHOP_ACCOUNTS_FILE = os.path.join(SECRETS, "juiceshop-accounts.json")
JUICESHOP_LABELS = ("juiceshop_a", "juiceshop_b")


def juiceshop_accounts(create: bool = False) -> dict:
    """Juice Shop 시험 계정 자격. 파일이 없고 create면 새로 만든다(난수 비밀번호·답, 이메일은 라벨 + 난수 꼬리, 0600)."""
    if not os.path.isfile(JUICESHOP_ACCOUNTS_FILE):
        if not create:
            raise SystemExit(f"Juice Shop 시험 계정 파일이 없음: {JUICESHOP_ACCOUNTS_FILE} (install/prep_juiceshop.py가 처음에 만든다)")
        import secrets
        import string
        pool = string.ascii_letters + string.digits
        made = {}
        for i, label in enumerate(JUICESHOP_LABELS):
            pw = [secrets.choice(string.ascii_lowercase), secrets.choice(string.ascii_uppercase), secrets.choice(string.digits),
                  secrets.choice("!@#")] + [secrets.choice(pool) for _ in range(12)]
            secrets.SystemRandom().shuffle(pw)
            made[label] = {"email": f"jindo.tester.{chr(97 + i)}.{secrets.token_hex(3)}@example.com", "password": "".join(pw),
                           "security_answer": secrets.token_hex(6)}
        os.makedirs(SECRETS, mode=0o700, exist_ok=True)
        fd = os.open(JUICESHOP_ACCOUNTS_FILE, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
        with os.fdopen(fd, "w", encoding="utf-8") as f:
            json.dump(made, f)
    if os.stat(JUICESHOP_ACCOUNTS_FILE).st_mode & 0o077:
        raise SystemExit(f"{JUICESHOP_ACCOUNTS_FILE} 권한은 600이어야 한다")
    got = json.load(open(JUICESHOP_ACCOUNTS_FILE, encoding="utf-8"))
    keys = ("email", "password", "security_answer")
    if not isinstance(got, dict) or not all(isinstance(got.get(l), dict) and all(isinstance(got[l].get(k), str) and got[l][k] for k in keys)
                                            for l in JUICESHOP_LABELS):
        raise SystemExit(f"{JUICESHOP_ACCOUNTS_FILE}에 juiceshop_a·juiceshop_b의 email·password·security_answer가 다 있어야 한다")
    return {l: {k: got[l][k] for k in keys} for l in JUICESHOP_LABELS}
