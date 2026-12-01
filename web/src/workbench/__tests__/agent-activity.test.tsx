import "@testing-library/jest-dom/vitest";

import { describe, expect, it, vi } from "vitest";

vi.mock("@/lib/diagnosis/api", async (orig) => ({
  ...(await orig<typeof import("@/lib/diagnosis/api")>()),
  apiFetch: vi.fn(),
}));

import * as teamApi from "@/lib/diagnosis/api";

import { fetchActivity, type LiveActivity } from "../live/api";
import { ACTIVITY_KIND_LABEL } from "../live/map";
import { sessionsOf, shownActivity, summaryText, whoText } from "../views/live/AgentActivity";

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
      row({ seq: 8, worker: "work#2", intent_id: "32", kind: "result", is_error: true }),
      // 결과 뒤에 같은 의도가 다시 움직이면 진행 중으로 돌아간다(다른 작업자가 이어받아도 같은 세션)
      row({ seq: 9, worker: "work#4", intent_id: "31", kind: "tool_use" }),
    ];
    const titles: Record<string, string> = { "31": "주문 조회 소유자 확인", "32": "  " };
    const got = sessionsOf(rows, (id) => titles[id]);
    expect(got.map((x) => [x.key, x.label, x.intent, x.who, x.state, x.rows.map((r) => r.seq), x.last])).toEqual([
      ["planner", "계획", null, null, "none", [1], 1],
      ["system", "시스템", null, null, "none", [3], 3],
      // 작업 세션은 최근에 움직인 것이 위. 토큰 사용량 행(seq 5)은 세션 줄에 없다
      ["intent:31", "주문 조회 소유자 확인", "31", "작업자 4", "run", [2, 6, 9], 9],
      ["intent:32", "의도 #32", "32", "작업자 2", "error", [4, 8], 8],
      ["worker:work#3", "작업자 3", null, "작업자 3", "run", [7], 7],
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
