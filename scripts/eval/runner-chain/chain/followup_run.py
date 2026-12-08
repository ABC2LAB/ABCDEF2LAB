#!/usr/bin/env python3
"""12/2 위임 체인: E③ 확정 항목 조치 저장 → (vulnerable=0 뒤) 프로그램 이행점검 후속 실행. #1073·#1078 머지 dev(a96a14aa) API.
⑦ 수용시험 클라이언트(accept1202/accept_followup.py, [기존])를 실제 회차 설치(install/up.sh, 화면 JINDO_PRODUCT_PORT)에 맞춘 사본이다.
값(비밀번호·토큰·객체 ID)은 출력하지 않는다. 상태·개수·판정·사유만. 원래 응답은 <폴더>/*.json(0600)에 남긴다(원인 찾기용).

사용(LOGIN_TXT=로그인 파일, PRODUCT_PORT 기본 48787):
  followup_run.py save <task> <폴더>
      그 작업의 E③ 확정 항목(후속 검토 candidate-N, 옛 회차는 product-verdict-*) 중 outcome=confirmed·available만 조치 저장(8개까지, §21).
      종료: 0 저장 1개 이상 · 10 확정 항목 없음(후속 실행 없음, 사유는 출력) · 12 확정 항목이 있는데 저장 못 함(이상 — 멈춤)
  followup_run.py run <task> <폴더> <요청 키>
      후속 요청 → 계획 → 승인 → 끝날 때까지 조회(최대 900초) → 보고서 투영(followup-json)까지.
      종료: 0 completed·결과 수 = 항목 수·reproduced 없음 · 9 이상하게 끝남(끝 상태가 completed 아님·시한 초과·API 거부·결과 수 다름)
            · 11 reproduced 있음(VAmPI vulnerable=0 뒤면 되돌림이 안 먹었거나 판정 이상 — 멈춤, 되돌리지 않은 대상이면 기대한 결과)"""
import json
import os
import re
import sys
import time
import urllib.error
import urllib.request

BASE = "http://127.0.0.1:" + (os.environ.get("JINDO_PRODUCT_PORT") or os.environ.get("PRODUCT_PORT") or "48787")
sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
import jindo_paths as jp  # noqa: E402
LOGIN = jp.LOGIN_TXT
TERMINAL = ("completed", "failed", "cancelled", "expired", "rejected")
MAX_ITEMS = 8  # §21 실행당 8개
WAIT_SECONDS = 900


def api(method, path, body=None, tok=None):
    data = None if body is None else json.dumps(body).encode()
    req = urllib.request.Request(BASE + path, method=method, data=data)
    if body is not None:
        req.add_header("Content-Type", "application/json")
    if tok:
        req.add_header("Authorization", "Bearer " + tok)
    try:
        with urllib.request.urlopen(req, timeout=60) as r:
            raw = r.read()
            return r.status, (json.loads(raw) if raw[:1] in b"{[" else {})
    except urllib.error.HTTPError as e:
        raw = e.read()
        try:
            return e.code, json.loads(raw)
        except ValueError:
            return e.code, {}
    except (urllib.error.URLError, OSError) as e:
        return 0, {"error": type(e).__name__}


def token():
    pw = re.search(r"관리자 비밀번호: (\S+)", open(LOGIN, encoding="utf-8").read()).group(1)
    st, b = api("POST", "/api/auth/login", {"username": "ABC2LAB", "password": pw})
    pw = None
    if st != 200:
        raise SystemExit(f"admin_login_failed {st}")
    return b["token"]


def err(b):
    return str((b or {}).get("error", ""))[:80] if isinstance(b, dict) else ""


def out(**kw):
    print(json.dumps(kw, ensure_ascii=False), flush=True)


def keep(folder, name, data):
    old = os.umask(0o077)
    try:
        os.makedirs(folder, exist_ok=True)
        with open(os.path.join(folder, name), "w", encoding="utf-8") as f:
            json.dump(data, f, ensure_ascii=False, indent=1)
    finally:
        os.umask(old)


def save(task_id, folder):
    tok = token()
    st, b = api("GET", f"/api/report/diagnostic/remediation?task={task_id}&audience=internal", tok=tok)
    keep(folder, "remediation-list.json", {"status": st, "body": b})
    entries = (b or {}).get("entries") or [] if isinstance(b, dict) else []
    # 12/7 E③ 새 흐름: 확정은 고른 후보의 후속 검토가 원본 보고서의 candidate-N 항목(verification selected_access_review_e3)에 투영된다.
    # 옛 흐름 회차의 product-verdict-* 항목도 그대로 고른다.
    product = [e for e in entries if str(e.get("entry_id", "")).startswith("product-verdict-")
               or e.get("verification") == "selected_access_review_e3"]
    confirmed = [e for e in product if e.get("outcome") == "confirmed"]
    avail = [e for e in confirmed if e.get("available")]
    out(list_status=st, entries=len(entries), product_verdicts=len(product), product_confirmed=len(confirmed),
        product_confirmed_available=len(avail), outcomes=sorted({str(e.get("outcome")) for e in product}),
        unavailable_reasons=sorted({str(e.get("unavailable_reason") or e.get("reason") or "") for e in confirmed if not e.get("available")}))
    if st != 200:
        out(save="list_failed", status=st, error=err(b))
        return 12
    if not confirmed:
        out(no_followup_reason="no_selected_review_confirmed")
        return 10
    items = []
    for e in avail[:MAX_ITEMS]:
        body = {"entry_id": e["entry_id"], "expected_source_digest": e.get("source_digest", ""), "technologies": []}
        s1, r1 = api("POST", f"/api/report/diagnostic/remediation?task={task_id}", body, tok)
        retried = False
        if s1 == 400 and e.get("technologies"):
            body["technologies"] = e["technologies"][:1]
            s1, r1 = api("POST", f"/api/report/diagnostic/remediation?task={task_id}", body, tok)
            retried = True
        rec = r1 if isinstance(r1, dict) else {}
        digest = (rec.get("bundle") or {}).get("input_digest", "")
        ok = bool(s1 < 300 and rec.get("id") and digest)
        out(saved=e["entry_id"][:32], status=s1, technologies_retry=retried, error=err(r1) if s1 >= 400 else None, ok=ok)
        if ok:
            items.append({"record_id": rec["id"], "entry_id": e["entry_id"], "original_digest": digest})
    keep(folder, "state.json", {"task": int(task_id), "items": items})
    out(saved_items=len(items), skipped_over_cap=max(0, len(avail) - MAX_ITEMS))
    return 0 if items else 12


def run(task_id, folder, key):
    tok = token()
    state = json.load(open(os.path.join(folder, "state.json"), encoding="utf-8"))
    if state["task"] != int(task_id) or not state["items"]:
        out(followup="state_mismatch")
        return 9
    n = len(state["items"])
    base = f"/api/product/tasks/{task_id}/remediation-followups"
    st, b = api("POST", base, {"request_id": key, "items": state["items"]}, tok)
    keep(folder, "followup-request.json", {"status": st, "body": b})
    out(step="request", status=st, error=err(b) if st >= 400 else None, state=((b or {}).get("latest") or {}).get("state"))
    if not 200 <= st < 300:
        return 9
    # 계획 요청은 본문이 없어야 한다(ContentLength != 0이면 400 invalid_followup_request, #1073).
    st, b = api("POST", f"{base}/{key}/plan", None, tok)
    keep(folder, "followup-plan.json", {"status": st, "body": b})
    plan = (b or {}).get("plan") or {} if isinstance(b, dict) else {}
    out(step="plan", status=st, error=err(b) if st >= 400 else None, state=((b or {}).get("latest") or {}).get("state"),
        reason=((b or {}).get("latest") or {}).get("reason"), max_requests=plan.get("max_requests"),
        request_timeout_ms=plan.get("request_timeout_ms"))
    if st != 200 or not plan.get("plan_digest"):
        return 9
    st, b = api("POST", f"{base}/{key}/approve", {"plan_digest": plan["plan_digest"]}, tok)
    keep(folder, "followup-approve.json", {"status": st, "body": b})
    out(step="approve", status=st, error=err(b) if st >= 400 else None, state=((b or {}).get("latest") or {}).get("state"))
    if not 200 <= st < 300:
        return 9
    end, last, got, gst = time.time() + WAIT_SECONDS, None, {}, 0
    while time.time() < end:
        gst, got = api("GET", f"{base}?request_id={key}", tok=tok)
        latest = ((got or {}).get("latest") or {}) if isinstance(got, dict) else {}
        if latest.get("state") != last:
            last = latest.get("state")
            out(at=time.strftime("%H:%M:%S"), state=last, reason=latest.get("reason"))
        if last in TERMINAL:
            break
        time.sleep(3)
    keep(folder, "followup-final.json", {"status": gst, "body": got})
    latest = ((got or {}).get("latest") or {}) if isinstance(got, dict) else {}
    results = (got or {}).get("results") or [] if isinstance(got, dict) else []
    outcomes = [{"position": r.get("position"), "outcome": r.get("outcome"), "reason": r.get("reason"),
                 "rule_version": r.get("rule_version"), "audit_refs": len(r.get("audit_refs") or [])} for r in results]
    rs, rep = api("GET", f"/api/report/diagnostic?task={task_id}&audience=internal&format=followup-json", tok=tok)
    keep(folder, "followup-report.json", {"status": rs, "body": rep})
    proj = [{k: f.get(k) for k in ("state", "reason", "outcome", "previous_outcome", "stale")}
            for f in ((rep or {}).get("remediation_followups") or [] if isinstance(rep, dict) else [])]
    odd = []
    if last != "completed":
        odd.append(f"end_state:{last}" if last in TERMINAL else f"timeout_or_unread:{last}")
    if len(outcomes) != n:
        odd.append(f"results:{len(outcomes)}/{n}")
    reproduced = sum(1 for o in outcomes if o["outcome"] == "reproduced")
    out(final=last, final_reason=latest.get("reason"), items=n, results=outcomes,
        counts={k: sum(1 for o in outcomes if o["outcome"] == k) for k in ("fixed", "reproduced", "inconclusive")},
        execution_task=latest.get("execution_task"), report_status=rs, report_projection=proj, odd=odd)
    if odd:
        return 9
    return 11 if reproduced else 0


def main(argv):
    if len(argv) >= 4 and argv[1] == "save":
        return save(argv[2], argv[3])
    if len(argv) >= 5 and argv[1] == "run":
        return run(argv[2], argv[3], argv[4])
    print(__doc__)
    return 1


if __name__ == "__main__":
    sys.exit(main(sys.argv))
