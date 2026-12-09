package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"reflect"
	"sort"
	"strconv"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e2config"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/server"
	"github.com/Autumn-27/artex/transmit"
)

const candidateLLMEmptySourcesDigest = "4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945"

func candidateLLMRuntimeSeconds(planSeconds int, installedSeconds, workerTimeoutMS int64) int {
	if planSeconds < 1 || installedSeconds < 1 {
		return 0
	}
	seconds := min(planSeconds, int(installedSeconds))
	if workerTimeoutMS > 0 {
		seconds = min(seconds, int(workerTimeoutMS/1000))
	}
	return seconds
}

func candidateLLMReadRule(ref, origin, connectIP, spki string, action server.CandidateLLMPlanAction) server.E2HTTPFileRule {
	queryKeys := make([]string, 0, len(action.Query))
	for key := range action.Query {
		queryKeys = append(queryKeys, key)
	}
	sort.Strings(queryKeys)
	return server.E2HTTPFileRule{Ref: ref, Origin: origin, ConnectIP: connectIP,
		PathPrefix: action.ExactPath, PathMatch: "exact", PathScopeRef: ref, Methods: []string{action.Method},
		ExactQuery: server.CandidateActionQuery(action.Query), RequestHeaders: action.Headers, StrictHeaders: true,
		ApprovalDisplay: server.RequestApprovalDisplay{QueryKeys: queryKeys, JSONFields: []string{}},
		TLSSPKISHA256:   spki}
}

func (b *urlPreparationRuntime) scheduleCandidateLLMExecution(ctx context.Context, idText, digest string) (string, error) {
	id, err := strconv.ParseInt(idText, 10, 64)
	if b == nil || b.ctx == nil || b.ctx.Err() != nil || err != nil || id <= 0 || strconv.FormatInt(id, 10) != idText {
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
	if _, err := server.ReadApprovedCandidateLLMPlan(ctx, tx, id, digest); err != nil || tx.Commit() != nil {
		return "", errPreparation
	}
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
	bounded, cancel := context.WithTimeout(b.ctx, 270*time.Second)
	b.candidateWorkers[id] = cancel
	b.candidateWG.Add(1)
	go func() {
		defer b.candidateWG.Done()
		defer func() { b.mu.Lock(); delete(b.candidateWorkers, id); b.mu.Unlock() }()
		defer cancel()
		if err := b.executeCandidateLLMVerification(bounded, id, digest); errors.Is(err, errCandidateAuthUnconfirmed) {
			log.Printf("[candidate-llm-execution] request %d ended without authentication contrast", id)
			return
		} else if err != nil {
			log.Printf("[candidate-llm-execution] request %d ended without sealed evidence", id)
			return
		}
		if err := b.executeCandidateLLMAssessment(bounded, id); err != nil {
			log.Printf("[candidate-llm-assessment] request %d ended without a verified verdict", id)
		}
	}()
	return "scheduled", nil
}

func (b *urlPreparationRuntime) executeCandidateLLMVerification(ctx context.Context, requestID int64, digest string) (resultErr error) {
	phase := "context"
	// failReason은 실패 사건의 고정 사유다(인증 준비 변경·실패처럼 원인을 아는 경우). 비면 기존 사유다.
	failReason := ""
	// learnedPlan은 verified 학습 로그인 계획(v2)인지, learnedRef는 그 계정 선택 로그인 예약 참조(예약했을 때만)다.
	learnedPlan, learnedRef := false, ""
	pool, err := b.candidateDatabase(ctx)
	if err != nil {
		return errPreparation
	}
	defer pool.Close()
	defer func() {
		if resultErr == nil || errors.Is(resultErr, errCandidateAuthUnconfirmed) {
			return
		}
		log.Printf("[candidate-llm-execution] request %d failed at %s", requestID, phase)
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(b.ctx), 10*time.Second)
		defer cancel()
		state, reason := candidateLLMFailure(resultErr, ctx.Err())
		if reason == "candidate_execution_unavailable" && failReason != "" {
			reason = failReason
		}
		if candidateLLMTerminalEvent(cleanup, pool, requestID, state, reason) != nil {
			log.Printf("[candidate-llm-execution] request %d failure record unavailable", requestID)
		}
	}()
	var originalTaskID int64
	var evidenceDigest string
	if pool.QueryRowContext(ctx, `SELECT task_id,original_evidence_digest FROM diagnostic_candidate_verification_requests
WHERE id=$1 AND method='llm/v1'`, requestID).Scan(&originalTaskID, &evidenceDigest) != nil {
		return errPreparation
	}
	ownerReq := diagnosisprep.Request{Version: diagnosisprep.Version, RequestID: "candidate-llm-execution-owner", Command: diagnosisprep.AuthorizeTask,
		Principal: "ARTEX", TaskID: strconv.FormatInt(originalTaskID, 10)}
	ownerResp, err := b.endpoint.Call(ctx, ownerReq)
	if err != nil || diagnosisprep.ValidateResponse(ownerReq, ownerResp) != nil || ownerResp.Authorized == nil || !*ownerResp.Authorized ||
		ownerResp.Job == nil || ownerResp.Job.Scope == nil || ownerResp.Job.TaskID != ownerReq.TaskID {
		return errPreparation
	}
	phase = "load"
	l, err := b.load("ARTEX", ownerResp.Job.Input)
	if err != nil || l == nil {
		var loadCode urlPreparationError
		if errors.As(err, &loadCode) {
			log.Printf("[candidate-llm-execution] request %d load refused: %s", requestID, loadCode)
		}
		return errPreparation
	}
	defer l.clearMaterials()
	if l.productTarget == nil || l.productRegistry == nil {
		log.Printf("[candidate-llm-execution] request %d product binding missing: target=%t registry=%t", requestID,
			l.productTarget != nil, l.productRegistry != nil)
		return errPreparation
	}
	phase = "transaction"
	tx, err := pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return errPreparation
	}
	defer tx.Rollback()
	phase = "approval_event"
	var approvalEventID int64
	if tx.QueryRowContext(ctx, `SELECT e.id FROM diagnostic_candidate_verification_requests q
JOIN diagnostic_candidate_verification_events e ON e.request_id=q.id AND e.step=5 AND e.process_state='approved'
WHERE q.id=$1 FOR UPDATE OF q`, requestID).Scan(&approvalEventID) != nil {
		return errPreparation
	}
	phase = "plan"
	plan, err := server.ReadApprovedCandidateLLMPlan(ctx, tx, requestID, digest)
	if err != nil || plan.TaskID != originalTaskID || ownerResp.Job.Scope.TargetRef != plan.TargetID || l.productTarget.Target.ID != plan.TargetID {
		return errPreparation
	}
	currentTarget, _, err := b.product.targets.view("ARTEX", plan.TargetID)
	if err != nil || currentTarget == nil || !server.CandidateLLMPlanStillApproved(time.Now().UTC(), plan, ownerResp.Job.Input, *ownerResp.Job.Scope, *currentTarget) || l.current() != nil {
		return errPreparation
	}
	// 9칸-2a 이전의 승인 계획을 다시 읽어도 계정 준비나 후속 송신을 시작하지 않는다.
	if plan.AccountRef != "" || plan.AuthPreparation != nil {
		return errCandidateAccountUnavailable
	}
	phase = "account_binding"
	if plan.AccountRef != "" && plan.AuthPreparation != nil && plan.AuthPreparation.Kind != "" {
		learnedPlan = true
		// 학습 로그인 계획(v2): 지금 고른 verified 방법·검증 사건이 승인한 그대로일 때만 그 계정 하나를 싣는다. 9칸으로 대신하지 않는다.
		if reason := b.bindCandidateLearnedAccount(l, plan); reason != "" {
			failReason = reason
			return errPreparation
		}
	} else if bindCandidateLLMAccount(l, plan) != nil {
		if plan.AccountRef != "" {
			failReason = "candidate_auth_preparation_changed"
		}
		return errPreparation
	}
	runtimeSeconds, count, err := shapeCandidateLLMPolicy(l, plan, digest)
	if err != nil {
		return err
	}
	phase = "budget"
	// 계정 판본을 먼저 대조한 뒤 설치 예산을 예약한다. 실패하면 새 대상 송신 없이 끝난다.
	ledger, ok := b.endpoint.(interface {
		ReserveCandidateBudget(context.Context, string, int64, string) error
		FinishCandidateBudget(int64)
	})
	if !ok || ledger.ReserveCandidateBudget(ctx, ownerReq.TaskID, requestID, evidenceDigest) != nil {
		return errPreparation
	}
	defer ledger.FinishCandidateBudget(requestID)
	jobID := fmt.Sprintf("candidate-llm-%d-%s", requestID, digest[:16])
	runRef := "run-" + jobID
	hard, cancel := context.WithTimeout(ctx, time.Duration(runtimeSeconds)*time.Second)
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
	phase = "connection"
	if l.prepareTargetConnection(hard, b.resolver, jobID) != nil || l.current() != nil {
		return errPreparation
	}
	phase = "task"
	dsnPin, err := l.databasePin()
	if err != nil {
		return errPreparation
	}
	runtimePool, err := urlOpenDatabase(hard, b.config, dsnPin)
	if err != nil || checkLaunchDatabaseRole(hard, runtimePool, l.launch) != nil {
		if runtimePool != nil {
			runtimePool.Close()
		}
		return errPreparation
	}
	prepared, err := server.PrepareFirstDiagnosisTask(hard, runtimePool, "선택 비 IDOR 후보 추가 검증", "승인된 읽기 행동만 실행", l.launch.ModelProfileID, runtimeSeconds)
	if err != nil {
		runtimePool.Close()
		return errPreparation
	}
	issuedScope := transmit.Scope{TaskRef: strconv.FormatInt(prepared.TaskID, 10), RunRef: runRef,
		CaseRef: digest, ResetRef: l.policy.ResetRef, PolicyRef: "policy-" + jobID}
	scopeRaw, err := json.Marshal(issuedScope)
	if err != nil {
		runtimePool.Close()
		return errPreparation
	}
	scopeDigest := db.DiagnosticEvidenceDigest(string(scopeRaw))
	_, err = tx.ExecContext(hard, `INSERT INTO diagnostic_candidate_verification_executions
(request_id,followup_task_id,approval_event_id,plan_digest,run_ref,scope_digest) VALUES($1,$2,$3,$4,$5,$6)`, requestID, prepared.TaskID, approvalEventID, digest, runRef, scopeDigest)
	if err == nil {
		_, err = tx.ExecContext(hard, `INSERT INTO diagnostic_candidate_verification_events
(request_id,step,process_state,reason,sources,sources_digest,rule_version,execution_ref)
VALUES($1,6,'running','execution_started','[]'::json,$2,'selected/llm-v1',$3)`, requestID, candidateLLMEmptySourcesDigest, runRef)
	}
	if err != nil || tx.Commit() != nil {
		_, _ = runtimePool.ExecContext(context.WithoutCancel(ctx), `UPDATE tasks SET status='failed' WHERE id=$1 AND paused AND first_run_at IS NULL`, prepared.TaskID)
		runtimePool.Close()
		return errPreparation
	}
	phase = "authority_issue"
	launch, err := b.issueSelectedCandidate(l, jobID, prepared)
	if err != nil {
		runtimePool.Close()
		return errPreparation
	}
	phase = "authority_validation"
	rawPolicy, _, err := urlReadPin(launch.HTTP.PolicyFile, 256<<10, false)
	var issued server.E2HTTPFilePolicy
	if err != nil || e2config.StrictJSON(rawPolicy, &issued) != nil || len(issued.Rules) != count ||
		issued.CaseRef != digest || issued.RunRef != issuedScope.RunRef || issued.ResetRef != issuedScope.ResetRef ||
		issued.PolicyRef != issuedScope.PolicyRef || issued.SelectedAccountRef != plan.AccountRef || issued.E3WriteConsent || issued.E3Resettable ||
		issued.Limits.E3ConfirmationRequests == nil || *issued.Limits.E3ConfirmationRequests != 0 {
		clear(rawPolicy)
		runtimePool.Close()
		return errPreparation
	}
	if (plan.AccountRef == "") != (issued.Auth == nil) || issued.Auth != nil && plan.AuthPreparation != nil && plan.AuthPreparation.Kind != "" &&
		(issued.Auth.LearnedMethod == nil || issued.Auth.LearnedMethod.Digest() != plan.AuthPreparation.LoginDigest) {
		clear(rawPolicy)
		runtimePool.Close()
		return errPreparation
	}
	if !issuedCandidateRulesMatch(issued, plan.Actions) {
		clear(rawPolicy)
		runtimePool.Close()
		return errPreparation
	}
	clear(rawPolicy)
	phase = "manager"
	manager, err := server.NewFirstDiagnosisManager(hard, launch.DataDir, runtimePool)
	if err != nil {
		runtimePool.Close()
		return errPreparation
	}
	defer manager.Close()
	checkCurrent := func(call context.Context, current server.CandidateLLMPlan) error {
		if l.current() != nil || call == nil || call.Err() != nil {
			return errPreparation
		}
		fresh, err := b.endpoint.Call(call, ownerReq)
		if err != nil || diagnosisprep.ValidateResponse(ownerReq, fresh) != nil || fresh.Authorized == nil || !*fresh.Authorized ||
			fresh.Job == nil || fresh.Job.Scope == nil || fresh.Job.TaskID != ownerReq.TaskID {
			return errPreparation
		}
		target, _, err := b.product.targets.view("ARTEX", current.TargetID)
		if err != nil || target == nil || !server.CandidateLLMPlanStillApproved(time.Now(), current, fresh.Job.Input, *fresh.Job.Scope, *target) {
			return errPreparation
		}
		if current.AuthPreparation != nil && current.AuthPreparation.Kind != "" {
			// 송신 직전마다 학습 방법·출처 수준·준비 경로가 승인한 그대로인지 다시 본다(대상 재승인·자격 변경·방법 변경·
			// 원본 회차 기록 유실이면 멈춤). 새 방법을 자동으로 골라 보내지 않는다.
			if !b.candidateLearnedLoginCurrent(current, learnedRef) {
				return errPreparation
			}
		} else if current.AuthPreparation != nil {
			login, loginErr := b.product.targets.targetLogin("ARTEX", current.TargetID)
			if loginErr != nil || login == nil || login.Method != current.AuthPreparation.Method || login.Path != current.AuthPreparation.ExactPath ||
				server.CandidateLoginDigest(*login) != current.AuthPreparation.LoginDigest {
				return errPreparation
			}
		}
		var latest string
		if pool.QueryRowContext(call, `SELECT process_state FROM diagnostic_candidate_verification_events WHERE request_id=$1 ORDER BY step DESC LIMIT 1`, requestID).Scan(&latest) != nil || latest != "running" {
			return errPreparation
		}
		return nil
	}
	var selectedLogin candidateSelectedLoginCapture
	if learnedPlan {
		// 송신 전에 그 계정의 선택 로그인을 계정 저널에 예약한다(한 번에 하나, 결과를 남긴 뒤에만 닫음). 예약하지 못하면
		// 보내지 않는다. 이후 송신 직전 확인은 이 예약을 잡은 실행만 통과한다.
		phase = "login_reservation"
		ref := candidateLoginReservationRefFor(requestID)
		account, reason := b.product.reserveCandidateLearnedLogin("ARTEX", plan.TargetID, plan.AccountRef, plan.AuthPreparation.VerifiedRef, ref)
		if reason != "" {
			failReason = candidateReservationFailReason(reason)
			return errPreparation
		}
		learnedRef = ref
		defer func() {
			finished, cleared := selectedLogin.classify()
			if err := b.product.targets.finishCandidateLogin(plan.TargetID, account.label, ref, finished, cleared); err != nil {
				// 결과를 남기지 못하면 예약이 열린 채로 남아 이 계정의 다음 선택 검증을 막는다(fail-closed).
				log.Printf("[candidate-llm-execution] request %d login reservation close failed", requestID)
			} else if cleared != "" {
				log.Printf("[candidate-llm-execution] request %d verified cleared: %s", requestID, cleared)
			}
		}()
	}
	phase = "supervisor"
	guard, err := server.NewCandidateLLMExecutionSupervisor(hard, runtimePool, requestID, prepared.TaskID, digest, checkCurrent)
	if err != nil {
		return errPreparation
	}
	options := candidateLLMStartOptions(launch)
	options.Supervisor = guard
	options.Hooks = server.FirstDiagnosisHTTPHooks{HostSocket: launch.E2HostSocket, CheckAuthority: func() error { return checkCurrent(hard, plan) },
		SelectedLogin: selectedLogin.record, SelectedAuthCheck: selectedLogin.checked}
	phase = "e2_execution"
	observations, err := server.ExecuteSelectedCandidateActions(hard, manager, options, prepared.TaskID, runRef, plan)
	selectedLogin.refused(server.CandidateFirstReadReason(err))
	finish, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer stop()
	if learnedPlan && server.CandidateFirstReadReason(err) == server.CandidateAuthContrastMissing {
		// 승인한 관찰은 다 받았지만 인증 대조가 서지 않았다. 받은 관찰을 이력에 남기고 실행을 끝낸다. 마지막 모델은 부르지 않고
		// 판정을 만들지 않는다(후보는 기존 판정 그대로, 계약 §6). 남기지 못하면 관찰 참조 없이 다른 실패처럼
		// (candidate_execution_unavailable) 끝난다. 예약 종료(verified 유지)는 저장과 별개다.
		phase = "unconfirmed_commit"
		if err := server.CompleteCandidateLLMAuthUnconfirmed(finish, pool, requestID, prepared.TaskID, digest, runRef, observations); err != nil {
			return errPreparation
		}
		return errCandidateAuthUnconfirmed
	}
	if err != nil {
		failReason = server.CandidateAuthFailureReason(err)
		return errPreparation
	}
	phase = "evidence_commit"
	if err := server.CompleteCandidateLLMEvidence(finish, pool, requestID, prepared.TaskID, digest, runRef, observations); err != nil {
		return errPreparation
	}
	return nil
}

// issuedCandidateRulesMatch는 발급된 E② 정책의 앞 규칙들이 계획 행동과 하나씩 정확히 같은지다(정확한 경로·질의·헤더·메서드,
// 목적·자격 없음). llm/v1 실행과 llm/v2 라운드 실행이 같은 검사를 쓴다.
func issuedCandidateRulesMatch(issued server.E2HTTPFilePolicy, actions []server.CandidateLLMPlanAction) bool {
	if len(issued.Rules) < len(actions) {
		return false
	}
	for i, action := range actions {
		rule := issued.Rules[i]
		if rule.Purpose != "" || rule.Credentials != nil || rule.PathMatch != "exact" || rule.PathPrefix != action.ExactPath ||
			rule.ExactQuery != server.CandidateActionQuery(action.Query) || !maps.Equal(rule.RequestHeaders, action.Headers) || !rule.StrictHeaders ||
			len(rule.Methods) != 1 || rule.Methods[0] != action.Method {
			return false
		}
	}
	return true
}

// prepareAnonymousCandidate는 원래 관찰이 익명인 후보(계획에 계정 참조 없음)의 실행 준비다. 계정 준비 계획이 붙어 있으면
// 거부하고, 결속 계정을 뗀다(detachAccounts — 자격 사본은 읽기 전용 후속 실행의 권한 디렉터리에 들어가면 안 된다). 계정이
// 등록된 대상의 익명 후보도 이 길로 돈다(시연 경로: 외부 모델 설치에서도 인증 칸 없는 정책이라 호스트가 받는다).
func (l *urlLoadedProfile) prepareAnonymousCandidate(plan server.CandidateLLMPlan) error {
	if plan.AccountRef != "" || plan.AuthPreparation != nil {
		return errPreparation
	}
	if _, err := l.detachAccounts(); err != nil {
		return errPreparation
	}
	return nil
}

// candidateLLMStartOptions는 선택 검증(#950) 실행의 E② 호스트 시작 옵션이다(감독 · 훅은 부르는 쪽이 채운다). 시험 계정 동의
// 칸(ExternalTestAccounts)은 싣지 않는다: 외부 모델 설치에서 계정 붙은 #950은 호스트가 받지 않는다(측정 뒤 동의 칸).
func candidateLLMStartOptions(launch launchConfig) server.FirstDiagnosisHTTPStartOptions {
	return server.FirstDiagnosisHTTPStartOptions{Host: server.FirstDiagnosisHTTPHostConfig{PolicyFile: launch.HTTP.PolicyFile,
		AuthorityFile: launch.HTTP.AuthorityFile, AuthorityRoot: launch.HTTP.AuthorityRoot}, SkillDir: launch.SkillDir, DataDir: launch.DataDir, KeyDir: launch.KeyDir,
		LocalLLMManifestPath: launch.LocalLLMManifestPath, ModelExecutionMode: launch.ModelExecutionMode, OpenRouterManifestPath: launch.OpenRouterManifestPath,
		CleanupTimeout: time.Duration(launch.ShutdownTimeoutSeconds) * time.Second}
}

func candidateLLMTerminalEvent(ctx context.Context, pool *sql.DB, requestID int64, state, reason string) error {
	if ctx == nil || pool == nil || requestID <= 0 || state != "failed" && state != "cancelled" && state != "expired" {
		return errPreparation
	}
	tx, err := pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return errPreparation
	}
	defer tx.Rollback()
	var step int
	var previousState, runRef string
	err = tx.QueryRowContext(ctx, `SELECT e.step,e.process_state,COALESCE(x.run_ref,'') FROM diagnostic_candidate_verification_requests q
JOIN LATERAL (SELECT step,process_state FROM diagnostic_candidate_verification_events WHERE request_id=q.id ORDER BY step DESC LIMIT 1) e ON true
LEFT JOIN diagnostic_candidate_verification_executions x ON x.request_id=q.id
WHERE q.id=$1 AND q.method='llm/v1' FOR UPDATE OF q`, requestID).Scan(&step, &previousState, &runRef)
	if err != nil {
		return errPreparation
	}
	if previousState != "approved" && previousState != "running" && previousState != "evidence_ready" && previousState != "assessing" {
		return tx.Commit()
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO diagnostic_candidate_verification_events
(request_id,step,process_state,reason,sources,sources_digest,rule_version,execution_ref)
VALUES($1,$2,$3,$4,'[]'::json,$5,'selected/llm-v1',$6)`, requestID, step+1, state, reason, candidateLLMEmptySourcesDigest, runRef); err != nil {
		return errPreparation
	}
	return tx.Commit()
}

// Persist revocation before interrupting the worker; E² admissions inspect
// the latest event and reject every later target send.
func (b *urlPreparationRuntime) cancelCandidateLLMExecution(ctx context.Context, idText, digest string) (string, error) {
	id, err := strconv.ParseInt(idText, 10, 64)
	if b == nil || err != nil || id <= 0 || strconv.FormatInt(id, 10) != idText || len(digest) != 64 {
		return "", errPreparation
	}
	pool, err := b.candidateDatabase(ctx)
	if err != nil {
		return "", errPreparation
	}
	defer pool.Close()
	var storedDigest, state string
	if pool.QueryRowContext(ctx, `SELECT p.plan_digest,e.process_state FROM diagnostic_candidate_verification_requests q
JOIN diagnostic_candidate_verification_plans p ON p.request_id=q.id
JOIN LATERAL (SELECT process_state FROM diagnostic_candidate_verification_events WHERE request_id=q.id ORDER BY step DESC LIMIT 1) e ON true
WHERE q.id=$1 AND q.method='llm/v1'`, id).Scan(&storedDigest, &state) != nil || storedDigest != digest {
		return "", errPreparation
	}
	if state == "cancelled" || state == "expired" || state == "failed" || state == "completed" || state == "rejected" {
		return state, nil
	}
	if state != "approved" && state != "running" && state != "evidence_ready" && state != "assessing" {
		return "", errPreparation
	}
	if candidateLLMTerminalEvent(ctx, pool, id, "cancelled", "candidate_execution_cancelled") != nil {
		return "", errPreparation
	}
	b.mu.RLock()
	cancel := b.candidateWorkers[id]
	b.mu.RUnlock()
	if cancel != nil {
		cancel()
	}
	return "cancelled", nil
}

// No bound E² execution is replayed after a restart. Its send outcome may be
// unknown; release the interrupted task and retain its immutable audit trail.
func (b *urlPreparationRuntime) recoverCandidateLLMExecutions(ctx context.Context, pool *sql.DB) error {
	rows, err := pool.QueryContext(ctx, `SELECT q.id,q.task_id,p.plan_digest,p.expires_at,e.process_state,x.followup_task_id,t.exploration_id
FROM diagnostic_candidate_verification_requests q
JOIN diagnostic_candidate_verification_plans p ON p.request_id=q.id
JOIN LATERAL (SELECT process_state FROM diagnostic_candidate_verification_events WHERE request_id=q.id ORDER BY step DESC LIMIT 1) e ON true
LEFT JOIN diagnostic_candidate_verification_executions x ON x.request_id=q.id AND x.plan_digest=p.plan_digest
LEFT JOIN tasks t ON t.id=x.followup_task_id AND t.deleted_at IS NULL
	WHERE q.method='llm/v1' AND e.process_state IN ('approved','running','evidence_ready','assessing') ORDER BY q.id LIMIT 1025`)
	if err != nil {
		return errPreparation
	}
	type pending struct {
		id, originalTask  int64
		digest, state     string
		expires           time.Time
		task, exploration sql.NullInt64
	}
	var items []pending
	for rows.Next() {
		var item pending
		if rows.Scan(&item.id, &item.originalTask, &item.digest, &item.expires, &item.state, &item.task, &item.exploration) != nil {
			rows.Close()
			return errPreparation
		}
		items = append(items, item)
	}
	err = rows.Err()
	rows.Close()
	if err != nil || len(items) > 1024 {
		return errPreparation
	}
	for _, item := range items {
		if item.state == "assessing" {
			if candidateLLMTerminalEvent(ctx, pool, item.id, "failed", "final_model_interrupted") != nil {
				return errPreparation
			}
			continue
		}
		if item.state == "evidence_ready" {
			if !item.task.Valid || !item.exploration.Valid || item.exploration.Int64 <= 0 {
				return errPreparation
			}
			if _, err := b.scheduleCandidateLLMAssessment(ctx, item.id); err != nil {
				log.Printf("[candidate-llm-assessment] request %d recovery schedule unavailable", item.id)
			}
			continue
		}
		if item.state == "running" && (!item.task.Valid || !item.exploration.Valid || item.exploration.Int64 <= 0) {
			return errPreparation
		}
		if item.task.Valid {
			if !item.exploration.Valid {
				return errPreparation
			}
			if _, err := server.ReleaseInterruptedFirstDiagnosisTasks(ctx, pool, item.originalTask,
				[]server.FirstDiagnosisBoundTask{{TaskID: item.task.Int64, ExplorationID: item.exploration.Int64}}); err != nil {
				return errPreparation
			}
			if candidateLLMTerminalEvent(ctx, pool, item.id, "failed", "candidate_execution_unavailable") != nil {
				return errPreparation
			}
			continue
		}
		if !time.Now().Before(item.expires) {
			if candidateLLMTerminalEvent(ctx, pool, item.id, "expired", "candidate_execution_timeout") != nil {
				return errPreparation
			}
			continue
		}
		if _, err := b.scheduleCandidateLLMExecution(ctx, strconv.FormatInt(item.id, 10), item.digest); err != nil {
			log.Printf("[candidate-llm-execution] request %d recovery schedule unavailable", item.id)
		}
	}
	return nil
}

// candidateLLMPasswordResponse는 선택 후보 검증 실행의 비밀번호 응답 정책이다. 9칸 인증 준비와 학습 로그인이 같은 값을 쓴다.
const candidateLLMPasswordResponse = e2proxy.PasswordResponseModelVisible

// candidateLearnedLoginCurrent는 승인한 학습 로그인 준비가 지금 고른 verified 방법·검증 사건과 같은지다(값 없음, 원본 회차
// 기록 재대조 포함). holder는 송신 중인 실행의 예약 참조다(실행 전 확인은 빈 값: 다른 실행이 잡은 예약이 있으면 거짓).
func (b *urlPreparationRuntime) candidateLearnedLoginCurrent(plan server.CandidateLLMPlan, holder string) bool {
	return b.candidateLearnedLoginRefusal(plan, holder) == ""
}

// candidateLearnedLoginRefusal은 candidateLearnedLoginCurrent의 거절 사유다(같으면 빈 값).
func (b *urlPreparationRuntime) candidateLearnedLoginRefusal(plan server.CandidateLLMPlan, holder string) string {
	if b == nil || b.product == nil || plan.AuthPreparation == nil || plan.AccountRef == "" {
		return candidateReasonUnverified
	}
	choice := b.product.candidateLogin("ARTEX", plan.TargetID, plan.AccountRef, holder)
	if choice.Source != diagnosisprep.CandidateLoginLearned || choice.Method == nil {
		if choice.Reason == "" {
			return candidateReasonUnverified
		}
		return choice.Reason
	}
	if !reflect.DeepEqual(server.CandidateLearnedAuthPreparation(server.CandidateLearnedLogin{Method: *choice.Method, Trust: choice.Trust,
		VerifiedRef: choice.VerifiedRef}), plan.AuthPreparation) {
		return candidateReasonUnverified
	}
	return ""
}

// candidateReservationFailReason은 학습 로그인 예약·확인 거절의 실행 실패 사유다. 진행 중·미해결 예약은 따로, 나머지(검증
// 해제·판본·방법 변경)는 인증 준비 변경이다.
func candidateReservationFailReason(reason string) string {
	switch reason {
	case candidateReasonInProgress:
		return "candidate_login_in_progress"
	case candidateReasonUnresolved:
		return "candidate_login_unresolved"
	}
	return "candidate_auth_preparation_changed"
}

// bindCandidateLearnedAccount는 학습 로그인 계획의 계정 하나만 실행에 싣는다. 9칸이 없는 대상도 그 계정 자격 보호 파일을
// 따로 읽는다. 다른 계정 자격 사본은 메모리에서 지운다. 실패면 고정 사유다.
func (b *urlPreparationRuntime) bindCandidateLearnedAccount(l *urlLoadedProfile, plan server.CandidateLLMPlan) string {
	if reason := b.candidateLearnedLoginRefusal(plan, ""); reason != "" {
		return candidateReservationFailReason(reason)
	}
	choice := b.product.candidateLogin("ARTEX", plan.TargetID, plan.AccountRef, "")
	account, reason := b.product.targets.candidateAccount("ARTEX", plan.TargetID, plan.AccountRef)
	if reason != "" || choice.Method == nil || server.CandidateAccountRevision(account.label, account.credential) != plan.AccountRef {
		return "candidate_auth_preparation_changed"
	}
	raw, pin, err := account.material()
	if err != nil {
		return "candidate_auth_preparation_changed"
	}
	if l.policy.Auth != nil {
		for _, other := range l.policy.Auth.Accounts {
			if stale := l.materials[other.Credential.File]; stale != nil {
				clear(stale)
				delete(l.materials, other.Credential.File)
			}
		}
	}
	if l.materials == nil {
		l.materials = map[string][]byte{}
	}
	if stale := l.materials[pin.File]; stale != nil {
		clear(stale)
	}
	l.materials[pin.File] = raw
	m := choice.Method.Clone()
	auth := &server.E2HTTPFileAuth{RuleRef: "auth-login", LearnedMethod: &m, PasswordResponse: candidateLLMPasswordResponse,
		Accounts: []server.E2HTTPFileAuthAccount{{Label: account.label, Credential: pin}}}
	if m.NeedsPrep() {
		auth.PrepRuleRef = "auth-login-prep"
	}
	l.policy.Auth = auth
	l.policy.HeaderMode = e2proxy.HeaderTestAccountPassthrough
	l.productAccounts = []productRunAccount{{Label: account.label, CredentialSHA256: account.credential, credentialPath: account.path}}
	l.policy.SelectedAccountRef = plan.AccountRef
	return ""
}

// bindCandidateLLMAccount는 승인 계획의 계정 결속대로 이 실행의 인증 자료를 좁힌다. 익명 계획이면 결속 계정을 떼고
// preserve로 묶는다(prepareAnonymousCandidate — 외부 계정 동의도 끄고, 사본이 남으면 닫힌 쪽). 계정 계획이면 계획의 계정
// 판본(라벨·자격 해시)과 정확히 같은 계정 하나만 남기고 다른 계정 자격 사본은 메모리에서 지운다.
// 비밀번호 응답 정책은 일반 제품 진단과 같은 model_visible_v1이다(절대규칙 2, 2026-11-26 DLP 폐기):
// 이전 mask_spans_v1은 짧은(6바이트 미만) 비밀번호 계정의 인증 준비를 막고, 비밀번호가 비친 응답이나 구간 가림이 다루지
// 못하는 응답(압축·부분·지원하지 않는 형식)을 보류해 관찰을 잃게 했다. 우리 제어 비밀·E③ 표식 가림은 정책과 상관없다.
func bindCandidateLLMAccount(l *urlLoadedProfile, plan server.CandidateLLMPlan) error {
	if plan.AccountRef == "" {
		return l.prepareAnonymousCandidate(plan)
	}
	if l.policy.Auth != nil && l.policy.Auth.Login == nil {
		return errCandidateAccountUnavailable
	}
	if l.policy.Auth == nil || plan.AuthPreparation == nil || l.policy.HeaderMode != e2proxy.HeaderTestAccountPassthrough ||
		l.policy.Auth.Login.Method != plan.AuthPreparation.Method || l.policy.Auth.Login.Path != plan.AuthPreparation.ExactPath ||
		server.CandidateLoginDigest(*l.policy.Auth.Login) != plan.AuthPreparation.LoginDigest {
		return errPreparation
	}
	var selected *server.E2HTTPFileAuthAccount
	var selectedRun *productRunAccount
	for i := range l.policy.Auth.Accounts {
		account := &l.policy.Auth.Accounts[i]
		if server.CandidateAccountRevision(account.Label, account.Credential.SHA256) == plan.AccountRef {
			if selected != nil {
				return errPreparation
			}
			selected = account
		}
	}
	for i := range l.productAccounts {
		account := &l.productAccounts[i]
		if server.CandidateAccountRevision(account.Label, account.CredentialSHA256) == plan.AccountRef {
			selectedRun = account
		}
	}
	if selected == nil || selectedRun == nil || selected.Label != selectedRun.Label ||
		selected.Credential.SHA256 != selectedRun.CredentialSHA256 {
		return errPreparation
	}
	for _, account := range l.policy.Auth.Accounts {
		if account.Label != selected.Label {
			if raw := l.materials[account.Credential.File]; raw != nil {
				clear(raw)
				delete(l.materials, account.Credential.File)
			}
		}
	}
	l.policy.Auth.Accounts = []server.E2HTTPFileAuthAccount{*selected}
	l.policy.Auth.PasswordResponse = e2proxy.PasswordResponseModelVisible
	l.productAccounts = []productRunAccount{*selectedRun}
	l.policy.SelectedAccountRef = plan.AccountRef
	return nil
}

// shapeCandidateLLMPolicy는 승인 계획대로 #950 실행의 E② 정책 · 예산을 좁힌다: 승인한 읽기 행동 규칙(계정 계획이면 인증 준비
// 규칙 하나, 학습 방법에 준비가 필요하면 GET 규칙도 하나 더), 요청 · 호출 상한 = 행동 수와 인증 요청 수(학습 로그인 계획은
// 인증 대조 요청 상한도 더함, 대조 요청은 행동 규칙으로 나가 규칙은 늘지 않음), 모델 예산 0,
// 실행 시간 · 유효 기한은 계획 안으로. 계획과 설치 상한이 맞지 않으면
// errPreparation이다. 돌려주는 값은 실행 시간(초)과 규칙 수(발급 정책 대조용)다. 시험이 좁힌 정책을 발급 · Host 로딩까지
// 태우려고 뺐다(동작 그대로).
func shapeCandidateLLMPolicy(l *urlLoadedProfile, plan server.CandidateLLMPlan, digest string) (int, int, error) {
	l.policy.Workflow = nil
	l.policy.E3WriteConsent, l.policy.E3Resettable = false, false
	l.policy.ApprovalMode = e2proxy.ApprovalPreauthorizedScope
	l.policy.CaseRef = digest
	l.policy.Rules = nil
	for i, action := range plan.Actions {
		ref := fmt.Sprintf("candidate-llm-%d", i+1)
		l.policy.Rules = append(l.policy.Rules, candidateLLMReadRule(ref, plan.Origin, l.productTarget.SelectedIP,
			l.productTarget.Target.TLSSPKISHA256, action))
	}
	count := len(plan.Actions)
	if l.policy.Auth != nil {
		loginPath, loginMethod := "", ""
		learned := l.policy.Auth.LearnedMethod
		if learned != nil {
			if l.policy.Auth.Login != nil || learned.Validate() != "" || learned.Method != "POST" ||
				plan.AuthPreparation == nil || learned.Digest() != plan.AuthPreparation.LoginDigest {
				return 0, 0, errPreparation
			}
			loginPath, loginMethod = learned.Path, "POST"
		} else {
			// 9칸 없는 일반 계정 정책은 모델 직접 로그인에만 쓰며, 이 프로그램 실행에서는 닫는다.
			if l.policy.Auth.Login == nil {
				return 0, 0, errCandidateAccountUnavailable
			}
			loginPath, loginMethod = l.policy.Auth.Login.Path, l.policy.Auth.Login.Method
		}
		l.policy.Rules = append(l.policy.Rules, server.E2HTTPFileRule{Ref: "auth-login", Origin: plan.Origin,
			ConnectIP: l.productTarget.SelectedIP, PathPrefix: loginPath, PathScopeRef: "auth-login-path",
			Methods: []string{loginMethod}, Purpose: e2proxy.PurposeAuthPrep,
			ApprovalDisplay: server.RequestApprovalDisplay{QueryKeys: []string{}, JSONFields: []string{}},
			TLSSPKISHA256:   l.productTarget.Target.TLSSPKISHA256})
		count++
		if learned != nil && learned.NeedsPrep() {
			l.policy.Rules = append(l.policy.Rules, server.E2HTTPFileRule{Ref: "auth-login-prep", Origin: plan.Origin,
				ConnectIP: l.productTarget.SelectedIP, PathPrefix: learned.PrepPath(), PathScopeRef: "auth-login-prep-path",
				Methods: []string{"GET"}, Purpose: e2proxy.PurposeLoginPrep,
				ApprovalDisplay: server.RequestApprovalDisplay{QueryKeys: []string{}, JSONFields: []string{}},
				TLSSPKISHA256:   l.productTarget.Target.TLSSPKISHA256})
			count++
		}
	}
	rules := count
	if l.policy.Auth != nil && l.policy.Auth.LearnedMethod != nil {
		count += plan.AuthPreparation.ContrastRequests
	}
	if count != plan.MaxRequests {
		return 0, 0, errPreparation
	}
	if l.profile.Budget.Requests < int64(count) || l.profile.Budget.DurationSeconds < 1 ||
		l.policy.MaxRequests < uint64(count) || l.policy.Limits.MaxAttempts < uint64(count) ||
		l.policy.Limits.MaxCalls < count || l.policy.Runtime.MaxToolCalls < count {
		return 0, 0, errPreparation
	}
	runtimeSeconds := candidateLLMRuntimeSeconds(plan.DurationSeconds, l.profile.Budget.DurationSeconds, l.policy.Runtime.WorkerTimeoutMS)
	if runtimeSeconds < 1 {
		return 0, 0, errPreparation
	}
	l.policy.MaxRequests = uint64(count)
	l.policy.Limits.MaxAttempts = uint64(count)
	l.policy.Limits.MaxCalls = count
	l.policy.Limits.MaxConcurrent = 1
	l.policy.Runtime.MaxToolCalls = count
	l.policy.Runtime.MaxIntentRuns = 1
	l.profile.Budget.Requests = int64(count)
	l.profile.Budget.ModelRequests, l.profile.Budget.InputTokens, l.profile.Budget.OutputTokens, l.profile.Budget.CostUSDMicros = 0, 0, 0, 0
	l.profile.Budget.DurationSeconds = int64(runtimeSeconds)
	if l.profile.ValidUntil.After(plan.ExpiresAt) {
		l.profile.ValidUntil = plan.ExpiresAt
	}
	return runtimeSeconds, rules, nil
}

// errCandidateAuthUnconfirmed는 학습 로그인 실행이 받은 관찰을 인증 미확인 종료(candidate_auth_contrast_missing)로 이미
// 기록했다는 뜻이다. 실패 사건을 다시 쓰지 않고 마지막 모델도 부르지 않는다.
var errCandidateAuthUnconfirmed = errors.New(server.CandidateAuthContrastMissing)

// errCandidateAccountUnavailable은 계정 붙은 #950 실행이 9칸(대상 로그인 방식) 없는 인증 칸을 만난 경우다(9칸-1 가드 두 곳).
// 실행 종료 이벤트 사유가 계획 · 승인 API 409 와 같은 server.CandidateAccountVerificationUnavailable 이 된다(9칸-2a).
var errCandidateAccountUnavailable = errors.New(server.CandidateAccountVerificationUnavailable)

// candidateLLMFailure는 #950 실행 실패의 종료 상태 · 사유다. 문맥 시한 · 취소가 먼저이고, 계정 가드면 고정 사유, 나머지는
// candidate_execution_unavailable 이다.
func candidateLLMFailure(err, ctxErr error) (string, string) {
	switch {
	case errors.Is(ctxErr, context.DeadlineExceeded):
		return "expired", "candidate_execution_timeout"
	case errors.Is(ctxErr, context.Canceled):
		return "cancelled", "candidate_execution_cancelled"
	case errors.Is(err, errCandidateAccountUnavailable):
		return "failed", server.CandidateAccountVerificationUnavailable
	}
	return "failed", "candidate_execution_unavailable"
}
