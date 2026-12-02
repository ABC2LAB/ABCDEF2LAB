"use client";

// 통합 대시보드(전체 보기, 2026-11-26): 점검 하나가 아니라 최근 점검 전체를 모아 본다.
// 위에서 아래로 '집계 기준 → 조치 현황 → 판정(추이 · 발견된 취약점) → 전체 취약점(한 줄) → 대상별 · 전송 통제'(끝난 점검 표는 왼쪽 목록에 있어 뺐다, 사용자 11/30).
// - 서버에 전체 합계 API 가 없어 목록 한 쪽(최근 n건)의 점검마다 읽어 더한다. 그래서 머리에 '최근 n건 기준'을 늘 적는다.
// - 같은 대상을 여러 번 점검하면 같은 취약점이 겹쳐 세지므로, 발견된 취약점 · 대상별 · 전체 취약점 목록은 '대상마다 마지막 점검'만 쓴다.
//   점검마다의 결과는 추이 차트(점검 하나 = 막대 하나, 같은 대상끼리 묶어 시간 순)로 따로 보인다.
// - 확정(증거)만 취약점이다. 검토 필요(AI 후보 · 확정 단계 의심)는 '할 일', 판단 불가는 이유가 있는 상태다. 확정 0 을
//   '취약점 없음'으로 쓰지 않고, 결과가 없거나 못 읽은 점검 · 끝까지 못 간 점검(진단 실패 · 중지)의 0건은 0 으로 그리지
//   않는다(절대 규칙 5).
// - 위험도 색은 확정의 위험도에만 쓴다. 판정은 강조색(확정) · 같은 색 빗금(검토 필요) · 회색 두 단계로 가르고 범례를 늘 둔다.
// - 발견된 취약점만 원형이다(가운데 전체 수, 위험도별로 나눔 — 사용자 11/30). 나머지 양은 막대 길이로. 막대 · 줄은 누르면 그
//   점검으로 간다.

import { type ReactNode, useEffect, useRef, useState } from "react";

import { ApiError } from "@/lib/diagnosis/api";
import { endedURLRun, type URLRunSummary } from "@/lib/diagnosis/diagnosis-runs";
import { readURLStatus, type URLDiagnosisJob } from "@/lib/diagnosis/diagnosis-url";
import { type DiagnosticOutcome, diagnosticOutcome } from "@/lib/diagnosis/diagnostic-results";
import { type E2Flow, getE2Flow } from "@/lib/diagnosis/e2flow";
import type { RemediationData, RemediationEntry } from "@/lib/diagnosis/remediation";
import { entrySeverity } from "@/lib/diagnosis/severity";

import { SEVL, type SevKey } from "../../data/findings";
import { cx } from "../../lib/cx";
import { fetchRemediation } from "../../live/api";
import { pickFinding } from "../../live/findingPick";
import { useHiddenRunIDs } from "../../live/hiddenRuns";
import { dateTimeOf, sevKey } from "../../live/map";
import {
  fetchProductVerdicts,
  type OracleValue,
  type ProductVerdictList,
  type ProductVerdictShown,
} from "../../live/productVerdicts";
import { type FollowupPage, followupState, readFollowup } from "../../live/remediationFollowup";
import { selectUrlRun } from "../../live/urlDiagnosis";
import { urlHost, urlStateText } from "../../live/urlMap";
import { useUrlRuns } from "../../live/urlRunList";
import { usePoll } from "../../live/usePoll";
import { useShell, type View } from "../../shell";
import s from "../../workbench.module.css";
import { RunListStatus } from "./runRows";
import { entryEp } from "./UrlLiveLive";
import { UrlHead } from "./urlParts";

/** 추이 차트에 그리는 끝난 점검 수(오래된 것부터 왼쪽) */
const TREND_RUNS = 14;
/** 대상별 · 점검별 전송 줄 수 */
const LIST_ROWS = 6;
/** 전체 취약점 목록에 처음 보이는 줄 수. 나머지는 [더 보기]로 이만큼씩 */
const VULN_ROWS = 10;
/** 끝난 점검 읽기가 일부 실패했을 때 실패한 점검만 다시 읽는 간격(ms)과 횟수 상한(#978 이동찬 리뷰: 일시 오류가 남지 않게) */
const ENDED_RETRY_MS = 15_000;
const ENDED_RETRIES = 4;
/** 점검마다 읽는 요청을 한 번에 보내는 점검 수(#978 이경준 리뷰 P3: 최근 25건을 한꺼번에 보내지 않는다) */
const READ_CONCURRENCY = 5;
/** 큰 막대 안에 수를 적는 최소 비율(더 좁으면 범례가 수를 맡는다) */
const INLINE_LABEL_SHARE = 0.12;
/** 추이 차트 세로 눈금 최대 칸 수 */
const Y_TICKS = 4;
/** 추이 차트 대상 묶음마다 더하는 폭(막대 한 칸 = 1) */
const GROUP_PAD = 0.5;
/** 목록 카드의 줄이 이 수 이하면 옆 카드 높이로 늘이지 않는다(한두 줄짜리 카드가 속이 빈 큰 상자가 되지 않게) */
const SHORT_LIST = 2;

type SevF = SevKey | "none";
const SEV_RANK: readonly SevF[] = ["crit", "hi", "mid", "lo", "info", "none"];
/**
 * 대시보드(원형 · 조치 현황 · 전체 취약점 표)에 두는 취약점 줄인지. 위험도 미평가는 뺀다(사용자 12/01 — 대부분 결론 없는
 * 검토 필요 · 판단 불가). 단 확정은 미평가여도 둔다: 확정은 모델 후보가 아니라 프로그램 판정이고, E③ 확정 단계 판정에는
 * 위험도가 아예 없어 늘 미평가다 — 빼면 확정 수(now4.c · 추이)에는 세고 목록에는 없어 수가 어긋난다(12/02 실제 회차:
 * VAmPI 책 · crAPI 정비 보고서 확정이 목록에서 안 보였다). 미평가 빼기는 결론 없는 줄(검토 필요 · 판단 불가)에만 건다.
 * 확정 단계 판정의 의심 · 판단 불가도 결론이 없어 12/01처럼 뺀다(최민준 12/02 확인 — 다시 보일 것은 E③ 확정뿐). 그 줄은
 * 보고서의 '제품 확정 단계 판정' 칸과 판정 상세에 그대로 있고, 뺀 수는 unratedNoteText 가 그 위치와 함께 알린다.
 */
export const isDashVuln = (v: Pick<Vuln, "sev" | "verdict">) => v.sev !== "none" || v.verdict === "c";
const sevOf = (e: RemediationEntry): SevF => sevKey(entrySeverity(e) ?? "") ?? "none";
const sevText = (k: SevF) => (k === "none" ? "위험도 미평가" : SEVL[k]);

/** 전송 통제 수(허용은 응답까지 받은 것만 — 결과 불명 · 송신 실패와 겹쳐 세지 않게, #917 리뷰) */
type E2Sum = { allowed: number; denied: number; unsupported: number; unsure: number };
/**
 * 전송 기록 읽기: 수 · none(저널 없음 — E②를 잡기 전이거나 잡지 않고 끝남, 진단 요청 없음) · invalid(검증 실패) · absent(기록이
 * 없음 — 그 경로가 없거나 아직 없음) · failed(조회 실패)
 */
export type E2Read = E2Sum | "none" | "invalid" | "absent" | "failed";
const isE2Sum = (x: E2Read): x is E2Sum => typeof x === "object";

/**
 * 출처 하나를 읽은 결과. '이 서버에 그 경로가 없음 · 아직 없음'(absent)과 '조회 실패'(failed)를 가른다 — 실패를 0건 · 없음으로
 * 보이지 않으려는 것이다(절대 규칙 5, #978 이동찬 · 이경준 리뷰).
 */
export type SourceRead<T> = { state: "ok"; value: T } | { state: "absent" } | { state: "failed" };
/**
 * '그 경로가 없음'으로 읽는 HTTP 상태: 그 경로가 없는 서버(404)뿐이다. 이 서버는 읽기 실패(DB · 봉인 확인 · 승인 기록 읽기)를
 * 503 으로 답하므로 503 · 409 등은 조회 실패다(#978 머지 뒤 이경준 리뷰 P2: isUnsupported 로 읽으면 실패가 0건으로 보임).
 */
export const ABSENT_STATUSES: readonly number[] = [404];
/** absent 에 든 HTTP 상태는 absent, 그 밖의 오류는 failed. 중단은 그대로 올린다 */
export async function sourceOf<T>(p: Promise<T>, absent: readonly number[] = ABSENT_STATUSES): Promise<SourceRead<T>> {
  try {
    return { state: "ok", value: await p };
  } catch (error) {
    if (error instanceof DOMException && error.name === "AbortError") throw error;
    return error instanceof ApiError && absent.includes(error.status) ? { state: "absent" } : { state: "failed" };
  }
}
/** 한 번에 limit 개씩만 돌린다(결과 순서는 입력 순서) */
export async function mapLimit<T, R>(items: readonly T[], limit: number, fn: (item: T) => Promise<R>): Promise<R[]> {
  const out = new Array<R>(items.length);
  let next = 0;
  const worker = async () => {
    while (next < items.length) {
      const at = next;
      next += 1;
      out[at] = await fn(items[at] as T);
    }
  };
  await Promise.all(Array.from({ length: Math.max(1, Math.min(limit, items.length)) }, worker));
  return out;
}

/**
 * 취약점 하나(전체 취약점 목록 줄). verdict = 판정 네 갈래, sev = 위험도(검토 필요는 Worker 추정 등급, 없으면 none),
 * entry = 보고서 항목 ID(제품 판정 줄은 null — 보고서 취약점 목록에 없다), where = 관련 경로 · 제품 판정이면 자원 참조
 */
export type Vuln = {
  key: string;
  title: string;
  sev: SevF;
  verdict: VKey;
  entry: string | null;
  /** 저장된 조치가 있어 이행점검 대상인지(서버 이행점검 항목 = 조치 산출물이 있는 보고서 항목) */
  fix: boolean;
  at: string;
  where: { m: string | null; p: string; more: number } | null;
};
/** 보고서 판정 → 판정 세 갈래(정상은 목록에 넣지 않는다) */
const OUTCOME_V: Readonly<Record<Exclude<DiagnosticOutcome, "negative">, VKey>> = {
  confirmed: "c",
  review: "r",
  unknown: "u",
  not_executed: "u",
};
/**
 * 확정 단계 판정 → 판정 세 갈래. '정책상 허용'(소유자 정책이 다른 계정 접근을 허용 — 취약점이 아님)은 대시보드에 넣지 않는다
 * (사용자 11/30)
 */
const PV_V: Readonly<Record<Exclude<OracleValue, "allowed">, VKey>> = {
  confirmed: "c",
  suspected: "r",
  undecidable: "u",
};
const isShownPv = (
  r: ProductVerdictShown,
): r is ProductVerdictShown & { oracleValue: Exclude<OracleValue, "allowed"> } => r.oracleValue !== "allowed";

/** 끝난 점검 하나의 판정 집계 */
export type EndedStat = {
  confirmed: number;
  /** AI 가 낸 검토 필요 후보 */
  aiReview: number;
  /** 확정 단계가 낸 '의심' */
  suspected: number;
  undecided: number;
  /** 확정의 위험도(확정 단계 확정은 위험도가 없어 none) */
  sev: Record<SevF, number>;
  /** 이 점검의 취약점 줄 전부(정상 · 정책상 허용 빼고) */
  items: Vuln[];
  /** 이 점검의 task(줄을 누르면 그 보고서의 그 취약점을 연다). 시험 등에서 없을 수 있다 */
  task?: string;
  e2: E2Read;
  /** 제품 판정 읽기: failed 면 위 수에 제품 판정이 빠져 있다(부분 결과) */
  pv: "ok" | "absent" | "failed";
};
/**
 * 끝난 점검 하나: 주소(상태를 읽어 앎, hostFailed = 상태 조회 실패) + 결과(none = 결과 없이 끝남, error = 못 읽음)
 */
export type EndedRun = { host: string | null; hostFailed: boolean; stat: EndedStat | "none" | "error" };
/** 일시 실패일 수 있어 다시 읽을 점검인지: 상태 · 결과 · 제품 판정 · 전송 기록 중 하나라도 조회에 실패함 */
export function needsRetry(run: EndedRun): boolean {
  if (run.hostFailed || run.stat === "error") return true;
  return isStat(run.stat) && (run.stat.pv === "failed" || run.stat.e2 === "failed");
}
const isStat = (x: EndedRun["stat"] | undefined): x is EndedStat => !!x && typeof x === "object";
/** 끝까지 못 간 점검: 진단 실패(failed) · 운영자 중지(cancelled). 정상으로 끝났으면 null */
export type Cut = "failed" | "stopped";
export function cutOf(state: URLRunSummary["state"]): Cut | null {
  if (state === "failed") return "failed";
  return state === "cancelled" ? "stopped" : null;
}
const CUT_TEXT: Readonly<Record<Cut, string>> = { failed: "진단 실패", stopped: "중지" };
/**
 * '대상별' 줄에 판정이 없을 때 글. 모든 점검이 끝까지 못 갔으면(진단 실패 · 중지) 마지막 점검의 까닭, 아니면 결과 없음.
 * 괄호 덧말('0으로 세지 않음')은 붙이지 않는다 — 0 대신 이 글이 보이는 것으로 충분하다(사용자 11/27)
 */
export function targetNoneText(cuts: readonly (Cut | null)[], lastCut: Cut | null): string {
  if (cuts.length && cuts.every((c) => c !== null))
    return `${lastCut === "stopped" ? "중지돼" : "진단 실패로"} 판정 없음`;
  return "결과 있는 점검 없음";
}
const CUT_MARK: Readonly<Record<Cut, string>> = { failed: "✕", stopped: "■" };
/**
 * 판정에 쓸 결과. 끝까지 못 간 점검(진단 실패 · 중지)인데 결과가 0건이면 '취약점 0'이 아니라 판정이 없는 것이라 결과로
 * 치지 않는다(절대 규칙 5, 사용자 11/26: 진단 실패 두 건이 0 으로만 보여 아무것도 없는 것 같음 — 3초 만에 중지한 점검의
 * 0건도 같다). 끝까지 못 갔어도 남은 결과가 있으면 그 결과(일부)는 쓴다.
 */
export function usableStat(row: Pick<URLRunSummary, "state">, run: EndedRun | undefined): EndedStat | null {
  if (!isStat(run?.stat)) return null;
  const st = run.stat;
  const total = st.confirmed + st.aiReview + st.suspected + st.undecided;
  return cutOf(row.state) && total === 0 ? null : st;
}

export function e2ReadOf(read: SourceRead<E2Flow>): E2Read {
  if (read.state !== "ok") return read.state;
  const flow = read.value;
  if (flow.journal === "none") return "none";
  if (flow.journal !== "verified") return "invalid";
  const c = flow.counts;
  const blocked = c.denied + c.unsupported;
  const unsure = c.unknown + c.transient;
  return { allowed: Math.max(0, c.attempts - blocked - unsure), denied: c.denied, unsupported: c.unsupported, unsure };
}

async function readEnded(task: string, signal: AbortSignal): Promise<EndedStat> {
  const [rem, pv, flow] = await Promise.all([
    fetchRemediation(task),
    sourceOf(fetchProductVerdicts(task, signal)),
    sourceOf(getE2Flow(task, undefined, signal)),
  ]);
  return { ...endedStatOf(rem, pv, flow), task };
}

/**
 * 끝난 점검 하나의 집계. 제품 판정 경로가 없는 서버(absent)면 제품 판정 없이 센다. 조회에 실패(failed)했으면 제품 판정이 빠진
 * 부분 결과라는 것을 pv 에 남긴다 — 가짜 0건을 확정 수치로 보이지 않는다(#978 이동찬 P2).
 */
export function endedStatOf(
  rem: Pick<RemediationData, "entries">,
  pv: SourceRead<Pick<ProductVerdictList, "items">>,
  flow: SourceRead<E2Flow>,
): EndedStat {
  const found = rem.entries.filter((e) => diagnosticOutcome(e) !== "negative");
  const by = (o: string) => found.filter((e) => diagnosticOutcome(e) === o).length;
  const pvRows =
    pv.state === "ok" ? pv.value.items.filter((r): r is ProductVerdictShown => r.recordStatus === "verified") : [];
  const pvBy = (v: string) => pvRows.filter((r) => r.oracleValue === v).length;
  const sev = Object.fromEntries(SEV_RANK.map((k) => [k, 0])) as Record<SevF, number>;
  const confirmedEntries = found.filter((e) => diagnosticOutcome(e) === "confirmed");
  for (const e of confirmedEntries) sev[sevOf(e)] += 1;
  sev.none += pvBy("confirmed");
  const items: Vuln[] = [
    ...found.map((e) => ({
      key: e.entry_id,
      title: e.title,
      sev: sevOf(e),
      verdict: OUTCOME_V[diagnosticOutcome(e) as Exclude<DiagnosticOutcome, "negative">],
      entry: e.entry_id,
      fix: !!e.record,
      at: e.observed_at,
      where: entryEp(e),
    })),
    ...pvRows.filter(isShownPv).map((r) => ({
      key: r.verdictId,
      title: `${r.resourceType} · 교차 계정 조회`,
      sev: "none" as const,
      verdict: PV_V[r.oracleValue],
      entry: null,
      fix: false,
      at: r.observedAt,
      where: { m: null, p: r.resourceRef, more: 0 },
    })),
  ];
  return {
    confirmed: confirmedEntries.length + pvBy("confirmed"),
    aiReview: by("review"),
    suspected: pvBy("suspected"),
    undecided: by("unknown") + by("not_executed") + pvBy("undecidable"),
    sev,
    items,
    e2: e2ReadOf(flow),
    pv: pv.state,
  };
}

async function readEndedRun(row: URLRunSummary, owner: string | null, signal: AbortSignal): Promise<EndedRun> {
  const status: SourceRead<URLDiagnosisJob> = owner
    ? await sourceOf(readURLStatus(row.id, owner, signal))
    : { state: "absent" };
  const job = status.state === "ok" ? status.value : null;
  const host = job ? urlHost(job.input.target_url) : null;
  const hostFailed = status.state === "failed";
  const task = row.task_id ?? job?.task_id ?? null;
  if (!row.report_available || !task) return { host, hostFailed, stat: "none" };
  try {
    return { host, hostFailed, stat: await readEnded(task, signal) };
  } catch (error) {
    if (error instanceof DOMException && error.name === "AbortError") throw error;
    return { host, hostFailed, stat: "error" };
  }
}

/**
 * 끝난 점검들을 읽는다. 한 번에 READ_CONCURRENCY 건씩만 보내고, 조회에 실패한 출처가 있는 점검은 ENDED_RETRY_MS 뒤에 그
 * 점검만 다시 읽는다(최대 ENDED_RETRIES 번). 다 읽은 점검은 목록 revision 이 바뀔 때까지 다시 읽지 않는다.
 */
function useEndedRuns(rows: readonly URLRunSummary[], owner: string | null, enabled: boolean) {
  const key = `${rows.map((r) => `${r.id}:${r.revision}`).join(",")}|${owner ?? ""}`;
  const cache = useRef<{ key: string; runs: Map<string, EndedRun>; tries: number }>({ key, runs: new Map(), tries: 0 });
  if (cache.current.key !== key) cache.current = { key, runs: new Map(), tries: 0 };
  const [retry, setRetry] = useState(false);
  const poll = usePoll(
    async (signal) => {
      const held = cache.current;
      const out = new Map<string, EndedRun>();
      await mapLimit(rows, READ_CONCURRENCY, async (r) => {
        const kept = held.runs.get(r.id);
        out.set(r.id, kept && !needsRetry(kept) ? kept : await readEndedRun(r, owner, signal));
      });
      if (cache.current === held) held.runs = out;
      return out;
    },
    [key],
    { enabled: enabled && rows.length > 0, intervalMs: retry ? ENDED_RETRY_MS : 0 },
  );
  const failed = poll.data ? [...poll.data.values()].some(needsRetry) : false;
  // biome-ignore lint/correctness/useExhaustiveDependencies: 읽기가 끝날 때마다(fetchedAt) 다시 읽을지 정한다
  useEffect(() => {
    if (poll.fetchedAt === null) return;
    const held = cache.current;
    held.tries = failed ? held.tries + 1 : 0;
    setRetry(failed && held.tries <= ENDED_RETRIES);
  }, [poll.fetchedAt]);
  return poll;
}

/** 'MM/DD'(서버 시각이 없으면 null) */
const monthDay = (iso: string | undefined | null) =>
  iso ? dateTimeOf(iso).slice(5, 10).replace("-", "/") || null : null;
/** 끝난 순서 열쇠: 마감 시각 → 시작 시각 → ID(시각이 없으면 가장 오래된 쪽) */
const endKey = (r: URLRunSummary) => `${r.finished_at ?? r.started_at ?? "0"}|${r.id}`;
const newestFirst = (a: URLRunSummary, b: URLRunSummary) => (endKey(a) < endKey(b) ? 1 : -1);

/** 이 점검으로 가기: 진행 중이면 점검 진행(범위 고르기 대기면 범위 확인), 끝났으면 보고서(결과 없으면 점검 진행) */
function useOpenRun() {
  const { goTo } = useShell();
  return (row: URLRunSummary, to: View) =>
    void selectUrlRun(row).then((ok) => {
      if (ok) goTo(to);
    });
}

// ── 조치 현황 한 줄(사용자 11/30, OFFen 대시보드 참고): 전체 발견 · 조치 완료 · 수정 미확인 + 지난 점검 대비 ──
/**
 * 수는 '전체 취약점' 표 줄 기준: 조치 완료 = 이행점검 수정 확인(담당자 판정), 수정 미확인 = 나머지(마지막 점검에서 다시 보인 것 ·
 * 미점검 · 확인 불가 — 닫혔다고 볼 근거가 없음), 전체 발견 = 둘의 합. 지난 점검 대비 = 대상마다 그 앞 점검(결과가 있는 바로 앞
 * 점검, 없으면 0)의 취약점 수와 견준 합 — 그 앞 점검엔 '조치 완료'가 없으므로 전체 발견 · 수정 미확인만 견준다.
 * 이행점검을 읽는 중이거나 못 읽은 대상이 있으면 조치 완료 · 수정 미확인은 확정하지 않는다(절대 규칙 5)
 */
/**
 * 대시보드 수에서 뺀 위험도 미평가 안내(#1040 이경준 리뷰 P3): 조치 현황 · 원형 · 전체 취약점 표가 미평가를 뺀 수라는 것을 말한다.
 * 미평가는 대부분 결론 없는 검토 필요 · 판단 불가라, 뺀 수를 말하지 않으면 남은 일이 실제보다 적게 읽힌다(부분 결과를 온전한
 * 수로 보이지 않게 — 전송 통제 카드 e2CardSubOf 와 같은 까닭). 뺀 줄이 없으면 null.
 */
export function unratedNoteText(items: readonly Vuln[]): string | null {
  const out = items.filter((v) => !isDashVuln(v));
  if (!out.length) return null;
  // 뺀 줄이 실제로 있는 곳: 모델 후보(보고서 항목)는 보고서 취약점 목록, 확정 단계 판정(의심 · 판단 불가 — 항목 ID 가 없다)은
  // 그 목록에 없고 보고서의 '제품 확정 단계 판정' 칸(내려받은 보고서는 3장 '제품 E③ 확정 단계')에 있다
  const program = out.filter((v) => v.entry === null).length;
  const listed = out.length - program;
  const where = [
    listed ? `${program ? `${listed}건은 ` : ""}보고서 취약점 목록` : null,
    program ? `${listed ? `${program}건은 ` : ""}보고서의 '제품 확정 단계 판정' 칸` : null,
  ]
    .filter(Boolean)
    .join(", ");
  return `마지막 점검의 위험도 미평가 ${out.length}건(검토 필요 · 판단 불가)은 조치 현황 · 원형 · 전체 취약점 표 수에서 뺐어요. ${where}에서 볼 수 있어요.`;
}

export type FixTally = { total: number; fixed: number | null; open: number | null; prevTotal: number; unread: number };
export function fixTallyOf(
  rows: readonly VulnRow[],
  groups: readonly TargetGroup[],
  runOf: (r: URLRunSummary) => EndedRun | undefined,
): FixTally {
  const unread = rows.filter((x) => x.fu === "loading" || x.fu === "failed").length;
  const fixed = rows.filter((x) => x.fu === "fixed").length;
  let prevTotal = 0;
  for (const g of groups) {
    if (!g.latest) continue;
    for (const r of g.rows.slice(g.rows.indexOf(g.latest) + 1)) {
      const st = usableStat(r, runOf(r));
      if (st) {
        prevTotal += st.items.filter(isDashVuln).length;
        break;
      }
    }
  }
  return {
    total: rows.length,
    fixed: unread ? null : fixed,
    open: unread ? null : rows.length - fixed,
    prevTotal,
    unread,
  };
}

/** 지난 점검 대비 글: ▲ 늘어남 · ▼ 줄어듦 · − 그대로. bad = 늘어나면 나쁜 수(빨강) */
function Delta({ d, bad }: { d: number; bad: boolean }) {
  let mark = "−";
  let tone: string | null = null;
  if (d !== 0) {
    mark = d > 0 ? "▲" : "▼";
    tone = d > 0 === bad ? "ov-dbad" : "ov-dgood";
  }
  return (
    <span className={cx(s["ov-kd"], tone && s[tone])}>
      <span aria-hidden="true">{mark}</span>
      {` ${Math.abs(d)} 지난 점검 대비`}
    </span>
  );
}

function KpiTile({ k, n, sub, alert }: { k: string; n: number | null; sub: ReactNode; alert?: boolean }) {
  return (
    <div className={s["ov-kpi"]}>
      <span className={s["ov-tk"]}>{k}</span>
      <span className={cx(s["ov-kv"], alert && !!n && s["ov-kalert"])}>{n ?? "—"}</span>
      <span className={s["ov-ts"]}>{sub}</span>
    </div>
  );
}

/** 카드: 제목 · 기준 글 · 오른쪽(범례 · 전체 보기) + 본문 */
function Card({
  id,
  title,
  sub,
  side,
  wide,
  fit,
  children,
}: {
  id: string;
  title: string;
  sub?: string;
  side?: ReactNode;
  wide: "w5" | "w7" | "w12";
  /** 옆 카드 높이에 맞춰 늘이지 않고 내용만큼만(한두 줄짜리 목록 카드가 속이 빈 큰 상자가 되지 않게, SHORT_LIST) */
  fit?: boolean;
  children: ReactNode;
}) {
  return (
    <section className={cx(s["ov-card"], s[`ov-${wide}`], fit && s["ov-fit"])} aria-labelledby={id}>
      <div className={s["ov-ch"]}>
        <div>
          <h2 id={id}>{title}</h2>
          {sub ? <p>{sub}</p> : null}
        </div>
        {side}
      </div>
      {children}
    </section>
  );
}

// ── 판정 세 갈래: 확정(강조색) · 검토 필요(같은 색 빗금) · 판단 불가(회색) ──
type VKey = "c" | "r" | "u";
const VERDICTS: readonly [VKey, string][] = [
  ["c", "확정"],
  ["r", "검토 필요"],
  ["u", "판단 불가"],
];
const vOf = (x: EndedStat): Record<VKey, number> => ({
  c: x.confirmed,
  r: x.aiReview + x.suspected,
  u: x.undecided,
});
const vTotal = (v: Record<VKey, number>) => v.c + v.r + v.u;
const vText = (v: Record<VKey, number>) => VERDICTS.map(([k, l]) => `${l} ${v[k]}`).join(" · ");

function VerdictLegend({ v, fail, stop }: { v?: Record<VKey, number>; fail?: boolean; stop?: boolean }) {
  return (
    <ul className={s["ov-legend"]}>
      {VERDICTS.map(([k, l]) => (
        <li key={k}>
          <span className={cx(s["ov-sw"], s[`ov-v${k}`])} aria-hidden="true" />
          {l}
          {v ? <b>{v[k]}</b> : null}
        </li>
      ))}
      {fail ? (
        <li>
          <span className={s["ov-fk"]} aria-hidden="true">
            ✕
          </span>
          진단 실패
        </li>
      ) : null}
      {stop ? (
        <li>
          <span className={s["ov-sk"]} aria-hidden="true">
            ■
          </span>
          중지
        </li>
      ) : null}
    </ul>
  );
}

/** 세로 눈금: 깔끔한 수(1 · 2 · 5 × 10ⁿ)로 Y_TICKS 칸 이하 */
function niceScale(max: number): { top: number; ticks: number[] } {
  if (max <= 0) return { top: 1, ticks: [0, 1] };
  const raw = max / Y_TICKS;
  const p = 10 ** Math.floor(Math.log10(raw));
  const step = Math.max(1, [1, 2, 5, 10].map((m) => m * p).find((x) => x >= raw) ?? 10 * p);
  const top = Math.ceil(max / step) * step;
  return { top, ticks: Array.from({ length: top / step + 1 }, (_, i) => i * step) };
}

export type TrendCol = { row: URLRunSummary; run: EndedRun | undefined };
/** 추이 차트의 대상 묶음: 같은 대상의 점검을 시간 순으로(왼쪽이 오래된 것) */
export type TrendGroup = { key: string; host: string; cols: TrendCol[] };

/** 점검의 대상 열쇠 · 이름: 주소를 읽었으면 주소, 못 읽었으면 그 점검 하나가 한 묶음 */
const targetKey = (row: URLRunSummary, run: EndedRun | undefined) => run?.host ?? `run:${row.id}`;
const targetName = (row: URLRunSummary, run: EndedRun | undefined) => run?.host ?? (row.display_name?.trim() || row.id);

/**
 * 시간 순 점검 줄을 대상별로 묶는다. 대상이 섞인 한 줄 시간 축은 막대 높낮이가 '추이'가 아니라 대상 차이로 읽혀서
 * (사용자 11/26 점검) 같은 대상끼리 붙인다. 묶음 순서는 마지막 점검이 오래된 대상부터 — 가장 최근에 점검한 대상이 오른쪽 끝.
 */
export function groupTrend(cols: readonly TrendCol[]): TrendGroup[] {
  const by = new Map<string, TrendGroup & { last: number }>();
  cols.forEach((col, i) => {
    const key = targetKey(col.row, col.run);
    const g = by.get(key) ?? { key, host: targetName(col.row, col.run), cols: [], last: i };
    g.cols.push(col);
    g.last = i;
    by.set(key, g);
  });
  return [...by.values()].sort((x, y) => x.last - y.last).map(({ key, host, cols: c }) => ({ key, host, cols: c }));
}

/**
 * 묶음 이름(주소)을 줄바꿈 자리로 나눈다: 점 뒤 · 콜론 앞. 좁은 묶음에서 낱말 중간('blog.exampl / e')이 아니라 여기서 꺾인다.
 * at = 그 조각의 시작 글자 자리(같은 조각이 되풀이돼도 겹치지 않는 열쇠)
 */
export function hostParts(host: string): { at: number; part: string }[] {
  const out: { at: number; part: string }[] = [];
  let at = 0;
  for (const part of host.split(/(?<=\.)|(?=:)/)) {
    out.push({ at, part });
    at += part.length;
  }
  return out;
}

/** 'MM/DD HH:MM'(말풍선 — 같은 날 두 번 점검한 막대를 가른다) */
const monthDayTime = (iso: string | undefined | null) =>
  iso ? dateTimeOf(iso).slice(5, 16).replace("-", "/") || null : null;

/**
 * 대상별 판정 추이: 끝난 점검 하나 = 세로 막대 하나(쌓은 막대), 같은 대상끼리 묶어 시간 순. 결과 없음 · 못 읽음은 0 이
 * 아니라 점선 표시. 끝까지 못 간 점검은 표식(진단 실패 빨간 ✕ · 중지 회색 ■) — 결과가 0건이면 점선 칸, 남은 결과가 있으면
 * 막대 위에(사용자 11/26)
 */
export function TrendChart({ groups, onOpen }: { groups: TrendGroup[]; onOpen: (row: URLRunSummary) => void }) {
  const all = groups.flatMap((g) => g.cols);
  const totals = all.map(({ row, run }) => {
    const st = usableStat(row, run);
    return st ? vTotal(vOf(st)) : 0;
  });
  const peak = Math.max(0, ...totals);
  const { top, ticks } = niceScale(peak);
  const pct = (n: number) => `${(n / top) * 100}%`;
  /** 묶음마다 첫 막대의 전체 순번(말풍선을 오른쪽 절반에서는 왼쪽으로 띄운다) */
  const starts = groups.map((_, gi) => groups.slice(0, gi).reduce((n, g) => n + g.cols.length, 0));
  return (
    // 그릴 막대가 하나도 없으면(전부 판정 없음) 빈 그림 칸을 크게 두지 않는다
    <div className={cx(s["ov-chart"], peak === 0 && s.flat)}>
      <div className={s["ov-yaxis"]} aria-hidden="true">
        {ticks.map((t) => (
          <span key={t} style={{ bottom: pct(t) }}>
            {t}
          </span>
        ))}
      </div>
      <div className={s["ov-plot"]}>
        {ticks.map((t) => (
          <span key={t} className={s["ov-gl"]} style={{ bottom: pct(t) }} aria-hidden="true" />
        ))}
        <ol
          className={s["ov-grps"]}
          // 묶음 폭 = 점검 수 + 반 칸(점검 하나뿐인 대상도 이름이 들어갈 자리를 남긴다)
          style={{ gridTemplateColumns: groups.map((g) => `${g.cols.length + GROUP_PAD}fr`).join(" ") }}
        >
          {groups.map((g, gi) => (
            <li key={g.key} className={s["ov-grp"]} aria-label={`${g.host} · 점검 ${g.cols.length}회`}>
              <ol className={s["ov-cols"]} style={{ gridTemplateColumns: `repeat(${g.cols.length}, minmax(0, 1fr))` }}>
                {g.cols.map(({ row, run }, ci) => {
                  const i = starts[gi] + ci;
                  const at = row.finished_at ?? row.started_at;
                  const date = monthDay(at);
                  const st = usableStat(row, run);
                  const v = st ? vOf(st) : null;
                  const cut = cutOf(row.state);
                  let state = "읽는 중";
                  if (run && cut) state = `${CUT_TEXT[cut]} · 판정 없음`;
                  else if (run?.stat === "none") state = "결과 없음";
                  else if (run?.stat === "error") state = "결과 못 읽음";
                  const partial = v && cut ? `${CUT_TEXT[cut]} · 일부 결과 · ` : "";
                  const label = `${date ?? "날짜 없음"} ${g.host} — ${v ? `${partial}${vText(v)}` : state}`;
                  return (
                    <li key={row.id}>
                      <button type="button" className={s["ov-col"]} aria-label={label} onClick={() => onOpen(row)}>
                        {v && vTotal(v) > 0
                          ? VERDICTS.filter(([k]) => v[k] > 0).map(([k]) => (
                              <span key={k} className={cx(s["ov-seg"], s[`ov-v${k}`])} style={{ height: pct(v[k]) }} />
                            ))
                          : null}
                        {v && vTotal(v) === 0 ? <span className={s["ov-zero"]}>0</span> : null}
                        {v && cut ? <span className={cx(s["ov-cutmark"], s[cut])}>{CUT_MARK[cut]}</span> : null}
                        {!v && run && cut ? <span className={cx(s["ov-cutstub"], s[cut])}>{CUT_MARK[cut]}</span> : null}
                        {v || (run && cut) ? null : <span className={s["ov-nil"]} />}
                        <span className={cx(s["ov-tip"], i >= all.length / 2 && s.left)} aria-hidden="true">
                          <b>{g.host}</b>
                          <span>
                            {[monthDayTime(at), run?.stat === undefined ? null : urlStateText(row.state)]
                              .filter(Boolean)
                              .join(" · ")}
                          </span>
                          {v && cut ? (
                            <span className={cut === "failed" ? s["ov-tipbad"] : undefined}>
                              {`${CUT_TEXT[cut]} · 남은 결과만`}
                            </span>
                          ) : null}
                          {v ? (
                            VERDICTS.map(([k, l]) => (
                              <span key={k} className={s["ov-tipr"]}>
                                <span className={cx(s["ov-key"], s[`ov-v${k}`])} />
                                <b>{v[k]}</b> {l}
                              </span>
                            ))
                          ) : (
                            <span className={cut === "failed" ? s["ov-tipbad"] : undefined}>{state}</span>
                          )}
                        </span>
                      </button>
                      <span className={s["ov-x"]} aria-hidden="true">
                        {date ?? "—"}
                      </span>
                    </li>
                  );
                })}
              </ol>
              <span className={s["ov-gx"]} title={g.host} aria-hidden="true">
                {hostParts(g.host).map(({ at, part }) => (
                  <span key={at}>{part}</span>
                ))}
              </span>
            </li>
          ))}
        </ol>
      </div>
    </div>
  );
}

/** 큰 나눔 막대(28px): 한 전체를 갈래별 덩어리로. 넓은 덩어리만 안에 수를 적고 범례가 이름 · 수를 맡는다 */
function SplitBar({
  parts,
  label,
}: {
  parts: { cls: string; n: number; name: string; ink?: "dark" }[];
  label: string;
}) {
  const total = parts.reduce((n, p) => n + p.n, 0);
  return (
    <div className={s["ov-split"]} role="img" aria-label={label}>
      {total ? (
        parts
          .filter((p) => p.n > 0)
          .map((p) => (
            <span
              key={p.cls}
              className={cx(s["ov-blk"], s[p.cls], p.ink === "dark" && s.dk)}
              style={{ flexGrow: p.n }}
              title={`${p.name} ${p.n}`}
            >
              {p.n / total >= INLINE_LABEL_SHARE ? p.n : null}
            </span>
          ))
      ) : (
        <span className={s["ov-blank"]}>0</span>
      )}
    </div>
  );
}

/**
 * 얇은 나눔 막대(8px, 글 없음): 표 · 목록 줄 안에서 옆 수와 함께. max 를 주면 그 목록의 가장 큰 합을 꽉 찬 길이로 삼아
 * 줄끼리 크기를 견줄 수 있다(같은 눈금) — 안 주면 줄마다 꽉 찬 길이(구성만).
 */
export function ThinBar({ parts, max }: { parts: { cls: string; n: number }[]; max?: number }) {
  const total = parts.reduce((n, p) => n + p.n, 0);
  const share = max && max > 0 ? Math.min(1, total / max) : 1;
  return (
    <span className={s["ov-thin"]} aria-hidden="true">
      {total ? (
        <span className={s["ov-fill"]} style={{ width: `${share * 100}%` }}>
          {parts
            .filter((p) => p.n > 0)
            .map((p) => (
              <span key={p.cls} className={s[p.cls]} style={{ flexGrow: p.n }} />
            ))}
        </span>
      ) : null}
    </span>
  );
}

function SevTag({ k }: { k: SevF }) {
  return <span className={cx(s.sev, k === "none" ? s["sev-none"] : s[k])}>{sevText(k)}</span>;
}

// ── 발견된 취약점 원형(사용자 11/30, OFFen 대시보드 참고): 가운데 전체 수, 위험도별로 나눈다(판정은 전체 취약점 표 칩) ──
/** 원형 그림 한 변(viewBox 단위)과 고리 두께 */
const DONUT_SIZE = 132;
const DONUT_STROKE = 18;
/** 조각 사이 틈(둘레 단위). 카드 바탕이 비쳐 이웃 조각을 가른다 */
const DONUT_GAP = 2;
/** 아주 작은 조각도 보이게 하는 최소 길이(둘레 단위) */
const DONUT_MIN = 1.5;
const SEV_PAINT: Readonly<Record<SevF, string>> = {
  crit: "var(--ring-crit)",
  hi: "var(--ring-hi)",
  mid: "var(--ring-mid)",
  lo: "var(--ring-lo)",
  info: "var(--ring-gray)",
  none: "var(--ring-gray-2)",
};
/** 위험도별 범례에 0 이어도 늘 보이는 등급(정보성 · 미평가는 있을 때만) */
const MAIN_SEVS: ReadonlySet<SevF> = new Set<SevF>(["crit", "hi", "mid", "lo"]);
/** 원형 조각 하나: key = 위험도, paint = 고리 색(위험도 딱지 점과 같은 색) */
export type DonutPart = { key: SevF; name: string; n: number; paint: string };
/**
 * 위험도별 조각: 대시보드에 두는 취약점 줄(isDashVuln)의 위험도(검토 필요는 추정 등급). 결론 없는 미평가 줄은 빼고(사용자
 * 12/01), 미평가인 확정(E③ 확정 단계 판정 등)만 '위험도 미평가' 조각으로 센다 — 있을 때만
 */
export function sevParts(items: readonly Vuln[]): DonutPart[] {
  const kept = items.filter(isDashVuln);
  const n = (k: SevF) => kept.filter((it) => it.sev === k).length;
  return SEV_RANK.filter((k) => MAIN_SEVS.has(k) || n(k) > 0).map((k) => ({
    key: k,
    name: sevText(k),
    n: n(k),
    paint: SEV_PAINT[k],
  }));
}

/** 원형(도넛). 합이 0 이면 빈 고리. 조각에 마우스를 올리면 이름 · 수 */
export function Donut({
  parts,
  center,
  sub,
  label,
}: {
  parts: readonly DonutPart[];
  center: ReactNode;
  sub: string;
  label: string;
}) {
  const mid = DONUT_SIZE / 2;
  const r = (DONUT_SIZE - DONUT_STROKE) / 2;
  const circ = 2 * Math.PI * r;
  const shown = parts.filter((p) => p.n > 0);
  const total = shown.reduce((n, p) => n + p.n, 0);
  const one = shown.length === 1;
  let at = 0;
  return (
    <div className={s["ov-donut"]}>
      <svg viewBox={`0 0 ${DONUT_SIZE} ${DONUT_SIZE}`} role="img" aria-label={label}>
        {total ? null : (
          <circle cx={mid} cy={mid} r={r} fill="none" strokeWidth={DONUT_STROKE} className={s["ov-dtrack"]} />
        )}
        <g transform={`rotate(-90 ${mid} ${mid})`}>
          {shown.map((p) => {
            const arc = (p.n / total) * circ;
            const len = one ? circ : Math.max(arc - DONUT_GAP, DONUT_MIN);
            const from = one ? 0 : at + DONUT_GAP / 2;
            at += arc;
            return (
              <circle
                key={p.key}
                cx={mid}
                cy={mid}
                r={r}
                fill="none"
                strokeWidth={DONUT_STROKE}
                strokeDasharray={`${len} ${circ - len}`}
                strokeDashoffset={-from}
                style={{ stroke: p.paint }}
              >
                <title>{`${p.name} ${p.n}`}</title>
              </circle>
            );
          })}
        </g>
      </svg>
      <div className={s["ov-dc"]} aria-hidden="true">
        <b className={s["ov-dn"]}>{center}</b>
        <span className={s["ov-dl"]}>{sub}</span>
      </div>
    </div>
  );
}

/** 원형 범례: 줄마다 위험도 딱지(목록 · 보고서와 같은 모양, 점 색 = 조각 색) · 수(0 도 적는다, 사용자 11/30) */
export function DonutLegend({ parts }: { parts: readonly DonutPart[] }) {
  // 원형 밑 줄 목록(사용자 12/01 예시): 조각 색 점 · 위험도 이름 · 오른쪽 수
  return (
    <ul className={s["ov-dleg"]}>
      {parts.map((p) => (
        <li key={p.key} className={s["ov-dli"]}>
          <span className={s["ov-dlk"]}>
            <i className={s["ov-dldot"]} style={{ background: p.paint }} aria-hidden="true" />
            {p.name}
          </span>
          <b className={s["ov-dlv"]}>{p.n}</b>
        </li>
      ))}
    </ul>
  );
}

// ── 전체 취약점 목록(사용자 11/30): 대상마다 마지막 점검의 취약점 줄 전부 ──
/** 목록 줄 하나: 취약점 · 대상 · 그 점검(누르면 보고서) · task(그 취약점을 고름) */
/**
 * 이행점검 칸(사용자 11/30): 수정 확인 · 다시 관찰됨 · 확인 불가는 담당자가 그 전 점검의 조치를 판정한 것(서버가 지어내지
 * 않는다), 미점검 = 조치는 있는데 아직 판정 전이거나 뒤에 돌린 점검이 없음, none = 저장된 조치가 없어 이행점검 대상이 아님,
 * loading · failed = 이행점검 결과를 읽는 중 · 못 읽음(미점검으로 보이지 않게 — 절대 규칙 5)
 */
export type FuMark = "fixed" | "reproduced" | "inconclusive" | "open" | "none" | "loading" | "failed";
export type VulnRow = { it: Vuln; host: string; row: URLRunSummary; task: string | null; fu: FuMark };
/**
 * 화면에는 점검 · 미점검 두 가지만(사용자 11/30). 담당자 판정 셋(수정 확인 · 다시 관찰됨 · 확인 불가)은 '점검'으로 묶고 실제 결과는
 * 마우스를 올리면 보인다. 조치 없음(—) · 읽는 중 · 못 읽음은 칩에 넣지 않는다
 */
type FuShown = "done" | "open";
const fuShownOf = (fu: FuMark): FuShown | null => {
  if (fu === "open") return "open";
  return fu === "fixed" || fu === "reproduced" || fu === "inconclusive" ? "done" : null;
};
const FU_SHOWN_TEXT: Readonly<Record<FuShown, string>> = { done: "점검", open: "미점검" };
/** 점검 = 강조색 바탕, 미점검 = 점선(.tag 갈래) */
const FU_SHOWN_TAG: Readonly<Record<FuShown, string>> = { done: "lg", open: "ex" };
/** 칸 글(점검 · 미점검이 아닐 때)과 마우스를 올렸을 때 보이는 실제 결과 */
const FU_TEXT: Readonly<Record<FuMark, string>> = {
  fixed: "수정 확인",
  reproduced: "다시 관찰됨",
  inconclusive: "확인 불가",
  open: "아직 판정 전이거나 뒤에 돌린 점검이 없어요",
  none: "—",
  loading: "확인 중",
  failed: "못 읽음",
};
/** 이행점검 조회에서 '이 짝은 이행점검이 없음'으로 읽는 상태: 조치 없음 · 경로 없음(404), 다른 대상 · 순서 아님(409) */
const FOLLOWUP_ABSENT: readonly number[] = [404, 409];

/** 대상 하나의 이행점검 짝: 마지막 점검(last)이 그 전 점검(prev, 저장된 조치가 있는 가장 가까운 앞 점검)의 조치를 다시 본 회차 */
export type FollowupPair = { key: string; host: string; prev: URLRunSummary; prevTask: string; lastTask: string };
export function followupPairsOf(
  groups: readonly TargetGroup[],
  runOf: (r: URLRunSummary) => EndedRun | undefined,
): FollowupPair[] {
  return groups.flatMap((g) => {
    const lastTask = g.stat?.task;
    if (!g.latest || !lastTask) return [];
    const older = g.rows.slice(g.rows.indexOf(g.latest) + 1);
    for (const prev of older) {
      const st = runOf(prev)?.stat;
      if (isStat(st) && st.task && st.items.some((it) => it.fix))
        return [{ key: `${st.task}>${lastTask}`, host: g.host, prev, prevTask: st.task, lastTask }];
    }
    return [];
  });
}

/** 짝마다 그 전 점검의 이행점검(뒤 회차 = 마지막 점검)을 읽는다. 한 번에 READ_CONCURRENCY 건씩 */
function useFollowupReads(pairs: readonly FollowupPair[], enabled: boolean) {
  return usePoll(
    async (signal) => {
      const out = await mapLimit(pairs, READ_CONCURRENCY, (p) =>
        sourceOf(readFollowup(p.prevTask, p.lastTask, undefined, signal), FOLLOWUP_ABSENT),
      );
      return new Map(pairs.map((p, i) => [p.key, out[i] as SourceRead<FollowupPage>]));
    },
    [pairs.map((p) => p.key).join(",")],
    { enabled: enabled && pairs.length > 0 },
  );
}

/** 판정 전 이행점검 항목이 마지막 점검의 어느 줄과 같은 취약점인지(서버가 잇지 않아 제목 · 메서드 · 경로로 견줌) */
const sameVuln = (a: Vuln, b: Vuln) =>
  a.title === b.title && (a.where?.m ?? null) === (b.where?.m ?? null) && a.where?.p === b.where?.p;

const byVuln = (a: VulnRow, b: VulnRow) =>
  // 수정 확인(닫힌 취약점)은 맨 뒤로
  Number(a.fu === "fixed") - Number(b.fu === "fixed") ||
  V_ORDER.indexOf(a.it.verdict) - V_ORDER.indexOf(b.it.verdict) ||
  SEV_RANK.indexOf(a.it.sev) - SEV_RANK.indexOf(b.it.sev) ||
  b.it.at.localeCompare(a.it.at);

/**
 * 마지막 점검 줄에 이행점검 결과를 얹는다. 담당자가 판정한 그 전 점검의 조치 중 다시 관찰됨은 근거로 고른 마지막 점검 줄에
 * 표시하고(같은 취약점을 두 줄로 세지 않게), 근거 줄이 없으면 · 수정 확인 · 확인 불가는 그 전 점검의 줄로 더한다.
 * 판정 전 조치도 빼지 않는다(#1030 경준 리뷰 P2 — 마지막 점검에서 안 보였다고 판정 없이 수정 미확인에서 빼면 닫힌 것으로 세는 셈,
 * 절대 규칙 5): 판정 전엔 근거 줄(evidence_entry_id)이 없어 같은 취약점인지 서버가 알려 주지 않으므로, 마지막 점검에 제목 ·
 * 메서드 · 경로가 같은 줄이 있으면 그 줄을 '미점검'으로 두고, 없으면 그 전 점검의 줄을 '미점검'으로 더한다. 제목 · 경로가
 * 바뀌어 다시 나온 취약점은 두 줄이 될 수 있다.
 * 이행점검이 없는 짝(404 · 409)은 마지막 점검 줄만 그대로 둔다 — 짝은 앞 점검에 저장된 조치가 있을 때만 지어 결과는 준비돼
 * 있으므로 409 는 대개 다른 대상 · 작업 결속 없음이다.
 */
export function withFollowup(
  rows: readonly VulnRow[],
  pairs: readonly FollowupPair[],
  reads: ReadonlyMap<string, SourceRead<FollowupPage>> | null,
  runOf: (r: URLRunSummary) => EndedRun | undefined,
): VulnRow[] {
  const out = rows.map((x) => ({ ...x }));
  for (const p of pairs) {
    const mine = out.filter((x) => x.task === p.lastTask);
    const read = reads?.get(p.key);
    if (!read || read.state === "failed") {
      for (const x of mine) if (x.it.fix) x.fu = read ? "failed" : "loading";
      continue;
    }
    if (read.state === "absent") continue;
    const prevStat = runOf(p.prev)?.stat;
    const prevItems = isStat(prevStat) ? prevStat.items : [];
    for (const item of read.value.items) {
      const st = followupState(item);
      if (st === "pending") {
        const it = prevItems.find((v) => v.key === item.entry_id);
        if (!it) continue;
        const same = mine.find((x) => sameVuln(x.it, it));
        if (same) {
          if (same.fu === "none") same.fu = "open";
        } else out.push({ it, host: p.host, row: p.prev, task: p.prevTask, fu: "open" });
        continue;
      }
      if (st === "reproduced") {
        const ev = item.review?.evidence_entry_id;
        const hit = ev ? mine.find((x) => x.it.key === ev) : undefined;
        if (hit) {
          hit.fu = "reproduced";
          continue;
        }
      }
      // 그 전 점검의 결과에 없는 항목은 줄을 지어내지 않는다(판정 · 위험도를 모름)
      const it = prevItems.find((v) => v.key === item.entry_id);
      if (it) out.push({ it, host: p.host, row: p.prev, task: p.prevTask, fu: st });
    }
  }
  return out.sort(byVuln);
}
/** 전체 취약점 표 발견 시각 순서: 기본(판정 · 위험도 · 최근) · 최근 순 · 오래된 순 */
export type TimeSort = "default" | "desc" | "asc";
const TIME_SORT_NEXT: Readonly<Record<TimeSort, TimeSort>> = { default: "desc", desc: "asc", asc: "default" };
const TIME_SORT_TEXT: Readonly<Record<TimeSort, string>> = {
  default: "기본(판정 · 위험도 순)",
  desc: "최근 순",
  asc: "오래된 순",
};
/** 발견 시각(진단 중 그 후보를 기록한 observed_at)으로 늘어놓는다. 시각을 못 읽는 줄은 맨 뒤 */
export function byTime(rows: readonly VulnRow[], sort: TimeSort): VulnRow[] {
  if (sort === "default") return [...rows];
  const at = (x: VulnRow) => Date.parse(x.it.at);
  return [...rows].sort((a, b) => {
    const ta = at(a);
    const tb = at(b);
    if (Number.isNaN(ta) || Number.isNaN(tb)) return Number(Number.isNaN(ta)) - Number(Number.isNaN(tb));
    return sort === "desc" ? tb - ta : ta - tb;
  });
}

/**
 * 대시보드 취약점 줄(조치 현황 · 전체 취약점 표): 이행점검을 미평가 줄까지 넣어 합친 뒤 결론 없는 미평가 줄을 뺀다(사용자
 * 12/01). 미평가인 확정은 남긴다(isDashVuln)
 */
export function ratedVulnRows(
  rows: readonly VulnRow[],
  pairs: readonly FollowupPair[],
  reads: ReadonlyMap<string, SourceRead<FollowupPage>> | null,
  runOf: (r: URLRunSummary) => EndedRun | undefined,
): VulnRow[] {
  return withFollowup(rows, pairs, reads, runOf).filter((x) => isDashVuln(x.it));
}
const V_ORDER: readonly VKey[] = ["c", "r", "u"];
const V_NAME = Object.fromEntries(VERDICTS) as Record<VKey, string>;
/** 판정 딱지 모양(보고서와 같게): 확정 = 기본, 검토 필요 = 점선, 판단 불가 = 회색 */
const VD_CLASS: Readonly<Record<VKey, string | null>> = { c: null, r: "sus", u: "und" };

/** 대상마다 마지막 점검의 취약점 줄을 모아 판정 · 위험도 · 최근 순으로 */
export function vulnRowsOf(groups: readonly TargetGroup[]): VulnRow[] {
  return groups
    .flatMap((g) => {
      const { stat, latest } = g;
      return stat && latest
        ? stat.items.map((it) => ({
            it,
            host: g.host,
            row: latest,
            task: stat.task ?? null,
            fu: (it.fix ? "open" : "none") as FuMark,
          }))
        : [];
    })
    .sort(byVuln);
}

/** 전체 취약점 줄을 누를 때: 보고서 항목이면 보고서가 그 취약점 상세를 열도록 고른다(제품 판정 줄은 보고서만 연다) */
export function pickVuln(x: VulnRow): void {
  if (x.it.entry && x.task) pickFinding(x.task, x.it.entry);
}

const whereText = (w: NonNullable<Vuln["where"]>) =>
  [w.m, w.p, w.more ? `외 ${w.more}곳` : null].filter(Boolean).join(" ");

/** 전체 취약점 표: 판정 칩 · 이행점검 칩 · 대상 고르기 · 찾기, 위험도 · 취약점 + 경로 · 대상 · 판정 · 이행점검 · 발견 */
export function VulnTable({ rows, onOpen }: { rows: readonly VulnRow[]; onOpen: (x: VulnRow) => void }) {
  const [sevOnly, setSevOnly] = useState<SevF | null>(null);
  const [timeSort, setTimeSort] = useState<TimeSort>("default");
  const [host, setHost] = useState("");
  const [q, setQ] = useState("");
  const [pages, setPages] = useState(1);
  const top = useRef<HTMLDivElement>(null);
  // 위험도 미평가 줄은 표에 두지 않는다(사용자 12/01 — 대부분 결론 없는 검토 필요 · 판단 불가라 대시보드에선 보지 않음).
  // 화면에서 덜 보이는 것뿐 기록은 그대로다: 보고서 취약점 목록 · 점검별 대시보드엔 다 남는다. 위 조치 현황 · 발견된 취약점 원형도
  // 같이 빼고 세며, 뺀 수는 조치 현황 아래 한 줄로 알린다(unratedNoteText)
  // 미평가인 확정(E③ 확정 단계 판정 등)은 남긴다 — '확정 · 위험도 미평가' 줄로 보인다(isDashVuln)
  const rated = rows.filter((x) => isDashVuln(x.it));
  const hosts = [...new Set(rated.map((x) => x.host))].sort();
  const hostNow = hosts.includes(host) ? host : "";
  const needle = q.trim().toLowerCase();
  const base = rated.filter(
    (x) =>
      (!hostNow || x.host === hostNow) &&
      (!needle || [x.it.title, x.it.where?.p ?? ""].some((t) => t.toLowerCase().includes(needle))),
  );
  const sevCount = (k: SevF) => base.filter((x) => x.it.sev === k).length;
  const shown = byTime(
    base.filter((x) => !sevOnly || x.it.sev === sevOnly),
    timeSort,
  );
  const limit = VULN_ROWS * pages;
  const pick = (k: SevF | null) => {
    setSevOnly(k);
    setPages(1);
  };
  return (
    <div className={s["ov-vt"]} ref={top}>
      <div className={s["ov-vtools"]}>
        {/* 대상 고르기 · 찾기는 왼쪽 맨 앞(사용자 12/01), 위험도 버튼은 그 뒤 */}
        <span className={s["ov-vfind"]}>
          {hosts.length > 1 ? (
            <select
              className={s["ov-vsel"]}
              aria-label="대상"
              value={hostNow}
              onChange={(e) => {
                setHost(e.target.value);
                setPages(1);
              }}
            >
              <option value="">모든 대상</option>
              {hosts.map((h) => (
                <option key={h} value={h}>
                  {h}
                </option>
              ))}
            </select>
          ) : null}
          <input
            type="search"
            className={s["ov-vq"]}
            aria-label="취약점 이름 · 경로 찾기"
            placeholder="취약점 이름 · 경로"
            value={q}
            onChange={(e) => {
              setQ(e.target.value);
              setPages(1);
            }}
          />
        </span>
        {/* 거르기 버튼은 위험도만(사용자 12/01 — 판정 · 이행점검 버튼은 뺐다: 미평가를 뺀 뒤엔 거의 다 확정이고, 줄이 적어
            표의 판정 · 이행점검 칸으로 충분). 있는 위험도만, 누르면 그 위험도만 · 다시 누르거나 전체를 누르면 다 */}
        {/* biome-ignore lint/a11y/useSemanticElements: 끝난 점검 목록과 같은 버튼 묶음(fieldset 이면 한 줄 모양이 깨짐) */}
        <div className={s.filters} role="group" aria-label="위험도로 거르기">
          <button type="button" className={s.fchip} aria-pressed={!sevOnly} onClick={() => pick(null)}>
            전체
            <span className={s.c}>{base.length}</span>
          </button>
          {SEV_RANK.filter((k) => sevCount(k) > 0).map((k) => (
            <button
              key={k}
              type="button"
              className={s.fchip}
              aria-pressed={sevOnly === k}
              onClick={() => pick(sevOnly === k ? null : k)}
            >
              {sevText(k)}
              <span className={s.c}>{sevCount(k)}</span>
            </button>
          ))}
        </div>
      </div>
      <div className={s["ov-vth"]}>
        <span>위험도</span>
        <span>취약점</span>
        <span>대상</span>
        <span>판정</span>
        <span>이행점검</span>
        {/* 발견을 누르면 발견 시각 순서(사용자 12/01): 기본(판정 · 위험도) → 최근 순 → 오래된 순 → 기본 */}
        <button
          type="button"
          className={s["ov-vsort"]}
          aria-pressed={timeSort !== "default"}
          aria-label={`발견 시각 순서: ${TIME_SORT_TEXT[timeSort]}`}
          title={TIME_SORT_TEXT[timeSort]}
          onClick={() => setTimeSort(TIME_SORT_NEXT[timeSort])}
        >
          발견
          {/* 누를 수 있다는 표시(사용자 12/01): 기본일 땐 옅은 ▼, 최근 순 ▼ · 오래된 순 ▲ 은 진하게 */}
          <span className={cx(s["ov-varr"], timeSort === "default" && s["ov-varr-idle"])} aria-hidden="true">
            {timeSort === "asc" ? "▲" : "▼"}
          </span>
        </button>
      </div>
      {shown.length ? (
        <ul className={s["ov-vrows"]}>
          {shown.slice(0, limit).map((x) => {
            const vd = VD_CLASS[x.it.verdict];
            const fuShown = fuShownOf(x.fu);
            return (
              <li key={`${x.row.id}:${x.it.key}`}>
                <button type="button" className={s["ov-vrow"]} onClick={() => onOpen(x)}>
                  <SevTag k={x.it.sev} />
                  <span className={s["ov-ft"]}>
                    <span>{x.it.title}</span>
                    {x.it.where ? <span className={s["ov-fp"]}>{whereText(x.it.where)}</span> : null}
                  </span>
                  <span className={s["ov-vhost"]}>{x.host}</span>
                  <span className={cx(s.vd, vd && s[vd])}>{V_NAME[x.it.verdict]}</span>
                  {fuShown ? (
                    <span className={cx(s.tag, s[FU_SHOWN_TAG[fuShown]])} title={FU_TEXT[x.fu]}>
                      {FU_SHOWN_TEXT[fuShown]}
                    </span>
                  ) : (
                    <span
                      className={cx(s["ov-mut"], s["ov-vfum"])}
                      title={x.fu === "none" ? "저장된 조치가 없어 이행점검 대상이 아니에요" : undefined}
                    >
                      {FU_TEXT[x.fu]}
                    </span>
                  )}
                  <span className={s["ov-mut"]}>{monthDay(x.it.at) ?? "—"}</span>
                </button>
              </li>
            );
          })}
        </ul>
      ) : (
        <p className={s["ov-note"]}>
          {rows.length && !rated.length ? "위험도가 매겨진 취약점이 없어요" : "맞는 취약점이 없어요"}
        </p>
      )}
      {shown.length > limit || pages > 1 ? (
        <div className={s["ov-vmores"]}>
          {shown.length > limit ? (
            <button type="button" className={s["ov-vmore"]} onClick={() => setPages((n) => n + 1)}>
              더 보기
            </button>
          ) : null}
          {/* 펼친 뒤 처음 10줄로 돌아가기(사용자 11/30) — 줄어든 표의 머리가 보이게 올린다 */}
          {pages > 1 ? (
            <button
              type="button"
              className={s["ov-vmore"]}
              onClick={() => {
                setPages(1);
                top.current?.scrollIntoView?.({ block: "nearest" });
              }}
            >
              접기
            </button>
          ) : null}
        </div>
      ) : null}
    </div>
  );
}

/**
 * 전송 통제 갈래. '막음'은 점검 하나 대시보드 · 진행 요약과 같은 말이고(정책으로 막음 + 미지원 경로 막음), 줄의
 * '허용 n · 막음 n'의 막음은 그 둘의 합이다 — 그래서 둘을 같은 색(채움 · 빗금)으로 그린다.
 */
export const E2_PARTS: readonly [keyof E2Sum, string, string][] = [
  ["allowed", "허용 · 응답 받음", "ov-ea"],
  ["denied", "정책으로 막음", "ov-ed"],
  ["unsupported", "미지원 경로 막음", "ov-eu"],
  ["unsure", "결과 불명 · 실패", "ov-ex"],
];
const e2Blocked = (e2: E2Sum) => e2.denied + e2.unsupported;
const e2Sum = (e2: E2Sum) => E2_PARTS.reduce((n, [k]) => n + e2[k], 0);

/** 대상 하나: 그 대상의 끝난 점검(새것부터) · 결과가 있는 마지막 점검 */
export type TargetGroup = {
  key: string;
  host: string;
  rows: URLRunSummary[];
  latest: URLRunSummary | null;
  stat: EndedStat | null;
};

/**
 * 대상별 묶음(대상마다 결과가 있는 마지막 점검). 주소를 모르는 점검(상태를 못 읽음)은 어느 대상인지 알 수 없어 묶음에 넣지
 * 않고 unknownTargets 로 따로 돌려준다 — 점검 하나를 별도 '대상'으로 세면 같은 대상의 예전 결과가 한 번 더 합쳐진다
 * (#978 이경준 P2-4). 아직 읽지 않은 점검은 어디에도 넣지 않는다. rows 는 최신 순이다.
 */
export function targetGroupsOf(
  rows: readonly URLRunSummary[],
  runOf: (r: URLRunSummary) => EndedRun | undefined,
): { groups: TargetGroup[]; unknownTargets: URLRunSummary[] } {
  const map = new Map<string, TargetGroup>();
  const unknownTargets: URLRunSummary[] = [];
  for (const r of rows) {
    const run = runOf(r);
    if (!run) continue;
    if (run.host === null) {
      unknownTargets.push(r);
      continue;
    }
    const g = map.get(run.host) ?? { key: run.host, host: run.host, rows: [], latest: null, stat: null };
    g.rows.push(r);
    const st = usableStat(r, run);
    if (!g.stat && st) {
      g.latest = r;
      g.stat = st;
    }
    map.set(run.host, g);
  }
  return { groups: [...map.values()], unknownTargets };
}

/** 합계에 든 대상 중 제품 판정을 못 읽은 곳이 있으면 그 합계가 부분 결과라는 안내(없으면 null) */
export function partialNoteOf(groups: readonly TargetGroup[]): string | null {
  const n = groups.filter((g) => g.stat?.pv === "failed").length;
  return n ? `제품 판정을 못 읽은 대상 ${n}곳 — 합계는 부분 결과` : null;
}

/**
 * 끝난 점검의 전송 기록 집계. 분모(total)는 끝난 점검 수다. verified = 검증된 기록, none = 저널 없음(진단 요청 없음 — 검증으로
 * 세지 않음, #978 머지 뒤 이경준 리뷰 P2), invalid = 검증 실패, unread = 조회 실패
 * (결과를 통째로 못 읽은 점검 포함), absent = 기록이 없음(결과 없이 끝남 포함). loaded = 하나라도 읽었는지(#978 이경준 P2-3)
 */
export type E2Tally = {
  total: number;
  verified: { row: URLRunSummary; e2: E2Sum }[];
  none: number;
  invalid: number;
  unread: number;
  absent: number;
  loaded: boolean;
};
export function e2TallyOf(rows: readonly URLRunSummary[], runOf: (r: URLRunSummary) => EndedRun | undefined): E2Tally {
  const tally: E2Tally = { total: rows.length, verified: [], none: 0, invalid: 0, unread: 0, absent: 0, loaded: false };
  for (const row of rows) {
    const run = runOf(row);
    if (!run) continue;
    tally.loaded = true;
    let e2: E2Read = run.stat === "error" ? "failed" : "absent";
    if (isStat(run.stat)) e2 = run.stat.e2;
    if (isE2Sum(e2)) tally.verified.push({ row, e2 });
    else if (e2 === "none") tally.none += 1;
    else if (e2 === "invalid") tally.invalid += 1;
    else if (e2 === "failed") tally.unread += 1;
    else tally.absent += 1;
  }
  return tally;
}
/** 전송 통제 카드 머리: 끝난 점검 수 중 검증된 수, 진단 요청 없음 · 검증 실패 · 못 읽음 수 */
export function e2CardSubOf(tally: E2Tally): string | null {
  // 기준 글은 뺐다(사용자 11/30) — 수에서 뺀 점검(검증 실패 · 못 읽음)이 있을 때만 적는다(부분 결과를 온전한 수로 보이지 않게)
  const note = [
    tally.invalid ? `검증 실패 ${tally.invalid}건 뺌` : null,
    tally.unread ? `못 읽음 ${tally.unread}건 뺌` : null,
  ]
    .filter(Boolean)
    .join(" · ");
  return note || null;
}

/** 통합 대시보드. tabs = 머리 제목 옆 보기 전환(전체 · 점검별) */
export function DashOverview({ tabs }: { tabs?: ReactNode }) {
  const { route } = useShell();
  const visible = route === "dashboard";
  const open = useOpenRun();
  const openVuln = (x: VulnRow) => {
    pickVuln(x);
    open(x.row, "report");
  };
  const page = useUrlRuns((st) => st.page);
  const owner = useUrlRuns((st) => st.owner);
  const listReady = useUrlRuns((st) => !!st.page && !st.error);
  const hidden = useHiddenRunIDs(owner);
  const rows = page?.runs ?? [];
  const doneRows = rows.filter((r) => endedURLRun(r) && !hidden.includes(r.id)).sort(newestFirst);
  const ended = useEndedRuns(doneRows, owner, visible);
  const runOf = (r: URLRunSummary) => ended.data?.get(r.id);
  const loading = doneRows.length > 0 && !ended.data;

  // ── 대상별 묶음(대상마다 결과가 있는 마지막 점검). 주소를 모르는 점검은 합계에서 빼고 따로 센다 ──
  const { groups, unknownTargets } = targetGroupsOf(doneRows, runOf);
  const partialNote = partialNoteOf(groups);
  const latestStats = groups.map((g) => g.stat).filter((x): x is EndedStat => !!x);
  const sum = (f: (x: EndedStat) => number) => latestStats.reduce((n, x) => n + f(x), 0);
  const now4: Record<VKey, number> = {
    c: sum((x) => x.confirmed),
    r: sum((x) => x.aiReview + x.suspected),
    u: sum((x) => x.undecided),
  };
  const failedReads = doneRows.filter((r) => runOf(r)?.stat === "error").length;
  const noResult = doneRows.filter((r) => runOf(r)?.stat === "none" && !cutOf(r.state)).length;
  /** 최근 끝난 점검 중 진단 실패 */
  const failedRuns = doneRows.filter((r) => r.state === "failed");
  /**
   * 대상마다 마지막 점검이 끝까지 못 간 곳(진단 실패 · 중지). counted = 남은 결과가 있어 그 일부를 센 곳, 아니면 결과가 없어
   * 판정에서 빠진 곳(그 대상은 앞선 점검 결과를 쓰거나 판정이 없다)
   */
  const lastCuts = groups.flatMap((g) => {
    const last = g.rows[0];
    const cut = last ? cutOf(last.state) : null;
    return last && cut ? [{ cut, counted: !!usableStat(last, runOf(last)) }] : [];
  });
  const cutPartial = lastCuts.filter((x) => x.counted).length;
  const noVerdict = !loading && latestStats.length === 0;

  // ── 전송 통제(최근 끝난 점검 전부 — 판정이 아니라 보낸 요청이라 겹쳐 세지 않음) ──
  const e2Tally = e2TallyOf(doneRows, runOf);
  const e2Ok = e2Tally.verified;
  const e2Total = (k: keyof E2Sum) => e2Ok.reduce((n, x) => n + x.e2[k], 0);
  const e2All = E2_PARTS.reduce((n, [k]) => n + e2Total(k), 0);

  // ── 전체 취약점(대상마다 마지막 점검) ──
  // 위험도 미평가 줄은 대시보드(원형 · 조치 현황 · 표)에서 뺀다(사용자 12/01 — 대부분 결론 없는 검토 필요 · 판단 불가라
  // 보지 않음). 화면에서 덜 보이는 것뿐 기록은 그대로 — 보고서 취약점 목록 · 점검별 대시보드엔 남는다. 이행점검 합치기는
  // 미평가 줄까지 넣고 한 뒤에 뺀다(근거 줄이 미평가여도 같은 취약점을 앞 점검 줄로 다시 세지 않게)
  const latestRows = vulnRowsOf(groups);
  const donutParts = sevParts(latestRows.map((x) => x.it));
  const donutTotal = donutParts.reduce((n, p) => n + p.n, 0);
  const unratedNote = unratedNoteText(latestRows.map((x) => x.it));
  // 이행점검: 대상마다 그 전 점검의 조치를 마지막 점검으로 판정한 결과(원형 · 합계에는 넣지 않는다 — 표에만)
  const fuPairs = followupPairsOf(groups, runOf);
  const fuReads = useFollowupReads(fuPairs, visible);
  const vulnRows = ratedVulnRows(latestRows, fuPairs, fuReads.data, runOf);
  const fixTally = fixTallyOf(vulnRows, groups, runOf);

  // ── 머리: 집계 기준 ──
  const scopeText = listReady
    ? `최근 점검 ${rows.length}건 기준${page?.more ? " · 더 있음 · 그 뒤는 세지 않음" : ""}`
    : "점검 목록을 읽는 중";

  const trendCols: TrendCol[] = doneRows
    .slice(0, TREND_RUNS)
    .reverse()
    .map((row) => ({ row, run: runOf(row) }));
  const trendGroups = groupTrend(trendCols);
  const vParts = (v: Record<VKey, number>) => VERDICTS.map(([k, name]) => ({ cls: `ov-v${k}`, n: v[k], name }));
  // 목록마다 줄끼리 크기를 견줄 수 있게 그 목록의 가장 큰 합을 꽉 찬 길이로(같은 눈금)
  const statTotal = (st: EndedStat | null | undefined) => (st ? vTotal(vOf(st)) : 0);
  const tgtShown = groups
    .slice()
    .sort(
      (a, b) =>
        (b.stat?.confirmed ?? -1) - (a.stat?.confirmed ?? -1) ||
        (b.stat ? vOf(b.stat).r : -1) - (a.stat ? vOf(a.stat).r : -1),
    )
    .slice(0, LIST_ROWS);
  const tgtMax = Math.max(0, ...tgtShown.map((g) => statTotal(g.stat)));
  const e2Shown = e2Ok.slice(0, LIST_ROWS - 1);
  const e2Max = Math.max(0, ...e2Shown.map((x) => e2Sum(x.e2)));
  const notReadText = [
    noResult ? `결과 없이 끝남 ${noResult}건` : null,
    failedReads ? `결과 못 읽음 ${failedReads}건` : null,
    // 주소를 못 읽은 점검은 어느 대상인지 몰라 합계에 넣지 않는다(#978 이경준 P2-4)
    unknownTargets.length ? `대상 확인 못 함 ${unknownTargets.length}건 · 합계에서 뺌` : null,
  ]
    .filter(Boolean)
    .join(" · ");

  return (
    <>
      <UrlHead title="대시보드" crumb="대시보드" pill={tabs} />
      <div className={cx(s.vb, s.solo)}>
        <div className={cx(s.vm, s["ov-page"])}>
          {/* ① 집계 기준. 운영 상태 칩(준비 서비스 · 설치된 모델 · 진단 실패 · 전송 기록 · 대상 승인)은 뺐다(사용자 11/30) —
              진단 실패는 추이 · 대상별 · 발견된 취약점에, 전송 기록은 전송 통제 카드에, 승인 대기 · 대상 승인은 왼쪽 진행 중
              목록('확인 필요')에 있다 */}
          <div className={s["ov-top"]}>
            <p className={s["ov-scope"]}>{scopeText}</p>
          </div>
          <RunListStatus />

          {/* ② 조치 현황: 전체 발견 · 조치 완료 · 수정 미확인(전체 취약점 표 기준). '미조치'는 '안 고친 게 확실'로 읽혀 이름을 바꿨다(사용자 11/30) */}
          <section className={s["ov-kpis"]} aria-label="조치 현황">
            <KpiTile
              k="전체 발견"
              n={loading ? null : fixTally.total}
              sub={loading ? "—" : <Delta d={fixTally.total - fixTally.prevTotal} bad />}
            />
            <KpiTile
              k="조치 완료"
              n={loading ? null : fixTally.fixed}
              sub={fixTally.unread ? `이행점검 확인 중 · 못 읽음 ${fixTally.unread}건` : "이행점검 수정 확인"}
            />
            <KpiTile
              k="수정 미확인"
              n={loading ? null : fixTally.open}
              alert
              sub={loading || fixTally.open === null ? "—" : <Delta d={fixTally.open - fixTally.prevTotal} bad />}
            />
          </section>
          {!loading && unratedNote ? (
            <p className={s["ov-note"]} role="note">
              {unratedNote}
            </p>
          ) : null}

          <div className={s["ov-grid"]}>
            {/* ③-1 대상별 판정 추이: 같은 대상끼리 묶어 시간 순(대상이 섞인 한 줄 시간 축은 추이로 읽히지 않는다) */}
            <Card
              id="ovTrendH"
              title="대상별 판정 추이"
              side={
                <VerdictLegend
                  fail={trendCols.some(({ row }) => cutOf(row.state) === "failed")}
                  stop={trendCols.some(({ row }) => cutOf(row.state) === "stopped")}
                />
              }
              wide="w7"
            >
              {loading ? <p className={s.empty}>결과를 읽는 중</p> : null}
              {!loading && trendCols.length ? (
                <TrendChart
                  groups={trendGroups}
                  onOpen={(row) => open(row, row.report_available ? "report" : "live")}
                />
              ) : null}
              {!loading && !trendCols.length ? <RunListStatus empty="끝난 점검이 없어요." /> : null}
            </Card>

            {/* ③-2 발견된 취약점: 대상마다 마지막 점검. 원형 가운데 전체 수, 위험도별(사용자 11/30) */}
            <Card
              id="ovNowH"
              title="발견된 취약점"
              // 기준 글은 뺐다(사용자 11/30) — 못 읽은 점검이 있을 때만 적는다
              sub={notReadText || undefined}
              wide="w5"
            >
              {!loading && cutPartial ? (
                <p className={s["ov-note"]}>{`마지막 점검이 끝까지 못 간 ${cutPartial}곳은 남은 결과만 셌어요`}</p>
              ) : null}
              {!loading && partialNote ? <p className={s["ov-note"]}>{partialNote}</p> : null}
              <div className={s["ov-dwrap"]}>
                <Donut
                  parts={loading || noVerdict ? [] : donutParts}
                  center={loading || noVerdict ? "—" : donutTotal}
                  sub={noVerdict ? "판정할 결과 없음" : "전체"}
                  label={
                    loading || noVerdict
                      ? "판정할 결과 없음"
                      : `위험도별 · 전체 ${donutTotal} · ${donutParts.map((p) => `${p.name} ${p.n}`).join(" · ")}`
                  }
                />
                {loading || noVerdict ? null : <DonutLegend parts={donutParts} />}
              </div>
              {!loading && !noVerdict && !now4.c ? (
                <p
                  className={s["ov-note"]}
                >{`확정 0 · 판단 불가 ${now4.u} — 확정 0은 취약점이 없다는 뜻이 아니에요`}</p>
              ) : null}
            </Card>

            {/* 전체 취약점(판정 아래 한 줄 전체, 사용자 11/30): 대상마다 마지막 점검의 취약점 줄 전부(확정 · 검토 필요 · 판단 불가), 판정 · 위험도 순 */}
            <Card id="ovVulnH" title="전체 취약점" wide="w12">
              {vulnRows.length ? (
                <VulnTable rows={vulnRows} onOpen={openVuln} />
              ) : (
                <p className={s["ov-note"]}>
                  {loading ? "결과를 읽는 중" : null}
                  {!loading && noVerdict
                    ? `판정할 결과가 없어요${failedRuns.length ? ` · 진단 실패 ${failedRuns.length}건` : ""}`
                    : null}
                  {!loading && !noVerdict && latestRows.length ? "위험도가 매겨진 취약점이 없어요" : null}
                  {!loading && !noVerdict && !latestRows.length
                    ? "찾은 취약점이 없어요 — 0건은 취약점이 없다는 뜻이 아니에요"
                    : null}
                </p>
              )}
            </Card>

            {/* ⑥ 대상별(전체 취약점 아래, 옆은 전송 통제): 목록 줄의 주소로 묶음(서버 대상 칸이 생기면 그것으로) */}
            <Card
              id="ovTgtH"
              title="대상별"
              side={<VerdictLegend />}
              wide="w7"
              // 옆(전송 통제)은 점검이 하나라도 있으면 늘 길다 — 그때만 줄인다(둘 다 짧으면 높이를 맞춘다)
              fit={tgtShown.length <= SHORT_LIST && e2Ok.length > 0}
            >
              {groups.length ? (
                <ul className={s["ov-tgts"]}>
                  {tgtShown.map((g) => {
                    const v = g.stat ? vOf(g.stat) : null;
                    // 미평가는 대표 위험도로 보이지 않는다(사용자 12/01)
                    const top = g.stat
                      ? SEV_RANK.find((k) => k !== "none" && (g.stat as EndedStat).sev[k] > 0)
                      : undefined;
                    const last = g.rows[0];
                    const lastCut = last ? cutOf(last.state) : null;
                    const lastBad = !lastCut && last && !isStat(runOf(last)?.stat);
                    // 마지막 점검이 끝까지 못 갔을 때 이 줄의 판정이 어디서 왔는지
                    let basis: string | null = null;
                    if (lastCut && g.stat && g.latest === last) basis = `${CUT_TEXT[lastCut]} · 남은 결과만 셈`;
                    else if (lastCut && g.stat) basis = `판정은 ${monthDay(g.latest?.finished_at) ?? "이전"} 점검 기준`;
                    const none = targetNoneText(
                      g.rows.map((r) => cutOf(r.state)),
                      lastCut,
                    );
                    return (
                      <li key={g.key}>
                        <button
                          type="button"
                          className={s["ov-tgt"]}
                          onClick={() => open(g.latest ?? last, g.latest ? "report" : "live")}
                        >
                          <span className={s["ov-tn"]}>
                            <b>
                              {g.host}
                              {lastCut ? (
                                <span className={cx(s.pill, lastCut === "failed" && s.fail)}>
                                  {lastCut === "failed" ? "진단 실패" : "중지됨"}
                                </span>
                              ) : null}
                            </b>
                            <span className={s["ov-mut"]}>
                              {[
                                `점검 ${g.rows.length}회`,
                                monthDay(last?.finished_at ?? last?.started_at)
                                  ? `마지막 ${monthDay(last?.finished_at ?? last?.started_at)}`
                                  : null,
                                lastBad ? "마지막 점검 결과 없음" : null,
                                basis,
                              ]
                                .filter(Boolean)
                                .join(" · ")}
                            </span>
                          </span>
                          {v ? (
                            <>
                              <ThinBar parts={vParts(v)} max={tgtMax} />
                              <span className={s["ov-tf"]}>
                                <b>{`확정 ${v.c}`}</b>
                                <span>{`검토 ${v.r}`}</span>
                                <span>{`불가 ${v.u}`}</span>
                              </span>
                              <span className={s["ov-ttag"]}>{top ? <SevTag k={top} /> : null}</span>
                            </>
                          ) : (
                            <span className={s["ov-tnone"]}>{none}</span>
                          )}
                        </button>
                      </li>
                    );
                  })}
                </ul>
              ) : (
                <RunListStatus empty="끝난 점검이 없어요." />
              )}
            </Card>

            {/* 전송 통제(대상별 옆 — 진행 중 카드는 왼쪽 패널에 있어 뺐다, 사용자 11/30): 진단 요청의 허용 · 막음(E²) — 우리만 보이는 통제 지표 */}
            <Card id="ovE2H" title="전송 통제" sub={e2CardSubOf(e2Tally) ?? undefined} wide="w5">
              <div className={s["ov-hero"]}>
                <span className={s["ov-hn"]}>{e2Ok.length ? e2All : "—"}</span>
                <span className={s["ov-hl"]}>진단 요청</span>
              </div>
              <SplitBar
                parts={E2_PARTS.map(([k, name, cls]) => ({
                  cls,
                  n: e2Total(k),
                  name,
                  ink: k === "unsure" ? "dark" : undefined,
                }))}
                label={E2_PARTS.map(([k, name]) => `${name} ${e2Total(k)}`).join(" · ")}
              />
              <ul className={s["ov-legend"]}>
                {E2_PARTS.map(([k, name, cls]) => (
                  <li key={k}>
                    <span className={cx(s["ov-sw"], s[cls])} aria-hidden="true" />
                    {name}
                    <b>{e2Total(k)}</b>
                  </li>
                ))}
              </ul>
              {e2Ok.length ? (
                <div className={s["ov-sub"]}>
                  <h3>점검별</h3>
                  <ul className={s["ov-e2runs"]}>
                    {e2Shown.map(({ row, e2 }) => (
                      <li key={row.id}>
                        <span className={s["ov-mut"]}>{monthDay(row.finished_at) ?? "—"}</span>
                        <span className={s["ov-en"]}>{runOf(row)?.host ?? (row.display_name?.trim() || row.id)}</span>
                        <ThinBar parts={E2_PARTS.map(([k, , cls]) => ({ cls, n: e2[k] }))} max={e2Max} />
                        <span className={s["ov-ef"]}>{`허용 ${e2.allowed} · 막음 ${e2Blocked(e2)}`}</span>
                      </li>
                    ))}
                  </ul>
                </div>
              ) : null}
            </Card>
          </div>
        </div>
      </div>
    </>
  );
}
