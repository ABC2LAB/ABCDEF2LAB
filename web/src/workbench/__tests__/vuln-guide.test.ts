import { expect, it } from "vitest";

import { VULN_GUIDE_NAMES, vulnGuideOf } from "../live/vulnGuide";
import { vulnShortNames } from "../live/vulnName";

it("유형 표준 설명 표의 이름은 화면 짧은 이름과 같다 — 이름이 어긋나 설명이 안 붙는 유형이 없다", () => {
  for (const name of VULN_GUIDE_NAMES) {
    expect(vulnShortNames(name).map((v) => v.name)).toEqual([name]);
    expect(vulnGuideOf(name)).not.toBeNull();
  }
});

it("모델이 적은 유형 글은 짧은 이름으로 찾고, 표에 없으면 null(지어내지 않는다)", () => {
  expect(vulnGuideOf("Insecure Direct Object Reference (IDOR)")?.fix).toMatch(/소유자/);
  expect(vulnGuideOf("security_misconfiguration")?.fix).toMatch(/버전 정보/);
  // 여러 유형이 함께 적혀 있으면 표에 있는 앞의 것
  expect(vulnGuideOf("CSRF (Cross-Site Request Forgery) + Misconfigured CORS")).toBe(vulnGuideOf("CSRF"));
  expect(vulnGuideOf("weird_new_kind")).toBeNull();
  expect(vulnGuideOf(undefined)).toBeNull();
});
