package server

import "github.com/Autumn-27/artex/report"

// testAccessResult는 시험에서 완료 사유에 맞는 E③ 결과다(결정 시도 사유면 B 비교까지 관찰 — 제품 런타임이 이어진 판정에서 싣는 모양).
// 재확인 실패는 보냈지만 관찰 없는 결과다. 완료가 아니거나 결과를 싣지 않아도 되는 사유(후보 미연결·e3_not_run)면 nil이다.
func testAccessResult(state, reason string) *report.DiagnosticAccessResult {
	if state != "completed" {
		return nil
	}
	value, oracleReasons := "undecidable", []string{}
	switch reason {
	case AccessReviewReasonConfirmed:
		value, oracleReasons = "confirmed", []string{"policy_deny_resolved", "subjects_distinct_verified", "data_nontrivial_match"}
	case AccessReviewReasonAllowed:
		value, oracleReasons = "allowed", []string{"policy_allows"}
	case AccessReviewReasonAccessDenied:
		oracleReasons = []string{"function_member_denied", "roles_stated_subjects_verified", "function_access_denied"}
	case AccessReviewReasonUndecidable:
		oracleReasons = []string{"data_unverifiable"}
	case AccessReviewReasonRecheckSessionExpired, AccessReviewReasonRecheckUnverified:
		// B 거부 뒤 신원 재확인 실패: 보냈지만 B 비교 관찰로 치지 않는다.
		product := "product_session_expired"
		if reason == AccessReviewReasonRecheckUnverified {
			product = "product_cross_denial_unverified"
		}
		return &report.DiagnosticAccessResult{OracleValue: value, TargetSent: true, OracleReasons: []string{}, ProductReasons: []string{product}}
	default:
		return nil
	}
	return &report.DiagnosticAccessResult{OracleValue: value, TargetObserved: true, TargetSent: true, OracleReasons: oracleReasons, ProductReasons: []string{}}
}
