package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
)

// 12/2 VAmPI 회차 모양: 처음 찾기 의도 하나가 끝나 사실 하나(미인증 노출)가 남은 뒤 Plan 상한이 걸렸다. 그때 목표가 모델이
// 다시 쓴 약한 목표 하나라 그 사실 하나로 증명되고 작업이 끝났다. 고정 목표(IDOR·접근통제·그 밖의 유형)에서는 같은 사실로
// 한 목표를 증명해도 인가 목표가 열려 있어 작업이 끝나지 않고, Plan 상한 마무리 지시도 prove_goal을 권하지 않는다.
func TestFixedGoalsKeepAuthorizationOpenAfterFirstDiscovery(t *testing.T) {
	dsn := os.Getenv("ARTEX_PG_DSN")
	if dsn == "" {
		t.Skip("synthetic PostgreSQL not configured")
	}
	pg, err := db.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Close()

	// round는 처음 찾기 의도 하나 끝의 상태를 만든다: 의도 하나(done)와 그 결과 사실 하나.
	round := func(t *testing.T, goals []GoalSpec) (*db.ExplorationStore, int64) {
		task, err := pg.CreateTask("fixed goals vampi shape", "synthetic only", nil, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_, _ = pg.Exec("DELETE FROM tasks WHERE id=$1", task.ID)
			_, _ = pg.Exec("DELETE FROM explorations WHERE id=$1", task.ExplorationID)
		})
		store := pg.Exploration(task.ExplorationID)
		if got := DecomposeWithFixedGoals(context.Background(), nil, "", "synthetic task goal", "", nil, store, task.ID, false, 0, nil, goals); len(got) != len(goals) {
			t.Fatalf("fixed goals stored %d of %d", len(got), len(goals))
		}
		intent, err := store.AddIntent(map[string]any{"summary": "Initial discovery of the approved target"}, 5, nil, "planner")
		if err != nil || store.SetNodeState(intent, "done") != nil {
			t.Fatal("first discovery intent not recorded")
		}
		fact, err := store.AddNode(db.KindFact, map[string]any{"summary": "Debug endpoint lists all users without authentication", "from_intent": intent}, 5, "confirmed", "worker", nil)
		if err != nil {
			t.Fatal(err)
		}
		return store, fact
	}
	prove := func(t *testing.T, tools *ToolSet, goal, fact int64) string {
		input, _ := json.Marshal(map[string]any{"goal_id": goal, "evidence_id": fact, "reason": "candidate reported with request evidence"})
		result, err := tools.proveGoal().Call(context.Background(), input, nil)
		if err != nil || result.IsError {
			t.Fatalf("prove_goal failed: %v", err)
		}
		return fmt.Sprint(result.Content)
	}
	goalIDs := func(t *testing.T, store *db.ExplorationStore) map[string]int64 {
		nodes, err := store.ListByKind(db.KindGoal, 10)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]int64{}
		for _, n := range nodes {
			var p struct {
				VulnClass string `json:"vulnclass"`
			}
			_ = json.Unmarshal(n.Payload, &p)
			out[p.VulnClass] = n.ID
		}
		return out
	}

	t.Run("fixed", func(t *testing.T) {
		store, fact := round(t, []GoalSpec{
			{VulnClass: "IDOR", Text: "Test IDOR with the test accounts (labels: a, b). IDOR is tested when the same object is requested with each test account's session and the responses are compared."},
			{VulnClass: "Broken Access Control", Text: "Test broken access control with a session that lacks the role and with no session."},
			{Text: "Test other web vulnerability types, and back each potential vulnerability with actual request evidence."},
		})
		ids := goalIDs(t, store)
		tools := NewToolSet(store, "planner")
		text := prove(t, tools, ids[""], fact)
		if tools.GoalMet || strings.Contains(text, "all goals") {
			t.Fatalf("task completed on the first discovery fact: %s", text)
		}
		for _, class := range []string{"IDOR", "Broken Access Control"} {
			node, err := store.GetNode(ids[class])
			if err != nil || node.State != "open" {
				t.Fatalf("%s goal not open after first discovery", class)
			}
		}
	})

	// 대조: 모델이 다시 쓴 약한 목표 하나(12/2 회차)였으면 같은 사실 하나로 작업이 끝났다.
	t.Run("rewritten-single", func(t *testing.T) {
		store, fact := round(t, []GoalSpec{{Text: "Report each potential vulnerability as an unconfirmed review candidate with actual request evidence."}})
		tools := NewToolSet(store, "planner")
		prove(t, tools, goalIDs(t, store)[""], fact)
		if !tools.GoalMet {
			t.Fatal("contrast case: single rewritten goal did not complete the task")
		}
	})

	// Plan 상한 마무리(라운드만 끝)는 prove_goal을 권하지 않는다. 작업 종료 마무리는 그대로 판정을 맡는다.
	if strings.Contains(e2HTTPPlannerRoundWrapUpPrompt, "prove_goal") || !strings.Contains(plannerTaskTimeoutDefault, "prove_goal") {
		t.Fatal("round wrap-up still recommends prove_goal or task wrap-up lost it")
	}
}
