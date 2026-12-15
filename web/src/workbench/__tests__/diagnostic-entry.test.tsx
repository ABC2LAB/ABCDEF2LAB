import "@testing-library/jest-dom/vitest";

import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import { ApiError, apiFetchBlob } from "@/lib/diagnosis/api";
import {
  generateRemediation,
  type RemediationBundle,
  type RemediationEntry,
  readCopyPrompt,
} from "@/lib/diagnosis/remediation";

import { clockOf } from "../live/map";
import {
  DiagnosticEntryRequests,
  DiagnosticEntrySections,
  observedSentences,
  pocCopyText,
  stepHeading,
  summarySentences,
  withoutNormalNote,
} from "../views/live/DiagnosticEntrySections";
import s from "../workbench.module.css";
import { MARKUP_HIDDEN_SECRETS } from "./mask-fixtures";
import { readFileSync } from "node:fs";
import { join } from "node:path";

vi.mock("@/lib/diagnosis/api", async (original) => ({
  ...(await original<typeof import("@/lib/diagnosis/api")>()),
  apiFetchBlob: vi.fn(),
}));
vi.mock("@/lib/diagnosis/remediation", async (original) => ({
  ...(await original<typeof import("@/lib/diagnosis/remediation")>()),
  generateRemediation: vi.fn(),
  readCopyPrompt: vi.fn(),
}));
const bundle: RemediationBundle = {
  finding_id: "finding-1",
  input_digest: "saved-input",
  source_digest: "source",
  evidence_version: "1",
  report_version: "report",
  remediation_version: "remediation-v6",
  ai_prompt: "Analyze the customer repository, apply a minimal authorization fix, and run security regression tests.",
  technologies: [],
  security_condition: ["서버 인가 검사"],
  immediate_mitigation: [],
  root_fix: [],
  configuration: [],
  code_example: [],
  assumptions: [],
  verification: ["정상 조회 보존"],
  residual_risk: [],
};
function fixture(): RemediationEntry {
  return {
    entry_id: "finding-1",
    title: "저장된 E③ 항목",
    outcome: "confirmed",
    status: "pending",
    verification: "e3_structured",
    evidence_digest: "a".repeat(64),
    report_version: "report",
    run: "run-a",
    intent_id: 1,
    observed_at: "2026-11-11T00:00:00Z",
    evidence_version: 1,
    source_digest: "source",
    summary: "시험 자원 교차 접근",
    evidence: "stored receipt",
    report: "",
    remediation: "확인된 인가 조건을 검사하세요.",
    available: true,
    unavailable_reason: "",
    record: { id: 7, entry_id: "finding-1", stale: false, bundle },
    steps: [
      {
        task_id: 42,
        entry_id: "finding-1",
        id: `step-${"b".repeat(24)}`,
        number: 1,
        title: "저장된 실행 관찰 1",
        source_step_id: "owner-read",
        run_ref: "run-a",
        call_ref: "",
        evidence_ref: "owner-proof",
        evidence_version: 1,
        evidence_digest: "a".repeat(64),
        binding_digest: "b".repeat(64),
        observed_at: "2026-11-11T00:00:00Z",
        method: "GET",
        path: "",
        prerequisites: "등록된 시험 자원",
        observation: "등록된 계정의 실제 조회",
        truncated: false,
        capture: { status: "not_captured" },
      },
    ],
  };
}
const copy = vi.fn();
beforeEach(() => {
  Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText: copy } });
});
afterEach(() => {
  cleanup();
  vi.resetAllMocks();
  vi.unstubAllGlobals();
  Reflect.deleteProperty(URL, "createObjectURL");
});
/** 오른쪽 패널(FindingDetail)처럼: 요청 칸(상태 칸 바로 밑에 따로 그림, 사용자 12/09) + 나머지 칸 */
const renderPanel = (entry: RemediationEntry) =>
  render(
    <>
      <DiagnosticEntryRequests task="42" entry={entry} />
      <DiagnosticEntrySections task="42" entry={entry} onReload={vi.fn()} />
    </>,
  );
it("shows two sections in order and never offers remediation generation or prompt copy (사용자 11/19)", () => {
  const e = fixture();
  renderPanel(e);
  expect(screen.getAllByRole("heading", { level: 3 }).map((x) => x.textContent?.[0])).toEqual(["①", "②"]);
  // 검증 방식 · 실행 · 단계별 근거 ID 같은 기록 값('기술 정보')은 화면에 두지 않는다(사용자 11/19 — 내부 사본에 남음)
  expect(screen.queryByText("기술 정보")).toBeNull();
  expect(screen.queryByText(/e3_structured|owner-proof/)).toBeNull();
  // 요청은 요약(요청 수)과 [요청 보기]만 — 요청 줄, 캡처 안내는 창에서(사용자 12/09 요청 보기)
  expect(screen.getByRole("region", { name: "요청 요약" })).toHaveTextContent(/요청 1개/);
  expect(screen.getByRole("button", { name: "요청 보기" })).toBeVisible();
  expect(screen.queryByText(/스크린샷 미확보/)).toBeNull();
  expect(screen.queryByRole("dialog")).toBeNull();
  // 보안 조치 · AI 수정 작업용 프롬프트 칸은 뺐다 — 저장 조치(bundle)가 있어도 보이거나 만들거나 복사하지 않는다
  expect(screen.queryByRole("heading", { name: /보안 조치|AI 수정 작업용 프롬프트/ })).toBeNull();
  expect(screen.queryByText(/자세한 조치|조치 \/ 프롬프트/)).toBeNull();
  expect(screen.queryByRole("button", { name: /AI 수정 프롬프트 복사|생성\/저장|전체 프롬프트/ })).toBeNull();
  expect(readCopyPrompt).not.toHaveBeenCalled();
  expect(generateRemediation).not.toHaveBeenCalled();
  expect(apiFetchBlob).not.toHaveBeenCalled();
});
it("fetches images only on explicit view and rejects a mismatched image hash", async () => {
  const e = fixture();
  if (!e.steps?.[0]) throw Error("missing fixture step");
  e.steps[0].capture = {
    status: "captured",
    digest: "c".repeat(64),
    ref: `shot-${"b".repeat(24)}`,
    captured_at: "2026-11-11T00:00:00Z",
    width: 4,
    height: 4,
  };
  const digest = vi.fn().mockResolvedValue(new Uint8Array(32).buffer);
  vi.stubGlobal("crypto", { subtle: { digest } });
  const create = vi.fn(() => "blob:owned-capture");
  Object.defineProperty(URL, "createObjectURL", { configurable: true, value: create });
  const png = new Blob([new Uint8Array([137, 80, 78, 71])], { type: "image/png" });
  Object.defineProperty(png, "arrayBuffer", { value: async () => new Uint8Array([137, 80, 78, 71]).buffer });
  vi.mocked(apiFetchBlob).mockResolvedValue(png);
  renderPanel(e);
  fireEvent.click(screen.getByRole("button", { name: "요청 보기" }));
  expect(apiFetchBlob).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: "검증된 증적 이미지 보기" }));
  await screen.findByRole("alert");
  expect(digest).toHaveBeenCalledOnce();
  expect(create).not.toHaveBeenCalled();
  expect(screen.queryByRole("img")).not.toBeInTheDocument();
});

it("summarySentences: 한글 · 닫는 괄호 · 따옴표 뒤 마침표와 줄바꿈에서만 끊는다 — 3.11.15 · v1. 은 그대로 (사용자 12/09)", () => {
  expect(
    summarySentences(
      "GET /users/v1/_debug 엔드포인트는 인증이 필요 없다. Werkzeug/2.2.3 Python/3.11.15 를 쓴다. 예: 'a'를 읽었다(관리자).\n정상적인 설명: 없음",
    ),
  ).toEqual([
    "GET /users/v1/_debug 엔드포인트는 인증이 필요 없다.",
    "Werkzeug/2.2.3 Python/3.11.15 를 쓴다.",
    "예: 'a'를 읽었다(관리자).",
    "정상적인 설명: 없음",
  ]);
  expect(summarySentences("v1. 다음 3.11 버전")).toEqual(["v1. 다음 3.11 버전"]);
  expect(summarySentences("  ")).toEqual([]);
});

it("observedSentences: 둘째 문장부터 해석 · 영향 · 정상 동작 설명으로 여는 첫 문장과 그 뒤를 뺀다 — 첫 문장 · 본 것을 잇는 말은 둔다 (사용자 12/09)", () => {
  const seen = ["A 는 B 의 책을 읽었다.", "예: B 의 secret 이 보였다."];
  for (const tail of [
    "이는 소유자 검사가 없음을 의미한다.",
    "즉 접근통제가 없다.",
    "따라서 누구나 읽는다.",
    "결과적으로 노출된다.",
    "공격자는 모든 책을 읽을 수 있다.",
    "공격자가 계정을 사칭할 수 있다.",
    "이를 통해 공격자는 표적 공격을 할 수 있다.",
    "정상적인 설명: 공개 목록일 수 있다.",
    "정상 동작 가정: 책은 비공개다.",
    "정당한 정상 동작이라면 403 이어야 한다.",
    "일반적인 JSON API라면 실행은 제한된다.",
    // 용도 추정 · 영향도 해석(사용자 12/10)
    "이 엔드포인트는 개발/디버깅 용도로 남겨둔 것으로 보인다.",
    "이 엔드포인트는 인증 없이 열려 있어 구조를 미리 알 수 있다.",
  ])
    expect(observedSentences([...seen, tail, "또한 /x 도 같다."])).toEqual(seen);
  // 첫 문장은 늘 둔다 · 본 것을 잇는 말('이로 인해 …') · '정상적으로 200' 은 관찰이라 그대로
  expect(
    observedSentences(["이는 첫 문장이다.", "이로 인해 B 가 A 의 서적을 읽었다.", "정상적으로 200 을 받았다."]),
  ).toEqual(["이는 첫 문장이다.", "이로 인해 B 가 A 의 서적을 읽었다.", "정상적으로 200 을 받았다."]);
  expect(observedSentences([])).toEqual([]);
});

it("숫자 상태코드·영문 뒤의 해석 문장은 패널에서 제외하고 판본 표기는 보존한다", () => {
  for (const [seen, explanation] of [
    ["B 계정 요청은 HTTP 200.", "이는 접근통제 부재를 뜻한다."],
    ["B 계정 요청은 HTTP 403.", "따라서 접근은 거부됐다."],
    ["Owner request succeeded.", "이는 저장된 관찰의 해석이다."],
  ]) {
    const parts = summarySentences(`${seen} ${explanation}`);
    expect(parts).toEqual([seen, explanation]);
    expect(observedSentences(parts)).toEqual([seen]);
  }
  expect(summarySentences("Python/3.11.15 를 쓴다. v1. 다음 3.11 버전")).toEqual([
    "Python/3.11.15 를 쓴다.",
    "v1. 다음 3.11 버전",
  ]);

  renderPanel({ ...fixture(), summary: "B 계정 요청은 HTTP 200. 이는 접근통제 부재를 뜻한다." });
  const sec = screen.getByRole("heading", { name: "② AI 분석" }).closest(`.${s.isec}`) as HTMLElement;
  expect(sec).toHaveTextContent("B 계정 요청은 HTTP 200.");
  expect(sec).not.toHaveTextContent("이는 접근통제 부재를 뜻한다.");
});

it("번호 목록의 번호는 관찰 문장에서 떼지 않는다", () => {
  const summary = "1. 로그인했다. 2. 조회했다. 이는 문제다.";
  expect(summarySentences(summary)).toEqual(["1. 로그인했다.", "2. 조회했다.", "이는 문제다."]);
  renderPanel({ ...fixture(), summary });
  const sec = screen.getByRole("heading", { name: "② AI 분석" }).closest(`.${s.isec}`) as HTMLElement;
  expect([...sec.querySelectorAll(`.${s["ai-sum"]} > p`)].map((x) => x.textContent)).toEqual([
    "1. 로그인했다.",
    "2. 조회했다.",
  ]);
});

it("② AI 분석: 관찰 문장만 문장마다 끊고 경로는 고정폭 · 머리말은 굵게, 판정 안내 문장 · (?) 는 없다 (사용자 12/09 · 12/10)", () => {
  const summary =
    "GET /users/v1/_debug 엔드포인트는 인증 없이 모든 계정을 반환한다. 예: admin/user 역할과 개발/디버깅 계정이 보이고 </script> 도 그대로다. 이 엔드포인트는 개발/디버깅 용도로 남겨둔 것으로 보인다. 이는 /books/v1 도 같은 문제임을 의미한다. 정상적인 설명: 디버그용일 수 있다.";
  renderPanel({ ...fixture(), summary });
  const sec = screen.getByRole("heading", { name: "② AI 분석" }).closest(`.${s.isec}`) as HTMLElement;
  expect([...sec.querySelectorAll(`.${s["ai-sum"]} > p`)].map((x) => x.textContent)).toEqual([
    "GET /users/v1/_debug 엔드포인트는 인증 없이 모든 계정을 반환한다.",
    "예: admin/user 역할과 개발/디버깅 계정이 보이고 </script> 도 그대로다.",
  ]);
  // '이 엔드포인트는' · '이는' 부터 끝까지(해석 · 정상 동작 설명)는 패널에 두지 않는다
  expect(sec).not.toHaveTextContent(/이 엔드포인트는|이는|정상적인 설명/);
  // 경로만 고정폭 — 낱말 사이 /(admin/user · 개발/디버깅) · 태그는 경로가 아니다
  expect([...sec.querySelectorAll("code")].map((x) => x.textContent)).toEqual(["GET /users/v1/_debug"]);
  expect(sec.querySelector(`.${s["ai-lb"]}`)).toHaveTextContent(/^예:$/);
  // 판정 안내 문장은 (?) 안에도 두지 않는다(사용자 12/10) — 판정은 상태 칸 딱지
  expect(sec).not.toHaveTextContent(/취약점 확정이 아닙니다/);
  expect(within(sec).queryByRole("button", { name: "AI 분석 설명" })).toBeNull();
});

it("② AI 분석 · 심각도 근거 문장은 모두 같은 색이다 — 둘째 문장부터 회색으로 두지 않는다 (사용자 12/11)", () => {
  const css = readFileSync(join(__dirname, "../workbench.module.css"), "utf8").replace(/\/\*[\s\S]*?\*\//g, "");
  const rules = [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)].filter(([, sel]) => /\.ai-sum\s+p\b/.test(sel));
  expect(rules.length).toBeGreaterThan(0);
  for (const [, , body] of rules) expect(body).not.toMatch(/(^|[;\s])color\s*:/);
});

it("상세 보기 페이지의 요약은 해석까지 보이되 정상 동작 설명, 못 본 것 문장은 빼고 문장마다 줄, 판정 안내 문장과 상세 보고서 칸은 없다(사용자 12/10, 12/15)", () => {
  const summary =
    "A 는 B 의 책을 읽었다. 이는 소유자 검사가 없음을 의미한다. 관찰되지 않은 점: 다른 경로에서도 같은지. 정상적인 설명: 공개 목록일 수 있다.";
  render(
    <DiagnosticEntrySections
      task="42"
      entry={{ ...fixture(), summary, report: "## 재현\n\n보고 본문" }}
      onReload={vi.fn()}
      layout="page"
    />,
  );
  // 문장마다 한 줄(사용자 12/15 '. 다음은 줄 바꿈')
  const sum = screen.getByRole("heading", { level: 3, name: "요약" }).parentElement as HTMLElement;
  expect([...sum.querySelectorAll("p")].map((p) => p.textContent)).toEqual([
    "A 는 B 의 책을 읽었다.",
    "이는 소유자 검사가 없음을 의미한다.",
  ]);
  // '관찰되지 않은 점: …' 같은 못 본 것 문장은 뺀다(사용자 12/15 '이 문장 다 없애')
  expect(screen.queryByText(/관찰되지 않은 점|다른 경로에서도/)).toBeNull();
  expect(screen.queryByText(/정상적인 설명/)).toBeNull();
  expect(screen.queryByText(/취약점 확정이 아닙니다/)).toBeNull();
  expect(screen.queryByRole("button", { name: "AI 분석 설명" })).toBeNull();
  // 요약 밑엔 PoC 칸만(사용자 12/15)
  expect(screen.getAllByRole("heading", { level: 3 }).map((h) => h.textContent)).toEqual(["요약", "증거"]);
  expect(screen.queryByRole("region", { name: "상세 보고" })).toBeNull();
  expect(screen.queryByText("보고 본문")).toBeNull();
});

it("오른쪽 패널 AI 분석도 못 본 것 문장('관찰되지 않은 점', '확인하지 못한 점', '미확인 사항')은 뺀다(사용자 12/15)", () => {
  const summary =
    "A 는 B 의 책을 읽었다. 관찰되지 않은 점: 위조 토큰 수용 여부. 응답은 200 이다. 확인하지 못한 것: 다른 경로. 미확인 사항: 삭제 여부.";
  render(<DiagnosticEntrySections task="42" entry={{ ...fixture(), summary }} onReload={vi.fn()} />);
  const ai = screen.getByRole("heading", { level: 3, name: "② AI 분석" }).parentElement as HTMLElement;
  expect([...ai.querySelectorAll("p")].map((p) => p.textContent)).toEqual([
    "A 는 B 의 책을 읽었다.",
    "응답은 200 이다.",
  ]);
});

it("상세 보고는 Markdown 으로 그리되 원문 HTML · 링크 이동 · 이미지 불러오기는 하지 않고, 화면은 그대로 · 복사만 가린다", async () => {
  const writeText = vi.fn().mockResolvedValue(undefined);
  vi.stubGlobal("navigator", { ...navigator, clipboard: { writeText } });
  const entry = {
    ...fixture(),
    report:
      "## 재현 요약\n\n- 계정 B로 [주문](https://outside.example/x) 조회\n\n![캡처](https://outside.example/a.png)\n\n<script>alert(1)</script><b>굵게</b>\n\nAuthorization: Bearer synthetic-private-token",
  };
  renderPanel(entry);
  const card = screen.getByRole("region", { name: "상세 보고" });
  expect(within(card).getByRole("heading", { name: "재현 요약" })).toBeInTheDocument();
  expect(within(card).getByRole("listitem")).toHaveTextContent("계정 B로 주문 조회");
  // 보고 글 속 주소로 나가지 않는다: 링크는 글로만, 이미지는 대체 글로만
  expect(card.querySelector("a, img, script")).toBeNull();
  expect(within(card).getByText("[이미지: 캡처]")).toBeInTheDocument();
  expect(card).not.toHaveTextContent("outside.example");
  expect(card.querySelector("b")).toBeNull();
  // 제품 화면은 내부 담당자만 보므로 대상 세션 값을 가리지 않는다(CLAUDE.md 절대규칙 2, 2026-11-26)
  expect(card).toHaveTextContent("Authorization: Bearer synthetic-private-token");
  fireEvent.click(within(card).getByRole("button", { name: "복사" }));
  await within(card).findByText("상세 보고를 복사했습니다.");
  expect(writeText).toHaveBeenCalledTimes(1);
  // 클립보드는 화면 밖(팀 채팅 · 이슈)으로 나가므로 가린다(#975 이동찬 P2, 절대규칙 2)
  expect(writeText.mock.calls[0][0]).not.toContain("synthetic-private-token");
  expect(writeText.mock.calls[0][0]).toContain("Authorization: Bearer [REDACTED]");
});

it.each(
  MARKUP_HIDDEN_SECRETS,
)("상세 보고 복사는 파서가 푼 글도 가린다 — %s (#677 · #709 리뷰, #975)", async (_, report, secret) => {
  const writeText = vi.fn().mockResolvedValue(undefined);
  vi.stubGlobal("navigator", { ...navigator, clipboard: { writeText } });
  renderPanel({ ...fixture(), report });
  const card = screen.getByRole("region", { name: "상세 보고" });
  // 화면에는 그대로 보이고(DLP 폐기), 복사는 블록 · 표 줄 단위로 모아 가려 원문(엔티티)도 값도 클립보드로 나가지 않는다
  expect(card).toHaveTextContent(secret);
  fireEvent.click(within(card).getByRole("button", { name: "복사" }));
  await within(card).findByText("상세 보고를 복사했습니다.");
  expect(writeText.mock.calls[0][0]).not.toContain(secret);
  expect(writeText.mock.calls[0][0]).not.toContain("&#");
});

// #975 이동찬 P2: 실제 Markdown 부품이 그린 중첩 목록에서도 복사 가림이 빠지지 않는다
it("상세 보고 복사: 하위 목록이 있는 항목의 서식으로 나뉜 키 · 값도 가린다(화면엔 보임)", async () => {
  const writeText = vi.fn().mockResolvedValue(undefined);
  vi.stubGlobal("navigator", { ...navigator, clipboard: { writeText } });
  const report = "- **pass**word=synthetic-nested-report\n  - 하위 항목 token=synthetic-nested-child\n- 다음 항목";
  renderPanel({ ...fixture(), report });
  const card = screen.getByRole("region", { name: "상세 보고" });
  expect(card).toHaveTextContent("synthetic-nested-report");
  expect(card).toHaveTextContent("synthetic-nested-child");
  fireEvent.click(within(card).getByRole("button", { name: "복사" }));
  await within(card).findByText("상세 보고를 복사했습니다.");
  const text = writeText.mock.calls[0][0] as string;
  expect(text).not.toMatch(/synthetic-nested-report|synthetic-nested-child/);
  expect(text).toContain("다음 항목");
});

it.each(
  MARKUP_HIDDEN_SECRETS,
)("'PoC 복사'는 응답 증거의 같은 모양도 클립보드에 남기지 않는다 — %s (#709 리뷰, #975)", async (_, evidence, secret) => {
  const writeText = vi.fn().mockResolvedValue(undefined);
  vi.stubGlobal("navigator", { ...navigator, clipboard: { writeText } });
  render(
    <DiagnosticEntrySections
      task="42"
      entry={{ ...fixture(), evidence: `HTTP/1.1 200 OK\n${evidence}` }}
      onReload={vi.fn()}
      layout="page"
    />,
  );
  fireEvent.click(screen.getByRole("button", { name: "PoC 복사" }));
  await screen.findByText("PoC 를 복사했습니다.");
  const text = writeText.mock.calls[0][0] as string;
  expect(text).not.toContain(secret);
  // 붙여 넣은 앱이 풀 엔티티도 남지 않고, 숨길 것 없는 줄은 그대로다
  expect(text).not.toContain("&#");
  expect(text).toContain("HTTP/1.1 200 OK");
});

it.each([
  "review",
  "unknown",
  "not_executed",
  "negative",
])("keeps %s results neutral and preserves stored detail", (outcome) => {
  const entry = {
    ...fixture(),
    outcome,
    report: "저장된 owner-read → cross-read 단계; Authorization: Bearer synthetic-private-token",
    truncated: true,
  };
  renderPanel(entry);
  expect(screen.getByRole("heading", { name: "② AI 분석" })).toBeVisible();
  // ① 은 E②가 기록한 시도와 관찰이며 미송신·응답 없음도 포함할 수 있다.
  expect(screen.getByRole("heading", { name: "① 요청 / 응답" })).toBeVisible();
  expect(screen.queryByText(/① 확인된 취약점/)).not.toBeInTheDocument();
  // 상세 보고는 ARTEX 발견 상세처럼 카드에 펼쳐 둔다(높이를 묶은 상자) — 저장된 글 그대로 보인다
  expect(
    within(screen.getByRole("region", { name: "상세 보고" })).getByText(/저장된 owner-read → cross-read 단계/),
  ).toBeVisible();
  expect(document.body.textContent).toContain("synthetic-private-token");
  expect(screen.getByText(/실제 도구 출력이 잘렸습니다/)).toBeVisible();
});

it("요약 끝 정상 동작 설명 문장('정상적인 설명:', '정상 동작 가정:', '정상 동작:')만 뺀다 (사용자 12/15)", () => {
  expect(
    withoutNormalNote("A 가 열린다. 정상적인 설명: 디버깅용이지만 현재는 모든 클라이언트에게 개방되어 있다."),
  ).toBe("A 가 열린다.");
  expect(withoutNormalNote("B 를 읽었다. 정상 동작 가정: 403 또는 404를 반환해야 함.")).toBe("B 를 읽었다.");
  expect(withoutNormalNote("C 를 읽었다. 정상 동작: 자기 주문만 조회 가능해야 함.")).toBe("C 를 읽었다.");
  // 판본 표기의 점에서 끊지 않고, 머리말 없는 '정상 동작'은 그대로
  expect(withoutNormalNote("D. 정상적인 설명: Python/3.11.15 가 보임. E")).toBe("D. E");
  expect(withoutNormalNote("정상 동작을 확인했다.")).toBe("정상 동작을 확인했다.");
  // '정상적인 동작 …', '일반적인 …'으로 여는 문장도 그 문장만(가운데 있어도) 뺀다(사용자 12/15)
  expect(
    withoutNormalNote(
      "A 를 읽을 수 있음. 정상적인 동작이라면 각 사용자는 자신의 소유 서적만 접근 가능해야 함. 또한 B 가 노출됨.",
    ),
  ).toBe("A 를 읽을 수 있음. 또한 B 가 노출됨.");
  expect(
    withoutNormalNote("C 가능함. 일반적인 JSON API라면 script 실행은 제한되지만, DOM XSS 벡터가 될 수 있음."),
  ).toBe("C 가능함.");
  expect(withoutNormalNote("D 는 일반적인 경우와 다르다. 끝.")).toBe("D 는 일반적인 경우와 다르다. 끝.");
});

it("복사 글: '사전 조건: 미확인 …'은 넣지 않는다 (사용자 12/15)", () => {
  const entry = fixture();
  const step = entry.steps?.[0];
  if (!step) throw new Error("fixture step");
  const text = pocCopyText({
    ...entry,
    steps: [{ ...step, prerequisites: "미확인: 저장소와 승인된 비민감 근거에서 확인 필요" }],
  });
  expect(text).not.toContain("사전 조건");
  expect(pocCopyText({ ...entry, steps: [{ ...step, prerequisites: "계정 A 로그인" }] })).toContain(
    "사전 조건: 계정 A 로그인",
  );
});

it("① 칸: 이름은 '요청 / 응답', 실행 관측이 잘려도 잘림 안내 문장은 두지 않는다 (사용자 12/15 시연 영상)", () => {
  renderPanel({ ...fixture(), steps_truncated: true });
  const head = screen.getByRole("heading", { name: "① 요청 / 응답" });
  expect(head).toBeVisible();
  expect(screen.queryByRole("heading", { name: /요청 시도|응답 관찰/ })).toBeNull();
  expect(head.parentElement).not.toHaveTextContent("실행 관측이 잘렸습니다");
  expect(screen.getByRole("button", { name: "요청 보기" })).toBeVisible();
});

it("거부된 E② 시도를 실제 송신·응답으로 표시하지 않는다", () => {
  const entry = fixture();
  const step = entry.steps?.[0];
  if (!step) throw new Error("fixture step");
  entry.outcome = "review";
  entry.steps = [{ ...step, path: "/api/me", observation: "전송 시도=false, HTTP 상태=0, 응답 완료=false" }];
  const panel = renderPanel(entry);
  expect(screen.getByRole("heading", { name: "① 요청 / 응답" })).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "요청 보기" }));
  const dialog = screen.getByRole("dialog", { name: "요청 보기" });
  // 결과는 패널(결과별 수는 12/15 뺌)이 아니라 창 표의 상태 칸에
  expect(within(dialog).getByRole("navigation", { name: "요청 1개" })).toHaveTextContent("결과 모름");
  expect(within(dialog).getByText("전송 시도=false, HTTP 상태=0, 응답 완료=false")).toBeVisible();
  expect(screen.queryByText(/실제 요청\/응답|실제로 보내고/)).toBeNull();
  panel.unmount();

  render(<DiagnosticEntrySections task="42" entry={entry} onReload={vi.fn()} layout="page" />);
  // 증거 칸 안내 문장은 뺐다(사용자 12/15)
  expect(screen.queryByText(/전송되지 않았거나 응답이 없는 시도도 포함/)).toBeNull();
  expect(screen.getByRole("region", { name: "요청 요약" })).toHaveTextContent(/요청 1개/);
  expect(screen.queryByText(/실제 요청\/응답|실제로 보내고/)).toBeNull();
  expect(pocCopyText(entry)).toContain("요청 / 응답:");
  expect(pocCopyText(entry)).not.toContain("실제 요청 / 응답:");
  // 복사 글도 화면처럼: 칸 이름 '요청 / 응답', 실행 관측이 잘려도 잘림 안내 문장 없음(사용자 12/15)
  const cut = pocCopyText({ ...entry, steps_truncated: true });
  expect(cut).not.toMatch(/요청 시도|응답 관찰|실행 관측이 잘렸습니다/);
});

it("요청 단계가 있으면 증거 원문 칸 대신 요청 보기, 단계가 없으면 증거 원문 그대로 (사용자 12/09)", () => {
  const e = fixture();
  const panel = renderPanel(e);
  expect(screen.queryByRole("region", { name: "증거" })).toBeNull();
  expect(screen.queryByText("stored receipt")).toBeNull();
  panel.unmount();
  renderPanel({ ...e, steps: [] });
  expect(within(screen.getByRole("region", { name: "증거" })).getByText("stored receipt")).toBeVisible();
  expect(screen.queryByRole("button", { name: "요청 보기" })).toBeNull();
});

it("reports source load failure without presenting generated steps", () => {
  const entry = {
    ...fixture(),
    outcome: "unknown",
    source_load_failed: true,
    available: false,
    record: undefined,
    steps: [],
  };
  renderPanel(entry);
  expect(screen.getByRole("alert")).toHaveTextContent("근거 불러오기 실패");
  expect(screen.queryByRole("heading", { name: /요청 1/ })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: /생성\/저장/ })).toBeNull();
});

it("distinguishes missing current images from integrity failures", async () => {
  const entry = fixture();
  if (!entry.steps?.[0]) throw Error("fixture step");
  entry.steps[0].capture = { status: "captured", digest: "c".repeat(64), width: 4, height: 4 };
  vi.mocked(apiFetchBlob).mockRejectedValue(new ApiError(404, "missing"));
  renderPanel(entry);
  fireEvent.click(screen.getByRole("button", { name: "요청 보기" }));
  fireEvent.click(screen.getByRole("button", { name: "검증된 증적 이미지 보기" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("현재 회차에서 이미지를 찾지 못했습니다");
});

it("실행 단계 제목은 '요청 n' — 서버 기본 제목('저장된 실행 관찰 n')은 되풀이하지 않는다 (사용자 11/20)", () => {
  expect(stepHeading({ number: 1, title: "저장된 실행 관찰 1" })).toBe("요청 1");
  expect(stepHeading({ number: 2, title: "" })).toBe("요청 2");
  expect(stepHeading({ number: 3, title: "계정 B로 계정 A 주문 조회" })).toBe("요청 3 / 계정 B로 계정 A 주문 조회");
  // 제목의 값은 가리지 않는다(DLP 폐기)
  expect(stepHeading({ number: 4, title: "token=synthetic-step-secret" })).toBe("요청 4 / token=synthetic-step-secret");
  const e = fixture();
  const step = e.steps?.[0];
  if (!step) throw new Error("fixture");
  renderPanel({ ...e, steps: [{ ...step, title: "저장된 실행 관찰 1" }] });
  fireEvent.click(screen.getByRole("button", { name: "요청 보기" }));
  const rows = within(screen.getByRole("navigation", { name: "요청 1개" })).getAllByRole("button");
  expect(rows).toHaveLength(1);
  // 표 칸: # · 호출 · 호스트 · 메서드 · 경로 · 상태 · 형식 · 인증 · 시각(명령 · 서버 갈래가 없으면 —)
  expect([...(rows[0] as HTMLElement).children].map((c) => c.textContent)).toEqual([
    "1",
    "호출 모름",
    "—",
    "GET",
    "경로 미기록",
    "결과 모름",
    "—",
    "—",
    clockOf(step.observed_at),
  ]);
  expect(screen.queryByText(/Step 1|저장된 실행 관찰/)).toBeNull();
});
