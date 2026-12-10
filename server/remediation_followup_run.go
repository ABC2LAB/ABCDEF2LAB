package server

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/followup"
	"github.com/Autumn-27/artex/learnedlogin"
)

// ExecuteRemediationFollowup starts no model or Planner. A separate task and
// policy have already been bound to one approved request by the supervisor.
// Results become durable only after the Host closes and verifies its seal.
func ExecuteRemediationFollowup(ctx context.Context, manager *Manager, options FirstDiagnosisHTTPStartOptions,
	taskID int64, origin string, plans []followup.Plan, methods map[string]learnedlogin.Method, methodFrom map[string]string) ([]db.FollowupResult, error) {
	if ctx == nil || ctx.Err() != nil || manager == nil || taskID <= 0 || len(plans) == 0 ||
		len(plans) > followup.MaxItemsPerRun || !candidateVerificationOrigin.MatchString(origin) {
		return nil, ErrRemediationFollowupExecution
	}
	if options.CleanupTimeout <= 0 {
		options.CleanupTimeout = 30 * time.Second
	}
	options.Shutdown = ControlledReadAssemblyShutdown{
		BlockAdmission: func(_ context.Context, s *Server) error {
			if s == nil || s.engine == nil {
				return ErrRemediationFollowupExecution
			}
			s.firstDiagnosisAdmissionStopped.Store(true)
			return nil
		},
		CancelAndDrain: func(_ context.Context, s *Server) error {
			if s == nil || s.engine == nil {
				return ErrRemediationFollowupExecution
			}
			started := false
			s.engine.started.Range(func(_, _ any) bool { started = true; return false })
			if started {
				return ErrRemediationFollowupExecution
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
		return nil, ErrRemediationFollowupExecution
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
		return nil, ErrRemediationFollowupExecution
	}
	task := manager.ResolveTask(id)
	if task == nil || task.Store == nil {
		return nil, ErrRemediationFollowupExecution
	}
	intentID, err := task.Store.AddIntent(map[string]any{"summary": "approved remediation followup"}, 0, nil, "remediation_followup_v1")
	if err != nil || intentID <= 0 {
		return nil, ErrRemediationFollowupExecution
	}
	if _, err := manager.StampTaskFirstRun(id); err != nil || manager.SetTaskPaused(id, false) != nil ||
		manager.SetTaskStatus(id, "running") != nil {
		return nil, ErrRemediationFollowupExecution
	}
	results, runErr := runtime.RunRemediationFollowup(ctx, intentID, origin, plans, methods, methodFrom)
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), options.CleanupTimeout)
	defer cancel()
	pauseErr := manager.SetTaskPaused(id, true)
	closeErr := runtime.Close(cleanup)
	if runErr != nil || pauseErr != nil || closeErr != nil || len(results) != len(plans) {
		return nil, errors.Join(ErrRemediationFollowupExecution, runErr, pauseErr, closeErr)
	}
	if won, err := manager.SetTaskStatusGuarded(id, "done"); err != nil || !won {
		return nil, ErrRemediationFollowupExecution
	}
	completed = true
	return results, nil
}
