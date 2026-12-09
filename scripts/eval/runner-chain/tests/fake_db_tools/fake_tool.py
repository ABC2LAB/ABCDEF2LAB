#!/usr/bin/env -S python3 -I
"""가짜 psql·pg_dump·pg_dumpall·mongodump·pg_isready·mongosh(이 폴더의 같은 이름 링크가 부른다).
준비 확인(pg_isready·mongosh)은 출력 없이 0 — 준비 안 됨은 FAKE_FAIL_PG_ISREADY·FAKE_FAIL_MONGOSH로. 컨테이너 env로 동작을 고른다:
  FAKE_PG_DBS(공백 구분 DB 이름) · FAKE_PG_SIZE(바이트) · FAKE_FAIL_<도구>(종료 코드, 출력 조금 낸 뒤) · FAKE_EMPTY_<도구>=1(출력 없이 0)
  FAKE_DATA_SECRET(덤프 내용에 넣는 값 — DB 안에 비밀이 든 경우 흉내). 받은 인자는 FAKE_TOOL_LOG에 남긴다."""
import json
import os
import sys

tool = os.path.basename(sys.argv[0])
key = tool.upper().replace("-", "_")
with open(os.environ["FAKE_TOOL_LOG"], "a", encoding="utf-8") as f:
    f.write(json.dumps({"tool": tool, "args": sys.argv[1:]}, ensure_ascii=False) + "\n")
if os.environ.get("FAKE_EMPTY_" + key) == "1":
    sys.exit(0)
out = sys.stdout.buffer
secret = os.environ.get("FAKE_DATA_SECRET", "").encode()
if tool == "psql":
    q = sys.argv[-1]
    if "pg_database_size" in q:
        print(os.environ.get("FAKE_PG_SIZE", "1000"))
    else:
        print("\n".join(os.environ.get("FAKE_PG_DBS", "postgres").split()))
elif tool == "pg_dump":
    out.write(b"PGDMP fake db=" + sys.argv[-1].encode() + b" data=" + secret + b"\n" * 3)
elif tool == "pg_dumpall":
    out.write(b"-- globals only\nCREATE ROLE app;\n")
elif tool == "mongodump":
    out.write(b"\x1f\x8bfake-archive " + secret + b"\n")
out.flush()
rc = os.environ.get("FAKE_FAIL_" + key)
if rc:
    sys.stderr.write("fake %s failed\nsecond line\n" % tool)
    sys.exit(int(rc))
