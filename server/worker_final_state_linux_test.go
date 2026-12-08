//go:build linux

package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/llm"
)

// failRowUpdate는 시험 동안 table의 행 갱신 가운데 when 조건에 맞는 것을 앞의 failures번만 실패시키는 트리거를 건다.
// 시퀀스는 트랜잭션이 되돌려져도 줄지 않아, 몇 번째 시도가 실패하는지 셀 수 있다. 돌려준 함수로 트리거를 걷는다.
func failRowUpdate(t *testing.T, d *db.DB, table, when string, failures int) func() {
	t.Helper()
	name := fmt.Sprintf("zz_fail_%s_%d", table, time.Now().UnixNano())
	statements := []string{
		fmt.Sprintf(`CREATE SEQUENCE %s_seq`, name),
		fmt.Sprintf(`CREATE FUNCTION %s() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
	IF nextval('%s_seq') <= %d THEN
		RAISE EXCEPTION 'injected update failure';
	END IF;
	RETURN NEW;
END $$`, name, name, failures),
	}
	removed := false
	remove := func() {
		if removed {
			return
		}
		cleaned := true
		for _, statement := range []string{
			fmt.Sprintf(`DROP TRIGGER IF EXISTS %s ON %s`, name, table),
			fmt.Sprintf(`DROP FUNCTION IF EXISTS %s()`, name),
			fmt.Sprintf(`DROP SEQUENCE IF EXISTS %s_seq`, name),
		} {
			if _, err := d.Exec(statement); err != nil {
				t.Error(err)
				cleaned = false
			}
		}
		removed = cleaned
	}
	t.Cleanup(remove)
	for _, statement := range statements {
		if _, err := d.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.Exec(fmt.Sprintf(`CREATE TRIGGER %s BEFORE UPDATE ON %s FOR EACH ROW WHEN (%s) EXECUTE FUNCTION %s()`, name, table, when, name)); err != nil {
		t.Fatal(err)
	}
	return remove
}

// finalStateProvider는 Worker 모델 호출 하나에 글로 바로 끝낸다. during이 있으면 응답 전에 부른다(경합을 만들 때).
type finalStateProvider struct {
	during func()
	err    error
}

func (p *finalStateProvider) Complete(context.Context, llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	if p.during != nil {
		p.during()
	}
	if p.err != nil {
		return llm.Message{}, "", llm.Usage{}, p.err
	}
	return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock("Synthetic work finished.")}}, "end_turn", llm.Usage{InputTokens: 10, OutputTokens: 10}, nil
}
func (*finalStateProvider) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		yield(llm.StreamEvent{}, errors.New("non-streaming fixture required"))
	}
}

// runClaimedIntent는 의도 하나를 잡아 runIntent로 끝까지 돌리고, 그 뒤 의도 노드·완료 트리거·깨우기 신호를 돌려준다.
func runClaimedIntent(t *testing.T, manager *Manager, task *Task, provider llm.Provider, failures int) (node *db.Node, doneTrigger, woken bool) {
	t.Helper()
	intentID, err := task.Store.AddIntent(map[string]any{"summary": "synthetic work"}, 10, nil, "human")
	if err != nil {
		t.Fatal(err)
	}
	if claimed, err := task.Store.ClaimIntent(intentID, "worker"); err != nil || !claimed {
		t.Fatalf("claim intent: claimed=%t err=%v", claimed, err)
	}
	intent, err := task.Store.GetNode(intentID)
	if err != nil || intent == nil {
		t.Fatalf("claimed intent: node=%+v err=%v", intent, err)
	}
	if failures > 0 {
		failRowUpdate(t, manager.pg, "exploration_nodes", fmt.Sprintf("OLD.id = %d AND OLD.state = 'running' AND NEW.state IS DISTINCT FROM OLD.state", intentID), failures)
	}
	task.drainTriggers()
	select {
	case <-task.notify:
	default:
	}
	worker := agent.NewWorker(provider, "final-state", t.TempDir(), nil, 8192, 1)
	worker.SetNonStreaming(func() bool { return true })
	engine := NewEngine(manager)
	if !engine.runIntent(t.Context(), task, "worker", worker, intent, "", "") {
		t.Fatal("runIntent did not settle the claimed intent")
	}
	for _, trigger := range task.drainTriggers() {
		if trigger.Kind == "done" && trigger.IntentID == intentID {
			doneTrigger = true
		}
	}
	select {
	case <-task.notify:
		woken = true
	default:
	}
	node, err = task.Store.GetNode(intentID)
	if err != nil || node == nil {
		t.Fatalf("intent after run: node=%+v err=%v", node, err)
	}
	return node, doneTrigger, woken
}

// 끝난 의도의 최종 상태는 순간 장애면 다시 저장하고, 저장한 뒤에만 Planner에 완료를 알린다.
func TestWorkerFinalStateRetriesThenNotifiesDone(t *testing.T) {
	manager, task := modelBudgetGuardTask(t)
	node, doneTrigger, woken := runClaimedIntent(t, manager, task, &finalStateProvider{}, 1)
	if node.State != "done" || !doneTrigger || !woken {
		t.Fatalf("a retried final state must be stored and announced: state=%s done=%v woken=%v", node.State, doneTrigger, woken)
	}
}

// 끝내 저장하지 못하면 끝났다고 알리지 않는다. 의도는 running으로 남고 Planner는 깨우기만 한다.
func TestWorkerFinalStateFailureDoesNotNotifyDone(t *testing.T) {
	manager, task := modelBudgetGuardTask(t)
	node, doneTrigger, woken := runClaimedIntent(t, manager, task, &finalStateProvider{}, intentFinalStateAttempts)
	if node.State != "running" || doneTrigger || !woken {
		t.Fatalf("an unsaved final state must not be announced as done: state=%s done=%v woken=%v", node.State, doneTrigger, woken)
	}
}

// 다른 쪽이 이미 running에서 바꿔 놓았으면(CAS 충돌) 저장 실패가 아니다. 원본대로 완료를 알린다.
func TestWorkerFinalStateConflictStillNotifiesDone(t *testing.T) {
	manager, task := modelBudgetGuardTask(t)
	provider := &finalStateProvider{}
	provider.during = func() {
		nodes, err := task.Store.ListByKind(db.KindIntent, 10)
		if err != nil {
			t.Error(err)
			return
		}
		for _, n := range nodes {
			if n.State == "running" {
				if changed, err := task.Store.CompareAndSetIntentState(n.ID, "running", "stopped"); err != nil || !changed {
					t.Errorf("move intent away: changed=%v err=%v", changed, err)
				}
			}
		}
	}
	node, doneTrigger, woken := runClaimedIntent(t, manager, task, provider, 0)
	if node.State != "stopped" || !doneTrigger || !woken {
		t.Fatalf("a state changed by someone else must keep the original notification: state=%s done=%v woken=%v", node.State, doneTrigger, woken)
	}
}

// 앞 쓰기가 커밋된 뒤 응답만 잃었다면 다음 CAS 충돌로 저장 완료를 확인한다.
func TestWorkerFinalStateLostResponseSettles(t *testing.T) {
	_, task := modelBudgetGuardTask(t)
	id, err := task.Store.AddIntent(map[string]any{"summary": "synthetic work"}, 10, nil, "human")
	if err != nil {
		t.Fatal(err)
	}
	if claimed, err := task.Store.ClaimIntent(id, "worker"); err != nil || !claimed {
		t.Fatalf("claim intent: claimed=%t err=%v", claimed, err)
	}
	attempts := 0
	settled, err := saveIntentFinalState(func() error {
		attempts++
		if err := transitionIntentState(task.Store, id, "running", "done"); err != nil {
			return err
		}
		return errors.New("synthetic response lost")
	})
	node, readErr := task.Store.GetNode(id)
	if readErr != nil || node == nil {
		t.Fatalf("read intent: node=%+v err=%v", node, readErr)
	}
	if !settled || !errors.Is(err, db.ErrIntentStateConflict) || attempts != 2 || node.State != "done" {
		t.Fatalf("lost response: settled=%t err=%v attempts=%d state=%s", settled, err, attempts, node.State)
	}
}

// LLM 할당량 소진 사유는 버리지 않고 저장한다(할당량을 다시 채운 뒤 그 사유로 의도를 다시 연다). 못 하면 완료 알림도 없다.
func TestWorkerLLMQuotaBlockedReasonIsStoredBeforeDone(t *testing.T) {
	quota := func(task *Task) *finalStateProvider {
		return &finalStateProvider{err: &taskLLMError{taskID: task.ID, chainExhausted: true, cause: errors.New("synthetic quota exhausted")}}
	}
	manager, task := modelBudgetGuardTask(t)
	node, doneTrigger, _ := runClaimedIntent(t, manager, task, quota(task), 0)
	if node.State != "blocked" || node.BlockedReason != db.IntentBlockedLLMQuota || !doneTrigger {
		t.Fatalf("quota block: state=%s reason=%q done=%v", node.State, node.BlockedReason, doneTrigger)
	}
	node, doneTrigger, woken := runClaimedIntent(t, manager, task, quota(task), intentFinalStateAttempts)
	if node.State != "running" || doneTrigger || !woken {
		t.Fatalf("an unsaved quota block must not be announced as done: state=%s done=%v woken=%v", node.State, doneTrigger, woken)
	}
}

// 할당량 사유 저장도 CAS로 묶어, 실행 도중 다른 경로가 끝낸 의도를 다시 blocked로 덮지 않는다.
func TestWorkerLLMQuotaDoesNotOverwriteConcurrentStop(t *testing.T) {
	manager, task := modelBudgetGuardTask(t)
	provider := &finalStateProvider{
		err: &taskLLMError{taskID: task.ID, chainExhausted: true, cause: errors.New("synthetic quota exhausted")},
	}
	provider.during = func() {
		nodes, err := task.Store.ListByKind(db.KindIntent, 10)
		if err != nil {
			t.Error(err)
			return
		}
		for _, node := range nodes {
			if node.State == "running" {
				if changed, err := task.Store.CompareAndSetIntentState(node.ID, "running", "stopped"); err != nil || !changed {
					t.Errorf("stop intent: changed=%t err=%v", changed, err)
				}
			}
		}
	}
	node, doneTrigger, woken := runClaimedIntent(t, manager, task, provider, 0)
	if node.State != "stopped" || node.BlockedReason != "" || !doneTrigger || !woken {
		t.Fatalf("concurrent stop: state=%s reason=%q done=%t woken=%t", node.State, node.BlockedReason, doneTrigger, woken)
	}
}

// Planner가 목표 달성으로 끝내려다 회차 done 저장에 실패하면 실행 중 작업을 취소하지 않는다. 다음 라운드의 목표 없음 분기가
// 모델을 다시 부르지 않고 done으로 마감한다.
func TestPlannerDoneSaveFailureKeepsExecution(t *testing.T) {
	manager, task := modelBudgetGuardTask(t)
	if active, err := task.Store.HasActiveIntent(); err != nil || active {
		t.Fatalf("fixture must start without active intents: active=%v err=%v", active, err)
	}
	goal, err := task.Store.AddGoal(map[string]any{"text": "Test the owned target."}, "human")
	if err != nil {
		t.Fatal(err)
	}
	fact, err := task.Store.AddNode(db.KindFact, map[string]any{"summary": "Synthetic evidence"}, 5, "confirmed", "worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	taskID := task.ID
	remove := failRowUpdate(t, manager.pg, "tasks", fmt.Sprintf("OLD.id = %s AND NEW.status = 'done'", taskID), 1<<30)
	input, _ := json.Marshal(map[string]any{"goal_id": goal, "evidence_id": fact, "reason": "synthetic proof"})
	provider := &goalProofProvider{input: input}
	planner := agent.NewPlanner(provider, "owned-fixture", t.TempDir(), nil, 8192, 4)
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
				t.Fatalf("timed out waiting for %s", what)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	task.Notify()
	waitFor("prove_goal round", func() bool { return provider.count() >= 2 })
	waitFor("goal met", func() bool { n, err := task.Store.GetNode(goal); return err == nil && n.State == "met" })
	time.Sleep(100 * time.Millisecond)
	if status := task.lifecycleSnapshot().Status; status == "done" {
		t.Fatal("task shows done although saving done failed")
	}
	if execCtx.Err() != nil {
		t.Fatalf("a failed done save cancelled the execution context: %v", context.Cause(execCtx))
	}
	remove()
	calls := provider.count()
	task.Notify()
	waitFor("done on the next round", func() bool { return task.lifecycleSnapshot().Status == "done" })
	if provider.count() != calls {
		t.Fatalf("the next round called the planner model again: %d -> %d", calls, provider.count())
	}
}
