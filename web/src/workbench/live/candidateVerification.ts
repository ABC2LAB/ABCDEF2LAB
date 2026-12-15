// 비 IDOR 후보 선택 검증(#950 이동찬, 계약 docs/contracts/selected-candidate-llm-verification.md · 합성 fixture).
// 처음 진단에서 '검토 필요'로 남은 후보를 운영자가 골라 모델이 저장 관찰을 분석하고, 새 요청이 필요하면 계획을 따로 승인해야만
// E② 로 보낸다. 화면은 처리 상태와 판정을 다른 칸으로 둔다 — 모델 판정(model_supported · model_refuted)은 프로그램 확정(E③)과
// 섞지 않고, 분석 준비 · 승인됨을 확정으로 그리지 않는다(계약 '처리 상태와 취약점 판정은 다른 칸이다').

import { ApiError, apiFetch } from "@/lib/diagnosis/api";

import { isKnownVerdictReason, verdictReasonText } from "./verdictReasons";

export const PROCESS_STATES = [
  "requested",
  "checking_stored_evidence",
  "analysis_ready",
  "awaiting_approval",
  "approved",
  "rejected",
  "running",
  "evidence_ready",
  "assessing",
  "completed",
  "failed",
  "cancelled",
  "expired",
] as const;
export type ProcessState = (typeof PROCESS_STATES)[number];
/** 완료된 결과의 판정(선택 LLM 이력). 프로그램 판정 confirmed · negative 와 다른 값 */
export const MODEL_VERDICTS = ["model_supported", "model_refuted", "insufficient"] as const;
export type ModelVerdict = (typeof MODEL_VERDICTS)[number];

export type SourceRef = { call_ref: string; attempt_ref: string; observation_digest: string };
/**
 * 접근통제 후속 검토(e3/v1) 완료에 함께 남긴 E③ 결과(결정안 §5). targetSent 는 전송 통제(E②) 봉인 근거상 대상에 실제로 보낸 요청이
 * 있는지, targetObserved 는 비교 계정 조회까지 관찰했는지(현재 판정을 바꾸는 결정 시도 자격)다. 사유는 닫힌 목록 코드만 온다
 */
export type AccessResult = {
  oracleValue: "confirmed" | "allowed" | "suspected" | "undecidable";
  targetObserved: boolean;
  targetSent: boolean;
  oracleReasons: string[];
  productReasons: string[];
};
export type VerificationEvent = {
  process_state: ProcessState;
  /** 완료된 결과에서만. 모르는 값은 null 로 두고 코드를 verdictCode 에 남긴다 */
  verdict: ModelVerdict | null;
  verdictCode: string | null;
  reason: string;
  sources: SourceRef[];
  at: string | null;
  /** e3/v1 완료에서만. 이 칸이 생기기 전 완료 · 후보 미연결 완료 · 다른 방법에는 null */
  accessResult: AccessResult | null;
};
export type ProposedAction = { purpose: string; method: string; path_hint: string; kind?: string };
export type Analysis = {
  digest: string;
  claim: string;
  normal_explanation: string;
  business_questions: string[];
  actions: ProposedAction[];
  limitations: string;
};
export type PlanAction = {
  purpose: string;
  method: string;
  exact_path: string;
  kind?: string;
  query: [string, string][];
  headers: [string, string][];
};
/**
 * 계획의 로그인 준비(계약 selected-candidate-learned-login.md §1). configured = 대상 로그인 설정(9칸), learned_login/v1 = 학습한
 * 방법의 로그인 POST 하나, learned_login/v2 = 준비 GET 하나 뒤 로그인 POST 하나. 학습한 방법은 검증된(verified) 것만 쓴다(§3).
 * 값(아이디 · 비밀번호 · 세션 · CSRF)은 계획에 없다.
 */
export type AuthPreparation = {
  method: string;
  exact_path: string;
  kind: "configured" | "learned_login/v1" | "learned_login/v2";
  /** v2 의 준비 요청(GET) */
  prep?: { method: string; path: string };
  /** 로그인에 쓰는 대상 요청 수(v1 1 · v2 2). 설정 로그인은 칸이 없다 */
  requests?: number;
  /** 학습한 방법의 인증 대조 요청 상한(세션 없는 GET, 1~3, 상한에 포함). 2026-12-04 전 계획에는 없다 */
  contrast_requests?: number;
};
export type LLMPlan = {
  actions: PlanAction[];
  max_requests: number;
  duration_seconds: number;
  auth_preparation?: AuthPreparation;
  /** 시험 계정이 붙은 계획인지(값은 보이지 않는다) */
  account: boolean;
  excluded_paths: string[];
  expires_at: string | null;
};
export type FinalVerdict = {
  verdict: ModelVerdict | null;
  verdictCode: string;
  claim: string;
  normal_explanation: string;
  reason: string;
  limitations: string;
  remediation: string;
  verification_criteria: string;
  sources: SourceRef[];
};
export type BusinessAnswer = { question_index: number; question: string; answer: string; answered_at: string };
export type Verification = {
  id: string;
  method: string;
  /** 선택 요청 키(같은 키로 다시 보내면 새 이력 없이 서버가 조건을 다시 본다 — 후속 검토 대기 다시 확인) */
  request_key: string | null;
  requested_at: string | null;
  latest: VerificationEvent;
  analysis: Analysis | null;
  plan: LLMPlan | null;
  plan_digest: string | null;
  final: FinalVerdict | null;
  answers: BusinessAnswer[];
};
export type VerificationPage = {
  task_id: string;
  candidate_id: string;
  evidence_digest: string;
  automatic: { status: string; reason: string };
  stored_evidence: { state: string; observation_count: number; verdict?: string; reason?: string };
  verifications: Verification[];
  truncated: boolean;
  next_before: string | null;
  /** 접근통제 후보의 분류(보고서 D4) — 보고서 항목과 같은 값. 접근통제 후보가 아니면 null */
  access_class: AccessClass | null;
  /**
   * 현재 판정 근거 시도 ID(selected-access-review §6 결정 시도 — 대상을 실제로 다시 본 마지막 e3/v1 요청). 보고서 · 분류 · 지도 ·
   * 이행점검과 같은 DB 함수로 서버가 골라 준다. 화면은 사유 목록으로 다시 고르지 않는다. 후보 전체 기준이라 이 쪽 이력에 없을 수 있고,
   * 결정 시도가 없으면 null
   */
  access_decisive_id: string | null;
};

/**
 * 접근통제 분류(보고서 D4, selected-access-review §6): 원본 후보 하나에 분류 하나. 객체 수준(BOLA)·기능 수준(BFLA)이 기본 유형이고
 * IDOR 는 BOLA 의 세부 표시다(따로 세지 않음). source 가 program 이면 고른 후속 검토가 실제로 비교한 종류, candidate 면 최초 후보 표기.
 */
export type AccessClass = {
  /**
   * anonymous_open 은 결속 분류가 아니라 보이는 분류다(report.AccessClassShown): 현재 판정 근거 시도의 오라클 사유에
   * object_anonymous_owner_data_exposed 가 있으면 서버가 bola 대신 이 값을 준다(BOLA 로 부르지 않음, 결정안 §3 · §7)
   */
  class: "bola" | "bfla" | "anonymous_open";
  directObjectReference: boolean;
  source: "candidate" | "program";
  /** 객체 수준 후속 검토가 비교한 계정 방향(결정안 §1). 프로그램 출처 BOLA 에 기록이 있을 때만 */
  readDirection?: AccessReadDirection;
};

/**
 * 비교 방향(결정안 §1): declaration 은 선언의 소유·교차 계정 그대로, observation 은 원본 관찰의 값 주인 기록·요청 계정으로 고른 방향.
 * 값 주인 기록은 역할 선택에만 쓰고 소유 근거가 아니다. rolesSwapped 는 처음 소유로 고른 계정의 응답 소유자 칸이 교차 계정이라
 * 두 역할을 바꿔 다시 비교했을 때만 참이고, owner·cross 는 바꾼 뒤 짝이다(후보 162)
 */
export type AccessReadDirection = {
  direction: "declaration" | "observation";
  owner: string;
  cross: string;
  rolesSwapped?: true;
};

/** 보고서(report/access_class.go DirectionText)와 같은 문구 */
export function accessDirectionText(d: AccessReadDirection): string {
  if (d.rolesSwapped)
    return `${d.direction === "declaration" ? "선언 방향" : "원본 관찰 방향"} / 소유 계정 ${d.owner} / 교차 계정 ${d.cross} / 역할 바꿈(처음 소유로 본 ${d.cross} 응답의 소유자가 ${d.owner})`;
  if (d.direction === "declaration") return `선언 방향 / 소유 계정 ${d.owner} / 교차 계정 ${d.cross}`;
  return `원본 관찰 방향 / 소유 계정 ${d.owner}(원본 요청 URL 값의 주인) / 교차 계정 ${d.cross}(원본 요청 계정) / 값 주인 기록은 역할 선택에만 쓰고 소유는 대상 응답의 소유자 칸으로 확인`;
}

/**
 * 화면에 그릴 비교 방향(보고서 report/access_class.go AccessDirectionText 와 같은 규칙). 인증 없이 열림은 근거가 세션 없는
 * 요청이라 '교차 계정 B'가 'B 계정으로 읽힘'처럼 읽히므로 그리지 않는다(#1218 재상님 확정). 파서는 방향을 그대로 받는다.
 */
export function accessDirectionShown(c: AccessClass): AccessReadDirection | undefined {
  return c.class === "anonymous_open" ? undefined : c.readDirection;
}

/** 보고서(report/access_class.go Text)와 같은 문구 */
export function accessClassText(c: AccessClass): string {
  // 판정 사유에서 나온 분류라 늘 재현 검증 판정이다(문구는 #1218 재상님 확정)
  if (c.class === "anonymous_open") return "인증 없이 열림 — 재현 검증 판정";
  let label = "BFLA(기능 수준 권한 위반)";
  if (c.class === "bola")
    label = c.directObjectReference
      ? "BOLA(객체 수준 권한 위반) / 세부 IDOR(직접 객체 참조)"
      : "BOLA(객체 수준 권한 위반)";
  if (c.source === "program") return `${label} — 재현 검증이 실제로 비교한 종류`;
  // 최초 후보 표기(미검증)는 '위반'을 단정하지 않는다(#1074 리뷰)
  return `${label.replace("권한 위반)", "권한 위반 의심)")} — 최초 후보 표기(미검증)`;
}

/** 시험 계정 라벨 모양(diagnosisprep.ValidAccountLabel 과 같음) */
const ACCOUNT_LABEL = /^[a-z0-9][a-z0-9_-]{0,31}$/;

function accessDirectionOf(v: unknown): AccessReadDirection {
  if (!obj(v)) invalid();
  // 역할을 바꾼 비교만 roles_swapped 가 있고 늘 true 다(서버 omitempty)
  const swapped = Object.keys(v).includes("roles_swapped");
  if (Object.keys(v).length !== (swapped ? 4 : 3) || (swapped && v.roles_swapped !== true)) invalid();
  const { direction, owner_account_label: owner, cross_account_label: cross } = v;
  if (
    (direction !== "declaration" && direction !== "observation") ||
    typeof owner !== "string" ||
    typeof cross !== "string" ||
    !ACCOUNT_LABEL.test(owner) ||
    !ACCOUNT_LABEL.test(cross) ||
    owner === cross
  )
    invalid();
  return swapped ? { direction, owner, cross, rolesSwapped: true } : { direction, owner, cross };
}

function accessClassOf(v: unknown): AccessClass | null {
  if (v === undefined) return null;
  if (!obj(v)) invalid();
  const keys = Object.keys(v);
  const withDirection = keys.includes("read_direction");
  if (keys.length !== (withDirection ? 4 : 3)) invalid();
  const { class: c, direct_object_reference: d, source } = v;
  if (
    (c !== "bola" && c !== "bfla" && c !== "anonymous_open") ||
    typeof d !== "boolean" ||
    (source !== "candidate" && source !== "program")
  )
    invalid();
  // BFLA · 인증 없이 열림에는 직접 객체 참조 세부 표시가 없다
  if (c !== "bola" && d) invalid();
  if (!withDirection) return { class: c, directObjectReference: d, source };
  // 비교 방향은 프로그램이 실제로 비교한 객체 수준 결속에만 있다(인증 없이 열림도 객체 수준 비교의 판정이다)
  if (c === "bfla" || source !== "program") invalid();
  return { class: c, directObjectReference: d, source, readDirection: accessDirectionOf(v.read_direction) };
}

const obj = (v: unknown): v is Record<string, unknown> => !!v && typeof v === "object" && !Array.isArray(v);
const str = (v: unknown, max = 8192): v is string => typeof v === "string" && v.length <= max;
const nat = (v: unknown): v is number => typeof v === "number" && Number.isSafeInteger(v) && v >= 0;
const ID = /^[1-9][0-9]{0,18}$/;
const DIGEST = /^[0-9a-f]{64}$/;
/** 서버 요청 키 형식(newRequestKey 와 같음) */
const REQUEST_KEY = /^[A-Za-z0-9][A-Za-z0-9._-]{7,127}$/;
function invalid(): never {
  throw new ApiError(422, "invalid_contract");
}
const text = (v: unknown, max = 8192): string => {
  if (v === undefined || v === null) return "";
  if (!str(v, max)) invalid();
  return v;
};
const instant = (v: unknown): string | null => (str(v, 64) && !Number.isNaN(Date.parse(v)) ? v : null);
const list = <T>(v: unknown, f: (x: unknown) => T, max = 64): T[] => {
  if (v === undefined || v === null) return [];
  if (!Array.isArray(v) || v.length > max) invalid();
  return v.map(f);
};
const pairs = (v: unknown): [string, string][] => {
  if (v === undefined || v === null) return [];
  if (!obj(v)) invalid();
  const out = Object.entries(v);
  if (out.length > 8 || !out.every(([k, x]) => str(k, 128) && str(x, 512))) invalid();
  return out as [string, string][];
};
const verdictOf = (v: unknown): ModelVerdict | null =>
  MODEL_VERDICTS.includes(v as ModelVerdict) ? (v as ModelVerdict) : null;

function sourceOf(v: unknown): SourceRef {
  if (!obj(v) || !str(v.call_ref, 256) || !str(v.attempt_ref, 256) || !str(v.observation_digest, 128)) invalid();
  return { call_ref: v.call_ref, attempt_ref: v.attempt_ref, observation_digest: v.observation_digest };
}
/** 결과 한 칸의 사유 코드 목록: 닫힌 목록 코드 · 겹침 없음 · 16개 이하. 제품 사유는 product_ 로, 오라클 사유는 그 밖으로 시작한다 */
function accessCodes(v: unknown, product: boolean): string[] {
  if (!Array.isArray(v) || v.length > 16) invalid();
  const seen = new Set<string>();
  for (const c of v) {
    if (
      !str(c, 64) ||
      !isKnownVerdictReason(c) ||
      !(product ? accessProductCodes : accessOracleCodes).has(c) ||
      seen.has(c)
    )
      invalid();
    seen.add(c);
  }
  return v as string[];
}
const ACCESS_RESULT_KEYS = ["oracle_value", "target_observed", "target_sent", "oracle_reasons", "product_reasons"];
/** E③ 완료 결과에 허용하는 사유만 모은다. report/access_result.go와 같은 집합인지 시험으로 확인한다. */
export const ACCESS_ORACLE_REASON_CODES = [
  "data_no_match",
  "data_nontrivial_match",
  "data_reflection_present",
  "data_template_present",
  "data_unverifiable",
  "expected_access_policy_invalid",
  "expected_access_policy_missing",
  "expected_access_unknown",
  "function_access_denied",
  "function_admin_data_exposed",
  "function_admin_not_normal",
  "function_audit_incomplete",
  "function_data_no_match",
  "function_denied_with_admin_data",
  "function_error_response",
  "function_evidence_unverifiable",
  "function_exception_allows",
  "function_exception_unknown",
  "function_member_allowed",
  "function_member_denied",
  "function_not_read_only",
  "function_public_response",
  "function_template_response",
  "object_access_denied",
  "object_anonymous_owner_data_exposed",
  "object_audit_incomplete",
  "object_data_no_match",
  "object_denied_with_owner_data",
  "object_error_response",
  "object_evidence_unverifiable",
  "object_owner_data_exposed",
  "object_owner_not_normal",
  "object_ownership_contradicted",
  "object_ownership_unverified",
  "object_public_response",
  "object_reflection_present",
  "object_template_response",
  "policy_allows",
  "policy_deny_resolved",
  "read_role_not_stated",
  "read_session_mixed",
  "read_session_unbound",
  "read_subjects_member_verified",
  "role_not_stated",
  "roles_stated_subjects_verified",
  "session_mixed",
  "session_unbound",
  "sharing_or_delegation_allows",
  "sharing_or_delegation_unknown",
  "subject_not_verified",
  "subjects_distinct_verified",
  "subjects_not_distinct",
] as const;
export const ACCESS_PRODUCT_REASON_CODES = [
  "product_admin_function_unusable",
  "product_confirmation_budget_exhausted",
  "product_create_approval_denied",
  "product_create_approval_timeout",
  "product_create_failed",
  "product_create_request_unavailable",
  "product_cross_denial_unverified",
  "product_data_check_contradiction",
  "product_data_check_failed",
  "product_data_encoding_unsupported",
  "product_data_partial_response",
  "product_identity_unverified",
  "product_journal_proof_limit",
  "product_journal_verification_pending",
  "product_owner_marker_unobserved",
  "product_owner_object_unusable",
  "product_request_denied",
  "product_request_result_unknown",
  "product_request_timeout",
  "product_session_expired",
  "product_subjects_identical",
  "product_unprivileged_denial_unverified",
  "product_write_record_unavailable",
] as const;
const accessOracleCodes = new Set<string>(ACCESS_ORACLE_REASON_CODES);
const accessProductCodes = new Set<string>(ACCESS_PRODUCT_REASON_CODES);
function accessResultOf(v: unknown, done: boolean, reason: string): AccessResult | null {
  if (v === undefined || v === null) return null;
  if (!done || !obj(v) || Object.keys(v).some((k) => !ACCESS_RESULT_KEYS.includes(k))) invalid();
  const { oracle_value: value, target_observed: observed, target_sent: sent } = v;
  if (value !== "confirmed" && value !== "allowed" && value !== "suspected" && value !== "undecidable") invalid();
  // 비교 조회를 관찰했으면 보낸 것이다(서버 · 저장소와 같은 규칙)
  if (typeof observed !== "boolean" || typeof sent !== "boolean" || (observed && !sent)) invalid();
  const validReason =
    (reason === "e3_confirmed" && observed && value === "confirmed") ||
    (reason === "e3_allowed" && observed && value === "allowed") ||
    (reason === "e3_access_denied" && observed && value === "undecidable") ||
    (reason === "e3_undecidable" && sent && (value === "suspected" || value === "undecidable")) ||
    ((reason === "e3_recheck_session_expired" || reason === "e3_recheck_unverified") &&
      !observed &&
      sent &&
      value === "undecidable") ||
    (reason === "e3_not_run" && !observed && !sent && value === "undecidable");
  if (!validReason) invalid();
  return {
    oracleValue: value,
    targetObserved: observed,
    targetSent: sent,
    oracleReasons: accessCodes(v.oracle_reasons, false),
    productReasons: accessCodes(v.product_reasons, true),
  };
}
function eventOf(v: unknown): VerificationEvent {
  if (!obj(v) || !PROCESS_STATES.includes(v.process_state as ProcessState) || !str(v.reason, 128)) invalid();
  if (v.verdict !== null && v.verdict !== undefined && !str(v.verdict, 64)) invalid();
  const code = typeof v.verdict === "string" ? v.verdict : null;
  // 판정은 완료된 결과에서만 받는다 — 진행 중 상태에 판정이 붙어 오면 확정처럼 보이지 않게 버린다
  const done = v.process_state === "completed";
  return {
    process_state: v.process_state as ProcessState,
    verdict: done ? verdictOf(code) : null,
    verdictCode: done ? code : null,
    reason: v.reason,
    sources: list(v.sources, sourceOf),
    at: instant(v.at),
    accessResult: accessResultOf(v.access_result, done, v.reason),
  };
}

/**
 * 후속 검토 완료 결과 한 줄(보고서 '재현 검증 근거 (E③)'와 같은 글): 실제 송신 · 비교 조회 관찰 여부, 그 뒤 제품 사유 · 오라클 사유.
 * 값 · 응답 원문은 없다
 */
export function accessResultText(r: AccessResult): string {
  let sent = "대상에 요청을 보내지 못함";
  if (r.targetObserved) sent = "비교 조회까지 관찰함";
  else if (r.targetSent) sent = "요청을 보냈지만 비교 조회까지 가지 못함";
  const reasons = [...r.productReasons, ...r.oracleReasons].map((c) => `${verdictReasonText(c)} (${c})`);
  return reasons.length ? `${sent} / ${reasons.join(" / ")}` : sent;
}
function analysisOf(v: unknown): Analysis | null {
  if (v === undefined || v === null) return null;
  if (!obj(v) || !str(v.digest, 64) || !DIGEST.test(v.digest) || !obj(v.proposal)) invalid();
  const p = v.proposal;
  return {
    digest: v.digest,
    claim: text(p.claim),
    normal_explanation: text(p.normal_explanation),
    business_questions: list(p.business_questions, (q) => text(q, 2048), 4),
    actions: list(p.actions, (a) => {
      if (!obj(a) || !str(a.method, 16) || !str(a.path_hint, 2048)) invalid();
      return {
        purpose: text(a.purpose),
        method: a.method,
        path_hint: a.path_hint,
        ...(a.kind ? { kind: text(a.kind, 64) } : {}),
      };
    }),
    limitations: text(p.limitations),
  };
}
const VERIFIED_REF = /^[0-9a-f]{64}$/;
/** 로그인 준비 칸: 서버가 만들 수 있는 세 모양만 받는다(#689). 학습한 방법은 verified 만 · 종류마다 요청 수 · 준비 칸이 맞아야 한다 */
function authPreparationOf(v: unknown): AuthPreparation | null {
  if (v === undefined || v === null) return null;
  if (!obj(v) || !str(v.method, 16) || !str(v.exact_path, 2048)) invalid();
  const learnedKeys = ["kind", "requests", "trust", "verified_ref", "prep_method", "prep_path", "contrast_requests"];
  const base = { method: v.method as string, exact_path: v.exact_path as string };
  if (v.kind === undefined) {
    if (learnedKeys.some((k) => k in v)) invalid();
    return { ...base, kind: "configured" };
  }
  if (v.trust !== "verified" || typeof v.verified_ref !== "string" || !VERIFIED_REF.test(v.verified_ref)) invalid();
  const contrast = v.contrast_requests;
  if (contrast !== undefined && contrast !== 1 && contrast !== 2 && contrast !== 3) invalid();
  const contrastPart = contrast === undefined ? {} : { contrast_requests: contrast as number };
  if (v.kind === "learned_login/v1") {
    if (v.requests !== 1 || "prep_method" in v || "prep_path" in v) invalid();
    return { ...base, kind: "learned_login/v1", requests: 1, ...contrastPart };
  }
  if (v.kind === "learned_login/v2") {
    if (v.requests !== 2 || v.prep_method !== "GET" || !str(v.prep_path, 2048) || !String(v.prep_path).startsWith("/"))
      invalid();
    return {
      ...base,
      kind: "learned_login/v2",
      requests: 2,
      prep: { method: "GET", path: v.prep_path as string },
      ...contrastPart,
    };
  }
  return invalid();
}

function planOf(v: unknown): LLMPlan | null {
  if (v === undefined || v === null) return null;
  if (!obj(v) || !nat(v.max_requests) || !nat(v.duration_seconds)) invalid();
  const auth = authPreparationOf(v.auth_preparation);
  return {
    actions: list(v.actions, (a) => {
      if (!obj(a) || !str(a.method, 16) || !str(a.exact_path, 2048)) invalid();
      return {
        purpose: text(a.purpose),
        method: a.method,
        exact_path: a.exact_path,
        ...(a.kind ? { kind: text(a.kind, 64) } : {}),
        query: pairs(a.query),
        headers: pairs(a.headers),
      };
    }),
    max_requests: v.max_requests,
    duration_seconds: v.duration_seconds,
    ...(auth ? { auth_preparation: auth } : {}),
    account: typeof v.account_ref === "string" && v.account_ref !== "",
    excluded_paths: list(v.excluded_paths, (x) => text(x, 1024), 256),
    expires_at: instant(v.expires_at),
  };
}
function finalOf(v: unknown): FinalVerdict | null {
  if (v === undefined || v === null) return null;
  if (!obj(v) || !str(v.verdict, 64)) invalid();
  return {
    verdict: verdictOf(v.verdict),
    verdictCode: v.verdict,
    claim: text(v.claim),
    normal_explanation: text(v.normal_explanation),
    reason: text(v.reason),
    limitations: text(v.limitations),
    remediation: text(v.remediation),
    verification_criteria: text(v.verification_criteria),
    sources: list(v.sources, sourceOf),
  };
}
function answerOf(v: unknown): BusinessAnswer {
  if (!obj(v) || !nat(v.question_index) || !str(v.answer, 4096) || !str(v.answered_at, 64)) invalid();
  return {
    question_index: v.question_index,
    question: text(v.question, 2048),
    answer: v.answer,
    answered_at: v.answered_at,
  };
}
function verificationOf(v: unknown, candidate: string): Verification {
  if (!obj(v) || !str(v.id, 20) || !ID.test(v.id) || !str(v.method, 32)) invalid();
  if (v.candidate_id !== undefined && v.candidate_id !== candidate) invalid();
  if (v.plan_digest !== undefined && !(str(v.plan_digest, 64) && DIGEST.test(v.plan_digest))) invalid();
  const latest = eventOf(v.latest);
  // 완료 결과는 접근통제 후속 검토(e3/v1)에만 있다
  if (latest.accessResult && v.method !== ACCESS_REVIEW_METHOD) invalid();
  return {
    id: v.id,
    method: v.method,
    request_key: typeof v.request_id === "string" && REQUEST_KEY.test(v.request_id) ? v.request_id : null,
    requested_at: instant(v.requested_at),
    latest,
    analysis: analysisOf(v.analysis),
    plan: planOf(v.llm_plan),
    plan_digest: typeof v.plan_digest === "string" ? v.plan_digest : null,
    final: finalOf(v.final_verdict),
    answers: list(v.business_answers, answerOf, 8),
  };
}

/** 이력 쪽. 물은 작업 · 후보와 다른 응답은 버린다(다른 후보 결과를 이 상세에 붙이지 않음) */
export function parseVerificationPage(v: unknown, task: string, candidate: string): VerificationPage {
  if (!obj(v) || v.task_id !== task || v.candidate_id !== candidate) invalid();
  if (!str(v.evidence_digest, 64) || !DIGEST.test(v.evidence_digest)) invalid();
  const a = v.automatic;
  const st = v.stored_evidence;
  if (!obj(a) || !str(a.status, 64) || !str(a.reason, 128)) invalid();
  if (!obj(st) || !str(st.state, 64) || !nat(st.observation_count)) invalid();
  const verifications = list(v.verifications, (x) => verificationOf(x, candidate), 200);
  return {
    task_id: v.task_id,
    candidate_id: v.candidate_id,
    evidence_digest: v.evidence_digest,
    automatic: { status: a.status, reason: a.reason },
    stored_evidence: {
      state: st.state,
      observation_count: st.observation_count,
      ...(typeof st.verdict === "string" ? { verdict: st.verdict } : {}),
      ...(typeof st.reason === "string" ? { reason: st.reason } : {}),
    },
    verifications,
    truncated: v.truncated === true,
    next_before: typeof v.next_before === "string" && ID.test(v.next_before) ? v.next_before : null,
    access_class: accessClassOf(v.access_class),
    access_decisive_id: decisiveOf(v.access_decisive_id, verifications),
  };
}

/**
 * 근거 시도 ID. 서버는 끝난(`completed`) e3/v1 요청만 고르므로, 이 쪽 이력에 있는데 그 모양이 아니면 계약 밖이라 받지 않는다
 * (근거가 아닌 시도를 근거로 그리지 않게). 이 쪽에 없는 것은 앞 쪽이라 그대로 둔다
 */
function decisiveOf(v: unknown, rows: readonly Verification[]): string | null {
  if (v === undefined) return null;
  if (typeof v !== "string" || !ID.test(v)) invalid();
  const row = rows.find((r) => r.id === v);
  // 비교 조회까지 관찰하지 못한 완료(결정안 §5)는 근거 시도가 아니다
  if (
    row &&
    (row.method !== ACCESS_REVIEW_METHOD ||
      row.latest.process_state !== "completed" ||
      row.latest.accessResult?.targetObserved === false)
  )
    invalid();
  return v;
}

function base(task: string, candidate: string): string {
  if (!ID.test(task) || !ID.test(candidate)) invalid();
  return `/api/product/tasks/${task}/candidates/${candidate}/verifications`;
}
function actionPath(task: string, candidate: string, verification: string, action: string): string {
  if (!ID.test(verification)) invalid();
  return `${base(task, candidate)}/${verification}/${action}`;
}
const post = (path: string, body: unknown) =>
  apiFetch<unknown>(path, { method: "POST", cache: "no-store", redirect: "error", body: JSON.stringify(body) }, false);

/** 이력 조회(저장 자료만 — 대상 · 모델 송신 없음). before 는 앞 쪽의 next_before */
export async function readVerifications(
  task: string,
  candidate: string,
  before?: string | null,
  signal?: AbortSignal,
): Promise<VerificationPage> {
  const q = before ? `?before=${encodeURIComponent(before)}` : "";
  return parseVerificationPage(
    await apiFetch<unknown>(`${base(task, candidate)}${q}`, { cache: "no-store", redirect: "error", signal }, false),
    task,
    candidate,
  );
}

/** 같은 요청을 다시 보내도 이력이 하나만 생기게 하는 요청 키(서버 형식 [A-Za-z0-9][A-Za-z0-9._-]{7,127}) */
export function newRequestKey(): string {
  const bytes = new Uint8Array(16);
  crypto.getRandomValues(bytes);
  return `ui-${Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("")}`;
}

/** 사용자 선택형 접근통제 후속 검토(프로그램 E③ 확정, 계약 selected-access-review) */
export const ACCESS_REVIEW_METHOD = "e3/v1";
export type SelectedMethod = "llm/v1" | typeof ACCESS_REVIEW_METHOD;

/** 후보 선택(검증 요청). 원본 근거 판본(evidence_digest)이 바뀌었으면 서버가 409 candidate_evidence_changed */
export async function requestVerification(
  task: string,
  candidate: string,
  evidenceDigest: string,
  requestKey: string,
  method: SelectedMethod = "llm/v1",
): Promise<void> {
  await post(base(task, candidate), { request_id: requestKey, evidence_digest: evidenceDigest, method });
}

/** 후속 검토 판정 요약(프로그램 E③) — 모델 판정 딱지와 다른 글 */
export const ACCESS_REVIEW_VERDICT_TEXT: Readonly<Record<string, string>> = {
  confirmed: "확정 / 프로그램(E③)",
  negative: "정책상 허용 / 프로그램(E③)",
  insufficient: "판단 불가 / 근거 부족",
};
/** 업무 질문 답(질문 번호는 1부터) */
export async function answerQuestion(
  task: string,
  candidate: string,
  verification: string,
  analysisDigest: string,
  index: number,
  answer: string,
): Promise<void> {
  await post(actionPath(task, candidate, verification, "answers"), {
    analysis_digest: analysisDigest,
    question_index: index,
    answer,
  });
}
/** 실행 계획 만들기. 저장 관찰만으로 평가할 수 있으면 서버가 409 stored_evidence_assessment_pending — 이력에서 진행을 본다 */
export async function makePlan(task: string, candidate: string, verification: string, analysisDigest: string) {
  await post(actionPath(task, candidate, verification, "plan"), { analysis_digest: analysisDigest });
}
/** 계획 승인 · 거부(계획 판본에 묶음) */
export async function decidePlan(
  task: string,
  candidate: string,
  verification: string,
  planDigest: string,
  decision: "approved" | "rejected",
) {
  await post(actionPath(task, candidate, verification, "decision"), { plan_digest: planDigest, decision });
}
/** 취소. 계획이 있으면 그 판본을 같이 보낸다(실제 송신과 겹칠 수 있어 부른 뒤 이력을 다시 읽는다) */
export async function cancelVerification(
  task: string,
  candidate: string,
  verification: string,
  planDigest: string | null,
) {
  await post(actionPath(task, candidate, verification, "cancel"), planDigest ? { plan_digest: planDigest } : {});
}

/** 아직 끝나지 않은 상태(이 동안 몇 초마다 다시 읽는다) */
export const ACTIVE_STATES: readonly ProcessState[] = [
  "requested",
  "checking_stored_evidence",
  "approved",
  "running",
  "evidence_ready",
  "assessing",
];
/** 운영자 입력을 기다리는 상태 */
export const WAITING_STATES: readonly ProcessState[] = ["analysis_ready", "awaiting_approval"];
export const isOpen = (s: ProcessState) => ACTIVE_STATES.includes(s) || WAITING_STATES.includes(s);
/** 서버가 받는 취소 상태(llm/v1, server/candidate_verification_cancel.go) — 저장 관찰 평가 중 assessing 은 서버가 다시 가린다 */
export const CANCELABLE: readonly ProcessState[] = [
  "requested",
  "checking_stored_evidence",
  "analysis_ready",
  "awaiting_approval",
  "assessing",
  "approved",
  "running",
];

export const STATE_TEXT: Readonly<Record<ProcessState, string>> = {
  requested: "요청됨",
  checking_stored_evidence: "저장 근거 확인 중",
  analysis_ready: "분석 준비됨",
  awaiting_approval: "계획 승인 대기",
  approved: "승인됨",
  rejected: "계획 거부됨",
  running: "검증 요청 보내는 중",
  evidence_ready: "근거 모음",
  assessing: "모델 판정 중",
  completed: "완료",
  failed: "실패",
  cancelled: "취소됨",
  expired: "만료",
};
/** 모델 판정 딱지(계약: 관찰 확인됨 · 모델 판정 / 아님 · 모델 판정) — 프로그램 확정과 다른 글 */
export const VERDICT_TEXT: Readonly<Record<ModelVerdict, string>> = {
  model_supported: "관찰 확인됨 / 모델 판정",
  model_refuted: "아님 / 모델 판정",
  insufficient: "판단 불가 / 근거 부족",
};
export const REASON_TEXT: Readonly<Record<string, string>> = {
  selected_by_user: "운영자가 검증을 요청함",
  analysis_started: "모델 분석을 시작함",
  analysis_available: "모델 분석이 준비됨",
  action_approval_required: "새 요청 계획에 승인이 필요함",
  user_approved: "운영자가 계획을 승인함",
  user_rejected: "운영자가 계획을 거부함",
  user_cancelled: "운영자가 취소함",
  execution_started: "승인한 요청을 보내는 중",
  final_model_started: "모델이 근거를 대조하는 중",
  stored_final_model_started: "저장된 관찰로 모델이 판정하는 중",
  model_evidence_checked: "새로 보낸 요청의 관찰로 판정함",
  stored_model_evidence_checked: "저장된 관찰로 판정함(새 요청 없음)",
  final_model_interrupted: "모델 판정이 끊김(자동으로 다시 보내지 않음)",
  final_model_unavailable: "모델 판정을 할 수 없음",
  final_model_timeout: "모델 판정 시간 상한에 닿음",
  plan_expired: "계획 승인 기한이 지남",
  sealed_observations_available: "보낸 요청의 관찰을 봉인해 판정을 준비함",
  analysis_unavailable: "모델 분석을 할 수 없음",
  analysis_interrupted: "모델 분석이 끊김(자동으로 다시 보내지 않음)",
  analysis_timeout: "모델 분석 시간 상한에 닿음",
  budget_unavailable: "설치 예산이 남지 않음",
  candidate_execution_unavailable: "검증 실행을 시작하지 못함",
  candidate_execution_cancelled: "검증 실행이 취소됨",
  candidate_execution_timeout: "검증 실행 시간이 지남",
  // 시험 계정 붙은 후보의 실행 단계(6) 실패 사유(서버 candidateLLMExecutionFailureReason · 계약 selected-candidate-learned-login.md §7).
  // 로그인 결과 불명 · 미해결은 자동으로 다시 보내지 않는다(규칙: 결과 불명 쓰기 재송신 금지)
  candidate_auth_preparation_changed: "승인 뒤 로그인 준비(방법 / 자격 판)가 바뀌어 보내지 않음",
  candidate_auth_failed: "시험 계정 로그인이 실패함",
  candidate_auth_endpoint_rejected: "로그인 경로가 없거나 그 메서드를 받지 않음(404 / 405, 연속 실패에 세지 않음)",
  candidate_auth_result_unknown: "시험 계정 로그인 결과를 알 수 없음(자동으로 다시 보내지 않음)",
  candidate_auth_not_sent: "시험 계정 로그인 요청을 보내지 못함",
  candidate_login_in_progress: "같은 계정의 다른 검증 로그인이 진행 중이라 보내지 않음",
  candidate_login_unresolved: "앞선 검증 로그인의 결과를 남기지 못해 이 계정으로 보내지 않음",
  candidate_first_read_denied: "로그인 뒤 첫 읽기가 막혀(401 / 403) 남은 요청을 보내지 않음",
  candidate_first_read_login_page: "로그인 뒤 첫 읽기가 로그인 화면으로 돌아가 남은 요청을 보내지 않음",
  candidate_first_read_login_redirect:
    "로그인 뒤 첫 읽기가 로그인 화면 경로로 리다이렉트돼 남은 요청을 보내지 않음(이번 시도에서 로그인 실패 신호 관찰)",
  candidate_auth_unconfirmed: "로그인 뒤 첫 읽기에서 그 계정 세션을 확인하지 못해 남은 요청을 보내지 않음",
  // 승인한 요청은 다 보냈지만 인증 대조가 서지 않음(계약 selected-candidate-learned-login.md §6). 받은 응답 참조만 남고 판정은 없다
  candidate_auth_contrast_missing: "이번 실행에서는 인증을 확인하지 못함(받은 응답만 기록, 모델 판정 없음)",
  // 9칸-2a(#1027): 이 이름이 단계 사유로 남는 곳은 9칸-2a 전에 승인한 계정 붙은 계획의 실행 단계(6) 종료뿐이다. 그때는
  // 분석 · 계획 · 승인이 이미 있었으므로 '검증하지 않음'이 아니라 승인한 요청을 보내지 않았다는 범위로 쓴다(#1028 동찬 리뷰 P2)
  candidate_account_verification_unavailable: "시험 계정이 붙은 후보라 승인한 요청을 보내지 않음",
  selected_verification_required: "처음 진단: 검토 필요",
  // 객체 수준(수평)과 기능 수준(관리자 · 일반 회원 비교, D1) 판정 모두에 쓰는 문구다
  e3_confirmed: "프로그램 확정 단계가 정책상 허용되지 않은 계정의 실제 데이터 접근을 확인함",
  e3_allowed: "프로그램 확정 단계에서 그 접근이 정책상 허용된 범위로 확인됨",
  e3_access_denied: "프로그램 비교에서 일반 회원 접근이 거부로 관찰됨(취약점 없음 확정은 아님)",
  e3_undecidable: "프로그램 확정 단계가 끝났지만 판단에 필요한 근거가 모자람",
  e3_not_run: "확정 단계가 돌지 못함(조건 / 계정 / 대상 상태)",
  e3_candidate_unlinked: "후보가 정책 선언 종류와 이어지지 않아 이 후보 판정이 없음",
  // B 거부 뒤 신원 재확인 실패는 거부 원인을 몰라 판정을 바꾸지 않는다(#1103 리뷰 2026-12-05)
  e3_recheck_session_expired: "비교 계정 접근 거부 뒤 신원 재확인이 세션 만료로 실패해 앞선 판정 유지",
  e3_recheck_unverified: "비교 계정 접근 거부 뒤 신원을 다시 확인하지 못해 앞선 판정 유지",
  execution_failed: "후속 실행을 마치지 못함(자동으로 다시 보내지 않음)",
  execution_interrupted: "후속 실행이 끊김(자동으로 다시 보내지 않음)",
  approval_mode_unsupported:
    "원본 회차의 승인 방식으로 재현 검증을 시작할 수 없음(사용자 승인 회차는 읽기 비교만 가능하며 표식 확정은 제외)",
  reset_confirmation_missing: "지난 확정 단계 쓰기의 초기화 확인이 필요해 시작하지 않음",
  previous_markers_present: "지난 확정 단계 시험 객체가 남아 있어 시작하지 않음",
  reset_state_unavailable: "대상 초기화 상태를 읽지 못해 시작하지 않음",
  independent_observation_missing: "독립된 관찰이 없음",
};
/** 동작 실패 코드(오류 본문 {"error": code}) → 사람이 읽는 글 */
export const ERROR_TEXT: Readonly<Record<string, string>> = {
  verification_already_pending: "이 후보에 끝나지 않은 검증 요청이 이미 있어요.",
  candidate_evidence_changed: "후보 근거가 바뀌었어요. 다시 읽은 뒤 요청해 주세요.",
  idor_requires_e3: "IDOR 후보는 확정 단계(E③)에서 판정해요.",
  access_control_requires_e3: "접근통제 후보는 프로그램 확정(E③)에서만 판정해요. 모델 검증으로 넘기지 않아요.",
  // 재현 검증 세션(llm/v2, #1238)은 선택 검증이 필요하다고 남은 후보만 받는다. 문구 초안(재상 확인 대기)
  candidate_session_not_applicable: "이 후보는 재현 검증 세션 대상이 아니에요(선택 검증이 필요한 후보만 받아요).",
  access_kind_ambiguous: "객체 수준과 기능 수준 표기가 함께 있어 검증 경로를 정할 수 없어요(확인되지 않음).",
  access_review_not_applicable:
    "이 후보는 접근통제(객체 / 기능 권한) 후보가 아니라 프로그램 확정으로 재현할 수 없어요.",
  selected_verification_method_required: "이 점검은 선택 검증 대상 회차가 아니에요.",
  diagnosis_not_completed: "끝까지 마감된 점검(정상 완료 또는 중지)만 검증할 수 있어요.",
  analysis_changed: "모델 분석 판본이 바뀌었어요. 다시 읽어 주세요.",
  analysis_not_ready: "분석이 아직 준비되지 않았어요.",
  business_answer_conflict: "이 질문엔 이미 다른 답이 저장돼 있어요.",
  stored_evidence_assessment_pending: "저장된 관찰만으로 판정할 수 있어 새 요청 계획 없이 판정을 진행해요.",
  verification_plan_changed: "계획 판본이 바뀌었어요. 다시 읽은 뒤 결정해 주세요.",
  verification_plan_expired: "계획 승인 기한이 지났어요.",
  verification_already_decided: "이미 결정된 계획이에요.",
  verification_cancel_unavailable: "지금 상태에서는 취소할 수 없어요.",
  verification_scope_denied: "이 점검의 검증 권한이 없어요.",
  analysis_schedule_unavailable: "모델 분석을 예약하지 못했어요(설치 예산 / 모델 설정을 확인해 주세요).",
  // 계획 만들기 · 승인 · 실행 다시 시작의 409 다. 이 버튼은 모델 분석이 끝난 뒤에만 보이고 원래 점검의 대상 요청도 이미 있으므로,
  // 막은 범위를 이 동작이 새로 만들 대상 요청 · 모델 판정으로 좁혀 적는다(#1028 동찬 리뷰 P2)
  candidate_account_verification_unavailable:
    "시험 계정이 붙은 후보는 모델 로그인이 연결되기 전까지 실행 계획을 만들거나 승인할 수 없어요. 이 동작으로 대상에 새로 보낸 요청이나 모델 판정은 없어요. 이미 끝난 모델 분석과 원래 점검 기록은 그대로예요.",
  // 아래 넷은 계획 만들기(분석 뒤)에서 받는다. 계획 API 는 대상 · 모델에 보내지 않으므로 이 동작의 송신만 없다고 적는다(#1028 P2)
  candidate_action_method_unsupported:
    "모델 분석이 읽기(GET / HEAD) 밖의 요청을 제안해서 실행 계획을 만들지 않았어요. 이 검증은 지금 읽기 요청만 보내요. 이 동작으로 대상에 새로 보낸 요청이나 모델 판정은 없어요.",
  candidate_action_plan_unavailable:
    "모델 분석의 제안을 지금 대상 승인 범위 안의 실행 계획으로 만들 수 없어요. 이 동작으로 대상에 새로 보낸 요청이나 모델 판정은 없어요.",
  candidate_original_observation_unavailable:
    "원래 점검의 봉인된 관찰을 읽지 못해 실행 계획을 만들지 않았어요. 이 동작으로 대상에 새로 보낸 요청이나 모델 판정은 없어요.",
  // 학습한 로그인 방법을 이번 검증에 쓸 수 없음(§2 · §7). 세부 사유는 오류 본문 reason → LEARNED_LOGIN_REASON_TEXT(errorText)
  candidate_learned_login_unusable:
    "학습한 로그인 방법을 이번 검증에 쓸 수 없어 실행 계획을 만들지 않았어요. 이 동작으로 대상에 새로 보낸 요청이나 모델 판정은 없어요.",
  candidate_auth_preparation_unavailable:
    "시험 계정의 대상 로그인 방식을 읽지 못해 실행 계획을 만들지 않았어요. 이 동작으로 대상에 새로 보낸 요청이나 모델 판정은 없어요.",
  // 후보 선택: 같은 요청 키에 다른 방식의 검증 요청이 이미 기록됨(화면은 요청마다 새 키를 만든다)
  verification_request_conflict: "같은 요청 키로 다른 검증 요청이 이미 기록돼 있어요. 다시 읽은 뒤 요청해 주세요.",
};
/**
 * candidate_learned_login_unusable 의 세부 사유(서버 learnedlogin.Reason · 선택 로그인 예약 사유, 계약 §2 · §7). 값은 없다.
 * 모르는 사유는 코드를 붙이지 않고 일반 문구만 보인다.
 */
export const LEARNED_LOGIN_REASON_TEXT: Readonly<Record<string, string>> = {
  learned_login_none: "학습한 로그인 방법이 없음",
  learned_login_sibling_ambiguous: "같은 대상 다른 계정의 검증된 로그인 방법이 서로 달라 고르지 못함",
  learned_login_record_invalid: "로그인 방법 기록을 확인하지 못함",
  learned_login_target_changed: "대상 승인이 바뀜",
  learned_login_credential_changed: "시험 계정 자격이 바뀜",
  learned_login_format_unsupported: "지원하지 않는 로그인 요청 모양",
  learned_login_input_unavailable: "로그인 입력 칸을 확인하지 못함",
  learned_login_prep_unavailable: "로그인 준비 요청을 쓸 수 없음",
  learned_login_prep_field_missing: "로그인 준비 응답에 필요한 칸이 없음",
  learned_login_scope_denied: "로그인 경로가 대상 승인 범위 밖",
  login_attempts_exhausted:
    "같은 계정 로그인이 연달아 3번 실패하거나 결과 불명으로 끝나 이번 회차에는 더 시도하지 않음",
  // #1135 탐색 · 진단 규칙과 같이 계정마다 센다. 선택 실행은 실행마다 회차가 새로 서므로 실행을 넘어 쌓고, 고정된 학습 로그인
  // 경로가 바뀌면 새로 센다(계약 selected-candidate-learned-login §2)
  login_endpoint_rejections_exhausted:
    "같은 계정 로그인이 이 로그인 경로에서 404 / 405(경로 없음 / 메서드 거절)를 10번 받아 새 계획을 만들지 않음(로그인 경로가 바뀌면 다시 셈)",
  learned_login_result_unknown: "앞선 학습 로그인 결과를 알 수 없음",
  learned_login_rejected: "앞선 학습 로그인이 거절됨",
  learned_login_session_not_found: "앞선 학습 로그인에서 세션을 찾지 못함",
  learned_login_auth_unconfirmed: "앞선 학습 로그인의 인증을 확인하지 못함",
  learned_login_budget_exhausted: "로그인에 쓸 요청 몫이 없음",
  learned_login_not_sent: "앞선 학습 로그인 요청을 보내지 못함",
  learned_login_credential_unavailable: "시험 계정 자격을 읽지 못함",
  learned_login_transport_unverified: "학습한 방법의 전송 방식을 검증하지 못함",
  learned_login_unverified: "학습한 방법이 아직 검증되지 않음 / 검증된 방법만 씀",
  learned_login_verification_unavailable: "방법이 검증된 시점을 확인하지 못함",
  candidate_login_in_progress: "같은 계정의 다른 검증 로그인이 진행 중",
  candidate_login_unresolved: "앞선 검증 로그인의 결과를 남기지 못함",
};
export const errorText = (e: unknown): string => {
  if (!(e instanceof ApiError)) return "요청을 보내지 못했어요(연결 실패).";
  if (e.message === "candidate_learned_login_unusable" && e.reason && LEARNED_LOGIN_REASON_TEXT[e.reason])
    return `학습한 로그인 방법을 이번 검증에 쓸 수 없어 실행 계획을 만들지 않았어요(사유: ${LEARNED_LOGIN_REASON_TEXT[e.reason]}). 이 동작으로 대상에 새로 보낸 요청이나 모델 판정은 없어요.`;
  return ERROR_TEXT[e.message] ?? `요청이 거절됐어요 (HTTP ${e.status} / ${e.message})`;
};
