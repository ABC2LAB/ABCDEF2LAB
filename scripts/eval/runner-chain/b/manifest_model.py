#!/usr/bin/env python3
"""세션 시작 점검(같은 모델·제공자 짧은 호출, 단가 재조회)이 쓰는 manifest 틀의 모델 식별자만 바꾼 사본을 만든다(0600).
B만 도는 세션에서는 이 틀이 제공자 점검과 단가 조회에만 쓰인다(제품 manifest를 만들지 않는다). 제공자·샘플링·상한 칸은 그대로다.
틀 원본은 config/b-manifest-template.json(docs/evaluation/official-run.md 4절 5번 O 승인 manifest에서 approval_id·expires_at만 뺀 칸).
사용: manifest_model.py <원본 틀> <새 틀> <모델 식별자>"""
import json
import os
import sys

source, target, model = sys.argv[1:]
doc = json.load(open(source, encoding="utf-8"))
before = doc["model"]
doc["model"] = model
if os.path.exists(target):
    os.remove(target)
fd = os.open(target, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
with os.fdopen(fd, "w", encoding="utf-8") as stream:
    json.dump(doc, stream, ensure_ascii=False, indent=2)
print("manifest-template-ok", json.dumps({"model": f"{before} → {model}", "provider_slug": doc.get("provider_slug"), "sampling": doc.get("sampling")}))
