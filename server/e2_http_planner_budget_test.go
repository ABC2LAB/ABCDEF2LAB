package server

import (
	"context"
	"errors"
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/norma/llm"
)

// 실행 Runtime의 계획 준비가 남은 요청 수 조회를 Planner 문맥에 싣는다.
func TestE2HTTPRuntimeCarriesRequestsLeftToPlanner(t *testing.T) {
	runtime, task := e2HTTPRuntimeFixture(t, nil)
	if err := runtime.AdmitTask(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	planning, err := runtime.PreparePlanning(context.Background(), task)
	if err != nil {
		t.Fatal(err)
	}
	read := agent.E2HTTPRequestsLeftFrom(planning)
	if read == nil {
		t.Fatal("planning context omitted the request-budget reader")
	}
	if _, known := read(); known {
		t.Fatal("budget known before an E2 lease exists")
	}
	runtime.task.mu.Lock()
	runtime.task.lease = &E2HTTPRunOptions{Runner: &plannerBudgetLease{remaining: 37}}
	runtime.task.mu.Unlock()
	defer func() {
		runtime.task.mu.Lock()
		runtime.task.lease = nil
		runtime.task.mu.Unlock()
	}()
	if left, known := read(); !known || left != 37 {
		t.Fatalf("planning context request budget=%d known=%v", left, known)
	}
}

// 엔진이 E② 계획 준비 뒤 모델 호출 예산 조회를 실제 Planner 문맥에 배선한다.
func TestEngineCarriesModelCallsLeftToPlanner(t *testing.T) {
	runtime, task := e2HTTPRuntimeFixture(t, nil)
	if err := runtime.AdmitTask(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	budget := &FirstDiagnosisModelBudget{}
	budget.limits.ModelRequests = 20
	budget.usage.Requests = 8
	engine := &Engine{e2HTTP: runtime, firstModelBudget: budget}
	planning, err := engine.prepareE2HTTPPlanningContext(t.Context(), task)
	if err != nil {
		t.Fatal(err)
	}
	read := agent.E2HTTPModelCallsLeftFrom(planning)
	if read == nil {
		t.Fatal("engine planning context omitted the model-call-budget reader")
	}
	if left, known := read(); !known || left != 12 {
		t.Fatalf("planning context model calls left=%d known=%v", left, known)
	}
}

type plannerBudgetLease struct {
	E2HTTPLeaseRunner
	remaining uint64
	err       error
	onRead    func()
}

func (l *plannerBudgetLease) BudgetRemaining() (uint64, error) {
	if l.onRead != nil {
		l.onRead()
	}
	return l.remaining, l.err
}

// 남은 요청 수는 E② 실행을 잡기 전에는 모른다(작업 84). 그때 Planner 안내에서 뺀다.
func TestE2HTTPRequestsLeftWithoutLease(t *testing.T) {
	if _, ok := e2HTTPRequestsLeft(&e2HTTPRuntimeTask{})(); ok {
		t.Fatal("E② 실행 없이 남은 요청 수를 앎")
	}
	if _, ok := e2HTTPRequestsLeft(&e2HTTPRuntimeTask{lease: &E2HTTPRunOptions{}})(); ok {
		t.Fatal("Runner 없는 lease로 남은 요청 수를 앎")
	}
}

// 원격 E② lease에는 Execution이 없다. Runner에서 예산을 읽고, 런타임 잠금은 조회 전에 놓는다.
func TestE2HTTPRequestsLeftFromRunner(t *testing.T) {
	task := &e2HTTPRuntimeTask{}
	read := e2HTTPRequestsLeft(task)
	runner := &plannerBudgetLease{remaining: 122, onRead: func() {
		if !task.mu.TryLock() {
			t.Fatal("예산 조회가 런타임 잠금을 잡은 채 호출됨")
		}
		task.mu.Unlock()
	}}
	task.lease = &E2HTTPRunOptions{Runner: runner}
	if left, ok := read(); !ok || left != 122 {
		t.Fatalf("원격형 lease의 남은 요청 = %d, %v", left, ok)
	}
	runner.err = errors.New("budget unavailable")
	if left, ok := read(); ok || left != 0 {
		t.Fatalf("조회 실패 뒤 남은 요청 = %d, %v", left, ok)
	}
}

// 남은 모델 호출 수는 예약한 호출까지 뺀 값이고, 예산이 없으면 모른다(작업 84 2바퀴).
func TestFirstDiagnosisModelBudgetCallsLeft(t *testing.T) {
	var none *FirstDiagnosisModelBudget
	if _, ok := none.CallsLeft(); ok {
		t.Fatal("예산 없이 남은 모델 호출 수를 앎")
	}
	b := &FirstDiagnosisModelBudget{}
	if _, ok := b.CallsLeft(); ok {
		t.Fatal("상한 없이 남은 모델 호출 수를 앎")
	}
	b.limits.ModelRequests = 10
	b.usage.Requests = 4
	if left, ok := b.CallsLeft(); !ok || left != 6 {
		t.Fatalf("남은 모델 호출 수 틀림: %d %v", left, ok)
	}
	b.usage.Requests = 12
	if left, ok := b.CallsLeft(); !ok || left != 0 {
		t.Fatalf("넘친 사용량에서 남은 수 틀림: %d %v", left, ok)
	}

	budget, cfg := modelBudgetFixture(t, func(diagnosisprep.ModelUsage) error { return nil })
	request := llm.CompletionRequest{MaxTokens: 128, Messages: []llm.Message{llm.UserText("owned synthetic input")}}
	for remaining := uint64(1); ; remaining-- {
		call, err := budget.reserve(context.Background(), cfg, &request)
		if err != nil {
			t.Fatal(err)
		}
		if left, ok := budget.CallsLeft(); !ok || left != remaining {
			t.Fatalf("예약 중 남은 호출 수 = %d, %v; 기대 %d", left, ok, remaining)
		}
		if err := budget.settle(call, llm.Usage{InputTokens: 10, OutputTokens: 20}, nil); err != nil {
			t.Fatal(err)
		}
		if remaining == 0 {
			break
		}
	}
	if _, err := budget.reserve(context.Background(), cfg, &request); !errors.Is(err, ErrFirstDiagnosisModelBudget) {
		t.Fatalf("소진 후 모델 요청을 허용함: %v", err)
	}
	if reason, _ := budget.LimitCause(); reason != "request_limit" {
		t.Fatalf("남은 호출 수와 마감 사유 불일치: %q", reason)
	}
}
