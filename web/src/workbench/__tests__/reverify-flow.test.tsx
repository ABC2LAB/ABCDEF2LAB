// 점검 흐름(탐색 → 진단 → 재현 검증 → 결과)에 맞춘 화면(사용자 12/15): 재현 검증 모아 보기 자료, 단계 게이지의 재현 검증 칸,
// 머리 단계 줄.
import "@testing-library/jest-dom/vitest";

import { act, cleanup, fireEvent, render, renderHook, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { readFileSync } from "node:fs";
import { resolve } from "node:path";

vi.mock("@/lib/diagnosis/api", async (original) => ({
  ...(await original<typeof import("@/lib/diagnosis/api")>()),
  apiFetch: vi.fn(),
}));

import { ApiError, apiFetch } from "@/lib/diagnosis/api";

import { parseVerificationPage } from "../live/candidateVerification";
import { showReportTab, useReportTab } from "../live/reportTab";
import {
  accessMapRefreshKey,
  onAccessMap,
  REVERIFY_READ_CONCURRENCY,
  type ReverifySummary,
  readReverify,
  reverifyRow,
  reverifyStep,
  summarizeReverify,
  useReverify,
} from "../live/reverifyQueue";
import { resetUrl, useUrl } from "../live/urlDiagnosis";
import type { WorkflowSnapshot } from "../live/workflow";
import { Phases } from "../ui/parts";
import { gaugeSegments } from "../views/live/UrlLiveLive";

const fixture = JSON.parse(
  readFileSync(resolve(process.cwd(), "../docs/contracts/fixtures/selected-candidate-llm-verification.json"), "utf8"),
) as { history_examples: ({ case: string } & Record<string, unknown>)[] };
const example = (name: string) => {
  const { case: _c, ...rest } = fixture.history_examples.find((x) => x.case === name) as Record<string, unknown>;
  return rest;
};
const D = (c: string) => c.repeat(64);
const verification = (id: string, name: string, candidate = "7") => ({
  id,
  candidate_id: candidate,
  request_id: `ui-request-${id}`,
  method: "llm/v1",
  original_evidence_digest: D("9"),
  original_evidence_version: 1,
  original_run_ref: "run-1",
  requested_at: "2026-11-26T01:00:00Z",
  ...example(name),
});
const rawPage = (rows: unknown[] = [], over: Record<string, unknown> = {}) => ({
  task_id: "42",
  candidate_id: "7",
  evidence_digest: D("9"),
  automatic: { status: "insufficient", reason: "selected_verification_required" },
  stored_evidence: { state: "available", observation_count: 1 },
  verifications: rows,
  truncated: false,
  ...over,
});
const page = (rows: unknown[] = [], over: Record<string, unknown> = {}) =>
  parseVerificationPage(rawPage(rows, over), "42", "7");

/** 경로의 후보 번호로 그 후보의 이력 쪽(서버는 후보 번호를 되돌려 주고 파서가 맞는지 본다) */
const candidateOf = (path: unknown) => String(path).match(/\/candidates\/(\d+)\//)?.[1] ?? "0";

beforeEach(() => {
  vi.mocked(apiFetch).mockReset();
  resetUrl();
  showReportTab("list");
});
afterEach(cleanup);

describe("재현 검증 모아 보기 자료", () => {
  it("후보 하나의 상태는 마지막 이력(id 가 가장 큰 것)으로: 입력 대기 · 진행 중 · 끝남 · 요청 전", () => {
    expect(reverifyRow("candidate-7", page([]))).toEqual({
      entryId: "candidate-7",
      state: "idle",
      latest: null,
      access: null,
      latestId: null,
      accessReview: false,
    });
    expect(reverifyRow("candidate-7", page([verification("101", "analysis_ready")]))?.state).toBe("waiting");
    expect(reverifyRow("candidate-7", page([verification("101", "awaiting_approval")]))?.state).toBe("waiting");
    expect(reverifyRow("candidate-7", page([verification("101", "running")]))?.state).toBe("active");
    // 앞 이력이 끝났어도 뒤 이력이 진행 중이면 진행 중(순서와 무관하게 id 로)
    expect(
      reverifyRow("candidate-7", page([verification("102", "requested"), verification("101", "model_supported")]))
        ?.state,
    ).toBe("active");
    expect(
      reverifyRow("candidate-7", page([verification("101", "requested"), verification("102", "model_refuted")]))?.state,
    ).toBe("ended");
  });

  it("실패 / 취소 · 만료 · 거부로 멈춘 것은 끝남과 섞지 않는다(절대규칙 5, Codex 리뷰 P1)", () => {
    for (const name of ["failed", "cancelled", "expired"])
      expect(reverifyRow("candidate-7", page([verification("101", name)]))?.state).toBe("stopped");
    // 판정이 판단 불가여도 검증을 마친 것은 끝남(판정은 오른쪽 칸에 있다)
    expect(reverifyRow("candidate-7", page([verification("101", "insufficient")]))?.state).toBe("ended");
  });

  it("접근통제 재현 검증(e3/v1)의 요청됨은 조건(권한 정책 · 비교 기준 · 시험 계정) 답을 기다리는 입력 대기다", () => {
    const access = { ...verification("101", "requested"), method: "e3/v1" };
    expect(reverifyRow("candidate-7", page([access]))?.state).toBe("waiting");
    // 모델 검증(llm/v1)의 요청됨은 서버가 바로 처리하는 진행 중
    expect(reverifyRow("candidate-7", page([verification("101", "requested")]))?.state).toBe("active");
  });

  it("지도 탭의 단계 글: 요청 전 · 기준 답 대기(e3 요청됨) · 처리 상태 글 그대로 (사용자 12/15 — 지도는 IDOR 재현 검증 실시간 보기)", () => {
    const step = (rows: unknown[]) => {
      const r = reverifyRow("candidate-7", page(rows));
      if (!r) throw new Error("no row");
      return reverifyStep(r);
    };
    expect(step([])).toBe("요청 전");
    expect(step([{ ...verification("101", "requested"), method: "e3/v1" }])).toBe("기준 답 대기");
    expect(step([verification("101", "requested")])).toBe("요청됨");
    expect(step([verification("101", "failed")])).toBe("실패");
    expect(step([verification("101", "model_supported")])).toBe("완료");
  });

  it("지도를 다시 읽는 열쇠는 접근통제 재현 검증이 끝난 후보와 마지막 이력 id — 재검증 완료는 바꾸고, 실패 / 진행 / 모델 검증은 넣지 않는다 (Codex 리뷰 P2)", () => {
    const e3 = (id: string, name: string) => ({ ...verification(id, name), method: "e3/v1" });
    const row = (entry: string, rows: unknown[], over: Record<string, unknown> = {}) => {
      const r = reverifyRow(entry, page(rows, over));
      if (!r) throw new Error("no row");
      return r;
    };
    const ended = row("candidate-7", [e3("101", "model_supported")]);
    expect(accessMapRefreshKey([ended])).toBe("candidate-7:101");
    // 같은 후보를 다시 검증해 끝나면 열쇠가 바뀐다(두 번의 읽기 사이에 끝나도 놓치지 않는다)
    expect(accessMapRefreshKey([row("candidate-7", [e3("101", "model_supported"), e3("102", "model_refuted")])])).toBe(
      "candidate-7:102",
    );
    // 실패 · 진행 중 · 모델 검증(llm/v1) 끝남은 지도 판정을 바꾸지 않는다
    expect(accessMapRefreshKey([row("candidate-7", [e3("101", "failed")])])).toBe("");
    expect(accessMapRefreshKey([row("candidate-7", [e3("101", "running")])])).toBe("");
    expect(accessMapRefreshKey([row("candidate-7", [verification("101", "model_supported")])])).toBe("");
  });

  it("지도 탭 줄: IDOR 후보와 인증 없이 열림으로 분류가 바뀐 후보는 넣고 BFLA · 분류 없음은 넣지 않는다 (Codex 리뷰 P2)", () => {
    const cls = (c: string) => ({ access_class: { class: c, direct_object_reference: false, source: "program" } });
    const r = (over: Record<string, unknown>) => reverifyRow("candidate-7", page([], over));
    expect(onAccessMap(r(cls("bola")) as never)).toBe(true);
    expect(onAccessMap(r(cls("anonymous_open")) as never)).toBe(true);
    expect(onAccessMap(r(cls("bfla")) as never)).toBe(false);
    expect(onAccessMap(r({}) as never)).toBe(false);
  });

  it("선택 검증 대상이 아니고 이력도 없으면 재현 검증 후보가 아니다. 이력이 있으면 대상이 아니어도 남긴다", () => {
    const off = { automatic: { status: "confirmed", reason: "automatic_confirmed" } };
    expect(reverifyRow("candidate-7", page([], off))).toBeNull();
    expect(reverifyRow("candidate-7", page([verification("101", "model_supported")], off))?.state).toBe("ended");
  });

  it("접근통제 분류를 같이 담는다(지도에 그려지는 IDOR 와 아직 안 그리는 BFLA 를 가른다)", () => {
    const bfla = { access_class: { class: "bfla", direct_object_reference: false, source: "candidate" } };
    expect(reverifyRow("candidate-7", page([], bfla))?.access).toBe("bfla");
  });

  it("후보 항목만 읽고, 404 · 진단 미완 409 는 줄로 두지 않고, 그 밖의 실패는 상태를 짓지 않고 따로 센다", async () => {
    vi.mocked(apiFetch).mockImplementation(async (path) => {
      const p = String(path);
      const c = candidateOf(path);
      if (p.includes("/candidates/1/")) return rawPage([verification("101", "running", c)], { candidate_id: c });
      if (p.includes("/candidates/2/")) throw new ApiError(404, "not_found");
      if (p.includes("/candidates/3/")) throw new ApiError(409, "diagnosis_not_completed");
      if (p.includes("/candidates/4/")) throw new ApiError(500, "internal");
      if (p.includes("/candidates/5/")) return { broken: true };
      return rawPage([], { candidate_id: c });
    });
    const read = await readReverify(
      "42",
      ["finding-9", "candidate-1", "candidate-2", "candidate-3", "candidate-4", "candidate-5", "candidate-6"],
      undefined,
    );
    // 발견 항목(finding-9)은 부르지 않는다
    expect(vi.mocked(apiFetch).mock.calls.map(([p]) => String(p))).not.toContain(expect.stringContaining("finding"));
    expect(vi.mocked(apiFetch)).toHaveBeenCalledTimes(6);
    expect(read.rows.map((r) => [r.entryId, r.state])).toEqual([
      ["candidate-1", "active"],
      ["candidate-6", "idle"],
    ]);
    expect(read.failed).toEqual(["candidate-4", "candidate-5"]);
    expect(read.notCompleted).toBe(true);
    expect(summarizeReverify(read)).toEqual({
      waiting: 0,
      active: 1,
      idle: 1,
      stopped: 0,
      ended: 0,
      total: 2,
      failed: 2,
      notCompleted: true,
      stale: false,
    });
  });

  it(`한꺼번에 몰아 보내지 않는다(동시에 ${REVERIFY_READ_CONCURRENCY}건까지)`, async () => {
    let now = 0;
    let most = 0;
    vi.mocked(apiFetch).mockImplementation(async (path) => {
      now += 1;
      most = Math.max(most, now);
      await new Promise((r) => setTimeout(r, 1));
      now -= 1;
      return rawPage([], { candidate_id: candidateOf(path) });
    });
    const ids = Array.from({ length: 11 }, (_, i) => `candidate-${i + 1}`);
    const read = await readReverify("42", ids);
    expect(read.rows).toHaveLength(11);
    expect(most).toBe(REVERIFY_READ_CONCURRENCY);
  });
});

describe("다시 읽기 주기 (후보 전체를 읽으므로 보이는 자리에서만)", () => {
  it("주기를 끈 자리(보고서의 다른 탭)에서는 진행 중이 있어도 다시 읽지 않고, 켜면 진행 중 주기로 다시 읽는다(Codex 리뷰 P2)", async () => {
    vi.useFakeTimers();
    try {
      vi.mocked(apiFetch).mockImplementation(async (path) =>
        rawPage([verification("101", "running", candidateOf(path))], { candidate_id: candidateOf(path) }),
      );
      const ids = ["candidate-1", "candidate-2"];
      const reads = () => vi.mocked(apiFetch).mock.calls.length;
      const off = { activeMs: 0, idleMs: 0 };
      const on = { activeMs: 4000, idleMs: 15000 };
      const { result, rerender } = renderHook(({ p }) => useReverify("42", ids, true, p), {
        initialProps: { p: off },
      });
      await act(async () => {
        await vi.advanceTimersByTimeAsync(10);
      });
      expect(reads()).toBe(2);
      expect(result.current.data?.rows.every((r) => r.state === "active")).toBe(true);
      await act(async () => {
        await vi.advanceTimersByTimeAsync(20000);
      });
      expect(reads()).toBe(2);
      // [재현 검증] 탭을 열면 바로 한 번, 그 뒤 진행 중 주기로
      rerender({ p: on });
      await act(async () => {
        await vi.advanceTimersByTimeAsync(10);
      });
      expect(reads()).toBe(4);
      await act(async () => {
        await vi.advanceTimersByTimeAsync(4100);
      });
      expect(reads()).toBe(6);
    } finally {
      vi.useRealTimers();
    }
  });
});

describe("지도 탭의 다시 읽기 주기", () => {
  it("counts 가 있으면 그 줄의 진행 중만 4초 주기를 가른다 — 지도에 그리지 않는 BFLA 만 진행 중이면 쉬는 주기 (Codex 리뷰 P3)", async () => {
    vi.useFakeTimers();
    try {
      // 후보 1은 BFLA 진행 중, 후보 2는 IDOR 요청 전
      vi.mocked(apiFetch).mockImplementation(async (path) => {
        const id = candidateOf(path);
        const c = id === "1" ? "bfla" : "bola";
        return rawPage(id === "1" ? [verification("101", "running", id)] : [], {
          candidate_id: id,
          access_class: { class: c, direct_object_reference: false, source: "program" },
        });
      });
      const ids = ["candidate-1", "candidate-2"];
      const reads = () => vi.mocked(apiFetch).mock.calls.length;
      renderHook(() => useReverify("42", ids, true, { activeMs: 4000, idleMs: 15000, counts: onAccessMap }));
      await act(async () => {
        await vi.advanceTimersByTimeAsync(10);
      });
      expect(reads()).toBe(2);
      // BFLA 진행 중만으로는 4초마다 읽지 않는다
      await act(async () => {
        await vi.advanceTimersByTimeAsync(4100);
      });
      expect(reads()).toBe(2);
      // 쉬는 주기(15초)로는 읽어 새로 생긴 IDOR 상태를 옮겨 온다
      await act(async () => {
        await vi.advanceTimersByTimeAsync(11000);
      });
      expect(reads()).toBe(4);
    } finally {
      vi.useRealTimers();
    }
  });
});

const flow = {
  mode: "user_approval_v1",
  stage: "completed",
  paused: false,
  initial_completed: true,
  deep_runs: 2,
  deep_closed: 2,
  counts: { visited: 4, found: 3 },
  limits: { max_pages: 4 },
  plan: [],
  endpoints: [],
} as unknown as WorkflowSnapshot;
const sum = (over: Partial<ReverifySummary>): ReverifySummary => ({
  waiting: 0,
  active: 0,
  idle: 0,
  stopped: 0,
  ended: 0,
  total: 0,
  failed: 0,
  notCompleted: false,
  stale: false,
  ...over,
});
const verifyCells = (n: ReverifySummary | null) =>
  (gaugeSegments(flow, true, n) ?? []).slice(2).map((x) => `${x.label}|${x.tone}|${x.pct}|${x.sub}`);

describe("단계 게이지의 재현 검증 칸 (결과 저장 뒤)", () => {
  it("진행 중이면 끝난 수 / 요청 수로 채우고, 입력 대기 · 요청 전은 빗금으로 기다린다", () => {
    expect(verifyCells(sum({ active: 1, ended: 1, idle: 3, total: 5 }))).toEqual([
      "재현 검증|run|50|진행 1 / 끝남 1",
      "결과|wait|0|",
    ]);
    expect(verifyCells(sum({ waiting: 2, idle: 1, total: 3 }))[0]).toBe("재현 검증|hold|0|입력 대기 2건");
    expect(verifyCells(sum({ idle: 4, total: 4 }))[0]).toBe("재현 검증|hold|0|요청 전 4건");
  });

  it("요청한 것이 다 끝났거나 고를 후보가 없으면 결과까지 꽉 찬다", () => {
    expect(verifyCells(sum({ ended: 2, idle: 1, total: 3 }))).toEqual([
      "재현 검증|done|100|끝남 2건",
      "결과|done|100|보고서",
    ]);
    expect(verifyCells(sum({}))).toEqual(["재현 검증|done|100|고를 후보 없음", "결과|done|100|보고서"]);
  });

  it("후보 상태를 못 읽었으면 숫자를 짓지 않는다(절대규칙 5)", () => {
    expect(verifyCells(null)[0]).toBe("재현 검증|hold|0|보고서에서 후보 고르기");
    expect(verifyCells(sum({ failed: 1, total: 0 }))).toEqual([
      "재현 검증|hold|0|후보 1건 상태를 읽지 못함",
      "결과|wait|0|",
    ]);
    // 일부만 못 읽어도 나머지가 끝났다고 끝으로 세지 않는다
    expect(verifyCells(sum({ failed: 1, ended: 2, total: 2 }))[0]).toBe("재현 검증|hold|0|후보 1건 상태를 읽지 못함");
  });

  it("실패 / 취소 · 다시 읽기 실패 · 재현 검증 판이 아닌 후보가 있으면 끝으로 세지 않는다(Codex 리뷰 P1 · P2)", () => {
    expect(verifyCells(sum({ stopped: 1, ended: 1, total: 2 }))).toEqual([
      "재현 검증|hold|0|실패 / 취소 1건",
      "결과|wait|0|",
    ]);
    expect(verifyCells(sum({ ended: 2, total: 2, stale: true }))[0]).toBe("재현 검증|hold|0|상태를 다시 읽지 못함");
    expect(verifyCells(sum({ notCompleted: true }))[0]).toBe("재현 검증|hold|0|재현 검증할 수 없는 후보 있음");
    expect(verifyCells(sum({ ended: 1, total: 1, notCompleted: true }))[0]).toBe(
      "재현 검증|hold|0|재현 검증할 수 없는 후보 있음",
    );
  });
});

function setRun(over: { stage: string; result_ready: boolean }) {
  useUrl.setState({
    job: { task_id: "42", state: "running", started: true, result_ready: over.result_ready } as never,
    flow: { stage: over.stage, paused: false } as never,
  });
}

describe("머리 단계 줄: 자산 탐색 → 진단 → 재현 검증 → 결과 보기", () => {
  it("단계 칸은 넷이고 범위 확인 칸은 없다. 결과 저장 전에는 재현 검증 · 결과 보기를 누를 수 없다", () => {
    setRun({ stage: "diagnosing", result_ready: false });
    const { container } = render(<Phases phase="live" />);
    const nav = container.querySelector("nav") as HTMLElement;
    // 자산 탐색은 끝나 번호 대신 체크
    expect(nav).toHaveTextContent(/^자산 탐색2진단3재현 검증4결과 보기$/);
    expect(screen.queryByRole("link", { name: /범위 확인/ })).toBeNull();
    expect(screen.getByRole("link", { name: /진단/ })).toHaveAttribute("aria-current", "step");
    expect(screen.queryByRole("link", { name: /재현 검증/ })).toBeNull();
    expect(screen.queryByRole("link", { name: /결과 보기/ })).toBeNull();
  });

  it("범위 확인 화면은 진단 칸에 표시하고, 사람이 범위를 고를 차례면 진단 칸이 범위 확인 화면으로 간다", () => {
    setRun({ stage: "awaiting_selection", result_ready: false });
    render(<Phases phase="scope" />);
    const diag = screen.getByRole("link", { name: /진단/ });
    expect(diag).toHaveAttribute("aria-current", "step");
    expect(diag).toHaveAttribute("href", "#scope");
  });

  it("결과가 저장되면 재현 검증 · 결과 보기가 보고서의 그 탭을 연다", () => {
    setRun({ stage: "completed", result_ready: true });
    render(<Phases phase="live" />);
    const verify = screen.getByRole("link", { name: /재현 검증/ });
    const result = screen.getByRole("link", { name: /결과 보기/ });
    expect(verify).toHaveAttribute("href", "#report");
    expect(result).toHaveAttribute("href", "#report");
    // 재현 검증은 운영자가 고르는 단계라 체크하지 않는다. 앞 두 단계는 끝남
    expect(verify).toHaveTextContent(/^3재현 검증$/);
    expect(screen.getByRole("link", { name: /진단/ })).toHaveAttribute("title", "이 점검에서 끝난 단계");
    fireEvent.click(verify);
    expect(useReportTab.getState().tab).toBe("verify");
    fireEvent.click(result);
    expect(useReportTab.getState().tab).toBe("list");
  });

  it("보고서 화면에서는 고른 탭에 따라 재현 검증 · 결과 보기 중 하나가 지금 단계다", () => {
    setRun({ stage: "completed", result_ready: true });
    const onCurrent = vi.fn();
    render(<Phases phase="verify" onCurrent={onCurrent} />);
    expect(screen.getByRole("link", { name: /재현 검증/ })).toHaveAttribute("aria-current", "step");
    // 같은 보고서 화면의 다른 탭 칸을 눌러도 안쪽 페이지(발견 상세)를 닫는다
    fireEvent.click(screen.getByRole("link", { name: /결과 보기/ }));
    expect(onCurrent).toHaveBeenCalledTimes(1);
    // 다른 화면 칸은 닫기를 부르지 않는다
    fireEvent.click(screen.getByRole("link", { name: /자산 탐색/ }));
    expect(onCurrent).toHaveBeenCalledTimes(1);
  });

  it("다른 점검으로 바뀌면 보고서는 취약점 목록 탭부터", () => {
    setRun({ stage: "completed", result_ready: true });
    showReportTab("verify");
    useUrl.setState({ job: { task_id: "43", state: "completed", started: true, result_ready: true } as never });
    expect(useReportTab.getState().tab).toBe("list");
  });
});
