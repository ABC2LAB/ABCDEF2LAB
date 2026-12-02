//go:build linux

package server

import (
	"context"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
)

func modelBudgetGuardTask(t *testing.T) (*Manager, *Task) {
	t.Helper()
	manager, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Skipf("postgres unavailable (%v) - skipping", err)
	}
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Errorf("close manager: %v", err)
		}
	})
	task, err := manager.CreateTask("model budget guard", "owned synthetic work", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := manager.DeleteTask(task.ID, DeleteTaskOptions{}); err != nil {
			t.Errorf("delete task: %v", err)
		}
	})
	return manager, task
}

// 모델 예산 상한 뒤 깨운 Planner는 새 계획 라운드나 모델 호출을 시작하지 않는다.
func TestFirstDiagnosisModelBudgetStopsPlannerRound(t *testing.T) {
	manager, task := modelBudgetGuardTask(t)
	if _, err := task.Store.AddGoal(map[string]any{"text": "Inspect synthetic work."}, "human"); err != nil {
		t.Fatal(err)
	}
	provider := &workflowLoopProvider{requests: make(chan []byte, 1)}
	planner := agent.NewPlanner(provider, "budget-guard", t.TempDir(), nil, 8192, 1)
	planner.SetNonStreaming(func() bool { return true })
	engine := NewEngine(manager)
	engine.firstModelBudget = &FirstDiagnosisModelBudget{limitReached: true}
	engine.debounce = time.Millisecond
	lookedUp := make(chan struct{}, 1)
	engine.SetAuthoritativeAgentResolver(func(*Task) (*agent.Planner, *agent.Worker) {
		select {
		case lookedUp <- struct{}{}:
		default:
		}
		return planner, &agent.Worker{}
	})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		engine.plannerLoop(ctx, task)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("planner loop did not stop")
		}
	})
	task.Notify()
	select {
	case <-lookedUp:
	case <-time.After(2 * time.Second):
		t.Fatal("planner did not process the notification")
	}
	select {
	case <-provider.requests:
		t.Fatal("planner called the model after the budget limit")
	case <-time.After(250 * time.Millisecond):
	}
	if round, ok := engine.plannerRound.Load(task.ID); ok && round.(int) != 0 {
		t.Fatalf("planner started %d rounds after the budget limit", round.(int))
	}
}

// 배정 직후 상한에 닿으면 Worker를 실행하지 않고 intent를 다시 open으로 둔다.
func TestFirstDiagnosisModelBudgetRestoresClaimedIntent(t *testing.T) {
	manager, task := modelBudgetGuardTask(t)
	intentID, err := task.Store.AddIntent(map[string]any{"summary": "synthetic work"}, 10, nil, "human")
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := task.Store.ClaimIntent(intentID, "worker")
	if err != nil || !claimed {
		t.Fatalf("claim intent: claimed=%t err=%v", claimed, err)
	}
	intent, err := task.Store.GetNode(intentID)
	if err != nil || intent == nil || intent.State != "running" {
		t.Fatalf("claimed intent: node=%+v err=%v", intent, err)
	}
	provider := &workflowLoopProvider{requests: make(chan []byte, 1)}
	worker := agent.NewWorker(provider, "budget-guard", t.TempDir(), nil, 8192, 1)
	worker.SetNonStreaming(func() bool { return true })
	engine := NewEngine(manager)
	engine.firstModelBudget = &FirstDiagnosisModelBudget{limitReached: true}
	if !engine.runIntent(t.Context(), task, "worker", worker, intent, "", "") {
		t.Fatal("claimed intent was not settled")
	}
	stored, err := task.Store.GetNode(intentID)
	if err != nil || stored == nil || stored.State != "open" {
		t.Fatalf("intent was not restored: node=%+v err=%v", stored, err)
	}
	select {
	case <-provider.requests:
		t.Fatal("worker called the model after the budget limit")
	default:
	}
}
