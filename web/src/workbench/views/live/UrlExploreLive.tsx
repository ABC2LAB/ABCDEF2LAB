"use client";

// 탐색 결과 화면 (운영자 전용). 공유 워크플로 스냅샷(UrlFeeds 가 이미 읽고 Job 과 대조한 것)의 끝점에서 발견 경로 ·
// 상태 · 출처를 보인다 — 추가 조회 없음. 값(헤더 · 쿠키 · 본문 · query 값)은 애초에 없다(절대규칙 2).
// ※ §4: 운영자 전용이다. 이 화면은 내보내기 · 공유 · 모델 입력에 넣지 않는다 → export 버튼을 두지 않는다.
// ※ 탐색 경계 기록(§4 — 전달 · 차단 사유)은 서버 경로가 없어 이 화면에 두지 않는다(빈 칸으로도 만들지 않음).

import type { CSSProperties } from "react";
import { useMemo, useState } from "react";

import { observationErrorLabel, WORKFLOW_COUNT_LABEL, workflowSourceLabel } from "@/lib/diagnosis/coverage";

import { cx } from "../../lib/cx";
import {
  changeLabel,
  discoveriesFromWorkflow,
  EVIDENCE_LABEL,
  EXPLORATION_STATUS_LABEL,
  explorationStateOf,
  summarizeWorkflowDiscoveries,
  type WorkflowDiscovery,
} from "../../live/exploration";
import { useUrl } from "../../live/urlDiagnosis";
import { useShell } from "../../shell";
import { Icon } from "../../ui/icons";
import { CloseInspButton, InspHead, Isec, Kv, PaneToggle } from "../../ui/parts";
import s from "../../workbench.module.css";
import { BackButton, UrlHead } from "./urlParts";
import { Pth } from "./workflowViews";

// ── 인라인 스타일(뼈대) — 전송 통제 정책 · 커버리지 화면과 같은 칩 · 테두리 상자. 색은 실재 workbench 토큰만.
const chipRow: CSSProperties = { display: "flex", flexWrap: "wrap", gap: 6, marginTop: 6 };
const chipBase: CSSProperties = {
  display: "inline-flex",
  alignItems: "center",
  gap: 5,
  padding: "3px 9px",
  borderRadius: 999,
  border: "1px solid",
  fontSize: 12,
};
const neutralChip: CSSProperties = {
  ...chipBase,
  background: "var(--well)",
  color: "var(--ink-2)",
  borderColor: "var(--rule)",
};
const outChip: CSSProperties = {
  ...chipBase,
  background: "var(--mid-bg)",
  color: "var(--mid)",
  borderColor: "var(--mid)",
};
const plainList: CSSProperties = { listStyle: "none", margin: 0, padding: 0 };

/** 수 칩 하나 (이름 + 값). */
function Stat({ label, value }: { label: string; value: number }) {
  return (
    <li style={neutralChip}>
      {label} <b>{value}</b>
    </li>
  );
}

/**
 * 상태 글: 방문(응답 코드) · 미방문 과 관찰 오류를 따로 붙인다 — 방문 전에 요청이 실패한 행(visited=false + request_failed)을
 * 시도하지 않은 행과 구분한다(#691 리뷰). 응답 코드가 없으면 만들지 않는다.
 */
function stateText(d: WorkflowDiscovery): string {
  let base = "미방문";
  if (d.visited) base = d.status !== null ? `방문 ${d.status}` : "방문 · 응답 코드 없음";
  return d.observationError ? `${base} · ${observationErrorLabel(d.observationError)}` : base;
}

/**
 * 경로 목록: 한 경로 = 한 줄(메서드 · 경로 · 범위 · 상태 · 출처 · 근거), 칸 안에서 스크롤(사용자 12/14 — 상자를 다 펼치면
 * 너무 길고 오른쪽이 비었다). 누르면 오른쪽 패널에 그 경로의 자세한 내용. 전송 통제 흐름 · 자산 탐색 '탐색 기록'과 같은 짜임
 */
function DiscoveryList({
  label,
  rows,
  picked,
  onPick,
}: {
  label: string;
  rows: readonly WorkflowDiscovery[];
  picked: string | null;
  onPick: (id: string) => void;
}) {
  return (
    <section className={s.log} aria-label={label}>
      <div className={cx(s.lh, s["ex-cols"])}>
        <span>메서드</span>
        <span>경로</span>
        <span>범위</span>
        <span>상태</span>
        <span>출처</span>
        <span>근거</span>
      </div>
      {rows.map((d) => {
        const on = picked === d.id;
        return (
          <button
            key={d.id}
            className={cx(s.lr, s["ex-cols"], on && s.on)}
            type="button"
            aria-current={on ? "true" : undefined}
            onClick={() => onPick(d.id)}
          >
            <span className={cx(s.m, s[d.method])}>{d.method}</span>
            <span className={s.p}>{d.path ? <Pth p={d.path} /> : "형식 밖 경로"}</span>
            <span className={s.lk} style={d.inScope ? undefined : { color: "var(--mid)" }}>
              {d.inScope ? "범위 안" : "범위 밖"}
            </span>
            <span className={s.lk}>{stateText(d)}</span>
            <span className={s.lk}>{workflowSourceLabel(d.source)}</span>
            <span className={s.lk}>{d.evidence ? EVIDENCE_LABEL[d.evidence] : "—"}</span>
          </button>
        );
      })}
    </section>
  );
}

/** 오른쪽 패널: 고른 경로 하나. 예전 상자의 값을 줄이지 않고 이름 · 값 줄로(사용자 12/14) */
function DiscoveryDetail({ d }: { d: WorkflowDiscovery }) {
  return (
    <>
      <InspHead
        eyebrow={d.preRegistered ? "사전 등록 경로" : "탐색 발견"}
        title={
          <code>
            {d.method} {d.path ?? "형식 밖 경로"}
          </code>
        }
        chips={
          <>
            <span style={d.inScope ? neutralChip : outChip}>{d.inScope ? "범위 안" : "범위 밖"}</span>
            {d.evidence ? <span style={neutralChip}>{EVIDENCE_LABEL[d.evidence]}</span> : null}
          </>
        }
      />
      <Isec t="관찰">
        <Kv
          rows={[
            ["상태", stateText(d)],
            ["출처", workflowSourceLabel(d.source)],
            ...(d.from && !d.preRegistered ? ([["발견 위치", d.from]] as [string, string][]) : []),
            ["데이터 변경", changeLabel(d.change)],
            ...(d.duplicates ? ([["중복", d.duplicates]] as [string, number][]) : []),
          ]}
        />
      </Isec>
      {d.queryKeys.length || d.bodyKeys.length || d.contentType ? (
        <Isec t="요청 모양">
          <Kv
            rows={[
              ...(d.queryKeys.length ? ([["query 키", d.queryKeys.join(", ")]] as [string, string][]) : []),
              ...(d.bodyKeys.length ? ([["body 키", d.bodyKeys.join(", ")]] as [string, string][]) : []),
              ...(d.contentType ? ([["본문 형식", d.contentType]] as [string, string][]) : []),
            ]}
          />
        </Isec>
      ) : null}
    </>
  );
}

/** 탐색 결과 (운영자 전용 · 현재 Job 의 공유 워크플로 스냅샷). */
export function UrlExploreLive() {
  const { goTo, openInsp } = useShell();
  const job = useUrl((st) => st.job);
  const flow = useUrl((st) => st.flow);
  const flowVerified = useUrl((st) => st.flowVerified);
  const flowUncertain = useUrl((st) => st.flowUncertain);
  const flowError = useUrl((st) => st.flowError);
  const available = !!job?.task_id && !!job.input.workflow_mode;
  // 커버리지와 같은 조건: 확인되지 않았거나 다른 Job · 회차의 스냅샷이면 그리지 않는다(이전 회차 · 예시 없음)
  const { list, failed } = useMemo<{ list: WorkflowDiscovery[] | null; failed: boolean }>(() => {
    if (!available || !job) return { list: null, failed: false };
    if (flowError || flowUncertain || (flow && !flowVerified)) return { list: null, failed: true };
    if (!flow || !flowVerified) return { list: null, failed: false };
    if (
      flow.job_id !== job.id ||
      flow.task_id !== job.task_id ||
      flow.source_digest !== job.source_digest ||
      flow.run_ref !== `run-${job.id}`
    )
      return { list: null, failed: true };
    return { list: discoveriesFromWorkflow(flow), failed: false };
  }, [available, job, flow, flowVerified, flowUncertain, flowError]);
  const sum = list ? summarizeWorkflowDiscoveries(list) : null;
  const state = list && flow ? explorationStateOf(flow) : null;
  const found = list ? list.filter((d) => !d.preRegistered) : [];
  const registered = list ? list.filter((d) => d.preRegistered) : [];
  // 오른쪽 패널에 보이는 경로. 고른 적이 없거나 목록에서 사라지면 첫 경로(발견 → 사전 등록 순) — 패널을 빈 채 두지 않는다
  const [pickId, setPickId] = useState<string | null>(null);
  const picked = [...found, ...registered].find((d) => d.id === pickId) ?? found[0] ?? registered[0] ?? null;
  const pick = (id: string) => {
    setPickId(id);
    openInsp();
  };
  const notRun = state?.status === "NOT_RUN";
  const counts = list && flow ? flow.counts : null;
  const omitted = counts?.omitted ?? 0;
  const invalidPaths = counts?.invalid_paths ?? 0;

  return (
    <>
      {/* 점검별 대시보드 카드 버튼으로 오므로 돌아가는 버튼을 둔다(사용자 12/14, 접근통제 지도 화면과 같은 방식) */}
      <UrlHead
        title="탐색 결과"
        crumb="탐색 결과"
        acts={<BackButton to="대시보드" onClick={() => goTo("dashboard")} />}
      />
      <div className={s.vb}>
        <div className={s.vm}>
          {/* §4 운영자 전용 고지 — 내보내기·공유·모델 입력 금지 */}
          <div className={s.note} role="note">
            <Icon name="info" />
            <span>발견 목록은 운영자 전용입니다. 내보내기·공유·모델 입력에 넣지 않습니다.</span>
          </div>
          {!available ? <p className={s.empty}>실제 워크플로 진단을 선택하세요.</p> : null}
          {failed ? (
            <p className={s.empty} role="alert">
              탐색 결과를 확인하지 못했습니다. 이전 회차 결과는 표시하지 않습니다.
            </p>
          ) : null}
          {available && !list && !failed ? <p className={s.empty}>불러오는 중…</p> : null}

          {list && sum && counts ? (
            <section className={s.isec} aria-label="발견">
              <h2>발견</h2>
              <p className={s.help}>탐색이 찾은 경로입니다. 진단 결과나 확정 취약점이 아닙니다.</p>
              {state?.status ? (
                <div style={chipRow}>
                  <span style={notRun ? outChip : neutralChip}>
                    {`탐색 상태: ${EXPLORATION_STATUS_LABEL[state.status]}${state.reason ? ` (${state.reason})` : ""}`}
                  </span>
                </div>
              ) : null}
              {notRun ? (
                <div className={cx(s.note, s.warn)} role="note">
                  <Icon name="alert" />
                  <span>이번 점검은 탐색을 실행하지 않았습니다. 아래 사전 등록 경로는 탐색이 찾은 것이 아닙니다.</span>
                </div>
              ) : null}
              <ul style={{ ...plainList, ...chipRow }} aria-label="발견 수">
                <Stat label="탐색 발견" value={sum.found} />
                <Stat label={WORKFLOW_COUNT_LABEL.visited} value={sum.visited} />
                <Stat label="범위 안" value={sum.inScope} />
                <Stat label="범위 밖" value={sum.outOfScope} />
                {sum.observed ? <Stat label={EVIDENCE_LABEL.observed} value={sum.observed} /> : null}
                {sum.observedDetailOmitted ? (
                  <Stat label={EVIDENCE_LABEL.observed_detail_omitted} value={sum.observedDetailOmitted} />
                ) : null}
                {sum.inferred ? <Stat label={EVIDENCE_LABEL.inferred} value={sum.inferred} /> : null}
                {sum.preRegistered ? <Stat label="사전 등록 경로" value={sum.preRegistered} /> : null}
                {omitted ? <Stat label="목록에서 생략" value={omitted} /> : null}
                {invalidPaths ? <Stat label={WORKFLOW_COUNT_LABEL.invalid_paths} value={invalidPaths} /> : null}
              </ul>
              {flow?.detail_truncated || sum.listed < counts.found ? (
                <p className={s.help}>
                  {`아래 목록은 서버가 화면에 준 ${sum.listed}개입니다. 서버 누계 ${counts.found}개 전체가 아닐 수 있습니다.`}
                </p>
              ) : null}

              <h3>출처</h3>
              {sum.bySource.length ? (
                <ul style={{ ...plainList, ...chipRow }} aria-label="출처별 발견">
                  {sum.bySource.map((r) => (
                    <Stat key={r.source} label={workflowSourceLabel(r.source)} value={r.count} />
                  ))}
                </ul>
              ) : (
                <p className={s.help}>없음</p>
              )}

              {registered.length ? (
                <>
                  <h3>사전 등록 경로</h3>
                  <p className={s.help}>점검을 시작할 때 승인한 경로입니다. 탐색이 찾은 것이 아닙니다.</p>
                  <DiscoveryList label="사전 등록 경로" rows={registered} picked={picked?.id ?? null} onPick={pick} />
                </>
              ) : null}

              <h3>발견 목록</h3>
              {found.length ? (
                <DiscoveryList label="발견 목록" rows={found} picked={picked?.id ?? null} onPick={pick} />
              ) : (
                <p className={s.empty}>
                  {notRun
                    ? "탐색을 실행하지 않아 발견한 경로가 없습니다."
                    : "스냅샷에 탐색이 찾은 경로가 없습니다. 탐색이 아직 찾지 못했을 수 있습니다."}
                </p>
              )}
            </section>
          ) : null}
        </div>
        <aside className={s.vi} aria-label="경로 상세">
          {picked ? (
            <DiscoveryDetail d={picked} />
          ) : (
            <>
              <div className={s["vi-head"]}>
                <div>
                  <h2>경로를 고르세요</h2>
                </div>
                <CloseInspButton label="경로 상세" />
              </div>
              <p className={s.empty}>발견 목록 줄을 누르면 그 경로의 상태 · 출처 · 요청 모양이 여기에 나옵니다.</p>
            </>
          )}
        </aside>
        <PaneToggle />
      </div>
    </>
  );
}
