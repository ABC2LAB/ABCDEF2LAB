package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e2config"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/oracle"
	"github.com/Autumn-27/artex/report"
	"github.com/Autumn-27/artex/server"
	"github.com/Autumn-27/artex/transmit"
)

// 사용자 선택형 접근통제 후속 검토 실행(계약 docs/contracts/selected-access-review.md §4·§5). 운영자가 고른 e3/v1 요청 하나만 새
// task·회차·E② 권한·예산으로 E③ 확정을 한 번 돈다: 객체 수준 후보는 수평 확정, 기능 수준 후보는 읽기 전용 수직 비교(BFLA D1)다.
// 모델 호출은 없고, 프로그램 intent 하나가 E② 임대를 잡는다.
const (
	// accessReviewMaxSeconds는 후속 실행 하나의 시간 상한이다(설치 회차 상한이 더 짧으면 그쪽). 확정 단계는 계정 재로그인·신원·
	// 생성·조회 몇 건이라 회차 전체 시간이 필요 없다.
	accessReviewMaxSeconds = 600
	// accessReviewModelTag는 후속 검토 판정의 model_tag다. 판정은 프로그램(E③ 오라클)이 냈고 모델 단계가 없다.
	accessReviewModelTag = "program-e3"
	// accessReviewFinishTimeout은 실행이 끝난 뒤 판정 사건을 남기는 시한이다.
	accessReviewFinishTimeout = 10 * time.Second
)

var errAccessReviewUserCancelled = errors.New("access review cancelled by operator")

// scheduleAccessReview는 e3/v1 요청 하나를 예약한다(관리 API가 선택을 저장한 뒤, 정책 답변 뒤, 재시작 복구 때). 요청이 선택(step 1)
// 상태이고 evidence digest가 같을 때만 실행 고루틴을 띄운다. 조건이 안 맞으면(대기) 송신 없이 끝난다.
func (b *urlPreparationRuntime) scheduleAccessReview(ctx context.Context, idText, digest string) (string, error) {
	id, err := strconv.ParseInt(idText, 10, 64)
	if b == nil || b.ctx == nil || b.ctx.Err() != nil || err != nil || id <= 0 || strconv.FormatInt(id, 10) != idText || !urlDigestValid(digest) {
		return "", errPreparation
	}
	pool, err := b.candidateDatabase(ctx)
	if err != nil {
		return "", errPreparation
	}
	defer pool.Close()
	req, found, err := server.ReadAccessReviewRequest(ctx, pool, id)
	if err != nil || !found || req.EvidenceDigest != digest {
		return "", errPreparation
	}
	if req.Step != 1 || req.State != "requested" {
		return "not_pending", nil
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
	operatorCtx, cancelOperator := context.WithCancelCause(b.ctx)
	bounded, cancelTimeout := context.WithTimeout(operatorCtx, (accessReviewMaxSeconds+60)*time.Second)
	b.candidateWorkers[id] = func() { cancelOperator(errAccessReviewUserCancelled) }
	b.candidateWG.Add(1)
	go func() {
		defer b.candidateWG.Done()
		defer func() { b.mu.Lock(); delete(b.candidateWorkers, id); b.mu.Unlock() }()
		defer cancelOperator(context.Canceled)
		defer cancelTimeout()
		waiting, err := b.executeAccessReview(bounded, id)
		switch {
		case err != nil:
			log.Printf("[access-review] 요청 %d 후속 검토가 판정 없이 끝남", id)
		case len(waiting) != 0:
			log.Printf("[access-review] 요청 %d 준비 조건 대기(%d개, 송신 없음)", id, len(waiting))
		}
	}()
	return "scheduled", nil
}

// executeAccessReview는 e3/v1 요청 하나의 후속 검토다. 준비 조건이 안 맞으면 대기 사유를 돌려주고 아무것도 남기지 않는다(step 1
// 유지). 실행을 연 뒤의 실패는 step 3 failed·cancelled·expired로, 열기 전 실패는 step 2 failed로 닫는다(다시 보내지 않음).
func (b *urlPreparationRuntime) executeAccessReview(ctx context.Context, requestID int64) (waiting []string, resultErr error) {
	pool, err := b.candidateDatabase(ctx)
	if err != nil {
		return nil, errPreparation
	}
	defer pool.Close()
	req, found, err := server.ReadAccessReviewRequest(ctx, pool, requestID)
	if err != nil || !found {
		return nil, accessReviewStepFailed(requestID, "request_read")
	}
	if req.Step != 1 || req.State != "requested" {
		return nil, nil
	}
	started := false
	runRef := ""
	defer func() {
		if resultErr == nil {
			return
		}
		finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), accessReviewFinishTimeout)
		defer cancel()
		state, reason := accessReviewFailure(ctx)
		var err error
		if started {
			err = server.FinishAccessReview(finish, pool, requestID, runRef, state, "", reason, nil)
		} else if state == "failed" {
			err = server.FailAccessReviewBeforeStart(finish, pool, requestID, reason)
		}
		if err != nil {
			log.Printf("[access-review] 요청 %d 종료 기록 실패", requestID)
		}
	}()
	ownerReq := diagnosisprep.Request{Version: diagnosisprep.Version, RequestID: "access-review-owner", Command: diagnosisprep.AuthorizeTask,
		Principal: "ARTEX", TaskID: strconv.FormatInt(req.TaskID, 10)}
	ownerResp, err := b.endpoint.Call(ctx, ownerReq)
	if err != nil || diagnosisprep.ValidateResponse(ownerReq, ownerResp) != nil || ownerResp.Authorized == nil || !*ownerResp.Authorized ||
		ownerResp.Job == nil || ownerResp.Job.Scope == nil || ownerResp.Job.TaskID != ownerReq.TaskID {
		return nil, accessReviewStepFailed(requestID, "owner_authorize")
	}
	job := ownerResp.Job
	if _, err := server.ReadAccessReviewCandidate(ctx, pool, req); err != nil {
		return nil, accessReviewStepFailed(requestID, "candidate_read")
	}
	read, found, err := server.ReadCandidateAccessObservation(ctx, pool, req.TaskID, req.CandidateID)
	if err != nil || !found || read.Candidate.EvidenceDigest != req.EvidenceDigest {
		return nil, accessReviewStepFailed(requestID, "observation_read")
	}
	body, _ := b.candidateAccessView(job, read)
	obs := b.candidateAccessObservation(job, read)
	if !body.VerificationReady && obs != nil && containsString(body.Missing, accessWaitReviewSpec) && body.ReviewSpec != nil &&
		(body.ReviewSpec.Proposal == nil || body.ReviewSpec.Proposal.State == reviewRejectModelUnavailable) {
		// 선언 없이 도는 후속 검토의 기술 칸을 모델에 한 번 묻는다(계약 §4-3). 제안은 저장 응답과 대조해 맞는 칸만 받고, 못 받은
		// 칸은 운영자 질문으로 남는다. 모델을 못 써도 대기는 그대로다(송신 없음).
		if err := b.proposeAccessReviewSpec(ctx, pool, requestID, ownerReq, job, read, body.Kind, obs); err != nil {
			log.Printf("[access-review] 요청 %d 검토 명세 제안 없음(운영자 질문으로 대기)", requestID)
		}
		body, _ = b.candidateAccessView(job, read)
	}
	if !body.VerificationReady || obs == nil {
		// 대기는 판정이 아니다. 선택 기록(step 1)은 그대로 두고, 정책 답변·조건 변경 뒤 다시 예약한다.
		return body.Missing, nil
	}
	var journal *productAccessPolicy
	policy, ok, err := b.product.targets.currentAccessPolicy("ARTEX", job.Scope.TargetRef,
		accessPolicyScope{Kind: body.Kind, Method: obs.Method, PathTemplate: obs.Template})
	if err != nil {
		return nil, accessReviewStepFailed(requestID, "policy_read")
	}
	if ok {
		journal = &policy
	}
	waiting, plan := b.reviewReadiness(body.Kind, job, obs, req.CandidateID, journal)
	if len(waiting) != 0 || plan == nil {
		return waiting, nil
	}
	// 후속 검토는 모델 없는 프로그램 실행이라 검증 전용 계정까지 결속한다(관리자 진술 계정, multi-account-authorization §2-2).
	l, err := b.loadProgram("ARTEX", job.Input)
	if err != nil || l == nil {
		return nil, accessReviewStepFailed(requestID, "load")
	}
	defer l.clearMaterials()
	if l.productTarget == nil || l.productRegistry == nil || l.productTarget.Target.ID != plan.record.Target.ID {
		return nil, accessReviewStepFailed(requestID, "target_mismatch")
	}
	// 원본 승인 방식으로 열 수 없는 후속 검토(사용자 승인 원본의 표식 확정 등)는 예산을 잡기 전에 고정 사유로 닫는다(계약 §4).
	// 열 수 있으면 워크플로 칸을 떼고 운영자 제외 경로만 이어받은 사전 승인 정책이 된다(작업 16 종단에서 발견: 떼지 않으면
	// 워크플로 원본 회차의 후속 검토가 시작 전에 실패했다).
	excluded, reason := openAccessReviewFor(&l.policy, plan, *l.productTarget)
	if reason != "" {
		finish, stop := context.WithTimeout(context.WithoutCancel(ctx), accessReviewFinishTimeout)
		defer stop()
		if server.FailAccessReviewBeforeStart(finish, pool, requestID, reason) != nil {
			log.Printf("[access-review] 요청 %d 시작 거부 기록 실패", requestID)
		}
		return nil, nil
	}
	ledger, ok := b.endpoint.(interface {
		ReserveCandidateBudget(context.Context, string, int64, string) error
		FinishCandidateBudget(int64)
	})
	if !ok || ledger.ReserveCandidateBudget(ctx, ownerReq.TaskID, requestID, req.EvidenceDigest) != nil {
		return nil, accessReviewStepFailed(requestID, "budget_reserve")
	}
	defer ledger.FinishCandidateBudget(requestID)
	runtimeSeconds := shapeAccessReviewPolicy(l, req.EvidenceDigest)
	if runtimeSeconds < 1 {
		return nil, accessReviewStepFailed(requestID, "runtime_seconds")
	}
	jobID := fmt.Sprintf("e3-review-%d-%s", requestID, req.EvidenceDigest[:16])
	hard, cancel := context.WithTimeout(ctx, time.Duration(runtimeSeconds)*time.Second)
	defer cancel()
	// 대상 묶기와 지난 E③ 쓰기의 리셋 게이트(계약 §4). 거절이면 실행을 열지 않는다. 기능 수준 비교는 쓰기가 없어 표식 잔존과
	// 상관없으므로 리셋 게이트를 보지 않고 대상만 묶는다(계약 §5).
	attach := b.product.attachAccessReview
	if plan.kind == accessPolicyFunction || plan.object.Ref != "" {
		// 읽기 기반 수평 비교(R1)도 쓰기가 없어 리셋 게이트를 보지 않는다(계약 §4-1).
		attach = b.product.attachFunctionReview
	}
	release, refusal := attach(hard, *l.productTarget, jobID, b.config.RunsDir, cancel)
	if refusal != "" {
		finish, stop := context.WithTimeout(context.WithoutCancel(ctx), accessReviewFinishTimeout)
		defer stop()
		if server.FailAccessReviewBeforeStart(finish, pool, requestID, refusal) != nil {
			log.Printf("[access-review] 요청 %d 시작 거부 기록 실패", requestID)
		}
		return nil, nil
	}
	defer release()
	if l.hold() != nil {
		return nil, accessReviewStepFailed(requestID, "inputs_hold")
	}
	defer l.releaseInputs()
	if l.prepareTargetConnection(hard, b.resolver, jobID) != nil || l.current() != nil {
		return nil, accessReviewStepFailed(requestID, "target_connection")
	}
	dsnPin, err := l.databasePin()
	if err != nil {
		return nil, accessReviewStepFailed(requestID, "database_pin")
	}
	runtimePool, err := urlOpenDatabase(hard, b.config, dsnPin)
	if err != nil || checkLaunchDatabaseRole(hard, runtimePool, l.launch) != nil {
		if runtimePool != nil {
			runtimePool.Close()
		}
		return nil, accessReviewStepFailed(requestID, "runtime_database")
	}
	defer runtimePool.Close()
	title, goal := "선택 접근통제 후보 프로그램 확정", "운영자가 고른 후보 하나의 E3 수평 확정"
	if plan.kind == accessPolicyFunction {
		title, goal = "선택 기능 권한 후보 프로그램 비교", "운영자가 고른 기능 하나의 읽기 전용 관리자·일반 회원·비로그인 비교"
	} else if plan.object.Ref != "" {
		title, goal = "선택 객체 권한 후보 읽기 비교", "운영자가 고른 기존 객체 하나의 읽기 전용 소유 회원·다른 회원·비로그인 비교"
	}
	prepared, err := server.PrepareFirstDiagnosisTask(hard, runtimePool, title, goal, l.launch.ModelProfileID, runtimeSeconds)
	if err != nil {
		return nil, accessReviewStepFailed(requestID, "task_prepare")
	}
	runRef = "run-" + jobID
	issuedScope := transmit.Scope{TaskRef: strconv.FormatInt(prepared.TaskID, 10), RunRef: runRef,
		CaseRef: req.EvidenceDigest, ResetRef: l.policy.ResetRef, PolicyRef: "policy-" + jobID}
	scopeRaw, err := json.Marshal(issuedScope)
	if err != nil {
		return nil, accessReviewStepFailed(requestID, "scope_encode")
	}
	// 실행 결속과 step 2 running을 먼저 남긴 뒤에만 권한을 발급하고 송신을 연다.
	if err := server.StartAccessReviewExecution(hard, pool, requestID, prepared.TaskID, runRef, db.DiagnosticEvidenceDigest(string(scopeRaw)),
		plan.declarationDigest, plan.policyDigest, plan.applied); err != nil {
		_, _ = runtimePool.ExecContext(context.WithoutCancel(ctx), `UPDATE tasks SET status='failed' WHERE id=$1 AND paused AND first_run_at IS NULL`, prepared.TaskID)
		return nil, accessReviewStepFailed(requestID, "execution_start")
	}
	started = true
	launch, err := b.issueAccessReview(l, jobID, prepared, plan)
	if err != nil {
		return nil, accessReviewStepFailed(requestID, "authority_issue")
	}
	if err := checkAccessReviewAuthority(launch, issuedScope, plan.declarationDigest, excluded); err != nil {
		return nil, accessReviewStepFailed(requestID, "authority_check")
	}
	manager, err := server.NewFirstDiagnosisManager(hard, launch.DataDir, runtimePool)
	if err != nil {
		return nil, accessReviewStepFailed(requestID, "manager")
	}
	defer manager.Close()
	checkCurrent := func(call context.Context) error {
		if l.current() != nil || call == nil || call.Err() != nil {
			return errPreparation
		}
		fresh, err := b.endpoint.Call(call, ownerReq)
		if err != nil || diagnosisprep.ValidateResponse(ownerReq, fresh) != nil || fresh.Authorized == nil || !*fresh.Authorized ||
			fresh.Job == nil || fresh.Job.Scope == nil || fresh.Job.TaskID != ownerReq.TaskID || fresh.Job.Scope.TargetRef != plan.record.Target.ID {
			return errPreparation
		}
		// 정책·선언·역할이 실행을 연 뒤 바뀌면 다음 E② 송신을 막는다. 자격 판만 보는 l.current로는
		// 역할 철회나 정책 변경을 잡을 수 없다.
		if !b.accessReviewPlanCurrent(fresh.Job, obs, req.CandidateID, plan) {
			return errPreparation
		}
		return nil
	}
	guard, err := server.NewAccessReviewSupervisor(hard, runtimePool, requestID, prepared.TaskID, req.EvidenceDigest, checkCurrent)
	if err != nil {
		return nil, accessReviewStepFailed(requestID, "supervisor")
	}
	options := candidateLLMStartOptions(launch)
	// 후속 검토는 두 시험 계정 세션으로만 돈다. 모델 호출이 없으므로 외부 모델 설치에서도 시험 계정 세션이 제공자로 가지 않지만, 호스트는
	// 실행 정책 단위로 계정 동의를 보므로 최초 회차와 같은 설치 동의를 싣는다(동의가 없으면 호스트가 계정 붙은 정책을 받지 않는다).
	options.Host.ExternalTestAccounts = launch.HTTP.ExternalTestAccounts
	options.Supervisor = guard
	options.Hooks = server.FirstDiagnosisHTTPHooks{HostSocket: launch.E2HostSocket, CheckAuthority: func() error { return checkCurrent(hard) }}
	confirmation := newProductE3Confirmation(b.config.RunsDir, jobID, *l.productTarget, b.product.targets, nil)
	confirmation.modelTag = accessReviewModelTag
	confirmation.selected = []e3contract.Candidate{plan.candidate}
	var res e3contract.RunResult
	var ran bool
	err = server.ExecuteSelectedAccessReview(hard, manager, options, prepared.TaskID, func(bound context.Context, taskID string, h server.AccessReviewHandle) error {
		// 모델 단계는 없다. 닫힌 모델 단계 시도의 결과 기록까지 기다린 뒤 확정 단계(E③ 목적)를 시작한다.
		h.Execution.CloseModelStage()
		if err := h.Execution.WaitModelStageSettled(bound); err != nil {
			return err
		}
		confirmation.handle = func(string) (*e2proxy.Execution, server.E2HTTPAccountBindings, string) {
			return h.Execution, h.Accounts, ""
		}
		confirmation.store = h.Store
		confirmation.accounts = h.AccountAuth
		var runErr error
		switch {
		case plan.kind == accessPolicyFunction:
			res, runErr = confirmation.confirmVertical(bound, taskID, plan)
		case plan.object.Ref != "":
			res, runErr = confirmation.confirmRead(bound, taskID, plan)
		default:
			res, runErr = confirmation.confirm(bound, taskID, nil)
		}
		ran = true
		return runErr
	})
	if err != nil || !ran {
		return nil, errors.Join(errPreparation, err)
	}
	verdict, reason, result := accessReviewOutcome(res, plan.candidate.Ref)
	finish, stop := context.WithTimeout(context.WithoutCancel(ctx), accessReviewFinishTimeout)
	defer stop()
	if err := b.recordAccessReviewCompletion(ctx, func() error {
		return server.FinishAccessReview(finish, pool, requestID, runRef, "completed", verdict, reason, result)
	}); err != nil {
		return nil, err
	}
	log.Printf("[access-review] 요청 %d 후속 검토 %s(%s) 요청 %d", requestID, verdict, reason, res.Requests)
	return nil, nil
}

// accessReviewPlanCurrent는 후속 검토가 실행 중에도 선택 당시의 정책·선언·역할 조건을 유지하는지 본다.
// 정책 답이나 역할 철회가 확정 단계 도중 일어나면 다음 송신은 멈춘다.
func (b *urlPreparationRuntime) accessReviewPlanCurrent(job *diagnosisprep.Job, obs *candidateAccessObservationView, candidateID int64, expected *accessReviewPlan) bool {
	if b == nil || b.product == nil || b.product.targets == nil || job == nil || obs == nil || expected == nil {
		return false
	}
	policy, found, err := b.product.targets.currentAccessPolicy("ARTEX", expected.record.Target.ID,
		accessPolicyScope{Kind: expected.kind, Method: obs.Method, PathTemplate: obs.Template})
	if err != nil {
		return false
	}
	var currentPolicy *productAccessPolicy
	if found {
		currentPolicy = &policy
	}
	waiting, current := b.reviewReadiness(expected.kind, job, obs, candidateID, currentPolicy)
	// 기능 수준은 고른 관리자·일반 사용자 계정과 기능 경로도 그대로여야 한다(계정 교체·역할 철회 뒤 다음 송신을 막는다, D5).
	// 읽기 기반 수평 비교(R1)는 고른 객체·선언 종류 값·비교 방향(소유·교차 계정)이 그대로여야 하고, 표식 경로와 서로 바뀌면 안 된다.
	return len(waiting) == 0 && current != nil && current.kind == expected.kind && current.declarationDigest == expected.declarationDigest &&
		current.policyDigest == expected.policyDigest && current.function == expected.function &&
		current.privileged == expected.privileged && current.unprivileged == expected.unprivileged &&
		sameObjectSpec(current.object, expected.object) &&
		current.direction == expected.direction && current.owner == expected.owner && current.cross == expected.cross
}

// sameObjectSpec은 두 읽기 비교 객체가 같은지다(소유자 전용 칸 목록 포함).
func sameObjectSpec(a, b e3contract.ObjectSpec) bool {
	return a.Ref == b.Ref && a.ResourceType == b.ResourceType && a.Path == b.Path && a.RawPath == b.RawPath && a.IDQuery == b.IDQuery &&
		a.ObjectID == b.ObjectID && a.OwnerPath == b.OwnerPath && slices.Equal(a.OwnerOnlyFields, b.OwnerOnlyFields) &&
		a.DataPath == b.DataPath && a.StatusPath == b.StatusPath && a.NormalValue == b.NormalValue &&
		a.ItemPath == b.ItemPath && a.ItemIDField == b.ItemIDField
}

// shapeAccessReviewPolicy는 후속 실행의 권한 모양이다: 원본 승인 범위 그대로(E③ 목적 규칙은 원본 Worker 범위 안이어야 한다),
// 모델 예산 0, 시간은 후속 상한 이하, 실행 범위 CaseRef는 원본 후보 evidence digest다. 돌려주는 값은 실행 시간(초)이다.
func shapeAccessReviewPolicy(l *urlLoadedProfile, evidenceDigest string) int {
	if l == nil || l.profile.Budget.DurationSeconds < 1 {
		return 0
	}
	seconds := min(l.profile.Budget.DurationSeconds, int64(accessReviewMaxSeconds))
	l.policy.CaseRef = evidenceDigest
	l.profile.Budget.DurationSeconds = seconds
	l.profile.Budget.ModelRequests, l.profile.Budget.InputTokens, l.profile.Budget.OutputTokens, l.profile.Budget.CostUSDMicros = 0, 0, 0, 0
	return int(seconds)
}

// accessReviewStepFailed는 후속 검토가 판정 없이 끝난 단계를 서버 로그에 남긴다(값 없이 고정 단계 이름만). 단계마다 같은
// errPreparation이라 로그 없이는 어디서 멈췄는지 알 수 없었다(작업 16 종단, 2026-12-02).
func accessReviewStepFailed(requestID int64, step string) error {
	log.Printf("[access-review] 요청 %d 후속 검토 준비 실패: %s", requestID, step)
	return errPreparation
}

// accessReviewReadOnly는 후속 검토 계획이 대상에 쓰지 않는 읽기 비교인지다: 기능 수준 읽기 전용 비교(D1)와 기존 객체 하나의
// 읽기 기반 수평 비교(R1)다. 표식을 만드는 수평 확정은 E③ 생성(쓰기)을 보낸다.
func accessReviewReadOnly(plan *accessReviewPlan) bool {
	return plan != nil && (plan.kind == accessPolicyFunction || plan.kind == accessPolicyObject && plan.object.Ref != "")
}

// accessReviewApprovalRefusal은 원본 회차의 승인 방식으로 후속 검토를 열 수 없으면 그 고정 사유다(열 수 있으면 빈 값).
// 사전 승인 범위(preauthorized_scope) 원본은 모든 계획을 연다. 사용자 승인 모드(workbench_selective_v1) 원본은 읽기 계획만 연다
// (사용자 결정 2026-12-07: 실배포 흐름은 탐색→진단→재현·검증, 두 진단 모드 모두). 그 모드에서도 E③ 읽기 목적 요청은 원래 건별
// 승인 대상이 아니고, 운영자가 후보를 골라 재현 검증을 요청한 것이 이 후속 실행의 승인이다. 표식 확정은 대상에 쓰므로 운영자의
// 건별 쓰기 승인을 건너뛰게 돼 계속 거부한다(#1089 리뷰 2026-12-05). 요청마다 확인하는 방식과 알 수 없는 값도 거부한다.
func accessReviewApprovalRefusal(mode e2proxy.ApprovalMode, readOnly bool) string {
	if mode == e2proxy.ApprovalPreauthorizedScope || mode == e2proxy.ApprovalWorkbenchV1 && readOnly {
		return ""
	}
	return server.AccessReviewReasonApprovalModeUnsupported
}

// openAccessReviewFor는 실행 경로가 원본 회차 정책을 여는 자리다. 읽기 계획인지는 계획에서, 자동 모드 쓰기 동의는 대상 판에서만
// 읽는다. 실행 경로가 이 둘을 제대로 넘기는지를 시험이 직접 보게 따로 둔다(#1164 민준 리뷰).
func openAccessReviewFor(policy *server.E2HTTPFilePolicy, plan *accessReviewPlan, target productTargetRecord) ([]string, string) {
	return openAccessReviewApproval(policy, accessReviewReadOnly(plan), target.autoWritesAllowed())
}

// openAccessReviewApproval은 원본 회차 실행 정책을 후속 검토 승인 모양으로 바꾸고 이어받은 운영자 제외 경로를 돌려준다. 열 수
// 없으면 정책을 그대로 두고 고정 사유를 돌려준다. 후속 검토는 워크플로 없이 프로그램 송신만 하고(요청 경계·승인 화면 없음),
// 사용자 승인 모드는 워크플로의 요청 경계가 있어야 E② 실행이 서므로 사전 승인으로 바꾼다. 이행점검 후속·선택 후보 검증과 같다.
//
// 사용자 승인 원본의 대상 경로 규칙에는 건별 승인을 받던 쓰기 메서드가 그대로 있다. 사전 승인으로 바꾼 뒤에는 같은 대상의 AI 자동
// 원본과 같은 규칙이어야 하므로, 자동 모드 쓰기 동의(autoWrites)가 없는 대상이면 대상 경로 규칙에 읽기 메서드만 남긴다. 그때는
// 확정 단계 학습 로그인 POST도 AI 자동 원본처럼 나가지 못한다(모델 로그인 계약 §2-2). 설정 로그인(9칸) 규칙처럼 목적이 붙은 규칙은
// AI 자동 원본에서도 그대로라 건드리지 않는다.
func openAccessReviewApproval(policy *server.E2HTTPFilePolicy, readOnly, autoWrites bool) ([]string, string) {
	if reason := accessReviewApprovalRefusal(policy.ApprovalMode, readOnly); reason != "" {
		return nil, reason
	}
	manual := policy.ApprovalMode == e2proxy.ApprovalWorkbenchV1
	excluded := detachFollowupWorkflow(policy)
	policy.ApprovalMode = e2proxy.ApprovalPreauthorizedScope
	if manual && !autoWrites {
		policy.Rules = readOnlyTargetRules(policy.Rules)
	}
	return excluded, ""
}

// readOnlyTargetRules는 목적 없는 대상 경로 규칙의 메서드를 GET·HEAD로 줄인 사본이다. 읽기 메서드가 하나도 없는 대상 경로 규칙은
// 뺀다(그 경로로는 아무것도 못 보낸다). 목적이 붙은 규칙은 그대로 둔다.
func readOnlyTargetRules(rules []server.E2HTTPFileRule) []server.E2HTTPFileRule {
	out := make([]server.E2HTTPFileRule, 0, len(rules))
	for _, rule := range rules {
		if rule.Purpose != "" {
			out = append(out, rule)
			continue
		}
		methods := make([]string, 0, len(rule.Methods))
		for _, method := range rule.Methods {
			if method == "GET" || method == "HEAD" {
				methods = append(methods, method)
			}
		}
		if len(methods) == 0 {
			continue
		}
		rule.Methods = methods
		out = append(out, rule)
	}
	return out
}

// detachFollowupWorkflow는 원본 회차가 워크플로 모드였을 때 후속 실행(사용자 선택형 후속 검토 · 이행점검 후속) 정책에서
// 워크플로 칸을 뗀다. 후속 실행은 탐색 · 범위 확인 없이 프로그램 송신만 하므로 워크플로가 없어야 한다. 운영자 제외 경로는
// 워크플로 칸 안에만 있으므로 최상위 칸으로 옮겨 E②가 계속 송신마다 거부하게 한다(계약 selected-access-review §4).
// 이어받은 제외 경로를 돌려준다.
func detachFollowupWorkflow(policy *server.E2HTTPFilePolicy) []string {
	excluded := policy.ExcludedPathList()
	policy.Workflow = nil
	policy.ExcludedPaths = nil
	if len(excluded) > 0 {
		policy.ExcludedPaths = append([]string(nil), excluded...)
	}
	return excluded
}

// checkAccessReviewAuthority는 발급된 실행 정책이 후속 검토 모양인지 다시 읽어 본다: 실행 범위 참조가 같고, 사전 승인 방식이고,
// E③ 몫이 있고, 동결 선언이 있다(없으면 확정 단계가 요청 0으로 꺼질 실행을 열지 않는다). 원본 회차의 운영자 제외 경로가 그대로
// 실렸는지도 본다.
func checkAccessReviewAuthority(launch launchConfig, scope transmit.Scope, declarationDigest string, excluded []string) error {
	if launch.HTTP == nil {
		return errPreparation
	}
	raw, _, err := urlReadPin(launch.HTTP.PolicyFile, 256<<10, false)
	defer clear(raw)
	var issued server.E2HTTPFilePolicy
	if err != nil || e2config.StrictJSON(raw, &issued) != nil || issued.CaseRef != scope.CaseRef || issued.RunRef != scope.RunRef ||
		issued.ResetRef != scope.ResetRef || issued.PolicyRef != scope.PolicyRef || issued.Workflow != nil ||
		issued.ApprovalMode != e2proxy.ApprovalPreauthorizedScope ||
		!slices.Equal(issued.ExcludedPathList(), excluded) ||
		issued.Limits.E3ConfirmationRequests == nil || *issued.Limits.E3ConfirmationRequests < 1 {
		return errPreparation
	}
	jobDir := filepath.Dir(launch.HTTP.PolicyFile)
	frozen, ok, err := readFrozenPolicy(filepath.Dir(jobDir), filepath.Base(jobDir))
	if err != nil || !ok || frozen.Policy.DigestSHA256 != declarationDigest {
		return errPreparation
	}
	return nil
}

// accessReviewOutcome은 확정 단계 결과에서 고른 후보의 판정 요약이다(계약 §2). 후보가 선언 종류 하나와 이어져 그 종류 판정이
// 있으면 그 값을 옮기고, 확정 단계가 끝나지 않았거나(꺼짐·중단) 후보가 이어지지 않았으면 판단 불가다. 이어진 판정이 있으면 그 E③
// 결과(오라클 값·B 비교 관찰·E② 봉인 근거상 실제 송신·오라클·제품 사유)를 완료 기록에 함께 남긴다(결정안 §5).
func accessReviewOutcome(res e3contract.RunResult, candidateRef string) (verdict, reason string, result *report.DiagnosticAccessResult) {
	if res.Status != e3contract.StatusCompleted {
		return "insufficient", server.AccessReviewReasonNotRun, nil
	}
	for _, c := range res.Candidates {
		if c.CandidateRef != candidateRef || c.ResourceType == "" || c.Reason != "" {
			continue
		}
		for _, v := range res.Verdicts {
			if v.ResourceType != c.ResourceType {
				continue
			}
			if !v.TargetObserved {
				reason = accessReviewNotObservedReason(v)
			} else if v.Value == oracle.Undecidable && len(v.ProductReasons) == 0 &&
				(slices.Contains(v.OracleReasons, oracle.ReasonFunctionAccessDenied) || slices.Contains(v.OracleReasons, oracle.ReasonObjectAccessDenied)) {
				// 기능 수준·읽기 기반 수평 비교에서 일반 회원(B) 접근이 거부로 관찰된 것은 판단 불가 안에서 따로 남긴다(취약점 없음 아님).
				reason = server.AccessReviewReasonAccessDenied
			}
			verdict = "insufficient"
			if reason == "" {
				verdict, reason = server.AccessReviewVerdict(string(v.Value))
			}
			return verdict, reason, accessReviewResultOf(v, reason)
		}
	}
	return "insufficient", server.AccessReviewReasonUnlinked, nil
}

// accessReviewNotObservedReason은 B 비교를 관찰하지 못한 완료(TargetObserved 거짓)의 사유다(결정안 §5).
//   - B 비교가 거부로 관찰됐지만 그 뒤 신원 재확인이 실패한 시도는 e3contract가 재확인 사유를 싣는다. 그 이유가 보고서·작업대에
//     보이게 따로 남긴다(#1103 리뷰 2026-12-05).
//   - 요청을 실제로 보냈지만(E② 봉인 근거) 앞 단계에서 멈춘 시도(소유 회원 객체임을 확인하지 못함 등)는 판단 불가(e3_undecidable)와
//     오라클 사유로 남긴다. 요청을 하나도 보내지 못했으면 e3_not_run이다.
//
// 어느 쪽이든 B 비교를 관찰하지 못한 비결정 완료라 앞선 결정 시도를 덮지 않는다(결과의 TargetObserved 거짓, 저장소 결정 시도 규칙).
func accessReviewNotObservedReason(v e3contract.Verdict) string {
	switch {
	case slices.Contains(v.ProductReasons, e3contract.ReasonSessionExpired):
		return server.AccessReviewReasonRecheckSessionExpired
	case slices.Contains(v.ProductReasons, e3contract.ReasonCrossDenialUnverified),
		slices.Contains(v.ProductReasons, e3contract.ReasonUnprivilegedDenialUnverified):
		return server.AccessReviewReasonRecheckUnverified
	case v.TargetSent:
		return server.AccessReviewReasonUndecidable
	}
	return server.AccessReviewReasonNotRun
}

// accessReviewResultOf는 이어진 판정 행 하나의 결과 요약이다. 사유 어휘가 닫힌 목록 밖이거나 완료 사유와 맞지 않으면(e3contract 계약
// 위반) 결과를 싣지 않는다 — 저장소가 결과 없는 결정 시도 사유를 받지 않으므로 그 완료 기록은 실패로 남고 판정을 만들지 않는다.
func accessReviewResultOf(v e3contract.Verdict, reason string) *report.DiagnosticAccessResult {
	r := &report.DiagnosticAccessResult{OracleValue: string(v.Value), TargetObserved: v.TargetObserved, TargetSent: v.TargetSent,
		OracleReasons: make([]string, 0, len(v.OracleReasons)), ProductReasons: make([]string, 0, len(v.ProductReasons))}
	for _, code := range v.OracleReasons {
		r.OracleReasons = append(r.OracleReasons, string(code))
	}
	for _, code := range v.ProductReasons {
		r.ProductReasons = append(r.ProductReasons, string(code))
	}
	if !r.ValidFor(reason) {
		log.Printf("[access-review] E③ 결과가 완료 사유 %s와 맞지 않아 싣지 않음(관찰 %v 송신 %v 오라클 %s)", reason, v.TargetObserved, v.TargetSent, v.Value)
		return nil
	}
	return r
}

// recordAccessReviewCompletion은 완료 판정 기록(write)을 운영자 취소(cancelAccessReview)와 같은 런타임 잠금 아래에서 한다. 취소가
// 먼저 들어와 실행 문맥이 끝났으면 기록하지 않고 errPreparation을 돌려준다. 그러면 executeAccessReview의 마감이 accessReviewFailure로
// step 3 cancelled·user_cancelled(판정 없음)를 남긴다.
func (b *urlPreparationRuntime) recordAccessReviewCompletion(ctx context.Context, write func() error) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if ctx.Err() != nil {
		return errPreparation
	}
	if write() != nil {
		return errPreparation
	}
	return nil
}

// accessReviewFailure는 실행을 연 뒤 실패의 종료 상태·사유다.
func accessReviewFailure(ctx context.Context) (string, string) {
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return "expired", server.AccessReviewReasonFailed
	case errors.Is(ctx.Err(), context.Canceled) && errors.Is(context.Cause(ctx), errAccessReviewUserCancelled):
		return "cancelled", server.AccessReviewReasonUserCancelled
	case errors.Is(ctx.Err(), context.Canceled):
		return "cancelled", server.AccessReviewReasonFailed
	}
	return "failed", server.AccessReviewReasonFailed
}

// cancelAccessReview는 관리 API가 보낸 후속 검토 취소다(R3, 계약 selected-access-review §4-2). 요청과 근거 digest가 저장과 맞을 때만,
// 그 요청의 예약·실행 작업 문맥을 끊는다. 실행 중이면 운영자 취소로 표시해 executeAccessReview가 step 3 cancelled·user_cancelled로
// 마감하고, 선택 대기를 관리 API가 이미 닫았으면(step 2 cancelled) 조건을 기다리던 예약 작업만 멈춘다. 실행 중인데 작업이 없으면
// 취소 성공으로 답하지 않는다.
// 보내는 중이던 요청도 실행 문맥과 함께 끊겨 결과 불명으로 남고(E② 감사는 마감한다), 다시 보내지 않는다.
func (b *urlPreparationRuntime) cancelAccessReview(ctx context.Context, idText, digest string) (string, error) {
	id, err := strconv.ParseInt(idText, 10, 64)
	if b == nil || err != nil || id <= 0 || strconv.FormatInt(id, 10) != idText || !urlDigestValid(digest) {
		return "", errPreparation
	}
	pool, err := b.candidateDatabase(ctx)
	if err != nil {
		return "", errPreparation
	}
	defer pool.Close()
	req, found, err := server.ReadAccessReviewRequest(ctx, pool, id)
	if err != nil || !found || req.EvidenceDigest != digest {
		return "", errPreparation
	}
	var reason string
	switch {
	case req.Step == 2 && req.State == "running":
		reason = "cancelling"
	case req.Step == 2 && req.State == "cancelled":
		reason = "cancelled"
	default:
		// 이미 끝났거나(완료·실패·만료) 취소 기록 없이 선택 대기다. 관리 API가 먼저 저장을 닫아야 하므로 여기서는 끊지 않는다.
		return "not_cancellable", nil
	}
	b.mu.Lock()
	// 최초 읽기 뒤 완료 기록이 들어왔을 수 있다. 완료 쓰기와 같은 잠금 아래 다시 확인한다.
	if reason == "cancelling" {
		current, found, readErr := server.ReadAccessReviewRequest(ctx, pool, id)
		if readErr != nil || !found {
			b.mu.Unlock()
			return "", errPreparation
		}
		if current.Step != 2 || current.State != "running" {
			b.mu.Unlock()
			return "not_cancellable", nil
		}
	}
	cancel := b.candidateWorkers[id]
	if cancel == nil && reason == "cancelling" {
		b.mu.Unlock()
		// 저장은 running인데 이 프로세스에 작업이 없다. 성공으로 답하지 않고 재시작 복구가 판정 없이 닫게 둔다.
		return "", errPreparation
	}
	if cancel != nil {
		cancel()
	}
	b.mu.Unlock()
	return reason, nil
}

// recoverAccessReviews는 재시작 복구다. 끝나지 않은 후속 실행(step 2 running)은 결과를 모르므로 다시 보내지 않고 failed로 닫는다.
// 선택만 된 요청(step 1)은 조건을 다시 보고 맞을 때만 시작한다(선택되지 않은 후보는 행이 없어 시작될 수 없다).
func (b *urlPreparationRuntime) recoverAccessReviews(ctx context.Context, pool *sql.DB) error {
	interrupted, err := server.InterruptedAccessReviews(ctx, pool)
	if err != nil {
		return errPreparation
	}
	for _, r := range interrupted {
		if r.FollowupTaskID <= 0 || r.FollowupExplorationID <= 0 {
			return errPreparation
		}
		if _, err := server.ReleaseInterruptedFirstDiagnosisTasks(ctx, pool, r.TaskID,
			[]server.FirstDiagnosisBoundTask{{TaskID: r.FollowupTaskID, ExplorationID: r.FollowupExplorationID}}); err != nil {
			return errPreparation
		}
		if server.FinishAccessReview(ctx, pool, r.ID, r.ExecutionRef, "failed", "", server.AccessReviewReasonInterrupted, nil) != nil {
			return errPreparation
		}
	}
	rows, err := pool.QueryContext(ctx, `SELECT q.id,q.original_evidence_digest FROM diagnostic_candidate_verification_requests q
JOIN LATERAL (SELECT step,process_state FROM diagnostic_candidate_verification_events WHERE request_id=q.id ORDER BY step DESC LIMIT 1) e ON true
WHERE q.method=$1 AND e.step=1 AND e.process_state='requested' ORDER BY q.id LIMIT 256`, server.AccessReviewMethod)
	if err != nil {
		return errPreparation
	}
	type pending struct {
		id     int64
		digest string
	}
	var items []pending
	for rows.Next() {
		var p pending
		if rows.Scan(&p.id, &p.digest) != nil {
			rows.Close()
			return errPreparation
		}
		items = append(items, p)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return errPreparation
	}
	for _, p := range items {
		if _, err := b.scheduleAccessReview(ctx, strconv.FormatInt(p.id, 10), p.digest); err != nil {
			log.Printf("[access-review] 요청 %d 복구 예약 실패", p.id)
		}
	}
	return nil
}

// scheduleAccessReviewForCandidate는 정책 답변 뒤 그 후보의 선택 대기 요청(step 1)이 있으면 다시 예약한다. 선택이 없으면 아무것도
// 하지 않는다(정책 답변은 송신 승인이 아님).
func (b *urlPreparationRuntime) scheduleAccessReviewForCandidate(ctx context.Context, pool *sql.DB, taskID, candidateID int64) {
	var id int64
	var digest string
	err := pool.QueryRowContext(ctx, `SELECT q.id,q.original_evidence_digest FROM diagnostic_candidate_verification_requests q
JOIN LATERAL (SELECT step,process_state FROM diagnostic_candidate_verification_events WHERE request_id=q.id ORDER BY step DESC LIMIT 1) e ON true
WHERE q.task_id=$1 AND q.candidate_id=$2 AND q.method=$3 AND e.step=1 AND e.process_state='requested' ORDER BY q.id DESC LIMIT 1`,
		taskID, candidateID, server.AccessReviewMethod).Scan(&id, &digest)
	if errors.Is(err, sql.ErrNoRows) {
		return
	}
	if err != nil {
		log.Print("[access-review] 정책 답변 뒤 선택 대기 요청을 읽지 못함")
		return
	}
	if _, err := b.scheduleAccessReview(ctx, strconv.FormatInt(id, 10), digest); err != nil {
		log.Printf("[access-review] 요청 %d 정책 답변 뒤 예약 실패", id)
	}
}
