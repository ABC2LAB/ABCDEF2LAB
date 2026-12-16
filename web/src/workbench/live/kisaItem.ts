/**
 * 모델이 적은 취약점 유형 글을 주요정보통신기반시설 기술적 취약점 분석, 평가 상세가이드(주통기)의 웹 점검 항목으로 바꾼다
 * (사용자 12/15 '유형은 주통기 기반으로' — 보고서 취약점 표의 유형 줄). 항목 코드는 가이드의 두 글자 코드(웹 21개),
 * 이름은 사용자가 준 보고서 양식의 말(크로스사이트 리퀘스트 변조 등)을 따른다.
 * 표시 전용이다: 저장 값, 판정은 그대로. 어느 항목에도 안 맞으면 지어내지 않고 null(부르는 쪽이 모델 글 그대로 둔다).
 * 첫 매치가 항목을 정한다 — 순서가 분류다(CSRF 를 함께 적힌 CORS 보다, 권한 검증을 인증보다, 에러 페이지를 정보 누출보다 먼저).
 * CORS, 보안 헤더 누락, 오픈 리다이렉트처럼 웹 21개 항목에 없는 것은 null 이다.
 */
export type KisaItem = { readonly code: string; readonly name: string };

const ITEMS: readonly (readonly [string, string, RegExp])[] = [
  [
    "CF",
    "크로스사이트 리퀘스트 변조",
    /\bcsrf\b|\bxsrf\b|cross site request forgery|cwe-352\b|리퀘스트\s*변조|요청\s*위조/i,
  ],
  ["SF", "서버사이드 리퀘스트 변조", /\bssrf\b|server side request forgery|cwe-918\b/i],
  ["XS", "크로스사이트 스크립팅", /\bxss\b|cross site script|cwe-79\b|크로스\s*사이트\s*스크립/i],
  ["SI", "SQL 인젝션", /\bsqli\b|sql injection|cwe-89\b|sql\s*인젝션/i],
  [
    "CI",
    "코드 인젝션",
    /(?:command|code|ldap|xpath|template|ssi) injection|os command|\bxxe\b|xml external entit|\bssti\b|cwe-(?:77|78|90|94|611|643|1336)\b|명령\s*(?:실행|인젝션|주입)|코드\s*인젝션/i,
  ],
  ["DI", "디렉터리 인덱싱", /directory (?:listing|indexing|browsing)|디렉[터토]리\s*(?:인덱싱|리스팅)|cwe-548\b/i],
  ["FU", "악성 파일 업로드", /file upload|unrestricted upload|파일\s*업로드|cwe-434\b/i],
  [
    "FD",
    "파일 다운로드",
    /(?:path|directory) traversal|file download|\blfi\b|local file inclusion|파일\s*다운로드|경로\s*(?:조작|추적)|cwe-(?:22|23|98)\b/i,
  ],
  [
    "IN",
    "불충분한 권한 검증",
    /\bidor\b|\bbola\b|\bbfla\b|object (?:level authori[sz]ation|reference)|access control(?! (?:allow|expose|max|request))|authori[sz]ation|privilege escalation|mass assignment|cwe-(?:284|285|639|862|863|915)\b|권한\s*(?:검증|우회|상승)|인가\s*(?:우회|검증|누락|미흡)/i,
  ],
  ["AE", "관리자 페이지 노출", /admin(?:istrator)? (?:page|panel|console|interface)|관리자\s*페이지/i],
  [
    "PR",
    "취약한 비밀번호 복구 절차",
    /password (?:reset|recovery)|forgot password|비밀번호\s*(?:복구|찾기|재설정)|cwe-640\b/i,
  ],
  ["BF", "약한 비밀번호 정책", /weak password|password policy|brute force|약한\s*비밀번호|cwe-(?:307|521)\b/i],
  [
    "IS",
    "불충분한 세션 관리",
    /session (?:fixation|expir|timeout|management|predict|hijack)|cwe-(?:384|613)\b|세션\s*(?:고정|만료|관리|예측)/i,
  ],
  ["CC", "쿠키 변조", /cookie (?:manipulation|tamper|poison)|쿠키\s*변조|cwe-565\b/i],
  ["SN", "데이터 평문 전송", /clear ?text|plain ?text (?:transmission|http)|unencrypted|평문\s*전송|cwe-319\b/i],
  ["IA", "불충분한 인증 절차", /authenticat|\bjwt\b|credential|cwe-(?:287|306|345|347)\b|인증/i],
  ["AU", "자동화 공격", /rate limit|resource consumption|automat|captcha|cwe-(?:770|799)\b|자동화|요청\s*제한/i],
  [
    "EP",
    "에러 페이지 적용 미흡",
    /error (?:page|message|handling)|stack ?trace|cwe-(?:209|210|215)\b|에러\s*페이지|오류\s*(?:페이지|메시지)/i,
  ],
  ["WM", "불필요한 Method 악용", /(?:http|unnecessary|dangerous) methods?|trace method|webdav|cwe-650\b/i],
  [
    "IL",
    "정보 누출",
    /information (?:exposure|disclosure|leak)|sensitive (?:data|information)|data exposure|version (?:disclosure|exposure)|server (?:header|banner|version)|(?:user|account|username) enumeration|cwe-(?:200|204|532)\b|정보\s*(?:노출|누출)|버전\S*\s*노출/i,
  ],
  [
    "PV",
    "프로세스 검증 누락",
    /business logic|price manipulation|negative quantit|parameter tamper|workflow bypass|cwe-(?:840|841)\b|프로세스\s*검증/i,
  ],
];

/** 밑줄, 하이픈은 띄어쓰기로(security_misconfiguration, cross-site 처럼 적힌 것도 같은 말로 보게) */
const norm = (t: string) => t.replace(/[_-]+/g, " ").replace(/\s{2,}/g, " ");

/** 괄호 덧말을 걷은 글 — 괄호 안 설명('unauthenticated …')이 항목을 바꾸지 않게 바깥 글로 먼저 찾는다(vulnName 과 같은 까닭) */
const bare = (t: string) => t.replace(/\s*[(（][^()（）]*[)）]/g, "").trim();

function find(text: string): KisaItem | null {
  const hit = ITEMS.find(([, , re]) => re.test(norm(text)));
  return hit ? { code: hit[0], name: hit[1] } : null;
}

/**
 * 유형 글로 항목을 찾고(괄호 밖 글 먼저), 유형이 어느 항목에도 안 맞는 일반 말(security_misconfiguration 등)이면 제목으로
 * 한 번 더 찾는다(예: 'Server 버전 노출' → 정보 누출). 둘 다 없으면 null.
 */
export function kisaItemOf(vulnClass: string | undefined, title?: string): KisaItem | null {
  for (const t of [vulnClass, title]) {
    if (!t?.trim()) continue;
    const hit = find(bare(t)) ?? find(t);
    if (hit) return hit;
  }
  return null;
}

/** 보고서 유형 줄 글: 항목 이름만('크로스사이트 리퀘스트 변조', 코드 괄호는 뺀다 — 사용자 12/16), 항목이 없으면 null */
export function kisaItemLabel(vulnClass: string | undefined, title?: string): string | null {
  const it = kisaItemOf(vulnClass, title);
  return it ? it.name : null;
}

/** 시험용: 항목 코드 순서 */
export const KISA_CODES: readonly string[] = ITEMS.map(([code]) => code);
