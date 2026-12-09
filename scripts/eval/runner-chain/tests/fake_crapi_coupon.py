#!/usr/bin/env python3
"""쿠폰 시드 점검 시험용 가짜 crAPI(identity 로그인 + community validate-coupon). 원본 crAPI처럼 있는 코드는 200·쿠폰 JSON,
없는 코드는 500. 사용: fake_crapi_coupon.py <포트 파일> <모드>
모드: normal · seed_missing(시드도 500) · error_echo(500인데 본문에 보낸 코드) · login_fail(로그인 401) · wrong_code(200인데 다른 코드) · not_json(200인데 JSON 아님) · random_200
받은 요청은 같은 폴더 requests.jsonl에 경로·본문 키만 남긴다."""
import http.server
import json
import os
import sys

PORT_FILE, MODE = sys.argv[1], sys.argv[2]
LOG = os.path.join(os.path.dirname(PORT_FILE), "requests.jsonl")
SEED = {"TRAC075": "75"}


class H(http.server.BaseHTTPRequestHandler):
    def log_message(self, *a):
        pass

    def send(self, st, body, raw=False):
        data = body if raw else json.dumps(body).encode()
        self.send_response(st)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers.get("Content-Length") or 0)) or b"{}")
        with open(LOG, "a", encoding="utf-8") as f:
            f.write(json.dumps({"path": self.path, "keys": sorted(body), "auth": bool(self.headers.get("Authorization"))}) + "\n")
        if self.path == "/identity/api/auth/login":
            if MODE == "login_fail":
                return self.send(401, {"message": "bad"})
            return self.send(200, {"token": "t0k"})
        if self.path == "/community/api/v2/coupon/validate-coupon":
            if self.headers.get("Authorization") != "Bearer t0k":
                return self.send(401, {})
            code = body.get("coupon_code")
            if MODE == "error_echo":
                return self.send(500, {"coupon_code": code})
            if MODE == "random_200":
                return self.send(200, {"coupon_code": code, "amount": "1"})
            if code in SEED and MODE != "seed_missing":
                if MODE == "wrong_code":
                    return self.send(200, {"coupon_code": "OTHER", "amount": "1"})
                if MODE == "not_json":
                    return self.send(200, b"<html>", raw=True)
                return self.send(200, {"coupon_code": code, "amount": SEED[code]})
            return self.send(500, {})
        self.send(404, {})


srv = http.server.HTTPServer(("127.0.0.1", 0), H)
with open(PORT_FILE + ".tmp", "w") as f:
    f.write(str(srv.server_address[1]))
os.replace(PORT_FILE + ".tmp", PORT_FILE)
srv.serve_forever()
