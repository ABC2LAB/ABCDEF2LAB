package oracle

import "time"

// 읽기 기반 수평 접근통제(BOLA·세부 IDOR) 판정이다(docs/contracts/selected-access-review.md §4-1, 열린 결정 R1 구현).
// 표식 기반 수평 판정(Evaluate)과 따로 둔다: 표식 판정은 A가 만든 시험 객체의 무작위 표식으로 소유·데이터를 증명하지만, 이
// 판정은 운영 대상의 기존 객체를 읽기만 해서 (1) 대상이 응답에 적은 소유자 신원이 A이고 (2) B가 받은 응답에도 같은 소유자(A)와
// A가 받은 것과 같은 소유자 전용 데이터가 있으며 (3) 세션 없는 요청은 거부됐다는 사실로 판정한다. 정책·신원 검사는 표식 판정과
// 같은 함수를 쓴다(기준을 약화하지 않는다).
//
// 세션 없는 요청도 열렸으면 지금까지는 공개 정보일 수 있어 판단 불가(object_public_response)였다. v2부터는 운영자가 그 경로에
// 직접 소유자 전용이라고 답했고, 세션 없는 응답의 소유자 칸이 A이며 소유자 전용 칸 값이 A가 받은 것과 같고, 오류 응답·ID 되돌림이
// 아니면 확정하되 BOLA 사유가 아니라 "인증 없이 열림" 사유로 둔다(결정안 docs/unauthenticated-owner-data-decision.md §3). 그 다섯
// 사실 중 하나라도 확인되지 않으면 지금처럼 object_public_response다.
//
// 이 판정도 순수하다: 관찰을 사실(ReadFacts)로 바꾸는 일(E② 안 소유자 칸·소유자 전용 칸의 실행별 키 digest 비교, 요청 ID 반사·
// 오류·틀 배제)은 어댑터의 몫이다. 기본값은 Undecidable이다. HTTP 200만으로 확정하지 않는다.

// ReadSpecVersion은 읽기 기반 수평 판정 계약 판이다. 판정 사유·입력 칸이 바뀌면 판을 올린다.
const ReadSpecVersion = "bola-read-oracle/v2"

// 읽기 기반 판정 사유다. 화면·보고서는 이 값으로 '접근 거부 관찰'·'미검증'을 가른다.
const (
	ReasonReadRolesStatedVerified     JudgeReason = "read_subjects_member_verified"
	ReasonReadRoleNotStated           JudgeReason = "read_role_not_stated"
	ReasonReadSessionMixed            JudgeReason = "read_session_mixed"
	ReasonReadSessionUnbound          JudgeReason = "read_session_unbound"
	ReasonObjectOwnerDataExposed      JudgeReason = "object_owner_data_exposed"
	ReasonObjectAccessDenied          JudgeReason = "object_access_denied"
	ReasonObjectContradiction         JudgeReason = "object_denied_with_owner_data"
	ReasonObjectOwnerNotNormal        JudgeReason = "object_owner_not_normal"
	ReasonObjectOwnershipUnverified   JudgeReason = "object_ownership_unverified"
	ReasonObjectDataNoMatch           JudgeReason = "object_data_no_match"
	ReasonObjectReflection            JudgeReason = "object_reflection_present"
	ReasonObjectPublicResponse        JudgeReason = "object_public_response"
	ReasonObjectErrorResponse         JudgeReason = "object_error_response"
	ReasonObjectTemplateResponse      JudgeReason = "object_template_response"
	ReasonObjectAuditIncomplete       JudgeReason = "object_audit_incomplete"
	ReasonObjectEvidenceUnverifiable  JudgeReason = "object_evidence_unverifiable"
	ReasonObjectOwnershipContradicted JudgeReason = "object_ownership_contradicted"
	// ReasonObjectAnonymousOwnerDataExposed는 소유자 전용 자원이 세션 없는 요청에도 같은 소유자 전용 데이터로 열렸다는 사유다
	// (결정안 docs/unauthenticated-owner-data-decision.md §3, BOLA로 부르지 않는다). 보고서·화면은 이 사유로 보이는 분류를
	// anonymous_open으로 바꾼다(report.AccessClassShown).
	ReasonObjectAnonymousOwnerDataExposed JudgeReason = "object_anonymous_owner_data_exposed"
)

// ReadSubjects는 A(소유)·B(교차) 계정의 신원 확인과 역할 진술이다. 역할은 운영자 진술만 인정한다(D2: 두 계정 모두 일반 회원).
// SessionBound는 B의 객체 조회가 B 세션 하나만 실었다는 확인(조회 뒤 B 신원 재확인)이다.
type ReadSubjects struct {
	Subjects     SubjectContext
	OwnerMember  CheckState
	CrossMember  CheckState
	SessionBound CheckState
}

// ReadFacts는 어댑터가 E² 관찰로 만든 비교 사실이다. 원문 값·본문은 이 패키지에 오지 않는다.
//   - SameObject: A·B·세션 없음 요청이 같은 정확한 경로(같은 객체 ID)다.
//   - OwnerNormal: A 응답이 완결된 정상 JSON이고 선언한 소유자 전용 칸이 모두 비지 않았다.
//   - Ownership: A 응답의 소유자 칸 값이 A 신원과 같다(대상이 적은 소유 근거, E² 안 digest 비교). No면 A 소유가 아니다.
//   - CrossOpened: B 응답이 완결됐고 거부(401·403·404)가 아니다. No면 접근 거부 관찰이다.
//   - CrossOwnerIsOwner: B 응답의 소유자 칸 값도 A 신원이다(B가 자기 객체가 아니라 A의 객체를 받았다).
//   - OwnerDataMatch: B 응답의 소유자 전용 칸 값이 A 응답 값과 같다(E² 안 digest 비교).
//   - AnonymousDenied: 세션 없는 같은 요청이 거부됐다(공개 정보 배제).
//   - AnonymousOwnerIsOwner·AnonymousDataMatch·AnonymousErrorExcluded·AnonymousReflectionExcluded: 세션 없는 응답(AnonymousDenied가
//     No일 때만 본다)의 소유자 칸이 A 신원이고, 소유자 전용 칸 값이 A 값과 같으며, 오류 응답·요청 ID 되돌림이 아니다.
//   - PolicyOperatorStated: 적용 정책이 운영자가 그 메서드·경로 틀에 직접 답한 소유자 전용이다(선언 재사용이 아니다).
//   - ReflectionExcluded: 소유자 전용 값이 요청한 객체 ID를 되돌린 것이 아니다.
//   - TemplateExcluded·ErrorExcluded: 공통 HTML 틀·오류 응답이 아니다.
//   - AuditComplete: 판정에 쓴 요청 모두 E² 감사가 끝났다.
type ReadFacts struct {
	SameObject         CheckState
	OwnerNormal        CheckState
	Ownership          CheckState
	CrossOpened        CheckState
	CrossOwnerIsOwner  CheckState
	OwnerDataMatch     CheckState
	AnonymousDenied    CheckState
	ReflectionExcluded CheckState
	TemplateExcluded   CheckState
	ErrorExcluded      CheckState
	AuditComplete      CheckState

	AnonymousOwnerIsOwner       CheckState
	AnonymousDataMatch          CheckState
	AnonymousErrorExcluded      CheckState
	AnonymousReflectionExcluded CheckState
	PolicyOperatorStated        CheckState
}

// anonymousExposed는 세션 없는 응답이 "인증 없이 열림" 근거가 되는 다섯 사실이 모두 확인됐는가다. 하나라도 모르면 거짓이다.
func anonymousExposed(f ReadFacts) bool {
	for _, st := range []CheckState{f.AnonymousOwnerIsOwner, f.AnonymousDataMatch, f.AnonymousErrorExcluded,
		f.AnonymousReflectionExcluded, f.PolicyOperatorStated} {
		if st != StateYes {
			return false
		}
	}
	return true
}

// ReadCase는 객체 하나·계정 짝 하나의 판정 입력이다. 정책은 표식 판정과 같은 등록 정책(owner_only → B 거부, 공유·위임 없음)이다.
type ReadCase struct {
	Policy   PolicyAssertion
	Subjects ReadSubjects
	Facts    ReadFacts
}

// checkReadSubjects — (b): A·B가 확인된 서로 다른 주체이고, 운영자가 둘 다 일반 회원으로 진술했으며, B 조회가 B 세션 하나만 실었는가.
func checkReadSubjects(s ReadSubjects) CheckOutcome {
	if s.SessionBound == StateNo {
		return CheckOutcome{StateNo, ReasonReadSessionMixed}
	}
	if identity := checkIdentity(s.Subjects); identity.State != StateYes {
		return identity
	}
	if s.OwnerMember != StateYes || s.CrossMember != StateYes {
		return CheckOutcome{StateUnknown, ReasonReadRoleNotStated}
	}
	if s.SessionBound != StateYes {
		return CheckOutcome{StateUnknown, ReasonReadSessionUnbound}
	}
	return CheckOutcome{StateYes, ReasonReadRolesStatedVerified}
}

// checkReadEvidence — (c): B 응답이 A 소유 객체의 소유자 전용 데이터를 비공개로 드러냈는가. 구체적인 No를 먼저 보고, 하나라도
// 확인되지 않았으면 Unknown이다.
func checkReadEvidence(f ReadFacts) CheckOutcome {
	if f.CrossOpened == StateNo {
		// 거부인데 같은 소유자 데이터가 나왔다면 모순이다(판정하지 않는다).
		if f.OwnerDataMatch == StateYes || f.CrossOwnerIsOwner == StateYes {
			return CheckOutcome{StateUnknown, ReasonObjectContradiction}
		}
		return CheckOutcome{StateNo, ReasonObjectAccessDenied}
	}
	switch {
	case f.OwnerNormal == StateNo:
		return CheckOutcome{StateUnknown, ReasonObjectOwnerNotNormal}
	case f.Ownership == StateNo:
		// A 소유가 아닌 객체는 A·B 수평 비교 대상이 아니다(B 자신의 객체이거나 다른 주체의 객체).
		return CheckOutcome{StateNo, ReasonObjectOwnershipUnverified}
	case f.Ownership != StateYes:
		return CheckOutcome{StateUnknown, ReasonObjectOwnershipUnverified}
	case f.ErrorExcluded == StateNo:
		return CheckOutcome{StateNo, ReasonObjectErrorResponse}
	case f.TemplateExcluded == StateNo:
		return CheckOutcome{StateNo, ReasonObjectTemplateResponse}
	case f.ReflectionExcluded == StateNo:
		return CheckOutcome{StateNo, ReasonObjectReflection}
	case f.AnonymousDenied == StateNo && !anonymousExposed(f):
		return CheckOutcome{StateNo, ReasonObjectPublicResponse}
	case f.CrossOwnerIsOwner == StateNo:
		// B 응답의 소유자가 A가 아니다: 같은 경로라도 다른 객체를 받았거나 소유자 칸이 바뀌었다.
		return CheckOutcome{StateNo, ReasonObjectOwnershipContradicted}
	case f.OwnerDataMatch == StateNo || f.SameObject == StateNo:
		return CheckOutcome{StateNo, ReasonObjectDataNoMatch}
	case f.AuditComplete != StateYes:
		return CheckOutcome{StateUnknown, ReasonObjectAuditIncomplete}
	}
	for _, st := range []CheckState{f.SameObject, f.OwnerNormal, f.CrossOpened, f.CrossOwnerIsOwner, f.OwnerDataMatch,
		f.ReflectionExcluded, f.TemplateExcluded, f.ErrorExcluded} {
		if st != StateYes {
			return CheckOutcome{StateUnknown, ReasonObjectEvidenceUnverifiable}
		}
	}
	switch f.AnonymousDenied {
	case StateYes:
		return CheckOutcome{StateYes, ReasonObjectOwnerDataExposed}
	case StateNo:
		// 위 switch에서 anonymousExposed가 아니면 이미 object_public_response로 끝났다. 교차 계정에게도 열린 사실은 같은 발견의
		// 일부로 두고 BOLA 사유를 따로 내지 않는다(결정안 §3-3).
		return CheckOutcome{StateYes, ReasonObjectAnonymousOwnerDataExposed}
	}
	return CheckOutcome{StateUnknown, ReasonObjectEvidenceUnverifiable}
}

// EvaluateRead는 읽기 기반 수평 접근통제 사례 하나를 (a)(b)(c)로 보수적으로 판정한다. 순수 함수다. 값을 정하는 규칙은 표식
// 판정(decideValue)과 같다:
//   - Confirmed: 정책 거부(공유·위임 없음)·신원과 역할 진술·세션 결속·A 소유 객체의 소유자 전용 데이터 노출이 모두 확인됐다.
//   - Allowed: 정책이 B의 접근을 허용한다(정상 허용 접근). B 신원은 확인돼야 한다.
//   - Suspected: 정책 내용만 모르고 (b)(c)는 확인됐다. 확정이 아니다.
//   - Undecidable: 그 밖 전부(접근 거부 관찰·소유 미확인·근거 부족 포함). 사유로 구분한다.
func EvaluateRead(c ReadCase, observedAt time.Time) OracleVerdict {
	policy := checkExpectedPolicy(c.Policy, observedAt.UTC())
	identity := checkReadSubjects(c.Subjects)
	evidence := checkReadEvidence(c.Facts)
	value := decideValue(policy.Reason, identity.State, evidence.State, c.Subjects.Subjects)
	reasons := []JudgeReason{policy.Reason, identity.Reason, evidence.Reason}
	if value == Allowed {
		reasons = []JudgeReason{policy.Reason}
	}
	return OracleVerdict{Value: value, PolicyCheck: policy.State, IdentityCheck: identity.State, DataCheck: evidence.State, ReasonCodes: reasons}
}
