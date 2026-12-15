"use client";

import { type DiagnosticOutcome, diagnosticOutcomeLabels } from "@/lib/diagnosis/diagnostic-results";

import { cx } from "../../lib/cx";
import type { FollowupState } from "../../live/remediationFollowup";
import { Icon } from "../../ui/icons";
import s from "../../workbench.module.css";

/**
 * 결과 아이콘(상태는 색만으로 말하지 않는다, 12/15): 담당자 표의 요약 칸, 결과 딱지, 판정 단추와 프로그램 재현 결과가 같은 모양.
 * 조치 확인(고쳐짐) ✓, 여전히 취약(다시 재현됨) ✕, 확인 불가(확인 못 함) 삼각 느낌표, 미점검은 가로줄
 */
const STATE_ICON = { fixed: "check", reproduced: "x", inconclusive: "alert" } as const;
export function StateIcon({ st }: { st: FollowupState }) {
  if (st !== "pending") return <Icon name={STATE_ICON[st]} />;
  return (
    <svg className={s.ic} viewBox="0 0 24 24" aria-hidden="true">
      <path d="M7 12h10" />
    </svg>
  );
}

/**
 * 판정 딱지: 보고서 취약점 목록(UrlLiveLive Outcome)과 같은 모양. 이행점검 탭의 두 표(담당자 판정 표, 프로그램 재현 표)가 같이 쓴다.
 * UrlLiveLive 가 이 표들을 불러 쓰므로 순환 import 를 피해 따로 둔다. 제품 E③ 확정도 이름은 다른 확정과 같은 '확정'(사용자 12/15)
 */
export function VerdictTag({ o }: { o: DiagnosticOutcome }) {
  return (
    <span
      className={cx(
        s.vd,
        o === "review" && s.sus,
        o === "negative" && s.neg,
        (o === "not_executed" || o === "unknown") && s.und,
      )}
    >
      {diagnosticOutcomeLabels[o]}
    </span>
  );
}
