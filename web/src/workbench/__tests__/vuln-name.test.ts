import { describe, expect, it } from "vitest";

import { type VulnName, vulnShortNames } from "../live/vulnName";

describe("취약점 유형 짧은 이름(사용자 12/15 — IDOR 이면 IDOR, XSS 면 XSS, 약어 말고는 영어 이름 옆에 한국어)", () => {
  it("저장된 실제 점검에서 모델이 적은 유형 글을 짧은 이름 하나로", () => {
    const cases: [string, VulnName][] = [
      ["Insecure Direct Object Reference (IDOR)", { name: "IDOR", ko: null }],
      ["IDOR (Insecure Direct Object Reference)", { name: "IDOR", ko: null }],
      ["idor", { name: "IDOR", ko: null }],
      ["insecure_direct_object_reference", { name: "IDOR", ko: null }],
      ["BOLA/IDOR", { name: "IDOR", ko: null }],
      // 접근통제 안의 IDOR 는 IDOR 로
      ["Broken Access Control - Insecure Direct Object Reference", { name: "IDOR", ko: null }],
      ["Broken Access Control / IDOR", { name: "IDOR", ko: null }],
      ["Broken Access Control", { name: "Broken Access Control", ko: "접근통제 미흡" }],
      ["broken_access_control", { name: "Broken Access Control", ko: "접근통제 미흡" }],
      ["Stored Cross-Site Scripting (XSS)", { name: "XSS", ko: null }],
      ["Stored Cross-site Scripting (XSS) - Community Posts", { name: "XSS", ko: null }],
      ["Stored XSS", { name: "XSS", ko: null }],
      ["CSRF (Cross-Site Request Forgery)", { name: "CSRF", ko: null }],
      ["Cross-Site Request Forgery (CSRF)", { name: "CSRF", ko: null }],
      // 함께 적힌 CORS 설정보다 CSRF 가 먼저
      ["CSRF (Cross-Site Request Forgery) + Misconfigured CORS", { name: "CSRF", ko: null }],
      ["ssrf", { name: "SSRF", ko: null }],
      ["SQL Injection", { name: "SQL Injection", ko: "SQL 인젝션" }],
      ["open_redirect", { name: "Open Redirect", ko: "오픈 리다이렉트" }],
      ["Sensitive Information Exposure", { name: "Sensitive Data Exposure", ko: "정보 노출" }],
      ["sensitive_data_exposure", { name: "Sensitive Data Exposure", ko: "정보 노출" }],
      ["Information Exposure", { name: "Sensitive Data Exposure", ko: "정보 노출" }],
      ["Security Misconfiguration", { name: "Security Misconfiguration", ko: "보안 설정 오류" }],
      ["security_misconfiguration", { name: "Security Misconfiguration", ko: "보안 설정 오류" }],
      ["Security Misconfiguration - Wildcard CORS", { name: "Security Misconfiguration", ko: "보안 설정 오류" }],
      ["Missing Security Headers", { name: "Security Misconfiguration", ko: "보안 설정 오류" }],
      ["Broken Authentication", { name: "Broken Authentication", ko: "취약한 인증" }],
      ["Mass Assignment", { name: "Mass Assignment", ko: "대량 할당" }],
    ];
    for (const [raw, name] of cases) expect([raw, vulnShortNames(raw)]).toEqual([raw, [name]]);
  });

  it("CWE 가 여러 개면 CWE 마다 이름을 붙이고, 같은 이름은 한 번만", () => {
    expect(
      vulnShortNames(
        "CWE-200 (Sensitive Information Exposure), CWE-287 (Improper Authentication), CWE-209 (Error Message Information Leak)",
      ),
    ).toEqual([
      { name: "Sensitive Data Exposure", ko: "정보 노출" },
      { name: "Broken Authentication", ko: "취약한 인증" },
    ]);
  });

  it("표에 없는 글은 지어내지 않고 모델 글 그대로 둔다", () => {
    expect(vulnShortNames("권한 우회 (읽기, 쓰기)")).toEqual([{ name: "권한 우회 (읽기, 쓰기)", ko: null }]);
    expect(vulnShortNames("Unusual Behaviour")).toEqual([{ name: "Unusual Behaviour", ko: null }]);
  });
});
