#!/usr/bin/env python3
"""서브넷 겹침 검사 시험용 가짜 docker. FAKE_NETS(JSON 파일: [{Id, Name, IPAM:{Config:[{Subnet}]}, Containers:{...}}])를
`network ls -q`·`network inspect`로 돌려준다. 받은 명령은 FAKE_CALLS에 한 줄씩 남긴다(읽기 말고 다른 명령이 오는지 시험이 본다).
FAKE_FAIL=ls|inspect 이면 그 명령을 종료 1로 끝낸다."""
import json
import os
import sys

args = sys.argv[1:]
with open(os.environ["FAKE_CALLS"], "a", encoding="utf-8") as f:
    f.write(json.dumps(args) + "\n")
nets = json.load(open(os.environ["FAKE_NETS"], encoding="utf-8"))
fail = os.environ.get("FAKE_FAIL", "")
if args[:3] == ["network", "ls", "-q"]:
    if fail == "ls":
        sys.exit(1)
    print("\n".join(n["Id"] for n in nets))
elif args[:2] == ["network", "inspect"]:
    if fail == "inspect":
        sys.exit(1)
    want = args[2:]
    if not want:  # 진짜 docker도 인자 없는 inspect는 오류
        sys.exit(1)
    print(json.dumps([n for n in nets if n["Id"] in want]))
else:
    sys.stderr.write("fake docker: 모르는 명령\n")
    sys.exit(64)
