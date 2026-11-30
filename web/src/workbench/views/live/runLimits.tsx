"use client";

// 오른쪽 '점검 정보'의 남은 시간 · 확정 단계 칸(#991 time_limit · server_time · confirmation). 값은 서버 스토어(useUrl)의
// 상태 응답에서만 온다. 글은 seam(runTimeLeft · runConfirmationView)이 정하고 여기는 그리기만 한다.

import type { ReactNode } from "react";

import type { URLDiagnosisJob } from "@/lib/diagnosis/diagnosis-url";

import { NotYet } from "../../live/parts";
import { runConfirmationView } from "../../live/runConfirmation";
import { RUN_TIME_LEFT_TITLE, runTimeLeft, runTimeLeftMissingWhy, runTimeLeftText } from "../../live/runTiming";
import { useUrl } from "../../live/urlDiagnosis";
import { URL_ENDED_STATES } from "../../live/urlMap";

/** 남은 시간을 다시 세는 주기(ms). 서버 상한 시각이 기준이라 표시 갱신 간격일 뿐이다(경과와 같은 주기) */
export const TIME_LEFT_TICK_MS = 10_000;

/** 남은 시간 값. now 는 부르는 쪽 시계(경과와 같은 주기로 다시 센다) */
export function TimeLeftValue({ job, now }: { job: URLDiagnosisJob | null; now: number }): ReactNode {
  const offset = useUrl((st) => st.clockOffsetMs);
  const left = runTimeLeft(job, now, offset);
  if (!left) return <NotYet why={runTimeLeftMissingWhy(job)} />;
  return <span title={RUN_TIME_LEFT_TITLE}>{runTimeLeftText(left)}</span>;
}

/**
 * 확정 단계 값. 서버가 칸을 안 실었거나 지금 회차를 모르면(재조회 실패 등으로 job 이 없음) null — 줄째 빼고 그리지 않는다.
 * 확정 단계 결과는 그 회차 상태 응답에 딸린 값이라 회차 없이 보이지 않는다(#1009 이동찬 P2)
 */
export function useConfirmationValue(job: URLDiagnosisJob | null): ReactNode | null {
  const confirmation = useUrl((st) => st.confirmation);
  const view = job ? runConfirmationView(confirmation, URL_ENDED_STATES.includes(job.state)) : null;
  if (!view) return null;
  return (
    <span title={view.title}>
      {view.text}
      {view.reason ? ` · ${view.reason}` : ""}
    </span>
  );
}
