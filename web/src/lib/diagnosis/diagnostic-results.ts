import type { RemediationEntry } from "./remediation";

export type DiagnosticOutcome = "confirmed" | "review" | "not_executed" | "unknown" | "negative";
export const diagnosticOutcomeLabels: Record<DiagnosticOutcome, string> = {
  confirmed: "확정",
  review: "검토 필요",
  not_executed: "미실행",
  unknown: "결과 불명",
  negative: "정상 대조 결과",
};

/**
 * 서버가 원본 후보 항목에 투영한 프로그램 확정의 검증 방법(서버 report/diagnostic.go 검사와 같은 목록 — 이 방법이면 서버가
 * outcome confirmed만 허용한다): 사용자가 고른 접근통제 후속 검토(e3/v1, report.AccessReviewVerification, 계약
 * selected-access-review §6 '현재 판정' 투영)와 선택 후보 관찰 검증. 모델 판정이 아니다.
 */
const PROGRAM_CONFIRMED_VERIFICATIONS: readonly string[] = [
  "selected_access_review_e3",
  "passive_observation_v1",
  "passive_observation_v2",
  "active_observation_v1",
];
/** 모델 선택 검증(llm/v1)의 모델 판정 투영. 서버는 outcome model_supported만 허용한다. 확정이 아니므로 '검토 필요'로 센다 */
const MODEL_REVIEW_VERIFICATION = "selected_model_review_v1";
// JSON에는 없는 내부 표식이다. 열거 가능해 항목을 얕게 복사해도 정규화 근거가 남는다.
const normalizedModelReview: unique symbol = Symbol("normalizedModelReview");
type NormalizedModelEntry = RemediationEntry & { [normalizedModelReview]?: true };

/** 원본 model_supported를 파서가 review로 옮긴 항목만 재분류 대상으로 표시한다. */
export function classifyServerDiagnosticOutcome(entry: RemediationEntry): DiagnosticOutcome {
  const outcome = diagnosticOutcome(entry);
  if (entry.verification === MODEL_REVIEW_VERIFICATION && entry.outcome === "model_supported" && outcome === "review")
    (entry as NormalizedModelEntry)[normalizedModelReview] = true;
  return outcome;
}

/** 서버가 검증한 결과만 분류한다. 후보를 finding으로 승격하거나 서로 다른 원장을 합산하지 않는다. */
export function diagnosticOutcome(entry: RemediationEntry): DiagnosticOutcome {
  if (
    !/^[a-f0-9]{64}$/.test(entry.source_digest) ||
    !/^[a-f0-9]{64}$/.test(entry.evidence_digest) ||
    entry.evidence_version < 0 ||
    !entry.status ||
    !entry.observed_at ||
    Number.isNaN(Date.parse(entry.observed_at))
  )
    return "unknown";
  const manual = entry.verification === "manual_review_required";
  const verified = entry.verification === "stored_verification";
  // 후보 항목의 프로그램 확정 투영(후속 검토 · 관찰 검증)은 그 항목의 현재 판정이다. 다른 결과 · 다른 항목 종류는 받지 않는다.
  if (PROGRAM_CONFIRMED_VERIFICATIONS.includes(entry.verification))
    return entry.entry_id.startsWith("candidate-") && entry.outcome === "confirmed" ? "confirmed" : "unknown";
  // 파싱이 model_supported에서 정규화한 review만 다시 받는다. 서버 원본 review는 이 검증 방법으로 허용되지 않는다.
  if (entry.verification === MODEL_REVIEW_VERIFICATION)
    return entry.entry_id.startsWith("candidate-") &&
      (entry.outcome === "model_supported" ||
        (entry.outcome === "review" && (entry as NormalizedModelEntry)[normalizedModelReview] === true))
      ? "review"
      : "unknown";
  if (!manual && !verified) return "unknown";
  switch (entry.outcome) {
    case "confirmed":
      return entry.entry_id.startsWith("finding-") && verified ? "confirmed" : "unknown";
    case "negative":
      return entry.entry_id.startsWith("verdict-") && verified && entry.status === "allowed" ? "negative" : "unknown";
    case "review":
      if (entry.entry_id.startsWith("candidate-"))
        return manual && ["completed", "partial_policy_denial", "partial_unsupported"].includes(entry.status)
          ? "review"
          : "unknown";
      return "review";
    case "not_executed":
      return entry.entry_id.startsWith("candidate-") &&
        manual &&
        ["policy_not_executed", "unsupported", "forward_not_attempted", "isolation_unavailable"].includes(entry.status)
        ? "not_executed"
        : "unknown";
    default:
      return "unknown";
  }
}

export function summarizeDiagnosticEntries(entries: RemediationEntry[]): Record<DiagnosticOutcome, number> {
  const counts = { confirmed: 0, review: 0, not_executed: 0, unknown: 0, negative: 0 };
  for (const entry of entries) counts[diagnosticOutcome(entry)] += 1;
  return counts;
}
