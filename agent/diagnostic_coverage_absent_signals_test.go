package agent

import (
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
)

// Planner의 열린 신호도 목표 확인과 같은 부재 경로 분모를 쓴다.
func TestPlannerOpenSignalsSkipsAbsentRoute(t *testing.T) {
	t.Setenv(CoverageTriedProvenanceEnv, "off")
	endpoints := provenanceEndpoints()
	absent := signalTestEntry("data_exposure", "Check missing profile", 1)
	present := coverageEntry{
		AssetIDs:      []int64{22},
		NotApplicable: allKindsExcept("security_config"),
		Signals:       []coverageSignal{{Kinds: []string{"security_config"}, Note: "Check order header"}},
	}
	store := &fakeCoverageStore{
		endpoints: endpoints,
		facts:     []*db.Node{coverageFact(t, provenanceRecord(5, absent, present))},
	}
	sent := sentRequests(
		E2HTTPSentRequest{Method: "GET", Path: "/api/profile", Status: 404, Account: "tester", IntentID: 5},
		E2HTTPSentRequest{Method: "POST", Path: "/api/orders", Status: 200, Account: "tester", IntentID: 5},
	)
	rendered := plannerOpenCoverageSignals(store, 7, sent, nil, nil)
	if !strings.Contains(rendered, "Check order header") || strings.Contains(rendered, "Check missing profile") {
		t.Fatalf("Planner shows signal for absent route: %s", rendered)
	}
}
