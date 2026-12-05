// 지금 점검의 흐름 사건 이력을 쪽 단위로 들고 있는 훅(workflowEvents.ts 의 서버 원장 읽기 위). 처음엔 최근 쪽, 흐름 상태가
// 바뀌면 after 커서로 새 줄만, '이전 기록 더 보기'는 before 커서로. 커서는 서버가 준 것만 쓴다.

import { useCallback, useEffect, useMemo, useRef, useState } from "react";

import type { URLDiagnosisJob } from "@/lib/diagnosis/diagnosis-url";

import type { WorkflowSnapshot } from "./workflow";
import {
  appendNewerEvents,
  EVENT_CATCHUP_PAGES,
  type EventLog,
  emptyEventLog,
  eventLogEntries,
  eventLogOlder,
  isEventCursorError,
  prependOlderEvents,
  readWorkflowEvents,
  startEventLog,
  type WorkflowEventQuery,
  type WorkflowLogEntry,
} from "./workflowEvents";

export type WorkflowEventLog = {
  entries: readonly WorkflowLogEntry[];
  log: EventLog;
  /** 최근 쪽 · 새 줄 읽기 실패(보이는 줄은 마지막으로 읽은 것까지) */
  error: unknown;
  /** 이전 기록 읽기 실패 */
  olderError: unknown;
  olderBusy: boolean;
  loadOlder: () => void;
  /** 최근 쪽부터 다시 읽는다(따라가기 다시 켬) */
  reload: () => void;
  /** 읽기 실패 뒤 다시 읽기: 받아 둔 줄이 있으면 새 줄만 다시 받고(읽어 둔 이전 쪽 유지), 없으면 최근 쪽부터 */
  retry: () => void;
};

/**
 * 지금 점검의 흐름 사건 이력. 점검이 바뀌면 앞 점검의 요청을 끊고 최근 쪽부터 읽는다. 흐름 상태(revision · log_seq)가
 * 바뀔 때마다 after 커서로 새 줄만 받는다 — 앞 점검의 흐름이 잠시 남아 있어도(job_id 가 다름) 그 신호로 읽지 않는다.
 * 늦게 온 앞 점검 응답은 세대 번호로 버린다.
 */
export function useWorkflowEventLog(job: URLDiagnosisJob | null, flow: WorkflowSnapshot | null): WorkflowEventLog {
  const target = job?.input.workflow_mode && job.task_id ? { id: job.id, task_id: job.task_id } : null;
  const jobID = target?.id ?? "";
  const taskID = target?.task_id ?? "";
  const key = target ? `${jobID}\u0000${taskID}` : "";
  const tick = flow && target && flow.job_id === jobID ? `${flow.revision}:${flow.log_seq ?? 0}` : "";
  const [view, setView] = useState<{ log: EventLog; error: unknown; olderError: unknown; olderBusy: boolean }>(() => ({
    log: emptyEventLog(jobID),
    error: null,
    olderError: null,
    olderBusy: false,
  }));
  const [round, setRound] = useState(0);
  const live = useRef({
    gen: 0,
    log: emptyEventLog(jobID),
    target: target as { id: string; task_id: string } | null,
    ctrls: new Set<AbortController>(),
    firstBusy: false,
    tailBusy: false,
    tailAgain: false,
    olderBusy: false,
  });

  const read = useCallback(async (gen: number, query: WorkflowEventQuery) => {
    const l = live.current;
    const c = new AbortController();
    l.ctrls.add(c);
    try {
      const page = await readWorkflowEvents(l.target as { id: string; task_id: string }, query, c.signal);
      return gen === l.gen ? { page } : null;
    } catch (error) {
      if (gen !== l.gen || c.signal.aborted) return null;
      return { error };
    } finally {
      l.ctrls.delete(c);
    }
  }, []);
  const commit = useCallback((gen: number, next: Partial<typeof view>) => {
    const l = live.current;
    if (gen !== l.gen) return;
    if (next.log) l.log = next.log;
    setView((cur) => ({ ...cur, ...next }));
  }, []);

  const tail = useCallback(async () => {
    const l = live.current;
    const gen = l.gen;
    if (!l.target) return;
    // 첫 쪽을 읽는 중이면 끝난 뒤 이어서. 첫 쪽 읽기가 실패했으면(started=false · newer 없음) 아래가 최근 쪽부터 다시 읽는다
    if (l.tailBusy || l.firstBusy) {
      l.tailAgain = true;
      return;
    }
    if (!l.log.following) return;
    l.tailBusy = true;
    l.tailAgain = false;
    try {
      for (let i = 0; i < EVENT_CATCHUP_PAGES; i++) {
        const after = live.current.log.newer;
        const got = await read(gen, after ? { after } : {});
        if (!got) return;
        if ("error" in got) {
          if (isEventCursorError(got.error)) setRound((r) => r + 1);
          else commit(gen, { error: got.error });
          return;
        }
        // 기다리는 사이 이전 기록이 앞에 붙었을 수 있어 지금 상태 위에 붙인다(after 커서는 앞에 붙여도 그대로다)
        const cur = live.current.log;
        const next = after && got.page ? appendNewerEvents(cur, got.page) : startEventLog(cur.job, got.page);
        commit(gen, { log: next, error: null });
        if (!got.page?.has_newer || !next.following) return;
      }
      // 너무 밀렸다: 사이 줄을 다 들고 있지 않고 최근 쪽부터 다시 읽는다(놓은 줄은 '이전 기록 더 보기'로)
      setRound((r) => r + 1);
    } finally {
      if (gen === live.current.gen) {
        live.current.tailBusy = false;
        if (live.current.tailAgain) void tailRef.current();
      }
    }
  }, [read, commit]);
  const tailRef = useRef(tail);
  tailRef.current = tail;

  // 점검이 바뀌거나 다시 읽기: 앞 요청을 끊고 최근 쪽부터
  // biome-ignore lint/correctness/useExhaustiveDependencies: target 은 key 로 대신한다(같은 점검이면 다시 읽지 않음)
  useEffect(() => {
    const l = live.current;
    for (const c of l.ctrls) c.abort();
    l.ctrls.clear();
    const gen = ++l.gen;
    l.target = target;
    l.log = emptyEventLog(jobID);
    l.tailBusy = false;
    l.tailAgain = false;
    l.olderBusy = false;
    l.firstBusy = !!target;
    setView({ log: l.log, error: null, olderError: null, olderBusy: false });
    if (!target) return;
    void (async () => {
      const got = await read(gen, {});
      if (gen === live.current.gen) live.current.firstBusy = false;
      if (!got) return;
      if ("error" in got) {
        // 바로 다시 묻지 않는다: 다음 흐름 상태 변화나 '다시 읽기' 때 최근 쪽부터 읽는다
        if (gen === live.current.gen) live.current.tailAgain = false;
        commit(gen, { error: got.error });
        return;
      }
      commit(gen, { log: startEventLog(jobID, got.page), error: null });
      if (gen === live.current.gen && live.current.tailAgain) void tailRef.current();
    })();
    return () => {
      for (const c of l.ctrls) c.abort();
      l.ctrls.clear();
      l.gen++;
    };
  }, [key, round]);

  // 지금 점검의 흐름 상태가 바뀌면 새 줄을 받는다(앞 점검의 흐름 상태로는 읽지 않음 — tick 이 빈 값)
  useEffect(() => {
    if (tick) void tailRef.current();
  }, [tick]);

  const loadOlder = useCallback(() => {
    const l = live.current;
    const gen = l.gen;
    const before = eventLogOlder(l.log);
    if (!before || l.olderBusy) return;
    l.olderBusy = true;
    setView((cur) => ({ ...cur, olderBusy: true, olderError: null }));
    void (async () => {
      const got = await read(gen, { before });
      if (gen === live.current.gen) live.current.olderBusy = false;
      if (!got) return;
      if ("error" in got) {
        if (isEventCursorError(got.error)) setRound((r) => r + 1);
        else commit(gen, { olderError: got.error, olderBusy: false });
        return;
      }
      if (!got.page) return commit(gen, { olderBusy: false });
      commit(gen, { log: prependOlderEvents(live.current.log, got.page), olderBusy: false, olderError: null });
    })();
  }, [read, commit]);
  const reload = useCallback(() => setRound((r) => r + 1), []);
  const retry = useCallback(() => {
    const l = live.current;
    if (!l.log.started || !l.log.following) {
      setRound((r) => r + 1);
      return;
    }
    void tailRef.current();
  }, []);

  // 다른 점검의 기록은 그리지 않는다(점검이 막 바뀐 그림 한 번 사이)
  const same = view.log.job === jobID;
  const log = useMemo(() => (same ? view.log : emptyEventLog(jobID)), [same, view.log, jobID]);
  const entries = useMemo(() => eventLogEntries(log), [log]);
  return {
    entries,
    log,
    error: same ? view.error : null,
    olderError: same ? view.olderError : null,
    olderBusy: same && view.olderBusy,
    loadOlder,
    reload,
    retry,
  };
}
