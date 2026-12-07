import { useCallback, useEffect, useRef, useState } from "react";

/**
 * ABC2LAB UI ↔ 엔진 API 클라이언트.
 *
 * 호출 경로: 브라우저 → `/api/*` (Next rewrite, dev) 또는 임베드 SPA → Go 서버(:8787).
 * 인증: 엔진의 유용한 엔드포인트는 전부 Bearer 토큰 필수.
 *
 * 로그인: LoginScreen 이 signIn 으로 토큰을 받는다. 인증이 끊기면 subscribeAuthRequired 로 알려
 * 화면이 로그인으로 돌아간다.
 * 토큰은 이 탭의 메모리에만 둔다(브라우저 저장소에 쓰지 않음). 새로고침 · 새 탭은 서버가 심은 HttpOnly 갱신 쿠키로
 * restoreSession 이 토큰을 다시 받는다.
 *
 */

/** 로그인할 때마다 새 객체를 만든다. 늦게 온 응답이 지금 세션의 것인지 객체 동일성으로 가린다. */
type Session = { token: string };

let session: Session | null = null;
let loginGeneration = 0;
const sessionListeners = new Set<(signedIn: boolean) => void>();
/** 로그인 주체 교체와 로그아웃을 조회 상태에 즉시 알린다. 토큰은 전달하지 않는다. */
export function subscribeSessionChanged(listener: (signedIn: boolean) => void): () => void {
  sessionListeners.add(listener);
  return () => {
    sessionListeners.delete(listener);
  };
}

/**
 * 관리 API 토큰은 이 탭의 메모리에만 둔다(#29). 브라우저 저장소에 두면 화면에 스크립트 주입이 생겼을 때 토큰이 그대로
 * 읽혀 나가고 브라우저를 닫아도 남는다. 새로고침 · 새 탭은 /api/auth/refresh 가 HttpOnly 갱신 쿠키(스크립트가 못 읽음,
 * 갱신 경로에만 실림)로 토큰을 다시 준다(#29 C안, 2026-12-02). API 는 지금처럼 Bearer 만 받으므로 CSRF 구조는 그대로다.
 */
const LEGACY_TOKEN_KEY = "abc2lab.devToken";
let legacyTokenDropped = false;

/** 예전 화면이 localStorage 에 남긴 토큰을 한 번 지운다. 다시 읽어 쓰지 않는다. */
function dropLegacyToken(): void {
  if (legacyTokenDropped) return;
  legacyTokenDropped = true;
  try {
    localStorage.removeItem(LEGACY_TOKEN_KEY);
  } catch {
    /* localStorage 불가(프라이빗 모드 등) — 지울 것도 없다 */
  }
}

// 화면이 이 모듈을 읽는 순간(부팅) 지운다. 세션 확인 때 지우면 설치 상태 조회가 연결 실패(offline)·초기 설정 전
// (uninitialized)으로 일찍 끝나는 길에서 옛 토큰이 남는다(#1020 리뷰 P1). 사전 렌더(서버)에는 localStorage 가 없어 건너뛴다.
if (typeof window !== "undefined") dropLegacyToken();

async function ensureSession(): Promise<Session | null> {
  return session;
}

/**
 * 로그아웃이 보낸 쿠키 지우기 요청. 갱신은 이것이 끝난 뒤 보내 지워질 쿠키로 로그인을 되살리지 않게 한다.
 * 로그인은 기다리지 않는다(로그아웃 응답이 안 와도 로그인은 되어야 한다). 늦은 지우기가 새 쿠키를 지우면 새로고침 때
 * 다시 로그인할 뿐이다.
 */
let pendingLogout: Promise<void> = Promise.resolve();
/** 로그아웃 이전에 시작한 로그인 응답이 갱신 쿠키를 다시 심지 못하도록 요청을 추적한다. */
const pendingLoginRequests = new Set<Promise<Response>>();
/** 겹쳐 부른 세션 복원은 갱신 요청 하나를 같이 기다린다. */
let pendingRefresh: Promise<boolean> | null = null;

/** 서버 갱신 쿠키를 지운다. 실패하면 쿠키가 남아 새로고침 때 로그인이 이어질 수 있어 콘솔에 남긴다. */
function sendLogout(): Promise<void> {
  const warn = (detail: unknown) => console.warn("로그아웃 쿠키 지우기 실패", detail);
  try {
    return fetch("/api/auth/logout", { method: "POST", cache: "no-store" }).then((res) => {
      if (!res.ok) warn(res.status);
    }, warn);
  } catch (err) {
    warn(err);
    return Promise.resolve();
  }
}

/** 갱신 쿠키로 접근 토큰을 다시 받는다. 쿠키가 없거나 무효 · 갱신 경로가 없는 서버 · 연결 실패는 모두 false(다시 로그인). */
async function refreshSession(): Promise<boolean> {
  await pendingLogout;
  // 기다리는 사이 사람이 로그인했으면 그 세션을 따른다(갱신을 보내지 않음).
  if (session) return true;
  const generation = loginGeneration;
  let token: unknown;
  try {
    const res = await fetch("/api/auth/refresh", { method: "POST", cache: "no-store" });
    if (res.ok) token = ((await res.json()) as { token?: unknown })?.token;
  } catch {
    // 연결 실패 · 비 JSON 은 갱신 실패다(로그인 화면).
  }
  // 응답을 기다리는 사이 로그인 · 로그아웃이 있었으면 받은 토큰은 버리고 지금 세션을 따른다.
  if (generation !== loginGeneration || session) return session !== null;
  if (typeof token !== "string" || !token) return false;
  startSession(token);
  return true;
}

export class ApiError extends Error {
  status: number;
  /** 서버가 오류와 함께 준 칸 이름(예: 정책 선언 400 의 `types[0].create.path`). 값이 아니라 위치만 담긴다. */
  field?: string;
  /** 오류 본문이 `{error: {code, retryable}}` 봉투(KG 조회 v1 §5.4)일 때의 고정 code·재조회 가능 여부. */
  code?: string;
  retryable?: boolean;
  /** 새 시작 거절(`busy`)의 고정 사유 코드(docs/url-diagnosis-preparation.md '새 시작 거절 사유'). 모양만 검사한다. */
  busyReason?: string;
  /** 오류 본문의 고정 세부 사유(`{error, reason}`, 예: 선택 검증 409 candidate_learned_login_unusable). 모양만 검사한다. */
  reason?: string;
  constructor(status: number, message: string, field?: string) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    if (field) this.field = field;
  }
}

/** 봉투 오류 code 로 받는 모양 — 소문자 식별자만(값·문장이 섞여 오면 버린다). */
const ERROR_CODE = /^[a-z][a-z0-9_]{0,63}$/;

/** 오류 본문의 칸 이름으로 받는 모양 — 이름·첨자·점만(값이 섞여 오면 버린다). */
const ERROR_FIELD = /^[A-Za-z0-9_.[\]]{1,128}$/;

const authListeners = new Set<() => void>();

/** 재시도로도 인증을 회복하지 못했을 때 호출된다. 화면을 로그인으로 돌리는 데 쓴다. */
export function subscribeAuthRequired(listener: () => void): () => void {
  authListeners.add(listener);
  return () => {
    authListeners.delete(listener);
  };
}

function startSession(value: string): Session {
  session = { token: value };
  for (const listener of sessionListeners) listener(true);
  return session;
}

function dropSession(): void {
  loginGeneration++;
  session = null;
  for (const listener of sessionListeners) listener(false);
}

function requireSignIn(): void {
  dropSession();
  for (const listener of authListeners) listener();
}

async function responseError(res: Response): Promise<ApiError> {
  let message = `HTTP ${res.status}`;
  let field: string | undefined;
  let code: string | undefined;
  let retryable: boolean | undefined;
  let busyReason: string | undefined;
  let reason: string | undefined;
  try {
    const body = (await res.json()) as { error?: unknown; field?: unknown; busy_reason?: unknown; reason?: unknown };
    if (typeof body?.error === "string" && body.error) message = body.error;
    if (body?.error === "busy" && typeof body.busy_reason === "string" && ERROR_CODE.test(body.busy_reason))
      busyReason = body.busy_reason;
    // 봉투 오류: code 와 retryable 둘 다 모양이 맞을 때만 받는다
    const e = body?.error as { code?: unknown; retryable?: unknown } | null | undefined;
    if (e && typeof e === "object" && typeof e.code === "string" && ERROR_CODE.test(e.code)) {
      if (typeof e.retryable === "boolean") {
        code = e.code;
        retryable = e.retryable;
        message = e.code;
      }
    }
    if (typeof body?.field === "string" && ERROR_FIELD.test(body.field)) field = body.field;
    if (typeof body?.reason === "string" && ERROR_CODE.test(body.reason)) reason = body.reason;
  } catch {
    /* 본문 없음/비 JSON */
  }
  const err = new ApiError(res.status, message, field);
  if (busyReason !== undefined) err.busyReason = busyReason;
  if (reason !== undefined) err.reason = reason;
  if (code !== undefined) {
    err.code = code;
    err.retryable = retryable;
  }
  return err;
}

/**
 * 이 탭의 세션을 확인한다. 메모리에 토큰이 없으면(새로고침 · 새 탭) 갱신 쿠키로 한 번 다시 받는다.
 * 토큰의 유효성은 첫 API 응답이 판단한다.
 */
export async function restoreSession(): Promise<boolean> {
  if ((await ensureSession()) !== null) return true;
  pendingRefresh ??= refreshSession().finally(() => {
    pendingRefresh = null;
  });
  return pendingRefresh;
}

/** 연결 실패는 status 0 인 ApiError 로 알린다. 실패한 시도는 세션을 남기지 않는다. */
export async function signIn(username: string, password: string): Promise<void> {
  const generation = ++loginGeneration;
  let res: Response;
  try {
    const request = fetch("/api/auth/login", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ username, password }),
      cache: "no-store",
    });
    pendingLoginRequests.add(request);
    void request.then(
      () => pendingLoginRequests.delete(request),
      () => pendingLoginRequests.delete(request),
    );
    res = await request;
  } catch {
    throw new ApiError(0, "엔진에 연결하지 못했어요.");
  }
  if (!res.ok) throw await responseError(res);
  const data = (await res.json()) as { token?: string };
  if (!data.token) throw new ApiError(502, "로그인 응답을 확인하지 못했어요.");
  if (generation !== loginGeneration) throw new ApiError(409, "authentication_changed");
  startSession(data.token);
}

/** 이 탭의 토큰을 버리고 서버 갱신 쿠키도 지운다(다른 탭의 메모리 토큰은 그 탭이 닫히거나 만료될 때까지 남는다). */
export function signOut(): void {
  requireSignIn();
  // 브라우저는 늦게 도착한 로그인 응답의 Set-Cookie를 나중에 적용한다.
  // 로그아웃 전에 시작된 로그인 응답을 받은 뒤 쿠키를 지워야 새로고침 때 다시 로그인되지 않는다.
  const earlierLogins = [...pendingLoginRequests];
  pendingLogout = earlierLogins.length
    ? Promise.allSettled(earlierLogins).then(() => sendLogout())
    : sendLogout();
}

/** 로그인 없이 읽을 수 있는 설치 상태. initialized=false 면 비밀번호가 아직 없다. */
export async function readAuthStatus(): Promise<{ initialized: boolean }> {
  const res = await fetch("/api/auth/status", { cache: "no-store" });
  if (!res.ok) throw await responseError(res);
  return (await res.json()) as { initialized: boolean };
}

/** 엔진 API 호출. path 는 `/api/...` 전체 경로. 401 이면 토큰을 버리고 한 번만 재로그인·재시도. */
export async function apiFetch<T>(path: string, init: RequestInit = {}, retryAuth = true): Promise<T> {
  const sent = await ensureSession();
  const res = await authenticatedResponse(path, init, retryAuth);
  if (res.status === 204) return undefined as T;
  const result = (await res.json()) as T;
  if (sent !== session) throw new ApiError(401, "authentication_changed");
  return result;
}

async function authenticatedResponse(path: string, init: RequestInit, retryAuth: boolean): Promise<Response> {
  const sent = await ensureSession();
  const headers = new Headers(init.headers);
  if (sent) headers.set("Authorization", `Bearer ${sent.token}`);
  if (init.body != null && !headers.has("Content-Type")) headers.set("Content-Type", "application/json");

  const res = await fetch(path, { ...init, headers });

  if (res.status === 401) {
    // 응답을 기다리는 사이 세션이 바뀌었으면 이 401 은 지나간 세션의 것이다. 이 요청만 실패로 끝내고 지금 세션은 건드리지 않는다.
    if (retryAuth && sent === session) {
      dropSession();
      return authenticatedResponse(path, init, false);
    }
    // 재시도로 회복하지 못했거나 재전송하면 안 되는 요청(승인 결정·중지)이다.
    const error = await responseError(res);
    // 본문을 읽는 사이에도 세션이 바뀔 수 있어 읽은 뒤에 확인한다.
    if (sent === session) requireSignIn();
    throw error;
  }
  if (sent !== session) throw new ApiError(401, "authentication_changed");
  if (!res.ok) throw await responseError(res);
  return res;
}

/** 목록처럼 상한이 있는 JSON 응답은 파싱 전에 수신 바이트를 제한한다. */
export async function apiFetchLimitedJSON(path: string, maxBytes: number, init: RequestInit = {}): Promise<unknown> {
  if (!Number.isSafeInteger(maxBytes) || maxBytes < 1) throw new ApiError(422, "invalid_response_limit");
  const sent = await ensureSession();
  const response = await authenticatedResponse(path, init, false);
  const reader = response.body?.getReader();
  if (!reader) throw new ApiError(422, "invalid_contract");
  const chunks: Uint8Array[] = [];
  let size = 0;
  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      size += value.byteLength;
      if (size > maxBytes) {
        await reader.cancel();
        throw new ApiError(422, "response_limit");
      }
      chunks.push(value);
    }
  } finally {
    reader.releaseLock();
  }
  if (sent !== session) throw new ApiError(401, "authentication_changed");
  const bytes = new Uint8Array(size);
  let at = 0;
  for (const chunk of chunks) {
    bytes.set(chunk, at);
    at += chunk.byteLength;
  }
  try {
    return JSON.parse(new TextDecoder("utf-8", { fatal: true }).decode(bytes));
  } catch {
    throw new ApiError(422, "invalid_contract");
  }
}

/** Authenticated download; never put a bearer token in an href or query string. */
export async function apiFetchBlob(
  path: string,
  init: RequestInit = {},
  expectedType:
    | "text/html"
    | "image/png"
    | "application/vnd.openxmlformats-officedocument.wordprocessingml.document" = "text/html",
): Promise<Blob> {
  const sent = await ensureSession();
  const res = await authenticatedResponse(path, { ...init, cache: "no-store", redirect: "error" }, true);
  if (res.headers.get("Content-Type")?.split(";", 1)[0].trim().toLowerCase() !== expectedType) {
    throw new ApiError(422, "보고서 응답 형식을 확인할 수 없습니다.");
  }
  // Download only. Do not navigate to or render the authenticated HTML in this origin.
  const data = await res.arrayBuffer();
  if (sent !== session) throw new ApiError(401, "authentication_changed");
  return new Blob([data], {
    type: expectedType === "image/png" ? "image/png" : "application/octet-stream",
  });
}

/**
 * 읽기 전용 리소스 훅: 마운트 시(및 deps 변경 시) fetch + 수동 reload. 로딩/에러/데이터 제공.
 * deps 를 주면 그 값이 바뀔 때 재조회한다(항상 마운트돼 있는 화면이 선택 task 등 입력에 반응해야 할 때).
 * deps 를 생략하면 마운트 때 1회만 조회한다.
 */
export function useApiResource<T>(
  fetcher: () => Promise<T>,
  deps: readonly unknown[] = [],
): {
  data: T | null;
  loading: boolean;
  error: string | null;
  fetchedAt: number | null;
  reload: () => void;
} {
  const [data, setData] = useState<T | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [fetchedAt, setFetchedAt] = useState<number | null>(null);
  const requestVersion = useRef(0);
  // fetcher 는 화면마다 인라인으로 만들어 넘기므로 ref 로 고정한다. 재조회 트리거는 deps 가 전담.
  const fetcherRef = useRef(fetcher);
  fetcherRef.current = fetcher;

  // run 은 deps 에만 의존한다(fetcher 는 ref). deps 변경 → run 재생성 → effect 재실행.
  const run = useCallback(() => {
    const version = ++requestVersion.current;
    setData(null);
    setLoading(true);
    setError(null);
    setFetchedAt(null);
    void (async () => {
      try {
        const value = await fetcherRef.current();
        if (version === requestVersion.current) {
          setData(value);
          setFetchedAt(Date.now());
        }
      } catch (e: unknown) {
        if (version === requestVersion.current) setError(e instanceof Error ? e.message : String(e));
      } finally {
        if (version === requestVersion.current) setLoading(false);
      }
    })();
    // biome-ignore lint/correctness/useExhaustiveDependencies: 재조회 트리거는 호출부 deps 로 명시
  }, deps);

  useEffect(() => {
    run();
    // Include manual reloads: their return values are not effect cleanup callbacks.
    return () => {
      requestVersion.current += 1;
    };
  }, [run]);

  return { data, loading, error, fetchedAt, reload: run };
}
