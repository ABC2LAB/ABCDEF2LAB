//go:build linux

package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"strconv"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e2config"
	"github.com/Autumn-27/artex/server"
)

func (b *urlPreparationRuntime) scheduleRemediationFollowup(ctx context.Context, idText, digest string) (string, error) {
	id, err := strconv.ParseInt(idText, 10, 64)
	if b == nil || b.ctx == nil || b.ctx.Err() != nil || err != nil || id <= 0 ||
		strconv.FormatInt(id, 10) != idText || !urlDigestValid(digest) {
		return "", errPreparation
	}
	pool, err := b.candidateDatabase(ctx)
	if err != nil {
		return "", errPreparation
	}
	defer pool.Close()
	request, err := (&db.DB{DB: pool}).RemediationFollowupRequestByID(ctx, id)
	if err != nil || request.Requester != "ARTEX" || request.Plan == nil || request.Plan.Digest != digest ||
		request.Latest.State != "approved" || !time.Now().Before(request.Plan.ExpiresAt) {
		return "", errPreparation
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ctx.Err() != nil {
		return "", errPreparation
	}
	if b.followupWorkers == nil {
		b.followupWorkers = make(map[int64]context.CancelFunc)
	}
	if _, running := b.followupWorkers[id]; running {
		return "scheduled", nil
	}
	bounded, cancel := context.WithDeadline(b.ctx, request.Plan.ExpiresAt)
	b.followupWorkers[id] = cancel
	b.followupWG.Add(1)
	go func() {
		defer b.followupWG.Done()
		defer func() { b.mu.Lock(); delete(b.followupWorkers, id); b.mu.Unlock() }()
		defer cancel()
		if err := b.executeRemediationFollowup(bounded, id, digest); err != nil {
			log.Printf("[이행점검] 요청 %d 실행이 봉인된 결과 없이 끝남: 단계 %s", id, remediationFollowupFailedStage(err))
		}
	}()
	return "scheduled", nil
}

func (b *urlPreparationRuntime) cancelRemediationFollowup(ctx context.Context, idText, digest string) (string, error) {
	id, err := strconv.ParseInt(idText, 10, 64)
	if b == nil || err != nil || id <= 0 || strconv.FormatInt(id, 10) != idText || !urlDigestValid(digest) {
		return "", errPreparation
	}
	pool, err := b.candidateDatabase(ctx)
	if err != nil {
		return "", errPreparation
	}
	defer pool.Close()
	request, err := (&db.DB{DB: pool}).RemediationFollowupRequestByID(ctx, id)
	if err != nil || request.Plan == nil || request.Plan.Digest != digest || request.Latest.State != "cancelled" {
		return "", errPreparation
	}
	b.mu.RLock()
	cancel := b.followupWorkers[id]
	b.mu.RUnlock()
	if cancel != nil {
		cancel()
	}
	return "cancelled", nil
}

func (b *urlPreparationRuntime) executeRemediationFollowup(ctx context.Context, id int64, digest string) (resultErr error) {
	pool, err := b.candidateDatabase(ctx)
	if err != nil {
		return remediationFollowupStage("candidate_database")
	}
	defer pool.Close()
	store := &db.DB{DB: pool}
	accepted := false
	defer func() {
		if resultErr == nil || !accepted {
			return
		}
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(b.ctx), 10*time.Second)
		defer cancel()
		state, reason := "failed", "followup_execution_failed"
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			state, reason = "expired", "followup_execution_timeout"
		}
		if errors.Is(ctx.Err(), context.Canceled) {
			state, reason = "cancelled", "followup_execution_cancelled"
		}
		_ = store.AppendRemediationFollowupEvent(cleanup, id, state, reason, "", 0, "")
	}()
	request, err := store.RemediationFollowupRequestByID(ctx, id)
	if err != nil || request.Plan == nil || request.Plan.Digest != digest || request.Latest.State != "approved" ||
		!time.Now().Before(request.Plan.ExpiresAt) {
		return remediationFollowupStage("request_not_approved")
	}
	accepted = true
	prepared, reason := b.prepareProductFollowup(ctx, pool, request)
	if reason != "" || prepared.stored.Digest != digest || prepared.stored.ScopeDigest != request.Plan.ScopeDigest {
		return remediationFollowupStage("plan_changed")
	}
	l, err := b.loadProductFollowupExecution(ctx, request.SourceTask)
	if err != nil {
		return remediationFollowupStage("source_load")
	}
	defer l.clearMaterials()
	jobID := fmt.Sprintf("remediation-followup-%d-%s", id, digest[:12])
	runRef := "run-" + jobID
	hard, cancel := context.WithDeadline(ctx, request.Plan.ExpiresAt)
	defer cancel()
	release, err := b.product.attach(*l.productTarget, jobID, cancel)
	if err != nil {
		return remediationFollowupStage("target_attach")
	}
	defer release()
	if l.prepareTargetConnection(hard, b.resolver, jobID) != nil || l.current() != nil {
		return remediationFollowupStage("target_connection")
	}
	seconds, err := shapeProductFollowupPolicy(l, prepared, *request.Plan)
	if err != nil || seconds < 1 {
		return remediationFollowupStage("policy_shape")
	}
	if l.hold() != nil {
		return remediationFollowupStage("inputs_hold")
	}
	defer l.releaseInputs()
	dsnPin, err := l.databasePin()
	if err != nil {
		return remediationFollowupStage("database_pin")
	}
	runtimePool, err := urlOpenDatabase(hard, b.config, dsnPin)
	if err != nil {
		return remediationFollowupStage("database_open")
	}
	defer runtimePool.Close()
	if checkLaunchDatabaseRole(hard, runtimePool, l.launch) != nil {
		return remediationFollowupStage("database_role")
	}
	actual, err := server.PrepareFirstDiagnosisTask(hard, runtimePool, "선택 조치 이행점검", "승인된 계정과 읽기 경로만 실행", l.launch.ModelProfileID, int(seconds))
	if err != nil {
		return remediationFollowupStage("task_prepare")
	}
	completed := false
	defer func() {
		if !completed {
			cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer stop()
			_, _ = runtimePool.ExecContext(cleanup, `UPDATE tasks SET status='failed',paused=true WHERE id=$1 AND completed_at IS NULL`, actual.TaskID)
		}
	}()
	if err := store.AppendRemediationFollowupEvent(hard, id, "running", "execution_started", request.Latest.ApprovalRef, actual.TaskID, runRef); err != nil {
		return remediationFollowupStage("event_running")
	}
	launch, err := b.issueRemediationFollowup(l, jobID, actual)
	if err != nil {
		return remediationFollowupStage("policy_issue")
	}
	raw, _, err := urlReadPin(launch.HTTP.PolicyFile, 256<<10, false)
	var issued server.E2HTTPFilePolicy
	if err != nil || e2config.StrictJSON(raw, &issued) != nil || !issued.FollowupOnly || issued.CaseRef != "followup-"+digest ||
		issued.RunRef != runRef || issued.E3WriteConsent || issued.E3Resettable || issued.MaxRequests != uint64(request.Plan.MaxRequests) {
		clear(raw)
		return remediationFollowupStage("policy_issued_mismatch")
	}
	clear(raw)
	manager, err := server.NewFirstDiagnosisManager(hard, launch.DataDir, runtimePool)
	if err != nil {
		return remediationFollowupStage("manager_open")
	}
	defer manager.Close()
	checkCurrent := func(checkCtx context.Context) error {
		if l.current() != nil || checkCtx == nil || checkCtx.Err() != nil {
			return errPreparation
		}
		latest, err := store.RemediationFollowupRequestByID(checkCtx, id)
		if err != nil || latest.Latest.State != "running" || latest.Latest.ExecutionTask != actual.TaskID ||
			latest.Plan == nil || latest.Plan.Digest != digest || !time.Now().Before(latest.Plan.ExpiresAt) {
			return errPreparation
		}
		fresh, reason := b.prepareProductFollowup(checkCtx, pool, latest)
		if reason != "" || fresh.stored.Digest != digest || fresh.stored.ScopeDigest != latest.Plan.ScopeDigest {
			return errPreparation
		}
		return nil
	}
	guard, err := server.NewRemediationFollowupSupervisor(hard, runtimePool, id, actual.TaskID, digest, runRef, checkCurrent)
	if err != nil {
		return remediationFollowupStage("supervisor")
	}
	options := candidateLLMStartOptions(launch)
	options.Supervisor = guard
	options.Hooks = server.FirstDiagnosisHTTPHooks{HostSocket: launch.E2HostSocket, CheckAuthority: func() error { return checkCurrent(hard) }}
	results, err := server.ExecuteRemediationFollowup(hard, manager, options, actual.TaskID, l.productTarget.Target.Origin, prepared.plans, prepared.methods, prepared.methodFrom)
	if err != nil {
		return remediationFollowupStage("execute/" + remediationFollowupServerStage(err))
	}
	finish, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer stop()
	if err := store.CompleteRemediationFollowup(finish, id, results); err != nil {
		return remediationFollowupStage("results_store")
	}
	completed = true
	return nil
}

// loadProductFollowupExecution은 승인된 원본 회차를 다시 확인하고 모델 없는 프로그램 결속을 연다.
// 호출자는 반환한 보호 사본을 반드시 clearMaterials로 정리한다.
func (b *urlPreparationRuntime) loadProductFollowupExecution(ctx context.Context, sourceTask int64) (*urlLoadedProfile, error) {
	if b == nil || b.endpoint == nil || ctx == nil || ctx.Err() != nil || sourceTask <= 0 {
		return nil, errPreparation
	}
	ownerReq := diagnosisprep.Request{Version: diagnosisprep.Version, RequestID: "followup-execution-owner",
		Command: diagnosisprep.AuthorizeTask, Principal: "ARTEX", TaskID: strconv.FormatInt(sourceTask, 10)}
	auth, err := b.endpoint.Call(ctx, ownerReq)
	if err != nil || diagnosisprep.ValidateResponse(ownerReq, auth) != nil || auth.Authorized == nil || !*auth.Authorized ||
		auth.Job == nil || auth.Job.Scope == nil || auth.Job.TaskID != ownerReq.TaskID {
		return nil, errPreparation
	}
	// 이행점검은 모델 없는 프로그램 실행이라 검증 전용 계정까지 결속한다(multi-account-authorization §2-2).
	l, err := b.loadProgram("ARTEX", auth.Job.Input)
	if err != nil || l == nil {
		return nil, errPreparation
	}
	if l.productTarget == nil || l.productTarget.Target.ID != auth.Job.Scope.TargetRef || l.current() != nil {
		l.clearMaterials()
		return nil, errPreparation
	}
	return l, nil
}

// A restarted service never replays a bound E② execution. Its previous send
// outcome may be unknown, so it is sealed as failed and needs a new request.
func (b *urlPreparationRuntime) recoverRemediationFollowups(ctx context.Context, pool *sql.DB) error {
	rows, err := pool.QueryContext(ctx, `SELECT q.id,q.source_task,p.expires_at,e.state,e.execution_task,t.exploration_id
		FROM remediation_followup_execution_requests q
		JOIN remediation_followup_execution_plans p ON p.request_id=q.id
		JOIN LATERAL (SELECT * FROM remediation_followup_execution_events WHERE request_id=q.id ORDER BY step DESC LIMIT 1) e ON true
		LEFT JOIN tasks t ON t.id=e.execution_task
		WHERE e.state IN ('awaiting_approval','approved','running') ORDER BY q.id LIMIT 1025`)
	if err != nil {
		return errPreparation
	}
	type pending struct {
		id, source        int64
		expires           time.Time
		state             string
		task, exploration sql.NullInt64
	}
	var items []pending
	for rows.Next() {
		var p pending
		if rows.Scan(&p.id, &p.source, &p.expires, &p.state, &p.task, &p.exploration) != nil {
			rows.Close()
			return errPreparation
		}
		items = append(items, p)
	}
	err = rows.Err()
	rows.Close()
	if err != nil || len(items) > 1024 {
		return errPreparation
	}
	store := &db.DB{DB: pool}
	now := time.Now
	if b.now != nil {
		now = b.now
	}
	for _, p := range items {
		if p.state == "running" {
			if !p.task.Valid || !p.exploration.Valid || p.exploration.Int64 <= 0 {
				return errPreparation
			}
			if _, err := server.ReleaseInterruptedFirstDiagnosisTasks(ctx, pool, p.source, []server.FirstDiagnosisBoundTask{{TaskID: p.task.Int64, ExplorationID: p.exploration.Int64}}); err != nil {
				return errPreparation
			}
			if store.AppendRemediationFollowupEvent(ctx, p.id, "failed", "execution_interrupted", "", 0, "") != nil {
				return errPreparation
			}
			continue
		}
		if !now().Before(p.expires) {
			if store.AppendRemediationFollowupEvent(ctx, p.id, "expired", "approval_expired", "", 0, "") != nil {
				return errPreparation
			}
		}
	}
	return nil
}
