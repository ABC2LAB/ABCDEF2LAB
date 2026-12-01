import { afterEach, describe, expect, it, vi } from "vitest";

import { ApiError, apiFetch } from "./api";
import { URL_BUSY_REASONS, urlBusyReason, urlBusyReasonLabels, urlDiagnosisError } from "./diagnosis-url";
import { readFileSync } from "node:fs";
import { resolve } from "node:path";

// 새 시작 거절(409 busy)의 사유 코드(docs/url-diagnosis-preparation.md '새 시작 거절 사유').
describe("새 시작 거절 사유", () => {
  afterEach(() => vi.unstubAllGlobals());

  async function refused(body: unknown, status = 409): Promise<unknown> {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => new Response(JSON.stringify(body), { status })),
    );
    return apiFetch("/api/diagnoses/v2/drafts/job-1/start", { method: "POST", body: "{}" }).catch((e: unknown) => e);
  }

  it.each(URL_BUSY_REASONS)("서버 사유를 그대로 읽는다: %s", async (reason) => {
    const cause = await refused({ version: "diagnosis-api.v2", error: "busy", busy_reason: reason });
    expect(cause).toBeInstanceOf(ApiError);
    expect(urlBusyReason(cause)).toBe(reason);
  });

  it("구 서버(사유 없음)·목록 밖 사유·busy 아닌 오류는 사유를 만들지 않는다", async () => {
    expect(urlBusyReason(await refused({ version: "diagnosis-api.v2", error: "busy" }))).toBeUndefined();
    expect(
      urlBusyReason(await refused({ version: "diagnosis-api.v2", error: "busy", busy_reason: "job_running" })),
    ).toBeUndefined();
    expect(
      urlBusyReason(
        await refused({ version: "diagnosis-api.v2", error: "budget_exhausted", busy_reason: "run_active" }),
      ),
    ).toBeUndefined();
    expect(
      urlBusyReason(await refused({ version: "diagnosis-api.v2", error: "busy", busy_reason: "run_active" }, 503)),
    ).toBeUndefined();
  });

  it.each(URL_BUSY_REASONS)("화면 안내는 사유별 문구다: %s", async (reason) => {
    const cause = await refused({ version: "diagnosis-api.v2", error: "busy", busy_reason: reason });
    expect(urlDiagnosisError(cause)).toBe(urlBusyReasonLabels[reason]);
    expect(urlBusyReasonLabels[reason]).toMatch(/[가-힣]/);
    expect(urlBusyReasonLabels[reason]).not.toMatch(/[()_]/);
  });

  it("화면 목록은 서버의 닫힌 사유 목록(diagnosisprep/start_refusal.go)과 같다 — 서버가 사유를 더하면 문구 없이 지나가지 않게", () => {
    const go = readFileSync(resolve(process.cwd(), "../diagnosisprep/start_refusal.go"), "utf8");
    const server = [...go.matchAll(/^\tBusy[A-Za-z0-9]+\s*=\s*"([a-z0-9_]+)"$/gm)].map((m) => m[1]);
    expect(server.length).toBeGreaterThanOrEqual(10);
    expect([...URL_BUSY_REASONS].sort()).toEqual([...server].sort());
  });

  it("E② 감사 Host 사유(#1046): 복구 필요는 운영자의 오프라인 복구가 필요하고 멈춘 작업 해제로는 안 풀린다고 말한다", async () => {
    const recovery = urlDiagnosisError(
      await refused({ version: "diagnosis-api.v2", error: "busy", busy_reason: "e2_host_recovery_required" }),
    );
    expect(recovery).toMatch(/^E② 복구 필요/);
    expect(recovery).toContain("운영자가 서버에서 오프라인 E② 복구");
    expect(recovery).toContain("멈춘 작업 해제로는 풀리지 않아요");
    const unavailable = urlDiagnosisError(
      await refused({ version: "diagnosis-api.v2", error: "busy", busy_reason: "e2_host_unavailable" }),
    );
    expect(unavailable).toContain("E② 감사 Host");
    expect(unavailable).toContain("잠시 뒤 다시 시작");
    expect(unavailable).toContain("운영자에게");
    // 꺼져 있을 뿐인 Host 를 복구가 필요한 것처럼 말하지 않는다
    expect(unavailable).not.toContain("복구");
    // 일반 409 문구로 떨어지지 않는다
    const plain = urlDiagnosisError(new ApiError(409, "busy"));
    expect([recovery, unavailable]).not.toContain(plain);
  });

  it("사유가 없거나 목록 밖이면 기존 409 안내 그대로다", async () => {
    const plain = urlDiagnosisError(await refused({ version: "diagnosis-api.v2", error: "busy" }));
    expect(plain).toBe(urlDiagnosisError(new ApiError(409, "busy")));
    expect(plain).toContain("다시 조회");
    expect(
      urlDiagnosisError(await refused({ version: "diagnosis-api.v2", error: "busy", busy_reason: "job_running" })),
    ).toBe(plain);
    expect(Object.values(urlBusyReasonLabels)).not.toContain(plain);
  });
});
