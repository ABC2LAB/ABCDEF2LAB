#!/usr/bin/env python3
"""원본(B) 회차가 쓰는 '계정이 미리 든' 대상 이미지를 만든다(12/6 VAmPI·12/8 crAPI를 손으로 만든 과정을 옮김). 모델 호출 없음.
Docker 빌드·컨테이너를 쓰므로 b/target_images.sh로 부른다(측정 구간이 아닐 때, heavy_ok 통과 뒤).
사용: target_images.py <vampi|crapi|juiceshop> [--rebuild]

vampi: 기준 이미지를 망 없이(--network none) 띄우고 컨테이너 안에서 127.0.0.1로 시험 계정 둘을 가입·로그인 → docker commit
       → 새 이미지를 다시 망 없이 띄워 두 계정 로그인을 재확인(실패하면 새 태그를 지운다).
crapi: 1) 환경 이미지: 리허설 overlay(체인 설치용)의 환경 중 레포 overlay(B가 쓰는 것)에 없는 이름(대상 내부 자격)을 ENV로 굽고,
          identity에는 서명 키 폴더($JINDO_CRAPI_KEYS)를 넣는다. 두 overlay에 같이 있는 이름의 값이 다르면 멈춘다.
       2) 씨앗 스택: 레포 overlay의 서비스 정의 그대로(내부 망만, 포트 없음) 띄워 계정 둘 가입·로그인 → A 차량·정비 보고서
          (chain/crapi_vehicle.py) → PostgreSQL·MongoDB 덤프 → 내림.
       3) 덤프를 초기화 때 복원하는 DB 이미지.
       4) 확인 스택: 만든 이미지 + 레포 overlay 환경만으로 다시 띄워 두 계정 로그인·A 차량을 확인 → 내림(실패하면 DB 이미지 태그를 지운다).
juiceshop: 고정 이미지의 data/static/users.yml(시작 때 읽는 사용자 목록)에 시험 계정 둘을 덧붙여 구운 파생 이미지 → 망 없이 띄워
       로그인·신원 이메일·토큰 역할을 확인(O와 같은 대본 install/juiceshop_js.py)하고 이미지 라벨의 계정 지문을 확인(실패하면 새 태그를 지운다).
만들 이미지 참조는 b/images.json, 만드는 법은 b/image_build.json. 다 있으면 건너뛴다(--rebuild면 다시 만든다).
비밀번호·토큰·VIN 같은 값은 출력하지 않는다(상태 코드·건수·이름만). Docker 오류 글은 $JINDO_RUNS/b/target-images/<대상>.log(0600)에만.
작업 폴더($JINDO_RUNS/b/target-images/work-<대상>-<시각>, 0700: 덤프·로그인 파일·빌드 문맥)는 끝나면 지운다(B_IMAGES_KEEP_WORK=1이면 남김).
결과 기록: $JINDO_RUNS/b/target-images/<대상>.json(참조·내용 ID·기준 이미지·구운 환경 이름·확인 결과)."""
import datetime
import gzip
import json
import os
import shutil
import stat
import subprocess
import sys
from pathlib import Path

import yaml

HERE = Path(__file__).resolve().parent
HOME = Path(os.environ.get("JINDO_HOME") or HERE.parent)
REPO = Path(os.environ.get("JINDO_REPO") or HOME.parents[2])
RUNS = Path(os.environ["JINDO_RUNS"])
SECRETS = Path(os.environ["JINDO_SECRETS"])
CRAPI_KEYS = Path(os.environ.get("JINDO_CRAPI_KEYS") or SECRETS / "crapi-keys")
OUT = RUNS / "b" / "target-images"
PROJECT = "jindo-bimg-crapi"          # 씨앗·확인 스택의 compose 프로젝트(내 것만 지우게 이름을 고정)
VAMPI_NAME = "jindo-bimg-vampi"
NETWORK = "bimg"
WAIT_SECONDS = 600
DOCKER_TIMEOUT = 900


class Stop(Exception):
    """멈춤 사유(값 없이 이름만)."""


def utc():
    return datetime.datetime.now(datetime.timezone.utc).strftime("%Y%m%dt%H%M%Sz")


class Docker:
    """docker 호출. 오류 글은 대상별 로그 파일(0600)에만 적고 화면에는 단계 이름·종료 코드만."""

    def __init__(self, log: Path):
        self.log = log

    def __call__(self, *args, stdin=None, check=True, timeout=DOCKER_TIMEOUT, binary=False):
        p = subprocess.run(["docker", *args], input=stdin, capture_output=True, timeout=timeout)
        with open(self.log, "ab") as f:
            f.write(f"$ docker {args[0]} {args[1] if len(args) > 1 else ''} rc={p.returncode}\n".encode())
            f.write(p.stderr[-4000:])
        if check and p.returncode != 0:
            raise Stop(f"docker_failed:{args[0]}:{args[1] if len(args) > 1 else ''}:rc={p.returncode}")
        return p if binary else subprocess.CompletedProcess(p.args, p.returncode, p.stdout.decode("utf-8", "replace"), "")

    def image_id(self, ref):
        p = self("image", "inspect", "--format", "{{.Id}}", ref, check=False)
        return p.stdout.strip() if p.returncode == 0 and p.stdout.strip() else None

    def build(self, context: Path, tag: str):
        self("build", "-q", "-t", tag, str(context))
        made = self.image_id(tag)
        if not made:
            raise Stop(f"build_missing:{tag}")
        return made


def load_json(path: Path):
    return json.loads(path.read_text(encoding="utf-8"))


def read_accounts(rel: str, fields, labels=None):
    """$JINDO_SECRETS 아래 계정 파일: 일반 파일·0600·라벨마다 필요한 칸이 빈 글자가 아님. 값은 돌려주기만 하고 출력하지 않는다."""
    path = SECRETS / rel
    try:
        st = path.lstat()
    except FileNotFoundError:
        raise Stop(f"accounts_missing:{rel}") from None
    if not stat.S_ISREG(st.st_mode):
        raise Stop(f"accounts_not_regular_file:{rel}")
    if stat.S_IMODE(st.st_mode) & 0o077:
        raise Stop(f"accounts_file_mode:{rel}:{oct(stat.S_IMODE(st.st_mode))}(0600이어야 한다)")
    data = load_json(path)
    labels = list(labels or data)
    if len(labels) < 2:
        raise Stop("accounts_need_two_labels")
    out = {}
    for label in labels:
        row = data.get(label)
        if not isinstance(row, dict) or any(not isinstance(row.get(k), str) or not row.get(k) for k in fields):
            raise Stop(f"accounts_field_missing:{label}")
        out[label] = {k: row[k] for k in fields}
    return out


def last_json(text: str):
    lines = [x for x in text.strip().splitlines() if x.strip()]
    try:
        value = json.loads(lines[-1]) if lines else None
    except ValueError:
        value = None
    if not isinstance(value, dict):
        raise Stop("in_container_output_not_json")
    return value


def work_dir(target: str) -> Path:
    OUT.mkdir(parents=True, exist_ok=True, mode=0o700)
    os.chmod(OUT, 0o700)
    path = OUT / f"work-{target}-{utc()}-{os.getpid()}"
    path.mkdir(mode=0o700)
    return path


def write_private(path: Path, data: bytes):
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    with os.fdopen(fd, "wb") as f:
        f.write(data)


def write_record(target: str, record: dict):
    path = OUT / f"{target}.json"
    tmp = path.with_suffix(".json.tmp")
    tmp.unlink(missing_ok=True)
    write_private(tmp, (json.dumps(record, ensure_ascii=False, indent=1) + "\n").encode())
    os.replace(tmp, path)


def say(**kw):
    print(json.dumps(kw, ensure_ascii=False), flush=True)


# ---------------------------------------------------------------- VAmPI
# 컨테이너 안(대상 이미지의 python)에서 127.0.0.1로만 보낸다. 자격은 표준 입력으로만, 출력은 상태 코드·토큰 유무뿐.
VAMPI_IN = r'''# jindo-bimg:vampi
import json, sys, time, urllib.request, urllib.error
cfg = json.loads(sys.stdin.read())
base = "http://127.0.0.1:%d" % cfg["port"]
def call(path, body=None):
    req = urllib.request.Request(base + path, data=None if body is None else json.dumps(body).encode(),
                                 headers={"Content-Type": "application/json"})
    try:
        with urllib.request.urlopen(req, timeout=10) as r:
            return r.status, r.read()
    except urllib.error.HTTPError as e:
        return e.code, e.read()
    except Exception:
        return 0, b""
for _ in range(cfg["wait"]):
    if call("/")[0] == 200:
        break
    time.sleep(1)
out = {}
for label, a in cfg["accounts"].items():
    row = {}
    if cfg["register"]:
        row["register"] = call("/users/v1/register", {"username": a["username"], "password": a["password"],
                                                      "email": a["username"] + "@mail.com"})[0]
    st, body = call("/users/v1/login", {"username": a["username"], "password": a["password"]})
    try:
        tok = json.loads(body or b"{}").get("auth_token")
    except (ValueError, AttributeError):
        tok = None
    row["login"] = st
    row["token"] = isinstance(tok, str) and len(tok) > 20
    out[label] = row
print(json.dumps(out))
'''


def vampi_accounts_ok(result: dict, labels, register: bool) -> bool:
    for label in labels:
        row = result.get(label) or {}
        if register and row.get("register") not in (200, 201):
            return False
        if row.get("login") != 200 or row.get("token") is not True:
            return False
    return True


def build_vampi(docker: Docker, images: dict, spec: dict, rebuild: bool):
    out_ref = images[spec["out"]]
    have = docker.image_id(out_ref)
    if have and not rebuild:
        say(step="exists", target="vampi", ref=out_ref, id=have)
        return 0
    base_ref = os.environ.get("B_VAMPI_FROM") or spec["from"]
    base_id = docker.image_id(base_ref)
    if not base_id:
        raise Stop(f"base_image_missing:{base_ref}")
    accounts = read_accounts(spec["accounts"], spec["fields"])
    labels = list(accounts)
    for name in (VAMPI_NAME, VAMPI_NAME + "-check"):
        if docker("ps", "-aq", "--filter", f"name=^{name}$").stdout.strip():
            raise Stop(f"container_exists:{name}")
    cfg = {"port": spec["port"], "wait": 60, "accounts": accounts}
    committed = False
    try:
        docker("run", "-d", "--name", VAMPI_NAME, "--network", "none", base_ref)
        seeded = last_json(docker("exec", "-i", VAMPI_NAME, "python", "-c", VAMPI_IN,
                                  stdin=json.dumps({**cfg, "register": True}).encode()).stdout)
        say(step="seed", target="vampi", result=seeded)
        if not vampi_accounts_ok(seeded, labels, register=True):
            raise Stop("vampi_seed_login_failed")
        docker("commit", VAMPI_NAME, out_ref)
        committed = True
        docker("rm", "-f", VAMPI_NAME, check=False)
        docker("run", "-d", "--name", VAMPI_NAME + "-check", "--network", "none", out_ref)
        checked = last_json(docker("exec", "-i", VAMPI_NAME + "-check", "python", "-c", VAMPI_IN,
                                   stdin=json.dumps({**cfg, "register": False}).encode()).stdout)
        say(step="check", target="vampi", result=checked)
        if not vampi_accounts_ok(checked, labels, register=False):
            raise Stop("vampi_check_login_failed")
        committed = False   # 확인까지 끝났으니 지우지 않는다
    finally:
        cfg = accounts = None
        docker("rm", "-f", VAMPI_NAME, check=False)
        docker("rm", "-f", VAMPI_NAME + "-check", check=False)
        if committed:
            docker("image", "rm", out_ref, check=False)
    made = docker.image_id(out_ref)
    write_record("vampi", {"made_at": utc(), "images": {spec["out"]: {"ref": out_ref, "id": made}},
                           "from": {"ref": base_ref, "id": base_id}, "labels": labels,
                           "checks": {"seed": seeded, "check": checked}})
    say(step="done", target="vampi", ref=out_ref, id=made)
    return 0


# ---------------------------------------------------------------- crAPI
class _Loader(yaml.SafeLoader):
    """compose의 !override·!reset 표시는 값만 그대로 읽는다."""


for _tag in ("!override", "!reset"):
    _Loader.add_constructor(_tag, lambda loader, node: (
        loader.construct_mapping(node, deep=True) if isinstance(node, yaml.MappingNode)
        else loader.construct_sequence(node, deep=True) if isinstance(node, yaml.SequenceNode)
        else loader.construct_scalar(node)))


def compose_services(path: Path) -> dict:
    return (yaml.load(path.read_text(encoding="utf-8"), Loader=_Loader) or {}).get("services") or {}


def env_of(service: dict) -> dict:
    env = service.get("environment") or {}
    if isinstance(env, list):
        env = dict(item.split("=", 1) if "=" in item else (item, "") for item in env)
    return {str(k): "" if v is None else str(v) for k, v in env.items()}


def baked_env(rehearsal: dict, overlay: dict, service: str) -> dict:
    """리허설 환경 중 레포 overlay에 없는 이름. 같이 있는 이름은 값이 같아야 한다(다르면 씨앗과 B가 다른 대상이 된다)."""
    r_env, o_env = env_of(rehearsal.get(service) or {}), env_of(overlay.get(service) or {})
    differs = sorted(k for k in r_env if k in o_env and r_env[k] != o_env[k])
    if differs:
        raise Stop(f"overlay_env_differs:{service}:{','.join(differs)}")
    baked = {k: v for k, v in r_env.items() if k not in o_env}
    if any("$" in v for v in baked.values()):
        raise Stop(f"baked_env_has_variable:{service}")  # compose 치환 값은 Dockerfile ENV로 옮길 수 없다
    return baked


def seed_env_ref(out_ref: str) -> str:
    """DB 이미지 '<저장소>:<이름>-accts'의 중간(환경만) 이미지는 '<저장소>:<이름>-env'."""
    if not out_ref.endswith("-accts"):
        raise Stop(f"seed_ref_shape:{out_ref}(-accts로 끝나야 한다)")
    return out_ref[: -len("-accts")] + "-env"


def stack_compose(overlay: dict, stack: list, image_of: dict) -> dict:
    """레포 overlay의 서비스 정의(명령·healthcheck·사용자·권한)를 그대로 쓰고, 망만 내부 망 하나(별칭 유지)·포트 없음으로 바꾼다."""
    services = {}
    for name in stack:
        src = overlay.get(name)
        if not isinstance(src, dict):
            raise Stop(f"overlay_service_missing:{name}")
        svc = {k: v for k, v in src.items() if k not in ("image", "networks", "ports", "expose", "volumes", "container_name")}
        svc["image"] = image_of[name]
        nets = src.get("networks") or {}
        aliases = []
        if isinstance(nets, dict):
            for value in nets.values():
                aliases += list((value or {}).get("aliases") or [])
        svc["networks"] = {NETWORK: {"aliases": aliases}} if aliases else [NETWORK]
        deps = svc.get("depends_on")
        if isinstance(deps, dict):
            svc["depends_on"] = {k: v for k, v in deps.items() if k in stack}
        elif isinstance(deps, list):
            svc["depends_on"] = [k for k in deps if k in stack]
        services[name] = svc
    return {"services": services, "networks": {NETWORK: {"internal": True}}}


def compose(docker: Docker, file: Path, *args, **kw):
    return docker("compose", "-p", PROJECT, "-f", str(file), *args, **kw)


def stack_up(docker: Docker, file: Path):
    compose(docker, file, "up", "--detach", "--pull", "never", "--no-build", "--wait", "--wait-timeout", str(WAIT_SECONDS),
            timeout=WAIT_SECONDS + 120)


def stack_down(docker: Docker, file: Path):
    compose(docker, file, "down", "--volumes", "--remove-orphans", "--timeout", "30", check=False)


CRAPI_IN = r'''# jindo-bimg:crapi
import json, sys, urllib.request, urllib.error
cfg = json.loads(sys.stdin.read())
ID = "http://crapi-identity:8080/identity/api"
def call(method, path, body=None, token=None):
    req = urllib.request.Request(ID + path, method=method, data=None if body is None else json.dumps(body).encode())
    req.add_header("Content-Type", "application/json")
    if token:
        req.add_header("Authorization", "Bearer " + token)
    try:
        with urllib.request.urlopen(req, timeout=20) as r:
            raw, st = r.read(), r.status
    except urllib.error.HTTPError as e:
        raw, st = e.read(), e.code
    except Exception:
        return 0, None
    try:
        return st, json.loads(raw or b"null")
    except ValueError:
        return st, None
out = {}
for label, a in cfg["accounts"].items():
    row = {}
    if cfg["signup"]:
        row["signup"] = call("POST", "/auth/signup", {k: a[k] for k in ("name", "email", "number", "password")})[0]
    st, body = call("POST", "/auth/login", {"email": a["email"], "password": a["password"]})
    tok = body.get("token") if isinstance(body, dict) else None
    row["login"] = st
    row["token"] = isinstance(tok, str) and len(tok) > 20
    if cfg["vehicles"] and row["token"]:
        st, vs = call("GET", "/v2/vehicle/vehicles", token=tok)
        row["vehicles"] = len(vs) if st == 200 and isinstance(vs, list) else None
    out[label] = row
print(json.dumps(out))
'''


def crapi_accounts(docker: Docker, client: str, accounts: dict, signup: bool, vehicles: bool) -> dict:
    stdin = json.dumps({"accounts": accounts, "signup": signup, "vehicles": vehicles}).encode()
    return last_json(docker("exec", "-i", client, "python3", "-c", CRAPI_IN, stdin=stdin).stdout)


def logins_ok(result: dict, labels, signup: bool) -> bool:
    for label in labels:
        row = result.get(label) or {}
        if signup and row.get("signup") not in (200, 201):
            return False
        if row.get("login") != 200 or row.get("token") is not True:
            return False
    return True


MONGO_SEED = ("mongorestore --host 127.0.0.1 --port 27017 -u \"$MONGO_INITDB_ROOT_USERNAME\" -p \"$MONGO_INITDB_ROOT_PASSWORD\" "
              "--authenticationDatabase admin --nsExclude 'admin.*' --archive=/seed/mongo.archive || exit 1\n")


def build_crapi(docker: Docker, images: dict, spec: dict, targets: dict, rebuild: bool):
    env_out = {svc: images[name] for svc, name in spec["env_images"].items()}
    seed_out = {svc: images[name] for svc, name in spec["seed_images"].items()}
    seed_mid = {svc: seed_env_ref(ref) for svc, ref in seed_out.items()}
    final = {**env_out, **seed_out}
    have = {svc: docker.image_id(ref) for svc, ref in final.items()}
    if all(have.values()) and not rebuild:
        say(step="exists", target="crapi", images={svc: {"ref": final[svc], "id": have[svc]} for svc in final})
        return 0
    if any(have.values()) and not rebuild:
        raise Stop("partial_exists:" + ",".join(sorted(s for s, v in have.items() if v)) + "(--rebuild로 다시 만든다)")
    stack = list(targets[spec["stack"]]["stack"]["services"])
    rehearsal = compose_services(REPO / spec["rehearsal"])
    overlay = compose_services(REPO / spec["overlay"])
    for svc in [*env_out, *seed_out]:
        if svc not in stack or svc not in rehearsal:
            raise Stop(f"service_not_in_stack_or_rehearsal:{svc}")
    baked_all = {svc: baked_env(rehearsal, overlay, svc) for svc in [*env_out, *seed_out]}   # 하나라도 안 맞으면 빌드 전에 멈춘다
    accounts = read_accounts(spec["accounts"], spec["fields"], spec["labels"])
    labels = list(spec["labels"])
    keys = CRAPI_KEYS
    if not keys.is_dir() or not any(p.is_file() for p in keys.iterdir()):
        raise Stop("crapi_keys_missing($JINDO_CRAPI_KEYS)")
    if docker("ps", "-aq", "--filter", f"label=com.docker.compose.project={PROJECT}").stdout.strip():
        raise Stop(f"project_busy:{PROJECT}")
    bases = {}
    for svc in [*env_out, *seed_out]:
        ref = rehearsal[svc].get("image")
        bases[svc] = {"ref": ref, "id": docker.image_id(ref) if ref else None}
        if not bases[svc]["id"]:
            raise Stop(f"base_image_missing:{svc}")
    plain = {svc: images[svc] for svc in stack if svc not in final}   # 손대지 않는 서비스(게이트웨이)
    for svc, ref in plain.items():
        if not docker.image_id(ref):
            raise Stop(f"stack_image_missing:{svc}")
    work = work_dir("crapi")
    record = {"made_at": utc(), "from": bases, "labels": labels, "baked_env_names": {}, "checks": {}}
    seed_file, check_file = work / "seed-compose.json", work / "check-compose.json"
    up = None
    built_seed = False
    try:
        # 1) 환경 이미지
        for svc in [*env_out, *seed_out]:
            baked = baked_all[svc]
            ctx = work / f"build-{svc}-env"
            ctx.mkdir(mode=0o700)
            lines = [f"FROM {bases[svc]['ref']}"] + [f"ENV {k}={json.dumps(v)}" for k, v in sorted(baked.items())]
            if svc == spec["keys_service"]:
                shutil.copytree(keys, ctx / "keys")
                lines.append(f"COPY keys/ {spec['keys_path']}")
            write_private(ctx / "Dockerfile", ("\n".join(lines) + "\n").encode())
            tag = env_out.get(svc) or seed_mid[svc]
            docker.build(ctx, tag)
            shutil.rmtree(ctx)
            record["baked_env_names"][svc] = sorted(baked)
            say(step="env_image", service=svc, ref=tag, baked_env_names=sorted(baked), keys=svc == spec["keys_service"])
        # 2) 씨앗 스택: 계정·차량·보고서 → 덤프
        write_private(seed_file, json.dumps(stack_compose(overlay, stack, {**plain, **env_out, **seed_mid}), indent=1).encode())
        up = seed_file
        stack_up(docker, seed_file)
        client = f"{PROJECT}-{spec['client_service']}-1"
        seeded = crapi_accounts(docker, client, accounts, signup=True, vehicles=False)
        record["checks"]["seed"] = seeded
        say(step="seed_accounts", result=seeded)
        if not logins_ok(seeded, labels, signup=True):
            raise Stop("crapi_seed_login_failed")
        login_txt = work / "login.txt"
        write_private(login_txt, "".join(f"시험 계정 {label}: 아이디 {accounts[label]['email']} / 비밀번호 {accounts[label]['password']}\n"
                                         for label in labels).encode())
        vehicle = subprocess.run([sys.executable, "-I", str(HOME / "chain" / "crapi_vehicle.py"), PROJECT, str(login_txt), *labels[:2]],
                                 capture_output=True, text=True, timeout=300)
        login_txt.unlink()
        record["checks"]["vehicle_rc"] = vehicle.returncode
        say(step="seed_vehicle", rc=vehicle.returncode)   # crapi_vehicle.py 출력은 모양뿐이지만 여기엔 종료 코드만 남긴다
        if vehicle.returncode != 0:
            raise Stop("crapi_vehicle_failed")
        pg = docker("exec", f"{PROJECT}-crapi-postgres-1", "sh", "-c", 'pg_dump -U "$POSTGRES_USER" -d "$POSTGRES_DB"', binary=True).stdout
        mongo = docker("exec", f"{PROJECT}-crapi-mongo-1", "sh", "-c",
                       'mongodump --quiet --archive -u "$MONGO_INITDB_ROOT_USERNAME" -p "$MONGO_INITDB_ROOT_PASSWORD" '
                       '--authenticationDatabase admin', binary=True).stdout
        if not pg.strip() or not mongo:
            raise Stop("dump_empty")
        record["checks"]["dump_bytes"] = {"postgres": len(pg), "mongo": len(mongo)}
        stack_down(docker, seed_file)
        up = None
        # 3) DB 이미지(초기화 때 덤프 복원). 초기화 스크립트는 postgres·mongodb 사용자로 돌아서 0644로 넣는다.
        for svc, ref in seed_out.items():
            ctx = work / f"build-{svc}-seed"
            ctx.mkdir(mode=0o700)
            if svc == "crapi-postgres":
                (ctx / "crapi.sql.gz").write_bytes(gzip.compress(pg))
                extra = ["COPY crapi.sql.gz /docker-entrypoint-initdb.d/10-seed.sql.gz"]
            else:
                (ctx / "mongo.archive").write_bytes(mongo)
                (ctx / "10-seed.sh").write_text(MONGO_SEED, encoding="utf-8")
                extra = ["COPY mongo.archive /seed/mongo.archive", "COPY 10-seed.sh /docker-entrypoint-initdb.d/10-seed.sh"]
            for f in ctx.iterdir():
                os.chmod(f, 0o644)
            (ctx / "Dockerfile").write_text("\n".join([f"FROM {seed_mid[svc]}", *extra]) + "\n", encoding="utf-8")
            built_seed = True
            docker.build(ctx, ref)
            shutil.rmtree(ctx)
            say(step="seed_image", service=svc, ref=ref)
        pg = mongo = None
        # 4) 확인 스택: B와 같은 환경(레포 overlay + 구운 환경)으로 로그인·A 차량
        write_private(check_file, json.dumps(stack_compose(overlay, stack, {**plain, **final}), indent=1).encode())
        up = check_file
        stack_up(docker, check_file)
        checked = crapi_accounts(docker, client, accounts, signup=False, vehicles=True)
        record["checks"]["check"] = checked
        say(step="check", result=checked)
        if not logins_ok(checked, labels, signup=False) or not (checked.get(labels[0]) or {}).get("vehicles"):
            raise Stop("crapi_check_failed")
        stack_down(docker, check_file)
        up = None
        built_seed = False   # 확인까지 끝났으니 지우지 않는다
    finally:
        accounts = None
        if up is not None:
            stack_down(docker, up)
        if built_seed:
            for ref in seed_out.values():
                docker("image", "rm", ref, check=False)
        if os.environ.get("B_IMAGES_KEEP_WORK") != "1":
            shutil.rmtree(work, ignore_errors=True)
    record["images"] = {svc: {"ref": ref, "id": docker.image_id(ref)} for svc, ref in final.items()}
    write_record("crapi", record)
    say(step="done", target="crapi", images=record["images"])
    return 0


# ---------------------------------------------------------------- Juice Shop(감독 D-62·D-64)
# Juice Shop은 시작할 때마다 DB를 새로 채운다(server.ts sync force + data/static/*.yml) → 계정을 가입시킨 뒤 commit해도 다음 시작에 사라진다.
# 그래서 고정 이미지의 data/static/users.yml(시작 때 읽는 사용자 목록) 끝에 시험 계정 둘을 덧붙여 구운 파생 이미지를 만든다. 원래 파일은
# 실행하지 않은 컨테이너(docker create)에서 cp로 꺼내고 내용은 출력하지 않는다(목록 모양·겹침만 본다). 제품 회차(O)는 같은 자격 파일로
# 가입 API를 쓴다 → 두 쪽이 같은 이메일·역할·비밀번호인지는 같은 확인 대본(install/juiceshop_js.py)과 이미지 라벨의 계정 지문으로 본다.
JUICE_NAME = "jindo-bimg-juiceshop"
JUICE_REGISTERED_LOGIN_IP = "0.0.0.0"   # models/user.ts lastLoginIp 기본값(가입 API 계정이 갖는 값)
sys.path.insert(0, str(HOME / "install"))
import juiceshop_js  # noqa: E402


def yaml_text(value: str) -> str:
    """YAML 큰따옴표 글(JSON 글은 YAML 큰따옴표 글로도 같은 값이다)."""
    return json.dumps(value, ensure_ascii=True)


def juiceshop_users(original: bytes, accounts: dict, spec: dict) -> bytes:
    """원래 users.yml 끝에 시험 계정을 덧붙인 바이트. 원래 목록이 아니거나 이메일·키가 겹치면 멈춘다. 덧붙인 뒤 다시 읽어 마지막 항목들이
    넣으려던 값과 같은지 본다(값은 출력하지 않는다)."""
    try:
        before = yaml.safe_load(original.decode("utf-8"))
    except (UnicodeDecodeError, yaml.YAMLError):
        raise Stop("juiceshop_users_unreadable") from None
    if not isinstance(before, list) or not all(isinstance(u, dict) for u in before):
        raise Stop("juiceshop_users_not_list")
    keys = {u.get("key") for u in before}
    emails = {str(u.get("email", "")).lower() for u in before}
    want, lines = [], []
    for label, key in zip(spec["labels"], spec["keys"]):
        a = accounts[label]
        if key in keys or a["email"].lower() in emails or "@" not in a["email"]:
            raise Stop(f"juiceshop_user_overlap:{label}")
        # lastLoginIp: 사용자 목록에서 읽은 계정은 빈 글이 기본이고 가입 API 계정은 모델 기본 0.0.0.0이다 → 가입 계정과 같게 적는다.
        row = {"email": a["email"], "customDomain": True, "key": key, "password": a["password"], "role": juiceshop_js.EXPECTED_ROLE,
               "lastLoginIp": JUICE_REGISTERED_LOGIN_IP,
               "securityQuestion": {"id": spec["security_question_id"], "answer": a["security_answer"]}}
        want.append(row)
        lines += [f"- email: {yaml_text(row['email'])}", "  customDomain: true", f"  key: {yaml_text(key)}",
                  f"  password: {yaml_text(row['password'])}", f"  role: {yaml_text(row['role'])}",
                  f"  lastLoginIp: {yaml_text(row['lastLoginIp'])}",
                  "  securityQuestion:", f"    id: {int(spec['security_question_id'])}", f"    answer: {yaml_text(a['security_answer'])}"]
    text = original.decode("utf-8")
    out = text + ("" if text.endswith("\n") else "\n") + "\n".join(lines) + "\n"
    after = yaml.safe_load(out)
    if not isinstance(after, list) or len(after) != len(before) + len(want) or after[len(before):] != want or after[:len(before)] != before:
        raise Stop("juiceshop_users_append_mismatch")
    return out.encode("utf-8")


def tar_member(data: bytes) -> bytes:
    """docker cp … - 의 tar 묶음에서 파일 하나를 꺼낸다."""
    import io
    import tarfile
    with tarfile.open(fileobj=io.BytesIO(data)) as tar:
        files = [m for m in tar.getmembers() if m.isfile()]
        if len(files) != 1:
            raise Stop("juiceshop_users_copy_unexpected")
        return tar.extractfile(files[0]).read()


def build_juiceshop(docker: Docker, images: dict, spec: dict, rebuild: bool):
    out_ref = images[spec["out"]]
    have = docker.image_id(out_ref)
    if have and not rebuild:
        say(step="exists", target="juiceshop", ref=out_ref, id=have)
        return 0
    base_ref = spec["from"]
    base_id = docker.image_id(base_ref)
    if not base_id:
        raise Stop(f"base_image_missing:{base_ref}")
    accounts = read_accounts(spec["accounts"], ["email", "password", "security_answer"], spec["labels"])
    labels = list(spec["labels"])
    fp = juiceshop_js.fingerprint(accounts)
    for name in (JUICE_NAME, JUICE_NAME + "-check"):
        if docker("ps", "-aq", "--filter", f"name=^{name}$").stdout.strip():
            raise Stop(f"container_exists:{name}")
    work = work_dir("juiceshop")
    built, checked = False, None
    try:
        docker("create", "--name", JUICE_NAME, "--network", "none", base_ref)
        original = tar_member(docker("cp", f"{JUICE_NAME}:{spec['users_path']}", "-", binary=True).stdout)
        docker("rm", "-f", JUICE_NAME, check=False)
        write_private(work / "users.yml", juiceshop_users(original, accounts, spec))
        original = None
        write_private(work / "Dockerfile", (f"FROM {base_ref}\nCOPY --chown=65532:0 users.yml {spec['users_path']}\n"
                                            f"LABEL {juiceshop_js.LABEL}=\"{fp}\"\n").encode())
        docker.build(work, out_ref)
        built = True
        docker("run", "-d", "--name", JUICE_NAME + "-check", "--network", "none", out_ref)
        checked = last_json(docker("exec", "-i", JUICE_NAME + "-check", juiceshop_js.NODE, "-e", juiceshop_js.SCRIPT,
                                   stdin=json.dumps({"wait_seconds": spec["wait_seconds"], "register": False,
                                                     "role": juiceshop_js.EXPECTED_ROLE, "accounts": accounts}).encode(),
                                   timeout=spec["wait_seconds"] + 120).stdout)
        say(step="check", target="juiceshop", result=checked)
        if not juiceshop_js.ok(checked, labels, register=False):
            raise Stop("juiceshop_check_login_failed")
        label = docker("image", "inspect", "--format", "{{index .Config.Labels \"%s\"}}" % juiceshop_js.LABEL, out_ref).stdout.strip()
        if label != fp:
            raise Stop("juiceshop_label_mismatch")
        built = False   # 확인까지 끝났으니 지우지 않는다
    finally:
        accounts = None
        docker("rm", "-f", JUICE_NAME, check=False)
        docker("rm", "-f", JUICE_NAME + "-check", check=False)
        if built:
            docker("image", "rm", out_ref, check=False)
        if os.environ.get("B_IMAGES_KEEP_WORK") != "1":
            shutil.rmtree(work, ignore_errors=True)
    made = docker.image_id(out_ref)
    write_record("juiceshop", {"made_at": utc(), "images": {spec["out"]: {"ref": out_ref, "id": made}},
                               "from": {"ref": base_ref, "id": base_id}, "labels": labels, "role": juiceshop_js.EXPECTED_ROLE,
                               "accounts_fingerprint_label": True, "checks": {"check": checked}})
    say(step="done", target="juiceshop", ref=out_ref, id=made)
    return 0


def main(argv):
    if not argv or argv[0] not in ("vampi", "crapi", "juiceshop") or any(a != "--rebuild" for a in argv[1:]):
        print(__doc__.split("\n")[2])
        return 2
    target, rebuild = argv[0], "--rebuild" in argv[1:]
    images = {k: v for k, v in load_json(HOME / "b" / "images.json").items() if not k.startswith("_")}
    spec = load_json(HOME / "b" / "image_build.json")[target]
    OUT.mkdir(parents=True, exist_ok=True, mode=0o700)
    log = OUT / f"{target}.log"
    if not log.exists():
        write_private(log, b"")
    docker = Docker(log)
    try:
        if target == "vampi":
            return build_vampi(docker, images, spec, rebuild)
        if target == "juiceshop":
            return build_juiceshop(docker, images, spec, rebuild)
        return build_crapi(docker, images, spec, load_json(HOME / "b" / "targets.json"), rebuild)
    except Stop as e:
        say(step="stop", target=target, reason=str(e))
        return 3
    except subprocess.TimeoutExpired as e:
        say(step="stop", target=target, reason=f"timeout:{e.cmd[1] if len(e.cmd) > 1 else e.cmd[0]}")
        return 3


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
