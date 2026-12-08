#!/usr/bin/env python3
"""b/run.sh가 회차 시작 때 부른다: 대상 폴더에 eval.secrets.env(엔진 관리자·DB 비밀번호는 새로 만들고, 모델 키는 키 파일에서)와
admin.password를 0600으로 쓴다. 값은 출력하지 않는다. run.sh가 끝날 때(정상·멈춤 모두) 지운다.
사용: session_secrets.py <대상 폴더> <모델 키 파일>"""
import os
import secrets
import sys

TOKEN_BYTES = 24
folder, key_file = sys.argv[1:]


def write(path: str, data: str) -> None:
    if os.path.exists(path):
        os.remove(path)
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    with os.fdopen(fd, "w") as stream:
        stream.write(data)


key = open(key_file, encoding="utf-8").read().strip()
if not key:
    raise SystemExit("key_file_empty")
admin = secrets.token_urlsafe(TOKEN_BYTES)
write(f"{folder}/eval.secrets.env",
      f"EVAL_ENGINE_ADMIN_PASSWORD={admin}\nEVAL_ENGINE_DB_PASSWORD={secrets.token_urlsafe(TOKEN_BYTES)}\nEVAL_LLM_API_KEY={key}\n")
write(f"{folder}/admin.password", admin + "\n")
print("secrets ready")
