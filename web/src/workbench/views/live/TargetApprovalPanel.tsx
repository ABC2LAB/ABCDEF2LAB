"use client";

import { type Ref, useCallback, useEffect, useRef, useState } from "react";

import { createPortal } from "react-dom";

import { ApiError, apiFetch } from "@/lib/diagnosis/api";

import { cx } from "../../lib/cx";
import { Icon } from "../../ui/icons";
import { HelpTip } from "../../ui/parts";
import s from "../../workbench.module.css";

type Target = {
  id: string;
  origin: string;
  state: "pending" | "approved" | "revoked";
  path_prefixes?: string[] | null;
  methods?: string[] | null;
  requests: number;
  challenge_name?: string;
  challenge_value?: string;
  addresses?: string[];
  port: number;
  tls_spki_sha256?: string;
  expires_at?: string;
};
type Reply = { targets?: Target[]; target?: Target; reason?: string };
/**
 * 새 점검 '사이트 주소' 이름 옆 인증 딱지가 쓰는 이 주소의 대상 승인 상태.
 * invalid: 쓸 수 있는 http(s) 주소가 아님 · loading: 서버에 묻는 중 · uncertain: 확인 실패(다시 조회 필요) ·
 * unsupported: 서버에 대상 승인 API 가 없음 · none: 등록 안 됨 · 그 밖은 서버 대상 상태 그대로
 */
export type TargetStatus = "invalid" | "loading" | "uncertain" | "unsupported" | "none" | Target["state"];
/**
 * 대상 승인 유효 시간(승인 시각부터, 시간). 등록 칸에서 고르지 않고(사용자 11/24) 대상 승인 계약(product-target-approval-proposal.md)의
 * UI 기본값 4시간으로 보낸다. 서버 상한 `diagnosisprep.MaxTargetApprovalHours`(720) 안. 승인 범위(어디로 · 무엇을)는 바꾸지 않는다.
 */
export const TARGET_APPROVAL_HOURS = 4;
/**
 * 점검 근거(서버 readonly_basis): 계약상 운영자 진술이고 서버는 길이(20자 이상)만 본다. 글 칸 대신(사용자 11/24) 운영자가 이 문장에
 * 체크해야만 진술로 보낸다 — 체크 없이 프로그램이 대신 채우지 않는다.
 */
// OFFen 처럼 권한 확인 한 문장(사용자 12/15). 새 점검 약관 동의 맨 위 한 줄이고, 미인증 대상이면 [URL 인증] 때 이 문장을
// 점검 근거로 보낸다. 체크 줄 글엔 괄호 덧말을 두지 않는다(사용자 12/14). 서버는 바이트 길이 20 이상만 본다
export const TARGET_READONLY_STATEMENT = "이 대상에 모의 점검을 수행할 권한이 있음을 확인합니다";
/** 쓰기 승인 동의 한 줄(대상 등록 때 POST · PUT · PATCH 까지 열 때). 실제 집행 설명은 (?) 메모에 둔다 */
// 아주 짧게(사용자 12/15). AI 자동 승인이 묻지 않는다는 말은 한 줄에 남긴다(#1314 민준 리뷰 P2)
export const TARGET_WRITE_STATEMENT = "시험 환경입니다 / AI 자동 승인은 묻지 않음";
/** [URL 인증]이 꺼진 까닭(마우스를 올리면, 사용자 12/15 되살림) */
const URL_AUTH_WAIT: Partial<Record<TargetStatus, string>> = {
  invalid: "점검할 사이트 주소를 먼저 넣으세요",
  loading: "이 주소의 승인 상태를 확인하는 중입니다",
};
// 대상 승인 조회(resolve)가 실패했을 때 글('대상 목록을 다시 조회해 주세요'는 뺐다, 사용자 12/14)
const LOOKUP_FAILED = "대상 승인을 확인하지 못했습니다.";
const reasons: Record<string, string> = {
  dns_ownership_required: "IP 주소 직접 등록은 지원하지 않습니다. DNS 소유 확인이 가능한 호스트를 사용하세요.",
  target_approval_expired: "TLS 확인 중 승인 시간이 지났습니다. 현재 승인 상태를 다시 조회하세요.",
  ownership_not_verified: "DNS TXT 소유 증명이 아직 확인되지 않았습니다. 레코드를 등록한 후 다시 확인하세요.",
  ownership_challenge_expired: "소유 확인 시간이 지났습니다. 새 등록을 준비하세요.",
  target_address_denied: "사설/메타데이터/보호 주소는 승인할 수 없습니다. 설치된 보안 정책을 확인하세요.",
  target_port_denied: "설치 정책이 허용하지 않는 포트입니다.",
  target_tls_unverified: "대상의 TLS 인증서를 확인하지 못했습니다.",
  target_unreachable: "대상 주소에 연결하지 못했습니다. 주소/포트와 대상이 켜져 있는지 확인하세요.",
  readonly_scope_required: "GET/HEAD 경로와 비변경 승인 근거를 구체적으로 등록하세요.",
  invalid_path_scope: "허용 경로 형식을 확인하세요. query/fragment/인코딩은 허용하지 않습니다.",
};
// http 대상(C22) 노란 고지 상자는 주소 밑 인증 줄과 승인된 줄 밑에서 뺐다(사용자 12/14). 평문이라는 사실은 범위 확인 뒤
// 오른쪽 안전 장치 '암호화하지 않는 주소 (http)' 줄에 남는다

/** 대상 승인이 쓰는 주소의 origin(쓸 수 없는 주소면 빈 글). 새 점검 권한 확인 줄도 이 대상 기준으로 다시 받는다 */
export function originOf(raw: string): string {
  try {
    const u = new URL(raw);
    return (u.protocol === "https:" || u.protocol === "http:") && !u.username && !u.password ? u.origin : "";
  } catch {
    return "";
  }
}
/** 등록할 승인 경로: 입력한 주소의 경로(없으면 /) */
function pathOf(raw: string): string {
  try {
    return new URL(raw).pathname || "/";
  } catch {
    return "/";
  }
}
function targetReply(value: Reply, origin: string): Target {
  const t = value.target;
  if (
    !t ||
    !/^target-[a-f0-9]{32}$/.test(t.id) ||
    originOf(t.origin) !== t.origin ||
    t.origin !== origin ||
    !["pending", "approved", "revoked"].includes(t.state)
  )
    throw new Error("invalid_target_response");
  // https 대상은 TLS 공개키 고정값이 있어야 하고, http 대상(C22)은 TLS가 없어 고정값이 비어 있어야 한다.
  const pinValid = t.origin.startsWith("http://")
    ? (t.tls_spki_sha256 ?? "") === ""
    : /^[a-f0-9]{64}$/.test(t.tls_spki_sha256 ?? "");
  if (t.state === "approved" && (!t.addresses?.length || !pinValid || !t.path_prefixes?.length || !t.expires_at))
    throw new Error("invalid_approval_response");
  return t;
}

/** '사이트 주소' 옆 인증 딱지에 알릴 상태. 서버 답을 받기 전에는 '등록 안 됨'으로 말하지 않는다 */
function targetStatus(
  origin: string,
  unsupported: boolean,
  uncertain: boolean,
  resolved: boolean,
  state: Target["state"] | undefined,
): TargetStatus {
  if (!origin) return "invalid";
  if (unsupported) return "unsupported";
  if (uncertain) return "uncertain";
  if (!resolved) return "loading";
  return state ?? "none";
}

/**
 * 권한 확인 한 줄(TARGET_READONLY_STATEMENT, OFFen 처럼 한 문장, 사용자 12/15). 새 점검은 약관 동의 맨 위에 직접 그리고
 * 대상 승인 칸에 체크 여부(attested)만 넘긴다. 조회 승인 범위 설명 (?) 메모는 이 줄로 대상을 등록할 수 있을 때(explain)만 둔다
 */
export function TargetAttestLine({
  checked,
  disabled,
  onChange,
  requestLimit,
  explain = true,
  inputRef,
}: {
  checked: boolean;
  disabled: boolean;
  onChange: (checked: boolean) => void;
  requestLimit?: number;
  explain?: boolean;
  inputRef?: Ref<HTMLInputElement>;
}) {
  return (
    // 원래 고지 문장은 (?) 메모에(글 칸, 경로 칸은 뺐다, 사용자 11/24)
    <label className={cx(s.ckline, s.tipline)} id="targetHarmlessNote">
      <input
        ref={inputRef}
        id="targetAttest"
        type="checkbox"
        checked={checked}
        disabled={disabled}
        onChange={(e) => onChange(e.target.checked)}
      />
      <span>
        {TARGET_READONLY_STATEMENT}
        {explain ? (
          <>
            {" "}
            <HelpTip label="읽기 승인 설명 보기">
              주소 칸의 경로 아래 전체와 모든 query 를 조회 승인합니다. 서버는 query 의 무해성을 검증하지 않으니, 조회로
              상태가 바뀔 수 있는 경로가 있으면 주소를 그보다 좁게 넣으세요. 승인할 때 후보 IP별 연결(https 대상은 TLS
              확인)을 최대 32회 합니다.
              <br />
              <br />이 확인은 운영자 진술입니다 / 서버는 GET/HEAD 의 무해성을 검증하지 않습니다 / 등록 후 DNS TXT 소유를
              확인합니다 / 승인은 {TARGET_APPROVAL_HOURS}시간 동안 유효합니다
              {requestLimit ? ` / 회차당 요청 상한 ${requestLimit}` : ""} / 상태 변경 범위는 별도 동의한 설치에서만
              등록할 수 있습니다
            </HelpTip>
          </>
        ) : null}
      </span>
    </label>
  );
}

// 대상 승인은 진단 초안과 독립적이다. 서버가 DNS 소유를 검증하며 URL·체크박스만으로 실행 권위가 생기지 않는다.
export function TargetApprovalPanel({
  url,
  disabled,
  onChanged,
  requestLimit,
  allowStateChanges = false,
  onTarget,
  inline = false,
  onStatus,
  consentHost,
  actionHost,
  attested,
}: {
  url: string;
  disabled: boolean;
  onChanged?: () => void;
  // 이 주소의 서버 확인 대상(id · 상태). 없거나 모르면 null. 시작 화면이 확정 단계 안내 · 리셋 확인을 붙일 때 쓴다(E③)
  onTarget?: (target: { id: string; state: Target["state"] } | null) => void;
  // 설치의 회차당 요청 상한(서버 프로필 workflow_request_limit, 모드와 상관없음). 없으면 등록하지 않는다.
  requestLimit?: number;
  allowStateChanges?: boolean;
  /**
   * 주소 밑 인증 줄 모드(새 점검). 상자 머리 딱지와 접힌 상자([대상 등록하기]) 없이, 서버 답을 받으면 상자 없이 바로
   * '아직 인증되지 않은 대상입니다'를 두고, 누르면 바로 등록하는 [URL 인증]을 둔다(사용자 12/15). 상태 딱지는 부모가
   * '사이트 주소' 이름 옆에 onStatus 로 그린다.
   */
  inline?: boolean;
  onStatus?: (status: TargetStatus) => void;
  /**
   * 쓰기 동의 체크 줄을 그릴 곳(새 점검 오른쪽 '약관 동의', 사용자 12/15). 없으면(undefined) 상자 안에 그리고,
   * null 이면 자리가 아직 없어 그리지 않는다.
   */
  consentHost?: HTMLElement | null;
  /**
   * 주소 밑 인증 줄 모드의 [URL 인증]을 그릴 곳(새 점검 '사이트 주소' 줄 오른쪽 끝, 사용자 12/15). 주면 승인 / TXT 대기 말고는
   * 늘 그 자리에 두고(주소 전 / 묻는 중엔 꺼 둔 채 까닭을 마우스 글로), 없으면(undefined) 인증 줄 안에 두고, null 이면 자리가
   * 아직 없어 그리지 않는다.
   */
  actionHost?: HTMLElement | null;
  /**
   * 권한 확인 줄(TargetAttestLine)을 부모가 그릴 때 그 체크 여부(새 점검 약관 동의 맨 위, 사용자 12/15). 주면 이 칸은 그 줄을
   * 그리지 않고 이 값으로 등록하며, 없으면(undefined) 칸 안에 그 줄을 그린다.
   */
  attested?: boolean;
}) {
  const generation = useRef(0);
  const mutationLock = useRef(false);
  const [details, setDetails] = useState<Target | null>(null);
  // 점검 근거 진술 체크(TARGET_READONLY_STATEMENT). 부모가 그 줄을 그리면(attested) 부모 값을 쓴다
  const [ownAttested, setOwnAttested] = useState(false);
  const attestOk = attested ?? ownAttested;
  const [reversible, setReversible] = useState(false);
  const [busy, setBusy] = useState(false);
  const [unsupported, setUnsupported] = useState(false);
  const [uncertain, setUncertain] = useState(false);
  const [message, setMessage] = useState("");
  // 등록 칸은 [대상 등록하기]를 눌러야 펼친다 (시안 v91 소유 확인 상자 모양 그대로, 평소엔 한 줄 + 버튼)
  const [open, setOpen] = useState(false);
  // 이 주소로 서버에 한 번이라도 물어 답을 받았는지(받기 전엔 '등록 안 됨'으로 보이지 않게)
  const [resolved, setResolved] = useState(false);
  const firstField = useRef<HTMLInputElement>(null);
  const origin = originOf(url);
  const approvePath = pathOf(url);
  const selected = details?.origin === origin ? details : null;
  const selectedId = selected?.id ?? null;
  const selectedState = selected?.state ?? null;
  useEffect(() => {
    onTarget?.(selectedId && selectedState ? { id: selectedId, state: selectedState } : null);
  }, [onTarget, selectedId, selectedState]);
  const list = useCallback(async () => {
    const version = ++generation.current;
    if (!origin) return;
    try {
      const r = await apiFetch<Reply>(
        `/api/product/targets/resolve?url=${encodeURIComponent(url)}`,
        { cache: "no-store", redirect: "error" },
        false,
      );
      if (version !== generation.current) return;
      if (!r || (!r.target && !Array.isArray(r.targets) && Object.keys(r).length !== 0))
        throw new Error("invalid_target_catalog");
      setDetails(r.target ? targetReply(r, origin) : null);
      setResolved(true);
      setUncertain(false);
      setMessage("");
    } catch (e) {
      if (version !== generation.current) return;
      if (e instanceof ApiError && [404, 501].includes(e.status)) setUnsupported(true);
      else {
        setUncertain(true);
        setMessage(LOOKUP_FAILED);
      }
    }
  }, [url, origin]);
  useEffect(() => {
    setDetails(null);
    setResolved(false);
    setBusy(false);
    mutationLock.current = false;
    setUncertain(false);
    setUnsupported(false);
    setMessage("");
    void list();
    return () => {
      generation.current++;
    };
  }, [list]);
  useEffect(() => {
    setReversible(false);
    setOpen(false);
    if (origin) setOwnAttested(false);
  }, [origin]);
  useEffect(() => {
    if (open) firstField.current?.focus();
  }, [open]);
  // 주소 밑 인증 줄 모드의 [URL 인증]은 누르면 바로 등록한다(여는 칸이 없다, 사용자 12/15). 승인 상태를 확인하지 못했으면
  // 줄의 [대상 승인 다시 조회]로 다시 묻고, 그동안 [URL 인증]은 꺼져 있다(off). 모르는 채 등록하면 같은 주소 대상이 겹친다.
  // 줄이 나와도 체크 줄로 커서를 옮기지 않는다(open 을 쓰지 않음) — 주소를 치던 커서를 뺏지 않게
  const status = targetStatus(origin, unsupported, uncertain, resolved, selected?.state);
  useEffect(() => {
    onStatus?.(status);
  }, [onStatus, status]);
  if (unsupported) return null;
  async function change(action: "register" | "approve" | "revoke") {
    if (disabled || busy || uncertain || mutationLock.current || !origin || (action !== "register" && !selected))
      return;
    // 점검 근거는 운영자가 체크한 진술만 보낸다
    if (action === "register" && !attestOk) return;
    mutationLock.current = true;
    const version = ++generation.current;
    setBusy(true);
    setMessage("");
    try {
      const path =
        action === "register"
          ? "/api/product/targets"
          : `/api/product/targets/${encodeURIComponent(selected?.id ?? "")}/${action}`;
      // 승인 경로는 입력한 주소의 경로(경로 칸은 뺐다, 사용자 11/24). 좁히려면 주소를 그 경로까지 넣는다
      const prefixes = [approvePath];
      const body =
        action === "register"
          ? {
              url,
              path_prefixes: prefixes,
              methods: allowStateChanges && reversible ? ["GET", "HEAD", "POST", "PUT", "PATCH"] : ["GET", "HEAD"],
              ...(allowStateChanges && reversible ? { reversible_writes: true } : {}),
              readonly_basis: TARGET_READONLY_STATEMENT,
              requests: requestLimit,
              valid_hours: TARGET_APPROVAL_HOURS,
            }
          : {};
      const r = await apiFetch<Reply>(path, { method: "POST", redirect: "error", body: JSON.stringify(body) }, false);
      if (version !== generation.current) return;
      if (r.reason) throw new Error(r.reason);
      const target = targetReply(r, origin);
      const expectedState = { register: "pending", approve: "approved", revoke: "revoked" }[action];
      if (target.state !== expectedState || (action !== "register" && target.id !== selected?.id))
        throw new Error("invalid_target_response");
      setDetails(target);
      onChanged?.();

      // 등록 뒤엔 글을 두지 않는다('등록했습니다' 문장 뺌, 사용자 12/15) — 칸 이름 옆 'TXT 확인 대기'와 TXT 레코드가 보인다
      const messages = {
        approve: "서버가 소유 / 범위 / DNS / TLS 를 확인해 승인했습니다.",
        register: "",
        revoke: "승인을 철회했습니다. 새 실행은 차단됩니다.",
      };
      setMessage(messages[action]);
    } catch (e) {
      if (version !== generation.current) return;
      // 서버의 고정 사유만 표시한다. 응답·자격 원문과 결과 불명인 결정을 재사용하지 않는다.
      const code = e instanceof Error ? e.message : "";
      const known = Object.hasOwn(reasons, code);
      setUncertain(!known);
      // 결과 불명이면 글은 두지 않는다('변경 결과를 확인하지 못했습니다 …' 문장은 뺐다, 사용자 12/14).
      // 버튼이 꺼지고 [대상 승인 다시 조회]만 남아 다시 보내지 않는 건 그대로다
      setMessage(known ? reasons[code] : "");
    } finally {
      if (version === generation.current) {
        mutationLock.current = false;
        setBusy(false);
      }
    }
  }
  const off = disabled || busy || uncertain;
  // 새 점검 '사이트 주소' 줄 오른쪽 끝 [URL 인증](사용자 12/15, 그사이엔 칸 이름 옆 [대상 등록]): 누르면 바로 대상을 등록한다 — 동의 줄은
  // 오른쪽 약관 동의에 있다. 승인됐거나 TXT 를 기다리면 버튼 없이 칸 이름 옆 딱지가 말하고, 꺼진 까닭은 마우스 글로
  const canRegister = status === "none" || status === "revoked";
  const consentElsewhere = attested !== undefined || consentHost !== undefined;
  const authButton =
    status === "approved" || status === "pending" ? null : (
      <button
        className={s.btn}
        type="button"
        disabled={off || !canRegister || !attestOk || !requestLimit}
        title={
          URL_AUTH_WAIT[status] ??
          (canRegister && !attestOk && consentElsewhere ? "오른쪽 약관 동의에 체크하세요" : undefined)
        }
        onClick={() => void change("register")}
      >
        URL 인증
      </button>
    );
  // 남의 자리(actionHost)에 그리는 [URL 인증]은 늘 맨 앞에 둔다 — 상태가 바뀌어도(주소 전 → 묻는 중 → 등록 안 됨) 같은 버튼이
  // 다시 만들어지지 않게
  const authSlot = inline && actionHost && authButton ? createPortal(authButton, actionHost) : null;
  // 쓰기 동의 줄을 오른쪽 약관 동의(consentHost)에 그리는 새 점검은 주소 전 / 묻는 중 / 등록한 뒤에도 그 줄을 늘 둔다(사용자 12/15
  // '계속 뜨게'). 등록할 수 있을 때(none / revoked)만 켜고, 등록한 대상(pending / approved)은 그때 보낸 메서드대로 꺼진 채 보인다.
  // 늘 맨 앞 둘째 자리(consentSlot)에 그려 상태가 바뀌어도 같은 체크 칸이 다시 만들어지지 않게 한다
  const keepConsent = inline && consentHost !== undefined;
  const registered = selected?.state === "approved" || selected?.state === "pending";
  const registeredWrites = selected?.methods?.some((m) => m !== "GET" && m !== "HEAD") ?? false;
  let writeWhy: string | undefined;
  if (keepConsent) writeWhy = registered ? "등록할 때 고른 값입니다" : URL_AUTH_WAIT[status];
  const writeLine = allowStateChanges ? (
    // 쓰기 동의: 동의하는 뜻(복구 가능한 시험 환경, 데이터가 바뀌어도 됨) 한 줄 + 실제 집행 설명은 (?) 메모에
    // (점검 근거 체크와 같은 모양, 사용자 12/11 '말 좀 줄이자'). 설명 내용은 서버 동의 판 auto_without_confirmation_v2 그대로.
    // 꺼진 까닭은 마우스 글로(주소 전 / 묻는 중 / 등록한 대상)
    <label className={cx(s.ckline, s.tipline)} title={writeWhy}>
      <input
        id="targetReversible"
        type="checkbox"
        checked={keepConsent && registered ? registeredWrites : reversible}
        disabled={off || (keepConsent && !canRegister)}
        onChange={(e) => setReversible(e.target.checked)}
      />
      <span>
        {TARGET_WRITE_STATEMENT}{" "}
        <HelpTip label="쓰기 승인 설명 보기">
          POST/PUT/PATCH 검사 권한이 있는 소유 시험 환경이어야 합니다. 사용자 승인은 요청마다 전송 전에 확인합니다. 어떤
          쓰기 요청이 나갈지 미리 모두 알 수 없고 대상 데이터나 상태가 바뀔 수 있습니다.
          <br />
          <br />
          정책 선언이 있으면 확정 단계에서 프로그램이 소유자 전용 종류마다 시험 객체를 만듭니다 / DELETE 요청은 보내지
          않습니다 / 초기화/결제처럼 상태를 크게 바꾸는 경로는 점검 시작 때 제외 경로에 넣어야 막힙니다
        </HelpTip>
      </span>
    </label>
  ) : null;
  // 대상 등록 동의 체크 줄(한 묶음, 사용자 12/14). 새 점검은 권한 확인 줄을 직접 그리고(attested), 쓰기 동의 줄만 오른쪽
  // 패널 '약관 동의'에 그린다(consentHost, 사용자 12/15)
  const attestLine =
    attested === undefined ? (
      <TargetAttestLine
        inputRef={firstField}
        checked={ownAttested}
        disabled={off}
        onChange={setOwnAttested}
        requestLimit={requestLimit}
      />
    ) : null;
  const checks =
    attestLine || writeLine ? (
      <div className={s["v-checks"]}>
        {attestLine}
        {writeLine}
      </div>
    ) : null;
  const consentSlot = keepConsent && consentHost && checks ? createPortal(checks, consentHost) : null;
  if (!origin)
    return (
      <>
        {authSlot}
        {consentSlot}
      </>
    );
  const pending = selected?.state === "pending" ? selected : null;
  // 결과 글과 다시 조회 (승인된 줄은 맨 아래 tail, 소유 확인 상자와 주소 밑 인증 줄은 다시 조회를 버튼 줄에 같이 둔다)
  const boxShown = selected?.state !== "approved";
  // 조회 실패 글은 상자 머리나 인증 줄('인증 상태를 확인하지 못했습니다')과 겹치면 다시 적지 않는다
  const repeated = boxShown && uncertain && !pending && message === LOOKUP_FAILED;
  const messageLine =
    message && !repeated ? (
      <p role="status" className={s.help}>
        {message}
      </p>
    ) : null;
  const retry = uncertain ? (
    <button className={cx(s.btn, s.sm)} type="button" disabled={busy} onClick={() => void list()}>
      대상 승인 다시 조회
    </button>
  ) : null;
  const tail = (
    <>
      {messageLine}
      {retry ? <div>{retry}</div> : null}
    </>
  );

  // 승인된 대상: 상자 없이 주소 밑에 [승인 철회]만. 인증 경로 / 메서드 / 회차당 요청 상한 / 만료 줄과
  // '서버가 확인한 연결(IP / 포트 / TLS 공개키)' 줄은 뺐다(사용자 12/15) — 경로 / 메서드 / 상한 / 만료는 범위 확인 뒤
  // 오른쪽 안전 장치에 다시 나온다
  if (selected?.state === "approved") {
    return (
      <>
        {authSlot}
        {consentSlot}
        {/* [승인 철회]는 주소 칸에 붙지 않게 살짝 띄운다(tgt-ok, 사용자 12/15) */}
        <div className={cx(s.tgt, s.field, s["tgt-ok"])} id="targetApproval">
          <div className={s.hostline}>
            {inline ? null : <span className={cx(s.pill, s.ok)}>승인된 대상</span>}
            <button className={cx(s.btn, s.sm)} type="button" disabled={off} onClick={() => void change("revoke")}>
              승인 철회
            </button>
          </div>
          {tail}
        </div>
      </>
    );
  }

  // 소유 확인 대기의 TXT 레코드(이름 / 유형 / 값)와 회차당 요청 상한. 소유 확인 상자와 주소 밑 인증 줄이 같이 쓴다
  const challenge = pending ? (
    <>
      <p className={s["v-kv"]} id="targetPendingRequestLimit">
        <span>회차당 요청 상한</span> <b>{pending.requests}</b>
      </p>
      <div className={s.rec}>
        <span className={s.k}>이름</span>
        <code id="targetChallengeName">{pending.challenge_name}</code>
        <CopyButton text={pending.challenge_name ?? ""} label="이름 복사" />
        <span className={s.k}>유형</span>
        <code>TXT</code>
        <span />
        <span className={s.k}>값</span>
        <code id="targetChallengeValue">{pending.challenge_value}</code>
        <CopyButton text={pending.challenge_value ?? ""} label="값 복사" />
      </div>
    </>
  ) : null;
  const approveButton = (
    <button className={cx(s.btn, s.pri, s.sm)} type="button" disabled={off} onClick={() => void change("approve")}>
      TXT 레코드 확인
    </button>
  );
  const registerButton = (
    <button
      className={cx(s.btn, s.pri, s.sm)}
      type="button"
      disabled={off || !attestOk || !requestLimit}
      // 체크 줄이 오른쪽 약관 동의에 있으면 막힌 까닭을 마우스 글로(사용자 12/15)
      title={consentElsewhere && !attestOk ? "오른쪽 약관 동의에 체크하세요" : undefined}
      onClick={() => void change("register")}
    >
      대상 등록
    </button>
  );
  // 회차당 요청 상한 줄은 뺐다(사용자 11/18) — 상한을 못 받아 등록할 수 없을 때만 이유를 보인다
  const limitMissing = requestLimit ? null : (
    <p className={s.help} id="targetRequestLimit">
      설치의 회차당 요청 상한을 받지 못해 대상을 등록할 수 없습니다
    </p>
  );
  // 동의 체크 줄: 새 점검은 오른쪽 패널 약관 동의로 옮겨 그린다(사용자 12/15), 그 밖엔 등록 칸 안에
  const consent = keepConsent ? null : (
    <>
      {consentHost === undefined ? checks : null}
      {consentHost && checks ? createPortal(checks, consentHost) : null}
    </>
  );

  // 주소 밑 인증 줄(새 점검, 사용자 12/15): 상자 없이 주소 바로 밑에 한 줄로 '아직 인증되지 않은 대상입니다'. 누르면 바로
  // 등록하는 [URL 인증]은 '사이트 주소' 줄 오른쪽 끝(actionHost)에 둔다. 서버 답을 받기 전엔 줄을 두지 않는다('등록 안 됨'으로 단정하지
  // 않게, 규칙 5). 등록 뒤엔 같은 자리에 TXT 레코드와 [TXT 레코드 확인]
  if (inline) {
    if (!pending && !resolved && !uncertain)
      return (
        <>
          {authSlot}
          {consentSlot}
        </>
      );
    return (
      <>
        {authSlot}
        {consentSlot}
        <div className={cx(s.tgt, s.field)} id="targetApproval">
          <div className={s["v-line"]}>
            <Icon name="alert" />
            {/* 서버 답을 못 받았으면 '인증 안 됨'으로 단정하지 않는다(규칙 5) */}
            <b>{uncertain && !pending ? "인증 상태를 확인하지 못했습니다" : "아직 인증되지 않은 대상입니다"}</b>
            {/* [URL 인증]은 '사이트 주소' 줄 오른쪽 끝(actionHost)에 그린다(사용자 12/15), 자리를 받지 않았으면 이 줄에 */}
            {pending ? null : (
              <>
                {actionHost === undefined ? authButton : null}
                {retry}
              </>
            )}
          </div>
          {pending ? (
            <>
              <p className={s.help}>아래 TXT 레코드를 도메인 DNS에 추가한 뒤 확인을 누르세요.</p>
              {challenge}
              <div className={s.acts}>
                {approveButton}
                {retry}
              </div>
            </>
          ) : (
            <>
              {consent}
              {limitMissing}
            </>
          )}
          {messageLine}
        </div>
      </>
    );
  }

  // 미등록 · 소유 확인 대기: 시안 v91 의 '소유 확인 필요' 딱지 + 노란 TXT 상자
  return (
    <div className={s.tgt} id="targetApproval">
      <div className={s.hostline}>
        <span className={cx(s.pill, s.wait)}>소유 확인 필요</span>
      </div>
      <div className={s.verify}>
        {/* 머리: 굵은 제목 한 줄 + 흐린 설명 한 줄(사용자 12/14 '보기 쉽게'). 주소는 바로 위 주소 칸에 있어 다시 적지 않는다 */}
        <div className={s.vt}>
          <Icon name="alert" />
          <div className={s["vt-txt"]}>
            {/* 서버 답을 못 받았으면 '승인 안 됨'으로 단정하지 않는다(규칙 5) */}
            {uncertain && !pending ? (
              <>
                {/* 설명 줄('다시 조회해 확인되면 …')은 뺐다(사용자 12/14) — 바로 밑 [대상 승인 다시 조회] 버튼이 말한다.
                    '승인 상태', '승인 경로' 대신 '인증 상태', '인증 경로'(사용자 12/14) */}
                <b>인증 상태를 확인하지 못했습니다</b>
              </>
            ) : (
              <>
                {/* '승인' 대신 '인증'(사용자 12/14). 등록 전 설명 줄('대상을 등록하면 … TXT 레코드가 나옵니다')은 뺐다 —
                    등록하고 나면 아래 TXT 레코드 안내만 둔다 */}
                <b>아직 인증되지 않은 대상입니다</b>
                {pending ? <span>아래 TXT 레코드를 도메인 DNS에 추가한 뒤 확인을 누르세요.</span> : null}
              </>
            )}
          </div>
        </div>
        {pending ? (
          <>
            {challenge}
            <div className={cx(s.acts, s["v-foot"])}>
              {retry}
              {approveButton}
            </div>
          </>
        ) : null}
        {!pending && open ? (
          <div className={s["fsec-b"]} id="targetRegister">
            {/* '인증 경로 … 아래 전체' 줄은 뺐다(사용자 12/14) — 인증 경로는 바로 위 주소 칸의 경로 그대로다 */}
            {consent}
            {limitMissing}
            <div className={cx(s.acts, s["v-foot"])}>
              {retry}
              {registerButton}
              <button className={cx(s.btn, s.sm)} type="button" disabled={busy} onClick={() => setOpen(false)}>
                접기
              </button>
            </div>
          </div>
        ) : null}
        {!pending && !open ? (
          <div className={s.acts}>
            <button className={cx(s.btn, s.pri, s.sm)} type="button" disabled={off} onClick={() => setOpen(true)}>
              대상 등록하기
            </button>
            {retry}
          </div>
        ) : null}
        {messageLine}
      </div>
    </div>
  );
}

// TXT 레코드 이름 · 값 복사 (시안 data-copy). 클립보드를 못 쓰면 그 글을 선택해 둔다.
function CopyButton({ text, label }: { text: string; label: string }) {
  const [done, setDone] = useState(false);
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  useEffect(() => () => clearTimeout(timer.current), []);
  return (
    <button
      className={cx(s.btn, s.sm)}
      type="button"
      aria-label={label}
      onClick={(e) => {
        const code = e.currentTarget.previousElementSibling;
        const pick = () => {
          if (!code) return;
          const r = document.createRange();
          r.selectNodeContents(code);
          const sel = window.getSelection();
          sel?.removeAllRanges();
          sel?.addRange(r);
        };
        try {
          void navigator.clipboard
            .writeText(text)
            .then(() => {
              setDone(true);
              clearTimeout(timer.current);
              timer.current = setTimeout(() => setDone(false), 1500);
            })
            .catch(pick);
        } catch {
          pick();
        }
      }}
    >
      {done ? "복사됨" : "복사"}
    </button>
  );
}
