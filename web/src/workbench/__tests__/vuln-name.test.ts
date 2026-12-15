import { describe, expect, it } from "vitest";

import { vulnShortNames } from "../live/vulnName";

describe("취약점 유형 짧은 이름(사용자 12/15 — IDOR 이면 IDOR, XSS 면 XSS, 한글 말고 영어 표준 이름)", () => {
  it("저장된 실제 점검에서 모델이 적은 유형 글을 짧은 이름 하나로", () => {
    const cases: [string, string][] = [
      ["Insecure Direct Object Reference (IDOR)", "IDOR"],
      ["IDOR (Insecure Direct Object Reference)", "IDOR"],
      ["idor", "IDOR"],
      ["insecure_direct_object_reference", "IDOR"],
      ["BOLA/IDOR", "IDOR"],
      // 접근통제 안의 IDOR 는 IDOR 로
      ["Broken Access Control - Insecure Direct Object Reference", "IDOR"],
      ["Broken Access Control / IDOR", "IDOR"],
      ["Broken Access Control", "Broken Access Control"],
      ["broken_access_control", "Broken Access Control"],
      ["Stored Cross-Site Scripting (XSS)", "XSS"],
      ["Stored Cross-site Scripting (XSS) - Community Posts", "XSS"],
      ["Stored XSS", "XSS"],
      ["CSRF (Cross-Site Request Forgery)", "CSRF"],
      ["Cross-Site Request Forgery (CSRF)", "CSRF"],
      // 함께 적힌 CORS 설정보다 CSRF 가 먼저
      ["CSRF (Cross-Site Request Forgery) + Misconfigured CORS", "CSRF"],
      ["ssrf", "SSRF"],
      ["SQL Injection", "SQL Injection"],
      ["open_redirect", "Open Redirect"],
      ["Sensitive Information Exposure", "Sensitive Data Exposure"],
      ["sensitive_data_exposure", "Sensitive Data Exposure"],
      ["Information Exposure", "Sensitive Data Exposure"],
      ["Security Misconfiguration", "Security Misconfiguration"],
      ["security_misconfiguration", "Security Misconfiguration"],
      ["Security Misconfiguration - Wildcard CORS", "Security Misconfiguration"],
      ["Missing Security Headers", "Security Misconfiguration"],
      ["Broken Authentication", "Broken Authentication"],
      ["Mass Assignment", "Mass Assignment"],
    ];
    for (const [raw, name] of cases) expect([raw, vulnShortNames(raw)]).toEqual([raw, [name]]);
  });

  it("CWE 가 여러 개면 CWE 마다 이름을 붙이고, 같은 이름은 한 번만", () => {
    expect(
      vulnShortNames(
        "CWE-200 (Sensitive Information Exposure), CWE-287 (Improper Authentication), CWE-209 (Error Message Information Leak)",
      ),
    ).toEqual(["Sensitive Data Exposure", "Broken Authentication"]);
  });

  it("표에 없는 글은 지어내지 않고 모델 글 그대로 둔다", () => {
    expect(vulnShortNames("권한 우회 (읽기, 쓰기)")).toEqual(["권한 우회 (읽기, 쓰기)"]);
    expect(vulnShortNames("Unusual Behaviour")).toEqual(["Unusual Behaviour"]);
  });
});
