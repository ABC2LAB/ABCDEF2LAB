// 흐름 사건 이력(#1126 근본 해결): 서버 원장 쪽 파서 · 받아 둔 쪽 합치기 · 점검별 이력 훅.

import { act, renderHook, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("@/lib/diagnosis/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/diagnosis/api")>()),
  apiFetch: vi.fn(),
}));
vi.mock("../live/workflowEvents", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../live/workflowEvents")>()),
  readWorkflowEvents: vi.fn(),
}));

import { ApiError, apiFetch } from "@/lib/diagnosis/api";
import { running } from "@/lib/diagnosis/diagnosis-url-fixtures";

import { useWorkflowEventLog } from "../live/useWorkflowEventLog";
import { FLOW_VERSION, type WorkflowSnapshot } from "../live/workflow";
import * as events from "../live/workflowEvents";
import {
  appendNewerEvents,
  EVENT_CATCHUP_PAGES,
  EVENT_LOG_KEEP,
  eventLogEntries,
  eventLogOlder,
  parseWorkflowEvents,
  prependOlderEvents,
  startEventLog,
  type WorkflowLogEntry,
} from "../live/workflowEvents";
import { type FakeLedger, fakeCursor, ledgerEntries, serveLedger } from "./workflow-events-fake";

const actual = await vi.importActual<typeof import("../live/workflowEvents")>("../live/workflowEvents");

const jobA = {
  ...running,
  id: "job-a",
  task_id: "42",
  input: { ...running.input, workflow_mode: "ai_auto_v1" as const },
};
const jobB = { ...jobA, id: "job-b", task_id: "43" };
const flowOf = (job: typeof jobA, revision: number, logSeq: number): WorkflowSnapshot => ({
  format: FLOW_VERSION,
  job_id: job.id,
  task_id: job.task_id,
  run_ref: `run-${job.id}`,
  source_digest: job.source_digest,
  revision,
  mode: "ai_auto_v1",
  stage: "crawling",
  paused: false,
  initial_completed: false,
  reversible_writes: false,
  deep_runs: 0,
  deep_closed: 0,
  limits: {
    format: FLOW_VERSION,
    max_pages: 4,
    max_endpoints: 32,
    max_response_bytes: 4096,
    allow_reversible_writes: false,
  },
  counts: { found: 0, visited: 0, queued: 0, sent: 0, attempted: 0, unknown: 0, blocked: 0 },
  endpoints: [],
  // 미리보기는 비어 있다(응답 크기 상한으로 다 덜어 냄) — 이력은 이것과 상관없이 원장에서 읽는다
  events: [],
  detail_truncated: true,
  log_seq: logSeq,
  commands: [],
  updated_at: "2026-12-04T00:00:00Z",
});
const visit = (n: number): WorkflowSnapshot["events"][number] => ({
  at: `2026-12-04T00:${String(Math.floor(n / 60) % 60).padStart(2, "0")}:${String(n % 60).padStart(2, "0")}Z`,
  kind: "exploration_observed",
  method: "GET",
  path: `/p${n}`,
  status: 200,
});
const visits = (from: number, to: number) => Array.from({ length: to - from + 1 }, (_, i) => visit(from + i));
const seqs = (list: readonly WorkflowLogEntry[]) => list.map((e) => e.seq);
const range = (from: number, to: number) => Array.from({ length: to - from + 1 }, (_, i) => from + i);
const page = (job: typeof jobA, ledger: FakeLedger, q: events.WorkflowEventQuery = {}) => serveLedger(job, ledger, q);

beforeEach(() => {
  vi.resetAllMocks();
});

describe("사건 이력 쪽 파서", () => {
  const good = () => ({
    workflow_events: {
      format: "abc2lab.workflow-events/v1",
      job_id: jobA.id,
      task_id: jobA.task_id,
      run_ref: `run-${jobA.id}`,
      events: [
        { ...visit(1), seq: 1, revision: 1, stage: "crawling" },
        { ...visit(1), seq: 2, revision: 1, stage: "crawling" },
      ],
      older_cursor: fakeCursor(1),
      newer_cursor: fakeCursor(2),
      has_older: true,
      has_newer: false,
      total: 3,
      history_state: "complete",
    },
  });
  type Page = ReturnType<typeof good>["workflow_events"];
  it("지금 점검의 계약 모양 쪽만 받는다(같은 시각 · 경로라도 순번이 다르면 다른 줄)", () => {
    expect(seqs(parseWorkflowEvents(good(), jobA).events)).toEqual([1, 2]);
    const bad: Array<[string, (p: Page) => void]> = [
      ["다른 점검", (p) => (p.job_id = jobB.id)],
      ["다른 작업", (p) => (p.task_id = "99")],
      ["다른 회차 참조", (p) => (p.run_ref = "run-other")],
      ["다른 형식", (p) => (p.format = "abc2lab.workflow-events/v2")],
      ["순번 역순", (p) => (p.events[1].seq = 1)],
      ["순번 0", (p) => (p.events[0].seq = 0)],
      ["판 0", (p) => (p.events[0].revision = 0)],
      ["원장 줄에 단계 없음", (p) => delete (p.events[0] as { stage?: string }).stage],
      ["시각 아님", (p) => (p.events[0].at = "어제")],
      ["커서 모양", (p) => (p.newer_cursor = "2")],
      ["이전 커서와 has_older 어긋남", (p) => (p.has_older = false)],
      ["전체보다 많은 줄", (p) => (p.total = 1)],
      ["모르는 이력 상태", (p) => (p.history_state = "lost")],
      ["완전 이력에 까닭", (p) => Object.assign(p, { history_reason: "ledger_gap" })],
      ["경로에 줄바꿈", (p) => (p.events[0].path = "/a\nb")],
      ["요청 식별자 하나만", (p) => Object.assign(p.events[0], { call_ref: "call-1" })],
    ];
    for (const [name, change] of bad) {
      const v = good();
      change(v.workflow_events);
      expect(() => parseWorkflowEvents(v, jobA), name).toThrow(ApiError);
    }
    // 부분 이력(원장 없이 모은 줄)은 단계를 모른다
    const partial = good();
    Object.assign(partial.workflow_events, { history_state: "partial", history_reason: "legacy_run" });
    for (const e of partial.workflow_events.events) delete (e as { stage?: string }).stage;
    expect(parseWorkflowEvents(partial, jobA).history_reason).toBe("legacy_run");
    const tooMany = good();
    tooMany.workflow_events.events = ledgerEntries(visits(1, 101)) as Page["events"];
    tooMany.workflow_events.total = 200;
    expect(() => parseWorkflowEvents(tooMany, jobA)).toThrow(ApiError);
  });

  it("조회는 서버 커서 · 쪽 크기만 싣고, 흐름이 없는 점검(workflow_not_started)은 읽기 실패가 아니라 null", async () => {
    vi.mocked(apiFetch).mockResolvedValue(good());
    await actual.readWorkflowEvents(jobA, { before: fakeCursor(5), limit: 20 });
    expect(vi.mocked(apiFetch).mock.calls[0][0]).toBe(
      `/api/product/workflows/job-a/events?before=${encodeURIComponent(fakeCursor(5))}&limit=20`,
    );
    await actual.readWorkflowEvents(jobA, {});
    expect(vi.mocked(apiFetch).mock.calls[1][0]).toBe("/api/product/workflows/job-a/events");
    await expect(actual.readWorkflowEvents(jobA, { after: "5" })).rejects.toThrow(ApiError);
    await expect(actual.readWorkflowEvents(jobA, { before: fakeCursor(1), after: fakeCursor(1) })).rejects.toThrow(
      ApiError,
    );
    expect(apiFetch).toHaveBeenCalledTimes(2);
    vi.mocked(apiFetch).mockRejectedValueOnce(new ApiError(409, "workflow_not_started"));
    expect(await actual.readWorkflowEvents(jobA, {})).toBeNull();
    vi.mocked(apiFetch).mockRejectedValueOnce(new ApiError(409, "workflow_unavailable"));
    await expect(actual.readWorkflowEvents(jobA, {})).rejects.toThrow("workflow_unavailable");
  });
});

describe("받아 둔 쪽 합치기", () => {
  const ledger: FakeLedger = { entries: ledgerEntries(visits(1, EVENT_LOG_KEEP + 150)) };
  it("새 줄은 뒤에 한 번씩, 상한을 넘으면 가장 오래된 쪽을 놓고 놓은 줄은 서버 커서로 다시 읽는다", () => {
    let log = startEventLog(jobA.id, page(jobA, { entries: ledger.entries.slice(0, 100) }));
    expect(eventLogOlder(log)).toBeNull();
    let after = log.newer as string;
    for (;;) {
      const p = page(jobA, ledger, { after });
      log = appendNewerEvents(log, p);
      // 같은 쪽을 다시 받아도 줄이 겹치지 않는다
      expect(appendNewerEvents(log, p).chunks).toBe(log.chunks);
      after = log.newer as string;
      if (!p.has_newer) break;
    }
    const list = eventLogEntries(log);
    expect(list.length).toBeLessThanOrEqual(EVENT_LOG_KEEP);
    expect(list.at(-1)?.seq).toBe(EVENT_LOG_KEEP + 150);
    expect(new Set(seqs(list)).size).toBe(list.length);
    // 놓은 줄의 바로 앞까지 서버가 준 커서로 다시 읽는다(빈 순번 없이 이어진다)
    const older = page(jobA, ledger, { before: eventLogOlder(log) as string });
    expect(older.events.at(-1)?.seq).toBe((list[0].seq as number) - 1);
  });

  it("이전 줄을 상한 넘게 읽으면 가장 최근 쪽을 놓고 새 줄 따라가기를 멈춘다(보던 이전 기록이 밀려나지 않게)", () => {
    let log = startEventLog(jobA.id, page(jobA, ledger));
    expect(seqs(eventLogEntries(log))).toEqual(range(EVENT_LOG_KEEP + 51, EVENT_LOG_KEEP + 150));
    while (eventLogOlder(log) && log.following)
      log = prependOlderEvents(log, page(jobA, ledger, { before: eventLogOlder(log) as string }));
    expect(log.following).toBe(false);
    const list = eventLogEntries(log);
    expect(list.length).toBeLessThanOrEqual(EVENT_LOG_KEEP);
    expect(seqs(list)).toEqual(range(list[0].seq, list[0].seq + list.length - 1));
    // 따라가기를 멈춘 동안은 새 줄을 붙이지 않는다
    expect(appendNewerEvents(log, page(jobA, ledger, { after: fakeCursor(1) }))).toBe(log);
  });

  it("흐름이 아직 없는 점검은 빈 기록으로 시작한다(읽기 실패와 다르다)", () => {
    const log = startEventLog(jobA.id, null);
    expect(log.started).toBe(true);
    expect(eventLogEntries(log)).toEqual([]);
    expect(log.newer).toBeNull();
  });
});

describe("점검별 사건 이력 훅", () => {
  const serve = (ledgers: Record<string, FakeLedger>) =>
    vi.mocked(events.readWorkflowEvents).mockImplementation(async (job, q) => {
      const l = ledgers[job.id];
      return l ? serveLedger(job, l, q) : null;
    });
  const mount = (job: typeof jobA | null, flow: WorkflowSnapshot | null) =>
    renderHook(({ job, flow }) => useWorkflowEventLog(job, flow), { initialProps: { job, flow } });

  it("미리보기가 비어도(크기 상한) 원장의 줄을 다 읽는다: 최근 쪽 → 흐름 상태가 바뀌면 새 줄 → 이전 기록 더 보기(S1 · S2 · S8)", async () => {
    const a: FakeLedger = { entries: ledgerEntries(visits(1, 150)) };
    serve({ [jobA.id]: a });
    const view = mount(jobA, flowOf(jobA, 10, 150));
    await waitFor(() => expect(view.result.current.entries).toHaveLength(100));
    expect(seqs(view.result.current.entries)).toEqual(range(51, 150));
    expect(view.result.current.log.total).toBe(150);
    // 서버에 새 사건 40개가 쌓였고 흐름 상태 판이 바뀌었다: after 로 새 줄만
    a.entries = ledgerEntries(visits(1, 190));
    view.rerender({ job: jobA, flow: flowOf(jobA, 11, 190) });
    await waitFor(() => expect(view.result.current.entries.at(-1)?.seq).toBe(190));
    const afterCalls = vi.mocked(events.readWorkflowEvents).mock.calls.filter(([, q]) => q.after);
    expect(afterCalls.length).toBeGreaterThan(0);
    act(() => view.result.current.loadOlder());
    await waitFor(() => expect(view.result.current.entries).toHaveLength(190));
    expect(seqs(view.result.current.entries)).toEqual(range(1, 190));
    expect(eventLogOlder(view.result.current.log)).toBeNull();
  });

  it("새로고침(다시 마운트)해도 같은 줄을 서버에서 다시 읽는다(S4 · S5)", async () => {
    const a: FakeLedger = { entries: ledgerEntries(visits(1, 30)) };
    serve({ [jobA.id]: a });
    const first = mount(jobA, flowOf(jobA, 3, 30));
    await waitFor(() => expect(first.result.current.entries).toHaveLength(30));
    first.unmount();
    const again = mount(jobA, flowOf(jobA, 3, 30));
    await waitFor(() => expect(again.result.current.entries).toHaveLength(30));
    expect(again.result.current.entries).toEqual(first.result.current.entries);
  });

  it("점검이 바뀌면 앞 점검 요청을 끊고, 늦게 온 앞 점검 응답 · 남아 있는 앞 점검 흐름으로 새 점검에 줄을 붙이지 않는다(S6)", async () => {
    const a: FakeLedger = { entries: ledgerEntries(visits(1, 5)) };
    const b: FakeLedger = { entries: ledgerEntries(visits(101, 103)) };
    let releaseA: (() => void) | null = null;
    let signalA: AbortSignal | undefined;
    vi.mocked(events.readWorkflowEvents).mockImplementation(async (job, q, signal) => {
      if (job.id === jobA.id) {
        signalA = signal;
        await new Promise<void>((resolve) => {
          releaseA = resolve;
        });
        return serveLedger(job, a, q);
      }
      return serveLedger(job, b, q);
    });
    const view = mount(jobA, flowOf(jobA, 5, 5));
    await waitFor(() => expect(releaseA).not.toBeNull());
    // 새 점검의 job만 먼저 바뀌고 앞 점검 flow가 남아 있다
    view.rerender({ job: jobB, flow: flowOf(jobA, 6, 6) });
    expect(signalA?.aborted).toBe(true);
    await waitFor(() => expect(view.result.current.log.started).toBe(true));
    expect(seqs(view.result.current.entries)).toEqual([1, 2, 3]);
    expect(view.result.current.entries[0].path).toBe("/p101");
    await act(async () => {
      (releaseA as unknown as () => void)();
      await Promise.resolve();
    });
    expect(view.result.current.entries.map((e) => e.path)).toEqual(["/p101", "/p102", "/p103"]);
    // 앞 점검 flow(판 6)로는 새 점검의 after 조회를 하지 않는다
    const bCalls = vi.mocked(events.readWorkflowEvents).mock.calls.filter(([job]) => job.id === jobB.id);
    expect(bCalls.every(([, q]) => !q.after)).toBe(true);
    // 새 점검 flow 가 오면 그때부터 새 점검 줄만
    b.entries = ledgerEntries(visits(101, 104), { from: 1 });
    view.rerender({ job: jobB, flow: flowOf(jobB, 2, 4) });
    await waitFor(() => expect(view.result.current.entries).toHaveLength(4));
    expect(view.result.current.entries.map((e) => e.path)).toEqual(["/p101", "/p102", "/p103", "/p104"]);
  });

  it("커서를 서버가 받지 않으면 최근 쪽부터 다시 읽고, 너무 밀렸으면 사이 줄을 다 들지 않고 최근 쪽부터", async () => {
    const a: FakeLedger = { entries: ledgerEntries(visits(1, 10)) };
    serve({ [jobA.id]: a });
    const view = mount(jobA, flowOf(jobA, 1, 10));
    await waitFor(() => expect(view.result.current.entries).toHaveLength(10));
    vi.mocked(events.readWorkflowEvents).mockImplementationOnce(async () => {
      throw new ApiError(409, "workflow_events_cursor_mismatch");
    });
    a.entries = ledgerEntries(visits(1, 12));
    view.rerender({ job: jobA, flow: flowOf(jobA, 2, 12) });
    await waitFor(() => expect(view.result.current.entries.at(-1)?.seq).toBe(12));
    expect(view.result.current.error).toBeNull();
    const calls = vi.mocked(events.readWorkflowEvents).mock.calls;
    expect(calls.at(-1)?.[1]).toEqual({});
    // 따라잡을 쪽 수(EVENT_CATCHUP_PAGES)보다 많이 밀렸다
    const far = 12 + (EVENT_CATCHUP_PAGES + 2) * 100;
    a.entries = ledgerEntries(visits(1, far));
    view.rerender({ job: jobA, flow: flowOf(jobA, 3, far) });
    await waitFor(() => expect(view.result.current.entries.at(-1)?.seq).toBe(far));
    expect(view.result.current.entries.length).toBeLessThanOrEqual(EVENT_LOG_KEEP);
    expect(view.result.current.log.following).toBe(true);
  });

  it("읽기 실패는 기록 없음과 다르다: 처음 실패는 시작 전 · 오류, 다시 읽기로 회복, 흐름 없는 점검은 빈 기록", async () => {
    serve({});
    vi.mocked(events.readWorkflowEvents).mockRejectedValueOnce(new ApiError(503, "workflow_unavailable"));
    const view = mount(jobA, null);
    await waitFor(() => expect(view.result.current.error).toBeInstanceOf(ApiError));
    expect(view.result.current.log.started).toBe(false);
    act(() => view.result.current.reload());
    await waitFor(() => expect(view.result.current.log.started).toBe(true));
    expect(view.result.current.error).toBeNull();
    expect(view.result.current.entries).toEqual([]);
  });

  it("새 줄을 기다리는 사이 이전 기록이 앞에 붙어도 둘 다 남는다(겹친 조회가 서로 덮지 않음)", async () => {
    const a: FakeLedger = { entries: ledgerEntries(visits(1, 150)) };
    let releaseAfter: (() => void) | null = null;
    vi.mocked(events.readWorkflowEvents).mockImplementation(async (job, q) => {
      if (q.after) {
        await new Promise<void>((resolve) => {
          releaseAfter = resolve;
        });
      }
      return serveLedger(job, a, q);
    });
    const view = mount(jobA, flowOf(jobA, 1, 150));
    await waitFor(() => expect(view.result.current.entries).toHaveLength(100));
    // 첫 쪽 뒤 따라잡기(after)가 끝날 때까지
    await waitFor(() => expect(releaseAfter).not.toBeNull());
    await act(async () => {
      (releaseAfter as unknown as () => void)();
      await Promise.resolve();
    });
    releaseAfter = null;
    a.entries = ledgerEntries(visits(1, 160));
    view.rerender({ job: jobA, flow: flowOf(jobA, 2, 160) });
    await waitFor(() => expect(releaseAfter).not.toBeNull());
    act(() => view.result.current.loadOlder());
    await waitFor(() => expect(view.result.current.entries).toHaveLength(150));
    await act(async () => {
      (releaseAfter as unknown as () => void)();
      await Promise.resolve();
    });
    await waitFor(() => expect(view.result.current.entries).toHaveLength(160));
    expect(seqs(view.result.current.entries)).toEqual(range(1, 160));
  });

  it("첫 쪽 읽기가 실패해도 흐름 상태가 바뀌면 최근 쪽부터 다시 읽는다", async () => {
    serve({ [jobA.id]: { entries: ledgerEntries(visits(1, 3)) } });
    vi.mocked(events.readWorkflowEvents).mockRejectedValueOnce(new ApiError(503, "workflow_unavailable"));
    const view = mount(jobA, flowOf(jobA, 1, 3));
    await waitFor(() => expect(view.result.current.error).toBeInstanceOf(ApiError));
    expect(view.result.current.log.started).toBe(false);
    view.rerender({ job: jobA, flow: flowOf(jobA, 2, 3) });
    await waitFor(() => expect(view.result.current.entries).toHaveLength(3));
    expect(view.result.current.error).toBeNull();
  });

  it("새 줄 읽기만 실패했으면 다시 읽기는 새 줄만 다시 받고, 읽어 둔 이전 쪽은 그대로 둔다", async () => {
    const a: FakeLedger = { entries: ledgerEntries(visits(1, 150)) };
    serve({ [jobA.id]: a });
    const view = mount(jobA, flowOf(jobA, 1, 150));
    await waitFor(() => expect(view.result.current.entries).toHaveLength(100));
    act(() => view.result.current.loadOlder());
    await waitFor(() => expect(view.result.current.entries).toHaveLength(150));
    vi.mocked(events.readWorkflowEvents).mockRejectedValueOnce(new ApiError(503, "workflow_unavailable"));
    a.entries = ledgerEntries(visits(1, 155));
    view.rerender({ job: jobA, flow: flowOf(jobA, 2, 155) });
    await waitFor(() => expect(view.result.current.error).toBeInstanceOf(ApiError));
    expect(view.result.current.entries).toHaveLength(150);
    act(() => view.result.current.retry());
    await waitFor(() => expect(view.result.current.entries).toHaveLength(155));
    expect(seqs(view.result.current.entries)).toEqual(range(1, 155));
    expect(view.result.current.error).toBeNull();
  });

  it("흐름이 없는 점검(진단 모드 없음 · 작업 없음)은 읽지 않는다", async () => {
    serve({ [jobA.id]: { entries: [] } });
    mount({ ...jobA, input: { ...jobA.input, workflow_mode: undefined } } as unknown as typeof jobA, null);
    mount({ ...jobA, task_id: undefined } as unknown as typeof jobA, null);
    await act(async () => {
      await Promise.resolve();
    });
    expect(events.readWorkflowEvents).not.toHaveBeenCalled();
  });
});
