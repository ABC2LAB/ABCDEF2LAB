package server

import (
	"errors"
	"testing"
)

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
