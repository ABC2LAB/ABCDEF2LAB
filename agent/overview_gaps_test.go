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
