package agent

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// 같은 항목의 tried가 출처 하한으로 빠져도 신호의 의도별 송신 스냅샷은 남는다.
func TestCoverageSignalSnapshotSurvivesProvenanceDrop(t *testing.T) {
	t.Setenv(CoverageTriedProvenanceEnv, "on")
	t.Setenv(CoverageObjectSessionFloorEnv, "off")
	t.Setenv(CoverageDepthFloorEnv, "off")
	requests := []E2HTTPSentRequest{
		{Method: "GET", Path: "/api/profile", IntentID: 5},
		{Method: "GET", Path: "/api/profile", IntentID: 6},
	}
	signal := coverageEntry{
		AssetIDs:      []int64{21},
		Tried:         []string{"path_traversal", "stored_script"},
		NotApplicable: allKindsExcept("path_traversal", "stored_script", "data_exposure"),
		Signals:       []coverageSignal{{Kinds: []string{"data_exposure"}, Note: "Check internal field"}},
		SignalSent:    map[int64]int{21: 1},
		SignalSentBy:  map[int64]map[int64]int{21: {5: 1, 6: 1}},
	}
	later := provenanceEntry(21, "data_exposure")
	later.TriedSent = map[int64]int{21: 1}
	firstRecord := provenanceRecord(5, signal)
	laterRecord := provenanceRecord(6, later)
	filtered, drops := coverageWithProvenance(
		[]coverageRecord{firstRecord, laterRecord}, provenanceEndpoints()[:1], requests)
	if len(drops) != 1 || len(filtered[0].Entries) != 1 ||
		len(filtered[0].Entries[0].Signals) != 1 || filtered[0].Entries[0].SignalSentBy[21][6] != 1 {
		t.Fatalf("signal snapshot lost when tried was dropped: records=%+v drops=%+v", filtered, drops)
	}
	if open := openCoverageSignals(filtered, provenanceEndpoints()[:1]); len(open) != 1 ||
		open[0].kind != "data_exposure" {
		t.Fatalf("other intent's old request closed signal: %+v", open)
	}
	if v := signalTestVerdict(t, requests, firstRecord, laterRecord); !strings.Contains(v.refusal, "open signals still need follow-up") {
		t.Fatalf("goal accepted signal closed by preexisting request: %+v", v)
	}
}

// 송신 기록을 읽지 못하면 신호의 의도별 스냅샷을 만들 수 없어 기록 전체를 거절한다.
func TestRecordCoverageSignalRejectsUnreadableSentRequests(t *testing.T) {
	store := &fakeCoverageStore{endpoints: provenanceEndpoints()[:1]}
	tool := newCoverageTool(store, 7, 5, "worker-1",
		func() ([]E2HTTPSentRequest, bool) { return nil, false })
	entry := coverageEntry{
		AssetIDs:      []int64{21},
		Tried:         []string{},
		NotApplicable: allKindsExcept("data_exposure"),
		Signals:       []coverageSignal{{Kinds: []string{"data_exposure"}, Note: "Check internal field"}},
	}
	input, err := json.Marshal(map[string]any{"entries": []coverageEntry{entry}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := tool.Call(t.Context(), input, nil)
	if err != nil || !result.IsError || !strings.Contains(fmt.Sprint(result.Content), "signals need readable sent requests") ||
		len(store.added) != 0 {
		t.Fatalf("signal stored without readable requests: err=%v result=%+v added=%d", err, result, len(store.added))
	}
}
