import { describe, expect, it } from "vitest";

import {
  GOAL_REASON_MISSING_TEXT,
  GOAL_UNRESOLVED_REASONS,
  goalUnresolvedReasonText,
  goalUnresolvedText,
  readGoalConclusions,
} from "../live/goalConclusions";
import { urlOutcomeText } from "../live/urlMap";
import { readFileSync } from "node:fs";
import { join } from "node:path";

const ACCOUNTS = goalUnresolvedReasonText.test_accounts_unavailable;

describe("목표 결론 파서(#1139, GET /api/tasks/{id}/goals)", () => {
  it("달성 · 판단 불가 · 결론 없음을 세고 미결 사유를 문구로 묶는다", () => {
    const c = readGoalConclusions({
      goals: [
        { id: "1", text: "t", state: "met", ts: "" },
        { id: "2", text: "t", vulnclass: "idor", state: "abandoned", unresolved_reason: "test_accounts_unavailable" },
        { id: "3", text: "t", state: "abandoned", unresolved_reason: "test_accounts_unavailable" },
        { id: "4", text: "t", state: "abandoned", unresolved_reason: "unknown" },
        { id: "5", text: "t", state: "open" },
      ],
    });
    expect(c).toEqual({
      total: 5,
      met: 1,
      unresolved: 3,
      open: 1,
      reasons: [
        [ACCOUNTS, 2],
        ["사유 확인 불가", 1],
      ],
    });
    expect(goalUnresolvedText(c as NonNullable<typeof c>)).toBe(`3 — ${ACCOUNTS} 2 · 사유 확인 불가 1`);
  });

  it("사유가 하나면 수 뒤에 사유만 붙인다", () => {
    const c = readGoalConclusions({ goals: [{ state: "abandoned", unresolved_reason: "test_accounts_unavailable" }] });
    expect(goalUnresolvedText(c as NonNullable<typeof c>)).toBe(`1 — ${ACCOUNTS}`);
  });

  it("사유 칸이 없는 미결(이 칸 이전 서버)은 사유를 짐작하지 않는다", () => {
    const c = readGoalConclusions({ goals: [{ state: "abandoned" }] });
    expect(c?.reasons).toEqual([[GOAL_REASON_MISSING_TEXT, 1]]);
  });

  it("목표가 없으면 0개(원본 목표 없는 작업)", () => {
    expect(readGoalConclusions({ goals: [] })).toEqual({ total: 0, met: 0, unresolved: 0, open: 0, reasons: [] });
  });

  it.each([
    ["본문이 객체가 아님", null],
    ["goals 칸 없음", {}],
    ["goals 가 배열 아님", { goals: {} }],
    ["목표가 객체 아님", { goals: ["met"] }],
    ["모르는 상태", { goals: [{ state: "done" }] }],
    ["모르는 사유", { goals: [{ state: "abandoned", unresolved_reason: "account_locked" }] }],
    ["미결이 아닌데 사유", { goals: [{ state: "met", unresolved_reason: "test_accounts_unavailable" }] }],
  ])("서버가 만들 수 없는 모양은 받지 않는다: %s", (_, body) => {
    expect(readGoalConclusions(body)).toBeNull();
  });

  it("사유 문구는 코드 대신 한국어로 보인다", () => {
    for (const r of GOAL_UNRESOLVED_REASONS) {
      expect(goalUnresolvedReasonText[r]).not.toMatch(/[_a-z]{4,}/);
      expect(goalUnresolvedReasonText[r]).not.toMatch(/취약점 없음|실패/);
    }
  });

  it("서버 미결 상태 · 사유 어휘와 맞는다", () => {
    const root = join(process.cwd(), "..");
    const db = readFileSync(join(root, "db", "exploration.go"), "utf8");
    expect(db).toMatch(/const GoalStateAbandoned = "abandoned"/);
    const closure = readFileSync(join(root, "server", "e2_http_goal_closure.go"), "utf8");
    const reasons = [...closure.matchAll(/const unresolvedReason\w+ = "([a-z_]+)"/g)].map((m) => m[1]);
    expect([...reasons].sort()).toEqual([...GOAL_UNRESOLVED_REASONS].sort());
  });
});

describe("실행 결과 한 줄: 미결 목표가 섞이면 '목표 달성'이라 하지 않는다", () => {
  const counts = { done: 3, policy_limited: 0, incomplete: 0, unknown: 0, stopped: 0, goal_met: 2 };
  it.each([
    [false, "계획한 작업 모두 마감 · 목표 달성(계획자 판단)으로 중단 2"],
    [true, "계획한 작업 모두 마감 · 목표 결론(달성 · 판단 불가)으로 중단 2"],
  ] as const)("미결 %s", (unresolved, text) => {
    expect(
      urlOutcomeText({ state: "completed", outcome: "complete", intent_outcomes: counts }, "detail", unresolved),
    ).toBe(text);
  });

  it("중지된 회차도 같다", () => {
    expect(urlOutcomeText({ state: "cancelled", intent_outcomes: counts }, "detail", true)).toBe(
      "중지됨 · 끝난 3 · 목표 결론(달성 · 판단 불가)으로 중단 2 / 끊긴 0",
    );
  });
});
