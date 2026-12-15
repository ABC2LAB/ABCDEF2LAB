"use client";

// 여러 화면이 함께 쓰는 작은 부품. 원본 js 의 문자열 헬퍼(ep · pth · sev · vd · head · isec · kv · closeBtn ·
// buildPhases · copyText · cbCard · hlHttp)를 JSX 로 옮긴 것. 문구·속성은 원본과 같다.

import { Fragment, type ReactNode, useEffect, useId, useRef, useState } from "react";

import { cx } from "../lib/cx";
import { maskForCopy } from "../live/copyMask";
import { type ReportTab, showReportTab } from "../live/reportTab";
import { useUrl } from "../live/urlDiagnosis";
import { useShell } from "../shell";
import { useWb } from "../store";
import s from "../workbench.module.css";
import { Icon } from "./icons";

/**
 * 상세 서랍 닫기 버튼 (좁은 화면에서만 보임). 원본 `closeBtn(label)`.
 * data-insp-close 는 openInsp 가 포커스할 버튼을 찾는 표식이라 지우지 말 것.
 */
/**
 * 고른 항목(key)이 바뀌면 그 패널을 맨 위로 올린다(사용자 11/24: 오른쪽 패널을 내려 둔 채 다른 취약점을 누르면 아래에서
 * 시작했다). 처음 그릴 때와 같은 항목을 다시 그릴 때는 건드리지 않는다.
 */
export function useScrollTopOnChange<T extends HTMLElement>(key: string | null) {
  const ref = useRef<T>(null);
  const last = useRef(key);
  useEffect(() => {
    if (last.current === key) return;
    last.current = key;
    if (ref.current) ref.current.scrollTop = 0;
  }, [key]);
  return ref;
}

/**
 * 취약점 유형 글(예: 'CWE-200 (…), CWE-287 (…)')을 CWE 마다 나눈다. 한 딱지에 길게 넣으면 줄이 꺾일 때 테두리가 줄마다
 * 따로 그려져 깨져 보였다(사용자 11/24). CWE 앞 쉼표에서만 나눠 괄호 안 쉼표는 그대로 둔다.
 */
export function vulnClassParts(v: string): string[] {
  return v
    .split(/,\s*(?=CWE-\d)/)
    .map((p) => p.trim())
    .filter(Boolean);
}

export function CloseInspButton({ label }: { label: string }) {
  const { closeInsp } = useShell();
  // insp-only: 좁은 화면 서랍 닫기 (넓은 화면은 패널 칸의 PaneToggle)
  return (
    <button
      className={cx(s["icon-btn"], s["insp-only"], s["insp-x"])}
      type="button"
      data-insp-close=""
      aria-label={`${label} 닫기`}
      onClick={closeInsp}
    >
      <Icon name="x" />
    </button>
  );
}

/** 원본의 `x ? … : ''` 처럼 비어 있지 않은 내용인가 (null · undefined · false · "" 는 빈 것). */
export function has(x: ReactNode): boolean {
  return x !== null && x !== undefined && x !== false && x !== "";
}

/** 상세 패널 머리 (작은 제목 · h2 · 닫기 버튼 '상세 닫기' · 딱지 줄). 원본 `head(eyebrow,title,chips)`. */
export function InspHead({ eyebrow, title, chips }: { eyebrow?: ReactNode; title?: ReactNode; chips?: ReactNode }) {
  return (
    <>
      <div className={s["vi-head"]}>
        <div>
          {has(eyebrow) ? <div className={s.eyebrow}>{eyebrow}</div> : null}
          {/* 제목 없는 패널은 빈 h2 를 두지 않는다(점검 진행 요청 완료 목록, 사용자 12/15) */}
          {has(title) ? <h2>{title}</h2> : null}
        </div>
        <CloseInspButton label="상세" />
      </div>
      {has(chips) ? <div className={s["vi-chips"]}>{chips}</div> : null}
    </>
  );
}

/** 상세 패널의 한 단락 (h3 는 t 가 있을 때만). 원본 `isec(t,body)`. */
export function Isec({ t, children }: { t?: ReactNode; children?: ReactNode }) {
  return (
    <div className={s.isec}>
      {has(t) ? <h3>{t}</h3> : null}
      {children}
    </div>
  );
}

/** 항목-값 목록. 원본 `kv(rows)`. */
export function Kv({ rows }: { rows: ReadonlyArray<readonly [ReactNode, ReactNode]> }) {
  return (
    <dl className={s.kv}>
      {rows.map(([k, v], i) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: 고정된 줄 목록
        <Fragment key={i}>
          <dt>{k}</dt>
          <dd>{v}</dd>
        </Fragment>
      ))}
    </dl>
  );
}

export { MenuButton } from "./MenuButton";

/** 화면 머리의 '상세' 버튼 (좁은 화면에서만 보임) → 상세 서랍. 원본 `button.btn.insp-only[data-insp-open]`. */
export function InspOpenButton({ children, id }: { children: ReactNode; id?: string }) {
  const { openInsp } = useShell();
  // 좁은 화면(서랍)에서만 보인다(CSS). 넓은 화면은 패널 칸의 PaneToggle 로 접고 펼친다
  return (
    <button className={cx(s.btn, s["insp-only"])} type="button" id={id} data-insp-open="" onClick={openInsp}>
      <Icon name="panel" />
      {children}
    </button>
  );
}

/**
 * 넓은 화면의 상세 패널 접기 · 펼치기 (레일 접기와 같은 짜임, 시안 insp-min · `[data-insp-fold]`). 접으면 패널은 64px 줄로 남고
 * 이 버튼은 패널 칸 오른쪽 위 같은 자리에 있어서, 화면 머리의 버튼(취소 · 시작 등)은 움직이지 않는다.
 * 좁은 화면은 서랍이라 보이지 않는다(CSS).
 */
export function PaneToggle() {
  const { openInsp, closeInsp } = useShell();
  const folded = useWb((st) => st.inspMin);
  const text = folded ? "오른쪽 패널 펼치기" : "오른쪽 패널 접기";
  return (
    <button
      className={cx(s["icon-btn"], s["pane-toggle"])}
      type="button"
      data-insp-fold=""
      aria-expanded={!folded}
      aria-label={text}
      title={text}
      onClick={folded ? openInsp : closeInsp}
    >
      <Icon name={folded ? "unfoldRight" : "foldRight"} />
    </button>
  );
}

/**
 * 단계: 자산 탐색 → 진단 → 재현·검증 → 결과 보기(사용자 12/15 — 점검 흐름 '탐색 → 진단 → 재현·검증 → 결과'에 맞춤. 전에는
 * 자산 탐색 → 범위 확인 → 점검 진행 → 결과 보기). 범위 확인 화면(#scope)은 진단 단계 안의 화면이라 따로 칸을 두지 않고,
 * 재현·검증 · 결과 보기는 같은 보고서 화면(#report)의 [재현·검증] · [취약점 목록] 탭을 연다.
 */
export const PH = [
  ["crawl", "자산 탐색"],
  ["live", "진단"],
  ["verify", "재현·검증"],
  ["report", "결과 보기"],
] as const;
/** 화면이 넘기는 단계: 단계 칸 넷 + 범위 확인 화면(진단 칸에 표시) */
export type PhaseKey = (typeof PH)[number][0] | "scope";
type PhaseSlot = (typeof PH)[number][0];

/** 도는 중인 단계 번호에 마우스를 올렸을 때 */
const RUN_TEXT: Readonly<Record<PhaseSlot, string>> = {
  crawl: "탐색 중",
  live: "진단 중",
  verify: "",
  report: "",
};

/** 탐색 단계 → 이 점검이 다다른 단계 위치 (0 자산 탐색 · 1 진단 · 2 재현·검증). 결과 저장을 확인하면 2 */
const STAGE_AT = {
  crawling: 0,
  awaiting_selection: 1,
  diagnosing: 1,
  completed: 1,
  stopped: 1,
  failed: 1,
  unknown: 0,
} as const;

/** 보고서 탭을 여는 단계 칸 */
const REPORT_TAB: Partial<Record<PhaseSlot, ReportTab>> = { verify: "verify", report: "list" };

/**
 * 단계 표시 `nav.phases`. 지금 보는 화면은 aria-current="step", 이 점검이 이미 지난 단계는 체크(done). 지금 보는 단계도
 * 이미 지났으면 번호 대신 체크다(사용자 11/23: 점검이 끝난 뒤 자산 탐색을 누르면 '1'이 아니라 초록 체크).
 * 재현·검증 · 결과 보기는 서버가 결과 저장을 확인하기 전에는 링크가 아닌 span.later. 재현·검증은 운영자가 고르는 단계라
 * 체크하지 않는다.
 * onCurrent: 지금 단계를 눌렀을 때 — 주소가 같아 화면이 안 바뀌므로, 안쪽 페이지(보고서의 발견 상세 등)를 닫을 때 쓴다.
 */
export function Phases({ phase, onCurrent }: { phase: PhaseKey; onCurrent?: () => void }) {
  const rep = useUrl((st) => st.job?.result_ready === true);
  const started = useUrl((st) => st.job?.started === true);
  const stage = useUrl((st) => st.flow?.stage ?? null);
  const paused = useUrl((st) => st.flow?.paused === true);
  const jobState = useUrl((st) => st.job?.state ?? null);
  let reached = 0;
  if (stage) reached = STAGE_AT[stage];
  else if (started) reached = 1;
  if (rep) reached = 2;
  const slot: PhaseSlot = phase === "scope" ? "live" : phase;
  const at = PH.findIndex((p) => p[0] === slot);
  return (
    <nav className={s.phases} aria-label="점검 단계" data-phase={phase}>
      {PH.map(([k, label], i) => {
        const done = i < reached;
        // 도는 중인 단계 번호의 테두리가 돈다(사용자 11/23): 자산 탐색 중이면 '1', 진단 중이면 '2'. 일시정지 · 결과
        // 저장 뒤에는 멈춘다. 탐색 흐름이 없는 점검은 서버 상태가 실행 · 정지 중일 때만
        const diagnosing =
          stage === "diagnosing" || (stage === null && started && (jobState === "running" || jobState === "stopping"));
        const running = !paused && ((k === "crawl" && stage === "crawling") || (k === "live" && diagnosing && !rep));
        const inner = (
          <>
            <span className={cx(s.n, running && s.running)} title={running ? RUN_TEXT[k] : undefined}>
              {done ? <Icon name="check" /> : i + 1}
            </span>
            {label}
          </>
        );
        const tab = REPORT_TAB[k];
        if (tab && !rep) {
          return (
            <span key={k} className={cx(s.ph, s.later)} title="점검이 끝나면 만들어집니다">
              {inner}
            </span>
          );
        }
        // 진단 칸: 사람이 범위를 고를 차례면 범위 확인 화면으로(그 밖에는 점검 진행 화면)
        let href = `#${k}`;
        if (k === "live" && stage === "awaiting_selection") href = "#scope";
        else if (tab) href = "#report";
        const current = i === at;
        // 보고서 화면에서 다른 보고서 탭 칸을 눌러도 안쪽 페이지(발견 상세)를 닫는다 — 주소가 같아 화면이 안 바뀐다
        const sameScreen = current || (!!tab && REPORT_TAB[slot] !== undefined);
        return (
          <a
            key={k}
            className={cx(s.ph, done && s.done)}
            href={href}
            aria-current={current ? "step" : undefined}
            title={done ? "이 점검에서 끝난 단계" : undefined}
            onClick={() => {
              if (tab) showReportTab(tab);
              if (sameScreen) onCurrent?.();
            }}
          >
            {inner}
          </a>
        );
      })}
    </nav>
  );
}

/**
 * 복사 버튼. 원본 `copyText(id, btn)`: id 요소의 글자를 클립보드로, 되면 1.2초 동안 '복사됨'.
 * 클립보드를 못 쓰면 그 요소의 글자를 선택해 둔다(직접 복사하도록).
 */
export function CopyButton({
  targetId,
  className,
  children = "복사",
}: {
  /** 복사할 요소의 id (그 요소의 textContent 를 누를 때 읽는다) */
  targetId: string;
  /** 덧붙일 클래스 (예: s.copy) */
  className?: string;
  children?: ReactNode;
}) {
  const [copied, setCopied] = useState(0);
  useEffect(() => {
    if (!copied) return;
    const t = window.setTimeout(() => setCopied(0), 1200);
    return () => window.clearTimeout(t);
  }, [copied]);
  const onClick = () => {
    const el = document.getElementById(targetId);
    if (!el) return;
    // 코드 상자(요청 · 응답 원문) 복사도 클립보드로 나가는 글이라 가린다(#975 이동찬 P2). 화면 글은 그대로다
    const txt = maskForCopy(el.textContent ?? "");
    const done = () => setCopied((n) => n + 1);
    const fallback = () => {
      try {
        const r = document.createRange();
        r.selectNodeContents(el);
        const sel = window.getSelection();
        sel?.removeAllRanges();
        sel?.addRange(r);
      } catch {
        // 선택도 안 되면 그대로 둔다
      }
    };
    try {
      void navigator.clipboard.writeText(txt).then(done, fallback);
    } catch {
      fallback();
    }
  };
  return (
    <button className={cx(s.btn, s.sm, className)} type="button" onClick={onClick}>
      {copied ? "복사됨" : children}
    </button>
  );
}

// ---------- HTTP 예시 강조 (원본 hlHttp) ----------

/** `<한글…>` 자리표시자를 c-ph 로. (원본은 이스케이프된 &lt;…&gt; 에 같은 규칙을 걸었다) */
function placeholders(seg: string, key: string): ReactNode[] {
  const out: ReactNode[] = [];
  let last = 0;
  let n = 0;
  for (const m of seg.matchAll(/<([가-힣][^&<>]*?)>/g)) {
    const at = m.index ?? 0;
    if (at > last) out.push(seg.slice(last, at));
    out.push(
      <span key={`${key}p${n++}`} className={s["c-ph"]}>
        {`<${m[1]}>`}
      </span>,
    );
    last = at + m[0].length;
  }
  if (last < seg.length) out.push(seg.slice(last));
  return out;
}

/** ⟦강조⟧ 를 c-hl 로, 그 안팎의 자리표시자도 처리. */
function inline(str: string, key: string): ReactNode[] {
  const out: ReactNode[] = [];
  str.split(/⟦(.*?)⟧/).forEach((seg, j) => {
    const ph = placeholders(seg, `${key}s${j}`);
    if (j % 2) {
      out.push(
        // biome-ignore lint/suspicious/noArrayIndexKey: 고정 문자열을 쪼갠 조각이라 순서가 곧 정체성
        <span key={`${key}h${j}`} className={s["c-hl"]}>
          {ph}
        </span>,
      );
    } else out.push(...ph);
  });
  return out;
}

/**
 * HTTP 요청·응답 글을 줄별로 강조. 원본 `hlHttp(text)`:
 * 첫 줄 c-rl, 빈 줄 전까지 헤더 이름 c-hk, 그 뒤 본문의 JSON 키 c-jk, `<자리표시자>` c-ph, ⟦강조⟧ c-hl.
 */
export function hlHttp(text: string): ReactNode {
  let inBody = false;
  return text.split("\n").map((l, i) => {
    const nl = i ? "\n" : "";
    const key = `l${i}`;
    let body: ReactNode;
    if (i === 0) body = <span className={s["c-rl"]}>{l}</span>;
    else if (!inBody && l === "") {
      inBody = true;
      body = null;
    } else if (!inBody) {
      const m = l.match(/^([A-Za-z-]+:)/);
      body = m ? (
        <>
          <span className={s["c-hk"]}>{m[1]}</span>
          {inline(l.slice(m[1].length), key)}
        </>
      ) : (
        inline(l, key)
      );
    } else {
      const m = l.match(/^(\s*)("[^"]+")(:)/);
      body = m ? (
        <>
          {m[1]}
          <span className={s["c-jk"]}>{inline(m[2], `${key}k`)}</span>
          {m[3]}
          {inline(l.slice(m[0].length), key)}
        </>
      ) : (
        inline(l, key)
      );
    }
    return (
      <Fragment key={key}>
        {nl}
        {body}
      </Fragment>
    );
  });
}

/**
 * 요청·응답 예시 카드 (제목 · 출처 · 복사 버튼 · 줄 번호 · 강조한 본문). 원본 `cbCard(title, src, text, id)`.
 * id 는 문서 안에서 유일해야 한다(복사 대상). 원본은 접두어로 구분: 자산 탐색 'c-req' · 범위 's-req' 등.
 */
export function CodeCard({ title, src, text, id }: { title: ReactNode; src: ReactNode; text: string; id: string }) {
  const n = text.replace(/[⟦⟧]/g, "").split("\n").length;
  const gutter = Array.from({ length: n }, (_, i) => i + 1).join("\n");
  return (
    <div className={s.cb}>
      <div className={s["cb-h"]}>
        <h3>{title}</h3>
        <span className={s["cb-src"]}>{src}</span>
        <CopyButton targetId={id} />
      </div>
      <div className={s["cb-b"]}>
        <pre className={s["cb-g"]} aria-hidden="true">
          {gutter}
        </pre>
        <pre className={s["cb-c"]} id={id}>
          {hlHttp(text)}
        </pre>
      </div>
    </div>
  );
}

/**
 * 작은 (?) 버튼 → 메모처럼 뜨는 설명 (시안 v51 · v52). 다시 누르기 · 바깥 클릭 · Esc 로 닫힌다.
 * 설명은 늘 DOM 에 있고(hidden) 버튼이 aria-controls · aria-expanded 로 가리킨다.
 * id 는 useId 로 만들어 같은 화면에 여러 개 있어도 겹치지 않는다.
 * Esc 는 계정 메뉴처럼 캡처 단계에서 받아 멈춘다: 메모만 닫고 상세 서랍(Workbench 전역 Esc)은 그대로 둔다.
 */
export function HelpTip({ label, children }: { label: string; children: ReactNode }) {
  const [open, setOpen] = useState(false);
  const id = useId();
  const rootRef = useRef<HTMLSpanElement>(null);
  const btnRef = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    if (!open) return;
    const onDown = (e: MouseEvent) => {
      if (!rootRef.current?.contains(e.target as Node)) setOpen(false);
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      e.stopPropagation();
      setOpen(false);
      btnRef.current?.focus();
    };
    document.addEventListener("mousedown", onDown);
    document.addEventListener("keydown", onKey, true);
    return () => {
      document.removeEventListener("mousedown", onDown);
      document.removeEventListener("keydown", onKey, true);
    };
  }, [open]);
  return (
    <span className={s["help-tip"]} ref={rootRef}>
      <button
        ref={btnRef}
        className={s["help-tip-btn"]}
        type="button"
        aria-label={label}
        aria-expanded={open}
        aria-controls={id}
        onClick={() => setOpen(!open)}
      >
        ?
      </button>
      <span className={s["help-tip-note"]} id={id} role="note" hidden={!open}>
        {children}
      </span>
    </span>
  );
}
