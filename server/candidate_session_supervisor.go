package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"sync"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/transmit"
)

// CandidateSessionExecutionSupervisor는 라운드 실행 하나의 E² 허용 감독이다. 보호 획득마다 승인된 불변 라운드 계획·새 후속
// task·최신 사건(running, 같은 라운드)을 다시 읽는다. 검사 항목은 llm/v1 감독(CandidateLLMExecutionSupervisor)과 같고 결속
// 표만 라운드 표다.
type CandidateSessionExecutionSupervisor struct {
	mu                        sync.Mutex
	ctx                       context.Context
	pool                      *sql.DB
	requestID, followupTaskID int64
	round                     int
	planDigest                string
	current                   func(context.Context, CandidateRoundPlan) error
	server                    *Server
}

func NewCandidateSessionExecutionSupervisor(ctx context.Context, pool *sql.DB, requestID, followupTaskID int64, round int, digest string,
	current func(context.Context, CandidateRoundPlan) error) (*CandidateSessionExecutionSupervisor, error) {
	if ctx == nil || ctx.Err() != nil || pool == nil || requestID <= 0 || followupTaskID <= 0 || round < 1 || round > candidateRoundMaxNumber ||
		!candidateVerificationDigest.MatchString(digest) || current == nil {
		return nil, ErrCandidateExecutionBinding
	}
	return &CandidateSessionExecutionSupervisor{ctx: ctx, pool: pool, requestID: requestID, followupTaskID: followupTaskID, round: round,
		planDigest: digest, current: current}, nil
}

func (s *CandidateSessionExecutionSupervisor) Attach(server *Server) error {
	if s == nil || server == nil || server.m == nil || server.m.pg == nil || server.m.pg.DB != s.pool ||
		!server.firstDiagnosis || server.firstDiagnosisPreparation {
		return ErrCandidateExecutionBinding
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil || s.server != nil {
		return ErrCandidateExecutionBinding
	}
	s.server = server
	return nil
}

func (s *CandidateSessionExecutionSupervisor) runRef(ctx context.Context) string {
	if s == nil || s.pool == nil || ctx == nil {
		return ""
	}
	var ref string
	if err := s.pool.QueryRowContext(ctx, `SELECT run_ref FROM diagnostic_candidate_verification_round_executions
WHERE request_id=$1 AND round=$2 AND followup_task_id=$3`, s.requestID, s.round, s.followupTaskID).Scan(&ref); err != nil {
		return ""
	}
	return ref
}

func (s *CandidateSessionExecutionSupervisor) check(ctx context.Context, scope transmit.Scope, intentID int64, paused, requireCurrent bool) error {
	if s == nil || ctx == nil || ctx.Err() != nil || requireCurrent && s.ctx.Err() != nil ||
		scope.TaskRef != strconv.FormatInt(s.followupTaskID, 10) || scope.CaseRef != s.planDigest || scope.RunRef == "" || intentID < 0 {
		return ErrCandidateExecutionBinding
	}
	s.mu.Lock()
	attached := s.server != nil
	s.mu.Unlock()
	if !attached {
		return ErrCandidateExecutionBinding
	}
	tx, err := s.pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return ErrCandidateExecutionBinding
	}
	defer tx.Rollback()
	var originalTask, candidateID, evidenceVersion, followupTask, explorationID int64
	var originalDigest, originalRun, method, decision, approvalState, latestState, runRef, scopeDigest, storedPlanDigest, reviewDigest, taskStatus string
	var latestRound int
	var planJSON []byte
	var taskPaused, queued, fresh bool
	err = tx.QueryRowContext(ctx, `SELECT q.task_id,q.candidate_id,q.original_evidence_version,q.original_evidence_digest,q.original_run_ref,q.method,
p.plan,p.plan_digest,r.transition_digest,d.decision,a.process_state,latest.process_state,latest.round,x.followup_task_id,x.run_ref,x.scope_digest,
t.exploration_id,t.paused,t.queued,t.status,t.deleted_at IS NULL AND t.completed_at IS NULL
FROM diagnostic_candidate_verification_requests q
JOIN diagnostic_candidate_verification_round_executions x ON x.request_id=q.id AND x.round=$2 AND x.followup_task_id=$3
JOIN diagnostic_candidate_verification_round_plans p ON p.request_id=q.id AND p.round=x.round AND p.plan_digest=x.plan_digest
JOIN diagnostic_candidate_verification_round_decisions d ON d.request_id=q.id AND d.round=x.round AND d.plan_digest=p.plan_digest
JOIN diagnostic_candidate_verification_reviews r ON r.request_id=q.id AND r.seq=p.review_seq
JOIN diagnostic_candidate_verification_events a ON a.id=x.approval_event_id AND a.request_id=q.id
JOIN LATERAL (SELECT process_state,round FROM diagnostic_candidate_verification_events WHERE request_id=q.id ORDER BY step DESC LIMIT 1) latest ON true
JOIN tasks t ON t.id=x.followup_task_id WHERE q.id=$1`, s.requestID, s.round, s.followupTaskID).Scan(&originalTask, &candidateID, &evidenceVersion,
		&originalDigest, &originalRun, &method, &planJSON, &storedPlanDigest, &reviewDigest, &decision, &approvalState, &latestState, &latestRound,
		&followupTask, &runRef, &scopeDigest, &explorationID, &taskPaused, &queued, &taskStatus, &fresh)
	if err != nil || method != "llm/v2" || decision != "approved" || approvalState != "approved" ||
		followupTask != s.followupTaskID || storedPlanDigest != s.planDigest || runRef != scope.RunRef || !fresh || queued ||
		taskPaused != paused || originalTask == followupTask || db.IsTerminal(taskStatus) ||
		requireCurrent && (latestState != "running" || latestRound != s.round) {
		return ErrCandidateExecutionBinding
	}
	if requireCurrent {
		rawScope, err := json.Marshal(scope)
		if err != nil || !candidateVerificationDigest.MatchString(scopeDigest) ||
			db.DiagnosticEvidenceDigest(string(rawScope)) != scopeDigest {
			return ErrCandidateExecutionBinding
		}
	}
	var plan CandidateRoundPlan
	if strictJSON(planJSON, &plan) != nil || plan.TaskID != originalTask || plan.CandidateID != candidateID ||
		plan.EvidenceDigest != originalDigest || plan.OriginalRunRef != originalRun || plan.Round != s.round ||
		plan.ReviewDigest != reviewDigest || plan.MaxRequests != len(plan.Actions) {
		return ErrCandidateExecutionBinding
	}
	if digest, err := candidateRoundPlanDigest(plan); err != nil || digest != s.planDigest {
		return ErrCandidateExecutionBinding
	}
	if requireCurrent && s.current(ctx, plan) != nil {
		return ErrCandidateExecutionBinding
	}
	var originalExploration int64
	if tx.QueryRowContext(ctx, `SELECT exploration_id FROM tasks WHERE id=$1 AND deleted_at IS NULL`, originalTask).Scan(&originalExploration) != nil {
		return ErrCandidateExecutionBinding
	}
	if err := candidateSessionOriginalCurrent(ctx, tx, originalExploration, originalTask, candidateID, evidenceVersion, originalDigest, originalRun); err != nil {
		return ErrCandidateExecutionBinding
	}
	if intentID > 0 {
		var state string
		if tx.QueryRowContext(ctx, `SELECT state FROM exploration_nodes WHERE id=$1 AND exploration_id=$2 AND kind='intent'`, intentID, explorationID).
			Scan(&state) != nil || state != "open" && state != "running" {
			return ErrCandidateExecutionBinding
		}
	}
	if tx.Commit() != nil {
		return ErrCandidateExecutionBinding
	}
	return nil
}

func (s *CandidateSessionExecutionSupervisor) AuthorizeExecution(ctx context.Context, scope transmit.Scope, intentID int64) error {
	if intentID <= 0 {
		return ErrCandidateExecutionBinding
	}
	return s.check(ctx, scope, intentID, false, true)
}

func (s *CandidateSessionExecutionSupervisor) CheckTaskQuiescent(ctx context.Context, taskID int64) error {
	if s == nil || taskID != s.followupTaskID {
		return ErrCandidateExecutionBinding
	}
	return s.check(ctx, transmit.Scope{TaskRef: strconv.FormatInt(taskID, 10), CaseRef: s.planDigest, RunRef: s.runRef(ctx)}, 0, true, false)
}
