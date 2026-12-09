"use client";

// 취약점 상세의 '선택 검증' 칸(#950 이동찬, 계약 selected-candidate-llm-verification — 사용자 11/26 '검증기 계획대로').
// 검토 필요로 남은 비 IDOR 후보를 운영자가 골라: 모델 분석 → 업무 질문 답 → 새 요청 계획 → 운영자 승인 · 거부 → E② 로 보냄 → 모델 판정.
// 처리 상태와 판정은 다른 칸이고, 모델 판정은 프로그램 확정(E③)과 다른 딱지로 둔다 — 분석 준비 · 승인됨을 확정처럼 그리지 않는다.
// 보내기는 서버가 계획 판본 · 대상 승인 · E② 로 다시 검사한다(화면은 결정만 전한다).

import { type ReactNode, useEffect, useState } from "react";

import { ApiError } from "@/lib/diagnosis/api";

import { cx } from "../../lib/cx";
import { getCandidateAccessPolicy } from "../../live/accessPolicy";
import {
  ACCESS_REVIEW_METHOD,
  ACCESS_REVIEW_VERDICT_TEXT,
  type AuthPreparation,
  accessClassText,
  accessDirectionShown,
  accessDirectionText,
  accessResultText,
  answerQuestion,
  CANCELABLE,
  cancelVerification,
  decidePlan,
  errorText,
  isOpen,
  makePlan,
  newRequestKey,
  type ProcessState,
  REASON_TEXT,
  readVerifications,
  requestVerification,
  type SourceRef,
  STATE_TEXT,
  VERDICT_TEXT,
  type Verification,
  type VerificationPage,
  WAITING_STATES,
} from "../../live/candidateVerification";
import { dateTimeOf } from "../../live/map";
import { candidateIdOf } from "../../live/productVerdicts";
import { usePoll } from "../../live/usePoll";
import { Kv } from "../../ui/parts";
import s from "../../workbench.module.css";
import { AccessPolicyBox } from "./AccessPolicyBox";

/** 끝나지 않은 검증을 다시 읽는 간격(ms) */
const ACTIVE_POLL_MS = 4000;
/** 성공 안내를 보이는 시간(ms) — 상태가 넘어간 뒤 지난 안내가 남지 않게. 오류는 다음 동작까지 남긴다 */
const NOTICE_MS = 6000;

/** 단계 줄: 요청 → 분석 → 계획 승인 → 보냄 → 판정 */
const STEPS = ["요청", "분석", "계획 승인", "보냄", "판정"] as const;
const STEP_OF: Readonly<Record<ProcessState, number>> = {
  requested: 0,
  checking_stored_evidence: 1,
  analysis_ready: 1,
  awaiting_approval: 2,
  rejected: 2,
  approved: 3,
  running: 3,
  evidence_ready: 3,
  assessing: 4,
  completed: 4,
  failed: -1,
  cancelled: -1,
  expired: -1,
};
const STATE_TONE: Partial<Record<ProcessState, string>> = {
  analysis_ready: "ap",
  awaiting_approval: "ap",
  failed: "deny",
  rejected: "out",
  cancelled: "out",
  expired: "out",
};
const reasonText = (code: string) => REASON_TEXT[code] ?? code;
/** 인증 미확인 끝 사유(서버 CandidateAuthContrastMissing) */
const AUTH_CONTRAST_MISSING = "candidate_auth_contrast_missing";
const when = (iso: string | null | undefined) => (iso ? dateTimeOf(iso).slice(5, 16).replace("-", "/") : "—");

function Steps({ v }: { v: Verification }) {
  const at = STEP_OF[v.latest.process_state];
  // 저장 관찰만으로 판정한 길(stored_*)은 계획 승인 · 보냄을 건너뛴다
  const stored = v.latest.reason.startsWith("stored_");
  return (
    <ol className={s["cv-steps"]} aria-label="검증 단계">
      {STEPS.map((label, i) => {
        const skipped = stored && (i === 2 || i === 3);
        const done = at > i || (v.latest.process_state === "completed" && i === 4);
        return (
          <li
            key={label}
            className={cx(
              done && s.done,
              at === i && v.latest.process_state !== "completed" && s.cur,
              skipped && s.skip,
            )}
            aria-current={at === i ? "step" : undefined}
          >
            {skipped ? `${label}(건너뜀)` : label}
          </li>
        );
      })}
    </ol>
  );
}

function Sources({ refs }: { refs: SourceRef[] }) {
  if (!refs.length) return <>—</>;
  return (
    <ul className={s["cv-src"]}>
      {refs.map((r) => (
        <li key={`${r.call_ref}:${r.attempt_ref}`} title={r.observation_digest}>
          {`${r.call_ref} · ${r.attempt_ref}`}
        </li>
      ))}
    </ul>
  );
}

/** 완료된 결과: 모델 판정 딱지(프로그램 확정과 다름) + 판정 근거 */
function Result({ v }: { v: Verification }) {
  const f = v.final;
  const verdict = f?.verdict ?? v.latest.verdict;
  const code = f ? f.verdictCode : v.latest.verdictCode;
  return (
    <>
      <p className={s["cv-verdict-row"]}>
        <span className={cx(s["cv-mv"], verdict && s[`cv-${verdict}`])}>
          {verdict ? VERDICT_TEXT[verdict] : `모르는 판정(${code ?? "—"})`}
        </span>
        <span className={s.help}>모델 판정이에요 — 프로그램 확정(E③)과 따로 세요.</span>
      </p>
      {f ? (
        <Kv
          rows={[
            ["판단", f.claim || "—"],
            ["이유", f.reason || "—"],
            ["정상일 가능성", f.normal_explanation || "—"],
            ["한계", f.limitations || "—"],
            ["수정 권고", f.remediation || "—"],
            ["검증 기준", f.verification_criteria || "—"],
            ["근거 관찰", <Sources key="src" refs={f.sources} />],
          ]}
        />
      ) : (
        <Kv rows={[["근거 관찰", <Sources key="src" refs={v.latest.sources} />]]} />
      )}
    </>
  );
}

type Act = (run: () => Promise<unknown>, done?: string) => void;

/** 분석 준비: 모델 제안 · 업무 질문 답 · [실행 계획 만들기] */
function AnalysisStep({ v, act, busy, ids }: { v: Verification; act: Act; busy: boolean; ids: [string, string] }) {
  const a = v.analysis;
  const [drafts, setDrafts] = useState<Record<number, string>>({});
  if (!a) return <p className={s.help}>분석 기록을 아직 읽지 못했어요.</p>;
  const answered = new Map(v.answers.map((x) => [x.question_index, x]));
  return (
    <>
      <Kv
        rows={[
          ["모델 주장", a.claim || "—"],
          ["정상일 가능성", a.normal_explanation || "—"],
          ["한계", a.limitations || "—"],
        ]}
      />
      {a.actions.length ? (
        <>
          <h4 className={s["cv-h"]}>모델이 제안한 확인</h4>
          <ul className={s["cv-list"]}>
            {a.actions.map((x) => (
              <li key={`${x.method} ${x.path_hint} ${x.purpose}`}>
                <span className={s["cv-mono"]}>{`${x.method} ${x.path_hint}`}</span>
                {x.purpose ? ` — ${x.purpose}` : ""}
              </li>
            ))}
          </ul>
        </>
      ) : null}
      {a.business_questions.length ? (
        <>
          <h4 className={s["cv-h"]}>업무 질문</h4>
          <ol className={s["cv-qs"]}>
            {a.business_questions.map((q, i) => {
              const n = i + 1;
              const got = answered.get(n);
              return (
                <li key={q}>
                  <p>{q}</p>
                  {got ? (
                    <p className={s["cv-ans"]}>{got.answer}</p>
                  ) : (
                    <div className={s["cv-ansbox"]}>
                      <textarea
                        className={s.inp}
                        aria-label={`질문 ${n} 답`}
                        rows={2}
                        maxLength={2000}
                        value={drafts[n] ?? ""}
                        onChange={(e) => setDrafts((d) => ({ ...d, [n]: e.target.value }))}
                      />
                      <button
                        className={cx(s.btn, s.sm)}
                        type="button"
                        disabled={busy || !(drafts[n] ?? "").trim()}
                        onClick={() =>
                          act(
                            () => answerQuestion(ids[0], ids[1], v.id, a.digest, n, (drafts[n] ?? "").trim()),
                            "답을 저장했어요.",
                          )
                        }
                      >
                        답 저장
                      </button>
                    </div>
                  )}
                </li>
              );
            })}
          </ol>
          <p className={s.help}>답은 업무 진술로 남고, 관찰한 결과로 세지 않아요.</p>
        </>
      ) : null}
      <div className={s.acts}>
        <button
          className={cx(s.btn, s.pri)}
          type="button"
          disabled={busy}
          onClick={() =>
            act(
              () => makePlan(ids[0], ids[1], v.id, a.digest),
              "실행 계획을 만들었어요. 보낼 요청을 확인하고 승인해 주세요.",
            )
          }
        >
          실행 계획 만들기
        </button>
      </div>
    </>
  );
}

/**
 * 로그인 준비 한 줄: 설정한 로그인 / 학습해 검증된 방법(준비 GET → 로그인 POST, 대상 요청 수). 값(아이디 · 비밀번호 · 세션 ·
 * CSRF)은 계획에 없다. 학습한 방법의 로그인 요청과 인증 대조 요청은 상한(max_requests = 행동 + 준비 요청 + 대조 요청)에
 * 들어간다(계약 selected-candidate-learned-login.md §1)
 */
function AuthPreparationText({ a }: { a: AuthPreparation }) {
  const login = `${a.method} ${a.exact_path}`;
  if (a.kind === "configured")
    return (
      <>
        {"설정한 로그인 · "}
        <span className={s["cv-mono"]}>{login}</span>
      </>
    );
  return (
    <>
      {"학습해 검증된 방법 · "}
      <span className={s["cv-mono"]}>{a.prep ? `${a.prep.method} ${a.prep.path} → ${login}` : login}</span>
      {` · 로그인 요청 ${a.requests ?? 1}개(상한에 포함)`}
      {a.contrast_requests ? ` · 인증 대조 요청 최대 ${a.contrast_requests}개(세션 없는 GET, 상한에 포함)` : null}
    </>
  );
}

/** 계획 승인 대기: 보낼 요청 · 로그인 준비 · 상한 · 기한, [승인하고 보내기] [거부] */
function PlanStep({ v, act, busy, ids }: { v: Verification; act: Act; busy: boolean; ids: [string, string] }) {
  const p = v.plan;
  const digest = v.plan_digest;
  if (!p || !digest) return <p className={s.help}>계획을 아직 읽지 못했어요.</p>;
  return (
    <>
      <h4 className={s["cv-h"]}>보낼 요청</h4>
      <ul className={s["cv-list"]} aria-label="보낼 요청">
        {p.actions.map((x, i) => {
          const q = x.query.length ? `?${x.query.map(([k, val]) => `${k}=${val}`).join("&")}` : "";
          return (
            // biome-ignore lint/suspicious/noArrayIndexKey: 계획 행동은 순서가 곧 식별자(같은 요청이 두 번 올 수 있음)
            <li key={i}>
              <span className={s["cv-mono"]}>{`${x.method} ${x.exact_path}${q}`}</span>
              {x.kind === "normal_control" ? <span className={cx(s.tag, s.out)}>정상 대조</span> : null}
              {x.purpose ? <span className={s.help}>{` ${x.purpose}`}</span> : null}
              {x.headers.length ? (
                <span
                  className={cx(s.help, s["cv-mono"])}
                >{` ${x.headers.map(([k, val]) => `${k}: ${val}`).join(" · ")}`}</span>
              ) : null}
            </li>
          );
        })}
      </ul>
      <Kv
        rows={[
          ...(p.auth_preparation
            ? ([["로그인 준비", <AuthPreparationText key="auth" a={p.auth_preparation} />]] as [string, ReactNode][])
            : []),
          ["계정", p.account ? "등록된 시험 계정으로" : "로그인 없이"],
          ["상한", `요청 ${p.max_requests}개 · ${p.duration_seconds}초`],
          ...(p.excluded_paths.length ? ([["제외 경로", p.excluded_paths.join(", ")]] as [string, ReactNode][]) : []),
          ["승인 기한", when(p.expires_at)],
        ]}
      />
      <div className={s.acts}>
        <button
          className={cx(s.btn, s.pri)}
          type="button"
          disabled={busy}
          onClick={() =>
            act(() => decidePlan(ids[0], ids[1], v.id, digest, "approved"), "승인했어요. 서버가 다시 검사한 뒤 보내요.")
          }
        >
          승인하고 보내기
        </button>
        <button
          className={s.btn}
          type="button"
          disabled={busy}
          onClick={() => act(() => decidePlan(ids[0], ids[1], v.id, digest, "rejected"), "계획을 거부했어요.")}
        >
          거부
        </button>
      </div>
    </>
  );
}

/**
 * 인증 미확인 끝(단계 7 failed/candidate_auth_contrast_missing): 승인한 요청은 다 보냈으나 인증 대조가 서지 않아 최종 모델을
 * 부르지 않았다. 실패 가운데 이것만 받은 관찰 참조를 남기므로 운영자가 '시도했다는 사실'을 볼 수 있게 보인다. 판정은 없고 후보의
 * 기존 판정이 그대로다(계약 selected-candidate-learned-login.md §6)
 */
function UnconfirmedEnd({ v }: { v: Verification }) {
  return (
    <>
      <Kv rows={[["받은 관찰", <Sources key="src" refs={v.latest.sources} />]]} />
      <p className={s.help}>이 관찰로는 판정하지 않았어요 — 후보의 기존 판정이 그대로예요.</p>
    </>
  );
}

/**
 * 사용자 선택형 접근통제 후속 검토(e3/v1)의 현재 상태. 단계는 선택 → 후속 실행 → 판정 셋이고, 판정은 프로그램(E③) 딱지다(모델
 * 판정과 따로 셈). 선택 뒤 조건 대기면 같은 칸 안에 권한 정책 확인 상자를 둔다(질문은 고른 뒤에만, selected-access-review §6).
 */
/** 후속 검토에서 다르게 읽히는 상태 글(선택 뒤 조건 대기 · 새 실행) */
const REVIEW_STATE_TEXT: Partial<Record<ProcessState, string>> = {
  requested: "조건 확인 · 대기",
  running: "후속 실행 중",
};

function ReviewCurrent({
  v,
  ids,
  act,
  busy,
  evidenceDigest,
}: {
  v: Verification;
  ids: [string, string];
  act: Act;
  busy: boolean;
  evidenceDigest: string;
}) {
  const st = v.latest.process_state;
  const code = v.latest.verdictCode;
  // 후속 검토 취소(R3): 선택 대기는 송신 없이 닫고, 실행 중이면 실행을 끊는다(보내는 중이던 요청도 끊겨 결과를 알 수 없고 다시 보내지 않음).
  // 실행 중 취소는 되돌릴 수 없어 한 번 더 확인한다(#1079 이경준 리뷰 참고). 대기 중 취소는 보낸 것이 없어 바로 닫는다
  const [confirmCancel, setConfirmCancel] = useState(false);
  const sendCancel = () => {
    setConfirmCancel(false);
    act(
      () => cancelVerification(ids[0], ids[1], v.id, null),
      st === "running"
        ? "취소를 보냈어요. 보내는 중이던 요청은 끊겨 결과를 알 수 없고, 다시 보내지 않아요."
        : "취소했어요. 대상에 보낸 요청은 없어요.",
    );
  };
  const cancelButton =
    st === "running" && confirmCancel ? (
      <>
        <span className={s.help}>
          실행 중이에요. 취소하면 보내는 중이던 요청은 끊겨 결과를 알 수 없게 되고 나머지는 보내지 않아요. 되돌릴 수
          없어요.
        </span>
        <button className={cx(s.btn, s.sm)} type="button" disabled={busy} onClick={sendCancel}>
          취소 확정
        </button>
        <button className={cx(s.btn, s.sm)} type="button" disabled={busy} onClick={() => setConfirmCancel(false)}>
          그만두기
        </button>
      </>
    ) : (
      <button
        className={cx(s.btn, s.sm)}
        type="button"
        disabled={busy}
        onClick={() => (st === "running" ? setConfirmCancel(true) : sendCancel())}
      >
        검증 취소
      </button>
    );
  return (
    <div className={s["cv-cur"]}>
      <p className={s["cv-state"]}>
        <span className={cx(s.tag, s[STATE_TONE[st] ?? "in"])}>{REVIEW_STATE_TEXT[st] ?? STATE_TEXT[st]}</span>
        <span>{reasonText(v.latest.reason)}</span>
        <span className={s.help}>{when(v.latest.at ?? v.requested_at)}</span>
      </p>
      {st === "completed" ? (
        <p className={s["cv-verdict-row"]}>
          <span className={cx(s["cv-mv"], code === "confirmed" ? s["cv-model_supported"] : undefined)}>
            {code ? (ACCESS_REVIEW_VERDICT_TEXT[code] ?? `모르는 판정(${code})`) : "—"}
          </span>
          <span className={s.help}>프로그램(E③) 판정이에요 — 모델 판정과 따로 세요.</span>
        </p>
      ) : null}
      {/* 완료에 함께 남긴 E③ 결과(결정안 §5): 실제로 보냈는지 · 비교 조회까지 봤는지와 그 사유 */}
      {st === "completed" && v.latest.accessResult ? (
        <p className={s.help}>{`재현 검증 근거: ${accessResultText(v.latest.accessResult)}`}</p>
      ) : null}
      {st === "requested" ? (
        <>
          <p className={s.help}>
            권한 정책 · 정책 선언 · 시험 계정 조건이 맞으면 새 실행에서 이 후보 하나만 확인해요. 조건이 맞기 전에는
            대상에 보내지 않아요.
          </p>
          <AccessPolicyBox task={ids[0]} entryId={`candidate-${ids[1]}`} />
          {v.request_key ? (
            <div className={s.acts}>
              <button
                className={cx(s.btn, s.sm)}
                type="button"
                disabled={busy}
                onClick={() => {
                  const key = v.request_key;
                  if (!key) return;
                  // 같은 요청 키로 다시 보내면 새 이력 없이 서버가 조건을 다시 보고, 맞으면 이 후보 하나만 시작한다
                  act(
                    () => requestVerification(ids[0], ids[1], evidenceDigest, key, ACCESS_REVIEW_METHOD),
                    "조건을 다시 확인하도록 보냈어요.",
                  );
                }}
              >
                조건 다시 확인
              </button>
              {cancelButton}
            </div>
          ) : (
            <div className={s.acts}>{cancelButton}</div>
          )}
        </>
      ) : null}
      {st === "running" ? <div className={s.acts}>{cancelButton}</div> : null}
    </div>
  );
}

function Current({
  v,
  act,
  busy,
  ids,
  evidenceDigest,
}: {
  v: Verification;
  act: Act;
  busy: boolean;
  ids: [string, string];
  evidenceDigest: string;
}) {
  if (v.method === ACCESS_REVIEW_METHOD)
    return <ReviewCurrent v={v} ids={ids} act={act} busy={busy} evidenceDigest={evidenceDigest} />;
  const st = v.latest.process_state;
  let body: ReactNode = null;
  if (st === "analysis_ready") body = <AnalysisStep v={v} act={act} busy={busy} ids={ids} />;
  else if (st === "awaiting_approval") body = <PlanStep v={v} act={act} busy={busy} ids={ids} />;
  else if (st === "completed") body = <Result v={v} />;
  else if (st === "failed" && v.latest.reason === AUTH_CONTRAST_MISSING && v.latest.sources.length)
    body = <UnconfirmedEnd v={v} />;
  return (
    <div className={s["cv-cur"]}>
      <Steps v={v} />
      <p className={s["cv-state"]}>
        <span className={cx(s.tag, s[STATE_TONE[st] ?? "in"])}>{STATE_TEXT[st]}</span>
        <span>{reasonText(v.latest.reason)}</span>
        <span className={s.help}>{when(v.latest.at ?? v.requested_at)}</span>
      </p>
      {body}
      {CANCELABLE.includes(st) ? (
        <div className={s.acts}>
          <button
            className={cx(s.btn, s.sm)}
            type="button"
            disabled={busy}
            onClick={() =>
              act(
                () => cancelVerification(ids[0], ids[1], v.id, v.plan_digest),
                "취소를 보냈어요. 이미 보내는 중이던 요청은 끝까지 갈 수 있어요.",
              )
            }
          >
            검증 취소
          </button>
        </div>
      ) : null}
    </div>
  );
}

/**
 * 최근 시도가 현재 판정 근거가 아닐 때 한 줄(selected-access-review §6). 대상을 다시 보지 못한 재선택 · 대기 · 실행 중에는 앞선 결정
 * 시도가 보고서 · 분류 · 지도의 현재 판정으로 남는데, 카드 위에는 최근 시도만 보여 판정이 사라진 것처럼 읽혔다(#1103 이경준 리뷰).
 * 근거는 서버가 준 ID만 쓴다 — 없으면 아무것도 덧붙이지 않는다
 */
function DecisiveNote({
  latest,
  decisiveId,
  rows,
}: {
  latest: Verification;
  decisiveId: string | null;
  rows: readonly Verification[];
}) {
  if (!decisiveId || decisiveId === latest.id || latest.method !== ACCESS_REVIEW_METHOD) return null;
  const basis = rows.find((r) => r.id === decisiveId);
  const code = basis?.latest.verdictCode;
  const what = basis
    ? `이전 재현 검증(${when(basis.latest.at ?? basis.requested_at)} · ${code ? (ACCESS_REVIEW_VERDICT_TEXT[code] ?? `모르는 판정(${code})`) : "—"})`
    : "이전 재현 검증";
  const text = isOpen(latest.latest.process_state)
    ? `이번 검증이 끝나기 전까지 현재 판정은 ${what} 그대로예요.`
    : `현재 판정은 ${what} 그대로예요 — 이번 시도는 비교 조회까지 관찰한 결과가 없어 판정을 바꾸지 않았어요.`;
  return <p className={s.help}>{text}</p>;
}

/** 지난 검증(최근 것 빼고) — 접어 둔다. 현재 판정 근거 시도에는 딱지를 붙인다 */
function History({ rows, decisiveId }: { rows: Verification[]; decisiveId: string | null }) {
  if (!rows.length) return null;
  return (
    <details className={s["cv-hist"]}>
      <summary>{`이전 검증 ${rows.length}건`}</summary>
      <ul className={s["cv-list"]}>
        {rows.map((v) => (
          <li key={v.id}>
            <span className={cx(s.tag, s[STATE_TONE[v.latest.process_state] ?? "in"])}>
              {STATE_TEXT[v.latest.process_state]}
            </span>
            {/* 후속 검토(e3/v1)는 프로그램 판정 글로만 보인다 — 'insufficient'가 모델 판정 이름과 겹쳐 두 번 찍히지 않게 */}
            {v.method !== ACCESS_REVIEW_METHOD && v.latest.verdict ? (
              <span className={s["cv-mv"]}>{VERDICT_TEXT[v.latest.verdict]}</span>
            ) : null}
            {v.method === ACCESS_REVIEW_METHOD && v.latest.verdictCode ? (
              <span className={s["cv-mv"]}>
                {ACCESS_REVIEW_VERDICT_TEXT[v.latest.verdictCode] ?? `모르는 판정(${v.latest.verdictCode})`}
              </span>
            ) : null}
            {v.id === decisiveId ? <span className={cx(s.tag, s.in)}>현재 판정 근거</span> : null}
            <span className={s.help}>
              {` ${when(v.requested_at)} · ${reasonText(v.latest.reason)}${v.latest.accessResult ? ` — ${accessResultText(v.latest.accessResult)}` : ""}`}
            </span>
          </li>
        ))}
      </ul>
    </details>
  );
}

/** 요청 버튼 글: 접근통제 후보는 '재현 검증'(프로그램 확정), 그 밖은 모델 검증 */
function requestLabel(accessReview: boolean, again: boolean): string {
  if (accessReview) return again ? "다시 재현 검증 요청" : "이 후보 재현 검증";
  return again ? "다시 검증 요청" : "이 후보 검증 요청";
}

/** 새 검증 요청을 둘 수 있는가: 선택 검증 대상 후보이고 끝나지 않은 요청이 없을 때 */
const canRequest = (p: VerificationPage) =>
  p.automatic.reason === "selected_verification_required" &&
  !p.verifications.some((v) => isOpen(v.latest.process_state));

/**
 * 선택 검증 칸. 보고서 후보('candidate-<id>')만, 선택 검증 대상이거나 검증 기록이 있을 때만 둔다. 404(제품 관리 중계가 아님 ·
 * 후보 없음)는 두지 않는다.
 */
export function SelectedVerificationCard({ taskId, entryId }: { taskId: string; entryId: string }) {
  const candidate = candidateIdOf(entryId);
  if (candidate === null) return null;
  // 다른 후보로 바뀌면 안내 · 요청 키 · 입력을 새로(key 로 다시 그림)
  return <VerificationCard key={`${taskId}:${candidate}`} taskId={taskId} candidate={candidate} />;
}

function VerificationCard({ taskId, candidate }: { taskId: string; candidate: string }) {
  const [open, setOpen] = useState(false);
  // 종류를 읽지 못하면 검증 방법을 임의로 고르지 않는다.
  const [accessReview, setAccessReview] = useState<boolean | null>(null);
  // 기능 수준(BFLA) 후보는 프로그램 확정이 읽기 전용 권한 비교다(D1). 안내 문구만 다르다
  const [functionReview, setFunctionReview] = useState(false);
  // 객체 · 기능 수준이 모호한 접근통제 후보는 어느 검증 경로도 열지 않는다(서버도 거절)
  const [ambiguous, setAmbiguous] = useState(false);
  // 종류 조회 실패 · 다시 읽기(#1064 이경준 리뷰 P3): 한 번 실패하면 화면을 다시 열기 전까지 요청 버튼이 막히던 것을 다시 읽게 한다
  const [kindFailed, setKindFailed] = useState(false);
  const [kindTry, setKindTry] = useState(0);
  // 다시 읽는 동안: 실패 표시(버튼 · 빈 안내)는 그대로 두고 버튼만 잠깐 끈다. 전엔 누를 때마다 버튼이 사라지고 '읽는 중' 글로
  // 바뀌었다가 돌아와서, 계속 누르면 칸이 깜빡이고 줄이 바뀌었다(사용자 12/08)
  const [kindLoading, setKindLoading] = useState(false);
  // biome-ignore lint/correctness/useExhaustiveDependencies: kindTry 는 다시 읽기 트리거
  useEffect(() => {
    let live = true;
    setAccessReview(null);
    setFunctionReview(false);
    setAmbiguous(false);
    setKindLoading(true);
    getCandidateAccessPolicy(taskId, Number(candidate))
      .then((view) => {
        if (!live) return;
        setKindFailed(false);
        if (view.status === "kind_ambiguous") {
          setAmbiguous(true);
          return;
        }
        setAccessReview(view.kind === "object" || view.kind === "function");
        setFunctionReview(view.kind === "function");
      })
      .catch(() => {
        if (!live) return;
        setAccessReview(null);
        setKindFailed(true);
      })
      .finally(() => {
        if (live) setKindLoading(false);
      });
    return () => {
      live = false;
    };
  }, [taskId, candidate, kindTry]);
  const [busy, setBusy] = useState(false);
  const [msg, setMsg] = useState<{ text: string; err: boolean } | null>(null);
  const [requestKey, setRequestKey] = useState(newRequestKey);
  const poll = usePoll((signal) => readVerifications(taskId, candidate, null, signal), [taskId, candidate], {
    intervalMs: open ? ACTIVE_POLL_MS : 0,
  });
  const data = poll.data;
  const rows = [...(data?.verifications ?? [])].sort((x, y) => Number(y.id) - Number(x.id));
  // 운영자 입력을 기다리지 않는 진행 중 상태일 때만 몇 초마다 다시 읽는다
  const active = rows.some((v) => isOpen(v.latest.process_state) && !WAITING_STATES.includes(v.latest.process_state));
  useEffect(() => setOpen(active), [active]);
  useEffect(() => {
    if (!msg || msg.err) return;
    const t = window.setTimeout(() => setMsg(null), NOTICE_MS);
    return () => window.clearTimeout(t);
  }, [msg]);
  // 404 = 제품 관리 중계가 아님 · 후보 없음, 409 diagnosis_not_completed = 정상 종료가 아니거나 선택 검증 판이 아닌 회차
  // (조회에도 같은 검사) — 오류가 아니라 대상이 아니므로 칸을 두지 않는다
  const e = poll.error;
  if (e instanceof ApiError && (e.status === 404 || (e.status === 409 && e.message === "diagnosis_not_completed")))
    return null;
  const ids: [string, string] = [taskId, candidate];
  const act: Act = (run, done) => {
    if (busy) return;
    setBusy(true);
    setMsg(null);
    run()
      .then(() => setMsg(done ? { text: done, err: false } : null))
      .catch((e: unknown) => {
        // 저장 관찰만으로 판정할 수 있으면 계획 없이 진행 — 실패가 아니라 안내
        const info = e instanceof ApiError && e.message === "stored_evidence_assessment_pending";
        setMsg({ text: errorText(e), err: !info });
      })
      .finally(() => {
        setBusy(false);
        poll.reload();
      });
  };
  let titleText = "선택 검증";
  let requestHint = "후보 종류를 읽는 중이에요.";
  if (ambiguous)
    requestHint =
      "객체 수준(IDOR · BOLA)과 기능 수준(BFLA) 표기가 함께 있어 검증 경로를 정할 수 없어요. 이 후보는 확인되지 않은 상태로 남아요.";
  // 후보 종류를 못 읽었으면 안내 문장 없이 [후보 종류 다시 읽기] 버튼만 둔다(사용자 12/07 — 문장 빼기). 요청 버튼은 그대로 꺼 둔다
  else if (kindFailed) requestHint = "";
  if (accessReview === true) {
    titleText = "선택 검증 · 프로그램 확정";
    requestHint = functionReview
      ? "고른 기능 하나를 관리자 · 일반 회원 · 비로그인으로 조회만 해서 비교해요. 조회 전용으로 확인한 기능만 보내요."
      : "고른 후보만 새 실행으로 확인해요. 소유자 ID 칸을 선언한 종류면 기존 객체를 조회만 해서 비교하고, 시험 객체 생성이 필요하면 쓰기 동의한 대상에서만 보내요.";
  } else if (accessReview === false) {
    titleText = "선택 검증 · 모델";
    requestHint = "새 요청이 필요하면 계획을 따로 승인해야 보내요.";
  }
  const title = <h3>{titleText}</h3>;
  if (poll.error && !data)
    return (
      <section className={s.isec} aria-label="선택 검증">
        {title}
        <div className={cx(s.note, s.warn)} role="alert">
          <span
            className={s["lv-grow"]}
          >{`선택 검증 기록을 읽지 못했어요${poll.error instanceof ApiError ? ` (HTTP ${poll.error.status})` : ""}.`}</span>
          <button className={cx(s.btn, s.sm)} type="button" onClick={poll.reload}>
            다시 읽기
          </button>
        </div>
      </section>
    );
  if (!data) return null;
  const eligible = data.automatic.reason === "selected_verification_required";
  if (!eligible && !rows.length) return null;
  const [latest, ...older] = rows;
  const shownDirection = data.access_class ? accessDirectionShown(data.access_class) : undefined;
  return (
    <section className={s.isec} aria-label="선택 검증">
      {title}
      <p className={s.help}>
        {`저장 관찰 ${data.stored_evidence.observation_count}건 · ${reasonText(data.automatic.reason)}`}
      </p>
      {data.access_class ? <p className={s.help}>{`접근통제 분류 · ${accessClassText(data.access_class)}`}</p> : null}
      {shownDirection ? <p className={s.help}>{`비교한 계정 방향 · ${accessDirectionText(shownDirection)}`}</p> : null}
      {latest ? (
        <Current key={latest.id} v={latest} act={act} busy={busy} ids={ids} evidenceDigest={data.evidence_digest} />
      ) : null}
      {latest ? <DecisiveNote latest={latest} decisiveId={data.access_decisive_id} rows={rows} /> : null}
      {canRequest(data) ? (
        <div className={s.acts}>
          <button
            className={cx(s.btn, latest ? undefined : s.pri)}
            type="button"
            disabled={busy || accessReview === null}
            onClick={() =>
              act(
                async () => {
                  await requestVerification(
                    taskId,
                    candidate,
                    data.evidence_digest,
                    requestKey,
                    accessReview ? ACCESS_REVIEW_METHOD : "llm/v1",
                  );
                  setRequestKey(newRequestKey());
                },
                accessReview
                  ? "재현 검증을 요청했어요. 조건이 맞으면 프로그램이 이 후보 하나만 확인해요."
                  : "검증을 요청했어요. 모델이 저장된 관찰부터 분석해요.",
              )
            }
          >
            {requestLabel(accessReview === true, !!latest)}
          </button>
          {requestHint ? <span className={s.help}>{requestHint}</span> : null}
          {kindFailed ? (
            <button
              className={cx(s.btn, s.sm)}
              type="button"
              disabled={kindLoading}
              aria-busy={kindLoading}
              onClick={() => setKindTry((n) => n + 1)}
            >
              후보 종류 다시 읽기
            </button>
          ) : null}
        </div>
      ) : null}
      {msg ? (
        <p className={msg.err ? s.err : s.help} role={msg.err ? "alert" : "status"}>
          {msg.text}
        </p>
      ) : null}
      <History rows={older} decisiveId={data.access_decisive_id} />
    </section>
  );
}
