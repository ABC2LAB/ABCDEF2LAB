// 대시보드 보기(사용자 11/26): 전체(모든 점검을 모은 통합 대시보드) · 점검별(고른 점검 하나 — 예전 대시보드).
// 대시보드 화면과 왼쪽 레일 로고(JinDo — 누르면 전체 대시보드, 사용자 12/01)가 같이 쓰는 값이라 화면 밖에 둔다.
// 마지막으로 고른 보기는 이 브라우저에 기억한다(못 읽으면 전체).
import { create } from "zustand";

export type DashMode = "all" | "run";
export const DASH_MODE_KEY = "abc2lab-dash-mode";

/** 읽기 전(null)에는 대시보드 본문을 그리지 않는다 — 전체가 잠깐 그려졌다 바뀌며 깜빡이고 모든 점검 결과를 읽지 않게 */
export const useDashModeStore = create<{ mode: DashMode | null }>(() => ({ mode: null }));

/** 기억한 보기를 읽어 둔다(대시보드가 열릴 때마다). 저장소를 못 쓰면 지금 보기를 그대로 두고, 처음이면 전체 */
export function loadDashMode(): void {
  let saved: string | null;
  try {
    saved = localStorage.getItem(DASH_MODE_KEY);
  } catch {
    if (useDashModeStore.getState().mode === null) useDashModeStore.setState({ mode: "all" });
    return;
  }
  useDashModeStore.setState({ mode: saved === "run" ? "run" : "all" });
}

/** 보기를 바꾸고 기억한다(기억하지 못해도 지금 화면은 바뀐다) */
export function setDashMode(mode: DashMode): void {
  useDashModeStore.setState({ mode });
  try {
    localStorage.setItem(DASH_MODE_KEY, mode);
  } catch {
    // 기억하지 못해도 지금 화면은 바뀐다
  }
}
