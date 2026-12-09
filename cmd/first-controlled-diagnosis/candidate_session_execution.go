package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strconv"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e2config"
	"github.com/Autumn-27/artex/server"
	"github.com/Autumn-27/artex/transmit"
)

// candidateSessionRoundTimeout은 라운드 실행 일꾼의 시한이다(llm/v1 실행과 같음). 실제 송신 시간은 계획·설치 예산이 더 좁힌다.
const candidateSessionRoundTimeout = 270 * time.Second

// scheduleCandidateSessionExecution은 승인된 라운드 계획 digest의 실행을 예약한다. 실행이 봉인 근거를 남기면 같은 일꾼이
// 이어서 근거 검토(모델 호출 한 단계)를 시작한다.
func (b *urlPreparationRuntime) scheduleCandidateSessionExecution(ctx context.Context, idText, digest string) (string, error) {
	id, err := strconv.ParseInt(idText, 10, 64)
	if b == nil || b.product == nil || b.ctx == nil || b.ctx.Err() != nil || err != nil || id <= 0 || strconv.FormatInt(id, 10) != idText {
		return "", errPreparation
	}
	pool, err := b.candidateDatabase(ctx)
	if err != nil {
		return "", errPreparation
	}
	defer pool.Close()
	tx, err := pool.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return "", errPreparation
	}
	defer tx.Rollback()
	if _, _, err := server.ReadApprovedCandidateRoundPlan(ctx, tx, id, digest); err != nil || tx.Commit() != nil {
		return "", errPreparation
	}
	return b.startCandidateWorker(id, candidateSessionRoundTimeout, func(bounded context.Context) {
		evidenceDigest, err := b.executeCandidateSessionRound(bounded, id, digest)
		if err != nil {
			log.Printf("[candidate-session] request %d round ended without sealed evidence", id)
			return
		}
		// 근거 검토는 라운드 실행 시한과 따로 모델 단계 시한을 받는다(같은 일꾼, 겹치지 않음).
		review, stop := context.WithTimeout(b.ctx, candidateSessionStepTimeout)
		defer stop()
		if err := b.stepCandidateSession(review, id, evidenceDigest); err != nil && !errors.Is(err, server.ErrCandidateSessionMoved) {
			log.Printf("[candidate-session] request %d review ended without a stored review", id)
		}
	})
}

// executeCandidateSessionRound는 승인된 라운드 하나를 보호 실행기로 보낸다. llm/v1 실행(executeCandidateLLMVerification)과 같은
// 경로다: 원본 소유·대상 승인·계획 재검사 → 익명 정책 모양 → 설치 예산 예약 → 새 후속 task와 실행 결속 → E② 발급과 발급 정책
// 대조 → 송신 직전마다 감독 → 봉인 관찰만 저장. 계정 칸이 있는 실행은 없다(9칸-2a). 원본 근거 digest를 돌려준다.
func (b *urlPreparationRuntime) executeCandidateSessionRound(ctx context.Context, requestID int64, digest string) (evidenceDigest string, resultErr error) {
	phase := "context"
	pool, err := b.candidateDatabase(ctx)
	if err != nil {
		return "", errPreparation
	}
	defer pool.Close()
	var originalTaskID int64
	var approvedStep int
	var latestState, planDigest string
	if pool.QueryRowContext(ctx, `SELECT q.task_id,q.original_evidence_digest,e.step,e.process_state,COALESCE(p.plan_digest,'')
FROM diagnostic_candidate_verification_requests q
JOIN LATERAL (SELECT step,process_state,round FROM diagnostic_candidate_verification_events WHERE request_id=q.id ORDER BY step DESC LIMIT 1) e ON true
LEFT JOIN diagnostic_candidate_verification_round_plans p ON p.request_id=q.id AND p.round=e.round
WHERE q.id=$1 AND q.method='llm/v2'`, requestID).Scan(&originalTaskID, &evidenceDigest, &approvedStep, &latestState, &planDigest) != nil ||
		latestState != "approved" || planDigest != digest {
		// 이 계획의 승인 상태가 아니면 세션을 건드리지 않는다(늦게 온 예약).
		return "", server.ErrCandidateSessionMoved
	}
	// 여기부터 실패는 이 라운드를 고정 사유로 끝낸다. 실행 결속 뒤에는 running 단계를 기대한다.
	expect := approvedStep
	defer func() {
		if resultErr == nil {
			return
		}
		log.Printf("[candidate-session] request %d round failed at %s", requestID, phase)
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(b.ctx), candidateSessionFinishTimeout)
		defer cancel()
		state, reason := candidateLLMFailure(resultErr, ctx.Err())
		if server.EndCandidateSession(cleanup, pool, requestID, expect, state, reason) != nil {
			log.Printf("[candidate-session] request %d failure record unavailable", requestID)
		}
	}()
	ownerReq := diagnosisprep.Request{Version: diagnosisprep.Version, RequestID: "candidate-session-execution-owner", Command: diagnosisprep.AuthorizeTask,
		Principal: "ARTEX", TaskID: strconv.FormatInt(originalTaskID, 10)}
	ownerResp, err := b.endpoint.Call(ctx, ownerReq)
	if err != nil || diagnosisprep.ValidateResponse(ownerReq, ownerResp) != nil || ownerResp.Authorized == nil || !*ownerResp.Authorized ||
		ownerResp.Job == nil || ownerResp.Job.Scope == nil || ownerResp.Job.TaskID != ownerReq.TaskID {
		return "", errPreparation
	}
	phase = "load"
	l, err := b.load("ARTEX", ownerResp.Job.Input)
	if err != nil || l == nil {
		return "", errPreparation
	}
	defer l.clearMaterials()
	if l.productTarget == nil || l.productRegistry == nil {
		return "", errPreparation
	}
	view, err := server.ReadCandidateSession(ctx, pool, requestID)
	if err != nil {
		return "", errPreparation
	}
	if blocked := server.CandidateSessionPlanBlocked(view.Original); blocked != "" {
		if blocked == server.CandidateAccountVerificationUnavailable {
			return "", errCandidateAccountUnavailable
		}
		return "", errPreparation
	}
	phase = "transaction"
	tx, err := pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return "", errPreparation
	}
	defer tx.Rollback()
	var locked int64
	if tx.QueryRowContext(ctx, `SELECT id FROM diagnostic_candidate_verification_requests WHERE id=$1 FOR UPDATE`, requestID).Scan(&locked) != nil {
		return "", errPreparation
	}
	phase = "plan"
	plan, approval, err := server.ReadApprovedCandidateRoundPlan(ctx, tx, requestID, digest)
	if err != nil || plan.TaskID != originalTaskID || ownerResp.Job.Scope.TargetRef != plan.TargetID || l.productTarget.Target.ID != plan.TargetID {
		return "", errPreparation
	}
	budget, recorded := view.Budget()
	if !recorded || view.Latest().Step != approvedStep || view.Latest().State != "approved" ||
		candidateSessionRoundAllowance(budget, view.Usage(time.Now()), plan.MaxRequests) <= 0 {
		return "", errors.Join(errPreparation, diagnosisprep.ErrCandidateBudget)
	}
	currentTarget, _, err := b.product.targets.view("ARTEX", plan.TargetID)
	if err != nil || currentTarget == nil || !server.CandidateRoundPlanStillApproved(time.Now().UTC(), plan, ownerResp.Job.Input, *ownerResp.Job.Scope, *currentTarget) ||
		l.current() != nil {
		return "", errPreparation
	}
	exec := plan.ExecutionPlan()
	// 라운드 계획에는 계정 칸이 없다. 계정을 떼고 익명으로만 보낸다(9칸-2a, 계정 원본은 계획 자체가 없음).
	phase = "account_binding"
	if exec.AccountRef != "" || exec.AuthPreparation != nil || l.prepareAnonymousCandidate(exec) != nil {
		return "", errCandidateAccountUnavailable
	}
	runtimeSeconds, count, err := shapeCandidateLLMPolicy(l, exec, digest)
	if err != nil {
		return "", err
	}
	phase = "budget"
	ledger, ok := b.endpoint.(interface {
		ReserveCandidateBudget(context.Context, string, int64, string) error
		FinishCandidateBudget(int64)
	})
	if !ok || ledger.ReserveCandidateBudget(ctx, ownerReq.TaskID, requestID, evidenceDigest) != nil {
		return "", errPreparation
	}
	defer ledger.FinishCandidateBudget(requestID)
	jobID := fmt.Sprintf("candidate-session-%d-r%d-%s", requestID, approval.Round, digest[:16])
	runRef := "run-" + jobID
	remaining := candidateSessionTimeLeft(budget, view.Usage(time.Now()))
	if remaining <= 0 {
		return "", errors.Join(errPreparation, diagnosisprep.ErrCandidateBudget)
	}
	hard, cancel := context.WithTimeout(ctx, min(time.Duration(runtimeSeconds)*time.Second, remaining))
	defer cancel()
	release, err := b.product.attach(*l.productTarget, jobID, cancel)
	if err != nil {
		return "", errPreparation
	}
	defer release()
	if l.hold() != nil {
		return "", errPreparation
	}
	defer l.releaseInputs()
	phase = "connection"
	if l.prepareTargetConnection(hard, b.resolver, jobID) != nil || l.current() != nil {
		return "", errPreparation
	}
	phase = "task"
	dsnPin, err := l.databasePin()
	if err != nil {
		return "", errPreparation
	}
	runtimePool, err := urlOpenDatabase(hard, b.config, dsnPin)
	if err != nil || checkLaunchDatabaseRole(hard, runtimePool, l.launch) != nil {
		if runtimePool != nil {
			runtimePool.Close()
		}
		return "", errPreparation
	}
	prepared, err := server.PrepareFirstDiagnosisTask(hard, runtimePool, "선택 후보 범용 재현 검증 라운드", "승인된 읽기 행동만 실행", l.launch.ModelProfileID, runtimeSeconds)
	if err != nil {
		runtimePool.Close()
		return "", errPreparation
	}
	issuedScope := transmit.Scope{TaskRef: strconv.FormatInt(prepared.TaskID, 10), RunRef: runRef,
		CaseRef: digest, ResetRef: l.policy.ResetRef, PolicyRef: "policy-" + jobID}
	scopeRaw, err := json.Marshal(issuedScope)
	if err != nil {
		runtimePool.Close()
		return "", errPreparation
	}
	scopeDigest := db.DiagnosticEvidenceDigest(string(scopeRaw))
	if server.BindCandidateRoundExecution(hard, tx, requestID, approval, prepared.TaskID, digest, runRef, scopeDigest) != nil || tx.Commit() != nil {
		if _, err := runtimePool.ExecContext(context.WithoutCancel(ctx), `UPDATE tasks SET status='failed' WHERE id=$1 AND paused AND first_run_at IS NULL`, prepared.TaskID); err != nil {
			log.Printf("[candidate-session] request %d unbound task close failed", requestID)
		}
		runtimePool.Close()
		return "", errPreparation
	}
	expect = approvedStep + 1
	phase = "authority_issue"
	launch, err := b.issueSelectedCandidate(l, jobID, prepared)
	if err != nil {
		runtimePool.Close()
		return "", errPreparation
	}
	phase = "authority_validation"
	rawPolicy, _, err := urlReadPin(launch.HTTP.PolicyFile, 256<<10, false)
	var issued server.E2HTTPFilePolicy
	if err != nil || e2config.StrictJSON(rawPolicy, &issued) != nil || len(issued.Rules) != count ||
		issued.CaseRef != digest || issued.RunRef != issuedScope.RunRef || issued.ResetRef != issuedScope.ResetRef ||
		issued.PolicyRef != issuedScope.PolicyRef || issued.SelectedAccountRef != "" || issued.Auth != nil || issued.E3WriteConsent || issued.E3Resettable ||
		issued.Limits.E3ConfirmationRequests == nil || *issued.Limits.E3ConfirmationRequests != 0 || !issuedCandidateRulesMatch(issued, exec.Actions) {
		clear(rawPolicy)
		runtimePool.Close()
		return "", errPreparation
	}
	clear(rawPolicy)
	phase = "manager"
	manager, err := server.NewFirstDiagnosisManager(hard, launch.DataDir, runtimePool)
	if err != nil {
		runtimePool.Close()
		return "", errPreparation
	}
	defer manager.Close()
	checkCurrent := func(call context.Context, current server.CandidateRoundPlan) error {
		if l.current() != nil || call == nil || call.Err() != nil {
			return errPreparation
		}
		fresh, err := b.endpoint.Call(call, ownerReq)
		if err != nil || diagnosisprep.ValidateResponse(ownerReq, fresh) != nil || fresh.Authorized == nil || !*fresh.Authorized ||
			fresh.Job == nil || fresh.Job.Scope == nil || fresh.Job.TaskID != ownerReq.TaskID {
			return errPreparation
		}
		target, _, err := b.product.targets.view("ARTEX", current.TargetID)
		if err != nil || target == nil || !server.CandidateRoundPlanStillApproved(time.Now(), current, fresh.Job.Input, *fresh.Job.Scope, *target) {
			return errPreparation
		}
		var latest string
		var round int
		if pool.QueryRowContext(call, `SELECT process_state,round FROM diagnostic_candidate_verification_events WHERE request_id=$1 ORDER BY step DESC LIMIT 1`, requestID).
			Scan(&latest, &round) != nil || latest != "running" || round != current.Round {
			return errPreparation
		}
		freshView, err := server.ReadCandidateSession(call, pool, requestID)
		if err != nil || candidateSessionTimeLeft(budget, freshView.Usage(time.Now())) <= 0 {
			return errPreparation
		}
		return nil
	}
	phase = "supervisor"
	guard, err := server.NewCandidateSessionExecutionSupervisor(hard, runtimePool, requestID, prepared.TaskID, approval.Round, digest, checkCurrent)
	if err != nil {
		return "", errPreparation
	}
	var selectedLogin candidateSelectedLoginCapture
	options := candidateLLMStartOptions(launch)
	options.Supervisor = guard
	options.Hooks = server.FirstDiagnosisHTTPHooks{HostSocket: launch.E2HostSocket, CheckAuthority: func() error { return checkCurrent(hard, plan) },
		SelectedLogin: selectedLogin.record, SelectedAuthCheck: selectedLogin.checked}
	phase = "e2_execution"
	observations, err := server.ExecuteSelectedCandidateActions(hard, manager, options, prepared.TaskID, runRef, exec)
	if err != nil {
		return "", errPreparation
	}
	phase = "evidence_commit"
	finish, stop := context.WithTimeout(context.WithoutCancel(ctx), candidateSessionFinishTimeout)
	defer stop()
	if err := server.CompleteCandidateSessionEvidence(finish, pool, requestID, prepared.TaskID, digest, runRef, observations); err != nil {
		return "", errPreparation
	}
	return evidenceDigest, nil
}
