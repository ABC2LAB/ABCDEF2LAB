// 점검 진행 승인 요청 칸(사용자 11/25): 대기 요청은 먼저 온 하나만 펼쳐 보이고, 승인 · 거부하면 다음 요청이 같은 자리에 뜬다.
// 처리된 요청은 가운데에 남지 않고 머리 [요청 완료 n]으로 넘어간다.

import "@testing-library/jest-dom/vitest";
import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";

import type { RequestApproval } from "@/lib/diagnosis/request-approvals";

import type { SavedApproval } from "../live/savedApprovals";
import {
  APPROVAL_CLOSED_REASON_TEXT,
  ApprovalFacts,
  ApprovalHistory,
  ApprovalQueue,
  type Approvals,
  approvalTagText,
  precheck,
} from "../views/live/approvals";
import { SavedApprovalHistory } from "../views/live/savedApprovals";

afterEach(cleanup);

const row = (n: number, state: RequestApproval["state"] = "pending"): RequestApproval =>
  ({
    id: `ap-${n}`,
    task_id: 42,
    run_ref: "run-1",
    intent_id: 1,
    call_ref: `call-${n}`,
    attempt_id: `attempt-${n}`,
    policy_revision: "rev-1",
    account_ref: "a",
    session_ref: "s",
    request_sha256: "d".repeat(64),
    method: "POST",
    target_origin: "https://target.example",
    path: `/api/items/${n}`,
    input_preview: {},
    body_bytes: 19,
    created_at: `2026-11-11T01:00:0${n}Z`,
    expires_at: "2099-01-01T00:00:00Z",
    state,
    consumed: false,
    execution_state: "not_sent",
    live: state === "pending",
    can_decide: state === "pending",
  }) as RequestApproval;

const approvals = (rows: RequestApproval[]) =>
  ({ rows, busy: null, canDecide: () => true, decide: vi.fn() }) as unknown as Approvals;

const queue = (rows: RequestApproval[]) => (
  <ApprovalQueue a={approvals(rows)} planTitle={() => "계획"} doneShown={false} onShowDone={() => undefined} />
);

it("대기 요청은 먼저 온 하나만 펼쳐 보이고, 처리하면 다음 요청이 같은 자리에 뜬다", () => {
  const { rerender } = render(queue([row(3), row(1), row(2)]));
  const sec = () => screen.getByRole("region", { name: "승인 요청" });
  expect(within(sec()).getByText("대기 3")).toBeInTheDocument();
  expect(within(sec()).getAllByRole("listitem")).toHaveLength(1);
  expect(within(sec()).getByText("/api/items/1")).toBeInTheDocument();
  expect(within(sec()).getByRole("button", { name: /\/api\/items\/1/ })).toHaveAttribute("aria-expanded", "true");
  expect(within(sec()).getByRole("button", { name: "승인" })).toBeInTheDocument();
  // 첫 요청을 승인하면 다음(/api/items/2)이 같은 자리에, 처리된 것은 [요청 완료 1]로
  rerender(queue([row(3), row(1, "allowed"), row(2)]));
  expect(within(sec()).getByText("대기 2")).toBeInTheDocument();
  expect(within(sec()).getAllByRole("listitem")).toHaveLength(1);
  expect(within(sec()).getByText("/api/items/2")).toBeInTheDocument();
  expect(within(sec()).queryByText("/api/items/1")).toBeNull();
  expect(within(sec()).getByRole("button", { name: "요청 완료 1" })).toBeInTheDocument();
  // 다음도 처음부터 펼쳐져 있다
  expect(within(sec()).getByRole("button", { name: /\/api\/items\/2/ })).toHaveAttribute("aria-expanded", "true");
});

it("대기 카드는 보낼 요청 밑에 승인, 거부 버튼만 둔다(사용자 12/15)", () => {
  render(queue([row(1)]));
  const card = document.getElementById("apq-ap-1") as HTMLElement;
  for (const gone of ["상태", "승인 대기", "본문 크기", "19 bytes", "승인 만료", "실제 attempt", "attempt-1"])
    expect(within(card).queryByText(gone)).toBeNull();
  expect(within(card).queryByText(/일시정지로 연장하지 않음|not_sent/)).toBeNull();
  expect(
    within(card)
      .getAllByRole("button")
      .map((b) => b.textContent),
  ).toEqual(["승인", "거부"]);
  // attempt 는 글로 안 보여도 줄에 남아 브라우저 인수 대본이 그 줄의 버튼을 찾는다
  expect(card.closest("li")).toHaveAttribute("data-attempt", "attempt-1");
});

it("요청 완료 거르기: 승인 / 거부는 0건이어도 두고, 누르면 빈 안내, 다시 누르면 전체(사용자 12/15)", () => {
  render(
    <ApprovalHistory a={approvals([row(1, "cancelled"), row(2, "cancelled"), row(3)])} planTitle={() => "계획"} />,
  );
  const fil = screen.getByRole("group", { name: "결과로 거르기" });
  expect(
    within(fil)
      .getAllByRole("button")
      .map((b) => b.textContent),
  ).toEqual(["승인 0", "거부 0", "취소 2"]);
  const list = () => screen.queryByRole("list", { name: "요청 완료" });
  expect(within(list() as HTMLElement).getAllByRole("listitem")).toHaveLength(2);
  fireEvent.click(within(fil).getByRole("button", { name: "승인 0" }));
  expect(screen.getByText("승인한 요청이 없습니다.")).toBeInTheDocument();
  expect(list()).toBeNull();
  fireEvent.click(within(fil).getByRole("button", { name: "승인 0" }));
  expect(within(list() as HTMLElement).getAllByRole("listitem")).toHaveLength(2);
  fireEvent.click(within(fil).getByRole("button", { name: "거부 0" }));
  expect(screen.getByText("거부한 요청이 없습니다.")).toBeInTheDocument();
});

it("끝난 점검 승인 기록도 승인 / 거부 거르기를 0건이어도 두고, 누르면 빈 안내(사용자 12/15)", () => {
  const expired = (n: number): SavedApproval => ({
    id: String(n).repeat(32),
    attempt_ref: String(n).repeat(32),
    method: "POST",
    state: "expired",
    execution_state: "not_sent",
    created_at: `2026-11-11T01:00:0${n}Z`,
    expires_at: "2026-11-11T01:10:00Z",
  });
  render(<SavedApprovalHistory rows={[expired(1), expired(2)]} task="42" />);
  const fil = screen.getByRole("group", { name: "결과로 거르기" });
  expect(
    within(fil)
      .getAllByRole("button")
      .map((b) => b.textContent),
  ).toEqual(["승인 0", "거부 0", "만료 2"]);
  fireEvent.click(within(fil).getByRole("button", { name: "승인 0" }));
  expect(screen.getByText("승인한 요청이 없습니다.")).toBeInTheDocument();
  fireEvent.click(within(fil).getByRole("button", { name: "승인 0" }));
  expect(screen.queryByText("승인한 요청이 없습니다.")).toBeNull();
  expect(within(screen.getByRole("list", { name: "승인 기록" })).getAllByRole("listitem")).toHaveLength(2);
});

it("닫힌 까닭(closed_reason, #953): 줄 상태 글 · 승인 정보 · 결정 직전 안내에 서버 까닭을 붙인다", () => {
  const cancelled: RequestApproval = { ...row(1, "cancelled"), closed_reason: "model_stage_closed" };
  const expired: RequestApproval = { ...row(2, "expired"), closed_reason: "approval_expired" };
  expect(approvalTagText(cancelled)).toBe("취소 / 모델 단계 마감");
  expect(approvalTagText({ ...cancelled, closed_reason: "operator_stopped" })).toBe("취소 / 운영자 종료");
  // 만료는 '만료'가 곧 까닭이라 붙이지 않고, 이전 서버(칸 없음)는 상태만
  expect(approvalTagText(expired)).toBe("만료");
  expect(approvalTagText(row(3, "cancelled"))).toBe("취소");

  render(<ApprovalFacts row={cancelled} />);
  expect(screen.getByText("닫힌 까닭")).toBeInTheDocument();
  expect(screen.getByText(APPROVAL_CLOSED_REASON_TEXT.model_stage_closed)).toBeInTheDocument();
  expect(APPROVAL_CLOSED_REASON_TEXT.model_stage_closed).toContain("다른 요청이 취소한 것이 아닙니다");
  cleanup();
  render(<ApprovalFacts row={row(4, "cancelled")} />);
  expect(screen.queryByText("닫힌 까닭")).not.toBeInTheDocument();

  expect(precheck(row(1), cancelled)).toBe(
    `취소돼 닫힌 요청입니다. ${APPROVAL_CLOSED_REASON_TEXT.model_stage_closed} 결정을 보내지 않았습니다.`,
  );
  expect(precheck(row(3), row(3, "cancelled"))).toBe("취소돼 닫힌 요청입니다. 결정을 보내지 않았습니다.");
  expect(precheck(row(2), expired)).toBe("승인 기한이 지나 닫힌 요청입니다. 결정을 보내지 않았습니다.");
});
