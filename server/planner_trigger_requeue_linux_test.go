//go:build linux

package server

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"log"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/llm"
)

// failFirstPlanProvider는 첫 모델 호출을 실패시키고(during을 먼저 부른다), 그 뒤 호출은 요청을 남기고 글로 끝낸다.
type failFirstPlanProvider struct {
	mu       sync.Mutex
	during   func()
	calls    int
	requests []string
}

func (p *failFirstPlanProvider) Complete(_ context.Context, request llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	p.mu.Lock()
	p.calls++
	first := p.calls == 1
	during := p.during
	p.mu.Unlock()
	if first {
		if during != nil {
			during()
		}
		return llm.Message{}, "", llm.Usage{}, errors.New("synthetic planner model failure")
	}
	raw, err := json.Marshal(request)
	if err != nil {
		return llm.Message{}, "", llm.Usage{}, err
	}
	p.mu.Lock()
	p.requests = append(p.requests, string(raw))
	p.mu.Unlock()
	return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock("Round finished.")}}, "end_turn", llm.Usage{InputTokens: 10, OutputTokens: 10}, nil
}
func (p *failFirstPlanProvider) snapshot() (int, []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls, append([]string(nil), p.requests...)
}
func (*failFirstPlanProvider) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		yield(llm.StreamEvent{}, errors.New("non-streaming fixture required"))
	}
}

// 계획 라운드가 오류로 끝나면 비운 트리거를 다음 라운드가 다시 본다. 그동안 새로 온 트리거는 그 뒤에 온다.
func TestPlannerErrorRequeuesTriggers(t *testing.T) {
	manager, task := modelBudgetGuardTask(t)
	if _, err := task.Store.AddGoal(map[string]any{"text": "Test the owned target."}, "human"); err != nil {
		t.Fatal(err)
	}
	finished, err := task.Store.AddIntent(map[string]any{"summary": "finished synthetic work"}, 5, nil, "human")
	if err != nil {
		t.Fatal(err)
	}
	if err := task.Store.SetNodeState(finished, "done"); err != nil {
		t.Fatal(err)
	}
	later, err := task.Store.AddIntent(map[string]any{"summary": "later synthetic work"}, 5, nil, "human")
	if err != nil {
		t.Fatal(err)
	}
	if err := task.Store.SetNodeState(later, "done"); err != nil {
		t.Fatal(err)
	}
	provider := &failFirstPlanProvider{}
	// 첫 라운드가 도는 동안 새 트리거가 온다. 되돌린 트리거보다 뒤에 있어야 한다.
	provider.during = func() { task.NotifyFinding(later, "synthetic later finding") }
	planner := agent.NewPlanner(provider, "owned-fixture", t.TempDir(), nil, 8192, 4)
	planner.SetNonStreaming(func() bool { return true })
	engine := NewEngine(manager)
	engine.debounce = time.Millisecond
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
	waitFor := func(what string, ok func() bool) {
		t.Helper()
		for !ok() {
			if ctx.Err() != nil {
				t.Fatalf("timed out waiting for %s", what)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	task.NotifyDone(finished)
	waitFor("failed first round", func() bool { calls, _ := provider.snapshot(); return calls >= 1 })
	// 실패한 라운드가 끝난 뒤에 깨운다(같은 고루틴이라 다음 라운드는 앞 라운드가 다 끝난 뒤에 돈다).
	task.Notify()
	waitFor("next round request", func() bool { _, requests := provider.snapshot(); return len(requests) >= 1 })
	_, requests := provider.snapshot()
	input := requests[0]
	doneAt := strings.Index(input, fmt.Sprintf("The worker of intent #%d (", finished))
	findingAt := strings.Index(input, fmt.Sprintf("The worker of intent #%d (", later))
	if doneAt < 0 {
		t.Fatal("the next round did not see the trigger drained by the failed round")
	}
	if findingAt < 0 || findingAt < doneAt {
		t.Fatalf("a trigger that arrived during the failed round must follow the requeued ones: done=%d finding=%d", doneAt, findingAt)
	}
	// 성공한 라운드는 비운 트리거를 되돌리지 않는다. 요청이 기록된 때는 그 라운드가 아직 Plan 안이라 대기열을 바로 보면
	// 되돌림보다 먼저 볼 수 있다. 한 번 더 깨워 다음 라운드 입력을 본다(같은 고루틴이라 그 라운드는 앞 라운드의 되돌림까지
	// 끝난 뒤에 돈다). Planner 기록(transcript)이 없어 라운드 입력은 그 라운드의 트리거만 싣는다.
	task.Notify()
	waitFor("round after the successful one", func() bool { _, requests := provider.snapshot(); return len(requests) >= 2 })
	_, requests = provider.snapshot()
	for _, id := range []int64{finished, later} {
		if strings.Contains(requests[1], fmt.Sprintf("The worker of intent #%d (", id)) {
			t.Fatalf("a successful round must consume its triggers: intent #%d came back in the next round", id)
		}
	}
}

// 할 일 조회가 실패하면 "할 일 없음"과 구별되게 오류를 돌려준다.
func TestClaimNextReportsReadFailure(t *testing.T) {
	sqlDB, err := sql.Open("pgx", "postgres://closed.invalid/closed")
	if err != nil {
		t.Fatal(err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatal(err)
	}
	task := &Task{ID: "1", Store: (&db.DB{DB: sqlDB}).Exploration(1)}
	intent, err := (&Engine{}).claimNext(task, "worker")
	if intent != nil || err == nil {
		t.Fatalf("a failed frontier read must be reported: intent=%v err=%v", intent, err)
	}
}

// Worker 단계는 조회 실패를 Worker별 로그 상태에 전달한다.
func TestRunWorkerStepObservesClaimFailure(t *testing.T) {
	sqlDB, err := sql.Open("pgx", "postgres://closed.invalid/closed")
	if err != nil {
		t.Fatal(err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatal(err)
	}
	task := &Task{ID: "1", Store: (&db.DB{DB: sqlDB}).Exploration(1)}
	var state claimFailureLog
	if claimed := (&Engine{}).runWorkerStep(t.Context(), task, "worker", nil, &state); claimed {
		t.Fatal("a failed frontier read must not claim an intent")
	}
	if !state.failing {
		t.Fatal("the Worker step must observe the failed frontier read")
	}
}

// 조회 실패 로그는 처음 실패할 때와 회복할 때만 남는다.
func TestClaimFailureLogOnlyOnTransitions(t *testing.T) {
	var buf bytes.Buffer
	previous, flags := log.Writer(), log.Flags()
	log.SetOutput(&buf)
	log.SetFlags(0)
	t.Cleanup(func() { log.SetOutput(previous); log.SetFlags(flags) })
	failure := errors.New("synthetic read failure")
	var state claimFailureLog
	for _, err := range []error{failure, failure, failure, nil, nil, failure} {
		state.observe("worker", "7", err)
	}
	failed := strings.Count(buf.String(), "할 일 조회 실패")
	recovered := strings.Count(buf.String(), "할 일 조회 회복")
	if failed != 2 || recovered != 1 {
		t.Fatalf("want 2 failure logs and 1 recovery log, got %d/%d:\n%s", failed, recovered, buf.String())
	}
}

// 열린 의도를 잡다가 실패해도 "할 일 없음"이 아니라 오류다.
func TestClaimNextReportsClaimFailure(t *testing.T) {
	manager, task := modelBudgetGuardTask(t)
	intentID, err := task.Store.AddIntent(map[string]any{"summary": "synthetic work"}, 10, nil, "human")
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("zz_fail_claim_%d", intentID)
	statements := []string{
		fmt.Sprintf(`CREATE FUNCTION %s() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
	RAISE EXCEPTION 'injected claim failure';
END $$`, name),
		fmt.Sprintf(`CREATE TRIGGER %s BEFORE UPDATE ON exploration_nodes FOR EACH ROW WHEN (OLD.id = %d) EXECUTE FUNCTION %s()`, name, intentID, name),
	}
	t.Cleanup(func() {
		if _, err := manager.pg.Exec(fmt.Sprintf(`DROP TRIGGER IF EXISTS %s ON exploration_nodes`, name)); err != nil {
			t.Error(err)
		}
		if _, err := manager.pg.Exec(fmt.Sprintf(`DROP FUNCTION IF EXISTS %s()`, name)); err != nil {
			t.Error(err)
		}
	})
	for _, statement := range statements {
		if _, err := manager.pg.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	intent, err := (&Engine{}).claimNext(task, "worker")
	if intent != nil || err == nil {
		t.Fatalf("a failed claim must be reported: intent=%v err=%v", intent, err)
	}
	if n, getErr := task.Store.GetNode(intentID); getErr != nil || n == nil || n.State != "open" {
		t.Fatalf("a failed claim must leave the intent open: node=%+v err=%v", n, getErr)
	}
	nextID, err := task.Store.AddIntent(map[string]any{"summary": "later synthetic work"}, 5, nil, "human")
	if err != nil {
		t.Fatal(err)
	}
	next, err := (&Engine{}).claimNext(task, "worker")
	if err != nil || next == nil || next.ID != nextID {
		t.Fatalf("a failed claim must allow the next open intent to be claimed: intent=%+v err=%v", next, err)
	}
	if n, getErr := task.Store.GetNode(nextID); getErr != nil || n == nil || n.State != "running" {
		t.Fatalf("the next intent must be claimed: node=%+v err=%v", n, getErr)
	}
	if n, getErr := task.Store.GetNode(intentID); getErr != nil || n == nil || n.State != "open" {
		t.Fatalf("a failed claim must leave the first intent open: node=%+v err=%v", n, getErr)
	}
}
