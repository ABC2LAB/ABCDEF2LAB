"use client";

// 대상 리셋 확인 (E③ 결정 §6.1). 확정 단계가 대상에 시험 객체를 남겼으면 운영자가 대상을 리셋했다고 확인해야 다음 확정
// 점검이 시작된다. 새 점검 오른쪽 '약관 동의'의 한 칸으로 둔다(대상 칸 밑 상자는 뺐다, 사용자 12/15). 진술 문장은 서버 것을
// 그대로 보이고, 동의는 지금 보이는 쓰기 기록 줄(last_writes_ref)에 묶는다 — 그 사이 기록이 바뀌면 서버가 거절하고 화면은 새
// 기록을 다시 읽는다.

import { useCallback, useEffect, useRef, useState } from "react";

import { cx } from "../../lib/cx";
import { confirmReset, getResetState, type ResetState, resetFailureText } from "../../live/resetConfirmation";
import s from "../../workbench.module.css";

export type ResetGate = {
  /** 읽은 리셋 상태(모르면 null) */
  state: ResetState | null;
  /** 상태를 못 읽음. '리셋 필요 없음'으로 추정하지 않는다 */
  failed: boolean;
  /** 확인을 보내거나 그 뒤 다시 읽는 중 */
  busy: boolean;
  /** 리셋 확인을 남기지 못한 까닭 */
  message: string;
  reload: () => void;
  /** 지금 기록 줄에 리셋 진술을 남긴다. 남기면 true, 못 남기면 까닭을 두고 기록을 다시 읽은 뒤 false */
  confirm: () => Promise<boolean>;
};

/** 대상의 리셋 상태를 읽고 확인을 남긴다. 대상(또는 그 상태 revision)이 바뀌면 지난 상태를 버리고 다시 읽는다 */
export function useResetConfirmation(targetId: string | null, revision = ""): ResetGate {
  const generation = useRef(0);
  const [state, setState] = useState<ResetState | null>(null);
  const [failed, setFailed] = useState(false);
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState("");

  const load = useCallback(async () => {
    if (!targetId) return;
    const version = ++generation.current;
    try {
      const next = await getResetState(targetId);
      if (version !== generation.current) return;
      setState(next);
      setFailed(false);
    } catch {
      if (version !== generation.current) return;
      setState(null);
      setFailed(true);
    } finally {
      // 확인 POST 실패 뒤 다시 읽는 동안 잠근 입력은 최신 상태 읽기가 끝나야 다시 연다.
      if (version === generation.current) setBusy(false);
    }
  }, [targetId]);

  // biome-ignore lint/correctness/useExhaustiveDependencies: revision(대상 상태)이 바뀌어도 다시 읽는다
  useEffect(() => {
    setState(null);
    setFailed(false);
    setMessage("");
    void load();
    return () => {
      generation.current++;
    };
  }, [load, revision]);

  const confirm = useCallback(async () => {
    if (!targetId || !state?.resetRequired || busy) return false;
    setBusy(true);
    setMessage("");
    const version = ++generation.current;
    try {
      const next = await confirmReset(targetId, state.lastWritesRef);
      if (version !== generation.current) return false;
      setState(next);
      return true;
    } catch (e) {
      if (version !== generation.current) return false;
      setMessage(resetFailureText(e));
      // 기록이 바뀌었을 수 있으니 지금 기록을 다시 읽는다
      void load();
      return false;
    } finally {
      if (version === generation.current) setBusy(false);
    }
  }, [targetId, state, busy, load]);

  return { state, failed, busy, message, reload: () => void load(), confirm };
}

/**
 * 약관 동의의 리셋 칸. 리셋이 필요할 때만 서버 진술 체크 줄을 그리고, 상태를 못 읽으면 알림과 [다시 읽기]를 그린다.
 * 체크는 지금 기록 줄 참조(lastWritesRef)에 묶는다 — 기록이 바뀌면 체크가 풀려 새 기록에 다시 동의해야 한다.
 */
export function ResetConsentLine({
  gate,
  agreedRef,
  onAgree,
  disabled,
}: {
  gate: ResetGate;
  /** 동의한 기록 줄 참조(없으면 "") */
  agreedRef: string;
  onAgree: (ref: string) => void;
  disabled: boolean;
}) {
  if (gate.failed)
    return (
      <div>
        <p className={s.err} role="alert">
          리셋 확인 상태를 읽지 못했습니다. 확정 단계를 돌린 대상이면 다음 확정 점검이 시작되지 않을 수 있습니다.
        </p>
        <button className={cx(s.btn, s.sm)} type="button" onClick={gate.reload}>
          다시 읽기
        </button>
      </div>
    );
  const st = gate.state;
  if (!st?.resetRequired) return null;
  return (
    <>
      <label className={s.ckline}>
        <input
          type="checkbox"
          checked={agreedRef === st.lastWritesRef}
          disabled={disabled || gate.busy}
          onChange={(e) => onAgree(e.target.checked ? st.lastWritesRef : "")}
        />
        <span>{st.statement}</span>
      </label>
      {gate.message ? (
        <p className={s.err} role="alert">
          {gate.message}
        </p>
      ) : null}
    </>
  );
}
