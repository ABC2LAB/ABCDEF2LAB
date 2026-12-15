// 제품 판정 목록(#801·#806): 파서는 서버가 만든 응답(server-golden: #806 server 조립 함수로 뽑은 실제 JSON)을 모두 받고,
// 서버가 만들 수 없는 값은 응답 전체로 거절한다(#689 방어 파서 원칙). 화면은 평가 판정과 섞지 않고, 빈 목록을 '취약점 없음'으로
// 읽히지 않게, 진위 실패 행은 값을 숨긴 채로 보인다.

import "@testing-library/jest-dom/vitest";

import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { readFileSync } from "node:fs";
import { join } from "node:path";

vi.mock("@/lib/diagnosis/api", async (original) => ({
  ...(await original<typeof import("@/lib/diagnosis/api")>()),
  apiFetch: vi.fn(),
}));

import { ApiError, apiFetch } from "@/lib/diagnosis/api";

import { ACCESS_ORACLE_REASON_CODES } from "../live/candidateVerification";
import { dateTimeOf } from "../live/map";
import { isOracleReason, isProductVerdictsShapeError, parseProductVerdicts } from "../live/productVerdicts";
import { ProductVerdictReport } from "../views/live/productVerdictViews";
import golden from "./product-verdicts.server-golden.json";

type Json = Record<string, unknown>;
const cases = golden as unknown as Record<string, Json & { task_id: string; items: Json[] }>;
const clone = <T,>(v: T): T => JSON.parse(JSON.stringify(v)) as T;

beforeEach(() => vi.resetAllMocks());
afterEach(cleanup);

describe("parseProductVerdicts", () => {
  it("서버가 만든 응답 11가지를 모두 받는다", () => {
    expect(Object.keys(cases).sort()).toEqual([
      "disabled_no_labels",
      "empty",
      "mixed_integrity",
      "revisions_differ",
      "seal_checkpoint_missing",
      "seal_confirmed",
      "seal_inclusion_failed",
      "seal_not_recorded",
      "source_not_found",
      "unreadable",
      "verified",
    ]);
    for (const [name, raw] of Object.entries(cases)) {
      const got = parseProductVerdicts(raw, raw.task_id);
      expect(got.taskId, name).toBe(raw.task_id);
      expect(got.items, name).toHaveLength(raw.items.length);
    }
    const mixed = parseProductVerdicts(cases.mixed_integrity, cases.mixed_integrity.task_id);
    expect(mixed.items.map((r) => r.recordStatus)).toEqual(["verified", "record_integrity_failed"]);
    expect(mixed.policySource).toMatchObject({ ownerAccountLabel: "tester-a", crossAccountLabel: "tester-b" });
    expect(mixed.confirmation).toEqual({ status: "completed", reason: null });
    expect(parseProductVerdicts(cases.empty, cases.empty.task_id).confirmation).toBeNull();
    expect(parseProductVerdicts(cases.source_not_found, cases.source_not_found.task_id).policySource).toBeNull();
    expect(
      parseProductVerdicts(cases.revisions_differ, cases.revisions_differ.task_id).policySource?.targetApprovalRevision,
    ).toBeNull();
  });

  // 읽기 기반 · 기능 수준 판정 사유(#1198 뒤 서버가 보냄): 표식 판정 사유만 알던 옛 목록은 이런 행 하나로 응답 전체를 버렸다.
  it("읽기 기반 · 기능 수준 판정 사유를 받는다(서버 oracle.KnownReason 과 같은 목록)", () => {
    for (const reasons of [
      ["policy_deny_resolved", "read_subjects_member_verified", "object_owner_data_exposed"],
      ["policy_deny_resolved", "roles_stated_subjects_verified", "function_admin_data_exposed"],
      ["read_subjects_member_verified", "object_public_response"],
    ]) {
      const raw = clone(cases.verified);
      raw.items[0].oracle_reason_codes = reasons;
      const row = parseProductVerdicts(raw, raw.task_id).items[0];
      // 숨긴 행(진위 실패)에는 사유 칸이 없다 — 보이는 행으로 좁혀 본다.
      if (row.recordStatus === "record_integrity_failed") throw new Error(`숨긴 행: ${reasons.join(",")}`);
      expect(row.oracleReasonCodes, reasons.join(",")).toEqual(reasons);
    }
    for (const code of ACCESS_ORACLE_REASON_CODES) expect(isOracleReason(code), code).toBe(true);
    expect(isOracleReason("looks_vulnerable")).toBe(false);
  });

  // 봉인 확인(E1, e3-product-verdict-store §7): 서버가 실제로 낸 세 단계를 그대로 받고, 근거 호출이 없는 판정은 null 이다.
  // 포함 실패는 진위 실패라 값이 숨겨진 행으로 온다.
  it("서버가 만든 봉인 확인 표시를 받는다", () => {
    const seals = (name: string) =>
      parseProductVerdicts(cases[name], cases[name].task_id).items.map((r) => [r.recordStatus, r.evidenceSeal]);
    expect(seals("seal_confirmed")).toEqual([
      ["verified", { status: "confirmed", reason: null }],
      ["verified", null],
    ]);
    expect(seals("seal_not_recorded")).toEqual([
      ["verified", { status: "unconfirmed", reason: "seal_not_recorded" }],
      ["verified", null],
    ]);
    expect(seals("seal_checkpoint_missing")).toEqual([
      ["verified", { status: "unconfirmed", reason: "evidence_checkpoint_missing" }],
      ["verified", null],
    ]);
    expect(seals("seal_inclusion_failed")).toEqual([
      ["record_integrity_failed", { status: "inclusion_failed", reason: null }],
      ["verified", null],
    ]);
  });

  it.each([
    ["근거 없는 판정에 봉인 표시", 1, { status: "confirmed", reason: null }],
    ["근거 없는 판정에 미확인", 1, { status: "unconfirmed", reason: "seal_not_recorded" }],
    // 서버는 근거가 있는 판정에 늘 확인됨 · 미확인 중 하나를 준다(null 을 만들 수 없다)
    ["근거 있는 판정에 null", 0, null],
  ])("거절: %s", (_name, index, seal) => {
    const o = clone(cases.seal_confirmed);
    expect(() => parseProductVerdicts(clone(o), o.task_id)).not.toThrow();
    (o.items[index] as Json).evidence_seal = seal;
    let error: unknown = null;
    try {
      parseProductVerdicts(o, o.task_id);
    } catch (e) {
      error = e;
    }
    expect(isProductVerdictsShapeError(error)).toBe(true);
  });

  // 하나씩 서버가 만들 수 없는 값으로 바꾼다. 어느 것이든 응답 전체가 거절돼야 한다(일부만 그리지 않음)
  const base = () => clone(cases.mixed_integrity);
  const shown = (o: Json) => (o.items as Json[])[0];
  const hidden = (o: Json) => (o.items as Json[])[1];
  const bad: Record<string, (o: Json) => void> = {
    "모르는 최상위 칸": (o) => {
      o.extra = 1;
    },
    "최상위 칸 빠짐": (o) => {
      delete o.confirmation;
    },
    "형식 판": (o) => {
      o.format = "jindo.workbench-product-verdicts/v2";
    },
    "평가 판정 출처": (o) => {
      o.source_kind = "eval";
    },
    "다른 작업": (o) => {
      o.task_id = "999";
    },
    제목: (o) => {
      o.title = "판정";
    },
    "정책 참조 접두": (o) => {
      (o.policy_source as Json).ref = "kg-job-synthetic";
    },
    "정책 digest": (o) => {
      (o.policy_source as Json).digest_sha256 = "ABC";
    },
    "라벨 하나만": (o) => {
      (o.policy_source as Json).cross_account_label = null;
    },
    "같은 라벨": (o) => {
      (o.policy_source as Json).cross_account_label = "tester-a";
    },
    "모르는 확정 단계 상태": (o) => {
      (o.confirmation as Json).status = "skipped";
    },
    "unreadable 에 사유": (o) => {
      o.confirmation = { status: "unreadable", reason: "io_error" };
    },
    "사유 형식": (o) => {
      o.confirmation = { status: "disabled", reason: "Declaration Missing" };
    },
    "행 상한 초과": (o) => {
      o.items = Array.from({ length: 17 }, (_, i) => ({ ...hidden(o), verdict_id: String(i + 1) }));
    },
    "판정 id 중복": (o) => {
      hidden(o).verdict_id = shown(o).verdict_id;
    },
    "모르는 행 칸": (o) => {
      shown(o).extra = 1;
    },
    "모르는 진위 상태": (o) => {
      shown(o).record_status = "stale";
    },
    "숨긴 행에 값": (o) => {
      hidden(o).oracle_value = "confirmed";
    },
    "숨긴 행에 후보": (o) => {
      hidden(o).candidate_refs = ["candidate-1"];
    },
    "모르는 판정 값": (o) => {
      shown(o).oracle_value = "vulnerable";
    },
    "검사 값": (o) => {
      (shown(o).checks as Json).data = "maybe";
    },
    "자원 참조가 종류와 다름": (o) => {
      shown(o).resource_ref = `other:${"b".repeat(64)}`;
    },
    "모르는 오라클 사유": (o) => {
      shown(o).oracle_reason_codes = ["looks_vulnerable"];
    },
    "관찰 시각 정밀도": (o) => {
      shown(o).observed_at = "2026-11-18T09:00:00Z";
    },
    "근거 호출 수 음수": (o) => {
      shown(o).evidence_calls = -1;
    },
    "봉인 칸 문자열": (o) => {
      shown(o).evidence_seal = "sealed";
    },
    "봉인 모르는 상태": (o) => {
      shown(o).evidence_seal = { status: "sealed", reason: null };
    },
    "봉인 사유 칸 빠짐": (o) => {
      shown(o).evidence_seal = { status: "confirmed" };
    },
    "봉인 모르는 칸": (o) => {
      shown(o).evidence_seal = { status: "confirmed", reason: null, head: 28 };
    },
    "확인됨에 사유": (o) => {
      shown(o).evidence_seal = { status: "confirmed", reason: "seal_not_recorded" };
    },
    "미확인에 사유 없음": (o) => {
      shown(o).evidence_seal = { status: "unconfirmed", reason: null };
    },
    "미확인 모르는 사유": (o) => {
      shown(o).evidence_seal = { status: "unconfirmed", reason: "io_error" };
    },
    "보이는 행에 포함 실패": (o) => {
      shown(o).evidence_seal = { status: "inclusion_failed", reason: null };
    },
    "숨긴 행에 확인됨": (o) => {
      hidden(o).evidence_seal = { status: "confirmed", reason: null };
    },
    "숨긴 행에 미확인": (o) => {
      hidden(o).evidence_seal = { status: "unconfirmed", reason: "seal_not_recorded" };
    },
    "확정인데 검사 아니오": (o) => {
      (shown(o).checks as Json).identity = "no";
    },
    "확정인데 근거 0": (o) => {
      shown(o).evidence_calls = 0;
    },
    "확정인데 제품 사유": (o) => {
      shown(o).product_reason_codes = ["product_write_record_unavailable"];
    },
    "정책 출처 없이 확인함": (o) => {
      o.policy_source = null;
    },
  };
  it.each(Object.entries(bad))("거절: %s", (_name, mutate) => {
    const o = base();
    // 변조 전 기준은 통과한다(공허한 거절이 아님)
    expect(() => parseProductVerdicts(clone(o), o.task_id as string)).not.toThrow();
    mutate(o);
    let error: unknown = null;
    try {
      parseProductVerdicts(o, "2");
    } catch (e) {
      error = e;
    }
    expect(isProductVerdictsShapeError(error)).toBe(true);
  });
});

function serve(body: unknown) {
  vi.mocked(apiFetch).mockImplementation(async () => {
    if (body instanceof Error) throw body;
    return body as never;
  });
}

describe("ProductVerdictReport", () => {
  it("평가 목록과 따로, 출처 · 확정 단계 결과와 함께 행을 보이고 진위 실패 행은 값을 숨긴다", async () => {
    serve(cases.mixed_integrity);
    render(<ProductVerdictReport taskId="2" active />);
    const sec = await screen.findByRole("region", { name: "재현 검증 결과" });
    await waitFor(() => expect(within(sec).getAllByRole("listitem")).toHaveLength(2));
    expect(vi.mocked(apiFetch).mock.calls[0][0]).toBe("/api/tasks/2/product-verdicts");
    // 목록은 짧게(사용자 11/23): 확정 단계가 정상으로 마쳤으면 그 말은 두지 않는다. 제목 맞은편 'n건 / 정책 선언 기준'도
    // 뺐다(사용자 12/15 시연 영상) — 머리에는 제목만
    expect(sec.querySelector("[class*='sh']")).toHaveTextContent(/^재현 검증 결과$/);
    expect(sec).not.toHaveTextContent("정책 선언 기준");
    expect(sec).not.toHaveTextContent("대상 승인 판");
    expect(sec).not.toHaveTextContent("섞지 않습니다");
    expect(sec).not.toHaveTextContent("확정 단계 마침");
    const [ok, failed] = within(sec).getAllByRole("listitem");
    expect(ok).toHaveTextContent("확정");
    // 줄 제목은 어느 계정으로 누구의 무엇을 조회했는지(사용자 12/15 시연 영상: 'document / 교차 계정 조회'가 안 읽힘)
    // 역할 글자만, 등록 이름과 괄호는 두지 않는다(사용자 12/15)
    expect(ok.querySelector("[class*='pv-t']")).toHaveTextContent(/^B 계정으로 A 계정의 document 조회$/);
    expect(ok.querySelector("[class*='pv-t']")?.textContent).not.toMatch(/[()]|tester-/);
    expect(ok).not.toHaveTextContent("교차 계정 조회");
    // 검사가 다 '예'면 검사 줄과 판정 번호는 두지 않고, 사유는 ✓ 칩 / 관찰 시각은 오른쪽 날짜까지(사용자 11/25, 12/15)
    expect(ok).not.toHaveTextContent("검사:");
    expect(ok).not.toHaveTextContent("판정 #");
    expect(ok.querySelector("time")).toHaveTextContent(
      dateTimeOf("2026-11-18T09:00:00.000000Z").slice(5, 16).replace("-", "/"),
    );
    for (const chip of ok.querySelectorAll("[data-reason]")) expect(chip.className).toMatch(/\bok\b|_ok_/);
    expect(ok).toHaveTextContent("확정 판정 / 검토 대상 취약점 1건");
    expect(ok).not.toHaveTextContent("수동 검토 필요 그대로");
    expect(failed).toHaveTextContent("값 숨김");
    expect(failed).toHaveTextContent("판정 기록 무결성 확인 실패 / 값 숨김");
    expect(failed).not.toHaveTextContent("note");
  });

  it("봉인 확인 표시: 확인됨 · 미확인은 값과 함께, 포함 실패는 값을 숨기고 그 사유를 보인다", async () => {
    serve(cases.seal_confirmed);
    const a = render(<ProductVerdictReport taskId="2" active />);
    let sec = await screen.findByRole("region", { name: "재현 검증 결과" });
    await waitFor(() => expect(within(sec).getAllByRole("listitem")).toHaveLength(2));
    let [first, second] = within(sec).getAllByRole("listitem");
    // 목록에서 봉인 확인됨은 따로 두지 않는다(계약 e3-product-verdict-store: 확인됨은 '그대로'). 판정 상세는 보인다
    expect(first).not.toHaveTextContent("봉인");
    expect(first).toHaveTextContent("document");
    expect(second).not.toHaveTextContent("봉인");
    a.unmount();
    serve(cases.seal_not_recorded);
    const b = render(<ProductVerdictReport taskId="2" active />);
    sec = await screen.findByRole("region", { name: "재현 검증 결과" });
    await waitFor(() => expect(within(sec).getAllByRole("listitem")).toHaveLength(2));
    [first] = within(sec).getAllByRole("listitem");
    expect(first).toHaveTextContent("봉인 미확인 / 봉인 확인 기록 없음 / 판정 값은 저장된 그대로");
    expect(first).toHaveTextContent("document");
    b.unmount();
    serve(cases.seal_checkpoint_missing);
    const c = render(<ProductVerdictReport taskId="2" active />);
    sec = await screen.findByRole("region", { name: "재현 검증 결과" });
    await waitFor(() => expect(within(sec).getAllByRole("listitem")).toHaveLength(2));
    [first] = within(sec).getAllByRole("listitem");
    expect(first).toHaveTextContent("봉인 미확인 / 근거 체크포인트 없음 / 판정 값은 저장된 그대로");
    c.unmount();
    serve(cases.seal_inclusion_failed);
    render(<ProductVerdictReport taskId="2" active />);
    sec = await screen.findByRole("region", { name: "재현 검증 결과" });
    await waitFor(() => expect(within(sec).getAllByRole("listitem")).toHaveLength(2));
    [first] = within(sec).getAllByRole("listitem");
    expect(first).toHaveTextContent("값 숨김");
    expect(first).toHaveTextContent("봉인 포함 실패 / 값 숨김");
    expect(first).not.toHaveTextContent("document");
  });

  it("확정 딱지는 채운 모양, 칸은 위 취약점 목록과 띄운다(사용자 12/15 시연 영상)", async () => {
    const css = readFileSync(join(__dirname, "../workbench.module.css"), "utf8");
    const rule = (sel: string) =>
      css.match(new RegExp(`(?:^|\\n)${sel.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")} \\{([^}]*)\\}`))?.[1] ?? "";
    // 의심, 판단 불가, 정책상 허용 딱지는 그대로, 확정만 글자색과 바탕을 뒤집어 채운다
    expect(rule(".pv-row > .vd:not(.sus):not(.und):not(.neg)")).toMatch(
      /background: var\(--ink\);[\s\S]*color: var\(--bg\);/,
    );
    expect(rule(".sec.pv-sec")).toMatch(/margin-top: \d+px;/);
    serve(cases.mixed_integrity);
    render(<ProductVerdictReport taskId={cases.mixed_integrity.task_id} active />);
    const sec = await screen.findByRole("region", { name: "재현 검증 결과" });
    expect(sec.className).toMatch(/pv-sec/);
  });

  it("확정 사유 세 칸은 쉬운 말로, 코드는 마우스를 올렸을 때만", async () => {
    // 사용자 12/15 시연 영상: '정책상 교차 계정 접근 금지' / '두 계정이 서로 다른 사용자임을 확인' / '다른 계정이 소유자 데이터를
    // 읽음'이 안 읽힘
    const raw = clone(cases.mixed_integrity);
    (raw.items[0] as Json).oracle_reason_codes = [
      "policy_deny_resolved",
      "subjects_distinct_verified",
      "data_nontrivial_match",
    ];
    serve(raw);
    render(<ProductVerdictReport taskId={raw.task_id} active />);
    const sec = await screen.findByRole("region", { name: "재현 검증 결과" });
    await waitFor(() => expect(within(sec).getAllByRole("listitem")).toHaveLength(2));
    const [ok] = within(sec).getAllByRole("listitem");
    expect([...ok.querySelectorAll("[data-reason]")].map((c) => [c.textContent, c.getAttribute("title")])).toEqual([
      ["다른 계정은 볼 수 없어야 함", "policy_deny_resolved"],
      ["두 계정은 서로 다른 사람", "subjects_distinct_verified"],
      ["다른 계정에서 실제로 보임", "data_nontrivial_match"],
    ]);
    expect(ok.textContent).not.toMatch(/교차 계정 접근 금지|서로 다른 사용자임을 확인|소유자 데이터를 읽음/);
  });

  it("판정 사유 · 세부 사유는 한국어 문구로, 코드는 마우스를 올렸을 때만, 표에 없는 코드는 '서버 사유 있음'", async () => {
    const raw = clone(cases.verified);
    const item = raw.items[1] as Json;
    item.oracle_value = "undecidable";
    item.oracle_reason_codes = ["policy_deny_resolved", "data_unverifiable"];
    item.product_reason_codes = ["product_request_timeout", "product_future_reason"];
    serve(raw);
    render(<ProductVerdictReport taskId={raw.task_id} active />);
    const sec = await screen.findByRole("region", { name: "재현 검증 결과" });
    await waitFor(() => expect(within(sec).getAllByRole("listitem")).toHaveLength(2));
    const second = within(sec).getAllByRole("listitem")[1];
    // 사유는 칩으로(사용자 11/25): 판정 사유 다음 세부 사유, 표에 없는 코드는 '서버 사유 있음'
    expect([...second.querySelectorAll("[data-reason]")].map((c) => c.textContent)).toEqual([
      "다른 계정은 볼 수 없어야 함",
      "데이터를 확인할 수 없음",
      "요청 시간 초과",
      "서버 사유 있음",
    ]);
    for (const code of [
      "policy_deny_resolved",
      "data_unverifiable",
      "product_request_timeout",
      "product_future_reason",
    ]) {
      expect(second).not.toHaveTextContent(code);
      expect(within(second).getByTitle(code)).toBeInTheDocument();
    }
  });

  // 연결이 0건이면 그 줄을 두지 않고(사용자 12/15, '0건'도 '연결된 항목 없음'도 안 씀), 검사가 '아니오 / 모름'이면 그 검사를 칩으로(11/25)
  it("연결 없는 확정은 연결 줄이 없고, 실패한 검사는 빨강 / 모름은 점선 칩", async () => {
    const raw = clone(cases.verified);
    (raw.items[0] as Json).candidate_refs = [];
    const second = raw.items[1] as Json;
    second.oracle_value = "undecidable";
    second.checks = { policy: "yes", identity: "no", data: "unknown" };
    second.oracle_reason_codes = ["policy_deny_resolved", "data_unverifiable"];
    serve(raw);
    render(<ProductVerdictReport taskId={raw.task_id} active />);
    const sec = await screen.findByRole("region", { name: "재현 검증 결과" });
    await waitFor(() => expect(within(sec).getAllByRole("listitem")).toHaveLength(2));
    const [first, other] = within(sec).getAllByRole("listitem");
    expect(first).not.toHaveTextContent("연결된 항목 없음");
    expect(first).not.toHaveTextContent("0건");
    expect(first.querySelector("[class*='pv-link']")).toBeNull();
    const bad = within(other).getByText("신원 검사 아니오");
    const unk = within(other).getByText("데이터 검사 모름");
    expect(bad.className).toMatch(/bad/);
    expect(unk.className).toMatch(/unk/);
    // 검사가 다 '예'가 아니면 사유 칩에 ✓ 를 붙이지 않는다
    for (const chip of other.querySelectorAll("[data-reason]")) expect(chip.className).not.toMatch(/\bok\b|_ok_/);
  });

  it("빈 목록은 '취약점 없음'으로 읽히지 않고, 확정 단계 결과가 없으면 꺼졌다고 하지 않는다", async () => {
    serve(cases.empty);
    render(<ProductVerdictReport taskId="4" active />);
    const sec = await screen.findByRole("region", { name: "재현 검증 결과" });
    await waitFor(() =>
      expect(sec).toHaveTextContent("제품 판정 없음 / 확정 단계 결과 미확인 / 취약점이 없다는 뜻이 아닙니다"),
    );
    expect(sec).not.toHaveTextContent("꺼짐");
  });

  it("확정 단계 꺼짐 · 사유와 당시 원본 미확인을 보인다", async () => {
    serve(cases.disabled_no_labels);
    const { unmount } = render(<ProductVerdictReport taskId="2" active />);
    const off = await screen.findByRole("region", { name: "재현 검증 결과" });
    await waitFor(() => expect(off).toHaveTextContent("확정 단계 꺼짐 / 시험 객체를 만드는 확정 단계 없음"));
    // 사유 코드 원문은 글에 두지 않고 마우스를 올렸을 때만(title)
    expect(off).not.toHaveTextContent("declaration_missing");
    expect(within(off).getByTitle("declaration_missing")).toHaveTextContent("시험 객체를 만드는 확정 단계 없음");
    unmount();
    serve(cases.source_not_found);
    render(<ProductVerdictReport taskId="2" active />);
    const sec = await screen.findByRole("region", { name: "재현 검증 결과" });
    await waitFor(() => expect(within(sec).getAllByRole("listitem")).toHaveLength(2));
    // 머리에는 제목만, 동결본을 못 읽은 건 줄마다 '당시 원본 미확인'이 말한다
    expect(sec.querySelector("[class*='sh']")).toHaveTextContent(/^재현 검증 결과$/);
    // 동결본을 못 읽어도 줄 제목은 같다
    for (const row of within(sec).getAllByRole("listitem"))
      expect(row.querySelector("[class*='pv-t']")).toHaveTextContent(/^B 계정으로 A 계정의 \S+ 조회$/);
    expect(within(sec).getAllByText(/당시 원본 미확인 \/ 당시 정책 동결본을 읽지 못해/)).toHaveLength(2);
  });

  it("제품 관리 중계가 아니면(404) 구획을 두지 않고, 422 · 형식 오류는 '판정 없음'으로 접지 않는다", async () => {
    serve(new ApiError(404, "not found"));
    const { container, unmount } = render(<ProductVerdictReport taskId="2" active />);
    await waitFor(() => expect(apiFetch).toHaveBeenCalled());
    await waitFor(() => expect(container).toBeEmptyDOMElement());
    unmount();
    serve(new ApiError(422, "product_verdicts_integrity_failed"));
    const r422 = render(<ProductVerdictReport taskId="2" active />);
    expect(await screen.findByRole("alert")).toHaveTextContent("상한을 넘어 표시하지 않습니다(잘라 보이지 않음)");
    expect(screen.queryByText(/제품 판정 없음/)).toBeNull();
    r422.unmount();
    const broken = clone(cases.verified);
    broken.source_kind = "eval";
    serve(broken);
    render(<ProductVerdictReport taskId="2" active />);
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "제품 판정 응답 형식을 확인하지 못해 표시하지 않습니다.",
    );
    expect(screen.queryByText(/제품 판정 없음/)).toBeNull();
  });

  it("탭이 안 보이거나 작업이 없으면 부르지 않는다", () => {
    serve(cases.verified);
    render(<ProductVerdictReport taskId="2" active={false} />);
    render(<ProductVerdictReport taskId={null} active />);
    expect(apiFetch).not.toHaveBeenCalled();
  });
});
