#!/usr/bin/env python3
"""컨테이너 exec 시험용 가짜 docker: `exec -i <컨테이너> <명령...>`을 이 기계에서 <명령...>으로 그대로 돌린다(표준 입출력 그대로).
받은 컨테이너 이름은 FAKE_CALLS에 남긴다. FAKE_EXEC_FAIL=1이면 돌리지 않고 종료 1(컨테이너 없음 흉내)."""
import json
import os
import subprocess
import sys

args = sys.argv[1:]
if args[:2] != ["exec", "-i"] or len(args) < 4:
    sys.stderr.write("fake docker: exec -i만 받음\n")
    sys.exit(64)
with open(os.environ["FAKE_CALLS"], "a", encoding="utf-8") as f:
    f.write(json.dumps({"container": args[2], "cmd0": args[3]}) + "\n")
if os.environ.get("FAKE_EXEC_FAIL") == "1":
    sys.stderr.write("Error: No such container\n")
    sys.exit(1)
rc = subprocess.run(args[3:]).returncode
# FAKE_EXEC_RC: 명령은 돌리고(출력은 그대로) 종료 코드만 바꾼다 — 출력이 있어도 exec가 실패한 경우
sys.exit(int(os.environ["FAKE_EXEC_RC"]) if os.environ.get("FAKE_EXEC_RC") else rc)
