package oracle

import (
	"testing"
	"time"
)

// 수직(BFLA) 판정 결정표 시험(docs/contracts/multi-account-authorization.md §5). 지시서 S5·S6 반례가 거짓 확정을 내지 않는지 본다.
func verticalBase() (VerticalCase, time.Time) {
	at := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	return VerticalCase{
		Policy: FunctionPolicy{MemberAccess: AccessDeny, Exception: ResolvedNone, ReadOnly: true, HasRegisteredSource: true, HintMatchesCanonical: true,
			ValidFrom: at.Add(-time.Hour), ValidUntil: at.Add(time.Hour)},
		Subjects: RoleSubjects{PrivilegedStatus: SubjectVerified, UnprivilegedStatus: SubjectVerified, PrivilegedRef: "subject-admin", UnprivilegedRef: "subject-member",
			PrivilegedRoleAdmin: StateYes, UnprivilegedRoleMember: StateYes, SessionBound: StateYes},
		Facts: VerticalFacts{SameFunction: StateYes, AdminNormal: StateYes, UnprivilegedOpened: StateYes, AdminDataMatch: StateYes, AnonymousDenied: StateYes,
			TemplateExcluded: StateYes, ErrorExcluded: StateYes, AuditComplete: StateYes},
	}, at
}

func TestEvaluateVerticalConfirmedOnlyWithAllEvidence(t *testing.T) {
	c, at := verticalBase()
	v := EvaluateVertical(c, at)
	if v.Value != Confirmed || v.ReasonCodes[0] != ReasonFunctionMemberDenied || v.ReasonCodes[1] != ReasonRolesStatedVerified || v.ReasonCodes[2] != ReasonFunctionAdminDataExposed {
		t.Fatalf("all evidence: %+v", v)
	}
}

func TestEvaluateVerticalDecisionTable(t *testing.T) {
	cases := map[string]struct {
		edit   func(*VerticalCase)
		value  VerdictValue
		reason JudgeReason
	}{
		// 정책
		"policy missing":          {func(c *VerticalCase) { c.Policy.HasRegisteredSource = false }, Undecidable, ReasonExpectedAccessPolicyMissing},
		"policy hint mismatch":    {func(c *VerticalCase) { c.Policy.HintMatchesCanonical = false }, Undecidable, ReasonExpectedAccessPolicyInvalid},
		"policy expired":          {func(c *VerticalCase) { c.Policy.ValidUntil = c.Policy.ValidFrom.Add(time.Minute) }, Undecidable, ReasonExpectedAccessPolicyInvalid},
		"member allowed function": {func(c *VerticalCase) { c.Policy.MemberAccess = AccessAllow }, Allowed, ReasonFunctionMemberAllowed},
		"delegated to member":     {func(c *VerticalCase) { c.Policy.Exception = ResolvedAllow }, Allowed, ReasonFunctionExceptionAllows},
		"exception unknown":       {func(c *VerticalCase) { c.Policy.Exception = ResolutionUnknown }, Suspected, ReasonFunctionExceptionUnknown},
		"member access unknown":   {func(c *VerticalCase) { c.Policy.MemberAccess = AccessUnknown }, Suspected, ReasonExpectedAccessUnknown},
		"state changing function": {func(c *VerticalCase) { c.Policy.ReadOnly = false }, Undecidable, ReasonFunctionNotReadOnly},
		"unknown enum":            {func(c *VerticalCase) { c.Policy.MemberAccess = "maybe" }, Undecidable, ReasonExpectedAccessPolicyInvalid},
		// 신원·역할·세션(S5)
		"admin session mixed":       {func(c *VerticalCase) { c.Subjects.SessionBound = StateNo }, Undecidable, ReasonSessionMixed},
		"session not bound":         {func(c *VerticalCase) { c.Subjects.SessionBound = StateUnknown }, Undecidable, ReasonSessionUnbound},
		"same identity":             {func(c *VerticalCase) { c.Subjects.UnprivilegedRef = c.Subjects.PrivilegedRef }, Undecidable, ReasonSubjectsNotDistinct},
		"expired member session":    {func(c *VerticalCase) { c.Subjects.UnprivilegedStatus = SubjectExpired }, Undecidable, ReasonSubjectNotVerified},
		"member login failed":       {func(c *VerticalCase) { c.Subjects.UnprivilegedStatus, c.Subjects.UnprivilegedRef = SubjectUnknown, "" }, Undecidable, ReasonSubjectNotVerified},
		"admin role not stated":     {func(c *VerticalCase) { c.Subjects.PrivilegedRoleAdmin = StateUnknown }, Undecidable, ReasonRoleNotStated},
		"member role misregistered": {func(c *VerticalCase) { c.Subjects.UnprivilegedRoleMember = StateNo }, Undecidable, ReasonRoleNotStated},
		// 기능 근거(S6)
		"member denied":             {func(c *VerticalCase) { c.Facts.UnprivilegedOpened, c.Facts.AdminDataMatch = StateNo, StateNo }, Undecidable, ReasonFunctionAccessDenied},
		"denied but data":           {func(c *VerticalCase) { c.Facts.UnprivilegedOpened = StateNo }, Undecidable, ReasonFunctionContradiction},
		"common html template":      {func(c *VerticalCase) { c.Facts.TemplateExcluded = StateNo }, Undecidable, ReasonFunctionTemplateResponse},
		"error response":            {func(c *VerticalCase) { c.Facts.ErrorExcluded = StateNo }, Undecidable, ReasonFunctionErrorResponse},
		"public function":           {func(c *VerticalCase) { c.Facts.AnonymousDenied = StateNo }, Undecidable, ReasonFunctionPublicResponse},
		"status 200 only":           {func(c *VerticalCase) { c.Facts.AdminDataMatch = StateUnknown }, Undecidable, ReasonFunctionEvidenceUnverifiable},
		"different data":            {func(c *VerticalCase) { c.Facts.AdminDataMatch = StateNo }, Undecidable, ReasonFunctionDataNoMatch},
		"admin control failed":      {func(c *VerticalCase) { c.Facts.AdminNormal = StateNo }, Undecidable, ReasonFunctionAdminNotNormal},
		"truncated response":        {func(c *VerticalCase) { c.Facts.AdminNormal = StateUnknown }, Undecidable, ReasonFunctionEvidenceUnverifiable},
		"audit incomplete":          {func(c *VerticalCase) { c.Facts.AuditComplete = StateUnknown }, Undecidable, ReasonFunctionAuditIncomplete},
		"different function":        {func(c *VerticalCase) { c.Facts.SameFunction = StateNo }, Undecidable, ReasonFunctionDataNoMatch},
		"anonymous control missing": {func(c *VerticalCase) { c.Facts.AnonymousDenied = StateUnknown }, Undecidable, ReasonFunctionEvidenceUnverifiable},
		"zero facts":                {func(c *VerticalCase) { c.Facts = VerticalFacts{} }, Undecidable, ReasonFunctionAuditIncomplete},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			c, at := verticalBase()
			tc.edit(&c)
			v := EvaluateVertical(c, at)
			found := false
			for _, r := range v.ReasonCodes {
				found = found || r == tc.reason
			}
			if v.Value != tc.value || !found {
				t.Fatalf("got %s %v, want %s with %s", v.Value, v.ReasonCodes, tc.value, tc.reason)
			}
		})
	}
}

// 사실이 모두 확인돼도 정책이 허용이면 Allowed(정상 허용 접근)이고, 정책 금지인데 사실 하나라도 모르면 확정하지 않는다.
// 모든 사실 칸을 하나씩 Unknown으로 바꿔 거짓 확정이 없는지 본다.
func TestEvaluateVerticalNoConfirmedWhenAnyFactUnknown(t *testing.T) {
	edits := []func(*VerticalFacts){
		func(f *VerticalFacts) { f.SameFunction = StateUnknown },
		func(f *VerticalFacts) { f.AdminNormal = StateUnknown },
		func(f *VerticalFacts) { f.UnprivilegedOpened = StateUnknown },
		func(f *VerticalFacts) { f.AdminDataMatch = StateUnknown },
		func(f *VerticalFacts) { f.AnonymousDenied = StateUnknown },
		func(f *VerticalFacts) { f.TemplateExcluded = StateUnknown },
		func(f *VerticalFacts) { f.ErrorExcluded = StateUnknown },
		func(f *VerticalFacts) { f.AuditComplete = StateUnknown },
	}
	for i, edit := range edits {
		c, at := verticalBase()
		edit(&c.Facts)
		if v := EvaluateVertical(c, at); v.Value == Confirmed {
			t.Fatalf("fact %d unknown confirmed: %+v", i, v)
		}
	}
	// 관찰 시각이 0이면 정책 창을 열린 것으로 보지 않는다.
	c, _ := verticalBase()
	if v := EvaluateVertical(c, time.Time{}); v.Value == Confirmed {
		t.Fatalf("zero observation time confirmed: %+v", v)
	}
}
