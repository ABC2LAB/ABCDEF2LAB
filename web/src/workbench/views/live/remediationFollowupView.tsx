"use client";

// 보고서 [이행점검] 탭(사용자 11/26 — 이동찬 구상: 원래 점검 보고서에서 그 뒤에 같은 대상으로 돌린 점검들의 판정 결과를 본다).
// 계약 docs/contracts/remediation-followup.md. 서버가 같은 대상 · 원래보다 뒤 회차 · 근거를 다시 대조하므로 화면은 끝난 뒤 회차를
// 물어보고 서버가 받아 준 것만 보인다. 판정은 담당자가 오른쪽 패널에서 근거 관찰을 골라 저장한다(결과를 지어내지 않는다).

import { type ReactNode, useState } from "react";

import { ApiError } from "@/lib/diagnosis/api";
import { endedURLRun, type URLRunSummary } from "@/lib/diagnosis/diagnosis-runs";
import { diagnosticOutcome } from "@/lib/diagnosis/diagnostic-results";
import type { ProductRemediationEntry, RemediationEntry } from "@/lib/diagnosis/remediation";
import { entrySeverity, entrySeverityLabel } from "@/lib/diagnosis/severity";

import { cx } from "../../lib/cx";
import { dateTimeOf, sevKey } from "../../live/map";
import { latestProgramFor } from "../../live/programFollowup";
import {
  canReview,
  evidenceFor,
  FOLLOWUP_RESULTS,
  FOLLOWUP_STATES,
  type FollowupItem,
  type FollowupPage,
  type FollowupResult,
  type FollowupState,
  followupState,
  INCONCLUSIVE_REASONS,
  type InconclusiveReason,
  REASON_TEXT,
  RESULT_TEXT,
  readFollowup,
  reasonText,
  SCOPE_TEXT,
  STATE_TEXT,
  saveFollowupReview,
} from "../../live/remediationFollowup";
import { urlHost } from "../../live/urlMap";
import { useUrlRuns } from "../../live/urlRunList";
import { type Poll, usePoll } from "../../live/usePoll";
import { Icon } from "../../ui/icons";
import { CloseInspButton, Isec, Kv } from "../../ui/parts";
import s from "../../workbench.module.css";
import { ProgramPanel, ProgramRunLine, ProgramSection, useProgramFollowups } from "./programFollowupView";
import { VerdictTag } from "./verdictTag";

/** 물어볼 뒤 회차 수(최근 것부터). 목록엔 대상이 없어 서버에 묻고, 다른 대상은 서버가 보고서를 읽기 전에 409 로 돌려준다 */
const MAX_LATER_RUNS = 20;

/** 결과 딱지 색: 확인 불가는 OFFen 이행점검의 '판정 불가'처럼 주황(사용자 12/15) — 미점검(회색)과 갈린다 */
const RESULT_TONE: Readonly<Record<FollowupState, string>> = {
  fixed: "in",
  reproduced: "deny",
  inconclusive: "ap",
  pending: "ex",
};
/** 결과마다 아이콘(상태는 색만으로 말하지 않는다 — 요약 칸, 표 딱지, 판정 단추가 같은 모양, 12/15). 미점검은 가로줄 */
const STATE_ICON = { fixed: "check", reproduced: "x", inconclusive: "alert" } as const;
function StateIcon({ st }: { st: FollowupState }) {
  if (st !== "pending") return <Icon name={STATE_ICON[st]} />;
  return (
    <svg className={s.ic} viewBox="0 0 24 24" aria-hidden="true">
      <path d="M7 12h10" />
    </svg>
  );
}
const when = (iso?: string) => (iso ? dateTimeOf(iso).slice(5, 16).replace("-", "/") : "");
const stateCount = (p: FollowupPage, st: FollowupState) => p.items.filter((i) => followupState(i) === st).length;
/** 표 위험도 순서(높은 것부터, 위험도 없는 조치는 맨 뒤) */
const SEV_ORDER = ["crit", "hi", "mid", "lo"];

type Later = { row: URLRunSummary; page: FollowupPage | null; error: unknown };

/**
 * 표 '판정' 칸: 원래 보고서의 판정 딱지. 제품 E③ 확정 조치는 취약점 목록 줄이 없어 '—'로 비던 것을 확정 모양에 'E③ 확정'으로
 * 보인다(프로그램 재현 표와 같게, 사용자 12/15). 확정을 확인하지 못한 제품 행(outcome unknown)은 올리지 않는다(규칙 5)
 */
function VerdictCell({ e, product }: { e?: RemediationEntry; product?: ProductRemediationEntry }) {
  if (e) return <VerdictTag o={diagnosticOutcome(e)} />;
  if (product?.outcome === "confirmed") return <VerdictTag o="confirmed" text="E③ 확정" />;
  return <span className={s.help}>—</span>;
}

/** 원래 보고서의 조치 목록(뒤 회차 없이). 탭을 둘지 정한다 */
function useFollowupBase(task: string, enabled: boolean): Poll<FollowupPage> {
  return usePoll((signal) => readFollowup(task, undefined, undefined, signal), [task], { enabled });
}

/**
 * 이행점검할 조치가 없다고 봐도 되는 읽기 결과: 저장된 조치 0개이거나, 서버가 조치 기록이 없다고 한 404.
 * 409(원본 결과 미준비 등)와 계약 밖 응답은 조치가 없는 것으로 단정하지 않고 읽기 실패로 보인다.
 * 탭은 늘 둔다 — 취약점이 없는 보고서에서 탭이 통째로 사라지면 기능이 없는 것처럼 보인다(사용자 12/01).
 */
function nothingToFollow(base: Poll<FollowupPage>): boolean {
  if (base.data) return base.data.items.length === 0;
  const e = base.error;
  return e instanceof ApiError && e.status === 404;
}

/** 같은 대상으로 뒤에 돌린 끝난 점검: 회차마다 물어 서버가 받아 준 것만(다른 대상 · 권한 없음 409 · 403 은 뺀다) */
function useLater(source: string, enabled: boolean): Poll<Later[]> & { rows: URLRunSummary[] } {
  const page = useUrlRuns((st) => st.page);
  const rows = (page?.runs ?? [])
    .filter((r) => endedURLRun(r) && r.report_available && r.task_id && Number(r.task_id) > Number(source))
    .sort((a, b) => Number(b.task_id) - Number(a.task_id))
    .slice(0, MAX_LATER_RUNS);
  const poll = usePoll(
    async (signal) => {
      const got = await Promise.all(
        rows.map(async (row): Promise<Later> => {
          try {
            const t = row.task_id as string;
            return { row, page: await readFollowup(source, t, t, signal), error: null };
          } catch (error) {
            return { row, page: null, error };
          }
        }),
      );
      return got.filter((x) => !(x.error instanceof ApiError && [403, 409].includes(x.error.status)));
    },
    [source, rows.map((r) => r.task_id).join(",")],
    { enabled: enabled && rows.length > 0 },
  );
  return { ...poll, rows };
}

/** 패널 이유 칸: '아직 판정하지 않음'은 아래 '마지막 판정'의 '판정 전'과 같은 말이라 두지 않는다 */
const shownReason = (i: FollowupItem) => !!i.reason && !(i.reason === "no_linked_review" && !i.review);

/**
 * 표 '판정 근거' 칸: 저장된 판정은 담당자 / 시각(+ 까닭), 판정 없는 조치는 까닭. 판본은 오른쪽 패널 '마지막 판정'에만 둔다
 * (사용자 12/15, OFFen 이행점검처럼 까닭과 시각만). 아직 판정하지 않은 조치도 '—' 대신
 * '아직 판정하지 않음'을 적는다(사용자 12/15, OFFen 이행점검의 '아직 점검하지 않았습니다.'처럼)
 */
function basisText(i: FollowupItem): string {
  const parts = [
    i.reason ? reasonText(i.reason) : null,
    i.review ? `${i.review.reviewer} / ${when(i.review.reviewed_at)}` : null,
  ].filter(Boolean);
  return parts.length ? parts.join(" / ") : "—";
}

/**
 * 종결 현황(사용자 11/30): 조치마다 조치 확인 / 여전히 취약 / 확인 불가 / 미점검을 쌓은 막대 하나와 '%'.
 * % = 조치 확인 / 전체 — 여전히 취약, 확인 불가는 아직 닫히지 않은 조치다. 제목 '종결 현황'과 % 옆 '종결' 글자는 뺐고,
 * '조치 n건 기준 / 비교 회차 #n' 줄 대신 비교한 점검의 주소만 둔다(사용자 12/15 — 레일 점검 줄처럼 주소, 괄호 붙은 점검 이름은
 * 쓰지 않는다. 조치 수는 아래 '전체 n'과 같다). 서버는 같은 대상끼리만 비교하므로 원래 점검 주소(target_url)와 같다
 */
function ClosureBar({ page, name }: { page: FollowupPage; name: string }) {
  const total = page.items.length;
  const fixed = stateCount(page, "fixed");
  const pct = total ? Math.round((fixed / total) * 100) : 0;
  return (
    <section className={s["fu-close"]} aria-label="종결 현황">
      {/* 시연 화면용 요약(12/15): 왼쪽 주소와 큰 %, 오른쪽 결과마다 아이콘 붙은 숫자 칸(범례를 겸함), 밑에 칸 색 그대로 막대 */}
      <div className={s["fu-close-h"]}>
        <b className={s["fu-close-t"]}>{name}</b>
        <span className={s["fu-pct"]}>{`${pct}%`}</span>
      </div>
      <ul className={s["fu-stats"]}>
        {FOLLOWUP_STATES.map((st) => (
          <li key={st} className={s[`fu-stat-${st}`]}>
            <span className={s["fu-sic"]}>
              <StateIcon st={st} />
            </span>
            <span className={s["fu-stat-l"]}>{STATE_TEXT[st]}</span>
            <b className={s["fu-stat-n"]}>{stateCount(page, st)}</b>
          </li>
        ))}
      </ul>
      <div className={s["fu-bar"]} aria-hidden="true">
        {FOLLOWUP_STATES.map((st) => {
          const n = stateCount(page, st);
          return n ? <span key={st} className={s[`fu-seg-${st}`]} style={{ flexGrow: n }} /> : null;
        })}
      </div>
    </section>
  );
}

/** 조치 하나의 오른쪽 패널: 원래 조치와 판정 저장 */
function FollowupPanel({
  source,
  current,
  page,
  item,
  onSaved,
}: {
  source: string;
  current: string;
  page: FollowupPage;
  item: FollowupItem;
  onSaved: (p: FollowupPage) => void;
}) {
  const evidence = evidenceFor(item, page.current);
  const kinds = [...new Set(item.original_requests.map((r) => r.vuln_class).filter(Boolean))].join(", ");
  // 지금 결과는 표와 같은 상태로: 판정 전 조치를 서버 값(inconclusive) 그대로 '확인 불가'로 보이지 않는다(절대규칙 5)
  const state = followupState(item);
  // 담당자가 직접 고르게 미리 고르지 않는다 — 저장된 판정이 아직 유효하면 그 판정, 근거가 하나뿐이면 그 근거만 채운다
  const kept = item.review && item.reason !== "review_evidence_changed";
  const [result, setResult] = useState<FollowupResult | null>(kept ? item.result : null);
  const [pick, setPick] = useState<string>(() => {
    const saved = item.review?.step_id;
    if (saved && evidence.some((e) => e.obs.step_id === saved)) return saved;
    return evidence.length === 1 ? evidence[0].obs.step_id : "";
  });
  const [comparable, setComparable] = useState(false);
  const [criteria, setCriteria] = useState(false);
  const [reason, setReason] = useState<InconclusiveReason>(() =>
    kept && INCONCLUSIVE_REASONS.includes(item.reason as InconclusiveReason)
      ? (item.reason as InconclusiveReason)
      : "insufficient_evidence",
  );
  const [busy, setBusy] = useState(false);
  const [msg, setMsg] = useState<{ text: string; err: boolean } | null>(null);
  const chosen = evidence.find((e) => e.obs.step_id === pick);
  const withEvidence = result === "fixed" || result === "reproduced";
  const ready =
    result !== null &&
    canReview(page.current_scope) &&
    !!item.original_digest &&
    (withEvidence ? !!chosen && comparable && (result !== "fixed" || criteria) : true);
  let saveLabel = item.review ? "판정 고쳐 저장" : "판정 저장";
  if (busy) saveLabel = "저장하는 중…";
  const save = () => {
    if (!ready || busy || !item.original_digest || result === null) return;
    setBusy(true);
    setMsg(null);
    saveFollowupReview(source, current, {
      entry_id: item.entry_id,
      record_id: item.record_id,
      original_digest: item.original_digest,
      ...(withEvidence && chosen
        ? {
            evidence_entry_id: chosen.finding.entry_id,
            step_id: chosen.obs.step_id,
            binding_digest: chosen.obs.binding_digest,
          }
        : {}),
      outcome: result,
      ...(withEvidence ? {} : { reason }),
      conditions_comparable: withEvidence && comparable,
      all_criteria_met: result === "fixed" && criteria,
      expected_revision: item.review ? item.review.revision : 0,
    })
      // 저장(PUT)은 계약상 current_task 만 받아 응답에 추가 발견(general)이 없다 — 같은 회차로 한 번 다시 읽어 바꿔 끼운다.
      // 다시 읽기가 실패해도 저장은 된 것이라 저장 응답으로 그린다
      .then((p) => readFollowup(source, current, current).catch(() => p))
      .then((p) => {
        onSaved(p);
        setMsg({ text: "판정을 저장했어요.", err: false });
      })
      .catch((e: unknown) => {
        const conflict = e instanceof ApiError && e.status === 409;
        setMsg({
          text: conflict
            ? "보고서 / 관찰 / 승인 상태가 바뀌어 저장하지 않았어요. 다시 읽은 뒤 판정해 주세요."
            : `판정을 저장하지 못했어요${e instanceof ApiError ? ` (HTTP ${e.status})` : ""}.`,
          err: true,
        });
      })
      .finally(() => setBusy(false));
  };
  return (
    <section className={s["fu-panel"]} aria-label={`이행점검 ${item.title}`}>
      <div className={s["vi-head"]}>
        <div>
          <div className={s.eyebrow}>이행점검</div>
          <h2>{item.title}</h2>
        </div>
        <CloseInspButton label="이행점검 상세" />
      </div>
      <Isec t="지금 결과">
        <Kv
          rows={[
            [
              "결과",
              <span key="r" className={cx(s.tag, s[RESULT_TONE[state]])}>
                <StateIcon st={state} />
                {STATE_TEXT[state]}
              </span>,
            ],
            ...(shownReason(item) ? ([["이유", reasonText(item.reason as string)]] as [string, ReactNode][]) : []),
            ["마지막 판정", item.review ? `${item.review.reviewer} / ${when(item.review.reviewed_at)}` : "판정 전"],
          ]}
        />
      </Isec>
      <Isec t="원래 조치">
        <Kv
          rows={[
            // 유형은 요청 줄 끝에 붙이지 않고 따로(12/15) — 좁은 패널에서 '/ idor'가 글자 중간에서 꺾이던 것
            ...(kinds ? ([["취약점 유형", kinds]] as [string, ReactNode][]) : []),
            ["원래 관찰", item.original_observation || "—"],
            [
              "원래 요청",
              item.original_requests.length ? (
                <span key="req" className={s["fu-mono"]}>
                  {item.original_requests.map((r) => `${r.method} ${r.path}`).join("\n")}
                </span>
              ) : (
                "비교할 원래 요청 없음"
              ),
            ],
          ]}
        />
        {item.criteria.length ? (
          <>
            <h4 className={s["fu-h"]}>검증 기준</h4>
            <ul className={s["fu-list"]}>
              {item.criteria.map((c) => (
                <li key={c}>{c}</li>
              ))}
            </ul>
          </>
        ) : null}
        {item.requested_changes.length ? (
          <>
            <h4 className={s["fu-h"]}>요청한 변경</h4>
            <ul className={s["fu-list"]}>
              {item.requested_changes.map((c) => (
                <li key={c}>{c}</li>
              ))}
            </ul>
          </>
        ) : null}
      </Isec>
      <Isec t="판정">
        {!canReview(page.current_scope) ? (
          <p
            className={s.err}
          >{`${SCOPE_TEXT[page.current_scope.state] ?? page.current_scope.state} — 지금은 판정을 저장할 수 없어요.`}</p>
        ) : null}
        {!item.original_digest ? <p className={s.err}>원래 조치 판본을 확인할 수 없어 판정할 수 없어요.</p> : null}
        <fieldset className={s["fu-set"]}>
          <legend>근거 관찰(후속 점검에서 같은 요청)</legend>
          {evidence.length ? (
            evidence.map(({ finding, obs }) => (
              <label key={obs.step_id} className={cx(s["fu-opt"], s["fu-ev"])}>
                <input type="radio" name="fuEv" checked={pick === obs.step_id} onChange={() => setPick(obs.step_id)} />
                <span>
                  <span
                    className={s["fu-mono"]}
                  >{`#${obs.number} ${obs.method} ${obs.path} / ${obs.http_status}`}</span>
                  <span className={s.help}>{` ${finding.title}`}</span>
                </span>
              </label>
            ))
          ) : (
            <p className={s.help}>판정에 쓸 수 있는 같은 요청 관찰이 없어 '확인 불가'로만 판정할 수 있어요.</p>
          )}
        </fieldset>
        <fieldset className={s["fu-set"]}>
          <legend>결과</legend>
          {/* 고르면 표의 결과 딱지 색으로 칠하는 단추 셋(12/15, 시연 화면에서 고른 결과가 바로 보이게) */}
          <div className={s["fu-choices"]}>
            {FOLLOWUP_RESULTS.map((r) => (
              <label key={r} className={cx(s["fu-choice"], s[`fu-choice-${r}`])}>
                <input
                  type="radio"
                  name="fuRes"
                  checked={result === r}
                  disabled={r !== "inconclusive" && !evidence.length}
                  onChange={() => setResult(r)}
                />
                <StateIcon st={r} />
                <span>{RESULT_TEXT[r]}</span>
              </label>
            ))}
          </div>
        </fieldset>
        {withEvidence ? (
          <div className={s["fu-set"]}>
            <label className={s["fu-opt"]}>
              <input type="checkbox" checked={comparable} onChange={(e) => setComparable(e.target.checked)} />
              <span>계정 / 입력 등 조건이 원래 관찰과 같아요</span>
            </label>
            {result === "fixed" ? (
              <label className={s["fu-opt"]}>
                <input type="checkbox" checked={criteria} onChange={(e) => setCriteria(e.target.checked)} />
                <span>검증 기준을 모두 만족해요</span>
              </label>
            ) : null}
          </div>
        ) : (
          <label className={s["fu-set"]}>
            <span className={s.help}>확인 불가 이유</span>
            <select className={s.inp} value={reason} onChange={(e) => setReason(e.target.value as InconclusiveReason)}>
              {INCONCLUSIVE_REASONS.map((r) => (
                <option key={r} value={r}>
                  {REASON_TEXT[r]}
                </option>
              ))}
            </select>
          </label>
        )}
        <div className={s.acts}>
          <button className={cx(s.btn, s.pri)} type="button" disabled={!ready || busy} onClick={save}>
            {saveLabel}
          </button>
        </div>
        {msg ? (
          <p className={msg.err ? s.err : s.help} role={msg.err ? "alert" : "status"}>
            {msg.text}
          </p>
        ) : null}
      </Isec>
    </section>
  );
}

/**
 * 보고서 [이행점검] 탭의 상태 · 화면 묶음. 보고서 화면은 showTab 으로 탭을 두고, body 를 탭 안에, panel 을 오른쪽 패널에 둔다.
 * 고른 뒤 회차 · 조치는 이 원래 작업에서만 쓴다.
 */
export function useReportFollowup(
  source: string,
  visible: boolean,
  active: boolean,
  openInsp: () => void,
  /** 원래 보고서의 취약점(표의 위험도 · 원래 판정). 조치의 entry_id 로 잇는다 */
  entries: readonly RemediationEntry[] | undefined = undefined,
  productEntries: readonly ProductRemediationEntry[] | undefined = undefined,
  /** 조치 자료(원래 보고서) 읽기가 실패했는가 — 프로그램 재현 칸이 '—'만 남기지 않고 까닭을 보인다 */
  remediationFailed = false,
) {
  const base = useFollowupBase(source, visible);
  const none = nothingToFollow(base);
  const later = useLater(source, visible && active && !!base.data && !none);
  const [sel, setSel] = useState<{ source: string; item: string | null }>({ source, item: null });
  const [saved, setSaved] = useState<Record<string, FollowupPage>>({});
  // 프로그램 재현 칸에서 고른 조치(위 담당자 표의 고른 조치와 하나만 연다 — 두 실행 목적을 한 패널에 섞지 않는다)
  const [prog, setProg] = useState<{ source: string; entry: string | null }>({ source, entry: null });
  const program = useProgramFollowups(source, visible && active && !!base.data && !none);
  // 표 거르기(결과 칩) · 찾기(취약점 이름 · 경로)
  const [only, setOnly] = useState<FollowupState | null>(null);
  const [query, setQuery] = useState("");
  const mine = sel.source === source ? sel : { source, item: null };
  const runs = (later.data ?? []).map((x) =>
    x.page && saved[x.row.task_id as string] ? { ...x, page: saved[x.row.task_id as string] } : x,
  );
  const usable = runs.filter((x) => x.page);
  // 이 대상으로 뒤에 돌린 끝난 점검 중 가장 최근 것과 비교한다. 고르는 칸은 뺐다(사용자 12/15 — 다시 점검한 회차로 하는 일이라 따로 정할 까닭이 없음)
  const chosen = usable[0] ?? null;
  const page = chosen?.page ?? null;
  const item = page && mine.item ? (page.items.find((i) => i.entry_id === mine.item) ?? null) : null;
  const progEntry = prog.source === source ? prog.entry : null;
  // 프로그램 재현 조치를 오른쪽 패널로 연다(위 담당자 표의 고른 조치는 닫는다). 아래 칸 줄과 맨 위 진행 줄이 같이 쓴다
  const pickProgram = (id: string) => {
    setProg({ source, entry: id });
    setSel({ ...mine, item: null });
    openInsp();
  };
  const progItem = progEntry ? (base.data?.items.find((i) => i.entry_id === progEntry) ?? null) : null;
  const entryOf = (id: string) => entries?.find((e) => e.entry_id === id);
  const sevRank = (i: FollowupItem) => {
    const e = entryOf(i.entry_id);
    const k = e ? sevKey(entrySeverity(e) ?? "") : null;
    return k ? SEV_ORDER.indexOf(k) : SEV_ORDER.length;
  };

  let body: ReactNode;
  if (none)
    body = (
      <p className={s.empty}>이행점검 대상에 넣은 취약점이 없어요. 취약점 상세의 [대상에 넣기]로 넣을 수 있어요.</p>
    );
  else if (base.error && !base.data)
    body = (
      <p
        className={s.err}
      >{`이행점검 정보를 읽지 못했어요${base.error instanceof ApiError ? ` (HTTP ${base.error.status})` : ""}.`}</p>
    );
  else if (!base.data || (later.rows.length > 0 && !later.data))
    body = <p className={s.empty}>이행점검 정보를 읽는 중</p>;
  else {
    const scope = base.data.current_scope;
    const failed = runs.filter((x) => !x.page);
    // 위 줄엔 대상 승인 문제와 읽지 못한 회차만 남긴다('조치 n개'는 뺐다, 사용자 12/15)
    const notes = [
      scope.state === "review_required" ? null : (SCOPE_TEXT[scope.state] ?? scope.state),
      failed.length ? `읽지 못한 회차 ${failed.length}개` : null,
    ]
      .filter(Boolean)
      .join(" / ");
    const q = query.trim().toLowerCase();
    const rows = (page?.items ?? [])
      .filter((i) => !only || followupState(i) === only)
      .filter(
        (i) =>
          !q ||
          i.title.toLowerCase().includes(q) ||
          i.original_requests.some((r) => `${r.method} ${r.path}`.toLowerCase().includes(q)),
      )
      .sort((a, b) => sevRank(a) - sevRank(b) || a.title.localeCompare(b.title, "ko"));
    body = (
      <div className={s["fu-wrap"]}>
        <ProgramRunLine items={base.data.items} requests={program.data} onPick={pickProgram} />
        {notes ? (
          <div className={s["fu-top"]}>
            <span className={s.help}>{notes}</span>
          </div>
        ) : null}
        {!runs.length ? (
          <p className={s.empty}>
            이 대상으로 뒤에 돌린 점검이 없어요. 완료된 점검의 [이 주소로 다시 점검]으로 다시 점검하면 여기에 나와요.
          </p>
        ) : null}
        {page && chosen ? (
          <>
            <ClosureBar page={page} name={urlHost(page.target_url)} />
            <div className={s["fu-tools"]}>
              {/* 결과 거르기는 OFFen 이행점검처럼 드롭다운 하나(사용자 12/15). 수는 위 범례에 있어 다시 적지 않는다 */}
              <label className={s["fu-filter"]}>
                <span>이행점검 결과</span>
                <select
                  aria-label="이행점검 결과 거르기"
                  value={only ?? ""}
                  onChange={(e) => setOnly(FOLLOWUP_STATES.find((st) => st === e.target.value) ?? null)}
                >
                  <option value="">전체</option>
                  {FOLLOWUP_STATES.map((st) => (
                    <option key={st} value={st}>
                      {STATE_TEXT[st]}
                    </option>
                  ))}
                </select>
              </label>
              <input
                type="search"
                className={s["fu-find"]}
                aria-label="취약점 이름 / 경로 찾기"
                placeholder="취약점 이름 / 경로"
                value={query}
                onChange={(e) => setQuery(e.target.value)}
              />
            </div>
            <section className={s["fu-table"]} aria-label="조치별 이행점검 결과">
              <div className={s["fu-th"]} aria-hidden="true">
                <span className={s["fu-thc"]}>위험도</span>
                <span>취약점</span>
                <span className={s["fu-thc"]}>이행점검 결과</span>
                <span>판정 근거</span>
                <span className={s["fu-thc"]}>판정</span>
                <span />
              </div>
              {rows.length ? (
                <ul className={s["fu-rows"]}>
                  {rows.map((i) => {
                    const e = entryOf(i.entry_id);
                    const product = productEntries?.find((p) => p.entry_id === i.entry_id);
                    const k = e ? sevKey(entrySeverity(e) ?? "") : null;
                    const st = followupState(i);
                    const req = i.original_requests[0];
                    return (
                      <li key={i.entry_id}>
                        <button
                          type="button"
                          className={s["fu-row"]}
                          aria-current={item?.entry_id === i.entry_id ? "true" : undefined}
                          onClick={() => {
                            setSel({ source, item: i.entry_id });
                            setProg({ source, entry: null });
                            openInsp();
                          }}
                        >
                          <span className={s["fu-sevc"]}>
                            {e ? (
                              <span className={cx(s.sev, k ? s[k] : s["sev-none"])}>{entrySeverityLabel(e)}</span>
                            ) : (
                              <span className={s.help}>—</span>
                            )}
                          </span>
                          <span className={s["fu-name"]}>
                            <b>{i.title}</b>
                            {req ? (
                              <span className={cx(s["fu-mono"], s["fu-path"])}>{`${req.method} ${req.path}`}</span>
                            ) : null}
                          </span>
                          <span className={s["fu-cc"]}>
                            {/* OFFen 처럼 아직 안 본 조치(미점검)는 딱지 없이 글자만, 판정이 난 것만 딱지(사용자 12/15) */}
                            {st === "pending" ? (
                              <span className={s.help}>{STATE_TEXT[st]}</span>
                            ) : (
                              <span className={cx(s.tag, s[RESULT_TONE[st]])}>
                                <StateIcon st={st} />
                                {STATE_TEXT[st]}
                              </span>
                            )}
                          </span>
                          <span className={s.help}>{basisText(i)}</span>
                          <span className={s["fu-cc"]}>
                            <VerdictCell e={e} product={product} />
                          </span>
                          <Icon name="chev" className={s["fu-go"]} />
                        </button>
                      </li>
                    );
                  })}
                </ul>
              ) : (
                <p className={cx(s.empty, s["fu-none"])}>맞는 조치가 없어요</p>
              )}
            </section>
          </>
        ) : null}
        <ProgramSection
          items={base.data.items}
          entries={entries}
          productEntries={productEntries}
          remediationFailed={remediationFailed}
          poll={program}
          picked={progEntry}
          onPick={pickProgram}
        />
      </div>
    );
  }

  const reviewPanel: ReactNode =
    page && item && chosen?.row.task_id ? (
      <FollowupPanel
        key={`${chosen.row.task_id}:${item.entry_id}:${item.review?.revision ?? 0}`}
        source={source}
        current={chosen.row.task_id}
        page={page}
        item={item}
        onSaved={(p) => setSaved((m) => ({ ...m, [chosen.row.task_id as string]: p }))}
      />
    ) : (
      <>
        {/* 제목 '조치를 고르세요'는 뺌(사용자 12/14) — 빈 칸은 닫기 버튼을 오른쪽에 두려고 남긴다 */}
        <div className={s["vi-head"]}>
          <div />
          <CloseInspButton label="이행점검 상세" />
        </div>
        <p className={s.empty}>가운데 조치를 누르면 여기서 원래 조치를 보고 판정해요.</p>
      </>
    );
  const panel: ReactNode = progItem ? (
    <ProgramPanel
      key={progItem.entry_id}
      task={source}
      item={progItem}
      productEntry={productEntries?.find((e) => e.entry_id === progItem.entry_id)}
      request={program.data ? latestProgramFor(program.data, progItem.entry_id) : null}
      loaded={!!program.data && !program.error}
      reload={program.reload}
    />
  ) : (
    reviewPanel
  );
  return {
    /** 탭 이름 옆 수: 읽은 뒤에만(0 도 보인다 — 취약점 목록 0 과 같게), 못 읽었으면 null */
    count: base.data ? base.data.items.length : null,
    body,
    panel,
    /** 원래 작업의 조치 목록을 다시 읽는다(보고서에서 조치를 저장한 뒤 탭 수 · 항목이 바로 맞게) */
    reload: base.reload,
    /** 오른쪽 패널을 맨 위로 올릴 열쇠(고른 회차 · 조치) */
    pickKey: progItem ? `prog:${progItem.entry_id}` : `${chosen?.row.task_id ?? ""}:${item?.entry_id ?? ""}`,
  };
}
