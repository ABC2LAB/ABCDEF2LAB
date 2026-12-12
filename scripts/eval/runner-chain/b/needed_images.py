#!/usr/bin/env python3
"""원본(B) 준비에서 고른 대상이 쓰는 이미지만 있는지 본다(감독 D-62): 대상 설정(b/targets.json)의 image와 stack.services 이름을
image_ids.sh 출력(<이름> <참조> <내용 ID 또는 MISSING>)에서 찾는다. 안 고른 대상의 이미지는 없어도 된다(예: Juice Shop 파생 이미지를
아직 안 만든 기계에서 VAmPI·crAPI만 준비할 때).
사용: needed_images.py <targets.json> <image-ids.txt> <대상 ...>
종료: 0 전부 있음 · 1 빠진 것 있음(이름을 한 줄씩) · 2 모르는 대상·쓰는 법"""
import json
import sys


def needed(targets: dict, names: list[str]) -> list[str]:
    out = []
    for name in names:
        t = targets.get(name)
        if not isinstance(t, dict) or name.startswith("_"):
            raise KeyError(name)
        out.append(t["image"])
        out.extend((t.get("stack") or {}).get("services") or [])
    return out


def main(argv: list[str]) -> int:
    if len(argv) < 3:
        print("사용: needed_images.py <targets.json> <image-ids.txt> <대상 ...>")
        return 2
    targets = json.load(open(argv[0], encoding="utf-8"))
    ids = {}
    for line in open(argv[1], encoding="utf-8"):
        parts = line.split()
        if len(parts) == 3:
            ids[parts[0]] = parts[2]
    try:
        want = needed(targets, argv[2:])
    except KeyError as e:
        print(f"unknown_target:{e.args[0]}")
        return 2
    missing = [n for n in want if not ids.get(n, "MISSING").startswith("sha256:")]
    for n in missing:
        print(f"MISSING {n}")
    print(json.dumps({"targets": argv[2:], "needed": len(want), "missing": len(missing)}))
    return 1 if missing else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
