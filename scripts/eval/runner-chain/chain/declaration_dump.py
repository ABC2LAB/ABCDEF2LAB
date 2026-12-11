#!/usr/bin/env python3
"""제품 선언 API에서 한 대상의 지금 선언을 읽어, 값 없는 구조를 한 줄 JSON으로 낸다(D2, 감독 D-29).

declared_policy_answer.py가 이 출력의 마지막 줄 structure.types를 읽는다(crapi_declaration.py 출력과 같은 꼴).
선언을 넣은 경로(VAmPI는 화면, crAPI는 crapi_declaration.py)와 상관없이, 회차가 실제로 쓰는 저장된 선언을 본다.
대상은 등록 목록에서 origin에 '://<호스트>'가 든 것 하나로 고른다(정답지를 보지 않는다).
선언이 활성(state=active)이 아니면 structure를 null로 낸다. 그러면 답 대본은 그 대상에 답하지 않는다(declaration_unreadable).
낸 칸: 대상 호스트, 상태 코드, 선언 상태, 종류마다 type·sharing·read(경로 틀·질의 ID 이름·응답 안 칸 이름). 값(ID·계정·비밀번호)은 내지 않는다.
사용(LOGIN_TXT=로그인 파일, PRODUCT_PORT 기본 48787): declaration_dump.py <대상 호스트, 예: vampi.test>
종료: 0 활성 선언을 냄 · 3 선언이 활성이 아님(없음·무효) · 9 대상을 못 찾음·API 실패"""
import json
import os
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from followup_run import api, out, token  # 같은 설치의 API 도우미

READ_KEYS = ("path_template", "id_query", "data_path", "owner_path", "item_path", "item_id_field")


def structure(declaration):
    """저장된 선언에서 답 대본이 쓰는 칸만: 종류 이름·공유 방식·조회 칸 이름. 종류가 하나도 없으면 None."""
    types = []
    for t in (declaration or {}).get("types") or []:
        if not isinstance(t, dict) or not t.get("type"):
            continue
        read = t.get("read") if isinstance(t.get("read"), dict) else {}
        types.append({"type": str(t["type"]), "sharing": str(t.get("sharing") or ""),
                      "read": {k: read[k] for k in READ_KEYS if read.get(k) not in (None, "")}})
    return {"types": types} if types else None


def dump(host, call=api, tok=None):
    """(종료 코드, 출력 사전)."""
    tok = tok or token()
    st, body = call("GET", "/api/product/targets", tok=tok)
    if st != 200 or not isinstance(body, dict):
        return 9, {"target_host": host, "error": "targets_list_failed", "status": st}
    found = [t for t in body.get("targets") or [] if isinstance(t, dict) and f"://{host}" in str(t.get("origin"))]
    if len(found) != 1:
        return 9, {"target_host": host, "error": f"target_matches_{min(len(found), 2)}"}
    st, got = call("GET", f"/api/product/targets/{found[0].get('id')}/declaration", tok=tok)
    if st != 200 or not isinstance(got, dict):
        return 9, {"target_host": host, "error": "declaration_get_failed", "status": st}
    state = got.get("state")
    shape = structure(got.get("declaration")) if state == "active" else None
    return (0 if shape else 3), {"target_host": host, "status": st, "state": state, "structure": shape}


def main(argv):
    if len(argv) != 1 or not argv[0] or "/" in argv[0]:
        print(__doc__)
        return 1
    rc, doc = dump(argv[0])
    out(**doc)
    return rc


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
