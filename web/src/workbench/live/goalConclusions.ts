// 점검(task) 목표의 결론 (GET /api/tasks/{id}/diagnosis-run 의 goals · goals_unavailable 칸, server diagnosisRunResponse).
// 달성은 계획자(모델) 판단이고, 미결은 프로그램이 닫은 목표다: 등록 시험 계정이 잠겨 이룰 수 없게 된 목표
// (docs/contracts/model-login-attempts.md §5-1)와, 그 밖 유형 목표의 시험 범위 확인이 같은 거절로 이어진 목표
// (docs/contracts/diagnostic-coverage-record.md §5), 진단 계획자가 새 방향 없이 의도 0개로 멈춘 목표(server planner_stall.go)다. 미결은 '시험하지 못함 = 판단 불가'이지 '취약점 없음'이 아니다(절대 규칙 5).
// 사유 코드는 화면에 그대로 보이지 않는다. 실행 기록 경로는 제품 중계 · 저장 보고서 핸들러가 이미 작업 결속과 함께 연다.

import { ApiError, apiFetch } from "@/lib/diagnosis/api";

/** 미결 사유(server readTaskGoalConclusions 고정 어휘). 어휘 밖은 서버가 unknown 으로 줄여 보낸다. */
export const GOAL_UNRESOLVED_REASONS = [
  "test_accounts_unavailable",
  "coverage_record_incomplete",
  "coverage_check_unavailable",
  "planner_no_direction",
  "unknown",
] as const;
export type GoalUnresolvedReason = (typeof GOAL_UNRESOLVED_REASONS)[number];

/**
 * 미결 사유 문구. 인증 가능 계정 수 기준은 server unresolvableGoalClasses(IDOR 2 미만 · 접근통제 0)와 같다.
 * 시험 범위 사유 문구는 보고서(report goalReasonText)와 같다.
 */
export const goalUnresolvedReasonText: Record<GoalUnresolvedReason, string> = {
  test_accounts_unavailable: "인증 가능한 시험 계정 부족(IDOR은 2개, 접근통제는 1개 필요)",
  coverage_record_incomplete: "시험 범위 기록 미완(같은 거절 반복)",
  coverage_check_unavailable: "시험 범위 확인 불가(같은 거절 반복)",
  planner_no_direction: "계획자가 새 진단 방향 없이 멈춤(시험하지 못함)",
  unknown: "사유 확인 불가",
};

export interface GoalConclusions {
  total: number;
  /** 계획자(모델)가 달성했다고 판단한 목표 */
  met: number;
  /** 프로그램이 이룰 수 없다고 닫은 목표(판단 불가) */
  unresolved: number;
  /** 결론이 나지 않은 목표 */
  open: number;
  /** 미결 사유 문구별 수(어휘 순서, 0은 뺀다) */
  reasons: Array<readonly [string, number]>;
}

/**
 * 목표 결론 조회 결과.
 * - ok: 서버가 센 결론(목표 0개 포함)
 * - absent: 실행 기록이 없거나(404 · 미실행) 이 칸 이전 서버 — 목표를 모른다
 * - unavailable: 서버가 목표를 못 읽었거나(goals_unavailable) 이 작업의 기록이 아님(403)
 */
export type GoalConclusionsView = { kind: "ok"; goals: GoalConclusions } | { kind: "absent" } | { kind: "unavailable" };

const natural = (v: unknown): v is number => typeof v === "number" && Number.isSafeInteger(v) && v >= 0;
const object = (v: unknown): v is Record<string, unknown> => !!v && typeof v === "object" && !Array.isArray(v);

/** goals 칸을 읽는다. 서버가 만들 수 없는 모양(음수 · 합 불일치 · 모르는 사유)이면 null(#689 방어 파서). */
export function readGoalConclusions(v: unknown): GoalConclusions | null {
  if (!object(v)) return null;
  const { total, met, unresolved, open, unresolved_reasons: reasons } = v;
  if (!natural(total) || !natural(met) || !natural(unresolved) || !natural(open)) return null;
  if (met + unresolved + open !== total || !object(reasons)) return null;
  let sum = 0;
  for (const [key, n] of Object.entries(reasons)) {
    if (!(GOAL_UNRESOLVED_REASONS as readonly string[]).includes(key) || !natural(n) || n === 0) return null;
    sum += n;
  }
  if (sum !== unresolved) return null;
  return {
    total,
    met,
    unresolved,
    open,
    reasons: GOAL_UNRESOLVED_REASONS.filter((r) => natural(reasons[r])).map(
      (r) => [goalUnresolvedReasonText[r], reasons[r] as number] as const,
    ),
  };
}

/** 실행 기록 응답 본문 → 목표 결론. 다른 작업 기록이거나 goals 모양이 틀리면 null. */
export function readGoalConclusionsView(body: unknown, taskId: string): GoalConclusionsView | null {
  if (!object(body) || String(body.task_id) !== taskId) return null;
  if (body.goals_unavailable !== undefined) {
    return body.goals_unavailable === true && body.goals === undefined ? { kind: "unavailable" } : null;
  }
  if (body.goals === undefined) return { kind: "absent" };
  const goals = readGoalConclusions(body.goals);
  return goals ? { kind: "ok", goals } : null;
}

/** GET /api/tasks/{id}/diagnosis-run 에서 목표 결론만 읽는다. 모양이 계약과 다르면 ApiError(502)로 '읽기 실패'가 된다. */
export async function fetchGoalConclusions(taskId: string, signal?: AbortSignal): Promise<GoalConclusionsView> {
  let body: unknown;
  try {
    body = await apiFetch<unknown>(`/api/tasks/${encodeURIComponent(taskId)}/diagnosis-run`, {
      cache: "no-store",
      signal,
    });
  } catch (err) {
    if (err instanceof ApiError && err.status === 404) return { kind: "absent" };
    if (err instanceof ApiError && err.status === 403) return { kind: "unavailable" };
    throw err;
  }
  const out = readGoalConclusionsView(body, taskId);
  if (!out) throw new ApiError(502, "실행 기록의 목표 결론 모양이 계약과 다릅니다.");
  return out;
}

/** 판단 불가 칸 글: 수 + 사유. 사유가 하나면 'N — 사유', 여럿이면 'N — 사유 n · 사유 m'. */
export function goalUnresolvedText(c: GoalConclusions): string {
  if (c.reasons.length === 1) return `${c.unresolved} — ${c.reasons[0][0]}`;
  return `${c.unresolved} — ${c.reasons.map(([text, n]) => `${text} ${n}`).join(" · ")}`;
}

/** 실행 결과 줄의 '목표로 멈춘 작업' 문구를 고르는 근거. 읽기 전 · 못 읽음 · 열린 목표가 남음 · 목표 없음은 unknown. */
export type GoalStopBasis = "unknown" | "met" | "unresolved";

export function goalStopBasis(view: GoalConclusionsView | null | undefined): GoalStopBasis {
  if (view?.kind !== "ok") return "unknown";
  const g = view.goals;
  if (g.unresolved > 0) return "unresolved";
  // 달성은 목표가 하나 이상이고 모두 met 일 때만(계약 §5-1). 열린 목표가 남았거나 목표가 없으면 근거가 없어 확인 전으로 둔다
  return g.total > 0 && g.met === g.total ? "met" : "unknown";
}
