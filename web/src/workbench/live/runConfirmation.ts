// 회차 상태 응답의 확정 단계 결과(e3-product-confirmation-interface.md §7.4, #991) 화면 글. 판정 목록의 confirmation 과 같은
// 판독기라 같은 문구(CONFIRMATION_TEXT)를 쓴다. 칸이 없으면(제품 설치가 아님 · 이전 서버) 글도 없다 — 꺼짐으로 추정하지 않는다.
// 확정 단계 '마침'은 취약점 확정이 아니다(판정은 판정 목록 · 상세).

import type { URLConfirmation } from "@/lib/diagnosis/diagnosis-url";

import { CONFIRMATION_TEXT } from "./productVerdicts";
import { verdictReasonText } from "./verdictReasons";

export type RunConfirmationView = { text: string; reason: string | null; title: string };

const COMPLETED_TITLE = "확정 단계가 끝났다는 뜻입니다. 취약점 확정 여부는 보고서의 판정 목록에서 봅니다";

/** ended = 회차가 끝났나(absent 를 '아직 기록 전'과 '결과 없음'으로 나눈다). 칸이 없으면 null. */
export function runConfirmationView(c: URLConfirmation | undefined, ended: boolean): RunConfirmationView | null {
  if (!c) return null;
  if (c.record === "absent")
    return ended
      ? {
          text: "확정 단계 결과 없음",
          reason: null,
          title: "이 회차에는 확정 단계 결과 기록이 없습니다. 꺼졌다는 뜻은 아닙니다",
        }
      : { text: "확정 단계 아직 기록 전", reason: null, title: "확정 단계는 진단이 끝난 뒤 돕니다" };
  if (c.record !== "recorded")
    return { text: CONFIRMATION_TEXT.unreadable, reason: null, title: "결과 파일이 있지만 읽지 못했습니다" };
  return {
    text: CONFIRMATION_TEXT[c.status],
    reason: c.reason === null ? null : verdictReasonText(c.reason),
    title: c.status === "completed" ? COMPLETED_TITLE : "확정 단계 결과 기록 그대로입니다",
  };
}
