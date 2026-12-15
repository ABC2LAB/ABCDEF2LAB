import { vulnClassParts } from "../ui/parts";

/**
 * 모델이 적은 취약점 유형 글(자유 서술, 예: 'Insecure Direct Object Reference (IDOR)')을 화면용 짧은 이름으로 바꾼다
 * (사용자 12/15 — 'IDOR 이면 IDOR, XSS 면 XSS', 한글 이름 말고 영어 표준 이름으로). 표시 전용이다: 저장 값, 판정은 그대로고 원문은 마우스 글로 남긴다.
 * 표에 없는 글은 지어내지 않고 모델 글 그대로 둔다. 첫 매치가 이름을 정한다 — 순서가 분류다(IDOR 를 접근통제보다,
 * CSRF 를 함께 적힌 CORS 설정보다, 인증을 민감 정보 노출보다 먼저).
 */
const NAMES: readonly (readonly [string, RegExp])[] = [
  ["IDOR", /\bidor\b|\bbola\b|object[\s_-]*(?:level[\s_-]*authori[sz]ation|reference)|cwe-639\b/i],
  ["XSS", /\bxss\b|cross[\s_-]*site[\s_-]*script|cwe-79\b/i],
  ["CSRF", /\bcsrf\b|\bxsrf\b|cross[\s_-]*site[\s_-]*request[\s_-]*forgery|cwe-352\b/i],
  ["SSRF", /\bssrf\b|server[\s_-]*side[\s_-]*request[\s_-]*forgery|cwe-918\b/i],
  ["SQL Injection", /\bsqli\b|sql[\s_-]*injection|cwe-89\b/i],
  ["Command Injection", /command[\s_-]*injection|os[\s_-]*command|cwe-78\b/i],
  ["XXE", /\bxxe\b|xml[\s_-]*external[\s_-]*entit|cwe-611\b/i],
  ["Path Traversal", /(?:path|directory)[\s_-]*traversal|cwe-22\b/i],
  ["Open Redirect", /open[\s_-]*redirect|cwe-601\b/i],
  ["Mass Assignment", /mass[\s_-]*assignment|cwe-915\b/i],
  [
    "Broken Access Control",
    /broken[\s_-]*access|access[\s_-]*control|authori[sz]ation|privilege[\s_-]*escalation|\bbfla\b|cwe-(?:284|285|862|863)\b/i,
  ],
  [
    "Broken Authentication",
    /authenticat|\bjwt\b|brute[\s_-]*force|weak[\s_-]*password|credential|session|cwe-(?:287|307|384)\b/i,
  ],
  ["Missing Rate Limit", /rate[\s_-]*limit|resource[\s_-]*consumption|cwe-770\b/i],
  [
    "Sensitive Data Exposure",
    /information[\s_-]*(?:exposure|disclosure|leak)|sensitive[\s_-]*(?:data|information)|data[\s_-]*exposure|cwe-(?:200|209|532)\b/i,
  ],
  ["Security Misconfiguration", /misconfig|security[\s_-]*headers?\b|\bcors\b|cwe-(?:16|693)\b/i],
  ["Business Logic", /business[\s_-]*logic|price[\s_-]*manipulation|negative[\s_-]*quantit/i],
];

/** 유형 글 하나(CWE 여러 개면 CWE 마다)를 짧은 이름으로. 같은 이름은 한 번만 */
export function vulnShortNames(raw: string): string[] {
  const out: string[] = [];
  for (const part of vulnClassParts(raw)) {
    const name = NAMES.find(([, re]) => re.test(part))?.[0] ?? part;
    if (!out.includes(name)) out.push(name);
  }
  return out;
}
