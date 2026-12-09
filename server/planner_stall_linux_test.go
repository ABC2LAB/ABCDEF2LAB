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
	mu     sync.Mutex
	inputs []string
	goal   int64
	refuse bool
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
	if p.refuse && len(p.inputs) <= 2 {
		if hook := agent.GoalRefusalHookFrom(ctx); hook != nil {
			hook.GoalRefused(p.goal, "synthetic coverage refusal")
		}
	}
	return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock("No request can satisfy the remaining goal; zero intents this round.")}}, "end_turn", llm.Usage{InputTokens: 10, OutputTokens: 10}, nil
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
	task.Notify()
	for task.lifecycleSnapshot().Status != "done" {
		if ctx.Err() != nil {
			t.Fatalf("멈춘 회차가 끝나지 않음: 모델 호출 %d", len(provider.snapshot()))
		}
		time.Sleep(10 * time.Millisecond)
	}
	node, err := task.Store.GetNode(goal)
	if err != nil || node.State != db.GoalStateAbandoned || node.BlockedReason != unresolvedReasonPlannerNoDirection {
		t.Fatalf("목표가 멈춤 미결로 닫히지 않음: %+v %v", node, err)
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
	if len(inputs) < 3 || !strings.Contains(inputs[2], "synthetic coverage refusal") {
		t.Fatalf("예약된 거절 사유가 다음 라운드에 전달되지 않음: 호출 %d", len(inputs))
	}
	if node, err := task.Store.GetNode(goal); err != nil || node.State != db.GoalStateAbandoned || node.BlockedReason != unresolvedReasonPlannerNoDirection {
		t.Fatalf("거절 깨움 뒤에도 의도 0개인 목표가 닫히지 않음: %+v %v", node, err)
	}
}
