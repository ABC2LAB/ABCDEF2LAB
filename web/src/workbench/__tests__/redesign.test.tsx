// 시안 짜임으로 바꾼 실제 연결 화면: 증거 펼치기 · 레일 현재 표시 · 범위 기본 선택 · 대시보드 승인 카드.

import "@testing-library/jest-dom/vitest";
import { useState } from "react";

import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("../live/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../live/api")>()),
  fetchRequestApprovals: vi.fn(),
}));
vi.mock("../live/e2Requests", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../live/e2Requests")>()),
  readE2RequestDetail: vi.fn(),
  readE2Requests: vi.fn(),
}));
vi.mock("../live/savedApprovals", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../live/savedApprovals")>()),
  readSavedApprovals: vi.fn(),
}));
vi.mock("../live/diagnosticCandidates", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../live/diagnosticCandidates")>()),
  fetchLiveCandidates: vi.fn(),
}));
vi.mock("../live/workflowEvents", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../live/workflowEvents")>()),
  readWorkflowEvents: vi.fn(),
}));
vi.mock("@/lib/diagnosis/request-approvals", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/diagnosis/request-approvals")>()),
  getRequestApproval: vi.fn(),
  decideRequestApproval: vi.fn(),
}));

import { ApiError } from "@/lib/diagnosis/api";
import { catalog, handle, running, scope } from "@/lib/diagnosis/diagnosis-url-fixtures";
import * as ra from "@/lib/diagnosis/request-approvals";

import * as api from "../live/api";
import * as cands from "../live/diagnosticCandidates";
import type { E2RequestDetail, E2RequestRow } from "../live/e2Requests";
import * as e2req from "../live/e2Requests";
import { LiveRailTasks } from "../live/rail";
import type { SavedApproval } from "../live/savedApprovals";
import * as saved from "../live/savedApprovals";
import { resetUrl, useUrl } from "../live/urlDiagnosis";
import { useUrlRuns } from "../live/urlRunList";
import { FLOW_VERSION, type WorkflowSnapshot } from "../live/workflow";
import * as wfEvents from "../live/workflowEvents";
import { type Shell, ShellContext, type View } from "../shell";
import { Phases } from "../ui/parts";
import {
  ReportApprovalDetail,
  ReportApprovals,
  showApprovalTab,
  useSavedApprovals,
} from "../views/live/savedApprovals";
import { UrlDashboardLive } from "../views/live/UrlDashboardLive";
import { gaugeSegments, prettyEvidence, stoppedReviewable, UrlLiveLive } from "../views/live/UrlLiveLive";
import {
  crawlBar,
  eventText,
  GROUPS,
  group,
  Pth,
  WorkflowCrawlLive,
  WorkflowScopeLive,
} from "../views/live/workflowViews";
import { type FakeLedger, ledgerEntries, serveLedger } from "./workflow-events-fake";

const noop = () => undefined;
/**
 * 탐색 기록은 서버 사건 원장(사건 이력 API)을 읽는다. 시험이 따로 정하지 않았으면 지금 흐름 상태의 events 를 원장으로 삼는다
 * (흐름이 다른 점검이면 흐름 없음). 원장 쪽 규칙 · 계약 모양은 workflow-events-fake 가 서버와 같이 맞춘다
 */
const ledgerFromFlow = async (j: { id: string; task_id?: string }, q: wfEvents.WorkflowEventQuery) => {
  const f = useUrl.getState().flow;
  if (!f || f.job_id !== j.id) return null;
  return serveLedger(j, { entries: ledgerEntries(f.events) }, q);
};
const shell = (route: View, over: Partial<Shell> = {}): Shell => ({
  route,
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
  ...over,
});

const job = {
  ...running,
  input: { ...running.input, workflow_mode: "user_approval_v1" as const },
  scope: { ...scope, approval_mode: "workbench_selective_v1" as const, methods: ["GET", "POST"] },
};
const ep = (id: string, method: string, path: string, change: "possible" | "attested_read" | "blocked") => ({
  id,
  method,
  path,
  from: "/",
  kind: "api",
  source: "html_link",
  in_scope: change !== "blocked",
  change,
  visited: change === "attested_read",
  selected: false,
  duplicates: 0,
});
const flow: WorkflowSnapshot = {
  format: FLOW_VERSION,
  job_id: job.id,
  task_id: "42",
  run_ref: `run-${job.id}`,
  source_digest: job.source_digest,
  revision: 12,
  mode: "user_approval_v1",
  stage: "awaiting_selection",
  paused: false,
  initial_completed: true,
  reversible_writes: true,
  deep_runs: 0,
  deep_closed: 0,
  limits: {
    format: FLOW_VERSION,
    max_pages: 4,
    max_endpoints: 32,
    max_response_bytes: 4096,
    allow_reversible_writes: true,
  },
  counts: { found: 3, visited: 1, queued: 0, sent: 1, attempted: 1, unknown: 0, blocked: 0 },
  endpoints: [
    ep("read", "GET", "/api/products/1", "attested_read"),
    ep("write", "PUT", "/api/users/2", "possible"),
    ep("off", "DELETE", "/api/products/1", "blocked"),
  ],
  events: [],
  commands: [],
  updated_at: "2026-11-11T01:00:00Z",
};

beforeEach(() => {
  vi.resetAllMocks();
  vi.mocked(wfEvents.readWorkflowEvents).mockImplementation(ledgerFromFlow);
  resetUrl({ kind: "v2", catalog });
  // 이 파일의 대시보드 시험은 점검별(점검 하나) 대시보드를 본다 — 기본 보기는 전체(통합 대시보드, 사용자 11/26)
  localStorage.setItem("abc2lab-dash-mode", "run");
});
afterEach(cleanup);

describe("증거 펼치기", () => {
  it("안에 든 JSON 문자열까지 들여 펼치고 값은 가리지 않는다(DLP 폐기)", () => {
    const raw = JSON.stringify({
      tool_output: JSON.stringify({ status: 200, body: JSON.stringify({ token: "abc123", ok: true }) }),
    });
    const out = prettyEvidence(raw);
    expect(out).toContain('"status": 200');
    expect(out).toContain('"ok": true');
    expect(out).toContain('"token": "abc123"');
    expect(out).not.toContain('\\"');
  });
  it("JSON 이 아니면 글 그대로", () => {
    expect(prettyEvidence("GET / HTTP/1.1")).toBe("GET / HTTP/1.1");
  });
});

describe("레일 현재 표시", () => {
  it("이 점검의 화면(대시보드 포함)을 보고 있을 때만 그 줄에 aria-current 를 단다", () => {
    useUrl.setState({ handle, job, verified: true, flow, flowVerified: true });
    const { rerender } = render(
      <ShellContext.Provider value={shell("declaration")}>
        <LiveRailTasks />
      </ShellContext.Provider>,
    );
    expect(screen.getByRole("button", { name: /target\.example/ })).not.toHaveAttribute("aria-current");
    // 대시보드도 이 점검을 오른쪽에 보여 현재 표시를 단다(사용자 11/24)
    rerender(
      <ShellContext.Provider value={shell("dashboard")}>
        <LiveRailTasks />
      </ShellContext.Provider>,
    );
    expect(screen.getByRole("button", { name: /target\.example/ })).toHaveAttribute("aria-current", "true");
    rerender(
      <ShellContext.Provider value={shell("scope")}>
        <LiveRailTasks />
      </ShellContext.Provider>,
    );
    const row = screen.getByRole("button", { name: /target\.example/ });
    expect(row).toHaveAttribute("aria-current", "true");
    // 상태 색 점 대신 현재 표시(mk)만 있다
    expect(row.querySelectorAll("span[aria-hidden]")).toHaveLength(1);
    expect(within(row).getByText("탐색 완료 / 범위 확인 대기")).toBeInTheDocument();
  });
});

describe("점검 진행 단계 게이지", () => {
  // 사용자 11/23: 다 끝나면 '모든 단계를 마쳤습니다 · 결과 저장' 대신 '점검 완료'
  // 단계는 자산 탐색 → 진단 → 재현 검증 → 결과(사용자 12/15): 결과가 저장되고 재현 검증할 후보가 없으면 결과까지 끝
  it("모든 단계가 끝나고 결과가 저장되면 '점검 완료'", async () => {
    const rem = vi.spyOn(api, "fetchRemediation").mockResolvedValue({ task_id: 42, entries: [] } as never);
    useUrl.setState({
      handle,
      job: { ...job, state: "completed", started: true, drain_complete: true, result_ready: true },
      verified: true,
      flow: { ...flow, stage: "completed", deep_runs: 1, deep_closed: 1 },
      flowVerified: true,
    });
    render(
      <ShellContext.Provider value={shell("live")}>
        <UrlLiveLive />
      </ShellContext.Provider>,
    );
    const gauge = document.getElementById("lGauge") as HTMLElement;
    await waitFor(() => expect(gauge).toHaveAttribute("aria-label", "점검 단계 진행: 점검 완료"));
    expect(gauge).toHaveTextContent("점검 완료");
    expect(gauge).not.toHaveTextContent("모든 단계를 마쳤습니다");
    // 다 끝나면 초록(사용자 11/23)
    expect(gauge.querySelector('[class*="lghead"]')?.className).toMatch(/done/);
    rem.mockRestore();
  });

  // 사용자 12/15: 중지한 점검도 결과가 저장됐으면 재현 검증 차례 — 게이지가 후보 상태를 읽는다(받을지는 서버가 정함)
  it("중지했어도 결과가 저장된 점검은 재현 검증 칸까지 가고 후보 상태를 읽는다", async () => {
    const rem = vi.spyOn(api, "fetchRemediation").mockResolvedValue({ task_id: 42, entries: [] } as never);
    useUrl.setState({
      handle,
      job: { ...job, state: "cancelled", started: true, drain_complete: true, result_ready: true },
      verified: true,
      flow: { ...flow, stage: "stopped", deep_runs: 2, deep_closed: 1 },
      flowVerified: true,
    });
    render(
      <ShellContext.Provider value={shell("live")}>
        <UrlLiveLive />
      </ShellContext.Provider>,
    );
    const gauge = document.getElementById("lGauge") as HTMLElement;
    // 후보가 없으면 읽은 뒤 결과까지 끝 — 읽지 않았으면 '보고서에서 후보 고르기'에 머문다. 중지한 점검이라 '점검 완료'라 하지 않는다
    await waitFor(() => expect(gauge).toHaveAttribute("aria-label", "점검 단계 진행: 중지한 점검 / 결과 저장"));
    rem.mockRestore();
  });
});

describe("점검 단계 줄", () => {
  // 사용자 11/23: 점검이 다 끝난 뒤 자산 탐색을 눌러 보면 그 단계도 '1'이 아니라 초록 체크
  it("지금 보는 단계도 이미 끝났으면 번호 대신 체크, 아직 진행 중인 단계는 번호", () => {
    useUrl.setState({
      handle,
      job: { ...job, started: true, result_ready: true },
      verified: true,
      flow: { ...flow, stage: "completed" },
      flowVerified: true,
    });
    const { unmount } = render(<Phases phase="crawl" />);
    const crawl = screen.getByRole("link", { name: /자산 탐색/ });
    expect(crawl).toHaveAttribute("aria-current", "step");
    expect(crawl).toHaveAttribute("title", "이 점검에서 끝난 단계");
    expect(crawl).toHaveTextContent(/^자산 탐색$/);
    unmount();
    useUrl.setState({ job: { ...job, started: false, result_ready: false }, flow: { ...flow, stage: "crawling" } });
    render(<Phases phase="crawl" />);
    const now = screen.getByRole("link", { name: /자산 탐색/ });
    expect(now).not.toHaveAttribute("title");
    expect(now).toHaveTextContent(/^1자산 탐색$/);
  });

  // 사용자 11/23: 자산 탐색이 도는 중이면 '1' 테두리가 돈다(찾은 게 없어도 도는 중임을 보인다)
  // 단계 줄은 점검 흐름대로 자산 탐색 → 진단 → 재현 검증 → 결과 보기(사용자 12/15)
  it("진단 중이면 '2'가 돌고, 결과가 저장되면 멈춘다", () => {
    const ring = () => screen.getByRole("link", { name: /진단/ }).querySelector("span") as HTMLElement;
    useUrl.setState({
      handle,
      job: { ...job, started: true, result_ready: false },
      flow: { ...flow, stage: "diagnosing" },
    });
    const first = render(<Phases phase="report" />);
    expect(ring().className).toMatch(/running/);
    expect(ring()).toHaveAttribute("title", "진단 중");
    expect(screen.getByRole("link", { name: /자산 탐색/ }).querySelector("span")?.className).not.toMatch(/running/);
    first.unmount();
    useUrl.setState({ job: { ...job, started: true, result_ready: true }, flow: { ...flow, stage: "completed" } });
    render(<Phases phase="live" />);
    expect(ring().className).not.toMatch(/running/);
  });

  it("자산 탐색 중이면 '1'이 돌고, 일시정지 · 탐색 끝 · 다른 단계 번호는 돌지 않는다", () => {
    const ring = () => screen.getByRole("link", { name: /자산 탐색/ }).querySelector("span") as HTMLElement;
    useUrl.setState({
      handle,
      job: { ...job, started: false, result_ready: false },
      flow: { ...flow, stage: "crawling" },
    });
    const first = render(<Phases phase="live" />);
    expect(ring().className).toMatch(/running/);
    expect(ring()).toHaveAttribute("title", "탐색 중");
    expect(screen.getByRole("link", { name: /진단/ }).querySelector("span")?.className).not.toMatch(/running/);
    first.unmount();
    useUrl.setState({ flow: { ...flow, stage: "crawling", paused: true } });
    const second = render(<Phases phase="crawl" />);
    expect(ring().className).not.toMatch(/running/);
    second.unmount();
    useUrl.setState({ flow: { ...flow, stage: "awaiting_selection" } });
    render(<Phases phase="crawl" />);
    expect(ring().className).not.toMatch(/running/);
  });
});

describe("범위 확인", () => {
  const mountScope = (over: Partial<Shell> = {}) => {
    useUrl.setState({ handle, job, verified: true, flow, flowVerified: true });
    render(
      <ShellContext.Provider value={shell("scope", over)}>
        <WorkflowScopeLive />
      </ShellContext.Provider>,
    );
    return {
      found: screen.getByRole("region", { name: /^발견한 API/ }),
      insp: screen.getByRole("complementary", { name: "경로 상세" }),
    };
  };

  it("가운데는 발견한 API 카드만 있고, 옛 요약 · 시작 전 점검 · 거르기 · 표 · 새 경로 처리 규칙은 없다", () => {
    const { found } = mountScope();
    expect(within(found).getByRole("radiogroup", { name: "보이는 경로" })).toBeInTheDocument();
    expect(document.getElementById("sCount")).toBeNull();
    expect(document.getElementById("sTable")).toBeNull();
    expect(screen.queryByLabelText("시작 전 점검")).toBeNull();
    expect(screen.queryByText("점검 중 새로 찾은 경로 처리 규칙")).toBeNull();
    // 제목(발견한 API · 수)과 그 위 '탐색하는 대로 채워짐' 글은 화면에 없다
    expect(within(found).queryByRole("heading")).toBeNull();
    expect(within(found).queryByText(/발견한 API/)).toBeNull();
    expect(screen.queryByText("탐색하는 대로 채워짐")).toBeNull();
    expect(screen.queryByText(/찾은 경로/)).toBeNull();
    // 검색은 거르기 줄의 오른쪽 끝에 하나
    const filterRow = within(found).getByRole("radiogroup", { name: "보이는 경로" }).parentElement as HTMLElement;
    expect(filterRow).toContainElement(within(found).getByRole("searchbox", { name: "경로 검색" }));
    // 막대 · 범례(자동 포함 · 로그인 …) · 아래 '묶음 이름 · 경로 규칙' 글은 없다
    expect(within(found).queryByText(/^자동 포함/)).toBeNull();
    expect(within(found).queryByText(/^로그인/)).toBeNull();
    expect(within(found).queryByText("묶음 이름 / 경로 규칙")).toBeNull();
    expect(screen.queryByText("AI 추정 묶음")).toBeNull();
  });

  it("오른쪽 패널은 경로를 고르기 전에도 펼쳐 두고 고르라는 안내를 보인다", () => {
    const openInsp = vi.fn();
    const { insp } = mountScope({ openInsp });
    expect(within(insp).getByText("경로를 고르세요")).toBeInTheDocument();
    expect(insp.parentElement?.className).not.toMatch(/vb-fold/);
    // 이 화면만의 펼치기 버튼은 없고 작업대 공통 접기 버튼만
    expect(screen.queryByRole("button", { name: "오른쪽 패널 펼치기" })).toBeNull();
    expect(screen.getByRole("button", { name: "오른쪽 패널 접기" })).toBeInTheDocument();
    expect(openInsp).not.toHaveBeenCalled();
  });

  it("바탕 상태 조회가 실패해 진단이 결과 불명이면 시작 버튼을 끄고 까닭을 보인다 (눌러도 아무 일 없게 두지 않음)", () => {
    mountScope();
    const start = () => screen.getByRole("button", { name: /선택한 범위로 점검 시작/ });
    expect(start()).toBeEnabled();
    act(() => useUrl.setState({ job: null, verified: false, uncertain: true, error: "상태를 확인하지 못했어요." }));
    expect(start()).toBeDisabled();
    expect(start()).toHaveAttribute("title", "점검 상태를 확인하지 못해 보내지 않습니다. 상태를 다시 조회하세요.");
  });

  it("알약을 누르면 오른쪽 상세에서 점검 포함을 고른다: 읽기 경로는 기본 포함, 데이터 변경은 직접, 제외 경로는 못 고름", () => {
    const openInsp = vi.fn();
    const { found, insp } = mountScope({ openInsp });
    const getPill = within(found).getByRole("button", { name: /^GET \/api\/products\/1, 점검에 포함/ });
    fireEvent.click(getPill);
    expect(openInsp).toHaveBeenCalledTimes(1);
    expect(insp.parentElement?.className).not.toMatch(/vb-fold/);
    expect(getPill).toHaveAttribute("aria-current", "true");
    expect(within(insp).getByRole("checkbox", { name: "GET /api/products/1 점검에 포함" })).toBeChecked();
    expect(within(insp).getByText("자동 포함")).toBeInTheDocument();
    // '기본 정보 | 요청/응답' 탭 없이 관찰한 사실과 요청 / 응답이 한 화면에 같이 보인다(사용자 12/14)
    expect(within(insp).queryByRole("tablist")).toBeNull();
    expect(within(insp).queryByRole("tab")).toBeNull();
    for (const t of ["관찰한 사실", "요청", "응답"]) {
      const el = within(insp).getByText(t, { selector: "h3" });
      expect(el.closest("[hidden]")).toBeNull();
    }
    // 'AI 추정' 칸(기능, 묶음)은 없다(사용자 12/14 — 기능은 늘 비고 묶음은 머리 위 글과 같다)
    expect(within(insp).queryByText("AI 추정")).toBeNull();
    expect(within(insp).queryByText("묶음")).toBeNull();
    expect(insp).not.toHaveTextContent("경로 규칙");
    // 데이터를 바꾸는 경로는 기본으로 빠져 있고 직접 넣는다. 넣으면 알약에 표시되고 상세 딱지도 바뀐다
    fireEvent.click(within(found).getByRole("button", { name: /^PUT \/api\/users\/2/ }));
    expect(getPill).not.toHaveAttribute("aria-current");
    const write = within(insp).getByRole("checkbox", { name: "PUT /api/users/2 점검에 포함" });
    expect(write).not.toBeChecked();
    // 아직 안 넣은 데이터 변경 경로는 '제외'가 아니라 '승인 필요'(사용자 12/15 — 막힌 경로처럼 보였다)
    expect(within(insp).getByText("승인 필요")).toBeInTheDocument();
    expect(within(insp).queryByText("제외")).toBeNull();
    fireEvent.click(write);
    expect(write).toBeChecked();
    expect(within(insp).getByText("포함 / 보낼 때 승인")).toBeInTheDocument();
    expect(within(found).getByRole("button", { name: /^PUT \/api\/users\/2.*점검에 포함/ })).toBeInTheDocument();
    for (const b of screen.getAllByRole("button", { name: /선택한 범위로 점검 시작/ })) expect(b).toBeEnabled();
    // 범위 밖 경로는 고를 수 없다
    fireEvent.click(within(found).getByRole("button", { name: /^DELETE \/api\/products\/1/ }));
    expect(within(insp).getByRole("checkbox", { name: "DELETE /api/products/1 점검에 포함" })).toBeDisabled();
  });
});

describe("범위 확인 · 한 번에 고르기", () => {
  const mount = (over: Partial<Shell> = {}, f: WorkflowSnapshot = flow) => {
    useUrl.setState({ handle, job, verified: true, flow: f, flowVerified: true });
    render(
      <ShellContext.Provider value={shell("scope", over)}>
        <WorkflowScopeLive />
      </ShellContext.Provider>,
    );
    return screen.getByRole("region", { name: /^발견한 API/ });
  };
  const products = group(ep("x", "GET", "/api/products/1", "attested_read"));

  it("묶음 머리 체크로 묶음 전체를 넣고 빼며, 고를 수 없는 경로는 건너뛰고 알린다", () => {
    const found = mount();
    const box = within(found).getByRole("checkbox", { name: `${products} 묶음 전체 점검에 포함` });
    // 읽기 1 은 기본 포함, 같은 묶음의 삭제 1 은 범위 밖 → 고를 수 있는 것은 전부 들어가 있어 체크
    expect(box).toBeChecked();
    // 묶음 머리에 이 묶음에서 점검에 넣은 경로 수(사용자 11/24: 포함 표시가 약했다), 하나도 없으면 두지 않는다
    const head = box.parentElement as HTMLElement;
    expect(within(head).getByText("포함 1")).toBeInTheDocument();
    fireEvent.click(box);
    expect(box).not.toBeChecked();
    expect(within(head).queryByText(/^포함 /)).toBeNull();
    // 결과 안내 글은 두지 않는다(알약 표시로 보인다)
    expect(within(found).queryByRole("status")).toBeNull();
    expect(within(found).queryAllByRole("button", { name: /점검에 포함/ })).toHaveLength(0);
    fireEvent.click(box);
    expect(box).toBeChecked();
  });

  it("묶음의 일부만 넣었으면 묶음 체크는 빈칸이다(반쯤 체크 '−'를 쓰지 않는다)", () => {
    const f: WorkflowSnapshot = {
      ...flow,
      endpoints: [ep("r", "GET", "/api/products/1", "attested_read"), ep("w", "PUT", "/api/products/2", "possible")],
    };
    expect(group(f.endpoints[1])).toBe(products);
    const found = mount({}, f);
    const box = within(found).getByRole("checkbox", { name: `${products} 묶음 전체 점검에 포함` }) as HTMLInputElement;
    expect(box.checked).toBe(false);
    expect(box.indeterminate).toBe(false);
    fireEvent.click(box);
    expect(box.checked).toBe(true);
    expect(box.indeterminate).toBe(false);
  });

  // 경로 오른쪽 네모칸(사용자 11/25): 체크 = 점검에 포함, 누르면 바로 넣고 빼고, 여러 개는 차례로 체크. 경로 이름은 상세
  it("경로 오른쪽 네모칸은 누르면 바로 넣고 빼며 여러 개를 차례로 체크하고, 경로 이름을 누르면 오른쪽 상세가 뜬다", () => {
    const openInsp = vi.fn();
    const found = mount({ openInsp }, { ...flow, reversible_writes: true });
    const getBox = within(found).getByRole("checkbox", { name: "GET /api/products/1 점검에 포함" });
    const putBox = within(found).getByRole("checkbox", { name: "PUT /api/users/2 점검에 포함" });
    // 읽기 경로는 기본 포함, 데이터 변경은 직접
    expect(getBox).toBeChecked();
    expect(putBox).not.toBeChecked();
    fireEvent.click(putBox);
    expect(putBox).toBeChecked();
    expect(within(found).getByRole("button", { name: /^PUT \/api\/users\/2.*점검에 포함/ })).toBeInTheDocument();
    fireEvent.click(getBox);
    expect(getBox).not.toBeChecked();
    // 네모칸은 상세를 열지 않는다
    expect(openInsp).not.toHaveBeenCalled();
    // 경로 이름을 누르면 오른쪽 상세(aria-current)
    const getName = within(found).getByRole("button", { name: /^GET \/api\/products\/1/ });
    fireEvent.click(getName);
    expect(openInsp).toHaveBeenCalledTimes(1);
    expect(getName).toHaveAttribute("aria-current", "true");
    // 상세의 점검 포함 체크와 경로 네모칸은 같은 상태다
    const insp = screen.getByRole("complementary", { name: "경로 상세" });
    expect(within(insp).getByRole("checkbox", { name: "GET /api/products/1 점검에 포함" })).not.toBeChecked();
    // 상세 머리 위 작은 글은 묶음 이름만, '발견한 API /' 앞말은 없다(사용자 12/14)
    expect(within(insp).getByText(products)).toBeInTheDocument();
    expect(insp).not.toHaveTextContent(/발견한 API \//);
    // 여러 개 고르기 버튼 · 포함하기 / 제외하기 줄은 없다
    expect(within(found).queryByRole("button", { name: "제외 경로" })).toBeNull();
    expect(within(found).queryByRole("button", { name: "포함하기" })).toBeNull();
    expect(within(found).queryByRole("button", { name: "제외하기" })).toBeNull();
  });

  it("고를 수 없는 경로(범위 밖 · 사전 쓰기 승인 없는 데이터 변경)의 네모칸은 꺼져 있다", () => {
    const found = mount({}, { ...flow, reversible_writes: false });
    expect(within(found).getByRole("checkbox", { name: "DELETE /api/products/1 점검에 포함" })).toBeDisabled();
    expect(within(found).getByRole("checkbox", { name: "PUT /api/users/2 점검에 포함" })).toBeDisabled();
    expect(within(found).getByRole("checkbox", { name: "GET /api/products/1 점검에 포함" })).toBeEnabled();
  });

  // 서버 선택 검사와 같게: 범위 안이어도 막힘(blocked) 경로는 고를 수 없다 — 넣으면 서버가 선택 전체를 거절한다(11/25)
  it("범위 안이어도 막힘(blocked) 경로의 네모칸은 꺼져 있다(쓰기 승인이 있어도)", () => {
    const blocked: WorkflowSnapshot = {
      ...flow,
      reversible_writes: true,
      endpoints: flow.endpoints.map((e) =>
        e.id === "write" ? { ...e, in_scope: true, change: "blocked" as const } : e,
      ),
    };
    const found = mount({}, blocked);
    expect(within(found).getByRole("checkbox", { name: "PUT /api/users/2 점검에 포함" })).toBeDisabled();
    expect(within(found).getByRole("checkbox", { name: "GET /api/products/1 점검에 포함" })).toBeEnabled();
  });

  it("내가 점검에서 뺀 알약만 흐리게 · 취소선으로 표시하고, 다시 넣으면 사라진다 (처음부터 빠진 경로와 구분)", () => {
    const found = mount();
    const putName = within(found).getByRole("button", { name: /^PUT \/api\/users\/2/ });
    const isDropped = (name: HTMLElement) => /점검에서 제외함/.test(name.getAttribute("aria-label") ?? "");
    // 처음부터 빠져 있던 데이터 변경 경로는 뺀 표시가 없다
    expect(isDropped(putName)).toBe(false);
    const getName = within(found).getByRole("button", { name: /^GET \/api\/products\/1/ });
    const getBox = within(found).getByRole("checkbox", { name: "GET /api/products/1 점검에 포함" });
    fireEvent.click(getBox);
    expect(isDropped(getName)).toBe(true);
    expect(getName.parentElement?.className).toMatch(/drop/);
    // '제외함' 글자는 화면에 붙이지 않는다(읽기 이름에만)
    expect(getName).not.toHaveTextContent("제외함");
    fireEvent.click(getBox);
    expect(isDropped(getName)).toBe(false);
    expect(getName.parentElement?.className).not.toMatch(/drop/);
  });

  it("검색창은 메서드 · 경로 글자로 알약을 거르고(대소문자 무시), 맞는 게 없으면 알린다", () => {
    const found = mount();
    const search = within(found).getByRole("searchbox", { name: "경로 검색" });
    fireEvent.change(search, { target: { value: "USERS" } });
    expect(within(found).getByRole("button", { name: /^PUT \/api\/users\/2/ })).toBeInTheDocument();
    expect(within(found).queryByRole("button", { name: /^GET \/api\/products\/1/ })).toBeNull();
    fireEvent.change(search, { target: { value: "delete" } });
    expect(within(found).getByRole("button", { name: /^DELETE \/api\/products\/1/ })).toBeInTheDocument();
    expect(within(found).queryByRole("button", { name: /^PUT / })).toBeNull();
    fireEvent.change(search, { target: { value: "/nothing-here" } });
    expect(within(found).getByText("검색과 맞는 경로가 없습니다.")).toBeInTheDocument();
    fireEvent.change(search, { target: { value: "" } });
    expect(within(found).getAllByRole("button", { name: /^(GET|PUT|DELETE) \// })).toHaveLength(3);
  });

  it("Shift 를 누른 채 네모칸을 누르면 같은 묶음에서 앞서 누른 칸부터 그 칸까지 같은 쪽으로 맞춘다", () => {
    const f: WorkflowSnapshot = {
      ...flow,
      endpoints: [1, 2, 3].map((n) => ep(`p${n}`, "GET", `/api/products/${n}`, "attested_read")),
    };
    const found = mount({}, f);
    const box = (n: number) => within(found).getByRole("checkbox", { name: `GET /api/products/${n} 점검에 포함` });
    // 셋 다 기본 포함 → 1을 빼고, Shift 로 3을 누르면 1~3이 모두 빠진다
    fireEvent.click(box(1));
    fireEvent.click(box(3), { shiftKey: true });
    for (const n of [1, 2, 3]) expect(box(n)).not.toBeChecked();
    // 다시 1을 넣고 Shift 로 2까지 → 1 · 2 들어가고 3은 그대로 빠짐
    fireEvent.click(box(1));
    fireEvent.click(box(2), { shiftKey: true });
    expect(box(1)).toBeChecked();
    expect(box(2)).toBeChecked();
    expect(box(3)).not.toBeChecked();
    // Shift 안내 글은 두지 않는다
    expect(within(found).queryByText(/Shift/)).toBeNull();
  });

  it("범위 확인이 끝난 뒤(선택 대기 아님)에는 묶음 체크와 경로 네모칸을 쓸 수 없다", () => {
    const found = mount({}, { ...flow, stage: "diagnosing" });
    for (const box of within(found).getAllByRole("checkbox", { name: /점검에 포함/ })) expect(box).toBeDisabled();
    // 경로 이름은 눌러 상세를 볼 수 있다
    expect(within(found).getByRole("button", { name: /^GET \/api\/products\/1/ })).toBeEnabled();
  });
});

describe("범위 확인 · 발견한 API (자산 탐색 오른쪽 패널에서 옮김)", () => {
  it("발견한 API는 묶음 카드로만 보이고 '주소 구조' 보기 전환은 없다 (시안 v32)", () => {
    useUrl.setState({ handle, job, verified: true, flow, flowVerified: true });
    render(
      <ShellContext.Provider value={shell("scope")}>
        <WorkflowScopeLive />
      </ShellContext.Provider>,
    );
    const found = screen.getByRole("region", { name: /^발견한 API/ });
    expect(within(found).getByRole("radiogroup", { name: "보이는 경로" })).toBeInTheDocument();
    expect(screen.queryByRole("radiogroup", { name: "보기 방식" })).toBeNull();
    expect(screen.queryByText("주소 구조")).toBeNull();
  });

  it("'제외' 거르기에는 새 점검에서 넣은 제외 경로 패턴을 먼저 보이고(탐색하지 않아 목록에 없을 수 있다고), 전체에서는 두지 않는다", () => {
    useUrl.setState({
      handle,
      job: { ...job, input: { ...job.input, excluded_paths: "/api/admin/*\n /logout \n\n" } },
      verified: true,
      flow,
      flowVerified: true,
    });
    render(
      <ShellContext.Provider value={shell("scope")}>
        <WorkflowScopeLive />
      </ShellContext.Provider>,
    );
    const found = screen.getByRole("region", { name: /^발견한 API/ });
    expect(within(found).queryByRole("region", { name: "새 점검에서 뺀 경로" })).toBeNull();
    fireEvent.click(within(found).getByRole("radio", { name: "제외" }));
    const box = within(found).getByRole("region", { name: "새 점검에서 뺀 경로" });
    expect(
      within(box)
        .getAllByText(/^\/(api\/admin\/\*|logout)$/)
        .map((x) => x.textContent),
    ).toEqual(["/api/admin/*", "/logout"]);
    // 안내 문장은 두지 않는다(사용자 12/01) — 뺀 경로만 보인다
    expect(within(box).queryByText(/아래 목록에 없을 수 있습니다/)).toBeNull();
  });

  it("발견한 API: 아직 안 나온 묶음, 거르기별 빈 글, 로그인 범례 자리, 경로 상세엔 늘 비던 요청 횟수 / 기능 줄이 없다 (시안 v24, v32)", () => {
    useUrl.setState({
      handle,
      job,
      verified: true,
      flow: {
        ...flow,
        stage: "crawling",
        initial_completed: false,
        endpoints: [ep("read", "GET", "/api/products/1", "attested_read")],
      },
      flowVerified: true,
    });
    render(
      <ShellContext.Provider value={shell("scope")}>
        <WorkflowScopeLive />
      </ShellContext.Provider>,
    );
    const found = screen.getByRole("region", { name: /^발견한 API/ });
    // 탐색 중 상품·리뷰 하나만 나왔으면 나머지 묶음이 '아직 찾지 못한 묶음' (시안 카드 순서)
    expect(within(found).getByText(/^아직 찾지 못한 묶음 \/ /)).toHaveTextContent(
      "API, 계정, 주문, 결제, 관리자, JS 파일",
    );
    fireEvent.click(within(found).getByRole("radio", { name: "승인 필요" }));
    expect(within(found).getByText("승인이 필요한 경로가 아직 없습니다.")).toBeInTheDocument();
    fireEvent.click(within(found).getByRole("radio", { name: "제외" }));
    expect(within(found).getByText("제외한 경로가 아직 없습니다.")).toBeInTheDocument();
    fireEvent.click(within(found).getByRole("radio", { name: "전체" }));
    fireEvent.click(within(found).getByRole("button", { name: /\/api\/products\/1/ }));
    const detail = screen.getByRole("complementary", { name: "경로 상세" });
    // 서버가 주지 않아 늘 비던 요청 횟수 / 근거 / 기능 줄은 없다(사용자 12/14)
    expect(within(detail).queryByText("요청 횟수")).toBeNull();
    expect(within(detail).queryByText("근거")).toBeNull();
    expect(within(detail).queryByText("기능")).toBeNull();
    expect(detail).not.toHaveTextContent("연결 전");
  });
});

describe("자산 탐색", () => {
  const withRow: WorkflowSnapshot = {
    ...flow,
    events: [{ at: "2026-11-11T01:00:01Z", kind: "sent", method: "GET", path: "/api/products/1", status: 200 }],
  };

  it("오른쪽 패널은 기록을 고르기 전에도 펼쳐 두고(고르라는 안내), 발견한 API 목록은 자산 탐색에 없다", () => {
    const openInsp = vi.fn();
    useUrl.setState({ handle, job, verified: true, flow: withRow, flowVerified: true });
    render(
      <ShellContext.Provider value={shell("crawl", { openInsp })}>
        <WorkflowCrawlLive />
      </ShellContext.Provider>,
    );
    // 머리의 패널 버튼(좁은 화면 서랍)은 '기록 상세'
    expect(screen.getByRole("button", { name: "기록 상세" })).toBeInTheDocument();
    // 머리의 예시 화면 진입 버튼(탐색 결과 · 진단 결과)은 뺐다 (사용자 11/17)
    expect(screen.queryByRole("button", { name: "탐색 결과" })).toBeNull();
    expect(screen.queryByRole("button", { name: /진단 결과/ })).toBeNull();
    expect(screen.queryByRole("radiogroup", { name: "보이는 경로" })).toBeNull();
    const aside = screen.getByRole("complementary", { name: "기록 상세" });
    expect(within(aside).getByText("기록을 고르세요")).toBeInTheDocument();
    // 고르기 전에도 접지 않는다: 이 화면만의 접힘 · 펼치기 버튼은 없고 작업대 공통 접기 버튼만
    expect(aside.parentElement?.className).not.toMatch(/vb-fold/);
    expect(screen.queryByRole("button", { name: "오른쪽 패널 펼치기" })).toBeNull();
    expect(screen.getByRole("button", { name: "오른쪽 패널 접기" })).toBeInTheDocument();
    expect(openInsp).not.toHaveBeenCalled();
  });

  it("기록 줄을 누르면 패널이 펼쳐지고 그 기록이 오른쪽 패널에 나온다 (줄 아래로 펼치지 않는다)", async () => {
    const openInsp = vi.fn();
    useUrl.setState({ handle, job, verified: true, flow: withRow, flowVerified: true });
    render(
      <ShellContext.Provider value={shell("crawl", { openInsp })}>
        <WorkflowCrawlLive />
      </ShellContext.Provider>,
    );
    const log = document.getElementById("cLog") as HTMLElement;
    fireEvent.click(await within(log).findByRole("button", { name: /GET\s*\/api\/products\/1/ }));
    expect(openInsp).toHaveBeenCalledTimes(1);
    const aside = screen.getByRole("complementary", { name: "기록 상세" });
    expect(aside.parentElement?.className).not.toMatch(/vb-fold/);
    expect(within(aside).getByRole("region", { name: "GET /api/products/1 요청 / 응답" })).toBeInTheDocument();
    expect(within(log).queryByRole("region")).toBeNull();
  });

  it("'지금 보는 곳' 이름표와 방문 · 방문 대기 · 페이지 상한 · 경과 줄은 없고, 탐색 중엔 새로 찾은 경로를 '찾음'으로", () => {
    const crawl: WorkflowSnapshot = { ...flow, stage: "crawling", initial_completed: false, current_path: "/a" };
    useUrl.setState({ handle, job, verified: true, flow: crawl, flowVerified: true });
    render(
      <ShellContext.Provider value={shell("crawl")}>
        <WorkflowCrawlLive />
      </ShellContext.Provider>,
    );
    expect(screen.queryByText("지금 보는 곳")).toBeNull();
    for (const k of [/^방문 \d/, /^방문 대기/, /^페이지 상한/, /^경과/]) expect(screen.queryByText(k)).toBeNull();
    expect(screen.getByText("탐색 중", { selector: "h1 + span" })).toBeInTheDocument();
    // 처음 열면 비교할 앞 조회가 없어 가장 나중에 붙은 경로. 방문 중인 경로(current_path)가 아니다
    const now = () => document.getElementById("cNow");
    expect(now()).toHaveTextContent(/^DELETE \/api\/products\/1 찾음$/);
    expect(screen.queryByText(/탐색을 마쳤습니다/)).toBeNull();
    // 다음 조회에 새 경로가 생기면 그 경로로 바뀐다
    const users = ep("users", "GET", "/api/users/2", "attested_read");
    act(() => useUrl.setState({ flow: { ...crawl, endpoints: [...crawl.endpoints, users] } }));
    expect(now()).toHaveTextContent(/^GET \/api\/users\/2 찾음$/);
    // 새 경로가 없는 조회에서는 그대로 두고, 한 조회에 여럿 찾으면 마지막 것 + '외 N개'
    act(() => useUrl.setState({ flow: { ...crawl, endpoints: [...crawl.endpoints, users] } }));
    expect(now()).toHaveTextContent(/^GET \/api\/users\/2 찾음$/);
    const more = [ep("o1", "GET", "/api/orders", "attested_read"), ep("o2", "POST", "/api/orders", "possible")];
    act(() => useUrl.setState({ flow: { ...crawl, endpoints: [...crawl.endpoints, users, ...more] } }));
    expect(now()).toHaveTextContent(/^POST \/api\/orders 찾음 \(외 1개\)$/);
  });

  it("탐색이 끝나면 '탐색을 마쳤습니다', AI 자동 모드에서 진단 중이면 그것도 같이 적는다", () => {
    const auto = { ...job, input: { ...job.input, workflow_mode: "ai_auto_v1" as const } };
    const view = (f: WorkflowSnapshot) => {
      useUrl.setState({ handle, job: auto, verified: true, flow: f, flowVerified: true });
      return render(
        <ShellContext.Provider value={shell("crawl")}>
          <WorkflowCrawlLive />
        </ShellContext.Provider>,
      );
    };
    // 서버가 탐색 완료라고 한 경우(다 돌지 못한 끝은 아래 시험들)
    const done = { exploration_status: "COMPLETED" } as Partial<WorkflowSnapshot>;
    const { unmount } = view({ ...flow, ...done, mode: "ai_auto_v1", stage: "diagnosing", initial_completed: true });
    expect(document.getElementById("cNow")).toHaveTextContent(
      /^탐색을 마쳤습니다 \/ 지금은 진단 중 \(아래 기록에 진단 요청이 이어서 쌓입니다\)$/,
    );
    unmount();
    // 사용자 승인 모드의 범위 확인 대기는 '탐색을 마쳤습니다'만
    view({ ...flow, ...done, stage: "awaiting_selection", initial_completed: true });
    expect(document.getElementById("cNow")).toHaveTextContent(/^탐색을 마쳤습니다$/);
  });

  it("탐색 막대는 페이지 상한 대비 방문 수, 숫자 칸 보조 글은 서버 값 (시안 v24)", () => {
    useUrl.setState({
      handle,
      job,
      verified: true,
      flow: { ...flow, stage: "crawling", initial_completed: false, counts: { ...flow.counts, visited: 1 } },
      flowVerified: true,
    });
    const { rerender } = render(
      <ShellContext.Provider value={shell("crawl")}>
        <WorkflowCrawlLive />
      </ShellContext.Provider>,
    );
    // 방문 1 / 페이지 상한 4 → 25%
    const bar = screen.getByRole("progressbar", { name: /탐색 진행/ });
    expect(bar).toHaveAttribute("aria-valuenow", "25");
    // 숫자 칸 밑 설명 글(조회 / 데이터 변경 / 제외, '조회만')은 뺐다(사용자 12/14)
    expect(screen.queryByText(/^조회 1 \/ 데이터 변경 1 \/ 제외 1$/)).toBeNull();
    expect(document.getElementById("cSent")?.nextElementSibling).toBeNull();
    // 첫 탐색 단계가 끝나면 막대는 끝까지 채우되(사용자 11/18 — 상한 대비 25% 로 멈춘 것처럼 보이지 않게), 서버가 탐색
    // 완료라고 하지 않았으니 다 돈 것으로 적지 않는다(리뷰 #479): 글이 '완료 확인 안 됨'과 실제 방문 수를 말한다.
    // '첫 탐색 단계 끝남' 글은 위 '탐색을 마쳤습니다'와 겹쳐 적지 않는다
    useUrl.setState({ flow });
    rerender(
      <ShellContext.Provider value={shell("crawl")}>
        <WorkflowCrawlLive />
      </ShellContext.Provider>,
    );
    const ended = screen.getByRole("progressbar", { name: /탐색 진행/ });
    // 막대는 끝까지 채우되 값은 실제 방문 비율(#709 리뷰), 서버 상태가 없으면 '완료 확인 안 됨'을 화면 글로도
    expect(ended).toHaveAttribute("aria-valuenow", "25");
    expect((ended.querySelector("i") as HTMLElement).style.width).toBe("100%");
    expect(ended).toHaveAttribute("aria-valuetext", "탐색 끝 / 완료 확인 안 됨 / 방문 1 / 페이지 상한 4");
    // 색은 점검 진행 게이지와 같게 끝남 초록(사용자 11/19), 다 돌았는지 모른다는 건 위 탐색 줄이 말한다
    expect(ended.className).toMatch(/prog-ok/);
    // 상태가 없으면 위 탐색 줄 하나에 '끝까지 봤는지 확인 안 됨'까지 붙인다(사용자 11/19 — 아래 줄을 따로 두지 않음)
    expect(document.getElementById("cNow")).toHaveTextContent(
      /^탐색을 마쳤습니다 \/ 끝까지 봤는지는 확인되지 않았습니다/,
    );
    expect(screen.queryByText(/^탐색:/)).toBeNull();
    expect(screen.queryByText("첫 탐색 단계 끝남")).toBeNull();
  });

  it("서버가 탐색 완료(COMPLETED)라고 하면 막대를 끝까지 채우고, 겹치는 '탐색 상태' 글은 적지 않는다", () => {
    // 방문 9 / 페이지 상한 12 = 75% 지만 방문할 링크를 다 돌아 서버가 완료라고 했다
    useUrl.setState({
      handle,
      job,
      verified: true,
      flow: {
        ...flow,
        stage: "awaiting_selection",
        initial_completed: true,
        limits: { ...flow.limits, max_pages: 12 },
        counts: { ...flow.counts, visited: 9, queued: 0 },
        exploration_status: "COMPLETED",
        exploration_reason: "completed",
      } as WorkflowSnapshot,
      flowVerified: true,
    });
    render(
      <ShellContext.Provider value={shell("crawl")}>
        <WorkflowCrawlLive />
      </ShellContext.Provider>,
    );
    const bar = screen.getByRole("progressbar", { name: /탐색 진행/ });
    expect(bar).toHaveAttribute("aria-valuenow", "75");
    expect(bar).toHaveAttribute("aria-valuetext", "탐색 완료 / 방문 9 / 페이지 상한 12");
    expect(bar.querySelector("i")).toHaveStyle({ width: "100%" });
    expect(bar.className).toMatch(/prog-ok/); // 완료는 초록
    expect(document.getElementById("cNow")).toHaveTextContent(/^탐색을 마쳤습니다$/);
    expect(screen.queryByText(/^탐색:/)).toBeNull();
    expect(screen.queryByText("첫 탐색 단계 끝남")).toBeNull();
  });

  it.each([
    [
      "한도 소진 사유는 status 뒤에 보인다",
      { exploration_status: "PARTIAL", exploration_reason: "cap_exhausted" },
      "탐색을 마쳤습니다 / 일부 페이지는 탐색하지 못했습니다 (요청 상한 소진)",
    ],
    [
      "모델 오류 사유는 status 뒤에 보인다",
      { exploration_status: "PARTIAL", exploration_reason: "model_error" },
      "탐색을 마쳤습니다 / 일부 페이지는 탐색하지 못했습니다 (모델 오류)",
    ],
    [
      "status 와 모순되는 사유(PARTIAL 의 completed)는 화면에서 숨긴다",
      { exploration_status: "PARTIAL", exploration_reason: "completed" },
      "탐색을 마쳤습니다 / 일부 페이지는 탐색하지 못했습니다",
    ],
    [
      "표에 없는 Object 기본 속성 이름(constructor) 사유는 붙이지 않는다",
      { exploration_status: "PARTIAL", exploration_reason: "constructor" },
      "탐색을 마쳤습니다 / 일부 페이지는 탐색하지 못했습니다",
    ],
  ])("%s · 끝난 막대는 끝까지 채우고(점검 진행 게이지처럼 초록) 실제 방문 수 · 탐색 상태를 글로 보인다", (_n, over, text) => {
    // 방문 2 / 페이지 상한 8 = 25% — 서버는 PARTIAL 에서도 initial_completed 를 true 로 둔다
    useUrl.setState({
      handle,
      job,
      verified: true,
      flow: {
        ...flow,
        stage: "awaiting_selection",
        initial_completed: true,
        limits: { ...flow.limits, max_pages: 8 },
        counts: { ...flow.counts, visited: 2 },
        ...over,
      } as WorkflowSnapshot,
      flowVerified: true,
    });
    render(
      <ShellContext.Provider value={shell("crawl")}>
        <WorkflowCrawlLive />
      </ShellContext.Provider>,
    );
    // 방문 2 / 상한 8(25%)로 멈춘 것처럼 보이지 않게 끝까지 채운다(사용자 11/18). 색은 점검 진행 게이지와 같은 끝남
    // 초록(사용자 11/19), 다 돈 게 아니라는 건 aria 글 · 위 탐색 줄이 말한다(리뷰 #479)
    const bar = screen.getByRole("progressbar", { name: /탐색 진행/ });
    expect(bar).toHaveAttribute("aria-valuenow", "25"); // 값은 실제 방문 비율(#709 리뷰)
    expect((bar.querySelector("i") as HTMLElement).style.width).toBe("100%");
    expect(bar).toHaveAttribute("aria-valuetext", "탐색 끝 / 일부 완료 / 방문 2 / 페이지 상한 8");
    expect(bar.className).toMatch(/prog-ok/);
    expect(bar.className).not.toMatch(/prog-stop/);
    // 화면은 status 중심: 뜻을 더하는 사유만 뒤에 붙고, 겹치거나 모순되는 토큰은 빠진다(원본 영문 토큰 노출 금지)
    // 위 탐색 줄 한 줄로(사용자 11/19): 막대 아래 '탐색: …' 줄은 따로 없다
    expect(document.getElementById("cNow")?.textContent).toBe(text);
    expect(screen.queryByText(/^탐색:/)).toBeNull();
  });
});

// 끝난 점검은 보고서로 가니 거기서 뭘 승인 · 거부했는지 보여야 한다 — 취약점 목록 자리는 그대로, [승인 기록] 탭(사용자 11/26)
describe("보고서 승인 기록 탭 (끝난 점검 저장 승인 이력)", () => {
  const A = (n: number) => n.toString(16).padStart(32, "0");
  const row = (n: number, state: SavedApproval["state"]): SavedApproval => ({
    id: A(n),
    attempt_ref: A(n),
    method: "PUT",
    state,
    execution_state: state === "allowed" ? "completed" : "not_sent",
    created_at: `2026-11-11T01:00:0${n}Z`,
    expires_at: "2026-11-11T01:10:00Z",
  });
  function Tab() {
    const poll = useSavedApprovals("42", true);
    const [pick, setPick] = useState<{ row: SavedApproval; sent: E2RequestRow | undefined } | null>(null);
    if (!showApprovalTab(poll)) return <p>탭 없음</p>;
    return (
      <ShellContext.Provider value={shell("report")}>
        <ReportApprovals
          poll={poll}
          task="42"
          current={pick?.row.id ?? null}
          onPick={(row, sent) => setPick({ row, sent })}
        />
        <aside aria-label="승인 기록 상세">
          <ReportApprovalDetail pick={pick} task="42" />
        </aside>
      </ShellContext.Provider>
    );
  }

  it("넓은 한 줄 목록을 다 보이고(자르지 않음) 거르기 · 줄을 누르면 오른쪽 패널에 상세, 결정 버튼은 없다", async () => {
    vi.mocked(saved.readSavedApprovals).mockResolvedValue({
      run_ref: "run-1",
      approvals: [
        row(1, "allowed"),
        row(2, "denied"),
        row(3, "expired"),
        row(4, "allowed"),
        row(5, "denied"),
        row(6, "cancelled"),
        row(7, "allowed"),
      ],
    });
    vi.mocked(e2req.readE2Requests).mockResolvedValue({ rows: [], total: 0, next_cursor: null });
    render(<Tab />);
    const list = await screen.findByRole("list", { name: "승인 기록" });
    expect(list.className).toMatch(/sap-wide/);
    const rows = () => within(screen.getByRole("list", { name: "승인 기록" })).getAllByRole("button");
    expect(rows()).toHaveLength(7);
    expect(screen.queryByRole("button", { name: /더 보기/ })).toBeNull();
    expect(
      within(screen.getByRole("group", { name: "결과로 거르기" }))
        .getAllByRole("button")
        .map((b) => b.textContent),
    ).toEqual(["승인 3", "거부 2", "만료 1", "취소 1"]);
    // '만료'를 누르면 만료만, 취소는 따로(사용자 11/26)
    const chip = (name: string) =>
      within(screen.getByRole("group", { name: "결과로 거르기" })).getByRole("button", { name });
    fireEvent.click(chip("만료 1"));
    expect(rows()).toHaveLength(1);
    expect(rows()[0]).toHaveTextContent("만료");
    fireEvent.click(chip("취소 1"));
    expect(rows()).toHaveLength(1);
    expect(rows()[0]).toHaveTextContent("취소");
    fireEvent.click(chip("취소 1"));
    expect(rows()).toHaveLength(7);
    const side = screen.getByRole("complementary", { name: "승인 기록 상세" });
    expect(within(side).getByRole("heading", { name: "승인 기록을 고르세요" })).toBeInTheDocument();
    // 줄을 누르면 목록 안에서 펼치지 않고 오른쪽 패널에 그 줄의 상세(사용자 11/26)
    fireEvent.click(rows()[0]);
    expect(rows()[0]).toHaveAttribute("aria-current", "true");
    expect(rows()[0]).not.toHaveAttribute("aria-expanded");
    expect(within(screen.getByRole("list", { name: "승인 기록" })).queryByText("결정 시간")).toBeNull();
    expect(within(side).getByText("결정 시간")).toBeInTheDocument();
    // 머리 딱지와 '결과' 칸 둘 다 승인(사용자 12/15, 전엔 허용)
    expect(within(side).getAllByText("승인")).toHaveLength(2);
    fireEvent.click(rows()[1]);
    expect(rows()[0]).not.toHaveAttribute("aria-current");
    expect(within(side).getByText(/보내지 않은 요청이라 경로 \/ 응답 기록이 없어요/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "승인" })).toBeNull();
  });

  it("승인 요청이 없던 점검(빈 목록 · 404)은 탭을 두지 않고, 그 밖의 읽기 실패는 탭에 까닭을 적는다", async () => {
    vi.mocked(saved.readSavedApprovals).mockResolvedValue({ run_ref: "run-1", approvals: [] });
    const first = render(<Tab />);
    expect(await screen.findByText("탭 없음")).toBeInTheDocument();
    first.unmount();
    vi.mocked(saved.readSavedApprovals).mockRejectedValue(new ApiError(404, "HTTP 404"));
    const second = render(<Tab />);
    await waitFor(() => expect(vi.mocked(saved.readSavedApprovals)).toHaveBeenCalledTimes(2));
    expect(await screen.findByText("탭 없음")).toBeInTheDocument();
    second.unmount();
    vi.mocked(saved.readSavedApprovals).mockRejectedValue(new ApiError(503, "HTTP 503"));
    render(<Tab />);
    expect(await screen.findByText(/승인 기록을 읽지 못했어요 \(HTTP 503\)/)).toBeInTheDocument();
  });
});

describe("탐색 막대 색은 점검 진행 게이지와 같게 (#765 리뷰)", () => {
  const base = { ...flow, limits: { ...flow.limits, max_pages: 4 }, counts: { ...flow.counts, visited: 0 } };
  it.each([
    [
      "탐색 전 실패(NOT_RUN / initial_completed=false → failed)",
      { stage: "failed", initial_completed: false, exploration_status: "NOT_RUN" },
      "stop",
    ],
    ["탐색 전 중지(상태 없음)", { stage: "stopped", initial_completed: false }, "stop"],
    ["첫 탐색 뒤 실패(PARTIAL)", { stage: "failed", initial_completed: true, exploration_status: "PARTIAL" }, "stop"],
    ["탐색 중", { stage: "crawling", initial_completed: false, exploration_status: "RUNNING" }, "run"],
    ["일부만 돌고 끝남", { stage: "awaiting_selection", initial_completed: true, exploration_status: "PARTIAL" }, "ok"],
    ["다 돌고 끝남", { stage: "diagnosing", initial_completed: true, exploration_status: "COMPLETED" }, "ok"],
  ])("%s", (_n, over, tone) => {
    const bar = crawlBar({ ...base, ...over } as WorkflowSnapshot);
    expect(bar.tone).toBe(tone);
    // 끝난 막대(초록 · 회색)는 끝까지 채우고, 값(aria)은 실제 방문 비율
    if (tone !== "run") expect(bar.fill).toBe(100);
    expect(bar.pct).toBe(0);
  });
  it("탐색 전 실패의 aria 글은 탐색 안 함을 말한다", () => {
    const bar = crawlBar({
      ...base,
      stage: "failed",
      initial_completed: false,
      exploration_status: "NOT_RUN",
    } as WorkflowSnapshot);
    expect(bar.text).toBe("탐색 끝 / 안 함 / 방문 0 / 페이지 상한 4");
  });
});

describe("탐색이 다 돌지 못하고 끝난 줄 (사용자 11/19 한 줄로)", () => {
  it.each([
    ["중지", { exploration_status: "STOPPED", exploration_reason: "cancelled" }, "탐색이 중간에 멈췄습니다 (취소됨)"],
    [
      "탐색 안 함",
      { exploration_status: "NOT_RUN", exploration_reason: "browser_unavailable" },
      "탐색을 하지 않았습니다 (브라우저 사용 불가)",
    ],
  ])("%s 은 '탐색을 마쳤습니다'라고 적지 않는다", (_n, over, text) => {
    useUrl.setState({
      handle,
      job,
      verified: true,
      flow: { ...flow, stage: "awaiting_selection", initial_completed: true, ...over } as WorkflowSnapshot,
      flowVerified: true,
    });
    render(
      <ShellContext.Provider value={shell("crawl")}>
        <WorkflowCrawlLive />
      </ShellContext.Provider>,
    );
    expect(document.getElementById("cNow")?.textContent).toBe(text);
    expect(screen.queryByText(/탐색을 마쳤습니다/)).toBeNull();
    // 막대 색은 점검 진행 게이지의 멈춤과 같은 회색(사용자 11/19)
    const bar = screen.getByRole("progressbar", { name: /탐색 진행/ });
    expect(bar.className).toMatch(/prog-stop/);
    expect(bar.className).not.toMatch(/prog-ok/);
  });
});

describe("탐색 기록 상세 · 전송 결과 (요청 상세, 11/26)", () => {
  const A1 = "a".repeat(32);
  const A2 = "b".repeat(32);
  const detail = (attempt: string, over: Partial<E2RequestDetail> = {}): E2RequestDetail => ({
    call_ref: "call-1",
    attempt_id: attempt,
    kind: "request",
    index: 4,
    at: "2026-11-11T01:00:01Z",
    method: "GET",
    path_pattern: "/api/products/{id}",
    path_detail_state: "pattern_only",
    rule_ref: "rule-get",
    decision: "allowed",
    reason: "complete",
    reasonCode: "complete",
    status_code: 200,
    forward_attempted: true,
    request_written: true,
    response_received: true,
    response_complete: true,
    response_truncated: false,
    fields: {
      request_headers: { state: "not_stored", code: "not_stored" },
      request_body: { state: "not_stored", code: "not_stored" },
      response_headers: { state: "not_stored", code: "not_stored" },
      response_body: { state: "not_stored", code: "not_stored" },
    },
    ...over,
  });
  const mount = async (events: WorkflowSnapshot["events"]) => {
    // 탐색 기록은 진단 요청 기록(E② 저널)도 같이 읽는다 — 시험이 따로 정하지 않았으면 빈 기록
    if (!vi.mocked(e2req.readE2Requests).getMockImplementation())
      vi.mocked(e2req.readE2Requests).mockResolvedValue({ rows: [], total: 0, next_cursor: null });
    useUrl.setState({
      handle,
      job,
      verified: true,
      flow: {
        ...flow,
        endpoints: [
          {
            ...ep("read", "GET", "/api/products/1", "attested_read"),
            status: 200,
            // 서버가 메서드 · 경로 · 상태 코드로 만든 '경로의 마지막 관찰' 한 줄 — 이제 패널에 붙이지 않는다
            request: "GET /api/products/1 HTTP/1.1",
            response: "HTTP status 200",
          },
          ep("write", "PUT", "/api/users/2", "possible"),
        ],
        events,
      },
      flowVerified: true,
    });
    render(
      <ShellContext.Provider value={shell("crawl")}>
        <WorkflowCrawlLive />
      </ShellContext.Provider>,
    );
    // 흐름 기록(사건 이력) 첫 쪽을 받을 때까지
    await waitFor(() => expect(wfEvents.readWorkflowEvents).toHaveBeenCalled());
    await act(async () => {
      await Promise.allSettled(vi.mocked(wfEvents.readWorkflowEvents).mock.results.map((r) => r.value));
    });
    return {
      log: document.getElementById("cLog") as HTMLElement,
      aside: screen.getByRole("complementary", { name: "기록 상세" }),
    };
  };

  it("화면용 요청/응답 기록이 있으면 요청 / 응답 칸에 실제 원문(첫 줄, Host, 헤더, 본문)과 짧은 알림을 보인다(12/14)", async () => {
    vi.mocked(e2req.readE2RequestDetail).mockResolvedValue({
      ok: true,
      detail: detail(A1, {
        method: "POST",
        request_host: "target.test",
        request_target: "/api/products/1?debug=1",
        fields: {
          request_headers: {
            state: "stored",
            code: "stored",
            headers: [{ name: "Cookie", value: "sid=target-session" }],
            truncated: false,
          },
          request_body: { state: "withheld", code: "withheld", reason: "binary", size: 4 },
          response_headers: {
            state: "stored",
            code: "stored",
            headers: [{ name: "Content-Type", value: "application/json" }],
            truncated: true,
          },
          response_body: { state: "stored", code: "stored", text: '{"id":1}', size: 40000, truncated: true },
        },
      }),
    });
    const { log, aside } = await mount([
      {
        at: "2026-11-11T01:00:01Z",
        kind: "request",
        method: "GET",
        path: "/api/products/1",
        status: 200,
        call_ref: "call-1",
        attempt_id: A1,
      },
    ]);
    fireEvent.click(within(log).getByRole("button", { name: /GET\s*\/api\/products\/1/ }));
    const box = within(aside).getByRole("region", { name: "GET /api/products/1 요청 / 응답" });
    await within(box).findByText("허용");
    const req = document.getElementById(`e2-req-${A1}`) as HTMLElement;
    const res = document.getElementById(`e2-res-${A1}`) as HTMLElement;
    expect(req.textContent).toBe("POST /api/products/1?debug=1\nHost: target.test\nCookie: sid=target-session");
    expect(res.textContent).toBe('HTTP 200\nContent-Type: application/json\n\n{"id":1}');
    expect(within(box).getByText("본문 4바이트: 글이 아닌 본문이라 싣지 않았어요")).toBeInTheDocument();
    expect(within(box).getByText("헤더는 앞부분만 실었어요")).toBeInTheDocument();
    expect(within(box).getByText("본문은 앞부분만 실었어요(전체 40000바이트)")).toBeInTheDocument();
    expect(box).not.toHaveTextContent("원문 기록이 없어요");
  });

  it("응답 원문 기록만 없으면(도구에 주지 않은 응답) 요청은 원문, 응답은 기록 없음 이유를 보인다(12/14)", async () => {
    const ns = { state: "not_stored" as const, code: "not_stored" };
    vi.mocked(e2req.readE2RequestDetail).mockResolvedValue({
      ok: true,
      detail: detail(A1, {
        fields: {
          request_headers: { state: "stored", code: "stored", headers: [], truncated: false },
          request_body: { state: "stored", code: "stored", text: "", size: 0, truncated: false },
          response_headers: ns,
          response_body: ns,
        },
      }),
    });
    const { log, aside } = await mount([
      {
        at: "2026-11-11T01:00:01Z",
        kind: "request",
        method: "GET",
        path: "/api/products/1",
        status: 200,
        call_ref: "call-1",
        attempt_id: A1,
      },
    ]);
    fireEvent.click(within(log).getByRole("button", { name: /GET\s*\/api\/products\/1/ }));
    const box = within(aside).getByRole("region", { name: "GET /api/products/1 요청 / 응답" });
    await within(box).findByText("허용");
    // 요청 대상 기록이 없으면 경로 틀로 첫 줄을 채운다
    expect(document.getElementById(`e2-req-${A1}`)?.textContent).toBe("GET /api/products/{id}");
    expect(document.getElementById(`e2-res-${A1}`)).toBeNull();
    expect(within(box).getAllByText("이 요청은 원문 기록이 없어요")).toHaveLength(1);
  });

  it("모르는 칸 상태면 '모르는 상태' 글만 보이고 서버 코드는 보이지 않는다(12/14)", async () => {
    const odd = { state: "unknown" as const, code: "stored_later" };
    vi.mocked(e2req.readE2RequestDetail).mockResolvedValue({
      ok: true,
      detail: detail(A1, {
        fields: { request_headers: odd, request_body: odd, response_headers: odd, response_body: odd },
      }),
    });
    const { log, aside } = await mount([
      {
        at: "2026-11-11T01:00:01Z",
        kind: "request",
        method: "GET",
        path: "/api/products/1",
        status: 200,
        call_ref: "call-1",
        attempt_id: A1,
      },
    ]);
    fireEvent.click(within(log).getByRole("button", { name: /GET\s*\/api\/products\/1/ }));
    const box = within(aside).getByRole("region", { name: "GET /api/products/1 요청 / 응답" });
    await within(box).findByText("허용");
    expect(within(box).getAllByText("서버가 이 화면이 모르는 상태로 보냈어요")).toHaveLength(2);
    expect(box).not.toHaveTextContent("stored_later");
  });

  it("보낸 요청 줄을 누르면 그 줄의 전송 결과(전송 통제 / 응답)와 헤더 / 본문 칸(저장 안 된 이유)이 나오고, 마지막 관찰 한 줄은 없다", async () => {
    vi.mocked(e2req.readE2RequestDetail).mockResolvedValue({ ok: true, detail: detail(A1) });
    const { log, aside } = await mount([
      {
        at: "2026-11-11T01:00:01Z",
        kind: "request",
        method: "GET",
        path: "/api/products/1",
        status: 200,
        call_ref: "call-1",
        attempt_id: A1,
      },
      { at: "2026-11-11T01:00:02Z", kind: "request", method: "PUT", path: "/api/users/2" },
      { at: "2026-11-11T01:00:03Z", kind: "exploration_observed", method: "GET", path: "/about", status: 200 },
    ]);
    const getRow = within(log).getByRole("button", { name: /GET\s*\/api\/products\/1/ });
    fireEvent.click(getRow);
    expect(getRow).toHaveAttribute("aria-current", "true");
    const box = within(aside).getByRole("region", { name: "GET /api/products/1 요청 / 응답" });
    expect(within(box).getByText("html_link")).toBeInTheDocument();
    expect(await within(box).findByText("허용")).toBeInTheDocument();
    // 보내고 응답을 받은 요청은 '사유 응답 받음' 줄이 없다 — 응답 줄의 코드가 그 결과(사용자 12/15)
    expect(within(box).queryByText("응답 받음")).toBeNull();
    // 전송 결과 칸은 전송 통제 / 응답 두 줄뿐('결정' → '전송 통제', 사용자 12/15): 보냄, 받은 응답, 경로 틀, 규칙, 요청 종류,
    // 기록 번호와 사유 코드는 두지 않는다(사용자 12/14). 그 밑 요청 / 응답 헤더 / 본문 칸은 남긴다(사용자 12/14)
    const result = within(box).getByRole("heading", { name: "전송 결과" }).parentElement as HTMLElement;
    expect([...result.querySelectorAll("dt")].map((dt) => dt.textContent)).toEqual(["전송 통제", "응답"]);
    for (const gone of [
      "보냄",
      "받은 응답",
      "다 받음",
      "경로 표시",
      "규칙",
      "요청 종류",
      "전송 기록 #",
      "/api/products/{id}",
    ])
      expect(result).not.toHaveTextContent(gone);
    // 헤더 / 본문 칸은 이유 글만, 그 위 '헤더 / 본문 저장 안 함' 줄은 없다(사용자 12/14)
    expect(box).not.toHaveTextContent("저장 안 함");
    expect(within(box).getAllByText("이 요청은 원문 기록이 없어요")).toHaveLength(2);
    // 이유 코드는 보이지 않는다(사용자 12/14)
    expect(box).not.toHaveTextContent("not_stored");
    expect(box).not.toHaveTextContent("HTTP/1.1");
    expect(box).not.toHaveTextContent("HTTP status 200");
    expect(vi.mocked(e2req.readE2RequestDetail).mock.calls[0].slice(0, 3)).toEqual(["42", "call-1", A1]);
    // 식별자 없는 요청 줄: 보내지 않았거나 예전 점검 — 전송 기록을 열지 않는다
    fireEvent.click(within(log).getByRole("button", { name: /PUT\s*\/api\/users\/2/ }));
    const put = within(aside).getByRole("region", { name: "PUT /api/users/2 요청 / 응답" });
    expect(within(put).getByText(/요청 식별자가 없는 줄이에요/)).toBeInTheDocument();
    // 탐색 단계 줄: 탐색 경계 통과 · 원문 기록 없음
    fireEvent.click(within(log).getByRole("button", { name: /GET\s*\/about/ }));
    const about = within(aside).getByRole("region", { name: "GET /about 요청 / 응답" });
    expect(within(about).getByText(/탐색 단계 요청이에요/)).toBeInTheDocument();
    expect(vi.mocked(e2req.readE2RequestDetail)).toHaveBeenCalledTimes(1);
  });

  it("경로 상태 칸이 없는 이전 서버 응답도 전송 결과를 보인다(계약 §4.1)", async () => {
    vi.mocked(e2req.readE2RequestDetail).mockResolvedValue({
      ok: true,
      detail: { ...detail(A1), path_detail_state: null },
    });
    const { log, aside } = await mount([
      {
        at: "2026-11-11T01:00:01Z",
        kind: "request",
        method: "GET",
        path: "/api/products/1",
        status: 200,
        call_ref: "call-1",
        attempt_id: A1,
      },
    ]);
    fireEvent.click(within(log).getByRole("button", { name: /GET/ }));
    expect(await within(aside).findByText("허용")).toBeInTheDocument();
    expect(within(aside).queryByText("경로 표시")).toBeNull();
  });

  it("같은 경로를 여러 번 보냈으면 줄마다 그 줄의 시도로 연다 — 나중 403 을 앞 200 줄에 붙이지 않는다(리뷰 #473)", async () => {
    vi.mocked(e2req.readE2RequestDetail).mockImplementation(async (_t, _c, attempt) => ({
      ok: true,
      detail:
        attempt === A1
          ? detail(A1)
          : detail(A2, { decision: "denied", reason: "policy_denied", reasonCode: "policy_denied", status_code: 403 }),
    }));
    const { log, aside } = await mount([
      {
        at: "2026-11-11T01:00:01Z",
        kind: "request",
        method: "GET",
        path: "/api/products/1",
        status: 200,
        call_ref: "call-1",
        attempt_id: A1,
      },
      {
        at: "2026-11-11T01:00:05Z",
        kind: "request",
        method: "GET",
        path: "/api/products/1",
        status: 403,
        call_ref: "call-1",
        attempt_id: A2,
      },
    ]);
    // 최근 기록이 맨 위(사용자 12/02): 첫 줄 = 나중에 보낸 403, 둘째 줄 = 앞서 보낸 200
    const [later, earlier] = within(log).getAllByRole("button", { name: /GET/ });
    fireEvent.click(earlier);
    expect(await within(aside).findByText("허용")).toBeInTheDocument();
    expect(within(aside).queryByText("거부")).toBeNull();
    fireEvent.click(later);
    expect(await within(aside).findByText("거부")).toBeInTheDocument();
    // 막은 요청은 사유를 그대로 보인다
    expect(within(aside).getByText(/정책 밖/)).toBeInTheDocument();
    expect(within(aside).getByText("사유")).toBeInTheDocument();
    expect(within(aside).queryByText("허용")).toBeNull();
  });

  it.each([
    ["journal_invalid", /전송 기록 검증 실패/],
    ["not_found", /이 회차 전송 기록에 이 요청이 없어요/],
  ] as const)("전송 기록을 못 열면(%s) 내용을 지어내지 않고 까닭만 적는다", async (why, text) => {
    vi.mocked(e2req.readE2RequestDetail).mockResolvedValue({ ok: false, why });
    const { log, aside } = await mount([
      {
        at: "2026-11-11T01:00:01Z",
        kind: "request",
        method: "GET",
        path: "/api/products/1",
        status: 200,
        call_ref: "call-1",
        attempt_id: A1,
      },
    ]);
    fireEvent.click(within(log).getByRole("button", { name: /GET/ }));
    expect(await within(aside).findByText(text)).toBeInTheDocument();
    expect(within(aside).queryByText("허용")).toBeNull();
  });

  it("탐색 기록 한 목록(사용자 12/02): 흐름 기록과 진단 요청 기록을 같이 싣는다 — 전환 버튼 없음, 쪽을 끝까지 이어 읽고, 흐름 기록에 있는 시도는 한 번만, 최근 것이 위, 줄을 누르면 그 시도의 상세", async () => {
    const r = (index: number, attempt: string): E2RequestRow => ({
      at: `2026-11-11T01:00:0${index}Z`,
      kind: index === 1 ? "auth_prep" : "request",
      method: index === 1 ? "POST" : "GET",
      path: index === 1 ? "/login" : `/api/items/${index}00`,
      status: 200,
      call_ref: `call-${index}`,
      attempt_id: attempt,
      index,
      path_detail_state: "exact",
    });
    const A = (n: number) => String(n).repeat(32);
    vi.mocked(e2req.readE2Requests).mockImplementation(async (_t, cursor) =>
      cursor === null
        ? {
            rows: [
              r(1, A(1)),
              { ...r(2, A(2)), kind: "login_contrast", path: "/{too_long}", path_detail_state: "unavailable" },
              { ...r(3, A(3)), path: "/{protected}", path_detail_state: "unavailable" },
              { ...r(4, A(4)), path: "/api/items/{id}", path_detail_state: "pattern_only" },
            ],
            total: 5,
            next_cursor: 4,
          }
        : { rows: [r(5, A(5))], total: 5, next_cursor: null },
    );
    vi.mocked(e2req.readE2RequestDetail).mockResolvedValue({
      ok: true,
      detail: {
        ...detail(A(4)),
        call_ref: "call-4",
        index: 4,
        path_pattern: "/api/items/{id}",
        path_detail_state: "pattern_only",
      },
    });
    // 흐름 기록(최근 줄): 탐색 방문 하나 + 진단 요청 하나(저널의 5번과 같은 시도)
    const { log, aside } = await mount([
      { at: "2026-11-11T01:00:00Z", kind: "page_visited", method: "GET", path: "/a", status: 200 },
      {
        at: "2026-11-11T01:00:05Z",
        kind: "request",
        method: "GET",
        path: "/api/items/500",
        status: 200,
        call_ref: "call-5",
        attempt_id: A(5),
      },
    ]);
    // 전환 버튼([최근 기록 | 진단 요청 전체])은 없다
    expect(screen.queryByRole("radiogroup", { name: "기록 보기" })).toBeNull();
    expect(screen.queryByText(/진단 요청 전체/)).toBeNull();
    // 저널을 끝까지 이어 읽는다(더 보기 없음)
    await within(log).findByText("로그인");
    expect(vi.mocked(e2req.readE2Requests).mock.calls.map((c) => c[1])).toEqual([null, 4]);
    expect(screen.queryByRole("button", { name: "더 보기" })).toBeNull();
    // 한 목록에 최근 것이 위: 5번(흐름 기록 줄 — 저널의 같은 시도는 겹쳐 싣지 않음) → 4 → 3 → 2 → 1 → 탐색 방문
    const rows = within(log).getAllByRole("button");
    expect(rows).toHaveLength(6);
    expect(rows.map((b) => /\d\d:\d\d:\d\d/.exec(b.textContent ?? "")?.[0]?.slice(-2))).toEqual([
      "05",
      "04",
      "03",
      "02",
      "01",
      "00",
    ]);
    expect(within(log).getAllByText("/api/items/500")).toHaveLength(1);
    // 진단 요청 줄: 기록 칸은 요청 종류. 원문이 없는 경로는 지어내지 않고 까닭만, 이전 기록 틀은 그대로(#963 계약)
    expect(within(log).getByText("대조 요청")).toBeInTheDocument();
    // 종류 이름은 쉬운 말(사용자 12/15) — '프로그램 …', '확정 단계', '모델 진단 요청'은 없다
    expect(log).not.toHaveTextContent(/프로그램|확정 단계|모델 진단 요청/);
    expect(within(log).getByText("경로가 너무 김(원문 미기록)")).toHaveAttribute(
      "title",
      "경로가 너무 길어 원문을 남기지 않았어요",
    );
    expect(within(log).getByText("경로 표시 안 함(보호 값 포함)")).toBeInTheDocument();
    expect(within(log).getByText("/login").closest("[title]")).toHaveAttribute("title", "실제 요청 경로 원문");
    // 진단 요청 줄을 누르면 그 시도의 상세
    fireEvent.click(rows[1]);
    expect(within(aside).getByText(/^진단 요청 \//)).toBeInTheDocument();
    expect(await within(aside).findByText("허용")).toBeInTheDocument();
    expect(vi.mocked(e2req.readE2RequestDetail).mock.calls[0].slice(0, 3)).toEqual(["42", "call-4", A(4)]);
    expect(rows[1]).toHaveAttribute("aria-current", "true");
  });

  // #1126(사용자 12/04): 보던 탐색 기록이 한꺼번에 사라졌다 — 흐름 상태의 events 는 최근 32줄 미리보기이고 응답 크기
  // 상한(48KiB) 때 0줄까지 줄어든다. 탐색 기록은 그 미리보기가 아니라 서버 사건 원장(사건 이력 API)을 읽는다.
  const at = (n: number) => new Date(Date.UTC(2026, 10, 11, 1, 0, 0) + n * 1000).toISOString();
  const visitN = (n: number) => ({
    at: at(n),
    kind: "exploration_observed",
    method: "GET",
    path: `/p${n}`,
    status: 200,
  });
  const serveFixed = (ledger: FakeLedger) =>
    vi.mocked(wfEvents.readWorkflowEvents).mockImplementation(async (j, q) => serveLedger(j, ledger, q));

  it("탐색 기록: 미리보기가 줄거나(최근 32줄) 크기 상한으로 다 덜어져도 서버 원장 줄은 다 보이고, 다시 열어도 같다(#1126)", async () => {
    const ledger: FakeLedger = { entries: ledgerEntries([visitN(1), visitN(2)]) };
    serveFixed(ledger);
    const { log } = await mount([visitN(1), visitN(2)]);
    await waitFor(() => expect(within(log).getAllByRole("button")).toHaveLength(2));
    // 서버 원장에 새 사건이 쌓였고, 흐름 상태의 미리보기는 크기 상한으로 다 덜어졌다(detail_truncated)
    ledger.entries = ledgerEntries([visitN(1), visitN(2), visitN(3)]);
    const st = useUrl.getState().flow as WorkflowSnapshot;
    act(() =>
      useUrl.setState({ flow: { ...st, revision: st.revision + 1, log_seq: 3, events: [], detail_truncated: true } }),
    );
    await waitFor(() => expect(within(log).getAllByRole("button")).toHaveLength(3));
    expect(
      within(log)
        .getAllByRole("button")
        .map((b) => b.textContent),
    ).toEqual([expect.stringContaining("/p3"), expect.stringContaining("/p2"), expect.stringContaining("/p1")]);
    expect(screen.queryByText("아직 기록이 없습니다.")).toBeNull();
    expect(screen.queryByText(/이 화면이 받아 둔 기록/)).toBeNull();
    // 다시 열어도(새로고침 · 다른 브라우저) 같은 줄을 서버에서 읽는다 — 화면이 쥐고 있던 줄이 아니다
    cleanup();
    const again = await mount([]);
    await waitFor(() => expect(within(again.log).getAllByRole("button")).toHaveLength(3));
  });

  it("같은 시각 · 경로의 두 사건은 두 줄이고, 고른 줄만 고른 줄로 보인다(원장 순번으로 가린다)", async () => {
    const same = { at: at(1), kind: "exploration_observed", method: "GET", path: "/same", status: 200 };
    const { log } = await mount([same, same]);
    const rows = await within(log).findAllByRole("button", { name: /\/same/ });
    expect(rows).toHaveLength(2);
    fireEvent.click(rows[1]);
    expect(rows[1]).toHaveAttribute("aria-current", "true");
    expect(rows[0]).not.toHaveAttribute("aria-current");
  });

  it("새 점검의 job이 먼저 바뀌어도 앞 점검의 탐색 줄을 새 점검 기록에 붙이지 않는다", async () => {
    const previous = { ...visitN(1), path: "/previous" };
    const current = { ...visitN(2), path: "/current" };
    const nextID = "next-job";
    const ledgers: Record<string, FakeLedger> = {
      [job.id]: { entries: ledgerEntries([previous]) },
      [nextID]: { entries: ledgerEntries([current]) },
    };
    vi.mocked(wfEvents.readWorkflowEvents).mockImplementation(async (j, q) =>
      ledgers[j.id] ? serveLedger(j, ledgers[j.id], q) : null,
    );
    const { log } = await mount([previous]);
    await waitFor(() => expect(within(log).getByText("/previous")).toBeInTheDocument());
    const staleFlow = useUrl.getState().flow as WorkflowSnapshot;
    // 새 회차를 수락하면 job만 먼저 바뀌고 앞 회차 flow는 첫 재조회까지 남는다.
    act(() => useUrl.setState({ job: { ...job, id: nextID } }));
    expect(within(log).queryByText("/previous")).toBeNull();
    // 새 점검의 원장은 새 점검 것만 읽는다(남아 있는 앞 flow로 읽지 않음)
    await waitFor(() => expect(within(log).getByText("/current")).toBeInTheDocument());
    expect(within(log).queryByText("/previous")).toBeNull();
    act(() => useUrl.setState({ flow: { ...staleFlow, job_id: nextID, events: [current] } }));
    await waitFor(() => expect(within(log).getByText("/current")).toBeInTheDocument());
    expect(within(log).queryByText("/previous")).toBeNull();
  });

  it("탐색 기록: 읽기 실패는 '기록 없음'으로 보이지 않고 다시 읽을 수 있다", async () => {
    serveFixed({ entries: [] });
    vi.mocked(wfEvents.readWorkflowEvents).mockRejectedValueOnce(new ApiError(503, "workflow_unavailable"));
    await mount([]);
    expect(await screen.findByText("탐색 기록을 읽지 못했습니다.")).toBeInTheDocument();
    expect(screen.queryByText("아직 기록이 없습니다.")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "다시 읽기" }));
    expect(await screen.findByText("아직 기록이 없습니다.")).toBeInTheDocument();
    expect(screen.queryByText("탐색 기록을 읽지 못했습니다.")).toBeNull();
  });

  // 130줄을 두 번 그려 여러 시험이 같이 돌아 바쁠 때 5초를 넘긴 적이 있다(12/15) — 시간 상한을 넉넉히 두고, 기다리는 동안
  // 줄 수는 역할 검색(줄마다 접근성 이름을 셈) 대신 버튼 수로 센다
  it("탐색 기록: 오래된 줄은 '이전 기록 더 보기'로 서버에서 이어 읽는다(몇 줄 중 몇 줄인지 보인다)", async () => {
    serveFixed({ entries: ledgerEntries(Array.from({ length: 130 }, (_, i) => visitN(i + 1))) });
    const { log } = await mount([]);
    const rows = () => log.querySelectorAll("button");
    await waitFor(() => expect(rows()).toHaveLength(100), { timeout: 5000 });
    expect(screen.getByText("탐색 기록 100 / 전체 130줄")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "이전 기록 더 보기" }));
    await waitFor(() => expect(rows()).toHaveLength(130), { timeout: 5000 });
    expect(rows()[129]).toHaveTextContent("/p1");
    expect(screen.queryByRole("button", { name: "이전 기록 더 보기" })).toBeNull();
  }, 20000);

  it("탐색 기록: 원장 전 점검(부분 이력) · 빈 순번(불완전 이력)은 서버에 없는 줄이라고 따로 알린다", async () => {
    serveFixed({ entries: ledgerEntries([visitN(1)], { stage: null }), state: "partial", reason: "legacy_run" });
    await mount([]);
    expect(await screen.findByText(/탐색 기록을 따로 남기기 전에 시작해서/)).toBeInTheDocument();
    cleanup();
    serveFixed({ entries: ledgerEntries([visitN(1), visitN(3)]), state: "incomplete", reason: "ledger_gap" });
    await mount([]);
    expect(await screen.findByText(/빠진 순번이 있어요/)).toBeInTheDocument();
    expect(screen.queryByText("탐색 기록을 읽지 못했습니다.")).toBeNull();
  });

  it("탐색 기록: 전송 기록이 아직 없으면(404) 흐름 기록만 보이고 따로 적지 않는다, 그 밖의 실패는 진단 요청 기록이 빠졌다고 알리고 다시 읽게 한다", async () => {
    const visit = [{ at: "2026-11-11T01:00:00Z", kind: "page_visited", method: "GET", path: "/a", status: 200 }];
    vi.mocked(e2req.readE2Requests).mockRejectedValue(new ApiError(404, "HTTP 404"));
    const first = await mount(visit);
    await waitFor(() => expect(vi.mocked(e2req.readE2Requests)).toHaveBeenCalled());
    expect(within(first.log).getAllByRole("button")).toHaveLength(1);
    expect(screen.queryByText(/진단 요청 기록은 빠져 있어요/)).toBeNull();
    cleanup();
    vi.mocked(e2req.readE2Requests).mockRejectedValue(new ApiError(503, "HTTP 503"));
    const second = await mount(visit);
    expect(await screen.findByText(/진단 요청 기록은 빠져 있어요 — 전송 기록을 읽지 못했어요/)).toBeInTheDocument();
    // 흐름 기록은 그대로 보인다
    expect(within(second.log).getAllByRole("button")).toHaveLength(1);
    vi.mocked(e2req.readE2Requests).mockResolvedValue({ rows: [], total: 0, next_cursor: null });
    fireEvent.click(screen.getByRole("button", { name: "다시 읽기" }));
    await waitFor(() => expect(screen.queryByText(/진단 요청 기록은 빠져 있어요/)).toBeNull());
  });

  it("탐색 기록: 한 번 읽은 뒤의 다시 읽기가 실패하면 앞 줄은 남기고 새 기록을 못 읽었다고 알린다 — 다시 읽으면 복구(#1093 리뷰 P2)", async () => {
    const visit = [{ at: "2026-11-11T01:00:00Z", kind: "page_visited", method: "GET", path: "/a", status: 200 }];
    const reqRow = (index: number): E2RequestRow => ({
      at: `2026-11-11T01:00:0${index}Z`,
      kind: "request",
      method: "GET",
      path: `/api/items/${index}00`,
      status: 200,
      call_ref: `call-${index}`,
      attempt_id: String(index).repeat(32),
      index,
      path_detail_state: "exact",
    });
    const row = reqRow(5);
    vi.mocked(e2req.readE2Requests).mockResolvedValue({ rows: [row], total: 1, next_cursor: null });
    const { log } = await mount(visit);
    await waitFor(() => expect(within(log).getAllByRole("button")).toHaveLength(2));
    expect(screen.queryByRole("button", { name: "다시 읽기" })).toBeNull();
    // 점검 중 주기 조회가 실패(503) — 화면을 다시 볼 때의 즉시 조회로 당긴다
    vi.mocked(e2req.readE2Requests).mockRejectedValue(new ApiError(503, "HTTP 503"));
    act(() => {
      document.dispatchEvent(new Event("visibilitychange"));
    });
    expect(
      await screen.findByText(/새 진단 요청 기록을 읽지 못했어요.*마지막으로 읽은 것까지.*전송 기록을 읽지 못했어요/),
    ).toBeInTheDocument();
    // 앞에서 읽은 줄은 그대로
    expect(within(log).getAllByRole("button")).toHaveLength(2);
    const next = reqRow(9);
    vi.mocked(e2req.readE2Requests).mockResolvedValue({ rows: [row, next], total: 2, next_cursor: null });
    fireEvent.click(screen.getByRole("button", { name: "다시 읽기" }));
    await waitFor(() => expect(within(log).getAllByRole("button")).toHaveLength(3));
    expect(screen.queryByText(/새 진단 요청 기록을 읽지 못했어요/)).toBeNull();
    expect(screen.queryByRole("button", { name: "다시 읽기" })).toBeNull();
  });
});

describe("시안 짜임 (자산 탐색 · 범위 확인 기록 · 묶음)", () => {
  it("탐색 기록 종류는 글로 바꾸고 모르는 종류는 코드 그대로", () => {
    expect(eventText("crawl_started")).toBe("탐색 시작");
    expect(eventText("page_failed")).toBe("관찰 실패");
    // 관찰 하나만 건너뛰거나 시계 어긋남을 표시한 기록도 코드가 아니라 글로 보인다
    expect(eventText("exploration_observed_time_ahead")).toBe("관찰함 / 시계 어긋남");
    expect(eventText("exploration_observed_skipped_time_missing")).toBe("시간 없는 기록이라 목록에 안 올림");
    expect(eventText("exploration_observed_skipped_not_forwarded")).toBe("보내지 않은 요청이라 목록에 안 올림");
    expect(eventText("exploration_observed_skipped_shape_invalid")).toBe("형식이 틀린 기록이라 목록에 안 올림");
    expect(eventText("awaiting_selection")).toBe("탐색 완료 / 범위 확인 대기");
    expect(eventText("constructor")).toBe("constructor");
    expect(eventText("new_server_kind")).toBe("new_server_kind");
  });

  it("묶음 규칙: 관리자 · 결제를 먼저 보고, {변수}는 따로 표시한다", () => {
    expect(group(ep("a", "GET", "/admin/users", "attested_read"))).toBe("관리자");
    expect(group(ep("b", "POST", "/api/checkout", "possible"))).toBe("결제");
    expect(group(ep("c", "GET", "/api/orders/{id}", "attested_read"))).toBe("주문");
    // 묶음 이름은 한 낱말: '공개 페이지/API' 처럼 둘을 '/' 로 붙이지 않는다(사용자 12/14). 규칙에 안 걸리면 'API'
    expect(GROUPS.filter((g) => g.includes("/"))).toEqual([]);
    expect(group(ep("d", "GET", "/api/v1/status", "attested_read"))).toBe("API");
    // 화면이 불러오는 스크립트 파일은 'JS 파일'(예전 '정적 자원' → '스크립트', 사용자 12/14)
    expect(group({ ...ep("e", "GET", "/static/js/main.js", "attested_read"), kind: "script" })).toBe("JS 파일");
    render(<Pth p="/api/orders/{id}/items" />);
    expect(screen.getByText("{id}").tagName).toBe("I");
  });

  it("자산 탐색: 기록 · 출처 칸, 맨 끝 결과 칸, 경로 없는 줄은 처음 · 끝만(사용자 11/25), 범례 · 숫자 칸은 시안 글", async () => {
    useUrl.setState({
      handle,
      job,
      verified: true,
      flow: {
        ...flow,
        // 서버가 원문 · 본문 키를 줘도 표엔 칸이 없다(아래 d · e 줄)
        endpoints: flow.endpoints.map((e) => {
          if (e.id === "write")
            return {
              ...e,
              from: "/app.js",
              source: "api_recon_static",
              discovery_confidence: "inferred",
              body_keys: ["username", "email", "password=secret-value"],
            };
          if (e.id === "read")
            return {
              ...e,
              status: 200,
              request: "GET /api/products/1 HTTP/1.1\nHost: shop.test\nCookie: session=[REDACTED]",
              response: "HTTP/1.1 200 OK\nConnection: keep-alive\n\n{}",
            };
          return e;
        }),
        events: [
          { at: "2026-11-11T00:59:59Z", kind: "created" },
          { at: "2026-11-11T01:00:00Z", kind: "crawl_started" },
          { at: "2026-11-11T01:00:01Z", kind: "visit_started", method: "GET", path: "/a" },
          { at: "2026-11-11T01:00:02Z", kind: "page_failed", method: "GET", path: "/b" },
          { at: "2026-11-11T01:00:03Z", kind: "exploration_observed", method: "GET", path: "/c", status: 403 },
          {
            at: "2026-11-11T01:00:04Z",
            kind: "exploration_observed",
            method: "GET",
            path: "/api/products/1",
            status: 200,
          },
          { at: "2026-11-11T01:00:05Z", kind: "exploration_observed", method: "PUT", path: "/api/users/2" },
          { at: "2026-11-11T01:00:06Z", kind: "deep_worker_started" },
          { at: "2026-11-11T01:00:07Z", kind: "deep_worker_finished" },
          { at: "2026-11-11T01:00:08Z", kind: "completed" },
        ],
      },
      flowVerified: true,
    });
    render(
      <ShellContext.Provider value={shell("crawl")}>
        <WorkflowCrawlLive />
      </ShellContext.Provider>,
    );
    const log = document.getElementById("cLog") as HTMLElement;
    // 경로 없는 줄은 처음(점검 시작)과 끝(점검 완료)만 — 탐색 시작, 진단 시작/끝은 숨긴다
    expect(await within(log).findByText("점검 시작")).toBeInTheDocument();
    expect(within(log).getByText("점검 완료")).toBeInTheDocument();
    expect(within(log).queryByText("탐색 시작")).toBeNull();
    expect(within(log).queryByText(/^진단 (시작|끝)$/)).toBeNull();
    // 같은 경로의 서버 값(출처 칸)을 줄마다, 결과는 맨 끝(사용자 11/25). 요청 · 응답 원문 · 근거 · 찾은 곳 ·
    // 데이터 변경 칸은 없다(서버 원문이 한 줄뿐 · 값 없음 · 모두 '/' · 범위 확인 딱지와 같은 분류)
    expect(log.firstElementChild).toHaveTextContent(/^시간메서드경로기록출처결과$/);
    // 최근 기록이 맨 위(사용자 12/02 — 탐색 중 방금 찾은 줄이 위에 보이게): 서버가 준 순서(a → e)의 거꾸로 그린다.
    // 끝 줄(점검 완료)이 시작 줄(점검 시작)보다 위다
    expect(
      within(log).getByText("점검 완료").compareDocumentPosition(within(log).getByText("점검 시작")) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    const [e, d, c, b, a] = within(log).getAllByRole("button");
    // 출처는 메서드 · 경로가 같은 발견한 API 의 값(없으면 —), 결과는 맨 끝
    expect(a).toHaveTextContent(/^\S+GET\/a방문 시작——$/);
    expect(b).toHaveTextContent(/\/b관찰 실패—실패$/);
    expect(c).toHaveTextContent(/\/c관찰함—403$/);
    // 발견한 API 에 있는 경로: 출처, 원문 칸은 없다
    expect(d).toHaveTextContent(/\/api\/products\/1관찰함html_link200$/);
    expect(d).not.toHaveTextContent(/HTTP\/1\.1|Cookie/);
    // 추정한 경로에도 딱지는 없고, 본문 칸도 없다(사용자 11/25)
    expect(e).toHaveTextContent(/\/api\/users\/2관찰함api_recon_static—$/);
    expect(e).not.toHaveTextContent(/secret-value/);
    // 숫자 칸 상자는 이름과 수만(사용자 12/14 — '발견한 API' 는 'API', 밑 설명 글 없음)
    expect(document.getElementById("cFound")?.parentElement).toHaveTextContent(/^API3$/);
    // '승인 후 전송'은 데이터 변경과 같은 수라 칸이 없고, 막은 요청은 전송 통제가 막은 요청 수
    expect(document.getElementById("cAp")).toBeNull();
    expect(screen.queryByText(/^승인 후 전송/)).toBeNull();
    expect(document.getElementById("cSkip")?.parentElement).toHaveTextContent(/^막은 요청0$/);
    // 위 줄에 '알려진 링크'(방문 + 방문 대기)는 없다
    expect(screen.queryByText(/알려진 링크/)).toBeNull();
    expect(document.getElementById("cKnown")).toBeNull();
    // 탐색 완료 · 확인 대기 (시안 cState)
    expect(screen.getByText("탐색 완료 / 확인 대기")).toBeInTheDocument();
  });

  it("점검 취소: 시안처럼 보통 버튼, 확인 상자가 열리면 초점은 취소 버튼으로, 계속 점검이면 처음 버튼으로", () => {
    useUrl.setState({ handle, job, verified: true, flow, flowVerified: true });
    render(
      <ShellContext.Provider value={shell("crawl")}>
        <WorkflowCrawlLive />
      </ShellContext.Provider>,
    );
    const open = screen.getByRole("button", { name: "점검 취소" });
    expect(screen.queryByRole("button", { name: /^(일시정지|다시 시작)$/ })).toBeNull();
    expect(open.querySelector("svg")).toBeNull();
    fireEvent.click(open);
    const box = screen.getByRole("alertdialog");
    expect(box).toHaveTextContent("점검을 취소할까요? 취소하면 다시 시작할 수 없습니다.");
    expect(box).toHaveTextContent("응답을 받지 못한 요청은 전송 불명으로 기록합니다");
    // 범위 확인 대기에는 일시정지가 없어 이어 하기 안내를 붙이지 않는다
    expect(box).not.toHaveTextContent("일시정지");
    expect(within(box).getByRole("button", { name: "점검 취소" })).toHaveFocus();
    fireEvent.click(within(box).getByRole("button", { name: "계속 점검" }));
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(open).toHaveFocus();
  });

  it("범위 확인: 점검에 넣은 경로의 알약만 체크로 표시하고, 빼면 체크가 사라진다", () => {
    useUrl.setState({ handle, job, verified: true, flow, flowVerified: true });
    render(
      <ShellContext.Provider value={shell("scope")}>
        <WorkflowScopeLive />
      </ShellContext.Provider>,
    );
    const found = screen.getByRole("region", { name: /^발견한 API/ });
    const marked = () => within(found).queryAllByRole("button", { name: /점검에 포함/ });
    // 읽기 1 포함, 쓰기 1 은 아직 안 고름, 삭제 1 은 고를 수 없음 → 체크 1
    expect(marked()).toHaveLength(1);
    fireEvent.click(marked()[0]);
    const insp = screen.getByRole("complementary", { name: "경로 상세" });
    fireEvent.click(within(insp).getByRole("checkbox", { name: "GET /api/products/1 점검에 포함" }));
    expect(marked()).toHaveLength(0);
    expect(within(insp).getByText("제외")).toBeInTheDocument();
    // 하나도 안 고르면 시작할 수 없다
    for (const b of screen.getAllByRole("button", { name: /선택한 범위로 점검 시작/ })) expect(b).toBeDisabled();
  });
});

describe("대시보드", () => {
  it("승인 대기 요청은 요약 칸 · 점검 상세로 알리고, 상세에 보낼 요청과 승인 · 거부를 보인다", async () => {
    useUrl.setState({ handle, job, verified: true, flow: { ...flow, stage: "diagnosing" }, flowVerified: true });
    vi.mocked(api.fetchRequestApprovals).mockResolvedValue({
      run: {
        run_ref: `run-${job.id}`,
        phase: "running",
        outcome: "",
        stop_requested: false,
        context_cancelled: false,
        drain_complete: false,
        closure_failed: false,
      },
      approvals: [
        {
          id: "ap-1",
          task_id: 42,
          run_ref: `run-${job.id}`,
          intent_id: 1,
          call_ref: "call-1",
          attempt_id: "attempt-1",
          policy_revision: "rev-1",
          account_ref: "a",
          session_ref: "s",
          request_sha256: "d".repeat(64),
          method: "PUT",
          target_origin: "https://target.example",
          path: "/api/users/2",
          // 서버(approvalPreview, 2026-11-27 가림 걷기)가 내는 모양 그대로: 질의 · 본문 칸 전부
          input_preview: {
            "body.role": '"customer"',
            "body.password": '"seeded-pass-77"',
          },
          body_bytes: 19,
          created_at: "2026-11-11T01:02:03Z",
          expires_at: "2099-01-01T00:00:00Z",
          state: "pending",
          consumed: false,
          execution_state: "not_sent",
          live: true,
          can_decide: true,
        },
      ],
    });
    useUrlRuns.setState({
      owner: catalog.ownerContext,
      page: {
        snapshot: "c".repeat(64),
        limit: 25,
        more: false,
        runs: [
          {
            id: job.id,
            revision: job.revision,
            state: job.state,
            phase: job.phase,
            task_id: job.task_id,
            started: true,
            drain_complete: false,
            result_ready: false,
            report_available: false,
            approval_status: "not_revalidated",
            action_required: true,
          },
        ],
      },
    });
    render(
      <ShellContext.Provider value={shell("dashboard")}>
        <UrlDashboardLive />
      </ShellContext.Provider>,
    );
    // 시안처럼 따로 안내 묶음을 두지 않는다: 요약 칸의 결정 대기 · 점검 줄 딱지 · 상세로 알린다 (시안 strip · inspFor)
    const decide = within(await screen.findByRole("region", { name: "요약" })).getByText("결정 대기")
      .parentElement as HTMLElement;
    await waitFor(() => expect(decide).toHaveTextContent(/^결정 대기1승인 1$/));
    expect(screen.queryByRole("region", { name: "결정 대기" })).toBeNull();
    // 고르기 전 상세는 승인 대기 요청 (보내기 전에 사람이 정해야 함)
    const detail = screen.getByRole("complementary", { name: "선택한 항목 상세" });
    expect(within(detail).getByText("PUT /api/users/2")).toBeInTheDocument();
    expect(within(detail).getByText("쓰기 메서드")).toBeInTheDocument();
    // 보낼 요청: 대상(scheme 포함)과 서버 미리보기 칸 전부(가리지 않음)
    expect(within(detail).getByText(/대상: https:\/\/target\.example/)).toBeInTheDocument();
    expect(within(detail).getByText(/body\.role: "customer"/)).toBeInTheDocument();
    expect(within(detail).getByText(/body\.password: "seeded-pass-77"/)).toBeInTheDocument();
    expect(within(detail).queryByRole("note")).toBeNull();
    // 승인 정보: 크기 · 만료(연장 안 함) · attempt · 상태
    expect(within(detail).getByText("19 bytes")).toBeInTheDocument();
    expect(within(detail).getByText(/일시정지로 연장하지 않음$/)).toBeInTheDocument();
    expect(within(detail).getByText("attempt-1")).toBeInTheDocument();
    expect(within(detail).getByRole("button", { name: "이 요청 승인" })).toBeInTheDocument();
    expect(within(detail).getByRole("button", { name: "거부" })).toBeInTheDocument();
    act(() =>
      useUrl.setState({
        handle: {
          kind: "recovered",
          ownerContext: catalog.ownerContext,
          input: job.input,
          id: job.id,
          revision: job.revision,
          sourceDigest: job.source_digest,
          bindingLocked: true,
        },
      }),
    );
    // 다시 연 점검도 고르기 전 상세가 승인 대기 요청이다(예전엔 점검 정보로 돌아가 '승인 요청 보기'를 눌러야 했다)
    const recoveredDetail = screen.getByRole("complementary", { name: "선택한 항목 상세" });
    // 다시 연(복구) 점검 안내 문장은 두지 않는다(사용자 11/17). 진행 목록에서 다시 연 점검도 승인할 수 있다
    // (사용자 2026-11-22, 1차 리허설 F16 — 서버가 실행 결속·주체를 다시 본다)
    expect(within(recoveredDetail).queryByText(/다시 연 점검/)).toBeNull();
    expect(within(recoveredDetail).getByRole("button", { name: "이 요청 승인" })).toBeEnabled();
    act(() => useUrl.setState({ handle }));
    const createdDetail = screen.getByRole("complementary", { name: "선택한 항목 상세" });
    expect(within(createdDetail).getByRole("button", { name: "이 요청 승인" })).toBeEnabled();
  });
});

it("목록에서 다시 연 회차도 범위 선택 실행 버튼을 쓸 수 있다(사용자 2026-11-22, F16)", () => {
  const recovered = {
    kind: "recovered" as const,
    ownerContext: catalog.ownerContext,
    input: job.input,
    id: job.id,
    revision: job.revision,
    sourceDigest: job.source_digest,
    bindingLocked: true as const,
  };
  useUrl.setState({
    handle: recovered,
    job,
    verified: true,
    flow: { ...flow, stage: "diagnosing" },
    flowVerified: true,
  });
  useUrl.setState({ flow: { ...flow, stage: "awaiting_selection" } });
  render(
    <ShellContext.Provider value={shell("scope")}>
      <WorkflowScopeLive />
    </ShellContext.Provider>,
  );
  // 고른 경로가 있으면(시험 픽스처의 기본 선택) 켜진다. 다시 연 점검이라는 이유로 잠그지 않는다
  for (const button of screen.getAllByRole("button", { name: /선택한 범위로 점검 시작/ })) {
    expect(button).toBeEnabled();
  }
  // '목록에서 다시 연 점검은 조회 전용' 문장은 어느 화면에도 두지 않는다 (사용자 11/17)
  expect(document.body).not.toHaveTextContent(/다시 연 점검/);
});

describe("점검 진행", () => {
  it("단계 게이지는 단계마다 실제 값으로만 채운다 (전체 % 없음)", () => {
    // 게이지가 있어야 하는 경우만 (없으면 실패)
    const seg = (f: WorkflowSnapshot, ready = false) => {
      const g = gaugeSegments(f, ready);
      if (!g) throw new Error("게이지 없음");
      return g.map((x) => `${x.label}|${x.tone}|${x.pct}|${x.sub}`);
    };
    // 자산 탐색 중: 방문 1 / 페이지 상한 4 = 25%, 뒤 단계는 아직
    // 단계는 점검 흐름대로 자산 탐색 → 진단 → 재현 검증 → 결과(사용자 12/15)
    expect(seg({ ...flow, stage: "crawling", initial_completed: false })).toEqual([
      "자산 탐색|run|25|방문 1/4",
      "진단|wait|0|",
      "재현 검증|wait|0|",
      "결과|wait|0|",
    ]);
    // 범위 확인 대기: 진단 칸의 작은 글, 사람을 기다리는 단계는 빗금(hold)
    expect(seg({ ...flow, stage: "awaiting_selection" }).slice(0, 2)).toEqual([
      "자산 탐색|done|100|탐색 완료",
      "진단|hold|0|범위 선택 대기",
    ]);
    // 진단: 계획 완료 / 계획
    const plan = [
      { id: 1, state: "done", title: "a" },
      { id: 2, state: "running", title: "b" },
    ];
    expect(seg({ ...flow, stage: "diagnosing", plan, deep_runs: 1 })[1]).toBe("진단|run|50|계획 1/2");
    // 계획이 없으면 마감 / 시작
    expect(seg({ ...flow, stage: "diagnosing", deep_runs: 4, deep_closed: 1 })[1]).toBe("진단|run|25|1/4 마감");
    // AI 자동 모드의 범위 선택도 진단 칸의 작은 글
    expect(seg({ ...flow, mode: "ai_auto_v1", stage: "awaiting_selection" })[1]).toBe("진단|hold|0|AI 범위 선택");
    // 끝났지만 결과 저장 미확인이면 진단 칸이 빗금
    expect(seg({ ...flow, stage: "completed" })[1]).toBe("진단|hold|100|결과 저장 확인 중");
    // 결과가 저장되면 재현 검증 차례: 후보 상태를 아직 못 읽었으면 숫자 없이 기다림
    expect(seg({ ...flow, stage: "completed" }, true).slice(1)).toEqual([
      "진단|done|100|결과 저장",
      "재현 검증|hold|0|보고서에서 후보 고르기",
      "결과|wait|0|",
    ]);
    // 진단 중 멈췄고 결과 저장을 아직 확인하지 않았으면 그 자리에서 멈춘 모양
    expect(seg({ ...flow, mode: "ai_auto_v1", stage: "stopped", deep_runs: 2, deep_closed: 1 }).slice(1, 4)).toEqual([
      "진단|stop|50|중지됨",
      "재현 검증|wait|0|",
      "결과|wait|0|",
    ]);
    // 중지했어도 결과를 저장했으면 재현 검증 차례(사용자 12/15 — 중지한 점검도 재현 검증, 받을지는 서버가 정함)
    expect(
      seg({ ...flow, mode: "ai_auto_v1", stage: "stopped", deep_runs: 2, deep_closed: 1 }, true).slice(1, 4),
    ).toEqual(["진단|done|100|중지 / 결과 저장", "재현 검증|hold|0|보고서에서 후보 고르기", "결과|wait|0|"]);
    // 진단을 시작하기 전(탐색 중)에 멈췄거나 실패면 결과가 있어도 재현 검증으로 넘어가지 않는다
    const early = { ...flow, stage: "stopped", initial_completed: false, deep_runs: 0 } as WorkflowSnapshot;
    expect(seg(early, true).map((x) => x.split("|")[1])).toEqual(["stop", "wait", "wait", "wait"]);
    // 첫 탐색만 마치고 진단 Worker 를 하나도 시작하지 않은 중지도 재현 검증으로 넘어가지 않는다 — initial_completed 는 탐색
    // 완료라 진단 시작이 아니다(Codex 리뷰 P1: 후보 0건이면 '끝'으로 보일 수 있었다)
    const explored = { ...flow, stage: "stopped", initial_completed: true, deep_runs: 0 } as WorkflowSnapshot;
    expect(seg(explored, true).map((x) => x.split("|")[1])).toEqual(["done", "stop", "wait", "wait"]);
    expect(stoppedReviewable(explored, true)).toBe(false);
    expect(stoppedReviewable({ ...flow, stage: "stopped", deep_runs: 1 }, true)).toBe(true);
    expect(stoppedReviewable({ ...flow, stage: "stopped", deep_runs: 1 }, false)).toBe(false);
    expect(seg({ ...flow, stage: "failed", deep_runs: 2, deep_closed: 1 }, true)[1]).toBe("진단|stop|50|실패");
    // 서버가 계획을 상한(20개)만큼 꽉 채워 주면 앞부분만 받은 것일 수 있어 계획 수 대신 진단 마감 수로
    const twenty = Array.from({ length: 20 }, (_, i) => ({ id: i + 1, state: "done", title: `계획 ${i + 1}` }));
    expect(seg({ ...flow, stage: "diagnosing", plan: twenty, deep_runs: 4, deep_closed: 1 })[1]).toBe(
      "진단|run|25|1/4 마감",
    );
    // 상태를 모르면 게이지를 두지 않는다
    expect(gaugeSegments({ ...flow, stage: "unknown" }, false)).toBeNull();
  });

  it("진단 중 머리에 [일시정지]가 종료 옆에 있고, 흐름이 일시정지면 [다시 시작] · '일시정지됨' (11/24 사용자 결정)", () => {
    useUrl.setState({ handle, job, verified: true, flow: { ...flow, stage: "diagnosing" }, flowVerified: true });
    const a = render(
      <ShellContext.Provider value={shell("live")}>
        <UrlLiveLive />
      </ShellContext.Provider>,
    );
    expect(screen.getByRole("button", { name: "일시정지" })).toBeEnabled();
    expect(screen.getByRole("button", { name: "종료" })).toBeInTheDocument();
    a.unmount();
    useUrl.setState({ flow: { ...flow, stage: "diagnosing", paused: true } });
    render(
      <ShellContext.Provider value={shell("live")}>
        <UrlLiveLive />
      </ShellContext.Provider>,
    );
    expect(screen.getByRole("button", { name: "다시 시작" })).toHaveAttribute("aria-pressed", "true");
    expect(screen.getAllByText("일시정지됨").length).toBeGreaterThan(0);
  });

  it("계획 목록이 상한(20개)만큼 꽉 차 오면 상태 카드 계획 칸은 'N+ · 목록 일부만 받음' (전체 완료율로 쓰지 않음)", () => {
    const twenty = Array.from({ length: 20 }, (_, i) => ({ id: i + 1, state: "done", title: `계획 ${i + 1}` }));
    useUrl.setState({
      handle,
      job,
      verified: true,
      flow: { ...flow, stage: "diagnosing", plan: twenty, deep_runs: 3, deep_closed: 1 },
      flowVerified: true,
    });
    render(
      <ShellContext.Provider value={shell("live")}>
        <UrlLiveLive />
      </ShellContext.Provider>,
    );
    const stats = document.getElementById("lMeta") as HTMLElement;
    expect(within(stats).getByText("계획").parentElement).toHaveTextContent(/^계획20\+목록 일부만 받음$/);
    expect(document.getElementById("lGauge")).toHaveAttribute("aria-label", "점검 단계 진행: 단계 2/4 진단 / 1/3 마감");
  });

  // 승인 요청이 계속 쌓여 대기 요청이 묻혔다(사용자 11/25): 가운데엔 대기만, 처리된 요청은 [처리된 요청 n]으로 오른쪽 패널에
  it("승인 요청: 가운데는 대기만, [처리된 요청 n]은 오른쪽 패널에 목록(최근 순) · [← 진행 요약]으로 돌아온다", async () => {
    const row = (id: number, state: "pending" | "allowed" | "denied", at: string) => ({
      id: `ap-${id}`,
      task_id: 42,
      run_ref: `run-${job.id}`,
      intent_id: id,
      call_ref: `call-${id}`,
      attempt_id: `attempt-${id}`,
      policy_revision: "rev-1",
      account_ref: "a",
      session_ref: "s",
      request_sha256: "d".repeat(64),
      method: "POST",
      target_origin: "https://target.example",
      path: `/api/items/${id}`,
      input_preview: {},
      body_bytes: 19,
      created_at: at,
      expires_at: "2099-01-01T00:00:00Z",
      state,
      consumed: state === "allowed",
      execution_state: state === "allowed" ? ("completed" as const) : ("not_sent" as const),
      live: state === "pending",
      can_decide: state === "pending",
    });
    vi.mocked(api.fetchRequestApprovals).mockResolvedValue({
      run: {
        run_ref: `run-${job.id}`,
        phase: "running",
        outcome: "",
        stop_requested: false,
        context_cancelled: false,
        drain_complete: false,
        closure_failed: false,
      },
      approvals: [
        row(1, "allowed", "2026-11-11T01:00:01Z"),
        row(2, "denied", "2026-11-11T01:00:02Z"),
        row(3, "pending", "2026-11-11T01:00:03Z"),
      ],
    });
    vi.mocked(cands.fetchLiveCandidates).mockResolvedValue(
      cands.parseLiveCandidates({ task_id: "42", items: [], returned: 0, candidate_total: 0, truncated: false }, "42"),
    );
    useUrl.setState({ handle, job, verified: true, flow: { ...flow, stage: "diagnosing" }, flowVerified: true });
    render(
      <ShellContext.Provider value={shell("live")}>
        <UrlLiveLive />
      </ShellContext.Provider>,
    );
    const queue = await screen.findByRole("region", { name: "승인 요청" });
    expect(within(queue).getByText("대기 1")).toBeInTheDocument();
    // 가운데 목록엔 대기 요청 한 줄만(처음부터 펼쳐져 있다, 사용자 11/25)
    expect(within(queue).getAllByRole("button", { expanded: true })).toHaveLength(1);
    expect(within(queue).getByText("/api/items/3")).toBeInTheDocument();
    expect(within(queue).queryByText("/api/items/1")).toBeNull();
    const doneBtn = within(queue).getByRole("button", { name: "요청 완료 2" });
    expect(doneBtn).toHaveAttribute("aria-pressed", "false");
    fireEvent.click(doneBtn);
    const side = screen.getByRole("complementary", { name: "승인 요청 완료" });
    // 점검 중 패널엔 제목 '요청 완료 n'이 없다(사용자 12/15)
    expect(within(side).queryByRole("heading", { level: 2 })).toBeNull();
    expect(doneBtn).toHaveAttribute("aria-pressed", "true");
    // 최근 것부터: 거부(01:00:02) → 허용(01:00:01). 줄을 펼쳐도 승인 · 거부 버튼은 없다
    const rows = within(within(side).getByRole("list", { name: "요청 완료" })).getAllByRole("button");
    expect(rows.map((r) => r.textContent?.match(/\/api\/items\/\d/)?.[0])).toEqual(["/api/items/2", "/api/items/1"]);
    expect(rows[0]).toHaveTextContent("거부");
    expect(rows[1]).toHaveTextContent("승인");
    // 거부는 빨강 · 허용은 초록 딱지로 갈린다(사용자 11/25)
    expect(within(rows[0]).getByText("거부").className).toMatch(/deny/);
    expect(within(rows[1]).getByText("승인").className).toMatch(/\bin\b|_in_/);
    // 결과로 거르기: 승인 / 거부는 늘, 만료 / 취소는 있을 때만. 누르면 그것만, 다시 누르면 전체
    const fil = within(side).getByRole("group", { name: "결과로 거르기" });
    expect(
      within(fil)
        .getAllByRole("button")
        .map((b) => b.textContent),
    ).toEqual(["승인 1", "거부 1"]);
    fireEvent.click(within(fil).getByRole("button", { name: "거부 1" }));
    const only = () =>
      within(within(side).getByRole("list", { name: "요청 완료" }))
        .getAllByRole("button")
        .map((r) => r.textContent?.match(/\/api\/items\/\d/)?.[0]);
    expect(only()).toEqual(["/api/items/2"]);
    fireEvent.click(within(fil).getByRole("button", { name: "거부 1" }));
    expect(only()).toEqual(["/api/items/2", "/api/items/1"]);
    // 거르기로 줄이 다시 그려졌으니 다시 찾는다
    const allowedRow = within(within(side).getByRole("list", { name: "요청 완료" })).getByRole("button", {
      name: /\/api\/items\/1/,
    });
    fireEvent.click(allowedRow);
    expect(allowedRow).toHaveAttribute("aria-expanded", "true");
    expect(within(side).queryByRole("button", { name: "승인" })).toBeNull();
    // [← 진행 요약]으로 돌아온다
    fireEvent.click(within(side).getByRole("button", { name: "진행 요약으로 돌아가기" }));
    expect(screen.getByRole("complementary", { name: "진행 요약" })).toBeInTheDocument();
    expect(doneBtn).toHaveAttribute("aria-pressed", "false");
  });

  // 점검이 끝나면 뭘 승인 · 거부했는지 못 봤다(사용자 11/26): 끝난 점검은 저장 승인 이력(계약 saved-request-approvals)으로
  it("끝난 점검: 저장 승인 이력을 읽어 머리에 허용 · 거부 · 만료 수, [승인 기록 n]으로 오른쪽 목록, 보낸 요청엔 경로, 결정 버튼 없음", async () => {
    const A = (n: number) => String(n).repeat(32);
    const row = (n: number, state: SavedApproval["state"], exec: SavedApproval["execution_state"], at: string) => ({
      id: A(n),
      attempt_ref: A(n),
      method: "POST" as const,
      state,
      execution_state: exec,
      created_at: at,
      expires_at: "2026-11-11T01:10:00Z",
      ...(state === "allowed" || state === "denied" ? { decided_at: at } : {}),
    });
    vi.mocked(saved.readSavedApprovals).mockResolvedValue({
      run_ref: `run-${job.id}`,
      approvals: [
        row(1, "allowed", "completed", "2026-11-11T01:00:01Z"),
        row(2, "denied", "not_sent", "2026-11-11T01:00:02Z"),
        row(3, "expired", "not_sent", "2026-11-11T01:00:03Z"),
      ],
    });
    // 보낸 요청(승인 ID = 시도 ID)은 요청 전체 기록에서 경로 틀을 잇는다
    vi.mocked(e2req.readE2Requests).mockResolvedValue({
      rows: [
        {
          at: "2026-11-11T01:00:04Z",
          kind: "request",
          method: "POST",
          path: "/api/items/{id}",
          status: 201,
          call_ref: "call-1",
          attempt_id: A(1),
          index: 7,
          path_detail_state: "pattern_only",
        },
      ],
      total: 1,
      next_cursor: null,
    });
    vi.mocked(e2req.readE2RequestDetail).mockResolvedValue({ ok: false, why: "not_found" });
    const done = {
      ...job,
      state: "completed" as const,
      phase: "report" as const,
      drain_complete: true,
      result_ready: true,
    };
    useUrl.setState({ handle, job: done, verified: true, flow: { ...flow, stage: "completed" }, flowVerified: true });
    render(
      <ShellContext.Provider value={shell("live")}>
        <UrlLiveLive />
      </ShellContext.Provider>,
    );
    const queue = await screen.findByRole("region", { name: "승인 요청" });
    expect(within(queue).getByText("승인 1 / 거부 1 / 만료 1")).toBeInTheDocument();
    expect(within(queue).queryByText(/대기/)).toBeNull();
    // 끝난 회차는 실시간 승인 API 를 부르지 않는다(계약: 저장 이력 경로만)
    expect(vi.mocked(api.fetchRequestApprovals)).not.toHaveBeenCalled();
    expect(vi.mocked(saved.readSavedApprovals).mock.calls[0][0]).toBe("42");
    fireEvent.click(within(queue).getByRole("button", { name: "승인 기록 3" }));
    const side = screen.getByRole("complementary", { name: "승인 요청 완료" });
    expect(within(side).getByRole("heading", { level: 2, name: "승인 기록 3" })).toBeInTheDocument();
    const list = within(side).getByRole("list", { name: "승인 기록" });
    await within(list).findByText("/api/items/{id}");
    const rows = within(list).getAllByRole("button");
    // 최근 것부터: 만료 → 거부 → 허용. 보낸 허용 요청만 경로가 있다
    expect(rows.map((r) => r.querySelector("[class*='tag']")?.textContent)).toEqual(["만료", "거부", "승인"]);
    expect(rows[2]).toHaveTextContent("/api/items/{id}");
    expect(rows[2]).toHaveTextContent("보냄 / 결과 기록됨");
    expect(rows[1]).toHaveTextContent("경로 기록 없음");
    expect(rows[1]).toHaveTextContent("보내지 않음");
    // 거르기: 있는 결과만
    expect(
      within(within(side).getByRole("group", { name: "결과로 거르기" }))
        .getAllByRole("button")
        .map((b) => b.textContent),
    ).toEqual(["승인 1", "거부 1", "만료 1"]);
    fireEvent.click(rows[1]);
    expect(rows[1]).toHaveAttribute("aria-expanded", "true");
    expect(within(side).getByText(/보내지 않은 요청이라 경로 \/ 응답 기록이 없어요/)).toBeInTheDocument();
    expect(within(side).queryByRole("button", { name: "승인" })).toBeNull();
  });

  it("가운데는 상태 카드 · 확인 필요 · 발견 후보(활동 기록 없음), 전송 통제와 탐색 현황은 오른쪽 진행 요약에", async () => {
    vi.mocked(api.fetchRequestApprovals).mockResolvedValue({
      run: {
        run_ref: `run-${job.id}`,
        phase: "running",
        outcome: "",
        stop_requested: false,
        context_cancelled: false,
        drain_complete: false,
        closure_failed: false,
      },
      approvals: [1, 2].map((id) => ({
        id: `ap-${id}`,
        task_id: 42,
        run_ref: `run-${job.id}`,
        intent_id: id,
        call_ref: `call-${id}`,
        attempt_id: `attempt-${id}`,
        policy_revision: "rev-1",
        account_ref: "a",
        session_ref: "s",
        request_sha256: "d".repeat(64),
        method: "PUT",
        target_origin: "https://target.example",
        path: `/api/users/${id}`,
        input_preview: {},
        body_bytes: 19,
        created_at: "2026-11-11T01:02:03Z",
        expires_at: "2099-01-01T00:00:00Z",
        state: "pending" as const,
        consumed: false,
        execution_state: "not_sent" as const,
        live: true,
        can_decide: true,
      })),
    });
    // 점검 중 발견 후보 (제품 후보 조회 #694): 후보 ID 내림차순, 추정 등급이 없으면 칸이 없다
    vi.mocked(cands.fetchLiveCandidates).mockResolvedValue(
      cands.parseLiveCandidates(
        {
          task_id: "42",
          items: [
            {
              candidate_id: "12",
              state: "manual_review_required",
              observed_at: "2026-11-11T01:00:09.5Z",
              suggested_severity: "high",
            },
            { candidate_id: "11", state: "manual_review_required", observed_at: "2026-11-11T01:00:05Z" },
            {
              candidate_id: "9",
              state: "manual_review_required",
              observed_at: "2026-11-11T01:00:01Z",
              suggested_severity: "info",
            },
          ],
          returned: 3,
          candidate_total: 3,
          truncated: false,
        },
        "42",
      ),
    );
    const f: WorkflowSnapshot = {
      ...flow,
      stage: "diagnosing",
      deep_runs: 3,
      deep_closed: 1,
      // 고른 경로: 읽기(응답 200) · 쓰기(틀 경로, 승인 대기 요청 /api/users/2 와 맞음)
      endpoints: flow.endpoints.map((e) => {
        if (e.id === "read") return { ...e, selected: true, status: 200 };
        if (e.id === "write") return { ...e, path: "/api/users/{id}", selected: true };
        return e;
      }),
      plan: [
        { id: 1, state: "done", title: "공개 경로 탐색" },
        { id: 2, state: "running", title: "고른 경로 심화 점검" },
      ],
      // 서버처럼 최신 순(id 내림차순)으로 와도, 가짜 백엔드처럼 오래된 순으로 와도 화면은 id 로 최신 순
      activity: [
        { id: 1, at: "2026-11-11T01:00:00Z", worker: "planner", kind: "plan", summary: "Planner 계획 활동 기록" },
        {
          id: 3,
          at: "2026-11-11T01:00:09Z",
          worker: "work#1",
          kind: "approval",
          summary: "PUT /api/users/2 승인 대기",
        },
        {
          id: 2,
          at: "2026-11-11T01:00:05Z",
          worker: "work#1",
          kind: "tool",
          summary: "Bash 도구 활동 기록 (원문 비공개)",
        },
        {
          id: 4,
          at: "2026-11-11T01:00:12Z",
          worker: "planner",
          kind: "new_kind",
          summary: "엔진 활동 기록 (원문 비공개)",
        },
      ],
    };
    useUrl.setState({ handle, job, verified: true, flow: f, flowVerified: true });
    render(
      <ShellContext.Provider value={shell("live")}>
        <UrlLiveLive />
      </ShellContext.Provider>,
    );
    // 맨 위 단계 게이지: 자산 탐색 끝, 진단 계획 1/2(단계는 자산 탐색 → 진단 → 재현 검증 → 결과, 사용자 12/15)
    const gauge = document.getElementById("lGauge") as HTMLElement;
    expect(gauge).toHaveAttribute("aria-label", "점검 단계 진행: 단계 2/4 진단 / 계획 1/2");
    // 모양(사용자 11/18 '지금 단계 크게 + 작은 점'): 단계 점 넷(끝남 · 지금 · 아직 둘) · '단계 2/4' · 지금 단계 글 · 막대 하나
    const dots = [...gauge.querySelectorAll("li")];
    expect(dots.map((d) => d.getAttribute("title"))).toEqual([
      "자산 탐색 / 탐색 완료",
      "진단 / 계획 1/2",
      "재현 검증",
      "결과",
    ]);
    expect(dots.map((d) => /done/.test(d.className))).toEqual([true, false, false, false]);
    expect(dots[1].className).toMatch(/run/);
    expect(gauge).toHaveTextContent(/^단계 2\/4진단 중 \/ 계획 1\/2$/);
    expect((gauge.querySelector("i") as HTMLElement).style.width).toBe("50%");
    // 상태 카드 한 장: 지금(진행 중 계획 제목) · 계획 완료 수 · 진단 마감 수
    const card = screen.getByRole("region", { name: "지금 상태" });
    expect(within(card).getByText("지금")).toBeInTheDocument();
    expect(document.getElementById("lTask")).toHaveTextContent(/^고른 경로 심화 점검$/);
    // 숫자 칸: 계획 · 진단 · 발견 후보 · 확인 필요(승인 대기가 있으면 주황)
    const stats = document.getElementById("lMeta") as HTMLElement;
    expect(card).toContainElement(stats);
    const stat = (k: string) => within(stats).getByText(k).parentElement as HTMLElement;
    expect(stat("계획")).toHaveTextContent(/^계획1\/2완료$/);
    expect(stat("진단")).toHaveTextContent(/^진단1\/3마감$/);
    await waitFor(() => expect(stat("발견한 취약점")).toHaveTextContent(/^발견한 취약점3심각 \/ 높음 1$/));
    await waitFor(() => expect(stat("확인 필요")).toHaveTextContent(/^확인 필요2승인 대기$/));
    expect(stat("확인 필요").className).toMatch(/warn/);
    // 계획 단계 목록 · '계획 보기/접기'는 없다(완료 수만 숫자 칸에, 사용자 11/17)
    expect(document.getElementById("lPlan")).toBeNull();
    expect(within(card).queryByRole("button", { name: /계획 (보기|접기)/ })).toBeNull();
    // 승인 요청 줄 = 메서드 · 경로 · 계획 제목 · 상태 · 받은 시각(사용자 11/24). 대기 요청은 처음부터 펼쳐 미리보기 · 승인/거부가
    // 바로 보이고, 여러 개여도 먼저 온 하나만 그 자리에(사용자 11/25) — 남은 수는 머리 '대기 n'. 줄을 누르면 접힌다
    const decide = await screen.findByRole("region", { name: "승인 요청" });
    // 머리엔 대기 수만(처리된 요청이 없으면 [요청 완료] 버튼도 없다, 사용자 11/25)
    expect(within(decide).getByText("대기 2")).toBeInTheDocument();
    expect(within(decide).queryByRole("button", { name: /요청 완료/ })).toBeNull();
    // 받은 시각이 같아 먼저 온(목록 앞) /api/users/1 하나만 보인다
    expect(within(decide).getByText("/api/users/1")).toBeInTheDocument();
    expect(within(decide).queryByText("/api/users/2")).toBeNull();
    // 줄의 계획 제목은 그 요청의 계획(intent 1 = 공개 경로 탐색)
    expect(within(decide).getByText("공개 경로 탐색")).toBeInTheDocument();
    expect(within(decide).getAllByText("승인 대기")).toHaveLength(1);
    expect(within(decide).getAllByRole("button", { name: "승인" })).toHaveLength(1);
    expect(within(decide).getAllByRole("button", { name: "거부" })).toHaveLength(1);
    const row = within(decide).getByRole("button", { name: /\/api\/users\/1/ });
    expect(row).toHaveAttribute("aria-expanded", "true");
    fireEvent.click(row);
    expect(row).toHaveAttribute("aria-expanded", "false");
    expect(within(decide).queryByRole("button", { name: "승인" })).toBeNull();
    fireEvent.click(row);
    expect(within(decide).getAllByRole("button", { name: "승인" })).toHaveLength(1);
    // '확인 필요' 글은 숫자 칸 이름 한 군데
    expect(screen.getAllByText("확인 필요")).toHaveLength(1);
    // 발견 후보 목록: 최근 순, 줄마다 Worker 등급(없으면 미평가) · 번호 / 관측 시각 · 검토 필요, 첫 목록엔 '새로' 없음
    const finds = screen.getByRole("region", { name: "발견한 취약점" });
    // 후보 분포는 확정 분포처럼 읽히지 않게 앞에 '검토 필요'(#917 리뷰 P3)
    expect(finds.querySelector("[class*=vbar]")).toHaveTextContent(
      /^검토 필요심각 0높음 1중간 0낮음 0위험도 미평가 2$/,
    );
    expect(within(finds).getByText("3건 / 최근 순")).toBeInTheDocument();
    // 목록 밑 안내 문장(검증 전 / 등급은 확정 아님)은 두지 않는다(사용자 12/15)
    expect(within(finds).queryByText(/검증 전 취약점|확정 여부는/)).toBeNull();
    const rows = [...(document.getElementById("lFinds") as HTMLElement).children] as HTMLElement[];
    expect(rows.map((r) => r.textContent?.replace(/\d{2}:\d{2}:\d{2}/, "HH:MM:SS"))).toEqual([
      "높음취약점 #12관측 HH:MM:SS / 검토 필요",
      "위험도 미평가취약점 #11관측 HH:MM:SS / 검토 필요",
      // 정보성(info)으로 온 후보는 줄은 그대로, 딱지는 위험도 미평가(사용자 12/02)
      "위험도 미평가취약점 #9관측 HH:MM:SS / 검토 필요",
    ]);
    // 목록 응답엔 제목 · 경로 · 증거가 없어 줄은 그대로 두고, 누르면 오른쪽에 보고서 자료로 상세를 띄운다(사용자 11/23)
    expect(within(finds).queryAllByRole("button")).toHaveLength(3);
    expect(rows[0].querySelector("time")).toHaveAttribute("datetime", "2026-11-11T01:00:09.5Z");
    expect(within(finds).queryByText("새로")).toBeNull();
    // 확정처럼 읽히는 말은 두지 않는다 (절대규칙 5)
    expect(finds).not.toHaveTextContent(/확정 높음|검토 확인|오탐 처리|취약점 없음/);
    expect(cands.fetchLiveCandidates).toHaveBeenCalledWith("42", expect.any(AbortSignal));
    // 활동 기록은 두지 않는다(사용자 11/17): 서버가 원문 대신 고정 문장만 줘 보여 줄 내용이 없다
    expect(screen.queryByRole("region", { name: "활동 기록" })).toBeNull();
    expect(document.getElementById("lFeed")).toBeNull();
    expect(screen.queryByRole("region", { name: "점검 계획" })).toBeNull();
    // 전송 통제는 가운데 섹션이 아니라 오른쪽 진행 요약의 한 칸
    expect(screen.queryByRole("heading", { level: 2, name: "전송 통제" })).toBeNull();
    const insp = screen.getByRole("complementary", { name: "진행 요약" });
    expect(within(insp).getByRole("heading", { level: 3, name: "전송 통제" })).toBeInTheDocument();
    // 탐색 현황: 방문 · 발견한 API · 고른 경로 (서버 수 그대로)
    expect(within(insp).getByText("탐색 현황").parentElement).toHaveTextContent("방문 1발견한 API 3고른 경로 2");
    // 대기 요청은 처음부터 펼쳐져 승인 버튼이 바로 보인다 — 한 번에 하나(사용자 11/25)
    const queue = screen.getByRole("region", { name: "승인 요청" });
    expect(within(queue).getAllByRole("button", { expanded: true })).toHaveLength(1);
    act(() =>
      useUrl.setState({
        handle: {
          kind: "recovered",
          ownerContext: catalog.ownerContext,
          input: job.input,
          id: job.id,
          revision: job.revision,
          sourceDigest: job.source_digest,
          bindingLocked: true,
        },
      }),
    );
    // 다시 연(복구) 점검 안내 문장은 두지 않는다(사용자 11/17). 진행 목록에서 다시 연 점검도 승인할 수 있다
    // (사용자 2026-11-22, 1차 리허설 F16: 새로고침 한 번에 승인을 못 하면 승인 모드 통제가 무너진다)
    expect(screen.queryByText(/다시 연 점검/)).toBeNull();
    // 다시 연 점검에서도 지금 요청을 승인할 수 있다
    expect(within(queue).getByRole("button", { name: "승인" })).toBeEnabled();
    // 승인이 받아들여져도 안내 문장('이 요청 한 번만 승인했습니다 …')은 두지 않는다(사용자 12/15)
    const listed = (await vi.mocked(api.fetchRequestApprovals).mock.results[0].value) as {
      approvals: ra.RequestApproval[];
    };
    vi.mocked(ra.getRequestApproval).mockImplementation(
      async (_task, id) => listed.approvals.find((r) => r.id === id) as ra.RequestApproval,
    );
    vi.mocked(ra.decideRequestApproval).mockImplementation(async (_task, r) => ({
      ...(r as ra.RequestApproval),
      state: "allowed",
    }));
    fireEvent.click(within(queue).getByRole("button", { name: "승인" }));
    await waitFor(() => expect(ra.decideRequestApproval).toHaveBeenCalledTimes(1));
    await act(() => Promise.resolve());
    expect(screen.queryByText(/승인했습니다|거부했습니다|진행 기록에서 따로/)).toBeNull();
  });
});
