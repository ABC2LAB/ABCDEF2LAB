// live URL 진단(diagnosis-api.v2): 서버 방식 확인(catalog) → 새 점검(초안 + 범위 확인 → 확인 상자 + 시작)
// → 점검 진행(상태 조회 · 중지 · 실제 task 전송 통제) → 보고서(결과 저장 확인 뒤). 팀 lib 의 요청 함수만 모의하고
// 검증 · 결속 함수(matchURLJob · matchURLHandle · urlDiagnosisInput · 핸들 저장)는 진짜를 쓴다.

import { readFileSync } from "node:fs";
import { join } from "node:path";

import "@testing-library/jest-dom/vitest";
import { useState } from "react";

import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { createHash } from "node:crypto";

// 제품 판정 목록(#801)은 이 시험 범위가 아니다 — 제품 관리 중계가 아닌 서버처럼(404) 구획을 두지 않게 한다.
// vi.fn 이 아니어서 resetAllMocks 에도 그대로다. 보고서 요약 칸 시험만 pv.reply 로 판정 응답을 준다(afterEach 가 되돌림)
const pv = vi.hoisted(() => ({ reply: null as null | (() => Promise<unknown>) }));
vi.mock("../live/productVerdicts", async (original) => {
  const real = await original<typeof import("../live/productVerdicts")>();
  const { ApiError: NotInstalled } = await import("@/lib/diagnosis/api");
  return {
    ...real,
    fetchProductVerdicts: async () => {
      if (pv.reply) return pv.reply();
      throw new NotInstalled(404, "not found");
    },
  };
});
// 선택 검증(#950)은 제품 관리 중계에만 있다 — 이 시험들은 중계가 없는 서버(404)로 본다. 보고서 [재현 검증] 탭 시험만
// cv.reply 로 이력 쪽을 준다(afterEach 가 되돌림)
const cv = vi.hoisted(() => ({ reply: null as null | ((task: string, candidate: string) => unknown) }));
vi.mock("../live/candidateVerification", async (original) => {
  const real = await original<typeof import("../live/candidateVerification")>();
  const { ApiError: NotInstalled } = await import("@/lib/diagnosis/api");
  return {
    ...real,
    readVerifications: async (task: string, candidate: string) => {
      if (cv.reply) return real.parseVerificationPage(cv.reply(task, candidate), task, candidate);
      throw new NotInstalled(404, "route_not_found");
    },
  };
});
vi.mock("@/lib/diagnosis/diagnosis-url", async (original) => {
  const readURLStatus = vi.fn();
  // 상태 한 번 읽기(#991 confirmation · server_time)는 가짜 readURLStatus 를 지나고, statusExtra(시험이 정함, 기본 없음)를
  // 붙인다. 이 함수 자체는 vi.fn 이 아니어서 resetAllMocks 에도 그대로다
  const statusExtra = vi.fn();
  return {
    ...(await original<typeof import("@/lib/diagnosis/diagnosis-url")>()),
    readURLCatalog: vi.fn(),
    createURLDraft: vi.fn(),
    commandURLDiagnosis: vi.fn(),
    readURLReceipt: vi.fn(),
    readURLStatus,
    statusExtra,
    readURLStatusDetail: async (id: string, owner: string, signal?: AbortSignal) => ({
      job: await readURLStatus(id, owner, signal),
      confirmation: undefined,
      serverTime: undefined,
      ...statusExtra(),
    }),
  };
});
vi.mock("@/lib/diagnosis/diagnosis-runs", async (original) => ({
  ...(await original<typeof import("@/lib/diagnosis/diagnosis-runs")>()),
  readURLRunPage: vi.fn(),
}));
vi.mock("@/lib/diagnosis/api", async (original) => ({
  ...(await original<typeof import("@/lib/diagnosis/api")>()),
  apiFetch: vi.fn(),
  readAuthStatus: vi.fn(),
  restoreSession: vi.fn(),
}));
vi.mock("@/lib/diagnosis/remediation", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/diagnosis/remediation")>()),
  generateRemediation: vi.fn(),
}));
vi.mock("../live/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../live/api")>()),
  fetchRequestApprovals: vi.fn(),
  fetchRemediation: vi.fn(),
  fetchDiagnosisRun: vi.fn(),
  fetchCoverage: vi.fn(),
  fetchTasks: vi.fn(),
}));
vi.mock("../live/diagnosticCandidates", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../live/diagnosticCandidates")>()),
  fetchLiveCandidates: vi.fn(),
}));

import * as teamApi from "@/lib/diagnosis/api";
import { ApiError } from "@/lib/diagnosis/api";
import { readURLRunPage } from "@/lib/diagnosis/diagnosis-runs";
import * as url from "@/lib/diagnosis/diagnosis-url";
import {
  catalog,
  draft,
  externalModel,
  externalReady,
  handle,
  owner,
  ready,
  running,
  scope,
} from "@/lib/diagnosis/diagnosis-url-fixtures";
import { generateRemediation } from "@/lib/diagnosis/remediation";

import * as api from "../live/api";
import { checkLiveAuth, getLiveAuthState, setLiveAuthState } from "../live/auth";
import * as cands from "../live/diagnosticCandidates";
import { LiveFeeds } from "../live/feeds";
import { clockOf, dateTimeOf } from "../live/map";
import { LiveRailTasks } from "../live/rail";
import {
  recheckUrl,
  resetUrl,
  runUrlAction,
  STALE_BINDING_TEXT,
  URL_POLL_MS,
  UrlFeeds,
  urlGates,
  useUrl,
} from "../live/urlDiagnosis";
import { urlAccountAuthRows, urlOutcomeText, urlStateText, urlTargetHint, urlTone, urlViewFor } from "../live/urlMap";
import { flowStageText } from "../live/workflow";
import { type Shell, ShellContext, type View } from "../shell";
import { createInitialState, useWb } from "../store";
import { Markdown } from "../ui/Markdown";
import { DashboardByMode, LiveByMode, NewScanByMode, ReportByMode, ScopeByMode } from "../views/live/byMode";
import { TARGET_READONLY_STATEMENT } from "../views/live/TargetApprovalPanel";
import { UrlFindingLive } from "../views/live/UrlFindingLive";
import {
  buildPocMarkdown,
  entryEp,
  FindingDetail,
  FindingPage,
  flowPauseOf,
  LIVE_DETAIL_POLL_MS,
  planNoOf,
} from "../views/live/UrlLiveLive";
import {
  EXCLUDE_EXAMPLE,
  excludedLines,
  excludedOneLine,
  LOGIN_NEEDS_ACCOUNTS,
  LOGIN_UNKNOWN,
  LOGIN_WITH_ACCOUNTS,
} from "../views/live/UrlNewScanLive";
import { UrlFacts, UrlNotices } from "../views/live/urlParts";
import { WorkflowCrawlLive } from "../views/live/workflowViews";
import s from "../workbench.module.css";

const u = vi.mocked(url);
/** 상태 응답의 확정 단계 · 서버 시각(가짜 readURLStatusDetail 이 붙인다) */
const statusExtra = (url as unknown as { statusExtra: ReturnType<typeof vi.fn> }).statusExtra;
const a = vi.mocked(api);
const c = vi.mocked(cands);
/** 서버 모양 그대로의 후보 쪽 (진짜 파서를 지나게 해 계약 밖 모의값이 화면에 닿지 않게). */
function candPage(ids: number[], opts: { truncated?: boolean; sev?: Record<number, string> } = {}) {
  return cands.parseLiveCandidates(
    {
      task_id: "42",
      items: ids.map((id) => ({
        candidate_id: String(id),
        state: "manual_review_required",
        observed_at: `2026-11-11T01:00:${String(id % 60).padStart(2, "0")}Z`,
        ...(opts.sev?.[id] ? { suggested_severity: opts.sev[id] } : {}),
      })),
      returned: ids.length,
      candidate_total: opts.truncated ? null : ids.length,
      truncated: !!opts.truncated,
    },
    "42",
  );
}
const noop = () => undefined;
// 약관 동의 맨 위 권한 확인 한 줄(OFFen 처럼 한 문장, 사용자 12/15). 미인증 대상이면 (?) 메모가 같은 줄에 있어 이름이 그 버튼
// 이름까지 이어진다 — 문장으로 시작하는 칸
const authBox = () => screen.getByRole("checkbox", { name: (n: string) => n.startsWith(TARGET_READONLY_STATEMENT) });
const queryAuthBox = () =>
  screen.queryByRole("checkbox", { name: (n: string) => n.startsWith(TARGET_READONLY_STATEMENT) });

it("권한 확인 줄 글은 OFFen 처럼 한 문장이고(사용자 12/15) 괄호 덧말이 없다(사용자 12/14)", () => {
  expect(TARGET_READONLY_STATEMENT).toBe("이 대상에 모의 점검을 수행할 권한이 있음을 확인합니다");
  expect(TARGET_READONLY_STATEMENT).not.toMatch(/[()]/);
  // 미인증 대상이면 이 문장을 점검 근거로 보낸다 — 서버는 20바이트 이상만 받는다
  expect(new TextEncoder().encode(TARGET_READONLY_STATEMENT).length).toBeGreaterThanOrEqual(20);
});
/** 이 설치의 외부 전송 동의 응답(GET/POST /api/product/external-transfer-consent, 사용자 결정 2026-11-26). */
const TRANSFER_STATEMENT = "이 설치에서 외부 모델을 쓰는 점검은 대상 응답을 가리지 않고 외부 모델 제공자에게 보냅니다.";
function consentBody(state: "open" | "install" | "admin" | "none") {
  if (state === "none") return { external_consent: { required: false, consented: false } };
  if (state === "open")
    return { external_consent: { required: true, statement: TRANSFER_STATEMENT, consented: false } };
  return {
    external_consent: {
      required: true,
      statement: TRANSFER_STATEMENT,
      consented: true,
      source: state,
      consented_by: "ARTEX",
      consented_at: "2026-11-26T09:00:00Z",
    },
  };
}
const isConsentPath = (path: unknown) => String(path) === "/api/product/external-transfer-consent";

/** 오른쪽 요약 '약관 동의'에서 권한 확인 한 줄에 체크한다(사용자 12/15). 있어야 '승인 범위 확인'이 켜진다. 이미 체크했으면 그대로 둔다. */
function tickStartConfirm() {
  if (!(authBox() as HTMLInputElement).checked) fireEvent.click(authBox());
}
/** 오른쪽 요약 '약관 동의'의 시작 동의(범위 확인 뒤). 같은 칸에 권한 확인 줄도 있어 문장으로 찾는다 */
const START_CONSENT = /위 범위로 점검을 시작합니다|이에 동의하고 비용 상한 안에서/;
const startConsent = () =>
  within(screen.getByRole("complementary", { name: "점검 요약" })).getByRole("checkbox", { name: START_CONSENT });

it("외부 모델 프로필이 둘 이상이면 제공자 칸에 실제 제공자까지 붙여 가른다(하나면 'OpenRouter'만, 사용자 12/15)", async () => {
  const second = {
    ...catalog.profiles[0],
    id: "profile-2",
    label: "두 번째 외부 모델",
    model: { ...externalModel, provider: "fixture/second" },
  };
  u.readURLCatalog.mockResolvedValue({
    ...catalog,
    profiles: [{ ...catalog.profiles[0], model: externalModel }, second],
  });
  vi.mocked(teamApi.apiFetch).mockImplementation(async (path) => {
    if (isConsentPath(path)) return consentBody("install") as never;
    return (String(path).includes("targets/resolve") ? {} : { configured: true }) as never;
  });
  mount("new");
  const pick = (await screen.findByLabelText("제공자")) as HTMLSelectElement;
  expect([...pick.options].map((o) => o.textContent)).toEqual([
    `OpenRouter / ${externalModel.provider}`,
    "OpenRouter / fixture/second",
  ]);
});

it("URL 입력 뒤 외부 LLM을 펼쳐 모델·키를 등록하고 범위 조회만 한다", async () => {
  u.readURLCatalog.mockResolvedValue({ ...catalog, profiles: [{ ...catalog.profiles[0], model: externalModel }] });
  vi.mocked(teamApi.apiFetch).mockImplementation(async (path) => {
    if (isConsentPath(path)) return consentBody("install") as never;
    return (String(path).includes("targets/resolve") ? {} : { configured: true }) as never;
  });
  mount("new");
  const target = await screen.findByLabelText(/^사이트 주소$/);
  fireEvent.change(target, { target: { value: "https://target.example/app" } });
  // 칸을 떠나야 그 주소로 대상 승인 · 시험 계정 유무를 묻는다(치는 동안은 묻지 않음, 사용자 12/11)
  fireEvent.blur(target);
  // 분석 모델은 1쪽 대상 밑(사용자 11/24). 설치된 프로필이 외부 모델뿐이면 '외부 API' 가 골라져 있다
  expect(screen.getByRole("radio", { name: "외부 API" })).toBeChecked();
  // 범위 확인 전에도 외부 모델 전송은 미리 보인다 (리뷰 #507, 절대규칙 8): 요약 분석 모델 줄 괄호에 연결 방식(OpenRouter).
  // 안전 장치의 '외부 모델로 대상 응답 전송' 줄은 뺐다(사용자 12/15). '범위 확인 전 기본 원칙' 안내 글도 뺐다(사용자 11/18)
  const sum = screen.getByRole("complementary", { name: "점검 요약" });
  expect(within(sum).queryByText(/^범위 확인 전 기본 원칙/)).toBeNull();
  expect(within(sum).getByText("분석 모델").nextElementSibling).toHaveTextContent(/^합성 모델 \(OpenRouter\)$/);
  expect(within(sum).queryByText("외부 모델로 대상 응답 전송")).toBeNull();
  // 시안 #nApi: 외부 API 는 모델 대신 제공자와 API 키. 제공자 칸은 연결 방식 이름만(그 안의 실제 제공자는 적지 않는다,
  // 사용자 12/15 ARTEX, OFFen 처럼)
  expect(screen.getByLabelText("제공자")).toHaveDisplayValue("OpenRouter");
  expect(screen.queryByText(externalModel.provider, { exact: false })).toBeNull();
  expect(screen.queryByLabelText("모델")).toBeNull();
  const key = screen.getByLabelText("API 키");
  fireEvent.change(key, { target: { value: "synthetic-input-provider-key" } });
  fireEvent.click(screen.getByRole("button", { name: "키 등록" }));
  expect(key).toHaveValue("");
  // 1쪽 → 다음 → 2쪽(점검 설정) (시안 v64 ~ v67)
  tickStartConfirm();
  await waitFor(() => expect(screen.getAllByRole("button", { name: "승인 범위 확인" })[0]).toBeEnabled());
  expect(u.createURLDraft).not.toHaveBeenCalled();
  expect(u.commandURLDiagnosis).not.toHaveBeenCalled();
  fireEvent.click(screen.getAllByRole("button", { name: "승인 범위 확인" })[0]);
  await waitFor(() => expect(u.createURLDraft).toHaveBeenCalledTimes(1));
  const input = u.createURLDraft.mock.calls[0][0];
  // 대상 판에 등록된 대상이 없어(계정 없음) 로그인 없이로 보낸다(사용자 12/07)
  expect(Object.keys(input).sort()).toEqual(["profile_id", "target_url", "without_test_accounts"]);
  expect(JSON.stringify(input)).not.toContain("synthetic-input-provider-key");
  expect(u.commandURLDiagnosis).not.toHaveBeenCalled();
});

const preparing: url.URLDiagnosisJob = {
  ...ready,
  revision: 3,
  state: "preparing",
  phase: "task_creation",
  preparation_started: true,
  authority_state: "issued",
};
const completed: url.URLDiagnosisJob = {
  ...running,
  revision: 7,
  state: "completed",
  phase: "report",
  drain_complete: true,
  result_ready: true,
};

/** 서버 확인 시각(diagnosis-run-timing.responses.example.json 의 완료 사례와 같은 값, 소요 5분). */
const STARTED_AT = "2026-11-17T01:02:03.123456789Z";
const FINISHED_AT = "2026-11-17T01:07:03.123456789Z";

function shellValue(over: Partial<Shell> = {}): Shell {
  return {
    route: "new",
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
  };
}

/** UrlFeeds(확인 · 주기 조회) + 화면 하나. */
function mount(view: "dashboard" | "new" | "scope" | "live" | "report") {
  const goTo = vi.fn<(v: View) => void>();
  const body = {
    dashboard: <DashboardByMode />,
    new: <NewScanByMode />,
    scope: <ScopeByMode />,
    live: <LiveByMode />,
    report: <ReportByMode />,
  }[view];
  const r = render(
    <ShellContext.Provider value={shellValue({ route: view, goTo })}>
      <UrlFeeds />
      {body}
    </ShellContext.Provider>,
  );
  return { ...r, goTo };
}

/** 이 브라우저에 이어 볼 진단이 있다(팀 핸들 칸). */
function saveHandle(h: url.URLDiagnosisHandle = handle) {
  url.storeURLHandle(h);
}

const APPROVALS: api.RequestApprovalState = {
  approvals: [],
  run: {
    run_ref: "run-1",
    phase: "running",
    outcome: "",
    stop_requested: false,
    context_cancelled: false,
    drain_complete: false,
    closure_failed: false,
  },
};

/** 저장된 실행 종료 기록 (task 42, 정상 종료 · 마감 · 감사 완결). */
const RUN_RECORD: api.DiagnosisRunView = {
  kind: "run",
  savedAt: "2026-11-09T12:20:00Z",
  run: {
    ...APPROVALS.run,
    phase: "closed",
    outcome: "completed",
    drain_complete: true,
    execution: {
      approval_mode: "preauthorized_scope",
      header_mode: "none",
      version: "1",
      scope: { RunRef: "run-1", TaskRef: "42", CaseRef: "case-1", ResetRef: "reset-1", PolicyRef: "policy-1" },
      intent_id: 7,
      intent_ids: [7],
      owner_ref: "owner-1",
      policy_revision: "rev-1",
      state: "active",
      expires_at: "2030-01-01T00:00:00Z",
      reason: "",
      audit_complete: true,
      counts: {
        attempts: 3,
        allowed: 1,
        denied: 2,
        unsupported: 0,
        forward_attempted: 1,
        responses: 1,
        unknown: 0,
        calls: 3,
      },
    },
  },
};

/** 확정 발견 한 건 (팀 diagnosticOutcome 이 confirmed 로 분류하는 모양). */
function confirmed(n: number, severity?: string): api.Remediation["entries"][number] {
  return {
    ...candidate(n),
    entry_id: `finding-${n}`,
    title: `발견 ${n}`,
    outcome: "confirmed",
    verification: "stored_verification",
    severity,
  };
}

/** 정상 대조 한 건 (negative · 발견 목록에서 빠진다). */
function negative(n: number): api.Remediation["entries"][number] {
  return {
    ...candidate(n),
    entry_id: `verdict-${n}`,
    title: `정상 ${n}`,
    outcome: "negative",
    status: "allowed",
    verification: "stored_verification",
  };
}

/** 후보 한 건 (팀 diagnosticOutcome 이 review 로 분류하는 모양). */
function candidate(n: number): api.Remediation["entries"][number] {
  return {
    severity_source: "worker_estimate",
    severity_rationale: "실제 응답에서 관찰한 문서 노출의 접근통제 영향을 검토해야 합니다.",
    entry_id: `candidate-${n}`,
    title: `다른 계정 책 조회 ${n}`,
    outcome: "review",
    status: "completed",
    verification: "manual_review_required",
    evidence_digest: "e".repeat(64),
    report_version: "1",
    run: "run-1",
    intent_id: 7,
    observed_at: "2026-11-09T12:10:00Z",
    evidence_version: 1,
    source_digest: "d".repeat(64),
    summary: "다른 계정 응답 후보",
    evidence: "",
    report: "",
    remediation: "",
    available: true,
    unavailable_reason: "",
  };
}

beforeEach(() => {
  vi.resetAllMocks();
  sessionStorage.clear();
  resetUrl();
  // 이 파일의 대시보드 시험은 점검별(점검 하나) 대시보드를 본다 — 기본 보기는 전체(통합 대시보드, 사용자 11/26)
  localStorage.setItem("abc2lab-dash-mode", "run");
  setLiveAuthState("ready");
  useWb.setState(createInitialState());
  u.readURLCatalog.mockResolvedValue(catalog);
  u.createURLDraft.mockResolvedValue(draft);
  u.commandURLDiagnosis.mockResolvedValue(ready);
  u.readURLStatus.mockResolvedValue(ready);
  vi.mocked(readURLRunPage).mockImplementation(async () => {
    const result = u.readURLStatus.mock.results.at(-1);
    const job = result ? await result.value : ready;
    return {
      snapshot: "c".repeat(64),
      limit: 25,
      more: false,
      runs: url.readURLHandle(owner)
        ? [
            {
              id: job.id,
              revision: job.revision,
              display_name: job.input.display_name,
              state: job.state,
              phase: job.phase,
              started: job.started,
              drain_complete: job.drain_complete,
              result_ready: job.result_ready,
              task_id: job.task_id,
              // 서버 목록은 상태와 같은 저장 시각을 싣는다(diagnosis-run-timing.md) — 빠지면 목록 ↔ 상태 결속이 어긋난다
              ...(job.started_at === undefined ? {} : { started_at: job.started_at }),
              ...(job.finished_at === undefined ? {} : { finished_at: job.finished_at }),
              report_available: job.result_ready && !!job.task_id,
              approval_status: "not_revalidated",
              action_required: true,
            },
          ]
        : [],
    };
  });
  u.readURLReceipt.mockResolvedValue(draft);
  a.fetchRequestApprovals.mockResolvedValue(APPROVALS);
  a.fetchRemediation.mockResolvedValue({ task_id: 42, entries: [] });
  a.fetchDiagnosisRun.mockResolvedValue(RUN_RECORD);
  a.fetchCoverage.mockRejectedValue(new ApiError(503, "coverage disabled"));
  c.fetchLiveCandidates.mockResolvedValue(candPage([]));
  a.fetchTasks.mockResolvedValue({ active: "", tasks: [] });
  vi.mocked(teamApi.readAuthStatus).mockResolvedValue({ initialized: true });
  vi.mocked(teamApi.restoreSession).mockResolvedValue(true);
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  pv.reply = null;
  cv.reply = null;
});

describe("URL 진단 계산", () => {
  it("끝까지 마친 점검(completed)은 '실행 마감' 대신 '점검 완료', 나머지는 팀 lib 글 그대로", () => {
    expect(urlStateText("completed")).toBe("점검 완료");
    expect(flowStageText.completed).toBe("점검 완료");
    expect(urlStateText("cancelled")).toBe("중지됨");
    expect(urlStateText("running")).toBe("엔진 실행 중");
    expect(urlStateText("completed", false)).toBe("현재 상태 미확인");
  });
  it("주소 안내: HTTPS 만 · 계정 정보 · query/fragment · 인코딩", () => {
    expect(urlTargetHint("")).toBe("");
    expect(urlTargetHint("ftp://target.example/")).toBe("http 또는 https 주소만 받습니다.");
    expect(urlTargetHint("http://target.example/app")).toBeNull();
    expect(urlTargetHint("http://u:p@target.example/")).toBe("계정 정보(user:pass@)는 넣지 마세요.");
    expect(urlTargetHint("https://u:p@target.example/")).toBe("계정 정보(user:pass@)는 넣지 마세요.");
    expect(urlTargetHint("https://target.example/?a=1")).toBe("query / fragment(? #)는 넣지 마세요.");
    expect(urlTargetHint("https://target.example/%2e")).toBe("퍼센트 인코딩 / 역슬래시는 쓸 수 없습니다.");
    expect(urlTargetHint("https://target.example/app")).toBeNull();
  });

  it("갈 화면: 시작 전 → 새 점검(범위 확인 · 시작), 결과 저장 확인 → 보고서, 그 밖 → 점검 진행", () => {
    expect(urlViewFor(draft)).toBe("new");
    expect(urlViewFor(ready)).toBe("new");
    expect(urlViewFor(running)).toBe("live");
    expect(urlViewFor(completed)).toBe("report");
    expect(urlViewFor({ ...completed, result_ready: false })).toBe("live");
    expect(urlTone("failed")).toBe("fail");
    expect(urlTone("cancelled")).toBe("stop");
    expect(urlTone("running")).toBe("run");
  });

  it("요청별 승인 UI가 없는 모드는 ready여도 시작하지 않는다", () => {
    const base = { handle, job: ready, verified: true, uncertain: false, busy: false };
    expect(urlGates(base).canStart).toBe(true);
    const perRequest = { ...ready, scope: { ...scope, approval_mode: "confirm_every_request" as const } };
    expect(urlGates({ ...base, job: perRequest }).canStart).toBe(false);
    expect(urlGates({ ...base, job: { ...running, scope: perRequest.scope } }).canStop).toBe(true);
  });

  it("시작 조건: 확인된 ready + 범위, 시작 키를 보낸 뒤 · 결과 불명 · 요청 중이면 막는다", () => {
    const base = { handle, job: ready, verified: true, uncertain: false, busy: false };
    expect(urlGates(base).canStart).toBe(true);
    expect(urlGates({ ...base, handle: { ...handle, startKey: "start-1", startRevision: 2 } }).canStart).toBe(false);
    expect(urlGates({ ...base, uncertain: true }).canStart).toBe(false);
    expect(urlGates({ ...base, busy: true }).canStart).toBe(false);
    expect(urlGates({ ...base, verified: false }).canStart).toBe(false);
    expect(urlGates({ ...base, job: { ...ready, scope: undefined } }).canStart).toBe(false);
    expect(urlGates({ ...base, job: running }).canStop).toBe(true);
    expect(urlGates({ ...base, job: completed }).reportReadable).toBe(true);
    expect(urlGates({ ...base, job: running }).reportReadable).toBe(false);
  });
});

describe("서버 방식 확인 (catalog)", () => {
  it("'이 주소로 다시 점검'이 새 점검 화면을 열기 전에 넘긴 주소도 칸에 채우고 그 주소로 대상 승인을 묻는다 · 한 번만 쓴다(사용자 11/27)", async () => {
    // 끝난 점검 오른쪽 패널의 [이 주소로 다시 점검]은 주소를 넘긴 뒤 새 점검 화면으로 간다 — 화면은 그 뒤에 열린다
    act(() => useWb.getState().nPrefill("https://shop.example/app"));
    mount("new");
    const target = await screen.findByLabelText(/^사이트 주소$/);
    await waitFor(() => expect(target).toHaveValue("https://shop.example/app"));
    // 주소가 채워지면 대상 승인 칸이 그 주소로 서버에 묻는다(승인이 살아 있으면 URL 인증을 다시 하지 않는다)
    await waitFor(() =>
      expect(
        vi
          .mocked(teamApi.apiFetch)
          .mock.calls.some(([path]) =>
            String(path).includes(`targets/resolve?url=${encodeURIComponent("https://shop.example/app")}`),
          ),
      ).toBe(true),
    );
    // 받은 주소는 지운다 — 나중에 새 점검을 다시 열어도 옛 주소가 다시 들어가지 않는다
    expect(useWb.getState().prefill).toBeNull();
    cleanup();
    mount("new");
    expect(await screen.findByLabelText(/^사이트 주소$/)).toHaveValue("");
  });

  it("catalog 가 오면 URL 진단 폼, 서버로 가지 않던 시안 칸(쿠키 · 점검 목표 · LLM 서버 주소)은 없고 로그인 여부는 서버로 간다 (사용자 12/07)", async () => {
    // 대상 판 조회는 '등록된 대상 없음'(시험 계정 없음)
    vi.mocked(teamApi.apiFetch).mockResolvedValue({} as never);
    mount("new");
    const target = await screen.findByLabelText(/^사이트 주소$/);
    // 1쪽: 최근 점검한 주소는 줄 없이 빈 안내. '기존 점검 다시 열기' 칸은 두지 않는다(사용자 11/18)
    expect(screen.queryByText("기존 점검 다시 열기")).toBeNull();
    expect(screen.queryByRole("link", { name: "진행/시작 전 점검 목록" })).toBeNull();
    expect(screen.queryAllByRole("button", { name: /\.(com|io)$/ })).toHaveLength(0);
    // 계정 분류 · 정책 선언 칸은 없다(사용자 11/24 저녁)
    expect(screen.queryByRole("region", { name: "계정 분류" })).toBeNull();
    expect(screen.queryByRole("region", { name: "정책 선언" })).toBeNull();
    // 로그인 칸(사용자 12/07): 로그인 없이 / 로그인해서 점검을 고르고, 로그인 방법(쿠키 붙여넣기)은 없다. 처음엔 늘
    // '로그인 없이'(왼쪽, 사용자 12/15 — 계정 세 줄 없이 깔끔하게)라 계정 상자는 숨어 있고 상태 줄도 없다
    // ('IDOR / 관리자 기능 점검은 빠집니다' 문장 뺌, 사용자 12/15)
    const login = screen.getByRole("radiogroup", { name: "로그인 여부" });
    const radios = within(login).getAllByRole("radio");
    for (const r of radios) expect(r).toBeEnabled();
    expect(radios.map((r) => r.closest("label")?.textContent)).toEqual(["로그인 없이 점검", "로그인해서 점검"]);
    expect(within(login).getByRole("radio", { name: "로그인 없이 점검" })).toBeChecked();
    expect(screen.queryByRole("status", { name: "로그인 상태" })).toBeNull();
    expect(screen.queryByText(/IDOR/)).toBeNull();
    expect(screen.queryByRole("region", { name: "시험 계정" })).toBeNull();
    expect(screen.queryByRole("radiogroup", { name: "로그인 방법" })).toBeNull();
    expect(screen.queryByPlaceholderText("Cookie: session=…")).toBeNull();
    const loginHead = screen.getByRole("heading", { name: "로그인" }).parentElement as HTMLElement;
    expect(loginHead).not.toHaveTextContent("연결 전");
    // '로그인해서 점검'을 고르면 계정 상자가 보인다. 주소 전에는 대상 시험 계정 유무를 몰라 상태 줄은 없다
    fireEvent.click(within(login).getByRole("radio", { name: "로그인해서 점검" }));
    expect(screen.queryByRole("status", { name: "로그인 상태" })).toBeNull();
    // 아이디 · 비밀번호는 시험 계정 화면과 같은 3줄(A · B 일반 회원, C 관리자 선택 — 사용자 12/07)이고 실제로 저장한다(대상 승인 전이라 막힘)
    const box = screen.getByRole("region", { name: "시험 계정" });
    expect(within(box).getByRole("button", { name: "저장" })).toBeDisabled();
    // 승인 전 안내 글은 없다(사용자 12/14) — [저장]이 꺼져 있는 것만
    expect(box).not.toHaveTextContent("대상이 승인되면");
    // 검증 전용 안내 문장은 새 점검에서 뺐다(사용자 12/11 — 시험 계정 화면에만)
    expect(box).not.toHaveTextContent("검증 전용으로 설정해");
    expect(box).not.toHaveTextContent("진행 중인 선택 검증의 로그인");
    const accounts = screen.getAllByLabelText(/^계정 [ABC] (아이디|비밀번호)$/);
    expect(accounts).toHaveLength(6);
    for (const el of accounts) {
      expect(el).toBeEnabled();
      expect(el).toHaveValue("");
    }
    fireEvent.change(accounts[0], { target: { value: "typed-local-id" } });
    fireEvent.change(accounts[1], { target: { value: "typed-local-secret" } });
    // 주소를 넣으면 대상 시험 계정 유무를 읽는다. 계정이 없는데 로그인해서를 골라 두었으면 계정 상자는 그대로 보이고, 계정을
    // 저장하거나 로그인 없이를 고르기 전에는 범위 확인을 막는다
    fireEvent.change(target, { target: { value: "https://target.example/" } });
    fireEvent.blur(screen.getByLabelText(/^사이트 주소$/));
    expect(await screen.findByRole("status", { name: "로그인 상태" })).toHaveTextContent(LOGIN_NEEDS_ACCOUNTS);
    expect(within(login).getByRole("radio", { name: "로그인해서 점검" })).toBeChecked();
    expect(screen.getByRole("region", { name: "시험 계정" })).toBeInTheDocument();
    tickStartConfirm();
    const blocked = screen.getAllByRole("button", { name: "승인 범위 확인" })[0];
    expect(blocked).toBeDisabled();
    expect(blocked.parentElement).toHaveTextContent("시험 계정을 저장하거나 '로그인 없이 점검'을 고르세요");
    fireEvent.click(within(login).getByRole("radio", { name: "로그인 없이 점검" }));
    // 모델: LLM 서버 주소 칸(사용자 12/07 Q4)도, 그 자리의 '설치 때 정한 로컬 모델 …' 안내 줄(사용자 12/15)도 없다.
    // 연결 상태는 지어내지 않는다
    expect(screen.queryByLabelText("LLM 서버 주소")).toBeNull();
    expect(screen.queryByText(/설치 때 정한/)).toBeNull();
    expect(screen.queryByText(/연결됨/)).toBeNull();
    // 점검 목표 · '기타'는 없다(사용자 12/07 Q3)
    expect(screen.queryByRole("group", { name: "점검 목표" })).toBeNull();
    expect(screen.queryByRole("checkbox", { name: "기타" })).toBeNull();
    // 주소 · 모델과 시작 확인만으로 범위 확인을 보낼 수 있다
    expect(screen.getAllByRole("button", { name: "승인 범위 확인" })[0]).toBeEnabled();
    // 2쪽(점검 범위 · 워커 수 · 쓰기 메서드 요청 안내)은 없앴다(사용자 11/24)
    expect(screen.queryByRole("radiogroup", { name: "점검 범위" })).toBeNull();
    expect(screen.queryByLabelText("워커 수")).toBeNull();
    expect(screen.queryByText("쓰기 요청 범위는 설치 정책과 진단 모드가 정합니다.")).toBeNull();
    // 승인 없이 쓰기 요청을 보내는 선택지는 없다 — 실행 허용은 설치 정책 · 진단 모드가 정함 (절대규칙 3 · 6, 리뷰 #479)
    expect(screen.queryByText(/승인 없이/)).toBeNull();
    expect(screen.queryByText("전체 허용")).toBeNull();
    // 저장하지 않은 계정 칸 값은 초안 요청에 실리지 않고, 로그인 없이는 서버 입력 without_test_accounts 로 간다
    fireEvent.click(screen.getAllByRole("button", { name: "승인 범위 확인" })[0]);
    await waitFor(() => expect(u.createURLDraft).toHaveBeenCalled());
    const sent = JSON.stringify(u.createURLDraft.mock.calls);
    for (const v of ["typed-local-id", "typed-local-secret"]) expect(sent).not.toContain(v);
    expect(u.createURLDraft.mock.calls[0][0]).toMatchObject({ without_test_accounts: true });
    // 요약 패널: 점검 목표 줄은 없다. 서버 값이 없는 점검 범위 줄은 '—' 와 연결 전 딱지. 로그인 줄은 읽은 그대로('로그인 없이')
    const sum = screen.getByRole("complementary", { name: "점검 요약" });
    expect([...sum.querySelectorAll("dt")].map((dt) => dt.textContent)).toEqual([
      "사이트",
      "로그인",
      "분석 모델",
      "점검 범위",
      "진단 모드",
    ]);
    // 탐색 흐름 없는 옛 설치는 고를 진단 모드가 없어 '—'(사용자 12/14 — '쓰기 요청' 줄을 '진단 모드' 줄로)
    expect(within(sum).getByText("진단 모드").nextElementSibling).toHaveTextContent(/^—$/);
    expect(within(sum).getByText("점검 범위").nextElementSibling).toHaveTextContent(/^— 연결 전/);
    expect(within(sum).getByText("로그인").nextElementSibling).toHaveTextContent(/^로그인 없이$/);
    // 탐색 흐름 없는 옛 설치 프로필은 점검 설정(진단 모드 · 제외 경로)이 없다
    expect(screen.queryByRole("heading", { name: "점검 설정" })).toBeNull();
    expect(screen.getByRole("group", { name: "대상 / 분석 모델 / 로그인" })).toBeInTheDocument();
    expect(screen.queryByLabelText(/^제외 경로/)).toBeNull();
    expect(u.readURLCatalog).toHaveBeenCalledTimes(1);
  });

  it("대상 시험 계정 유무를 읽지 못해도 '로그인해서'를 고르면 계정이 없다고 단정하지 않고, 서버 원래 동작(로그인해서)으로 보낸다 (규칙 5)", async () => {
    vi.mocked(teamApi.apiFetch).mockRejectedValue(new ApiError(503, "unavailable"));
    mount("new");
    fireEvent.change(await screen.findByLabelText(/^사이트 주소$/), {
      target: { value: "https://target.example/" },
    });
    fireEvent.blur(screen.getByLabelText(/^사이트 주소$/));
    // 처음엔 늘 '로그인 없이'(사용자 12/15)
    expect(screen.getByRole("radio", { name: "로그인 없이 점검" })).toBeChecked();
    fireEvent.click(screen.getByRole("radio", { name: "로그인해서 점검" }));
    await waitFor(() => expect(screen.getByRole("status", { name: "로그인 상태" })).toHaveTextContent(LOGIN_UNKNOWN));
    expect(screen.getByRole("radio", { name: "로그인해서 점검" })).toBeChecked();
    const sum = screen.getByRole("complementary", { name: "점검 요약" });
    expect(within(sum).getByText("로그인").nextElementSibling).toHaveTextContent(/^—$/);
    // 모르면 막지 않는다 — 서버가 시작할 때 있는 계정을 결속한다. 입력에 without_test_accounts 는 없다
    tickStartConfirm();
    await act(async () => {
      fireEvent.click(screen.getAllByRole("button", { name: "승인 범위 확인" })[0]);
    });
    expect(u.createURLDraft.mock.calls[0][0]).not.toHaveProperty("without_test_accounts");
  });

  // 시험 계정 화면은 로그인 방식 없음 경고에서만 열렸다(사용자 12/14). 로그인 칸 계정 줄 밑에서 열고, 승인된 대상이면 미리 고른다
  it("로그인 칸 [계정 관리]는 시험 계정 화면으로 가고, 승인된 대상이면 그 대상을 미리 고른다", async () => {
    // 대상 승인 칸이 승인으로 읽는 모양(주소 · TLS 고정값 · 경로 · 만료)이어야 새 점검이 그 대상을 승인된 대상으로 쓴다
    const approved = {
      id: `target-${"d".repeat(32)}`,
      origin: "https://target.example",
      state: "approved",
      path_prefixes: ["/"],
      methods: ["GET"],
      addresses: ["10.200.1.10"],
      tls_spki_sha256: "c".repeat(64),
      expires_at: "2099-01-01T00:00:00Z",
    };
    vi.mocked(teamApi.apiFetch).mockImplementation(async (path) => {
      const p = String(path);
      if (p.includes("targets/resolve")) return { target: approved } as never;
      if (p.endsWith("/accounts")) return { accounts: [{ label: "tester", credential_configured: true }] } as never;
      return { configured: true } as never;
    });
    const { goTo } = mount("new");
    const field = await screen.findByLabelText(/^사이트 주소$/);
    // 계정 상자는 '로그인해서 점검'을 골라야 보인다(처음엔 '로그인 없이', 사용자 12/15)
    fireEvent.click(screen.getByRole("radio", { name: "로그인해서 점검" }));
    // [계정 관리]는 [저장] 바로 옆 같은 줄에 있다(사용자 12/14 '칸 맞춰')
    expect(screen.getByRole("button", { name: "계정 관리" }).parentElement).toBe(
      screen.getByRole("button", { name: "저장" }).parentElement,
    );
    // 주소 전(대상 모름): 화면만 연다 — 고른 대상은 그대로
    const before = useWb.getState().focusTarget;
    fireEvent.click(screen.getByRole("button", { name: "계정 관리" }));
    expect(goTo).toHaveBeenLastCalledWith("classify");
    expect(useWb.getState().focusTarget).toBe(before);
    fireEvent.change(field, { target: { value: "https://target.example/app" } });
    fireEvent.blur(field);
    expect(await screen.findByText("인증됨")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "계정 관리" }));
    expect(goTo).toHaveBeenLastCalledWith("classify");
    expect(useWb.getState().focusTarget?.id).toBe(approved.id);
  });

  it("대상에 시험 계정이 있어도 처음엔 '로그인 없이 점검'이고(사용자 12/15), 로그인해서를 골랐다 되돌리면 계정 상자를 숨기고 서버 입력에 without_test_accounts 를 싣는다 (사용자 12/07)", async () => {
    vi.mocked(teamApi.apiFetch).mockImplementation(async (path) => {
      const p = String(path);
      if (p.includes("targets/resolve"))
        return { target: { id: "target-1", origin: "https://target.example", state: "approved" } } as never;
      if (p.endsWith("/accounts")) return { accounts: [{ label: "tester", credential_configured: true }] } as never;
      return { configured: true } as never;
    });
    mount("new");
    fireEvent.change(await screen.findByLabelText(/^사이트 주소$/), {
      target: { value: "https://target.example/app" },
    });
    fireEvent.blur(screen.getByLabelText(/^사이트 주소$/));
    // 계정이 있어도 처음엔 '로그인 없이'(사용자 12/15 — 전엔 로그인해서가 기본이었다)
    const login = screen.getByRole("radiogroup", { name: "로그인 여부" });
    const sum = screen.getByRole("complementary", { name: "점검 요약" });
    expect(within(login).getByRole("radio", { name: "로그인 없이 점검" })).toBeChecked();
    expect(screen.queryByRole("status", { name: "로그인 상태" })).toBeNull();
    expect(screen.queryByRole("region", { name: "시험 계정" })).toBeNull();
    await waitFor(() => expect(within(sum).getByText("로그인").nextElementSibling).toHaveTextContent(/^로그인 없이$/));
    // 로그인해서를 고르면 저장된 계정으로 로그인함을 알린다
    fireEvent.click(within(login).getByRole("radio", { name: "로그인해서 점검" }));
    await waitFor(() =>
      expect(screen.getByRole("status", { name: "로그인 상태" })).toHaveTextContent(LOGIN_WITH_ACCOUNTS),
    );
    expect(within(sum).getByText("로그인").nextElementSibling).toHaveTextContent("시험 계정 로그인");
    fireEvent.click(within(login).getByRole("radio", { name: "로그인 없이 점검" }));
    expect(screen.queryByRole("status", { name: "로그인 상태" })).toBeNull();
    expect(screen.queryByRole("region", { name: "시험 계정" })).toBeNull();
    expect(within(sum).getByText("로그인").nextElementSibling).toHaveTextContent(/^로그인 없이$/);
    tickStartConfirm();
    await act(async () => {
      fireEvent.click(screen.getAllByRole("button", { name: "승인 범위 확인" })[0]);
    });
    expect(u.createURLDraft.mock.calls[0][0]).toEqual({
      target_url: "https://target.example/app",
      profile_id: "profile-1",
      without_test_accounts: true,
    });
  });

  it("'이 주소로 다시 점검'은 이전 점검의 주소, 이름, 모델, 진단 모드, 제외 경로를 다 채우고, 권한 확인 줄은 다시 받는다(사용자 11/27, 12/15)", async () => {
    const limits = {
      format: "abc2lab.workbench-flow/v1" as const,
      max_pages: 10,
      max_endpoints: 20,
      max_response_bytes: 1000,
      allow_reversible_writes: false,
    };
    const second = { ...catalog.profiles[0], id: "profile-2", label: "두 번째", workflow: limits };
    u.readURLCatalog.mockResolvedValue({
      ...catalog,
      profiles: [{ ...catalog.profiles[0], workflow: limits }, second],
    });
    act(() =>
      useWb.getState().nPrefill("https://target.example/app", {
        display_name: "쇼핑몰 정기 점검",
        profile_id: "profile-2",
        workflow_mode: "ai_auto_v1",
        excluded_paths: "/logout\n/delete",
      }),
    );
    mount("new");
    const target = await screen.findByLabelText(/^사이트 주소$/);
    await waitFor(() => expect(target).toHaveValue("https://target.example/app"));
    expect(screen.getByLabelText("점검 이름 (선택)")).toHaveValue("쇼핑몰 정기 점검");
    await waitFor(() => expect(screen.getByLabelText("모델")).toHaveValue("profile-2"));
    expect(screen.getByRole("radio", { name: /AI 자동 승인/ })).toBeChecked();
    expect(screen.getByLabelText(/^제외 경로/)).toHaveValue("/logout, /delete");
    // 로그인해서 돈 회차는 '로그인해서'를 골라 둔다(새 점검 기본은 '로그인 없이', 사용자 12/15)
    expect(screen.getByRole("radio", { name: "로그인해서 점검" })).toBeChecked();
    // 권한 확인 줄은 이번 점검의 진술이라 미리 체크하지 않는다
    expect(authBox()).not.toBeChecked();
    tickStartConfirm();
    await act(async () => {
      fireEvent.click(screen.getAllByRole("button", { name: "승인 범위 확인" })[0]);
    });
    expect(u.createURLDraft.mock.calls[0][0]).toEqual({
      target_url: "https://target.example/app",
      profile_id: "profile-2",
      display_name: "쇼핑몰 정기 점검",
      workflow_mode: "ai_auto_v1",
      excluded_paths: "/logout\n/delete",
    });
  });

  it("작업 이름 칸은 없고, 탐색 흐름이 있는 프로필만 '점검 설정' 칸(진단 모드 · 제외 경로)이 보인다 (시안 v39)", async () => {
    const limits = {
      format: "abc2lab.workbench-flow/v1" as const,
      max_pages: 10,
      max_endpoints: 20,
      max_response_bytes: 1000,
      allow_reversible_writes: false,
    };
    u.readURLCatalog.mockResolvedValue({ ...catalog, profiles: [{ ...catalog.profiles[0], workflow: limits }] });
    mount("new");
    const target = await screen.findByLabelText(/^사이트 주소$/);
    // 점검 이름은 선택 칸(사용자 11/18)
    expect(screen.getByLabelText("점검 이름 (선택)")).toHaveValue("");
    // 칸 아래 안내 문장은 두지 않는다(사용자 11/23)
    expect(screen.getByLabelText("점검 이름 (선택)")).not.toHaveAccessibleDescription();
    // 점검 설정(진단 모드 · 제외 경로 · 시작 확인)은 1쪽 맨 아래(사용자 11/24, 원래 2쪽)
    expect(screen.getByRole("heading", { name: "점검 설정" })).toBeInTheDocument();
    fireEvent.change(target, { target: { value: "https://target.example/" } });
    // 제외 경로 칸의 흐린 예시는 안전 장치 (?) 메모와 같은 주소 (시안 v50)
    // 한 줄에 쉼표로 나눠 적는다(사용자 11/24)
    // 칸 이름은 '제외 경로'만(사용자 12/15)
    expect(screen.getByLabelText(/^제외 경로$/)).toHaveAttribute("placeholder", "/logout, /delete");
    // 점검 이름 없이 주소와 시작 확인만으로 범위 확인을 보낼 수 있고, 입력에 display_name 이 없다
    tickStartConfirm();
    const send = screen.getAllByRole("button", { name: "승인 범위 확인" })[0];
    expect(send).toBeEnabled();
    await act(async () => {
      fireEvent.click(send);
    });
    // 로그인 여부를 안 고르면 '로그인 없이'(사용자 12/15)
    expect(u.createURLDraft.mock.calls[0][0]).toEqual({
      target_url: "https://target.example/",
      profile_id: "profile-1",
      workflow_mode: "user_approval_v1",
      without_test_accounts: true,
    });
  });

  it("제외 경로는 한 줄에 쉼표로 나눠 적고, 서버에는 줄마다 하나로 보낸다 (사용자 11/24)", async () => {
    const limits = {
      format: "abc2lab.workbench-flow/v1" as const,
      max_pages: 10,
      max_endpoints: 20,
      max_response_bytes: 1000,
      allow_reversible_writes: false,
    };
    u.readURLCatalog.mockResolvedValue({ ...catalog, profiles: [{ ...catalog.profiles[0], workflow: limits }] });
    mount("new");
    fireEvent.change(await screen.findByLabelText(/^사이트 주소$/), {
      target: { value: "https://target.example/" },
    });
    const excl = screen.getByLabelText(/^제외 경로/);
    expect(excl.tagName).toBe("INPUT");
    // 쉼표 앞뒤 공백 · 빈 칸은 지운다
    fireEvent.change(excl, { target: { value: " /logout ,/delete, , /api/reset " } });
    expect(excl).toHaveValue(" /logout ,/delete, , /api/reset ");
    tickStartConfirm();
    await act(async () => {
      fireEvent.click(screen.getAllByRole("button", { name: "승인 범위 확인" })[0]);
    });
    expect(u.createURLDraft.mock.calls[0][0].excluded_paths).toBe("/logout\n/delete\n/api/reset");
  });

  it("제외 경로 한 줄 ↔ 줄 바꾸기는 서로 되돌아온다", () => {
    expect(excludedLines("/a, /b,/c")).toBe("/a\n/b\n/c");
    expect(excludedLines(" , ")).toBe("");
    expect(excludedOneLine("/a\n/b\n")).toBe("/a, /b");
    expect(excludedLines(excludedOneLine(EXCLUDE_EXAMPLE))).toBe(EXCLUDE_EXAMPLE);
  });

  it("점검 이름을 쓰면 앞뒤 공백을 뺀 이름이 display_name 으로 가고, 제어 문자는 칸에 남지 않는다", async () => {
    u.readURLCatalog.mockResolvedValue(catalog);
    mount("new");
    fireEvent.change(await screen.findByLabelText(/^사이트 주소$/), {
      target: { value: "https://target.example/" },
    });
    const name = screen.getByLabelText("점검 이름 (선택)");
    fireEvent.change(name, { target: { value: "  쇼핑몰\t주문 점검  " } });
    expect(name).toHaveValue("  쇼핑몰주문 점검  ");
    tickStartConfirm();
    await act(async () => {
      fireEvent.click(screen.getAllByRole("button", { name: "승인 범위 확인" })[0]);
    });
    expect(u.createURLDraft.mock.calls[0][0]).toMatchObject({
      target_url: "https://target.example/",
      display_name: "쇼핑몰주문 점검",
    });
  });

  // 범위 확인 전 요약의 쓰기 줄은 고른 모드를 따른다. AI 자동 모드는 대상이 쓰기를 승인했으면 건별 확인 없이
  // 보낸다(C21, #525 이경준 리뷰). 안전 장치 목록의 같은 뜻 줄은 요약 줄과 겹쳐 뺐다(사용자 11/18)
  it("범위 확인 전 쓰기 안내가 진단 모드를 따른다", async () => {
    const limits = {
      format: "abc2lab.workbench-flow/v1" as const,
      max_pages: 10,
      max_endpoints: 20,
      max_response_bytes: 1000,
      allow_reversible_writes: true,
    };
    u.readURLCatalog.mockResolvedValue({ ...catalog, profiles: [{ ...catalog.profiles[0], workflow: limits }] });
    mount("new");
    fireEvent.change(await screen.findByLabelText(/^사이트 주소$/), {
      target: { value: "https://target.example/" },
    });
    const sum = screen.getByRole("complementary", { name: "점검 요약" });
    // 요약 '진단 모드' 줄은 점검 설정 라디오와 같은 이름(사용자 12/14 — 전엔 '쓰기 요청 · 승인 후 전송'으로 이름이 달랐다)
    const modeRow = () => within(sum).getByText("진단 모드").nextElementSibling;
    expect(within(sum).queryByText("쓰기 요청")).toBeNull();
    expect(modeRow()).toHaveTextContent(/^사용자 승인$/);
    expect(within(sum).queryByText("쓰기 요청은 승인 후 전송")).toBeNull();
    fireEvent.click(screen.getByRole("radio", { name: /AI 자동 승인/ }));
    expect(modeRow()).toHaveTextContent(/^AI 자동 승인$/);
    expect(within(sum).queryByText("대상이 쓰기를 승인했으면 건별 확인 없이 전송")).toBeNull();
    // 사이트 줄과 겹치는 '이 사이트에만 요청' · 늘 같은 '모든 요청 · 승인 기록 남김'도 없다
    expect(within(sum).queryByText("이 사이트에만 요청")).toBeNull();
    expect(within(sum).queryByText("모든 요청 / 승인 기록 남김")).toBeNull();
  });

  // 쓰기 동의 줄은 주소를 넣기 전부터 오른쪽 약관 동의에 늘 있다(사용자 12/15 '계속 뜨게'). 주소 전엔 꺼져 있다
  it("쓰기를 허용한 설치면 쓰기 동의 줄이 주소 전부터 약관 동의에 꺼진 채 있다 (사용자 12/15)", async () => {
    const limits = {
      format: "abc2lab.workbench-flow/v1" as const,
      max_pages: 10,
      max_endpoints: 20,
      max_response_bytes: 1000,
      allow_reversible_writes: true,
    };
    u.readURLCatalog.mockResolvedValue({ ...catalog, profiles: [{ ...catalog.profiles[0], workflow: limits }] });
    mount("new");
    expect(await screen.findByLabelText(/^사이트 주소$/)).toHaveValue("");
    const terms = screen.getByRole("group", { name: "약관 동의" });
    const write = await within(terms).findByRole("checkbox", { name: /^시험 환경입니다/ });
    expect(write).toBeDisabled();
    expect(write.closest("label")).toHaveAttribute("title", "점검할 사이트 주소를 먼저 넣으세요");
  });

  it("제외 경로 흐린 예시는 실제 입력 검사를 통과하고, query 가 든 값은 막힌다 (경로 단위)", () => {
    const mode = "user_approval_v1" as const;
    expect(url.urlDiagnosisInput("https://target.example/", "profile-1", "", mode, EXCLUDE_EXAMPLE)).toEqual({
      target_url: "https://target.example/",
      profile_id: "profile-1",
      workflow_mode: mode,
      excluded_paths: EXCLUDE_EXAMPLE,
    });
    expect(() => url.urlDiagnosisInput("https://target.example/", "profile-1", "", mode, "/delete?id=3")).toThrow();
  });

  it("탐색 흐름이 없는 옛 설치 프로필은 '점검 설정'(진단 모드, 제외 경로)이 없고 권한 확인은 요약에 있다 (사용자 12/07, 12/15)", async () => {
    mount("new");
    await screen.findByLabelText(/^사이트 주소$/);
    expect(screen.queryByRole("heading", { name: "점검 설정" })).toBeNull();
    expect(screen.queryByRole("radiogroup", { name: "진단 모드" })).toBeNull();
    expect(authBox()).toBeInTheDocument();
    expect(screen.queryByLabelText(/^제외 경로/)).toBeNull();
    expect(screen.queryByLabelText(/작업 이름/)).toBeNull();
  });

  it.each([404, 501])("%s 이면 설치 안내만 표시하고 진단 생성은 막는다", async (status) => {
    u.readURLCatalog.mockRejectedValue(new ApiError(status, "unsupported"));
    mount("new");
    expect(await screen.findByRole("alert")).toHaveTextContent("설치");
    expect(screen.queryByLabelText(/^사이트 주소$/)).toBeNull();
    expect(useUrl.getState().cap.kind).toBe("unavailable");
    expect(u.createURLDraft).not.toHaveBeenCalled();
  });

  it("확인 불가(503)면 어느 쪽으로도 만들지 않고, 다시 시도는 catalog 만 다시 읽는다", async () => {
    u.readURLCatalog.mockRejectedValueOnce(new ApiError(503, "preparation_service_unavailable"));
    mount("new");
    expect(await screen.findByRole("alert")).toHaveTextContent("준비 서비스의 응답을 확인하지 못했어요");
    expect(screen.queryByLabelText(/^사이트 주소$/)).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "다시 조회" }));
    expect(await screen.findByLabelText(/^사이트 주소$/)).toBeInTheDocument();
    expect(u.readURLCatalog).toHaveBeenCalledTimes(2);
    expect(u.createURLDraft).not.toHaveBeenCalled();
  });

  it("로그인 전에는 확인 중으로 두고 catalog 를 부르지 않는다", () => {
    setLiveAuthState("login");
    mount("new");
    expect(screen.getByRole("status")).toHaveTextContent("URL 진단 서비스를 확인하는 중");
    expect(u.readURLCatalog).not.toHaveBeenCalled();
  });
});

describe("새 점검 → 범위 확인 (URL 진단)", () => {
  it("새 점검은 한 쪽: 대상 · 분석 모델 · 로그인 · 점검 설정이 차례로, 주소 칸 Enter 는 범위 확인 제출 (2쪽 없음, 사용자 11/24)", async () => {
    // 점검 설정 칸은 탐색 흐름이 있는 설치만 그린다(사용자 12/07 — 새 설치는 탐색 흐름 필수)
    const limits = {
      format: "abc2lab.workbench-flow/v1" as const,
      max_pages: 10,
      max_endpoints: 20,
      max_response_bytes: 1000,
      allow_reversible_writes: false,
    };
    u.readURLCatalog.mockResolvedValue({ ...catalog, profiles: [{ ...catalog.profiles[0], workflow: limits }] });
    mount("new");
    const target = await screen.findByLabelText(/^사이트 주소$/);
    const order = ["대상", "분석 모델", "로그인", "점검 설정"].map((name) => screen.getByRole("heading", { name }));
    for (let i = 1; i < order.length; i++)
      expect(order[i - 1].compareDocumentPosition(order[i]) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(screen.getByRole("radiogroup", { name: "LLM 실행 위치" })).toBeVisible();
    const modes = screen.getByRole("radiogroup", { name: "진단 모드" });
    expect(modes).toBeVisible();
    // 두 모드는 이름만 — 밑 설명 문장은 뺐다(사용자 12/14)
    expect(modes).toHaveTextContent(/^사용자 승인AI 자동 승인$/);
    // 2쪽 칸(추가 설정 · 점검 범위 · 워커 수)과 쪽 이동 버튼은 없다
    expect(screen.queryByRole("heading", { name: "추가 설정" })).toBeNull();
    expect(screen.queryByLabelText("워커 수")).toBeNull();
    expect(screen.queryByRole("button", { name: /다음/ })).toBeNull();
    expect(screen.queryByRole("button", { name: "이전" })).toBeNull();
    // 권한 확인 줄은 오른쪽 요약 '약관 동의'에 둔다
    const summary = screen.getByRole("complementary", { name: "점검 요약" });
    expect(within(summary).getByRole("heading", { name: "약관 동의" })).toBeInTheDocument();
    expect(summary).toContainElement(authBox());
    expect(screen.getByRole("group", { name: "대상 / 분석 모델 / 로그인 / 점검 설정" })).not.toContainElement(
      authBox(),
    );
    // 주소 칸 Enter(폼 제출)는 범위 확인 — 약관 동의 전에는 초안을 만들지 않는다
    fireEvent.change(target, { target: { value: "https://target.example/" } });
    fireEvent.submit(target.closest("form") as HTMLFormElement);
    expect(u.createURLDraft).not.toHaveBeenCalled();
    tickStartConfirm();
    await act(async () => {
      fireEvent.submit(target.closest("form") as HTMLFormElement);
    });
    expect(u.createURLDraft).toHaveBeenCalledTimes(1);
  });

  it("요약 패널 사이트 줄은 친 주소 그대로 — https:// 까지 친 뒤 더 쳐도 앞이 사라지지 않는다(사용자 12/14)", async () => {
    mount("new");
    const target = await screen.findByLabelText(/^사이트 주소$/);
    const summary = screen.getByRole("complementary", { name: "점검 요약" });
    const siteRow = () => within(summary).getByText("사이트").nextElementSibling;
    expect(siteRow()).toHaveTextContent(/^—$/);
    for (const typed of ["https://", "https://s", "https://shop.example.test", "https://shop.example.test/api"]) {
      fireEvent.change(target, { target: { value: typed } });
      expect(siteRow()).toHaveTextContent(new RegExp(`^${typed.replaceAll(".", "\\.")}$`));
    }
  });

  it("바닥 줄에는 [승인 범위 확인] 하나와 막힌 이유뿐 · 입력 묶음과 요약 패널에는 진행 버튼이 없다", async () => {
    mount("new");
    const target = await screen.findByLabelText(/^사이트 주소$/);
    const form = target.closest("form") as HTMLFormElement;
    const group = screen.getByRole("group", { name: "대상 / 분석 모델 / 로그인" });
    const summary = screen.getByRole("complementary", { name: "점검 요약" });
    // 화면 머리에는 [취소]만 (계정 분류 버튼은 두지 않는다)
    expect(screen.getByRole("link", { name: "취소" })).toHaveAttribute("href", "#dashboard");
    expect(screen.queryByRole("link", { name: "계정 분류" })).toBeNull();
    const send = within(form).getByRole("button", { name: "승인 범위 확인" });
    expect(send).toHaveAttribute("type", "submit");
    expect(send).toBeDisabled();
    expect(group.contains(send)).toBe(false);
    expect(within(summary).queryByRole("button", { name: /승인 범위 확인|다음/ })).toBeNull();
    expect(send.parentElement?.lastElementChild).toBe(send);
    expect(send.parentElement).toHaveTextContent("주소를 입력하세요");
    fireEvent.change(target, { target: { value: "https://target.example/" } });
    expect(send.parentElement).not.toHaveTextContent("주소를 입력하세요");
    tickStartConfirm();
    expect(send).toBeEnabled();
  });

  it("외부 API 는 설치된 외부 프로필이 없어도 눌러 칸 모양(제공자 · API 키 · 경고)을 보고, 범위 확인은 보내지 않는다", async () => {
    mount("new");
    const target = await screen.findByLabelText(/^사이트 주소$/);
    fireEvent.change(target, { target: { value: "https://target.example/" } });
    // 분석 모델은 1쪽 대상 밑(사용자 11/24)
    const ext = screen.getByRole("radio", { name: "외부 API" });
    expect(ext).toBeEnabled();
    fireEvent.click(ext);
    expect(ext).toBeChecked();
    expect(screen.getByLabelText("제공자")).toHaveDisplayValue("설치된 외부 모델 없음");
    expect(screen.getByText(/운영자가 외부 모델 승인/)).toBeInTheDocument();
    // 외부 제공자 전송 안내 상자는 뺐다(사용자 11/24, 팀 공유)
    expect(screen.queryByText(/대상 데이터와 프롬프트가 외부 제공자로 전송됩니다/)).toBeNull();
    const send = screen.getByRole("button", { name: "승인 범위 확인" });
    expect(send).toBeDisabled();
    expect(send.parentElement).toHaveTextContent("설치된 외부 모델 프로필이 없습니다");
    // 1쪽에서 로컬로 돌아오면 모델 칸 · 범위 확인이 그대로
    fireEvent.click(screen.getByRole("radio", { name: "로컬 실행" }));
    expect(screen.getByLabelText("모델")).toBeInTheDocument();
    tickStartConfirm();
    expect(screen.getByRole("button", { name: "승인 범위 확인" })).toBeEnabled();
  });

  it("탐색 흐름이 없는 옛 설치 프로필은 진단 모드를 그리지 않고 초안에 넣지 않는다 (사용자 12/07)", async () => {
    mount("new");
    const target = await screen.findByLabelText(/^사이트 주소$/);
    fireEvent.change(target, { target: { value: "https://target.example/" } });
    expect(screen.queryByRole("radiogroup", { name: "진단 모드" })).toBeNull();
    tickStartConfirm();
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "승인 범위 확인" }));
    });
    expect(u.createURLDraft.mock.calls[0][0]).toEqual({
      target_url: "https://target.example/",
      profile_id: "profile-1",
      without_test_accounts: true,
    });
  });

  it("범위 확인한 진단을 이어 보면 입력이 잠긴 이유와 [새로 입력]을 알린다", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue({ ...draft, revision: 2, reason_code: "approval_required" });
    mount("new");
    await waitFor(() => expect(screen.getByText(/범위 확인한 입력은 잠겨 있습니다/)).toBeInTheDocument());
    expect(screen.getByRole("button", { name: "새로 입력" })).toBeEnabled();
    expect(screen.getByLabelText(/^사이트 주소$/)).toBeDisabled();
  });

  it("끝난 점검을 보다가 새 점검에 오면 그 점검을 떼고 바로 빈 입력 — 잠금 안내 · [새로 입력] 없음(사용자 11/24)", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(completed);
    mount("new");
    await waitFor(() => expect(screen.getByLabelText(/^사이트 주소$/)).toBeEnabled());
    expect(screen.getByLabelText(/^사이트 주소$/)).toHaveValue("");
    expect(useUrl.getState().handle).toBeNull();
    expect(screen.queryByText(/입력이 잠겨 있습니다/)).toBeNull();
    expect(screen.queryByRole("button", { name: "새로 입력" })).toBeNull();
    fireEvent.change(screen.getByLabelText(/^사이트 주소$/), { target: { value: "https://target.example/" } });
    // 입력이 잠기지 않았다: 모델을 고를 수 있다
    expect(screen.getByLabelText("모델")).toBeEnabled();
  });

  it("범위 확인 뒤 단계(승인 범위 다시 확인)는 요약 패널에, 바닥 줄에는 진행 버튼 · 패널 여는 버튼이 없다", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue({ ...draft, revision: 2, reason_code: "approval_required" });
    mount("new");
    const again = await screen.findByRole("button", { name: "승인 범위 다시 확인" });
    const summary = screen.getByRole("complementary", { name: "점검 요약" });
    const form = (await screen.findByLabelText(/^사이트 주소$/)).closest("form") as HTMLFormElement;
    expect(summary.contains(again)).toBe(true);
    expect(form.contains(again)).toBe(false);
    // 패널을 접어도 바닥 줄에 패널 여는 버튼('시작 단계 보기')을 두지 않는다
    expect(within(form).queryByRole("button", { name: "시작 단계 보기" })).toBeNull();
    // 범위 확인은 이미 했고 다시 확인은 패널에 있어 바닥 줄에 진행 버튼이 없다(쪽 이동도 없음)
    expect(within(form).queryByRole("button", { name: /승인 범위|다음|이전/ })).toBeNull();
  });

  it("주소를 지우면 주소 밑에 입력 안내, 처음 빈 칸에는 띄우지 않는다 (시안 #nHost)", async () => {
    mount("new");
    const target = await screen.findByLabelText(/^사이트 주소$/);
    const line = document.getElementById("luHost") as HTMLElement;
    expect(line).toBeEmptyDOMElement();
    fireEvent.change(target, { target: { value: "https://target.example/" } });
    expect(line).toBeEmptyDOMElement();
    fireEvent.change(target, { target: { value: "" } });
    // 치는 중에는 띄우지 않고, 손을 멈추면 띄운다
    expect(line).toBeEmptyDOMElement();
    await waitFor(() => expect(line).toHaveTextContent("점검할 사이트 주소를 입력하세요."), { timeout: 2000 });
  });

  it("주소를 치는 동안은 주소 밑 형식 안내가 생겼다 사라지지 않는다 — 멈추거나 칸을 떠나면 보인다 (사용자 12/11)", async () => {
    mount("new");
    const target = await screen.findByLabelText(/^사이트 주소$/);
    const line = document.getElementById("luHost") as HTMLElement;
    // 치는 중간 모양(형식 틀림 · 맞음이 번갈아)마다 줄이 생기면 밑 칸이 흔들린다
    for (const v of [
      "h",
      "https://",
      "https://t",
      "https://target.",
      "https://target.example:",
      "https://target.example:9",
    ]) {
      fireEvent.change(target, { target: { value: v } });
      expect(line).toBeEmptyDOMElement();
    }
    fireEvent.change(target, { target: { value: "https://target.example:" } });
    expect(line).toBeEmptyDOMElement();
    await waitFor(() => expect(line).toHaveTextContent("주소 형식을 확인하세요."), { timeout: 2000 });
    // 다시 치면 바로 걷고, 칸을 떠나면 기다리지 않고 보인다
    fireEvent.change(target, { target: { value: "ftp://target.example/" } });
    expect(line).toBeEmptyDOMElement();
    fireEvent.blur(target);
    expect(line).toHaveTextContent("http 또는 https 주소만 받습니다.");
  });

  it("주소를 치는 동안은 대상 승인 · 시험 계정 유무를 글자마다 묻지 않고, 멈추면 그 주소로 묻는다 (사용자 12/11)", async () => {
    mount("new");
    const target = await screen.findByLabelText(/^사이트 주소$/);
    const asked = () =>
      vi
        .mocked(teamApi.apiFetch)
        .mock.calls.map(([path]) => String(path))
        .filter((path) => path.includes("targets/resolve"))
        .map((path) => decodeURIComponent(path.split("url=")[1] ?? ""));
    const before = asked().length;
    // 글자마다 물으면 답이 올 때마다 승인 칸 · 로그인 줄이 바뀌어 밑 칸이 흔들린다
    for (const v of [
      "https://t",
      "https://ta",
      "https://target.ex",
      "https://target.example/",
      "https://target.example/app",
    ]) {
      fireEvent.change(target, { target: { value: v } });
      await act(() => Promise.resolve());
    }
    expect(asked()).toHaveLength(before);
    fireEvent.blur(target);
    await waitFor(() => expect(asked().slice(before)).toContain("https://target.example/app"));
    expect(new Set(asked().slice(before))).toEqual(new Set(["https://target.example/app"]));
  });

  it("이어 보는 점검이 아직 도는 중이면 주소 밑에 '이미 점검 중인 사이트'와 진행 중 점검 링크", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(running);
    mount("new");
    const link = await screen.findByRole("link", { name: "진행 중 점검 보기" });
    expect(link).toHaveAttribute("href", "#running");
    expect(document.getElementById("luHost")).toHaveTextContent("이미 점검 중인 사이트");
    expect(screen.getByLabelText(/^사이트 주소$/)).toBeDisabled();
  });

  it("URL · 프로필로 초안을 한 번 만들고 범위 확인까지 한 뒤 서버가 정한 범위를 오른쪽에 보인다", async () => {
    // 서버는 받은 입력을 그대로 돌려준다(기본 '로그인 없이' 포함). 입력이 다르면 화면이 응답을 버린다
    const confirmedDraft = {
      ...draft,
      input: { ...draft.input, without_test_accounts: true as const },
    };
    const confirmedReady = { ...ready, input: confirmedDraft.input };
    u.createURLDraft.mockResolvedValue(confirmedDraft);
    u.commandURLDiagnosis.mockResolvedValue(confirmedReady);
    u.readURLStatus.mockResolvedValue(confirmedReady);
    const { goTo } = mount("new");
    const target = (await screen.findByLabelText(/^사이트 주소$/)) as HTMLInputElement;
    const send = () => screen.getAllByRole("button", { name: "승인 범위 확인" });
    // 주소가 없거나 틀리면 범위 확인 버튼이 꺼져 있다(한 쪽, 사용자 11/24)
    expect(send()[0]).toBeDisabled();
    fireEvent.change(target, { target: { value: "ftp://target.example/" } });
    fireEvent.blur(target);
    expect(screen.getAllByText("http 또는 https 주소만 받습니다.").length).toBeGreaterThan(0);
    expect(send()[0]).toBeDisabled();
    fireEvent.change(target, { target: { value: "https://target.example/" } });
    expect((screen.getByLabelText("모델") as HTMLSelectElement).value).toBe("profile-1");
    // 범위 확인 전에는 서버 범위가 없다
    expect(screen.queryByText("승인된 사이트 및 경로에만 요청")).toBeNull();
    // 권한 확인 한 줄(오른쪽 약관 동의)이 있어야 범위 확인을 보낼 수 있다: 없으면 꺼져 있고, 눌러도 초안을 만들지 않는다
    expect(send()[0]).toBeDisabled();
    // 바닥 줄 '오른쪽 약관 동의 두 가지에 체크하세요'와 약관 동의 밑 안내 글은 뺐다(사용자 12/15) — 버튼만 꺼져 있다
    expect(send()[0].parentElement).not.toHaveTextContent(/약관 동의/);
    expect(screen.queryByText(/두 확인은|둘 다 체크해야|모두 체크해야/)).toBeNull();
    fireEvent.submit(target.closest("form") as HTMLFormElement);
    expect(u.createURLDraft).not.toHaveBeenCalled();
    fireEvent.click(authBox());
    expect(send()[0]).toBeEnabled();
    await act(async () => {
      fireEvent.click(send()[0]);
    });
    expect(u.createURLDraft).toHaveBeenCalledTimes(1);
    const [input, key, who] = u.createURLDraft.mock.calls[0];
    // 로그인 여부를 안 고르면 '로그인 없이'(사용자 12/15)
    expect(input).toEqual({
      target_url: "https://target.example/",
      profile_id: "profile-1",
      without_test_accounts: true,
    });
    expect(typeof key).toBe("string");
    expect(who).toBe(owner);
    expect(u.commandURLDiagnosis).toHaveBeenCalledWith(confirmedDraft, "validate", owner);
    // 같은 화면에서 서버가 돌려준 범위 · 상한과 시작 단계가 나온다(다른 화면으로 가지 않는다)
    expect(await screen.findByText("승인된 사이트 및 경로에만 요청")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "점검 시작" })).toBeDisabled();
    expect(goTo).not.toHaveBeenCalled();
    // 조회 핸들만 남는다(영수증 키 · 결속). 입력은 잠긴다.
    const saved = url.readURLHandle(owner);
    expect(saved).toMatchObject({ creationKey: key, id: ready.id, revision: ready.revision });
    expect(target).toBeDisabled();
    expect(useUrl.getState().job?.state).toBe("ready");
    // 범위 확인 뒤에도 이번에 체크한 권한 확인 줄은 그대로(고칠 수 없게) 보인다
    expect(authBox()).toBeChecked();
    expect(authBox()).toBeDisabled();
  });

  it("범위 확인: 서버가 돌려준 범위를 보이고, 확인 상자를 켜야 한 번만 시작한다", async () => {
    saveHandle();
    u.commandURLDiagnosis.mockResolvedValue(preparing);
    const { goTo } = mount("new");
    expect(await screen.findByText("https://target.example / / / GET")).toBeInTheDocument();
    const summary = screen.getByRole("complementary", { name: "점검 요약" });
    // 상한 · 승인 만료는 한 줄(사용자 11/19): '요청 n회 · 시간 · 승인 만료 HH:MM'. 로컬 모델이라 비용은 없다
    const limit = within(summary).getByText("상한").parentElement as HTMLElement;
    // 시험 범위의 만료(2030-01-01)는 오늘이 아니라 날짜도 붙는다
    expect(limit.querySelector("small")?.textContent).toMatch(/^요청 3회 \/ 1분 \/ 승인 만료 \d\d-\d\d \d\d:\d\d$/);
    expect(summary).not.toHaveTextContent("모델 요청");
    const start = screen.getByRole("button", { name: "점검 시작" });
    expect(screen.getByRole("complementary", { name: "점검 요약" }).contains(start)).toBe(true);
    expect(start).toBeDisabled();
    fireEvent.click(startConsent());
    expect(start).toBeEnabled();
    await act(async () => {
      fireEvent.click(start);
      fireEvent.click(start);
    });
    expect(u.commandURLDiagnosis).toHaveBeenCalledTimes(1);
    const [job, action, who, key] = u.commandURLDiagnosis.mock.calls[0];
    expect(job).toEqual(ready);
    expect(action).toBe("start");
    expect(who).toBe(owner);
    expect(typeof key).toBe("string");
    await waitFor(() => expect(goTo).toHaveBeenCalledWith("live"));
    expect(url.readURLHandle(owner)).toMatchObject({ startKey: key, bindingLocked: true });
    // 시작 뒤에는 같은 진단을 다시 시작하지 않는다
    expect(screen.queryByRole("button", { name: "점검 시작" })).toBeNull();
  });

  // 외부 전송 동의는 설치 단위(2026-11-26)라 시작 확인 문구는 비용 상한 · 범위만 말한다.
  it("외부 모델 시작 확인은 비용 · 범위만 말하고 그 확인을 lib에 넘긴다", async () => {
    saveHandle();
    u.readURLCatalog.mockResolvedValue({ ...catalog, profiles: [{ ...catalog.profiles[0], model: externalModel }] });
    u.readURLStatus.mockResolvedValue(externalReady);
    u.commandURLDiagnosis.mockResolvedValue({ ...preparing, scope: externalReady.scope });
    mount("new");
    const consent = await screen.findByRole("checkbox", { name: /비용 상한 안에서 위 범위로 점검을 시작합니다/ });
    expect(consent).toHaveAccessibleName(/이 설치의 외부 전송 동의를 따릅니다/);
    expect(consent).not.toHaveAccessibleName(/책임은 사용자에게/);
    // 범위 확인 뒤에도 요약 분석 모델 줄이 연결 방식(OpenRouter)을 말하고 안전 장치의 외부 전송 줄은 없다(사용자 12/15).
    // 실제 제공자 이름은 적지 않는다
    const sum = screen.getByRole("complementary", { name: "점검 요약" });
    expect(within(sum).getByText("분석 모델").nextElementSibling).toHaveTextContent(/^합성 모델 \(OpenRouter\)$/);
    expect(within(sum).queryByText("외부 모델로 대상 응답 전송")).toBeNull();
    expect(within(sum).queryByText(externalModel.provider, { exact: false })).toBeNull();
    expect(consent).not.toBeChecked();
    const start = screen.getByRole("button", { name: "점검 시작" });
    expect(start).toBeDisabled();
    fireEvent.click(start);
    expect(u.commandURLDiagnosis).not.toHaveBeenCalled();
    fireEvent.click(consent);
    fireEvent.click(start);
    // 시작 확인은 external_transfer_confirmed 로 실린다 — 제품 설치는 설치 동의로 판정하고, 제품이 아닌 URL 준비 경로는
    // 이 칸을 회차 확인으로 쓴다(#965 리뷰 최민준 P2)
    await waitFor(() =>
      expect(u.commandURLDiagnosis).toHaveBeenCalledWith(externalReady, "start", owner, expect.any(String), {
        externalTransferConfirmed: true,
      }),
    );
    expect(sessionStorage.getItem("abc2lab.urlDiagnosisHandle.v2")).not.toContain("externalTransferConfirmed");
  });
  it("외부 모델 + 탐색 프로필이면 외부 CDN 사전고지를 띄운다", async () => {
    const limits = {
      format: "abc2lab.workbench-flow/v1" as const,
      max_pages: 10,
      max_endpoints: 20,
      max_response_bytes: 1000,
      allow_reversible_writes: false,
    };
    saveHandle();
    u.readURLCatalog.mockResolvedValue({
      ...catalog,
      profiles: [{ ...catalog.profiles[0], model: externalModel, workflow: limits }],
    });
    u.readURLStatus.mockResolvedValue(externalReady);
    mount("new");
    expect(
      await screen.findByText(/브라우저 탐색은 외부 자원\(CDN 등\)을 외부 호스트에서 받습니다/),
    ).toBeInTheDocument();
    // 범위 확인 뒤 안전 장치에 외부 전송 줄은 없고(사용자 12/15, 요약 분석 모델 줄이 말한다) 승인된 비용 상한은 상한 줄에 보인다.
    expect(screen.queryByText("외부 모델로 대상 응답 전송")).toBeNull();
    const limit = screen.getByText("상한").parentElement as HTMLElement;
    expect(limit.querySelector("small")).toHaveTextContent(/ \/ 비용 \$6 \/ 승인 만료 (\d\d-\d\d )?\d\d:\d\d$/);
  });
  it("로컬 모델(완전 로컬)에서는 외부 CDN 사전고지를 띄우지 않는다", async () => {
    const limits = {
      format: "abc2lab.workbench-flow/v1" as const,
      max_pages: 10,
      max_endpoints: 20,
      max_response_bytes: 1000,
      allow_reversible_writes: false,
    };
    saveHandle();
    u.readURLCatalog.mockResolvedValue({ ...catalog, profiles: [{ ...catalog.profiles[0], workflow: limits }] });
    u.readURLStatus.mockResolvedValue(ready);
    mount("new");
    // 안전 장치(scope)는 떠도 CDN 고지는 없다
    expect(await screen.findByText("승인된 사이트 및 경로에만 요청")).toBeInTheDocument();
    expect(screen.queryByText(/브라우저 탐색은 외부 자원/)).toBeNull();
    // 로컬 모델이면 요약 분석 모델 줄 괄호는 '로컬'(사용자 12/15 외부만 OpenRouter)
    const sum = screen.getByRole("complementary", { name: "점검 요약" });
    expect(within(sum).getByText("분석 모델").nextElementSibling).toHaveTextContent(/^합성 모델 \(로컬\)$/);
  });
  it("시작 결과가 불명이면 다시 보내지 않고 상태 조회만 남긴다", async () => {
    saveHandle();
    u.commandURLDiagnosis.mockRejectedValue(new TypeError("network"));
    const { goTo } = mount("new");
    await screen.findByText("https://target.example / / / GET");
    fireEvent.click(startConsent());
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "점검 시작" }));
    });
    expect(await screen.findByRole("alert")).toHaveTextContent("자동 재전송하지 않고");
    expect(goTo).not.toHaveBeenCalled();
    // 재전송 안내 줄은 새 점검에선 띄우지 않는다(사용자 12/15). 오류 글이 자동 재전송하지 않는다고 말한다
    expect(screen.queryByText(/시작 \/ 모델 호출을 자동으로 다시 보내지 않습니다/)).toBeNull();
    expect(useUrl.getState().uncertain).toBe(true);
    expect(url.readURLHandle(owner)?.startKey).toBeTruthy();
    expect(u.commandURLDiagnosis).toHaveBeenCalledTimes(1);
  });

  it("매 요청 확인 범위는 안내하고 체크박스·시작 요청을 차단한다", async () => {
    saveHandle();
    const perRequest = { ...ready, scope: { ...scope, approval_mode: "confirm_every_request" as const } };
    u.readURLStatus.mockResolvedValue(perRequest);
    mount("new");
    expect(await screen.findByText(/요청마다 확인하는 프로필은 작업대에서 시작할 수 없습니다/)).toBeVisible();
    expect(startConsent()).toBeDisabled();
    expect(screen.getByRole("button", { name: "점검 시작" })).toBeDisabled();
    act(() => useUrl.setState({ confirmed: true }));
    await expect(runUrlAction("start")).resolves.toBe(false);
    expect(u.commandURLDiagnosis).not.toHaveBeenCalled();
    expect(url.readURLHandle(owner)?.startKey).toBeUndefined();
    expect(useUrl.getState().job?.scope?.approval_mode).toBe("confirm_every_request");
  });

  it("설치자 승인 대기면 사유를 보이고 시작 상자가 없다", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue({ ...draft, revision: 2, reason_code: "approval_required" });
    mount("new");
    expect(await screen.findByText(/설치자 승인이 필요해요/)).toBeInTheDocument();
    expect(
      within(screen.getByRole("complementary", { name: "점검 요약" })).queryByRole("checkbox", { name: START_CONSENT }),
    ).toBeNull();
  });

  it("점검 진행 '서버 사유' 줄은 문구만, 끝 괄호의 코드는 없고 마우스 글에 코드(사용자 12/15)", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue({ ...running, reason_code: "stop_requested" });
    mount("live");
    const line = await screen.findByText("서버 사유: 운영자가 점검을 멈췄어요.");
    expect(line).toHaveAttribute("title", "stop_requested");
    expect(screen.queryByText(/\(stop_requested\)/)).toBeNull();
  });

  it("이어 볼 진단이 없으면 새 점검으로 안내한다", async () => {
    mount("scope");
    expect(await screen.findByText(/이 브라우저에서 이어 보는 점검이 없습니다/)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: /새 점검/ })).toHaveAttribute("href", "#new");
  });
});

describe("복구 · 점검 진행 · 보고서 (URL 진단)", () => {
  it("저장된 핸들로는 GET 만 한다(초안 · 시작을 다시 보내지 않음)", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(running);
    mount("live");
    // 점검 진행의 상태 알약은 시안 글 (실행 중 = 진행 중)
    expect(await screen.findByText("진행 중", { selector: "h1 + span" })).toBeInTheDocument();
    expect(u.readURLStatus).toHaveBeenCalledWith(handle.id, owner, expect.any(AbortSignal));
    expect(u.createURLDraft).not.toHaveBeenCalled();
    expect(u.commandURLDiagnosis).not.toHaveBeenCalled();
    // 서버에 진행률 · 범위 밖 전송 집계가 없어 그 칸은 두지 않는다('—' · '연결 전' 자리도 없음). 0 % 로 지어내지 않는다
    expect(screen.queryByRole("group", { name: "점검 진행률" })).toBeNull();
    expect(screen.queryByText(/^0%$/)).toBeNull();
    expect(screen.queryByText(/범위 밖으로 보낸 요청|승인 없이 보낸 상태 변경/)).toBeNull();
    expect(screen.queryByText(/^연결 전/)).toBeNull();
  });

  it("시작을 보낸 외부 시험 계정 동의 회차도 새로고침 뒤 이어 보고(중지 가능), 다시 시작하지 않는다", async () => {
    const consentedRun = { ...running, input: { ...running.input, external_test_accounts: true as const } };
    saveHandle({ ...handle, input: consentedRun.input, startKey: "start-1", startRevision: handle.revision });
    expect(url.readURLHandle(owner)).not.toBeNull();
    u.readURLStatus.mockResolvedValue(consentedRun);
    mount("live");
    expect(await screen.findByRole("button", { name: /종료/ })).toBeEnabled();
    expect(u.readURLStatus).toHaveBeenCalledWith(handle.id, owner, expect.any(AbortSignal));
    expect(u.createURLDraft).not.toHaveBeenCalled();
    expect(u.commandURLDiagnosis).not.toHaveBeenCalled();
    expect(urlGates(useUrl.getState()).canStart).toBe(false);
  });

  it("점검 진행: 모델 사용량(입 · 출)은 가운데 상태 카드, 오른쪽 진행 요약의 커버리지는 서버 값, 시작 · 경과 · 남은 시간 · 오른쪽 발견 · 판정 칸은 없다", async () => {
    saveHandle();
    const usage = {
      requests: 3,
      input_tokens: 51_234_567,
      output_tokens: 868_400,
      reserved_input_tokens: 0,
      reserved_output_tokens: 0,
      cost_usd_micros: 0,
      usage_known: true,
    };
    u.readURLStatus.mockResolvedValue({ ...running, model_usage: usage });
    a.fetchCoverage.mockResolvedValue({
      enabled: true,
      scopeRows: 1,
      denominator: 10,
      tested: 4,
      pct: 0.4,
      byType: [],
    });
    mount("live");
    expect(await screen.findByText("진행 중", { selector: "h1 + span" })).toBeInTheDocument();
    const insp = screen.getByRole("complementary", { name: "진행 요약" });
    expect(within(insp).getByRole("heading", { level: 2, name: "진행 요약" })).toBeInTheDocument();
    // 모델 사용량: 이 진단의 예산 기록(model_usage) 입 · 출 칩 한 줄 (캐시는 없음), 가운데 상태 카드 안 (오른쪽에는 없다).
    // 제품 서버가 열지 않는 원본 토큰 집계(/api/exploration/tokens)는 부르지 않는다
    // 앞 '작업 합계 /' 글 없이 입력, 출력 칩만(사용자 12/15)
    const toks = () => document.querySelector("p[class*='toks']") as HTMLElement | null;
    expect(toks()).toHaveTextContent(/^입력 51M 출력 868k$/);
    expect(screen.queryByText(/작업 합계/)).toBeNull();
    expect(vi.mocked(teamApi.apiFetch).mock.calls.some(([path]) => String(path).includes("/exploration/tokens"))).toBe(
      false,
    );
    const line = toks() as HTMLElement;
    expect(insp).not.toContainElement(line);
    expect(within(insp).queryByText("모델 사용량")).toBeNull();
    // 지금 하는 일과 같은 상태 카드 한 장에
    const card = screen.getByRole("region", { name: "지금 상태" });
    expect(card).toContainElement(line);
    expect(card).toContainElement(document.getElementById("lTask"));
    // 줄 하나에 두 수의 정확한 값을 한꺼번에 (칩마다 따로 두지 않음)
    expect(line).toHaveAttribute("title", "입력 51,234,567 토큰\n출력 868,400 토큰");
    expect(line.querySelectorAll("[title]")).toHaveLength(0);
    // 커버리지는 서버가 켰을 때만
    await waitFor(() => expect(within(insp).getByText("4")).toBeInTheDocument());
    expect(within(insp).getByText(/\/ 10 자산/)).toBeInTheDocument();
    expect(within(insp).getByText("40%")).toBeInTheDocument();
    // 서버가 주지 않는 시작 · 경과 · 남은 시간, 점검 중 발견 · 판정 · 결정 대기는 칸 자체가 없다
    expect(screen.queryByText(/^(시작|경과|남은 시간|토큰) /)).toBeNull();
    expect(within(insp).queryByRole("heading", { name: /^발견/ })).toBeNull();
    for (const k of ["판정", "발견 / 최근 순", "결정 대기"]) expect(within(insp).queryByText(k)).toBeNull();
    // 머리의 '발견' 버튼 대신 좁은 화면 서랍 버튼은 '진행 요약'
    expect(screen.queryByRole("button", { name: "발견" })).toBeNull();
    expect(screen.getByRole("button", { name: "진행 요약" })).toBeInTheDocument();
  });

  it("점검 진행: task A coverage 403 뒤 같은 화면에서 task B로 바뀌면 B coverage를 부른다(#851 리뷰)", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(running);
    const covB = { enabled: true, scopeRows: 1, denominator: 10, tested: 4, pct: 0.4, byType: [] };
    a.fetchCoverage.mockImplementation(async (id) => {
      if (id === "42") throw new ApiError(403, "승인된 작업의 공개 진단 API만 사용할 수 있습니다");
      return covB;
    });
    mount("live");
    const insp = await screen.findByRole("complementary", { name: "진행 요약" });
    await waitFor(() => expect(a.fetchCoverage).toHaveBeenCalledWith("42"));
    expect(within(insp).queryByText("커버리지")).toBeNull(); // 403이면 칸을 두지 않는다
    // 같은 화면(같은 컴포넌트)에서 task 가 B로 바뀐다 — A의 403이 B에 붙으면 B를 한 번도 부르지 않는다
    u.readURLStatus.mockResolvedValue({ ...running, task_id: "43" });
    act(() => useUrl.setState({ job: { ...running, task_id: "43" } }));
    await waitFor(() => expect(a.fetchCoverage).toHaveBeenCalledWith("43"));
    await waitFor(() => expect(within(insp).getByText("40%")).toBeInTheDocument());
  });
  it("점검 진행: 커버리지가 꺼졌으면 오른쪽에 커버리지 칸을 두지 않는다", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(running);
    mount("live");
    const insp = await screen.findByRole("complementary", { name: "진행 요약" });
    await waitFor(() => expect(a.fetchCoverage).toHaveBeenCalled());
    expect(within(insp).queryByText("커버리지")).toBeNull();
    expect(within(insp).queryByText(/자산/)).toBeNull();
    expect(within(insp).getByText("점검 정보")).toBeInTheDocument();
  });

  it("점검 진행 모델 사용량: 사용량을 못 받은 호출이 있으면 마우스를 올린 값에 최대치라고 적고, 기록이 없으면 줄을 두지 않는다", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue({
      ...running,
      model_usage: {
        requests: 2,
        input_tokens: 1200,
        output_tokens: 300,
        reserved_input_tokens: 0,
        reserved_output_tokens: 0,
        cost_usd_micros: 0,
        usage_known: true,
        unknown_usage_calls: 1,
      },
    });
    mount("live");
    const line = (await screen.findByText(/^입력/)).closest("p") as HTMLElement;
    // 예약량으로 센 호출이 있어도 점검 진행 칩 옆엔 '(최대)'(사용자 11/18) · (?) 설명(사용자 11/19)을 두지 않고,
    // 마우스를 올린 정확한 값에 최대치를 남긴다
    expect(line).toHaveTextContent(/^입력 1.2k 출력 300$/);
    expect(within(line).queryByRole("button")).toBeNull();
    expect(line).toHaveAttribute("title", "입력 1,200 토큰 (최대치)\n출력 300 토큰 (최대치)");
    cleanup();
    resetUrl();
    u.readURLStatus.mockResolvedValue(running);
    mount("live");
    expect(await screen.findByText("진행 중", { selector: "h1 + span" })).toBeInTheDocument();
    expect(document.querySelector("p[class*='toks']")).toBeNull();
  });

  it("점검 진행 발견 후보: 진행 중엔 5초 쉬고 다시 읽고, 화면을 연 뒤 새로 들어온 후보에만 '새로'", async () => {
    vi.useFakeTimers();
    saveHandle();
    u.readURLStatus.mockResolvedValue(running);
    c.fetchLiveCandidates.mockResolvedValue(candPage([7], { sev: { 7: "high" } }));
    mount("live");
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(c.fetchLiveCandidates).toHaveBeenCalledWith("42", expect.any(AbortSignal));
    const finds = screen.getByRole("region", { name: "발견한 취약점" });
    expect(within(finds).getByText("1건 / 최근 순")).toBeInTheDocument();
    expect(within(finds).queryByText("새로")).toBeNull();
    c.fetchLiveCandidates.mockResolvedValue(candPage([8, 7], { sev: { 7: "high" } }));
    const calls = c.fetchLiveCandidates.mock.calls.length;
    // 5초 전에는 다시 부르지 않는다(공식 측정 중 화면을 켜 둬도 제품에 부담 없게)
    await act(async () => {
      await vi.advanceTimersByTimeAsync(cands.LIVE_CANDIDATES_POLL_MS - 1);
    });
    expect(c.fetchLiveCandidates.mock.calls.length).toBe(calls);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1);
    });
    expect(c.fetchLiveCandidates.mock.calls.length).toBe(calls + 1);
    expect(within(finds).getByText("2건 / 최근 순")).toBeInTheDocument();
    expect(within(finds).getByText("새로").closest("li")).toHaveTextContent("취약점 #8");
    expect(within(finds).getAllByText("새로")).toHaveLength(1);
    expect(within(finds).getByText("취약점 #8").closest("li")).toHaveTextContent(/^위험도 미평가/);
  });

  // 사용자 11/23: 점검 중에 나온 후보를 바로 보고 싶다 — 누르면 오른쪽에 PoC · 증거(보고서와 같은 상세)
  it("점검 진행 발견 후보를 누르면 오른쪽에 그 후보 상세를 띄우고, [진행 요약으로]로 돌아간다", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(running);
    c.fetchLiveCandidates.mockResolvedValue(candPage([2, 1]));
    a.fetchRemediation.mockResolvedValue({ task_id: 42, entries: [candidate(1)] });
    mount("live");
    const finds = await screen.findByRole("region", { name: "발견한 취약점" });
    expect(await screen.findByRole("complementary", { name: "진행 요약" })).toBeInTheDocument();
    // 후보 줄에는 무슨 취약점인지(보고서 자료의 그 후보 제목)를 붙인다 — 고르기 전에도 읽는다(사용자 11/24). 아직 저장 안 된
    // 후보는 번호 그대로
    await waitFor(() => expect(a.fetchRemediation).toHaveBeenCalledWith("42"));
    const row1 = (await within(finds).findByText("다른 계정 책 조회 1")).closest("li") as HTMLElement;
    expect(row1).toHaveTextContent(/다른 계정 책 조회 1관측/);
    expect(row1).not.toHaveTextContent("후보");
    expect(within(finds).getByText("취약점 #2").closest("li")).toHaveTextContent(/^위험도 미평가취약점 #2관측/);
    fireEvent.click(await within(finds).findByRole("button", { name: /다른 계정 책 조회 1/ }));
    expect(within(finds).getByRole("button", { name: /다른 계정 책 조회 1/ })).toHaveAttribute("aria-current", "true");
    const side = await screen.findByRole("complementary", { name: "취약점 상세" });
    expect(a.fetchRemediation).toHaveBeenCalledWith("42");
    expect(await within(side).findByRole("heading", { name: "다른 계정 책 조회 1" })).toBeInTheDocument();
    expect(side).toHaveTextContent("검토 필요");
    // 아직 저장되지 않은 후보는 그렇게 적는다('없음'으로 단정하지 않음)
    fireEvent.click(within(finds).getByRole("button", { name: /취약점 #2/ }));
    expect(await within(side).findByText(/이 취약점의 상세가 아직 저장되지 않았습니다/)).toBeInTheDocument();
    fireEvent.click(within(side).getByRole("button", { name: "진행 요약으로 돌아가기" }));
    expect(await screen.findByRole("complementary", { name: "진행 요약" })).toBeInTheDocument();
    expect(screen.queryByRole("complementary", { name: "취약점 상세" })).toBeNull();
  });

  // #874 이동찬 P2: 한 번 읽은 뒤 다시 읽기가 실패하면 오래된 상세를 최신처럼 두지 않는다
  it("후보 상세를 읽은 뒤 다시 읽기가 실패하면 갱신 실패와 [다시 읽기]를 보이고, 다시 읽으면 사라진다", async () => {
    vi.useFakeTimers();
    saveHandle();
    u.readURLStatus.mockResolvedValue(running);
    c.fetchLiveCandidates.mockResolvedValue(candPage([1]));
    a.fetchRemediation.mockResolvedValue({ task_id: 42, entries: [candidate(1)] });
    mount("live");
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    fireEvent.click(
      within(screen.getByRole("region", { name: "발견한 취약점" })).getByRole("button", {
        name: /다른 계정 책 조회 1/,
      }),
    );
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    const side = screen.getByRole("complementary", { name: "취약점 상세" });
    expect(within(side).getByRole("heading", { name: "다른 계정 책 조회 1" })).toBeInTheDocument();
    expect(within(side).queryByRole("alert")).toBeNull();
    a.fetchRemediation.mockRejectedValue(new ApiError(503, "unavailable"));
    await act(async () => {
      await vi.advanceTimersByTimeAsync(LIVE_DETAIL_POLL_MS);
    });
    const warn = within(side).getByRole("alert");
    expect(warn).toHaveTextContent("상세를 다시 읽지 못해 갱신이 멈췄습니다 (HTTP 503). 아래는 마지막으로 읽은 상세라");
    // 마지막으로 읽은 상세는 그대로 남는다
    expect(within(side).getByRole("heading", { name: "다른 계정 책 조회 1" })).toBeInTheDocument();
    a.fetchRemediation.mockResolvedValue({ task_id: 42, entries: [candidate(1)] });
    fireEvent.click(within(warn).getByRole("button", { name: "다시 읽기" }));
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(within(side).queryByText(/상세를 다시 읽지 못해/)).toBeNull();
  });

  it("점검 진행 발견 후보: 폴링 간격은 5초 이상, 문서가 숨으면 멈추고 다시 보이면 바로 읽는다", async () => {
    expect(cands.LIVE_CANDIDATES_POLL_MS).toBeGreaterThanOrEqual(5000);
    vi.useFakeTimers();
    saveHandle();
    u.readURLStatus.mockResolvedValue(running);
    mount("live");
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    const before = c.fetchLiveCandidates.mock.calls.length;
    const vis = vi.spyOn(document, "visibilityState", "get").mockReturnValue("hidden");
    try {
      await act(async () => {
        document.dispatchEvent(new Event("visibilitychange"));
        await vi.advanceTimersByTimeAsync(cands.LIVE_CANDIDATES_POLL_MS * 6);
      });
      expect(c.fetchLiveCandidates.mock.calls.length).toBe(before);
      vis.mockReturnValue("visible");
      await act(async () => {
        document.dispatchEvent(new Event("visibilitychange"));
        await vi.advanceTimersByTimeAsync(0);
      });
      expect(c.fetchLiveCandidates.mock.calls.length).toBe(before + 1);
    } finally {
      vis.mockRestore();
    }
  });

  it("점검 진행 발견 후보: 일부만 오면(truncated) 받은 수로 '최근 N건만 표시', 전체 수는 미상", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(running);
    const ids = Array.from({ length: 200 }, (_, i) => 400 - i);
    c.fetchLiveCandidates.mockResolvedValue(candPage(ids, { truncated: true, sev: { 400: "critical" } }));
    mount("live");
    const finds = await screen.findByRole("region", { name: "발견한 취약점" });
    expect(await within(finds).findByText("최근 200건만 표시 / 전체 수 미상 / 최근 순")).toBeInTheDocument();
    // 목록 밑 안내 문장은 두지 않는다(사용자 12/15) — 일부만 받았다는 건 머리 수 글로만
    expect(within(finds).queryByText(/위 집계도|검증 전 취약점/)).toBeNull();
    expect((document.getElementById("lFinds") as HTMLElement).children).toHaveLength(200);
    // 상태 카드 숫자 칸도 받은 수 + '+' (받은 수를 전체로 쓰지 않는다)
    const stat = within(document.getElementById("lMeta") as HTMLElement).getByText("발견한 취약점")
      .parentElement as HTMLElement;
    expect(stat).toHaveTextContent(/^발견한 취약점200\+최근 200건만 받음$/);
  });

  it("점검 진행 발견 후보: 409 candidate_run_not_active 는 오류로 보이지 않고 폴링을 멈춘다", async () => {
    vi.useFakeTimers();
    saveHandle();
    u.readURLStatus.mockResolvedValue(running);
    c.fetchLiveCandidates.mockResolvedValue(candPage([3]));
    mount("live");
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    const finds = screen.getByRole("region", { name: "발견한 취약점" });
    c.fetchLiveCandidates.mockRejectedValue(new ApiError(409, "candidate_run_not_active"));
    await act(async () => {
      await vi.advanceTimersByTimeAsync(cands.LIVE_CANDIDATES_POLL_MS);
    });
    const calls = c.fetchLiveCandidates.mock.calls.length;
    expect(within(finds).queryByRole("alert")).toBeNull();
    expect(within(finds).getByRole("status")).toHaveTextContent(
      "점검 실행이 닫혀(시작 확인 전 / 마감 / 결과 불명) 취약점을 더 읽지 않습니다. 아래는 마지막으로 읽은 목록입니다. 완료된 점검의 결과와 판정은 보고서에서 봅니다.",
    );
    expect(within(finds).getByText("1건 / 마지막으로 읽은 목록")).toBeInTheDocument();
    expect(within(finds).queryByRole("button", { name: "다시 읽기" })).toBeNull();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(cands.LIVE_CANDIDATES_POLL_MS * 4);
    });
    expect(c.fetchLiveCandidates.mock.calls.length).toBe(calls);
  });

  it("점검 진행 발견 후보: 시작 확인 전 · 결과 불명이면 부르지 않는다(409 를 일부러 만들지 않음)", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue({ ...running, started: false, state: "stopping", phase: "closure" });
    mount("live");
    const finds = await screen.findByRole("region", { name: "발견한 취약점" });
    expect(within(finds).getByText("점검 시작이 확인되면 취약점을 읽습니다.")).toBeInTheDocument();
    expect(c.fetchLiveCandidates).not.toHaveBeenCalled();
  });

  it("점검 진행 발견 후보: 응답이 계약과 다르면 일부만 그리지 않고 실패로 알린다", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(running);
    c.fetchLiveCandidates.mockImplementation(async () =>
      cands.parseLiveCandidates({ task_id: "42", items: [], returned: 0, candidate_total: 3, truncated: false }, "42"),
    );
    mount("live");
    const finds = await screen.findByRole("region", { name: "발견한 취약점" });
    expect(await within(finds).findByRole("alert")).toHaveTextContent(
      "발견한 취약점을 읽지 못했습니다 (HTTP 422). 서버 응답 형식이 계약과 달라 취약점을 표시하지 않습니다.",
    );
    expect(document.getElementById("lFinds")).toBeNull();
  });

  it("점검 진행 발견 후보: 한 번 읽은 뒤 다시 읽다 실패(503)해도 숨기지 않고, 마지막 목록이라고 알리며 다시 읽을 수 있다", async () => {
    vi.useFakeTimers();
    saveHandle();
    u.readURLStatus.mockResolvedValue(running);
    mount("live");
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    const finds = screen.getByRole("region", { name: "발견한 취약점" });
    expect(within(finds).getByText("0건 / 최근 순")).toBeInTheDocument();
    c.fetchLiveCandidates.mockRejectedValue(new ApiError(503, "candidate_read_unavailable"));
    await act(async () => {
      await vi.advanceTimersByTimeAsync(cands.LIVE_CANDIDATES_POLL_MS);
    });
    expect(within(finds).getByRole("alert")).toHaveTextContent(
      "발견한 취약점을 다시 읽지 못해 갱신이 멈췄습니다 (HTTP 503). 취약점 저장 근거를 지금 읽을 수 없습니다. 아래는 마지막으로 읽은 목록이라 최신이 아닐 수 있습니다.",
    );
    expect(within(finds).getByText("0건 / 마지막으로 읽은 목록")).toBeInTheDocument();
    const calls = c.fetchLiveCandidates.mock.calls.length;
    c.fetchLiveCandidates.mockResolvedValue(candPage([]));
    await act(async () => {
      fireEvent.click(within(finds).getByRole("button", { name: "다시 읽기" }));
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(c.fetchLiveCandidates.mock.calls.length).toBe(calls + 1);
    expect(within(finds).queryByRole("alert")).toBeNull();
    expect(within(finds).getByText("0건 / 최근 순")).toBeInTheDocument();
  });

  it("에이전트 활동은 작업이 생긴 점검의 점검 중에만 두고, 끝나면 두지 않는다(사용자 12/01)", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(running);
    const { unmount } = mount("live");
    expect(await screen.findByRole("region", { name: "에이전트 활동" })).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "서버 진단 활동" })).toBeNull();
    unmount();
    resetUrl();
    u.readURLStatus.mockResolvedValue(completed);
    mount("live");
    expect(await screen.findByText(/점검을 마쳤습니다/)).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "에이전트 활동" })).toBeNull();
  });

  it("점검 진행 화면은 '종료' 하나만 두고 확인 전에는 보내지 않는다", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(running);
    mount("live");
    const stop = await screen.findByRole("button", { name: "종료" });
    expect(screen.getAllByRole("button", { name: "종료" })).toHaveLength(1);
    expect(screen.queryByRole("button", { name: /^(중지|일시정지|다시 시작|재개)$/ })).toBeNull();
    fireEvent.click(stop);
    const dialog = screen.getByRole("alertdialog", { name: /점검을 종료할까요/ });
    expect(dialog).not.toHaveTextContent("일시정지를 쓰세요");
    expect(u.commandURLDiagnosis).not.toHaveBeenCalled();
    fireEvent.click(within(dialog).getByRole("button", { name: "계속 점검" }));
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(u.commandURLDiagnosis).not.toHaveBeenCalled();
  });
  it("에이전트 활동: 왼쪽 세션 목록(계획 · 작업마다 하나, 순서 고정)에서 고른 세션의 기록만 오른쪽에 — 오래된 줄이 위, 토큰 사용량 행은 그리지 않는다(사용자 12/01)", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(running);
    const ts = "2026-11-19T01:02:03Z";
    const items = [
      { seq: 3, ts, worker: "planner", intent_id: "", kind: "round", tool: "", is_error: false, summary: "계획 2회차" },
      {
        seq: 4,
        ts,
        worker: "work#2",
        intent_id: "7",
        kind: "tool_use",
        tool: "E2HTTP",
        is_error: false,
        summary: 'E2HTTP {"method":"GET","path":"/api/orders/1012"}',
      },
      { seq: 5, ts, worker: "work#2", intent_id: "7", kind: "usage", tool: "", is_error: false, summary: "" },
      {
        seq: 6,
        ts,
        worker: "work#2",
        intent_id: "7",
        kind: "tool_result",
        tool: "E2HTTP",
        is_error: true,
        summary: "HTTP 403 forbidden",
      },
      {
        seq: 7,
        ts,
        worker: "work#1",
        intent_id: "8",
        kind: "text",
        tool: "",
        is_error: false,
        summary: "보호 값이 들어 있어 요약을 싣지 않습니다",
        summary_withheld: true,
      },
      { seq: 8, ts: "", worker: "worker", intent_id: "", kind: "status", is_error: false, summary: "진단 활동 기록" },
      { seq: 9, ts, worker: "work#1", intent_id: "8", kind: "result", tool: "", is_error: false, summary: "확인 끝" },
    ];
    vi.mocked(teamApi.apiFetch).mockImplementation(async (path) =>
      String(path).startsWith("/api/exploration/activity?") ? ({ items, cursor: 9 } as never) : (undefined as never),
    );
    mount("live");
    const region = await screen.findByRole("region", { name: "에이전트 활동" });
    const side = await within(region).findByRole("navigation", { name: "세션 목록" });
    // 순서는 고정(사용자 12/02): 계획 → 계획 항목 없는 세션(이름 없는 작업자) → 작업은 번호 순(의도 7 → 의도 8).
    // 가장 최근에 움직인 의도 8 이 위로 올라오지 않는다
    expect(
      within(side)
        .getAllByRole("button")
        .map((b) => b.textContent),
    ).toEqual(["계획", "작업자", "#7의도 #7", "#8의도 #8"]);
    expect(side).toHaveTextContent("작업 3");
    // 상태: 결과 줄이 있는 의도 8 은 끝남, 의도 7 은 진행 중
    expect(within(within(side).getByRole("button", { name: /의도 #8/ })).getByRole("img")).toHaveAccessibleName("끝남");
    expect(within(within(side).getByRole("button", { name: /의도 #7/ })).getByRole("img")).toHaveAccessibleName(
      "진행 중",
    );
    // 처음엔 가장 최근에 움직인 작업 세션(의도 8)의 기록만 — 다른 세션 줄은 섞이지 않는다
    const log = () => within(region).getAllByRole("list").at(-1) as HTMLElement;
    const lines = () =>
      within(log())
        .getAllByRole("listitem")
        .map((li) => li.textContent);
    expect(within(side).getByRole("button", { name: /의도 #8/ })).toHaveAttribute("aria-current", "true");
    expect(lines()).toEqual([
      `${clockOf(ts)}모델 글보호 값이 들어 있어 요약을 싣지 않습니다`,
      `${clockOf(ts)}결과확인 끝`,
    ]);
    // 의도 7 을 고르면 그 기록만: 오래된 줄이 위, 토큰 사용량 행(seq 5)은 없고 도구 이름은 한 번만
    fireEvent.click(within(side).getByRole("button", { name: /의도 #7/ }));
    expect(lines()).toEqual([
      `${clockOf(ts)}도구 호출E2HTTP{"method":"GET","path":"/api/orders/1012"}`,
      `${clockOf(ts)}도구 결과오류E2HTTPHTTP 403 forbidden`,
    ]);
    expect(region).toHaveTextContent("의도 #7 / 작업자 2 / 진행 중");
    fireEvent.click(within(side).getByRole("button", { name: "계획" }));
    expect(lines()).toEqual([`${clockOf(ts)}계획 회차계획 2회차`]);
    // 시각이 없는 줄은 순번으로
    fireEvent.click(within(side).getByRole("button", { name: /진행 중\s*작업자$/ }));
    expect(lines()).toEqual(["#8기록진단 활동 기록"]);
    expect(region).not.toHaveTextContent("공개 활동에 싣지 않습니다");
  });

  it("점검 진행 발견 후보가 없으면 '없음'을 안전으로 읽히지 않게 말한다", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(running);
    mount("live");
    const finds = await screen.findByRole("region", { name: "발견한 취약점" });
    expect(
      await within(finds).findByText("아직 나온 취약점이 없습니다. 없다고 안전하다는 뜻은 아닙니다."),
    ).toBeInTheDocument();
  });

  it("영수증만 있으면(id 없음) 생성 영수증을 조회한다", async () => {
    saveHandle({ ownerContext: owner, creationKey: "create-1", input: draft.input });
    mount("new");
    await waitFor(() => expect(u.readURLReceipt).toHaveBeenCalledWith("create-1", owner));
    expect(u.createURLDraft).not.toHaveBeenCalled();
    // 이어 보는 진단이 있으면 입력을 잠그고 그 주소를 보인다
    expect(await screen.findByRole("button", { name: "새로 입력" })).toBeInTheDocument();
    expect(screen.getByLabelText(/^사이트 주소$/)).toBeDisabled();
  });

  it("조회 권한이 없으면(403) 핸들을 지운다", async () => {
    saveHandle();
    u.readURLStatus.mockRejectedValue(new ApiError(403, "forbidden"));
    mount("live");
    expect(await screen.findByText(/이 진단을 조회하거나 실행할 권한이 없어요/)).toBeInTheDocument();
    expect(url.readURLHandle(owner)).toBeNull();
  });

  it("진행 중이면 상태만 주기적으로 다시 읽고, 실제 task 의 전송 통제를 부른다", async () => {
    vi.useFakeTimers();
    saveHandle();
    u.readURLStatus.mockResolvedValue(running);
    mount("live");
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(u.readURLStatus).toHaveBeenCalledTimes(1);
    expect(a.fetchRequestApprovals).toHaveBeenCalledWith("42");
    await act(async () => {
      await vi.advanceTimersByTimeAsync(URL_POLL_MS);
    });
    expect(u.readURLStatus).toHaveBeenCalledTimes(2);
    expect(u.commandURLDiagnosis).not.toHaveBeenCalled();
  });

  it("주기 조회 중에도 종료 버튼은 사라지지 않고(깜빡임 없음), 그 사이 누른 중지는 조회가 끝난 뒤 한 번만 보낸다", async () => {
    vi.useFakeTimers();
    saveHandle();
    u.readURLStatus.mockResolvedValue(running);
    mount("live");
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    const stop = screen.getByRole("button", { name: /종료/ });
    // 다음 주기 조회를 붙잡아 둔다
    let release: (job: typeof running) => void = () => undefined;
    u.readURLStatus.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          release = resolve;
        }),
    );
    await act(async () => {
      await vi.advanceTimersByTimeAsync(URL_POLL_MS);
    });
    expect(u.readURLStatus).toHaveBeenCalledTimes(2);
    expect(useUrl.getState().busy).toBe(false);
    expect(stop).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /종료/ })).toBeEnabled();
    // 조회 중에 누른 중지는 버리지 않고 기다린다
    u.commandURLDiagnosis.mockResolvedValue({ ...running, revision: running.revision + 1 });
    let sent: Promise<boolean> = Promise.resolve(false);
    act(() => {
      sent = runUrlAction("stop");
    });
    expect(u.commandURLDiagnosis).not.toHaveBeenCalled();
    await act(async () => {
      u.readURLStatus.mockResolvedValue(running);
      release(running);
      await sent;
    });
    expect(u.commandURLDiagnosis).toHaveBeenCalledTimes(1);
    expect(u.commandURLDiagnosis.mock.calls[0][1]).toBe("stop");
  });

  /** 주기 조회 하나를 붙잡아 두고, 그 사이에 중지를 누른 상태로 만든다. 붙잡은 조회를 풀 함수와 중지 약속을 준다. */
  async function stopDuringQuietRefresh(next: (id: string) => Promise<url.URLDiagnosisJob> | null = () => null) {
    vi.useFakeTimers();
    saveHandle();
    u.readURLStatus.mockResolvedValue(running);
    mount("live");
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    let release: (job: typeof running) => void = () => undefined;
    u.readURLStatus.mockImplementation(
      (id: string) =>
        next(id) ??
        new Promise((resolve) => {
          release = resolve;
        }),
    );
    await act(async () => {
      await vi.advanceTimersByTimeAsync(URL_POLL_MS);
    });
    u.commandURLDiagnosis.mockResolvedValue({ ...running, revision: running.revision + 1 });
    let sent: Promise<boolean> = Promise.resolve(false);
    act(() => {
      sent = runUrlAction("stop");
    });
    return { release: (job: typeof running) => release(job), sent: () => sent };
  }

  it("조회를 기다리는 사이 다른 진단으로 다시 붙었으면(진단 교체) 기다리던 중지는 새 진단으로 보내지 않는다 (리뷰 #601)", async () => {
    const other = { ...running, id: "job-2" };
    const pending = await stopDuringQuietRefresh((id) => (id === other.id ? Promise.resolve(other) : null));
    // 다른 탭에서 저장한 job-2 핸들로 다시 확인 → 재연결
    url.storeURLHandle({ ...handle, id: other.id });
    await act(async () => {
      recheckUrl();
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(useUrl.getState().job?.id).toBe(other.id);
    await act(async () => {
      pending.release(running);
      await pending.sent();
    });
    expect(await pending.sent()).toBe(false);
    expect(u.commandURLDiagnosis).not.toHaveBeenCalled();
  });

  it("조회를 기다리는 사이 로그아웃했으면 기다리던 중지는 보내지 않는다 (리뷰 #601)", async () => {
    const pending = await stopDuringQuietRefresh();
    await act(async () => {
      setLiveAuthState("login");
      await vi.advanceTimersByTimeAsync(0);
    });
    await act(async () => {
      pending.release(running);
      await pending.sent();
    });
    expect(await pending.sent()).toBe(false);
    expect(u.commandURLDiagnosis).not.toHaveBeenCalled();
  });

  it("이미 진행 중인 요청별 확인 회차는 실제 요청 승인 목록과 중지를 제공한다", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue({
      ...running,
      scope: { ...scope, approval_mode: "confirm_every_request" },
    });
    mount("live");
    expect(await screen.findByRole("button", { name: /종료/ })).toBeEnabled();
    expect(screen.queryByText(/이 작업대에서는 요청별 허용\/거절을 할 수 없습니다/)).toBeNull();
    await waitFor(() => expect(a.fetchRequestApprovals).toHaveBeenCalledWith("42"));
    expect(u.commandURLDiagnosis).not.toHaveBeenCalled();
  });

  it("전송 통제: 허용 판정을 실제 전송으로 보이지 않는다 (allowed 1 · 전송 시도 0)", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(running);
    a.fetchRequestApprovals.mockResolvedValue({
      approvals: [],
      run: {
        ...APPROVALS.run,
        execution: {
          ...(RUN_RECORD.kind === "run" ? RUN_RECORD.run.execution : undefined),
          counts: {
            attempts: 1,
            allowed: 1,
            denied: 0,
            unsupported: 0,
            forward_attempted: 0,
            responses: 0,
            unknown: 0,
            calls: 1,
          },
        } as api.RequestApprovalRun["execution"],
      },
    });
    const { container } = mount("live");
    // 큰 숫자는 실제 대상 전송(forward_attempted)이고, 허용 판정은 따로 작게 보인다
    await waitFor(() => expect(container.querySelector("#luAllowed")).toHaveTextContent("0"));
    const cell = container.querySelector("#luAllowed")?.parentElement as HTMLElement;
    expect(within(cell).getByText("허용 범위 안 전송")).toBeInTheDocument();
    expect(within(cell).getByText("허용 판정 1")).toBeInTheDocument();
    // 막은 요청 칸은 이름과 수만, 밑 설명 글 '범위 밖 / 안전 규칙'은 없다(사용자 12/14)
    const blocked = within(cell.parentElement as HTMLElement).getByText("막은 요청").parentElement as HTMLElement;
    expect(blocked).toHaveTextContent(/^막은 요청0$/);
    expect(screen.queryByText("범위 밖 / 안전 규칙")).toBeNull();
  });

  it("결과 불명(unknown · 마감 미확인)을 끝난 진단으로 안내하지 않는다 — 화면 · 레일", async () => {
    const unknownJob: url.URLDiagnosisJob = { ...running, revision: 6, state: "unknown" };
    saveHandle();
    u.readURLStatus.mockResolvedValue(unknownJob);
    const goTo = vi.fn<(v: View) => void>();
    render(
      <ShellContext.Provider value={shellValue({ route: "live", goTo })}>
        <UrlFeeds />
        <LiveByMode />
        <LiveRailTasks />
      </ShellContext.Provider>,
    );
    const note = await screen.findByText(/결과 불명 \/ 끝난 것으로 보지 않고 자동으로 다시 시작하지 않습니다/);
    expect(note).toHaveTextContent("엔진 시작 확인됨 / 마감 미확인");
    expect(screen.queryByText(/점검이 끝났습니다/)).toBeNull();
    expect(screen.queryByText(/점검을 마쳤습니다/)).toBeNull();
    expect(screen.getByText(/결과 불명인 점검은 전송 상태를 이어 조회하지 않습니다/)).toBeInTheDocument();
    expect(a.fetchRequestApprovals).not.toHaveBeenCalled();
    // 레일: 최근 끝난 점검이 아니라 위(진행 중) 묶음에
    expect(screen.getByText("완료된 점검 없음")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /target\.example/ })).toHaveTextContent("결과 불명");
    // 종료는 보내지 않는다(준비 · 실행 중만)
    expect(screen.queryByRole("button", { name: /종료/ })).toBeNull();
  });

  it("점검 정보는 대상 · 방식 · 모델만 줄로 — 진행 확인 · 기술 정보(진단 ID · task · 설정 지문 · 실행 권위)는 두지 않는다", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(completed);
    mount("live");
    const insp = await screen.findByRole("complementary", { name: "진행 요약" });
    const facts = within(insp).getByRole("heading", { name: "점검 정보" }).parentElement as HTMLElement;
    expect(facts.querySelector("dl")).toHaveTextContent(/^대상target\.example방식설치 범위모델합성 모델 \/ 로컬$/);
    expect(facts).not.toHaveTextContent(/진행 확인|기술 정보|#42|실행 권위|설정 지문|job-1/);
    expect(facts.querySelector("details")).toBeNull();
  });

  it("마감된 진단은 요청 승인을 다시 부르지 않고 전송 상태를 더 조회하지 않는다고 안내한다", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(completed);
    const { goTo } = mount("live");
    expect(await screen.findByText(/점검을 마쳤습니다/)).toBeInTheDocument();
    // 완료 카드를 따로 두지 않고 상태 카드 한 장에: 완료 딱지 · 점검을 마쳤습니다 · 보고서 보기. 카드 밑의 실행 결과 한 줄
    // ('점검 완료 · 결과 저장 확인 · …')은 두지 않는다(사용자 12/03)
    const card = screen.getByRole("region", { name: "지금 상태" });
    expect(document.getElementById("lTask")).toHaveTextContent(/^점검을 마쳤습니다$/);
    expect(card).toHaveTextContent(/완료점검을 마쳤습니다보고서 보기/);
    expect(card).not.toHaveTextContent("결과 저장 확인");
    expect(screen.getAllByText(/점검을 마쳤습니다/)).toHaveLength(1);
    expect(screen.queryByText("실행을 마감했습니다")).toBeNull();
    expect(screen.getByText(/점검이 끝나 전송 상태를 더 조회하지 않습니다/)).toBeInTheDocument();
    expect(a.fetchRequestApprovals).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: /보고서 보기/ }));
    expect(goTo).toHaveBeenCalledWith("report");
  });

  it.each([
    [
      "partial",
      { done: 1, policy_limited: 0, incomplete: 2, unknown: 0, stopped: 0 },
      "일부만 점검하고 마감했습니다",
      "일부 완료 / 남은 작업 2",
    ],
    [
      "no_intents",
      { done: 0, policy_limited: 0, incomplete: 0, unknown: 0, stopped: 0 },
      "검사하지 않고 마감했습니다",
      "시도한 계획 없음(검사 안 함)",
    ],
  ] as const)("completed + %s 는 '점검을 마쳤습니다'·완료 톤으로 보이지 않는다(카드 밑 실행 결과 줄은 없음 — 사용자 12/03)", async (outcome, counts, task, line) => {
    saveHandle();
    u.readURLStatus.mockResolvedValue({ ...completed, outcome, intent_outcomes: counts });
    mount("live");
    expect(await screen.findByText(task)).toBeInTheDocument();
    const card = screen.getByRole("region", { name: "지금 상태" });
    // 일부 완료 · 검사 안 함은 카드의 큰 글과 '마감' 딱지로 읽힌다. 밑의 한 줄(남은 작업 수 등)은 뺐다
    expect(card).not.toHaveTextContent(line);
    expect(card).toHaveTextContent("마감");
    expect(card).not.toHaveTextContent("완료점검");
    expect(card).not.toHaveClass(s.ok);
    expect(screen.queryByText(/점검을 마쳤습니다/)).toBeNull();
  });

  it("끝난 점검의 발견은 저장된 결과를 보고서 '발견 목록'과 같은 줄로 보이고(점검 중 발견 목록은 안 부름), 줄을 누르면 오른쪽에 상세", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(completed);
    a.fetchRemediation.mockResolvedValue({
      task_id: 42,
      entries: [
        { ...candidate(1), vuln_class: "idor", context: { endpoint: "/api/items/{id}", observations: [] } },
        candidate(2),
      ],
    });
    const { goTo } = mount("live");
    const sec = await screen.findByRole("region", { name: "발견 목록" });
    // 머리 수는 'n건'만('· 저장된 결과'는 뺐다, 사용자 11/18)
    await waitFor(() => expect(within(sec).getByText("2건")).toBeInTheDocument());
    expect(sec).not.toHaveTextContent("저장된 결과");
    // 보고서와 같은 줄: 위험도(없으면 '등급 없음') · 제목 · 엔드포인트 · 유형 · 판정. 누르면 오른쪽에 상세(사용자 11/23 —
    // 11/17 의 '읽기 줄'에서 바뀜)
    expect(within(sec).queryAllByRole("button")).toHaveLength(2);
    const rows = [...(document.getElementById("lSaved") as HTMLElement).children] as HTMLElement[];
    expect(rows).toHaveLength(2);
    expect(rows[0].tagName).toBe("BUTTON");
    expect(rows[0]).toHaveTextContent(/^위험도 미평가다른 계정 책 조회 1\/api\/items\/\{id\}IDOR검토 필요$/);
    expect(a.fetchRemediation).toHaveBeenCalledWith("42");
    // 끝난 점검은 제품 서버가 점검 중 후보 조회를 닫으므로(409) 부르지 않는다. '점검이 끝나 진행 중 후보 목록을 …' 안내
    // 문장은 뺐다(사용자 11/23)
    expect(c.fetchLiveCandidates).not.toHaveBeenCalled();
    expect(screen.queryByRole("region", { name: "발견한 취약점" })).toBeNull();
    expect(document.getElementById("lFindsEnded")).toBeNull();
    expect(document.body).not.toHaveTextContent("점검이 끝나 진행 중 후보 목록");
    // 제품 판정 경로가 없는 서버(404)는 기존 합계만 표시한다.
    await waitFor(() =>
      expect(within(document.getElementById("lMeta") as HTMLElement).getByText("발견").parentElement).toHaveTextContent(
        /^발견2판정 확정 0$/,
      ),
    );
    fireEvent.click(rows[1]);
    expect(goTo).not.toHaveBeenCalledWith("report");
    const side = await screen.findByRole("complementary", { name: "취약점 상세" });
    expect(within(side).getByRole("heading", { name: "다른 계정 책 조회 2" })).toBeInTheDocument();
    // 끝난 점검은 이미 읽은 저장 결과를 쓴다(다시 부르지 않음)
    expect(a.fetchRemediation).toHaveBeenCalledTimes(1);
    fireEvent.click(within(side).getByRole("button", { name: "진행 요약으로 돌아가기" }));
    expect(await screen.findByRole("complementary", { name: "진행 요약" })).toBeInTheDocument();
  });

  it("중지 요청은 같은 진단에 한 번 (expected revision 은 팀 lib 이 넣는다)", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(running);
    u.commandURLDiagnosis.mockResolvedValue({ ...running, revision: 6, state: "stopping" });
    mount("live");
    // 종료는 되돌릴 수 없어 확인 상자를 거친다. 머리 버튼만으로는 보내지 않는다
    fireEvent.click(await screen.findByRole("button", { name: /종료/ }));
    expect(u.commandURLDiagnosis).not.toHaveBeenCalled();
    const dialog = screen.getByRole("alertdialog");
    await act(async () => {
      fireEvent.click(within(dialog).getByRole("button", { name: "종료" }));
    });
    expect(u.commandURLDiagnosis).toHaveBeenCalledTimes(1);
    expect(u.commandURLDiagnosis).toHaveBeenCalledWith(running, "stop", owner);
    expect(await screen.findByText("중지/마감 중")).toBeInTheDocument();
  });

  it("보고서 회차 요약은 한 줄 여섯 칸(소요, 판정 확정, 취약점, 판단 불가, 발견한 API, 보낸 요청), 시작은 머리로, 종료, 검토 필요, 자산 커버리지는 없다(사용자 11/30, 12/15)", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue({ ...completed, started_at: STARTED_AT, finished_at: FINISHED_AT });
    // 두 번째 후보는 근거 지문이 깨져 결과 불명 — 판단 불가 = 미실행 + 결과 불명
    a.fetchRemediation.mockResolvedValue({
      task_id: 42,
      entries: [candidate(1), { ...candidate(2), source_digest: "x" }],
    });
    mount("report");
    const strip = await screen.findByRole("region", { name: "회차 요약" });
    // 취약점 = [취약점 목록] 탭 수(검토 필요 1 + 결과 불명 1)
    await waitFor(() => expect(within(strip).getByText("취약점").parentElement).toHaveTextContent(/^취약점2$/));
    expect(screen.getByRole("tab", { name: /취약점 목록/ })).toHaveTextContent(/2$/);
    expect(within(strip).getByText("판단 불가").parentElement).toHaveTextContent(/^판단 불가1$/);
    expect([...strip.children].map((c) => c.firstElementChild?.textContent)).toEqual([
      "소요",
      "판정 확정",
      "취약점",
      "판단 불가",
      "발견한 API",
      "보낸 요청",
    ]);
    expect(strip).not.toHaveTextContent(/시작|종료|검토 필요|자산 커버리지/);
    // 탐색 흐름이 없는 점검은 발견한 API · 보낸 요청이 '—'(0 으로 지어내지 않음)
    expect(within(strip).getByText("발견한 API").parentElement).toHaveTextContent(/^발견한 API—$/);
    expect(screen.queryByRole("region", { name: "판정 집계" })).toBeNull();
    expect(document.getElementById("cFound")).toBeNull();
  });

  it("보고서는 자산 커버리지 칸을 두지 않고 커버리지를 읽지 않는다(사용자 12/15)", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue({ ...completed, started_at: STARTED_AT, finished_at: FINISHED_AT });
    a.fetchRemediation.mockResolvedValue({ task_id: 42, entries: [] });
    mount("report");
    const strip = await screen.findByRole("region", { name: "회차 요약" });
    await waitFor(() => expect(within(strip).getByText("소요").parentElement).toHaveTextContent(/^소요5분$/));
    expect(screen.queryByText("자산 커버리지")).toBeNull();
    expect(a.fetchCoverage).not.toHaveBeenCalled();
  });

  it("보고서 머리 메타(모델 · 토큰) 밑, 단계 줄 오른쪽 끝에 [이 주소로 다시 점검] — 누르면 이전 점검 값을 넘기고 새 점검으로 간다(사용자 11/27)", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue({ ...completed, started_at: STARTED_AT, finished_at: FINISHED_AT });
    a.fetchRemediation.mockResolvedValue({ task_id: 42, entries: [] });
    const { goTo } = mount("report");
    const header = (await screen.findByRole("heading", { level: 1, name: "target.example 보고서" })).closest(
      "header",
    ) as HTMLElement;
    const again = await within(header).findByRole("button", { name: "이 주소로 다시 점검" });
    // 메타 밑: 단계 줄과 같은 줄의 오른쪽 끝(머리 높이가 다른 세 화면과 같게 — 단계 줄이 오르내리지 않는다)
    const row = again.closest(`.${s["vh-phrow"]}`) as HTMLElement;
    expect(row).not.toBeNull();
    expect(within(row).getByRole("navigation", { name: "점검 단계" })).toBeInTheDocument();
    expect(again.closest(`.${s["vh-acts"]}`)).toBeNull();
    fireEvent.click(again);
    expect(goTo).toHaveBeenCalledWith("new");
    expect(useWb.getState().prefill).toMatchObject({
      url: completed.input.target_url,
      rest: { profile_id: completed.input.profile_id },
    });
  });

  it("보고서: 시작(월/일 시:분)은 머리 모델 줄 앞, 소요(finished − started)는 회차 요약 줄, 종료는 어디에도 없다(사용자 11/30, 12/15)", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue({ ...completed, started_at: STARTED_AT, finished_at: FINISHED_AT });
    a.fetchRemediation.mockResolvedValue({ task_id: 42, entries: [] });
    mount("report");
    const strip = await screen.findByRole("region", { name: "회차 요약" });
    const cell = (k: string) => within(strip).getByText(k).parentElement as HTMLElement;
    await waitFor(() => expect(cell("소요")).toHaveTextContent(/^소요5분$/));
    expect(strip).not.toHaveTextContent(/시작|종료|연결 전/);
    // 머리 메타 첫 줄: 시작 값, 그 뒤 모델(마우스를 올리면 초까지)
    const header = screen
      .getByRole("heading", { level: 1, name: "target.example 보고서" })
      .closest("header") as HTMLElement;
    const start = within(header).getByText(dateTimeOf(STARTED_AT).slice(5, 16).replace("-", "/"));
    expect(start).toHaveAttribute("title", dateTimeOf(STARTED_AT));
    expect(start.parentElement).toHaveTextContent(/^시작 /);
    expect(start.closest(`.${s["vh-meta-ln"]}`)).toHaveTextContent(/^시작 \S+ \S+모델 /);
    expect(header).not.toHaveTextContent(/종료|소요/);
  });

  it.each([
    ["mixed_integrity", "판정 확정1확정 단계 확정 1"],
    ["source_not_found", "판정 확정0"],
  ])("보고서 요약에 검증된 제품 확정만 합산한다 (%s)", async (fixture, summary) => {
    const { parseProductVerdicts } = await import("../live/productVerdicts");
    const golden = (await import("./product-verdicts.server-golden.json")).default as Record<
      string,
      { task_id: string }
    >;
    // 당시 원본 미확인 행에는 confirmed 값이 있어도 요약에 더해지면 안 된다.
    pv.reply = async () => parseProductVerdicts(golden[fixture], golden[fixture].task_id);
    saveHandle();
    u.readURLStatus.mockResolvedValue(completed);
    a.fetchRemediation.mockResolvedValue({ task_id: 42, entries: [candidate(1)] });
    mount("report");
    const strip = await screen.findByRole("region", { name: "회차 요약" });
    const cell = within(strip).getByText("판정 확정").parentElement as HTMLElement;
    if (fixture === "source_not_found") {
      expect(await screen.findAllByText(/당시 원본 미확인 \/ 당시 정책 동결본/)).toHaveLength(2);
    }
    await waitFor(() => expect(cell.textContent).toBe(summary));
  });

  it("끝난 점검의 진행 요약에도 검증된 제품 확정 수를 합산한다", async () => {
    const { parseProductVerdicts } = await import("../live/productVerdicts");
    const { mixed_integrity: golden } = (await import("./product-verdicts.server-golden.json")).default;
    pv.reply = async () => parseProductVerdicts(golden, golden.task_id);
    saveHandle();
    u.readURLStatus.mockResolvedValue(completed);
    a.fetchRemediation.mockResolvedValue({ task_id: 42, entries: [candidate(1)] });
    mount("live");
    await waitFor(() =>
      expect(within(document.getElementById("lMeta") as HTMLElement).getByText("발견").parentElement).toHaveTextContent(
        /^발견1판정 확정 1$/,
      ),
    );
  });

  it.each(["live", "report"] as const)("제품 판정 조회 중과 503 실패를 확정 합계에 표시한다 (%s)", async (view) => {
    const { ApiError } = await import("@/lib/diagnosis/api");
    const pending = Promise.withResolvers<never>();
    pv.reply = () => pending.promise;
    saveHandle();
    u.readURLStatus.mockResolvedValue(completed);
    a.fetchRemediation.mockResolvedValue({ task_id: 42, entries: [confirmed(1)] });
    mount(view);
    const summary =
      view === "live"
        ? await within(await screen.findByRole("region", { name: "지금 상태" })).findByText("발견")
        : within(await screen.findByRole("region", { name: "회차 요약" })).getByText("판정 확정");
    const cell = summary.parentElement as HTMLElement;
    const known = view === "live" ? "판정 확정 1" : "판정 확정1";
    expect(cell).toHaveTextContent(known);
    expect(cell).toHaveTextContent("확정 단계 판정 읽는 중");

    await act(async () => pending.reject(new ApiError(503, "unavailable")));

    const unreadable = "확정 단계 판정 읽지 못함 / 합계에 빠짐";
    expect(cell).toHaveTextContent(known);
    expect(cell).toHaveTextContent(unreadable);
    expect(cell).not.toHaveTextContent("읽는 중");
    if (view === "report") {
      fireEvent.click(screen.getByRole("tab", { name: "접근통제 지도" }));
      expect(cell).toBeVisible();
      expect(cell).toHaveTextContent(unreadable);
      fireEvent.click(screen.getByRole("tab", { name: "보고서" }));
      expect(screen.getByRole("region", { name: "취약점 점검 보고서" })).toHaveTextContent(unreadable);
    }
  });

  it("보고서 Markdown의 합계와 제품 확정 출처를 함께 표시한다", () => {
    const md = buildPocMarkdown([candidate(1)], {
      targetUrl: "https://target.example/",
      mode: null,
      model: null,
      excluded: null,
      crawl: null,
      productConfirmed: 2,
    });
    expect(md).toContain("- 취약점: 확정 2건 / 검토 필요 1건");
    expect(md).toContain("- 제품 확정 판정: 2건");
    expect(md).not.toContain("제품 E③ 확정 단계");
  });

  it("보고서 Markdown: 제목 밑 안내 문장 없음, 관찰 글 끝 '이 관찰만으로 …' 맺음 문장은 빼고 나머지는 그대로 (사용자 12/15)", () => {
    const obs =
      "실제 통제 요청 GET /users/v1/name1: 전송 시도=true, HTTP 상태=200, 응답 완료=true, 승인 판단=allowed, 결과=complete. 이 관찰만으로 취약점이나 구현 기술을 확정하지 않는다.";
    const step = {
      task_id: 42,
      entry_id: "candidate-1",
      id: `step-${"c".repeat(24)}`,
      number: 1,
      title: "",
      source_step_id: "s1",
      run_ref: "run-1",
      call_ref: "",
      evidence_ref: "e1",
      evidence_version: 1,
      evidence_digest: "e".repeat(64),
      binding_digest: "b".repeat(64),
      observed_at: "2026-11-09T12:10:00Z",
      method: "GET",
      path: "/users/v1/name1",
      prerequisites: "미확인: 저장소와 승인된 비민감 근거에서 확인 필요",
      observation: obs,
      truncated: false,
      capture: { status: "not_captured" as const },
    };
    const summary =
      "GET /users/v1/_debug 는 모든 계정 비밀번호를 돌려준다. 응답은 200 이다. 확인하지 못한 점: 다른 계정도 같은지. 남용 가능성이 있다. 개발 용도로 남겨둔 것으로 보인다. 정상적인 설명: 디버깅용 엔드포인트이지만 현재는 모든 클라이언트에게 개방되어 있다. 공격자는 계정을 가로챌 수 있다.";
    const md = buildPocMarkdown([{ ...candidate(1), summary, steps: [step], steps_truncated: true }], {
      targetUrl: "https://target.example/",
      mode: null,
      model: null,
      excluded: null,
      crawl: null,
    });
    expect(md).not.toMatch(/승인한 대상 안에서|E②|E③/);
    expect(md).not.toContain("이 관찰만으로");
    // 실행 관측이 잘려도 잘림 안내 문장은 두지 않는다
    expect(md).not.toContain("실행 관측이 잘렸습니다");
    // 모델 요약 끝 '정상적인 설명: …' 문장과 '사전 조건: 미확인: …' 줄은 뺀다(사용자 12/15), 요약 앞 문장은 그대로
    // 보고서엔 사실만: 추측, 가능성, 공격자 영향 문장도 뺀다(사용자 12/15)
    // 문장마다 따로 문단(사용자 12/15 '. 다음은 줄 바꿈'), 못 본 것 문장('확인하지 못한 점: …')은 뺀다(사용자 12/15)
    expect(md).toContain("GET /users/v1/_debug 는 모든 계정 비밀번호를 돌려준다.\n\n응답은 200 이다.\n");
    expect(md).not.toMatch(/확인하지 못한 점|다른 계정도 같은지/);
    expect(md).not.toMatch(/가능성|것으로 보인다|공격자/);
    expect(md).not.toMatch(/정상적인 설명|모든 클라이언트에게 개방|사전 조건/);
    expect(md).toContain(
      "  - 관찰: 실제 통제 요청 GET /users/v1/name1: 전송 시도=true, HTTP 상태=200, 응답 완료=true, 승인 판단=allowed, 결과=complete.\n",
    );
  });

  it("에이전트 활동의 작업 번호: 계획 목록에서의 순서(1부터), 목록에 없으면 없음 — 뒤에 계획이 붙어도 앞 번호는 그대로(사용자 12/02)", () => {
    const plan = [{ id: 71 }, { id: 83 }, { id: 84 }];
    expect([71, 83, 84, 99].map((id) => planNoOf(plan, id))).toEqual([1, 2, 3, undefined]);
    expect([71, 83, 84].map((id) => planNoOf([...plan, { id: 85 }], id))).toEqual([1, 2, 3]);
    expect(planNoOf(undefined, 71)).toBeUndefined();
  });

  it("보고서 [에이전트 활동] 탭: 이행점검 뒤 자리, 열 때만 저장된 활동을 읽어 세션 목록으로 보인다(사용자 12/01)", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(completed);
    a.fetchRemediation.mockResolvedValue({ task_id: 42, entries: [candidate(1)] });
    const activityCalls = () =>
      vi.mocked(teamApi.apiFetch).mock.calls.filter(([path]) => String(path).startsWith("/api/exploration/activity"));
    vi.mocked(teamApi.apiFetch).mockImplementation(async (path) =>
      String(path).startsWith("/api/exploration/activity?")
        ? ({
            items: [
              { seq: 1, ts: "", worker: "planner", intent_id: "", kind: "round", summary: "계획 1회차" },
              {
                seq: 2,
                ts: "",
                worker: "work#1",
                intent_id: "8",
                kind: "tool_use",
                tool: "E2HTTP",
                summary: "E2HTTP GET /a",
              },
            ],
            cursor: 2,
          } as never)
        : (undefined as never),
    );
    mount("report");
    const tab = await screen.findByRole("tab", { name: "에이전트 활동" });
    // 탭 줄의 맨 끝(이행점검 · 승인 기록이 있으면 그 뒤)
    expect(screen.getAllByRole("tab").at(-1)).toBe(tab);
    // 열기 전엔 읽지 않는다
    expect(activityCalls()).toHaveLength(0);
    fireEvent.click(tab);
    const panel = screen.getByRole("tabpanel", { name: "에이전트 활동" });
    const side = await within(panel).findByRole("navigation", { name: "세션 목록" });
    expect(activityCalls().map(([path]) => path)).toEqual(["/api/exploration/activity?task=42&limit=500"]);
    expect(
      within(side)
        .getAllByRole("button")
        .map((b) => b.textContent),
    ).toEqual(["계획", "#8의도 #8"]);
    // 끝난 점검이라 '실시간' 표시 · 진행 중 표시는 없다
    expect(within(panel).queryByText("실시간")).toBeNull();
    expect(within(side).getByRole("img", { name: "결과 없이 끝남" })).toBeInTheDocument();
    expect(within(panel).getByRole("list", { name: "의도 #8 기록" })).toHaveTextContent("GET /a");
  });

  it("보고서는 결과 저장이 확인된 뒤에만 실제 task 의 조치 자료를 부른다", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(running);
    mount("report");
    expect(await screen.findByText(/결과가 저장되면 보고서가 나옵니다/)).toBeInTheDocument();
    expect(a.fetchRemediation).not.toHaveBeenCalled();
    expect(a.fetchCoverage).not.toHaveBeenCalled();
    cleanup();
    resetUrl();
    u.readURLStatus.mockResolvedValue(completed);
    // 맥락에 경로 템플릿 · 관찰 메서드가 있으면 시안 ep(m,p) 처럼 줄 · 상세에 엔드포인트를 보인다
    a.fetchRemediation.mockResolvedValue({
      task_id: 42,
      entries: [
        {
          ...candidate(1),
          vuln_class: "idor",
          context: { endpoint: "/api/items/{id}", observations: [{ endpoint: "/api/items/{id}", method: "get" }] },
        },
      ],
    });
    a.fetchCoverage.mockResolvedValue({
      enabled: true,
      scopeRows: 1,
      denominator: 10,
      tested: 4,
      pct: 0.4,
      byType: [],
    });
    mount("report");
    expect(await screen.findByRole("heading", { level: 1, name: "target.example 보고서" })).toBeInTheDocument();
    // 우선 조치 칸은 두지 않는다 (사용자 11/17)
    expect(screen.queryByRole("heading", { name: "우선 조치" })).toBeNull();
    // 위치: 끝난 점검 / 주소 (시안: 보고서 이름은 제목에만, "작업대" 뿌리는 뺐다)
    const crumb = screen.getByRole("navigation", { name: "위치" });
    expect(within(crumb).getByRole("link", { name: "점검 완료" })).toHaveAttribute("href", "#finished");
    expect(crumb).toHaveTextContent(/^점검 완료\/target\.example$/);
    expect(crumb).not.toHaveTextContent("작업대");
    await waitFor(() => expect(a.fetchRemediation).toHaveBeenCalledWith("42"));
    // 저장된 실행 기록(diagnosis-run)은 보고서에서 쓰지 않아 부르지 않는다(사용자 11/19 — 실행 종료 기록 · 요청 수를 뺌)
    expect(a.fetchDiagnosisRun).not.toHaveBeenCalled();
    // 회차 요약 한 줄(사용자 11/30): 후보는 검토 필요, 확정 0 (팀 lib 분류). 판단 불가 = 미실행 + 결과 불명.
    // 커버리지는 서버 값 그대로
    const strip = await screen.findByRole("region", { name: "회차 요약" });
    const cell = (label: string) => within(strip).getByText(label).parentElement as HTMLElement;
    await waitFor(() => expect(cell("취약점")).toHaveTextContent(/^취약점1$/));
    expect(cell("판단 불가")).toHaveTextContent(/^판단 불가0$/);
    expect(cell("판정 확정")).toHaveTextContent(/^판정 확정0$/);
    // 자산 커버리지 칸은 뺐다(사용자 12/15)
    expect(strip).not.toHaveTextContent("자산 커버리지");
    // 머리 줄: 시작 · 소요 · 모델 · 토큰(모델 사용량, 사용자 11/19 짧게). 서버가 주지 않는 시작 · 소요는 '연결 전'(값을
    // 만들지 않음). 자산 커버리지는 요약 칸에만 두고 머리에서 뺐다(사용자 11/17). 모델 사용량 기록이 없으면 '—'
    const header = screen
      .getByRole("heading", { level: 1, name: "target.example 보고서" })
      .closest("header") as HTMLElement;
    expect(header).not.toHaveTextContent("자산 커버리지");
    expect(within(header).getByText(/^토큰/)).toHaveTextContent(/^토큰 —$/);
    expect(header).toHaveTextContent("모델 합성 모델 / 로컬");
    // 단계 줄: 결과 보기가 지금 단계이고, 앞 단계(자산 탐색 · 진단 · 재현 검증)로 눌러서 간다 (사용자 11/17).
    // 마지막 단계 이름은 '결과 보기'(사용자 12/14) — 화면 제목 · 안쪽 [보고서] 탭은 '보고서' 그대로. 단계는 점검 흐름대로
    // 자산 탐색 → 진단 → 재현 검증 → 결과 보기(사용자 12/15)
    const steps = within(header).getByRole("navigation", { name: "점검 단계" });
    expect(within(steps).getByRole("link", { name: /결과 보기/ })).toHaveAttribute("aria-current", "step");
    expect(steps).not.toHaveTextContent("보고서");
    expect(within(steps).getByRole("link", { name: /자산 탐색/ })).toHaveAttribute("href", "#crawl");
    expect(within(steps).getByRole("link", { name: /진단/ })).toHaveAttribute("href", "#live");
    expect(within(steps).getByRole("link", { name: /재현 검증/ })).toHaveAttribute("href", "#report");
    // 서버가 주지 않는 시작은 머리에서, 소요는 요약 줄에서 '연결 전'(값을 만들지 않음)
    expect(within(header).getByText("연결 전").parentElement).toHaveTextContent(/^시작 연결 전/);
    expect(cell("소요")).toHaveTextContent("연결 전");
    expect(header).not.toHaveTextContent(/task #|모델 요청/);
    // 시안 머리 버튼은 '발견 상세'(좁은 화면) 하나
    expect(within(header).queryByRole("button", { name: /새로고침/ })).toBeNull();
    // 발견 목록에 후보가 있다. 위험도 딱지가 맨 앞(심각도 없으면 '위험도 미평가'), 아래 줄은 엔드포인트 · 유형
    const row = within(screen.getByRole("tabpanel", { name: "취약점 목록" })).getByRole("button", {
      name: /다른 계정 책 조회 1/,
    });
    expect(row.firstElementChild).toHaveTextContent("위험도 미평가");
    // 위험도 미평가는 회색 딱지(사용자 11/23)
    expect(row.firstElementChild?.className).toMatch(/sev-none/);
    // 유형은 짧은 이름만(괄호 덧말 없이, 사용자 12/15)
    expect(row).toHaveTextContent("GET /api/items/{id}IDOR");
    expect(within(row).getByText("{id}").tagName).toBe("I");
    // 상세 머리: 유형 · 주소, 엔드포인트 (시안 findingHtml)
    const insp = screen.getByRole("complementary", { name: "취약점 상세" });
    expect(within(insp).getByText(/^IDOR \//)).toBeInTheDocument();
    expect(within(insp).getByText("GET")).toBeInTheDocument();
    // 대표 경로는 취약점 확정이 아닌 관련 경로로 표시한다. 위험도 · 판정을 바꾸는 손잡이는 없다(끝 줄의 [조치 저장]은
    // 이행점검 대상으로 남기는 것뿐 — 사용자 12/02)
    const state = within(insp).getByRole("heading", { name: "상태" }).parentElement as HTMLElement;
    expect(state).toHaveTextContent(
      /^상태IDcandidate-1위험도위험도 미평가판정검토 필요취약점 유형IDOR관련 경로GET \/api\/items\/\{id\}발견 시간\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}이행점검점검$/,
    );
    expect(within(state).queryByRole("combobox")).toBeNull();
    // 상세는 정리했다(사용자 11/17): '연결 전' 자리(계정별 응답 비교 · 다음 단계)와 머리와 겹치는 분류는 두지 않는다
    expect(within(insp).queryByText("계정별 응답 비교")).toBeNull();
    expect(within(insp).queryByText("다음 단계")).toBeNull();
    expect(within(insp).queryByText("분류")).toBeNull();
    // 탭은 화살표로 옮긴다 (시안 selTab): 발견 목록 → 자산 지식 그래프, 고른 탭만 Tab 순서에
    const listTab = screen.getByRole("tab", { name: /취약점 목록/ });
    expect(listTab).toHaveAttribute("tabindex", "0");
    // 탭 이름 앞에 아이콘이 하나씩 있다(사용자 12/04). 꾸밈이라 탭 이름에는 들어가지 않는다(aria-hidden)
    const reportTabs = within(screen.getByRole("tablist", { name: "보고서 내용" })).getAllByRole("tab");
    expect(reportTabs.length).toBeGreaterThan(3);
    for (const t of reportTabs) {
      expect(t.firstElementChild?.tagName.toLowerCase()).toBe("svg");
      expect(t.firstElementChild).toHaveAttribute("aria-hidden", "true");
    }
    // 탭 순서는 점검 흐름대로 취약점 목록 다음이 재현 검증(사용자 12/15)
    fireEvent.keyDown(listTab, { key: "ArrowRight" });
    expect(screen.getByRole("tab", { name: /재현 검증/ })).toHaveAttribute("aria-selected", "true");
    expect(listTab).toHaveAttribute("tabindex", "-1");
    fireEvent.click(screen.getByRole("tab", { name: "자산 지식 그래프" }));
    // 자산 지식 그래프 탭은 자산 관계 그래프에 KG 조회 v1 포함 근거를 붙인다(그리기·실패는 kg-asset-detail.test.tsx). '연결 전' 자리는 없다
    const graphTab = screen.getByRole("tabpanel", { name: "자산 지식 그래프" });
    expect(within(graphTab).queryByText(/^연결 전/)).toBeNull();
    expect(graphTab).toHaveTextContent(/KG 조회 v1\)를 불러오는 중|포함 근거 조회 실패/);
    // 접근통제 지도 탭은 이 점검의 저장 지도를 읽는다(그리기·409·경쟁은 report-access-map.test.tsx). '연결 전' 자리는 없고
    // 따로 있던 지도 화면 바로가기는 없앴다(사용자 12/15 — 지도는 탭 하나)
    fireEvent.click(screen.getByRole("tab", { name: "접근통제 지도" }));
    const mapTab = screen.getByRole("tabpanel", { name: "접근통제 지도" });
    expect(within(mapTab).queryByText(/^연결 전/)).toBeNull();
    expect(within(mapTab).queryByRole("button", { name: /접근통제 지도 화면 열기/ })).toBeNull();
    // '증거 · 요청 기록' 탭은 없고 머리 줄은 토큰(입 · 출)에서 끝난다(사용자 11/19 — 요청 수는 두지 않음).
    // 실행 종료 기록(단계 · 결과 · 실행 ID · 감사)은 어디에도 없다
    expect(screen.queryByRole("tab", { name: "증거 / 요청 기록" })).toBeNull();
    // 이행점검 탭은 저장된 조치가 없어도(이 시험은 이행점검 자료를 주지 않는다) 늘 있다(사용자 12/01)
    expect(screen.getByRole("tab", { name: /^이행점검/ })).toBeInTheDocument();
    expect(within(header).queryByText(/^요청/)).toBeNull();
    // ('정상 종료'는 오른쪽 취약점 상세의 안내 글에도 있어 실행 종료 기록 칸 자체로 확인한다. 실행 ID 는 기술 정보를 뺀 뒤로
    // 화면 어디에도 없다)
    expect(screen.queryByRole("region", { name: "실행 종료 기록" })).toBeNull();
    expect(screen.queryByText(/요청 접수|실행 종료 기록|run-1/)).toBeNull();
    // 다운로드 버튼은 보고서 머리 [복사] 바로 옆, 따로 된 칸, 안내 문장, '탐색 / 선택 범위' 칸은 없다(사용자 12/15)
    fireEvent.click(screen.getByRole("tab", { name: "보고서" }));
    const docTab = screen.getByRole("tabpanel", { name: "보고서" });
    expect(within(docTab).queryByRole("heading", { name: /다운로드|내려받기/ })).toBeNull();
    const copyBtn = within(docTab).getByRole("button", { name: "복사" });
    const dl = within(docTab).getByRole("group", { name: "다운로드" });
    expect(copyBtn.nextElementSibling).toBe(dl);
    expect(
      within(dl)
        .getAllByRole("button")
        .map((b) => b.textContent),
    ).toEqual(["HTML 보고서", "Word 보고서"]);
    expect(within(docTab).queryByText(/종합 HTML/)).toBeNull();
    expect(within(docTab).queryByRole("heading", { name: /탐색 \/ 선택 범위/ })).toBeNull();
    expect(within(docTab).getByRole("button", { name: "HTML 보고서" })).toBeInTheDocument();
    // 모델 사용량은 머리 줄에(따로 제목 칸을 두지 않는다)
    expect(screen.queryByRole("heading", { name: "모델 사용량" })).toBeNull();
  });

  it("보고서 접근통제 지도 탭은 보고서가 보이고 그 탭일 때만 지도를 읽고, 탭이나 화면을 떠났다 오면 다시 읽는다 (#771 리뷰)", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(completed);
    a.fetchRemediation.mockResolvedValue({ task_id: 42, entries: [candidate(1)] });
    const mapReads = () =>
      vi.mocked(teamApi.apiFetch).mock.calls.filter(([path]) => String(path) === "/api/tasks/42/access-map").length;
    // Workbench 처럼 보고서를 두고 route 로 보였다 숨겼다 한다(보고서 화면 visible = route === "report")
    let go: (v: View) => void = noop;
    function Shell() {
      const [route, setRoute] = useState<View>("report");
      go = setRoute;
      return (
        <ShellContext.Provider value={shellValue({ route, goTo: setRoute })}>
          <UrlFeeds />
          <section hidden={route !== "report"}>
            <ReportByMode />
          </section>
        </ShellContext.Provider>
      );
    }
    render(<Shell />);
    await screen.findByRole("tabpanel", { name: "취약점 목록" });
    // 다른 탭(취약점 목록 · 자산 지식 그래프)에서는 지도를 읽지 않는다 — 탭을 무시하면(active={visible}) 여기서 걸린다
    fireEvent.click(screen.getByRole("tab", { name: "자산 지식 그래프" }));
    await act(async () => undefined);
    expect(mapReads()).toBe(0);
    // 지도 탭으로 가면 한 번
    fireEvent.click(screen.getByRole("tab", { name: "접근통제 지도" }));
    await waitFor(() => expect(mapReads()).toBe(1));
    // 다른 탭에 갔다 돌아오면 새 진입이라 한 번 더
    fireEvent.click(screen.getByRole("tab", { name: /취약점 목록/ }));
    await act(async () => undefined);
    expect(mapReads()).toBe(1);
    fireEvent.click(screen.getByRole("tab", { name: "접근통제 지도" }));
    await waitFor(() => expect(mapReads()).toBe(2));
    // 지도 탭에 둔 채 다른 화면으로 가면 읽지 않고, 돌아오면 다시 읽는다 — 화면을 무시하면(active={tab === "map"}) 여기서 걸린다
    act(() => go("dashboard"));
    await act(async () => undefined);
    expect(mapReads()).toBe(2);
    act(() => go("report"));
    await waitFor(() => expect(mapReads()).toBe(3));
  });

  it("보고서 탭은 흐름대로 취약점 목록 → 재현 검증 → 접근통제 지도 → 보고서 순이고, [재현 검증]은 재현 검증 후보만 상태별로 모은다 (사용자 12/15)", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(completed);
    a.fetchRemediation.mockResolvedValue({ task_id: 42, entries: [candidate(1), candidate(2)] });
    // 후보 1은 선택 검증 대상(이력 없음 = 요청 전), 후보 2는 대상이 아니고 이력도 없다
    const pageOf = (id: string, eligible: boolean) => ({
      task_id: "42",
      candidate_id: id,
      evidence_digest: "9".repeat(64),
      automatic: eligible
        ? { status: "insufficient", reason: "selected_verification_required" }
        : { status: "confirmed", reason: "automatic_confirmed" },
      stored_evidence: { state: "available", observation_count: 1 },
      verifications: [],
      truncated: false,
    });
    cv.reply = (_task, id) => pageOf(id, id === "1");
    mount("report");
    await screen.findByRole("tabpanel", { name: "취약점 목록" });
    const tabs = screen.getAllByRole("tab").map((t) => t.textContent ?? "");
    expect(tabs.slice(0, 5).map((t) => t.replace(/\d+$/, ""))).toEqual([
      "취약점 목록",
      "재현 검증",
      "접근통제 지도",
      "보고서",
      "자산 지식 그래프",
    ]);
    // 탭 수 = 재현 검증 후보 수(대상이 아니고 이력도 없는 후보 2는 세지 않는다)
    await waitFor(() => expect(screen.getByRole("tab", { name: /재현 검증/ })).toHaveTextContent(/^재현 검증1$/));
    fireEvent.click(screen.getByRole("tab", { name: /재현 검증/ }));
    const panel = screen.getByRole("tabpanel", { name: "재현 검증" });
    expect(within(panel).getByRole("heading", { name: "요청 전 1건" })).toBeInTheDocument();
    expect(within(panel).getByRole("button", { name: /다른 계정 책 조회 1/ })).toBeInTheDocument();
    expect(within(panel).queryByRole("button", { name: /다른 계정 책 조회 2/ })).toBeNull();
    expect(within(panel).getByText(/기능 수준\(BFLA\) 후보는 아직 지도에 그리지 않아요\(미완\)/)).toBeInTheDocument();
    // 머리 단계 줄은 재현 검증이 지금 단계
    expect(screen.getByRole("link", { name: /재현 검증/ })).toHaveAttribute("aria-current", "step");
    // 오른쪽 상세는 재현 검증 탭에서 고른 후보
    fireEvent.click(within(panel).getByRole("button", { name: /다른 계정 책 조회 1/ }));
    expect(screen.getByRole("complementary", { name: "취약점 상세" })).toHaveTextContent(/다른 계정 책 조회 1/);
    // 지도는 탭 하나: 따로 있던 지도 화면으로 가는 버튼은 없다
    fireEvent.click(screen.getByRole("tab", { name: "접근통제 지도" }));
    expect(screen.queryByRole("button", { name: /접근통제 지도 화면 열기/ })).toBeNull();
  });

  it("접근통제 지도 탭 머리는 IDOR 후보의 재현 검증 단계를 실시간으로 보이고, BFLA 는 두지 않으며, 줄을 누르면 오른쪽 칸에 그 후보 (사용자 12/15)", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(completed);
    a.fetchRemediation.mockResolvedValue({ task_id: 42, entries: [candidate(1), candidate(2), candidate(3)] });
    // 후보 1은 IDOR(객체 수준), 2는 BFLA(기능 수준), 3은 접근통제 분류 없음 — 셋 다 재현 검증 대상이고 이력은 없다(요청 전)
    const access: Record<string, unknown> = {
      "1": { class: "bola", direct_object_reference: true, source: "candidate" },
      "2": { class: "bfla", direct_object_reference: false, source: "candidate" },
    };
    cv.reply = (_task, id) => ({
      task_id: "42",
      candidate_id: id,
      evidence_digest: "9".repeat(64),
      automatic: { status: "insufficient", reason: "selected_verification_required" },
      stored_evidence: { state: "available", observation_count: 1 },
      ...(access[id] ? { access_class: access[id] } : {}),
      verifications: [],
      truncated: false,
    });
    mount("report");
    await screen.findByRole("tabpanel", { name: "취약점 목록" });
    fireEvent.click(screen.getByRole("tab", { name: "접근통제 지도" }));
    const panel = screen.getByRole("tabpanel", { name: "접근통제 지도" });
    const live = await within(panel).findByRole("region", { name: "IDOR 재현 검증 진행" });
    await waitFor(() => expect(within(live).getByRole("heading")).toHaveTextContent("IDOR 재현 검증 진행 1건"));
    const row = within(live).getByRole("button", { name: /다른 계정 책 조회 1/ });
    expect(row).toHaveTextContent("요청 전");
    expect(within(live).queryByRole("button", { name: /다른 계정 책 조회 2/ })).toBeNull();
    expect(within(live).queryByRole("button", { name: /다른 계정 책 조회 3/ })).toBeNull();
    expect(within(live).getByText(/기능 수준\(BFLA\) 후보는 아직 지도에/)).toBeInTheDocument();
    // 지도 탭의 오른쪽 칸은 지도 탭에서 고른 IDOR 후보(처음엔 첫 줄)
    expect(screen.getByRole("complementary", { name: "취약점 상세" })).toHaveTextContent(/다른 계정 책 조회 1/);
    fireEvent.click(row);
    expect(row).toHaveAttribute("aria-current", "true");
  });

  it("지도 탭: 받을 수 없는 후보(409)가 섞이면 다른 줄이 있어도 알리고 건수를 짓지 않는다 (Codex 리뷰 P2)", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(completed);
    a.fetchRemediation.mockResolvedValue({ task_id: 42, entries: [candidate(1), candidate(2)] });
    cv.reply = (_task, id) => {
      if (id === "2") throw new ApiError(409, "diagnosis_not_completed");
      return {
        task_id: "42",
        candidate_id: id,
        evidence_digest: "9".repeat(64),
        automatic: { status: "insufficient", reason: "selected_verification_required" },
        stored_evidence: { state: "available", observation_count: 1 },
        access_class: { class: "bola", direct_object_reference: true, source: "candidate" },
        verifications: [],
        truncated: false,
      };
    };
    mount("report");
    await screen.findByRole("tabpanel", { name: "취약점 목록" });
    fireEvent.click(screen.getByRole("tab", { name: "접근통제 지도" }));
    const live = await within(screen.getByRole("tabpanel", { name: "접근통제 지도" })).findByRole("region", {
      name: "IDOR 재현 검증 진행",
    });
    await within(live).findByRole("button", { name: /다른 계정 책 조회 1/ });
    expect(within(live).getByText(/재현 검증을 받을 수 없는 상태로 끝났어요/)).toBeInTheDocument();
    expect(within(live).getByRole("heading")).toHaveTextContent(/^IDOR 재현 검증 진행$/);
  });

  it("[재현 검증] 후보 상태를 못 읽으면 '후보 없음' · 0건으로 보이지 않고 읽지 못했다고만 한다 (Codex 리뷰 P1)", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(completed);
    a.fetchRemediation.mockResolvedValue({ task_id: 42, entries: [candidate(1)] });
    cv.reply = () => {
      throw new ApiError(500, "internal");
    };
    mount("report");
    await screen.findByRole("tabpanel", { name: "취약점 목록" });
    const tab = screen.getByRole("tab", { name: /재현 검증/ });
    await waitFor(() => expect(tab).toHaveTextContent(/^재현 검증불러오지 못함$/));
    fireEvent.click(tab);
    const panel = screen.getByRole("tabpanel", { name: "재현 검증" });
    expect(within(panel).getByText("후보 1건은 재현 검증 상태를 읽지 못했어요.")).toBeInTheDocument();
    expect(within(panel).queryByText(/재현 검증할 후보가 없어요/)).toBeNull();
  });

  it("오른쪽 발견 상세 머리의 '상세 보기'는 고른 발견의 상세 페이지(왼쪽 카드 · 오른쪽 상태 카드)로 가운데를 바꾸고, '발견 목록으로' 돌아온다", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(completed);
    a.fetchRemediation.mockResolvedValue({
      task_id: 42,
      entries: [candidate(1), { ...candidate(2), vuln_class: "idor", report: "## 재현\n\n- 계정 B 조회" }],
    });
    mount("report");
    const list = await screen.findByRole("tabpanel", { name: "취약점 목록" });
    // 줄에는 상세 보기를 두지 않는다 — 오른쪽 패널 머리 하나
    expect(within(list).queryByRole("button", { name: /상세 보기/ })).toBeNull();
    fireEvent.click(within(list).getByRole("button", { name: /다른 계정 책 조회 2/ }));
    const insp = screen.getByRole("complementary", { name: "취약점 상세" });
    fireEvent.click(within(insp).getByRole("button", { name: "상세 보기" }));
    const page = screen.getByRole("region", { name: "취약점 상세 페이지" });
    expect(within(page).getByRole("heading", { level: 2, name: "다른 계정 책 조회 2" })).toHaveFocus();
    // ARTEX 발견 상세 짜임: 오른쪽 상태 카드(점검 대상 포함), 왼쪽 요약 → 증거 / PoC. 보안 조치, AI 프롬프트는 뺐다(사용자 11/19),
    // 상세 보고서 칸도 뺐다(사용자 12/15 '밑에 PoC 만 남겨')
    const side = within(page).getByRole("complementary", { name: "취약점 상태" });
    expect(side).toHaveTextContent(/IDcandidate-2/);
    // 상태 카드는 모델이 적은 유형을 짧은 이름으로(사용자 12/15)
    expect(side).toHaveTextContent(/취약점 유형IDOR/);
    expect(side).toHaveTextContent(/점검 대상target\.example/);
    expect(
      within(page)
        .getAllByRole("heading", { level: 3 })
        .map((h) => h.textContent),
    ).toEqual(["요약", "증거", "상태"]);
    expect(within(page).queryByRole("region", { name: "상세 보고" })).toBeNull();
    // 페이지를 연 동안 목록 · 오른쪽 발견 상세 패널은 두지 않는다
    expect(screen.queryByRole("tabpanel", { name: "취약점 목록" })).toBeNull();
    expect(screen.queryByRole("complementary", { name: "취약점 상세" })).toBeNull();
    fireEvent.click(within(page).getByRole("button", { name: "취약점 목록으로 돌아가기" }));
    expect(screen.queryByRole("region", { name: "취약점 상세 페이지" })).toBeNull();
    const back = screen.getByRole("tabpanel", { name: "취약점 목록" });
    // 돌아오면 연 발견이 골라져 있다
    expect(within(back).getByRole("button", { name: /다른 계정 책 조회 2/ })).toHaveAttribute("aria-current", "true");
  });

  it("발견 상세 페이지에서 머리 단계 줄의 '결과 보기'를 눌러도 ← 처럼 발견 목록으로 돌아간다", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(completed);
    a.fetchRemediation.mockResolvedValue({ task_id: 42, entries: [candidate(1), candidate(2)] });
    mount("report");
    const list = await screen.findByRole("tabpanel", { name: "취약점 목록" });
    fireEvent.click(within(list).getByRole("button", { name: /다른 계정 책 조회 2/ }));
    fireEvent.click(
      within(screen.getByRole("complementary", { name: "취약점 상세" })).getByRole("button", { name: "상세 보기" }),
    );
    expect(screen.getByRole("region", { name: "취약점 상세 페이지" })).toBeInTheDocument();
    const steps = screen.getByRole("navigation", { name: "점검 단계" });
    fireEvent.click(within(steps).getByRole("link", { name: /결과 보기/ }));
    expect(screen.queryByRole("region", { name: "취약점 상세 페이지" })).toBeNull();
    const back = screen.getByRole("tabpanel", { name: "취약점 목록" });
    expect(within(back).getByRole("button", { name: /다른 계정 책 조회 2/ })).toHaveAttribute("aria-current", "true");
  });

  it("단독 발견 상세(#finding)에서 '발견 목록으로'를 누르면 보고서는 같은 상세가 아니라 발견 목록을 연다 (#695 리뷰)", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(completed);
    a.fetchRemediation.mockResolvedValue({ task_id: 42, entries: [candidate(1), candidate(2)] });
    // Workbench 처럼 두 화면을 함께 두고 route 로 하나만 보인다
    let go: (v: View) => void = noop;
    function Both() {
      const [route, setRoute] = useState<View>("report");
      go = setRoute;
      return (
        <ShellContext.Provider value={shellValue({ route, goTo: setRoute })}>
          <UrlFeeds />
          <section hidden={route !== "report"}>
            <ReportByMode />
          </section>
          <section hidden={route !== "finding"}>
            <UrlFindingLive />
          </section>
        </ShellContext.Provider>
      );
    }
    render(<Both />);
    const list = await screen.findByRole("tabpanel", { name: "취약점 목록" });
    fireEvent.click(within(list).getByRole("button", { name: /다른 계정 책 조회 2/ }));
    fireEvent.click(
      within(screen.getByRole("complementary", { name: "취약점 상세" })).getByRole("button", { name: "상세 보기" }),
    );
    expect(screen.getByRole("region", { name: "취약점 상세 페이지" })).toBeInTheDocument();
    // 주소창에 #finding — 같은 발견이 단독 화면에 뜬다
    act(() => go("finding"));
    expect(await screen.findByRole("heading", { level: 2, name: "다른 계정 책 조회 2" })).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "취약점 목록으로 돌아가기" }));
    // 보고서로 돌아오면 상세 페이지가 아니라 발견 목록
    expect(await screen.findByRole("tabpanel", { name: "취약점 목록" })).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "취약점 상세 페이지" })).toBeNull();
  });

  it("보고서 취약점 상세의 상태 카드 '이행점검' 줄: [조치 저장]으로 저장하고 조치 자료 · 이행점검을 다시 읽는다 — 저장됨 · 저장할 수 없음 · 근거 바뀜 · 실패(사용자 12/02)", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(completed);
    const first = candidate(1);
    const blocked = { ...candidate(2), available: false, unavailable_reason: "현재 근거로 조치를 생성할 수 없습니다." };
    a.fetchRemediation.mockResolvedValue({ task_id: 42, entries: [first, blocked] });
    const save = vi.mocked(generateRemediation);
    mount("report");
    await screen.findByRole("tabpanel", { name: "취약점 목록" });
    const insp = screen.getByRole("complementary", { name: "취약점 상세" });
    const row = () => within(insp).getByText("이행점검").parentElement as HTMLElement;
    const followupReads = () =>
      vi.mocked(teamApi.apiFetch).mock.calls.filter(([path]) => String(path).includes("/remediation-followup")).length;
    await waitFor(() => expect(within(insp).getByText("다른 계정 책 조회 1")).toBeInTheDocument());
    // 저장 전: 버튼. 조치 내용 · 프롬프트 칸은 두지 않는다(사용자 11/19) — 저장만
    const button = within(row()).getByRole("button", { name: "점검" });
    expect(within(insp).queryByRole("heading", { name: /보안 조치|AI 수정 작업용 프롬프트/ })).toBeNull();
    // 근거가 바뀌어 거절(409): 저장하지 않았다고 알리고 다시 읽는다
    save.mockRejectedValueOnce(new ApiError(409, "stale"));
    const readsBefore = a.fetchRemediation.mock.calls.length;
    const followupBefore = followupReads();
    fireEvent.click(button);
    expect(await within(row()).findByRole("alert")).toHaveTextContent("근거가 바뀌어 넣지 못했어요");
    await waitFor(() => expect(a.fetchRemediation.mock.calls.length).toBeGreaterThan(readsBefore));
    // 누르면 '넣는 중' 글 없이 바로 눌린 [점검](사용자 12/15). 그 밖의 실패는 까닭(HTTP 코드)을 적고, 눌리지 않은
    // [점검]으로 돌아와 다시 누를 수 있다. 줄은 위에 붙여 맞춰 실패 글이 생겨도 버튼이 위로 올라가지 않는다
    let fail: ((cause: unknown) => void) | undefined;
    save.mockReturnValueOnce(
      new Promise((_, reject) => {
        fail = reject;
      }),
    );
    fireEvent.click(within(row()).getByRole("button", { name: "점검" }));
    expect(within(row()).getByRole("button", { name: "점검", pressed: true })).toBeDisabled();
    expect(within(row()).queryByText(/넣는 중/)).toBeNull();
    await act(async () => fail?.(new ApiError(503, "HTTP 503")));
    expect(await within(row()).findByRole("alert")).toHaveTextContent("이행점검 대상에 넣지 못했어요 (HTTP 503).");
    expect(within(row()).getByRole("button", { name: "점검" })).toBeEnabled();
    expect(within(row()).getByRole("button", { name: "점검" })).not.toHaveAttribute("aria-pressed");
    expect(row().className).toMatch(/fix-row/);
    // 저장 성공: 이 점검 · 이 취약점 · 기술 보완 없이 보내고, 조치 자료와 이행점검을 다시 읽어 '조치 저장됨'으로 바뀐다
    save.mockResolvedValueOnce({ id: 9, entry_id: "candidate-1", stale: false });
    a.fetchRemediation.mockResolvedValue({
      task_id: 42,
      entries: [{ ...first, record: { id: 9, entry_id: "candidate-1", stale: false } }, blocked],
    });
    fireEvent.click(within(row()).getByRole("button", { name: "점검" }));
    // 넣은 뒤엔 딱지 대신 [점검]이 눌린 채 꺼져 남는다(사용자 12/15)
    const pressed = await within(row()).findByRole("button", { name: "점검", pressed: true });
    expect(pressed).toBeDisabled();
    expect(within(row()).queryByText("대상에 넣음")).toBeNull();
    expect(save.mock.calls.at(-1)?.slice(0, 3)).toEqual([
      "42",
      expect.objectContaining({ entry_id: "candidate-1" }),
      [],
    ]);
    expect(within(row()).getAllByRole("button")).toEqual([pressed]);
    expect(within(row()).queryByRole("alert")).toBeNull();
    expect(followupReads()).toBeGreaterThan(followupBefore);
    // 지금 근거로 조치를 만들 수 없는 취약점: 버튼 없이 '저장할 수 없음'(까닭은 마우스 글)
    fireEvent.click(screen.getByRole("button", { name: /다른 계정 책 조회 2/ }));
    await waitFor(() => expect(within(row()).getByText("넣을 수 없음")).toBeInTheDocument());
    expect(within(row()).getByText("넣을 수 없음")).toHaveAttribute("title", blocked.unavailable_reason);
    expect(within(row()).queryByRole("button")).toBeNull();
  });

  it("저장한 뒤 근거가 바뀐 조치(stale)는 그 말과 [조치 다시 저장]을 보인다", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(completed);
    a.fetchRemediation.mockResolvedValue({
      task_id: 42,
      entries: [{ ...candidate(1), record: { id: 9, entry_id: "candidate-1", stale: true } }],
    });
    mount("report");
    await screen.findByRole("tabpanel", { name: "취약점 목록" });
    const insp = screen.getByRole("complementary", { name: "취약점 상세" });
    const row = await waitFor(() => within(insp).getByText("이행점검").parentElement as HTMLElement);
    expect(within(row).getByText("넣은 뒤 점검 근거가 바뀜")).toBeInTheDocument();
    expect(within(row).getByRole("button", { name: "다시 넣기" })).toBeEnabled();
    // 근거 바뀜 글은 버튼 밑 — 다시 넣어 글이 없어져도 버튼이 움직이지 않는다
    expect(
      within(row)
        .getByRole("button", { name: "다시 넣기" })
        .compareDocumentPosition(within(row).getByText("넣은 뒤 점검 근거가 바뀜")) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(within(row).queryByRole("button", { name: "점검", pressed: true })).toBeNull();
  });

  it("점검 진행 화면의 취약점 상세(끝나기 전)에는 '이행점검 · 조치 저장' 줄이 없다 — 보고서에서만 저장한다", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(completed);
    a.fetchRemediation.mockResolvedValue({ task_id: 42, entries: [candidate(1)] });
    mount("live");
    fireEvent.click(await screen.findByRole("button", { name: /다른 계정 책 조회 1/ }));
    const insp = await screen.findByRole("complementary", { name: /취약점 상세|진행 요약/ });
    await waitFor(() => expect(within(insp).getByText("발견 시간")).toBeInTheDocument());
    expect(within(insp).queryByText("이행점검")).toBeNull();
    expect(within(insp).queryByRole("button", { name: /^점검$|다시 넣기/ })).toBeNull();
  });

  it("보고서 발견 목록은 위험도로 거르고(있는 등급만 · 수) 판정 · 위험도 · 발견 시각 순으로 정렬한다", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(completed);
    a.fetchRemediation.mockResolvedValue({
      task_id: 42,
      entries: [
        { ...candidate(1), severity: "low", observed_at: "2026-11-09T12:01:00Z" },
        { ...candidate(2), severity: "high", observed_at: "2026-11-09T12:03:00Z" },
        { ...candidate(3), observed_at: "2026-11-09T12:02:00Z" },
        // 시각을 못 읽으면 결과 불명이라 예상 등급을 세지 않는다(#666 entrySeverity)
        { ...candidate(4), severity: "high", observed_at: "not-a-time" },
      ],
    });
    mount("report");
    const list = await screen.findByRole("tabpanel", { name: "취약점 목록" });
    // 보고서 취약점 목록도 줄을 다 그리고 그 목록 칸 안에서만 스크롤한다(사용자 12/07)
    await waitFor(() => expect(document.getElementById("rList")?.className).toMatch(/list-scroll/));
    const names = () =>
      [...(document.getElementById("rList") as HTMLElement).querySelectorAll("button")].map(
        (b) => /다른 계정 책 조회 \d/.exec(b.textContent ?? "")?.[0],
      );
    const sevs = within(list).getByRole("group", { name: "위험도로 거르기" });
    // 줄이 있는 등급만 수와 함께 (심각 · 중간은 없음). 위험도 미평가도 줄이 있으면 맨 끝에 둔다(사용자 12/01).
    // '전체 n개' 칸은 오른쪽 'n / n건'과 겹쳐 두지 않는다(사용자 11/18)
    expect(
      within(sevs)
        .getAllByRole("button")
        .map((r) => r.textContent),
    ).toEqual(["높음 1개", "낮음 1개", "위험도 미평가 2개"]);
    expect(within(list).getByText("4 / 4건")).toBeInTheDocument();
    // 위험도 미평가만 골라 보고, 다시 누르면 전체
    fireEvent.click(within(sevs).getByRole("button", { name: "위험도 미평가 2개", pressed: false }));
    expect(within(list).getByText("2 / 4건")).toBeInTheDocument();
    expect(
      [...(document.getElementById("rList") as HTMLElement).querySelectorAll("button")].every((b) =>
        (b.textContent ?? "").startsWith("위험도 미평가"),
      ),
    ).toBe(true);
    fireEvent.click(within(sevs).getByRole("button", { name: "위험도 미평가 2개", pressed: true }));
    expect(within(list).getByText("4 / 4건")).toBeInTheDocument();
    fireEvent.click(within(sevs).getByRole("button", { name: "높음 1개", pressed: false }));
    expect(within(sevs).getByRole("button", { name: "높음 1개", pressed: true })).toBeInTheDocument();
    expect(names()).toEqual(["다른 계정 책 조회 2"]);
    expect(within(list).getByText("1 / 4건")).toBeInTheDocument();
    // 오른쪽 상세도 보이는 줄로 옮긴다
    expect(
      within(screen.getByRole("complementary", { name: "취약점 상세" })).getByRole("heading", { level: 2 }),
    ).toHaveTextContent("다른 계정 책 조회 2");
    // 고른 등급을 다시 누르면 전체
    fireEvent.click(within(sevs).getByRole("button", { name: "높음 1개", pressed: true }));
    expect(within(sevs).getByRole("button", { name: "높음 1개", pressed: false })).toBeInTheDocument();
    expect(within(list).getByText("4 / 4건")).toBeInTheDocument();
    const order = within(list).getByRole("combobox", { name: "정렬" });
    fireEvent.change(order, { target: { value: "new" } });
    // 시각을 못 읽는 줄은 시각 순에서 맨 뒤
    expect(names()).toEqual([
      "다른 계정 책 조회 2",
      "다른 계정 책 조회 3",
      "다른 계정 책 조회 1",
      "다른 계정 책 조회 4",
    ]);
    fireEvent.change(order, { target: { value: "old" } });
    expect(names()).toEqual([
      "다른 계정 책 조회 1",
      "다른 계정 책 조회 3",
      "다른 계정 책 조회 2",
      "다른 계정 책 조회 4",
    ]);
    fireEvent.change(order, { target: { value: "sev" } });
    // 위험도 순: 높음 → 낮음 → 미평가(판정 순 유지: 검토 필요 다른 계정 책 조회 3 → 결과 불명 다른 계정 책 조회 4)
    expect(names()).toEqual([
      "다른 계정 책 조회 2",
      "다른 계정 책 조회 1",
      "다른 계정 책 조회 3",
      "다른 계정 책 조회 4",
    ]);
  });

  it("보고서 발견 목록: 재조회로 고른 발견의 위험도가 바뀌어 거르기에서 빠지면 오른쪽 상세 · '상세 보기'도 보이는 줄로 옮긴다 (#677 리뷰)", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(completed);
    a.fetchRemediation.mockResolvedValue({
      task_id: 42,
      entries: [
        { ...candidate(1), severity: "low" },
        { ...candidate(2), severity: "high" },
        { ...candidate(3), severity: "low" },
      ],
    });
    const { rerender, goTo } = mount("report");
    // 보고서에 다시 들어오면(다른 화면 → 보고서) 저장 결과를 다시 읽는다. 오른쪽 '생성·저장' 버튼은 뺐다(사용자 11/19)
    // 두 화면 전환을 한 act 에 묶으면 React 가 합쳐 그려 다시 읽지 않으므로 따로 그린다
    const show = (route: "live" | "report") =>
      act(() =>
        rerender(
          <ShellContext.Provider value={shellValue({ route, goTo })}>
            <UrlFeeds />
            <ReportByMode />
          </ShellContext.Provider>,
        ),
      );
    const reenter = () => {
      show("live");
      show("report");
    };
    const list = await screen.findByRole("tabpanel", { name: "취약점 목록" });
    const insp = () => screen.getByRole("complementary", { name: "취약점 상세" });
    fireEvent.click(within(list).getByRole("button", { name: /다른 계정 책 조회 2/ }));
    fireEvent.click(within(list).getByRole("button", { name: "높음 1개", pressed: false }));
    expect(within(insp()).getByRole("heading", { level: 2 })).toHaveTextContent("다른 계정 책 조회 2");
    // 다시 들어와 저장 결과를 다시 읽는다: 이번엔 다른 계정 책 조회 2 가 낮음, 다른 계정 책 조회 3 이 높음
    a.fetchRemediation.mockResolvedValue({
      task_id: 42,
      entries: [
        { ...candidate(1), severity: "low" },
        { ...candidate(2), severity: "low" },
        { ...candidate(3), severity: "high" },
      ],
    });
    reenter();
    // 다시 들어오면 목록 요소가 새로 그려지므로 매번 찾는다
    const listNow = () => screen.getByRole("tabpanel", { name: "취약점 목록" });
    await waitFor(() =>
      expect(within(listNow()).getByRole("button", { name: /다른 계정 책 조회 3/ })).toBeInTheDocument(),
    );
    expect(within(listNow()).queryByRole("button", { name: /다른 계정 책 조회 2/ })).toBeNull();
    // '높음' 거르기는 그대로, 목록은 다른 계정 책 조회 3 하나 — 오른쪽 상세 · 줄 표시도 다른 계정 책 조회 3
    expect(within(listNow()).getByRole("button", { name: "높음 1개", pressed: true })).toBeInTheDocument();
    expect(within(listNow()).getByRole("button", { name: /다른 계정 책 조회 3/ })).toHaveAttribute(
      "aria-current",
      "true",
    );
    expect(within(insp()).getByRole("heading", { level: 2 })).toHaveTextContent("다른 계정 책 조회 3");
    fireEvent.click(within(insp()).getByRole("button", { name: "상세 보기" }));
    expect(
      within(screen.getByRole("region", { name: "취약점 상세 페이지" })).getByRole("heading", { level: 2 }),
    ).toHaveTextContent("다른 계정 책 조회 3");
  });

  it("보고서 탭: 참조형 이미지 `![글][이름]` 는 불러오지 않고 대체 글만 — 화면은 그대로, 복사는 엔티티로 숨긴 값도 가린다 (#677 · #975)", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal("navigator", { ...navigator, clipboard: { writeText } });
    saveHandle();
    u.readURLStatus.mockResolvedValue(completed);
    const hidden = "&#112;&#97;&#115;&#115;&#119;&#111;&#114;&#100;&#61;synthetic-reference-mask";
    a.fetchRemediation.mockResolvedValue({
      task_id: 42,
      entries: [{ ...candidate(1), summary: `![${hidden}][proof]\n\n[proof]: /synthetic.png` }],
    });
    mount("report");
    fireEvent.click(await screen.findByRole("tab", { name: "보고서" }));
    const doc = screen.getByRole("region", { name: "취약점 점검 보고서" });
    // 대체 글은 파서가 푼 그대로 보인다(제품 화면은 내부 담당자만 본다, CLAUDE.md 절대규칙 2)
    expect(doc).toHaveTextContent("password=synthetic-reference-mask");
    // 이미지는 불러오지 않는다
    expect(doc.querySelector("img")).toBeNull();
    expect(doc).not.toHaveTextContent("synthetic.png");
    fireEvent.click(within(doc).getByRole("button", { name: "복사" }));
    await within(doc).findByText("보고서 글을 복사했습니다.");
    expect(writeText.mock.calls[0][0]).not.toMatch(/synthetic-reference-mask|&#/);
  });

  // #975 이동찬 리뷰: 보고서 탭 복사도 상세 보고와 같은 복사 처리 — 표 칸 · 줄 경계로 갈린 값이 화면엔 보이고 클립보드엔 없다
  it.each([
    ["엔티티 줄바꿈으로 키 / 값 가름", "password:&#10;synthetic-report-newline-27", "synthetic-report-newline-27"],
    ["표 칸", "| 이름 | 값 |\n| --- | --- |\n| a | api_key=synthetic-report-table |", "synthetic-report-table"],
  ])("보고서 탭: %s — 화면에는 보이고 복사에는 없다", async (_, summary, secret) => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal("navigator", { ...navigator, clipboard: { writeText } });
    saveHandle();
    u.readURLStatus.mockResolvedValue(completed);
    a.fetchRemediation.mockResolvedValue({ task_id: 42, entries: [{ ...candidate(1), summary }] });
    mount("report");
    fireEvent.click(await screen.findByRole("tab", { name: "보고서" }));
    const doc = screen.getByRole("region", { name: "취약점 점검 보고서" });
    expect(doc).toHaveTextContent(secret);
    fireEvent.click(within(doc).getByRole("button", { name: "복사" }));
    await within(doc).findByText("보고서 글을 복사했습니다.");
    expect(writeText.mock.calls[0][0]).not.toContain(secret);
    expect(writeText.mock.calls[0][0]).toContain("[REDACTED]");
  });

  it("보고서 탭: 발견마다 위험도 · 판정 · 요약 · 재현 절차(PoC) · 요청·응답을 Markdown 문서 한 장으로, 정상 대조는 뺀다", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal("navigator", { ...navigator, clipboard: { writeText } });
    saveHandle();
    u.readURLStatus.mockResolvedValue(completed);
    const step = {
      task_id: 42,
      entry_id: "candidate-2",
      id: `step-${"b".repeat(24)}`,
      number: 1,
      title: "계정 B로 계정 A 주문 조회",
      source_step_id: "cross-read",
      run_ref: "run-1",
      call_ref: "",
      evidence_ref: "cross-proof",
      evidence_version: 1,
      evidence_digest: "e".repeat(64),
      binding_digest: "b".repeat(64),
      observed_at: "2026-11-09T12:10:00Z",
      method: "GET",
      path: "/api/orders/2",
      prerequisites: "시험 계정 A / B",
      observation: "200 응답에 계정 A 주문",
      truncated: false,
      capture: { status: "not_captured" as const },
    };
    a.fetchRemediation.mockResolvedValue({
      task_id: 42,
      entries: [
        candidate(1),
        {
          ...candidate(2),
          vuln_class: "idor",
          summary: "&#112;&#97;&#115;&#115;&#119;&#111;&#114;&#100;=synthetic-poc-entity",
          evidence: JSON.stringify({ status: 200, headers: { Authorization: "Bearer synthetic-poc-token" } }),
          steps: [step],
        },
        {
          ...candidate(3),
          entry_id: "verdict-3",
          outcome: "negative",
          status: "allowed",
          verification: "stored_verification",
          title: "정상 대조 줄",
        },
      ],
    });
    mount("report");
    fireEvent.click(await screen.findByRole("tab", { name: "보고서" }));
    // ARTEX '침투 테스트 보고서 (Markdown)' 모양: 아이콘 · 제목, [복사], 상자 안 문서(제목 → 설명 → 정보 → 요약 → 취약점)
    const doc = screen.getByRole("region", { name: "취약점 점검 보고서" });
    expect(within(doc).getByRole("heading", { level: 3 })).toHaveTextContent("취약점 점검 보고서 (Markdown)");
    expect(within(doc).getByRole("heading", { level: 1 })).toHaveTextContent(
      "취약점 점검 보고서: https://target.example/",
    );
    // 제목 밑 안내 문장은 없다(사용자 12/15) — '검토 필요'는 판정 이름과 요약 판정별 수가 말한다
    expect(doc).not.toHaveTextContent("'검토 필요'는 확정이 아니며");
    expect(doc).toHaveTextContent("점검 방식: 설치 범위");
    expect(doc).toHaveTextContent("모델: 합성 모델 / 로컬");
    // 요약은 확정 · 검토 필요를 나눠 센다(정상 대조는 빼고). '확인된 취약점'으로 묶지 않는다
    // 합계 '취약점 n건'은 확정 수처럼 읽혀 두지 않고 판정별로만, 확정이 맨 앞(#773 P2, 절대규칙 5)
    expect(doc).toHaveTextContent("취약점: 확정 0건 / 검토 필요 2건 / 미실행 0건 / 결과 불명 0건");
    expect(doc).not.toHaveTextContent(/취약점: \d+건/);
    expect(doc).not.toHaveTextContent("확인된 취약점");
    // 취약점: '1. [등급 · 판정] 제목' 은 제목(h2)이고 취약점 사이에 구분선 — 어디까지가 몇 번인지 보인다. 정상 대조는 없다
    const items = within(doc)
      .getAllByRole("heading", { level: 2 })
      .map((x) => x.textContent);
    expect(items).toEqual([
      "1. [위험도 미평가 / 검토 필요] 다른 계정 책 조회 1",
      "2. [위험도 미평가 / 검토 필요] 다른 계정 책 조회 2",
    ]);
    expect(doc.querySelectorAll("hr")).toHaveLength(1);
    expect(doc).not.toHaveTextContent("정상 대조 줄");
    // 오른쪽 상세와 같은 이름: 거부된 시도도 있으므로 송신·응답을 단정하지 않는다.
    expect(doc).toHaveTextContent("요청 / 응답:");
    expect(doc).not.toHaveTextContent(/요청 시도|응답 관찰|실행 관측이 잘렸습니다/);
    expect(doc).not.toHaveTextContent(/PoC \/ 증거|ID candidate-/);
    // 재현 단계가 없으면 사실만 한 줄(덧붙이던 안내 문장은 뺐다, 사용자 12/15)
    expect(doc).toHaveTextContent("재현 단계 기록 없음");
    expect(doc).not.toHaveTextContent(/구조화된 실제 재현 단계 미확보|실행하지 않은 절차/);
    expect(doc).toHaveTextContent("요청 1 / 계정 B로 계정 A 주문 조회 — GET /api/orders/2");
    expect(doc).toHaveTextContent("사전 조건: 시험 계정 A / B");
    // 요청·응답은 코드 상자. 화면은 가리지 않고(DLP 폐기), 복사는 가린다(#975 이동찬 P2 — 엔티티로 숨긴 값도)
    expect(doc.querySelector("pre code")).not.toBeNull();
    expect(doc).toHaveTextContent("synthetic-poc-token");
    fireEvent.click(within(doc).getByRole("button", { name: "복사" }));
    await within(doc).findByText("보고서 글을 복사했습니다.");
    expect(writeText.mock.calls[0][0]).not.toMatch(/synthetic-poc-token|synthetic-poc-entity|&#/);
  });

  it("관찰 경로는 실제 요청 경로 원문(observed_endpoint)이 있으면 그것을, 없으면 일반화 경로를 보인다", () => {
    const withCtx = (context: Record<string, unknown>) =>
      ({ ...candidate(1), context }) as unknown as Parameters<typeof entryEp>[0];
    expect(
      entryEp(
        withCtx({
          observations: [
            { endpoint: "GET /api/users/{resource}", method: "GET", observed_endpoint: "GET /api/users/42" },
            { endpoint: "GET /api/users/{resource}", method: "GET", observed_endpoint: "GET /api/users/43" },
          ],
        }),
      ),
    ).toEqual({ m: "GET", p: "/api/users/42", more: 1 });
    // 원문이 없는 관찰(보호 값 · query · 이전 기록)은 일반화 경로 그대로
    expect(entryEp(withCtx({ observations: [{ endpoint: "GET /api/{segment}/{resource}", method: "GET" }] }))).toEqual({
      m: "GET",
      p: "/api/{segment}/{resource}",
      more: 0,
    });
  });

  it("대표 경로와 E② 요청 시도의 관찰 경로를 구분하고 취약한 경로로 단정하지 않는다", () => {
    const obs = (endpoint: string, method?: string) => ({ endpoint, method });
    const withCtx = (context: Record<string, unknown>) =>
      ({ ...candidate(1), context }) as unknown as Parameters<typeof entryEp>[0];
    // 서버가 엔진 후보의 대표 경로를 채우지 않음('미확인') → 관찰 경로
    expect(entryEp(withCtx({ endpoint: "미확인", observations: [obs("GET /users/v1/name1", "GET")] }))).toEqual({
      m: "GET",
      p: "/users/v1/name1",
      more: 0,
    });
    // 같은 경로는 한 번, 다른 경로는 '외 n개'
    expect(
      entryEp(
        withCtx({
          observations: [
            obs("GET /users/v1/name1", "GET"),
            obs("GET /users/v1/name1", "GET"),
            obs("GET /users/v1/name2", "GET"),
          ],
        }),
      ),
    ).toEqual({ m: "GET", p: "/users/v1/name1", more: 1 });
    // 경로 글에 메서드가 없으면 따로 받은 메서드, 경로가 / 로 시작하지 않거나 미확인이면 버린다
    expect(entryEp(withCtx({ observations: [obs("/books/v1", "post")] }))).toEqual({
      m: "POST",
      p: "/books/v1",
      more: 0,
    });
    expect(entryEp(withCtx({ observations: [obs("unknown"), obs("http://x.test/a")] }))).toBeNull();
    // 대표 경로가 있으면 그것(메서드가 글에 있으면 그대로, 없으면 같은 경로 관찰이 한 가지일 때만)
    expect(entryEp(withCtx({ endpoint: "PUT /api/orders/{id}" }))).toEqual({
      m: "PUT",
      p: "/api/orders/{id}",
      more: 0,
    });
    expect(
      entryEp(withCtx({ endpoint: "/api/orders/{id}", observations: [obs("/api/orders/{id}", "DELETE")] })),
    ).toEqual({ m: "DELETE", p: "/api/orders/{id}", more: 0 });
    // 보고서 문서에도 같은 경로와 나머지 수
    const md = buildPocMarkdown(
      [withCtx({ observations: [obs("GET /users/v1/name1", "GET"), obs("GET /users/v1/name2", "GET")] })],
      { targetUrl: "https://target.example/", mode: null, model: null, excluded: null, crawl: null },
    );
    expect(md).toContain("요청 경로 GET /users/v1/name1 외 1개");
    expect(md).not.toContain("관찰된 요청 경로");
    expect(md).not.toContain("취약한 경로");
    // 전송되지 않은 E② 요청 시도도 관찰에 남는다. 그 경로가 취약하다는 뜻으로 표시하면 안 된다.
    const denied = buildPocMarkdown(
      [withCtx({ observations: [{ endpoint: "GET /api/me", method: "GET", observation: "전송 시도=false" }] })],
      { targetUrl: "https://target.example/", mode: null, model: null, excluded: null, crawl: null },
    );
    expect(denied).toContain("요청 경로 GET /api/me");
    expect(denied).not.toContain("취약한 경로");
    expect(denied).toContain("**요청 / 응답:**");
    expect(denied).not.toContain("**실제 요청 / 응답:**");
    const view = render(
      <FindingDetail
        e={withCtx({ observations: [{ endpoint: "GET /api/me", method: "GET", observation: "전송 시도=false" }] })}
        host={null}
        taskId="42"
        onReload={noop}
      />,
    );
    // '관찰된' 은 빼고 '요청 경로'(사용자 12/09)
    expect(within(view.container).getByText("요청 경로")).toBeInTheDocument();
    expect(within(view.container).queryByText("관찰된 요청 경로")).toBeNull();
    expect(within(view.container).queryByText("취약한 경로")).toBeNull();
    view.unmount();
    // 문서도 오른쪽 상세와 같은 이름: 발견 시각, 내부 ID 없음, 서버 기본 단계 제목은 '요청 n'(사용자 11/19 · 11/20)
    expect(md).toMatch(/발견 시간 \d{4}-/);
    expect(md).not.toMatch(/ID candidate-|저장된 실행 관찰/);
    const withStep = buildPocMarkdown(
      [
        {
          ...candidate(1),
          steps: [
            {
              task_id: 42,
              entry_id: "candidate-1",
              id: `step-${"c".repeat(24)}`,
              number: 1,
              title: "저장된 실행 관찰 1",
              source_step_id: "s1",
              run_ref: "run-1",
              call_ref: "",
              evidence_ref: "e1",
              evidence_version: 1,
              evidence_digest: "e".repeat(64),
              binding_digest: "b".repeat(64),
              observed_at: "2026-11-09T12:10:00Z",
              method: "GET",
              path: "/users/v1/name1",
              prerequisites: "",
              observation: "200",
              truncated: false,
              capture: { status: "not_captured" as const },
            },
          ],
        },
      ],
      { targetUrl: "https://target.example/", mode: null, model: null, excluded: null, crawl: null },
    );
    expect(withStep).toContain("- **요청 1** — GET /users/v1/name1");
    expect(withStep).not.toContain("저장된 실행 관찰");
  });

  it("취약점 상세: 요청 시도 · 응답 관찰은 상태 칸 바로 밑, 선택 검증 · 심각도 근거 · AI 분석은 그 아래 (사용자 12/09)", () => {
    const view = render(
      <FindingDetail e={{ ...candidate(1), severity: "high" }} host={null} taskId="42" onReload={noop} />,
    );
    const det = view.container.querySelector(`.${s.fdet}`) as HTMLElement;
    const firstHead = (el: Element | undefined) => el?.querySelector("h3")?.textContent ?? null;
    expect([...det.children].slice(0, 2).map(firstHead)).toEqual(["상태", "① 요청 / 응답"]);
    expect([...det.querySelectorAll("h3")].map((h) => h.textContent)).toEqual([
      "상태",
      "① 요청 / 응답",
      "심각도 근거",
      "② AI 분석",
    ]);
    // 다른 발견으로 바꿔 그리면 칸을 새로 그린다 — 옛 발견의 칸이 남아 쌓이지 않는다
    view.rerender(<FindingDetail e={candidate(2)} host={null} taskId="42" onReload={noop} />);
    view.rerender(<FindingDetail e={candidate(3)} host={null} taskId="42" onReload={noop} />);
    expect([...det.querySelectorAll("h3")].map((h) => h.textContent)).toEqual(["상태", "① 요청 / 응답", "② AI 분석"]);
    expect(within(det).getAllByText("다른 계정 응답 후보")).toHaveLength(1);
    view.unmount();
  });

  it("심각도 근거(칸 이름에 '모델 제안' 없음, 사용자 12/15): 패널은 근거를 문장마다(첫 문장 진하게, 경로 고정폭), CVSS 문장 없이, 'CVSS 점수가 아님' 안내 문장은 패널, 상세 보기 페이지 둘 다 없다 (사용자 12/09, 12/10)", () => {
    const rationale =
      "GET /orders/{id} 응답에 다른 계정 주문이 보였다. CVSS 3.x Base Score 기준 매우 높다. 금융 정보라 높음으로 제안한다.";
    const e = { ...candidate(1), severity: "high", severity_rationale: rationale };
    const view = render(<FindingDetail e={e} host={null} taskId="42" onReload={noop} />);
    const sec = screen.getByRole("heading", { name: "심각도 근거" }).closest(`.${s.isec}`) as HTMLElement;
    expect([...sec.querySelectorAll(`.${s["ai-sum"]} > p`)].map((x) => x.textContent)).toEqual([
      "GET /orders/{id} 응답에 다른 계정 주문이 보였다.",
      "금융 정보라 높음으로 제안한다.",
    ]);
    expect([...sec.querySelectorAll("code")].map((x) => x.textContent)).toEqual(["GET /orders/{id}"]);
    // 모델의 CVSS 문장도, 'CVSS 점수가 아님' 안내 문장 · (?) 도 패널에 없다
    expect(sec).not.toHaveTextContent(/CVSS/);
    expect(within(sec).queryByRole("button", { name: "심각도 근거 설명" })).toBeNull();
    view.unmount();
    // 상세 보기 페이지는 근거 전체 한 덩어리(모델의 CVSS 문장 포함), 안내 문장은 없다
    const page = render(<FindingPage e={e} host={null} taskId="42" onReload={noop} onBack={noop} />);
    const side = page.getByRole("heading", { name: "심각도 근거" }).closest(`.${s.isec}`) as HTMLElement;
    expect(within(side).getByText(rationale)).toBeVisible();
    expect(side).not.toHaveTextContent(/CVSS 점수가 아닙니다/);
    expect(within(side).queryByRole("button", { name: "심각도 근거 설명" })).toBeNull();
    page.unmount();
  });

  it("취약점 유형: 약어가 아닌 이름은 영어 딱지 밑에 한국어 이름이 따로 보인다(사용자 12/15 — 한 줄이면 좁은 패널에서 한국어가 잘렸다)", () => {
    const e = { ...candidate(1), vuln_class: "Security Misconfiguration - Wildcard CORS" } as unknown as Parameters<
      typeof entryEp
    >[0];
    const view = render(<FindingDetail e={e} host="crapi.test:9443" taskId="42" onReload={noop} />);
    const dl = view.container.querySelector("dl[class*='frows-1']") as HTMLElement;
    const dd = within(dl).getByText("취약점 유형").nextElementSibling as HTMLElement;
    expect(dd).toHaveAttribute("title", "Security Misconfiguration - Wildcard CORS");
    expect(within(dd).getByText("Security Misconfiguration").className).toMatch(/chip/);
    expect(within(dd).getByText("보안 설정 오류").className).toMatch(/vt-ko/);
    view.unmount();
  });

  it("취약점 상세 상태 카드는 값을 한 줄로 — 넘치면 … 로 자르고 전체는 마우스 글, 요청 경로는 경로만 줄이고 '외 n개'는 남긴다(사용자 12/09)", () => {
    const long = "CSRF (Cross-Site Request Forgery) + Misconfigured CORS";
    const e = {
      ...candidate(1),
      vuln_class: long,
      context: {
        endpoint: "미확인",
        observations: [
          { endpoint: "POST /{segment}/{resource}", method: "POST" },
          { endpoint: "GET /api/me", method: "GET" },
        ],
      },
    } as unknown as Parameters<typeof entryEp>[0];
    const view = render(<FindingDetail e={e} host="crapi.test:9443" taskId="42" onReload={noop} />);
    const dl = view.container.querySelector("dl[class*='frows-1']") as HTMLElement;
    expect(dl).not.toBeNull();
    const dd = (name: string) => within(dl).getByText(name).nextElementSibling as HTMLElement;
    // 칸 이름은 '취약점 유형', 값은 짧은 이름, 마우스 글에 모델이 적은 전체 값(사용자 12/15)
    expect(within(dl).queryByText("유형")).toBeNull();
    expect(dd("취약점 유형")).toHaveAttribute("title", long);
    expect(dd("취약점 유형")).toHaveTextContent(/^CSRF$/);
    const path = dd("요청 경로");
    expect(path).toHaveAttribute("title", "POST /{segment}/{resource} 외 1개");
    expect(path.className).toMatch(/ep1/);
    // '외 1개'는 경로와 따로 감싸 늘 보인다(글은 그대로)
    expect(path).toHaveTextContent("POST /{segment}/{resource} 외 1개");
    expect(path.querySelector("[class*='ep-more']")).toHaveTextContent("외 1개");
    view.unmount();
    // 한 줄 규칙: 값 칸은 꺾지 않고 … 로 자른다(이행점검 줄 제외), 요청 경로는 경로 칸만 줄고 메서드 · '외 n개'는 줄지 않는다
    const css = readFileSync(join(__dirname, "../workbench.module.css"), "utf8").replace(/\/\*[\s\S]*?\*\//g, "");
    const rule = (sel: string) =>
      [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)].find(([, x]) => x.trim() === sel)?.[2] ?? "";
    expect(rule(".frows.frows-1 dd:not(.fix-save)")).toMatch(/white-space:\s*nowrap/);
    expect(rule(".frows.frows-1 dd:not(.fix-save)")).toMatch(/text-overflow:\s*ellipsis/);
    expect(rule(".frows.frows-1 .chip-list")).toMatch(/flex-wrap:\s*nowrap/);
    expect(rule(".frows.frows-1 .chip-list .chip")).toMatch(/text-overflow:\s*ellipsis/);
    expect(rule(".frows.frows-1 dd.ep1 .p")).toMatch(/text-overflow:\s*ellipsis/);
    expect(rule(".frows.frows-1 dd.ep1 > .m,\n.frows.frows-1 dd.ep1 > .ep-more")).toMatch(/flex:\s*none/);
  });

  it("PoC 문서: 코드 상자 울타리는 본문의 ` 줄보다 길게, 목록 줄 글의 줄바꿈은 띄어쓰기로", () => {
    const md = buildPocMarkdown([{ ...candidate(1), title: "줄\n바꿈", evidence: "a ```` b" }], {
      targetUrl: "https://target.example/",
      mode: null,
      model: null,
      excluded: null,
      crawl: { visited: 3, found: 2 },
    });
    expect(md).toContain("## 1. [위험도 미평가 / 검토 필요] 줄 바꿈");
    // 제목 끝의 '#'는 Markdown 제목 닫기로 읽히지 않게 이스케이프한다(#709 리뷰)
    const hashes = buildPocMarkdown([{ ...candidate(2), title: "다른 계정 책 조회 2 ###" }], {
      targetUrl: null,
      mode: null,
      model: null,
      excluded: null,
      crawl: null,
    });
    expect(hashes).toContain("## 1. [위험도 미평가 / 검토 필요] 다른 계정 책 조회 2 \\#\\#\\#");
    render(<Markdown text={hashes} />);
    expect(screen.getByRole("heading", { level: 2 })).toHaveTextContent(
      /^1\. \[위험도 미평가 \/ 검토 필요\] 다른 계정 책 조회 2 ###$/,
    );
    expect(md).not.toContain("---"); // 구분선은 취약점 사이에만
    expect(md).toContain("- 탐색: 방문 3 / 발견한 API 2");
    expect(md).toContain("`````text\na ```` b\n`````");
  });

  it("보고서 머리 줄의 모델 사용량은 점검 진행과 같은 입력 / 출력 수, 마우스를 올리면 정확한 값과 최대치", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue({
      ...completed,
      model_usage: {
        requests: 2,
        input_tokens: 1200,
        output_tokens: 300,
        reserved_input_tokens: 0,
        reserved_output_tokens: 0,
        cost_usd_micros: 0,
        usage_known: true,
        unknown_usage_calls: 1,
      },
    });
    a.fetchRemediation.mockResolvedValue({ task_id: 42, entries: [candidate(1)] });
    mount("report");
    const header = (await screen.findByRole("heading", { level: 1, name: "target.example 보고서" })).closest(
      "header",
    ) as HTMLElement;
    const use = await within(header).findByText(/^토큰/);
    expect(use).toHaveTextContent(/^토큰 입력 1.2k 출력 300 \(최대\)$/);
    expect(use).toHaveAttribute("title", "입력 1,200 토큰 (최대치)\n출력 300 토큰 (최대치)");
    expect(header).not.toHaveTextContent("자산 커버리지");
  });

  it("단가 상한은 어디에도 없다 — 보고서 머리는 모델 줄, 토큰 줄 두 줄에서 끝난다(사용자 12/15, 12/03 의 토큰 밑 한 줄도 뺌)", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(completed);
    a.fetchRemediation.mockResolvedValue({ task_id: 42, entries: [candidate(1)] });
    const view = mount("report");
    const header = (await screen.findByRole("heading", { level: 1, name: "target.example 보고서" })).closest(
      "header",
    ) as HTMLElement;
    const tokenLine = (await within(header).findByText(/^토큰/)).parentElement as HTMLElement;
    expect(tokenLine.nextElementSibling).toBeNull();
    // 모델과 토큰은 따로 두 줄(사용자 12/15): 모델 줄 바로 다음 줄이 토큰 줄
    const modelLine = within(header).getByText(/^모델/).parentElement as HTMLElement;
    expect(modelLine).not.toBe(tokenLine);
    expect(modelLine.nextElementSibling).toBe(tokenLine);
    expect(modelLine).not.toHaveTextContent("토큰");
    expect(header).not.toHaveTextContent("단가 상한");
    // 회차 기록(단가 상한이 든 model 칸)을 머리 때문에 따로 읽지 않는다
    expect(vi.mocked(teamApi.apiFetch).mock.calls.some(([path]) => String(path).includes("/diagnosis-run"))).toBe(
      false,
    );
    view.unmount();
    cleanup();
    saveHandle();
    mount("live");
    expect(await screen.findByText(/점검을 마쳤습니다/)).toBeInTheDocument();
    expect(screen.queryByText(/단가 상한/)).toBeNull();
  });

  it("다른 진단 만들기: 조회 연결만 끊고 폼을 비운다", async () => {
    saveHandle();
    mount("new");
    const again = await screen.findByRole("button", { name: "새로 입력" });
    expect((screen.getByLabelText(/^사이트 주소$/) as HTMLInputElement).value).toBe("https://target.example/");
    act(() => {
      fireEvent.click(again);
    });
    expect(url.readURLHandle(owner)).toBeNull();
    const target = screen.getByLabelText(/^사이트 주소$/) as HTMLInputElement;
    expect(target.value).toBe("");
    expect(target).toBeEnabled();
    expect(u.commandURLDiagnosis).not.toHaveBeenCalled();
  });
});

describe("레일 (URL 진단)", () => {
  it("이어 보는 진단 한 줄을 보이고 누르면 알맞은 화면으로 간다", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(running);
    const goTo = vi.fn<(v: View) => void>();
    render(
      <ShellContext.Provider value={shellValue({ route: "dashboard", goTo })}>
        <UrlFeeds />
        <LiveRailTasks />
      </ShellContext.Provider>,
    );
    const row = await screen.findByRole("button", { name: /target\.example/ });
    expect(within(row).getByText("엔진 실행 중 / 대상 진단")).toBeInTheDocument();
    // 진행 중 점검의 레일 줄은 진행 중인 점검 화면으로 간다 (시안 v54)
    fireEvent.click(row);
    expect(goTo).toHaveBeenCalledWith("running");
    expect(screen.getByText("완료된 점검 없음")).toBeInTheDocument();
    // 대시보드는 이 점검을 오른쪽에 보이므로 빨간 현재 표시를 단다(사용자 11/24)
    expect(row).toHaveAttribute("aria-current", "true");
  });
});

/** 점검별 대시보드에서 점검 고르기(볼 점검)로 고른다 — 진행 중 · 끝난 점검 목록은 11/30 에 뺐다 */
async function pickDashRun(id: string) {
  const sel = (await screen.findByRole("combobox", { name: "볼 점검" })) as HTMLSelectElement;
  await waitFor(() => expect([...sel.options].some((o) => o.value === id)).toBe(true));
  await act(async () => {
    fireEvent.change(sel, { target: { value: id } });
  });
}

describe("대시보드 · 인증 (URL 진단)", () => {
  it("점검 정보 '보낸 요청'은 대상에 나간 요청 총계(e2-flow target_requests), 마우스 올리면 내역(사용자 11/25)", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(running);
    const prev = vi.mocked(teamApi.apiFetch).getMockImplementation();
    vi.mocked(teamApi.apiFetch).mockImplementation(async (path, ...rest) => {
      if (String(path).startsWith(`/api/tasks/${running.task_id}/e2-flow`))
        return {
          format: "abc2lab.e2-flow-view/v1",
          journal: "verified",
          last_index: 0,
          more: false,
          omitted_calls: 0,
          counts: {
            attempts: 56,
            allowed: 56,
            denied: 0,
            unsupported: 0,
            forward_attempted: 56,
            responses: 56,
            unknown: 0,
            transient: 0,
            withheld: 0,
            calls: 0,
          },
          calls: [],
          target_requests: {
            model: 50,
            login: 6,
            confirmation: 0,
            unclassified: 0,
            exploration: 0,
            exploration_state: "none",
            total: 56,
          },
        } as never;
      if (prev) return prev(path, ...rest);
      throw new ApiError(404, "not found");
    });
    mount("dashboard");
    const sent = await screen.findByTitle("모델 50 / 로그인 6");
    expect(sent).toHaveTextContent(/^56건/);
  });

  it("대시보드(점검별): 진행 중 · 끝난 점검 목록은 없고(왼쪽 패널에 있음, 사용자 11/30) 점검 고르기로 고르면 상세에서 알맞은 화면으로 간다", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(running);
    const { goTo } = mount("dashboard");
    await pickDashRun("job-1");
    expect(screen.queryByRole("region", { name: "진행 중인 점검" })).toBeNull();
    expect(screen.queryByRole("region", { name: "보존된 끝난 점검" })).toBeNull();
    expect(screen.getByText("합성 모델")).toBeInTheDocument();
    // 상세 (시안 act-shop): 진행 중 · 주소, 점검 진행, 진행 화면 열기
    const detail = screen.getByRole("complementary", { name: "선택한 항목 상세" });
    expect(within(detail).getByRole("heading", { level: 2, name: "점검 진행" })).toBeInTheDocument();
    fireEvent.click(within(detail).getByRole("button", { name: /진행 화면 열기/ }));
    expect(goTo).toHaveBeenCalledWith("live");
  });

  it("진행 중 상세: 시작 칸은 서버 시작 시각과 그 기준 경과 — 화면이 새 스톱워치를 만들지 않는다", async () => {
    // 새로 연 화면이라도 경과는 서버 started_at 부터 센다(시작 = 지금 − 90초 → '1분'). 시계는 모의하지 않는다
    const startedAt = new Date(Date.now() - 90_000).toISOString();
    saveHandle();
    u.readURLStatus.mockResolvedValue({ ...running, started_at: startedAt });
    mount("dashboard");
    await pickDashRun("job-1");
    const detail = screen.getByRole("complementary", { name: "선택한 항목 상세" });
    await waitFor(() =>
      expect(within(detail).getByText("시작").nextElementSibling).toHaveTextContent(
        `${dateTimeOf(startedAt)} / 경과 1분`,
      ),
    );
    // 서버 시간 상한(time_limit)이 없는 회차는 남은 시간을 만들지 않는다(#991)
    expect(within(detail).getByText("남은 시간").nextElementSibling).toHaveTextContent("연결 전");
  });

  it("남은 시간 · 확정 단계(#991): 상태 응답의 시간 상한 · server_time 으로 서버 시계 기준 남은 시간, confirmation 은 그대로", async () => {
    const now = Date.now();
    const iso = (ms: number) => new Date(ms).toISOString();
    // 서버 시계가 브라우저보다 3분 빠르다. 상한은 서버 기준 7분 30초 뒤, 모델 호출 마감은 3분 30초 뒤
    const server = now + 3 * 60_000;
    const time_limit = {
      run_deadline_at: iso(server + 7.5 * 60_000),
      model_close_at: iso(server + 3.5 * 60_000),
      model_drain_ms: 90_000,
      confirmation_reserve_ms: 120_000,
      shutdown_margin_ms: 30_000,
    };
    saveHandle();
    u.readURLStatus.mockResolvedValue({ ...running, time_limit });
    statusExtra.mockReturnValue({
      serverTime: iso(server),
      confirmation: { record: "absent", status: null, reason: null },
    });
    mount("live");
    const insp = await screen.findByRole("complementary", { name: "진행 요약" });
    // 남은 시간은 머리의 [일시정지] [종료] 밑(단계 줄 오른쪽 끝)에 있고 오른쪽 점검 정보에는 없다(사용자 12/02)
    const head = screen.getByRole("banner");
    // 브라우저 시계로 셌다면 10분 30초가 남은 것처럼 보였을 것
    await waitFor(() =>
      expect(within(head).getByText("남은 시간").nextElementSibling).toHaveTextContent("7분 / 모델 호출 3분 남음"),
    );
    expect(
      within(head).getByRole("button", { name: /종료/ }).compareDocumentPosition(within(head).getByText("남은 시간")) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(within(insp).queryByText("남은 시간")).toBeNull();
    expect(within(insp).getByText("확정 단계").nextElementSibling).toHaveTextContent("확정 단계 아직 기록 전");
    expect(within(insp).queryByText(/꺼짐/)).toBeNull();
    // 같은 값이 대시보드 상세(요약 패널)에도
    cleanup();
    saveHandle();
    mount("dashboard");
    await pickDashRun("job-1");
    const detail = screen.getByRole("complementary", { name: "선택한 항목 상세" });
    await waitFor(() =>
      expect(within(detail).getByText("남은 시간").nextElementSibling).toHaveTextContent("7분 / 모델 호출 3분 남음"),
    );
    expect(within(detail).getByText("확정 단계").nextElementSibling).toHaveTextContent("확정 단계 아직 기록 전");
  });

  it("확정 단계: 상태 재조회가 실패하면 앞 조회의 확정 단계 줄 · 시계 차를 남기지 않는다(#1009 이동찬 P2)", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(running);
    statusExtra.mockReturnValue({
      confirmation: { record: "recorded", status: "completed", reason: null },
      serverTime: new Date().toISOString(),
    });
    mount("dashboard");
    await pickDashRun("job-1");
    const detail = screen.getByRole("complementary", { name: "선택한 항목 상세" });
    await waitFor(() =>
      expect(within(detail).getByText("확정 단계").nextElementSibling).toHaveTextContent("확정 단계 마침"),
    );
    u.readURLStatus.mockRejectedValue(new Error("status read failed"));
    await act(async () => {
      await runUrlAction("refresh");
    });
    expect(useUrl.getState().job).toBeNull();
    expect(useUrl.getState().confirmation).toBeUndefined();
    expect(useUrl.getState().clockOffsetMs).toBeNull();
    expect(screen.queryByText("확정 단계")).toBeNull();
    expect(screen.queryByText("확정 단계 마침")).toBeNull();
  });

  it("남은 시간 · 확정 단계: 시간 상한 · confirmation 칸이 없는 회차는 진행 요약에 줄을 두지 않는다", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(running);
    mount("live");
    const insp = await screen.findByRole("complementary", { name: "진행 요약" });
    await within(insp).findByText("점검 정보");
    expect(within(insp).queryByText("남은 시간")).toBeNull();
    // 시간 상한이 없는 회차는 머리에도 남은 시간 자리를 두지 않는다
    expect(within(screen.getByRole("banner")).queryByText("남은 시간")).toBeNull();
    expect(within(insp).queryByText("확정 단계")).toBeNull();
  });

  it("대시보드: 결과가 저장되기 전에는 발견을 부르지 않고 '없음'이라 하지 않는다 · 위치 줄 없음", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(running);
    mount("dashboard");
    const sec = await screen.findByRole("region", { name: "발견 / 검토 대상" });
    expect(await within(sec).findByText(/결과가 저장되면 여기에 나옵니다/)).toBeInTheDocument();
    expect(a.fetchRemediation).not.toHaveBeenCalled();
    expect(within(sec).queryByText(/저장된 발견이 없습니다/)).toBeNull();
    expect(within(sec).queryByRole("group", { name: "위험도로 거르기" })).toBeNull();
    // 위치가 제목과 같기만 해서 위치 줄을 그리지 않는다 (시안 v83)
    expect(screen.queryByRole("navigation", { name: "위치" })).toBeNull();
    // 요약 4칸(숫자만): 결과 저장 전 발견 · 결과 확인은 0 이 아니라 "—", 서버에 없는 토큰 30일 집계는 자리만
    const strip = screen.getByRole("region", { name: "요약" });
    const cell = (k: string) => within(strip).getByText(k).parentElement as HTMLElement;
    expect(cell("발견 / 검토 대상")).toHaveTextContent(/^발견 \/ 검토 대상—결과가 저장되면 셉니다$/);
    expect(cell("결과 확인")).toHaveTextContent(/^결과 확인—/);
    expect(cell("토큰 사용량 / 최근 30일")).toHaveTextContent(/^토큰 사용량 \/ 최근 30일— 연결 전.*점검당 평균 —$/);
    // 그 아래 원형 게이지 4개(사용자 11/24): 결과 저장 전 위험도 · 판정은 "—"와 이유, 탐색 흐름이 없는 점검은 탐색도 "—"
    const rings = screen.getByRole("region", { name: "분포" });
    const ring = (k: string) => within(rings).getByRole("region", { name: k });
    expect(ring("위험도")).toHaveTextContent("—");
    // 원 밑 설명 글은 없다(사용자 11/30) — 문제(승인 대기 · 전송 기록 못 읽음 등)가 있을 때만 적는다
    for (const k of ["위험도", "판정", "탐색"]) expect([k, ring(k).querySelector("p")]).toEqual([k, null]);
    // 이 시험은 전송 기록 조회가 실패하는 서버라 그 문제 글만 남는다
    expect(ring("전송 통제").querySelector("p")).toHaveTextContent(/^전송 기록을 읽지 못했습니다$/);
    expect(within(ring("위험도")).getByRole("img")).toHaveAccessibleName("결과 저장 전");
    await pickDashRun("job-1");
    // 상세 (시안 act-shop): 지금 하는 일은 서버 단계, 시작 · 남은 시간 · 발견은 '연결 전', 결정 대기는 서버 값
    const detail = screen.getByRole("complementary", { name: "선택한 항목 상세" });
    expect(within(detail).getByText("지금 하는 일")).toBeInTheDocument();
    for (const k of ["시작", "남은 시간", "발견"])
      expect(within(detail).getByText(k).nextElementSibling).toHaveTextContent("연결 전");
    expect(within(detail).getByText("결정 대기").nextElementSibling).toHaveTextContent("없음");
    expect(within(detail).queryByText("소요")).toBeNull();
  });

  // #917 리뷰 P2: 서버는 결정(허용 · 거부 · 미지원)과 사유(결과 불명 · 송신 실패)를 따로 센다 — 보내다 결과를 모르게 된 시도는
  // 허용이면서 결과 불명이라, 허용을 그대로 쓰면 조각 합이 시도 수를 넘어 원이 겹친다
  const e2View = (journal: "verified" | "invalid", counts: Partial<Record<string, number>>) => ({
    format: "abc2lab.e2-flow-view/v1",
    journal,
    last_index: 0,
    more: false,
    omitted_calls: 0,
    counts: {
      attempts: 0,
      allowed: 0,
      denied: 0,
      unsupported: 0,
      forward_attempted: 0,
      responses: 0,
      unknown: 0,
      transient: 0,
      withheld: 0,
      calls: 0,
      ...counts,
    },
    calls: [],
  });
  const mountE2Ring = async (view: ReturnType<typeof e2View>) => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(completed);
    vi.mocked(teamApi.apiFetch).mockImplementation(
      async (path) => (String(path) === "/api/tasks/42/e2-flow" ? view : {}) as never,
    );
    mount("dashboard");
    const rings = await screen.findByRole("region", { name: "분포" });
    return within(rings).getByRole("region", { name: "전송 통제" });
  };
  // 탐색 결과 · 커버리지 · 전송 통제 흐름 화면은 들어가는 버튼이 없었다(사용자 12/14, 발견 기록 F19)
  it("대시보드 탐색 카드 [탐색 결과] [커버리지] · 전송 통제 카드 [흐름 보기]는 그 화면으로 간다", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(completed);
    vi.mocked(teamApi.apiFetch).mockImplementation(
      async (path) => (String(path) === "/api/tasks/42/e2-flow" ? e2View("verified", {}) : {}) as never,
    );
    const { goTo } = mount("dashboard");
    const rings = await screen.findByRole("region", { name: "분포" });
    const ring = (k: string) => within(rings).getByRole("region", { name: k });
    for (const [k, name, to] of [
      ["탐색", "탐색 결과", "explore"],
      ["탐색", "커버리지", "coverage"],
      ["전송 통제", "흐름 보기", "e2flow"],
    ] as const) {
      fireEvent.click(within(ring(k)).getByRole("button", { name }));
      expect(goTo).toHaveBeenLastCalledWith(to);
    }
    // 위험도 · 판정 원은 아래 목록이 곧 자세한 내용이라 버튼이 없다
    for (const k of ["위험도", "판정"]) expect(within(ring(k)).queryByRole("button")).toBeNull();
  });
  it("대시보드 전송 통제 원: 허용이면서 결과 불명인 시도를 두 번 세지 않는다(조각 합 = 진단 요청)", async () => {
    // 시도 5 = 허용 4 + 거부 1, 허용 4 중 1은 결과 불명 · 1은 송신 실패 → 허용(응답까지) 2 · 막음 1 · 결과 불명 · 실패 2
    const ring = await mountE2Ring(
      e2View("verified", {
        attempts: 5,
        allowed: 4,
        denied: 1,
        forward_attempted: 4,
        responses: 2,
        unknown: 1,
        transient: 1,
        calls: 5,
      }),
    );
    await waitFor(() =>
      expect(within(ring).getByRole("img")).toHaveAccessibleName("진단 요청 5 / 허용 2 / 막음 1 / 결과 불명 / 실패 2"),
    );
    const legend = [...ring.querySelectorAll("li")].map((li) => li.textContent);
    expect(legend).toEqual(["허용2", "막음1", "결과 불명 / 실패2"]);
  });
  it("대시보드 전송 통제 원: 전송 기록 검증 실패(journal invalid)는 0건으로 그리지 않는다", async () => {
    // 검증 실패면 서버가 수를 전부 0으로 보낸다 — '진단 요청 0 · 허용 0'은 아무것도 안 보낸 것처럼 읽힌다(절대 규칙 5)
    const ring = await mountE2Ring(e2View("invalid", {}));
    await waitFor(() => expect(within(ring).getByRole("img")).toHaveAccessibleName("전송 기록 검증 실패"));
    expect(ring).toHaveTextContent("전송 기록 검증 실패");
    expect(ring).not.toHaveTextContent("E② 가 받은 진단 요청");
    expect(ring.querySelectorAll("li")).toHaveLength(0);
  });
  it("대시보드 전송 통제 원: 막음 + 결과 불명 · 실패가 진단 요청보다 많은 기록은 나누어 그리지 않는다", async () => {
    const ring = await mountE2Ring(e2View("verified", { attempts: 1, allowed: 1, unknown: 1, transient: 1, calls: 1 }));
    await waitFor(() => expect(ring).toHaveTextContent("전송 기록의 수가 맞지 않아 나누어 보이지 않습니다"));
    expect(ring.querySelectorAll("li")).toHaveLength(0);
  });

  it("대시보드: 저장된 결과에서 정상 대조를 빼고 위험도 순으로 보이며, 위험도 칩으로 거른다", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(completed);
    a.fetchRemediation.mockResolvedValue({
      task_id: 42,
      entries: [
        { ...candidate(1), severity: "medium" },
        confirmed(2, "critical"),
        negative(3),
        confirmed(4, "high"),
        candidate(5),
      ],
    });
    mount("dashboard");
    const sec = await screen.findByRole("region", { name: "발견 / 검토 대상" });
    await waitFor(() => expect(a.fetchRemediation).toHaveBeenCalledWith("42"));
    const titles = () =>
      Array.from(
        sec.querySelectorAll("[data-dsel^='fd-']"),
        (x) => x.textContent?.match(/(발견|다른 계정 책 조회) \d+/)?.[0],
      );
    await waitFor(() => expect(titles()).toEqual(["발견 2", "발견 4", "다른 계정 책 조회 1", "다른 계정 책 조회 5"]));
    // 건수 옆에 확정 수를 따로 (확정만 취약점 · 절대 규칙 5)
    expect(within(sec).getByText("4건 / 확정 2")).toBeInTheDocument();
    // 심각도를 안 준 발견은 '위험도 미평가', 날짜는 없다 (시안 v90)
    const noSev = sec.querySelector("[data-dsel='fd-candidate-5']") as HTMLElement;
    expect(within(noSev).getByText("위험도 미평가")).toBeInTheDocument();
    for (const r of sec.querySelectorAll("[data-dsel^='fd-']")) expect(r.textContent).not.toMatch(/\d{1,2}:\d{2}/);
    // 요약 4칸(숫자만): 정상 대조를 뺀 4건 · 확정 · 검토 필요 수 · 결과 확인(결과 불명 + 미실행) 0
    const strip = screen.getByRole("region", { name: "요약" });
    const cell = (k: string) => within(strip).getByText(k).parentElement as HTMLElement;
    expect(within(cell("발견 / 검토 대상")).getByText("4")).toBeInTheDocument();
    // 위험도별 수 글은 두지 않는다(사용자 12/07 — 아래 원 · 거르기 버튼에 같은 수). 칸은 이름과 수만
    expect(cell("발견 / 검토 대상")).toHaveTextContent(/^발견 \/ 검토 대상4$/);
    expect(strip.querySelector("#dSevSub")).toBeNull();
    expect(strip.querySelector("#dSevStack")).toBeNull();
    expect(cell("결과 확인")).toHaveTextContent("결과 불명 0 / 미실행 0");
    // 끝난 점검이라 결정할 것이 없다 (시안 v77 '모두 결정함')
    expect(cell("결정 대기")).toHaveTextContent(/^결정 대기0모두 결정함$/);
    // 그 아래 원형 게이지(사용자 11/24): 정상 대조를 뺀 4건을 위험도 · 판정으로 나눠 보이고, 끝난 점검이라 승인 대기 줄은 없다
    const rings = screen.getByRole("region", { name: "분포" });
    const ring = (k: string) => within(rings).getByRole("region", { name: k });
    // 위험도: 발견 전부(확정 2 + 검토 필요 2)를 위험도별로 — 아래 위험도 거르기 버튼 수와 같다(사용자 12/07). '예상'이라는 말은 없다
    expect(within(ring("위험도")).getByRole("img")).toHaveAccessibleName(
      "발견 4건 / 심각 1 / 높음 1 / 중간 1 / 낮음 0 / 위험도 미평가 1",
    );
    expect(ring("위험도")).not.toHaveTextContent("예상");
    // 심각 · 높음 · 중간 · 낮음은 0 이어도 늘 두고(사용자 11/24), 미평가는 있을 때만(여기선 검토 필요 후보 하나가 미평가)
    const sevLegend = [...ring("위험도").querySelectorAll("li")].map((li) => li.textContent);
    expect(sevLegend).toEqual(["심각1", "높음1", "중간1", "낮음0", "위험도 미평가1"]);
    // 판정: 확정 2 / 전체 4, 판단 불가(결과 불명 + 미실행) 0
    expect(ring("판정")).toHaveTextContent("2/4");
    expect(within(ring("판정")).getByRole("img")).toHaveAccessibleName("확정 2 / 검토 필요 2 / 판단 불가 0");
    // 끝난 점검이라 승인 대기 줄은 없다(카드가 노랗지 않음)
    expect(ring("전송 통제")).not.toHaveTextContent("승인 대기");
    // 처음 상세는 가장 위험한 발견. 끝난 점검의 발견이라 보고서로 간다 (시안 inspFor fd-blog)
    const detail = screen.getByRole("complementary", { name: "선택한 항목 상세" });
    expect(within(detail).getByText("발견 2")).toBeInTheDocument();
    expect(within(detail).getByRole("link", { name: /보고서 열기/ })).toHaveAttribute("href", "#report");
    // 발견 상세에 '연결 전' 자리(계정별 응답 비교 · 다음 단계)는 두지 않는다 (사용자 11/17)
    expect(within(detail).queryByText("계정별 응답 비교")).toBeNull();
    // 칩: 전체 4 · 심각 1 · 높음 1 · 중간 1 · 위험도 미평가 1 (0건인 낮음은 숨김)
    const chips = within(sec).getByRole("group", { name: "위험도로 거르기" });
    expect(within(chips).queryByRole("button", { name: /낮음/ })).toBeNull();
    fireEvent.click(within(chips).getByRole("button", { name: /높음/ }));
    expect(titles()).toEqual(["발견 4"]);
    expect(within(sec).getByText("1건 / 확정 1")).toBeInTheDocument();
    // 보던 발견(발견 2)이 걸러지면 남은 첫 줄로 상세가 바뀐다
    expect(within(detail).getByText("발견 4")).toBeInTheDocument();
    fireEvent.click(within(chips).getByRole("button", { name: /전체/ }));
    fireEvent.click(within(sec).getByRole("button", { name: /다른 계정 책 조회 5/ }));
    expect(within(detail).getByText("다른 계정 책 조회 5")).toBeInTheDocument();
  });

  it("대시보드: 확정 0 · 미실행 · 결과 불명만 있으면 '취약점 n건'으로 보이지 않는다 (절대 규칙 5)", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(completed);
    a.fetchRemediation.mockResolvedValue({
      task_id: 42,
      entries: [
        { ...candidate(1), outcome: "not_executed", status: "policy_not_executed" },
        { ...candidate(2), verification: "" },
      ],
    });
    mount("dashboard");
    const sec = await screen.findByRole("region", { name: "발견 / 검토 대상" });
    await waitFor(() => expect(sec.querySelectorAll("[data-dsel^='fd-']")).toHaveLength(2));
    expect(within(sec).getByText("2건 / 확정 0")).toBeInTheDocument();
    expect(within(sec).getByText("미실행")).toBeInTheDocument();
    expect(within(sec).getByText("결과 불명")).toBeInTheDocument();
    // 목록 제목 · 건수 어디에도 "취약점"이라 부르지 않는다
    expect(within(sec).queryByText(/취약점/)).toBeNull();
    expect(screen.queryByRole("heading", { name: /취약점/ })).toBeNull();
  });

  it("대시보드: 발견은 처음부터 다 그리고 그 목록 칸 안에서만 스크롤한다 — [모두 보기] · [접기] 없음(사용자 12/07)", async () => {
    saveHandle();
    u.readURLStatus.mockResolvedValue(completed);
    a.fetchRemediation.mockResolvedValue({
      task_id: 42,
      entries: Array.from({ length: 8 }, (_, i) => candidate(i + 1)),
    });
    mount("dashboard");
    const sec = await screen.findByRole("region", { name: "발견 / 검토 대상" });
    const rows = () => sec.querySelectorAll("[data-dsel^='fd-']").length;
    await waitFor(() => expect(rows()).toBe(8));
    expect(within(sec).queryByRole("button", { name: "모두 보기" })).toBeNull();
    expect(within(sec).queryByRole("button", { name: "접기" })).toBeNull();
    // 목록 칸이 스스로 스크롤한다(높이 상한 + overflow-y auto)
    const list = sec.querySelector("#dTodo") as HTMLElement;
    expect(list.className).toMatch(/list-scroll/);
    const css = readFileSync(join(__dirname, "../workbench.module.css"), "utf8").replace(/\/\*[\s\S]*?\*\//g, "");
    const rule =
      [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)].find(([, x]) => x.trim() === ".list.list-scroll")?.[2] ?? "";
    expect(rule).toMatch(/max-height:/);
    expect(rule).toMatch(/overflow-y:\s*auto/);
  });

  it("토큰은 v2 catalog 로 먼저 확인한다: 401 → 로그인, /api/tasks 는 부르지 않는다", async () => {
    u.readURLCatalog.mockRejectedValue(new ApiError(401, "authentication_required"));
    await act(async () => {
      await checkLiveAuth();
    });
    expect(getLiveAuthState()).toBe("login");
    expect(a.fetchTasks).not.toHaveBeenCalled();
  });

  it("v2 catalog 가 받아 주면 ready — URL 진단 서버의 /api/tasks(하위 경로 리다이렉트)를 부르지 않고 실행 요청도 없다", async () => {
    await act(async () => {
      await checkLiveAuth();
    });
    expect(getLiveAuthState()).toBe("ready");
    expect(a.fetchTasks).not.toHaveBeenCalled();
    expect(u.createURLDraft).not.toHaveBeenCalled();
    expect(u.commandURLDiagnosis).not.toHaveBeenCalled();
  });

  it("v2 준비 서비스만 안 되면(503) ready 로 두고 /api/tasks 로 넘어가지 않는다", async () => {
    u.readURLCatalog.mockRejectedValue(new ApiError(503, "preparation_service_unavailable"));
    await act(async () => {
      await checkLiveAuth();
    });
    expect(getLiveAuthState()).toBe("ready");
    expect(a.fetchTasks).not.toHaveBeenCalled();
  });

  it("v2 가 아니면(404) 기존처럼 /api/tasks 로 확인한다: 성공 → ready, 401 → 로그인", async () => {
    u.readURLCatalog.mockRejectedValue(new ApiError(404, "HTTP 404"));
    await act(async () => {
      await checkLiveAuth();
    });
    expect(a.fetchTasks).toHaveBeenCalledTimes(1);
    expect(getLiveAuthState()).toBe("ready");
    a.fetchTasks.mockRejectedValue(new ApiError(401, "expired"));
    await act(async () => {
      await checkLiveAuth();
    });
    expect(getLiveAuthState()).toBe("login");
  });

  it("공용 조회(점검 목록 · 승인 대기)는 v2 서버와 확인 중에는 부르지 않는다", async () => {
    resetUrl({ kind: "checking" });
    const { unmount } = render(<LiveFeeds />);
    await act(async () => {
      await Promise.resolve();
    });
    expect(a.fetchTasks).not.toHaveBeenCalled();
    act(() => useUrl.setState({ cap: { kind: "v2", catalog } }));
    await act(async () => {
      await Promise.resolve();
    });
    expect(a.fetchTasks).not.toHaveBeenCalled();
    act(() => useUrl.setState({ cap: { kind: "unavailable", message: "미설치" } }));
    await act(async () => {
      await Promise.resolve();
    });
    expect(a.fetchTasks).not.toHaveBeenCalled();
    unmount();
  });
});

it.each([
  "ai_auto_v1",
  "user_approval_v1",
] as const)("초안 저장 어댑터가 %s 모드와 제외 경로를 보존한다", async (mode) => {
  const input = url.urlDiagnosisInput("https://target.example/", "profile-1", "소유 워크플로", mode, "/excluded");
  resetUrl({ kind: "v2", catalog });
  u.createURLDraft.mockResolvedValue({ ...draft, input });
  u.commandURLDiagnosis.mockResolvedValue({ ...ready, input });
  expect(await runUrlAction("validate", input)).toBe(true);
  expect(u.createURLDraft.mock.calls[0][0]).toEqual(input);
  expect(useUrl.getState().handle?.input.workflow_mode).toBe(mode);
  expect(useUrl.getState().job?.input.excluded_paths).toBe("/excluded");
});

it("탐색 화면에서 중지 버전 충돌을 안내하고 GET 확인 전에는 중지를 다시 보내지 않는다", async () => {
  useUrl.setState({
    cap: { kind: "v2", catalog },
    handle,
    job: running,
    verified: false,
    uncertain: true,
    error: "revision_conflict",
  });
  u.readURLStatus.mockResolvedValue(running);
  render(
    <ShellContext.Provider value={shellValue({ route: "crawl" })}>
      <WorkflowCrawlLive />
    </ShellContext.Provider>,
  );
  expect(screen.getByRole("alert")).toHaveTextContent("revision_conflict");
  expect(screen.queryByRole("button", { name: "점검 취소" })).not.toBeInTheDocument();
  expect(u.commandURLDiagnosis).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: "상태 다시 조회" }));
  await waitFor(() => expect(screen.getByRole("button", { name: "점검 취소" })).toBeEnabled());
  expect(u.readURLStatus).toHaveBeenCalledTimes(1);
  expect(u.commandURLDiagnosis).not.toHaveBeenCalled();
});

// 자동 모드(preauthorized_scope)는 범위에 쓰기 메서드가 있으면 건별 확인 없이 보낸다(C21). 시작 전 동의 문구도 그렇게 말한다.
it.each([
  [["GET", "HEAD", "POST"], "쓰기(POST) 건별 확인 없이 보냄"],
  [["GET"], "쓰기 요청 없음 (읽기만)"],
])("자동 모드 범위 %j 는 쓰기를 어떻게 보내는지 표시한다", async (methods, short) => {
  const input = { ...ready.input, workflow_mode: "ai_auto_v1" as const };
  u.readURLStatus.mockResolvedValue({
    ...ready,
    input,
    scope: { ...scope, approval_mode: "preauthorized_scope", methods },
  });
  saveHandle({ ...handle, input });
  mount("new");
  // 요약 '쓰기 요청' 줄이 말한다(안전 장치 목록의 긴 승인 방식 줄은 겹쳐 뺐다, 사용자 11/18)
  await screen.findByText("승인된 사이트 및 경로에만 요청");
  const sum = screen.getByRole("complementary", { name: "점검 요약" });
  // 진단 모드 이름 밑에 범위 확인 뒤 서버 승인 방식 한 줄
  expect(within(sum).getByText("진단 모드").nextElementSibling).toHaveTextContent(
    new RegExp(`^AI 자동 승인${short.replace(/[()]/g, "\\$&")}$`),
  );
  expect(within(sum).queryByText(/임의 query 로 진행/)).toBeNull();
});

// http 대상(C22)은 범위 확인 뒤 안전 장치에 평문 경고를 보인다. https 대상에는 없다(#527 이경준 리뷰).
it.each([
  ["http://target.example", true],
  ["https://target.example", false],
])("범위 origin %s 의 평문 경고 표시: %s", async (origin, warned) => {
  u.readURLStatus.mockResolvedValue({ ...ready, scope: { ...scope, origin } });
  saveHandle(handle);
  mount("new");
  await screen.findByText("승인된 사이트 및 경로에만 요청");
  expect(screen.queryByText("암호화하지 않는 주소 (http)") !== null).toBe(warned);
});

// 전송 통제 정책은 결과가 아니라 범위라 안전 장치 제목 옆에서 연다(작업대 실데이터 계약 §7-(1)).
it("안전 장치 제목 옆 '정책 전체 보기'는 전송 통제 정책 화면으로 간다", async () => {
  u.readURLStatus.mockResolvedValue(ready);
  saveHandle(handle);
  const { goTo } = mount("new");
  await screen.findByRole("heading", { name: "안전 장치" });
  fireEvent.click(screen.getByRole("button", { name: "정책 전체 보기" }));
  expect(goTo).toHaveBeenCalledWith("controlpolicy");
});

// 정책 선언 화면은 들어가는 버튼이 없어 주소(#declaration)로만 열렸다(사용자 12/14). 안전 장치 제목 옆 [정책 전체 보기] 앞에 둔다
it("안전 장치 제목 옆 '정책 선언'은 정책 선언 화면으로 간다", async () => {
  u.readURLStatus.mockResolvedValue(ready);
  saveHandle(handle);
  const { goTo } = mount("new");
  const head = (await screen.findByRole("heading", { name: "안전 장치" })).parentElement as HTMLElement;
  expect(
    within(head)
      .getAllByRole("button")
      .map((b) => b.textContent),
  ).toEqual(["정책 선언", "정책 전체 보기"]);
  fireEvent.click(within(head).getByRole("button", { name: "정책 선언" }));
  expect(goTo).toHaveBeenCalledWith("declaration");
});

it("선택적 승인 범위는 읽기 사전 승인과 쓰기 건별 확인을 구분해 표시한다", async () => {
  const input = { ...ready.input, workflow_mode: "user_approval_v1" as const };
  u.readURLStatus.mockResolvedValue({ ...ready, input, scope: { ...scope, approval_mode: "workbench_selective_v1" } });
  saveHandle({ ...handle, input });
  mount("new");
  await screen.findByText("승인된 사이트 및 경로에만 요청");
  // 요약 '쓰기 요청' 줄이 범위 확인 뒤에는 서버 승인 방식을 따른다 (리뷰 #507). 같은 뜻 긴 줄은 안전 장치에서 뺐다(사용자 11/18)
  expect(screen.queryByText("쓰기 메서드 요청은 한 건씩 승인한 것만 보냄")).toBeNull();
  const sum = screen.getByRole("complementary", { name: "점검 요약" });
  expect(within(sum).getByText("진단 모드").nextElementSibling).toHaveTextContent(
    /^사용자 승인쓰기 요청 한 건씩 승인$/,
  );
  expect(within(sum).queryByText(/^범위 확인 전 기본 원칙/)).toBeNull();
  expect(screen.getByText("https://target.example / / / GET")).toBeInTheDocument();
  expect(screen.getByRole("heading", { name: "안전 장치" })).toBeInTheDocument();
  expect(screen.queryByText("모든 요청 / 승인 기록 남김")).toBeNull();
  // 절대규칙 6 고지: 안전 장치의 경고 줄('열면 지워지는 주소는 빼 두세요')과 그 밑 짧은 고지는 뺐다(사용자 12/15). 예시 / 제외
  // 경로 쓰는 법 / 원래 고지 문장은 제외 경로 칸 이름 옆 (?) 메모에 있다(시작 확인 describe 에서 본다)
  expect(screen.queryByText("열면 지워지는 주소는 빼 두세요")).toBeNull();
  expect(screen.queryByText("조회 요청도 데이터를 바꿀 수 있고, 서버는 검증하지 않음")).toBeNull();
});

it("새 점검은 상태 조회가 준비 서비스 503 으로 실패해도 그 글과 '진단 상태를 확인하지 못했습니다.'를 띄우지 않는다 (사용자 12/15)", async () => {
  saveHandle();
  u.readURLStatus.mockRejectedValue(new ApiError(503, "preparation_service_unavailable"));
  mount("new");
  await waitFor(() => expect(useUrl.getState().error).toBe(url.URL_SERVICE_UNAVAILABLE_TEXT));
  expect(screen.queryByText(url.URL_SERVICE_UNAVAILABLE_TEXT)).toBeNull();
  expect(screen.queryByText("진단 상태를 확인하지 못했습니다.")).toBeNull();
  expect(screen.queryByText(/시작 \/ 모델 호출을 자동으로 다시 보내지 않습니다/)).toBeNull();
});

it("UrlNotices quiet 는 503 글과 재전송 안내 줄만 숨기고, 다른 오류 글은 그대로 띄운다. 기본(다른 화면)은 다 띄운다", () => {
  act(() => useUrl.setState({ error: url.URL_SERVICE_UNAVAILABLE_TEXT, uncertain: true }));
  const view = render(<UrlNotices />);
  expect(screen.getByRole("alert")).toHaveTextContent(url.URL_SERVICE_UNAVAILABLE_TEXT);
  expect(screen.getByText(/시작 \/ 모델 호출을 자동으로 다시 보내지 않습니다/)).toBeInTheDocument();
  view.rerender(<UrlNotices quiet />);
  expect(screen.queryByRole("alert")).toBeNull();
  expect(screen.queryByText(/시작 \/ 모델 호출을 자동으로 다시 보내지 않습니다/)).toBeNull();
  const other = url.urlDiagnosisError(new ApiError(409, "conflict"));
  act(() => useUrl.setState({ error: other }));
  expect(screen.getByRole("alert")).toHaveTextContent(other);
});

describe("실행 결과 한 줄(urlOutcomeText)", () => {
  const counts = (
    c: Partial<Record<"done" | "policy_limited" | "incomplete" | "unknown" | "stopped" | "goal_met", number>>,
  ) => ({
    done: 0,
    policy_limited: 0,
    incomplete: 0,
    unknown: 0,
    stopped: 0,
    ...c,
  });
  it.each([
    [
      { state: "completed", outcome: "partial", intent_outcomes: counts({ done: 1, incomplete: 2 }) },
      "일부 완료 / 남은 작업 2",
    ],
    [{ state: "completed", outcome: "no_intents", intent_outcomes: counts({}) }, "시도한 계획 없음(검사 안 함)"],
    [
      { state: "completed", outcome: "complete", intent_outcomes: counts({ done: 1, policy_limited: 2 }) },
      "계획한 작업 모두 마감 / 정책상 검증 안 됨 2",
    ],
    [
      {
        state: "completed",
        outcome: "partial",
        closing_reason: "budget_limited",
        intent_outcomes: counts({ incomplete: 1 }),
      },
      "일부 완료 / 남은 작업 1 / 예산 상한에서 마감 / 찾은 취약점은 보존",
    ],
    [{ state: "cancelled", intent_outcomes: counts({ done: 1, stopped: 2 }) }, "중지됨 / 끝난 1 / 끊긴 2"],
    [
      { state: "cancelled", intent_outcomes: counts({ done: 1, goal_met: 2, stopped: 4 }) },
      "중지됨 / 끝난 1 / 목표 결론(확인 전)으로 중단 2 / 끊긴 4",
    ],
    [
      { state: "completed", outcome: "partial", intent_outcomes: counts({ done: 1, incomplete: 1, unknown: 2 }) },
      "일부 완료 / 남은 작업 1 / 결과 불명 2",
    ],
    [
      { state: "completed", outcome: "partial", intent_outcomes: counts({ done: 1, unknown: 1 }) },
      "일부 완료 / 결과 불명 1",
    ],
    // 목표 달성으로 작업이 끝나 멈춘 작업은 남은 작업이 아니라 complete에 따로 보인다(#875 발견 6).
    [
      { state: "completed", outcome: "complete", intent_outcomes: counts({ done: 3, policy_limited: 2, goal_met: 2 }) },
      "계획한 작업 모두 마감 / 정책상 검증 안 됨 2 / 목표 결론(확인 전)으로 중단 2",
    ],
    [{ state: "completed" }, ""],
  ] as const)("%o → %s", (job, text) => {
    expect(urlOutcomeText(job as Parameters<typeof urlOutcomeText>[0])).toBe(text);
  });
});

describe("시험 계정 인증 표시(urlAccountAuthRows, §3.4·§4)", () => {
  it("결과를 §4 문구로 매핑하고 계정 라벨 순으로 정렬한다", () => {
    expect(
      urlAccountAuthRows({ shopper: "login_failed", "acct-a": "authenticated", admin_2: "session_not_found" }),
    ).toEqual([
      ["acct-a", "인증됨"],
      ["admin_2", "비인증 진행 / 세션 없음"],
      ["shopper", "비인증 진행 / 로그인 실패"],
    ]);
  });
  it("인증 못 한 결과는 전부 '비인증 진행'으로 보인다(접근 차단·성공 아님, 절대 규칙 5)", () => {
    const rows = urlAccountAuthRows({ a: "login_failed", b: "session_not_found", c: "result_unknown", d: "not_sent" });
    for (const [, label] of rows) {
      expect(label).toMatch(/^비인증 진행/);
      expect(label).not.toMatch(/접근|차단|성공|확인됨/);
    }
  });
});

describe("외부 전송 동의(설치 때 한 번, 2026-11-26)", () => {
  /** 외부 모델 하나 · 대상 승인 · 시험 계정. consent 는 서버 동의 상태, "fail" 이면 조회 실패. */
  async function externalTarget(
    consent: "open" | "install" | "admin" | "none" | "fail",
    opts: { postFails?: boolean; postChanged?: boolean } = {},
  ) {
    let state = consent;
    u.readURLCatalog.mockResolvedValue({ ...catalog, profiles: [{ ...catalog.profiles[0], model: externalModel }] });
    vi.mocked(teamApi.apiFetch).mockImplementation(async (path, init) => {
      const p = String(path);
      if (isConsentPath(p)) {
        if (init?.method === "POST") {
          if (opts.postFails) throw new Error("fixed-consent-unavailable");
          if (opts.postChanged) throw new ApiError(409, "statement_changed");
          state = "admin";
          return consentBody("admin") as never;
        }
        if (state === "fail") throw new Error("fixed-consent-unavailable");
        return consentBody(state) as never;
      }
      if (p.includes("targets/resolve"))
        return { target: { id: "target-1", origin: "https://target.example", state: "approved" } } as never;
      if (p.endsWith("/accounts")) return { accounts: [{ label: "tester", credential_configured: true }] } as never;
      return { credential: { configured: true, model: externalModel.model } } as never;
    });
    u.createURLDraft.mockImplementation(async (input) => ({ ...draft, input }));
    const view = mount("new");
    const url = await screen.findByLabelText(/^사이트 주소$/);
    fireEvent.change(url, { target: { value: "https://target.example/app" } });
    fireEvent.blur(url);
    await screen.findByText("등록됨");
    tickStartConfirm();
    return { view, recover: () => (state = "open") };
  }
  const rangeButton = () => screen.getAllByRole("button", { name: "승인 범위 확인" })[0];
  const summary = () => screen.getByRole("complementary", { name: "점검 요약" });
  const consentPosts = () =>
    vi.mocked(teamApi.apiFetch).mock.calls.filter(([p, init]) => isConsentPath(p) && init?.method === "POST");

  it("동의가 없으면 서버 문장을 요약에 보이고, 한 번 동의하기 전에는 범위 확인을 막는다", async () => {
    await externalTarget("open");
    const box = await within(summary()).findByRole("checkbox", { name: TRANSFER_STATEMENT });
    expect(screen.getByText(/이 설치에서 한 번만 받습니다/)).toBeInTheDocument();
    expect(rangeButton()).toBeDisabled();
    // 바닥 줄 '오른쪽 약관 동의에서 이 설치의 외부 전송에 한 번 동의하세요'는 뺐다(사용자 12/15)
    expect(screen.queryByText(/이 설치의 외부 전송에 한 번 동의하세요/)).toBeNull();
    const save = screen.getByRole("button", { name: "동의 남기기" });
    expect(save).toBeDisabled();
    fireEvent.click(box);
    fireEvent.click(save);
    // 동의한 뒤엔 동의 칸이 사라지고 아무 글도 남기지 않는다('외부 전송 동의됨'도 뺐다, 사용자 12/15)
    await waitFor(() => expect(screen.queryByRole("checkbox", { name: TRANSFER_STATEMENT })).toBeNull());
    expect(screen.queryByText(/외부 전송 동의됨/)).toBeNull();
    expect(screen.queryByText(/관리자 화면|2026-11-26/)).toBeNull();
    expect(consentPosts()).toHaveLength(1);
    expect(JSON.parse(String(consentPosts()[0][1]?.body))).toEqual({
      statement_confirmed: true,
      statement_sha256: createHash("sha256").update(TRANSFER_STATEMENT, "utf8").digest("hex"),
    });
    expect(screen.queryByRole("checkbox", { name: TRANSFER_STATEMENT })).toBeNull();
    await waitFor(() => expect(rangeButton()).toBeEnabled());
    fireEvent.click(rangeButton());
    await waitFor(() => expect(u.createURLDraft).toHaveBeenCalledTimes(1));
    // 회차별 동의 칸은 초안 입력에 만들지 않는다
    expect(u.createURLDraft.mock.calls[0][0]).not.toHaveProperty("external_test_accounts");
  });
  it("설치 때 동의한 설치는 다시 묻지 않고 동의 글도 두지 않는다('외부 전송 동의됨'도 뺌, 사용자 12/15)", async () => {
    await externalTarget("install");
    await waitFor(() => expect(rangeButton()).toBeEnabled());
    expect(within(summary()).queryByText(/외부 전송 동의/)).toBeNull();
    expect(within(summary()).queryByText(/설치 때|2026-11-26/)).toBeNull();
    expect(screen.queryByRole("button", { name: "동의 남기기" })).toBeNull();
    // 시험 계정이 있으면 외부 모델도 '로그인해서'를 고르면 시험 계정으로 로그인한다(설치 동의가 다룸, 처음엔 '로그인 없이')
    fireEvent.click(screen.getByRole("radio", { name: "로그인해서 점검" }));
    await waitFor(() =>
      expect(within(summary()).getByText("로그인").nextElementSibling).toHaveTextContent("시험 계정 로그인"),
    );
  });
  it("동의 상태를 읽지 못하면 동의 없음으로 보지 않고 막은 채 다시 확인하게 한다", async () => {
    const { recover } = await externalTarget("fail");
    const alert = await within(summary()).findByRole("alert");
    expect(alert).toHaveTextContent("외부 전송 동의 상태를 확인하지 못했습니다");
    expect(screen.queryByRole("button", { name: "동의 남기기" })).toBeNull();
    expect(rangeButton()).toBeDisabled();
    recover();
    fireEvent.click(within(alert).getByRole("button", { name: "다시 확인" }));
    expect(await within(summary()).findByRole("checkbox", { name: TRANSFER_STATEMENT })).toBeInTheDocument();
  });
  it("동의를 남기지 못하면 동의로 보이지 않고 계속 막는다", async () => {
    await externalTarget("open", { postFails: true });
    fireEvent.click(await within(summary()).findByRole("checkbox", { name: TRANSFER_STATEMENT }));
    fireEvent.click(screen.getByRole("button", { name: "동의 남기기" }));
    expect(
      await within(summary()).findByText("동의를 남기지 못했습니다. 동의 상태를 다시 확인해 주세요."),
    ).toBeInTheDocument();
    expect(screen.queryByText(/외부 전송 동의됨/)).toBeNull();
    expect(rangeButton()).toBeDisabled();
  });
  it("동의 사이에 서버 문장이 바뀌면 동의로 보이지 않고 새 문장을 다시 읽는다", async () => {
    await externalTarget("open", { postChanged: true });
    fireEvent.click(await within(summary()).findByRole("checkbox", { name: TRANSFER_STATEMENT }));
    const reads = () =>
      vi.mocked(teamApi.apiFetch).mock.calls.filter(([p, init]) => isConsentPath(p) && !init?.method).length;
    const before = reads();
    fireEvent.click(screen.getByRole("button", { name: "동의 남기기" }));
    expect(
      await within(summary()).findByText("동의 문장이 바뀌었습니다. 새 문장을 읽고 다시 동의해 주세요."),
    ).toBeInTheDocument();
    await waitFor(() => expect(reads()).toBe(before + 1));
    expect(screen.queryByText(/외부 전송 동의됨/)).toBeNull();
    expect(rangeButton()).toBeDisabled();
  });
  it("외부 모델이 없는 설치라고 하면 동의 칸 없이 진행한다", async () => {
    await externalTarget("none");
    await waitFor(() => expect(rangeButton()).toBeEnabled());
    expect(screen.queryByRole("button", { name: "동의 남기기" })).toBeNull();
    expect(screen.queryByText(/외부 전송 동의됨/)).toBeNull();
  });
  it("서버가 만들 수 없는 동의 응답은 동의로 읽지 않는다", async () => {
    u.readURLCatalog.mockResolvedValue({ ...catalog, profiles: [{ ...catalog.profiles[0], model: externalModel }] });
    vi.mocked(teamApi.apiFetch).mockImplementation(
      async (path) =>
        (isConsentPath(path)
          ? { external_consent: { required: true, statement: TRANSFER_STATEMENT, consented: true, source: "runner" } }
          : { credential: { configured: true, model: externalModel.model } }) as never,
    );
    mount("new");
    fireEvent.change(await screen.findByLabelText(/^사이트 주소$/), {
      target: { value: "https://target.example/app" },
    });
    expect(await within(summary()).findByRole("alert")).toHaveTextContent("외부 전송 동의 상태를 확인하지 못했습니다");
  });
  it("로컬 모델은 외부 전송 동의를 읽지 않는다", async () => {
    vi.mocked(teamApi.apiFetch).mockImplementation(async () => ({ configured: true }) as never);
    mount("new");
    fireEvent.change(await screen.findByLabelText(/^사이트 주소$/), {
      target: { value: "https://target.example/app" },
    });
    tickStartConfirm();
    await waitFor(() => expect(rangeButton()).toBeEnabled());
    expect(vi.mocked(teamApi.apiFetch).mock.calls.some(([p]) => isConsentPath(p))).toBe(false);
  });
});

it("회차별 동의로 결속된 예전 외부 회차는 정규화·새로고침 뒤에도 '시험 계정 로그인'으로 보인다 (리뷰 이동찬)", async () => {
  // 저장된 회차 입력은 external_test_accounts=true(11/26 전 회차별 동의). 안내 · 요약은 저장된 서버 입력을 기준으로 한다.
  u.readURLCatalog.mockResolvedValue({ ...catalog, profiles: [{ ...catalog.profiles[0], model: externalModel }] });
  vi.mocked(teamApi.apiFetch).mockResolvedValue({} as never);
  const consented = { ...draft.input, external_test_accounts: true as const };
  saveHandle({ ...handle, input: consented, startKey: "start-1", startRevision: handle.revision });
  u.readURLStatus.mockResolvedValue({ ...running, input: consented });
  mount("new");
  const sum = await screen.findByRole("complementary", { name: "점검 요약" });
  const login = () => within(sum).getByText("로그인").nextElementSibling;
  await waitFor(() => expect(login()).toHaveTextContent("시험 계정 로그인"));
  expect(screen.getByRole("status", { name: "로그인 상태" })).toHaveTextContent(LOGIN_WITH_ACCOUNTS);
  expect(login()).not.toHaveTextContent("로그인 없이 진행");
});

it("로컬 모델 회차도 대상에 시험 계정이 있고 '로그인해서'를 고르면 '시험 계정 로그인'으로 안내한다 (리뷰 윤재상)", async () => {
  // 로컬 모델(external_transfer 없음)은 외부 전송 동의 없이도 시험 계정을 결속한다(서버 runBindsAccounts). 조회해서 있으면 로그인으로 안내한다.
  vi.mocked(teamApi.apiFetch).mockImplementation(async (path) => {
    const p = String(path);
    if (p.includes("targets/resolve"))
      return { target: { id: "target-1", origin: "https://target.example", state: "approved" } } as never;
    if (p.endsWith("/accounts")) return { accounts: [{ label: "tester", credential_configured: true }] } as never;
    return { configured: true } as never;
  });
  mount("new");
  fireEvent.change(await screen.findByLabelText(/^사이트 주소$/), {
    target: { value: "https://target.example/app" },
  });
  fireEvent.blur(screen.getByLabelText(/^사이트 주소$/));
  // 처음엔 늘 '로그인 없이'(사용자 12/15)
  fireEvent.click(screen.getByRole("radio", { name: "로그인해서 점검" }));
  const sum = screen.getByRole("complementary", { name: "점검 요약" });
  await waitFor(() => expect(within(sum).getByText("로그인").nextElementSibling).toHaveTextContent("시험 계정 로그인"));
  // 로컬은 외부 전송 동의 칸을 만들지 않는다(동의 없이 결속)
  expect(screen.queryByRole("button", { name: "동의 남기기" })).toBeNull();
});

it("보고서 재조회가 실패하면 이전 성공 자료로 이번 오류를 숨기지 않는다", async () => {
  useUrl.setState({ cap: { kind: "v2", catalog }, handle, job: completed, selectedID: completed.id, verified: true });
  a.fetchRemediation.mockResolvedValue({ task_id: 42, entries: [candidate(1)] });
  const frame = (route: View) => (
    <ShellContext.Provider value={shellValue({ route })}>
      <ReportByMode />
    </ShellContext.Provider>
  );
  const view = render(frame("report"));
  await waitFor(() => expect(screen.getByRole("region", { name: "회차 요약" })).toBeInTheDocument());
  view.rerender(frame("live"));
  a.fetchRemediation.mockRejectedValue(new ApiError(503, "unavailable"));
  view.rerender(frame("report"));
  expect(await screen.findByRole("alert")).toHaveTextContent("보고서 조회 실패 (HTTP 503)");
  expect(screen.queryByRole("region", { name: "회차 요약" })).toBeNull();
  expect(screen.queryByRole("button", { name: /다른 계정 책 조회 1/ })).toBeNull();
});

it("대시보드 보고서 재조회 오류도 이전 성공의 발견 목록으로 가리지 않는다", async () => {
  useUrl.setState({ cap: { kind: "v2", catalog }, handle, job: completed, selectedID: completed.id, verified: true });
  a.fetchRemediation.mockResolvedValue({ task_id: 42, entries: [candidate(1)] });
  const frame = (route: View) => (
    <ShellContext.Provider value={shellValue({ route })}>
      <DashboardByMode />
    </ShellContext.Provider>
  );
  const view = render(frame("dashboard"));
  await screen.findByRole("button", { name: /다른 계정 책 조회 1/ });
  view.rerender(frame("live"));
  a.fetchRemediation.mockRejectedValue(new ApiError(503, "unavailable"));
  view.rerender(frame("dashboard"));
  expect(await screen.findByRole("alert")).toHaveTextContent("보고서 조회 실패 (HTTP 503)");
  expect(screen.queryByRole("button", { name: /다른 계정 책 조회 1/ })).toBeNull();
});

describe("보고서 조회 실패는 0건이 아니다 — '불러오지 못함'(#1097 리뷰 P2)", () => {
  it("보고서 [취약점 목록] 탭: 실패면 숫자 대신 '불러오지 못함', 다시 읽어 성공하면 숫자", async () => {
    useUrl.setState({ cap: { kind: "v2", catalog }, handle, job: completed, selectedID: completed.id, verified: true });
    a.fetchRemediation.mockRejectedValue(new ApiError(503, "unavailable"));
    render(
      <ShellContext.Provider value={shellValue({ route: "report" })}>
        <ReportByMode />
      </ShellContext.Provider>,
    );
    expect(await screen.findByRole("alert")).toHaveTextContent("보고서 조회 실패 (HTTP 503)");
    const tab = screen.getByRole("tab", { name: /취약점 목록/ });
    expect(tab).toHaveTextContent("취약점 목록불러오지 못함");
    expect(tab).not.toHaveTextContent(/\d/);
    a.fetchRemediation.mockResolvedValue({ task_id: 42, entries: [candidate(1), candidate(2)] });
    fireEvent.click(screen.getByRole("button", { name: "보고서 다시 조회" }));
    await waitFor(() => expect(screen.getByRole("tab", { name: /취약점 목록/ })).toHaveTextContent("취약점 목록2"));
    expect(screen.getByRole("tab", { name: /취약점 목록/ })).not.toHaveTextContent("불러오지 못함");
  });

  it("보고서 [취약점 목록] 탭: 읽는 중에는 숫자를 두지 않는다(0 으로 보이지 않게)", async () => {
    useUrl.setState({ cap: { kind: "v2", catalog }, handle, job: completed, selectedID: completed.id, verified: true });
    let done: (v: { task_id: number; entries: ReturnType<typeof candidate>[] }) => void = () => undefined;
    a.fetchRemediation.mockReturnValue(
      new Promise((resolve) => {
        done = resolve;
      }),
    );
    render(
      <ShellContext.Provider value={shellValue({ route: "report" })}>
        <ReportByMode />
      </ShellContext.Provider>,
    );
    const tab = await screen.findByRole("tab", { name: /취약점 목록/ });
    expect(tab).toHaveTextContent(/^취약점 목록$/);
    await act(async () => {
      done({ task_id: 42, entries: [] });
    });
    await waitFor(() => expect(screen.getByRole("tab", { name: /취약점 목록/ })).toHaveTextContent("취약점 목록0"));
  });

  it("점검별 대시보드 발견 칸: 실패면 '결과가 저장되면 셉니다' 대신 '불러오지 못함', 다시 읽어 성공하면 숫자", async () => {
    useUrl.setState({ cap: { kind: "v2", catalog }, handle, job: completed, selectedID: completed.id, verified: true });
    a.fetchRemediation.mockRejectedValue(new ApiError(503, "unavailable"));
    render(
      <ShellContext.Provider value={shellValue({ route: "dashboard" })}>
        <DashboardByMode />
      </ShellContext.Provider>,
    );
    expect(await screen.findByRole("alert")).toHaveTextContent("보고서 조회 실패 (HTTP 503)");
    const strip = screen.getByRole("region", { name: "요약" });
    const cell = within(strip).getByText("발견 / 검토 대상").parentElement as HTMLElement;
    expect(cell).toHaveTextContent("불러오지 못함");
    expect(cell).not.toHaveTextContent("결과가 저장되면 셉니다");
    expect(cell).not.toHaveTextContent(/\d/);
    const check = within(strip).getByText("결과 확인").parentElement as HTMLElement;
    expect(check).toHaveTextContent("불러오지 못함");
    // 분포 원도 '결과 저장 전'이 아니라 '불러오지 못함'
    const rings = screen.getByRole("region", { name: "분포" });
    expect(within(rings).getAllByLabelText("불러오지 못함").length).toBeGreaterThanOrEqual(2);
    expect(within(rings).queryByLabelText("결과 저장 전")).toBeNull();
    a.fetchRemediation.mockResolvedValue({ task_id: 42, entries: [candidate(1), candidate(2)] });
    fireEvent.click(screen.getByRole("button", { name: "보고서 다시 조회" }));
    await waitFor(() => expect(cell).toHaveTextContent("발견 / 검토 대상2"));
    expect(cell).not.toHaveTextContent("불러오지 못함");
  });
});

it("'사이트 주소' 줄 오른쪽 끝 [URL 인증]은 권한 확인 줄에 체크해야 켜지고 누르면 바로 등록한다. 미인증 줄은 주소 밑, 인증 딱지는 '사이트 주소' 이름 옆 (사용자 12/15)", async () => {
  const approvedTarget = {
    id: `target-${"b".repeat(32)}`,
    origin: "https://target.example",
    state: "approved",
    requests: 3,
    port: 443,
    path_prefixes: ["/"],
    methods: ["GET"],
    addresses: ["10.200.1.10"],
    tls_spki_sha256: "c".repeat(64),
    expires_at: "2099-01-01T00:00:00Z",
  };
  const pendingTarget = {
    id: `target-${"b".repeat(32)}`,
    origin: "https://target.example",
    state: "pending",
    requests: 3,
    port: 443,
    challenge_name: "_abc2lab-challenge.target.example",
    challenge_value: "synthetic-proof",
  };
  let resolveReply: unknown = {};
  vi.mocked(teamApi.apiFetch).mockImplementation(async (path, init) => {
    if (String(path).includes("targets/resolve")) return resolveReply as never;
    if (String(path) === "/api/product/targets" && init?.method === "POST") return { target: pendingTarget } as never;
    return { configured: true } as never;
  });
  // 설치의 회차당 요청 상한이 있어야 등록할 수 있다
  u.readURLCatalog.mockResolvedValue({ ...catalog, profiles: [{ ...catalog.profiles[0], workflow_request_limit: 3 }] });
  mount("new");
  const urlInput = await screen.findByLabelText(/^사이트 주소$/);
  const nameLabel = screen.getByText("사이트 주소", { selector: "label" });
  // [URL 인증]은 '사이트 주소' 줄 오른쪽 끝(칸 이름 밖이라 이름은 그대로, 주소 칸 옆도 섹션 제목 줄도 아니다, [대상 등록]은
  // 없다). 주소 전엔 꺼져 있고 까닭은 마우스 글로, 인증 줄은 아직 없다
  const auth = await screen.findByRole("button", { name: "URL 인증" });
  expect(nameLabel.parentElement).toContainElement(auth);
  expect(nameLabel).not.toContainElement(auth);
  expect(urlInput.parentElement).not.toContainElement(auth);
  expect(screen.getByRole("heading", { name: "대상" }).parentElement).not.toContainElement(auth);
  expect(auth).toBeDisabled();
  expect(auth).toHaveAttribute("title", "점검할 사이트 주소를 먼저 넣으세요");
  expect(document.getElementById("targetApproval")).toBeNull();
  expect(screen.queryByRole("button", { name: "대상 등록" })).toBeNull();
  fireEvent.change(urlInput, { target: { value: "https://target.example/app" } });
  fireEvent.blur(screen.getByLabelText(/^사이트 주소$/));
  const line = await screen.findByText("아직 인증되지 않은 대상입니다");
  // 줄이 저절로 나와도 커서는 주소 칸에서 체크 줄로 옮기지 않는다
  expect(authBox()).not.toHaveFocus();
  for (const name of ["대상 등록", "대상 등록하기", "접기"]) expect(screen.queryByRole("button", { name })).toBeNull();
  // 미인증이면 칸 이름 옆 딱지는 없다(줄과 [URL 인증]이 말한다)
  expect(screen.queryByText("인증됨")).toBeNull();
  expect(screen.queryByText("TXT 확인 대기")).toBeNull();
  // 점검 이름은 사이트 주소보다 위(사용자 11/25)
  const name = screen.getByLabelText(/점검 이름/);
  expect(name.compareDocumentPosition(urlInput) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  // 인증 줄은 상자 없이 주소 바로 밑, 권한 확인 줄은 오른쪽 패널 약관 동의 맨 위(사용자 12/15)
  const box = document.getElementById("targetApproval") as HTMLElement;
  expect(urlInput.compareDocumentPosition(box) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  expect(box).toContainElement(line);
  expect(box.querySelector(`.${s.verify}`)).toBeNull();
  expect(box).not.toContainElement(auth);
  expect(box).not.toContainElement(authBox());
  const terms = within(screen.getByRole("complementary", { name: "점검 요약" })).getByRole("group", {
    name: "약관 동의",
  });
  expect(within(terms).getAllByRole("checkbox")[0]).toBe(authBox());
  // 등록할 수 있는 대상이면 권한 확인 줄에 조회 승인 범위 (?) 메모가 붙는다. 부모는 칸의 상태 알림(onStatus 효과)을 받은 뒤에
  // 그리므로 줄이 나온 바로 그때가 아니라 기다려 본다(한 번 흔들렸다, 12/15)
  expect(await within(terms).findByRole("button", { name: "읽기 승인 설명 보기" })).toBeInTheDocument();
  expect(auth).toBeDisabled();
  expect(auth).toHaveAttribute("title", "오른쪽 약관 동의에 체크하세요");
  fireEvent.click(authBox());
  expect(auth).toBeEnabled();
  expect(auth).not.toHaveAttribute("title");
  await act(async () => {
    fireEvent.click(auth);
  });
  // 누르면 열 칸 없이 바로 등록한다 — 점검 근거는 권한 확인 줄 문장
  const posts = vi
    .mocked(teamApi.apiFetch)
    .mock.calls.filter(([path, init]) => String(path) === "/api/product/targets" && init?.method === "POST");
  expect(posts).toHaveLength(1);
  expect(JSON.parse(String(posts[0][1]?.body))).toEqual({
    url: "https://target.example/app",
    path_prefixes: ["/app"],
    methods: ["GET", "HEAD"],
    readonly_basis: TARGET_READONLY_STATEMENT,
    requests: 3,
    valid_hours: 4,
  });
  // 등록 뒤엔 [URL 인증] 대신 칸 이름 옆 'TXT 확인 대기', 주소 밑엔 TXT 레코드. 같은 대상이라 권한 확인은 그대로
  const waitTag = await screen.findByText("TXT 확인 대기");
  expect(nameLabel.parentElement).toContainElement(waitTag);
  expect(screen.queryByRole("button", { name: "URL 인증" })).toBeNull();
  expect(screen.getByRole("button", { name: "TXT 레코드 확인" })).toBeInTheDocument();
  // 주소 밑 TXT 대기 줄엔 TXT 레코드만, '회차당 요청 상한' 줄은 없다(사용자 12/15)
  expect(document.getElementById("targetChallengeName")).toHaveTextContent(pendingTarget.challenge_name);
  expect(document.getElementById("targetApproval")).not.toHaveTextContent("회차당 요청 상한");
  expect(authBox()).toBeChecked();
  cleanup();
  resolveReply = { target: approvedTarget };
  mount("new");
  fireEvent.change(await screen.findByLabelText(/^사이트 주소$/), {
    target: { value: "https://target.example/app" },
  });
  fireEvent.blur(screen.getByLabelText(/^사이트 주소$/));
  // '인증됨'은 주소 칸 오른쪽이 아니라 칸 이름 '사이트 주소' 옆(사용자 12/15). 칸 이름(label) 밖이라 이름은 그대로
  const tag = await screen.findByText("인증됨");
  const label = screen.getByText("사이트 주소", { selector: "label" });
  expect(tag.parentElement).toBe(label.parentElement);
  expect(label).not.toContainElement(tag);
  expect(screen.getByLabelText(/^사이트 주소$/).parentElement).not.toContainElement(tag);
  expect(screen.queryByText("아직 인증되지 않은 대상입니다")).toBeNull();
  expect(screen.queryByRole("button", { name: "URL 인증" })).toBeNull();
  expect(screen.getByRole("button", { name: "승인 철회" })).toBeInTheDocument();
  // [승인 철회] 줄은 주소 칸에서 살짝 띄운다(사용자 12/15)
  expect(document.getElementById("targetApproval")).toHaveClass(s["tgt-ok"] as string);
  // 승인된 대상의 권한 확인 줄은 (?) 메모 없이 한 문장(OFFen 처럼)
  expect(authBox()).toHaveAccessibleName(TARGET_READONLY_STATEMENT);
  expect(screen.queryByRole("button", { name: "읽기 승인 설명 보기" })).toBeNull();
  // 서버가 답하지 않으면(형 서버 꺼짐 / 503) 주소 밑 줄이 '인증 상태를 확인하지 못했습니다'와 [대상 승인 다시 조회]를
  // 같이 두고, [URL 인증]은 확인될 때까지 꺼짐. 권한 확인 줄은 시작에도 쓰여 그대로 체크할 수 있다
  cleanup();
  resolveReply = new ApiError(503, "mirror_offline_not_saved");
  vi.mocked(teamApi.apiFetch).mockImplementation(async (path) => {
    if (String(path).includes("targets/resolve")) throw resolveReply;
    return { configured: true } as never;
  });
  mount("new");
  fireEvent.change(await screen.findByLabelText(/^사이트 주소$/), {
    target: { value: "https://target.example/app" },
  });
  fireEvent.blur(screen.getByLabelText(/^사이트 주소$/));
  const failed = await screen.findByText("인증 상태를 확인하지 못했습니다");
  expect(screen.queryByText("대상 승인을 확인하지 못했습니다.")).toBeNull();
  expect(screen.queryByText(/대상 목록을 다시 조회/)).toBeNull();
  expect(screen.getByRole("button", { name: "대상 승인 다시 조회" }).parentElement).toBe(failed.parentElement);
  fireEvent.click(authBox());
  expect(authBox()).toBeChecked();
  expect(screen.getByRole("button", { name: "URL 인증" })).toBeDisabled();
});

describe("새 점검의 E③ 확정 단계 안내 · 대상 리셋 확인", () => {
  const ZERO = "0001-01-01T00:00:00Z";
  // 대상 칸이 받는 서버 승인 대상 모양(TargetApprovalPanel targetReply): id 형식 · 승인 칸 · TLS 고정값
  const TARGET_ID = `target-${"a".repeat(32)}`;
  const declaration = (roles = true) => ({
    version: "e3-product-declaration/v1",
    target_ref: TARGET_ID,
    target_approval_revision: "3",
    declared_by: "operator-1",
    declared_at: "2026-11-18T00:00:00.000000Z",
    identity: { path: "/api/me", subject_id_path: "id" },
    types: [
      {
        type: "note",
        sharing: "owner_only",
        owner_only_fields: ["body"],
        create: {
          path: "/api/notes",
          method: "POST",
          body_kind: "json",
          body_template: '{"title":"t"}',
          marker_field: "body",
          id_path: "id",
        },
        read: { path_template: "/api/notes/{id}", data_path: "." },
      },
    ],
    ...(roles
      ? { owner_account_label: "tester-a", cross_account_label: "tester-b", accounts_same_privilege: true }
      : {}),
  });
  /** accounts: 대상 계정 응답(없으면 계정 없음) · "fail" 조회 실패 · "pending" 끝나지 않음. decl 이 "pending" 이면 선언 조회가 끝나지 않음 */
  function serve(decl: unknown, reset: unknown, accounts?: unknown[] | "fail" | "pending") {
    vi.mocked(teamApi.apiFetch).mockImplementation(async (path) => {
      const p = String(path);
      if (p.endsWith(`/${TARGET_ID}/accounts`)) {
        if (accounts === "fail") throw new Error("fixed-account-unavailable");
        if (accounts === "pending") return new Promise(() => undefined) as never;
        return { accounts: accounts ?? [] } as never;
      }
      if (p.includes("targets/resolve"))
        return {
          target: {
            id: TARGET_ID,
            origin: new URL(new URL(p, "http://fixture.test").searchParams.get("url") ?? "https://target.example/")
              .origin,
            state: "approved",
            requests: 3,
            port: 443,
            path_prefixes: ["/"],
            methods: ["GET"],
            addresses: ["10.200.1.10"],
            tls_spki_sha256: "a".repeat(64),
            expires_at: "2099-01-01T00:00:00Z",
          },
        } as never;
      if (p.endsWith(`/${TARGET_ID}/declaration`))
        return (decl === "pending" ? new Promise(() => undefined) : decl) as never;
      if (p.endsWith(`/${TARGET_ID}/reset-confirmation`)) return reset as never;
      return { configured: true } as never;
    });
  }
  const resetRequired = {
    reset: {
      reset_required: true,
      last_writes_job: "job-7",
      last_writes_at: "2026-11-20T01:02:03Z",
      last_writes_objects: 1,
      last_writes_ref: "b".repeat(64),
      confirmed_at: ZERO,
      statement: "확정 단계가 남긴 시험 객체를 지웠습니다.",
    },
  };
  const noWrites = { reset: { reset_required: false, last_writes_at: ZERO, confirmed_at: ZERO, statement: "s" } };
  const active = (decl: ReturnType<typeof declaration>) => ({
    state: "active",
    target_revision: 3,
    declared_by: decl.declared_by,
    declared_at: decl.declared_at,
    declaration: decl,
  });

  const RESET_STATEMENT = resetRequired.reset.statement;
  const resetConfirmed = {
    reset: {
      ...resetRequired.reset,
      reset_required: false,
      confirmed_by: "operator-1",
      confirmed_at: "2026-11-20T02:00:00Z",
    },
  };
  /** 리셋 POST 는 확인됨을 돌려준다(GET 은 serve 대로 확인 필요) */
  function serveResetPost() {
    const base = vi.mocked(teamApi.apiFetch).getMockImplementation();
    vi.mocked(teamApi.apiFetch).mockImplementation(async (path, init) => {
      if (String(path).endsWith(`/${TARGET_ID}/reset-confirmation`) && init?.method === "POST")
        return resetConfirmed as never;
      return base?.(path, init) as never;
    });
  }
  const resetPosts = () =>
    vi
      .mocked(teamApi.apiFetch)
      .mock.calls.filter(([path, init]) => String(path).endsWith("/reset-confirmation") && init?.method === "POST");

  // 대상 칸 밑 '대상 리셋 확인 필요' 상자를 빼고 약관 동의의 한 칸으로 옮겼다(사용자 12/15)
  it("선언이 확정 단계를 켤 모양이면 시작 요약에 시험 객체 안내를, 리셋 확인 전이면 경고와 약관 동의 리셋 칸을 보인다", async () => {
    serve(active(declaration()), resetRequired);
    serveResetPost();
    saveHandle();
    mount("new");
    const summary = await screen.findByRole("complementary", { name: "점검 요약" });
    expect(await within(summary).findByText("확정 단계: 대상에 시험 객체를 만듭니다")).toBeInTheDocument();
    expect(summary).toHaveTextContent("소유자 전용 종류 1개 / 계정 tester-a가 만들고 tester-b가 읽어 봄");
    expect(await within(summary).findByText("대상 리셋 확인 전")).toBeInTheDocument();
    const terms = screen.getByRole("group", { name: "약관 동의" });
    const box = await within(terms).findByRole("checkbox", { name: RESET_STATEMENT });
    // 상자, 제목, 시험 객체 수, 긴 설명, [리셋 확인] 버튼은 없다
    expect(screen.queryByRole("region", { name: "대상 리셋 확인" })).toBeNull();
    expect(screen.queryByText("대상 리셋 확인 필요")).toBeNull();
    expect(screen.queryByText(/시험 객체 1개/)).toBeNull();
    expect(screen.queryByRole("button", { name: "리셋 확인" })).toBeNull();
    // 범위 확인 뒤엔 [승인 범위 확인]이 없으니 체크하면 바로 남긴다
    expect(resetPosts()).toHaveLength(0);
    await act(async () => fireEvent.click(box));
    await waitFor(() => expect(resetPosts()).toHaveLength(1));
    expect(JSON.parse(String(resetPosts()[0][1]?.body))).toEqual({
      statement_confirmed: true,
      writes_ref: resetRequired.reset.last_writes_ref,
    });
    await waitFor(() => expect(within(terms).queryByRole("checkbox", { name: RESET_STATEMENT })).toBeNull());
    expect(within(summary).queryByText("대상 리셋 확인 전")).toBeNull();
  });

  it("범위 확인 전엔 리셋 칸까지 체크해야 승인 범위 확인이 켜지고, 누르면 리셋 확인을 먼저 남긴 뒤 초안을 만든다", async () => {
    serve(active(declaration()), resetRequired);
    serveResetPost();
    mount("new");
    const target = await screen.findByLabelText(/^사이트 주소$/);
    fireEvent.change(target, { target: { value: "https://target.example/" } });
    fireEvent.blur(target);
    const terms = screen.getByRole("group", { name: "약관 동의" });
    const box = await within(terms).findByRole("checkbox", { name: RESET_STATEMENT });
    tickStartConfirm();
    const scope = screen.getAllByRole("button", { name: "승인 범위 확인" })[0];
    expect(scope).toBeDisabled();
    // 바닥 줄 '오른쪽 약관 동의 세 가지에 체크하세요'와 약관 동의 밑 '모두 체크해야 …'는 뺐다(사용자 12/15)
    expect(scope.parentElement).not.toHaveTextContent(/약관 동의/);
    expect(screen.queryByText(/모두 체크해야/)).toBeNull();
    fireEvent.click(box);
    await waitFor(() => expect(screen.getAllByRole("button", { name: "승인 범위 확인" })[0]).toBeEnabled());
    expect(resetPosts()).toHaveLength(0);
    fireEvent.click(screen.getAllByRole("button", { name: "승인 범위 확인" })[0]);
    await waitFor(() => expect(u.createURLDraft).toHaveBeenCalledTimes(1));
    expect(resetPosts()).toHaveLength(1);
    const resetAt = vi.mocked(teamApi.apiFetch).mock.invocationCallOrder[
      vi.mocked(teamApi.apiFetch).mock.calls.indexOf(resetPosts()[0])
    ];
    expect(resetAt).toBeLessThan(u.createURLDraft.mock.invocationCallOrder[0]);
  });

  it("리셋 확인을 못 남기면 초안을 만들지 않고 까닭을 약관 동의에 둔다", async () => {
    serve(active(declaration()), resetRequired);
    const base = vi.mocked(teamApi.apiFetch).getMockImplementation();
    vi.mocked(teamApi.apiFetch).mockImplementation(async (path, init) => {
      if (String(path).endsWith(`/${TARGET_ID}/reset-confirmation`) && init?.method === "POST")
        throw new ApiError(409, "reset_record_changed");
      return base?.(path, init) as never;
    });
    mount("new");
    const target = await screen.findByLabelText(/^사이트 주소$/);
    fireEvent.change(target, { target: { value: "https://target.example/" } });
    fireEvent.blur(target);
    const terms = screen.getByRole("group", { name: "약관 동의" });
    fireEvent.click(await within(terms).findByRole("checkbox", { name: RESET_STATEMENT }));
    tickStartConfirm();
    await waitFor(() => expect(screen.getAllByRole("button", { name: "승인 범위 확인" })[0]).toBeEnabled());
    fireEvent.click(screen.getAllByRole("button", { name: "승인 범위 확인" })[0]);
    expect(await within(terms).findByRole("alert")).toHaveTextContent("그사이 쓰기 기록이 바뀌었습니다");
    expect(u.createURLDraft).not.toHaveBeenCalled();
    await waitFor(() => expect(within(terms).getByRole("checkbox", { name: RESET_STATEMENT })).not.toBeChecked());
    expect(screen.getAllByRole("button", { name: "승인 범위 확인" })[0]).toBeDisabled();
  });

  it("역할이 없는 선언·쓰기 기록 없음이면 안내도 리셋 상자도 없다", async () => {
    serve(active(declaration(false)), noWrites);
    saveHandle();
    mount("new");
    const summary = await screen.findByRole("complementary", { name: "점검 요약" });
    await within(summary).findByText("승인된 사이트 및 경로에만 요청");
    await waitFor(() =>
      expect(
        vi
          .mocked(teamApi.apiFetch)
          .mock.calls.some(([path]) => String(path).endsWith(`/${TARGET_ID}/reset-confirmation`)),
      ).toBe(true),
    );
    expect(within(summary).queryByText("확정 단계: 대상에 시험 객체를 만듭니다")).toBeNull();
    expect(within(summary).queryByText("확정 단계 여부를 확인하지 못했습니다")).toBeNull();
    expect(screen.queryByRole("region", { name: "대상 리셋 확인" })).toBeNull();
  });

  // 시작 거절 경고는 서버 리셋 게이트(e3RunStartRefusal)와 같은 조건일 때만: 유효한 선언 + 지난 쓰기 + 리셋 확인 없음
  it("처음 점검하는 대상(쓰기 기록 없음)은 선언이 있어도 시작 거절 경고가 없다", async () => {
    serve(active(declaration()), noWrites);
    saveHandle();
    mount("new");
    const summary = await screen.findByRole("complementary", { name: "점검 요약" });
    expect(await within(summary).findByText("확정 단계: 대상에 시험 객체를 만듭니다")).toBeInTheDocument();
    expect(within(summary).queryByText("대상 리셋 확인 전")).toBeNull();
    expect(screen.queryByRole("region", { name: "대상 리셋 확인" })).toBeNull();
  });

  // 사용자 11/24: 수평만이라 시험 계정은 A(소유) · B(교차) 둘 — 이름을 적어 추가하는 상자 대신 두 줄 고정. 이름은 정책 선언의
  // 소유 · 교차 계정 이름. 아래 따로 있던 계정 목록은 뺐고 '이번 회차 로그인' 줄만. 정책 선언 상자는 선언만
  function serveQuick(initial: Array<Record<string, unknown>>) {
    serve(active(declaration()), noWrites, initial);
    const base = vi.mocked(teamApi.apiFetch).getMockImplementation();
    const calls: string[] = [];
    const sent: string[] = [];
    let rows = [...initial];
    vi.mocked(teamApi.apiFetch).mockImplementation(async (path, init) => {
      const p = String(path);
      const m = init?.method ?? "GET";
      if (p.includes(`/${TARGET_ID}/accounts`) && m !== "GET") {
        calls.push(`${m} ${p.split(`/${TARGET_ID}`)[1]}`);
        sent.push(String(init?.body ?? ""));
        const label = p.split("/accounts/")[1]?.split("/")[0];
        if (m === "POST" && p.endsWith("/accounts")) rows.push({ label: JSON.parse(String(init?.body)).label });
        if (p.endsWith("/verification-only")) {
          rows = rows.map((r) =>
            r.label === label
              ? {
                  ...r,
                  verification_only: true,
                  verification_only_stated_by: "ARTEX",
                  verification_only_stated_at: "2026-12-10T00:00:00Z",
                }
              : r,
          );
          return {
            account: {
              label,
              verification_only: true,
              verification_only_stated_by: "ARTEX",
              verification_only_stated_at: "2026-12-10T00:00:00Z",
            },
          } as never;
        }
        if (p.endsWith("/credential")) {
          rows = rows.map((r) => (r.label === label ? { ...r, credential_configured: true } : r));
          return { account: { label, credential_configured: true } } as never;
        }
        // 칸의 역할 진술(D2): 보낸 역할을 그대로 돌려준다
        if (p.endsWith("/role")) {
          const role = JSON.parse(String(init?.body)).role;
          rows = rows.map((r) => (r.label === label ? { ...r, role } : r));
          return { account: { label, credential_configured: true, role } } as never;
        }
        return {} as never;
      }
      if (p.endsWith(`/${TARGET_ID}/accounts`)) return { accounts: rows } as never;
      return (base as NonNullable<typeof base>)(path, init);
    });
    return { calls, sent };
  }

  // #914 인계: 자격은 저장됐는데 대상 로그인 방식이 없으면(login_method_missing) 시작 전에 알리고, '이번에는 익명으로 점검'을
  // 직접 골라야 넘어간다
  it("로그인 방식이 없으면 안내하고 '이번에는 익명으로 점검'을 골라야 시작할 수 있다", async () => {
    serveQuick([
      { label: "tester-a", credential_configured: true, login_method_missing: true },
      { label: "tester-b", credential_configured: true, login_method_missing: true },
    ]);
    saveHandle();
    mount("new");
    const note = await screen.findByRole("note", { name: "로그인 방식 없음" });
    expect(note).toHaveTextContent(
      "계정은 저장됐습니다. 이 대상의 로그인 방식이 설정되지 않아 인증 점검을 시작할 수 없습니다.",
    );
    // MFA · 지원 안 함 같은 짐작은 하지 않는다
    expect(note).not.toHaveTextContent(/MFA|지원하지 않/);
    // 안내는 되돌린 로그인 칸 안에 있고(사용자 11/24 저녁: 계정 분류 · 정책 선언 칸 대신 전 로그인 칸), 이번 회차는 로그인하지 않는다
    expect(screen.queryByRole("region", { name: "계정 분류" })).toBeNull();
    const summary = screen.getByRole("complementary", { name: "점검 요약" });
    expect(summary).not.toHaveTextContent("시험 계정 로그인");
    // 범위 확인 뒤(초안 있음)라 시작 칸에서 막는다
    expect(screen.getByText(/이번에는 익명으로 점검'을 고르면 시작할 수 있습니다/)).toBeInTheDocument();
    const anon = within(note).getByRole("checkbox", { name: "이번에는 익명으로 점검" });
    expect(anon).not.toBeChecked();
    fireEvent.click(anon);
    expect(anon).toBeChecked();
    expect(screen.queryByText(/이번에는 익명으로 점검'을 고르면 시작할 수 있습니다/)).toBeNull();
    expect(screen.queryByRole("status", { name: "로그인 상태" })).toBeNull();
    expect(within(summary).getByText("로그인").nextElementSibling).toHaveTextContent("로그인 없이");
  });

  it("예전 로그인 방식 없음 응답의 익명 회차는 시작 뒤에도 시험 계정 로그인으로 표시하지 않는다", async () => {
    serveQuick([{ label: "tester-a", credential_configured: true, login_method_missing: true }]);
    saveHandle();
    u.readURLStatus.mockResolvedValue(running);
    mount("new");
    const summary = await screen.findByRole("complementary", { name: "점검 요약" });
    await waitFor(() =>
      expect(within(summary).getByText("로그인").nextElementSibling).toHaveTextContent("로그인 없이"),
    );
    expect(screen.queryByRole("status", { name: "로그인 상태" })).toBeNull();
    expect(screen.queryByRole("note", { name: "로그인 방식 없음" })).toBeNull();
  });

  // 사용자 12/07: 새 점검 로그인 칸의 아이디 · 비밀번호는 시안 두 줄(A 관리자 · B 일반 — 저장되지 않고 역할도 시험 계정 화면과
  // 반대)이 아니라 시험 계정 화면과 같은 3줄(A · B 일반 회원, C 관리자 선택)로 실제 저장한다. 줄 모양은 시안 그대로
  it("로그인 칸 아이디 · 비밀번호는 A · B 일반 회원 · C 관리자 3줄이고, 저장하면 등록 → 자격 → 칸 역할 진술 뒤 '시험 계정 로그인'", async () => {
    const { calls, sent } = serveQuick([]);
    saveHandle();
    mount("new");
    const summary = await screen.findByRole("complementary", { name: "점검 요약" });
    // 초안 입력에 without_test_accounts 가 없으면 로그인해서다(잠김) — 시작 전에 저장한 계정은 시작할 때 결속된다
    const loginRadio = screen.getByRole("radio", { name: "로그인해서 점검" });
    expect(loginRadio).toBeChecked();
    expect(loginRadio).toBeDisabled();
    const box = screen.getByRole("region", { name: "시험 계정" });
    // 시안 줄 모양: 시험 계정 화면의 상자 제목 · 자격 지우기 없이 이름 · 역할 | 아이디 | 비밀번호 한 줄씩
    expect(within(box).queryByRole("heading")).toBeNull();
    expect(within(box).queryByRole("button", { name: "자격 지우기" })).toBeNull();
    const row = (k: string) => within(box).getByRole("group", { name: `계정 ${k}` });
    expect(row("A")).toHaveTextContent(/^계정 A일반 회원$/);
    expect(row("B")).toHaveTextContent(/^계정 B일반 회원$/);
    // 관리자 칸에 '선택' 글자는 없다(사용자 12/14)
    expect(row("C")).toHaveTextContent(/^계정 C관리자$/);
    // 별칭은 선언의 소유 · 교차 계정 이름(마우스 글)
    await waitFor(() => expect(within(row("A")).getByText("계정 A")).toHaveAttribute("title", "별칭 tester-a"));
    expect(within(row("B")).getByText("계정 B")).toHaveAttribute("title", "별칭 tester-b");
    const save = within(box).getByRole("button", { name: "저장" });
    await waitFor(() => expect(save).toBeEnabled());
    fireEvent.change(within(row("A")).getByLabelText("계정 A 아이디"), { target: { value: "member-user" } });
    fireEvent.change(within(row("A")).getByLabelText("계정 A 비밀번호"), {
      target: { value: "synthetic-pass-a-1234" },
    });
    fireEvent.change(within(row("C")).getByLabelText("계정 C 아이디"), { target: { value: "admin-user" } });
    fireEvent.change(within(row("C")).getByLabelText("계정 C 비밀번호"), {
      target: { value: "synthetic-pass-c-1234" },
    });
    fireEvent.click(save);
    expect(await within(box).findByText("저장함")).toBeInTheDocument();
    expect(calls).toEqual([
      "POST /accounts",
      "PUT /accounts/tester-a/credential",
      "POST /accounts",
      "PUT /accounts/tester-c/verification-only",
      "PUT /accounts/tester-c/credential",
      "PUT /accounts/tester-a/role",
      "PUT /accounts/tester-c/role",
    ]);
    expect(sent.slice(-2).map((b) => JSON.parse(b).role)).toEqual(["member", "admin"]);
    // 칸 값은 보내자마자 비운다. 저장한 줄에도 '저장됨' 글자나 비밀번호 칸 괄호 덧말은 없다(사용자 12/15)
    for (const el of within(box).getAllByLabelText(/^계정 [ABC] (아이디|비밀번호)$/)) expect(el).toHaveValue("");
    for (const k of ["A", "B", "C"]) {
      expect(row(k)).not.toHaveTextContent("저장됨");
      expect(within(row(k)).getByLabelText(`계정 ${k} 비밀번호`)).toHaveAttribute("placeholder", "비밀번호");
    }
    expect(within(box).getByRole("button", { name: "계정 C 검증 전용 해제" })).toBeInTheDocument();
    // 저장하면 대상의 시험 계정 유무를 다시 읽어 이번 회차가 시험 계정으로 로그인함을 바로 보인다(상태 줄 · 요약)
    await waitFor(() => expect(summary).toHaveTextContent("시험 계정 로그인"));
    expect(screen.getByRole("status", { name: "로그인 상태" })).toHaveTextContent(LOGIN_WITH_ACCOUNTS);
  });

  it("로그인 칸 줄의 계정이 다른 역할로 진술돼 있으면 그 줄 밑에 알린다", async () => {
    serveQuick([{ label: "tester-a", credential_configured: true, role: "admin" }]);
    saveHandle();
    mount("new");
    await screen.findByRole("complementary", { name: "점검 요약" });
    // 상자는 고르는 버튼 없이 늘 보이고(사용자 12/07), 대상 승인이 오면 다시 그려지므로 매번 새로 찾는다
    await waitFor(() =>
      expect(
        within(screen.getByRole("region", { name: "시험 계정" })).getByRole("group", { name: "계정 A" }),
      ).toHaveTextContent("저장된 역할이 이 자리와 다름"),
    );
  });

  it("로컬 모델 · 시험 계정 등록됨이면 점검 요약 로그인 칸이 '시험 계정 로그인'", async () => {
    serve(active(declaration()), noWrites, [{ label: "tester", credential_configured: true }]);
    saveHandle();
    mount("new");
    const summary = await screen.findByRole("complementary", { name: "점검 요약" });
    await waitFor(() => expect(summary).toHaveTextContent("시험 계정 로그인"));
  });
  // 약관 동의 칸은 이 점검을 막는 것만 받는다(사용자 12/15) — 선언이 없으면 확정 단계가 돌지 않아 리셋 칸도 없다
  it("선언이 없으면 지난 쓰기가 있어도 서버가 거절하지 않으므로 경고도 리셋 칸도 없다", async () => {
    serve({ state: "none", declaration: null }, resetRequired);
    saveHandle();
    mount("new");
    const summary = await screen.findByRole("complementary", { name: "점검 요약" });
    await waitFor(() =>
      expect(
        vi
          .mocked(teamApi.apiFetch)
          .mock.calls.some(([path]) => String(path).endsWith(`/${TARGET_ID}/reset-confirmation`)),
      ).toBe(true),
    );
    expect(screen.queryByRole("checkbox", { name: resetRequired.reset.statement })).toBeNull();
    expect(within(summary).queryByText("대상 리셋 확인 전")).toBeNull();
    expect(within(summary).queryByText("확정 단계 여부를 확인하지 못했습니다")).toBeNull();
  });

  it("역할이 없는 선언이라도 유효하면 서버가 거절하므로 리셋 확인 전 경고를 보인다", async () => {
    serve(active(declaration(false)), resetRequired);
    saveHandle();
    mount("new");
    const summary = await screen.findByRole("complementary", { name: "점검 요약" });
    expect(await within(summary).findByText("대상 리셋 확인 전")).toBeInTheDocument();
    expect(within(summary).queryByText("확정 단계: 대상에 시험 객체를 만듭니다")).toBeNull();
  });

  it("선언을 읽지 못하면 '확정 단계 없음'으로 숨기지 않고 모른다고 보인다", async () => {
    serve({ state: "broken" }, noWrites);
    saveHandle();
    mount("new");
    const summary = await screen.findByRole("complementary", { name: "점검 요약" });
    expect(await within(summary).findByText("확정 단계 여부를 확인하지 못했습니다")).toBeInTheDocument();
    expect(within(summary).queryByText("확정 단계: 대상에 시험 객체를 만듭니다")).toBeNull();
  });
});

describe("새 점검의 권한 확인 한 줄 (OFFen 처럼 한 문장, 사용자 12/15)", () => {
  const flowLimits = {
    format: "abc2lab.workbench-flow/v1" as const,
    max_pages: 10,
    max_endpoints: 20,
    max_response_bytes: 1000,
    allow_reversible_writes: false,
  };
  // 두 진술을 보내던 옛 점검 / CLI 의 입력(서버는 받는다)
  const recordedInput = { ...draft.input, exclusions_reviewed: true, backup_confirmed: true } as const;
  const send = () => screen.getAllByRole("button", { name: "승인 범위 확인" })[0];
  /** 탐색 흐름이 있는 프로필로 주소까지 넣는다(1쪽 점검 설정에 제외 경로 칸이 보인다, 사용자 11/24). */
  async function page2() {
    u.readURLCatalog.mockResolvedValue({ ...catalog, profiles: [{ ...catalog.profiles[0], workflow: flowLimits }] });
    mount("new");
    const target = await screen.findByLabelText(/^사이트 주소$/);
    fireEvent.change(target, { target: { value: "https://target.example/" } });
    return target;
  }
  /** [승인 범위 확인]이 켜졌는지 */
  const sendEnabled = () => !(send() as HTMLButtonElement).disabled;

  it("약관 동의엔 권한 확인 한 줄만 있고 제외 경로 / 백업 체크 줄은 없다. 제외 경로 칸은 비어 있다", async () => {
    await page2();
    const terms = screen.getByRole("group", { name: "약관 동의" });
    expect(within(terms).getAllByRole("checkbox")).toEqual([authBox()]);
    expect(authBox()).not.toBeChecked();
    expect(screen.queryByText(/위험한 주소는 제외 경로에/)).toBeNull();
    expect(screen.queryByText(/복사본이거나 백업이/)).toBeNull();
    // 안내 상자(예시 / 'GET 요청은 따로 막지 않습니다')도 없다(사용자 11/24, 팀 공유)
    expect(screen.queryByText(/로그아웃, 삭제 링크, 구독 해지/)).toBeNull();
    expect(screen.queryByText(/GET 요청은 따로 막지 않습니다/)).toBeNull();
    expect(screen.getByLabelText(/^제외 경로$/)).toHaveValue("");
  });

  it("위험한 주소 설명은 제외 경로 칸 이름 옆 (?) 메모로 옮겼고, 칸 이름은 '제외 경로' 그대로다", async () => {
    await page2();
    const label = screen.getByText("제외 경로", { selector: "label" });
    const tip = within(label.parentElement as HTMLElement).getByRole("button", { name: "위험한 주소 설명 보기" });
    expect(label).not.toContainElement(tip);
    expect(screen.getByLabelText("제외 경로")).toHaveAttribute("id", "nExcl");
    const note = document.getElementById(tip.getAttribute("aria-controls") ?? "") as HTMLElement;
    expect(label.parentElement).toContainElement(note);
    expect(tip).toHaveAttribute("aria-expanded", "false");
    expect(note).not.toBeVisible();
    fireEvent.click(tip);
    expect(tip).toHaveAttribute("aria-expanded", "true");
    expect(note).toBeVisible();
    expect(note).toHaveTextContent("GET / HEAD 와 query 도 상태를 바꿀 수 있고, 서버는 그 무해성을 검증하지 않습니다");
    expect(note).toHaveTextContent("/delete?id=3");
    // 제외 경로는 경로 단위: query 없이 넣으면 된다는 안내. 체크 줄이 없어 '그대로 체크하세요'는 뺐다
    expect(note).toHaveTextContent("/delete처럼 경로만 넣으면 query 와 상관없이 빠집니다");
    expect(note).not.toHaveTextContent("체크하세요");
    // Esc 로 메모만 닫힌다: 바깥(상세 서랍을 닫는 전역 Esc)으로 퍼지지 않고, 포커스는 (?) 버튼으로
    const outer = vi.fn();
    document.addEventListener("keydown", outer);
    tip.focus();
    fireEvent.keyDown(tip, { key: "Escape" });
    document.removeEventListener("keydown", outer);
    expect(note).not.toBeVisible();
    expect(outer).not.toHaveBeenCalled();
    expect(tip).toHaveFocus();
    // 바깥 클릭으로도 닫힌다
    fireEvent.click(tip);
    fireEvent.mouseDown(document.body);
    expect(note).not.toBeVisible();
  });

  it("권한 확인 한 줄이 있어야 초안을 만들고, 입력엔 시작 확인 두 진술을 싣지 않는다(운영자가 하지 않은 진술이라)", async () => {
    await page2();
    expect(sendEnabled()).toBe(false);
    fireEvent.click(authBox());
    expect(sendEnabled()).toBe(true);
    // 풀면 다시 꺼진다
    fireEvent.click(authBox());
    expect(sendEnabled()).toBe(false);
    fireEvent.click(authBox());
    await act(async () => {
      fireEvent.click(send());
    });
    expect(u.createURLDraft).toHaveBeenCalledTimes(1);
    expect(u.createURLDraft.mock.calls[0][0]).toEqual({
      target_url: "https://target.example/",
      profile_id: "profile-1",
      workflow_mode: "user_approval_v1",
      without_test_accounts: true,
    });
  });

  it("대상(origin)을 바꾸면 앞서 한 확인이 풀리고, 같은 대상의 경로 / 제외 경로 / 진단 모드를 고치면 그대로다", async () => {
    const target = await page2();
    tickStartConfirm();
    expect(sendEnabled()).toBe(true);
    fireEvent.change(screen.getByLabelText(/^제외 경로$/), { target: { value: "/logout" } });
    fireEvent.click(screen.getByRole("radio", { name: /^AI 자동 승인/ }));
    fireEvent.change(target, { target: { value: "https://target.example/shop" } });
    expect(authBox()).toBeChecked();
    expect(sendEnabled()).toBe(true);
    // 다른 대상으로 갔다가 같은 주소로 돌아와도 이전 확인은 살아나지 않는다
    fireEvent.change(target, { target: { value: "https://second.example/" } });
    expect(authBox()).not.toBeChecked();
    fireEvent.change(target, { target: { value: "https://target.example/" } });
    expect(authBox()).not.toBeChecked();
    expect(sendEnabled()).toBe(false);
    expect(u.createURLDraft).not.toHaveBeenCalled();
  });

  it("이번에 체크하지 않은 초안(다시 열었거나 CLI)은 권한 확인 줄을 체크된 것처럼 보이지 않고 그리지 않는다", async () => {
    saveHandle({ ...handle, input: recordedInput });
    u.readURLStatus.mockResolvedValue({ ...ready, input: recordedInput });
    mount("new");
    await screen.findByText("https://target.example / / / GET");
    expect(queryAuthBox()).toBeNull();
    // 두 진술이 기록된 옛 초안이어도 그 체크 줄은 다시 그리지 않는다
    expect(screen.queryByText(/위험한 주소는 제외 경로에/)).toBeNull();
    expect(screen.queryByText(/기록된 확인입니다/)).toBeNull();
  });

  it("점검 정보에는 기록된 진술만 '시작 전 확인' 줄로 보인다(두 진술을 보내던 옛 점검 / CLI)", () => {
    const view = render(<UrlFacts job={{ ...running, input: recordedInput }} />);
    expect(screen.getByText("시작 전 확인").nextElementSibling).toHaveTextContent(
      "제외 경로 검토함 / 복사본/백업 있음",
    );
    view.rerender(<UrlFacts job={{ ...running, input: { ...draft.input, backup_confirmed: true } }} />);
    expect(screen.getByText("시작 전 확인").nextElementSibling).toHaveTextContent(/^복사본\/백업 있음$/);
    view.rerender(<UrlFacts job={running} />);
    expect(screen.queryByText("시작 전 확인")).toBeNull();
  });
});

describe("앞 설치 때 열린 탭의 저장 핸들(11/24 화면 VAmPI 발견 5)", () => {
  // 소유 문맥은 사용자 이름의 해시라 재설치 · DB 초기화 뒤에도 같다 — 앞 설치 때 저장한 핸들이 그대로 통과하고 서버는 404 다
  it("저장 핸들이 404 면 이어 보기를 풀고 안내한다 — 결과 불명으로 멈추지 않고 새 점검 · 범위 확인을 막지 않는다", async () => {
    saveHandle();
    u.readURLStatus.mockRejectedValue(new ApiError(404, "not_found"));
    mount("new");
    expect(await screen.findByText(STALE_BINDING_TEXT)).toBeInTheDocument();
    const st = useUrl.getState();
    expect(st.handle).toBeNull();
    expect(st.uncertain).toBe(false);
    expect(url.readURLHandle(owner)).toBeNull();
    const gates = urlGates(st);
    expect(gates.inputLocked).toBe(false);
    expect(gates.canValidate).toBe(true);
    // 다시 보내지 않는다(GET 만)
    expect(u.createURLDraft).not.toHaveBeenCalled();
    expect(u.commandURLDiagnosis).not.toHaveBeenCalled();
    // 풀린 뒤 새 초안을 만들 수 있다
    u.readURLStatus.mockResolvedValue(ready);
    await act(async () => {
      await runUrlAction("validate", draft.input);
    });
    expect(u.createURLDraft).toHaveBeenCalledTimes(1);
  });

  it("조회 선택만 404 면 선택만 풀고, 이 브라우저가 만든 다른 점검의 핸들은 남긴다", async () => {
    saveHandle();
    url.storeURLHandle({
      kind: "recovered",
      ownerContext: owner,
      input: handle.input,
      id: "prep-gone",
      revision: 1,
      sourceDigest: "d".repeat(64),
      bindingLocked: true,
    });
    u.readURLStatus.mockRejectedValue(new ApiError(404, "not_found"));
    mount("new");
    expect(await screen.findByText(STALE_BINDING_TEXT)).toBeInTheDocument();
    expect(u.readURLStatus).toHaveBeenCalledWith("prep-gone", owner, expect.any(AbortSignal));
    expect(url.readURLSelection(owner)).toBeNull();
    expect(url.readURLHandle(owner)).toMatchObject({ id: handle.id, creationKey: handle.creationKey });
    expect(useUrl.getState().uncertain).toBe(false);
  });

  it("404 가 아닌 실패(503 · 연결)는 지금처럼 결과 불명으로 두고 핸들을 지우지 않는다", async () => {
    saveHandle();
    u.readURLStatus.mockRejectedValue(new ApiError(503, "preparation_service_unavailable"));
    mount("new");
    await waitFor(() => expect(useUrl.getState().busy).toBe(false));
    expect(screen.queryByText(STALE_BINDING_TEXT)).toBeNull();
    expect(useUrl.getState().uncertain).toBe(true);
    expect(url.readURLHandle(owner)).not.toBeNull();
  });
});

describe("흐름 일시정지 → 점검 진행 '일시정지됨'(11/24 화면 VAmPI 발견 10)", () => {
  const autoJob = { ...running, input: { ...running.input, workflow_mode: "ai_auto_v1" as const } };
  const flowLimits = {
    format: "abc2lab.workbench-flow/v1" as const,
    max_pages: 10,
    max_endpoints: 64,
    max_response_bytes: 4096,
    allow_reversible_writes: false,
  };
  function serveFlow(state: { paused: boolean; revision: number; fail?: boolean; stage?: string }) {
    const prev = vi.mocked(teamApi.apiFetch).getMockImplementation();
    vi.mocked(teamApi.apiFetch).mockImplementation(async (path, ...rest) => {
      if (String(path) === `/api/product/workflows/${autoJob.id}`) {
        if (state.fail) throw new ApiError(503, "workflow_unavailable");
        return {
          workflow: {
            format: "abc2lab.workbench-flow/v1",
            job_id: autoJob.id,
            task_id: autoJob.task_id,
            run_ref: `run-${autoJob.id}`,
            source_digest: autoJob.source_digest,
            revision: state.revision,
            mode: "ai_auto_v1",
            stage: state.stage ?? "diagnosing",
            paused: state.paused,
            initial_completed: true,
            reversible_writes: false,
            deep_runs: 1,
            deep_closed: 0,
            limits: flowLimits,
            counts: { found: 3, visited: 3, queued: 0, sent: 3, attempted: 3, unknown: 0, blocked: 0 },
            endpoints: [],
            events: [],
            commands: [],
            updated_at: "2026-11-24T06:25:50Z",
          },
        } as never;
      }
      if (prev) return prev(path, ...rest);
      throw new ApiError(404, "not found");
    });
  }

  it("러너 · 다른 탭이 흐름을 일시정지해도 2초 조회로 '일시정지됨'이 뜨고, 재개하면 '진행 중'으로 돌아간다", async () => {
    saveHandle({ ...handle, input: autoJob.input });
    u.readURLStatus.mockResolvedValue(autoJob);
    const flow = { paused: false, revision: 125 };
    serveFlow(flow);
    mount("live");
    expect(await screen.findByText("진행 중", { selector: "h1 + span" })).toBeInTheDocument();
    flow.paused = true;
    flow.revision = 126;
    expect(await screen.findByText("일시정지됨", { selector: "h1 + span" }, { timeout: 5000 })).toBeInTheDocument();
    flow.paused = false;
    flow.revision = 128;
    expect(await screen.findByText("진행 중", { selector: "h1 + span" }, { timeout: 5000 })).toBeInTheDocument();
  }, 15000);

  it("탐색 흐름이 있는 점검(AI 자동)도 작업이 생긴 뒤 점검 중이면 에이전트 활동 칸이 나온다(사용자 12/01 — 11/17 엔 흐름 없는 점검에만 뒀다)", async () => {
    saveHandle({ ...handle, input: autoJob.input });
    u.readURLStatus.mockResolvedValue(autoJob);
    serveFlow({ paused: false, revision: 125 });
    mount("live");
    expect(await screen.findByRole("region", { name: "에이전트 활동" })).toBeInTheDocument();
  });

  it("탐색 중(점검 상태 preparing)에 일시정지해도 '일시정지됨'이 뜬다 — 일시정지 버튼이 있는 단계와 같게", async () => {
    const prepJob = { ...autoJob, state: "preparing" as const };
    saveHandle({ ...handle, input: prepJob.input });
    u.readURLStatus.mockResolvedValue(prepJob);
    serveFlow({ paused: true, revision: 40, stage: "crawling" });
    mount("live");
    expect(await screen.findByText("일시정지됨", { selector: "h1 + span" }, { timeout: 5000 })).toBeInTheDocument();
  }, 15000);

  it("흐름 상태를 다시 읽지 못하면 마지막 스냅숏으로 '진행 중'을 단정하지 않고 '일시정지 여부 확인 중'", async () => {
    saveHandle({ ...handle, input: autoJob.input });
    u.readURLStatus.mockResolvedValue(autoJob);
    const flow: { paused: boolean; revision: number; fail?: boolean } = { paused: false, revision: 125 };
    serveFlow(flow);
    mount("live");
    expect(await screen.findByText("진행 중", { selector: "h1 + span" })).toBeInTheDocument();
    flow.fail = true;
    expect(
      await screen.findByText("일시정지 여부 확인 중", { selector: "h1 + span" }, { timeout: 5000 }),
    ).toBeInTheDocument();
    // 다시 읽히면 서버 값대로
    flow.fail = false;
    flow.paused = true;
    flow.revision = 126;
    expect(await screen.findByText("일시정지됨", { selector: "h1 + span" }, { timeout: 5000 })).toBeInTheDocument();
  }, 20000);
});

describe("flowPauseOf — 흐름 일시정지 상태", () => {
  it("확인된 스냅숏만 paused/running, 못 읽었거나 결과 불명이면 unknown, 흐름 없는 점검은 none", () => {
    expect(flowPauseOf(true, { paused: true }, true, false)).toBe("paused");
    expect(flowPauseOf(true, { paused: false }, true, false)).toBe("running");
    expect(flowPauseOf(true, { paused: false }, false, false)).toBe("unknown");
    expect(flowPauseOf(true, { paused: true }, true, true)).toBe("unknown");
    expect(flowPauseOf(true, null, false, false)).toBe("none");
    expect(flowPauseOf(false, { paused: true }, true, false)).toBe("none");
  });
});

describe("진행 화면 계정 경고(최민준 요청 11/25 — #936 account_auth · #914 login_method_missing)", () => {
  const now = new Date().toISOString();
  const withAuth = (auth: url.URLAccountAuth | undefined, at?: Record<string, string>) => ({
    ...running,
    ...(auth
      ? {
          account_auth: auth,
          account_auth_updated_at: at ?? Object.fromEntries(Object.keys(auth).map((k) => [k, now])),
        }
      : {}),
  });
  const origin = new URL(running.input.target_url).origin;
  function serveAccounts(loginMissing: boolean) {
    vi.mocked(teamApi.apiFetch).mockImplementation(async (path) => {
      const p = String(path);
      if (p.startsWith("/api/product/targets/resolve"))
        return { target: { id: "t1", origin, state: "approved" } } as never;
      if (p === "/api/product/targets/t1/accounts")
        return {
          accounts: [
            {
              label: "rh_tester_a",
              credential_configured: true,
              ...(loginMissing ? { login_method_missing: true } : {}),
            },
          ],
        } as never;
      throw new ApiError(404, "not found");
    });
  }

  it("모두 authenticated → 경고 없음", async () => {
    saveHandle();
    serveAccounts(false);
    u.readURLStatus.mockResolvedValue(withAuth({ rh_tester_a: "authenticated", rh_tester_b: "authenticated" }));
    mount("live");
    expect(await screen.findByText("진행 중", { selector: "h1 + span" })).toBeInTheDocument();
    expect(screen.queryByTestId("account-auth-warning")).toBeNull();
    expect(screen.queryByTestId("login-method-warning")).toBeNull();
  });

  it("한 계정 session_not_found → 그 계정만 경고(라벨 · 한국어 결과 · 바뀐 시각) + 결과 한 줄, 값은 없음", async () => {
    saveHandle();
    serveAccounts(false);
    u.readURLStatus.mockResolvedValue(withAuth({ rh_tester_a: "authenticated", rh_tester_b: "session_not_found" }));
    mount("live");
    const box = await screen.findByTestId("account-auth-warning");
    const rows = within(box).getAllByRole("listitem");
    expect(rows).toHaveLength(1);
    expect(rows[0].textContent).toMatch(/^B\(rh_tester_b\) — 세션을 받지 못함 \(\d{2}:\d{2}\)$/);
    expect(box).toHaveTextContent("해당 계정으로는 요청하지 못하고, 계정 간 비교와 확정 단계가 빠질 수 있습니다");
    expect(box).not.toHaveTextContent("test_accounts_unavailable");
    expect(box).not.toHaveTextContent("익명으로 나갑니다");
    expect(box).not.toHaveTextContent("rh_tester_a");
  });

  it("login_method_missing: true → 로그인 방식 경고 + 계정 분류(그 대상 미리 고름)로 가는 버튼", async () => {
    saveHandle();
    serveAccounts(true);
    u.readURLStatus.mockResolvedValue(running);
    const { goTo } = mount("live");
    const box = await screen.findByTestId("login-method-warning");
    expect(box).toHaveTextContent("로그인 방식이 없어 시험 계정으로 로그인하지 않고 점검합니다");
    fireEvent.click(within(box).getByRole("button", { name: "로그인 방식 등록" }));
    expect(goTo).toHaveBeenCalledWith("classify");
    expect(useWb.getState().focusTarget?.id).toBe("t1");
  });

  it("이미 로그인을 시도한 점검(account_auth 있음)은 로그인 방식 경고를 띄우지 않는다(#941 최민준 P3)", async () => {
    saveHandle();
    serveAccounts(true);
    u.readURLStatus.mockResolvedValue(withAuth({ rh_tester_a: "authenticated", rh_tester_b: "not_sent" }));
    mount("live");
    expect(await screen.findByTestId("account-auth-warning")).toBeInTheDocument();
    expect(screen.queryByTestId("login-method-warning")).toBeNull();
    expect(
      vi.mocked(teamApi.apiFetch).mock.calls.some(([p]) => String(p).startsWith("/api/product/targets/resolve")),
    ).toBe(false);
  });

  it("account_auth 칸 없음 → 아무것도 안 띄움", async () => {
    saveHandle();
    serveAccounts(false);
    u.readURLStatus.mockResolvedValue(running);
    mount("live");
    expect(await screen.findByText("진행 중", { selector: "h1 + span" })).toBeInTheDocument();
    expect(screen.queryByTestId("account-auth-warning")).toBeNull();
  });

  it("다시 로그인으로 값이 바뀌면 갱신된다(경고 생김 → 다른 결과 → 사라짐)", async () => {
    saveHandle();
    serveAccounts(false);
    u.readURLStatus.mockResolvedValue(withAuth({ rh_tester_a: "authenticated", rh_tester_b: "authenticated" }));
    mount("live");
    expect(await screen.findByText("진행 중", { selector: "h1 + span" })).toBeInTheDocument();
    expect(screen.queryByTestId("account-auth-warning")).toBeNull();
    u.readURLStatus.mockResolvedValue({
      ...withAuth({ rh_tester_a: "authenticated", rh_tester_b: "login_failed" }),
      revision: running.revision + 1,
    });
    const box = await screen.findByTestId("account-auth-warning", {}, { timeout: 5000 });
    expect(box).toHaveTextContent("B(rh_tester_b) — 로그인 거절");
    expect(box).not.toHaveTextContent("로그인 실패");
    u.readURLStatus.mockResolvedValue({
      ...withAuth({ rh_tester_a: "authenticated", rh_tester_b: "authenticated" }),
      revision: running.revision + 2,
    });
    await waitFor(() => expect(screen.queryByTestId("account-auth-warning")).toBeNull(), { timeout: 5000 });
  }, 15000);
});
