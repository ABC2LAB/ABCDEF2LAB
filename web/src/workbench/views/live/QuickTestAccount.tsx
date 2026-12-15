"use client";

// 새 점검 계정 칸의 A · B와 선택 C 줄(사용자 11/24, multi-account-authorization §3-1). 계정 이름은 정책 선언의 소유 · 교차
// 계정 이름을 그대로 쓴다(확정 단계가 그 이름으로 계정을 찾는다). 선언이 없으면 이미 있는 등록 계정, 그것도 없으면 tester-a/b.
// [저장]은 아이디 · 비밀번호를 채운 줄만 등록 → 자격 등록을 차례로 부르고, 이미 등록된 계정은 등록을 건너뛴다.
// ※ 자격 칸은 React 상태에 두지 않는 비제어 입력이다. 누르자마자 DOM 칸에서 한 번 읽고 바로 비운다(보내지 않는 경우도). 값은
//   요청 본문에만 실리고 URL · 브라우저 저장소 · 로그 · 화면에 남지 않는다. 비밀번호 관리자에 안 들어가게 form 을 쓰지 않는다.
// ※ 대상 로그인 방식(9칸) 상자는 9칸-2a에서 뺐다(아래 그리는 자리 주석).
// ※ 계정 분류 폐지(사용자 결정 2026-11-26): 시험 표시 · 해제 · 표시 진술은 없다. 시험 계정만 등록하라는 공지는 사용자 책임이고,
//   서버는 자격이 저장된 등록 계정을 회차에 쓴다(#967). 자격은 점검 단위다: 그 점검의 재현 · 검증 · 이행점검은 같은 자격을 쓰고,
//   같은 대상에 새 점검을 만들 때 서버가 이전 점검 자격을 지운다(사용자 결정 2026-12-15 — 새 점검마다 새로 넣는다).
// ※ 계정 역할(계약 multi-account-authorization §2 · §2-1, 사용자 결정 D2 2026-12-01): 칸이 곧 역할이다 — 일반 회원 A · B 칸은
//   member(같은 권한 등급), 관리자 칸은 admin 이다. 운영자가 그 칸에 자격을 저장하면 [저장]이 칸의 역할을 지금 자격 판에 진술한다
//   (소속 · 직급 · 세부 역할은 묻지 않는다). 자격을 바꾸면 서버가 예전 진술을 다시 확인으로 돌리고, 같은 저장이 칸의 역할을 새 자격에
//   다시 진술한다(D5: 예전 신원 · 소유 · 권한 확인은 승계하지 않음 — 실제 신원은 실행이 다시 확인). 관리자 칸은 비워 둬도 점검은
//   시작된다. 대상 서비스 관리자이며 JinDo 제품 관리자와는 상관없다.
// ※ 줄 모양 두 가지: 시험 계정 화면은 테두리 상자 · 제목 · 상태 딱지(기본), 새 점검 로그인 칸은 compact — 새 점검 시안의 계정 줄
//   (이름 · 역할 | 아이디 | 비밀번호) 모양 그대로 둔다(사용자 12/07, 기존 디자인 유지). 저장 · 비밀번호 처리 · 역할 진술은 같다.

import { type ReactNode, type RefObject, useEffect, useId, useRef, useState } from "react";

import { cx } from "../../lib/cx";
import {
  ACCOUNT_ROLE_TEXT,
  type AccountRole,
  accountWriteFailureText,
  clearAccountCredential,
  getAccounts,
  isValidAccountLabel,
  NO_SPACE_USERNAME,
  type ProductTargetRef,
  registerAccount,
  setAccountCredential,
  setAccountRole,
  setAccountVerificationOnly,
  type TargetAccount,
  validAccountCredential,
} from "../../live/accounts";
import s from "../../workbench.module.css";
import { LoginMethodTag } from "./LoginMethodTag";

/**
 * 두 줄의 계정 이름: 선언의 소유 · 교차 → 이미 있는 등록 계정(등록 순서) → 기본 이름. 두 이름이 같아지지 않게 한다.
 * 서버 계정 목록은 라벨순이라 그대로 쓰면 뒤에 등록한 계정(예: tester-z 뒤 tester-a)이 A 자리를 빼앗아, '계정 A'에 넣은 자격이
 * 다른 계정에 저장된다(#972 이동찬 P2). 그래서 등록 시각(registered_at) 순으로 정하고, 같거나 모르면 서버 순서를 그대로 둔다.
 */
export function pairLabels(rows: TargetAccount[] | null, owner?: string, cross?: string): [string, string] {
  const at = (a: TargetAccount) => a.registeredAt ?? Number.POSITIVE_INFINITY;
  const byRegistered = (x: TargetAccount, y: TargetAccount) => {
    if (at(x) === at(y)) return 0;
    return at(x) < at(y) ? -1 : 1;
  };
  // 정렬은 안정 정렬이라 같은 시각 · 모르는 시각끼리는 서버 순서가 남는다
  // C에 먼저 등록한 관리자가 등록 순서만으로 A로 옮겨지면, 다음 A 입력이 관리자 자격을 덮어쓴다.
  const reserved = (rows ?? [])
    .filter((x) => x.role === "admin" || (x.roleReconfirmRequired && x.previousRole === "admin"))
    .map((x) => x.ref);
  const known = [...(rows ?? [])]
    .filter((x) => !reserved.includes(x.ref))
    .sort(byRegistered)
    .map((a) => a.ref);
  const available = (base: string, avoid: string[]): string => {
    if (!avoid.includes(base)) return base;
    for (let i = 2; i < 100; i++) {
      const label = `${base}${i}`;
      if (!avoid.includes(label)) return label;
    }
    return base;
  };
  const a = owner ?? known[0] ?? available("tester-a", reserved);
  const b =
    cross ?? known.find((r) => r !== a) ?? available(a === "tester-b" ? "tester-a" : "tester-b", [...reserved, a]);
  return [a, b];
}

/**
 * 세 번째 줄(계정 C, 선택)의 이름: A · B 가 아닌 등록 계정 가운데 관리자로 진술한(다시 확인 대기 포함) 계정 → 없으면 아직 쓰지 않은
 * 기본 이름. 그 밖의 등록 계정은 지금처럼 아래 '다른 계정' 목록에 남긴다(화면 배치 유지). 역할은 이름으로 짐작하지 않는다.
 */
export function thirdLabel(rows: TargetAccount[] | null, a: string, b: string): string {
  const at = (x: TargetAccount) => x.registeredAt ?? Number.POSITIVE_INFINITY;
  const byRegistered = (x: TargetAccount, y: TargetAccount) => {
    if (at(x) === at(y)) return 0;
    return at(x) < at(y) ? -1 : 1;
  };
  const rest = [...(rows ?? [])].filter((x) => x.ref !== a && x.ref !== b).sort(byRegistered);
  const admin = rest.find((x) => x.role === "admin" || x.previousRole === "admin");
  if (admin) return admin.ref;
  const used = new Set([a, b, ...(rows ?? []).map((x) => x.ref)]);
  for (let i = 0; i < 100; i++) {
    const name = i === 0 ? "tester-c" : `tester-c${i + 1}`;
    if (!used.has(name)) return name;
  }
  return "tester-c";
}

type Slot = {
  key: "A" | "B" | "C";
  label: string;
  /** 칸의 역할(D2): A · B 는 일반 회원, C 는 관리자 */
  role: AccountRole;
  /** 화면 이름 */
  title: string;
  user: RefObject<HTMLInputElement | null>;
  pass: RefObject<HTMLInputElement | null>;
};

export function QuickTestAccount({
  target,
  owner,
  cross,
  revision = 0,
  onAdded,
  compact = false,
  action,
}: {
  /** 승인된 대상. 없으면(승인 전) 칸은 보이고 저장만 막는다(사용자 11/24: 새 점검에서 늘 보이게) */
  target: ProductTargetRef | null;
  /** 바깥에서 계정이 바뀐 횟수(자세히 관리 · 새 점검 재진입). 바뀌면 상태를 다시 읽는다 */
  revision?: number;
  /** 정책 선언의 소유 · 교차 계정 이름(선언이 없으면 비움) */
  owner?: string;
  cross?: string;
  onAdded?: () => void;
  /** 새 점검 로그인 칸 모양(시안 계정 줄 — 상자 · 제목 없이 한 줄씩, 자격 지우기 · 로그인 방법 딱지는 시험 계정 화면에만) */
  compact?: boolean;
  /** [저장] 바로 옆에 같은 줄로 둘 버튼(새 점검의 [계정 관리], 사용자 12/14 '칸 맞춰') */
  action?: ReactNode;
}) {
  const uid = useId();
  const targetId = target?.id ?? null;
  const [rows, setRows] = useState<TargetAccount[] | null>(null);
  const [readFailed, setReadFailed] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [done, setDone] = useState("");
  const userA = useRef<HTMLInputElement>(null);
  const passA = useRef<HTMLInputElement>(null);
  const userB = useRef<HTMLInputElement>(null);
  const passB = useRef<HTMLInputElement>(null);
  const userC = useRef<HTMLInputElement>(null);
  const passC = useRef<HTMLInputElement>(null);
  // 지금 화면 대상. 늦게 온 이전 대상 응답은 버린다
  const current = useRef<string | null>(targetId);

  // 대상이 바뀌면 입력 · 안내를 비운다
  useEffect(() => {
    current.current = targetId;
    setRows(null);
    setError("");
    setDone("");
  }, [targetId]);
  // 지금 계정(상태 표시 · 이미 등록된 계정은 등록을 건너뛰려고). 대상 · 바깥 변경 때 다시 읽는다(안내는 그대로)
  // biome-ignore lint/correctness/useExhaustiveDependencies: revision 은 다시 읽는 트리거
  useEffect(() => {
    if (!targetId) return;
    let live = true;
    setReadFailed(false);
    getAccounts({ id: targetId, origin: "", state: "approved" })
      .then((r) => {
        if (live) setRows(r.accounts);
      })
      .catch(() => {
        if (live) setReadFailed(true);
      });
    return () => {
      live = false;
    };
  }, [targetId, revision]);

  const [labelA, labelB] = pairLabels(rows, owner, cross);
  const labelC = thirdLabel(rows, labelA, labelB);
  const slots: Slot[] = [
    // 줄 이름은 '계정 A · 계정 B'만(사용자 11/24: 소유 · 교차 글자는 헷갈려서 뺌 — A 가 만들고 B 가 읽는 역할은 정책 선언이 정함)
    { key: "A", label: labelA, role: "member", title: "계정 A", user: userA, pass: passA },
    { key: "B", label: labelB, role: "member", title: "계정 B", user: userB, pass: passB },
    // '선택' 글자는 뺐다(사용자 12/14) — 관리자 칸은 비워 둬도 점검은 시작된다(위 ※)
    { key: "C", label: labelC, role: "admin", title: "계정 C", user: userC, pass: passC },
  ];
  const find = (label: string) => rows?.find((a) => a.ref === label);
  const adminAccount = find(labelC);

  function save() {
    // 값은 여기서 한 번 읽고 바로 비운다(보내지 않는 경우도)
    const typed = slots.map((x) => {
      const username = x.user.current?.value ?? "";
      const password = x.pass.current?.value ?? "";
      if (x.user.current) x.user.current.value = "";
      if (x.pass.current) x.pass.current.value = "";
      return { ...x, username, password };
    });
    setError("");
    setDone("");
    if (busy || !rows || !targetId) return;
    const filled = typed.filter((x) => x.username || x.password);
    // D2: 이 저장에서 자격을 넣은 칸만 운영자의 역할 진술로 본다. 손대지 않은 이전 계정을 자동으로 진술하지 않는다.
    if (!filled.length) {
      setError("아이디 / 비밀번호를 넣으세요");
      return;
    }
    for (const x of filled) {
      if (!isValidAccountLabel(x.label) || !validAccountCredential(x.username, x.password)) {
        setError(`계정 ${x.key}: ${accountWriteFailureText(new Error("invalid_account_credential"))}`);
        return;
      }
    }
    const id = targetId;
    setBusy(true);
    (async () => {
      for (const x of filled) {
        const existing = find(x.label);
        if (!existing) await registerAccount(id, x.label);
        // 관리자 C는 자격을 넣기 전에 모델 실행에서 제외한다. 뒤 단계가 실패해도 자격이 먼저 노출되지 않는다.
        if (x.role === "admin" && existing?.verificationOnly !== true) {
          if (!(await setAccountVerificationOnly(id, x.label, true)))
            throw new Error("verification_only_not_confirmed");
        }
        if (!(await setAccountCredential(id, x.label, x.username, x.password)))
          throw new Error("credential_not_confirmed");
      }
      // 칸의 역할은 자격 뒤에 진술한다(자격 교체가 서버 진술을 다시 확인으로 돌린 뒤 새 자격에 묶이게).
      for (const x of filled) {
        if (!(await setAccountRole(id, x.label, x.role))) throw new Error("role_not_confirmed");
      }
      return getAccounts({ id, origin: "", state: "approved" });
    })()
      .then((r) => {
        if (current.current !== id) return;
        setRows(r.accounts);
        setDone("저장함");
        onAdded?.();
      })
      .catch((e: unknown) => {
        if (current.current === id) setError(accountWriteFailureText(e));
        // 중간 단계까지 된 경우(등록만) 상태를 맞추려고 다시 읽는다
        getAccounts({ id, origin: "", state: "approved" })
          .then((r) => {
            if (current.current === id) setRows(r.accounts);
          })
          .catch(() => undefined);
        onAdded?.();
      })
      .finally(() => setBusy(false));
  }

  // 줄 버튼: 그 계정만 자격 철회. 값은 보내지 않는다
  function clearOne(label: string) {
    if (busy || !rows || !targetId) return;
    const id = targetId;
    setError("");
    setDone("");
    setBusy(true);
    clearAccountCredential(id, label)
      .then((cleared) => {
        if (!cleared) throw new Error("credential_not_cleared");
        return getAccounts({ id, origin: "", state: "approved" });
      })
      .then((r) => {
        if (current.current !== id) return;
        setRows(r.accounts);
        setDone("자격을 지웠습니다");
        onAdded?.();
      })
      .catch((e: unknown) => {
        if (current.current === id) setError(accountWriteFailureText(e));
      })
      .finally(() => setBusy(false));
  }

  // 검증 전용 진술은 자격 입력 없이도 바꿀 수 있다. 보통 다음 회차 결속부터 반영되며 학습 로그인 재현은 예외다.
  function changeVerificationOnly(label: string, enabled: boolean) {
    if (busy || !rows || !targetId) return;
    const id = targetId;
    setError("");
    setDone("");
    setBusy(true);
    setAccountVerificationOnly(id, label, enabled)
      .then((confirmed) => {
        if (!confirmed) throw new Error("verification_only_not_confirmed");
        return getAccounts({ id, origin: "", state: "approved" });
      })
      .then((r) => {
        if (current.current !== id) return;
        setRows(r.accounts);
        setDone(enabled ? "검증 전용으로 설정했습니다" : "검증 전용을 해제했습니다");
        onAdded?.();
      })
      .catch((e: unknown) => {
        if (current.current === id) setError(accountWriteFailureText(e));
      })
      .finally(() => setBusy(false));
  }

  // 대상 승인 전엔 글 없이 [저장]만 꺼 둔다(사용자 12/14 — '대상이 승인되면 저장할 수 있습니다' 뺌)
  const blocked = targetId && readFailed ? "계정 정보를 읽지 못했습니다" : null;

  const stateOf = (a: TargetAccount | undefined): string => {
    if (rows && !a) return "등록 안 됨";
    if (rows) return a?.credentialConfigured ? "자격 등록됨" : "자격 없음";
    return targetId ? "확인 중" : "대상 승인 전";
  };
  // 아이디 · 비밀번호 칸(두 모양 같음). 값은 상태에 두지 않는다(위 ※)
  const inputsOf = (x: Slot) => (
    <>
      <input
        ref={x.user}
        id={`${uid}-${x.key}-u`}
        className={s.inp}
        type="text"
        aria-label={`계정 ${x.key} 아이디`}
        placeholder="아이디"
        {...NO_SPACE_USERNAME}
        autoComplete="off"
        data-1p-ignore
        data-lpignore="true"
        data-form-type="other"
        spellCheck={false}
      />
      <input
        ref={x.pass}
        id={`${uid}-${x.key}-p`}
        className={s.inp}
        type="password"
        aria-label={`계정 ${x.key} 비밀번호`}
        // 저장한 줄도 괄호 덧말 없이 '비밀번호'(사용자 12/15)
        placeholder="비밀번호"
        autoComplete="off"
        data-1p-ignore
        data-lpignore="true"
        data-form-type="other"
      />
    </>
  );
  // 역할 재확인 딱지는 자격이 있는데 그 자격에 역할이 아직 진술되지 않은 계정에만 붙인다
  const reconfirmShown = (a: TargetAccount | undefined) => !!a?.roleReconfirmRequired && !!a.credentialConfigured;
  // 칸의 역할과 계정 진술이 어긋날 때만 붙는 딱지(두 모양 같음)
  const roleWarnings = (x: Slot, a: TargetAccount | undefined) => (
    <>
      {/* 자격을 바꿔 칸의 역할이 아직 새 자격에 진술되지 않은 계정(§2-1). 자격을 이 칸에 다시 넣어야 한다. 자격이 없는 줄(새 점검을
          만들 때 서버가 지운 뒤 등)은 넣어 저장하면 칸의 역할이 진술되므로 딱지를 달지 않는다 */}
      {reconfirmShown(a) ? (
        <span
          className={cx(s.tag, s.out)}
          title="자격이 바뀌어 예전 역할 확인을 새 자격에 이어 쓰지 않습니다. 자격을 이 칸에 다시 넣고 저장하면 역할을 진술합니다."
        >
          역할 다시 확인
        </span>
      ) : null}
      {reconfirmShown(a) && a?.previousRole && a.previousRole !== x.role ? (
        <span className={cx(s.tag, s.out)} title={`이전 진술은 ${ACCOUNT_ROLE_TEXT[a.previousRole]}였습니다.`}>
          이전 역할이 이 자리와 다름
        </span>
      ) : null}
      {/* 칸과 다른 역할이 이미 진술된 계정(예: 관리자로 진술한 계정이 일반 회원 칸에 있음). 자격을 새로 넣어 저장해야 칸의 역할이 된다 */}
      {a?.role && a.role !== x.role ? (
        <span className={cx(s.tag, s.out)} title={`이 계정은 ${ACCOUNT_ROLE_TEXT[a.role]}(으)로 진술돼 있습니다.`}>
          저장된 역할이 이 자리와 다름
        </span>
      ) : null}
    </>
  );
  const hasRoleWarning = (x: Slot, a: TargetAccount | undefined) =>
    reconfirmShown(a) || (!!a?.role && a.role !== x.role);
  const foot = (
    <>
      {/* 새 점검 로그인 칸에서는 검증 전용 안내 문장을 두지 않는다(사용자 12/11 '그냥 지우면?'). 저장 때 C를 검증 전용으로 두는
          동작과 [계정 C 검증 전용 해제] 버튼은 그대로다. 시험 계정 화면은 그대로 보인다 */}
      {compact ? null : (
        <p className={s.help}>
          계정 C를 저장하면 검증 전용으로 설정해 모델 점검에서 제외하고 프로그램 검증에만 씁니다.
          {adminAccount
            ? " 변경은 다음 점검부터 반영됩니다. 진행 중인 선택 검증의 로그인은 즉시 멈출 수 있습니다."
            : null}
        </p>
      )}
      {blocked ? <p className={s.empty}>{blocked}</p> : null}
      <button className={cx(s.btn, s.pri)} type="button" disabled={busy || !targetId || !rows} onClick={save}>
        {busy ? "저장하는 중…" : "저장"}
      </button>
      {action}
      {error ? (
        <p className={s.err} role="alert">
          {error}
        </p>
      ) : null}
      {done ? <p role="status">{done}</p> : null}
    </>
  );

  if (compact)
    return (
      <section className={s["acct-rows"]} aria-label="시험 계정">
        {slots.map((x) => {
          const a = find(x.label);
          return (
            // biome-ignore lint/a11y/useSemanticElements: 이름 · 아이디 · 비밀번호 한 줄 묶음(fieldset 테두리 없이)
            <div role="group" aria-label={`계정 ${x.key}`} key={`${targetId}:${x.key}:${x.label}`}>
              <div className={s.acct}>
                {/* 내부 별칭은 마우스를 올리면만(시험 계정 화면과 같음). 관리자 칸은 비워도 된다 */}
                <span className={s.an} title={`별칭 ${x.label}`}>
                  {`계정 ${x.key}`}
                  <small className={x.role === "admin" ? s.adm : undefined}>
                    {x.role === "admin" ? "관리자" : ACCOUNT_ROLE_TEXT[x.role]}
                  </small>
                  {/* '저장됨' 글자는 뺐다(사용자 12/15) */}
                </span>
                {inputsOf(x)}
              </div>
              {hasRoleWarning(x, a) ? <div className={s["acct-rows-tags"]}>{roleWarnings(x, a)}</div> : null}
            </div>
          );
        })}
        <div className={s["acct-rows-foot"]}>
          {rows && adminAccount && adminAccount.verificationOnly !== null ? (
            <button
              className={cx(s.btn, s.sm)}
              type="button"
              disabled={busy}
              onClick={() => changeVerificationOnly(labelC, !adminAccount.verificationOnly)}
            >
              {adminAccount.verificationOnly ? "계정 C 검증 전용 해제" : "계정 C 검증 전용으로 설정"}
            </button>
          ) : null}
          {foot}
        </div>
      </section>
    );

  return (
    <section className={s["acct-quick"]} aria-label="시험 계정">
      {/* 대상 로그인 방식(9칸) 입력은 9칸-2a(#1027)에서 숨겼다 — 모델이 직접 로그인하고(11/26 결정) 계정 붙은 #950 후보는 9칸이
          있어도 검증하지 않는다. 운영자 API(GET · PUT …/login)는 9칸-2b까지 남고, 상자 코드(TargetLoginForm)는 9칸-2b에서 걷는다 */}
      <h3 className={s["acct-quick-h"]}>시험 계정</h3>
      {slots.map((x) => {
        const a = find(x.label);
        const state = stateOf(a);
        return (
          // biome-ignore lint/a11y/useSemanticElements: 아이디 · 비밀번호 두 칸 묶음(fieldset 테두리 없이)
          <div
            className={s["acct-pair"]}
            role="group"
            aria-label={`계정 ${x.key}`}
            key={`${targetId}:${x.key}:${x.label}`}
          >
            <div className={s["acct-pair-h"]}>
              {/* 내부 별칭(vampi-a 등)은 서버 · 정책 선언이 계정을 가리키는 이름이라 화면엔 안 보이고 마우스를 올리면만(사용자 11/24) */}
              <b title={`별칭 ${x.label}`}>{x.title}</b>
              {/* 칸의 역할(D2): 이 칸에 저장한 계정은 이 역할로 진술된다 */}
              <span
                className={cx(s.tag, s.in)}
                title="대상 서비스에서의 권한입니다(JinDo 관리자와 상관없음). 보낼 수 있는 요청을 늘리지 않습니다."
              >
                {x.role === "admin" ? "관리자" : "일반 회원"}
              </span>
              <span className={cx(s.tag, state === "자격 등록됨" ? s.in : s.ex)}>{state}</span>
              {/* 모델이 배운 로그인 방법(배움 · 검증됨, #996 login_method) */}
              <LoginMethodTag account={a} />
              {roleWarnings(x, a)}
              {a?.verificationOnly === true ? (
                <span className={cx(s.tag, s.in)} title="모델 점검에는 싣지 않고 프로그램 검증에만 씁니다.">
                  검증 전용
                </span>
              ) : null}
              {a?.verificationOnly === null ? <span className={cx(s.tag, s.out)}>검증 전용 확인 못 함</span> : null}
              {a && a.verificationOnly !== null ? (
                <button
                  className={cx(s.btn, s.sm)}
                  type="button"
                  disabled={busy}
                  onClick={() => changeVerificationOnly(x.label, !a.verificationOnly)}
                >
                  {a.verificationOnly ? "검증 전용 해제" : "검증 전용으로 설정"}
                </button>
              ) : null}
              {/* 그 계정만 자격 철회(#982 이동찬 P2, 예전 '표시 해제'가 하던 일) */}
              {state === "자격 등록됨" ? (
                <button
                  className={cx(s.btn, s.sm, s["acct-pair-act"])}
                  type="button"
                  disabled={busy}
                  onClick={() => clearOne(x.label)}
                >
                  자격 지우기
                </button>
              ) : null}
            </div>
            <div className={s["acct-pair-in"]}>{inputsOf(x)}</div>
          </div>
        );
      })}
      {foot}
    </section>
  );
}
