import "@testing-library/jest-dom/vitest";

import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import { ApiError, apiFetch } from "@/lib/diagnosis/api";
import { running } from "@/lib/diagnosis/diagnosis-url-fixtures";
import type { RequestApproval } from "@/lib/diagnosis/request-approvals";

import { resetUrl, useUrl } from "../live/urlDiagnosis";
import {
  ApprovalActions,
  ApprovalFacts,
  ApprovalRequestCode,
  NOT_SENT_TEXT,
  useRequestApprovals,
} from "../views/live/approvals";

vi.mock("@/lib/diagnosis/api", async (original) => ({
  ...(await original<typeof import("@/lib/diagnosis/api")>()),
  apiFetch: vi.fn(),
}));
const row = {
  id: "approval-owned",
  task_id: 42,
  run_ref: "owned-run",
  intent_id: 1,
  call_ref: "call-owned",
  attempt_id: "attempt-owned",
  policy_revision: "revision-owned",
  account_ref: "anonymous",
  session_ref: "anonymous-session",
  request_sha256: "a".repeat(64),
  method: "POST",
  target_origin: "https://owned.test",
  path: "/api/Users",
  input_preview: {},
  body_bytes: 24,
  created_at: "2026-11-10T00:00:00Z",
  expires_at: "2099-01-01T00:00:00Z",
  state: "pending",
  consumed: false,
  execution_state: "not_sent",
  live: true,
  can_decide: true,
};
const list = {
  approvals: [row],
  run: {
    run_ref: "owned-run",
    phase: "running",
    outcome: "",
    stop_requested: false,
    context_cancelled: false,
    drain_complete: false,
    closure_failed: false,
  },
};
beforeEach(() => {
  vi.resetAllMocks();
  resetUrl();
  useUrl.setState({ job: { ...running, task_id: "42" }, verified: true });
  vi.mocked(apiFetch).mockImplementation(async (path, init) => {
    if (init?.method === "POST")
      return { ...row, state: JSON.parse(String(init.body)).decision === "allow" ? "allowed" : "denied" };
    if (String(path).endsWith(row.id)) return row;
    return list;
  });
});
afterEach(cleanup);
/** 화면들이 쓰는 그대로: 승인 훅 + 이 요청 승인 · 거부 버튼 + 목록 다시 조회. */
function Harness() {
  const a = useRequestApprovals("42", true);
  const pending = a.pending[0];
  return (
    <>
      {pending ? <ApprovalActions a={a} row={pending} /> : null}
      <button type="button" onClick={a.poll.reload}>
        승인 목록 다시 조회
      </button>
    </>
  );
}
async function mount() {
  render(<Harness />);
  const button = await screen.findByRole("button", { name: "이 요청 승인" });
  await waitFor(() => expect(button).toBeEnabled());
  return button;
}
it.each(["allow", "deny"])("rechecks exact approval fingerprint before %s and never retries POST", async (decision) => {
  await mount();
  fireEvent.click(screen.getByRole("button", { name: decision === "allow" ? "이 요청 승인" : "거부" }));
  await waitFor(() => expect(vi.mocked(apiFetch).mock.calls.some(([, i]) => i?.method === "POST")).toBe(true));
  const calls = vi.mocked(apiFetch).mock.calls,
    index = calls.findIndex(([, i]) => i?.method === "POST");
  expect(String(calls[index - 1][0])).toContain(row.id);
  expect(JSON.parse(String(calls[index][1]?.body))).toEqual({ decision, request_sha256: row.request_sha256 });
  expect(calls[index][2]).toBe(false);
});
const posts = () => vi.mocked(apiFetch).mock.calls.filter(([, i]) => i?.method === "POST");

it.each(["run_ref", "attempt_id", "request_sha256"])("changed %s in fresh GET blocks decision", async (field) => {
  const button = await mount();
  vi.mocked(apiFetch).mockResolvedValueOnce({
    ...row,
    [field]: field === "request_sha256" ? "b".repeat(64) : "foreign",
  });
  fireEvent.click(button);
  // 보내지 않았으니 결과 불명이 아니라 '바뀌어 보내지 않음'이다(11/24 발견 2)
  expect((await screen.findByRole("status")).textContent).toBe(NOT_SENT_TEXT.changed);
  expect(screen.queryByText(/결정 결과 불명/)).toBeNull();
  expect(posts()).toHaveLength(0);
});

it.each([
  ["expired", { state: "expired", live: false, can_decide: false }, "승인 기한이 지나 닫힌 요청입니다"],
  ["cancelled", { state: "cancelled", live: false, can_decide: false }, "취소돼 닫힌 요청입니다"],
  ["allowed", { state: "allowed", live: false, can_decide: false }, "이미 승인된 요청입니다"],
  ["denied", { state: "denied", live: false, can_decide: false }, "이미 거부된 요청입니다"],
  ["pending but closed run", { live: false, can_decide: false }, "더 이상 결정할 수 없는 요청입니다"],
  ["pending, cannot decide", { can_decide: false }, "더 이상 결정할 수 없는 요청입니다"],
] as const)("already closed request (%s): says so, sends nothing, no result-unknown lock (11/24 발견 2)", async (_, over, text) => {
  const button = await mount();
  vi.mocked(apiFetch).mockResolvedValueOnce({ ...row, ...over });
  fireEvent.click(button);
  const status = await screen.findByRole("status");
  expect(status).toHaveTextContent(text);
  expect(status).toHaveTextContent("결정을 보내지 않았습니다");
  expect(status).not.toHaveTextContent("결정 결과를 확인하지 못했습니다");
  expect(screen.queryByText(/결정 결과 불명/)).toBeNull();
  expect(posts()).toHaveLength(0);
});

it("fresh GET failure: decision not sent, no result-unknown lock", async () => {
  const button = await mount();
  vi.mocked(apiFetch).mockRejectedValueOnce(new TypeError("owned read loss"));
  fireEvent.click(button);
  expect((await screen.findByRole("status")).textContent).toBe(NOT_SENT_TEXT.unread);
  expect(screen.queryByText(/결정 결과 불명/)).toBeNull();
  expect(posts()).toHaveLength(0);
  await waitFor(() => expect(button).toBeEnabled());
});

it("409 on decision: server refused (not applied) — says so and reloads, no result-unknown lock", async () => {
  const button = await mount();
  vi.mocked(apiFetch)
    .mockResolvedValueOnce(row)
    .mockRejectedValueOnce(new ApiError(409, "이미 결정되었거나 만료/취소된 요청입니다"));
  fireEvent.click(button);
  expect((await screen.findByRole("status")).textContent).toBe(NOT_SENT_TEXT.conflict);
  expect(screen.queryByText(/결정 결과 불명/)).toBeNull();
  expect(posts()).toHaveLength(1);
  // 목록을 다시 읽는다
  await waitFor(() =>
    expect(
      vi.mocked(apiFetch).mock.calls.filter(([p]) => !String(p).endsWith(row.id) && !String(p).endsWith("/decision"))
        .length,
    ).toBeGreaterThan(1),
  );
});
it.each([
  "terminal",
  "task",
  "uncertain",
  "paused",
])("state change %s while reading approval prevents POST", async (which) => {
  const button = await mount();
  let finish: (v: unknown) => void = () => undefined;
  vi.mocked(apiFetch).mockReturnValueOnce(
    new Promise((r) => {
      finish = r;
    }),
  );
  fireEvent.click(button);
  act(() => {
    if (which === "terminal") useUrl.setState({ job: { ...running, task_id: "42", state: "completed" } });
    if (which === "task") useUrl.setState({ job: { ...running, task_id: "99" } });
    if (which === "uncertain") useUrl.setState({ uncertain: true });
    if (which === "paused")
      useUrl.setState({
        flow: { task_id: "42", run_ref: "owned-run", paused: true } as NonNullable<
          ReturnType<typeof useUrl.getState>["flow"]
        >,
        flowVerified: true,
      });
  });
  await act(async () => finish(row));
  expect(vi.mocked(apiFetch).mock.calls.filter(([, i]) => i?.method === "POST")).toHaveLength(0);
});
it("lost decision response keeps resend disabled even after pending GET", async () => {
  const button = await mount();
  vi.mocked(apiFetch).mockResolvedValueOnce(row).mockRejectedValueOnce(new TypeError("owned response loss"));
  fireEvent.click(button);
  await screen.findByText(/결정 결과 불명/);
  fireEvent.click(screen.getByRole("button", { name: "승인 목록 다시 조회" }));
  await waitFor(() => expect(vi.mocked(apiFetch).mock.calls.filter(([, i]) => i?.method !== "POST").length).toBe(3));
  expect(button).toBeDisabled();
  fireEvent.click(button);
  expect(vi.mocked(apiFetch).mock.calls.filter(([, i]) => i?.method === "POST")).toHaveLength(1);
});

it("승인 미리보기는 서버가 준 경로 · 질의 · 본문 칸을 가리지 않고 모두 보이고 대상 · 크기 · 만료 · attempt 를 함께 보인다", () => {
  // 서버(approvalPreview, 2026-11-27 가림 걷기): 질의 · 본문 칸 전부, 긴 값은 앞부분과 잘린 바이트 수
  const shaped = {
    ...row,
    input_preview: {
      "query.mode": '["edit"]',
      "body.role": '"customer"',
      "body.password": '"seeded-pass-77"',
      "body.bio": `"${"가".repeat(84)}…(뒤 352바이트 잘림)`,
    },
  } as RequestApproval;
  render(
    <>
      <ApprovalRequestCode row={shaped} />
      <ApprovalFacts row={shaped} />
    </>,
  );
  expect(screen.getByText(/POST \/api\/Users/)).toHaveTextContent("대상: https://owned.test");
  expect(screen.getByText(/query\.mode: \["edit"\]/)).toBeInTheDocument();
  expect(screen.getByText(/body\.password: "seeded-pass-77"/)).toBeInTheDocument();
  expect(screen.getByText(/body\.bio: .*…\(뒤 352바이트 잘림\)/)).toBeInTheDocument();
  expect(screen.queryByRole("note")).toBeNull();
  expect(screen.getByText(/일시정지로 연장하지 않음$/)).toBeInTheDocument();
  // 시도 ID는 화면에 내지 않는다(사용자 12/15)
  expect(screen.queryByText("attempt-owned")).toBeNull();
  expect(screen.getByText("24 bytes")).toBeInTheDocument();
  expect(screen.queryByText(/원문 비공개/)).toBeNull();
});

it("질의 · 본문이 없는 요청은 빈 칸 안내만, 예전 승인 기록의 '표시 제한' 안내는 그대로 보인다", () => {
  const empty = { ...row, input_preview: {} } as RequestApproval;
  const { unmount } = render(<ApprovalRequestCode row={empty} />);
  expect(screen.getByText(/\(query \/ body 입력 없음\)/)).toBeInTheDocument();
  expect(screen.queryByText(/공개로 지정된/)).toBeNull();
  unmount();
  const limit = "호스트가 공개로 지정한 경로와 입력만 표시합니다. 비공개 입력/상태 변경 영향은 확인되지 않았습니다.";
  render(<ApprovalRequestCode row={{ ...row, input_preview: { "표시 제한": limit } } as RequestApproval} />);
  expect(screen.getByRole("note")).toHaveTextContent(`표시 제한: ${limit}`);
});
