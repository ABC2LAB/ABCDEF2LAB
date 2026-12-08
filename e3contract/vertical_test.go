package e3contract_test

import (
	"bytes"
	"context"
	"slices"
	"testing"
	"time"

	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/e3contract/e3fake"
	"github.com/Autumn-27/artex/oracle"
)

// 사용자 선택형 BFLA 후속 검토(D1) 수직 비교의 계약 시험이다. 가짜 E²로 관리자·일반 사용자·세션 없음 응답을 바꿔 가며,
// 판정이 순수 판정기 결정표를 따르고 읽기 전용 진술·역할 진술이 없으면 요청을 하나도 보내지 않는지 본다.

const (
	verticalAdmin  = "admin-a"
	verticalMember = "tester-a"
	verticalRef    = "candidate-42"
)

type verticalFixture struct {
	fake  *e3fake.Transport
	decls e3fake.Declarations
	in    e3contract.VerticalInput
}

func newVerticalFixture(t *testing.T) *verticalFixture {
	t.Helper()
	decl := declaration()
	src, err := e3contract.Freeze(decl, frozenRef)
	if err != nil {
		t.Fatalf("Freeze: %v", err)
	}
	fake := e3fake.New()
	fake.Behaviors[key(e3contract.PurposeIdentity, e3contract.RolePrivileged, "")] = e3fake.Behavior{SubjectID: "user-admin"}
	fake.Behaviors[key(e3contract.PurposeIdentity, e3contract.RoleUnprivileged, "")] = e3fake.Behavior{SubjectID: "user-a"}
	fake.Behaviors[key(e3contract.PurposeFunctionRead, e3contract.RolePrivileged, "")] = e3fake.Behavior{Data: "all-users"}
	fake.Behaviors[key(e3contract.PurposeFunctionRead, e3contract.RoleUnprivileged, "")] = e3fake.Behavior{Data: "all-users"}
	fake.Behaviors[key(e3contract.PurposeFunctionRead, e3contract.RoleAnonymous, "")] = e3fake.Behavior{Status: 401, Normal: oracle.StateNo}
	return &verticalFixture{
		fake:  fake,
		decls: e3fake.Declarations{Stored: map[string]e3contract.Declaration{frozenRef: decl}},
		in: e3contract.VerticalInput{
			Binding: e3contract.RunBinding{JobRef: "job-1", RunRef: "run-1", TaskRef: "task-1", E2PolicyRef: "e2-policy-1",
				GenerationRef: "gen-1", InstanceRef: "inst-1", Policy: src},
			TargetRef:    "target-1",
			Privileged:   e3contract.Account{Label: verticalAdmin, Authenticated: true, Role: e3contract.AccountRoleAdmin},
			Unprivileged: e3contract.Account{Label: verticalMember, Authenticated: true, Role: e3contract.AccountRoleMember},
			Function:     e3contract.FunctionSpec{Ref: verticalRef, Path: "/api/admin/users", DataPath: "."},
			Policy: e3contract.VerticalPolicy{MemberAccess: oracle.AccessDeny, Exception: oracle.ResolvedNone, ReadOnly: true,
				Registered: true},
			PolicyValidFrom: t0.Add(-time.Hour), PolicyValidUntil: t0.Add(24 * time.Hour),
			Candidate:      e3contract.Candidate{Ref: verticalRef, Method: "GET", PathPattern: "/api/admin/users"},
			RequestTimeout: 10 * time.Second,
		},
	}
}

func (f *verticalFixture) run(t *testing.T) e3contract.RunResult {
	t.Helper()
	return e3contract.RunVertical(context.Background(), e3contract.VerticalDeps{Transport: f.fake, Journal: f.fake,
		Declarations: f.decls, Random: bytes.NewReader(seed()), Now: func() time.Time { return t0 }}, f.in)
}

func verticalCalls(calls []e3fake.Call) []string {
	var out []string
	for _, c := range calls {
		out = append(out, string(c.Key.Purpose)+"/"+string(c.Key.Role))
	}
	return out
}

func onlyVerdict(t *testing.T, res e3contract.RunResult) e3contract.Verdict {
	t.Helper()
	if res.Status != e3contract.StatusCompleted || len(res.Verdicts) != 1 {
		t.Fatalf("수직 비교 결과: %+v", res)
	}
	v := res.Verdicts[0]
	if v.ResourceType != e3contract.FunctionResourceType || !slices.Equal(v.CandidateRefs, []string{verticalRef}) {
		t.Fatalf("판정 행 종류·후보: %+v", v)
	}
	return v
}

func hasOracleReason(v e3contract.Verdict, r oracle.JudgeReason) bool {
	return slices.Contains(v.OracleReasons, r)
}

// 양성 대조: 정책 금지·읽기 전용·역할 진술·신원 확인·관리자 데이터 노출·세션 없음 거부가 모두 있으면 확정이다.
func TestRunVerticalConfirmsAdminDataExposure(t *testing.T) {
	f := newVerticalFixture(t)
	res := f.run(t)
	v := onlyVerdict(t, res)
	if v.Value != oracle.Confirmed || !v.TargetObserved || len(v.ProductReasons) != 0 || len(v.Evidence) != 6 {
		t.Fatalf("확정이어야 함: %+v", v)
	}
	if len(res.Candidates) != 1 || res.Candidates[0].Level != oracle.Confirmed || res.Candidates[0].CandidateRef != verticalRef {
		t.Fatalf("후보 연결: %+v", res.Candidates)
	}
	want := []string{"e3_identity/privileged", "e3_identity/unprivileged", "e3_function_read/privileged",
		"e3_function_read/unprivileged", "e3_function_read/anonymous", "e3_identity/unprivileged"}
	if got := verticalCalls(f.fake.Calls()); !slices.Equal(got, want) {
		t.Fatalf("요청 순서 %v, 원함 %v", got, want)
	}
	for _, c := range f.fake.Calls() {
		if c.Key.Purpose == e3contract.PurposeFunctionRead && (c.Path != "/api/admin/users" || c.FunctionRef != verticalRef) {
			t.Fatalf("기능 조회 경로·참조: %+v", c)
		}
		if c.Key.Role == e3contract.RoleAnonymous && c.Account != "" {
			t.Fatalf("세션 없음 문맥에 계정이 붙음: %+v", c)
		}
	}
	// 수직 비교는 생성·객체 조회를 보내지 않는다(D1: 읽기 전용 비교만).
	if countCalls(f.fake.Calls(), func(k e3fake.Key) bool {
		return k.Purpose == e3contract.PurposeCreate || k.Purpose == e3contract.PurposeRead
	}) != 0 || len(res.Writes) != 0 {
		t.Fatalf("수직 비교가 쓰기·객체 조회를 보냄: %+v", res)
	}
}

func TestRunVerticalDecisionTable(t *testing.T) {
	cases := []struct {
		name     string
		mutate   func(*verticalFixture)
		value    oracle.VerdictValue
		oracle   oracle.JudgeReason
		product  e3contract.ProductReason
		calls    int
		noAnonym bool
		// observed는 일반 회원 기능 조회(B 비교)의 완결 응답이 관찰됐는지다. 관리자 조회에서 멈춘 판단 불가는 거짓이다(#1103 리뷰).
		observed bool
	}{
		{name: "member_denied", mutate: func(f *verticalFixture) {
			f.fake.Behaviors[key(e3contract.PurposeFunctionRead, e3contract.RoleUnprivileged, "")] = e3fake.Behavior{Status: 403, Normal: oracle.StateNo}
		}, value: oracle.Undecidable, oracle: oracle.ReasonFunctionAccessDenied, calls: 5, observed: true, noAnonym: true},
		{name: "public_function", mutate: func(f *verticalFixture) {
			f.fake.Behaviors[key(e3contract.PurposeFunctionRead, e3contract.RoleAnonymous, "")] = e3fake.Behavior{Data: "all-users"}
		}, value: oracle.Undecidable, oracle: oracle.ReasonFunctionPublicResponse, calls: 6, observed: true},
		{name: "data_differs", mutate: func(f *verticalFixture) {
			f.fake.Behaviors[key(e3contract.PurposeFunctionRead, e3contract.RoleUnprivileged, "")] = e3fake.Behavior{Data: "own-profile"}
		}, value: oracle.Undecidable, oracle: oracle.ReasonFunctionDataNoMatch, calls: 5, observed: true, noAnonym: true},
		{name: "member_error", mutate: func(f *verticalFixture) {
			f.fake.Behaviors[key(e3contract.PurposeFunctionRead, e3contract.RoleUnprivileged, "")] = e3fake.Behavior{Status: 500, Normal: oracle.StateNo}
		}, value: oracle.Undecidable, oracle: oracle.ReasonFunctionErrorResponse, calls: 5, observed: true, noAnonym: true},
		{name: "policy_allows_member", mutate: func(f *verticalFixture) {
			f.in.Policy.MemberAccess = oracle.AccessAllow
		}, value: oracle.Allowed, oracle: oracle.ReasonFunctionMemberAllowed, calls: 6, observed: true},
		{name: "policy_unknown", mutate: func(f *verticalFixture) {
			f.in.Policy.MemberAccess, f.in.Policy.Exception = oracle.AccessUnknown, oracle.ResolutionUnknown
		}, value: oracle.Suspected, oracle: oracle.ReasonFunctionExceptionUnknown, calls: 6, observed: true},
		{name: "session_mixed", mutate: func(f *verticalFixture) {
			f.fake.Later = map[e3fake.Key]e3fake.Behavior{
				key(e3contract.PurposeIdentity, e3contract.RoleUnprivileged, ""): {SubjectID: "user-admin"}}
		}, value: oracle.Undecidable, oracle: oracle.ReasonSessionMixed, calls: 6, observed: true},
		{name: "denial_session_expired", mutate: func(f *verticalFixture) {
			f.fake.Behaviors[key(e3contract.PurposeFunctionRead, e3contract.RoleUnprivileged, "")] = e3fake.Behavior{Status: 401, Normal: oracle.StateNo}
			f.fake.Later = map[e3fake.Key]e3fake.Behavior{
				key(e3contract.PurposeIdentity, e3contract.RoleUnprivileged, ""): {Status: 401, Normal: oracle.StateNo}}
		}, value: oracle.Undecidable, product: e3contract.ReasonSessionExpired, calls: 5, noAnonym: true},
		// 거부 뒤 재확인을 못 하면(세션 만료·그 밖) 대상을 다시 본 것이 아니다. 일반 회원이 열린 뒤의 재확인 실패는 대상 동작을
		// 본 것이라 다시 본 것이다(#1103 리뷰 2026-12-05).
		{name: "denial_recheck_unverified", mutate: func(f *verticalFixture) {
			f.fake.Behaviors[key(e3contract.PurposeFunctionRead, e3contract.RoleUnprivileged, "")] = e3fake.Behavior{Status: 403, Normal: oracle.StateNo}
			f.fake.Later = map[e3fake.Key]e3fake.Behavior{
				key(e3contract.PurposeIdentity, e3contract.RoleUnprivileged, ""): {Status: 500, Normal: oracle.StateNo}}
		}, value: oracle.Undecidable, product: e3contract.ReasonUnprivilegedDenialUnverified, calls: 5, noAnonym: true},
		{name: "opened_recheck_expired", mutate: func(f *verticalFixture) {
			f.fake.Later = map[e3fake.Key]e3fake.Behavior{
				key(e3contract.PurposeIdentity, e3contract.RoleUnprivileged, ""): {Status: 401, Normal: oracle.StateNo}}
		}, value: oracle.Undecidable, product: e3contract.ReasonSessionExpired, calls: 6, observed: true},
		{name: "subjects_identical", mutate: func(f *verticalFixture) {
			f.fake.Behaviors[key(e3contract.PurposeIdentity, e3contract.RoleUnprivileged, "")] = e3fake.Behavior{SubjectID: "user-admin"}
		}, value: oracle.Undecidable, product: e3contract.ReasonSubjectsIdentical, calls: 2, noAnonym: true},
		{name: "admin_without_data", mutate: func(f *verticalFixture) {
			f.fake.Behaviors[key(e3contract.PurposeFunctionRead, e3contract.RolePrivileged, "")] = e3fake.Behavior{}
		}, value: oracle.Undecidable, oracle: oracle.ReasonFunctionAdminNotNormal, calls: 3, noAnonym: true},
		{name: "admin_result_unknown", mutate: func(f *verticalFixture) {
			f.fake.Behaviors[key(e3contract.PurposeFunctionRead, e3contract.RolePrivileged, "")] = e3fake.Behavior{Incomplete: true}
		}, value: oracle.Undecidable, product: e3contract.ReasonAdminFunctionUnusable, calls: 3, noAnonym: true},
		{name: "member_not_sent", mutate: func(f *verticalFixture) {
			f.fake.Behaviors[key(e3contract.PurposeFunctionRead, e3contract.RoleUnprivileged, "")] = e3fake.Behavior{NotSent: e3contract.NotSentPolicyDenied}
		}, value: oracle.Undecidable, product: e3contract.ReasonRequestDenied, calls: 4, noAnonym: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newVerticalFixture(t)
			tc.mutate(f)
			res := f.run(t)
			v := onlyVerdict(t, res)
			if v.Value != tc.value {
				t.Fatalf("판정 %s, 원함 %s: %+v", v.Value, tc.value, v)
			}
			if tc.oracle != "" && !hasOracleReason(v, tc.oracle) {
				t.Fatalf("오라클 사유 %s 없음: %+v", tc.oracle, v.OracleReasons)
			}
			if tc.product != "" && !hasReason(v, tc.product) {
				t.Fatalf("제품 사유 %s 없음: %+v", tc.product, v.ProductReasons)
			}
			if got := len(f.fake.Calls()); got != tc.calls {
				t.Fatalf("요청 %d건, 원함 %d: %v", got, tc.calls, verticalCalls(f.fake.Calls()))
			}
			if v.TargetObserved != tc.observed {
				t.Fatalf("TargetObserved=%v, 원함 %v: %v", v.TargetObserved, tc.observed, verticalCalls(f.fake.Calls()))
			}
			if tc.noAnonym && countCalls(f.fake.Calls(), func(k e3fake.Key) bool { return k.Role == e3contract.RoleAnonymous }) != 0 {
				t.Fatalf("판정을 바꾸지 않는 세션 없음 대조를 보냄: %v", verticalCalls(f.fake.Calls()))
			}
			if tc.value != oracle.Confirmed && res.Candidates[0].Level == oracle.Confirmed {
				t.Fatalf("확정 아닌 판정의 후보가 확정: %+v", res.Candidates)
			}
		})
	}
}

// 기능 수준 비교의 TargetSent도 근거 관찰로만 정한다. 관리자 문맥 조회를 보냈지만 쓸 수 없어 비교하지 않았으면 대상을 다시 본 것은
// 아니지만 보낸 것은 참이다(#1169 민준 리뷰).
func TestRunVerticalTargetSentFromEvidence(t *testing.T) {
	idAdmin, idMember := key(e3contract.PurposeIdentity, e3contract.RolePrivileged, ""), key(e3contract.PurposeIdentity, e3contract.RoleUnprivileged, "")
	admin := key(e3contract.PurposeFunctionRead, e3contract.RolePrivileged, "")
	denied := e3fake.Behavior{NotSent: e3contract.NotSentPolicyDenied}
	for _, c := range []struct {
		name           string
		edit           map[e3fake.Key]e3fake.Behavior
		observed, sent bool
	}{
		{"member_observed", nil, true, true},
		{"admin_unusable", map[e3fake.Key]e3fake.Behavior{admin: {Incomplete: true}}, false, true},
		{"nothing_sent", map[e3fake.Key]e3fake.Behavior{idAdmin: denied, idMember: denied}, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newVerticalFixture(t)
			for k, be := range c.edit {
				f.fake.Behaviors[k] = be
			}
			v := onlyVerdict(t, f.run(t))
			if v.TargetObserved != c.observed || v.TargetSent != c.sent {
				t.Fatalf("TargetObserved=%v TargetSent=%v, 원함 %v %v: %v", v.TargetObserved, v.TargetSent, c.observed, c.sent,
					verticalCalls(f.fake.Calls()))
			}
		})
	}
}

// 읽기 전용 진술·기능 정책·역할 진술이 없으면 D1 범위가 아니다: 요청을 하나도 보내지 않고 끈다.
func TestRunVerticalDisabledSendsNothing(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*verticalFixture)
		reason e3contract.DisabledReason
	}{
		{"not_read_only", func(f *verticalFixture) { f.in.Policy.ReadOnly = false }, e3contract.DisabledFunctionPolicy},
		{"policy_missing", func(f *verticalFixture) { f.in.Policy.Registered = false }, e3contract.DisabledFunctionPolicy},
		{"admin_not_stated", func(f *verticalFixture) { f.in.Privileged.Role = e3contract.AccountRoleMember }, e3contract.DisabledPrivilegeUnconfirmed},
		{"member_reconfirm", func(f *verticalFixture) { f.in.Unprivileged.Role = e3contract.AccountRoleReconfirm }, e3contract.DisabledPrivilegeUnconfirmed},
		{"same_account", func(f *verticalFixture) { f.in.Unprivileged.Label = verticalAdmin }, e3contract.DisabledAccountsUnverified},
		{"unauthenticated", func(f *verticalFixture) { f.in.Unprivileged.Authenticated = false }, e3contract.DisabledAccountsUnverified},
		{"variable_path", func(f *verticalFixture) { f.in.Function.Path = "/api/admin/users/{id}" }, e3contract.DisabledFunctionInvalid},
		{"encoded_path", func(f *verticalFixture) {
			f.in.Function.Path = "/api/admin/%75sers"
			f.in.Candidate.PathPattern = f.in.Function.Path
		}, e3contract.DisabledFunctionInvalid},
		{"root_path", func(f *verticalFixture) { f.in.Function.Path = "/"; f.in.Candidate.PathPattern = "/" }, e3contract.DisabledFunctionInvalid},
		{"data_path_double_dot", func(f *verticalFixture) { f.in.Function.DataPath = "users..email" }, e3contract.DisabledFunctionInvalid},
		{"data_path_trailing_dot", func(f *verticalFixture) { f.in.Function.DataPath = "users." }, e3contract.DisabledFunctionInvalid},
		{"query_noncanonical", func(f *verticalFixture) { f.in.Function.Query = "view=full&scope=all" }, e3contract.DisabledFunctionInvalid},
		{"candidate_mismatch", func(f *verticalFixture) { f.in.Candidate.Ref = "candidate-7" }, e3contract.DisabledFunctionInvalid},
		{"candidate_path_mismatch", func(f *verticalFixture) { f.in.Candidate.PathPattern = "/api/admin/orders" }, e3contract.DisabledFunctionInvalid},
		{"candidate_method_mismatch", func(f *verticalFixture) { f.in.Candidate.Method = "POST" }, e3contract.DisabledFunctionInvalid},
		{"no_timeout", func(f *verticalFixture) { f.in.RequestTimeout = 0 }, e3contract.DisabledShareUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newVerticalFixture(t)
			tc.mutate(f)
			res := f.run(t)
			if res.Status != e3contract.StatusDisabled || res.Reason != string(tc.reason) || res.Requests != 0 ||
				len(f.fake.Calls()) != 0 || len(res.Verdicts) != 0 {
				t.Fatalf("요청 없이 %s로 꺼져야 함: %+v 요청 %v", tc.reason, res, verticalCalls(f.fake.Calls()))
			}
			noConfirmed(t, res)
		})
	}
}

// 저널에 봉인된 값과 돌려받은 관찰이 다르면 진위 실패다(판정 행 없음).
func TestRunVerticalJournalMismatchIsIntegrityFailure(t *testing.T) {
	f := newVerticalFixture(t)
	f.fake.Tamper = func(c e3fake.Call, o *e3contract.Observation) {
		if c.Key.Purpose == e3contract.PurposeFunctionRead && c.Key.Role == e3contract.RoleUnprivileged {
			o.StatusCode = 299
		}
	}
	res := f.run(t)
	if res.Status != e3contract.StatusIntegrityFailed || res.Reason != string(e3contract.IntegrityJournalEventMismatch) || len(res.Verdicts) != 0 {
		t.Fatalf("진위 실패여야 함: %+v", res)
	}
	noConfirmed(t, res)
}

// 기능 조회 관찰이 다른 기능 참조를 돌려주면 관찰 불일치다.
func TestRunVerticalFunctionRefMismatch(t *testing.T) {
	f := newVerticalFixture(t)
	f.fake.TamperBoth = func(c e3fake.Call, o *e3contract.Observation) {
		if c.Key.Purpose == e3contract.PurposeFunctionRead {
			o.FunctionRef = "candidate-other"
		}
	}
	res := f.run(t)
	if res.Status != e3contract.StatusIntegrityFailed || res.Reason != string(e3contract.IntegrityObservationMismatch) {
		t.Fatalf("관찰 불일치여야 함: %+v", res)
	}
}

func TestFunctionObservationShape(t *testing.T) {
	base := e3contract.Observation{Binding: e3contract.RunBinding{JobRef: "job-1", RunRef: "run-1", TaskRef: "task-1",
		E2PolicyRef: "e2-policy-1", GenerationRef: "gen-1", InstanceRef: "inst-1",
		Policy: e3contract.PolicySource{Kind: e3contract.PolicyProductDeclaration, Ref: frozenRef, DigestSHA256: string(bytes.Repeat([]byte("a"), 64)),
			TargetApprovalRevision: "approval-3"}},
		Purpose: e3contract.PurposeFunctionRead, Role: e3contract.RoleAnonymous, FunctionRef: verticalRef,
		Ref: e3contract.CallRef{CallRef: "call-1", AttemptID: "attempt-1", Sequence: 1}, Sent: true, ResponseComplete: true,
		StatusCode: 401, Normal: oracle.StateNo, RequestMarkerFree: true, BodyDigestSHA256: string(bytes.Repeat([]byte("b"), 64)),
		BodyComplete: true, At: t0}
	if err := base.Validate(); err != nil {
		t.Fatalf("세션 없음 기능 조회 관찰이 거부됨: %v", err)
	}
	bad := []func(*e3contract.Observation){
		func(o *e3contract.Observation) { o.AccountLabel = "tester-a" },
		func(o *e3contract.Observation) { o.Role = e3contract.RoleCross },
		func(o *e3contract.Observation) { o.FunctionRef = "" },
		func(o *e3contract.Observation) { o.DataPresent = true },
		func(o *e3contract.Observation) { o.DataDigest = string(bytes.Repeat([]byte("c"), 64)) },
		func(o *e3contract.Observation) {
			o.DataDigest, o.DataPresent, o.BodyComplete = string(bytes.Repeat([]byte("c"), 64)), true, false
		},
		func(o *e3contract.Observation) {
			o.Purpose, o.Role, o.AccountLabel = e3contract.PurposeIdentity, e3contract.RoleOwner, "tester-a"
		},
		func(o *e3contract.Observation) { o.Role, o.AccountLabel = e3contract.RolePrivileged, "" },
	}
	for i, mutate := range bad {
		o := base
		mutate(&o)
		if o.Validate() == nil {
			t.Fatalf("계약 밖 관찰 %d가 통과함: %+v", i, o)
		}
	}
	// 수평 목적에 수직 역할을 쓰지 않는다(신원 확인은 예외).
	o := base
	o.Purpose, o.Role, o.AccountLabel, o.FunctionRef = e3contract.PurposeIdentity, e3contract.RolePrivileged, verticalAdmin, ""
	o.StatusCode, o.Normal = 200, oracle.StateYes
	if err := o.Validate(); err != nil {
		t.Fatalf("관리자 신원 확인 관찰이 거부됨: %v", err)
	}
}
