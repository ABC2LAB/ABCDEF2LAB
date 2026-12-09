"use client";

// 한 대상의 계정 관리(계정 등록 · 자격 입력, 대상 로그인 방식 입력은 9칸-2a에서 숨김). 시험 계정 화면과 새 점검 계정 칸이 같이 쓴다
// (사용자 11/24: 새 점검에서 다 하게). 같은 부품이라 비밀번호 처리 · 동의 기록 규칙이 두 곳에서 같다.
// ※ 자격 칸(사용자명 · 비밀번호)은 React 상태에 두지 않는 비제어 입력이다. 보낼 때 DOM 칸에서 한 번 읽고 바로 비운다(보내지
//   않는 경우도). URL · 브라우저 저장소 · 로그에 넣지 않고, 등록 여부는 서버 목록의 credential_configured 로만 보인다.
//   비밀번호 관리자에 들어가지 않게 form 요소를 쓰지 않고 autoComplete="off" · 관리자 무시 표시를 단다(#842 경준 리뷰).
// ※ 계정 분류 폐지(사용자 결정 2026-11-26): 시험 표시 · 해제 · 표시 진술은 없다. 서버는 자격이 저장된 등록 계정을 쓴다.
// ※ 쓰기: 등록(label) · 자격 등록 · 자격 지우기(그 계정만 철회).

import { useEffect, useMemo, useRef, useState } from "react";

import { cx } from "../../lib/cx";
import {
  accountWriteFailureText,
  clearAccountCredential,
  getAccounts,
  NO_SPACE_USERNAME,
  type ProductTargetRef,
  setAccountCredential,
  setAccountVerificationOnly,
  type TargetAccount,
  validAccountCredential,
} from "../../live/accounts";
import { confirmationPlanOf } from "../../live/confirmationPlan";
import { getDeclaration } from "../../live/declaration";
import s from "../../workbench.module.css";
import { LoginMethodTag } from "./LoginMethodTag";
import { pairLabels, QuickTestAccount, thirdLabel } from "./QuickTestAccount";

/**
 * 한 대상의 계정 관리. target 이 바뀌면 다시 읽고 입력 상태를 비운다. 쓰기(등록 · 자격)가
 * 성공하면 onChanged 를 부른다(새 점검이 시험 계정 유무 · 로그인 결속을 다시 읽게).
 */
export function AccountManager({
  target,
  onChanged,
  pair = true,
  owner,
  cross,
}: {
  target: ProductTargetRef;
  onChanged?: () => void;
  /** 맨 위에 시험 계정 A · B 로그인 상자를 둘지(새 점검은 바깥에 이미 있어 false) */
  pair?: boolean;
  /** 정책 선언의 소유 · 교차 계정 이름. 없으면 이 부품이 선언을 읽어 채운다 */
  owner?: string;
  cross?: string;
}) {
  // 부르는 쪽이 렌더마다 새 객체를 넘겨도 같은 대상이면 다시 읽지 않는다
  const { id: targetId, origin: targetOrigin, state: targetState } = target;
  const tref = useMemo<ProductTargetRef>(
    () => ({ id: targetId, origin: targetOrigin, state: targetState }),
    [targetId, targetOrigin, targetState],
  );
  // 이 부품 안에서 계정이 바뀐 횟수 — 위 로그인 상자가 상태를 다시 읽게
  const [rev, setRev] = useState(0);
  // 정책 선언의 소유 · 교차 계정 이름(부르는 쪽이 안 주면 읽는다). 못 읽으면 비워 두고 상자가 기존 시험 계정 이름을 쓴다
  const [declared, setDeclared] = useState<{ id: string; owner?: string; cross?: string } | null>(null);
  useEffect(() => {
    if (owner || cross) return;
    let live = true;
    getDeclaration(targetId)
      .then((load) => {
        const plan = confirmationPlanOf(load);
        if (live) setDeclared({ id: targetId, owner: plan?.ownerAccount, cross: plan?.crossAccount });
      })
      .catch(() => {
        if (live) setDeclared({ id: targetId });
      });
    return () => {
      live = false;
    };
  }, [targetId, owner, cross]);
  const ownerLabel = owner ?? (declared?.id === targetId ? declared.owner : undefined);
  const crossLabel = cross ?? (declared?.id === targetId ? declared.cross : undefined);
  const [accounts, setAccounts] = useState<TargetAccount[] | null>(null);
  const [accountsFailed, setAccountsFailed] = useState(false);
  const [busy, setBusy] = useState(false);
  const [writeError, setWriteError] = useState("");
  // 자격 입력 칸을 연 계정 라벨. 칸 값은 상태가 아니라 DOM(비제어 입력)에만 있다.
  const [credentialFor, setCredentialFor] = useState<string | null>(null);
  const usernameInput = useRef<HTMLInputElement>(null);
  const passwordInput = useRef<HTMLInputElement>(null);
  // 지금 화면에 결속된 대상 id. 쓰기·재조회 응답은 이 값과 같을 때만 반영한다(대상을 바꾼 뒤 늦게 온 이전 대상 응답은 버림).
  const current = useRef<string | null>(null);

  // 고른 대상의 계정 목록(읽기). 대상이 바뀌면 다시 읽고 입력 상태를 비운다.
  useEffect(() => {
    let live = true;
    setAccounts(null);
    setAccountsFailed(false);
    setWriteError("");
    setCredentialFor(null);
    current.current = tref.id;
    getAccounts(tref)
      .then((r) => {
        if (live) setAccounts(r.accounts);
      })
      .catch(() => {
        if (live) setAccountsFailed(true);
      });
    return () => {
      live = false;
    };
  }, [tref]);

  // 위 로그인 상자가 저장한 뒤 목록을 다시 읽는다(응답은 지금 대상일 때만)
  function reloadAccounts() {
    const t = tref;
    getAccounts(t)
      .then((r) => {
        if (current.current === t.id) setAccounts(r.accounts);
      })
      .catch(() => {
        if (current.current === t.id) setAccountsFailed(true);
      });
  }

  // 자격 등록. 칸 값은 여기서 한 번 읽고 곧바로 비운다(보내지 않는 경우도 — 화면·DOM 에 남기지 않는다). 값은 요청 본문에만
  // 실리고, 등록 여부는 다시 읽은 목록의 credential_configured 로만 보인다.
  function submitCredential(label: string) {
    const u = usernameInput.current;
    const p = passwordInput.current;
    if (!u || !p) return;
    const username = u.value;
    const password = p.value;
    u.value = "";
    p.value = "";
    if (busy) return;
    if (!validAccountCredential(username, password)) {
      setWriteError(accountWriteFailureText(new Error("invalid_account_credential")));
      return;
    }
    doWrite(
      (id, l) =>
        setAccountCredential(id, l, username, password).then((configured) => {
          if (!configured) throw new Error("credential_not_confirmed");
        }),
      label,
      () => setCredentialFor(null),
    );
  }

  // 쓰기 공통: 작업 → 성공하면 목록 다시 읽기. 자격 값을 보내는 작업은 자격 등록(submitCredential)뿐이다.
  // 응답(성공·실패 모두)은 쓰기를 시작한 대상이 아직 화면 대상일 때만 반영한다. 그사이 대상을 바꿨으면 버린다
  // (다른 대상 목록을 보고 같은 라벨의 계정에 자격을 넣는 일을 막는다, #538 이동찬 리뷰). 실패는 서버 사유 문구로 보인다.
  function doWrite(action: (id: string, label: string) => Promise<void>, label: string, done?: () => void) {
    if (busy) return;
    const t = tref;
    const stillHere = () => current.current === t.id;
    setBusy(true);
    setWriteError("");
    action(t.id, label)
      .then(() => getAccounts(t))
      .then((r) => {
        if (!stillHere()) return;
        setAccounts(r.accounts);
        setRev((n) => n + 1);
        done?.();
        onChanged?.();
      })
      .catch((e: unknown) => {
        if (stillHere()) setWriteError(accountWriteFailureText(e));
      })
      .finally(() => setBusy(false));
  }

  // A · B · C 세 줄(자격 · 역할은 위 로그인 상자에서 넣는다). 목록 줄의 자격 입력은 그 밖의 계정에만 둔다
  const [labelA, labelB] = pairLabels(accounts, ownerLabel, crossLabel);
  const labelC = thirdLabel(accounts, labelA, labelB);
  const others = accounts ? accounts.filter((a) => a.ref !== labelA && a.ref !== labelB && a.ref !== labelC) : null;
  return (
    <>
      {pair ? (
        <QuickTestAccount
          target={tref}
          owner={ownerLabel}
          cross={crossLabel}
          revision={rev}
          onAdded={() => {
            reloadAccounts();
            onChanged?.();
          }}
        />
      ) : null}

      {/* 다른 계정: 시험 계정 A · B 는 위 로그인 상자에서 다 한다(자격, 사용자 11/24). 여기는 그 밖에
          등록돼 있는 계정만 — 없으면 이 칸을 두지 않는다. 숫자 칸 · 긴 설명 · 라벨 적어 등록하는 칸은 뺐다 */}
      <section className={s.isec} aria-label="다른 계정" hidden={!!others && others.length === 0 && !writeError}>
        {accountsFailed ? <p className={s.empty}>계정 목록을 불러오지 못했습니다.</p> : null}
        {!accounts && !accountsFailed ? <p className={s.empty}>불러오는 중…</p> : null}
        {accounts ? (
          <>
            {writeError && !credentialFor ? (
              <p className={s.empty} role="alert">
                {writeError}
              </p>
            ) : null}

            {others && others.length > 0 ? (
              <ul className={s["acct-list"]} aria-label="계정 목록">
                {others.map((a) => {
                  return (
                    <li key={a.ref}>
                      <span className={s.mono}>{a.ref}</span>
                      <span className={cx(s.tag, a.credentialConfigured ? s.in : s.ex)}>
                        {a.credentialConfigured ? "자격 등록됨" : "자격 없음"}
                      </span>
                      <LoginMethodTag account={a} />
                      {a.verificationOnly === true ? (
                        <span className={cx(s.tag, s.in)} title="모델 점검에는 싣지 않고 프로그램 검증에만 씁니다.">
                          검증 전용
                        </span>
                      ) : null}
                      {a.verificationOnly === null ? (
                        <span className={cx(s.tag, s.out)}>검증 전용 확인 못 함</span>
                      ) : null}
                      <span className={s["acct-acts"]}>
                        <button
                          className={cx(s.btn, s.sm)}
                          type="button"
                          disabled={busy}
                          onClick={() => {
                            setWriteError("");
                            setCredentialFor(credentialFor === a.ref ? null : a.ref);
                          }}
                        >
                          {a.credentialConfigured ? "자격 다시 입력" : "자격 입력"}
                        </button>
                        {/* 그 계정만 자격 철회(#982 이동찬 P2): 다음 회차에 결속하지 않고, 그 계정을 결속한 실행은 멈춘다 */}
                        {a.credentialConfigured ? (
                          <button
                            className={cx(s.btn, s.sm)}
                            type="button"
                            disabled={busy}
                            onClick={() =>
                              doWrite(
                                (id, l) =>
                                  clearAccountCredential(id, l).then((cleared) => {
                                    if (!cleared) throw new Error("credential_not_cleared");
                                  }),
                                a.ref,
                              )
                            }
                          >
                            자격 지우기
                          </button>
                        ) : null}
                        {a.verificationOnly !== null ? (
                          <button
                            className={cx(s.btn, s.sm)}
                            type="button"
                            disabled={busy}
                            onClick={() =>
                              doWrite(
                                (id, l) =>
                                  setAccountVerificationOnly(id, l, !a.verificationOnly).then((confirmed) => {
                                    if (!confirmed) throw new Error("verification_only_not_confirmed");
                                  }),
                                a.ref,
                              )
                            }
                          >
                            {a.verificationOnly ? "검증 전용 해제" : "검증 전용으로 설정"}
                          </button>
                        ) : null}
                      </span>
                      {credentialFor === a.ref ? (
                        <div className={s.note}>
                          <span>
                            <input
                              ref={usernameInput}
                              className={s.inp}
                              type="text"
                              aria-label="사용자명"
                              {...NO_SPACE_USERNAME}
                              autoComplete="off"
                              data-1p-ignore
                              data-lpignore="true"
                              data-form-type="other"
                              spellCheck={false}
                              placeholder="사용자명"
                            />
                            <input
                              ref={passwordInput}
                              className={s.inp}
                              type="password"
                              aria-label="비밀번호"
                              autoComplete="off"
                              data-1p-ignore
                              data-lpignore="true"
                              data-form-type="other"
                              placeholder="비밀번호"
                            />
                            <br />
                            <small>
                              보내면 칸을 바로 비웁니다. 값은 서버 보호 파일에만 남고 화면 · 목록에는 '자격 등록됨'만
                              보입니다.
                            </small>
                            <br />
                            <button
                              className={cx(s.btn, s.sm)}
                              type="button"
                              disabled={busy}
                              onClick={() => submitCredential(a.ref)}
                            >
                              자격 등록
                            </button>
                            <button
                              className={cx(s.btn, s.sm)}
                              type="button"
                              disabled={busy}
                              onClick={() => setCredentialFor(null)}
                            >
                              취소
                            </button>
                            {writeError ? (
                              <span className={s.empty} role="alert">
                                {writeError}
                              </span>
                            ) : null}
                          </span>
                        </div>
                      ) : null}
                    </li>
                  );
                })}
              </ul>
            ) : null}
            {others && others.length > 0 ? (
              <p className={s.help}>
                검증 전용 계정은 모델 점검에서 제외하고 프로그램 검증에만 씁니다. 변경은 다음 점검부터 반영되지만, 진행
                중인 선택 후보 검증의 로그인은 즉시 멈출 수 있습니다.
              </p>
            ) : null}
          </>
        ) : null}
      </section>
    </>
  );
}
