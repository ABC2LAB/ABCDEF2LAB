import { afterEach, describe, expect, it, vi } from "vitest";

import * as teamApi from "@/lib/diagnosis/api";
import { ApiError } from "@/lib/diagnosis/api";

import {
  fetchGoalConclusions,
  GOAL_UNRESOLVED_REASONS,
  type GoalConclusionsView,
  goalStopBasis,
  goalUnresolvedReasonText,
  goalUnresolvedText,
  readGoalConclusions,
  readGoalConclusionsView,
} from "../live/goalConclusions";
import { urlOutcomeText } from "../live/urlMap";
import { readFileSync } from "node:fs";
import { join } from "node:path";

const ACCOUNTS = goalUnresolvedReasonText.test_accounts_unavailable;
const goals = (over: Record<string, unknown> = {}) => ({
  total: 5,
  met: 1,
  unresolved: 3,
  open: 1,
  unresolved_reasons: { test_accounts_unavailable: 2, unknown: 1 },
  ...over,
});

afterEach(() => vi.restoreAllMocks());

describe("목표 결론 파서(#1139, diagnosis-run goals 칸)", () => {
  it("달성 · 판단 불가 · 결론 없음 수와 사유 문구를 읽는다", () => {
    const c = readGoalConclusions(goals());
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
    const c = readGoalConclusions(
      goals({ total: 1, met: 0, unresolved: 1, open: 0, unresolved_reasons: { test_accounts_unavailable: 1 } }),
    );
    expect(goalUnresolvedText(c as NonNullable<typeof c>)).toBe(`1 — ${ACCOUNTS}`);
  });

  it("그 밖 유형 목표의 시험 범위 미결 사유를 읽는다(서버가 새 사유를 내도 읽기 실패가 아니다)", () => {
    const c = readGoalConclusions(
      goals({
        total: 4,
        met: 1,
        unresolved: 3,
        open: 0,
        unresolved_reasons: {
          coverage_check_unavailable: 1,
          coverage_record_incomplete: 1,
          test_accounts_unavailable: 1,
        },
        unresolved_coverage: [{ class: "other", version: "coverage-gaps/v1", uncovered_total: 2 }],
      }),
    );
    expect(c?.reasons).toEqual([
      [ACCOUNTS, 1],
      ["시험 범위 기록 미완(같은 거절 반복)", 1],
      ["시험 범위 확인 불가(같은 거절 반복)", 1],
    ]);
    expect(
      readGoalConclusionsView(
        { task_id: 42, goals: goals({ unresolved_reasons: { coverage_record_incomplete: 3 } }) },
        "42",
      )?.kind,
    ).toBe("ok");
  });

  it("목표 0개도 결론으로 읽는다(원본 목표 없는 작업)", () => {
    expect(readGoalConclusions({ total: 0, met: 0, unresolved: 0, open: 0, unresolved_reasons: {} })).toEqual({
      total: 0,
      met: 0,
      unresolved: 0,
      open: 0,
      reasons: [],
    });
  });

  it.each([
    ["객체 아님", null],
    ["음수", goals({ open: -1, total: 3 })],
    ["소수", goals({ met: 1.5 })],
    ["합 불일치", goals({ total: 6 })],
    ["사유 묶음 없음", goals({ unresolved_reasons: undefined })],
    ["모르는 사유", goals({ unresolved_reasons: { account_locked: 3 } })],
    ["사유 합 불일치", goals({ unresolved_reasons: { test_accounts_unavailable: 1 } })],
    ["사유 0건", goals({ unresolved_reasons: { test_accounts_unavailable: 3, unknown: 0 } })],
  ])("서버가 만들 수 없는 goals 는 받지 않는다: %s", (_, body) => {
    expect(readGoalConclusions(body)).toBeNull();
  });

  it("실행 기록 본문: 작업 번호 · goals · goals_unavailable 조합", () => {
    expect(readGoalConclusionsView({ task_id: 42, goals: goals() }, "42")?.kind).toBe("ok");
    expect(readGoalConclusionsView({ task_id: 42 }, "42")).toEqual({ kind: "absent" });
    expect(readGoalConclusionsView({ task_id: 42, goals_unavailable: true }, "42")).toEqual({ kind: "unavailable" });
    expect(readGoalConclusionsView({ task_id: 43, goals: goals() }, "42")).toBeNull();
    expect(readGoalConclusionsView({ task_id: 42, goals: goals(), goals_unavailable: true }, "42")).toBeNull();
    expect(readGoalConclusionsView({ task_id: 42, goals_unavailable: false }, "42")).toBeNull();
    expect(readGoalConclusionsView({ task_id: 42, goals: goals({ total: 9 }) }, "42")).toBeNull();
  });

  it("조회: 404 는 모름, 403 은 못 읽음, 틀린 모양은 502 오류", async () => {
    const fetch = vi.spyOn(teamApi, "apiFetch");
    fetch.mockRejectedValueOnce(new ApiError(404, "none"));
    await expect(fetchGoalConclusions("42")).resolves.toEqual({ kind: "absent" });
    fetch.mockRejectedValueOnce(new ApiError(403, "other"));
    await expect(fetchGoalConclusions("42")).resolves.toEqual({ kind: "unavailable" });
    fetch.mockResolvedValueOnce({ task_id: 42, goals: { total: 1 } });
    await expect(fetchGoalConclusions("42")).rejects.toMatchObject({ status: 502 });
    fetch.mockRejectedValueOnce(new ApiError(503, "down"));
    await expect(fetchGoalConclusions("42")).rejects.toMatchObject({ status: 503 });
    expect(fetch).toHaveBeenCalledWith("/api/tasks/42/diagnosis-run", expect.objectContaining({ cache: "no-store" }));
  });

  it("사유 문구는 코드 대신 한국어로 보인다", () => {
    for (const r of GOAL_UNRESOLVED_REASONS) {
      expect(goalUnresolvedReasonText[r]).not.toMatch(/[_a-z]{4,}/);
      expect(goalUnresolvedReasonText[r]).not.toMatch(/취약점 없음|실패/);
    }
  });

  it("서버 미결 사유 어휘와 응답 칸 이름이 맞는다", () => {
    const root = join(process.cwd(), "..");
    const closure = readFileSync(join(root, "server", "e2_http_goal_closure.go"), "utf8");
    expect(closure).toMatch(/const unresolvedReasonTestAccounts = "test_accounts_unavailable"/);
    expect(closure).toMatch(/reason = "unknown"/);
    expect(closure).toMatch(/agent\.GoalUnresolvedCoverageIncomplete: +true/);
    expect(closure).toMatch(/agent\.GoalUnresolvedCoverageUnavailable: +true/);
    expect(closure).toMatch(/unresolvedReasonPlannerNoDirection: +true/);
    const stall = readFileSync(join(root, "server", "planner_stall.go"), "utf8");
    expect(stall).toMatch(/unresolvedReasonPlannerNoDirection = "planner_no_direction"/);
    const coverage = readFileSync(join(root, "agent", "diagnostic_coverage.go"), "utf8");
    expect(coverage).toMatch(/GoalUnresolvedCoverageIncomplete = "coverage_record_incomplete"/);
    expect(coverage).toMatch(/GoalUnresolvedCoverageUnavailable = "coverage_check_unavailable"/);
    const report = readFileSync(join(root, "report", "diagnostic_run.go"), "utf8");
    for (const r of ["coverage_record_incomplete", "coverage_check_unavailable", "planner_no_direction"] as const) {
      expect(report).toContain(`"${r}": "${goalUnresolvedReasonText[r]}"`);
    }
    const run = readFileSync(join(root, "server", "first_diagnosis_run.go"), "utf8");
    for (const tag of [
      'json:"goals,omitempty"',
      'json:"goals_unavailable,omitempty"',
      'json:"total"',
      'json:"met"',
      'json:"unresolved"',
      'json:"open"',
      'json:"unresolved_reasons"',
    ]) {
      expect(run).toContain(tag);
    }
  });
});

describe("실행 결과 한 줄: 목표 결론 근거별 '목표로 멈춘 작업' 문구", () => {
  const counts = { done: 3, policy_limited: 0, incomplete: 0, unknown: 0, stopped: 0, goal_met: 2 };
  const done = { state: "completed", outcome: "complete", intent_outcomes: counts } as const;
  it.each([
    ["unknown", "계획한 작업 모두 마감 · 목표 결론(확인 전)으로 중단 2"],
    ["met", "계획한 작업 모두 마감 · 목표 달성(계획자 판단)으로 중단 2"],
    ["unresolved", "계획한 작업 모두 마감 · 목표 결론(달성 · 판단 불가)으로 중단 2"],
  ] as const)("%s", (basis, text) => {
    expect(urlOutcomeText(done, "detail", basis)).toBe(text);
  });

  it("근거를 주지 않으면 달성이라 하지 않는다", () => {
    expect(urlOutcomeText(done)).toBe("계획한 작업 모두 마감 · 목표 결론(확인 전)으로 중단 2");
  });

  it("중지된 회차도 같다", () => {
    expect(urlOutcomeText({ state: "cancelled", intent_outcomes: counts }, "detail", "unresolved")).toBe(
      "중지됨 · 끝난 3 · 목표 결론(달성 · 판단 불가)으로 중단 2 / 끊긴 0",
    );
  });

  it("근거 고르기: 결론을 읽은 경우만 met · unresolved", () => {
    const ok = (unresolved: number): GoalConclusionsView => ({
      kind: "ok",
      goals: { total: 2, met: 2 - unresolved, unresolved, open: 0, reasons: [] },
    });
    expect(goalStopBasis(undefined)).toBe("unknown");
    expect(goalStopBasis(null)).toBe("unknown");
    expect(goalStopBasis({ kind: "absent" })).toBe("unknown");
    expect(goalStopBasis({ kind: "unavailable" })).toBe("unknown");
    expect(goalStopBasis(ok(0))).toBe("met");
    expect(goalStopBasis(ok(1))).toBe("unresolved");
    // 열린 목표가 남았거나 목표가 없으면 달성이라 하지 않는다(#1153 동찬 리뷰)
    const view = (met: number, unresolved: number, open: number): GoalConclusionsView => ({
      kind: "ok",
      goals: { total: met + unresolved + open, met, unresolved, open, reasons: [] },
    });
    expect(goalStopBasis(view(1, 0, 1))).toBe("unknown");
    expect(goalStopBasis(view(0, 0, 0))).toBe("unknown");
    expect(goalStopBasis(view(1, 1, 1))).toBe("unresolved");
  });
});
