// 후보별 접근통제 정책 확인 seam (계약 docs/contracts/access-policy-confirmation.md §6, 서버
// cmd/first-controlled-diagnosis/product_candidate_access_policy.go).
//   GET  /api/tasks/{task}/candidates/{id}/access-policy
//   POST 같은 경로 {"evidence_digest","choice","note"?,"read_only"?,"supersedes"?}
//   POST /api/tasks/{task}/candidates/{id}/access-review-spec {"evidence_digest","identity"?,"object"?} — 선언 없이 도는 재현 검증의
//        비교 기준(검토 명세, 계약 selected-access-review §4-3) 운영자 답
// 서버가 만들 수 있는 모양만 받는다(하나라도 어긋나면 응답 전체를 받지 않음). 정책 답변은 송신 승인도 취약점 확정도 아니다 —
// '정책 확인 필요'·'정책 미확인'은 판정이 아니라 검토 상태다.

import { apiFetch } from "@/lib/diagnosis/api";

export const ACCESS_POLICY_FORMAT = "jindo.candidate-access-policy/v1";

export type AccessPolicyKind = "object" | "function";
export type AccessPolicyStatus =
  | "not_access_control"
  // 객체 · 기능 수준 표기가 함께 있어 판정기를 고를 수 없는 접근통제 후보(종류 없음, 검증 경로 없음 — 확인되지 않음)
  | "kind_ambiguous"
  | "observation_unavailable"
  // 객체 수준 후보인데 그 호출에 등록된 시험 계정 세션으로 다른 계정 값을 실은 요청이 없음(자동 검증 경로 없음 — 수동 검토)
  | "cross_account_reference_absent"
  // 기능 수준 후보인데 그 호출에 주장한 요청이 없음 / 있지만 하나도 2xx가 아님(성공 근거 없음 — 수동 검토)
  | "function_claim_absent"
  | "function_claim_unsuccessful"
  // 원본 관찰이 조회(GET)가 아님 — 후속 검토는 조회만 비교해 정책을 답해도 열리지 않음(#1190, 질문 없이 수동 검토)
  | "outside_read_scope"
  | "policy_needed"
  | "policy_unknown"
  | "policy_available";
export type AccessPolicyMissing =
  | "policy_unresolved"
  | "account_role_unconfirmed"
  | "followup_review_not_available"
  // 원본 관찰은 있지만 조회(GET)가 아니어서 후속 검토가 다루지 않음(outside_read_scope에만)
  | "followup_read_only"
  // 사용자 선택형 후속 검토(e3/v1) 대기 사유(계약 selected-access-review §2). 대기는 판정이 아니다
  | "policy_not_owner_only"
  | "policy_conflict"
  | "declaration_missing"
  | "declaration_type_unmatched"
  // 선언 없이 도는 재현 검증의 비교 기준(검토 명세)이 아직 다 정해지지 않음(계약 selected-access-review §4-3)
  | "review_spec_needed"
  | "accounts_unconfirmed"
  | "write_consent_missing"
  | "target_not_approved"
  // 선언 재사용으로 돈 후속 검토가 세션 없는 요청에도 열려 정책 질문을 다시 엶(결정안 unauthenticated-owner-data-decision §3-4)
  | "anonymous_open_policy_needed"
  // 기능 수준(BFLA) 읽기 전용 수직 비교(사용자 결정 D1, 계약 selected-access-review §5) 대기 사유
  | "function_not_read_only"
  // 정책 답의 관리자 전용 데이터 위치가 이 후보의 원본 응답 구조에 없음(R4)
  | "function_data_path_unobserved"
  | "policy_not_admin_only"
  | "admin_account_missing"
  | "function_path_unsupported";

export type AccessPolicyObservation = {
  method: string;
  path: string;
  template: string;
  authContext: string;
  accountLabel: string | null;
  accountRole: "member" | "admin" | null;
  roleReconfirmRequired: boolean;
  statusCode: number;
};
export type AccessPolicy = {
  id: string;
  digest: string;
  choice: string;
  note: string;
  /** 운영자가 이 기능을 조회 전용(데이터 · 설정을 바꾸지 않음)이라고 진술했는지(기능 수준만) */
  readOnly: boolean;
  statedBy: string;
  statedAt: string;
  supersedes: string | null;
  reused: boolean;
  /** 운영자가 확인한 관리자 전용 데이터 위치(기능 수준, R4). 빈 값이면 응답 본문 전체를 비교 */
  dataPath: string;
};
/** 원본 관찰을 못 고른 까닭(서버 candidateverify.PreparationGaps, 작업 73 A3). 상태 observation_unavailable 에만 붙는다 */
export type AccessPolicyObservationGap = "call_shared" | "claim_absent" | "response_failed" | "account_unattributed";

export const ACCESS_POLICY_GAP_TEXT: Record<AccessPolicyObservationGap, string> = {
  call_shared: "같은 요청 근거 후보 여럿 / 원본 요청 못 정함",
  claim_absent: "근거로 든 요청 없음",
  response_failed: "응답 못 받음 또는 5xx",
  account_unattributed: "성공(2xx) / 시험 계정 확인 못 함",
};
const OBSERVATION_GAPS = Object.keys(ACCESS_POLICY_GAP_TEXT) as AccessPolicyObservationGap[];

export type CandidateAccessPolicy = {
  candidateId: number;
  evidenceDigest: string;
  status: AccessPolicyStatus;
  kind: AccessPolicyKind | null;
  observation: AccessPolicyObservation | null;
  policy: AccessPolicy | null;
  verificationReady: boolean;
  missing: AccessPolicyMissing[];
  /** 기능 수준 후보의 관리자 전용 데이터 위치 후보(R4, 원본 응답 구조에서 서버가 고름, 값 없음) */
  dataPaths: string[];
  /** 원본 관찰을 못 고른 까닭(관찰 없음일 때만, 모르면 null) */
  observationGap: AccessPolicyObservationGap | null;
  /** 선언 없이 도는 재현 검증의 비교 기준(검토 명세). 이 칸이 없는 서버 · 조회 관찰 없는 후보는 null */
  reviewSpec: ReviewSpec | null;
};

/** 검토 명세 칸 출처: 모델 제안을 원래 점검 응답과 대조해 받음 · 운영자 답 · 다른 후보에서 답한 신원을 다시 씀 */
export type ReviewSpecOrigin = "model_checked" | "operator" | "operator_reused";
export type ReviewSpecIdentity = { path: string; subjectIdPath: string };
export type ReviewSpecObject = {
  readPathTemplate: string;
  idQuery: string;
  ownerPath: string;
  ownerOnlyFields: string[];
};
export type ReviewSpec = {
  /** declaration: 이전 선언으로 돎(묻지 않음) · proposing: 모델이 찾는 중 · needs_answer: 운영자 답 필요 · ready: 다 참 */
  status: "declaration" | "proposing" | "needs_answer" | "ready";
  identity: (ReviewSpecIdentity & { origin: ReviewSpecOrigin }) | null;
  object: (ReviewSpecObject & { origin: ReviewSpecOrigin }) | null;
  proposal: {
    state: "checked" | "model_output_invalid" | "model_unavailable";
    identity: ReviewSpecIdentity | null;
    object: ReviewSpecObject | null;
    identityAccepted: boolean;
    objectAccepted: boolean;
    rejected: string[];
  } | null;
  questions: { field: "identity" | "object"; text: string }[];
  choices: { identityPaths: string[]; fields: string[] };
};

/** 선택지(계약 §3). 서버가 종류별로 같은 목록을 검사한다 */
export const ACCESS_POLICY_CHOICES: Record<AccessPolicyKind, ReadonlyArray<readonly [string, string]>> = {
  object: [
    ["owner_only", "소유자만 볼 수 있어요"],
    ["same_org", "같은 조직의 사용자도 볼 수 있어요"],
    ["delegated", "지정된 관리자 또는 위임받은 사용자도 볼 수 있어요"],
    ["public", "누구나 볼 수 있는 정보예요"],
    ["other", "다른 정책이 적용돼요"],
    ["unknown", "잘 모르겠어요"],
  ],
  function: [
    ["admin_only", "관리자만 사용할 수 있어요"],
    ["role_specific", "특정 역할의 일반 회원도 사용할 수 있어요"],
    ["any_authenticated", "로그인한 모든 사용자가 사용할 수 있어요"],
    ["public", "누구나 사용할 수 있어요"],
    ["other", "다른 정책이 적용돼요"],
    ["unknown", "잘 모르겠어요"],
  ],
};

export function accessPolicyQuestion(kind: AccessPolicyKind, o: AccessPolicyObservation): string {
  return kind === "object"
    ? `이 ${o.method} ${o.template} 객체는 정상적으로 누가 볼 수 있어야 하나요?`
    : `이 ${o.method} ${o.template} 기능을 정상적으로 사용할 수 있는 사용자는 누구인가요?`;
}

export const ACCESS_POLICY_MISSING_TEXT: Record<AccessPolicyMissing, string> = {
  policy_unresolved: "정책이 확인되지 않았거나 범위가 정해지지 않음",
  account_role_unconfirmed: "요청 계정의 역할이 확인되지 않음",
  followup_review_not_available: "원본 관찰이 없어 재현 검증을 할 수 없음",
  followup_read_only: "조회(GET)가 아닌 요청이라 재현 검증(조회 한정)을 할 수 없음",
  policy_not_owner_only: "확인한 정책이 '소유자만'이 아니라 수평 확정 대상이 아님",
  policy_conflict: "확인한 정책과 정책 선언의 공유 규칙이 다름",
  declaration_missing: "이 대상에 유효한 정책 선언이 없음",
  review_spec_needed: "비교 기준(신원 확인 경로 / 주인 칸)이 아직 정해지지 않음",
  declaration_type_unmatched: "후보 경로와 맞는 정책 선언 종류가 하나로 정해지지 않음",
  accounts_unconfirmed: "확정에 쓸 두 시험 계정이 일반 회원으로 확인되지 않음",
  write_consent_missing: "대상 등록에 시험 객체 생성(쓰기) 동의 / 초기화 가능 표시가 없음",
  target_not_approved: "대상 승인이 유효하지 않음",
  anonymous_open_policy_needed: "로그인 없이도 열려요 — 이 경로의 정책을 다시 정해 주세요",
  function_not_read_only: "이 기능이 조회 전용인지 확인되지 않음(조회 전용 기능만 비교함)",
  function_data_path_unobserved:
    "확인한 관리자 전용 데이터 위치가 이 후보의 원본 응답 구조에 없음(위치를 다시 골라 주세요)",
  policy_not_admin_only: "확인한 정책이 '관리자만'이 아니라 권한 비교 대상이 아님",
  admin_account_missing: "관리자로 등록된 시험 계정이 없음",
  function_path_unsupported:
    "조회(GET) 기능 하나로 정해지지 않는 요청이라 비교할 수 없음(쿼리 원문이 기록되지 않았거나 표준 모양이 아닌 경우 포함)",
};

export class AccessPolicyShapeError extends Error {}

const obj = (v: unknown): v is Record<string, unknown> => !!v && typeof v === "object" && !Array.isArray(v);
const keysWithin = (v: Record<string, unknown>, keys: readonly string[]) =>
  Object.keys(v).every((k) => keys.includes(k));
const STATUSES: readonly AccessPolicyStatus[] = [
  "not_access_control",
  "kind_ambiguous",
  "observation_unavailable",
  "cross_account_reference_absent",
  "function_claim_absent",
  "function_claim_unsuccessful",
  "outside_read_scope",
  "policy_needed",
  "policy_unknown",
  "policy_available",
];
const MISSING: readonly AccessPolicyMissing[] = [
  "policy_unresolved",
  "account_role_unconfirmed",
  "followup_review_not_available",
  "followup_read_only",
  "policy_not_owner_only",
  "policy_conflict",
  "declaration_missing",
  "declaration_type_unmatched",
  "review_spec_needed",
  "accounts_unconfirmed",
  "write_consent_missing",
  "target_not_approved",
  "anonymous_open_policy_needed",
  "function_not_read_only",
  "function_data_path_unobserved",
  "policy_not_admin_only",
  "admin_account_missing",
  "function_path_unsupported",
];
const DIGEST = /^[0-9a-f]{64}$/;
// ap-…: 정책 저널 판, decl-…: 지금 확정 선언의 owner_only 재사용(저널 판이 아니어서 바꿀 때 supersedes로 보내지 않음)
const POLICY_ID = /^(ap|decl)-[0-9a-f]{32}$/;
const STRUCTURED: Readonly<Record<AccessPolicyKind, Readonly<Record<string, Readonly<Record<string, string>>>>>> = {
  object: {
    owner_only: { expected_access: "owner_only", sharing: "resolved_none" },
    same_org: { expected_access: "shared_scope", sharing: "unresolved" },
    delegated: { expected_access: "shared_scope", sharing: "unresolved" },
    public: { expected_access: "public", sharing: "not_applicable" },
    other: { expected_access: "unknown", sharing: "unresolved" },
    unknown: { expected_access: "unknown", sharing: "unresolved" },
  },
  function: {
    admin_only: { member_access: "deny", exception: "resolved_none" },
    role_specific: { member_access: "unknown", exception: "unknown" },
    any_authenticated: { member_access: "allow", exception: "resolved_none" },
    public: { member_access: "allow", exception: "resolved_none" },
    other: { member_access: "unknown", exception: "unknown" },
    unknown: { member_access: "unknown", exception: "unknown" },
  },
};
const fail = (w: string): never => {
  throw new AccessPolicyShapeError(w);
};
const text = (v: unknown, max: number): string => (typeof v === "string" && v.length <= max ? v : fail("text"));

function observation(v: unknown): AccessPolicyObservation | null {
  if (v === null) return null;
  const keys = [
    "method",
    "path",
    "template",
    "auth_context",
    "account_label",
    "account_role",
    "role_reconfirm_required",
    "status_code",
  ];
  if (!obj(v) || !keysWithin(v, keys)) return fail("observation");
  const role = v.account_role ?? null;
  if (role !== null && role !== "member" && role !== "admin") return fail("role");
  if (v.role_reconfirm_required !== undefined && typeof v.role_reconfirm_required !== "boolean")
    return fail("role_reconfirm");
  if (typeof v.status_code !== "number" || !Number.isSafeInteger(v.status_code) || v.status_code < 0)
    return fail("status");
  return {
    method: text(v.method, 16),
    path: v.path === undefined ? "" : text(v.path, 2048),
    template: v.template === undefined ? "" : text(v.template, 2048),
    authContext: v.auth_context === undefined ? "" : text(v.auth_context, 64),
    accountLabel: v.account_label === undefined ? null : text(v.account_label, 32),
    accountRole: role as "member" | "admin" | null,
    roleReconfirmRequired: v.role_reconfirm_required === true,
    statusCode: v.status_code,
  };
}

export function parseCandidateAccessPolicy(raw: unknown, kindChoices = ACCESS_POLICY_CHOICES): CandidateAccessPolicy {
  const keys = [
    "format",
    "candidate_id",
    "evidence_digest",
    "status",
    "kind",
    "observation",
    "policy",
    "verification_ready",
    "missing",
    "data_paths",
    "observation_gap",
    "review_spec",
  ];
  if (!obj(raw) || !keysWithin(raw, keys) || raw.format !== ACCESS_POLICY_FORMAT) return fail("envelope");
  if (typeof raw.candidate_id !== "number" || !Number.isSafeInteger(raw.candidate_id) || raw.candidate_id <= 0)
    return fail("id");
  if (typeof raw.evidence_digest !== "string" || !DIGEST.test(raw.evidence_digest)) return fail("digest");
  const status = raw.status as AccessPolicyStatus;
  if (!STATUSES.includes(status)) return fail("status");
  const kind = raw.kind ?? null;
  if (kind !== null && kind !== "object" && kind !== "function") return fail("kind");
  if ((status === "not_access_control" || status === "kind_ambiguous") !== (kind === null)) return fail("kind_status");
  if (!Array.isArray(raw.missing) || !raw.missing.every((m) => MISSING.includes(m as AccessPolicyMissing)))
    return fail("missing");
  if (typeof raw.verification_ready !== "boolean") return fail("ready");
  let policy: AccessPolicy | null = null;
  if (raw.policy !== null) {
    const p = raw.policy;
    const pk = [
      "id",
      "digest",
      "choice",
      "note",
      "read_only",
      "structured",
      "stated_by",
      "stated_at",
      "supersedes",
      "reused",
      "data_path",
    ];
    if (!obj(p) || !keysWithin(p, pk) || kind === null) return fail("policy");
    const choice = text(p.choice, 32);
    if (!kindChoices[kind].some(([v]) => v === choice)) return fail("choice");
    if (typeof p.id !== "string" || !POLICY_ID.test(p.id) || typeof p.digest !== "string" || !DIGEST.test(p.digest))
      return fail("policy_id");
    if (typeof p.reused !== "boolean") return fail("reused");
    // 조회 전용 진술은 기능 수준 정책에만 있다(서버는 거짓이면 칸을 뺀다)
    if (p.read_only !== undefined && (p.read_only !== true || kind !== "function")) return fail("read_only");
    // 관리자 전용 데이터 위치(R4)도 기능 수준 정책에만 있다
    if (
      p.data_path !== undefined &&
      (kind !== "function" || typeof p.data_path !== "string" || !validDataPath(p.data_path))
    )
      return fail("data_path");
    const expected = STRUCTURED[kind][choice];
    if (!obj(p.structured)) return fail("structured");
    const structured = p.structured;
    if (
      !keysWithin(structured, Object.keys(expected)) ||
      Object.keys(structured).length !== Object.keys(expected).length ||
      Object.entries(expected).some(([key, value]) => structured[key] !== value)
    )
      return fail("structured");
    if ((choice === "unknown") !== (status === "policy_unknown")) return fail("policy_status");
    policy = {
      id: p.id,
      digest: p.digest,
      choice,
      note: p.note === undefined ? "" : text(p.note, 2000),
      readOnly: p.read_only === true,
      statedBy: text(p.stated_by, 64),
      statedAt: text(p.stated_at, 64),
      supersedes: p.supersedes === undefined ? null : text(p.supersedes, 64),
      reused: p.reused === true,
      dataPath: typeof p.data_path === "string" ? p.data_path : "",
    };
  }
  if ((status === "policy_available" || status === "policy_unknown") !== (policy !== null))
    return fail("policy_presence");
  const observed = observation(raw.observation);
  // 조회 한정 범위 밖은 서버가 원본 관찰(조회가 아닌 메서드)을 실어야만 낸다(#1190)
  if (status === "outside_read_scope" && (!observed || observed.method === "GET")) return fail("read_scope");
  // 준비 완료는 수평(소유자만 객체) 또는 수직(관리자만 · 조회 전용 기능)일 때만이다. 기능은 관찰한 구체 경로 그대로 비교한다(R4)
  const readyPolicy =
    kind === "object" ? policy?.choice === "owner_only" : policy?.choice === "admin_only" && policy.readOnly;
  // 관리자 전용 데이터 위치 후보(R4): 기능 수준 후보에만, 원본 응답 구조에서 서버가 고른 JSON 객체 칸 경로
  const dataPaths = raw.data_paths ?? [];
  if (
    !Array.isArray(dataPaths) ||
    dataPaths.length > 64 ||
    (dataPaths.length > 0 && kind !== "function") ||
    !dataPaths.every((d) => typeof d === "string" && validDataPath(d))
  )
    return fail("data_paths");
  if (
    raw.verification_ready &&
    (status !== "policy_available" ||
      !readyPolicy ||
      (kind === "function" && !!policy?.dataPath && !dataPaths.includes(policy.dataPath)) ||
      observed?.method !== "GET" ||
      !observed.template ||
      raw.missing.some((m) => m !== "account_role_unconfirmed"))
  )
    return fail("ready_scope");
  // 까닭은 원본 관찰이 없는 '관찰 없음' 상태에만, 정한 값 가운데 하나로 붙는다
  const gap = raw.observation_gap ?? null;
  if (
    raw.observation_gap === null ||
    (gap !== null &&
      (!OBSERVATION_GAPS.includes(gap as AccessPolicyObservationGap) ||
        status !== "observation_unavailable" ||
        observed !== null))
  )
    return fail("observation_gap");
  const reviewSpec =
    raw.review_spec === undefined ? null : parseReviewSpec(raw.review_spec, kind as AccessPolicyKind | null);
  return {
    candidateId: raw.candidate_id,
    evidenceDigest: raw.evidence_digest,
    status,
    kind: kind as AccessPolicyKind | null,
    observation: observed,
    policy,
    verificationReady: raw.verification_ready,
    missing: [...(raw.missing as AccessPolicyMissing[])],
    dataPaths: [...(dataPaths as string[])],
    observationGap: gap as AccessPolicyObservationGap | null,
    reviewSpec,
  };
}

/** 검토 명세 칸 경로 모양(서버 reviewFieldPathPattern 과 같음) */
const FIELD_PATH = /^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$/;
const ORIGINS: readonly ReviewSpecOrigin[] = ["model_checked", "operator", "operator_reused"];
const REVIEW_STATUSES: readonly ReviewSpec["status"][] = ["declaration", "proposing", "needs_answer", "ready"];
const PROPOSAL_STATES: readonly NonNullable<ReviewSpec["proposal"]>["state"][] = [
  "checked",
  "model_output_invalid",
  "model_unavailable",
];
const REJECTS = [
  "identity_path_unobserved",
  "identity_subject_missing",
  "identity_subject_not_distinct",
  "object_template_unmatched",
  "object_fields_missing",
  "owner_value_unmatched",
  "response_unavailable",
  "model_unavailable",
  "model_output_invalid",
];
const fieldPath = (v: unknown): string => (typeof v === "string" && FIELD_PATH.test(v) ? v : fail("field_path"));
const strings = (v: unknown, max: number, each: (x: unknown) => string): string[] =>
  Array.isArray(v) && v.length <= max ? v.map(each) : fail("list");

function specIdentity(v: unknown): ReviewSpecIdentity {
  if (!obj(v) || !keysWithin(v, ["path", "subject_id_path", "origin"])) return fail("spec_identity");
  const p = text(v.path, 512);
  if (!p.startsWith("/") || /[?#{}\s]/.test(p)) return fail("spec_identity_path");
  return { path: p, subjectIdPath: fieldPath(v.subject_id_path) };
}

function specObject(v: unknown): ReviewSpecObject {
  const keys = ["read_path_template", "id_query", "owner_path", "owner_only_fields", "origin"];
  if (!obj(v) || !keysWithin(v, keys)) return fail("spec_object");
  const template = v.read_path_template === undefined ? "" : text(v.read_path_template, 512);
  const idQuery = v.id_query === undefined ? "" : text(v.id_query, 64);
  if ((template === "") === (idQuery === "")) return fail("spec_object_read");
  return {
    readPathTemplate: template,
    idQuery,
    ownerPath: fieldPath(v.owner_path),
    ownerOnlyFields: strings(v.owner_only_fields, 16, fieldPath),
  };
}

const origin = (v: unknown): ReviewSpecOrigin =>
  ORIGINS.includes(v as ReviewSpecOrigin) ? (v as ReviewSpecOrigin) : fail("spec_origin");

function parseReviewSpec(v: unknown, kind: AccessPolicyKind | null): ReviewSpec {
  const keys = ["status", "identity", "object", "proposal", "questions", "choices"];
  if (!obj(v) || !keysWithin(v, keys) || kind === null) return fail("review_spec");
  const status = v.status as ReviewSpec["status"];
  if (!REVIEW_STATUSES.includes(status)) return fail("review_spec_status");
  const identity =
    v.identity == null
      ? null
      : { ...specIdentity(v.identity), origin: origin((v.identity as Record<string, unknown>).origin) };
  const object =
    v.object == null ? null : { ...specObject(v.object), origin: origin((v.object as Record<string, unknown>).origin) };
  if (object && kind !== "object") return fail("review_spec_kind");
  let proposal: ReviewSpec["proposal"] = null;
  if (v.proposal != null) {
    const p = v.proposal;
    const pk = ["state", "identity", "object", "identity_accepted", "object_accepted", "rejected"];
    if (
      !obj(p) ||
      !keysWithin(p, pk) ||
      !PROPOSAL_STATES.includes(p.state as NonNullable<ReviewSpec["proposal"]>["state"])
    )
      return fail("review_spec_proposal");
    proposal = {
      state: p.state as NonNullable<ReviewSpec["proposal"]>["state"],
      identity: p.identity == null ? null : specIdentity(p.identity),
      object: p.object == null ? null : specObject(p.object),
      identityAccepted: p.identity_accepted === true,
      objectAccepted: p.object_accepted === true,
      rejected: strings(p.rejected ?? [], REJECTS.length, (x) =>
        REJECTS.includes(x as string) ? (x as string) : fail("reject"),
      ),
    };
  }
  const rawQuestions = v.questions ?? [];
  if (!Array.isArray(rawQuestions) || rawQuestions.length > 3) return fail("questions");
  const questions = rawQuestions.map((q: unknown) => {
    if (!obj(q) || !keysWithin(q, ["field", "text"]) || (q.field !== "identity" && q.field !== "object"))
      return fail("question");
    return { field: q.field as "identity" | "object", text: text(q.text, 1200) };
  });
  const c = v.choices;
  if (!obj(c) || !keysWithin(c, ["identity_paths", "fields"])) return fail("review_spec_choices");
  return {
    status,
    identity,
    object,
    proposal,
    questions,
    choices: {
      identityPaths: strings(c.identity_paths ?? [], 64, (x) => text(x, 512)),
      fields: strings(c.fields ?? [], 128, fieldPath),
    },
  };
}

/** 관리자 전용 데이터 위치 모양(서버 validFunctionDataPath 와 같음: 점으로 이은 객체 칸, 배열 · 자리표시 없음) */
const DATA_PATH = /^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$/;
const validDataPath = (value: string): boolean =>
  value !== "." && DATA_PATH.test(value) && !value.includes("..") && !value.endsWith(".");

const DECIMAL = /^[1-9][0-9]*$/;
const path = (task: string, candidate: number) => {
  if (!DECIMAL.test(task) || !Number.isSafeInteger(candidate) || candidate <= 0)
    throw new AccessPolicyShapeError("route");
  return `/api/tasks/${task}/candidates/${candidate}/access-policy`;
};

export async function getCandidateAccessPolicy(task: string, candidate: number): Promise<CandidateAccessPolicy> {
  return parseCandidateAccessPolicy(
    await apiFetch<unknown>(path(task, candidate), { cache: "no-store", redirect: "error" }),
  );
}

/** 운영자 답 저장. 지금 정책과 다른 답이면 supersedes 에 지금 정책 id 를 싣는다(조용히 덮지 않음). 송신 · 모델 호출 없음 */
export async function answerCandidateAccessPolicy(
  task: string,
  candidate: number,
  answer: {
    evidenceDigest: string;
    choice: string;
    note?: string;
    readOnly?: boolean;
    dataPath?: string;
    supersedes?: string | null;
  },
): Promise<CandidateAccessPolicy> {
  const body: Record<string, string | boolean> = { evidence_digest: answer.evidenceDigest, choice: answer.choice };
  if (answer.note) body.note = answer.note;
  if (answer.readOnly) body.read_only = true;
  if (answer.dataPath) body.data_path = answer.dataPath;
  if (answer.supersedes) body.supersedes = answer.supersedes;
  return parseCandidateAccessPolicy(
    await apiFetch<unknown>(path(task, candidate), { method: "POST", body: JSON.stringify(body), redirect: "error" }),
  );
}

const specPath = (task: string, candidate: number) =>
  path(task, candidate).replace(/access-policy$/, "access-review-spec");

/**
 * 비교 기준(검토 명세) 운영자 답 저장(계약 selected-access-review §4-3). 답은 후보 · 근거에 묶인 운영자 진술이고 송신 승인이 아니다.
 * 서버가 원래 점검 응답에 그 칸이 있는지 · 대상 승인 범위 안인지 다시 본다. 응답은 정책 확인 조회와 같은 모양이다
 */
export async function answerCandidateAccessReviewSpec(
  task: string,
  candidate: number,
  answer: { evidenceDigest: string; identity?: ReviewSpecIdentity; object?: ReviewSpecObject },
): Promise<CandidateAccessPolicy> {
  const body: Record<string, unknown> = { evidence_digest: answer.evidenceDigest };
  if (answer.identity) body.identity = { path: answer.identity.path, subject_id_path: answer.identity.subjectIdPath };
  if (answer.object) {
    const o: Record<string, unknown> = {
      owner_path: answer.object.ownerPath,
      owner_only_fields: [...answer.object.ownerOnlyFields].sort(),
    };
    if (answer.object.idQuery) o.id_query = answer.object.idQuery;
    else o.read_path_template = answer.object.readPathTemplate;
    body.object = o;
  }
  return parseCandidateAccessPolicy(
    await apiFetch<unknown>(specPath(task, candidate), {
      method: "POST",
      body: JSON.stringify(body),
      redirect: "error",
    }),
  );
}

export const ACCESS_POLICY_FAILURE_TEXT: Record<string, string> = {
  access_policy_conflict: "다른 사람이 먼저 정책을 바꿨어요. 다시 읽은 뒤 답해 주세요.",
  candidate_evidence_changed: "후보 근거가 바뀌었어요. 다시 읽은 뒤 답해 주세요.",
  access_policy_not_applicable: "이 후보는 정책을 정할 관찰 범위가 없어요.",
  target_not_approved: "대상 승인이 바뀌어 정책을 저장할 수 없어요.",
  invalid_access_policy: "답 형식이 맞지 않아요.",
  invalid_access_review_spec:
    "비교 기준이 원래 점검 응답이나 승인 범위와 맞지 않아요. 칸 이름 / 경로를 다시 확인해 주세요.",
  access_review_spec_not_applicable: "이 후보는 비교 기준을 정할 대상이 아니에요.",
};
