#!/usr/bin/env python3
"""결과 폴더에 run-meta.json을 쓴다: 빌드 커밋, 기계 이름, 돌린 사람, 시작 시각, 대본 판, 목적, 시작 전 검사 결과.
비밀 값은 넣지 않는다. 돌린 사람은 git user.name, 없으면 OS 사용자 이름이다.
O만 가진 자원(민준 12/10): 원본(B) 이미지에는 없고 우리(O) 제품 이미지에만 들어가는 자원을 빌드 커밋의 제품 Dockerfile에서 읽어 적는다.
B 회차(--side B, 빌드 커밋 = 짝인 O 커밋)는 같은 목록을 적되 o_only_resources_in_run이 false라 B 쪽엔 없다는 게 보인다.
정책 질문 대본 답(--declared-policy-answer, 결정안 unauthenticated-owner-data-decision §6): 러너 대본이 선언에 있는 종류의 정책 질문에
선언과 같은 답을 넣는 회차라는 표시(declared_policy_answer: true). 12/10 민준은 흐름 확인용에서만 받았고, D2(감독 D-29, 12/11)부터
비교 회차(compare)에서도 받는다(합성·그 밖 목적에서는 여전히 멈춘다). O 회차만 받는다.
B 작업 글의 선언 정책 문장(--declared-policy-in-task, D2): 원본(B) 작업 글 끝에 O 선언과 같은 소유자 전용 종류의 조회 틀을 붙인 회차라는
표시. B 회차(--side B)만 받는다.
같은 선언 정책을 받는 경로(감독 D-29·민준 확인, 평가 프로토콜 §2 '선언된 차이'): O는 정책 질문 답으로 받아 E③ 확인(후속 검토)에 쓰고
모델은 보지 않는다. B는 선언 정책 문장을 켠 회차에 같은 내용을 작업 글로 미리 받아 모델이 읽는다. declaration_in_model_input·declaration_use 칸.
검증 전용 특권 계정(--verification-only-account <대상>:<라벨>:<제품 역할>:<대상 쪽 역할>:<시점>, D3·감독 D-31·D-34, 대상마다 하나): O 회차가
E③ 프로그램 실행에만 쓰는 계정. 대상 쪽 역할 이름(예: 정비사)과 제품 역할 진술 값(admin)의 대응, 진술 시점(before_initial = 최초 회차
전, 대상 상태를 안 바꾸는 시드 계정 · after_initial = 최초 회차 뒤·후보 고르기 전에 대상에 새로 만듦)을 같이 남긴다. O 회차만 받는다.
사용: run_meta.py <결과 폴더> <빌드 커밋> <목적: compare|flowcheck|synth|other> [--side O|B] [--declared-policy-answer]
      [--declared-policy-in-task] [--verification-only-account <대상>:<라벨>:<제품 역할>:<대상 쪽 역할>:<시점> ...] [검사 결과 JSONL 파일 ...]"""
import datetime
import getpass
import json
import os
import re
import shlex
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
declared_policy_answer = "--declared-policy-answer" in rest
if declared_policy_answer:
    rest.remove("--declared-policy-answer")
    if purpose not in ("compare", "flowcheck"):
        raise SystemExit("--declared-policy-answer는 목적 compare·flowcheck에서만(D2, 감독 D-29)")
    if side != "O":
        raise SystemExit("--declared-policy-answer는 O 회차에서만(B에는 정책 질문이 없다)")
declared_policy_in_task = "--declared-policy-in-task" in rest
if declared_policy_in_task:
    rest.remove("--declared-policy-in-task")
    if side != "B":
        raise SystemExit("--declared-policy-in-task는 B 회차(--side B)에서만(O 모델은 선언을 보지 않음)")
# D3(감독 D-31): 검증 전용 특권 계정. 대상마다 <대상>:<라벨>:<제품 역할>:<대상 쪽 역할> 하나. 모델 실행에는 안 실리고 E③ 프로그램
# 실행(후속 검토·이행점검)에만 결속된다. B에는 E③가 없어 이 계정이 없다(평가 프로토콜 §2 '선언된 차이').
verification_only_accounts = []
while "--verification-only-account" in rest:
    i = rest.index("--verification-only-account")
    parts = rest[i + 1].split(":") if i + 1 < len(rest) else []
    if len(parts) != 5 or not all(re.fullmatch(r"[A-Za-z0-9_.-]{1,64}", p) for p in parts) or parts[4] not in ("before_initial", "after_initial"):
        raise SystemExit("--verification-only-account는 <대상>:<라벨>:<제품 역할>:<대상 쪽 역할>:<before_initial|after_initial>")
    if side != "O":
        raise SystemExit("--verification-only-account는 O 회차에서만(B에는 E③가 없다)")
    if any(a["target"] == parts[0] for a in verification_only_accounts):
        raise SystemExit("--verification-only-account는 대상마다 하나")
    verification_only_accounts.append({"target": parts[0], "label": parts[1], "product_role": parts[2], "target_role": parts[3],
                                       "declared": parts[4], "model_input": False, "use": "e3_program_runs"})
    del rest[i:i + 2]
# 감독 D-29: 선언이 모델 입력에 들어가는지와 어디에 쓰이는지(평가 프로토콜 §2 '선언된 차이').
if side == "O":
    declaration_in_model_input, declaration_use = False, "e3_verification_only"
else:
    declaration_in_model_input = declared_policy_in_task
    declaration_use = "task_text" if declared_policy_in_task else "none"

# 공개 JWT 서명 비밀 목록(#1261, wallarm/jwt-secrets, MIT). 목록을 이미지에 넣는 건 제품 Dockerfile뿐이다.
# e2sandbox/reference_lists.go는 격리 쪽 경로 상수일 뿐이다(동찬 #1267 리뷰).
# 그래서 Dockerfile의 한 명령(RUN, 줄 이음 포함) 안에서 다음이 모두 맞을 때만 목록에 넣는다.
# 고정 출처 커밋에서 목록 파일(jwt.secrets.list)을 내려받은 그 경로가 ① 고정 해시와 짝지어 `sha256sum -c`로 검사되고
# ② 설치 경로의 jwt-secrets.txt로 놓인다. 같은 명령에 다른 파일(LICENSE 등)의 해시만 있으면 맞지 않는다(동찬 #1267 두 번째 리뷰).
# Dockerfile이 그 목록을 말하는데 하나라도 빠지면 들어갔는지 확정할 수 없다. 그때는 목록을 비우고 o_only_resources_unverified에 적는다.
# Go 파일은 근거 칸에만 남긴다. 판(@)은 고정 커밋 앞 8자다.
JWT_LIST_GO = "e2sandbox/reference_lists.go"
PRODUCT_DOCKERFILE = "deploy/product/Dockerfile"
JWT_LIST_NAME = "jwt_public_secret_list"
JWT_LIST_INSTALL_DIR = "/usr/share/jindo/wordlists"
JWT_LIST_INSTALL_FILE = "jwt-secrets.txt"
JWT_LIST_REMOTE_FILE = "jwt.secrets.list"
JWT_LIST_SOURCE = re.compile(r"wallarm/jwt-secrets/([0-9a-f]{40})")
SHA256_HEX = re.compile(r"[0-9a-f]{64}")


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


def shell_segments(block):
    """명령 하나를 셸 명령 단위(; · && · 줄바꿈, 따옴표 안은 안 자름)로 나눠 단어 목록으로. 파이프(|)는 같은 단위에 둔다.
    못 나누는 단위(따옴표가 안 닫힘)는 버린다 — 버린 단위로는 무엇도 확인되지 않아 목록에 안 들어간다."""
    text = re.sub(r"\\\n", " ", block)
    parts, cur, quote, i = [], [], None, 0
    while i < len(text):
        ch = text[i]
        if quote:
            quote = None if ch == quote else quote
            cur.append(ch)
        elif ch in "'\"":
            quote = ch
            cur.append(ch)
        elif ch in ";\n" or text.startswith("&&", i):
            parts.append("".join(cur))
            cur = []
            i += 1 if text.startswith("&&", i) else 0
        else:
            cur.append(ch)
        i += 1
    parts.append("".join(cur))
    out = []
    for p in parts:
        try:
            words = shlex.split(p)
        except ValueError:
            continue
        if words:
            out.append(words)
    return out


def list_download_path(segments):
    """고정 출처의 jwt.secrets.list를 curl -o / --output(또는 wget -O)로 받은 경로. 없으면 None."""
    for w in segments:
        if not any(x in ("curl", "wget") for x in w) or not any(JWT_LIST_REMOTE_FILE in x for x in w):
            continue
        for flag in ("-o", "--output", "-O"):
            if flag in w and w.index(flag) + 1 < len(w):
                return w[w.index(flag) + 1]
    return None


def list_hash_checked(segments, path):
    """그 경로가 고정 해시와 짝지어 `sha256sum -c`로 검사되는지(해시 바로 다음 단어가 그 경로, 또는 '해시  경로' 한 단어)."""
    for w in segments:
        if "sha256sum" not in w or not ({"-c", "--check"} & set(w[w.index("sha256sum"):])):
            continue
        for a, b in zip(w, w[1:]):
            if SHA256_HEX.fullmatch(a) and b == path:
                return True
        if any(re.fullmatch(rf"{SHA256_HEX.pattern}\s+\*?{re.escape(path)}", x) for x in w):
            return True
    return False


def list_installed(segments, path):
    """받은 그 경로가 설치 경로(/usr/share/jindo/wordlists/jwt-secrets.txt)로 놓이는지.
    같은 단위에 받은 경로와 설치 경로가 같이 있어야 한다. 같은 명령의 `이름=값` 대입(dir=… 등)을 펼쳐 비교한다."""
    assigns = {}
    for w in segments:
        for x in w:
            m = re.fullmatch(r"([A-Za-z_]\w*)=(.*)", x)
            if m:
                assigns[m.group(1)] = m.group(2)

    def expand(x):
        return re.sub(r"\$\{?([A-Za-z_]\w*)\}?", lambda m: assigns.get(m.group(1), m.group(0)), x)
    target = f"{JWT_LIST_INSTALL_DIR}/{JWT_LIST_INSTALL_FILE}"
    return any(any(expand(x) == expand(path) for x in w) and any(expand(x) == target for x in w) for w in segments)


def o_only_resources(commit):
    """(자원 목록, 확정 못 한 자원, 근거). 커밋을 못 읽으면 SystemExit — 모르는 것을 빈 목록(=없음)으로 적지 않는다."""
    if git("rev-parse", "--verify", f"{commit}^{{commit}}") is None:
        raise SystemExit(f"빌드 커밋을 못 읽어 O만 가진 자원을 정할 수 없음: {commit}")
    has_go = git("cat-file", "-e", f"{commit}:{JWT_LIST_GO}") is not None
    dockerfile = git("show", f"{commit}:{PRODUCT_DOCKERFILE}") or ""
    mentions = "jwt-secrets" in dockerfile
    block = next((b for b in dockerfile_instructions(dockerfile) if JWT_LIST_SOURCE.search(b)), "")
    pin = JWT_LIST_SOURCE.search(block)
    segments = shell_segments(block)
    path = list_download_path(segments)
    checked = path is not None and list_hash_checked(segments, path)
    installs = path is not None and list_installed(segments, path)
    evidence = {"reference_lists_go": has_go, "dockerfile_jwt_list": mentions, "dockerfile_pin": pin.group(1) if pin else None,
                "dockerfile_list_download": path is not None, "dockerfile_install_path": installs, "dockerfile_sha256_check": checked}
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
    "declared_policy_answer": declared_policy_answer,
    "declared_policy_in_task": declared_policy_in_task,
    "declaration_in_model_input": declaration_in_model_input,
    "declaration_use": declaration_use,
    "verification_only_accounts": verification_only_accounts,
    "gates": gates,
}
old = os.umask(0o077)
with open(os.path.join(folder, "run-meta.json"), "w", encoding="utf-8") as f:
    json.dump(meta, f, ensure_ascii=False, indent=1)
os.umask(old)
print(json.dumps({k: meta[k] for k in ("purpose", "build_commit", "machine", "operator", "side", "o_only_resources",
                                       "declared_policy_answer", "declared_policy_in_task", "declaration_in_model_input",
                                       "verification_only_accounts")},
                 ensure_ascii=False))
