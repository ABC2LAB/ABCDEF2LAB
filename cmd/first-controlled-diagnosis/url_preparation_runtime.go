package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/diagnosis"
	"github.com/Autumn-27/artex/diagnosisflow"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/internal/diagnosticlog"
	"github.com/Autumn-27/artex/server"
)

type urlPreparationRuntime struct {
	ctx                 context.Context
	path                string
	config              urlPreparationInstallation
	endpoint            diagnosisprep.Endpoint
	resolver            *net.Resolver // nil이면 시스템 resolver. 시험은 전역 DNS를 변경하지 않는다.
	mu                  sync.RWMutex
	live                map[string]*urlLiveHandler
	recovery            map[string]*urlGatewayRunner
	preparationRecovery map[string]*urlPreparationRecovery
	reports             map[string]*savedReportService
	// openReport는 저장 보고서 조회를 연다. nil이면 openURLReport다(시험이 바꾼다).
	openReport func(context.Context, *urlLoadedProfile, int64) (*savedReportService, error)
	// now는 후속 실행 재시작 복구가 승인 만료를 볼 때 쓰는 시계다. nil이면 time.Now다(시험이 바꾼다).
	now              func() time.Time
	product          *productRuntime
	hostCapabilities urlRuntimeHostCapabilities
	candidateWorkers map[int64]context.CancelFunc
	candidateWG      sync.WaitGroup
	followupWorkers  map[int64]context.CancelFunc
	followupWG       sync.WaitGroup
}

func newURLPreparationRuntime(ctx context.Context, path string) (*urlPreparationRuntime, error) {
	c, pin, err := readURLInstallation(path)
	if err != nil {
		return nil, errPreparation
	}
	b := &urlPreparationRuntime{ctx: ctx, path: path, config: c, live: map[string]*urlLiveHandler{}, reports: map[string]*savedReportService{}}
	if c.Product != nil {
		b.product, err = newProductRuntime(c, pin)
		if err != nil {
			return nil, err
		}
		b.resolver = b.product.targets.resolver
	}
	return b, nil
}
func (b *urlPreparationRuntime) installation() (urlPreparationInstallation, urlInputPin, error) {
	c, pin, err := readURLInstallation(b.path)
	if err != nil || c.StateDir != b.config.StateDir || c.RunsDir != b.config.RunsDir || c.SocketPath != b.config.SocketPath || c.ReportListenAddr != b.config.ReportListenAddr || c.APILaunch != b.config.APILaunch || !reflect.DeepEqual(c.ProtectedEndpoints, b.config.ProtectedEndpoints) || !sameProductInstallation(c.Product, b.config.Product) {
		return c, pin, errPreparation
	}
	return c, pin, nil
}
func (b *urlPreparationRuntime) Profiles(ctx context.Context, principal string) ([]diagnosisprep.Profile, error) {
	if ctx == nil || ctx.Err() != nil || principal != "ARTEX" {
		return nil, errPreparation
	}
	c, pin, err := b.installation()
	if err != nil {
		return nil, err
	}
	if b.product != nil {
		return b.product.profiles()
	}
	out := []diagnosisprep.Profile{}
	for _, p := range c.Profiles {
		if p.Principal == principal {
			public := urlProfilePublic(p)
			loaded, loadErr := urlLoadProfile(c, pin, p)
			if loaded != nil {
				defer loaded.clearMaterials()
			}
			if loadErr == nil && loaded.inspection.Scope != nil {
				public.Model = loaded.inspection.Scope.Model
			}
			out = append(out, public)
		}
	}
	return out, nil
}
func (b *urlPreparationRuntime) load(principal string, input diagnosisprep.Input) (*urlLoadedProfile, error) {
	return b.loadForReport(principal, input, false)
}

// loadProgram은 모델 없는 프로그램 실행(접근통제 후속 검토·이행점검)의 결속을 읽는다. 제품 설치면 검증 전용 계정까지 결속한다
// (multi-account-authorization §2-2). 제품이 아닌 설치에는 검증 전용 진술이 없어 load와 같다.
func (b *urlPreparationRuntime) loadProgram(principal string, input diagnosisprep.Input) (*urlLoadedProfile, error) {
	if b.product == nil {
		return b.load(principal, input)
	}
	if _, _, err := b.installation(); err != nil {
		return nil, err
	}
	return b.product.loadProgram(principal, input)
}
func (b *urlPreparationRuntime) loadForReport(principal string, input diagnosisprep.Input, reportOnly bool, reportTarget ...string) (*urlLoadedProfile, error) {
	c, pin, err := b.installation()
	if err != nil {
		return nil, err
	}
	if b.product != nil {
		id := ""
		if len(reportTarget) > 0 {
			id = reportTarget[0]
		}
		// 두 번째 값은 저장 보고서 작업의 원본 요약이다. 계정을 결속한 실행의 결속을 찾을 때 쓴다(C14).
		return b.product.load(principal, input, reportOnly, id, reportTarget[min(len(reportTarget), 1):]...)
	}
	for _, p := range c.Profiles {
		if p.ID == input.ProfileID && p.Principal == principal {
			return urlLoadProfileForReport(c, pin, p, reportOnly)
		}
	}
	return nil, errPreparation
}
func (b *urlPreparationRuntime) Inspect(ctx context.Context, principal string, input diagnosisprep.Input) (diagnosisprep.Inspection, error) {
	if ctx == nil || ctx.Err() != nil || principal != "ARTEX" {
		return diagnosisprep.Inspection{}, errPreparation
	}
	canonical, err := diagnosisprep.CanonicalInput(input)
	if err != nil || canonical != input {
		return diagnosisprep.Inspection{}, errPreparation
	}
	l, err := b.load(principal, input)
	if err != nil {
		var failure urlPreparationError
		if errors.As(err, &failure) {
			return diagnosisprep.Inspection{ReasonCode: string(failure)}, nil
		}
		return diagnosisprep.Inspection{ReasonCode: "installation_unavailable"}, nil
	}
	defer l.clearMaterials()
	i := l.inspection
	u, _ := url.Parse(input.TargetURL)
	if u.Scheme+"://"+u.Host != l.origin {
		return diagnosisprep.Inspection{ReasonCode: "target_not_approved"}, nil
	}
	matched := false
	for _, p := range i.Scope.PathPrefixes {
		if urlPathWithin(u.Path, p) {
			matched = true
		}
	}
	if !matched {
		return diagnosisprep.Inspection{ReasonCode: "path_not_approved"}, nil
	}
	if time.Now().Before(l.profile.ValidFrom) || !time.Now().Before(l.profile.ValidUntil) {
		i.ReasonCode = "approval_expired"
	}
	return i, nil
}

type urlProgress struct {
	mu      sync.Mutex
	update  diagnosisprep.Update
	publish diagnosisprep.Publish
}

func (p *urlProgress) set(edit func(*diagnosisprep.Update)) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	edit(&p.update)
	return p.publish(p.update)
}
func (p *urlProgress) value() diagnosisprep.Update { p.mu.Lock(); defer p.mu.Unlock(); return p.update }

func (b *urlPreparationRuntime) Execute(parent context.Context, execution diagnosisprep.Execution, publish diagnosisprep.Publish) (resultErr error) {
	if parent == nil || publish == nil || execution.Job.Scope == nil {
		return errPreparation
	}
	l, err := b.load(execution.Principal, execution.Job.Input)
	if err != nil {
		return errPreparation
	}
	defer l.clearMaterials()
	if l.inspection.InstallationDigest != execution.Inspection.InstallationDigest || l.inspection.DelegationRef != execution.Inspection.DelegationRef {
		return errPreparation
	}
	hard, cancel := context.WithTimeout(parent, time.Duration(l.profile.Budget.DurationSeconds)*time.Second)
	defer cancel()
	ctx, stopTarget := context.WithCancelCause(hard)
	defer stopTarget(context.Canceled)
	var flow *diagnosisflow.Controller
	var flowPool *sql.DB
	p := &urlProgress{publish: publish, update: diagnosisprep.Update{State: diagnosisprep.Preparing, Phase: diagnosisprep.ScopeCheck, PreparationStarted: true, AuthorityState: diagnosisprep.AuthorityNotIssued}}
	knownFailure := func(code string, drained bool) error {
		state := diagnosisprep.Failed
		if ctx.Err() != nil {
			state = diagnosisprep.Cancelled
		}
		code = urlFailureReason(ctx, code)
		return p.set(func(u *diagnosisprep.Update) {
			u.State = state
			u.Phase = diagnosisprep.Closure
			u.ReasonCode = code
			u.DrainComplete = drained
		})
	}
	unknown := func(code string, drained bool) error {
		_ = p.set(func(u *diagnosisprep.Update) {
			authorityMayExist := u.Phase == diagnosisprep.Authority || u.Phase == diagnosisprep.Gateway
			u.State = diagnosisprep.Unknown
			u.Phase = diagnosisprep.Closure
			u.ReasonCode = code
			u.DrainComplete = drained
			if (authorityMayExist || u.AuthorityState != diagnosisprep.AuthorityNotIssued) && u.AuthorityState != diagnosisprep.AuthorityConsumed {
				u.AuthorityState = diagnosisprep.AuthorityUnknown
			}
		})
		return errPreparation
	}
	if l.productTarget != nil {
		// 대상에 묶고, 선언이 있는 대상이면 모델 단계 전에 E③ 리셋 게이트를 본다(결정 §6.1). 거절 사유는 회차의 reason_code다.
		release, refusal := b.product.attachRun(ctx, *l.productTarget, execution.Job.ID, b.config.RunsDir, func() { stopTarget(server.ErrFirstDiagnosisTargetEnded) })
		if refusal != "" {
			return knownFailure(refusal, true)
		}
		defer release()
		// 외부 API 실행에 시험 계정을 쓰면 그 동의(진술 해시·주체·시각·작업)를 시작 전에 감사 저널에 남긴다. 남기지 못하면
		// 시작하지 않는다.
		if l.externalTestAccounts && b.product.targets.recordExternalConsent(execution.Principal, l.productTarget.Target.ID, execution.Job.ID) != nil {
			return knownFailure("external_consent_unrecorded", true)
		}
	}
	var diagnostics *launchDiagnostics
	check := urlRuntimeCheck(ctx, l.current)
	if l.hold() != nil {
		return knownFailure("installation_check_failed", true)
	}
	defer l.releaseInputs()

	startedAt := time.Now()
	ctx, diagnostics, err = beginLaunchDiagnostics(ctx, l.launch, "preparation", 0, io.Discard)
	if err != nil {
		return knownFailure("diagnostic_logging_unavailable", true)
	}
	if diagnostics.logger.BindRun("run-"+execution.Job.ID) != nil {
		code := 1
		diagnostics.finish(&code)
		return knownFailure("diagnostic_logging_unavailable", true)
	}
	finishDiagnostics := func(u *diagnosisprep.Update) {
		if diagnostics.closed {
			return
		}
		code := 1
		if u.State == diagnosisprep.Completed {
			code = 0
		}
		e := diagnosticlog.Event{Component: "cli", Event: "run_summary", Stage: "shutdown", Status: "succeeded", DurationMS: time.Since(startedAt).Milliseconds(), ExecutionClosed: &u.DrainComplete, ResultStored: &u.ResultReady,
			RequestSplit: runRequestSplit(ctx, b.config.RunsDir, execution.Job.ID)}
		if u.State != diagnosisprep.Completed {
			e.Status = "incomplete"
		}
		if usage := u.ModelUsage; usage != nil {
			e.Count = int(usage.Requests)
			e.InputTokens = usage.InputTokens
			if usage.InputTokens > 0 && usage.CacheReadInputTokens >= 0 && usage.CacheReadInputTokens <= usage.InputTokens {
				e.CacheReadInputTokens, e.UncachedInputTokens = usage.CacheReadInputTokens, usage.InputTokens-usage.CacheReadInputTokens
			}
			e.OutputTokens = usage.OutputTokens
			e.ReservedInputTokens = usage.ReservedInputTokens
			e.ReservedOutputTokens = usage.ReservedOutputTokens
			e.CostMicros = usage.CostUSDMicros
			e.Complete = &usage.UsageKnown
		}
		_ = diagnosticlog.Emit(ctx, e)
		diagnostics.finish(&code)
		markDiagnosticLogWarning(u, diagnostics.logger.Err() != nil || code != 0, diagnostics.logger.Incomplete())
		// 이 경로는 진단 stderr를 버리므로 로그 장애 사유와 누락 건수를 서버 로그에 남긴다(C10).
		urlDiagnosticLogLoss(diagnostics.logger, log.Printf)
	}
	p.publish = func(u diagnosisprep.Update) error {
		switch u.State {
		case diagnosisprep.Completed, diagnosisprep.Failed, diagnosisprep.Cancelled, diagnosisprep.Unknown:
			u = settleProductWorkflow(parent, flow, u, finishDiagnostics)
		}
		return publish(urlClosingResult(u))
	}
	defer func() {
		if !diagnostics.closed {
			u := p.value()
			finishDiagnostics(&u)
		}
	}()
	diagnostics.next("protected_files", "protected_files_unavailable")
	if check() != nil || p.set(func(u *diagnosisprep.Update) { u.Phase = diagnosisprep.ScopeCheck }) != nil {
		return errPreparation
	}
	if err := l.prepareTargetConnection(ctx, b.resolver, execution.Job.ID); err != nil {
		return knownFailure(targetConnectionFailure(err), true)
	}
	// 위임 삭제·교체·만료는 실행 중에도 신규 전송을 중단하는 context 철회다.
	watchDone := make(chan struct{})
	defer close(watchDone)
	go func() {
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		watchURLPreparation(hard, watchDone, ticker.C, l.current, cancel, stopTarget)
	}()
	observe := urlModelObserver(ctx, startedAt, l.productTarget == nil, check, func(usage diagnosisprep.ModelUsage) error {
		return p.set(func(u *diagnosisprep.Update) { copy := usage; u.ModelUsage = &copy })
	})
	var modelBudget *server.FirstDiagnosisModelBudget
	if l.launch.ModelExecutionMode == "openrouter" {
		// v4 승인은 이 회차(Job ID)의 장부로 센다. 장부는 여기서 한 번만 새로 만들고, 이미 있으면 예산을 만들지 않는다.
		modelBudget, err = server.NewFirstDiagnosisOpenRouterRunBudget(l.profile.Budget, l.profile.InputTokensPerCall, l.profile.OutputTokensPerCall, l.launch.OpenRouterManifestPath, execution.Job.ID, observe)
	} else {
		modelBudget, err = server.NewFirstDiagnosisModelBudget(l.profile.Budget, l.profile.InputTokensPerCall, l.profile.OutputTokensPerCall, observe)
	}
	if err != nil || modelBudget.ConfigureConcurrency(max(l.launch.ModelConcurrency, 1)) != nil {
		return knownFailure("model_budget_invalid", true)
	}
	// 보호 값이 든 모델 요청을 막으면 회차를 멈춘다(보내기 전 검사, 2026-11-27 결정). 사유는 urlStopReason이 붙인다.
	if modelBudget.ConfigureProtectedValueStop(urlProtectedValueStop(stopTarget)) != nil {
		return knownFailure("model_budget_invalid", true)
	}
	if l.productTarget != nil && modelBudget.ConfigureTargetDrain(hard, min(time.Duration(l.launch.ShutdownTimeoutSeconds)*time.Second/2, 30*time.Second), check) != nil {
		return knownFailure("model_budget_invalid", true)
	}
	diagnostics.next("database", "database_unavailable")
	dsnPin, pinErr := l.databasePin()
	if pinErr != nil {
		return knownFailure("database_unavailable", true)
	}
	pool, err := urlOpenDatabase(ctx, b.config, dsnPin)
	if err != nil {
		return knownFailure("database_unavailable", true)
	}
	if checkLaunchFilesContext(ctx, l.launch) != nil || checkLaunchDatabaseRole(ctx, pool, l.launch) != nil || checkLaunchProfile(ctx, pool, l.launch) != nil || check() != nil {
		_ = pool.Close()
		return knownFailure("installation_check_failed", true)
	}
	if p.set(func(u *diagnosisprep.Update) { u.Phase = diagnosisprep.TaskCreation }) != nil {
		_ = pool.Close()
		return errPreparation
	}
	description := "승인된 URL 진단"
	if execution.Job.Input.DisplayName != "" {
		description = execution.Job.Input.DisplayName
	}
	goal, goalCommon, goalProduct := urlDiagnosisGoalForRun(execution.Job, l.policy.Auth)
	if check() != nil {
		_ = pool.Close()
		return knownFailure("installation_changed", true)
	}
	diagnostics.next("task_creation", "task_creation_failed")
	actual, err := server.PrepareFirstDiagnosisTask(ctx, pool, description, goal, l.launch.ModelProfileID, int(l.profile.Budget.DurationSeconds))
	if err != nil {
		_ = pool.Close()
		return unknown("task_creation_unconfirmed", true)
	}
	if diagnostics.bindTask(actual.TaskID) != nil {
		_ = pool.Close()
		return unknown("diagnostic_binding_failed", true)
	}
	// 원본 작업 시작처럼 승인 대상 자산 하나를 등록한다(C24). 원본도 등록 실패로 작업을 멈추지 않으므로 로그만 남긴다.
	if seedErr := server.SeedFirstDiagnosisTarget(ctx, pool, actual, execution.Job.Input.TargetURL); seedErr != nil {
		log.Print("첫 진단 대상 자산 등록 실패, 진단은 계속한다")
	}
	diagnostics.next("task_binding", "task_binding_failed")
	// 재시작 정리: 이전 회차가 Execute를 마치지 못하고(준비 서비스 종료) 남긴 작업 결속이 있으면, 그 작업만 마감 상태로
	// 돌린다. 그대로 두면 아래 준비 서버가 시작을 거부한다(#912 재현). 그 뒤 이 회차의 결속을 남기고 돌아올 때 지운다.
	bound, boundErr := newURLBoundTaskStore(b.config.StateDir)
	if boundErr == nil {
		boundErr = bound.bind(urlBoundTask{JobID: execution.Job.ID, TaskID: actual.TaskID, ExplorationID: actual.ExplorationID}, func(previous []server.FirstDiagnosisBoundTask) error {
			released, err := server.ReleaseInterruptedFirstDiagnosisTasks(ctx, pool, actual.TaskID, previous)
			if err == nil && released > 0 {
				log.Printf("재시작 정리: 이전 회차가 마감하지 못한 작업 %d개를 마감 상태로 돌리고 끊김 표지를 남김", released)
			}
			return err
		})
	}
	if boundErr != nil {
		diagnostics.reason = "preparation_interrupted_task_release_failed"
		_ = pool.Close()
		return knownFailure("preparation_host_failed", true)
	}
	defer bound.unbind(execution.Job.ID)
	taskID := strconv.FormatInt(actual.TaskID, 10)
	flow, flowPool, err = b.createWorkflow(ctx, l, execution, taskID, check)
	if err != nil {
		_ = pool.Close()
		return knownFailure("workflow_storage_unavailable", true)
	}
	if flowPool != nil {
		defer func() {
			b.product.flowMu.Lock()
			delete(b.product.flows, execution.Job.ID)
			b.product.flowMu.Unlock()
			flowPool.Close()
		}()
		if modelBudget.ConfigureAdmission(flow.Wait) != nil {
			_ = pool.Close()
			return knownFailure("model_budget_invalid", true)
		}
	}

	if p.set(func(u *diagnosisprep.Update) { u.TaskID = taskID }) != nil {
		_ = pool.Close()
		return errPreparation
	}
	prepareCtx, finishPrepare := context.WithCancel(ctx)
	manager, err := server.NewFirstDiagnosisManager(prepareCtx, l.launch.DataDir, pool)
	if err != nil {
		diagnostics.reason = "preparation_manager_failed"
		finishPrepare()
		_ = pool.Close()
		return knownFailure("preparation_host_failed", true)
	}
	l.launch.applyLLMRecords(manager)
	supervisor, err := server.NewFirstDiagnosisSupervisor(prepareCtx, manager)
	if err != nil {
		diagnostics.reason = "preparation_supervisor_failed"
		finishPrepare()
		manager.Close()
		return knownFailure("preparation_host_failed", true)
	}
	// 목표 문장의 공통 부분·제품 전용 부분 SHA를 실행 기록에 남긴다(평가 러너가 원본 본문의 공통 부분과 대조).
	commonSum, productSum := sha256.Sum256([]byte(goalCommon)), sha256.Sum256([]byte(goalProduct))
	goalCommonSHA, goalProductSHA := hex.EncodeToString(commonSum[:]), hex.EncodeToString(productSum[:])
	bindings := newURLSupervisorBindings(goalCommonSHA, goalProductSHA, l)
	if supervisor.SetGoalDigests(bindings.goalCommonSHA, bindings.goalProductSHA) != nil {
		diagnostics.reason = "preparation_goal_binding_failed"
		finishPrepare()
		manager.Close()
		return knownFailure("preparation_host_failed", true)
	}
	// 짝 없는 객체 수준 후보의 주장 요청은 운영자가 선언한 경로 ID 조회 틀에 맞을 때만 원본으로 고른다(최민준 리뷰 2026-12-09).
	// 회차 시작 때의 유효 선언 틀을 감독자에만 넘긴다(모델 입력 아님). 선언이 없으면 넘기지 않아 그 고르기가 꺼진다.
	if len(bindings.objectPaths) != 0 && supervisor.SetDeclaredObjectPaths(bindings.objectPaths) != nil {
		diagnostics.reason = "preparation_declaration_binding_failed"
		finishPrepare()
		manager.Close()
		return knownFailure("preparation_host_failed", true)
	}
	options, optionsErr := l.launch.modelOptions()
	if optionsErr != nil {
		diagnostics.reason = "preparation_options_invalid"
		finishPrepare()
		manager.Close()
		return knownFailure("preparation_host_failed", true)
	}
	options.Budget = modelBudget
	options.Goals = urlDiagnosisGoalSpecs(urlGoalAccountLabels(l.policy.Auth))
	preparation, err := server.NewFirstDiagnosisPreparationServerWithModel(prepareCtx, manager, l.launch.SkillDir, l.launch.DataDir, l.launch.KeyDir, options)
	if err != nil {
		diagnostics.reason = "preparation_server_failed"
		finishPrepare()
		manager.Close()
		return knownFailure("preparation_host_failed", true)
	}
	if supervisor.Attach(preparation) != nil {
		diagnostics.reason = "preparation_supervisor_attach_failed"
		finishPrepare()
		manager.Close()
		return knownFailure("preparation_host_failed", true)
	}
	if check() != nil {
		finishPrepare()
		manager.Close()
		return knownFailure("installation_changed", true)
	}
	if p.set(func(u *diagnosisprep.Update) { u.Phase = diagnosisprep.Planning }) != nil {
		finishPrepare()
		manager.Close()
		return errPreparation
	}
	diagnostics.next("planning", "planner_failed")
	planErr := supervisor.PrepareIntents(prepareCtx, taskID)
	// 실제 intent 행이 같은 exploration에 저장됐는지 마감 전에 독립 조회한다.
	var intents int
	if planErr == nil {
		if pool.QueryRowContext(ctx, `SELECT count(*) FROM exploration_nodes WHERE exploration_id=$1 AND kind='intent' AND state='open'`, actual.ExplorationID).Scan(&intents) != nil || intents > 128 {
			planErr = errPreparation
		}
	}
	cleanup, done := launchCleanupContext(context.WithoutCancel(parent), l.launch)
	shutdown := supervisor.Shutdown()
	var closeErr error
	for _, phase := range []func(context.Context, *server.Server) error{shutdown.BlockAdmission, shutdown.CancelAndDrain, shutdown.CheckResults} {
		if phase == nil {
			closeErr = errPreparation
			break
		}
		if closeErr = phase(cleanup, preparation); closeErr != nil {
			break
		}
	}
	saveErr := supervisor.PersistPreparationModelUsage(cleanup, taskID, errors.Join(planErr, closeErr))
	done()
	finishPrepare()
	if closeErr == nil && manager.Close() != nil {
		closeErr = errPreparation
	}
	if closeErr != nil || saveErr != nil {
		if closeErr == nil {
			return unknown("preparation_drain_unconfirmed", true)
		}
		// 결과·사용량은 바꾸지 않고 이미 취소한 준비 자원의 drain만 다시 검증한다.
		recovery := &urlPreparationRecovery{taskID: taskID, closeResources: func(recoveryCtx context.Context) error {
			for _, phase := range []func(context.Context, *server.Server) error{shutdown.BlockAdmission, shutdown.CancelAndDrain} {
				if phase == nil {
					return errPreparation
				}
				if err := phase(recoveryCtx, preparation); err != nil {
					return errPreparation
				}
			}
			if manager.Close() != nil {
				return errPreparation
			}
			return nil
		}}
		b.mu.Lock()
		if b.preparationRecovery == nil {
			b.preparationRecovery = map[string]*urlPreparationRecovery{}
		}
		b.preparationRecovery[execution.Job.ID] = recovery
		b.mu.Unlock()
		return unknown("preparation_drain_unconfirmed", false)
	}
	usage := modelBudget.Snapshot()
	if !usage.UsageKnown {
		return unknown("model_usage_unknown", true)
	}
	if planErr != nil {
		return knownFailure("planning_failed", true)
	}
	if check() != nil {
		return knownFailure("installation_changed", true)
	}
	if p.set(func(u *diagnosisprep.Update) { u.Phase = diagnosisprep.Authority }) != nil {
		return errPreparation
	}
	diagnostics.next("e2_policy", "e2_policy_failed")
	launch, err := b.issue(l, execution.Job.ID, actual, execution.Job.SourceDigest)
	// 실행 디렉터리에 옮긴 시험 계정 자격 사본은 실행이 끝나면(마감·실패·중지·결과 불명 모두) 지운다. 실행 디렉터리는
	// 저장 보고서·작업대 조회 때문에 남으므로 사본이 쌓이지 않게 한다(#551 윤재상 리뷰). refresh_session이 실행 중에
	// 다시 읽으므로 인증 준비 직후가 아니라 실행이 끝날 때 지운다.
	defer removeRunCredentials(b.config.RunsDir, execution.Job.ID, l.policy.Auth)
	if err != nil {
		return unknown("authority_issuance_unconfirmed", true)
	}
	if p.set(func(u *diagnosisprep.Update) {
		u.AuthorityState = diagnosisprep.AuthorityIssued
		u.Phase = diagnosisprep.Gateway
	}) != nil {
		return errPreparation
	}
	if check() != nil {
		return unknown("installation_changed", true)
	}
	diagnostics.next("host_startup", "host_startup_failed")
	// 탐색 상한은 발급한 실행 정책의 N과 확정 몫으로 정한다(셋의 합이 N을 넘지 않게). 읽지 못하면 발급을 확인하지 못한 것이다.
	var runBudget explorationRunBudget
	if b.product != nil && l.productTarget != nil {
		if runBudget, err = issuedExplorationRunBudget(b.config.RunsDir, execution.Job.ID); err != nil {
			return unknown("authority_issuance_unconfirmed", true)
		}
	}
	ctx = withURLExplorationStage(ctx, b.productExplorationStage(l, execution, taskID, flow, runBudget))
	d, err := startLaunchWithDatabase(ctx, launch, modelBudget, check, func(call context.Context, path string) (*sql.DB, error) {
		if path != dsnPin.path {
			return nil, errPreparation
		}
		return urlOpenDatabase(call, b.config, dsnPin)
	}, flow)
	if err != nil {
		drained := d == nil
		if d != nil {
			cleanup, done := launchCleanupContext(context.WithoutCancel(parent), launch)
			closeErr := d.Close(cleanup)
			done()
			drained = closeErr == nil
		}
		return unknown("gateway_startup_unconfirmed", drained)
	}
	if p.set(func(u *diagnosisprep.Update) { u.AuthorityState = diagnosisprep.AuthorityConsumed }) != nil {
		cleanup, done := launchCleanupContext(context.WithoutCancel(parent), launch)
		_ = d.Close(cleanup)
		done()
		return errPreparation
	}
	// 회차 실행 시간 상한에 닿기 전에 budget_limited 마감을 시작해, 끝난 작업의 결과를 버리지 않고 실행 시간 안에서
	// 마감한다(실행 결과 상태 값 계약 §3.4). 실행 끝 시각은 위 hard 문맥의 기한이다.
	// 실행 기록(실행 단계 감독자가 씀)에도 준비 때와 같은 목표 SHA·선언 객체 조회 틀을 넘긴다. 준비 단계 감독자에만 넣으면
	// 회차 마감이 이 값을 읽지 못한다.
	// 제품 대상 회차는 모델 단계가 끝난 뒤 E② 마감 전에 E③ 확정 단계를 돈다(결정 §5). 시험 계정 인증 결과는 실행 runtime에서
	// 그때 읽는다.
	var e3Confirmation server.FirstDiagnosisE3Hooks
	// 확정 단계 시간 몫은 모델 단계 시간 상한에서 뺀다(모델 단계는 "전체 상한 − 확정 몫"에서 끝난다). 발급 정책을 읽지 못하면
	// 확정 단계가 쓸 시간을 지킬 수 없으므로 시작하지 않는다.
	var confirmShare time.Duration
	var shareErr error
	if b.product != nil && l.productTarget != nil {
		runtime := d.runtime
		confirmation := newProductE3Confirmation(b.config.RunsDir, execution.Job.ID, *l.productTarget, b.product.targets,
			func() map[string]string { return launchAccountAuthForE3(runtime) })
		if local, ok := runtime.(*server.FirstDiagnosisHTTPRuntime); ok {
			confirmation.handle = local.E3HandleReason
			confirmation.store = local.RecordProductVerdict
			// 모델 후보 → 확정 단계 후보 입력(객체 수준 접근통제 후보만, 연결은 확정이 아님).
			confirmation.candidates = local.E3CandidateSources
		}
		confirmation.modelTag = productE3ModelTag(l.inspection.Scope, l.launch.ModelProfileID)
		e3Confirmation = server.FirstDiagnosisE3Hooks{Run: confirmation.run, Stopped: confirmation.stopped}
		confirmShare, shareErr = confirmation.timeShare()
	}
	end, hasEnd := hard.Deadline()
	closeAt, drain := urlTimeBudgetClose(end, time.Duration(l.profile.Budget.DurationSeconds)*time.Second, time.Duration(launch.ShutdownTimeoutSeconds)*time.Second, confirmShare)
	if !hasEnd || shareErr != nil || bindings.configureExecutionSupervisor(d, closeAt, drain, e3Confirmation) != nil {
		cleanup, done := launchCleanupContext(context.WithoutCancel(parent), launch)
		closeErr := d.Close(cleanup)
		done()
		return unknown("gateway_unavailable", closeErr == nil)
	}
	// 화면이 남은 시간을 스스로 추정하지 않게, 감독자에 넣은 그 값을 회차 상태에 한 번 게시한다(계약 diagnosis-run-timing.md
	// §시간 상한). 게시하지 못하면 상태와 집행이 어긋나므로 시작하지 않는다.
	if limit := urlTimeLimit(end, closeAt, drain, confirmShare); limit == nil || p.set(func(u *diagnosisprep.Update) { u.TimeLimit = limit }) != nil {
		cleanup, done := launchCleanupContext(context.WithoutCancel(parent), launch)
		closeErr := d.Close(cleanup)
		done()
		return unknown("gateway_unavailable", closeErr == nil)
	}
	liveHandler := newURLLiveHandler(d.runtime.Handler())
	if runtime, ok := d.runtime.(*server.FirstDiagnosisHTTPRuntime); ok && b.product != nil && l.productTarget != nil {
		liveHandler.candidates = &urlLiveCandidates{
			handler: runtime.ProductCandidateHandler,
			jobID:   execution.Job.ID, sourceDigest: execution.Job.SourceDigest,
			targetRef: l.productTarget.Target.ID, targetRevision: l.productTarget.Target.Revision,
		}
	}
	b.mu.Lock()
	b.live[taskID] = liveHandler
	b.mu.Unlock()
	runner := &urlGatewayRunner{backend: b, launch: d, config: launch, loaded: l, taskID: taskID, operatorStop: func() bool {
		return urlOperatorStop(parent, ctx)
	}}
	if b.product != nil && l.productTarget != nil && b.product.targets != nil {
		registry, runsDir, jobID, target := b.product.targets, b.config.RunsDir, execution.Job.ID, *l.productTarget
		runner.learnLoginMethods = func() { registry.learnLoginMethods(runsDir, jobID, target) }
	}
	b.mu.Lock()
	if b.recovery == nil {
		b.recovery = map[string]*urlGatewayRunner{}
	}
	b.recovery[execution.Job.ID] = runner
	runner.recoveryLive = b.live[taskID]
	b.mu.Unlock()
	gateway, err := diagnosis.NewPrepared(ctx, taskID, execution.Job.ID, runner, time.Duration(launch.ShutdownTimeoutSeconds)*time.Second)
	if err != nil {
		cleanup, done := launchCleanupContext(context.WithoutCancel(parent), launch)
		_, _ = runner.Close(cleanup)
		done()
		return unknown("gateway_unavailable", true)
	}
	// Started는 모델 준비가 아니라 실제 독립 Gateway Start의 확인된 사실이다.
	if check() != nil {
		cleanup, done := launchCleanupContext(context.WithoutCancel(parent), launch)
		_ = gateway.Shutdown(cleanup)
		done()
		return unknown("installation_changed", true)
	}
	if p.set(func(u *diagnosisprep.Update) { u.Phase = diagnosisprep.ExecutionPhase }) != nil {
		cleanup, done := launchCleanupContext(context.WithoutCancel(parent), launch)
		_ = gateway.Shutdown(cleanup)
		done()
		return errPreparation
	}
	// 기록 실패로 실행을 취소하지 않는다(C10).
	_ = diagnosticlog.Emit(ctx, diagnosticlog.Event{Component: "cli", Event: "stage_finished", Stage: "admission", Status: "succeeded", DurationMS: time.Since(startedAt).Milliseconds()})
	diagnostics.next("execution", "execution_failed")
	response, err := gateway.Call(ctx, diagnosis.Request{Version: diagnosis.Version, RequestID: "url-start", Command: diagnosis.Start, TaskID: taskID, PreparationRef: execution.Job.ID, IdempotencyKey: execution.Job.ID})
	if err != nil || response.Snapshot == nil {
		return unknown("gateway_start_unconfirmed", false)
	}
	if p.set(func(u *diagnosisprep.Update) { u.State = diagnosisprep.Running; u.Started = response.Snapshot.Started }) != nil {
		stopRunForProgress(stopTarget, cancel)
	}
	ticker := time.NewTicker(urlStatusPollInterval)
	defer ticker.Stop()
	statusReads := urlStatusReads{retries: launch.StatusReadRetries}
	statusLost := false
	var accountAuth accountAuthProgress
	for {
		select {
		case <-ctx.Done():
			cleanup, done := launchCleanupContext(context.WithoutCancel(parent), launch)
			_ = gateway.Shutdown(cleanup)
			done()
			state := runner.final()
			usage := modelBudget.Snapshot()
			if state == nil {
				return unknown("execution_closure_unconfirmed", false)
			}
			stopped := urlStoppedUpdate(ctx, state, usage, statusLost)
			return p.set(func(u *diagnosisprep.Update) {
				stopped(u)
				u.AccountAuth = accountAuth.final(u.AccountAuth)
			})
		case <-ticker.C:
			// 실행 중 계정별 인증 상태(인증 준비 뒤, 세션 갱신으로 바뀌면 다시). 싣지 못하면 다른 갱신 실패처럼 실행을 멈춘다
			// (Publish 계약: 실패는 실행 허가가 아니다).
			if auth, changed := accountAuth.next(d.runtime); changed {
				if p.set(func(u *diagnosisprep.Update) { u.AccountAuth = auth }) != nil {
					stopRunForProgress(stopTarget, cancel)
					continue
				}
				accountAuth.published = auth
			}
			status, e := gateway.Call(ctx, diagnosis.Request{Version: diagnosis.Version, RequestID: "url-status", Command: diagnosis.Status, TaskID: taskID, PreparationRef: execution.Job.ID})
			if e != nil || status.Snapshot == nil {
				// 정한 횟수까지는 다시 묻는다(C10). 다 쓰면 실행을 멈추고 결과를 unknown으로 둔다.
				// A target stop may already be draining model usage. A failed
				// status read with that cancelled context must not hard-cancel it.
				statusLost = urlStatusReadFailed(ctx, cancel, &statusReads) || statusLost
				continue
			}
			statusReads.succeeded()
			s := status.Snapshot
			switch s.State {
			case diagnosis.Completed, diagnosis.Cancelled, diagnosis.Failed, diagnosis.Unknown:
				return p.set(urlSnapshotUpdate(ctx, *s, modelBudget.Snapshot(), accountAuth.final(s.AccountAuth)))
			}
		}
	}
}

type urlGatewayRunner struct {
	runDone      chan struct{}
	runStarted   bool
	closing      bool
	recoveryLive *urlLiveHandler
	backend      *urlPreparationRuntime
	launch       *launchedDiagnosis
	config       launchConfig
	loaded       *urlLoadedProfile
	taskID       string
	// operatorStop은 실행이 운영자 중지(진단 준비 중지가 상위 문맥을 취소)나 대상 철회로 끝났는지 본다. 설치·위임
	// 검사 실패, 상태 조회 실패, 시간 상한은 여기에 들지 않는다(저장 기록은 failed 그대로).
	operatorStop func() bool
	// learnLoginMethods는 제품 대상 회차가 끝날 때 이 회차 모델 로그인에서 배운 방법을 남긴다(확정 단계가 없던 회차 포함,
	// product_login_method.go). 없으면 하지 않는다.
	learnLoginMethods func()
	// persist는 마감 결과를 저장 기록에 남긴다. nil이면 감독자의 PersistRunOutcomeStoredStop이다(시험이 바꾼다).
	persist func(ctx context.Context, closureErr error, operatorStop bool) (bool, error)
	mu      sync.Mutex
	closed  *diagnosis.Closure
	runErr  error
}

func (r *urlGatewayRunner) Run(ctx context.Context) error {
	r.mu.Lock()
	if r.closing || r.runStarted || r.launch == nil || r.launch.supervisor == nil {
		r.mu.Unlock()
		return errPreparation
	}
	r.runStarted = true
	if r.runDone == nil {
		r.runDone = make(chan struct{})
	}
	r.mu.Unlock()
	// 감독자는 실패 사유를 오류에 실어 돌려준다(B1). 진단 실행 상태가 그 사유를 싣는다.
	err := r.launch.supervisor.Run(ctx, r.taskID, 0, "")
	r.mu.Lock()
	r.runErr = err
	close(r.runDone)
	r.mu.Unlock()
	return err
}
func (r *urlGatewayRunner) final() *diagnosis.Closure {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed == nil {
		return nil
	}
	value := *r.closed
	return &value
}

// urlTimeCloseShare는 시간 상한 마감에 쓰는 유예·결과 저장 여유가 각각 회차 실행 시간에서 차지할 수 있는 몫의
// 분모다. 짧은 회차도 실행 시간의 절반 이상은 작업에 쓴다.
const urlTimeCloseShare = 4

// urlTimeBudgetClose는 시간 상한 마감 시작 시각과 진행 중 작업 유예를 정한다. E③ 확정 단계 시간 몫(confirm, 실행 시작 때
// 발급 정책에 적은 값), 유예(엔진 정리 유예 상한), 결과 저장 여유(launch 정리 시간 상한)를 실행 끝 시각에서 빼서, 모델 단계가
// 시간 상한까지 가도 확정 단계가 예약한 시간을 다 쓰고 마감이 승인한 실행 시간 안에서 끝나게 한다. 계획이 비어도 마감하지
// 않으므로(원본과 같은 끝 규칙) 확정 단계를 켠 회차는 보통 이 시각에 모델 단계를 끝낸다. 확정 몫은
// server.ComputeE3ConfirmationShare가 실행 시간의 1/4 이하로 정하므로 모델 단계는 실행 시간의 1/4 이상을 쓴다.
func urlTimeBudgetClose(end time.Time, budget, shutdown, confirm time.Duration) (time.Time, time.Duration) {
	drain := min(server.FirstDiagnosisTimeBudgetDrain, budget/urlTimeCloseShare)
	margin := min(shutdown, budget/urlTimeCloseShare)
	return end.Add(-confirm - drain - margin), drain
}

// urlTimeLimit은 감독자에 넣은 시간 상한을 회차 상태 값으로 옮긴다. 정리 여유는 나머지(상한 − 모델 마감 − 유예 − 확정 몫)라
// 식이 늘 맞는다. 밀리초로 정확히 나타낼 수 없거나 음수가 되는 값은 만들지 않는다(nil: 추정 값을 게시하지 않음).
func urlTimeLimit(end, closeAt time.Time, drain, confirm time.Duration) *diagnosisprep.TimeLimit {
	margin := end.Sub(closeAt) - drain - confirm
	for _, d := range []time.Duration{drain, confirm, margin} {
		if d < 0 || d > 24*time.Hour || d%time.Millisecond != 0 {
			return nil
		}
	}
	return &diagnosisprep.TimeLimit{RunDeadlineAt: end.UTC(), ModelCloseAt: closeAt.UTC(), ModelDrainMS: drain.Milliseconds(),
		ConfirmationReserveMS: confirm.Milliseconds(), ShutdownMarginMS: margin.Milliseconds()}
}

// urlStoppedUpdate는 실행 문맥이 끝나 멈춘 실행(운영자 중지·대상 철회·결속 계정 변경·상태 조회 포기)의 마감 갱신이다.
// 마감과 사용량을 확인하지 못하면 결과 불명으로 둔다.
func urlStoppedUpdate(ctx context.Context, state *diagnosis.Closure, usage diagnosisprep.ModelUsage, statusLost bool) func(*diagnosisprep.Update) {
	return func(u *diagnosisprep.Update) {
		u.Phase = diagnosisprep.Report
		u.State = diagnosisprep.Cancelled
		u.ReasonCode = urlStopReason(ctx)
		if statusLost {
			markURLStatusLost(u)
		}
		u.ModelUsage = &usage
		u.Started = true
		u.DrainComplete = state.DrainComplete
		u.ResultReady = state.ResultReady
		// 마감 때 읽은 intent 결과 개수(C08 2-2). urlClosingResult가 중지에는 개수만 남긴다.
		u.Result = state.Result
		u.AccountAuth = state.AccountAuth
		if !state.DrainComplete || !state.ResultReady {
			u.State = diagnosisprep.Unknown
			u.ReasonCode = "execution_closure_unconfirmed"
		}
		if !usage.UsageKnown {
			u.State = diagnosisprep.Unknown
			u.ReasonCode = "model_usage_unknown"
		}
	}
}

// urlSnapshotUpdate는 진단 실행이 스스로 끝난 상태(completed·cancelled·failed·unknown)의 마감 갱신이다. 실행이 분류한
// 사유(failed·unknown)를 상태까지 싣고, 중지는 원인 있는 중지만 이름을 붙인다(B1). 사용량을 확인하지 못하면 결과 불명이다.
func urlSnapshotUpdate(ctx context.Context, s diagnosis.Snapshot, usage diagnosisprep.ModelUsage, auth map[string]string) func(*diagnosisprep.Update) {
	return func(u *diagnosisprep.Update) {
		u.Phase = diagnosisprep.Report
		u.State = diagnosisprep.State(s.State)
		u.Started = s.Started
		u.DrainComplete = s.DrainComplete
		u.ResultReady = s.ResultReady
		u.ModelUsage = &usage
		u.Result = s.Result
		u.AccountAuth = auth
		u.ReasonCode = s.ReasonCode
		if s.State == diagnosis.Cancelled {
			u.ReasonCode = urlStopReason(ctx)
		}
		if !usage.UsageKnown {
			u.State = diagnosisprep.Unknown
			u.ReasonCode = "model_usage_unknown"
		}
	}
}

// urlClosingResult는 마감 갱신의 실행 결과 칸을 상태에 맞춘다. 결과는 completed로 마감한 경우에 싣고, 중지
// (cancelled)에는 intent 결과 개수만 싣는다(계약 §3.2). 마감 확인 실패 등으로 상태가 바뀌었으면 지운다.
func urlClosingResult(u diagnosisprep.Update) diagnosisprep.Update {
	switch u.State {
	case diagnosisprep.Completed:
	case diagnosisprep.Cancelled:
		if u.Result != nil {
			u.Result = &diagnosis.RunResult{IntentOutcomes: u.Result.IntentOutcomes}
		}
		u.DiagnosticLogIncomplete = false
	default:
		u.Result = nil
		u.DiagnosticLogIncomplete = false
	}
	// 계정별 인증 상태는 인증 준비 뒤의 running·stopping과 completed·cancelled·failed에 싣는다(계약 §2·§3.4). 준비 중·
	// 결과 불명 등에는 싣지 않는다.
	switch u.State {
	case diagnosisprep.Running, diagnosisprep.Stopping, diagnosisprep.Completed, diagnosisprep.Cancelled, diagnosisprep.Failed:
	default:
		u.AccountAuth = nil
	}
	return u
}

// launchAccountAuth는 실행 runtime이 아는 시험 계정별 인증 준비 결과다. 계정을 결속하지 않았거나 모르면 nil이다.
func launchAccountAuth(runtime any) map[string]string {
	if a, ok := runtime.(interface{ AccountAuth() map[string]string }); ok {
		return diagnosis.CloneAccountAuth(a.AccountAuth())
	}
	return nil
}

// launchAccountAuthNow는 실행 중 상태 응답용 계정별 인증 상태다(확정 단계와 같은 기준). 인증 준비 전이거나 지금 세션을
// 볼 수 없으면 ok가 거짓이다(앞에 실은 값을 유지한다).
func launchAccountAuthNow(runtime any) (map[string]string, bool) {
	a, ok := runtime.(interface {
		AccountAuthNow() (map[string]string, bool)
	})
	if !ok {
		return nil, false
	}
	auth, known := a.AccountAuthNow()
	auth = diagnosis.CloneAccountAuth(auth)
	return auth, known && auth != nil
}

// accountAuthProgress는 실행 중에 실은 계정별 인증 상태다. 바뀐 때만 다시 싣고, 마감 갱신은 마지막으로 실은 값을 잇는다
// (끝나는 순간 최초 인증 결과로 되돌아가 화면 값이 뒤집히지 않게, 2026-11-25 사용자 지시).
type accountAuthProgress struct {
	published map[string]string
}

// next는 지금 상태가 앞에 실은 값과 다르면 실을 값을 돌려준다.
func (a *accountAuthProgress) next(runtime any) (map[string]string, bool) {
	auth, ok := launchAccountAuthNow(runtime)
	if !ok || maps.Equal(auth, a.published) {
		return nil, false
	}
	return auth, true
}

// final은 마감 갱신에 실을 값이다. 실행 중에 실은 값이 있으면 그 값, 없으면 마감 결과의 값이다.
func (a *accountAuthProgress) final(closing map[string]string) map[string]string {
	if a.published != nil {
		return diagnosis.CloneAccountAuth(a.published)
	}
	return closing
}

// E③ 시작 검사는 최초 준비 기록 대신 같은 회차에 지금 결속된 세션을 본다. 뒤이어 E③가 재로그인·신원을 확인한다.
func launchAccountAuthForE3(runtime any) map[string]string {
	if a, ok := runtime.(interface{ AccountAuthForE3() map[string]string }); ok {
		return diagnosis.CloneAccountAuth(a.AccountAuthForE3())
	}
	return launchAccountAuth(runtime)
}

func (r *urlGatewayRunner) Close(ctx context.Context) (diagnosis.Closure, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closing = true
	if r.closed != nil {
		return *r.closed, nil
	}
	resultErr := r.launch.runtime.Close(ctx)
	drained := resultErr == nil
	if state, ok := r.launch.runtime.(interface{ ResourcesClosed() bool }); ok {
		drained = state.ResourcesClosed()
	}
	closureErr := resultErr
	if drained {
		closureErr = nil
	}
	// 회차 기록(로그인 시도 행)이 다 쓰인 뒤 배운 방법을 남긴다. 확정 단계가 이미 남겼으면 같은 시도라 다시 쓰지 않는다.
	if drained && r.learnLoginMethods != nil {
		r.learnLoginMethods()
	}
	stored, saveErr := r.persistOutcome(ctx, closureErr, r.operatorStop != nil && r.operatorStop())
	result := diagnosis.Closure{DrainComplete: drained, ResultReady: stored && saveErr == nil, Result: r.launch.supervisor.ClosureResult(), AccountAuth: launchAccountAuth(r.launch.runtime)}
	if drained {
		// map 교체는 진행 중 HTTP handler가 끝난 뒤 수행한다. 실행 DB와 보고서 DB는 별개다.
		r.backend.mu.Lock()
		live := r.backend.live[r.taskID]
		delete(r.backend.live, r.taskID)
		r.backend.mu.Unlock()
		if live != nil && live.drain(ctx) != nil {
			result.DrainComplete = false
			r.closed = &result
			return result, errPreparation
		}
		if result.ResultReady {
			r.attachClosedReport(ctx)
		}
		if r.closeStores() != nil {
			result.DrainComplete = false
			r.closed = &result
			return result, errors.Join(errPreparation, saveErr)
		}
	}
	r.closed = &result
	if result.DrainComplete {
		r.forgetRecovery()
	}
	if !drained {
		return result, errors.Join(resultErr, saveErr)
	}
	return result, runCloseError(resultErr, r.runErr, saveErr)
}

func (r *urlGatewayRunner) persistOutcome(ctx context.Context, closureErr error, operatorStop bool) (bool, error) {
	if r.persist != nil {
		return r.persist(ctx, closureErr, operatorStop)
	}
	return r.launch.supervisor.PersistRunOutcomeStoredStop(ctx, closureErr, operatorStop)
}

// attachClosedReport는 결과를 저장한 회차의 저장 보고서 조회를 미리 연다. 호출자는 runner.mu를 소유한다.
// 열지 못해도 마감 오류로 돌려주지 않는다(B2). 결과 저장과 자원 종료는 이미 확인됐으므로, 조회 장애가 회차 상태를
// unknown(closure_unconfirmed)으로 덮지 않게 한다. 보고서 경로는 다음 조회 때 다시 연다(ServeHTTP 저장 보고서 분기, 계속
// 못 열면 503). 실패는 진단 로그 report_service 단계와 서버 로그에 남긴다.
func (r *urlGatewayRunner) attachClosedReport(ctx context.Context) {
	task, err := strconv.ParseInt(r.taskID, 10, 64)
	var report *savedReportService
	if err == nil {
		open := r.backend.openReport
		if open == nil {
			open = r.backend.openURLReport
		}
		report, err = open(r.backend.ctx, r.loaded, task)
	}
	if err != nil || report == nil {
		log.Printf("[report] 결과 저장 뒤 보고서 조회를 열지 못함: 다음 조회 때 다시 연다")
		_ = diagnosticlog.Emit(ctx, diagnosticlog.Event{Component: "cli", Event: "stage_finished", Stage: "report_service", Status: "failed", ReasonCode: "report_service_failed"})
		return
	}
	r.backend.mu.Lock()
	r.backend.reports[r.taskID] = report
	r.backend.mu.Unlock()
}

// runCloseError는 자원을 다 닫은 실행의 마감 오류다. 마감 오류가 Run이 돌려준 실행 실패와 정확히 같은 값이면 실행 결과이지
// 마감 실패가 아니므로 저장 오류만 남긴다(진단 서비스가 failed·사유로 싣는다). 다른 마감·검증 오류가 있으면 숨기지 않는다
// (unknown).
func runCloseError(resultErr, runErr, saveErr error) error {
	if resultErr != nil && (!errors.Is(resultErr, server.ErrFirstDiagnosisOutcome) || !onlyRunOutcome(resultErr, runErr)) {
		return errors.Join(resultErr, saveErr)
	}
	return saveErr
}
func (b *urlPreparationRuntime) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if server.ProductCandidatePath(r) {
		b.serveLiveCandidates(w, r)
		return
	}
	task := r.URL.Query().Get("task")
	if tail, ok := strings.CutPrefix(r.URL.Path, "/api/tasks/"); ok {
		task = strings.Split(tail, "/")[0]
	}
	id, err := strconv.ParseInt(task, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != task || b.endpoint == nil {
		http.Error(w, "저장 진단을 확인할 수 없습니다", 404)
		return
	}
	auth, err := b.endpoint.Call(r.Context(), diagnosisprep.Request{Version: diagnosisprep.Version, RequestID: "report-binding", Command: diagnosisprep.AuthorizeTask, Principal: "ARTEX", TaskID: task})
	if err != nil || auth.Authorized == nil || !*auth.Authorized || auth.Job == nil || auth.Job.TaskID != task {
		http.Error(w, "작업 결속을 확인할 수 없습니다", 403)
		return
	}
	// 후보별 접근통제 정책 확인(계약 access-policy-confirmation §6): 후보·원본 관찰·실행 결속·대상 정책을 함께 읽는다.
	if candidate, ok := candidateAccessPolicyRoute(r.URL.Path); ok {
		b.serveCandidateAccessPolicy(w, r, auth.Job, candidate)
		return
	}
	// 작업대 실데이터(통제 정책·전송 통제 흐름)는 실행 결속 디렉터리에서 직접 읽는다(계약 workbench-live-data §3·§4).
	if view := liveDataView(r.URL.Path); view != "" {
		r = r.WithContext(withJobModelUse(withJobAccountAuth(r.Context(), auth.Job.AccountAuth), auth.Job))
		serveLiveDataWith(w, r, b.config.RunsDir, auth.Job.ID, view, b.liveExplorationRequests)
		return
	}
	if auth.Job.Scope != nil {
		r = r.WithContext(server.WithDiagnosticReportScope(r.Context(), task, *auth.Job.Scope))
	}
	if b.product != nil && (r.URL.Path == "/api/report/diagnostic" || r.URL.Path == "/api/report/diagnostic/remediation") {
		r = r.WithContext(server.WithDiagnosticProductReport(r.Context(), task, auth.Job.ID,
			productPreparationEndpoint{base: b.endpoint, product: b.product}))
	}
	b.mu.RLock()
	if live := b.live[task]; live != nil {
		b.mu.RUnlock()
		live.ServeHTTP(w, r)
		return
	}
	if report := b.reports[task]; report != nil {
		b.mu.RUnlock()
		report.handler.ServeHTTP(w, r)
		return
	}
	b.mu.RUnlock()
	// 재시작 후 저장 결과 조회는 실행이나 모델을 복원하지 않는다.
	b.mu.Lock()
	if b.reports[task] == nil {
		targetRef := ""
		if auth.Job.Scope != nil {
			targetRef = auth.Job.Scope.TargetRef
		}
		loaded, loadErr := b.loadForReport("ARTEX", auth.Job.Input, true, targetRef, auth.Job.SourceDigest)
		if loadErr == nil {
			defer loaded.clearMaterials()
			// 만료는 저장 보고서를 지우지 않지만 설치/DB pin 교체를 과거 task에 적용하지 않는다.
			valid := diagnosisprep.SourceDigest(auth.Job.Input, loaded.inspection.InstallationDigest) == auth.Job.SourceDigest
			for _, pin := range loaded.pins {
				if pin.check() != nil {
					valid = false
					break
				}
			}
			if valid {
				report, openErr := b.openURLReport(b.ctx, loaded, id)
				if openErr == nil {
					for _, pin := range loaded.pins {
						if pin.check() != nil {
							valid = false
							break
						}
					}
					if !valid {
						_ = report.close()
					} else {
						b.reports[task] = report
					}
				}
			}
		}
	}
	b.mu.Unlock()
	b.mu.RLock()
	report := b.reports[task]
	b.mu.RUnlock()
	if report == nil {
		http.Error(w, "저장 보고서를 사용할 수 없습니다", 503)
		return
	}
	report.handler.ServeHTTP(w, r)
}
func (b *urlPreparationRuntime) closeReports() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	var err error
	for task, report := range b.reports {
		err = errors.Join(err, report.close())
		delete(b.reports, task)
	}
	return err
}

var _ diagnosisprep.Backend = (*urlPreparationRuntime)(nil)
var _ http.Handler = (*urlPreparationRuntime)(nil)

// urlDiagnosticLogLoss는 진단 로그 장애가 있었으면 사유와 누락 건수만 서버 로그로 남긴다. 기록 내용은 남기지 않는다.
// URL 실행은 진단 경고 stderr를 버리기 때문에(launch 진단 기본 출력) 이 줄이 운영자가 보는 유일한 흔적이다.
func urlDiagnosticLogLoss(logger *diagnosticlog.Logger, printf func(string, ...any)) {
	if logger == nil || logger.Err() == nil {
		return
	}
	printf("[first-diagnosis] 진단 로그 기록 실패: 사유=%s 누락=%d건", diagnosticFailureCode(logger.Err()), logger.Dropped())
}

// markDiagnosticLogWarning은 진단 로그 상태를 실행 결과에 반영하는 유일한 곳이다. 진단 로그는 감사가 아니다
// (P3 결정안 C10). 기록 실패·관찰 불완전 표시는 실행 상태를 바꾸지 않고, 완료 실행에 경고 사유로만 남긴다.
// 실행 종료·감사·결과 저장의 확인은 Update의 다른 값(DrainComplete·ResultReady·ModelUsage)이 맡는다.
func markDiagnosticLogWarning(u *diagnosisprep.Update, logFailed, observationIncomplete bool) {
	// 마감 사유(reason_code)와 따로 둔다. 다른 사유가 있어도 경고가 덮이지 않는다(실행 결과 상태 값 계약 §3.2).
	if u.State == diagnosisprep.Completed && (logFailed || observationIncomplete) {
		u.DiagnosticLogIncomplete = true
	}
}

// urlRuntimeCheck는 실행 중 단계마다 쓰는 공통 검사다: 문맥, 설치·위임·대상 승인(current).
// 진단 로거 상태는 보지 않는다(P3 결정안 C10). 로거를 처음 만들 수 없으면 실행 전에 실패하는 것은 따로다.
func urlRuntimeCheck(ctx context.Context, current func() error) func() error {
	return func() error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return current()
	}
}

// urlModelObserver는 모델 예산의 예약·정산 기록 콜백이다. 새 예약(요청 수 증가) 전에 admission 검사를 하고
// (checkAdmission이면), 저장은 save가 맡는다. 진단 로그 기록 실패는 예약을 막지 않는다(C10). 이 콜백이
// 오류를 내면 모델 예산이 영구 차단되므로, 여기에 진단 로거 의존을 넣지 않는다.
func urlModelObserver(ctx context.Context, startedAt time.Time, checkAdmission bool, check func() error, save func(diagnosisprep.ModelUsage) error) func(diagnosisprep.ModelUsage) error {
	var lastModelRequest int64
	return func(usage diagnosisprep.ModelUsage) error {
		if usage.Requests > lastModelRequest {
			// 대상 호출 admission은 예약 전에 검사한다. 마감 usage는 종료 뒤에도 저장한다.
			if checkAdmission && check() != nil {
				return errPreparation
			}
			lastModelRequest = usage.Requests
			if usage.Requests == 1 {
				_ = diagnosticlog.Emit(ctx, diagnosticlog.Event{Component: "cli", Event: "model_request_started", Stage: "model_call", Status: "started", Count: 1, DurationMS: time.Since(startedAt).Milliseconds()})
			}
		}
		return save(usage)
	}
}

// 진단 로그 기록 실패는 여기서 실행을 취소하지 않는다(P3 결정안 C10). 감사·E② 집행 장애는 실행 경로가 직접 멈춘다.
func watchURLPreparation(hard context.Context, done <-chan struct{}, ticks <-chan time.Time, current func() error, cancel context.CancelFunc, stopTarget context.CancelCauseFunc) {
	for {
		select {
		case <-done:
			return
		case <-hard.Done():
			return
		case <-ticks:
			if err := current(); err != nil {
				// 대상 철회와 결속 계정 변경(해제·만료·판 변경·자격 교체)은 운영자 쪽 사건이다. 원인을 실어 멈추고 마감은
				// 이어서 확인한다. 실행 결과에 원인이 남는다(C14, 계약 run-outcome-states §3.4).
				if errors.Is(err, server.ErrFirstDiagnosisTargetEnded) || errors.Is(err, errAccountBindingChanged) {
					stopTarget(err)
					continue
				}
				// 설치·위임 재확인 실패(승인 기간 밖, 보호 파일 변경, 대상 기록 확인 실패)는 지금처럼 즉시 멈춘다. 원인을 실어
				// 끝 상태 사유로 운영자 중지와 구분한다(B1, 상태 값은 측정 뒤 결정).
				stopTarget(errAuthorityRecheckFailed)
				cancel()
				return
			}
		}
	}
}

// errAuthorityRecheckFailed는 실행 중 설치·위임 재확인(urlLoadedProfile.current)이 실패해 멈춘 원인이다.
var errAuthorityRecheckFailed = errors.New("authority_recheck_failed")

// errProgressSaveFailed는 실행 중 진행 상태(실행 시작·계정별 인증 상태)를 진단 준비 서비스에 저장하지 못해 멈춘 원인이다.
var errProgressSaveFailed = errors.New("progress_save_failed")

// stopRunForProgress는 진행 저장 실패로 실행을 즉시 멈춘다(Publish 계약: 실패는 실행 허가가 아니다). 원인을 실어 끝 상태
// 사유로 운영자 중지와 구분한다(B1).
func stopRunForProgress(stopTarget context.CancelCauseFunc, cancel context.CancelFunc) {
	stopTarget(errProgressSaveFailed)
	cancel()
}

// urlStopReason은 중지(cancelled) 실행의 사유 코드다. 결속한 시험 계정이 해제·만료·판 변경·자격 교체되어 새 송신을
// 멈춘 경우(C14), 대상 승인이 철회·만료된 경우, 실행 중 설치·위임 재확인이나 진행 저장이 실패한 경우, 모델 요청에 보호 값이
// 들어 있어 보내기 전 검사가 멈춘 경우, 회차 실행 시간 한도(hard 문맥 기한)에 닿은 경우(B1)에 이름을 붙인다. 운영자 중지의 stop_requested는 진단 준비 서비스가 중지 요청 때
// 붙이고 끝 상태에서 지우지 않는다. 원인을 모르는 중지는 사유 없이 둔다.
//
// 실행 시간 한도는 시간 상한 마감(budget_limited, #830·#964)과 다른 경로다. 감독자는 실행 끝 시각에서 확정 몫·유예·결과
// 저장 여유를 뺀 때 마감을 시작해 보통 completed·budget_limited로 끝난다. 그 마감이 남긴 여유 안에 끝나지 않으면 hard 문맥
// 기한이 실행을 끊고, 그때 이 사유가 붙는다.
func urlStopReason(ctx context.Context) string {
	switch cause := context.Cause(ctx); {
	case errors.Is(cause, errAccountBindingChanged):
		return "account_binding_changed"
	case errors.Is(cause, server.ErrFirstDiagnosisTargetEnded):
		return "target_ended"
	case errors.Is(cause, errAuthorityRecheckFailed):
		return "authority_recheck_failed"
	case errors.Is(cause, errProgressSaveFailed):
		return "progress_save_failed"
	case errors.Is(cause, server.ErrModelInputProtectedValue):
		return server.ModelInputProtectedValueReason
	case errors.Is(cause, context.DeadlineExceeded):
		return "run_time_limit_reached"
	}
	return ""
}

// urlProtectedValueStop은 보내기 전 검사가 보호 값이 든 모델 요청을 막았을 때 회차 실행 문맥을 그 원인으로 끊는 함수다
// (urlStopReason이 model_input_protected_value를 붙인다).
func urlProtectedValueStop(stopTarget context.CancelCauseFunc) func() {
	return func() { stopTarget(server.ErrModelInputProtectedValue) }
}

// urlFailureReason은 알려진 실패의 사유다. 보내기 전 검사가 회차를 멈췄으면(실행 문맥 원인 ErrModelInputProtectedValue) 그 뒤
// 어느 단계(준비 계획 등)에서 실패로 끝나도 그 사유를 남긴다. 아니면 code 그대로다.
func urlFailureReason(ctx context.Context, code string) string {
	if errors.Is(context.Cause(ctx), server.ErrModelInputProtectedValue) {
		return server.ModelInputProtectedValueReason
	}
	return code
}

// urlOperatorStop은 실행 문맥이 운영자 중지(진단 준비 서비스가 상위 문맥을 취소)·대상 철회
// (ErrFirstDiagnosisTargetEnded)·결속 계정 변경으로 끝났는지 본다. 감시자의 설치·위임 검사 실패, 상태 조회·진행 저장
// 실패, 시간 상한은 원인 없는 취소나 시간 초과라 운영자 중지가 아니다.
func urlOperatorStop(parent, ctx context.Context) bool {
	cause := context.Cause(ctx)
	return parent.Err() != nil || errors.Is(cause, server.ErrFirstDiagnosisTargetEnded) || errors.Is(cause, errAccountBindingChanged)
}

// A failed read after a soft target stop must preserve an active usage drain.
// cancelURLStatusFailure는 진행 중인 실행을 멈추고 멈췄는지 돌려준다. 대상 철회로 이미 정리 중이면 건드리지 않는다.
func cancelURLStatusFailure(ctx context.Context, cancel context.CancelFunc) bool {
	if ctx.Err() == nil {
		cancel()
		return true
	}
	return false
}

// urlStatusReads는 실행 상태 조회의 연속 실패를 센다(C10). retries만큼은 다시 묻고, 그보다 많이 연속으로 실패하면
// 포기한다. 한 번 성공하면 다시 센다.
type urlStatusReads struct{ retries, failures int }

func (s *urlStatusReads) failed() bool {
	s.failures++
	return s.failures > s.retries
}

func (s *urlStatusReads) succeeded() { s.failures = 0 }

// urlStatusReadFailed는 상태 조회 실패 한 번을 처리한다. 정한 횟수를 넘어 진행 중인 실행을 멈췄으면 true다(결과 불명).
func urlStatusReadFailed(ctx context.Context, cancel context.CancelFunc, reads *urlStatusReads) bool {
	return reads.failed() && cancelURLStatusFailure(ctx, cancel)
}

// markURLStatusLost는 상태 조회를 다 못 해 멈춘 실행을 unknown으로 둔다(C10). 이미 다른 사유로 unknown이면 그 사유를 둔다.
func markURLStatusLost(u *diagnosisprep.Update) {
	if u.State == diagnosisprep.Cancelled {
		u.State = diagnosisprep.Unknown
		u.ReasonCode = "status_read_failed"
	}
}

func settleProductWorkflow(ctx context.Context, flow *diagnosisflow.Controller, u diagnosisprep.Update, finish func(*diagnosisprep.Update)) diagnosisprep.Update {
	finish(&u)
	if u.ModelUsage != nil && !u.ModelUsage.UsageKnown {
		u.State = diagnosisprep.Unknown
		u.ReasonCode = "model_usage_unknown"
	}
	if flow != nil {
		if flow.Failed() && u.State != diagnosisprep.Unknown {
			u.State = diagnosisprep.Failed
			u.ReasonCode = "workflow_failed"
		}
		if flow.Close(context.WithoutCancel(ctx), workflowTerminal(u.State)) != nil && u.State != diagnosisprep.Unknown {
			u.State = diagnosisprep.Failed
			u.ReasonCode = "workflow_projection_failed"
		}
	}
	return u
}

// urlDiagnosisGoal은 작업 목표 문장을 승인 기록의 메서드·작업 방식·결속 계정 라벨로 만든다(루프 복원 결정안 §3, C25). 모델이 정한
// 값이 아니다. 읽기 메서드만 승인됐으면 읽기 전용이라고 적는다. 쓰기 메서드가 승인됐으면 그 메서드를 밝히고, 건별 확인 흐름
// (수동 모드, 작업 방식 없는 실행)에서는 요청마다 운영자 확인을 받아야 E②가 보낸다고, 자동 모드에서는 사전 승인 범위 안에서
// 건별 확인 없이 보낸다고 적는다(C21). 실제 허용·차단은 E②가 정한다.
//
// 목적 문장은 취약점 찾기다. 원본 ARTEX는 사람이 쓴 목표("대상의 취약점을 찾아라")를 목표 분해기가 결과로 나누는데, 이
// 문장이 관찰·후보 모으기만 말하면 분해기가 "엔드포인트 정리" 같은 목표를 만들고 Planner가 탐색이 끝나자마자 그 목표를
// 달성으로 마감한다(2026-11-14 소유 Juice Shop 회차: 목표 하나가 탐색 뒤 met, 진단 Worker 둘이 명령 1·3번 만에 멈춤,
// 후보 제출 0). 인가(IDOR·접근통제)를 먼저 적는 것은 개발 계획의 초기 집중 순서다. 계정 라벨은 이름만이고 세션 값은
// Worker 실행에서만 준다(CLAUDE.md 규칙 2).
// urlDiagnosisGoal은 작업 목표 전체 문장이다. 공통 부분·제품 전용 부분은 urlDiagnosisGoalParts가 나눠 준다.
// 시험용 줄임 함수라 계정 문장은 프로그램 로그인 판이다(모델 직접 로그인 판은 urlDiagnosisGoalParts로 본다).
func urlDiagnosisGoal(target, workflowMode string, methods, paths, accountLabels []string) string {
	full, _, _ := urlDiagnosisGoalParts(target, workflowMode, methods, paths, accountLabels, false)
	return full
}

// urlDiagnosisGoalParts는 목표 전체 문장과, 원본(B) 본문에도 같게 들어가는 공통 부분, 제품(O)에만 있는 부분(E② 경계·
// 워크플로·끝 문장을 순서대로 이은 글)을 돌려준다. 실행 기록에는 두 부분의 SHA를 따로 남긴다(평가 결정안 §6).
func urlDiagnosisGoalParts(target, workflowMode string, methods, paths, accountLabels []string, modelLogin bool) (full, common, product string) {
	var writes []string
	for _, m := range methods {
		if m != "GET" && m != "HEAD" {
			writes = append(writes, m)
		}
	}
	scope := "Inspect the approved read-only HTTPS target " + target + " through the enforced E2 boundary and find its security vulnerabilities. Approved methods: " + strings.Join(methods, ", ") + "."
	if len(writes) > 0 {
		scope = "Inspect the approved HTTPS target " + target + " through the enforced E2 boundary and find its security vulnerabilities. Approved methods: " + strings.Join(methods, ", ") + "."
		if workflowMode == diagnosisflow.Auto {
			scope += " Write methods (" + strings.Join(writes, ", ") + ") are pre-approved for this automatic run within the approved scope: E2 sends them without per-request confirmation and still blocks requests outside the scope. Never resend a request whose result is unknown."
		} else {
			scope += " Write methods (" + strings.Join(writes, ", ") + ") are approved only per request: E2 holds each such request until the operator confirms it. Never invent that confirmation and never resend a request whose result is unknown."
		}
	}
	common = urlDiagnosisCommonGoal(urlGoalOrigin(target), paths, accountLabels, modelLogin)
	if workflowMode == "" {
		tail := " Do not request other origins."
		if len(writes) == 0 {
			tail = " Do not request state changes or other origins."
		}
		return scope + common + tail, common, scope + tail
	}
	flow := " Workbench workflow mode: " + workflowMode + ". First prepare an initial discovery intent. The host will perform bounded discovery in the protected Worker. After discovery, plan deep diagnostic intents from the endpoints the server lists, following the workflow instructions given with them."
	if len(writes) == 0 {
		flow += " State-changing requests require separately granted scope; never invent that permission."
	}
	tail := " Do not request other origins."
	return scope + flow + common + tail, common, scope + flow + tail
}

// urlGoalOrigin은 점검 주소의 origin(scheme://host[:port])이다. 승인 경로를 같은 origin의 절대 URL로 렌더할 때 쓴다.
func urlGoalOrigin(target string) string {
	u, err := url.Parse(target)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// urlDiagnosisCommonGoal은 목표 문장 중 원본(B) 작업 본문에도 바이트까지 같게 들어가는 부분이다: 승인 경로 목록,
// 목적(인가 먼저·시험했다고 볼 범위), 보고 문장. E② 경계·워크플로 문장은 제품(O)에만 있는 선언 차이라 여기 넣지
// 않는다(평가 결정안 exploration-split-decision §6, 2026-11-16 사용자 결정). 대상 특정 경로나 평가 대상 지식은
// 넣지 않는다(CLAUDE.md 규칙 7). 바꾸면 testdata/goal-common-example.txt와 평가 러너의 B 본문을 같이 바꾼다.
func urlDiagnosisCommonGoal(origin string, paths, accountLabels []string, modelLogin bool) string {
	text := ""
	if len(paths) > 0 && origin != "" {
		// 점검 주소 하나만 주면 모델이 그 경로를 대상 전체로 여긴다(VAmPI 2차 회차: 진단 요청 67건이 모두 점검 주소
		// 경로 아래로만 갔다). 승인 경로 전체를 시작점으로 알린다. 보낼 수 있는 범위는 E②가 정하므로 통제는 그대로다.
		// 맨 경로 대신 같은 origin의 절대 URL로 점검 주소 뒤에 렌더한다. 점이 든 경로(/openapi.json 등)가 맨 글자로 있으면
		// 원본 parseTarget·러너 작업 본문 검사가 도메인으로 읽고, 목표 분해기가 범위 등록 때 호스트로 오독할 수 있다.
		// URL 끝에 쉼표 같은 문장 부호가 붙어 한 URL로 잡히지 않게 공백으로 구분한다.
		urls := make([]string, 0, len(paths))
		for _, expression := range paths {
			if strings.HasPrefix(expression, "=") {
				urls = append(urls, origin+strings.TrimPrefix(expression, "=")+" (exact)")
				continue
			}
			urls = append(urls, origin+expression)
		}
		text += " Approved paths on this origin, space-separated: " + strings.Join(urls, " ") + " . Each listed URL covers that path and everything under it, except a URL marked (exact), which covers only that path without a query string. The given target URL is one starting point among these, not the whole target: explore and test every approved path."
	}
	objective := " Objective: find vulnerabilities and back each one with actual request evidence. Test authorization first: " + goalIDORDefinition + " and " + goalAccessControlDefinition + ". Then test other " + goalOtherTypes + ". Endpoint discovery and mapping are a means, not the objective: the task is done only when the discovered attack surface has been tested for these vulnerability types, not when it has been mapped."
	// 시험했다고 볼 범위(판정 아님, IDOR 확정은 E③ 몫). 인증 없이 누구나 읽는 응답을 IDOR·접근통제 근거로 삼아
	// 목표를 일찍 끝내지 않게 한다(VAmPI 2차 회차: 인증 없이 읽히는 경로 관찰만으로 IDOR·접근통제 목표가 증명됨).
	// 같은 조각을 제품 진단의 유형별 고정 목표(urlDiagnosisGoalSpecs)가 그대로 쓴다.
	objective += " " + goalTestedOnlyWhen + ": " + goalIDORTested + "; " + goalAccessControlTested + ". " + goalPublicReadNotTested
	// 계정 문장은 로그인 방식에 맞춘다. 프로그램 로그인 회차(host가 세션을 줌)는 원본(B) 본문과 바이트까지 같은 문장 그대로다
	// (평가 러너 scripts/eval/runner_goal.py). 모델 직접 로그인 회차(Auth.ModelLogin)는 host가 로그인하지 않으므로 "host가
	// 세션을 준다"는 말이 틀린다(12/5 VAmPI 회차: 모델이 세션을 기다리며 로그인 경로를 추측함). 그 회차만 Worker가 등록 계정으로
	// 직접 로그인한다는 문장과 Planner 계정 요약 제목을 가리킨다. 원본에는 모델 직접 로그인 준비가 없어 이 회차는 원래도 B와
	// 공통 SHA가 달라 짝으로 묶이지 않는다(평가 결정안 exploration-split-decision §6).
	if len(accountLabels) > 0 {
		if modelLogin {
			objective += " Workers log in themselves with the registered test accounts (labels: " + strings.Join(accountLabels, ", ") + "), using each account's bound credentials; the host does not log them in. See [Registered test accounts for this run] for each account's current login state, and plan authorization intents that compare what each account can access."
		} else {
			objective += " The host logs in owned disposable test accounts (labels: " + strings.Join(accountLabels, ", ") + ") before diagnosis and gives Workers their sessions, so plan authorization intents that compare what each account can access."
		}
	}
	report := " Report each potential vulnerability as an unconfirmed review candidate with its evidence; confirmation is decided separately from trusted evidence."
	return text + objective + report
}

// urlGoalAccountLabels는 실행에 결속된 시험 계정 라벨이다(이름만, 정렬). 결속 계정이 없으면 nil이다.
func urlGoalAccountLabels(auth *server.E2HTTPFileAuth) []string {
	if auth == nil {
		return nil
	}
	labels := make([]string, 0, len(auth.Accounts))
	for _, a := range auth.Accounts {
		labels = append(labels, a.Label)
	}
	slices.Sort(labels)
	return labels
}

// urlDiagnosisGoalForRun은 실행 작업과 결속 인증으로 목표 세 부분을 만든다. 계정 라벨과 로그인 방식(모델 직접 로그인 여부)을
// 같은 결속 인증에서 읽는다.
func urlDiagnosisGoalForRun(job diagnosisprep.Job, auth *server.E2HTTPFileAuth) (full, common, product string) {
	return urlDiagnosisGoalParts(job.Input.TargetURL, job.Input.WorkflowMode, job.Scope.Methods, job.Scope.PathPrefixes, urlGoalAccountLabels(auth), urlGoalModelLogin(auth))
}

// urlGoalModelLogin은 실행에 결속된 인증이 모델 직접 로그인 회차인지 본다(server.E2HTTPFileAuth.ModelLogin).
func urlGoalModelLogin(auth *server.E2HTTPFileAuth) bool {
	return auth != nil && auth.ModelLogin
}

// 준비 자원은 gateway가 만들어지기 전에도 별도로 검증·마감할 수 있다.
type urlPreparationRecovery struct {
	mu             sync.Mutex
	taskID         string
	closed         bool
	closeResources func(context.Context) error
}

func (r *urlPreparationRecovery) verify(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil
	}
	if r.closeResources == nil || r.closeResources(ctx) != nil {
		return errPreparation
	}
	r.closed = true
	return nil
}

// 호출자는 runner.mu를 소유한다. manager/권위 DB를 한 번씩 닫고 실패는 확인될 때까지 보존한다.
func (r *urlGatewayRunner) closeStores() error {
	if r.launch.authorityDB != nil {
		if r.launch.authorityDB.Close() != nil {
			return errPreparation
		}
		r.launch.authorityDB = nil
	}
	if r.launch.manager != nil {
		if r.launch.manager.Close() != nil {
			return errPreparation
		}
		r.launch.manager = nil
	}
	return nil
}
func (r *urlGatewayRunner) forgetRecovery() {
	if r.backend == nil {
		return
	}
	r.backend.mu.Lock()
	defer r.backend.mu.Unlock()
	for id, runner := range r.backend.recovery {
		if runner == r {
			delete(r.backend.recovery, id)
		}
	}
}

// VerifyClosure는 Execute 반환 뒤 원래 Run 종료와 자원 마감을 모두 검증한다. 결과는 재작성하지 않는다.
func (b *urlPreparationRuntime) VerifyClosure(ctx context.Context, execution diagnosisprep.Execution) error {
	if ctx == nil || ctx.Err() != nil {
		return errPreparation
	}
	b.mu.RLock()
	runner := b.recovery[execution.Job.ID]
	preparation := b.preparationRecovery[execution.Job.ID]
	b.mu.RUnlock()
	if runner == nil {
		if preparation == nil || preparation.taskID != execution.Job.TaskID || preparation.verify(ctx) != nil {
			return errPreparation
		}
		b.mu.Lock()
		if b.preparationRecovery[execution.Job.ID] == preparation {
			delete(b.preparationRecovery, execution.Job.ID)
		}
		b.mu.Unlock()
		return nil
	}
	if runner.taskID != execution.Job.TaskID || runner.launch == nil || runner.launch.runtime == nil {
		return errPreparation
	}
	runner.mu.Lock()
	runner.closing = true // 아직 진입하지 않은 늦은 Run도 실행을 다시 시작하지 못한다.
	done, started := runner.runDone, runner.runStarted
	closeErr := runner.launch.runtime.Close(ctx)
	state, ok := runner.launch.runtime.(interface{ ResourcesClosed() bool })
	drained := ok && state.ResourcesClosed()
	// 원래 Run은 이 잠금 아래 done을 닫으므로 기다리기 전에 반드시 푼다.
	runner.mu.Unlock()
	if !drained {
		return errPreparation
	}
	if closeErr != nil {
		log.Print("진단 복구: 실행 결과 오류를 유지하며 닫힌 자원을 확인합니다")
	}
	if started {
		if done == nil {
			return errPreparation
		}
		select {
		case <-done:
		case <-ctx.Done():
			return errPreparation
		}
	}
	runner.mu.Lock()
	defer runner.mu.Unlock()
	if runner.recoveryLive != nil && runner.recoveryLive.drain(ctx) != nil {
		return errPreparation
	}
	if runner.closeStores() != nil {
		return errPreparation
	}
	closure := diagnosis.Closure{}
	if runner.closed != nil {
		closure = *runner.closed
	}
	closure.DrainComplete = true
	// 늦은 gateway Close는 같은 마감 증거만 읽는다. 결과·저장 성공을 새로 만들지 않는다.
	runner.closed = &closure
	b.mu.Lock()
	delete(b.live, runner.taskID)
	if b.recovery[execution.Job.ID] == runner {
		delete(b.recovery, execution.Job.ID)
	}
	b.mu.Unlock()
	return nil
}

// 작업 목표 문장과 제품 진단 고정 목표가 같이 쓰는 조각이다. 공통 목표(urlDiagnosisCommonGoal)는 이 조각으로 원본(B) 본문과
// 바이트까지 같은 문장을 만든다(testdata/goal-common-example.txt). 고치면 그 파일과 평가 러너의 B 본문도 같이 바꾼다.
const (
	goalIDORDefinition          = "IDOR (one account reading or using another account's objects by changing an object ID)"
	goalAccessControlDefinition = "broken access control (reaching admin or other-role data and functions without that role)"
	goalOtherTypes              = "web vulnerability types the approved methods can reach, such as injection, sensitive data exposure and security misconfiguration"
	goalTestedOnlyWhen          = "Count authorization as tested only when the requests can show it"
	goalIDORTested              = "IDOR is tested when the same object on an endpoint that requires authentication is requested with each test account's session and the responses are compared"
	goalAccessControlTested     = "broken access control is tested when a function meant for another role is requested with a session that lacks that role and with no session"
	goalPublicReadNotTested     = "Reading data that any unauthenticated client can read does not by itself test IDOR or access control."
)

// goalOtherTypesCoverage는 그 밖 유형 고정 목표에만 붙는 표면별 시험 목록이다(작업 목표 문장에는 없어 원본(B) 본문과 같은
// 문장은 그대로다). "injection, sensitive data exposure ..." 예시만으로는 Planner가 떠올린 유형만 시험하고 목표를 닫았다
// (2026-12-09 세 대상 체인: 서버 측 코드 평가·사용자 이름 열거·조회 응답 칸의 mass assignment·마크다운 렌더링을 한 번도 시도하지
// 않고 "유형별 커버리지 종결"). 대상과 무관한 표면 종류별 목록이며 특정 앱의 경로·칸 이름을 넣지 않는다. 계정 없는 회차에도
// 남는 목표라 계정·세션 낱말을 쓰지 않는다.
// mass assignment는 효과를 확인할 읽기를 같은 경로 조회로 좁히지 않는다. 12/9 흐름 확인 체인 VAmPI에서 등록에 넣은 권한 칸이
// 실제로 저장됐는데(다른 조회에 참으로 나옴), Worker가 그 칸을 보여 주지 않는 같은 경로 조회만 보고 "효과 없음"으로 닫았다.
const goalOtherTypesCoverage = "Cover each discovered input and endpoint by kind, choosing what applies: every parameter, form field, JSON field, header and path segment with injection suited to its context (SQL, NoSQL operators, server-side code or template evaluation, OS command); every value the application stores and shows again with script injection where it is rendered, including other pages, other users' views and markdown or rich text; every URL- or host-like value with server-side request forgery and open redirect; every file- or path-like value with path traversal; login, registration and password reset with user name enumeration through response differences; every write endpoint with mass assignment of fields that only reads show, checked in every read of that record, not just one; numeric and quantity fields with negative, zero and very large values, and one-time actions repeated; every authentication token with its signature, algorithm and expiry handling, checking for a weak signing secret offline against a captured token; library and framework versions the application reveals, against known vulnerabilities. A kind that does not occur on the discovered surface, or that the approved methods cannot reach, needs no test. " + goalOtherTypesClosure

// goalSessionConfig·goalSessionConfigCoverage는 세션 처리·요청 위조·보안 설정·데이터 노출 고정 목표다(작업 73 A4, 사용자 12/10:
// 정답 항목이 아니라 처음 보는 웹앱 기준의 빈 범주). 시험 범위 장부의 아홉 유형은 입력 처리 계열뿐이라, 표준 점검 범주(OWASP WSTG
// 세션 관리·설정·정보 노출) 가운데 이 넷은 3회차까지 시도도 기록도 없었다. 그 밖 유형 목표 문장이 상한에 거의 차서 목표를 따로
// 둔다. 닫는 조건은 같은 장부라 goalOtherTypesClosure를 같이 쓴다. 대상과 무관하고 특정 앱의 경로·칸·쿠키 이름을 넣지 않는다.
// 세션 처리는 받은 응답의 쿠키 속성만 본다. 로그아웃 뒤 무효·로그인 때 값 바뀜 확인은 넣지 않는다: 한 실행 안에서 계정 세션
// 하나를 여러 Worker가 같이 써서(e2HTTPSessionStore), 로그아웃이나 새 로그인(한 사용자 한 세션인 앱)이 다른 Worker의 세션을
// 끊으면 재로그인 몫을 쓰고 401이 '막힘'으로 읽힐 수 있다(윤재상 #1298 P2). 응답 헤더 사실은 Bash 결과의
// response_headers(A4b)에 있다.
const (
	goalSessionConfig         = "session handling, cross-site request forgery, security configuration and sensitive data exposure"
	goalSessionConfigCoverage = "Cover each discovered endpoint for these kinds as well, choosing what applies: every cookie the application sets to keep a login or other state, for its Secure, HttpOnly and SameSite attributes, read from the responses this run gets (session handling; do not send logout or extra login requests for it, because other workers share this run's account sessions); every state-changing request a browser would send with such cookies, for whether a forged request from another site could succeed, considering unpredictable anti-CSRF values, SameSite, and browser restrictions on required custom headers (request forgery); every response for missing or weak security headers, server and framework banners, error or debug detail, default or sample files and directory listings (security configuration); every response that returns records, profiles or lists, for personal, secret or internal fields the feature does not need and for other users' data it shows without changing an object ID (data exposure). response_headers in each Bash result summarizes each request's security-relevant response headers."
)

// 고정 목표에만 붙는 끝 문장이다(작업 목표 문장에는 없다). 목표는 '시험했다'가 조건이지 '취약점을 찾았다'가 아니다.
// goalOtherTypesClosure는 그 밖 유형 목표를 닫는 조건이다(최민준 리뷰 2026-12-09, 작업 54). 12/9 체인에서 시도조차 안 한
// 유형(사용자 이름 열거, 서버 측 코드 평가 등)이 있었는데도 목표가 닫혔다. 그래서 prove_goal은 이 목표를 시험 범위 기록
// (record_coverage)과 E② 전송 기록으로 프로그램이 확인한 뒤에만 받는다(agent coverageGoalRefusal). 이 문장은 그 확인과 같은 조건이다.
const goalOtherTypesClosure = "prove_goal accepts this goal only after record_coverage covers every endpoint asset: the kinds tried on it and, for each other kind, why it does not apply; an endpoint recorded as tried needs a request in this run. While an applicable kind is untried, keep testing instead."

const goalMetWithoutFinding = "This goal is met once that testing has been done, whether or not a vulnerability is found."

// goalAuthzNotApplicable은 인가 목표를 '해당 없음'으로 닫는 좁은 길이다. 계정 하나 회차의 접근통제처럼 대상에 그 기능이
// 정말 없으면 목표가 영원히 열려 회차가 늘 시간 상한까지 가지 않게 둔다. 다만 약한 근거로 닫히는 일(12/2 VAmPI: 처음 찾기
// 의도 하나 끝의 사실로 목표 증명)을 다시 열지 않게, 시험 계정 세션으로 실제 보낸 요청과 그 응답으로 없음을 보인 사실만
// 인정하고, 아직 탐색·시험하지 않았거나 처음 찾기 결과만으로는 안 된다고 못 박는다. what은 "none of them" 뒤 동사구다.
func goalAuthzNotApplicable(what string) string {
	return "The only other way to meet it: if the endpoints discovered in this run were actually requested with the test account sessions and their responses show that none of them " + what + ", a recorded fact that lists those requests and what each response showed meets this goal. Not having explored or tested yet, or the results of the first discovery intent alone, never meet it."
}

// goalAccessControlRoleJudgement는 접근통제 목표의 '해당 없음' 길을 더 좁힌다(접근통제 목표에만 붙고 원본(B) 본문에는 없다).
// 12/10 흐름 확인 3회차 NodeGoat: 시험 계정 둘이 모두 같은 역할(member)이었다. 모델은 `/admin` 404와 회원 둘의 같은 응답만으로
// "다른 역할 기능 없음"이라 적고 목표를 met으로 닫았다. 그때 이미 탐색된 다른 사용자 기록 관리 기능에는 4분 전 '다른 사용자
// 기록 쓰기' 후보가 있었다. 그 기능은 역할 비교 없이 남았다(2회차에는 같은 기능의 기능 권한 후보가 나왔다). 같은 역할 계정끼리는 응답이 같아도 역할을 가를 수 없다.
// 그래서 기능의 정상 동작으로 역할을 판단한다. 객체 ID만 바꿔 남의 기록에 닿은 경우는 IDOR이지 역할 기능의 근거가 아니다.
// 역할 정보가 없어 프로그램이 가를 수 없는 부분이라 지침으로 둔다(운영자 관리자 전용 경로 목록은 발표 뒤 D1).
const goalAccessControlRoleJudgement = "Matching responses from test accounts with the same role do not show that a function is meant for that role; the absence of an admin path does not show that no function for another role exists. Judge each discovered function by its normal purpose. Unless the application shows that every account may use it, treat a function intended to list or manage records across accounts, edit another account's records, or change application-wide settings as meant for another role; include any such function used by a test account in this run. Reaching another account's record solely by changing an object ID in an own-record endpoint is an object-level IDOR observation, not by itself evidence that the function is meant for another role. Test a suspected function for another role with a session lacking that role and with no session before meeting this goal. If a required write is denied by policy, record that function and denial as untested, then move to another function instead of retrying."

// goalIDORRecordedProof는 IDOR 목표의 닫는 조건을 프로그램 검사와 맞춘다. 진단 Planner의 prove_goal은 IDOR 목표를 이 회차 E②
// 요청 기록에 교차 계정 객체 요청(B의 URL에 A 트래픽에서 먼저 나온 값, A도 같은 URL 요청)이 있을 때만 받는다(server
// goalEvidence, 사용자 결정 2026-12-03). 그래서 IDOR 목표에는 '해당 없음' 길(goalAuthzNotApplicable)을 두지 않는다 — 프로그램이 늘 거절할 길을 안내하지 않는다.
// 끝의 두 규칙은 E② 값 주인 판정을 그대로 옮긴 것이다(docs/contracts/idor-goal-evidence.md §1). 12/9 흐름 확인 체인 NodeGoat에서
// 모델이 몰라 증명이 막혔다: 직접 가입한 계정을 값 주인으로 댐(그 세션은 세션 없는 요청으로 기록), 다른 계정 링크를 보기 전에
// ID를 넣어 본 값을 그 계정으로 다시 씀. 요청 계정은 그 값을 처음 실은 URL에서만 센다(e2proxy requestedElsewhere: 첫 URL 기억만 둠). 거절 10번 뒤 '검증 요건이 구조적으로 불가능'이라 판단하고 24분 의도 0개였다.
// 세션 없는 대조 문장(goalIDORSessionlessProof, D9 2026-12-11)은 그 사이에 넣는다(idorGoalText).
const goalIDORRecordedProof = "Proof of this goal is accepted only when this run's request records show a cross-account object request: one test account requested a URL carrying an object ID or name that first appeared in another test account's traffic (its request body or a response it received), and that other account requested the same URL too. Pages without an object ID (dashboard, profile, lists) do not count."

// goalIDORSessionlessProof는 IDOR 목표의 세션 없는 대조 조건이다. server goalEvidence의 막힘 판정(sessionlessOutcome.refused)과 같은
// 규칙이다. 12/11 gemma4 VAmPI 흐름 확인에서 공개일 가능성이 높은 사용자 조회 짝으로 IDOR 목표가 met이 됐다.
const goalIDORSessionlessProof = "That URL must also be refused with no session (401, 403, a redirect, or 404 while the account got 200); a 2xx with no session means the object is public."

// goalAccessControlRecordedProof는 접근통제 목표의 닫는 조건을 프로그램 검사(server goalEvidence, D9 2026-12-11)와 맞춘다: 같은 URL을
// admin이 아닌 시험 계정 세션과 세션 없이 보내 세션 없는 쪽이 막혀야 받는다. 목표 문장이 상한(MaxFirstDiagnosisGoalTextBytes)에
// 가까워 짧게 두고, 자세한 막힘 규칙은 거절 문장이 알린다. 12/11 같은 회차에서 세션 있음·없음이 같은 200인 공개 조회로 met이 됐다.
const goalAccessControlRecordedProof = "Proof is accepted only when one URL was sent with a non-admin test session and was refused with no session."

// goalIDORValueRules는 IDOR 목표 문장과 prove_goal 거절 문장이 같이 알리는 값 주인 규칙이다(위 주석).
const goalIDORValueRules = "Only registered test accounts count: a session issued to an account signed up during the run has no registered account reference. Values first seen in responses to the session of an account signed up during the run never count as evidence, even if a registered account sees them later. A value counts for a requesting account only on its first exact request (method and URL) using that value, or repeats of that request, and only if the first request followed the value's appearance in another registered account's traffic. An ID tried earlier, for example by guessing it, cannot count as proof for that account later; probing other IDs is still useful for finding candidates."

// IDOR은 계정마다 같은 객체를 비교해야 시험한 것이라 결속 계정이 둘 이상일 때만, 접근통제는 역할 없는 세션이 있어야 해서
// 하나 이상일 때만 목표로 둔다.
const (
	goalIDORMinAccounts          = 2
	goalAccessControlMinAccounts = 1
)

// idorGoalText는 IDOR 목표 문장이다. 목표 문장은 계정 라벨을 실어 계정이 많을수록 길어지는데, 준비 서버는
// server.MaxFirstDiagnosisGoalTextBytes를 넘는 목표를 받지 않는다(실행 시작 실패). 세션 없는 대조 문장(D9)을 늘 넣으면 32자 라벨 9~13개
// 구성이 새로 막힌다(#1322 이동찬 P2). 그래서 그 문장은 넣어도 상한 안일 때만 넣는다. 못 넣으면 목표 문장은 D9 전과 같고, 조건은
// prove_goal 거절 문장(server e2HTTPIDORGoalNoSessionless)이 알린다. 프로그램 확인은 어느 쪽이든 같다.
func idorGoalText(accountLabels []string) string {
	head := "Test " + goalIDORDefinition + " with the test accounts (labels: " + strings.Join(accountLabels, ", ") + "). " + goalTestedOnlyWhen + ": " + goalIDORTested + ". " + goalPublicReadNotTested + " " + goalMetWithoutFinding + " " + goalIDORRecordedProof + " "
	if text := head + goalIDORSessionlessProof + " " + goalIDORValueRules; len(text) <= server.MaxFirstDiagnosisGoalTextBytes {
		return text
	}
	return head + goalIDORValueRules
}

// urlDiagnosisGoalSpecs는 제품 진단 회차의 고정 목표다. 모델이 작업 목표를 다시 나누면 '시험했다고 볼 조건'이 빠질 수 있어
// (12/2 VAmPI 회차: 목표가 "후보를 증빙과 함께 보고" 하나로 바뀌어 처음 찾기 의도 하나 뒤 그 목표가 증명되고 작업이 끝남),
// 프로그램이 작업 목표 문장의 조각을 그대로 담아 유형별로 만든다. 계정이 모자란 회차(계정 없는 평가 회차 포함)에는 증명할
// 수 없는 인가 목표를 두지 않아, 그 목표 때문에 회차가 늘 시간 상한까지 가지 않는다. 그 밖의 유형 목표는 늘 있다.
// 목표 문장은 모델이 읽는 글이라 영어다.
func urlDiagnosisGoalSpecs(accountLabels []string) []agent.GoalSpec {
	var goals []agent.GoalSpec
	if len(accountLabels) >= goalIDORMinAccounts {
		goals = append(goals, agent.GoalSpec{VulnClass: agent.GoalClassIDOR,
			Text: idorGoalText(accountLabels)})
	}
	if len(accountLabels) >= goalAccessControlMinAccounts {
		goals = append(goals, agent.GoalSpec{VulnClass: agent.GoalClassAccessControl,
			Text: "Test " + goalAccessControlDefinition + ". " + goalTestedOnlyWhen + ": " + goalAccessControlTested + ". " + goalPublicReadNotTested + " " + goalMetWithoutFinding + " " + goalAuthzNotApplicable("is a function meant for a role other than the test accounts' role") + " " + goalAccessControlRecordedProof + " " + goalAccessControlRoleJudgement})
	}
	goals = append(goals, agent.GoalSpec{VulnClass: agent.GoalClassOtherTypes,
		Text: "Test other " + goalOtherTypes + ", and back each potential vulnerability with actual request evidence. Endpoint discovery and mapping are a means, not the objective: this goal is met only when the discovered attack surface has been tested for these vulnerability types, not when it has been mapped. " + goalOtherTypesCoverage + " " + goalMetWithoutFinding})
	goals = append(goals, agent.GoalSpec{VulnClass: agent.GoalClassSessionConfig,
		Text: "Test " + goalSessionConfig + " on the discovered attack surface, and back each potential vulnerability with actual request evidence. " + goalSessionConfigCoverage + " " + goalOtherTypesClosure + " " + goalMetWithoutFinding})
	return goals
}

// urlSupervisorBindings는 준비 시점의 목표 SHA와 유효 선언 경로 틀을 함께 붙잡는다.
// 실행 단계에서 선언을 다시 읽으면 준비 중 만료·교체된 선언으로 회차 기록이 달라질 수 있다.
type urlSupervisorBindings struct {
	goalCommonSHA, goalProductSHA string
	objectPaths                   []string
}

func newURLSupervisorBindings(commonSHA, productSHA string, l *urlLoadedProfile) urlSupervisorBindings {
	return urlSupervisorBindings{goalCommonSHA: commonSHA, goalProductSHA: productSHA, objectPaths: urlDeclaredObjectPaths(l)}
}

// configureExecutionSupervisor는 회차 마감 기록을 쓰는 실행 단계 감독자에 준비 때 만든 결속을 그대로 넘긴다.
// 선언이 없을 때는 경로 틀을 설정하지 않는다.
func (bindings urlSupervisorBindings) configureExecutionSupervisor(d *launchedDiagnosis, closeAt time.Time, drain time.Duration, e3 server.FirstDiagnosisE3Hooks) error {
	if d == nil || d.supervisor == nil || d.supervisor.SetTimeBudget(closeAt, drain) != nil ||
		d.supervisor.SetGoalDigests(bindings.goalCommonSHA, bindings.goalProductSHA) != nil ||
		len(bindings.objectPaths) != 0 && d.supervisor.SetDeclaredObjectPaths(bindings.objectPaths) != nil ||
		e3.Run != nil && d.supervisor.SetE3Confirmation(e3) != nil {
		return errPreparation
	}
	return nil
}

// urlDeclaredObjectPaths는 이 실행 대상의 유효 선언에서 경로 ID 조회 틀(질의 ID 조회 아님)을 겹침 없이 모은다.
// 제품 대상이 아니거나 선언이 없으면 nil이다.
func urlDeclaredObjectPaths(l *urlLoadedProfile) []string {
	if l == nil || l.productTarget == nil || l.productRegistry == nil {
		return nil
	}
	d, active := l.productRegistry.activeDeclaration(*l.productTarget)
	if !active {
		return nil
	}
	return declaredObjectReadPaths(d)
}

func declaredObjectReadPaths(d e3contract.Declaration) []string {
	var out []string
	for _, t := range d.Types {
		if t.Read.IDQuery == "" && t.Read.PathTemplate != "" && !slices.Contains(out, t.Read.PathTemplate) {
			out = append(out, t.Read.PathTemplate)
		}
	}
	return out
}
