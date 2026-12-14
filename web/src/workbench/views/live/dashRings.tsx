"use client";

// 대시보드 요약 숫자 칸 아래 원형 게이지 줄(사용자 11/24: '말만 대시보드지 보고서 같다' → 숫자는 그대로, 그 밑에 원형 4개).
// 모두 서버 값만 쓴다 — 없는 값은 만들지 않고 '—'와 이유를 둔다(규칙 5). 색만으로 구분하지 않게 원마다 이름 · 수 범례를
// 붙이고, 조각마다 마우스를 올리면 이름 · 수 · 비율이 뜬다(SVG title). 색은 dataviz 검증기로 밝은 · 다크 화면을 따로 확인했다.
//   ① 위험도: 확정된 것만(diagnostic-candidate-severity 계약). 후보의 예상 등급은 넣지 않는다
//   ② 판정: 확정 · 검토 필요 · 판단 불가(결과 불명 + 미실행)
//   ③ 탐색: 탐색이 찾은 API 중 방문한 비율(탐색 흐름 counts — 끝난 점검도 읽힌다)
//   ④ 전송 통제: E② 가 받은 진단 요청 중 허용 · 막음 · 결과 불명(e2-flow counts). 승인 대기가 있으면 노란 줄로 알린다

import { type ReactNode, useId } from "react";

import { cx } from "../../lib/cx";
import s from "../../workbench.module.css";

/** 조각 하나. hatch = 같은 색 빗금(검토 필요 — 통합 대시보드 막대와 같은 모양, 사용자 11/30 '색 통일') */
export type RingSeg = { key: string; label: string; value: number; color: string; hatch?: boolean };
/** 빗금 칸(범례 네모)의 바탕: 통합 대시보드 .ov-vr 과 같은 줄 굵기 · 간격 */
export const hatchFill = (color: string) =>
  `repeating-linear-gradient(135deg, ${color} 0 1.5px, color-mix(in srgb, ${color} 22%, var(--bg)) 1.5px 5px)`;

/** 링 지름 · 두께(px). 가운데 큰 수가 들어가도록 */
const SIZE = 104;
const STROKE = 12;
/** 조각 사이 틈(px): 붙은 조각이 한 덩어리로 보이지 않게 */
const GAP = 2;

/** 고리 하나: 바탕 + 조각(값이 0 인 것은 그리지 않음). total 이 0 이면 바탕만. 조각마다 이름 · 수 · 비율 툴팁 */
function Arcs({
  segs,
  total,
  r,
  stroke,
  hatchId,
}: {
  segs: readonly RingSeg[];
  total: number;
  r: number;
  stroke: number;
  hatchId: string;
}) {
  const c = 2 * Math.PI * r;
  const mid = SIZE / 2;
  const shown = segs.filter((g) => g.value > 0);
  const gap = shown.length > 1 ? GAP : 0;
  let offset = 0;
  const arcs =
    total > 0
      ? shown.map((g) => {
          const len = Math.max(0, (c * g.value) / total - gap);
          const el = (
            <circle
              key={g.key}
              cx={mid}
              cy={mid}
              r={r}
              fill="none"
              stroke={g.hatch ? `url(#${hatchId}-${g.key})` : g.color}
              strokeWidth={stroke}
              strokeDasharray={`${len} ${c - len}`}
              strokeDashoffset={-offset}
              transform={`rotate(-90 ${mid} ${mid})`}
            >
              <title>{`${g.label} ${g.value} (${Math.round((g.value / total) * 100)}%)`}</title>
            </circle>
          );
          offset += (c * g.value) / total;
          return el;
        })
      : null;
  return (
    <>
      <defs>
        {shown
          .filter((g) => g.hatch)
          .map((g) => (
            <pattern
              key={g.key}
              id={`${hatchId}-${g.key}`}
              patternUnits="userSpaceOnUse"
              width="5"
              height="5"
              patternTransform="rotate(45)"
            >
              <rect width="5" height="5" style={{ fill: `color-mix(in srgb, ${g.color} 22%, var(--bg))` }} />
              <rect width="1.5" height="5" style={{ fill: g.color }} />
            </pattern>
          ))}
      </defs>
      <circle cx={mid} cy={mid} r={r} fill="none" stroke="var(--ring-track)" strokeWidth={stroke} />
      {arcs}
    </>
  );
}

/** 원 하나: 고리 + 가운데 글 */
export function Ring({
  segs,
  total,
  center,
  caption,
  label,
}: {
  segs: readonly RingSeg[];
  /** 고리 전체가 뜻하는 수(조각 합보다 클 수 있다 — 예: 탐색은 방문 / 발견) */
  total: number;
  center: ReactNode;
  caption: string;
  /** 읽기 프로그램용 한 줄 요약 */
  label: string;
}) {
  const hatchId = `dring-hatch-${useId().replace(/[^\w-]/g, "")}`;
  return (
    <div className={s["dring-ring"]}>
      <svg width={SIZE} height={SIZE} viewBox={`0 0 ${SIZE} ${SIZE}`} role="img" aria-label={label}>
        <Arcs segs={segs} total={total} r={(SIZE - STROKE) / 2} stroke={STROKE} hatchId={hatchId} />
      </svg>
      <div className={s["dring-c"]} aria-hidden="true">
        <b>{center}</b>
        <span>{caption}</span>
      </div>
    </div>
  );
}

/** 원 카드: 제목 · 원 · 범례(색 칸 + 이름 + 수). 범례 글은 글자색, 색은 칸에만 */
export function RingCard({
  title,
  ring,
  legend,
  note,
  warn = false,
  acts,
}: {
  title: string;
  ring: ReactNode;
  /** tag 를 주면 색 칸 · 이름 대신 그 딱지를 보인다(위험도 원 — 목록 딱지와 같은 모양, 사용자 11/30) */
  legend: ReadonlyArray<{
    key: string;
    label: string;
    value: ReactNode;
    color?: string;
    hatch?: boolean;
    tag?: ReactNode;
  }>;
  /** 아래 작은 글(이유 · 보조 수) */
  note?: ReactNode;
  /** 사람이 할 일이 있으면 카드 테두리를 노랗게 */
  warn?: boolean;
  /** 제목 줄 오른쪽 버튼(그 원의 자세한 화면으로 가기 — 사용자 12/14 '버튼 없는 화면 다 버튼') */
  acts?: ReactNode;
}) {
  return (
    <section className={cx(s.dring, warn && s.warn)} aria-label={title}>
      {/* 제목 줄은 버튼이 없어도 버튼 높이로 둔다 — 버튼 있는 카드만 원이 내려가 줄이 어긋나지 않게 */}
      <div className={s["dring-h"]}>
        <h3>{title}</h3>
        {acts !== undefined ? <div className={s["dring-a"]}>{acts}</div> : null}
      </div>
      <div className={s["dring-b"]}>
        {ring}
        {/* 딱지 범례(위험도)는 수를 딱지 바로 옆에 붙이고 그 묶음을 카드 오른쪽 끝에 둔다 — 딱지는 원 옆 · 수는 오른쪽 끝이면
            짝이 멀어 안 읽혔다(사용자 12/07). 두 칸 격자라 딱지 폭이 달라도 수는 한 줄로 선다 */}
        <ul className={cx(s["dring-l"], legend.some((l) => l.tag) && s["dring-tl"])}>
          {legend.map((l) => (
            <li key={l.key}>
              {l.tag ?? (
                <>
                  <i
                    className={s["dring-sw"]}
                    style={l.color ? { background: l.hatch ? hatchFill(l.color) : l.color } : undefined}
                    aria-hidden="true"
                  />
                  <span className={s["dring-lb"]}>{l.label}</span>
                </>
              )}
              <b>{l.value}</b>
            </li>
          ))}
        </ul>
      </div>
      {note !== undefined ? <p className={s["dring-n"]}>{note}</p> : null}
    </section>
  );
}
