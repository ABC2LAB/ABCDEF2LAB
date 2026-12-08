#!/usr/bin/env python3
"""실제 회차 뒤(설치를 내리기 전) 우리 제어 비밀이 회차 산출물에 몇 번 나오는지만 센다(2026-11-30). 값은 메모리에서만 쓰고 내지 않는다.
제어 비밀: 제품 관리자 비밀번호(private/login.txt), 관리 API 토큰 서명 원본 jwt.key(준비 서비스 /p/keys/jwt.key를 tar로 메모리에 받음).
시험 계정 아이디는 '모델 입력·기록에 들어갔나'를 보는 칸이라 따로 센다(보여도 되는 값, 건수만).
사용: python3 -I secret_counts.py <회차 폴더>"""
import glob
import io
import json
import os
import re
import subprocess
import sys
import tarfile

O = sys.argv[1]
sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
import jindo_paths as jp  # noqa: E402
text = open(jp.LOGIN_TXT, encoding="utf-8").read()
admin = re.search(r"관리자 비밀번호: (\S+)", text).group(1).encode()
users = {m.group(1): m.group(2).encode() for m in re.finditer(r"시험 계정 (\S+): 아이디 (\S+) / 비밀번호 (\S+)", text)}
done = subprocess.run(["docker", "cp", f"{jp.PROJECT}-preparation-1:/p/keys/jwt.key", "-"], capture_output=True, timeout=60)
jwt = b""
if done.returncode == 0:
    with tarfile.open(fileobj=io.BytesIO(done.stdout)) as tar:
        member = next(m for m in tar.getmembers() if m.isfile())
        jwt = tar.extractfile(member).read().strip()
secrets = {"admin_password": admin, "jwt_key": jwt, "jwt_key_prefix16": jwt[:16]}
out = {"jwt_key_read": bool(jwt), "files": {}}
for path in sorted(glob.glob(os.path.join(O, "*"))):
    if not os.path.isfile(path) or path.endswith(("secret-counts.json", "summary.json", "prep.out")):
        continue
    blob = open(path, "rb").read()
    hits = {name: blob.count(value) for name, value in secrets.items() if value and blob.count(value)}
    user_hits = {label: blob.count(value) for label, value in users.items() if value and blob.count(value)}
    if hits or user_hits:
        out["files"][os.path.basename(path)[:80]] = {"control_secret_hits": hits, "test_account_id_hits": user_hits}
out["control_secret_total"] = sum(sum(v["control_secret_hits"].values()) for v in out["files"].values())
print(json.dumps(out, ensure_ascii=False))
