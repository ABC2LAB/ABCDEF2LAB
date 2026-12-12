#!/usr/bin/env python3
"""비교 회차 설치를 내리기 전에 PG·Mongo DB를 회차 폴더에 덤프한다(민준 12/9: 발표 숫자 회차는 DB를 남긴다).
install/down.sh가 부른다(real_multi3.sh가 비교 회차 준비를 마치면 $JINDO_STATE/dump-pending에 회차 폴더를 적어 둔다).

- 대상: 설치 compose 프로젝트($JINDO_PROJECT)의 컨테이너 중 이미지 이름이 postgres·mongo인 것 전부
  (제품 DB, crAPI postgres·mongo, NodeGoat mongo). 제품 DB(서비스 postgres)가 없으면 실패다.
  멈춘 DB 컨테이너도 뜬다: 체인은 다음 대상으로 넘어갈 때 앞 대상 서비스를 멈추므로(real_multi3.sh `dc stop`)
  실행 중인 것만 보면 앞 대상 DB가 빠진다(12/9 중간 점검에서 crAPI가 빠짐). 멈춘 것은 잠깐 켜서 준비될 때까지
  기다린 뒤 뜨고 다시 멈춘다. 켜지 못하거나 준비가 안 되면 그 DB는 실패로 적는다(→ down.sh가 내리지 않음).
- PG: DB마다 pg_dump -Fc, 역할·설정은 pg_dumpall --globals-only --no-role-passwords. Mongo: mongodump --archive --gzip.
- SQLite 파일 DB(Juice Shop, 감독 D-62): 켜면 DB가 새로 채워지므로 켜지 않고 docker cp로 DB 파일을 tar 묶음으로 받는다(SQLITE_FILES).
- 비밀 값: 접속 자격은 컨테이너 안 환경변수 이름으로만 넘긴다(sh -c 안에서 펼침). 그래서 값이 이 기계의 명령 줄·로그에 안 나온다.
  도구 오류 글도 남기지 않고 줄 수만 센다. 덤프 파일 자체에는 DB 내용(자격·대상 응답 포함)이 그대로 들어가므로
  폴더는 0700·파일은 0600으로 두고, 덤프 밖 파일(manifest.json·출력)에는 서비스·DB 이름·크기·sha256·종료 코드만 쓴다.
- 반쯤 쓴 덤프는 남기지 않는다(.partial에 쓰고 성공일 때만 이름을 바꾼다).
- 이미 성공한 manifest가 있으면 다시 뜨지 않는다(down.sh를 다시 불러도 같다).

사용: db_dump.py <회차 폴더>   종료: 0 성공(또는 이미 성공) · 1 하나라도 실패 · 2 사용법
환경: JINDO_DOCKER(시험용 docker 명령) · JINDO_DB_DUMP_TIMEOUT(덤프 하나 상한 초, 기본 1800) ·
      JINDO_DB_DUMP_MARGIN_BYTES(PG 크기에 더해 남아 있어야 할 디스크, 기본 1GiB) ·
      JINDO_DB_DUMP_START_WAIT(멈춘 DB를 켠 뒤 준비를 기다리는 상한 초, 기본 120)"""
import datetime
import hashlib
import json
import os
import re
import shlex
import shutil
import subprocess
import sys
import time

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
import jindo_paths as jp  # noqa: E402

DOCKER = shlex.split(os.environ.get("JINDO_DOCKER") or "docker")
TIMEOUT = int(os.environ.get("JINDO_DB_DUMP_TIMEOUT") or 1800)
MARGIN = int(os.environ.get("JINDO_DB_DUMP_MARGIN_BYTES") or (1 << 30))
START_WAIT = float(os.environ.get("JINDO_DB_DUMP_START_WAIT") or 120)
READY_POLL_SECONDS = 2
# 켠 직후 DB가 접속을 받는지 본다(자격 없이 되는 것만 — PG는 pg_isready, Mongo는 ping)
READY = {
    "pg": 'pg_isready -q -U "${POSTGRES_USER:-postgres}"',
    "mongo": ('if command -v mongosh >/dev/null 2>&1; then exec mongosh --quiet --eval "db.adminCommand({ping:1}).ok"; '
              'else exec mongo --quiet --eval "db.adminCommand({ping:1}).ok"; fi'),
}
DB_NAME = re.compile(r"^[A-Za-z0-9_.-]{1,63}$")
PG_USER = '"${POSTGRES_USER:-postgres}"'
PG_LIST = "psql -U %s -d postgres -Atc \"SELECT datname FROM pg_database WHERE NOT datistemplate AND datallowconn ORDER BY 1\"" % PG_USER
PG_SIZE = "psql -U %s -d postgres -Atc \"SELECT coalesce(sum(pg_database_size(datname)),0) FROM pg_database\"" % PG_USER
PG_DUMP = 'pg_dump -U %s -Fc -d "$1"' % PG_USER
PG_GLOBALS = "pg_dumpall -U %s --globals-only --no-role-passwords" % PG_USER
MONGO_DUMP = ('if [ -n "${MONGO_INITDB_ROOT_USERNAME:-}" ]; then exec mongodump --quiet --archive --gzip '
              '-u "$MONGO_INITDB_ROOT_USERNAME" -p "$MONGO_INITDB_ROOT_PASSWORD" --authenticationDatabase admin; '
              'else exec mongodump --quiet --archive --gzip; fi')


def docker(*args, timeout=60):
    return subprocess.run(DOCKER + list(args), capture_output=True, timeout=timeout)


def in_container(name, script, *params, timeout=60):
    # 스크립트는 고정 글, 바뀌는 값(DB 이름)은 위치 인자로만 넘긴다
    return docker("exec", name, "sh", "-c", script, "sh", *params, timeout=timeout)


# 컨테이너 안 SQLite 파일 DB(감독 D-62): 이미지 이름 → DB 파일 경로. Juice Shop은 시작할 때마다 DB를 새로 채우므로 멈춘 컨테이너를
# 켜면 회차 상태가 지워진다 → 켜지 않고 docker cp로 파일만 받는다(멈춘 컨테이너에서도 된다). 받은 것은 tar 묶음 그대로다.
SQLITE_FILES = {"juice-shop": "/juice-shop/data/juiceshop.sqlite"}


def kind_of(image):
    base = image.split("@")[0].split(":")[0].rsplit("/", 1)[-1]
    if base in SQLITE_FILES:
        return "sqlite"
    return {"postgres": "pg", "mongo": "mongo"}.get(base)


def dump_to(path, name, script, *params):
    """컨테이너 표준 출력을 path에 바로 쓴다(0600). 성공이면 크기·sha256, 실패면 반쯤 쓴 파일을 지운다."""
    return stream_to(path, ["exec", name, "sh", "-c", script, "sh", *params])


def stream_to(path, args):
    """docker <args>의 표준 출력을 path에 바로 쓴다(0600). 성공이면 크기·sha256, 실패면 반쯤 쓴 파일을 지운다."""
    part = path + ".partial"
    fd = os.open(part, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    rc, err_lines = None, 0
    try:
        with os.fdopen(fd, "wb") as out:
            done = subprocess.run(DOCKER + list(args), stdout=out, stderr=subprocess.PIPE, timeout=TIMEOUT)
        rc, err_lines = done.returncode, len(done.stderr.splitlines())
    except subprocess.TimeoutExpired:
        rc = "timeout"
    item = {"file": os.path.basename(path), "rc": rc, "stderr_lines": err_lines}
    if rc == 0 and os.path.getsize(part) > 0:
        os.replace(part, path)
        h = hashlib.sha256()
        with open(path, "rb") as f:
            for chunk in iter(lambda: f.read(1 << 20), b""):
                h.update(chunk)
        item.update(bytes=os.path.getsize(path), sha256=h.hexdigest(), ok=True)
    else:
        if rc == 0:
            item["rc"] = "empty_output"
        os.unlink(part)
        item["ok"] = False
    return item


def dump_pg(name, service, out_dir, items):
    for tool in ("psql", "pg_dump", "pg_dumpall"):
        if in_container(name, "command -v %s" % tool).returncode != 0:
            items.append({"service": service, "kind": "pg", "ok": False, "error": "tool_missing", "tool": tool})
            return
    size = in_container(name, PG_SIZE)
    listed = in_container(name, PG_LIST)
    if size.returncode != 0 or listed.returncode != 0:
        items.append({"service": service, "kind": "pg", "ok": False, "error": "list_failed"})
        return
    try:
        need = int(size.stdout.decode().strip() or "0") + MARGIN
    except ValueError:
        items.append({"service": service, "kind": "pg", "ok": False, "error": "size_unreadable"})
        return
    free = shutil.disk_usage(out_dir).free
    if free < need:
        items.append({"service": service, "kind": "pg", "ok": False, "error": "disk_low", "need_bytes": need, "free_bytes": free})
        return
    names = [n for n in listed.stdout.decode().split() if n]
    bad = [n for n in names if not DB_NAME.match(n)]
    if bad or not names:
        items.append({"service": service, "kind": "pg", "ok": False, "error": "db_name_unexpected" if bad else "no_databases"})
        return
    item = dump_to(os.path.join(out_dir, "%s.pg-globals.sql" % service), name, PG_GLOBALS)
    items.append({"service": service, "kind": "pg_globals", **item})
    for db in names:
        item = dump_to(os.path.join(out_dir, "%s.pg-%s.dump" % (service, db)), name, PG_DUMP, db)
        items.append({"service": service, "kind": "pg", "db": db, **item})


def dump_mongo(name, service, out_dir, items):
    if in_container(name, "command -v mongodump").returncode != 0:
        items.append({"service": service, "kind": "mongo", "ok": False, "error": "tool_missing", "tool": "mongodump"})
        return
    item = dump_to(os.path.join(out_dir, "%s.mongo.archive.gz" % service), name, MONGO_DUMP)
    items.append({"service": service, "kind": "mongo", **item})


def dump_sqlite(name, service, image, out_dir, items):
    """SQLite 파일 DB: 컨테이너를 켜지 않고(멈춰 있어도) 파일을 tar로 받는다."""
    base = image.split("@")[0].split(":")[0].rsplit("/", 1)[-1]
    item = stream_to(os.path.join(out_dir, "%s.sqlite.tar" % service), ["cp", "%s:%s" % (name, SQLITE_FILES[base]), "-"])
    items.append({"service": service, "kind": "sqlite", **item})


def wait_ready(name, kind):
    deadline = time.monotonic() + START_WAIT
    while True:
        if in_container(name, READY[kind]).returncode == 0:
            return True
        if time.monotonic() >= deadline:
            return False
        time.sleep(READY_POLL_SECONDS)


def dump_one(name, service, kind, state, out_dir, items):
    """실행 중이면 바로 뜬다. 멈춰 있으면 켜서 준비를 기다린 뒤 뜨고, 끝나면(실패여도) 다시 멈춘다."""
    dump = dump_pg if kind == "pg" else dump_mongo
    if state == "running":
        dump(name, service, out_dir, items)
        return
    if docker("start", name).returncode != 0:
        items.append({"service": service, "kind": kind, "ok": False, "error": "start_failed", "was_state": state})
        return
    before = len(items)
    try:
        if wait_ready(name, kind):
            dump(name, service, out_dir, items)
        else:
            items.append({"service": service, "kind": kind, "ok": False, "error": "not_ready"})
    finally:
        stopped = docker("stop", name, timeout=120).returncode == 0
        for i in items[before:]:
            i.update(was_state=state, restopped=stopped)
        if not stopped:
            print("db_dump_warn 켠 DB를 다시 멈추지 못함 service=%s" % service)


def main():
    if len(sys.argv) != 2 or not os.path.isdir(sys.argv[1]):
        print("사용: db_dump.py <회차 폴더(있어야 함)>")
        return 2
    out_dir = os.path.join(os.path.realpath(sys.argv[1]), "db-dump")
    manifest = os.path.join(out_dir, "manifest.json")
    if os.path.exists(manifest):
        try:
            if json.load(open(manifest, encoding="utf-8")).get("ok") is True:
                print("db_dump_already ok=true %s" % manifest)
                return 0
        except ValueError:
            pass
    os.makedirs(out_dir, mode=0o700, exist_ok=True)
    os.chmod(out_dir, 0o700)
    for f in os.listdir(out_dir):  # 앞선 실패의 남은 파일은 지우고 처음부터 다시
        os.unlink(os.path.join(out_dir, f))
    ps = docker("ps", "-a", "--filter", "label=com.docker.compose.project=%s" % jp.PROJECT,
                "--format", '{{.Names}}\t{{.Label "com.docker.compose.service"}}\t{{.State}}')
    items, error = [], None
    if ps.returncode != 0:
        error = "docker_ps_failed"
    else:
        for line in ps.stdout.decode().splitlines():
            name, service, state = (line.split("\t") + ["", ""])[:3]
            if not name:
                continue
            img = docker("inspect", "-f", "{{.Config.Image}}", name)
            image = img.stdout.decode().strip() if img.returncode == 0 else ""
            kind = kind_of(image) if image else None
            if kind in ("pg", "mongo"):
                dump_one(name, service or name, kind, state, out_dir, items)
            elif kind == "sqlite":
                dump_sqlite(name, service or name, image, out_dir, items)
        if not any(i.get("service") == "postgres" and i.get("kind") == "pg" for i in items):
            error = "product_postgres_missing"
    ok = error is None and bool(items) and all(i.get("ok") for i in items)
    total = sum(i.get("bytes", 0) for i in items)
    doc = {"ok": ok, "error": error, "project": jp.PROJECT, "created_at": datetime.datetime.now(datetime.timezone.utc).isoformat(timespec="seconds"),
           "total_bytes": total, "items": items}
    fd = os.open(manifest, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(fd, "w", encoding="utf-8") as f:
        json.dump(doc, f, ensure_ascii=False, indent=1)
    parts = ["%s/%s:%s" % (i.get("service"), i.get("db") or i.get("kind"), i.get("bytes", i.get("error") or i.get("rc"))) for i in items]
    print("db_dump ok=%s error=%s total_bytes=%d items=%s" % (str(ok).lower(), error, total, ",".join(parts)))
    return 0 if ok else 1


if __name__ == "__main__":
    sys.exit(main())
