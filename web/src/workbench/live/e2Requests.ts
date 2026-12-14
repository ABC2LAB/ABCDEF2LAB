// 요청 전체 기록 · 요청 상세 (계약 docs/contracts/workbench-live-data.md §4.1, 2026-11-25).
// 서버가 검증한 E② 저널만 읽는다. 화면은 허용을 다시 판정하지 않고, 서버가 저장하지 않은 칸(헤더 · 본문)을 지어내지 않는다.
// 탐색 단계 요청은 E② 저널에 없어 여기 없다(탐색 경계를 지난 요청 · 원문 기록 없음).

import { ApiError, apiFetch } from "@/lib/diagnosis/api";
import {
  E2_LONG_PATH,
  E2_PROTECTED_PATH,
  type E2LoginRefusal,
  type E2Reason,
  e2LoginRefusal,
  REASON_LABEL,
} from "@/lib/diagnosis/e2flow";

const LIST_FORMAT = "abc2lab.e2-flow-requests/v1";
const DETAIL_FORMAT = "abc2lab.e2-flow-request/v1";
/** 전체 기록 한 쪽 줄 수(서버 기본 100 · 최대 200) */
export const E2_REQUESTS_PAGE = 100;
const MAX_PAGE_ROWS = 200;

// 식별자 형식은 서버 브리지와 같다(server/diagnosis_management_bridge.go managementLiveRef · managementLiveAttempt)
const CALL_REF = /^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$/;
const ATTEMPT_ID = /^[0-9a-f]{32}$/;
export const validCallRef = (v: unknown): v is string => typeof v === "string" && CALL_REF.test(v);
export const validAttemptId = (v: unknown): v is string => typeof v === "string" && ATTEMPT_ID.test(v);

/**
 * 요청 줄의 종류(무슨 요청인가). 모르는 종류는 코드 그대로 보인다. 쉬운 말로(사용자 12/15 — '확정 단계', '프로그램 다시 로그인'
 * 같은 말 대신): 진단 요청은 탐색 기록의 흐름 줄과 같은 이름, 확정 단계는 화면에서 쓰는 '재현 검증'
 */
export const REQUEST_KIND_TEXT: Readonly<Record<string, string>> = {
  request: "진단 요청",
  auth_prep: "로그인",
  // 세션이 끊긴 계정을 다시 로그인시킨 요청(사용자 12/15 '재로그인' — '세션 만료 후 로그인'은 길어서)
  refresh_session: "재로그인",
  confirmation: "재현 검증",
  unclassified: "기타 요청",
  // 모델 로그인 시도 기록 계약(#963, 11/26 열림): 로그인 대조 요청은 따로 보인다
  login_contrast: "대조 요청",
};
export const requestKindText = (kind: string) => REQUEST_KIND_TEXT[kind] ?? kind;

/** 전송 통제 결정(서버 판정 그대로 — 화면은 다시 판정하지 않는다) */
export const DECISION_TEXT = {
  allowed: "허용",
  denied: "거부",
  unsupported: "미지원 경로 차단",
  unknown: "결과 불명",
} as const;
export type E2Decision = keyof typeof DECISION_TEXT;

/** 경로 칸이 무엇인가: 실제 요청 경로 원문 · 이전 기록의 값을 가린 틀 · 없음 */
export type PathDetailState = "exact" | "pattern_only" | "unavailable";
const PATH_STATES: readonly PathDetailState[] = ["exact", "pattern_only", "unavailable"];

/**
 * 경로 표시 글(전수조사 11/26: 요청 상세에 경로가 어떤 모양인지 보인다). 지금 서버는 E②가 본 실제 요청 경로 원문(EscapedPath,
 * 예: /users/123)을 exact 로 주고, 이전 회차 기록은 값을 가린 틀(예: /users/{id})이라 pattern_only 다. 기록이 없거나 너무 길거나
 * 보호 값(제어 비밀 · E③ 표식)이 들어 원문을 싣지 않은 시도는 unavailable 이다(url_live_views attemptPathOf)
 */
export function pathDetailText(state: PathDetailState | null, path?: string): string | null {
  // 이전 서버 응답(상태 칸 없음)은 모양을 지어내지 않는다(계약 §4.1 '상태 필드가 없는 이전 응답도 받는다')
  if (state === null) return null;
  if (state === "exact") return "실제 요청 경로 원문";
  if (state === "pattern_only") return "이전 기록이라 값을 가린 경로 틀(숫자 / ID 자리를 {id} 처럼 바꿈)";
  if (path === E2_LONG_PATH) return "경로가 너무 길어 원문을 남기지 않았어요";
  if (path === E2_PROTECTED_PATH) return "경로에 보호 값(제어 비밀 / E③ 표식)이 있어 원문을 표시하지 않아요";
  return "이 시도의 경로가 기록되지 않았어요";
}

export type E2RequestRow = {
  at: string;
  kind: string;
  method?: string;
  path?: string;
  status?: number;
  call_ref: string;
  attempt_id: string;
  index: number;
  /** 없으면 null — 상태 칸이 없는 이전 서버 응답(1bb6f386 이전) */
  path_detail_state: PathDetailState | null;
};
export type E2RequestsPage = { rows: E2RequestRow[]; total: number; next_cursor: number | null };

/**
 * 헤더 / 본문 칸(계약 workbench-live-data §4.1, 2026-12-14): stored 는 화면용 요청/응답 기록에서 읽은 값, withheld 는 기록은
 * 있지만 싣지 않은 칸(reason), not_stored 는 기록 없음(이전 회차, 프로그램 요청, 응답을 도구에 주지 않은 시도).
 * 그 밖의 모양은 이 화면이 모른다: 코드는 그대로 남긴다
 */
export type E2FieldState = "not_stored" | "stored" | "withheld" | "unknown";
export type E2Header = { name: string; value: string };
export type E2Field = {
  state: E2FieldState;
  code: string;
  /** 헤더 칸이 stored 일 때 */
  headers?: E2Header[];
  /** 본문 칸이 stored 일 때(빈 본문은 빈 글) */
  text?: string;
  /** 본문 원래 크기(바이트) */
  size?: number;
  /** 앞부분만 실음 */
  truncated?: boolean;
  /** withheld 사유: protected, binary */
  reason?: string;
};
/** 기록 없는 이유(이유 코드 → 글). 계약 workbench-live-data §4.1 */
export const FIELD_REASON_TEXT: Readonly<Record<string, string>> = {
  not_stored: "이 요청은 원문 기록이 없어요",
};
/** 싣지 않은 본문 사유 → 글 */
export const WITHHELD_TEXT: Readonly<Record<string, string>> = {
  protected: "보호 값이 있어 싣지 않았어요",
  binary: "글이 아닌 본문이라 싣지 않았어요",
};
export const E2_FIELDS = ["request_headers", "request_body", "response_headers", "response_body"] as const;
export type E2FieldKey = (typeof E2_FIELDS)[number];

export type E2RequestDetail = {
  call_ref: string;
  attempt_id: string;
  kind: string;
  index: number;
  at: string;
  method?: string;
  path_pattern?: string;
  /** 없으면 null — 상태 칸이 없는 이전 서버 응답 */
  path_detail_state: PathDetailState | null;
  rule_ref?: string;
  decision: E2Decision;
  /** 알려진 사유면 그 코드, 모르면 서버 코드 그대로(reasonCode) */
  reason: E2Reason | null;
  reasonCode: string;
  status_code?: number;
  forward_attempted: boolean;
  request_written: boolean;
  response_received: boolean;
  response_complete: boolean;
  response_truncated: boolean;
  fields: Record<E2FieldKey, E2Field>;
  /** 화면용 요청/응답 기록의 Host 와 요청 대상(경로 + 질의). 기록이 없으면 없다 */
  request_host?: string;
  request_target?: string;
  /** 로그인 시도 판정기가 막은 고정 사유(workbench-live-data.md §4.2). 없으면 기존 reason 표시만. */
  login_refusal?: E2LoginRefusal;
};

/** 상세를 못 읽은 까닭(계약 §4.1 이유 코드 · 상태) */
export type E2DetailMiss = "not_found" | "journal_invalid" | "forbidden" | "error";
export type E2DetailRead = { ok: true; detail: E2RequestDetail } | { ok: false; why: E2DetailMiss; status?: number };

const obj = (v: unknown): v is Record<string, unknown> => !!v && typeof v === "object" && !Array.isArray(v);
const natural = (v: unknown): v is number => typeof v === "number" && Number.isSafeInteger(v) && v >= 0;
const text = (v: unknown, max: number): v is string => typeof v === "string" && v.length > 0 && v.length <= max;
const instant = (v: unknown): v is string => text(v, 64) && !Number.isNaN(Date.parse(v));
const httpStatus = (v: unknown): v is number => natural(v) && v >= 100 && v <= 599;
const METHOD = /^[A-Z]{1,16}$/;
function invalid(): never {
  throw new ApiError(422, "invalid_contract");
}
const validTask = (task: string) => /^[1-9][0-9]*$/.test(task) && Number.isSafeInteger(Number(task));

function optional<T>(v: unknown, ok: (x: unknown) => x is T): T | undefined {
  if (v === undefined) return undefined;
  if (!ok(v)) invalid();
  return v;
}
const method = (v: unknown): v is string => typeof v === "string" && METHOD.test(v);
/** 경로 칸: 서버 상한(server.ObservedPathMaxBytes)과 같은 길이, `/`로 시작, 공백 · 제어 문자 · query · fragment 없음 */
// biome-ignore lint/suspicious/noControlCharactersInRegex: 화면용 경로의 제어 문자와 공백을 거부한다.
const UNSAFE_PATH = /[?#\\\x00-\x20\x7f]/;
const path = (v: unknown): v is string => text(v, 2048) && v.startsWith("/") && !UNSAFE_PATH.test(v);
const EXACT_PATH = /^\/[\x21-\x7e]*$/;
const INVALID_EXACT_PATH = /[{}]|%(?![0-9A-Fa-f]{2})/;
function pathStateMatches(state: PathDetailState | null, value: string | undefined): boolean {
  if (state === null) return true; // 이전 서버: 상세 수준 칸이 없음
  if (state === "exact") return value !== undefined && EXACT_PATH.test(value) && !INVALID_EXACT_PATH.test(value);
  if (state === "pattern_only") return value !== undefined;
  return value === undefined || value === E2_LONG_PATH || value === E2_PROTECTED_PATH;
}

/** 경로 상태 칸: 없으면 null(이전 서버), 있으면 아는 값만 — 모르는 값은 다른 뜻을 붙일 수 없어 받지 않는다 */
function pathStateOf(v: unknown): PathDetailState | null {
  if (v === undefined) return null;
  if (!PATH_STATES.includes(v as PathDetailState)) invalid();
  return v as PathDetailState;
}

function rowOf(v: unknown): E2RequestRow {
  if (!obj(v) || !instant(v.at) || !text(v.kind, 64) || !validCallRef(v.call_ref) || !validAttemptId(v.attempt_id))
    invalid();
  if (!natural(v.index)) invalid();
  const pathState = pathStateOf(v.path_detail_state);
  const m = optional(v.method, method);
  const p = optional(v.path, path);
  if (!pathStateMatches(pathState, p)) invalid();
  const st = optional(v.status, httpStatus);
  return {
    at: v.at,
    kind: v.kind,
    ...(m === undefined ? {} : { method: m }),
    ...(p === undefined ? {} : { path: p }),
    ...(st === undefined ? {} : { status: st }),
    call_ref: v.call_ref,
    attempt_id: v.attempt_id,
    index: v.index,
    path_detail_state: pathState,
  };
}

/** 전체 기록 한 쪽. 줄은 저널 번호 오름차순이어야 한다(쪽 넘김 cursor 가 그 번호) */
export function parseE2Requests(v: unknown): E2RequestsPage {
  if (!obj(v) || v.format !== LIST_FORMAT || !Array.isArray(v.rows) || v.rows.length > MAX_PAGE_ROWS) invalid();
  if (!natural(v.total) || (v.next_cursor !== undefined && !natural(v.next_cursor))) invalid();
  const rows = v.rows.map(rowOf);
  if (rows.some((r, i) => i > 0 && r.index <= rows[i - 1].index)) invalid();
  return { rows, total: v.total, next_cursor: v.next_cursor === undefined ? null : (v.next_cursor as number) };
}

const bool = (v: unknown): v is boolean => typeof v === "boolean";

/** 서버 상한(헤더 16KiB, 본문 32KiB)보다 넉넉한 화면 쪽 상한. 넘으면 응답을 믿지 않는다 */
const MAX_HEADER_LINES = 1024;
const MAX_FIELD_CHARS = 64 << 10;
const fieldText = (v: unknown): v is string => typeof v === "string" && v.length <= MAX_FIELD_CHARS;
const headerOf = (v: unknown): E2Header => {
  if (!obj(v) || !text(v.name, 1024) || !fieldText(v.value)) invalid();
  return { name: v.name, value: v.value };
};

/** 칸 하나. head 면 헤더 칸(headers), 아니면 본문 칸(text, size) */
function fieldOf(v: unknown, head: boolean): E2Field {
  if (!obj(v) || !text(v.state, 64)) invalid();
  const truncated = optional(v.truncated, bool) ?? false;
  if (v.state === "not_stored") return { state: "not_stored", code: v.state };
  if (v.state === "withheld") {
    if (head || !text(v.reason, 64) || !natural(v.size)) invalid();
    return { state: "withheld", code: v.state, reason: v.reason, size: v.size };
  }
  if (v.state !== "stored") return { state: "unknown", code: v.state };
  if (head) {
    const raw = v.headers ?? [];
    if (!Array.isArray(raw) || raw.length > MAX_HEADER_LINES) invalid();
    return { state: "stored", code: v.state, headers: raw.map(headerOf), truncated };
  }
  if (!fieldText(v.text) || !natural(v.size)) invalid();
  return { state: "stored", code: v.state, text: v.text, size: v.size, truncated };
}

/** 요청 상세. 묻은 호출 · 시도와 다른 줄이 오면 버린다(다른 요청의 결과를 이 줄에 붙이지 않음) */
export function parseE2RequestDetail(v: unknown, callRef: string, attemptId: string): E2RequestDetail {
  if (!obj(v) || v.format !== DETAIL_FORMAT || v.call_ref !== callRef || v.attempt_id !== attemptId) invalid();
  if (!text(v.kind, 64) || !natural(v.index) || !instant(v.at) || !text(v.decision, 32) || !text(v.reason, 64))
    invalid();
  const pathState = pathStateOf(v.path_detail_state);
  const flags = [
    v.forward_attempted,
    v.request_written,
    v.response_received,
    v.response_complete,
    v.response_truncated,
  ] as const;
  if (!flags.every(bool)) invalid();
  const m = optional(v.method, method);
  const pattern = optional(v.path_pattern, path);
  if (!pathStateMatches(pathState, pattern)) invalid();
  const rule = optional(v.rule_ref, (x): x is string => text(x, 128));
  const status = optional(v.status_code, httpStatus);
  const decision = Object.hasOwn(DECISION_TEXT, v.decision) ? (v.decision as E2Decision) : "unknown";
  const reason = Object.hasOwn(REASON_LABEL, v.reason) ? (v.reason as E2Reason) : null;
  const fields = Object.fromEntries(E2_FIELDS.map((k) => [k, fieldOf(v[k], k.endsWith("_headers"))])) as Record<
    E2FieldKey,
    E2Field
  >;
  const host = optional(v.request_host, (x): x is string => text(x, 512));
  const target = optional(v.request_target, (x): x is string => text(x, 2048));
  // 원문 칸은 대상에 실제로 쓴 시도에만 온다(계약 §4.1). 보내지 않은 시도에 값이 오면 다른 요청 것을 붙였을 수 있다
  const raw = E2_FIELDS.some((k) => fields[k].state === "stored" || fields[k].state === "withheld") || host || target;
  if (raw && v.request_written !== true) invalid();
  if (
    v.login_refusal !== undefined &&
    (typeof v.login_refusal !== "string" ||
      v.method !== "POST" ||
      v.decision !== "denied" ||
      v.reason !== "policy_denied" ||
      v.forward_attempted !== false)
  )
    invalid();
  const loginRefusal = e2LoginRefusal(v.login_refusal);
  return {
    call_ref: callRef,
    attempt_id: attemptId,
    kind: v.kind,
    index: v.index,
    at: v.at,
    ...(m === undefined ? {} : { method: m }),
    ...(pattern === undefined ? {} : { path_pattern: pattern }),
    path_detail_state: pathState,
    ...(rule === undefined ? {} : { rule_ref: rule }),
    decision,
    reason,
    reasonCode: v.reason as string,
    ...(status === undefined ? {} : { status_code: status }),
    forward_attempted: v.forward_attempted as boolean,
    request_written: v.request_written as boolean,
    response_received: v.response_received as boolean,
    response_complete: v.response_complete as boolean,
    response_truncated: v.response_truncated as boolean,
    fields,
    ...(host === undefined ? {} : { request_host: host }),
    ...(target === undefined ? {} : { request_target: target }),
    ...(loginRefusal ? { login_refusal: loginRefusal } : {}),
  };
}

/** 전체 기록 한 쪽 읽기. cursor = 앞 쪽의 next_cursor(첫 쪽은 null) */
export async function readE2Requests(
  task: string,
  cursor: number | null,
  signal?: AbortSignal,
): Promise<E2RequestsPage> {
  if (!validTask(task) || (cursor !== null && !natural(cursor))) invalid();
  const q = new URLSearchParams({ limit: String(E2_REQUESTS_PAGE) });
  if (cursor !== null) q.set("cursor", String(cursor));
  return parseE2Requests(
    await apiFetch<unknown>(
      `/api/tasks/${encodeURIComponent(task)}/e2-flow/requests?${q}`,
      { cache: "no-store", redirect: "error", signal },
      false,
    ),
  );
}

/** 요청 상세 읽기. 404 · 409 · 403 은 이유로 돌려주고(그 칸만 못 보임), 그 밖의 오류는 던진다 */
export async function readE2RequestDetail(
  task: string,
  callRef: string,
  attemptId: string,
  signal?: AbortSignal,
): Promise<E2DetailRead> {
  if (!validTask(task) || !validCallRef(callRef) || !validAttemptId(attemptId)) invalid();
  try {
    const body = await apiFetch<unknown>(
      `/api/tasks/${encodeURIComponent(task)}/e2-flow/requests/${encodeURIComponent(callRef)}/${attemptId}`,
      { cache: "no-store", redirect: "error", signal },
      false,
    );
    return { ok: true, detail: parseE2RequestDetail(body, callRef, attemptId) };
  } catch (error) {
    if (!(error instanceof ApiError)) throw error;
    // 404 는 '이 회차 저널에 없음'과 '아직 저널 없음'이 같은 상태라, 화면은 둘을 한 문장으로 보인다
    if (error.status === 404) return { ok: false, why: "not_found", status: 404 };
    if (error.status === 409) return { ok: false, why: "journal_invalid", status: 409 };
    if (error.status === 403) return { ok: false, why: "forbidden", status: 403 };
    if (error.message === "invalid_contract") return { ok: false, why: "error" };
    return { ok: false, why: "error", status: error.status };
  }
}
