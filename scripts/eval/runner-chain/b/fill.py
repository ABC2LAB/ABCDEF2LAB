#!/usr/bin/env python3
"""prepare.sh가 부른다: 빌드한 이미지의 내용 ID·경로를 모아 fill.json을 쓴다(공식 회차 절차 4절 6·7번 '채우는 칸', 값에 비밀 없음).
사용: fill.py <ours sha> <baseline sha> <세션 폴더> <키 폴더> <어휘 파일>"""
import json
import subprocess
import sys

ours, base, session, keys, vocabulary = sys.argv[1:]


def iid(ref: str) -> str:
    return subprocess.run(["docker", "image", "inspect", "--format", "{{.Id}}", ref], capture_output=True, text=True, check=True).stdout.strip()


surface = json.load(open(f"{session}/tool-surface.json", encoding="utf-8"))
if not (surface["common"]["mcp_raw_same"] and surface["common"]["mcp_version_same"]):
    raise SystemExit("mcp_not_same")
short = ours[:12]
name = session.rstrip("/").rsplit("/", 1)[1]
date = name.rsplit("-", 1)[1]
fill = {"ours_sha": ours, "baseline_sha": base, "session_name": name, "session_date": date,
        "cli_usage_names": surface["cli_differences"]["baseline_only"],
        "image_ids": {"engine_baseline": iid(f"abc2lab-eval-engine:baseline-{base[:12]}"), "engine_ours": iid(f"abc2lab-eval-engine:ours-{short}"),
                      "engine_db": iid("postgres:16-alpine"), "meter": iid(f"abc2lab-eval-meter:{short}"),
                      "explore_browser": iid(f"abc2lab-explore-browser:{short}"), "product": iid(f"abc2lab-product:{short}"),
                      "fixture": iid(f"abc2lab-product-fixture:{short}")},
        # 대상 폴더마다 다른 칸(runs_root·secrets_env_file·split.manifest_path)은 config.py가 대상 폴더로 바꾼다.
        "paths": {"runs_root": f"{session}/official-unused/runs", "secrets_env_file": f"{session}/eval.secrets.env",
                  "runner_key_path": f"{keys}/runner.key", "findings.vocabulary_path": vocabulary,
                  "split.manifest_path": f"{session}/manifest.json", "path_key_file": f"{keys}/path-{name}/path.key"}}
json.dump(fill, open(f"{session}/fill.json", "w", encoding="utf-8"), indent=1)
print("fill-ok", json.dumps({"session": name, "cli_usage_names": len(fill["cli_usage_names"])}))
