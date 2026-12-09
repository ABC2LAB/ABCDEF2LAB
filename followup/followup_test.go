package followup

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/oracle"
)

// bookDeclaration은 VAmPI 책과 같은 모양(클라이언트가 ID를 정하는 소유자 전용 종류)의 시험 선언이다.
func bookDeclaration() e3contract.Declaration {
	return e3contract.Declaration{Version: e3contract.DeclarationVersion, TargetRef: "target-1", TargetApprovalRevision: "rev-3",
		DeclaredBy: "operator", DeclaredAt: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		Identity: e3contract.IdentitySpec{Path: "/me", SubjectIDPath: "data.username"},
		Types: []e3contract.TypeDeclaration{{Type: "book", Sharing: e3contract.SharingOwnerOnly, OwnerOnlyFields: []string{"secret"},
			Create: e3contract.CreateSpec{Path: "/books/v1", Method: "POST", Kind: e3contract.BodyJSON, BodyTemplate: "{}", MarkerField: "secret", IDField: "book_title"},
			Read:   e3contract.ReadSpec{PathTemplate: "/books/v1/{id}", DataPath: "."}}},
		OwnerAccountLabel: "acct-a", CrossAccountLabel: "acct-b", AccountsSamePrivilege: true}
}

func source(t *testing.T, d e3contract.Declaration) Source {
	t.Helper()
	policy, err := e3contract.Freeze(d, "declaration-job-1")
	if err != nil {
		t.Fatal(err)
	}
	return Source{ResourceType: "book", Verdict: oracle.Confirmed, Declaration: d, Policy: policy,
		Writes:   []e3contract.ConfirmationWrite{{ResourceType: "book", Outcome: e3contract.WriteCreated, ObjectID: "e3id-0123456789abcdef0123456789abcdef"}},
		Accounts: map[string]string{"acct-a": "rev-a1", "acct-b": "rev-b1"}}
}

func current() Current {
	return Current{Accounts: map[string]string{"acct-a": "rev-a1", "acct-b": "rev-b1"},
		Allows: func(method, path string) bool {
			return method == "GET" && (path == "/me" || strings.HasPrefix(path, "/books/v1/"))
		}}
}

// E③ 확정 근거(동결 선언·조회 틀·표식 칸·A/B 계정과 자격 판·쓰기 기록의 객체 ID)를 그대로 재현 입력으로 쓴다(§21).
func TestPrepareUsesConfirmedEvidence(t *testing.T) {
	src := source(t, bookDeclaration())
	plan, reason := Prepare(src, current())
	if reason != "" {
		t.Fatal(reason)
	}
	if plan.Path != "/books/v1/e3id-0123456789abcdef0123456789abcdef" || plan.ObjectID != src.Writes[0].ObjectID || plan.OwnerLabel != "acct-a" ||
		plan.CrossLabel != "acct-b" || plan.OwnerRevision != "rev-a1" || plan.CrossRevision != "rev-b1" || plan.MarkerField != "secret" ||
		plan.Identity.Path != "/me" || plan.PolicyDigest != src.Policy.DigestSHA256 || plan.MaxRequests != MaxRequestsPerItem || MaxRequestsPerItem != 10 {
		t.Fatalf("계획: %+v", plan)
	}
}

// 재현할 수 없으면 송신 없이 고정 사유로 확인 못 함이다. 거절 단계는 검사마다 다른 이름이다(서버 로그로 어느 검사인지 가른다).
func TestPrepareRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		mutate     func(*Source, *Current)
		want, step string
	}{
		"not confirmed": {func(s *Source, _ *Current) { s.Verdict = oracle.Undecidable }, ReasonClassNotSupported, StepVerdictNotConfirmed},
		// 인증 없이 열림 확정은 세션 없는 조회를 다시 봐야 하는데 그 조회는 읽기 기반 계획에만 있다. 읽기 기반 실행 기록이 없으면
		// 계획하지 않는다(교차 계정만 막힌 것을 고쳐짐으로 적지 않게). 기록이 있으면 TestPrepareAnonymousOpenAddsAnonymousRead.
		"anonymous open": {func(s *Source, _ *Current) {
			s.OracleReasons = []oracle.JudgeReason{oracle.ReasonPolicyDenyResolved, oracle.ReasonObjectAnonymousOwnerDataExposed}
		}, ReasonClassNotSupported, StepAnonymousOpenNotSupported},
		"digest mismatch": {func(s *Source, _ *Current) { s.Declaration.Identity.Path = "/whoami" }, ReasonOriginalRequestUnavailable, StepDeclarationUnverified},
		"type missing":    {func(s *Source, _ *Current) { s.ResourceType = "order" }, ReasonOriginalRequestUnavailable, StepTypeNotDeclared},
		"roles undeclared": {func(s *Source, _ *Current) {
			d := s.Declaration
			d.OwnerAccountLabel, d.CrossAccountLabel, d.AccountsSamePrivilege = "", "", false
			*s = refreeze(s, d)
		}, ReasonOriginalRequestUnavailable, StepDeclarationPairInvalid},
		"privilege unconfirmed": {func(s *Source, _ *Current) {
			d := s.Declaration
			d.AccountsSamePrivilege = false
			*s = refreeze(s, d)
		}, ReasonOriginalRequestUnavailable, StepDeclarationPairInvalid},
		"original revision unknown": {func(s *Source, _ *Current) { delete(s.Accounts, "acct-b") }, ReasonOriginalRequestUnavailable, StepOriginalAccountUnknown},
		"owner credential changed":  {func(_ *Source, c *Current) { c.Accounts["acct-a"] = "rev-a2" }, ReasonAccountChanged, StepAccountRevisionChanged},
		"cross account removed":     {func(_ *Source, c *Current) { delete(c.Accounts, "acct-b") }, ReasonAccountChanged, StepAccountRevisionChanged},
		"id_path type": {func(s *Source, _ *Current) {
			d := s.Declaration
			d.Types = append([]e3contract.TypeDeclaration(nil), d.Types...)
			d.Types[0].Create.IDField, d.Types[0].Create.IDPath = "", "id"
			*s = refreeze(s, d)
		}, ReasonOriginalRequestUnavailable, StepCreateIDFieldMissing},
		"no created write": {func(s *Source, _ *Current) { s.Writes[0].Outcome = e3contract.WriteUnknown }, ReasonOriginalRequestUnavailable, StepCreatedObjectMissing},
		"other type write": {func(s *Source, _ *Current) { s.Writes[0].ResourceType = "order" }, ReasonOriginalRequestUnavailable, StepCreatedObjectMissing},
		"two created objects": {func(s *Source, _ *Current) {
			s.Writes = append(s.Writes, e3contract.ConfirmationWrite{ResourceType: "book", Outcome: e3contract.WriteCreated, ObjectID: "e3id-other"})
		}, ReasonOriginalRequestUnavailable, StepCreatedObjectConflict},
		"id with slash":     {func(s *Source, _ *Current) { s.Writes[0].ObjectID = "a/b" }, ReasonOriginalRequestUnavailable, StepCreatedObjectNeedsEscape},
		"id needing escape": {func(s *Source, _ *Current) { s.Writes[0].ObjectID = "my book" }, ReasonOriginalRequestUnavailable, StepCreatedObjectNeedsEscape},
		"read out of scope": {func(_ *Source, c *Current) { c.Allows = func(m, p string) bool { return p == "/me" } }, ReasonScopeChanged, StepScopeNotAllowed},
		"identity out of scope": {func(_ *Source, c *Current) {
			c.Allows = func(m, p string) bool { return strings.HasPrefix(p, "/books/v1/") }
		}, ReasonScopeChanged, StepScopeNotAllowed},
		"no scope check": {func(_ *Source, c *Current) { c.Allows = nil }, ReasonScopeChanged, StepScopeNotAllowed},
	} {
		t.Run(name, func(t *testing.T) {
			src := source(t, bookDeclaration())
			src.Writes = append([]e3contract.ConfirmationWrite(nil), src.Writes...)
			src.Accounts = map[string]string{"acct-a": "rev-a1", "acct-b": "rev-b1"}
			cur := current()
			tc.mutate(&src, &cur)
			if _, reason := Prepare(src, cur); reason != tc.want {
				t.Fatalf("사유 %q, 기대 %q", reason, tc.want)
			}
			if plan, reason, step := PrepareDetail(src, cur); reason != tc.want || step != tc.step || plan.Path != "" {
				t.Fatalf("상세 사유 %q 단계 %q, 기대 %q %q", reason, step, tc.want, tc.step)
			}
		})
	}
}

// 거절 단계 이름은 겹치지 않고 사유 이름과도 다르다(로그에서 사유와 단계를 헷갈리지 않게). 성공한 계획은 단계가 비어 있다.
func TestPlanStepsDistinct(t *testing.T) {
	seen := map[string]bool{}
	for _, s := range PlanSteps {
		if s == "" || seen[s] || slices.Contains(PlanReasons, s) {
			t.Fatalf("단계 이름 %q", s)
		}
		seen[s] = true
	}
	if _, reason, step := PrepareDetail(source(t, bookDeclaration()), current()); reason != "" || step != "" {
		t.Fatalf("성공한 계획에 사유·단계: %q %q", reason, step)
	}
}

// 소유자 전용이 아닌(공유) 종류는 v1 판정 대상이 아니다.
func TestPrepareSharedTypeNotSupported(t *testing.T) {
	d := bookDeclaration()
	d.Types = append(d.Types, e3contract.TypeDeclaration{Type: "notice", Sharing: e3contract.SharingShared})
	src := source(t, d)
	src.ResourceType = "notice"
	src.Writes[0].ResourceType = "notice"
	if _, reason := Prepare(src, current()); reason != ReasonClassNotSupported {
		t.Fatal(reason)
	}
}

func refreeze(s *Source, d e3contract.Declaration) Source {
	policy, err := e3contract.Freeze(d, s.Policy.Ref)
	if err != nil {
		panic(err)
	}
	out := *s
	out.Declaration, out.Policy = d, policy
	return out
}

func okStep(status int) Step {
	return Step{Sent: true, AuditComplete: true, ResponseComplete: true, Status: status}
}

func goodEvidence() Evidence {
	return Evidence{OwnerLogin: LoginOK, CrossLogin: LoginOK,
		OwnerIdentity: Identity{Step: okStep(200), Matches: true}, CrossIdentity: Identity{Step: okStep(200), Matches: true},
		Owner: Read{Step: okStep(200), Normal: oracle.StateYes, FieldPresent: true, FieldDigest: "d-owner"},
		Cross: Read{Step: okStep(404), Normal: oracle.StateNo}, CrossRecheck: &Identity{Step: okStep(200), Matches: true}}
}

func plan(t *testing.T) Plan {
	t.Helper()
	p, reason := Prepare(source(t, bookDeclaration()), current())
	if reason != "" {
		t.Fatal(reason)
	}
	return p
}

// 고쳐짐: A가 원래 객체를 정상 조회해 표식 칸을 읽었고, B 신원이 확인됐고, B 조회가 거부됐고, 거부 뒤 B 세션 신원도 다시
// 확인됐다(책 BOLA: B로 A 책 200 → 404). 다시 관찰됨: B가 2xx로 A와 같은 표식 칸 값을 받았다.
func TestJudgeFixedAndReproduced(t *testing.T) {
	p := plan(t)
	for _, status := range []int{401, 403, 404} {
		e := goodEvidence()
		e.Cross.Status = status
		if got := Judge(p, e); got.Outcome != Fixed || got.Reason != ReasonCrossReadDenied || got.Version != Version {
			t.Fatalf("B %d: %+v", status, got)
		}
	}
	e := goodEvidence()
	e.Cross = Read{Step: okStep(200), Normal: oracle.StateYes, FieldPresent: true, FieldDigest: "d-owner"}
	e.CrossRecheck = nil
	if got := Judge(p, e); got.Outcome != Reproduced || got.Reason != ReasonCrossReadExposed {
		t.Fatalf("B 노출: %+v", got)
	}
}

// 확인 못 함: 실패를 정상으로 올리지 않는다. 404 하나만으로 고쳐짐이 아니다.
func TestJudgeInconclusive(t *testing.T) {
	p := plan(t)
	for name, tc := range map[string]struct {
		mutate func(*Evidence)
		want   string
	}{
		"budget":                   {func(e *Evidence) { e.BudgetExhausted = true }, ReasonBudgetExhausted},
		"owner method unverified":  {func(e *Evidence) { e.OwnerLogin = LoginMethodUnverified }, ReasonLoginMethodUnverified},
		"cross login failed":       {func(e *Evidence) { e.CrossLogin = LoginFailed }, ReasonAccountLoginFailed},
		"cross login missing":      {func(e *Evidence) { e.CrossLogin = "" }, ReasonAccountLoginFailed},
		"owner identity mismatch":  {func(e *Evidence) { e.OwnerIdentity.Matches = false }, ReasonAccountIdentityUnverified},
		"cross identity 401":       {func(e *Evidence) { e.CrossIdentity.Status = 401 }, ReasonAccountIdentityUnverified},
		"identity not sent":        {func(e *Evidence) { e.CrossIdentity.Sent = false }, ReasonRequestNotSent},
		"owner read unknown":       {func(e *Evidence) { e.Owner.Unknown = true }, ReasonResultUnknown},
		"owner read audit missing": {func(e *Evidence) { e.Owner.AuditComplete = false }, ReasonAuditIncomplete},
		"owner read truncated":     {func(e *Evidence) { e.Owner.Truncated = true }, ReasonResponseTruncated},
		"owner read 5xx":           {func(e *Evidence) { e.Owner.Status = 502 }, ReasonTargetError},
		"owner read no response":   {func(e *Evidence) { e.Owner.ResponseComplete = false }, ReasonTargetError},
		"object deleted":           {func(e *Evidence) { e.Owner.Status = 404 }, ReasonObjectMissing},
		"object gone":              {func(e *Evidence) { e.Owner.Status = 410 }, ReasonObjectMissing},
		"owner read forbidden":     {func(e *Evidence) { e.Owner.Status = 403 }, ReasonOwnerReadFailed},
		"owner read redirect":      {func(e *Evidence) { e.Owner.Status = 302 }, ReasonOwnerReadFailed},
		"owner lacks marker field": {func(e *Evidence) { e.Owner.FieldPresent = false }, ReasonProtectedDataUncomparable},
		"owner body status failed": {func(e *Evidence) { e.Owner.Normal = oracle.StateNo }, ReasonOwnerReadFailed},
		"owner not json":           {func(e *Evidence) { e.Owner.Normal = oracle.StateUnknown }, ReasonProtectedDataUncomparable},
		"cross 200 body status fail": {func(e *Evidence) {
			e.Cross = Read{Step: okStep(200), Normal: oracle.StateNo, FieldPresent: true, FieldDigest: "d-owner"}
		}, ReasonCrossResponseAmbiguous},
		"cross 200 not json":         {func(e *Evidence) { e.Cross = Read{Step: okStep(200), Normal: oracle.StateUnknown} }, ReasonCrossResponseAmbiguous},
		"cross read not sent":        {func(e *Evidence) { e.Cross.Sent = false }, ReasonRequestNotSent},
		"cross read unknown":         {func(e *Evidence) { e.Cross.Unknown = true }, ReasonResultUnknown},
		"cross denied no recheck":    {func(e *Evidence) { e.CrossRecheck = nil }, ReasonAccountIdentityUnverified},
		"cross denied session ended": {func(e *Evidence) { e.CrossRecheck.Status = 401 }, ReasonAccountIdentityUnverified},
		"cross recheck not sent":     {func(e *Evidence) { e.CrossRecheck.Sent = false }, ReasonRequestNotSent},
		"cross 200 other content": {func(e *Evidence) {
			e.Cross = Read{Step: okStep(200), Normal: oracle.StateYes, FieldPresent: true, FieldDigest: "d-other"}
		}, ReasonCrossResponseAmbiguous},
		"cross 200 no field":        {func(e *Evidence) { e.Cross = Read{Step: okStep(200), Normal: oracle.StateYes} }, ReasonCrossResponseAmbiguous},
		"cross login page redirect": {func(e *Evidence) { e.Cross.Status = 302 }, ReasonCrossResponseAmbiguous},
		"cross 400":                 {func(e *Evidence) { e.Cross.Status = 400 }, ReasonCrossResponseAmbiguous},
	} {
		t.Run(name, func(t *testing.T) {
			e := goodEvidence()
			recheck := *e.CrossRecheck
			e.CrossRecheck = &recheck
			tc.mutate(&e)
			got := Judge(p, e)
			if got.Outcome != Inconclusive || got.Reason != tc.want || got.Version != Version {
				t.Fatalf("결과 %+v, 기대 %s", got, tc.want)
			}
			if !slices.Contains(InconclusiveReasons, got.Reason) {
				t.Fatalf("사유 %s가 목록에 없음", got.Reason)
			}
		})
	}
	if got := Judge(Plan{}, goodEvidence()); got.Outcome != Inconclusive || got.Reason != ReasonOriginalRequestUnavailable {
		t.Fatalf("빈 계획: %+v", got)
	}
}
