package server

import (
	"context"
	"errors"
	"log"
	"strconv"
	"time"

	"github.com/Autumn-27/artex/candidateverify"
)

// ExecuteSelectedCandidateActions starts no Planner or model worker. It sends
// only the server-validated plan through the new E² authority and returns
// after drain and seal. The semantic verdict belongs to a later model call.
func ExecuteSelectedCandidateActions(ctx context.Context, manager *Manager, options FirstDiagnosisHTTPStartOptions,
	taskID int64, runRef string, plan CandidateLLMPlan) ([]candidateverify.StoredObservationV2, error) {
	if ctx == nil || ctx.Err() != nil || manager == nil || taskID <= 0 || runRef == "" ||
		plan.Version != candidateLLMPlanV1 && plan.Version != candidateLLMPlanV2 && plan.Version != candidateRoundPlanV1 ||
		len(plan.Actions) < 1 || len(plan.Actions) > 3 || plan.Version == candidateRoundPlanV1 && plan.AccountRef != "" ||
		plan.MaxRequests != CandidateLLMPlanRequests(plan) ||
		(plan.AccountRef == "") != (plan.AuthPreparation == nil) || !candidateVerificationOrigin.MatchString(plan.Origin) {
		return nil, ErrCandidateExecutionBinding
	}
	for _, action := range plan.Actions {
		if action.Method != "GET" && action.Method != "HEAD" || !validSelectedExactPath(action.ExactPath) ||
			!validSelectedActionInputs(action.Query, action.Headers) {
			return nil, ErrCandidateExecutionBinding
		}
	}
	if options.CleanupTimeout <= 0 {
		options.CleanupTimeout = 30 * time.Second
	}
	options.Shutdown = ControlledReadAssemblyShutdown{
		BlockAdmission: func(_ context.Context, s *Server) error {
			if s == nil || s.engine == nil {
				return ErrCandidateExecutionBinding
			}
			s.firstDiagnosisAdmissionStopped.Store(true)
			return nil
		},
		CancelAndDrain: func(_ context.Context, s *Server) error {
			if s == nil || s.engine == nil {
				return ErrCandidateExecutionBinding
			}
			started := false
			s.engine.started.Range(func(_, _ any) bool { started = true; return false })
			if started {
				return ErrCandidateExecutionBinding
			}
			return nil
		},
		CheckResults: func(context.Context, *Server) error { return nil },
	}
	runtime, err := StartFirstDiagnosisHTTP(ctx, manager, options)
	if err != nil {
		if runtime != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), options.CleanupTimeout)
			_ = runtime.Close(cleanup)
			cancel()
		}
		return nil, ErrCandidateExecutionBinding
	}
	id := strconv.FormatInt(taskID, 10)
	completed := false
	defer func() {
		if !runtime.ResourcesClosed() {
			_ = manager.SetTaskPaused(id, true)
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), options.CleanupTimeout)
			_ = runtime.Close(cleanup)
			cancel()
		}
		if !completed {
			state := "failed"
			if errors.Is(ctx.Err(), context.Canceled) {
				state = "cancelled"
			}
			_, _ = manager.SetTaskStatusGuarded(id, state)
		}
	}()
	if runtime.TaskID() != taskID {
		return nil, ErrCandidateExecutionBinding
	}
	task := manager.ResolveTask(id)
	if task == nil || task.Store == nil {
		return nil, ErrCandidateExecutionBinding
	}
	intentID, err := task.Store.AddIntent(map[string]any{"summary": "Verify one selected candidate within an approved read plan"}, 0, nil, "candidate_llm_verification_v1")
	if err != nil || intentID <= 0 {
		return nil, ErrCandidateExecutionBinding
	}
	if _, err := manager.StampTaskFirstRun(id); err != nil || manager.SetTaskPaused(id, false) != nil || manager.SetTaskStatus(id, "running") != nil {
		return nil, ErrCandidateExecutionBinding
	}
	results, runErr := runtime.RunSelectedCandidateActions(ctx, intentID, plan.Origin, plan.Actions, plan.AccountRef, plan.FirstReadStatus)
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), options.CleanupTimeout)
	defer cancel()
	pauseErr := manager.SetTaskPaused(id, true)
	closeErr := runtime.Close(cleanup)
	// 첫 인증 읽기 거절은 남은 행동을 보내지 않고 멈춘 것이다. 실행을 정상 마감·봉인한 뒤 이미 받은 관찰을 투영해 오류와 함께
	// 돌려준다(관찰을 버리지 않음, 판정·근거 저장은 하지 않음). 마감이 안 되면 다른 실패와 같다.
	// 대조 미성립(승인한 관찰을 다 받았지만 인증을 확인하지 못함)도 같은 길로 관찰을 돌려준다. 이때는 행동 수만큼 받았으므로
	// 실행을 정상 종료(done)로 닫아 부르는 쪽이 관찰을 이력에 남길 수 있게 한다(판정은 만들지 않음, 계약 §6).
	if firstRead := CandidateFirstReadReason(runErr); firstRead != "" && pauseErr == nil && closeErr == nil && len(results) >= 1 && len(results) < len(plan.Actions)+1 {
		for _, result := range results {
			if !result.Final || !result.ProcessDrained || !result.ProxyDrained || !result.Execution.AuditComplete || result.Classification != "completed" {
				return nil, errors.Join(ErrCandidateExecutionBinding, runErr)
			}
		}
		projected, err := candidateverify.ProjectTrustedSelected(taskID, runRef, results)
		if err != nil || len(projected) != len(results) {
			return nil, errors.Join(ErrCandidateExecutionBinding, runErr)
		}
		if firstRead == CandidateAuthContrastMissing {
			if len(projected) != len(plan.Actions) {
				return nil, errors.Join(ErrCandidateExecutionBinding, runErr)
			}
			if won, err := manager.SetTaskStatusGuarded(id, "done"); err != nil || !won {
				return nil, errors.Join(ErrCandidateExecutionBinding, runErr)
			}
			completed = true
		}
		return projected, runErr
	}
	if pauseErr != nil || closeErr != nil || runErr != nil || len(results) != len(plan.Actions) {
		log.Printf("[candidate-e2] action finalization unavailable: paused=%t closed=%t run=%t count=%t",
			pauseErr == nil, closeErr == nil, runErr == nil, len(results) == len(plan.Actions))
		return nil, errors.Join(ErrCandidateExecutionBinding, pauseErr, closeErr, runErr)
	}
	for _, result := range results {
		if !result.Final || !result.ProcessDrained || !result.ProxyDrained || !result.Execution.AuditComplete || result.Classification != "completed" {
			log.Printf("[candidate-e2] result incomplete: final=%t process=%t proxy=%t audit=%t classified=%t",
				result.Final, result.ProcessDrained, result.ProxyDrained, result.Execution.AuditComplete, result.Classification == "completed")
			return nil, ErrCandidateExecutionBinding
		}
	}
	projected, err := candidateverify.ProjectTrustedSelected(taskID, runRef, results)
	if err != nil || len(projected) != len(plan.Actions) {
		log.Printf("[candidate-e2] observation projection unavailable: valid=%t count=%t", err == nil, len(projected) == len(plan.Actions))
		return nil, ErrCandidateExecutionBinding
	}
	if won, err := manager.SetTaskStatusGuarded(id, "done"); err != nil || !won {
		return nil, ErrCandidateExecutionBinding
	}
	completed = true
	return projected, nil
}
