#!/usr/bin/env python3
"""Juice Shop 선언이 실제 응답과 맞는지 모양만 본다(감독 D-62, 설치만 띄운 확인 때 — 회차 전, 모델 호출 없음).
선언(chain/juiceshop_declaration.py): 신원 GET /rest/2fa/status의 email, 종류 users GET /api/Users/{id}의 data.email(소유자)·
createdAt·lastLoginIp(소유자 전용, 비면 제품이 데이터 지문을 안 남김). 여기서는 계정 A·B와 세션 없음으로 그 경로를 한 번씩 읽어
상태 코드·Content-Type·칸이 있는지·비었는지·소유자 칸이 그 계정과 같은지(참거짓)만 출력한다. 값(이메일·id·토큰·응답 본문)은 출력하지 않는다.
요청은 juiceshop 컨테이너 안 node로 127.0.0.1:3000에 보낸다(대상 망 밖으로 안 나감). 읽기(GET)와 로그인 POST만 보낸다.
사용: juiceshop_shapes.py [--out <json>]     종료: 0(선언대로 읽힘) · 1(어긋남) · 2(못 돌림)"""
import json
import os
import subprocess
import sys

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
sys.path.insert(0, os.path.join(os.path.dirname(os.path.dirname(os.path.abspath(__file__))), "install"))
import jindo_paths as jp  # noqa: E402
import juiceshop_js as js  # noqa: E402

CONTAINER = f"{jp.PROJECT}-juiceshop-1"
SCRIPT = r'''// jindo:juiceshop-shapes
const fs = require('fs')
const input = JSON.parse(fs.readFileSync(0, 'utf8'))
const B = 'http://127.0.0.1:3000'
async function call (method, path, body, token) {
  const headers = { 'Content-Type': 'application/json' }
  if (token) headers.Authorization = 'Bearer ' + token
  try {
    const r = await fetch(B + path, { method, headers, body: body === undefined ? undefined : JSON.stringify(body) })
    const ct = (r.headers.get('content-type') || '').split(';')[0]
    let j = null
    try { j = await r.json() } catch (e) { j = null }
    return { status: r.status, ct, j }
  } catch (e) { return { status: 0, ct: '', j: null } }
}
const filled = v => v !== undefined && v !== null && v !== ''
function userShape (res, email) {
  const d = res.j && res.j.data ? res.j.data : null
  return { status: res.status, content_type: res.ct, data: !!d, owner_matches: !!(d && d.email === email),
    createdAt: !!(d && filled(d.createdAt)), lastLoginIp: !!(d && filled(d.lastLoginIp)), password_field: !!(d && 'password' in d) }
}
(async () => {
  const out = { accounts: {} }
  const tok = {}; const ids = {}
  for (const [label, a] of Object.entries(input.accounts)) {
    const l = await call('POST', '/rest/user/login', { email: a.email, password: a.password })
    tok[label] = l.j && l.j.authentication ? l.j.authentication.token : null
    const s = await call('GET', '/rest/2fa/status', undefined, tok[label])
    const p = tok[label] ? JSON.parse(Buffer.from(tok[label].split('.')[1], 'base64url').toString('utf8')) : null
    ids[label] = p && p.data ? p.data.id : null
    out.accounts[label] = { login: l.status, identity: s.status, identity_content_type: s.ct,
      identity_email_matches: !!(s.j && s.j.email === a.email), user_id_in_token: ids[label] !== null && ids[label] !== undefined }
  }
  const [A, Bl] = Object.keys(input.accounts)
  const anonIdentity = await call('GET', '/rest/2fa/status')
  out.identity_anonymous = anonIdentity.status
  if (ids[A] !== null && ids[A] !== undefined) {
    out.owner_read = userShape(await call('GET', '/api/Users/' + ids[A], undefined, tok[A]), input.accounts[A].email)
    out.cross_read = userShape(await call('GET', '/api/Users/' + ids[A], undefined, tok[Bl]), input.accounts[A].email)
    out.anonymous_read = (await call('GET', '/api/Users/' + ids[A])).status
  }
  console.log(JSON.stringify(out))
})()
'''


def judge(r: dict) -> list[str]:
    """선언대로 읽히는지: 어긋난 항목 이름 목록(비면 맞음). 교차 읽기가 열렸는지는 판정하지 않는다(그건 회차·E③ 몫)."""
    bad = []
    for label, row in (r.get("accounts") or {}).items():
        if row.get("login") != 200 or row.get("identity") != 200 or not row.get("identity_email_matches") \
                or row.get("identity_content_type") != "application/json" or not row.get("user_id_in_token"):
            bad.append(f"identity:{label}")
    if r.get("identity_anonymous") not in (401, 403):
        bad.append("identity_anonymous_not_blocked")
    owner = r.get("owner_read") or {}
    if not (owner.get("status") == 200 and owner.get("content_type") == "application/json" and owner.get("owner_matches")
            and owner.get("createdAt") and owner.get("lastLoginIp")):
        bad.append("owner_read")
    if owner.get("password_field"):
        bad.append("owner_read_has_password_field")
    return bad


def main(argv: list[str]) -> int:
    out_path = argv[1] if len(argv) == 2 and argv[0] == "--out" else None
    if argv and out_path is None:
        print(__doc__.strip().splitlines()[-1])
        return 2
    accounts = jp.juiceshop_accounts(create=False)
    done = subprocess.run(["docker", "exec", "-i", CONTAINER, js.NODE, "-e", SCRIPT],
                          input=json.dumps({"accounts": {k: {"email": v["email"], "password": v["password"]} for k, v in accounts.items()}}),
                          capture_output=True, text=True, timeout=180)
    accounts = None
    result = js.last_json(done.stdout)
    if result is None:
        print(json.dumps({"juiceshop_shapes": None, "exec_rc": done.returncode}))
        return 2
    result["mismatches"] = judge(result)
    text = json.dumps(result)
    print(text)
    if out_path:
        fd = os.open(out_path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
        with os.fdopen(fd, "w", encoding="utf-8") as f:
            f.write(text + "\n")
    return 0 if not result["mismatches"] else 1


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
