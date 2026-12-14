package main

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"os"
	"strconv"
	"time"

	"github.com/Autumn-27/artex/claimverify"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/server"
)

const (
	// candidateSessionStepTimeout은 세션 모델 호출 한 단계의 시한이다(llm/v1 분석 호출과 같음).
	candidateSessionStepTimeout = 180 * time.Second
	// candidateSessionCostCapMicros는 세션 호출 하나의 비용 상한이다(llm/v1 분석 호출과 같음).
	candidateSessionCostCapMicros = 200000
	// candidateSessionFinishTimeout은 결과·실패 기록에 주는 시간이다(일꾼 문맥이 끝나도 기록은 남김).
	candidateSessionFinishTimeout = 10 * time.Second
	// candidateSessionRecoveryLimit은 재시작 복구가 한 번에 보는 세션 수 상한이다(llm/v1 복구와 같음).
	candidateSessionRecoveryLimit = 1024
)

// candidateSessionLookup은 세션 상한 설정을 읽는다(JINDO_SELECTED_VERIFY_*). 시험이 바꾼다.
var candidateSessionLookup = os.LookupEnv

// candidateSessionBudget은 설치 설정 상한을 이 설치의 실행 할당 안으로 자른다. 세션 전체가 llm/v1과 같은 "실행 하나" 예약
// 안에 든다. 잘린 상한이 세션 규칙(최소 모델 호출 2 등)을 못 채우면 쓸 수 없다.
func candidateSessionBudget(installed diagnosisprep.Budget) (claimverify.Budget, error) {
	b, err := claimverify.BudgetFromLookup(candidateSessionLookup)
	if err != nil {
		return claimverify.Budget{}, err
	}
	b.MaxTargetRequests = int(min(int64(b.MaxTargetRequests), installed.Requests))
	b.MaxModelCalls = int(min(int64(b.MaxModelCalls), installed.ModelRequests))
	b.MaxDurationSeconds = int(min(int64(b.MaxDurationSeconds), installed.DurationSeconds))
	if !b.Valid() {
		return claimverify.Budget{}, claimverify.ErrBudgetConfig
	}
	return b, nil
}

// candidateSessionStepRequests는 단계 하나의 모델 요청 예산이다: 제공자 요청 둘까지(처음 + 요청 한도(429) 뒤 한 번, D-57 (가))를
// 세션 예약에 남은 요청 수로 자른다. 남은 요청이 없으면 단계를 시작하지 않는다.
func candidateSessionStepRequests(left int64) (int64, error) {
	if left < 1 {
		return 0, errors.Join(errPreparation, diagnosisprep.ErrCandidateBudget)
	}
	return min(server.CandidateSessionStepModelRequests, left), nil
}

// candidateSessionTimeLeft는 저장된 활동 시간 상한의 남은 몫이다. 활동 중인 현재 사건의 시간도 센다.
func candidateSessionTimeLeft(b claimverify.Budget, used claimverify.Usage) time.Duration {
	if !b.Valid() || used.ElapsedSeconds >= b.MaxDurationSeconds {
		return 0
	}
	return time.Duration(b.MaxDurationSeconds-used.ElapsedSeconds) * time.Second
}

func candidateSessionRoundAllowance(b claimverify.Budget, used claimverify.Usage, planned int) time.Duration {
	if b.RoundBlocked(used, planned) != "" {
		return 0
	}
	return candidateSessionTimeLeft(b, used)
}

// candidateSessionStepFailure는 세션 단계 실패의 고정 사유다. 문맥 시한·취소가 먼저다.
func candidateSessionStepFailure(err, ctxErr error) string {
	switch {
	case errors.Is(ctxErr, context.DeadlineExceeded):
		return server.CandidateSessionModelTimeout
	case errors.Is(ctxErr, context.Canceled):
		return server.CandidateSessionModelInterrupted
	case errors.Is(err, diagnosisprep.ErrCandidateBudget), errors.Is(err, claimverify.ErrBudgetConfig):
		return "budget_unavailable"
	case errors.Is(err, server.ErrCandidateSessionOutput):
		return server.CandidateSessionOutputInvalid
	case errors.Is(err, server.ErrCandidateSessionProposal):
		return server.CandidateSessionProposalRejected
	case errors.Is(err, server.ErrCandidateSessionBoundary):
		return server.CandidateSessionScopeChanged
	case errors.Is(err, server.ErrCandidateSession):
		return server.CandidateSessionStateUnavailable
	}
	return server.CandidateSessionModelUnavailable
}

type candidateSessionHead struct {
	taskID      int64
	digest      string
	requester   string
	step, round int
	state       string
	// awaitingAnswer는 최신 검토가 운영자 답을 기다리고 그 검토에 묶인 답이 있는지다(재검토 가능).
	awaitingAnswer bool
}

func readCandidateSessionHead(ctx context.Context, pool *sql.DB, requestID int64) (candidateSessionHead, error) {
	var h candidateSessionHead
	var round sql.NullInt64
	err := pool.QueryRowContext(ctx, `SELECT q.task_id,q.original_evidence_digest,q.requester,e.step,e.process_state,e.round,
COALESCE((SELECT r.next='await_operator' AND EXISTS (SELECT 1 FROM diagnostic_candidate_verification_round_answers a WHERE a.request_id=r.request_id AND a.review_seq=r.seq)
  FROM diagnostic_candidate_verification_reviews r WHERE r.request_id=q.id ORDER BY r.seq DESC LIMIT 1),false)
FROM diagnostic_candidate_verification_requests q
JOIN LATERAL (SELECT step,process_state,round FROM diagnostic_candidate_verification_events WHERE request_id=q.id ORDER BY step DESC LIMIT 1) e ON true
WHERE q.id=$1 AND q.method='llm/v2'`, requestID).Scan(&h.taskID, &h.digest, &h.requester, &h.step, &h.state, &round, &h.awaitingAnswer)
	if err != nil || !round.Valid {
		return candidateSessionHead{}, errPreparation
	}
	h.round = int(round.Int64)
	return h, nil
}

// candidateSessionStepReady는 모델 호출 단계를 시작할 수 있는 최신 상태인지다.
func candidateSessionStepReady(h candidateSessionHead) bool {
	return h.state == "requested" || h.state == "evidence_ready" || h.state == "analysis_ready" && h.awaitingAnswer
}

// scheduleCandidateSessionStep은 범용 검증 세션의 모델 호출 한 단계를 예약한다(처음 검토·운영자 답 뒤 재검토). 라운드 근거
// 검토는 라운드 실행 일꾼이 이어서 부른다. 단계를 시작할 수 없는 상태면 그 상태만 돌려준다.
func (b *urlPreparationRuntime) scheduleCandidateSessionStep(ctx context.Context, idText, digest string) (string, error) {
	id, err := strconv.ParseInt(idText, 10, 64)
	if b == nil || b.product == nil || b.ctx == nil || b.ctx.Err() != nil || err != nil || id <= 0 ||
		strconv.FormatInt(id, 10) != idText || len(digest) != 64 {
		return "", errPreparation
	}
	pool, err := b.candidateDatabase(ctx)
	if err != nil {
		return "", errPreparation
	}
	defer pool.Close()
	head, err := readCandidateSessionHead(ctx, pool, id)
	if err != nil || head.digest != digest {
		return "", errPreparation
	}
	if !candidateSessionStepReady(head) {
		return head.state, nil
	}
	return b.startCandidateWorker(id, candidateSessionStepTimeout, func(bounded context.Context) {
		if err := b.stepCandidateSession(bounded, id, digest); err != nil && !errors.Is(err, server.ErrCandidateSessionMoved) {
			log.Printf("[candidate-session] request %d step ended without a stored review", id)
		}
	})
}

// startCandidateWorker는 요청 하나에 일꾼 하나만 돌린다(같은 요청을 겹쳐 진행하지 않음). 이미 돌고 있으면 예약됨으로 답한다.
func (b *urlPreparationRuntime) startCandidateWorker(id int64, timeout time.Duration, work func(context.Context)) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ctx.Err() != nil {
		return "", errPreparation
	}
	if b.candidateWorkers == nil {
		b.candidateWorkers = map[int64]context.CancelFunc{}
	}
	if _, running := b.candidateWorkers[id]; running {
		return "scheduled", nil
	}
	bounded, cancel := context.WithTimeout(b.ctx, timeout)
	b.candidateWorkers[id] = cancel
	b.candidateWG.Add(1)
	go func() {
		defer b.candidateWG.Done()
		defer func() { b.mu.Lock(); delete(b.candidateWorkers, id); b.mu.Unlock() }()
		defer cancel()
		work(bounded)
	}()
	return "scheduled", nil
}

// stepCandidateSession은 모델 호출 한 단계다: 원본 소유·설치 예산·대상 결속을 확인하고, 모델 호출 상태 사건을 쓰고, 저장 기록에서
// 세션을 다시 만들어 모델에 한 번 묻고(요청 한도(429) 뒤에만 한 번 다시 보냄), 프로그램이 다음 단계를 정해 저장한다. 실패는 고정 사유로 끝낸다.
func (b *urlPreparationRuntime) stepCandidateSession(ctx context.Context, requestID int64, digest string) (resultErr error) {
	pool, err := b.candidateDatabase(ctx)
	if err != nil {
		return errPreparation
	}
	defer pool.Close()
	head, err := readCandidateSessionHead(ctx, pool, requestID)
	if err != nil || head.digest != digest || head.requester != "ARTEX" {
		return errPreparation
	}
	if !candidateSessionStepReady(head) {
		return server.ErrCandidateSessionMoved
	}
	expect := head.step
	defer func() {
		if resultErr == nil || errors.Is(resultErr, server.ErrCandidateSessionMoved) {
			return
		}
		finish, stop := context.WithTimeout(context.WithoutCancel(b.ctx), candidateSessionFinishTimeout)
		defer stop()
		if server.EndCandidateSession(finish, pool, requestID, expect, "failed", candidateSessionStepFailure(resultErr, ctx.Err())) != nil {
			log.Printf("[candidate-session] request %d failure record unavailable", requestID)
		}
	}()
	owner := diagnosisprep.Request{Version: diagnosisprep.Version, RequestID: "candidate-session-owner", Command: diagnosisprep.AuthorizeTask,
		Principal: head.requester, TaskID: strconv.FormatInt(head.taskID, 10)}
	response, err := b.endpoint.Call(ctx, owner)
	if err != nil || diagnosisprep.ValidateResponse(owner, response) != nil || response.Authorized == nil || !*response.Authorized ||
		response.Job == nil || response.Job.Scope == nil || response.Job.TaskID != owner.TaskID {
		return errPreparation
	}
	l, err := b.load(head.requester, response.Job.Input)
	if err != nil || l == nil {
		return errPreparation
	}
	defer l.clearMaterials()
	if l.productTarget == nil || l.current() != nil {
		return errPreparation
	}
	// 범위 밖 행동을 검토 단계에서 미리 빼려고 지금 대상 승인을 읽는다(모델 호출 전: 읽기 실패로 모델 결과를 버리지 않게). 송신
	// 권한이 아니다: 계획·승인·실행 직전은 각자 지금 범위를 다시 본다.
	currentTarget, _, err := b.product.targets.view(head.requester, l.productTarget.Target.ID)
	if err != nil || currentTarget == nil {
		return errPreparation
	}
	scope := server.CandidateSessionScope{Input: response.Job.Input, Scope: *response.Job.Scope, Target: *currentTarget}
	ledger, ok := b.endpoint.(interface {
		ReserveCandidateBudget(context.Context, string, int64, string) error
		FinishCandidateBudget(int64)
	})
	if !ok {
		return errors.Join(errPreparation, diagnosisprep.ErrCandidateBudget)
	}
	if err := ledger.ReserveCandidateBudget(ctx, owner.TaskID, requestID, digest); err != nil {
		return errors.Join(errPreparation, diagnosisprep.ErrCandidateBudget)
	}
	defer ledger.FinishCandidateBudget(requestID)
	jobID := "candidate-session-" + strconv.FormatInt(requestID, 10)
	bounded, cancel := context.WithCancel(ctx)
	defer cancel()
	release, err := b.product.attach(*l.productTarget, jobID, cancel)
	if err != nil {
		return errPreparation
	}
	defer release()
	if l.hold() != nil {
		return errPreparation
	}
	defer l.releaseInputs()
	if l.current() != nil {
		return errPreparation
	}
	installed := l.profile.Budget
	limits := installed
	requestsLeft, err := server.CandidateSessionModelRequestsLeft(ctx, pool, requestID)
	if err != nil {
		return errors.Join(errPreparation, diagnosisprep.ErrCandidateBudget)
	}
	if limits.ModelRequests, err = candidateSessionStepRequests(requestsLeft); err != nil {
		return err
	}
	// 토큰·비용은 호출 하나 몫 그대로다: 다시 보내는 것은 청구되지 않은 429 뒤뿐이라 처음 요청이 0으로 정산된다.
	limits.InputTokens = l.profile.InputTokensPerCall
	limits.OutputTokens = l.profile.OutputTokensPerCall
	limits.CostUSDMicros = min(limits.CostUSDMicros, candidateSessionCostCapMicros)
	limits.DurationSeconds = min(limits.DurationSeconds, int64(candidateSessionStepTimeout/time.Second))
	observe := func(diagnosisprep.ModelUsage) error { return nil }
	var budget *server.FirstDiagnosisModelBudget
	if l.launch.ModelExecutionMode == "openrouter" {
		budget, err = server.NewFirstDiagnosisOpenRouterRunBudget(limits, l.profile.InputTokensPerCall, l.profile.OutputTokensPerCall, l.launch.OpenRouterManifestPath, jobID, observe)
	} else {
		limits.CostUSDMicros = 0
		budget, err = server.NewFirstDiagnosisModelBudget(limits, l.profile.InputTokensPerCall, l.profile.OutputTokensPerCall, observe)
	}
	if err != nil {
		return errPreparation
	}
	options, err := l.launch.modelOptions()
	if err != nil {
		return errPreparation
	}
	options.Budget = budget
	model, err := server.NewSelectedCandidateModel(bounded, pool, l.launch.ModelProfileID, options)
	if err != nil {
		return errPreparation
	}
	step, err := server.BeginCandidateSessionStep(bounded, pool, requestID)
	if err != nil {
		return err
	}
	expect = step.Step
	view, err := server.ReadCandidateSession(bounded, pool, requestID)
	if err != nil {
		return err
	}
	// 한 세션은 한 모델 설정으로만 돈다(저장 경계도 같은 검사). 바뀌었으면 묻지 않고 끝낸다.
	if profile := view.ProfileID(); profile != 0 && profile != l.launch.ModelProfileID {
		return server.ErrCandidateSession
	}
	sessionBudget, recorded := view.Budget()
	if !recorded {
		if sessionBudget, err = candidateSessionBudget(installed); err != nil {
			return err
		}
	}
	now := time.Now()
	state := view.State(now)
	remaining := candidateSessionTimeLeft(sessionBudget, state.Usage)
	if state.Usage.ModelCalls > sessionBudget.MaxModelCalls || remaining <= 0 {
		return errors.Join(errPreparation, diagnosisprep.ErrCandidateBudget)
	}
	input, err := claimverify.BuildRoundInput(state, view.Brief(), view.ModelAnswers(), view.Dropped(), sessionBudget)
	if err != nil {
		return server.ErrCandidateSession
	}
	admit := func(call context.Context) error {
		if l.current() != nil || call.Err() != nil || candidateSessionTimeLeft(sessionBudget, view.Usage(time.Now())) <= 0 {
			return errPreparation
		}
		if err := server.CandidateSessionCurrent(call, pool, step); err != nil {
			return err
		}
		fresh, err := b.endpoint.Call(call, owner)
		if err != nil || diagnosisprep.ValidateResponse(owner, fresh) != nil || fresh.Authorized == nil || !*fresh.Authorized ||
			fresh.Job == nil || fresh.Job.TaskID != owner.TaskID {
			return errPreparation
		}
		return nil
	}
	call, stopCall := context.WithTimeout(bounded, remaining)
	defer stopCall()
	raw, err := model.Round(call, view.Original.TaskID, requestID, input, admit)
	if err != nil {
		if errors.Is(err, server.ErrCandidateSessionMoved) {
			return err
		}
		return errors.Join(errPreparation, err)
	}
	outcome, err := server.DecideCandidateSessionStep(view, raw, sessionBudget, scope, time.Now())
	if err != nil {
		return err
	}
	finish, stop := context.WithTimeout(context.WithoutCancel(b.ctx), candidateSessionFinishTimeout)
	defer stop()
	return server.CompleteCandidateSessionStep(finish, pool, step, outcome, l.launch.ModelProfileID, budget.Snapshot())
}

// cancelCandidateSession은 실행 역할 취소다. 실행·근거·재검토 중이면 저장을 먼저 닫고(E² 허용·모델 송신 직전 확인이 최신
// 사건을 보고 막음) 그다음 일꾼을 끊는다. 관리 API가 이미 취소를 쓴 세션이면 일꾼만 끊는다.
func (b *urlPreparationRuntime) cancelCandidateSession(ctx context.Context, idText, digest string) (string, error) {
	id, err := strconv.ParseInt(idText, 10, 64)
	if b == nil || err != nil || id <= 0 || strconv.FormatInt(id, 10) != idText || len(digest) != 64 {
		return "", errPreparation
	}
	pool, err := b.candidateDatabase(ctx)
	if err != nil {
		return "", errPreparation
	}
	defer pool.Close()
	head, err := readCandidateSessionHead(ctx, pool, id)
	if err != nil || head.digest != digest {
		return "", errPreparation
	}
	interrupt := func() {
		b.mu.RLock()
		cancel := b.candidateWorkers[id]
		b.mu.RUnlock()
		if cancel != nil {
			cancel()
		}
	}
	switch head.state {
	case "cancelled":
		interrupt()
		return head.state, nil
	case "completed", "failed", "expired", "rejected":
		return head.state, nil
	case "approved", "running", "evidence_ready", "assessing":
		if server.EndCandidateSession(ctx, pool, id, head.step, "cancelled", "candidate_session_cancelled") != nil {
			return "", errPreparation
		}
		interrupt()
		return "cancelled", nil
	}
	return "", errPreparation
}

// recoverCandidateSessions는 재시작 때 llm/v2 세션을 정리한다. 모델 호출 중·송신 중이던 단계는 결과 불명이라 다시 보내지 않고
// 실패로 끝낸다. 아직 아무것도 보내지 않은 단계(요청됨, 봉인 근거 뒤 검토 전, 운영자 답 뒤 재검토 전, 실행 결속 전 승인)만
// 다시 예약한다.
func (b *urlPreparationRuntime) recoverCandidateSessions(ctx context.Context, pool *sql.DB) error {
	rows, err := pool.QueryContext(ctx, `SELECT q.id,q.task_id,q.original_evidence_digest,e.step,e.process_state,
COALESCE(p.plan_digest,''),p.expires_at,x.followup_task_id,t.exploration_id
FROM diagnostic_candidate_verification_requests q
JOIN LATERAL (SELECT step,process_state,round FROM diagnostic_candidate_verification_events WHERE request_id=q.id ORDER BY step DESC LIMIT 1) e ON true
LEFT JOIN diagnostic_candidate_verification_round_plans p ON p.request_id=q.id AND p.round=e.round AND e.process_state='approved'
LEFT JOIN diagnostic_candidate_verification_round_executions x ON x.request_id=q.id AND x.round=e.round
LEFT JOIN tasks t ON t.id=x.followup_task_id AND t.deleted_at IS NULL
WHERE q.method='llm/v2' AND (e.process_state IN ('requested','checking_stored_evidence','assessing','approved','running','evidence_ready')
  OR e.process_state='analysis_ready' AND EXISTS (SELECT 1 FROM diagnostic_candidate_verification_reviews r
    JOIN diagnostic_candidate_verification_round_answers a ON a.request_id=r.request_id AND a.review_seq=r.seq
    WHERE r.request_id=q.id AND r.next='await_operator'
      AND r.seq=(SELECT max(seq) FROM diagnostic_candidate_verification_reviews WHERE request_id=q.id)))
ORDER BY q.id LIMIT $1`, candidateSessionRecoveryLimit+1)
	if err != nil {
		return errPreparation
	}
	type pending struct {
		id, originalTask  int64
		digest, state     string
		step              int
		planDigest        string
		expires           sql.NullTime
		task, exploration sql.NullInt64
	}
	var items []pending
	for rows.Next() {
		var item pending
		if rows.Scan(&item.id, &item.originalTask, &item.digest, &item.step, &item.state, &item.planDigest, &item.expires, &item.task, &item.exploration) != nil {
			rows.Close()
			return errPreparation
		}
		items = append(items, item)
	}
	err = rows.Err()
	rows.Close()
	if err != nil || len(items) > candidateSessionRecoveryLimit {
		return errPreparation
	}
	for _, item := range items {
		idText := strconv.FormatInt(item.id, 10)
		switch item.state {
		case "requested", "evidence_ready", "analysis_ready":
			// analysis_ready는 운영자가 답했지만 재검토가 시작되기 전에 멈춘 세션만 온다(질의 조건). 답 없는 대기는 그대로 둔다.
			if _, err := b.scheduleCandidateSessionStep(ctx, idText, item.digest); err != nil {
				log.Printf("[candidate-session] request %d recovery schedule unavailable", item.id)
			}
		case "checking_stored_evidence", "assessing":
			if server.EndCandidateSession(ctx, pool, item.id, item.step, "failed", server.CandidateSessionModelInterrupted) != nil {
				return errPreparation
			}
		case "running", "approved":
			if item.task.Valid {
				if !item.exploration.Valid || item.exploration.Int64 <= 0 {
					return errPreparation
				}
				if _, err := server.ReleaseInterruptedFirstDiagnosisTasks(ctx, pool, item.originalTask,
					[]server.FirstDiagnosisBoundTask{{TaskID: item.task.Int64, ExplorationID: item.exploration.Int64}}); err != nil {
					return errPreparation
				}
				if server.EndCandidateSession(ctx, pool, item.id, item.step, "failed", "candidate_execution_unavailable") != nil {
					return errPreparation
				}
				continue
			}
			if item.state == "running" || item.planDigest == "" || !item.expires.Valid {
				return errPreparation
			}
			if !time.Now().Before(item.expires.Time) {
				if server.EndCandidateSession(ctx, pool, item.id, item.step, "expired", "candidate_execution_timeout") != nil {
					return errPreparation
				}
				continue
			}
			if _, err := b.scheduleCandidateSessionExecution(ctx, idText, item.planDigest); err != nil {
				log.Printf("[candidate-session] request %d recovery execution unavailable", item.id)
			}
		}
	}
	return nil
}
