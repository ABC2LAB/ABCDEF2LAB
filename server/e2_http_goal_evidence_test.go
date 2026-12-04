package server

import (
	"context"
	"net/http"
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
)

// goalEvidenceObs는 E② 관찰 하나다. url은 실제 URL 대신 쓰는 digest 자리, owners는 E②가 실은 URL 값의 다른 계정 판이다.
func goalEvidenceObs(method, url, account string, owners ...string) e2proxy.HTTPObservation {
	return e2proxy.HTTPObservation{Method: method, RequestURLDigest: url, RequestAccountRef: account, URLValueAccountRefs: owners, ForwardAttempted: true, ResponseComplete: true, StatusCode: http.StatusOK}
}

// goalEvidenceIntent는 시험에서 prove_goal 근거를 만든 의도다. goalEvidenceResults의 호출은 모두 이 의도의 호출이다.
const goalEvidenceIntent int64 = 41

func goalEvidenceResults(calls ...[]e2proxy.HTTPObservation) []e2runner.TrustedResult {
	var out []e2runner.TrustedResult
	for _, obs := range calls {
		out = append(out, goalEvidenceCall(goalEvidenceIntent, obs...))
	}
	return out
}

// goalEvidenceCall은 의도 intent의 E② 호출 하나다.
func goalEvidenceCall(intent int64, obs ...e2proxy.HTTPObservation) e2runner.TrustedResult {
	call := e2runner.TrustedResult{Call: e2proxy.CallResult{Observations: obs}}
	call.Call.IntentID = intent
	return call
}

// IDOR 목표 근거(사용자 결정 2026-12-03): B의 요청 URL에 A 트래픽에서 먼저 나온 값이 있고(E②가 URLValueAccountRefs에 A를
// 실음) A도 같은 메서드·같은 URL을 요청했어야 한다. 객체 값 없이 두 계정이 같은 URL(dashboard·목록)을 요청한 것만으로는
// 근거가 아니다. 로그인 요청, 보내지 못했거나 응답이 끊긴 요청도 근거가 아니다.
func TestIDORCrossAccountRequests(t *testing.T) {
	book := "url-book-a"
	login := goalEvidenceObs("POST", "url-login", "acct-b", "acct-a")
	login.LoginAttempt = &e2proxy.LoginAttemptObservation{Account: "tester-b", Outcome: "succeeded"}
	with := func(o e2proxy.HTTPObservation, f func(*e2proxy.HTTPObservation)) e2proxy.HTTPObservation {
		f(&o)
		return o
	}
	for _, tc := range []struct {
		name string
		obs  [][]e2proxy.HTTPObservation
		want bool
	}{
		{"VAmPI shape: B on A's book, A too, across calls", [][]e2proxy.HTTPObservation{{goalEvidenceObs("GET", book, "acct-a")}, {goalEvidenceObs("GET", book, "acct-b", "acct-a")}}, true},
		{"A requests after B", [][]e2proxy.HTTPObservation{{goalEvidenceObs("GET", book, "acct-b", "acct-a"), goalEvidenceObs("GET", book, "acct-a")}}, true},
		// 둘 다 2xx여야 한다(사용자 결정 2026-12-04): 거부·메서드 없음은 객체를 읽은 근거가 아니다.
		{"B denied", [][]e2proxy.HTTPObservation{{goalEvidenceObs("GET", book, "acct-a"), with(goalEvidenceObs("GET", book, "acct-b", "acct-a"), func(o *e2proxy.HTTPObservation) { o.StatusCode = http.StatusForbidden })}}, false},
		{"A not found", [][]e2proxy.HTTPObservation{{with(goalEvidenceObs("GET", book, "acct-a"), func(o *e2proxy.HTTPObservation) { o.StatusCode = http.StatusNotFound }), goalEvidenceObs("GET", book, "acct-b", "acct-a")}}, false},
		{"crAPI 405·405", [][]e2proxy.HTTPObservation{{with(goalEvidenceObs("GET", book, "acct-a"), func(o *e2proxy.HTTPObservation) { o.StatusCode = http.StatusMethodNotAllowed }), with(goalEvidenceObs("GET", book, "acct-b", "acct-a"), func(o *e2proxy.HTTPObservation) { o.StatusCode = http.StatusMethodNotAllowed })}}, false},
		{"redirect", [][]e2proxy.HTTPObservation{{goalEvidenceObs("GET", book, "acct-a"), with(goalEvidenceObs("GET", book, "acct-b", "acct-a"), func(o *e2proxy.HTTPObservation) { o.StatusCode = http.StatusFound })}}, false},
		{"204 both", [][]e2proxy.HTTPObservation{{with(goalEvidenceObs("GET", book, "acct-a"), func(o *e2proxy.HTTPObservation) { o.StatusCode = http.StatusNoContent }), with(goalEvidenceObs("GET", book, "acct-b", "acct-a"), func(o *e2proxy.HTTPObservation) { o.StatusCode = http.StatusNoContent })}}, true},
		{"crAPI shape: dashboard by both, no object value", [][]e2proxy.HTTPObservation{{goalEvidenceObs("GET", "url-dashboard", "acct-a"), goalEvidenceObs("GET", "url-dashboard", "acct-b")}}, false},
		{"list path by both", [][]e2proxy.HTTPObservation{{goalEvidenceObs("GET", "url-books", "acct-a"), goalEvidenceObs("GET", "url-books", "acct-b")}}, false},
		{"A never requested the URL", [][]e2proxy.HTTPObservation{{goalEvidenceObs("GET", book, "acct-b", "acct-a")}}, false},
		{"A requested a different URL", [][]e2proxy.HTTPObservation{{goalEvidenceObs("GET", "url-book-b", "acct-a"), goalEvidenceObs("GET", book, "acct-b", "acct-a")}}, false},
		{"A requested with another method", [][]e2proxy.HTTPObservation{{goalEvidenceObs("DELETE", book, "acct-a"), goalEvidenceObs("GET", book, "acct-b", "acct-a")}}, false},
		{"value owner is a third account that did not request", [][]e2proxy.HTTPObservation{{goalEvidenceObs("GET", book, "acct-a"), goalEvidenceObs("GET", book, "acct-b", "acct-c")}}, false},
		{"owner is the requester", [][]e2proxy.HTTPObservation{{goalEvidenceObs("GET", book, "acct-a", "acct-a"), goalEvidenceObs("GET", book, "acct-a")}}, false},
		{"unknown requester", [][]e2proxy.HTTPObservation{{goalEvidenceObs("GET", book, "acct-a"), goalEvidenceObs("GET", book, "", "acct-a")}}, false},
		{"no URL digest", [][]e2proxy.HTTPObservation{{goalEvidenceObs("GET", "", "acct-a"), goalEvidenceObs("GET", "", "acct-b", "acct-a")}}, false},
		{"login request", [][]e2proxy.HTTPObservation{{goalEvidenceObs("POST", "url-login", "acct-a"), login}}, false},
		{"B not sent", [][]e2proxy.HTTPObservation{{goalEvidenceObs("GET", book, "acct-a"), with(goalEvidenceObs("GET", book, "acct-b", "acct-a"), func(o *e2proxy.HTTPObservation) { o.ForwardAttempted = false })}}, false},
		{"A response cut", [][]e2proxy.HTTPObservation{{with(goalEvidenceObs("GET", book, "acct-a"), func(o *e2proxy.HTTPObservation) { o.ResponseComplete = false }), goalEvidenceObs("GET", book, "acct-b", "acct-a")}}, false},
		{"no status", [][]e2proxy.HTTPObservation{{goalEvidenceObs("GET", book, "acct-a"), with(goalEvidenceObs("GET", book, "acct-b", "acct-a"), func(o *e2proxy.HTTPObservation) { o.StatusCode = 0 })}}, false},
		{"no records", nil, false},
	} {
		if got := idorCrossAccountRequests(goalEvidenceResults(tc.obs...), []int64{goalEvidenceIntent}); got != tc.want {
			t.Errorf("%s: got %v want %v", tc.name, got, tc.want)
		}
	}
}

// 짝은 prove_goal 근거를 만든 의도에 묶인다(사용자 결정 2026-12-04). B의 교차 계정 요청이 그 의도의 E② 호출에 있어야 하고,
// A의 같은 URL 요청은 이 회차 어느 의도든 된다. 다른 목표(다른 의도)의 짝으로는 이 목표를 닫지 않는다.
func TestIDORCrossAccountRequestsBoundToEvidenceIntent(t *testing.T) {
	const own, other int64 = 41, 42
	a, b := goalEvidenceObs("GET", "url-book-a", "acct-a"), goalEvidenceObs("GET", "url-book-a", "acct-b", "acct-a")
	for _, tc := range []struct {
		name    string
		results []e2runner.TrustedResult
		intents []int64
		want    bool
	}{
		{"own 200·200 pair", []e2runner.TrustedResult{goalEvidenceCall(own, a, b)}, []int64{own}, true},
		{"another goal's 200·200 pair", []e2runner.TrustedResult{goalEvidenceCall(other, a, b)}, []int64{own}, false},
		{"A in an earlier intent, B in the evidence intent", []e2runner.TrustedResult{goalEvidenceCall(other, a), goalEvidenceCall(own, b)}, []int64{own}, true},
		{"B in another intent, only A in the evidence intent", []e2runner.TrustedResult{goalEvidenceCall(own, a), goalEvidenceCall(other, b)}, []int64{own}, false},
		{"evidence yielded by two intents, pair in the second", []e2runner.TrustedResult{goalEvidenceCall(other, a, b)}, []int64{own, other}, true},
		{"no evidence intent", []e2runner.TrustedResult{goalEvidenceCall(own, a, b)}, nil, false},
		{"program call without intent", []e2runner.TrustedResult{goalEvidenceCall(0, a, b)}, []int64{own}, false},
	} {
		if got := idorCrossAccountRequests(tc.results, tc.intents); got != tc.want {
			t.Errorf("%s: got %v want %v", tc.name, got, tc.want)
		}
	}
}

// 런타임 연결: 진단 Planner 문맥의 근거 확인은 이 task의 Worker 신뢰 결과만 읽고, IDOR가 아닌 목표는 묻지 않으며, 기록을
// 잃은 실행·다른 task는 거절한다. 계획 준비가 싣는 문맥에도 같은 함수가 실린다.
func TestE2HTTPRuntimeGoalEvidence(t *testing.T) {
	runtime, task := e2HTTPRuntimeFixture(t, nil)
	if err := runtime.AdmitTask(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	check := runtime.goalEvidence(task.ID)
	if got := check("Broken Access Control", nil); got != "" {
		t.Fatalf("IDOR가 아닌 목표를 거절함: %s", got)
	}
	if got := check(agent.GoalClassIDOR, []int64{goalEvidenceIntent}); got == "" {
		t.Fatal("기록 없이 IDOR 목표를 받음")
	}
	runtime.task.mu.Lock()
	runtime.task.results = goalEvidenceResults([]e2proxy.HTTPObservation{goalEvidenceObs("GET", "url-book-a", "acct-a"), goalEvidenceObs("GET", "url-dashboard", "acct-a"), goalEvidenceObs("GET", "url-dashboard", "acct-b")})
	runtime.task.mu.Unlock()
	if got := check(agent.GoalClassIDOR, []int64{goalEvidenceIntent}); got != e2HTTPIDORGoalNoCrossAccount {
		t.Fatalf("객체 값 없는 두 계정 기록으로 IDOR 목표를 받음: %q", got)
	}
	runtime.task.mu.Lock()
	runtime.task.results = append(runtime.task.results, goalEvidenceResults([]e2proxy.HTTPObservation{goalEvidenceObs("GET", "url-book-a", "acct-b", "acct-a")})...)
	runtime.task.mu.Unlock()
	if got := check(agent.GoalClassIDOR, []int64{goalEvidenceIntent}); got != "" {
		t.Fatalf("교차 계정 기록이 있는데 거절함: %s", got)
	}
	if got := check(agent.GoalClassIDOR, []int64{goalEvidenceIntent + 1}); got != e2HTTPIDORGoalNoCrossAccount {
		t.Fatalf("다른 의도의 근거로 IDOR 목표를 받음: %q", got)
	}
	if got := check(agent.GoalClassIDOR, nil); got != e2HTTPIDORGoalEvidenceNoIntent {
		t.Fatalf("의도 없는 근거로 IDOR 목표를 받음: %q", got)
	}
	if got := runtime.goalEvidence("8")(agent.GoalClassIDOR, []int64{goalEvidenceIntent}); got != agent.E2HTTPIDORGoalRecordsUnavailable {
		t.Fatalf("다른 task 기록으로 받음: %q", got)
	}
	runtime.task.mu.Lock()
	runtime.task.resultsFailed = true
	runtime.task.mu.Unlock()
	if got := check(agent.GoalClassIDOR, []int64{goalEvidenceIntent}); got != agent.E2HTTPIDORGoalRecordsUnavailable {
		t.Fatalf("기록을 잃은 실행에서 받음: %q", got)
	}
}

// 계획 준비(PreparePlanning)가 돌려준 진단 Planner 문맥에 이 런타임의 근거 확인이 실린다. 실리지 않으면 agent 기본값이 IDOR를
// 늘 거절하므로, 교차 계정 기록이 있을 때 받는지로 확인한다.
func TestE2HTTPPreparePlanningCarriesGoalEvidence(t *testing.T) {
	runtime, task := e2HTTPRuntimeFixture(t, nil)
	if err := runtime.AdmitTask(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	runtime.task.mu.Lock()
	runtime.task.results = goalEvidenceResults([]e2proxy.HTTPObservation{goalEvidenceObs("GET", "url-book-a", "acct-a"), goalEvidenceObs("GET", "url-book-a", "acct-b", "acct-a")})
	runtime.task.mu.Unlock()
	planning, err := runtime.PreparePlanning(context.Background(), task)
	if err != nil {
		t.Fatal(err)
	}
	check := agent.E2HTTPGoalEvidenceFrom(planning)
	if check == nil || check(agent.GoalClassIDOR, []int64{goalEvidenceIntent}) != "" {
		t.Fatal("계획 문맥에 런타임 근거 확인이 없음")
	}
	if agent.E2HTTPGoalEvidenceFrom(context.Background()) != nil {
		t.Fatal("진단 Planner가 아닌 문맥에도 근거 확인이 실림")
	}
	if got := agent.E2HTTPGoalEvidenceFrom(agent.WithE2HTTPPlanning(context.Background()))(agent.GoalClassIDOR, []int64{goalEvidenceIntent}); got != agent.E2HTTPIDORGoalRecordsUnavailable {
		t.Fatalf("확인 함수 없는 진단 Planner 문맥이 IDOR를 받음: %q", got)
	}
}
