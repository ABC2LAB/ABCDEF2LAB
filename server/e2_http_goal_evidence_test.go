package server

import (
	"context"
	"net/http"
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
)

func goalEvidenceObs(method, path, account string) e2proxy.HTTPObservation {
	return e2proxy.HTTPObservation{Method: method, RequestPath: path, RequestAccountRef: account, ForwardAttempted: true, ResponseComplete: true, StatusCode: http.StatusOK}
}

func goalEvidenceResults(calls ...[]e2proxy.HTTPObservation) []e2runner.TrustedResult {
	var out []e2runner.TrustedResult
	for _, obs := range calls {
		out = append(out, e2runner.TrustedResult{Call: e2proxy.CallResult{Observations: obs}})
	}
	return out
}

// IDOR 목표 근거(사용자 결정 2026-12-03): 같은 메서드·같은 객체 URL(질의 없는 요청 경로)을 서로 다른 시험 계정 세션으로 보내
// 응답을 끝까지 받은 짝이 있어야 한다. 한 계정만, 다른 경로, 질의로 고른 객체, 로그인 요청, 보내지 못했거나 응답이 끊긴
// 요청은 근거가 아니다.
func TestIDORCrossAccountRequests(t *testing.T) {
	login := goalEvidenceObs("POST", "/users/v1/login", "acct-b")
	login.LoginAttempt = &e2proxy.LoginAttemptObservation{Account: "tester-b", Outcome: "succeeded"}
	notSent := goalEvidenceObs("GET", "/books/v1/title-a", "acct-b")
	notSent.ForwardAttempted = false
	cut := goalEvidenceObs("GET", "/books/v1/title-a", "acct-b")
	cut.ResponseComplete = false
	noStatus := goalEvidenceObs("GET", "/books/v1/title-a", "acct-b")
	noStatus.StatusCode = 0
	for _, tc := range []struct {
		name string
		obs  [][]e2proxy.HTTPObservation
		want bool
	}{
		{"two accounts same object across calls", [][]e2proxy.HTTPObservation{{goalEvidenceObs("GET", "/books/v1/title-a", "acct-a")}, {goalEvidenceObs("GET", "/books/v1/title-a", "acct-b")}}, true},
		{"two accounts same object in one call", [][]e2proxy.HTTPObservation{{goalEvidenceObs("GET", "/users/v1/name1", "acct-a"), goalEvidenceObs("GET", "/users/v1/name1", "acct-b")}}, true},
		{"denied response still counts as a request", [][]e2proxy.HTTPObservation{{goalEvidenceObs("GET", "/books/v1/title-a", "acct-a"), func() e2proxy.HTTPObservation {
			o := goalEvidenceObs("GET", "/books/v1/title-a", "acct-b")
			o.StatusCode = http.StatusForbidden
			return o
		}()}}, true},
		{"one account twice", [][]e2proxy.HTTPObservation{{goalEvidenceObs("GET", "/books/v1/title-a", "acct-a"), goalEvidenceObs("GET", "/books/v1/title-a", "acct-a")}}, false},
		{"different objects", [][]e2proxy.HTTPObservation{{goalEvidenceObs("GET", "/books/v1/title-a", "acct-a"), goalEvidenceObs("GET", "/books/v1/title-b", "acct-b")}}, false},
		{"different methods", [][]e2proxy.HTTPObservation{{goalEvidenceObs("GET", "/books/v1/title-a", "acct-a"), goalEvidenceObs("DELETE", "/books/v1/title-a", "acct-b")}}, false},
		{"unknown account", [][]e2proxy.HTTPObservation{{goalEvidenceObs("GET", "/books/v1/title-a", "acct-a"), goalEvidenceObs("GET", "/books/v1/title-a", "")}}, false},
		{"query-selected object has no path", [][]e2proxy.HTTPObservation{{goalEvidenceObs("GET", "", "acct-a"), goalEvidenceObs("GET", "", "acct-b")}}, false},
		{"login request", [][]e2proxy.HTTPObservation{{goalEvidenceObs("POST", "/users/v1/login", "acct-a"), login}}, false},
		{"not sent", [][]e2proxy.HTTPObservation{{goalEvidenceObs("GET", "/books/v1/title-a", "acct-a"), notSent}}, false},
		{"response cut", [][]e2proxy.HTTPObservation{{goalEvidenceObs("GET", "/books/v1/title-a", "acct-a"), cut}}, false},
		{"no status", [][]e2proxy.HTTPObservation{{goalEvidenceObs("GET", "/books/v1/title-a", "acct-a"), noStatus}}, false},
		{"no records", nil, false},
	} {
		if got := idorCrossAccountRequests(goalEvidenceResults(tc.obs...)); got != tc.want {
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
	if got := check("Broken Access Control"); got != "" {
		t.Fatalf("IDOR가 아닌 목표를 거절함: %s", got)
	}
	if got := check(agent.GoalClassIDOR); got == "" {
		t.Fatal("기록 없이 IDOR 목표를 받음")
	}
	runtime.task.mu.Lock()
	runtime.task.results = goalEvidenceResults([]e2proxy.HTTPObservation{goalEvidenceObs("GET", "/books/v1/title-a", "acct-a")})
	runtime.task.mu.Unlock()
	if got := check(agent.GoalClassIDOR); got == "" {
		t.Fatal("한 계정 기록으로 IDOR 목표를 받음")
	}
	runtime.task.mu.Lock()
	runtime.task.results = append(runtime.task.results, goalEvidenceResults([]e2proxy.HTTPObservation{goalEvidenceObs("GET", "/books/v1/title-a", "acct-b")})...)
	runtime.task.mu.Unlock()
	if got := check(agent.GoalClassIDOR); got != "" {
		t.Fatalf("교차 계정 기록이 있는데 거절함: %s", got)
	}
	if got := runtime.goalEvidence("8")(agent.GoalClassIDOR); got != agent.E2HTTPIDORGoalRecordsUnavailable {
		t.Fatalf("다른 task 기록으로 받음: %q", got)
	}
	runtime.task.mu.Lock()
	runtime.task.resultsFailed = true
	runtime.task.mu.Unlock()
	if got := check(agent.GoalClassIDOR); got != agent.E2HTTPIDORGoalRecordsUnavailable {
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
	runtime.task.results = goalEvidenceResults([]e2proxy.HTTPObservation{goalEvidenceObs("GET", "/books/v1/title-a", "acct-a"), goalEvidenceObs("GET", "/books/v1/title-a", "acct-b")})
	runtime.task.mu.Unlock()
	planning, err := runtime.PreparePlanning(context.Background(), task)
	if err != nil {
		t.Fatal(err)
	}
	check := agent.E2HTTPGoalEvidenceFrom(planning)
	if check == nil || check(agent.GoalClassIDOR) != "" {
		t.Fatal("계획 문맥에 런타임 근거 확인이 없음")
	}
	if agent.E2HTTPGoalEvidenceFrom(context.Background()) != nil {
		t.Fatal("진단 Planner가 아닌 문맥에도 근거 확인이 실림")
	}
	if got := agent.E2HTTPGoalEvidenceFrom(agent.WithE2HTTPPlanning(context.Background()))(agent.GoalClassIDOR); got != agent.E2HTTPIDORGoalRecordsUnavailable {
		t.Fatalf("확인 함수 없는 진단 Planner 문맥이 IDOR를 받음: %q", got)
	}
}
