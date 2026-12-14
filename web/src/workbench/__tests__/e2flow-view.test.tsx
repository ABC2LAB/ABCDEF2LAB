import "@testing-library/jest-dom/vitest";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import { ApiError, apiFetch } from "@/lib/diagnosis/api";
import { e2Attempt, e2Flow } from "@/lib/diagnosis/e2flow-fixtures";

import { resetUrl, useUrl } from "../live/urlDiagnosis";
import { type Shell, ShellContext, type View } from "../shell";
import { UrlE2FlowLive } from "../views/live/UrlE2FlowLive";
import s from "../workbench.module.css";

/** 전송 통제 흐름 화면은 보일 때(경로 e2flow)만 읽는다(1차 리허설 F5). */
function at(route: View = "e2flow") {
  const shell = {
    route,
    navSeq: 1,
    narrow: false,
    phone: false,
    reduce: false,
    inspOpen: false,
    railOpen: false,
    railNewAtRoute: false,
    goTo: () => undefined,
    openInsp: () => undefined,
    closeInsp: () => undefined,
    openRail: () => undefined,
    closeRail: () => undefined,
    foldRail: () => undefined,
    dashPick: () => undefined,
  } as Shell;
  return (
    <ShellContext.Provider value={shell}>
      <UrlE2FlowLive />
    </ShellContext.Provider>
  );
}
vi.mock("@/lib/diagnosis/api", async (original) => ({
  ...(await original<typeof import("@/lib/diagnosis/api")>()),
  apiFetch: vi.fn(),
}));
beforeEach(() => {
  vi.resetAllMocks();
  resetUrl();
  useUrl.setState({ job: { task_id: "42" } as never });
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
});
it("실제 task·16사유·10누계·시도와 (이전 기록의) 가린 경로를 표시한다", async () => {
  vi.mocked(apiFetch).mockResolvedValue(
    e2Flow({ omitted_calls: 7, model_writes: { responded_2xx: 2, unverified: 1 } }),
  );
  const { container } = render(at());
  expect(await screen.findByText("a".repeat(32))).toBeInTheDocument();
  expect(screen.getByText("GET /orders/{id}")).toBeInTheDocument();
  expect(screen.getByText(/오래된 호출 7개는 목록에서 뺐습니다/)).toBeInTheDocument();
  expect(screen.getByText(/데이터를 바꾸는 요청 2xx 응답 2건 \/ 결과 확인 필요 1건/)).toBeInTheDocument();
  expect(screen.queryByText(/예시 데이터/)).toBeNull();
  // 위 안내 상자 / 설명 문장 / 마지막 사건 번호는 뺐다(사용자 12/15 가독성)
  expect(container.textContent).not.toMatch(/명령 원문|화면용 저널 누계|마지막 사건 번호|E③ 확정 단계/);
  // 오른쪽 패널(맨 위 요청): 한 문장 → 보낸 과정(정책 검사 / 연결 / 요청 / 응답) → 기록, 기록 번호는 접어 둔다
  const panel = screen.getByRole("complementary", { name: "요청 상세" });
  const kv = (k: string) => within(panel).getByText(k, { selector: "dt" }).nextElementSibling;
  expect(within(panel).getByText("보냈고 대상이 응답했습니다.")).toBeInTheDocument();
  expect(kv("정책 검사")).toHaveTextContent(/^통과$/);
  expect(kv("응답")).toHaveTextContent(/^200끝까지 받음$/);
  expect(kv("적용 규칙")).toHaveTextContent(/^read$/);
  expect(within(panel).getByText("아직 끝나지 않은 호출이라 결과가 바뀔 수 있습니다.")).toBeInTheDocument();
  expect(kv("호출 상태")).toHaveTextContent(/^진행 중$/);
  expect(kv("호출 상태")?.closest("details")).not.toHaveAttribute("open");
  expect(vi.mocked(apiFetch).mock.calls[0][0]).toBe("/api/tasks/42/e2-flow");
});
it("시도 행에 실제 요청 경로 원문을 보이고, 서로 다른 경로를 가른다 — 원문이 없으면 까닭만", async () => {
  const f = e2Flow({ last_index: 5 });
  f.counts = { ...f.counts, attempts: 5, allowed: 4, denied: 1, forward_attempted: 4, responses: 4 };
  f.calls[0].attempts = [
    e2Attempt({ attempt_id: "1".repeat(32), index: 1, path_pattern: "/users/123" }),
    e2Attempt({ attempt_id: "2".repeat(32), index: 2, path_pattern: "/users/456" }),
    e2Attempt({
      attempt_id: "3".repeat(32),
      index: 3,
      decision: "denied",
      reason: "policy_denied",
      forward_attempted: false,
      request_written: false,
      response_received: false,
      response_complete: false,
      status_code: 0,
      path_pattern: "/api/orders/789/items",
    }),
    e2Attempt({ attempt_id: "4".repeat(32), index: 4, path_pattern: "/{protected}" }),
    e2Attempt({ attempt_id: "5".repeat(32), index: 5, path_pattern: "/{too_long}" }),
  ];
  vi.mocked(apiFetch).mockResolvedValue(f);
  const { container } = render(at());
  // 요청마다 한 줄(사용자 12/14): 경로 칸에 원문, 원문이 없으면 까닭만
  const list = await screen.findByRole("region", { name: "요청 기록" });
  const row = (text: string) => within(list).getByText(text).closest("button") as HTMLElement;
  for (const p of ["/users/123", "/users/456", "/api/orders/789/items"]) expect(row(p)).toHaveTextContent(`GET${p}`);
  expect(row("경로 표시 안 함(보호 값 포함)")).toBeInTheDocument();
  expect(row("경로가 너무 김(원문 미기록)")).toBeInTheDocument();
  expect(screen.queryByText(/\{protected\}/)).toBeNull();
  // 차단된 시도는 경로가 보여도 보낸 요청으로 분류하지 않는다
  expect(row("/api/orders/789/items").getAttribute("data-class")).toBe("deny");
  // 판정과 사유는 '결과' 한 칸: 딱지 '막음' + 까닭(사용자 12/15)
  expect(row("/api/orders/789/items")).toHaveTextContent("막음정책 밖(범위/메서드/위험 요청)");
  expect(within(row("/users/123")).getByText("보냄")).toBeInTheDocument();
  // 보내고 다 받은 줄은 까닭을 비운다(응답 칸 상태 코드로 충분)
  expect(row("/users/123")).not.toHaveTextContent("응답 받음");
  // 최근 것이 위(같은 시간이면 사건 번호가 큰 것이 위), 오른쪽 패널은 처음엔 맨 위 요청
  expect([...list.querySelectorAll("button[data-class]")].map((b) => b.children[2]?.textContent)).toEqual([
    "경로가 너무 김(원문 미기록)",
    "경로 표시 안 함(보호 값 포함)",
    "/api/orders/789/items",
    "/users/456",
    "/users/123",
  ]);
  const panel = screen.getByRole("complementary", { name: "요청 상세" });
  expect(within(panel).getByText("GET 경로가 너무 김(원문 미기록)")).toBeInTheDocument();
  fireEvent.click(row("/api/orders/789/items"));
  expect(within(panel).getByText("GET /api/orders/789/items")).toBeInTheDocument();
  expect(within(panel).getByText("보내기 전에 막았습니다. 대상에는 나가지 않았습니다.")).toBeInTheDocument();
  expect(within(panel).getByText("3".repeat(32))).toBeInTheDocument();
  expect(within(panel).queryByText("GET 경로가 너무 김(원문 미기록)")).toBeNull();
  expect(row("/api/orders/789/items")).toHaveAttribute("aria-current", "true");
  expect(row("/users/123")).not.toHaveAttribute("aria-current");
  // 경로 틀 안내는 '요청 기록' 제목 옆 (?) 안으로
  expect(container.textContent).toMatch(/이전 회차 기록은 경로의 값을 가린 틀\(\/users\/\{id\}\)로 보일 수 있습니다/);
});
it("위 숫자 칸 넷은 서버 누계로 센다: 보낸 요청 = 전체 − 막음 − 결과 불명 / 실패, 맞지 않으면 '—'(사용자 12/15)", async () => {
  const f = e2Flow();
  f.counts = { ...f.counts, attempts: 10, allowed: 7, denied: 2, unsupported: 1, unknown: 1, transient: 1 };
  vi.mocked(apiFetch).mockResolvedValue(f);
  const { container, unmount } = render(at());
  await screen.findByText("a".repeat(32));
  const cell = (id: string) => container.querySelector(`#${id}`)?.textContent;
  expect([cell("efTotal"), cell("efSent"), cell("efBlocked"), cell("efUnsure")]).toEqual(["10", "5", "3", "2"]);
  expect(screen.queryByText("수가 맞지 않음")).toBeNull();
  unmount();
  f.counts = { ...f.counts, attempts: 2 };
  vi.mocked(apiFetch).mockResolvedValue(f);
  const again = render(at());
  await screen.findByText("a".repeat(32));
  expect(again.container.querySelector("#efSent")?.textContent).toBe("—");
  expect(screen.getByText("수가 맞지 않음")).toBeInTheDocument();
});
it("결과로 거르기: 보냄 / 막음은 늘 두고 나머지는 있을 때만, 다시 누르면 전체(사용자 12/15)", async () => {
  const f = e2Flow({ last_index: 4 });
  f.calls[0].attempts = [
    e2Attempt({ attempt_id: "1".repeat(32), index: 1, path_pattern: "/a" }),
    e2Attempt({ attempt_id: "2".repeat(32), index: 2, path_pattern: "/b", reason: "unknown" }),
    e2Attempt({ attempt_id: "3".repeat(32), index: 3, path_pattern: "/c" }),
  ];
  vi.mocked(apiFetch).mockResolvedValue(f);
  render(at());
  const list = await screen.findByRole("region", { name: "요청 기록" });
  const fil = within(list).getByRole("group", { name: "결과로 거르기" });
  expect(
    within(fil)
      .getAllByRole("button")
      .map((b) => b.textContent),
  ).toEqual(["보냄", "막음", "결과 불명"]);
  const paths = () => [...list.querySelectorAll("button[data-class]")].map((b) => b.children[2]?.textContent);
  expect(paths()).toEqual(["/c", "/b", "/a"]);
  fireEvent.click(within(fil).getByRole("button", { name: "결과 불명" }));
  expect(paths()).toEqual(["/b"]);
  // 오른쪽 패널도 거른 목록의 맨 위로
  expect(within(screen.getByRole("complementary", { name: "요청 상세" })).getByText("GET /b")).toBeInTheDocument();
  fireEvent.click(within(fil).getByRole("button", { name: "막음" }));
  expect(within(list).getByText("막은 요청이 없습니다.")).toBeInTheDocument();
  expect(within(fil).getByRole("button", { name: "막음" })).toHaveAttribute("aria-pressed", "true");
  fireEvent.click(within(fil).getByRole("button", { name: "막음" }));
  expect(paths()).toEqual(["/c", "/b", "/a"]);
});
it("요청 기록 목록은 칸 안에서 스크롤하고(.log), 요청 없이 끝난 호출도 한 줄로 남긴다", async () => {
  const f = e2Flow();
  f.calls = [...f.calls, { call_ref: "call-2", intent_id: 11, closed: true, closed_index: 2, attempts: [] }];
  vi.mocked(apiFetch).mockResolvedValue(f);
  render(at());
  const list = await screen.findByRole("region", { name: "요청 기록" });
  const box = list.querySelector("button[data-class]")?.parentElement as HTMLElement;
  expect(box).toHaveClass(s.log);
  expect(within(box).getByText("call-2").parentElement).toHaveTextContent("요청 없이 끝난 AI 호출 call-2");
});
it("more=true는 즉시 다음 index를 읽고 같은 시도를 교체한다", async () => {
  const first = e2Flow({ last_index: 10, more: true });
  first.calls[0].attempts = [e2Attempt({ index: 9, stage: "intent" })];
  const second = e2Flow({ last_index: 11 });
  second.calls[0].attempts = [e2Attempt({ index: 11, path_pattern: "" })];
  vi.mocked(apiFetch).mockResolvedValueOnce(first).mockResolvedValue(second);
  render(at());
  expect(await screen.findByText("GET 경로 없음")).toBeInTheDocument();
  expect(screen.getAllByText("a".repeat(32))).toHaveLength(1);
  expect(vi.mocked(apiFetch).mock.calls[1][0]).toBe("/api/tasks/42/e2-flow?after=10");
});
it("송신 뒤 감사 실패는 차단 성공으로 보이지 않는다", async () => {
  const f = e2Flow();
  f.calls[0].attempts = [e2Attempt({ decision: "denied", reason: "audit_failed", path_pattern: "" })];
  vi.mocked(apiFetch).mockResolvedValue(f);
  const { container } = render(at());
  await screen.findByText("a".repeat(32));
  expect(container.querySelector('[data-class="unknown"]')).not.toBeNull();
  expect(container.querySelector('[data-class="deny"]')).toBeNull();
});
it("저널 검증 실패는 이미 보인 사건도 제거한다", async () => {
  vi.useFakeTimers();
  vi.mocked(apiFetch)
    .mockResolvedValueOnce(e2Flow())
    .mockResolvedValue(e2Flow({ journal: "invalid" }));
  render(at());
  await act(async () => {
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(screen.getByText("a".repeat(32))).toBeInTheDocument();
  await act(async () => {
    await vi.advanceTimersByTimeAsync(2000);
  });
  expect(screen.getByRole("alert")).toHaveTextContent("전송 기록 검증 실패");
  expect(screen.queryByText("a".repeat(32))).toBeNull();
  expect(screen.queryByRole("region", { name: "전송 통제 요약" })).toBeNull();
});
it("task 변경은 사건·커서를 초기화하고 늦은 이전 task 응답을 버린다", async () => {
  let release: (value: unknown) => void = () => {
    // 첫 요청에서 지연 응답으로 바꾼다.
  };
  vi.mocked(apiFetch).mockImplementation((path) =>
    String(path).includes("/42/")
      ? new Promise((resolve) => {
          release = resolve;
        })
      : (Promise.resolve(e2Flow({ calls: [] })) as never),
  );
  render(at());
  await waitFor(() => expect(apiFetch).toHaveBeenCalledTimes(1));
  act(() => useUrl.setState({ job: { task_id: "43" } as never }));
  await screen.findByText(/기록된 요청이 없습니다/);
  await act(async () => release(e2Flow()));
  expect(screen.getByText(/기록된 요청이 없습니다/)).toBeInTheDocument();
  expect(screen.queryByText("a".repeat(32))).toBeNull();
  expect(vi.mocked(apiFetch).mock.calls[1][0]).toBe("/api/tasks/43/e2-flow");
});
it("실제 작업 없이는 호출이나 예시 데이터가 없다", () => {
  useUrl.setState({ job: null });
  render(at());
  expect(screen.getByText(/실제 진단 작업을 선택/)).toBeInTheDocument();
  expect(apiFetch).not.toHaveBeenCalled();
});

it("실제 allowed+complete intent는 응답 받음이나 송신 없음으로 표시하지 않는다", async () => {
  const f = e2Flow();
  f.counts = {
    attempts: 0,
    allowed: 0,
    denied: 0,
    unsupported: 0,
    forward_attempted: 0,
    responses: 0,
    unknown: 0,
    transient: 0,
    withheld: 0,
    calls: 1,
  };
  f.calls[0].attempts = [
    e2Attempt({
      stage: "intent",
      reason: "complete",
      decision: "allowed",
      forward_attempted: false,
      request_written: false,
      response_received: false,
      response_complete: false,
      status_code: 0,
    }),
  ];
  vi.mocked(apiFetch).mockResolvedValue(f);
  const { container } = render(at());
  await screen.findByText("a".repeat(32));
  expect(screen.getByText("보내기 전 판정만 기록됐습니다. 보냈는지, 응답이 왔는지는 모릅니다.")).toBeInTheDocument();
  expect(screen.getByText("보내기 전 판정만 있음")).toBeInTheDocument();
  // 보낸 과정 줄은 두지 않는다(응답 받음 / 송신 없음으로 읽히지 않게)
  const panel = screen.getByRole("complementary", { name: "요청 상세" });
  for (const k of ["정책 검사", "연결", "요청", "응답", "까닭"])
    expect(within(panel).queryByText(k, { selector: "dt" })).toBeNull();
  expect(container.querySelector('[data-class="allow"]')).toBeNull();
  expect(screen.queryByText(/사유 응답 받음/)).toBeNull();
  expect(screen.queryByText(/요청 쓰기 없음/)).toBeNull();
});
it("실제 연결 시도 true인 TCP/TLS 실패를 송신 실패로 표시한다", async () => {
  const f = e2Flow();
  f.counts = { ...f.counts, responses: 0, transient: 1 };
  f.calls[0].attempts = [
    e2Attempt({
      reason: "transport_failed",
      forward_attempted: true,
      request_written: false,
      response_received: false,
      response_complete: false,
      status_code: 0,
    }),
  ];
  vi.mocked(apiFetch).mockResolvedValue(f);
  const { container } = render(at());
  await screen.findByText("a".repeat(32));
  expect(container.querySelector('[data-class="transient"]')).not.toBeNull();
});
it("more인데 커서가 늘지 않으면 반복을 중단하고 이전 사건을 지운다", async () => {
  vi.useFakeTimers();
  vi.mocked(apiFetch)
    .mockResolvedValueOnce(e2Flow())
    .mockResolvedValueOnce(e2Flow({ more: true }))
    .mockResolvedValue(e2Flow({ last_index: 3, calls: [] }));
  render(at());
  await act(async () => {
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(screen.getByText("a".repeat(32))).toBeInTheDocument();
  await act(async () => {
    await vi.advanceTimersByTimeAsync(2000);
  });
  expect(screen.getByRole("alert")).toHaveTextContent("확인하지 못했습니다");
  expect(screen.queryByText("a".repeat(32))).toBeNull();
  expect(apiFetch).toHaveBeenCalledTimes(2);
});
it("조회 실패 후 이전 사건·커서를 버리고 첫 페이지로 재조회한다", async () => {
  vi.useFakeTimers();
  vi.mocked(apiFetch)
    .mockResolvedValueOnce(e2Flow())
    .mockRejectedValueOnce(new Error("fixed-failure"))
    .mockResolvedValue(e2Flow({ last_index: 3, calls: [] }));
  render(at());
  await act(async () => {
    await vi.advanceTimersByTimeAsync(0);
  });
  await act(async () => {
    await vi.advanceTimersByTimeAsync(2000);
  });
  expect(screen.queryByText("a".repeat(32))).toBeNull();
  expect(screen.getByRole("alert")).toBeInTheDocument();
  await act(async () => {
    await vi.advanceTimersByTimeAsync(2000);
  });
  expect(vi.mocked(apiFetch).mock.calls[2][0]).toBe("/api/tasks/42/e2-flow");
  expect(screen.queryByText("a".repeat(32))).toBeNull();
});
it("task가 바뀐 렌더부터 이전 사건을 숨긴다", async () => {
  vi.mocked(apiFetch)
    .mockResolvedValueOnce(e2Flow())
    .mockImplementation(
      () =>
        new Promise(() => {
          // 재조회 응답을 대기 상태로 유지한다.
        }),
    );
  render(at());
  await screen.findByText("a".repeat(32));
  act(() => useUrl.setState({ job: { task_id: "43" } as never }));
  expect(screen.queryByText("a".repeat(32))).toBeNull();
});

it("숨겨진 채 붙어 있을 때는 e2-flow를 부르지 않는다(1차 리허설 F5: 2초마다 404가 수백 건 쌓였다)", async () => {
  vi.mocked(apiFetch).mockResolvedValue(e2Flow());
  const view = render(at("dashboard"));
  await act(async () => {
    await Promise.resolve();
  });
  expect(apiFetch).not.toHaveBeenCalled();
  view.rerender(at("e2flow"));
  expect(await screen.findByText("a".repeat(32))).toBeInTheDocument();
});

it("첫 진단 의도 전 404는 실패가 아니라 '진단 요청 전'으로 보이고 10초 뒤 다시 본다", async () => {
  vi.useFakeTimers();
  vi.mocked(apiFetch)
    .mockRejectedValueOnce(new ApiError(404, "전송 통제 기록이 아직 없습니다"))
    .mockResolvedValue(e2Flow());
  render(at());
  await act(async () => {
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(screen.getByRole("status")).toHaveTextContent(/진단 요청 전 \/ 아직 전송 통제 기록이 없습니다/);
  expect(screen.queryByRole("alert")).toBeNull();
  await act(async () => {
    await vi.advanceTimersByTimeAsync(2000);
  });
  expect(apiFetch).toHaveBeenCalledTimes(1); // 2초 간격이 아니라 10초 뒤에
  await act(async () => {
    await vi.advanceTimersByTimeAsync(8000);
  });
  expect(apiFetch).toHaveBeenCalledTimes(2);
  expect(screen.getByText("a".repeat(32))).toBeInTheDocument();
});

it("404가 아닌 실패는 지금처럼 실패로 보인다", async () => {
  vi.mocked(apiFetch).mockRejectedValue(new ApiError(503, "x"));
  render(at());
  expect(await screen.findByRole("alert")).toHaveTextContent(/전송 통제 흐름을 확인하지 못했습니다/);
});

it("저널 없음(none) 응답도 '진단 요청 전'으로 보이고 10초 뒤 다시 본다", async () => {
  vi.useFakeTimers();
  const none = {
    ...e2Flow(),
    journal: "none",
    last_index: 0,
    calls: [],
    counts: Object.fromEntries(Object.keys(e2Flow().counts).map((k) => [k, 0])),
  };
  vi.mocked(apiFetch).mockResolvedValueOnce(none).mockResolvedValue(e2Flow());
  render(at());
  await act(async () => {
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(screen.getByRole("status")).toHaveTextContent(/진단 요청 전 \/ 아직 전송 통제 기록이 없습니다/);
  expect(screen.queryByRole("alert")).toBeNull();
  await act(async () => {
    await vi.advanceTimersByTimeAsync(2000);
  });
  expect(apiFetch).toHaveBeenCalledTimes(1);
  await act(async () => {
    await vi.advanceTimersByTimeAsync(8000);
  });
  expect(apiFetch).toHaveBeenCalledTimes(2);
  expect(screen.getByText("a".repeat(32))).toBeInTheDocument();
});

/** 저널 없음(none) 응답. explored 가 있으면 탐색 기록(closed)의 수를 싣는다. */
function noneFlow(explored?: number) {
  return {
    ...e2Flow(),
    journal: "none",
    last_index: 0,
    calls: [],
    counts: Object.fromEntries(Object.keys(e2Flow().counts).map((k) => [k, 0])),
    ...(explored === undefined
      ? {}
      : {
          target_requests: {
            model: 0,
            login: 0,
            confirmation: 0,
            unclassified: 0,
            exploration: explored,
            exploration_state: "closed",
            total: explored,
          },
        }),
  };
}

it("끝난 회차의 저널 없음(none)은 진단 요청 없이 끝났다고 보이고 다시 읽지 않는다", async () => {
  vi.useFakeTimers();
  useUrl.setState({ job: { task_id: "42", state: "completed" } as never });
  vi.mocked(apiFetch).mockResolvedValue(noneFlow(37));
  render(at());
  await act(async () => {
    await vi.advanceTimersByTimeAsync(0);
  });
  const status = screen.getByRole("status");
  expect(status).toHaveTextContent("이 회차는 진단 요청 없이 끝나 전송 통제 기록이 없습니다.");
  expect(status).toHaveTextContent("취약점이 없다는 뜻은 아닙니다");
  expect(status).toHaveTextContent("탐색 요청 37건은 전송 통제 밖 탐색 경계로 나갔습니다.");
  expect(status).not.toHaveTextContent(/첫 진단 요청이 나가면/);
  await act(async () => {
    await vi.advanceTimersByTimeAsync(30000);
  });
  expect(apiFetch).toHaveBeenCalledTimes(1);
});

it("끝난 회차에서 탐색 수를 모르면 탐색 문장을 붙이지 않는다", async () => {
  useUrl.setState({ job: { task_id: "42", state: "failed" } as never });
  vi.mocked(apiFetch).mockResolvedValue(noneFlow());
  render(at());
  const status = await screen.findByRole("status");
  expect(status).toHaveTextContent("이 회차는 진단 요청 없이 끝나");
  expect(status).not.toHaveTextContent(/탐색 요청/);
});

it("끝난 회차의 404는 실행 결속 전에 끝났다고 보이고 다시 읽지 않는다", async () => {
  vi.useFakeTimers();
  useUrl.setState({ job: { task_id: "42", state: "cancelled" } as never });
  vi.mocked(apiFetch).mockRejectedValue(new ApiError(404, "전송 통제 기록이 아직 없습니다"));
  render(at());
  await act(async () => {
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(screen.getByRole("status")).toHaveTextContent("실행 결속 전에 끝나 전송 통제 기록이 없습니다.");
  expect(screen.queryByRole("alert")).toBeNull();
  await act(async () => {
    await vi.advanceTimersByTimeAsync(30000);
  });
  expect(apiFetch).toHaveBeenCalledTimes(1);
});

it("보는 중에 회차가 끝나면 한 번 더 읽고 멈춘다", async () => {
  vi.useFakeTimers();
  useUrl.setState({ job: { task_id: "42", state: "running" } as never });
  vi.mocked(apiFetch).mockResolvedValue(noneFlow(5));
  render(at());
  await act(async () => {
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(screen.getByRole("status")).toHaveTextContent(/진단 요청 전 \/ 아직 전송 통제 기록이 없습니다/);
  expect(apiFetch).toHaveBeenCalledTimes(1);
  await act(async () => {
    useUrl.setState({ job: { task_id: "42", state: "completed" } as never });
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(apiFetch).toHaveBeenCalledTimes(2);
  expect(screen.getByRole("status")).toHaveTextContent("이 회차는 진단 요청 없이 끝나");
  await act(async () => {
    await vi.advanceTimersByTimeAsync(30000);
  });
  expect(apiFetch).toHaveBeenCalledTimes(2);
});

it("끝난 회차의 검증된 저널은 끝 페이지까지 읽으면 다시 읽지 않는다(#994 윤재상 P3)", async () => {
  vi.useFakeTimers();
  useUrl.setState({ job: { task_id: "42", state: "completed" } as never });
  vi.mocked(apiFetch).mockResolvedValue(e2Flow());
  render(at());
  await act(async () => {
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(screen.getByText("a".repeat(32))).toBeInTheDocument();
  await act(async () => {
    await vi.advanceTimersByTimeAsync(30000);
  });
  expect(apiFetch).toHaveBeenCalledTimes(1);
});

it("진행 중 회차의 검증된 저널은 지금처럼 2초마다 다시 읽는다", async () => {
  vi.useFakeTimers();
  useUrl.setState({ job: { task_id: "42", state: "running" } as never });
  vi.mocked(apiFetch).mockResolvedValue(e2Flow());
  render(at());
  await act(async () => {
    await vi.advanceTimersByTimeAsync(0);
  });
  await act(async () => {
    await vi.advanceTimersByTimeAsync(2000);
  });
  expect(apiFetch).toHaveBeenCalledTimes(2);
});
