"use client";

import { type DiagnosticOutcome, diagnosticOutcomeLabels } from "@/lib/diagnosis/diagnostic-results";

import { cx } from "../../lib/cx";
import s from "../../workbench.module.css";

/**
 * 판정 딱지: 보고서 취약점 목록(UrlLiveLive Outcome)과 같은 모양. 이행점검 탭의 두 표(담당자 판정 표, 프로그램 재현 표)가 같이 쓴다.
 * UrlLiveLive 가 이 표들을 불러 쓰므로 순환 import 를 피해 따로 둔다. text 는 같은 모양에 다른 이름을 붙일 때(E③ 확정)만 쓴다
 */
export function VerdictTag({ o, text }: { o: DiagnosticOutcome; text?: string }) {
  return (
    <span
      className={cx(
        s.vd,
        o === "review" && s.sus,
        o === "negative" && s.neg,
        (o === "not_executed" || o === "unknown") && s.und,
      )}
    >
      {text ?? diagnosticOutcomeLabels[o]}
    </span>
  );
}
