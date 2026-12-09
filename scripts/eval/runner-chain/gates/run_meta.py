#!/usr/bin/env python3
"""결과 폴더에 run-meta.json을 쓴다: 빌드 커밋, 기계 이름, 돌린 사람, 시작 시각, 대본 판, 목적, 시작 전 검사 결과.
비밀 값은 넣지 않는다. 돌린 사람은 git user.name, 없으면 OS 사용자 이름이다.
O만 가진 자원(민준 12/10): 원본(B) 이미지에는 없고 우리(O) 제품 이미지에만 들어가는 자원을 빌드 커밋의 제품 Dockerfile에서 읽어 적는다.
B 회차(--side B, 빌드 커밋 = 짝인 O 커밋)는 같은 목록을 적되 o_only_resources_in_run이 false라 B 쪽엔 없다는 게 보인다.
사용: run_meta.py <결과 폴더> <빌드 커밋> <목적: compare|flowcheck|synth|other> [--side O|B] [검사 결과 JSONL 파일 ...]"""
import datetime
import getpass
import json
import os
import re
import socket
import subprocess
import sys

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
import jindo_paths as jp  # noqa: E402

folder, sha, purpose = sys.argv[1], sys.argv[2], sys.argv[3]
if purpose not in ("compare", "flowcheck", "synth", "other"):
    raise SystemExit("목적은 compare·flowcheck·synth·other")
rest = sys.argv[4:]
side = "O"
if "--side" in rest:
    i = rest.index("--side")
    if i + 1 >= len(rest) or rest[i + 1] not in ("O", "B"):
        raise SystemExit("--side는 O 또는 B")
    side = rest[i + 1]
    del rest[i:i + 2]

# 공개 JWT 서명 비밀 목록(#1261, wallarm/jwt-secrets, MIT). 목록을 이미지에 넣는 건 제품 Dockerfile뿐이다.
# e2sandbox/reference_lists.go는 격리 쪽 경로 상수일 뿐이다(동찬 #1267 리뷰).
# 그래서 Dockerfile의 한 명령(RUN, 줄 이음 포함) 안에 고정 출처 커밋·설치 경로·sha256 확인이 다 있을 때만 목록에 넣는다.
# Dockerfile이 그 목록을 말하는데 하나라도 빠지면 들어갔는지 확정할 수 없다. 그때는 목록을 비우고 o_only_resources_unverified에 적는다.
# Go 파일은 근거 칸에만 남긴다. 판(@)은 고정 커밋 앞 8자다.
JWT_LIST_GO = "e2sandbox/reference_lists.go"
PRODUCT_DOCKERFILE = "deploy/product/Dockerfile"
JWT_LIST_NAME = "jwt_public_secret_list"
JWT_LIST_INSTALL_DIR = "/usr/share/jindo/wordlists"
JWT_LIST_INSTALL_FILE = "jwt-secrets.txt"
JWT_LIST_SOURCE = re.compile(r"wallarm/jwt-secrets/([0-9a-f]{40})")
SHA256_HEX = re.compile(r"\b[0-9a-f]{64}\b")


def git(*args):
    done = subprocess.run(["git", "-C", jp.REPO, *args], capture_output=True, text=True)
    return done.stdout.strip() if done.returncode == 0 else None


def dockerfile_instructions(text):
    """줄 끝 역슬래시로 이은 줄을 한 명령으로 묶는다(고정 출처와 확인이 같은 명령에 있는지 보려고)."""
    out, cur = [], []
    for line in text.splitlines():
        cur.append(line)
        if not line.rstrip().endswith("\\"):
            out.append("\n".join(cur))
            cur = []
    if cur:
        out.append("\n".join(cur))
    return out


def o_only_resources(commit):
    """(자원 목록, 확정 못 한 자원, 근거). 커밋을 못 읽으면 SystemExit — 모르는 것을 빈 목록(=없음)으로 적지 않는다."""
    if git("rev-parse", "--verify", f"{commit}^{{commit}}") is None:
        raise SystemExit(f"빌드 커밋을 못 읽어 O만 가진 자원을 정할 수 없음: {commit}")
    has_go = git("cat-file", "-e", f"{commit}:{JWT_LIST_GO}") is not None
    dockerfile = git("show", f"{commit}:{PRODUCT_DOCKERFILE}") or ""
    mentions = "jwt-secrets" in dockerfile
    block = next((b for b in dockerfile_instructions(dockerfile) if JWT_LIST_SOURCE.search(b)), "")
    pin = JWT_LIST_SOURCE.search(block)
    installs = JWT_LIST_INSTALL_DIR in block and JWT_LIST_INSTALL_FILE in block
    checked = "sha256sum" in block and SHA256_HEX.search(block) is not None
    evidence = {"reference_lists_go": has_go, "dockerfile_jwt_list": mentions, "dockerfile_pin": pin.group(1) if pin else None,
                "dockerfile_install_path": installs, "dockerfile_sha256_check": checked}
    if pin and installs and checked:
        return [f"{JWT_LIST_NAME}@{pin.group(1)[:8]}"], [], evidence
    return [], [JWT_LIST_NAME] if mentions else [], evidence


resources, unverified, evidence = o_only_resources(sha)
gates = []
for path in rest:
    if os.path.exists(path):
        for line in open(path, encoding="utf-8"):
            line = line.strip()
            if line.startswith("{"):
                try:
                    gates.append(json.loads(line))
                except ValueError:
                    pass
meta = {
    "format": "jindo.runner-run-meta/v1",
    "purpose": purpose,
    "build_commit": git("rev-parse", "--verify", f"{sha}^{{commit}}") or sha,
    "build_subject": git("log", "-1", "--format=%s", sha),
    "runner_scripts_commit": git("rev-parse", "HEAD"),
    "runner_scripts_dirty": bool(git("status", "--porcelain", "--", os.path.relpath(jp.HOME, jp.REPO))),
    "machine": socket.gethostname(),
    "operator": git("config", "user.name") or getpass.getuser(),
    "started_at": datetime.datetime.now(datetime.timezone.utc).replace(microsecond=0).isoformat().replace("+00:00", "Z"),
    "project": jp.PROJECT,
    "side": side,
    "o_only_resources": resources,
    "o_only_resources_in_run": side == "O",
    "o_only_resources_unverified": unverified,
    "o_only_resources_evidence": evidence,
    "gates": gates,
}
old = os.umask(0o077)
with open(os.path.join(folder, "run-meta.json"), "w", encoding="utf-8") as f:
    json.dump(meta, f, ensure_ascii=False, indent=1)
os.umask(old)
print(json.dumps({k: meta[k] for k in ("purpose", "build_commit", "machine", "operator", "side", "o_only_resources")}, ensure_ascii=False))
