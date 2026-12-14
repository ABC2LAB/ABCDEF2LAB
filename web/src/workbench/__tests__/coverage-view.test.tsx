import "@testing-library/jest-dom/vitest";
import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { apiFetch } from "@/lib/diagnosis/api";
import { coverageJob, coverageSnapshot } from "@/lib/diagnosis/coverage-fixtures";
import { resetUrl, useUrl } from "../live/urlDiagnosis";
import type { WorkflowSnapshot } from "../live/workflow";
import { UrlCoverageLive } from "../views/live/UrlCoverageLive";
import s from "../workbench.module.css";
vi.mock("@/lib/diagnosis/api", async (original) => ({
  ...(await original<typeof import("@/lib/diagnosis/api")>()),
  apiFetch: vi.fn(),
}));
function publish(snapshot = coverageSnapshot().workflow) {
  useUrl.setState({
    job: coverageJob,
    flow: snapshot as unknown as WorkflowSnapshot,
    flowVerified: true,
    flowError: "",
    flowUncertain: false,
  });
}
beforeEach(() => {
  vi.resetAllMocks();
  resetUrl();
  publish();
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
});
/** 끝점 목록 줄(사용자 12/14 — 한 끝점 한 줄, 칸 안 스크롤): 칸마다 글 */
const rowCells = () =>
  within(screen.getByRole("region", { name: "끝점 목록" }))
    .getAllByRole("button")
    .map((b) => [...b.children].map((c) => c.textContent));
const panel = () => screen.getByRole("complementary", { name: "끝점 상세" });
const kv = (k: string) => within(panel()).getByText(k, { selector: "dt" }).nextElementSibling;
it("공유 workflow의 끝점·방문·선택·관찰·출처·누계를 추가 조회 없이 표시한다", () => {
  render(<UrlCoverageLive />);
  expect(rowCells()).toEqual([
    ["GET", "/observed", "브라우저 요청", "방문함 · 선택됨", "200", "응답 관찰·진단 미판정"],
    ["POST", "/unvisited", "API 정적 발견", "미방문 · 미선택", "—", "미시도"],
    ["GET", "/incomplete", "HTML 링크", "방문함 · 미선택 · 응답 본문 불완전", "—", "판정 불가"],
  ]);
  // 오른쪽 패널은 처음엔 첫 끝점, 줄을 누르면 그 끝점
  expect(within(panel()).getByText("GET /observed")).toBeInTheDocument();
  expect(kv("선택")).toHaveTextContent(/^선택됨$/);
  expect(within(panel()).queryByText("관찰 오류", { selector: "dt" })).toBeNull();
  const row = within(screen.getByRole("region", { name: "끝점 목록" }))
    .getByText("/incomplete")
    .closest("button");
  fireEvent.click(row as HTMLElement);
  expect(within(panel()).getByText("GET /incomplete")).toBeInTheDocument();
  expect(kv("관찰 오류")).toHaveTextContent(/^응답 본문 불완전$/);
  expect(row).toHaveAttribute("aria-current", "true");
  // 목록은 칸 안에서 스크롤한다
  expect(screen.getByRole("region", { name: "끝점 목록" })).toHaveClass(s.log);
  expect(screen.getByText(/관찰 갱신판 7/)).toBeInTheDocument();
  expect(screen.queryByText(/예시 데이터/)).toBeNull();
  expect(apiFetch).not.toHaveBeenCalled();
});
it("미시도 점선과 관찰 실패를 구분하고 안전·확정으로 올리지 않는다", () => {
  const snap = coverageSnapshot().workflow;
  Object.assign(snap.endpoints[2], { visited: false, observation_error: "fetch_failed" });
  publish(snap);
  const { container } = render(<UrlCoverageLive />);
  const untested = container.querySelector('[data-status="untested"]') as HTMLElement;
  expect(untested.style.background).toBe("transparent");
  expect(untested.style.borderStyle).toBe("dashed");
  expect(rowCells()[2][3]).toBe("미방문 · 미선택 · 가져오기 실패");
  expect(container.querySelector('[data-status="undecidable"]')).not.toBeNull();
  expect(container.querySelector('[data-status="confirmed"]')).toBeNull();
});
it("공유 조회 실패 시 이전 관찰을 숨기고 자체 폴링/목업으로 바꾸지 않는다", () => {
  render(<UrlCoverageLive />);
  expect(screen.getByText("GET /observed")).toBeInTheDocument();
  act(() => useUrl.setState({ flowVerified: false, flowError: "fixed-unavailable" }));
  expect(screen.getByText(/커버리지를 불러오지 못했습니다/)).toBeInTheDocument();
  expect(screen.queryByText("GET /observed")).toBeNull();
  expect(apiFetch).not.toHaveBeenCalled();
});
it("방문·선택·출처·누계 누락은 불명/미시도로 표시한다", () => {
  const snap = coverageSnapshot().workflow;
  snap.endpoints = [{ id: "missing" }] as never;
  delete (snap as { counts?: unknown }).counts;
  publish(snap);
  render(<UrlCoverageLive />);
  expect(rowCells()).toEqual([["UNKNOWN", "경로 불명", "출처 불명", "방문 불명 · 선택 불명", "—", "미시도"]]);
  expect(within(panel()).getByText("UNKNOWN 경로 불명")).toBeInTheDocument();
  expect(kv("방문")).toHaveTextContent(/^방문 불명$/);
});
it("job 전환과 늦은 이전 flow를 같은 렌더에서 차단한다", () => {
  render(<UrlCoverageLive />);
  expect(screen.getByText("GET /observed")).toBeInTheDocument();
  act(() => useUrl.setState({ job: { ...coverageJob, id: "new-job", task_id: "43" } }));
  expect(screen.queryByText("GET /observed")).toBeNull();
  act(() => useUrl.setState({ flow: coverageSnapshot().workflow as unknown as WorkflowSnapshot, flowVerified: true }));
  expect(screen.queryByText("GET /observed")).toBeNull();
});
it("같은 binding의 job 객체가 갱신돼도 조회를 취소하거나 다시 시작하지 않는다", async () => {
  vi.useFakeTimers();
  render(<UrlCoverageLive />);
  for (let i = 0; i < 5; i++) {
    await act(async () => {
      useUrl.setState({ job: { ...coverageJob, revision: coverageJob.revision + i } });
      await vi.advanceTimersByTimeAsync(2000);
    });
  }
  expect(screen.getByText("GET /observed")).toBeInTheDocument();
  expect(apiFetch).not.toHaveBeenCalled();
});
it("서버 누계 불일치는 숨기지 않고 경고한다", () => {
  const snap = coverageSnapshot().workflow;
  snap.counts.found = 0;
  publish(snap);
  render(<UrlCoverageLive />);
  expect(screen.getByRole("alert")).toHaveTextContent("집계 불일치");
});
it("내보내기·공유 버튼을 제공하지 않는다", () => {
  render(<UrlCoverageLive />);
  for (const el of [...screen.queryAllByRole("button"), ...screen.queryAllByRole("link")])
    expect(el.textContent).not.toMatch(/내보내기|공유|export/i);
});
it("실제 workflow가 없으면 API나 예시를 만들지 않는다", () => {
  useUrl.setState({ job: null, flow: null, flowVerified: false });
  render(<UrlCoverageLive />);
  expect(screen.getByText(/실제 워크플로 진단을 선택/)).toBeInTheDocument();
  expect(apiFetch).not.toHaveBeenCalled();
});
