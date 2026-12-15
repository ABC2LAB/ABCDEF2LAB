import { expect, it } from "vitest";

import { KISA_CODES, kisaItemLabel, kisaItemOf } from "../live/kisaItem";

it("주통기 웹 점검 항목 21개, 코드는 겹치지 않는다", () => {
  expect(KISA_CODES).toHaveLength(21);
  expect(new Set(KISA_CODES).size).toBe(21);
});

it.each([
  // 저장된 VAmPI, crAPI, NodeGoat 결과의 유형 글 모양 그대로
  ["Insecure Direct Object Reference (IDOR)", "", "불충분한 권한 검증(IN)"],
  ["broken_access_control", "", "불충분한 권한 검증(IN)"],
  ["Mass Assignment", "", "불충분한 권한 검증(IN)"],
  ["CSRF (Cross-Site Request Forgery) + Misconfigured CORS", "", "크로스사이트 리퀘스트 변조(CF)"],
  ["Stored Cross-site Scripting (XSS) - Community Posts", "", "크로스사이트 스크립팅(XS)"],
  ["ssrf", "", "서버사이드 리퀘스트 변조(SF)"],
  ["SQL Injection", "", "SQL 인젝션(SI)"],
  ["OS Command Injection", "", "코드 인젝션(CI)"],
  ["XXE", "", "코드 인젝션(CI)"],
  ["Path Traversal", "", "파일 다운로드(FD)"],
  ["Missing Rate Limit", "", "자동화 공격(AU)"],
  ["weak_jwt_signing_secret", "", "불충분한 인증 절차(IA)"],
  ["Sensitive Information Exposure", "", "정보 누출(IL)"],
  ["Directory Listing", "", "디렉터리 인덱싱(DI)"],
  ["Verbose error message with stack trace", "", "에러 페이지 적용 미흡(EP)"],
  // 유형이 일반 말이면 제목으로 한 번 더
  ["security_misconfiguration", "Server 버전자 노출 (Werkzeug/2.2.3 Python/3.11.15)", "정보 누출(IL)"],
])("%s → %s", (vuln, title, label) => {
  expect(kisaItemLabel(vuln, title || undefined)).toBe(label);
});

it("웹 21개 항목에 없는 것(CORS, 보안 헤더, 오픈 리다이렉트)은 지어내지 않는다 — CORS 헤더 이름의 access control 은 권한 검증이 아니다", () => {
  expect(
    kisaItemOf(
      "Security Misconfiguration - Wildcard CORS",
      "/community API의 전역 CORS 설정 (Access-Control-Allow-Origin: *)",
    ),
  ).toBeNull();
  expect(kisaItemOf("Missing Security Headers", "Missing security headers")).toBeNull();
  expect(kisaItemOf("open_redirect", "/open redirect via /learn?url=")).toBeNull();
  expect(kisaItemOf(undefined, undefined)).toBeNull();
});

it("괄호 안 설명은 항목을 바꾸지 않는다(바깥 글이 먼저)", () => {
  expect(kisaItemLabel("Broken Access Control (unauthenticated)")).toBe("불충분한 권한 검증(IN)");
});
