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

// 목표 확인은 분모를 읽기 직전에 고른 탐색 끝점을 채운다. 다 채우지 못하면 확인하지 못한 거절(inventory_incomplete)이고, 같은
// 거절이 이어지면 §5대로 확인 불가 미결로 닫힌다(거짓 met 없음). 다 채웠으면 원래 확인이다(작업 68).
func TestCoverageGoalCheckFillsInventoryFirst(t *testing.T) {
	withoutCoverageProvenance(t)
	full := coverageRecord{Version: coverageRecordVersion, Entries: []coverageEntry{
		{AssetIDs: []int64{11}, Tried: []string{"injection"}, NotApplicable: allKindsExcept("injection")},
		{AssetIDs: []int64{12}, Tried: []string{"user_enumeration"}, NotApplicable: allKindsExcept("user_enumeration")},
		{AssetIDs: []int64{13}, NotApplicable: allKindsExcept()},
	}}
	sent := sentRequests(E2HTTPSentRequest{Method: "GET", Path: "/api/items/7"}, E2HTTPSentRequest{Method: "POST", Path: "/api/login"})
	base := &fakeCoverageStore{endpoints: coverageTestEndpoints(), facts: []*db.Node{coverageFact(t, full)}}
	if v := coverageGoalCheck(base, 7, sent); v.refusal != "" {
		t.Fatalf("fixture must be accepted without the inventory hook: %s", v.refusal)
	}

	calls := 0
	complete := false
	store := withCoverageInventory(base, func() bool { calls++; return complete })
	var streaks coverageRefusalStreaks
	var d coverageGoalDecision
	for i := 1; i <= coverageRefusalRepeatLimit; i++ {
		v := coverageGoalCheck(store, 7, sent)
		if !v.unavailable || v.cause != "inventory_incomplete" || !strings.Contains(v.refusal, "could not be added to its endpoint assets") {
			t.Fatalf("incomplete inventory must refuse as unchecked: %+v", v)
		}
		d = decideCoverageGoal(&streaks, 99, v)
	}
	if calls != coverageRefusalRepeatLimit || d.unresolved != GoalUnresolvedCoverageUnavailable || d.gaps == nil || d.gaps.Cause != "inventory_incomplete" {
		t.Fatalf("repeated incomplete inventory: calls=%d decision=%+v", calls, d)
	}

	complete = true
	if v := coverageGoalCheck(store, 7, sent); v.refusal != "" || calls != coverageRefusalRepeatLimit+1 {
		t.Fatalf("filled inventory must fall through to the normal check: %+v calls=%d", v, calls)
	}

	// record_coverage의 자산 확인은 채우기를 거치지 않는다: 감싸지 않은 저장소를 그대로 쓴다.
	if withCoverageInventory(base, nil) != coverageStore(base) || withCoverageInventory(nil, func() bool { return false }) != nil {
		t.Fatal("wrapper must be skipped without a store or a hook")
	}
}

// 실제 진단 Planner(Plan)의 prove_goal이 문맥의 채우기 함수를 분모 읽기 전에 부른다. 채우기가 실패하면 받지 않고, 채우기가
// 새 endpoint 자산을 올리면 그 자산이 분모에 들어가 기록이 없으니 받지 않는다. 채울 것이 없으면 받는다.
func TestPlannerProveGoalFillsCoverageInventory(t *testing.T) {
	dsn := os.Getenv("ARTEX_PG_DSN")
	if dsn == "" {
		t.Skip("synthetic PostgreSQL not configured")
	}
	pg, err := db.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Close()
	for _, mode := range []string{"incomplete", "adds_endpoint", "nothing_to_add"} {
		task, err := pg.CreateTask("coverage inventory planner", "synthetic only", nil, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_, _ = pg.Exec("DELETE FROM tasks WHERE id=$1", task.ID)
			_, _ = pg.Exec("DELETE FROM explorations WHERE id=$1", task.ExplorationID)
		})
		store := pg.Exploration(task.ExplorationID)
		DecomposeWithFixedGoals(context.Background(), nil, "", "synthetic task goal", "", nil, store, task.ID, false, 0, nil, []GoalSpec{{VulnClass: GoalClassOtherTypes, Text: "Test other web vulnerability types."}})
		nodes, _ := store.ListByKind(db.KindGoal, 10)
		if len(nodes) != 1 {
			t.Fatal("goal not stored")
		}
		fact, err := store.AddNode(db.KindFact, map[string]any{"summary": "other types tested"}, 5, "confirmed", "worker", nil)
		if err != nil {
			t.Fatal(err)
		}
		input, _ := json.Marshal(map[string]any{"goal_id": nodes[0].ID, "evidence_id": fact, "reason": "tested"})
		provider := &goalProofOnce{input: input}
		planner := NewPlanner(provider, "owned-probe", t.TempDir(), nil, 8192, 4)
		planner.SetNonStreaming(func() bool { return true })
		assets := pg.Assets()
		calls := 0
		ensure := func() bool {
			calls++
			switch mode {
			case "incomplete":
				return false
			case "adds_endpoint":
				url := fmt.Sprintf("http://inventory-%d.invalid/api/coupon", task.ID)
				id, err := assets.UpsertEndpoint(db.UpsertEndpointReq{URL: url, Method: "POST", TaskID: task.ID})
				if err != nil || assets.AddAutoScope(task.ID, "endpoint", "", url, "") != nil {
					t.Errorf("synthetic inventory fill failed: %v", err)
					return false
				}
				t.Cleanup(func() { _, _ = assets.DeleteByIDs([]int64{id}) })
			}
			return true
		}
		ctx := WithE2HTTPSentRequests(WithE2HTTPGoalEvidence(WithE2HTTPPlanning(t.Context()), func(string) string { return "" }), func() ([]E2HTTPSentRequest, bool) { return nil, true })
		ctx = WithE2HTTPCoverageInventory(ctx, ensure)
		met, _, err := planner.Plan(ctx, task.ID, assets, store, "synthetic task goal", nil, nil)
		if err != nil || provider.calls < 2 {
			t.Fatalf("%s: planner round not run: %v calls=%d", mode, err, provider.calls)
		}
		goal, _ := store.GetNode(nodes[0].ID)
		accepted := met && goal.State == "met"
		if calls != 1 || accepted != (mode == "nothing_to_add") {
			t.Fatalf("%s: inventory calls=%d met=%v state=%s", mode, calls, met, goal.State)
		}
	}
}
