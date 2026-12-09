package server

import (
	"context"
	"errors"
	"github.com/Autumn-27/artex/llmpolicy"
	"time"

	"github.com/Autumn-27/artex/internal/diagnosticlog"
)

const diagnosisLogQueryTimeout = 2 * time.Second

// 원문 오류 대신 호출 지점과 문맥에서 확인한 고정 사유만 기록한다.
func diagnosisLogOutcome(ctx context.Context, err error, fallback string) (string, string) {
	if err == nil {
		return "succeeded", ""
	}
	// 보내기 전 검사가 막은 모델 요청이나 그 검사가 끊은 회차는 사용자 중지가 아니다(초안 사유와 같게).
	if errors.Is(err, ErrModelInputProtectedValue) || ctx != nil && errors.Is(context.Cause(ctx), ErrModelInputProtectedValue) {
		if errors.Is(err, context.Canceled) || ctx != nil && ctx.Err() != nil {
			return "cancelled", ModelInputProtectedValueReason
		}
		return "failed", ModelInputProtectedValueReason
	}
	if errors.Is(err, context.DeadlineExceeded) || ctx != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "timeout", "timeout"
	}
	if errors.Is(err, context.Canceled) || ctx != nil && errors.Is(ctx.Err(), context.Canceled) {
		// 대상 승인이 철회·만료되어 회차를 멈춘 경우는 운영자 중지가 아니다(초안 사유 target_ended와 같게, D2). 감독자는 실행
		// 문맥과 감독자 문맥 둘에서 원인을 본다(targetEndedStopError).
		if errors.Is(err, ErrFirstDiagnosisTargetEnded) || ctx != nil && errors.Is(context.Cause(ctx), ErrFirstDiagnosisTargetEnded) {
			return "cancelled", targetEndedReason
		}
		return "cancelled", "user_cancelled"
	}
	if err != nil {
		return "failed", fallback
	}
	return "succeeded", ""
}

// targetEndedReason은 대상 승인 철회·만료로 멈춘 회차의 진단 로그 사유다(초안 reason_code와 같은 값).
const targetEndedReason = "target_ended"

// targetEndedStopError는 진단 로그에 싣는 오류에 대상 종료 원인을 붙인다. 실행 문맥(runCtx)과 감독자 문맥(supervisorCtx) 중
// 하나라도 원인이 ErrFirstDiagnosisTargetEnded면 붙인다(회차 문맥이 자식을 차례로 끊는 사이 감독자가 먼저 끝날 수 있다,
// protectedRunStopError와 같은 까닭). 실행 결과로 돌려주는 오류는 바꾸지 않는다(초안 사유는 URL 실행기가 이미 붙인다).
func targetEndedStopError(runCtx, supervisorCtx context.Context, err error) error {
	if err == nil || errors.Is(err, ErrFirstDiagnosisTargetEnded) {
		return err
	}
	for _, ctx := range []context.Context{runCtx, supervisorCtx} {
		if ctx != nil && errors.Is(context.Cause(ctx), ErrFirstDiagnosisTargetEnded) {
			return errors.Join(ErrFirstDiagnosisTargetEnded, err)
		}
	}
	return err
}

func diagnosisStage(ctx context.Context, task int64, stage string, err error, fallback string, started time.Time) {
	status, reason := diagnosisLogOutcome(ctx, err, fallback)
	_ = diagnosticlog.Emit(ctx, diagnosticlog.Event{Component: "supervisor", Event: "stage_finished", TaskID: task, Stage: stage, Status: status, ReasonCode: reason, DurationMS: time.Since(started).Milliseconds()})
}

// 의도 high-water 조회는 진단 기록 또는 E② 멈춤 판정이 필요한 라운드에서만 수행한다. 읽지 못하면 멈춤 판정을 건너뛴다.
func (s *FirstDiagnosisSupervisor) plannerLogStart(ctx context.Context, task *Task) (int64, bool) {
	return s.server.engine.plannerLogStart(ctx, task)
}
func (e *Engine) plannerLogStart(ctx context.Context, task *Task) (int64, bool) {
	sink := diagnosticlog.From(ctx)
	if sink == nil && e.e2HTTP == nil {
		return 0, false
	}
	if sink != nil {
		_ = diagnosticlog.Emit(ctx, diagnosticlog.Event{Component: "planner", Event: "planner_started", TaskID: mustFirstDiagnosisTaskNumber(task.ID), Stage: "planning", Status: "started"})
	}
	call, cancel := context.WithTimeout(ctx, diagnosisLogQueryTimeout)
	defer cancel()
	var last int64
	err := e.m.pg.QueryRowContext(call, "SELECT COALESCE(max(id),0) FROM exploration_nodes WHERE exploration_id=$1 AND kind='intent'", task.ExpID).Scan(&last)
	if err != nil && sink != nil {
		_ = diagnosticlog.Emit(ctx, diagnosticlog.Event{Component: "planner", Event: "stage_finished", TaskID: mustFirstDiagnosisTaskNumber(task.ID), Stage: "planning", Status: "incomplete", ReasonCode: "intent_storage_failed"})
	}
	return last, err == nil
}

// plannerLogFinish는 기록과 함께 이번 라운드가 새 의도를 냈는지도 돌려준다. 기록이 꺼진 진단 회차에서도
// 같은 작업의 의도 high-water를 읽어 멈춤 판정이 생산한 라운드를 빈 라운드로 오인하지 않게 한다.
func (e *Engine) plannerLogFinish(ctx context.Context, task *Task, last int64, observed bool, operationErr error, started time.Time) (count int, counted bool) {
	// 마감 판정이 읽는 계획 결과다. 진단 기록이 없는 경로에서도 남긴다.
	e.e2HTTP.recordPlanResult(task.ID, operationErr == nil)
	sink := diagnosticlog.From(ctx)
	if sink == nil && e.e2HTTP == nil {
		return 0, false
	}
	var event diagnosticlog.Event
	if sink != nil {
		status, reason := diagnosisLogOutcome(ctx, operationErr, "planner_failed")
		event = diagnosticlog.Event{Component: "planner", Event: "planner_finished", TaskID: mustFirstDiagnosisTaskNumber(task.ID), Stage: "planning", Status: status, ReasonCode: reason, DurationMS: time.Since(started).Milliseconds()}
	}
	if observed {
		call, cancel := context.WithTimeout(context.WithoutCancel(ctx), diagnosisLogQueryTimeout)
		defer cancel()
		err := e.m.pg.QueryRowContext(call, "SELECT count(*) FROM exploration_nodes WHERE exploration_id=$1 AND kind='intent' AND id>$2", task.ExpID, last).Scan(&count)
		counted = err == nil
		if sink != nil {
			if counted {
				event.Count, event.CountKnown = count, true
			} else {
				event.Status, event.ReasonCode = "incomplete", "intent_storage_failed"
			}
		}
	} else if sink != nil {
		event.Status, event.ReasonCode = "incomplete", "intent_storage_failed"
	}
	if sink != nil {
		_ = diagnosticlog.Emit(ctx, event)
	}
	return count, counted
}

func diagnosisLogStage(stage string) string {
	switch stage {
	case "admission", "quiescence", "execution", "fence", "drain":
		return stage
	case "task", "intent-binding":
		return "task_binding"
	case "e2-policy":
		return "e2_policy"
	case "model":
		return "model_profile"
	case "registered-result":
		return "result_storage"
	case "audit-close":
		return "audit_close"
	case "user-stop":
		return "shutdown"
	case "e3-confirmation":
		return "e3_confirmation"
	default:
		return "execution"
	}
}
func diagnosisLogStageReason(stage string) string {
	switch stage {
	case "task", "quiescence", "intent-binding":
		return "task_binding_failed"
	case "e2-policy":
		return "e2_policy_failed"
	case "model":
		return "model_profile_invalid"
	case "drain", "user-stop":
		return "drain_failed"
	case "audit-close":
		return "audit_failed"
	case "registered-result":
		return "result_storage_failed"
	default:
		return "execution_failed"
	}
}

// 감독자 검사의 실패 사유 코드다. 일반 HTTP 마감 판정(generalCompletion)과 실행 감시가 어느 검사에서 멈췄는지 진단 로그의
// 실패 행(stage_finished·run_finished·run_summary)에 단계의 일반 사유 대신 남는다. 값은 진단 로그 어휘에 있어야 한다.
const (
	reasonClosureWorkflowFailed          = "closure_workflow_failed"
	reasonClosureWorkflowNotReady        = "closure_workflow_not_ready"
	reasonClosureIntentReadFailed        = "closure_intent_read_failed"
	reasonClosureCallsWithoutIntents     = "closure_calls_without_intents"
	reasonClosureExecutionMissing        = "closure_execution_missing"
	reasonClosureCallsMissing            = "closure_calls_missing"
	reasonClosureResultsUnavailable      = "closure_results_unavailable"
	reasonClosureResultNotClosed         = "closure_result_not_closed"
	reasonClosureToolOutcomeInvalid      = "closure_tool_outcome_invalid"
	reasonClosureResultMismatch          = "closure_result_mismatch"
	reasonClosureUntrustedIntentMismatch = "closure_untrusted_intent_mismatch"
	reasonClosureProgramCallOpen         = "closure_program_call_open"
	reasonClosureCallMismatch            = "closure_call_mismatch"
	reasonClosureUnknownIntentMismatch   = "closure_unknown_intent_mismatch"
	reasonClosurePolicyLimitedUnmatched  = "closure_policy_limited_unmatched"
	reasonClosureIntentStateInvalid      = "closure_intent_state_invalid"
	reasonClosureCallCountMismatch       = "closure_call_count_mismatch"
	reasonClosureNotReady                = "closure_not_ready_after_drain"
	reasonEngineTaskFailed               = "engine_task_failed"
	// reasonEnginePaused는 회차 도중 운영자 밖 엔진 일시정지로 끝난 실행이다(운영자 중지와 따로 센다).
	reasonEnginePaused = "engine_paused"
)

// recordFirstDiagnosisFailure는 계획 준비가 분류한 실패 사유를 작업에 남긴다. 엔진·목표 분해가 작업을 실패로 표시하기 직전에
// 부르고, 감독자가 실행 실패 사유로 실행 상태(reason_code)까지 싣는다(B1, NodeGoat 회차 발견 2). 사유가 없으면 남기지 않는다.
func (t *Task) recordFirstDiagnosisFailure(err error) {
	if reason, ok := diagnosisCheckReason(err); ok {
		t.firstDiagnosisFailureReason.Store(&reason)
	}
}

// firstDiagnosisFailure는 엔진이 작업을 실패로 표시하며 남긴 고정 사유다. 없으면 일반 엔진 실패 사유다.
func (t *Task) firstDiagnosisFailure() string {
	if reason := t.firstDiagnosisFailureReason.Load(); reason != nil && *reason != "" {
		return *reason
	}
	return reasonEngineTaskFailed
}

// diagnosisFailureReason은 실패 행의 사유 코드다. 감독자의 검사가 사유를 실었으면 그 코드를, 아니면 단계의 일반 사유를 쓴다.
func diagnosisFailureReason(stage string, err error) string {
	if reason, ok := diagnosisCheckReason(err); ok {
		return reason
	}
	return diagnosisLogStageReason(stage)
}

// 마감 호출자가 별도 문맥을 쓰더라도 같은 첫 진단의 관측기만 보존한다.
func diagnosisLogContext(ctx, parent context.Context) context.Context {
	if ctx != nil && diagnosticlog.From(ctx) == nil && diagnosticlog.From(parent) != nil {
		return diagnosticlog.With(ctx, diagnosticlog.From(parent))
	}
	return ctx
}

// budgetCause는 budget_limited로 마감한 실행에서 먼저 닿은 상한의 사유다. 정상 마감(succeeded)의 reason_code로만 싣는다.
func (s *FirstDiagnosisSupervisor) logRunSummary(ctx context.Context, task int64, state requestApprovalRunState, stored bool, budgetCause string) {
	if diagnosticlog.From(ctx) == nil {
		return
	}
	observationComplete := !diagnosticlog.From(ctx).Incomplete() && diagnosticlog.From(ctx).Err() == nil
	event := diagnosticlog.Event{Component: "supervisor", Event: "run_summary", TaskID: task, RunRef: state.RunRef, Stage: "result_storage", Status: "succeeded", ResultStored: &stored, ExecutionClosed: &state.DrainComplete}
	if state.Outcome == "cancelled" {
		event.Status, event.ReasonCode = "cancelled", "user_cancelled"
		s.mu.Lock()
		runErr := s.runErr
		s.mu.Unlock()
		if errors.Is(runErr, ErrModelInputProtectedValue) {
			event.ReasonCode = ModelInputProtectedValueReason
		}
	}
	if state.Outcome == "failed" {
		event.Status, event.ReasonCode = "failed", "execution_failed"
		s.mu.Lock()
		observedErr := s.runLogErr
		s.mu.Unlock()
		if reason, ok := diagnosisCheckReason(observedErr); ok {
			event.ReasonCode = reason
		}
		if errors.Is(observedErr, context.DeadlineExceeded) {
			event.Status, event.ReasonCode = "timeout", "timeout"
		}
	}
	if state.ClosureFailed {
		event.Status, event.ReasonCode = "failed", "drain_failed"
	}
	if !stored {
		event.Status, event.ReasonCode = "failed", "result_storage_failed"
	}
	if state.Execution != nil {
		view := state.Execution
		event.AuditComplete = &view.AuditComplete
		event.TargetRequests, event.Approved, event.Denied, event.Blocked = int(view.Counts.ForwardAttempted), int(view.Counts.Allowed), int(view.Counts.Denied), int(view.Counts.Unsupported)
	}
	setRunSummaryModelUsage(&event, s.ModelUsage())
	call, cancel := context.WithTimeout(context.WithoutCancel(ctx), diagnosisLogQueryTimeout)
	defer cancel()
	if err := s.m.pg.QueryRowContext(call, `SELECT count(*) FROM exploration_nodes n JOIN tasks t ON t.exploration_id=n.exploration_id WHERE t.id=$1 AND n.origin='e2_diagnostic_candidate_v1' AND n.payload->'diagnostic_candidate_v1'->>'run_ref'=$2`, task, state.RunRef).Scan(&event.Candidates); err != nil {
		observationComplete = false
		event.Status, event.ReasonCode = "incomplete", "intent_storage_failed"
	}
	// 목표 결론(달성·미결·열린 수와 미결 사유)을 싣는다. 못 읽으면 칸을 비우고 관찰 불완전으로 남긴다(0으로 채우지 않는다).
	if goals, err := readTaskGoalConclusions(call, s.m.pg.DB, task); err == nil {
		event.Goals = goalLogSummary(goals)
	} else {
		observationComplete = false
	}
	if event.Status == "succeeded" && event.ReasonCode == "" {
		event.ReasonCode = budgetCause
	}
	event.ObservationComplete = &observationComplete
	_ = diagnosticlog.Emit(ctx, event)
}

// setRunSummaryModelUsage는 회차 요약 사건에 실행 단계 모델 사용량을 싣는다. 캐시 읽기는 입력의 일부라 0..입력이어야 하고,
// 아니면(계수 어긋남) 캐시 두 칸을 비워 요약 사건 자체는 남긴다(진단 로그는 두 칸 합이 입력이 아니면 사건을 받지 않는다).
func setRunSummaryModelUsage(event *diagnosticlog.Event, model *llmpolicy.OpenRouterUsage) {
	if model == nil {
		return
	}
	event.Count, event.CountKnown = int(model.Requests), true
	event.InputTokens, event.OutputTokens = model.InputTokens, model.OutputTokens
	if model.InputTokens > 0 && model.CacheReadInputTokens >= 0 && model.CacheReadInputTokens <= model.InputTokens {
		event.CacheReadInputTokens, event.UncachedInputTokens = model.CacheReadInputTokens, model.InputTokens-model.CacheReadInputTokens
	}
	event.ReservedInputTokens, event.ReservedOutputTokens, event.ReservedCostMicros, event.CostMicros = model.ReservedInputTokens, model.ReservedOutputTokens, model.ReservedCostMicros, model.CostMicros
	event.CostUncertain = model.Errors > 0
}

// cancel 정리보다 먼저 defer하여 정리 자체의 취소를 실행 실패로 오인하지 않는다.
func captureDiagnosisContextError(ctx context.Context, into *error) { *into = ctx.Err() }

// 저장된 실행 상태의 timeout은 일반 오류 반환과 별도로 관측에서 보존한다.
func diagnosisRunObservedError(err error, taskStatus, intentState string) error {
	if taskStatus == "timeout" || intentState == "timeout" {
		return context.DeadlineExceeded
	}
	return err
}
