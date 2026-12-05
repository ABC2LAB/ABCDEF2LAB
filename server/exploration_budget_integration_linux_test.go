//go:build linux

package server

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/diagnosis"
	"github.com/Autumn-27/artex/diagnosisflow"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/exploration"
	"github.com/Autumn-27/artex/internal/diagnosticlog"
)

// 실제 LOGIN 역할·production constructor·Supervisor.Run과 종료/영속화를 통과한다. 모델은 명시적 fixture다.
func firstDiagnosisSupervisorExplorationBudget(t *testing.T, manager *Manager, installer *db.DB, task *Task) {
	t.Helper()
	firstDiagnosisSupervisorConstructorClose(t, manager, installer, task, func(runtime *FirstDiagnosisHTTPRuntime) {
		host := runtime.server
		supervisor := runtime.host.supervisor.(*FirstDiagnosisSupervisor)
		e2 := runtime.host.runtime
		if diagnosisflow.Migrate(t.Context(), installer.DB) != nil {
			t.Fatal("owned workflow migrate failed")
		}
		fixtureServer, fixtureTask, options, boundary, browser, mcp, provider := pipelineFixtureWithStore(t, diagnosisflow.Postgres{DB: installer.DB}, task.ID, e2.options.Expected.RunRef)
		profile, err := installer.ActiveProfile()
		if err != nil || profile == nil {
			t.Fatal("owned model profile missing")
		}
		profile.ContextWindowK = 64
		profile.MaxTokens = 128
		if _, err = installer.SaveProfile(profile); err != nil {
			t.Fatal("owned model budget config failed")
		}
		budget, err := NewFirstDiagnosisModelBudget(diagnosisprep.Budget{ModelRequests: 2, InputTokens: 2 * 65536, OutputTokens: 256}, 65536, 128, func(diagnosisprep.ModelUsage) error { return nil })
		if err != nil || budget.ConfigureAdmission(options.Workflow.Wait) != nil {
			t.Fatal("owned shared model budget failed")
		}
		host.firstModelBudget = budget
		host.invalidateProfileAgents()
		firstDiagnosisInjectProfileProvider(t, host, profile.ID, provider)
		e2.options.Workflow = options.Workflow
		// host factory가 받은 Worker는 production task resolver의 실제 기존 pointer다.
		factory := options.OpenHost
		fixtureWorker, workerErr := fixtureServer.ExplorationWorkerFor(fixtureTask)
		if workerErr != nil {
			t.Fatal("owned fixture worker unavailable")
		}
		options.OpenHost = func(ctx context.Context, binding exploration.Binding, w *agent.Worker) (ExplorationPipelineHost, error) {
			if w == nil || !w.ExplorationReady() {
				t.Error("approved production worker unavailable")
			}
			// fixture factory의 pointer 동일성 검사는 자체 fixture pointer에 대해 수행하고, 제품 pipeline이 실제 pointer로 결속한다.
			result, err := factory(ctx, binding, fixtureWorker)
			return result, err
		}
		var acquired atomic.Int32
		acquire := e2.options.Acquire
		e2.options.Acquire = func(ctx context.Context, request E2HTTPRequest) (E2HTTPRunOptions, error) {
			acquired.Add(1)
			return acquire(ctx, request)
		}
		e2.options.Exploration = func(ctx context.Context, actual *Task) (ExplorationCharge, error) {
			result, err := host.RunExplorationPipeline(ctx, actual, options)
			return result.Charge, err
		}
		if err = supervisor.Run(t.Context(), task.ID, 0, ""); err != nil {
			snap, _ := options.Workflow.Snapshot()
			usage := budget.Snapshot()
			e2.task.mu.Lock()
			proof := e2.task.explorationBudget
			stageErr := e2.task.explorationErr
			done := e2.task.explorationDone
			e2.task.mu.Unlock()
			counts, countErr := firstDiagnosisIntentOutcomes(t.Context(), manager.pg.DB, task.ExpID)
			out, closing := firstDiagnosisClosingOutcomes(counts, firstDiagnosisBudgetLimited(task, budget), task)
			_, allowed := e2.explorationBudgetOutcome(task, budget, out)
			t.Fatalf("supervisor failed: outcome_error=%v stage_budget=%v stage_done=%v proof=%v valid=%v allowed=%v count_error=%v closing=%v incomplete=%d running=%d unknown=%d task_status=%s provider=%d requests=%d known=%v limited=%v status=%s reason=%s phase=%s observed=%d", errors.Is(err, ErrFirstDiagnosisOutcome), errors.Is(stageErr, ErrE2HTTPBudgetLimited), done, proof != nil, proof != nil && proof.validFlow(), allowed, countErr != nil, closing, out.Incomplete, counts.running, out.Unknown, task.lifecycleSnapshot().Status, provider.calls.Load(), usage.Requests, usage.UsageKnown, budget.LimitReached(), snap.ExplorationStatus, snap.ExplorationReason, snap.Stage, snap.Counts.ExplorationRequests)
		}
		result := supervisor.RunResult()
		if result == nil || result.Outcome != diagnosis.OutcomePartial || result.ClosingReason != diagnosis.ClosingBudgetLimited || result.IntentOutcomes.Incomplete != 1 || result.IntentOutcomes.Done != 0 {
			t.Fatal("actual supervisor did not preserve partial budget disposition")
		}
		snapshot, _ := options.Workflow.Snapshot()
		usage := budget.Snapshot()
		if snapshot.Counts.ExplorationRequests != 3 || snapshot.Counts.Sent != 0 || snapshot.Counts.Attempted != 0 || snapshot.DeepRuns != 0 || snapshot.DeepClosed != 0 || snapshot.ExplorationReason != "cap_exhausted" || provider.calls.Load() != 2 || !usage.UsageKnown || usage.Requests != 2 || !budget.LimitReached() {
			t.Fatal("exploration evidence or actual shared budget was fabricated")
		}
		if len(options.Workflow.DiscoveryInventory()) < 4 || boundary.lease.closed() != 1 || browser.closes.Load() != 1 || mcp.deleted.Load() != 1 || acquired.Load() != 0 {
			t.Fatal("observed/inferred preservation or cleanup was incomplete")
		}
		if execution, ok := e2.Execution(task.ID); ok || execution != nil || len(e2.Results(task.ID)) != 0 || e2.task.control.Snapshot().Calls != 0 {
			t.Fatal("budget closure invented diagnostic authority/receipt")
		}

		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err = runtime.Close(closeCtx); err != nil || !runtime.ResourcesClosed() {
			t.Fatal("actual supervisor drain/authority release failed")
		}
		// task·run 결속은 마감 저장이 한다(BindTask·BindRun).
		logger, err := diagnosticlog.Create(t.TempDir(), "run", 0, "")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = logger.Close() }()
		stored, err := supervisor.PersistRunOutcomeStored(diagnosticlog.With(closeCtx, logger), nil)
		if err != nil || !stored {
			t.Fatal("actual partial budget outcome did not persist")
		}
		// budget_limited로 마감한 실행의 run_summary는 먼저 닿은 상한을 사유로 싣는다(12/2 NodeGoat: 모델 비용·E② 요청 예산·
		// 시간 상한이 같은 budget_limited로만 보였다). 이 회차는 승인 모델 요청 수(2)를 다 쓴 뒤 세 번째 예약이 거절됐다.
		summaryReasons := []string{}
		raw, err := os.ReadFile(logger.Path())
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			var event diagnosticlog.Event
			if json.Unmarshal([]byte(line), &event) == nil && event.Component == "supervisor" && event.Event == "run_summary" {
				summaryReasons = append(summaryReasons, event.Status+"/"+event.ReasonCode)
				// 회차 요약은 목표를 읽어 결론 칸을 늘 싣는다(계약 model-login-attempts §5-1). 이 회차는 미결로 닫은 목표가 없다.
				if g := event.Goals; g == nil || g.Unresolved != 0 || g.Met+g.Open != g.Total {
					t.Fatalf("run_summary goals %+v", g)
				}
			}
		}
		if strings.Join(summaryReasons, ",") != "succeeded/request_limit" {
			t.Fatalf("budget_limited run_summary reason %v", summaryReasons)
		}
		runState := host.requestApprovals.runState(mustFirstDiagnosisTaskNumber(task.ID))
		if runState.Phase != "closed" || !runState.DrainComplete || runState.ClosureFailed || runState.Outcome != "completed" {
			t.Fatal("unstarted diagnostic audit/drain phase was not closed truthfully")
		}
		// 같은 nil Execution이라도 private proof가 없거나 ledger가 불명이면 기존 거부를 유지한다.
		e2.task.mu.Lock()
		proof := e2.task.explorationBudget
		e2.task.explorationBudget = nil
		e2.task.mu.Unlock()
		if ready, _, err := supervisor.generalCompletion(closeCtx, host, task); ready || err == nil {
			t.Fatal("nil execution/generic budget flag accepted without proof")
		}
		e2.task.mu.Lock()
		e2.task.explorationBudget = proof
		e2.task.mu.Unlock()
		budget.mu.Lock()
		budget.blocked = true
		budget.mu.Unlock()
		if ready, _, err := supervisor.generalCompletion(closeCtx, host, task); ready || err == nil {
			t.Fatal("unknown budget ledger accepted")
		}
		budget.mu.Lock()
		budget.blocked = false
		budget.mu.Unlock()
		if _, ok := e2.explorationBudgetOutcome(task, budget, diagnosis.IntentOutcomes{Done: 1, Incomplete: 1}); ok {
			t.Fatal("unexecuted diagnostic done accepted")
		}
		// 목표 달성으로 중단된 진단 작업도 진단이 돈 실행이라 탐색 예산 마감(no_intents·partial)으로 받지 않는다.
		if _, ok := e2.explorationBudgetOutcome(task, budget, diagnosis.IntentOutcomes{GoalMet: 1}); ok {
			t.Fatal("goal-met diagnostic work accepted as exploration budget close")
		}
		// 같은 상태에서 진단 작업이 없으면 탐색 예산 마감이다(위 거부가 이 조건 때문만은 아닌지).
		if _, ok := e2.explorationBudgetOutcome(task, budget, diagnosis.IntentOutcomes{Incomplete: 1}); !ok {
			t.Fatal("exploration budget close rejected")
		}
	})
}
