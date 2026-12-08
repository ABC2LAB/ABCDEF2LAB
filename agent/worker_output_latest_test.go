package agent

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/Autumn-27/artex/db"
)

// Planner 완료 알림(workerOutput)과 get_worker_output이 같은 작업에서 같은 결론을 읽는지 본다.
// 둘이 다른 행을 고르면 Planner와 사람이 같은 작업을 다르게 읽는다.
func TestWorkerOutputPathsAgreeOnLatestConclusion(t *testing.T) {
	d := testDB(t)
	defer d.Close()
	task, err := d.CreateTask("latest worker output", "read the latest conclusion", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })
	store := d.Exploration(task.ExplorationID)
	tools := NewToolSet(store, "planner")
	tools.SetTaskID(task.ID)

	newIntent := func(summary string) int64 {
		t.Helper()
		id, err := store.AddIntent(map[string]any{"summary": summary}, 1, nil, "planner")
		if err != nil {
			t.Fatal(err)
		}
		if err := store.SetIntentState(id, "done"); err != nil {
			t.Fatal(err)
		}
		return id
	}
	appendStep := func(intent int64, kind, text string) {
		t.Helper()
		if _, err := store.AppendActivity(db.Activity{NodeID: &intent, Worker: "worker", Kind: kind, Summary: text, Detail: text}); err != nil {
			t.Fatal(err)
		}
	}
	toolOutput := func(intent int64) string {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"intent_id": intent})
		res, err := tools.getWorkerOutput().Call(t.Context(), raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]any
		if json.Unmarshal([]byte(res.Flatten()), &out) != nil {
			return res.Flatten() // "no output yet"은 일반 글로 온다.
		}
		text, _ := out["final_text"].(string)
		return text
	}

	// result 없이 중간 text만 여러 개면 마지막 text가 결론이다(예전 workerOutput은 첫 text를 골랐다).
	noResult := newIntent("no result")
	appendStep(noResult, "text", "check started")
	appendStep(noResult, "tool_result", "probe output")
	appendStep(noResult, "text", "stopped: not enough data")

	// 오래 돈 작업: 최신 result가 오래된 순 1000행 밖에 있다(예전 두 경로 모두 앞의 result를 골랐다).
	longRun := newIntent("long run")
	appendStep(longRun, "result", "early conclusion")
	for i := 0; i < 1001; i++ {
		appendStep(longRun, "tool_result", fmt.Sprintf("step %d", i))
	}
	appendStep(longRun, "text", "wrapping up")
	appendStep(longRun, "result", "final conclusion")

	// result 뒤에 text가 더 와도 결론은 최신 result다(result가 text보다 앞선다).
	trailingText := newIntent("trailing text")
	appendStep(trailingText, "result", "the conclusion")
	appendStep(trailingText, "text", "trailing chatter")

	// result·text가 없으면 두 경로 모두 "출력 없음"이다.
	silent := newIntent("silent")
	appendStep(silent, "tool_result", "probe output")

	for _, tc := range []struct {
		name         string
		intent       int64
		wantPlanner  string
		wantToolText string
	}{
		{"no result", noResult, "stopped: not enough data", "stopped: not enough data"},
		{"long run", longRun, "final conclusion", "final conclusion"},
		{"trailing text", trailingText, "the conclusion", "the conclusion"},
		{"silent", silent, "(this work has no output record yet)", "(this work has no output yet)"},
	} {
		if got := workerOutput(store, tc.intent); got != tc.wantPlanner {
			t.Errorf("%s: planner trigger output = %q, want %q", tc.name, got, tc.wantPlanner)
		}
		if got := toolOutput(tc.intent); got != tc.wantToolText {
			t.Errorf("%s: get_worker_output = %q, want %q", tc.name, got, tc.wantToolText)
		}
	}
}

// Planner 완료 알림은 출력 조회가 실패하면 "출력 없음"이 아니라 조회 실패로 적는다. 둘이 같은 글이면 조회에 실패한 작업이
// 아무것도 남기지 않은 작업으로 읽힌다(#1186 민준 리뷰, #1185와 같은 닫힌 DB).
func TestWorkerOutputReportsReadFailureNotMissingOutput(t *testing.T) {
	if got := workerOutput(closedExplorationStore(t, 4245), 1); got != "(failed to fetch output)" {
		t.Fatalf("read failure reported as %q", got)
	}
}
