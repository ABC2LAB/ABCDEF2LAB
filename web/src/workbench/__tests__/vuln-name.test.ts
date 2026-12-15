import { describe, expect, it } from "vitest";

import { type VulnName, vulnLabel, vulnShortNames } from "../live/vulnName";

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

  it("괄호 밖 이름으로 먼저 찾는다 — 괄호 안 설명('unauthenticated …')에 끌려가지 않게, 밑줄 이름도(12/15 VAmPI 실제 결과 9건)", () => {
    const cases: [string, string][] = [
      [
        "token_handling (weak JWT signing secret -> authentication bypass / privilege escalation)",
        "Broken Authentication",
      ],
      [
        "broken_access_control / sensitive_data_exposure (unauthenticated debug endpoint dumping plaintext credentials)",
        "Broken Access Control",
      ],
      [
        "security misconfiguration (unauthenticated state-changing GET endpoint / database reset trigger)",
        "Security Misconfiguration",
      ],
      [
        "security_config (missing security headers, server/framework banner, unauthenticated API docs)",
        "Security Misconfiguration",
      ],
      ["data_exposure (unauthenticated user list exposing all users' emails)", "Sensitive Data Exposure"],
      ["token_handling (JWT expiry not enforced consistently across endpoints)", "Broken Authentication"],
      [
        "security misconfiguration (unauthenticated state-changing GET /createdb with confirmed destructive effect)",
        "Security Misconfiguration",
      ],
      ["user_enumeration", "User Enumeration"],
      ["weak_jwt_signing_secret", "Broken Authentication"],
    ];
    for (const [raw, name] of cases) expect([raw, vulnLabel(raw)]).toEqual([raw, name]);
    expect(vulnShortNames("user_enumeration")).toEqual([{ name: "User Enumeration", ko: "사용자 열거" }]);
    // 괄호 밖에 이름이 없으면 괄호 안을 본다
    expect(vulnLabel("finding (Stored XSS in comments)")).toBe("XSS");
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

  it("표에 없는 글은 지어내지 않고 모델 글에서 괄호 덧말만 걷는다(사용자 12/15 '괄호는 다 지워')", () => {
    expect(vulnShortNames("권한 우회 (읽기, 쓰기)")).toEqual([{ name: "권한 우회", ko: null }]);
    expect(vulnShortNames("Unusual Behaviour")).toEqual([{ name: "Unusual Behaviour", ko: null }]);
    expect(vulnShortNames("Odd Flow (A) and More (B)")).toEqual([{ name: "Odd Flow and More", ko: null }]);
    // 괄호뿐이면 비지 않게 원문 그대로
    expect(vulnShortNames("(unknown)")).toEqual([{ name: "(unknown)", ko: null }]);
  });

  it("한 줄 글은 영어 이름만 쉼표로, 괄호 없이", () => {
    expect(vulnLabel("Insecure Direct Object Reference (IDOR)")).toBe("IDOR");
    expect(vulnLabel("Stored Cross-Site Scripting (XSS)")).toBe("XSS");
    expect(vulnLabel("Sensitive Information Exposure")).toBe("Sensitive Data Exposure");
    expect(vulnLabel("CWE-200 (Sensitive Information Exposure), CWE-287 (Improper Authentication)")).toBe(
      "Sensitive Data Exposure, Broken Authentication",
    );
    for (const raw of ["CSRF (Cross-Site Request Forgery) — crapi_b 계정에서도 동일", "권한 우회 (읽기, 쓰기)"])
      expect(vulnLabel(raw)).not.toMatch(/[()]/);
  });
});
