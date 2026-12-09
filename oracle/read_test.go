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

// 인증 없이 열림(결정안 docs/unauthenticated-owner-data-decision.md §3·§10): 세션 없는 응답도 열렸을 때 다섯 사실(운영자 직접
// 소유자 전용 답·세션 없는 응답의 소유자 칸 A·소유자 전용 칸 값 같음·오류 응답 아님·ID 되돌림 아님)이 모두 확인되면 확정이고
// 사유는 BOLA 사유가 아니다. 하나라도 모르거나 아니면 지금처럼 object_public_response(판단 불가)다.
func anonymousOpenBase() (ReadCase, time.Time) {
	c, at := readBase()
	c.Facts.AnonymousDenied = StateNo
	c.Facts.AnonymousOwnerIsOwner, c.Facts.AnonymousDataMatch = StateYes, StateYes
	c.Facts.AnonymousErrorExcluded, c.Facts.AnonymousReflectionExcluded, c.Facts.PolicyOperatorStated = StateYes, StateYes, StateYes
	return c, at
}

func TestEvaluateReadAnonymousOpenConfirmed(t *testing.T) {
	c, at := anonymousOpenBase()
	v := EvaluateRead(c, at)
	want := []JudgeReason{ReasonPolicyDenyResolved, ReasonReadRolesStatedVerified, ReasonObjectAnonymousOwnerDataExposed}
	if v.Value != Confirmed || v.DataCheck != StateYes || len(v.ReasonCodes) != len(want) {
		t.Fatalf("인증 없이 열림 확정이 아님: %+v", v)
	}
	for i := range want {
		if v.ReasonCodes[i] != want[i] {
			t.Fatalf("사유 %v, 기대 %v", v.ReasonCodes, want)
		}
	}
	for _, r := range v.ReasonCodes {
		if r == ReasonObjectOwnerDataExposed || r == ReasonObjectPublicResponse {
			t.Fatalf("BOLA·공개 사유가 같이 나옴: %v", v.ReasonCodes)
		}
	}
	// 세션 없는 요청이 거부되면 다섯 사실과 무관하게 지금처럼 BOLA 확정이다(§10-4).
	c.Facts.AnonymousDenied = StateYes
	if v := EvaluateRead(c, at); v.Value != Confirmed || v.ReasonCodes[2] != ReasonObjectOwnerDataExposed {
		t.Fatalf("세션 없음 거부인데 BOLA 확정이 아님: %+v", v)
	}
}

func TestEvaluateReadAnonymousOpenNeedsEveryFact(t *testing.T) {
	facts := map[string]func(*ReadFacts) *CheckState{
		"정책 출처(운영자 직접 답)":    func(f *ReadFacts) *CheckState { return &f.PolicyOperatorStated },
		"세션 없는 응답 소유자 칸 A":   func(f *ReadFacts) *CheckState { return &f.AnonymousOwnerIsOwner },
		"세션 없는 응답 소유자 전용 값":  func(f *ReadFacts) *CheckState { return &f.AnonymousDataMatch },
		"세션 없는 응답 오류 아님":     func(f *ReadFacts) *CheckState { return &f.AnonymousErrorExcluded },
		"세션 없는 응답 ID 되돌림 아님": func(f *ReadFacts) *CheckState { return &f.AnonymousReflectionExcluded },
	}
	for name, field := range facts {
		for _, st := range []CheckState{StateUnknown, StateNo, ""} {
			c, at := anonymousOpenBase()
			*field(&c.Facts) = st
			v := EvaluateRead(c, at)
			if v.Value != Undecidable || v.ReasonCodes[2] != ReasonObjectPublicResponse {
				t.Errorf("%s=%q: %s %v, 기대 판단 불가 object_public_response", name, st, v.Value, v.ReasonCodes)
			}
		}
	}
	// 교차 비교 쪽 배제 규칙·감사는 인증 없이 열림에도 그대로 걸린다.
	for name, edit := range map[string]func(*ReadCase){
		"교차 오류 응답":     func(c *ReadCase) { c.Facts.ErrorExcluded = StateNo },
		"교차 ID 되돌림":    func(c *ReadCase) { c.Facts.ReflectionExcluded = StateNo },
		"틀 응답":         func(c *ReadCase) { c.Facts.TemplateExcluded = StateNo },
		"교차 소유자 다름":    func(c *ReadCase) { c.Facts.CrossOwnerIsOwner = StateNo },
		"교차 데이터 다름":    func(c *ReadCase) { c.Facts.OwnerDataMatch = StateNo },
		"감사 미완":        func(c *ReadCase) { c.Facts.AuditComplete = StateUnknown },
		"A 소유 아님":      func(c *ReadCase) { c.Facts.Ownership = StateNo },
		"교차 확인 안 됨":    func(c *ReadCase) { c.Facts.OwnerDataMatch = StateUnknown },
		"세션 섞임":        func(c *ReadCase) { c.Subjects.SessionBound = StateNo },
		"정책 내용 모름":     func(c *ReadCase) { c.Policy.ExpectedAccess = AccessUnknown },
		"같은 객체 확인 안 됨": func(c *ReadCase) { c.Facts.SameObject = StateUnknown },
	} {
		c, at := anonymousOpenBase()
		edit(&c)
		if v := EvaluateRead(c, at); v.Value == Confirmed {
			t.Errorf("%s: 확정됨 %v", name, v.ReasonCodes)
		}
	}
}
