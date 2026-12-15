import "@testing-library/jest-dom/vitest";

import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { readFileSync } from "node:fs";
import { join } from "node:path";

vi.mock("@/lib/diagnosis/api", async () => {
  const real = await vi.importActual<typeof import("@/lib/diagnosis/api")>("@/lib/diagnosis/api");
  return { ...real, apiFetch: vi.fn() };
});

import { ApiError, apiFetch } from "@/lib/diagnosis/api";

import { AccessPolicyShapeError, parseCandidateAccessPolicy } from "../live/accessPolicy";
import { AccessPolicyBox } from "../views/live/AccessPolicyBox";
import s from "../workbench.module.css";

const css = readFileSync(join(__dirname, "../workbench.module.css"), "utf8");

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

// 기능 수준(BFLA) 후보: 관리자 기능의 정확한 GET 경로(가변 조각 없음)
const fnNeeded = () => ({
  ...needed(),
  kind: "function",
  observation: { ...needed().observation, path: "/api/admin/users", template: "/api/admin/users" },
  missing: ["policy_unresolved"],
});
const fnAvailable = (readOnly: boolean) => ({
  ...fnNeeded(),
  status: "policy_available",
  policy: {
    id: `ap-${"2".repeat(32)}`,
    digest: "e".repeat(64),
    choice: "admin_only",
    ...(readOnly ? { read_only: true } : {}),
    structured: { member_access: "deny", exception: "resolved_none" },
    stated_by: "ARTEX",
    stated_at: "2026-12-01T00:00:00Z",
    reused: false,
  },
  verification_ready: readOnly,
  missing: readOnly ? [] : ["function_not_read_only"],
});

describe("권한 정책 확인 seam (access-policy-confirmation §6)", () => {
  it.each([
    ["call_shared", "같은 요청 근거 후보 여럿 / 원본 요청 못 정함"],
    ["claim_absent", "근거로 든 요청 없음"],
    ["response_failed", "응답 못 받음 또는 5xx"],
    ["account_unattributed", "성공(2xx) / 시험 계정 확인 못 함"],
  ])("원본 관찰을 못 고른 까닭(%s)이 있으면 '실제 관찰' 줄에 그 까닭을 보이고 상태는 검토 필요 그대로다(작업 73 A3)", async (gap, text) => {
    const unavailable = {
      ...needed(),
      status: "observation_unavailable",
      observation: null,
      missing: ["policy_unresolved", "followup_review_not_available"],
      observation_gap: gap,
    };
    expect(parseCandidateAccessPolicy(unavailable).observationGap).toBe(gap);
    // 까닭은 관찰 없음 상태에만, 정한 값으로만 붙는다
    expect(() => parseCandidateAccessPolicy({ ...unavailable, observation_gap: "other" })).toThrow(
      AccessPolicyShapeError,
    );
    expect(() => parseCandidateAccessPolicy({ ...unavailable, observation_gap: null })).toThrow(AccessPolicyShapeError);
    expect(() => parseCandidateAccessPolicy({ ...needed(), observation_gap: gap })).toThrow(AccessPolicyShapeError);
    expect(() => parseCandidateAccessPolicy({ ...unavailable, status: "cross_account_reference_absent" })).toThrow(
      AccessPolicyShapeError,
    );
    api.mockResolvedValueOnce(unavailable as never);
    render(<AccessPolicyBox task="9" entryId="candidate-113" />);
    const box = await screen.findByRole("region", { name: "권한 정책 확인" });
    expect(within(box).getByText("검토 필요")).toBeInTheDocument();
    expect(within(box).getByText("실제 관찰")).toBeInTheDocument();
    expect(box.textContent).toContain(text);
    expect(box.textContent).not.toMatch(/원본 관찰 못 찾음|정책 범위를 정할 수 없어/);
    expect(box.textContent).not.toMatch(/취약점 없음|오탐|접근 성공/);
  });

  it("까닭이 없는 관찰 없음은 지금 문구 그대로다", async () => {
    const unavailable = {
      ...needed(),
      status: "observation_unavailable",
      observation: null,
      missing: ["policy_unresolved", "followup_review_not_available"],
    };
    expect(parseCandidateAccessPolicy(unavailable).observationGap).toBeNull();
    api.mockResolvedValueOnce(unavailable as never);
    render(<AccessPolicyBox task="9" entryId="candidate-114" />);
    const box = await screen.findByRole("region", { name: "권한 정책 확인" });
    expect(box.textContent).toContain("원본 관찰 못 찾음");
    expect(box.textContent).not.toMatch(/정책 범위를 정할 수 없어/);
  });
  it("서버 모양을 읽고 어긋나면 받지 않는다", () => {
    expect(parseCandidateAccessPolicy(needed()).observation?.template).toBe("/api/Orders/{id}");
    expect(parseCandidateAccessPolicy(available()).policy?.choice).toBe("owner_only");
    // 모호한 접근통제 후보(작업 지시 §3.4)는 종류 없이만 받는다
    const ambiguous = { ...needed(), status: "kind_ambiguous", kind: undefined, observation: null, missing: [] };
    expect(parseCandidateAccessPolicy(ambiguous).status).toBe("kind_ambiguous");
    expect(() => parseCandidateAccessPolicy({ ...ambiguous, kind: "object" })).toThrow(AccessPolicyShapeError);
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
      // 조회 전용 진술은 기능 수준에만, 참일 때만 온다
      { ...available(), policy: { ...available().policy, read_only: true } },
      { ...fnAvailable(true), policy: { ...fnAvailable(true).policy, read_only: false } },
      // 기능 수준 준비 완료는 관리자만 · 조회 전용일 때만
      { ...fnAvailable(false), verification_ready: true, missing: [] },
      // 관리자 전용 데이터 위치(R4)는 기능 수준에만, 객체 칸 경로 모양만 온다
      { ...needed(), data_paths: ["users"] },
      { ...fnNeeded(), data_paths: ["users[]"] },
      { ...fnNeeded(), data_paths: "users" },
      { ...available(), policy: { ...available().policy, data_path: "users" } },
      { ...fnAvailable(true), policy: { ...fnAvailable(true).policy, data_path: "users list" } },
      { ...fnAvailable(true), policy: { ...fnAvailable(true).policy, data_path: "users..email" } },
      { ...fnAvailable(true), policy: { ...fnAvailable(true).policy, data_path: "users." } },
      { ...fnAvailable(true), policy: { ...fnAvailable(true).policy, data_path: 1 } },
      { ...fnAvailable(true), data_paths: ["users..email"] },
      { ...fnAvailable(true), policy: { ...fnAvailable(true).policy, data_path: "users" } },
    ];
    for (const b of bad) expect(() => parseCandidateAccessPolicy(b)).toThrow(AccessPolicyShapeError);
    const fn = parseCandidateAccessPolicy(fnAvailable(true));
    expect(fn.verificationReady).toBe(true);
    expect(fn.policy?.readOnly).toBe(true);
    expect(fn.dataPaths).toEqual([]);
    // 가변 조각 기능도 관찰한 구체 경로 그대로 비교할 수 있다(R4)
    const variable = {
      ...fnAvailable(true),
      observation: { ...fnAvailable(true).observation, path: "/api/admin/users/5", template: "/api/admin/users/{id}" },
    };
    expect(parseCandidateAccessPolicy(variable).verificationReady).toBe(true);
    const located = parseCandidateAccessPolicy({
      ...fnAvailable(true),
      data_paths: ["summary", "users"],
      policy: { ...fnAvailable(true).policy, data_path: "users" },
    });
    expect(located.dataPaths).toEqual(["summary", "users"]);
    expect(located.policy?.dataPath).toBe("users");
    expect(parseCandidateAccessPolicy(fnAvailable(false)).missing).toEqual(["function_not_read_only"]);
  });

  it("기능 후보: 조회 전용 확인 칸을 체크해 답하면 read_only 를 함께 보낸다(D1, 메서드로 추정하지 않음)", async () => {
    api.mockResolvedValueOnce(fnNeeded() as never);
    render(<AccessPolicyBox task="9" entryId="candidate-7" />);
    const box = await screen.findByRole("region", { name: "권한 정책 확인" });
    expect(
      within(box).getByText("이 GET /api/admin/users 기능을 정상적으로 사용할 수 있는 사용자는 누구인가요?"),
    ).toBeInTheDocument();
    fireEvent.click(within(box).getByLabelText("조회 전용 기능 확인"));
    api.mockResolvedValueOnce(fnAvailable(true) as never);
    fireEvent.click(within(box).getByRole("button", { name: "관리자만 사용할 수 있어요" }));
    await waitFor(() => expect(within(box).getByText(/조회 전용 기능으로 확인/)).toBeInTheDocument());
    expect(api).toHaveBeenLastCalledWith(
      "/api/tasks/9/candidates/7/access-policy",
      expect.objectContaining({
        body: JSON.stringify({ evidence_digest: DIGEST, choice: "admin_only", read_only: true }),
      }),
    );
  });

  it("기능 후보: 관리자 전용 데이터 위치를 고르면 data_path 를 함께 보내고 확인한 정책에 비교 위치를 적는다(R4)", async () => {
    api.mockResolvedValueOnce({ ...fnNeeded(), data_paths: ["summary", "users"] } as never);
    render(<AccessPolicyBox task="9" entryId="candidate-7" />);
    const box = await screen.findByRole("region", { name: "권한 정책 확인" });
    const select = within(box).getByLabelText("관리자 전용 데이터 위치") as HTMLSelectElement;
    expect(select.value).toBe("");
    expect(
      within(select)
        .getAllByRole("option")
        .map((o) => (o as HTMLOptionElement).value),
    ).toEqual(["", "summary", "users"]);
    fireEvent.change(select, { target: { value: "users" } });
    fireEvent.click(within(box).getByLabelText("조회 전용 기능 확인"));
    api.mockResolvedValueOnce({
      ...fnAvailable(true),
      data_paths: ["summary", "users"],
      policy: { ...fnAvailable(true).policy, data_path: "users" },
    } as never);
    fireEvent.click(within(box).getByRole("button", { name: "관리자만 사용할 수 있어요" }));
    await waitFor(() => expect(within(box).getByText(/비교 위치 users/)).toBeInTheDocument());
    expect(api).toHaveBeenLastCalledWith(
      "/api/tasks/9/candidates/7/access-policy",
      expect.objectContaining({
        body: JSON.stringify({ evidence_digest: DIGEST, choice: "admin_only", read_only: true, data_path: "users" }),
      }),
    );
  });

  it("기능 후보: 데이터 위치 후보가 없으면 위치 선택 칸을 두지 않는다(본문 전체 비교)", async () => {
    api.mockResolvedValueOnce(fnNeeded() as never);
    render(<AccessPolicyBox task="9" entryId="candidate-7" />);
    const box = await screen.findByRole("region", { name: "권한 정책 확인" });
    expect(within(box).queryByLabelText("관리자 전용 데이터 위치")).toBeNull();
  });

  it("재사용 정책의 위치가 이 후보 근거에 없으면 새 위치 선택을 비우고 다시 묻는다", async () => {
    api.mockResolvedValueOnce({
      ...fnAvailable(true),
      verification_ready: false,
      missing: ["function_data_path_unobserved"],
      data_paths: ["summary"],
      policy: { ...fnAvailable(true).policy, data_path: "users" },
    } as never);
    render(<AccessPolicyBox task="9" entryId="candidate-7" />);
    const box = await screen.findByRole("region", { name: "권한 정책 확인" });
    expect((within(box).getByLabelText("관리자 전용 데이터 위치") as HTMLSelectElement).value).toBe("");
    api.mockResolvedValueOnce(fnAvailable(true) as never);
    fireEvent.click(within(box).getByRole("button", { name: "관리자만 사용할 수 있어요" }));
    await waitFor(() =>
      expect(api).toHaveBeenLastCalledWith(
        "/api/tasks/9/candidates/7/access-policy",
        expect.objectContaining({
          body: JSON.stringify({
            evidence_digest: DIGEST,
            choice: "admin_only",
            read_only: true,
            supersedes: `ap-${"2".repeat(32)}`,
          }),
        }),
      ),
    );
  });

  it("기능 후보: 관리자만인데 조회 전용 진술만 빠졌으면 바로 다시 묻고 지금 정책을 supersedes 로 싣는다", async () => {
    api.mockResolvedValueOnce(fnAvailable(false) as never);
    render(<AccessPolicyBox task="9" entryId="candidate-7" />);
    const box = await screen.findByRole("region", { name: "권한 정책 확인" });
    expect(within(box).getByText(/조회 전용인지 확인되지 않음/)).toBeInTheDocument();
    fireEvent.click(within(box).getByLabelText("조회 전용 기능 확인"));
    api.mockResolvedValueOnce(fnAvailable(true) as never);
    fireEvent.click(within(box).getByRole("button", { name: "관리자만 사용할 수 있어요" }));
    await waitFor(() =>
      expect(api).toHaveBeenLastCalledWith(
        "/api/tasks/9/candidates/7/access-policy",
        expect.objectContaining({
          body: JSON.stringify({
            evidence_digest: DIGEST,
            choice: "admin_only",
            read_only: true,
            supersedes: `ap-${"2".repeat(32)}`,
          }),
        }),
      ),
    );
  });

  it("기능 정책을 바꿀 때 기존 조회 전용 진술을 표시하고 함께 보낸다", async () => {
    api.mockResolvedValueOnce(fnAvailable(true) as never);
    render(<AccessPolicyBox task="9" entryId="candidate-7" />);
    const box = await screen.findByRole("region", { name: "권한 정책 확인" });
    fireEvent.click(within(box).getByRole("button", { name: "정책 바꾸기" }));
    expect(within(box).getByLabelText("조회 전용 기능 확인")).toBeChecked();
    api.mockResolvedValueOnce(fnAvailable(true) as never);
    fireEvent.click(within(box).getByRole("button", { name: "관리자만 사용할 수 있어요" }));
    await waitFor(() =>
      expect(api).toHaveBeenLastCalledWith(
        "/api/tasks/9/candidates/7/access-policy",
        expect.objectContaining({
          body: JSON.stringify({
            evidence_digest: DIGEST,
            choice: "admin_only",
            read_only: true,
            supersedes: `ap-${"2".repeat(32)}`,
          }),
        }),
      ),
    );
  });

  it("상자: 실제 관찰을 먼저 보이고 선택지로 답하면 POST 하나만 보낸다(송신 · 확정 없음)", async () => {
    api.mockResolvedValueOnce(needed() as never);
    render(<AccessPolicyBox task="9" entryId="candidate-7" />);
    const box = await screen.findByRole("region", { name: "권한 정책 확인" });
    expect(within(box).getByText("정책 확인 필요")).toBeInTheDocument();
    expect(within(box).getByText("GET /api/Orders/5")).toBeInTheDocument();
    expect(within(box).getByText(/tester-b\(일반 회원\) 세션/)).toBeInTheDocument();
    expect(
      within(box).getByText("이 GET /api/Orders/{id} 객체는 정상적으로 누가 볼 수 있어야 하나요?"),
    ).toBeInTheDocument();
    api.mockResolvedValueOnce(available() as never);
    fireEvent.change(within(box).getByLabelText("정책 메모(선택)"), { target: { value: "주문은 본인만" } });
    fireEvent.click(within(box).getByRole("button", { name: "소유자만 볼 수 있어요" }));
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

  it("답 버튼은 노란 칸 안의 버튼 줄에 있고, 좁은 칸에서 긴 답이 상자 밖으로 나가지 않게 줄을 바꾼다(작업 16 화면 확인)", async () => {
    api.mockResolvedValueOnce(needed() as never);
    render(<AccessPolicyBox task="9" entryId="candidate-7" />);
    const box = await screen.findByRole("region", { name: "권한 정책 확인" });
    const answer = within(box).getByRole("button", { name: "소유자만 볼 수 있어요" });
    expect(answer.closest(`.${s.acts}`)?.closest(`.${s.brr}`)).toBe(box);
    // jsdom 은 배치를 재지 않아 규칙으로 본다: 한 줄 고정(.btn)을 이 칸에서만 풀고 버튼 폭을 칸 안으로 묶는다
    const plain = css.replace(/\/\*[\s\S]*?\*\//g, "");
    const rule = [...plain.matchAll(/([^{}]+)\{([^{}]*)\}/g)].find(([, sel]) => sel.trim() === ".brr .acts .btn");
    expect(rule?.[2]).toMatch(/white-space:\s*normal/);
    expect(rule?.[2]).toMatch(/max-width:\s*100%/);
    expect(rule?.[2]).toMatch(/height:\s*auto/);
  });

  it("칸 항목은 이름 위, 글 아래로 쌓고(두 칸 표 아님) 남은 것은 까닭마다 한 줄이다(사용자 12/15 가독성)", async () => {
    api.mockResolvedValueOnce(needed() as never);
    render(<AccessPolicyBox task="9" entryId="candidate-7" />);
    const box = await screen.findByRole("region", { name: "권한 정책 확인" });
    // 두 칸 표(.kv)에 묶음을 넣으면 항목이 왼쪽, 오른쪽 칸에 번갈아 끼어 글이 몇 글자씩 꺾였다
    const list = box.querySelector("dl");
    expect(list).toHaveClass(s["brr-kv"]);
    expect(list).not.toHaveClass(s.kv);
    // 답 버튼과 입력은 질문 칸 안에서 위아래로
    const ask = within(box).getByText("확인할 질문").nextElementSibling;
    expect(ask).toHaveClass(s["brr-ask"]);
    expect(within(ask as HTMLElement).getByRole("button", { name: "소유자만 볼 수 있어요" })).toBeInTheDocument();
    // 재현 검증 전 남은 것: '/' 로 잇지 않고 까닭마다 한 줄
    const left = within(box).getByText("재현 검증 전 남은 것").nextElementSibling as HTMLElement;
    expect(within(left).getAllByRole("listitem")).toHaveLength(2);
    expect(left.textContent).not.toContain(" / ");
    const plain = css.replace(/\/\*[\s\S]*?\*\//g, "");
    const rule = (sel: string) => [...plain.matchAll(/([^{}]+)\{([^{}]*)\}/g)].find(([, x]) => x.trim() === sel)?.[2];
    expect(rule(".brr-kv")).toMatch(/flex-direction:\s*column/);
    expect(rule(".brr-ask .acts")).toMatch(/flex-direction:\s*column/);
    expect(rule(".brr-ask .acts")).toMatch(/align-items:\s*stretch/);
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
    fireEvent.click(within(box).getByRole("button", { name: "누구나 볼 수 있는 정보예요" }));
    await waitFor(() =>
      expect(api).toHaveBeenLastCalledWith(
        "/api/tasks/9/candidates/7/access-policy",
        expect.objectContaining({
          body: JSON.stringify({ evidence_digest: DIGEST, choice: "public", supersedes: `ap-${"1".repeat(32)}` }),
        }),
      ),
    );
  });

  it("선언 재사용 검토가 로그인 없이도 열렸으면 질문을 다시 열고 다시 연 까닭을 보인다(결정안 unauthenticated-owner-data-decision §3-4)", async () => {
    const reopened = { ...needed(), missing: ["policy_unresolved", "anonymous_open_policy_needed"] };
    expect(parseCandidateAccessPolicy(reopened).missing).toEqual(["policy_unresolved", "anonymous_open_policy_needed"]);
    api.mockResolvedValueOnce(reopened as never);
    render(<AccessPolicyBox task="9" entryId="candidate-23" />);
    const box = await screen.findByRole("region", { name: "권한 정책 확인" });
    expect(within(box).getByText("정책 확인 필요")).toBeInTheDocument();
    expect(box.textContent).toContain("로그인 없이도 열려요 — 이 경로의 정책을 다시 정해 주세요");
    expect(within(box).getByRole("button", { name: "소유자만 볼 수 있어요" })).toBeInTheDocument();
  });

  it("다른 계정 참조 근거가 없는 객체 수준 후보는 질문 없이 수동 검토로 보인다(사용자 12/09, 후보 49)", async () => {
    const absent = {
      ...needed(),
      status: "cross_account_reference_absent",
      observation: null,
      missing: ["policy_unresolved", "followup_review_not_available"],
    };
    expect(parseCandidateAccessPolicy(absent).status).toBe("cross_account_reference_absent");
    // 종류 없이 오면 받지 않는다(객체 수준 후보의 사유)
    expect(() => parseCandidateAccessPolicy({ ...absent, kind: undefined })).toThrow(AccessPolicyShapeError);
    api.mockResolvedValueOnce(absent as never);
    render(<AccessPolicyBox task="9" entryId="candidate-49" />);
    const box = await screen.findByRole("region", { name: "권한 정책 확인" });
    expect(within(box).getByText("수동 검토")).toBeInTheDocument();
    // '실제 관찰' 줄을 그리지 않는다(재상 문구 확정 12/09: 딱지만)
    expect(within(box).queryByText("실제 관찰")).toBeNull();
    expect(within(box).queryByRole("button", { name: "소유자만 볼 수 있어요" })).toBeNull();
    expect(box.textContent).not.toMatch(/원본 관찰 못 찾음/);
  });

  it.each([
    "function_claim_absent",
    "function_claim_unsuccessful",
  ])("주장한 기능 요청이 없거나 성공하지 않은 기능 수준 후보(%s)는 질문 없이 수동 검토로 보인다(후보 47·106 모양)", async (status) => {
    const manual = {
      ...fnNeeded(),
      status,
      observation: null,
      missing: ["policy_unresolved", "followup_review_not_available"],
    };
    expect(parseCandidateAccessPolicy(manual).status).toBe(status);
    expect(() => parseCandidateAccessPolicy({ ...manual, kind: undefined })).toThrow(AccessPolicyShapeError);
    api.mockResolvedValueOnce(manual as never);
    render(<AccessPolicyBox task="9" entryId="candidate-106" />);
    const box = await screen.findByRole("region", { name: "권한 정책 확인" });
    expect(within(box).getByText("수동 검토")).toBeInTheDocument();
    expect(within(box).queryByText("실제 관찰")).toBeNull();
    expect(within(box).queryAllByRole("button")).toHaveLength(0);
    expect(box.textContent).not.toMatch(/원본 관찰 못 찾음/);
    expect(box.textContent).not.toMatch(/취약점 없음|오탐|접근 성공/);
  });

  it.each([
    ["object", needed],
    ["function", fnNeeded],
  ] as const)("조회가 아닌 원본 관찰의 %s 수준 후보는 질문 없이 '조회 한정 범위 밖'으로 보인다(#1190, 사용자 결정 12/08)", async (_kind, base) => {
    const outside = {
      ...base(),
      status: "outside_read_scope",
      observation: { ...base().observation, method: "POST" },
      missing: ["followup_read_only"],
    };
    expect(parseCandidateAccessPolicy(outside).status).toBe("outside_read_scope");
    // 서버는 조회가 아닌 원본 관찰이 있을 때만 이 상태를 낸다: 관찰 없음 · GET 관찰이면 받지 않는다
    expect(() => parseCandidateAccessPolicy({ ...outside, observation: null })).toThrow(AccessPolicyShapeError);
    expect(() => parseCandidateAccessPolicy({ ...outside, observation: base().observation })).toThrow(
      AccessPolicyShapeError,
    );
    api.mockResolvedValueOnce(outside as never);
    render(<AccessPolicyBox task="9" entryId="candidate-31" />);
    const box = await screen.findByRole("region", { name: "권한 정책 확인" });
    expect(within(box).getByText("조회 한정 범위 밖")).toBeInTheDocument();
    expect(within(box).queryByText("정책 확인 필요")).toBeNull();
    // 왜 범위 밖인지 보이도록 실제 관찰(메서드)은 그대로 보인다
    expect(within(box).getByText("실제 관찰")).toBeInTheDocument();
    expect(box.textContent).toContain(`POST ${base().observation.path}`);
    expect(box.textContent).toContain("조회(GET)가 아닌 요청이라 재현 검증(조회 한정)을 할 수 없음");
    expect(within(box).queryAllByRole("button")).toHaveLength(0);
    expect(box.textContent).not.toMatch(/취약점 없음|오탐|접근 성공/);
  });

  // 선언 없이 도는 재현 검증의 비교 기준(검토 명세, 계약 selected-access-review §4-3, 사용자 12/15)
  const specNeeded = () => ({
    ...available(),
    missing: ["review_spec_needed"],
    review_spec: {
      status: "needs_answer",
      identity: { path: "/api/me", subject_id_path: "user.email", origin: "model_checked" },
      object: null,
      proposal: {
        state: "checked",
        identity: { path: "/api/me", subject_id_path: "user.email" },
        object: {
          read_path_template: "/api/Orders/{id}",
          owner_path: "owner.email",
          owner_only_fields: ["address"],
        },
        identity_accepted: true,
        object_accepted: false,
        rejected: ["owner_value_unmatched"],
      },
      questions: [{ field: "object", text: "주문 응답에서 주인을 나타내는 칸은 무엇인가요?" }],
      choices: { identity_paths: ["/api/me"], fields: ["address", "owner.email", "total"] },
    },
  });

  it("비교 기준: 서버 모양을 읽고, 모양이 어긋나면 받지 않는다", () => {
    const got = parseCandidateAccessPolicy(specNeeded());
    expect(got.reviewSpec?.status).toBe("needs_answer");
    expect(got.reviewSpec?.identity).toEqual({ path: "/api/me", subjectIdPath: "user.email", origin: "model_checked" });
    expect(got.reviewSpec?.proposal?.object?.ownerPath).toBe("owner.email");
    expect(got.missing).toEqual(["review_spec_needed"]);
    // 이 칸이 없는 서버는 null
    expect(parseCandidateAccessPolicy(available()).reviewSpec).toBeNull();
    // 서버 null 칸(빈 목록)도 받는다
    const empty = specNeeded();
    empty.review_spec = {
      ...empty.review_spec,
      status: "proposing",
      identity: null as never,
      proposal: null as never,
      questions: null as never,
      choices: { identity_paths: null as never, fields: null as never },
    };
    expect(parseCandidateAccessPolicy(empty).reviewSpec?.questions).toEqual([]);
    for (const bad of [
      { ...specNeeded().review_spec, status: "done" },
      { ...specNeeded().review_spec, extra: 1 },
      { ...specNeeded().review_spec, identity: { path: "api/me", subject_id_path: "id", origin: "operator" } },
      { ...specNeeded().review_spec, identity: { path: "/api/me", subject_id_path: "a b", origin: "operator" } },
      { ...specNeeded().review_spec, identity: { path: "/api/me", subject_id_path: "id", origin: "model" } },
      {
        ...specNeeded().review_spec,
        object: {
          read_path_template: "/a/{id}",
          id_query: "id",
          owner_path: "o",
          owner_only_fields: ["x"],
          origin: "operator",
        },
      },
      { ...specNeeded().review_spec, questions: [{ field: "policy", text: "?" }] },
    ]) {
      expect(() => parseCandidateAccessPolicy({ ...specNeeded(), review_spec: bad })).toThrow(AccessPolicyShapeError);
    }
    // 기능 수준 후보에 객체 칸은 없다
    expect(() =>
      parseCandidateAccessPolicy({
        ...fnNeeded(),
        review_spec: {
          ...specNeeded().review_spec,
          object: { read_path_template: "/a/{id}", owner_path: "o", owner_only_fields: ["x"], origin: "operator" },
        },
      }),
    ).toThrow(AccessPolicyShapeError);
  });

  it("비교 기준: 대조로 정한 칸은 묻지 않고 못 정한 칸만 묻고, 제안값을 채운 입력으로 답하면 명세 경로로 POST 하나만 보낸다", async () => {
    api.mockResolvedValueOnce(specNeeded() as never);
    render(<AccessPolicyBox task="9" entryId="candidate-7" />);
    const box = await screen.findByRole("region", { name: "권한 정책 확인" });
    expect(within(box).getByText("비교 기준")).toBeInTheDocument();
    expect(box.textContent).toContain("GET /api/me → user.email");
    expect(box.textContent).toContain("원래 점검 응답과 대조함");
    expect(within(box).getByText("주문 응답에서 주인을 나타내는 칸은 무엇인가요?")).toBeInTheDocument();
    // 신원은 이미 정해져 신원 입력이 없다
    expect(within(box).queryByLabelText("신원 확인 GET 경로")).toBeNull();
    expect(within(box).getByLabelText("조회 경로 틀")).toHaveValue("/api/Orders/{id}");
    expect(within(box).getByLabelText("객체 주인 칸")).toHaveValue("owner.email");
    fireEvent.change(within(box).getByLabelText("객체 주인 칸"), { target: { value: "customer.email" } });
    fireEvent.change(within(box).getByLabelText("주인만 봐야 하는 칸"), { target: { value: "total, address, total" } });
    const ready = {
      ...specNeeded(),
      verification_ready: true,
      missing: [],
      review_spec: {
        ...specNeeded().review_spec,
        status: "ready",
        object: {
          read_path_template: "/api/Orders/{id}",
          owner_path: "customer.email",
          owner_only_fields: ["address", "total"],
          origin: "operator",
        },
        questions: [],
      },
    };
    api.mockResolvedValueOnce(ready as never);
    fireEvent.click(within(box).getByRole("button", { name: "비교 기준 저장" }));
    await waitFor(() => expect(box.textContent).toContain("운영자 답"));
    expect(api).toHaveBeenLastCalledWith(
      "/api/tasks/9/candidates/7/access-review-spec",
      expect.objectContaining({
        method: "POST",
        body: JSON.stringify({
          evidence_digest: DIGEST,
          object: {
            owner_path: "customer.email",
            owner_only_fields: ["address", "total"],
            read_path_template: "/api/Orders/{id}",
          },
        }),
      }),
    );
    expect(api).toHaveBeenCalledTimes(2);
    expect(within(box).queryByRole("button", { name: "비교 기준 저장" })).toBeNull();
    expect(box.textContent).not.toMatch(/확정됨|취약점 있음/);
  });

  it("비교 기준: 서버가 거절하면 까닭을 보이고, 이전 선언으로 도는 후보는 비교 기준 줄을 두지 않는다", async () => {
    api.mockResolvedValueOnce({
      ...specNeeded(),
      review_spec: { ...specNeeded().review_spec, identity: null },
    } as never);
    render(<AccessPolicyBox task="9" entryId="candidate-7" />);
    const box = await screen.findByRole("region", { name: "권한 정책 확인" });
    expect(within(box).getByLabelText("신원 확인 GET 경로")).toHaveValue("/api/me");
    expect(within(box).getByLabelText("계정을 구별하는 칸")).toHaveValue("user.email");
    api.mockRejectedValueOnce(new ApiError(400, "invalid_access_review_spec"));
    fireEvent.click(within(box).getByRole("button", { name: "비교 기준 저장" }));
    expect(await within(box).findByRole("alert")).toHaveTextContent("원래 점검 응답이나 승인 범위와 맞지 않아요");
    cleanup();
    api.mockResolvedValueOnce({
      ...available(),
      review_spec: { status: "declaration", identity: null, object: null, proposal: null, questions: [], choices: {} },
    } as never);
    render(<AccessPolicyBox task="9" entryId="candidate-8" />);
    const second = await screen.findByRole("region", { name: "권한 정책 확인" });
    expect(within(second).queryByText("비교 기준")).toBeNull();
  });

  // 모델 제안을 기다리는 동안 다시 읽는다. 서버 모델 호출 시한(180초)이 지나도록 기다리고(Codex 리뷰 12/15) 상한에서 멈춘다
  it("비교 기준: 모델이 찾는 동안 5초마다 다시 읽고, 180초가 지나도 계속 보다가 상한에서 멈춘다", async () => {
    vi.useFakeTimers();
    // 5초 간격마다 act 안에서 넘겨야 다시 읽기 · 상태 갱신이 그 사이에 끝난다
    const advance = async (ms: number) => {
      for (let left = ms; left >= 0; left -= 1000) {
        await act(async () => {
          await vi.advanceTimersByTimeAsync(Math.min(1000, left));
        });
        if (left === 0) break;
      }
    };
    try {
      const proposing = {
        ...specNeeded(),
        review_spec: { ...specNeeded().review_spec, status: "proposing", proposal: null },
      };
      api.mockResolvedValue(proposing as never);
      render(<AccessPolicyBox task="9" entryId="candidate-7" />);
      await advance(0);
      expect(screen.getByText("등록한 시험 계정 응답에서 비교 기준을 찾는 중이에요.")).toBeInTheDocument();
      await advance(185_000);
      const at185 = api.mock.calls.length;
      expect(at185).toBeGreaterThanOrEqual(37);
      await advance(10_000);
      expect(api.mock.calls.length).toBeGreaterThan(at185);
      await advance(120_000);
      const stopped = api.mock.calls.length;
      expect(stopped).toBeLessThanOrEqual(49);
      await advance(30_000);
      expect(api.mock.calls.length).toBe(stopped);
    } finally {
      vi.useRealTimers();
    }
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
