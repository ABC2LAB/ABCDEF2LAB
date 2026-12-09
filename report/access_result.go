package report

import (
	"slices"
	"strings"
)

// DiagnosticAccessResult는 접근통제 후속 검토(e3/v1) 완료 기록에 함께 남긴 E③ 결과 요약이다(결정안
// docs/access-review-followup-decision.md §5). 판정 근거 자체는 E③ 판정 저장소의 후속 task 행에 있고, 이 값은 선택 이력·보고서·
// 작업대가 같은 사유를 보이게 하는 요약이다. 이 칸이 생기기 전 완료 기록과 후보가 선언 종류와 이어지지 않은 완료는 nil이다.
//   - TargetObserved는 B 쪽 비교 조회(교차 조회·일반 회원 기능 조회)를 관찰했는지다. 거짓이면 현재 판정을 바꾸지 않는다(비결정 완료).
//   - TargetSent는 E② 봉인 근거상 이 시도가 대상에 실제로 보낸 요청이 있는지다. e3_not_run(요청 못 보냄)과 요청을 보낸 판단 불가를
//     가른다.
//   - 사유는 닫힌 어휘다: 오라클 사유(oracle.JudgeReason)·제품 사유(e3contract.ProductReason). 목록 밖 값은 저장·표시하지 않는다.
type DiagnosticAccessResult struct {
	OracleValue    string
	TargetObserved bool
	TargetSent     bool
	OracleReasons  []string
	ProductReasons []string
}

// MaxAccessResultReasons는 사유 목록 하나의 상한이다(E③ 판정 저장소의 사유 상한보다 넉넉하다).
const MaxAccessResultReasons = 16

// accessOracleReasonText는 오라클 사유의 보고서 문구다(작업대 verdictReasons.ts와 같은 뜻). 키가 곧 받는 어휘다 —
// oracle 패키지의 JudgeReason이 늘면 여기에도 더해야 저장된다(access_result_test.go가 빠진 코드를 잡는다).
var accessOracleReasonText = map[string]string{
	"policy_deny_resolved":           "정책상 교차 계정 접근 금지",
	"policy_allows":                  "정책이 접근을 허용",
	"sharing_or_delegation_allows":   "공유·위임으로 허용",
	"expected_access_policy_missing": "접근 정책 없음",
	"expected_access_policy_invalid": "접근 정책이 올바르지 않음",
	"expected_access_unknown":        "허용 여부를 알 수 없음",
	"sharing_or_delegation_unknown":  "공유·위임 여부를 알 수 없음",
	"subjects_distinct_verified":     "두 계정이 서로 다른 사용자임을 확인",
	"subject_not_verified":           "계정 신원을 확인하지 못함",
	"subjects_not_distinct":          "두 계정이 같은 사용자",
	"data_nontrivial_match":          "다른 계정이 소유자 데이터를 읽음",
	"data_no_match":                  "소유자 데이터가 보이지 않음",
	"data_reflection_present":        "요청 값이 그대로 되돌아온 응답일 수 있음",
	"data_template_present":          "누구에게나 같은 틀 응답일 수 있음",
	"data_unverifiable":              "데이터를 확인할 수 없음",
	// 수직(기능 수준) 비교
	"function_member_denied":          "정책상 일반 회원 사용 금지",
	"function_member_allowed":         "정책이 일반 회원 사용을 허용",
	"function_exception_allows":       "위임·예외로 일반 회원 사용 허용",
	"function_exception_unknown":      "위임·예외 여부를 알 수 없음",
	"function_not_read_only":          "조회 전용 기능으로 확인되지 않음",
	"roles_stated_subjects_verified":  "관리자·일반 회원 진술과 신원을 확인",
	"role_not_stated":                 "계정 역할이 진술되지 않음",
	"session_mixed":                   "일반 회원 요청에 다른 계정 세션이 섞임",
	"session_unbound":                 "일반 회원 세션 귀속을 확인하지 못함",
	"function_admin_data_exposed":     "일반 회원이 관리자 전용 데이터를 받음",
	"function_access_denied":          "일반 회원 접근이 거부로 관찰됨",
	"function_denied_with_admin_data": "거부 응답인데 관리자 데이터가 같음(모순)",
	"function_error_response":         "일반 회원 응답이 오류 응답",
	"function_template_response":      "누구에게나 같은 화면 틀 응답일 수 있음",
	"function_public_response":        "로그인 없이도 열리는 공개 기능",
	"function_admin_not_normal":       "관리자 문맥 응답이 정상 데이터가 아님",
	"function_data_no_match":          "일반 회원 응답의 데이터가 관리자와 다름",
	"function_audit_incomplete":       "감사 기록이 완결되지 않음",
	"function_evidence_unverifiable":  "기능 근거를 확인할 수 없음",
	// 읽기 기반 수평 비교(R1)
	"read_subjects_member_verified": "두 일반 회원 신원 확인·역할 진술 일치",
	"read_role_not_stated":          "두 계정 모두 일반 회원으로 진술되지 않음",
	"read_session_mixed":            "다른 회원 조회에 소유 회원 세션이 섞임",
	"read_session_unbound":          "다른 회원 조회의 세션 결속을 다시 확인하지 못함",
	"object_owner_data_exposed":     "다른 회원이 소유 회원 객체의 소유자 전용 데이터를 받음",
	"object_access_denied":          "다른 회원 접근이 거부로 관찰됨",
	"object_denied_with_owner_data": "거부 응답인데 소유자 데이터가 같음(모순)",
	"object_owner_not_normal":       "소유 회원 조회가 정상 데이터가 아님",
	"object_ownership_unverified":   "대상 응답으로 소유 회원의 객체임을 확인하지 못함",
	"object_ownership_contradicted": "다른 회원이 받은 객체의 소유자가 소유 회원이 아님",
	"object_data_no_match":          "다른 회원 응답의 소유자 전용 데이터가 소유 회원과 다름",
	"object_reflection_present":     "소유자 전용 값이 요청한 객체 ID를 되돌린 것일 수 있음",
	"object_public_response":        "로그인 없이도 열리는 공개 객체",
	"object_error_response":         "다른 회원 응답이 오류 응답",
	"object_template_response":      "누구에게나 같은 화면 틀 응답일 수 있음",
	"object_audit_incomplete":       "감사 기록이 완결되지 않음",
	"object_evidence_unverifiable":  "객체 근거를 확인할 수 없음",
	// 소유자 전용 자원이 인증 없이 열림(결정안 unauthenticated-owner-data-decision §3, 문구 초안 — 재상님 확인 대기)
	"object_anonymous_owner_data_exposed": "로그인하지 않은 요청에도 소유자 전용 데이터가 그대로 열림",
}

// accessProductReasonText는 제품 사유(판단 불가의 이유)의 보고서 문구다(작업대 verdictReasons.ts와 같은 뜻). 키가 곧 받는 어휘다 —
// e3contract의 ProductReason이 늘면 여기에도 더해야 저장된다.
var accessProductReasonText = map[string]string{
	"product_data_encoding_unsupported":      "응답 인코딩을 읽을 수 없음",
	"product_data_partial_response":          "응답을 끝까지 받지 못함",
	"product_data_check_failed":              "데이터 검사 실패",
	"product_owner_marker_unobserved":        "소유 계정 조회에서 표식이 보이지 않음",
	"product_identity_unverified":            "계정 신원 확인 실패",
	"product_subjects_identical":             "두 계정이 같은 사용자",
	"product_create_approval_denied":         "시험 객체 생성 승인 거절",
	"product_create_approval_timeout":        "시험 객체 생성 승인 시간 초과",
	"product_confirmation_budget_exhausted":  "확정 단계 요청 몫 소진",
	"product_request_result_unknown":         "요청 결과 불명·다시 보내지 않음",
	"product_request_denied":                 "전송 통제가 요청을 막음",
	"product_create_failed":                  "시험 객체 생성 실패",
	"product_request_timeout":                "요청 시간 초과",
	"product_write_record_unavailable":       "쓰기 기록을 남기지 못해 보내지 않음",
	"product_create_request_unavailable":     "생성 요청을 만들 수 없어 보내지 않음",
	"product_data_check_contradiction":       "거부 응답인데 표식이 보임(모순)",
	"product_session_expired":                "교차 계정 세션 만료 가능성·판정 안 함",
	"product_cross_denial_unverified":        "거부 뒤 교차 계정 신원을 다시 확인하지 못함",
	"product_journal_verification_pending":   "감사 기록 확인을 기다리다 시간 초과·근거 없음(장부 손상 아님)",
	"product_journal_proof_limit":            "감사 근거 수 상한에 닿음·근거 없음(장부 손상 아님)",
	"product_admin_function_unusable":        "관리자 문맥 기능 조회 결과를 쓸 수 없어 비교 안 함",
	"product_owner_object_unusable":          "소유 회원 객체 조회 결과를 쓸 수 없어 비교 안 함",
	"product_unprivileged_denial_unverified": "거부 뒤 일반 회원 신원을 다시 확인하지 못함",
}

// AccessOracleReasonKnown·AccessProductReasonKnown은 후속 검토 결과에 받는 사유 어휘인지다.
func AccessOracleReasonKnown(code string) bool {
	_, ok := accessOracleReasonText[code]
	return ok
}

func AccessProductReasonKnown(code string) bool {
	_, ok := accessProductReasonText[code]
	return ok
}

// ValidFor는 결과가 완료 사유(reason)와 맞는지다. DB 트리거(diagnostic_candidate_access_review_result_valid)와 같은 규칙이다:
//   - e3_confirmed·e3_allowed·e3_access_denied는 B 비교를 관찰했고(요청도 보냄) 오라클 값이 각각 confirmed·allowed·undecidable이다.
//   - e3_undecidable은 요청을 보냈고 오라클 값이 suspected 또는 undecidable이다. B 비교를 관찰했으면 결정 시도,
//     아니면 비결정 완료다.
//   - e3_recheck_session_expired·e3_recheck_unverified는 B 비교 거부 뒤 신원 재확인 실패라 요청을 보냈고 관찰은 거짓이다.
//   - e3_not_run은 요청을 하나도 보내지 못했다(관찰도 거짓).
//
// 사유 목록은 닫힌 어휘, 중복 없음, 상한 안이어야 한다.
func (r DiagnosticAccessResult) ValidFor(reason string) bool {
	if !accessResultCodes(r.OracleReasons, AccessOracleReasonKnown) || !accessResultCodes(r.ProductReasons, AccessProductReasonKnown) {
		return false
	}
	switch r.OracleValue {
	case "confirmed", "allowed", "suspected", "undecidable":
	default:
		return false
	}
	if r.TargetObserved && !r.TargetSent {
		return false
	}
	switch reason {
	case "e3_confirmed":
		return r.TargetObserved && r.OracleValue == "confirmed"
	case "e3_allowed":
		return r.TargetObserved && r.OracleValue == "allowed"
	case "e3_access_denied":
		return r.TargetObserved && r.OracleValue == "undecidable"
	case "e3_undecidable":
		return r.TargetSent && (r.OracleValue == "suspected" || r.OracleValue == "undecidable")
	case "e3_recheck_session_expired", "e3_recheck_unverified":
		return !r.TargetObserved && r.TargetSent && r.OracleValue == "undecidable"
	case "e3_not_run":
		return !r.TargetObserved && !r.TargetSent && r.OracleValue == "undecidable"
	}
	return false
}

func accessResultCodes(codes []string, known func(string) bool) bool {
	if len(codes) > MaxAccessResultReasons {
		return false
	}
	for i, c := range codes {
		if !known(c) || slices.Contains(codes[:i], c) {
			return false
		}
	}
	return true
}

// AccessResultReasonsText는 결과의 오라클·제품 사유를 보고서 한 줄로 보인다(코드와 문구를 함께). 사유가 없으면 빈 문자열이다.
func (r DiagnosticAccessResult) AccessResultReasonsText() string {
	parts := make([]string, 0, len(r.OracleReasons)+len(r.ProductReasons))
	for _, c := range r.ProductReasons {
		parts = append(parts, accessProductReasonText[c]+" ("+c+")")
	}
	for _, c := range r.OracleReasons {
		parts = append(parts, accessOracleReasonText[c]+" ("+c+")")
	}
	return strings.Join(parts, " · ")
}

// sentText는 이 시도가 대상에 실제로 요청을 보냈는지 한 구절이다.
func (r DiagnosticAccessResult) sentText() string {
	switch {
	case r.TargetObserved:
		return "비교 조회까지 관찰함"
	case r.TargetSent:
		return "요청을 보냈지만 비교 조회까지 가지 못함"
	}
	return "대상에 요청을 보내지 못함"
}

// AccessResultText는 현재 판정 근거 시도의 E③ 결과 한 줄이다(결정안 §5): 실제 송신·비교 관찰 여부와 오라클·제품 사유. e3/v1이
// 아니거나 결과 기록이 없으면(이 칸이 생기기 전 완료·후보 미연결) 빈 문자열이다.
func (e DiagnosticEntry) AccessResultText() string {
	v := e.LatestVerification
	if v == nil || v.Method != "e3/v1" || v.AccessResult == nil {
		return ""
	}
	return accessResultLine(*v.AccessResult)
}

func accessResultLine(r DiagnosticAccessResult) string {
	text := r.sentText()
	if reasons := r.AccessResultReasonsText(); reasons != "" {
		text += " · " + reasons
	}
	return text
}
