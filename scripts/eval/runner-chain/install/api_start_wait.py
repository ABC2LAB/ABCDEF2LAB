#!/usr/bin/env python3
"""리허설 설치에서 점검 하나를 API로 만들고 시작한 뒤, 끝날 때까지 상태만 지켜본다(11/26 #964 확인용).
범위 선택·승인은 하지 않는다(승인 모드에서 범위 확인 대기 중 시간 상한에 닿는 경우를 재현). 출력: 흐름 단계 변화와 끝 상태 칸.
사용: venv python api_start_wait.py <workflow_mode> <최대 분>"""
import json, os, secrets, sys, time
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import rh_ui
import urllib.request, urllib.error
from map_evidence import BASE


def api(method, path, body=None, token=None, headers=None):
    # api_start.py·api_approval_run.py는 가져오면 점검을 만들어 버리므로(맨 위 실행 코드) 같은 호출을 여기 둔다.
    req = urllib.request.Request(BASE + path, method=method, data=None if body is None else json.dumps(body).encode())
    req.add_header("Content-Type", "application/json")
    if token:
        req.add_header("Authorization", "Bearer " + token)
    for k, v in (headers or {}).items():
        req.add_header(k, v)
    try:
        with urllib.request.urlopen(req, timeout=30) as r:
            raw = r.read(); return r.status, (json.loads(raw) if raw[:1] in b"{[" else {})
    except urllib.error.HTTPError as e:
        raw = e.read()
        try:
            return e.code, json.loads(raw)
        except ValueError:
            return e.code, {}

mode, limit = sys.argv[1], float(sys.argv[2])
V = "diagnosis-api.v2"
t = rh_ui.admin_token(rh_ui.login_values())
st, cat = api("GET", "/api/diagnoses/v2/catalog", token=t)
profiles = (cat.get("profiles") or cat.get("catalog", {}).get("profiles") or []) if isinstance(cat, dict) else []
pid = next((p.get("id") or p.get("profile_id") for p in profiles if isinstance(p, dict)), None)
import os
# 11/27: 대상·제외 경로를 env로(TARGET_URL, EXCLUDED_PATHS 줄바꿈 구분). 없으면 VAmPI·제외 없음(이전과 같음).
inp = {"target_url": os.environ.get("TARGET_URL", "https://vampi.test:9443/"), "profile_id": pid, "workflow_mode": mode,
       "exclusions_reviewed": True, "backup_confirmed": True}
if os.environ.get("EXCLUDED_PATHS"):
    inp["excluded_paths"] = os.environ["EXCLUDED_PATHS"]
st, d = api("POST", "/api/diagnoses/v2/drafts", {"version": V, "input": inp}, token=t, headers={"Idempotency-Key": secrets.token_hex(16)})
draft = d.get("draft") if isinstance(d, dict) and isinstance(d.get("draft"), dict) else d
print(json.dumps({"create": st, "state": (draft or {}).get("state"), "error": d.get("error") if isinstance(d, dict) else None}), flush=True)
if st not in (200, 201) or draft.get("state") != "ready":
    raise SystemExit(3)
did = draft["id"]
import os
if os.environ.get("DRAFT_FILE"):
    # 다른 감시(계정 인증·e2-flow)가 같은 점검을 읽도록 초안 ID를 파일로 넘긴다(0600, ID는 비밀이 아님).
    fd = os.open(os.environ["DRAFT_FILE"], os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(fd, "w") as f:
        f.write(did)
if os.environ.get("HOLD_FILE"):
    # 11/27 #996: 시작 전에 다른 쪽이 회차 상태 폴더를 준비할 수 있게 표지 파일이 생길 때까지 기다린다(최대 300초)
    import time as _t
    for _ in range(300):
        if os.path.exists(os.environ["HOLD_FILE"]):
            break
        _t.sleep(1)
st, r = api("POST", f"/api/diagnoses/v2/drafts/{did}/start", {"version": V, "expected_revision": draft["revision"]}, token=t,
            headers={"Idempotency-Key": secrets.token_hex(16)})
print(json.dumps({"start": st, "error": r.get("error") if isinstance(r, dict) else None}), flush=True)
prev, end = None, time.time() + limit * 60
while time.time() < end:
    st, s = api("GET", f"/api/diagnoses/v2/drafts/{did}/status", token=t)
    dr = s.get("draft") if isinstance(s, dict) and isinstance(s.get("draft"), dict) else {}
    st2, w = api("GET", f"/api/product/workflows/{did}", token=t)
    stage = ((w.get("workflow") or w) if isinstance(w, dict) else {}).get("stage")
    key = (dr.get("state"), dr.get("phase"), stage)
    if key != prev:
        print(json.dumps({"at": time.strftime("%H:%M:%S"), "state": key[0], "phase": key[1], "stage": stage}), flush=True)
        prev = key
    if dr.get("state") in ("completed", "cancelled", "failed", "unknown"):
        print(json.dumps({"final": {k: dr.get(k) for k in ("state", "outcome", "closing_reason", "reason_code", "drain_complete",
                                                          "result_ready", "intent_outcomes", "run_result")}, "draft": did[:20]}, ensure_ascii=False), flush=True)
        # 끝 상태 응답의 칸 이름과 작은 값(문자·수·참거짓)만 따로 남긴다(무엇이 어느 칸에 오는지 보려고, 값 큰 칸은 이름만).
        flat = {k: (v if isinstance(v, (str, int, float, bool)) or v is None else type(v).__name__) for k, v in dr.items()}
        print(json.dumps({"final_fields": flat}, ensure_ascii=False)[:1500], flush=True)
        job = s.get("job") if isinstance(s, dict) else None
        if isinstance(job, dict):
            print(json.dumps({"job": {k: job.get(k) for k in ("state", "outcome", "closing_reason", "reason_code", "run_result", "intent_outcomes")}}, ensure_ascii=False)[:1500], flush=True)
        break
    time.sleep(2)
