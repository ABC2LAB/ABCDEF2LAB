package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
)

// failEdgeInsert는 시험 동안 src에서 나가는 rel 연결 저장만 실패시키는 트리거를 건다.
// 노드 저장은 성공하고 연결만 실패하는 상황을 만들려는 것이다. 돌려준 함수로 트리거를 걷는다.
func failEdgeInsert(t *testing.T, d *db.DB, src int64, rel string) func() {
	t.Helper()
	return failInsert(t, d, fmt.Sprintf("zz_fail_edge_%d", src), "exploration_edges",
		fmt.Sprintf("NEW.src_id = %d AND NEW.rel = '%s'", src, rel), "RAISE EXCEPTION 'injected edge failure'")
}

// failAnchorAsMissingNode는 시험 동안 이 자산의 앵커 저장을 노드 외래 키 위반으로 실패시킨다. 앵커를 붙일 노드가 그 사이
// 사라진 경우(ErrAnchorNodeMissing)를 만들려는 것이다.
func failAnchorAsMissingNode(t *testing.T, d *db.DB, assetID int64) func() {
	t.Helper()
	return failInsert(t, d, fmt.Sprintf("zz_fail_anchor_%d", assetID), "exploration_anchors", fmt.Sprintf("NEW.asset_id = %d", assetID),
		"RAISE EXCEPTION 'injected anchor failure' USING ERRCODE = '23503', CONSTRAINT = 'exploration_anchors_node_id_fkey'")
}

// failInsert는 table INSERT 가운데 condition에 맞는 행만 raise로 실패시키는 시험 전용 트리거를 건다.
func failInsert(t *testing.T, d *db.DB, name, table, condition, raise string) func() {
	t.Helper()
	if _, err := d.Exec(fmt.Sprintf(`CREATE OR REPLACE FUNCTION %s() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
	IF %s THEN
		%s;
	END IF;
	RETURN NEW;
END $$`, name, condition, raise)); err != nil {
		t.Fatal(err)
	}
	removed := false
	remove := func() {
		if removed {
			return
		}
		cleaned := true
		if _, err := d.Exec(fmt.Sprintf(`DROP TRIGGER IF EXISTS %s ON %s`, name, table)); err != nil {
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
	if _, err := d.Exec(fmt.Sprintf(`CREATE TRIGGER %s BEFORE INSERT ON %s FOR EACH ROW EXECUTE FUNCTION %s()`, name, table, name)); err != nil {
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

// 제품 진단 Worker가 타는 작업에 묶인 경로(scopedFactAnchors)도 관찰과 의도 연결을 한 번에 저장한다. 연결 저장이 실패하면
// 관찰도 남지 않고, 앵커를 붙일 노드가 사라진 경우의 고정 안내(#881)는 저장 실패 문구로 뭉개지지 않는다(#1187 재상 P3·민준 동의).
func TestTaskScopedRecordFactStoresFactWithItsLink(t *testing.T) {
	d := testDB(t)
	t.Cleanup(func() { _ = d.Close() })
	task, err := d.CreateTask("task scoped fact link", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })
	store := d.Exploration(task.ExplorationID)
	intent, err := store.AddIntent(map[string]any{"summary": "probe"}, 1, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	assetID, err := d.Assets().UpsertRootDomain(db.UpsertRootDomainReq{Domain: fmt.Sprintf("fact-scope-%d.example.test", time.Now().UnixNano()), TaskID: task.ID})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM assets WHERE id=$1`, assetID) })
	tools := newE2HTTPWorkerToolSet(store, d.Assets(), "worker", task.ID, intent)
	if !tools.scopedFactAnchors {
		t.Fatal("test must exercise the task-scoped fact writer")
	}
	factCount := func() int {
		t.Helper()
		nodes, err := store.ListByKind(db.KindFact, 1000)
		if err != nil {
			t.Fatal(err)
		}
		return len(nodes)
	}
	record := func(input map[string]any) (bool, string) {
		t.Helper()
		raw, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		result, err := tools.recordFact().Call(context.Background(), raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		return result.IsError, result.Flatten()
	}
	before := factCount()

	remove := failEdgeInsert(t, d, intent, db.RelYields)
	isErr, text := record(map[string]any{"summary": "observed", "intent_id": intent})
	if !isErr || !strings.Contains(text, "fact_storage_unavailable") || factCount() != before || tools.writes.Facts != 0 {
		t.Fatalf("task-scoped fact without its intent link: isErr=%v text=%q facts %d -> %d writes=%d", isErr, text, before, factCount(), tools.writes.Facts)
	}
	remove()

	removeAnchor := failAnchorAsMissingNode(t, d, assetID)
	isErr, text = record(map[string]any{"summary": "observed", "intent_id": intent, "asset_ids": []int64{assetID}})
	if !isErr || !strings.Contains(text, db.ErrAnchorNodeMissing.Error()) || factCount() != before || tools.writes.Facts != 0 {
		t.Fatalf("missing anchor node must keep its guidance: isErr=%v text=%q facts %d -> %d writes=%d", isErr, text, before, factCount(), tools.writes.Facts)
	}
	removeAnchor()

	if isErr, text = record(map[string]any{"summary": "observed", "intent_id": intent, "asset_ids": []int64{assetID}}); isErr {
		t.Fatalf("task-scoped fact after removing the failures: %q", text)
	}
	yielded, err := store.FactsYielded(intent)
	if err != nil || len(yielded) != 1 || factCount() != before+1 || tools.writes.Facts != 1 {
		t.Fatalf("stored fact must be linked and counted: yielded=%v err=%v writes=%d", yielded, err, tools.writes.Facts)
	}
}

// lockWaitLimit는 도구 호출이 시험이 쥔 행 잠금에 막힐 때까지 기다리는 상한이다.
const lockWaitLimit = 10 * time.Second

// holdRowLock은 다른 연결에서 트랜잭션을 열고 query로 행 잠금을 쥔다. 돌려준 트랜잭션의 커밋 전까지 같은 행을 잠그는
// 도구 호출은 기다린다. 확인과 저장 사이에 다른 경로가 행을 바꾸는 경합을 정해진 순서로 만들려는 것이다.
func holdRowLock(t *testing.T, d *db.DB, query string, args ...any) (*sql.Tx, int) {
	t.Helper()
	tx, err := d.Begin()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback() })
	var pid int
	if err := tx.QueryRow(`SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
	return tx, pid
}

// waitBlockedBy는 다른 연결이 pid 트랜잭션의 잠금을 기다리기 시작할 때까지 기다린다.
func waitBlockedBy(t *testing.T, d *db.DB, pid int) {
	t.Helper()
	deadline := time.Now().Add(lockWaitLimit)
	for time.Now().Before(deadline) {
		var waiting int
		if err := d.QueryRow(`SELECT count(*) FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid))`, pid).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the tool call never waited on the held row lock")
}

// 이 회차 의도가 아닌 intent_id는 고칠 수 있게 안내한다. 다른 회차 의도는 도구의 사전 확인이 막고, 사전 확인 뒤 저장
// 트랜잭션 안에서 의도가 사라진 경우는 DB의 의도 확인(ErrFactIntentReference)이 막는다. 뒤의 것도 저장 실패
// (fact_storage_unavailable)로 뭉개지지 않고 intent_reference_invalid 안내가 가야 한다(#1187 민준 리뷰). 저장 트랜잭션이
// 자산 잠금을 기다리는 동안 그 의도를 지우고 커밋해 경합을 만든다.
func TestRecordFactKeepsIntentReferenceGuidance(t *testing.T) {
	d := testDB(t)
	t.Cleanup(func() { _ = d.Close() })
	task, err := d.CreateTask("fact intent guidance", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	other, err := d.CreateTask("fact intent guidance other", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID); _ = d.DeleteTask(other.ID) })
	store := d.Exploration(task.ExplorationID)
	intent, err := store.AddIntent(map[string]any{"summary": "probe"}, 1, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	foreignIntent, err := d.Exploration(other.ExplorationID).AddIntent(map[string]any{"summary": "other probe"}, 1, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	assetID, err := d.Assets().UpsertRootDomain(db.UpsertRootDomainReq{Domain: fmt.Sprintf("fact-intent-%d.example.test", time.Now().UnixNano()), TaskID: task.ID})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM assets WHERE id=$1`, assetID) })
	tools := newE2HTTPWorkerToolSet(store, d.Assets(), "worker", task.ID, intent)
	factCount := func() int {
		t.Helper()
		nodes, err := store.ListByKind(db.KindFact, 1000)
		if err != nil {
			t.Fatal(err)
		}
		return len(nodes)
	}
	call := func(input map[string]any) (bool, string) {
		raw, err := json.Marshal(input)
		if err != nil {
			return true, err.Error()
		}
		result, err := tools.recordFact().Call(context.Background(), raw, nil)
		if err != nil {
			return true, err.Error()
		}
		return result.IsError, result.Flatten()
	}
	before := factCount()

	if isErr, text := call(map[string]any{"summary": "observed", "intent_id": foreignIntent}); !isErr || !strings.Contains(text, "intent of this task") {
		t.Fatalf("another task's intent: isErr=%v text=%q", isErr, text)
	}

	lock, pid := holdRowLock(t, d, `SELECT id FROM assets WHERE id=$1 FOR UPDATE`, assetID)
	type outcome struct {
		isErr bool
		text  string
	}
	done := make(chan outcome, 1)
	go func() {
		isErr, text := call(map[string]any{"summary": "observed", "intent_id": intent, "asset_ids": []int64{assetID}})
		done <- outcome{isErr, text}
	}()
	waitBlockedBy(t, d, pid)
	if _, err := lock.Exec(`DELETE FROM exploration_nodes WHERE id=$1`, intent); err != nil {
		t.Fatal(err)
	}
	if err := lock.Commit(); err != nil {
		t.Fatal(err)
	}
	got := <-done
	if !got.isErr || !strings.Contains(got.text, db.ErrFactIntentReference.Error()) || strings.Contains(got.text, "fact_storage_unavailable") {
		t.Fatalf("intent removed before the link: isErr=%v text=%q", got.isErr, got.text)
	}
	if factCount() != before || tools.writes.Facts != 0 {
		t.Fatalf("no fact may be stored or counted: facts %d -> %d writes=%d", before, factCount(), tools.writes.Facts)
	}
}

// 확인과 저장 사이에 프로그램이 abandoned로 닫은 목표에는 다시 부르라는 안내가 아니라 닫힌 목표라는 고정 안내가 간다.
// 저장 확인 실패 문구가 나가면 모델이 같은 증명을 되풀이할 수 있다(#1187 민준 리뷰). 목표 행을 쥔 트랜잭션이 abandoned로 바꾼 뒤
// 커밋하는 동안 prove_goal의 met 저장이 그 행을 기다리게 해 경합을 만든다.
func TestProveGoalReportsGoalClosedDuringSave(t *testing.T) {
	d := testDB(t)
	t.Cleanup(func() { _ = d.Close() })
	task, err := d.CreateTask("prove goal closed during save", "goal", nil, 0, 0)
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
	lock, pid := holdRowLock(t, d, `UPDATE exploration_nodes SET state=$2 WHERE id=$1`, goal, db.GoalStateAbandoned)
	type outcome struct {
		isErr bool
		text  string
		err   error
	}
	done := make(chan outcome, 1)
	go func() {
		input, _ := json.Marshal(map[string]any{"goal_id": goal, "evidence_id": evidence, "reason": "seen"})
		result, err := tools.proveGoal().Call(context.Background(), input, nil)
		done <- outcome{result.IsError, result.Flatten(), err}
	}()
	waitBlockedBy(t, d, pid)
	if err := lock.Commit(); err != nil {
		t.Fatal(err)
	}
	got := <-done
	if got.err != nil || !got.isErr || !strings.Contains(got.text, "closed as unresolved by the host") {
		t.Fatalf("goal closed during the save: isErr=%v text=%q err=%v", got.isErr, got.text, got.err)
	}
	n, err := store.GetNode(goal)
	if err != nil || n == nil || n.State != db.GoalStateAbandoned || tools.GoalMet {
		t.Fatalf("closed goal must stay abandoned: node=%+v err=%v goalMet=%v", n, err, tools.GoalMet)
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
