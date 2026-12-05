package oracle

import "time"

// 수직 접근통제(BFLA) 판정이다(docs/contracts/multi-account-authorization.md §5, 계약 판 VerticalSpecVersion).
// 수평 IDOR 판정(Evaluate)과 따로 둔다: 수평은 같은 권한 등급 A·B의 객체 소유를, 수직은 권한 등급이 다른 관리자·일반
// 사용자의 기능 사용을 본다. 관리자 계정을 수평 판정의 B에 넣어 수직을 판정하지 않는다.
//
// 이 판정도 순수하다: 관찰을 사실(VerticalFacts)로 바꾸는 일(E② 저널 대조, 응답 값 digest 비교, 템플릿·오류 제외)은
// 어댑터의 몫이고, 여기는 사실만 받는다. 기본값은 Undecidable이다(fail-closed). HTTP 상태만으로 확정하지 않는다:
// 일반 사용자 응답이 열렸다는 사실(UnprivilegedOpened)만으로는 확정이 안 되고, 관리자 응답과 같은 관리자 전용 데이터가
// 비공개(익명 거부)로 나왔다는 사실이 같이 있어야 한다.

// VerticalSpecVersion은 수직 판정 계약 판이다. 판정 사유·입력 칸이 바뀌면 판을 올린다.
const VerticalSpecVersion = "bfla-oracle/v1"

// 수직 판정 사유다. 화면·보고서는 이 값으로 '접근 거부 관찰'·'정상 허용 접근'·'미검증'을 가른다.
const (
	ReasonFunctionMemberDenied         JudgeReason = "function_member_denied"
	ReasonFunctionMemberAllowed        JudgeReason = "function_member_allowed"
	ReasonFunctionExceptionAllows      JudgeReason = "function_exception_allows"
	ReasonFunctionExceptionUnknown     JudgeReason = "function_exception_unknown"
	ReasonFunctionNotReadOnly          JudgeReason = "function_not_read_only"
	ReasonRolesStatedVerified          JudgeReason = "roles_stated_subjects_verified"
	ReasonRoleNotStated                JudgeReason = "role_not_stated"
	ReasonSessionMixed                 JudgeReason = "session_mixed"
	ReasonSessionUnbound               JudgeReason = "session_unbound"
	ReasonFunctionAdminDataExposed     JudgeReason = "function_admin_data_exposed"
	ReasonFunctionAccessDenied         JudgeReason = "function_access_denied"
	ReasonFunctionContradiction        JudgeReason = "function_denied_with_admin_data"
	ReasonFunctionErrorResponse        JudgeReason = "function_error_response"
	ReasonFunctionTemplateResponse     JudgeReason = "function_template_response"
	ReasonFunctionPublicResponse       JudgeReason = "function_public_response"
	ReasonFunctionAdminNotNormal       JudgeReason = "function_admin_not_normal"
	ReasonFunctionDataNoMatch          JudgeReason = "function_data_no_match"
	ReasonFunctionAuditIncomplete      JudgeReason = "function_audit_incomplete"
	ReasonFunctionEvidenceUnverifiable JudgeReason = "function_evidence_unverifiable"
)

// FunctionPolicy는 운영자가 등록한 기능 권한 정책을 판정용으로 줄인 것이다. 정책 출처가 없으면 믿지 않는다.
// MemberAccess는 그 기능을 일반 사용자(member)에게 허용하는지다. Exception은 위임·기능 플래그처럼 일반 사용자에게 이 기능을
// 여는 예외의 해소 상태다(조회하지 않았으면 Unknown, 없음이 아니다). ReadOnly는 정책이 이 기능을 상태를 바꾸지 않는 기능으로
// 선언했는지다. 이 판 판정은 읽기 전용 기능만 확정한다(지시서 §11: 관리자 상태 변경 기능은 운영 대상에서 실행하지 않는다).
type FunctionPolicy struct {
	MemberAccess         ExpectedAccess
	Exception            ResolutionState
	ReadOnly             bool
	HasRegisteredSource  bool
	HintMatchesCanonical bool
	ValidFrom            time.Time
	ValidUntil           time.Time
}

// RoleSubjects는 관리자(privileged)·일반 사용자(unprivileged) 계정의 신원 확인과 역할 진술이다. 역할은 운영자 진술만
// 인정한다(라벨·응답 차이로 추론하지 않는다). SessionBound는 일반 사용자 요청이 그 계정 세션 하나만 실었다는 E² 귀속이다
// (관리자 세션이 섞였거나 귀속을 모르면 확정하지 않는다).
type RoleSubjects struct {
	PrivilegedStatus       SubjectStatus
	UnprivilegedStatus     SubjectStatus
	PrivilegedRef          string
	UnprivilegedRef        string
	PrivilegedRoleAdmin    CheckState
	UnprivilegedRoleMember CheckState
	SessionBound           CheckState
}

// VerticalFacts는 어댑터가 E² 관찰로 만든 비교 사실이다. 원문 값·본문은 이 패키지에 오지 않는다.
//   - SameFunction: 관리자·일반 사용자 요청이 같은 메서드·정확한 경로·질의의 같은 기능이다.
//   - AdminNormal: 관리자 응답이 완결됐고 거부·오류가 아니며 선언한 데이터 위치에 비지 않은 관리자 전용 데이터가 있다.
//   - UnprivilegedOpened: 일반 사용자 응답이 완결됐고 거부(401·403·로그인 화면)가 아니다. No면 접근 거부 관찰이다.
//   - AdminDataMatch: 일반 사용자 응답의 같은 데이터 위치 값이 관리자 응답 값과 같다(E² 안의 digest 비교).
//   - AnonymousDenied: 세션 없는 대조 요청이 거부됐다(공개 기능·공개 데이터 배제).
//   - TemplateExcluded·ErrorExcluded: 공통 HTML 틀·오류 응답이 아니다.
//   - AuditComplete: 판정에 쓴 요청 모두 E² 감사가 끝났다.
type VerticalFacts struct {
	SameFunction       CheckState
	AdminNormal        CheckState
	UnprivilegedOpened CheckState
	AdminDataMatch     CheckState
	AnonymousDenied    CheckState
	TemplateExcluded   CheckState
	ErrorExcluded      CheckState
	AuditComplete      CheckState
}

// VerticalCase는 기능 하나·계정 짝 하나의 판정 입력이다.
type VerticalCase struct {
	Policy   FunctionPolicy
	Subjects RoleSubjects
	Facts    VerticalFacts
}

// checkFunctionPolicy — (a): 등록 정책이 이 읽기 전용 기능을 일반 사용자에게 명시적으로 금지하고 예외가 없음으로 해소됐는가.
func checkFunctionPolicy(p FunctionPolicy, observedAt time.Time) CheckOutcome {
	if !p.HasRegisteredSource {
		return CheckOutcome{StateUnknown, ReasonExpectedAccessPolicyMissing}
	}
	if !p.HintMatchesCanonical || !validPolicyInstant(observedAt) || !validPolicyInstant(p.ValidFrom) || !validPolicyInstant(p.ValidUntil) ||
		!p.ValidFrom.Before(p.ValidUntil) || observedAt.Before(p.ValidFrom) || !observedAt.Before(p.ValidUntil) {
		return CheckOutcome{StateUnknown, ReasonExpectedAccessPolicyInvalid}
	}
	if p.MemberAccess != AccessAllow && p.MemberAccess != AccessDeny && p.MemberAccess != AccessUnknown ||
		p.Exception != ResolvedNone && p.Exception != ResolvedAllow && p.Exception != ResolutionUnknown {
		return CheckOutcome{StateUnknown, ReasonExpectedAccessPolicyInvalid}
	}
	if p.MemberAccess == AccessAllow {
		return CheckOutcome{StateNo, ReasonFunctionMemberAllowed}
	}
	if p.Exception == ResolvedAllow {
		return CheckOutcome{StateNo, ReasonFunctionExceptionAllows}
	}
	if !p.ReadOnly {
		return CheckOutcome{StateUnknown, ReasonFunctionNotReadOnly}
	}
	if p.Exception == ResolutionUnknown {
		return CheckOutcome{StateUnknown, ReasonFunctionExceptionUnknown}
	}
	if p.MemberAccess == AccessUnknown {
		return CheckOutcome{StateUnknown, ReasonExpectedAccessUnknown}
	}
	return CheckOutcome{StateYes, ReasonFunctionMemberDenied}
}

// checkRoleSubjects — (b): 두 계정이 확인됐고 서로 다르며, 운영자가 관리자·일반 사용자로 진술했고, 일반 사용자 요청이 그
// 계정 세션 하나만 실었는가. 세션 섞임은 No(관리자 세션으로 보낸 것을 BFLA로 보지 않는다), 모르면 Unknown이다.
func checkRoleSubjects(s RoleSubjects) CheckOutcome {
	if s.SessionBound == StateNo {
		return CheckOutcome{StateNo, ReasonSessionMixed}
	}
	if s.PrivilegedStatus != SubjectVerified || s.UnprivilegedStatus != SubjectVerified || s.PrivilegedRef == "" || s.UnprivilegedRef == "" {
		return CheckOutcome{StateUnknown, ReasonSubjectNotVerified}
	}
	if s.PrivilegedRef == s.UnprivilegedRef {
		return CheckOutcome{StateNo, ReasonSubjectsNotDistinct}
	}
	if s.PrivilegedRoleAdmin != StateYes || s.UnprivilegedRoleMember != StateYes {
		return CheckOutcome{StateUnknown, ReasonRoleNotStated}
	}
	if s.SessionBound != StateYes {
		return CheckOutcome{StateUnknown, ReasonSessionUnbound}
	}
	return CheckOutcome{StateYes, ReasonRolesStatedVerified}
}

// checkFunctionEvidence — (c): 일반 사용자 응답이 관리자 전용 데이터(관리자 응답과 같은 값)를 비공개로 드러냈는가.
// 구체적인 No(오류·틀·공개·거부·불일치)를 먼저 보고, 하나라도 확인되지 않았으면 Unknown이다.
func checkFunctionEvidence(f VerticalFacts) CheckOutcome {
	if f.UnprivilegedOpened == StateNo {
		// 거부인데 관리자 데이터가 같다고 나오면 모순이다(판정하지 않는다).
		if f.AdminDataMatch == StateYes {
			return CheckOutcome{StateUnknown, ReasonFunctionContradiction}
		}
		return CheckOutcome{StateNo, ReasonFunctionAccessDenied}
	}
	switch {
	case f.ErrorExcluded == StateNo:
		return CheckOutcome{StateNo, ReasonFunctionErrorResponse}
	case f.TemplateExcluded == StateNo:
		return CheckOutcome{StateNo, ReasonFunctionTemplateResponse}
	case f.AnonymousDenied == StateNo:
		return CheckOutcome{StateNo, ReasonFunctionPublicResponse}
	case f.AdminNormal == StateNo:
		return CheckOutcome{StateUnknown, ReasonFunctionAdminNotNormal}
	case f.AdminDataMatch == StateNo || f.SameFunction == StateNo:
		return CheckOutcome{StateNo, ReasonFunctionDataNoMatch}
	case f.AuditComplete != StateYes:
		return CheckOutcome{StateUnknown, ReasonFunctionAuditIncomplete}
	}
	for _, st := range []CheckState{f.SameFunction, f.AdminNormal, f.UnprivilegedOpened, f.AdminDataMatch, f.AnonymousDenied, f.TemplateExcluded, f.ErrorExcluded} {
		if st != StateYes {
			return CheckOutcome{StateUnknown, ReasonFunctionEvidenceUnverifiable}
		}
	}
	return CheckOutcome{StateYes, ReasonFunctionAdminDataExposed}
}

// EvaluateVertical은 수직 접근통제 사례 하나를 (a)(b)(c)로 보수적으로 판정한다. 순수 함수다.
//   - Confirmed: 정책 금지(예외 없음)·역할 진술과 신원·세션 귀속·관리자 전용 데이터 노출이 모두 확인됐다.
//   - Allowed: 정책이 일반 사용자에게 이 기능을 허용한다(정상 허용 접근, BFLA 아님). 일반 사용자 신원은 확인돼야 한다.
//   - Suspected: 정책 내용만 모르고(Unknown 금지 여부·예외) (b)(c)는 확인됐다. 확정이 아니다.
//   - Undecidable: 그 밖 전부(접근 거부 관찰·근거 부족·세션 섞임·정책 없음 포함). 사유로 구분한다.
func EvaluateVertical(c VerticalCase, observedAt time.Time) OracleVerdict {
	policy := checkFunctionPolicy(c.Policy, observedAt.UTC())
	identity := checkRoleSubjects(c.Subjects)
	evidence := checkFunctionEvidence(c.Facts)
	value := Undecidable
	verified := identity.State == StateYes && evidence.State == StateYes
	switch {
	case policy.Reason == ReasonFunctionMemberDenied && verified:
		value = Confirmed
	case policy.Reason == ReasonFunctionMemberAllowed || policy.Reason == ReasonFunctionExceptionAllows:
		if c.Subjects.UnprivilegedStatus == SubjectVerified && c.Subjects.UnprivilegedRef != "" {
			value = Allowed
		}
	case (policy.Reason == ReasonExpectedAccessUnknown || policy.Reason == ReasonFunctionExceptionUnknown) && verified:
		value = Suspected
	}
	reasons := []JudgeReason{policy.Reason, identity.Reason, evidence.Reason}
	if value == Allowed {
		reasons = []JudgeReason{policy.Reason}
	}
	return OracleVerdict{Value: value, PolicyCheck: policy.State, IdentityCheck: identity.State, DataCheck: evidence.State, ReasonCodes: reasons}
}
