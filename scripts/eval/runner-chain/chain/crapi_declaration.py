#!/usr/bin/env python3
"""crAPI 정비 보고서 E③ 선언(사용자 12/1 밤, 결정안 #1057 안 1 `read.id_query`): 회차 준비 단계에서 제품 선언 API로 넣는다.
  조회: GET /workshop/api/mechanic/mechanic_report?report_id={id}  (read.path_template 고정 경로 + read.id_query report_id)
  생성: A 차량 등록 뒤 POST /workshop/api/merchant/contact_mechanic(json). 표식 칸 problem_details.
        ID는 생성 응답 response_from_mechanic_api.id — report_link의 report_id와 같은 값(12/1 밤 실제 crAPI에서 같음을 확인).
        선언 형식의 id_path는 JSON 칸 경로라 URL 쿼리에서 꺼낼 수 없어 같은 값이 든 id 칸을 가리킨다.
  계정: A=crapi_a(소유), B=crapi_b(교차), 같은 권한 등급. 신원: GET /identity/api/v2/user/dashboard의 id(A·B에서 다름, 확인).
  본문 틀: mechanic_code(정비사 목록 첫 번째), vin(A 차량), mechanic_api(대상 자기 정비 접수 주소 — 공개 주소 crapi.test는 workshop 서버가
        닿지 못해 400이라 내부 workshop 주소), repeat_request_if_failed false, number_of_repeats 1(반복 최소).
VIN·정비사 코드 같은 값은 출력하지 않는다(제품 선언에는 들어간다 — 제품 기록). 출력은 선언 구조(경로·칸·계정 이름표)와 상태 코드뿐이다.

12/8 사용자(crAPI 선언 점검, 정답지 아닌 API 응답 기준 — 응답 모양은 abc2lab-eval/b3/crapi-shapes.json):
  - 소유자 칸(read.owner_path, 읽기 기반 비교 R1)을 채운다. crAPI 응답이 소유자를 이메일로 적으므로(정비 보고서 vehicle.owner.email,
    주문 order.user.email, 차량 위치 email) 신원 값도 dashboard의 email로 바꾼다(전에는 id — 조회 응답 어디에도 그 숫자 id가 없다).
  - **기본 선언은 full이다(사용자 12/8 결정). 기준: 경로에 ID가 있는 소유자 전용 자원 전부**(정답지에 있어서 넣는 게 아니다.
    대상 자체의 명세·라우트 표에서 경로 ID 조회를 전부 뽑고 응답을 봐서 정했다 — crapi-선언-점검-1208.md, 러너 개인 메모라 저장소에 없음). 조회 전용(생성 요청 없음) 넷:
      주문              GET /workshop/api/shop/orders/{id}                 소유자 칸 order.user.email
      차량 위치         GET /identity/api/v2/vehicle/{id}/location         소유자 칸 email
      정비 접수(경로 ID) GET /workshop/api/mechanic/service_request/{id}    소유자 칸 vehicle.owner.email
      차량별 접수 목록   GET /workshop/api/merchant/service_requests/{id}   배열 응답(service_requests에서 vehicle.vin이 요청 ID와 같은 원소 하나)
    게시글은 회원 전체 공개라 소유자 전용이 아니다. 프로필 영상·접수 댓글은 응답에 소유자 칸이 없어 읽기 기반 비교로 선언할 수 없다.
  - **다른 모양으로 되돌려 넣지 않는다.** 넣으려던 모양(CRAPI_DECL_FORM, 기본 full) 하나만 넣어 보고, 거절되거나 저장된 내용이
    넣은 것과 다르면 종료 코드 1로 끝낸다(체인이 멈춘다). 거절 사유는 attempts의 status·error·field. 일부러 좁은 모양을 넣으려면
    CRAPI_DECL_FORM=report_owner(정비 보고서+소유자 칸) 또는 original(12/1 모양)을 준다 — 그 경우에도 그 모양 하나만 넣는다.
  - 한계: 정비 보고서는 객체 ID가 질의(report_id=)에 있다. 질의 ID 객체는 제품이 아직 끝까지 다루지 못한다(사용자 12/8).
    소유자 칸을 채워도 이 종류의 후속 검토가 열린다고 보지 않는다 — 결과에 한계로 적는다. 선언에서는 빼지 않는다.
사용: crapi_declaration.py <compose 프로젝트> <login.txt> [--dry]
      crapi_declaration.py --forms          (설치 없이 선언 모양 셋을 JSON으로 — 계약 검사용)"""
import json
import os
import re
import subprocess
import sys
import urllib.error
import urllib.request

BASE = "http://127.0.0.1:" + (os.environ.get("JINDO_PRODUCT_PORT") or os.environ.get("PRODUCT_PORT") or "48787")
# 정비 접수 주소(mechanic_api)는 설치 환경마다 달라지는 값이다(사용자 12/1 밤). 이 값은 리허설 multi overlay의 crAPI 내부 서비스 이름·포트
# (crapi-workshop:8000) 기준이다. 다른 설치에서는 CRAPI_MECHANIC_API로 그 설치의 대상 자기 정비 접수 주소를 준다(승인 대상 밖 주소 금지).
MECHANIC_API = os.environ.get("CRAPI_MECHANIC_API", "http://crapi-workshop:8000/workshop/api/mechanic/receive_report")
LINE = re.compile(r"시험 계정 (\S+): 아이디 (\S+) / 비밀번호 (\S+)")
FORMS_ALL = "--forms" in sys.argv[1:2]  # 계약 검사용 출력은 세 모양을 다 낸다
IN_CONTAINER = r'''
import json, sys, urllib.request, urllib.error
cfg = json.loads(sys.stdin.read())
ID = "http://crapi-identity:8080"; WS = "http://127.0.0.1:8000"
def call(method, url, body=None, token=None):
    req = urllib.request.Request(url, method=method, data=None if body is None else json.dumps(body).encode())
    req.add_header("Content-Type", "application/json")
    if token: req.add_header("Authorization", "Bearer " + token)
    try:
        with urllib.request.urlopen(req, timeout=20) as r: return r.status, json.loads(r.read() or b"{}")
    except urllib.error.HTTPError as e: return e.code, {}
st, b = call("POST", ID + "/identity/api/auth/login", {"email": cfg["username"], "password": cfg["password"]})
tok = b.get("token") if isinstance(b, dict) else None
st, vs = call("GET", ID + "/identity/api/v2/vehicle/vehicles", token=tok)
st2, ms = call("GET", WS + "/workshop/api/mechanic/", token=tok)
mechs = (ms or {}).get("mechanics") or [] if isinstance(ms, dict) else []
print(json.dumps({"vin": vs[0].get("vin") if isinstance(vs, list) and vs else None, "mechanic_code": mechs[0].get("mechanic_code") if mechs else None}))
'''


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


def structure(decl):
    """값을 뺀 선언 구조: 경로·칸 이름·계정 이름표·참거짓·숫자 칸 이름만."""
    types = []
    for t in decl["types"]:
        row = {"type": t["type"], "sharing": t["sharing"], "owner_only_fields": t["owner_only_fields"], "read": t["read"]}
        if t.get("create"):
            tmpl = json.loads(t["create"]["body_template"])
            row["create"] = {"path": t["create"]["path"], "method": t["create"]["method"], "body_kind": t["create"]["body_kind"],
                             "body_template_fields": sorted(tmpl),
                             "mechanic_api": "대상 내부 정비 접수 주소(설치 환경값, CRAPI_MECHANIC_API)" if tmpl.get("mechanic_api") == MECHANIC_API else "다름",
                             "repeat_request_if_failed": tmpl.get("repeat_request_if_failed"), "number_of_repeats": tmpl.get("number_of_repeats"),
                             "marker_field": t["create"]["marker_field"], "id_path": t["create"]["id_path"]}
        else:
            row["create"] = None  # 조회 전용 종류(R1): 생성 요청을 선언하지 않는다
        types.append(row)
    return {"owner_account_label": decl["owner_account_label"], "cross_account_label": decl["cross_account_label"],
            "accounts_same_privilege": decl["accounts_same_privilege"], "identity": decl["identity"], "types": types}


def declarations(template):
    """선언 모양들: {이름: 선언}. 종류 이름은 오름차순이어야 한다(제품 검사)."""
    def report(owner_path):
        read = {"path_template": "/workshop/api/mechanic/mechanic_report", "id_query": "report_id", "data_path": "."}
        if owner_path:
            read["owner_path"] = "vehicle.owner.email"
        return {"type": "mechanic_report", "sharing": "owner_only", "owner_only_fields": ["problem_details"],
                "create": {"path": "/workshop/api/merchant/contact_mechanic", "method": "POST", "body_kind": "json",
                           "body_template": template, "marker_field": "problem_details", "id_path": "response_from_mechanic_api.id"},
                "read": read}
    # 조회 전용 종류: 소유자 칸은 응답이 적는 소유자 이메일, 소유자 전용 칸은 그 객체에만 있는 값(소유자 칸과 겹치지 않게).
    order = {"type": "order", "sharing": "owner_only", "owner_only_fields": ["order.transaction_id", "payment.card_number"],
             "read": {"path_template": "/workshop/api/shop/orders/{id}", "data_path": ".", "owner_path": "order.user.email"}}
    location = {"type": "vehicle_location", "sharing": "owner_only",
                "owner_only_fields": ["vehicleLocation.latitude", "vehicleLocation.longitude"],
                "read": {"path_template": "/identity/api/v2/vehicle/{id}/location", "data_path": ".", "owner_path": "email"}}
    # 정비 접수를 경로 ID로 읽는 조회(정비 보고서와 같은 객체, 응답 모양도 같다). 질의 ID 조회와 달리 경로 ID라 읽기 기반 비교가 된다.
    request = {"type": "service_request", "sharing": "owner_only", "owner_only_fields": ["problem_details"],
               "read": {"path_template": "/workshop/api/mechanic/service_request/{id}", "data_path": ".", "owner_path": "vehicle.owner.email"}}
    # 차량(VIN)별 접수 목록: 배열 응답. 요청 ID(VIN)와 vehicle.vin이 같은 원소가 정확히 하나일 때만 그 원소로 비교한다(둘 이상이면 근거를
    # 남기지 않아 판단 불가로 남는다 — 제품 규칙). 소유자 칸·소유자 전용 칸은 그 원소 기준이다.
    by_vehicle = {"type": "vehicle_service_requests", "sharing": "owner_only", "owner_only_fields": ["problem_details"],
                  "read": {"path_template": "/workshop/api/merchant/service_requests/{id}", "data_path": ".", "owner_path": "vehicle.owner.email",
                           "item_path": "service_requests", "item_id_field": "vehicle.vin"}}

    def decl(subject, types):
        return {"owner_account_label": "crapi_a", "cross_account_label": "crapi_b", "accounts_same_privilege": True,
                "identity": {"path": "/identity/api/v2/user/dashboard", "subject_id_path": subject}, "types": types}
    return {"full": decl("email", [report(True), order, request, location, by_vehicle]),
            "report_owner": decl("email", [report(True)]),
            "original": decl("id", [report(False)])}


def stored_matches(sent, stored):
    """저장된 선언이 넣은 것과 같은지: 신원 칸, 종류 이름, 종류마다 조회 칸·소유자 전용 칸·공유 여부. 서버가 채우는 칸은 보지 않는다."""
    if not isinstance(stored, dict):
        return False
    if (stored.get("identity") or {}) != sent["identity"]:
        return False
    for key in ("owner_account_label", "cross_account_label", "accounts_same_privilege"):
        if stored.get(key) != sent[key]:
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
    return True


def main():
    if sys.argv[1:2] == ["--forms"]:
        # 설치 없이 선언 모양만 낸다(계약 검사용). 본문 틀 값은 자리표시다.
        template = json.dumps({"mechanic_code": "PLACEHOLDER", "mechanic_api": MECHANIC_API, "number_of_repeats": 1,
                               "repeat_request_if_failed": False, "vin": "PLACEHOLDER"}, separators=(",", ":"))
        print(json.dumps([{"form": name, "declaration": decl} for name, decl in declarations(template).items()], ensure_ascii=False))
        return 0
    project, login_txt = sys.argv[1:3]
    dry = "--dry" in sys.argv[3:]
    text = open(login_txt, encoding="utf-8").read()
    admin = re.search(r"관리자 비밀번호: (\S+)", text).group(1)
    accts = {m.group(1): {"username": m.group(2), "password": m.group(3)} for m in LINE.finditer(text)}
    if "crapi_a" not in accts or "crapi_b" not in accts:
        raise SystemExit("accounts_missing")
    done = subprocess.run(["docker", "exec", "-i", f"{project}-crapi-workshop-1", "python3", "-c", IN_CONTAINER],
                          input=json.dumps(accts["crapi_a"]), capture_output=True, text=True, timeout=90)
    accts = text = None
    got = json.loads(done.stdout.strip().splitlines()[-1]) if done.returncode == 0 and done.stdout.strip() else {}
    if not got.get("vin") or not got.get("mechanic_code"):
        print(json.dumps({"error": "vehicle_or_mechanic_missing", "vin": bool(got.get("vin")), "mechanic_code": bool(got.get("mechanic_code"))}))
        return 2
    template = json.dumps({"mechanic_code": got["mechanic_code"], "mechanic_api": MECHANIC_API, "number_of_repeats": 1,
                           "repeat_request_if_failed": False, "vin": got["vin"]}, separators=(",", ":"))
    got = None
    forms = declarations(template)
    wanted = os.environ.get("CRAPI_DECL_FORM", "") or "full"
    if wanted not in forms:
        print(json.dumps({"error": "unknown_form", "requested_form": wanted, "forms": sorted(forms)}))
        return 2
    decl = forms[wanted]
    out = {"requested_form": wanted, "structure": structure(decl)}
    if dry:
        out["put"] = "dry"
        print(json.dumps(out, ensure_ascii=False))
        return 0
    st, b = api("POST", "/api/auth/login", {"username": "ABC2LAB", "password": admin})
    tok = b.get("token") if st == 200 else None
    st, b = api("GET", "/api/product/targets", tok=tok)
    target = next((t for t in (b or {}).get("targets") or [] if "://crapi.test" in str(t.get("origin"))), None)
    if not target:
        print(json.dumps({"error": "crapi_target_missing", "targets_status": st}))
        return 2
    # 넣으려던 모양 하나만 넣는다. 거절돼도 다른 모양으로 되돌려 넣지 않는다(사용자 12/8) — 사유(상태·오류·칸)를 남기고 1로 끝낸다.
    st, b = api("PUT", f"/api/product/targets/{target['id']}/declaration", {"target_revision": target["revision"], "declaration": decl}, tok=tok)
    out["attempts"] = [{"form": wanted, "status": st, "error": (str(b.get("error"))[:120] if isinstance(b, dict) and b.get("error") else None),
                        "field": b.get("field") if isinstance(b, dict) else None}]
    out["put"] = out["attempts"][-1]
    out["form"] = wanted if st == 200 else None
    st2, g = api("GET", f"/api/product/targets/{target['id']}/declaration", tok=tok)
    kept = g.get("declaration") if isinstance(g, dict) and isinstance(g.get("declaration"), dict) else None
    stored = (kept or {}).get("types") or []
    out["get_after"] = {"status": st2, "state": g.get("state") if isinstance(g, dict) else None,
                        "subject_id_path": ((kept or {}).get("identity") or {}).get("subject_id_path"),
                        "types": {t.get("type"): sorted((t.get("read") or {}).keys()) for t in stored},
                        "owner_paths": {t.get("type"): (t.get("read") or {}).get("owner_path") for t in stored}}
    # 저장된 선언이 넣은 것과 같은지(넣은 게 거절됐는데 예전 선언이 남아 있는 경우도 여기서 '다름'으로 드러난다)
    out["stored_matches"] = st == 200 and st2 == 200 and (g.get("state") == "active") and stored_matches(decl, kept)
    print(json.dumps(out, ensure_ascii=False))
    return 0 if out["stored_matches"] else 1


if __name__ == "__main__":
    sys.exit(main())
