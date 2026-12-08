package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
)

// failEdgeInsert는 시험 동안 src에서 나가는 rel 연결 저장만 실패시키는 트리거를 건다.
// 노드 저장은 성공하고 연결만 실패하는 상황을 만들려는 것이다. 돌려준 함수로 트리거를 걷는다.
func failEdgeInsert(t *testing.T, d *db.DB, src int64, rel string) func() {
	t.Helper()
	name := fmt.Sprintf("zz_fail_edge_%d", src)
	if _, err := d.Exec(fmt.Sprintf(`CREATE OR REPLACE FUNCTION %s() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
	IF NEW.src_id = %d AND NEW.rel = '%s' THEN
		RAISE EXCEPTION 'injected edge failure';
	END IF;
	RETURN NEW;
END $$`, name, src, rel)); err != nil {
		t.Fatal(err)
	}
	removed := false
	remove := func() {
		if removed {
			return
		}
		cleaned := true
		if _, err := d.Exec(fmt.Sprintf(`DROP TRIGGER IF EXISTS %s ON exploration_edges`, name)); err != nil {
			t.Error(err)
			cleaned = false
		}
		if _, err := d.Exec(fmt.Sprintf(`DROP FUNCTION IF EXISTS %s()`, name)); err != nil {
			t.Error(err)
			cleaned = false
		}
		removed = cleaned
	}
	t.Cleanup(remove)
	if _, err := d.Exec(fmt.Sprintf(`CREATE TRIGGER %s BEFORE INSERT ON exploration_edges FOR EACH ROW EXECUTE FUNCTION %s()`, name, name)); err != nil {
		t.Fatal(err)
	}
	return remove
}

func TestRecordFactFailsWhenItsIntentLinkIsNotStored(t *testing.T) {
	d := testDB(t)
	t.Cleanup(func() { _ = d.Close() })
	task, err := d.CreateTask("fact link atomic", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })
	store := d.Exploration(task.ExplorationID)
	tools := NewToolSet(store, "worker")
	tools.SetTaskID(task.ID)
	intent, err := store.AddIntent(map[string]any{"summary": "probe"}, 1, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	intentRef, _ := json.Marshal(intent)
	facts := func() int {
		nodes, err := store.ListByKind(db.KindFact, 1000)
		if err != nil {
			t.Fatal(err)
		}
		return len(nodes)
	}

	before := facts()
	remove := failEdgeInsert(t, d, intent, db.RelYields)
	if _, err := tools.recordOneFact(factItem{Summary: "observed", IntentID: intentRef}, 0); err == nil {
		t.Fatal("record_fact must fail when its intent link was not stored")
	}
	if facts() != before || tools.writes.Facts != 0 {
		t.Fatalf("an unlinked fact must not be stored or counted: facts %d -> %d, writes=%d", before, facts(), tools.writes.Facts)
	}
	input, _ := json.Marshal(map[string]any{"summary": "observed", "intent_id": intent})
	result, err := tools.recordFact().Call(context.Background(), input, nil)
	if err != nil || !result.IsError || !strings.Contains(result.Flatten(), "fact_storage_unavailable") || strings.Contains(result.Flatten(), "injected edge failure") {
		t.Fatalf("storage failure must be reported without DB error text: result=%v err=%v", result, err)
	}

	remove()
	id, err := tools.recordOneFact(factItem{Summary: "observed", IntentID: intentRef}, 0)
	if err != nil {
		t.Fatal(err)
	}
	yielded, err := store.FactsYielded(intent)
	if err != nil || len(yielded) != 1 || yielded[0] != id || tools.writes.Facts != 1 {
		t.Fatalf("stored fact must be linked and counted: yielded=%v err=%v writes=%d", yielded, err, tools.writes.Facts)
	}
}

func TestRecordFactReportsUnknownAssetsOnOriginalPath(t *testing.T) {
	d := testDB(t)
	t.Cleanup(func() { _ = d.Close() })
	task, err := d.CreateTask("fact unknown asset", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })
	store := d.Exploration(task.ExplorationID)
	tools := NewToolSet(store, "worker")
	tools.SetTaskID(task.ID)
	if tools.scopedFactAnchors {
		t.Fatal("test must exercise the original fact writer")
	}
	intent, err := store.AddIntent(map[string]any{"summary": "probe"}, 1, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	factCount := func() int {
		t.Helper()
		nodes, err := store.ListByKind(db.KindFact, 1000)
		if err != nil {
			t.Fatal(err)
		}
		return len(nodes)
	}

	for _, tc := range []struct {
		name       string
		withIntent bool
	}{
		{name: "without intent"},
		{name: "with intent", withIntent: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := map[string]any{"summary": "observed", "asset_ids": []int64{9223372036854775807}}
			if tc.withIntent {
				input["intent_id"] = intent
			}
			raw, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			before := factCount()
			result, err := tools.recordFact().Call(context.Background(), raw, nil)
			if err != nil || !result.IsError || !strings.Contains(result.Flatten(), "do not exist") {
				t.Fatalf("missing asset must return its fixed guidance: result=%v err=%v", result, err)
			}
			if got := factCount(); got != before || tools.writes.Facts != 0 {
				t.Fatalf("invalid fact was stored or counted: facts %d -> %d, writes=%d", before, got, tools.writes.Facts)
			}
		})
	}
}

func TestProveGoalReportsMetOnlyAfterProofIsStored(t *testing.T) {
	d := testDB(t)
	t.Cleanup(func() { _ = d.Close() })
	task, err := d.CreateTask("prove goal atomic", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })
	store := d.Exploration(task.ExplorationID)
	tools := NewToolSet(store, "planner")
	tools.SetTaskID(task.ID)
	goal, err := store.AddGoal(map[string]any{"text": "find it"}, "planner")
	if err != nil {
		t.Fatal(err)
	}
	evidence, err := store.AddNode(db.KindFact, map[string]any{"summary": "evidence"}, 5, "confirmed", "worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	prove := func() (bool, string) {
		t.Helper()
		input, _ := json.Marshal(map[string]any{"goal_id": goal, "evidence_id": evidence, "reason": "seen"})
		result, err := tools.proveGoal().Call(context.Background(), input, nil)
		if err != nil {
			t.Fatal(err)
		}
		return result.IsError, result.Flatten()
	}
	goalState := func() string {
		n, err := store.GetNode(goal)
		if err != nil || n == nil {
			t.Fatalf("goal: node=%v err=%v", n, err)
		}
		return n.State
	}

	remove := failEdgeInsert(t, d, evidence, db.RelProves)
	isErr, text := prove()
	if !isErr || !strings.Contains(text, "could not be confirmed") {
		t.Fatalf("a proof that was not stored must not be reported as met: isErr=%v text=%q", isErr, text)
	}
	if goalState() != "open" || tools.GoalMet {
		t.Fatalf("a failed proof must leave the goal open: state=%s goalMet=%v", goalState(), tools.GoalMet)
	}

	remove()
	isErr, text = prove()
	if isErr || !strings.Contains(text, "marked met") || goalState() != "met" || !tools.GoalMet {
		t.Fatalf("stored proof: isErr=%v text=%q state=%s goalMet=%v", isErr, text, goalState(), tools.GoalMet)
	}
}
