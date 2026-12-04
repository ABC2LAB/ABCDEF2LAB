package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/llm"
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
	// 근거 확인에는 근거를 만든 의도(I --yields--> fact)와, I가 이어받은 부모를 만든 의도(한 단계)가 넘어간다: 부모 사실 P를
	// 만든 J, 부모 의도 Q. P의 부모를 만든 H(두 단계)와 근거에서 이어진 자식 의도 K는 넘기지 않는다.
	node := func(kind string) int64 {
		state := "done"
		if kind == db.KindFact {
			state = "confirmed"
		}
		id, err := store.AddNode(kind, map[string]any{"summary": "synthetic " + kind}, 5, state, "planner", nil)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	intentI, intentJ, intentQ, intentH, intentK := node(db.KindIntent), node(db.KindIntent), node(db.KindIntent), node(db.KindIntent), node(db.KindIntent)
	parentP, grandG := node(db.KindFact), node(db.KindFact)
	for _, e := range []struct {
		from int64
		rel  string
		to   int64
	}{
		{intentI, db.RelYields, fact}, {parentP, db.RelDerivedFrom, intentI}, {intentJ, db.RelYields, parentP}, {intentQ, db.RelDerivedFrom, intentI},
		{grandG, db.RelDerivedFrom, intentJ}, {intentH, db.RelYields, grandG}, {fact, db.RelDerivedFrom, intentK},
	} {
		if store.Link(e.from, e.rel, e.to) != nil {
			t.Fatal("link")
		}
	}
	wantIntents := []int64{intentI, intentJ, intentQ}
	const refusal = "prove_goal refused for the IDOR goal: synthetic"
	var asked []string
	evidence := ""
	tools := NewToolSet(store, "planner")
	var askedIntents [][]int64
	tools.goalEvidence = func(class string, intents []int64) string {
		asked = append(asked, class)
		askedIntents = append(askedIntents, intents)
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
	// goal_met으로 작업 전체를 끝내는 길도 막는다(#1111 이동찬 P1): IDOR 목표가 열린 채 작업이 끝나지 않는다.
	if result, err := tools.goalMet().Call(context.Background(), json.RawMessage(`{"reason":"all goals met"}`), nil); err != nil || !result.IsError || tools.GoalMet || state(ids[GoalClassIDOR]) != "open" {
		t.Fatalf("goal_met bypassed the IDOR evidence check: %v %+v goal_met=%v", err, result, tools.GoalMet)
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
	for _, got := range askedIntents {
		if fmt.Sprint(got) != fmt.Sprint(wantIntents) {
			t.Fatalf("근거 확인에 넘긴 의도: %v, 기대 %v (H %d, K %d 빼야 함)", askedIntents, wantIntents, intentH, intentK)
		}
	}
	// 근거 확인이 없는 Planner(원본 경로)는 그대로 받는다.
	plain := NewToolSet(store, "planner")
	input, _ := json.Marshal(map[string]any{"goal_id": ids[GoalClassIDOR], "evidence_id": fact})
	if result, err := plain.proveGoal().Call(context.Background(), input, nil); err != nil || result.IsError {
		t.Fatal("원본 prove_goal이 바뀜")
	}
	if result, err := plain.goalMet().Call(context.Background(), json.RawMessage(`{"reason":"done"}`), nil); err != nil || result.IsError || !plain.GoalMet {
		t.Fatal("원본 goal_met이 바뀜")
	}
}

// goalProofOnce는 첫 요청에 prove_goal 하나를 부르고 그 뒤에는 글만 돌려준다.
type goalProofOnce struct {
	mu    sync.Mutex
	input json.RawMessage
	calls int
}

func (p *goalProofOnce) Complete(context.Context, llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	if p.calls == 1 {
		return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.BlockToolUse, ID: "prove-1", Name: "prove_goal", Input: p.input}}}, "tool_use", llm.Usage{InputTokens: 10, OutputTokens: 10}, nil
	}
	return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock("Round finished.")}}, "end_turn", llm.Usage{InputTokens: 10, OutputTokens: 10}, nil
}
func (*goalProofOnce) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		yield(llm.StreamEvent{}, errors.New("non-streaming fixture"))
	}
}

// 실제 진단 Planner(Plan)가 문맥의 근거 확인을 prove_goal에 쓴다. 확인 함수가 없는 진단 Planner 문맥도 IDOR 목표를 받지 않는다.
func TestPlannerProveGoalUsesContextEvidence(t *testing.T) {
	dsn := os.Getenv("ARTEX_PG_DSN")
	if dsn == "" {
		t.Skip("synthetic PostgreSQL not configured")
	}
	pg, err := db.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Close()
	for _, withCheck := range []bool{true, false} {
		task, err := pg.CreateTask("idor goal evidence planner", "synthetic only", nil, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_, _ = pg.Exec("DELETE FROM tasks WHERE id=$1", task.ID)
			_, _ = pg.Exec("DELETE FROM explorations WHERE id=$1", task.ExplorationID)
		})
		store := pg.Exploration(task.ExplorationID)
		DecomposeWithFixedGoals(context.Background(), nil, "", "synthetic task goal", "", nil, store, task.ID, false, 0, nil, []GoalSpec{{VulnClass: GoalClassIDOR, Text: "Test IDOR with the test accounts."}})
		nodes, _ := store.ListByKind(db.KindGoal, 10)
		if len(nodes) != 1 {
			t.Fatal("goal not stored")
		}
		fact, err := store.AddNode(db.KindFact, map[string]any{"summary": "Book list returned for one account"}, 5, "confirmed", "worker", nil)
		if err != nil {
			t.Fatal(err)
		}
		input, _ := json.Marshal(map[string]any{"goal_id": nodes[0].ID, "evidence_id": fact, "reason": "IDOR tested"})
		provider := &goalProofOnce{input: input}
		planner := NewPlanner(provider, "owned-probe", t.TempDir(), nil, 8192, 4)
		planner.SetNonStreaming(func() bool { return true })
		ctx := WithE2HTTPPlanning(t.Context())
		var asked []string
		if withCheck {
			ctx = WithE2HTTPGoalEvidence(ctx, func(class string, _ []int64) string {
				asked = append(asked, class)
				return "prove_goal refused for the IDOR goal: synthetic"
			})
		}
		met, _, err := planner.Plan(ctx, task.ID, nil, store, "synthetic task goal", nil, nil)
		if err != nil || provider.calls < 2 {
			t.Fatalf("planner round not run: %v calls=%d", err, provider.calls)
		}
		goal, _ := store.GetNode(nodes[0].ID)
		if met || goal.State != "open" {
			t.Fatalf("withCheck=%v: IDOR goal met without recorded evidence", withCheck)
		}
		if withCheck && strings.Join(asked, ",") != GoalClassIDOR {
			t.Fatalf("context check not asked: %v", asked)
		}
	}
}
