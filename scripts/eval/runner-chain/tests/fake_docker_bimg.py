#!/usr/bin/env python3
"""tests/test_b_target_images.sh의 가짜 docker. 진짜 Docker를 부르지 않는다.
상태는 $FAKE_DIR: images.txt(있는 이미지 참조), calls.jsonl(부른 인자·표준 입력 유무), 받은 Dockerfile·compose 사본.
FAIL에 든 이름(쉼표로 여럿)으로 실패를 흉내 낸다: vampi_seed, vampi_check, crapi_signup, crapi_vehicle, crapi_check(A 차량 0),
crapi_check_login(확인 단계 로그인 401), pg_empty, compose_up,
build:<참조 조각>. BUSY=1이면 내 compose 프로젝트에 컨테이너가 있는 것처럼 답한다.
Juice Shop(감독 D-62·D-64): create·cp(<이름>:<경로> - → $FAKE_DIR/juice-users.yml을 tar로)·image inspect 라벨(빌드한 Dockerfile의 LABEL)·
exec node -e(install/juiceshop_js.SCRIPT 흉내: 그 컨테이너 이미지에 구운 users.yml에서 이메일·비밀번호·역할을 맞춰 본다, 가입이면 늘 성공).
FAIL: juice_cp(cp 실패) · juice_check(확인 로그인 401) · juice_label(라벨이 다른 값으로 읽힘) · juice_register(가입 400)."""
import hashlib
import io
import json
import os
import re
import shutil
import sys
import tarfile
from pathlib import Path

D = Path(os.environ["FAKE_DIR"])
FAIL = set(filter(None, os.environ.get("FAIL", "").split(",")))
args = sys.argv[1:]
joined = " ".join(args)
stdin = sys.stdin.buffer.read() if args[:1] == ["exec"] and "-i" in args else b""
with open(D / "calls.jsonl", "a", encoding="utf-8") as f:
    # 컨테이너 안 코드는 길어서 앞 표식 줄만 남긴다
    shown = [a.splitlines()[0] if "\n" in a else a for a in args]
    f.write(json.dumps({"args": shown, "stdin": bool(stdin)}, ensure_ascii=False) + "\n")
images_txt = D / "images.txt"
images = set(images_txt.read_text().split()) if images_txt.exists() else set()


def add_image(ref):
    images.add(ref)
    images_txt.write_text("\n".join(sorted(images)) + "\n")


def safe(ref):
    return ref.replace("/", "_").replace(":", "_")


def image_id(ref):
    return "sha256:" + hashlib.sha256(ref.encode()).hexdigest()


def load(name, default):
    f = D / name
    return json.loads(f.read_text()) if f.exists() else default


def by_ref_or_id(ref):
    return ref if ref in images else next((r for r in images if image_id(r) == ref), None)


if args[:2] == ["image", "inspect"] and "Labels" in joined:
    ref = by_ref_or_id(args[-1])
    if ref is None:
        print("Error: No such image", file=sys.stderr)
        sys.exit(1)
    labels = load("labels.json", {}).get(ref, {})
    if "juice_label" in FAIL:
        labels = {k: "0" * 64 for k in labels}
    if "{{json" in args[args.index("--format") + 1]:
        print(json.dumps(labels or None))
    else:
        key = re.search(r'"([^"]+)"', args[args.index("--format") + 1]).group(1)
        print(labels.get(key, ""))
    sys.exit(0)

if args[:2] == ["image", "inspect"]:
    ref = args[-1]
    if ref in images:
        print(image_id(ref))
        sys.exit(0)
    print("Error: No such image", file=sys.stderr)
    sys.exit(1)
if args[:2] == ["image", "rm"]:
    images.discard(args[-1])
    images_txt.write_text("\n".join(sorted(images)) + "\n")
    sys.exit(0)
if args[0] == "build":
    tag, ctx = args[args.index("-t") + 1], Path(args[-1])
    if any(f.startswith("build:") and f[6:] in tag for f in FAIL):
        sys.exit(1)
    shutil.copy(ctx / "Dockerfile", D / f"Dockerfile-{safe(tag)}")
    if (ctx / "users.yml").exists():
        shutil.copy(ctx / "users.yml", D / f"users-{safe(tag)}.yml")
    labels = load("labels.json", {})
    labels[tag] = dict(re.findall(r'^LABEL ([\w.]+)="([^"]*)"$', (ctx / "Dockerfile").read_text(), re.M))
    (D / "labels.json").write_text(json.dumps(labels))
    (D / f"context-{safe(tag)}.txt").write_text("\n".join(sorted(str(p.relative_to(ctx)) for p in ctx.rglob("*"))) + "\n")
    add_image(tag)
    print("sha256:" + hashlib.sha256(tag.encode()).hexdigest())
    sys.exit(0)
if args[0] == "commit":
    add_image(args[-1])
    sys.exit(0)
if args[0] == "ps":
    print("abc123" if os.environ.get("BUSY") == "1" else "")
    sys.exit(0)
if args[0] in ("run", "create"):
    containers = load("containers.json", {})
    containers[args[args.index("--name") + 1]] = args[-1]
    (D / "containers.json").write_text(json.dumps(containers))
    print("cid0")
    sys.exit(0)
if args[0] == "rm":
    sys.exit(0)
if args[0] == "cp":
    if "juice_cp" in FAIL or not (D / "juice-users.yml").exists():
        sys.exit(1)
    buf = io.BytesIO()
    with tarfile.open(fileobj=buf, mode="w") as tar:
        data = (D / "juice-users.yml").read_bytes()
        info = tarfile.TarInfo(args[1].rsplit("/", 1)[1])
        info.size = len(data)
        tar.addfile(info, io.BytesIO(data))
    sys.stdout.buffer.write(buf.getvalue())
    sys.exit(0)
if args[0] == "compose":
    file = Path(args[args.index("-f") + 1])
    action = next(a for a in args[args.index("-f") + 2:] if not a.startswith("-"))
    if action == "up":
        n = len(list(D.glob("compose-up-*.json")))
        shutil.copy(file, D / f"compose-up-{n}.json")
        if "compose_up" in FAIL:
            sys.exit(1)
    sys.exit(0)
if args[0] == "exec":
    name = args[2]
    code = args[-1] if args[-2] in ("-c", "-e") else ""
    if code.startswith("// jindo:juiceshop-accounts"):
        import yaml
        cfg = json.loads(stdin)
        image = load("containers.json", {}).get(name)
        users_file = D / f"users-{safe(image)}.yml" if image else None
        baked = yaml.safe_load(users_file.read_text()) if users_file and users_file.exists() else []
        out = {"ready": True, "accounts": {}}
        if cfg["register"]:
            out.update(security_questions=200, question=True)
        for label, a in cfg["accounts"].items():
            row = {}
            if cfg["register"]:
                ok = "juice_register" not in FAIL
                row.update(register=201 if ok else 400, user_id=ok)
                if ok:
                    row["security_answer"] = 201
                found = {"email": a["email"], "password": a["password"], "role": "customer"} if ok else None
            else:
                found = next((u for u in baked if u.get("email") == a["email"] and u.get("password") == a["password"]), None)
            if "juice_check" in FAIL:
                found = None
            row.update(login=200 if found else 401, token=bool(found))
            if found:
                row.update(token_email_matches=True, role_matches=found.get("role") == cfg["role"], identity=200, identity_email_matches=True)
            out["accounts"][label] = row
        print(json.dumps(out))
        sys.exit(0)
    if code.startswith("# jindo-bimg:vampi"):
        cfg = json.loads(stdin)
        bad = ("vampi_check" in FAIL and name.endswith("-check")) or ("vampi_seed" in FAIL and not name.endswith("-check"))
        out = {}
        for label in cfg["accounts"]:
            row = {"register": 200} if cfg["register"] else {}
            row.update(login=401 if bad else 200, token=not bad)
            out[label] = row
        print(json.dumps(out))
        sys.exit(0)
    if code.startswith("# jindo-bimg:crapi"):
        cfg = json.loads(stdin)
        out = {}
        for i, label in enumerate(cfg["accounts"]):
            bad = ("crapi_signup" in FAIL and cfg["signup"]) or ("crapi_check_login" in FAIL and not cfg["signup"])
            row = {"signup": 200} if cfg["signup"] else {}
            row.update(login=401 if bad else 200, token=not bad)
            if cfg["vehicles"]:
                row["vehicles"] = 0 if ("crapi_check" in FAIL or i) else 1
            out[label] = row
        print(json.dumps(out))
        sys.exit(0)
    if "contact_mechanic" in code:   # chain/crapi_vehicle.py
        ok = "crapi_vehicle" not in FAIL
        print(json.dumps({"vehicles_after": {"count": 1 if ok else 0}, "report_id_found": ok, "report_read_a": {"status": 200}}))
        sys.exit(0)
    if "pg_dump" in joined:
        sys.stdout.buffer.write(b"" if "pg_empty" in FAIL else b"-- fake dump\n")
        sys.exit(0)
    if "mongodump" in joined:
        sys.stdout.buffer.write(b"fake-archive")
        sys.exit(0)
print("fake docker: 모르는 명령 " + joined[:200], file=sys.stderr)
sys.exit(1)
