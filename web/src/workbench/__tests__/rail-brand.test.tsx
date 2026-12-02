import "@testing-library/jest-dom/vitest";

import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import { DASH_MODE_KEY, loadDashMode, setDashMode, useDashModeStore } from "../live/dashMode";
import { type Shell, ShellContext, type View } from "../shell";
import { Rail } from "../ui/Rail";

const noop = () => undefined;
const shell = (route: View, goTo: (v: View) => void = noop): Shell => ({
  route,
  navSeq: 1,
  narrow: false,
  phone: false,
  reduce: false,
  inspOpen: false,
  railOpen: false,
  railNewAtRoute: false,
  goTo,
  openInsp: noop,
  closeInsp: noop,
  openRail: noop,
  closeRail: noop,
  foldRail: noop,
  dashPick: noop,
});

beforeEach(() => {
  localStorage.clear();
  useDashModeStore.setState({ mode: null });
});
afterEach(cleanup);

it("레일 맨 위 JinDo 를 누르면 첫 화면인 전체 대시보드 — 점검별 보기였어도 전체로 바꾸고 기억한다(사용자 12/01)", () => {
  setDashMode("run");
  const goTo = vi.fn<(v: View) => void>();
  render(
    <ShellContext.Provider value={shell("report", goTo)}>
      <Rail />
    </ShellContext.Provider>,
  );
  fireEvent.click(screen.getByRole("button", { name: /JinDo/ }));
  expect(goTo).toHaveBeenCalledWith("dashboard");
  expect(useDashModeStore.getState().mode).toBe("all");
  expect(localStorage.getItem(DASH_MODE_KEY)).toBe("all");
});

it("대시보드 보기는 열릴 때마다 기억한 값으로 읽고, 처음이거나 모르는 값이면 전체", () => {
  loadDashMode();
  expect(useDashModeStore.getState().mode).toBe("all");
  localStorage.setItem(DASH_MODE_KEY, "run");
  loadDashMode();
  expect(useDashModeStore.getState().mode).toBe("run");
  localStorage.setItem(DASH_MODE_KEY, "weird");
  loadDashMode();
  expect(useDashModeStore.getState().mode).toBe("all");
});
