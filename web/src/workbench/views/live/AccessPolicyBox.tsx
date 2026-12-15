"use client";

// 후보 상세의 권한 정책 확인 상자(계약 docs/contracts/access-policy-confirmation.md). 노란 확인 상자(.brr / 머리줄 / kv 목록)다.
// 전엔 옆에 같은 모양의 '업무 규칙 검토' 상자가 있었는데 묻기만 하고 답할 길이 없어 뺐다(사용자 12/14). 실제 관찰을 질문보다 먼저 보인다.
// ※ 운영자에게 '취약점인가'를 묻지 않고 정상 권한 정책을 묻는다. 답은 송신 승인도 확정도 아니다. '잘 모르겠어요'면 후보는 그대로
//   '취약 의심 · 검토 필요'다. 서버가 접근통제 후보가 아니라고 하면(또는 이 경로가 없는 서버면) 상자를 두지 않는다.
// 정책 선언 화면을 없앤 뒤(12/15) 재현 검증의 비교 기준(신원 확인 경로 · 주인 칸)도 이 상자에서 묻는다(계약 selected-access-review
// §4-3). 모델이 원래 점검 응답에서 찾아 서버가 대조한 칸은 묻지 않고, 못 정한 칸만 모델 질문(없으면 고정 질문)으로 묻는다.

import { useEffect, useState } from "react";

import { ApiError } from "@/lib/diagnosis/api";

import { cx } from "../../lib/cx";
import {
  ACCESS_POLICY_CHOICES,
  ACCESS_POLICY_FAILURE_TEXT,
  ACCESS_POLICY_GAP_TEXT,
  ACCESS_POLICY_MISSING_TEXT,
  accessPolicyQuestion,
  answerCandidateAccessPolicy,
  answerCandidateAccessReviewSpec,
  type CandidateAccessPolicy,
  getCandidateAccessPolicy,
  type ReviewSpec,
  type ReviewSpecOrigin,
} from "../../live/accessPolicy";
import { Isec } from "../../ui/parts";
import s from "../../workbench.module.css";

const STATUS_TAG: Record<CandidateAccessPolicy["status"], string | null> = {
  not_access_control: null,
  // 객체 · 기능 수준이 모호한 후보는 정책을 묻지 않는다(검증 경로 없음)
  kind_ambiguous: null,
  observation_unavailable: "검토 필요",
  // 다른 계정 참조 근거가 없어 자동 검증 경로가 없는 객체 수준 후보(재상 문구 확정 12/09)
  cross_account_reference_absent: "수동 검토",
  // 주장한 기능 요청이 없거나 성공하지 않아 자동 검증 경로가 없는 기능 수준 후보(같은 수동 검토 딱지)
  function_claim_absent: "수동 검토",
  function_claim_unsuccessful: "수동 검토",
  // 원본 관찰이 조회가 아니어서 정책을 답해도 후속 검토가 열리지 않는 후보(#1190, 사용자 결정 12/08)
  outside_read_scope: "조회 한정 범위 밖",
  policy_needed: "정책 확인 필요",
  policy_unknown: "정책 미확인 / 취약 의심",
  policy_available: "정책 확인됨",
};

// 자동 검증 경로가 없어 질문 없이 수동 검토로 두는 상태(원본 관찰 없음이 정상이라 '실제 관찰' 줄을 그리지 않음)
const MANUAL_REVIEW_STATUSES: ReadonlySet<CandidateAccessPolicy["status"]> = new Set([
  "cross_account_reference_absent",
  "function_claim_absent",
  "function_claim_unsuccessful",
]);

const ROLE_TEXT = { member: "일반 회원", admin: "관리자" } as const;

const SPEC_ORIGIN_TEXT: Record<ReviewSpecOrigin, string> = {
  model_checked: "원래 점검 응답과 대조함",
  operator: "운영자 답",
  operator_reused: "이전에 답한 신원 확인을 다시 씀",
};

// 모델이 찾는 동안 · 찾기 전 다시 읽는 간격과 횟수(선택 직후 서버가 모델에 한 번 묻는다). 서버 모델 호출 시한(180초,
// selectedCandidateAnalysisTimeout)보다 길게 본다: 5초 × 48 = 240초
const SPEC_POLL_MS = 5000;
const SPEC_POLL_MAX = 48;

/** 비교 기준 입력 초기값: 지금 칸 → 모델 제안 → 관찰 틀 순서 */
const EMPTY_SPEC_DRAFT = { identityPath: "", subject: "", template: "", idQuery: "", ownerPath: "", ownerFields: "" };

function specDraft(v: CandidateAccessPolicy): typeof EMPTY_SPEC_DRAFT {
  const r = v.reviewSpec;
  if (!r) return EMPTY_SPEC_DRAFT;
  const id = r.identity ?? r.proposal?.identity ?? null;
  const ob = r.object ?? r.proposal?.object ?? null;
  const firstIdentity = r.choices.identityPaths.length ? r.choices.identityPaths[0] : "";
  const observedTemplate = v.observation ? v.observation.template : "";
  return {
    identityPath: id ? id.path : firstIdentity,
    subject: id ? id.subjectIdPath : "",
    template: ob ? ob.readPathTemplate : observedTemplate,
    idQuery: ob ? ob.idQuery : "",
    ownerPath: ob ? ob.ownerPath : "",
    ownerFields: ob ? ob.ownerOnlyFields.join(", ") : "",
  };
}

/** 관찰을 실은 세션 한 줄: 계정(역할) · 세션 없음 · 귀속 불명(섞임 · 미확인 세션). 모델 주장이 아니라 E② 귀속이다 */
function sessionText(o: NonNullable<CandidateAccessPolicy["observation"]>): string {
  if (!o.accountLabel) return o.authContext === "none" ? "비로그인" : "계정 귀속 불명";
  let role = "역할 미지정";
  if (o.roleReconfirmRequired) role = "역할 다시 확인 필요";
  else if (o.accountRole) role = ROLE_TEXT[o.accountRole];
  return `${o.accountLabel}(${role}) 세션`;
}

export function AccessPolicyBox({ task, entryId }: { task: string; entryId: string }) {
  const match = /^candidate-([1-9][0-9]*)$/.exec(entryId);
  const candidate = match ? Number(match[1]) : 0;
  const key = `${task}:${candidate}`;
  const [got, setGot] = useState<{ key: string; view: CandidateAccessPolicy | null; failed: boolean } | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [note, setNote] = useState("");
  const [readOnly, setReadOnly] = useState(false);
  // 관리자 전용 데이터 위치(R4): 원본 응답 구조에서 서버가 고른 후보 중 하나, 빈 값이면 본문 전체 비교
  const [dataPath, setDataPath] = useState("");
  const [changing, setChanging] = useState(false);
  // 읽기 실패 뒤 다시 읽기(#1064 이경준 리뷰 P3)
  const [readTry, setReadTry] = useState(0);
  // 비교 기준(검토 명세) 입력
  const [spec, setSpec] = useState({
    identityPath: "",
    subject: "",
    template: "",
    idQuery: "",
    ownerPath: "",
    ownerFields: "",
  });
  // 후보별로 센다(다른 후보로 바뀌면 0부터)
  const [specPollCount, setSpecPollCount] = useState({ key: "", n: 0 });
  const specPolls = specPollCount.key === key ? specPollCount.n : 0;
  // biome-ignore lint/correctness/useExhaustiveDependencies: readTry 는 다시 읽기 트리거
  useEffect(() => {
    if (!candidate) return;
    let live = true;
    setError("");
    setChanging(false);
    setReadOnly(false);
    setDataPath("");
    getCandidateAccessPolicy(task, candidate)
      .then((view) => {
        if (live) {
          setGot({ key, view, failed: false });
          setSpec(specDraft(view));
          setReadOnly(view.policy?.readOnly ?? false);
          setDataPath(
            view.policy?.dataPath && view.dataPaths.includes(view.policy.dataPath) ? view.policy.dataPath : "",
          );
        }
      })
      .catch((e: unknown) => {
        if (!live) return;
        // 404 = 이 경로가 없는 서버 · 후보 없음 → 상자를 두지 않는다
        const absent = e instanceof ApiError && e.status === 404;
        setGot({ key, view: null, failed: !absent });
      });
    return () => {
      live = false;
    };
  }, [task, candidate, key, readTry]);
  // 모델이 비교 기준을 찾는 중이거나 아직 제안이 없으면 잠시 뒤 다시 읽는다(횟수 상한)
  const specStatus = got?.view?.reviewSpec?.status;
  const specWaiting =
    specStatus === "proposing" || (specStatus === "needs_answer" && got?.view?.reviewSpec?.proposal === null);
  useEffect(() => {
    if (!specWaiting || specPolls >= SPEC_POLL_MAX) return;
    const t = setTimeout(() => {
      setSpecPollCount({ key, n: specPolls + 1 });
      setReadTry((n) => n + 1);
    }, SPEC_POLL_MS);
    return () => clearTimeout(t);
  }, [specWaiting, specPolls, key]);
  if (!candidate || got?.key !== key) return null;
  if (got.failed)
    return (
      <Isec>
        <p className={s.help}>
          권한 정책 확인 상태를 읽지 못했어요.{" "}
          <button className={cx(s.btn, s.sm)} type="button" onClick={() => setReadTry((n) => n + 1)}>
            다시 읽기
          </button>
        </p>
      </Isec>
    );
  const v = got.view;
  if (!v || v.status === "not_access_control" || !v.kind) return null;
  const kind = v.kind;
  const tag = STATUS_TAG[v.status];
  const o = v.observation;
  // 관리자만 정책에 조회 전용 진술만 빠졌으면 바로 다시 묻는다(정책 바꾸기를 누르지 않아도 됨)
  const ask =
    (v.status === "policy_needed" ||
      v.status === "policy_unknown" ||
      changing ||
      v.missing.includes("function_not_read_only") ||
      v.missing.includes("function_data_path_unobserved")) &&
    o &&
    o.template;

  function answer(choice: string) {
    if (busy || !v) return;
    setBusy(true);
    setError("");
    answerCandidateAccessPolicy(task, candidate, {
      evidenceDigest: v.evidenceDigest,
      choice,
      note: note.trim() || undefined,
      readOnly: kind === "function" && readOnly,
      dataPath: kind === "function" && dataPath ? dataPath : undefined,
      supersedes: v.policy?.id.startsWith("ap-") ? v.policy.id : null,
    })
      .then((next) => {
        setGot({ key, view: next, failed: false });
        setChanging(false);
        setNote("");
        setReadOnly(next.policy?.readOnly ?? false);
        setDataPath(next.policy?.dataPath && next.dataPaths.includes(next.policy.dataPath) ? next.policy.dataPath : "");
      })
      .catch((e: unknown) => {
        const code = e instanceof Error ? e.message : "";
        setError(ACCESS_POLICY_FAILURE_TEXT[code] ?? "정책을 저장하지 못했어요. 다시 읽은 뒤 시도해 주세요.");
      })
      .finally(() => setBusy(false));
  }

  const r: ReviewSpec | null = v.reviewSpec && v.reviewSpec.status !== "declaration" ? v.reviewSpec : null;
  const askIdentity = r?.status === "needs_answer" && !r.identity;
  const askObject = r?.status === "needs_answer" && kind === "object" && !r.object;

  function answerSpec() {
    if (busy || !v) return;
    const fields = spec.ownerFields
      .split(",")
      .map((f) => f.trim())
      .filter(Boolean);
    setBusy(true);
    setError("");
    answerCandidateAccessReviewSpec(task, candidate, {
      evidenceDigest: v.evidenceDigest,
      identity: askIdentity ? { path: spec.identityPath.trim(), subjectIdPath: spec.subject.trim() } : undefined,
      object: askObject
        ? {
            readPathTemplate: spec.idQuery.trim() ? "" : spec.template.trim(),
            idQuery: spec.idQuery.trim(),
            ownerPath: spec.ownerPath.trim(),
            ownerOnlyFields: [...new Set(fields)],
          }
        : undefined,
    })
      .then((next) => {
        setGot({ key, view: next, failed: false });
        setSpec(specDraft(next));
      })
      .catch((e: unknown) => {
        const code = e instanceof Error ? e.message : "";
        setError(ACCESS_POLICY_FAILURE_TEXT[code] ?? "비교 기준을 저장하지 못했어요. 다시 읽은 뒤 시도해 주세요.");
      })
      .finally(() => setBusy(false));
  }

  const chosen = v.policy ? ACCESS_POLICY_CHOICES[kind].find(([c]) => c === v.policy?.choice)?.[1] : null;
  // 다른 계정 참조 없음(수동 검토)은 원본 관찰이 없어도 '실제 관찰' 줄을 그리지 않고 머리줄 딱지만 보인다(재상 문구 확정 12/09).
  // 한계(등록된 시험 계정 세션으로 실은 다른 계정 값만 대조)는 계약 문서에 둔다. 기능 수준 후보의 주장 요청 없음·성공 안 함도 같다.
  const showObservation = o != null || !MANUAL_REVIEW_STATUSES.has(v.status);
  // 원본 관찰을 못 고른 까닭이 기록에 있으면 그 까닭을 보인다(작업 73 A3). 상태 · 질문은 그대로 검토 필요다.
  // 칸 머리 '검토 필요' 딱지와 겹치는 뒷말은 붙이지 않는다(재상 확인·민준 12/11)
  const unobservedText = v.observationGap ? ACCESS_POLICY_GAP_TEXT[v.observationGap] : "원본 관찰 못 찾음";
  return (
    <Isec>
      <section className={s.brr} aria-label="권한 정책 확인">
        <div className={s["dcard-h"]}>
          <h3>권한 정책 확인</h3>
          {tag ? <span className={cx(s.tag, v.status === "policy_available" ? s.in : s.ap)}>{tag}</span> : null}
        </div>
        <dl className={s["brr-kv"]}>
          {showObservation ? (
            <div>
              <dt>실제 관찰</dt>
              <dd>
                {o ? (
                  <>
                    <span className={s.mono}>{`${o.method} ${o.path || "(경로 표시 불가)"}`}</span>
                    {` / 응답 ${o.statusCode || "없음"} / `}
                    {sessionText(o)}
                  </>
                ) : (
                  unobservedText
                )}
              </dd>
            </div>
          ) : null}
          {chosen && !changing ? (
            <div>
              <dt>확인한 정책</dt>
              <dd>
                {chosen}
                {v.policy?.readOnly ? " / 조회 전용 기능으로 확인" : ""}
                {v.policy?.dataPath ? ` / 비교 위치 ${v.policy.dataPath}` : ""}
                {v.policy?.reused ? " (이전에 확인한 같은 범위의 정책을 다시 씀)" : ""}
                {v.policy?.note ? ` — ${v.policy.note}` : ""}
              </dd>
            </div>
          ) : null}
          {ask && o ? (
            <div>
              <dt>확인할 질문</dt>
              <dd className={s["brr-ask"]}>
                <p>{accessPolicyQuestion(kind, o)}</p>
                <span className={s.acts}>
                  {ACCESS_POLICY_CHOICES[kind].map(([value, label]) => (
                    <button
                      key={value}
                      className={cx(s.btn, s.sm)}
                      type="button"
                      disabled={busy}
                      onClick={() => answer(value)}
                    >
                      {label}
                    </button>
                  ))}
                </span>
                {kind === "function" ? (
                  // D1: 권한 비교는 조회 전용 기능만 보낸다. 메서드 이름으로 추정하지 않고 운영자 진술로 받는다
                  <label className={s.ckline}>
                    <input
                      type="checkbox"
                      aria-label="조회 전용 기능 확인"
                      checked={readOnly}
                      disabled={busy}
                      onChange={(ev) => setReadOnly(ev.target.checked)}
                    />
                    <span>이 기능은 조회만 해요(데이터 / 설정을 바꾸지 않아요)</span>
                  </label>
                ) : null}
                {kind === "function" && v.dataPaths.length ? (
                  // R4: 관리자 전용 보호 데이터 위치는 실제 관찰 응답 구조에서 고르고, 재현 전에 정책과 함께 동결한다
                  <select
                    className={s.inp}
                    aria-label="관리자 전용 데이터 위치"
                    value={dataPath}
                    disabled={busy}
                    onChange={(ev) => setDataPath(ev.target.value)}
                  >
                    <option value="">
                      응답 본문 전체(시간 / 요청 ID처럼 바뀌는 값이 있으면 판단 불가가 될 수 있어요)
                    </option>
                    {v.dataPaths.map((d) => (
                      <option key={d} value={d}>{`관리자 전용 데이터 위치: ${d}`}</option>
                    ))}
                  </select>
                ) : null}
                {kind === "function" ? (
                  // 체크 · 위치는 정책 답과 함께 저장된다 — 바꾸기만 하고 기다리지 않게(#1071 · #1083 이경준 리뷰 참고)
                  <span className={s.help}>
                    조회 전용 확인 / 데이터 위치를 바꾼 뒤 위 정책 답을 다시 눌러야 저장돼요.
                  </span>
                ) : null}
                <input
                  className={s.inp}
                  type="text"
                  aria-label="정책 메모(선택)"
                  placeholder="메모(선택, 예: 같은 조직의 범위)"
                  maxLength={500}
                  value={note}
                  onChange={(ev) => setNote(ev.target.value)}
                />
              </dd>
            </div>
          ) : null}
          {r ? (
            <div>
              <dt>비교 기준</dt>
              <dd>
                {r.status === "proposing" ? <p>등록한 시험 계정 응답에서 비교 기준을 찾는 중이에요.</p> : null}
                {r.identity ? (
                  <p>
                    {"신원 확인 "}
                    <span className={s.mono}>{`GET ${r.identity.path} → ${r.identity.subjectIdPath}`}</span>
                    {` (${SPEC_ORIGIN_TEXT[r.identity.origin]})`}
                  </p>
                ) : null}
                {r.object ? (
                  <p>
                    {"조회 "}
                    <span className={s.mono}>
                      {r.object.idQuery ? `?${r.object.idQuery}={id}` : r.object.readPathTemplate}
                    </span>
                    {" / 주인 칸 "}
                    <span className={s.mono}>{r.object.ownerPath}</span>
                    {" / 주인만 볼 칸 "}
                    <span className={s.mono}>{r.object.ownerOnlyFields.join(", ")}</span>
                    {` (${SPEC_ORIGIN_TEXT[r.object.origin]})`}
                  </p>
                ) : null}
                {askIdentity || askObject ? (
                  <>
                    {r.questions.map((q) => (
                      <p key={`${q.field}:${q.text}`}>{q.text}</p>
                    ))}
                    {askIdentity ? (
                      <span className={s.acts}>
                        <input
                          className={s.inp}
                          type="text"
                          list={`spec-id-${candidate}`}
                          aria-label="신원 확인 GET 경로"
                          placeholder="신원 확인 GET 경로(예: /api/me)"
                          maxLength={512}
                          value={spec.identityPath}
                          disabled={busy}
                          onChange={(ev) => setSpec({ ...spec, identityPath: ev.target.value })}
                        />
                        <datalist id={`spec-id-${candidate}`}>
                          {r.choices.identityPaths.map((p) => (
                            <option key={p} value={p} />
                          ))}
                        </datalist>
                        <input
                          className={s.inp}
                          type="text"
                          aria-label="계정을 구별하는 칸"
                          placeholder="계정을 구별하는 칸(예: user.email)"
                          maxLength={128}
                          value={spec.subject}
                          disabled={busy}
                          onChange={(ev) => setSpec({ ...spec, subject: ev.target.value })}
                        />
                      </span>
                    ) : null}
                    {askObject ? (
                      <span className={s.acts}>
                        <input
                          className={s.inp}
                          type="text"
                          aria-label="조회 경로 틀"
                          placeholder="조회 경로 틀(객체 ID 자리를 {id}로)"
                          maxLength={512}
                          value={spec.template}
                          disabled={busy || !!spec.idQuery}
                          onChange={(ev) => setSpec({ ...spec, template: ev.target.value })}
                        />
                        <input
                          className={s.inp}
                          type="text"
                          aria-label="객체 ID 쿼리 키(선택)"
                          placeholder="ID가 쿼리에 있으면 그 키(선택)"
                          maxLength={64}
                          value={spec.idQuery}
                          disabled={busy}
                          onChange={(ev) => setSpec({ ...spec, idQuery: ev.target.value })}
                        />
                        <input
                          className={s.inp}
                          type="text"
                          list={`spec-fields-${candidate}`}
                          aria-label="객체 주인 칸"
                          placeholder="응답에서 주인을 나타내는 칸"
                          maxLength={128}
                          value={spec.ownerPath}
                          disabled={busy}
                          onChange={(ev) => setSpec({ ...spec, ownerPath: ev.target.value })}
                        />
                        <input
                          className={s.inp}
                          type="text"
                          aria-label="주인만 봐야 하는 칸"
                          placeholder="주인만 봐야 하는 칸(쉼표로 구분)"
                          maxLength={1024}
                          value={spec.ownerFields}
                          disabled={busy}
                          onChange={(ev) => setSpec({ ...spec, ownerFields: ev.target.value })}
                        />
                        <datalist id={`spec-fields-${candidate}`}>
                          {r.choices.fields.map((f) => (
                            <option key={f} value={f} />
                          ))}
                        </datalist>
                      </span>
                    ) : null}
                    <button className={cx(s.btn, s.sm)} type="button" disabled={busy} onClick={answerSpec}>
                      비교 기준 저장
                    </button>
                  </>
                ) : null}
              </dd>
            </div>
          ) : null}
          {v.missing.length ? (
            <div>
              <dt>재현 검증 전 남은 것</dt>
              <dd>
                <ul className={s["brr-list"]}>
                  {v.missing.map((m) => (
                    <li key={m}>{ACCESS_POLICY_MISSING_TEXT[m]}</li>
                  ))}
                </ul>
              </dd>
            </div>
          ) : null}
        </dl>
        {v.status === "policy_available" && !changing ? (
          <button className={cx(s.btn, s.sm)} type="button" disabled={busy} onClick={() => setChanging(true)}>
            정책 바꾸기
          </button>
        ) : null}
        <p className={s.help}>정책 / 비교 기준 답은 요청을 보내지 않고 취약점을 확정하지도 않아요.</p>
        {error ? (
          <p className={s.err} role="alert">
            {error}
          </p>
        ) : null}
      </section>
    </Isec>
  );
}
