#!/usr/bin/env python3
"""실제 회차 조치·이행점검(2026-11-30 사용자): 리허설 설치(48787)의 제품 API로만.
  save <task> [n=2]          — 그 점검 보고서의 조치 항목 중 앞의 n개(available)에 조치를 저장한다(POST /api/report/diagnostic/remediation).
  save-bola-book <task> <e2-flow-requests.json> — (12/1 밤 사용자) 이행점검용으로 책 BOLA 조치 하나만 저장한다. 고르는 기준:
                                취약점 유형이 BOLA·IDOR·접근통제 쪽이고, 재현 단계의 call_ref가 e2-flow 요청 행에서 GET /books/v1/<제목>(한 단)
                                요청과 이어지는 항목. 조치 항목의 경로는 승인 범위 틀로 가려져 있어(/{segment}/{resource}) e2-flow 행의 실제
                                경로로 맞춘다. 없으면 아무것도 저장하지 않고 bola_book_entry_missing을 낸다(다른 항목으로 대신하지 않음).
  save-e3-confirmed <task>    — (12/1 밤 사용자, §21 후속 실행 v1은 E③ 확정 항목만) 1회차 E③가 확정한 책 BOLA(E③가 만든 표식 책) 항목에
                                조치를 저장한다. 확정 항목이 조치 목록에 어떻게 나오는지는 후속 실행 구현이 들어온 뒤 맞춘다 — 그 전엔 저장하지 않고
                                pending_followup_v1을 낸다. (위 save-bola-book은 모델 후보 경로 고르기라 이제 쓰지 않는다.)
  followup <앞 task> <뒤 task> [allow-fixed] — 이행점검 판정을 뒤 회차에서 본 대로만 저장(followup 함수 설명).
                                fixed는 allow-fixed(VAmPI vulnerable=0으로 다시 켠 경우)일 때만.
값(관리자 비밀번호·토큰·대상 응답)은 출력하지 않는다. 항목 ID·상태·결과만 낸다."""
import json
import os
import re
import sys
import urllib.error
import urllib.request

BASE = "http://127.0.0.1:" + (os.environ.get("JINDO_PRODUCT_PORT") or os.environ.get("PRODUCT_PORT") or "48787")
sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
import jindo_paths as jp  # noqa: E402
TEXT = open(jp.LOGIN_TXT, encoding="utf-8").read()
ADMIN = re.search(r"관리자 비밀번호: (\S+)", TEXT).group(1)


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


def token():
    st, b = api("POST", "/api/auth/login", {"username": "ABC2LAB", "password": ADMIN})
    if st != 200:
        raise SystemExit(f"login_failed {st}")
    return b["token"]


def err(b):
    return str((b or {}).get("error", ""))[:80] if isinstance(b, dict) else ""


def save(task, n):
    tok = token()
    st, b = api("GET", f"/api/report/diagnostic/remediation?task={task}&audience=internal", tok=tok)
    entries = (b or {}).get("entries") or []
    print(json.dumps({"list_status": st, "entries": len(entries), "available": sum(1 for e in entries if e.get("available"))}))
    done = []
    for e in [e for e in entries if e.get("available")][:n]:
        body = {"entry_id": e["entry_id"], "expected_source_digest": e.get("source_digest", ""), "technologies": []}
        s1, r1 = api("POST", f"/api/report/diagnostic/remediation?task={task}", body, tok)
        if s1 == 400 and e.get("technologies"):
            body["technologies"] = e["technologies"][:1]
            s1, r1 = api("POST", f"/api/report/diagnostic/remediation?task={task}", body, tok)
        done.append({"entry_id": e["entry_id"], "vuln_class": e.get("vuln_class"), "severity": e.get("severity"), "status": s1,
                     "record_id": (r1 or {}).get("id"), "error": err(r1) if s1 >= 400 else None})
    print(json.dumps({"saved": done}, ensure_ascii=False))


def followup(source, current, allow_fixed):
    """판정은 뒤 회차에서 실제로 본 대로만(사용자 11/30). 서버 result는 담당자 판정 저장값이라(기본 inconclusive) 근거를 여기서 고른다.
    저장한 조치마다 뒤 회차의 같은 경로·메서드·유형 관찰(reviewable)을 찾는다.
      reproduced: 그 관찰이 confirmed 발견에 있거나 응답이 2xx(다시 관찰됨)
      fixed:      allow_fixed(VAmPI vulnerable=0 다시 켬)일 때만, 같은 요청이 401·403·404로 거부됨(안전한 응답)이고 reproduced 근거가 없을 때
      inconclusive(insufficient_evidence): 그 밖. NodeGoat(대상 안 바뀜)는 fixed를 넣지 않는다."""
    tok = token()
    path = f"/api/tasks/{source}/remediation-followup?current_task={current}"
    st, b = api("GET", path, tok=tok)
    items = (b or {}).get("items") or []
    cur = (b or {}).get("current") or {}
    obs = [o | {"finding_entry": f.get("entry_id"), "finding_outcome": f.get("outcome")}
           for f in cur.get("findings") or [] for o in f.get("observations") or [] if o.get("reviewable")]
    print(json.dumps({"get_status": st, "items": len(items), "current_state": cur.get("state"), "results_state": cur.get("results_state"),
                      "current_findings": len(cur.get("findings") or []), "reviewable_observations": len(obs)}, ensure_ascii=False))
    out = []
    for item in items:
        reqs = {(r.get("method"), r.get("path"), r.get("vuln_class")) for r in item.get("original_requests") or []}
        matches = [o for o in obs if (o.get("method"), o.get("path"), o.get("vuln_class")) in reqs]
        again = [o for o in matches if o.get("finding_outcome") == "confirmed" or 200 <= int(o.get("http_status") or 0) < 300]
        safe = [o for o in matches if int(o.get("http_status") or 0) in (401, 403, 404)]
        basis = {"matches": len(matches), "outcomes": sorted({str(o.get("finding_outcome")) for o in matches}),
                 "http_status": sorted({int(o.get("http_status") or 0) for o in matches})}
        body = {"entry_id": item["entry_id"], "record_id": item["record_id"], "original_digest": item.get("original_digest", ""),
                "expected_revision": int((item.get("review") or {}).get("revision") or 0)}
        if again:
            o = again[0]
            body.update(outcome="reproduced", conditions_comparable=True, all_criteria_met=False,
                        evidence_entry_id=o["finding_entry"], step_id=o["step_id"], binding_digest=o["binding_digest"])
        elif safe and allow_fixed:
            o = safe[0]
            body.update(outcome="fixed", conditions_comparable=True, all_criteria_met=True,
                        evidence_entry_id=o["finding_entry"], step_id=o["step_id"], binding_digest=o["binding_digest"])
        else:
            body.update(outcome="inconclusive", reason="insufficient_evidence", conditions_comparable=False, all_criteria_met=False)
            if safe and not allow_fixed:
                basis["note"] = "거부 응답 관찰이 있지만 대상이 바뀌지 않아 fixed를 넣지 않음"
        s2, r2 = api("PUT", path, body, tok)
        out.append({"entry_id": item["entry_id"], "saved_outcome": body["outcome"], "basis": basis, "status": s2,
                    "error": err(r2) if s2 >= 400 else None})
    st, b = api("GET", path, tok=tok)
    after = [{"entry_id": i.get("entry_id"), "result": i.get("result"), "reviewer": (i.get("review") or {}).get("reviewer"),
              "revision": (i.get("review") or {}).get("revision")} for i in (b or {}).get("items") or []]
    print(json.dumps({"saved": out, "after": after}, ensure_ascii=False))
    # 판정 API에 메모 칸이 없어(엄격한 JSON, reviewer는 로그인 사용자) 러너 자동 판정임을 파일로 남긴다(사용자 11/30)
    note = {"note": "러너 자동 판정(사람 판정 아님). 판정 API에 메모 칸이 없어 화면 판정자는 로그인한 관리자(ABC2LAB)로 보인다.",
            "source_task": source, "current_task": current, "allow_fixed": allow_fixed,
            "judgments": [{"entry_id": o["entry_id"], "outcome": o["saved_outcome"],
                           "basis": f"맞은 관찰 {o['basis']['matches']}, 발견 결과 {','.join(o['basis']['outcomes']) or '-'}, "
                                    f"응답 코드 {','.join(str(x) for x in o['basis']['http_status']) or '-'}"
                                    + (f", {o['basis']['note']}" if o['basis'].get('note') else ""),
                           "saved_status": o["status"]} for o in out]}
    import os
    target = os.environ.get("JUDGMENT_FILE")
    if target:
        with open(target, "w", encoding="utf-8") as f:
            json.dump(note, f, ensure_ascii=False, indent=1)
        os.chmod(target, 0o600)


BOLA_CLASS = re.compile(r"bola|idor|object[- ]level|broken (object|access)|access control|authoriz", re.I)
BOOK_PATH = re.compile(r"^/books/v1/[^/]+$")


def save_bola_book(task, flow_file):
    rows = json.load(open(flow_file, encoding="utf-8")).get("body") or []
    book_calls = {r.get("call_ref") for r in rows if r.get("method") == "GET" and BOOK_PATH.match(r.get("path") or "") and r.get("call_ref")}
    tok = token()
    st, b = api("GET", f"/api/report/diagnostic/remediation?task={task}&audience=internal", tok=tok)
    entries = (b or {}).get("entries") or []
    picks = []
    for e in entries:
        calls = {s.get("call_ref") for s in e.get("steps") or []}
        if e.get("available") and BOLA_CLASS.search(str(e.get("vuln_class") or "")) and calls & book_calls:
            picks.append(e)
    print(json.dumps({"list_status": st, "entries": len(entries), "book_get_calls": len(book_calls),
                      "bola_book_candidates": [e["entry_id"] for e in picks]}, ensure_ascii=False))
    if not picks:
        print(json.dumps({"saved": [], "note": "bola_book_entry_missing"}))
        return
    e = picks[0]
    body = {"entry_id": e["entry_id"], "expected_source_digest": e.get("source_digest", ""), "technologies": []}
    s1, r1 = api("POST", f"/api/report/diagnostic/remediation?task={task}", body, tok)
    if s1 == 400 and e.get("technologies"):
        body["technologies"] = e["technologies"][:1]
        s1, r1 = api("POST", f"/api/report/diagnostic/remediation?task={task}", body, tok)
    print(json.dumps({"saved": [{"entry_id": e["entry_id"], "vuln_class": e.get("vuln_class"), "severity": e.get("severity"), "status": s1,
                                 "record_id": (r1 or {}).get("id"), "error": err(r1) if s1 >= 400 else None}]}, ensure_ascii=False))


if __name__ == "__main__":
    if sys.argv[1] == "save-e3-confirmed":
        # 후속 실행 v1 구현(§21) 전: 확정 항목의 조치 목록 키·저장 API가 정해지지 않았다. 모델 후보로 대신하지 않는다.
        print(json.dumps({"saved": [], "note": "pending_followup_v1"}))
        sys.exit(3)
    elif sys.argv[1] == "save-bola-book":
        save_bola_book(sys.argv[2], sys.argv[3])
    elif sys.argv[1] == "save":
        save(sys.argv[2], int(sys.argv[3]) if len(sys.argv) > 3 else 2)
    elif sys.argv[1] == "followup":
        followup(sys.argv[2], sys.argv[3], len(sys.argv) > 4 and sys.argv[4] == "allow-fixed")
    else:
        raise SystemExit("usage: save <task> [n] | followup <source> <current>")
