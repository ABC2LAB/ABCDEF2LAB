#!/usr/bin/env python3
"""DB 덤프 시험용 가짜 docker(chain/db_dump.py·install/down.sh). 상태는 FAKE_DB_STATE(JSON)에서 읽는다:
  {"containers": [{"name", "service", "image", "env": {...}, "tools": ["psql", ...],
                   "state": "running"(기본)|"exited", "start_fails": bool, "stop_fails": bool}]}
- `ps -a --filter ... --format ...`: 컨테이너마다 "이름\t서비스\t상태". `ps -q`: 내려가기 전이면 컨테이너 수만큼 줄.
- `start`·`stop <이름>`: 상태를 FAKE_DB_STATE 옆 .running 파일에 바꿔 적는다(start_fails·stop_fails면 1).
- `inspect -f {{.Config.Image}} <이름>`: 이미지.
- `exec <이름> sh -c <대본> sh <인자...>`: 멈춘 컨테이너면 1. `command -v X`는 tools 목록으로 답하고, 그 밖은 이 기계 sh로 돌린다
  (PATH 맨 앞에 tests/fake_db_tools, 환경에 그 컨테이너 env를 얹음 — 대본 안의 $변수가 컨테이너 쪽에서 펼쳐지는지 본다).
- `compose ... down ...`: FAKE_DB_STATE 옆 down 파일을 만든다.
- `cp <이름>:<경로> -`: 컨테이너 칸 files({경로: 내용})의 그 파일을 tar로 표준 출력에(멈춘 컨테이너도). 없으면 1.
이 가짜가 받은 이 기계 쪽 명령 줄은 전부 FAKE_DOCKER_LOG에 한 줄씩 남는다(비밀 값이 명령 줄에 안 나오는지 보려고)."""
import json
import os
import subprocess
import sys

args = sys.argv[1:]
state_path = os.environ["FAKE_DB_STATE"]
with open(os.environ["FAKE_DOCKER_LOG"], "a", encoding="utf-8") as log:
    log.write(json.dumps(args, ensure_ascii=False) + "\n")
state = json.load(open(state_path, encoding="utf-8"))
down_flag = state_path + ".down"
by_name = {c["name"]: c for c in state["containers"]}
running_path = state_path + ".running"
running = json.load(open(running_path, encoding="utf-8")) if os.path.exists(running_path) else {}


def is_running(c):
    return running.get(c["name"], c.get("state", "running") == "running")


if args[:1] == ["compose"]:
    if "down" in args:
        open(down_flag, "w").close()
    sys.exit(0)
if args[:1] == ["ps"]:
    if os.path.exists(down_flag):
        sys.exit(0)
    for c in state["containers"]:
        if "-q" in args:
            print(c["name"])
        elif "-a" in args:
            print("%s\t%s\t%s" % (c["name"], c["service"], "running" if is_running(c) else c.get("state", "exited")))
        elif is_running(c):
            print("%s\t%s" % (c["name"], c["service"]))
    sys.exit(0)
if args[:1] in (["start"], ["stop"]) and len(args) == 2 and args[1] in by_name:
    c = by_name[args[1]]
    if c.get(args[0] + "_fails"):
        sys.exit(1)
    running[c["name"]] = args[0] == "start"
    with open(running_path, "w", encoding="utf-8") as f:
        json.dump(running, f)
    sys.exit(0)
if args[:3] == ["inspect", "-f", "{{.Config.Image}}"] and len(args) == 4:
    c = by_name.get(args[3])
    if not c:
        sys.exit(1)
    print(c["image"])
    sys.exit(0)
if args[:1] == ["exec"] and len(args) >= 5 and args[2:4] == ["sh", "-c"]:
    c = by_name.get(args[1])
    if not c:
        sys.stderr.write("Error: No such container\n")
        sys.exit(1)
    if not is_running(c):
        sys.stderr.write("Error: container is not running\n")
        sys.exit(1)
    script = args[4]
    if script.startswith("command -v "):
        sys.exit(0 if script.split()[-1] in c.get("tools", []) else 1)
    env = dict(os.environ)
    env.update(c.get("env", {}))
    env["PATH"] = os.path.join(os.path.dirname(os.path.abspath(__file__)), "fake_db_tools") + os.pathsep + env["PATH"]
    sys.exit(subprocess.run(["sh", "-c", script] + args[5:], env=env).returncode)
if args[:1] == ["cp"] and len(args) == 3 and args[2] == "-" and ":" in args[1]:
    # `cp <이름>:<경로> -`: 컨테이너 files[경로]를 tar 묶음으로 표준 출력에. 멈춘 컨테이너에서도 된다(실제 docker cp와 같게).
    import io
    import tarfile
    name, path = args[1].split(":", 1)
    content = (by_name.get(name) or {}).get("files", {}).get(path)
    if content is None:
        sys.stderr.write("Error: Could not find the file %s in container %s\n" % (path, name))
        sys.exit(1)
    buf = io.BytesIO()
    with tarfile.open(fileobj=buf, mode="w") as tar:
        data = content.encode()
        info = tarfile.TarInfo(os.path.basename(path))
        info.size = len(data)
        tar.addfile(info, io.BytesIO(data))
    sys.stdout.buffer.write(buf.getvalue())
    sys.exit(0)
sys.stderr.write("fake docker: 모르는 명령 %r\n" % args)
sys.exit(64)
