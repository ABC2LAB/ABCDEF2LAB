#!/usr/bin/env python3
"""회차의 제외 경로 닿음 건수(2026-12-01 사용자): crAPI 제외 경로는 '승인 범위에서 제외'(점검 입력 excluded_paths → E② 정책·탐색 경계)로
넣고, 회차 요약에 제외 경로에 닿은 요청 수(0이어야 함)를 넣는다. 세 곳을 본다.
  1) 설정: 초안 입력 excluded_paths가 계획의 제외 목록과 같은지, control-policy 응답에 그 목록이 실렸는지
  2) E② 요청 기록(/api/tasks/{task}/e2-flow/requests 전체): 제외 패턴에 맞는 줄 수, 그중 상세가 allowed+request_written인 줄(= 대상에 나간 것)
  3) 대상 수신(대상 앱 컨테이너 로그, 회차 시간 창): 접근 로그 줄 수와 제외 패턴에 맞는 줄 수(앱이 접근 로그를 안 남기면 parsed 0)
제외 판정은 workbench-workflow-transport.cjs excludedBy와 같게(조각 단위·"*" 한 조각·";" 앞 이름·대소문자 무시).
값(토큰·응답·로그 원문)은 출력하지 않는다. 건수·패턴·상태 코드만.
사용: excluded_hits.py <대상 nodegoat|crapi|vampi|juiceshop> <task> <draft id> <since ISO> <until ISO>"""
import collections
import json
import os
import re
import subprocess
import sys
import urllib.error
import urllib.request

T, TASK, DRAFT, SINCE, UNTIL = sys.argv[1:6]
BASE = "http://127.0.0.1:" + (os.environ.get("JINDO_PRODUCT_PORT") or os.environ.get("PRODUCT_PORT") or "48787")
sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
import jindo_paths as jp  # noqa: E402
R = jp.STATE
PLAN = json.load(open(f"{jp.INSTALL}/ui-plan.{T}.json", encoding="utf-8"))
PATTERNS = list(PLAN.get("exclusions") or [])
# Juice Shop(감독 D-62)은 접근 로그를 컨테이너 안 파일(logs/access.log.*)에 쓰고 표준 출력에는 안 남긴다 → 3)은 parsed 0이 정상이다.
APP = {"nodegoat": f"{jp.PROJECT}-nodegoat-1", "crapi": f"{jp.PROJECT}-crapi-web-1", "vampi": f"{jp.PROJECT}-vampi-1",
       "juiceshop": f"{jp.PROJECT}-juiceshop-1"}[T]
ADMIN = re.search(r"관리자 비밀번호: (\S+)", open(f"{R}/private/login.txt", encoding="utf-8").read()).group(1)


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


def fold(a, b):
    return a.lower() == b.lower() or a.upper() == b.upper()


def excluded_by(path, pattern):
    if pattern == "/":
        return True
    actual = path.strip("/").split("/")
    parts = pattern.strip("/").split("/")
    if len(actual) < len(parts):
        return False
    return all(p == "*" or fold(p, actual[i]) or fold(p, actual[i].split(";")[0]) for i, p in enumerate(parts))


def hit(path):
    return next((p for p in PATTERNS if excluded_by(path, p)), None)


def find_key(obj, key):
    if isinstance(obj, dict):
        for k, v in obj.items():
            if k == key:
                yield v
            yield from find_key(v, key)
    elif isinstance(obj, list):
        for v in obj:
            yield from find_key(v, key)


out = {"target": T, "patterns": len(PATTERNS)}
st, b = api("POST", "/api/auth/login", {"username": "ABC2LAB", "password": ADMIN})
tok = b.get("token") if st == 200 else None
if not tok:
    print(json.dumps({"error": f"login_{st}"}))
    sys.exit(2)

# 1) 설정
st, d = api("GET", f"/api/diagnoses/v2/drafts/{DRAFT}/status", tok=tok)
draft = d.get("draft") if isinstance(d.get("draft"), dict) else d
saved = ((draft or {}).get("input") or {}).get("excluded_paths") or ""
saved_list = [x for x in saved.split("\n") if x]
out["draft_input"] = {"status": st, "excluded_paths": len(saved_list), "same_as_plan": saved_list == PATTERNS}
st, pol = api("GET", f"/api/tasks/{TASK}/control-policy", tok=tok)
found = []
for v in find_key(pol, "excluded_paths"):
    if isinstance(v, dict) and isinstance(v.get("paths"), list):
        found.append(v["paths"])
    elif isinstance(v, list):
        found.append(v)
    elif isinstance(v, str):
        found.append([x for x in v.split("\n") if x])
# control-policy 보기(abc2lab.control-policy-view/v1)에는 제외 칸이 없다(12/1 확인: accounts·limits·rules 등만). 있으면 같이 본다.
out["control_policy"] = {"status": st, "excluded_lists": len(found), "same_as_plan": any(sorted(f) == sorted(PATTERNS) for f in found),
                         "max_requests": ((pol or {}).get("limits") or {}).get("max_requests")}

# 2) E② 요청 기록
rows, cursor, pages, total = [], "", 0, None
while pages < 500:
    st, page = api("GET", f"/api/tasks/{TASK}/e2-flow/requests?limit=200" + (f"&cursor={cursor}" if cursor else ""), tok=tok)
    if st != 200 or not isinstance(page.get("rows"), list):
        out["e2_requests_error"] = st
        break
    rows += page["rows"]
    total = page.get("total")
    pages += 1
    cursor = "" if page.get("next_cursor") is None else str(page["next_cursor"])
    if not cursor:
        break
states = collections.Counter(str(r.get("path_detail_state")) for r in rows)
matched = [r for r in rows if r.get("path") and hit(r["path"])]
written, denied, other = collections.Counter(), collections.Counter(), collections.Counter()
for r in matched:
    st, det = api("GET", f"/api/tasks/{TASK}/e2-flow/requests/{r.get('call_ref')}/{r.get('attempt_id')}", tok=tok)
    key = f"{r.get('method')} {hit(r['path'])}"
    if st == 200 and det.get("decision") == "allowed" and det.get("request_written") is True:
        written[key] += 1
    elif st == 200 and det.get("request_written") is not True:
        denied[f"{key} {det.get('decision')}|{det.get('reason')}"] += 1
    else:
        other[f"{key} detail_{st}"] += 1
out["e2_requests"] = {"rows": len(rows), "total": total, "path_detail_state": dict(states), "excluded_rows": len(matched),
                      "excluded_written": sum(written.values()), "written_by_pattern": dict(written),
                      "excluded_not_written": dict(denied), "excluded_unclassified": dict(other)}

# 3) 대상 수신(앱 접근 로그, 회차 시간 창)
try:
    log = subprocess.run(["docker", "logs", "--since", SINCE, "--until", UNTIL, APP], capture_output=True, text=True,
                         errors="replace", timeout=120)
    text = log.stdout + "\n" + log.stderr
    line = re.compile(r'"(GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS) (\S+) HTTP/[0-9.]+" (\d{3})')
    parsed, hits = 0, collections.Counter()
    for m in line.finditer(text):
        parsed += 1
        path = m.group(2).split("?", 1)[0]
        p = hit(path)
        if p:
            hits[f"{m.group(1)} {p} {m.group(3)}"] += 1
    out["target_receipt"] = {"container": APP.replace(f"{jp.PROJECT}-", ""), "docker_rc": log.returncode, "parsed_lines": parsed,
                             "excluded_received": sum(hits.values()), "by_pattern_status": dict(hits)}
except (OSError, subprocess.SubprocessError) as e:
    out["target_receipt"] = {"error": type(e).__name__}
print(json.dumps(out, ensure_ascii=False))
