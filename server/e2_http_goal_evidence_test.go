package server

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
)

// goalEvidenceObs는 E② 관찰 하나다. url은 실제 URL 대신 쓰는 digest 자리, owners는 E②가 실은 URL 값의 다른 계정 판이다. 시도
// 판(AttemptRef)은 칸 값으로 만든다: 실제 관찰은 시도마다 다르고, CrossAccountObjectRequests는 같은 호출·시도·경로의 짝을 하나로 센다.
func goalEvidenceObs(method, url, account string, owners ...string) e2proxy.HTTPObservation {
	return e2proxy.HTTPObservation{Method: method, RequestURLDigest: url, RequestAccountRef: account, URLValueAccountRefs: owners, ForwardAttempted: true, ResponseComplete: true, StatusCode: http.StatusOK,
		AttemptRef: strings.Join(append([]string{method, url, account}, owners...), "|")}
}

// goalEvidenceAnon은 세션 없이 보낸 요청 관찰이다(인증 헤더 없음·계정 판 없음).
func goalEvidenceAnon(method, url string, status int) e2proxy.HTTPObservation {
	return e2proxy.HTTPObservation{Method: method, RequestURLDigest: url, RequestAuthContext: "none", ForwardAttempted: true, ResponseComplete: true, StatusCode: status}
}

func goalEvidenceResults(calls ...[]e2proxy.HTTPObservation) []e2runner.TrustedResult {
	var out []e2runner.TrustedResult
	for _, obs := range calls {
		out = append(out, e2runner.TrustedResult{Call: e2proxy.CallResult{Observations: obs}})
	}
	return out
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
	status := func(o e2proxy.HTTPObservation, code int) e2proxy.HTTPObservation {
		return with(o, func(o *e2proxy.HTTPObservation) { o.StatusCode = code })
	}
	for _, tc := range []struct {
		name string
		obs  [][]e2proxy.HTTPObservation
		want bool
	}{
		{"VAmPI shape: B on A's book, A too, across calls", [][]e2proxy.HTTPObservation{{goalEvidenceObs("GET", book, "acct-a")}, {goalEvidenceObs("GET", book, "acct-b", "acct-a")}}, true},
		{"A requests after B", [][]e2proxy.HTTPObservation{{goalEvidenceObs("GET", book, "acct-b", "acct-a"), goalEvidenceObs("GET", book, "acct-a")}}, true},
		// 두 응답 모두 2xx만 짝이다(사용자 2026-12-04).
		{"crAPI shape: 405 and 405", [][]e2proxy.HTTPObservation{{status(goalEvidenceObs("POST", book, "acct-a"), 405), status(goalEvidenceObs("POST", book, "acct-b", "acct-a"), 405)}}, false},
		{"A 2xx, B 403", [][]e2proxy.HTTPObservation{{goalEvidenceObs("GET", book, "acct-a"), status(goalEvidenceObs("GET", book, "acct-b", "acct-a"), http.StatusForbidden)}}, false},
		{"A 404, B 2xx", [][]e2proxy.HTTPObservation{{status(goalEvidenceObs("GET", book, "acct-a"), http.StatusNotFound), goalEvidenceObs("GET", book, "acct-b", "acct-a")}}, false},
		{"both redirected", [][]e2proxy.HTTPObservation{{status(goalEvidenceObs("GET", book, "acct-a"), http.StatusFound), status(goalEvidenceObs("GET", book, "acct-b", "acct-a"), http.StatusFound)}}, false},
		{"both 204", [][]e2proxy.HTTPObservation{{status(goalEvidenceObs("GET", book, "acct-a"), http.StatusNoContent), status(goalEvidenceObs("GET", book, "acct-b", "acct-a"), http.StatusNoContent)}}, true},
		// 회차 안 어디에든 200·200 짝이 있으면 닫힌다(목표·의도별로 묶지 않음). 다른 URL의 405 짝이 같이 있어도 같다.
		{"run has a 200 pair besides a 405 pair", [][]e2proxy.HTTPObservation{
			{status(goalEvidenceObs("POST", "url-report", "acct-a"), 405), status(goalEvidenceObs("POST", "url-report", "acct-b", "acct-a"), 405)},
			{goalEvidenceObs("GET", "url-unrelated", "acct-a")},
			{goalEvidenceObs("GET", book, "acct-a")},
			{goalEvidenceObs("GET", book, "acct-b", "acct-a")}}, true},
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
		if got := idorCrossAccountRequests(goalEvidenceResults(tc.obs...)); got != tc.want {
			t.Errorf("%s: got %v want %v", tc.name, got, tc.want)
		}
	}
}

// 런타임 연결: 진단 Planner 문맥의 근거 확인은 이 task의 Worker 신뢰 결과만 읽고, IDOR·접근통제가 아닌 목표는 묻지 않으며,
// 기록을 잃은 실행·다른 task는 거절한다. 계획 준비가 싣는 문맥에도 같은 함수가 실린다.
func TestE2HTTPRuntimeGoalEvidence(t *testing.T) {
	runtime, task := e2HTTPRuntimeFixture(t, func(o *E2HTTPRuntimeOptions) {
		o.Accounts = []E2HTTPPlannerAccountBinding{{Label: "tester-a", Role: "member", Ref: "acct-a"}, {Label: "tester-b", Role: "member", Ref: "acct-b"}}
	})
	if err := runtime.AdmitTask(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	check := runtime.goalEvidence(task.ID)
	for _, class := range []string{agent.GoalClassOtherTypes, agent.GoalClassSessionConfig, ""} {
		if got := check(class); got != "" {
			t.Fatalf("인가 목표가 아닌 %q를 거절함: %s", class, got)
		}
	}
	if got := check(agent.GoalClassIDOR); got != e2HTTPIDORGoalNoCrossAccount {
		t.Fatalf("기록 없이 IDOR 목표를 받음: %q", got)
	}
	if got := check(agent.GoalClassAccessControl); got != e2HTTPAccessControlGoalNoContrast {
		t.Fatalf("기록 없이 접근통제 목표를 받음: %q", got)
	}
	add := func(obs ...e2proxy.HTTPObservation) {
		runtime.task.mu.Lock()
		runtime.task.results = append(runtime.task.results, goalEvidenceResults(obs)...)
		runtime.task.mu.Unlock()
	}
	add(goalEvidenceObs("GET", "url-book-a", "acct-a"), goalEvidenceObs("GET", "url-dashboard", "acct-a"), goalEvidenceObs("GET", "url-dashboard", "acct-b"))
	if got := check(agent.GoalClassIDOR); got != e2HTTPIDORGoalNoCrossAccount {
		t.Fatalf("객체 값 없는 두 계정 기록으로 IDOR 목표를 받음: %q", got)
	}
	add(goalEvidenceObs("GET", "url-book-a", "acct-b", "acct-a"))
	if got := check(agent.GoalClassIDOR); got != e2HTTPIDORGoalNoSessionless {
		t.Fatalf("세션 없는 대조 없이 IDOR 목표를 받음: %q", got)
	}
	// 12/11 gemma4 VAmPI 모양: 세션 없는 조회도 같은 200(공개) — 접근통제·IDOR 둘 다 근거가 아니다.
	add(goalEvidenceAnon("GET", "url-book-a", http.StatusOK))
	if got := check(agent.GoalClassIDOR); got != e2HTTPIDORGoalNoSessionless {
		t.Fatalf("세션 없이 열리는 객체로 IDOR 목표를 받음: %q", got)
	}
	if got := check(agent.GoalClassAccessControl); got != e2HTTPAccessControlGoalNoContrast {
		t.Fatalf("세션 없이 열리는 조회로 접근통제 목표를 받음: %q", got)
	}
	add(goalEvidenceObs("GET", "url-book-b", "acct-a", "acct-b"), goalEvidenceObs("GET", "url-book-b", "acct-b"), goalEvidenceAnon("GET", "url-book-b", http.StatusUnauthorized))
	if got := check(agent.GoalClassIDOR); got != "" {
		t.Fatalf("교차 계정 짝과 세션 없는 막힘이 있는데 IDOR 목표를 거절함: %s", got)
	}
	if got := check(agent.GoalClassAccessControl); got != "" {
		t.Fatalf("회원 세션 200과 세션 없는 401이 있는데 접근통제 목표를 거절함: %s", got)
	}
	if got := runtime.goalEvidence("8")(agent.GoalClassIDOR); got != agent.E2HTTPIDORGoalRecordsUnavailable {
		t.Fatalf("다른 task 기록으로 받음: %q", got)
	}
	if got := runtime.goalEvidence("8")(agent.GoalClassAccessControl); got != agent.E2HTTPAccessControlGoalRecordsUnavailable {
		t.Fatalf("다른 task 기록으로 접근통제 목표를 받음: %q", got)
	}
	runtime.task.mu.Lock()
	runtime.task.resultsFailed = true
	runtime.task.mu.Unlock()
	if got := check(agent.GoalClassIDOR); got != agent.E2HTTPIDORGoalRecordsUnavailable {
		t.Fatalf("기록을 잃은 실행에서 받음: %q", got)
	}
	if got := check(agent.GoalClassAccessControl); got != agent.E2HTTPAccessControlGoalRecordsUnavailable {
		t.Fatalf("기록을 잃은 실행에서 접근통제 목표를 받음: %q", got)
	}
}

// 접근통제 목표의 세션 쪽은 admin이 아닌 결속 계정만 센다(진술 없음은 admin이 아님으로 본다). 결속 계정이 없거나 모두
// admin이면 늘 거절한다.
func TestE2HTTPRuntimeAccessControlAccountRoles(t *testing.T) {
	contrast := []e2proxy.HTTPObservation{goalEvidenceObs("GET", "url-users", "acct-a"), goalEvidenceAnon("GET", "url-users", http.StatusUnauthorized)}
	for _, tc := range []struct {
		name     string
		accounts []E2HTTPPlannerAccountBinding
		want     string
	}{
		{"member", []E2HTTPPlannerAccountBinding{{Label: "tester-a", Role: "member", Ref: "acct-a"}}, ""},
		{"role not stated", []E2HTTPPlannerAccountBinding{{Label: "tester-a", Ref: "acct-a"}}, ""},
		{"role reconfirm required", []E2HTTPPlannerAccountBinding{{Label: "tester-a", RoleReconfirmRequired: true, Ref: "acct-a"}}, ""},
		{"admin", []E2HTTPPlannerAccountBinding{{Label: "tester-a", Role: "admin", Ref: "acct-a"}}, e2HTTPAccessControlGoalNoContrast},
		{"member is another account", []E2HTTPPlannerAccountBinding{{Label: "tester-a", Role: "admin", Ref: "acct-a"}, {Label: "tester-b", Role: "member", Ref: "acct-b"}}, e2HTTPAccessControlGoalNoContrast},
		{"account without ref", []E2HTTPPlannerAccountBinding{{Label: "tester-a", Role: "member"}}, e2HTTPAccessControlGoalNoContrast},
		{"no accounts", nil, e2HTTPAccessControlGoalNoContrast},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runtime, task := e2HTTPRuntimeFixture(t, func(o *E2HTTPRuntimeOptions) { o.Accounts = tc.accounts })
			if err := runtime.AdmitTask(context.Background(), task); err != nil {
				t.Fatal(err)
			}
			runtime.task.mu.Lock()
			runtime.task.results = goalEvidenceResults(contrast)
			runtime.task.mu.Unlock()
			if got := runtime.goalEvidence(task.ID)(agent.GoalClassAccessControl); got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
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
	runtime.task.results = goalEvidenceResults([]e2proxy.HTTPObservation{goalEvidenceObs("GET", "url-book-a", "acct-a"), goalEvidenceObs("GET", "url-book-a", "acct-b", "acct-a"), goalEvidenceAnon("GET", "url-book-a", http.StatusForbidden)})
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
	if got := agent.E2HTTPGoalEvidenceFrom(agent.WithE2HTTPPlanning(context.Background()))(agent.GoalClassAccessControl); got != agent.E2HTTPAccessControlGoalRecordsUnavailable {
		t.Fatalf("확인 함수 없는 진단 Planner 문맥이 접근통제 목표를 받음: %q", got)
	}
	if got := agent.E2HTTPGoalEvidenceFrom(agent.WithE2HTTPPlanning(context.Background()))(agent.GoalClassOtherTypes); got != "" {
		t.Fatalf("확인 함수 없는 진단 Planner 문맥이 인가 목표가 아닌 목표를 거절함: %q", got)
	}
	if got := agent.E2HTTPGoalEvidenceFrom(agent.WithE2HTTPPlanning(context.Background()))(agent.GoalClassIDOR); got != agent.E2HTTPIDORGoalRecordsUnavailable {
		t.Fatalf("확인 함수 없는 진단 Planner 문맥이 IDOR를 받음: %q", got)
	}
}

// 거절 문장은 E② 값 주인 규칙 두 가지(직접 가입 계정 = 세션 없음, 앞서 URL에 넣은 값)를 알린다. 모르면 모델이 같은 모양으로
// 거절을 되풀이한다(12/9 흐름 확인 체인 NodeGoat 거절 10번).
func TestIDORGoalRefusalStatesValueOwnerRules(t *testing.T) {
	for _, want := range []string{"has no registered account reference", "never count as evidence, even if a registered account sees them later", "first exact request (method and URL)", "or repeats of that request"} {
		if !strings.Contains(e2HTTPIDORGoalNoCrossAccount, want) {
			t.Fatalf("refusal misses %q: %q", want, e2HTTPIDORGoalNoCrossAccount)
		}
	}
}
