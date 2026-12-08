#!/bin/bash
# 원본(B) 대상 이미지의 참조와 내용 ID(b/images.json의 이름마다 '<이름> <참조> <내용 ID 또는 MISSING>' 한 줄). 읽기만 한다.
# 사용: image_ids.sh > <세션 폴더>/image-ids.txt
set -u
H=$(cd "$(dirname "$0")" && pwd)
python3 -I -c 'import json,sys
for name, ref in json.load(open(sys.argv[1], encoding="utf-8")).items():
    if not name.startswith("_"):
        print(name, ref)' "$H/images.json" | while read -r name image; do
  echo "$name $image $(docker image inspect --format '{{.Id}}' "$image" 2>/dev/null || echo MISSING)"
done
