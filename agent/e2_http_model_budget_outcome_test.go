package agent

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/llmpolicy"
)

// 회차의 승인 모델 예산이 다음 모델 호출을 거절해 끝난 Worker 세션은 일반 실패(e2_http_worker_failed)가 아니라 모델 예산
// 마감으로 남는다(12/2 NodeGoat: 비용 상한 뒤 Worker 9개가 일반 실패로만 보였다). 결과 불명·마감 미완료·실행 막힘·문맥 취소·
// 실행기 실패는 지금처럼 그 사유가 먼저다.
func TestE2HTTPSessionOutcomeModelBudgetLimited(t *testing.T) {
	budgetErr := fmt.Errorf("%w: %w", errors.New("first_diagnosis_model_budget_unavailable"), ErrE2HTTPModelBudgetLimited)
	active := e2proxy.ExecutionView{State: "active", AuditComplete: true}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	for _, tc := range []struct {
		name     string
		ctx      context.Context
		state    *e2HTTPToolState
		snapshot e2proxy.ExecutionView
		runErr   error
		want     error
		code     string
	}{
		{"model_budget", context.Background(), &e2HTTPToolState{lastCall: "completed"}, active, budgetErr, ErrE2HTTPModelBudgetLimited, "e2_http_model_budget_limited"},
		{"other_model_error", context.Background(), &e2HTTPToolState{lastCall: "completed"}, active, errors.New("provider failed"), ErrE2HTTPWorker, "e2_http_worker_failed"},
		// 모델 호출 시간 초과로 끝난 세션은 실패 그대로, 끝 사유만 model_timeout으로 가른다(사용자 2026-12-03).
		{"model_timeout", context.Background(), &e2HTTPToolState{lastCall: "completed"}, active, errors.Join(errors.New("provider failed"), llmpolicy.ErrOpenRouterModelTimeout), ErrE2HTTPWorker, "model_timeout"},
		{"runner_failed_before_timeout", context.Background(), &e2HTTPToolState{lastCall: "completed", runnerFailed: true}, active, llmpolicy.ErrOpenRouterModelTimeout, ErrE2HTTPWorker, "e2_http_worker_failed"},
		{"runner_failed_first", context.Background(), &e2HTTPToolState{lastCall: "completed", runnerFailed: true}, active, budgetErr, ErrE2HTTPWorker, "e2_http_worker_failed"},
		{"unknown_first", context.Background(), &e2HTTPToolState{unknown: true}, active, budgetErr, ErrE2HTTPUnknown, "e2_http_execution_result_unknown"},
		{"incomplete_first", context.Background(), &e2HTTPToolState{incomplete: true}, active, budgetErr, ErrE2HTTPIncomplete, "e2_http_execution_closure_incomplete"},
		{"blocked_first", context.Background(), &e2HTTPToolState{}, e2proxy.ExecutionView{State: "closed", AuditComplete: true}, budgetErr, ErrE2HTTPBlocked, "e2_http_execution_blocked"},
		{"cancel_first", cancelled, &e2HTTPToolState{}, active, budgetErr, context.Canceled, "cancelled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := e2HTTPSessionOutcome(tc.ctx, tc.state, tc.snapshot, tc.runErr)
			if !errors.Is(got, tc.want) || diagnosticWorkerReason(got) != tc.code {
				t.Fatalf("outcome %v (%s), want %v (%s)", got, diagnosticWorkerReason(got), tc.want, tc.code)
			}
		})
	}
}
