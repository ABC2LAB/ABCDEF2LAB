// 재현·검증 모아 보기(사용자 12/15 '내가 생각하는 흐름' — 탐색 → 진단 → 재현·검증 → 결과). 보고서 [재현·검증] 탭과 점검 진행
// 단계 게이지의 재현·검증 칸이 같이 쓴다. 서버에는 점검 단위 목록이 없어 후보마다 선택 검증 이력(저장 자료만, 대상 · 모델 송신
// 없음)을 한 번씩 읽고 상태로 묶는다. 못 읽은 후보는 상태를 짓지 않고 따로 센다(절대규칙 5).

import { useEffect, useState } from "react";

import { ApiError } from "@/lib/diagnosis/api";

import {
  ACCESS_REVIEW_METHOD,
  ACTIVE_STATES,
  type AccessClass,
  type ProcessState,
  readVerifications,
  type VerificationPage,
  WAITING_STATES,
} from "./candidateVerification";
import { candidateIdOf } from "./productVerdicts";
import { type Poll, usePoll } from "./usePoll";

/** 후보 하나의 재현·검증 상태: 운영자 입력 대기 · 진행 중 · 요청 전 · 끝남 */
export type ReverifyState = "waiting" | "active" | "idle" | "ended";
/** 화면에 묶는 순서(손이 필요한 것부터) */
export const REVERIFY_ORDER: readonly ReverifyState[] = ["waiting", "active", "idle", "ended"];

export type ReverifyRow = {
  entryId: string;
  state: ReverifyState;
  /** 마지막 이력의 처리 상태(요청 전이면 null) */
  latest: ProcessState | null;
  /** 접근통제 분류(접근통제 후보가 아니면 null) — 지도에 그려지는지 가를 때 쓴다 */
  access: AccessClass["class"] | null;
};
export type ReverifyRead = {
  rows: ReverifyRow[];
  /** 이력을 읽지 못한 후보(상태를 짓지 않는다) */
  failed: string[];
  /** 정상 종료가 아니거나 선택 검증 판이 아닌 회차(서버 409 diagnosis_not_completed) */
  notCompleted: boolean;
};

/** 동시에 읽는 후보 수: 후보가 많은 회차에서 한꺼번에 몰아 보내지 않는다 */
export const REVERIFY_READ_CONCURRENCY = 4;
/** 진행 중인 재현·검증이 있을 때 다시 읽는 간격(후보 칸과 같은 값) */
export const REVERIFY_ACTIVE_POLL_MS = 4000;
/** 진행 중이 없을 때 다시 읽는 간격: 오른쪽 칸에서 새로 요청한 후보를 목록 · 게이지에 옮겨 온다 */
export const REVERIFY_IDLE_POLL_MS = 15000;

/**
 * 이력 한 쪽 → 줄. 선택 검증 대상도 아니고 이력도 없으면 재현·검증 후보가 아니라 null. 상태는 마지막 이력(id 가 가장 큰 것,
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
  else if (at) state = "ended";
  return { entryId, state, latest: at, access: page.access_class ? page.access_class.class : null };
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

export type ReverifySummary = Record<ReverifyState, number> & { total: number; failed: number };

export function summarizeReverify(read: ReverifyRead): ReverifySummary {
  const n: ReverifySummary = {
    waiting: 0,
    active: 0,
    idle: 0,
    ended: 0,
    total: read.rows.length,
    failed: read.failed.length,
  };
  for (const r of read.rows) n[r.state] += 1;
  return n;
}

/**
 * 후보들의 재현·검증 상태를 읽는다. 진행 중이 있으면 REVERIFY_ACTIVE_POLL_MS, 아니면 idleMs(0 이면 진입 · reload 때만) 쉬고
 * 다시 읽는다(응답 뒤에 쉬어 겹치지 않음) — 운영자가 오른쪽 칸에서 요청한 것도 그 간격 안에 목록에 옮겨 온다.
 */
export function useReverify(
  task: string | null,
  entryIds: readonly string[],
  enabled: boolean,
  idleMs: number,
): Poll<ReverifyRead> {
  const key = entryIds.join(",");
  const [active, setActive] = useState(false);
  const poll = usePoll((signal) => readReverify(task as string, key ? key.split(",") : [], signal), [task, key], {
    enabled: enabled && !!task,
    intervalMs: active ? REVERIFY_ACTIVE_POLL_MS : idleMs,
  });
  const nowActive = !!poll.data?.rows.some((r) => r.state === "active");
  useEffect(() => setActive(nowActive), [nowActive]);
  return poll;
}
