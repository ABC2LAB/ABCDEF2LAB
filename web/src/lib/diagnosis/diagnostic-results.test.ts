import { describe, expect, it } from "vitest";

import { diagnosticOutcome, summarizeDiagnosticEntries } from "./diagnostic-results";
import { parseRemediationData, type RemediationEntry } from "./remediation";
import { entrySeverity } from "./severity";

const valid = {
  entry_id: "candidate-1",
  title: "의심 후보",
  outcome: "review",
  status: "completed",
  verification: "manual_review_required",
  source_digest: "a".repeat(64),
  evidence_digest: "b".repeat(64),
  evidence_version: 1,
  report_version: "report-v1",
  observed_at: "2026-11-09T00:00:00Z",
  run: "run-1",
  intent_id: 1,
  summary: "관찰",
  evidence: "비민감 근거",
  report: "",
  remediation: "",
  available: true,
  unavailable_reason: "",
} satisfies RemediationEntry;

describe("diagnostic result DTO", () => {
  it("uses canonical report entries without summing a second findings ledger", () => {
    const data = parseRemediationData(
      {
        task_id: 42,
        entries: [
          valid,
          { ...valid, entry_id: "finding-2", outcome: "confirmed", verification: "stored_verification" },
          { ...valid, entry_id: "candidate-3", outcome: "not_executed", status: "policy_not_executed" },
          { ...valid, entry_id: "candidate-4", outcome: "unknown", status: "result_unknown" },
          {
            ...valid,
            entry_id: "verdict-5",
            outcome: "negative",
            status: "allowed",
            verification: "stored_verification",
          },
        ],
      },
      "42",
    );
    expect(summarizeDiagnosticEntries(data.entries)).toEqual({
      confirmed: 1,
      review: 1,
      not_executed: 1,
      unknown: 1,
      negative: 1,
    });
  });

  it.each([
    { ...valid, outcome: "confirmed" },
    { ...valid, outcome: "negative" },
    { ...valid, entry_id: "finding-1", outcome: "confirmed" },
    { ...valid, outcome: "future_value" },
    { ...valid, evidence_digest: "" },
    { ...valid, evidence_version: -1 },
    { ...valid, verification: "unconfirmed" },
    { ...valid, observed_at: "" },
  ])("never upgrades unsupported or incomplete evidence", (entry) => {
    expect(diagnosticOutcome(entry)).toBe("unknown");
  });

  it("keeps an ambiguous judgment safely unknown without inventing evidence", () => {
    const data = parseRemediationData(
      { task_id: 42, entries: [{ entry_id: "candidate-1", outcome: { invalid: true } }] },
      "42",
    );
    expect(data.entries[0].outcome).toBe("unknown");
    expect(diagnosticOutcome(data.entries[0])).toBe("unknown");
  });

  it.each([
    { task_id: 99, entries: [valid] },
    { task_id: "42", entries: [valid] },
    { task_id: 42, entries: [valid, valid] },
    { task_id: 42, entries: [{ ...valid, entry_id: "untrusted-1" }] },
    { task_id: 42, entries: null },
    { task_id: 42, entries: [{ ...valid, context: { component: {} } }] },
    { task_id: 42, entries: [{ ...valid, record: { id: 1, entry_id: "candidate-2", stale: false } }] },
  ])("rejects wrong scope, duplicate identity, and malformed nested data", (value) => {
    expect(() => parseRemediationData(value, "42")).toThrow();
  });

  it("preserves a legacy finding with evidence version zero as review, not confirmed", () => {
    expect(diagnosticOutcome({ ...valid, entry_id: "finding-1", evidence_version: 0 })).toBe("review");
  });

  // 작업 16 종단: 사용자가 고른 접근통제 후속 검토가 확정하면 서버가 원본 후보 항목에 현재 판정으로 투영한다(계약
  // selected-access-review §6). 이 투영을 결과 불명 · '판정 또는 증거 정보를 확인하지 못했어요'로 내리면 안 된다.
  it("counts server-projected program confirmations on candidate entries as confirmed", () => {
    const projected = { ...valid, outcome: "confirmed", verification: "selected_access_review_e3" };
    const data = parseRemediationData(
      {
        task_id: 42,
        entries: [
          projected,
          { ...projected, entry_id: "candidate-2", verification: "passive_observation_v1" },
          { ...projected, entry_id: "candidate-3", verification: "active_observation_v1" },
          { ...valid, entry_id: "candidate-4", outcome: "model_supported", verification: "selected_model_review_v1" },
          { ...projected, entry_id: "candidate-5", verification: "passive_observation_v2" },
        ],
      },
      "42",
    );
    expect(data.entries.map((e) => [e.outcome, e.available, e.unavailable_reason])).toEqual([
      ["confirmed", true, ""],
      ["confirmed", true, ""],
      ["confirmed", true, ""],
      // 모델 판정은 확정이 아니다(검토 필요) — 근거 문제가 아니므로 다시 조회하라고 하지 않는다
      ["review", true, ""],
      ["confirmed", true, ""],
    ]);
    expect(diagnosticOutcome(data.entries[3])).toBe("review");
    expect(entrySeverity({ ...data.entries[0], severity: "미평가" })).toBeNull();
    expect(entrySeverity({ ...data.entries[1], severity: "info" })).toBe("info");
    expect(entrySeverity({ ...data.entries[3], severity: "미평가" })).toBeNull();
    expect(summarizeDiagnosticEntries(data.entries)).toEqual({
      confirmed: 4,
      review: 1,
      not_executed: 0,
      unknown: 0,
      negative: 0,
    });
  });

  it.each([
    // 서버는 이 방법이면 confirmed만 보낸다. 다른 결과 · 후보가 아닌 항목은 버린다
    { ...valid, outcome: "review", verification: "selected_access_review_e3" },
    { ...valid, entry_id: "finding-1", outcome: "confirmed", verification: "selected_access_review_e3" },
    { ...valid, outcome: "confirmed", verification: "selected_model_review_v1" },
    { ...valid, outcome: "review", verification: "selected_model_review_v1" },
    { ...valid, outcome: "review", verification: "selected_model_review_v1", source_outcome: "model_supported" },
    { ...valid, outcome: "model_supported", verification: "manual_review_required" },
  ])("rejects projections the server never sends", (entry) => {
    expect(diagnosticOutcome(entry)).toBe("unknown");
    const data = parseRemediationData({ task_id: 42, entries: [entry] }, "42");
    expect(data.entries[0].available).toBe(false);
    expect(summarizeDiagnosticEntries(data.entries).confirmed).toBe(0);
  });

  it("distinguishes a valid empty ledger from a failed read", () => {
    expect(parseRemediationData({ task_id: 42, entries: [] }, "42").entries).toEqual([]);
    expect(() => parseRemediationData(undefined, "42")).toThrow();
  });
});

it("rejects reproduction steps bound to another task, entry, run or evidence version", () => {
  const step = {
    task_id: 42,
    entry_id: valid.entry_id,
    id: `step-${"c".repeat(24)}`,
    number: 1,
    title: "저장 관찰",
    source_step_id: "actual",
    run_ref: valid.run,
    call_ref: "call-1",
    evidence_ref: "proof-1",
    evidence_version: valid.evidence_version,
    evidence_digest: valid.evidence_digest,
    binding_digest: "c".repeat(64),
    observed_at: valid.observed_at,
    method: "GET",
    path: "/safe",
    prerequisites: "",
    observation: "실제 기록",
    truncated: false,
    capture: { status: "not_captured" },
  };
  const read = (s: unknown) => parseRemediationData({ task_id: 42, entries: [{ ...valid, steps: [s] }] }, "42");
  expect(read(step).entries[0].steps?.[0].id).toBe(step.id);
  for (const change of [
    { task_id: 43 },
    { entry_id: "candidate-2" },
    { run_ref: "foreign-run" },
    { evidence_version: 2 },
    { evidence_digest: "e".repeat(64) },
    { id: `step-${"d".repeat(24)}` },
    { capture: { status: "captured", digest: "invalid" } },
  ])
    expect(() => read({ ...step, ...change })).toThrow();
  // 공유용 사본이 없어 서버가 더 만들지 않는 캡처 상태(DLP 폐기 ⑥-2a)는 받지 않는다
  expect(() => read({ ...step, capture: { status: "shared_omitted" } })).toThrow();
});
