package agent

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
)

// closedExplorationStore는 모든 조회가 실패하는 저장소다. 닫힌 연결 풀이라 PG 없이도
// "sql: database is closed"로 실패하므로, 조회 실패가 모델 입력에 어떻게 실리는지 볼 수 있다.
func closedOverviewDB(t *testing.T) *db.DB {
	t.Helper()
	sqlDB, err := sql.Open("pgx", "postgres://overview-gaps.invalid/closed")
	if err != nil {
		t.Fatal(err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatal(err)
	}
	return &db.DB{DB: sqlDB}
}

func closedExplorationStore(t *testing.T, expID int64) *db.ExplorationStore {
	t.Helper()
	return closedOverviewDB(t).Exploration(expID)
}

func unavailableFields(t *testing.T, m map[string]any) []string {
	t.Helper()
	u, ok := m["unavailable"].(map[string]any)
	if !ok {
		t.Fatalf("unavailable missing: %#v", m["unavailable"])
	}
	if u["note"] != overviewUnavailableNote {
		t.Fatalf("unavailable note: %#v", u["note"])
	}
	fields, ok := u["fields"].([]string)
	if !ok {
		t.Fatalf("unavailable fields: %#v", u["fields"])
	}
	return fields
}

func assertSameFields(t *testing.T, label string, got, want []string) {
	t.Helper()
	got = slices.Clone(got)
	want = slices.Clone(want)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("%s unavailable fields:\n got=%v\nwant=%v", label, got, want)
	}
}

func TestGraphOverviewMarksUnreadableFieldsInsteadOfZero(t *testing.T) {
	closed := closedOverviewDB(t)
	tools := NewToolSet(closed.Exploration(4242), "planner")
	tools.as = closed.Assets()
	tools.taskID = 1
	overview := tools.graphOverviewData(context.Background())

	// 조회에 실패한 칸이 0·빈 목록으로 남으면 "관찰 없음"과 구분되지 않는다.
	for _, key := range []string{
		"goals", "hints", "open_intents", "running_intents", "recent_done_intents",
		"done_intents_total", "frontier_open", "findings_total", "finding_list",
		"facts", "recent_facts", "cold_digests", "related_tasks", "coverage",
	} {
		if v, has := overview[key]; has {
			t.Errorf("%s must be omitted when its read failed, got %#v", key, v)
		}
	}
	assertSameFields(t, "current task", unavailableFields(t, overview), []string{
		"goals", "hints", "parents", "yields", "from_intent", "open_intents",
		"running_intents", "recent_done_intents", "done_intents_total", "frontier_open",
		"findings_total", "finding_list", "facts", "recent_facts", "cold_digests", "related_tasks",
		"coverage.denominator", "coverage.tested", "coverage.by_type", "coverage.pct",
		"coverage.status", "coverage.note", "coverage.host_count",
	})

	// Planner·Worker 입력 모두 같은 표시를 받는다.
	for name, rendered := range map[string]string{
		"planner": renderGraphOverview(overview),
		"worker":  renderWorkerGraphOverview(tools.graphOverviewData(context.Background())),
	} {
		if !strings.Contains(rendered, `"unavailable"`) || !strings.Contains(rendered, overviewUnavailableNote) {
			t.Errorf("%s input lacks the unavailable marker: %s", name, rendered)
		}
		if strings.Contains(rendered, `"facts":0`) || strings.Contains(rendered, `"findings_total":0`) {
			t.Errorf("%s input still reports a failed read as zero: %s", name, rendered)
		}
	}
	// Worker 보기는 coverage를 지우므로 그 칸 이름도 안내하지 않는다. Planner는 그대로 받는다(#1185 민준 리뷰).
	if worker := renderWorkerGraphOverview(tools.graphOverviewData(context.Background())); strings.Contains(worker, "coverage.") {
		t.Errorf("worker input names hidden coverage fields: %s", worker)
	}
	if !strings.Contains(renderGraphOverview(overview), "coverage.denominator") {
		t.Error("planner input lost the coverage field names")
	}
}

// coverage 칸만 빠졌으면 Worker 입력에는 unavailable 자체가 없다. 다른 칸이 같이 빠졌으면 그 이름만 남는다.
func TestWorkerOverviewDropsHiddenCoverageGaps(t *testing.T) {
	only := map[string]any{"facts": 3, "coverage": map[string]any{}, "unavailable": map[string]any{
		"fields": []string{"coverage.denominator", "coverage.pct"}, "note": overviewUnavailableNote}}
	if rendered := renderWorkerGraphOverview(only); strings.Contains(rendered, "unavailable") {
		t.Fatalf("coverage-only gap must not reach the worker: %s", rendered)
	}
	fields := []string{"facts", "coverage.pct"}
	mixed := map[string]any{"coverage": map[string]any{}, "unavailable": map[string]any{"fields": fields, "note": overviewUnavailableNote}}
	rendered := renderWorkerGraphOverview(mixed)
	if !strings.Contains(rendered, `"fields":["facts"]`) || strings.Contains(rendered, "coverage") ||
		!strings.Contains(rendered, overviewUnavailableNote) {
		t.Fatalf("mixed gap must keep only visible fields: %s", rendered)
	}
	if !slices.Equal(fields, []string{"facts", "coverage.pct"}) {
		t.Fatalf("shared field list changed: %v", fields)
	}
}

// 점 없는 `coverage` 이름도 Worker 보기에서는 뺀다. 지금 그 이름을 남기는 조회는 없지만(coverage.* 만 남긴다), 생기면 Worker에게
// 보이지 않는 칸이 빠졌다는 안내가 나가지 않아야 한다(#1185 변이 검사: 이 줄을 빼도 통과하던 방어 줄).
func TestWorkerOverviewDropsBareCoverageGapName(t *testing.T) {
	only := map[string]any{"coverage": map[string]any{}, "unavailable": map[string]any{
		"fields": []string{"coverage"}, "note": overviewUnavailableNote}}
	if rendered := renderWorkerGraphOverview(only); strings.Contains(rendered, "unavailable") || strings.Contains(rendered, "coverage") {
		t.Fatalf("bare coverage gap must not reach the worker: %s", rendered)
	}
	mixed := map[string]any{"coverage": map[string]any{}, "unavailable": map[string]any{
		"fields": []string{"coverage", "facts", "coverage.pct"}, "note": overviewUnavailableNote}}
	rendered := renderWorkerGraphOverview(mixed)
	if !strings.Contains(rendered, `"fields":["facts"]`) || strings.Contains(rendered, "coverage") {
		t.Fatalf("bare coverage name kept for the worker: %s", rendered)
	}
	// 이름이 coverage로 시작만 하는 다른 칸은 Worker에게도 보이는 칸이라 남긴다.
	other := map[string]any{"unavailable": map[string]any{"fields": []string{"coverage_notes", "asset_coverage"}, "note": overviewUnavailableNote}}
	if rendered := renderWorkerGraphOverview(other); !strings.Contains(rendered, `"fields":["coverage_notes","asset_coverage"]`) {
		t.Fatalf("visible field names dropped: %s", rendered)
	}
}

// Worker 보기는 받은 unavailable 맵을 고치지 않고 새로 만든다. 지금은 상황 요약을 부를 때마다 새로 만들어 나눠 쓰는 곳이 없지만,
// 같은 맵을 Planner와 나눠 쓰게 바뀌어도 Planner 쪽 안내가 줄어들지 않아야 한다(#1185 변이 검사: 제자리에서 덮어써도 통과).
func TestWorkerOverviewLeavesGivenUnavailableMapAlone(t *testing.T) {
	shared := map[string]any{"fields": []string{"facts", "coverage.pct"}, "note": overviewUnavailableNote}
	data := map[string]any{"coverage": map[string]any{}, "unavailable": shared}
	if rendered := renderWorkerGraphOverview(data); !strings.Contains(rendered, `"fields":["facts"]`) {
		t.Fatalf("worker view: %s", rendered)
	}
	fields, ok := shared["fields"].([]string)
	if !ok || !slices.Equal(fields, []string{"facts", "coverage.pct"}) || shared["note"] != overviewUnavailableNote || len(shared) != 2 {
		t.Fatalf("given unavailable map changed: %#v", shared)
	}
}

func TestRelatedTaskOverviewMarksUnreadableFieldsPerSource(t *testing.T) {
	closed := closedOverviewDB(t)
	tools := NewToolSet(closed.Exploration(4243), "planner")
	tools.as = closed.Assets()
	related := tools.relatedTaskOverviewsFrom([]db.DirectSourceStore{{
		Task:  db.TaskSource{TaskID: 77, ExplorationID: 4244, Description: "source", Goal: "source goal", Status: "completed"},
		Store: closedExplorationStore(t, 4244),
	}})
	if len(related) != 1 {
		t.Fatalf("related: %#v", related)
	}
	item := related[0]
	if item["source_task_id"] != int64(77) || item["task"] == nil {
		t.Fatalf("source identity must stay: %#v", item)
	}
	for _, key := range []string{
		"goals", "hints", "facts", "findings", "recent_facts", "recent_findings",
		"recent_intent_results", "cold_digests", "node_stats", "asset_scope", "asset_scope_count", "asset_coverage",
	} {
		if v, has := item[key]; has {
			t.Errorf("%s must be omitted when its read failed, got %#v", key, v)
		}
	}
	assertSameFields(t, "related task", unavailableFields(t, item), []string{
		"node_stats", "parents", "yields", "from_intent", "goals", "hints",
		"recent_facts", "recent_findings", "facts", "findings", "recent_intent_results", "cold_digests",
		"asset_scope", "asset_scope_count", "asset_coverage",
	})
}

func TestOverviewGapsAttachOnlyWhenSomethingWasMissed(t *testing.T) {
	out := map[string]any{"facts": 3}
	var clean overviewGaps
	clean.attach(out)
	if _, has := out["unavailable"]; has {
		t.Fatalf("no failed read must leave the overview unchanged: %#v", out)
	}

	gaps := overviewGaps{scope: "test", expID: 1}
	readErr := errors.New("read failed")
	gaps.miss("log only", readErr)
	gaps.attach(out)
	if _, has := out["unavailable"]; has {
		t.Fatalf("a log-only miss must not mark fields: %#v", out)
	}
	gaps.miss("edges", readErr, "parents", "from_intent")
	gaps.miss("intents", readErr, "from_intent")
	gaps.attach(out)
	assertSameFields(t, "dedup", unavailableFields(t, out), []string{"parents", "from_intent"})
}

func TestWorkerOutputTextSeparatesFailedDetailFromEmptyDetail(t *testing.T) {
	const summary = "worker summary"
	if got := workerOutputText("full detail", nil, summary); got != "full detail" {
		t.Fatalf("readable detail: %q", got)
	}
	if got := workerOutputText("", nil, summary); got != summary {
		t.Fatalf("empty detail keeps the bare summary: %q", got)
	}
	failed := workerOutputText("", errors.New("read failed"), summary)
	if failed != workerOutputUnavailablePrefix+summary {
		t.Fatalf("failed detail must be marked: %q", failed)
	}
	if failed == workerOutputText("", nil, summary) {
		t.Fatal("failed detail and empty detail must not read the same")
	}
}

// 접힌 요약은 읽었는데 그 구성원만 못 읽었으면 그 항목에 member_count를 싣지 않는다. 0을 실으면 빈 요약으로 읽힌다
// (#1185 민준 리뷰). 구성원 조회만 실패시키려고 연결 표(exploration_edges)를 다른 트랜잭션이 잠근 동안, 짧은 잠금 대기
// 시간을 둔 연결 하나로 읽는다. 요약 노드(exploration_nodes)는 그대로 읽힌다.
func TestColdDigestsOmitMemberCountWhenMembersUnreadable(t *testing.T) {
	d := testDB(t)
	t.Cleanup(func() { _ = d.Close() })
	task, err := d.CreateTask("digest members unreadable", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })
	store := d.Exploration(task.ExplorationID)
	member, err := store.AddNode(db.KindFact, map[string]any{"summary": "cooled"}, 5, "confirmed", "worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddDigest(map[string]any{"body": "folded facts"}, []int64{member}); err != nil {
		t.Fatal(err)
	}
	dsn, _, err := db.DSN()
	if err != nil {
		t.Fatal(err)
	}
	shortDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = shortDB.Close() })
	shortDB.SetMaxOpenConns(1)
	if _, err := shortDB.Exec(`SET lock_timeout = '200ms'`); err != nil {
		t.Fatal(err)
	}
	short := (&db.DB{DB: shortDB}).Exploration(task.ExplorationID)

	shown, _, err := coldDigestsRecent(short, 10)
	if err != nil || len(shown) != 1 || shown[0]["member_count"] != 1 {
		t.Fatalf("readable digest: %#v err=%v", shown, err)
	}

	lock, err := d.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Rollback()
	if _, err := lock.Exec(`LOCK TABLE exploration_edges IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	shown, _, err = coldDigestsRecent(short, 10)
	if err := lock.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err != nil || len(shown) != 1 || shown[0]["body"] != "folded facts" {
		t.Fatalf("digest with unreadable members must stay listed: %#v err=%v", shown, err)
	}
	if v, has := shown[0]["member_count"]; has {
		t.Fatalf("unreadable members must not be reported as a count: member_count=%#v", v)
	}
}
