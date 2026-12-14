import "@testing-library/jest-dom/vitest";

import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { RemediationEntry } from "@/lib/diagnosis/remediation";

import { DiagnosticEntrySections } from "../views/live/DiagnosticEntrySections";

function entry(id: string): RemediationEntry {
  return {
    entry_id: id,
    title: "다른 사용자 책 조회",
    outcome: "review",
    status: "completed",
    verification: "manual_review_required",
    evidence_digest: "e".repeat(64),
    report_version: "1",
    run: "run-1",
    intent_id: 7,
    observed_at: "2026-11-24T05:00:00Z",
    evidence_version: 1,
    source_digest: "d".repeat(64),
    summary: "다른 계정 응답 후보",
    evidence: "",
  } as unknown as RemediationEntry;
}

const fetchSpy = vi.fn(async (_url: RequestInfo | URL) => new Response("{}", { status: 404 }));
beforeEach(() => {
  fetchSpy.mockClear();
  vi.stubGlobal("fetch", fetchSpy);
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

// 업무 규칙 검토 칸(#914 인계)은 뺐다(사용자 12/14): 묻기만 하고 답할 길이 없었고, 같은 질문은 권한 정책 확인 / 선택 검증이
// 답을 받아 쓴다. 후보가 확정이 아니라는 건 판정 딱지('검토 필요')가 말한다. 내려받는 HTML / Word 보고서의 같은 칸은 서버 몫이라 그대로다
describe("취약점 상세에 업무 규칙 검토 칸이 없다", () => {
  for (const layout of ["panel", "page"] as const)
    it(`${layout}: 칸을 그리지 않고 review-json 을 부르지 않는다`, async () => {
      render(
        <DiagnosticEntrySections task="42" entry={entry("candidate-7")} onReload={() => undefined} layout={layout} />,
      );
      // 전엔 그린 뒤 효과에서 읽었다 — 효과가 돌 틈을 준다
      await new Promise((r) => setTimeout(r, 0));
      expect(screen.queryByRole("region", { name: "업무 규칙 검토" })).toBeNull();
      expect(screen.queryByText(/업무 규칙/)).toBeNull();
      const urls = fetchSpy.mock.calls.map(([u]) => String(u));
      expect(urls.some((u) => u.includes("review-json"))).toBe(false);
    });
});
