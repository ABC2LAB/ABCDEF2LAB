//go:build linux

package server

import (
	"context"
	"errors"
	"iter"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/diagnosisflow"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
	"github.com/Autumn-27/norma/llm"
)

// stallProvider는 라운드마다 의도 없이 끝내는 진단 Planner 모델이다(12/9 NodeGoat 마지막 라운드들처럼 '막힘'만 말함).
type stallProvider struct {
	mu      sync.Mutex
	inputs  []string
	goal    int64
	refuse  bool
	onRound func(int)
}

func (p *stallProvider) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var text []string
	for _, m := range req.Messages {
		if m.Role == llm.RoleUser {
			text = append(text, m.Text())
		}
	}
	p.inputs = append(p.inputs, strings.Join(text, "\n"))
	if p.onRound != nil {
		p.onRound(len(p.inputs))
	}
	if p.refuse && len(p.inputs) <= 2 {
		if hook := agent.GoalRefusalHookFrom(ctx); hook != nil {
			hook.GoalRefused(p.goal, "synthetic coverage refusal")
		}
	}
	return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock("No request can satisfy the remaining goal; zero intents this round.")}}, "end_turn", llm.Usage{InputTokens: 10, OutputTokens: 10}, nil
}

func (p *stallProvider) setOnRound(action func(int)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.onRound = action
}

func (p *stallProvider) snapshot() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.inputs...)
}

func (*stallProvider) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		yield(llm.StreamEvent{}, errors.New("non-streaming fixture required"))
	}
}

// startStallLoop은 실제 진단 Planner 루프(E② 계획 준비 포함)를 가짜 모델로 띄운다. intentOpen이면 작업의 의도를 열어 둔다.
func startStallLoop(t *testing.T, intentOpen, refuse bool) (*Task, int64, *stallProvider, *fakeWakeClock, context.Context) {
	t.Helper()
	manager, task, intent := firstDiagnosisActualTask(t)
	if !intentOpen {
		if err := task.Store.SetNodeState(intent.ID, "done"); err != nil {
			t.Fatal(err)
		}
	}
	goal, err := task.Store.AddGoal(map[string]any{"text": "Test IDOR with the test accounts.", "vulnclass": agent.GoalClassIDOR}, "human")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	const origin = "https://owned.test"
	flow, err := diagnosisflow.New(ctx, diagnosisflow.Binding{JobID: "owned-planner-stall", TaskID: task.ID, RunRef: firstDiagnosisExpectedE2().RunRef, SourceDigest: strings.Repeat("a", 64), Owner: "ARTEX", Mode: diagnosisflow.Auto, TargetURL: origin + "/allowed/", PathPrefixes: []string{"/allowed"}, ReadonlyPrefixes: []string{"/allowed"}, Methods: []string{"GET"}, Limits: diagnosisflow.Limits{Format: diagnosisflow.Version, MaxPages: 1, MaxEndpoints: 32, MaxResponseBytes: 4096}, Current: func() error { return nil }}, workflowLoopStore{})
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if _, err = flow.Crawl(ctx, func(context.Context, string) (e2runner.Result, error) {
		return e2runner.Result{ToolOutput: "HTTP/1.1 200 OK\r\nContent-Type: text/html\r\n\r\n<a href='/allowed/public'>owned</a>", Trusted: e2runner.TrustedResult{Version: e2proxy.Version, Final: true, ProcessDrained: true, ProxyDrained: true, Call: e2proxy.CallResult{Final: true, AuditComplete: true, Counts: e2proxy.Counts{ForwardAttempted: 1}}}}, nil
	}); err != nil {
		cancel()
		t.Fatal(err)
	}
	runtime, _ := e2HTTPRuntimeFixture(t, func(o *E2HTTPRuntimeOptions) {
		o.Workflow = flow
		o.Expected = firstDiagnosisExpectedE2()
		o.MaxPlannerRounds = 10
	})
	if err = runtime.AdmitTask(ctx, task); err != nil {
		cancel()
		t.Fatal(err)
	}
	helper := filepath.Join(firstDiagnosisPrivateTemp(t), "never-run-helper")
	if err = os.WriteFile(helper, []byte("#!/bin/sh\nexit 7\n"), 0700); err != nil {
		cancel()
		t.Fatal(err)
	}
	runner := firstDiagnosisAcquiredRunner(t, ctx, E2HTTPRequest{TaskID: task.ID, TaskIDNumber: mustFirstDiagnosisTaskNumber(task.ID), ExplorationID: task.ExpID, IntentID: intent.ID}, helper, origin, firstDiagnosisExpectedE2().RunRef)
	runtime.task.lease = &E2HTTPRunOptions{Execution: runner.Execution(), Runner: newLocalE2HTTPRun(runner), Release: func(context.Context) error { return nil }}
	runtime.task.validLease = true
	provider := &stallProvider{goal: goal, refuse: refuse}
	planner := agent.NewPlanner(provider, "owned-fixture", firstDiagnosisPrivateTemp(t), nil, 8192, 1)
	planner.SetNonStreaming(func() bool { return true })
	engine := NewEngine(manager)
	engine.e2HTTP = runtime
	engine.debounce = time.Millisecond
	clock := newFakeWakeClock()
	engine.refusalWakeClock = clock
	engine.SetAuthoritativeAgentResolver(func(*Task) (*agent.Planner, *agent.Worker) { return planner, &agent.Worker{} })
	done := make(chan struct{})
	go func() { defer close(done); engine.plannerLoop(ctx, task) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("planner loop did not stop")
		}
	})
	return task, goal, provider, clock, ctx
}

// 실제 진단 Planner 루프에서: 열린·도는 의도 없이 의도 0개로 끝난 라운드 뒤 정기 깨움(600초)을 기다리지 않고 바로 '멈춤'
// 머리말 라운드를 돌리고, 그것도 0개면 열린 목표를 planner_no_direction 미결로 닫아 작업이 끝난다. 모델 호출은 두 번뿐이다.
func TestPlannerLoopClosesStalledGoalsOwnedPostgres(t *testing.T) {
	task, goal, provider, _, ctx := startStallLoop(t, false, false)
	otherGoal, err := task.Store.AddGoal(map[string]any{"text": "Test other vulnerability types."}, "human")
	if err != nil {
		t.Fatal(err)
	}
	task.Notify()
	for task.lifecycleSnapshot().Status != "done" {
		if ctx.Err() != nil {
			t.Fatalf("멈춘 회차가 끝나지 않음: 모델 호출 %d", len(provider.snapshot()))
		}
		time.Sleep(10 * time.Millisecond)
	}
	for _, id := range []int64{goal, otherGoal} {
		node, err := task.Store.GetNode(id)
		if err != nil || node.State != db.GoalStateAbandoned || node.BlockedReason != unresolvedReasonPlannerNoDirection {
			t.Fatalf("목표 %d가 멈춤 미결로 닫히지 않음: %+v %v", id, node, err)
		}
	}
	time.Sleep(300 * time.Millisecond)
	inputs := provider.snapshot()
	if len(inputs) != plannerStallRoundLimit {
		t.Fatalf("모델 호출 %d, 기대 %d", len(inputs), plannerStallRoundLimit)
	}
	for i, in := range inputs {
		// agent e2HTTPPlannerStalledLead의 고정 조각(진단 판 괄호 포함).
		if !strings.Contains(in, "there are **no open or running intents**") || !strings.Contains(in, "zero intents is allowed only for the approval, policy, or budget block") {
			t.Fatalf("라운드 %d가 '멈춤' 머리말로 돌지 않음", i+1)
		}
	}
}

// 열린 의도가 있으면 멈춤이 아니다: 의도 0개 라운드 뒤에도 바로 다시 보지 않고 목표를 닫지 않는다.
func TestPlannerLoopWaitsForOpenIntentOwnedPostgres(t *testing.T) {
	task, goal, provider, _, _ := startStallLoop(t, true, false)
	task.Notify()
	deadline := time.Now().Add(5 * time.Second)
	for len(provider.snapshot()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("첫 라운드가 돌지 않음")
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(500 * time.Millisecond)
	if n := len(provider.snapshot()); n != 1 {
		t.Fatalf("열린 의도가 있는데 라운드가 더 돎: %d", n)
	}
	if node, err := task.Store.GetNode(goal); err != nil || node.State != "open" {
		t.Fatalf("열린 의도가 있는데 목표가 닫힘: %+v %v", node, err)
	}
}

// Worker가 아직 실행 중이면 여러 깨움에도 의도 0개 멈춤으로 세지 않고 목표를 열어 둔다.
func TestPlannerLoopWaitsForRunningIntentOwnedPostgres(t *testing.T) {
	task, goal, provider, _, ctx := startStallLoop(t, true, false)
	intents, err := task.Store.ListByKind(db.KindIntent, 10)
	if err != nil || len(intents) != 1 {
		t.Fatalf("intent fixture: %d %v", len(intents), err)
	}
	if err := task.Store.SetNodeState(intents[0].ID, "running"); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 3; i++ {
		task.Notify()
		for len(provider.snapshot()) < i {
			if ctx.Err() != nil {
				t.Fatal("running-intent round did not start")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	time.Sleep(250 * time.Millisecond)
	if calls := len(provider.snapshot()); calls != 3 {
		t.Fatalf("running intent triggered extra Planner rounds: %d", calls)
	}
	if node, err := task.Store.GetNode(goal); err != nil || node.State != "open" {
		t.Fatalf("running intent closed goal: %+v %v", node, err)
	}
}

// 같은 라운드에서 새 의도가 나왔다가 NotifyDone 없이 끝나도 그 라운드를 의도 0개로 세지 않는다.
// 결과 불명 막힘은 touch만 하고 깨우지 않는 경로라, 여기서 바로 재계획·미결 닫기가 나면 결함이다.
func TestPlannerLoopProducedClosedIntentWithoutNotifyOwnedPostgres(t *testing.T) {
	task, goal, provider, _, ctx := startStallLoop(t, false, false)
	provider.setOnRound(func(round int) {
		if round != 1 {
			return
		}
		id, err := task.Store.AddIntent(map[string]any{"summary": "finished during Planner round"}, 1, nil, "synthetic")
		if err != nil {
			t.Errorf("add same-round intent: %v", err)
			return
		}
		if err := task.Store.SetNodeState(id, "blocked"); err != nil {
			t.Errorf("finish same-round intent: %v", err)
		}
	})
	task.Notify()
	for len(provider.snapshot()) == 0 {
		if ctx.Err() != nil {
			t.Fatal("same-round intent test did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(350 * time.Millisecond)
	if calls := len(provider.snapshot()); calls != 1 {
		t.Fatalf("produced-and-closed intent triggered empty-round retry: %d", calls)
	}
	if node, err := task.Store.GetNode(goal); err != nil || node.State != "open" {
		t.Fatalf("produced-and-closed intent closed goal: %+v %v", node, err)
	}
}

// 같은 라운드에서 새 의도가 끝나며 NotifyDone을 보낸 경우에도 그 라운드는 멈춤 셈에 넣지 않는다.
// 알림으로 들어온 변화 라운드와 다음 두 빈 라운드가 끝난 뒤에야 열린 목표가 미결로 닫힌다.
func TestPlannerLoopProducedClosedIntentWithNotifyOwnedPostgres(t *testing.T) {
	task, goal, provider, _, ctx := startStallLoop(t, false, false)
	provider.setOnRound(func(round int) {
		if round != 1 {
			return
		}
		id, err := task.Store.AddIntent(map[string]any{"summary": "finished with notify during Planner round"}, 1, nil, "synthetic")
		if err != nil {
			t.Errorf("add same-round intent: %v", err)
			return
		}
		if err := task.Store.SetNodeState(id, "done"); err != nil {
			t.Errorf("finish same-round intent: %v", err)
			return
		}
		task.NotifyDone(id)
	})
	task.Notify()
	for task.lifecycleSnapshot().Status != "done" {
		if ctx.Err() != nil {
			t.Fatalf("produced-and-closed intent loop did not finish: %d calls", len(provider.snapshot()))
		}
		time.Sleep(10 * time.Millisecond)
	}
	if calls := len(provider.snapshot()); calls != plannerStallRoundLimit+2 {
		t.Fatalf("produced round was counted as an empty round: %d calls", calls)
	}
	if node, err := task.Store.GetNode(goal); err != nil || node.State != db.GoalStateAbandoned || node.BlockedReason != unresolvedReasonPlannerNoDirection {
		t.Fatalf("goal conclusion after produced round: %+v %v", node, err)
	}
}

// 첫 빈 라운드를 센 뒤, 다음 라운드 도중 이전 의도의 완료 알림이 쌓이면 그 알림을 먼저 처리한다.
// 알림을 무시하면 두 번째 빈 라운드로 잘못 세어 목표가 2번 호출 뒤 닫힌다.
func TestPlannerLoopQueuedCompletionPreventsEarlyCloseOwnedPostgres(t *testing.T) {
	task, goal, provider, _, ctx := startStallLoop(t, false, false)
	intents, err := task.Store.ListByKind(db.KindIntent, 10)
	if err != nil || len(intents) != 1 {
		t.Fatalf("prior intent fixture: %d %v", len(intents), err)
	}
	provider.setOnRound(func(round int) {
		if round == 2 {
			task.NotifyDone(intents[0].ID)
		}
	})
	task.Notify()
	for task.lifecycleSnapshot().Status != "done" {
		if ctx.Err() != nil {
			t.Fatalf("queued completion was not handled: %d calls", len(provider.snapshot()))
		}
		time.Sleep(10 * time.Millisecond)
	}
	if calls := len(provider.snapshot()); calls != plannerStallRoundLimit+3 {
		t.Fatalf("queued completion was counted as an empty round: %d calls", calls)
	}
	if node, err := task.Store.GetNode(goal); err != nil || node.State != db.GoalStateAbandoned || node.BlockedReason != unresolvedReasonPlannerNoDirection {
		t.Fatalf("goal conclusion after queued completion: %+v %v", node, err)
	}
}

// E②가 없는 원본 Planner는 의도 0개 라운드 뒤에도 정기 깨움까지 기다린다.
func TestPlannerLoopOriginalWaitsAfterZeroIntentOwnedPostgres(t *testing.T) {
	manager, task, intent := firstDiagnosisActualTask(t)
	if err := task.Store.SetNodeState(intent.ID, "done"); err != nil {
		t.Fatal(err)
	}
	goal, err := task.Store.AddGoal(map[string]any{"text": "Original Planner should wait", "vulnclass": agent.GoalClassIDOR}, "human")
	if err != nil {
		t.Fatal(err)
	}
	provider := &stallProvider{}
	planner := agent.NewPlanner(provider, "owned-fixture", firstDiagnosisPrivateTemp(t), nil, 8192, 1)
	planner.SetNonStreaming(func() bool { return true })
	engine := NewEngine(manager)
	engine.debounce = time.Millisecond
	engine.SetAuthoritativeAgentResolver(func(*Task) (*agent.Planner, *agent.Worker) { return planner, &agent.Worker{} })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	done := make(chan struct{})
	go func() { defer close(done); engine.plannerLoop(ctx, task) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("original Planner loop did not stop")
		}
	})
	task.Notify()
	for len(provider.snapshot()) == 0 {
		if ctx.Err() != nil {
			t.Fatal("original Planner round did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond)
	if calls := len(provider.snapshot()); calls != 1 {
		t.Fatalf("original Planner retried without its regular wake: %d calls", calls)
	}
	if node, err := task.Store.GetNode(goal); err != nil || node.State != "open" {
		t.Fatalf("original Planner closed goal: %+v %v", node, err)
	}
}

// 같은 목표의 두 번째 거절 깨움은 30초 뒤로 예약된다. 그동안 의도가 0개여도 멈춤 닫기가 예약된 구체 변화를 앞지르지 않는다.
func TestPlannerLoopWaitsForScheduledRefusalOwnedPostgres(t *testing.T) {
	task, goal, provider, clock, ctx := startStallLoop(t, false, true)
	task.Notify()
	for len(provider.snapshot()) < 2 || clock.live() != 1 {
		if ctx.Err() != nil {
			t.Fatal("두 번째 거절 깨움이 예약되지 않음")
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	if calls := len(provider.snapshot()); calls != 2 {
		t.Fatalf("예약된 거절 깨움 전에 Planner가 %d번 호출됨", calls)
	}
	if node, err := task.Store.GetNode(goal); err != nil || node.State != "open" {
		t.Fatalf("예약된 거절 깨움 전에 목표가 닫힘: %+v %v", node, err)
	}
	clock.Advance(plannerRefusalWakeSpacing)
	for task.lifecycleSnapshot().Status != "done" {
		if ctx.Err() != nil {
			t.Fatalf("예약된 거절 깨움 뒤 마감하지 못함: 모델 호출 %d", len(provider.snapshot()))
		}
		time.Sleep(10 * time.Millisecond)
	}
	inputs := provider.snapshot()
	// 첫 두 라운드의 거절, 예약 깨움 라운드, 뒤이은 멈춤 라운드 둘: 총 5번만 돈다.
	if len(inputs) != 5 || !strings.Contains(inputs[2], "synthetic coverage refusal") {
		t.Fatalf("예약된 거절 뒤 모델 호출이 예상과 다름: %d", len(inputs))
	}
	if node, err := task.Store.GetNode(goal); err != nil || node.State != db.GoalStateAbandoned || node.BlockedReason != unresolvedReasonPlannerNoDirection {
		t.Fatalf("거절 깨움 뒤에도 의도 0개인 목표가 닫히지 않음: %+v %v", node, err)
	}
}
