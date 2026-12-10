package server

import (
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/followup"
)

// reversedFollowupPlan은 readFollowupPlan과 같은 두 계정을 쓰되 소유·교차가 뒤집힌 조치다(읽기 기반 observation 방향 확정·
// 역할 바꾸기). 객체는 acct-b 것이다.
func reversedFollowupPlan() followup.Plan {
	p := readFollowupPlan()
	p.OwnerLabel, p.CrossLabel = p.CrossLabel, p.OwnerLabel
	p.OwnerRevision, p.CrossRevision = p.CrossRevision, p.OwnerRevision
	return p
}

// 한 실행의 조치들은 같은 두 계정이면 방향이 섞여도 된다(12/10 crAPI 흐름 확인: 33번 소유 B, 90·92번 소유 A인 요청이 승인 뒤
// 실행 첫머리에서 송신 없이 실패했다). 다른 계정이 끼거나 같은 계정의 판이 조치마다 다르면 받지 않는다.
func TestFollowupSameAccountPair(t *testing.T) {
	a := readFollowupPlan()
	r := reversedFollowupPlan()
	other := readFollowupPlan()
	other.CrossLabel = "acct-c"
	ownerRevision := readFollowupPlan()
	ownerRevision.OwnerRevision = strings.Repeat("3", 64)
	reversedRevision := reversedFollowupPlan()
	reversedRevision.CrossRevision = strings.Repeat("3", 64)
	// 한 계정이 소유·교차를 다 맡으면 개정 값도 같다. 개정이 달라 버전 검사에서 걸리는 모양이면 첫 조치의 같은 계정 검사를
	// 지워도 시험이 통과한다(변이 first_self_pair_allowed).
	self := readFollowupPlan()
	self.CrossLabel = self.OwnerLabel
	self.CrossRevision = self.OwnerRevision
	for name, tc := range map[string]struct {
		plans []followup.Plan
		want  bool
	}{
		"one":                         {[]followup.Plan{a}, true},
		"same direction":              {[]followup.Plan{a, a}, true},
		"reversed after first":        {[]followup.Plan{a, r, r}, true},
		"reversed first":              {[]followup.Plan{r, a, a}, true},
		"third account":               {[]followup.Plan{a, other}, false},
		"owner revision differs":      {[]followup.Plan{a, ownerRevision}, false},
		"revision differs reversed":   {[]followup.Plan{a, reversedRevision}, false},
		"first pairs account with it": {[]followup.Plan{self}, false},
		"empty":                       {nil, false},
	} {
		if got := followupSameAccountPair(tc.plans); got != tc.want {
			t.Errorf("%s: %v, 기대 %v", name, got, tc.want)
		}
	}
}

// 첫 조치 방향으로 한 로그인을 뒤집힌 조치에 쓸 때는 두 계정 몫을 맞바꿔야 한다. 그대로 쓰면 acct-a 세션으로 acct-b 객체를
// '소유 조회'해 막힌 응답을 소유 조회 실패로 읽고, 고쳐짐·재현됨을 둘 다 놓친다.
func TestRemediationFollowupReversedItemUsesItsOwner(t *testing.T) {
	const bOrder = `{"id":17,"user":{"name":"b"},"payment":{"card_number":"4111-synthetic"}}`
	ok := func(body string) func() (int, string) { return func() (int, string) { return 200, body } }
	denied := func() (int, string) { return 403, `{"detail":"no"}` }
	for name, tc := range map[string]struct {
		// a·b는 계정 acct-a·acct-b가 주문을 조회했을 때의 응답이다.
		a, b            func() (int, string)
		outcome, reason string
	}{
		"fixed":      {denied, ok(bOrder), followup.Fixed, followup.ReasonCrossReadDenied},
		"reproduced": {ok(bOrder), ok(bOrder), followup.Reproduced, followup.ReasonCrossReadExposed},
	} {
		t.Run(name, func(t *testing.T) {
			fake := &readFollowupTarget{owner: tc.a, cross: tc.b}
			target := httptest.NewServer(fake)
			defer target.Close()
			lease, auth, key := readFollowupLease(t, target.URL)
			got := runRemediationFollowupItem(t.Context(), lease, target.URL, reversedFollowupPlan(),
				auth.forPlan(readFollowupPlan(), reversedFollowupPlan()), key)
			if got.Outcome != tc.outcome || got.Reason != tc.reason {
				t.Fatalf("판정 %s/%s, 기대 %s/%s (요청 %v)", got.Outcome, got.Reason, tc.outcome, tc.reason, fake.requests())
			}
		})
	}
}

// 한 실행에 방향이 섞인 조치 둘을 차례로 돌린다. 합성 대상은 주문 하나라, acct-a 몫 응답(주문 주인 a)과 acct-b 몫 응답(거부)을
// 두 조치가 같이 본다. 첫 조치(소유 a)는 고쳐짐이고, 뒤집힌 조치(소유 b)는 b의 소유 조회가 막혀 확인 못 함이어야 한다. 뒤집힌 조치에
// 첫 조치 방향 로그인을 그대로 쓰면 a가 소유 조회를 해 둘 다 고쳐짐이 된다.
func TestRemediationFollowupItemsMixedDirections(t *testing.T) {
	const aOrder = `{"id":17,"user":{"name":"a"},"payment":{"card_number":"4111-synthetic"}}`
	fake := &readFollowupTarget{owner: func() (int, string) { return 200, aOrder }, cross: func() (int, string) { return 403, `{"detail":"no"}` }}
	target := httptest.NewServer(fake)
	defer target.Close()
	lease, auth, key := readFollowupLease(t, target.URL)
	plans := []followup.Plan{readFollowupPlan(), reversedFollowupPlan()}
	got, err := runRemediationFollowupItems(t.Context(), lease, target.URL, plans, auth, key, func() bool { return false })
	if err != nil || len(got) != 2 {
		t.Fatalf("결과 %d건, 오류 %v", len(got), err)
	}
	if got[0].Position != 1 || got[0].Outcome != followup.Fixed || got[0].Reason != followup.ReasonCrossReadDenied {
		t.Fatalf("첫 조치 %d %s/%s", got[0].Position, got[0].Outcome, got[0].Reason)
	}
	if got[1].Position != 2 || got[1].Outcome != followup.Inconclusive || got[1].Reason != followup.ReasonOwnerReadFailed {
		t.Fatalf("뒤집힌 조치 %d %s/%s (요청 %v)", got[1].Position, got[1].Outcome, got[1].Reason, fake.requests())
	}
	// 신원 2 + 소유 1 + 교차 1 + 교차 재확인 1, 뒤집힌 조치는 신원 2 + 소유 1(막혀 교차 안 보냄).
	if seen := fake.requests(); len(seen) != 8 {
		t.Fatalf("대상 요청 %d건 %v", len(seen), seen)
	}
	if _, err := runRemediationFollowupItems(t.Context(), lease, target.URL, plans, auth, key, func() bool { return true }); err == nil {
		t.Fatal("호출자 문맥이 끝났는데 조치를 실행함")
	}
}

// 실행은 계획 검사에서 멈춘 자리를 단계 이름으로 돌려준다. 같은 두 계정이면 방향이 섞여도 계획 검사를 지나 E② 실행 열기
// (PrepareWork)까지 가고, 다른 계정이 끼면 그 전에 멈춘다. 빈 런타임이라 PrepareWork는 늘 실패하고 대상에 아무것도 안 보낸다.
func TestRunRemediationFollowupStageBeforeWork(t *testing.T) {
	third := readFollowupPlan()
	third.CrossLabel = "acct-c"
	invalid := readFollowupPlan()
	invalid.MaxRequests = 11
	for name, tc := range map[string]struct {
		plans []followup.Plan
		stage string
	}{
		"mixed directions reach work": {[]followup.Plan{readFollowupPlan(), reversedFollowupPlan()}, "prepare_work"},
		"third account":               {[]followup.Plan{readFollowupPlan(), third}, "plan_accounts_mismatch"},
		"invalid plan":                {[]followup.Plan{invalid}, "plan_invalid"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := (&E2HTTPRuntime{}).runRemediationFollowup(t.Context(), &Task{}, &db.Node{}, "http://127.0.0.1:1", tc.plans, nil, nil)
			if !errors.Is(err, ErrRemediationFollowupExecution) || RemediationFollowupFailedStage(err) != tc.stage {
				t.Fatalf("오류 %v 단계 %q, 기대 %q", err, RemediationFollowupFailedStage(err), tc.stage)
			}
		})
	}
}

// 실행 뒤 정리에서 결과를 못 남기면, 실행 안에서 정한 단계가 있을 때 그 이름을 쓰고 없으면 정리 단계 이름을 쓴다. 단계 이름을
// 실은 오류도 errors.Is로는 ErrRemediationFollowupExecution이다.
func TestRemediationFollowupRunEndStage(t *testing.T) {
	other := errors.New("other")
	for name, tc := range map[string]struct {
		run, pause, close error
		want              string
	}{
		"run stage":  {followupStageFailed("plan_accounts_mismatch"), other, other, "plan_accounts_mismatch"},
		"run plain":  {other, nil, other, "run"},
		"close":      {nil, other, other, "runtime_close"},
		"pause":      {nil, other, nil, "task_pause"},
		"no results": {nil, nil, nil, "results_count"},
	} {
		got := followupRunEndStage(tc.run, tc.pause, tc.close)
		joined := errors.Join(followupStageFailed(got), tc.run, tc.pause, tc.close)
		if got != tc.want || RemediationFollowupFailedStage(joined) != tc.want || !errors.Is(joined, ErrRemediationFollowupExecution) {
			t.Errorf("%s: %q, 기대 %q", name, got, tc.want)
		}
	}
	if RemediationFollowupFailedStage(ErrRemediationFollowupExecution) != "" || RemediationFollowupFailedStage(nil) != "" {
		t.Fatal("단계 없는 오류에 단계 이름이 생김")
	}
}

// 같은 방향 조치는 로그인 결과를 그대로 쓰고, 뒤집힌 조치는 계정 몫만 맞바꾼다. 실행에 하나인 감사 참조·결과 불명·예산 소진은
// 어느 쪽이든 그대로다.
func TestRemediationFollowupAuthForPlan(t *testing.T) {
	auth := remediationFollowupAuth{ownerLogin: followup.LoginOK, crossLogin: followup.LoginFailed,
		ownerBinding: "binding-a", crossBinding: "binding-b", ownerExpected: "subject-a", crossExpected: "subject-b",
		refs: nil, unknown: true, budget: true}
	if got := auth.forPlan(readFollowupPlan(), readFollowupPlan()); got.ownerBinding != "binding-a" || got.ownerLogin != followup.LoginOK ||
		got.crossExpected != "subject-b" || !got.unknown || !got.budget {
		t.Fatalf("같은 방향 %+v", got)
	}
	got := auth.forPlan(readFollowupPlan(), reversedFollowupPlan())
	if got.ownerLogin != followup.LoginFailed || got.crossLogin != followup.LoginOK || got.ownerBinding != "binding-b" ||
		got.crossBinding != "binding-a" || got.ownerExpected != "subject-b" || got.crossExpected != "subject-a" ||
		!got.unknown || !got.budget {
		t.Fatalf("뒤집힌 방향 %+v", got)
	}
}
