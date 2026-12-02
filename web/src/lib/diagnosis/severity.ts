import { diagnosticOutcome } from "./diagnostic-results";
import type { RemediationEntry } from "./remediation";

export const SEVERITY_LABELS = { critical: "심각", high: "높음", medium: "중간", low: "낮음" } as const;
export type SeverityLevel = keyof typeof SEVERITY_LABELS;
/**
 * 서버가 보낼 수 있지만 화면에는 등급으로 두지 않는 값. `info`(정보성)는 엔진 · 보고서에는 남아 있으나 화면에서는 보지 않아
 * (사용자 12/02) 등급 없음(위험도 미평가)과 같이 다룬다 — 낮음으로 올리지 않는다. 줄은 숨기지 않고 딱지만 미평가다.
 */
const UNSHOWN_SEVERITIES: readonly string[] = ["info"];
/** 화면에 보이는 등급. 모르는 값 · 화면에 두지 않는 값(info)은 null */
export function severityLevel(value: unknown): SeverityLevel | null {
  return typeof value === "string" && Object.hasOwn(SEVERITY_LABELS, value) ? (value as SeverityLevel) : null;
}
/** 서버 계약에 있는 등급 값인지(화면에 두지 않는 info 포함) — 파서가 응답 모양을 검사할 때 쓴다 */
export function knownSeverity(value: unknown): boolean {
  return severityLevel(value) !== null || (typeof value === "string" && UNSHOWN_SEVERITIES.includes(value));
}

/** 심각도는 판정이 아니다. 미평가·불명·비취약 자료를 위험도에 섞지 않는다. */
export function entrySeverity(entry: RemediationEntry): SeverityLevel | null {
  const value = severityLevel(entry.severity),
    outcome = diagnosticOutcome(entry);
  if (!value || entry.source_load_failed) return null;
  if (outcome === "confirmed") return value;
  if (
    outcome === "review" &&
    entry.entry_id.startsWith("candidate-") &&
    entry.status === "completed" &&
    !entry.truncated &&
    entry.severity_source === "worker_estimate" &&
    validSeverityRationale(entry.severity_rationale)
  )
    return value;
  return null;
}
export function entrySeverityLabel(entry: RemediationEntry): string {
  const value = entrySeverity(entry);
  if (!value) return "위험도 미평가";
  // '예상' 말은 붙이지 않는다(사용자 11/24). 검토 필요 항목은 판정 딱지('검토 필요')가 확정이 아님을 말한다
  return SEVERITY_LABELS[value];
}

export function validSeverityRationale(value: unknown): value is string {
  return (
    typeof value === "string" &&
    [...value.trim()].length >= 8 &&
    new TextEncoder().encode(value).length <= 1024 &&
    /\p{Script=Hangul}/u.test(value) &&
    !/\p{Cc}/u.test(value)
  );
}
