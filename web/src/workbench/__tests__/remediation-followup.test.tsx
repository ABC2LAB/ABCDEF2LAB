import "@testing-library/jest-dom/vitest";

import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("@/lib/diagnosis/api", async (original) => ({
  ...(await original<typeof import("@/lib/diagnosis/api")>()),
  apiFetch: vi.fn(),
}));
vi.mock("../live/remediationFollowup", async (original) => {
  const real = await original<typeof import("../live/remediationFollowup")>();
  return { ...real, readFollowup: vi.fn(real.readFollowup), saveFollowupReview: vi.fn(real.saveFollowupReview) };
});

import { ApiError, apiFetch } from "@/lib/diagnosis/api";
import type { URLRunSummary } from "@/lib/diagnosis/diagnosis-runs";
import type { RemediationEntry } from "@/lib/diagnosis/remediation";

import * as fu from "../live/remediationFollowup";
import { evidenceFor, parseFollowup } from "../live/remediationFollowup";
import { resetUrlRuns, useUrlRuns } from "../live/urlRunList";
import { type Shell, ShellContext } from "../shell";
import { useReportFollowup } from "../views/live/remediationFollowupView";
import s from "../workbench.module.css";

const noop = () => undefined;
/** 받은 응답이 화면 상태로 들어갈 때까지 한 번 기다린다 */
const settle = () => act(() => new Promise((r) => setTimeout(r, 0)));
const shell: Shell = {
  route: "report",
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

const D = (c: string) => c.repeat(64);
// 서버 응답 모양(server/remediation_followup.go) — 합성 값만
const obs = (over: Record<string, unknown> = {}) => ({
  method: "GET",
  path: "/api/orders/{id}",
  matching_original_entries: ["entry-1"],
  vuln_class: "idor",
  step_id: "step-1",
  binding_digest: D("b"),
  number: 3,
  http_status: 200,
  reviewable: true,
  ...over,
});
const item = (over: Record<string, unknown> = {}) => ({
  entry_id: "entry-1",
  record_id: "11",
  title: "다른 계정 주문 조회",
  original_observation: "계정 B 로 계정 A 의 주문을 읽음",
  criteria: ["계정 B 로 계정 A 주문을 읽으면 403"],
  original_digest: D("a"),
  requested_changes: ["주문 조회에 소유자 검사 추가"],
  original_requests: [{ method: "GET", path: "/api/orders/{id}", vuln_class: "idor" }],
  result: "inconclusive",
  reason: "no_linked_review",
  ...over,
});
const run = (task: string | undefined, over: Record<string, unknown> = {}) => ({
  ...(task ? { task_id: task } : {}),
  state: task ? "completed" : "not_linked",
  started: !!task,
  result_ready: !!task,
  results_state: task ? "available" : "not_linked",
  confirmed_excluded_paths: null,
  unresolved_entries: 0,
  ...over,
});
const page = (current?: string, over: Record<string, unknown> = {}) => ({
  source_task: "42",
  target_id: "target-1",
  target_url: "https://app.test",
  previous_excluded_paths: null,
  current_scope: {
    state: "review_required",
    paths: ["/api"],
    methods: ["GET"],
    request_budget: 100,
    expires_at: "2026-12-01T00:00:00Z",
  },
  items: [item(), item({ entry_id: "entry-2", record_id: "12", title: "관리자 화면 열람", original_requests: [] })],
  current: run(
    current,
    current ? { findings: [{ entry_id: "f-1", title: "주문 IDOR", outcome: "suspected", observations: [obs()] }] } : {},
  ),
  general: run(current),
  additional: [],
  ...over,
});

afterEach(() => {
  cleanup();
  resetUrlRuns();
});
beforeEach(() => {
  vi.mocked(apiFetch).mockReset();
  vi.mocked(fu.readFollowup).mockReset();
  vi.mocked(fu.saveFollowupReview).mockReset();
});

describe("이행점검 파서 · 조회", () => {
  it("빈 Go 슬라이스(null)는 빈 목록으로, 다른 원래 작업 · 모르는 결과는 받지 않는다", () => {
    const p = parseFollowup(
      page(undefined, {
        current_scope: { ...page().current_scope, paths: null, methods: null },
        items: [item({ criteria: null })],
      }),
      "42",
    );
    expect(p.current_scope.paths).toEqual([]);
    expect(p.items[0].criteria).toEqual([]);
    expect(p.current.findings).toEqual([]);
    expect(() => parseFollowup(page(), "43")).toThrow();
    expect(() => parseFollowup(page(undefined, { items: [item({ result: "safe" })] }), "42")).toThrow();
  });

  it("관찰 경로는 E② 요청 대상 원문(질의 포함) 상한 2048자까지 받는다", () => {
    const target = `/api/search?q=${"a".repeat(2048 - "/api/search?q=".length)}`;
    const p = parseFollowup(
      page("77", {
        current: run("77", {
          findings: [{ entry_id: "f-1", title: "검색", outcome: "suspected", observations: [obs({ path: target })] }],
        }),
      }),
      "42",
    );
    expect(p.current.findings[0].observations[0].path).toBe(target);
    const over = `${target}a`;
    expect(() =>
      parseFollowup(
        page("77", {
          current: run("77", {
            findings: [{ entry_id: "f-1", title: "검색", outcome: "suspected", observations: [obs({ path: over })] }],
          }),
        }),
        "42",
      ),
    ).toThrow();
  });

  it("판정 근거: 판정 가능하고 원래 요청과 메서드 · 경로 · 유형이 모두 같은 관찰만(계약)", () => {
    const p = parseFollowup(
      page("50", {
        current: run("50", {
          findings: [
            {
              entry_id: "f-1",
              title: "주문",
              outcome: "suspected",
              observations: [
                obs(),
                obs({ step_id: "s-2", reviewable: false }),
                obs({ step_id: "s-3", method: "POST", matching_original_entries: [] }),
                obs({ step_id: "s-4", vuln_class: "bola", matching_original_entries: [] }),
                obs({ step_id: "s-5", matching_original_entries: [] }),
                obs({ step_id: "s-6", matching_original_entries: [] }),
              ],
            },
          ],
        }),
      }),
      "42",
    );
    expect(evidenceFor(p.items[0], p.current).map((e) => e.obs.step_id)).toEqual(["step-1"]);
    expect(evidenceFor(p.items[1], p.current)).toEqual([]);
  });

  it("조회는 원래 작업 경로에 후속 회차를 붙이고, 저장은 PUT ?current_task= 로만", async () => {
    const { readFollowup, saveFollowupReview } =
      await vi.importActual<typeof import("../live/remediationFollowup")>("../live/remediationFollowup");
    vi.mocked(apiFetch).mockResolvedValue(page("50"));
    await readFollowup("42");
    await readFollowup("42", "50", "50");
    const edit = {
      entry_id: "entry-1",
      record_id: "11",
      original_digest: D("a"),
      outcome: "inconclusive" as const,
      reason: "insufficient_evidence" as const,
      conditions_comparable: false,
      all_criteria_met: false,
      expected_revision: 0,
    };
    await saveFollowupReview("42", "50", edit);
    const calls = vi.mocked(apiFetch).mock.calls;
    expect(calls[0][0]).toBe("/api/tasks/42/remediation-followup");
    expect(calls[1][0]).toBe("/api/tasks/42/remediation-followup?current_task=50&general_task=50");
    expect(calls[2][0]).toBe("/api/tasks/42/remediation-followup?current_task=50");
    expect(calls[2][1]).toMatchObject({ method: "PUT", body: JSON.stringify(edit) });
    await expect(readFollowup("42", "x")).rejects.toThrow();
  });
});

const summary = (task: string, over: Partial<URLRunSummary> = {}): URLRunSummary => ({
  id: `job-${task}`,
  revision: 3,
  state: "completed",
  phase: "report",
  task_id: task,
  started: true,
  drain_complete: true,
  finished_at: "2026-11-20T03:00:00Z",
  result_ready: true,
  report_available: true,
  approval_status: "not_revalidated",
  action_required: false,
  ...over,
});

// 원래 보고서의 취약점(위험도 · 원래 판정을 표에 붙인다) — entry-1 만 있다
const ENTRIES = [
  {
    entry_id: "finding-1",
    title: "다른 계정 주문 조회",
    outcome: "confirmed",
    verification: "stored_verification",
    status: "completed",
    severity: "high",
    source_digest: D("1"),
    evidence_digest: D("2"),
    evidence_version: 1,
    observed_at: "2026-11-19T01:00:00Z",
  } as unknown as RemediationEntry,
];
function Harness() {
  const f = useReportFollowup("42", true, true, noop, ENTRIES);
  return (
    <ShellContext.Provider value={shell}>
      <p>{`탭 수 ${f.count ?? "없음"}`}</p>
      <div role="tabpanel" aria-label="이행점검">
        {f.body}
      </div>
      <aside aria-label="이행점검 상세">{f.panel}</aside>
    </ShellContext.Provider>
  );
}

describe("보고서 이행점검 탭 (사용자 11/26 — 원래 보고서에서 뒤에 돌린 점검의 판정 결과)", () => {
  function seedRuns() {
    useUrlRuns.setState({
      owner: "o",
      page: {
        snapshot: D("c"),
        limit: 25,
        more: false,
        runs: [
          summary("40"), // 원래보다 앞 회차 — 묻지 않음
          summary("50", { display_name: "주문 API 다시 점검(지난 회차)" }),
          summary("55", { state: "running", result_ready: false, report_available: false }), // 진행 중 — 묻지 않음
          summary("60"), // 다른 대상 — 서버가 409
        ],
      },
    });
  }
  function serve() {
    vi.mocked(fu.readFollowup).mockImplementation(async (source, current) => {
      if (!current) return parseFollowup(page(), source);
      if (current === "60") throw new ApiError(409, "HTTP 409");
      return parseFollowup(page(current), source);
    });
  }

  it("같은 대상의 뒤 끝난 점검과 비교하고(다른 대상 409 는 뺌), 종결 막대와 조치별 표를 보인다(사용자 11/30)", async () => {
    seedRuns();
    // 첫 조치는 원래 보고서의 확정 취약점(finding-1)
    const mine = (current?: string) =>
      page(current, {
        items: [
          item({ entry_id: "finding-1" }),
          item({ entry_id: "entry-2", record_id: "12", title: "관리자 화면 열람", original_requests: [] }),
        ],
      });
    vi.mocked(fu.readFollowup).mockImplementation(async (source, current) => {
      if (!current) return parseFollowup(mine(), source);
      if (current === "60") throw new ApiError(409, "HTTP 409");
      return parseFollowup(mine(current), source);
    });
    render(<Harness />);
    const close = await screen.findByRole("region", { name: "종결 현황" });
    // 고르는 칸 없이 비교한다: #60 은 다른 대상(409)이라 빠지고 #50 과 비교(사용자 12/15)
    expect(screen.queryByRole("combobox", { name: "비교할 회차" })).toBeNull();
    // 막대 위엔 비교한 점검의 주소만: 괄호 붙은 점검 이름, 회차 번호는 쓰지 않는다(사용자 12/15)
    expect(close).toHaveTextContent("app.test");
    expect(close).not.toHaveTextContent("주문 API 다시 점검");
    expect(close).not.toHaveTextContent("(");
    expect(close).not.toHaveTextContent("비교 회차");
    const asked = vi.mocked(fu.readFollowup).mock.calls.map((c) => c[1] ?? null);
    expect(asked.sort()).toEqual(["50", "60", null]);
    // 위 줄의 '조치 n개'는 뺐다(사용자 12/15)
    expect(screen.queryAllByText(/조치 \d+개/)).toHaveLength(0);
    // 종결 막대: 해결 / 전체 = %, 네 칸 범례(아직 판정하지 않은 조치는 '미점검'). 이름은 OFFen 처럼 쉬운 말(사용자 12/15)
    // 제목 '종결 현황', % 옆 '종결', '조치 n건 기준'은 뺐다(사용자 12/15 — 조치 수는 아래 '전체 n')
    expect(close).not.toHaveTextContent("건 기준");
    expect(close).not.toHaveTextContent("종결");
    expect(within(close).getByText("0%")).toBeInTheDocument();
    for (const [k, n] of [
      ["해결", 0],
      ["미해결", 0],
      ["판단보류", 0],
      ["미점검", 2],
    ] as const)
      expect(within(close).getByText(k).closest("li")).toHaveTextContent(`${k}${n}`);
    // 숫자 칸마다 결과 아이콘(색만으로 말하지 않게, 12/15) — 표 결과 딱지, 판정 단추와 같은 모양
    for (const k of ["해결", "미해결", "판단보류", "미점검"])
      expect(within(close).getByText(k).closest("li")?.querySelector(`.${s["fu-sic"]} svg`)).not.toBeNull();
    // 이름은 해결 / 미해결 / 판단보류(사용자 12/15) — 앞의 두 판 이름은 남지 않는다
    for (const old of ["수정 확인", "다시 관찰됨", "판정 전", "조치 확인", "여전히 취약", "확인 불가"])
      expect(close).not.toHaveTextContent(old);
    // 조치별 표: 위험도 · 취약점 · 이행점검 결과 · 판정 근거 · 원래 판정, 위험도 높은 순
    const table = screen.getByRole("region", { name: "조치별 이행점검 결과" });
    const rows = within(table).getAllByRole("button");
    expect(rows).toHaveLength(2);
    expect(rows[0]).toHaveTextContent(/높음.*다른 계정 주문 조회.*GET \/api\/orders\/\{id\}.*미점검/);
    expect(rows[0]).toHaveTextContent("확정");
    // 위험도 딱지는 보고서 목록처럼 칸을 채우는 자리(.fu-sevc > .sev) — 높음 · 위험도 미평가가 같은 폭 · 자리(사용자 11/30)
    expect(rows[0]?.querySelector(`.${s["fu-sevc"]} > .${s.sev}`)).toHaveTextContent("높음");
    // OFFen 처럼: 미점검은 딱지 없이 글자만, 판정은 보고서 목록과 같은 판정 딱지, 줄 끝 ›(사용자 12/15)
    expect(within(rows[0] as HTMLElement).getByText("미점검")).not.toHaveClass(s.tag);
    expect(within(rows[0] as HTMLElement).getByText("확정")).toHaveClass(s.vd);
    expect(rows[0]?.querySelector(`.${s["fu-go"]}`)).not.toBeNull();
    // 시연 화면 다듬기(12/15): 결과, 판정 칸은 딱지가 칸을 채우는 칸, 경로 줄은 옅은 글자, 요약 칸 제목(주소)은 굵게
    expect(within(rows[0] as HTMLElement).getByText("미점검").parentElement).toHaveClass(s["fu-cc"]);
    expect(within(rows[0] as HTMLElement).getByText("확정").parentElement).toHaveClass(s["fu-cc"]);
    expect(within(rows[0] as HTMLElement).getByText("GET /api/orders/{id}")).toHaveClass(s["fu-path"]);
    expect(within(close).getByText("app.test")).toHaveClass(s["fu-close-t"]);
    // 원래 보고서에 없는 조치는 위험도 · 원래 판정 '—'
    expect(rows[1]).toHaveTextContent(/—.*관리자 화면 열람/);
    // 아직 판정하지 않은 조치도 근거 칸을 '—'로 두지 않고 '미판정'(사용자 12/15, 처음엔 '아직 판정하지 않음')
    expect(rows[0]).toHaveTextContent(/미점검.*미판정/);
    expect(within(table).getAllByText("미판정")).toHaveLength(2);
    expect(table).not.toHaveTextContent("아직 판정하지 않음");
    // 머리 칸 이름은 '이행점검'만, 판정 근거 칸도 머리 칸과 함께 가운데(사용자 12/15)
    const head = table.querySelector(`.${s["fu-th"]}`);
    expect([...(head?.children ?? [])].map((c) => c.textContent)).toEqual([
      "위험도",
      "취약점",
      "이행점검",
      "판정 근거",
      "판정",
      "",
    ]);
    expect(within(head as HTMLElement).getByText("판정 근거")).toHaveClass(s["fu-thc"]);
    for (const cell of within(table).getAllByText("미판정")) expect(cell).toHaveClass(s["fu-cc"]);
    // 표 머리는 '원래 판정' 대신 '판정'(사용자 12/15)
    expect(within(table).getByText("판정")).toBeInTheDocument();
    expect(within(table).queryByText("원래 판정")).toBeNull();
    // '추가 발견' 칸은 뺐다(사용자 12/15 — 뒤 점검의 다른 발견은 그 점검 보고서에서 본다)
    expect(screen.queryByText(/추가 발견/)).toBeNull();
  });

  it("뒤 끝난 점검이 여럿이면 고르지 않고 가장 최근 회차와 비교한다(사용자 12/15)", async () => {
    useUrlRuns.setState({
      owner: "o",
      page: { snapshot: D("c"), limit: 25, more: false, runs: [summary("50"), summary("60")] },
    });
    // #60(가장 최근)에서만 첫 조치가 해결 — 그 회차와 비교하면 범례 '해결 1'
    vi.mocked(fu.readFollowup).mockImplementation(async (source, current) =>
      parseFollowup(
        current === "60"
          ? page(current, {
              items: [
                item({ result: "fixed", reason: undefined }),
                item({ entry_id: "entry-2", record_id: "12", title: "관리자 화면 열람", original_requests: [] }),
              ],
            })
          : page(current),
        source,
      ),
    );
    render(<Harness />);
    const close = await screen.findByRole("region", { name: "종결 현황" });
    await waitFor(() => expect(within(close).getByText("해결").closest("li")).toHaveTextContent("해결1"));
    expect(screen.queryByRole("combobox", { name: "비교할 회차" })).toBeNull();
  });

  it("결과 드롭다운으로 거르고 취약점 이름, 경로로 찾는다(사용자 11/30, 12/15 드롭다운)", async () => {
    seedRuns();
    vi.mocked(fu.readFollowup).mockImplementation(async (source, current) => {
      if (!current) return parseFollowup(page(), source);
      if (current === "60") throw new ApiError(409, "HTTP 409");
      return parseFollowup(
        page(current, {
          items: [
            item({
              result: "reproduced",
              reason: undefined,
              review: {
                reviewer: "op",
                revision: 1,
                reviewed_at: "2026-11-21T01:00:00Z",
                evidence_entry_id: "f-1",
                step_id: "step-1",
                binding_digest: D("b"),
              },
            }),
            item({
              entry_id: "entry-2",
              record_id: "12",
              title: "관리자 화면 열람",
              original_requests: [],
              reason: "insufficient_evidence",
            }),
          ],
        }),
        source,
      );
    });
    render(<Harness />);
    const table = await screen.findByRole("region", { name: "조치별 이행점검 결과" });
    await waitFor(() => expect(within(table).getAllByRole("button")).toHaveLength(2));
    // 저장된 판정은 근거 칸에 담당자 / 시각(판본은 패널에만, 사용자 12/15), 자동으로 정해진 판단보류는 까닭
    expect(within(table).getByRole("button", { name: /다른 계정 주문 조회/ })).toHaveTextContent(
      /미해결.*op \/ \d\d\/\d\d \d\d:\d\d/,
    );
    expect(within(table).getByRole("button", { name: /관리자 화면 열람/ })).toHaveTextContent(/판단보류.*증거 부족/);
    // 판단보류 딱지는 OFFen '판정 불가'처럼 주황(사용자 12/15)
    expect(
      within(table)
        .getByRole("button", { name: /관리자 화면 열람/ })
        .querySelector(`.${s.tag}`),
    ).toHaveClass(s.ap);
    // 종결은 해결만 센다 — 미해결, 판단보류로 판정이 끝나도 닫힌 조치가 아니다
    expect(within(screen.getByRole("region", { name: "종결 현황" })).getByText("0%")).toBeInTheDocument();
    // 결과 거르기는 OFFen 처럼 드롭다운 하나(사용자 12/15), 수는 위 범례에만
    expect(screen.queryByRole("group", { name: "이행점검 결과 거르기" })).toBeNull();
    const pick = screen.getByRole("combobox", { name: "이행점검 결과 거르기" });
    expect(
      within(pick)
        .getAllByRole("option")
        .map((o) => o.textContent),
    ).toEqual(["전체", "해결", "미해결", "판단보류", "미점검"]);
    fireEvent.change(pick, { target: { value: "inconclusive" } });
    expect(within(table).getAllByRole("button")).toHaveLength(1);
    expect(within(table).getByRole("button")).toHaveTextContent("관리자 화면 열람");
    fireEvent.change(pick, { target: { value: "" } });
    fireEvent.change(screen.getByRole("searchbox", { name: "취약점 이름 / 경로 찾기" }), {
      target: { value: "/api/orders" },
    });
    expect(within(table).getAllByRole("button")).toHaveLength(1);
    expect(within(table).getByRole("button")).toHaveTextContent("다른 계정 주문 조회");
    fireEvent.change(screen.getByRole("searchbox", { name: "취약점 이름 / 경로 찾기" }), {
      target: { value: "없는 이름" },
    });
    expect(within(table).queryAllByRole("button")).toHaveLength(0);
    expect(table).toHaveTextContent("맞는 조치가 없어요");
  });

  it("조치를 고르기 전 오른쪽 패널은 제목, 안내 문장 없이 닫기만(사용자 12/14 '조치를 고르세요', 12/16 안내 문장 뺌)", async () => {
    seedRuns();
    serve();
    render(<Harness />);
    await screen.findByRole("region", { name: "종결 현황" });
    const panel = screen.getByRole("complementary", { name: "이행점검 상세" });
    expect(panel).not.toHaveTextContent("가운데 조치를 누르면");
    expect(panel).not.toHaveTextContent("조치를 고르세요");
    expect(within(panel).queryByRole("heading")).toBeNull();
    expect(within(panel).getByRole("button", { name: "이행점검 상세 닫기" })).toBeInTheDocument();
  });

  it("조치를 누르면 오른쪽 패널에서 근거 관찰, 조건 확인 뒤에만 '해결'을 저장하고, 저장 결과를 다시 그린다", async () => {
    seedRuns();
    serve();
    const savedPage = page("50", {
      items: [
        item({
          result: "fixed",
          reason: undefined,
          review: {
            evidence_entry_id: "f-1",
            step_id: "step-1",
            binding_digest: D("b"),
            reviewer: "운영자",
            revision: 1,
            reviewed_at: "2026-11-26T02:00:00Z",
          },
        }),
      ],
    });
    // 저장 응답엔 추가 발견(general)이 없어 화면이 같은 회차를 다시 읽는다 — 그 뒤로는 저장된 판정이 담긴 쪽
    let stored = false;
    vi.mocked(fu.saveFollowupReview).mockImplementation(async () => {
      stored = true;
      return parseFollowup({ ...savedPage, general: run(undefined) }, "42");
    });
    vi.mocked(fu.readFollowup).mockImplementation(async (source, current) => {
      if (!current) return parseFollowup(page(), source);
      if (current === "60") throw new ApiError(409, "HTTP 409");
      return parseFollowup(stored ? savedPage : page(current), source);
    });
    render(<Harness />);
    const items = await screen.findByRole("region", { name: "조치별 이행점검 결과" });
    fireEvent.click(within(items).getByRole("button", { name: /다른 계정 주문 조회/ }));
    const side = screen.getByRole("complementary", { name: "이행점검 상세" });
    expect(within(side).getByRole("heading", { name: "다른 계정 주문 조회" })).toBeInTheDocument();
    expect(within(side).getByText("주문 조회에 소유자 검사 추가")).toBeInTheDocument();
    // 머리 글은 '이행점검'만(회차 번호 뺌), 유형은 원래 요청 줄 끝이 아니라 따로, 결과 단추 셋은 결과 색(12/15)
    expect(within(side).getByText("이행점검")).toBeInTheDocument();
    expect(side).not.toHaveTextContent("후속 #");
    expect(within(side).getByText("GET /api/orders/{id}")).toBeInTheDocument();
    // 취약점 유형은 짧은 이름(사용자 12/15)
    expect(within(side).getByText("IDOR")).toBeInTheDocument();
    // 아래 칸 이름(사용자 12/15 '말 고쳐'): 처음 점검 / 관찰 내용 / 요청 / 검증 기준 / 조치 방법, '원래'를 되풀이하지 않는다
    expect(within(side).getByRole("heading", { name: "점검" })).toBeInTheDocument();
    expect(side).not.toHaveTextContent("처음 점검");
    // 판정 칸의 근거 관찰 고르기는 칸 이름 문장 없이(사용자 12/15), 이름은 화면 읽기용으로만 남는다
    expect(within(side).getByRole("group", { name: "근거 관찰" })).toBeInTheDocument();
    expect(side).not.toHaveTextContent("후속 점검에서 같은 요청");
    for (const k of ["관찰 내용", "요청", "검증 기준", "조치 방법"])
      expect(within(side).getByText(k)).toBeInTheDocument();
    for (const old of ["원래 조치", "요청한 변경"]) expect(side).not.toHaveTextContent(old);
    for (const [name, tone] of [
      ["해결", "fu-choice-fixed"],
      ["미해결", "fu-choice-reproduced"],
      ["판단보류", "fu-choice-inconclusive"],
    ] as const)
      expect(within(side).getByRole("radio", { name }).closest("label")).toHaveClass(s[tone]);
    // 패널 글은 낱말 중간에서 꺾지 않는 칸(12/15)
    expect(within(side).getByRole("region", { name: "이행점검 다른 계정 주문 조회" })).toHaveClass(s["fu-panel"]);
    const save = within(side).getByRole("button", { name: "판정 저장" });
    expect(save).toBeDisabled(); // 결과를 미리 고르지 않는다
    fireEvent.click(within(side).getByRole("radio", { name: "해결" }));
    expect(within(side).getByRole("radio", { name: /#3 GET \/api\/orders\/\{id\} \/ 200/ })).toBeChecked();
    expect(save).toBeDisabled();
    fireEvent.click(within(side).getByRole("checkbox", { name: /조건이 원래 관찰과 같아요/ }));
    expect(save).toBeDisabled();
    fireEvent.click(within(side).getByRole("checkbox", { name: /검증 기준을 모두 만족해요/ }));
    expect(save).toBeEnabled();
    fireEvent.click(save);
    await waitFor(() => expect(fu.saveFollowupReview).toHaveBeenCalledTimes(1));
    expect(vi.mocked(fu.saveFollowupReview).mock.calls[0]).toEqual([
      "42",
      "50",
      {
        entry_id: "entry-1",
        record_id: "11",
        original_digest: D("a"),
        evidence_entry_id: "f-1",
        step_id: "step-1",
        binding_digest: D("b"),
        outcome: "fixed",
        conditions_comparable: true,
        all_criteria_met: true,
        expected_revision: 0,
      },
    ]);
    expect(await within(items).findByText(/운영자 \/ \d\d\/\d\d \d\d:\d\d/)).toBeInTheDocument();
    expect(items).not.toHaveTextContent("판본");
    // 패널 '마지막 판정'도 판본 번호 없이 담당자 / 시각(12/15)
    expect(await within(side).findByText(/^운영자 \/ \d\d\/\d\d \d\d:\d\d$/)).toBeInTheDocument();
    expect(side).not.toHaveTextContent("판본");
    const close = screen.getByRole("region", { name: "종결 현황" });
    expect(within(close).getByText("해결").closest("li")).toHaveTextContent("해결1");
    // 저장된 쪽은 조치 하나(해결)라 100% 종결
    expect(within(close).getByText("100%")).toBeInTheDocument();
    expect(vi.mocked(fu.readFollowup).mock.calls.at(-1)).toEqual(["42", "50", "50"]);
  });

  it("같은 요청 관찰이 없으면 '판단보류'만 이유와 함께, 근거가 바뀌어 409 면 저장하지 않았다고 알린다", async () => {
    seedRuns();
    serve();
    vi.mocked(fu.saveFollowupReview).mockRejectedValue(new ApiError(409, "HTTP 409"));
    render(<Harness />);
    const items = await screen.findByRole("region", { name: "조치별 이행점검 결과" });
    fireEvent.click(within(items).getByRole("button", { name: /관리자 화면 열람/ }));
    const side = screen.getByRole("complementary", { name: "이행점검 상세" });
    // 아직 판정하지 않은 조치는 패널 '지금 결과'도 표와 같은 '미점검'(서버 값 inconclusive 를 '판단보류'로 보이지 않는다)
    const now = within(side).getByRole("heading", { name: "지금 결과" }).parentElement as HTMLElement;
    expect(now).toHaveTextContent("미점검");
    expect(now).not.toHaveTextContent("판단보류");
    expect(within(side).getByRole("radio", { name: "해결" })).toBeDisabled();
    expect(within(side).getByRole("radio", { name: "미해결" })).toBeDisabled();
    fireEvent.click(within(side).getByRole("radio", { name: "판단보류" }));
    fireEvent.change(within(side).getByRole("combobox"), { target: { value: "outside_scope" } });
    fireEvent.click(within(side).getByRole("button", { name: "판정 저장" }));
    expect(await within(side).findByRole("alert")).toHaveTextContent(/바뀌어 저장하지 않았어요/);
    expect(vi.mocked(fu.saveFollowupReview).mock.calls[0][2]).toMatchObject({
      entry_id: "entry-2",
      outcome: "inconclusive",
      reason: "outside_scope",
      conditions_comparable: false,
      all_criteria_met: false,
    });
    expect(vi.mocked(fu.saveFollowupReview).mock.calls[0][2]).not.toHaveProperty("step_id");
  });

  it("대상 승인이 만료되면 판정 저장을 막고 까닭을 적는다", async () => {
    seedRuns();
    vi.mocked(fu.readFollowup).mockImplementation(async (source, current) => {
      if (current === "60") throw new ApiError(409, "HTTP 409");
      return parseFollowup(page(current, { current_scope: { ...page().current_scope, state: "expired" } }), source);
    });
    render(<Harness />);
    const items = await screen.findByRole("region", { name: "조치별 이행점검 결과" });
    fireEvent.click(within(items).getByRole("button", { name: /관리자 화면 열람/ }));
    const side = screen.getByRole("complementary", { name: "이행점검 상세" });
    expect(within(side).getByText(/대상 승인 만료 — 지금은 판정을 저장할 수 없어요/)).toBeInTheDocument();
    fireEvent.click(within(side).getByRole("radio", { name: "판단보류" }));
    expect(within(side).getByRole("button", { name: "판정 저장" })).toBeDisabled();
  });

  it("탭은 늘 있다: 조치 0개·404만 빈 안내, 409·계약 오류는 읽기 실패를 보인다", async () => {
    seedRuns();
    vi.mocked(fu.readFollowup).mockResolvedValue(parseFollowup(page(), "42"));
    const first = render(<Harness />);
    expect(await screen.findByText(`탭 수 ${page().items.length}`)).toBeInTheDocument();
    first.unmount();
    useUrlRuns.setState({ owner: "o", page: { snapshot: D("c"), limit: 25, more: false, runs: [] } });
    const lone = render(<Harness />);
    expect(await screen.findByText(/이 대상으로 뒤에 돌린 점검이 없어요/)).toBeInTheDocument();
    lone.unmount();
    seedRuns();
    const EMPTY = "이행점검 대상에 넣은 취약점이 없어요. 취약점 상세의 [점검]으로 넣을 수 있어요.";
    vi.mocked(fu.readFollowup).mockClear();
    vi.mocked(fu.readFollowup).mockResolvedValue(parseFollowup(page(undefined, { items: [] }), "42"));
    const second = render(<Harness />);
    expect(await screen.findByText(EMPTY)).toBeInTheDocument();
    // 조치가 0개면 탭 수 0, 뒤 회차는 묻지 않는다(원래 작업 한 번만 읽음)
    expect(screen.getByText("탭 수 0")).toBeInTheDocument();
    await settle();
    expect(vi.mocked(fu.readFollowup).mock.calls.every(([, current]) => !current)).toBe(true);
    second.unmount();
    vi.mocked(fu.readFollowup).mockRejectedValue(new ApiError(404, "HTTP 404"));
    const missing = render(<Harness />);
    expect(await screen.findByText(EMPTY)).toBeInTheDocument();
    expect(screen.getByText("탭 수 없음")).toBeInTheDocument();
    missing.unmount();
    for (const error of [
      new ApiError(409, "HTTP 409"),
      new ApiError(422, "invalid_contract"),
      new ApiError(503, "HTTP 503"),
    ]) {
      vi.mocked(fu.readFollowup).mockRejectedValue(error);
      const failed = render(<Harness />);
      expect(await screen.findByText(`이행점검 정보를 읽지 못했어요 (HTTP ${error.status}).`)).toBeInTheDocument();
      expect(screen.queryByText(EMPTY)).toBeNull();
      expect(screen.getByText("탭 수 없음")).toBeInTheDocument();
      failed.unmount();
    }
  });
});
