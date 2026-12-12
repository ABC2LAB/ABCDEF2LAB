#!/usr/bin/env python3
"""tests/test_b_config.sh용 가짜 입력(합성 값): fill.json·image-ids.txt·비밀 폴더의 계정 파일. Docker·실제 이미지·실제 계정 없음.
사용: b_config_fixture.py <폴더> [경우]  — 경우: ok(기본) · crapi_image_missing · vampi_image_missing · vampi_one_account · vampi_space_password"""
import json
import os
import sys

out = sys.argv[1]
case = sys.argv[2] if len(sys.argv) > 2 else "ok"
OURS, BASE = "a" * 40, "e53a79fe4df0c95a5b09274de8db321fa038b00b"
# 일부러 눈에 띄는 가짜 비밀번호: 시험이 표준 출력에 안 나오는지 본다
PASSWORDS = {"vampi": "fake-vampi-pw-%d", "crapi": "fake-crapi-pw-%d", "nodegoat": "fake-ng-pw-%d", "juiceshop": "fake-js-pw-%d!"}


def sha(n: int) -> str:
    return "sha256:" + format(n, "x").rjust(64, "0")


def private(path: str, doc) -> None:
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(fd, "w", encoding="utf-8") as f:
        json.dump(doc, f)


session = f"{out}/b-20990101"
keys = f"{out}/keys"
secrets = f"{out}/secrets"
for d in (session, keys, f"{secrets}/b-accounts"):
    os.makedirs(d, exist_ok=True)
fill = {"ours_sha": OURS, "baseline_sha": BASE, "session_name": "b-20990101", "session_date": "20990101",
        "cli_usage_names": ["fake_cli_a", "fake_cli_b"],
        "image_ids": {k: sha(i + 1) for i, k in enumerate(("engine_baseline", "engine_ours", "engine_db", "meter", "explore_browser",
                                                           "product", "fixture"))},
        "paths": {"runs_root": f"{session}/official-unused/runs", "secrets_env_file": f"{session}/eval.secrets.env",
                  "runner_key_path": f"{keys}/runner.key", "findings.vocabulary_path": f"{secrets}/eval/vocabulary.json",
                  "split.manifest_path": f"{session}/manifest.json", "path_key_file": f"{keys}/path-b-20990101/path.key"}}
json.dump(fill, open(f"{session}/fill.json", "w"))
names = ["target(vampi)", "target(crapi-web)", "crapi-postgres", "crapi-mongo", "crapi-mailhog", "crapi-gateway", "crapi-identity",
         "crapi-community", "crapi-workshop", "target(nodegoat)", "nodegoat-mongo", "target(juiceshop)"]
with open(f"{session}/image-ids.txt", "w") as f:
    for i, name in enumerate(names):
        missing = {"crapi_image_missing": "crapi-mongo", "vampi_image_missing": "target(vampi)"}.get(case)
        image_id = "MISSING" if name == missing else sha(100 + i)
        f.write(f"{name} fake/{name.strip('()').replace('(', '-')}:t {image_id}\n")
vampi = {"rh_tester_a": {"username": "rh_tester_a", "password": PASSWORDS["vampi"] % 1},
         "rh_tester_b": {"username": "rh_tester_b", "password": PASSWORDS["vampi"] % 2}}
if case == "vampi_one_account":
    vampi.pop("rh_tester_b")
if case == "vampi_space_password":
    vampi["rh_tester_b"]["password"] = "has space"
private(f"{secrets}/b-accounts/vampi.json", vampi)
private(f"{secrets}/b-accounts/crapi.json", {"crapi_a": {"email": "a@example.test", "password": PASSWORDS["crapi"] % 1, "name": "a"},
                                             "crapi_b": {"email": "b@example.test", "password": PASSWORDS["crapi"] % 2, "name": "b"}})
private(f"{secrets}/nodegoat-accounts.json", {"user1": PASSWORDS["nodegoat"] % 1, "user2": PASSWORDS["nodegoat"] % 2})
# Juice Shop: O 가입 대본과 같은 파일 모양(이메일·비밀번호·보안 답). B 설정은 이메일·비밀번호만 읽는다.
private(f"{secrets}/juiceshop-accounts.json",
        {f"juiceshop_{c}": {"email": f"jindo.tester.{c}.0f0f0f@example.com", "password": PASSWORDS["juiceshop"] % i, "security_answer": f"fake-answer-{c}"}
         for i, c in ((1, "a"), (2, "b"))})
print(session)
