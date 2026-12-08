#!/usr/bin/env python3
"""결과 폴더에 run-meta.json을 쓴다: 빌드 커밋, 기계 이름, 돌린 사람, 시작 시각, 대본 판, 목적, 시작 전 검사 결과.
비밀 값은 넣지 않는다. 돌린 사람은 git user.name, 없으면 OS 사용자 이름이다.
사용: run_meta.py <결과 폴더> <빌드 커밋> <목적: compare|flowcheck|synth|other> [검사 결과 JSONL 파일 ...]"""
import datetime
import getpass
import json
import os
import socket
import subprocess
import sys

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
import jindo_paths as jp  # noqa: E402

folder, sha, purpose = sys.argv[1], sys.argv[2], sys.argv[3]
if purpose not in ("compare", "flowcheck", "synth", "other"):
    raise SystemExit("목적은 compare·flowcheck·synth·other")


def git(*args):
    done = subprocess.run(["git", "-C", jp.REPO, *args], capture_output=True, text=True)
    return done.stdout.strip() if done.returncode == 0 else None


gates = []
for path in sys.argv[4:]:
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
    "gates": gates,
}
old = os.umask(0o077)
with open(os.path.join(folder, "run-meta.json"), "w", encoding="utf-8") as f:
    json.dump(meta, f, ensure_ascii=False, indent=1)
os.umask(old)
print(json.dumps({k: meta[k] for k in ("purpose", "build_commit", "machine", "operator")}, ensure_ascii=False))
