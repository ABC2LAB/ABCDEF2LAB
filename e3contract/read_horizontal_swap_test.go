package e3contract_test

import (
	"slices"
	"testing"

	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/e3contract/e3fake"
	"github.com/Autumn-27/artex/oracle"
)

// 읽기 기반 비교의 역할 바꾸기 시험이다(후보 162, 민준 2026-12-09). 원본 관찰을 고를 때 객체가 누구 것인지 모르면 선언 방향대로
// A를 소유로 두는데, 대상이 적은 소유자가 B면 B 소유로 다시 비교한다. 가짜 E²는 실제처럼 계정 세션으로 응답을 가른다(ByAccount).

const (
	swapA = "tester-a"
	swapB = "tester-b"
)

var (
	swapOwnerRead = key(e3contract.PurposeObjectRead, e3contract.RoleOwner, "order")
	swapCrossRead = key(e3contract.PurposeObjectRead, e3contract.RoleCross, "order")
	swapAnonRead  = key(e3contract.PurposeObjectRead, e3contract.RoleAnonymous, "order")
	swapOwnerID   = key(e3contract.PurposeIdentity, e3contract.RoleOwner, "")
	swapCrossID   = key(e3contract.PurposeIdentity, e3contract.RoleCross, "")
)

// newSwapFixture는 객체 7이 B 것인 대상이다. 신원은 계정마다 고정이고, 객체 조회는 누가 읽든 소유자 칸 B·B의 소유자 전용 값을
// 돌려준다(BOLA). 세션 없는 조회는 401이다.
func newSwapFixture(t *testing.T) *readFixture {
	t.Helper()
	f := newReadFixture(t)
	b := map[e3fake.AccountKey]e3fake.Behavior{}
	for _, role := range []e3fake.Key{swapOwnerID, swapCrossID} {
		b[e3fake.AccountKey{Key: role, Account: swapA}] = e3fake.Behavior{SubjectID: "user-a"}
		b[e3fake.AccountKey{Key: role, Account: swapB}] = e3fake.Behavior{SubjectID: "user-b"}
	}
	for _, role := range []e3fake.Key{swapOwnerRead, swapCrossRead} {
		for _, acct := range []string{swapA, swapB} {
			b[e3fake.AccountKey{Key: role, Account: acct}] = e3fake.Behavior{Data: "addr-b", OwnerID: "user-b"}
		}
	}
	f.fake.ByAccount = b
	return f
}

// callsWithAccount는 요청 순서를 목적/역할/계정으로 적는다.
func callsWithAccount(calls []e3fake.Call) []string {
	var out []string
	for _, c := range calls {
		out = append(out, string(c.Key.Purpose)+"/"+string(c.Key.Role)+"/"+c.Account)
	}
	return out
}

func TestReadHorizontalSwapsRolesWhenOwnerFieldIsCross(t *testing.T) {
	f := newSwapFixture(t)
	res := f.run(t)
	v := readVerdict(t, res)
	if v.Value != oracle.Confirmed || !hasOracleReason(v, oracle.ReasonObjectOwnerDataExposed) || !v.ReadRolesSwapped || !v.TargetObserved {
		t.Fatalf("역할을 바꿔 확정하지 않음: %s %v swapped=%v", v.Value, v.OracleReasons, v.ReadRolesSwapped)
	}
	// A 조회(소유자 칸 B)는 근거로 남지만 교차 근거로 다시 쓰지 않는다: B로 소유 조회 → A로 교차 조회 → 세션 없음 → A 신원 재확인.
	want := []string{"e3_identity/owner/" + swapA, "e3_identity/cross/" + swapB, "e3_object_read/owner/" + swapA,
		"e3_object_read/owner/" + swapB, "e3_object_read/cross/" + swapA, "e3_object_read/anonymous/", "e3_identity/cross/" + swapA}
	if got := callsWithAccount(f.fake.Calls()); !slices.Equal(got, want) {
		t.Fatalf("요청 순서 %v, 기대 %v", got, want)
	}
	if len(v.Evidence) != len(want) {
		t.Fatalf("근거 %d개, 기대 %d개(바꾸기 전 A 조회 포함)", len(v.Evidence), len(want))
	}
	// 바꾸지 않은 비교는 표시가 없다.
	if v := readVerdict(t, newReadFixture(t).run(t)); v.ReadRolesSwapped {
		t.Fatalf("역할을 바꾸지 않았는데 표시가 붙음")
	}
}

// 관찰 방향으로 이미 뒤집은 짝도 같은 규칙으로 한 번 바꾼다(바뀐 짝은 선언 짝이다).
func TestReadHorizontalSwapFromObservationDirection(t *testing.T) {
	f := newSwapFixture(t)
	f.in.Direction = e3contract.ReadDirectionObservation
	f.in.Owner, f.in.Cross = f.in.Cross, f.in.Owner
	for _, acct := range []string{swapA, swapB} {
		for _, role := range []e3fake.Key{swapOwnerRead, swapCrossRead} {
			f.fake.ByAccount[e3fake.AccountKey{Key: role, Account: acct}] = e3fake.Behavior{Data: "addr-a", OwnerID: "user-a"}
		}
	}
	v := readVerdict(t, f.run(t))
	if v.Value != oracle.Confirmed || !v.ReadRolesSwapped {
		t.Fatalf("관찰 방향에서 역할을 바꿔 확정하지 않음: %s %v", v.Value, v.OracleReasons)
	}
	if got := callsWithAccount(f.fake.Calls()); got[3] != "e3_object_read/owner/"+swapA || got[4] != "e3_object_read/cross/"+swapB {
		t.Fatalf("바꾼 뒤 소유·교차 계정: %v", got)
	}
}

// 역할을 바꾼 뒤 세션 없는 요청에도 열리면 BOLA 확정이 아니다: 운영자 직접 답이면 "인증 없이 열림", 선언 재사용이면 판단 불가다.
func TestReadHorizontalSwappedAnonymousOpen(t *testing.T) {
	f := newSwapFixture(t)
	f.in.PolicyOperatorStated = true
	f.fake.Behaviors[swapAnonRead] = e3fake.Behavior{Data: "addr-b", OwnerID: "user-b"}
	v := readVerdict(t, f.run(t))
	if v.Value != oracle.Confirmed || !v.ReadRolesSwapped || !hasOracleReason(v, oracle.ReasonObjectAnonymousOwnerDataExposed) ||
		hasOracleReason(v, oracle.ReasonObjectOwnerDataExposed) {
		t.Fatalf("바꾼 뒤 세션 없음 열림이 인증 없이 열림이 아님: %s %v", v.Value, v.OracleReasons)
	}
	f = newSwapFixture(t)
	f.fake.Behaviors[swapAnonRead] = e3fake.Behavior{Data: "addr-b", OwnerID: "user-b"}
	if v := readVerdict(t, f.run(t)); v.Value != oracle.Undecidable || !hasOracleReason(v, oracle.ReasonObjectPublicResponse) {
		t.Fatalf("선언 출처인데 판단 불가가 아님: %s %v", v.Value, v.OracleReasons)
	}
	// 세션 없는 응답의 소유자 칸이 바꾸기 전 소유(A)면 바뀐 소유(B)의 데이터가 아니다.
	f = newSwapFixture(t)
	f.in.PolicyOperatorStated = true
	f.fake.Behaviors[swapAnonRead] = e3fake.Behavior{Data: "addr-b", OwnerID: "user-a"}
	if v := readVerdict(t, f.run(t)); v.Value == oracle.Confirmed {
		t.Fatalf("세션 없는 응답 소유자 칸이 A인데 확정: %v", v.OracleReasons)
	}
}

func TestReadHorizontalSwapLimits(t *testing.T) {
	ownerA := e3fake.AccountKey{Key: swapOwnerRead, Account: swapA}
	ownerB := e3fake.AccountKey{Key: swapOwnerRead, Account: swapB}
	cases := map[string]struct {
		edit   func(*readFixture)
		calls  []string
		reason oracle.JudgeReason
		prod   e3contract.ProductReason
	}{
		// 소유자 칸이 A도 B도 아니면 바꾸지 않고 판단 불가다(교차 조회 없음).
		"third owner": {func(f *readFixture) { f.fake.ByAccount[ownerA] = e3fake.Behavior{Data: "addr-c", OwnerID: "user-c"} },
			[]string{"e3_identity/owner/" + swapA, "e3_identity/cross/" + swapB, "e3_object_read/owner/" + swapA},
			oracle.ReasonObjectOwnershipUnverified, ""},
		// 소유자 칸을 못 읽으면 바꾸지 않는다.
		"owner field missing": {func(f *readFixture) { f.fake.ByAccount[ownerA] = e3fake.Behavior{Data: "addr-b"} },
			[]string{"e3_identity/owner/" + swapA, "e3_identity/cross/" + swapB, "e3_object_read/owner/" + swapA},
			oracle.ReasonObjectOwnershipUnverified, ""},
		// 소유 조회가 정상이 아니면(소유자 칸이 B여도) 바꾸지 않는다.
		"owner read not normal": {func(f *readFixture) {
			f.fake.ByAccount[ownerA] = e3fake.Behavior{Status: 200, Normal: oracle.StateNo, Data: "addr-b", OwnerID: "user-b"}
		}, []string{"e3_identity/owner/" + swapA, "e3_identity/cross/" + swapB, "e3_object_read/owner/" + swapA},
			oracle.ReasonObjectOwnerNotNormal, ""},
		// 소유자 칸이 B여도 소유자 전용 데이터가 없는 응답이면 바꾸지 않는다.
		"owner read without data": {func(f *readFixture) { f.fake.ByAccount[ownerA] = e3fake.Behavior{OwnerID: "user-b"} },
			[]string{"e3_identity/owner/" + swapA, "e3_identity/cross/" + swapB, "e3_object_read/owner/" + swapA},
			oracle.ReasonObjectOwnerNotNormal, ""},
		// 한 번만 바꾼다: 바꾼 뒤 B 조회의 소유자 칸이 다시 A면 또 바꾸지 않고 판단 불가다. B의 두 번째 조회부터는 소유자 칸이
		// B라, 바꾸기를 되풀이하는 결함은 무한히 돌지 않고 소유 조회가 더 나간 요청 순서로 드러난다.
		"swap once": {func(f *readFixture) {
			f.fake.ByAccount[ownerB] = e3fake.Behavior{Data: "addr-a", OwnerID: "user-a"}
			f.fake.LaterByAccount = map[e3fake.AccountKey]e3fake.Behavior{ownerB: {Data: "addr-b", OwnerID: "user-b"}}
		},
			[]string{"e3_identity/owner/" + swapA, "e3_identity/cross/" + swapB, "e3_object_read/owner/" + swapA, "e3_object_read/owner/" + swapB},
			oracle.ReasonObjectOwnershipUnverified, ""},
		// 두 신원이 같으면 신원 단계에서 끝난다(객체 조회·바꾸기 없음).
		"identical subjects": {func(f *readFixture) {
			f.fake.ByAccount[e3fake.AccountKey{Key: swapCrossID, Account: swapB}] = e3fake.Behavior{SubjectID: "user-a"}
		}, []string{"e3_identity/owner/" + swapA, "e3_identity/cross/" + swapB}, "", e3contract.ReasonSubjectsIdentical},
	}
	for name, tc := range cases {
		f := newSwapFixture(t)
		tc.edit(f)
		v := readVerdict(t, f.run(t))
		if v.Value == oracle.Confirmed || tc.reason != "" && !hasOracleReason(v, tc.reason) ||
			tc.prod != "" && !slices.Contains(v.ProductReasons, tc.prod) {
			t.Errorf("%s: %s %v %v", name, v.Value, v.OracleReasons, v.ProductReasons)
		}
		if got := callsWithAccount(f.fake.Calls()); !slices.Equal(got, tc.calls) {
			t.Errorf("%s: 요청 순서 %v, 기대 %v", name, got, tc.calls)
		}
		if swapped := name == "swap once"; v.ReadRolesSwapped != swapped {
			t.Errorf("%s: 바꿈 표시 %v, 기대 %v", name, v.ReadRolesSwapped, swapped)
		}
		if v.TargetObserved {
			t.Errorf("%s: 교차 조회 없이 대상을 다시 본 것으로 적음", name)
		}
	}
}

// 역할을 바꾸면 소유 조회가 한 번 늘어 요청이 종류 몫(신원 재확인 포함 4)을 하나 넘는다. 다시 로그인이 고정 몫을 다 쓴
// 대상(계정마다 요청 2 + 대조 1)이면 마지막 신원 재확인이 확정 몫 소진으로 안 나간다. 그때는 바꾸지 않은 비교에서 재확인이
// 안 나간 것과 같이 세션 결속을 확인 못 한 판단 불가로 남는다(바꿨다는 표시는 그대로).
func TestReadHorizontalSwapBudgetExhaustedAtReconfirm(t *testing.T) {
	f := newSwapFixture(t)
	f.fake.ByAccount[e3fake.AccountKey{Key: swapCrossID, Account: swapA}] = e3fake.Behavior{NotSent: e3contract.NotSentBudgetExhausted}
	v := readVerdict(t, f.run(t))
	if v.Value != oracle.Undecidable || !v.ReadRolesSwapped || !hasOracleReason(v, oracle.ReasonReadSessionUnbound) {
		t.Fatalf("몫 소진인데: %s %v %v swapped=%v", v.Value, v.OracleReasons, v.ProductReasons, v.ReadRolesSwapped)
	}
}
