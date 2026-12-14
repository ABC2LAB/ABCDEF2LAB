"use client";

// 새 점검 (시안 짜임: 대상 · 분석 모델 · 작업 + 오른쪽 점검 요약 · 안전 정책 · 시작).
// 순서: 입력 → [승인 범위 확인](초안 + 서버 범위 확인, DNS·HTTP·모델 호출 없음) → 서버가 돌려준 범위·예산을 오른쪽에서 보고
// 동의 상자 → [점검 시작]. 시작 전에는 task · Planner · 대상 송신 · 단회 권위를 만들지 않는다(서버 계약).
// URL 은 요청일 뿐이고 허가는 서버 설치 범위와 E② 가 정한다.
// 입력은 한 쪽(시안 fgrps · fgrp)에 대상 · 분석 모델 · 로그인 · 점검 설정을 차례로 둔다(사용자 11/24, 2쪽 · [다음] · [이전]을
// 없앰). [승인 범위 확인]은 화면 바닥 줄(formbar) 오른쪽 끝에 둔다. 범위 확인 뒤 단계(승인 대기 · 승인 범위 다시 확인 · 동의 ·
// 점검 시작)는 오른쪽 요약 패널에만 둔다(패널을 접으면 패널을 펴서 본다).
// 로그인 '아이디 · 비밀번호'는 시험 계정 화면과 같은 3칸 상자(QuickTestAccount — A · B 일반 회원, C 관리자 선택)로 실제 저장한다
// (사용자 12/07 — 시안 두 줄 'A 관리자 / B 일반'은 저장되지 않고 역할도 시험 계정 화면과 반대였다).
// 실배포 화면 기준 정리(사용자 12/07, 흐름은 탐색 → 진단 → 재현 · 검증 고정): 서버로 가지 않던 시안 칸을 뺐다 — 로그인
// 방법(쿠키 붙여넣기)은 없앴고, 로그인 여부(로그인해서 / 로그인 없이 점검)는 서버 입력 without_test_accounts 로 실제로 보내며
// (사용자 12/07 화면 확인 뒤), 점검 목표 · '기타'와 요약의 점검 목표 줄은 없앴고,
// LLM 서버 주소 칸은 '설치 때 정한 서버로만 보냄' 안내 한 줄로 바꿨다. 진단 모드 · 제외 경로(점검 설정)는 탐색 흐름이 있는
// 설치에서만 그린다(새 설치는 탐색 흐름 필수, 옛 설치는 받지 않음). 서버가 정하는 값(점검 범위 · 워커 수 · LLM 연결 상태 ·
// 최근 주소)은 지어내지 않는다.

import { type ReactNode, useCallback, useEffect, useMemo, useRef, useState } from "react";

import { ApiError } from "@/lib/diagnosis/api";
import {
  type URLDiagnosisInput,
  type URLDiagnosisModel,
  type URLDiagnosisProfile,
  type URLStartConfirmation,
  urlDiagnosisInput,
  type WorkflowMode,
} from "@/lib/diagnosis/diagnosis-url";
import {
  type ExternalTransferConsent,
  readExternalTransferConsent,
  recordExternalTransferConsent,
} from "@/lib/diagnosis/external-transfer-consent";
import { readTargetAccountPresence } from "@/lib/diagnosis/target-account-presence";

import { cx } from "../../lib/cx";
import { type ConfirmationPlan, confirmationPlanOf } from "../../live/confirmationPlan";
import { getDeclaration } from "../../live/declaration";
import { fmtDur, shortTimeOf } from "../../live/map";
import { useNow } from "../../live/parts";
import { disconnectUrl, runUrlAction, setUrlConfirmed, useUrl, useUrlGates } from "../../live/urlDiagnosis";
import { scanViewFor, URL_ENDED_STATES, urlHost, urlTargetHint } from "../../live/urlMap";
import { useShell } from "../../shell";
import { useWb } from "../../store";
import { Icon } from "../../ui/icons";
import { CloseInspButton, HelpTip, InspOpenButton, PaneToggle } from "../../ui/parts";
import s from "../../workbench.module.css";
import { ApprovedWriteNotice } from "./ApprovedWriteNotice";
import { ExternalModelSettings } from "./ExternalModelSettings";
import { QuickTestAccount } from "./QuickTestAccount";
import { ResetConsentLine, useResetConfirmation } from "./ResetConsentLine";
import { StuckReleaseBox } from "./StuckReleaseBox";
import { TargetApprovalPanel, type TargetStatus } from "./TargetApprovalPanel";
import { reasonText, UrlHead, UrlNotices, UrlPill } from "./urlParts";

/** 입력 → 서버에 보낼 초안 입력 (팀 lib 검사를 통과해야만). */

/** 시작 전 범위의 승인 방식(서버 값). */
type ApprovalMode = "preauthorized_scope" | "confirm_every_request" | "workbench_selective_v1";
// 점검 이름(display_name)은 선택 칸으로 받는다(사용자 11/18 — 서버 목록은 원문 URL 을 주지 않아 이름이 없으면 줄이
// 'prep-…' 진단 ID 로만 보였다). 비우면 보내지 않는다.
function draftInput(
  target: string,
  profile: string,
  name: string,
  mode?: WorkflowMode,
  excludes = "",
  startConfirmation: URLStartConfirmation = {},
  withoutTestAccounts = false,
): URLDiagnosisInput | null {
  if (!profile) return null;
  try {
    return urlDiagnosisInput(target, profile, name, mode, excludes, startConfirmation, withoutTestAccounts);
  } catch {
    return null;
  }
}

// 진단 모드 고르기: 이름만(사용자 12/14 — 두 모드 밑 설명 문장 뺌)
const MODES = [
  ["user_approval_v1", "사용자 승인"],
  ["ai_auto_v1", "AI 자동 승인"],
] as const;
const MODE_NAME: Readonly<Record<WorkflowMode, string>> = Object.fromEntries(MODES) as Record<WorkflowMode, string>;

// 요약 '진단 모드' 줄 밑 짧은 말 (범위 확인 뒤 scope.approval_mode). 안전 장치 목록의 긴 승인 방식 줄은 이 줄과 겹쳐
// 뺐다(사용자 11/18) — 임의 query 등 자세한 건 '정책 전체 보기'
const APPROVAL_MODE_SHORT: Readonly<Record<ApprovalMode, string>> = {
  preauthorized_scope: "쓰기 요청 없음 (읽기만)",
  confirm_every_request: "모든 요청 한 건씩 승인",
  workbench_selective_v1: "쓰기 요청 한 건씩 승인",
};
// 자동 모드(preauthorized_scope)는 범위에 쓰기 메서드가 있으면 그 쓰기를 건별 확인 없이 보낸다(C21).
const WRITE_METHODS = ["POST", "PUT", "PATCH", "DELETE"];
function approvalRule(mode: ApprovalMode, methods: readonly string[]): string {
  const writes = methods.filter((m) => WRITE_METHODS.includes(m));
  if (mode === "preauthorized_scope" && writes.length > 0) return `쓰기(${writes.join("/")}) 건별 확인 없이 보냄`;
  return APPROVAL_MODE_SHORT[mode];
}
/** 안전 정책 한 줄 (시안 ilist). */
function Rule({ t, sub, warn = false, tip }: { t: ReactNode; sub?: string; warn?: boolean; tip?: ReactNode }) {
  return (
    <li>
      <Icon name={warn ? "alert" : "check"} />
      <div>
        {t}
        {tip}
        {sub !== undefined ? <small>{sub}</small> : null}
      </div>
    </li>
  );
}

/** 연결 전 딱지: 시안 칸은 있으나 서버 입력 · 데이터가 없어 꺼 둔 칸 (NotYet 과 같은 모양, 글만 '연결 전'). */
function Unwired({ why }: { why: string }) {
  return (
    <span className={cx(s.tag, s.out)} title={why}>
      연결 전<span className={s["sr-only"]}>{` / ${why}`}</span>
    </span>
  );
}
const NO_INPUT = "서버 진단 입력에 칸이 없습니다";
/** 주소 칸에서 손을 멈춘 지 이만큼 지나야 주소 밑 안내를 띄우고 그 주소로 대상 승인 · 시험 계정 유무를 묻는다(ms). */
const URL_TYPING_PAUSE_MS = 700;
/** 로컬 모델 서버는 설치가 정한다(사용자 12/07 실배포 기준 — 화면은 주소를 받지도 보이지도 않는다) */
export const LOCAL_MODEL_NOTE = "설치 때 정한 로컬 모델 서버로만 보냄 / 바꾸려면 다시 설치";
/** 로그인 칸의 상태 줄(사용자 12/07): 고른 로그인 여부로 서버가 이 회차에 실제로 하는 일 */
export const LOGIN_WITH_ACCOUNTS = "저장된 시험 계정으로 로그인해서 점검합니다";
export const LOGIN_WITHOUT_ACCOUNTS = "IDOR / 관리자 기능 점검은 빠집니다 (계정이 있어야 함)";
export const LOGIN_NEEDS_ACCOUNTS = "저장된 시험 계정이 없습니다 / 아래에 저장하거나 '로그인 없이 점검'을 고르세요";
export const LOGIN_NONE_SAVED = "저장된 시험 계정이 없어 로그인 없이 점검합니다";
export const LOGIN_UNKNOWN = "시험 계정 유무를 확인하지 못했습니다";
/** 로그인 상태 줄: 로그인 없이 고름 → 시험 계정으로 로그인 → 읽지 못함 → 읽었고 없음 → 아직 묻지 않음(줄 없음) */
function loginLineOf(o: {
  without: boolean;
  withAccounts: boolean;
  read: boolean;
  failed: boolean;
  locked: boolean;
}): string | null {
  if (o.without) return LOGIN_WITHOUT_ACCOUNTS;
  if (o.withAccounts) return LOGIN_WITH_ACCOUNTS;
  if (o.failed) return LOGIN_UNKNOWN;
  if (o.read) return o.locked ? LOGIN_NONE_SAVED : LOGIN_NEEDS_ACCOUNTS;
  return null;
}
/** 제어 문자(줄바꿈 · 탭 등)를 뺀다 — 한 줄 칸에 남지 않게(점검 이름 칸과 같은 규칙) */
function withoutControlChars(v: string): string {
  return Array.from(v)
    .filter((ch) => ch.charCodeAt(0) >= 32 && (ch.charCodeAt(0) < 127 || ch.charCodeAt(0) > 159))
    .join("");
}
/** 제외 경로 칸의 흐린 예시. 경로 단위라 query(?) 없이 — 서버 · 웹 입력 검사가 '?' 를 받지 않는다. */
export const EXCLUDE_EXAMPLE = "/logout\n/delete";
/**
 * 제외 경로 칸은 한 줄에 쉼표로 나눠 적는다(사용자 11/24, 원래 줄마다 하나). 서버 입력(excluded_paths)은 그대로 줄마다 하나라
 * 쉼표로 나누고 앞뒤 공백을 지워 줄로 잇는다. 경로에는 공백을 쓸 수 없어(서버 · urlDiagnosisInput 검사) 지워도 뜻이 같다.
 * 경로 안의 쉼표는 구분자로 읽힌다.
 */
export function excludedLines(oneLine: string): string {
  return oneLine
    .split(",")
    .map((p) => p.trim())
    .filter(Boolean)
    .join("\n");
}
/** 줄마다 하나인 제외 경로를 칸에 보일 한 줄(쉼표)로 */
export function excludedOneLine(lines: string): string {
  return lines
    .split("\n")
    .map((p) => p.trim())
    .filter(Boolean)
    .join(", ");
}
/** 시작 확인 두 진술의 문장. 초안 입력(exclusions_reviewed · backup_confirmed)에 이 진술 여부가 기록된다. */
export const EXCLUSIONS_REVIEWED_STATEMENT =
  "GET으로 상태가 바뀌는 주소를 확인해 제외 경로에 넣었거나, 그런 주소가 없음을 확인했습니다.";
// 체크 줄 글엔 괄호 덧말을 두지 않는다(사용자 12/14)
export const BACKUP_CONFIRMED_STATEMENT = "점검 대상이 복사본이거나, 원본이면 백업이 있습니다.";

/** 외부 모델 연결 방식(mode)의 화면 이름 (시안 #nProv). */
const PROVIDER_NAME: Readonly<Record<URLDiagnosisModel["mode"], string>> = { openrouter: "OpenRouter" };

/** 모델 고르기 칸의 이름: 외부 모델은 제공자 · 승인한 endpoint, 로컬은 모델 이름. */
function profileChoiceLabel(p: URLDiagnosisProfile): string {
  return p.model ? `${PROVIDER_NAME[p.model.mode]} / ${p.model.provider}` : p.model_label;
}

/** live 새 점검 (URL 진단). */
/** [URL 인증]이 꺼진 까닭(마우스를 올리면) */
const URL_AUTH_WAIT: Partial<Record<TargetStatus, string>> = {
  invalid: "점검할 사이트 주소를 먼저 넣으세요",
  loading: "이 주소의 승인 상태를 확인하는 중입니다",
};
/** 주소 옆 인증 칸(사용자 11/24). 상태는 대상 승인 상자(TargetApprovalPanel onStatus)가 서버 답으로 알린다 */
function UrlAuthSlot({
  status,
  busy,
  expanded,
  onOpen,
}: {
  status: TargetStatus;
  busy: boolean;
  expanded: boolean;
  onOpen: () => void;
}) {
  if (status === "unsupported") return null;
  if (status === "approved") return <span className={cx(s.pill, s.ok)}>인증됨</span>;
  if (status === "pending") return <span className={cx(s.pill, s.wait)}>TXT 확인 대기</span>;
  // 확인 실패(uncertain)여도 누를 수 있다: 등록 칸을 열고 한 번 더 묻는다(등록 버튼은 확인될 때까지 꺼짐)
  const ready = status === "none" || status === "revoked" || status === "uncertain";
  return (
    <button
      className={s.btn}
      type="button"
      disabled={busy || !ready}
      title={URL_AUTH_WAIT[status]}
      aria-expanded={expanded}
      onClick={onOpen}
    >
      URL 인증
    </button>
  );
}

export function UrlNewScanLive() {
  const { goTo, route } = useShell();
  // 승인 만료가 오늘이 아니면 날짜도 보이려고 지금 시각을 둔다(렌더 중 시계를 읽지 않음)
  const now = useNow();
  const cap = useUrl((st) => st.cap);
  const handle = useUrl((st) => st.handle);
  const job = useUrl((st) => st.job);
  const flowStage = useUrl((st) => st.flow?.stage ?? null);
  const verified = useUrl((st) => st.verified);
  const busy = useUrl((st) => st.busy);
  const confirmed = useUrl((st) => st.confirmed);
  const resetSeq = useUrl((st) => st.resetSeq);
  const g = useUrlGates();
  const prefill = useWb((st) => st.prefill);
  const focusTargetOn = useWb((st) => st.focusTargetOn);
  const profiles = cap.kind === "v2" ? cap.catalog.profiles : [];
  const locals = profiles.filter((p) => !p.model?.external_transfer);
  const externals = profiles.filter((p) => p.model?.external_transfer);

  const [target, setTarget] = useState("");
  const [name, setName] = useState("");
  const [kind, setKind] = useState<"local" | "external">(locals.length || !externals.length ? "local" : "external");
  const [profileId, setProfileId] = useState("");
  const [workflowMode, setWorkflowMode] = useState<WorkflowMode>("user_approval_v1");
  const [excluded, setExcluded] = useState("");
  const [credentialReady, setCredentialReady] = useState(false);
  // 로그인 여부를 사용자가 직접 골랐는가(사용자 12/07). 고르지 않았으면 대상 시험 계정 유무를 따른다(있으면 로그인해서)
  const [authPick, setAuthPick] = useState<"in" | "pub" | null>(null);
  const [accountRevision, setAccountRevision] = useState(0);
  // 새 점검 화면 진입 세대(아래 route 효과가 올린다) — 진입마다 정책 선언을 다시 읽는 트리거
  const [entryGen, setEntryGen] = useState(0);
  // E③: 대상 칸이 서버에서 확인한 대상(id · 상태), 그 대상 선언으로 본 확정 단계 계획, 리셋 확인 상태
  const [productTarget, setProductTarget] = useState<{ id: string; state: string } | null>(null);
  // 주소 옆 인증 칸(사용자 11/24): 대상 승인 상자가 알려 준 상태와, [URL 인증]을 누를 때마다 올리는 펼침 신호
  const [urlAuth, setUrlAuth] = useState<TargetStatus>("invalid");
  const [urlAuthOpen, setUrlAuthOpen] = useState(0);
  const [urlAuthExpanded, setUrlAuthExpanded] = useState(false);
  const [confirmationPlan, setConfirmationPlan] = useState<ConfirmationPlan | null>(null);
  // 지금 대상 판에 유효한 선언이 있는지. 서버 리셋 게이트는 이때만 시작을 거절한다(e3RunStartRefusal)
  const [declarationActive, setDeclarationActive] = useState(false);
  // 대상 리셋 확인(약관 동의의 한 칸, 사용자 12/15). 대상이나 그 상태가 바뀌면 다시 읽는다
  const reset = useResetConfirmation(productTarget?.id ?? null, productTarget?.state ?? "");
  const resetState = reset.state;
  // 리셋 진술에 동의한 기록 줄 참조. 기록이 바뀌면 참조가 달라 체크가 풀린다
  const [resetAgreedRef, setResetAgreedRef] = useState("");
  // [URL 인증]의 대상 등록 동의 체크 줄을 그릴 자리(오른쪽 약관 동의 맨 위, 사용자 12/15)
  const [urlAuthConsentHost, setUrlAuthConsentHost] = useState<HTMLDivElement | null>(null);
  const [planUnknown, setPlanUnknown] = useState(false);
  // 승인된 대상만 선언을 읽는다(선언은 승인된 대상에만 저장된다). 못 읽으면 '확정 단계 없음'으로 추정하지 않는다(규칙 5)
  const approvedTargetId = productTarget?.state === "approved" ? productTarget.id : null;
  // 로그인 칸의 시험 계정 상자가 쓰는 대상(승인 전이면 null — 칸은 보이고 저장만 막힌다). 상자는 id 만 쓴다
  const accountTarget = useMemo(
    () => (approvedTargetId ? { id: approvedTargetId, origin: "", state: "approved" } : null),
    [approvedTargetId],
  );
  // 로그인 칸에서 계정을 저장한 횟수 — 대상의 시험 계정 유무를 다시 읽는 트리거
  const [accountsGen, setAccountsGen] = useState(0);
  // biome-ignore lint/correctness/useExhaustiveDependencies: entryGen 은 화면에 들어올 때마다 다시 읽는 트리거
  useEffect(() => {
    setConfirmationPlan(null);
    setDeclarationActive(false);
    setPlanUnknown(false);
    if (!approvedTargetId) return;
    const controller = new AbortController();
    getDeclaration(approvedTargetId, controller.signal)
      .then((load) => {
        if (controller.signal.aborted) return;
        setConfirmationPlan(confirmationPlanOf(load));
        setDeclarationActive(load.state === "current");
        setPlanUnknown(load.state === "unavailable" || load.state === "invalid");
      })
      .catch((error: unknown) => {
        if (controller.signal.aborted) return;
        console.warn("정책 선언을 읽지 못해 확정 단계 여부를 모름", error instanceof Error ? error.name : "unknown");
        setPlanUnknown(true);
      });
    return () => controller.abort();
  }, [approvedTargetId, entryGen]);
  // 대상(또는 그 상태)이 바뀌면 리셋 상태는 useResetConfirmation 이 버리고 다시 읽는다
  const onProductTarget = useCallback((t: { id: string; state: string } | null) => {
    setProductTarget(t);
  }, []);
  const [accountPresence, setAccountPresence] = useState<{
    key: string;
    value: boolean;
    failed: boolean;
    /** 시험 계정 자격은 있는데 대상 로그인 방식이 없음(#914 login_method_missing) */
    loginMissing: boolean;
  }>({
    key: "",
    value: false,
    failed: false,
    loginMissing: false,
  });
  // 로그인 방식이 없을 때 '이번에는 익명으로 점검'을 직접 골랐는가(#914 인계: 고르지 않으면 시작 화면에 머문다). 대상이 바뀌면 풀린다
  const [anonChoice, setAnonChoice] = useState({ key: "", on: false });
  // 이 설치의 외부 전송 동의(설치 때 한 번, 2026-11-26). 외부 모델을 고르면 읽고, 동의를 남기면 그 결과로 바꾼다.
  // 조회 실패는 동의 없음이 아니다 — 외부 모델 점검을 막고 '확인하지 못함'으로 보인다
  const [transferConsent, setTransferConsent] = useState<
    { state: "idle" | "loading" | "failed" } | { state: "ready"; value: ExternalTransferConsent }
  >({ state: "idle" });
  const [consentSeq, setConsentSeq] = useState(0);
  const [consentChecked, setConsentChecked] = useState(false);
  const [consentSaving, setConsentSaving] = useState(false);
  const [consentError, setConsentError] = useState("");
  // 시작 확인 두 진술. 초안 입력에 들어가 초안을 만들 때 굳으므로 '승인 범위 확인' 전에 받는다.
  const [startConfirm, setStartConfirm] = useState({ key: "", exclusions: false, backup: false });
  // 주소 칸을 한 번이라도 고쳤는가: 처음 들어온 빈 칸에는 빨간 안내를 띄우지 않고, 지웠을 때만 띄운다 (시안 #nHost)
  const [touched, setTouched] = useState(false);
  // 주소를 치는 중인가: 치는 동안은 주소 밑 안내 줄을 띄우지 않고, 주소로 서버에 묻는 일(대상 승인 · 시험 계정 유무)도 치기
  // 전 주소(heldUrl)의 답을 그대로 둔다. 'https://' · 'vampi.' · 'vampi.test:' 처럼 치는 중간 모양마다 안내 줄 · 대상 승인 칸 ·
  // 로그인 상태 줄이 생겼다 사라지며 밑 칸 전체가 위아래로 흔들렸다(사용자 12/11). 손을 멈추거나 칸을 떠나면 그 주소로 보이고
  // 묻는다. 버튼 막힘(canSend) · 바닥 줄 이유 · 시작 확인 진술은 그대로 지금 주소를 바로 따른다
  const [urlTyping, setUrlTyping] = useState(false);
  const [heldUrl, setHeldUrl] = useState("");
  // biome-ignore lint/correctness/useExhaustiveDependencies: target 은 한 글자 칠 때마다 멈춤 시계를 다시 거는 트리거
  useEffect(() => {
    if (!urlTyping) return;
    const timer = window.setTimeout(() => setUrlTyping(false), URL_TYPING_PAUSE_MS);
    return () => window.clearTimeout(timer);
  }, [urlTyping, target]);
  // 새 점검에 들어올 때마다 대상의 시험 계정 유무·정책 선언을 다시 읽는다. 처음 한 번만 읽으면 그 뒤 시험 계정·정책 선언
  // 화면에서 더한 계정·선언이 반영되지 않아 "로그인 없이 진행"·확정 단계 안내 없음으로 남았다(1차 리허설 F2와 같은 종류,
  // 2026-11-22 합친 빌드 자동화에서 재현)
  // 새 점검에 들어온 순간 보던 점검이 끝난 점검이면 그 점검을 떼고 빈 입력으로 시작한다(사용자 11/24: '끝난 점검이라 입력이
  // 잠겨 있습니다 · 새로 입력' 없이 새 점검을 누르면 바로 다른 점검). 들어온 순간에만 본다 — 새 점검 화면에 있는 동안 고른
  // 끝난 점검은 떼지 않는다. 진행 중 · 범위 확인 뒤 점검은 그대로 이어 본다
  const freshOnEntry = useRef(false);
  useEffect(() => {
    if (route === "new") {
      setEntryGen((n) => n + 1);
      setAccountRevision((n) => n + 1);
      freshOnEntry.current = true;
    }
  }, [route]);
  const endedJob = !!job && URL_ENDED_STATES.includes(job.state);
  useEffect(() => {
    if (route !== "new" || !freshOnEntry.current || busy) return;
    // 이어 보는 점검의 상태를 아직 읽는 중이면 기다린다
    if (handle && !job) return;
    if (endedJob) disconnectUrl();
    // 조회 중이라 떼지 못했으면(disconnectUrl 이 그냥 돌아옴) 다음 바뀜에 다시 본다
    freshOnEntry.current = endedJob && !!useUrl.getState().handle;
  }, [route, handle, job, endedJob, busy]);
  const seenReset = useRef(resetSeq);

  // '다른 진단 만들기' 뒤에는 폼을 비운다 (같은 입력으로 겹쳐 만들지 않게)
  useEffect(() => {
    if (resetSeq === seenReset.current) return;
    seenReset.current = resetSeq;
    setTarget("");
    setName("");
    setExcluded("");
    setAuthPick(null);
    setTouched(false);
  }, [resetSeq]);

  // 다른 화면의 '이 주소로 다시 점검' (이어 보는 진단이 없을 때만). 그 버튼은 값을 넘긴 뒤 이 화면을 여니 열릴 때 남아 있는
  // 값도 받는다 — 전에는 열릴 때의 값을 이미 본 것으로 쳐서 칸이 비었다(사용자 11/27). 받은 값은 지워 한 번만 쓴다.
  // 주소 · 이름 · 모델 · 진단 모드 · 제외 경로 · 로그인 여부를 다 채운다(사용자 11/27, 로그인 여부 12/07). 모델은 설치 목록이 아직 없거나 그 프로필이 없어졌으면
  // 목록이 온 뒤에 고르고(pendingProfile), 없으면 기본값 그대로 둔다. 시작 확인 진술은 채우지 않는다.
  // 주소가 채워지면 대상 승인 칸이 그 주소로 서버에 물어, 승인이 살아 있으면 URL 인증을 다시 하지 않는다
  const pendingProfile = useRef<string | null>(null);
  useEffect(() => {
    if (prefill && !handle) {
      setTarget(prefill.url);
      const rest = prefill.rest;
      if (rest) {
        setName(rest.display_name ?? "");
        setExcluded(excludedOneLine(rest.excluded_paths ?? ""));
        if (rest.workflow_mode) setWorkflowMode(rest.workflow_mode);
        // 로그인 없이 돌린 회차를 다시 점검하면 로그인 없이를 고른 채로, 아니면 대상 계정 유무를 따른다
        setAuthPick(rest.without_test_accounts ? "pub" : null);
        pendingProfile.current = rest.profile_id || null;
      }
      useWb.getState().nPrefillTaken(prefill.seq);
    }
    const id = pendingProfile.current;
    const picked = id ? profiles.find((p) => p.id === id) : undefined;
    if (!picked) return;
    pendingProfile.current = null;
    setKind(picked.model?.external_transfer ? "external" : "local");
    setProfileId(picked.id);
  }, [prefill, handle, profiles]);

  // 조회 중인 진단이 있으면 그 입력을 보인다 (잠금)
  const shown = handle?.input;
  const choices = kind === "external" ? externals : locals;
  const pickedId = choices.some((p) => p.id === profileId) ? profileId : (choices[0]?.id ?? "");
  const pv = shown ? shown.profile_id : pickedId;
  const profile = profiles.find((p) => p.id === pv) ?? null;
  const tv = shown ? shown.target_url : target;
  const nv = shown ? (shown.display_name ?? "") : name;
  const mv = shown?.workflow_mode ?? workflowMode;
  // 서버로 가는 제외 경로(줄마다 하나)와 칸에 보이는 한 줄(쉼표)
  const ev = shown ? (shown.excluded_paths ?? "") : excludedLines(excluded);
  const evShown = shown ? excludedOneLine(shown.excluded_paths ?? "") : excluded;
  const external = profile?.model?.external_transfer === true;
  // 대상 승인 · 시험 계정 유무를 묻는 주소: 치는 동안은 치기 전 주소, 멈추면 지금 주소
  const lookupUrl = urlTyping && !shown ? heldUrl : tv;
  const consentKey = `${lookupUrl}\u0000${pv}\u0000${resetSeq}\u0000${accountRevision}`;
  // 시작 확인은 대상 · 모델 · 진단 모드 · 제외 경로를 보고 한 진술이라, 그중 하나라도 바뀌면 다시 받는다.
  const confirmKey = `${tv}\u0000${pv}\u0000${mv}\u0000${ev}\u0000${resetSeq}`;
  if (startConfirm.key !== confirmKey) {
    setStartConfirm({ key: confirmKey, exclusions: false, backup: false });
    // 리셋 진술도 같은 판에서 다시 받는다
    setResetAgreedRef("");
  }
  // 초안이 있으면 서버가 기록한 진술을 그대로 보인다(없는 진술을 체크된 것처럼 보이지 않는다).
  const exclusionsReviewed = shown
    ? shown.exclusions_reviewed === true
    : startConfirm.key === confirmKey && startConfirm.exclusions;
  const backupConfirmed = shown
    ? shown.backup_confirmed === true
    : startConfirm.key === confirmKey && startConfirm.backup;
  // 대상에 시험 계정이 있는지는 로컬·외부 모두 조회한다. 서버는 로컬 모델이면 바로, 외부 모델이면 설치 외부 전송 동의가
  // 있을 때 시험 계정을 결속한다(동의가 없으면 외부 모델 점검 자체가 시작하지 않는다).
  const hasTestAccounts = accountPresence.key === consentKey && accountPresence.value;
  const consentValue = transferConsent.state === "ready" ? transferConsent.value : null;
  // 외부 모델 점검을 보낼 수 있는가: 동의를 읽었고, 이 설치에 동의가 필요 없거나 이미 동의했다
  const transferConsented = !!consentValue && (!consentValue.required || consentValue.consented);
  // 이 회차가 시험 계정으로 로그인(결속)하는가 — 대상에 시험 계정이 있으면(외부 모델은 설치 동의가 있어야 시작하므로 같다).
  // 회차별 동의(external_test_accounts)로 결속된 예전 회차는 저장된 서버 입력 그대로 로그인으로 본다.
  // 로그인 방식이 없으면(#914) 이번 초안은 시험 계정으로 로그인하지 못한다 — 익명으로 점검할지 사용자가 직접 고른다
  // 시작 전(초안 · 범위 확인 뒤)까지만 막는다 — 이미 시작한 점검은 서버가 익명으로 돌고 있다(workbench-live-data)
  const notStarted = !job || job.state === "ready" || job.state === "awaiting_approval";
  // 로그인 여부(사용자 12/07): 초안 전에는 고른 값, 안 골랐으면 대상 시험 계정 유무를 따른다 — 읽었고 없으면 로그인 없이,
  // 있거나 아직 모르면(주소 전 · 읽는 중 · 조회 실패) 로그인해서(서버가 시작할 때 있는 계정을 결속하는 원래 동작). 초안 뒤에는
  // 서버 입력 그대로다. '로그인 없이'면 입력 without_test_accounts 로 보내 서버가 시험 계정을 결속하지 않는다
  const presenceRead = accountPresence.key === consentKey;
  const presenceFailed = presenceRead && accountPresence.failed;
  const pickedAuth = authPick ?? (presenceRead && !presenceFailed && !hasTestAccounts ? "pub" : "in");
  const withoutAccounts = shown ? shown.without_test_accounts === true : pickedAuth === "pub";
  const authShown = withoutAccounts ? "pub" : "in";
  const loginMissing = notStarted && !withoutAccounts && hasTestAccounts && accountPresence.loginMissing;
  const anonChosen = anonChoice.key === consentKey && anonChoice.on;
  // 시작 뒤에도 예전 login_method_missing 응답은 익명 실행으로 남는다. 결속된 예전 외부 회차의 저장된 동의는 우선한다.
  const testAccountLogin =
    !withoutAccounts && (shown?.external_test_accounts === true || (hasTestAccounts && !accountPresence.loginMissing));
  // 로그인 칸 상태 줄 · 요약 로그인 줄: 고른 값과 대상의 시험 계정 유무를 읽은 그대로. 로그인해서인데 아직 묻지 않았으면
  // (주소 전 · 읽는 중) 줄을 두지 않고, 읽지 못했으면 계정이 없다고 단정하지 않는다(규칙 5)
  const loginLine = loginLineOf({
    // 예전 login_method_missing 응답(#914)의 회차도 로그인 없이 돈다
    without: withoutAccounts || (hasTestAccounts && accountPresence.loginMissing),
    withAccounts: testAccountLogin,
    read: presenceRead,
    failed: presenceFailed,
    locked: !!shown,
  });
  // 로그인해서를 골랐는데 대상에 저장된 시험 계정이 없다고 읽었으면 범위 확인을 막는다(로그인 없이 돈 회차를 로그인한 것처럼
  // 보이지 않게). 읽지 못했으면 막지 않는다 — 서버가 시작할 때 있는 계정을 결속한다
  const needsAccounts = !shown && !withoutAccounts && presenceRead && !presenceFailed && !hasTestAccounts;
  let loginSummary = "—";
  if (testAccountLogin) loginSummary = "시험 계정 로그인";
  else if (withoutAccounts || (presenceRead && !presenceFailed)) loginSummary = "로그인 없이";
  // biome-ignore lint/correctness/useExhaustiveDependencies: accountsGen 은 로그인 칸에서 계정을 저장한 뒤 다시 읽는 트리거
  useEffect(() => {
    // 로컬·외부 모두, 새 초안·결속 회차 모두 대상의 시험 계정 유무를 조회한다 (결속 회차는 정규화된 저장 주소로 다시 확인된다).
    if (!lookupUrl || urlTargetHint(lookupUrl)) return;
    const controller = new AbortController();
    let current = true;
    void readTargetAccountPresence(lookupUrl, controller.signal)
      .then((value) => {
        if (current)
          setAccountPresence({
            key: consentKey,
            value: value.hasTestAccounts,
            failed: false,
            loginMissing: value.loginMethodMissing,
          });
      })
      .catch(() => {
        if (current) setAccountPresence({ key: consentKey, value: false, failed: true, loginMissing: false });
      });
    return () => {
      current = false;
      controller.abort();
    };
  }, [lookupUrl, consentKey, accountsGen]);
  // 외부 모델을 고르면 이 설치의 외부 전송 동의를 읽는다(초안이 없을 때만 — 초안 뒤에는 서버가 검토 사유로 알린다)
  const needsConsent = external && !shown;
  // biome-ignore lint/correctness/useExhaustiveDependencies: consentSeq 는 [다시 확인]으로 같은 동의를 다시 읽는 트리거
  useEffect(() => {
    if (!needsConsent) return;
    const controller = new AbortController();
    let current = true;
    setTransferConsent({ state: "loading" });
    setConsentChecked(false);
    void readExternalTransferConsent(controller.signal)
      .then((value) => {
        if (current) setTransferConsent({ state: "ready", value });
      })
      .catch(() => {
        if (current) setTransferConsent({ state: "failed" });
      });
    return () => {
      current = false;
      controller.abort();
    };
  }, [needsConsent, consentSeq]);
  // 주소 옆 인증 칸: 승인되면 '인증됨', 등록 뒤 TXT 를 기다리면 'TXT 확인 대기', 그 밖엔 [URL 인증](누르면 바로 밑 소유 확인
  // 상자가 펼쳐진다). 서버에 대상 승인이 없으면(404 · 501) 칸을 두지 않는다. 승인 자체는 서버가 DNS TXT 로 확인한다
  const urlAuthSlot = (
    <UrlAuthSlot status={urlAuth} busy={busy} expanded={urlAuthExpanded} onOpen={() => setUrlAuthOpen((n) => n + 1)} />
  );
  // 시험 계정 두 줄(A 소유 · B 교차) 아래 한 줄: 이번 회차가 실제로 로그인하는지(등록 여부와 다름, #874 리뷰)
  // 승인 전엔 로그인 줄을 두지 않는다(상자가 '대상 승인 전'으로 알린다)
  // 로그인 방식 없음(#914 인계): 시작 전에 알리고, '이번에는 익명으로 점검'을 직접 골라야 넘어간다. 고르지 않으면 이 화면에
  // 머물러 위 상자에서 로그인 방식을 저장할 수 있다. 이 값만으로 MFA · 지원 안 함을 말하지 않는다
  const loginMissingBox: ReactNode = loginMissing ? (
    <div className={cx(s.note, s.warn)} role="note" aria-label="로그인 방식 없음">
      <Icon name="alert" />
      <div className={s["lv-grow"]}>
        <p>계정은 저장됐습니다. 이 대상의 로그인 방식이 설정되지 않아 인증 점검을 시작할 수 없습니다.</p>
        <label className={s.ckline}>
          <input
            type="checkbox"
            checked={anonChosen}
            onChange={(e) => setAnonChoice({ key: consentKey, on: e.target.checked })}
          />
          이번에는 익명으로 점검
        </label>
      </div>
    </div>
  ) : null;
  const lockedKind = external ? "external" : "local";
  const shownKind = shown ? lockedKind : kind;
  // 분석 모델 칸의 짜임(모델 · 서버 주소 / 제공자 · API 키 · 경고)은 고른 쪽을 따른다. 그쪽 설치 프로필이 없어도 모양은 보인다
  const extView = shownKind === "external";
  const input = shown
    ? null
    : draftInput(
        target,
        pv,
        name,
        profile?.workflow ? workflowMode : undefined,
        // 칸의 한 줄(쉼표)을 서버 형식(줄마다 하나)으로
        profile?.workflow ? excludedLines(excluded) : "",
        { exclusionsReviewed, backupConfirmed },
        withoutAccounts,
      );

  const hint = urlTargetHint(tv);
  // 리셋 칸은 서버가 실제로 시작을 거절할 때만(유효한 선언 + 지난 확정 단계 쓰기 + 리셋 확인 없음) 약관 동의에 둔다.
  // 상태를 못 읽으면 '필요 없음'으로 추정하지 않고 같은 자리에 알린다
  const resetShown = declarationActive && (reset.failed || !!resetState?.resetRequired);
  const resetNeeded = declarationActive && !!resetState?.resetRequired;
  const resetAgreed = !!resetState && resetAgreedRef === resetState.lastWritesRef;
  // 두 진술(+ 리셋이 필요하면 리셋 진술)이 다 있어야 초안을 만든다. 서버는 두 진술로 막지 않으므로(CLI, 평가 러너는 보내지
  // 않는다) 화면이 받는다.
  const startConfirmed = exclusionsReviewed && backupConfirmed && (!!shown || !resetNeeded || resetAgreed);
  let termsHelp = "두 확인은 점검 기록에 남습니다. 둘 다 체크해야 승인 범위 확인으로 넘어갑니다.";
  if (shown) termsHelp = "이 점검을 만들 때 기록된 확인입니다.";
  else if (resetNeeded) termsHelp = "모두 체크해야 승인 범위 확인으로 넘어갑니다.";
  // 막힌 이유: 주소 이유(why1) 다음에 모델 · 키 · 약관 동의 이유(why2). 바닥 줄 [승인 범위 확인] 옆에 함께 보인다
  const why1: string[] = [];
  const why2: string[] = [];
  if (!shown) {
    if (!target.trim()) why1.push("주소를 입력하세요");
    else if (hint) why1.push(hint);
    else if (!input && profile) why1.push("주소 형식을 확인하세요");
    if (!profiles.length) why2.push("설치된 모델 프로필이 없습니다");
    else if (!choices.length)
      why2.push(kind === "external" ? "설치된 외부 모델 프로필이 없습니다" : "설치된 로컬 모델 프로필이 없습니다");
    else if (!profile) why2.push("모델을 고르세요");
    if (external && !credentialReady) why2.push("외부 API 키를 등록하세요");
    if (external && !transferConsented)
      why2.push(
        transferConsent.state === "failed"
          ? "외부 전송 동의 상태를 확인하지 못했습니다"
          : "오른쪽 약관 동의에서 이 설치의 외부 전송에 한 번 동의하세요",
      );
    if (!startConfirmed)
      why2.push(resetNeeded ? "오른쪽 약관 동의 세 가지에 체크하세요" : "오른쪽 약관 동의 두 가지에 체크하세요");
    if (loginMissing && !anonChosen)
      why2.push("로그인 방식이 없습니다 — 로그인 방식을 저장하거나 '이번에는 익명으로 점검'을 고르세요");
    if (needsAccounts) why2.push("시험 계정을 저장하거나 '로그인 없이 점검'을 고르세요");
  }
  const why = [...why1, ...why2];
  const canSend =
    !shown &&
    !!input &&
    g.canValidate &&
    !busy &&
    (!external || credentialReady) &&
    (!external || transferConsented) &&
    startConfirmed &&
    !needsAccounts &&
    (!loginMissing || anonChosen);
  const send = async () => {
    if (!canSend || !input) return;
    // 리셋 진술은 [승인 범위 확인]을 누를 때 먼저 서버에 남긴다(사용자 12/15). 못 남기면 까닭을 약관 동의에 두고 멈춘다
    if (resetNeeded && !(await reset.confirm())) {
      setResetAgreedRef("");
      return;
    }
    await runUrlAction("validate", input);
  };
  const start = async () => {
    if (job && (await runUrlAction("start"))) goTo(job.input.workflow_mode ? "crawl" : "live");
  };

  const excludedCount = ev.split("\n").filter((l) => l.trim()).length;
  // 요약 사이트 줄: 범위 확인 뒤엔 서버가 받은 주소, 그 전엔 친 글 그대로(다듬은 주소는 끝에 / 가 붙어 치는 동안 글이 튄다)
  const site = shown?.target_url ?? tv.trim();
  const scope = job?.scope;
  // 요약 '진단 모드' 줄: 고른 진단 모드 이름(점검 설정 라디오와 같은 이름, 사용자 12/14 — 전엔 '쓰기 요청' 줄로 '승인 후 전송'
  // 처럼 다른 말이었다). 탐색 흐름이 없는 옛 설치는 고를 모드가 없어 '—'. 범위 확인 뒤엔 서버 승인 방식을 밑에 한 줄로(리뷰 #507)
  const modeName = profile?.workflow || shown?.workflow_mode ? MODE_NAME[mv] : null;
  const approvalLine = scope ? approvalRule(scope.approval_mode, scope.methods) : null;
  const to = job ? scanViewFor(job, flowStage) : null;
  const started = !!job && job.state !== "ready" && job.state !== "awaiting_approval";
  const ended = !!job && URL_ENDED_STATES.includes(job.state);
  const invalid = !shown && !!target.trim() && !input && !!profile;
  // 이어 보는 점검이 있으면 입력은 그 점검 값으로 잠긴다. 왜 잠겼고 어떻게 푸는지 한 줄로 (끝남 · 진행 중 · 범위 확인 뒤)
  let lockNote = " 범위 확인한 입력은 잠겨 있습니다. 바꾸려면 새로 입력을 누르세요.";
  if (started) lockNote = " 진행 중인 점검이라 입력이 잠겨 있습니다. 끝나거나 멈춘 뒤 새로 입력할 수 있습니다.";
  // 주소 밑 한 줄 (시안 #nHost): 이어 보는 점검이 아직 도는 중이면 그 점검으로, 아니면 주소 입력 안내
  let hostLine: ReactNode = null;
  if (shown && started && !ended) {
    hostLine = (
      <>
        <span className={s.err}>이미 점검 중인 사이트</span>{" "}
        <a className={s.busylink} href="#running">
          진행 중 점검 보기
        </a>
      </>
    );
  } else if (urlTyping) hostLine = null;
  else if (hint) hostLine = <span className={s.err}>{hint}</span>;
  else if (invalid) hostLine = <span className={s.err}>주소 형식을 확인하세요.</span>;
  else if (!shown && touched && !target.trim())
    hostLine = <span className={s.err}>점검할 사이트 주소를 입력하세요.</span>;

  // 범위 확인 뒤 단계 (승인 대기 · 승인 범위 다시 확인 · 동의 · 시작 · 점검 보기). 오른쪽 요약 패널에 들어간다
  let action: ReactNode;
  if (!job) {
    action = <p className={s.help}>{busy ? "진단 상태를 확인하는 중…" : "진단 상태를 확인하지 못했습니다."}</p>;
  } else if (job.state === "awaiting_approval") {
    action = (
      <>
        <div className={cx(s.note, s.warn)} role="note">
          <Icon name="alert" />
          <span>
            {job.reason_code
              ? `아직 시작할 수 없습니다 / ${reasonText(job.reason_code)}`
              : "설치자 승인이 필요합니다. 입력이나 확인 상자만으로 실행 권한이 생기지 않습니다."}
          </span>
        </div>
        <button
          className={cx(s.btn, s.full)}
          type="button"
          disabled={!g.canValidate}
          onClick={() => void runUrlAction("validate")}
        >
          승인 범위 다시 확인
        </button>
      </>
    );
  } else if (job.state === "ready") {
    action = (
      <>
        {scope?.approval_mode === "confirm_every_request" ? (
          <div className={cx(s.note, s.warn)} role="note">
            <Icon name="alert" />
            <span>요청마다 확인하는 프로필은 작업대에서 시작할 수 없습니다.</span>
          </div>
        ) : null}
        <label className={s.ckline}>
          <input
            type="checkbox"
            checked={confirmed}
            disabled={!g.canStart}
            onChange={(e) => setUrlConfirmed(e.target.checked)}
          />
          <span>
            {scope?.model?.external_transfer
              ? "비용 상한 안에서 위 범위로 점검을 시작합니다. 외부 모델 전송은 이 설치의 외부 전송 동의를 따릅니다."
              : "위 범위로 점검을 시작합니다."}
          </span>
        </label>
        {loginMissing && !anonChosen ? (
          <p className={s.err}>로그인 방식이 없습니다 — '이번에는 익명으로 점검'을 고르면 시작할 수 있습니다.</p>
        ) : null}
        <button
          className={cx(s.btn, s.pri, s.full)}
          type="button"
          disabled={!g.canStart || !confirmed || (loginMissing && !anonChosen)}
          onClick={() => void start()}
        >
          {busy ? "보내는 중…" : "점검 시작"}
        </button>
      </>
    );
  } else {
    action = to ? (
      <button className={cx(s.btn, s.pri, s.full)} type="button" onClick={() => goTo(to)}>
        점검 보기
        <Icon name="arrow" />
      </button>
    ) : null;
  }

  // 바닥 줄: 왼쪽에 막힌 이유, 오른쪽 끝에 [승인 범위 확인] (한 쪽으로 합침, 사용자 11/24 — 2쪽 · [다음] · [이전] 없음).
  // 패널을 접고 펴도 그대로다. 범위 확인 뒤에는 오른쪽 요약 패널이 다음 단계를 맡는다
  const bar = (
    <>
      <span className={s.why}>{why.join(" / ")}</span>
      {handle ? null : (
        <button className={cx(s.btn, s.pri)} type="submit" disabled={!canSend}>
          {busy ? "확인 중…" : "승인 범위 확인"}
        </button>
      )}
    </>
  );

  // 모델 칸 아래: 로컬은 설치가 정한 서버로만 보낸다는 안내 한 줄(사용자 12/07 Q4 — 주소 칸은 뺐다), 외부 API 는 API 키
  // (범위 확인 뒤에는 입력이 잠겨 그리지 않는다)
  let modelSide: ReactNode = null;
  if (!extView) {
    modelSide = <p className={s.help}>{LOCAL_MODEL_NOTE}</p>;
  } else if (!shown) {
    // 외부 전송 동의는 오른쪽 요약 '약관 동의'(transferConsentBox)
    modelSide = (
      <ExternalModelSettings
        key={`${pv}:${resetSeq}`}
        profile={profile ?? undefined}
        disabled={g.inputLocked}
        onReady={setCredentialReady}
      />
    );
  }

  // 이 설치의 외부 전송 동의(사용자 결정 2026-11-26: 설치 때 한 번). 오른쪽 요약 '약관 동의'에 둔다. 외부 모델을 골랐을 때만
  // 보이고, 동의는 서버 문장을 그대로 보여 주고 관리자가 한 번 남긴다(그 뒤로는 다시 묻지 않음). 범위 확인 뒤에는 두지 않는다
  const recordConsent = async (shown: string) => {
    setConsentSaving(true);
    setConsentError("");
    try {
      setTransferConsent({ state: "ready", value: await recordExternalTransferConsent(shown) });
    } catch (cause) {
      // 조회 뒤 서버 문장이 바뀌었으면(업데이트) 보인 문장에 동의를 남기지 않는다 — 새 문장을 다시 읽어 보인다
      if (cause instanceof ApiError && cause.message === "statement_changed") {
        setConsentSeq((n) => n + 1);
        setConsentError("동의 문장이 바뀌었습니다. 새 문장을 읽고 다시 동의해 주세요.");
      } else setConsentError("동의를 남기지 못했습니다. 동의 상태를 다시 확인해 주세요.");
    } finally {
      setConsentSaving(false);
    }
  };
  let transferConsentBox: ReactNode = null;
  if (extView && !shown) {
    if (transferConsent.state === "failed") {
      transferConsentBox = (
        <div role="alert" className={cx(s.note, s.warn)}>
          <Icon name="alert" />
          <span className={s["lv-grow"]}>
            외부 전송 동의 상태를 확인하지 못했습니다. 확인하기 전에는 외부 모델 점검을 시작하지 않습니다.
          </span>
          <button className={cx(s.btn, s.sm)} type="button" onClick={() => setConsentSeq((n) => n + 1)}>
            다시 확인
          </button>
        </div>
      );
    } else if (!consentValue) {
      transferConsentBox = (
        <p className={s.help} role="status">
          외부 전송 동의를 확인하는 중…
        </p>
      );
    } else if (consentValue.required && !consentValue.consented) {
      transferConsentBox = (
        <section aria-label="외부 전송 동의">
          <p className={s.help}>외부 전송 동의 — 이 설치에서 한 번만 받습니다.</p>
          <label className={s.ckline}>
            <input
              type="checkbox"
              checked={consentChecked}
              disabled={consentSaving}
              onChange={(e) => setConsentChecked(e.target.checked)}
            />
            <span>{consentValue.statement}</span>
          </label>
          <button
            className={cx(s.btn, s.sm)}
            type="button"
            disabled={!consentChecked || consentSaving}
            onClick={() => void recordConsent(consentValue.statement)}
          >
            {consentSaving ? "남기는 중…" : "동의 남기기"}
          </button>
          {consentError ? (
            <p role="alert" className={s.err}>
              {consentError}
            </p>
          ) : null}
        </section>
      );
    } else if (consentValue.required && consentValue.consented) {
      // 이미 동의한 설치는 한마디만(사용자 12/09 — 동의 출처 '설치 때 · 관리자 화면'과 시각은 뺌)
      transferConsentBox = <p className={s.help}>외부 전송 동의됨</p>;
    }
  }

  // 절대규칙 6 고지 (시안 v52): 할 일을 제목으로, 자세한 설명 · 원래 고지 문장은 (?) 메모에. 범위 확인 앞뒤 모두 보인다
  const warnRule = (
    <Rule
      warn
      t="열면 지워지는 주소는 빼 두세요"
      sub="조회 요청도 데이터를 바꿀 수 있고, 서버는 검증하지 않음"
      tip={
        <HelpTip label="설명 보기">
          <b>어떤 사이트는 주소를 열기만 해도 데이터가 지워집니다.</b>
          <br />
          예: <span className={s.mono}>/logout</span> (로그아웃) / <span className={s.mono}>/delete?id=3</span> (3번 글
          삭제)
          <br />
          <br />
          JinDo는 찾은 주소를 직접 열어 보며 점검합니다. 이런 주소가 섞여 있으면 점검하는 도중에 실제 글이 지워지거나
          계정이 로그아웃될 수 있습니다.
          <br />
          <br />
          GET / HEAD 와 query 도 상태를 바꿀 수 있고, 서버는 그 무해성을 검증하지 않습니다. 점검 전에 <b>제외 경로</b>에
          넣어 두세요. 제외 경로에는 <span className={s.mono}>/delete</span>처럼 경로만 넣으면 query 와 상관없이
          빠집니다(<span className={s.mono}>?</span> 가 든 값은 받지 않습니다).
        </HelpTip>
      }
    />
  );

  return (
    <>
      <UrlHead
        title="새 점검"
        crumb="새 점검"
        acts={
          <>
            <a className={s.btn} href="#dashboard">
              취소
            </a>
            <InspOpenButton>요약</InspOpenButton>
          </>
        }
      />
      <div className={s.vb}>
        <form
          className={cx(s.vm, s.nform)}
          id="luForm"
          noValidate
          onSubmit={(e) => {
            e.preventDefault();
            void send();
          }}
        >
          {/* 끝난 점검은 들어오자마자 떼므로(위 freshOnEntry) 잠금 안내 · [새로 입력]을 두지 않는다(사용자 11/24) */}
          {handle && !ended ? (
            <div className={s.note} role="note">
              <Icon name="info" />
              <span className={s["lv-grow"]}>
                <b className={s.mono}>{urlHost(handle.input.target_url)}</b>{" "}
                {job ? <UrlPill job={job} verified={verified} /> : null}
                {lockNote}
              </span>
              {!started ? (
                <button className={cx(s.btn, s.sm)} type="button" disabled={busy} onClick={disconnectUrl}>
                  새로 입력
                </button>
              ) : null}
            </div>
          ) : null}

          {handle && job?.state === "ready" ? (
            <div className={cx(s.note, s.warn)} role="note">
              <Icon name="alert" />
              <span className={s["lv-grow"]}>
                검증이 끝났습니다. 오른쪽 <b>점검 요약</b> 패널에서 동의한 뒤 <b>점검 시작</b>을 누르세요.
              </span>
              <InspOpenButton>점검 요약</InspOpenButton>
            </div>
          ) : null}

          <div className={s.fgrps}>
            {/* biome-ignore lint/a11y/useSemanticElements: 시안 마크업 그대로 (fieldset 테두리 · 여백 없이 묶음만) */}
            <div
              className={cx(s.fgrp, s.fgrid)}
              role="group"
              aria-label={profile?.workflow ? "대상 / 분석 모델 / 로그인 / 점검 설정" : "대상 / 분석 모델 / 로그인"}
            >
              {/* 두 세로 단(사용자 11/24 한눈에): 왼쪽 대상 → 분석 모델, 오른쪽 로그인 → 점검 설정. 좁으면 한 줄로 이어진다 */}
              <div className={s.fcol}>
                <div className={s.fsec}>
                  <div className={s["fsec-h"]}>
                    <h2>대상</h2>
                  </div>
                  <div className={s["fsec-b"]}>
                    {/* 점검 이름(선택): 사이트 주소보다 위(사용자 11/25). 점검 목록 · 오른쪽 패널에 이 이름으로 보인다(사용자 11/18). 서버는 160바이트 · 제어 문자 없는
                      글만 받는다 — 한글 기준 50자로 막고 제어 문자는 지운다 */}
                    <div className={s.field}>
                      <label className={s.lbl} htmlFor="luName">
                        점검 이름 (선택)
                      </label>
                      <input
                        className={cx(s.inp, s["w-url"])}
                        id="luName"
                        type="text"
                        value={nv}
                        disabled={g.inputLocked}
                        autoComplete="off"
                        maxLength={50}
                        placeholder="예: 쇼핑몰 주문 API 점검"
                        onChange={(e) => setName(withoutControlChars(e.target.value))}
                      />
                    </div>
                    <div className={s.field}>
                      {/* 칸 이름은 '사이트 주소'('점검할' 은 뺐다, 사용자 12/14) */}
                      <label className={cx(s.lbl, s.must)} htmlFor="luUrl">
                        사이트 주소
                      </label>
                      <div className={s.urlrow}>
                        <input
                          className={cx(s.inp, s.mono, s["w-url"])}
                          id="luUrl"
                          aria-required="true"
                          type="url"
                          value={tv}
                          disabled={g.inputLocked}
                          autoComplete="off"
                          spellCheck={false}
                          maxLength={2048}
                          placeholder="https://"
                          aria-describedby="luHost"
                          aria-invalid={invalid ? "true" : "false"}
                          onChange={(e) => {
                            if (!urlTyping) setHeldUrl(tv);
                            setTarget(e.target.value);
                            setTouched(true);
                            setUrlTyping(true);
                          }}
                          onBlur={() => setUrlTyping(false)}
                        />
                        {urlAuthSlot}
                      </div>
                      <div className={s.hostline} id="luHost" aria-live="polite">
                        {hostLine}
                      </div>
                    </div>
                    <TargetApprovalPanel
                      requestLimit={profile?.workflow_request_limit}
                      allowStateChanges={profile?.workflow?.allow_reversible_writes}
                      url={lookupUrl}
                      disabled={busy}
                      onTarget={onProductTarget}
                      openSignal={urlAuthOpen}
                      onStatus={setUrlAuth}
                      onOpenChange={setUrlAuthExpanded}
                      consentHost={urlAuthConsentHost}
                      onChanged={() => {
                        setAccountRevision((value) => value + 1);
                        if (handle && !job?.preparation_started) void runUrlAction("validate");
                      }}
                    />
                    {/* 대상 리셋 확인 상자는 여기서 뺐다 — 오른쪽 약관 동의의 한 칸(사용자 12/15) */}
                    {/* 멈춘 작업 해제(C04): 결과 불명 작업이 설치 전체의 새 점검 시작을 막을 때만 보인다 */}
                    <StuckReleaseBox />
                    {/* '기존 점검 다시 열기'(진행 · 끝난 점검 목록 링크)는 두지 않는다(사용자 11/18) — 대시보드의 진행 중 · 보존된 끝난 점검 목록('전체 보기')으로 간다 */}
                  </div>
                </div>

                {/* 분석 모델: 대상 바로 밑(사용자 11/24, 원래 2쪽 맨 위) — 로컬 실행 · 외부 API 와 모델 · 제공자 */}
                <div className={s.fsec}>
                  <div className={s["fsec-h"]}>
                    <h2>분석 모델</h2>
                  </div>
                  <div className={s["fsec-b"]}>
                    {/* 시안처럼 늘 보이고 늘 고를 수 있다. 설치된 프로필이 없는 쪽은 모양만 보이고 범위 확인을 보낼 수 없다 */}
                    <div className={s.seg} role="radiogroup" aria-label="LLM 실행 위치">
                      {(
                        [
                          ["local", "로컬 실행"],
                          ["external", "외부 API"],
                        ] as const
                      ).map(([k, label]) => (
                        <label key={k}>
                          <input
                            type="radio"
                            name="nLlm"
                            value={k}
                            checked={shownKind === k}
                            disabled={g.inputLocked}
                            onChange={() => {
                              setKind(k);
                              setCredentialReady(false);
                            }}
                          />
                          <span>{label}</span>
                        </label>
                      ))}
                    </div>
                    {/* 시안 #nLocal: 모델 · LLM 서버 주소. 서버 주소는 설치가 정해 칸 대신 안내 한 줄(사용자 12/07).
                      연결 상태(#nLocalState)는 서버가 알려 주지 않아 그리지 않는다.
                      시안 #nApi(외부 API): 제공자 · API 키 · 외부 전송 경고. 제공자는 설치된 외부 프로필 중에서 고른다.
                      반반 두 칸이면 다른 칸과 폭이 달라 위아래로 쌓는다(사용자 11/24 '네모 크기 통일') */}
                    <div className={s.field}>
                      <label className={cx(s.lbl, s.must)} htmlFor="luProfile">
                        {extView ? "제공자" : "모델"}
                      </label>
                      <select
                        className={s.inp}
                        id="luProfile"
                        aria-required="true"
                        value={pv}
                        disabled={g.inputLocked || !choices.length}
                        onChange={(e) => setProfileId(e.target.value)}
                      >
                        {(shown ? profiles.filter((p) => p.id === pv) : choices).map((p) => (
                          <option key={p.id} value={p.id}>
                            {profileChoiceLabel(p)}
                          </option>
                        ))}
                        {!shown && !choices.length ? (
                          <option value="">{extView ? "설치된 외부 모델 없음" : "설치된 모델 없음"}</option>
                        ) : null}
                      </select>
                    </div>
                    {modelSide}
                    {/* 외부 제공자 전송 안내 상자는 뺐다(사용자 11/24, 팀 공유). 외부 전송은 오른쪽 요약 안전 장치 줄과 시작
                      동의 문장이 알린다 */}
                  </div>
                </div>
              </div>
              <div className={s.fcol}>
                {/* 로그인 (시안 #nAuth): 로그인해서 / 로그인 없이 점검을 고른다(사용자 12/07 — 서버 입력 without_test_accounts 로
                  실제로 보낸다). 로그인 방법(쿠키 붙여넣기)은 서버가 받지 않아 뺐다. 상태 줄과, 로그인해서일 때 시험 계정 상자
                  (아이디 · 비밀번호 3줄, 실제 저장)를 둔다 */}
                <div className={s.fsec}>
                  <div className={cx(s["fsec-h"], s["fsec-ht"])}>
                    <h2>로그인</h2>
                    {/* #914: 대상 시험 계정의 로그인 방식이 없으면 알리고 '이번에는 익명으로 점검'을 고르게 한다 */}
                    {approvedTargetId ? loginMissingBox : null}
                  </div>
                  <div className={s["fsec-b"]}>
                    <div className={s.seg} role="radiogroup" aria-label="로그인 여부">
                      <label>
                        <input
                          type="radio"
                          name="nAuth"
                          value="in"
                          checked={authShown === "in"}
                          disabled={g.inputLocked}
                          onChange={() => setAuthPick("in")}
                        />
                        <span>로그인해서 점검</span>
                      </label>
                      <label>
                        <input
                          type="radio"
                          name="nAuth"
                          value="pub"
                          checked={authShown === "pub"}
                          disabled={g.inputLocked}
                          onChange={() => setAuthPick("pub")}
                        />
                        <span>로그인 없이 점검</span>
                      </label>
                    </div>
                    {loginLine ? (
                      <p className={s.help} role="status" aria-label="로그인 상태">
                        {loginLine}
                      </p>
                    ) : null}
                    {/* 아이디 · 비밀번호: 시험 계정 화면과 같은 상자로 실제 저장(칸이 곧 역할 — A · B 일반 회원, C 관리자).
                      로그인해서일 때만 보인다. 저장하면 대상의 시험 계정 유무를 다시 읽어 상태 줄과 요약이 바로 바뀐다 */}
                    <div hidden={authShown !== "in"}>
                      <QuickTestAccount
                        target={accountTarget}
                        owner={confirmationPlan?.ownerAccount}
                        cross={confirmationPlan?.crossAccount}
                        revision={entryGen}
                        onAdded={() => setAccountsGen((n) => n + 1)}
                        compact
                        action={
                          // 시험 계정 화면(로그인 방식 등록 / 자격 지우기 / 다른 계정)은 로그인 방식 없음 경고에서만 열렸다(사용자 12/14
                          // '버튼 없는 화면 다 버튼'). 승인된 대상이면 그 대상을 미리 고른 채 연다. [저장] 옆 같은 줄, 같은 높이(사용자 12/14)
                          <button
                            className={s.btn}
                            type="button"
                            onClick={() => {
                              if (approvedTargetId) focusTargetOn(approvedTargetId);
                              goTo("classify");
                            }}
                          >
                            계정 관리
                            <Icon name="arrow" />
                          </button>
                        }
                      />
                    </div>
                  </div>
                </div>
                {/* 점검 설정: 진단 모드 · 제외 경로(사용자 11/24, 원래 2쪽). 탐색 흐름이 있는 설치만 받으므로 그때만 그린다(사용자
                  12/07 — 새 설치는 탐색 흐름 필수). 점검 목표 칸은 서버로 가지 않아 뺐다(사용자 12/07). 시작 확인 두 칸은 오른쪽
                  요약 '약관 동의' */}
                {profile?.workflow ? (
                  <div className={s.fsec}>
                    <div className={s["fsec-h"]}>
                      <h2>점검 설정</h2>
                    </div>
                    <div className={s["fsec-b"]}>
                      <div className={s.field}>
                        <span className={s.lbl} id="nModeL">
                          진단 모드
                        </span>
                        <div className={s.opts} role="radiogroup" aria-labelledby="nModeL">
                          {MODES.map(([id, label]) => (
                            <label className={s.opt} key={id}>
                              <input
                                type="radio"
                                name="nMode"
                                value={id}
                                checked={mv === id}
                                disabled={g.inputLocked}
                                onChange={() => setWorkflowMode(id)}
                              />
                              <b>{label}</b>
                            </label>
                          ))}
                        </div>
                      </div>
                      <div className={s.field}>
                        <label className={s.lbl} htmlFor="nExcl">
                          제외 경로 / 선택
                        </label>
                        <input
                          id="nExcl"
                          className={cx(s.inp, s.mono, s["w-url"])}
                          type="text"
                          value={evShown}
                          disabled={g.inputLocked}
                          maxLength={2048}
                          autoComplete="off"
                          spellCheck={false}
                          onChange={(e) => setExcluded(e.target.value)}
                          placeholder={excludedOneLine(EXCLUDE_EXAMPLE)}
                        />
                      </div>
                    </div>
                  </div>
                ) : null}
              </div>
            </div>
          </div>

          {/* 바닥 줄: 모든 화면 폭 · 패널 상태에서 늘 바닥 */}
          <div className={s.formbar}>{bar}</div>
        </form>

        <aside className={s.vi} aria-label="점검 요약">
          <div className={s["vi-head"]}>
            <div>
              <div className={s.eyebrow}>시작 전 확인</div>
              <h2>점검 요약</h2>
            </div>
            <CloseInspButton label="요약" />
          </div>
          <div className={s.isec} style={{ borderTop: 0, marginTop: 10, paddingTop: 0 }}>
            <dl className={s.sumkv}>
              {/* 로그인 줄은 고른 로그인 여부와 대상 시험 계정 유무를 읽은 그대로(모르면 '—'). 시안의 점검 범위 줄은 서버 진단 입력에 칸이 없어 값 대신
                '—' 와 연결 전 딱지. 점검 목표 줄은 뺐다(사용자 12/07) */}
              <dt>사이트</dt>
              {/* 친 주소 그대로(https:// 까지). 호스트만 보이면 'https://'까지 칠 땐 그 글이 보이다가 한 글자 더 치면 앞이
                  사라져 보였다(사용자 12/14) */}
              <dd className={s.mono}>{site || "—"}</dd>
              <dt>로그인</dt>
              <dd>{loginSummary}</dd>
              <dt>분석 모델</dt>
              <dd>{profile ? `${profile.model_label} (${external ? "외부 API" : "로컬"})` : "—"}</dd>
              <dt>점검 범위</dt>
              <dd>
                — <Unwired why={NO_INPUT} />
              </dd>
              <dt>진단 모드</dt>
              <dd>
                {modeName ?? "—"}
                {approvalLine ? <div className={s.help}>{approvalLine}</div> : null}
              </dd>
            </dl>
          </div>
          <div className={s.isec}>
            {/* 범위 확인 뒤 서버가 결속한 상한과 승인 만료는 시작 결정을 위해 이 화면에 보인다(이경준 #709 P2). */}
            {/* 전송 통제 정책은 결과가 아니라 범위라 여기서 연다(작업대 실데이터 계약 §7-(1)) */}
            <div className={s.sh}>
              <h3>안전 장치</h3>
              <div className={s["sh-acts"]}>
                {/* 정책 선언 화면은 들어가는 버튼이 없어 주소(#declaration)로만 열렸다(사용자 12/14). 확정 단계가 시작 때 읽는
                    선언이라 시작 전 이 자리에서 연다 — 그 화면의 돌아가기도 새 점검이다 */}
                <button className={cx(s.btn, s.sm)} type="button" onClick={() => goTo("declaration")}>
                  정책 선언
                </button>
                <button className={cx(s.btn, s.sm)} type="button" onClick={() => goTo("controlpolicy")}>
                  정책 전체 보기
                </button>
              </div>
            </div>
            {scope ? (
              <ul className={s.policy} id="luPolicy">
                <Rule
                  t="승인된 사이트 및 경로에만 요청"
                  sub={`${scope.origin} / ${scope.path_prefixes.join(", ")} / ${scope.methods.join("/")}`}
                />
                {scope.origin.startsWith("http://") ? (
                  <Rule
                    warn
                    t="암호화하지 않는 주소 (http)"
                    sub="요청/응답(로그인 세션 포함)이 네트워크에서 그대로 보일 수 있고, 서버 신원(TLS)을 확인하지 않습니다"
                  />
                ) : null}
                {excludedCount ? <Rule t="제외한 경로는 요청 안 함" sub={`직접 넣은 ${excludedCount}개`} /> : null}
                {/* 상한 · 비용 · 승인 만료를 한 줄로(이경준 #709 P2 예시 모양, 사용자 11/19). 모델 요청 · 토큰 · 본문 상한은 줄에서 뺐다 */}
                <Rule
                  t="상한"
                  sub={[
                    `요청 ${scope.budget.requests}회`,
                    fmtDur(scope.budget.duration_seconds),
                    scope.model
                      ? `비용 $${(scope.budget.cost_usd_micros / 1_000_000).toLocaleString("en-US", { maximumFractionDigits: 6 })}`
                      : null,
                    `승인 만료 ${shortTimeOf(scope.expires_at, now) || scope.expires_at}`,
                  ]
                    .filter(Boolean)
                    .join(" / ")}
                />
                {scope.model ? <Rule t="외부 모델로 대상 응답 전송" sub={scope.model.provider} /> : null}
                {/* E③ 확정 단계 안내: 이 대상의 현재 정책 선언이 확정 단계를 켤 모양일 때. 서버가 실행 때 최종으로 정하므로
                    조건은 (?) 메모에 둔다. 선언을 못 읽으면 '없음'으로 추정하지 않고 모른다고 보인다(규칙 5) */}
                {confirmationPlan ? (
                  <Rule
                    warn
                    t="확정 단계: 대상에 시험 객체를 만듭니다"
                    sub={`소유자 전용 종류 ${confirmationPlan.types}개 / 계정 ${confirmationPlan.ownerAccount}가 만들고 ${confirmationPlan.crossAccount}가 읽어 봄`}
                    tip={
                      <HelpTip label="확정 단계 설명 보기">
                        확정 단계는 점검 시작 때 정책 선언을 고정해 읽고, 모델 단계가 끝난 뒤 프로그램이 소유자 전용
                        종류마다 시험 객체를 만들어 두 시험 계정으로 읽어 봅니다. 두 계정이 인증되고 대상 등록에 되돌릴
                        수 있는 쓰기 동의가 있을 때만 돌고, 아니면 확정 단계는 꺼진 채 점검합니다. 끝나면 대상을
                        리셋하고 확인해야 다음 확정 점검이 시작됩니다.
                      </HelpTip>
                    }
                  />
                ) : null}
                {!confirmationPlan && planUnknown ? (
                  <Rule
                    warn
                    t="확정 단계 여부를 확인하지 못했습니다"
                    sub="정책 선언을 읽지 못함 / 정책 선언 화면에서 확인"
                  />
                ) : null}
                {/* 서버가 실제로 시작을 거절할 때만(유효한 선언 + 지난 확정 단계 쓰기 + 리셋 확인 없음,
                    reset_confirmation_missing). 처음 점검하는 대상은 쓰기 기록이 없어 리셋 확인 없이 시작한다 */}
                {declarationActive && resetState?.resetRequired ? (
                  <Rule warn t="대상 리셋 확인 전" sub="약관 동의에서 리셋을 확인해야 이 점검이 시작됩니다" />
                ) : null}
                {/* 외부 CDN 사전고지 (external-llm-notice-ko.md §2): 브라우저 탐색이 대상 페이지를 그리며 외부 호스트의
                    자원을 받으면 그 호스트 로그에 흔적이 남는다. 완전 로컬 모드는 막는다(절대규칙 8). 브라우저 탐색 미착륙 = 사전 고지.
                    ※ comm_mode(external_allowed/full_local) 별도 신호가 없어 외부 모델(scope.model)을 proxy 로 쓴다.
                    TODO(이경준): comm_mode 신호가 들어오면 조건을 그걸로 바꾼다(모델 외부전송 ≠ 브라우저 CDN 전송 — 이동찬 리뷰). */}
                {scope.model && profile?.workflow ? (
                  <Rule
                    t="브라우저 탐색은 외부 자원(CDN 등)을 외부 호스트에서 받습니다"
                    tip={
                      <HelpTip label="설명 보기">
                        <b>
                          대상 페이지는 스크립트 / 스타일 / 폰트 / 이미지를 외부 호스트(CDN 등)에서 불러올 수 있습니다.
                        </b>
                        <br />
                        <br />
                        브라우저 탐색이 대상 페이지를 그릴 때 그 자원을 받으면, 그 외부 호스트 쪽 로그에 접속 IP / 시간
                        / 요청 주소 / 출처(Referer)가 남습니다. 대상 서버에 남는 기록과는 별개입니다.
                        <br />
                        <br />
                        완전 로컬 모드에서는 이 외부 전송을 막습니다(절대규칙 8). 지금은 사전 고지이고, 브라우저 탐색이
                        연결된 뒤부터 적용됩니다.
                      </HelpTip>
                    }
                  />
                ) : null}
                {warnRule}
              </ul>
            ) : (
              // 범위 확인 전 (시안 #pTarget · #pSendT · #pExcl): 범위 · 상한 수치는 확인 뒤에 나온다. 사이트 · 쓰기 요청은 위
              // 요약 줄이 말한다
              <ul className={s.policy} id="luPolicy">
                {external && profile?.model ? (
                  <Rule t="외부 모델로 대상 응답 전송" sub={profile.model.provider} />
                ) : null}
                {profile?.workflow && excludedCount ? (
                  <Rule t="제외한 경로는 요청 안 함" sub={`직접 넣은 ${excludedCount}개`} />
                ) : null}
                {warnRule}
              </ul>
            )}
          </div>
          <div className={s.isec}>
            {/* 약관 동의(사용자 11/24): 범위 확인 전 시작 확인 두 칸 · 외부 전송 동의, 범위 확인 뒤 같은 자리 밑에 시작 동의 */}
            <div className={s.sh}>
              <h3 id="nConfirmL" className={s.must}>
                약관 동의
              </h3>
            </div>
            <fieldset className={s.confirmset} aria-labelledby="nConfirmL">
              {/* [URL 인증] 동의 체크 줄 자리(등록 칸이 펼쳐졌을 때만 채워진다) */}
              <div ref={setUrlAuthConsentHost} className={s["consent-slot"]} />
              <label className={s.ckline}>
                <input
                  type="checkbox"
                  checked={exclusionsReviewed}
                  disabled={g.inputLocked || busy}
                  onChange={(e) =>
                    setStartConfirm({ key: confirmKey, exclusions: e.target.checked, backup: backupConfirmed })
                  }
                />
                <span>{EXCLUSIONS_REVIEWED_STATEMENT}</span>
              </label>
              <label className={s.ckline}>
                <input
                  type="checkbox"
                  checked={backupConfirmed}
                  disabled={g.inputLocked || busy}
                  onChange={(e) =>
                    setStartConfirm({
                      key: confirmKey,
                      exclusions: exclusionsReviewed,
                      backup: e.target.checked,
                    })
                  }
                />
                <span>{BACKUP_CONFIRMED_STATEMENT}</span>
              </label>
              {/* 대상 리셋 확인(사용자 12/15 '약관 동의에 넣자'). 범위 확인 전엔 [승인 범위 확인] 때 같이 남기고, 범위 확인 뒤엔
                  [승인 범위 확인]이 없으니 체크하면 바로 남긴다 */}
              {resetShown ? (
                <ResetConsentLine
                  gate={reset}
                  agreedRef={resetAgreedRef}
                  disabled={busy}
                  onAgree={(ref) => {
                    setResetAgreedRef(ref);
                    if (ref && shown)
                      void reset.confirm().then((ok) => {
                        if (!ok) setResetAgreedRef("");
                      });
                  }}
                />
              ) : null}
            </fieldset>
            <p className={s.help}>{termsHelp}</p>
            {transferConsentBox}
            <ApprovedWriteNotice scope={scope} />
            <UrlNotices />
          </div>
          {/* 범위 확인 뒤 다음 단계(시작 동의 · [점검 시작] · 승인 대기 · 점검 보기)는 패널 바닥에 붙인다 — 위 요약 · 안전 장치가
              길어져도 패널을 끝까지 내리지 않고 바로 동의 · 시작한다(사용자 11/25) */}
          {handle && action ? <div className={s.vistick}>{action}</div> : null}
        </aside>
        <PaneToggle />
      </div>
    </>
  );
}
