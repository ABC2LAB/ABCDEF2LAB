package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
)

func signalTestEntry(kind, note string, sent int) coverageEntry {
	return coverageEntry{AssetIDs: []int64{21}, Tried: []string{}, NotApplicable: allKindsExcept(kind),
		Signals: []coverageSignal{{Kinds: []string{kind}, Note: note}}, SignalSent: map[int64]int{21: sent}}
}

func signalTestVerdict(t *testing.T, requests []E2HTTPSentRequest, records ...coverageRecord) coverageVerdict {
	t.Helper()
	store := &fakeCoverageStore{endpoints: provenanceEndpoints()[:1]}
	for _, record := range records {
		store.facts = append(store.facts, coverageFact(t, record))
	}
	return coverageGoalCheck(store, 7, sentRequests(requests...))
}

func TestCoverageSignalsGoalClosure(t *testing.T) {
	t.Setenv(CoverageTriedProvenanceEnv, "on")
	t.Setenv(CoverageObjectSessionFloorEnv, "off")
	t.Setenv(CoverageDepthFloorEnv, "off")
	one := []E2HTTPSentRequest{{Method: "GET", Path: "/api/profile", IntentID: 5}}
	two := append(slices.Clone(one), E2HTTPSentRequest{Method: "GET", Path: "/api/profile", IntentID: 5})
	base := provenanceRecord(5, signalTestEntry("data_exposure", "Check whether the internal URL is needed", 1))
	triedAt := func(n int) coverageRecord {
		e := provenanceEntry(21, "data_exposure")
		e.TriedSent = map[int64]int{21: n}
		return provenanceRecord(5, e)
	}
	laterOther := provenanceRecord(6, provenanceEntry(21, "data_exposure"))
	na := provenanceRecord(6, coverageEntry{AssetIDs: []int64{21}, Tried: []string{}, NotApplicable: allKindsExcept()})
	untested := provenanceRecord(6, coverageEntry{AssetIDs: []int64{21}, Tried: []string{}, Untested: []coverageNotApplicable{{Kinds: []string{"data_exposure"}, Reason: "later"}}, NotApplicable: allKindsExcept("data_exposure")})
	for _, tc := range []struct {
		name     string
		requests []E2HTTPSentRequest
		records  []coverageRecord
		open     bool
	}{
		{"initial signal", one, []coverageRecord{base}, true},
		{"same intent no new request", one, []coverageRecord{base, triedAt(1)}, true},
		{"same intent new request but no later record", two, []coverageRecord{base}, true},
		{"same intent request after tried does not close", two, []coverageRecord{base, triedAt(1)}, true},
		{"same intent new request and later tried", two, []coverageRecord{base, triedAt(2)}, false},
		{"not applicable does not close", one, []coverageRecord{base, na}, true},
		{"untested does not close", one, []coverageRecord{base, untested}, true},
		{"other intent with own request closes", append(slices.Clone(one), E2HTTPSentRequest{Method: "GET", Path: "/api/profile", IntentID: 6}), []coverageRecord{base, laterOther}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := signalTestVerdict(t, tc.requests, tc.records...)
			if got := strings.Contains(v.refusal, "open signals still need follow-up"); got != tc.open {
				t.Fatalf("open=%v want=%v: %s", got, tc.open, v.refusal)
			}
			if tc.open && (len(v.uncovered) != 1 || !slices.Contains(v.uncovered[0].missing, "data_exposure") || !strings.Contains(v.refusal, "recorded by intent 5")) {
				t.Fatalf("open signal missing from goal: %+v", v)
			}
			if !tc.open && v.refusal != "" {
				t.Fatalf("closed signal refused: %s", v.refusal)
			}
		})
	}
	// 같은 빠진 유형·송신 수라도 signal의 생성과 note 변경은 거절 연속 셈을 리셋한다.
	missing := provenanceRecord(5, coverageEntry{AssetIDs: []int64{21}, Tried: []string{}, Untested: []coverageNotApplicable{{Kinds: []string{"data_exposure"}, Reason: "later"}}, NotApplicable: allKindsExcept("data_exposure")})
	a := signalTestVerdict(t, one, missing)
	b := signalTestVerdict(t, one, base)
	c := signalTestVerdict(t, one, provenanceRecord(5, signalTestEntry("data_exposure", "Check another field", 1)))
	if a.signature == b.signature || b.signature == c.signature {
		t.Fatalf("signal signature unchanged: %s %s %s", a.signature, b.signature, c.signature)
	}
}

func TestCoverageSignalsProvenanceAndLegacy(t *testing.T) {
	t.Setenv(CoverageTriedProvenanceEnv, "on")
	low := provenanceRecord(5, signalTestEntry("mass_assignment", "Check accepted write effect", 0))
	v := signalTestVerdict(t, nil, low)
	if !strings.Contains(v.refusal, "missing: mass_assignment") || strings.Contains(v.refusal, "open signals still need follow-up") {
		t.Fatalf("signal below provenance floor was not moved to untested: %s", v.refusal)
	}
	// 기존 coverage/v1 항목에는 signals와 signal_sent가 없다.
	legacy := provenanceRecord(5, provenanceEntry(21, "data_exposure"))
	if v := signalTestVerdict(t, []E2HTTPSentRequest{{Method: "GET", Path: "/api/profile", IntentID: 5}}, legacy); v.refusal != "" {
		t.Fatalf("legacy record refused: %s", v.refusal)
	}
}

func TestRecordCoverageSignalsValidationAndSnapshot(t *testing.T) {
	store := &fakeCoverageStore{endpoints: provenanceEndpoints()[:1]}
	tool := newCoverageTool(store, 7, 5, "worker-1", sentRequests(E2HTTPSentRequest{Method: "GET", Path: "/api/profile", IntentID: 5}))
	call := func(input string) (bool, string) {
		t.Helper()
		result, err := tool.Call(context.Background(), json.RawMessage(input), nil)
		if err != nil {
			t.Fatal(err)
		}
		return result.IsError, fmt.Sprint(result.Content)
	}
	for _, tc := range []struct{ input, want string }{
		{`{"entries":[{"asset_ids":[21],"tried":["data_exposure"],"signals":[{"kinds":["data_exposure"],"note":"check"}]}]}`, `appears more than once`},
		{`{"entries":[{"asset_ids":[21],"tried":[],"signals":[{"kinds":["data_exposure"],"note":" "}]}]}`, `non-empty note`},
		{`{"entries":[{"asset_ids":[21],"tried":[],"signals":[{"kinds":[],"note":"check"}]}]}`, `needs kinds`},
	} {
		if bad, got := call(tc.input); !bad || !strings.Contains(got, tc.want) {
			t.Fatalf("invalid signal accepted: %v %s", bad, got)
		}
	}
	na, _ := json.Marshal(allKindsExcept("data_exposure"))
	long := strings.Repeat("나", 101)
	bad, reply := call(`{"entries":[{"asset_ids":[21],"tried":[],"signals":[{"kinds":["data_exposure"],"note":"` + long + `"}],"not_applicable":` + string(na) + `}]}`)
	if bad || !strings.Contains(reply, "signal notes were longer") || len(store.added) != 1 {
		t.Fatalf("signal not saved: %v %s", bad, reply)
	}
	entry := store.added[0][coveragePayloadKey].(coverageRecord).Entries[0]
	if entry.SignalSent[21] != 1 || len(entry.Signals[0].Note) > coverageMaxReasonBytes || !strings.HasSuffix(entry.Signals[0].Note, "…") {
		t.Fatalf("snapshot or note: %+v", entry)
	}
	triedInput := `{"entries":[{"asset_ids":[21],"tried":["data_exposure"],"not_applicable":` + string(na) + `}]}`
	if bad, reply := call(triedInput); bad || !strings.Contains(reply, "coverage recorded") {
		t.Fatalf("later tried: %v %s", bad, reply)
	}
	if got := store.added[1][coveragePayloadKey].(coverageRecord).Entries[0].TriedSent[21]; got != 1 {
		t.Fatalf("tried snapshot=%d", got)
	}
	two := sentRequests(E2HTTPSentRequest{Method: "GET", Path: "/api/profile", IntentID: 5}, E2HTTPSentRequest{Method: "GET", Path: "/api/profile", IntentID: 5})
	if v := coverageGoalCheck(store, 7, two); !strings.Contains(v.refusal, "open signals still need follow-up") {
		t.Fatalf("request after tried closed signal: %s", v.refusal)
	}
	later := newCoverageTool(store, 7, 5, "worker-1", two)
	if result, err := later.Call(context.Background(), json.RawMessage(triedInput), nil); err != nil || result.IsError {
		t.Fatalf("new request tried: %v %+v", err, result)
	}
	if v := coverageGoalCheck(store, 7, two); v.refusal != "" {
		t.Fatalf("later tried did not close signal: %s", v.refusal)
	}
}

func TestPlannerOpenSignalsLimit(t *testing.T) {
	ep := db.EndpointAsset{ID: 21, URL: "http://target.invalid/api/profile", Method: "GET"}
	var open []openCoverageSignal
	for i := 0; i < coveragePlannerSignalsShown+2; i++ {
		open = append(open, openCoverageSignal{asset: ep, kind: fmt.Sprintf("kind%d", i), note: fmt.Sprintf("note%d", i), intent: 5})
	}
	text := renderOpenCoverageSignals(open)
	if !strings.Contains(text, "[Open signals]") || !strings.Contains(text, "note9") || strings.Contains(text, "note10") || !strings.Contains(text, "and 2 more") || renderOpenCoverageSignals(nil) != "" {
		t.Fatalf("Planner signal limit: %s", text)
	}
	store := &fakeCoverageStore{endpoints: []db.EndpointAsset{ep}, facts: []*db.Node{coverageFact(t, provenanceRecord(5, signalTestEntry("data_exposure", "Check internal URL", 1)))}}
	actual := plannerOpenCoverageSignals(store, 7, sentRequests(E2HTTPSentRequest{Method: "GET", Path: "/api/profile", IntentID: 5}), nil, nil)
	if !strings.Contains(actual, "[Open signals]") || !strings.Contains(actual, "Check internal URL") || !strings.Contains(actual, "GET /api/profile") {
		t.Fatalf("Planner store signal omitted: %s", actual)
	}
	if input := plannerRoundInput(true, true, false, actual, ""); !strings.Contains(input, "[Open signals]") || !strings.Contains(input, "Check internal URL") {
		t.Fatalf("planning round input omitted signal: %s", input)
	}
}
