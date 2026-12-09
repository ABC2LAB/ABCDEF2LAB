#!/usr/bin/env python3
"""tests/test_b_target_images.sh의 가짜 docker. 진짜 Docker를 부르지 않는다.
상태는 $FAKE_DIR: images.txt(있는 이미지 참조), calls.jsonl(부른 인자·표준 입력 유무), 받은 Dockerfile·compose 사본.
FAIL에 든 이름(쉼표로 여럿)으로 실패를 흉내 낸다: vampi_seed, vampi_check, crapi_signup, crapi_vehicle, crapi_check(A 차량 0),
crapi_check_login(확인 단계 로그인 401), pg_empty, compose_up,
build:<참조 조각>. BUSY=1이면 내 compose 프로젝트에 컨테이너가 있는 것처럼 답한다."""
import hashlib
import json
import os
import shutil
import sys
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


if args[:2] == ["image", "inspect"]:
    ref = args[-1]
    if ref in images:
        print("sha256:" + hashlib.sha256(ref.encode()).hexdigest())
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
if args[0] in ("run", "rm"):
    print("cid0" if args[0] == "run" else "")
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
    code = args[-1] if args[-2] == "-c" else ""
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
