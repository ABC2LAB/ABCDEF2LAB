package server

import (
	"context"
	"net/netip"
	"reflect"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/transmit"
	"github.com/Autumn-27/artex/transmit/budget"
)

// 준비된 계획 문맥의 훅은 이 실행이 실제 집행하는 제외 경로와 모델 메서드를 읽는다. 실행을 잡기 전에는 빈 목록이다.
func TestE2HTTPRuntimeCarriesExcludedPathsToPlanner(t *testing.T) {
	runtime, task := e2HTTPRuntimeFixture(t, nil)
	if err := runtime.AdmitTask(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	planning, err := runtime.PreparePlanning(t.Context(), task)
	if err != nil {
		t.Fatal(err)
	}
	read := agent.E2HTTPExcludedPathsFrom(planning)
	if read == nil || len(read()) != 0 {
		t.Fatal("planning context lacked the initial excluded-path reader")
	}
	methods := agent.E2HTTPModelMethodsFrom(planning)
	if methods == nil || len(methods()) != 0 {
		t.Fatal("planning context lacked the initial model-method reader")
	}
	now := time.Now()
	ledger, err := budget.New(budget.Limits{MaxApprovals: 1, MaxRequestsPerApproval: 10})
	if err != nil {
		t.Fatal(err)
	}
	key := budget.Key{TaskRef: task.ID, BudgetRef: "fixture-budget"}
	binding := budget.Binding{PolicyRef: "fixture-policy", ResetRef: "fixture-reset"}
	if err := ledger.Register(budget.Grant{Key: key, Binding: binding, MaxRequests: 10,
		ValidFrom: now.Add(-time.Minute), ValidUntil: now.Add(time.Hour)}, now); err != nil {
		t.Fatal(err)
	}
	want := []string{"/api/users/*/password", "/admin"}
	execution, err := e2proxy.NewExecution(t.Context(), e2proxy.Config{
		ApprovalMode: e2proxy.ApprovalPreauthorizedScope,
		Scope: transmit.Scope{TaskRef: task.ID, RunRef: "fixture-run", CaseRef: "fixture-case",
			ResetRef: "fixture-reset", PolicyRef: "fixture-policy"},
		IntentID: 1, OwnerRef: "ARTEX", PolicyRevision: "fixture-revision",
		AccountRef: "anonymous", SessionRef: "anonymous-session", ExpiresAt: now.Add(time.Hour),
		Rules: []e2proxy.Rule{{Ref: "read", Origin: "http://127.0.0.1:18080", ConnectIP: netip.MustParseAddr("127.0.0.1"),
			PathPrefix: "/", PathScopeRef: "read", Methods: []string{"GET"}}},
		ExcludedPaths: want, Budget: transmit.CumulativeBudget{Ledger: ledger, Key: key, Binding: binding},
		Recorder: &authEventCounter{},
		Limits: e2proxy.Limits{MaxAttempts: 10, MaxCalls: 10, MaxConcurrent: 1, MaxBodyBytes: 4096,
			RequestTimeout: time.Second, CallTimeout: time.Minute, MaxDenials: 10, MaxTransient: 10, MaxUnknown: 10},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = execution.Stop(context.Background()) })
	runtime.task.mu.Lock()
	runtime.task.lease = &E2HTTPRunOptions{Execution: execution}
	runtime.task.mu.Unlock()
	if got := read(); !reflect.DeepEqual(got, want) {
		t.Fatalf("planner excluded paths=%v, want=%v", got, want)
	}
	read()[0] = "/changed"
	if got := read(); !reflect.DeepEqual(got, want) {
		t.Fatalf("planner excluded paths were not copied: %v", got)
	}
	if got := methods(); !reflect.DeepEqual(got, []string{"GET"}) {
		t.Fatalf("planner approved methods=%v, want GET", got)
	}
}

// 계획 문맥의 운영자 제외 경로 목록은 E② 실행을 잡기 전에는 비어 있다(작업 84). 그때 시험 범위 목표는 지금처럼 모든
// endpoint 자산을 센다.
func TestE2HTTPExcludedPathsWithoutLease(t *testing.T) {
	if got := e2HTTPExcludedPaths(&e2HTTPRuntimeTask{})(); len(got) != 0 {
		t.Fatalf("E② 실행 없이 제외 경로를 줌: %v", got)
	}
	if got := e2HTTPExcludedPaths(&e2HTTPRuntimeTask{lease: &E2HTTPRunOptions{}})(); len(got) != 0 {
		t.Fatalf("실행 없는 lease로 제외 경로를 줌: %v", got)
	}
	if got := e2HTTPModelMethods(&e2HTTPRuntimeTask{})(); len(got) != 0 {
		t.Fatalf("E② 실행 없이 승인 메서드를 줌: %v", got)
	}
	if got := e2HTTPModelMethods(&e2HTTPRuntimeTask{lease: &E2HTTPRunOptions{}})(); len(got) != 0 {
		t.Fatalf("실행 없는 lease로 승인 메서드를 줌: %v", got)
	}
}
