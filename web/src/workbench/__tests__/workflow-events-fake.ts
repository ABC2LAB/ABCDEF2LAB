// 시험용 사건 원장: 서버(diagnosisflow eventWindow.page)와 같은 쪽 규칙으로 답하고, 만든 쪽을 화면 파서로 다시 읽어
// 계약 모양인지 확인한다(가짜가 화면이 받지 않을 쪽을 주지 않게).

import type { URLDiagnosisJob } from "@/lib/diagnosis/diagnosis-url";

import type { WorkflowSnapshot } from "../live/workflow";
import {
  parseWorkflowEvents,
  type WorkflowEventPage,
  type WorkflowEventQuery,
  type WorkflowHistoryReason,
  type WorkflowHistoryState,
  type WorkflowLogEntry,
} from "../live/workflowEvents";

export const FAKE_BINDING = "0123456789abcdef";
export const fakeCursor = (n: number, kind: "l" | "r" = "l") => `w1.${kind}.${FAKE_BINDING}.${n}`;
const seqOf = (cursor: string) => Number(cursor.split(".").at(-1));

export type FakeLedger = {
  entries: WorkflowLogEntry[];
  state?: WorkflowHistoryState;
  reason?: WorkflowHistoryReason;
};

/** 흐름 사건을 원장 줄로(순번 1부터). 부분 이력(원장 없이 모은 줄)은 단계를 모른다 */
export function ledgerEntries(
  events: WorkflowSnapshot["events"],
  opts: { from?: number; stage?: string | null } = {},
): WorkflowLogEntry[] {
  const from = opts.from ?? 1;
  return events.map((e, i) => ({
    ...e,
    seq: from + i,
    revision: from + i,
    ...(opts.stage === null ? {} : { stage: opts.stage ?? "crawling" }),
  }));
}

export function serveLedger(
  job: Pick<URLDiagnosisJob, "id" | "task_id">,
  ledger: FakeLedger,
  q: WorkflowEventQuery,
): WorkflowEventPage {
  const all = ledger.entries;
  const limit = q.limit ?? 100;
  const state = ledger.state ?? "complete";
  const kind = state === "partial" ? "r" : "l";
  let rows: WorkflowLogEntry[];
  let anchor = 0;
  let before = false;
  if (q.after) {
    anchor = seqOf(q.after);
    rows = all.filter((e) => e.seq > anchor).slice(0, limit);
  } else if (q.before) {
    anchor = seqOf(q.before);
    before = true;
    rows = all.filter((e) => e.seq < anchor).slice(-limit);
  } else rows = all.slice(-limit);
  const first = all[0]?.seq ?? 0;
  const last = all.at(-1)?.seq ?? 0;
  const page: Record<string, unknown> = {
    format: "abc2lab.workflow-events/v1",
    job_id: job.id,
    task_id: job.task_id,
    run_ref: `run-${job.id}`,
    events: rows,
    total: all.length,
    history_state: state,
    ...(ledger.reason ? { history_reason: ledger.reason } : {}),
    has_older: false,
    has_newer: false,
  };
  if (!rows.length) {
    page.newer_cursor = fakeCursor(before ? anchor - 1 : anchor, kind);
    if (!before && all.length) {
      page.has_older = true;
      page.older_cursor = fakeCursor(anchor + 1, kind);
    }
  } else {
    const low = rows[0].seq;
    const high = (rows.at(-1) as WorkflowLogEntry).seq;
    page.newer_cursor = fakeCursor(high, kind);
    page.has_newer = high < last;
    if (first < low) {
      page.has_older = true;
      page.older_cursor = fakeCursor(low, kind);
    }
  }
  return parseWorkflowEvents({ workflow_events: page }, job);
}
