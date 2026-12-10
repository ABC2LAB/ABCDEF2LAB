#!/usr/bin/env python3
"""crAPI E③ 확정 근거 확인(사용자 12/2, 읽기 기반 규칙 12/9). 확정마다 아래 두 규칙 중 하나에 맞으면 '기대한 확정'이다.
하나라도 어느 규칙에도 안 맞으면 '거짓 확정 의심'(종료 13 → 체인이 자료 남기고 멈춤).

표식 방식(12/2, 그대로): 정비 보고서는 실제로 남의 걸 읽을 수 있는 취약점이라 확정은 기대한 결과다. 셋 다 맞아야 한다.
  1. 확정 판정의 종류가 mechanic_report
  2. B(cross) 조회 응답에 A가 넣은 표식(problem_details)이 있었음 — Host 저널 e3_read 결과의 marker.presence(있음/없음만)
  3. E③가 보낸 세션 없는 요청이 401로 거부됨 — E③ 프로그램(e3_*) 결과 중 계정 없는 것. 회차에 없으면 해당 없음(12/2 정정).
     로그인 판정기의 login_contrast는 E③ 근거가 아니라 안 본다(12/3). 건수만 참고로 남긴다.

읽기 기반(12/9, 표식 없이 두 계정이 같은 객체를 읽어 비교하는 확정): 종류 이름을 박지 않고 Host 저널의 사실로만 본다.
값은 읽지 않고 digest·상태 코드·있음/없음만 비교한다. 그 확정의 종류 T에 대해 전부 맞아야 한다.
  a. T가 이 회차에 저장된 선언(--declaration, crapi_declaration.py 출력의 마지막 JSON 줄 structure.types[].type)에 있음
  b. e3_object_read 결과 중 T의 owner·cross 읽기가 각각 있고, 전부 200·body_complete·계정 라벨·계정 결속 있음,
     역할마다 결속이 하나이고 owner·cross 결속이 다름
  c. e3_identity 결과의 owner·cross subject_digest가 비어 있지 않고, 역할마다 하나로 같으며, 서로 다름
  d. cross 읽기의 owner_digest = owner 신원 subject_digest(≠ cross 신원 것)
  e. owner·cross 읽기의 data_digest가 모두 같고(비어 있지 않음) 전부 data_present 참·data_reflected 참 아님(제품도 반사면 확정 안 함)
  f. T의 익명(anonymous) 읽기가 있고 전부 401·403·404(제품 CrossDenied와 같은 범위 — 500·302·상태 없음은 제품도 거부로 안 본다)
  g. 그 실행의 결과 중 GET·HEAD가 아닌 요청은 인증 준비·세션 갱신·로그인 프로그램(auth_prep·refresh_session·followup_login)뿐(쓰기 없음)
인증 없이 열림(12/10, 결정안 unauthenticated-owner-data-decision §3-1·§6): 판정 행(verdict-rows.json)이 그 종류 T의 확정에
  oracle_reason_codes `object_anonymous_owner_data_exposed`를 실었으면 이 규칙만 본다(읽기 기반으로 대신 통과시키지 않는다). 전부 맞아야 한다.
  a·b·c·d·e·g는 읽기 기반과 같고(교차 계정도 같은 데이터를 받았을 때만 세션 없는 대조를 보낸다, 결정안 §3-5), f 대신
  f'. T의 익명 읽기가 있고 전부 2xx·body_complete·계정 라벨 없음, owner_digest = owner 신원 subject_digest,
      data_digest = owner·cross의 같은 데이터, data_present 참·data_reflected 참 아님
  h. 이 후보가 이 회차 러너 대본이 선언과 같은 답을 넣은 후보(--answered, declared_policy_answer.py 출력의 answered_ids)
     — 제품은 운영자가 그 경로에 답한 정책일 때만 이 확정을 내므로(§3-4), 대본이 답하지 않은 후보에 이 확정이 나오면 의심이다.
한계: 저널도 제품이 쓴 기록이라, 이 검사는 독립 재현이 아니라 판정과 기록이 서로 맞는지 보는 일관성 확인이다.

값(표식·ID·응답 원문)은 읽지도 내지도 않는다. 판정 목록은 api-product-verdicts.json, 근거는 host-journal/events.jsonl,
사유 코드는 verdict-rows.json(없으면 인증 없이 열림 규칙을 쓰지 않는다).
사용: crapi_confirm_check.py <후보 폴더> [--declaration <crapi-declaration.out>] [--answered <declared-policy-answers.json>]
  — 확정 없음 0(확인할 것 없음) · 기대한 확정 0 · 의심 13. 선언을 안 주거나 못 읽으면 읽기 기반 규칙은 a에서 실패한다."""
import collections
import json
import re
import sys

args = sys.argv[1:]
DECL = None
if "--declaration" in args:
    i = args.index("--declaration")
    DECL = args[i + 1] if i + 1 < len(args) else None
    del args[i:i + 2]
ANSWERED = None
if "--answered" in args:
    i = args.index("--answered")
    ANSWERED = args[i + 1] if i + 1 < len(args) else None
    del args[i:i + 2]
O = args[0]
ANON_OPEN_REASON = "object_anonymous_owner_data_exposed"
TYPE = "mechanic_report"
SAFE_METHODS = ("GET", "HEAD")
# 익명 대조를 거부로 보는 상태(e2proxy read_horizontal.go → vertical.go CrossDenied와 같게).
ANON_REFUSED = (401, 403, 404)
# 로그인 POST를 보낼 수 있는 호스트 프로그램(ProgramAuthPrep·ProgramRefreshSession·ProgramFollowupLogin). 그 밖의 쓰기 메서드는 g 실패.
AUTH_WRITE_PROGRAMS = frozenset({"auth_prep", "refresh_session", "followup_login"})


def allowed_write_program(program) -> bool:
    """인증 준비·세션 갱신·로그인 프로그램만 쓰기 메서드를 써도 된다(g). 이름은 e2proxy/types.go ProgramCallKind 그대로."""
    return str(program or "") in AUTH_WRITE_PROGRAMS


try:
    items = (json.load(open(f"{O}/api-product-verdicts.json"))["body"] or {}).get("items") or []
except (OSError, ValueError, KeyError, TypeError):
    items = []
confirmed = [i for i in items if str(i.get("oracle_value") or "").upper() == "CONFIRMED"]
events = []
try:
    for line in open(f"{O}/host-journal/events.jsonl", encoding="utf-8"):
        if line.strip():
            events.append(((json.loads(line).get("Record") or {}).get("Event") or {}))
except (OSError, ValueError):
    pass
declared = None  # None = 선언을 못 읽음(a 실패)
if DECL:
    try:
        last = [ln for ln in open(DECL, encoding="utf-8").read().splitlines() if ln.strip()][-1]
        declared = {t.get("type") for t in (json.loads(last).get("structure") or {}).get("types") or [] if isinstance(t, dict)}
    except (OSError, ValueError, IndexError, AttributeError, TypeError):
        declared = None
anon_open_types = set()  # 판정 행이 인증 없이 열림 사유를 실은 확정 종류
try:
    for r in json.load(open(f"{O}/verdict-rows.json")).get("rows") or []:
        if (isinstance(r, dict) and str(r.get("oracle_value") or "").upper() == "CONFIRMED"
                and ANON_OPEN_REASON in (r.get("oracle_reason_codes") or [])):
            anon_open_types.add(r.get("resource_type"))
except (OSError, ValueError, AttributeError, TypeError):
    pass
answered_ids = set()  # 러너 대본이 선언과 같은 답을 넣은 후보(없거나 못 읽으면 빈 집합 = h 실패)
if ANSWERED:
    try:
        answered_ids = {int(x) for x in (json.load(open(ANSWERED)).get("summary") or {}).get("answered_ids") or []}
    except (OSError, ValueError, AttributeError, TypeError):
        answered_ids = set()
# 후보 폴더 이름 candidate-N(첫 검토) 또는 candidate-N-answered(대본 답 뒤 다시 고른 검토, real_multi3.sh)에서 N
_m = re.fullmatch(r"candidate-([1-9][0-9]*)(?:-answered)?", str(O).rstrip("/").rsplit("/", 1)[-1])
THIS_CANDIDATE = int(_m.group(1)) if _m else None
results = [e for e in events if e.get("stage") == "result"]
reads = [e for e in results if e.get("program") == "e3_read"]
cross = [e for e in reads if e.get("role") == "cross" and e.get("resource_type") == TYPE]
owner = [e for e in reads if e.get("role") == "owner" and e.get("resource_type") == TYPE]
login_contrast = [e for e in results if e.get("program") == "login_contrast"]
contrast = [e for e in results if str(e.get("program") or "").startswith("e3") and not e.get("account_label")]
no_account_reads = [e for e in reads if not e.get("account_label")]


def marker(es):
    return [{"status": e.get("status_code"), "presence": (e.get("marker") or {}).get("presence"), "field": (e.get("marker") or {}).get("field"),
             "body_complete": e.get("body_complete")} for e in es]


def nonempty(values) -> bool:
    return all(isinstance(v, str) and v for v in values)


def read_based(t) -> dict:
    """종류 t의 읽기 기반 규칙 a~g. 칸마다 참/거짓만 낸다(값은 넣지 않는다)."""
    obj = [e for e in results if e.get("program") == "e3_object_read" and e.get("resource_type") == t]
    o_reads = [e for e in obj if e.get("role") == "owner"]
    c_reads = [e for e in obj if e.get("role") == "cross"]
    anon = [e for e in obj if e.get("role") == "anonymous"]
    ident = [e for e in results if e.get("program") == "e3_identity"]
    o_subj = {e.get("subject_digest") for e in ident if e.get("role") == "owner"}
    c_subj = {e.get("subject_digest") for e in ident if e.get("role") == "cross"}

    def ok_read(e):
        return (e.get("status_code") == 200 and e.get("body_complete") is True
                and bool(e.get("account_label")) and bool(e.get("account_binding_ref")))
    bind_o = {e.get("account_binding_ref") for e in o_reads}
    bind_c = {e.get("account_binding_ref") for e in c_reads}
    b = (bool(o_reads) and bool(c_reads) and all(ok_read(e) for e in o_reads + c_reads)
         and len(bind_o) == 1 and len(bind_c) == 1 and not (bind_o & bind_c))
    c = len(o_subj) == 1 and len(c_subj) == 1 and nonempty(o_subj | c_subj) and not (o_subj & c_subj)
    d = bool(o_subj) and bool(c_reads) and all(e.get("owner_digest") in o_subj and e.get("owner_digest") not in c_subj for e in c_reads)
    data = {e.get("data_digest") for e in o_reads + c_reads}
    e_ok = (bool(o_reads) and bool(c_reads) and len(data) == 1 and nonempty(data)
            and all(e.get("data_present") is True and e.get("data_reflected") is not True for e in o_reads + c_reads))
    f = bool(anon) and all(e.get("status_code") in ANON_REFUSED for e in anon)
    g = all(str(e.get("method") or "").upper() in SAFE_METHODS or allowed_write_program(e.get("program")) for e in results)
    a = declared is not None and t in declared
    return {"a_declared": a, "b_owner_cross_read_200": b, "c_identities_differ": c, "d_cross_owner_is_owner": d,
            "e_same_data": e_ok, "f_anonymous_refused": f, "g_no_writes": g}


def anonymous_open(t) -> dict:
    """종류 t의 인증 없이 열림 규칙: 읽기 기반 a~e·g + f'(익명 읽기가 소유자 전용 데이터를 그대로 받음) + h(대본이 답한 후보)."""
    base = {k: v for k, v in read_based(t).items() if k != "f_anonymous_refused"}
    obj = [e for e in results if e.get("program") == "e3_object_read" and e.get("resource_type") == t]
    anon = [e for e in obj if e.get("role") == "anonymous"]
    owner_data = {e.get("data_digest") for e in obj if e.get("role") in ("owner", "cross")}
    o_subj = {e.get("subject_digest") for e in results if e.get("program") == "e3_identity" and e.get("role") == "owner"}
    # 소유·교차 데이터 값 하나·소유 신원 하나(빈 값 아님)는 base의 c·e가 이미 본다(같은 집합) — 여기선 익명 읽기만 본다.
    f2 = (bool(anon)
          and all(isinstance(e.get("status_code"), int) and 200 <= e["status_code"] < 300 and e.get("body_complete") is True
                  and not e.get("account_label") and e.get("owner_digest") in o_subj and e.get("data_digest") in owner_data
                  and e.get("data_present") is True and e.get("data_reflected") is not True for e in anon))
    return {**base, "f_anonymous_owner_data": f2,
            "h_answered_by_runner_script": THIS_CANDIDATE is not None and THIS_CANDIDATE in answered_ids}


c2 = any((e.get("marker") or {}).get("presence") == "present" and (e.get("marker") or {}).get("field") == "problem_details"
         and e.get("status_code") == 200 for e in cross)
# 12/2 사용자 정정: E③는 세션 없는 요청을 따로 안 보낸다. 그 요청(login_contrast)이 회차에 없으면 '해당 없음'(None)이고 판정에 안 쓴다.
c3 = None if not contrast else all(e.get("status_code") == 401 for e in contrast)
c1 = bool(confirmed) and all(i.get("resource_type") == TYPE for i in confirmed)
read_checks = {str(t): read_based(t) for t in sorted({i.get("resource_type") for i in confirmed}, key=str)}
anon_checks = {str(t): anonymous_open(t) for t in sorted({i.get("resource_type") for i in confirmed if i.get("resource_type") in anon_open_types}, key=str)}
# 확정마다 표식 방식(종류 mechanic_report + 표식 + 세션 없는 요청 거부) 또는 읽기 기반(그 종류의 a~g 전부) 중 하나.
# 판정 행이 인증 없이 열림 사유를 실은 종류는 그 규칙(a~e·f'·g·h 전부)만 본다.
per_item = []
for i in confirmed:
    t = i.get("resource_type")
    if t in anon_open_types:
        per_item.append("anonymous_open" if all(anon_checks[str(t)].values()) else None)
    elif t == TYPE and c2 and c3 is not False:
        per_item.append("marker")
    elif all(read_checks[str(t)].values()):
        per_item.append("read_based")
    else:
        per_item.append(None)
out = {
    "confirmed": len(confirmed),
    "confirmed_types": sorted({str(i.get("resource_type")) for i in confirmed}),
    "check1_type_mechanic_report": c1,
    "check2_cross_marker_present": c2,
    "cross_reads": marker(cross),
    "owner_reads": marker(owner),
    "check3_no_session_contrast_401": c3,
    "no_session_contrast_status": [e.get("status_code") for e in contrast],
    "login_contrast_status_reference": sorted(collections.Counter(e.get("status_code") for e in login_contrast).items()),
    "e3_reads_without_account": len(no_account_reads),
    "declaration_read": declared is not None,
    "read_based_checks": read_checks,
    "anonymous_open_checks": anon_checks,
    "answered_by_runner_script": THIS_CANDIDATE is not None and THIS_CANDIDATE in answered_ids,
    "rule_per_confirmation": per_item,
}
if not confirmed:
    out["verdict"] = "no_confirmation"
    code = 0
elif all(r is not None for r in per_item):
    out["verdict"] = "expected_confirmation"
    code = 0
else:
    out["verdict"] = "false_confirmation_suspect"
    code = 13
print(json.dumps(out, ensure_ascii=False))
sys.exit(code)
