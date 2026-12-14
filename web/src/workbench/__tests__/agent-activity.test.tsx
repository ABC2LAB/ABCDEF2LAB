import { readFileSync } from "node:fs";
import { join } from "node:path";

import "@testing-library/jest-dom/vitest";

import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

vi.mock("@/lib/diagnosis/api", async (orig) => ({
  ...(await orig<typeof import("@/lib/diagnosis/api")>()),
  apiFetch: vi.fn(),
}));

import * as teamApi from "@/lib/diagnosis/api";

import { fetchActivity, type LiveActivity } from "../live/api";
import { ACTIVITY_KIND_LABEL } from "../live/map";
import {
  ACTIVITY_POLL_MS,
  ActivityLogRow,
  AgentActivity,
  keepPick,
  SAVED_ACTIVITY_PAGES,
  SavedAgentActivity,
  sessionsOf,
  shownActivity,
  shownTool,
  summaryText,
  whoText,
} from "../views/live/AgentActivity";

afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.mocked(teamApi.apiFetch).mockReset();
});

const row = (over: Partial<LiveActivity>): LiveActivity => ({
  seq: 1,
  intent_id: "",
  worker: "work#1",
  ts: "",
  kind: "text",
  tool: "",
  is_error: false,
  summary: "",
  summary_withheld: false,
  ...over,
});

describe("에이전트 활동(계약 public-activity)", () => {
  it("주체 이름: 계획 · 주 에이전트 · 시스템 · 작업자 N, 그 밖은 작업자", () => {
    expect(["planner", "mainagent", "system", "work#1", "work#12", "worker", "work#0", "w1", ""].map(whoText)).toEqual([
      "계획",
      "주 에이전트",
      "시스템",
      "작업자 1",
      "작업자 12",
      "작업자",
      "작업자",
      "작업자",
      "작업자",
    ]);
  });

  it("도구 호출 요약은 앞의 도구 이름을 한 번만 보이게 뺀다 — 다른 글 · 다른 도구 이름은 그대로", () => {
    expect(summaryText(row({ kind: "tool_use", tool: "E2HTTP", summary: 'E2HTTP {"method":"GET"}' }))).toBe(
      '{"method":"GET"}',
    );
    expect(summaryText(row({ kind: "tool_use", tool: "E2HTTP", summary: "E2HTTP" }))).toBe("");
    expect(summaryText(row({ kind: "tool_use", tool: "Bash", summary: "E2HTTP GET /" }))).toBe("E2HTTP GET /");
    // 이름이 붙어 있는 다른 낱말은 건드리지 않는다
    expect(summaryText(row({ kind: "tool_use", tool: "Bash", summary: "Bashful text" }))).toBe("Bashful text");
    expect(summaryText(row({ kind: "text", tool: "", summary: "모델이 쓴 글" }))).toBe("모델이 쓴 글");
  });

  it("토큰 사용량 행은 줄로 그리지 않는다(서버가 종류만 준다)", () => {
    const rows = [row({ seq: 1 }), row({ seq: 2, kind: "usage" }), row({ seq: 3, kind: "status" })];
    expect(shownActivity(rows).map((a) => a.seq)).toEqual([1, 3]);
  });

  it("세션 묶기: 계획 · 주 에이전트 · 시스템은 주체마다, 작업은 의도마다(없으면 작업자 이름마다) — 이름은 계획 제목 · 없으면 '의도 #n'", () => {
    const rows = [
      row({ seq: 1, worker: "planner", kind: "round" }),
      row({ seq: 2, worker: "work#1", intent_id: "31", kind: "tool_use" }),
      row({ seq: 3, worker: "system", kind: "llm_switch" }),
      row({ seq: 4, worker: "work#2", intent_id: "32", kind: "text" }),
      row({ seq: 5, worker: "work#1", intent_id: "31", kind: "usage" }),
      row({ seq: 6, worker: "work#1", intent_id: "31", kind: "result" }),
      row({ seq: 7, worker: "work#3", intent_id: "", kind: "text" }),
      // 자산 탐색 에이전트(엔진 이름 exploration)는 계획 항목이 없는 세션 — 이름은 '자산 탐색'
      row({ seq: 10, worker: "exploration", intent_id: "", kind: "text" }),
      row({ seq: 8, worker: "work#2", intent_id: "32", kind: "result", is_error: true }),
      // 결과 뒤에 같은 의도가 다시 움직이면 진행 중으로 돌아간다(다른 작업자가 이어받아도 같은 세션)
      row({ seq: 9, worker: "work#4", intent_id: "31", kind: "tool_use" }),
    ];
    const titles: Record<string, string> = { "31": "주문 조회 소유자 확인", "32": "  " };
    const got = sessionsOf(rows, (id) => titles[id]);
    expect(got.map((x) => [x.key, x.label, x.intent, x.who, x.state, x.rows.map((r) => r.seq), x.last])).toEqual([
      ["planner", "계획", null, null, "none", [1], 1],
      ["system", "시스템", null, null, "none", [3], 3],
      // 순서는 고정(사용자 12/02): 계획 항목이 없는 세션(자산 탐색 · 이름만 있는 작업자) → 작업은 번호 순. 최근에 움직인
      // 순이 아니다 — 가장 늦게 움직인 자산 탐색(seq 10)도 제 자리에 있다. 토큰 사용량 행(seq 5)은 세션 줄에 없다
      ["worker:exploration", "자산 탐색", null, "자산 탐색", "run", [10], 10],
      ["worker:work#3", "작업자 3", null, "작업자 3", "run", [7], 7],
      ["intent:31", "주문 조회 소유자 확인", "31", "작업자 4", "run", [2, 6, 9], 9],
      ["intent:32", "의도 #32", "32", "작업자 2", "error", [4, 8], 8],
    ]);
    // 계획 순서를 알면 그 번호 순, 모르는 작업은 의도 번호 순으로 그 뒤 — 움직임과 상관없이 같은 자리
    expect(
      sessionsOf(rows, undefined, (id) => (id === "32" ? 1 : undefined))
        .filter((x) => x.intent)
        .map((x) => [x.intent, x.no]),
    ).toEqual([
      ["32", 1],
      ["31", null],
    ]);
    // 제목을 못 받으면 의도 번호로
    expect(sessionsOf(rows).find((x) => x.key === "intent:31")?.label).toBe("의도 #31");
    expect(sessionsOf([])).toEqual([]);
  });

  it("서버 공개 종류마다 화면 이름이 있다(모르는 종류는 '기록')", () => {
    for (const kind of [
      "text",
      "tool_use",
      "tool_result",
      "result",
      "round",
      "e2_prompt",
      "e2_execution",
      "llm_switch",
      "status",
    ])
      expect([kind, typeof ACTIVITY_KIND_LABEL[kind]]).toEqual([kind, "string"]);
  });

  it("활동 조회: 종류 · 도구 이름 · 요약 · 보호 값 표시를 받고, 빠진 칸은 빈 값으로(상세 원문 칸은 받지 않는다)", async () => {
    vi.mocked(teamApi.apiFetch).mockResolvedValue({
      items: [
        {
          seq: 4,
          ts: "2026-12-01T00:00:00Z",
          worker: "work#2",
          intent_id: "7",
          kind: "tool_use",
          tool: "E2HTTP",
          is_error: false,
          summary: "E2HTTP GET /a",
          detail: "",
        },
        { seq: 5, kind: "text", summary: "보호 값이 들어 있어 요약을 싣지 않습니다", summary_withheld: true },
        { seq: 6, kind: "status", summary_withheld: "yes" },
      ],
      cursor: 6,
    } as never);
    const page = await fetchActivity("42", 500, 3);
    expect(vi.mocked(teamApi.apiFetch).mock.calls[0]?.[0]).toBe("/api/exploration/activity?task=42&limit=500&since=3");
    expect(page.cursor).toBe(6);
    expect(page.items).toEqual([
      row({
        seq: 4,
        ts: "2026-12-01T00:00:00Z",
        worker: "work#2",
        intent_id: "7",
        kind: "tool_use",
        tool: "E2HTTP",
        summary: "E2HTTP GET /a",
      }),
      row({
        seq: 5,
        worker: "",
        kind: "text",
        summary: "보호 값이 들어 있어 요약을 싣지 않습니다",
        summary_withheld: true,
      }),
      // true 가 아닌 값은 표시로 보지 않는다
      row({ seq: 6, worker: "", kind: "status", summary_withheld: false }),
    ]);
    expect(page.items.every((a) => !("detail" in a))).toBe(true);
  });
});

describe("활동 줄의 도구 이름", () => {
  // 엔진(agent/e2_http.go)이 작업 지시 · 전송 통제 줄에 싣는 그대로
  const rows = [
    row({ seq: 1, intent_id: "3", kind: "e2_prompt", tool: "E2HTTP", summary: "E② 워커 프롬프트 적용" }),
    row({ seq: 2, intent_id: "3", kind: "tool_use", tool: "Bash", summary: 'Bash {"command":"curl -s /a"}' }),
    row({ seq: 3, intent_id: "3", kind: "tool_result", tool: "Bash", summary: "HTTP 200" }),
    row({ seq: 4, intent_id: "3", kind: "e2_execution", tool: "E2HTTP", summary: "E2 execution active" }),
  ];

  it("도구 호출 · 도구 결과 줄만 도구 이름을 보인다 — 작업 지시 · 전송 통제 줄의 내부 표식(E2HTTP)은 안 보인다", async () => {
    expect(rows.map(shownTool)).toEqual(["", "Bash", "Bash", ""]);
    vi.mocked(teamApi.apiFetch).mockResolvedValue({ items: rows, cursor: 4 } as never);
    render(<SavedAgentActivity taskId="42" enabled />);
    const log = await screen.findByRole("list", { name: "의도 #3 기록" });
    expect(
      within(log)
        .getAllByRole("listitem")
        .map((li) => li.textContent),
    ).toEqual([
      "#1작업 지시E② 워커 프롬프트 적용",
      '#2도구 호출Bash{"command":"curl -s /a"}',
      "#3도구 결과BashHTTP 200",
      "#4전송 통제E2 execution active",
    ]);
    expect(log).not.toHaveTextContent("E2HTTP");
  });
});

describe("작업 줄 앞 번호는 계획 순서(1부터) — 한 번 매겨지면 안 바뀐다(사용자 12/02)", () => {
  // 서버 의도 번호는 DB 번호라 1부터가 아니고 건너뛴다(#71 · #83 · #84). 작업자 자리(work#N)는 작업마다 돌려 쓴다
  const rows = [
    row({ seq: 1, worker: "work#1", intent_id: "71", kind: "tool_use", tool: "Bash", summary: "Bash a" }),
    row({ seq: 2, worker: "work#2", intent_id: "83", kind: "tool_use", tool: "Bash", summary: "Bash b" }),
    // 같은 작업자 자리(work#1)가 다음 작업(#84)을 받는다
    row({ seq: 3, worker: "work#1", intent_id: "84", kind: "tool_use", tool: "Bash", summary: "Bash c" }),
  ];
  const noIn = (plan: number[]) => (intent: string) => {
    const at = plan.indexOf(Number(intent));
    return at < 0 ? undefined : at + 1;
  };
  const numbers = (plan: number[]) =>
    Object.fromEntries(sessionsOf(rows, undefined, noIn(plan)).map((x) => [x.intent, x.no]));

  it("계획 목록의 순서를 번호로 쓰고, 뒤에 새 계획이 붙어도 앞 번호는 그대로다", () => {
    expect(numbers([71, 83, 84])).toEqual({ "71": 1, "83": 2, "84": 3 });
    expect(numbers([71, 83, 84, 85, 90])).toEqual({ "71": 1, "83": 2, "84": 3 });
  });

  it("줄에는 계획 순서 번호를 보이고(원래 의도 번호는 마우스 글), 계획 목록에 없는 작업은 의도 번호 그대로", async () => {
    vi.mocked(teamApi.apiFetch).mockResolvedValue({ items: rows, cursor: 3 } as never);
    render(<SavedAgentActivity taskId="42" enabled noOf={noIn([71, 83])} />);
    const side = await screen.findByRole("navigation", { name: "세션 목록" });
    const text = within(side)
      .getAllByRole("button")
      .map((b) => b.textContent);
    expect(text.sort()).toEqual(["#1의도 #71", "#2의도 #83", "#84의도 #84"]);
    expect(within(side).getByText("#1")).toHaveAttribute("title", "계획 항목 #71");
    expect(within(side).getByText("#84")).not.toHaveAttribute("title");
  });
});

describe("고른 세션 붙잡기", () => {
  // 기본 세션을 붙잡는 효과는 그리기 뒤에 따로 돈다. 그 사이에 사용자가 다른 세션을 누르면 누른 것이 남아야 한다 —
  // 2026-12-02 CI 에서 '공개 경로 탐색'을 눌렀는데 기본 세션(의도 #5) 기록이 보여 시험이 한 번 실패했다
  const shown = new Set(["planner", "intent:5", "intent:3"]);
  it("이미 고른 세션이 목록에 있으면 기본 세션으로 덮지 않는다", () => {
    expect(keepPick("intent:3", shown, "intent:5")).toBe("intent:3");
  });
  it("아직 안 골랐거나 고른 세션이 목록에서 사라졌으면 지금 보이는 기본 세션을 붙잡는다", () => {
    expect(keepPick(null, shown, "intent:5")).toBe("intent:5");
    expect(keepPick("intent:9", shown, "intent:5")).toBe("intent:5");
  });
});

describe("끝난 점검의 저장 활동(보고서 [에이전트 활동] 탭, 계약 public-activity §끝난 회차)", () => {
  const saved = [
    row({ seq: 1, worker: "planner", kind: "round", summary: "계획 1회차" }),
    row({ seq: 2, worker: "work#1", intent_id: "3", kind: "tool_use", tool: "E2HTTP", summary: "E2HTTP GET /a" }),
    row({ seq: 3, worker: "work#1", intent_id: "3", kind: "result", summary: "확인 끝" }),
    // 결과 줄 없이 멈춘 작업: 점검이 끝났으니 '진행 중'이 아니다
    row({ seq: 4, worker: "work#2", intent_id: "5", kind: "tool_use", tool: "E2HTTP", summary: "E2HTTP GET /b" }),
  ];

  it("한 번 읽어 세션 목록 · 고른 세션 기록을 보인다 — 실시간 표시 없음, 결과 없이 멈춘 작업은 '결과 없이 끝남'", async () => {
    vi.mocked(teamApi.apiFetch).mockResolvedValue({ items: saved, cursor: 4 } as never);
    render(
      <SavedAgentActivity taskId="42" enabled titleOf={(intent) => (intent === "3" ? "공개 경로 탐색" : undefined)} />,
    );
    const side = await screen.findByRole("navigation", { name: "세션 목록" });
    expect(vi.mocked(teamApi.apiFetch).mock.calls[0]?.[0]).toBe("/api/exploration/activity?task=42&limit=500");
    expect(
      within(side)
        .getAllByRole("button")
        .map((b) => b.textContent),
    ).toEqual(["계획", "#3공개 경로 탐색", "#5의도 #5"]);
    expect(within(side).getByRole("img", { name: "결과 없이 끝남" })).toBeInTheDocument();
    expect(within(side).getByRole("img", { name: "끝남" })).toBeInTheDocument();
    expect(within(side).queryByRole("img", { name: "진행 중" })).toBeNull();
    expect(screen.queryByText("실시간")).toBeNull();
    // 고른 세션의 줄만
    fireEvent.click(within(side).getByRole("button", { name: /공개 경로 탐색$/ }));
    const log = screen.getByRole("list", { name: "공개 경로 탐색 기록" });
    expect(within(log).getAllByRole("listitem")).toHaveLength(2);
    expect(log).toHaveTextContent("GET /a");
    expect(log).not.toHaveTextContent("GET /b");
  });

  it("끝난 점검의 저장 기록은 다시 읽지 않고, 점검 중 칸은 간격마다 이어 받는다", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    vi.mocked(teamApi.apiFetch).mockResolvedValue({ items: saved, cursor: 4 } as never);
    const first = render(<SavedAgentActivity taskId="42" enabled />);
    await screen.findByRole("navigation", { name: "세션 목록" });
    await vi.advanceTimersByTimeAsync(ACTIVITY_POLL_MS * 3);
    expect(vi.mocked(teamApi.apiFetch)).toHaveBeenCalledTimes(1);
    first.unmount();
    vi.mocked(teamApi.apiFetch).mockClear();
    render(<AgentActivity taskId="42" enabled />);
    await screen.findByRole("navigation", { name: "세션 목록" });
    await vi.advanceTimersByTimeAsync(ACTIVITY_POLL_MS * 3);
    expect(vi.mocked(teamApi.apiFetch).mock.calls.length).toBeGreaterThan(1);
    expect(vi.mocked(teamApi.apiFetch).mock.calls.at(-1)?.[0]).toBe(
      "/api/exploration/activity?task=42&limit=500&since=4",
    );
  });

  it("같은 자료라도 점검 중 칸은 결과 없는 작업을 '진행 중'으로, '실시간' 표시와 함께 보인다", async () => {
    vi.mocked(teamApi.apiFetch).mockResolvedValue({ items: saved, cursor: 4 } as never);
    render(<AgentActivity taskId="42" enabled />);
    const side = await screen.findByRole("navigation", { name: "세션 목록" });
    expect(within(side).getByRole("img", { name: "진행 중" })).toBeInTheDocument();
    expect(within(side).queryByRole("img", { name: "결과 없이 끝남" })).toBeNull();
    expect(screen.getByText("실시간")).toBeInTheDocument();
  });

  it("점검 중에 작업 둘이 번갈아 움직여도 오른쪽 기록은 처음 보인 세션에 머물고, 누를 때만 바뀐다(#1044 이경준 P2)", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const first = [
      row({ seq: 1, worker: "work#1", intent_id: "3", kind: "tool_use", summary: "GET /a" }),
      row({ seq: 2, worker: "work#2", intent_id: "5", kind: "tool_use", summary: "GET /b" }),
    ];
    let next = 2;
    vi.mocked(teamApi.apiFetch).mockImplementation(async (url) => {
      if (!String(url).includes("since=")) return { items: first, cursor: 2 } as never;
      // 이어 받을 때마다 두 작업이 번갈아 한 줄씩 받는다 — 가장 최근에 움직인 작업이 매번 바뀐다
      next += 1;
      const intent = next % 2 === 1 ? "3" : "5";
      const item = row({
        seq: next,
        worker: intent === "3" ? "work#1" : "work#2",
        intent_id: intent,
        kind: "text",
        summary: `글 ${next}`,
      });
      return { items: [item], cursor: next } as never;
    });
    render(<AgentActivity taskId="42" enabled />);
    // 처음엔 가장 최근에 움직인 작업(#5)
    expect(await screen.findByRole("list", { name: "의도 #5 기록" })).toBeInTheDocument();
    await vi.advanceTimersByTimeAsync(ACTIVITY_POLL_MS * 3);
    await waitFor(() => expect(next).toBeGreaterThanOrEqual(5));
    expect(screen.getByRole("list", { name: "의도 #5 기록" })).toBeInTheDocument();
    expect(screen.queryByRole("list", { name: "의도 #3 기록" })).toBeNull();
    // 누르면 그 세션으로, 이어 받아도 거기 머문다
    const side = screen.getByRole("navigation", { name: "세션 목록" });
    fireEvent.click(within(side).getByRole("button", { name: /의도 #3$/ }));
    expect(screen.getByRole("list", { name: "의도 #3 기록" })).toBeInTheDocument();
    await vi.advanceTimersByTimeAsync(ACTIVITY_POLL_MS * 2);
    expect(screen.getByRole("list", { name: "의도 #3 기록" })).toBeInTheDocument();
  });

  it("저장된 활동이 없으면 빈 안내, 저장 활동 조회가 없는 서버(403)는 권한 오류가 아니라 따로 말한다", async () => {
    vi.mocked(teamApi.apiFetch).mockResolvedValue({ items: [], cursor: 0 } as never);
    const first = render(<SavedAgentActivity taskId="42" enabled />);
    expect(await screen.findByText("저장된 활동이 없습니다.")).toBeInTheDocument();
    first.unmount();
    vi.mocked(teamApi.apiFetch).mockRejectedValue(new teamApi.ApiError(403, "닫힘"));
    render(<SavedAgentActivity taskId="43" enabled />);
    expect(await screen.findByText("이 서버는 완료된 점검의 활동 기록을 주지 않습니다.")).toBeInTheDocument();
    expect(screen.queryByRole("alert")).toBeNull();
    cleanup();
    // 다른 실패는 실패 줄 + 다시 조회
    vi.mocked(teamApi.apiFetch).mockRejectedValue(new teamApi.ApiError(503, "꺼짐"));
    render(<SavedAgentActivity taskId="44" enabled />);
    expect(await screen.findByRole("alert")).toHaveTextContent("활동 조회 실패 (HTTP 503)");
  });

  it("기록이 쪽 한도보다 길면 읽은 데까지 보이고 [이어 읽기]로 그 뒤를 이어 받는다", async () => {
    let seq = 0;
    const page = (n: number) => ({
      items: Array.from({ length: n }, () => row({ seq: ++seq, worker: "planner", kind: "text", summary: "글" })),
      cursor: seq,
    });
    vi.mocked(teamApi.apiFetch).mockImplementation(async () => page(500) as never);
    render(<SavedAgentActivity taskId="42" enabled />);
    const more = await screen.findByRole("button", { name: "이어 읽기" }, { timeout: 5000 });
    expect(vi.mocked(teamApi.apiFetch)).toHaveBeenCalledTimes(SAVED_ACTIVITY_PAGES);
    // 다음 읽기는 읽은 마지막 줄 뒤부터, 짧은 쪽이 오면 끝
    vi.mocked(teamApi.apiFetch).mockImplementation(async () => page(3) as never);
    fireEvent.click(more);
    await waitFor(() => expect(screen.queryByRole("button", { name: "이어 읽기" })).toBeNull());
    expect(vi.mocked(teamApi.apiFetch).mock.calls.at(-1)?.[0]).toBe(
      `/api/exploration/activity?task=42&limit=500&since=${SAVED_ACTIVITY_PAGES * 500}`,
    );
    expect(within(screen.getByRole("list", { name: "계획 기록" })).getAllByRole("listitem")).toHaveLength(
      SAVED_ACTIVITY_PAGES * 500 + 3,
    );
  }, 20000);
});

describe("도구 호출 · 도구 결과 줄은 한 줄로 접고 누르면 펼친다(사용자 12/03)", () => {
  const LONG =
    "curl -s -X GET https://shop.example/api/v1/reports/101 -H 'Authorization: Bearer …' | jq '.items[] | select(.owner != 2)'";
  const css = readFileSync(join(__dirname, "../workbench.module.css"), "utf8").replace(/\/\*[\s\S]*?\*\//g, "");
  const ruleOf = (sel: string) =>
    [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)].find(([, x]) => x.trim() === sel)?.[2] ?? "";
  // jsdom 은 폭을 재지 않는다 — 글이 칸보다 긴 경우를 흉내 낸다
  const widths = (scroll: number, client: number) => {
    const sw = vi.spyOn(HTMLElement.prototype, "scrollWidth", "get").mockReturnValue(scroll);
    const cw = vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(client);
    return () => {
      sw.mockRestore();
      cw.mockRestore();
    };
  };

  it.each(["tool_use", "tool_result"])("%s 줄: 처음엔 접혀 있고 누르면 펼쳐지고 다시 누르면 접힌다", (kind) => {
    const restore = widths(900, 300);
    const { container } = render(
      <ul>
        <ActivityLogRow row={row({ kind, tool: "Bash", summary: `Bash ${LONG}` })} fresh={false} />
      </ul>,
    );
    const fold = screen.getByRole("button", { name: /Bash/ });
    expect(fold).toHaveAttribute("aria-expanded", "false");
    expect(fold.className).not.toMatch(/\bopen\b|_open_/);
    // 글 전체는 접혀 있어도 줄 안에 있다(잘라서 버리지 않는다 — 모양만 한 줄)
    expect(fold).toHaveTextContent(LONG);
    // 넘칠 때는 펼침 표시가 있다
    expect(container.querySelector("svg")).not.toBeNull();
    fireEvent.click(fold);
    expect(fold).toHaveAttribute("aria-expanded", "true");
    expect(fold.className).toMatch(/open/);
    fireEvent.click(fold);
    expect(fold).toHaveAttribute("aria-expanded", "false");
    restore();
  });

  it("칸에 다 들어가는 짧은 줄에는 펼침 표시를 두지 않는다", () => {
    const restore = widths(120, 300);
    const { container } = render(
      <ul>
        <ActivityLogRow row={row({ kind: "tool_use", tool: "Bash", summary: "Bash ls" })} fresh={false} />
      </ul>,
    );
    expect(screen.getByRole("button", { name: /Bash/ })).toHaveAttribute("aria-expanded", "false");
    expect(container.querySelector("svg")).toBeNull();
    restore();
  });

  it("다른 종류의 줄(모델 글 · 작업 지시 등)과 글이 없는 도구 줄은 접지 않는다", () => {
    render(
      <ul>
        <ActivityLogRow row={row({ seq: 1, kind: "text", summary: LONG })} fresh={false} />
        <ActivityLogRow row={row({ seq: 2, kind: "e2_prompt", tool: "E2HTTP", summary: LONG })} fresh={false} />
        <ActivityLogRow row={row({ seq: 3, kind: "tool_use", tool: "Bash", summary: "Bash" })} fresh={false} />
      </ul>,
    );
    expect(screen.queryByRole("button")).toBeNull();
    expect(screen.getAllByText(LONG)).toHaveLength(2);
  });

  it("모양: 접힌 줄은 한 줄(넘치면 …), 펼치면 줄바꿈", () => {
    expect(ruleOf(".act-fold-t")).toMatch(/white-space:\s*nowrap/);
    expect(ruleOf(".act-fold-t")).toMatch(/text-overflow:\s*ellipsis/);
    expect(ruleOf(".act-fold-t")).toMatch(/min-width:\s*0/);
    expect(ruleOf(".act-fold.open .act-fold-t")).toMatch(/white-space:\s*normal/);
  });
});
