// 흐름 사건 이력(서버 사건 원장) 읽기. 공개 흐름 스냅숏의 events 는 최근 32줄 미리보기이고 응답 크기 상한(48KiB) 때 가장 먼저
// 줄어든다. 탐색 기록 화면은 그 미리보기를 쌓지 않고, 서버가 회차 순번(seq)으로 따로 남긴 원장을 쪽 단위로 읽는다
// (#1126 근본 해결, 계약 workbench-engine-workflow '사건 이력'). 새로고침 · 다른 브라우저 · 끝난 점검에서도 같은 줄이 보인다.

import { ApiError, apiFetch } from "@/lib/diagnosis/api";
import type { URLDiagnosisJob } from "@/lib/diagnosis/diagnosis-url";

import { validAttemptId, validCallRef } from "./e2Requests";
import type { WorkflowSnapshot } from "./workflow";

export const EVENT_PAGE_FORMAT = "abc2lab.workflow-events/v1";
/** 서버 한 쪽 줄 수 상한(diagnosisflow MaxEventPageSize) */
export const EVENT_PAGE_MAX = 100;
/**
 * 이 화면이 한 번에 들고 있는 탐색 기록 줄 상한. 넘으면 반대쪽 끝의 쪽부터 놓는다. 놓은 줄은 서버 원장에 그대로 있어
 * '이전 기록 더 보기' · '최근 기록으로'로 다시 읽는다(탭을 오래 켜 두어도 끝없이 늘지 않게)
 */
export const EVENT_LOG_KEEP = 2000;
/** 새 줄을 따라잡을 때 한 번에 이어 읽는 쪽 수. 넘게 밀렸으면 최근 쪽부터 다시 읽는다 */
export const EVENT_CATCHUP_PAGES = 10;

export type WorkflowLogEntry = WorkflowSnapshot["events"][number] & {
  seq: number;
  revision: number;
  /** 사건을 저장한 때의 흐름 단계. 원장 없이 모은 줄(부분 이력)은 모른다 */
  stage?: string;
  exploration_session_ref?: string;
  exploration_seq?: number;
};
export type WorkflowHistoryState = "complete" | "partial" | "incomplete";
export type WorkflowHistoryReason = "legacy_run" | "ledger_not_installed" | "ledger_gap" | "workflow_projection_failed";
export type WorkflowEventPage = {
  format: typeof EVENT_PAGE_FORMAT;
  job_id: string;
  task_id: string;
  run_ref: string;
  /** 늘 seq 오름차순 */
  events: WorkflowLogEntry[];
  older_cursor?: string;
  newer_cursor: string;
  has_older: boolean;
  has_newer: boolean;
  total: number;
  history_state: WorkflowHistoryState;
  history_reason?: WorkflowHistoryReason;
};
export type WorkflowEventQuery = { before?: string; after?: string; limit?: number };

const CURSOR = /^w1\.[lr]\.[0-9a-f]{16}\.(0|[1-9][0-9]{0,18})$/;
const REASONS: Record<WorkflowHistoryState, readonly (WorkflowHistoryReason | undefined)[]> = {
  complete: [undefined],
  partial: ["legacy_run", "ledger_not_installed"],
  incomplete: ["ledger_gap", "workflow_projection_failed"],
};
const obj = (v: unknown): v is Record<string, unknown> => !!v && typeof v === "object" && !Array.isArray(v);
const count = (v: unknown): v is number => Number.isSafeInteger(v) && Number(v) >= 0;
const text = (v: unknown, max: number): v is string => typeof v === "string" && v.length <= max && !/[\0\r\n]/.test(v);
const optText = (v: unknown, max: number) => v === undefined || text(v, max);
function invalid(): never {
  throw new ApiError(422, "invalid_workflow_events_contract");
}
export const validEventCursor = (v: unknown): v is string => typeof v === "string" && CURSOR.test(v);

/**
 * 서버 쪽을 엄격히 읽는다: 지금 점검(job · task · run)의 쪽, 줄은 seq 오름차순 · 겹침 없음, 커서는 서버 모양. 부분 이력(원장
 * 없이 모은 줄)은 단계를 모르고 원장 줄은 단계가 늘 있다. 다른 점검의 쪽 · 모양이 틀린 쪽은 받지 않는다(줄을 지어내지 않음).
 */
export function parseWorkflowEvents(value: unknown, job: Pick<URLDiagnosisJob, "id" | "task_id">): WorkflowEventPage {
  if (!obj(value) || !obj(value.workflow_events)) return invalid();
  const p = value.workflow_events;
  const state = p.history_state as WorkflowHistoryState;
  if (
    p.format !== EVENT_PAGE_FORMAT ||
    p.job_id !== job.id ||
    !job.task_id ||
    p.task_id !== job.task_id ||
    p.run_ref !== `run-${job.id}` ||
    !Object.hasOwn(REASONS, String(state)) ||
    !REASONS[state].includes(p.history_reason as WorkflowHistoryReason | undefined) ||
    !Array.isArray(p.events) ||
    p.events.length > EVENT_PAGE_MAX ||
    !count(p.total) ||
    p.events.length > p.total ||
    typeof p.has_older !== "boolean" ||
    typeof p.has_newer !== "boolean" ||
    !validEventCursor(p.newer_cursor) ||
    p.has_older !== (p.older_cursor !== undefined) ||
    (p.older_cursor !== undefined && !validEventCursor(p.older_cursor))
  )
    return invalid();
  const recovered = state === "partial";
  let last = 0;
  for (const e of p.events) {
    if (
      !obj(e) ||
      !count(e.seq) ||
      e.seq <= last ||
      !count(e.revision) ||
      e.revision < 1 ||
      !text(e.at, 64) ||
      Number.isNaN(Date.parse(e.at)) ||
      !text(e.kind, 64) ||
      !e.kind ||
      !optText(e.method, 16) ||
      !optText(e.path, 512) ||
      (e.status !== undefined && (!count(e.status) || e.status > 599)) ||
      ((e.call_ref !== undefined || e.attempt_id !== undefined) &&
        !(validCallRef(e.call_ref) && validAttemptId(e.attempt_id))) ||
      recovered !== (e.stage === undefined) ||
      !optText(e.stage, 32) ||
      !optText(e.exploration_session_ref, 128) ||
      (e.exploration_seq !== undefined && !count(e.exploration_seq))
    )
      return invalid();
    last = e.seq;
  }
  return p as WorkflowEventPage;
}

/** 한 쪽 읽기. 흐름이 아직 없는 점검(workflow_not_started)은 null — 기록 없음이지 읽기 실패가 아니다 */
export async function readWorkflowEvents(
  job: Pick<URLDiagnosisJob, "id" | "task_id">,
  query: WorkflowEventQuery,
  signal?: AbortSignal,
): Promise<WorkflowEventPage | null> {
  if ((query.before && query.after) || [query.before, query.after].some((c) => c !== undefined && !validEventCursor(c)))
    return invalid();
  const q = new URLSearchParams();
  if (query.before) q.set("before", query.before);
  if (query.after) q.set("after", query.after);
  if (query.limit !== undefined) q.set("limit", String(query.limit));
  const qs = q.toString();
  try {
    return parseWorkflowEvents(
      await apiFetch<unknown>(
        `/api/product/workflows/${encodeURIComponent(job.id)}/events${qs ? `?${qs}` : ""}`,
        { cache: "no-store", redirect: "error", signal },
        false,
      ),
      job,
    );
  } catch (error) {
    if (error instanceof ApiError && error.status === 409 && error.message === "workflow_not_started") return null;
    throw error;
  }
}

/** 서버가 커서를 받지 않음(다른 회차 · 이력 방식이 바뀜 · 범위 밖): 최근 쪽부터 다시 읽는다 */
export const isEventCursorError = (error: unknown) =>
  error instanceof ApiError &&
  (error.message === "workflow_events_cursor_invalid" || error.message === "workflow_events_cursor_mismatch");

/** 받아 둔 한 쪽: 줄과 그보다 오래된 줄을 받을 커서(서버가 준 것만 쓴다 — 커서를 화면이 만들지 않는다) */
type Chunk = { entries: readonly WorkflowLogEntry[]; older: string | null };
export type EventLog = {
  job: string;
  /** 최근 쪽을 한 번 받았다(흐름이 없는 점검이면 빈 기록으로 받음) */
  started: boolean;
  /** seq 오름차순 쪽들. 이어진 줄이다(쪽 사이에 빈 순번이 있으면 서버 원장에 없는 줄) */
  chunks: readonly Chunk[];
  /** 새 줄을 받을 after 커서. null 이면 아직 흐름이 없어 최근 쪽부터 읽는다 */
  newer: string | null;
  /** 최근 줄을 따라간다. 이전 기록을 많이 읽어 최근 쪽을 놓았으면 false(그동안 새 줄을 붙이지 않음) */
  following: boolean;
  total: number;
  history: { state: WorkflowHistoryState; reason?: WorkflowHistoryReason } | null;
};

export const emptyEventLog = (job: string): EventLog => ({
  job,
  started: false,
  chunks: [],
  newer: null,
  following: true,
  total: 0,
  history: null,
});
const size = (chunks: readonly Chunk[]) => chunks.reduce((n, c) => n + c.entries.length, 0);
const firstSeq = (log: EventLog) => log.chunks[0]?.entries[0]?.seq ?? 0;
const lastSeq = (log: EventLog) => log.chunks.at(-1)?.entries.at(-1)?.seq ?? 0;
const meta = (page: WorkflowEventPage) => ({
  total: page.total,
  history: { state: page.history_state, ...(page.history_reason ? { reason: page.history_reason } : {}) },
});

/** 최근 쪽으로 새로 시작한다. page 가 null 이면 흐름이 아직 없는 점검 */
export function startEventLog(job: string, page: WorkflowEventPage | null): EventLog {
  if (!page) return { ...emptyEventLog(job), started: true };
  return {
    ...emptyEventLog(job),
    started: true,
    chunks: page.events.length ? [{ entries: page.events, older: page.older_cursor ?? null }] : [],
    newer: page.newer_cursor,
    ...meta(page),
  };
}

/** after 로 받은 새 줄을 뒤에 붙인다. 이미 받은 순번은 다시 붙이지 않고, 상한을 넘으면 가장 오래된 쪽부터 놓는다 */
export function appendNewerEvents(log: EventLog, page: WorkflowEventPage): EventLog {
  if (!log.following) return log;
  const last = lastSeq(log);
  const fresh = page.events.filter((e) => e.seq > last);
  let chunks = fresh.length ? [...log.chunks, { entries: fresh, older: page.older_cursor ?? null }] : log.chunks;
  let n = size(chunks);
  while (n > EVENT_LOG_KEEP && chunks.length > 1) {
    n -= chunks[0].entries.length;
    chunks = chunks.slice(1);
  }
  return { ...log, chunks, newer: page.newer_cursor, ...meta(page) };
}

/**
 * before 로 받은 이전 줄을 앞에 붙인다. 상한을 넘으면 가장 최근 쪽부터 놓고 새 줄 따라가기를 멈춘다(보던 이전 기록이 새 줄에
 * 밀려 사라지지 않게). '최근 기록으로'가 최근 쪽부터 다시 읽는다
 */
export function prependOlderEvents(log: EventLog, page: WorkflowEventPage): EventLog {
  const first = firstSeq(log);
  const fresh = page.events.filter((e) => first === 0 || e.seq < first);
  let chunks: Chunk[] = fresh.length
    ? [{ entries: fresh, older: page.older_cursor ?? null }, ...log.chunks]
    : log.chunks.map((c, i) => (i === 0 ? { ...c, older: page.older_cursor ?? null } : c));
  let following = log.following;
  let n = size(chunks);
  while (n > EVENT_LOG_KEEP && chunks.length > 1) {
    n -= (chunks.at(-1) as Chunk).entries.length;
    chunks = chunks.slice(0, -1);
    following = false;
  }
  return { ...log, chunks, following, ...meta(page) };
}

export const eventLogEntries = (log: EventLog): WorkflowLogEntry[] => log.chunks.flatMap((c) => c.entries);
export const eventLogOlder = (log: EventLog): string | null => log.chunks[0]?.older ?? null;
