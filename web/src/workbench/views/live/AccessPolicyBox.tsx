"use client";

// 후보 상세의 권한 정책 확인 상자(계약 docs/contracts/access-policy-confirmation.md). 모양은 바로 옆 '업무 규칙 검토' 상자와 같다
// (같은 클래스 · 머리줄 · kv 목록) — 화면 배치를 바꾸지 않고 상자 하나만 더한다. 실제 관찰을 질문보다 먼저 보인다.
// ※ 운영자에게 '취약점인가'를 묻지 않고 정상 권한 정책을 묻는다. 답은 송신 승인도 확정도 아니다. '잘 모르겠어요'면 후보는 그대로
//   '취약 의심 · 검토 필요'다. 서버가 접근통제 후보가 아니라고 하면(또는 이 경로가 없는 서버면) 상자를 두지 않는다.

import { useEffect, useState } from "react";

import { ApiError } from "@/lib/diagnosis/api";

import { cx } from "../../lib/cx";
import {
  ACCESS_POLICY_CHOICES,
  ACCESS_POLICY_FAILURE_TEXT,
  ACCESS_POLICY_MISSING_TEXT,
  accessPolicyQuestion,
  answerCandidateAccessPolicy,
  type CandidateAccessPolicy,
  getCandidateAccessPolicy,
} from "../../live/accessPolicy";
import { Isec } from "../../ui/parts";
import s from "../../workbench.module.css";

const STATUS_TAG: Record<CandidateAccessPolicy["status"], string | null> = {
  not_access_control: null,
  // 객체 · 기능 수준이 모호한 후보는 정책을 묻지 않는다(검증 경로 없음)
  kind_ambiguous: null,
  observation_unavailable: "검토 필요",
  policy_needed: "정책 확인 필요",
  policy_unknown: "정책 미확인 · 취약 의심",
  policy_available: "정책 확인됨",
};

const ROLE_TEXT = { member: "일반 사용자", admin: "관리자" } as const;

/** 관찰을 실은 세션 한 줄: 계정(역할) · 세션 없음 · 귀속 불명(섞임 · 미확인 세션). 모델 주장이 아니라 E② 귀속이다 */
function sessionText(o: NonNullable<CandidateAccessPolicy["observation"]>): string {
  if (!o.accountLabel) return o.authContext === "none" ? "세션 없음" : "계정 귀속 불명";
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
  const [changing, setChanging] = useState(false);
  useEffect(() => {
    if (!candidate) return;
    let live = true;
    setError("");
    setChanging(false);
    setReadOnly(false);
    getCandidateAccessPolicy(task, candidate)
      .then((view) => {
        if (live) {
          setGot({ key, view, failed: false });
          setReadOnly(view.policy?.readOnly ?? false);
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
  }, [task, candidate, key]);
  if (!candidate || got?.key !== key) return null;
  if (got.failed)
    return (
      <Isec>
        <p className={s.help}>권한 정책 확인 상태를 읽지 못했습니다.</p>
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
      v.missing.includes("function_not_read_only")) &&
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
      supersedes: v.policy?.id.startsWith("ap-") ? v.policy.id : null,
    })
      .then((next) => {
        setGot({ key, view: next, failed: false });
        setChanging(false);
        setNote("");
        setReadOnly(next.policy?.readOnly ?? false);
      })
      .catch((e: unknown) => {
        const code = e instanceof Error ? e.message : "";
        setError(ACCESS_POLICY_FAILURE_TEXT[code] ?? "정책을 저장하지 못했습니다. 다시 읽은 뒤 시도하세요.");
      })
      .finally(() => setBusy(false));
  }

  const chosen = v.policy ? ACCESS_POLICY_CHOICES[kind].find(([c]) => c === v.policy?.choice)?.[1] : null;
  return (
    <Isec>
      <section className={s.brr} aria-label="권한 정책 확인">
        <div className={s["dcard-h"]}>
          <h3>권한 정책 확인</h3>
          {tag ? <span className={cx(s.tag, v.status === "policy_available" ? s.in : s.ap)}>{tag}</span> : null}
        </div>
        <dl className={s.kv}>
          <div>
            <dt>실제 관찰</dt>
            <dd>
              {o ? (
                <>
                  <span className={s.mono}>{`${o.method} ${o.path || "(경로 표시 불가)"}`}</span>
                  {` · 응답 ${o.statusCode || "없음"} · `}
                  {sessionText(o)}
                </>
              ) : (
                "원본 관찰을 찾지 못했습니다(정책 범위를 정할 수 없어 검토 필요로 둡니다)."
              )}
            </dd>
          </div>
          {chosen && !changing ? (
            <div>
              <dt>확인한 정책</dt>
              <dd>
                {chosen}
                {v.policy?.readOnly ? " · 조회 전용 기능으로 확인" : ""}
                {v.policy?.reused ? " (이전에 확인한 같은 범위의 정책을 다시 씀)" : ""}
                {v.policy?.note ? ` — ${v.policy.note}` : ""}
              </dd>
            </div>
          ) : null}
          {ask && o ? (
            <div>
              <dt>확인할 질문</dt>
              <dd>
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
                    <span>이 기능은 조회만 해요(데이터 · 설정을 바꾸지 않아요)</span>
                  </label>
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
          {v.missing.length ? (
            <div>
              <dt>확정 검토 전 남은 것</dt>
              <dd>{v.missing.map((m) => ACCESS_POLICY_MISSING_TEXT[m]).join(" · ")}</dd>
            </div>
          ) : null}
        </dl>
        {v.status === "policy_available" && !changing ? (
          <button className={cx(s.btn, s.sm)} type="button" disabled={busy} onClick={() => setChanging(true)}>
            정책 바꾸기
          </button>
        ) : null}
        <p className={s.help}>정책 답은 요청을 보내지 않고 취약점을 확정하지도 않습니다.</p>
        {error ? (
          <p className={s.err} role="alert">
            {error}
          </p>
        ) : null}
      </section>
    </Isec>
  );
}
