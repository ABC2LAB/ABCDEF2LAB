import "@testing-library/jest-dom/vitest";
import { cleanup, render, screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

vi.mock("@/lib/diagnosis/api", async () => {
  const real = await vi.importActual<typeof import("@/lib/diagnosis/api")>("@/lib/diagnosis/api");
  return { ...real, apiFetch: vi.fn() };
});

import { apiFetch } from "@/lib/diagnosis/api";

import {
  AccountCoverageShapeError,
  accountSplitLines,
  getAccountCoverage,
  parseAccountCoverage,
} from "../live/accountCoverage";
import {
  AccountCoverageSection,
  accessCellText,
  coverageSummaryText,
  explorationText,
} from "../views/live/accountCoverageSection";

const api = vi.mocked(apiFetch);
afterEach(() => {
  api.mockReset();
  cleanup();
});

// 서버(url_account_coverage.go)가 만드는 모양 그대로: 세 계정 중 한 계정만 탐색, 관리자는 역할 재확인 대기 · 로그인 실패.
function sample() {
  return {
    format: "jindo.workbench-account-coverage/v1",
    journal: "verified",
    accounts: [
      {
        label: "svc-admin",
        role_reconfirm_required: true,
        exploration: {
          auth: "login_failed",
          state: "not_explored",
          requests: 0,
          confirmed_requests: 0,
          paths: 0,
          denied: 0,
        },
        diagnosis: { auth: "login_failed", requests: 1, responses: 1, denied: 0, unknown: 0, paths: 1 },
        unverified: ["role_reconfirm_required", "login_not_authenticated", "not_explored"],
      },
      {
        label: "tester-a",
        role: "member",
        exploration: {
          auth: "authenticated",
          state: "explored",
          requests: 7,
          confirmed_requests: 7,
          paths: 5,
          denied: 0,
        },
        diagnosis: { auth: "authenticated", requests: 2, responses: 1, denied: 0, unknown: 1, paths: 1 },
        unverified: [],
      },
      {
        label: "tester-b",
        role: "member",
        exploration: {
          auth: "not_attempted",
          state: "not_explored",
          requests: 0,
          confirmed_requests: 0,
          paths: 0,
          denied: 0,
        },
        diagnosis: { auth: "authenticated", requests: 2, responses: 2, denied: 1, unknown: 0, paths: 2 },
        unverified: ["not_explored"],
      },
    ],
    anonymous: {
      exploration: { auth: "", state: "", requests: 5, confirmed_requests: 0, paths: 4, denied: 0 },
      diagnosis: { requests: 1, responses: 1, denied: 1, unknown: 0, paths: 1 },
    },
    exploration: { known: true, status: "COMPLETED", coverage_known: true, mixed_sessions: 0 },
    diagnosis: { unattributed: 1, attribution_unknown: 1 },
    matrix: {
      columns: ["(anonymous)", "svc-admin", "tester-a", "tester-b", "(not_sent)"],
      rows: [
        {
          method: "GET",
          path: "/api/admin/users",
          cells: { "(anonymous)": { counts: { denied_observed: 1 }, last_status: 401 } },
        },
        {
          method: "GET",
          path: "/api/orders/1",
          cells: {
            "tester-a": { counts: { response_observed: 1, result_unknown: 1 }, last_status: 200 },
            "tester-b": { counts: { response_observed: 1 }, last_status: 200 },
          },
        },
        { method: "DELETE", path: "/api/orders/1", cells: { "(not_sent)": { counts: { blocked: 1 } } } },
      ],
      rows_omitted: 0,
      path_unavailable: 0,
    },
    summary: { entered: 3, authenticated: 2, explored: 1, diagnosed: 3, all_accounts_covered: false },
  };
}

// D3 측정 칸(url_account_split.go)까지 실은 모양: 결속 계정마다 로그인 수 한 줄, 모델 사용량 · 예산.
function withSplit() {
  return {
    ...sample(),
    split: {
      requests: {
        run_requests: 64,
        confirmation_cap: 16,
        exploration_cap: 24,
        exploration_requests: 20,
        diagnosis_requests: 5,
        confirmation_requests: 0,
      } as Record<string, number | null>,
      budget_blocked: 2 as number | null | string,
      login_known: true,
      login: {
        "svc-admin": { exploration: 0, diagnosis: 3, confirmation: 0, contrast_probes: 0 },
        "tester-a": { exploration: 1, diagnosis: 1, confirmation: 0, contrast_probes: 2 },
        "tester-b": { exploration: 0, diagnosis: 0, confirmation: 0, contrast_probes: 0 },
      } as Record<string, Record<string, number>>,
      login_unmatched: 1,
      model: {
        requests: 41,
        input_tokens: 120000,
        output_tokens: 9000,
        usage_known: false,
        unknown_usage_calls: 1,
        budget_requests: 60,
        budget_input_tokens: 200000,
        budget_output_tokens: 20000,
      } as Record<string, unknown> | null,
    },
  };
}

describe("D3 계정별 요청 편중 측정(multi-account-authorization §7, 측정만)", () => {
  it("측정 칸을 읽어 회차 몫 · 계정별 요청 · 예산 · 모델 사용을 수로만 적는다", () => {
    const c = parseAccountCoverage(withSplit());
    expect(c.split?.login["tester-a"]).toEqual({
      exploration: 1,
      diagnosis: 1,
      confirmation: 0,
      contrastProbes: 2,
      confirmationBorrowed: 0,
    });
    expect(accountSplitLines(c)).toEqual([
      "요청 몫(측정만, 계정별 한도 없음) / 회차 대상 요청 64건 중 탐색 20/24건 / 진단 5건 / 확정 0/16건",
      "계정별 요청 / 비로그인 탐색 5 / 진단 1 / svc-admin 탐색 0 / 진단 1 / 로그인 3 / tester-a 탐색 7 / 진단 2 / 로그인 2 / 대조 시도 2 / tester-b 탐색 0 / 진단 2 / 로그인 0",
      "예산 소진으로 보내지 않은 시도 2건 / 계정에 묶지 못한 로그인 1건 / 모델 호출 41/60회 / 입력 토큰 120000/200000 / 출력 토큰 9000/20000 / 토큰은 1회 호출을 예약 상한으로 정산한 상한값",
    ]);
    // 이 칸이 없는 옛 서버 응답은 측정 글을 내지 않는다.
    expect(accountSplitLines(parseAccountCoverage(sample()))).toEqual([]);
  });

  // 민준 #1270 조건 3: 형제 검증 방법을 빌린 확정 로그인은 자기 방법 로그인과 구별해 보인다(문구는 재상 · 경준 확인 대상).
  it("빌린 방법으로 한 확정 로그인 수를 로그인 수 옆에 따로 적는다", () => {
    const x = withSplit();
    Object.assign(x.split.login["svc-admin"], { confirmation: 2, confirmation_borrowed: 2 });
    const c = parseAccountCoverage(x);
    expect(c.split?.login["svc-admin"]).toMatchObject({ confirmation: 2, confirmationBorrowed: 2 });
    expect(accountSplitLines(c)[1]).toContain("svc-admin 탐색 0 / 진단 1 / 로그인 5(빌린 방법 2) / tester-a");
    expect(accountSplitLines(c)[1]).toContain("tester-a 탐색 7 / 진단 2 / 로그인 2 / 대조 시도 2");
  });

  it("모르는 수는 0으로 바꾸지 않고 '모름'으로 적는다", () => {
    const x = withSplit();
    Object.assign(x.split.requests, {
      exploration_requests: null,
      diagnosis_requests: null,
      confirmation_requests: null,
    });
    Object.assign(x.split, { budget_blocked: null, login_known: false, login: {}, login_unmatched: 0, model: null });
    Object.assign(x, {
      exploration: { known: true, status: "STOPPED", reason: "cap_exhausted", coverage_known: true, mixed_sessions: 0 },
    });
    Object.assign(x.accounts[2].exploration, { state: "not_explored_budget" });
    const lines = accountSplitLines(parseAccountCoverage(x));
    expect(lines[0]).toBe(
      "요청 몫(측정만, 계정별 한도 없음) / 회차 대상 요청 64건 중 탐색 모름(상한 24건) / 진단 모름 / 확정 모름(몫 16건)",
    );
    expect(lines[1]).toContain("tester-a 탐색 7 / 진단 2 / 로그인 모름");
    expect(lines[2]).toBe(
      "탐색이 상한에서 멈춤 / 탐색 상한으로 못 본 계정 tester-b / 예산 소진 차단 수 모름 / 모델 사용량 모름",
    );
  });

  // 탐색 상태 · 로그인 결과는 서버가 내는 값만 받는다(#689). 빈 값(비로그인 줄)과 기록 확인 불가는 정상값이다
  it("탐색 상태 · 로그인 결과가 서버 목록 밖이면 응답 전체를 받지 않고, 빈 값 · history_unavailable 은 받는다", () => {
    for (const mutate of [
      (x: ReturnType<typeof sample>) => Object.assign(x.accounts[1].exploration as object, { state: "explored_fully" }),
      (x: ReturnType<typeof sample>) => Object.assign(x.accounts[1].exploration as object, { auth: "logged_in" }),
      (x: ReturnType<typeof sample>) => Object.assign(x.accounts[1].diagnosis, { auth: "ok" }),
    ]) {
      const x = sample();
      mutate(x);
      expect(() => parseAccountCoverage(x)).toThrow(AccountCoverageShapeError);
    }
    const ok = sample();
    Object.assign(ok.accounts[1].exploration as object, { auth: "history_unavailable" });
    const parsed = parseAccountCoverage(ok);
    expect(parsed.accounts[1].exploration?.auth).toBe("history_unavailable");
    expect(parsed.anonymous.exploration?.state).toBe("");
  });

  // #1052 리뷰 P3-1: 로그인 직후 확인 요청 1건만으로도 '탐색함'이 될 수 있어 확인 요청 수를 같이 보인다
  it("탐색 칸은 상태 · 요청 수와 함께 그 계정 세션으로 확인된 요청 수를 보인다", () => {
    const x = sample();
    Object.assign(x.accounts[1].exploration as object, { requests: 1, confirmed_requests: 1, paths: 1 });
    const a = parseAccountCoverage(x).accounts[1];
    expect(explorationText(a.exploration as NonNullable<typeof a.exploration>)).toBe(
      "탐색함 / 요청 1 / 그 계정 세션 확인 1",
    );
  });

  it("측정 칸 모양이 어긋나면 응답 전체를 받지 않는다", () => {
    const bad: Array<(x: ReturnType<typeof withSplit>) => void> = [
      (x) => Object.assign(x.split, { per_account_limit: 10 }), // 한도 칸은 없다
      (x) => Object.assign(x.split.requests, { run_requests: -1 }),
      (x) => Object.assign(x.split, { budget_blocked: "2" }),
      (x) =>
        Object.assign(x.split.login, {
          "tester-z": { exploration: 0, diagnosis: 0, confirmation: 0, contrast_probes: 0 },
        }),
      (x) => delete x.split.login["tester-b"], // 알 때는 결속 계정마다 한 줄
      // 줄 수는 같아도 결속 계정 하나가 빠지고 모르는 라벨이 들어오면 받지 않는다(#1075 재상 리뷰)
      (x) => {
        delete x.split.login["tester-b"];
        Object.assign(x.split.login, {
          "tester-z": { exploration: 0, diagnosis: 0, confirmation: 0, contrast_probes: 0 },
        });
      },
      (x) => Object.assign(x.split, { login_known: false }), // 모를 때는 비어 있어야 함
      (x) => Object.assign(x.split.login["tester-a"], { biased: 1 }),
      // 빌린 방법 수는 확정 로그인 수를 넘을 수 없다
      (x) => Object.assign(x.split.login["tester-a"], { confirmation: 1, confirmation_borrowed: 2 }),
      (x) => Object.assign(x.split.login["tester-a"], { confirmation_borrowed: -1 }),
      (x) => ((x.split.model as Record<string, unknown>).usage_known = "no"),
      (x) => delete (x.split.model as Record<string, unknown>).budget_requests,
    ];
    for (const mutate of bad) {
      const x = withSplit();
      mutate(x);
      expect(() => parseAccountCoverage(x)).toThrow(AccountCoverageShapeError);
    }
  });

  it("구획: 기존 계정 표 아래 안내 문단으로만 싣는다(새 표 · 배치 없음)", async () => {
    api.mockResolvedValueOnce(withSplit() as never);
    render(<AccountCoverageSection taskId="9" active />);
    const section = await screen.findByRole("region", { name: "계정별 진단 현황" });
    const line = await within(section).findByText(/^요청 몫\(측정만, 계정별 한도 없음\)/);
    expect(line.tagName).toBe("P");
    expect(line.closest("table")).toBeNull();
    expect(within(section).getByText(/^계정별 요청 \/ 비로그인/)).toBeInTheDocument();
    expect(section.querySelectorAll("table").length).toBe(2);
  });
});

describe("계정별 진단 현황 seam (multi-account-authorization §3-1)", () => {
  it("서버 모양을 그대로 읽는다", () => {
    const c = parseAccountCoverage(sample());
    expect(c.accounts.map((a) => [a.label, a.role, a.roleReconfirmRequired])).toEqual([
      ["svc-admin", null, true],
      ["tester-a", "member", false],
      ["tester-b", "member", false],
    ]);
    expect(c.matrix.rows[1].cells["tester-a"]).toEqual({
      counts: { response_observed: 1, result_unknown: 1 },
      lastStatus: 200,
    });
    expect(c.summary.allAccountsCovered).toBe(false);
  });

  it("모양 밖이면 응답 전체를 받지 않는다(판정 어휘 · 열 순서 · 짝)", () => {
    const bad: Array<(x: ReturnType<typeof sample>) => void> = [
      (x) => Object.assign(x, { extra: 1 }),
      (x) => Object.assign(x, { format: "other/v1" }),
      // 칸 상태에 판정 어휘가 오면 받지 않는다
      (x) =>
        Object.assign((x.matrix.rows[1].cells as unknown as Record<string, { counts: object }>)["tester-a"].counts, {
          confirmed: 1,
        }),
      (x) => x.matrix.columns.reverse(),
      (x) => x.matrix.columns.push("(other)"),
      (x) => Object.assign(x.accounts[0], { role: "admin" }), // 재확인 필요인데 역할
      (x) => Object.assign(x.accounts[1], { role: "root" }),
      (x) => x.accounts[1].unverified.push("vulnerable"),
      (x) => Object.assign(x.accounts[2], { label: "tester-a" }),
      (x) => Object.assign(x.matrix.rows[0], { path: "api/admin" }),
      (x) => Object.assign(x.accounts[1].exploration, { paths_capped: false }),
      (x) => x.matrix.rows.push({ ...x.matrix.rows[0] }),
      (x) => Object.assign(x.summary, { entered: -1 }),
      (x) => Object.assign(x.matrix.rows[2].cells, { "tester-z": { counts: {} } }),
    ];
    for (const mutate of bad) {
      const x = sample();
      mutate(x);
      expect(() => parseAccountCoverage(x)).toThrow(AccountCoverageShapeError);
    }
  });

  it("작업 번호 형식 밖이면 보내지 않는다", async () => {
    await expect(getAccountCoverage("01")).rejects.toThrow(AccountCoverageShapeError);
    expect(api).not.toHaveBeenCalled();
  });

  it("칸 글은 관찰만 말하고 요청 없는 칸은 '요청 안 함'이다", () => {
    expect(accessCellText(undefined)).toBe("요청 안 함");
    expect(accessCellText({ counts: { response_observed: 1, result_unknown: 1 }, lastStatus: 200 })).toBe(
      "응답 관찰 1 / 결과 불명 1 (200)",
    );
    expect(coverageSummaryText(parseAccountCoverage(sample()))).toContain("다중 계정 진단 완료가 아닙니다");
  });

  it("구획: 계정별 미검증 사유와 행렬을 그리고 판정처럼 보이는 글을 쓰지 않는다", async () => {
    api.mockResolvedValueOnce(sample() as never);
    render(<AccountCoverageSection taskId="9" active />);
    const section = await screen.findByRole("region", { name: "계정별 진단 현황" });
    expect(api).toHaveBeenCalledWith("/api/tasks/9/account-coverage", expect.objectContaining({ cache: "no-store" }));
    const accounts = within(await within(section).findByRole("table", { name: "계정별 로그인 / 탐색 / 진단" }));
    const admin = accounts.getByText("svc-admin").closest("tr") as HTMLElement;
    expect(within(admin).getByText("다시 확인 필요")).toBeInTheDocument();
    expect(
      within(admin).getByText(/역할 다시 확인 필요 \/ 로그인 성공 확인 안 됨 \/ 이 계정으로 탐색 안 함/),
    ).toBeInTheDocument();
    const matrix = within(within(section).getByRole("table", { name: "요청 경로 × 계정 접근 관찰" }));
    expect(matrix.getByText("비로그인")).toBeInTheDocument();
    const order = matrix.getByText("GET /api/orders/1").closest("tr") as HTMLElement;
    expect(within(order).getAllByText("요청 안 함").length).toBe(3); // 비로그인 · 관리자 · 보내지 않음
    expect(within(order).getByText("응답 관찰 1 (200)")).toBeInTheDocument();
    expect(within(section).getByText(/다중 계정 진단 완료가 아닙니다/)).toBeInTheDocument();
    // 제목 괄호 덧말과 밑 설명 문단('그 계정 세션으로 실제로 보낸 요청만 셉니다 …')은 뺐다(사용자 12/16)
    expect(within(section).getByRole("heading", { level: 2 })).toHaveTextContent(/^계정별 진단 현황$/);
    expect(section).not.toHaveTextContent(/실제로 보낸 요청만 셉니다|칸은 관찰이고 판정이 아닙니다/);
    // 표 칸은 관찰만 말한다
    const tables = section.querySelectorAll("table");
    for (const t of tables) {
      for (const word of ["확정", "취약", "접근 성공", "정상 접근통제", "위반"])
        expect(t.textContent ?? "").not.toContain(word);
    }
  });

  it("저널 검증 실패는 진단 0건으로 표시하지 않고 범위를 모름으로 둔다", async () => {
    const x = sample();
    x.journal = "invalid";
    x.matrix.rows = [];
    x.summary.diagnosed = 0;
    for (const a of x.accounts) {
      a.diagnosis.requests = 0;
      a.unverified.push("diagnosis_record_unavailable");
    }
    api.mockResolvedValueOnce(x as never);
    render(<AccountCoverageSection taskId="9" active />);
    const section = within(await screen.findByRole("region", { name: "계정별 진단 현황" }));
    expect(await section.findByText(/진단 기록을 확인할 수 없어/)).toBeInTheDocument();
    expect(section.getAllByText("기록 확인 불가").length).toBe(3);
    expect(section.queryByText(/진단 요청 기록이 아직 없습니다/)).toBeNull();
    expect(section.queryByRole("table", { name: "요청 경로 × 계정 접근 관찰" })).toBeNull();
  });

  it("읽은 뒤에도 다시 읽기 버튼으로 점검 중 수치를 갱신한다", async () => {
    const next = sample();
    next.accounts[2].exploration.requests = 3;
    next.accounts[2].exploration.confirmed_requests = 2;
    api.mockResolvedValueOnce(sample() as never).mockResolvedValueOnce(next as never);
    render(<AccountCoverageSection taskId="9" active />);
    const section = within(await screen.findByRole("region", { name: "계정별 진단 현황" }));
    await section.findByRole("table", { name: "계정별 로그인 / 탐색 / 진단" });
    section.getByRole("button", { name: "계정별 현황 다시 읽기" }).click();
    await vi.waitFor(() => expect(api).toHaveBeenCalledTimes(2));
  });

  it("같은 작업 재조회가 실패하면 이전 계정 행렬을 현재 현황으로 남기지 않는다", async () => {
    api.mockResolvedValueOnce(sample() as never).mockRejectedValueOnce(new Error("temporary read failure"));
    const { rerender } = render(<AccountCoverageSection taskId="9" active />);
    expect(await screen.findByRole("table", { name: "요청 경로 × 계정 접근 관찰" })).toBeInTheDocument();
    rerender(<AccountCoverageSection taskId="9" active={false} />);
    rerender(<AccountCoverageSection taskId="9" active />);
    expect(await screen.findByText(/계정별 현황을 읽지 못했습니다/)).toBeInTheDocument();
    expect(screen.queryByRole("table", { name: "요청 경로 × 계정 접근 관찰" })).toBeNull();
  });
});
