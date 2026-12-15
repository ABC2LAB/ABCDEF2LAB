"use client";

// 보고서 [이행점검] 탭의 '프로그램 재현' 칸(팀 결정 3B, 2026-12-02). 계약 docs/contracts/remediation-followup-runtime.md.
// 위 표는 담당자가 뒤 회차 관찰로 판정하고, 이 칸은 프로그램이 E③ 확정 조치를 별도 후속 실행으로 다시 보낸다. 실행 목적이 달라
// 처리 상태 · 결과를 섞지 않는다 — 프로그램 결과는 담당자 판정 · 종결 현황 · 대시보드 '조치 완료'에 넣지 않는다.
// 화면은 서버가 준 상태만 보이고 결과를 지어내지 않는다. 대상에 보낼지는 운영자가 승인한 계획과 E②가 정한다.

import { useEffect, useRef, useState } from "react";

import { type DiagnosticOutcome, diagnosticOutcome } from "@/lib/diagnosis/diagnostic-results";
import type { ProductRemediationEntry, RemediationEntry } from "@/lib/diagnosis/remediation";
import { entrySeverity, entrySeverityLabel } from "@/lib/diagnosis/severity";

import { cx } from "../../lib/cx";
import { dateTimeOf, sevKey } from "../../live/map";
import {
  createProgramFollowup,
  decideProgramFollowup,
  latestProgramFor,
  listProgramFollowups,
  newProgramKey,
  PROGRAM_ENDED,
  PROGRAM_ENTRY,
  PROGRAM_OUTCOME_TEXT,
  PROGRAM_STATE_TEXT,
  type ProgramOutcome,
  type ProgramRequest,
  type ProgramState,
  planProgramFollowup,
  programErrorText,
  programReasonText,
  programResultFor,
} from "../../live/programFollowup";
import type { FollowupItem } from "../../live/remediationFollowup";
import { type Poll, usePoll } from "../../live/usePoll";
import { Icon } from "../../ui/icons";
import { CloseInspButton, HelpTip, Isec, Kv } from "../../ui/parts";
import s from "../../workbench.module.css";
import { StateIcon, VerdictTag } from "./verdictTag";

/** 서버가 혼자 다음 단계로 넘기는 동안(계획 · 실행) 다시 읽는 간격. 후보 재현 검증 카드와 같다 */
const ACTIVE_POLL_MS = 4000;
const MS_PER_SECOND = 1000;
/** 운영자 입력 없이 다음 단계로 넘어가는 상태 — 이때만 몇 초마다 다시 읽는다 */
const MOVING: ReadonlySet<ProgramState> = new Set(["planned", "approved", "running"]);
const OUTCOME_TONE: Readonly<Record<ProgramOutcome, string>> = { fixed: "in", reproduced: "deny", inconclusive: "out" };
/** 표 위험도 순서(위 담당자 표와 같다) */
const SEV_ORDER = ["crit", "hi", "mid", "lo"];

// 체인 #1092 server/remediation_followup_sources.go ConfirmedEntries가 쓰는 report.AccessReviewVerification 값.
// 이 브랜치의 dev에는 아직 그 상수가 없어 화면에 같은 값을 둔다.
const ACCESS_REVIEW_VERIFICATION = "selected_access_review_e3";

/** 서버 접수 목록과 같은 출처의 E③ 확정 조치만 보여 준다(최종 판단은 서버가 다시 한다). */
export function programEligible(
  i: FollowupItem,
  entries: readonly RemediationEntry[],
  productEntries: readonly ProductRemediationEntry[],
): boolean {
  if (!PROGRAM_ENTRY.test(i.entry_id) || !i.original_digest) return false;
  // 조치 자료 파서는 확정 · 근거 요약이 깨진 제품 행을 지우지 않고 outcome 'unknown'으로 내려 둔다. 그 행을 'E③ 확정' 줄로 올리지
  // 않는다(규칙 5, #1107 이경준 리뷰)
  if (i.entry_id.startsWith("product-verdict-"))
    return productEntries.some((e) => e.entry_id === i.entry_id && e.outcome === "confirmed");
  return entries.some(
    (e) =>
      e.entry_id === i.entry_id &&
      e.verification === ACCESS_REVIEW_VERIFICATION &&
      e.outcome === "confirmed" &&
      !e.source_load_failed,
  );
}

/** 이 원래 작업의 프로그램 재현 요청 목록. 계획 · 실행 중인 요청이 있을 때만 몇 초마다 다시 읽는다 */
export function useProgramFollowups(task: string, enabled: boolean): Poll<ProgramRequest[]> {
  const [moving, setMoving] = useState(false);
  const poll = usePoll((signal) => listProgramFollowups(task, signal), [task], {
    enabled,
    intervalMs: moving ? ACTIVE_POLL_MS : 0,
  });
  const now = (poll.data ?? []).some((r) => MOVING.has(r.latest.state));
  useEffect(() => setMoving(now), [now]);
  return poll;
}

/** 처리 상태 딱지 색: 결과 없이 끝난 요청(거절 · 실패 · 중지 · 기한 지남)은 흐리게, 나머지는 대기 색 */
const stateTone = (st: ProgramState) => (PROGRAM_ENDED.has(st) && st !== "completed" ? s.out : s.ex);

/** 표 '처리 상태' 칸: 끝난 요청은 결과로, 그 밖은 처리 상태 */
function StateTag({ request, entryId }: { request: ProgramRequest | null; entryId: string }) {
  if (!request) return <span className={s.help}>요청 전</span>;
  const result = programResultFor(request, entryId);
  if (result)
    return (
      <span className={cx(s.tag, s[OUTCOME_TONE[result.outcome]])}>
        <StateIcon st={result.outcome} />
        {PROGRAM_OUTCOME_TEXT[result.outcome]}
      </span>
    );
  const st = request.latest.state;
  return <span className={cx(s.tag, stateTone(st))}>{PROGRAM_STATE_TEXT[st]}</span>;
}

/** 표 '까닭' 칸: 결과가 있으면 결과 까닭, 없으면 마지막 사건 까닭(처리 상태와 같은 말은 뺀다) */
function reasonOf(request: ProgramRequest | null, entryId: string): string {
  if (!request) return "—";
  const result = programResultFor(request, entryId);
  if (result) return programReasonText(result.reason);
  return eventReasonOf(request) ?? "—";
}

/** 마지막 사건 까닭(처리 상태와 같은 말이면 없음). '요청함'은 고정 안내 */
function eventReasonOf(request: ProgramRequest): string | null {
  const { state, reason } = request.latest;
  if (state === "requested") return REQUESTED_HINT;
  return reason === state ? null : programReasonText(reason);
}

/**
 * '요청함'에 머문 요청은 계획을 아직 못 세운 것이다. 계획 실패 까닭(409 고정 사유)은 서버가 사건으로 남기지 않아 누른 직후
 * 메시지에만 있고 다시 읽으면 사라지므로, 다시 세우면 까닭이 보인다는 것만 고정으로 말한다(#1107 이경준 리뷰 P3)
 */
const REQUESTED_HINT = "계획을 아직 못 세웠어요 — '계획 다시 세우기'로 까닭을 볼 수 있어요";

/** 진행 줄에 세는 상태(끝나지 않은 요청)와 그 순서 */
const LIVE_ORDER: readonly ProgramState[] = ["requested", "planned", "awaiting_approval", "approved", "running"];

/**
 * 탭 맨 위 '프로그램 재현 진행 중' 줄(사용자 12/15, OFFen 이행점검의 '이행점검 진행 중' 줄처럼). 끝나지 않은 요청이 있을 때만 보이고,
 * 누르면 그 조치의 오른쪽 패널(계획 확인, 승인, 중지)을 연다. 승인 기다리는 계획이 있으면 그것부터 연다.
 * 승인 기한이 지난 계획은 새로 요청할 일만 남아 진행 중으로 세지 않는다(패널의 '끝남'과 같다)
 */
export function ProgramRunLine({
  items,
  requests,
  onPick,
}: {
  items: readonly FollowupItem[];
  /** 요청 목록(아직 못 읽었으면 null — 줄을 그리지 않는다) */
  requests: readonly ProgramRequest[] | null;
  onPick: (entryId: string) => void;
}) {
  const now = Date.now();
  const live = (requests ? items : []).flatMap((i) => {
    const r = latestProgramFor(requests ?? [], i.entry_id);
    if (!r || PROGRAM_ENDED.has(r.latest.state)) return [];
    const st = r.latest.state;
    if (st === "awaiting_approval" && r.plan && Date.parse(r.plan.expires_at) <= now) return [];
    return [{ entry: i.entry_id, st }];
  });
  const first = live.find((x) => x.st === "awaiting_approval") ?? live[0];
  if (!first) return null;
  const counts = LIVE_ORDER.flatMap((st) => {
    const n = live.filter((x) => x.st === st).length;
    return n ? [`${PROGRAM_STATE_TEXT[st]} ${n}건`] : [];
  });
  return (
    <section className={s["fu-run"]} aria-label="프로그램 재현 진행">
      <span
        className={cx(s["fu-run-dot"], live.some((x) => MOVING.has(x.st)) && s["fu-run-moving"])}
        aria-hidden="true"
      />
      <b>프로그램 재현 진행 중</b>
      <span className={s.help}>{counts.join(", ")}</span>
      <button type="button" className={cx(s.btn, s.sm, s["fu-run-go"])} onClick={() => onPick(first.entry)}>
        {first.st === "awaiting_approval" ? "계획 확인" : "보기"}
        <Icon name="chev" />
      </button>
    </section>
  );
}

/**
 * 탭 본문의 '프로그램 재현' 칸. 저장한 조치 중 프로그램 재현 입력이 될 수 있는 것만 줄로 두고, 줄을 누르면 오른쪽 패널에서
 * 계획 확인 · 승인 · 중지 · 결과를 본다. 뒤 회차가 없어도 쓸 수 있다.
 */
export function ProgramSection({
  items,
  entries,
  productEntries,
  remediationFailed = false,
  poll,
  picked,
  onPick,
}: {
  items: readonly FollowupItem[];
  entries: readonly RemediationEntry[] | undefined;
  productEntries: readonly ProductRemediationEntry[] | undefined;
  remediationFailed?: boolean;
  poll: Poll<ProgramRequest[]>;
  picked: string | null;
  onPick: (entryId: string) => void;
}) {
  const entryOf = (id: string) => entries?.find((e) => e.entry_id === id);
  const sevRank = (i: FollowupItem) => {
    const e = i.entry_id.startsWith("product-verdict-") ? undefined : entryOf(i.entry_id);
    const k = e ? sevKey(entrySeverity(e) ?? "") : null;
    return k ? SEV_ORDER.indexOf(k) : SEV_ORDER.length;
  };
  const hasRemediation = entries !== undefined && productEntries !== undefined;
  const rows = (entries && productEntries ? items.filter((i) => programEligible(i, entries, productEntries)) : []).sort(
    (a, b) => sevRank(a) - sevRank(b) || a.title.localeCompare(b.title, "ko"),
  );
  const others = hasRemediation ? items.length - rows.length : null;
  const requests = poll.data ?? [];
  return (
    <div className={s["fu-prog"]}>
      {/* 설명 글은 (?) 안으로(사용자 12/15 — 화면 글 줄이기, OFFen 이행점검처럼 표만 보이게) */}
      <div className={cx(s["fu-hrow"], s.tipline)}>
        <h4 className={s["fu-h"]}>프로그램 재현</h4>
        <HelpTip label="프로그램 재현 설명">
          E③로 확정한 조치를 프로그램이 원래 계정 / 원래 조회로 다시 보내 고쳐졌는지 봐요. 결과는 위 표의 이행점검
          결과와 대시보드 &apos;조치 완료&apos;에 넣지 않아요. 표식 기반 확정과 읽기 기반(객체 조회) 확정을 자동
          재현해요. 기능 비교로 확정한 조치는 아직 계획 단계에서 멈춰요.
        </HelpTip>
      </div>
      {poll.error ? (
        <p className={s.err}>{`프로그램 재현 기록을 읽지 못했어요 — ${programErrorText(poll.error)}`}</p>
      ) : null}
      <section className={s["fu-table"]} aria-label="프로그램 재현 조치">
        <div className={s["fu-th"]} aria-hidden="true">
          <span className={s["fu-thc"]}>위험도</span>
          <span>취약점</span>
          <span className={s["fu-thc"]}>처리 상태</span>
          <span>까닭</span>
          <span className={s["fu-thc"]}>판정</span>
          <span />
        </div>
        {!hasRemediation ? (
          // 읽는 중은 '—', 읽지 못했으면 까닭을 말한다(#1107 경준 리뷰). 대상 여부는 조치 자료를 읽은 뒤에만 정한다
          <p className={cx(s.empty, s["fu-none"])}>
            {remediationFailed
              ? "조치 자료를 읽지 못해 재현할 조치를 고를 수 없어요 — '취약점 목록' 탭에서 다시 읽어 주세요."
              : "—"}
          </p>
        ) : null}
        {rows.length > 0 ? (
          <ul className={s["fu-rows"]}>
            {rows.map((i) => {
              const product = productEntries?.find((row) => row.entry_id === i.entry_id);
              const e = product ? undefined : entryOf(i.entry_id);
              const k = e ? sevKey(entrySeverity(e) ?? "") : null;
              const req = i.original_requests[0];
              const latest = latestProgramFor(requests, i.entry_id);
              // 판정은 위 담당자 표와 같은 판정 딱지(사용자 12/15, OFFen 이행점검처럼). E③ 확정은 확정 모양에 이름만 'E③ 확정'
              let verdict: { o: DiagnosticOutcome; text?: string } | null = null;
              if (product || (e?.verification === ACCESS_REVIEW_VERIFICATION && e.outcome === "confirmed"))
                verdict = { o: "confirmed", text: "E③ 확정" };
              else if (e) verdict = { o: diagnosticOutcome(e) };
              return (
                <li key={i.entry_id}>
                  <button
                    type="button"
                    className={s["fu-row"]}
                    aria-current={picked === i.entry_id ? "true" : undefined}
                    onClick={() => onPick(i.entry_id)}
                  >
                    <span className={s["fu-sevc"]}>
                      {e ? (
                        <span className={cx(s.sev, k ? s[k] : s["sev-none"])}>{entrySeverityLabel(e)}</span>
                      ) : (
                        <span className={s.help}>—</span>
                      )}
                    </span>
                    <span className={s["fu-name"]}>
                      <b>{product?.title ?? i.title}</b>
                      {/* 유형 줄은 뺌(12/15) — 위 담당자 표처럼 제목과 요청 두 줄, 유형은 오른쪽 패널 '원래 조치'에 있다 */}
                      {req ? (
                        <span className={cx(s["fu-mono"], s["fu-path"])}>{`${req.method} ${req.path}`}</span>
                      ) : null}
                    </span>
                    <span className={s["fu-cc"]}>
                      {poll.data ? (
                        <StateTag request={latest} entryId={i.entry_id} />
                      ) : (
                        <span className={s.help}>—</span>
                      )}
                    </span>
                    <span className={s.help}>{poll.data ? reasonOf(latest, i.entry_id) : "—"}</span>
                    <span className={s["fu-cc"]}>
                      {verdict ? <VerdictTag {...verdict} /> : <span className={s.help}>—</span>}
                    </span>
                    <Icon name="chev" className={s["fu-go"]} />
                  </button>
                </li>
              );
            })}
          </ul>
        ) : null}
        {hasRemediation && rows.length === 0 ? (
          <p className={cx(s.empty, s["fu-none"])}>프로그램으로 다시 확인할 수 있는 조치가 없어요</p>
        ) : null}
      </section>
      {others ? (
        <p
          className={s.help}
        >{`프로그램 재현 대상이 아닌 조치 ${others}건 — E③ 확정 조치만 프로그램으로 다시 확인해요.`}</p>
      ) : null}
    </div>
  );
}

/** 패널 단계 줄(시연 화면용, 12/15): 요청 → 계획 → 승인 → 실행 → 결과. 서버가 준 상태만 옮기고 지어내지 않는다 */
const STEP_NAMES = ["요청", "계획", "승인", "실행", "결과"] as const;
/** 상태 → 지금 단계(0부터, 다 끝났으면 5)와 그 단계에서 멈췄는지. 요청 전이면 -1 */
function stepOf(st: ProgramState | null, planExpired: boolean): { at: number; stopped: boolean } {
  switch (st) {
    case null:
      return { at: -1, stopped: false };
    case "requested":
    case "planned":
      return { at: 1, stopped: false };
    case "awaiting_approval":
      return { at: 2, stopped: planExpired };
    case "rejected":
    case "expired":
      return { at: 2, stopped: true };
    case "approved":
    case "running":
      return { at: 3, stopped: false };
    case "failed":
    case "cancelled":
      return { at: 3, stopped: true };
    case "completed":
      return { at: STEP_NAMES.length, stopped: false };
  }
}
/** 단계마다 그 단계에 닿은 시각(시:분). 사건 기록이 없으면 비운다 */
const STEP_REACHED: ReadonlyArray<ReadonlySet<ProgramState>> = [
  new Set(["requested"]),
  new Set(["awaiting_approval"]),
  new Set(["approved", "rejected", "expired"]),
  new Set(["running", "failed", "cancelled"]),
  new Set(["completed"]),
];
function stepTime(request: ProgramRequest, i: number): string {
  if (i === 0) return dateTimeOf(request.requested_at).slice(11, 16);
  const events = request.events?.length ? request.events : [request.latest];
  const hit = events.find((e) => STEP_REACHED[i]?.has(e.state));
  return hit ? dateTimeOf(hit.at).slice(11, 16) : "";
}
type StepTone = "done" | "cur" | "stop" | "todo";
function stepToneOf(i: number, at: number, stopped: boolean): StepTone {
  if (i < at) return "done";
  if (i > at) return "todo";
  return stopped ? "stop" : "cur";
}
function StepMark({ tone, n }: { tone: StepTone; n: number }) {
  if (tone === "done") return <Icon name="check" />;
  if (tone === "stop") return <Icon name="x" />;
  return <>{n}</>;
}
function ProgramSteps({ request, planExpired }: { request: ProgramRequest | null; planExpired: boolean }) {
  const st = request?.latest.state ?? null;
  const { at, stopped } = stepOf(st, planExpired);
  const moving = !!st && MOVING.has(st);
  return (
    <ol className={s["fu-steps"]} aria-label="프로그램 재현 단계">
      {STEP_NAMES.map((name, i) => {
        const tone = stepToneOf(i, at, stopped);
        const time = request && i <= at ? stepTime(request, i) : "";
        return (
          <li
            key={name}
            className={cx(s[`fu-step-${tone}`], tone === "cur" && moving && s["fu-step-live"])}
            aria-current={tone === "cur" ? "step" : undefined}
          >
            <span className={s["fu-step-dot"]} aria-hidden="true">
              <StepMark tone={tone} n={i + 1} />
            </span>
            <span className={s["fu-step-n"]}>{name}</span>
            <span className={s["fu-step-t"]}>{time}</span>
          </li>
        );
      })}
    </ol>
  );
}
/** 승인 기한 같은 짧은 시각(월/일 시:분) */
const shortAt = (iso: string) => dateTimeOf(iso).slice(5, 16).replace("-", "/");

/** 조치 하나의 오른쪽 패널: 단계 줄, 결과, 계획 확인과 승인, 중지, 지금 상태 */
export function ProgramPanel({
  task,
  item,
  productEntry,
  request,
  loaded,
  reload,
}: {
  task: string;
  item: FollowupItem;
  productEntry?: ProductRemediationEntry;
  request: ProgramRequest | null;
  /** 요청 목록을 한 번이라도 읽었나(못 읽었으면 새 요청을 막는다 — 진행 중 요청을 못 보고 겹쳐 만들지 않게) */
  loaded: boolean;
  reload: () => void;
}) {
  const [busy, setBusy] = useState(false);
  const [msg, setMsg] = useState<{ text: string; err: boolean } | null>(null);
  // 실행 중 중지는 되돌릴 수 없어 한 번 더 묻는다(선택 검증 카드 #1079와 같은 모양). 승인 직후(아직 실행 전)는 바로 보낸다
  const [confirmCancel, setConfirmCancel] = useState(false);
  // 새 요청 키는 누름 하나에 하나. 접수 응답을 못 받고 다시 누르면 같은 키로 보내 서버가 같은 요청을 돌려주게 한다
  const pendingKey = useRef<string | null>(null);
  const st = request?.latest.state ?? null;
  const plan = request?.plan;
  const planExpired = !!plan && Date.parse(plan.expires_at) <= Date.now();
  const result = request ? programResultFor(request, item.entry_id) : null;
  const panelReason = request ? eventReasonOf(request) : null;

  const run = (work: () => Promise<string>) => {
    if (busy) return;
    setBusy(true);
    setMsg(null);
    work()
      .then((text) => setMsg({ text, err: false }))
      .catch((e: unknown) => setMsg({ text: programErrorText(e), err: true }))
      .finally(() => {
        setBusy(false);
        reload();
      });
  };
  const start = () =>
    run(async () => {
      if (!item.original_digest) throw new Error("original_digest");
      // 지난 누름의 접수가 실제로 됐으면(목록에 그 키가 보이면) 그 키는 끝난 요청이라 새 키를 만든다
      if (!pendingKey.current || request?.request_key === pendingKey.current)
        pendingKey.current = newProgramKey(item.entry_id);
      const created = await createProgramFollowup(task, pendingKey.current, [
        { record_id: Number(item.record_id), entry_id: item.entry_id, original_digest: item.original_digest },
      ]);
      pendingKey.current = null;
      await planProgramFollowup(task, created.request_key);
      return "계획을 세웠어요. 아래 계획을 확인한 뒤 승인해 주세요.";
    });
  const replan = () =>
    run(async () => {
      if (!request) throw new Error("request");
      await planProgramFollowup(task, request.request_key);
      return "계획을 세웠어요. 아래 계획을 확인한 뒤 승인해 주세요.";
    });
  const decide = (action: "approve" | "reject" | "cancel", done: string) =>
    run(async () => {
      if (!request || !plan) throw new Error("plan");
      await decideProgramFollowup(task, request.request_key, action, plan.plan_digest);
      return done;
    });

  const cancel = () => {
    setConfirmCancel(false);
    decide("cancel", "중지했어요. 이미 보낸 요청은 다시 보내지 않아요.");
  };
  const cancelControl =
    st === "running" && confirmCancel ? (
      <>
        <span className={s.help}>
          실행 중이에요. 중지하면 보내는 중이던 요청은 끊겨 결과를 알 수 없게 되고 나머지는 보내지 않아요. 되돌릴 수
          없어요.
        </span>
        <button className={s.btn} type="button" disabled={busy} onClick={cancel}>
          중지 확정
        </button>
        <button className={s.btn} type="button" disabled={busy} onClick={() => setConfirmCancel(false)}>
          그만두기
        </button>
      </>
    ) : (
      <button
        className={s.btn}
        type="button"
        disabled={busy}
        onClick={() => (st === "running" ? setConfirmCancel(true) : cancel())}
      >
        중지
      </button>
    );
  const ended = !st || PROGRAM_ENDED.has(st) || (st === "awaiting_approval" && planExpired);
  const recordOk =
    /^[1-9][0-9]*$/.test(item.record_id) && Number.isSafeInteger(Number(item.record_id)) && !!item.original_digest;
  const showMsg = !!msg && (msg.err || !result);
  const showRun =
    ended ||
    st === "requested" ||
    (!!st && MOVING.has(st)) ||
    ((st === "approved" || st === "running") && !!plan) ||
    !recordOk ||
    showMsg;
  return (
    <section className={s["fu-panel"]} aria-label={`프로그램 재현 ${productEntry?.title ?? item.title}`}>
      <div className={s["vi-head"]}>
        <div>
          <div className={s.eyebrow}>프로그램 재현 / 담당자 판정과 별도</div>
          <h2>{productEntry?.title ?? item.title}</h2>
        </div>
        <CloseInspButton label="프로그램 재현 상세" />
      </div>
      <ProgramSteps request={request} planExpired={planExpired} />
      {result ? (
        <Isec t="프로그램 결과">
          {/* 결과는 한눈에 읽히는 카드(시연 화면용, 12/15): 아이콘, 결과 이름, 까닭, 끝난 시각 */}
          <div className={cx(s["fu-out"], s[`fu-out-${result.outcome}`])}>
            <span className={s["fu-out-ic"]} aria-hidden="true">
              <StateIcon st={result.outcome} />
            </span>
            <b className={s["fu-out-t"]}>{PROGRAM_OUTCOME_TEXT[result.outcome]}</b>
            <span className={s["fu-out-why"]}>{programReasonText(result.reason)}</span>
            <span className={s["fu-out-at"]}>{`${shortAt(result.completed_at)} 끝남`}</span>
          </div>
          <p className={s.help}>이 결과는 담당자 판정을 바꾸지 않아요. 담당자 판정은 위 표에서 저장해요.</p>
        </Isec>
      ) : null}
      {st === "awaiting_approval" && plan ? (
        <Isec t="계획 확인">
          <div className={s["fu-plan"]}>
            <ul className={s["fu-plan-facts"]}>
              <li>
                <span>대상 요청</span>
                <b>{`최대 ${plan.max_requests}건`}</b>
              </li>
              <li>
                <span>다시 보내기</span>
                <b>없음</b>
              </li>
              <li>
                <span>요청당 제한</span>
                <b>{`${Math.ceil(plan.request_timeout_ms / MS_PER_SECOND)}초`}</b>
              </li>
              <li>
                <span>승인 기한</span>
                <b>{shortAt(plan.expires_at)}</b>
              </li>
            </ul>
            {planExpired ? (
              <p className={s.err}>계획 승인 기한이 지났어요. 새로 요청해 주세요.</p>
            ) : (
              <>
                <p className={s.help}>
                  승인하면 이 계획 범위 안에서만 대상에 요청을 보내요. 범위 밖 요청은 E②가 막고, 결과를 모르는 요청은
                  다시 보내지 않아요.
                </p>
                <div className={s.acts}>
                  <button
                    className={cx(s.btn, s.pri)}
                    type="button"
                    disabled={busy}
                    onClick={() => decide("approve", "승인했어요. 계획 범위 안에서 실행해요.")}
                  >
                    승인하고 실행
                  </button>
                  <button
                    className={s.btn}
                    type="button"
                    disabled={busy}
                    onClick={() => decide("reject", "거절했어요. 대상에 보내지 않았어요.")}
                  >
                    거절
                  </button>
                </div>
              </>
            )}
          </div>
        </Isec>
      ) : null}
      {/* 실행 칸은 보일 것이 있을 때만(승인 대기 중엔 버튼이 위 계획 카드에 있어 빈 제목만 남던 것, 12/15) */}
      {showRun ? (
        <Isec t="실행">
          {st && MOVING.has(st) ? (
            <p className={s["fu-busy"]}>
              <span className={s["fu-spin"]} aria-hidden="true" />
              {st === "planned" ? "계획을 세우는 중이에요." : "후속 실행이 진행 중이에요."}
            </p>
          ) : null}
          <div className={s.acts}>
            {ended ? (
              <button
                className={cx(s.btn, st === "awaiting_approval" || !st ? s.pri : undefined)}
                type="button"
                disabled={busy || !loaded || !recordOk}
                onClick={start}
              >
                {request ? "새로 요청" : "프로그램으로 다시 확인"}
              </button>
            ) : null}
            {st === "requested" ? (
              <button className={cx(s.btn, s.pri)} type="button" disabled={busy} onClick={replan}>
                계획 다시 세우기
              </button>
            ) : null}
            {(st === "approved" || st === "running") && plan ? cancelControl : null}
          </div>
          {!recordOk ? <p className={s.err}>원래 조치 판본을 확인할 수 없어 요청할 수 없어요.</p> : null}
          {/* 결과가 나오면 결과 카드가 말하므로 지난 '승인했어요' 같은 안내는 접는다(오류는 그대로 보인다) */}
          {msg && showMsg ? (
            <p className={msg.err ? s.err : s.help} role={msg.err ? "alert" : "status"}>
              {msg.text}
            </p>
          ) : null}
        </Isec>
      ) : null}
      <Isec t="지금 상태">
        <Kv
          rows={[
            [
              "처리 상태",
              st ? (
                <span key="st" className={cx(s.tag, stateTone(st))}>
                  {PROGRAM_STATE_TEXT[st]}
                </span>
              ) : (
                "요청 전"
              ),
            ],
            ...(panelReason ? ([["까닭", panelReason]] as const) : []),
            ...(request ? ([["마지막 변경", dateTimeOf(request.latest.at)]] as const) : []),
            ...(request?.latest.execution_task
              ? ([["후속 실행 작업", `#${request.latest.execution_task}`]] as const)
              : []),
          ]}
        />
      </Isec>
      {/* 패널 아래 칸 이름(사용자 12/15 '말 고쳐'): 원래 조치 → 처음 점검, 그 안은 '원래'를 되풀이하지 않는다 */}
      <Isec t="처음 점검">
        <Kv
          rows={[
            ...(productEntry?.vuln_class ? ([["취약점 유형", productEntry.vuln_class]] as const) : []),
            ["관찰 내용", item.original_observation || "—"],
            [
              "요청",
              item.original_requests.length ? (
                <span key="req" className={s["fu-mono"]}>
                  {item.original_requests.map((r) => `${r.method} ${r.path}`).join("\n")}
                </span>
              ) : (
                "요청 기록 없음"
              ),
            ],
          ]}
        />
      </Isec>
    </section>
  );
}
