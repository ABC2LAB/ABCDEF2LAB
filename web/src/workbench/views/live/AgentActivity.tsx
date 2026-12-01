"use client";

// 점검 진행 화면의 '에이전트 활동'(사용자 12/01, 이동찬 승인): 지금 계획 · 작업자가 무엇을 하는지 본다.
// 서버 공개 활동(계약 docs/contracts/public-activity.md)이 주는 종류 · 도구 이름 · 한 줄 요약만 쓴다 — 상세 원문은 없다.
// 모든 줄이 한꺼번에 흐르면 눈이 아파(사용자 12/01) 왼쪽에 세션 목록(계획 · 작업마다 하나), 오른쪽에 고른 세션의 기록만
// 둔다. 고른 세션은 새 줄이 아래로 이어진다. 점검 중에만 읽힌다(끝나면 제품 서버가 활동 조회를 닫는다, 403).

import { type ReactNode, useEffect, useRef, useState } from "react";

import { cx } from "../../lib/cx";
import type { LiveActivity } from "../../live/api";
import { ACTIVITY_KIND_LABEL, clockOf } from "../../live/map";
import { LoadingRow } from "../../live/parts";
import { useActivityTail } from "../../live/useActivityTail";
import { Icon } from "../../ui/icons";
import s from "../../workbench.module.css";
import { RunReadError } from "./runRows";

/** 새 줄을 받아 오는 간격(ms)과 화면에 남기는 최근 줄 수(세션 목록을 만들려면 한 줄 목록보다 넉넉해야 한다) */
export const ACTIVITY_POLL_MS = 2000;
export const ACTIVITY_KEEP = 2000;
/** 기록 칸 바닥에서 이만큼(px) 안에 있으면 새 줄이 올 때 바닥을 따라간다(위로 올려 읽는 중이면 그대로 둔다) */
const FOLLOW_SLACK_PX = 48;

/** 주체 이름: 계획 · 주 에이전트 · 시스템 · 작업자 N(엔진 work#N). 그 밖은 서버가 worker 로 접어 준다 */
export function whoText(worker: string): string {
  if (worker === "planner") return "계획";
  if (worker === "mainagent") return "주 에이전트";
  if (worker === "system") return "시스템";
  const n = /^work#([1-9][0-9]{0,3})$/.exec(worker)?.[1];
  return n ? `작업자 ${n}` : "작업자";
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

/**
 * 세션 하나: 계획 · 주 에이전트 · 시스템은 주체마다, 작업자는 의도(계획 항목)마다 하나(의도 번호가 없으면 작업자 이름마다).
 * state: 그 세션의 마지막 '결과' 줄이 있으면 끝남(done · 오류면 error), 없으면 진행 중(run). 계획 · 시스템은 끝이 없다(none).
 */
export type ActivitySession = {
  key: string;
  /** 목록 이름: 계획 제목(받았으면) · 없으면 '의도 #n' · 주체 이름 */
  label: string;
  /** 의도 번호(작업 세션만) */
  intent: string | null;
  /** 작업 세션을 맡은 주체 이름(작업자 N) */
  who: string | null;
  state: "run" | "done" | "error" | "none";
  rows: LiveActivity[];
  /** 마지막 줄 순번(목록 순서 · 새 활동 표시) */
  last: number;
};

const FIXED_ORDER = ["planner", "mainagent", "system"];

/** 활동 줄을 세션으로 묶는다. 계획 · 주 에이전트 · 시스템이 먼저, 작업 세션은 최근에 움직인 것이 위 */
export function sessionsOf(
  rows: readonly LiveActivity[],
  titleOf?: (intent: string) => string | undefined,
): ActivitySession[] {
  const byKey = new Map<string, ActivitySession>();
  for (const row of shownActivity(rows)) {
    const fixed = FIXED_ORDER.includes(row.worker);
    let key = `worker:${row.worker}`;
    if (fixed) key = row.worker;
    else if (row.intent_id) key = `intent:${row.intent_id}`;
    let sess = byKey.get(key);
    if (!sess) {
      const intent = !fixed && row.intent_id ? row.intent_id : null;
      sess = {
        key,
        label: intent ? titleOf?.(intent)?.trim() || `의도 #${intent}` : whoText(row.worker),
        intent,
        who: fixed ? null : whoText(row.worker),
        state: fixed ? "none" : "run",
        rows: [],
        last: 0,
      };
      byKey.set(key, sess);
    }
    sess.rows.push(row);
    sess.last = Math.max(sess.last, row.seq);
    if (!fixed) {
      sess.who = whoText(row.worker);
      if (row.kind === "result") sess.state = row.is_error ? "error" : "done";
      // 결과 뒤에 다시 움직이면(이어서 실행) 진행 중으로 본다
      else if (sess.state !== "run") sess.state = "run";
    }
  }
  const all = [...byKey.values()];
  const fixedFirst = FIXED_ORDER.flatMap((k) => all.filter((x) => x.key === k));
  const work = all.filter((x) => !FIXED_ORDER.includes(x.key)).sort((a, b) => b.last - a.last);
  return [...fixedFirst, ...work];
}

const STATE_TEXT: Readonly<Record<ActivitySession["state"], string>> = {
  run: "진행 중",
  done: "끝남",
  error: "오류로 끝남",
  none: "",
};

function StateMark({ state }: { state: ActivitySession["state"] }) {
  if (state === "none") return <span className={s["act-st"]} aria-hidden="true" />;
  return (
    <span
      className={cx(s["act-st"], s[`act-st-${state}`])}
      role="img"
      aria-label={STATE_TEXT[state]}
      title={STATE_TEXT[state]}
    >
      {state === "done" ? <Icon name="check" /> : null}
      {state === "error" ? <Icon name="x" /> : null}
    </span>
  );
}

function SessionItem({ sess, on, onPick }: { sess: ActivitySession; on: boolean; onPick: () => void }) {
  return (
    <li>
      <button type="button" className={s["act-item"]} aria-current={on ? "true" : undefined} onClick={onPick}>
        <StateMark state={sess.state} />
        {sess.intent ? <span className={s["act-no"]}>{`#${sess.intent}`}</span> : null}
        <span className={s["act-name"]} title={sess.label}>
          {sess.label}
        </span>
      </button>
    </li>
  );
}

function LogRow({ row, fresh }: { row: LiveActivity; fresh: boolean }) {
  const text = summaryText(row);
  return (
    <li className={cx(s["act-row"], fresh && s.fresh)}>
      <span className={s["act-t"]}>{clockOf(row.ts) || `#${row.seq}`}</span>
      <span className={cx(s.tag, s[KIND_TONE[row.kind] ?? "out"])}>{ACTIVITY_KIND_LABEL[row.kind] ?? "기록"}</span>
      <span className={s["act-sum"]}>
        {row.is_error ? <b className={s["act-err"]}>오류</b> : null}
        {row.tool ? <code className={s["act-tool"]}>{row.tool}</code> : null}
        {text ? <span className={cx(row.summary_withheld && s["act-held"])}>{text}</span> : null}
      </span>
    </li>
  );
}

/** 고른 세션의 기록: 오래된 줄이 위, 새 줄이 아래로 이어진다. 바닥을 보고 있으면 따라 내려간다 */
function SessionLog({ sess, freshFrom }: { sess: ActivitySession; freshFrom: number }) {
  const box = useRef<HTMLUListElement>(null);
  const follow = useRef(true);
  const count = sess.rows.length;
  // biome-ignore lint/correctness/useExhaustiveDependencies: 줄 수 · 세션이 바뀔 때만 바닥을 따라간다
  useEffect(() => {
    const el = box.current;
    if (el && follow.current) el.scrollTop = el.scrollHeight;
  }, [count, sess.key]);
  return (
    <div className={s["act-pane"]}>
      <div className={s["act-ph"]}>
        <b title={sess.label}>{sess.label}</b>
        <span>
          {[sess.intent ? `의도 #${sess.intent}` : null, sess.who, STATE_TEXT[sess.state] || null]
            .filter(Boolean)
            .join(" · ")}
        </span>
      </div>
      <ul
        className={s["act-log"]}
        ref={box}
        aria-label={`${sess.label} 기록`}
        onScroll={(e) => {
          const el = e.currentTarget;
          follow.current = el.scrollHeight - el.scrollTop - el.clientHeight <= FOLLOW_SLACK_PX;
        }}
      >
        {sess.rows.map((row) => (
          <LogRow key={row.seq} row={row} fresh={freshFrom > 0 && row.seq > freshFrom} />
        ))}
      </ul>
    </div>
  );
}

/**
 * 새 task 결속마다 커서를 새로 만든다(key). titleOf = 의도 번호 → 계획 제목(탐색 흐름이 있는 점검만 받는다).
 * 처음엔 가장 최근에 움직인 작업 세션(없으면 첫 세션)을 고르고, 그 뒤로는 사용자가 고른 세션에 머문다.
 */
export function AgentActivity({
  taskId,
  enabled,
  titleOf,
}: {
  taskId: string | null;
  enabled: boolean;
  titleOf?: (intent: string) => string | undefined;
}) {
  const activity = useActivityTail(taskId, { enabled, intervalMs: ACTIVITY_POLL_MS, keep: ACTIVITY_KEEP });
  const [picked, setPicked] = useState<string | null>(null);
  // 방금 들어온 줄만 잠깐 강조한다: 앞 조회의 커서보다 큰 순번(첫 조회는 강조하지 않음)
  const seen = useRef<{ cursor: number; prev: number }>({ cursor: 0, prev: 0 });
  const cursor = activity.data?.cursor ?? 0;
  if (cursor !== seen.current.cursor) seen.current = { cursor, prev: seen.current.cursor };
  const freshFrom = seen.current.prev;

  const sessions = sessionsOf(activity.data?.items ?? [], titleOf);
  const work = sessions.filter((x) => x.intent !== null || x.key.startsWith("worker:"));
  const fixed = sessions.filter((x) => !work.includes(x));
  const current = sessions.find((x) => x.key === picked) ?? work[0] ?? sessions[0] ?? null;

  let body: ReactNode = <LoadingRow />;
  if (activity.error) body = <RunReadError resource="활동" error={activity.error} onRetry={activity.reload} />;
  else if (activity.data)
    body = (
      <>
        {current ? (
          <div className={s["act-box"]}>
            <nav className={s["act-side"]} aria-label="세션 목록">
              {fixed.length ? (
                <ul>
                  {fixed.map((x) => (
                    <SessionItem key={x.key} sess={x} on={x === current} onPick={() => setPicked(x.key)} />
                  ))}
                </ul>
              ) : null}
              {work.length ? (
                <>
                  <p className={s["act-grp"]}>{`작업 ${work.length}`}</p>
                  <ul>
                    {work.map((x) => (
                      <SessionItem key={x.key} sess={x} on={x === current} onPick={() => setPicked(x.key)} />
                    ))}
                  </ul>
                </>
              ) : null}
            </nav>
            <SessionLog key={current.key} sess={current} freshFrom={freshFrom} />
          </div>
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
