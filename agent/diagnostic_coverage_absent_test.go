package agent

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
)

func TestCoverageWithoutAbsentRoutes(t *testing.T) {
	base := E2HTTPSentRequest{Method: "GET", Path: "/api/guess", Status: 404, Account: "tester"}
	tests := []struct {
		name     string
		path     string
		requests []E2HTTPSentRequest
		absent   bool
	}{
		{"account 404", "/api/guess", []E2HTTPSentRequest{base}, true},
		{"account 410", "/api/guess", []E2HTTPSentRequest{{Method: "GET", Path: "/api/guess", Status: 410, Account: "tester"}}, true},
		{"anonymous plus account", "/api/guess", []E2HTTPSentRequest{{Method: "GET", Path: "/api/guess", Status: 404}, base}, true},
		{"404 then 200", "/api/guess", []E2HTTPSentRequest{base, {Method: "GET", Path: "/api/guess", Status: 200, Account: "tester"}}, false},
		{"404 then unknown", "/api/guess", []E2HTTPSentRequest{base, {Method: "GET", Path: "/api/guess", Account: "tester"}}, false},
		{"anonymous only", "/api/guess", []E2HTTPSentRequest{{Method: "GET", Path: "/api/guess", Status: 404}}, false},
		{"no requests", "/api/guess", nil, false},
		{"other method", "/api/guess", []E2HTTPSentRequest{{Method: "POST", Path: "/api/guess", Status: 404, Account: "tester"}}, false},
		{"object number", "/api/items/42", []E2HTTPSentRequest{{Method: "GET", Path: "/api/items/42", Status: 404, Account: "tester"}}, false},
		{"object UUID", "/api/items/123e4567-e89b-12d3-a456-426614174000", []E2HTTPSentRequest{{Method: "GET", Path: "/api/items/123e4567-e89b-12d3-a456-426614174000", Status: 404, Account: "tester"}}, false},
		{"template", "/api/items/%7Bid%7D", []E2HTTPSentRequest{{Method: "GET", Path: "/api/items/42", Status: 404, Account: "tester"}}, false},
		{"colon template", "/api/items/:id", []E2HTTPSentRequest{{Method: "GET", Path: "/api/items/42", Status: 404, Account: "tester"}}, false},
		// 틀 글자를 그대로 보낸 404도 그 자산의 실제 객체 경로가 없다는 근거가 아니다.
		{"template sent literally", "/api/items/%7Bid%7D", []E2HTTPSentRequest{{Method: "GET", Path: "/api/items/%7Bid%7D", Status: 404, Account: "tester"}}, false},
		{"colon template sent literally", "/api/items/:id", []E2HTTPSentRequest{{Method: "GET", Path: "/api/items/:id", Status: 404, Account: "tester"}}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ep := db.EndpointAsset{ID: 21, URL: "http://target.invalid" + tt.path, Method: "GET"}
			kept, absent := coverageWithoutAbsentRoutes([]db.EndpointAsset{ep}, tt.requests)
			if got := len(absent) == 1; got != tt.absent || len(kept)+len(absent) != 1 {
				t.Fatalf("kept=%v absent=%v", kept, absent)
			}
		})
	}
}

func TestCoverageAbsentRoutesGoalAndOtherFilters(t *testing.T) {
	withoutCoverageProvenance(t)
	endpoints := []db.EndpointAsset{
		{ID: 21, URL: "http://target.invalid/api/guess", Method: "GET"},
		{ID: 22, URL: "http://target.invalid/api/live", Method: "GET"},
		{ID: 23, URL: "http://target.invalid/api/blocked", Method: "PUT"},
		{ID: 24, URL: "http://target.invalid/api/other", Method: "DELETE"},
	}
	store := &fakeCoverageStore{endpoints: endpoints}
	requests := []E2HTTPSentRequest{{Method: "GET", Path: "/api/guess", Status: 404, Account: "tester"}}
	sent := func() ([]E2HTTPSentRequest, bool) { return requests, true }
	excluded := func() []string { return []string{"/api/blocked"} }
	methods := func() []string { return []string{"GET", "PUT"} }
	ids, absentCount := coverageExcludedIDs(endpoints, requests, excluded, methods)
	if !slices.Equal(ids, []int64{21, 23, 24}) || absentCount != 1 {
		t.Fatalf("Planner/list_untested_assets exclusion ids=%v absent=%d", ids, absentCount)
	}
	v := coverageGoalCheckReach(store, 7, sent, excluded, methods)
	for _, want := range []string{
		"1 of 1 endpoint assets", "asset 22 GET /api/live",
		fmt.Sprintf(coverageAbsentRoutesNote, 1),
		"Operator-excluded endpoint assets not counted: 1",
		"not counted: 1; they need no coverage record",
	} {
		if !strings.Contains(v.refusal, want) {
			t.Fatalf("refusal lacks %q: %s", want, v.refusal)
		}
	}
	if len(v.uncovered) != 1 || v.uncovered[0].asset.ID != 22 {
		t.Fatalf("uncovered=%+v", v.uncovered)
	}
	// 나중에 정상 응답이 생기면 부재 경로도 다시 장부와 하한의 입력이 된다.
	requests = append(requests, E2HTTPSentRequest{Method: "GET", Path: "/api/guess", Status: 200, Account: "tester"})
	ids, absentCount = coverageExcludedIDs(endpoints, requests, excluded, methods)
	if !slices.Equal(ids, []int64{23, 24}) || absentCount != 0 {
		t.Fatalf("restored Planner/list_untested_assets ids=%v absent=%d", ids, absentCount)
	}
	v = coverageGoalCheckReach(store, 7, sent, excluded, methods)
	if !strings.Contains(v.refusal, "2 of 2 endpoint assets") || strings.Contains(v.refusal, "absent routes") {
		t.Fatalf("restored denominator: %s", v.refusal)
	}
}

func TestCoverageAbsentOnlyCanCloseGoalButOtherRequestCannot(t *testing.T) {
	withoutCoverageProvenance(t)
	store := &fakeCoverageStore{endpoints: []db.EndpointAsset{{ID: 21, URL: "http://target.invalid/api/guess", Method: "GET"}}}
	requests := []E2HTTPSentRequest{{Method: "GET", Path: "/api/guess", Status: 410, Account: "tester"}}
	sent := func() ([]E2HTTPSentRequest, bool) { return requests, true }
	if v := coverageGoalCheck(store, 7, sent); v.refusal != "" {
		t.Fatalf("absent-only goal refused: %s", v.refusal)
	}
	requests = append(requests, E2HTTPSentRequest{Method: "GET", Path: "/api/unregistered", Status: 200, Account: "tester"})
	v := coverageGoalCheck(store, 7, sent)
	if !strings.Contains(v.refusal, "GET /api/unregistered") || strings.Contains(v.refusal, "GET /api/guess;") || !strings.Contains(v.refusal, fmt.Sprintf(coverageAbsentRoutesNote, 1)) {
		t.Fatalf("unregistered refusal: %s", v.refusal)
	}
}

func TestRecordCoverageAbsentRoutesCountAndNotice(t *testing.T) {
	withoutCoverageProvenance(t)
	store := &fakeCoverageStore{endpoints: []db.EndpointAsset{
		{ID: 21, URL: "http://target.invalid/api/guess", Method: "GET"},
		{ID: 22, URL: "http://target.invalid/api/live", Method: "GET"},
		{ID: 23, URL: "http://target.invalid/api/blocked", Method: "PUT"},
	}}
	requests := []E2HTTPSentRequest{{Method: "GET", Path: "/api/guess", Status: 404, Account: "tester"}}
	sent := func() ([]E2HTTPSentRequest, bool) { return requests, true }
	tool := newCoverageTool(store, 7, 0, "planner", sent, coverageToolScope{
		excluded: func() []string { return []string{"/api/blocked"} },
	})
	input, err := json.Marshal(map[string]any{"entries": []coverageEntry{{AssetIDs: []int64{22}, NotApplicable: allKindsExcept()}}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := tool.Call(t.Context(), input, nil)
	if err != nil || result.IsError {
		t.Fatalf("record_coverage: %v %+v", err, result)
	}
	message := fmt.Sprint(result.Content)
	if !strings.Contains(message, "0 of 1 endpoint assets") || !strings.Contains(message, fmt.Sprintf(coverageAbsentRoutesNote, 1)) {
		t.Fatalf("record_coverage response: %s", message)
	}
	if !slices.Equal(store.anchors[0], []int64{22}) || len(store.endpoints) != 3 {
		t.Fatalf("asset storage changed: anchors=%v endpoints=%v", store.anchors, store.endpoints)
	}
}
