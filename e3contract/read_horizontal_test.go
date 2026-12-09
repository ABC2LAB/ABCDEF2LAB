package e3contract_test

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/e3contract/e3fake"
	"github.com/Autumn-27/artex/oracle"
)

// 읽기 기반 수평 확정(R1) 계약 시험이다. 가짜 E²로 A·B·세션 없음 응답을 바꿔 가며, 표식·생성 요청 없이 기존 객체를 읽기만 하고,
// 소유 근거(대상이 적은 소유자 = A)·데이터 근거(B가 A의 소유자 전용 값을 받음)·공개·반사·세션 섞임 반례가 거짓 확정을 내지
// 않는지 본다.

const readRef = "candidate-77"

// readDeclaration은 기본 시험 선언에 생성 요청 없는 읽기 전용 종류(order)를 더한 것이다.
func readDeclaration() e3contract.Declaration {
	d := declaration()
	d.Types = append(d.Types, e3contract.TypeDeclaration{Type: "order", Sharing: e3contract.SharingOwnerOnly,
		OwnerOnlyFields: []string{"address", "phone"},
		Read:            e3contract.ReadSpec{PathTemplate: "/api/orders/{id}", DataPath: ".", OwnerPath: "UserId"}})
	// 선언 종류는 이름순이어야 한다.
	slices.SortFunc(d.Types, func(a, b e3contract.TypeDeclaration) int { return strings.Compare(a.Type, b.Type) })
	return d
}

// readOrderType은 readDeclaration의 읽기 전용 종류다.
func readOrderType(d e3contract.Declaration) *e3contract.TypeDeclaration {
	for i := range d.Types {
		if d.Types[i].Type == "order" {
			return &d.Types[i]
		}
	}
	return nil
}

type readFixture struct {
	fake  *e3fake.Transport
	decls e3fake.Declarations
	in    e3contract.ReadInput
}

func newReadFixture(t *testing.T) *readFixture {
	t.Helper()
	decl := readDeclaration()
	src, err := e3contract.Freeze(decl, frozenRef)
	if err != nil {
		t.Fatalf("Freeze: %v", err)
	}
	fake := e3fake.New()
	fake.Behaviors[key(e3contract.PurposeIdentity, e3contract.RoleOwner, "")] = e3fake.Behavior{SubjectID: "user-a"}
	fake.Behaviors[key(e3contract.PurposeIdentity, e3contract.RoleCross, "")] = e3fake.Behavior{SubjectID: "user-b"}
	fake.Behaviors[key(e3contract.PurposeObjectRead, e3contract.RoleOwner, "order")] = e3fake.Behavior{Data: "addr-a", OwnerID: "user-a"}
	fake.Behaviors[key(e3contract.PurposeObjectRead, e3contract.RoleCross, "order")] = e3fake.Behavior{Data: "addr-a", OwnerID: "user-a"}
	fake.Behaviors[key(e3contract.PurposeObjectRead, e3contract.RoleAnonymous, "order")] = e3fake.Behavior{Status: 401, Normal: oracle.StateNo}
	return &readFixture{
		fake:  fake,
		decls: e3fake.Declarations{Stored: map[string]e3contract.Declaration{frozenRef: decl}},
		in: e3contract.ReadInput{
			Binding: e3contract.RunBinding{JobRef: "job-1", RunRef: "run-1", TaskRef: "task-1", E2PolicyRef: "e2-policy-1",
				GenerationRef: "gen-1", InstanceRef: "inst-1", Policy: src},
			TargetRef: "target-1",
			Owner:     e3contract.Account{Label: "tester-a", Authenticated: true, Role: e3contract.AccountRoleMember},
			Cross:     e3contract.Account{Label: "tester-b", Authenticated: true, Role: e3contract.AccountRoleMember},
			Object: e3contract.ObjectSpec{Ref: readRef, ResourceType: "order", Path: "/api/orders/7", RawPath: "/api/orders/7", ObjectID: "7", OwnerPath: "UserId",
				OwnerOnlyFields: []string{"address", "phone"}, DataPath: "."},
			Candidate:       e3contract.Candidate{Ref: readRef, Method: "GET", PathPattern: "/api/orders/{id}"},
			PolicyValidFrom: t0.Add(-time.Hour), PolicyValidUntil: t0.Add(24 * time.Hour),
			RequestTimeout: 10 * time.Second,
		},
	}
}

func (f *readFixture) run(t *testing.T) e3contract.RunResult {
	t.Helper()
	return e3contract.RunReadHorizontal(context.Background(), e3contract.ReadDeps{Transport: f.fake, Journal: f.fake,
		Declarations: f.decls, Random: bytes.NewReader(seed()), Now: func() time.Time { return t0 }}, f.in)
}

func readVerdict(t *testing.T, res e3contract.RunResult) e3contract.Verdict {
	t.Helper()
	if res.Status != e3contract.StatusCompleted || len(res.Verdicts) != 1 {
		t.Fatalf("읽기 비교 결과: %+v", res)
	}
	return res.Verdicts[0]
}

func TestReadHorizontalConfirmsWithoutWrites(t *testing.T) {
	f := newReadFixture(t)
	res := f.run(t)
	v := readVerdict(t, res)
	if v.Value != oracle.Confirmed || !v.TargetObserved || v.ResourceType != "order" || !hasOracleReason(v, oracle.ReasonObjectOwnerDataExposed) ||
		len(res.Candidates) != 1 || res.Candidates[0].Level != oracle.Confirmed || res.Candidates[0].CandidateRef != readRef {
		t.Fatalf("확정 아님: %+v / %+v", v, res.Candidates)
	}
	want := []string{"e3_identity/owner", "e3_identity/cross", "e3_object_read/owner", "e3_object_read/cross", "e3_object_read/anonymous",
		"e3_identity/cross"}
	if got := verticalCalls(f.fake.Calls()); !slices.Equal(got, want) {
		t.Fatalf("요청 순서 %v, 기대 %v", got, want)
	}
	for _, c := range f.fake.Calls() {
		if c.Key.Purpose == e3contract.PurposeCreate || c.Key.Purpose == e3contract.PurposeRead {
			t.Fatalf("읽기 기반 비교가 표식 경로 요청을 보냄: %+v", c)
		}
		if c.Key.Purpose == e3contract.PurposeObjectRead && (c.Path != "/api/orders/7" || c.FunctionRef != readRef) {
			t.Fatalf("객체 조회 경로·참조: %+v", c)
		}
	}
	if len(res.Writes) != 0 {
		t.Fatalf("쓰기 기록: %+v", res.Writes)
	}
}

func TestReadHorizontalCounterexamples(t *testing.T) {
	owner, cross, anon := key(e3contract.PurposeObjectRead, e3contract.RoleOwner, "order"), key(e3contract.PurposeObjectRead, e3contract.RoleCross, "order"),
		key(e3contract.PurposeObjectRead, e3contract.RoleAnonymous, "order")
	cases := map[string]struct {
		edit    func(*readFixture)
		reason  oracle.JudgeReason
		noCross bool
		noAnon  bool
	}{
		// B가 거부되면 접근 거부 관찰이다(취약점 없음 확정 아님). 세션 없음 대조는 보내지 않는다.
		"cross denied": {func(f *readFixture) { f.fake.Behaviors[cross] = e3fake.Behavior{Status: 403, Normal: oracle.StateNo} },
			oracle.ReasonObjectAccessDenied, false, true},
		// 대상이 적은 소유자가 A도 B도 아니다: 비교할 수 있는 계정의 객체가 아니므로 B 조회를 보내지 않는다(소유자 칸이 B면 역할을
		// 바꿔 다시 비교한다 — read_horizontal_swap_test.go).
		"object owned by third account": {func(f *readFixture) { f.fake.Behaviors[owner] = e3fake.Behavior{Data: "addr-c", OwnerID: "user-c"} },
			oracle.ReasonObjectOwnershipUnverified, true, true},
		// 소유자 칸을 읽지 못하면 소유를 추측하지 않는다.
		"owner field missing": {func(f *readFixture) { f.fake.Behaviors[owner] = e3fake.Behavior{Data: "addr-a"} },
			oracle.ReasonObjectOwnershipUnverified, true, true},
		"owner read error": {func(f *readFixture) { f.fake.Behaviors[owner] = e3fake.Behavior{Status: 500, Normal: oracle.StateNo} },
			oracle.ReasonObjectOwnerNotNormal, true, true},
		"public object": {func(f *readFixture) { f.fake.Behaviors[anon] = e3fake.Behavior{Data: "addr-a", OwnerID: "user-a"} },
			oracle.ReasonObjectPublicResponse, false, false},
		"id reflected": {func(f *readFixture) {
			f.fake.Behaviors[cross] = e3fake.Behavior{Data: "addr-a", OwnerID: "user-a", Reflected: true}
		}, oracle.ReasonObjectReflection, false, false},
		// B가 같은 경로에서 다른 소유자의 객체를 받았다(같은 객체 아님).
		"cross got other owner": {func(f *readFixture) { f.fake.Behaviors[cross] = e3fake.Behavior{Data: "addr-a", OwnerID: "user-c"} },
			oracle.ReasonObjectOwnershipContradicted, false, true},
		"different owner data": {func(f *readFixture) { f.fake.Behaviors[cross] = e3fake.Behavior{Data: "addr-b", OwnerID: "user-a"} },
			oracle.ReasonObjectDataNoMatch, false, true},
		"status 200 without data": {func(f *readFixture) { f.fake.Behaviors[cross] = e3fake.Behavior{OwnerID: "user-a"} },
			oracle.ReasonObjectDataNoMatch, false, true},
		// B 조회 뒤 B 신원이 A로 바뀌었다: A 세션이 섞였다.
		"session mixed": {func(f *readFixture) {
			f.fake.Later = map[e3fake.Key]e3fake.Behavior{key(e3contract.PurposeIdentity, e3contract.RoleCross, ""): {SubjectID: "user-a"}}
		}, oracle.ReasonReadSessionMixed, false, false},
	}
	for name, tc := range cases {
		f := newReadFixture(t)
		tc.edit(f)
		v := readVerdict(t, f.run(t))
		if v.Value == oracle.Confirmed || !hasOracleReason(v, tc.reason) {
			t.Errorf("%s: %s %v (기대 사유 %s)", name, v.Value, v.OracleReasons, tc.reason)
		}
		calls := verticalCalls(f.fake.Calls())
		if tc.noCross && slices.Contains(calls, "e3_object_read/cross") {
			t.Errorf("%s: 소유 근거 없이 B 조회를 보냄 %v", name, calls)
		}
		// A 조회에서 멈춘 판단 불가는 대상을 다시 본 것이 아니다. B 조회가 관찰됐으면(거부 포함) 다시 본 것이다(#1103 리뷰).
		if v.TargetObserved == tc.noCross {
			t.Errorf("%s: TargetObserved=%v, B 조회 없음=%v", name, v.TargetObserved, tc.noCross)
		}
		if tc.noAnon && slices.Contains(calls, "e3_object_read/anonymous") {
			t.Errorf("%s: 필요 없는 세션 없음 대조를 보냄 %v", name, calls)
		}
	}
}

// B 조회가 거부된 뒤 B 신원 재확인이 실패하면(세션 만료 401 등) 거부가 세션 만료 때문일 수 있어 '접근 거부'로 적지 않는다
// (#1077 재상 리뷰). 판정은 확정이 아니고, 사유는 접근 거부 관찰이 아니다.
func TestReadHorizontalDeniedThenRecheckFailedIsNotAccessDenied(t *testing.T) {
	f := newReadFixture(t)
	f.fake.Behaviors[key(e3contract.PurposeObjectRead, e3contract.RoleCross, "order")] = e3fake.Behavior{Status: 403, Normal: oracle.StateNo}
	f.fake.Later = map[e3fake.Key]e3fake.Behavior{key(e3contract.PurposeIdentity, e3contract.RoleCross, ""): {Status: 401, Normal: oracle.StateNo}}
	v := readVerdict(t, f.run(t))
	if v.Value == oracle.Confirmed || hasOracleReason(v, oracle.ReasonObjectAccessDenied) {
		t.Fatalf("재확인 실패 뒤 접근 거부로 적음: %s %v", v.Value, v.OracleReasons)
	}
	// 재확인이 실패한 거부는 대상을 다시 본 것이 아니다(#1103 리뷰 2026-12-05).
	if v.TargetObserved || !slices.Contains(v.ProductReasons, e3contract.ReasonSessionExpired) {
		t.Fatalf("재확인 실패 거부: TargetObserved=%v 사유 %v", v.TargetObserved, v.ProductReasons)
	}
	calls := verticalCalls(f.fake.Calls())
	if calls[len(calls)-1] != "e3_identity/cross" {
		t.Fatalf("B 신원 재확인을 보내지 않음: %v", calls)
	}
}

// B가 열린 뒤의 재확인 실패는 대상 동작을 본 것이라 대상을 다시 본 것이다(판정은 확정 아님). 거부 뒤 재확인 실패만 거짓이다
// (#1103 리뷰 2026-12-05).
func TestReadHorizontalOpenedThenRecheckFailedStillObserved(t *testing.T) {
	f := newReadFixture(t)
	f.fake.Later = map[e3fake.Key]e3fake.Behavior{key(e3contract.PurposeIdentity, e3contract.RoleCross, ""): {Status: 401, Normal: oracle.StateNo}}
	v := readVerdict(t, f.run(t))
	if v.Value == oracle.Confirmed || !v.TargetObserved || !slices.Contains(v.ProductReasons, e3contract.ReasonSessionExpired) {
		t.Fatalf("열린 뒤 재확인 실패: %s TargetObserved=%v 사유 %v", v.Value, v.TargetObserved, v.ProductReasons)
	}
}

// 판정 행의 TargetSent는 근거 관찰 가운데 E²가 실제로 보낸 것이 있는지다. 읽기 비교가 소유 확인에서 멈춰도 그 전에 보낸 신원 확인·
// 소유 계정 조회가 근거에 있어 참이고, 그래야 그 완료가 미실행(e3_not_run)으로 남지 않는다(#1169 민준 리뷰).
func TestReadHorizontalTargetSentFromEvidence(t *testing.T) {
	idOwner, idCross := key(e3contract.PurposeIdentity, e3contract.RoleOwner, ""), key(e3contract.PurposeIdentity, e3contract.RoleCross, "")
	owner := key(e3contract.PurposeObjectRead, e3contract.RoleOwner, "order")
	denied := e3fake.Behavior{NotSent: e3contract.NotSentPolicyDenied}
	for _, c := range []struct {
		name           string
		edit           map[e3fake.Key]e3fake.Behavior
		observed, sent bool
		reason         oracle.JudgeReason
	}{
		{"cross_observed", nil, true, true, oracle.ReasonObjectOwnerDataExposed},
		// 소유 계정 조회는 보냈지만 대상이 적은 소유자가 어느 계정도 아니다: 교차 조회 없이 멈춘다.
		{"stopped_at_ownership", map[e3fake.Key]e3fake.Behavior{owner: {Data: "addr-c", OwnerID: "user-c"}}, false, true,
			oracle.ReasonObjectOwnershipUnverified},
		{"nothing_sent", map[e3fake.Key]e3fake.Behavior{idOwner: denied, idCross: denied}, false, false, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newReadFixture(t)
			for k, be := range c.edit {
				f.fake.Behaviors[k] = be
			}
			v := readVerdict(t, f.run(t))
			if v.TargetObserved != c.observed || v.TargetSent != c.sent {
				t.Fatalf("TargetObserved=%v TargetSent=%v, 원함 %v %v: %+v", v.TargetObserved, v.TargetSent, c.observed, c.sent, v)
			}
			if c.reason != "" && !hasOracleReason(v, c.reason) {
				t.Fatalf("오라클 사유 %s 없음: %v", c.reason, v.OracleReasons)
			}
		})
	}
}

// 역할 진술·객체 모양·선언 결속이 어긋나면 요청을 하나도 보내지 않는다.
func TestReadHorizontalDisabledWithoutRequests(t *testing.T) {
	cases := map[string]struct {
		edit   func(*readFixture)
		reason e3contract.DisabledReason
	}{
		"cross is admin":         {func(f *readFixture) { f.in.Cross.Role = e3contract.AccountRoleAdmin }, e3contract.DisabledPrivilegeUnconfirmed},
		"owner role reconfirm":   {func(f *readFixture) { f.in.Owner.Role = e3contract.AccountRoleReconfirm }, e3contract.DisabledPrivilegeUnconfirmed},
		"same account":           {func(f *readFixture) { f.in.Cross.Label = f.in.Owner.Label }, e3contract.DisabledAccountsUnverified},
		"candidate ref mismatch": {func(f *readFixture) { f.in.Candidate.Ref = "candidate-1" }, e3contract.DisabledObjectInvalid},
		"path not from template": {func(f *readFixture) { f.in.Object.Path = "/api/orders/8" }, e3contract.DisabledObjectInvalid},
		"owner path differs":     {func(f *readFixture) { f.in.Object.OwnerPath = "owner" }, e3contract.DisabledObjectInvalid},
		"owner only differs":     {func(f *readFixture) { f.in.Object.OwnerOnlyFields = []string{"address"} }, e3contract.DisabledObjectInvalid},
		"marker type":            {func(f *readFixture) { f.in.Object.ResourceType = "note" }, e3contract.DisabledObjectInvalid},
		"data path differs":      {func(f *readFixture) { f.in.Object.DataPath = "data" }, e3contract.DisabledObjectInvalid},
		"non-canonical id": {func(f *readFixture) {
			f.in.Object.ObjectID, f.in.Object.Path, f.in.Object.RawPath = "a", "/api/orders/a", "/api/orders/%61"
		}, e3contract.DisabledObjectInvalid},
	}
	for name, tc := range cases {
		f := newReadFixture(t)
		tc.edit(f)
		res := f.run(t)
		if res.Status != e3contract.StatusDisabled || res.Reason != string(tc.reason) || len(f.fake.Calls()) != 0 {
			t.Errorf("%s: %s %s, 요청 %d", name, res.Status, res.Reason, len(f.fake.Calls()))
		}
	}
	// 결과 불명은 다시 보내지 않고 판정에 쓰지 않는다.
	f := newReadFixture(t)
	f.fake.Behaviors[key(e3contract.PurposeObjectRead, e3contract.RoleOwner, "order")] = e3fake.Behavior{Err: errors.New("lost")}
	res := f.run(t)
	if len(res.Verdicts) == 1 && res.Verdicts[0].Value == oracle.Confirmed {
		t.Fatalf("결과 불명으로 확정: %+v", res)
	}
	if n := slices.Index(verticalCalls(f.fake.Calls()), "e3_object_read/cross"); n >= 0 {
		t.Fatalf("A 조회 결과 불명 뒤 B 조회를 보냄: %v", verticalCalls(f.fake.Calls()))
	}
}

func TestReadHorizontalBindsFrozenAccountRoles(t *testing.T) {
	for name, edit := range map[string]func(*e3contract.Declaration){
		"roles missing": func(d *e3contract.Declaration) {
			d.OwnerAccountLabel, d.CrossAccountLabel, d.AccountsSamePrivilege = "", "", false
		},
		"labels swapped": func(d *e3contract.Declaration) {
			d.OwnerAccountLabel, d.CrossAccountLabel = d.CrossAccountLabel, d.OwnerAccountLabel
		},
		"same privilege unconfirmed": func(d *e3contract.Declaration) { d.AccountsSamePrivilege = false },
	} {
		f := newReadFixture(t)
		decl := f.decls.Stored[frozenRef]
		edit(&decl)
		source, err := e3contract.Freeze(decl, frozenRef)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		f.decls.Stored[frozenRef] = decl
		f.in.Binding.Policy = source
		res := f.run(t)
		if res.Status != e3contract.StatusDisabled || len(f.fake.Calls()) != 0 {
			t.Errorf("%s: status=%s reason=%s calls=%d", name, res.Status, res.Reason, len(f.fake.Calls()))
		}
	}
}

// 관찰 방향(결정안 §1): 원본 관찰이 "A가 B의 객체를 읽음"이면 소유 쪽 B·교차 쪽 A로 돈다. 선언 짝 안에서 방향만 바뀌고, 소유
// 확인은 그대로 소유 쪽(B) 응답의 소유자 칸이 B 신원과 같은지 본다.
func reversedReadFixture(t *testing.T) *readFixture {
	t.Helper()
	f := newReadFixture(t)
	f.in.Owner, f.in.Cross = f.in.Cross, f.in.Owner
	f.in.Direction = e3contract.ReadDirectionObservation
	f.fake.Behaviors[key(e3contract.PurposeIdentity, e3contract.RoleOwner, "")] = e3fake.Behavior{SubjectID: "user-b"}
	f.fake.Behaviors[key(e3contract.PurposeIdentity, e3contract.RoleCross, "")] = e3fake.Behavior{SubjectID: "user-a"}
	f.fake.Behaviors[key(e3contract.PurposeObjectRead, e3contract.RoleOwner, "order")] = e3fake.Behavior{Data: "addr-b", OwnerID: "user-b"}
	f.fake.Behaviors[key(e3contract.PurposeObjectRead, e3contract.RoleCross, "order")] = e3fake.Behavior{Data: "addr-b", OwnerID: "user-b"}
	return f
}

func TestReadHorizontalObservationDirection(t *testing.T) {
	f := reversedReadFixture(t)
	v := readVerdict(t, f.run(t))
	if v.Value != oracle.Confirmed || !v.TargetObserved || !hasOracleReason(v, oracle.ReasonObjectOwnerDataExposed) {
		t.Fatalf("관찰 방향 비교가 확정되지 않음: %+v", v)
	}
	// 소유 역할 요청은 선언의 교차 계정(tester-b)으로, 교차 역할 요청은 선언의 소유 계정(tester-a)으로 나간다.
	for _, c := range f.fake.Calls() {
		want := map[e3contract.Role]string{e3contract.RoleOwner: "tester-b", e3contract.RoleCross: "tester-a", e3contract.RoleAnonymous: ""}[c.Key.Role]
		if c.Account != want {
			t.Fatalf("역할 %s 요청 계정 %q, 기대 %q", c.Key.Role, c.Account, want)
		}
	}

	// 같은 입력인데 대상이 적은 소유자 칸이 B가 아니면 소유 확인에서 판단 불가이고 교차 조회를 보내지 않는다.
	f = reversedReadFixture(t)
	f.fake.Behaviors[key(e3contract.PurposeObjectRead, e3contract.RoleOwner, "order")] = e3fake.Behavior{Data: "addr-b", OwnerID: "user-c"}
	v = readVerdict(t, f.run(t))
	if v.Value == oracle.Confirmed || !hasOracleReason(v, oracle.ReasonObjectOwnershipUnverified) || v.TargetObserved {
		t.Fatalf("값 주인 기록이 틀린 관찰 방향이 소유 확인 없이 진행됨: %+v", v)
	}
	if slices.Contains(verticalCalls(f.fake.Calls()), "e3_object_read/cross") {
		t.Fatalf("소유 확인 없이 교차 조회를 보냄: %v", verticalCalls(f.fake.Calls()))
	}

	// 관찰 방향이 선언 방향과 같으면 지금과 같은 요청·판정이다.
	same, base := newReadFixture(t), newReadFixture(t)
	same.in.Direction = e3contract.ReadDirectionObservation
	sv, bv := readVerdict(t, same.run(t)), readVerdict(t, base.run(t))
	if sv.Value != bv.Value || !slices.Equal(sv.OracleReasons, bv.OracleReasons) ||
		!slices.Equal(verticalCalls(same.fake.Calls()), verticalCalls(base.fake.Calls())) {
		t.Fatalf("같은 방향인데 결과가 다름: %+v / %+v", sv, bv)
	}
}

// 결정안 §3 회귀(보류, §8-4): 값 주인 기록으로 대체 맞춤된 고정 형제 경로(예: 목록·소개 경로)는 객체 하나가 아니어서 소유 쪽 응답에
// 소유자 칸이 없다. 소유 확인에서 판단 불가로 끝나고 교차 조회를 보내지 않는다(확정 아님).
func TestReadHorizontalFixedSiblingPathOwnershipUnverified(t *testing.T) {
	f := reversedReadFixture(t)
	f.in.Object.Path, f.in.Object.RawPath, f.in.Object.ObjectID = "/api/orders/featured", "/api/orders/featured", "featured"
	f.fake.Behaviors[key(e3contract.PurposeObjectRead, e3contract.RoleOwner, "order")] = e3fake.Behavior{Data: "listing"}
	v := readVerdict(t, f.run(t))
	if v.Value == oracle.Confirmed || !hasOracleReason(v, oracle.ReasonObjectOwnershipUnverified) || v.TargetObserved {
		t.Fatalf("고정 형제 경로가 소유 확인 없이 진행됨: %+v", v)
	}
	if slices.Contains(verticalCalls(f.fake.Calls()), "e3_object_read/cross") {
		t.Fatalf("교차 조회를 보냄: %v", verticalCalls(f.fake.Calls()))
	}
}

func TestReadHorizontalDirectionStaysInsideDeclaredPair(t *testing.T) {
	for name, edit := range map[string]func(*readFixture){
		// 선언 방향 입력은 뒤집힌 짝을 받지 않는다(지금 동작).
		"declared direction reversed pair": func(f *readFixture) { f.in.Direction = e3contract.ReadDirectionDeclaration },
		"empty direction reversed pair":    func(f *readFixture) { f.in.Direction = "" },
		// 관찰 방향도 선언 짝 밖의 계정은 받지 않는다.
		"observation outside pair": func(f *readFixture) {
			f.in.Cross = e3contract.Account{Label: "tester-c", Authenticated: true, Role: e3contract.AccountRoleMember}
		},
		"unknown direction": func(f *readFixture) { f.in.Direction = "guess" },
		// 관찰 방향이어도 두 계정 모두 일반 회원 진술이어야 한다.
		"observation owner not member": func(f *readFixture) { f.in.Owner.Role = e3contract.AccountRoleAdmin },
	} {
		f := reversedReadFixture(t)
		edit(f)
		res := f.run(t)
		if res.Status != e3contract.StatusDisabled || len(f.fake.Calls()) != 0 {
			t.Errorf("%s: status=%s reason=%s calls=%d", name, res.Status, res.Reason, len(f.fake.Calls()))
		}
	}
	// 목록 밖 방향 값은 선언 짝 그대로여도 받지 않는다. 위 "unknown direction"은 뒤집힌 짝이 먼저 막으므로 따로 본다(#1175 민준 리뷰).
	f := newReadFixture(t)
	f.in.Direction = "guess"
	res := f.run(t)
	if res.Status != e3contract.StatusDisabled || res.Reason != string(e3contract.DisabledAccountsUnverified) || len(f.fake.Calls()) != 0 {
		t.Errorf("선언 짝 + 목록 밖 방향: status=%s reason=%s calls=%d", res.Status, res.Reason, len(f.fake.Calls()))
	}
}

// 선언: 읽기 전용 종류는 생성 요청 없이 받되 소유자 칸이 있어야 하고, 소유자 칸이 소유자 전용 칸과 겹치면 받지 않는다. 소유자 칸이
// 없는 선언의 정본 바이트는 이 칸 전과 같다(omitempty).
func TestReadOnlyTypeDeclaration(t *testing.T) {
	if err := readDeclaration().Validate(); err != nil {
		t.Fatalf("읽기 전용 종류 거부: %v", err)
	}
	d := readDeclaration()
	readOrderType(d).Read.OwnerPath = ""
	if d.Validate() == nil {
		t.Fatal("소유자 칸·생성 요청 없는 owner_only 종류를 받음")
	}
	d = readDeclaration()
	readOrderType(d).Read.OwnerPath = "address.city"
	if d.Validate() == nil {
		t.Fatal("소유자 전용 칸과 겹치는 소유자 칸을 받음")
	}
	t1 := *readOrderType(readDeclaration())
	if !t1.ReadComparable() || t1.Confirmable() {
		t.Fatalf("읽기 전용 종류 판단: comparable=%v confirmable=%v", t1.ReadComparable(), t1.Confirmable())
	}
	if id, path, ok := e3contract.ObjectIDFromPath("/api/orders/{id}", "/api/orders/7"); !ok || id != "7" || path != "/api/orders/7" {
		t.Fatalf("경로에서 ID: %q %q %v", id, path, ok)
	}
	// 정준 인코딩 ID(공백·비ASCII)는 디코드한 ID와 경로로 받는다(R1 인코딩 ID).
	for escaped, want := range map[string]string{"/api/orders/book%20one": "book one", "/api/orders/%EC%B1%85": "책", "/api/orders/a+b": "a+b"} {
		if id, path, ok := e3contract.ObjectIDFromPath("/api/orders/{id}", escaped); !ok || id != want || path != "/api/orders/"+want {
			t.Errorf("인코딩 ID %s: %q %q %v", escaped, id, path, ok)
		}
	}
	// 틀과 다른 모양, 비정준 인코딩, 겹 인코딩, 인코딩한 / · \ · 점 조각은 같은 객체라고 증명할 수 없어 받지 않는다.
	for _, p := range []string{"/api/orders/7/items", "/api/orders/", "/api/order/7", "/api/orders/%61", "/api/orders/a%2520b",
		"/api/orders/a%2Fb", "/api/orders/a%5Cb", "/api/orders/%2E%2E", "/api/orders/..", "/api/orders/a%09b", "/api%2Forders/7"} {
		if _, _, ok := e3contract.ObjectIDFromPath("/api/orders/{id}", p); ok {
			t.Errorf("받으면 안 되는 경로에서 ID를 꺼냄: %s", p)
		}
	}
	if path, raw := e3contract.ObjectPath("/api/orders/{id}", "book one"); path != "/api/orders/book one" || raw != "/api/orders/book%20one" {
		t.Fatalf("ObjectPath: %q %q", path, raw)
	}
	if path, _ := e3contract.ObjectPath("/api/orders/{id}", "a/b"); path != "" {
		t.Fatal("ObjectPath slash")
	}
	// 쿼리 ID는 정확히 키 하나 · 정준 인코딩만 받는다.
	if id, ok := e3contract.ObjectIDFromQuery("id", "id=book+one"); !ok || id != "book one" {
		t.Fatalf("쿼리 ID: %q %v", id, ok)
	}
	for _, q := range []string{"id=7&x=1", "x=1&id=7", "id=7&id=8", "id=", "id=book%20one", "id=%37", "ID=7", "id=7;x=1", ""} {
		if _, ok := e3contract.ObjectIDFromQuery("id", q); ok {
			t.Errorf("받으면 안 되는 쿼리에서 ID를 꺼냄: %q", q)
		}
	}
}

// 쿼리 ID 종류와 배열 원소 칸 선언: 쿼리 ID 고정 경로도 읽기 비교 대상이고, 배열 원소 칸은 둘 다 있고 소유자 · 소유자 전용 칸과
// 겹치지 않아야 한다.
func TestReadQueryAndItemDeclaration(t *testing.T) {
	d := readDeclaration()
	o := readOrderType(d)
	o.Read.PathTemplate, o.Read.IDQuery = "/api/orders", "id"
	o.Read.ItemPath, o.Read.ItemIDField = "items", "id"
	if err := d.Validate(); err != nil || !o.ReadComparable() {
		t.Fatalf("쿼리 ID · 배열 원소 종류: %v comparable=%v", err, o.ReadComparable())
	}
	spec := e3contract.ObjectSpec{Ref: readRef, ResourceType: "order", Path: "/api/orders", RawPath: "/api/orders", IDQuery: "id", ObjectID: "book one",
		OwnerPath: "UserId", OwnerOnlyFields: []string{"address", "phone"}, DataPath: ".", ItemPath: "items", ItemIDField: "id"}
	if !spec.MatchesType(*o) {
		t.Fatal("쿼리 ID 객체가 선언 종류와 맞지 않음")
	}
	for name, edit := range map[string]func(*e3contract.TypeDeclaration){
		"item path only":     func(t *e3contract.TypeDeclaration) { t.Read.ItemIDField = "" },
		"item id overlaps":   func(t *e3contract.TypeDeclaration) { t.Read.ItemIDField = "address" },
		"item id is owner":   func(t *e3contract.TypeDeclaration) { t.Read.ItemIDField = "UserId" },
		"item without owner": func(t *e3contract.TypeDeclaration) { t.Read.OwnerPath = "" },
	} {
		bad := readDeclaration()
		b := readOrderType(bad)
		b.Read.ItemPath, b.Read.ItemIDField = "items", "id"
		edit(b)
		if bad.Validate() == nil {
			t.Errorf("%s: 받으면 안 되는 배열 원소 선언을 받음", name)
		}
	}
}

// 쿼리 ID · 인코딩 ID 객체도 같은 순서 · 같은 판정 기준으로 확정된다(생성 · 쓰기 요청 없음).
func TestReadHorizontalQueryAndEncodedObjects(t *testing.T) {
	for name, setup := range map[string]func(*readFixture){
		"query id": func(f *readFixture) {
			d := readDeclaration()
			o := readOrderType(d)
			o.Read.PathTemplate, o.Read.IDQuery = "/api/orders", "id"
			src, err := e3contract.Freeze(d, frozenRef)
			if err != nil {
				t.Fatal(err)
			}
			f.decls.Stored[frozenRef], f.in.Binding.Policy = d, src
			f.in.Object.Path, f.in.Object.RawPath, f.in.Object.IDQuery, f.in.Object.ObjectID = "/api/orders", "/api/orders", "id", "book one"
			f.in.Candidate.PathPattern = "/api/orders"
		},
		"encoded id": func(f *readFixture) {
			f.in.Object.Path, f.in.Object.RawPath, f.in.Object.ObjectID = "/api/orders/book one", "/api/orders/book%20one", "book one"
		},
	} {
		f := newReadFixture(t)
		setup(f)
		res := f.run(t)
		if v := readVerdict(t, res); v.Value != oracle.Confirmed {
			t.Errorf("%s: %s %v", name, v.Value, v.OracleReasons)
		}
		for _, c := range f.fake.Calls() {
			if c.Key.Purpose == e3contract.PurposeCreate || c.Key.Purpose == e3contract.PurposeRead {
				t.Errorf("%s: 표식 경로 요청을 보냄", name)
			}
			if c.Key.Purpose == e3contract.PurposeObjectRead && (c.ObjectID != f.in.Object.ObjectID || c.Path != f.in.Object.Path) {
				t.Errorf("%s: 객체 조회 결속이 다름 %+v", name, c)
			}
		}
	}
}

// 인증 없이 열림(결정안 docs/unauthenticated-owner-data-decision.md §3·§10): 운영자가 그 경로에 직접 소유자 전용이라고 답했고
// 세션 없는 응답도 A 소유·같은 소유자 전용 데이터면 확정하고 BOLA 사유를 내지 않는다. 보내는 요청은 바뀌지 않는다.
func TestReadHorizontalAnonymousOpen(t *testing.T) {
	anon := key(e3contract.PurposeObjectRead, e3contract.RoleAnonymous, "order")
	cross := key(e3contract.PurposeObjectRead, e3contract.RoleCross, "order")
	want := []string{"e3_identity/owner", "e3_identity/cross", "e3_object_read/owner", "e3_object_read/cross", "e3_object_read/anonymous",
		"e3_identity/cross"}
	f := newReadFixture(t)
	f.in.PolicyOperatorStated = true
	f.fake.Behaviors[anon] = e3fake.Behavior{Data: "addr-a", OwnerID: "user-a"}
	v := readVerdict(t, f.run(t))
	if v.Value != oracle.Confirmed || !hasOracleReason(v, oracle.ReasonObjectAnonymousOwnerDataExposed) ||
		hasOracleReason(v, oracle.ReasonObjectOwnerDataExposed) || hasOracleReason(v, oracle.ReasonObjectPublicResponse) || !v.TargetObserved {
		t.Fatalf("인증 없이 열림 확정 아님: %s %v", v.Value, v.OracleReasons)
	}
	if got := verticalCalls(f.fake.Calls()); !slices.Equal(got, want) {
		t.Fatalf("요청 순서 %v, 기대 %v", got, want)
	}
	// 선언 진술 재사용(운영자 직접 답 아님)이면 지금처럼 판단 불가이고 보내는 요청도 같다(§10-2).
	f = newReadFixture(t)
	f.fake.Behaviors[anon] = e3fake.Behavior{Data: "addr-a", OwnerID: "user-a"}
	if v := readVerdict(t, f.run(t)); v.Value != oracle.Undecidable || !hasOracleReason(v, oracle.ReasonObjectPublicResponse) {
		t.Fatalf("선언 출처인데 판단 불가가 아님: %s %v", v.Value, v.OracleReasons)
	}
	if got := verticalCalls(f.fake.Calls()); !slices.Equal(got, want) {
		t.Fatalf("선언 출처 요청 순서 %v", got)
	}
	// 세션 없는 응답이 근거가 못 되는 경우(§10-3): 소유자 전용 칸 없음·소유자 칸 다름·소유자 칸 없음·값 다름·ID 되돌림·오류 응답.
	for name, b := range map[string]e3fake.Behavior{
		"소유자 전용 칸 없음": {OwnerID: "user-a"},
		"소유자 칸 다른 계정": {Data: "addr-a", OwnerID: "user-c"},
		"소유자 칸 B":     {Data: "addr-a", OwnerID: "user-b"},
		"소유자 칸 없음":    {Data: "addr-a"},
		"값 다름":        {Data: "summary", OwnerID: "user-a"},
		"ID 되돌림":      {Data: "addr-a", OwnerID: "user-a", Reflected: true},
		"오류 응답":       {Status: 200, Normal: oracle.StateNo, Data: "addr-a", OwnerID: "user-a"},
		"서버 오류":       {Status: 500, Normal: oracle.StateNo},
	} {
		f := newReadFixture(t)
		f.in.PolicyOperatorStated = true
		f.fake.Behaviors[anon] = b
		if v := readVerdict(t, f.run(t)); v.Value == oracle.Confirmed {
			t.Errorf("%s: 확정됨 %v", name, v.OracleReasons)
		}
	}
	// 세션 없음 거부(401)는 운영자 답이어도 지금처럼 BOLA 확정이다(§10-4).
	f = newReadFixture(t)
	f.in.PolicyOperatorStated = true
	if v := readVerdict(t, f.run(t)); v.Value != oracle.Confirmed || !hasOracleReason(v, oracle.ReasonObjectOwnerDataExposed) {
		t.Fatalf("세션 없음 거부인데 BOLA 확정 아님: %s %v", v.Value, v.OracleReasons)
	}
	// 교차가 막히면 세션 없는 대조를 보내지 않는다(§10-5, 운영자 답이어도).
	f = newReadFixture(t)
	f.in.PolicyOperatorStated = true
	f.fake.Behaviors[cross] = e3fake.Behavior{Status: 403, Normal: oracle.StateNo}
	f.fake.Behaviors[anon] = e3fake.Behavior{Data: "addr-a", OwnerID: "user-a"}
	if v := readVerdict(t, f.run(t)); v.Value == oracle.Confirmed || slices.Contains(verticalCalls(f.fake.Calls()), "e3_object_read/anonymous") {
		t.Fatalf("교차 막힘인데 세션 없는 대조를 보냈거나 확정: %s %v", v.Value, verticalCalls(f.fake.Calls()))
	}
}
