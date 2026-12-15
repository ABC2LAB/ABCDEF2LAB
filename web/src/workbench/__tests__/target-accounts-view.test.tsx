import "@testing-library/jest-dom/vitest";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

vi.mock("@/lib/diagnosis/api", () => ({ apiFetch: vi.fn() }));

import { apiFetch } from "@/lib/diagnosis/api";

import type { TargetAccount } from "../live/accounts";
import { pairLabels, QuickTestAccount, thirdLabel } from "../views/live/QuickTestAccount";

// 새 점검 로그인 칸의 시험 계정 A · B · C 줄(QuickTestAccount). 시험 계정 화면(#classify)은 걷었고(사용자 12/15), 계정은 이 칸에서만
// 넣는다. 그 화면을 그려 보던 시험 중 이 칸의 동작(저장 순서 · 역할 · 자격 값 처리 · 늦은 응답)은 이 칸을 직접 그려 본다.
const T1 = { id: "t1", origin: "https://a.example", state: "approved" };

const api = vi.mocked(apiFetch);

/** 경로·메서드별 응답. GET=대상/계정 목록, POST · PUT=쓰기. 쓰기 뒤 뷰는 GET 으로 다시 읽는다. */
// 서버는 아직 classification · account_statement 를 싣는다(표시 · 해제 API를 서버에서 걷기 전) — 화면은 읽지 않는다
function serve() {
  api.mockImplementation((path: string, init?: RequestInit) => {
    const method = init?.method ?? "GET";
    if (path === "/api/product/targets")
      return Promise.resolve({ targets: [{ id: "t1", origin: "https://a.example", state: "approved" }] }) as never;
    if (path === "/api/product/targets/t1/accounts" && method === "GET")
      return Promise.resolve({
        accounts: [
          { label: "owner", classification: "test", classified_by: "op-1" },
          { label: "peer", classification: "test", classified_by: "op-1" },
          { label: "legacy", classification: "real" },
        ],
        account_statement: "소유/승인된 일회용 시험 계정이라는 진술",
      }) as never;
    if (path === "/api/product/targets/t1/login" && method === "GET") return Promise.resolve({}) as never;
    if (method === "POST") return Promise.resolve({}) as never; // 등록
    if (method === "PUT" && path.endsWith("/credential"))
      return Promise.resolve({ account: { credential_configured: true } }) as never;
    if (method === "PUT" && path.endsWith("/verification-only"))
      return Promise.resolve({
        account: {
          verification_only: true,
          verification_only_stated_by: "ARTEX",
          verification_only_stated_at: "2026-12-10T00:00:00Z",
        },
      }) as never;
    // 칸의 역할 진술(D2): 보낸 역할을 그대로 돌려준다
    if (method === "PUT" && path.endsWith("/role"))
      return Promise.resolve({
        account: { credential_configured: true, role: JSON.parse(String(init?.body)).role },
      }) as never;
    return Promise.reject(new Error(`unexpected ${method} ${path}`)) as never;
  });
}

afterEach(() => {
  cleanup();
  api.mockReset();
});

describe("QuickTestAccount (실 API 읽기·쓰기)", () => {
  // 사용자 11/24: 라벨을 적어 등록하던 칸 대신 맨 위 시험 계정 A · B 로그인 상자(이름 고정)에서 등록 → 자격을 한 번에
  it("시험 계정 A · B 상자: 이름은 고정이고, 빈 줄(B)을 채워 저장하면 등록 → 자격 순서로 보내고 시험 표시는 보내지 않는다", async () => {
    serve();
    render(<QuickTestAccount target={T1} />);
    expect(screen.queryByLabelText("새 계정 라벨")).toBeNull();
    const box = within(screen.getByRole("region", { name: "시험 계정" }));
    // 선언을 못 읽으면 이미 있는 등록 계정(owner)을 A 로, B 는 그다음 등록 계정(peer)
    await waitFor(() =>
      expect(within(box.getByRole("group", { name: "계정 A" })).getByText("계정 A")).toHaveAttribute(
        "title",
        "별칭 owner",
      ),
    );
    expect(within(box.getByRole("group", { name: "계정 B" })).getByText("계정 B")).toHaveAttribute(
      "title",
      "별칭 peer",
    );
    fireEvent.change(box.getByLabelText("계정 B 아이디"), { target: { value: "u-b" } });
    fireEvent.change(box.getByLabelText("계정 B 비밀번호"), { target: { value: "synthetic-pass-b-1234" } });
    fireEvent.click(box.getByRole("button", { name: "저장" }));
    await waitFor(() =>
      expect(api).toHaveBeenCalledWith(
        "/api/product/targets/t1/accounts/peer/credential",
        expect.objectContaining({ method: "PUT" }),
      ),
    );
    // 이미 등록된 계정이라 등록은 건너뛰고, 시험 표시는 어디에도 없다
    expect(api).not.toHaveBeenCalledWith(
      "/api/product/targets/t1/accounts",
      expect.objectContaining({ method: "POST" }),
    );
    expect(api).not.toHaveBeenCalledWith(expect.stringContaining("/mark-test"), expect.anything());
    expect(box.getByLabelText("계정 B 비밀번호")).toHaveValue("");
    expect(await box.findByText("저장함")).toBeInTheDocument();
  });

  // 계정 역할(D2, 계약 multi-account-authorization §2 · §2-1): 칸이 곧 역할이다 — A · B 는 일반 회원, C 는 관리자. 자격을 넣어 저장한
  // 칸은 그 역할을 자격 PUT 뒤에 진술하고, 손대지 않은 칸은 진술하지 않는다. 다시 확인 대기인 칸도 자격을 다시 넣어야 한다. 관리자로
  // 진술한 계정은 C 칸에 오고, 이미 맞게 진술된 칸은 다시 보내지 않는다. 다른 등록 계정은 아래 목록에 그대로 남는다(화면 배치 유지).
  it("역할(D2): 자격을 넣은 칸만 진술하고 다시 확인 칸도 자격을 다시 넣어야 한다", async () => {
    const calls: Array<{ call: string; body?: string }> = [];
    api.mockImplementation((path: string, init?: RequestInit) => {
      const method = init?.method ?? "GET";
      calls.push({ call: `${method} ${path}`, body: init?.body ? String(init.body) : undefined });
      if (path === "/api/product/targets")
        return Promise.resolve({ targets: [{ id: "t1", origin: "https://a.example", state: "approved" }] }) as never;
      if (path === "/api/product/targets/t1/accounts" && method === "GET")
        return Promise.resolve({
          accounts: [
            { label: "member-a", credential_configured: true, registered_at: "2026-11-26T10:00:00Z" },
            {
              label: "member-b",
              credential_configured: true,
              registered_at: "2026-11-26T10:01:00Z",
              role_reconfirm_required: true,
              previous_role: "member",
            },
            {
              label: "svc-admin",
              credential_configured: true,
              registered_at: "2026-11-26T10:02:00Z",
              role: "admin",
              role_stated_by: "ARTEX",
              role_stated_at: "2026-11-26T10:03:00Z",
            },
            { label: "extra", credential_configured: true, registered_at: "2026-11-26T10:04:00Z" },
          ],
        }) as never;
      if (method === "PUT" && path.endsWith("/credential"))
        return Promise.resolve({ account: { credential_configured: true } }) as never;
      if (method === "PUT" && path.endsWith("/role"))
        return Promise.resolve({
          account: { credential_configured: true, role: JSON.parse(String(init?.body)).role },
        }) as never;
      return Promise.reject(new Error(`unexpected ${method} ${path}`)) as never;
    });
    render(<QuickTestAccount target={T1} />);
    const box = within(await screen.findByRole("region", { name: "시험 계정" }));
    await waitFor(() =>
      expect(within(box.getByRole("group", { name: "계정 C" })).getByText("계정 C")).toHaveAttribute(
        "title",
        "별칭 svc-admin",
      ),
    );
    expect(within(box.getByRole("group", { name: "계정 A" })).getByText("일반 회원")).toBeInTheDocument();
    expect(within(box.getByRole("group", { name: "계정 C" })).getByText("관리자")).toBeInTheDocument();
    // 역할 선택 상자는 없다(칸이 곧 역할)
    expect(box.queryByLabelText("계정 A 역할")).toBeNull();
    expect(within(box.getByRole("group", { name: "계정 B" })).getByText("역할 다시 확인")).toBeInTheDocument();

    fireEvent.change(box.getByLabelText("계정 A 아이디"), { target: { value: "u-a" } });
    fireEvent.change(box.getByLabelText("계정 A 비밀번호"), { target: { value: "synthetic-pass-a-1234" } });
    calls.length = 0;
    fireEvent.click(box.getByRole("button", { name: "저장" }));
    expect(await box.findByText("저장함")).toBeInTheDocument();
    const writes = calls.filter((c) => !c.call.startsWith("GET"));
    expect(writes.map((c) => c.call)).toEqual([
      "PUT /api/product/targets/t1/accounts/member-a/credential",
      "PUT /api/product/targets/t1/accounts/member-a/role",
    ]);
    expect(JSON.parse(writes[1].body ?? "{}").role).toBe("member");
    expect(calls.map((c) => c.call)).not.toContain("PUT /api/product/targets/t1/accounts/member-b/role");
    // 이미 관리자로 진술된 C 칸은 다시 보내지 않는다
    expect(calls.map((c) => c.call)).not.toContain("PUT /api/product/targets/t1/accounts/svc-admin/role");
    fireEvent.change(box.getByLabelText("계정 B 아이디"), { target: { value: "u-b" } });
    fireEvent.change(box.getByLabelText("계정 B 비밀번호"), { target: { value: "synthetic-pass-b-1234" } });
    calls.length = 0;
    fireEvent.click(box.getByRole("button", { name: "저장" }));
    await waitFor(() =>
      expect(calls.map((c) => c.call)).toContain("PUT /api/product/targets/t1/accounts/member-b/role"),
    );
    expect(calls.filter((c) => !c.call.startsWith("GET")).map((c) => c.call)).toEqual([
      "PUT /api/product/targets/t1/accounts/member-b/credential",
      "PUT /api/product/targets/t1/accounts/member-b/role",
    ]);
  });

  // 칸과 다른 역할이 이미 진술된 계정은 자격을 새로 넣지 않는 한 덮지 않는다(꼬리표로 알림). 자격을 넣어 저장하면 칸의 역할이 된다.
  it("역할(D2): 칸과 다른 진술은 자격을 새로 넣을 때만 칸의 역할로 바뀐다", async () => {
    const calls: string[] = [];
    let role = "admin";
    api.mockImplementation((path: string, init?: RequestInit) => {
      const method = init?.method ?? "GET";
      calls.push(`${method} ${path}`);
      if (path === "/api/product/targets")
        return Promise.resolve({ targets: [{ id: "t1", origin: "https://a.example", state: "approved" }] }) as never;
      if (path === "/api/product/targets/t1/accounts" && method === "GET")
        return Promise.resolve({
          accounts: [
            {
              label: "tester-a",
              credential_configured: true,
              role,
              role_stated_by: "ARTEX",
              role_stated_at: "2026-11-26T10:03:00Z",
            },
          ],
        }) as never;
      if (method === "PUT" && path.endsWith("/credential"))
        return Promise.resolve({ account: { credential_configured: true } }) as never;
      if (method === "PUT" && path.endsWith("/role")) {
        role = JSON.parse(String(init?.body)).role;
        return Promise.resolve({ account: { credential_configured: true, role } }) as never;
      }
      return Promise.reject(new Error(`unexpected ${method} ${path}`)) as never;
    });
    render(
      <QuickTestAccount
        target={{ id: "t1", origin: "https://a.example", state: "approved" }}
        owner="tester-a"
        cross="tester-b"
      />,
    );
    const box = within(screen.getByRole("region", { name: "시험 계정" }));
    await waitFor(() =>
      expect(
        within(box.getByRole("group", { name: "계정 A" })).getByText("저장된 역할이 이 자리와 다름"),
      ).toBeInTheDocument(),
    );
    fireEvent.click(box.getByRole("button", { name: "저장" }));
    expect(await box.findByText("아이디 / 비밀번호를 넣으세요")).toBeInTheDocument();
    expect(calls.some((c) => c.endsWith("/role"))).toBe(false);
    fireEvent.change(box.getByLabelText("계정 A 아이디"), { target: { value: "u-a2" } });
    fireEvent.change(box.getByLabelText("계정 A 비밀번호"), { target: { value: "synthetic-pass-a-5678" } });
    fireEvent.click(box.getByRole("button", { name: "저장" }));
    expect(await box.findByText("저장함")).toBeInTheDocument();
    expect(role).toBe("member");
  });

  it("이전 판의 무진술 계정 A는 C 자격 저장에 딸려 member로 진술되지 않는다", async () => {
    const writes: string[] = [];
    api.mockImplementation((path: string, init?: RequestInit) => {
      const method = init?.method ?? "GET";
      if (path === "/api/product/targets/t1/accounts" && method === "GET")
        return Promise.resolve({ accounts: [{ label: "legacy-a", credential_configured: true }] }) as never;
      if (method === "POST") {
        writes.push(`${method} ${path}`);
        return Promise.resolve({ account: { label: "tester-c" } }) as never;
      }
      if (method === "PUT" && path.endsWith("/verification-only")) {
        writes.push(`${method} ${path}`);
        return Promise.resolve({
          account: {
            verification_only: true,
            verification_only_stated_by: "ARTEX",
            verification_only_stated_at: "2026-12-10T00:00:00Z",
          },
        }) as never;
      }
      if (method === "PUT" && path.endsWith("/credential")) {
        writes.push(`${method} ${path}`);
        return Promise.resolve({ account: { credential_configured: true } }) as never;
      }
      if (method === "PUT" && path.endsWith("/role")) {
        writes.push(`${method} ${path}`);
        return Promise.resolve({
          account: { credential_configured: true, role: JSON.parse(String(init?.body)).role },
        }) as never;
      }
      return Promise.reject(new Error(`unexpected ${method} ${path}`)) as never;
    });
    render(<QuickTestAccount target={{ id: "t1", origin: "https://a.example", state: "approved" }} />);
    const box = within(screen.getByRole("region", { name: "시험 계정" }));
    await waitFor(() => expect(box.getByRole("button", { name: "저장" })).toBeEnabled());
    // 새 점검 로그인 칸은 검증 전용 안내 문장을 두지 않는다(사용자 12/11)
    expect(screen.getByRole("region", { name: "시험 계정" })).not.toHaveTextContent(
      "계정 C를 저장하면 검증 전용으로 설정해",
    );
    fireEvent.change(box.getByLabelText("계정 C 아이디"), { target: { value: "admin-user" } });
    fireEvent.change(box.getByLabelText("계정 C 비밀번호"), { target: { value: "synthetic-admin-pass" } });
    fireEvent.click(box.getByRole("button", { name: "저장" }));
    expect(await box.findByText("저장함")).toBeInTheDocument();
    expect(writes).toEqual([
      "POST /api/product/targets/t1/accounts",
      "PUT /api/product/targets/t1/accounts/tester-c/verification-only",
      "PUT /api/product/targets/t1/accounts/tester-c/credential",
      "PUT /api/product/targets/t1/accounts/tester-c/role",
    ]);
  });

  it("관리자 C의 검증 전용 진술을 확인하지 못하면 자격은 보내지 않는다", async () => {
    const writes: string[] = [];
    api.mockImplementation((path: string, init?: RequestInit) => {
      const method = init?.method ?? "GET";
      if (path === "/api/product/targets/t1/accounts" && method === "GET")
        return Promise.resolve({ accounts: [] }) as never;
      if (method !== "GET") writes.push(`${method} ${path}`);
      if (method === "POST") return Promise.resolve({ account: { label: "tester-c" } }) as never;
      if (method === "PUT" && path.endsWith("/verification-only"))
        return Promise.resolve({ account: { verification_only: true } }) as never;
      return Promise.reject(new Error(`unexpected ${method} ${path}`)) as never;
    });
    render(<QuickTestAccount target={{ id: "t1", origin: "https://a.example", state: "approved" }} />);
    const box = within(screen.getByRole("region", { name: "시험 계정" }));
    await waitFor(() => expect(box.getByRole("button", { name: "저장" })).toBeEnabled());
    fireEvent.change(box.getByLabelText("계정 C 아이디"), { target: { value: "admin-user" } });
    fireEvent.change(box.getByLabelText("계정 C 비밀번호"), { target: { value: "synthetic-admin-pass" } });
    fireEvent.click(box.getByRole("button", { name: "저장" }));
    expect(await box.findByRole("alert")).toHaveTextContent("검증 전용 진술을 확인하지 못했습니다");
    expect(writes).toEqual([
      "POST /api/product/targets/t1/accounts",
      "PUT /api/product/targets/t1/accounts/tester-c/verification-only",
    ]);
  });

  it("관리자 C의 검증 전용 진술은 자격 없이 설정·철회한다", async () => {
    let enabled = false;
    const writes: Array<{ method: string; body: BodyInit | null | undefined }> = [];
    api.mockImplementation((path: string, init?: RequestInit) => {
      const method = init?.method ?? "GET";
      if (path === "/api/product/targets/t1/accounts" && method === "GET")
        return Promise.resolve({
          accounts: [
            {
              label: "svc-admin",
              credential_configured: true,
              role: "admin",
              ...(enabled
                ? {
                    verification_only: true,
                    verification_only_stated_by: "ARTEX",
                    verification_only_stated_at: "2026-12-10T00:00:00Z",
                  }
                : {}),
            },
          ],
        }) as never;
      if (path === "/api/product/targets/t1/accounts/svc-admin/verification-only") {
        writes.push({ method, body: init?.body });
        enabled = method === "PUT";
        return Promise.resolve({
          account: enabled
            ? {
                verification_only: true,
                verification_only_stated_by: "ARTEX",
                verification_only_stated_at: "2026-12-10T00:00:00Z",
              }
            : {},
        }) as never;
      }
      return Promise.reject(new Error(`unexpected ${method} ${path}`)) as never;
    });
    render(<QuickTestAccount target={{ id: "t1", origin: "https://a.example", state: "approved" }} />);
    const box = within(screen.getByRole("region", { name: "시험 계정" }));
    fireEvent.click(await box.findByRole("button", { name: "계정 C 검증 전용으로 설정" }));
    expect(await box.findByText("검증 전용으로 설정했습니다")).toBeInTheDocument();
    fireEvent.click(await box.findByRole("button", { name: "계정 C 검증 전용 해제" }));
    expect(await box.findByText("검증 전용을 해제했습니다")).toBeInTheDocument();
    expect(writes).toEqual([
      { method: "PUT", body: undefined },
      { method: "DELETE", body: undefined },
    ]);
    expect(api.mock.calls.some(([path]) => String(path).endsWith("/credential"))).toBe(false);
  });

  it("관리자 C를 먼저 등록해도 C에 남고, 다음 A의 자격은 새 일반 회원 라벨에 저장한다", async () => {
    const calls: string[] = [];
    const accounts: Array<{
      label: string;
      credential_configured: boolean;
      role?: string;
      registered_at: string;
      verification_only?: boolean;
    }> = [];
    api.mockImplementation((path: string, init?: RequestInit) => {
      const method = init?.method ?? "GET";
      calls.push(`${method} ${path}`);
      if (path === "/api/product/targets")
        return Promise.resolve({ targets: [{ id: "t1", origin: "https://a.example", state: "approved" }] }) as never;
      if (path === "/api/product/targets/t1/accounts" && method === "GET")
        return Promise.resolve({ accounts: accounts.map((a) => ({ ...a })) }) as never;
      if (method === "POST") {
        const label = JSON.parse(String(init?.body)).label as string;
        accounts.push({ label, credential_configured: false, registered_at: "2026-12-01T10:00:00Z" });
        return Promise.resolve({ account: { label } }) as never;
      }
      const label = path.split("/").at(-2) ?? "";
      const account = accounts.find((a) => a.label === label);
      if (method === "PUT" && path.endsWith("/verification-only") && account) {
        account.verification_only = true;
        return Promise.resolve({
          account: {
            verification_only: true,
            verification_only_stated_by: "ARTEX",
            verification_only_stated_at: "2026-12-10T00:00:00Z",
          },
        }) as never;
      }
      if (method === "PUT" && path.endsWith("/credential") && account) {
        account.credential_configured = true;
        return Promise.resolve({ account: { ...account } }) as never;
      }
      if (method === "PUT" && path.endsWith("/role") && account) {
        account.role = JSON.parse(String(init?.body)).role;
        return Promise.resolve({ account: { ...account } }) as never;
      }
      return Promise.reject(new Error(`unexpected ${method} ${path}`)) as never;
    });
    render(<QuickTestAccount target={T1} />);
    const box = within(screen.getByRole("region", { name: "시험 계정" }));
    await waitFor(() => expect(box.getByRole("button", { name: "저장" })).toBeEnabled());
    fireEvent.change(box.getByLabelText("계정 C 아이디"), { target: { value: "admin-user" } });
    fireEvent.change(box.getByLabelText("계정 C 비밀번호"), { target: { value: "synthetic-admin-pass" } });
    fireEvent.click(box.getByRole("button", { name: "저장" }));
    await waitFor(() => expect(accounts.find((a) => a.label === "tester-c")?.role).toBe("admin"));
    await waitFor(() =>
      expect(within(box.getByRole("group", { name: "계정 C" })).getByText("계정 C")).toHaveAttribute(
        "title",
        "별칭 tester-c",
      ),
    );
    expect(within(box.getByRole("group", { name: "계정 A" })).getByText("계정 A")).toHaveAttribute(
      "title",
      "별칭 tester-a",
    );
    calls.length = 0;
    fireEvent.change(box.getByLabelText("계정 A 아이디"), { target: { value: "member-user" } });
    fireEvent.change(box.getByLabelText("계정 A 비밀번호"), { target: { value: "synthetic-member-pass" } });
    fireEvent.click(box.getByRole("button", { name: "저장" }));
    await waitFor(() => expect(accounts.find((a) => a.label === "tester-a")?.role).toBe("member"));
    expect(calls).toContain("PUT /api/product/targets/t1/accounts/tester-a/credential");
    expect(calls).not.toContain("PUT /api/product/targets/t1/accounts/tester-c/credential");
  });

  it("기존 관리자 라벨이 기본 A 이름과 같아도 자동 배치에서 제외한다", () => {
    const admin = {
      ref: "tester-a",
      role: "admin",
      roleReconfirmRequired: false,
      previousRole: null,
      registeredAt: 1,
    } as TargetAccount;
    const [a, b] = pairLabels([admin]);
    expect([a, b, thirdLabel([admin], a, b)]).toEqual(["tester-a2", "tester-b", "tester-a"]);
  });

  it("선언 변경으로 칸의 계정 라벨이 바뀌면 남아 있던 자격 입력을 지운다", async () => {
    const calls: string[] = [];
    api.mockImplementation((path: string, init?: RequestInit) => {
      const method = init?.method ?? "GET";
      calls.push(`${method} ${path}`);
      if (path === "/api/product/targets/t1/accounts" && method === "GET")
        return Promise.resolve({ accounts: [] }) as never;
      return Promise.reject(new Error(`unexpected ${method} ${path}`)) as never;
    });
    const target = { id: "t1", origin: "https://a.example", state: "approved" as const };
    const view = (owner: string) => <QuickTestAccount target={target} owner={owner} cross="peer" />;
    const { rerender } = render(view("old-owner"));
    const box = within(screen.getByRole("region", { name: "시험 계정" }));
    await waitFor(() => expect(box.getByRole("button", { name: "저장" })).toBeEnabled());
    fireEvent.change(box.getByLabelText("계정 A 아이디"), { target: { value: "old-user" } });
    fireEvent.change(box.getByLabelText("계정 A 비밀번호"), { target: { value: "synthetic-old-pass" } });
    rerender(view("new-owner"));
    expect(box.getByLabelText("계정 A 아이디")).toHaveValue("");
    expect(box.getByLabelText("계정 A 비밀번호")).toHaveValue("");
    fireEvent.click(box.getByRole("button", { name: "저장" }));
    expect(await box.findByText("아이디 / 비밀번호를 넣으세요")).toBeInTheDocument();
    expect(calls.every((c) => c.startsWith("GET"))).toBe(true);
  });

  it("이전 관리자 진술이 다시 확인 대기인 A는 빈 저장으로 member로 바꾸지 않는다", async () => {
    const calls: string[] = [];
    api.mockImplementation((path: string, init?: RequestInit) => {
      const method = init?.method ?? "GET";
      calls.push(`${method} ${path}`);
      if (path === "/api/product/targets/t1/accounts" && method === "GET")
        return Promise.resolve({
          accounts: [
            {
              label: "owner",
              credential_configured: true,
              role_reconfirm_required: true,
              previous_role: "admin",
            },
          ],
        }) as never;
      return Promise.reject(new Error(`unexpected ${method} ${path}`)) as never;
    });
    render(
      <QuickTestAccount
        target={{ id: "t1", origin: "https://a.example", state: "approved" }}
        owner="owner"
        cross="peer"
      />,
    );
    const box = within(screen.getByRole("region", { name: "시험 계정" }));
    expect(await box.findByText("이전 역할이 이 자리와 다름")).toBeInTheDocument();
    fireEvent.click(box.getByRole("button", { name: "저장" }));
    expect(await box.findByText("아이디 / 비밀번호를 넣으세요")).toBeInTheDocument();
    expect(calls.every((c) => c.startsWith("GET"))).toBe(true);
  });

  // #972 이동찬 P2: 서버 목록은 라벨순이다. 선언이 없으면 A · B 는 등록 순서라, 뒤에 등록한 라벨 앞 계정이 A 를 빼앗지 않는다
  it("선언이 없으면 A · B 는 등록 시각 순 — 라벨순 서버 목록에서 뒤에 등록한 tester-a 가 A 를 빼앗지 않는다", async () => {
    api.mockImplementation((path: string, init?: RequestInit) => {
      const method = init?.method ?? "GET";
      if (path === "/api/product/targets")
        return Promise.resolve({ targets: [{ id: "t1", origin: "https://a.example", state: "approved" }] }) as never;
      if (path === "/api/product/targets/t1/accounts" && method === "GET")
        return Promise.resolve({
          // 서버 listAccounts 처럼 라벨 오름차순. tester-z 를 먼저 등록했다
          accounts: [
            { label: "tester-a", registered_at: "2026-11-26T10:05:00Z" },
            { label: "tester-m", registered_at: "2026-11-26T10:10:00Z" },
            { label: "tester-z", registered_at: "2026-11-26T10:00:00Z" },
          ],
        }) as never;
      if (path === "/api/product/targets/t1/login" && method === "GET") return Promise.resolve({}) as never;
      if (method === "PUT" && path.endsWith("/credential"))
        return Promise.resolve({ account: { credential_configured: true } }) as never;
      // 칸의 역할 진술(D2): 보낸 역할을 그대로 돌려준다
      if (method === "PUT" && path.endsWith("/role"))
        return Promise.resolve({
          account: { credential_configured: true, role: JSON.parse(String(init?.body)).role },
        }) as never;
      return Promise.reject(new Error(`unexpected ${method} ${path}`)) as never;
    });
    render(<QuickTestAccount target={T1} />);
    const box = within(await screen.findByRole("region", { name: "시험 계정" }));
    await waitFor(() =>
      expect(within(box.getByRole("group", { name: "계정 A" })).getByText("계정 A")).toHaveAttribute(
        "title",
        "별칭 tester-z",
      ),
    );
    expect(within(box.getByRole("group", { name: "계정 B" })).getByText("계정 B")).toHaveAttribute(
      "title",
      "별칭 tester-a",
    );
    // '계정 A'에 넣은 자격은 먼저 등록한 tester-z 로 간다
    fireEvent.change(box.getByLabelText("계정 A 아이디"), { target: { value: "u-a" } });
    fireEvent.change(box.getByLabelText("계정 A 비밀번호"), { target: { value: "synthetic-pass-a-1234" } });
    fireEvent.click(box.getByRole("button", { name: "저장" }));
    await waitFor(() =>
      expect(api).toHaveBeenCalledWith(
        "/api/product/targets/t1/accounts/tester-z/credential",
        expect.objectContaining({ method: "PUT" }),
      ),
    );
    expect(api).not.toHaveBeenCalledWith("/api/product/targets/t1/accounts/tester-a/credential", expect.anything());
  });

  it("등록 안 된 줄(B)을 채워 저장하면 등록 뒤 자격을 보낸다", async () => {
    api.mockImplementation((path: string, init?: RequestInit) => {
      const method = init?.method ?? "GET";
      if (path === "/api/product/targets")
        return Promise.resolve({ targets: [{ id: "t1", origin: "https://a.example", state: "approved" }] }) as never;
      if (path === "/api/product/targets/t1/accounts" && method === "GET")
        return Promise.resolve({ accounts: [{ label: "owner" }] }) as never;
      if (path === "/api/product/targets/t1/login" && method === "GET") return Promise.resolve({}) as never;
      if (method === "POST") return Promise.resolve({}) as never;
      if (method === "PUT" && path.endsWith("/credential"))
        return Promise.resolve({ account: { credential_configured: true } }) as never;
      // 칸의 역할 진술(D2): 보낸 역할을 그대로 돌려준다
      if (method === "PUT" && path.endsWith("/role"))
        return Promise.resolve({
          account: { credential_configured: true, role: JSON.parse(String(init?.body)).role },
        }) as never;
      return Promise.reject(new Error(`unexpected ${method} ${path}`)) as never;
    });
    render(<QuickTestAccount target={T1} />);
    const box = within(await screen.findByRole("region", { name: "시험 계정" }));
    await waitFor(() =>
      expect(within(box.getByRole("group", { name: "계정 B" })).getByText("계정 B")).toHaveAttribute(
        "title",
        "별칭 tester-b",
      ),
    );
    fireEvent.change(box.getByLabelText("계정 B 아이디"), { target: { value: "u-b" } });
    fireEvent.change(box.getByLabelText("계정 B 비밀번호"), { target: { value: "synthetic-pass-b-1234" } });
    fireEvent.click(box.getByRole("button", { name: "저장" }));
    await waitFor(() =>
      expect(api).toHaveBeenCalledWith(
        "/api/product/targets/t1/accounts/tester-b/credential",
        expect.objectContaining({ method: "PUT" }),
      ),
    );
    const calls = api.mock.calls.map(([p, i]) => `${i?.method ?? "GET"} ${p}`);
    expect(calls.indexOf("POST /api/product/targets/t1/accounts")).toBeLessThan(
      calls.indexOf("PUT /api/product/targets/t1/accounts/tester-b/credential"),
    );
  });

  // 사용자 11/25: 11/24 B 계정 아이디 끝 공백으로 로그인이 실패했다 — 아이디 칸은 공백을 아예 받지 않는다
  it("시험 계정 A · B 아이디 칸은 공백을 넣지 못한다(타이핑 · 붙여넣기 모두, 비밀번호는 그대로)", async () => {
    serve();
    render(<QuickTestAccount target={T1} />);
    const box = within(screen.getByRole("region", { name: "시험 계정" }));
    const user = box.getByLabelText("계정 B 아이디") as HTMLInputElement;
    fireEvent.input(user, { target: { value: " u b\t\u3000-1 " } });
    expect(user.value).toBe("ub-1");
    const pass = box.getByLabelText("계정 B 비밀번호") as HTMLInputElement;
    fireEvent.input(pass, { target: { value: "pass word" } });
    expect(pass.value).toBe("pass word");
  });
});

// 쓰기 중 대상을 바꾸면, 늦게 온 이전 대상의 쓰기·재조회 응답(성공·실패)이 지금 대상 화면을 덮지 않는다(#538 이동찬 리뷰).
describe("QuickTestAccount 지연 응답 귀속", () => {
  function serveTwo() {
    let settle: { resolve: () => void; reject: () => void } | null = null;
    api.mockImplementation((path: string, init?: RequestInit) => {
      const method = init?.method ?? "GET";
      if (path === "/api/product/targets")
        return Promise.resolve({
          targets: [
            { id: "t1", origin: "https://a.example", state: "approved" },
            { id: "t2", origin: "https://b.example", state: "approved" },
          ],
        }) as never;
      if (path === "/api/product/targets/t1/accounts" && method === "GET")
        return Promise.resolve({ accounts: [{ label: "account-a" }] }) as never;
      if (path === "/api/product/targets/t2/accounts" && method === "GET")
        return Promise.resolve({ accounts: [{ label: "account-b" }] }) as never;
      if (path.endsWith("/login") && method === "GET") return Promise.resolve({}) as never;
      if (path === "/api/product/targets/t1/accounts/account-a/credential" && method === "PUT")
        return new Promise((resolve, reject) => {
          settle = {
            resolve: () => resolve({ account: { credential_configured: true } }),
            reject: () => reject(new Error("boom")),
          };
        }) as never;
      return Promise.reject(new Error(`unexpected ${method} ${path}`)) as never;
    });
    return () => settle as unknown as { resolve: () => void; reject: () => void };
  }

  // 새 점검에서 대상 주소를 바꾸면 칸의 대상이 바뀐다
  const view = (id: string) => <QuickTestAccount target={{ id, origin: "", state: "approved" }} />;
  async function startSaveOnAThenSwitchToB() {
    const { rerender } = render(view("t1"));
    // 시험 계정 A(account-a)의 자격 저장은 위 로그인 상자에서 한다
    const box = () => within(screen.getByRole("region", { name: "시험 계정" }));
    await waitFor(() =>
      expect(within(box().getByRole("group", { name: "계정 A" })).getByText("계정 A")).toHaveAttribute(
        "title",
        "별칭 account-a",
      ),
    );
    fireEvent.change(box().getByLabelText("계정 A 아이디"), { target: { value: "u-a" } });
    fireEvent.change(box().getByLabelText("계정 A 비밀번호"), { target: { value: "synthetic-pass-a-1234" } });
    fireEvent.click(box().getByRole("button", { name: "저장" }));
    await waitFor(() =>
      expect(api).toHaveBeenCalledWith(
        "/api/product/targets/t1/accounts/account-a/credential",
        expect.objectContaining({ method: "PUT" }),
      ),
    );
    rerender(view("t2"));
    await waitFor(() =>
      expect(within(box().getByRole("group", { name: "계정 A" })).getByText("계정 A")).toHaveAttribute(
        "title",
        "별칭 account-b",
      ),
    );
  }

  it.each([
    "resolve",
    "reject",
  ] as const)("이전 대상 쓰기가 늦게 %s 되어도 지금 대상 목록·오류를 바꾸지 않는다", async (how) => {
    const settle = serveTwo();
    await startSaveOnAThenSwitchToB();
    await act(async () => {
      settle()[how]();
    });
    // 선택은 B, 상자도 B 그대로. A 대상의 계정 · 오류 · 저장 안내가 끼어들지 않는다.
    const box = screen.getByRole("region", { name: "시험 계정" });
    expect(within(within(box).getByRole("group", { name: "계정 A" })).getByText("계정 A")).toHaveAttribute(
      "title",
      "별칭 account-b",
    );
    expect(box).not.toHaveTextContent("account-a");
    expect(screen.queryByText(/작업을 처리하지 못했습니다/)).toBeNull();
    expect(screen.queryByText("저장함")).toBeNull();
  });
});

// 자격 값은 비제어 입력에서 [저장] 때 한 번 읽고 바로 비운다. 시험 계정 화면의 '자격 입력' 줄에서 보던 성질을 이 칸에서 본다.
describe("QuickTestAccount 자격 입력", () => {
  const USERNAME = "synthetic-user-7f3a";
  const PASSWORD = "synthetic-pass-9c2e";

  function serveCredential(putCredential?: () => Promise<unknown>) {
    api.mockImplementation((path: string, init?: RequestInit) => {
      const method = init?.method ?? "GET";
      if (path === "/api/product/targets/t1/accounts" && method === "GET")
        return Promise.resolve({ accounts: [{ label: "owner", credential_configured: false }] }) as never;
      if (path === "/api/product/targets/t1/accounts/owner/credential" && method === "PUT")
        return (
          putCredential ?? (() => Promise.resolve({ account: { label: "owner", credential_configured: true } }))
        )() as never;
      if (method === "PUT" && path.endsWith("/role"))
        return Promise.resolve({
          account: { credential_configured: true, role: JSON.parse(String(init?.body)).role },
        }) as never;
      return Promise.reject(new Error(`unexpected ${method} ${path}`)) as never;
    });
  }
  async function fillA(username: string, password: string) {
    const box = within(screen.getByRole("region", { name: "시험 계정" }));
    await waitFor(() => expect(box.getByRole("button", { name: "저장" })).toBeEnabled());
    const user = box.getByLabelText("계정 A 아이디") as HTMLInputElement;
    const pass = box.getByLabelText("계정 A 비밀번호") as HTMLInputElement;
    fireEvent.change(user, { target: { value: username } });
    fireEvent.change(pass, { target: { value: password } });
    return { box, user, pass };
  }

  it("보내는 순간 칸을 비우고, 값은 PUT 본문에만 실린다(저장소 · URL · 로그 · 화면에 없음)", async () => {
    serveCredential();
    const setItem = vi.spyOn(Storage.prototype, "setItem");
    const logs = (["log", "info", "warn", "error", "debug"] as const).map((k) => vi.spyOn(console, k));
    const { container } = render(<QuickTestAccount target={T1} />);
    const { box, user, pass } = await fillA(USERNAME, PASSWORD);
    expect(pass).toHaveAttribute("type", "password");
    // 대상 시험 계정 자격이라 브라우저 비밀번호 관리자에 들어가지 않게 한다(#842 경준 리뷰).
    for (const el of [user, pass]) {
      expect(el).toHaveAttribute("autocomplete", "off");
      expect(el).toHaveAttribute("data-1p-ignore");
      expect(el).toHaveAttribute("data-lpignore", "true");
    }
    // form 제출이 아니다(브라우저 비밀번호 저장 제안 · 주소창 query 로 새지 않게).
    expect(pass.closest("form")).toBeNull();
    fireEvent.click(box.getByRole("button", { name: "저장" }));
    // 응답을 기다리기 전에 이미 비어 있다.
    expect(user.value).toBe("");
    expect(pass.value).toBe("");
    await waitFor(() =>
      expect(api).toHaveBeenCalledWith(
        "/api/product/targets/t1/accounts/owner/credential",
        expect.objectContaining({ method: "PUT", body: JSON.stringify({ username: USERNAME, password: PASSWORD }) }),
      ),
    );
    expect(await box.findByText("저장함")).toBeInTheDocument();
    const leaked = (v: unknown) =>
      JSON.stringify(v ?? null).includes(PASSWORD) || JSON.stringify(v ?? null).includes(USERNAME);
    expect(container.innerHTML).not.toContain(PASSWORD);
    expect(container.innerHTML).not.toContain(USERNAME);
    expect(window.location.href).not.toContain(PASSWORD);
    expect(setItem.mock.calls.some(leaked)).toBe(false);
    for (const spy of logs) expect(spy.mock.calls.some(leaked)).toBe(false);
    setItem.mockRestore();
    for (const spy of logs) spy.mockRestore();
  });

  it("짧은 비밀번호도 따로 안내하지 않고 저장한다(#984 뒤 짧은 비밀번호 계정도 실행에 결속, 값 없음)", async () => {
    serveCredential();
    const { container } = render(<QuickTestAccount target={T1} />);
    const { box } = await fillA(USERNAME, "abcde");
    fireEvent.click(box.getByRole("button", { name: "저장" }));
    expect(await box.findByText("저장함")).toBeInTheDocument();
    expect(screen.queryByText(/자격은 등록했지만|바이트보다 짧/)).toBeNull();
    expect(container.innerHTML).not.toContain("abcde");
  });

  it("저장이 실패해도 칸은 비어 있고, 서버 사유를 한국어로 보인다", async () => {
    serveCredential(() => Promise.reject(new Error("account_not_found")));
    render(<QuickTestAccount target={T1} />);
    const { box, user, pass } = await fillA(USERNAME, PASSWORD);
    fireEvent.click(box.getByRole("button", { name: "저장" }));
    expect(await box.findByRole("alert")).toHaveTextContent(/계정을 찾지 못했습니다/);
    expect(user.value).toBe("");
    expect(pass.value).toBe("");
  });

  it("형식 밖 자격(빈 비밀번호)은 보내지 않고 칸을 비운다", async () => {
    serveCredential();
    render(<QuickTestAccount target={T1} />);
    const { box, user } = await fillA(USERNAME, "");
    fireEvent.click(box.getByRole("button", { name: "저장" }));
    expect(box.getByRole("alert")).toHaveTextContent(/자격 형식이 맞지 않습니다/);
    expect(user.value).toBe("");
    expect(api).not.toHaveBeenCalledWith(expect.stringContaining("/credential"), expect.anything());
  });

  it("서버가 credential_configured 를 참으로 주지 않으면 저장함으로 보이지 않는다", async () => {
    serveCredential(() => Promise.resolve({ account: { label: "owner" } }));
    render(<QuickTestAccount target={T1} />);
    const { box } = await fillA(USERNAME, PASSWORD);
    fireEvent.click(box.getByRole("button", { name: "저장" }));
    expect(await box.findByRole("alert")).toHaveTextContent(/자격 등록을 확인하지 못했습니다/);
    expect(box.queryByText("저장함")).toBeNull();
    expect(api).not.toHaveBeenCalledWith(expect.stringContaining("/role"), expect.anything());
  });
});
