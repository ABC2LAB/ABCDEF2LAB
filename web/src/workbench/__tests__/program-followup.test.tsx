import "@testing-library/jest-dom/vitest";

import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { readFileSync } from "node:fs";
import { resolve } from "node:path";

vi.mock("@/lib/diagnosis/api", async (original) => ({
  ...(await original<typeof import("@/lib/diagnosis/api")>()),
  apiFetch: vi.fn(),
}));
vi.mock("../live/remediationFollowup", async (original) => {
  const real = await original<typeof import("../live/remediationFollowup")>();
  return { ...real, readFollowup: vi.fn(real.readFollowup) };
});

import { ApiError, apiFetch } from "@/lib/diagnosis/api";
import type { URLRunSummary } from "@/lib/diagnosis/diagnosis-runs";
import type { ProductRemediationEntry, RemediationEntry } from "@/lib/diagnosis/remediation";

import {
  createProgramFollowup,
  decideProgramFollowup,
  listProgramFollowups,
  newProgramKey,
  parseProgramRequest,
  parseProgramRequests,
  planProgramFollowup,
  programErrorText,
  programReasonText,
  programResultFor,
} from "../live/programFollowup";
import * as fu from "../live/remediationFollowup";
import { parseFollowup } from "../live/remediationFollowup";
import { resetUrlRuns, useUrlRuns } from "../live/urlRunList";
import { type Shell, ShellContext } from "../shell";
import { useReportFollowup } from "../views/live/remediationFollowupView";
import s from "../workbench.module.css";

const noop = () => undefined;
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
const BASE = "/api/product/tasks/42/remediation-followups";
// 서버 키 규칙(db/remediation_followup_store.go followupRequestKeyPattern)
const SERVER_KEY = /^[A-Za-z0-9][A-Za-z0-9._-]{7,127}$/;

// 프로그램 재현 요청(db.FollowupRequest JSON) — 합성 값만
const PLAN = { plan_digest: D("e"), scope_digest: D("f"), max_requests: 10, request_timeout_ms: 10000 };
const request = (state: string, over: Record<string, unknown> = {}) => ({
  id: 3,
  source_task: 42,
  requester: "ARTEX",
  request_key: "prog-key-0001",
  requested_at: "2026-12-03T01:00:00Z",
  items: [{ record_id: 21, entry_id: "product-verdict-7", original_digest: D("a") }],
  latest: { step: 2, state, reason: state, at: "2026-12-03T01:01:00Z" },
  ...over,
});

// 이행점검 조치(서버 remediation-followup 응답) — 하나는 E③ 확정(프로그램 재현 입력), 하나는 일반 발견
const fitem = (over: Record<string, unknown> = {}) => ({
  entry_id: "product-verdict-7",
  record_id: "21",
  title: "다른 계정 주문 조회",
  original_observation: "계정 B 로 계정 A 의 주문을 읽음",
  criteria: [],
  original_digest: D("a"),
  requested_changes: [],
  original_requests: [{ method: "GET", path: "/api/orders/{id}", vuln_class: "idor" }],
  result: "inconclusive",
  reason: "no_linked_review",
  ...over,
});
const run = (task?: string) => ({
  ...(task ? { task_id: task } : {}),
  state: task ? "completed" : "not_linked",
  started: !!task,
  result_ready: !!task,
  results_state: task ? "available" : "not_linked",
  unresolved_entries: 0,
});
const page = (current?: string) => ({
  source_task: "42",
  target_id: "target-1",
  target_url: "https://app.test",
  current_scope: {
    state: "review_required",
    paths: ["/api"],
    methods: ["GET"],
    request_budget: 100,
    expires_at: "2099-01-01T00:00:00Z",
  },
  items: [fitem(), fitem({ entry_id: "finding-2", record_id: "22", title: "검색어 반사", original_requests: [] })],
  current: run(current),
  general: run(current),
  additional: [],
});
const summary = (task: string): URLRunSummary =>
  ({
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
  }) as unknown as URLRunSummary;
const ENTRIES: RemediationEntry[] = [];
const CANDIDATE_ENTRY = {
  entry_id: "candidate-8",
  title: "후보 조회",
  outcome: "confirmed",
  verification: "manual",
  status: "completed",
} as RemediationEntry;
const PRODUCT_ENTRIES = [
  {
    entry_id: "product-verdict-7",
    title: "제품 확정 원본 제목",
    vuln_class: "bola",
    outcome: "confirmed",
  } as ProductRemediationEntry,
];

function Harness({
  entries = ENTRIES,
  productEntries = PRODUCT_ENTRIES,
  remediationReady = true,
  remediationFailed = false,
}: {
  entries?: readonly RemediationEntry[];
  productEntries?: readonly ProductRemediationEntry[];
  remediationReady?: boolean;
  remediationFailed?: boolean;
}) {
  const f = useReportFollowup(
    "42",
    true,
    true,
    noop,
    remediationReady ? entries : undefined,
    remediationReady ? productEntries : undefined,
    remediationFailed,
  );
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

/** apiFetch 를 경로 · 메서드로 나눠 돌려준다. list 는 매번 지금 값을 읽는다 */
function serve(routes: {
  list: () => unknown;
  create?: () => unknown;
  plan?: () => unknown;
  approve?: () => unknown;
  reject?: () => unknown;
  cancel?: () => unknown;
}) {
  vi.mocked(apiFetch).mockImplementation(async (path: string, init?: RequestInit) => {
    const p = String(path);
    const post = init?.method === "POST";
    if (p === BASE && !post) return routes.list();
    if (p === BASE && post && routes.create) return routes.create();
    for (const action of ["plan", "approve", "reject", "cancel"] as const) {
      const h = routes[action];
      if (post && p.endsWith(`/${action}`) && h) return h();
    }
    throw new ApiError(500, `unexpected ${init?.method ?? "GET"} ${p}`);
  });
}
const posts = (suffix: string) =>
  vi.mocked(apiFetch).mock.calls.filter(([p, init]) => init?.method === "POST" && String(p).endsWith(suffix));

afterEach(() => {
  cleanup();
  resetUrlRuns();
});
beforeEach(() => {
  vi.mocked(apiFetch).mockReset();
  vi.mocked(fu.readFollowup).mockReset();
  vi.mocked(fu.readFollowup).mockImplementation(async (source, current) => parseFollowup(page(current), source));
});

describe("프로그램 재현 파서 · 조회", () => {
  it("빈 목록(null)은 빈 목록, 다른 작업 · 모르는 상태 · 모르는 결과 · 겹친 항목은 받지 않는다", () => {
    expect(parseProgramRequests(null, "42")).toEqual([]);
    const ok = parseProgramRequest(
      request("awaiting_approval", { plan: { ...PLAN, expires_at: "2099-01-01T00:00:00Z" } }),
      "42",
    );
    expect(ok.source_task).toBe("42");
    expect(ok.plan?.max_requests).toBe(10);
    for (const bad of [
      request("requested", { source_task: 41 }),
      request("paused"),
      request("requested", { items: [] }),
      request("requested", { items: [{ record_id: 21, entry_id: "finding-2", original_digest: D("a") }] }),
      request("requested", {
        items: [
          { record_id: 21, entry_id: "product-verdict-7", original_digest: D("a") },
          { record_id: 21, entry_id: "product-verdict-8", original_digest: D("b") },
        ],
      }),
      request("completed", {
        results: [{ position: 1, outcome: "maybe", reason: "x", completed_at: "2026-12-03T01:02:00Z" }],
      }),
      request("completed", {
        results: [{ position: 2, outcome: "fixed", reason: "cross_read_denied", completed_at: "2026-12-03T01:02:00Z" }],
      }),
    ])
      expect(() => parseProgramRequest(bad, "42")).toThrow(ApiError);
  });

  it("결과는 끝난 요청에서만 보인다(서버가 사건 · 결과를 따로 읽어 생기는 실행 중 + 결과 조합은 거부하지 않는다)", () => {
    const results = [
      { position: 1, outcome: "fixed", reason: "cross_read_denied", completed_at: "2026-12-03T01:02:00Z" },
    ];
    const running = parseProgramRequest(request("running", { results }), "42");
    expect(programResultFor(running, "product-verdict-7")).toBeNull();
    const done = parseProgramRequest(request("completed", { results }), "42");
    expect(programResultFor(done, "product-verdict-7")?.outcome).toBe("fixed");
    expect(programResultFor(done, "product-verdict-8")).toBeNull();
  });

  it("서버 FollowupRequest의 사건 이력·계획·결과 JSON을 읽고, 이력의 모르는 상태는 거부한다", () => {
    const events = [
      { step: 1, state: "requested", reason: "requested", at: "2026-12-01T00:00:00Z" },
      {
        step: 2,
        state: "awaiting_approval",
        reason: "awaiting_approval",
        plan_digest: D("b"),
        at: "2026-12-01T00:01:00Z",
      },
      {
        step: 3,
        state: "completed",
        reason: "completed",
        plan_digest: D("b"),
        approval_ref: "approval-synthetic",
        execution_task: 52,
        run_ref: "run-remediation-followup-17-synthetic",
        at: "2026-12-01T00:05:00Z",
      },
    ];
    const body = request("completed", {
      events,
      latest: events[2],
      plan: { ...PLAN, plan_digest: D("b"), expires_at: "2026-12-01T00:10:00Z" },
      results: [
        {
          position: 1,
          outcome: "fixed",
          reason: "cross_read_denied",
          rule_version: "remediation-followup-program/v1",
          evidence_digest: D("d"),
          audit_refs: [{ call_ref: "call_synthetic", attempt_ref: "attempt_synthetic" }],
          completed_at: "2026-12-01T00:05:00Z",
        },
      ],
    });
    const parsed = parseProgramRequest(body, "42");
    expect(parsed.events?.map((event) => event.state)).toEqual(["requested", "awaiting_approval", "completed"]);
    expect(parsed.plan?.plan_digest).toBe(D("b"));
    expect(programResultFor(parsed, "product-verdict-7")?.outcome).toBe("fixed");
    expect(() => parseProgramRequest({ ...body, events: [{ ...events[0], state: "paused" }] }, "42")).toThrow(ApiError);
  });

  it("목록 · 요청 · 계획 · 승인은 계약 경로로, 요청은 키와 선택, 결정은 본 계획 digest 를 보낸다", async () => {
    vi.mocked(apiFetch).mockResolvedValue(
      request("awaiting_approval", { plan: { ...PLAN, expires_at: "2099-01-01T00:00:00Z" } }),
    );
    const sel = [{ record_id: 21, entry_id: "product-verdict-7", original_digest: D("a") }];
    await createProgramFollowup("42", "prog-key-0001", sel);
    await planProgramFollowup("42", "prog-key-0001");
    await decideProgramFollowup("42", "prog-key-0001", "approve", D("e"));
    vi.mocked(apiFetch).mockResolvedValue([]);
    await listProgramFollowups("42");
    const calls = vi.mocked(apiFetch).mock.calls;
    expect(calls[0][0]).toBe(BASE);
    expect(calls[0][1]).toMatchObject({
      method: "POST",
      body: JSON.stringify({ request_id: "prog-key-0001", items: sel }),
    });
    expect(calls[1][0]).toBe(`${BASE}/prog-key-0001/plan`);
    expect(calls[1][1]?.body).toBeUndefined();
    expect(calls[2][0]).toBe(`${BASE}/prog-key-0001/approve`);
    expect(calls[2][1]).toMatchObject({ method: "POST", body: JSON.stringify({ plan_digest: D("e") }) });
    expect(calls[3][0]).toBe(BASE);
    expect(calls[3][1]?.method).toBeUndefined();
    await expect(planProgramFollowup("42", "../x")).rejects.toThrow(ApiError);
  });

  it("새 요청 키는 서버 키 규칙에 맞고, 사유 글은 v1 범위 · 승인 만료 재등록을 말한다(팀 결정 6B · 8B)", () => {
    expect(newProgramKey("product-verdict-7")).toMatch(SERVER_KEY);
    expect(newProgramKey("candidate-123456789012345678", Number.MAX_SAFE_INTEGER, 0.999999)).toMatch(SERVER_KEY);
    expect(programReasonText("original_request_unavailable")).toContain("표식 기반 확정과 읽기 기반(객체 조회) 확정만");
    // 객체 ID 글자 때문에 거절된 계획은 '기록 없음'과 다른 글이다
    expect(programReasonText("object_id_not_supported")).toContain("그대로 보낼 수 없는 글자");
    expect(programReasonText("object_id_not_supported")).not.toBe(programReasonText("original_request_unavailable"));
    expect(programErrorText(new ApiError(409, "object_id_not_supported"))).toContain("그대로 보낼 수 없는 글자");
    expect(programReasonText("scope_changed")).toMatch(/대상 승인 만료.*다시 등록/);
    expect(programReasonText("followup_execution_cancelled")).toBe(
      "후속 실행이 중지됐어요. 보내는 중이던 요청은 끊겨 결과를 알 수 없고, 다시 보내지 않아요",
    );
    expect(programReasonText("brand_new_reason")).toBe("brand_new_reason");
    // 인증 없이 열림 이행점검의 새 사유(결정안 unauthenticated-owner-data-decision §3-6)는 코드 그대로 보이지 않는다
    for (const code of [
      "anonymous_read_exposed",
      "cross_read_exposed_after_anonymous_denied",
      "anonymous_response_ambiguous",
    ]) {
      expect(programReasonText(code)).not.toBe(code);
    }
    // 문구는 '로그인 없이' 한 가지로, 다른 계정 문구와 같은 모양(재상 확인 12/10)
    expect(programReasonText("anonymous_read_exposed")).toBe("로그인 없이 원래 객체를 다시 조회하니 여전히 보여요");
    expect(programReasonText("cross_read_exposed_after_anonymous_denied")).toBe(
      "로그인 없이는 막혔지만 다른 계정으로 다시 조회하니 여전히 보여요",
    );
    expect(programReasonText("anonymous_response_ambiguous")).toBe("로그인 없는 조회 응답으로 판단할 수 없어요");
    expect(programErrorText(new ApiError(409, "followup_plan_changed"))).toContain("계획이 바뀌어");
    expect(programErrorText(new ApiError(503, "followup_execution_unavailable"))).toContain("다시 읽어 확인");
    expect(programErrorText(new ApiError(503, "brand_new_code"))).toBe(
      "프로그램 재현 요청이 실패했어요 (HTTP 503 / brand_new_code)",
    );
    expect(programErrorText(new ApiError(422, "invalid_contract"))).toContain("계약과 달라");
  });

  it("서버가 남기는 사유 · 오류 코드는 모두 사람이 읽는 글이 있다(코드가 화면에 그대로 찍히지 않게, #1107 이경준 리뷰)", () => {
    const read = (f: string) => readFileSync(resolve(process.cwd(), "..", f), "utf8");
    const all = (src: string, re: RegExp) => [...src.matchAll(re)].map((m) => m[1] as string);
    // API 고정 오류 코드
    const http = all(
      read("server/remediation_followup_execution_http.go"),
      /candidateVerificationError\(w, \d+, "([a-z][a-z0-9_]*)"\)/g,
    );
    // 사건 사유: API가 붙이는 운영자 결정 · 만료 · 실행 시작 · 끊김, 후속 실행기가 끝에 남기는 사유
    const events = [
      ...all(
        read("server/remediation_followup_execution_http.go"),
        /"(operator_[a-z_]+|approval_expired|execution_[a-z_]+)"/g,
      ),
      ...all(
        read("cmd/first-controlled-diagnosis/product_remediation_followup_execute_linux.go"),
        /"(followup_execution_[a-z_]+)"/g,
      ),
    ];
    // 결과 사유: DB 결과 표 CHECK 의 닫힌 목록
    const sql = read("db/remediation_followup_execution.sql");
    const check = sql.slice(sql.indexOf("outcome='fixed'"), sql.indexOf("audit_incomplete')))") + 30);
    const results = all(check, /'([a-z][a-z0-9_]+)'/g).filter(
      (c) => !["fixed", "reproduced", "inconclusive"].includes(c),
    );
    expect(http).toContain("followup_storage_unavailable");
    expect(events).toEqual(expect.arrayContaining(["followup_execution_timeout", "operator_cancelled"]));
    expect(results).toEqual(expect.arrayContaining(["cross_read_denied", "audit_incomplete"]));
    const missing = [...new Set([...http, ...events, ...results])].filter((c) => programReasonText(c) === c);
    // 화면이 계약 오류로 따로 읽는 코드만 뺀다
    expect(missing.filter((c) => c !== "invalid_contract")).toEqual([]);
  });
});

describe("이행점검 탭 '프로그램 재현' 칸 (팀 결정 3B — 담당자 판정과 별도)", () => {
  it("확정되지 않은 후보는 줄이 없고 대상 아님으로 센다", async () => {
    vi.mocked(fu.readFollowup).mockImplementation(async (source, current) =>
      parseFollowup({ ...page(current), items: [fitem({ entry_id: "candidate-8" })] }, source),
    );
    serve({ list: () => [] });
    const candidate = CANDIDATE_ENTRY;
    render(<Harness entries={[candidate]} productEntries={[]} />);
    const table = await screen.findByRole("region", { name: "프로그램 재현 조치" });
    await waitFor(() => expect(screen.getByText(/프로그램 재현 대상이 아닌 조치 1건/)).toBeInTheDocument());
    expect(within(table).queryByRole("button")).toBeNull();
  });

  it("선택 접근 검토 E③라도 확정 결과가 아니면 대상 아님으로 센다", async () => {
    vi.mocked(fu.readFollowup).mockImplementation(async (source, current) =>
      parseFollowup({ ...page(current), items: [fitem({ entry_id: "candidate-8" })] }, source),
    );
    serve({ list: () => [] });
    const candidate = { ...CANDIDATE_ENTRY, verification: "selected_access_review_e3", outcome: "review" };
    render(<Harness entries={[candidate]} productEntries={[]} />);
    const table = await screen.findByRole("region", { name: "프로그램 재현 조치" });
    await waitFor(() => expect(screen.getByText(/프로그램 재현 대상이 아닌 조치 1건/)).toBeInTheDocument());
    expect(within(table).queryByRole("button")).toBeNull();
  });

  it("선택 접근 검토 E③로 확정된 후보만 줄로 둔다", async () => {
    vi.mocked(fu.readFollowup).mockImplementation(async (source, current) =>
      parseFollowup({ ...page(current), items: [fitem({ entry_id: "candidate-8" })] }, source),
    );
    serve({ list: () => [] });
    const candidate = {
      ...CANDIDATE_ENTRY,
      verification: "selected_access_review_e3",
      outcome: "confirmed",
      source_load_failed: false,
    };
    render(<Harness entries={[candidate]} productEntries={[]} />);
    const table = await screen.findByRole("region", { name: "프로그램 재현 조치" });
    await waitFor(() => expect(within(table).getAllByRole("button")).toHaveLength(1));
    expect(within(table).getByRole("button")).toHaveTextContent("확정");
    // 판정은 위 담당자 표와 같은 판정 딱지, 줄 끝 ›(사용자 12/15, OFFen 이행점검처럼)
    expect(within(table).getByText("확정")).toHaveClass(s.vd);
    expect(within(table).getByRole("button").querySelector(`.${s["fu-go"]}`)).not.toBeNull();
    expect(screen.queryByText(/프로그램 재현 대상이 아닌 조치/)).toBeNull();
    // 표 머리는 '원래 판정' 대신 '판정'(사용자 12/15)
    expect(within(table).getByText("판정")).toBeInTheDocument();
    expect(within(table).queryByText("원래 판정")).toBeNull();
  });

  it("제품 확정 행이 조치 자료에 없으면 product-verdict 줄을 두지 않는다", async () => {
    serve({ list: () => [] });
    render(<Harness productEntries={[]} />);
    const table = await screen.findByRole("region", { name: "프로그램 재현 조치" });
    await waitFor(() => expect(screen.getByText(/프로그램 재현 대상이 아닌 조치 2건/)).toBeInTheDocument());
    expect(within(table).queryByRole("button")).toBeNull();
  });

  it("조치 자료 파서가 확정을 확인하지 못해 내린 제품 행(outcome unknown)은 'E③ 확정' 줄로 올리지 않는다", async () => {
    serve({ list: () => [] });
    render(<Harness productEntries={[{ ...PRODUCT_ENTRIES[0], outcome: "unknown" } as ProductRemediationEntry]} />);
    const table = await screen.findByRole("region", { name: "프로그램 재현 조치" });
    await waitFor(() => expect(screen.getByText(/프로그램 재현 대상이 아닌 조치 2건/)).toBeInTheDocument());
    expect(within(table).queryByRole("button")).toBeNull();
    expect(within(table).queryByText("확정")).toBeNull();
  });

  it("조치 자료를 읽기 전에는 대상 여부를 정하지 않는다", async () => {
    serve({ list: () => [] });
    render(<Harness remediationReady={false} />);
    const table = await screen.findByRole("region", { name: "프로그램 재현 조치" });
    expect(within(table).getByText("—")).toBeInTheDocument();
    expect(screen.queryByText(/프로그램 재현 대상이 아닌 조치/)).toBeNull();
  });

  it("조치 자료를 읽지 못했으면 '—'만 두지 않고 까닭을 말한다(#1107 리뷰)", async () => {
    serve({ list: () => [] });
    render(<Harness remediationReady={false} remediationFailed />);
    const table = await screen.findByRole("region", { name: "프로그램 재현 조치" });
    expect(within(table).getByText(/조치 자료를 읽지 못해 재현할 조치를 고를 수 없어요/)).toBeInTheDocument();
    expect(within(table).queryByText("—")).toBeNull();
    expect(screen.queryByText(/프로그램 재현 대상이 아닌 조치/)).toBeNull();
  });

  it("E③ 확정 조치만 줄로 두고, 요청 → 계획 확인 → 승인 → 결과를 오른쪽 패널에서 한다. 담당자 표 · 탭 수는 그대로", async () => {
    let list: unknown[] = [];
    const awaiting = request("awaiting_approval", { plan: { ...PLAN, expires_at: "2099-01-01T00:00:00Z" } });
    serve({
      list: () => list,
      create: () =>
        request("requested", {
          latest: { step: 1, state: "requested", reason: "requested", at: "2026-12-03T01:00:00Z" },
        }),
      plan: () => {
        list = [awaiting];
        return awaiting;
      },
      approve: () => {
        list = [
          request("completed", {
            plan: { ...PLAN, expires_at: "2099-01-01T00:00:00Z" },
            latest: {
              step: 5,
              state: "completed",
              reason: "completed",
              execution_task: 77,
              at: "2026-12-03T01:05:00Z",
            },
            results: [
              {
                position: 1,
                outcome: "reproduced",
                reason: "cross_read_exposed",
                completed_at: "2026-12-03T01:05:00Z",
              },
            ],
          }),
        ];
        return request("approved", { plan: { ...PLAN, expires_at: "2099-01-01T00:00:00Z" } });
      },
    });
    render(<Harness />);
    const table = await screen.findByRole("region", { name: "프로그램 재현 조치" });
    await waitFor(() => expect(within(table).getAllByRole("button")).toHaveLength(1));
    const row = within(table).getByRole("button");
    expect(row).toHaveTextContent(/제품 확정 원본 제목.*GET \/api\/orders\/\{id\}.*요청 전/);
    // 유형 줄은 뺐다(12/15) — 위 담당자 표처럼 제목과 요청 두 줄, 유형은 오른쪽 패널에
    expect(row).not.toHaveTextContent("bola");
    expect(row).toHaveTextContent("확정");
    expect(within(row).getAllByText("—")).toHaveLength(1); // 제품 위험도만 — 사유(까닭) 칸은 뺐다(사용자 12/15)
    // 두 표 칸 맞춤(사용자 12/15): 처리 상태도 위 표 결과 칸처럼 칸 가운데, 위험도 '—'도 칸 가운데
    expect(within(row).getByText("요청 전").parentElement).toHaveClass(s["fu-cc"]);
    expect(within(row).getAllByText("—")[0]?.parentElement).toHaveClass(s["fu-sevc"]);
    expect(screen.getByText(/프로그램 재현 대상이 아닌 조치 1건/)).toBeInTheDocument();
    // 설명 글은 (?) 안(사용자 12/15 — 화면 글 줄이기). 누르면 보인다
    const how = screen.getByText(/표식 기반 확정과 읽기 기반\(객체 조회\) 확정을 자동 재현해요/);
    expect(how).not.toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "프로그램 재현 설명" }));
    expect(how).toBeVisible();
    expect(how).toHaveTextContent(/대시보드 '조치 완료'에 넣지 않아요/);
    // 담당자 표 쪽(뒤 회차 없음)과 탭 수는 그대로
    expect(screen.getByText(/이 대상으로 뒤에 돌린 점검이 없어요/)).toBeInTheDocument();
    expect(screen.getByText("탭 수 2")).toBeInTheDocument();

    fireEvent.click(row);
    const panel = screen.getByRole("complementary", { name: "이행점검 상세" });
    expect(within(panel).getByText("프로그램 재현 / 담당자 판정과 별도")).toBeInTheDocument();
    expect(within(panel).getByRole("heading", { name: "제품 확정 원본 제목" })).toBeInTheDocument();
    // 취약점 유형은 짧은 이름(bola → IDOR, 사용자 12/15)
    expect(within(panel).getByText("IDOR")).toBeInTheDocument();
    fireEvent.click(within(panel).getByRole("button", { name: "프로그램으로 다시 확인" }));
    expect(await within(panel).findByRole("status")).toHaveTextContent("계획을 세웠어요");
    const create = posts(BASE)[0];
    const sent = JSON.parse(String(create?.[1]?.body));
    expect(sent.request_id).toMatch(SERVER_KEY);
    expect(sent.items).toEqual([{ record_id: 21, entry_id: "product-verdict-7", original_digest: D("a") }]);
    expect(posts("/prog-key-0001/plan")).toHaveLength(1);

    const plan = await within(panel).findByRole("heading", { name: "계획 확인" });
    const planBox = plan.parentElement as HTMLElement;
    // 계획 카드(시연 화면용, 12/15): 대상 요청 / 다시 보내기 / 요청당 제한 / 승인 기한 네 칸
    const fact = (k: string) => within(planBox).getByText(k).closest("li");
    expect(fact("대상 요청")).toHaveTextContent("최대 10건");
    expect(fact("다시 보내기")).toHaveTextContent("없음");
    expect(fact("요청당 제한")).toHaveTextContent("10초");
    expect(fact("승인 기한")).toHaveTextContent(/^승인 기한\d\d\/\d\d \d\d:\d\d$/);
    // 단계 줄: 요청, 계획은 지난 단계(✓), 지금은 승인
    const steps = within(panel).getByRole("list", { name: "프로그램 재현 단계" });
    const step = (k: string) => within(steps).getByText(k).closest("li");
    expect(step("요청")).toHaveClass(s["fu-step-done"]);
    expect(step("계획")).toHaveClass(s["fu-step-done"]);
    expect(step("승인")).toHaveAttribute("aria-current", "step");
    expect(step("결과")).toHaveClass(s["fu-step-todo"]);
    expect(within(row.closest("section") as HTMLElement).getByText("승인 대기")).toBeInTheDocument();
    fireEvent.click(within(planBox).getByRole("button", { name: "승인하고 실행" }));
    expect(await within(panel).findByText("프로그램: 미해결")).toBeInTheDocument();
    expect(within(panel).getByText("끝남")).toBeInTheDocument();
    // 결과 카드는 결과 색(다시 재현됨 = 빨강)과 아이콘, 단계 줄은 다 지남. 지난 '승인했어요' 안내는 접는다
    expect(within(panel).getByText("프로그램: 미해결").closest(`.${s["fu-out"]}`)).toHaveClass(s["fu-out-reproduced"]);
    expect(within(panel).getByText("프로그램: 미해결").closest(`.${s["fu-out"]}`)?.querySelector("svg")).not.toBeNull();
    for (const k of ["요청", "계획", "승인", "실행", "결과"])
      expect(
        within(within(panel).getByRole("list", { name: "프로그램 재현 단계" }))
          .getByText(k)
          .closest("li"),
      ).toHaveClass(s["fu-step-done"]);
    expect(panel).not.toHaveTextContent("승인했어요");
    expect(JSON.parse(String(posts("/approve")[0]?.[1]?.body))).toEqual({ plan_digest: D("e") });
    expect(panel).toHaveTextContent("여전히 보여요");
    expect(panel).toHaveTextContent("#77");
    expect(panel).toHaveTextContent("담당자 판정을 바꾸지 않아요");
    // 비교할 회차 고르기는 없앴다(사용자 12/15) — 없는 칸을 고르라고 하지 않는다
    expect(panel).not.toHaveTextContent("비교할 회차");
    // 끝난 요청 뒤에는 새로 요청할 수 있고, 표 줄도 결과로 바뀐다
    expect(within(panel).getByRole("button", { name: "새로 요청" })).toBeEnabled();
    expect(within(table).getByRole("button")).toHaveTextContent("프로그램: 미해결");
    expect(screen.getByText("탭 수 2")).toBeInTheDocument();
  });

  it("끝나지 않은 요청이 있으면 탭 맨 위에 진행 줄을 띄우고, 누르면 그 조치 패널을 연다(사용자 12/15, OFFen 이행점검처럼)", async () => {
    serve({ list: () => [request("awaiting_approval", { plan: { ...PLAN, expires_at: "2099-01-01T00:00:00Z" } })] });
    render(<Harness />);
    const line = await screen.findByRole("region", { name: "프로그램 재현 진행" });
    expect(line).toHaveTextContent(/프로그램 재현 진행 중.*승인 대기 1건/);
    // 맨 위(담당자 표 쪽 안내보다 먼저)
    const body = screen.getByRole("tabpanel", { name: "이행점검" });
    expect(body.querySelector(`.${s["fu-wrap"]}`)?.firstElementChild).toBe(line);
    fireEvent.click(within(line).getByRole("button", { name: /계획 확인/ }));
    const panel = screen.getByRole("complementary", { name: "이행점검 상세" });
    expect(within(panel).getByRole("heading", { name: "제품 확정 원본 제목" })).toBeInTheDocument();
    expect(within(panel).getByRole("button", { name: "승인하고 실행" })).toBeEnabled();
  });

  it("끝난 요청이나 승인 기한이 지난 계획만 있으면 진행 줄이 없다", async () => {
    let list: unknown[] = [request("awaiting_approval", { plan: { ...PLAN, expires_at: "2000-01-01T00:00:00Z" } })];
    serve({ list: () => list });
    const { unmount } = render(<Harness />);
    await screen.findByRole("region", { name: "프로그램 재현 조치" });
    await waitFor(() =>
      expect(
        within(screen.getByRole("region", { name: "프로그램 재현 조치" })).getByText("승인 대기"),
      ).toBeInTheDocument(),
    );
    expect(screen.queryByRole("region", { name: "프로그램 재현 진행" })).toBeNull();
    unmount();
    list = [
      request("rejected", {
        latest: { step: 3, state: "rejected", reason: "operator_rejected", at: "2026-12-03T01:02:00Z" },
      }),
    ];
    render(<Harness />);
    await waitFor(() =>
      expect(
        within(screen.getByRole("region", { name: "프로그램 재현 조치" })).getByText("거절함"),
      ).toBeInTheDocument(),
    );
    expect(screen.queryByRole("region", { name: "프로그램 재현 진행" })).toBeNull();
  });

  it("계획을 못 세우면(409 scope_changed) 다시 등록 안내를 보이고, 남은 요청은 [계획 다시 세우기]로 이어 간다(팀 결정 8B)", async () => {
    let list: unknown[] = [];
    const requested = request("requested", {
      latest: { step: 1, state: "requested", reason: "requested", at: "2026-12-03T01:00:00Z" },
    });
    serve({
      list: () => list,
      create: () => {
        list = [requested];
        return requested;
      },
      plan: () => {
        throw new ApiError(409, "scope_changed");
      },
    });
    render(<Harness />);
    const table = await screen.findByRole("region", { name: "프로그램 재현 조치" });
    fireEvent.click(await within(table).findByRole("button"));
    const panel = screen.getByRole("complementary", { name: "이행점검 상세" });
    fireEvent.click(within(panel).getByRole("button", { name: "프로그램으로 다시 확인" }));
    expect(await within(panel).findByRole("alert")).toHaveTextContent(/대상 승인 만료.*다시 등록/);
    // 서버는 계획 실패 까닭을 사건으로 남기지 않아, 다시 읽은 '요청함'은 까닭 대신 다시 세우라는 안내가 패널에 남는다.
    // 표에는 까닭 칸이 없다(사용자 12/15)
    await waitFor(() => expect(panel).toHaveTextContent("계획을 아직 못 세웠어요"));
    expect(within(table).getByRole("button")).not.toHaveTextContent("계획을 아직 못 세웠어요");
    expect(table.querySelector(`.${s["fu-th"]}`)).not.toHaveTextContent("까닭");
    const again = await within(panel).findByRole("button", { name: "계획 다시 세우기" });
    expect(within(panel).queryByRole("button", { name: "승인하고 실행" })).toBeNull();
    fireEvent.click(again);
    await waitFor(() => expect(posts("/prog-key-0001/plan")).toHaveLength(2));
    // 새 요청은 한 번만 만들었다
    expect(posts(BASE)).toHaveLength(1);
  });

  it("승인 기한이 지난 계획은 승인 단추 대신 새로 요청, 실행 중에는 중지만 둔다", async () => {
    let list: unknown[] = [request("awaiting_approval", { plan: { ...PLAN, expires_at: "2020-01-01T00:00:00Z" } })];
    serve({
      list: () => list,
      cancel: () => {
        list = [
          request("cancelled", {
            plan: { ...PLAN, expires_at: "2099-01-01T00:00:00Z" },
            latest: { step: 5, state: "cancelled", reason: "operator_cancelled", at: "2026-12-03T01:03:00Z" },
          }),
        ];
        return list[0];
      },
    });
    const { unmount } = render(<Harness />);
    const table = await screen.findByRole("region", { name: "프로그램 재현 조치" });
    await waitFor(() => expect(within(table).getByRole("button")).toHaveTextContent("승인 대기"));
    fireEvent.click(within(table).getByRole("button"));
    let panel = screen.getByRole("complementary", { name: "이행점검 상세" });
    expect(within(panel).getByText(/계획 승인 기한이 지났어요/)).toBeInTheDocument();
    expect(within(panel).queryByRole("button", { name: "승인하고 실행" })).toBeNull();
    expect(within(panel).getByRole("button", { name: "새로 요청" })).toBeEnabled();
    unmount();

    list = [
      request("running", {
        plan: { ...PLAN, expires_at: "2099-01-01T00:00:00Z" },
        latest: {
          step: 4,
          state: "running",
          reason: "execution_started",
          execution_task: 77,
          at: "2026-12-03T01:02:00Z",
        },
      }),
    ];
    render(<Harness />);
    const t2 = await screen.findByRole("region", { name: "프로그램 재현 조치" });
    await waitFor(() => expect(within(t2).getByRole("button")).toHaveTextContent("실행 중"));
    fireEvent.click(within(t2).getByRole("button"));
    panel = screen.getByRole("complementary", { name: "이행점검 상세" });
    expect(within(panel).queryByRole("button", { name: /새로 요청|프로그램으로 다시 확인/ })).toBeNull();
    fireEvent.click(within(panel).getByRole("button", { name: "중지" }));
    // 실행 중 중지는 되돌릴 수 없어 한 번 더 묻는다 — 묻는 동안은 보내지 않는다
    expect(
      within(panel).getByText(
        "실행 중이에요. 중지하면 보내는 중이던 요청은 끊겨 결과를 알 수 없게 되고 나머지는 보내지 않아요. 되돌릴 수 없어요.",
      ),
    ).toBeInTheDocument();
    expect(posts("/cancel")).toHaveLength(0);
    fireEvent.click(within(panel).getByRole("button", { name: "그만두기" }));
    fireEvent.click(within(panel).getByRole("button", { name: "중지" }));
    fireEvent.click(within(panel).getByRole("button", { name: "중지 확정" }));
    expect(await within(panel).findByRole("status")).toHaveTextContent("중지했어요");
    expect(JSON.parse(String(posts("/cancel")[0]?.[1]?.body))).toEqual({ plan_digest: D("e") });
    await waitFor(() => expect(within(t2).getByRole("button")).toHaveTextContent("중지함"));
  });

  it("담당자 표 조치를 누르면 담당자 판정 패널로 바뀐다 — 두 실행 목적을 한 패널에 섞지 않는다", async () => {
    useUrlRuns.setState({
      owner: "o",
      page: { snapshot: D("c"), limit: 25, more: false, runs: [summary("50")] },
    });
    serve({ list: () => [] });
    render(<Harness />);
    const program = await screen.findByRole("region", { name: "프로그램 재현 조치" });
    await waitFor(() => expect(within(program).getAllByRole("button")).toHaveLength(1));
    fireEvent.click(within(program).getByRole("button"));
    const panel = screen.getByRole("complementary", { name: "이행점검 상세" });
    expect(within(panel).getByText("프로그램 재현 / 담당자 판정과 별도")).toBeInTheDocument();
    // 패널 글은 낱말 중간에서 꺾지 않는 칸(12/15)
    expect(within(panel).getByRole("region", { name: /^프로그램 재현 / })).toHaveClass(s["fu-panel"]);
    const review = await screen.findByRole("region", { name: "조치별 이행점검 결과" });
    fireEvent.click(within(review).getAllByRole("button")[0] as HTMLElement);
    await settle();
    expect(within(panel).queryByText("프로그램 재현 / 담당자 판정과 별도")).toBeNull();
    expect(within(panel).getByText("이행점검")).toBeInTheDocument();
    // 다시 프로그램 줄을 누르면 프로그램 패널(담당자 표의 고른 줄은 풀린다)
    fireEvent.click(within(program).getByRole("button"));
    expect(within(panel).getByText("프로그램 재현 / 담당자 판정과 별도")).toBeInTheDocument();
    expect(within(review).getAllByRole("button")[0]).not.toHaveAttribute("aria-current");
  });

  it("담당자 표에서도 제품 E③ 확정 조치의 판정은 다른 확정 줄과 같은 '확정' 딱지(사용자 12/15 — '—'로 비우지 않고, 'E③' 이름은 안 보임)", async () => {
    useUrlRuns.setState({
      owner: "o",
      page: { snapshot: D("c"), limit: 25, more: false, runs: [summary("50")] },
    });
    serve({ list: () => [] });
    render(<Harness />);
    const review = await screen.findByRole("region", { name: "조치별 이행점검 결과" });
    const row = within(review).getByRole("button", { name: /다른 계정 주문 조회/ });
    expect(within(row).getByText("확정")).toHaveClass(s.vd);
    // 원래 보고서에 없는 일반 조치는 그대로 '—'
    expect(within(review).getByRole("button", { name: /검색어 반사/ })).not.toHaveTextContent("확정");
    // 이행점검 탭 어디에도 'E③'이라는 이름은 안 보인다: 두 표 판정 칸, 프로그램 재현 표 밑 글(사용자 12/15)
    const program = await screen.findByRole("region", { name: "프로그램 재현 조치" });
    expect(within(program).getByText("확정")).toHaveClass(s.vd);
    expect(review).not.toHaveTextContent("E③");
    expect(program).not.toHaveTextContent("E③");
    expect(document.body).not.toHaveTextContent(/E③ 확정 조치만/);
  });

  it("확정을 확인하지 못한 제품 행은 담당자 표에서도 '확정'으로 올리지 않는다", async () => {
    useUrlRuns.setState({
      owner: "o",
      page: { snapshot: D("c"), limit: 25, more: false, runs: [summary("50")] },
    });
    serve({ list: () => [] });
    render(<Harness productEntries={[{ ...PRODUCT_ENTRIES[0], outcome: "unknown" } as ProductRemediationEntry]} />);
    const review = await screen.findByRole("region", { name: "조치별 이행점검 결과" });
    expect(within(review).getByRole("button", { name: /다른 계정 주문 조회/ })).not.toHaveTextContent("확정");
  });

  it("접수 응답을 못 받고 다시 누르면 같은 키로, 그 접수가 목록에 끝난 요청으로 보이면 새 키로 보낸다", async () => {
    let list: unknown[] = [];
    let creates = 0;
    const keys = () => posts(BASE).map(([, init]) => JSON.parse(String(init?.body)).request_id as string);
    serve({
      list: () => list,
      create: () => {
        creates += 1;
        const key = keys()[keys().length - 1];
        // 두 번째 접수는 서버에 들어갔지만 응답을 잃었다 — 그 요청은 뒤에 끝난 요청으로 목록에 보인다
        if (creates === 2)
          list = [
            request("completed", {
              request_key: key,
              latest: { step: 5, state: "completed", reason: "completed", at: "2026-12-03T01:05:00Z" },
              results: [
                { position: 1, outcome: "fixed", reason: "cross_read_denied", completed_at: "2026-12-03T01:05:00Z" },
              ],
            }),
          ];
        if (creates <= 2) throw new ApiError(0, "network");
        return request("requested", { request_key: key });
      },
      plan: () => {
        throw new ApiError(503, "followup_plan_unavailable");
      },
    });
    render(<Harness />);
    const table = await screen.findByRole("region", { name: "프로그램 재현 조치" });
    fireEvent.click(await within(table).findByRole("button"));
    const panel = screen.getByRole("complementary", { name: "이행점검 상세" });
    fireEvent.click(within(panel).getByRole("button", { name: "프로그램으로 다시 확인" }));
    expect(await within(panel).findByRole("alert")).toHaveTextContent("HTTP 0");
    fireEvent.click(within(panel).getByRole("button", { name: "프로그램으로 다시 확인" }));
    await waitFor(() => expect(keys()).toHaveLength(2));
    expect(keys()[1]).toBe(keys()[0]);
    fireEvent.click(await within(panel).findByRole("button", { name: "새로 요청" }));
    await waitFor(() => expect(keys()).toHaveLength(3));
    expect(keys()[2]).not.toBe(keys()[0]);
    expect(keys()[2]).toMatch(SERVER_KEY);
  });

  it("요청 목록을 못 읽으면 까닭을 보이고 새 요청을 막는다(진행 중 요청을 못 보고 겹쳐 만들지 않게)", async () => {
    serve({
      list: () => {
        throw new ApiError(503, "followup_storage_unavailable");
      },
    });
    render(<Harness />);
    const table = await screen.findByRole("region", { name: "프로그램 재현 조치" });
    expect(await screen.findByText(/프로그램 재현 기록을 읽지 못했어요/)).toHaveTextContent(
      "이행점검 기록을 지금 읽거나 쓸 수 없어요",
    );
    fireEvent.click(within(table).getByRole("button"));
    const panel = screen.getByRole("complementary", { name: "이행점검 상세" });
    expect(within(panel).getByRole("button", { name: "프로그램으로 다시 확인" })).toBeDisabled();
  });

  it("목록을 한 번 읽은 뒤 재조회가 실패해도 예전 목록으로 새 요청을 열지 않는다", async () => {
    let reads = 0;
    serve({
      list: () => {
        if (++reads > 1) throw new ApiError(503, "followup_storage_unavailable");
        return [];
      },
      create: () => {
        throw new ApiError(503, "followup_storage_unavailable");
      },
    });
    render(<Harness />);
    const table = await screen.findByRole("region", { name: "프로그램 재현 조치" });
    fireEvent.click(within(table).getByRole("button"));
    const panel = screen.getByRole("complementary", { name: "이행점검 상세" });
    const start = within(panel).getByRole("button", { name: "프로그램으로 다시 확인" });
    await waitFor(() => expect(start).toBeEnabled());
    fireEvent.click(start);
    await waitFor(() => expect(reads).toBe(2));
    expect(await screen.findByText(/프로그램 재현 기록을 읽지 못했어요/)).toBeInTheDocument();
    expect(start).toBeDisabled();
  });
});
