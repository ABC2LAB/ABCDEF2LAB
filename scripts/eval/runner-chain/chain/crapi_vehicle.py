#!/usr/bin/env python3
"""crAPI 정비 보고서 E③ 선언 준비(사용자 12/1 밤): A 계정이 차량 하나를 등록하고(가입 메일로 받은 VIN·PIN), 정비 보고서를 하나 만든 뒤
조회 응답 모양을 본다. 대상 쪽 준비라 crapi-workshop 컨테이너 안 python으로 내부 서비스(identity·workshop·mailhog)에 보낸다
(회차 전 준비 구간만). 자격은 stdin으로 넘기고, VIN·PIN·토큰·보고서 내용 같은 값은 출력·기록하지 않는다.
출력: 상태 코드, 응답 칸 이름(모양), 개수, 값이 있는지 여부뿐.
사용: crapi_vehicle.py <compose 프로젝트> <login.txt> <A 라벨> <B 라벨>   — 등록·보고서 만들기(차량이 이미 있으면 등록은 건너뜀)"""
import json
import re
import subprocess
import sys

LINE = re.compile(r"시험 계정 (\S+): 아이디 (\S+) / 비밀번호 (\S+)")
IN_CONTAINER = r'''
import json, re, sys, time, urllib.request, urllib.error, urllib.parse
cfg = json.loads(sys.stdin.read())
ID = "http://crapi-identity:8080"; WS = "http://127.0.0.1:8000"; MAIL = "http://crapi-mailhog:8025"
def call(method, url, body=None, token=None):
    req = urllib.request.Request(url, method=method, data=None if body is None else json.dumps(body).encode())
    req.add_header("Content-Type", "application/json")
    if token:
        req.add_header("Authorization", "Bearer " + token)
    try:
        with urllib.request.urlopen(req, timeout=20) as r:
            raw = r.read(); st = r.status
    except urllib.error.HTTPError as e:
        raw = e.read(); st = e.code
    except Exception as e:
        return 0, {"_error": type(e).__name__}
    try:
        return st, json.loads(raw or b"{}")
    except ValueError:
        return st, {"_not_json": len(raw)}
def shape(v, d=0):
    if isinstance(v, dict):
        return {k: shape(x, d + 1) for k, x in v.items()} if d < 3 else "dict"
    if isinstance(v, list):
        return [shape(v[0], d + 1), "len=%d" % len(v)] if v else []
    return type(v).__name__
out = {}
tok = {}
for k in ("a", "b"):
    st, b = call("POST", ID + "/identity/api/auth/login", {"email": cfg[k]["username"], "password": cfg[k]["password"]})
    out["login_" + k] = st
    tok[k] = b.get("token") if isinstance(b, dict) else None
st, vs = call("GET", ID + "/identity/api/v2/vehicle/vehicles", token=tok["a"])
out["vehicles_before"] = {"status": st, "count": len(vs) if isinstance(vs, list) else None}
if isinstance(vs, list) and not vs:
    def find_mail():
        q = urllib.parse.urlencode({"kind": "to", "query": cfg["a"]["username"]})
        st, m = call("GET", MAIL + "/api/v2/search?" + q)
        items = (m or {}).get("items") or [] if isinstance(m, dict) else []
        # v2 검색 결과에는 본문이 비어 있어 v1 메시지로 다시 받는다. 본문은 quoted-printable HTML이다("VIN: … and Pincode: …").
        import quopri
        for it in reversed(items):
            one = call("GET", MAIL + "/api/v1/messages/" + urllib.parse.quote(str(it.get("ID") or "")))[1]
            body = ((one.get("Content") or {}).get("Body") or "") if isinstance(one, dict) else ""
            text = re.sub(r"<[^>]+>", " ", quopri.decodestring(body.encode()).decode("utf-8", "replace"))
            vin = re.search(r"\bVIN:\s*([A-Z0-9]{17})\b", text)
            pin = re.search(r"\bPincode:\s*([0-9]{4})\b", text)
            if vin and pin:
                return st, len(items), vin.group(1), pin.group(1)
        return st, len(items), None, None
    st, n, vin, pin = find_mail()
    out["mail_search"] = {"status": st, "messages": n, "vin_pin_found": bool(vin and pin)}
    if not (vin and pin):
        st, _ = call("POST", ID + "/identity/api/v2/vehicle/resend_email", {}, token=tok["a"])
        out["resend_email"] = st
        time.sleep(3)
        st, n, vin, pin = find_mail()
        out["mail_search_after_resend"] = {"status": st, "messages": n, "vin_pin_found": bool(vin and pin)}
    if vin and pin:
        st, b = call("POST", ID + "/identity/api/v2/vehicle/add_vehicle", {"vin": vin, "pincode": pin}, token=tok["a"])
        out["add_vehicle"] = {"status": st, "shape": shape(b)}
    vin = pin = None
st, vs = call("GET", ID + "/identity/api/v2/vehicle/vehicles", token=tok["a"])
out["vehicles_after"] = {"status": st, "count": len(vs) if isinstance(vs, list) else None, "shape": shape(vs)}
vin = vs[0].get("vin") if isinstance(vs, list) and vs and isinstance(vs[0], dict) else None
st, ms = call("GET", WS + "/workshop/api/mechanic/", token=tok["a"])
mechs = (ms or {}).get("mechanics") if isinstance(ms, dict) else None
out["mechanics"] = {"status": st, "shape": shape(ms)}
code = mechs[0].get("mechanic_code") if mechs else None
if vin and code:
    st, b = call("POST", WS + "/workshop/api/merchant/contact_mechanic",
                 {"mechanic_code": code, "problem_details": "jindo rehearsal maintenance check", "vin": vin,
                  "mechanic_api": WS + "/workshop/api/mechanic/receive_report", "repeat_request_if_failed": False, "number_of_repeats": 1},
                 token=tok["a"])
    out["contact_mechanic"] = {"status": st, "shape": shape(b)}
    link = json.dumps(b)
    m = re.search(r"report_id=([0-9]+)", link)
    rid = m.group(1) if m else None
    out["report_id_found"] = bool(rid)
    if rid:
        for who, t in (("a", tok["a"]), ("b", tok["b"]), ("none", None)):
            st, r = call("GET", WS + "/workshop/api/mechanic/mechanic_report?report_id=" + rid, token=t)
            out["report_read_" + who] = {"status": st, "shape": shape(r) if who == "a" else None}
        st, r = call("GET", WS + "/workshop/api/mechanic/service_requests", token=tok["a"])
        out["service_requests_a"] = {"status": st, "shape": shape(r)}
print(json.dumps(out))
'''


def main():
    project, login_txt, label_a, label_b = sys.argv[1:5]
    accts = {}
    for line in open(login_txt, encoding="utf-8"):
        m = LINE.match(line.strip())
        if m:
            accts[m.group(1)] = {"username": m.group(2), "password": m.group(3)}
    if label_a not in accts or label_b not in accts:
        raise SystemExit("accounts_missing")
    cfg = {"a": accts[label_a], "b": accts[label_b]}
    done = subprocess.run(["docker", "exec", "-i", f"{project}-crapi-workshop-1", "python3", "-c", IN_CONTAINER], input=json.dumps(cfg),
                          capture_output=True, text=True, timeout=180)
    cfg = accts = None
    if done.returncode != 0 or not done.stdout.strip():
        print(json.dumps({"error": "exec_failed", "rc": done.returncode, "stderr_lines": len(done.stderr.splitlines())}))
        return 1
    res = json.loads(done.stdout.strip().splitlines()[-1])
    print(json.dumps(res, ensure_ascii=False))
    ok = (res.get("vehicles_after") or {}).get("count") and res.get("report_id_found") and (res.get("report_read_a") or {}).get("status") == 200
    return 0 if ok else 1


if __name__ == "__main__":
    sys.exit(main())
