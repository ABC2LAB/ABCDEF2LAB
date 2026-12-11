package e2proxy

import "errors"

// Denial은 policy_denied로 끝난 시도의 고정 세부 사유다. 결과 행(감사 기록)의 denial_detail 칸에 싣는다. 사유 값(Reason)은
// policy_denied 그대로라서 평가 내보내기·시도 대조·작업대의 사유 어휘는 바뀌지 않는다. 모델에 돌려주는 프록시 결과 본문은
// 세부 사유 값과 고정 안내 문장(proxy_outcome.go proxyDenialHints)을 싣는다. 위험하거나
// 범위 밖인 요청을 막은 갈래와 운영상 멈춘 갈래를 나눠 셀 수 있게 한다(최민준 요청 2026-12-08, 발표 "위험한 요청 막기" 숫자).
// 목록은 닫혀 있다. 바꾸면 scripts/eval/e2_export.py의 E2_DENIAL_DETAILS와 docs/contracts/e2-denial-detail.md, 모델 안내
// proxyDenialHints도 같이 바꾼다(평가 시험과 e2proxy 시험이 대조한다).
type Denial string

// 승인 규칙(E②) 밖의 모델 요청.
const (
	DenialOriginOutOfScope Denial = "origin_out_of_scope" // 승인한 origin(scheme·host·port)이 아님
	DenialPathOutOfScope   Denial = "path_out_of_scope"   // origin은 맞지만 승인한 경로·쿼리가 아님
	DenialMethodOutOfScope Denial = "method_out_of_scope" // origin·경로는 맞지만 그 경로에 승인한 메서드가 아님
	DenialExcludedPath     Denial = "excluded_path"       // 운영자 제외 경로
)

// 진단 흐름 경계(diagnosisflow)가 막은 요청.
const (
	DenialRiskyRequest         Denial = "risky_request"          // 경로·쿼리에 파괴 동작이 실림(위험 요청)
	DenialUncertainWriteRepeat Denial = "uncertain_write_repeat" // 결과 불명으로 끝난 부작용 가능 요청과 같은 메서드·경로
	DenialWriteNotApproved     Denial = "write_not_approved"     // 되돌릴 수 있는 쓰기 승인이 없는데 부작용 가능 요청
	DenialBodyTooLarge         Denial = "body_too_large"         // 요청 본문이 흐름 경계 상한보다 큼
	DenialEndpointBlocked      Denial = "endpoint_blocked"       // 운영자·분류가 막은 끝점(범위 밖 표시·변경 차단)
	DenialFlowOutOfScope       Denial = "flow_out_of_scope"      // 진단 흐름의 경로 범위·제외 밖
	DenialFlowStage            Denial = "flow_stage"             // 지금 단계(탐색·진단 아님 등)가 받지 않는 요청
	DenialFlowUnavailable      Denial = "flow_unavailable"       // 흐름 상태를 기다리지 못함(다른 요청 진행·종료 등)
	DenialFlowBoundary         Denial = "flow_boundary"          // 흐름 경계가 세부 사유 없이 거부함
)

// 세션 출처별 쓰기 권한(session_origin.go, docs/contracts/session-origin-writes.md)이 막은 모델 쓰기 요청.
const (
	DenialWriteUnregisteredSession Denial = "write_unregistered_session" // 등록 시험 계정 세션이 아닌 자격으로 보낸 쓰기
	DenialWriteAdminSession        Denial = "write_admin_session"        // 운영자가 관리자로 진술한 계정의 세션으로 보낸 쓰기
	DenialWriteAdminFunction       Denial = "write_admin_function"       // 경로가 관리·권한 기능인 쓰기(진단 흐름 경계, 어느 계정이든)
)

// 로그인 시도 판정기(loginattempt)가 보내기 전에 막은 로그인. 값은 판정기의 고정 거절 사유와 같다.
const (
	DenialLoginAttemptsExhausted    Denial = "login_attempts_exhausted"
	DenialLoginVerificationPending  Denial = "login_verification_pending"
	DenialLoginHistoryUnavailable   Denial = "login_history_unavailable"
	DenialLoginPasswordUnregistered Denial = "login_password_unregistered"
	DenialLoginEndpointRejections   Denial = "login_endpoint_rejections_exhausted"
	DenialLoginRefused              Denial = "login_refused" // 위 목록 밖의 판정기 거절
)

// 프로그램 요청(인증 준비·E③·후속 읽기·선택 후보 검증)이 그 조건에 맞지 않음.
const (
	DenialProgramOutOfScope     Denial = "program_out_of_scope"     // 목적 규칙(인증 준비·E③·대조)에 맞지 않음
	DenialFollowupReadCondition Denial = "followup_read_condition"  // 후속 읽기 조건(GET·정확 경로·계정 자격) 밖
	DenialSelectedSession       Denial = "selected_session_binding" // 선택 후보 검증의 보호 세션 결속과 맞지 않음
)

// 운영상 멈춤. 요청 내용 때문에 막은 것이 아니다.
const (
	DenialApprovalDenied     Denial = "approval_denied"       // 운영자가 거절함
	DenialApprovalExpired    Denial = "approval_expired"      // 승인을 기다리다 기한이 지남
	DenialApprovalNotGranted Denial = "approval_not_granted"  // 승인되지 않음(거절·만료를 가르지 않는 승인 경계)
	DenialPolicyUpdating     Denial = "policy_updating"       // 승인 정책 갱신을 기록하는 중
	DenialPolicyChanged      Denial = "policy_changed"        // 기다리는 동안 승인 정책 판이 바뀜
	DenialProxyIngress       Denial = "proxy_ingress_invalid" // 실행이 연 프록시 입구가 아님(닫힘·다른 입구)
	DenialCallUnavailable    Denial = "call_unavailable"      // call·실행이 이미 막힘(닫힘·만료·감사 실패)
	DenialUnclassified       Denial = "unclassified"          // 세부 사유를 정하지 못한 policy_denied(빠진 갈래 표시)
)

var knownDenials = map[Denial]bool{
	DenialOriginOutOfScope: true, DenialPathOutOfScope: true, DenialMethodOutOfScope: true, DenialExcludedPath: true,
	DenialRiskyRequest: true, DenialUncertainWriteRepeat: true, DenialWriteNotApproved: true, DenialBodyTooLarge: true,
	DenialEndpointBlocked: true, DenialFlowOutOfScope: true, DenialFlowStage: true, DenialFlowUnavailable: true, DenialFlowBoundary: true,
	DenialWriteUnregisteredSession: true, DenialWriteAdminSession: true, DenialWriteAdminFunction: true,
	DenialLoginAttemptsExhausted: true, DenialLoginVerificationPending: true, DenialLoginHistoryUnavailable: true,
	DenialLoginPasswordUnregistered: true, DenialLoginEndpointRejections: true, DenialLoginRefused: true,
	DenialProgramOutOfScope: true, DenialFollowupReadCondition: true, DenialSelectedSession: true,
	DenialApprovalDenied: true, DenialApprovalExpired: true, DenialApprovalNotGranted: true, DenialPolicyUpdating: true,
	DenialPolicyChanged: true, DenialProxyIngress: true, DenialCallUnavailable: true, DenialUnclassified: true,
}

// KnownDenial은 결과 행이 받는 세부 사유인지다.
func KnownDenial(d Denial) bool { return knownDenials[d] }

// loginDenial은 로그인 시도 판정기의 고정 거절 사유를 세부 사유로 옮긴다. 목록 밖이면 login_refused다.
func loginDenial(refusal string) Denial {
	if d := Denial(refusal); knownDenials[d] && len(refusal) > len("login_") && refusal[:len("login_")] == "login_" {
		return d
	}
	return DenialLoginRefused
}

// denialError는 요청 경계 거부에 세부 사유를 붙인 오류다. 감싼 오류의 errors.Is 판정은 그대로다.
type denialError struct {
	detail Denial
	err    error
}

func (e denialError) Error() string { return e.err.Error() }
func (e denialError) Unwrap() error { return e.err }

// DenyWith는 요청 경계(RequestBoundary.Before)가 돌려줄 거부 오류 err에 세부 사유를 붙인다. 목록 밖 값은 붙이지 않는다.
func DenyWith(detail Denial, err error) error {
	if err == nil || !knownDenials[detail] {
		return err
	}
	return denialError{detail: detail, err: err}
}

// DenialOf는 DenyWith로 err에 붙인 세부 사유다. 없으면 빈 값이다.
func DenialOf(err error) Denial {
	var d denialError
	if errors.As(err, &d) {
		return d.detail
	}
	return ""
}

// boundaryDenial은 요청 경계 거부 오류의 세부 사유다. 붙은 값이 없으면 flow_boundary다.
func boundaryDenial(err error) Denial {
	if d := DenialOf(err); d != "" {
		return d
	}
	return DenialFlowBoundary
}

// approvalDenial은 승인 대기가 허용으로 끝나지 않은 까닭이다. 거절·만료를 가르지 않는 승인 경계는 approval_not_granted다.
func approvalDenial(outcome RequestApprovalOutcome) Denial {
	switch outcome {
	case RequestApprovalDenied:
		return DenialApprovalDenied
	case RequestApprovalExpired:
		return DenialApprovalExpired
	}
	return DenialApprovalNotGranted
}

// resultDenial은 결과 행에 실을 세부 사유다. policy_denied 거부 행에만 싣고, 정하지 못했으면 unclassified로 남겨 빠진
// 갈래가 드러나게 한다(세부 사유 합이 policy_denied 수와 같다).
func resultDenial(r Receipt) Denial {
	if r.Decision != "denied" || r.Reason != PolicyDenied {
		return ""
	}
	if !knownDenials[r.DenialDetail] {
		return DenialUnclassified
	}
	return r.DenialDetail
}
