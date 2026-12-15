import "@testing-library/jest-dom/vitest";

import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { readdirSync, readFileSync } from "node:fs";
import { resolve } from "node:path";

vi.mock("@/lib/diagnosis/api", async (original) => ({
  ...(await original<typeof import("@/lib/diagnosis/api")>()),
  apiFetch: vi.fn(),
}));

// 정책 확인 API(후보 종류)는 따로 둔다: 기본은 접근통제 후보가 아니라 모델 선택 검증이다
vi.mock("../live/accessPolicy", async (original) => ({
  ...(await original<typeof import("../live/accessPolicy")>()),
  getCandidateAccessPolicy: vi.fn(),
}));

import { ApiError, apiFetch } from "@/lib/diagnosis/api";

import { getCandidateAccessPolicy } from "../live/accessPolicy";
import {
  ACCESS_ORACLE_REASON_CODES,
  ACCESS_PRODUCT_REASON_CODES,
  accessClassText,
  accessDirectionShown,
  ERROR_TEXT,
  errorText,
  LEARNED_LOGIN_REASON_TEXT,
  parseVerificationPage,
  REASON_TEXT,
  readVerifications,
  VERDICT_TEXT,
} from "../live/candidateVerification";
import { isKnownVerdictReason } from "../live/verdictReasons";
import { SelectedVerificationCard } from "../views/live/candidateVerificationView";

// 계약 합성 fixture(docs/contracts/fixtures/selected-candidate-llm-verification.json) — 상태별 부분 응답이라 바깥 칸을 붙여 읽는다
const fixture = JSON.parse(
  readFileSync(resolve(process.cwd(), "../docs/contracts/fixtures/selected-candidate-llm-verification.json"), "utf8"),
) as { history_examples: ({ case: string } & Record<string, unknown>)[] };
const example = (name: string) => {
  const { case: _c, ...rest } = fixture.history_examples.find((x) => x.case === name) as Record<string, unknown>;
  return rest;
};
// 학습 로그인 계약 fixture(docs/contracts/fixtures/selected-candidate-learned-login.json)
const learned = JSON.parse(
  readFileSync(resolve(process.cwd(), "../docs/contracts/fixtures/selected-candidate-learned-login.json"), "utf8"),
) as {
  auth_preparation_examples: Record<string, Record<string, unknown>>;
  execution_failure_reasons: string[];
  plan_errors: { error: string; reason?: string }[];
  plan_v2: Record<string, unknown>;
};
const goText = (path: string) => readFileSync(resolve(process.cwd(), "..", path), "utf8");
const D = (c: string) => c.repeat(64);
const verification = (name: string, over: Record<string, unknown> = {}) => ({
  id: "101",
  candidate_id: "7",
  request_id: "ui-request-0001",
  method: "llm/v1",
  original_evidence_digest: D("9"),
  original_evidence_version: 1,
  original_run_ref: "run-1",
  requested_at: "2026-11-26T01:00:00Z",
  ...example(name),
  ...over,
});
const page = (rows: unknown[] = [], over: Record<string, unknown> = {}) => ({
  task_id: "42",
  candidate_id: "7",
  evidence_digest: D("9"),
  automatic: { status: "insufficient", reason: "selected_verification_required" },
  stored_evidence: { state: "available", observation_count: 1 },
  verifications: rows,
  truncated: false,
  ...over,
});

const calls = () =>
  vi.mocked(apiFetch).mock.calls.map((c) => [c[0], (c[1] as RequestInit | undefined)?.method ?? "GET"]);
const bodyOf = (i: number) => JSON.parse(String((vi.mocked(apiFetch).mock.calls[i][1] as RequestInit).body));
/** GET 은 차례대로 다른 쪽을, POST 는 빈 성공을 */
function serve(...pages: unknown[]) {
  let n = 0;
  vi.mocked(apiFetch).mockImplementation(async (_path, init) => {
    if ((init as RequestInit | undefined)?.method === "POST") return {};
    const p = pages[Math.min(n, pages.length - 1)];
    n += 1;
    return p;
  });
}
const settle = () => act(() => new Promise((r) => setTimeout(r, 0)));

afterEach(cleanup);
// 중괄호로 감싼다: mockReset() 은 mock 자신(함수)을 돌려주고, beforeEach 가 돌려준 함수는 시험 뒤 정리 함수로 불린다
beforeEach(() => {
  vi.mocked(apiFetch).mockReset();
  vi.mocked(getCandidateAccessPolicy).mockReset();
  vi.mocked(getCandidateAccessPolicy).mockResolvedValue({ kind: null } as never);
});

describe("선택 검증 파서(계약 fixture)", () => {
  // fixture 예시 수는 서버 PR 마다 늘어난다(9칸-2a #1027 이 하나 더함) — 제목에 개수를 박지 않는다
  it("fixture 의 모든 상태를 읽고, 판정은 완료된 결과에서만 받는다", () => {
    for (const ex of fixture.history_examples) {
      const p = parseVerificationPage(page([verification(ex.case)]), "42", "7");
      const v = p.verifications[0];
      expect(v.latest.process_state).toBe((ex.latest as { process_state: string }).process_state);
      if (v.latest.process_state !== "completed") expect(v.latest.verdict).toBeNull();
    }
    const done = parseVerificationPage(page([verification("model_supported")]), "42", "7").verifications[0];
    expect(done.latest.verdict).toBe("model_supported");
    expect(done.final?.verdict).toBe("model_supported");
    expect(done.final?.sources).toHaveLength(2);
    const plan = parseVerificationPage(page([verification("awaiting_approval_authenticated")]), "42", "7")
      .verifications[0];
    expect(plan.plan).toMatchObject({ account: true, auth_preparation: { method: "POST", exact_path: "/login" } });
    expect(plan.plan?.actions[1]).toMatchObject({ kind: "normal_control", query: [["view", "baseline"]] });
  });

  it("서버 이력 닫힌 표 · fixture 의 사유는 모두 화면 문구가 있다(코드 그대로 보이지 않게)", () => {
    const go = readFileSync(resolve(process.cwd(), "../server/candidate_verification_http.go"), "utf8");
    const codes = new Set<string>();
    // 닫힌 단계 · 사유 표(validateCandidateVerificationAttempt, #1027 뒤 candidateLLMStepReasonRejected)의 사유 글자
    for (const m of go.matchAll(/(?:Latest\.R|\br)eason == "([a-z][a-z0-9_]*)"/g)) codes.add(m[1]);
    for (const ex of fixture.history_examples) codes.add((ex.latest as { reason: string }).reason);
    expect([...codes]).toEqual(
      expect.arrayContaining(["selected_by_user", "analysis_started", "plan_expired", "sealed_observations_available"]),
    );
    expect([...codes].filter((c) => !REASON_TEXT[c])).toEqual([]);
  });

  it("화면이 부르는 후보 검증 API 의 409 는 모두 화면 문구가 있다(코드 그대로 보이지 않게)", () => {
    const dir = resolve(process.cwd(), "../server");
    const codes = new Set<string>();
    for (const f of readdirSync(dir).filter((n) => /^candidate_verification.*\.go$/.test(n) && !n.endsWith("_test.go")))
      for (const m of readFileSync(resolve(dir, f), "utf8").matchAll(
        /candidateVerificationError\(w, 409, "([a-z][a-z0-9_]*)"\)/g,
      ))
        codes.add(m[1]);
    expect([...codes]).toEqual(
      expect.arrayContaining(["candidate_action_method_unsupported", "verification_request_conflict"]),
    );
    // active/v1 계획 실패 — 화면은 llm/v1 만 요청하므로 받지 않는다
    const notCalled = new Set(["candidate_active_plan_unavailable"]);
    expect([...codes].filter((c) => !notCalled.has(c) && !ERROR_TEXT[c])).toEqual([]);
  });

  it("계획 만들기 거부 문구는 이 동작의 송신만 없다고 말한다(분석 · 원래 점검 요청을 없던 것처럼 말하지 않게)", () => {
    for (const code of [
      "candidate_action_method_unsupported",
      "candidate_action_plan_unavailable",
      "candidate_original_observation_unavailable",
      "candidate_auth_preparation_unavailable",
    ]) {
      const text = errorText(new ApiError(409, code));
      expect(text).toMatch(/이 동작으로 대상에 새로 보낸 요청이나 모델 판정은 없어요\.$/);
      expect(text).not.toMatch(/아무것도 보내지 않았/);
    }
  });

  it("후속 검토(e3/v1) 종료 사유 상수는 모두 화면 문구가 있다(코드 그대로 보이지 않게)", () => {
    const go = readFileSync(resolve(process.cwd(), "../server/candidate_access_review.go"), "utf8");
    const codes = [...go.matchAll(/\bAccessReviewReason[A-Za-z]+\s*=\s*"([a-z][a-z0-9_]*)"/g)].map((m) => m[1]);
    expect(codes).toEqual(
      expect.arrayContaining(["e3_not_run", "e3_recheck_session_expired", "e3_recheck_unverified", "user_cancelled"]),
    );
    expect(codes.filter((c) => !REASON_TEXT[c])).toEqual([]);
  });

  it("계정 붙은 후보(9칸-2a)의 실행 종료 사유는 승인한 요청을 보내지 않았다는 범위로만 쓴다", () => {
    expect(REASON_TEXT.candidate_account_verification_unavailable).toBe(
      "시험 계정이 붙은 후보라 승인한 요청을 보내지 않음",
    );
  });

  it("지원되지 않는 승인 방식과 사용자 승인 표식 확정 거부를 설명한다", () => {
    expect(REASON_TEXT.approval_mode_unsupported).toBe(
      "원본 회차의 승인 방식으로 재현 검증을 시작할 수 없음(사용자 승인 회차는 읽기 비교만 가능하며 표식 확정은 제외)",
    );
  });

  it("학습 로그인 계획(v2): 세 모양의 로그인 준비를 읽고, 어긋난 조합은 받지 않는다", () => {
    const withAuth = (auth: unknown) =>
      parseVerificationPage(
        page([
          verification("awaiting_approval_authenticated", {
            llm_plan: { ...(example("awaiting_approval_authenticated").llm_plan as object), auth_preparation: auth },
          }),
        ]),
        "42",
        "7",
      ).verifications[0].plan?.auth_preparation;
    const ex = learned.auth_preparation_examples;
    expect(withAuth(ex.configured_login_v1)).toEqual({ method: "POST", exact_path: "/login", kind: "configured" });
    expect(withAuth(ex.learned_login_v1_token)).toMatchObject({ kind: "learned_login/v1", requests: 1 });
    expect(withAuth(ex.learned_login_v1_token)).not.toHaveProperty("prep");
    expect(withAuth(ex.learned_login_v2_separate_csrf)).toMatchObject({
      kind: "learned_login/v2",
      requests: 2,
      prep: { method: "GET", path: "/api/csrf" },
    });
    expect(withAuth(learned.plan_v2.auth_preparation)).toMatchObject({
      kind: "learned_login/v2",
      exact_path: "/api/login",
      contrast_requests: 1,
    });
    const v2 = ex.learned_login_v2_separate_csrf;
    for (const bad of [
      { ...v2, trust: "unverified" },
      { ...v2, verified_ref: "x" },
      { ...v2, requests: 1 },
      { ...v2, prep_method: "POST" },
      { ...v2, prep_path: "api/csrf" },
      { ...ex.learned_login_v1_token, requests: 2 },
      { ...ex.learned_login_v1_token, prep_path: "/api/csrf" },
      { ...v2, kind: "learned_login/v3" },
      { ...ex.configured_login_v1, requests: 1 },
      { ...v2, contrast_requests: 0 },
      { ...v2, contrast_requests: 4 },
      { ...v2, contrast_requests: "1" },
      { ...ex.configured_login_v1, contrast_requests: 1 },
    ])
      expect(() => withAuth(bad)).toThrow();
  });

  it("학습 로그인 실행 실패 사유 · 서버 실행 실패 표 · 거절 세부 사유는 모두 화면 문구가 있다", () => {
    const exec = new Set(learned.execution_failure_reasons);
    const http = goText("server/candidate_verification_http.go");
    const body = /func candidateLLMExecutionFailureReason[\s\S]*?\n}/.exec(http)?.[0] ?? "";
    for (const m of body.matchAll(/"([a-z][a-z0-9_]*)"/g)) exec.add(m[1]);
    for (const m of goText("server/candidate_verification_e2.go").matchAll(/CandidateFirstRead\w+ *= "([a-z_]+)"/g))
      exec.add(m[1]);
    expect([...exec]).toEqual(expect.arrayContaining(["candidate_auth_failed", "candidate_first_read_denied"]));
    expect([...exec].filter((c) => !REASON_TEXT[c])).toEqual([]);

    const reasons = new Set<string>();
    for (const m of goText("learnedlogin/method.go").matchAll(/Reason\w* Reason = "([a-z_]+)"/g)) reasons.add(m[1]);
    for (const m of goText("cmd/first-controlled-diagnosis/candidate_login_reservation.go").matchAll(
      /candidateReason\w+ *= "([a-z_]+)"/g,
    ))
      reasons.add(m[1]);
    for (const e of learned.plan_errors) if (e.reason) reasons.add(e.reason);
    expect([...reasons]).toEqual(
      expect.arrayContaining(["learned_login_transport_unverified", "learned_login_unverified"]),
    );
    expect([...reasons].filter((r) => !LEARNED_LOGIN_REASON_TEXT[r])).toEqual([]);
  });

  it("계획 거절(fixture plan_errors)은 코드 없이 글로, 학습 로그인 거절은 세부 사유를 붙인다", () => {
    for (const e of learned.plan_errors) {
      const err = new ApiError(409, e.error);
      if (e.reason) err.reason = e.reason;
      const text = errorText(err);
      expect(text).not.toMatch(/[a-z]+_[a-z_]+/);
      if (e.reason) {
        expect(text).toContain(`(사유: ${LEARNED_LOGIN_REASON_TEXT[e.reason]})`);
        expect(text).toMatch(/이 동작으로 대상에 새로 보낸 요청이나 모델 판정은 없어요\.$/);
      }
    }
    // 모르는 세부 사유면 코드를 붙이지 않고 일반 문구만
    const odd = new ApiError(409, "candidate_learned_login_unusable");
    odd.reason = "learned_login_future_reason";
    expect(errorText(odd)).toBe(ERROR_TEXT.candidate_learned_login_unusable);
  });

  it("진행 중 상태에 판정이 붙어 오면 버린다(확정처럼 보이지 않게), 다른 후보 · 작업 응답은 받지 않는다", () => {
    const odd = verification("running", {
      latest: { process_state: "running", verdict: "model_supported", reason: "x" },
    });
    expect(parseVerificationPage(page([odd]), "42", "7").verifications[0].latest.verdict).toBeNull();
    expect(() => parseVerificationPage(page(), "42", "8")).toThrow();
    expect(() => parseVerificationPage(page(), "43", "7")).toThrow();
    expect(() => parseVerificationPage(page([verification("requested", { candidate_id: "9" })]), "42", "7")).toThrow();
  });

  it("이력은 제품 경로에서 읽고 before 로 앞 쪽을 넘긴다", async () => {
    vi.mocked(apiFetch).mockResolvedValue(page());
    await readVerifications("42", "7");
    await readVerifications("42", "7", "100");
    expect(calls().map((c) => c[0])).toEqual([
      "/api/product/tasks/42/candidates/7/verifications",
      "/api/product/tasks/42/candidates/7/verifications?before=100",
    ]);
    await expect(readVerifications("42", "x")).rejects.toThrow();
  });
});

describe("취약점 상세 선택 검증 칸", () => {
  const card = () => screen.getByRole("region", { name: "선택 검증" });

  it("후보가 아니거나 404 · 선택 검증 대상 아님(기록 없음)이면 두지 않는다", async () => {
    const a = render(<SelectedVerificationCard taskId="42" entryId="finding-1" />);
    expect(a.container).toBeEmptyDOMElement();
    expect(apiFetch).not.toHaveBeenCalled();
    a.unmount();
    vi.mocked(apiFetch).mockRejectedValue(new ApiError(404, "candidate_not_found"));
    const b = render(<SelectedVerificationCard taskId="42" entryId="candidate-7" />);
    await settle();
    expect(b.container).toBeEmptyDOMElement();
    b.unmount();
    // 정상 종료가 아니거나 선택 검증 판이 아닌 회차(조회도 409)
    vi.mocked(apiFetch).mockRejectedValue(new ApiError(409, "diagnosis_not_completed"));
    const b2 = render(<SelectedVerificationCard taskId="42" entryId="candidate-7" />);
    await settle();
    expect(b2.container).toBeEmptyDOMElement();
    b2.unmount();
    vi.mocked(apiFetch).mockReset();
    vi.mocked(apiFetch).mockResolvedValue(page([], { automatic: { status: "confirmed", reason: "rule_matched" } }));
    const c = render(<SelectedVerificationCard taskId="42" entryId="candidate-7" />);
    await settle();
    expect(c.container).toBeEmptyDOMElement();
  });

  it("그 밖의 읽기 실패는 숨기지 않고 까닭 · [다시 읽기]를 둔다", async () => {
    vi.mocked(apiFetch).mockImplementation(async () => {
      throw new ApiError(503, "verification_storage_unavailable");
    });
    render(<SelectedVerificationCard taskId="42" entryId="candidate-7" />);
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("선택 검증 기록을 읽지 못했어요 (HTTP 503)");
    expect(within(alert).getByRole("button", { name: "다시 읽기" })).toBeInTheDocument();
  });

  it("검증 요청: 원본 근거 판본 · llm/v1 · 요청 키를 보내고 다시 읽는다", async () => {
    serve(page(), page([verification("requested")]));
    render(<SelectedVerificationCard taskId="42" entryId="candidate-7" />);
    // 모델 검증 칸은 'AI 검증', 저장 관찰 수 / 처음 진단 줄과 요청 안내 문장은 두지 않는다(사용자 12/15 시연 영상)
    expect(await screen.findByRole("heading", { name: "AI 검증" })).toBeInTheDocument();
    expect(card()).not.toHaveTextContent("저장 관찰");
    expect(card()).not.toHaveTextContent("계획을 따로 승인해야");
    fireEvent.click(await screen.findByRole("button", { name: "이 후보 검증 요청" }));
    await waitFor(() => expect(within(card()).getByText("요청됨")).toBeInTheDocument());
    const post = calls().findIndex((c) => c[1] === "POST");
    expect(calls()[post][0]).toBe("/api/product/tasks/42/candidates/7/verifications");
    expect(bodyOf(post)).toMatchObject({ evidence_digest: D("9"), method: "llm/v1" });
    expect(bodyOf(post).request_id).toMatch(/^[A-Za-z0-9][A-Za-z0-9._-]{7,127}$/);
    // 끝나지 않은 요청이 있으면 새 요청 버튼을 두지 않는다
    expect(within(card()).queryByRole("button", { name: /검증 요청/ })).toBeNull();
    expect(within(card()).getByRole("button", { name: "검증 취소" })).toBeInTheDocument();
  });

  it("분석 준비: 모델 주장 · 업무 질문 답 저장 · 실행 계획 만들기(분석 판본에 묶음)", async () => {
    serve(page([verification("analysis_ready")]));
    render(<SelectedVerificationCard taskId="42" entryId="candidate-7" />);
    expect(await screen.findByText("합성 응답에서 내부 정보가 보임")).toBeInTheDocument();
    expect(within(card()).getByRole("list", { name: "검증 단계" })).toBeInTheDocument();
    // 업무 질문 밑 안내 문장은 두지 않는다(사용자 12/15)
    expect(card()).not.toHaveTextContent("업무 진술로 남고");
    const save = within(card()).getByRole("button", { name: "답 저장" });
    expect(save).toBeDisabled();
    fireEvent.change(within(card()).getByRole("textbox", { name: "질문 1 답" }), {
      target: { value: " 내부 문서예요 " },
    });
    fireEvent.click(save);
    await waitFor(() => expect(calls().some((c) => c[1] === "POST")).toBe(true));
    let post = calls().findIndex((c) => c[1] === "POST");
    expect(calls()[post][0]).toBe("/api/product/tasks/42/candidates/7/verifications/101/answers");
    expect(bodyOf(post)).toEqual({ analysis_digest: D("a"), question_index: 1, answer: "내부 문서예요" });
    await settle();
    fireEvent.click(within(card()).getByRole("button", { name: "실행 계획 만들기" }));
    await waitFor(() => expect(calls().filter((c) => c[1] === "POST")).toHaveLength(2));
    post = calls().length - 1 - [...calls()].reverse().findIndex((c) => c[1] === "POST");
    expect(calls()[post][0]).toBe("/api/product/tasks/42/candidates/7/verifications/101/plan");
    expect(bodyOf(post)).toEqual({ analysis_digest: D("a") });
  });

  it("저장 관찰로 판정할 수 있어 계획이 409 면 실패가 아니라 안내로", async () => {
    serve(page([verification("analysis_ready")]));
    render(<SelectedVerificationCard taskId="42" entryId="candidate-7" />);
    await screen.findByText("합성 응답에서 내부 정보가 보임");
    vi.mocked(apiFetch).mockImplementation(async (_p, init) => {
      if ((init as RequestInit | undefined)?.method === "POST")
        throw new ApiError(409, "stored_evidence_assessment_pending");
      return page([verification("stored_assessing")]);
    });
    fireEvent.click(within(card()).getByRole("button", { name: "실행 계획 만들기" }));
    expect(await within(card()).findByRole("status")).toHaveTextContent(/새 요청 계획 없이 판정을 진행해요/);
    expect(await within(card()).findByText("모델 판정 중")).toBeInTheDocument();
  });

  // 9칸-2a(#1027) 409 는 분석이 끝난 뒤(계획 만들기 · 승인 버튼)에만 받는다. 이미 있었던 분석 · 원래 점검 요청을 없던 것처럼
  // 말하지 않고, 이 동작이 새로 만들 송신이 없다는 범위만 말하는지 본다(#1028 동찬 리뷰 P2)
  const accountRefused =
    /^시험 계정이 붙은 후보는 모델 로그인이 연결되기 전까지 실행 계획을 만들거나 승인할 수 없어요\. 이 동작으로 대상에 새로 보낸 요청이나 모델 판정은 없어요\. 이미 끝난 모델 분석과 원래 점검 기록은 그대로예요\.$/;
  const refuseAccountBound = (state: string) => {
    vi.mocked(apiFetch).mockImplementation(async (_p, init) => {
      if ((init as RequestInit | undefined)?.method === "POST")
        throw new ApiError(409, "candidate_account_verification_unavailable");
      return page([verification(state)]);
    });
  };

  it("분석 뒤 계정 붙은 후보라 계획이 409 면 새 송신이 없다는 범위로 알리고, 분석은 그대로 보인다", async () => {
    serve(page([verification("analysis_ready")]));
    render(<SelectedVerificationCard taskId="42" entryId="candidate-7" />);
    await screen.findByText("합성 응답에서 내부 정보가 보임");
    refuseAccountBound("analysis_ready");
    fireEvent.click(within(card()).getByRole("button", { name: "실행 계획 만들기" }));
    const alert = await within(card()).findByRole("alert");
    expect(alert).toHaveTextContent(accountRefused);
    expect(alert).not.toHaveTextContent(/아무것도 보내지 않았|아직 선택 검증을 하지 않/);
    await settle();
    expect(within(card()).getByText("합성 응답에서 내부 정보가 보임")).toBeInTheDocument();
  });

  it("9칸-2a 전에 만든 계정 붙은 계획의 승인이 409 면 같은 범위로 알린다", async () => {
    serve(page([verification("awaiting_approval_authenticated")]));
    render(<SelectedVerificationCard taskId="42" entryId="candidate-7" />);
    await screen.findByRole("list", { name: "보낼 요청" });
    refuseAccountBound("awaiting_approval_authenticated");
    fireEvent.click(within(card()).getByRole("button", { name: "승인하고 보내기" }));
    expect(await within(card()).findByRole("alert")).toHaveTextContent(accountRefused);
  });

  it("계획 승인 대기: 보낼 요청 · 정상 대조 · 로그인 준비 · 상한을 보이고, 승인은 계획 판본으로 결정한다", async () => {
    serve(page([verification("awaiting_approval_authenticated")]));
    render(<SelectedVerificationCard taskId="42" entryId="candidate-7" />);
    const reqs = await screen.findByRole("list", { name: "보낼 요청" });
    expect(within(reqs).getByText("GET /documents?view=public")).toBeInTheDocument();
    // kind=normal_control 딱지(목적 글도 같은 말이라 딱지를 따로 찾는다)
    expect(
      within(reqs)
        .getAllByText("정상 대조")
        .some((el) => /tag/.test(el.className)),
    ).toBe(true);
    expect(within(card()).getByText("POST /login")).toBeInTheDocument();
    expect(within(card()).getByText(/설정한 로그인/)).toBeInTheDocument();
    expect(within(card()).getByText("요청 3개 / 90초")).toBeInTheDocument();
    expect(within(card()).getByText("등록된 시험 계정으로")).toBeInTheDocument();
    fireEvent.click(within(card()).getByRole("button", { name: "승인하고 보내기" }));
    await waitFor(() => expect(calls().some((c) => c[1] === "POST")).toBe(true));
    const post = calls().findIndex((c) => c[1] === "POST");
    expect(calls()[post][0]).toBe("/api/product/tasks/42/candidates/7/verifications/101/decision");
    expect(bodyOf(post)).toEqual({ plan_digest: "ab".repeat(32), decision: "approved" });
  });

  it("학습 로그인 계획: 검증된 방법 · 준비 GET → 로그인 POST · 상한에 든 로그인·인증 대조 요청 수를 보인다(값 없음)", async () => {
    const base = example("awaiting_approval_authenticated").llm_plan as Record<string, unknown>;
    serve(
      page([
        verification("awaiting_approval_authenticated", {
          llm_plan: { ...base, auth_preparation: learned.plan_v2.auth_preparation },
        }),
      ]),
    );
    render(<SelectedVerificationCard taskId="42" entryId="candidate-7" />);
    // 카드는 이력을 읽은 뒤에 그려진다 — 글이 뜰 때까지 기다린 뒤 카드 안을 본다
    expect(await screen.findByText("GET /api/csrf → POST /api/login")).toBeInTheDocument();
    expect(within(card()).getByText("GET /api/csrf → POST /api/login")).toBeInTheDocument();
    expect(within(card()).getByText(/학습해 검증된 방법/)).toBeInTheDocument();
    expect(within(card()).getByText(/로그인 요청 2개\(상한에 포함\)/)).toBeInTheDocument();
    expect(within(card()).getByText(/인증 대조 요청 최대 1개/)).toBeInTheDocument();
    expect(within(card()).queryByText(/설정한 로그인/)).toBeNull();
  });

  it("취소는 계획이 있으면 그 판본을 같이, 없으면 빈 본문으로", async () => {
    serve(page([verification("awaiting_approval")]));
    render(<SelectedVerificationCard taskId="42" entryId="candidate-7" />);
    fireEvent.click(await screen.findByRole("button", { name: "검증 취소" }));
    await waitFor(() => expect(calls().some((c) => c[1] === "POST")).toBe(true));
    let post = calls().findIndex((c) => c[1] === "POST");
    expect(calls()[post][0]).toMatch(/\/verifications\/101\/cancel$/);
    expect(bodyOf(post)).toEqual({ plan_digest: D("b") });
    cleanup();
    vi.mocked(apiFetch).mockReset();
    serve(page([verification("requested")]));
    render(<SelectedVerificationCard taskId="42" entryId="candidate-7" />);
    fireEvent.click(await screen.findByRole("button", { name: "검증 취소" }));
    await waitFor(() => expect(calls().some((c) => c[1] === "POST")).toBe(true));
    post = calls().findIndex((c) => c[1] === "POST");
    expect(bodyOf(post)).toEqual({});
  });

  it("인증 미확인 끝: 받은 관찰 참조를 보이고 판정이 없다고 말한다", async () => {
    const src = { call_ref: "call-followup", attempt_ref: "attempt-followup", observation_digest: D("d") };
    const unconfirmed = verification("failed", {
      latest: { process_state: "failed", verdict: null, reason: "candidate_auth_contrast_missing", sources: [src] },
    });
    serve(page([unconfirmed]));
    render(<SelectedVerificationCard taskId="42" entryId="candidate-7" />);
    // 내부 관찰 ID 는 글에도 마우스 글에도 두지 않고 건수만(사용자 12/15)
    expect(await screen.findByText("관찰 1건")).not.toHaveAttribute("title");
    expect(card().innerHTML).not.toContain("attempt-followup");
    expect(card()).not.toHaveTextContent("call-followup");
    expect(within(card()).getByText(/이번 실행에서는 인증을 확인하지 못함/)).toBeInTheDocument();
    expect(within(card()).getByText(/이 관찰로는 판정하지 않았어요/)).toBeInTheDocument();
    expect(within(card()).queryByText(/AI 판단이라/)).toBeNull();
  });

  it("인증 미확인이 아닌 실패는 관찰 칸을 두지 않는다", async () => {
    serve(page([verification("failed")]));
    render(<SelectedVerificationCard taskId="42" entryId="candidate-7" />);
    expect(await screen.findByText(REASON_TEXT.candidate_execution_unavailable)).toBeInTheDocument();
    expect(within(card()).queryByText("받은 관찰")).toBeNull();
  });

  it("완료: 모델 판정 딱지는 프로그램 확정과 다른 글로, 판정 근거와 함께 · 실패 코드는 사람 글로", async () => {
    serve(page([verification("model_supported"), verification("cancelled", { id: "100" })]));
    render(<SelectedVerificationCard taskId="42" entryId="candidate-7" />);
    expect(await screen.findByText("관찰 확인됨 / 모델 판정")).toBeInTheDocument();
    // 모델 판정은 재현 검증 결과(프로그램 판정)에 넣지 않는다고 쉬운 말로, E③ 같은 내부 말 없이(사용자 12/15)
    expect(within(card()).getByText("AI 판단이라 재현 검증 결과에는 넣지 않아요.")).toBeInTheDocument();
    expect(card()).not.toHaveTextContent("E③");
    expect(within(card()).queryByText("확정")).toBeNull();
    expect(within(card()).getByText("내부 정보 제거")).toBeInTheDocument();
    expect(within(card()).getByText("이전 검증 1건")).toBeInTheDocument();
    // 끝난 뒤엔 다시 요청할 수 있고, 서버가 거절하면 까닭을 글로
    vi.mocked(apiFetch).mockImplementation(async (_p, init) => {
      if ((init as RequestInit | undefined)?.method === "POST") throw new ApiError(409, "candidate_evidence_changed");
      return page([verification("model_supported"), verification("cancelled", { id: "100" })]);
    });
    fireEvent.click(within(card()).getByRole("button", { name: "다시 검증 요청" }));
    expect(await within(card()).findByRole("alert")).toHaveTextContent("후보 근거가 바뀌었어요");
  });
});

describe("접근통제 후보의 재현 검증(프로그램 확정 e3/v1)", () => {
  const card = () => screen.getByRole("region", { name: "선택 검증" });
  const objectPolicy = (over: Record<string, unknown> = {}) => ({
    candidateId: 7,
    evidenceDigest: D("9"),
    status: "policy_needed" as const,
    kind: "object" as const,
    observation: {
      method: "GET",
      path: "/api/orders/12",
      template: "/api/orders/{id}",
      authContext: "account",
      accountLabel: "A",
      accountRole: "member" as const,
      roleReconfirmRequired: false,
      statusCode: 200,
    },
    policy: null,
    verificationReady: false,
    missing: ["policy_unresolved" as const],
    dataPaths: [] as string[],
    observationGap: null,
    ...over,
  });
  const review = (state: string, over: Record<string, unknown> = {}) =>
    verification("requested", {
      method: "e3/v1",
      latest: { process_state: state, reason: "selected_by_user", sources: [], at: "2026-12-01T01:00:00Z" },
      ...over,
    });

  it("후보 종류 조회가 실패하면 검증 방법을 임의로 골라 보내지 않고, [후보 종류 다시 읽기]로 다시 읽어 열린다(#1064 리뷰 P3)", async () => {
    vi.mocked(getCandidateAccessPolicy).mockRejectedValueOnce(new ApiError(503, "unavailable"));
    serve(page());
    render(<SelectedVerificationCard taskId="42" entryId="candidate-7" />);
    // 안내 문장은 두지 않고(사용자 12/07) [후보 종류 다시 읽기]만 — 요청 버튼은 꺼 둔다
    expect(await screen.findByRole("button", { name: "후보 종류 다시 읽기" })).toBeInTheDocument();
    expect(screen.queryByText(/후보 종류를 확인하지 못했어요/)).toBeNull();
    expect(screen.getByRole("button", { name: "이 후보 검증 요청" })).toBeDisabled();
    expect(calls().some((c) => c[1] === "POST")).toBe(false);
    vi.mocked(getCandidateAccessPolicy).mockResolvedValue(objectPolicy());
    fireEvent.click(screen.getByRole("button", { name: "후보 종류 다시 읽기" }));
    expect(await screen.findByRole("button", { name: "이 후보 재현 검증" })).toBeEnabled();
    expect(screen.queryByRole("button", { name: "후보 종류 다시 읽기" })).toBeNull();
    expect(calls().some((c) => c[1] === "POST")).toBe(false);
  });

  it("[후보 종류 다시 읽기]를 누르면 읽는 동안 버튼이 그 자리에 꺼진 채 남고 '읽는 중' 글로 바뀌지 않는다 — 계속 눌러도 칸이 깜빡이지 않는다(사용자 12/08)", async () => {
    vi.mocked(getCandidateAccessPolicy).mockRejectedValueOnce(new ApiError(503, "unavailable"));
    serve(page());
    render(<SelectedVerificationCard taskId="42" entryId="candidate-7" />);
    const again = await screen.findByRole("button", { name: "후보 종류 다시 읽기" });
    expect(again).toBeEnabled();
    let fail: (e: unknown) => void = () => undefined;
    vi.mocked(getCandidateAccessPolicy).mockReturnValueOnce(
      new Promise((_, reject) => {
        fail = reject;
      }),
    );
    fireEvent.click(again);
    // 읽는 동안: 같은 버튼이 꺼진 채 남고, 안내 글은 비어 있다
    await waitFor(() => expect(screen.getByRole("button", { name: "후보 종류 다시 읽기" })).toBeDisabled());
    expect(screen.getByRole("button", { name: "후보 종류 다시 읽기" })).toBe(again);
    expect(screen.queryByText("후보 종류를 읽는 중이에요.")).toBeNull();
    // 꺼진 동안 또 눌러도 다시 읽지 않는다
    const before = vi.mocked(getCandidateAccessPolicy).mock.calls.length;
    fireEvent.click(again);
    expect(vi.mocked(getCandidateAccessPolicy).mock.calls.length).toBe(before);
    // 또 실패하면 같은 버튼이 다시 켜진다
    fail(new ApiError(503, "unavailable"));
    await waitFor(() => expect(screen.getByRole("button", { name: "후보 종류 다시 읽기" })).toBeEnabled());
    expect(screen.getByRole("button", { name: "후보 종류 다시 읽기" })).toBe(again);
    expect(screen.getByRole("button", { name: "이 후보 검증 요청" })).toBeDisabled();
  });

  it("객체 접근통제 후보면 제목 · 버튼이 프로그램 확정이고 e3/v1 로 요청한다(정책 질문은 고르기 전엔 없음)", async () => {
    vi.mocked(getCandidateAccessPolicy).mockResolvedValue(objectPolicy());
    serve(page(), page([review("requested")]));
    render(<SelectedVerificationCard taskId="42" entryId="candidate-7" />);
    expect(await screen.findByRole("heading", { name: "재현 검증" })).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "권한 정책 확인" })).toBeNull();
    fireEvent.click(await screen.findByRole("button", { name: "이 후보 재현 검증" }));
    await waitFor(() => expect(within(card()).getByText("조건 확인 / 대기")).toBeInTheDocument());
    const post = calls().findIndex((c) => c[1] === "POST");
    expect(calls()[post][0]).toBe("/api/product/tasks/42/candidates/7/verifications");
    expect(bodyOf(post)).toMatchObject({ evidence_digest: D("9"), method: "e3/v1" });
    // 고른 뒤 조건 대기면 같은 칸 안에서 정책을 묻는다. 후속 검토는 모델 단계 줄을 두지 않고, 취소(R3)는 기존 버튼 모양 그대로다
    expect(await within(card()).findByRole("region", { name: "권한 정책 확인" })).toBeInTheDocument();
    expect(within(card()).getByRole("button", { name: "검증 취소" })).toBeInTheDocument();
    expect(within(card()).queryByRole("list", { name: "검증 단계" })).toBeNull();
    // 계정 역할 등을 고친 뒤 같은 요청 키로 다시 보내 조건을 다시 보게 한다(새 이력 없음)
    fireEvent.click(within(card()).getByRole("button", { name: "조건 다시 확인" }));
    await waitFor(() => expect(calls().filter((c) => c[1] === "POST")).toHaveLength(2));
    const again = calls().length - 1 - [...calls()].reverse().findIndex((c) => c[1] === "POST");
    expect(bodyOf(again)).toEqual({ request_id: "ui-request-0001", evidence_digest: D("9"), method: "e3/v1" });
  });

  it("객체 · 기능 수준이 모호한 후보는 어느 검증 경로도 열지 않고 확인되지 않음 사유를 보인다(작업 지시 §3.4)", async () => {
    vi.mocked(getCandidateAccessPolicy).mockResolvedValue(
      objectPolicy({ status: "kind_ambiguous", kind: null, observation: null, missing: [] }) as never,
    );
    serve(page());
    render(<SelectedVerificationCard taskId="42" entryId="candidate-7" />);
    expect(await screen.findByText(/검증 경로를 정할 수 없어요/)).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "선택 검증" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "이 후보 검증 요청" })).toBeDisabled();
    expect(calls().some((c) => c[1] === "POST")).toBe(false);
  });

  it("기능 수준(BFLA) 후보도 프로그램 확정(e3/v1)이고, 조회만 하는 권한 비교라고 안내한다(D1)", async () => {
    vi.mocked(getCandidateAccessPolicy).mockResolvedValue(
      objectPolicy({
        kind: "function",
        observation: { ...objectPolicy().observation, path: "/api/admin/users", template: "/api/admin/users" },
      }),
    );
    const bfla = { access_class: { class: "bfla", direct_object_reference: false, source: "candidate" } };
    serve(page([], bfla), page([review("requested")], bfla));
    render(<SelectedVerificationCard taskId="42" entryId="candidate-7" />);
    expect(await screen.findByRole("heading", { name: "재현 검증" })).toBeInTheDocument();
    expect(screen.getByText(/관리자 \/ 일반 회원 \/ 비로그인으로 조회만 해서 비교해요/)).toBeInTheDocument();
    // 분류(D4)는 보고서와 같은 문구로 보인다(최초 후보 표기, 미검증)
    expect(
      within(card()).getByText("접근통제 분류 / BFLA(기능 수준 권한 위반 의심) — 최초 후보 표기(미검증)"),
    ).toBeInTheDocument();
    fireEvent.click(await screen.findByRole("button", { name: "이 후보 재현 검증" }));
    await waitFor(() => expect(calls().some((c) => c[1] === "POST")).toBe(true));
    const post = calls().findIndex((c) => c[1] === "POST");
    expect(bodyOf(post)).toMatchObject({ evidence_digest: D("9"), method: "e3/v1" });
  });

  it("후속 검토 취소(R3): 조건 대기 · 실행 중이면 같은 취소 버튼으로 cancel 을 보내고, 끝난 검토에는 버튼이 없다", async () => {
    vi.mocked(getCandidateAccessPolicy).mockResolvedValue(objectPolicy());
    for (const st of ["requested", "running"]) {
      const row = review(st, {
        latest: {
          process_state: st,
          reason: st === "running" ? "execution_started" : "selected_by_user",
          sources: [],
          at: "2026-12-01T01:00:00Z",
        },
      });
      serve(page([row]), page([row]));
      const view = render(<SelectedVerificationCard taskId="42" entryId="candidate-7" />);
      const region = await screen.findByRole("region", { name: "선택 검증" });
      // 같은 시험 안에서 앞 상태가 보낸 취소 POST는 이번 상태의 첫 클릭 판정에 포함하지 않는다.
      const callStart = calls().length;
      const currentCalls = () => calls().slice(callStart);
      fireEvent.click(await within(region).findByRole("button", { name: "검증 취소" }));
      if (st === "running") {
        // 실행 중 취소는 되돌릴 수 없어 한 번 더 확인한다 — 첫 클릭만으로는 보내지 않는다(#1079 리뷰 참고)
        expect(currentCalls().some((c) => c[1] === "POST" && String(c[0]).endsWith("/cancel"))).toBe(false);
        fireEvent.click(within(region).getByRole("button", { name: "그만두기" }));
        expect(within(region).getByRole("button", { name: "검증 취소" })).toBeInTheDocument();
        fireEvent.click(within(region).getByRole("button", { name: "검증 취소" }));
        fireEvent.click(within(region).getByRole("button", { name: "취소 확정" }));
      }
      await waitFor(() =>
        expect(currentCalls().some((c) => c[1] === "POST" && String(c[0]).endsWith("/cancel"))).toBe(true),
      );
      const post = calls().findIndex((c, i) => i >= callStart && c[1] === "POST" && String(c[0]).endsWith("/cancel"));
      expect(calls()[post][0]).toBe(`/api/product/tasks/42/candidates/7/verifications/${row.id}/cancel`);
      // e3/v1 에는 계획 판본이 없다(빈 본문)
      expect(bodyOf(post)).toEqual({});
      view.unmount();
    }
    for (const [st, reason] of [
      ["completed", "e3_undecidable"],
      ["cancelled", "user_cancelled"],
      ["failed", "execution_failed"],
      ["failed", "approval_mode_unsupported"],
    ] as const) {
      const row = review(st, {
        latest: {
          process_state: st,
          reason,
          ...(st === "completed" ? { verdict: "insufficient" } : {}),
          sources: [],
          at: "2026-12-01T01:00:00Z",
        },
      });
      serve(page([row]));
      const view = render(<SelectedVerificationCard taskId="42" entryId="candidate-7" />);
      const region = await screen.findByRole("region", { name: "선택 검증" });
      // 끝난 검토의 사유가 실제로 그려진 뒤에 버튼이 없는지 본다(카드가 안 그려져서 없는 것과 가른다)
      expect(await within(region).findByText(REASON_TEXT[reason])).toBeInTheDocument();
      expect(within(region).queryByRole("button", { name: "검증 취소" })).toBeNull();
      view.unmount();
    }
  });

  it("완료된 후속 검토는 프로그램(E③) 판정 딱지로 보인다(모델 판정 글이 아님)", async () => {
    vi.mocked(getCandidateAccessPolicy).mockResolvedValue(objectPolicy({ status: "policy_available" }));
    serve(
      page(
        [
          review("completed", {
            latest: {
              process_state: "completed",
              verdict: "confirmed",
              reason: "e3_confirmed",
              sources: [],
              execution_ref: "run-e3-review-101-9999999999999999",
              at: "2026-12-01T01:05:00Z",
            },
          }),
        ],
        {
          access_class: {
            class: "bola",
            direct_object_reference: true,
            source: "program",
            read_direction: {
              direction: "observation",
              owner_account_label: "tester-b",
              cross_account_label: "tester-a",
            },
          },
        },
      ),
    );
    render(<SelectedVerificationCard taskId="42" entryId="candidate-7" />);
    expect(
      await within(await screen.findByRole("region", { name: "선택 검증" })).findByText("확정 / 프로그램(E③)"),
    ).toBeInTheDocument();
    expect(within(card()).getByText("프로그램(E③) 판정이에요 — 모델 판정과 따로 세요.")).toBeInTheDocument();
    expect(within(card()).queryByText(/AI 판단이라/)).toBeNull();
    expect(
      within(card()).getByText(
        "접근통제 분류 / BOLA(객체 수준 권한 위반) / 세부 IDOR(직접 객체 참조) — 재현 검증이 실제로 비교한 종류",
      ),
    ).toBeInTheDocument();
    // 결정안 §1: 객체 수준 후속 검토가 비교한 계정 방향(보고서 '비교한 계정 방향'과 같은 문구)
    expect(
      within(card()).getByText(
        "비교한 계정 방향 / 원본 관찰 방향 / 소유 계정 tester-b(원본 요청 URL 값의 주인) / 교차 계정 tester-a(원본 요청 계정) / 값 주인 기록은 역할 선택에만 쓰고 소유는 대상 응답의 소유자 칸으로 확인",
      ),
    ).toBeInTheDocument();
  });

  it("역할을 바꾼 비교는 바꾼 뒤 짝과 바꾼 까닭을 그린다(후보 162, 보고서와 같은 문구)", async () => {
    vi.mocked(getCandidateAccessPolicy).mockResolvedValue(objectPolicy({ status: "policy_available" }));
    serve(
      page(
        [
          review("completed", {
            latest: {
              process_state: "completed",
              verdict: "confirmed",
              reason: "e3_confirmed",
              sources: [],
              execution_ref: "run-e3-review-101-9999999999999999",
              at: "2026-12-01T01:05:00Z",
            },
          }),
        ],
        {
          access_class: {
            class: "bola",
            direct_object_reference: true,
            source: "program",
            read_direction: {
              direction: "declaration",
              owner_account_label: "tester-b",
              cross_account_label: "tester-a",
              roles_swapped: true,
            },
          },
        },
      ),
    );
    render(<SelectedVerificationCard taskId="42" entryId="candidate-7" />);
    expect(
      await within(await screen.findByRole("region", { name: "선택 검증" })).findByText("확정 / 프로그램(E③)"),
    ).toBeInTheDocument();
    expect(
      within(card()).getByText(
        "비교한 계정 방향 / 선언 방향 / 소유 계정 tester-b / 교차 계정 tester-a / 역할 바꿈(처음 소유로 본 tester-a 응답의 소유자가 tester-b)",
      ),
    ).toBeInTheDocument();
  });

  it("인증 없이 열림 판정은 분류 딱지만 보이고 비교한 계정 방향 줄은 그리지 않는다(#1218 재상님 확정)", async () => {
    vi.mocked(getCandidateAccessPolicy).mockResolvedValue(objectPolicy({ status: "policy_available" }));
    serve(
      page(
        [
          review("completed", {
            latest: {
              process_state: "completed",
              verdict: "confirmed",
              reason: "e3_confirmed",
              sources: [],
              execution_ref: "run-e3-review-101-9999999999999999",
              at: "2026-12-01T01:05:00Z",
            },
          }),
        ],
        {
          access_class: {
            class: "anonymous_open",
            direct_object_reference: false,
            source: "program",
            read_direction: {
              direction: "declaration",
              owner_account_label: "tester-a",
              cross_account_label: "tester-b",
            },
          },
        },
      ),
    );
    render(<SelectedVerificationCard taskId="42" entryId="candidate-7" />);
    expect(
      await within(await screen.findByRole("region", { name: "선택 검증" })).findByText("확정 / 프로그램(E③)"),
    ).toBeInTheDocument();
    expect(within(card()).getByText("접근통제 분류 / 인증 없이 열림 — 재현 검증 판정")).toBeInTheDocument();
    expect(within(card()).queryByText(/비교한 계정 방향/)).toBeNull();
    expect(within(card()).queryByText(/BOLA/)).toBeNull();
  });

  it("분류 칸은 정해진 모양만 받는다(BFLA 에 IDOR 세부 표시 · 모르는 분류 · 덧붙은 칸이면 응답을 버림)", () => {
    expect(parseVerificationPage(page(), "42", "7").access_class).toBeNull();
    expect(
      parseVerificationPage(
        page([], { access_class: { class: "bola", direct_object_reference: false, source: "candidate" } }),
        "42",
        "7",
      ).access_class,
    ).toEqual({ class: "bola", directObjectReference: false, source: "candidate" });
    const declared = { direction: "declaration", owner_account_label: "tester-a", cross_account_label: "tester-b" };
    expect(
      parseVerificationPage(
        page([], {
          access_class: { class: "bola", direct_object_reference: true, source: "program", read_direction: declared },
        }),
        "42",
        "7",
      ).access_class,
    ).toEqual({
      class: "bola",
      directObjectReference: true,
      source: "program",
      readDirection: { direction: "declaration", owner: "tester-a", cross: "tester-b" },
    });
    // 역할을 바꾼 비교(후보 162): roles_swapped 는 있을 때 늘 true 이고, 라벨은 바꾼 뒤 짝이다
    expect(
      parseVerificationPage(
        page([], {
          access_class: {
            class: "bola",
            direct_object_reference: true,
            source: "program",
            read_direction: {
              ...declared,
              owner_account_label: "tester-b",
              cross_account_label: "tester-a",
              roles_swapped: true,
            },
          },
        }),
        "42",
        "7",
      ).access_class?.readDirection,
    ).toEqual({ direction: "declaration", owner: "tester-b", cross: "tester-a", rolesSwapped: true });
    const program = { class: "bola", direct_object_reference: true, source: "program" };
    for (const bad of [
      { class: "bfla", direct_object_reference: true, source: "program" },
      { class: "idor", direct_object_reference: true, source: "program" },
      { class: "bola", direct_object_reference: "true", source: "program" },
      { class: "bola", direct_object_reference: true, source: "model" },
      { ...program, cwe: "CWE-639" },
      "bola",
      // 비교 방향(결정안 §1): 닫힌 값 · 라벨 모양 · 서로 다른 두 계정 · 프로그램 출처 BOLA 에만 · 덧붙은 칸 없음
      { ...program, read_direction: { ...declared, direction: "guess" } },
      { ...program, read_direction: { ...declared, cross_account_label: "tester-a" } },
      { ...program, read_direction: { ...declared, owner_account_label: "Tester A" } },
      { ...program, read_direction: { ...declared, extra: 1 } },
      { ...program, read_direction: { ...declared, roles_swapped: false } },
      { ...program, read_direction: { ...declared, roles_swapped: "true" } },
      { ...program, read_direction: null },
      { ...program, source: "candidate", read_direction: declared },
      { class: "bfla", direct_object_reference: false, source: "program", read_direction: declared },
    ])
      expect(() => parseVerificationPage(page([], { access_class: bad }), "42", "7")).toThrow();
  });

  // 보이는 분류(결정안 unauthenticated-owner-data-decision §3 · §7): 보고서 시험(report/access_class_shown_test.go)과 같은 기대 표를
  // 읽는다. 서버가 인증 없이 열림 판정의 분류를 anonymous_open 으로 주면 화면도 BOLA 로 부르지 않는다.
  it("보이는 분류 기대 표: 인증 없이 열림은 BOLA 가 아닌 딱지로 보인다(보고서와 같은 문구)", () => {
    const table = JSON.parse(
      readFileSync(resolve(process.cwd(), "../report/testdata/access_class_shown.json"), "utf8"),
    ) as {
      anonymous_reason: string;
      bola_labels: string[];
      cases: {
        name: string;
        oracle_reasons: string[];
        shown: { class: string; direct_object_reference: boolean; source: string };
        text: string;
      }[];
    };
    expect(ACCESS_ORACLE_REASON_CODES).toContain(table.anonymous_reason);
    expect(isKnownVerdictReason(table.anonymous_reason)).toBe(true);
    const declared = { direction: "declaration", owner_account_label: "tester-a", cross_account_label: "tester-b" };
    expect(table.cases.length).toBeGreaterThan(0);
    for (const c of table.cases) {
      const anonymous = c.oracle_reasons.includes(table.anonymous_reason);
      expect(c.shown.class === "anonymous_open", c.name).toBe(anonymous);
      const withDirection = c.shown.class !== "bfla" ? { read_direction: declared } : {};
      const parsed = parseVerificationPage(
        page([], { access_class: { ...c.shown, ...withDirection } }),
        "42",
        "7",
      ).access_class;
      expect(parsed, c.name).not.toBeNull();
      if (parsed) {
        // 화면은 가운뎃점 대신 '/'(사용자 12/14), 내려받는 보고서는 그대로라 구분자만 바꿔 같은 글인지 본다
        expect(accessClassText(parsed), c.name).toBe(c.text.replaceAll("\u00B7", "/"));
        // 비교 방향: 파서는 받되 인증 없이 열림은 화면에 그리지 않는다(#1218 재상님 확정, 보고서 AccessDirectionText 와 같음)
        if (c.shown.class !== "bfla") expect(parsed.readDirection, c.name).toBeDefined();
        expect(accessDirectionShown(parsed) === undefined, c.name).toBe(c.shown.class !== "bola");
      }
      if (anonymous) for (const label of table.bola_labels) expect(c.text, c.name).not.toContain(label);
    }
    for (const bad of [
      // 인증 없이 열림에는 직접 객체 참조 세부 표시가 없고, 비교 방향은 프로그램 출처에만 있다
      { class: "anonymous_open", direct_object_reference: true, source: "program" },
      { class: "anonymous_open", direct_object_reference: false, source: "candidate", read_direction: declared },
    ])
      expect(() => parseVerificationPage(page([], { access_class: bad }), "42", "7")).toThrow();
  });

  // 현재 판정 근거 시도(selected-access-review §6, 서버 access_decisive_id) — #1103 이경준 리뷰
  const decided = (id: string, verdict: string, reason: string) =>
    review("completed", {
      id,
      latest: { process_state: "completed", verdict, reason, sources: [], at: "2026-12-01T01:05:00Z" },
    });

  it("최근 재선택이 대상을 다시 보지 못하고 끝나면, 현재 판정은 이전 확정 그대로라고 말하고 이력에 근거 딱지를 붙인다", async () => {
    vi.mocked(getCandidateAccessPolicy).mockResolvedValue(objectPolicy({ status: "policy_available" }));
    // B 거부 뒤 신원 재확인 실패도 대상을 다시 본 것이 아니다. 그 이유가 최근 시도 사유로 보인다(#1103 리뷰 2026-12-05)
    for (const reason of ["e3_not_run", "e3_recheck_session_expired", "e3_recheck_unverified"]) {
      serve(
        page([decided("101", "confirmed", "e3_confirmed"), decided("102", "insufficient", reason)], {
          access_decisive_id: "101",
        }),
      );
      const view = render(<SelectedVerificationCard taskId="42" entryId="candidate-7" />);
      const region = await screen.findByRole("region", { name: "선택 검증" });
      expect(
        await within(region).findByText(
          /^현재 판정은 이전 재현 검증\(.* \/ 확정 \/ 프로그램\(E③\)\) 그대로예요 — .*바꾸지 않았어요\.$/,
        ),
      ).toBeInTheDocument();
      expect(within(region).getByText(REASON_TEXT[reason])).toBeInTheDocument();
      // 이력: 후속 검토 줄은 프로그램 판정 글 하나만, 근거 시도에 딱지
      const hist = within(region).getByText("이전 검증 1건").closest("details") as HTMLElement;
      expect(within(hist).getByText("현재 판정 근거")).toBeInTheDocument();
      expect(within(hist).getByText("확정 / 프로그램(E③)")).toBeInTheDocument();
      expect(within(hist).queryByText(VERDICT_TEXT.insufficient)).toBeNull();
      view.unmount();
    }
  });

  it("새 선택이 진행 중이면 끝나기 전까지 이전 판정 그대로, 근거가 최근 시도거나 칸이 없으면 덧붙이지 않는다", async () => {
    vi.mocked(getCandidateAccessPolicy).mockResolvedValue(objectPolicy({ status: "policy_available" }));
    serve(
      page([decided("101", "negative", "e3_allowed"), review("running", { id: "102" })], { access_decisive_id: "101" }),
    );
    let view = render(<SelectedVerificationCard taskId="42" entryId="candidate-7" />);
    expect(
      await screen.findByText(
        /^이번 검증이 끝나기 전까지 현재 판정은 이전 재현 검증\(.* \/ 정책상 허용 \/ 프로그램\(E③\)\) 그대로예요\.$/,
      ),
    ).toBeInTheDocument();
    view.unmount();

    // 근거 시도가 이 쪽 이력에 없으면(앞 쪽) 시각 · 판정 없이
    serve(page([review("requested", { id: "102" })], { access_decisive_id: "90" }));
    view = render(<SelectedVerificationCard taskId="42" entryId="candidate-7" />);
    expect(
      await screen.findByText("이번 검증이 끝나기 전까지 현재 판정은 이전 재현 검증 그대로예요."),
    ).toBeInTheDocument();
    view.unmount();

    for (const p of [
      page([decided("101", "confirmed", "e3_confirmed"), decided("102", "insufficient", "e3_access_denied")], {
        access_decisive_id: "102",
      }),
      page([decided("101", "confirmed", "e3_confirmed"), decided("102", "insufficient", "e3_not_run")]),
    ]) {
      serve(p);
      view = render(<SelectedVerificationCard taskId="42" entryId="candidate-7" />);
      await within(await screen.findByRole("region", { name: "선택 검증" })).findByText("이전 검증 1건");
      expect(screen.queryByText(/그대로예요/)).toBeNull();
      view.unmount();
    }
  });

  it("근거 시도 ID는 양의 정수 문자열만, 이 쪽에 있으면 끝난 후속 검토만 받는다", () => {
    expect(parseVerificationPage(page(), "42", "7").access_decisive_id).toBeNull();
    expect(
      parseVerificationPage(
        page([decided("101", "confirmed", "e3_confirmed")], { access_decisive_id: "101" }),
        "42",
        "7",
      ).access_decisive_id,
    ).toBe("101");
    // 앞 쪽(이 쪽에 없음)은 그대로
    expect(parseVerificationPage(page([], { access_decisive_id: "9" }), "42", "7").access_decisive_id).toBe("9");
    for (const bad of [101, "0", "01", "abc", null, ""])
      expect(() => parseVerificationPage(page([], { access_decisive_id: bad }), "42", "7")).toThrow();
    // 진행 중 후속 검토 · 모델 검증을 근거로 가리키면 계약 밖
    expect(() =>
      parseVerificationPage(page([review("running", { id: "101" })], { access_decisive_id: "101" }), "42", "7"),
    ).toThrow();
    expect(() =>
      parseVerificationPage(
        page([verification("model_supported", { id: "101" })], { access_decisive_id: "101" }),
        "42",
        "7",
      ),
    ).toThrow();
  });

  // 완료 결과(결정안 §5): 실제 송신 · 비교 조회 관찰 여부와 오라클 · 제품 사유
  const sentOnly = {
    oracle_value: "undecidable",
    target_observed: false,
    target_sent: true,
    oracle_reasons: ["read_subjects_member_verified", "object_ownership_unverified"],
    product_reasons: [],
  };
  const withResult = (id: string, verdict: string, reason: string, result: Record<string, unknown>) =>
    review("completed", {
      id,
      latest: {
        process_state: "completed",
        verdict,
        reason,
        sources: [],
        at: "2026-12-01T01:05:00Z",
        access_result: result,
      },
    });

  it("보냈지만 비교 조회까지 가지 못한 판단 불가는 앞선 확정을 덮지 않고, 실제 사유를 보인다(결정안 §5)", async () => {
    vi.mocked(getCandidateAccessPolicy).mockResolvedValue(objectPolicy({ status: "policy_available" }));
    serve(
      page(
        [decided("101", "confirmed", "e3_confirmed"), withResult("102", "insufficient", "e3_undecidable", sentOnly)],
        { access_decisive_id: "101" },
      ),
    );
    render(<SelectedVerificationCard taskId="42" entryId="candidate-7" />);
    const region = await screen.findByRole("region", { name: "선택 검증" });
    expect(
      await within(region).findByText(
        /^현재 판정은 이전 재현 검증\(.* \/ 확정 \/ 프로그램\(E③\)\) 그대로예요 — 이번 시도는 비교 조회까지 관찰한 결과가 없어 판정을 바꾸지 않았어요\.$/,
      ),
    ).toBeInTheDocument();
    expect(
      within(region).getByText(
        "재현 검증 근거: 요청을 보냈지만 비교 조회까지 가지 못함 / 두 일반 회원 신원 확인 / 역할 진술 일치 (read_subjects_member_verified) / 대상 응답으로 소유 회원의 객체임을 확인하지 못함 (object_ownership_unverified)",
      ),
    ).toBeInTheDocument();
  });

  it("송신 0 · 관찰한 완료 결과도 같은 글로, 이력 줄에도 붙는다", async () => {
    vi.mocked(getCandidateAccessPolicy).mockResolvedValue(objectPolicy({ status: "policy_available" }));
    serve(
      page(
        [
          withResult("101", "confirmed", "e3_confirmed", {
            oracle_value: "confirmed",
            target_observed: true,
            target_sent: true,
            oracle_reasons: ["policy_deny_resolved"],
            product_reasons: [],
          }),
          withResult("102", "insufficient", "e3_not_run", {
            oracle_value: "undecidable",
            target_observed: false,
            target_sent: false,
            oracle_reasons: [],
            product_reasons: ["product_write_record_unavailable"],
          }),
        ],
        { access_decisive_id: "101" },
      ),
    );
    render(<SelectedVerificationCard taskId="42" entryId="candidate-7" />);
    const region = await screen.findByRole("region", { name: "선택 검증" });
    expect(
      await within(region).findByText(
        "재현 검증 근거: 대상에 요청을 보내지 못함 / 쓰기 기록을 남기지 못해 보내지 않음 (product_write_record_unavailable)",
      ),
    ).toBeInTheDocument();
    const hist = within(region).getByText("이전 검증 1건").closest("details") as HTMLElement;
    expect(
      within(hist).getByText(/— 비교 조회까지 관찰함 \/ 다른 계정은 볼 수 없어야 함 \(policy_deny_resolved\)$/),
    ).toBeInTheDocument();
  });

  it("완료 결과는 닫힌 모양만 받는다(e3/v1 완료에서만 · 덧붙은 칸 · 관찰했는데 송신 없음 · 모르는 · 칸이 틀린 · 겹친 사유면 버림)", () => {
    const parsed = parseVerificationPage(
      page([withResult("101", "insufficient", "e3_undecidable", sentOnly)]),
      "42",
      "7",
    );
    expect(parsed.verifications[0].latest.accessResult).toEqual({
      oracleValue: "undecidable",
      targetObserved: false,
      targetSent: true,
      oracleReasons: ["read_subjects_member_verified", "object_ownership_unverified"],
      productReasons: [],
    });
    expect(
      parseVerificationPage(
        page([withResult("101", "insufficient", "e3_undecidable", { ...sentOnly, oracle_value: "suspected" })]),
        "42",
        "7",
      ).verifications[0].latest.accessResult?.oracleValue,
    ).toBe("suspected");
    expect(
      parseVerificationPage(page([decided("101", "confirmed", "e3_confirmed")]), "42", "7").verifications[0].latest
        .accessResult,
    ).toBeNull();
    for (const bad of [
      { ...sentOnly, extra: 1 },
      { ...sentOnly, oracle_value: "maybe" },
      { ...sentOnly, target_observed: true, target_sent: false },
      { ...sentOnly, oracle_reasons: ["made_up"] },
      { ...sentOnly, oracle_reasons: ["binding_invalid"] },
      { ...sentOnly, oracle_reasons: ["product_request_timeout"] },
      { ...sentOnly, product_reasons: ["object_ownership_unverified"] },
      { ...sentOnly, oracle_reasons: ["data_unverifiable", "data_unverifiable"] },
      { ...sentOnly, oracle_reasons: "data_unverifiable" },
      { ...sentOnly, target_sent: false },
    ])
      expect(() =>
        parseVerificationPage(page([withResult("101", "insufficient", "e3_undecidable", bad)]), "42", "7"),
      ).toThrow();
    expect(() =>
      parseVerificationPage(page([withResult("101", "confirmed", "e3_confirmed", sentOnly)]), "42", "7"),
    ).toThrow();
    // 완료가 아닌 시도 · 모델 검증에 붙어 오면 계약 밖
    expect(() =>
      parseVerificationPage(
        page([
          review("running", {
            latest: { process_state: "running", reason: "execution_started", sources: [], access_result: sentOnly },
          }),
        ]),
        "42",
        "7",
      ),
    ).toThrow();
    expect(() =>
      parseVerificationPage(
        page([withResult("101", "insufficient", "e3_undecidable", sentOnly)].map((r) => ({ ...r, method: "llm/v1" }))),
        "42",
        "7",
      ),
    ).toThrow();
    // 비교 조회를 관찰하지 못한 완료를 근거 시도로 가리키면 계약 밖
    expect(() =>
      parseVerificationPage(
        page([withResult("101", "insufficient", "e3_undecidable", sentOnly)], { access_decisive_id: "101" }),
        "42",
        "7",
      ),
    ).toThrow();
  });

  it("보고서와 웹이 받는 후속 검토 사유 어휘가 같고 모두 화면 문구가 있다(report/access_result.go)", () => {
    const go = goText("report/access_result.go");
    const codes = [...go.matchAll(/^\t"([a-z][a-z0-9_]*)":\s+"/gm)].map((m) => m[1]);
    expect(codes.length).toBeGreaterThan(60);
    expect(codes.filter((c) => !isKnownVerdictReason(c))).toEqual([]);
    expect([...ACCESS_ORACLE_REASON_CODES, ...ACCESS_PRODUCT_REASON_CODES].sort()).toEqual(codes.sort());
  });
});
