// 계정별 진단 현황 · 접근 행렬 조회 seam (GET /api/tasks/{id}/account-coverage, 계약 docs/contracts/multi-account-authorization.md
// §3-1, 서버 cmd/first-controlled-diagnosis/url_account_coverage.go). 서버가 만들 수 있는 모양만 받는다(#689 방어 파서 원칙):
// 하나라도 어긋나면 응답 전체를 깨진 응답으로 보고 일부만 그리지 않는다.
// ※ 칸은 관찰이지 판정이 아니다 — 2xx 는 '응답 관찰'이고 접근 성공 · 정책 위반은 E③ 판정만 정한다. 미검증은 '취약점 없음'이 아니다.

import { apiFetch } from "@/lib/diagnosis/api";

export const ACCOUNT_COVERAGE_FORMAT = "jindo.workbench-account-coverage/v1";
export const ANONYMOUS_COLUMN = "(anonymous)";
export const NOT_SENT_COLUMN = "(not_sent)";
// 대상 계정 상한(diagnosisprep.MaxTargetAccounts)
const MAX_ACCOUNTS = 16;
const MAX_ROWS = 256;

export type AccessCellState = "response_observed" | "denied_observed" | "other_status" | "blocked" | "result_unknown";
const CELL_STATES: readonly AccessCellState[] = [
  "response_observed",
  "denied_observed",
  "other_status",
  "blocked",
  "result_unknown",
];

export type UnverifiedReason =
  | "role_not_stated"
  | "role_reconfirm_required"
  | "login_not_authenticated"
  | "not_explored"
  | "coverage_unknown"
  | "not_diagnosed"
  | "diagnosis_record_unavailable";
const UNVERIFIED: readonly UnverifiedReason[] = [
  "role_not_stated",
  "role_reconfirm_required",
  "login_not_authenticated",
  "not_explored",
  "coverage_unknown",
  "not_diagnosed",
  "diagnosis_record_unavailable",
];

export type ExploreStats = {
  auth: string;
  state: string;
  requests: number;
  confirmedRequests: number;
  paths: number;
  pathsCapped: boolean;
  denied: number;
};
export type DiagnosisCounts = { requests: number; responses: number; denied: number; unknown: number; paths: number };
export type CoverageAccount = {
  label: string;
  role: "member" | "admin" | null;
  roleReconfirmRequired: boolean;
  exploration: ExploreStats | null;
  diagnosis: DiagnosisCounts & { auth: string };
  unverified: UnverifiedReason[];
};
export type AccessCell = { counts: Partial<Record<AccessCellState, number>>; lastStatus: number | null };
export type AccessRow = { method: string; path: string; cells: Record<string, AccessCell> };
export type AccountCoverage = {
  journal: "verified" | "none" | "invalid";
  accounts: CoverageAccount[];
  anonymous: { exploration: ExploreStats | null; diagnosis: DiagnosisCounts };
  exploration: { known: boolean; status: string; reason: string; coverageKnown: boolean; mixedSessions: number };
  diagnosis: { unattributed: number; attributionUnknown: number };
  matrix: { columns: string[]; rows: AccessRow[]; rowsOmitted: number; pathUnavailable: number };
  summary: { entered: number; authenticated: number; explored: number; diagnosed: number; allAccountsCovered: boolean };
  /** D3 계정별 요청 편중 측정(측정만, 계정별 한도 없음). 이 칸이 없는 옛 서버면 null */
  split: RequestSplit | null;
};

/** confirmationBorrowed: 확정 로그인 가운데 같은 대상 다른 계정의 검증된 방법을 빌려 보낸 수(서버는 0이면 칸을 싣지 않음). */
export type LoginRequests = {
  exploration: number;
  diagnosis: number;
  confirmation: number;
  contrastProbes: number;
  confirmationBorrowed: number;
};
export type RequestSplit = {
  requests: {
    runRequests: number;
    confirmationCap: number;
    explorationCap: number | null;
    explorationRequests: number | null;
    diagnosisRequests: number | null;
    confirmationRequests: number | null;
  };
  budgetBlocked: number | null;
  loginKnown: boolean;
  login: Record<string, LoginRequests>;
  loginUnmatched: number;
  model: {
    requests: number;
    inputTokens: number;
    outputTokens: number;
    usageKnown: boolean;
    unknownUsageCalls: number;
    budgetRequests: number | null;
    budgetInputTokens: number | null;
    budgetOutputTokens: number | null;
  } | null;
};

export class AccountCoverageShapeError extends Error {}

const obj = (v: unknown): v is Record<string, unknown> => !!v && typeof v === "object" && !Array.isArray(v);
const closed = (v: Record<string, unknown>, keys: readonly string[], optional: readonly string[] = []) =>
  Object.keys(v).every((k) => keys.includes(k) || optional.includes(k)) && keys.every((k) => k in v);
const count = (v: unknown): number => {
  if (typeof v !== "number" || !Number.isSafeInteger(v) || v < 0) throw new AccountCoverageShapeError("count");
  return v;
};
const str = (v: unknown, max = 128): string => {
  if (typeof v !== "string" || v.length > max) throw new AccountCoverageShapeError("string");
  return v;
};
const LABEL = /^[a-z0-9][a-z0-9_-]{0,31}$/;
const METHOD = /^[A-Z]{1,16}$/;
const fail = (where: string): never => {
  throw new AccountCoverageShapeError(where);
};

/**
 * 서버가 내는 탐색 상태 · 로그인 결과 값(cmd/first-controlled-diagnosis product_exploration.go explorationAccount* ·
 * url_account_coverage.go validCoverageLoginSummary). 목록 밖 값은 받지 않는다(#689) — 모르는 코드가 화면에 그대로 보이지 않게.
 * 비로그인 줄의 탐색 칸처럼 칸이 없으면 빈 값이다.
 */
const EXPLORE_STATES: readonly string[] = [
  "explored",
  "partially_explored",
  "explored_unconfirmed_session",
  "not_explored",
  "not_explored_budget",
  "exploration_not_run",
  "coverage_unknown",
];
const AUTH_RESULTS: readonly string[] = [
  "authenticated",
  "login_failed",
  "session_not_found",
  "result_unknown",
  "not_sent",
  "not_attempted",
  "unconfirmed",
  "history_unavailable",
];
const closedText = (v: unknown, allowed: readonly string[], where: string): string => {
  // 칸이 없거나 빈 값(비로그인 줄 · 기록 없음)은 빈 값으로 받는다 — 서버 정상값을 막지 않게(#689)
  if (v === undefined || v === "") return "";
  return typeof v === "string" && allowed.includes(v) ? v : fail(where);
};

function explore(v: unknown): ExploreStats | null {
  if (v === null) return null;
  if (!obj(v) || !closed(v, ["requests", "confirmed_requests", "paths", "denied"], ["auth", "state", "paths_capped"]))
    return fail("exploration");
  if (v.paths_capped !== undefined && v.paths_capped !== true) return fail("paths_capped");
  return {
    auth: closedText(v.auth, AUTH_RESULTS, "exploration_auth"),
    state: closedText(v.state, EXPLORE_STATES, "exploration_state"),
    requests: count(v.requests),
    confirmedRequests: count(v.confirmed_requests),
    paths: count(v.paths),
    pathsCapped: v.paths_capped === true,
    denied: count(v.denied),
  };
}

function diag(v: unknown, auth = false): DiagnosisCounts & { auth: string } {
  const keys = ["requests", "responses", "denied", "unknown", "paths"];
  if (!obj(v) || !closed(v, keys, auth ? ["auth"] : [])) return fail("diagnosis");
  return {
    auth: auth ? closedText(v.auth, AUTH_RESULTS, "diagnosis_auth") : "",
    requests: count(v.requests),
    responses: count(v.responses),
    denied: count(v.denied),
    unknown: count(v.unknown),
    paths: count(v.paths),
  };
}

const maybeCount = (v: unknown): number | null => (v === null ? null : count(v));

function split(v: unknown, labels: Set<string>): RequestSplit {
  if (!obj(v) || !closed(v, ["requests", "budget_blocked", "login_known", "login", "login_unmatched", "model"]))
    return fail("split");
  const rq = v.requests;
  const rqKeys = [
    "run_requests",
    "confirmation_cap",
    "exploration_cap",
    "exploration_requests",
    "diagnosis_requests",
    "confirmation_requests",
  ];
  if (!obj(rq) || !closed(rq, rqKeys)) return fail("split_requests");
  if (typeof v.login_known !== "boolean" || !obj(v.login)) return fail("split_login");
  const login: Record<string, LoginRequests> = {};
  for (const [label, n] of Object.entries(v.login)) {
    if (
      !labels.has(label) ||
      !obj(n) ||
      !closed(n, ["exploration", "diagnosis", "confirmation", "contrast_probes"], ["confirmation_borrowed"])
    )
      return fail("split_login_row");
    const confirmation = count(n.confirmation);
    const borrowed = n.confirmation_borrowed === undefined ? 0 : count(n.confirmation_borrowed);
    if (borrowed > confirmation) return fail("split_login_borrowed");
    login[label] = {
      exploration: count(n.exploration),
      diagnosis: count(n.diagnosis),
      confirmation,
      contrastProbes: count(n.contrast_probes),
      confirmationBorrowed: borrowed,
    };
  }
  const unmatched = count(v.login_unmatched);
  // 서버는 수를 알 때 결속 계정마다 한 줄(0 포함)을 싣고, 모를 때는 비운다.
  if (v.login_known ? Object.keys(login).length !== labels.size : Object.keys(login).length !== 0 || unmatched !== 0)
    return fail("split_login_known");
  let model: RequestSplit["model"] = null;
  if (v.model !== null) {
    const m = v.model;
    const mKeys = [
      "requests",
      "input_tokens",
      "output_tokens",
      "usage_known",
      "unknown_usage_calls",
      "budget_requests",
      "budget_input_tokens",
      "budget_output_tokens",
    ];
    if (!obj(m) || !closed(m, mKeys) || typeof m.usage_known !== "boolean") return fail("split_model");
    model = {
      requests: count(m.requests),
      inputTokens: count(m.input_tokens),
      outputTokens: count(m.output_tokens),
      usageKnown: m.usage_known,
      unknownUsageCalls: count(m.unknown_usage_calls),
      budgetRequests: maybeCount(m.budget_requests),
      budgetInputTokens: maybeCount(m.budget_input_tokens),
      budgetOutputTokens: maybeCount(m.budget_output_tokens),
    };
  }
  return {
    requests: {
      runRequests: count(rq.run_requests),
      confirmationCap: count(rq.confirmation_cap),
      explorationCap: maybeCount(rq.exploration_cap),
      explorationRequests: maybeCount(rq.exploration_requests),
      diagnosisRequests: maybeCount(rq.diagnosis_requests),
      confirmationRequests: maybeCount(rq.confirmation_requests),
    },
    budgetBlocked: maybeCount(v.budget_blocked),
    loginKnown: v.login_known,
    login,
    loginUnmatched: unmatched,
    model,
  };
}

/** 응답 → 화면 값. 서버 모양 밖이면 AccountCoverageShapeError */
export function parseAccountCoverage(raw: unknown): AccountCoverage {
  const top = ["format", "journal", "accounts", "anonymous", "exploration", "diagnosis", "matrix", "summary"];
  if (!obj(raw) || !closed(raw, top, ["split"]) || raw.format !== ACCOUNT_COVERAGE_FORMAT) return fail("envelope");
  const journal = raw.journal;
  if (journal !== "verified" && journal !== "none" && journal !== "invalid") return fail("journal");
  if (!Array.isArray(raw.accounts) || raw.accounts.length > MAX_ACCOUNTS) return fail("accounts");
  const labels = new Set<string>();
  const accounts = raw.accounts.map((a): CoverageAccount => {
    if (!obj(a) || !closed(a, ["label", "exploration", "diagnosis", "unverified"], ["role", "role_reconfirm_required"]))
      return fail("account");
    const label = str(a.label, 64);
    if (!LABEL.test(label) || labels.has(label)) return fail("label");
    labels.add(label);
    if (a.role !== undefined && a.role !== "member" && a.role !== "admin") return fail("role");
    const role = a.role === undefined ? null : (a.role as "member" | "admin");
    const reconfirm = a.role_reconfirm_required === true;
    if ((a.role_reconfirm_required !== undefined && a.role_reconfirm_required !== true) || (reconfirm && role !== null))
      return fail("reconfirm");
    if (!Array.isArray(a.unverified) || !a.unverified.every((r) => UNVERIFIED.includes(r as UnverifiedReason)))
      return fail("unverified");
    return {
      label,
      role,
      roleReconfirmRequired: reconfirm,
      exploration: explore(a.exploration),
      diagnosis: diag(a.diagnosis, true),
      unverified: [...(a.unverified as UnverifiedReason[])],
    };
  });
  const anon = raw.anonymous;
  if (!obj(anon) || !closed(anon, ["exploration", "diagnosis"])) return fail("anonymous");
  const ex = raw.exploration;
  if (!obj(ex) || !closed(ex, ["known", "coverage_known", "mixed_sessions"], ["status", "reason"]))
    return fail("explore");
  const dg = raw.diagnosis;
  if (!obj(dg) || !closed(dg, ["unattributed", "attribution_unknown"])) return fail("diag_totals");
  const mx = raw.matrix;
  if (!obj(mx) || !closed(mx, ["columns", "rows", "rows_omitted", "path_unavailable"])) return fail("matrix");
  if (!Array.isArray(mx.columns) || !Array.isArray(mx.rows) || mx.rows.length > MAX_ROWS) return fail("matrix_shape");
  const columns = mx.columns.map((c) => str(c, 64));
  const expected = [ANONYMOUS_COLUMN, ...accounts.map((a) => a.label).sort()];
  const extra = columns.slice(expected.length);
  if (
    columns.length < expected.length ||
    expected.some((c, i) => columns[i] !== c) ||
    extra.length > 1 ||
    (extra.length === 1 && extra[0] !== NOT_SENT_COLUMN)
  )
    return fail("columns");
  const rowKeys = new Set<string>();
  const rows = mx.rows.map((r): AccessRow => {
    if (!obj(r) || !closed(r, ["method", "path", "cells"]) || !obj(r.cells)) return fail("row");
    const method = str(r.method, 16);
    const path = str(r.path, 2048);
    if (!METHOD.test(method) || !path.startsWith("/")) return fail("row_key");
    const rowKey = `${method}\u0000${path}`;
    if (rowKeys.has(rowKey)) return fail("duplicate_row");
    rowKeys.add(rowKey);
    const cells: Record<string, AccessCell> = {};
    for (const [column, cell] of Object.entries(r.cells)) {
      if (!columns.includes(column) || !obj(cell) || !closed(cell, ["counts"], ["last_status"]) || !obj(cell.counts))
        return fail("cell");
      const counts: Partial<Record<AccessCellState, number>> = {};
      for (const [k, n] of Object.entries(cell.counts)) {
        if (!CELL_STATES.includes(k as AccessCellState)) return fail("cell_state");
        counts[k as AccessCellState] = count(n);
      }
      const status = cell.last_status === undefined ? null : count(cell.last_status);
      if (status !== null && (status < 100 || status > 599)) return fail("status");
      cells[column] = { counts, lastStatus: status };
    }
    return { method, path, cells };
  });
  const sm = raw.summary;
  if (!obj(sm) || !closed(sm, ["entered", "authenticated", "explored", "diagnosed", "all_accounts_covered"]))
    return fail("summary");
  if (
    typeof sm.all_accounts_covered !== "boolean" ||
    typeof ex.known !== "boolean" ||
    typeof ex.coverage_known !== "boolean"
  )
    return fail("flags");
  return {
    journal,
    accounts,
    anonymous: { exploration: explore(anon.exploration), diagnosis: diag(anon.diagnosis) },
    exploration: {
      known: ex.known,
      status: ex.status === undefined ? "" : str(ex.status, 32),
      reason: ex.reason === undefined ? "" : str(ex.reason, 64),
      coverageKnown: ex.coverage_known,
      mixedSessions: count(ex.mixed_sessions),
    },
    diagnosis: { unattributed: count(dg.unattributed), attributionUnknown: count(dg.attribution_unknown) },
    matrix: { columns, rows, rowsOmitted: count(mx.rows_omitted), pathUnavailable: count(mx.path_unavailable) },
    summary: {
      entered: count(sm.entered),
      authenticated: count(sm.authenticated),
      explored: count(sm.explored),
      diagnosed: count(sm.diagnosed),
      allAccountsCovered: sm.all_accounts_covered,
    },
    split: raw.split === undefined ? null : split(raw.split, labels),
  };
}

const DECIMAL = /^[1-9][0-9]*$/;

/** 점검 하나의 계정별 현황. 다른 모양이면 AccountCoverageShapeError */
export async function getAccountCoverage(taskId: string, signal?: AbortSignal): Promise<AccountCoverage> {
  if (!DECIMAL.test(taskId)) throw new AccountCoverageShapeError("task_id");
  const raw = await apiFetch<unknown>(`/api/tasks/${taskId}/account-coverage`, { cache: "no-store", signal });
  return parseAccountCoverage(raw);
}

// ---------- 표시 글 ----------

export const CELL_TEXT: Record<AccessCellState, string> = {
  response_observed: "응답 관찰",
  denied_observed: "거부 관찰",
  other_status: "기타 응답",
  blocked: "전송 통제 차단",
  result_unknown: "결과 불명",
};

export const UNVERIFIED_TEXT: Record<UnverifiedReason, string> = {
  role_not_stated: "역할 미지정",
  role_reconfirm_required: "역할 다시 확인 필요",
  login_not_authenticated: "로그인 성공 확인 안 됨",
  not_explored: "이 계정으로 탐색 안 함",
  coverage_unknown: "탐색 범위 모름",
  not_diagnosed: "이 계정으로 진단 요청 없음",
  diagnosis_record_unavailable: "진단 기록 확인 불가",
};

export const EXPLORE_STATE_TEXT: Record<string, string> = {
  explored: "탐색함",
  partially_explored: "일부 탐색",
  explored_unconfirmed_session: "로그인 확인 안 된 세션으로만 탐색",
  not_explored: "탐색 안 함",
  not_explored_budget: "탐색 상한으로 못 함",
  exploration_not_run: "탐색 안 열림",
  coverage_unknown: "범위 모름",
};

export const ROLE_TEXT = { member: "일반 회원", admin: "관리자" } as const;

const counted = (n: number | null) => (n === null ? "모름" : `${n}건`);
const share = (used: number | null, cap: number, capWord: string) =>
  used === null ? `모름(${capWord} ${cap}건)` : `${used}/${cap}건`;

const loginTotal = (n: LoginRequests) => n.exploration + n.diagnosis + n.confirmation;

/**
 * D3 요청 편중 측정 글(측정만 — 계정별 한도 · 균등 분할 없음). 회차 몫 · 계정별 요청 · 예산 부족 · 모델 사용 순으로 낸다.
 * 계정별 탐색 · 진단 수는 같은 응답의 계정 행과 같은 값이다(다시 세지 않음). 모르는 수는 '모름'이다.
 */
export function accountSplitLines(c: AccountCoverage): string[] {
  const sp = c.split;
  if (!sp) return [];
  const r = sp.requests;
  const exploration =
    r.explorationCap === null ? counted(r.explorationRequests) : share(r.explorationRequests, r.explorationCap, "상한");
  const lines = [
    `요청 몫(측정만, 계정별 한도 없음) · 회차 대상 요청 ${r.runRequests}건 중 탐색 ${exploration} · 진단 ${counted(r.diagnosisRequests)} · 확정 ${share(r.confirmationRequests, r.confirmationCap, "몫")}`,
  ];
  const diagnosis = (n: number) => (c.journal === "invalid" ? "모름" : `${n}`);
  const anon = `비로그인 탐색 ${c.anonymous.exploration ? c.anonymous.exploration.requests : "모름"} · 진단 ${diagnosis(c.anonymous.diagnosis.requests)}`;
  const accounts = c.accounts.map((a) => {
    const login = sp.loginKnown ? sp.login[a.label] : undefined;
    const loginText = login
      ? `로그인 ${loginTotal(login)}${login.confirmationBorrowed ? `(빌린 방법 ${login.confirmationBorrowed})` : ""}${login.contrastProbes ? ` · 대조 시도 ${login.contrastProbes}` : ""}`
      : "로그인 모름";
    return `${a.label} 탐색 ${a.exploration ? a.exploration.requests : "모름"} · 진단 ${diagnosis(a.diagnosis.requests)} · ${loginText}`;
  });
  lines.push(`계정별 요청 · ${[anon, ...accounts].join(" / ")}`);
  const budget: string[] = [];
  if (c.exploration.reason === "cap_exhausted") budget.push("탐색이 상한에서 멈춤");
  const capped = c.accounts.filter((a) => a.exploration?.state === "not_explored_budget").map((a) => a.label);
  if (capped.length) budget.push(`탐색 상한으로 못 본 계정 ${capped.join(", ")}`);
  budget.push(
    sp.budgetBlocked === null ? "예산 소진 차단 수 모름" : `예산 소진으로 보내지 않은 시도 ${sp.budgetBlocked}건`,
  );
  if (sp.loginUnmatched) budget.push(`계정에 묶지 못한 로그인 ${sp.loginUnmatched}건`);
  const m = sp.model;
  if (m) {
    const of = (n: number | null) => (n === null ? "" : `/${n}`);
    budget.push(
      `모델 호출 ${m.requests}${of(m.budgetRequests)}회 · 입력 토큰 ${m.inputTokens}${of(m.budgetInputTokens)} · 출력 토큰 ${m.outputTokens}${of(m.budgetOutputTokens)}`,
    );
    if (!m.usageKnown && m.unknownUsageCalls)
      budget.push(`토큰은 ${m.unknownUsageCalls}회 호출을 예약 상한으로 정산한 상한값`);
  } else budget.push("모델 사용량 모름");
  lines.push(budget.join(" · "));
  return lines;
}
