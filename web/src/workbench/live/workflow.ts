import { ApiError, apiFetch } from "@/lib/diagnosis/api";
import {
  MAX_WORKFLOW_ENDPOINTS,
  parseWorkflowLimits,
  type URLDiagnosisJob,
  type WorkflowLimits,
  type WorkflowMode,
} from "@/lib/diagnosis/diagnosis-url";

import { validAttemptId, validCallRef } from "./e2Requests";
export const FLOW_VERSION = "abc2lab.workbench-flow/v1";
/**
 * 서버가 주는 계획(plan) 목록 상한 (diagnosisflow postgres.go Display: intent 를 ORDER BY id LIMIT 20).
 * 이만큼 꽉 차서 오면 전체 계획이 아니라 앞부분만 받은 것일 수 있다.
 */
export const MAX_FLOW_PLAN = 20;
export type WorkflowEndpoint = {
  id: string;
  method: string;
  path: string;
  kind: string;
  source: string;
  from: string;
  in_scope: boolean;
  change: "possible" | "attested_read" | "blocked";
  visited: boolean;
  status?: number;
  selected: boolean;
  duplicates: number;
  observation_error?: string;
  call_ref?: string;
  request?: string;
  response?: string;
};
export type WorkflowSnapshot = {
  format: typeof FLOW_VERSION;
  job_id: string;
  task_id: string;
  run_ref: string;
  source_digest: string;
  revision: number;
  mode: WorkflowMode;
  stage: "crawling" | "awaiting_selection" | "diagnosing" | "completed" | "stopped" | "failed" | "unknown";
  paused: boolean;
  initial_completed: boolean;
  deep_runs: number;
  deep_closed: number;
  reversible_writes: boolean;
  current_path?: string;
  failure?: string;
  detail_truncated?: boolean;
  limits: WorkflowLimits;
  counts: {
    found: number;
    visited: number;
    queued: number;
    sent: number;
    attempted: number;
    unknown: number;
    blocked: number;
    held?: number;
    omitted?: number;
    invalid_paths?: number;
  };
  endpoints: WorkflowEndpoint[];
  /**
   * 최근 사건 미리보기(최근 32줄, 응답 크기 상한 때 가장 먼저 줄어든다). 탐색 기록 화면은 이것을 쓰지 않고 사건 이력 API 를 읽는다.
   * 대상에 요청을 보낸 줄(E② request_written)에만 call_ref · attempt_id 가 붙는다(계약 workbench-engine-workflow, 11/25).
   * 이 둘로 요청 상세를 연다. 탐색 단계 줄 · 보내지 않은 시도에는 없다
   */
  events: {
    at: string;
    kind: string;
    method?: string;
    path?: string;
    status?: number;
    call_ref?: string;
    attempt_id?: string;
    /** 사건 원장의 회차 안 순번(원장 없이 도는 회차에는 없다). 전체 기록은 사건 이력 API(workflowEvents.ts) */
    seq?: number;
  }[];
  /** 마지막으로 매긴 원장 순번. 압축과 상관없이 남아 화면이 새 사건이 있는지 안다. 0 · 없음이면 원장 없이 도는 회차 */
  log_seq?: number;
  commands: { key: string; operation: string; revision: number }[];
  plan?: { id: number; state: string; title: string }[];
  activity?: { id: number; at: string; worker: string; kind: string; summary: string }[];
  updated_at: string;
};
const obj = (v: unknown): v is Record<string, unknown> => !!v && typeof v === "object" && !Array.isArray(v);
const ref = (v: unknown): v is string => typeof v === "string" && /^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,127}$/.test(v);
const num = (v: unknown): v is number => Number.isSafeInteger(v) && Number(v) >= 0;
const text = (v: unknown, max = 4096): v is string => typeof v === "string" && v.length <= max && !v.includes("\0");
function invalid(): never {
  throw new ApiError(422, "invalid_workflow_contract");
}
export function parseWorkflow(value: unknown, job: URLDiagnosisJob): WorkflowSnapshot {
  if (!obj(value) || !obj(value.workflow)) return invalid();
  const s = value.workflow;
  if (
    s.format !== FLOW_VERSION ||
    s.job_id !== job.id ||
    s.task_id !== job.task_id ||
    s.source_digest !== job.source_digest ||
    s.mode !== job.input.workflow_mode ||
    s.run_ref !== `run-${job.id}` ||
    !num(s.revision) ||
    s.revision < 1 ||
    !text(s.updated_at) ||
    Number.isNaN(Date.parse(s.updated_at)) ||
    !["crawling", "awaiting_selection", "diagnosing", "completed", "stopped", "failed", "unknown"].includes(
      String(s.stage),
    ) ||
    !num(s.deep_runs) ||
    !num(s.deep_closed) ||
    s.deep_closed > s.deep_runs ||
    typeof s.paused !== "boolean" ||
    typeof s.initial_completed !== "boolean" ||
    typeof s.reversible_writes !== "boolean" ||
    !obj(s.counts)
  )
    return invalid();
  if (
    (s.failure !== undefined && !text(s.failure, 64)) ||
    (s.detail_truncated !== undefined && typeof s.detail_truncated !== "boolean") ||
    (s.log_seq !== undefined && !num(s.log_seq))
  )
    return invalid();
  parseWorkflowLimits(s.limits);
  for (const k of ["omitted", "invalid_paths"]) if (s.counts[k] !== undefined && !num(s.counts[k])) return invalid();
  if (s.current_path !== undefined && !text(s.current_path, 512)) return invalid();
  for (const k of ["found", "visited", "queued", "sent", "attempted", "unknown", "blocked"]) {
    if (!num(s.counts[k])) return invalid();
  }
  if (
    !Array.isArray(s.endpoints) ||
    s.endpoints.length > MAX_WORKFLOW_ENDPOINTS ||
    !Array.isArray(s.events) ||
    s.events.length > 32 ||
    !Array.isArray(s.commands) ||
    s.commands.length > 32
  )
    return invalid();
  const ids = new Set();
  for (const e of s.endpoints) {
    if (
      !obj(e) ||
      !ref(e.id) ||
      ids.has(e.id) ||
      !text(e.path, 512) ||
      !e.path.startsWith("/") ||
      !text(e.from, 512) ||
      !text(e.kind, 32) ||
      !text(e.source, 32) ||
      !["GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS", "UNKNOWN"].includes(String(e.method)) ||
      !["possible", "attested_read", "blocked"].includes(String(e.change)) ||
      typeof e.in_scope !== "boolean" ||
      typeof e.visited !== "boolean" ||
      typeof e.selected !== "boolean" ||
      !num(e.duplicates) ||
      (e.status !== undefined && (!num(e.status) || e.status > 599)) ||
      (e.observation_error !== undefined && !text(e.observation_error, 64)) ||
      (e.request !== undefined && !text(e.request, 1024)) ||
      (e.response !== undefined && !text(e.response, 1024))
    )
      return invalid();
    ids.add(e.id);
  }
  for (const event of s.events) {
    if (
      !obj(event) ||
      !text(event.kind, 64) ||
      !text(event.at, 64) ||
      Number.isNaN(Date.parse(event.at)) ||
      (event.path !== undefined && !text(event.path, 512)) ||
      (event.seq !== undefined && (!num(event.seq) || event.seq < 1)) ||
      // 요청 상세 식별자는 둘이 같이, 서버 형식대로만(하나만 오거나 모양이 틀리면 다른 요청을 열 수 있어 받지 않는다)
      ((event.call_ref !== undefined || event.attempt_id !== undefined) &&
        !(validCallRef(event.call_ref) && validAttemptId(event.attempt_id)))
    )
      return invalid();
  }
  for (const c of s.commands) {
    if (
      !obj(c) ||
      !ref(c.key) ||
      !num(c.revision) ||
      !num(s.revision) ||
      c.revision > s.revision ||
      !["selection", "pause", "resume"].includes(String(c.operation))
    )
      return invalid();
  }
  if (s.plan !== undefined) {
    if (
      !Array.isArray(s.plan) ||
      s.plan.length > MAX_FLOW_PLAN ||
      s.plan.some((p) => !obj(p) || !num(p.id) || !text(p.title) || !text(p.state, 64))
    )
      return invalid();
  }
  if (s.activity !== undefined) {
    if (
      !Array.isArray(s.activity) ||
      s.activity.length > 20 ||
      s.activity.some(
        (a) =>
          !obj(a) || !num(a.id) || !text(a.summary) || !text(a.worker, 256) || !text(a.kind, 256) || !text(a.at, 64),
      )
    )
      return invalid();
  }
  return s as WorkflowSnapshot;
}
export async function readWorkflow(job: URLDiagnosisJob): Promise<WorkflowSnapshot | null> {
  try {
    return parseWorkflow(
      await apiFetch<unknown>(`/api/product/workflows/${encodeURIComponent(job.id)}`, { cache: "no-store" }, false),
      job,
    );
  } catch (error) {
    if (error instanceof ApiError && error.status === 409 && error.message === "workflow_not_started") return null;
    throw error;
  }
}
export async function commandWorkflow(
  job: URLDiagnosisJob,
  current: WorkflowSnapshot,
  operation: "selection" | "pause" | "resume",
  key: string,
  ids: string[],
): Promise<WorkflowSnapshot> {
  return parseWorkflow(
    await apiFetch<unknown>(
      `/api/product/workflows/${encodeURIComponent(job.id)}/${operation}`,
      {
        method: "POST",
        headers: { "Idempotency-Key": key },
        body: JSON.stringify({
          version: FLOW_VERSION,
          expected_revision: current.revision,
          ...(operation === "selection" ? { selected_ids: ids } : {}),
        }),
      },
      false,
    ),
    job,
  );
}
export const flowStageText: Record<WorkflowSnapshot["stage"], string> = {
  crawling: "자산 탐색 중",
  awaiting_selection: "탐색 완료 · 범위 확인 대기",
  diagnosing: "심화 진단 중",
  completed: "점검 완료",
  stopped: "중지됨",
  failed: "실행 실패",
  unknown: "결과 불명",
};
