package oracle

// knownReasons는 이 패키지의 판정기(표식 Evaluate·읽기 기반 EvaluateRead·기능 수준 EvaluateVertical)가 낼 수 있는 사유 전부다.
// 사유를 새로 만들면 여기에도 넣는다(TestKnownReasonCoversEveryDeclaredReason이 패키지 소스의 JudgeReason 상수와 대조한다).
var knownReasons = map[JudgeReason]struct{}{
	// 정책(model.go — 표식·읽기 기반이 쓰고, 기능 수준도 정책 없음·무효에 쓴다)
	ReasonPolicyDenyResolved: {}, ReasonPolicyAllows: {}, ReasonSharingOrDelegationAllows: {}, ReasonExpectedAccessPolicyMissing: {},
	ReasonExpectedAccessPolicyInvalid: {}, ReasonExpectedAccessUnknown: {}, ReasonSharingOrDelegationUnknown: {},
	// 표식 판정 주체·데이터
	ReasonSubjectsDistinctVerified: {}, ReasonSubjectNotVerified: {}, ReasonSubjectsNotDistinct: {},
	ReasonDataNontrivialMatch: {}, ReasonDataNoMatch: {}, ReasonDataReflectionPresent: {}, ReasonDataTemplatePresent: {}, ReasonDataUnverifiable: {},
	// 읽기 기반 수평 판정
	ReasonReadRolesStatedVerified: {}, ReasonReadRoleNotStated: {}, ReasonReadSessionMixed: {}, ReasonReadSessionUnbound: {},
	ReasonObjectOwnerDataExposed: {}, ReasonObjectAccessDenied: {}, ReasonObjectContradiction: {}, ReasonObjectOwnerNotNormal: {},
	ReasonObjectOwnershipUnverified: {}, ReasonObjectDataNoMatch: {}, ReasonObjectReflection: {}, ReasonObjectPublicResponse: {},
	ReasonObjectErrorResponse: {}, ReasonObjectTemplateResponse: {}, ReasonObjectAuditIncomplete: {}, ReasonObjectEvidenceUnverifiable: {},
	ReasonObjectOwnershipContradicted: {}, ReasonObjectAnonymousOwnerDataExposed: {},
	// 기능 수준 수직 판정
	ReasonFunctionMemberDenied: {}, ReasonFunctionMemberAllowed: {}, ReasonFunctionExceptionAllows: {}, ReasonFunctionExceptionUnknown: {},
	ReasonFunctionNotReadOnly: {}, ReasonRolesStatedVerified: {}, ReasonRoleNotStated: {}, ReasonSessionMixed: {}, ReasonSessionUnbound: {},
	ReasonFunctionAdminDataExposed: {}, ReasonFunctionAccessDenied: {}, ReasonFunctionContradiction: {}, ReasonFunctionAdminNotNormal: {},
	ReasonFunctionDataNoMatch: {}, ReasonFunctionPublicResponse: {}, ReasonFunctionErrorResponse: {}, ReasonFunctionTemplateResponse: {},
	ReasonFunctionAuditIncomplete: {}, ReasonFunctionEvidenceUnverifiable: {},
}

// KnownReason은 이 패키지 판정기가 낼 수 있는 사유인지다. 저장된 판정을 읽는 쪽이 판정기 밖의 사유를 진위 실패로 가를 때 쓴다.
// 한 판정기의 사유만 보면 다른 판정기의 정상 판정이 진위 실패로 읽힌다(12/8 실제 회차: 읽기 기반 확정의 이행점검 계획 거절).
func KnownReason(r JudgeReason) bool {
	_, ok := knownReasons[r]
	return ok
}
