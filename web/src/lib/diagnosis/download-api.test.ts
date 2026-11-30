import { afterEach, expect, it, vi } from "vitest";

afterEach(() => {
  vi.unstubAllGlobals();
  vi.resetModules();
  localStorage.clear();
});
/** 토큰은 이 탭 메모리에만 있으므로 로그인 응답을 먼저 한 번 돌려준다. */
const login = (token: string) =>
  new Response(JSON.stringify({ token }), { headers: { "Content-Type": "application/json" } });

it("uses the existing bearer session without URL credentials and rejects redirects", async () => {
  const fetcher = vi
    .fn()
    .mockResolvedValueOnce(login("synthetic-token"))
    .mockResolvedValue(new Response("<html>safe</html>", { headers: { "Content-Type": "text/html; charset=utf-8" } }));
  vi.stubGlobal("fetch", fetcher);
  const { apiFetchBlob, signIn } = await import("./api");
  await signIn("operator", "synthetic-password");
  const blob = await apiFetchBlob("/api/report/diagnostic?task=42&audience=shared&download=1");
  expect(blob.type).toBe("application/octet-stream");
  const [url, init] = fetcher.mock.calls[1];
  expect(url).not.toContain("synthetic-token");
  expect(init.headers.get("Authorization")).toBe("Bearer synthetic-token");
  expect(init.redirect).toBe("error");
  expect(init.cache).toBe("no-store");
});
it("clears expired auth, retries once and never downloads an error", async () => {
  const fetcher = vi
    .fn()
    .mockResolvedValueOnce(login("expired"))
    .mockResolvedValue(new Response("{}", { status: 401 }));
  vi.stubGlobal("fetch", fetcher);
  const { apiFetchBlob, restoreSession, signIn } = await import("./api");
  await signIn("operator", "synthetic-password");
  await expect(apiFetchBlob("/api/report/diagnostic?task=42")).rejects.toMatchObject({ status: 401 });
  // 로그인 1 + 만료 토큰 1 + 토큰 없이 한 번 다시 1
  expect(fetcher).toHaveBeenCalledTimes(3);
  await expect(restoreSession()).resolves.toBe(false);
});
it("rejects a non-HTML success response", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn().mockResolvedValue(new Response("{}", { headers: { "Content-Type": "application/json" } })),
  );
  const { apiFetchBlob } = await import("./api");
  await expect(apiFetchBlob("/api/report/diagnostic?task=42")).rejects.toMatchObject({ status: 422 });
});
it("requires the explicitly selected Word or PNG media type and keeps image MIME for a verified blob", async () => {
  const word = "application/vnd.openxmlformats-officedocument.wordprocessingml.document";
  const fetcher = vi
    .fn()
    .mockResolvedValueOnce(new Response("PK", { headers: { "Content-Type": word } }))
    .mockResolvedValueOnce(
      new Response(new Uint8Array([137, 80, 78, 71]), { headers: { "Content-Type": "image/png" } }),
    )
    .mockResolvedValueOnce(new Response("<html>unexpected</html>", { headers: { "Content-Type": "text/html" } }))
    .mockResolvedValueOnce(new Response("<svg/>", { headers: { "Content-Type": "image/svg+xml" } }));
  vi.stubGlobal("fetch", fetcher);
  const { apiFetchBlob } = await import("./api");
  expect((await apiFetchBlob("/api/report/diagnostic?task=42&format=docx", {}, word)).type).toBe(
    "application/octet-stream",
  );
  expect((await apiFetchBlob("/api/report/diagnostic/image?task=42", {}, "image/png")).type).toBe("image/png");
  await expect(apiFetchBlob("/api/report/diagnostic?task=42&format=docx", {}, word)).rejects.toMatchObject({
    status: 422,
  });
  await expect(apiFetchBlob("/api/report/diagnostic/image?task=42", {}, "image/png")).rejects.toMatchObject({
    status: 422,
  });
});
