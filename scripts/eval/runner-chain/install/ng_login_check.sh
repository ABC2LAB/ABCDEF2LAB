#!/bin/bash
# NodeGoat 회차 직전 시드 계정 로그인 확인(사용자 11/26 결정 (가)): 제품의 쿠키 로그인 성공 판정이 틀린 비밀번호도 '인증됨'으로
# 볼 수 있어서(#955 §1.2), 회차 전에 두 시드 계정이 302 /dashboard를 받는지 직접 확인하고 기록한다. 회차 전에만 돌린다.
# 대상 망(내부 망)의 일회용 컨테이너(NodeGoat 이미지의 node)로 앞단 https://nodegoat.test:9443 과 web:4000 둘 다 부른다.
# 비밀번호는 env로만 넘기고 출력하지 않는다. 출력: 계정별 상태·위치·쿠키 이름. 둘 다 302 /dashboard면 종료 코드 0.
set -euo pipefail
. "$(dirname "$0")/env.sh"
OUT=${1:-$R/obs-nodegoat/login-check-$(date -u +%Y%m%dt%H%M%Sz).json}
mkdir -p -m 700 "$(dirname "$OUT")"
NET=$(docker network ls --format '{{.Name}}' | grep -E "^${COMPOSE_PROJECT_NAME}_target$")
# 시드 비밀번호는 저장소에 두지 않는다(환경변수 또는 $JINDO_SECRETS/nodegoat-accounts.json — jindo_paths.nodegoat_seed_passwords).
# 값이 docker 명령줄(ps에 보임)에 나오지 않게 내보낸 환경변수 이름만 -e로 넘긴다.
NG_ACCOUNTS=$(python3 -I -c 'import json, sys; sys.path.insert(0, sys.argv[1]); import jindo_paths as jp; print(json.dumps(jp.nodegoat_seed_passwords()))' "$JINDO_HOME")
export NG_ACCOUNTS
docker run --rm --network "$NET" -e NG_ACCOUNTS -e NODE_TLS_REJECT_UNAUTHORIZED=0 abc2lab-practice-nodegoat:c5cb68a7084e node -e '
const http = require("http"), https = require("https"), qs = require("querystring");
const acc = JSON.parse(process.env.NG_ACCOUNTS);
function post(base, user, pass) { return new Promise(r => { const data = qs.stringify({userName: user, password: pass});
  const mod = base.startsWith("https") ? https : http, u = new URL(base + "/login");
  const q = mod.request({hostname: u.hostname, port: u.port, path: u.pathname, method: "POST",
    headers: {"Content-Type": "application/x-www-form-urlencoded", "Content-Length": Buffer.byteLength(data)}},
    res => { res.resume(); res.on("end", () => r({status: res.statusCode, location: res.headers.location || null,
      cookies: (res.headers["set-cookie"] || []).map(c => c.split("=")[0])})); });
  q.on("error", e => r({error: e.code})); q.write(data); q.end(); }); }
(async () => { const out = {};
  for (const base of ["https://nodegoat.test:9443", "http://nodegoat:4000"]) { out[base] = {};
    for (const u of ["user1", "user2"]) out[base][u] = await post(base, u, acc[u]);
    out[base].wrong_password = await post(base, "user1", acc.user1 + "x"); }
  const ok = ["user1", "user2"].every(u => Object.keys(out).every(b => out[b][u].status === 302 && out[b][u].location === "/dashboard"));
  console.log(JSON.stringify({at: new Date().toISOString(), seeds_ok: ok, results: out}));
  process.exit(ok ? 0 : 1); })();' | tee "$OUT"
