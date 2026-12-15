// 제품 접근통제 지도(docs/contracts/product-access-map.md): 파서는 서버가 만든 응답(server-golden: server
// assembleProductAccessMap 으로 뽑은 실제 JSON)을 모두 받고, 서버가 만들 수 없는 값은 응답 전체로 거절한다(#689 방어 파서
// 원칙). 평가 지도 파서와 상태 표를 공유하지 않는다. 화면은 소유 칸을 A 조회 성공으로 읽히지 않게 두고(O1), 확정 단계 결과가
// 없으면 격자 대신 안내만 보인다(O2).

import "@testing-library/jest-dom/vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

// 계정별 진단 현황(account-coverage)도 이 시험 범위가 아니다 — 경로가 없는 서버처럼(404) 구획을 두지 않는다
vi.mock("../live/accountCoverage", async (original) => {
  const real = await original<typeof import("../live/accountCoverage")>();
  const { ApiError: NotInstalled } = await import("@/lib/diagnosis/api");
  return {
    ...real,
    getAccountCoverage: async (): Promise<never> => {
      throw new NotInstalled(404, "not found");
    },
  };
});
vi.mock("@/lib/diagnosis/api", async (original) => ({
  ...(await original<typeof import("@/lib/diagnosis/api")>()),
  apiFetch: vi.fn(),
}));

import { ApiError, apiFetch } from "@/lib/diagnosis/api";
import { running } from "@/lib/diagnosis/diagnosis-url-fixtures";
import { buildCellResolver, checkAccessMapResponse, mapApiAccessMap } from "@/lib/diagnosis/kg";

import {
  isProductAccessMapShapeError,
  PRODUCT_MAP_ANONYMOUS_OPEN_REASON,
  type ProductAccessMap,
  parseProductAccessMap,
  parseProductAccessMapFollowups,
  productMapCellLabel,
  productMapTally,
} from "../live/productAccessMap";
import { resetUrl, useUrl } from "../live/urlDiagnosis";
import { ProductAccessMapSection } from "../views/live/productAccessMapSection";
import { ProductMapGrid } from "../views/live/productAccessMapView";
import { AccessMapPanel } from "../views/live/UrlAccessMapLive";
import golden from "./product-access-map.server-golden.json";

type Json = Record<string, unknown>;
type Golden = Json & { task_id: string; cells: Json[]; resources: Json[]; principals: Json[] };
const cases = golden as unknown as Record<string, Golden>;
const clone = <T,>(v: T): T => JSON.parse(JSON.stringify(v)) as T;
const parse = (raw: Golden) => parseProductAccessMap(raw, raw.task_id);

beforeEach(() => vi.resetAllMocks());
afterEach(cleanup);

const FOLLOWUPS_PATH = /^\/api\/tasks\/([1-9][0-9]*)\/product-access-map\/followups$/;

/** 후속 검토 회차가 없는 원래 작업의 후속 지도 응답(§2.5). */
function noFollowups(taskId: string) {
  return {
    format: "jindo.workbench-product-access-map-followups/v1",
    task_id: taskId,
    followups: [],
    truncated: false,
  };
}

/** 본 지도 경로는 body, 후속 지도 경로는 followups(없으면 빈 목록)를 돌려준다. */
function serve(body: unknown, followups?: unknown) {
  vi.mocked(apiFetch).mockImplementation(async (path) => {
    const f = FOLLOWUPS_PATH.exec(String(path));
    const out = f ? (followups ?? noFollowups(f[1])) : body;
    if (out instanceof Error) throw out;
    return out as never;
  });
}

const mainMapCalls = () =>
  vi.mocked(apiFetch).mock.calls.filter(([p]) => String(p).endsWith("/product-access-map")).length;

/** 셀 하나를 바꾼 복사본. index 는 cells 순서(종류 오름차순 × owner → cross). */
function withCell(name: string, index: number, change: (c: Json) => void): Golden {
  const raw = clone(cases[name]);
  change(raw.cells[index]);
  return raw;
}

function expectRejected(raw: unknown, taskId: string) {
  let err: unknown = null;
  try {
    parseProductAccessMap(raw, taskId);
  } catch (e) {
    err = e;
  }
  expect(isProductAccessMapShapeError(err)).toBe(true);
}

describe("parseProductAccessMap", () => {
  it("서버가 만든 응답 6가지를 모두 받는다", () => {
    expect(Object.keys(cases).sort()).toEqual([
      "completed",
      "completed_skip_mismatch",
      "disabled_reason",
      "hidden",
      "interrupted_suspected",
      "pending",
    ]);
    for (const [name, raw] of Object.entries(cases)) {
      const got = parse(raw);
      expect(got.cells, name).toHaveLength(raw.resources.length * 2);
      expect(got.owner, name).toBe("tester-a");
      expect(got.cross, name).toBe("tester-b");
    }
    const completed = parse(cases.completed);
    expect(completed.cells.map((c) => [c.role, c.resourceType, c.state, c.projectionError])).toEqual([
      ["owner", "document", "owner_control", null],
      ["cross", "document", "confirmed", null],
      ["owner", "note", "owner_control", null],
      ["cross", "note", "unknown", null],
      ["owner", "post", "owner_control", null],
      ["cross", "post", "na", null],
    ]);
    expect(completed.cells[3].verdict?.oracleValue).toBe("undecidable");
    expect(completed.cells[5]).toMatchObject({ applicable: false, naBasis: "declared_shared" });
    expect(parse(cases.pending).confirmation).toBeNull();
    expect(parse(cases.hidden).hiddenRecords).toBe(1);
    expect(parse(cases.disabled_reason).confirmation).toEqual({
      status: "disabled",
      reason: "account_roles_undeclared",
    });
  });

  it("다른 작업 · 다른 형식 · 평가 지도 응답을 받지 않는다", () => {
    expectRejected(cases.completed, "999");
    const fmt = clone(cases.completed);
    fmt.format = "jindo.workbench-product-verdicts/v1";
    expectRejected(fmt, fmt.task_id);
    const axis = clone(cases.completed);
    axis.axis = "vertical";
    expectRejected(axis, axis.task_id);
  });

  it("평가 지도 파서는 제품 지도 상태(owner_control · na)를 받지 않는다(파서 분리)", () => {
    // 평가 지도 모양은 다 맞추고 상태만 제품 값으로 바꾼다 — task_id 검사에서 먼저 던지지 않고 상태 검사까지 가게 한다
    const evalCell = {
      principal: "reader",
      owner_ref: "owner",
      resource_ref: "document:one",
      resource_label: "document:one",
      state: "unknown",
      oracle_value: null,
      applicable: true,
      record_id: null,
      case_ref: null,
      observed_at: null,
      policy_check: "unknown",
      identity_check: "unknown",
      data_check: "unknown",
      same_resource: "unknown",
      owner_normal_data: "unknown",
      cross_normal_data: "unknown",
      nontrivial_data_match: "unknown",
      reflection_excluded: "unknown",
      template_excluded: "unknown",
      reason_codes: [],
      canary_fields: [],
      projection_error: "observation_unavailable",
    };
    const evalBody = (state: string) => ({
      task_id: 41,
      run_ref: "execution-41",
      reset_generation: "reset-1",
      axis: "horizontal",
      policy_version: `kg-fixture/v1:map-snapshot:${"a".repeat(64)}`,
      cells: [{ ...evalCell, state }],
    });
    expect(() => checkAccessMapResponse(evalBody("unknown"), "41")).not.toThrow();
    for (const state of ["owner_control", "na"]) {
      // 평가 경로는 모르는 상태를 칸 단위로 fail-closed(판정 불가 · 미등록 state)로 내린다 — 제품 상태로 칠하지 않는다
      const map = mapApiAccessMap(checkAccessMapResponse(evalBody(state), "41"));
      const cell = buildCellResolver(map.cells)("reader", "document:one");
      expect(cell.decision, state).toBe("unknown");
      expect(cell.projectionError, state).toBe("observation_unavailable");
      const bare = mapApiAccessMap(
        checkAccessMapResponse({ ...evalBody(state), cells: [{ ...evalCell, state, projection_error: null }] }, "41"),
      );
      expect(buildCellResolver(bare.cells)("reader", "document:one"), state).toMatchObject({
        decision: "unknown",
        projectionError: `미등록 state: ${state}`,
      });
    }
    // 제품 응답 통째로는 평가 파서가 받지 않는다(형식 · 칸 모양이 다르다)
    const numeric = { ...clone(cases.completed), task_id: Number(cases.completed.task_id) };
    expect(() => checkAccessMapResponse(numeric, cases.completed.task_id)).toThrow();
  });

  it("confirmable ⇔ owner_only 를 두 방향 다 본다", () => {
    const a = clone(cases.completed);
    a.resources[0].confirmable = false; // 소유자 전용인데 확정 불가
    expectRejected(a, a.task_id);
    const b = clone(cases.completed);
    b.resources[2].confirmable = true; // 공유인데 확정 가능
    expectRejected(b, b.task_id);
  });

  it("축 모양: 계정 둘(owner → cross) · 라벨 다름 · 종류 오름차순 · 칸 전부 순서대로", () => {
    const swapped = clone(cases.completed);
    swapped.principals.reverse();
    expectRejected(swapped, swapped.task_id);
    const same = clone(cases.completed);
    same.principals[1].label = "tester-a";
    expectRejected(same, same.task_id);
    const order = clone(cases.completed);
    order.resources.reverse();
    expectRejected(order, order.task_id);
    const missing = clone(cases.completed);
    missing.cells.pop();
    expectRejected(missing, missing.task_id);
    const moved = clone(cases.completed);
    [moved.cells[0], moved.cells[1]] = [moved.cells[1], moved.cells[0]];
    expectRejected(moved, moved.task_id);
  });

  it("소유 칸은 판정 · 오류 · 적용 근거를 갖지 않는다", () => {
    expectRejected(
      withCell("completed", 0, (c) => {
        c.state = "confirmed";
      }),
      cases.completed.task_id,
    );
    expectRejected(
      withCell("completed", 0, (c) => {
        c.applicable = true;
      }),
      cases.completed.task_id,
    );
    expectRejected(
      withCell("completed", 0, (c) => {
        c.verdict_id = "1";
      }),
      cases.completed.task_id,
    );
  });

  it("공유 칸: na 는 declared_shared 근거와 함께만, 판정을 싣지 않는다", () => {
    expectRejected(
      withCell("completed", 5, (c) => {
        c.na_basis = null;
      }),
      cases.completed.task_id,
    );
    expectRejected(
      withCell("completed", 5, (c) => {
        c.applicable = true;
      }),
      cases.completed.task_id,
    );
    // 결과 파일이 없으면 건너뜀 대조를 하지 않으므로 na_evidence_mismatch 는 나올 수 없다
    expectRejected(
      withCell("pending", 5, (c) => {
        c.state = "unknown";
        c.na_basis = null;
        c.projection_error = "na_evidence_mismatch";
      }),
      cases.pending.task_id,
    );
    expect(parse(cases.completed_skip_mismatch).cells[5]).toMatchObject({
      state: "unknown",
      projectionError: "na_evidence_mismatch",
    });
  });

  it("시험 대상 칸: 오류는 서버 순서대로만(숨김 · 완료 누락 · 관측 없음)", () => {
    // 숨긴 행이 없으면 record_hidden 은 나올 수 없다
    expectRejected(
      withCell("completed_skip_mismatch", 1, (c) => {
        c.projection_error = "record_hidden";
      }),
      cases.completed_skip_mismatch.task_id,
    );
    // 숨긴 행이 있으면 판정 없는 칸은 record_hidden 이다
    expectRejected(
      withCell("hidden", 1, (c) => {
        c.projection_error = "record_missing_after_attempt";
      }),
      cases.hidden.task_id,
    );
    // 완료가 아니면 '완료했는데 누락'은 나올 수 없고, 완료면 '관측 없음'은 나올 수 없다
    expectRejected(
      withCell("interrupted_suspected", 1, (c) => {
        c.projection_error = "record_missing_after_attempt";
      }),
      cases.interrupted_suspected.task_id,
    );
    expectRejected(
      withCell("completed_skip_mismatch", 1, (c) => {
        c.projection_error = "observation_unavailable";
      }),
      cases.completed_skip_mismatch.task_id,
    );
    // 오류 칸은 판정 값을 싣지 않는다
    expectRejected(
      withCell("hidden", 1, (c) => {
        c.oracle_value = "confirmed";
      }),
      cases.hidden.task_id,
    );
  });

  it("판정 칸: 상태와 오라클 값이 맞아야 하고, 확정은 세 검사 yes 뿐", () => {
    expectRejected(
      withCell("completed", 1, (c) => {
        c.state = "suspected";
      }),
      cases.completed.task_id,
    );
    expectRejected(
      withCell("completed", 1, (c) => {
        (c.checks as Json).data = "no";
      }),
      cases.completed.task_id,
    );
    expectRejected(
      withCell("completed", 1, (c) => {
        c.oracle_value = "allowed";
      }),
      cases.completed.task_id,
    );
    expectRejected(
      withCell("completed", 1, (c) => {
        c.record_status = "policy_source_unavailable";
      }),
      cases.completed.task_id,
    );
    expectRejected(
      withCell("completed", 1, (c) => {
        c.evidence_seal = { status: "inclusion_failed", reason: null };
      }),
      cases.completed.task_id,
    );
    expectRejected(
      withCell("completed", 3, (c) => {
        c.state = "confirmed";
      }),
      cases.completed.task_id,
    );
  });
});

describe("ProductAccessMapSection — 격자 보기(기본)", () => {
  it("종류 × A/B 격자: 소유 칸은 중립 문구, 확정 · 판정 불가 · 공유 선언을 서버 상태대로(평가 지도와 같은 글)", async () => {
    serve(cases.completed);
    render(<ProductAccessMapSection taskId={cases.completed.task_id} active />);
    const table = await screen.findByRole("table", { name: "자원 종류 × 소유 / 교차 계정 제품 접근통제 격자" });
    expect(within(table).getByRole("columnheader", { name: /tester-a\s*소유\(A\)/ })).toBeInTheDocument();
    expect(within(table).getByRole("columnheader", { name: /tester-b\s*교차\(B\)/ })).toBeInTheDocument();
    const doc = within(table).getByRole("row", { name: /document/ });
    expect(doc).toHaveTextContent("소유 계정(선언) / 판정 대상 아님");
    expect(doc).toHaveTextContent("취약 확정");
    // 근거 체크포인트는 있는데 봉인 확인 기록이 없으면 봉인 미확인을 칸에 보인다(지운 예전 표 시험이 보던 것)
    expect(doc.querySelector("[data-seal='unconfirmed']")).toHaveTextContent("봉인 미확인");
    // 소유 칸이 성공 · 정상처럼 보이지 않는다
    expect(doc).not.toHaveTextContent(/성공|정상|통과/);
    expect(within(table).getByRole("row", { name: /note/ })).toHaveTextContent("판정 불가");
    expect(within(table).getByRole("row", { name: /post/ })).toHaveTextContent("— (공유 선언)");
    const counts = screen.getByTestId("product-map-counts");
    expect(counts).toHaveTextContent("취약 확정 1");
    expect(counts.querySelector("[data-tally='undecidable']")).toHaveTextContent("판정 불가(저장 판정) 1");
    expect(counts.querySelector("[data-tally='no_verdict']")).toBeNull();
  });

  it("읽기 기반 확정 칸(#1198 뒤 서버가 보냄)도 응답을 버리지 않고 확정으로 그린다", async () => {
    const raw = withCell("completed", 1, (c) => {
      c.oracle_reason_codes = ["policy_deny_resolved", "read_subjects_member_verified", "object_owner_data_exposed"];
    });
    expect(parse(raw).cells[1].verdict?.oracleReasonCodes).toContain("read_subjects_member_verified");
    serve(raw);
    render(<ProductAccessMapSection taskId={raw.task_id} active />);
    const table = await screen.findByRole("table", { name: /제품 접근통제 격자/ });
    expect(within(table).getByRole("row", { name: /document/ })).toHaveTextContent("취약 확정");
    expect(screen.getByTestId("product-map-counts").querySelector("[data-tally='confirmed']")).toHaveTextContent(
      "취약 확정 1",
    );
  });

  it("합계 칩은 저장된 판정 불가와 판정 없는 칸을 합치지 않는다", async () => {
    serve(cases.interrupted_suspected);
    render(<ProductAccessMapSection taskId={cases.interrupted_suspected.task_id} active />);
    const counts = await screen.findByTestId("product-map-counts");
    expect(counts.querySelector("[data-tally='suspected']")).toHaveTextContent("취약 의심 1");
    expect(counts.querySelector("[data-tally='no_verdict']")).toHaveTextContent("판정 기록 / 근거 없음 1");
    expect(counts.querySelector("[data-tally='undecidable']")).toBeNull();
    // 관측 근거 없음 문구는 원인(확정 단계 미완료)을 추정하지 않는다
    const doc = screen.getByRole("row", { name: /document/ });
    expect(doc).toHaveTextContent("관측 근거 없음");
    expect(doc).not.toHaveTextContent("미완료");
  });

  it("확정 단계 결과가 없으면 격자 대신 안내만", async () => {
    serve(cases.pending);
    render(<ProductAccessMapSection taskId={cases.pending.task_id} active />);
    expect(await screen.findByTestId("product-map-pending")).toHaveTextContent("확정 단계가 끝나면");
    expect(screen.queryByRole("table")).toBeNull();
    // 안내 화면에서도 다시 읽을 수 있다 — 확정 단계가 끝나면 같은 화면에서 격자로 바뀐다
    serve({ ...clone(cases.completed), task_id: cases.pending.task_id });
    screen.getByRole("button", { name: "제품 지도 다시 읽기" }).click();
    expect(await screen.findByRole("table", { name: /제품 접근통제 격자/ })).toBeInTheDocument();
    expect(mainMapCalls()).toBe(2);
  });

  it("숨긴 행 건수와 칸의 '숨긴 판정일 수 있음'을 보이고, 판정 없음을 안전으로 칠하지 않는다", async () => {
    serve(cases.hidden);
    render(<ProductAccessMapSection taskId={cases.hidden.task_id} active />);
    const table = await screen.findByRole("table", { name: /제품 접근통제 격자/ });
    expect(screen.getByRole("note")).toHaveTextContent("판정 기록 무결성 확인 실패 1건");
    expect(within(table).getByRole("row", { name: /document/ })).toHaveTextContent("숨긴 판정이 이 종류일 수 있음");
  });

  it("409 는 사유별 안내, 404 는 구획 없음, 형식 오류는 경고", async () => {
    serve(new ApiError(409, "product_access_map_roles_undeclared"));
    const a = render(<ProductAccessMapSection taskId="2" active />);
    expect(await screen.findByRole("note")).toHaveTextContent("계정 역할이 없어");
    expect(screen.queryByRole("alert")).toBeNull();
    a.unmount();
    serve(new ApiError(404, "not found"));
    const b = render(<ProductAccessMapSection taskId="2" active />);
    await waitFor(() => expect(apiFetch).toHaveBeenCalled());
    await waitFor(() => expect(b.container).toBeEmptyDOMElement());
    b.unmount();
    serve({ format: "nope" });
    render(<ProductAccessMapSection taskId="2" active />);
    expect(await screen.findByRole("alert")).toHaveTextContent("응답 형식을 확인하지 못해");
  });

  it("VAmPI 수용 실측 모양(종류 2: 소유자 전용 1 · 공유 1, 확정 단계 완료)을 칸 상태별 건수 그대로 그린다", async () => {
    // docs/evaluation/ui-vampi-rehearsal-1123-results.md §3.4: 4칸 = owner_control 2 · confirmed 1 · na 1, 숨긴 기록 0,
    // 봉인 confirmed. 서버 golden 'completed'에서 판정 불가 종류(note)를 뺀 것 — 같은 서버가 종류 2개 선언에서 만드는 모양이다.
    // 라벨 · 종류 이름은 합성 값이다(실측 값은 넣지 않는다).
    const raw = clone(cases.completed);
    raw.resources = raw.resources.filter((r) => r.resource_type !== "note");
    raw.cells = raw.cells.filter((c) => c.resource_type !== "note");
    raw.cells[1].evidence_seal = { status: "confirmed", reason: null };
    serve(raw);
    render(<ProductAccessMapSection taskId={raw.task_id} active />);
    const table = await screen.findByRole("table", { name: /제품 접근통제 격자/ });
    expect(within(table).getAllByRole("row")).toHaveLength(1 + 2);
    const states = [...table.querySelectorAll("[data-state]")].map((el) => el.getAttribute("data-state"));
    expect(states.filter((x) => x === "owner_control")).toHaveLength(2);
    expect(states.filter((x) => x === "confirmed")).toHaveLength(1);
    expect(states.filter((x) => x === "na")).toHaveLength(1);
    expect(states).toHaveLength(4);
    expect(table.querySelector("[data-seal]")).toBeNull();
    // 합계 칩은 교차 칸만: 확정 1 · 공유 선언 1, 판정 불가 · 근거 없음 칩은 없다
    const counts = screen.getByTestId("product-map-counts");
    expect([...counts.querySelectorAll("[data-tally]")].map((el) => el.getAttribute("data-tally"))).toEqual([
      "confirmed",
      "na",
    ]);
    expect(counts.querySelector("[data-tally='confirmed']")).toHaveTextContent("취약 확정 1");
    expect(counts.querySelector("[data-tally='na']")).toHaveTextContent("— (공유 선언) 1");
    expect(screen.queryByText(/무결성 확인 실패/)).toBeNull();
  });

  it("탭이 안 보이거나 작업이 없으면 부르지 않는다", () => {
    serve(cases.completed);
    render(<ProductAccessMapSection taskId="2" active={false} />);
    render(<ProductAccessMapSection taskId={null} active />);
    expect(apiFetch).not.toHaveBeenCalled();
  });
});

// 인증 없이 열림(결정안 unauthenticated-owner-data-decision §3, 민준 결정 2026-12-09): B 칸은 확정(빨강) 그대로, 딱지만
// '인증 없이 열림', 교차 확정 합계에서 빼고 따로 센다. 파서가 이 사유를 받는 건 #1226 몫이라 여기선 파싱한 지도를 고쳐 쓴다.
describe("인증 없이 열림 확정 칸", () => {
  /** completed 지도의 document B 칸(확정)을 인증 없이 열림 판정으로 바꾼 것. note B 칸(판정 불가)도 같은 사유를 달아 확정만 바뀌는지 본다. */
  function anonymousMap(): ProductAccessMap {
    const map = parse(cases.completed);
    const reasons = ["policy_deny_resolved", "read_subjects_member_verified", PRODUCT_MAP_ANONYMOUS_OPEN_REASON];
    for (const i of [1, 3]) {
      const v = map.cells[i].verdict;
      if (!v) throw new Error(`golden completed cells[${i}] 판정 없음`);
      map.cells[i] = { ...map.cells[i], verdict: { ...v, oracleReasonCodes: reasons } };
    }
    return map;
  }

  it("합계: 교차 확정에서 빼고 '인증 없이 열림'으로 따로 세고, 확정이 아닌 칸·소유 칸은 그대로", () => {
    const map = anonymousMap();
    expect(map.cells.map(productMapTally)).toEqual([null, "anonymous_open", null, "undecidable", null, "na"]);
    expect(map.cells.map(productMapCellLabel)).toEqual([
      "소유 계정(선언) / 판정 대상 아님",
      "인증 없이 열림",
      "소유 계정(선언) / 판정 대상 아님",
      "판정 불가",
      "소유 계정(선언) / 판정 대상 아님",
      "— (공유 선언)",
    ]);
    // 같은 사유 없는 확정은 취약 확정 그대로
    const plain = parse(cases.completed);
    expect(productMapTally(plain.cells[1])).toBe("confirmed");
    expect(productMapCellLabel(plain.cells[1])).toBe("취약 확정");
  });

  it("격자: 칸은 확정 색 · 딱지 '인증 없이 열림', 합계 칩은 확정 대신 인증 없이 열림 1", () => {
    render(<ProductMapGrid map={anonymousMap()} reload={null} />);
    const table = screen.getByRole("table", { name: /제품 접근통제 격자/ });
    const doc = within(table).getByRole("row", { name: /document/ });
    const cell = doc.querySelector("[data-state='confirmed']");
    expect(cell).toHaveTextContent("인증 없이 열림");
    expect(cell).not.toHaveTextContent("취약 확정");
    const counts = screen.getByTestId("product-map-counts");
    expect([...counts.querySelectorAll("[data-tally]")].map((el) => el.getAttribute("data-tally"))).toEqual([
      "anonymous_open",
      "undecidable",
      "na",
    ]);
    expect(counts.querySelector("[data-tally='anonymous_open']")).toHaveTextContent("인증 없이 열림 1");
    expect(counts.querySelector("[data-tally='confirmed']")).toBeNull();
  });
});

describe("접근통제 지도 패널 연결", () => {
  it("평가 지도가 409(KG 미등록)여도 같은 task 의 제품 지도를 따로 보인다", async () => {
    resetUrl();
    useUrl.setState({ job: running, verified: true });
    const body = clone(cases.completed);
    body.task_id = running.task_id as string;
    vi.mocked(apiFetch).mockImplementation(async (path) => {
      if (path === `/api/tasks/${running.task_id}/access-map`) throw new ApiError(409, "kg_unregistered");
      if (path === `/api/tasks/${running.task_id}/product-access-map`) return body as never;
      if (path === `/api/tasks/${running.task_id}/product-access-map/followups`)
        return noFollowups(running.task_id as string) as never;
      throw new Error(`unexpected ${String(path)}`);
    });
    render(<AccessMapPanel active />);
    expect(await screen.findByRole("table", { name: /제품 접근통제 격자/ })).toBeInTheDocument();
    // 409는 오류 경고가 아니라 안내로 보인다(1차 리허설 F7) — 뜻(KG 미등록)은 그대로
    expect(screen.getByText(/KG 미등록/)).toBeInTheDocument();
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.queryByRole("table", { name: "신원 × 자원 접근통제 격자" })).toBeNull();
    // 예전 제품 판정 목록 경로는 지도 화면에서 부르지 않는다
    expect(vi.mocked(apiFetch).mock.calls.some(([p]) => String(p).endsWith("/product-verdicts"))).toBe(false);
  });
});

describe("후속 검토 지도(§2.5)", () => {
  /** 원래 작업 9 · 후보 30 의 후속 회차(작업 4) 지도 하나와, 지도를 만들지 못한 후보 31(작업 5) 하나. */
  function followups(): Json {
    const map = { ...clone(cases.completed), task_id: "4" };
    return {
      format: "jindo.workbench-product-access-map-followups/v1",
      task_id: "9",
      followups: [
        {
          candidate_ref: "candidate-30",
          followup_task_id: "4",
          requested_at: "2026-12-02T10:10:00Z",
          map,
          error: null,
        },
        {
          candidate_ref: "candidate-31",
          followup_task_id: "5",
          requested_at: "2026-12-02T10:12:00Z",
          map: null,
          error: "product_access_map_no_declaration",
        },
      ],
      truncated: false,
    };
  }

  function expectFollowupsRejected(raw: unknown, taskId = "9") {
    let err: unknown = null;
    try {
      parseProductAccessMapFollowups(raw, taskId);
    } catch (e) {
      err = e;
    }
    expect(isProductAccessMapShapeError(err)).toBe(true);
  }

  it("파서: 회차 지도는 그 후속 작업 ID로 본 지도 파서를 그대로 거치고, 오류 항목은 코드만 받는다", () => {
    const got = parseProductAccessMapFollowups(followups(), "9");
    expect(got.followups.map((f) => [f.candidateRef, f.followupTaskId, f.map?.taskId ?? null, f.error])).toEqual([
      ["candidate-30", "4", "4", null],
      ["candidate-31", "5", null, "product_access_map_no_declaration"],
    ]);
    expect(got.truncated).toBe(false);
  });

  it("파서: 다른 작업 · 회차 지도 작업 불일치 · 지도와 오류 동시 · 같은 후보 두 번 · 원래 작업과 같은 후속 작업을 받지 않는다", () => {
    expectFollowupsRejected(followups(), "8");
    const wrongMapTask = followups();
    ((wrongMapTask.followups as Json[])[0].map as Json).task_id = "5";
    expectFollowupsRejected(wrongMapTask);
    const both = followups();
    (both.followups as Json[])[1].map = (both.followups as Json[])[0].map;
    expectFollowupsRejected(both);
    const neither = followups();
    (neither.followups as Json[])[0].map = null;
    expectFollowupsRejected(neither);
    const dup = followups();
    (dup.followups as Json[])[1].candidate_ref = "candidate-30";
    expectFollowupsRejected(dup);
    const self = followups();
    (self.followups as Json[])[1].followup_task_id = "9";
    expectFollowupsRejected(self);
    const badRef = followups();
    (badRef.followups as Json[])[1].candidate_ref = "product-verdict-1";
    expectFollowupsRejected(badRef);
    // 회차 지도 안의 모양 오류도 응답 전체로 거절한다
    const badCell = followups();
    (((badCell.followups as Json[])[0].map as Golden).cells[0] as Json).state = "confirmed";
    expectFollowupsRejected(badCell);
  });

  it("원래 작업 지도가 선언 없음(409)이어도 후속 회차 지도를 같은 격자로, 못 만든 회차는 사유를 보인다", async () => {
    serve(new ApiError(409, "product_access_map_no_declaration"), followups());
    render(<ProductAccessMapSection taskId="9" active />);
    const first = await screen.findByRole("region", { name: "후속 검토 지도 후보 #30" });
    expect(within(first).getByRole("heading")).toHaveTextContent("후보 #30 / 후속 작업 #4");
    // 본 지도 안내(선언 없음)와 후속 지도를 같은 것으로 읽지 않게 묶음 머리말이 한 번 붙는다
    expect(screen.getAllByText("아래는 사용자가 고른 후속 검토 회차의 지도예요.")).toHaveLength(1);
    const table = within(first).getByRole("table", { name: /제품 접근통제 격자/ });
    expect(within(table).getByRole("row", { name: /document/ })).toHaveTextContent("취약 확정");
    const second = screen.getByRole("region", { name: "후속 검토 지도 후보 #31" });
    expect(within(second).queryByRole("table")).toBeNull();
    expect(within(second).getByRole("note")).toHaveTextContent("재현 검증 기준 없이 시작해");
    // 후속 검토 지도가 있으면 본 지도 자리의 '아직 그릴 지도가 없다' 안내는 두지 않는다(경고도 아님)
    expect(screen.queryByText(/아직 재현 검증을 마친 접근통제 후보가 없어/)).toBeNull();
    expect(screen.queryByRole("alert")).toBeNull();
    // 보기 전환은 후속 회차 지도에도 같이 적용되고 다시 읽지 않는다
    const calls = vi.mocked(apiFetch).mock.calls.length;
    fireEvent.click(screen.getByRole("button", { name: "그래프" }));
    expect(within(first).getByTestId("product-kg-graph")).toBeInTheDocument();
    expect(within(first).queryByRole("table")).toBeNull();
    expect(vi.mocked(apiFetch).mock.calls.length).toBe(calls);
  });

  // 정책 선언 화면을 뺀 뒤(사용자 12/15) 최초 회차 본 지도는 늘 동결본 없음(409)이다 — '만들 수 없다'는 오류 글 대신 재현 검증으로 이끈다
  it("후속 검토 지도가 아직 없으면 본 지도 자리에 재현 검증 안내를 두고, 다시 읽기는 후속 목록을 다시 읽는다", async () => {
    serve(new ApiError(409, "product_access_map_no_declaration"));
    render(<ProductAccessMapSection taskId="9" active />);
    const note = await screen.findByRole("note");
    expect(note).toHaveTextContent("아직 재현 검증을 마친 접근통제 후보가 없어 그릴 지도가 없어요");
    expect(note).toHaveTextContent("접근통제(IDOR) 후보를 골라 재현 검증을 마치면");
    expect(note).not.toHaveTextContent(/만들 수 없습니다/);
    expect(screen.queryByRole("alert")).toBeNull();
    const followupCalls = () => vi.mocked(apiFetch).mock.calls.filter(([p]) => FOLLOWUPS_PATH.test(String(p))).length;
    const before = followupCalls();
    serve(new ApiError(409, "product_access_map_no_declaration"), followups());
    fireEvent.click(within(note).getByRole("button", { name: "제품 지도 다시 읽기" }));
    await screen.findByRole("region", { name: "후속 검토 지도 후보 #30" });
    expect(followupCalls()).toBe(before + 1);
    expect(screen.queryByText(/아직 재현 검증을 마친 접근통제 후보가 없어/)).toBeNull();
  });

  // 선언 없이 돈 후속 검토(계약 §2.1, selected-access-review §4-3): 축은 검토 명세로 만든 계획 선언 동결본 — 행은 그 후보의 조회 객체,
  // 열은 실제로 쓴 소유 · 교차 계정. 칸은 지금처럼 저장된 판정에서만 칠한다
  it("검토 명세 출처의 후속 회차 지도는 출처 줄과 행 이름을 재현 검증 기준으로 보인다", async () => {
    const map = { ...clone(cases.completed), task_id: "4" } as Golden;
    (map.policy_source as Json).basis = "review_spec";
    map.resources = [{ resource_type: "candidate_30", sharing: "owner_only", confirmable: true }];
    map.cells = (map.cells as Json[])
      .filter((c) => c.resource_type === "document")
      .map((c) => ({ ...c, resource_type: "candidate_30" }));
    const raw = followups();
    (raw.followups as Json[])[0].map = map;
    (raw.followups as Json[]).pop();
    serve(new ApiError(409, "product_access_map_no_declaration"), raw);
    render(<ProductAccessMapSection taskId="9" active />);
    const first = await screen.findByRole("region", { name: "후속 검토 지도 후보 #30" });
    expect(first).toHaveTextContent("출처: 재현 검증 기준");
    expect(first).not.toHaveTextContent("출처: 정책 선언");
    const table = within(first).getByRole("table", { name: /제품 접근통제 격자/ });
    const row = within(table).getByRole("row", { name: /후보 #30 조회 객체/ });
    expect(row).toHaveTextContent("소유자만(재현 검증 기준)");
    expect(row).toHaveTextContent("취약 확정");
    // 알 수 없는 출처 값은 받지 않는다
    (map.policy_source as Json).basis = "model";
    expect(() => parseProductAccessMap(map, "4")).toThrow();
  });

  it("후속 회차가 없으면 구획을 덧붙이지 않고, 목록을 못 읽으면 본 지도와 따로 경고한다", async () => {
    serve(cases.completed);
    const a = render(<ProductAccessMapSection taskId={cases.completed.task_id} active />);
    await screen.findByRole("table", { name: /제품 접근통제 격자/ });
    expect(screen.queryByRole("region", { name: /후속 검토 지도/ })).toBeNull();
    expect(screen.queryByText(/사용자가 고른 후속 검토 회차의 지도/)).toBeNull();
    a.unmount();
    serve(cases.completed, new ApiError(503, "product_access_map_unavailable"));
    render(<ProductAccessMapSection taskId={cases.completed.task_id} active />);
    expect(await screen.findByRole("alert")).toHaveTextContent("후속 검토 지도: 제품 지도 서비스가 응답하지 않거나");
    expect(screen.getByRole("table", { name: /제품 접근통제 격자/ })).toBeInTheDocument();
  });
});
