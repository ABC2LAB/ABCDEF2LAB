"""러너 대본 공통 경로(파이썬 쪽). paths.sh와 같은 환경변수·같은 기본값이다. 비밀 값은 없다."""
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
