import { beforeEach, describe, expect, it, vi } from "vitest";

// 예전 화면이 토큰을 남기던 localStorage 칸. 지금은 읽지도 쓰지도 않고 지우기만 한다.
const LEGACY_TOKEN_KEY = "abc2lab.devToken";

/** 토큰 값이 브라우저 저장소(localStorage · sessionStorage) 어디에도 없는지 본다. */
function expectNoStoredToken(token: string) {
  for (const store of [localStorage, sessionStorage]) {
    for (let i = 0; i < store.length; i++) {
      const key = store.key(i) ?? "";
      expect(key).not.toContain(token);
      expect(store.getItem(key) ?? "").not.toContain(token);
    }
  }
}

function json(status: number, body: unknown) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

type Seen = { path: string; method: string; auth: string | null };

/**
 * 브라우저가 들고 있는 HttpOnly 갱신 쿠키 흉내. 모듈을 다시 읽어도(새로고침) 남고, 화면 스크립트는 값을 못 본다.
 * 로그인 성공이 심고 로그아웃이 지운다.
 */
const browser: { refreshCookie: boolean } = { refreshCookie: false };

/** 네트워크 경계만 대체한다. "issued" 토큰만 유효한 엔진처럼 응답한다. */
function fakeEngine(responses: { other?: () => Response } = {}) {
  const seen: Seen[] = [];
  vi.stubGlobal("fetch", async (path: string, init: RequestInit = {}) => {
    const auth = new Headers(init.headers).get("Authorization");
    seen.push({ path, method: init.method ?? "GET", auth });
    if (path === "/api/auth/login") {
      const body = JSON.parse(String(init.body)) as { password: string };
      if (body.password === "no-token") return json(200, {});
      if (body.password === "expired") return json(200, { token: "expired" });
      if (body.password !== "right") return json(401, { error: "bad credential" });
      browser.refreshCookie = true;
      return json(200, { token: "issued" });
    }
    if (path === "/api/auth/refresh")
      return browser.refreshCookie ? json(200, { token: "issued" }) : json(401, { error: "unauthorized" });
    if (path === "/api/auth/logout") {
      browser.refreshCookie = false;
      return new Response(null, { status: 204 });
    }
    if (responses.other) return responses.other();
    return auth === "Bearer issued" ? json(200, { ok: true }) : json(401, { error: "unauthorized" });
  });
  return seen;
}

async function freshApi() {
  // 토큰을 모듈 변수에 들고 있으므로 시험마다 새로 읽는다.
  vi.resetModules();
  return import("./api");
}

beforeEach(() => {
  browser.refreshCookie = false;
  localStorage.clear();
  sessionStorage.clear();
  vi.unstubAllGlobals();
  vi.unstubAllEnvs();
});

const AUTO_USER = "dev-user";

type Held = { path: string; method: string; auth: string | null; respond: (response: Response) => void };

/** 응답 시점을 시험이 정하는 엔진. 사람이 하는 로그인만 바로 답하고 매번 다른 토큰을 준다. 갱신 쿠키는 없다. */
function slowEngine() {
  const held: Held[] = [];
  let issued = 0;
  vi.stubGlobal("fetch", (path: string, init: RequestInit = {}) => {
    if (path === "/api/auth/refresh") return Promise.resolve(json(401, { error: "unauthorized" }));
    if (path === "/api/auth/logout") return Promise.resolve(new Response(null, { status: 204 }));
    if (path === "/api/auth/login" && (JSON.parse(String(init.body)) as { username: string }).username !== AUTO_USER) {
      issued += 1;
      return Promise.resolve(json(200, { token: `session-${issued}` }));
    }
    return new Promise<Response>((respond) => {
      held.push({ path, method: init.method ?? "GET", auth: new Headers(init.headers).get("Authorization"), respond });
    });
  });
  return held;
}

async function heldCount(held: Held[], count: number) {
  await vi.waitFor(() => expect(held).toHaveLength(count));
}

describe("지나간 세션의 늦은 401", () => {
  it("읽기 요청의 늦은 401 은 새 세션을 지우지 않고 다시 로그인하라고 알리지 않는다", async () => {
    const held = slowEngine();
    const api = await freshApi();
    const required = vi.fn();
    api.subscribeAuthRequired(required);
    await api.signIn("ABC2LAB", "pw");
    const old = api.apiFetch("/api/tasks");
    await heldCount(held, 1);
    expect(held[0].auth).toBe("Bearer session-1");

    api.signOut();
    await api.signIn("ABC2LAB", "pw");
    held[0].respond(json(401, { error: "expired" }));

    await expect(old).rejects.toMatchObject({ status: 401 });
    expectNoStoredToken("session-2");
    await expect(api.restoreSession()).resolves.toBe(true);
    expect(required).toHaveBeenCalledTimes(1);

    const next = api.apiFetch("/api/next");
    await heldCount(held, 2);
    expect(held[1]).toMatchObject({ path: "/api/next", auth: "Bearer session-2" });
    held[1].respond(json(200, { ok: true }));
    await expect(next).resolves.toEqual({ ok: true });
  });

  it("재전송 금지 요청의 늦은 401 도 새 세션을 지우지 않고 다시 보내지 않는다", async () => {
    const held = slowEngine();
    const api = await freshApi();
    const required = vi.fn();
    api.subscribeAuthRequired(required);
    await api.signIn("ABC2LAB", "pw");
    const old = api.apiFetch("/api/decide", { method: "POST", body: "{}" }, false);
    await heldCount(held, 1);

    api.signOut();
    await api.signIn("ABC2LAB", "pw");
    held[0].respond(json(401, { error: "expired" }));

    await expect(old).rejects.toMatchObject({ status: 401, message: "expired" });
    expectNoStoredToken("session-2");
    await expect(api.restoreSession()).resolves.toBe(true);
    expect(required).toHaveBeenCalledTimes(1);
    expect(held.filter((item) => item.method === "POST")).toHaveLength(1);
  });

  it("401 본문을 읽는 사이 다시 로그인해도 새 세션을 지우지 않는다", async () => {
    const held = slowEngine();
    const api = await freshApi();
    const required = vi.fn();
    api.subscribeAuthRequired(required);
    await api.signIn("ABC2LAB", "pw");
    const old = api.apiFetch("/api/decide", { method: "POST", body: "{}" }, false);
    await heldCount(held, 1);

    let finishBody: (body: unknown) => void = () => undefined;
    const body = new Promise<unknown>((resolve) => {
      finishBody = resolve;
    });
    const bodyRead = vi.fn(() => body);
    held[0].respond({ status: 401, ok: false, json: bodyRead } as unknown as Response);
    await vi.waitFor(() => expect(bodyRead).toHaveBeenCalledTimes(1));

    api.signOut();
    await api.signIn("ABC2LAB", "pw");
    finishBody({ error: "expired" });

    await expect(old).rejects.toMatchObject({ status: 401 });
    expectNoStoredToken("session-2");
    await expect(api.restoreSession()).resolves.toBe(true);
    expect(required).toHaveBeenCalledTimes(1);
  });

  it("같은 세션의 요청 둘이 함께 만료되면 로그인 요구는 한 번만 한다", async () => {
    const held = slowEngine();
    const api = await freshApi();
    const required = vi.fn();
    api.subscribeAuthRequired(required);
    await api.signIn("ABC2LAB", "pw");
    const first = api.apiFetch("/api/first");
    const second = api.apiFetch("/api/second");
    await heldCount(held, 2);

    held[0].respond(json(401, { error: "expired" }));
    await heldCount(held, 3);
    expect(held[2]).toMatchObject({ path: "/api/first", auth: null });
    held[1].respond(json(401, { error: "expired" }));
    await expect(second).rejects.toMatchObject({ status: 401 });
    held[2].respond(json(401, { error: "expired" }));
    await expect(first).rejects.toMatchObject({ status: 401 });

    expect(required).toHaveBeenCalledTimes(1);
    await expect(api.restoreSession()).resolves.toBe(false);
  });
});

describe("명시적 로그인", () => {
  it("개발 환경의 공개 자격증명이 있어도 자동 로그인 요청을 보내지 않는다", async () => {
    const seen = fakeEngine();
    vi.stubEnv("NEXT_PUBLIC_ARTEX_DEV_USER", "dev-user");
    vi.stubEnv("NEXT_PUBLIC_ARTEX_DEV_PASS", "right");
    const api = await freshApi();
    expect(await api.restoreSession()).toBe(false);
    expect(seen.map((item) => item.path)).toEqual(["/api/auth/refresh"]);
  });
});

describe("로그인 세션", () => {
  it("로그인하면 받은 토큰으로 이후 요청을 보낸다", async () => {
    const seen = fakeEngine();
    const api = await freshApi();
    await api.signIn("ABC2LAB", "right");
    await expect(api.apiFetch("/api/tasks")).resolves.toEqual({ ok: true });
    expect(seen.at(-1)).toEqual({ path: "/api/tasks", method: "GET", auth: "Bearer issued" });
    await expect(api.restoreSession()).resolves.toBe(true);
  });

  it("로그인이 거절되면 세션을 남기지 않고 서버 오류를 알린다", async () => {
    fakeEngine();
    const api = await freshApi();
    await expect(api.signIn("ABC2LAB", "wrong")).rejects.toMatchObject({ status: 401, message: "bad credential" });
    await expect(api.restoreSession()).resolves.toBe(false);
  });

  it("토큰 없는 성공 응답은 로그인 성공으로 보지 않는다", async () => {
    fakeEngine();
    const api = await freshApi();
    await expect(api.signIn("ABC2LAB", "no-token")).rejects.toMatchObject({ status: 502 });
    await expect(api.restoreSession()).resolves.toBe(false);
  });

  it("서버에 닿지 못하면 status 0 으로 알린다", async () => {
    vi.stubGlobal("fetch", async () => {
      throw new TypeError("network down");
    });
    const api = await freshApi();
    await expect(api.signIn("ABC2LAB", "right")).rejects.toMatchObject({ status: 0 });
  });

  it("만료된 토큰은 세션을 지우고 로그인이 필요하다고 알린다", async () => {
    fakeEngine();
    const api = await freshApi();
    await api.signIn("ABC2LAB", "expired");
    const required = vi.fn();
    api.subscribeAuthRequired(required);
    await expect(api.apiFetch("/api/tasks")).rejects.toMatchObject({ status: 401 });
    expect(required).toHaveBeenCalledTimes(1);
    await expect(api.restoreSession()).resolves.toBe(false);
  });

  it("재시도 금지 요청은 401 이어도 다시 보내지 않고 로그인을 요구한다", async () => {
    const seen = fakeEngine();
    const api = await freshApi();
    await api.signIn("ABC2LAB", "expired");
    const required = vi.fn();
    api.subscribeAuthRequired(required);
    await expect(api.apiFetch("/api/decide", { method: "POST", body: "{}" }, false)).rejects.toMatchObject({
      status: 401,
    });
    expect(seen.filter((item) => item.path === "/api/decide")).toHaveLength(1);
    expect(required).toHaveBeenCalledTimes(1);
  });

  it("권한 오류(403)는 로그인 만료가 아니므로 세션을 유지한다", async () => {
    fakeEngine({ other: () => json(403, { error: "forbidden" }) });
    const api = await freshApi();
    await api.signIn("ABC2LAB", "right");
    const required = vi.fn();
    api.subscribeAuthRequired(required);
    await expect(api.apiFetch("/api/tasks")).rejects.toMatchObject({ status: 403 });
    expect(required).not.toHaveBeenCalled();
    await expect(api.restoreSession()).resolves.toBe(true);
  });

  it("로그아웃은 세션과 갱신 쿠키를 지우고 구독을 해제한 쪽에는 알리지 않는다", async () => {
    const seen = fakeEngine();
    const api = await freshApi();
    await api.signIn("ABC2LAB", "right");
    const kept = vi.fn();
    const removed = vi.fn();
    api.subscribeAuthRequired(kept);
    api.subscribeAuthRequired(removed)();
    api.signOut();
    expect(kept).toHaveBeenCalledTimes(1);
    expect(removed).not.toHaveBeenCalled();
    await expect(api.restoreSession()).resolves.toBe(false);
    // 갱신은 로그아웃(쿠키 지우기)이 끝난 뒤에 보낸다
    const paths = seen.map((item) => item.path);
    expect(paths.indexOf("/api/auth/logout")).toBeLessThan(paths.indexOf("/api/auth/refresh"));
    expect(browser.refreshCookie).toBe(false);
  });

  it("로그아웃 응답이 늦어도 다시 로그인은 기다리지 않고, 갱신은 지우기가 끝난 뒤 보낸다", async () => {
    let finishLogout: (response: Response) => void = () => undefined;
    const order: string[] = [];
    vi.stubGlobal("fetch", (path: string) => {
      order.push(path);
      if (path === "/api/auth/logout")
        return new Promise<Response>((resolve) => {
          finishLogout = resolve;
        });
      if (path === "/api/auth/refresh") return Promise.resolve(json(401, { error: "unauthorized" }));
      return Promise.resolve(json(200, { token: "issued" }));
    });
    const api = await freshApi();
    api.signOut();
    const restoring = api.restoreSession();
    await api.signIn("ABC2LAB", "right");
    expect(order).toEqual(["/api/auth/logout", "/api/auth/login"]);
    finishLogout(new Response(null, { status: 204 }));
    // 로그인이 먼저 끝났으므로 갱신 결과가 아니라 그 세션을 따른다
    await expect(restoring).resolves.toBe(true);
    expect(order).toEqual(["/api/auth/logout", "/api/auth/login"]);
  });
});

describe("토큰은 이 탭 메모리에만, 새로고침은 갱신 쿠키로", () => {
  it("로그인한 토큰을 브라우저 저장소에 쓰지 않는다", async () => {
    fakeEngine();
    const api = await freshApi();
    await api.signIn("ABC2LAB", "right");
    await expect(api.apiFetch("/api/tasks")).resolves.toEqual({ ok: true });
    expectNoStoredToken("issued");
  });

  it("화면을 새로 읽으면(새로고침) 갱신 쿠키로 토큰을 다시 받아 잇는다", async () => {
    const seen = fakeEngine();
    const before = await freshApi();
    await before.signIn("ABC2LAB", "right");
    const after = await freshApi();
    await expect(after.restoreSession()).resolves.toBe(true);
    await expect(after.apiFetch("/api/tasks")).resolves.toEqual({ ok: true });
    expect(seen.filter((item) => item.path === "/api/tasks").map((item) => item.auth)).toEqual(["Bearer issued"]);
    expectNoStoredToken("issued");
  });

  it("갱신 쿠키가 없으면(로그아웃 뒤 · 처음) 새로고침한 화면은 토큰 없이 로그인을 기다린다", async () => {
    const seen = fakeEngine();
    const before = await freshApi();
    await before.signIn("ABC2LAB", "right");
    before.signOut();
    await vi.waitFor(() => expect(browser.refreshCookie).toBe(false));
    const after = await freshApi();
    await expect(after.restoreSession()).resolves.toBe(false);
    await expect(after.apiFetch("/api/tasks")).rejects.toMatchObject({ status: 401 });
    expect(seen.filter((item) => item.path === "/api/tasks").map((item) => item.auth)).toEqual([null, null]);
  });

  it("겹쳐 부른 세션 복원은 갱신 요청을 하나만 보낸다", async () => {
    const seen = fakeEngine();
    browser.refreshCookie = true;
    const api = await freshApi();
    await expect(Promise.all([api.restoreSession(), api.restoreSession()])).resolves.toEqual([true, true]);
    expect(seen.filter((item) => item.path === "/api/auth/refresh")).toHaveLength(1);
  });

  it("갱신을 기다리는 사이 로그아웃하면 받은 토큰을 쓰지 않는다", async () => {
    const refresh: { finish?: (response: Response) => void } = {};
    vi.stubGlobal("fetch", (path: string) => {
      if (path === "/api/auth/refresh")
        return new Promise<Response>((resolve) => {
          refresh.finish = resolve;
        });
      return Promise.resolve(new Response(null, { status: 204 }));
    });
    const api = await freshApi();
    const signedIn = vi.fn();
    api.subscribeSessionChanged((on) => {
      if (on) signedIn();
    });
    const restoring = api.restoreSession();
    await vi.waitFor(() => expect(refresh.finish).toBeDefined());
    api.signOut();
    refresh.finish?.(json(200, { token: "late" }));
    await expect(restoring).resolves.toBe(false);
    expect(signedIn).not.toHaveBeenCalled();
  });

  it("예전 화면이 localStorage 에 남긴 토큰은 쓰지 않고 지운다", async () => {
    const seen = fakeEngine();
    localStorage.setItem(LEGACY_TOKEN_KEY, "issued");
    const api = await freshApi();
    await expect(api.restoreSession()).resolves.toBe(false);
    expect(localStorage.getItem(LEGACY_TOKEN_KEY)).toBeNull();
    await expect(api.apiFetch("/api/tasks")).rejects.toMatchObject({ status: 401 });
    expect(seen.every((item) => item.auth === null)).toBe(true);
  });

  // 부팅 인증 확인이 세션 확인 전에 끝나는 두 길(#1020 리뷰 P1): 설치 상태 조회 연결 실패 · 초기 설정 전
  async function bootWithLegacyToken(status: () => Promise<Response>) {
    localStorage.setItem(LEGACY_TOKEN_KEY, "issued");
    vi.stubGlobal("fetch", async (path: string) => {
      if (path !== "/api/auth/status") throw new Error(`unexpected ${path}`);
      return status();
    });
    vi.resetModules();
    const { checkLiveAuth } = await import("@/workbench/live/auth");
    return checkLiveAuth();
  }

  it("설치 상태 조회가 연결 실패로 끝나도 옛 토큰을 지운다", async () => {
    await expect(
      bootWithLegacyToken(async () => {
        throw new TypeError("network down");
      }),
    ).resolves.toBe("offline");
    expect(localStorage.getItem(LEGACY_TOKEN_KEY)).toBeNull();
  });

  it("초기 설정 전 설치여도 옛 토큰을 지운다", async () => {
    await expect(bootWithLegacyToken(async () => json(200, { initialized: false }))).resolves.toBe("uninitialized");
    expect(localStorage.getItem(LEGACY_TOKEN_KEY)).toBeNull();
  });
});
