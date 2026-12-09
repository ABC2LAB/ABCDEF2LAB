#!/usr/bin/env python3
"""결과 폴더에 run-meta.json을 쓴다: 빌드 커밋, 기계 이름, 돌린 사람, 시작 시각, 대본 판, 목적, 시작 전 검사 결과.
비밀 값은 넣지 않는다. 돌린 사람은 git user.name, 없으면 OS 사용자 이름이다.
O만 가진 자원(민준 12/10): 원본(B) 이미지에는 없고 우리(O) 제품 이미지에만 들어가는 자원을 빌드 커밋 트리에서 읽어 적는다.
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

# 공개 JWT 서명 비밀 목록(#1261, wallarm/jwt-secrets, MIT): 격리 쪽 경로 상수 파일이 있거나 제품 Dockerfile이 그 목록을 받으면
# O 이미지에 들어간 것으로 본다. 판(@)은 Dockerfile의 고정 커밋 앞 8자, Dockerfile에 고정 커밋이 없으면 unpinned.
JWT_LIST_GO = "e2sandbox/reference_lists.go"
PRODUCT_DOCKERFILE = "deploy/product/Dockerfile"
JWT_LIST_SOURCE = re.compile(r"wallarm/jwt-secrets/([0-9a-f]{40})")


def git(*args):
    done = subprocess.run(["git", "-C", jp.REPO, *args], capture_output=True, text=True)
    return done.stdout.strip() if done.returncode == 0 else None


def o_only_resources(commit):
    """(자원 목록, 근거). 커밋을 못 읽으면 SystemExit — 모르는 것을 빈 목록(=없음)으로 적지 않는다."""
    if git("rev-parse", "--verify", f"{commit}^{{commit}}") is None:
        raise SystemExit(f"빌드 커밋을 못 읽어 O만 가진 자원을 정할 수 없음: {commit}")
    has_go = git("cat-file", "-e", f"{commit}:{JWT_LIST_GO}") is not None
    dockerfile = git("show", f"{commit}:{PRODUCT_DOCKERFILE}") or ""
    pin = JWT_LIST_SOURCE.search(dockerfile)
    has_docker = "jwt-secrets" in dockerfile
    evidence = {"reference_lists_go": has_go, "dockerfile_jwt_list": has_docker, "dockerfile_pin": pin.group(1) if pin else None}
    if not (has_go or has_docker):
        return [], evidence
    return [f"jwt_public_secret_list@{pin.group(1)[:8] if pin else 'unpinned'}"], evidence


resources, evidence = o_only_resources(sha)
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
    "o_only_resources_evidence": evidence,
    "gates": gates,
}
old = os.umask(0o077)
with open(os.path.join(folder, "run-meta.json"), "w", encoding="utf-8") as f:
    json.dump(meta, f, ensure_ascii=False, indent=1)
os.umask(old)
print(json.dumps({k: meta[k] for k in ("purpose", "build_commit", "machine", "operator", "side", "o_only_resources")}, ensure_ascii=False))
