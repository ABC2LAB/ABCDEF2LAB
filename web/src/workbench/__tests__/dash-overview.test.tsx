// 통합 대시보드(전체 보기): 보기 전환 · 끝까지 못 간 점검의 0건을 0 으로 세지 않기 · 추이를 대상별로 묶기 · 전송 통제 낱말 ·
// 같은 눈금 막대
import "@testing-library/jest-dom/vitest";

import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import { ApiError } from "@/lib/diagnosis/api";
import type { URLRunSummary } from "@/lib/diagnosis/diagnosis-runs";
import { catalog } from "@/lib/diagnosis/diagnosis-url-fixtures";

import { useFindingPick } from "../live/findingPick";
import { resetUrl } from "../live/urlDiagnosis";
import { resetUrlRuns } from "../live/urlRunList";
import { type Shell, ShellContext } from "../shell";
import {
  byTime,
  cutOf,
  Donut,
  E2_PARTS,
  type EndedRun,
  type EndedStat,
  e2CardSubOf,
  e2ReadOf,
  e2TallyOf,
  endedStatOf,
  type FollowupPair,
  fixTallyOf,
  followupPairsOf,
  groupTrend,
  hostParts,
  isDashVuln,
  mapLimit,
  needsRetry,
  partialNoteOf,
  pickVuln,
  ratedVulnRows,
  sevParts,
  sourceOf,
  ThinBar,
  TrendChart,
  type TrendCol,
  targetGroupsOf,
  unratedNoteText,
  usableStat,
  type Vuln,
  type VulnRow,
  VulnTable,
  vulnRowsOf,
  withFollowup,
} from "../views/live/DashOverview";
import { UrlDashboardLive } from "../views/live/UrlDashboardLive";
import s from "../workbench.module.css";

const noop = () => undefined;
const shell: Shell = {
  route: "dashboard",
  navSeq: 1,
  narrow: false,
  phone: false,
  reduce: false,
  inspOpen: false,
  railOpen: false,
  railNewAtRoute: false,
  goTo: noop,
  openInsp: noop,
  closeInsp: noop,
  openRail: noop,
  closeRail: noop,
  foldRail: noop,
  dashPick: noop,
};
const mount = () =>
  render(
    <ShellContext.Provider value={shell}>
      <UrlDashboardLive />
    </ShellContext.Provider>,
  );
const modeRadio = (name: string) =>
  within(screen.getByRole("radiogroup", { name: "대시보드 보기" })).getByRole("radio", { name });

beforeEach(() => {
  localStorage.clear();
  resetUrl({ kind: "v2", catalog });
  resetUrlRuns();
  // 준비 서비스 health 는 이 시험이 보지 않는다(없는 서버처럼)
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => new Response("", { status: 404 })),
  );
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

it("대시보드 보기: 처음엔 전체(통합 대시보드), 점검별로 바꾸면 점검 하나 대시보드 — 고른 보기는 이 브라우저에 기억한다", async () => {
  mount();
  const kpis = await screen.findByRole("region", { name: "조치 현황" });
  // 칸 이름: 미조치 → 수정 미확인(수정됐다고 확인 안 된 것 전부, 사용자 11/30)
  expect(within(kpis).getByText("수정 미확인")).toBeInTheDocument();
  expect(within(kpis).queryByText("미조치")).toBeNull();
  expect(modeRadio("전체")).toBeChecked();

  fireEvent.click(modeRadio("점검별"));
  expect(modeRadio("점검별")).toBeChecked();
  expect(screen.queryByRole("region", { name: "조치 현황" })).toBeNull();
  expect(localStorage.getItem("abc2lab-dash-mode")).toBe("run");

  // 다시 열면 기억한 보기로
  cleanup();
  mount();
  expect(await screen.findByRole("radiogroup", { name: "대시보드 보기" })).toBeInTheDocument();
  expect(modeRadio("점검별")).toBeChecked();
  expect(screen.queryByRole("region", { name: "조치 현황" })).toBeNull();

  fireEvent.click(modeRadio("전체"));
  expect(await screen.findByRole("region", { name: "조치 현황" })).toBeInTheDocument();
  expect(localStorage.getItem("abc2lab-dash-mode")).toBe("all");
});

const stat = (n: Partial<EndedStat> = {}) =>
  ({
    confirmed: 0,
    aiReview: 0,
    suspected: 0,
    undecided: 0,
    sev: { crit: 0, hi: 0, mid: 0, lo: 0, info: 0, none: 0 },
    items: [],
    e2: "absent",
    pv: "ok",
    ...n,
  }) as EndedStat;
const row = (id: string, state: string, at: string): URLRunSummary =>
  ({ id, state, finished_at: at, started_at: at, report_available: true }) as unknown as URLRunSummary;
const col = (id: string, state: string, at: string, host: string | null, st: EndedRun["stat"]): TrendCol => ({
  row: row(id, state, at),
  run: { host, hostFailed: false, stat: st },
});

it("끝까지 못 간 점검: 진단 실패 · 중지만 가른다", () => {
  expect(cutOf("failed" as URLRunSummary["state"])).toBe("failed");
  expect(cutOf("cancelled" as URLRunSummary["state"])).toBe("stopped");
  expect(cutOf("completed" as URLRunSummary["state"])).toBeNull();
});

it("끝까지 못 간 점검의 0건은 판정이 없는 것 — 0 으로 세지 않는다(규칙 5). 정상 종료의 0건은 0 이다", () => {
  const zero: EndedRun = { host: "a.example", hostFailed: false, stat: stat() };
  expect(usableStat({ state: "completed" } as URLRunSummary, zero)).toBe(zero.stat);
  expect(usableStat({ state: "failed" } as URLRunSummary, zero)).toBeNull();
  // 3초 만에 중지한 점검의 0건도 같다
  expect(usableStat({ state: "cancelled" } as URLRunSummary, zero)).toBeNull();
  // 남은 결과가 있으면 그 일부는 쓴다
  const some: EndedRun = { host: "a.example", hostFailed: false, stat: stat({ aiReview: 2 }) };
  expect(usableStat({ state: "failed" } as URLRunSummary, some)).toBe(some.stat);
  expect(usableStat({ state: "cancelled" } as URLRunSummary, some)).toBe(some.stat);
  // 결과 없음 · 못 읽음 · 읽기 전
  expect(
    usableStat({ state: "completed" } as URLRunSummary, { host: null, hostFailed: false, stat: "none" }),
  ).toBeNull();
  expect(
    usableStat({ state: "completed" } as URLRunSummary, { host: null, hostFailed: false, stat: "error" }),
  ).toBeNull();
  expect(usableStat({ state: "completed" } as URLRunSummary, undefined)).toBeNull();
});

it("추이는 같은 대상끼리 묶고(묶음 안은 시간 순), 가장 최근에 점검한 대상을 오른쪽 끝에 둔다", () => {
  const cols = [
    col("1", "completed", "2026-11-13T01:00:00Z", "shop.example", stat({ confirmed: 3 })),
    col("2", "completed", "2026-11-15T01:00:00Z", "api.example", stat({ confirmed: 2 })),
    col("3", "completed", "2026-11-17T01:00:00Z", "blog.example", stat({ confirmed: 2 })),
    col("4", "completed", "2026-11-20T01:00:00Z", "shop.example", stat({ confirmed: 2 })),
    col("5", "completed", "2026-11-25T01:00:00Z", "api.example", stat({ confirmed: 2 })),
    col("6", "completed", "2026-11-26T01:00:00Z", "shop.example", stat({ confirmed: 1 })),
  ];
  const groups = groupTrend(cols);
  expect(groups.map((g) => g.host)).toEqual(["blog.example", "api.example", "shop.example"]);
  expect(groups.map((g) => g.cols.map((c) => c.row.id))).toEqual([["3"], ["2", "5"], ["1", "4", "6"]]);
});

it("주소를 못 읽은 점검은 그 점검 하나가 한 묶음이다(다른 점검과 섞지 않는다)", () => {
  const a: TrendCol = {
    row: { ...row("x1", "completed", "2026-11-01T00:00:00Z"), display_name: "첫 점검" },
    run: undefined,
  };
  const b: TrendCol = {
    row: { ...row("x2", "completed", "2026-11-02T00:00:00Z"), display_name: "첫 점검" },
    run: undefined,
  };
  const groups = groupTrend([a, b]);
  expect(groups).toHaveLength(2);
  expect(groups.map((g) => g.key)).toEqual(["run:x1", "run:x2"]);
});

it("묶음 이름은 점 뒤 · 콜론 앞에서 꺾는다", () => {
  expect(hostParts("nodegoat.test:9443").map((p) => p.part)).toEqual(["nodegoat.", "test", ":9443"]);
  const at = hostParts("a.a.a").map((p) => p.at);
  expect(new Set(at).size).toBe(at.length);
  expect(hostParts("localhost").map((p) => p.part)).toEqual(["localhost"]);
});

it("추이 차트: 대상 이름 줄 · 끝까지 못 간 점검 표식(진단 실패 ✕ · 중지 ■) · 정상 종료 0건은 0", () => {
  const onOpen = vi.fn();
  const groups = groupTrend([
    col("1", "cancelled", "2026-11-22T01:00:00Z", "admin.example", stat()),
    col("2", "failed", "2026-11-23T01:00:00Z", "fail.example", stat()),
    col("3", "completed", "2026-11-24T01:00:00Z", "zero.example", stat()),
    col("4", "cancelled", "2026-11-25T01:00:00Z", "part.example", stat({ aiReview: 2 })),
    col("5", "completed", "2026-11-26T01:00:00Z", "shop.example", stat({ confirmed: 1, undecided: 1 })),
  ]);
  render(<TrendChart groups={groups} onOpen={onOpen} />);
  // 대상마다 묶음 하나, 이름은 묶음 밑에
  for (const host of ["admin.example", "fail.example", "zero.example", "part.example", "shop.example"])
    expect(screen.getByRole("listitem", { name: `${host} · 점검 1회` })).toBeInTheDocument();

  // 대시보드 글엔 괄호 덧말을 쓰지 않는다(사용자 11/27)
  const stopped = screen.getByRole("button", { name: /admin\.example — 중지 · 판정 없음$/ });
  expect(within(stopped).getAllByText("■").length).toBeGreaterThan(0);
  expect(within(stopped).queryByText("0")).toBeNull();

  const failed = screen.getByRole("button", { name: /fail\.example — 진단 실패 · 판정 없음$/ });
  expect(within(failed).getAllByText("✕").length).toBeGreaterThan(0);

  // 정상으로 끝난 0건은 진짜 0 이다
  const zero = screen.getByRole("button", { name: /zero\.example — 확정 0 · 검토 필요 0/ });
  // 막대 자리의 0 하나 + 말풍선의 판정 세 갈래 수(정책상 허용은 대시보드에 없다, 사용자 11/30)
  expect(within(zero).getAllByText("0")).toHaveLength(4);
  expect(zero).not.toHaveTextContent("정책상 허용");

  // 중지했어도 남은 결과는 그리고, 일부라는 것을 적는다
  const partial = screen.getByRole("button", { name: /part\.example — 중지 · 일부 결과 · 확정 0 · 검토 필요 2/ });
  expect(within(partial).getByText("중지 · 남은 결과만")).toBeInTheDocument();

  screen.getByRole("button", { name: /shop\.example — 확정 1/ }).click();
  expect(onOpen).toHaveBeenCalledWith(expect.objectContaining({ id: "5" }));
  for (const b of screen.getAllByRole("button"))
    expect(b.getAttribute("aria-label") ?? b.textContent).not.toMatch(/[()]/);
});

it("얇은 막대: max 를 주면 그 목록의 가장 큰 합에 대한 비율로(같은 눈금), 안 주면 꽉 찬 길이", () => {
  const parts = [
    { cls: "ov-vc", n: 2 },
    { cls: "ov-vr", n: 4 },
  ];
  const { container, rerender } = render(<ThinBar parts={parts} max={12} />);
  const fill = () => container.firstElementChild?.firstElementChild as HTMLElement;
  expect(fill().style.width).toBe("50%");
  rerender(<ThinBar parts={parts} />);
  expect(fill().style.width).toBe("100%");
  // 합이 max 보다 커도 넘치지 않는다
  rerender(<ThinBar parts={parts} max={3} />);
  expect(fill().style.width).toBe("100%");
  // 0건이면 채움 없이 바탕만
  rerender(<ThinBar parts={[{ cls: "ov-vc", n: 0 }]} max={12} />);
  expect(container.firstElementChild?.firstElementChild).toBeNull();
});

it("전송 통제 낱말은 '막음'으로 하나다(줄의 '막음 n' = 정책으로 막음 + 미지원 경로 막음)", () => {
  const names = E2_PARTS.map(([, name]) => name);
  expect(names).toEqual(["허용 · 응답 받음", "정책으로 막음", "미지원 경로 막음", "결과 불명 · 실패"]);
  expect(names.join(" ")).not.toMatch(/거부|차단/);
});

// ── #978 리뷰(이동찬 P2 · 이경준 P2-1~4): 읽기 실패를 0 · 정상으로 보이지 않는다(절대 규칙 5) ──

const run = (st: EndedRun["stat"], host: string | null = "a.example", hostFailed = false): EndedRun => ({
  host,
  hostFailed,
  stat: st,
});
const e2Counts = (attempts: number, denied = 0) => ({
  attempts,
  allowed: attempts - denied,
  denied,
  unsupported: 0,
  forward_attempted: attempts - denied,
  responses: attempts - denied,
  unknown: 0,
  transient: 0,
  withheld: 0,
  calls: attempts,
});
const flowOf = (journal: "verified" | "invalid" | "none", attempts = 0) =>
  ({
    format: "abc2lab.e2-flow-view/v1",
    journal,
    last_index: 0,
    more: false,
    omitted_calls: 0,
    counts: e2Counts(attempts),
    calls: [],
  }) as never;

it("출처 읽기: 그 경로가 없는 서버(404)만 '없음', 503 · 409 등 나머지는 '조회 실패'로 가른다(이동찬 P2 · 이경준 #978 머지 뒤 P2)", async () => {
  expect(await sourceOf(Promise.resolve(7))).toEqual({ state: "ok", value: 7 });
  expect(await sourceOf(Promise.reject(new ApiError(404, "x")))).toEqual({ state: "absent" });
  // 이 서버는 읽기 실패(DB · 봉인 확인 · 승인 기록 읽기)를 503 으로 답한다 — 경로 없음이 아니다
  for (const status of [403, 409, 500, 501, 503])
    expect(await sourceOf(Promise.reject(new ApiError(status, "x")))).toEqual({ state: "failed" });
  expect(await sourceOf(Promise.reject(new TypeError("fetch failed")))).toEqual({ state: "failed" });
  expect(await sourceOf(Promise.reject(new Error("shape")))).toEqual({ state: "failed" });
  // 중단(다른 점검으로 바뀜)은 실패로 세지 않고 그대로 올린다
  await expect(sourceOf(Promise.reject(new DOMException("aborted", "AbortError")))).rejects.toThrow();
});

it("제품 판정 조회가 실패하면 확정 0건으로 합치지 않고 부분 결과로 표시하고 다시 읽는다(이동찬 P2 · 이경준 P2-1)", () => {
  const rem = { task_id: 1, entries: [] } as never;
  const failed = endedStatOf(rem, { state: "failed" }, { state: "ok", value: flowOf("verified", 3) });
  expect(failed.pv).toBe("failed");
  expect(needsRetry(run(failed))).toBe(true);
  // 경로가 없는 서버(미지원)는 실패가 아니라 '없음'이다 — 부분 결과가 아니고 다시 읽지 않는다
  const absent = endedStatOf(rem, { state: "absent" }, { state: "ok", value: flowOf("verified", 3) });
  expect(absent.pv).toBe("absent");
  expect(needsRetry(run(absent))).toBe(false);
  // 발견된 취약점 칸의 안내: 못 읽은 점검이 든 합계는 부분 결과다
  const rows = [row("2", "completed", "2026-11-26T01:00:00Z"), row("1", "completed", "2026-11-25T01:00:00Z")];
  const runs = new Map([
    ["2", run(failed, "a.example")],
    ["1", run(absent, "b.example")],
  ]);
  const { groups } = targetGroupsOf(rows, (r) => runs.get(r.id));
  expect(partialNoteOf(groups)).toBe("제품 판정을 못 읽은 대상 1곳 — 합계는 부분 결과");
  runs.set("2", run(absent, "a.example"));
  expect(partialNoteOf(targetGroupsOf(rows, (r) => runs.get(r.id)).groups)).toBeNull();
});

it("전송 통제 카드 기준: 분모는 끝난 점검 수, 못 읽은 · 검증 실패 점검은 따로 적어 뺀다(이경준 P2-3, 운영 상태 칩은 11/30 뺌)", () => {
  const rows = ["5", "4", "3", "2", "1"].map((id) => row(id, "completed", `2026-11-2${id}T01:00:00Z`));
  const ok = () =>
    endedStatOf(
      { task_id: 1, entries: [] } as never,
      { state: "absent" },
      { state: "ok", value: flowOf("verified", 4) },
    );
  const unread = () => endedStatOf({ task_id: 1, entries: [] } as never, { state: "absent" }, { state: "failed" });
  const runs = new Map<string, EndedRun>([
    ["5", run(ok())],
    ["4", run(ok())],
    ["3", run(ok())],
    ["2", run(unread())],
    ["1", run("error")],
  ]);
  const tally = e2TallyOf(rows, (r) => runs.get(r.id));
  expect([tally.total, tally.verified.length, tally.invalid, tally.unread, tally.absent]).toEqual([5, 3, 0, 2, 0]);
  expect(e2CardSubOf(tally)).toBe("못 읽음 2건 뺌");
  runs.set("2", run(ok()));
  runs.set("1", run(ok()));
  expect(e2CardSubOf(e2TallyOf(rows, (r) => runs.get(r.id)))).toBeNull();
  // 검증 실패는 따로 적어 빼고, 기록이 없는 점검(결과 없음)은 검증 수에 넣지 않는다
  runs.set(
    "5",
    run(
      endedStatOf({ task_id: 1, entries: [] } as never, { state: "absent" }, { state: "ok", value: flowOf("invalid") }),
    ),
  );
  runs.set("4", run("none"));
  const mixed = e2TallyOf(rows, (r) => runs.get(r.id));
  expect([mixed.verified.length, mixed.invalid, mixed.absent]).toEqual([3, 1, 1]);
  expect(e2CardSubOf(mixed)).toBe("검증 실패 1건 뺌");
});

it("상태를 못 읽은 점검은 다른 대상으로 갈라 두 번 합치지 않는다 — 대상 합계에서 빼고 따로 센다(이경준 P2-4)", () => {
  const rows = [row("2", "completed", "2026-11-26T01:00:00Z"), row("1", "completed", "2026-11-20T01:00:00Z")];
  const runs = new Map<string, EndedRun>([
    ["2", run(stat({ confirmed: 2 }), "a.example")],
    // 같은 대상의 예전 점검인데 상태 조회만 실패해 주소를 모른다
    ["1", run(stat({ confirmed: 3 }), null, true)],
  ]);
  const { groups, unknownTargets } = targetGroupsOf(rows, (r) => runs.get(r.id));
  expect(groups.map((g) => g.key)).toEqual(["a.example"]);
  expect(groups.reduce((n, g) => n + (g.stat?.confirmed ?? 0), 0)).toBe(2);
  expect(unknownTargets.map((r) => r.id)).toEqual(["1"]);
  expect(needsRetry(runs.get("1") as EndedRun)).toBe(true);
});

it("끝난 점검 읽기는 한 번에 정해진 수만 보낸다(이경준 P3)", async () => {
  let active = 0;
  let peak = 0;
  const out = await mapLimit([1, 2, 3, 4, 5, 6, 7, 8, 9], 3, async (n) => {
    active += 1;
    peak = Math.max(peak, active);
    await new Promise((done) => setTimeout(done, 1));
    active -= 1;
    return n * 2;
  });
  expect(out).toEqual([2, 4, 6, 8, 10, 12, 14, 16, 18]);
  expect(peak).toBe(3);
});

// ── 저널 없음(journal "none", #983): E②를 잡기 전이거나 잡지 않고 끝난 점검. 검증 실패가 아니라 진단 요청 없음이다 ──

const endedWith = (journal: "verified" | "invalid" | "none", attempts = 0) =>
  run(
    endedStatOf(
      { task_id: 1, entries: [] } as never,
      { state: "absent" },
      { state: "ok", value: flowOf(journal, attempts) },
    ),
  );

it("끝난 점검의 저널 없음은 '진단 요청 없음'으로 따로 센다 — 검증으로 세지 않아 초록이 아니다(#978 머지 뒤 이경준 리뷰 P2)", () => {
  const rows = [row("2", "completed", "2026-11-27T01:00:00Z"), row("1", "completed", "2026-11-26T01:00:00Z")];
  const runs = new Map<string, EndedRun>([
    ["2", endedWith("none")],
    ["1", endedWith("verified", 3)],
  ]);
  const tally = e2TallyOf(rows, (r) => runs.get(r.id));
  expect([tally.total, tally.verified.length, tally.none, tally.invalid]).toEqual([2, 1, 1, 0]);
  // 취득 기록이 생기기 전 판의 회차는 지워진 저널과 none 을 가르지 못하므로(계약 §4 한계) '검증됨'으로 세지 않는다
  expect(e2CardSubOf(tally)).toBeNull();
  expect(e2ReadOf({ state: "ok", value: flowOf("none") })).toBe("none");
});

it("검증 실패는 저널이 검증되지 않은 것(invalid)만이다 — 저널 없음과 섞지 않는다", () => {
  const rows = [row("2", "completed", "2026-11-27T01:00:00Z"), row("1", "completed", "2026-11-26T01:00:00Z")];
  const runs = new Map<string, EndedRun>([
    ["2", endedWith("none")],
    ["1", endedWith("invalid")],
  ]);
  const tally = e2TallyOf(rows, (r) => runs.get(r.id));
  expect([tally.verified.length, tally.none, tally.invalid]).toEqual([0, 1, 1]);
  expect(e2CardSubOf(tally)).toBe("검증 실패 1건 뺌");
  expect(e2ReadOf({ state: "ok", value: flowOf("invalid") })).toBe("invalid");
});

it("전송 통제 카드 머리는 수에서 뺀 점검(검증 실패 · 못 읽음)이 있을 때만 적는다(기준 글은 11/30 뺌)", () => {
  const rows = ["5", "4", "3", "2", "1"].map((id) => row(id, "completed", `2026-11-2${id}T01:00:00Z`));
  const runs = new Map<string, EndedRun>([
    ["5", endedWith("verified", 1)],
    ["4", endedWith("verified", 2)],
    ["3", endedWith("verified", 3)],
    ["2", endedWith("none")],
    ["1", endedWith("none")],
  ]);
  expect(e2CardSubOf(e2TallyOf(rows, (r) => runs.get(r.id)))).toBeNull();
  runs.set("2", endedWith("invalid"));
  runs.set("1", run("error"));
  expect(e2CardSubOf(e2TallyOf(rows, (r) => runs.get(r.id)))).toBe("검증 실패 1건 뺌 · 못 읽음 1건 뺌");
});

// ── #978 머지 뒤 리뷰(이경준): 503 은 조회 실패 · 흐름을 못 읽은 점검 ──

const absent = { state: "absent" } as const;
const rejected = (status: number) => Promise.reject(new ApiError(status, "x"));

it("제품 판정 목록이 503 이면 확정 0건이 아니라 부분 결과이고 다시 읽는다", async () => {
  const pv = await sourceOf(rejected(503));
  const st = endedStatOf({ task_id: 1, entries: [] } as never, pv, absent);
  expect(st.pv).toBe("failed");
  expect(needsRetry(run(st))).toBe(true);
  const rows = [row("1", "completed", "2026-11-27T01:00:00Z")];
  expect(partialNoteOf(targetGroupsOf(rows, () => run(st)).groups)).toBe(
    "제품 판정을 못 읽은 대상 1곳 — 합계는 부분 결과",
  );
});

// ── 전체 취약점 · 원형(사용자 11/30) ──
const HEX = (c: string) => c.repeat(64);
const entry = (id: string, outcome: string, status: string, at: string, more: Record<string, unknown> = {}) =>
  ({
    entry_id: id,
    title: `제목 ${id}`,
    outcome,
    status,
    verification: id.startsWith("candidate-") ? "manual_review_required" : "stored_verification",
    evidence_digest: HEX("a"),
    source_digest: HEX("b"),
    evidence_version: 1,
    observed_at: at,
    ...more,
  }) as never;
const pvRow = (id: string, value: string) =>
  ({
    verdictId: id,
    recordStatus: "verified",
    oracleValue: value,
    resourceType: "orders",
    resourceRef: `/api/orders/${id}`,
    observedAt: "2026-11-29T01:00:00Z",
  }) as never;

it("전체 취약점 줄: 정상 · 정책상 허용(취약점이 아님)만 빼고 판정 세 갈래를 다 넣는다 — 줄 수와 발견된 취약점 합계가 같다", () => {
  const rem = {
    task_id: 7,
    entries: [
      entry("finding-1", "confirmed", "completed", "2026-11-29T03:00:00Z", { severity: "high" }),
      entry("candidate-1", "review", "completed", "2026-11-29T02:00:00Z"),
      entry("candidate-2", "not_executed", "policy_not_executed", "2026-11-29T02:00:00Z"),
      entry("verdict-1", "negative", "allowed", "2026-11-29T02:00:00Z"),
      // 근거 지문이 깨진 줄은 결과 불명(판단 불가)
      entry("candidate-3", "review", "completed", "2026-11-29T02:00:00Z", { source_digest: "x" }),
    ],
  } as never;
  const pv = {
    state: "ok" as const,
    value: { items: [pvRow("p1", "confirmed"), pvRow("p2", "suspected"), pvRow("p3", "allowed")] },
  };
  const st = endedStatOf(rem, pv, { state: "absent" });
  expect(st.items.map((it) => [it.key, it.verdict, it.entry])).toEqual([
    ["finding-1", "c", "finding-1"],
    ["candidate-1", "r", "candidate-1"],
    ["candidate-2", "u", "candidate-2"],
    ["candidate-3", "u", "candidate-3"],
    ["p1", "c", null],
    ["p2", "r", null],
  ]);
  expect(st.items.length).toBe(st.confirmed + st.aiReview + st.suspected + st.undecided);
  expect(st.confirmed + st.aiReview + st.suspected + st.undecided).toBe(6);
  expect(st.items[0]?.sev).toBe("hi");
  // 확정 위험도 수(대상별 줄의 가장 높은 등급)는 확정만 센다
  expect(st.sev.hi).toBe(1);
  expect(st.sev.none).toBe(1);
});

const vuln = (key: string, verdict: Vuln["verdict"], sev: Vuln["sev"], at: string, more: Partial<Vuln> = {}): Vuln => ({
  key,
  title: `취약점 ${key}`,
  sev,
  verdict,
  entry: key,
  fix: false,
  at,
  where: { m: "GET", p: `/api/${key}`, more: 0 },
  ...more,
});

it("전체 취약점 목록은 대상마다 마지막 점검 줄을 모아 판정 · 위험도 · 최근 순으로 둔다", () => {
  const rows = [row("2", "completed", "2026-11-29T01:00:00Z"), row("1", "completed", "2026-11-28T01:00:00Z")];
  const runs = new Map<string, EndedRun>([
    [
      "2",
      run(
        stat({
          aiReview: 2,
          items: [vuln("a", "r", "hi", "2026-11-29T01:00:00Z"), vuln("b", "r", "crit", "2026-11-28T01:00:00Z")],
          task: "20",
        }),
        "a.example",
      ),
    ],
    [
      "1",
      run(
        stat({
          confirmed: 1,
          undecided: 1,
          items: [vuln("c", "u", "none", "2026-11-28T01:00:00Z"), vuln("d", "c", "lo", "2026-11-28T00:00:00Z")],
          task: "10",
        }),
        "b.example",
      ),
    ],
  ]);
  const out = vulnRowsOf(targetGroupsOf(rows, (r) => runs.get(r.id)).groups);
  expect(out.map((x) => [x.it.key, x.host, x.task, x.row.id])).toEqual([
    ["d", "b.example", "10", "1"],
    ["b", "a.example", "20", "2"],
    ["a", "a.example", "20", "2"],
    ["c", "b.example", "10", "1"],
  ]);
  // 같은 판정 · 위험도면 최근 것이 위
  const same = vulnRowsOf(
    targetGroupsOf([rows[0] as URLRunSummary], () =>
      run(
        stat({
          items: [vuln("old", "r", "hi", "2026-11-01T00:00:00Z"), vuln("new", "r", "hi", "2026-11-02T00:00:00Z")],
        }),
        "a.example",
      ),
    ).groups,
  );
  expect(same.map((x) => x.it.key)).toEqual(["new", "old"]);
});

it("줄을 누르면 보고서 항목은 그 점검 task 의 그 취약점을 고르고, 제품 판정 줄 · task 모르는 줄은 고르지 않는다", () => {
  const r = row("1", "completed", "2026-11-28T01:00:00Z");
  useFindingPick.setState({ task: null, entry: null });
  pickVuln({
    it: vuln("finding-9", "c", "hi", "2026-11-28T01:00:00Z"),
    host: "a.example",
    row: r,
    task: "42",
    fu: "none",
  });
  expect(useFindingPick.getState()).toEqual({ task: "42", entry: "finding-9" });
  useFindingPick.setState({ task: null, entry: null });
  pickVuln({
    it: vuln("p1", "c", "none", "2026-11-28T01:00:00Z", { entry: null }),
    host: "a.example",
    row: r,
    task: "42",
    fu: "none",
  });
  pickVuln({
    it: vuln("finding-8", "c", "hi", "2026-11-28T01:00:00Z"),
    host: "a.example",
    row: r,
    task: null,
    fu: "none",
  });
  expect(useFindingPick.getState()).toEqual({ task: null, entry: null });
});

it("위험도 미평가를 뺀 수라는 것을 한 줄로 알린다 — 뺀 줄이 실제로 있는 곳을 말하고, 뺀 줄이 없으면 두지 않는다(#1040 이경준 리뷰 P3 · 12/02)", () => {
  const candidate = (k: string) => vuln(k, "r", "none", "x");
  // 확정 단계 판정 줄(항목 ID 없음)은 보고서 취약점 목록에 없다 — '제품 확정 단계 판정' 칸에 있다
  const program = (k: string, verdict: Vuln["verdict"]) => vuln(k, verdict, "none", "x", { entry: null });
  expect(unratedNoteText([])).toBeNull();
  // 위험도가 있는 줄 · 미평가인 확정(프로그램 확정)은 빼지 않으니 안내도 없다
  expect(unratedNoteText([vuln("a", "c", "hi", "x"), program("p", "c"), vuln("f", "c", "none", "x")])).toBeNull();
  const listed = unratedNoteText([
    candidate("a"),
    candidate("b"),
    vuln("u", "u", "none", "x"),
    vuln("h", "c", "hi", "x"),
  ]);
  expect(listed).toMatch(
    /위험도 미평가 3건\(검토 필요 · 판단 불가\)은 조치 현황 · 원형 · 전체 취약점 표 수에서 뺐어요/,
  );
  expect(listed).toMatch(/뺐어요\. 보고서 취약점 목록에서 볼 수 있어요\.$/);
  expect(listed).not.toMatch(/제품 확정 단계 판정/);
  const programOnly = unratedNoteText([program("s", "r"), program("d", "u")]);
  expect(programOnly).toMatch(/위험도 미평가 2건/);
  expect(programOnly).toMatch(/뺐어요\. 보고서의 '제품 확정 단계 판정' 칸에서 볼 수 있어요\.$/);
  expect(programOnly).not.toMatch(/취약점 목록/);
  const both = unratedNoteText([candidate("a"), candidate("b"), program("s", "r"), program("c", "c")]);
  expect(both).toMatch(/위험도 미평가 3건/);
  expect(both).toMatch(/2건은 보고서 취약점 목록, 1건은 보고서의 '제품 확정 단계 판정' 칸에서 볼 수 있어요\.$/);
});

it("확정 수와 목록의 확정 줄 수가 같다 — E③ 확정 단계 확정은 위험도가 없어도(미평가) 원형 · 표 · 조치 현황에서 빼지 않는다(12/02 실제 회차)", () => {
  const rem = {
    task_id: 7,
    entries: [
      entry("finding-1", "confirmed", "completed", "2026-11-29T03:00:00Z", { severity: "high" }),
      entry("candidate-1", "review", "completed", "2026-11-29T02:00:00Z"),
      entry("candidate-2", "review", "completed", "2026-11-29T02:00:00Z", {
        severity: "low",
        severity_source: "worker_estimate",
        severity_rationale: "응답에 다른 계정 주문 번호가 보였습니다.",
      }),
    ],
  } as never;
  const pv = {
    state: "ok" as const,
    value: {
      items: [pvRow("p1", "confirmed"), pvRow("p2", "confirmed"), pvRow("p3", "suspected"), pvRow("p4", "undecidable")],
    },
  };
  const st = { ...endedStatOf(rem, pv, { state: "absent" }), task: "7" };
  expect(st.confirmed).toBe(3);
  const rows = [row("1", "completed", "2026-11-29T04:00:00Z")];
  const runOf = () => run(st);
  const { groups } = targetGroupsOf(rows, runOf);
  const latest = vulnRowsOf(groups);
  const shown = ratedVulnRows(latest, [], null, runOf);
  // 목록의 확정 줄 = 확정 수(보고서 확정 1 + 확정 단계 확정 2). 확정 단계 확정은 '확정 · 위험도 미평가'
  const confirmedRows = shown.filter((x) => x.it.verdict === "c");
  expect(confirmedRows).toHaveLength(st.confirmed);
  expect(confirmedRows.map((x) => [x.it.key, x.it.sev]).sort()).toEqual([
    ["finding-1", "hi"],
    ["p1", "none"],
    ["p2", "none"],
  ]);
  // 결론 없는 미평가(모델 후보 · 확정 단계의 의심 · 판단 불가)는 지금처럼 뺀다. 위험도가 매겨진 후보는 남는다
  expect(shown.map((x) => x.it.key).sort()).toEqual(["candidate-2", "finding-1", "p1", "p2"]);
  expect(
    latest
      .filter((x) => !isDashVuln(x.it))
      .map((x) => x.it.key)
      .sort(),
  ).toEqual(["candidate-1", "p3", "p4"]);
  // 원형 합 = 표 줄 수 = 조치 현황 전체, 미평가인 확정은 '위험도 미평가' 조각으로
  const parts = sevParts(latest.map((x) => x.it));
  expect(parts.reduce((n, p) => n + p.n, 0)).toBe(shown.length);
  expect(parts.find((p) => p.key === "none")?.n).toBe(2);
  expect(fixTallyOf(shown, groups, runOf).total).toBe(shown.length);
  // 뺀 줄 안내: 모델 후보 1건은 취약점 목록, 확정 단계 2건은 '제품 확정 단계 판정' 칸
  expect(unratedNoteText(latest.map((x) => x.it))).toMatch(
    /위험도 미평가 3건.*1건은 보고서 취약점 목록, 2건은 보고서의 '제품 확정 단계 판정' 칸/,
  );
  // 표: 확정 단계 확정 줄이 '위험도 미평가 · 확정'으로 보이고, 위험도 거르기에도 그 수가 있다
  render(<VulnTable rows={shown} onOpen={noop} />);
  const lines = screen.getAllByRole("listitem").map((li) => li.textContent ?? "");
  expect(lines).toHaveLength(4);
  expect(lines.filter((l) => /^위험도 미평가orders · 교차 계정 조회.*확정/.test(l))).toHaveLength(2);
  expect(
    within(screen.getByRole("group", { name: "위험도로 거르기" }))
      .getAllByRole("button")
      .map((b) => b.textContent),
  ).toEqual(["전체4", "높음1", "낮음1", "위험도 미평가2"]);
});

it("원형 조각은 위험도별: 심각 · 높음 · 중간 · 낮음 늘 + 정보성은 있을 때만, 결론 없는 위험도 미평가는 넣지 않는다(사용자 12/01) — 미평가인 확정만 조각으로(12/02)", () => {
  const items = [
    vuln("a", "c", "hi", "x"),
    vuln("i", "r", "info", "x"),
    vuln("b", "r", "none", "x"),
    vuln("c", "u", "none", "x"),
  ];
  const parts = sevParts(items);
  expect(parts.map((p) => [p.name, p.n])).toEqual([
    ["심각", 0],
    ["높음", 1],
    ["중간", 0],
    ["낮음", 0],
    ["정보성", 1],
  ]);
  // 가운데 수(조각 합)도 미평가를 빼고 센다
  expect(parts.reduce((n, p) => n + p.n, 0)).toBe(2);
  // 미평가인 확정(E③ 확정 단계 판정 — 위험도가 없다)은 '위험도 미평가' 조각으로 센다
  const withConfirmed = sevParts([...items, vuln("p", "c", "none", "x", { entry: null })]);
  expect(withConfirmed.map((p) => [p.name, p.n]).at(-1)).toEqual(["위험도 미평가", 1]);
  expect(withConfirmed.reduce((n, p) => n + p.n, 0)).toBe(3);
});

it("원형: 0 이 아닌 위험도 조각만 그리고(등급 색), 합이 0 이면 빈 고리 하나", () => {
  const parts = sevParts([vuln("a", "c", "hi", "x"), vuln("b", "r", "hi", "x"), vuln("c", "u", "mid", "x")]);
  const { container } = render(<Donut parts={parts} center={3} sub="전체" label="위험도별 · 전체 3" />);
  const img = screen.getByRole("img", { name: "위험도별 · 전체 3" });
  const segs = [...img.querySelectorAll("g circle")] as SVGCircleElement[];
  expect(segs.map((c) => c.querySelector("title")?.textContent)).toEqual(["높음 2", "중간 1"]);
  expect(segs.map((c) => c.style.stroke)).toEqual(["var(--ring-hi)", "var(--ring-mid)"]);
  expect(container).toHaveTextContent("3전체");
  cleanup();
  render(<Donut parts={sevParts([])} center="—" sub="판정할 결과 없음" label="없음" />);
  const empty = screen.getByRole("img", { name: "없음" });
  expect(empty.querySelectorAll("g circle")).toHaveLength(0);
  expect(empty.querySelectorAll("circle")).toHaveLength(1);
});

const vrow = (it: Vuln, host = "a.example"): VulnRow => ({
  it,
  host,
  row: row("1", "completed", "2026-11-28T01:00:00Z"),
  task: "1",
  fu: "none",
});

it("전체 취약점 표: 위험도 버튼 · 찾기 · 대상 고르기로 거르고(판정 · 이행점검 거르기 버튼은 없다, 사용자 12/01), 10줄 뒤는 더 보기 · 접기, 줄을 누르면 그 줄로 연다", () => {
  const rows: VulnRow[] = [
    vrow(vuln("c1", "c", "hi", "2026-11-28T01:00:00Z", { title: "주문 조회" })),
    ...Array.from({ length: 11 }, (_, i) => vrow(vuln(`r${i}`, "r", "lo", "2026-11-28T01:00:00Z"), "b.example")),
    vrow(vuln("u1", "u", "lo", "2026-11-28T01:00:00Z")),
  ];
  const onOpen = vi.fn();
  render(<VulnTable rows={rows} onOpen={onOpen} />);
  // 대상 고르기 · 찾기가 거르기 줄 왼쪽 맨 앞(사용자 12/01)
  const tools = screen.getByRole("combobox", { name: "대상" }).closest("div") as HTMLElement;
  expect(tools.firstElementChild).toContainElement(screen.getByRole("combobox", { name: "대상" }));
  expect(tools.firstElementChild).toContainElement(screen.getByRole("searchbox", { name: "취약점 이름 · 경로 찾기" }));
  expect(screen.queryByRole("group", { name: "판정으로 거르기" })).toBeNull();
  expect(screen.queryByRole("group", { name: "이행점검으로 거르기" })).toBeNull();
  const sev = screen.getByRole("group", { name: "위험도로 거르기" });
  const labels = () =>
    within(sev)
      .getAllByRole("button")
      .map((b) => b.textContent);
  expect(labels()).toEqual(["전체13", "높음1", "낮음12"]);
  const list = () => screen.queryAllByRole("listitem");
  expect(list()).toHaveLength(10);
  expect(list()[0]).toHaveTextContent(/^높음주문 조회GET \/api\/c1a\.example확정/);
  fireEvent.click(screen.getByRole("button", { name: "더 보기" }));
  expect(list()).toHaveLength(13);
  expect(screen.queryByRole("button", { name: "더 보기" })).toBeNull();
  // 펼친 뒤엔 접기로 처음 10줄로 돌아간다(사용자 11/30)
  fireEvent.click(screen.getByRole("button", { name: "접기" }));
  expect(list()).toHaveLength(10);
  expect(screen.queryByRole("button", { name: "접기" })).toBeNull();

  fireEvent.click(within(sev).getByRole("button", { name: /^높음/ }));
  expect(list().map((li) => li.textContent)).toEqual([expect.stringContaining("주문 조회")]);
  fireEvent.click(within(sev).getByRole("button", { name: /^전체/ }));
  expect(list()).toHaveLength(10);

  fireEvent.change(screen.getByRole("searchbox", { name: "취약점 이름 · 경로 찾기" }), {
    target: { value: "/api/c1" },
  });
  expect(list()).toHaveLength(1);
  fireEvent.click(within(list()[0] as HTMLElement).getByRole("button"));
  expect(onOpen).toHaveBeenCalledWith(rows[0]);
  fireEvent.change(screen.getByRole("searchbox", { name: "취약점 이름 · 경로 찾기" }), { target: { value: "" } });

  fireEvent.change(screen.getByRole("combobox", { name: "대상" }), { target: { value: "a.example" } });
  expect(labels()).toEqual(["전체2", "높음1", "낮음1"]);
  expect(list()).toHaveLength(2);
});

it("전체 취약점 표: 머리 줄 '발견'을 누르면 발견 시각 순서 — 최근 순 → 오래된 순 → 기본(판정 · 위험도), 시각 못 읽는 줄은 맨 뒤(사용자 12/01)", () => {
  const rows: VulnRow[] = [
    vrow(vuln("a", "c", "crit", "2026-11-20T01:00:00Z")),
    vrow(vuln("b", "c", "mid", "2026-11-29T01:00:00Z")),
    vrow(vuln("c", "c", "hi", "2026-11-25T01:00:00Z")),
  ];
  render(<VulnTable rows={rows} onOpen={noop} />);
  const keys = () =>
    screen.getAllByRole("listitem").map((li) => li.querySelector("button > :nth-child(2) > span")?.textContent);
  expect(keys()).toEqual(["취약점 a", "취약점 b", "취약점 c"]);
  const sort = screen.getByRole("button", { name: /^발견 시각 순서/ });
  // 누를 수 있다는 옅은 ▼ 가 처음부터 있다(사용자 12/01), 누르면 진하게
  const arrow = () => sort.querySelector(`.${s["ov-varr"]}`);
  expect(arrow()).toHaveTextContent("▼");
  expect(arrow()).toHaveClass(s["ov-varr-idle"] as string);
  fireEvent.click(sort);
  expect(arrow()).not.toHaveClass(s["ov-varr-idle"] as string);
  expect(sort).toHaveAccessibleName("발견 시각 순서: 최근 순");
  expect(keys()).toEqual(["취약점 b", "취약점 c", "취약점 a"]);
  fireEvent.click(sort);
  expect(sort).toHaveAccessibleName("발견 시각 순서: 오래된 순");
  expect(arrow()).toHaveTextContent("▲");
  expect(keys()).toEqual(["취약점 a", "취약점 c", "취약점 b"]);
  fireEvent.click(sort);
  expect(sort).toHaveAttribute("aria-pressed", "false");
  expect(keys()).toEqual(["취약점 a", "취약점 b", "취약점 c"]);
  // 시각을 못 읽는 줄은 어느 순서든 맨 뒤
  const odd = [vrow(vuln("x", "c", "hi", "?")), ...rows];
  expect(byTime(odd, "desc").map((x) => x.it.key)).toEqual(["b", "c", "a", "x"]);
  expect(byTime(odd, "asc").map((x) => x.it.key)).toEqual(["a", "c", "b", "x"]);
});

it("전체 취약점 표: 대상이 하나면 대상 고르기가 없다", () => {
  render(<VulnTable rows={[vrow(vuln("c1", "c", "hi", "2026-11-28T01:00:00Z"))]} onOpen={noop} />);
  expect(screen.queryByRole("combobox", { name: "대상" })).toBeNull();
  expect(
    within(screen.getByRole("group", { name: "위험도로 거르기" }))
      .getAllByRole("button")
      .map((b) => b.textContent),
  ).toEqual(["전체1", "높음1"]);
});

// ── 전체 취약점 이행점검 칸(사용자 11/30) ──
const fuItem = (entry: string, result: string, more: Record<string, unknown> = {}) =>
  ({
    entry_id: entry,
    record_id: "1",
    title: entry,
    original_observation: "",
    criteria: [],
    requested_changes: [],
    original_requests: [],
    result,
    ...more,
  }) as never;
const reviewed = (evidence?: string) => ({
  review: { reviewer: "운영자", revision: 1, reviewed_at: "x", evidence_entry_id: evidence },
});

it("저장된 조치가 있는 보고서 항목만 이행점검 대상(fix)이다", () => {
  const rem = {
    task_id: 1,
    entries: [
      entry("finding-1", "confirmed", "completed", "2026-11-29T03:00:00Z", {
        record: { id: 7, entry_id: "finding-1", stale: false },
      }),
      entry("candidate-1", "review", "completed", "2026-11-29T02:00:00Z"),
    ],
  } as never;
  expect(endedStatOf(rem, { state: "absent" }, { state: "absent" }).items.map((it) => [it.key, it.fix])).toEqual([
    ["finding-1", true],
    ["candidate-1", false],
  ]);
});

it("이행점검 짝은 마지막 점검과, 그보다 앞에서 저장된 조치가 있는 가장 가까운 점검이다", () => {
  const rows = [
    row("3", "completed", "2026-11-30T01:00:00Z"),
    row("2", "completed", "2026-11-29T01:00:00Z"),
    row("1", "completed", "2026-11-28T01:00:00Z"),
  ];
  const runs = new Map<string, EndedRun>([
    ["3", run(stat({ confirmed: 1, items: [vuln("c", "c", "hi", "x")], task: "30" }))],
    ["2", run(stat({ confirmed: 1, items: [vuln("b", "c", "hi", "x")], task: "20" }))],
    ["1", run(stat({ confirmed: 1, items: [vuln("a", "c", "hi", "x", { fix: true })], task: "10" }))],
  ]);
  const { groups } = targetGroupsOf(rows, (r) => runs.get(r.id));
  expect(followupPairsOf(groups, (r) => runs.get(r.id)).map((p) => [p.key, p.prev.id])).toEqual([["10>30", "1"]]);
  // 마지막 점검 줄의 기본 이행점검 칸: 조치가 있으면 미점검, 없으면 —
  runs.set(
    "3",
    run(
      stat({ confirmed: 2, items: [vuln("c", "c", "hi", "x", { fix: true }), vuln("d", "c", "hi", "x")], task: "30" }),
    ),
  );
  expect(vulnRowsOf(targetGroupsOf(rows, (r) => runs.get(r.id)).groups).map((x) => [x.it.key, x.fu])).toEqual([
    ["c", "open"],
    ["d", "none"],
  ]);
  // 앞 점검에 조치가 하나도 없으면 짝이 없다
  runs.set("1", run(stat({ confirmed: 1, items: [vuln("a", "c", "hi", "x")], task: "10" })));
  expect(followupPairsOf(groups, (r) => runs.get(r.id))).toEqual([]);
});

it("이행점검 합치기: 다시 관찰됨은 근거 줄에, 수정 확인 · 확인 불가는 앞 점검 줄로, 판정 전은 같은 취약점 줄이 있으면 그 줄을 · 없으면 앞 점검 줄을 미점검으로(#1030 리뷰 P2)", () => {
  const last = row("2", "completed", "2026-11-30T01:00:00Z");
  const prev = row("1", "completed", "2026-11-29T01:00:00Z");
  const lastRows: VulnRow[] = [
    {
      it: vuln("L1", "c", "hi", "2026-11-30T01:00:00Z", { fix: true }),
      host: "a.example",
      row: last,
      task: "20",
      fu: "open",
    },
    { it: vuln("L2", "r", "none", "2026-11-30T01:00:00Z"), host: "a.example", row: last, task: "20", fu: "none" },
  ];
  const prevItems = [
    ...["P1", "P2", "P3", "P4", "P5"].map((k) => vuln(k, "c", "mid", "2026-11-29T01:00:00Z", { fix: true })),
    // 마지막 점검의 L2 와 제목 · 메서드 · 경로가 같은 앞 점검 취약점
    vuln("P6", "r", "none", "2026-11-29T01:00:00Z", {
      fix: true,
      title: "취약점 L2",
      where: { m: "GET", p: "/api/L2", more: 0 },
    }),
    // 제목 · 경로는 같지만 메서드가 다르면 다른 취약점
    vuln("P7", "r", "none", "2026-11-29T01:00:00Z", {
      fix: true,
      title: "취약점 L2",
      where: { m: "POST", p: "/api/L2", more: 0 },
    }),
  ];
  const runs = new Map<string, EndedRun>([["1", run(stat({ confirmed: 5, items: prevItems, task: "10" }))]]);
  const pair: FollowupPair = { key: "10>20", host: "a.example", prev, prevTask: "10", lastTask: "20" };
  const page = {
    items: [
      fuItem("P1", "reproduced", reviewed("L1")),
      fuItem("P2", "fixed", reviewed()),
      fuItem("P3", "inconclusive", { reason: "outside_scope", ...reviewed() }),
      fuItem("P4", "inconclusive", { reason: "not_checked" }),
      fuItem("P5", "reproduced", reviewed("없는 줄")),
      fuItem("P6", "inconclusive", { reason: "not_checked" }),
      fuItem("P7", "inconclusive", { reason: "not_checked" }),
    ],
  } as never;
  const out = withFollowup(lastRows, [pair], new Map([["10>20", { state: "ok" as const, value: page }]]), (r) =>
    runs.get(r.id),
  );
  // P4(판정 전 · 마지막 점검에 같은 줄 없음)는 앞 점검 줄 미점검으로 남고, P6(판정 전 · L2 와 같은 취약점)은 줄을 더하지 않고 L2 를 미점검으로
  expect(out.map((x) => [x.it.key, x.fu, x.task])).toEqual([
    ["L1", "reproduced", "20"],
    ["P3", "inconclusive", "10"],
    ["P4", "open", "10"],
    ["P5", "reproduced", "10"],
    ["L2", "open", "20"],
    ["P7", "open", "10"],
    ["P2", "fixed", "10"],
  ]);
  // 조치 현황: P4 · P7 은 수정 미확인에 든다(판정 없이 닫힌 것으로 세지 않음)
  expect(fixTallyOf(out, [], () => undefined)).toMatchObject({ total: 7, fixed: 1, open: 6 });
  // 읽는 중 · 못 읽음은 미점검으로 보이지 않는다(조치 없는 줄은 그대로 —)
  expect(withFollowup(lastRows, [pair], null, (r) => runs.get(r.id)).map((x) => x.fu)).toEqual(["loading", "none"]);
  expect(
    withFollowup(lastRows, [pair], new Map([["10>20", { state: "failed" as const }]]), (r) => runs.get(r.id)).map(
      (x) => x.fu,
    ),
  ).toEqual(["failed", "none"]);
  // 이행점검이 없는 짝(404 · 409)은 그대로 미점검
  expect(
    withFollowup(lastRows, [pair], new Map([["10>20", { state: "absent" as const }]]), (r) => runs.get(r.id)).map(
      (x) => x.fu,
    ),
  ).toEqual(["open", "none"]);
});

it("대시보드 취약점 줄은 이행점검을 합친 뒤 위험도 미평가를 뺀다 — 미평가 근거 줄로 다시 관찰된 앞 점검 조치를 따로 세지 않는다(사용자 12/01)", () => {
  const last = row("2", "completed", "2026-11-30T01:00:00Z");
  const prev = row("1", "completed", "2026-11-29T01:00:00Z");
  const lastRows: VulnRow[] = [
    {
      it: vuln("L1", "r", "none", "2026-11-30T01:00:00Z", { fix: true }),
      host: "a.example",
      row: last,
      task: "20",
      fu: "open",
    },
    { it: vuln("L2", "c", "hi", "2026-11-30T01:00:00Z"), host: "a.example", row: last, task: "20", fu: "none" },
  ];
  const runs = new Map<string, EndedRun>([
    [
      "1",
      run(stat({ confirmed: 1, items: [vuln("P1", "c", "mid", "2026-11-29T01:00:00Z", { fix: true })], task: "10" })),
    ],
  ]);
  const pair: FollowupPair = { key: "10>20", host: "a.example", prev, prevTask: "10", lastTask: "20" };
  const page = { items: [fuItem("P1", "reproduced", reviewed("L1"))] } as never;
  const out = ratedVulnRows(lastRows, [pair], new Map([["10>20", { state: "ok" as const, value: page }]]), (r) =>
    runs.get(r.id),
  );
  // L1(미평가)은 빠지고, 그 줄을 근거로 다시 관찰된 P1 은 앞 점검 줄로 또 생기지 않는다
  expect(out.map((x) => x.it.key)).toEqual(["L2"]);
});

it("전체 취약점 표: 이행점검 칸은 점검 · 미점검 두 가지만 보이고(실제 결과는 마우스 글), 이행점검 거르기 버튼은 없다(사용자 12/01)", () => {
  const rows: VulnRow[] = [
    { ...vrow(vuln("a", "c", "hi", "2026-11-28T01:00:00Z")), fu: "open" },
    { ...vrow(vuln("b", "c", "hi", "2026-11-28T01:00:00Z")), fu: "reproduced" },
    { ...vrow(vuln("c", "c", "mid", "2026-11-28T01:00:00Z")), fu: "fixed" },
    { ...vrow(vuln("d", "r", "lo", "2026-11-28T01:00:00Z")), fu: "none" },
  ];
  render(<VulnTable rows={rows} onOpen={noop} />);
  expect(screen.queryByRole("group", { name: "이행점검으로 거르기" })).toBeNull();
  const cell = (i: number) =>
    (screen.getAllByRole("listitem")[i] as HTMLElement).querySelector("button > :nth-child(5)");
  expect([0, 1, 2, 3].map((i) => cell(i)?.textContent)).toEqual(["미점검", "점검", "점검", "—"]);
  expect(cell(1)).toHaveAttribute("title", "다시 관찰됨");
  expect(cell(2)).toHaveAttribute("title", "수정 확인");
});

it("전체 취약점 표: 위험도 버튼은 전체 + 있는 위험도만(위험도 순), 누르면 그 위험도만 · 다시 누르거나 전체를 누르면 다(사용자 12/01)", () => {
  const rows: VulnRow[] = [
    { ...vrow(vuln("a", "c", "crit", "2026-11-28T01:00:00Z")), fu: "none" },
    { ...vrow(vuln("b", "c", "hi", "2026-11-28T01:00:00Z")), fu: "none" },
    { ...vrow(vuln("c", "r", "hi", "2026-11-28T01:00:00Z")), fu: "none" },
    { ...vrow(vuln("d", "r", "lo", "2026-11-28T01:00:00Z")), fu: "none" },
  ];
  render(<VulnTable rows={rows} onOpen={noop} />);
  const sev = screen.getByRole("group", { name: "위험도로 거르기" });
  // 0건인 중간 · 정보성은 버튼이 없다
  expect(
    within(sev)
      .getAllByRole("button")
      .map((b) => b.textContent),
  ).toEqual(["전체4", "심각1", "높음2", "낮음1"]);
  // 버튼에 위험도 색 점은 없다(사용자 12/01)
  expect(sev.querySelector("[aria-hidden='true']")).toBeNull();
  const titles = () =>
    screen.getAllByRole("listitem").map((li) => li.querySelector("button > :nth-child(2) > span")?.textContent);
  const high = () => within(sev).getByRole("button", { name: /^높음/ });
  fireEvent.click(high());
  expect(high()).toHaveAttribute("aria-pressed", "true");
  expect(within(sev).getByRole("button", { name: /^전체/ })).toHaveAttribute("aria-pressed", "false");
  expect(titles()).toEqual(["취약점 b", "취약점 c"]);
  fireEvent.click(high());
  expect(titles()).toHaveLength(4);
  fireEvent.click(high());
  fireEvent.click(within(sev).getByRole("button", { name: /^전체/ }));
  expect(titles()).toHaveLength(4);
});

it("전체 취약점 표: 결론 없는 위험도 미평가 줄(검토 필요 · 판단 불가)은 표 · 거르기 버튼 · 수에 넣지 않는다 — 다 그런 줄이면 그렇다고 적는다(사용자 12/01)", () => {
  const rows: VulnRow[] = [
    vrow(vuln("a", "c", "hi", "2026-11-28T01:00:00Z")),
    vrow(vuln("b", "u", "none", "2026-11-28T01:00:00Z")),
    vrow(vuln("c", "r", "none", "2026-11-28T01:00:00Z"), "b.example"),
  ];
  render(<VulnTable rows={rows} onOpen={noop} />);
  expect(screen.getAllByRole("listitem").map((li) => li.textContent)).toEqual([expect.stringContaining("취약점 a")]);
  expect(
    within(screen.getByRole("group", { name: "위험도로 거르기" }))
      .getAllByRole("button")
      .map((b) => b.textContent),
  ).toEqual(["전체1", "높음1"]);
  // 미평가 줄만 있는 대상은 대상 고르기에도 없다(대상이 하나뿐이라 고르기 칸이 없음)
  expect(screen.queryByRole("combobox", { name: "대상" })).toBeNull();
  cleanup();
  render(<VulnTable rows={rows.slice(1)} onOpen={noop} />);
  expect(screen.getByText("위험도가 매겨진 취약점이 없어요")).toBeInTheDocument();
});

it("조치 현황: 조치 완료 = 수정 확인, 수정 미확인 = 나머지, 전체 = 합 — 이행점검을 못 읽은 줄이 있으면 조치 완료 · 수정 미확인을 확정하지 않는다", () => {
  const rows = [
    row("3", "completed", "2026-11-30T01:00:00Z"),
    row("2", "completed", "2026-11-29T01:00:00Z"),
    row("1", "completed", "2026-11-28T01:00:00Z"),
  ];
  const other = row("9", "completed", "2026-11-30T02:00:00Z");
  const runs = new Map<string, EndedRun>([
    ["3", run(stat({ confirmed: 2, items: [vuln("a", "c", "hi", "x"), vuln("b", "c", "hi", "x")], task: "30" }))],
    // 앞 점검의 위험도 미평가 줄은 지난 점검 대비에 세지 않는다(사용자 12/01)
    [
      "2",
      run(
        stat({
          confirmed: 3,
          items: [...["p", "q", "r"].map((k) => vuln(k, "c", "hi", "x")), vuln("n", "r", "none", "x")],
          task: "20",
        }),
      ),
    ],
    // 더 앞 점검은 세지 않는다(바로 앞 점검만)
    ["1", run(stat({ confirmed: 4, items: ["s", "t", "u", "w"].map((k) => vuln(k, "c", "hi", "x")), task: "10" }))],
    ["9", run(stat({ confirmed: 1, items: [vuln("z", "c", "hi", "x")], task: "90" }), "b.example")],
  ]);
  const { groups } = targetGroupsOf([other, ...rows], (r) => runs.get(r.id));
  const fu = (marks: VulnRow["fu"][]) =>
    marks.map((m, i) => ({ ...vrow(vuln(`v${i}`, "c", "hi", "x")), fu: m }) as VulnRow);
  // 앞 점검은 a.example 의 2번(3건)만 — b.example 은 앞 점검이 없어 0
  expect(
    fixTallyOf(fu(["fixed", "open", "reproduced", "none", "inconclusive"]), groups, (r) => runs.get(r.id)),
  ).toEqual({
    total: 5,
    fixed: 1,
    open: 4,
    prevTotal: 3,
    unread: 0,
  });
  expect(fixTallyOf(fu(["fixed", "loading", "failed"]), groups, (r) => runs.get(r.id))).toEqual({
    total: 3,
    fixed: null,
    open: null,
    prevTotal: 3,
    unread: 2,
  });
});
