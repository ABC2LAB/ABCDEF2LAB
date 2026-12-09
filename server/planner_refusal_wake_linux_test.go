//go:build linux

package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/llm"
)

// refusalWakeProvider는 Planner 라운드 문맥의 거절 알림 받는 곳으로 prove_goal 거절을 흉내 낸다(실제 시험 범위 거절과 닫힘
// 순서는 agent 시험 TestProveGoalReportsCoverageRefusals가 고정한다). 첫 두 라운드는 거절만, 셋째 라운드는 거절 뒤 prove_goal로
// 목표를 닫는다.
type refusalWakeProvider struct {
	mu     sync.Mutex
	goal   int64
	prove  json.RawMessage
	calls  int
	inputs []string
	noHook bool
}

func (p *refusalWakeProvider) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	var text []string
	for _, m := range req.Messages {
		text = append(text, m.Text())
	}
	p.inputs = append(p.inputs, strings.Join(text, "\n"))
	usage := llm.Usage{InputTokens: 10, OutputTokens: 10}
	end := llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock("Round finished.")}}
	if p.calls > 3 {
		return end, "end_turn", usage, nil
	}
	hook := agent.GoalRefusalHookFrom(ctx)
	if hook == nil {
		p.noHook = true
		return end, "end_turn", usage, nil
	}
	hook.GoalRefused(p.goal, fmt.Sprintf("prove_goal refused for the other-vulnerability-types goal: synthetic refusal %d.", p.calls))
	if p.calls < 3 {
		return end, "end_turn", usage, nil
	}
	return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.BlockToolUse, ID: "prove-3", Name: "prove_goal", Input: p.prove}}}, "tool_use", usage, nil
}

func (p *refusalWakeProvider) snapshot() (int, []string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls, append([]string(nil), p.inputs...), p.noHook
}

func (*refusalWakeProvider) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		yield(llm.StreamEvent{}, errors.New("non-streaming fixture required"))
	}
}

// 실제 Planner 루프에서: 거절 하나가 바로 다음 라운드를 부르고, 같은 목표의 두 번째 거절은 가짜 시계 30초에 한 라운드를
// 부른다. 깨운 라운드의 입력은 '구체 변화' 머리말과 앞 라운드의 거절 문장을 싣는다. 목표가 닫히면 남은 지연 깨움을 거두고
// 작업이 끝나며, 시계를 정기 깨움(600초) 넘게 돌려도 라운드가 더 돌지 않는다. 정기 깨움 타이머는 실제 시계라 이 시험 안에
// 울리지 않는다(라운드는 전부 거절 깨움으로만 돎).
func TestPlannerLoopRefusalWakeOwnedPostgres(t *testing.T) {
	manager, task, intent := firstDiagnosisActualTask(t)
	if err := task.Store.SetNodeState(intent.ID, "done"); err != nil {
		t.Fatal(err)
	}
	goal, err := task.Store.AddGoal(map[string]any{"text": "Test other web vulnerability types."}, "human")
	if err != nil {
		t.Fatal(err)
	}
	fact, err := task.Store.AddNode(db.KindFact, map[string]any{"summary": "coverage recorded"}, 5, "confirmed", "worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	prove, _ := json.Marshal(map[string]any{"goal_id": goal, "evidence_id": fact, "reason": "covered"})
	provider := &refusalWakeProvider{goal: goal, prove: prove}
	planner := agent.NewPlanner(provider, "owned-fixture", firstDiagnosisPrivateTemp(t), nil, 8192, 4)
	planner.SetNonStreaming(func() bool { return true })
	clock := newFakeWakeClock()
	engine := NewEngine(manager)
	engine.debounce = time.Millisecond
	engine.refusalWakeClock = clock
	engine.SetAuthoritativeAgentResolver(func(*Task) (*agent.Planner, *agent.Worker) { return planner, &agent.Worker{} })
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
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
	calls := func() int { n, _, _ := provider.snapshot(); return n }
	waitFor := func(what string, ok func() bool) {
		t.Helper()
		for !ok() {
			if ctx.Err() != nil {
				t.Fatalf("시간 안에 안 됨: %s", what)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	settled := func(what string, want int) {
		t.Helper()
		time.Sleep(300 * time.Millisecond)
		if got := calls(); got != want {
			t.Fatalf("%s: 모델 호출 %d, 기대 %d", what, got, want)
		}
	}
	task.Notify() // 첫 라운드는 다른 깨움
	waitFor("거절 뒤 바로 다음 라운드", func() bool { return calls() >= 2 })
	waitFor("두 번째 거절의 지연 깨움", func() bool { return clock.live() == 1 })
	settled("30초 전", 2)
	clock.Advance(plannerRefusalWakeSpacing - time.Second)
	settled("29초", 2)
	clock.Advance(time.Second)
	waitFor("30초 깨움 라운드의 prove_goal", func() bool { return calls() >= 4 })
	waitFor("작업 끝", func() bool { return task.lifecycleSnapshot().Status == "done" })
	if n, err := task.Store.GetNode(goal); err != nil || n.State != "met" {
		t.Fatalf("목표 %+v %v", n, err)
	}
	if clock.live() != 0 {
		t.Fatal("목표가 닫혔는데 지연 깨움이 남음")
	}
	clock.Advance(time.Duration(2*db.MinPlanHeartbeatSeconds) * time.Second)
	settled("닫힌 뒤", 4)
	_, inputs, noHook := provider.snapshot()
	if noHook {
		t.Fatal("Planner 라운드 문맥에 거절 알림 받는 곳이 없음")
	}
	for i, want := range map[int]string{1: "synthetic refusal 1.", 2: "synthetic refusal 2."} {
		in := inputs[i]
		if !strings.Contains(in, fmt.Sprintf("- Goal #%d is still open: prove_goal refused for the other-vulnerability-types goal: %s", goal, want)) ||
			!strings.Contains(in, "There are concrete changes") || strings.Contains(in, "scheduled check (heartbeat)") {
			t.Fatalf("라운드 %d 입력에 거절 트리거가 없음:\n%s", i+1, in)
		}
	}
	if strings.Contains(inputs[0], "is still open: prove_goal refused") {
		t.Fatal("첫 라운드 입력에 거절 트리거")
	}
}
