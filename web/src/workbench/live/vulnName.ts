import { vulnClassParts } from "../ui/parts";

/**
 * 모델이 적은 취약점 유형 글(자유 서술, 예: 'Insecure Direct Object Reference (IDOR)')을 화면용 짧은 이름으로 바꾼다
 * (사용자 12/15 — 'IDOR 이면 IDOR, XSS 면 XSS'). 약어는 그대로, 나머지는 영어 표준 이름과 한국어 이름을 같이 둔다. 표시 전용이다: 저장 값, 판정은 그대로고 원문은 마우스 글로 남긴다.
 * 표에 없는 글은 지어내지 않고 모델 글 그대로 둔다. 첫 매치가 이름을 정한다 — 순서가 분류다(IDOR 를 접근통제보다,
 * CSRF 를 함께 적힌 CORS 설정보다, 인증을 민감 정보 노출보다 먼저).
 */
const NAMES: readonly (readonly [string, string | null, RegExp])[] = [
  ["IDOR", null, /\bidor\b|\bbola\b|object[\s_-]*(?:level[\s_-]*authori[sz]ation|reference)|cwe-639\b/i],
  ["XSS", null, /\bxss\b|cross[\s_-]*site[\s_-]*script|cwe-79\b/i],
  ["CSRF", null, /\bcsrf\b|\bxsrf\b|cross[\s_-]*site[\s_-]*request[\s_-]*forgery|cwe-352\b/i],
  ["SSRF", null, /\bssrf\b|server[\s_-]*side[\s_-]*request[\s_-]*forgery|cwe-918\b/i],
  ["SQL Injection", "SQL 인젝션", /\bsqli\b|sql[\s_-]*injection|cwe-89\b/i],
  ["Command Injection", "명령 인젝션", /command[\s_-]*injection|os[\s_-]*command|cwe-78\b/i],
  ["XXE", null, /\bxxe\b|xml[\s_-]*external[\s_-]*entit|cwe-611\b/i],
  ["Path Traversal", "경로 조작", /(?:path|directory)[\s_-]*traversal|cwe-22\b/i],
  ["Open Redirect", "오픈 리다이렉트", /open[\s_-]*redirect|cwe-601\b/i],
  ["Mass Assignment", "대량 할당", /mass[\s_-]*assignment|cwe-915\b/i],
  [
    "Broken Access Control",
    "접근통제 미흡",
    /broken[\s_-]*access|access[\s_-]*control|authori[sz]ation|privilege[\s_-]*escalation|\bbfla\b|cwe-(?:284|285|862|863)\b/i,
  ],
  [
    "Broken Authentication",
    "취약한 인증",
    /authenticat|\bjwt\b|\btoken[\s_-]*handling|brute[\s_-]*force|weak[\s_-]*password|credential|session|cwe-(?:287|307|384)\b/i,
  ],
  ["Missing Rate Limit", "요청 제한 없음", /rate[\s_-]*limit|resource[\s_-]*consumption|cwe-770\b/i],
  ["User Enumeration", "사용자 열거", /(?:user|account|username)[\s_-]*enumeration|cwe-204\b/i],
  [
    "Sensitive Data Exposure",
    "정보 노출",
    /information[\s_-]*(?:exposure|disclosure|leak)|sensitive[\s_-]*(?:data|information)|data[\s_-]*exposure|cwe-(?:200|209|532)\b/i,
  ],
  [
    "Security Misconfiguration",
    "보안 설정 오류",
    /misconfig|security[\s_-]*(?:config|headers?\b)|\bcors\b|cwe-(?:16|693)\b/i,
  ],
  ["Business Logic", "비즈니스 로직", /business[\s_-]*logic|price[\s_-]*manipulation|negative[\s_-]*quantit/i],
];

/** 짧은 이름: 영어 표준 이름(약어 포함)과, 약어가 아니면 한국어 이름 */
export type VulnName = { readonly name: string; readonly ko: string | null };

/** 괄호 덧말을 걷는다(사용자 12/15 '괄호는 다 지워 그냥 취약점 이름만'). 다 걷혀 비면 원문 그대로 */
function dropParens(part: string): string {
  const bare = part
    .replace(/\s*[(（][^()（）]*[)）]/g, "")
    .replace(/\s{2,}/g, " ")
    .trim();
  return bare || part;
}

/**
 * 유형 글 하나(CWE 여러 개면 CWE 마다)를 짧은 이름으로. 같은 이름은 한 번만. 표에 없으면 모델 글에서 괄호 덧말만 걷어
 * 그대로 둔다(한국어 없음)
 */
export function vulnShortNames(raw: string): VulnName[] {
  const out: VulnName[] = [];
  for (const part of vulnClassParts(raw)) {
    const hit = nameOf(dropParens(part)) ?? nameOf(part);
    const v: VulnName = hit ? { name: hit[0], ko: hit[1] } : { name: dropParens(part), ko: null };
    if (!out.some((o) => o.name === v.name)) out.push(v);
  }
  return out;
}

/**
 * 표에서 이름을 찾는다. 밑줄은 띄어쓰기로 보고(weak_jwt_signing_secret 의 jwt 처럼 \b 가 안 걸리던 것), 부르는 쪽은 괄호 밖
 * 글로 먼저 찾고 없을 때만 괄호 안까지 본다 — 괄호 안 설명('unauthenticated …')이 이름을 바꾸지 않게(12/15 VAmPI 실제 결과)
 */
function nameOf(text: string): (typeof NAMES)[number] | undefined {
  const t = text.replace(/_/g, " ");
  return NAMES.find(([, , re]) => re.test(t));
}

/** 한 줄 글로 쓰는 곳(목록 줄, 패널 머리, 대시보드, 이행점검): 영어 이름만 쉼표로 */
export function vulnLabel(raw: string): string {
  return vulnShortNames(raw)
    .map((v) => v.name)
    .join(", ");
}
