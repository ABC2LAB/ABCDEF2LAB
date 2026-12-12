#!/usr/bin/env python3
"""원본(B) Juice Shop 이미지에 구운 시험 계정이 제품 회차(O)가 가입 API로 만드는 계정과 같은지(이메일·역할·비밀번호) 본다(감독 D-64).
O(install/prep_juiceshop.py)와 B 이미지(b/target_images.py juiceshop)는 둘 다 $JINDO_SECRETS/juiceshop-accounts.json으로 만들고, 만든 뒤
같은 확인 대본(install/juiceshop_js.py: 로그인 → 비밀번호, 신원·토큰 email → 이메일, 토큰 role → customer)을 통과해야 한다.
여기서는 B 이미지 라벨의 계정 지문(빌드 때 그 파일에서 계산)이 지금 그 파일의 지문과 같은지만 본다 — 빌드 뒤 자격 파일이 바뀌었으면 어긋난다.
값·지문은 출력하지 않는다(일치 여부만). Docker는 image inspect만(컨테이너를 만들지 않는다).
사용: juiceshop_accounts_match.py <이미지 참조 또는 내용 ID> [--out <json>]
종료: 0 일치 · 1 어긋남(라벨 없음 포함) · 2 이미지·자격 파일을 못 읽음"""
import json
import os
import subprocess
import sys
from pathlib import Path

HOME = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(HOME))
sys.path.insert(0, str(HOME / "install"))
import jindo_paths as jp  # noqa: E402
import juiceshop_js as js  # noqa: E402


def image_label(ref: str) -> str | None:
    done = subprocess.run(["docker", "image", "inspect", "--format", "{{json .Config.Labels}}", ref],
                          capture_output=True, text=True, timeout=60)
    if done.returncode != 0:
        return None
    try:
        labels = json.loads(done.stdout.strip() or "null") or {}
    except ValueError:
        return None
    return labels.get(js.LABEL, "") if isinstance(labels, dict) else ""


def main(argv: list[str]) -> int:
    if not argv or argv[0].startswith("-") or (len(argv) not in (1, 3)) or (len(argv) == 3 and argv[1] != "--out"):
        print(__doc__.strip().splitlines()[-2])
        return 2
    ref = argv[0]
    label = image_label(ref)
    if label is None:
        print(json.dumps({"juiceshop_accounts_match": None, "reason": "image_unreadable"}))
        return 2
    try:
        accounts = jp.juiceshop_accounts(create=False)
    except SystemExit as e:
        print(json.dumps({"juiceshop_accounts_match": None, "reason": f"accounts_unreadable:{e}"}))
        return 2
    match = bool(label) and label == js.fingerprint(accounts)
    accounts = None
    result = {"juiceshop_accounts_match": match, "label_present": bool(label), "compared": ["email", "role", "password"],
              "accounts_file": os.path.basename(jp.JUICESHOP_ACCOUNTS_FILE), "role": js.EXPECTED_ROLE}
    print(json.dumps(result))
    if len(argv) == 3:
        fd = os.open(argv[2], os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
        with os.fdopen(fd, "w", encoding="utf-8") as f:
            f.write(json.dumps(result) + "\n")
    return 0 if match else 1


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
