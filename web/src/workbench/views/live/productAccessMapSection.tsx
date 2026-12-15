"use client";

// 제품 접근통제 지도 구획 (계약 docs/contracts/product-access-map.md §3 · §5). 격자(§3)와 소유 · 접근 그래프(§5)는 같은 제품
// 지도 응답(GET /api/tasks/{id}/product-access-map)을 두 가지로 그린 것이다. 그래서 한 번만 읽고 [격자 | 그래프]로 보는 방법만
// 바꾼다(11/24 — 그래프가 보고서 '자산 지식 그래프' 탭에 있어 자산 그래프와 혼동됨). 오류 · 대기 · 확정 단계 전 안내는 두 보기가
// 같은 틀(ProductMapBody)을 쓴다. 평가 KG 격자와 출처가 달라 섞지 않는다. 사용자가 고른 후속 검토 회차의 지도(§2.5)는 본 지도
// 아래에 같은 보기로 붙인다(작업 16 — 최초 진단은 E③를 돌리지 않아 수평 판정은 후속 회차에만 있다).
// ※ 운영자 전용: 내보내기 · 공유 · 모델 입력에 넣지 않는다.

import { type ReactNode, useState } from "react";

import { ApiError } from "@/lib/diagnosis/api";

import { cx } from "../../lib/cx";
import { dateTimeOf } from "../../live/map";
import type { ProductAccessMap, ProductAccessMapFollowup } from "../../live/productAccessMap";
import { Icon } from "../../ui/icons";
import s from "../../workbench.module.css";
import {
  failText,
  followupFailText,
  notInstalled,
  ProductMapBody,
  ProductMapGrid,
  useProductAccessMap,
  useProductAccessMapFollowups,
} from "./productAccessMapView";
import { ProductMapGraph } from "./productKgGraphView";

export type ProductMapView = "grid" | "graph";

/**
 * 최초 회차 본 지도가 '동결본 없음'(409)인가. 정책 선언 화면을 뺀 뒤(사용자 12/15) 최초 회차는 선언 없이 돌아 늘 이렇다 — 오류가
 * 아니라 아직 그릴 판정이 없는 것이다. 접근통제 판정은 운영자가 고른 후보의 재현 검증(후속 검토 회차)에서 나와 아래에 붙는다.
 */
function mainMapPending(error: unknown): boolean {
  return error instanceof ApiError && error.status === 409 && error.message === "product_access_map_no_declaration";
}

const VIEWS: readonly (readonly [ProductMapView, string])[] = [
  ["grid", "격자"],
  ["graph", "그래프"],
];

/** 접근통제 지도(보고서 탭 · 지도 화면)의 제품 구획. 탭이 보일 때만, 작업마다 한 번 읽고 보기 전환은 다시 읽지 않는다. */
export function ProductAccessMapSection({
  taskId,
  active,
  defaultView = "grid",
}: {
  taskId: string | null;
  active: boolean;
  defaultView?: ProductMapView;
}) {
  const poll = useProductAccessMap(taskId, active);
  const followups = useProductAccessMapFollowups(taskId, active);
  const [view, setView] = useState<ProductMapView>(defaultView);
  if (!taskId) return null;
  // 404 = 제품 관리 중계가 아니라 이 경로가 없다(소스 서버 등) → 구획을 두지 않는다
  if (poll.error && notInstalled(poll.error)) return null;
  return (
    <section className={s.isec} aria-label="제품 접근통제 지도">
      <h2>제품 접근통제 지도 (재현 검증 기준 / 수평)</h2>
      <p className={s.help}>
        재현 검증의 자원 종류 × 소유 / 교차 시험 계정과 교차 계정 판정입니다. 격자와 그래프는 같은 자료를 다르게 보인
        것이고, 평가 KG 격자 / 자산 지식 그래프와 출처가 달라 잇지 않습니다. 계정 자격 / 표식 값은 없습니다.
      </p>
      {/* biome-ignore lint/a11y/useSemanticElements: 보기 전환 버튼 묶음 (fieldset 은 폼 입력 묶음이라 맞지 않음) */}
      <div className={s.seg} role="group" aria-label="제품 접근통제 지도 보기">
        {VIEWS.map(([k, label]) => (
          <button key={k} type="button" aria-pressed={view === k} onClick={() => setView(k)}>
            {label}
          </button>
        ))}
      </div>
      {mainMapPending(poll.error) ? (
        <PendingNote followups={followups} />
      ) : (
        <ProductMapBody poll={poll}>
          {(map, reload) =>
            view === "graph" ? (
              <ProductMapGraph map={map} reload={reload} />
            ) : (
              <ProductMapGrid map={map} reload={reload} />
            )
          }
        </ProductMapBody>
      )}
      <FollowupMaps poll={followups} view={view} />
    </section>
  );
}

/**
 * 최초 회차 본 지도가 아직 없을 때(mainMapPending)의 안내. '만들 수 없다'는 오류 글 대신 재현 검증으로 이끈다. 후속 검토 지도가
 * 하나라도 있으면 그 지도가 본문이라 안내를 두지 않고, 후속 목록을 읽는 중이면 깜빡이지 않게 기다린다(못 읽으면 아래 경고와 같이).
 */
function PendingNote({ followups }: { followups: ReturnType<typeof useProductAccessMapFollowups> }) {
  if (!followups.data && !followups.error) return null;
  if (followups.data?.followups.length) return null;
  return (
    <div className={s.note} role="note">
      <Icon name="info" />
      <span className={s["lv-grow"]}>
        아직 재현 검증을 마친 접근통제 후보가 없어 그릴 지도가 없어요. 보고서에서 접근통제(IDOR) 후보를 골라 재현 검증을
        마치면 그 결과가 여기에 지도로 그려져요.
      </span>
      <button className={cx(s.btn, s.sm)} type="button" onClick={followups.reload}>
        제품 지도 다시 읽기
      </button>
    </div>
  );
}

/**
 * 사용자가 고른 후속 검토 회차의 지도(계약 §2.5). 최초 진단은 E③를 돌리지 않아 수평 판정은 후속 회차에만 있으므로, 후보마다
 * 그 회차 지도를 본 지도 아래에 같은 격자 · 그래프로 보인다. 후속 회차가 없으면 아무것도 두지 않는다.
 */
function FollowupMaps({ poll, view }: { poll: ReturnType<typeof useProductAccessMapFollowups>; view: ProductMapView }) {
  if (poll.error) {
    if (notInstalled(poll.error)) return null;
    const { text, warn } = failText(poll.error);
    return (
      <div className={cx(s.note, warn && s.warn)} role={warn ? "alert" : "note"}>
        <Icon name={warn ? "alert" : "info"} />
        <span className={s["lv-grow"]}>후속 검토 지도: {text}</span>
        <button className={cx(s.btn, s.sm)} type="button" onClick={poll.reload}>
          후속 검토 지도 다시 읽기
        </button>
      </div>
    );
  }
  const data = poll.data;
  if (!data || data.followups.length === 0) return null;
  return (
    <>
      {/* 최초 회차 본 지도는 대개 선언 없음 안내라, 바로 아래 지도와 같은 것으로 읽히지 않게 묶음 머리말을 둔다(#1101 이경준 리뷰 P3) */}
      <p className={s.help}>아래는 사용자가 고른 후속 검토 회차의 지도예요.</p>
      {data.followups.map((f) => (
        <FollowupMap key={f.candidateRef} followup={f} view={view} reload={poll.reload} />
      ))}
      {data.truncated && <p className={s.help}>후속 검토 지도가 많아 앞쪽 {data.followups.length}개만 보입니다.</p>}
    </>
  );
}

/** 후보 참조(파서가 `candidate-N` 모양만 받음)를 코드 모양 대신 `#N`으로 보인다(#1101 이경준 리뷰 P3) */
const candidateNo = (ref: string) => ref.replace(/^candidate-/, "#");

function FollowupMap({
  followup,
  view,
  reload,
}: {
  followup: ProductAccessMapFollowup;
  view: ProductMapView;
  reload: () => void;
}) {
  const again = (
    <button className={cx(s.btn, s.sm)} type="button" onClick={reload}>
      후속 검토 지도 다시 읽기
    </button>
  );
  const no = candidateNo(followup.candidateRef);
  return (
    <section className={s.isec} aria-label={`후속 검토 지도 후보 ${no}`}>
      <h3>
        후속 검토 지도 / 후보 {no} / 후속 작업 #{followup.followupTaskId} / {dateTimeOf(followup.requestedAt)} 요청
      </h3>
      {followup.map ? (
        <FollowupMapView map={followup.map} view={view} reload={again} />
      ) : (
        <FollowupMapError code={followup.error ?? ""} reload={again} />
      )}
    </section>
  );
}

function FollowupMapView({ map, view, reload }: { map: ProductAccessMap; view: ProductMapView; reload: ReactNode }) {
  return view === "graph" ? (
    <ProductMapGraph map={map} reload={reload} />
  ) : (
    <ProductMapGrid map={map} reload={reload} />
  );
}

function FollowupMapError({ code, reload }: { code: string; reload: ReactNode }) {
  const { text, warn } = followupFailText(code);
  return (
    <div className={cx(s.note, warn && s.warn)} role={warn ? "alert" : "note"}>
      <Icon name={warn ? "alert" : "info"} />
      <span className={s["lv-grow"]}>{text}</span>
      {reload}
    </div>
  );
}
