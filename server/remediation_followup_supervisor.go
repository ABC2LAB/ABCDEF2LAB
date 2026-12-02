package server

import (
	"context"
	"database/sql"
	"strconv"
	"sync"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/transmit"
)

// RemediationFollowupSupervisor rechecks the approved request and its new task
// at every E② admission. The current target and account bindings are supplied
// by the private preparation service and checked again before each send.
type RemediationFollowupSupervisor struct {
	mu                 sync.Mutex
	ctx                context.Context
	pool               *sql.DB
	requestID, taskID  int64
	planDigest, runRef string
	current            func(context.Context) error
	server             *Server
}

func NewRemediationFollowupSupervisor(ctx context.Context, pool *sql.DB, requestID, taskID int64,
	planDigest, runRef string, current func(context.Context) error) (*RemediationFollowupSupervisor, error) {
	if ctx == nil || ctx.Err() != nil || pool == nil || requestID <= 0 || taskID <= 0 ||
		!candidateVerificationDigest.MatchString(planDigest) || runRef == "" || current == nil {
		return nil, ErrRemediationFollowupExecution
	}
	return &RemediationFollowupSupervisor{ctx: ctx, pool: pool, requestID: requestID, taskID: taskID,
		planDigest: planDigest, runRef: runRef, current: current}, nil
}

func (s *RemediationFollowupSupervisor) Attach(server *Server) error {
	if s == nil || server == nil || server.m == nil || server.m.pg == nil || server.m.pg.DB != s.pool ||
		!server.firstDiagnosis || server.firstDiagnosisPreparation {
		return ErrRemediationFollowupExecution
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil || s.server != nil {
		return ErrRemediationFollowupExecution
	}
	s.server = server
	return nil
}

func (s *RemediationFollowupSupervisor) check(ctx context.Context, scope transmit.Scope, intentID int64, paused, current bool) error {
	if s == nil || ctx == nil || ctx.Err() != nil || current && s.ctx.Err() != nil ||
		intentID < 0 || scope.TaskRef != strconv.FormatInt(s.taskID, 10) ||
		scope.CaseRef != "followup-"+s.planDigest || scope.RunRef != s.runRef {
		return ErrRemediationFollowupExecution
	}
	s.mu.Lock()
	attached := s.server != nil
	s.mu.Unlock()
	if !attached {
		return ErrRemediationFollowupExecution
	}
	var state, storedDigest, approval, run, taskStatus string
	var sourceTask, executionTask int64
	var expires time.Time
	var taskPaused, queued bool
	err := s.pool.QueryRowContext(ctx, `SELECT q.source_task,p.plan_digest,p.expires_at,e.state,e.approval_ref,
		e.execution_task,e.run_ref,t.paused,t.queued,t.status
		FROM remediation_followup_execution_requests q
		JOIN remediation_followup_execution_plans p ON p.request_id=q.id
		JOIN LATERAL (SELECT * FROM remediation_followup_execution_events WHERE request_id=q.id ORDER BY step DESC LIMIT 1) e ON true
		JOIN tasks t ON t.id=e.execution_task AND t.deleted_at IS NULL
		WHERE q.id=$1`, s.requestID).Scan(&sourceTask, &storedDigest, &expires, &state, &approval,
		&executionTask, &run, &taskPaused, &queued, &taskStatus)
	if err != nil || sourceTask == s.taskID || executionTask != s.taskID || storedDigest != s.planDigest ||
		approval == "" || run != s.runRef || taskPaused != paused || queued || db.IsTerminal(taskStatus) ||
		current && (state != "running" || !time.Now().Before(expires)) {
		return ErrRemediationFollowupExecution
	}
	if current && s.current(ctx) != nil {
		return ErrRemediationFollowupExecution
	}
	if intentID > 0 {
		var explorationID int64
		if s.pool.QueryRowContext(ctx, `SELECT exploration_id FROM tasks WHERE id=$1`, s.taskID).Scan(&explorationID) != nil {
			return ErrRemediationFollowupExecution
		}
		var state string
		if s.pool.QueryRowContext(ctx, `SELECT state FROM exploration_nodes WHERE id=$1 AND exploration_id=$2 AND kind='intent'`, intentID, explorationID).Scan(&state) != nil ||
			state != "open" && state != "running" {
			return ErrRemediationFollowupExecution
		}
	}
	return nil
}

func (s *RemediationFollowupSupervisor) AuthorizeExecution(ctx context.Context, scope transmit.Scope, intentID int64) error {
	if intentID <= 0 {
		return ErrRemediationFollowupExecution
	}
	return s.check(ctx, scope, intentID, false, true)
}
func (s *RemediationFollowupSupervisor) CheckTaskQuiescent(ctx context.Context, taskID int64) error {
	if s == nil || taskID != s.taskID {
		return ErrRemediationFollowupExecution
	}
	return s.check(ctx, transmit.Scope{TaskRef: strconv.FormatInt(taskID, 10), CaseRef: "followup-" + s.planDigest, RunRef: s.runRef}, 0, true, false)
}
