package oracle

import (
	"testing"
	"time"
)

// 읽기 기반 수평(BOLA·IDOR) 판정 결정표 시험(docs/contracts/selected-access-review.md §4-1). HTTP 200·공개 정보·반사·소유 미확인·
// 세션 섞임이 거짓 확정을 내지 않는지 본다.
func readBase() (ReadCase, time.Time) {
	at := time.Date(2026, 12, 2, 3, 0, 0, 0, time.UTC)
	return ReadCase{
		Policy: PolicyAssertion{ExpectedAccess: AccessDeny, Sharing: ResolvedNone, Delegation: ResolvedNone, HasRegisteredSource: true,
			HintMatchesCanonical: true, ValidFrom: at.Add(-time.Hour), ValidUntil: at.Add(time.Hour)},
		Subjects: ReadSubjects{Subjects: SubjectContext{OwnerStatus: SubjectVerified, EvaluatedStatus: SubjectVerified, OwnerRef: "subject-a", EvaluatedRef: "subject-b"},
			OwnerMember: StateYes, CrossMember: StateYes, SessionBound: StateYes},
		Facts: ReadFacts{SameObject: StateYes, OwnerNormal: StateYes, Ownership: StateYes, CrossOpened: StateYes, CrossOwnerIsOwner: StateYes,
			OwnerDataMatch: StateYes, AnonymousDenied: StateYes, ReflectionExcluded: StateYes, TemplateExcluded: StateYes, ErrorExcluded: StateYes,
			AuditComplete: StateYes},
	}, at
}

func TestEvaluateReadConfirmedOnlyWithAllEvidence(t *testing.T) {
	c, at := readBase()
	v := EvaluateRead(c, at)
	if v.Value != Confirmed || v.ReasonCodes[0] != ReasonPolicyDenyResolved || v.ReasonCodes[1] != ReasonReadRolesStatedVerified || v.ReasonCodes[2] != ReasonObjectOwnerDataExposed {
		t.Fatalf("all evidence: %+v", v)
	}
	if v.PolicyCheck != StateYes || v.IdentityCheck != StateYes || v.DataCheck != StateYes {
		t.Fatalf("checks: %+v", v)
	}
}

func TestEvaluateReadDecisionTable(t *testing.T) {
	cases := map[string]struct {
		edit   func(*ReadCase)
		value  VerdictValue
		reason JudgeReason
	}{
		// 정책(표식 판정과 같은 검사)
		"policy missing":        {func(c *ReadCase) { c.Policy.HasRegisteredSource = false }, Undecidable, ReasonExpectedAccessPolicyMissing},
		"policy expired":        {func(c *ReadCase) { c.Policy.ValidUntil = c.Policy.ValidFrom.Add(time.Minute) }, Undecidable, ReasonExpectedAccessPolicyInvalid},
		"policy allows":         {func(c *ReadCase) { c.Policy.ExpectedAccess = AccessAllow }, Allowed, ReasonPolicyAllows},
		"sharing allows":        {func(c *ReadCase) { c.Policy.Sharing = ResolvedAllow }, Allowed, ReasonSharingOrDelegationAllows},
		"delegation unknown":    {func(c *ReadCase) { c.Policy.Delegation = ResolutionUnknown }, Suspected, ReasonSharingOrDelegationUnknown},
		"expected access maybe": {func(c *ReadCase) { c.Policy.ExpectedAccess = AccessUnknown }, Suspected, ReasonExpectedAccessUnknown},
		// 신원·역할·세션
		"session mixed":         {func(c *ReadCase) { c.Subjects.SessionBound = StateNo }, Undecidable, ReasonReadSessionMixed},
		"session not rechecked": {func(c *ReadCase) { c.Subjects.SessionBound = StateUnknown }, Undecidable, ReasonReadSessionUnbound},
		"same subject":          {func(c *ReadCase) { c.Subjects.Subjects.EvaluatedRef = "subject-a" }, Undecidable, ReasonSubjectsNotDistinct},
		"cross login failed": {func(c *ReadCase) {
			c.Subjects.Subjects.EvaluatedStatus, c.Subjects.Subjects.EvaluatedRef = SubjectUnknown, ""
		}, Undecidable, ReasonSubjectNotVerified},
		"cross is admin":      {func(c *ReadCase) { c.Subjects.CrossMember = StateNo }, Undecidable, ReasonReadRoleNotStated},
		"owner role unstated": {func(c *ReadCase) { c.Subjects.OwnerMember = StateUnknown }, Undecidable, ReasonReadRoleNotStated},
		// 데이터·소유 근거
		"cross denied": {func(c *ReadCase) {
			c.Facts.CrossOpened, c.Facts.CrossOwnerIsOwner, c.Facts.OwnerDataMatch = StateNo, StateUnknown, StateNo
		}, Undecidable, ReasonObjectAccessDenied},
		"denied but owner data":   {func(c *ReadCase) { c.Facts.CrossOpened = StateNo }, Undecidable, ReasonObjectContradiction},
		"owner read not normal":   {func(c *ReadCase) { c.Facts.OwnerNormal = StateNo }, Undecidable, ReasonObjectOwnerNotNormal},
		"object not owned by a":   {func(c *ReadCase) { c.Facts.Ownership = StateNo }, Undecidable, ReasonObjectOwnershipUnverified},
		"ownership unknown":       {func(c *ReadCase) { c.Facts.Ownership = StateUnknown }, Undecidable, ReasonObjectOwnershipUnverified},
		"error response":          {func(c *ReadCase) { c.Facts.ErrorExcluded = StateNo }, Undecidable, ReasonObjectErrorResponse},
		"common html template":    {func(c *ReadCase) { c.Facts.TemplateExcluded = StateNo }, Undecidable, ReasonObjectTemplateResponse},
		"id reflected":            {func(c *ReadCase) { c.Facts.ReflectionExcluded = StateNo }, Undecidable, ReasonObjectReflection},
		"public object":           {func(c *ReadCase) { c.Facts.AnonymousDenied = StateNo }, Undecidable, ReasonObjectPublicResponse},
		"cross got other owner":   {func(c *ReadCase) { c.Facts.CrossOwnerIsOwner = StateNo }, Undecidable, ReasonObjectOwnershipContradicted},
		"different owner data":    {func(c *ReadCase) { c.Facts.OwnerDataMatch = StateNo }, Undecidable, ReasonObjectDataNoMatch},
		"different object":        {func(c *ReadCase) { c.Facts.SameObject = StateNo }, Undecidable, ReasonObjectDataNoMatch},
		"audit incomplete":        {func(c *ReadCase) { c.Facts.AuditComplete = StateUnknown }, Undecidable, ReasonObjectAuditIncomplete},
		"status 200 only":         {func(c *ReadCase) { c.Facts.OwnerDataMatch = StateUnknown }, Undecidable, ReasonObjectEvidenceUnverifiable},
		"anonymous not checked":   {func(c *ReadCase) { c.Facts.AnonymousDenied = StateUnknown }, Undecidable, ReasonObjectEvidenceUnverifiable},
		"reflection not checked":  {func(c *ReadCase) { c.Facts.ReflectionExcluded = StateUnknown }, Undecidable, ReasonObjectEvidenceUnverifiable},
		"policy unknown but weak": {func(c *ReadCase) { c.Policy.ExpectedAccess, c.Facts.AnonymousDenied = AccessUnknown, StateNo }, Undecidable, ReasonExpectedAccessUnknown},
	}
	for name, tc := range cases {
		c, at := readBase()
		tc.edit(&c)
		v := EvaluateRead(c, at)
		if v.Value != tc.value {
			t.Errorf("%s: value %s want %s (%v)", name, v.Value, tc.value, v.ReasonCodes)
			continue
		}
		found := false
		for _, r := range v.ReasonCodes {
			found = found || r == tc.reason
		}
		if !found {
			t.Errorf("%s: reasons %v want %s", name, v.ReasonCodes, tc.reason)
		}
	}
}

// 판정은 관찰 시각에 정책이 유효해야 하고, 같은 입력은 같은 판정이다(순수 함수).
func TestEvaluateReadIsPureAndTimeBound(t *testing.T) {
	c, at := readBase()
	first, second := EvaluateRead(c, at), EvaluateRead(c, at)
	if first.Value != second.Value || len(first.ReasonCodes) != len(second.ReasonCodes) {
		t.Fatal("same input gave different verdicts")
	}
	if v := EvaluateRead(c, at.Add(2*time.Hour)); v.Value != Undecidable || v.ReasonCodes[0] != ReasonExpectedAccessPolicyInvalid {
		t.Fatalf("observed after policy window: %+v", v)
	}
}
