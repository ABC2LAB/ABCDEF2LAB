// 점검 시작·경과·소요 표시 (docs/contracts/diagnosis-run-timing.md '화면 인계').
// 서버가 확인해 저장한 started_at·finished_at 만 쓴다 — 브라우저 시작 시각·새 스톱워치·보고서 saved_at 대용·ETA 를 만들지 않는다.
// 파서(diagnosis-run-timing.ts)가 형식·사실 결속·순서(finished_at ≥ started_at)를 이미 닫았다. 여기는 표시용 계산만.

import { utcNanos } from "@/lib/diagnosis/diagnosis-run-timing";
import type { URLDiagnosisJob } from "@/lib/diagnosis/diagnosis-url";

import { dateTimeOf, fmtDur, toMs } from "./map";
import { URL_ENDED_STATES } from "./urlMap";

type Timing = Pick<URLDiagnosisJob, "state" | "started" | "started_at" | "finished_at">;

/** 경과를 셀 수 있는 상태. unknown 은 finished_at 이 없어도 실행 중이라는 근거가 아니다(계약 §화면 인계 4). */
const TICKING: readonly URLDiagnosisJob["state"][] = ["running", "stopping"];

/** 서버가 확인한 시작 시각(로컬 'YYYY-MM-DD HH:MM:SS'). 없으면 null. */
export function runStartText(job: Timing | null | undefined): string | null {
  return job?.started_at ? dateTimeOf(job.started_at) || null : null;
}

/** 소요(초) = finished_at − started_at. 둘 중 하나라도 없으면 null — 추정하지 않는다(§화면 인계 2·3). */
export function runDurationSec(job: Timing | null | undefined): number | null {
  const start = toMs(job?.started_at);
  const finish = toMs(job?.finished_at);
  if (start === null || finish === null) return null;
  return Math.max(0, Math.floor((finish - start) / 1000));
}

/**
 * 진행 중 경과(초) = 지금 − started_at. 서버 시작 시각이 기준이라 새로고침·재연결에도 0 으로 돌아가지 않는다(§화면 인계 1).
 * 실행 중(running·stopping)이고 아직 마감 시각이 없을 때만. nowMs 가 0(마운트 전)이면 null.
 * 브라우저 시계가 서버보다 늦어 음수가 되면 0 으로 둔다.
 */
export function runElapsedSec(job: Timing | null | undefined, nowMs: number): number | null {
  if (!job || !TICKING.includes(job.state) || job.finished_at || nowMs <= 0) return null;
  const start = toMs(job.started_at);
  if (start === null) return null;
  return Math.max(0, Math.floor((nowMs - start) / 1000));
}

/**
 * 시작 시각이 없을 때 '연결 전' 딱지에 붙이는 이유. 시작 전 · 시작 없이 끝남 · 시작 확인 안 됨(결과 불명) ·
 * 시각을 남기지 않은 이전 회차를 나눈다 — 끝난 회차를 곧 시작될 것처럼 읽히게 하지 않는다.
 */
export function runStartMissingWhy(job: Timing | null | undefined): string {
  if (!job) return "점검 상태를 아직 읽지 못했습니다";
  if (!job.started) {
    if (URL_ENDED_STATES.includes(job.state)) return "엔진 실행이 시작되지 않고 끝났습니다";
    if (job.state === "unknown") return "엔진 실행 시작이 확인되지 않았습니다";
    return "아직 엔진 실행이 시작되지 않았습니다";
  }
  return "서버가 시작 시간을 남기지 않은 이전 회차입니다";
}

/**
 * 소요가 없을 때의 이유. 마감 시각이 없을 때 실행 중(running·stopping)이면 '아직 없음', 그 밖(결과 불명·끝난 상태)이면
 * '남기지 않음' — 결과 불명의 finished_at 부재를 곧 생길 값처럼 읽히게 하지 않는다(§화면 인계 4).
 */
export function runDurationMissingWhy(job: Timing | null | undefined): string {
  if (!job) return "점검 상태를 아직 읽지 못했습니다";
  if (job.started_at && !job.finished_at)
    return TICKING.includes(job.state)
      ? "마감 시간이 아직 없습니다. 시작/마감 시간이 둘 다 있을 때만 셉니다"
      : "서버가 마감 시간을 남기지 않았습니다. 시작/마감 시간이 둘 다 있을 때만 셉니다";
  return "시작/마감 시간이 둘 다 있을 때만 셉니다";
}

type Limited = Pick<URLDiagnosisJob, "state" | "started" | "time_limit">;

/** 서버 시각(RFC3339Nano UTC) → ms. 파서가 형식을 닫았으니 여기서 못 읽으면 null. */
function serverMs(at: string): number | null {
  const n = utcNanos(at);
  return n === undefined ? null : Number(n / BigInt(1_000_000));
}

/** 남은 시간(초): 회차 전체(run_deadline_at까지) · 모델 호출(model_close_at까지). 지난 값은 0. */
export type RunTimeLeft = { runSec: number; modelSec: number };

/**
 * 서버가 집행하는 시간 상한까지 남은 시간(diagnosis-run-timing.md §시간 상한). 실행 중(running · stopping)이고 상한과
 * 서버 시계 차(clockOffsetMs = server_time − 받은 순간 브라우저 시각)가 있을 때만 센다. 서버 지금 = 브라우저 지금 + 시계 차.
 * 상한이 없으면 started_at + 실행 시간 등으로 대신 세지 않는다. 일시정지해도 상한은 그대로 흐른다(서버가 멈추지 않음).
 */
export function runTimeLeft(
  job: Limited | null | undefined,
  nowMs: number,
  clockOffsetMs: number | null,
): RunTimeLeft | null {
  if (!job?.time_limit || !TICKING.includes(job.state) || clockOffsetMs === null || nowMs <= 0) return null;
  const run = serverMs(job.time_limit.run_deadline_at);
  const model = serverMs(job.time_limit.model_close_at);
  if (run === null || model === null) return null;
  const serverNow = nowMs + clockOffsetMs;
  const left = (at: number) => Math.max(0, Math.floor((at - serverNow) / 1000));
  return { runSec: left(run), modelSec: left(model) };
}

/** 남은 시간 칸의 글: '12분 · 모델 호출 8분 남음'. 모델 호출 마감이 지났으면 '모델 호출 마감됨'(남은 건 정리 · 확정 단계). */
export function runTimeLeftText(left: RunTimeLeft): string {
  return `${fmtDur(left.runSec)} / ${left.modelSec > 0 ? `모델 호출 ${fmtDur(left.modelSec)} 남음` : "모델 호출 마감됨"}`;
}

/** 남은 시간을 셀 수 없을 때 '연결 전' 딱지 이유. 시작 전 · 결과 불명 · 상한 없는 회차 · 서버 시각 대기를 나눈다. */
export function runTimeLeftMissingWhy(job: Limited | null | undefined): string {
  if (!job) return "점검 상태를 아직 읽지 못했습니다";
  if (job.state === "unknown") return "실행 상태를 확인하지 못해 남은 시간을 세지 않습니다";
  if (URL_ENDED_STATES.includes(job.state)) return "완료된 점검은 남은 시간을 세지 않습니다";
  if (!job.started && !TICKING.includes(job.state)) return "점검이 시작되면 서버가 시간 상한을 정합니다";
  if (!job.time_limit) return "서버가 이 회차의 시간 상한을 주지 않았습니다. 이전 회차이거나 이전 서버입니다";
  return "서버 시간을 받으면 셉니다";
}

/** 남은 시간 칸 설명(마우스): 일시정지해도 상한은 흐른다는 것 */
export const RUN_TIME_LEFT_TITLE =
  "서버가 정한 회차 시간 상한까지 남은 시간입니다. 일시정지해도 상한 시간은 그대로입니다. 모델 호출이 먼저 마감되고, 남은 시간에 진행 중 요청 정리 / 확정 단계 / 마감을 합니다";
