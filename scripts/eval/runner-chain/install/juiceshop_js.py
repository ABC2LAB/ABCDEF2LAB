"""Juice Shop 시험 계정 가입·확인 대본(컨테이너 안 node로 127.0.0.1:3000에 보냄, 감독 D-62·D-64). 제품 회차(O, install/prep_juiceshop.py
— 가입 API)와 원본(B, b/target_images.py — users.yml에 구운 파생 이미지 확인)이 같은 대본으로 확인한다:
  로그인(POST /rest/user/login) 200 + 토큰 → 비밀번호가 맞음
  GET /rest/2fa/status(헤더 토큰)의 email == 자격 파일 email → 신원 경로·이메일이 맞음
  토큰 본문(JWT payload data)의 email·role == 자격 파일 email·EXPECTED_ROLE → 역할이 맞음
이미지가 distroless라 셸·curl이 없어 node(/nodejs/bin/node)로 돈다. 자격은 표준 입력으로만, 출력은 상태 코드·참거짓뿐이다.
입력: {"wait_seconds": n, "register": bool, "role": "customer", "accounts": {라벨: {email, password, security_answer}}}"""
import hashlib
import json

NODE = "/nodejs/bin/node"
EXPECTED_ROLE = "customer"   # 가입 API 기본 역할 — B 파생 이미지도 이 역할로 굽는다
LABEL = "jindo.juiceshop.accounts"   # B 파생 이미지에 구운 계정 지문(값 없음)을 담는 이미지 라벨

SCRIPT = r'''// jindo:juiceshop-accounts
const fs = require('fs')
const input = JSON.parse(fs.readFileSync(0, 'utf8'))
const B = 'http://127.0.0.1:3000'
async function call (method, path, body, token) {
  const headers = { 'Content-Type': 'application/json' }
  if (token) headers.Authorization = 'Bearer ' + token
  try {
    const r = await fetch(B + path, { method, headers, body: body === undefined ? undefined : JSON.stringify(body) })
    let j = null
    try { j = await r.json() } catch (e) { j = null }
    return [r.status, j]
  } catch (e) { return [0, null] }
}
function payload (tok) {
  try { return JSON.parse(Buffer.from(tok.split('.')[1], 'base64url').toString('utf8')) } catch (e) { return null }
}
(async () => {
  const deadline = Date.now() + input.wait_seconds * 1000
  let ready = false
  while (Date.now() < deadline) {
    const [s] = await call('GET', '/rest/admin/application-version')
    if (s === 200) { ready = true; break }
    await new Promise(resolve => setTimeout(resolve, 2000))
  }
  if (!ready) { console.log(JSON.stringify({ ready: false })); return }
  const out = { ready: true, accounts: {} }
  let q = null
  if (input.register) {
    const [qs, qb] = await call('GET', '/api/SecurityQuestions')
    q = qb && Array.isArray(qb.data) ? (qb.data.find(x => x.id === 1) || qb.data[0] || null) : null
    out.security_questions = qs
    out.question = q !== null
  }
  for (const [label, a] of Object.entries(input.accounts)) {
    const row = {}
    if (input.register) {
      const [s1, b1] = await call('POST', '/api/Users', { email: a.email, password: a.password, passwordRepeat: a.password, securityQuestion: q, securityAnswer: a.security_answer })
      row.register = s1
      const uid = b1 && b1.data ? b1.data.id : null
      row.user_id = uid !== null && uid !== undefined
      if (q && row.user_id) {
        const [s2] = await call('POST', '/api/SecurityAnswers', { UserId: uid, answer: a.security_answer, SecurityQuestionId: q.id })
        row.security_answer = s2
      }
    }
    const [s3, b3] = await call('POST', '/rest/user/login', { email: a.email, password: a.password })
    row.login = s3
    const tok = b3 && b3.authentication ? b3.authentication.token : null
    row.token = typeof tok === 'string' && tok.length > 20
    if (row.token) {
      const p = payload(tok)
      const d = p && p.data ? p.data : {}
      row.token_email_matches = d.email === a.email
      row.role_matches = d.role === input.role
      const [s4, b4] = await call('GET', '/rest/2fa/status', undefined, tok)
      row.identity = s4
      row.identity_email_matches = !!(b4 && b4.email === a.email)
    }
    out.accounts[label] = row
  }
  console.log(JSON.stringify(out))
})()
'''


def ok(result: dict, labels, register: bool) -> bool:
    """모든 라벨이 로그인·신원 이메일·토큰 이메일·역할까지 맞는지(가입이면 가입·보안 답도)."""
    rows = (result or {}).get("accounts") or {}
    if not (result or {}).get("ready") or sorted(rows) != sorted(labels):
        return False
    for r in rows.values():
        if register and not (r.get("register") in (200, 201) and r.get("user_id") and r.get("security_answer") in (200, 201)):
            return False
        if not (r.get("login") == 200 and r.get("token") and r.get("identity") == 200 and r.get("identity_email_matches")
                and r.get("token_email_matches") and r.get("role_matches")):
            return False
    return True


def fingerprint(accounts: dict, role: str = EXPECTED_ROLE) -> str:
    """계정 지문: 라벨·이메일·역할·비밀번호를 한데 묶은 sha256 하나(값을 거꾸로 못 꺼냄). O 자격 파일과 B 이미지에 구운 계정이
    같은지(이메일·역할·비밀번호) 값을 출력하지 않고 견주는 데만 쓴다."""
    doc = {label: {"email": a["email"], "password": a["password"], "role": role} for label, a in sorted(accounts.items())}
    return hashlib.sha256(json.dumps(doc, sort_keys=True, separators=(",", ":")).encode()).hexdigest()


def last_json(text: str):
    lines = [x for x in (text or "").splitlines() if x.startswith("{")]
    try:
        value = json.loads(lines[-1]) if lines else None
    except ValueError:
        value = None
    return value if isinstance(value, dict) else None
