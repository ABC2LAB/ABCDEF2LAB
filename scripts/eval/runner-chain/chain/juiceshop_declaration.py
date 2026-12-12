#!/usr/bin/env python3
"""Juice Shop v15.0.0 E③ 선언(감독 D-62, 12/12): 회차 준비 단계에서 제품 선언 API로 넣는다. crAPI 선언(chain/crapi_declaration.py)과 같은
기준 — 경로에 ID가 있는 소유자 전용 자원 중 읽기 기반 비교(R1)가 되는 것. 정답지(evaluation-gt/)·챌린지 목록은 보지 않았다.
근거는 대상 소스의 라우트 표(server.ts, 메서드·경로·접근 미들웨어)와 핸들러·모델(응답 모양)이다.

  신원: GET /rest/2fa/status — 헤더 토큰(Authorization: Bearer)으로 사용자를 읽는 고정 경로. 로그인 안 하면 401, 2단계 인증을 안 켠
        계정이면 {setup:false, email, …}을 돌려준다 → subject_id_path email. 계획(ui-plan.juiceshop.json)이 2단계 인증 켜기·끄기를
        제외 경로에 둔다(켜면 email이 빠져 신원이 사라진다).
        GET /rest/user/whoami는 쿠키 token만 읽는다(헤더 토큰이면 로그인했어도 빈 사용자) — 제품 학습 로그인 세션은 응답 JSON 토큰을
        헤더로 싣기 때문에(learnedlogin json_field) 신원 경로로 못 쓴다.
  종류 users: GET /api/Users/{id} — 로그인만 보는 조회(소유자 검사 없음). 응답 {status, data:{id, email, role, lastLoginIp, createdAt, …}}
        (비밀번호·TOTP 비밀은 응답에서 빠짐). 소유자 칸 data.email(= 신원 값), 소유자 전용 칸 createdAt·lastLoginIp(계정마다 있는 값,
        비어 있지 않음, 소유자 칸과 안 겹침). 조회 전용(생성 요청 없음) — 객체는 시험 계정 자신이다.
  못 넣는 것(한계, 감독에 보고): 카드(/api/Cards/{id})·주소(/api/Addresss/{id})·장바구니(/rest/basket/{id})·장바구니 항목
        (/api/BasketItems/{id})·재활용(/api/Recycles/{id})은 응답의 소유자 칸이 숫자 UserId다. 헤더 토큰으로 숫자 사용자 ID를 돌려주는
        상태 변경 없는 고정 경로가 없어(whoami는 쿠키 전용) 신원 값과 같은 꼴로 맞출 수 없다 → 읽기 기반 비교를 선언할 수 없다.
        불만·개인정보 요청(:id)은 대상이 막아 둔 경로(denyAll)라 뺀다. 주문 추적(/rest/track-order/{id})은 이메일을 가려서 돌려준다.
  - 넣으려던 모양 하나만 넣는다. 거절되거나 저장된 내용이 넣은 것과 다르면 종료 1(체인이 멈춘다). 다른 모양으로 되돌려 넣지 않는다.
출력은 선언 구조(경로·칸·계정 이름표)와 상태 코드뿐이다(자격 값 없음).
사용: juiceshop_declaration.py <login.txt> [--dry]
      juiceshop_declaration.py --forms     (설치 없이 선언 모양을 JSON으로 — 계약 검사용)"""
import json
import os
import re
import sys
import urllib.error
import urllib.request

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import target_origin  # noqa: E402

BASE = "http://127.0.0.1:" + (os.environ.get("JINDO_PRODUCT_PORT") or os.environ.get("PRODUCT_PORT") or "48787")
PLAN = os.path.join(os.path.dirname(os.path.dirname(os.path.abspath(__file__))), "install", "ui-plan.juiceshop.json")
OWNER, CROSS = "juiceshop_a", "juiceshop_b"


def declaration():
    users = {"type": "users", "sharing": "owner_only", "owner_only_fields": ["createdAt", "lastLoginIp"],
             "read": {"path_template": "/api/Users/{id}", "data_path": "data", "owner_path": "email"}}
    return {"owner_account_label": OWNER, "cross_account_label": CROSS, "accounts_same_privilege": True,
            "identity": {"path": "/rest/2fa/status", "subject_id_path": "email"}, "types": [users]}


def api(method, path, body=None, tok=None):
    req = urllib.request.Request(BASE + path, method=method, data=None if body is None else json.dumps(body).encode())
    req.add_header("Content-Type", "application/json")
    if tok:
        req.add_header("Authorization", "Bearer " + tok)
    try:
        with urllib.request.urlopen(req, timeout=30) as r:
            raw = r.read()
            return r.status, (json.loads(raw) if raw[:1] in b"{[" else {})
    except urllib.error.HTTPError as e:
        raw = e.read()
        try:
            return e.code, json.loads(raw)
        except ValueError:
            return e.code, {}


def stored_matches(sent, stored):
    """저장된 선언이 넣은 것과 같은지(crapi_declaration.stored_matches와 같은 기준). 서버가 채우는 칸은 보지 않는다."""
    if not isinstance(stored, dict) or (stored.get("identity") or {}) != sent["identity"]:
        return False
    if any(stored.get(k) != sent[k] for k in ("owner_account_label", "cross_account_label", "accounts_same_privilege")):
        return False
    got = {t.get("type"): t for t in stored.get("types") or [] if isinstance(t, dict)}
    if sorted(got) != sorted(t["type"] for t in sent["types"]):
        return False
    for t in sent["types"]:
        s = got[t["type"]]
        if s.get("sharing") != t["sharing"] or s.get("owner_only_fields") != t["owner_only_fields"]:
            return False
        if {k: v for k, v in (s.get("read") or {}).items() if v not in ("", None)} != t["read"]:
            return False
        if any(v not in ("", None, {}, []) for v in (s.get("create") or {}).values()):
            return False
    return True


def main():
    decl = declaration()
    if sys.argv[1:2] == ["--forms"]:
        print(json.dumps([{"form": "users", "declaration": decl}], ensure_ascii=False))
        return 0
    login_txt = sys.argv[1]
    dry = "--dry" in sys.argv[2:]
    text = open(login_txt, encoding="utf-8").read()
    labels = set(re.findall(r"시험 계정 (\S+): 아이디 \S+ / 비밀번호 \S+", text))
    if not {OWNER, CROSS} <= labels:
        print(json.dumps({"error": "accounts_missing", "need": [OWNER, CROSS]}))
        return 2
    admin = re.search(r"관리자 비밀번호: (\S+)", text).group(1)
    text = None
    out = {"requested_form": "users", "structure": {k: decl[k] for k in ("owner_account_label", "cross_account_label",
                                                                          "accounts_same_privilege", "identity", "types")}}
    if dry:
        out["put"] = "dry"
        print(json.dumps(out, ensure_ascii=False))
        return 0
    st, b = api("POST", "/api/auth/login", {"username": "ABC2LAB", "password": admin})
    admin = None
    tok = b.get("token") if st == 200 else None
    st, b = api("GET", "/api/product/targets", tok=tok)
    turl = json.load(open(PLAN, encoding="utf-8"))["target_url"]
    found = target_origin.matching_targets((b or {}).get("targets"), turl)
    if len(found) != 1:
        print(json.dumps({"error": "juiceshop_target_not_one", "matched": len(found), "targets_status": st,
                          "origin": target_origin.origin_text(turl)}))
        return 2
    target = found[0]
    st, b = api("PUT", f"/api/product/targets/{target['id']}/declaration", {"target_revision": target["revision"], "declaration": decl}, tok=tok)
    out["attempts"] = [{"form": "users", "status": st, "error": (str(b.get("error"))[:120] if isinstance(b, dict) and b.get("error") else None),
                        "field": b.get("field") if isinstance(b, dict) else None}]
    out["put"] = out["attempts"][-1]
    out["form"] = "users" if st == 200 else None
    st2, g = api("GET", f"/api/product/targets/{target['id']}/declaration", tok=tok)
    kept = g.get("declaration") if isinstance(g, dict) and isinstance(g.get("declaration"), dict) else None
    stored = (kept or {}).get("types") or []
    out["get_after"] = {"status": st2, "state": g.get("state") if isinstance(g, dict) else None,
                        "subject_id_path": ((kept or {}).get("identity") or {}).get("subject_id_path"),
                        "types": {t.get("type"): sorted((t.get("read") or {}).keys()) for t in stored},
                        "owner_paths": {t.get("type"): (t.get("read") or {}).get("owner_path") for t in stored}}
    out["stored_matches"] = st == 200 and st2 == 200 and g.get("state") == "active" and stored_matches(decl, kept)
    print(json.dumps(out, ensure_ascii=False))
    return 0 if out["stored_matches"] else 1


if __name__ == "__main__":
    sys.exit(main())
