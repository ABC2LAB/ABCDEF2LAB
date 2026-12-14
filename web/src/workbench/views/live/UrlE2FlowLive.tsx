"use client";

import { type ReactNode, useEffect, useState } from "react";

import { ApiError } from "@/lib/diagnosis/api";
import { endedURLRun } from "@/lib/diagnosis/diagnosis-runs";
import {
  type DecisionClass,
  decisionClass,
  type E2Attempt,
  type E2Call,
  type E2Counts,
  type E2Flow,
  e2PathPlaceholderText,
  getE2Flow,
  mergeE2Flow,
  REASON_LABEL,
} from "@/lib/diagnosis/e2flow";

import { cx } from "../../lib/cx";
import { clockOf, dateTimeOf } from "../../live/map";
import { useUrl } from "../../live/urlDiagnosis";
import { useShell } from "../../shell";
import { CloseInspButton, HelpTip, InspHead, Isec, Kv, PaneToggle } from "../../ui/parts";
import s from "../../workbench.module.css";
import { BackButton, UrlHead } from "./urlParts";
import { Pth } from "./workflowViews";

/**
 * 결과 딱지 이름: 바로 읽히는 말로(사용자 12/15 가독성). 정책을 통과해 나간 요청은 '보냄'으로 써서 사람이 누르는 '승인'과
 * 헷갈리지 않게 한다. 색은 대시보드 전송 통제 원과 같은 뜻(막음 초록, 결과 불명 회색)
 */
const CLASS_LABEL: Record<DecisionClass, string> = {
  allow: "보냄",
  deny: "막음",
  transient: "보내지 못함",
  unknown: "결과 불명",
};
const CLASS_ORDER: readonly DecisionClass[] = ["allow", "deny", "transient", "unknown"];
/** 보냄 / 막음 거르기는 0건이어도 둔다(승인 요청 거르기와 같은 규칙, 사용자 12/15). 나머지는 있을 때만 */
const ALWAYS_FILTER: ReadonlySet<DecisionClass> = new Set(["allow", "deny"]);
const EMPTY_FILTER_TEXT: Record<DecisionClass, string> = {
  allow: "보낸 요청이 없습니다.",
  deny: "막은 요청이 없습니다.",
  transient: "보내지 못한 요청이 없습니다.",
  unknown: "결과 불명 요청이 없습니다.",
};
/** 보내기 전 정책 검사 결과(정책 검사 → 연결 → 요청 → 응답 순서로 읽게) */
const POLICY_TEXT = { allowed: "통과", denied: "막음", unsupported: "지원 안 함", unknown: "불명" };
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
  // 오른쪽 패널에 보이는 요청. 고른 적이 없거나 고른 요청이 목록에서 사라지면(다른 점검 / 검증 실패 / 거르기) 맨 위 요청을
  // 보인다. 패널을 빈 채 두지 않는다(사용자 12/14)
  const [pickId, setPickId] = useState<string | null>(null);
  // 거르기는 점검마다 따로(다른 점검으로 가면 전체부터)
  const [filter, setFilter] = useState<{ task: string | null; only: DecisionClass | null }>({ task: null, only: null });
  const only = filter.task === task ? filter.only : null;
  const pickFilter = (k: DecisionClass | null) => setFilter({ task, only: k });
  const rows = flow?.journal === "verified" ? rowsOf(flow) : [];
  const shown = only ? rows.filter((r) => r.a && r.cls === only) : rows;
  const attempts = shown.flatMap((r) => (r.a ? [{ call: r.call, a: r.a }] : []));
  const picked = attempts.find((x) => x.a.attempt_id === pickId) ?? attempts[0] ?? null;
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
              {/* 위 안내 상자 / 설명 문장 / 열 개 수 줄 / 마지막 사건 번호를 빼고 숫자 칸 넷으로(사용자 12/15 가독성) */}
              <section aria-label="전송 통제 요약">
                <SummaryCells counts={flow.counts} />
                {flow.model_writes && (flow.model_writes.responded_2xx > 0 || flow.model_writes.unverified > 0) ? (
                  <p className={cx(s.note, s.warn, s["ef-warn"])} role="note">
                    데이터를 바꾸는 요청 2xx 응답 {flow.model_writes.responded_2xx}건 / 결과 확인 필요{" "}
                    {flow.model_writes.unverified}건. 다음 점검 전에 대상 상태를 확인하세요.
                  </p>
                ) : null}
              </section>
              {/* 한 요청 = 한 줄(시간 / 메서드 / 경로 / 결과 / 응답), 최근 것이 위(자산 탐색 탐색 기록과 같이). 누르면 오른쪽
                  패널에 그 요청의 자세한 내용(사용자 12/14). 판정과 사유는 '결과' 한 칸으로 합쳤다(사용자 12/15) */}
              <section className={s.isec} aria-label="요청 기록">
                <h2>
                  요청 기록{" "}
                  <HelpTip label="요청 기록 설명">
                    이전 회차 기록은 경로의 값을 가린 틀(/users/&#123;id&#125;)로 보일 수 있습니다.
                  </HelpTip>
                </h2>
                {!rows.length ? (
                  <p className={s.empty}>기록된 요청이 없습니다. 취약점이 없다는 뜻은 아닙니다.</p>
                ) : (
                  <>
                    {/* biome-ignore lint/a11y/useSemanticElements: 켜고 끄는 거르기 버튼 묶음 (fieldset 은 폼 입력 묶음이라 맞지 않음) */}
                    <div className={cx(s.seg, s["apq-fil"])} role="group" aria-label="결과로 거르기">
                      {CLASS_ORDER.filter((k) => ALWAYS_FILTER.has(k) || rows.some((r) => r.cls === k)).map((k) => (
                        <button
                          key={k}
                          type="button"
                          aria-pressed={only === k}
                          onClick={() => pickFilter(only === k ? null : k)}
                        >
                          {CLASS_LABEL[k]}
                        </button>
                      ))}
                    </div>
                    {only && !shown.length ? (
                      <p className={s.empty}>{EMPTY_FILTER_TEXT[only]}</p>
                    ) : (
                      <div className={s.log}>
                        <div className={cx(s.lh, s["ef-cols"])}>
                          <span>시간</span>
                          <span>메서드</span>
                          <span>경로</span>
                          <span>결과</span>
                          <span>응답</span>
                        </div>
                        {shown.map((r) =>
                          r.a ? (
                            <AttemptRow
                              key={r.key}
                              a={r.a}
                              cls={r.cls}
                              on={picked?.a.attempt_id === r.a.attempt_id}
                              onPick={(id) => {
                                setPickId(id);
                                openInsp();
                              }}
                            />
                          ) : (
                            <div key={r.key} className={cx(s.lr, s.sys)}>
                              <span>—</span>
                              <span>
                                요청 없이 끝난 AI 호출 <code>{r.call.call_ref}</code>
                              </span>
                            </div>
                          ),
                        )}
                      </div>
                    )}
                    {flow.omitted_calls ? (
                      <p className={s.help}>
                        오래된 호출 {flow.omitted_calls}개는 목록에서 뺐습니다. 위 숫자에는 들어 있습니다.
                      </p>
                    ) : null}
                  </>
                )}
              </section>
            </>
          ) : null}
        </div>
        <aside className={s.vi} aria-label="요청 상세">
          {picked ? (
            <AttemptDetail call={picked.call} a={picked.a} />
          ) : (
            <>
              <div className={s["vi-head"]}>
                <div>
                  <h2>요청 상세</h2>
                </div>
                <CloseInspButton label="요청 상세" />
              </div>
              <p className={s.empty}>요청 기록 줄을 누르면 여기에 나옵니다.</p>
            </>
          )}
        </aside>
        <PaneToggle />
      </div>
    </>
  );
}

type FlowRow = { key: string; call: E2Call; a: E2Attempt | null; cls: DecisionClass | null; at: number; order: number };

/**
 * 목록 줄: 요청마다 한 줄, 요청 없이 끝난 호출도 한 줄. 최근 것이 위(자산 탐색 탐색 기록과 같이) — 시간으로 놓고, 같은 시간이거나
 * 시간이 없으면 사건 번호(클수록 나중)로
 */
function rowsOf(flow: E2Flow): FlowRow[] {
  return flow.calls
    .flatMap((call): FlowRow[] =>
      call.attempts.length
        ? call.attempts.map((a) => ({
            key: a.attempt_id,
            call,
            a,
            cls: decisionClass(a),
            at: Date.parse(a.at) || 0,
            order: a.index,
          }))
        : [{ key: `call:${call.call_ref}`, call, a: null, cls: null, at: 0, order: call.closed_index ?? 0 }],
    )
    .sort((x, y) => y.at - x.at || y.order - x.order);
}

/**
 * 위 숫자 칸 넷: 전체 / 보낸 / 막은 / 결과 불명. 서버 누계(전체 저널)로 센다. 대시보드 전송 통제 원과 같은 셈 — 보낸 요청 =
 * 전체 − 막음(거부 + 미지원) − 결과 불명 / 실패. 막음 + 결과 불명이 전체보다 많으면 맞지 않는 기록이라 보낸 요청을 세지 않는다
 */
function SummaryCells({ counts: c }: { counts: E2Counts }) {
  const blocked = c.denied + c.unsupported;
  const unsure = c.unknown + c.transient;
  const mismatch = blocked + unsure > c.attempts;
  const cells: [string, string, ReactNode, string][] = [
    ["efTotal", "전체 요청", c.attempts, ""],
    ["efSent", "보낸 요청", mismatch ? "—" : c.attempts - blocked - unsure, mismatch ? "수가 맞지 않음" : ""],
    ["efBlocked", "막은 요청", blocked, ""],
    ["efUnsure", "결과 불명 / 실패", unsure, ""],
  ];
  return (
    <div className={s.meters}>
      {cells.map(([id, k, v, sub]) => (
        <div className={s.cell} key={id}>
          <div className={s.k}>{k}</div>
          <div className={s.v} id={id}>
            {v}
          </div>
          {sub ? <div className={s.sub}>{sub}</div> : null}
        </div>
      ))}
    </div>
  );
}

/** 결과 칸 밑 짧은 까닭. 보내고 다 받은 요청은 응답 칸의 상태 코드로 충분해 비운다 */
function whyOf(a: E2Attempt, cls: DecisionClass): string {
  if (a.stage === "intent") return "보내기 전 판정만 있음";
  if (a.reason === "complete") return a.response_received ? "" : "응답 미확인";
  if (cls === "allow" && a.reason === "withheld") return "응답 잘림 / 보류";
  return REASON_LABEL[a.reason];
}

function ResultTag({ cls }: { cls: DecisionClass }) {
  return <span className={cx(s.tag, s[`ef-${cls}`])}>{CLASS_LABEL[cls]}</span>;
}

function StatusCode({ code }: { code: number }) {
  return <span className={cx(s.sc, s[`s${String(code)[0]}`])}>{code}</span>;
}

function AttemptRow({
  a,
  cls,
  on,
  onPick,
}: {
  a: E2Attempt;
  cls: DecisionClass | null;
  on: boolean;
  onPick: (id: string) => void;
}) {
  const c = cls ?? decisionClass(a);
  const why = whyOf(a, c);
  const hidden = e2PathPlaceholderText(a.path_pattern);
  return (
    <button
      className={cx(s.lr, s["ef-cols"], on && s.on)}
      type="button"
      data-class={c}
      aria-current={on ? "true" : undefined}
      onClick={() => onPick(a.attempt_id)}
    >
      <span className={s.t}>{clockOf(a.at) || "—"}</span>
      <span className={cx(s.m, s[a.method])}>{a.method}</span>
      <span className={s.p}>{hidden ?? <Pth p={a.path_pattern} />}</span>
      <span className={s["ef-res"]}>
        <ResultTag cls={c} />
        {why ? <span className={s["ef-why"]}>{why}</span> : null}
      </span>
      <span>{a.status_code ? <StatusCode code={a.status_code} /> : "—"}</span>
    </button>
  );
}

/** 오른쪽 패널 맨 위 한 문장: 이 요청이 어떻게 됐는지 */
function resultSentence(a: E2Attempt, cls: DecisionClass): string {
  if (a.stage === "intent") return "보내기 전 판정만 기록됐습니다. 보냈는지, 응답이 왔는지는 모릅니다.";
  if (cls === "allow")
    return a.reason === "withheld"
      ? "보냈고 응답을 받았지만 응답이 잘렸거나 보류됐습니다."
      : "보냈고 대상이 응답했습니다.";
  if (cls === "deny") return "보내기 전에 막았습니다. 대상에는 나가지 않았습니다.";
  if (cls === "transient") return "대상에 연결하지 못해 보내지 못했습니다.";
  return "결과를 알 수 없습니다. 대상이 받았을 수 있습니다.";
}

/** 응답 줄: 받았으면 상태 코드와 끝까지 받았는지, 못 받았으면 보냈는지에 따라 '확인 안 됨' / '없음' */
function responseCell(a: E2Attempt): ReactNode {
  if (!a.response_received) return a.request_written ? "확인 안 됨" : "없음";
  let tail = "일부만 받음";
  if (a.response_truncated) tail = "잘림";
  else if (a.response_complete) tail = "끝까지 받음";
  return (
    <span key="res" className={s["ef-res"]}>
      {a.status_code ? <StatusCode code={a.status_code} /> : null}
      {tail}
    </span>
  );
}

/**
 * 오른쪽 패널: 고른 요청 하나. 맨 위 한 문장 → 보낸 과정(정책 검사 / 연결 / 요청 / 응답) → 시간과 적용 규칙. 기록 번호(시도 /
 * 호출 / 의도 / 사건 번호)는 접어 둔다(사용자 12/15 가독성)
 */
function AttemptDetail({ call, a }: { call: E2Call; a: E2Attempt }) {
  const cls = decisionClass(a);
  const why = cls === "allow" ? "" : whyOf(a, cls);
  return (
    <>
      <InspHead
        eyebrow="요청 상세"
        title={
          <code>
            {a.method} {e2PathPlaceholderText(a.path_pattern) ?? a.path_pattern}
          </code>
        }
        chips={<ResultTag cls={cls} />}
      />
      <Isec t="결과">
        <p className={s["ef-say"]}>{resultSentence(a, cls)}</p>
        {why && a.stage !== "intent" ? <Kv rows={[["까닭", why]]} /> : null}
        {/* 아직 마감 안 된 호출은 뒤 사건으로 결과가 바뀔 수 있다(최종 집계가 아님) */}
        {!call.closed ? <p className={s.help}>아직 끝나지 않은 호출이라 결과가 바뀔 수 있습니다.</p> : null}
      </Isec>
      {a.stage === "intent" ? null : (
        // 보내기 전 판정만 있는 요청은 이 칸을 두지 않는다. false 값이 '보내지 않음'의 증거가 아니라서(응답 받음 / 송신 없음으로
        // 읽히지 않게)
        <Isec t="보낸 과정">
          <Kv
            rows={[
              ["정책 검사", POLICY_TEXT[a.decision]],
              ["연결", a.forward_attempted ? "함" : "안 함"],
              ["요청", a.request_written ? "보냄" : "안 보냄"],
              ["응답", responseCell(a)],
            ]}
          />
        </Isec>
      )}
      <Isec t="기록">
        <Kv
          rows={[
            ["시간", dateTimeOf(a.at) || a.at],
            ["적용 규칙", a.rule_ref || "없음"],
          ]}
        />
        <details className={s["ef-ids"]}>
          <summary>기록 번호</summary>
          <Kv
            rows={[
              [
                "시도",
                <code key="att" className={s.mono}>
                  {a.attempt_id}
                </code>,
              ],
              ["사건 / 시도 번호", `${a.index} / ${a.sequence}`],
              [
                "호출",
                <code key="call" className={s.mono}>
                  {call.call_ref}
                </code>,
              ],
              ["의도", call.intent_id],
              ["호출 상태", call.closed ? `마감(사건 ${call.closed_index})` : "진행 중"],
            ]}
          />
        </details>
      </Isec>
    </>
  );
}
