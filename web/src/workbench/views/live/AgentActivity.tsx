"use client";

// 점검 진행 화면의 '에이전트 활동'(사용자 12/01, 이동찬 승인): 지금 계획 · 작업자가 무엇을 하는지 본다.
// 서버 공개 활동(계약 docs/contracts/public-activity.md)이 주는 종류 · 도구 이름 · 한 줄 요약만 쓴다 — 상세 원문은 없다.
// 모든 줄이 한꺼번에 흐르면 눈이 아파(사용자 12/01) 왼쪽에 세션 목록(계획 · 작업마다 하나), 오른쪽에 고른 세션의 기록만
// 둔다. 점검 중에는 2초마다 이어 받아 새 줄이 아래로 이어지고(AgentActivity), 끝난 점검은 보고서 [에이전트 활동] 탭에서
// 저장된 기록을 한 번 읽어 같은 모양으로 본다(SavedAgentActivity, 사용자 12/01).

import { useEffect, useLayoutEffect, useRef, useState } from "react";

import { ApiError } from "@/lib/diagnosis/api";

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
/** 끝난 점검의 저장 기록: 한 번에 이어 읽는 최대 쪽 수(쪽당 500줄). 더 길면 [이어 읽기]로 그 뒤를 붙인다 */
export const SAVED_ACTIVITY_PAGES = 10;
/** 저장 기록은 처음부터 다시 보는 자료라 앞 줄을 버리지 않는다(점검 중 칸만 최근 줄로 자른다) */
const SAVED_ACTIVITY_KEEP = Number.POSITIVE_INFINITY;
/** 기록 칸 바닥에서 이만큼(px) 안에 있으면 새 줄이 올 때 바닥을 따라간다(위로 올려 읽는 중이면 그대로 둔다) */
const FOLLOW_SLACK_PX = 48;

/** 주체 이름: 계획 · 주 에이전트 · 시스템 · 작업자 N(엔진 work#N). 그 밖은 서버가 worker 로 접어 준다 */
export function whoText(worker: string): string {
  if (worker === "planner") return "계획";
  if (worker === "mainagent") return "주 에이전트";
  if (worker === "system") return "시스템";
  // 점검 맨 앞에서 경로를 찾는 에이전트(엔진 이름 exploration). 워커가 아니다
  if (worker === "exploration") return "자산 탐색";
  const n = /^work#([1-9][0-9]{0,3})$/.exec(worker)?.[1];
  return n ? `작업자 ${n}` : "작업자";
}

/** 종류 딱지 색: 도구 호출 = 강조, 결과 = 초록, 나머지는 회색 */
const KIND_TONE: Readonly<Record<string, string>> = { tool_use: "lg", result: "in" };

/** 화면에 줄로 그리는 활동(토큰 사용량 행은 내용이 없어 뺀다) */
export const shownActivity = (rows: readonly LiveActivity[]): LiveActivity[] => rows.filter((a) => a.kind !== "usage");

/**
 * 줄에 보일 도구 이름: 도구 호출 · 도구 결과 줄에만 둔다. 엔진은 작업 지시(e2_prompt) · 전송 통제(e2_execution) 줄에도
 * 내부 표식 `E2HTTP` 를 도구 칸에 싣는데, 워커가 부른 도구가 아니고 종류 딱지가 이미 같은 말을 한다.
 */
export const shownTool = (row: LiveActivity): string =>
  row.kind === "tool_use" || row.kind === "tool_result" ? row.tool : "";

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
  /**
   * 화면에 보이는 작업 번호(1부터): 계획 목록에서의 순서. 서버의 의도 번호(#83 같은 DB 번호)는 1부터 시작하지 않고 건너뛰며,
   * 작업자 자리(work#N)는 작업마다 돌려 써서 바뀐다 — 계획 순서는 한 번 정해지면 안 바뀐다(사용자 12/02). 계획 목록에서 못
   * 찾으면 null(그때는 의도 번호를 그대로 보인다)
   */
  no: number | null;
  /** 작업 세션을 맡은 주체 이름(작업자 N) */
  who: string | null;
  state: "run" | "done" | "error" | "none";
  rows: LiveActivity[];
  /** 마지막 줄 순번(목록 순서 · 새 활동 표시) */
  last: number;
};

const FIXED_ORDER = ["planner", "mainagent", "system"];

/**
 * 활동 줄을 세션으로 묶는다. 순서는 고정이다(사용자 12/02 — 최근에 움직인 것이 위로 오면 줄이 계속 자리를 바꾼다):
 * 계획 · 주 에이전트 · 시스템 → 계획 항목에 묶이지 않은 세션(자산 탐색 등) → 작업 세션은 번호 순(#1, #2 …, 계획 순서를
 * 모르면 의도 번호 순으로 그 뒤)
 */
export function sessionsOf(
  rows: readonly LiveActivity[],
  titleOf?: (intent: string) => string | undefined,
  noOf?: (intent: string) => number | undefined,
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
        no: intent ? (noOf?.(intent) ?? null) : null,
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
  const rest = all.filter((x) => !FIXED_ORDER.includes(x.key));
  const loose = rest.filter((x) => x.intent === null).sort((a, b) => a.key.localeCompare(b.key));
  const rank = (x: ActivitySession) => x.no ?? Number.POSITIVE_INFINITY;
  const work = rest
    .filter((x) => x.intent !== null)
    .sort((a, b) => rank(a) - rank(b) || Number(a.intent) - Number(b.intent));
  return [...fixedFirst, ...loose, ...work];
}

const STATE_TEXT: Readonly<Record<ActivitySession["state"], string>> = {
  run: "진행 중",
  done: "끝남",
  error: "오류로 끝남",
  none: "",
};
/** 끝난 점검에서 결과 줄 없이 멈춘 세션은 '진행 중'이 아니다(점검이 그 전에 끝났다) */
const CUT_TEXT = "결과 없이 끝남";
const stateText = (state: ActivitySession["state"], live: boolean) =>
  !live && state === "run" ? CUT_TEXT : STATE_TEXT[state];

function StateMark({ state, live }: { state: ActivitySession["state"]; live: boolean }) {
  if (state === "none") return <span className={s["act-st"]} aria-hidden="true" />;
  const text = stateText(state, live);
  return (
    <span
      className={cx(s["act-st"], s[`act-st-${state}`], !live && state === "run" && s["act-st-cut"])}
      role="img"
      aria-label={text}
      title={text}
    >
      {state === "done" ? <Icon name="check" /> : null}
      {state === "error" ? <Icon name="x" /> : null}
    </span>
  );
}

function SessionItem({
  sess,
  on,
  live,
  onPick,
}: {
  sess: ActivitySession;
  on: boolean;
  live: boolean;
  onPick: () => void;
}) {
  return (
    <li>
      <button type="button" className={s["act-item"]} aria-current={on ? "true" : undefined} onClick={onPick}>
        <StateMark state={sess.state} live={live} />
        {sess.intent ? (
          <span className={s["act-no"]} title={sess.no === null ? undefined : `계획 항목 #${sess.intent}`}>
            {`#${sess.no ?? sess.intent}`}
          </span>
        ) : null}
        <span className={s["act-name"]} title={sess.label}>
          {sess.label}
        </span>
      </button>
    </li>
  );
}

/** 한 줄로 접어 두는 종류: 도구 호출 · 도구 결과(명령 · 출력이 길어 기록을 밀어낸다, 사용자 12/03) */
const FOLD_KINDS: readonly string[] = ["tool_use", "tool_result"];
/** 글이 칸보다 긴지 볼 때의 여유(px) — 소수점 폭 차이로 '넘침'이 되지 않게 */
const CLIP_SLACK_PX = 1;

/**
 * 기록 한 줄. 도구 호출 · 도구 결과는 앞부분 한 줄만 보이고, 누르면 그 자리에서 아래로 전체가 펼쳐진다(다시 누르면 접힘).
 * 글이 칸보다 길 때만 펼침 표시(∨)를 둔다 — 짧은 줄은 눌러도 달라지는 게 없어서. 다른 종류의 줄은 지금처럼 다 보인다.
 */
export function ActivityLogRow({ row, fresh }: { row: LiveActivity; fresh: boolean }) {
  const text = summaryText(row);
  const tool = shownTool(row);
  const foldable = FOLD_KINDS.includes(row.kind) && !!text;
  const [open, setOpen] = useState(false);
  const [clipped, setClipped] = useState(false);
  const line = useRef<HTMLSpanElement>(null);
  // biome-ignore lint/correctness/useExhaustiveDependencies: 글이 바뀌거나 접을 때 다시 잰다
  useLayoutEffect(() => {
    const el = line.current;
    if (el && !open) setClipped(el.scrollWidth > el.clientWidth + CLIP_SLACK_PX);
  }, [text, open]);
  const body = (
    <>
      {row.is_error ? <b className={s["act-err"]}>오류</b> : null}
      {tool ? <code className={s["act-tool"]}>{tool}</code> : null}
      {text ? <span className={cx(row.summary_withheld && s["act-held"])}>{text}</span> : null}
    </>
  );
  return (
    <li className={cx(s["act-row"], fresh && s.fresh)}>
      <span className={s["act-t"]}>{clockOf(row.ts) || `#${row.seq}`}</span>
      <span className={cx(s.tag, s[KIND_TONE[row.kind] ?? "out"])}>{ACTIVITY_KIND_LABEL[row.kind] ?? "기록"}</span>
      {foldable ? (
        <button
          type="button"
          className={cx(s["act-sum"], s["act-fold"], open && s.open)}
          aria-expanded={open}
          title={open ? "눌러서 접기" : "눌러서 전체 보기"}
          onClick={() => setOpen((v) => !v)}
        >
          <span className={s["act-fold-t"]} ref={line}>
            {body}
          </span>
          {clipped || open ? <Icon name="chev" className={s["act-fold-c"]} /> : null}
        </button>
      ) : (
        <span className={s["act-sum"]}>{body}</span>
      )}
    </li>
  );
}

/**
 * 고른 세션의 기록: 오래된 줄이 위, 새 줄이 아래. 점검 중에는 바닥을 보고 있으면 새 줄을 따라 내려가고,
 * 끝난 점검의 저장 기록은 처음부터 읽게 맨 위에 둔다.
 */
function SessionLog({ sess, freshFrom, live }: { sess: ActivitySession; freshFrom: number; live: boolean }) {
  const box = useRef<HTMLUListElement>(null);
  const follow = useRef(true);
  const count = sess.rows.length;
  // biome-ignore lint/correctness/useExhaustiveDependencies: 줄 수 · 세션이 바뀔 때만 바닥을 따라간다
  useEffect(() => {
    const el = box.current;
    if (el && live && follow.current) el.scrollTop = el.scrollHeight;
  }, [count, sess.key, live]);
  return (
    <div className={s["act-pane"]}>
      <div className={s["act-ph"]}>
        <b title={sess.label}>{sess.label}</b>
        <span>
          {[sess.intent ? `의도 #${sess.intent}` : null, sess.who, stateText(sess.state, live) || null]
            .filter(Boolean)
            .join(" / ")}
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
          <ActivityLogRow key={row.seq} row={row} fresh={freshFrom > 0 && row.seq > freshFrom} />
        ))}
      </ul>
    </div>
  );
}

type ActivityProps = {
  taskId: string | null;
  enabled: boolean;
  /** 의도 번호 → 계획 제목(탐색 흐름이 있는 점검만 받는다) */
  titleOf?: (intent: string) => string | undefined;
  /** 작업의 계획 순서(1부터). 줄 앞 번호로 쓴다 — 없으면 서버 의도 번호 */
  noOf?: (intent: string) => number | undefined;
};

/**
 * 세션 목록 + 고른 세션 기록. live = 점검 중(2초마다 이어 받음), 아니면 끝난 점검의 저장 기록(한 번 읽음).
 * 처음엔 가장 최근에 움직인 작업 세션(없으면 첫 세션)을 고르고, 그 뒤로는 사용자가 고른 세션에 머문다. 목록 순서는
 * 고정이라 '가장 최근'은 목록 맨 위가 아니라 마지막 줄 순번으로 찾는다.
 */
/**
 * 붙잡아 둘 세션 고르기: 이미 고른 세션이 지금 목록에 있으면 그대로 두고(사용자가 방금 누른 것을 덮지 않는다), 없으면(아직 안
 * 골랐거나 고른 세션이 최근 기록 창에서 밀려남) 지금 보이는 기본 세션으로.
 */
export function keepPick(now: string | null, shown: ReadonlySet<string>, fallback: string): string {
  return now !== null && shown.has(now) ? now : fallback;
}

function ActivityBody({ taskId, enabled, titleOf, noOf, live }: ActivityProps & { live: boolean }) {
  const activity = useActivityTail(
    taskId,
    live
      ? { enabled, intervalMs: ACTIVITY_POLL_MS, keep: ACTIVITY_KEEP }
      : { enabled, intervalMs: 0, keep: SAVED_ACTIVITY_KEEP, maxPages: SAVED_ACTIVITY_PAGES },
  );
  const [picked, setPicked] = useState<string | null>(null);
  // 방금 들어온 줄만 잠깐 강조한다: 앞 조회의 커서보다 큰 순번(첫 조회 · 저장 기록은 강조하지 않음)
  const seen = useRef<{ cursor: number; prev: number }>({ cursor: 0, prev: 0 });
  const cursor = activity.data?.cursor ?? 0;
  if (cursor !== seen.current.cursor) seen.current = { cursor, prev: seen.current.cursor };
  const freshFrom = live ? seen.current.prev : 0;

  const sessions = sessionsOf(activity.data?.items ?? [], titleOf, noOf);
  const work = sessions.filter((x) => x.intent !== null || x.key.startsWith("worker:"));
  const fixed = sessions.filter((x) => !work.includes(x));
  const latest = work.reduce<ActivitySession | null>((top, x) => (top && top.last >= x.last ? top : x), null);
  const current = sessions.find((x) => x.key === picked) ?? latest ?? sessions[0] ?? null;
  // 처음 보인 세션을 고른 것으로 붙잡아 둔다. 안 그러면 점검 중 2초 조회마다 가장 최근에 움직인 작업(work[0])을 따라
  // 오른쪽 기록이 세션 사이를 옮겨 다니고 읽던 자리도 잃는다(#1044 이경준 P2). 고른 세션이 최근 기록 창(ACTIVITY_KEEP)에서
  // 밀려나 사라졌을 때도 그때 보이는 세션으로 다시 붙잡는다.
  const currentKey = current?.key ?? null;
  const pickedShown = picked !== null && sessions.some((x) => x.key === picked);
  // 지금 보이는 세션 키(아래 효과의 갱신 함수가 그리기 뒤에 읽는다)
  const shownKeys = useRef<ReadonlySet<string>>(new Set());
  shownKeys.current = new Set(sessions.map((x) => x.key));
  useEffect(() => {
    if (pickedShown || currentKey === null) return;
    // 이 효과가 돌기 전에 사용자가 이미 세션을 골랐으면(목록이 뜨자마자 누름) 그 선택을 덮지 않는다 — 효과는 그리기 뒤에
    // 따로 돌아, 그 사이의 누름이 먼저 반영될 수 있다(2026-12-02 CI 에서 시험이 한 번 실패: 누른 세션 대신 기본 세션이 보임)
    setPicked((now) => keepPick(now, shownKeys.current, currentKey));
  }, [pickedShown, currentKey]);

  if (activity.error) {
    // 끝난 점검의 저장 활동 조회가 없는 서버(이 기능 전 판)는 403 으로 닫혀 있다 — 권한 문제처럼 보이지 않게 따로 말한다
    if (!live && activity.error instanceof ApiError && activity.error.status === 403)
      return <p className={s.empty}>이 서버는 완료된 점검의 활동 기록을 주지 않습니다.</p>;
    return <RunReadError resource="활동" error={activity.error} onRetry={activity.reload} />;
  }
  if (!activity.data) return <LoadingRow />;
  const pick = (x: ActivitySession) => (
    <SessionItem key={x.key} sess={x} on={x === current} live={live} onPick={() => setPicked(x.key)} />
  );
  return (
    <>
      {current ? (
        <div className={s["act-box"]}>
          <nav className={s["act-side"]} aria-label="세션 목록">
            {fixed.length ? <ul>{fixed.map(pick)}</ul> : null}
            {work.length ? (
              <>
                <p className={s["act-grp"]}>{`작업 ${work.length}`}</p>
                <ul>{work.map(pick)}</ul>
              </>
            ) : null}
          </nav>
          <SessionLog key={current.key} sess={current} freshFrom={freshFrom} live={live} />
        </div>
      ) : (
        <p className={s.empty}>{live ? "아직 활동이 없습니다." : "저장된 활동이 없습니다."}</p>
      )}
      {!activity.data.caughtUp && live ? <p className={s.help}>이전 활동을 이어 조회하는 중입니다.</p> : null}
      {!activity.data.caughtUp && !live ? (
        <p className={s.help}>
          기록이 많아 앞부분만 읽었습니다.{" "}
          <button type="button" className={cx(s.btn, s.sm)} onClick={activity.reload}>
            이어 읽기
          </button>
        </p>
      ) : null}
    </>
  );
}

/** 점검 진행 화면의 칸. 새 task 결속마다 커서를 새로 만든다(key) */
export function AgentActivity(props: ActivityProps) {
  return (
    <section className={s.sec} aria-label="에이전트 활동">
      <div className={s.sh}>
        <div className={s["sh-t"]}>
          <h2>에이전트 활동</h2>
        </div>
        {props.enabled ? (
          <span className={s["act-live"]}>
            <i className={s["act-dot"]} aria-hidden="true" />
            실시간
          </span>
        ) : null}
      </div>
      <ActivityBody {...props} live />
    </section>
  );
}

/** 보고서 [에이전트 활동] 탭: 끝난 점검의 저장 기록(저장 보고서 조회가 같은 경로로 준다, 계약 public-activity §끝난 회차) */
export function SavedAgentActivity(props: ActivityProps) {
  return <ActivityBody {...props} live={false} />;
}
