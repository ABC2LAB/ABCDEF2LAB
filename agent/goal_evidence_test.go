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
			ctx = WithE2HTTPGoalEvidence(ctx, func(class string) string {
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

// 프로그램이 이룰 수 없다고 닫은 목표(abandoned)는 prove_goal로 다시 열지 않고, 남은 목표가 모두 met 또는 abandoned가 되면
// 작업을 끝낸다(계약 model-login-attempts §5-1). 모두 met일 때의 원본 동작은 그대로다.
func TestProveGoalSettlesWithAbandonedGoals(t *testing.T) {
	dsn := os.Getenv("ARTEX_PG_DSN")
	if dsn == "" {
		t.Skip("synthetic PostgreSQL not configured")
	}
	pg, err := db.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Close()
	task, err := pg.CreateTask("abandoned goal settle", "synthetic only", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pg.Exec("DELETE FROM tasks WHERE id=$1", task.ID)
		_, _ = pg.Exec("DELETE FROM explorations WHERE id=$1", task.ExplorationID)
	})
	store := pg.Exploration(task.ExplorationID)
	DecomposeWithFixedGoals(context.Background(), nil, "", "synthetic task goal", "", nil, store, task.ID, false, 0, nil, []GoalSpec{
		{VulnClass: GoalClassIDOR, Text: "Test IDOR."}, {VulnClass: GoalClassAccessControl, Text: "Test access control."}, {Text: "Test other types."}})
	ids := map[string]int64{}
	nodes, _ := store.ListByKind(db.KindGoal, 10)
	for _, n := range nodes {
		ids[goalVulnClass(n.Payload)] = n.ID
	}
	fact, err := store.AddNode(db.KindFact, map[string]any{"summary": "synthetic"}, 5, "confirmed", "worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	tools := NewToolSet(store, "planner")
	prove := func(goal int64) (bool, string) {
		input, _ := json.Marshal(map[string]any{"goal_id": goal, "evidence_id": fact, "reason": "tested"})
		result, err := tools.proveGoal().Call(context.Background(), input, nil)
		if err != nil {
			t.Fatal(err)
		}
		return result.IsError, fmt.Sprint(result.Content)
	}
	if won, err := store.AbandonOpenGoal(ids[GoalClassIDOR], "test_accounts_unavailable"); err != nil || !won {
		t.Fatalf("IDOR 목표를 닫지 못함 %v %v", won, err)
	}
	if won, _ := store.AbandonOpenGoal(ids[GoalClassIDOR], "test_accounts_unavailable"); won {
		t.Fatal("닫힌 목표를 다시 닫음")
	}
	if isErr, text := prove(ids[GoalClassIDOR]); !isErr || !strings.Contains(text, "closed as unresolved") {
		t.Fatalf("미결 목표를 증명함: %v %s", isErr, text)
	}
	if n, _ := store.GetNode(ids[GoalClassIDOR]); n.State != db.GoalStateAbandoned || n.BlockedReason != "test_accounts_unavailable" {
		t.Fatalf("미결 목표가 바뀜: %s %q", n.State, n.BlockedReason)
	}
	if isErr, _ := prove(ids[""]); isErr || tools.GoalMet {
		t.Fatalf("열린 목표가 남았는데 끝냄 (오류 %v, GoalMet %v)", isErr, tools.GoalMet)
	}
	if isErr, text := prove(ids[GoalClassAccessControl]); isErr || !tools.GoalMet || !strings.Contains(text, "met or was closed as unresolved") || !strings.Contains(tools.Reason, "미결 1") {
		t.Fatalf("목표가 모두 결론인데 끝내지 않음: %v %v %s / %s", isErr, tools.GoalMet, text, tools.Reason)
	}
	// 달성한 목표는 abandoned로 덮지 않는다.
	if won, _ := store.AbandonOpenGoal(ids[""], "test_accounts_unavailable"); won {
		t.Fatal("달성한 목표를 미결로 덮음")
	}
}
