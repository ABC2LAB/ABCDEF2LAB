import "@testing-library/jest-dom/vitest";

import { act, cleanup, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("@/lib/diagnosis/diagnosis-url", async (orig) => ({
  ...(await orig<typeof import("@/lib/diagnosis/diagnosis-url")>()),
  readURLStatus: vi.fn(),
}));

import { signOut } from "@/lib/diagnosis/api";
import { readURLStatus, type URLDiagnosisJob } from "@/lib/diagnosis/diagnosis-url";

import { setLiveAuthState, useLiveAuthBoot } from "../live/auth";
import { clearRunInputCache, useRunInput } from "../live/runInput";
import { useSource } from "../live/source";

const read = vi.mocked(readURLStatus);
const job = (mode?: URLDiagnosisJob["input"]["workflow_mode"]) =>
  ({ input: { target_url: "https://a.example/app", workflow_mode: mode } }) as URLDiagnosisJob;

function Row({ id = "job-1" }: { id?: string }) {
  const info = useRunInput(id, "owner-1");
  return <p>{info ? `${info.host} / ${info.mode}` : "읽는 중"}</p>;
}
function Boot() {
  useLiveAuthBoot();
  return null;
}
const settle = () => act(() => Promise.resolve());

beforeEach(() => {
  clearRunInputCache();
  read.mockReset();
});
afterEach(() => cleanup());

describe("점검 주소 · 진단 모드 캐시(runInput)", () => {
  it("한 번 읽은 점검은 다시 읽지 않고(같은 id 의 앞 값이 남는다), 비우면 다시 읽는다", async () => {
    read.mockResolvedValue(job());
    render(<Row />);
    expect(await screen.findByText("a.example / 설치 범위")).toBeInTheDocument();
    cleanup();
    // 2026-11-30 product-runs 시험이 이렇게 실패했다: 다음 시험이 같은 id 로 다른 입력을 줘도 앞 값이 나온다
    read.mockResolvedValue(job("ai_auto_v1"));
    render(<Row />);
    await settle();
    expect(screen.getByText("a.example / 설치 범위")).toBeInTheDocument();
    expect(read).toHaveBeenCalledTimes(1);
    cleanup();
    clearRunInputCache();
    render(<Row />);
    expect(await screen.findByText("a.example / AI 자동 승인")).toBeInTheDocument();
    expect(read).toHaveBeenCalledTimes(2);
  });

  it("비우는 사이에 끝난 읽기는 캐시에 넣지도 보이지도 않는다(앞 세션의 응답)", async () => {
    let finish: (j: URLDiagnosisJob) => void = () => undefined;
    read.mockReturnValueOnce(
      new Promise<URLDiagnosisJob>((ok) => {
        finish = ok;
      }),
    );
    render(<Row />);
    await settle();
    clearRunInputCache();
    await act(async () => finish(job()));
    expect(screen.getByText("읽는 중")).toBeInTheDocument();
    cleanup();
    read.mockResolvedValue(job("user_approval_v1"));
    render(<Row />);
    expect(await screen.findByText("a.example / 확인하며 점검")).toBeInTheDocument();
    expect(read).toHaveBeenCalledTimes(2);
  });

  it("로그아웃 · 인증 끊김 알림이 오면 비운다 — 다시 로그인한 화면은 앞 세션에서 읽어 둔 값을 쓰지 않는다", async () => {
    useSource.setState({ source: "live" });
    setLiveAuthState("ready");
    read.mockResolvedValue(job());
    render(
      <>
        <Boot />
        <Row />
      </>,
    );
    expect(await screen.findByText("a.example / 설치 범위")).toBeInTheDocument();
    // signOut 과 회복하지 못한 401 은 같은 알림(subscribeAuthRequired)으로 온다
    act(() => signOut());
    cleanup();
    read.mockResolvedValue(job("ai_auto_v1"));
    render(<Row />);
    expect(await screen.findByText("a.example / AI 자동 승인")).toBeInTheDocument();
    expect(read).toHaveBeenCalledTimes(2);
  });
});
