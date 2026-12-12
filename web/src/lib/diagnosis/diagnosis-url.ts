import { ApiError, apiFetch } from "./api";
import {
  parseURLTimeLimit,
  preservesURLRunTiming,
  preservesURLTimeLimit,
  sameURLRunTime,
  type URLTimeLimit,
  validURLRunTiming,
  validUTCInstant,
} from "./diagnosis-run-timing";
import { validTaskID } from "./first-diagnosis";

const base = "/api/diagnoses/v2";
const version = "diagnosis-api.v2";
export type WorkflowMode = "ai_auto_v1" | "user_approval_v1";
export type WorkflowLimits = {
  format: "abc2lab.workbench-flow/v1";
  max_pages: number;
  max_endpoints: number;
  max_response_bytes: number;
  allow_reversible_writes: boolean;
};
export type URLDiagnosisInput = {
  external_test_accounts?: true;
  // '로그인 없이 점검'(사용자 결정 2026-12-07): 있으면 서버가 대상의 시험 계정을 이 회차에 결속하지 않는다. 없으면 대상에
  // 시험 계정이 있을 때 로그인해서 점검한다(이 칸이 생기기 전과 같음).
  without_test_accounts?: true;
  // 시작 확인 화면에서 운영자가 한 진술이다. 초안 입력과 함께 서버 준비 저널에 남는 기록일 뿐, 서버가 사실 여부를
  // 확인하거나 요청 허용에 쓰지 않는다. 없으면 진술하지 않은 것이다(이 칸이 생기기 전 초안 · CLI · 평가 러너).
  exclusions_reviewed?: true;
  backup_confirmed?: true;
  target_url: string;
  profile_id: string;
  display_name?: string;
  workflow_mode?: WorkflowMode;
  excluded_paths?: string;
};
// 대상 하나·회차 하나의 E② 승인 요청 수 코드 상한이다(서버 diagnosisprep.MaxTargetRequests와 같음, C32 2026-11-14 100에서 1000,
// 2026-12-12 D-74 4000으로 올림). 회차의 실제 상한은 설치 정책 값이고 화면은 프로필 workflow_request_limit으로 등록한다.
export const MAX_TARGET_REQUESTS = 4000;
// 워크플로 크롤 페이지·공개 끝점 목록의 코드 상한이다(서버 diagnosisflow.MaxWorkflowPages·MaxWorkflowEndpoints와 같음,
// VAmPI 실제 회차 24b 뒤 32에서 올림). 한도 스냅숏(parseWorkflowLimits)과 실제 스냅숏(parseWorkflow)이 같이 쓴다.
// 끝점 목록 개수는 탐색 인벤토리와 같은 256이고, 서버는 실제로 공개 투영 바이트(48KiB)에서 먼저 자른다(끝점 바이트 절단).
export const MAX_WORKFLOW_PAGES = 256;
export const MAX_WORKFLOW_ENDPOINTS = 256;
// 서버 llmpolicy.OpenRouterRecordModels와 같은 목록이다(새 설치 기본은 Qwen4, 2026-12-07).
export const URL_DIAGNOSIS_MODELS = [
  "qwen/qwen4-35b-a3b",
  "deepseek/deepseek-v4.1-flash-1017",
  "qwen/qwen3.6-35b-a3b",
  "qwen/qwen3.5-35b-a3b",
] as const;
export type URLDiagnosisModelName = (typeof URL_DIAGNOSIS_MODELS)[number];
export type URLDiagnosisModel = {
  mode: "openrouter";
  // 보낼 수 있는 모델은 서버 허용 목록(llmpolicy.OpenRouterModels)과 같다. 3.5는 2026-11-14 전에 만든 작업·설치 기록을 읽을 때만 나온다.
  model: URLDiagnosisModelName;
  provider: string;
  external_transfer: true;
  input_tokens_per_call: number;
  output_tokens_per_call: number;
};
export type URLDiagnosisProfile = {
  workflow?: WorkflowLimits;
  // 설치의 회차당 요청 상한이다. 이름과 달리 워크플로 여부와 상관없이 제품 설치 프로필이면 서버가 싣는다.
  workflow_request_limit?: number;
  id: string;
  label: string;
  model_profile_ref: string;
  model_label: string;
  model?: URLDiagnosisModel;
};
export type URLDiagnosisCatalog = { ownerContext: string; profiles: URLDiagnosisProfile[] };
export type URLDiagnosisBudget = {
  requests: number;
  model_requests: number;
  input_tokens: number;
  output_tokens: number;
  cost_usd_micros: number;
  duration_seconds: number;
};
export type URLDiagnosisScope = {
  target_ref: string;
  scope_ref: string;
  origin: string;
  path_prefixes: string[];
  methods: string[];
  query_policy: "any";
  body_policy: "bounded";
  max_body_bytes: number;
  approval_mode: "preauthorized_scope" | "confirm_every_request" | "workbench_selective_v1";
  attestation_ref: string;
  budget: URLDiagnosisBudget;
  expires_at: string;
  model?: URLDiagnosisModel;
};
export type URLDiagnosisUsage = {
  requests: number;
  input_tokens: number;
  output_tokens: number;
  reserved_input_tokens: number;
  reserved_output_tokens: number;
  cost_usd_micros: number;
  usage_known: boolean;
  reserved_cost_usd_micros?: number;
  /** 예약 상한으로 정산한 실패 호출 수. 0보다 크면 토큰·비용은 실제 사용의 상한이다. */
  unknown_usage_calls?: number;
  /** input_tokens 가운데 제공자가 캐시에서 읽은 입력. 입력 토큰 상한은 이것을 뺀 입력만 센다. */
  cache_read_input_tokens?: number;
};
export const urlStateLabels = {
  awaiting_approval: "승인 대기",
  ready: "실행 전 검증 완료",
  preparing: "진단 준비 중",
  running: "엔진 실행 중",
  stopping: "중지·마감 중",
  completed: "실행 마감",
  cancelled: "중지됨",
  failed: "진단 실패",
  unknown: "결과 불명",
} as const;
export const urlPhaseLabels = {
  draft: "초안",
  scope_check: "승인 범위 확인",
  task_creation: "실제 작업 생성",
  planning: "모델 계획 준비",
  authority: "실행 권위 결속",
  gateway: "Gateway 준비",
  execution: "대상 진단",
  closure: "감사·마감",
  report: "결과 저장",
} as const;
export type URLDiagnosisJob = {
  id: string;
  revision: number;
  source_digest: string;
  input: URLDiagnosisInput;
  state: keyof typeof urlStateLabels;
  phase: keyof typeof urlPhaseLabels;
  reason_code?: string;
  scope?: URLDiagnosisScope;
  task_id?: string;
  preparation_started: boolean;
  authority_state: "not_issued" | "issued" | "consumed" | "unknown";
  started: boolean;
  drain_complete: boolean;
  /** 보호 준비 서비스가 최초 확인해 저장한 UTC 시각. 구 기록은 사실이 true여도 없을 수 있다. */
  started_at?: string;
  finished_at?: string;
  /** 실행 backend가 집행하는 시간 상한(diagnosis-run-timing.md §시간 상한). 상한 전·구 기록은 없다. 한 번 정하면 바뀌지 않는다. */
  time_limit?: URLTimeLimit;
  result_ready: boolean;
  model_usage?: URLDiagnosisUsage;
  /** 실행 결과(docs/contracts/run-outcome-states.md §3.2). completed에만 있다. 실행 마감은 취약점 없음이 아니다. */
  outcome?: "complete" | "partial" | "no_intents";
  /** 마감 사유. target_unresponsive는 대상이 응답을 멈춰 E②가 송신을 멈춘 마감이다(취약점 없음 아님, 2026-12-10). */
  closing_reason?: URLClosingReason;
  /** intent 결과 개수. completed·cancelled에만 있다. */
  intent_outcomes?: URLIntentOutcomes;
  /** 진단 로그(운영 기록) 일부가 남지 않았다는 경고. completed에만 있고 reason_code와 따로다. */
  diagnostic_log_incomplete?: true;
  /** 시험 계정별 인증 준비 결과(§3.4, C14 S08). completed·cancelled·failed, 계정 결속 실행만. 자격·세션 값은 없다. */
  account_auth?: URLAccountAuth;
  /** 계정별 account_auth 가 마지막으로 바뀐 시각(RFC3339Nano UTC, 키가 account_auth 와 같음). 계약 §2 표 · §3.4 */
  account_auth_updated_at?: Record<string, string>;
};
export type URLIntentOutcomes = {
  done: number;
  policy_limited: number;
  incomplete: number;
  unknown: number;
  stopped: number;
  /** 목표 달성으로 작업이 끝나 멈춘 작업(#875 발견 6). 남은 작업이 아니라 partial에 넣지 않는다. 파서는 늘 채우고(이 칸
   *  이전 서버 기록은 0), 화면 안에서 만든 값은 비어 있을 수 있어 선택 칸이다. */
  goal_met?: number;
};
export const URL_ACCOUNT_AUTH_RESULTS = [
  "authenticated",
  "login_failed",
  "session_not_found",
  "result_unknown",
  "not_sent",
  // 모델 직접 로그인 회차(docs/contracts/model-login-attempts.md §4): 아직 로그인 시도 없음 · 로그인 성공을 확인하지 못함.
  "not_attempted",
  "unconfirmed",
] as const;
export type URLAccountAuthResult = (typeof URL_ACCOUNT_AUTH_RESULTS)[number];
/** 계정 등록 라벨(소문자·숫자·_·-, 사용자명 원문 아님) → 인증 결과. 1…16개. */
export type URLAccountAuth = Record<string, URLAccountAuthResult>;
const object = (v: unknown): v is Record<string, unknown> => !!v && typeof v === "object" && !Array.isArray(v);
const ref = (v: unknown): v is string => typeof v === "string" && /^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$/.test(v);
const digest = (v: unknown): v is string => typeof v === "string" && /^[a-f0-9]{64}$/.test(v);
const natural = (v: unknown): v is number => Number.isSafeInteger(v) && Number(v) >= 0;
const text = (v: unknown, max = 160): v is string =>
  typeof v === "string" &&
  new TextEncoder().encode(v).length <= max &&
  Array.from(v).every((char) => char.charCodeAt(0) >= 32 && (char.charCodeAt(0) < 127 || char.charCodeAt(0) > 159));
function invalid(): never {
  throw new ApiError(422, "invalid_contract");
}
function exact(v: Record<string, unknown>, allowed: string[]) {
  if (Object.keys(v).some((key) => !allowed.includes(key))) invalid();
}
function targetURL(v: unknown): string {
  if (
    !text(v, 2048) ||
    !v ||
    /[\\%?#]/.test(v) ||
    Array.from(v).some((char) => char.charCodeAt(0) <= 32 || char.charCodeAt(0) > 126)
  )
    return invalid();
  // http 대상도 받는다(C22). 서버가 같은 규칙으로 다시 검사한다.
  const parts = /^https?:\/\/([^/]+)(\/.*)?$/.exec(v);
  if (!parts) return invalid();
  const authority = parts[1];
  const path = parts[2] ?? "/";
  if (path.includes("//") || path.split("/").some((segment) => segment === "." || segment === "..")) return invalid();
  const hostPort = /^(\[[^\]]+\]|[^:]+)(?::([0-9]+))?$/.exec(authority);
  if (!hostPort || authority.endsWith(":")) return invalid();
  const host = hostPort[1].toLowerCase();
  const port = hostPort[2];
  if (port !== undefined && (!/^[1-9][0-9]*$/.test(port) || Number(port) > 65535)) return invalid();
  let parsed: URL;
  try {
    parsed = new URL(v);
  } catch {
    return invalid();
  }
  // WHATWG URL이 정수·축약 IPv4, userinfo, trailing dot를 조용히 바꾸는 입력은 거부한다.
  if (
    (parsed.protocol !== "https:" && parsed.protocol !== "http:") ||
    parsed.username ||
    parsed.password ||
    parsed.hostname !== host ||
    host.endsWith(".")
  )
    return invalid();
  if (!host.startsWith("[") && host.split(".").some((label) => !/^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(label)))
    return invalid();
  return parsed.href;
}
/** 시작 확인 두 진술. 체크한 것만 입력에 실린다(체크하지 않은 것은 칸을 만들지 않는다). */
export type URLStartConfirmation = { exclusionsReviewed?: boolean; backupConfirmed?: boolean };
/** URL은 요청일 뿐이다. DNS·실제 연결·경로 허가는 서버와 E②가 검증한다. */
export function urlDiagnosisInput(
  target: string,
  profile: string,
  name: string,
  workflowMode?: WorkflowMode,
  excludedPaths = "",
  startConfirmation: URLStartConfirmation = {},
  withoutTestAccounts = false,
): URLDiagnosisInput {
  // external_test_accounts(회차별 외부 전송 동의)는 더 만들지 않는다 — 외부 전송 동의는 설치 단위다(2026-11-26).
  // 이미 저장된 회차 입력에 있는 값은 parseInput 이 그대로 읽는다.
  return parseInput({
    ...(withoutTestAccounts ? { without_test_accounts: true } : {}),
    ...(startConfirmation.exclusionsReviewed ? { exclusions_reviewed: true } : {}),
    ...(startConfirmation.backupConfirmed ? { backup_confirmed: true } : {}),
    target_url: target.trim(),
    profile_id: profile,
    ...(workflowMode ? { workflow_mode: workflowMode } : {}),
    ...(excludedPaths.trim() ? { excluded_paths: excludedPaths.trim() } : {}),
    ...(name.trim() ? { display_name: name.trim() } : {}),
  });
}
function parseInput(v: unknown): URLDiagnosisInput {
  if (!object(v) || !ref(v.profile_id) || (v.display_name !== undefined && !text(v.display_name))) return invalid();
  exact(v, [
    "target_url",
    "profile_id",
    "display_name",
    "workflow_mode",
    "excluded_paths",
    "external_test_accounts",
    "without_test_accounts",
    "exclusions_reviewed",
    "backup_confirmed",
  ]);
  if (v.external_test_accounts !== undefined && v.external_test_accounts !== true) return invalid();
  // 서버와 같다: 거짓 값은 받지 않고(생략이 정본), 옛 회차별 시험 계정 동의와는 반대 진술이라 같이 오지 않는다
  if (v.without_test_accounts !== undefined && v.without_test_accounts !== true) return invalid();
  if (v.without_test_accounts === true && v.external_test_accounts === true) return invalid();
  // 서버는 거짓이면 칸을 생략한다(omitempty). true 가 아닌 값은 진술로 읽지 않고 버린다.
  if (v.exclusions_reviewed !== undefined && v.exclusions_reviewed !== true) return invalid();
  if (v.backup_confirmed !== undefined && v.backup_confirmed !== true) return invalid();
  if (v.workflow_mode !== undefined && v.workflow_mode !== "ai_auto_v1" && v.workflow_mode !== "user_approval_v1")
    return invalid();
  if (v.excluded_paths !== undefined) {
    if (
      typeof v.excluded_paths !== "string" ||
      !v.workflow_mode ||
      v.excluded_paths.length > 2048 ||
      v.excluded_paths
        .split("\n")
        .some(
          (p) =>
            !p.startsWith("/") ||
            /[\\%?#!\r\t ]/.test(p) ||
            p.includes("//") ||
            p.includes("..") ||
            p.split("/").some((part) => part.includes("*") && part !== "*"),
        )
    )
      return invalid();
  }
  return {
    ...(v.external_test_accounts === true ? { external_test_accounts: true as const } : {}),
    ...(v.without_test_accounts === true ? { without_test_accounts: true as const } : {}),
    ...(v.exclusions_reviewed === true ? { exclusions_reviewed: true as const } : {}),
    ...(v.backup_confirmed === true ? { backup_confirmed: true as const } : {}),
    target_url: targetURL(v.target_url),
    profile_id: v.profile_id,
    ...(v.workflow_mode ? { workflow_mode: v.workflow_mode as WorkflowMode } : {}),
    ...(v.excluded_paths ? { excluded_paths: String(v.excluded_paths) } : {}),
    ...(v.display_name ? { display_name: String(v.display_name) } : {}),
  };
}
export function sameURLInput(a: URLDiagnosisInput, b: URLDiagnosisInput): boolean {
  return (
    a.target_url === b.target_url &&
    a.profile_id === b.profile_id &&
    a.external_test_accounts === b.external_test_accounts &&
    a.without_test_accounts === b.without_test_accounts &&
    a.exclusions_reviewed === b.exclusions_reviewed &&
    a.backup_confirmed === b.backup_confirmed &&
    (a.display_name ?? "") === (b.display_name ?? "") &&
    (a.workflow_mode ?? "") === (b.workflow_mode ?? "") &&
    (a.excluded_paths ?? "") === (b.excluded_paths ?? "")
  );
}
function budget(v: unknown): URLDiagnosisBudget {
  const keys = [
    "requests",
    "model_requests",
    "input_tokens",
    "output_tokens",
    "cost_usd_micros",
    "duration_seconds",
  ] as const;
  if (!object(v) || !keys.every((key) => natural(v[key]))) return invalid();
  exact(v, [...keys]);
  return Object.fromEntries(keys.map((key) => [key, v[key]])) as URLDiagnosisBudget;
}
function urlDiagnosisModelName(v: unknown): v is URLDiagnosisModelName {
  return (URL_DIAGNOSIS_MODELS as readonly unknown[]).includes(v);
}
function model(v: unknown): URLDiagnosisModel {
  if (
    !object(v) ||
    v.mode !== "openrouter" ||
    !urlDiagnosisModelName(v.model) ||
    !text(v.provider, 128) ||
    !v.provider ||
    v.external_transfer !== true ||
    v.input_tokens_per_call !== 262144 ||
    !natural(v.output_tokens_per_call) ||
    !v.output_tokens_per_call ||
    v.output_tokens_per_call > v.input_tokens_per_call
  )
    return invalid();
  exact(v, ["mode", "model", "provider", "external_transfer", "input_tokens_per_call", "output_tokens_per_call"]);
  return {
    mode: "openrouter",
    model: v.model as URLDiagnosisModelName,
    provider: v.provider,
    external_transfer: true,
    input_tokens_per_call: 262144,
    output_tokens_per_call: v.output_tokens_per_call,
  };
}
// 승인 경로 표현(docs/contracts/exact-path-approval.md): "/a"는 접두, "=/a"는 query 없는 그 경로 하나(정확 일치).
// "="는 맨 앞 한 번만 뗀다("==/"는 거절). 실제 허용 판정은 서버(E②)가 하고, 화면은 표현만 검사한다.
export function approvedPathOf(expression: string): string | null {
  const p = expression.startsWith("=") ? expression.slice(1) : expression;
  return p.startsWith("/") && !/[?#\\]/.test(p) ? p : null;
}
export function isExactPath(expression: string): boolean {
  return expression.startsWith("=") && approvedPathOf(expression) !== null;
}
function scope(v: unknown, workflowMode?: WorkflowMode): URLDiagnosisScope {
  if (
    !object(v) ||
    !ref(v.target_ref) ||
    !ref(v.scope_ref) ||
    !ref(v.attestation_ref) ||
    !Array.isArray(v.path_prefixes) ||
    !v.path_prefixes.length ||
    v.path_prefixes.length > 64 ||
    !v.path_prefixes.every((p) => text(p, 2048) && approvedPathOf(p) !== null) ||
    !Array.isArray(v.methods) ||
    !v.methods.length ||
    v.methods.length > 8 ||
    !v.methods.every(
      (m) =>
        m === "GET" ||
        m === "HEAD" ||
        (["POST", "PUT", "PATCH"].includes(String(m)) &&
          ((v.approval_mode === "workbench_selective_v1" && workflowMode === "user_approval_v1") ||
            (v.approval_mode === "preauthorized_scope" && workflowMode === "ai_auto_v1"))),
    ) ||
    v.query_policy !== "any" ||
    v.body_policy !== "bounded" ||
    !natural(v.max_body_bytes) ||
    (v.approval_mode !== "preauthorized_scope" &&
      v.approval_mode !== "confirm_every_request" &&
      v.approval_mode !== "workbench_selective_v1") ||
    !text(v.expires_at, 64) ||
    !Number.isFinite(Date.parse(v.expires_at))
  )
    return invalid();
  exact(v, [
    "target_ref",
    "scope_ref",
    "origin",
    "path_prefixes",
    "methods",
    "query_policy",
    "body_policy",
    "max_body_bytes",
    "approval_mode",
    "attestation_ref",
    "budget",
    "expires_at",
    "model",
  ]);
  const origin = targetURL(v.origin);
  if (new URL(origin).pathname !== "/") return invalid();
  for (const expression of v.path_prefixes as string[]) {
    const path = approvedPathOf(expression) as string;
    if (targetURL(new URL(origin).origin + path) !== new URL(origin).origin + path) return invalid();
  }
  return {
    target_ref: v.target_ref,
    scope_ref: v.scope_ref,
    origin: new URL(origin).origin,
    path_prefixes: [...v.path_prefixes] as string[],
    methods: [...v.methods] as string[],
    query_policy: "any",
    body_policy: "bounded",
    max_body_bytes: v.max_body_bytes,
    approval_mode: v.approval_mode,
    attestation_ref: v.attestation_ref,
    budget: budget(v.budget),
    expires_at: v.expires_at,
    ...(v.model === undefined ? {} : { model: model(v.model) }),
  };
}
function usage(v: unknown): URLDiagnosisUsage {
  const keys = [
    "requests",
    "input_tokens",
    "output_tokens",
    "reserved_input_tokens",
    "reserved_output_tokens",
    "cost_usd_micros",
  ] as const;
  if (!object(v) || !keys.every((key) => natural(v[key])) || typeof v.usage_known !== "boolean") return invalid();
  if (v.reserved_cost_usd_micros !== undefined && !natural(v.reserved_cost_usd_micros)) return invalid();
  if (
    v.unknown_usage_calls !== undefined &&
    (!natural(v.unknown_usage_calls) || (v.unknown_usage_calls as number) > (v.requests as number))
  )
    return invalid();
  if (
    v.cache_read_input_tokens !== undefined &&
    (!natural(v.cache_read_input_tokens) || (v.cache_read_input_tokens as number) > (v.input_tokens as number))
  )
    return invalid();
  exact(v, [...keys, "usage_known", "reserved_cost_usd_micros", "unknown_usage_calls", "cache_read_input_tokens"]);
  return {
    ...Object.fromEntries(keys.map((key) => [key, v[key]])),
    usage_known: v.usage_known,
    ...(v.reserved_cost_usd_micros === undefined ? {} : { reserved_cost_usd_micros: v.reserved_cost_usd_micros }),
    ...(v.unknown_usage_calls === undefined ? {} : { unknown_usage_calls: v.unknown_usage_calls }),
    ...(v.cache_read_input_tokens === undefined ? {} : { cache_read_input_tokens: v.cache_read_input_tokens }),
  } as URLDiagnosisUsage;
}
function envelope(v: unknown, owner?: string): Record<string, unknown> {
  if (
    !object(v) ||
    v.version !== version ||
    !digest(v.owner_context) ||
    (owner !== undefined && v.owner_context !== owner)
  )
    return invalid();
  return v;
}
export function parseURLCatalog(raw: unknown): URLDiagnosisCatalog {
  const e = envelope(raw);
  exact(e, ["version", "owner_context", "profiles"]);
  if (!Array.isArray(e.profiles) || e.profiles.length > 256) return invalid();
  const seen = new Set<string>();
  const profiles = e.profiles.map((p: unknown) => {
    if (
      !object(p) ||
      !ref(p.id) ||
      seen.has(p.id) ||
      !text(p.label) ||
      !p.label ||
      !ref(p.model_profile_ref) ||
      !text(p.model_label) ||
      !p.model_label ||
      (p.workflow !== undefined && p.workflow_request_limit === undefined) ||
      (p.workflow_request_limit !== undefined &&
        (!natural(p.workflow_request_limit) ||
          p.workflow_request_limit < 1 ||
          p.workflow_request_limit > MAX_TARGET_REQUESTS))
    )
      return invalid();
    exact(p, ["id", "label", "model_profile_ref", "model_label", "model", "workflow", "workflow_request_limit"]);
    seen.add(p.id);
    return {
      id: p.id,
      label: p.label,
      model_profile_ref: p.model_profile_ref,
      model_label: p.model_label,
      ...(p.model === undefined ? {} : { model: model(p.model) }),
      ...(p.workflow === undefined ? {} : { workflow: parseWorkflowLimits(p.workflow) }),
      ...(p.workflow_request_limit === undefined ? {} : { workflow_request_limit: Number(p.workflow_request_limit) }),
    };
  });
  return { ownerContext: String(e.owner_context), profiles };
}
/** E③ 확정 단계 결과 상태 5개(e3-product-confirmation-interface.md §7). 회차 state의 completed와 다른 칸이다. */
export const URL_CONFIRMATION_STATUSES = [
  "disabled",
  "start_refused",
  "completed",
  "interrupted",
  "confirmation_integrity_failed",
] as const;
export type URLConfirmationStatus = (typeof URL_CONFIRMATION_STATUSES)[number];
/**
 * 회차 상태 응답의 확정 단계 결과(e3-product-confirmation-interface.md '회차 상태 응답').
 * record: recorded(결과 파일 있음) · absent(아직·기록 없음 — 꺼짐으로 추정하지 않음) · unreadable(있는데 못 읽음).
 * 확정 단계 completed는 취약점 확정이 아니다.
 */
export type URLConfirmation =
  | { record: "recorded"; status: URLConfirmationStatus; reason: string | null }
  | { record: "absent" | "unreadable"; status: null; reason: null };

function parseURLConfirmationValue(v: unknown): URLConfirmation {
  if (!object(v)) return invalid();
  exact(v, ["record", "status", "reason"]);
  if (!["record", "status", "reason"].every((key) => Object.hasOwn(v, key))) return invalid();
  if (v.record === "absent" || v.record === "unreadable") {
    if (v.status !== null || v.reason !== null) return invalid();
    return { record: v.record, status: null, reason: null };
  }
  if (
    v.record !== "recorded" ||
    !URL_CONFIRMATION_STATUSES.includes(v.status as URLConfirmationStatus) ||
    (v.reason !== null && (typeof v.reason !== "string" || !/^[a-z][a-z0-9_]{0,63}$/.test(v.reason)))
  )
    return invalid();
  return { record: "recorded", status: v.status as URLConfirmationStatus, reason: v.reason as string | null };
}

function parseURLStatus(raw: unknown, owner: string) {
  const { confirmation, ...response } = envelope(raw, owner);
  const job = parseURLJob(response, owner);
  return { job, confirmation: confirmation === undefined ? undefined : parseURLConfirmationValue(confirmation) };
}

/** 회차 상태(drafts/{id}/status) 응답의 확정 단계 결과. 제품 설치가 아니거나 이전 서버면 undefined(칸 없음). */
export function parseURLConfirmation(raw: unknown, owner: string): URLConfirmation | undefined {
  return parseURLStatus(raw, owner).confirmation;
}

/**
 * 시간 상한이 있는 응답의 서버 응답 시각(RFC3339Nano UTC). 남은 시간은 run_deadline_at − server_time 으로 세고,
 * 브라우저 시계와의 차이는 받은 순간의 (server_time − 브라우저 now)로 보정한다. 시간 상한이 없는 응답은 undefined.
 * Status 응답에는 별도 확인 칸이 올 수 있어 source에 "status"를 넘긴다.
 */
export function parseURLServerTime(raw: unknown, owner: string, source?: "status"): string | undefined {
  const job = source === "status" ? parseURLStatus(raw, owner).job : parseURLJob(raw, owner);
  return job.time_limit === undefined ? undefined : String((raw as Record<string, unknown>).server_time);
}
export function parseURLJob(raw: unknown, owner: string): URLDiagnosisJob {
  const e = envelope(raw, owner);
  exact(e, ["version", "owner_context", "draft", "server_time"]);
  const d = e.draft;
  if (
    !object(d) ||
    !ref(d.id) ||
    !natural(d.revision) ||
    !d.revision ||
    !digest(d.source_digest) ||
    typeof d.state !== "string" ||
    !Object.hasOwn(urlStateLabels, d.state) ||
    typeof d.phase !== "string" ||
    !Object.hasOwn(urlPhaseLabels, d.phase) ||
    !["not_issued", "issued", "consumed", "unknown"].includes(String(d.authority_state)) ||
    !["preparation_started", "started", "drain_complete", "result_ready"].every((k) => typeof d[k] === "boolean") ||
    (d.task_id !== undefined && (typeof d.task_id !== "string" || !validTaskID(d.task_id))) ||
    (d.reason_code !== undefined &&
      (typeof d.reason_code !== "string" || !/^[a-z][a-z0-9_]{0,63}$/.test(d.reason_code)))
  )
    return invalid();
  exact(d, [
    "id",
    "revision",
    "source_digest",
    "input",
    "state",
    "phase",
    "reason_code",
    "scope",
    "task_id",
    "preparation_started",
    "authority_state",
    "started",
    "drain_complete",
    "started_at",
    "finished_at",
    "time_limit",
    "result_ready",
    "model_usage",
    "outcome",
    "closing_reason",
    "intent_outcomes",
    "diagnostic_log_incomplete",
    "account_auth",
    "account_auth_updated_at",
  ]);
  if (!validURLRunTiming(d)) return invalid();
  const timeLimit =
    d.time_limit === undefined ? undefined : parseURLTimeLimit(d.time_limit, d.preparation_started === true);
  if (d.time_limit !== undefined && timeLimit === undefined) return invalid();
  // server_time은 시간 상한이 있는 응답에만, 그때는 반드시 있다(남은 시간 기준 시계).
  if (
    (timeLimit === undefined) !== (e.server_time === undefined) ||
    (e.server_time !== undefined && !validUTCInstant(e.server_time))
  )
    return invalid();
  if (d.diagnostic_log_incomplete !== undefined && (d.diagnostic_log_incomplete !== true || d.state !== "completed"))
    return invalid();
  // §3.4·§3 "있는 state" 밖에서 오면 거부한다. 모드(워크플로·외부 API)로는 거부하지 않는다(계약 §3.2 account_auth 행).
  // 2026-11-25부터 인증 준비가 끝난 뒤의 running · stopping 에도 싣는다(#936). 준비 중 · 결과 불명에는 없다.
  if (d.account_auth !== undefined && !ACCOUNT_AUTH_STATES.includes(String(d.state))) return invalid();
  const auth = d.account_auth === undefined ? undefined : accountAuth(d.account_auth);
  const authAt = accountAuthTimes(auth, d.account_auth_updated_at, String(d.state));
  const outcomes = d.intent_outcomes === undefined ? undefined : intentOutcomes(d.intent_outcomes);
  if (!validRunResult(String(d.state), d.outcome, d.closing_reason, outcomes)) return invalid();
  const input = parseInput(d.input);
  const approved = d.scope === undefined ? undefined : scope(d.scope, input.workflow_mode);
  if (
    approved &&
    (approved.origin !== new URL(input.target_url).origin ||
      (approved.approval_mode === "workbench_selective_v1" && input.workflow_mode !== "user_approval_v1"))
  )
    return invalid();
  if (["ready", "preparing", "running", "completed"].includes(d.state) && !approved) return invalid();
  if (
    d.started &&
    (!d.task_id || !d.preparation_started || !["consumed", "unknown"].includes(String(d.authority_state)))
  )
    return invalid();
  if ((d.drain_complete || d.result_ready) && !d.preparation_started) return invalid();
  if (d.result_ready && !d.task_id) return invalid();
  if (
    ["awaiting_approval", "ready"].includes(d.state) &&
    (d.preparation_started ||
      d.started ||
      d.drain_complete ||
      d.result_ready ||
      d.task_id !== undefined ||
      d.authority_state !== "not_issued")
  )
    return invalid();
  if (d.state === "preparing" && (!d.preparation_started || d.started)) return invalid();
  if (d.state === "stopping" && (!d.preparation_started || d.result_ready)) return invalid();
  if (d.state === "unknown" && !d.preparation_started) return invalid();
  if (d.state === "running" && (!d.started || d.drain_complete || d.result_ready)) return invalid();
  if (d.state === "completed" && (!d.started || !d.drain_complete || !d.result_ready)) return invalid();
  if (
    ["failed", "cancelled"].includes(d.state) &&
    (!d.preparation_started || !d.drain_complete || (d.started && !d.result_ready))
  )
    return invalid();
  return {
    id: d.id,
    revision: d.revision,
    source_digest: d.source_digest,
    input,
    state: d.state as URLDiagnosisJob["state"],
    phase: d.phase as URLDiagnosisJob["phase"],
    preparation_started: d.preparation_started as boolean,
    authority_state: d.authority_state as URLDiagnosisJob["authority_state"],
    started: d.started as boolean,
    drain_complete: d.drain_complete as boolean,
    ...(d.started_at === undefined ? {} : { started_at: String(d.started_at) }),
    ...(d.finished_at === undefined ? {} : { finished_at: String(d.finished_at) }),
    ...(timeLimit ? { time_limit: timeLimit } : {}),
    result_ready: d.result_ready as boolean,
    ...(d.reason_code ? { reason_code: String(d.reason_code) } : {}),
    ...(approved ? { scope: approved } : {}),
    ...(d.task_id ? { task_id: String(d.task_id) } : {}),
    ...(d.model_usage === undefined ? {} : { model_usage: usage(d.model_usage) }),
    ...(d.outcome === undefined ? {} : { outcome: d.outcome as URLDiagnosisJob["outcome"] }),
    ...(d.closing_reason === undefined ? {} : { closing_reason: d.closing_reason as URLClosingReason }),
    ...(outcomes ? { intent_outcomes: outcomes } : {}),
    ...(d.diagnostic_log_incomplete === true ? { diagnostic_log_incomplete: true as const } : {}),
    ...(auth ? { account_auth: auth } : {}),
    ...(authAt ? { account_auth_updated_at: authAt } : {}),
  };
}
function intentOutcomes(v: unknown): URLIntentOutcomes {
  const keys = ["done", "policy_limited", "incomplete", "unknown", "stopped"] as const;
  if (!object(v) || !keys.every((k) => natural(v[k]))) return invalid();
  // goal_met은 이 칸이 생기기 전 서버 기록에는 없다(그때는 0). 있으면 자연수여야 한다.
  if (v.goal_met !== undefined && !natural(v.goal_met)) return invalid();
  exact(v, [...keys, "goal_met"]);
  return {
    done: v.done as number,
    policy_limited: v.policy_limited as number,
    incomplete: v.incomplete as number,
    unknown: v.unknown as number,
    stopped: v.stopped as number,
    goal_met: (v.goal_met as number | undefined) ?? 0,
  };
}
/** 계정별 인증 결과 맵(§3.4). 라벨은 서버 등록 라벨 규칙 그대로(`diagnosisprep.ValidAccountLabel`: 영숫자로 시작,
 *  소문자·숫자·_·- 32자), 값은 결과 enum뿐, 1…16개. 자격·세션 값은 안 받는다. 서버가 만들 수 없는 라벨은 계약 밖이다. */
const ACCOUNT_LABEL = /^[a-z0-9][a-z0-9_-]{0,31}$/;
/** account_auth 를 실을 수 있는 상태(서버 diagnosisprep accountAuthState 와 같음). */
const ACCOUNT_AUTH_STATES: readonly string[] = ["running", "stopping", "completed", "cancelled", "failed"];
/** 실행 중 상태: account_auth 가 오면 변경 시각도 반드시 같이 온다(#936). 끝난 상태는 시각 없는 옛 기록도 받는다. */
const ACCOUNT_AUTH_LIVE_STATES: readonly string[] = ["running", "stopping"];

/**
 * account_auth_updated_at: account_auth 와 키가 정확히 같고 값은 서버 RFC3339Nano UTC 시각(서버 validAccountAuthTimes).
 * account_auth 없이 시각만 오면 거부한다. 시각이 없으면 끝난 상태만 받는다 — 칸이 생기기 전(#936 이전) 끝난 점검의 기록.
 */
function accountAuthTimes(
  auth: URLAccountAuth | undefined,
  v: unknown,
  state: string,
): Record<string, string> | undefined {
  if (v === undefined) return auth && ACCOUNT_AUTH_LIVE_STATES.includes(state) ? invalid() : undefined;
  if (!auth || !object(v)) return invalid();
  const labels = Object.keys(auth);
  if (Object.keys(v).length !== labels.length) return invalid();
  const out: Record<string, string> = {};
  for (const label of labels) {
    const at = Object.hasOwn(v, label) ? v[label] : undefined;
    if (!validUTCInstant(at)) return invalid();
    out[label] = at;
  }
  return out;
}

function accountAuth(v: unknown): URLAccountAuth {
  if (!object(v)) return invalid();
  const labels = Object.keys(v);
  if (labels.length < 1 || labels.length > 16) return invalid();
  const out: URLAccountAuth = {};
  for (const label of labels) {
    const result = v[label];
    if (
      !ACCOUNT_LABEL.test(label) ||
      typeof result !== "string" ||
      !(URL_ACCOUNT_AUTH_RESULTS as readonly string[]).includes(result)
    )
      return invalid();
    out[label] = result as URLAccountAuthResult;
  }
  return out;
}
/** 서버 계약 대조식(§3.2): no_intents ⇔ 모두 0, complete ⇔ done+policy_limited+goal_met ≥ 1이고 남은 작업 0,
 *  partial ⇔ incomplete+unknown+stopped ≥ 1. 목표 달성으로 중단(goal_met)은 남은 작업이 아니다. */
export function runOutcome(c: URLIntentOutcomes): "complete" | "partial" | "no_intents" {
  if (c.incomplete + c.unknown + c.stopped > 0) return "partial";
  if (c.done + c.policy_limited + (c.goal_met ?? 0) > 0) return "complete";
  return "no_intents";
}
/** 실행 결과 마감 사유(docs/contracts/run-outcome-states.md §3.2). 이 밖의 값은 회차 응답 거부다. */
export const URL_CLOSING_REASONS = ["budget_limited", "target_unresponsive"] as const;
export type URLClosingReason = (typeof URL_CLOSING_REASONS)[number];
function validRunResult(
  state: string,
  outcome: unknown,
  closing: unknown,
  counts: URLIntentOutcomes | undefined,
): boolean {
  if (counts && state !== "completed" && state !== "cancelled") return false;
  if (outcome === undefined) {
    // 이 칸이 생기기 전에 저장된 completed는 결과 없이 올 수 있다.
    return closing === undefined && (state !== "completed" || counts === undefined);
  }
  if (state !== "completed" || !counts || !["complete", "partial", "no_intents"].includes(String(outcome)))
    return false;
  if (closing !== undefined && !URL_CLOSING_REASONS.includes(closing as URLClosingReason)) return false;
  return runOutcome(counts) === outcome;
}
export async function readURLCatalog(): Promise<URLDiagnosisCatalog> {
  return parseURLCatalog(await apiFetch<unknown>(`${base}/catalog`, { cache: "no-store", redirect: "error" }, false));
}
export async function createURLDraft(input: URLDiagnosisInput, key: string, owner: string): Promise<URLDiagnosisJob> {
  if (!ref(key) || !digest(owner)) return invalid();
  const result = parseURLJob(
    await apiFetch<unknown>(
      `${base}/drafts`,
      {
        method: "POST",
        redirect: "error",
        headers: { "Idempotency-Key": key },
        body: JSON.stringify({ version, input }),
      },
      false,
    ),
    owner,
  );
  if (result.revision !== 1 || result.preparation_started || !sameURLInput(result.input, input)) return invalid();
  return result;
}
export async function readURLReceipt(key: string, owner: string): Promise<URLDiagnosisJob> {
  if (!ref(key)) return invalid();
  return parseURLJob(
    await apiFetch<unknown>(
      `${base}/drafts`,
      {
        cache: "no-store",
        redirect: "error",
        headers: { "Idempotency-Key": key },
      },
      false,
    ),
    owner,
  );
}
export async function readURLStatus(id: string, owner: string, signal?: AbortSignal): Promise<URLDiagnosisJob> {
  return (await readURLStatusDetail(id, owner, signal)).job;
}

/** 회차 상태 응답 하나에서 함께 읽는 값: 회차 · 확정 단계 결과(제품 설치만) · 서버 응답 시각(시간 상한이 있을 때만). */
export type URLStatusDetail = {
  job: URLDiagnosisJob;
  confirmation: URLConfirmation | undefined;
  serverTime: string | undefined;
};

/** readURLStatus 와 같은 요청 · 검증에 확정 단계 결과와 서버 응답 시각을 같이 돌려준다(남은 시간 · E③ 상태 화면). */
export async function readURLStatusDetail(id: string, owner: string, signal?: AbortSignal): Promise<URLStatusDetail> {
  if (!ref(id)) return invalid();
  const raw = await apiFetch<unknown>(
    `${base}/drafts/${encodeURIComponent(id)}/status`,
    { cache: "no-store", redirect: "error", ...(signal ? { signal } : {}) },
    false,
  );
  const { job, confirmation } = parseURLStatus(raw, owner);
  if (job.id !== id) return invalid();
  // parseURLJob 이 server_time 을 시간 상한과 함께만 받도록 이미 닫았다
  const serverTime = job.time_limit === undefined ? undefined : String((raw as Record<string, unknown>).server_time);
  return { job, confirmation, serverTime };
}
function sameValue(a: unknown, b: unknown): boolean {
  if (a === b) return true;
  if (Array.isArray(a) || Array.isArray(b))
    return (
      Array.isArray(a) &&
      Array.isArray(b) &&
      a.length === b.length &&
      a.every((value, index) => sameValue(value, b[index]))
    );
  if (!object(a) || !object(b)) return false;
  const keys = Object.keys(a).filter((key) => a[key] !== undefined);
  return (
    keys.length === Object.keys(b).filter((key) => b[key] !== undefined).length &&
    keys.every((key) => sameValue(a[key], b[key]))
  );
}
const authorityRank = { not_issued: 0, issued: 1, consumed: 2, unknown: -1 };
const phaseRank = Object.keys(urlPhaseLabels);
type JobBinding = Pick<URLDiagnosisJob, "id" | "revision" | "source_digest" | "input"> & Partial<URLDiagnosisJob>;
function sameURLJob(a: JobBinding, b: JobBinding): boolean {
  const { started_at: aStart, finished_at: aFinish, time_limit: _aLimit, ...aRest } = a;
  const { started_at: bStart, finished_at: bFinish, time_limit: _bLimit, ...bRest } = b;
  return (
    sameValue(aRest, bRest) &&
    sameURLRunTime(aStart, bStart) &&
    sameURLRunTime(aFinish, bFinish) &&
    preservesURLTimeLimit(a, b) &&
    preservesURLTimeLimit(b, a)
  );
}
/** 시작 시도 전 검증만 새 설치 범위를 표시할 수 있다. 실행 중인 결속은 절대 교체하지 않는다. */
export function matchURLJob(
  result: URLDiagnosisJob,
  current: JobBinding,
  options: { allowPreStartRebind?: boolean } = {},
): URLDiagnosisJob {
  const canRebind =
    options.allowPreStartRebind === true &&
    result.revision > current.revision &&
    !result.preparation_started &&
    !result.started &&
    !result.drain_complete &&
    !result.result_ready &&
    !result.task_id &&
    result.authority_state === "not_issued" &&
    ["awaiting_approval", "ready"].includes(result.state) &&
    current.preparation_started !== true &&
    current.started !== true &&
    (current.state === undefined || ["awaiting_approval", "ready"].includes(current.state));
  if (result.id !== current.id || result.revision < current.revision || !sameURLInput(result.input, current.input))
    return invalid();
  if (result.revision === current.revision) {
    if (current.state !== undefined && !sameURLJob(result, current)) return invalid();
    // 같은 revision에서 상태·known fact가 달라지면 뒤늦은 응답으로 제어권을 복원하지 않는다.
    for (const key of Object.keys(current) as (keyof URLDiagnosisJob)[]) {
      let same: boolean;
      if (key === "started_at" || key === "finished_at") same = sameURLRunTime(result[key], current[key]);
      else if (key === "time_limit")
        same = preservesURLTimeLimit(result, current) && preservesURLTimeLimit(current, result);
      else same = sameValue(result[key], current[key]);
      if (!same) return invalid();
    }
  }
  if (
    !canRebind &&
    (result.source_digest !== current.source_digest ||
      ((current.state !== undefined || Object.hasOwn(current, "scope")) && !sameValue(result.scope, current.scope)))
  )
    return invalid();
  if (
    (current.task_id !== undefined && result.task_id !== current.task_id) ||
    (current.started === true && !result.started) ||
    (current.preparation_started === true && !result.preparation_started) ||
    (current.drain_complete === true && !result.drain_complete) ||
    (current.result_ready === true && !result.result_ready) ||
    !preservesURLRunTiming(result, current) ||
    !preservesURLTimeLimit(result, current) ||
    (current.phase !== undefined && phaseRank.indexOf(result.phase) < phaseRank.indexOf(current.phase)) ||
    (current.authority_state === "consumed" && result.authority_state !== "consumed") ||
    (current.authority_state === "unknown" && result.authority_state !== "unknown") ||
    (current.authority_state !== undefined &&
      result.authority_state !== "unknown" &&
      authorityRank[result.authority_state] < authorityRank[current.authority_state]) ||
    (current.state === "stopping" && ["preparing", "running"].includes(result.state)) ||
    (current.state !== undefined &&
      ["completed", "cancelled", "failed", "unknown"].includes(current.state) &&
      !sameURLJob(result, current))
  )
    return invalid();
  if (current.model_usage) {
    if (!result.model_usage) return invalid();
    const counters = [
      "requests",
      "input_tokens",
      "output_tokens",
      "reserved_input_tokens",
      "reserved_output_tokens",
      "cost_usd_micros",
    ] as const;
    for (const key of counters) if (result.model_usage[key] < current.model_usage[key]) return invalid();
    if ((result.model_usage.reserved_cost_usd_micros ?? 0) < (current.model_usage.reserved_cost_usd_micros ?? 0))
      return invalid();
    if ((result.model_usage.unknown_usage_calls ?? 0) < (current.model_usage.unknown_usage_calls ?? 0))
      return invalid();
    if ((result.model_usage.cache_read_input_tokens ?? 0) < (current.model_usage.cache_read_input_tokens ?? 0))
      return invalid();
  }
  return result;
}
export async function commandURLDiagnosis(
  current: URLDiagnosisJob,
  action: "validate" | "start" | "stop",
  owner: string,
  key?: string,
  confirmation?: { externalTransferConfirmed?: boolean },
): Promise<URLDiagnosisJob> {
  if (action === "start" && !ref(key)) return invalid();
  // 외부 모델 회차의 시작은 운영자의 시작 확인을 external_transfer_confirmed 로 싣는다(호출 화면이 명시적으로 공급, scope 에서
  // 만들지 않음). 제품 설치는 외부 전송 동의를 설치 단위 기록으로 판정해 이 칸으로 동의를 대신하지 않고(2026-11-26),
  // 제품이 아닌 URL 준비 경로(개발 · 평가)는 지금처럼 이 칸을 회차 확인으로 쓴다(#965 리뷰 최민준 P2).
  const externalStart = action === "start" && current.scope?.model?.external_transfer === true;
  const externalTransferConfirmed = confirmation?.externalTransferConfirmed === true;
  if (externalStart && !externalTransferConfirmed) {
    throw new ApiError(400, "external_transfer_confirmation_required");
  }
  const result = matchURLJob(
    parseURLJob(
      await apiFetch<unknown>(
        `${base}/drafts/${encodeURIComponent(current.id)}/${action}`,
        {
          method: "POST",
          redirect: "error",
          ...(key ? { headers: { "Idempotency-Key": key } } : {}),
          body: JSON.stringify({
            version,
            expected_revision: current.revision,
            ...(externalStart ? { external_transfer_confirmed: externalTransferConfirmed } : {}),
          }),
        },
        false,
      ),
      owner,
    ),
    current,
    { allowPreStartRebind: action === "validate" },
  );
  if (action === "validate" && (result.preparation_started || !["ready", "awaiting_approval"].includes(result.state)))
    return invalid();
  if (action === "start" && ["ready", "awaiting_approval"].includes(result.state)) return invalid();
  return result;
}

/** 조회용 식별자와 동일 요청 payload만 보관한다. 상태·승인·비밀정보를 신뢰하거나 저장하지 않는다. */
export type URLDiagnosisHandle = {
  kind?: "created";
  ownerContext: string;
  creationKey: string;
  input: URLDiagnosisInput;
  id?: string;
  revision?: number;
  sourceDigest?: string;
  startKey?: string;
  startRevision?: number;
  /** 재결속 금지 latch일 뿐 서버 상태·실행 허가가 아니다. */
  bindingLocked?: true;
};
/** 서버에서 재발견한 조회 결속. 생성/시작 키를 발급하거나 승계하지 않는다. */
export type URLRecoveredHandle = {
  kind: "recovered";
  ownerContext: string;
  input: URLDiagnosisInput;
  id: string;
  revision: number;
  sourceDigest: string;
  bindingLocked: true;
  creationKey?: never;
  startKey?: never;
  startRevision?: never;
};
export type URLJobHandle = URLDiagnosisHandle | URLRecoveredHandle;
const SELECTION_KEY = "abc2lab.urlDiagnosisSelection.v1";
export function readURLSelection(owner: string): { ownerContext: string; id: string } | null {
  try {
    const v: unknown = JSON.parse(sessionStorage.getItem(SELECTION_KEY) ?? "null");
    if (v === null) return null;
    if (!object(v) || !digest(owner) || v.ownerContext !== owner || !ref(v.id)) return invalid();
    exact(v, ["ownerContext", "id"]);
    return { ownerContext: owner, id: v.id };
  } catch {
    try {
      sessionStorage.removeItem(SELECTION_KEY);
    } catch {
      /* 저장 불가 시 힌트 없이 조회한다. */
    }
    return null;
  }
}
const HANDLE_KEY = "abc2lab.urlDiagnosisHandle.v2";
export function storeURLHandle(handle: URLJobHandle | null): void {
  try {
    if (handle?.kind === "recovered") {
      // 조회 선택은 이 브라우저가 만든 회차의 생성/시작 키를 대체하지 않는다.
      sessionStorage.setItem(SELECTION_KEY, JSON.stringify({ ownerContext: handle.ownerContext, id: handle.id }));
      return;
    }
    sessionStorage.removeItem(SELECTION_KEY);
    // 회차별 외부 시험 계정 동의는 시작을 보내기 전까지 메모리에서만 유지한다. 새로고침으로 동의를 재사용해 시작하지 않는다.
    // 시작을 보낸 뒤(startKey)에는 같은 진단을 다시 시작할 수 없으므로(canStart 가 startSent 로 막힘) 동의가 다시 쓰일
    // 길이 없다. 그때는 저장해 새로고침해도 진행 중 점검을 이어 보고 중지할 수 있게 한다.
    if (handle && (!handle.input.external_test_accounts || handle.startKey !== undefined))
      sessionStorage.setItem(HANDLE_KEY, JSON.stringify(handle));
    else sessionStorage.removeItem(HANDLE_KEY);
  } catch {
    /* 저장 불가 시 조회 핸들을 메모리에만 유지한다. */
  }
}
export function readURLHandle(owner: string): URLDiagnosisHandle | null {
  try {
    const v: unknown = JSON.parse(sessionStorage.getItem(HANDLE_KEY) ?? "null");
    if (v === null) return null;
    if (!object(v) || !digest(owner) || v.ownerContext !== owner || !ref(v.creationKey)) return invalid();
    exact(v, [
      "ownerContext",
      "kind",
      "creationKey",
      "input",
      "id",
      "revision",
      "sourceDigest",
      "startKey",
      "startRevision",
      "bindingLocked",
    ]);
    if (v.kind !== undefined && v.kind !== "created") return invalid();
    if (v.bindingLocked !== undefined && v.bindingLocked !== true) return invalid();
    const input = parseInput(v.input);
    // 시작을 보내지 않은 동의 핸들은 저장하지 않으므로, 저장소에 있으면 버린다(시작 키 형식은 아래에서 따로 본다)
    if (input.external_test_accounts && v.startKey === undefined) return invalid();
    if (v.id !== undefined && (!ref(v.id) || !natural(v.revision) || !v.revision || !digest(v.sourceDigest)))
      return invalid();
    if (v.id === undefined && (v.revision !== undefined || v.sourceDigest !== undefined)) return invalid();
    if (
      v.startKey !== undefined &&
      (!ref(v.startKey) ||
        !v.id ||
        !natural(v.startRevision) ||
        !v.startRevision ||
        v.startRevision > Number(v.revision))
    )
      return invalid();
    if (v.startKey === undefined && v.startRevision !== undefined) return invalid();
    return {
      ownerContext: owner,
      creationKey: v.creationKey,
      input,
      ...(v.id ? { id: String(v.id), revision: Number(v.revision), sourceDigest: String(v.sourceDigest) } : {}),
      ...(v.startKey ? { startKey: String(v.startKey), startRevision: Number(v.startRevision) } : {}),
      ...(v.bindingLocked ? { bindingLocked: true as const } : {}),
    };
  } catch {
    try {
      // 잘못된 생성 핸들만 버린다. 별도로 검증하는 조회 선택은 보존한다.
      sessionStorage.removeItem(HANDLE_KEY);
    } catch {
      /* 저장소에 접근할 수 없으면 핸들 없이 조회한다. */
    }
    return null;
  }
}
export function matchURLHandle(job: URLDiagnosisJob, handle: URLJobHandle): URLDiagnosisJob {
  if (!sameURLInput(job.input, handle.input)) return invalid();
  if (handle.id)
    matchURLJob(
      job,
      {
        id: handle.id,
        revision: handle.revision ?? 0,
        source_digest: handle.sourceDigest ?? "",
        input: handle.input,
      },
      { allowPreStartRebind: handle.kind !== "recovered" && !handle.startKey && !handle.bindingLocked },
    );
  return job;
}
export const urlReasonLabels: Record<string, string> = {
  installation_unavailable: "설치자의 보호된 실행 설정을 사용할 수 없어요.",
  installation_model_invalid:
    "모델 설치·제공자·비용 한도 또는 승인 만료·소비 여부를 확인해야 해요. 운영자에게 새 승인을 요청해 주세요.",
  installation_check_failed: "모델 키·프로필 또는 보호된 설치가 바뀌었거나 사용할 수 없어요. 운영자가 확인해야 해요.",
  approval_expired: "설치된 진단 승인이 만료됐어요.",
  external_transfer_consent_required:
    "이 설치의 외부 전송 동의가 없어 외부 모델 점검을 시작할 수 없어요. 새 점검 화면에서 관리자가 한 번 동의해 주세요.",
  model_budget_invalid: "승인된 모델 요청·토큰·USD 예산을 결속할 수 없어요.",
  model_usage_unknown: "모델 응답·사용량·비용을 확인하지 못했어요. 예약을 유지하고 후속 호출을 차단했어요.",
  status_read_failed:
    "실행 상태를 정한 횟수만큼 다시 물어도 확인하지 못해 실행을 멈췄어요. 결과를 확인하지 못했어요. 취소나 완료로 보지 않아요.",
  diagnostic_logging_incomplete:
    "실행은 끝났지만 진단 기록(운영 로그) 일부가 남지 않았어요. 진단 결과와 감사 기록은 영향을 받지 않아요.",
  planning_failed: "모델 계획 준비가 완료되지 않았어요. 상태와 사용량을 확인해 주세요.",
  model_mode_unsupported: "이 모델 실행 방식은 현재 자동 준비에서 지원하지 않아요. 다른 모델로 전환하지 않아요.",
  path_not_approved: "이 URL 경로는 설치된 승인 범위에 없어요.",
  target_not_approved: "이 대상은 설치된 승인 범위에 없어요.",
  target_connection_unavailable: "대상 연결 검증을 완료하지 못했어요. 승인 상태와 보호 기록을 확인해 주세요.",
  target_connection_timeout: "대상 연결 검증이 제한 시간 안에 끝나지 않았어요.",
  profile_not_found: "이 모델 프로필을 사용할 수 없어요.",
  protocol_unsupported: "이 대상의 프로토콜은 현재 진단 경로에서 지원하지 않아요.",
  unsupported_protocol: "이 대상의 프로토콜은 현재 진단 경로에서 지원하지 않아요.",
  approval_required: "설치자 승인이 필요해요.",
  approval_changed: "설치된 승인 내용이 바뀌었어요.",
  // 회차 시작 때 E③ 리셋 게이트 · 대상 묶기가 거절한 사유(e3contract.CheckRunStart · attachRun, 계약
  // e3-product-confirmation-interface.md §8). 회차는 모델 단계 전에 failed 로 끝나고 대상 요청은 없다
  reset_confirmation_missing:
    "지난 확정 단계가 대상에 쓴 기록이 있는데 리셋 확인이 없어 시작하지 않았어요. 새 점검 화면에서 대상 리셋을 확인해 주세요.",
  previous_markers_present:
    "지난 점검이 남긴 시험 객체가 대상에 남아 있어 시작하지 않았어요. 대상을 리셋한 뒤 다시 시작해 주세요.",
  reset_state_unavailable: "대상 리셋 상태를 확인하지 못해 시작하지 않았어요.",
  target_changed: "실행 준비 뒤 대상 승인 세대가 바뀌어 시작하지 않았어요.",
  target_approval_changed: "대상 승인이 바뀌어 점검을 대상에 묶지 못해 시작하지 않았어요.",
  budget_exhausted: "승인된 실행·모델 예산이 소진됐어요.",
  unknown: "준비 또는 실행 결과를 확인하지 못했어요.",
  // 실행 실패 · 결과 불명 · 중지 사유(#979 B1, 계약 run-outcome-states §3.1, 사용자 11/29). 중지(cancelled)는 운영자 중지와
  // 그 밖의 까닭(대상 철회 · 계정 변경 · 재확인 실패 · 진행 저장 실패 · 시간 한도)이 갈려 보이게 쓴다
  stop_requested: "운영자가 점검을 멈췄어요.",
  target_ended: "대상 승인이 철회되거나 만료돼 점검을 멈췄어요.",
  account_binding_changed: "결속한 시험 계정이 해제·만료되거나 바뀌어 점검을 멈췄어요.",
  authority_recheck_failed: "실행 중 설치·위임을 다시 확인하지 못해 점검을 멈췄어요.",
  progress_save_failed: "점검 진행 상태를 저장하지 못해 점검을 멈췄어요.",
  run_time_limit_reached: "회차 실행 시간 한도에 닿아 점검이 끊겼어요.",
  installation_changed: "실행 중 설치 내용이 바뀌어 점검을 멈췄어요.",
  // 보내기 전 검사(docs/contracts/model-input-presend-check.md): 모델 요청에 우리 보호 값이 들어 있어 그 호출을 보내지 않고 회차를 멈춤.
  // '보호 값'만 쓰면 대상 쪽 비밀로 읽히기 쉬워 우리 쪽 값(제어 비밀 · 판정 표식)임을 말하고, 러너가 무효로 분류하는 회차임을 같이 보인다(#1011 리뷰 P3)
  model_input_protected_value:
    "모델에 보낼 요청에 제어 비밀이나 판정 표식 같은 우리 쪽 보호 값이 들어 있어 그 요청을 보내지 않고 점검을 멈췄어요. 이 회차는 무효예요.",
  execution_closure_unconfirmed: "실행 마감과 결과 저장을 확인하지 못했어요. 완료로 보지 않아요.",
  execution_result_unconfirmed: "마감은 확인했지만 실행 결과가 없거나 형식이 맞지 않아요.",
  task_creation_unconfirmed: "점검 작업이 만들어졌는지 확인하지 못했어요.",
  diagnostic_binding_failed: "진단 기록을 점검 작업에 묶었는지 확인하지 못했어요.",
  preparation_drain_unconfirmed: "준비 단계 정리가 끝났는지 확인하지 못했어요.",
  authority_issuance_unconfirmed: "실행 권한이 발급됐는지 확인하지 못했어요.",
  gateway_startup_unconfirmed: "진단 실행기가 켜졌는지 확인하지 못했어요.",
  gateway_start_unconfirmed: "진단 실행 시작을 확인하지 못했어요.",
  gateway_unavailable: "진단 실행기에 연결하지 못했어요.",
  planning_exploration_failed: "탐색 단계에서 실패했어요.",
  planning_workflow_blocked: "진단 흐름이 막혀 점검 계획을 시작하지 못했어요.",
  planning_authority_rejected: "실행 권한 확인이 거부돼 점검 계획을 시작하지 못했어요.",
  planning_lease_invalid: "전송 통제 실행 결속을 확인하지 못해 점검 계획을 시작하지 못했어요.",
  planning_e2_acquire_failed:
    "전송 통제 실행을 열지 못해 진단을 이어가지 못했어요. 이전 점검의 감사 기록이 남아 있으면 운영자의 E② 복구가 필요해요.",
  planning_context_closed: "점검 계획을 준비하는 중에 실행이 끝났어요.",
  engine_task_failed: "진단 엔진 작업이 실패했어요.",
  timeout: "실행 시한이 지나 실패로 끝났어요.",
  task_binding_failed: "점검 작업을 실행에 묶지 못했어요.",
  e2_policy_failed: "전송 통제 정책을 불러오지 못했어요.",
  drain_failed: "진행 중인 요청을 정리하지 못했어요.",
  audit_failed: "감사 기록을 남기지 못해 새 요청을 멈췄어요.",
  execution_failed: "진단 실행이 실패했어요.",
  workflow_failed: "진단 흐름이 실패했어요.",
  workflow_projection_failed: "진단 흐름 마감 기록을 저장하지 못했어요.",
  database_unavailable: "데이터베이스에 연결하지 못했어요.",
  diagnostic_logging_unavailable: "진단 운영 로그를 쓸 수 없어 시작하지 않았어요.",
  external_consent_unrecorded: "외부 전송 동의 기록을 남기지 못해 시작하지 않았어요.",
  preparation_host_failed: "점검 준비 환경을 띄우지 못했어요.",
  workflow_storage_unavailable: "진단 흐름 저장소를 쓸 수 없어 시작하지 않았어요.",
};
/**
 * 앞부분이 같은 사유 묶음의 문구(계약의 `planning_task_*` · `closure_*`). 정확한 문구가 없을 때만 쓴다 — 감독자 마감 검사 ·
 * 계획 준비 사유는 이름이 늘어나도 '서버 사유 있음'으로만 보이지 않게
 */
const URL_REASON_PREFIX_LABELS: ReadonlyArray<readonly [string, string]> = [
  ["closure_", "실행 마감 검사에서 기록이 맞지 않아 실패로 끝났어요."],
  ["planning_", "점검 계획을 준비하는 단계에서 멈췄어요."],
];
/** 사유 코드의 화면 문구: 정확한 문구 → 묶음 앞부분. 모르는 코드는 undefined(부르는 쪽이 '서버 사유 있음' 등으로) */
export function urlReasonLabel(code: string): string | undefined {
  if (Object.hasOwn(urlReasonLabels, code)) return urlReasonLabels[code];
  return URL_REASON_PREFIX_LABELS.find(([prefix]) => code.startsWith(prefix))?.[1];
}
/** 새 시작 거절 사유(서버 diagnosisprep/start_refusal.go와 같은 닫힌 목록). 문구는 화면이 정한다. */
export const URL_BUSY_REASONS = [
  "run_active",
  "run_stopping",
  "candidate_verification_active",
  "closure_unconfirmed",
  "release_available",
  "release_pending_restart",
  "recovery_unsupported",
  "multiple_blockers",
  "e2_host_recovery_required",
  "e2_host_unavailable",
] as const;
export type URLBusyReason = (typeof URL_BUSY_REASONS)[number];

/** 409 busy 거절의 사유. 사유가 없거나(구 서버) 목록 밖이면 undefined — 그때는 기존 busy 안내를 쓴다. */
export function urlBusyReason(cause: unknown): URLBusyReason | undefined {
  if (!(cause instanceof ApiError) || cause.status !== 409 || cause.message !== "busy") return undefined;
  return URL_BUSY_REASONS.find((reason) => reason === cause.busyReason);
}

/**
 * 새 시작 거절 사유별 화면 안내(docs/contracts/workbench-backend-additions-2026-11-27.md §2). 사유는 시작을 허용하거나
 * 잠금을 풀지 않는다 — 무엇이 막고 있는지와 다음에 할 일만 말한다. 사유가 없거나 목록 밖이면 기존 409 안내를 쓴다.
 */
export const urlBusyReasonLabels: Record<URLBusyReason, string> = {
  run_active: "다른 점검이 진행 중이라 새 점검을 시작하지 않았어요. 그 점검이 끝나면 시작해 주세요.",
  run_stopping: "다른 점검이 중지·마감 중이라 시작하지 않았어요. 잠시 뒤 상태를 다시 조회해 주세요.",
  candidate_verification_active: "선택 후보 검증이 진행 중이라 시작하지 않았어요. 검증이 끝나면 시작해 주세요.",
  closure_unconfirmed:
    "이전 점검의 결과나 마감을 확인하지 못해 시작하지 않았어요. 조금 기다리거나 운영자에게 알려 주세요.",
  release_available: "멈춘 이전 점검이 새 시작을 막고 있어요. 운영자가 새 점검 화면의 '멈춘 작업 해제'로 풀 수 있어요.",
  release_pending_restart: "멈춘 작업 해제가 기록됐고 재기동을 기다리고 있어요. 재기동 뒤 상태를 다시 조회해 주세요.",
  recovery_unsupported: "이 설치는 화면에서 멈춘 작업을 해제할 수 없어요. 운영자가 전체 재기동으로 복구해야 해요.",
  multiple_blockers: "여러 작업이 새 시작을 막고 있어요. 운영자 확인이 필요해요.",
  // 시작 전 E② 감사 Host 확인(#1046). 복구 필요는 운영자가 서버에서 오프라인으로 풀어야 하고 멈춘 작업 해제와는 다른 길이다
  e2_host_recovery_required:
    "E② 복구 필요 · 이전 점검이 남긴 전송 통제 감사 기록이 열려 있어 새 점검을 시작하지 않았어요. 운영자가 서버에서 오프라인 E② 복구를 마친 뒤 다시 시작해 주세요. 멈춘 작업 해제로는 풀리지 않아요.",
  e2_host_unavailable:
    "E② 감사 Host가 응답하지 않거나 다른 실행이 쓰고 있어 새 점검을 시작하지 않았어요. 잠시 뒤 다시 시작하고, 계속되면 운영자에게 알려 주세요.",
};

export function urlDiagnosisError(cause: unknown): string {
  if (cause instanceof ApiError) {
    if (cause.status === 401) return "로그인이 만료됐어요. 다시 로그인한 뒤 같은 진단의 상태를 조회해 주세요.";
    if (cause.status === 403) return "이 진단을 조회하거나 실행할 권한이 없어요.";
    if (cause.status === 404)
      return "저장된 요청을 찾지 못했어요. 실행되지 않았다고 단정하거나 자동 재전송하지 않아요.";
    if (cause.message === "budget_exhausted")
      return "승인된 실행·모델 예산이 소진됐어요. 새 실행을 자동으로 만들지 않아요.";
    if (cause.message === "external_transfer_confirmation_required")
      return "외부 모델 점검은 비용 상한 · 범위 시작 확인에 체크해야 시작할 수 있어요.";
    if (cause.message === "approval_required")
      return "설치자 승인이 필요해요. URL 입력이나 사용자 확인만으로 실행 권위가 생기지 않아요.";
    const busy = urlBusyReason(cause);
    if (busy) return urlBusyReasonLabels[busy];
    if (cause.status === 409) return "승인 범위·설정 세대·실행 상태가 바뀌었어요. 현재 상태를 다시 조회해 주세요.";
    if (cause.status === 422) return "입력 또는 서버 응답 계약을 확인하지 못했어요. 실행·완료로 판단하지 않아요.";
    if (cause.status === 503) return "준비 서비스의 응답을 확인하지 못했어요. 같은 진단의 상태만 다시 조회해 주세요.";
  }
  return "응답을 확인하지 못했어요. 자동 재전송하지 않고 같은 진단의 상태만 다시 조회해 주세요.";
}

export function parseWorkflowLimits(v: unknown): WorkflowLimits {
  if (
    !object(v) ||
    v.format !== "abc2lab.workbench-flow/v1" ||
    !natural(v.max_pages) ||
    v.max_pages < 1 ||
    v.max_pages > MAX_WORKFLOW_PAGES ||
    !natural(v.max_endpoints) ||
    v.max_endpoints < 1 ||
    v.max_endpoints > MAX_WORKFLOW_ENDPOINTS ||
    !natural(v.max_response_bytes) ||
    v.max_response_bytes < 4096 ||
    v.max_response_bytes > 2097152 ||
    typeof v.allow_reversible_writes !== "boolean"
  )
    return invalid();
  exact(v, ["format", "max_pages", "max_endpoints", "max_response_bytes", "allow_reversible_writes"]);
  return v as WorkflowLimits;
}
