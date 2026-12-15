import "@testing-library/jest-dom/vitest";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from "vitest";

vi.mock("@/lib/diagnosis/api", async (original) => ({
  ...(await original<typeof import("@/lib/diagnosis/api")>()),
  apiFetch: vi.fn(),
}));

import { ApiError, apiFetch } from "@/lib/diagnosis/api";

import { dateTimeOf } from "../live/map";
import {
  TARGET_APPROVAL_HOURS,
  TARGET_READONLY_STATEMENT,
  TARGET_WRITE_STATEMENT,
  TargetApprovalPanel,
} from "../views/live/TargetApprovalPanel";
import s from "../workbench.module.css";

const pending = {
  id: `target-${"a".repeat(32)}`,
  origin: "https://owned.example.test",
  state: "pending",
  requests: 4,
  port: 443,
  challenge_name: "_abc2lab-challenge.owned.example.test",
  challenge_value: "synthetic-proof",
};
const approved = {
  ...pending,
  state: "approved",
  path_prefixes: ["/read"],
  methods: ["GET", "HEAD"],
  addresses: ["10.200.1.10"],
  tls_spki_sha256: "a".repeat(64),
  expires_at: "2099-01-01T00:00:00Z",
};
const url = `${pending.origin}/read`;
/** 점검 근거 진술 체크(글 칸 대신, 사용자 11/24). 권한 확인 한 줄(사용자 12/15) */
const ATTEST = /^이 대상에 모의 점검을 수행할 권한이 있음을 확인합니다/;
const attest = () => screen.getByRole("checkbox", { name: ATTEST });
beforeEach(() => vi.resetAllMocks());
afterEach(cleanup);
it.each([
  "ftp://owned.example.test/read",
  "http://user:password@owned.example.test/read",
  "https://user:password@owned.example.test/read",
])("불가한 origin은 조회·등록하지 않는다: %s", (url) => {
  render(<TargetApprovalPanel requestLimit={4} url={url} disabled={false} />);
  // 정본 http·https origin 이 아니면 대상 승인 칸을 아예 그리지 않는다 (등록 버튼 없음). http 대상은 받는다(C22).
  expect(screen.queryByRole("button", { name: "대상 등록" })).toBeNull();
  expect(screen.queryByRole("button", { name: "대상 등록하기" })).toBeNull();
  expect(apiFetch).not.toHaveBeenCalled();
});
// http 대상(C22)도 등록할 수 있고, 승인 응답에는 TLS 고정값이 없다. 고정값이 붙은 http 승인 응답은 받지 않는다.
it("http 대상도 등록 칸을 그리고 TLS 고정값 없는 승인을 받는다", async () => {
  const plainURL = "http://owned.example.test/read";
  const plain = { ...approved, origin: "http://owned.example.test", port: 80, tls_spki_sha256: undefined };
  vi.mocked(apiFetch).mockResolvedValueOnce({ target: plain });
  render(<TargetApprovalPanel requestLimit={4} url={plainURL} disabled={false} />);
  await screen.findByRole("button", { name: "승인 철회" });
  // 노란 평문 고지 상자는 없다(사용자 12/14)
  expect(screen.queryByText(/암호화하지 않는 주소/)).toBeNull();
  cleanup();
  vi.mocked(apiFetch).mockResolvedValueOnce({ target: { ...plain, tls_spki_sha256: "a".repeat(64) } });
  render(<TargetApprovalPanel requestLimit={4} url={plainURL} disabled={false} />);
  await waitFor(() => expect(apiFetch).toHaveBeenCalledTimes(2));
  expect(screen.queryByRole("button", { name: "승인 철회" })).toBeNull();
});
it("평문 고지 상자는 https 승인 대상에도 http 등록 칸에도 없다(사용자 12/14)", async () => {
  vi.mocked(apiFetch).mockResolvedValueOnce({ target: approved });
  render(<TargetApprovalPanel requestLimit={4} url={url} disabled={false} />);
  await screen.findByRole("button", { name: "승인 철회" });
  expect(screen.queryByText(/암호화하지 않는 주소/)).toBeNull();
  cleanup();
  vi.mocked(apiFetch).mockResolvedValueOnce({});
  render(<TargetApprovalPanel requestLimit={4} url="http://owned.example.test/read" disabled={false} />);
  await waitFor(() => expect(apiFetch).toHaveBeenCalledTimes(2));
  fireEvent.click(screen.getByRole("button", { name: "대상 등록하기" }));
  expect(screen.getByRole("button", { name: "대상 등록" })).toBeVisible();
  expect(screen.queryByText(/암호화하지 않는 주소/)).toBeNull();
});
it.each([404, 501])("API %s는 패널을 숨긴다", async (status) => {
  vi.mocked(apiFetch).mockRejectedValue(new ApiError(status, "unsupported"));
  render(<TargetApprovalPanel requestLimit={4} url={url} disabled={false} />);
  await waitFor(() => expect(screen.queryByText("대상 권한 / 운영자 승인")).toBeNull());
  expect(apiFetch).toHaveBeenCalledTimes(1);
});
it("등록 화면에 GET/HEAD · query 무해성을 서버가 검증하지 않는다는 고지가 보인다", async () => {
  vi.mocked(apiFetch).mockResolvedValueOnce({});
  render(<TargetApprovalPanel requestLimit={4} url={url} disabled={false} />);
  await waitFor(() => expect(apiFetch).toHaveBeenCalledTimes(1));
  fireEvent.click(screen.getByRole("button", { name: "대상 등록하기" }));
  // 진술 체크 한 줄은 늘 보이고, 무해성 미검증 고지 등 원래 고지 문장은 (?) 메모를 열면 보인다(사용자 11/18 · 11/24)
  const note = document.getElementById("targetHarmlessNote") as HTMLElement;
  expect(note).toHaveTextContent(TARGET_READONLY_STATEMENT);
  // OFFen 처럼 권한 확인 한 문장(사용자 12/15)
  expect(TARGET_READONLY_STATEMENT).toBe("이 대상에 모의 점검을 수행할 권한이 있음을 확인합니다");
  // 체크 줄 글엔 괄호 덧말이 없다(사용자 12/14)
  expect(TARGET_READONLY_STATEMENT).not.toMatch(/[()]/);
  expect(TARGET_WRITE_STATEMENT).not.toMatch(/[()]/);
  expect(note).not.toHaveTextContent("서버는 GET / HEAD / query 의 무해성을 검증하지 않음");
  expect(screen.getByText(/서버는 GET\/HEAD 의 무해성을 검증하지 않습니다/)).not.toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "읽기 승인 설명 보기" }));
  expect(screen.getByText(/서버는 GET\/HEAD 의 무해성을 검증하지 않습니다/)).toBeVisible();
  expect(screen.getByText(/서버는 query 의 무해성을 검증하지 않으니/)).toBeVisible();
  expect(screen.getByText(/상태 변경 범위는 별도 동의한 설치에서만 등록할 수 있습니다/)).toBeVisible();
});
it("등록의 읽기 범위와 TLS 사전 접촉을 안내한다", async () => {
  vi.mocked(apiFetch).mockResolvedValueOnce({}).mockResolvedValueOnce({ target: pending });
  render(<TargetApprovalPanel requestLimit={4} url={url} disabled={false} />);
  await waitFor(() => expect(apiFetch).toHaveBeenCalledTimes(1));
  fireEvent.click(screen.getByRole("button", { name: "대상 등록하기" }));
  fireEvent.click(screen.getByRole("button", { name: "읽기 승인 설명 보기" }));
  expect(screen.getByText(/후보 IP별 연결\(https 대상은 TLS 확인\)/)).toBeVisible();
  // 진술에 체크하기 전에는 등록하지 않는다
  expect(screen.getByRole("button", { name: "대상 등록" })).toBeDisabled();
  fireEvent.click(attest());
  fireEvent.click(screen.getByRole("button", { name: "대상 등록" }));
  await screen.findByRole("button", { name: "TXT 레코드 확인" });
  const [path, init, retry] = vi.mocked(apiFetch).mock.calls[1];
  expect(path).toBe("/api/product/targets");
  expect(init?.method).toBe("POST");
  expect(retry).toBe(false);
  expect(JSON.parse(String(init?.body))).toEqual({
    url,
    path_prefixes: ["/read"],
    methods: ["GET", "HEAD"],
    readonly_basis: TARGET_READONLY_STATEMENT,
    requests: 4,
    valid_hours: 4,
  });
  expect(screen.queryByText(/승인된 대상:/)).toBeNull();
  // 등록 뒤 '등록했습니다 …' 글은 없다(사용자 12/15) — 칸 이름 옆 딱지와 TXT 레코드만
  expect(screen.queryByText(/등록했습니다/)).toBeNull();
});
it("경로 · 점검 근거 글 · 유효 시간 칸 없이, 주소의 경로를 계약 기본 4시간으로 등록한다 (사용자 11/24)", async () => {
  // 서버 상한(diagnosisprep.MaxTargetApprovalHours 720) 안, 대상 승인 계약의 UI 기본값
  expect(TARGET_APPROVAL_HOURS).toBe(4);
  // 운영자 진술은 서버가 20자 이상만 받는다
  expect(new TextEncoder().encode(TARGET_READONLY_STATEMENT).length).toBeGreaterThanOrEqual(20);
  const narrow = "https://owned.example.test/users/v1";
  vi.mocked(apiFetch).mockResolvedValueOnce({}).mockResolvedValueOnce({ target: pending });
  render(<TargetApprovalPanel requestLimit={4} url={narrow} disabled={false} />);
  await waitFor(() => expect(apiFetch).toHaveBeenCalledTimes(1));
  fireEvent.click(screen.getByRole("button", { name: "대상 등록하기" }));
  expect(screen.queryByLabelText("승인 유효 시간")).toBeNull();
  expect(screen.queryByLabelText("점검할 경로 (조회만)")).toBeNull();
  expect(screen.queryByLabelText("점검 근거")).toBeNull();
  // 승인될 경로는 주소에서 읽는다 — 좁히려면 주소를 그 경로까지 넣는다. '인증 경로 … 아래 전체' 줄은 없다(사용자 12/14)
  expect(document.getElementById("targetScopeLine")).toBeNull();
  expect(screen.queryByText(/아래 전체$/)).toBeNull();
  fireEvent.click(attest());
  fireEvent.click(screen.getByRole("button", { name: "대상 등록" }));
  await screen.findByRole("button", { name: "TXT 레코드 확인" });
  const body = JSON.parse(String(vi.mocked(apiFetch).mock.calls[1][1]?.body));
  expect(body).toMatchObject({
    path_prefixes: ["/users/v1"],
    methods: ["GET", "HEAD"],
    readonly_basis: TARGET_READONLY_STATEMENT,
    requests: 4,
    valid_hours: 4,
  });
});
it("승인된 대상 줄엔 만료 시각을 두지 않는다(사용자 12/15) — 범위 확인 뒤 오른쪽 안전 장치에 나온다", async () => {
  vi.mocked(apiFetch).mockResolvedValueOnce({ target: approved });
  render(<TargetApprovalPanel requestLimit={4} url={url} disabled={false} />);
  await screen.findByRole("button", { name: "승인 철회" });
  expect(screen.queryByText(new RegExp(dateTimeOf(approved.expires_at)))).toBeNull();
  expect(screen.queryByText(/2099-01-01T00:00:00Z/)).toBeNull();
});
it.each([
  "network-secret-detail",
  "__proto__",
  "constructor",
])("승인 결과 불명은 다시 보내지 않고 상태 재조회를 요구한다: %s", async (errorCode) => {
  const changed = vi.fn();
  vi.mocked(apiFetch)
    .mockResolvedValueOnce({ target: pending })
    .mockRejectedValueOnce(new TypeError(errorCode))
    .mockResolvedValueOnce({ target: approved });
  render(<TargetApprovalPanel requestLimit={4} url={url} disabled={false} onChanged={changed} />);
  const allow = await screen.findByRole("button", { name: "TXT 레코드 확인" });
  fireEvent.click(allow);
  // 결과 불명이면 [대상 승인 다시 조회]만 켜진다. '변경 결과를 확인하지 못했습니다' 문장은 없다(사용자 12/14)
  await waitFor(() => expect(screen.getByRole("button", { name: "대상 승인 다시 조회" })).toBeEnabled());
  expect(screen.queryByText(/변경 결과를 확인하지 못했습니다/)).toBeNull();
  expect(changed).not.toHaveBeenCalled();
  expect(allow).toBeDisabled();
  fireEvent.click(allow);
  expect(apiFetch).toHaveBeenCalledTimes(2);
  expect(screen.queryByText(/승인된 대상:/)).toBeNull();
  expect(document.body).not.toHaveTextContent(errorCode);
  fireEvent.click(screen.getByRole("button", { name: "대상 승인 다시 조회" }));
  await screen.findByRole("button", { name: "승인 철회" });
  expect(apiFetch).toHaveBeenCalledTimes(3);
  expect(changed).not.toHaveBeenCalled();
});
it("철회 후 기존 승인 표시를 제거하고 새 등록을 허용한다", async () => {
  const changed = vi.fn();
  vi.mocked(apiFetch)
    .mockResolvedValueOnce({ target: approved })
    .mockResolvedValueOnce({ target: { ...approved, state: "revoked" } });
  render(<TargetApprovalPanel requestLimit={4} url={url} disabled={false} onChanged={changed} />);
  fireEvent.click(await screen.findByRole("button", { name: "승인 철회" }));
  await screen.findByText(/승인을 철회했습니다/);
  expect(screen.queryByRole("button", { name: "승인 철회" })).toBeNull();
  expect(screen.queryByText(/승인된 대상:/)).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "대상 등록하기" }));
  expect(screen.getByRole("button", { name: "대상 등록" })).toBeVisible();
  expect(changed).toHaveBeenCalledTimes(1);
});
it("다른 origin의 승인 응답은 적용하지 않는다", async () => {
  const changed = vi.fn();
  vi.mocked(apiFetch)
    .mockResolvedValueOnce({ target: pending })
    .mockResolvedValueOnce({ target: { ...approved, origin: "https://other.example.test" } });
  render(<TargetApprovalPanel requestLimit={4} url={url} disabled={false} onChanged={changed} />);
  fireEvent.click(await screen.findByRole("button", { name: "TXT 레코드 확인" }));
  await waitFor(() => expect(screen.getByRole("button", { name: "대상 승인 다시 조회" })).toBeEnabled());
  expect(screen.queryByText(/변경 결과를 확인하지 못했습니다/)).toBeNull();
  expect(changed).not.toHaveBeenCalled();
  expect(screen.queryByText(/승인된 대상:/)).toBeNull();
});
it("중복 승인 클릭·URL 변경 뒤 늦은 응답이 새 대상에 영향을 주지 않는다", async () => {
  let finish: (value: unknown) => void = () => undefined;
  const held = new Promise((resolve) => {
    finish = resolve;
  });
  const changed = vi.fn();
  vi.mocked(apiFetch).mockResolvedValueOnce({ target: pending }).mockReturnValueOnce(held).mockResolvedValueOnce({});
  const view = render(<TargetApprovalPanel requestLimit={4} url={url} disabled={false} onChanged={changed} />);
  const allow = await screen.findByRole("button", { name: "TXT 레코드 확인" });
  fireEvent.click(allow);
  fireEvent.click(allow);
  expect(apiFetch).toHaveBeenCalledTimes(2);
  view.rerender(
    <TargetApprovalPanel requestLimit={4} url="https://new.example.test/read" disabled={false} onChanged={changed} />,
  );
  await waitFor(() => expect(apiFetch).toHaveBeenCalledTimes(3));
  await act(async () => finish({ target: approved }));
  expect(changed).not.toHaveBeenCalled();
  expect(screen.queryByText(/승인된 대상:/)).toBeNull();
});

it("새 origin에는 이전 대상의 쓰기 동의가 넘어가지 않는다", async () => {
  vi.mocked(apiFetch).mockResolvedValue({});
  const view = render(<TargetApprovalPanel requestLimit={4} url={url} disabled={false} allowStateChanges />);
  await waitFor(() => expect(apiFetch).toHaveBeenCalledTimes(1));
  fireEvent.click(screen.getByRole("button", { name: "대상 등록하기" }));
  const write = () => screen.getByRole("checkbox", { name: /^시험 환경입니다/ });
  // 쓰기 동의는 한 줄(동의하는 뜻)만 보이고 실제 집행 설명은 (?) 메모에 둔다(사용자 12/11 '말 좀 줄이자')
  const label = write().closest("label") as HTMLElement;
  const note = within(label).getByRole("note", { hidden: true });
  expect(note).not.toBeVisible();
  // 쓰기 동의는 AI 자동 모드가 건마다 묻지 않고 보낸다는 뜻까지 담는다(C21, #525 이경준 리뷰). 이 체크가 실제로 허락하는
  // 핵심이라 (?)를 열지 않아도 보이는 한 줄에 둔다(#1314 민준 리뷰 P2) — 숨은 메모가 아니라 한 줄에서 나온 이름이어야 한다
  expect(write()).toHaveAccessibleName(/AI 자동 승인은 묻지 않음/);
  expect(note).not.toHaveTextContent(/AI 자동 승인/);
  fireEvent.click(within(label).getByRole("button", { name: "쓰기 승인 설명 보기" }));
  expect(note).toBeVisible();
  expect(note).toHaveTextContent("사용자 승인은 요청마다 전송 전에 확인합니다");
  // 실제 집행대로 적는다: DELETE만 보내지 않고, 초기화·결제 같은 경로는 운영자가 제외 경로에 넣어야 막힌다(2026-11-21,
  // 서버 동의 판 auto_without_confirmation_v2). 이전 문구 "삭제·초기화·결제는 제외"는 지키지 못하는 약속이었다.
  expect(note).toHaveTextContent(/DELETE 요청은 보내지 않습니다/);
  expect(note).toHaveTextContent(/제외 경로에\s*넣어야 막힙니다/);
  expect(label).not.toHaveTextContent(/삭제\/초기화\/결제는 제외/);
  expect(note).toHaveTextContent("어떤 쓰기 요청이 나갈지 미리 모두 알 수 없고 대상 데이터나 상태가 바뀔 수 있습니다");
  // 동의 체크 두 줄은 한 묶음에 붙어 있다(사용자 12/14)
  expect(label.parentElement).toBe(attest().closest("label")?.parentElement);
  expect(label.parentElement).not.toBe(document.getElementById("targetRegister"));
  fireEvent.click(write());
  expect(write()).toBeChecked();
  view.rerender(
    <TargetApprovalPanel requestLimit={4} url="https://second.example.test/read" disabled={false} allowStateChanges />,
  );
  await waitFor(() => expect(apiFetch).toHaveBeenCalledTimes(2));
  // 주소가 바뀌면 등록 칸은 다시 접힌다. 다시 펼쳐도 이전 대상의 동의는 없다
  expect(screen.queryByRole("checkbox")).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "대상 등록하기" }));
  expect(write()).not.toBeChecked();
  fireEvent.click(attest());
  fireEvent.click(screen.getByRole("button", { name: "대상 등록" }));
  await waitFor(() => expect(apiFetch).toHaveBeenCalledTimes(3));
  expect(JSON.parse(String(vi.mocked(apiFetch).mock.calls[2][1]?.body)).methods).toEqual(["GET", "HEAD"]);
});

it("시안 v91 모양: 소유 확인 필요 딱지 · 등록 칸은 접혀 있다가 펼치면 첫 칸으로", async () => {
  vi.mocked(apiFetch).mockResolvedValueOnce({});
  render(<TargetApprovalPanel requestLimit={4} url={url} disabled={false} />);
  await waitFor(() => expect(apiFetch).toHaveBeenCalledTimes(1));
  expect(screen.getByText("소유 확인 필요")).toBeVisible();
  // 머리는 제목 한 줄뿐(사용자 12/14) — 주소는 바로 위 주소 칸에 있어 다시 적지 않는다. '승인' 대신 '인증',
  // 등록 전 설명 줄('대상을 등록하면 …')은 없다
  expect(screen.getByText("아직 인증되지 않은 대상입니다")).toBeVisible();
  expect(screen.queryByText(/아직 승인되지 않은 대상/)).toBeNull();
  expect(screen.queryByText(/대상을 등록하면/)).toBeNull();
  // 접혀 있을 때는 입력칸이 없다 (시안처럼 한 줄 + 버튼)
  expect(screen.queryByRole("checkbox", { name: ATTEST })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "대상 등록하기" }));
  await waitFor(() => expect(attest()).toHaveFocus());
  fireEvent.click(screen.getByRole("button", { name: "접기" }));
  expect(screen.queryByRole("checkbox", { name: ATTEST })).toBeNull();
  expect(apiFetch).toHaveBeenCalledTimes(1);
});
it("시안 v91 모양: 소유 확인 대기는 TXT 레코드 이름 · 유형 · 값과 복사 버튼", async () => {
  const writeText = vi.fn().mockResolvedValue(undefined);
  // 시험 뒤 원래 클립보드로 되돌린다 (다른 시험에 새지 않게)
  const before = Object.getOwnPropertyDescriptor(navigator, "clipboard");
  Object.defineProperty(navigator, "clipboard", { value: { writeText }, configurable: true });
  onTestFinished(() => {
    if (before) Object.defineProperty(navigator, "clipboard", before);
    else Reflect.deleteProperty(navigator, "clipboard");
  });
  vi.mocked(apiFetch).mockResolvedValueOnce({ target: pending });
  render(<TargetApprovalPanel requestLimit={4} url={url} disabled={false} />);
  await screen.findByRole("button", { name: "TXT 레코드 확인" });
  expect(screen.getByText("소유 확인 필요")).toBeVisible();
  expect(document.getElementById("targetChallengeName")).toHaveTextContent(pending.challenge_name);
  expect(document.getElementById("targetChallengeValue")).toHaveTextContent(pending.challenge_value);
  expect(screen.getByText("TXT")).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "값 복사" }));
  expect(writeText).toHaveBeenCalledWith(pending.challenge_value);
  await screen.findByText("복사됨");
  // 복사는 서버에 아무것도 보내지 않는다
  expect(apiFetch).toHaveBeenCalledTimes(1);
});

// 회차당 요청 상한은 설치가 프로필로 준 값만 쓴다. 고정값으로 등록하지 않고, 값이 없으면 등록을 막는다.
it("설치 상한이 없으면 등록하지 않고 이유를 보인다", async () => {
  vi.mocked(apiFetch).mockResolvedValueOnce({});
  render(<TargetApprovalPanel url={url} disabled={false} />);
  await waitFor(() => expect(apiFetch).toHaveBeenCalledTimes(1));
  fireEvent.click(screen.getByRole("button", { name: "대상 등록하기" }));
  fireEvent.click(attest());
  expect(screen.getByText("설치의 회차당 요청 상한을 받지 못해 대상을 등록할 수 없습니다")).toBeInTheDocument();
  expect(screen.getByRole("button", { name: "대상 등록" })).toBeDisabled();
  expect(apiFetch).toHaveBeenCalledTimes(1);
});
it("설치 상한으로 등록하고, 등록 칸 / TXT 확인 대기 / 승인 화면엔 회차당 요청 상한 줄이 없다", async () => {
  vi.mocked(apiFetch)
    .mockResolvedValueOnce({})
    .mockResolvedValueOnce({ target: { ...pending, requests: 400 } });
  render(<TargetApprovalPanel url={url} disabled={false} requestLimit={400} />);
  await waitFor(() => expect(apiFetch).toHaveBeenCalledTimes(1));
  fireEvent.click(screen.getByRole("button", { name: "대상 등록하기" }));
  // 등록 칸엔 상한 줄을 두지 않는다(사용자 11/18) — 값은 설치 상한 그대로 보낸다
  expect(document.getElementById("targetRequestLimit")).toBeNull();
  fireEvent.click(attest());
  fireEvent.click(screen.getByRole("button", { name: "대상 등록" }));
  await screen.findByRole("button", { name: "TXT 레코드 확인" });
  expect(JSON.parse(String(vi.mocked(apiFetch).mock.calls[1][1]?.body)).requests).toBe(400);
  // TXT 확인 대기에도 상한 줄은 없다(사용자 12/15) — TXT 레코드만
  expect(document.getElementById("targetPendingRequestLimit")).toBeNull();
  expect(document.getElementById("targetChallengeName")?.closest("p, div")?.parentElement).not.toHaveTextContent(
    "회차당 요청 상한",
  );
  cleanup();
  vi.mocked(apiFetch).mockResolvedValueOnce({ target: { ...approved, requests: 400, path_prefixes: ["/"] } });
  render(<TargetApprovalPanel url={url} disabled={false} requestLimit={400} />);
  await screen.findByRole("button", { name: "승인 철회" });
  // 승인된 대상은 주소 밑에 [승인 철회]만 — 인증 경로 / 메서드 / 상한 / 만료, 서버가 확인한 연결 줄은 없다(사용자 12/15)
  const box = document.getElementById("targetApproval") as HTMLElement;
  for (const t of [
    "인증 경로",
    "메서드",
    "회차당 요청 상한",
    "만료",
    "서버가 확인한 연결",
    "10.200.1.10",
    "TLS 공개키",
  ])
    expect(box).not.toHaveTextContent(t);
});

// 새 점검 주소 밑 인증 줄(사용자 12/15): 상자 없이 서버 답을 받으면 바로 주소 밑에 두고, 상태는 onStatus 로 부모('사이트 주소'
// 옆 딱지)에 알린다. 누르면 바로 등록하는 [URL 인증]은 부모가 준 자리(actionHost, 새 점검은 '사이트 주소' 줄 오른쪽 끝)에 둔다
describe("주소 밑 인증 줄 모드(inline / onStatus)", () => {
  /** 소유 확인 상자(테두리 칸)가 없는지 */
  const boxless = () => expect(document.getElementById("targetApproval")?.querySelector(`.${s.verify}`)).toBeNull();

  it("답 전엔 아무것도 없고, '등록 안 됨'이면 상자 없는 한 줄에 '아직 인증되지 않은 대상입니다'와 (자리를 받지 않았으면) [URL 인증]을 둔다", async () => {
    vi.mocked(apiFetch).mockResolvedValueOnce({});
    const onStatus = vi.fn();
    render(<TargetApprovalPanel requestLimit={4} url={url} disabled={false} inline onStatus={onStatus} />);
    // 서버 답 전에는 '등록 안 됨'이 아니라 '묻는 중'이고 줄도 없다
    expect(onStatus.mock.calls[0][0]).toBe("loading");
    expect(document.getElementById("targetApproval")).toBeNull();
    await waitFor(() => expect(onStatus).toHaveBeenLastCalledWith("none"));
    const line = screen.getByText("아직 인증되지 않은 대상입니다");
    const register = screen.getByRole("button", { name: "URL 인증" });
    expect(register.parentElement).toBe(line.parentElement);
    boxless();
    expect(screen.queryByRole("button", { name: "대상 등록" })).toBeNull();
    expect(screen.queryByRole("button", { name: "대상 등록하기" })).toBeNull();
    expect(screen.queryByRole("button", { name: "접기" })).toBeNull();
    expect(screen.queryByText("소유 확인 필요")).toBeNull();
    // 줄이 저절로 나와도 주소를 치던 커서를 체크 줄로 뺏지 않는다
    expect(attest()).not.toHaveFocus();
    expect(register).toBeDisabled();
    fireEvent.click(attest());
    expect(register).toBeEnabled();
  });

  it("[URL 인증]을 그릴 곳(actionHost)을 주면 줄이 아니라 거기에 그리고, 주소 전 / 묻는 중엔 꺼 둔 채 까닭을 마우스 글로, TXT 대기면 거기 아무것도 두지 않는다", async () => {
    const host = document.createElement("span");
    document.body.append(host);
    onTestFinished(() => host.remove());
    // 쓸 수 없는 주소: 서버에 묻지 않고 꺼진 [URL 인증]만
    const { rerender } = render(
      <TargetApprovalPanel requestLimit={4} url="ftp://x.test/" disabled={false} inline actionHost={host} />,
    );
    const invalid = within(host).getByRole("button", { name: "URL 인증" });
    expect(invalid).toBeDisabled();
    expect(invalid).toHaveAttribute("title", "점검할 사이트 주소를 먼저 넣으세요");
    expect(document.getElementById("targetApproval")).toBeNull();
    expect(apiFetch).not.toHaveBeenCalled();
    // 묻는 중: 줄은 아직 없고 [URL 인증]은 꺼진 채
    let answer: (value: unknown) => void = () => undefined;
    vi.mocked(apiFetch).mockImplementationOnce(
      () =>
        new Promise((done) => {
          answer = done;
        }),
    );
    rerender(<TargetApprovalPanel requestLimit={4} url={url} disabled={false} inline actionHost={host} />);
    const asking = within(host).getByRole("button", { name: "URL 인증" });
    expect(asking).toBeDisabled();
    expect(asking).toHaveAttribute("title", "이 주소의 승인 상태를 확인하는 중입니다");
    expect(document.getElementById("targetApproval")).toBeNull();
    await act(async () => answer({}));
    const line = await screen.findByText("아직 인증되지 않은 대상입니다");
    const register = screen.getByRole("button", { name: "URL 인증" });
    expect(host).toContainElement(register);
    expect(line.parentElement).not.toContainElement(register);
    // 자리가 아직 없으면(null) 어디에도 그리지 않는다
    rerender(<TargetApprovalPanel requestLimit={4} url={url} disabled={false} inline actionHost={null} />);
    expect(screen.queryByRole("button", { name: "URL 인증" })).toBeNull();
    expect(screen.getByText("아직 인증되지 않은 대상입니다")).toBeInTheDocument();
    cleanup();
    vi.mocked(apiFetch).mockResolvedValueOnce({ target: pending });
    render(<TargetApprovalPanel requestLimit={4} url={url} disabled={false} inline actionHost={host} />);
    expect(await screen.findByRole("button", { name: "TXT 레코드 확인" })).toBeInTheDocument();
    expect(host).toBeEmptyDOMElement();
    cleanup();
    vi.mocked(apiFetch).mockResolvedValueOnce({ target: approved });
    render(<TargetApprovalPanel requestLimit={4} url={url} disabled={false} inline actionHost={host} />);
    expect(await screen.findByRole("button", { name: "승인 철회" })).toBeInTheDocument();
    expect(host).toBeEmptyDOMElement();
  });

  it("부모가 권한 확인 줄을 그리면(attested) 그 줄을 다시 그리지 않고 그 값으로 바로 등록하며, 쓰기 동의 줄만 동의 자리에 둔다", async () => {
    const host = document.createElement("span");
    const consent = document.createElement("div");
    document.body.append(host, consent);
    onTestFinished(() => {
      host.remove();
      consent.remove();
    });
    vi.mocked(apiFetch).mockResolvedValueOnce({}).mockResolvedValueOnce({ target: pending });
    const view = (attested: boolean, allowStateChanges = false) => (
      <TargetApprovalPanel
        requestLimit={4}
        url={url}
        disabled={false}
        inline
        actionHost={host}
        consentHost={consent}
        attested={attested}
        allowStateChanges={allowStateChanges}
      />
    );
    const { rerender } = render(view(false));
    await screen.findByText("아직 인증되지 않은 대상입니다");
    expect(screen.queryByRole("checkbox", { name: ATTEST })).toBeNull();
    // 쓰기 동의가 없는 설치면 동의 자리에 빈 묶음도 두지 않는다(약관 동의 칸 사이 간격이 생기지 않게)
    expect(consent).toBeEmptyDOMElement();
    const register = within(host).getByRole("button", { name: "URL 인증" });
    expect(register).toBeDisabled();
    expect(register).toHaveAttribute("title", "오른쪽 약관 동의에 체크하세요");
    rerender(view(true, true));
    expect(
      within(consent).getByRole("checkbox", { name: new RegExp(`^${TARGET_WRITE_STATEMENT}`) }),
    ).toBeInTheDocument();
    expect(within(consent).queryByRole("checkbox", { name: ATTEST })).toBeNull();
    expect(register).toBeEnabled();
    expect(register).not.toHaveAttribute("title");
    fireEvent.click(register);
    await screen.findByRole("button", { name: "TXT 레코드 확인" });
    const [path, init] = vi.mocked(apiFetch).mock.calls[1];
    expect(path).toBe("/api/product/targets");
    expect(JSON.parse(String(init?.body))).toMatchObject({
      readonly_basis: TARGET_READONLY_STATEMENT,
      methods: ["GET", "HEAD"],
    });
  });

  it("오른쪽 약관 동의(consentHost)의 쓰기 동의 줄은 주소 전 / 묻는 중 / 등록한 뒤에도 같은 칸으로 늘 남는다 (사용자 12/15 '계속 뜨게')", async () => {
    const host = document.createElement("span");
    const consent = document.createElement("div");
    document.body.append(host, consent);
    onTestFinished(() => {
      host.remove();
      consent.remove();
    });
    const writes = ["GET", "HEAD", "POST", "PUT", "PATCH"];
    let answer: (value: unknown) => void = () => undefined;
    vi.mocked(apiFetch)
      .mockImplementationOnce(
        () =>
          new Promise((resolve) => {
            answer = resolve;
          }) as never,
      )
      .mockResolvedValueOnce({ target: { ...pending, methods: writes } })
      .mockResolvedValueOnce({ target: { ...approved, methods: writes } });
    const view = (address: string) => (
      <TargetApprovalPanel
        requestLimit={4}
        url={address}
        disabled={false}
        inline
        actionHost={host}
        consentHost={consent}
        attested
        allowStateChanges
      />
    );
    const write = () => within(consent).getByRole("checkbox", { name: new RegExp(`^${TARGET_WRITE_STATEMENT}`) });
    const why = (box: HTMLElement) => box.closest("label")?.getAttribute("title") ?? null;
    const { rerender } = render(view(""));
    // 주소 전: 꺼진 채 있고 까닭은 마우스 글
    const box = write();
    expect(box).toBeDisabled();
    expect(why(box)).toBe("점검할 사이트 주소를 먼저 넣으세요");
    // 묻는 중에도 같은 칸 그대로
    rerender(view(url));
    expect(write()).toBe(box);
    expect(box).toBeDisabled();
    expect(why(box)).toBe("이 주소의 승인 상태를 확인하는 중입니다");
    await act(async () => answer({}));
    await screen.findByText("아직 인증되지 않은 대상입니다");
    // 등록할 수 있을 때만 켜진다
    expect(write()).toBe(box);
    expect(box).toBeEnabled();
    expect(why(box)).toBeNull();
    fireEvent.click(box);
    fireEvent.click(within(host).getByRole("button", { name: "URL 인증" }));
    await screen.findByRole("button", { name: "TXT 레코드 확인" });
    expect(JSON.parse(String(vi.mocked(apiFetch).mock.calls[1][1]?.body))).toMatchObject({
      methods: writes,
      reversible_writes: true,
    });
    // 등록한 뒤(TXT 대기, 승인): 보낸 메서드대로 체크된 채 꺼진다
    expect(write()).toBe(box);
    expect(box).toBeChecked();
    expect(box).toBeDisabled();
    expect(why(box)).toBe("등록할 때 고른 값입니다");
    fireEvent.click(screen.getByRole("button", { name: "TXT 레코드 확인" }));
    await screen.findByRole("button", { name: "승인 철회" });
    expect(write()).toBe(box);
    expect(box).toBeChecked();
    expect(box).toBeDisabled();
  });

  it("이미 인증된 대상을 열면 쓰기 동의 줄은 그 승인의 메서드대로 체크 여부를 보이고 꺼져 있다 (사용자 12/15)", async () => {
    const consent = document.createElement("div");
    document.body.append(consent);
    onTestFinished(() => consent.remove());
    const write = () => within(consent).getByRole("checkbox", { name: new RegExp(`^${TARGET_WRITE_STATEMENT}`) });
    const view = (
      <TargetApprovalPanel
        requestLimit={4}
        url={url}
        disabled={false}
        inline
        consentHost={consent}
        attested={false}
        allowStateChanges
      />
    );
    // 쓰기까지 승인된 대상: 체크된 채
    vi.mocked(apiFetch).mockResolvedValueOnce({ target: { ...approved, methods: ["GET", "HEAD", "POST"] } });
    render(view);
    await screen.findByRole("button", { name: "승인 철회" });
    expect(write()).toBeChecked();
    expect(write()).toBeDisabled();
    cleanup();
    // 조회만 승인된 대상: 체크 없이
    vi.mocked(apiFetch).mockResolvedValueOnce({ target: approved });
    render(view);
    await screen.findByRole("button", { name: "승인 철회" });
    expect(write()).not.toBeChecked();
    expect(write()).toBeDisabled();
  });

  it("등록 뒤 TXT 대기 / 승인 상태를 알리고, TXT 레코드도 상자 없이 같은 자리에 둔다", async () => {
    vi.mocked(apiFetch).mockResolvedValueOnce({ target: pending });
    const onStatus = vi.fn();
    render(<TargetApprovalPanel requestLimit={4} url={url} disabled={false} inline onStatus={onStatus} />);
    await waitFor(() => expect(onStatus).toHaveBeenLastCalledWith("pending"));
    expect(screen.getByRole("button", { name: "TXT 레코드 확인" })).toBeInTheDocument();
    expect(screen.getByText(pending.challenge_value)).toBeInTheDocument();
    expect(screen.getByText("아래 TXT 레코드를 도메인 DNS에 추가한 뒤 확인을 누르세요.")).toBeInTheDocument();
    boxless();
    expect(screen.queryByText("소유 확인 필요")).toBeNull();
    expect(screen.queryByRole("button", { name: "URL 인증" })).toBeNull();
    cleanup();
    vi.mocked(apiFetch).mockResolvedValueOnce({ target: approved });
    render(<TargetApprovalPanel requestLimit={4} url={url} disabled={false} inline onStatus={onStatus} />);
    await waitFor(() => expect(onStatus).toHaveBeenLastCalledWith("approved"));
    expect(screen.getByRole("button", { name: "승인 철회" })).toBeInTheDocument();
    expect(screen.queryByText("승인된 대상")).toBeNull();
    expect(screen.queryByText("아직 인증되지 않은 대상입니다")).toBeNull();
  });

  it("API 없음 / 쓸 수 없는 주소는 줄 없이 '등록 안 됨'과 나눠 알린다", async () => {
    const onStatus = vi.fn();
    vi.mocked(apiFetch).mockRejectedValueOnce(new ApiError(404, "unsupported"));
    render(<TargetApprovalPanel requestLimit={4} url={url} disabled={false} inline onStatus={onStatus} />);
    await waitFor(() => expect(onStatus).toHaveBeenLastCalledWith("unsupported"));
    expect(document.getElementById("targetApproval")).toBeNull();
    cleanup();
    render(<TargetApprovalPanel requestLimit={4} url="ftp://x.test/" disabled={false} inline onStatus={onStatus} />);
    await waitFor(() => expect(onStatus).toHaveBeenLastCalledWith("invalid"));
    expect(document.getElementById("targetApproval")).toBeNull();
  });

  it("확인 실패면 같은 줄에 '인증 상태를 확인하지 못했습니다'와 [대상 승인 다시 조회]를 두고, 확인될 때까지 등록은 꺼 두며 '인증 안 됨'으로 단정하지 않는다", async () => {
    vi.mocked(apiFetch).mockRejectedValue(new ApiError(503, "mirror_offline_not_saved"));
    const onStatus = vi.fn();
    render(<TargetApprovalPanel requestLimit={4} url={url} disabled={false} inline onStatus={onStatus} />);
    await waitFor(() => expect(onStatus).toHaveBeenLastCalledWith("uncertain"));
    const line = screen.getByText("인증 상태를 확인하지 못했습니다");
    expect(screen.queryByText(/아직 인증되지 않은 대상입니다/)).toBeNull();
    expect(screen.queryByText(/승인 상태를 확인하지 못했습니다/)).toBeNull();
    // 줄과 같은 뜻의 실패 글('대상 승인을 확인하지 못했습니다.')은 밑에 또 적지 않는다
    expect(screen.queryByText(/대상 승인을 확인하지 못했습니다/)).toBeNull();
    expect(screen.queryByText(/대상 목록을 다시 조회/)).toBeNull();
    boxless();
    const retry = screen.getByRole("button", { name: "대상 승인 다시 조회" });
    expect(retry.parentElement).toBe(line.parentElement);
    expect(screen.getByRole("button", { name: "URL 인증" })).toBeDisabled();
    expect(attest()).toBeDisabled();
    // 다시 물어 답을 받으면 등록할 수 있다
    vi.mocked(apiFetch).mockResolvedValueOnce({});
    fireEvent.click(retry);
    await waitFor(() => expect(onStatus).toHaveBeenLastCalledWith("none"));
    expect(attest()).toBeEnabled();
    expect(screen.getByText("아직 인증되지 않은 대상입니다")).toBeInTheDocument();
  });
});
