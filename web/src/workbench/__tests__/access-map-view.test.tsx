import "@testing-library/jest-dom/vitest";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { ApiError, apiFetch } from "@/lib/diagnosis/api";
import { running } from "@/lib/diagnosis/diagnosis-url-fixtures";
import { type AccessMap, getAccessMap } from "@/lib/diagnosis/kg";

import { resetUrl, useUrl } from "../live/urlDiagnosis";
import { type Shell, ShellContext, type View } from "../shell";
import { UrlAccessMapLive } from "../views/live/UrlAccessMapLive";

// 제품 판정 목록(#801)은 이 시험 범위가 아니다 — 제품 관리 중계가 아닌 서버처럼(404) 구획을 두지 않게 한다.
// vi.fn 이 아니어서 resetAllMocks 에도 그대로다
vi.mock("../live/productVerdicts", async (original) => {
  const real = await original<typeof import("../live/productVerdicts")>();
  const { ApiError: NotInstalled } = await import("@/lib/diagnosis/api");
  return {
    ...real,
    fetchProductVerdicts: async () => {
      throw new NotInstalled(404, "not found");
    },
  };
});
// 제품 접근통제 지도(product-access-map)도 이 시험 범위가 아니다 — 제품 관리 중계가 아닌 서버처럼(404) 구획을 두지 않는다
vi.mock("../live/productAccessMap", async (original) => {
  const real = await original<typeof import("../live/productAccessMap")>();
  const { ApiError: NotInstalled } = await import("@/lib/diagnosis/api");
  const notInstalled = async (): Promise<never> => {
    throw new NotInstalled(404, "not found");
  };
  return {
    ...real,
    fetchProductAccessMap: notInstalled,
    getProductAccessMap: notInstalled,
    fetchProductAccessMapFollowups: notInstalled,
    getProductAccessMapFollowups: notInstalled,
  };
});
// 계정별 진단 현황(account-coverage)도 이 시험 범위가 아니다 — 경로가 없는 서버처럼(404) 구획을 두지 않는다
vi.mock("../live/accountCoverage", async (original) => {
  const real = await original<typeof import("../live/accountCoverage")>();
  const { ApiError: NotInstalled } = await import("@/lib/diagnosis/api");
  return {
    ...real,
    getAccountCoverage: async (): Promise<never> => {
      throw new NotInstalled(404, "not found");
    },
  };
});
vi.mock("@/lib/diagnosis/api", async (original) => ({
  ...(await original<typeof import("@/lib/diagnosis/api")>()),
  apiFetch: vi.fn(),
}));
// 실 getAccessMap 을 기본으로 쓰고, 매퍼가 만들 수 없는 불일치 지도 시험에서만 갈아 끼운다
vi.mock("@/lib/diagnosis/kg", async (original) => {
  const real = await original<typeof import("@/lib/diagnosis/kg")>();
  return { ...real, getAccessMap: vi.fn(real.getAccessMap) };
});

const f = vi.mocked(apiFetch);
const other = { ...running, id: "job-2", task_id: "43" };
const cell = (principal: string, resource: string, state: string, over: Record<string, unknown> = {}) => ({
  principal,
  owner_ref: "owner",
  resource_ref: resource,
  resource_label: resource,
  state,
  oracle_value: null,
  applicable: true,
  record_id: null,
  case_ref: null,
  observed_at: null,
  reason_codes: [],
  canary_fields: [],
  projection_error: null,
  // 서버(access_map.go)가 늘 내는 신호 9개
  policy_check: "unknown",
  identity_check: "unknown",
  data_check: "unknown",
  same_resource: "unknown",
  owner_normal_data: "unknown",
  cross_normal_data: "unknown",
  nontrivial_data_match: "unknown",
  reflection_excluded: "unknown",
  template_excluded: "unknown",
  ...over,
});
/** product-report-graph-read.md 지도 DTO 모양의 합성 응답(비민감). */
const apiMap = (task = 42, over: Record<string, unknown> = {}) => ({
  task_id: task,
  run_ref: `execution-${task}`,
  reset_generation: "reset-1",
  axis: "horizontal",
  policy_version: `kg-fixture/v1:map-snapshot:${"a".repeat(64)}`,
  cells: [
    cell("reader", "document:one", "confirmed", { oracle_value: "confirmed" }),
    cell("reader", "document:two", "suspected"),
    cell("writer", "document:one", "allow-ok"),
    cell("writer", "document:two", "unknown", { projection_error: "observation_unavailable" }),
  ],
  ...over,
});
const noop = () => undefined;
function shellAt(route: View, goTo: (v: View) => void = noop): Shell {
  return {
    route,
    navSeq: 1,
    narrow: false,
    phone: false,
    reduce: false,
    inspOpen: false,
    railOpen: false,
    railNewAtRoute: false,
    goTo,
    openInsp: noop,
    closeInsp: noop,
    openRail: noop,
    closeRail: noop,
    foldRail: noop,
    dashPick: noop,
  };
}
/** Workbench 처럼 ShellContext 안에서 그린다(route=accessmap 일 때만 읽는다). */
function show(route: View = "accessmap") {
  const view = (r: View) => (
    <ShellContext.Provider value={shellAt(r)}>
      <UrlAccessMapLive />
    </ShellContext.Provider>
  );
  const out = render(view(route));
  return { ...out, at: (r: View) => out.rerender(view(r)) };
}
function deferred() {
  let resolve: (v: unknown) => void = () => undefined;
  const promise = new Promise<unknown>((r) => {
    resolve = r;
  });
  return { promise, resolve };
}

beforeEach(() => {
  vi.resetAllMocks();
  resetUrl();
  useUrl.setState({ job: running, verified: true });
});
afterEach(cleanup);

describe("UrlAccessMapLive (현재 task · 예시 없음)", () => {
  it("본문만 화면 폭 전체로 그린다 — 오른쪽 패널 칸을 빈 채로 두지 않는다(사용자 12/06)", () => {
    vi.mocked(getAccessMap).mockReturnValue(new Promise(() => undefined));
    const { container } = show();
    const body = container.querySelector('[class*="vm"]')?.parentElement as HTMLElement;
    expect(body.className).toMatch(/\bsolo\b|_solo_/);
    // 오른쪽 패널(aside)은 없다
    expect(container.querySelector("aside")).toBeNull();
  });
  it("머리의 [← 보고서]는 보고서 화면으로 돌아간다(사용자 11/24: 지도 화면에 뒤로 가기가 없음)", () => {
    vi.mocked(getAccessMap).mockReturnValue(new Promise(() => undefined));
    const goTo = vi.fn();
    render(
      <ShellContext.Provider value={shellAt("accessmap", goTo)}>
        <UrlAccessMapLive />
      </ShellContext.Provider>,
    );
    const back = screen.getByRole("button", { name: "보고서로 돌아가기" });
    // 뒤로 가기는 모든 화면이 같은 모양 · 글('← 갈 곳')을 쓴다(사용자 11/24)
    expect(back).toHaveTextContent(/^보고서$/);
    fireEvent.click(back);
    expect(goTo).toHaveBeenCalledWith("report");
  });
  it("현재 task 의 지도를 읽어 수평 판정 · 격자를 그리고, 예시 배너는 없다", async () => {
    f.mockResolvedValue(apiMap());
    show();
    // 운영자 전용 고지 줄은 뺐다(사용자 12/16)
    expect(screen.queryByText(/운영자 전용/)).toBeNull();
    const grid = await screen.findByRole("table", { name: /격자/ });
    expect(f).toHaveBeenCalledWith("/api/tasks/42/access-map", expect.objectContaining({ cache: "no-store" }));
    expect(screen.queryByText(/예시/)).toBeNull();
    expect(within(grid).getAllByText("취약 확정").length).toBeGreaterThan(0);
    expect(within(grid).getAllByText("취약 의심").length).toBeGreaterThan(0);
  });

  it("새 모양(사용자 12/16): 집계는 표 위 한 줄, 범례는 표 밑 한 줄, 칸은 판정 이름만, 설명 문단 / Phase 안내 / 정책 버전 줄 없음", async () => {
    f.mockResolvedValue(apiMap());
    show();
    const grid = await screen.findByRole("table", { name: /격자/ });
    const sec = screen.getByRole("region", { name: "접근통제 격자" });
    expect(within(sec).getByRole("heading", { level: 2 })).toHaveTextContent(/^접근통제 격자$/);
    // 집계 한 줄은 표보다 앞, 범례는 표보다 뒤
    const counts = within(sec).getByTestId("access-map-counts");
    const legend = within(sec).getByRole("list", { name: "범례" });
    expect(counts.compareDocumentPosition(grid) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(grid.compareDocumentPosition(legend) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(counts).toHaveTextContent(/취약 확정 \d/);
    // 칸 글은 판정 이름 하나뿐('확정' / '의심' 덧딱지 없음)
    for (const cell of grid.querySelectorAll("[data-decision]")) {
      expect(cell.textContent).toBe(cell.getAttribute("title")?.split(" / ")[0]);
    }
    expect(screen.queryByRole("heading", { name: "수평(교차 계정) 판정" })).toBeNull();
    expect(sec).not.toHaveTextContent(/판정 축|신원 × 자원 교차|정상 차단|산출하지 않습니다|Phase|정책 버전/);
  });

  it("확정과 의심은 색으로 구분한다(§4.2(3) 축소 화면 오인 방지)", async () => {
    f.mockResolvedValue(apiMap());
    show();
    const grid = await screen.findByRole("table", { name: /격자/ });
    const vuln = within(grid).getAllByText("취약 확정")[0].closest("[data-decision]") as HTMLElement;
    const suspected = within(grid).getAllByText("취약 의심")[0].closest("[data-decision]") as HTMLElement;
    expect(vuln).toHaveAttribute("data-decision", "vuln");
    expect(suspected).toHaveAttribute("data-decision", "suspected");
    expect(vuln.style.background).not.toBe("");
    expect(vuln.style.background).not.toBe(suspected.style.background);
  });

  it("격자 밖 칸(projection 불일치)은 숨기지 않고 fail-closed 경고로 띄운다(§4.2(2)·N4)", async () => {
    const bad: AccessMap = {
      policyVersion: "test",
      mock: false,
      principals: [{ ref: "A", role: "", axis: "H" }],
      resources: [{ id: "r1", label: "r1", ownerRef: "A" }],
      cells: [
        { principalRef: "A", resourceId: "r1", decision: "vuln" },
        { principalRef: "Z", resourceId: "r1", decision: "vuln" }, // Z 는 신원 격자 밖
      ],
    };
    vi.mocked(getAccessMap).mockResolvedValueOnce(bad);
    show();
    await screen.findByRole("table", { name: /격자/ });
    expect(screen.getByText(/지도 데이터 불일치/)).toBeInTheDocument();
  });

  it.each([
    ["403 권한 거부", 403, /지도를 볼 권한을 확인하지 못했습니다/],
    ["404 task 없음", 404, /task 를 찾지 못했습니다/],
    ["502 중계 실패", 502, /정상 데이터로 보지 않습니다/],
    ["503 장애", 503, /불러오지 못했습니다 \(HTTP 503\)/],
  ])("%s 이면 빈 격자 · 예시로 바꾸지 않고 이유만 보인다", async (_, status, text) => {
    f.mockRejectedValue(new ApiError(status, "x"));
    show();
    expect(await screen.findByRole("alert")).toHaveTextContent(text);
    expect(screen.queryByRole("table", { name: /격자/ })).toBeNull();
    expect(screen.queryByRole("heading", { name: "수평(교차 계정) 판정" })).toBeNull();
    expect(screen.queryByText(/예시/)).toBeNull();
  });

  it("응답 task_id 가 선택한 task 와 다르면 그리지 않는다", async () => {
    f.mockResolvedValue(apiMap(41));
    show();
    expect(await screen.findByRole("alert")).toHaveTextContent(/다른 점검의 지도/);
    expect(screen.queryByRole("table", { name: /격자/ })).toBeNull();
  });

  it("다시 읽기는 같은 task 를 다시 부르고, 성공하면 오류를 지운다", async () => {
    f.mockRejectedValueOnce(new ApiError(503, "x")).mockResolvedValueOnce(apiMap());
    show();
    fireEvent.click(await screen.findByRole("button", { name: "다시 읽기" }));
    expect(await screen.findByRole("table", { name: /격자/ })).toBeInTheDocument();
    expect(screen.queryByRole("alert")).toBeNull();
    expect(f.mock.calls.map(([p]) => p)).toEqual(["/api/tasks/42/access-map", "/api/tasks/42/access-map"]);
  });

  it("Job 을 바꾸면 이전 격자를 바로 버리고, 늦게 온 이전 응답도 그리지 않는다", async () => {
    const late = deferred();
    f.mockReturnValueOnce(late.promise as never).mockResolvedValueOnce(
      apiMap(43, { cells: [cell("guest", "document:43", "suspected")] }),
    );
    show();
    act(() => useUrl.setState((st) => ({ job: other, selectionEpoch: st.selectionEpoch + 1 })));
    expect(await screen.findByText("document:43")).toBeInTheDocument();
    expect((f.mock.calls[0][1] as RequestInit).signal?.aborted).toBe(true);
    await act(async () => late.resolve(apiMap(42)));
    expect(screen.queryByText("document:one")).toBeNull();
    expect(screen.getByText("document:43")).toBeInTheDocument();
  });

  it("새 Job 의 응답을 기다리는 동안 이전 격자를 보이지 않는다", async () => {
    f.mockResolvedValueOnce(apiMap()).mockReturnValueOnce(new Promise(() => undefined) as never);
    show();
    await screen.findByRole("table", { name: /격자/ });
    act(() => useUrl.setState((st) => ({ job: other, selectionEpoch: st.selectionEpoch + 1 })));
    expect(screen.getByText("불러오는 중…")).toBeInTheDocument();
    expect(screen.queryByRole("table", { name: /격자/ })).toBeNull();
  });

  it("Job 이 빠지면(권한 철회 · 재로그인) 격자를 지우고 예시로 채우지 않는다", async () => {
    f.mockResolvedValue(apiMap());
    show();
    await screen.findByRole("table", { name: /격자/ });
    act(() => useUrl.setState({ job: null }));
    expect(screen.getByText("실제 진단 작업을 선택하세요.")).toBeInTheDocument();
    expect(screen.queryByRole("table", { name: /격자/ })).toBeNull();
    expect(screen.queryByText(/예시/)).toBeNull();
    expect(f).toHaveBeenCalledTimes(1);
  });

  it("같은 점검을 다시 고르면(A → B → A) 새 응답 전엔 지난 A 격자를 보이지 않는다", async () => {
    f.mockResolvedValueOnce(apiMap()) // 처음 A
      .mockReturnValueOnce(new Promise(() => undefined) as never) // B (대기)
      .mockReturnValueOnce(new Promise(() => undefined) as never); // 다시 A (대기)
    show();
    await screen.findByRole("table", { name: /격자/ });
    act(() => useUrl.setState((st) => ({ job: other, selectionEpoch: st.selectionEpoch + 1 })));
    act(() => useUrl.setState((st) => ({ job: running, selectionEpoch: st.selectionEpoch + 1 })));
    expect(screen.getByText("불러오는 중…")).toBeInTheDocument();
    expect(screen.queryByRole("table", { name: /격자/ })).toBeNull();
    expect(f.mock.calls.map(([p]) => p)).toEqual([
      "/api/tasks/42/access-map",
      "/api/tasks/43/access-map",
      "/api/tasks/42/access-map",
    ]);
  });

  it("409(지도 범위 없음)는 오류 경고도 안내 문장도 없이 넘어가고 빈 격자를 만들지 않는다(1차 리허설 F7, 문장은 사용자 12/16 뺌)", async () => {
    f.mockRejectedValue(new ApiError(409, "x"));
    show();
    await waitFor(() => expect(screen.queryByText("불러오는 중…")).toBeNull());
    expect(f).toHaveBeenCalledTimes(1);
    expect(screen.queryByText(/평가 KG|접근통제 지도를 만들 수 없습니다/)).toBeNull();
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.queryByRole("table", { name: /격자/ })).toBeNull();
    expect(screen.queryByText(/예시/)).toBeNull();
  });

  it("처음 409 뒤 같은 점검의 상태가 바뀌면 열린 화면에서 다시 읽는다", async () => {
    f.mockRejectedValueOnce(new ApiError(409, "x")).mockResolvedValueOnce(apiMap());
    show();
    await waitFor(() => expect(screen.queryByText("불러오는 중…")).toBeNull());
    act(() => useUrl.setState({ job: { ...running, revision: running.revision + 1 } }));
    expect(await screen.findByRole("table", { name: /격자/ })).toBeInTheDocument();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("같은 선택에서 지도 화면에 다시 들어오면 새 응답 전엔 이전 격자를 보이지 않는다", async () => {
    f.mockResolvedValueOnce(apiMap());
    const v = show();
    await screen.findByRole("table", { name: /격자/ });
    act(() => v.at("report"));
    const next = deferred();
    f.mockReturnValueOnce(next.promise as never);
    act(() => v.at("accessmap"));
    expect(screen.getByText("불러오는 중…")).toBeInTheDocument();
    expect(screen.queryByRole("table", { name: /격자/ })).toBeNull();
    await act(async () => next.resolve(apiMap(42, { cells: [] })));
    expect(screen.queryByText("불러오는 중…")).toBeNull();
    // 집계할 판정이 없으면 집계 줄을 두지 않는다(안내 문장 없음, 사용자 12/16)
    expect(screen.getByRole("table", { name: /격자/ })).toBeInTheDocument();
    expect(screen.queryByTestId("access-map-counts")).toBeNull();
    expect(f).toHaveBeenCalledTimes(2);
  });

  it("같은 점검의 revision 이 오르면 새 응답 전엔 이전 격자를 보이지 않는다", async () => {
    f.mockResolvedValueOnce(apiMap());
    show();
    await screen.findByRole("table", { name: /격자/ });
    const next = deferred();
    f.mockReturnValueOnce(next.promise as never);
    act(() => useUrl.setState({ job: { ...running, revision: running.revision + 1 } }));
    expect(screen.getByText("불러오는 중…")).toBeInTheDocument();
    expect(screen.queryByRole("table", { name: /격자/ })).toBeNull();
    await act(async () => next.resolve(apiMap()));
    expect(await screen.findByRole("table", { name: /격자/ })).toBeInTheDocument();
    expect(f).toHaveBeenCalledTimes(2);
  });

  it.each([
    ["Job 이 비었다가(상태 조회 실패)", { job: null }],
    ["서버 확인이 풀렸다가", { verified: false }],
  ])("%s 같은 task · revision 으로 돌아오면 새 응답 전엔 이전 격자를 보이지 않는다", async (_n, gone) => {
    f.mockResolvedValueOnce(apiMap());
    show();
    await screen.findByRole("table", { name: /격자/ });
    act(() => useUrl.setState(gone));
    expect(screen.queryByRole("table", { name: /격자/ })).toBeNull();
    const next = deferred();
    f.mockReturnValueOnce(next.promise as never);
    act(() => useUrl.setState({ job: running, verified: true })); // 같은 선택 · task · revision
    expect(screen.getByText("불러오는 중…")).toBeInTheDocument();
    expect(screen.queryByRole("table", { name: /격자/ })).toBeNull();
    await act(async () => next.resolve(apiMap()));
    expect(await screen.findByRole("table", { name: /격자/ })).toBeInTheDocument();
    expect(f).toHaveBeenCalledTimes(2);
  });

  it("다시 읽기를 누르면 새 응답 전엔 지난 오류를 보이지 않는다", async () => {
    f.mockRejectedValueOnce(new ApiError(503, "x"));
    show();
    const retry = await screen.findByRole("button", { name: "다시 읽기" });
    const next = deferred();
    f.mockReturnValueOnce(next.promise as never);
    fireEvent.click(retry);
    expect(screen.getByText("불러오는 중…")).toBeInTheDocument();
    expect(screen.queryByRole("alert")).toBeNull();
    await act(async () => next.resolve(apiMap()));
    expect(await screen.findByRole("table", { name: /격자/ })).toBeInTheDocument();
  });

  it("화면이 숨겨져 있으면 읽지 않고, 열리면 읽는다", async () => {
    f.mockResolvedValue(apiMap());
    const v = show("report");
    expect(f).not.toHaveBeenCalled();
    act(() => v.at("accessmap"));
    expect(await screen.findByRole("table", { name: /격자/ })).toBeInTheDocument();
    expect(f).toHaveBeenCalledTimes(1);
  });

  it("서버 확인 전 Job 은 읽지 않는다", () => {
    useUrl.setState({ verified: false });
    show();
    expect(f).not.toHaveBeenCalled();
    expect(screen.queryByRole("table", { name: /격자/ })).toBeNull();
  });

  it("§4: 내보내기·공유·export 버튼을 두지 않는다", async () => {
    f.mockResolvedValue(apiMap());
    show();
    await screen.findByRole("table", { name: /격자/ });
    for (const el of [...screen.queryAllByRole("button"), ...screen.queryAllByRole("link")]) {
      expect(el.textContent ?? "").not.toMatch(/내보내기|공유|export/i);
    }
  });
});
