"use client";

import { Fragment, type ReactNode, useEffect, useState } from "react";

import { ApiError } from "@/lib/diagnosis/api";
import { endedURLRun } from "@/lib/diagnosis/diagnosis-runs";
import {
  type DecisionClass,
  decisionClass,
  type E2Attempt,
  type E2Counts,
  type E2Flow,
  e2PathPlaceholderText,
  getE2Flow,
  mergeE2Flow,
  REASON_LABEL,
} from "@/lib/diagnosis/e2flow";

import { cx } from "../../lib/cx";
import { fetchRequestApprovals } from "../../live/api";
import { clockOf } from "../../live/map";
import { useUrl } from "../../live/urlDiagnosis";
import { usePoll } from "../../live/usePoll";
import { useShell } from "../../shell";
import { HelpTip, InspHead, Isec, Kv, PaneToggle } from "../../ui/parts";
import s from "../../workbench.module.css";
import { useSavedApprovals } from "./savedApprovals";
import { BackButton, UrlHead } from "./urlParts";
import { Pth } from "./workflowViews";

/**
 * 결과 딱지(사용자 12/15 가독성): 전송 통제 결과에 승인 기록을 붙여 한 낱말로. 사용자가 승인해서 나간 쓰기는 '승인 후 보냄',
 * 승인 요청에서 거부한 요청은 '사용자 거부', 승인 없이 정책에 걸린 요청은 '자동 차단'. 승인 기록을 못 읽으면 둘을 가를 수
 * 없어 '막음'으로만 쓴다(사용자 거부를 자동 차단으로 적지 않게)
 */
type Kind =
  | "sent"
  | "sentOk"
  | "auto"
  | "blocked"
  | "userDenied"
  | "expired"
  | "cancelled"
  | "waiting"
  | "failed"
  | "unknown";
const KIND_LABEL: Record<Kind, string> = {
  sent: "보냄",
  sentOk: "승인 후 보냄",
  auto: "자동 차단",
  blocked: "막음",
  userDenied: "사용자 거부",
  expired: "승인 만료",
  cancelled: "승인 취소",
  waiting: "승인 대기",
  failed: "보내지 못함",
  unknown: "결과 불명",
};
/** 딱지 색: 보냄 파랑, 막음 초록(막아야 할 것을 막음, 대시보드 원과 같은 뜻), 사용자 거부 빨강(승인 요청 화면 '거부'와 같은 색) */
const KIND_TONE: Record<Kind, string> = {
  sent: "ef-allow",
  sentOk: "ef-allow",
  auto: "ef-deny",
  blocked: "ef-deny",
  userDenied: "deny",
  expired: "ef-unknown",
  cancelled: "ef-unknown",
  waiting: "ap",
  failed: "ef-transient",
  unknown: "ef-unknown",
};
/** 위 숫자 칸 = 거르기. 칸 하나가 결과 묶음 하나(승인 대기는 아직 결과가 없어 '전체'에만) */
type Bucket = "sent" | "blocked" | "unsure";
const BUCKET_OF: Record<Kind, Bucket | null> = {
  sent: "sent",
  sentOk: "sent",
  auto: "blocked",
  blocked: "blocked",
  userDenied: "blocked",
  expired: "blocked",
  cancelled: "blocked",
  waiting: null,
  failed: "unsure",
  unknown: "unsure",
};
const EMPTY_FILTER_TEXT: Record<Bucket, string> = {
  sent: "보낸 요청이 없습니다.",
  blocked: "막은 요청이 없습니다.",
  unsure: "실패한 요청이 없습니다.",
};
type Mark = "pending" | "allowed" | "denied" | "expired" | "cancelled";
const MARK_TEXT: Record<Mark, string> = {
  pending: "대기",
  allowed: "승인",
  denied: "거부",
  expired: "만료",
  cancelled: "취소",
};
/** 전송 통제가 내린 판정(서버 decision) */
const DECISION_TEXT: Record<E2Attempt["decision"], string> = {
  allowed: "통과",
  denied: "막음",
  unsupported: "지원 안 함",
  unknown: "불명",
};
/** 진행 중 점검의 승인 목록을 다시 읽는 간격(전송 기록은 2초, 승인은 그보다 느리게) */
const APPROVAL_RETRY_MS = 4000;

/** 첫 진단 의도 전에는 실행 저널이 없어 서버가 journal "none"(이전 서버는 404 "전송 통제 기록이 아직 없습니다")을 준다 — 실패가 아니라 대기 상태다. */
const PRE_DIAGNOSIS_RETRY_MS = 10000;
const FLOW_RETRY_MS = 2000;

/** 기록이 없을 때 보이는 문장. 끝난 회차는 기록이 더 생기지 않으므로(확정 단계는 E②를 따로 잡지 않음, 계약 §4) 기다린다고 하지 않는다. */
function noRecordText(ended: boolean, bound: boolean, flow: E2Flow | null): string {
  if (!ended) return "진단 요청 전 / 아직 전송 통제 기록이 없습니다. 첫 진단 요청이 나가면 기록이 생깁니다.";
  // 404 = 실행 결속 전(실행 디렉터리 · 정책 없음)에 끝난 회차
  if (!bound) return "실행 결속 전에 끝나 전송 통제 기록이 없습니다.";
  const t = flow?.target_requests;
  const explored = t?.exploration_state === "closed" && t.exploration ? t.exploration : 0;
  return [
    "이 회차는 진단 요청 없이 끝나 전송 통제 기록이 없습니다. 진단을 하지 않았다는 뜻이고, 취약점이 없다는 뜻은 아닙니다.",
    explored ? `탐색 요청 ${explored}건은 전송 통제 밖 탐색 경계로 나갔습니다.` : null,
  ]
    .filter(Boolean)
    .join(" ");
}

export function UrlE2FlowLive() {
  const { goTo, route, openInsp } = useShell();
  const task = useUrl((st) => st.job?.task_id ?? null);
  // 끝난 회차(completed · cancelled · failed)는 저널이 더 생기지 않는다. 기록 없음(none · 404)을 받으면 다시 읽지 않는다.
  // 보는 중에 회차가 끝나면 effect 가 다시 돌아 한 번 더 읽고 멈춘다(그사이 저널이 생겼을 수 있다).
  const ended = useUrl((st) => (st.job ? endedURLRun(st.job) : false));
  // 작업대는 모든 화면을 시작 때 숨긴 채 붙인다. 이 화면이 보일 때만 읽는다(1차 리허설 F5: 안 보이는데도 2초마다 불러
  // 첫 진단 의도 전 404가 수백 건 쌓였다)
  const visible = route === "e2flow";
  const [state, setState] = useState<{ task: string | null; flow: E2Flow | null; failed: boolean; waiting: boolean }>({
    task: null,
    flow: null,
    failed: false,
    waiting: false,
  });
  useEffect(() => {
    if (!task || !visible) return;
    let current = true;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let flow: E2Flow | null = null;
    const controller = new AbortController();
    const poll = async () => {
      try {
        const after = flow?.journal === "verified" ? flow.last_index : undefined;
        const next = await getE2Flow(task, after, controller.signal);
        if (!current) return;
        if (next.more && next.last_index <= (after ?? 0)) throw new Error("invalid_e2_cursor");
        flow = mergeE2Flow(flow, next);
        setState({ task, flow, failed: false, waiting: false });
        // invalid 저널에서는 사건·커서를 지우고 첫 페이지부터 다시 확인한다.
        if (next.more) {
          void poll();
        } else if (next.journal === "none") {
          // 저널 없음(진단 요청 전)은 404 대기와 같은 간격으로 다시 읽는다. 끝난 회차는 멈춘다
          if (!ended) timer = setTimeout(() => void poll(), PRE_DIAGNOSIS_RETRY_MS);
        } else if (!(ended && next.journal === "verified")) {
          // 끝난 회차의 검증된 저널은 더 늘지 않으므로 끝 페이지까지 읽으면 멈춘다(#994 윤재상 P3). invalid 는 지금처럼 다시 확인한다
          timer = setTimeout(() => void poll(), FLOW_RETRY_MS);
        }
      } catch (error) {
        if (current) {
          flow = null;
          const waiting = error instanceof ApiError && error.status === 404;
          setState({ task, flow: null, failed: !waiting, waiting });
          if (!(waiting && ended))
            timer = setTimeout(() => void poll(), waiting ? PRE_DIAGNOSIS_RETRY_MS : FLOW_RETRY_MS);
        }
      }
    };
    void poll();
    return () => {
      current = false;
      controller.abort();
      clearTimeout(timer);
    };
  }, [task, visible, ended]);
  const flow = state.task === task ? state.flow : null;
  const failed = state.task === task && state.failed;
  const waiting = state.task === task && state.waiting;
  const marks = useApprovalMarks(task, ended, visible);
  // 거르기는 점검마다 따로(다른 점검으로 가면 전체부터)
  const [filter, setFilter] = useState<{ task: string | null; only: Bucket | null }>({ task: null, only: null });
  const only = filter.task === task ? filter.only : null;
  const pickFilter = (k: Bucket | null) => setFilter({ task, only: k === only ? null : k });
  // 오른쪽 패널에 보이는 줄. 고른 적이 없거나 거르기로 사라지면 맨 위 줄 — 패널을 빈 채 두지 않는다(탐색 결과 화면과 같이)
  const [pick, setPick] = useState<{ task: string | null; key: string | null }>({ task: null, key: null });
  const groups = flow?.journal === "verified" ? groupsOf(flow, marks) : [];
  const shown = only ? groups.filter((g) => BUCKET_OF[g.kind] === only) : groups;
  const picked = shown.find((g) => pick.task === task && g.key === pick.key) ?? shown[0] ?? null;
  const pickRow = (key: string) => {
    setPick({ task, key });
    openInsp();
  };
  // 요청 없이 끝난 AI 호출은 한 줄로 모아 맨 아래(시간이 없다)
  const idle = flow?.journal === "verified" ? flow.calls.filter((c) => !c.attempts.length) : [];
  return (
    <>
      <UrlHead
        title="전송 통제 흐름"
        crumb="전송 통제 흐름"
        acts={
          <>
            <button className={s.btn} type="button" onClick={() => goTo("controlpolicy")}>
              전송 통제 정책
            </button>
            {/* 점검별 대시보드 '전송 통제' 카드 [흐름 보기]로 오므로 돌아가는 버튼을 둔다(사용자 12/14) */}
            <BackButton to="대시보드" onClick={() => goTo("dashboard")} />
          </>
        }
      />
      {/* 오른쪽 패널은 고른 줄의 실제 기록만(사용자 12/15 '실제로 받는 데이터만') */}
      <div className={s.vb}>
        <div className={s.vm}>
          {!task ? <p className={s.empty}>실제 진단 작업을 선택하세요.</p> : null}
          {task && !flow && !failed && !waiting ? <p className={s.empty}>불러오는 중…</p> : null}
          {waiting || flow?.journal === "none" ? (
            <p className={s.empty} role="status">
              {noRecordText(ended, !waiting, flow)}
            </p>
          ) : null}
          {failed ? (
            <p className={s.empty} role="alert">
              전송 통제 흐름을 확인하지 못했습니다. 이전 기록은 보이지 않습니다.
            </p>
          ) : null}
          {flow?.journal === "invalid" ? (
            <p className={s.note} role="alert">
              전송 기록 검증 실패: 기록과 수를 보이지 않습니다.
            </p>
          ) : null}
          {flow?.journal === "verified" ? (
            <>
              {/* 숫자 칸 넷이 곧 거르기 버튼(사용자 12/15 가독성 — 수와 거르기를 따로 두지 않음). 누른 칸을 다시 누르면 전체 */}
              <section aria-label="전송 통제 요약">
                <SummaryCells counts={flow.counts} only={only} onPick={pickFilter} />
                {flow.model_writes && (flow.model_writes.responded_2xx > 0 || flow.model_writes.unverified > 0) ? (
                  <p className={cx(s.note, s.warn, s["ef-warn"])} role="note">
                    데이터를 바꾸는 요청 2xx 응답 {flow.model_writes.responded_2xx}건 / 결과 확인 필요{" "}
                    {flow.model_writes.unverified}건. 다음 점검 전에 대상 상태를 확인하세요.
                  </p>
                ) : null}
              </section>
              {/* 같은 메서드 / 경로 / 결과 / 응답 코드는 한 줄로 묶고 횟수를 적는다. 최근 것이 위 */}
              <section className={s.isec} aria-label="요청 기록">
                <h2 className={s.tipline}>
                  요청 기록{" "}
                  <HelpTip label="요청 기록 설명">
                    <Legend />
                  </HelpTip>
                </h2>
                {!groups.length && !idle.length ? (
                  <p className={s.empty}>기록된 요청이 없습니다. 취약점이 없다는 뜻은 아닙니다.</p>
                ) : null}
                {only && !shown.length ? <p className={s.empty}>{EMPTY_FILTER_TEXT[only]}</p> : null}
                {shown.length || (!only && idle.length) ? (
                  <div className={s.log}>
                    <div className={cx(s.lh, s["ef-cols"])}>
                      <span>시간</span>
                      <span>메서드</span>
                      <span>경로</span>
                      {/* 머리 글은 밑 딱지(같은 폭)의 가운데에 맞춘다(사용자 12/15 '위치 맞춰') */}
                      <span className={s["ef-res-h"]}>결과</span>
                      <span className={s["ef-n"]}>횟수</span>
                      <span>응답</span>
                    </div>
                    {shown.map((g) => (
                      <GroupRow key={g.key} g={g} on={g === picked} onPick={() => pickRow(g.key)} />
                    ))}
                    {!only && idle.length ? (
                      <div className={cx(s.lr, s.sys)} title={idle.map((c) => c.call_ref).join(", ")}>
                        <span>—</span>
                        <span>요청 없이 끝난 AI 호출 {idle.length}건</span>
                      </div>
                    ) : null}
                  </div>
                ) : null}
                {flow.omitted_calls ? (
                  <p className={s.help}>
                    오래된 호출 {flow.omitted_calls}개는 목록에서 뺐습니다. 위 숫자에는 들어 있습니다.
                  </p>
                ) : null}
              </section>
            </>
          ) : null}
        </div>
        <aside className={s.vi} aria-label="요청 상세">
          {picked ? <GroupDetail g={picked} /> : <InspHead title="요청 상세" />}
        </aside>
        <PaneToggle />
      </div>
    </>
  );
}

/**
 * 시도 ID → 승인 결과. 진행 중이면 실시간 승인 목록(4초마다), 끝난 점검은 저장 승인 이력(계약 saved-request-approvals). 승인 ID 는
 * 그 요청의 E② 시도 ID 와 같다. 승인 기록이 없는 회차(AI 자동 승인 모드, 저장 이력 404)는 빈 목록, 못 읽으면 null
 */
function useApprovalMarks(task: string | null, ended: boolean, visible: boolean): ReadonlyMap<string, Mark> | null {
  const live = usePoll(() => fetchRequestApprovals(task as string), [task], {
    enabled: visible && !!task && !ended,
    intervalMs: visible && !ended ? APPROVAL_RETRY_MS : 0,
  });
  const saved = useSavedApprovals(ended ? task : null, visible);
  if (ended) {
    if (saved.data) return new Map(saved.data.approvals.map((a) => [a.id, a.state]));
    return saved.error instanceof ApiError && saved.error.status === 404 ? new Map() : null;
  }
  if (!live.data) return null;
  return new Map((live.data.approvals ?? []).map((a) => [a.attempt_id, a.state]));
}

function kindOf(cls: DecisionClass, mark: Mark | undefined, known: boolean): Kind {
  if (cls === "allow") return mark === "allowed" ? "sentOk" : "sent";
  if (cls === "transient") return "failed";
  if (cls === "deny") {
    if (mark === "denied") return "userDenied";
    if (mark === "expired") return "expired";
    if (mark === "cancelled") return "cancelled";
    return known ? "auto" : "blocked";
  }
  return mark === "pending" ? "waiting" : "unknown";
}

/**
 * 결과 칸 옆 짧은 까닭. 보내고 다 받은 요청은 응답 칸의 상태 코드로 충분해 비운다. 정책에 걸려 막은 요청도 비운다 — 딱지로
 * 충분하다(사용자 12/15, '정책 밖(…)' 글 뺌). 승인으로 갈린 결과(사용자 거부 / 만료 / 취소 / 대기)도 딱지가 다 말한다
 */
function whyOf(a: E2Attempt, kind: Kind): string {
  if (kind === "userDenied" || kind === "expired" || kind === "cancelled" || kind === "waiting") return "";
  if (a.stage === "intent") return "보내기 전 판정만 있음";
  if (a.reason === "complete") return a.response_received ? "" : "응답 미확인";
  if (a.reason === "policy_denied") return "";
  if (kind === "sent" || kind === "sentOk") return a.reason === "withheld" ? "응답 잘림 / 보류" : "";
  return REASON_LABEL[a.reason];
}

type Group = {
  key: string;
  last: E2Attempt;
  /** 묶음의 요청 전부(최근 것이 위)와 각 요청의 호출 참조 */
  items: { a: E2Attempt; call: string }[];
  /** 승인 기록(있을 때만) */
  mark?: Mark;
  kind: Kind;
  why: string;
  n: number;
  /** 상태 코드 → 횟수(응답 없는 시도는 세지 않음) */
  codes: Map<number, number>;
  at: number;
  order: number;
};

/**
 * 목록 줄: 메서드 / 경로 / 결과(딱지 + 까닭)가 같은 요청을 한 줄로 묶는다. 줄의 시간과 응답 순서는 묶음의 마지막 요청 기준,
 * 최근 것이 위(자산 탐색 탐색 기록과 같이) — 시간으로 놓고, 같은 시간이거나 시간이 없으면 사건 번호(클수록 나중)로
 */
function groupsOf(flow: E2Flow, marks: ReadonlyMap<string, Mark> | null): Group[] {
  const by = new Map<string, Group>();
  for (const call of flow.calls)
    for (const a of call.attempts) {
      const mark = marks?.get(a.attempt_id);
      const kind = kindOf(decisionClass(a), mark, marks !== null);
      const why = whyOf(a, kind);
      // 응답 코드가 다르면 줄도 따로(사용자 12/15 — 200 과 400 이 한 줄에 붙어 있어 어느 쪽이 몇 번인지 안 보였다)
      const key = [a.method, a.path_pattern, kind, why, a.status_code].join("\n");
      const at = Date.parse(a.at) || 0;
      const g: Group = by.get(key) ?? {
        key,
        last: a,
        items: [],
        kind,
        why,
        n: 0,
        codes: new Map(),
        at,
        order: a.index,
      };
      g.n++;
      g.items.push({ a, call: call.call_ref });
      if (mark) g.mark = mark;
      if (a.status_code) g.codes.set(a.status_code, (g.codes.get(a.status_code) ?? 0) + 1);
      if (at > g.at || (at === g.at && a.index > g.order)) Object.assign(g, { last: a, at, order: a.index });
      by.set(key, g);
    }
  const newest = (x: E2Attempt, y: E2Attempt) => (Date.parse(y.at) || 0) - (Date.parse(x.at) || 0) || y.index - x.index;
  for (const g of by.values()) g.items.sort((x, y) => newest(x.a, y.a));
  return [...by.values()].sort((x, y) => y.at - x.at || y.order - x.order);
}

/**
 * 위 숫자 칸 넷(누르면 거르기): 전체 / 보낸 / 막은 / 결과 불명. 서버 누계(전체 저널)로 센다. 대시보드 전송 통제 원과 같은 셈 —
 * 보낸 요청 = 전체 − 막음(거부 + 미지원) − 결과 불명 / 실패. 막음 + 결과 불명이 전체보다 많으면 맞지 않는 기록이라 보낸 요청을
 * 세지 않는다
 */
function SummaryCells({
  counts: c,
  only,
  onPick,
}: {
  counts: E2Counts;
  only: Bucket | null;
  onPick: (k: Bucket | null) => void;
}) {
  const blocked = c.denied + c.unsupported;
  const unsure = c.unknown + c.transient;
  const mismatch = blocked + unsure > c.attempts;
  const cells: [Bucket | null, string, string, ReactNode, string][] = [
    [null, "efTotal", "전체 요청", c.attempts, ""],
    ["sent", "efSent", "보낸 요청", mismatch ? "—" : c.attempts - blocked - unsure, mismatch ? "수가 맞지 않음" : ""],
    ["blocked", "efBlocked", "막은 요청", blocked, ""],
    // 결과 불명 + 보내지 못함. 칸 이름은 '실패' 하나로(사용자 12/15)
    ["unsure", "efUnsure", "실패", unsure, ""],
  ];
  return (
    // biome-ignore lint/a11y/useSemanticElements: 켜고 끄는 거르기 버튼 묶음 (fieldset 은 폼 입력 묶음이라 맞지 않음)
    <div className={cx(s.meters, s["ef-cells"])} role="group" aria-label="결과로 거르기">
      {cells.map(([k, id, label, v, sub]) => (
        <button className={s.cell} key={id} type="button" aria-pressed={only === k} onClick={() => onPick(k)}>
          <span className={s.k}>{label}</span>
          <span className={s.v} id={id}>
            {v}
          </span>
          {sub ? <span className={s.sub}>{sub}</span> : null}
        </button>
      ))}
    </div>
  );
}

/** (?) 안 딱지 뜻(사용자 12/15 '막음이 뭘 의미하는 거야') */
function Legend() {
  const rows: [Kind, string][] = [
    ["sent", "정책 검사를 통과해 대상에 나가 응답을 받은 요청"],
    ["sentOk", "승인 요청에서 승인해 나간 요청"],
    ["auto", "정책에 걸려 보내기 전에 막은 요청(승인 범위 밖 경로, 승인 안 된 메서드, 삭제나 결제 같은 위험 요청)"],
    ["userDenied", "승인 요청에서 거부해 나가지 않은 요청"],
    ["blocked", "보내기 전에 막은 요청(승인 기록을 못 읽어 자동 차단인지 사용자 거부인지 모를 때)"],
  ];
  return (
    <span className={s["ef-legend"]}>
      {rows.map(([k, t]) => (
        <Fragment key={k}>
          <span className={cx(s.tag, s[KIND_TONE[k]])}>{KIND_LABEL[k]}</span>
          <span>{t}</span>
        </Fragment>
      ))}
      <span className={s["ef-legend-note"]}>
        같은 메서드, 경로, 결과, 응답 코드는 한 줄로 묶고 횟수를 적습니다. 이전 회차 기록은 경로의 값을 가린
        틀(/users/&#123;id&#125;)로 보일 수 있습니다.
      </span>
    </span>
  );
}

function StatusCode({ code }: { code: number }) {
  return <span className={cx(s.sc, s[`s${String(code)[0]}`])}>{code}</span>;
}

/** 응답 칸: 묶음 안의 상태 코드를 많은 순으로 둘까지, 나머지는 '+n'(마우스 올리면 다) */
function Codes({ codes }: { codes: Map<number, number> }) {
  if (!codes.size) return <>—</>;
  const all = [...codes.entries()].sort((x, y) => y[1] - x[1] || x[0] - y[0]);
  const title = all.map(([c, n]) => `${c} ${n}회`).join(", ");
  return (
    <span className={s["ef-codes"]} title={title}>
      {all.slice(0, 2).map(([c]) => (
        <StatusCode key={c} code={c} />
      ))}
      {all.length > 2 ? <span className={s["ef-why"]}>+{all.length - 2}</span> : null}
    </span>
  );
}

function GroupRow({ g, on, onPick }: { g: Group; on: boolean; onPick: () => void }) {
  const a = g.last;
  const hidden = e2PathPlaceholderText(a.path_pattern);
  return (
    <button
      className={cx(s.lr, s["ef-cols"], on && s.on)}
      type="button"
      aria-current={on ? "true" : undefined}
      onClick={onPick}
      data-class={decisionClass(a)}
      data-kind={g.kind}
      data-attempt={a.attempt_id}
    >
      <span className={s.t}>{clockOf(a.at) || "—"}</span>
      <span className={cx(s.m, s[a.method])}>{a.method}</span>
      <span className={s.p}>{hidden ?? <Pth p={a.path_pattern} />}</span>
      <span className={s["ef-res"]}>
        <span className={cx(s.tag, s[KIND_TONE[g.kind]])}>{KIND_LABEL[g.kind]}</span>
        {g.why ? <span className={s["ef-why"]}>{g.why}</span> : null}
      </span>
      <span className={s["ef-n"]}>{g.n}</span>
      <span>
        <Codes codes={g.codes} />
      </span>
    </button>
  );
}

/** 사유(서버 reason). 정책에 걸린 요청은 '정책에 걸림'만 — 목록에서 뺀 '정책 밖(…)' 글을 패널에서도 쓰지 않는다. 응답을 받은 요청은 빈 글 */
function reasonText(a: E2Attempt): string {
  if (a.stage === "intent") return "보내기 전 판정만 있음";
  if (a.reason === "complete") return a.response_received ? "" : "응답 미확인";
  if (a.reason === "policy_denied") return "정책에 걸림";
  return REASON_LABEL[a.reason];
}

/** 응답 코드가 없는 요청의 응답 칸 */
function responseText(a: E2Attempt): string {
  return a.response_received ? "코드 없음" : "응답 없음";
}

/**
 * 오른쪽 패널: 고른 줄(묶음)의 실제 기록만(사용자 12/15). 전송 통제 판정 / 사유 / 승인 / 규칙 / 횟수 / 응답 코드, 그리고 묶음 안
 * 요청 하나하나의 시간 / 시도 ID(응답이 잘렸으면 '잘림'). 처음 / 마지막 시간 줄은 뺐다(사용자 12/15). 설명 문장은 두지 않는다
 */
function GroupDetail({ g }: { g: Group }) {
  const a = g.last;
  const cut = g.items.filter(({ a: t }) => t.response_truncated).length;
  const rows: [string, ReactNode][] = [["판정", DECISION_TEXT[a.decision]]];
  // 보내고 응답을 받은 요청은 사유 줄을 두지 않는다 — 밑 응답 줄의 상태 코드(200 등)가 그 결과다(사용자 12/15 '응답 받음이 뭔 말')
  const why = reasonText(a);
  if (why) rows.push(["사유", why]);
  if (g.mark) rows.push(["승인", MARK_TEXT[g.mark]]);
  if (a.rule_ref) rows.push(["규칙", <code key="rule">{a.rule_ref}</code>]);
  rows.push(["횟수", `${g.n}회`]);
  // 응답: 줄마다 응답 코드가 하나(코드가 다르면 줄이 갈린다). 잘린 응답이 있으면 그 수만 덧붙임. 시간은 밑 요청 목록에
  rows.push([
    "응답",
    a.status_code ? (
      <span key="code">
        <StatusCode code={a.status_code} />
        {cut ? <span className={s["ef-why"]}> 잘림 {cut}회</span> : null}
      </span>
    ) : (
      responseText(a)
    ),
  ]);
  return (
    <>
      <InspHead
        title={
          // 긴 경로(질의 값 등)가 패널 밖으로 나가지 않게 아무 데서나 줄을 바꾼다(사용자 12/15)
          <code className={s["ef-title"]}>
            {a.method} {e2PathPlaceholderText(a.path_pattern) ?? a.path_pattern}
          </code>
        }
        chips={<span className={cx(s.tag, s[KIND_TONE[g.kind]])}>{KIND_LABEL[g.kind]}</span>}
      />
      <Isec>
        <Kv rows={rows} />
      </Isec>
      <Isec t={`요청 ${g.n}회`}>
        <ol className={s["ef-tries"]} aria-label="묶음 안 요청">
          {g.items.map(({ a: t, call }) => (
            <li key={t.attempt_id} title={`호출 ${call}, 시도 ${t.attempt_id}`}>
              <span className={s.t}>{clockOf(t.at) || "—"}</span>
              <span className={s["ef-why"]}>{t.response_truncated ? "잘림" : ""}</span>
              <code>{t.attempt_id.slice(0, 12)}</code>
            </li>
          ))}
        </ol>
      </Isec>
    </>
  );
}
