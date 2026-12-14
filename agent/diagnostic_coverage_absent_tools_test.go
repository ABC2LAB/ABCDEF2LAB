package agent

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/Autumn-27/artex/db"
)

// 부재 경로를 빼는 판정이 Planner 상황 수치와 미시험 자산 목록까지 이어지는지 본다.
func TestCoverageAbsentRoutesPlannerToolCountsPostgres(t *testing.T) {
	pg := coveragePG(t)
	task, err := pg.CreateTask("absent route tool counts", "synthetic only", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	assets := pg.Assets()
	domain := fmt.Sprintf("absent-tools-%d.invalid", task.ID)
	_, err = assets.AddAgentScope(task.ID, "root_domain", domain, "test", "agent")
	if err != nil {
		t.Fatal(err)
	}
	rootID, err := assets.UpsertRootDomain(db.UpsertRootDomainReq{Domain: domain})
	if err != nil {
		t.Fatal(err)
	}
	ids := []int64{rootID}
	for _, path := range []string{"/api/guess", "/api/live"} {
		id, err := assets.UpsertEndpoint(db.UpsertEndpointReq{URL: "http://" + domain + path, Method: "GET", TaskID: task.ID})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	t.Cleanup(func() {
		_ = pg.DeleteTask(task.ID)
		_, _ = assets.DeleteByIDs(ids)
		_, _ = pg.Exec("DELETE FROM explorations WHERE id=$1", task.ExplorationID)
	})

	tools := NewToolSet(pg.Exploration(task.ExplorationID), "planner")
	tools.as = assets
	tools.taskID = task.ID
	counts := func(status int) (int, int) {
		t.Helper()
		ctx := WithE2HTTPSentRequests(WithE2HTTPPlanning(t.Context()), func() ([]E2HTTPSentRequest, bool) {
			return []E2HTTPSentRequest{{Method: "GET", Path: "/api/guess", Status: status, Account: "tester"}}, true
		})
		overview := tools.graphOverviewData(ctx)
		coverage, ok := overview["coverage"].(map[string]any)
		if !ok {
			t.Fatalf("Planner coverage missing: %+v", overview)
		}
		denominator, ok := coverage["denominator"].(int)
		if !ok {
			t.Fatalf("Planner coverage.denominator missing: %+v", coverage)
		}
		result, err := tools.listUntestedAssets().Call(ctx, json.RawMessage(`{"type":"endpoint","page":1,"page_size":10}`), nil)
		if err != nil || result.IsError {
			t.Fatalf("list_untested_assets: %v %+v", err, result)
		}
		var listed struct {
			Total int `json:"total"`
		}
		if err := json.Unmarshal([]byte(result.Flatten()), &listed); err != nil {
			t.Fatalf("list_untested_assets decode: %v raw=%s", err, result.Flatten())
		}
		return denominator, listed.Total
	}
	presentDenominator, presentTotal := counts(200)
	absentDenominator, absentTotal := counts(404)
	if presentDenominator != absentDenominator+1 || presentTotal != 2 || absentTotal != 1 {
		t.Fatalf("absent route not excluded from both tools: present=%d/%d absent=%d/%d",
			presentDenominator, presentTotal, absentDenominator, absentTotal)
	}
	// 이 회차 송신 기록을 못 읽으면 부재 경로를 추측하지 않는다: 목록은 오류로 돌려주고 상황 수치는 비운다.
	unreadable := WithE2HTTPSentRequests(WithE2HTTPPlanning(t.Context()), func() ([]E2HTTPSentRequest, bool) { return nil, false })
	if result, err := tools.listUntestedAssets().Call(unreadable, json.RawMessage(`{"type":"endpoint","page":1,"page_size":10}`), nil); err != nil || !result.IsError {
		t.Fatalf("list_untested_assets counted without request records: %v %+v", err, result)
	}
	if coverage, _ := tools.graphOverviewData(unreadable)["coverage"].(map[string]any); coverage["denominator"] != nil {
		t.Fatalf("Planner coverage counted without request records: %+v", coverage)
	}
}
