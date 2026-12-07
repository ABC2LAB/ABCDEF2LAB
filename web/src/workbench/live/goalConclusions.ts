// 점검(task) 목표의 결론 (GET /api/tasks/{id}/goals, server/dto.go GoalDTO). 달성은 계획자(모델) 판단이고, 미결(abandoned)은
// 등록 시험 계정이 잠겨 이룰 수 없게 된 목표를 프로그램이 닫은 것이다(docs/contracts/model-login-attempts.md §5-1).
// 미결은 '시험하지 못함 = 판단 불가'이지 '취약점 없음'이 아니다(절대 규칙 5). 사유 코드는 화면에 그대로 보이지 않는다.

import { ApiError, apiFetch } from "@/lib/diagnosis/api";

/** 서버가 만들 수 있는 목표 상태(원본 ARTEX open · met + #1139 abandoned). 그 밖은 받지 않는다(#689 방어 파서). */
export const GOAL_STATES = ["open", "met", "abandoned"] as const;
export type GoalState = (typeof GOAL_STATES)[number];

/** 미결 사유(server unresolvedGoalReason 고정 어휘). 어휘 밖은 서버가 unknown 으로 줄여 보낸다. */
export const GOAL_UNRESOLVED_REASONS = ["test_accounts_unavailable", "unknown"] as const;
export type GoalUnresolvedReason = (typeof GOAL_UNRESOLVED_REASONS)[number];

/** 미결 사유 문구. 인증 가능 계정 수 기준은 server unresolvableGoalClasses(IDOR 2 미만 · 접근통제 0)와 같다. */
export const goalUnresolvedReasonText: Record<GoalUnresolvedReason, string> = {
  test_accounts_unavailable: "인증 가능한 시험 계정 부족(IDOR은 2개, 접근통제는 1개 필요)",
  unknown: "사유 확인 불가",
};
/** 미결인데 사유 칸이 없을 때(이 칸 이전 서버) 문구. 사유를 짐작하지 않는다. */
export const GOAL_REASON_MISSING_TEXT = "사유 기록 없음";

export interface GoalConclusions {
  total: number;
  /** 계획자(모델)가 달성했다고 판단한 목표 */
  met: number;
  /** 프로그램이 이룰 수 없다고 닫은 목표(판단 불가) */
  unresolved: number;
  /** 결론이 나지 않은 목표 */
  open: number;
  /** 미결 사유 문구별 수(처음 나온 순서). 사유 칸이 없으면 GOAL_REASON_MISSING_TEXT 로 센다. */
  reasons: Array<readonly [string, number]>;
}

const isOneOf = <T extends string>(list: readonly T[], v: unknown): v is T =>
  typeof v === "string" && (list as readonly string[]).includes(v);

/** 응답 본문을 결론 수로 줄인다. 서버가 만들 수 없는 모양(모르는 상태 · 사유, 미결 아닌 목표의 사유)이면 null. */
export function readGoalConclusions(body: unknown): GoalConclusions | null {
  if (!body || typeof body !== "object" || Array.isArray(body)) return null;
  const goals = (body as { goals?: unknown }).goals;
  if (!Array.isArray(goals)) return null;
  const out: GoalConclusions = { total: 0, met: 0, unresolved: 0, open: 0, reasons: [] };
  const reasons = new Map<string, number>();
  for (const g of goals) {
    if (!g || typeof g !== "object" || Array.isArray(g)) return null;
    const { state, unresolved_reason: reason } = g as { state?: unknown; unresolved_reason?: unknown };
    if (!isOneOf(GOAL_STATES, state)) return null;
    if (reason !== undefined && (state !== "abandoned" || !isOneOf(GOAL_UNRESOLVED_REASONS, reason))) return null;
    out.total++;
    if (state === "met") out.met++;
    else if (state === "open") out.open++;
    else {
      out.unresolved++;
      const text = reason === undefined ? GOAL_REASON_MISSING_TEXT : goalUnresolvedReasonText[reason];
      reasons.set(text, (reasons.get(text) ?? 0) + 1);
    }
  }
  out.reasons = [...reasons.entries()];
  return out;
}

/** GET /api/tasks/{id}/goals — 목표 결론 수. 서버가 만들 수 없는 응답이면 ApiError(502)로 '읽기 실패'가 된다. */
export async function fetchGoalConclusions(taskId: string, signal?: AbortSignal): Promise<GoalConclusions> {
  const body = await apiFetch<unknown>(`/api/tasks/${encodeURIComponent(taskId)}/goals`, { signal });
  const out = readGoalConclusions(body);
  if (!out) throw new ApiError(502, "목표 응답 모양이 계약과 다릅니다.");
  return out;
}

/** 판단 불가 칸 글: 수 + 사유. 사유가 하나면 'N — 사유', 여럿이면 '사유 n · 사유 m'. */
export function goalUnresolvedText(c: GoalConclusions): string {
  if (c.reasons.length === 1) return `${c.unresolved} — ${c.reasons[0][0]}`;
  return `${c.unresolved} — ${c.reasons.map(([text, n]) => `${text} ${n}`).join(" · ")}`;
}
