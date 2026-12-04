//go:build linux

package server

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/llm"
)

// goalProofProvider는 첫 요청에 prove_goal 하나를 부르고, 그 뒤에는 글만 돌려준다.
type goalProofProvider struct {
	mu       sync.Mutex
	input    json.RawMessage
	requests int
}

func (p *goalProofProvider) Complete(context.Context, llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.requests++
	if p.requests == 1 {
		return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.BlockToolUse, ID: "prove-1", Name: "prove_goal", Input: p.input}}}, "tool_use", llm.Usage{InputTokens: 10, OutputTokens: 10}, nil
	}
	return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock("Round finished.")}}, "end_turn", llm.Usage{InputTokens: 10, OutputTokens: 10}, nil
}
func (p *goalProofProvider) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.requests
}
func (*goalProofProvider) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		yield(llm.StreamEvent{}, errors.New("non-streaming fixture required"))
	}
}

// 12/3 최종 체인 모양: Planner가 하나뿐인 목표를 약한 사실로 증명했는데 엔진이 아는 열린 의도가 남아 있다. 작업은 complete로
// 끝나지 않고 그 의도를 취소하지도 않는다. 의도가 끝나면 목표 없음 분기가 done으로 마감한다(사용자 결정 2026-12-03).
func TestPlannerGoalMetWaitsForActiveIntentsOwnedPostgres(t *testing.T) {
	manager, task, intent := firstDiagnosisActualTask(t)
	goal, err := task.Store.AddGoal(map[string]any{"text": "Test the owned target."}, "human")
	if err != nil {
		t.Fatal(err)
	}
	fact, err := task.Store.AddNode(db.KindFact, map[string]any{"summary": "Debug endpoint lists users without authentication"}, 5, "confirmed", "worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	input, _ := json.Marshal(map[string]any{"goal_id": goal, "evidence_id": fact, "reason": "candidate reported"})
	provider := &goalProofProvider{input: input}
	planner := agent.NewPlanner(provider, "owned-fixture", firstDiagnosisPrivateTemp(t), nil, 8192, 4)
	planner.SetNonStreaming(func() bool { return true })
	engine := NewEngine(manager)
	engine.debounce = time.Millisecond
	engine.SetAuthoritativeAgentResolver(func(*Task) (*agent.Planner, *agent.Worker) { return planner, &agent.Worker{} })
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	execCtx := engine.execContextFor(ctx, task.ID)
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
	waitFor := func(what string, ok func() bool) {
		t.Helper()
		for !ok() {
			if ctx.Err() != nil {
				t.Fatalf("시간 안에 안 됨: %s", what)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	task.Notify()
	waitFor("prove_goal 라운드", func() bool { return provider.count() >= 2 })
	waitFor("목표 met", func() bool { n, err := task.Store.GetNode(goal); return err == nil && n.State == "met" })
	time.Sleep(100 * time.Millisecond)
	if status := task.lifecycleSnapshot().Status; status == "done" {
		t.Fatal("열린 의도가 남았는데 작업이 done으로 끝남")
	}
	if n, err := task.Store.GetNode(intent.ID); err != nil || n.State != "open" {
		t.Fatalf("열린 의도가 바뀜: %+v %v", n, err)
	}
	if execCtx.Err() != nil {
		t.Fatalf("목표 달성 판정이 실행 문맥을 취소함: %v", context.Cause(execCtx))
	}
	// 의도가 끝나면 Planner를 다시 부르지 않고 목표 없음 분기가 마감한다.
	if err := task.Store.SetNodeState(intent.ID, "done"); err != nil {
		t.Fatal(err)
	}
	calls := provider.count()
	task.Notify()
	waitFor("의도가 끝난 뒤 done", func() bool { return task.lifecycleSnapshot().Status == "done" })
	if provider.count() != calls {
		t.Fatalf("목표가 다 met인데 Planner를 다시 부름: %d → %d", calls, provider.count())
	}
}
