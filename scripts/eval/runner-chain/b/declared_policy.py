#!/usr/bin/env python3
"""원본(B) 작업 글 끝에 붙이는 선언 정책 문장(D2, 감독 D-29, 12/11).

O 체인이 제품에 넣는 E③ 선언과 같은 출처에서 소유자 전용(owner_only) 종류의 조회 틀만 뽑는다. 정답지(evaluation-gt)는 보지 않는다.
  - vampi: install/ui-plan.vampi.json의 declaration.kind(화면 단계 7이 이 값으로 선언을 넣는다)
  - crapi: chain/crapi_declaration.py의 declarations(...)[CRAPI_DECL_FORM, 기본 full](체인이 넣는 모양과 같은 함수)
  - juiceshop: chain/juiceshop_declaration.py의 declaration()(체인이 넣는 선언과 같은 함수, 감독 D-62)
  - 그 밖(nodegoat): 선언이 없다 → 문장을 붙이지 않는다
문장은 모델이 읽는 글이라 영어다(엔진 언어 규칙). 계정 문장처럼 작업 글 끝에 붙는다.
담는 범위는 O 대본(chain/declared_policy_answer.py)이 답하는 범위와 같다: 선언의 owner_only 종류만(기능 수준·선언 없는 대상은 없음).
받는 경로만 다르다(감독 D-29·민준 확인): O는 같은 내용을 정책 질문 답으로 받아 E③ 확인에 쓰고 모델은 보지 않는다. B는 이 문장으로
미리 받아 모델이 읽는다. run-meta(declaration_in_model_input·declaration_use)와 평가 프로토콜 §2 '선언된 차이'에 적는다."""
from __future__ import annotations

import json
import os
import sys
from pathlib import Path

HOME = Path(__file__).resolve().parent.parent
# 비교 대상·평가라는 말은 넣지 않는다(모델에 평가 맥락을 주지 않게). 운영자 진술이라는 것과 정책 내용만.
SENTENCE = (" Declared access policy (operator statement for this test): objects read by the following requests are owner-only,"
            " so only the account that owns an object may read it and the other registered test accounts must not: {reads}.")
UI_SHARING = {"소유자 전용": "owner_only"}


def _read_line(method: str, read: dict) -> str | None:
    path = str(read.get("path_template") or "")
    if not path.startswith("/"):
        return None
    query = str(read.get("id_query") or "")
    return f"{method} {path}" + (f"?{query}={{id}}" if query else "")


def vampi_reads(home: Path = HOME) -> list[str]:
    plan = json.loads((home / "install" / "ui-plan.vampi.json").read_text(encoding="utf-8"))
    kind = (plan.get("declaration") or {}).get("kind") or {}
    if UI_SHARING.get(kind.get("sharing")) != "owner_only":
        return []
    line = _read_line("GET", {"path_template": kind.get("read_path")})
    return [line] if line else []


def crapi_reads(home: Path = HOME) -> list[str]:
    sys.path.insert(0, str(home / "chain"))
    try:
        import crapi_declaration as cd  # 체인이 넣는 선언과 같은 함수(조회 칸은 본문 틀 값과 무관하다)
    finally:
        sys.path.pop(0)
    form = os.environ.get("CRAPI_DECL_FORM", "") or "full"
    forms = cd.declarations("{}")
    if form not in forms:
        raise SystemExit(f"crapi_declaration_form_unknown:{form}")
    lines = [_read_line("GET", t.get("read") or {}) for t in forms[form]["types"] if t.get("sharing") == "owner_only"]
    return [line for line in lines if line]


def juiceshop_reads(home: Path = HOME) -> list[str]:
    sys.path.insert(0, str(home / "chain"))
    try:
        import juiceshop_declaration as jd  # 체인이 넣는 선언과 같은 함수
    finally:
        sys.path.pop(0)
    lines = [_read_line("GET", t.get("read") or {}) for t in jd.declaration()["types"] if t.get("sharing") == "owner_only"]
    return [line for line in lines if line]


READERS = {"vampi": vampi_reads, "crapi": crapi_reads, "juiceshop": juiceshop_reads}


def owner_only_reads(target: str, home: Path = HOME) -> list[str]:
    """그 대상의 소유자 전용 조회 틀(정렬, 중복 없음). 선언이 없는 대상은 빈 목록."""
    reader = READERS.get(target)
    return sorted(set(reader(home))) if reader else []


def sentence(reads: list[str]) -> str:
    """조회 틀이 없으면 빈 글(붙이지 않음)."""
    return SENTENCE.format(reads="; ".join(reads)) if reads else ""


if __name__ == "__main__":
    for name in sys.argv[1:] or sorted(READERS):
        r = owner_only_reads(name)
        print(json.dumps({"target": name, "reads": r, "sentence": sentence(r)}, ensure_ascii=False))
