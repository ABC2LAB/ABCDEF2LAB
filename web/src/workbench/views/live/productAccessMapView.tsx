"use client";

// 제품 접근통제 지도의 격자 보기 · 공통 틀 (계약 docs/contracts/product-access-map.md §3). 행 = 정책 선언 동결본의 자원 종류, 열 = 소유(A) ·
// 교차(B) 시험 계정. 평가 KG 격자와 출처가 달라 한 격자에 섞지 않고 따로 둔다. 칸 상태는 서버가 정한 그대로 그리고
// 화면이 색을 추정하지 않는다. 소유 칸은 '선언이 정한 소유 계정'이지 A 조회 성공이 아니다(O1) — 중립색으로 둔다.
// 확정 단계 결과가 아직 없으면(confirmation=null) 격자 대신 안내만 보인다(O2).
// ※ 운영자 전용: 내보내기 · 공유 · 모델 입력에 넣지 않는다(지도 화면 고지 그대로).

import type { CSSProperties, ReactNode } from "react";

import { ApiError } from "@/lib/diagnosis/api";

import { cx } from "../../lib/cx";
import { dateTimeOf } from "../../live/map";
import {
  getProductAccessMap,
  getProductAccessMapFollowups,
  isProductAccessMapShapeError,
  PRODUCT_MAP_ERROR_TEXT,
  PRODUCT_MAP_TALLY_ORDER,
  PRODUCT_MAP_TALLY_TEXT,
  type ProductAccessMap,
  type ProductAccessMapFollowups,
  type ProductMapCell,
  type ProductMapState,
  type ProductMapTally,
  productMapCellLabel,
  productMapTally,
} from "../../live/productAccessMap";
import { EVIDENCE_SEAL_TEXT } from "../../live/productVerdicts";
import { type Poll, usePoll } from "../../live/usePoll";
import { verdictReasonText } from "../../live/verdictReasons";
import { Icon } from "../../ui/icons";
import s from "../../workbench.module.css";

/** 칸 색: 평가 지도와 같은 workbench 토큰. 확정 · 의심은 다른 색, 정상색(초록)은 쓰지 않는다(절대규칙 5). */
const STATE_STYLE: Record<ProductMapState, CSSProperties> = {
  confirmed: { background: "var(--crit-bg)", color: "var(--crit)", borderColor: "var(--crit)" },
  suspected: { background: "var(--mid-bg)", color: "var(--mid)", borderColor: "var(--mid)" },
  unknown: { background: "var(--und-bg)", color: "var(--und)", borderColor: "var(--rule-2)" },
  na: { background: "var(--well)", color: "var(--ink-3)", borderColor: "var(--rule)" },
  // 소유 칸은 판정이 아니다 — 채우지 않고 점선으로 '판정 대상 아님'을 드러낸다.
  owner_control: {
    background: "transparent",
    color: "var(--ink-3)",
    borderColor: "var(--rule-2)",
    borderStyle: "dashed",
  },
};
/** 합계 칩 색. 판정 없는 칸은 판단불가 판정과 같은 색이되 점선으로 갈라 보인다. */
const TALLY_STYLE: Record<ProductMapTally, CSSProperties> = {
  confirmed: STATE_STYLE.confirmed,
  anonymous_open: STATE_STYLE.confirmed,
  suspected: STATE_STYLE.suspected,
  undecidable: STATE_STYLE.unknown,
  no_verdict: { ...STATE_STYLE.unknown, borderStyle: "dashed" },
  na: STATE_STYLE.na,
};

export const wrapStyle: CSSProperties = { overflowX: "auto", marginTop: 10 };
export const tableStyle: CSSProperties = { borderCollapse: "collapse", width: "100%", fontSize: 13 };
export const thCol: CSSProperties = {
  textAlign: "center",
  padding: "6px 10px",
  borderBottom: "2px solid var(--rule-2)",
  color: "var(--ink-2)",
  fontWeight: 600,
};
export const thRow: CSSProperties = {
  textAlign: "left",
  padding: "6px 10px",
  borderBottom: "1px solid var(--rule)",
  whiteSpace: "nowrap",
  color: "var(--ink)",
  fontWeight: 600,
};
export const tdStyle: CSSProperties = {
  padding: "4px 6px",
  borderBottom: "1px solid var(--rule)",
  textAlign: "center",
};
// 위 표 뼈대(wrapStyle 등)는 계정별 진단 현황 표(accountCoverageSection)가 쓴다. 제품 격자는 평가 지도 격자와 같은
// .amg-* 모양(사용자 12/16 '둘 다 새 모양') — 칸은 상태 색으로 채운 네모, 집계는 표 위 한 줄, 범례는 표 밑 한 줄.

/** 탭이 보일 때만, 작업마다 한 번 읽는다(저장 자료라 다시 읽기 버튼으로만 갱신). */
export function useProductAccessMap(taskId: string | null, active: boolean): Poll<ProductAccessMap> {
  return usePoll((signal) => getProductAccessMap(taskId as string, signal), [taskId], {
    enabled: active && !!taskId,
  });
}

/** 원래 작업에서 고른 후속 검토 회차들의 지도(§2.5). 본 지도와 같은 때(탭이 보일 때 · 작업마다 한 번) 읽는다. */
export function useProductAccessMapFollowups(taskId: string | null, active: boolean): Poll<ProductAccessMapFollowups> {
  return usePoll((signal) => getProductAccessMapFollowups(taskId as string, signal), [taskId], {
    enabled: active && !!taskId,
  });
}

/** 404 = 제품 관리 중계가 아니라 이 경로가 없다(소스 서버 등) → 구획을 두지 않는다. */
export function notInstalled(error: unknown): boolean {
  return error instanceof ApiError && error.status === 404;
}

/** 409 는 오류가 아니라 '이 점검에는 제품 지도를 만들 근거가 없다'는 안내다(§2.4). */
const CONFLICT_TEXT: Record<string, string> = {
  product_access_map_no_declaration: "이 점검은 정책 선언 없이 시작해 제품 지도를 만들 수 없습니다.",
  product_access_map_roles_undeclared: "정책 선언에 소유 / 교차 계정 역할이 없어 제품 지도를 만들 수 없습니다.",
  product_access_map_binding_unavailable: "이 점검에 결속된 회차가 없어 제품 지도를 읽을 수 없습니다.",
};

/** 후속 회차 하나의 지도를 만들지 못한 사유(응답 항목의 오류 코드). 409 류 안내는 본 지도와 같은 글이다. */
export function followupFailText(code: string): { text: string; warn: boolean } {
  const conflict = CONFLICT_TEXT[code];
  if (conflict) return { text: conflict, warn: false };
  const text: Record<string, string> = {
    product_access_map_integrity_failed: "제품 지도 기록이 서로 맞지 않거나 상한을 넘어 표시하지 않습니다.",
    product_access_map_unavailable: "제품 지도 서비스가 응답하지 않거나 당시 정책 선언을 확인하지 못했습니다.",
  };
  return { text: text[code] ?? "후속 검토 지도를 읽지 못했습니다.", warn: true };
}

/** 지도 응답 전체를 읽지 못한 사유. 본 지도와 후속 검토 지도 목록이 같은 글을 쓴다. */
export function failText(error: unknown): { text: string; warn: boolean } {
  if (isProductAccessMapShapeError(error))
    return { text: "제품 지도 응답 형식을 확인하지 못해 표시하지 않습니다.", warn: true };
  const status = error instanceof ApiError ? error.status : 0;
  if (status === 409) {
    const code = error instanceof ApiError ? error.message : "";
    return { text: CONFLICT_TEXT[code] ?? "이 점검에는 제품 지도 범위가 없습니다.", warn: false };
  }
  const text: Record<number, string> = {
    0: "제품 지도를 읽지 못했습니다(연결 실패).",
    401: "제품 지도를 읽지 못했습니다 / 다시 로그인해 주세요.",
    403: "이 점검의 제품 지도를 볼 권한이 없거나 승인이 바뀌었습니다.",
    422: "제품 지도 기록이 서로 맞지 않거나 상한을 넘어 표시하지 않습니다.",
    503: "제품 지도 서비스가 응답하지 않거나 당시 정책 선언을 확인하지 못했습니다.",
  };
  return { text: text[status] ?? `제품 지도를 읽지 못했습니다 (HTTP ${status}).`, warn: true };
}

/**
 * 제품 지도 응답의 오류 · 불러오는 중 · 확정 단계 전 안내를 지도와 그래프가 같은 글로 보이게 하는 틀(계약 §3 · §5.3).
 * 그릴 수 있을 때만 children(map, reload)을 부른다.
 */
export function ProductMapBody({
  poll,
  children,
}: {
  poll: Poll<ProductAccessMap>;
  children: (map: ProductAccessMap, reload: ReactNode) => ReactNode;
}) {
  if (poll.error) {
    const { text, warn } = failText(poll.error);
    return (
      <div className={cx(s.note, warn && s.warn)} role={warn ? "alert" : "note"}>
        <Icon name={warn ? "alert" : "info"} />
        <span className={s["lv-grow"]}>{text}</span>
        <button className={cx(s.btn, s.sm)} type="button" onClick={poll.reload}>
          제품 지도 다시 읽기
        </button>
      </div>
    );
  }
  const map = poll.data;
  if (!map)
    return (
      <p className={s.empty} role="status">
        제품 지도를 불러오는 중…
      </p>
    );
  // 저장 자료라 주기 조회를 하지 않는다. 확정 단계가 끝난 뒤 · 읽은 직후에 끝난 경우를 위해 다시 읽기 버튼을 늘 둔다.
  const reload = (
    <button className={cx(s.btn, s.sm)} type="button" onClick={poll.reload}>
      제품 지도 다시 읽기
    </button>
  );
  if (!map.confirmation)
    return (
      <div className={s.note} role="note" data-testid="product-map-pending">
        <Icon name="info" />
        <span className={s["lv-grow"]}>
          확정 단계가 끝나면 교차 계정 결과가 채워집니다. 아직 확정 단계 결과가 없습니다(진행 중이거나 시작 전).
        </span>
        {reload}
      </div>
    );
  return <>{children(map, reload)}</>;
}

/** 격자, 그래프 위 공통 줄: 판정별 수(교차 칸만), 다시 읽기, 숨긴 기록 경고. 출처 줄은 뺐다(사용자 12/16 '제품 출처 문장도 다'). */
export function ProductMapSummary({ map, reload }: { map: ProductAccessMap; reload: ReactNode }) {
  const tallies = map.cells.map(productMapTally);
  const counts = PRODUCT_MAP_TALLY_ORDER.map((t) => [t, tallies.filter((x) => x === t).length] as const).filter(
    ([, n]) => n > 0,
  );
  // 판정별 수와 다시 읽기를 한 줄에(사용자 12/16) — 버튼은 줄 오른쪽 끝
  return (
    <>
      <div className={s["amg-head"]}>
        {counts.length ? (
          <span className={s["amg-head"]} data-testid="product-map-counts">
            {counts.map(([t, n]) => (
              <span key={t} className={s["amg-count"]} style={TALLY_STYLE[t]} data-tally={t}>
                {PRODUCT_MAP_TALLY_TEXT[t]} <b>{n}</b>
              </span>
            ))}
          </span>
        ) : null}
        <span className={s["amg-act"]}>{reload}</span>
      </div>
      {map.hiddenRecords ? (
        <p className={cx(s.note, s.warn)} role="note">
          <Icon name="alert" />
          <span>{`판정 기록 무결성 확인 실패 ${map.hiddenRecords}건 / 값과 자원 종류를 숨겨 칸에 두지 않습니다`}</span>
        </p>
      ) : null}
    </>
  );
}

/** 격자 보기: 행 = 자원 종류, 열 = 계정 A(소유) / 계정 B(교차). 접근통제 지도 구획(productAccessMapSection)이 그래프 보기와 바꿔 쓴다. */
export function ProductMapGrid({ map, reload }: { map: ProductAccessMap; reload: ReactNode }) {
  return (
    <>
      <ProductMapSummary map={map} reload={reload} />
      <div className={s["amg-wrap"]}>
        <table className={s.amg} aria-label="자원 종류 × 소유 / 교차 계정 제품 접근통제 격자">
          <thead>
            <tr>
              <th scope="col">자원 종류</th>
              <th scope="col">
                계정 A<small className={s["amg-sub"]}>{map.owner} / 소유</small>
              </th>
              <th scope="col">
                계정 B<small className={s["amg-sub"]}>{map.cross} / 교차</small>
              </th>
            </tr>
          </thead>
          <tbody>
            {map.resources.map((r) => (
              <tr key={r.resourceType}>
                <th scope="row">
                  <span className={s.mono}>{r.resourceType}</span>
                  <small className={s["amg-sub"]}>{r.sharing === "shared" ? "공유 선언" : "소유자 전용 선언"}</small>
                </th>
                {(["owner", "cross"] as const).map((role) => {
                  const cell = map.cells.find((x) => x.resourceType === r.resourceType && x.role === role);
                  return (
                    <td key={role} className={s["amg-td"]}>
                      {cell ? <Cell cell={cell} /> : null}
                    </td>
                  );
                })}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <Legend cells={map.cells} />
    </>
  );
}

/** 표 밑 한 줄 범례: 격자에 나온 칸 글만, 칸과 같은 색으로(같은 글은 한 번). */
function Legend({ cells }: { cells: ProductMapCell[] }) {
  const seen = new Map<string, ProductMapState>();
  for (const c of cells) {
    const label = productMapCellLabel(c);
    if (!seen.has(label)) seen.set(label, c.state);
  }
  return (
    <ul className={s["amg-legend"]} aria-label="범례">
      {[...seen].map(([label, state]) => (
        <li key={label}>
          <span aria-hidden="true" className={s["amg-sw"]} style={STATE_STYLE[state]} />
          <span>{label}</span>
        </li>
      ))}
    </ul>
  );
}

/**
 * 칸엔 판정 이름만(사용자 12/16). 판정 번호, 관찰 시각, 사유는 마우스 글로 옮겼다. 판정 없는 칸의 투영 오류 문구와 봉인 미확인은
 * 칸에 남긴다 — 저장된 판정 불가와 판정 없는 칸을 한 글로 합치지 않고(아래), 무결성 경고를 숨기지 않으려고.
 */
function Cell({ cell }: { cell: ProductMapCell }) {
  const v = cell.verdict;
  // 판정 불가는 저장 판정이면 판정 번호 · 사유를, 판정 없는 칸이면 투영 오류 문구를 붙여 가른다(둘을 합치지 않는다).
  const label = productMapCellLabel(cell);
  const reasons = v ? [...v.oracleReasonCodes, ...v.productReasonCodes] : [];
  const title = v
    ? [`판정 ${v.verdictId} / ${dateTimeOf(v.observedAt)}`, reasons.map(verdictReasonText).join(" / ")]
        .filter(Boolean)
        .join("\n")
    : undefined;
  return (
    <span
      className={s["amg-cell"]}
      style={STATE_STYLE[cell.state]}
      data-state={cell.state}
      data-error={cell.projectionError ?? undefined}
      data-verdict={v?.verdictId}
      title={title}
    >
      {label}
      {cell.projectionError ? <small>{PRODUCT_MAP_ERROR_TEXT[cell.projectionError]}</small> : null}
      {v?.evidenceSeal?.status === "unconfirmed" ? (
        <small data-seal="unconfirmed">{EVIDENCE_SEAL_TEXT.unconfirmed}</small>
      ) : null}
    </span>
  );
}
