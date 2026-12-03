"use client";

// 끝난 점검의 단가 상한(제품 설치 v4 점검, 회차 기록 model.price_caps). 보고서 머리의 토큰 밑에 한 줄로 둔다(사용자 12/03 —
// 전엔 점검 진행 화면 위쪽에 안내 글 여러 줄이었다). 상한 값만 짧게 보이고, 설치 때 상한을 썼거나 빠진 제공자가 있으면 그것만
// 눈에 띄게 붙인다. 어느 제공자가 왜 빠졌는지 같은 자세한 글은 마우스 글. 회차 기록은 점검이 끝나야 저장되므로 결과 저장이
// 확인된 뒤(ready) 읽는다. 기록이 없거나(v1~v3 · 재조회 전 · 저장 없음) 모양이 어긋나면 아무것도 그리지 않는다. 문구 규칙은
// lib/diagnosis/price-caps.ts가 정하고 화면은 그리기만 한다.

import { useEffect, useState } from "react";

import { type PriceCapsBrief, parsePriceCaps, priceCapsBrief } from "@/lib/diagnosis/price-caps";
import { readDiagnosisRun } from "@/lib/diagnosis/request-approvals";

import s from "../../workbench.module.css";

// ready는 결과 저장이 확인됐는지다(useUrlGates().reportReadable). 점검이 끝났다는 신호가 결과 저장보다 먼저 올 수
// 있어서, 저장 확인 전에 읽으면 404로 빈 값을 잡고 다시 읽지 않는다. 그래서 ready가 참이 된 뒤에만 읽고, 바뀌면
// 다시 읽는다(#889 리뷰).
export function PriceCapsLine({ taskId, ready }: { taskId: string; ready: boolean }) {
  const [got, setGot] = useState<{ task: string; brief: PriceCapsBrief | null } | null>(null);
  useEffect(() => {
    if (!ready) return;
    let live = true;
    readDiagnosisRun(taskId)
      .then((record) => {
        const caps = parsePriceCaps(record.model);
        if (live) setGot({ task: taskId, brief: caps ? priceCapsBrief(caps) : null });
      })
      .catch(() => {
        // 저장 없음(404) · 다른 작업(403) · 조회 실패는 적을 근거가 없어 그리지 않는다.
        if (live) setGot({ task: taskId, brief: null });
      });
    return () => {
      live = false;
    };
  }, [taskId, ready]);
  if (!ready || !got || got.task !== taskId || !got.brief) return null;
  const b = got.brief;
  return (
    <span className={s["vh-meta-ln"]} role="group" aria-label="단가 상한" title={b.detail}>
      <span>
        단가 상한 입 <b>{b.input}</b> 출 <b>{b.output}</b>
      </span>
      {b.warn ? <span className={s["vh-meta-warn"]}>{b.warn}</span> : null}
    </span>
  );
}
