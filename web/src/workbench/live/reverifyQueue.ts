// 재현 검증 모아 보기(사용자 12/15 '내가 생각하는 흐름' — 탐색 → 진단 → 재현 검증 → 결과). 보고서 [재현 검증] 탭과 점검 진행
// 단계 게이지의 재현 검증 칸이 같이 쓴다. 서버에는 점검 단위 목록이 없어 후보마다 선택 검증 이력(저장 자료만, 대상 · 모델 송신
// 없음)을 한 번씩 읽고 상태로 묶는다. 못 읽은 후보는 상태를 짓지 않고 따로 센다(절대규칙 5).

import { useEffect, useState } from "react";

import { ApiError } from "@/lib/diagnosis/api";

import {
  ACCESS_REVIEW_METHOD,
  ACTIVE_STATES,
  type AccessClass,
  type ProcessState,
  readVerifications,
  STATE_TEXT,
  type VerificationPage,
  WAITING_STATES,
} from "./candidateVerification";
import { candidateIdOf } from "./productVerdicts";
import { type Poll, usePoll } from "./usePoll";

/**
 * 후보 하나의 재현 검증 상태: 운영자 입력 대기 · 진행 중 · 요청 전 · 실패 / 취소(실패 / 취소 · 만료 · 거부로 멈춤 — 끝남과 섞지
 * 않는다, 절대규칙 5) · 끝남(검증을 마쳐 결과가 있음. 판정이 판단 불가여도 검증은 마친 것이고 판정은 오른쪽 칸에 있다)
 */
export type ReverifyState = "waiting" | "active" | "idle" | "stopped" | "ended";
/** 화면에 묶는 순서(손이 필요한 것부터) */
export const REVERIFY_ORDER: readonly ReverifyState[] = ["waiting", "active", "idle", "stopped", "ended"];
/** 결과 없이 멈춘 처리 상태 */
const STOPPED_STATES: readonly ProcessState[] = ["failed", "cancelled", "expired", "rejected"];

export type ReverifyRow = {
  entryId: string;
  state: ReverifyState;
  /** 마지막 이력의 처리 상태(요청 전이면 null) */
  latest: ProcessState | null;
  /** 접근통제 분류(접근통제 후보가 아니면 null) — 지도에 그려지는지 가를 때 쓴다 */
  access: AccessClass["class"] | null;
  /** 마지막 이력 id(요청 전이면 null) — 같은 후보를 다시 검증해 끝난 것도 가른다 */
  latestId: string | null;
  /** 마지막 이력이 접근통제 재현 검증(e3/v1)인지 — 지도 판정을 바꾸는 것은 이 검증뿐이다 */
  accessReview: boolean;
};

/**
 * 접근통제 지도 탭에 그리는 후보: 객체 수준(IDOR) 후보와, 객체 수준 비교 끝에 인증 없이 열림으로 분류가 바뀐 후보(서버 표시
 * 분류가 bola → anonymous_open 으로 바뀌어도 줄이 사라지지 않게, Codex 리뷰 P2). 기능 수준(BFLA)은 미완이라 두지 않는다.
 */
export function onAccessMap(r: ReverifyRow): boolean {
  return r.access === "bola" || r.access === "anonymous_open";
}

/**
 * 접근통제 지도를 다시 읽을 열쇠: 접근통제 재현 검증이 끝난 후보와 그 마지막 이력 id. 새 판정(같은 후보의 재검증 포함)이
 * 나면 바뀌고, 실패 / 취소 · 진행 중 · 모델 검증(llm/v1)은 지도 판정을 바꾸지 않아 넣지 않는다.
 */
export function accessMapRefreshKey(rows: readonly ReverifyRow[]): string {
  return rows
    .filter((r) => r.state === "ended" && r.accessReview)
    .map((r) => `${r.entryId}:${r.latestId}`)
    .join(",");
}
export type ReverifyRead = {
  rows: ReverifyRow[];
  /** 이력을 읽지 못한 후보(상태를 짓지 않는다) */
  failed: string[];
  /** 정상 종료가 아니거나 선택 검증 판이 아닌 회차(서버 409 diagnosis_not_completed) */
  notCompleted: boolean;
};

/** 동시에 읽는 후보 수: 후보가 많은 회차에서 한꺼번에 몰아 보내지 않는다 */
export const REVERIFY_READ_CONCURRENCY = 4;
/** 진행 중인 재현 검증이 있을 때 다시 읽는 간격(후보 칸과 같은 값) */
export const REVERIFY_ACTIVE_POLL_MS = 4000;
/** 진행 중이 없을 때 다시 읽는 간격([재현 검증] 탭을 보는 동안만): 오른쪽 칸에서 새로 요청한 후보를 목록에 옮겨 온다 */
export const REVERIFY_IDLE_POLL_MS = 15000;

/**
 * 이력 한 쪽 → 줄. 선택 검증 대상도 아니고 이력도 없으면 재현 검증 후보가 아니라 null. 상태는 마지막 이력(id 가 가장 큰 것,
 * 후보 칸과 같은 기준)으로 정한다. 접근통제 재현 검증(e3/v1)의 requested 는 권한 정책 · 비교 기준 · 시험 계정 조건이 맞기를
 * 기다리는 자리라(후보 칸이 그때 질문 상자를 띄운다) 진행 중이 아니라 입력 대기로 둔다.
 */
export function reverifyRow(entryId: string, page: VerificationPage): ReverifyRow | null {
  let latest: VerificationPage["verifications"][number] | undefined;
  for (const v of page.verifications) if (!latest || Number(v.id) > Number(latest.id)) latest = v;
  const eligible = page.automatic.reason === "selected_verification_required";
  if (!latest && !eligible) return null;
  const at = latest?.latest.process_state ?? null;
  let state: ReverifyState = "idle";
  if (at && WAITING_STATES.includes(at)) state = "waiting";
  else if (at === "requested" && latest?.method === ACCESS_REVIEW_METHOD) state = "waiting";
  else if (at && ACTIVE_STATES.includes(at)) state = "active";
  else if (at && STOPPED_STATES.includes(at)) state = "stopped";
  else if (at) state = "ended";
  return {
    entryId,
    state,
    latest: at,
    access: page.access_class ? page.access_class.class : null,
    latestId: latest ? latest.id : null,
    accessReview: latest?.method === ACCESS_REVIEW_METHOD,
  };
}

/** 후보 항목('candidate-<id>')만 골라 이력을 읽는다. 404(대상 아님) · 409 diagnosis_not_completed 는 줄로 두지 않는다 */
export async function readReverify(task: string, entryIds: readonly string[], signal?: AbortSignal) {
  const ids = entryIds.filter((id) => candidateIdOf(id) !== null);
  const rows: (ReverifyRow | null)[] = ids.map(() => null);
  const failed = new Set<string>();
  let notCompleted = false;
  let next = 0;
  const work = async () => {
    while (next < ids.length) {
      const i = next++;
      const id = ids[i];
      try {
        rows[i] = reverifyRow(id, await readVerifications(task, candidateIdOf(id) as string, null, signal));
      } catch (e) {
        if (signal?.aborted) throw e;
        if (e instanceof ApiError && e.status === 404) continue;
        if (e instanceof ApiError && e.status === 409 && e.message === "diagnosis_not_completed") notCompleted = true;
        else failed.add(id);
      }
    }
  };
  await Promise.all(Array.from({ length: Math.min(REVERIFY_READ_CONCURRENCY, ids.length) }, work));
  const read: ReverifyRead = {
    rows: rows.filter((r): r is ReverifyRow => r !== null),
    failed: ids.filter((id) => failed.has(id)),
    notCompleted,
  };
  return read;
}

/**
 * 후보 한 줄의 지금 단계 글(접근통제 지도 탭의 실시간 보기, 사용자 12/15). 처리 상태 글(STATE_TEXT)을 그대로 쓰고, 접근통제 재현
 * 검증(e3/v1)의 요청됨은 조건 답(권한 정책 · 비교 기준)을 기다리는 것이라 그렇게 부른다(reverifyRow 와 같은 분류).
 */
export function reverifyStep(r: ReverifyRow): string {
  if (!r.latest) return "요청 전";
  if (r.state === "waiting" && r.latest === "requested") return "기준 답 대기";
  return STATE_TEXT[r.latest];
}

export type ReverifySummary = Record<ReverifyState, number> & {
  total: number;
  /** 이력을 읽지 못한 후보 수 */
  failed: number;
  /** 재현 검증 판이 아니라 상태를 확인할 수 없는 후보가 있음(409 diagnosis_not_completed) */
  notCompleted: boolean;
  /** 마지막 다시 읽기가 실패해 지난 상태다 — 지금 상태로 단정하지 않는다 */
  stale: boolean;
};

export function summarizeReverify(read: ReverifyRead, stale = false): ReverifySummary {
  const n: ReverifySummary = {
    waiting: 0,
    active: 0,
    idle: 0,
    stopped: 0,
    ended: 0,
    total: read.rows.length,
    failed: read.failed.length,
    notCompleted: read.notCompleted,
    stale,
  };
  for (const r of read.rows) n[r.state] += 1;
  return n;
}

/**
 * 후보들의 재현 검증 상태를 읽는다. 들어올 때(enabled 가 켜질 때) 한 번 읽고, poll 이 켜져 있을 때만 다시 읽는다 — 진행 중이
 * 있으면 REVERIFY_ACTIVE_POLL_MS, 아니면 idleMs(0 이면 다시 읽지 않음) 쉬고(응답 뒤에 쉬어 겹치지 않음). 매번 후보 전체를
 * 읽으므로 화면이 그 상태를 보여 줄 때만 켠다(Codex 리뷰 P2 — 탭 밖에서 후보 수만큼 계속 읽지 않게).
 */
export function useReverify(
  task: string | null,
  entryIds: readonly string[],
  enabled: boolean,
  poll: {
    activeMs: number;
    idleMs: number;
    /** 있으면 이 줄들의 진행 중만 activeMs 를 가른다(지도 탭: 그리지 않는 BFLA 진행으로 4초마다 읽지 않게, Codex 리뷰 P3) */
    counts?: (r: ReverifyRow) => boolean;
  },
): Poll<ReverifyRead> {
  const key = entryIds.join(",");
  const [active, setActive] = useState(false);
  const read = usePoll((signal) => readReverify(task as string, key ? key.split(",") : [], signal), [task, key], {
    enabled: enabled && !!task,
    intervalMs: active ? poll.activeMs : poll.idleMs,
  });
  const counts = poll.counts;
  const nowActive = !!read.data?.rows.some((r) => r.state === "active" && (!counts || counts(r)));
  useEffect(() => setActive(nowActive), [nowActive]);
  return read;
}
