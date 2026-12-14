"use client";
// 취약점 상세 '요청 보기'(사용자 12/09 — 각 취약점의 요청들을 편하게 보기, '버프슈트처럼'). 오른쪽 패널에는 요청 수 · 결과별 수만
// 두고, [요청 보기]로 넓은 창을 연다: 위 요청 표(호출 · 호스트 · 메서드 · 경로 · 상태 · 형식 · 인증 · 시각), 아래 고른 요청의 요청 ·
// 응답 글(줄 번호 · 색 · 찾기)과 자세히(전송 기록 · 단계). E②는 요청마다 헤더 · 본문을 저장하지 않으므로 요청 글은 모델이 보낸 명령의
// curl 에서, 응답 글은 받은 출력에서 그 curl 몫을 잘라 다시 그린다(짝 · 자른 자리는 추정 — 칸 머리에 밝힌다).
// 화면은 저장 기록을 읽기만 한다 — 대상이나 모델을 부르지 않고, 서버 판정을 다시 판정하지 않는다.

import { type KeyboardEvent, type ReactNode, useEffect, useId, useMemo, useRef, useState } from "react";

import { createPortal } from "react-dom";

import { REASON_LABEL } from "@/lib/diagnosis/e2flow";
import type { RemediationEntry, ReproductionStep } from "@/lib/diagnosis/remediation";

import { cx } from "../../lib/cx";
import { maskForCopy } from "../../live/copyMask";
import {
  DECISION_TEXT,
  type E2Decision,
  type E2DetailRead,
  type E2RequestDetail,
  readE2RequestDetail,
  requestKindText,
  validAttemptId,
  validCallRef,
} from "../../live/e2Requests";
import {
  type AuthContext,
  callNamesOf,
  callReadOf,
  type FindingRequest,
  findingRequestsOf,
  type MediaClass,
  type MsgLine,
  markedLines,
  observationText,
  pairCurls,
  pathQueryOf,
  prettyOutput,
  RESULT_UNKNOWN,
  type ResponseCut,
  requestLines,
  requestMsgOf,
  responseCutOf,
  responseLines,
  resultTally,
  resultWord,
  stepTitleOf,
  type ToolCall,
  toolCallsOf,
} from "../../live/findingRequests";
import { clockOf } from "../../live/map";
import { HelpTip } from "../../ui/parts";
import s from "../../workbench.module.css";

/** 요청 상세를 한꺼번에 읽는 수(창을 열 때 요청마다 한 번 — 서버를 몰아치지 않게 나눠 읽는다) */
const DETAIL_WORKERS = 4;
/** 칠한 첫 줄 · 찾은 줄을 상자 맨 위에서 줄 하나쯤 띄워 보인다 */
const HIT_TOP_GAP = 24;
/** 캡처를 안 했거나 못 하는 단계는 스크린샷 칸을 두지 않는다(요청마다 같은 안내가 되풀이됐다) */
const QUIET_CAPTURE: ReadonlySet<ReproductionStep["capture"]["status"]> = new Set(["not_captured", "not_supported"]);
/** 사전 조건 기본 글('미확인 …')은 되풀이하지 않는다 */
const UNKNOWN_PREREQ = /^미확인/;
/** 표에서 줄을 옮기는 키 */
const LIST_KEYS: Readonly<Record<string, number>> = { ArrowDown: 1, ArrowUp: -1 };
const FOCUSABLE = 'button:not([disabled]), [href], input:not([disabled]), [tabindex]:not([tabindex="-1"])';
/** 서버가 남긴 요청 인증 갈래 · 응답 형식(값이 아니라 정해진 갈래) */
const AUTH_TEXT: Readonly<Record<AuthContext, string>> = {
  authorization: "Authorization",
  cookie: "쿠키",
  authorization_and_cookie: "Authorization / 쿠키",
  custom: "지정 헤더",
  none: "없음",
  unknown: "모름",
};
const MEDIA_TEXT: Readonly<Record<MediaClass, string>> = {
  json: "JSON",
  html: "HTML",
  plain_text: "텍스트",
  xml: "XML",
  binary: "바이너리",
  other: "기타",
  unknown: "모름",
};

type Detail = E2DetailRead | "error";

/** 결과 한 마디: 응답 코드는 코드 색, 막음은 빨강, 나머지는 옅은 글 */
function ResultMark({ word }: { word: string | null }) {
  const w = word ?? RESULT_UNKNOWN;
  if (/^\d+$/.test(w)) return <span className={cx(s.sc, s[`s${w[0]}`])}>{w}</span>;
  if (w === "막음") return <span className={cx(s.tag, s.deny)}>막음</span>;
  return <span className={cx(s.help, s["rq-w"])}>{w}</span>;
}

/** 경로의 {이름} 자리는 강조색(EntryEp 와 같은 모양) */
function PathText({ p }: { p: string }) {
  if (!p) return <>경로 미기록</>;
  return (
    <>
      {p.split(/(\{\w+\})/).map((x, i) =>
        // biome-ignore lint/suspicious/noArrayIndexKey: 고정 문자열을 쪼갠 조각이라 순서가 곧 정체성
        /^\{\w+\}$/.test(x) ? <i key={i}>{x}</i> : x,
      )}
    </>
  );
}

/** 응답 받은 정도(보내지 않은 요청은 빈 글) */
function receivedText(x: E2RequestDetail): string {
  if (!x.forward_attempted) return "";
  if (!x.response_received) return "응답 없음";
  // 받은 응답은 상태 코드로(응답 칸 첫 줄 'HTTP 200'과 같게, 사용자 12/15: '응답 다 받음'은 말이 안 됨). 덜 받았거나 잘렸을 때만 덧붙인다
  const head = x.status_code ? `HTTP ${x.status_code}` : "응답 받음";
  return [head, x.response_complete ? "" : "일부만 받음", x.response_truncated ? "잘림" : ""]
    .filter(Boolean)
    .join(", ");
}
/** 허용 안 한 까닭(허용이면 빈 글). 모르는 사유는 서버 코드 그대로 */
function refusalText(x: E2RequestDetail): string {
  if (x.decision === "allowed") return "";
  return x.reason ? REASON_LABEL[x.reason] : x.reasonCode;
}

/** 요청 하나의 보이는 값: 요청 상세(E② 저널)를 읽었으면 그 값, 아니면 저장 항목의 관찰 글 */
type Shown = {
  path: string;
  word: string | null;
  /** 대상이 답한 상태 코드(보내서 받은 것만) */
  status: number | null;
  /** 자세히 칸의 전송 기록 줄 */
  facts: ReadonlyArray<readonly [string, string]>;
  clock: string;
};
function shownOf(r: FindingRequest, d: Detail | undefined): Shown {
  if (d && d !== "error" && d.ok) {
    const x = d.detail;
    const exact = x.path_detail_state === "exact" && x.path_pattern ? x.path_pattern : null;
    const refusal = refusalText(x);
    const facts: Array<readonly [string, string]> = [
      // 칸 이름은 무엇을 말하는지로(사용자 12/15 시연 영상: 결정 / 응답 / 시간이 안 읽힘)
      ["전송 통제", refusal ? `${DECISION_TEXT[x.decision]} / ${refusal}` : DECISION_TEXT[x.decision]],
      ["결과", receivedText(x) || "보내지 않음"],
    ];
    if (x.kind !== "request") facts.push(["종류", requestKindText(x.kind)]);
    return {
      path: exact ?? r.path,
      word: resultWord({ decision: x.decision, sent: x.forward_attempted, status: x.status_code ?? 0 }),
      status: x.forward_attempted && x.status_code ? x.status_code : null,
      facts,
      clock: clockOf(x.at),
    };
  }
  const o = r.obs;
  return {
    path: r.path,
    word: resultWord(o),
    status: o?.sent && o.status ? o.status : null,
    facts: o ? [["전송 통제", DECISION_TEXT[o.decision as E2Decision] ?? o.decision]] : [],
    clock: clockOf(r.step.observed_at),
  };
}

/** 창을 열 때 요청마다 요청 상세(실제 경로 · 결정 · 응답)를 읽는다. 못 읽은 요청은 저장 항목 값으로 남는다 */
function useRequestDetails(task: string, reqs: readonly FindingRequest[]): ReadonlyMap<string, Detail> {
  const [got, setGot] = useState<ReadonlyMap<string, Detail>>(() => new Map());
  // 읽을 요청을 글로 묶는다 — 상위가 같은 항목을 다시 읽어 새 객체를 줘도 같은 요청이면 다시 묻지 않는다
  const todoKey = JSON.stringify(
    reqs.flatMap((r) =>
      r.attemptRef && validCallRef(r.step.call_ref) && validAttemptId(r.attemptRef)
        ? [[r.step.id, r.step.call_ref, r.attemptRef]]
        : [],
    ),
  );
  useEffect(() => {
    const todo = JSON.parse(todoKey) as Array<[string, string, string]>;
    const ctl = new AbortController();
    let next = 0;
    const worker = async () => {
      while (next < todo.length && !ctl.signal.aborted) {
        const item = todo[next++];
        if (!item) continue;
        const [id, callRef, attempt] = item;
        let v: Detail;
        try {
          v = await readE2RequestDetail(task, callRef, attempt, ctl.signal);
        } catch (error) {
          if (ctl.signal.aborted) return;
          console.warn("요청 상세 읽기 실패", error);
          v = "error";
        }
        if (ctl.signal.aborted) return;
        setGot((m) => new Map(m).set(id, v));
      }
    };
    void Promise.all(Array.from({ length: Math.min(DETAIL_WORKERS, todo.length) }, worker));
    return () => ctl.abort();
  }, [task, todoKey]);
  return got;
}

// ── 글 칠하기(버프슈트 편집기처럼): 요청 줄 · 상태 줄 · 헤더 이름 · JSON 키/값 · 명령에서 값을 모르는 자리($TOKEN) ──

/** 글 조각과 그 칸 이름(모듈 CSS 이름) */
type Tk = { t: string; c?: readonly string[] };
const VAR_SPLIT = /(\$\{[A-Za-z_][A-Za-z0-9_]*\}|\$[A-Za-z_][A-Za-z0-9_]*|\$\([^)]*\))/;
const VAR_ONE = /^(?:\$\{[A-Za-z_][A-Za-z0-9_]*\}|\$[A-Za-z_][A-Za-z0-9_]*|\$\([^)]*\))$/;
/** 명령에서 값을 모르는 자리(변수 · 명령 치환) — 요청 글에만 */
function varToks(t: string, c?: readonly string[]): Tk[] {
  return t
    .split(VAR_SPLIT)
    .filter(Boolean)
    .map((x) => (VAR_ONE.test(x) ? { t: x, c: ["rqv-var"] } : { t: x, c }));
}
const JSON_TOKEN = /("(?:[^"\\]|\\.)*")(\s*:)?|(-?\d+(?:\.\d+)?(?:[eE][+-]?\d+)?)|\b(true|false|null)\b/g;
function jsonToks(line: string, vars: boolean): Tk[] {
  const out: Tk[] = [];
  let at = 0;
  const plain = (t: string, c?: readonly string[]) => {
    if (t) out.push(...(vars ? varToks(t, c) : [{ t, c }]));
  };
  for (const m of line.matchAll(JSON_TOKEN)) {
    plain(line.slice(at, m.index));
    if (m[1]) {
      plain(m[1], [m[2] ? "rqv-jk" : "rqv-js"]);
      if (m[2]) out.push({ t: m[2] });
    } else if (m[3]) out.push({ t: m[3], c: ["rqv-jn"] });
    else if (m[4]) out.push({ t: m[4], c: ["rqv-jl"] });
    at = (m.index ?? 0) + m[0].length;
  }
  plain(line.slice(at));
  return out;
}
const STATUS_TOKENS = /^(HTTP(?:\/[\d.]+)?) (\d)(\d\d)(.*)$/;
/** 요청 줄(메서드 · 경로 · 질의) · 상태 줄(판 · 코드 · 이유) */
function startToks(line: string, side: Side): Tk[] {
  if (side === "res") {
    const m = STATUS_TOKENS.exec(line);
    if (!m) return [{ t: line }];
    return [
      { t: m[1] as string, c: ["rqv-dim"] },
      { t: " " },
      { t: `${m[2]}${m[3]}`, c: ["sc", `s${m[2]}`] },
      { t: m[4] as string },
    ];
  }
  const sp = line.indexOf(" ");
  const rest = line.slice(sp + 1);
  const q = rest.indexOf("?");
  const out: Tk[] = [{ t: line.slice(0, sp), c: ["rqv-tm"] }, { t: " " }, ...varToks(q < 0 ? rest : rest.slice(0, q))];
  if (q < 0) return out;
  out.push({ t: "?", c: ["rqv-dim"] });
  rest
    .slice(q + 1)
    .split("&")
    .forEach((pair, i) => {
      if (i) out.push({ t: "&", c: ["rqv-dim"] });
      const eq = pair.indexOf("=");
      if (eq < 0) out.push(...varToks(pair, ["rqv-qk"]));
      else
        out.push(...varToks(pair.slice(0, eq), ["rqv-qk"]), { t: "=", c: ["rqv-dim"] }, ...varToks(pair.slice(eq + 1)));
    });
  return out;
}
function headerToks(line: string, vars: boolean): Tk[] {
  const i = line.indexOf(":");
  if (i < 0) return [{ t: line }];
  const v = line.slice(i + 1);
  return [{ t: line.slice(0, i), c: ["rqv-hn"] }, { t: ":", c: ["rqv-dim"] }, ...(vars ? varToks(v) : [{ t: v }])];
}

type Side = "req" | "res";
/** 글 상자 한 줄: 요청 · 응답 글은 갈래(MsgLine)를, 명령 · 출력 전체는 plain. hit = 이 요청 몫으로 칠한 줄 */
type ViewLine = { text: string; kind: MsgLine["kind"] | "plain"; hit?: boolean };
function lineToks(l: ViewLine, side: Side, json: boolean): Tk[] {
  switch (l.kind) {
    case "start":
      return startToks(l.text, side);
    case "header":
      return headerToks(l.text, side === "req");
    case "body":
      if (json) return jsonToks(l.text, side === "req");
      return side === "req" ? varToks(l.text) : [{ t: l.text }];
    default:
      return [{ t: l.text }];
  }
}
/** 조각을 그리며 찾는 글을 표시한다(조각 경계를 넘는 글은 표시하지 않는다 — 수는 줄 글로 센다) */
function renderToks(toks: readonly Tk[], needle: string): ReactNode[] {
  return toks.map((k, i) => {
    const cls = k.c ? cx(...k.c.map((c) => s[c])) : undefined;
    let body: ReactNode = k.t;
    if (needle) {
      const low = k.t.toLowerCase();
      const parts: ReactNode[] = [];
      let at = 0;
      for (let j = low.indexOf(needle); j >= 0; j = low.indexOf(needle, at)) {
        if (j > at) parts.push(k.t.slice(at, j));
        parts.push(
          <mark key={j} className={s["rqv-mk"]}>
            {k.t.slice(j, j + needle.length)}
          </mark>,
        );
        at = j + needle.length;
      }
      if (parts.length) {
        if (at < k.t.length) parts.push(k.t.slice(at));
        body = parts;
      }
    }
    if (!cls && body === k.t) return k.t;
    return (
      // biome-ignore lint/suspicious/noArrayIndexKey: 한 줄을 쪼갠 조각이라 순서가 곧 정체성
      <span key={i} className={cls}>
        {body}
      </span>
    );
  });
}

const plainLines = (text: string, marks?: readonly boolean[]): ViewLine[] =>
  text.split("\n").map((t, i) => ({ text: t, kind: "plain", hit: marks?.[i] === true }));
const linesText = (lines: readonly ViewLine[]) => lines.map((l) => l.text).join("\n");

/** 칸 하나(요청, 응답)의 보기 갈래: Pretty / Raw / 실행 명령 또는 출력 전체. Pretty, Raw 는 버프슈트와 같은 이름(전 이름 정리 / 원문, 사용자 12/15) */
const TAB_PRETTY = "Pretty";
const TAB_RAW = "Raw";
const TAB_CMD = "실행 명령";
type PaneTab = {
  key: string;
  label: string;
  lines: ViewLine[];
  /** 본문이 JSON 이라 키 · 값을 칠한다 */
  json: boolean;
  /** 이 보기의 한계 글 — 칸 머리엔 두지 않고 (?) 안 첫 줄로(사용자 12/09) */
  note: string;
  /** (?) 안의 자세한 출처 설명 */
  tip?: ReactNode;
};

function scrollToLine(el: HTMLElement | null, i: number) {
  if (!el) return;
  const line = i >= 0 ? el.children.item(i) : null;
  el.scrollTop = line instanceof HTMLElement ? Math.max(0, line.offsetTop - HIT_TOP_GAP) : 0;
}

/**
 * 요청 · 응답 칸: 머리(이름 · 보기 갈래 · 출처 · 복사), 줄 번호 붙은 글 상자, 바닥 찾기. 고른 요청 · 갈래가 바뀌면 칠한 첫 줄로 내리고
 * 복사 안내를 지운다(찾는 글은 그대로 — 요청을 옮겨 가며 같은 글을 찾는다). 복사는 클립보드로 나가는 글이라 가린다(#975)
 */
function MsgPane({
  name,
  side,
  tabs,
  tab,
  onTab,
  resetKey,
}: {
  name: string;
  side: Side;
  tabs: readonly PaneTab[];
  tab: string;
  onTab: (key: string) => void;
  resetKey: string;
}) {
  const cur = tabs.find((t) => t.key === tab) ?? tabs[0];
  const lines = cur?.lines;
  const box = useRef<HTMLPreElement>(null);
  const [q, setQ] = useState("");
  const [at, setAt] = useState(0);
  const [msg, setMsg] = useState("");
  const needle = q.trim().toLowerCase();
  const hits = useMemo(() => {
    const out: number[] = [];
    if (!needle || !lines) return out;
    lines.forEach((l, i) => {
      const low = l.text.toLowerCase();
      for (let k = low.indexOf(needle); k >= 0; k = low.indexOf(needle, k + needle.length)) out.push(i);
    });
    return out;
  }, [lines, needle]);
  const first = lines ? lines.findIndex((l) => l.hit) : -1;
  const shownKey = `${resetKey}:${cur?.key ?? ""}`;
  const [seenKey, setSeenKey] = useState(shownKey);
  if (seenKey !== shownKey) {
    // 고른 요청 · 갈래가 바뀌면 복사 안내 · 찾은 곳 차례를 처음으로
    setSeenKey(shownKey);
    setMsg("");
    setAt(0);
  }
  useEffect(() => {
    // 고른 요청 · 갈래(shownKey)가 바뀌거나 칠한 줄이 정해지면 그 줄로 내린다
    if (shownKey) scrollToLine(box.current, first);
  }, [shownKey, first]);
  const hitAt = hits.length ? (hits[Math.min(at, hits.length - 1)] ?? -1) : -1;
  useEffect(() => {
    if (hitAt >= 0) scrollToLine(box.current, hitAt);
  }, [hitAt]);
  async function copy() {
    if (!lines) return;
    try {
      await navigator.clipboard.writeText(maskForCopy(linesText(lines)));
      setMsg("복사했습니다.");
    } catch (error) {
      console.warn("요청 보기 복사 실패", error);
      setMsg("복사 권한을 확인하지 못했습니다.");
    }
  }
  return (
    <section className={s["rqv-pane"]} aria-label={name}>
      <div className={cx(s["rqv-ph"], s.tipline)}>
        <b>{name}</b>
        {tabs.length > 1 ? (
          // biome-ignore lint/a11y/useSemanticElements: 보기 갈래를 켜고 끄는 버튼 묶음 (fieldset 은 폼 입력 묶음이라 맞지 않음)
          <div className={s["rqv-tabs"]} role="group" aria-label={`${name} 보기`}>
            {tabs.map((t) => (
              <button key={t.key} type="button" aria-pressed={t.key === cur?.key} onClick={() => onTab(t.key)}>
                {t.label}
              </button>
            ))}
          </div>
        ) : null}
        {cur && (cur.note || cur.tip) ? (
          <HelpTip label={`${name} 글은 어디서 왔나`}>
            {cur.note ? (
              <>
                <b>
                  이 {name}: {cur.note}
                </b>
                {cur.tip ? <br /> : null}
              </>
            ) : null}
            {cur.tip}
          </HelpTip>
        ) : null}
        <span className={s["rqv-pa"]}>
          {msg ? <span role="status">{msg}</span> : null}
          <button className={cx(s.btn, s.sm)} type="button" onClick={() => void copy()} disabled={!lines}>
            복사
          </button>
        </span>
      </div>
      <pre ref={box} className={cx(s.code, s["rqv-code"])}>
        {(lines ?? []).map((l, i) => (
          // biome-ignore lint/suspicious/noArrayIndexKey: 고정 글을 줄로 나눈 것이라 순서가 곧 정체성
          <span key={i} className={cx(s["rqv-l"], l.hit && s["rqv-hit"], i === hitAt && s["rqv-cur"])}>
            {l.text ? renderToks(lineToks(l, side, cur?.json === true), needle) : " "}
          </span>
        ))}
      </pre>
      <div className={s["rqv-pf"]}>
        <input
          className={s["rqv-find"]}
          type="search"
          value={q}
          placeholder="찾기"
          aria-label={`${name}에서 찾기`}
          onChange={(e) => {
            setQ(e.target.value);
            setAt(0);
          }}
          onKeyDown={(e) => {
            if (e.key !== "Enter" || !hits.length) return;
            e.preventDefault();
            setAt((a) => (Math.min(a, hits.length - 1) + (e.shiftKey ? hits.length - 1 : 1)) % hits.length);
          }}
        />
        <span className={s.help} aria-live="polite">
          {needle ? `${hits.length ? Math.min(at, hits.length - 1) + 1 : 0} / ${hits.length}` : ""}
        </span>
      </div>
    </section>
  );
}

/** 요청 글 출처 설명((?) 안) */
const REQUEST_TIP = (
  <>
    E②는 요청 헤더 / 본문을 저장하지 않아요. 모델이 보낸 명령의 curl 을 메서드 / 경로로 이어 다시 그렸어요(같은 경로가
    여럿이면 보낸 순서대로 — 추정). 경로는 전송 기록의 실제 경로예요. curl 이 스스로 붙이는 헤더(User-Agent / Accept
    등)는 명령에 없어 빠져 있고, 값을 모르는 변수($TOKEN 등)는 이름 그대로 둬요.
  </>
);
/** 응답 글 출처 설명((?) 안) */
const RESPONSE_TIP = (
  <>
    E②는 응답 본문을 저장하지 않아요. 받은 출력에서 이 요청 앞 echo 구분 줄 다음부터 다음 구분 줄 앞까지 잘랐어요(추정).
    상태 코드는 전송 기록 값이고, 헤더는 curl -i 로 출력에 찍혔을 때만 보여요.
  </>
);

/** 응답 (?) 첫 줄: 이 요청 몫의 한계(넘겨받은 명령 · 섞임 · 파일로 받음 · 잘림) — 출처 · 헤더 없음은 (?) 설명이 말한다 */
function cutNote(cut: ResponseCut, truncated: boolean): string {
  return [
    cut.pipe.length ? `${cut.pipe.join(" / ")} 거침` : "",
    cut.shared > 1 ? `요청 ${cut.shared}개 출력 섞임` : "",
    cut.body === null ? "본문은 파일로 받음" : "",
    truncated ? "잘림" : "",
  ]
    .filter(Boolean)
    .join(" / ");
}

function RequestViewer({
  host,
  task,
  entry,
  reqs,
  calls,
  shot,
  onClose,
}: {
  host: HTMLElement;
  task: string;
  entry: RemediationEntry;
  reqs: readonly FindingRequest[];
  calls: readonly ToolCall[] | null;
  shot: (step: ReproductionStep) => ReactNode;
  onClose: () => void;
}) {
  const [sel, setSel] = useState(0);
  const [reqTab, setReqTab] = useState("pretty");
  const [resTab, setResTab] = useState("pretty");
  const details = useRequestDetails(task, reqs);
  const shown = useMemo(() => reqs.map((r) => shownOf(r, details.get(r.step.id))), [reqs, details]);
  const names = useMemo(() => callNamesOf(reqs), [reqs]);
  const reads = useMemo(() => (calls ?? []).map(callReadOf), [calls]);
  const pairs = useMemo(
    () =>
      pairCurls(
        reqs,
        shown.map((x) => x.path),
        reads,
      ),
    [reqs, shown, reads],
  );
  const titleId = useId();
  const dialog = useRef<HTMLDivElement>(null);
  const list = useRef<HTMLElement>(null);
  const scrim = useRef<HTMLDivElement>(null);
  const closeRef = useRef(onClose);
  closeRef.current = onClose;
  useEffect(() => {
    // 열면 고른 줄에 초점. Esc 는 문서 맨 앞(capture)에서 받아 창만 닫는다 — 작업대 전역 Esc(상세 서랍 닫기)까지 가지 않게.
    // 열린 (?) 메모에서 누른 Esc 는 메모만 닫는다
    list.current?.querySelector<HTMLElement>('[aria-current="true"]')?.focus();
    const onKey = (e: globalThis.KeyboardEvent) => {
      if (e.key !== "Escape") return;
      if (e.target instanceof Element && e.target.closest('[aria-expanded="true"]')) return;
      e.stopPropagation();
      e.preventDefault();
      closeRef.current();
    };
    const onScrim = () => closeRef.current();
    const sc = scrim.current;
    document.addEventListener("keydown", onKey, true);
    sc?.addEventListener("click", onScrim);
    return () => {
      document.removeEventListener("keydown", onKey, true);
      sc?.removeEventListener("click", onScrim);
    };
  }, []);
  const r = reqs[sel];
  const sh = shown[sel];
  const pair = pairs[sel];
  const call = r && calls && r.callIndex >= 0 ? calls[r.callIndex] : undefined;
  const read = r && r.callIndex >= 0 ? reads[r.callIndex] : undefined;
  const curl = read && pair && pair.curl >= 0 ? read.shell.curls[pair.curl] : undefined;
  const path = sh?.path ?? "";
  const status = sh?.status ?? null;
  const siblings = useMemo(
    () => (r ? shown.filter((_, i) => reqs[i]?.callIndex === r.callIndex).map((x) => x.path) : []),
    [shown, reqs, r],
  );
  const reqTabs = useMemo((): PaneTab[] => {
    if (!call || !r) return [];
    const cmd = call.command.split("\n");
    const marks = curl
      ? cmd.map((_, i) => i >= curl.line && i <= curl.endLine)
      : markedLines(cmd, path, siblings, false);
    const whole: PaneTab = {
      key: "cmd",
      label: TAB_CMD,
      lines: plainLines(call.command, marks),
      json: false,
      note: curl ? "" : "명령에서 찾지 못해 명령 전체",
    };
    if (!curl) return [whole];
    const msg = requestMsgOf(curl, r.step.method, path);
    const json = msg.body !== null && prettyOutput(msg.body).json;
    const base = { json, note: "", tip: REQUEST_TIP };
    return [
      { ...base, key: "pretty", label: TAB_PRETTY, lines: requestLines(msg, true) },
      { ...base, key: "raw", label: TAB_RAW, lines: requestLines(msg, false) },
      whole,
    ];
  }, [call, r, curl, path, siblings]);
  const resTabs = useMemo((): PaneTab[] => {
    if (!call || !r) return [];
    const cut = read && pair && pair.curl >= 0 ? responseCutOf(read, pair.curl, pair.occ) : null;
    const out = call.output.replace(/\r(?=\n|$)/g, "");
    const outLines = out.split("\n");
    let marks: readonly boolean[] = outLines.map((_, i) => !!cut && i >= cut.start && i < cut.end);
    let note = call.truncated ? "잘림" : "";
    if (!cut) {
      // 출력에 안 찍힌 요청(변수 · 파일로 받음)이면 칠하지 않고, 짝을 못 찾았으면 그 경로가 나오는 줄을 칠한다
      marks = curl ? [] : markedLines(outLines, path, siblings, true);
      note = curl
        ? "출력에 찍히지 않음(변수 / 파일로 받음)"
        : [note, "이 요청 몫을 찾지 못함"].filter(Boolean).join(" / ");
    }
    const whole: PaneTab = { key: "out", label: "출력 전체", lines: plainLines(out, marks), json: false, note };
    if (!cut) return [whole];
    const json = cut.body !== null && prettyOutput(cut.body).json;
    const base = { note: cutNote(cut, call.truncated), tip: RESPONSE_TIP };
    return [
      { ...base, key: "pretty", label: TAB_PRETTY, lines: responseLines(cut, status, true), json },
      { ...base, key: "raw", label: TAB_RAW, lines: plainLines(cut.raw), json: false },
      whole,
    ];
  }, [call, r, read, pair, curl, path, siblings, status]);
  // 창 안에서만 Tab 이 돈다(창 뒤 화면으로 초점이 빠지지 않게)
  function onKey(e: KeyboardEvent<HTMLDivElement>) {
    if (e.key !== "Tab" || !dialog.current) return;
    const f = [...dialog.current.querySelectorAll<HTMLElement>(FOCUSABLE)];
    const head = f[0];
    const tail = f[f.length - 1];
    if (!head || !tail) return;
    if (e.shiftKey && document.activeElement === head) {
      e.preventDefault();
      tail.focus();
    } else if (!e.shiftKey && document.activeElement === tail) {
      e.preventDefault();
      head.focus();
    }
  }
  // ↑ ↓ 로 표 줄을 옮긴다
  function onListKey(e: KeyboardEvent<HTMLElement>) {
    const d = LIST_KEYS[e.key] ?? 0;
    if (!d || !list.current) return;
    const btns = [...list.current.querySelectorAll<HTMLButtonElement>("button[data-i]")];
    const at = btns.findIndex((b) => b.getAttribute("aria-current") === "true");
    const to = btns[Math.min(btns.length - 1, Math.max(0, at + d))];
    if (!to) return;
    e.preventDefault();
    to.focus();
    to.scrollIntoView?.({ block: "nearest" });
    setSel(Number(to.dataset.i));
  }
  if (!r || !sh) return null;
  const title = stepTitleOf(r.step);
  const prereq = r.step.prerequisites && !UNKNOWN_PREREQ.test(r.step.prerequisites) ? r.step.prerequisites : null;
  const resetKey = String(sel);
  let lower: ReactNode;
  if (reqTabs.length)
    lower = (
      <>
        <MsgPane name="요청" side="req" tabs={reqTabs} tab={reqTab} onTab={setReqTab} resetKey={resetKey} />
        <MsgPane name="응답" side="res" tabs={resTabs} tab={resTab} onTab={setResTab} resetKey={resetKey} />
      </>
    );
  else if (entry.evidence)
    lower = (
      <MsgPane
        name="저장된 증거"
        side="res"
        tabs={[
          {
            key: "evidence",
            label: TAB_RAW,
            lines: plainLines(entry.evidence),
            json: false,
            note: "보낸 명령을 찾지 못해 저장된 글 그대로",
          },
        ]}
        tab="evidence"
        onTab={() => undefined}
        resetKey={resetKey}
      />
    );
  else lower = <p className={cx(s.help, s["rqv-none"])}>저장된 명령 / 응답이 없어요.</p>;
  return createPortal(
    <>
      <div ref={scrim} className={s["rqv-scrim"]} aria-hidden="true" />
      <div ref={dialog} className={s.rqv} role="dialog" aria-modal="true" aria-labelledby={titleId} onKeyDown={onKey}>
        <header className={s["rqv-h"]}>
          <h2 id={titleId}>요청 보기</h2>
          <span className={cx(s.help, s["rqv-t"])} title={entry.title}>
            {entry.title}
          </span>
          <button className={cx(s.btn, s.sm)} type="button" onClick={onClose} aria-label="닫기">
            ✕
          </button>
        </header>
        <div className={s["rqv-tbl"]}>
          <div className={cx(s["rqv-tr"], s["rqv-th"])} aria-hidden="true">
            <span>#</span>
            <span>호출</span>
            <span>호스트</span>
            <span>메서드</span>
            <span>경로</span>
            <span>상태</span>
            <span>형식</span>
            <span>인증</span>
            <span>시간</span>
          </div>
          <nav ref={list} aria-label={`요청 ${reqs.length}개`} onKeyDown={onListKey}>
            {reqs.map((q, i) => {
              const x = shown[i];
              if (!x) return null;
              const p = pairs[i];
              const c = p && p.curl >= 0 ? reads[q.callIndex]?.shell.curls[p.curl] : undefined;
              const pq = pathQueryOf(x.path, c?.query ?? "");
              return (
                <button
                  key={q.step.id}
                  type="button"
                  data-i={i}
                  className={cx(s["rqv-tr"], s["rqv-row"])}
                  aria-current={i === sel ? "true" : undefined}
                  tabIndex={i === sel ? 0 : -1}
                  onClick={() => setSel(i)}
                >
                  <span className={s["rq-n"]}>{q.step.number}</span>
                  <span className={s["rqv-cell"]}>{names.get(q.callIndex)}</span>
                  <span className={s["rqv-cell"]} title={c?.host}>
                    {c?.host ?? "—"}
                  </span>
                  <span className={cx(s.m, s[q.step.method])}>{q.step.method}</span>
                  <span className={cx(s.p, s["rqv-cell"])} title={`${pq.path}${pq.query}` || undefined}>
                    <PathText p={pq.path} />
                    {pq.query ? <span className={s["rqv-dim"]}>{pq.query}</span> : null}
                  </span>
                  <ResultMark word={x.word} />
                  <span className={s["rqv-cell"]}>{q.traits?.media ? MEDIA_TEXT[q.traits.media] : "—"}</span>
                  <span className={s["rqv-cell"]}>{q.traits?.auth ? AUTH_TEXT[q.traits.auth] : "—"}</span>
                  <span className={cx(s["rqv-cell"], s["rqv-dim"])}>{x.clock || "—"}</span>
                </button>
              );
            })}
          </nav>
        </div>
        <div className={s["rqv-lo"]}>
          {lower}
          <aside className={s["rqv-ins"]} aria-label="자세히">
            <h3>전송 기록</h3>
            <dl>
              {sh.facts.map(([k, v]) => (
                <div key={k}>
                  <dt>{k}</dt>
                  <dd>{v}</dd>
                </div>
              ))}
              {/* 시간 줄은 뺐다(사용자 12/15) — 위 표의 시간 칸에 있다 */}
            </dl>
            {title || prereq || !r.obs || r.step.truncated ? (
              <>
                <h3>단계</h3>
                {title ? <p>{title}</p> : null}
                {prereq ? <p className={s.help}>사전 조건: {prereq}</p> : null}
                {r.obs ? null : <p className={s.help}>{observationText(r.step.observation ?? "")}</p>}
                {r.step.truncated ? <p role="status">이 단계의 관측이 잘렸습니다.</p> : null}
              </>
            ) : null}
            {QUIET_CAPTURE.has(r.step.capture.status) ? null : shot(r.step)}
          </aside>
        </div>
      </div>
    </>,
    host,
  );
}

/** 오른쪽 패널 · 상세 페이지의 요청 요약(요청 수 · 결과별 수) + [요청 보기]. 요청 표 · 요청 · 응답 글은 창에서 본다 */
export function FindingRequests({
  task,
  entry,
  shot,
}: {
  task: string;
  entry: RemediationEntry;
  shot: (step: ReproductionStep) => ReactNode;
}) {
  const calls = useMemo(() => (entry.evidence ? toolCallsOf(entry.evidence) : null), [entry.evidence]);
  const reqs = useMemo(() => findingRequestsOf(entry, calls), [entry, calls]);
  const tally = useMemo(() => resultTally(reqs), [reqs]);
  const [host, setHost] = useState<HTMLElement | null>(null);
  const opener = useRef<HTMLButtonElement>(null);
  function open() {
    // 창은 화면 모드 · 강조색 변수가 있는 작업대 뿌리 안에 그린다(AccountMenu 와 같음)
    setHost(opener.current?.closest<HTMLElement>("[data-wb-root]") ?? document.body);
  }
  function close() {
    setHost(null);
    opener.current?.focus();
  }
  if (!reqs.length) return null;
  return (
    <section className={s["rq-sum"]} aria-label="요청 요약">
      {/* 호출 수('호출 3번')는 뺐다(사용자 12/15 시연 영상) — 호출별로는 [요청 보기] 표의 호출 칸에서 본다 */}
      <b>요청 {reqs.length}개</b>
      <ul className={s["rq-tally"]} aria-label="결과별 수">
        {tally.map((t) => (
          <li key={t.word}>
            <ResultMark word={t.word} />
            <span className={s["rq-tn"]}>{t.n}</span>
          </li>
        ))}
      </ul>
      <button ref={opener} className={cx(s.btn, s.sm, s["rq-open"])} type="button" onClick={open}>
        요청 보기
      </button>
      {host ? (
        <RequestViewer host={host} task={task} entry={entry} reqs={reqs} calls={calls} shot={shot} onClose={close} />
      ) : null}
    </section>
  );
}
