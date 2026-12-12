package server

import (
	"context"
	"testing"

	"github.com/Autumn-27/artex/diagnosis"
	"github.com/Autumn-27/artex/e2proxy"
)

// 실행 상한 마감의 결과 마감 사유는 먼저 닿은 원인을 따른다. 대상 무응답만 target_unresponsive이고 나머지 실행 상한은
// 지금처럼 budget_limited다(2026-12-10).
func TestFirstDiagnosisClosingReason(t *testing.T) {
	for cause, want := range map[string]string{
		firstDiagnosisTargetUnresponsiveCause: diagnosis.ClosingTargetUnresponsive,
		"time_budget_reached":                 diagnosis.ClosingBudgetLimited,
		"planning_request_budget":             diagnosis.ClosingBudgetLimited,
		"":                                    diagnosis.ClosingBudgetLimited,
	} {
		if got := firstDiagnosisClosingReason(cause); got != want {
			t.Fatalf("cause=%q closing=%q want %q", cause, got, want)
		}
	}
	if firstDiagnosisTargetUnresponsiveCause != string(e2proxy.TargetUnresponsive) {
		t.Fatal("진단 로그 원인과 E② 사유 값이 달라짐")
	}
}

// 감독자는 결속한 lease의 실행 표시로만 대상 무응답 마감을 시작한다. 실행을 잡지 않았거나 다른 작업이면 false다.
func TestE2HTTPRuntimeTargetUnresponsive(t *testing.T) {
	runtime, task := e2HTTPRuntimeFixture(t, nil)
	if runtime.TargetUnresponsive(task.ID) {
		t.Fatal("작업을 받기 전 표시가 켜짐")
	}
	if err := runtime.AdmitTask(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	if runtime.TargetUnresponsive(task.ID) {
		t.Fatal("lease 없이 표시가 켜짐")
	}
	lease := &budgetLease{view: e2proxy.ExecutionView{State: "active"}}
	setLease := func(options *E2HTTPRunOptions) {
		runtime.task.mu.Lock()
		runtime.task.lease = options
		runtime.task.mu.Unlock()
	}
	setLease(&E2HTTPRunOptions{Runner: lease})
	// 시험용 lease는 fixture 정리(작업 닫기) 전에 뗀다.
	t.Cleanup(func() { setLease(nil) })
	if runtime.TargetUnresponsive(task.ID) {
		t.Fatal("실행이 멈추지 않았는데 표시가 켜짐")
	}
	lease.view.TargetUnresponsive = true
	if !runtime.TargetUnresponsive(task.ID) || runtime.TargetUnresponsive("other-task") {
		t.Fatal("결속한 작업의 실행 표시만 읽어야 함")
	}
}
