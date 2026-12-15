// 프로그램 이행점검(자동 재현, 계약 docs/contracts/remediation-followup-runtime.md · remediation-followup-program.md, 백엔드 v1).
// 저장한 조치 중 E③ 확정 항목을 별도 후속 실행으로 다시 보내 고쳐졌는지 프로그램이 판정한다. 담당자가 뒤 회차 관찰로 판정하는
// 이행점검(remediationFollowup.ts)과 실행 목적이 달라 처리 상태 · 결과를 섞지 않는다(팀 결정 3B, 2026-12-02).
// 화면은 서버가 준 처리 상태 · 결과만 보이고 판정을 지어내지 않는다. 계획 자체는 송신 권한이 아니고, 승인해야 실행이 열린다.

import { ApiError, apiFetch } from "@/lib/diagnosis/api";

export const PROGRAM_STATES = [
  "requested",
  "planned",
  "awaiting_approval",
  "approved",
  "rejected",
  "running",
  "completed",
  "failed",
  "cancelled",
  "expired",
] as const;
export type ProgramState = (typeof PROGRAM_STATES)[number];
/** 끝난 처리 상태(서버가 이 뒤 사건을 받지 않는다) */
export const PROGRAM_ENDED: ReadonlySet<ProgramState> = new Set([
  "rejected",
  "completed",
  "failed",
  "cancelled",
  "expired",
]);
export const PROGRAM_OUTCOMES = ["fixed", "reproduced", "inconclusive"] as const;
export type ProgramOutcome = (typeof PROGRAM_OUTCOMES)[number];

/** 한 요청에 넣을 수 있는 조치 수(계약: 회차당 최대 8항목) */
export const MAX_PROGRAM_ITEMS = 8;
/** 목록 상한: 서버 목록 조회 상한(LIMIT 1025)과 같다. 그보다 길면 계약 밖이다 */
const MAX_PROGRAM_REQUESTS = 1025;

/** 프로그램 재현 입력이 될 수 있는 항목: 원래 회차 제품 확정 · 사용자가 고른 후속 검토가 확정한 후보(계약 §제품 API) */
export const PROGRAM_ENTRY = /^(product-verdict|candidate)-[1-9][0-9]{0,18}$/;
const KEY = /^[A-Za-z0-9][A-Za-z0-9._-]{7,127}$/;
const DIGEST = /^[0-9a-f]{64}$/;
const CODE = /^[a-z][a-z0-9_]{0,127}$/;
const TASK = /^[1-9][0-9]*$/;

export type ProgramSelection = { record_id: number; entry_id: string; original_digest: string };
export type ProgramEvent = { step: number; state: ProgramState; reason: string; at: string; execution_task?: number };
export type ProgramPlan = { plan_digest: string; max_requests: number; request_timeout_ms: number; expires_at: string };
export type ProgramResult = { position: number; outcome: ProgramOutcome; reason: string; completed_at: string };
export type ProgramRequest = {
  id: number;
  source_task: string;
  request_key: string;
  requested_at: string;
  items: ProgramSelection[];
  latest: ProgramEvent;
  events?: ProgramEvent[];
  plan?: ProgramPlan;
  results: ProgramResult[];
};

function invalid(): never {
  throw new ApiError(422, "invalid_contract");
}
const obj = (v: unknown): Record<string, unknown> =>
  v && typeof v === "object" && !Array.isArray(v) ? (v as Record<string, unknown>) : invalid();
const str = (v: unknown, re: RegExp): string => (typeof v === "string" && re.test(v) ? v : invalid());
const pos = (v: unknown, max = Number.MAX_SAFE_INTEGER): number =>
  typeof v === "number" && Number.isSafeInteger(v) && v > 0 && v <= max ? v : invalid();
const instant = (v: unknown): string =>
  typeof v === "string" && v.length <= 64 && !Number.isNaN(Date.parse(v)) ? v : invalid();
const oneOf = <T extends string>(v: unknown, all: readonly T[]): T =>
  typeof v === "string" && (all as readonly string[]).includes(v) ? (v as T) : invalid();

function parseEvent(v: unknown): ProgramEvent {
  const o = obj(v);
  const ev: ProgramEvent = {
    step: pos(o.step),
    state: oneOf(o.state, PROGRAM_STATES),
    reason: str(o.reason, CODE),
    at: instant(o.at),
  };
  if (o.execution_task !== undefined) ev.execution_task = pos(o.execution_task);
  return ev;
}

function parsePlan(v: unknown): ProgramPlan {
  const o = obj(v);
  return {
    plan_digest: str(o.plan_digest, DIGEST),
    max_requests: pos(o.max_requests),
    request_timeout_ms: pos(o.request_timeout_ms),
    expires_at: instant(o.expires_at),
  };
}

/**
 * 요청 하나. 다른 작업의 요청 · 모르는 상태 · 모르는 결과는 받지 않는다(일부만 그리지 않는다).
 * 서버는 마지막 사건 · 계획 · 결과를 따로 읽으므로 그 사이 바뀐 조합(실행 중인데 결과가 보임 등)은 거부하지 않고,
 * 화면이 끝난 요청의 결과만 보이고 계획이 없으면 승인 단추를 막는다.
 */
export function parseProgramRequest(v: unknown, task: string): ProgramRequest {
  const o = obj(v);
  if (String(pos(o.source_task)) !== task) invalid();
  if (!Array.isArray(o.items) || o.items.length === 0 || o.items.length > MAX_PROGRAM_ITEMS) invalid();
  const items = o.items.map((x) => {
    const i = obj(x);
    return {
      record_id: pos(i.record_id),
      entry_id: str(i.entry_id, PROGRAM_ENTRY),
      original_digest: str(i.original_digest, DIGEST),
    };
  });
  if (new Set(items.map((i) => i.record_id)).size !== items.length) invalid();
  const latest = parseEvent(o.latest);
  if (o.events !== undefined && !Array.isArray(o.events)) invalid();
  const events = Array.isArray(o.events) ? o.events.map(parseEvent) : undefined;
  const plan = o.plan === undefined || o.plan === null ? undefined : parsePlan(o.plan);
  const raw = o.results ?? [];
  if (!Array.isArray(raw) || raw.length > items.length) invalid();
  const results = raw.map((x) => {
    const r = obj(x);
    return {
      position: pos(r.position, items.length),
      outcome: oneOf(r.outcome, PROGRAM_OUTCOMES),
      reason: str(r.reason, CODE),
      completed_at: instant(r.completed_at),
    };
  });
  if (new Set(results.map((r) => r.position)).size !== results.length) invalid();
  return {
    id: pos(o.id),
    source_task: task,
    request_key: str(o.request_key, KEY),
    requested_at: instant(o.requested_at),
    items,
    latest,
    ...(events ? { events } : {}),
    ...(plan ? { plan } : {}),
    results,
  };
}

/** 작업 하나의 요청 목록(최신순). 서버의 빈 Go 슬라이스(null)는 빈 목록이다 */
export function parseProgramRequests(v: unknown, task: string): ProgramRequest[] {
  const list = v ?? [];
  if (!Array.isArray(list) || list.length > MAX_PROGRAM_REQUESTS) invalid();
  return list.map((x) => parseProgramRequest(x, task));
}

const base = (task: string) => {
  if (!TASK.test(task)) invalid();
  return `/api/product/tasks/${task}/remediation-followups`;
};
const keyPath = (task: string, key: string, action: string) => `${base(task)}/${str(key, KEY)}/${action}`;
const post = (path: string, body?: unknown) =>
  apiFetch<unknown>(
    path,
    {
      method: "POST",
      cache: "no-store",
      redirect: "error",
      ...(body === undefined ? {} : { body: JSON.stringify(body) }),
    },
    false,
  );

export async function listProgramFollowups(task: string, signal?: AbortSignal): Promise<ProgramRequest[]> {
  return parseProgramRequests(
    await apiFetch<unknown>(base(task), { cache: "no-store", redirect: "error", signal }, false),
    task,
  );
}

/** 요청 접수(송신 없음). 같은 키 · 같은 선택의 재요청은 같은 요청을 돌려준다 — 다시 누를 때 같은 키를 쓴다 */
export async function createProgramFollowup(
  task: string,
  key: string,
  items: ProgramSelection[],
): Promise<ProgramRequest> {
  return parseProgramRequest(await post(base(task), { request_id: str(key, KEY), items }), task);
}

/** 원본 · 현재 조건을 대조해 계획을 세운다(송신 없음). 계획을 못 세우면 409 + 고정 사유 */
export async function planProgramFollowup(task: string, key: string): Promise<ProgramRequest> {
  return parseProgramRequest(await post(keyPath(task, key, "plan")), task);
}

/** 승인 · 거절 · 중지. 본 계획의 digest를 같이 보내 그 사이 바뀐 계획을 승인하지 않게 한다(바뀌면 409 followup_plan_changed) */
export async function decideProgramFollowup(
  task: string,
  key: string,
  action: "approve" | "reject" | "cancel",
  planDigest: string,
): Promise<ProgramRequest> {
  return parseProgramRequest(await post(keyPath(task, key, action), { plan_digest: str(planDigest, DIGEST) }), task);
}

/** 새 요청 키: 항목 · 시각 · 임의 값. 한 번 누름에 하나를 만들고 다시 시도할 때는 같은 키를 쓴다 */
export function newProgramKey(entryId: string, now = Date.now(), rand = Math.random()): string {
  const tail = Math.floor(rand * 36 ** 6)
    .toString(36)
    .padStart(6, "0");
  return `prog-${entryId}-${now.toString(36)}-${tail}`.slice(0, 128);
}

/** 이 조치의 가장 최근 요청(목록은 최신순) */
export function latestProgramFor(requests: readonly ProgramRequest[], entryId: string): ProgramRequest | null {
  return requests.find((r) => r.items.some((i) => i.entry_id === entryId)) ?? null;
}

/** 이 조치의 결과(끝난 요청에서만 — 그 조치 위치의 결과) */
export function programResultFor(r: ProgramRequest, entryId: string): ProgramResult | null {
  if (r.latest.state !== "completed") return null;
  const at = r.items.findIndex((i) => i.entry_id === entryId);
  return at < 0 ? null : (r.results.find((x) => x.position === at + 1) ?? null);
}

export const PROGRAM_STATE_TEXT: Readonly<Record<ProgramState, string>> = {
  requested: "요청함",
  planned: "계획 세우는 중",
  awaiting_approval: "승인 대기",
  approved: "승인함 / 곧 실행",
  rejected: "거절함",
  running: "실행 중",
  completed: "끝남",
  failed: "실패",
  cancelled: "중지함",
  expired: "기한 지남",
};

/**
 * 프로그램 결과 이름 — 담당자 판정과 같은 말(해결 / 미해결 / 판단보류, 사용자 12/15)에 '프로그램'을 붙여 담당자 판정과 섞어
 * 읽히지 않게 한다. 처음엔 고쳐짐 / 다시 재현됨 / 확인 못 함
 */
export const PROGRAM_OUTCOME_TEXT: Readonly<Record<ProgramOutcome, string>> = {
  fixed: "프로그램: 해결",
  reproduced: "프로그램: 미해결",
  inconclusive: "프로그램: 판단보류",
};

/** 고정 사유 · 오류 코드 → 사람이 읽는 글. 모르는 코드는 코드 그대로 보인다(뜻을 지어내지 않는다) */
const PROGRAM_REASON_TEXT: Readonly<Record<string, string>> = {
  cross_read_denied: "다른 계정으로 원래 객체를 다시 조회하니 막혔어요",
  cross_read_exposed: "다른 계정으로 원래 객체를 다시 조회하니 여전히 보여요",
  // 인증 없이 열림 확정의 이행점검(결정안 unauthenticated-owner-data-decision §3-6). 분류 이름(인증 없이 열림)에 맞춰 '로그인 없이'
  // 한 가지로 쓰고, 다른 계정 문구(cross_read_exposed · cross_response_ambiguous)와 같은 모양으로 둔다(재상 확인 12/10)
  anonymous_read_exposed: "로그인 없이 원래 객체를 다시 조회하니 여전히 보여요",
  cross_read_exposed_after_anonymous_denied: "로그인 없이는 막혔지만 다른 계정으로 다시 조회하니 여전히 보여요",
  anonymous_response_ambiguous: "로그인 없는 조회 응답으로 판단할 수 없어요",
  // 2026-12-08 결정(remediation-followup-read-based-decision): 읽기 기반(객체 조회) 확정도 자동 재현한다. 기능 비교 확정은
  // 팀 결정 6B(2026-12-02)대로 발표 뒤라 이 사유로 남는다
  original_request_unavailable:
    "원래 재현 입력이 없어요 — 표식 기반 확정과 읽기 기반(객체 조회) 확정만 자동 재현해요. 기능 비교로 확정한 항목이나 그 확정의 실행 기록이 없는 항목은 자동 재현하지 않아요.",
  // 기록은 있는데 객체 ID 글자 때문에 못 보내는 경우 — 위 '기록 없음'과 가를 수 있게 따로 말한다
  object_id_not_supported:
    "원래 객체 ID에 그대로 보낼 수 없는 글자(공백 / 한글처럼 이스케이프가 필요한 글자)가 있어 자동 재현하지 않아요. 원래 기록이 없는 경우와는 달라요.",
  original_not_read_only: "원래 요청이 조회 전용이 아니라 다시 보내지 않아요",
  class_not_supported: "이 유형은 프로그램 재현 대상이 아니에요(v1은 소유자 전용 조회 확정만)",
  account_changed: "원래 점검의 계정이 지금 등록과 달라요",
  login_method_unverified: "검증된 로그인 방법이 없어요",
  account_login_failed: "계정 로그인에 실패했어요",
  account_identity_unverified: "계정 신원을 확인하지 못했어요",
  object_missing: "원래 객체가 없어요",
  owner_read_failed: "소유자 계정 조회가 실패했어요",
  cross_response_ambiguous: "다른 계정 응답으로 판단할 수 없어요",
  protected_data_uncomparable: "보호 데이터를 비교할 수 없어요",
  // 팀 결정 8B(2026-12-02): 승인 연장 기능은 두지 않는다. 만료로 막히면 다시 등록하도록 바로 말한다
  scope_changed:
    "지금 대상 승인 / 범위가 원래 점검과 달라요(대상 승인 만료 포함). 대상 승인을 다시 등록한 뒤 새로 요청해 주세요.",
  budget_exhausted: "요청 예산을 다 썼어요",
  request_not_sent: "요청을 보내지 못했어요",
  result_unknown: "보낸 요청의 결과를 알 수 없어요(다시 보내지 않아요)",
  response_truncated: "응답이 잘려 비교하지 못했어요",
  target_error: "대상이 오류로 응답했어요",
  audit_incomplete: "감사 기록이 완전하지 않아 판정을 남기지 않았어요",
  operator_approved: "운영자가 승인함",
  operator_rejected: "운영자가 거절함",
  operator_cancelled: "운영자가 중지함",
  approval_expired: "승인 기한이 지남",
  execution_started: "실행 시작",
  execution_interrupted: "실행이 끊겨 결과를 추정하지 않고 실패로 남겼어요(자동으로 다시 보내지 않아요)",
  // 후속 실행기가 끝난 요청의 마지막 사건에 남기는 사유(product_remediation_followup_execute_linux.go)
  followup_execution_failed: "후속 실행이 실패했어요. 결과를 추정하지 않고, 보낸 요청은 다시 보내지 않아요",
  followup_execution_timeout: "후속 실행이 제한 시간 안에 끝나지 않아 멈췄어요. 보낸 요청은 다시 보내지 않아요",
  followup_execution_cancelled:
    "후속 실행이 중지됐어요. 보내는 중이던 요청은 끊겨 결과를 알 수 없고, 다시 보내지 않아요",
  followup_original_unavailable: "이 조치는 프로그램 재현 입력이 아니에요(E③ 확정 항목의 저장한 조치만 돼요)",
  // ConfirmedEntries 밖의 항목은 서버가 먼저 409 followup_original_unavailable로 거절한다.
  // 이 코드는 요청 JSON 자체가 잘못된 경우(400)의 안내다.
  invalid_followup_request: "서버가 이 조치를 프로그램 재현 요청으로 받지 않았어요(E③ 확정 항목만 돼요)",
  followup_original_changed: "원래 보고서 / 조치가 바뀌었어요. 다시 읽은 뒤 요청해 주세요",
  diagnosis_not_completed: "원래 점검이 아직 끝나지 않았어요",
  followup_request_conflict: "같은 조치의 다른 요청이 진행 중이에요",
  followup_plan_changed: "그 사이 계획이 바뀌어 승인하지 않았어요. 다시 읽은 뒤 새 계획을 확인해 주세요",
  followup_plan_expired: "계획 승인 기한이 지났어요. 새로 요청해 주세요",
  followup_decision_closed: "이미 결정이 끝난 요청이에요",
  followup_scope_denied: "이 점검의 이행점검을 할 권한이 없어요",
  followup_not_found: "이 프로그램 재현 요청을 찾지 못했어요. 다시 읽어 주세요",
  authentication_required: "로그인이 바뀌었거나 풀렸어요. 다시 로그인한 뒤 해 주세요",
  // 503: 서버 쪽 일시 장애다. 판정이 아니라 다시 시도할 일이고, 대상에 보냈다는 뜻도 아니다
  followup_storage_unavailable: "이행점검 기록을 지금 읽거나 쓸 수 없어요. 잠시 뒤 다시 해 주세요",
  followup_owner_unavailable: "점검 권한을 지금 확인할 수 없어요. 잠시 뒤 다시 해 주세요",
  followup_source_unavailable: "원래 점검 자료를 지금 읽을 수 없어요. 잠시 뒤 다시 해 주세요",
  followup_plan_unavailable:
    "계획을 지금 세울 수 없어요. 대상에 보낸 요청은 없어요. 잠시 뒤 '계획 다시 세우기'를 눌러 주세요",
  followup_approval_unavailable: "승인을 지금 기록할 수 없어요. 대상에 보낸 요청은 없어요. 잠시 뒤 다시 해 주세요",
  followup_execution_unavailable: "후속 실행기에 지금 닿지 못했어요. 처리 상태를 다시 읽어 확인해 주세요",
};

export function programReasonText(code: string): string {
  return PROGRAM_REASON_TEXT[code] ?? code;
}

/** 요청 실패를 한 줄로: 서버 고정 사유가 있으면 그 글, 아니면 HTTP 상태 */
export function programErrorText(e: unknown): string {
  if (e instanceof ApiError) {
    const code = typeof e.message === "string" && CODE.test(e.message) ? e.message : "";
    if (code && PROGRAM_REASON_TEXT[code]) return PROGRAM_REASON_TEXT[code];
    if (code === "invalid_contract") return "서버 응답 모양이 계약과 달라 보이지 않았어요";
    return `프로그램 재현 요청이 실패했어요 (HTTP ${e.status}${code ? ` / ${code}` : ""})`;
  }
  return "프로그램 재현 요청이 실패했어요";
}
