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

// 진단 Planner의 prove_goal은 IDOR 목표에 실행 기록 근거를 묻는다(사용자 결정 2026-12-03). 근거가 없으면 목표를 met으로 바꾸지
// 않고 증명 연결도 남기지 않으며 거절 사유를 모델에 돌려준다. 다른 유형 목표와 근거 확인이 없는 Planner(원본)는 그대로다.
func TestProveGoalAsksRecordedEvidenceForIDOR(t *testing.T) {
	dsn := os.Getenv("ARTEX_PG_DSN")
	if dsn == "" {
		t.Skip("synthetic PostgreSQL not configured")
	}
	pg, err := db.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Close()
	task, err := pg.CreateTask("idor goal evidence", "synthetic only", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pg.Exec("DELETE FROM tasks WHERE id=$1", task.ID)
		_, _ = pg.Exec("DELETE FROM explorations WHERE id=$1", task.ExplorationID)
	})
	store := pg.Exploration(task.ExplorationID)
	goals := DecomposeWithFixedGoals(context.Background(), nil, "", "synthetic task goal", "", nil, store, task.ID, false, 0, nil, []GoalSpec{
		{VulnClass: GoalClassIDOR, Text: "Test IDOR with the test accounts."},
		{Text: "Test other web vulnerability types."},
	})
	if len(goals) != 2 {
		t.Fatalf("fixed goals stored %d", len(goals))
	}
	ids := map[string]int64{}
	nodes, _ := store.ListByKind(db.KindGoal, 10)
	for _, n := range nodes {
		ids[goalVulnClass(n.Payload)] = n.ID
	}
	fact, err := store.AddNode(db.KindFact, map[string]any{"summary": "Book list returned for one account"}, 5, "confirmed", "worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	const refusal = "prove_goal refused for the IDOR goal: synthetic"
	var asked []string
	evidence := ""
	tools := NewToolSet(store, "planner")
	tools.goalEvidence = func(class string) string {
		asked = append(asked, class)
		if class == GoalClassIDOR && evidence == "" {
			return refusal
		}
		return ""
	}
	prove := func(goal int64) (bool, string) {
		input, _ := json.Marshal(map[string]any{"goal_id": goal, "evidence_id": fact, "reason": "IDOR tested"})
		result, err := tools.proveGoal().Call(context.Background(), input, nil)
		if err != nil {
			t.Fatal(err)
		}
		return result.IsError, fmt.Sprint(result.Content)
	}
	state := func(goal int64) string {
		n, err := store.GetNode(goal)
		if err != nil {
			t.Fatal(err)
		}
		return n.State
	}
	if isErr, text := prove(ids[GoalClassIDOR]); !isErr || !strings.Contains(text, refusal) || state(ids[GoalClassIDOR]) != "open" {
		t.Fatalf("근거 없는 IDOR 목표 증명이 통과함: %v %s %s", isErr, text, state(ids[GoalClassIDOR]))
	}
	edges, err := store.EdgesTouching([]int64{fact})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range edges {
		if e.Rel == db.RelProves {
			t.Fatal("거절한 증명의 연결이 남음")
		}
	}
	if isErr, _ := prove(ids[""]); isErr || state(ids[""]) != "met" || tools.GoalMet {
		t.Fatal("다른 유형 목표 증명이 막히거나 IDOR이 열린 채 작업이 끝남")
	}
	evidence = "recorded"
	if isErr, text := prove(ids[GoalClassIDOR]); isErr || state(ids[GoalClassIDOR]) != "met" || !tools.GoalMet {
		t.Fatalf("근거가 있는 IDOR 목표 증명이 막힘: %s", text)
	}
	if strings.Join(asked, ",") != "IDOR,,IDOR" {
		t.Fatalf("근거 확인에 넘긴 유형: %v", asked)
	}
	// 근거 확인이 없는 Planner(원본 경로)는 그대로 받는다.
	plain := NewToolSet(store, "planner")
	input, _ := json.Marshal(map[string]any{"goal_id": ids[GoalClassIDOR], "evidence_id": fact})
	if result, err := plain.proveGoal().Call(context.Background(), input, nil); err != nil || result.IsError {
		t.Fatal("원본 prove_goal이 바뀜")
	}
}
