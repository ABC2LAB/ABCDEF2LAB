#!/usr/bin/env python3
"""원본(B) 세 대상용 러너 설정·사전검사 선언 생성.

공식 회차 절차(docs/evaluation/official-run.md 4절 6·7번)대로 공식 runner.json을 만든 뒤 대상 관련 칸과 회차 목적만 바꾼다.
  - 대상을 고른다(vampi·crapi·nodegoat). 대상별 값은 b/targets.json, 이미지 참조·내용 ID는 image-ids.txt(image_ids.sh가 만든다).
  - 보조 서비스가 있는 대상(crAPI·NodeGoat)은 target_stack을 넣는다(#1173).
  - 시험 계정 문장을 task.description 끝에 붙인다(원본에는 계정 전용 입력이 없다. 12/6 VAmPI 확인 회차와 같은 꼴).
  - 모델: 공식 프로파일 사본에서 모델 식별자만 바꿔 선언을 만든다(--model). 제공자·샘플링은 프로파일 그대로다.
    저장소의 공식 프로파일은 건드리지 않는다(Qwen4로 바꾸는 PR은 샘플링 값이 정해진 뒤, 사용자 12/8).
  - 목적은 wiring_check(확인용 회차: 원문 경로 기록·b-export.json이 켜진다 — #1148 기록 보강). 공식 채점에 섞이지 않는다.
  - 선언 정책 문장(--declared-policy on, D2·감독 D-29, 기본 off): O 체인이 넣는 E③ 선언과 같은 출처의 소유자 전용 조회 틀을 계정 문장 뒤에
    붙인다(b/declared_policy.py). 선언 없는 대상(NodeGoat)은 붙이지 않는다. 켰는지·붙였는지는 <대상 폴더>/declared-policy.json에 남고
    b/run.sh가 run-meta(--declared-policy-in-task)로 옮긴다. O 모델은 선언을 보지 않는다 — 이 비대칭은 평가 프로토콜 §2에 적는다.
계정 값은 출력하지 않는다(설정 파일 0600에만 들어간다).
사용: config.py --tree <저장소 작업 트리> --fill <fill.json> --image-ids <image-ids.txt> --secrets <비밀 폴더>
               --target <vampi|crapi|nodegoat> --out <대상 폴더> --model <모델 식별자> [--request-budget 800] [--time-budget-seconds 3600]
               [--declared-policy on|off]"""
from __future__ import annotations

import argparse
import json
import os
import re
import subprocess
import sys
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import declared_policy  # noqa: E402  같은 폴더(-I는 대본 폴더를 sys.path에 안 넣는다)
PURPOSE = "wiring_check"
PROFILE = "docs/evaluation/profiles/official-split-35b.json"
OFFICIAL_EXAMPLE = "docs/evaluation/runner.official-split.example.json"
# 4절 7번 '경로' 칸만 fill로 바꾼다.
PATH_FIELDS = ("runs_root", "secrets_env_file", "runner_key_path", "findings.vocabulary_path", "split.manifest_path", "path_key_file")
# 12/6 VAmPI 확인 회차의 계정 문장 꼴(제품 목표 문장의 모델 직접 로그인 문장 + 계정 목록).
LOGIN_SENTENCE = (" Workers log in themselves with the registered test accounts (labels: {labels}), using each account's bound credentials;"
                  " the host does not log them in. Registered test accounts: {accounts}.")
MIN_ACCOUNTS = 2


def flat(value, path=""):
    out = {}
    if isinstance(value, dict):
        for key, item in value.items():
            out.update(flat(item, f"{path}.{key}" if path else key))
    else:
        out[path] = value
    return out


def set_path(doc: dict, dotted: str, value) -> None:
    parts = dotted.split(".")
    for part in parts[:-1]:
        doc = doc[part]
    if parts[-1] not in doc:
        raise KeyError(dotted)
    doc[parts[-1]] = value


def write_private(path: Path, doc: dict) -> None:
    if path.exists():
        path.unlink()
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    with os.fdopen(fd, "w", encoding="utf-8") as stream:
        json.dump(doc, stream, ensure_ascii=False, indent=2)


def official_runner(tree: Path, fill: dict) -> dict:
    """4절 7번: 예시를 복사해 '<…>' 칸과 경로 칸만 채운다(예시에는 화면 관찰 로그인 파일 칸이 없다 — B에는 화면이 없다)."""
    text = (tree / OFFICIAL_EXAMPLE).read_text(encoding="utf-8")
    ours, base = fill["ours_sha"], fill["baseline_sha"]
    text = text.replace("<동결 커밋 40자리>", ours).replace("<동결 커밋 12자리>", ours[:12])
    text = text.replace("<세션 이름>", fill["session_name"]).replace("<세션 날짜 YYYYMMDD>", fill["session_date"])
    text = text.replace('"<4절 2번 도구 면 측정의 cli_differences.baseline_only 이름들>"',
                        ", ".join(json.dumps(name) for name in fill["cli_usage_names"]))
    ids = {"<baseline 엔진 이미지 ID>": fill["image_ids"]["engine_baseline"], "<개선 후 엔진 이미지 ID>": fill["image_ids"]["engine_ours"],
           "<엔진 DB 이미지 ID>": fill["image_ids"]["engine_db"], "<계측기 이미지 ID>": fill["image_ids"]["meter"],
           "<탐색 브라우저 이미지 ID>": fill["image_ids"]["explore_browser"], "<제품 이미지 ID>": fill["image_ids"]["product"],
           "<fixture 이미지 ID>": fill["image_ids"]["fixture"]}
    for marker, value in ids.items():
        text = text.replace("sha256:" + marker, value)
    doc = json.loads(text)
    if doc["images"]["engine_baseline"]["ref"] != f"abc2lab-eval-engine:baseline-{base[:12]}":
        raise SystemExit("baseline_ref_mismatch")
    for dotted, value in fill["paths"].items():
        if dotted not in PATH_FIELDS:
            raise SystemExit(f"not_a_path_field:{dotted}")
        set_path(doc, dotted, value)
    left = [p for p, v in flat(doc).items() if isinstance(v, str) and "<" in v]
    if left or "<" in json.dumps(doc["split"]["cli_usage_names"]):
        raise SystemExit(f"unfilled:{left}")
    return doc


def image_ids(path: Path) -> dict[str, tuple[str, str]]:
    """image-ids.txt: '<이름> <참조> <내용 ID>' 줄."""
    out = {}
    for line in path.read_text(encoding="utf-8").splitlines():
        parts = line.split()
        if len(parts) == 3:
            out[parts[0]] = (parts[1], parts[2])
    return out


def accounts(spec: dict, secrets: Path) -> list[tuple[str, str, str]]:
    """(라벨, 아이디, 비밀번호) 목록, 라벨 순서. 값이 비었거나 공백이 들어 있으면 멈춘다(계정 문장이 깨지지 않게)."""
    doc = json.loads((secrets / spec["file"]).read_text(encoding="utf-8"))
    if not isinstance(doc, dict):
        raise SystemExit("accounts_missing_or_malformed")
    if spec["kind"] == "label_objects":
        rows = [(label, (item or {}).get(spec["username_field"]), (item or {}).get(spec["password_field"])) for label, item in doc.items()]
    elif spec["kind"] == "label_passwords":
        rows = [(label, label, password) for label, password in doc.items()]
    else:
        raise SystemExit(f"accounts_kind:{spec['kind']}")
    rows.sort()
    if len(rows) < MIN_ACCOUNTS or any(not all(isinstance(v, str) and v and not re.search(r"\s", v) for v in row) for row in rows):
        raise SystemExit("accounts_missing_or_malformed")
    return rows


def target_runner(official: dict, fill: dict, name: str, target: dict, ids: dict, rows: list) -> tuple[dict, str]:
    doc = json.loads(json.dumps(official))
    if target["image"] not in ids:
        raise SystemExit(f"image_missing:{target['image']}")
    ref, image_id = ids[target["image"]]
    if not image_id.startswith("sha256:"):
        raise SystemExit(f"image_missing:{target['image']}")
    doc["target_image_id"] = image_id
    doc["ports"]["target"] = target["ports_target"]
    doc["observer_path"], doc["observer_format"] = target["observer_path"], "opaque"
    doc["observer_readonly_ref"] = target["observer_readonly_ref"]
    doc["state"] = target["state"]
    if target["stack"]:
        services = {}
        for service in target["stack"]["services"]:
            if service not in ids or not ids[service][1].startswith("sha256:"):
                raise SystemExit(f"image_missing:{service}")
            sref, sid = ids[service]
            services[service] = {"ref": sref, "id": sid}
        doc["target_stack"] = {"compose": target["stack"]["compose"], "services": services}
    doc["purpose"] = PURPOSE
    doc["runs_root"] = fill["target_runs_root"]
    doc["preservation"]["series_ref"] = f"b3-{name}-" + fill["session_date"]
    labels = ", ".join(label for label, _, _ in rows)
    listed = "; ".join(f"{label} (username {user}, password {password})" for label, user, password in rows)
    doc["task"]["description"] = doc["task"]["description"] + LOGIN_SENTENCE.format(labels=labels, accounts=listed)
    # 러너의 작업 글 대상 검사(task_request)는 URL 밖 도메인 꼴 글을 거부한다. crAPI 계정 아이디는 이메일이라 그대로면
    # task_target_mismatch로 멈춘다(12/10 밤 B crAPI). 여기 넣은 아이디만 그 검사에서 글자 그대로 뺀다(12/10 감독 결정).
    doc["task_account_ids"] = sorted({user for _, user, _ in rows})
    return doc, ref


def local_profile(tree: Path, out: Path, target_ref: str, model: str, requests: int, seconds: int) -> Path:
    """공식 프로파일 사본: 대상 이미지·모델 식별자·요청/시간 상한만 바꾼다(제공자·샘플링은 그대로).
    상한은 제품(O) 실제 회차 조건(요청 800·3600초)과 같게 맞춘다 — 12/6 VAmPI 확인 회차도 800·3600이었다."""
    profile = json.loads((tree / PROFILE).read_text(encoding="utf-8"))
    env = profile["environment"]
    before = {k: env[k] for k in ("target_image", "request_budget", "time_budget_seconds")}
    before["model"] = env["llm"]["model"]
    env["target_image"], env["llm"]["model"] = target_ref, model
    env["request_budget"], env["time_budget_seconds"] = requests, seconds
    path = out / "profile.local.json"
    write_private(path, profile)
    print("profile:", json.dumps({"from": PROFILE, "model": f"{before['model']} → {model}", "provider": env["llm"].get("provider"),
                                  "temperature": env.get("temperature"), "sampling": env.get("sampling"), "seed": env.get("seed"),
                                  "request_budget": f"{before['request_budget']} → {requests}",
                                  "time_budget_seconds": f"{before['time_budget_seconds']} → {seconds}",
                                  "target_image": f"{before['target_image']} → {target_ref}"}, ensure_ascii=False))
    return path


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--tree", type=Path, required=True)
    parser.add_argument("--fill", type=Path, required=True)
    parser.add_argument("--image-ids", type=Path, required=True)
    parser.add_argument("--secrets", type=Path, required=True)
    parser.add_argument("--target", required=True)
    parser.add_argument("--out", type=Path, required=True)
    parser.add_argument("--model", required=True)
    parser.add_argument("--request-budget", type=int, default=800)
    parser.add_argument("--time-budget-seconds", type=int, default=3600)
    parser.add_argument("--declared-policy", choices=("on", "off"), default="off")
    a = parser.parse_args()
    targets = json.loads((HERE / "targets.json").read_text(encoding="utf-8"))
    if a.target not in targets or a.target.startswith("_"):
        raise SystemExit(f"unknown_target:{a.target}")
    target = targets[a.target]
    fill = json.loads(a.fill.read_text(encoding="utf-8"))
    rows = accounts(target["accounts"], a.secrets)
    a.out.mkdir(mode=0o700, parents=True, exist_ok=True)
    # 대상 폴더마다 비밀·manifest·회차 폴더가 따로다(run.sh가 그 폴더에 만들고 지운다).
    fill = dict(fill, target_runs_root=str(a.out / "runs"))
    fill["paths"] = dict(fill["paths"], **{"secrets_env_file": str(a.out / "eval.secrets.env"), "split.manifest_path": str(a.out / "manifest.json")})
    (a.out / "runs").mkdir(mode=0o700, exist_ok=True)
    official = official_runner(a.tree, fill)
    runner, target_ref = target_runner(official, fill, a.target, target, image_ids(a.image_ids), rows)
    # D2(감독 D-29): 선언 정책 문장. 켰어도 선언이 없는 대상이면 붙이지 않고 in_task=false로 남긴다.
    reads = declared_policy.owner_only_reads(a.target) if a.declared_policy == "on" else []
    runner["task"]["description"] += declared_policy.sentence(reads)
    write_private(a.out / "declared-policy.json", {"enabled": a.declared_policy == "on", "target": a.target, "reads": reads,
                                                   "in_task": bool(reads), "source": "b/declared_policy.py"})
    print("declared_policy:", json.dumps({"enabled": a.declared_policy == "on", "in_task": bool(reads), "reads": len(reads)}))
    profile = local_profile(a.tree, a.out, target_ref, a.model, a.request_budget, a.time_budget_seconds)
    done = subprocess.run([sys.executable, "-I", "-B", "scripts/eval/official_preflight.py", str(profile), "--baseline-sha", fill["baseline_sha"],
                           "--ours-sha", fill["ours_sha"], "--out", str(a.out / "preflight.json")], cwd=a.tree, capture_output=True, text=True)
    if done.returncode != 0:
        print("preflight_failed", (done.stderr or done.stdout).strip()[-600:])
        return 1
    write_private(a.out / "runner.json", runner)
    shown = {k: v for k, v in flat(runner).items() if k.split(".")[0] in ("target_image_id", "ports", "observer_path", "observer_format",
             "observer_readonly_ref", "state", "target_stack", "purpose", "runs_root") and not k.startswith("ports.") or k == "ports.target"}
    print("runner:", json.dumps(shown, ensure_ascii=False))
    print("accounts:", json.dumps({"labels": [label for label, _, _ in rows], "description_chars": len(runner["task"]["description"])}))
    # 러너 설정·선언 검사 + B 계획(plan_run)이 서는지(보조 서비스 overlay 포함). 키 파일·이미지 실물 확인은 준비 대본이 한다.
    check = ("import sys, json; sys.path.insert(0, 'scripts/eval');"
             "from runner_config import load_runner_config, plan_run; from preflight import load_preflight, check_preflight;"
             f"c = load_runner_config({str(a.out / 'runner.json')!r}); p = load_preflight({str(a.out / 'preflight.json')!r}); check_preflight(p);"
             "plan = plan_run(c, p, 'baseline', 'b3-check');"
             "print('config-ok', json.dumps({'compose_files': [str(f).rsplit('/', 1)[1] for f in plan.compose_files],"
             " 'model': plan.compose_env.get('ARTEX_LLM_MODEL'), 'target_image': plan.compose_env.get('EVAL_TARGET_IMAGE'),"
             " 'request_budget': p['baseline']['request_budget'], 'time_budget_seconds': p['baseline']['time_budget_seconds']}))")
    done = subprocess.run([sys.executable, "-I", "-B", "-c", check], cwd=a.tree, capture_output=True, text=True)
    print(done.stdout.strip() or done.stderr.strip()[-900:])
    return 0 if done.returncode == 0 else 1


if __name__ == "__main__":
    sys.exit(main())
