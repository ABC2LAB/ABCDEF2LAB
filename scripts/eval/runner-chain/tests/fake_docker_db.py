#!/usr/bin/env python3
"""DB 덤프 시험용 가짜 docker(chain/db_dump.py·install/down.sh). 상태는 FAKE_DB_STATE(JSON)에서 읽는다:
  {"containers": [{"name", "service", "image", "env": {...}, "tools": ["psql", ...]}]}
- `ps --filter ... --format ...`: 컨테이너마다 "이름\t서비스". `ps -q`: 내려가기 전이면 컨테이너 수만큼 줄.
- `inspect -f {{.Config.Image}} <이름>`: 이미지.
- `exec <이름> sh -c <대본> sh <인자...>`: `command -v X`는 tools 목록으로 답하고, 그 밖은 이 기계 sh로 돌린다
  (PATH 맨 앞에 tests/fake_db_tools, 환경에 그 컨테이너 env를 얹음 — 대본 안의 $변수가 컨테이너 쪽에서 펼쳐지는지 본다).
- `compose ... down ...`: FAKE_DB_STATE 옆 down 파일을 만든다.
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

if args[:1] == ["compose"]:
    if "down" in args:
        open(down_flag, "w").close()
    sys.exit(0)
if args[:1] == ["ps"]:
    if os.path.exists(down_flag):
        sys.exit(0)
    for c in state["containers"]:
        print(c["name"] if "-q" in args else "%s\t%s" % (c["name"], c["service"]))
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
    script = args[4]
    if script.startswith("command -v "):
        sys.exit(0 if script.split()[-1] in c.get("tools", []) else 1)
    env = dict(os.environ)
    env.update(c.get("env", {}))
    env["PATH"] = os.path.join(os.path.dirname(os.path.abspath(__file__)), "fake_db_tools") + os.pathsep + env["PATH"]
    sys.exit(subprocess.run(["sh", "-c", script] + args[5:], env=env).returncode)
sys.stderr.write("fake docker: 모르는 명령 %r\n" % args)
sys.exit(64)
