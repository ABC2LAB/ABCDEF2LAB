import "@testing-library/jest-dom/vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

vi.mock("@/lib/diagnosis/api", async () => {
  const real = await vi.importActual<typeof import("@/lib/diagnosis/api")>("@/lib/diagnosis/api");
  return { ...real, apiFetch: vi.fn() };
});

import { ApiError, apiFetch } from "@/lib/diagnosis/api";

import { AccessPolicyShapeError, parseCandidateAccessPolicy } from "../live/accessPolicy";
import { AccessPolicyBox } from "../views/live/AccessPolicyBox";

const api = vi.mocked(apiFetch);
afterEach(() => {
  api.mockReset();
  cleanup();
});

const DIGEST = "d".repeat(64);
const needed = () => ({
  format: "jindo.candidate-access-policy/v1",
  candidate_id: 7,
  evidence_digest: DIGEST,
  status: "policy_needed",
  kind: "object",
  observation: {
    method: "GET",
    path: "/api/Orders/5",
    template: "/api/Orders/{id}",
    auth_context: "cookie",
    account_label: "tester-b",
    account_role: "member",
    status_code: 200,
  },
  policy: null,
  verification_ready: false,
  missing: ["policy_unresolved", "followup_review_not_available"],
});
const available = (choice = "owner_only", reused = false) => ({
  ...needed(),
  status: "policy_available",
  policy: {
    id: `ap-${"1".repeat(32)}`,
    digest: "e".repeat(64),
    choice,
    structured:
      choice === "public"
        ? { expected_access: "public", sharing: "not_applicable" }
        : { expected_access: "owner_only", sharing: "resolved_none" },
    stated_by: "ARTEX",
    stated_at: "2026-12-01T00:00:00Z",
    reused,
  },
  missing: ["followup_review_not_available"],
});

describe("권한 정책 확인 seam (access-policy-confirmation §6)", () => {
  it("서버 모양을 읽고 어긋나면 받지 않는다", () => {
    expect(parseCandidateAccessPolicy(needed()).observation?.template).toBe("/api/Orders/{id}");
    expect(parseCandidateAccessPolicy(available()).policy?.choice).toBe("owner_only");
    const bad: Array<Record<string, unknown>> = [
      { ...needed(), extra: true },
      { ...needed(), status: "confirmed" },
      { ...needed(), missing: ["vulnerable"] },
      { ...available(), status: "policy_needed" }, // 정책이 있는데 필요 상태
      { ...needed(), status: "policy_available" }, // 정책 없이 확인됨
      { ...available("admin_only") }, // object 종류에 기능 선택지
      { ...available("unknown") }, // 모름인데 확인됨
      { ...needed(), kind: undefined }, // 접근통제 후보인데 종류 없음
      { ...needed(), observation: { ...needed().observation, role_reconfirm_required: "false" } },
      { ...available(), policy: { ...available().policy, reused: "false" } },
      {
        ...available(),
        policy: { ...available().policy, structured: { expected_access: "public", sharing: "not_applicable" } },
      },
      { ...needed(), verification_ready: true }, // 정책이 없는데 실행 준비됨
      { ...available(), verification_ready: true, missing: ["declaration_missing"] },
      { ...available(), verification_ready: true, observation: null, missing: [] },
    ];
    for (const b of bad) expect(() => parseCandidateAccessPolicy(b)).toThrow(AccessPolicyShapeError);
  });

  it("상자: 실제 관찰을 먼저 보이고 선택지로 답하면 POST 하나만 보낸다(송신 · 확정 없음)", async () => {
    api.mockResolvedValueOnce(needed() as never);
    render(<AccessPolicyBox task="9" entryId="candidate-7" />);
    const box = await screen.findByRole("region", { name: "권한 정책 확인" });
    expect(within(box).getByText("정책 확인 필요")).toBeInTheDocument();
    expect(within(box).getByText("GET /api/Orders/5")).toBeInTheDocument();
    expect(within(box).getByText(/tester-b\(일반 사용자\) 세션/)).toBeInTheDocument();
    expect(
      within(box).getByText("이 GET /api/Orders/{id} 객체는 정상적으로 누가 볼 수 있어야 하나요?"),
    ).toBeInTheDocument();
    api.mockResolvedValueOnce(available() as never);
    fireEvent.change(within(box).getByLabelText("정책 메모(선택)"), { target: { value: "주문은 본인만" } });
    fireEvent.click(within(box).getByRole("button", { name: "소유자만 볼 수 있습니다" }));
    await waitFor(() => expect(within(box).getByText("정책 확인됨")).toBeInTheDocument());
    expect(api).toHaveBeenLastCalledWith(
      "/api/tasks/9/candidates/7/access-policy",
      expect.objectContaining({
        method: "POST",
        body: JSON.stringify({ evidence_digest: DIGEST, choice: "owner_only", note: "주문은 본인만" }),
      }),
    );
    expect(api).toHaveBeenCalledTimes(2);
    expect(box.textContent).not.toMatch(/확정됨|취약점 있음/);
  });

  it("정책 바꾸기는 지금 정책 id 를 supersedes 로 싣는다", async () => {
    api.mockResolvedValueOnce(available("owner_only", true) as never);
    render(<AccessPolicyBox task="9" entryId="candidate-7" />);
    const box = await screen.findByRole("region", { name: "권한 정책 확인" });
    expect(within(box).getByText(/이전에 확인한 같은 범위의 정책을 다시 씀/)).toBeInTheDocument();
    fireEvent.click(within(box).getByRole("button", { name: "정책 바꾸기" }));
    api.mockResolvedValueOnce({
      ...available("public"),
      policy: { ...available("public").policy, supersedes: `ap-${"1".repeat(32)}` },
    } as never);
    fireEvent.click(within(box).getByRole("button", { name: "누구나 볼 수 있는 정보입니다" }));
    await waitFor(() =>
      expect(api).toHaveBeenLastCalledWith(
        "/api/tasks/9/candidates/7/access-policy",
        expect.objectContaining({
          body: JSON.stringify({ evidence_digest: DIGEST, choice: "public", supersedes: `ap-${"1".repeat(32)}` }),
        }),
      ),
    );
  });

  it("접근통제 후보가 아니거나 경로가 없는 서버(404)면 상자를 두지 않는다", async () => {
    api.mockResolvedValueOnce({
      ...needed(),
      status: "not_access_control",
      kind: undefined,
      observation: null,
      missing: [],
    } as never);
    const { container, unmount } = render(<AccessPolicyBox task="9" entryId="candidate-7" />);
    await waitFor(() => expect(api).toHaveBeenCalled());
    expect(container.textContent).toBe("");
    unmount();
    api.mockRejectedValueOnce(new ApiError(404, "not found"));
    const second = render(<AccessPolicyBox task="9" entryId="candidate-8" />);
    await waitFor(() => expect(api).toHaveBeenCalledTimes(2));
    expect(second.container.textContent).toBe("");
  });
});
