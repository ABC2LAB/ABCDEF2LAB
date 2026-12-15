import "@testing-library/jest-dom/vitest";
import type { ReactNode } from "react";

import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import type { RemediationEntry, ReproductionStep } from "@/lib/diagnosis/remediation";

import { type E2DetailRead, type E2RequestDetail, readE2RequestDetail } from "../live/e2Requests";
import {
  callNamesOf,
  callReadOf,
  e2PathKey,
  findingRequestsOf,
  knownPrereq,
  markedLines,
  observationText,
  pairCurls,
  pathHit,
  pathQueryOf,
  reportPathsOf,
  requestLines,
  requestMsgOf,
  responseCutOf,
  responseLines,
  resultTally,
  resultWord,
  stepObsOf,
  stepPathOf,
  stepTitleOf,
  type ToolCall,
  toolCallsOf,
} from "../live/findingRequests";
import { clockOf } from "../live/map";
import { FindingRequests } from "../views/live/FindingRequests";
import s from "../workbench.module.css";

vi.mock("../live/e2Requests", async (original) => ({
  ...(await original<typeof import("../live/e2Requests")>()),
  readE2RequestDetail: vi.fn(),
}));

const A1 = "1".repeat(32);
const A2 = "2".repeat(32);
const A3 = "3".repeat(32);
const OBS = (method: string, path: string, sent: boolean, status: number, complete: boolean, decision: string) =>
  `실제 통제 요청 ${method} ${path}: 전송 시도=${sent}, HTTP 상태=${status}, 응답 완료=${complete}, 승인 판단=${decision}, 결과=complete. 이 관찰만으로 취약점이나 구현 기술을 확정하지 않는다.`;

/** 서버가 싣는 도구 호출 기록 모양(이 호출 + 관련 호출 1). 모델 명령은 echo 구분 줄 · curl 을 되풀이하는 흔한 꼴 */
const EVIDENCE = JSON.stringify({
  capture_truncated: false,
  command: [
    "TOKEN=synthetic-cmd-token",
    'echo "=== /users/v1/_debug ==="',
    'curl -sk https://target.test/users/v1/_debug -H "Authorization: Bearer $TOKEN" -w "\\nHTTP_STATUS:%{http_code}\\n"',
    'echo "=== /users/v1 ==="',
    'curl -sk "https://target.test/users/v1?page=2"',
  ].join("\n"),
  tool_output: [
    "=== /users/v1/_debug ===",
    '{"users":[{"username":"a"}]}',
    "HTTP_STATUS:200",
    "=== /users/v1 ===",
    '{"users":[]}',
  ].join("\n"),
  trusted: {
    output_truncated: false,
    call: {
      call_ref: "call_aaa",
      observations: [
        { sequence: 5, attempt_ref: A1, request_auth_context: "authorization", response_media_class: "json" },
        { sequence: 6, attempt_ref: A2, request_auth_context: "none", response_media_class: "json" },
        { sequence: 7, attempt_ref: "not-an-attempt", request_auth_context: "made-up", response_media_class: 3 },
      ],
    },
  },
  workspace: "/w",
  related_calls: [
    {
      capture_truncated: true,
      command:
        'curl -sk -X POST https://target.test/books/v1 -H \'Content-Type: application/json\' -d \'{"book_title":"x","secret":"s"}\'',
      tool_output: '{"status":"fail"}',
      trusted: { call: { call_ref: "call_bbb", observations: [{ sequence: 9, attempt_ref: A3 }] } },
      workspace: "/w",
    },
  ],
});

function step(n: number, over: Partial<ReproductionStep>): ReproductionStep {
  return {
    task_id: 42,
    entry_id: "candidate-1",
    id: `step-${String(n).repeat(24)}`,
    number: n,
    title: `저장된 실행 관찰 ${n}`,
    source_step_id: `attempt-${n}`,
    run_ref: "run-a",
    call_ref: "",
    evidence_ref: `ev-${n}`,
    evidence_version: 1,
    evidence_digest: "a".repeat(64),
    binding_digest: "b".repeat(64),
    observed_at: "2026-12-04T06:23:51Z",
    method: "GET",
    path: "",
    prerequisites: "미확인: 저장소와 승인된 비민감 근거에서 확인 필요",
    observation: "",
    truncated: false,
    capture: { status: "not_captured" },
    ...over,
  };
}
function entry(): RemediationEntry {
  return {
    entry_id: "candidate-1",
    title: "/users/v1/_debug 정보 노출",
    outcome: "review",
    status: "pending",
    verification: "model_candidate",
    evidence_digest: "a".repeat(64),
    report_version: "report",
    run: "run-a",
    intent_id: 1,
    observed_at: "2026-12-04T06:23:51Z",
    evidence_version: 1,
    source_digest: "source",
    summary: "디버그 경로가 사용자 목록을 준다",
    evidence: EVIDENCE,
    report: "",
    remediation: "",
    available: false,
    unavailable_reason: "",
    steps: [
      step(1, {
        call_ref: "call_aaa",
        source_step_id: "attempt-5",
        path: "/{segment}/{resource}",
        observation: OBS("GET", "/{segment}/{resource}", true, 200, true, "allowed"),
      }),
      step(2, {
        call_ref: "call_aaa",
        source_step_id: "attempt-6",
        path: "/{segment}/{resource}",
        observation: OBS("GET", "/{segment}/{resource}", true, 404, true, "allowed"),
      }),
      step(3, {
        call_ref: "call_bbb",
        source_step_id: "attempt-9",
        method: "POST",
        path: "/books/v1",
        observation: OBS("POST", "/books/v1", false, 0, false, "denied"),
      }),
    ],
  };
}
const NOT_STORED = { state: "not_stored", code: "not_stored" } as const;
function detail(attempt: string, path: string, status: number): E2DetailRead {
  const d: E2RequestDetail = {
    call_ref: "call_aaa",
    attempt_id: attempt,
    kind: "request",
    index: 1,
    at: "2026-12-04T06:23:51Z",
    method: "GET",
    path_pattern: path,
    path_detail_state: "exact",
    decision: "allowed",
    reason: "complete",
    reasonCode: "complete",
    status_code: status,
    forward_attempted: true,
    request_written: true,
    response_received: true,
    response_complete: true,
    response_truncated: false,
    fields: {
      request_headers: NOT_STORED,
      request_body: NOT_STORED,
      response_headers: NOT_STORED,
      response_body: NOT_STORED,
    },
  };
  return { ok: true, detail: d };
}

const copy = vi.fn();
beforeEach(() => {
  Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText: copy } });
  vi.mocked(readE2RequestDetail).mockImplementation(async (_task, _call, attempt) => {
    if (attempt === A1) return detail(A1, "/users/v1/_debug", 200);
    if (attempt === A2) return detail(A2, "/users/v1", 404);
    return { ok: false, why: "not_found", status: 404 };
  });
});
afterEach(() => {
  cleanup();
  vi.resetAllMocks();
});

/** 글 상자의 줄(줄 번호는 CSS 라 글에 없다) · 칠한 줄 */
const textLines = (pane: HTMLElement) => [...pane.querySelectorAll("pre > span")].map((x) => x.textContent ?? "");
const hits = (pane: HTMLElement) =>
  [...pane.querySelectorAll(`pre > .${s["rqv-hit"]}`)].map((x) => x.textContent ?? "");
/** 표 줄의 칸 글 */
const cells = (row: HTMLElement) => [...row.children].map((c) => c.textContent ?? "");
const pressed = (pane: HTMLElement) =>
  within(pane)
    .getAllByRole("button", { pressed: true })
    .map((b) => b.textContent);
function openViewer(e = entry(), shot: (st: ReproductionStep) => ReactNode = () => null) {
  render(<FindingRequests task="42" entry={e} shot={shot} />);
  fireEvent.click(screen.getByRole("button", { name: "요청 보기" }));
  const dialog = screen.getByRole("dialog", { name: "요청 보기" });
  const nav = within(dialog).getByRole("navigation", { name: `요청 ${e.steps?.length ?? 0}개` });
  return { dialog, nav, rows: () => within(nav).getAllByRole("button") };
}
const pane = (dialog: HTMLElement, name: string) => within(dialog).getByRole("region", { name });
const tab = (p: HTMLElement, name: string) =>
  fireEvent.click(within(within(p).getByRole("group")).getByRole("button", { name }));
/** 칸 머리에 보이는 글 — (?) 메모 안 글은 뺀다 */
const headText = (p: HTMLElement) => {
  const head = p.querySelector(`.${s["rqv-ph"]}`)?.cloneNode(true);
  if (!(head instanceof HTMLElement)) return "";
  for (const n of head.querySelectorAll("[role=note]")) n.remove();
  return head.textContent ?? "";
};
/** (?) 를 열어(열려 있으면 그대로) 첫 줄 — 이 보기의 한계 글 — 을 읽는다 */
const tipHead = (p: HTMLElement, name: string) => {
  const btn = within(p).getByRole("button", { name: `${name} 글은 어디서 왔나` });
  if (btn.getAttribute("aria-expanded") !== "true") fireEvent.click(btn);
  const note = within(p).getByRole("note");
  expect(note).toBeVisible();
  return note.querySelector("b")?.textContent ?? null;
};

it("패널엔 요청 수와 [요청 보기]만 — 호출 수, 결과별 수는 없고(12/15) 요청 상세는 창을 열 때만 읽는다 (사용자 12/09)", () => {
  render(<FindingRequests task="42" entry={entry()} shot={() => null} />);
  const sum = screen.getByRole("region", { name: "요청 요약" });
  expect(sum).toHaveTextContent(/요청 3개/);
  // 호출 수는 두지 않는다(사용자 12/15 시연 영상)
  expect(sum).not.toHaveTextContent(/호출/);
  // 결과별 수('200 1 / 404 1 / 막음 1')도 두지 않는다(사용자 12/15 시연 영상)
  expect(screen.queryByRole("list", { name: "결과별 수" })).toBeNull();
  expect(sum).toHaveTextContent(/^요청 3개요청 보기$/);
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(readE2RequestDetail).not.toHaveBeenCalled();
});

it("요청 표(버프슈트처럼, 사용자 12/09): 호출 · 명령의 호스트 · 메서드 · E② 실제 경로 + 명령의 질의 · 결과 · 서버 갈래(형식 · 인증) · 시각", async () => {
  const { dialog, rows } = openViewer();
  expect(dialog).toHaveTextContent("/users/v1/_debug 정보 노출");
  const at = clockOf("2026-12-04T06:23:51Z");
  // 저장 항목은 일반화 틀(/{segment}/{resource})뿐이라 요청 상세(실제 경로 원문)로 채운다
  await waitFor(() =>
    expect(rows().map(cells)).toEqual([
      ["1", "호출 1", "target.test", "GET", "/users/v1/_debug", "200", "JSON", "Authorization", at],
      ["2", "호출 1", "target.test", "GET", "/users/v1?page=2", "404", "JSON", "없음", at],
      // 요청 상세를 못 읽은 요청은 저장 항목 값 그대로(막은 시도는 응답 코드가 아니라 '막음'), 서버 갈래가 없으면 —
      ["3", "호출 2", "target.test", "POST", "/books/v1", "막음", "—", "—", at],
    ]),
  );
  expect(vi.mocked(readE2RequestDetail).mock.calls.map((c) => c.slice(0, 3))).toEqual([
    ["42", "call_aaa", A1],
    ["42", "call_aaa", A2],
    ["42", "call_bbb", A3],
  ]);
  // 처음엔 첫 요청을 고르고 초점을 둔다(고른 줄만 Tab 으로 닿는다)
  expect(rows()[0]).toHaveAttribute("aria-current", "true");
  expect(document.activeElement).toBe(rows()[0]);
  expect(rows().map((r) => r.tabIndex)).toEqual([0, -1, -1]);
  // 서버 기본 제목 · '미확인' 사전 조건 · 기록 값(trusted · workspace)은 되풀이하지 않는다
  expect(dialog.textContent).not.toMatch(/저장된 실행 관찰|사전 조건: 미확인|trusted|workspace|capture_truncated/);
  // 자세히: 전송 기록(요청 상세)
  // 결과는 상태 코드로, 시간 줄은 없다(위 표에 있음, 사용자 12/15)
  const side = within(dialog).getByRole("complementary", { name: "자세히" });
  expect(side).toHaveTextContent("전송 통제허용결과HTTP 200");
  expect(side).not.toHaveTextContent(/응답 다 받음|시간/);
});

it("사전 조건: 비었거나 '미확인 …'이면 두지 않고, 그 밖의 글은 그대로 (사용자 12/15)", () => {
  expect(knownPrereq("미확인: 저장소와 승인된 비민감 근거에서 확인 필요")).toBeNull();
  expect(knownPrereq("")).toBeNull();
  expect(knownPrereq(undefined)).toBeNull();
  expect(knownPrereq("계정 A 로그인")).toBe("계정 A 로그인");
});

it("관찰 글: 끝의 '이 관찰만으로 …' 맺음 문장만 빼고 나머지는 그대로 (사용자 12/15)", () => {
  expect(observationText(OBS("GET", "/a", true, 200, true, "allowed"))).toBe(
    "실제 통제 요청 GET /a: 전송 시도=true, HTTP 상태=200, 응답 완료=true, 승인 판단=allowed, 결과=complete.",
  );
  expect(observationText("200 응답에 계정 A 주문")).toBe("200 응답에 계정 A 주문");
  // 맺음 문장으로 결과 칸을 읽는 규칙은 그대로(서버 원문에서 읽는다)
  expect(stepObsOf(OBS("GET", "/a", true, 200, true, "allowed"))?.status).toBe(200);
});

it("전송 기록 결과: 받은 응답은 상태 코드로, 덜 받았거나 잘렸을 때만 덧붙인다 (사용자 12/15)", async () => {
  vi.mocked(readE2RequestDetail).mockImplementation(async (_task, _call, attempt) => {
    const r = detail(attempt, "/users/v1/_debug", 200);
    if (!r.ok || attempt !== A1) return { ok: false, why: "not_found", status: 404 };
    return { ok: true, detail: { ...r.detail, response_complete: false, response_truncated: true } };
  });
  const { dialog } = openViewer();
  const side = within(dialog).getByRole("complementary", { name: "자세히" });
  await waitFor(() => expect(side).toHaveTextContent("결과HTTP 200, 일부만 받음, 잘림"));
});

it("관측 행의 실제 경로에 질의가 있으면 그 질의 한 번만 — 요청 상세를 못 읽은 요청의 표 · 요청 줄 (#1242 리뷰)", async () => {
  // 서버는 observed_endpoint 에 질의까지 싣는다(remediation/context_observed_test.go 'GET /api/users/42?x=1')
  const e = entry();
  e.context = {
    observations: [
      {
        evidence_ref: "ev-2",
        method: "GET",
        endpoint: "GET /{segment}/{resource}",
        observed_endpoint: "GET /users/v1?page=2",
      },
    ],
  } as RemediationEntry["context"];
  vi.mocked(readE2RequestDetail).mockImplementation(async (_task, _call, attempt) =>
    attempt === A1 ? detail(A1, "/users/v1/_debug", 200) : { ok: false, why: "not_found", status: 404 },
  );
  const { dialog, rows } = openViewer(e);
  await waitFor(() => expect(cells(rows()[0] as HTMLElement)[4]).toBe("/users/v1/_debug"));
  const row = rows()[1] as HTMLElement;
  expect(cells(row)[4]).toBe("/users/v1?page=2");
  expect(row.children[4]).toHaveAttribute("title", "/users/v1?page=2");
  fireEvent.click(row);
  await waitFor(() => expect(textLines(pane(dialog, "요청"))[0]).toBe("GET /users/v1?page=2"));
});
it("요청 칸: 명령의 curl 을 다시 그린 요청 글 — 경로는 E② 실제 경로, 헤더는 명령에 적힌 것(아는 변수는 값으로), [명령]은 그 curl 줄만 칠한다", async () => {
  const { dialog } = openViewer();
  const req = pane(dialog, "요청");
  await waitFor(() => expect(textLines(req)[0]).toBe("GET /users/v1/_debug"));
  expect(textLines(req)).toEqual([
    "GET /users/v1/_debug",
    "Host: target.test",
    "Authorization: Bearer synthetic-cmd-token",
  ]);
  expect(pressed(req)).toEqual(["Pretty"]);
  // 칸 머리엔 이름 · 보기 · (?) · 복사뿐 — 출처 · 한계 글은 (?) 안에(사용자 12/09)
  expect(headText(req)).toBe("요청PrettyRaw실행 명령?복사");
  expect(req).not.toHaveTextContent("명령에서 다시 그림");
  // 칠하기: 메서드 · 헤더 이름
  expect(req.querySelector(`.${s["rqv-tm"]}`)).toHaveTextContent("GET");
  expect([...req.querySelectorAll(`.${s["rqv-hn"]}`)].map((x) => x.textContent)).toEqual(["Host", "Authorization"]);
  tab(req, "실행 명령");
  expect(headText(req)).toBe("요청PrettyRaw실행 명령복사");
  expect(req).not.toHaveTextContent("호출 1 전체");
  expect(hits(req)).toEqual([
    'curl -sk https://target.test/users/v1/_debug -H "Authorization: Bearer $TOKEN" -w "\\nHTTP_STATUS:%{http_code}\\n"',
  ]);
});

it("응답 칸: 받은 출력에서 그 요청 몫(구분 줄 사이)을 잘라 — 상태 코드는 전송 기록, -w 끝 글은 정리에서 빼고, JSON 은 들여 쓴다", async () => {
  const { dialog } = openViewer();
  const res = pane(dialog, "응답");
  await waitFor(() => expect(textLines(res)[0]).toBe("HTTP 200"));
  expect(textLines(res)).toEqual([
    "HTTP 200",
    " ",
    "{",
    '  "users": [',
    "    {",
    '      "username": "a"',
    "    }",
    "  ]",
    "}",
  ]);
  expect(headText(res)).toBe("응답PrettyRaw전체 출력?복사");
  expect(res).not.toHaveTextContent(/출력에서 자름|헤더 기록 없음/);
  expect(res.querySelector(`.${s.sc}.${s.s2}`)).toHaveTextContent("200");
  expect([...res.querySelectorAll(`.${s["rqv-jk"]}`)].map((x) => x.textContent)).toEqual(['"users"', '"username"']);
  expect(res.querySelector(`.${s["rqv-js"]}`)).toHaveTextContent('"a"');
  tab(res, "Raw");
  expect(textLines(res)).toEqual(['{"users":[{"username":"a"}]}', "HTTP_STATUS:200"]);
  tab(res, "전체 출력");
  expect(headText(res)).toBe("응답PrettyRaw전체 출력복사");
  expect(res).not.toHaveTextContent("호출 1 전체 출력");
  expect(hits(res)).toEqual(['{"users":[{"username":"a"}]}', "HTTP_STATUS:200"]);
});

it("↓ 로 다음 요청 — 고른 보기(원문 등)는 요청을 옮겨도 그대로, 관련 호출의 POST 본문 · 잘림 · 보내지 않은 요청(상태 줄 없음)", async () => {
  const { dialog, rows } = openViewer();
  await waitFor(() => expect(cells(rows()[1] as HTMLElement)[5]).toBe("404"));
  const req = pane(dialog, "요청");
  const res = pane(dialog, "응답");
  tab(res, "Raw");
  fireEvent.keyDown(rows()[0] as HTMLElement, { key: "ArrowDown" });
  expect(rows()[1]).toHaveAttribute("aria-current", "true");
  expect(document.activeElement).toBe(rows()[1]);
  expect(textLines(req)).toEqual(["GET /users/v1?page=2", "Host: target.test"]);
  expect(req.querySelector(`.${s["rqv-qk"]}`)).toHaveTextContent("page");
  expect(pressed(res)).toEqual(["Raw"]);
  expect(textLines(res)).toEqual(['{"users":[]}']);
  tab(res, "Pretty");
  expect(textLines(res)).toEqual(["HTTP 404", " ", "{", '  "users": []', "}"]);

  fireEvent.click(rows()[2] as HTMLElement);
  expect(textLines(req)).toEqual([
    "POST /books/v1",
    "Host: target.test",
    "Content-Type: application/json",
    " ",
    "{",
    '  "book_title": "x",',
    '  "secret": "s"',
    "}",
  ]);
  tab(req, "Raw");
  expect(textLines(req).slice(-1)).toEqual(['{"book_title":"x","secret":"s"}']);
  // 막은 시도는 대상이 답하지 않아 상태 줄을 지어내지 않는다
  expect(textLines(res)).toEqual(["{", '  "status": "fail"', "}"]);
  // 잘림 같은 이 요청 몫의 한계는 칸 머리가 아니라 (?) 첫 줄에
  // 이 명령은 이 요청 하나만 찍어 전체 출력이 Raw 와 같다 — [전체 출력] 탭은 없다(사용자 12/15)
  expect(headText(res)).toBe("응답PrettyRaw?복사");
  expect(within(res).queryByRole("button", { name: "전체 출력" })).toBeNull();
  expect(tipHead(res, "응답")).toBe("이 응답: 잘림");
  tab(res, "Raw");
  expect(textLines(res)).toEqual(['{"status":"fail"}']);
  expect(tipHead(res, "응답")).toBe("이 응답: 잘림");
  expect(within(dialog).getByRole("complementary", { name: "자세히" })).toHaveTextContent(/전송 통제거부/);
});

it("찾기: 칸 글에서 찾은 곳을 표시하고 수를 센다 — Enter 다음 · Shift+Enter 앞, 요청을 옮겨도 찾는 글은 그대로", async () => {
  const { dialog, rows } = openViewer();
  const res = pane(dialog, "응답");
  await waitFor(() => expect(textLines(res)[0]).toBe("HTTP 200"));
  tab(res, "전체 출력");
  const find = within(res).getByRole("searchbox", { name: "응답에서 찾기" });
  fireEvent.change(find, { target: { value: "USERS" } });
  expect(res.querySelectorAll("mark")).toHaveLength(4);
  expect(res).toHaveTextContent("1 / 4");
  expect(res.querySelector(`pre > .${s["rqv-cur"]}`)).toHaveTextContent("=== /users/v1/_debug ===");
  fireEvent.keyDown(find, { key: "Enter" });
  expect(res).toHaveTextContent("2 / 4");
  expect(res.querySelector(`pre > .${s["rqv-cur"]}`)).toHaveTextContent('{"users":[{"username":"a"}]}');
  fireEvent.keyDown(find, { key: "Enter", shiftKey: true });
  expect(res).toHaveTextContent("1 / 4");
  fireEvent.click(rows()[2] as HTMLElement);
  expect(find).toHaveValue("USERS");
  expect(res).toHaveTextContent("0 / 0");
});

it("복사는 그 칸 글 전체를 가려서 — 화면은 그대로", async () => {
  const { dialog } = openViewer();
  const req = pane(dialog, "요청");
  await waitFor(() => expect(textLines(req)[0]).toBe("GET /users/v1/_debug"));
  expect(req).toHaveTextContent("synthetic-cmd-token");
  fireEvent.click(within(req).getByRole("button", { name: "복사" }));
  await within(req).findByText("복사했습니다.");
  expect(copy).toHaveBeenCalledOnce();
  expect(copy.mock.calls[0]?.[0]).toBe("GET /users/v1/_debug\nHost: target.test\nAuthorization: Bearer [REDACTED]");
  tab(req, "실행 명령");
  fireEvent.click(within(req).getByRole("button", { name: "복사" }));
  await waitFor(() => expect(copy).toHaveBeenCalledTimes(2));
  expect(copy.mock.calls[1]?.[0]).toContain("curl -sk");
  expect(copy.mock.calls[1]?.[0]).not.toContain("synthetic-cmd-token");
});

it("응답이 출력에 안 찍힌 요청(변수로 받음), 명령에서 못 찾은 요청은 [전체 출력], [명령]만, 까닭을 밝힌다", async () => {
  const e = entry();
  const ev = JSON.parse(EVIDENCE) as Record<string, unknown>;
  ev.command = [
    "TOKEN=$(curl -s -X POST https://target.test/users/v1/login -d u=a | jq -r .t)",
    'curl -sk https://target.test/users/v1/_debug -H "Authorization: Bearer $TOKEN"',
  ].join("\n");
  ev.tool_output = '{"users":[]}';
  // 관련 호출은 curl 이 아닌 도구로 보냈다
  (ev.related_calls as Array<Record<string, unknown>>)[0] = {
    ...(ev.related_calls as Array<Record<string, unknown>>)[0],
    command: "python3 -c 'import requests; requests.post(\"https://target.test/books/v1\")'",
  };
  e.evidence = JSON.stringify(ev);
  const steps = e.steps as ReproductionStep[];
  steps[0] = { ...(steps[0] as ReproductionStep), method: "POST", path: "/users/v1/login" };
  vi.mocked(readE2RequestDetail).mockImplementation(async (_t, _c, attempt) => {
    if (attempt === A1) return detail(A1, "/users/v1/login", 200);
    if (attempt === A2) return detail(A2, "/users/v1/_debug", 200);
    return { ok: false, why: "not_found", status: 404 };
  });
  const { dialog, rows } = openViewer(e);
  const req = pane(dialog, "요청");
  const res = pane(dialog, "응답");
  await waitFor(() => expect(textLines(req)[0]).toBe("POST /users/v1/login"));
  expect(textLines(req)).toContain("Content-Type: application/x-www-form-urlencoded");
  expect(within(res).queryByRole("group")).toBeNull();
  expect(headText(res)).toBe("응답?복사");
  expect(tipHead(res, "응답")).toBe("이 응답: 출력에 찍히지 않음(변수 / 파일로 받음)");
  expect(hits(res)).toEqual([]);
  // 값을 모르는 변수는 이름 그대로, 따로 칠한다
  fireEvent.click(rows()[1] as HTMLElement);
  expect(textLines(req)).toContain("Authorization: Bearer $TOKEN");
  expect(req.querySelector(`.${s["rqv-var"]}`)).toHaveTextContent("$TOKEN");
  // curl 이 아닌 도구로 보낸 요청은 다시 그리지 않는다 → 명령 전체에서 그 경로가 나오는 줄, 전체 출력
  fireEvent.click(rows()[2] as HTMLElement);
  expect(within(req).queryByRole("group")).toBeNull();
  expect(headText(req)).toBe("요청?복사");
  expect(tipHead(req, "요청")).toBe("이 요청: 명령에서 찾지 못해 명령 전체");
  expect(hits(req)).toEqual(["python3 -c 'import requests; requests.post(\"https://target.test/books/v1\")'"]);
  expect(within(res).queryByRole("group")).toBeNull();
  expect(headText(res)).toBe("응답?복사");
  expect(tipHead(res, "응답")).toBe("이 응답: 잘림 / 이 요청 몫을 찾지 못함");
});

it("Esc · 바깥 누르기 · ✕ 로 닫고 [요청 보기]로 초점을 돌린다 — Esc 는 작업대 전역 Esc(상세 서랍 닫기)로 가지 않는다", () => {
  const outer = vi.fn();
  document.addEventListener("keydown", outer);
  try {
    render(<FindingRequests task="42" entry={entry()} shot={() => null} />);
    const open = screen.getByRole("button", { name: "요청 보기" });
    fireEvent.click(open);
    fireEvent.keyDown(document.activeElement as HTMLElement, { key: "Escape" });
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(outer).not.toHaveBeenCalled();
    expect(document.activeElement).toBe(open);

    fireEvent.click(open);
    const scrim = document.querySelector(`.${s["rqv-scrim"]}`);
    act(() => (scrim as HTMLElement).click());
    expect(screen.queryByRole("dialog")).toBeNull();

    fireEvent.click(open);
    fireEvent.click(screen.getByRole("button", { name: "닫기" }));
    expect(screen.queryByRole("dialog")).toBeNull();
  } finally {
    document.removeEventListener("keydown", outer);
  }
});

it("(?) 메모에서 누른 Esc 는 메모만 닫고 창은 그대로", async () => {
  const { dialog } = openViewer();
  const req = pane(dialog, "요청");
  await waitFor(() => expect(textLines(req)[0]).toBe("GET /users/v1/_debug"));
  const tip = within(req).getByRole("button", { name: "요청 글은 어디서 왔나" });
  fireEvent.click(tip);
  expect(within(req).getByRole("note")).toHaveTextContent(/curl 을 메서드 \/ 경로로 이어 다시 그렸어요/);
  fireEvent.keyDown(tip, { key: "Escape" });
  expect(screen.getByRole("dialog", { name: "요청 보기" })).toBeInTheDocument();
});

it("Tab 은 창 안에서만 돈다", () => {
  const { dialog } = openViewer();
  const all = [
    ...dialog.querySelectorAll<HTMLElement>(
      'button:not([disabled]), input:not([disabled]), [tabindex]:not([tabindex="-1"])',
    ),
  ];
  const last = all[all.length - 1] as HTMLElement;
  last.focus();
  fireEvent.keyDown(last, { key: "Tab" });
  expect(document.activeElement).toBe(all[0]);
  fireEvent.keyDown(all[0] as HTMLElement, { key: "Tab", shiftKey: true });
  expect(document.activeElement).toBe(last);
});

it("도구 호출 기록이 아닌 증거: 요청 상세를 묻지 않고(시도 ID 를 모름) 원문을 그대로 보인다", () => {
  const { dialog, rows } = openViewer({ ...entry(), evidence: "stored receipt" });
  expect(pane(dialog, "저장된 증거")).toHaveTextContent("stored receipt");
  expect(headText(pane(dialog, "저장된 증거"))).toBe("저장된 증거?복사");
  expect(tipHead(pane(dialog, "저장된 증거"), "저장된 증거")).toBe(
    "이 저장된 증거: 보낸 명령을 찾지 못해 저장된 글 그대로",
  );
  expect(readE2RequestDetail).not.toHaveBeenCalled();
  // 경로는 저장 항목의 일반화 틀 그대로({…} 자리는 강조), 호스트는 모름
  expect(cells(rows()[0] as HTMLElement).slice(2, 5)).toEqual(["—", "GET", "/{segment}/{resource}"]);
});

it("캡처한 요청만 스크린샷 칸을 두고, 요청을 바꾸면 새로 그린다", () => {
  const e = entry();
  const steps = e.steps as ReproductionStep[];
  steps[1] = { ...(steps[1] as ReproductionStep), capture: { status: "failed" } };
  const shot = vi.fn((st: ReproductionStep) => <p key={st.id}>shot {st.number}</p>);
  const { rows } = openViewer(e, shot);
  expect(screen.queryByText(/^shot/)).toBeNull();
  fireEvent.click(rows()[1] as HTMLElement);
  expect(screen.getByText("shot 2")).toBeVisible();
});

it("toolCallsOf: 명령 · 출력 · 호출 참조 · 시도 순번 → 시도 ID, 모양이 다르면 null", () => {
  const calls = toolCallsOf(EVIDENCE);
  expect(calls?.map((c) => [c.callRef, c.truncated, [...c.attempts]])).toEqual([
    [
      "call_aaa",
      false,
      [
        [5, A1],
        [6, A2],
      ],
    ],
    ["call_bbb", true, [[9, A3]]],
  ]);
  expect(toolCallsOf("stored receipt")).toBeNull();
  expect(toolCallsOf('{"command":"x"}')).toBeNull();
  expect(toolCallsOf('{"command":"x","tool_output":"y","related_calls":[{"command":1}]}')).toBeNull();
  expect(toolCallsOf('{"command":"x","tool_output":"y"}')?.[0]).toMatchObject({ callRef: null, command: "x" });
});

it("reportPathsOf: 보고서 요청 줄 경로 — 틀이면 진단 요청 기록의 정확한 경로, 없으면 증거 curl 경로, 그것도 없으면 틀 그대로(사용자 12/15)", () => {
  // 증거만: 첫 요청은 틀에 맞는 curl(/users/v1), 둘째는 남은 curl 이 없어 틀 그대로, 틀 아닌 경로는 그대로
  expect(reportPathsOf(entry())).toEqual(["/users/v1", "/{segment}/{resource}", "/books/v1"]);
  // 진단 요청 기록의 정확한 경로가 curl 짝보다 먼저
  const exact = new Map([
    [e2PathKey("call_aaa", A1), "/users/v1/_debug"],
    [e2PathKey("call_aaa", A2), "/users/v1/name1"],
  ]);
  expect(reportPathsOf(entry(), exact)).toEqual(["/users/v1/_debug", "/users/v1/name1", "/books/v1"]);
  // 증거가 없으면 틀 그대로(지어내지 않음)
  expect(reportPathsOf({ ...entry(), evidence: "" })).toEqual([
    "/{segment}/{resource}",
    "/{segment}/{resource}",
    "/books/v1",
  ]);
});

it("findingRequestsOf: 단계의 호출 참조 · attempt-<순번> 으로 호출과 시도 ID 를 잇고, 못 이으면 비운다", () => {
  const e = entry();
  const steps = e.steps as ReproductionStep[];
  steps.push(step(4, { call_ref: "call_zzz", source_step_id: "attempt-4" }));
  steps.push(step(5, { call_ref: "call_aaa", source_step_id: "owner-read" }));
  const reqs = findingRequestsOf(e, toolCallsOf(EVIDENCE));
  expect(reqs.map((r) => [r.callIndex, r.attemptRef])).toEqual([
    [0, A1],
    [0, A2],
    [1, A3],
    [-1, null],
    [0, null],
  ]);
  expect([...callNamesOf(reqs)]).toEqual([
    [0, "호출 1"],
    [1, "호출 2"],
    [-1, "호출 모름"],
  ]);
  expect(findingRequestsOf(e, null).every((r) => r.callIndex === -1 && r.attemptRef === null)).toBe(true);
});

it("결과 한 마디 · 결과별 수", () => {
  expect(resultWord(stepObsOf(OBS("GET", "/a", true, 200, true, "allowed")))).toBe("200");
  expect(resultWord(stepObsOf(OBS("GET", "/a", false, 0, false, "denied")))).toBe("막음");
  expect(resultWord(stepObsOf(OBS("GET", "/a", false, 0, false, "unknown")))).toBe("결과 불명");
  expect(resultWord(stepObsOf(OBS("GET", "/a", false, 0, false, "allowed")))).toBe("안 보냄");
  expect(resultWord(stepObsOf(OBS("GET", "/a", true, 0, false, "allowed")))).toBe("응답 없음");
  expect(resultWord(stepObsOf("사람이 고친 관찰"))).toBeNull();
  const e = entry();
  (e.steps as ReproductionStep[]).push(step(4, { observation: "사람이 고친 관찰" }));
  expect(resultTally(findingRequestsOf(e, null))).toEqual([
    { word: "200", n: 1 },
    { word: "404", n: 1 },
    { word: "막음", n: 1 },
    { word: "결과 모름", n: 1 },
  ]);
});

it("stepObsOf · stepPathOf · stepTitleOf", () => {
  expect(stepObsOf(OBS("GET", "/a/{id}", true, 404, true, "allowed"))).toEqual({
    sent: true,
    status: 404,
    complete: true,
    decision: "allowed",
    result: "complete",
  });
  expect(stepObsOf("전송 시도=false, HTTP 상태=0, 응답 완료=false")).toBeNull();
  const e = entry();
  e.context = {
    observations: [{ evidence_ref: "ev-1", method: "GET", endpoint: "GET /a/{id}", observed_endpoint: "GET /a/77" }],
  } as RemediationEntry["context"];
  const steps = e.steps as ReproductionStep[];
  expect(stepPathOf(e, steps[0] as ReproductionStep)).toBe("/a/77");
  expect(stepPathOf(e, steps[1] as ReproductionStep)).toBe("/{segment}/{resource}");
  expect(stepTitleOf({ title: "저장된 실행 관찰 3" })).toBeNull();
  expect(stepTitleOf({ title: "  " })).toBeNull();
  expect(stepTitleOf({ title: "계정 B로 주문 조회" })).toBe("계정 B로 주문 조회");
});

it("pathHit · markedLines: 경로 뒤가 경로 글자로 이어지면 다른 경로, 일반화 틀은 찾지 않는다", () => {
  expect(pathHit("/{segment}/{resource}")).toBeNull();
  expect(pathHit("/")).toBeNull();
  const hit = pathHit("/users/v1");
  expect(hit?.("curl https://t.test/users/v1")).toBe(true);
  expect(hit?.("curl https://t.test/users/v1?x=1")).toBe(true);
  expect(hit?.("curl https://t.test/users/v1/_debug")).toBe(false);
  expect(hit?.("curl https://t.test/users/v10")).toBe(false);
  const lines = ["=== /a ===", "a body", "=== /b ===", "b body"];
  expect(markedLines(lines, "/a", ["/a", "/b"], true)).toEqual([true, true, false, false]);
  expect(markedLines(lines, "/b", ["/a", "/b"], true)).toEqual([false, false, true, true]);
  expect(markedLines(lines, "/a", ["/a", "/b"], false)).toEqual([true, false, false, false]);
  expect(markedLines(lines, "/{x}", ["/a"], true)).toEqual([false, false, false, false]);
});

it("toolCallsOf · findingRequestsOf: 시도마다 서버가 남긴 인증 갈래 · 응답 형식(정해진 갈래만, 모르는 값은 null)", () => {
  const calls = toolCallsOf(EVIDENCE);
  expect([...(calls?.[0]?.traits ?? [])]).toEqual([
    [5, { auth: "authorization", media: "json" }],
    [6, { auth: "none", media: "json" }],
    [7, { auth: null, media: null }],
  ]);
  const reqs = findingRequestsOf(entry(), calls);
  expect(reqs.map((r) => [r.seq, r.traits?.auth ?? null])).toEqual([
    [5, "authorization"],
    [6, "none"],
    [9, null],
  ]);
});

/** 시험용 호출 하나(명령 · 출력) */
const toolCall = (command: string, output: string): ToolCall => ({
  callRef: "c",
  command,
  output,
  truncated: false,
  attempts: new Map(),
  traits: new Map(),
});
/** 요청 줄 모양만(짝짓기는 메서드 · 경로 · 호출 · 순번만 본다) */
const req = (method: string, path: string, seq: number, callIndex = 0) =>
  ({
    step: step(seq, { method, path }),
    callIndex,
    seq,
    attemptRef: null,
    traits: null,
    obs: null,
    path,
  }) as Parameters<typeof pairCurls>[0][number];

it("pairCurls: 같은 호출 안에서 시도 순서대로 메서드 · 경로가 맞는 안 쓴 curl — 같은 경로는 차례로, 반복문 curl 은 되풀이, 일반화 틀은 한 마디", () => {
  const read = callReadOf(
    toolCall(
      [
        "curl -s -X POST https://t.test/login -d a",
        "curl -s https://t.test/users/1",
        "curl -s -X POST https://t.test/login -d b",
        'for p in /x /y; do curl -s "https://t.test$p"; done',
      ].join("\n"),
      "",
    ),
  );
  const reqs = [
    req("POST", "/login", 1),
    req("POST", "/login", 3),
    req("GET", "/users/{id}", 2),
    req("GET", "/x", 4),
    req("GET", "/y", 5),
    req("DELETE", "/users/1", 6),
  ];
  expect(
    pairCurls(
      reqs,
      reqs.map((r) => r.path),
      [read],
    ),
  ).toEqual([
    { curl: 0, occ: 0 },
    { curl: 2, occ: 0 },
    { curl: 1, occ: 0 },
    { curl: 3, occ: 0 },
    { curl: 3, occ: 1 },
    { curl: -1, occ: 0 },
  ]);
  // 순번 순서로 짝짓는다(표 순서가 달라도)
  const swapped = [req("POST", "/login", 3), req("POST", "/login", 1)];
  expect(pairCurls(swapped, ["/login", "/login"], [read]).map((p) => p.curl)).toEqual([2, 0]);
  // 호출을 모르면 짝 없음
  expect(pairCurls([req("GET", "/x", 1, -1)], ["/x"], [read])).toEqual([{ curl: -1, occ: 0 }]);
});

it("responseCutOf: 구분 줄 사이 · -w 끝 글 · curl -i 머리(CONNECT 응답 건너뜀) · 섞임 · 파일로 받은 본문 · 출력에 안 찍힘", () => {
  const read = callReadOf(
    toolCall(
      [
        'echo "=== A ==="',
        'curl -s https://t.test/a -w "\\nCODE:%{http_code}"',
        'echo "=== B ==="',
        "curl -si https://t.test/b | head -20",
        'echo "=== C ==="',
        "curl -s https://t.test/c1",
        "curl -s https://t.test/c2",
        'echo "=== D ==="',
        'curl -s -o /dev/null -w "%{http_code}" https://t.test/d',
        "T=$(curl -s https://t.test/e | jq -r .t)",
      ].join("\n"),
      [
        "=== A ===",
        '{"a":1}',
        "CODE:200",
        "",
        "=== B ===",
        "HTTP/1.1 200 Connection established\r",
        "\r",
        "HTTP/1.1 201 Created\r",
        "Content-Type: application/json\r",
        "\r",
        '{"b":2}',
        "=== C ===",
        "c1 body",
        "c2 body",
        "=== D ===",
        "404",
      ].join("\n"),
    ),
  );
  expect(read.markAt).toEqual([0, 4, 11, 14]);
  const a = responseCutOf(read, 0, 0);
  expect(a).toMatchObject({ start: 1, end: 3, raw: '{"a":1}\nCODE:200', statusLine: null, body: '{"a":1}', shared: 1 });
  const b = responseCutOf(read, 1, 0);
  expect(b).toMatchObject({
    statusLine: "HTTP/1.1 201 Created",
    headers: [["Content-Type", "application/json"]],
    body: '{"b":2}',
    pipe: ["head"],
  });
  expect(responseCutOf(read, 2, 0)).toMatchObject({ raw: "c1 body\nc2 body", shared: 2 });
  expect(responseCutOf(read, 4, 0)).toMatchObject({ raw: "404", body: null });
  expect(responseCutOf(read, 5, 0)).toBeNull();
  expect(responseCutOf(read, 9, 0)).toBeNull();
  // 구분 줄을 출력에서 못 찾으면 출력 전체를 몫으로 보고 섞였다고 알린다
  const lost = callReadOf(
    toolCall(
      'echo "=== Z ==="\ncurl -s https://t.test/z\necho "=== Y ==="\ncurl -s https://t.test/y',
      "something else",
    ),
  );
  expect(responseCutOf(lost, 0, 0)).toMatchObject({ start: 0, end: 1, raw: "something else", shared: 2 });
});

it("responseCutOf: 반복문 안 구분 줄은 occ 번째 찍힘부터 다음 찍힘 앞까지", () => {
  const read = callReadOf(
    toolCall(
      'for u in a b; do\n  echo "--- user $u ---"\n  curl -s "https://t.test/users/$u"\ndone',
      "--- user a ---\nA body\n--- user b ---\nB body",
    ),
  );
  expect(responseCutOf(read, 0, 0)).toMatchObject({ raw: "A body" });
  expect(responseCutOf(read, 0, 1)).toMatchObject({ raw: "B body" });
});

it("요청 · 응답 글: 요청 줄은 실제 경로 + 명령의 질의(HTTP 판은 지어내지 않음), 응답 상태 줄은 -i 가 없으면 'HTTP 코드'만", () => {
  const read = callReadOf(
    toolCall('curl -s "https://t.test/a/{x}?q=1" -H "X-A: 1" --json \'{"k":[1,true]}\'', '{"ok":true}'),
  );
  const c = read.shell.curls[0];
  if (!c) throw new Error("curl 없음");
  const msg = requestMsgOf(c, "POST", "/a/77");
  expect(msg.line).toBe("POST /a/77?q=1");
  // 일반화 틀이면 명령의 경로
  expect(requestMsgOf(c, "POST", "/a/{id}").line).toBe("POST /a/{x}?q=1");
  // 실제 경로에 질의가 이미 있으면 그 질의만(명령의 질의를 또 붙이지 않음)
  expect(requestMsgOf(c, "POST", "/a/77?q=2").line).toBe("POST /a/77?q=2");
  expect(pathQueryOf("/a/77?q=2", "?q=1")).toEqual({ path: "/a/77", query: "?q=2" });
  expect(pathQueryOf("/a/77", "?q=1")).toEqual({ path: "/a/77", query: "?q=1" });
  expect(pathQueryOf("/a/77", "")).toEqual({ path: "/a/77", query: "" });
  expect(requestLines(msg, false).map((l) => [l.kind, l.text])).toEqual([
    ["start", "POST /a/77?q=1"],
    ["header", "Host: t.test"],
    ["header", "X-A: 1"],
    ["header", "Content-Type: application/json"],
    ["header", "Accept: application/json"],
    ["gap", ""],
    ["body", '{"k":[1,true]}'],
  ]);
  expect(
    requestLines(msg, true)
      .slice(-6)
      .map((l) => l.text),
  ).toEqual(["{", '  "k": [', "    1,", "    true", "  ]", "}"]);
  const cut = responseCutOf(read, 0, 0);
  if (!cut) throw new Error("응답 없음");
  expect(responseLines(cut, 201, false).map((l) => l.text)).toEqual(["HTTP 201", "", '{"ok":true}']);
  expect(responseLines(cut, null, false).map((l) => l.text)).toEqual(['{"ok":true}']);
  expect(responseLines({ ...cut, body: null }, 204, false).map((l) => l.text)).toEqual(["HTTP 204"]);
});
