"use client";

import { create } from "zustand";

import { useUrl } from "./urlDiagnosis";

/**
 * 보고서 탭(보고서 화면 안쪽). 머리 단계 줄의 [재현·검증] · [결과 보기]가 같은 보고서 화면의 다른 탭을 열어서 화면 밖에
 * 둔다(사용자 12/15 — 단계 줄을 탐색 → 진단 → 재현·검증 → 결과 흐름에 맞춤). 탭 이름 · 순서는 보고서 화면(R_TABS)이 정한다.
 */
export type ReportTab = "list" | "verify" | "map" | "doc" | "graph" | "approvals" | "followup" | "activity";

export const useReportTab = create<{ tab: ReportTab }>()(() => ({ tab: "list" }));

export function showReportTab(tab: ReportTab): void {
  useReportTab.setState({ tab });
}

// 다른 점검으로 바뀌면(전환 · 권한 철회 · 재로그인) 처음 탭(취약점 목록)부터 — 지난 점검에서 고른 탭으로 열지 않는다
useUrl.subscribe((st, prev) => {
  if ((st.job?.task_id ?? null) !== (prev.job?.task_id ?? null)) useReportTab.setState({ tab: "list" });
});
