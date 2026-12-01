"use client";

// 점검 진행 화면의 '에이전트 활동'(사용자 12/01, 이동찬 승인): 지금 계획 · 작업자가 무엇을 하는지 줄로 따라 본다.
// 서버 공개 활동(계약 docs/contracts/public-activity.md)이 주는 종류 · 도구 이름 · 한 줄 요약만 쓴다 — 상세 원문은 없다.
// 점검 중에만 읽힌다(끝나면 제품 서버가 활동 조회를 닫는다, 403).

import { type ReactNode, useRef, useState } from "react";

import { cx } from "../../lib/cx";
import type { LiveActivity } from "../../live/api";
import { ACTIVITY_KIND_LABEL, clockOf } from "../../live/map";
import { LoadingRow } from "../../live/parts";
import { useActivityTail } from "../../live/useActivityTail";
import s from "../../workbench.module.css";
import { RunReadError } from "./runRows";

/** 새 줄을 받아 오는 간격(ms)과 화면에 남기는 최근 줄 수 */
export const ACTIVITY_POLL_MS = 2000;
export const ACTIVITY_KEEP = 300;

/** 주체 이름: 계획 · 주 에이전트 · 시스템 · 작업자 N(엔진 work#N). 그 밖은 서버가 worker 로 접어 준다 */
export function whoText(worker: string): string {
  if (worker === "planner") return "계획";
  if (worker === "mainagent") return "주 에이전트";
  if (worker === "system") return "시스템";
  const n = /^work#([1-9][0-9]{0,3})$/.exec(worker)?.[1];
  return n ? `작업자 ${n}` : "작업자";
}

/** 주체를 늘어놓는 순서: 계획 → 주 에이전트 → 작업자 번호 순 → 이름 없는 작업자 → 시스템 */
function whoRank(worker: string): number {
  if (worker === "planner") return 0;
  if (worker === "mainagent") return 1;
  const n = /^work#([1-9][0-9]{0,3})$/.exec(worker)?.[1];
  if (n) return 10 + Number(n);
  return worker === "system" ? 100_001 : 100_000;
}

/** 종류 딱지 색: 도구 호출 = 강조, 결과 = 초록, 나머지는 회색 */
const KIND_TONE: Readonly<Record<string, string>> = { tool_use: "lg", result: "in" };

/** 화면에 줄로 그리는 활동(토큰 사용량 행은 내용이 없어 뺀다) */
export const shownActivity = (rows: readonly LiveActivity[]): LiveActivity[] => rows.filter((a) => a.kind !== "usage");

/** 도구 호출 요약은 '도구이름 인자…' 모양이라, 도구 이름을 따로 보일 때 앞의 같은 이름은 뺀다 */
export function summaryText(row: LiveActivity): string {
  const text = row.summary;
  if (row.tool && text.startsWith(`${row.tool} `)) return text.slice(row.tool.length + 1);
  return text === row.tool ? "" : text;
}

function ActivityRow({ row, fresh }: { row: LiveActivity; fresh: boolean }) {
  const time = clockOf(row.ts);
  const text = summaryText(row);
  return (
    <li className={cx(s["act-row"], fresh && s.fresh)}>
      <span className={s["act-t"]}>{time || `#${row.seq}`}</span>
      <span className={s["act-who"]}>
        {whoText(row.worker)}
        {row.intent_id ? <span className={s["act-in"]}>{` · 의도 #${row.intent_id}`}</span> : null}
      </span>
      <span className={cx(s.tag, s[KIND_TONE[row.kind] ?? "out"])}>{ACTIVITY_KIND_LABEL[row.kind] ?? "기록"}</span>
      <span className={s["act-sum"]}>
        {row.is_error ? <b className={s["act-err"]}>오류</b> : null}
        {row.tool ? <code className={s["act-tool"]}>{row.tool}</code> : null}
        {text ? (
          <span className={cx(row.summary_withheld && s["act-held"])} title={text}>
            {text}
          </span>
        ) : null}
      </span>
    </li>
  );
}

/** 새 task 결속마다 커서를 새로 만든다(key). 최신 줄이 위, 주체로 거른다 */
export function AgentActivity({ taskId, enabled }: { taskId: string | null; enabled: boolean }) {
  const activity = useActivityTail(taskId, { enabled, intervalMs: ACTIVITY_POLL_MS, keep: ACTIVITY_KEEP });
  const [who, setWho] = useState<string | null>(null);
  // 방금 들어온 줄만 잠깐 강조한다: 앞 조회의 커서보다 큰 순번(첫 조회는 강조하지 않음)
  const seen = useRef<{ cursor: number; prev: number }>({ cursor: 0, prev: 0 });
  const cursor = activity.data?.cursor ?? 0;
  if (cursor !== seen.current.cursor) seen.current = { cursor, prev: seen.current.cursor };
  const freshFrom = seen.current.prev;

  const rows = shownActivity(activity.data?.items ?? []);
  const workers = [...new Set(rows.map((a) => a.worker))].sort((a, b) => whoRank(a) - whoRank(b) || a.localeCompare(b));
  const whoNow = who !== null && workers.includes(who) ? who : null;
  const shown = (whoNow ? rows.filter((a) => a.worker === whoNow) : rows).slice().reverse();

  let body: ReactNode = <LoadingRow />;
  if (activity.error) body = <RunReadError resource="활동" error={activity.error} onRetry={activity.reload} />;
  else if (activity.data)
    body = (
      <>
        {workers.length > 1 ? (
          // biome-ignore lint/a11y/useSemanticElements: 다른 목록과 같은 거르기 버튼 묶음(fieldset 이면 한 줄 모양이 깨짐)
          <div className={s.filters} role="group" aria-label="주체로 거르기">
            <button type="button" className={s.fchip} aria-pressed={!whoNow} onClick={() => setWho(null)}>
              전체
              <span className={s.c}>{rows.length}</span>
            </button>
            {workers.map((w) => (
              <button
                key={w}
                type="button"
                className={s.fchip}
                aria-pressed={whoNow === w}
                onClick={() => setWho(whoNow === w ? null : w)}
              >
                {whoText(w)}
                <span className={s.c}>{rows.filter((a) => a.worker === w).length}</span>
              </button>
            ))}
          </div>
        ) : null}
        {shown.length ? (
          <ul className={s["act-list"]}>
            {shown.map((row) => (
              <ActivityRow key={row.seq} row={row} fresh={freshFrom > 0 && row.seq > freshFrom} />
            ))}
          </ul>
        ) : (
          <p className={s.empty}>아직 활동이 없습니다.</p>
        )}
        {!activity.data.caughtUp ? <p className={s.help}>이전 활동을 이어 조회하는 중입니다.</p> : null}
      </>
    );
  return (
    <section className={s.sec} aria-label="에이전트 활동">
      <div className={s.sh}>
        <div className={s["sh-t"]}>
          <h2>에이전트 활동</h2>
          {activity.data && !activity.error ? <span className={s.n}>{`최근 ${rows.length}줄`}</span> : null}
        </div>
        {enabled && !activity.error ? (
          <span className={s["act-live"]}>
            <i className={s["act-dot"]} aria-hidden="true" />
            실시간
          </span>
        ) : null}
      </div>
      {body}
    </section>
  );
}
