"use client";

import { type ReactNode, useEffect, useRef, useState } from "react";

import Image from "next/image";

import { ApiError, apiFetchBlob } from "@/lib/diagnosis/api";
import { diagnosticOutcome, diagnosticOutcomeLabels } from "@/lib/diagnosis/diagnostic-results";
import { DIAGNOSTIC_CAPTURE_LIMITS, type RemediationEntry, type ReproductionStep } from "@/lib/diagnosis/remediation";
import { entrySeverityLabel } from "@/lib/diagnosis/severity";

import { cx } from "../../lib/cx";
import { type BusinessRuleReview, fetchBusinessRuleReviews, reviewUnsupported } from "../../live/businessRuleReview";
import { maskForCopy, renderedCopyText } from "../../live/copyMask";
import { stepTitleOf } from "../../live/findingRequests";
import { Markdown } from "../../ui/Markdown";
import { HelpTip, Isec } from "../../ui/parts";
import s from "../../workbench.module.css";
import { FindingRequests } from "./FindingRequests";

const captureStatusLabels: Record<ReproductionStep["capture"]["status"], string> = {
  captured: "확보",
  not_captured: "미확보",
  not_supported: "캡처 미지원 또는 승인 없음",
  failed: "캡처 실패",
  storage_unavailable: "캡처 저장소 사용 불가",
  capacity_omitted: "용량 초과로 생략",
  binding_invalid: "현재 결속·이미지 검증 실패",
};

function StoredScreenshot({ task, entry, step }: { task: string; entry: string; step: ReproductionStep }) {
  const [url, setUrl] = useState("");
  const [message, setMessage] = useState("");
  const [busy, setBusy] = useState(false);
  const control = useRef<AbortController | null>(null);
  const objectURL = useRef("");
  useEffect(
    () => () => {
      control.current?.abort();
      if (objectURL.current) URL.revokeObjectURL(objectURL.current);
    },
    [],
  );
  async function load() {
    if (busy || url || !step.capture.digest) return;
    const controller = new AbortController();
    control.current = controller;
    setBusy(true);
    setMessage("");
    try {
      const q = new URLSearchParams({ task, audience: "internal", entry, step: step.id, digest: step.capture.digest });
      const blob = await apiFetchBlob(
        `/api/report/diagnostic/image?${q}`,
        {
          signal: controller.signal,
          cache: "no-store",
          redirect: "error",
        },
        "image/png",
      );
      if (blob.type !== "image/png" || blob.size > DIAGNOSTIC_CAPTURE_LIMITS.pngBytes) throw Error("invalid_image");
      const bytes = await blob.arrayBuffer();
      const digest = await crypto.subtle.digest("SHA-256", bytes);
      const hex = Array.from(new Uint8Array(digest), (n) => n.toString(16).padStart(2, "0")).join("");
      if (hex !== step.capture.digest) throw Error("image_digest_mismatch");
      if (controller.signal.aborted) return;
      objectURL.current = URL.createObjectURL(blob);
      setUrl(objectURL.current);
    } catch (error) {
      if (!controller.signal.aborted)
        setMessage(
          error instanceof ApiError && (error.status === 404 || error.status === 409)
            ? "현재 회차에서 이미지를 찾지 못했습니다. 현재 증거 버전을 다시 조회하세요."
            : "현재 증거·권한·이미지 무결성을 확인하지 못했습니다. 이미지 사용을 중지했습니다.",
        );
    } finally {
      if (!controller.signal.aborted) setBusy(false);
    }
  }
  if (step.capture.status !== "captured")
    return (
      <p className={s.help}>
        스크린샷 미확보 — 저장된 요청 시도와 관찰 기록을 확인하세요 · 상태{" "}
        {captureStatusLabels[step.capture.status] ?? "상태 미확인"}
      </p>
    );
  return (
    <figure>
      {url ? (
        <Image
          unoptimized
          width={step.capture.width ?? 1}
          height={step.capture.height ?? 1}
          src={url}
          alt={`요청 ${step.number} 실행 당시의 비민감 영역 캡처`}
          style={{ maxWidth: "100%", height: "auto" }}
        />
      ) : (
        <button className={s.btn} type="button" onClick={() => void load()} disabled={busy}>
          {busy ? "이미지 검증 중…" : "검증된 증적 이미지 보기"}
        </button>
      )}
      <figcaption className={s.help}>
        {step.capture.captured_at} · SHA256 {step.capture.digest}
      </figcaption>
      {message ? <p role="alert">{message}</p> : null}
    </figure>
  );
}

// 판정·재현·조치·프롬프트는 같은 저장 항목만 사용한다. 이 화면은 대상이나 모델을 호출하지 않는다.
/**
 * 실행 단계 제목: '요청 n'(사용자 11/20 — 'Step 1. 저장된 실행 관찰 1'은 번호가 두 번이고 말이 어색했다). 서버 기본 제목이 아니면
 * '요청 n · 제목'. 화면 칸 · PoC 복사가 같이 쓴다.
 */
export function stepHeading(step: Pick<ReproductionStep, "number" | "title">): string {
  const title = stepTitleOf(step);
  return title ? `요청 ${step.number} · ${title}` : `요청 ${step.number}`;
}

/**
 * 상세 보기 '증거 / PoC' 칸의 복사 글 (사용자 11/18 'PoC 복사'): 화면 그 칸에 보이는 것과 같은 내용 — 제목 · 위험도 · 판정 ·
 * ID, 실행 단계(메서드 · 경로 · 사전 조건 · 관찰), 저장된 요청 · 응답 증거와 잘림 안내. 화면처럼 가리지 않은 글이고(DLP
 * 폐기), 스크린샷 버튼 · 안내 글은 넣지 않는다. 실행하지 않은 단계는 만들지 않는다(절대규칙 5).
 */
export function pocCopyText(entry: RemediationEntry): string {
  const outcome = diagnosticOutcome(entry);
  const out = [
    `${outcome === "confirmed" ? "PoC" : "저장된 근거"} — ${entry.title || entry.entry_id}`,
    `[${entrySeverityLabel(entry)} · ${diagnosticOutcomeLabels[outcome]}] ID ${entry.entry_id}`,
    "",
  ];
  if (outcome !== "confirmed") out.push("이 기록은 취약점 확정이 아닙니다.", "");
  if (entry.source_load_failed)
    out.push("근거 불러오기 실패. 현재 결속을 확인할 수 없어 재현 단계를 제공하지 않습니다.", "");
  else if (entry.steps?.length) {
    for (const st of entry.steps) {
      out.push(stepHeading(st), `${st.method} ${st.path || "비민감 경로 미기록"}`);
      if (st.prerequisites) out.push(`사전 조건: ${st.prerequisites}`);
      if (st.observation) out.push(`관찰: ${st.observation}`);
      if (st.truncated) out.push("이 단계의 관측이 잘렸습니다.");
      out.push("");
    }
    if (entry.steps_truncated) out.push("실행 관측이 잘렸습니다. 전체 재현 절차로 해석하지 마세요.", "");
  } else out.push("구조화된 실제 재현 단계 미확보. 실행하지 않은 절차를 생성하지 않습니다.", "");
  out.push("요청 시도 · 응답 관찰:", entry.evidence || "저장된 증거 본문 없음");
  if (entry.truncated) out.push("", "실제 도구 출력이 잘렸습니다. 완전한 재현 증거가 아닙니다.");
  // 이어 붙인 뒤 한 번 더 가린다(칸 경계에 걸친 값). 클립보드용이라 엔티티 · 역슬래시로 숨긴 키까지 풀어 본다(#709 리뷰)
  return out.join("\n");
}

/**
 * 업무 규칙 검토 칸(#914 인계): 서버가 이 후보에 관찰 · 검토 질문을 줬을 때만 보인다. 관찰을 먼저, 질문은 '확인할 질문(선택)'.
 * '업무 규칙 미확인' 딱지는 서버 status deferred · reason business_rule_unverified 그대로다 — 후보의 검토 상태 · 판정은 바꾸지
 * 않는다(규칙 5). 옛 서버(형식 없음)면 칸을 두지 않고, 그 밖의 실패는 한 줄로 알린다(없음으로 단정하지 않음).
 */
function BusinessRuleReviewBox({ task, entryId }: { task: string; entryId: string }) {
  const key = `${task}:${entryId}`;
  const [got, setGot] = useState<{ key: string; review: BusinessRuleReview | null; failed: boolean } | null>(null);
  useEffect(() => {
    if (!entryId.startsWith("candidate-")) return;
    let live = true;
    fetchBusinessRuleReviews(task)
      .then((m) => {
        if (live) setGot({ key, review: m.get(entryId) ?? null, failed: false });
      })
      .catch((error: unknown) => {
        if (!live) return;
        const unsupported = reviewUnsupported(error);
        if (!unsupported) console.warn("업무 규칙 검토 읽기 실패", error);
        setGot({ key, review: null, failed: !unsupported });
      });
    return () => {
      live = false;
    };
  }, [task, entryId, key]);
  if (got?.key !== key) return null;
  if (got.failed)
    return (
      <Isec>
        <p className={s.help}>업무 규칙 검토를 읽지 못했습니다.</p>
      </Isec>
    );
  if (!got.review) return null;
  return (
    <Isec>
      <section className={s.brr} aria-label="업무 규칙 검토">
        <div className={s["dcard-h"]}>
          <h3>업무 규칙 검토</h3>
          <span className={cx(s.tag, s.ap)}>업무 규칙 미확인</span>
        </div>
        {/* 이름 위 · 글 아래로 쌓는다. 전엔 두 칸 표(.kv — dt · dd 가 바로 아래 자식이어야 함)에 묶음 div 를 넣어, 관찰이
            92px 칸에 끼고 질문이 그 옆 칸으로 가 깨져 보였다(사용자 12/03) */}
        <dl className={s["brr-kv"]}>
          <div>
            <dt>관찰</dt>
            <dd>{got.review.observation}</dd>
          </div>
          <div>
            <dt>확인할 질문(선택)</dt>
            <dd>{got.review.question}</dd>
          </div>
        </dl>
      </section>
    </Isec>
  );
}

/** 요청 단계 몸통: 근거 실패 · 잘림 안내 + 요청 요약([요청 보기]) 또는 단계 없음 안내. 오른쪽 패널의 요청 칸과 상세 페이지가 같이 쓴다 */
function RequestSteps({ task, entry }: { task: string; entry: RemediationEntry }) {
  // 요청 보기 창의 스크린샷 칸: 단계 · 캡처가 바뀌면 새로 그린다(앞 요청의 이미지 · 읽기 상태가 남지 않게)
  const shot = (step: ReproductionStep) => (
    <StoredScreenshot
      key={`${task}:${entry.entry_id}:${step.id}:${step.capture.digest ?? step.capture.status}`}
      task={task}
      entry={entry.entry_id}
      step={step}
    />
  );
  return (
    <>
      {entry.source_load_failed ? (
        <p role="alert">근거 불러오기 실패. 현재 결속을 확인할 수 없어 재현 단계를 제공하지 않습니다.</p>
      ) : null}
      {entry.steps_truncated ? <p role="status">실행 관측이 잘렸습니다. 전체 재현 절차로 해석하지 마세요.</p> : null}
      {entry.steps?.length ? (
        <FindingRequests task={task} entry={entry} shot={shot} />
      ) : (
        <p className={s.help}>구조화된 실제 재현 단계 미확보. 실행하지 않은 절차를 생성하지 않습니다.</p>
      )}
    </>
  );
}

/** 증거 원문: 요청 단계가 없을 때만 칸에 둔다. 단계가 있으면 요청 보기 창이 요청마다 명령 · 응답(또는 원문)을 보인다 */
function EvidenceRaw({ entry }: { entry: RemediationEntry }) {
  if (entry.steps?.length) return null;
  return <pre className={cx(s.code, s.dbox)}>{entry.evidence || "저장된 증거 본문 없음"}</pre>;
}

/**
 * 오른쪽 취약점 상세의 '① 요청 시도 · 응답 관찰' 칸. 부르는 쪽(FindingDetail)이 상태 칸 바로 밑에 둔다(사용자 12/09 — 보낸 요청 ·
 * 받은 응답을 먼저 보게). E②의 요청 시도에는 거부된 미송신 시도도 포함된다. 응답이 없을 수 있으므로 송신·응답 완료를 단정하지 않는다
 */
export function DiagnosticEntryRequests({ task, entry }: { task: string; entry: RemediationEntry }) {
  return (
    <Isec>
      <h3>① 요청 시도 · 응답 관찰</h3>
      <RequestSteps task={task} entry={entry} />
      {entry.steps?.length ? null : (
        <section className={s.dcard} aria-label="증거">
          <div className={s["dcard-h"]}>
            <h4>증거 · 전송 통제 기록</h4>
          </div>
          <EvidenceRaw entry={entry} />
        </section>
      )}
    </Isec>
  );
}

/** 판정은 E③ 근거만 따른다 — AI 분석 글을 확정으로 읽지 않게. 패널은 제목 옆 (?) 안에(사용자 12/09), 상세 보기 페이지는 요약 밑 */
const E3_HELP = "HTTP 성공·AI 주장·정상 종료는 취약점 확정이 아닙니다. 판정은 현재 저장된 E③ 근거만 따릅니다.";

/** 모델 요약을 문장으로 끊는다. 버전 뒤의 마침표는 문장 끝으로 보지 않는다. */
export function summarySentences(text: string): string[] {
  const parts: string[] = [];
  let start = 0;
  for (const boundary of text.matchAll(/\n+|(?<=\.)[ \t]+/g)) {
    const before = text.slice(start, boundary.index).trim();
    if (boundary[0][0] !== "\n") {
      if (!/[가-힣)\]"'’”0-9A-Za-z]\.$/.test(before)) continue;
      // 문장 첫머리의 번호 목록(1. 내용)은 번호만 따로 떼지 않는다.
      if (/^\d{1,2}\.$/.test(before)) continue;
      // 3.11.15 · Python/3.11.15 · v1. 같은 판본 표기는 다음 글과 한 문장으로 둔다.
      const token = /([^\s]+)\.$/.exec(before)?.[1] ?? "";
      if (/^(?:v\d+|\d+(?:\.\d+)+|[^\s]+\/\d+(?:\.\d+)+)$/i.test(token)) continue;
    }
    if (before) parts.push(before);
    start = boundary.index + boundary[0].length;
  }
  const last = text.slice(start).trim();
  if (last) parts.push(last);
  return parts;
}

/**
 * 요약 속 요청 경로(앞 메서드 포함). 낱말 · 한글 · / · : · < · ; · & 바로 뒤의 / 는 경로가 아니다
 * (admin/user · 개발/디버깅 · https:// · </script> · &lt;/…)
 */
const SUMMARY_PATH =
  /(?<![\w가-힣/:<;&])(?:(?:GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS) )?\/[\w\-.~%{}/:@!$&*+,;=?#]*[\w}/]/g;
/**
 * 해석 · 영향 · 정상 동작 설명으로 여는 문장. '이로 인해 B 가 A 의 서적을 읽었다'처럼 본 것을 잇는 말과 '정상적으로 200'은
 * 관찰이라 넣지 않는다(저장본 요약 56건으로 맞춤, 12/09)
 */
const SUMMARY_EXPLAIN =
  /^(이는 |즉[ ,]|따라서 |결과적으로 |공격자[는가] |이를 통해 공격자|정상적인 |정상 동작|정당한 정상|일반적인 )/;

/**
 * AI 분석 패널엔 관찰만 둔다: 둘째 문장부터 보아 해석 · 영향 · 정상 동작 설명으로 여는 첫 문장과 그 뒤를 뺀다(사용자 12/09
 * '이는 부터 밑까지 다'). 첫 문장은 늘 둔다. 전체 글은 상세 보기 페이지 요약 · 내려받는 보고서에 그대로 남는다
 */
export function observedSentences(parts: readonly string[]): string[] {
  const cut = parts.findIndex((p, i) => i > 0 && SUMMARY_EXPLAIN.test(p));
  return cut < 0 ? [...parts] : parts.slice(0, cut);
}

/** 문장 앞 짧은 머리말("예:", "확인된 사용자 목록:") */
const SUMMARY_LABEL = /^([가-힣A-Za-z ]{1,14})\s*[:：]\s+/;

function withPaths(text: string): ReactNode[] {
  const out: ReactNode[] = [];
  let at = 0;
  for (const m of text.matchAll(SUMMARY_PATH)) {
    const i = m.index;
    if (i > at) out.push(text.slice(at, i));
    out.push(<code key={i}>{m[0]}</code>);
    at = i + m[0].length;
  }
  if (at < text.length) out.push(text.slice(at));
  return out;
}

/** 모델이 쓴 글을 문장마다 그린다: 첫 문장만 진하게 · 경로는 고정폭 · 머리말은 굵게(사용자 12/09 — ② AI 분석 · 심각도 근거) */
export function ModelSentences({ parts }: { parts: readonly string[] }) {
  if (!parts.length) return null;
  return (
    <div className={s["ai-sum"]}>
      {parts.map((p, i) => {
        const label = SUMMARY_LABEL.exec(p);
        return (
          // biome-ignore lint/suspicious/noArrayIndexKey: 고정 글을 문장으로 나눈 것이라 순서가 곧 정체성
          <p key={i}>
            {label ? (
              <>
                <b className={s["ai-lb"]}>{label[0].trim()}</b>{" "}
              </>
            ) : null}
            {withPaths(label ? p.slice(label[0].length) : p)}
          </p>
        );
      })}
    </div>
  );
}

/** ② AI 분석 요약: 관찰 문장만(사용자 12/09) */
function AiSummary({ text }: { text: string }) {
  return <ModelSentences parts={observedSentences(summarySentences(text))} />;
}

export function DiagnosticEntrySections({
  task,
  entry,
  layout = "panel",
}: {
  task: string;
  entry: RemediationEntry;
  /** 상세를 다시 읽기. 보안 조치 · AI 프롬프트 생성을 뺀 뒤로 이 부품은 쓰지 않는다(부르는 쪽 모양 유지) */
  onReload: () => void;
  /**
   * panel = 오른쪽 취약점 상세의 업무 규칙 검토 · ② AI 분석. '① 요청 시도 · 응답 관찰'은 DiagnosticEntryRequests 로 따로 그려
   * 부르는 쪽이 상태 칸 바로 밑에 둔다(사용자 12/09).
   * page = 상세 보기 페이지, ARTEX 발견 상세 순서와 이름(요약 · 증거 / PoC · 상세 보고서, 사용자 11/17).
   * 보안 조치 · AI 수정 작업용 프롬프트 칸은 뺐다(사용자 11/19 — AI 가 권고를 비워 두고 생성 버튼을 눌러야만 채워져 빈 칸만
   * 보였다). 서버 API(조치 생성 · 프롬프트 복사)와 내려받기 보고서는 그대로다
   */
  layout?: "panel" | "page";
}) {
  const [reportMsg, setReportMsg] = useState(""),
    [pocMsg, setPocMsg] = useState("");
  const reportBox = useRef<HTMLDivElement>(null);
  // 상세 보고 복사: 원문 Markdown 이 아니라 화면에 그려진 글을 가려서 복사한다. 화면은 가리지 않지만 클립보드는 화면 밖(팀 채팅 ·
  // 이슈)으로 나가므로 가린다(#975 이동찬 P2, 사용자 결정 2026-11-26). 원문을 복사하면 붙여 넣은 곳의 Markdown 이 엔티티(&#112;…)를
  // 다시 풀어 값이 되살아날 수 있어 그려진 글을 블록 · 표 줄 단위로 모아 가린다(renderedCopyText, #677 · #709 리뷰)
  async function copyReport() {
    const box = reportBox.current;
    try {
      // 블록 · 표 줄 단위로 모아 가린다 — 줄바꿈 · 칸 경계로 갈린 값도 잡는다(#975 윤재상 · 이동찬 리뷰)
      await navigator.clipboard.writeText(box ? renderedCopyText(box) : "");
      setReportMsg("상세 보고를 복사했습니다.");
    } catch (error) {
      console.warn("상세 보고 복사 실패", error);
      setReportMsg("복사 권한을 확인하지 못했습니다.");
    }
  }
  async function copyPoc() {
    try {
      // PoC 복사도 클립보드로 나가는 글이라 가린다(#975 이동찬 P2). 화면의 증거 칸은 그대로 보인다
      await navigator.clipboard.writeText(maskForCopy(pocCopyText(entry)));
      setPocMsg("PoC 를 복사했습니다.");
    } catch (error) {
      console.warn("PoC 복사 실패", error);
      setPocMsg("복사 권한을 확인하지 못했습니다.");
    }
  }
  // 두 짜임이 같이 쓰는 조각
  const truncNote = entry.truncated ? (
    <p role="status">실제 도구 출력이 잘렸습니다. 완전한 재현 증거가 아닙니다.</p>
  ) : null;
  const e3Help = <p className={s.help}>{E3_HELP}</p>;
  const reportCopy = (
    <button className={cx(s.btn, s.sm)} type="button" onClick={() => void copyReport()}>
      복사
    </button>
  );
  if (layout === "page")
    // ARTEX 발견 상세 페이지 순서(요약 → 증거 / PoC → 상세 보고서). ARTEX 의 재검증 · 연결된 트래픽 · 경로도는 제품 서버에
    // 그 기능 · API 가 없어 빈 칸으로 두지 않는다
    return (
      <>
        <Isec>
          <h3>요약</h3>
          <p>{entry.summary}</p>
          {truncNote}
          {e3Help}
        </Isec>
        <BusinessRuleReviewBox task={task} entryId={entry.entry_id} />
        <Isec>
          <h3>증거 / PoC</h3>
          <p className={s.help}>
            E②에 기록된 요청 시도와 응답 관찰입니다. 전송되지 않았거나 응답이 없는 시도도 포함될 수 있습니다.
          </p>
          <RequestSteps task={task} entry={entry} />
          <EvidenceRaw entry={entry} />
          {/* 칸 맨 밑: 이 칸 내용(단계 · 요청 · 응답 증거)을 글로 복사 (사용자 11/18) */}
          <div className={s["poc-a"]}>
            <button className={cx(s.btn, s.sm)} type="button" onClick={() => void copyPoc()}>
              PoC 복사
            </button>
            {pocMsg ? <span role="status">{pocMsg}</span> : null}
          </div>
        </Isec>
        <Isec>
          <section aria-label="상세 보고">
            <div className={s["dcard-h"]}>
              <h3>상세 보고서</h3>
              {entry.report ? reportCopy : null}
            </div>
            {entry.report ? (
              <div ref={reportBox}>
                <Markdown text={entry.report} />
              </div>
            ) : (
              <p className={s.help}>저장된 상세 보고가 없습니다.</p>
            )}
            {reportMsg ? <p role="status">{reportMsg}</p> : null}
          </section>
        </Isec>
      </>
    );

  return (
    <>
      {/* ARTEX 발견 상세처럼(사용자 11/17): 판정 · 유형 · 위험도 · 시각은 위 상태 칸이 말하고, 상세 보고(Markdown) · 증거는
          칸 안 카드로 펼쳐 두되 높이를 묶은 상자에서 스크롤한다. 검증 방식 · 실행 · 증거 버전 · 단계별 호출/근거 ID · digest
          같은 기록 값('기술 정보')은 보는 사람에게 필요 없어 뺐다(사용자 11/19) — HTML · Word 보고서(내려받기)에는 남는다 */}
      {/* 업무 규칙 검토(#914): 사람이 확인할 일이라 맨 위에 둔다. 서버가 준 후보에만 */}
      <BusinessRuleReviewBox task={task} entryId={entry.entry_id} />
      {/* 권한 정책 확인은 운영자가 후보를 골라 재현 검증을 요청한 뒤에만 '선택 검증' 칸 안에서 묻는다(selected-access-review §6) */}
      <Isec>
        {/* AI(엔진)가 쓴 요약 · 상세 보고라 '판정'으로 읽히지 않게 이름을 AI 분석으로(사용자 11/19) — 판정은 상태 칸 딱지 */}
        <div className={cx(s["ai-h"], s.tipline)}>
          <h3>② AI 분석</h3>
          <HelpTip label="AI 분석 설명">{E3_HELP}</HelpTip>
        </div>
        <AiSummary text={entry.summary} />
        {entry.report ? (
          <section className={s.dcard} aria-label="상세 보고">
            <div className={s["dcard-h"]}>
              <h4>상세 보고</h4>
              {reportCopy}
            </div>
            <div className={s.dbox} ref={reportBox}>
              <Markdown text={entry.report} />
            </div>
            {reportMsg ? <p role="status">{reportMsg}</p> : null}
          </section>
        ) : null}
        {truncNote}
      </Isec>
    </>
  );
}
