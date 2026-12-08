package db

import (
	"errors"
	"testing"
)

func countKind(t *testing.T, s *ExplorationStore, kind string) int {
	t.Helper()
	nodes, err := s.ListByKind(kind, 1000)
	if err != nil {
		t.Fatal(err)
	}
	return len(nodes)
}

func hasEdge(t *testing.T, s *ExplorationStore, from int64, rel string, to int64) bool {
	t.Helper()
	edges, err := s.Edges(5000)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range edges {
		if e.From == from && e.Rel == rel && e.To == to {
			return true
		}
	}
	return false
}

// 관찰과 그 관찰을 낸 의도의 yields 연결은 함께 남거나 함께 없어야 한다.
func TestAddFactFromIntentStoresNodeAndLinkTogether(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) - skipping", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	task, err := d.CreateTask("fact intent link", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	other, err := d.CreateTask("other task", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID); _ = d.DeleteTask(other.ID) })
	store := d.Exploration(task.ExplorationID)
	otherStore := d.Exploration(other.ExplorationID)
	intent, err := store.AddIntent(map[string]any{"summary": "probe"}, 1, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	foreignIntent, err := otherStore.AddIntent(map[string]any{"summary": "other probe"}, 1, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	goal, err := store.AddGoal(map[string]any{"text": "not an intent"}, "planner")
	if err != nil {
		t.Fatal(err)
	}

	id, err := store.AddFactFromIntent(map[string]any{"summary": "observed"}, "worker", nil, intent)
	if err != nil {
		t.Fatal(err)
	}
	if !hasEdge(t, store, intent, RelYields, id) {
		t.Fatal("stored fact must carry its yields link")
	}
	taskFact, err := store.AddTaskFactFromIntent(task.ID, map[string]any{"summary": "task observed"}, "worker", nil, intent)
	if err != nil {
		t.Fatal(err)
	}
	if !hasEdge(t, store, intent, RelYields, taskFact) {
		t.Fatal("task-bound fact must carry its yields link")
	}

	before := countKind(t, store, KindFact)
	// 의도 0은 부르는 쪽이 넘기지 않지만, 닿으면 연결 없는 관찰이 조용히 남는 자리라 거절을 본다(#1187 민준 리뷰).
	for name, bad := range map[string]int64{"foreign intent": foreignIntent, "not an intent": goal, "missing": 1 << 40, "zero intent": 0} {
		if _, err := store.AddFactFromIntent(map[string]any{"summary": name}, "worker", nil, bad); !errors.Is(err, ErrFactIntentReference) {
			t.Errorf("%s: err=%v, want ErrFactIntentReference", name, err)
		}
		if _, err := store.AddTaskFactFromIntent(task.ID, map[string]any{"summary": name}, "worker", nil, bad); !errors.Is(err, ErrFactIntentReference) {
			t.Errorf("%s (task fact): err=%v, want ErrFactIntentReference", name, err)
		}
	}
	if after := countKind(t, store, KindFact); after != before {
		t.Fatalf("a fact without its link must not be stored: before=%d after=%d", before, after)
	}
}

// 목표 증명은 proves 연결과 met 변경이 함께 남아야 하고, 프로그램이 닫은 목표는 덮지 않는다.
func TestProveGoalStoresLinkAndStateTogether(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) - skipping", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	task, err := d.CreateTask("prove goal", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	other, err := d.CreateTask("other goal", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID); _ = d.DeleteTask(other.ID) })
	store := d.Exploration(task.ExplorationID)
	otherStore := d.Exploration(other.ExplorationID)
	evidence, err := store.AddNode(KindFact, map[string]any{"summary": "evidence"}, 5, "confirmed", "worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	goalState := func(s *ExplorationStore, id int64) string {
		t.Helper()
		n, err := s.GetNode(id)
		if err != nil || n == nil {
			t.Fatalf("goal %d: node=%v err=%v", id, n, err)
		}
		return n.State
	}

	open, err := store.AddGoal(map[string]any{"text": "provable"}, "planner")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ProveGoal(evidence, open); err != nil {
		t.Fatal(err)
	}
	if goalState(store, open) != "met" || !hasEdge(t, store, evidence, RelProves, open) {
		t.Fatal("proved goal must be met with its proves link")
	}
	if err := store.ProveGoal(evidence, open); err != nil {
		t.Fatalf("proving a met goal again must succeed: %v", err)
	}

	abandoned, err := store.AddGoal(map[string]any{"text": "closed by host"}, "planner")
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := store.AbandonOpenGoal(abandoned, "no usable account"); err != nil || !ok {
		t.Fatalf("abandon: ok=%v err=%v", ok, err)
	}
	if err := store.ProveGoal(evidence, abandoned); !errors.Is(err, ErrGoalNotProvable) {
		t.Fatalf("abandoned goal: err=%v, want ErrGoalNotProvable", err)
	}
	if goalState(store, abandoned) != GoalStateAbandoned || hasEdge(t, store, evidence, RelProves, abandoned) {
		t.Fatal("an abandoned goal must stay abandoned without a proves link")
	}

	foreign, err := otherStore.AddGoal(map[string]any{"text": "other task goal"}, "planner")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ProveGoal(evidence, foreign); !errors.Is(err, ErrGoalNotProvable) {
		t.Fatalf("foreign goal: err=%v, want ErrGoalNotProvable", err)
	}
	if goalState(otherStore, foreign) != "open" {
		t.Fatal("another task's goal must not change")
	}

	// 연결을 못 넣으면(없는 근거 노드 → FK 위반) met 변경도 되돌린다.
	pending, err := store.AddGoal(map[string]any{"text": "link fails"}, "planner")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ProveGoal(1<<40, pending); err == nil {
		t.Fatal("a proof whose link cannot be stored must fail")
	}
	if goalState(store, pending) != "open" {
		t.Fatal("a failed proof must leave the goal open")
	}
}
