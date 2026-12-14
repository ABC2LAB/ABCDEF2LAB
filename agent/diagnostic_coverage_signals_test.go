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
	// 신호 생성은 거절 연속 셈을 리셋하지만, 새 송신 없는 note 변경은 리셋하지 않는다.
	missing := provenanceRecord(5, coverageEntry{AssetIDs: []int64{21}, Tried: []string{}, Untested: []coverageNotApplicable{{Kinds: []string{"data_exposure"}, Reason: "later"}}, NotApplicable: allKindsExcept("data_exposure")})
	a := signalTestVerdict(t, one, missing)
	b := signalTestVerdict(t, one, base)
	c := signalTestVerdict(t, one, provenanceRecord(5, signalTestEntry("data_exposure", "Check another field", 1)))
	if a.signature == b.signature || b.signature != c.signature {
		t.Fatalf("signal signature changed without progress: %s %s %s", a.signature, b.signature, c.signature)
	}
	var streaks coverageRefusalStreaks
	if first := decideCoverageGoal(&streaks, 1, b); first.repeats != 1 {
		t.Fatalf("first signal refusal count=%d", first.repeats)
	}
	if repeat := decideCoverageGoal(&streaks, 1, c); repeat.repeats != 2 {
		t.Fatalf("note-only change reset refusal count=%d", repeat.repeats)
	}
	withSnapshot := signalTestEntry("data_exposure", "Check whether the internal URL is needed", 1)
	withSnapshot.SignalSentBy = map[int64]map[int64]int{21: {5: 1}}
	d := signalTestVerdict(t, one, provenanceRecord(5, withSnapshot))
	if b.signature == d.signature {
		t.Fatalf("new snapshot did not change signal signature: %s", d.signature)
	}
	// 스냅샷이 있는 두 기록도 의도별 송신 수가 다르면 다른 진행이다(있고 없음만 보지 않는다).
	otherSnapshot := signalTestEntry("data_exposure", "Check whether the internal URL is needed", 1)
	otherSnapshot.SignalSentBy = map[int64]map[int64]int{21: {5: 2}}
	if e := signalTestVerdict(t, one, provenanceRecord(5, otherSnapshot)); d.signature == e.signature {
		t.Fatalf("snapshot values did not change signal signature: %s", e.signature)
	}
}

// 출처 하한이 유형 일부를 untested로 옮기려고 자산을 떼어 낸 항목도 tried 송신 수를 지닌다. 남은 tried가 신호 뒤 새 송신을
// 가리키면 신호를 닫는다.
func TestCoverageSignalsClosedByProvenanceSplitTried(t *testing.T) {
	t.Setenv(CoverageTriedProvenanceEnv, "on")
	t.Setenv(CoverageObjectSessionFloorEnv, "off")
	t.Setenv(CoverageDepthFloorEnv, "off")
	two := []E2HTTPSentRequest{{Method: "GET", Path: "/api/profile", IntentID: 5}, {Method: "GET", Path: "/api/profile", IntentID: 5}}
	signal := signalTestEntry("data_exposure", "Check whether the internal URL is needed", 1)
	signal.SignalSentBy = map[int64]map[int64]int{21: {5: 1}}
	// 송신 2번에 능동 유형 셋이라 셋은 하한에 걸려 떼어지고, 응답 유형 data_exposure만 tried로 남는다.
	tried := provenanceEntry(21, "data_exposure", "injection", "mass_assignment", "path_traversal")
	tried.TriedSent = map[int64]int{21: 2}
	filtered, drops := coverageWithProvenance([]coverageRecord{provenanceRecord(5, tried)}, provenanceEndpoints()[:1], two)
	if len(drops) != 1 || len(filtered[0].Entries) != 1 || !slices.Equal(filtered[0].Entries[0].Tried, []string{"data_exposure"}) ||
		filtered[0].Entries[0].TriedSent[21] != 2 {
		t.Fatalf("provenance split lost the kept tried or its send count: %+v %+v", filtered, drops)
	}
	v := signalTestVerdict(t, two, provenanceRecord(5, signal), provenanceRecord(5, tried))
	if strings.Contains(v.refusal, "open signals still need follow-up") {
		t.Fatalf("tried kept after the provenance split did not close the signal: %s", v.refusal)
	}
}

func TestCoverageSignalsProvenanceAndLegacy(t *testing.T) {
	t.Setenv(CoverageTriedProvenanceEnv, "on")
	low := provenanceRecord(5, signalTestEntry("mass_assignment", "Check accepted write effect", 0))
	v := signalTestVerdict(t, nil, low)
	if !strings.Contains(v.refusal, "missing: mass_assignment") || strings.Contains(v.refusal, "open signals still need follow-up") {
		t.Fatalf("signal below provenance floor was not moved to untested: %s", v.refusal)
	}
	one := []E2HTTPSentRequest{{Method: "GET", Path: "/api/profile", IntentID: 5}}
	active := signalTestEntry("mass_assignment", "Check accepted write effect", 1)
	active.Signals[0].Kinds = []string{"mass_assignment", "stored_script"}
	active.NotApplicable = allKindsExcept("mass_assignment", "stored_script")
	filtered, drops := coverageWithProvenance([]coverageRecord{provenanceRecord(5, active)}, provenanceEndpoints()[:1], one)
	if len(drops) != 0 || len(filtered[0].Entries[0].Signals) != 1 || len(filtered[0].Entries[0].Signals[0].Kinds) != 2 {
		t.Fatalf("one request should support both observed signal kinds: %+v %+v", filtered, drops)
	}
	active = signalTestEntry("mass_assignment", "Check accepted write effect", 1)
	active.Tried = []string{"path_traversal"}
	active.NotApplicable = allKindsExcept("mass_assignment", "path_traversal")
	filtered, drops = coverageWithProvenance([]coverageRecord{provenanceRecord(5, active)}, provenanceEndpoints()[:1], one)
	if len(drops) != 0 || !slices.Equal(filtered[0].Entries[0].Tried, []string{"path_traversal"}) || len(filtered[0].Entries[0].Signals) != 1 {
		t.Fatalf("signal raised tried request floor: %+v %+v", filtered, drops)
	}
	// 같은 유형의 뒤 tried가 출처 하한으로 빠져도 앞 신호는 요청 1건으로 살아야 한다.
	base := signalTestEntry("mass_assignment", "Check accepted write effect", 1)
	later := provenanceEntry(21, "mass_assignment", "path_traversal")
	filtered, drops = coverageWithProvenance([]coverageRecord{provenanceRecord(5, base), provenanceRecord(5, later)}, provenanceEndpoints()[:1], one)
	if len(drops) != 1 || len(openCoverageSignals(filtered, provenanceEndpoints()[:1])) != 1 || len(filtered[0].Entries[0].Signals) != 1 {
		t.Fatalf("tried provenance drop erased valid signal: %+v %+v", filtered, drops)
	}
	// 기존 coverage/v1 항목에는 signals와 signal_sent가 없다.
	legacy := provenanceRecord(5, provenanceEntry(21, "data_exposure"))
	if v := signalTestVerdict(t, []E2HTTPSentRequest{{Method: "GET", Path: "/api/profile", IntentID: 5}}, legacy); v.refusal != "" {
		t.Fatalf("legacy record refused: %s", v.refusal)
	}
}

func TestCoverageSignalSentByClosesOnlyAfterRequest(t *testing.T) {
	t.Setenv(CoverageTriedProvenanceEnv, "on")
	t.Setenv(CoverageObjectSessionFloorEnv, "off")
	t.Setenv(CoverageDepthFloorEnv, "off")
	request := func(intent int64) E2HTTPSentRequest {
		return E2HTTPSentRequest{Method: "GET", Path: "/api/profile", IntentID: intent}
	}
	for _, tc := range []struct {
		name      string
		intent    int64
		before    int
		triedSent int
		open      bool
	}{
		{"other intent only before", 6, 1, 1, true},
		{"other intent after", 6, 1, 2, false},
		{"other intent absent at signal", 6, 0, 1, false},
		{"same intent only before", 5, 1, 1, true},
		{"same intent after", 5, 1, 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := signalTestEntry("data_exposure", "Check internal field", 1)
			base.SignalSentBy = map[int64]map[int64]int{21: {5: 1}}
			if tc.intent != 5 && tc.before > 0 {
				base.SignalSentBy[21][tc.intent] = tc.before
			}
			tried := provenanceEntry(21, "data_exposure")
			tried.TriedSent = map[int64]int{21: tc.triedSent}
			requests := []E2HTTPSentRequest{request(5), request(6)}
			if tc.triedSent > tc.before && tc.before > 0 {
				requests = append(requests, request(tc.intent))
			}
			v := signalTestVerdict(t, requests, provenanceRecord(5, base), provenanceRecord(tc.intent, tried))
			if got := strings.Contains(v.refusal, "open signals still need follow-up"); got != tc.open {
				t.Fatalf("open=%v, want %v: %s", got, tc.open, v.refusal)
			}
		})
	}
}

func TestCoverageSignalAssetScopeAndLegacy(t *testing.T) {
	endpoints := provenanceEndpoints()
	entry := coverageEntry{AssetIDs: []int64{21, 22}, Tried: []string{}, NotApplicable: allKindsExcept("security_config"),
		Signals: []coverageSignal{{Kinds: []string{"security_config"}, Note: "Check header", AssetIDs: []int64{21}}}}
	if got := openCoverageSignals([]coverageRecord{provenanceRecord(5, entry)}, endpoints); len(got) != 1 || got[0].asset.ID != 21 {
		t.Fatalf("signal leaked to another asset: %+v", got)
	}
	entry.Signals[0].AssetIDs = nil // 옛 다자산 기록은 원래처럼 모든 자산에서 읽는다.
	if got := openCoverageSignals([]coverageRecord{provenanceRecord(5, entry)}, endpoints); len(got) != 2 {
		t.Fatalf("legacy signal asset scope changed: %+v", got)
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
	if entry.SignalSent[21] != 1 || entry.SignalSentBy[21][5] != 1 || len(entry.Signals[0].Note) > coverageMaxReasonBytes || !strings.HasSuffix(entry.Signals[0].Note, "…") {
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

func TestRecordCoverageSignalAssetIDs(t *testing.T) {
	store := &fakeCoverageStore{endpoints: provenanceEndpoints()}
	sent := sentRequests(E2HTTPSentRequest{Method: "GET", Path: "/api/profile", IntentID: 5},
		E2HTTPSentRequest{Method: "GET", Path: "/api/profile", IntentID: 6},
		E2HTTPSentRequest{Method: "POST", Path: "/api/orders", IntentID: 5})
	tool := newCoverageTool(store, 7, 5, "worker-1", sent)
	call := func(entry coverageEntry) (bool, string) {
		t.Helper()
		input, _ := json.Marshal(map[string]any{"entries": []coverageEntry{entry}})
		res, err := tool.Call(context.Background(), input, nil)
		if err != nil {
			t.Fatal(err)
		}
		return res.IsError, fmt.Sprint(res.Content)
	}
	entry := coverageEntry{AssetIDs: []int64{21, 22}, Tried: []string{}, NotApplicable: allKindsExcept("security_config"),
		Signals: []coverageSignal{{Kinds: []string{"security_config"}, Note: "Check header"}}}
	for _, tc := range []struct {
		name string
		ids  []int64
	}{
		{"missing", nil}, {"outside entry", []int64{21, 99}}, {"duplicate", []int64{21, 21}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entry.Signals[0].AssetIDs = tc.ids
			if bad, msg := call(entry); !bad || !strings.Contains(msg, "signals[0].asset_ids") || len(store.added) != 0 {
				t.Fatalf("invalid signal targets accepted: %v %s", bad, msg)
			}
		})
	}
	entry.Signals[0].AssetIDs = []int64{21}
	if bad, msg := call(entry); bad {
		t.Fatalf("valid subset rejected: %s", msg)
	}
	saved := store.added[0][coveragePayloadKey].(coverageRecord).Entries[0]
	if !slices.Equal(saved.Signals[0].AssetIDs, []int64{21}) || saved.SignalSentBy[21][5] != 1 || saved.SignalSentBy[21][6] != 1 || saved.SignalSentBy[22] != nil {
		t.Fatalf("signal target or per-intent snapshot: %+v", saved)
	}
	entry.AssetIDs = []int64{21}
	entry.Signals[0].AssetIDs = nil
	if bad, msg := call(entry); bad {
		t.Fatalf("single-asset omission rejected: %s", msg)
	}
	saved = store.added[1][coveragePayloadKey].(coverageRecord).Entries[0]
	if got := openCoverageSignals([]coverageRecord{provenanceRecord(5, saved)}, provenanceEndpoints()); len(got) != 1 || got[0].asset.ID != 21 {
		t.Fatalf("single-asset omission mapped incorrectly: %+v", got)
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

// Planner의 [Open signals]도 목표 확인과 같은 거르기(출처 하한·운영자 제외 경로·송신 기록 못 읽음)를 거친다.
func TestPlannerOpenSignalsFilters(t *testing.T) {
	t.Setenv(CoverageObjectSessionFloorEnv, "off")
	t.Setenv(CoverageDepthFloorEnv, "off")
	const note = "Check internal URL"
	shown := func(sent E2HTTPSentRequests, excluded E2HTTPExcludedPaths) bool {
		t.Helper()
		store := &fakeCoverageStore{endpoints: provenanceEndpoints()[:1], facts: []*db.Node{coverageFact(t, provenanceRecord(5, signalTestEntry("data_exposure", note, 1)))}}
		return strings.Contains(plannerOpenCoverageSignals(store, 7, sent, excluded, nil), note)
	}
	own := sentRequests(E2HTTPSentRequest{Method: "GET", Path: "/api/profile", Status: 200, Account: "tester", IntentID: 5})
	other := sentRequests(E2HTTPSentRequest{Method: "GET", Path: "/api/profile", Status: 200, Account: "tester", IntentID: 6})
	unreadable := E2HTTPSentRequests(func() ([]E2HTTPSentRequest, bool) { return nil, false })
	profile := E2HTTPExcludedPaths(func() []string { return []string{"/api/profile"} })

	t.Setenv(CoverageTriedProvenanceEnv, "on")
	if !shown(own, nil) {
		t.Fatal("signal backed by its own request was hidden")
	}
	// 기록한 의도가 그 자산에 보낸 요청이 없으면 출처 하한이 신호를 untested로 옮긴다.
	if shown(other, nil) {
		t.Fatal("Planner showed a signal below the provenance floor")
	}
	// 운영자 제외 경로의 자산 신호는 Planner에도 보이지 않는다.
	if shown(own, profile) {
		t.Fatal("Planner showed a signal on an operator-excluded asset")
	}
	t.Setenv(CoverageTriedProvenanceEnv, "off")
	if !shown(other, nil) {
		t.Fatal("signal hidden without the provenance floor")
	}
	// 송신 기록을 못 읽으면 출처 하한과 상관없이 아무것도 싣지 않는다.
	if shown(unreadable, nil) {
		t.Fatal("Planner showed signals without readable request records")
	}
}

// record_coverage 응답의 남은 endpoint 수는 열린 신호가 남은 자산도 센다(목표 확인과 같은 기준). 신호 뒤 새 송신 없이
// 같은 의도가 tried를 적으면 유형은 다 적혔지만 신호가 열려 있어 남은 자산이다.
func TestRecordCoverageRemainingCountsOpenSignals(t *testing.T) {
	t.Setenv(CoverageObjectSessionFloorEnv, "off")
	t.Setenv(CoverageDepthFloorEnv, "off")
	na, _ := json.Marshal(allKindsExcept("data_exposure"))
	signal := json.RawMessage(`{"entries":[{"asset_ids":[21],"tried":[],"signals":[{"kinds":["data_exposure"],"note":"Check internal URL"}],"not_applicable":` + string(na) + `}]}`)
	tried := json.RawMessage(`{"entries":[{"asset_ids":[21],"tried":["data_exposure"],"not_applicable":` + string(na) + `}]}`)
	const remaining = "1 of 1 endpoint assets of this task still lack a complete coverage record"
	for _, provenance := range []string{"off", "on"} {
		t.Run("provenance "+provenance, func(t *testing.T) {
			t.Setenv(CoverageTriedProvenanceEnv, provenance)
			store := &fakeCoverageStore{endpoints: provenanceEndpoints()[:1]}
			tool := newCoverageTool(store, 7, 5, "worker-1", sentRequests(E2HTTPSentRequest{Method: "GET", Path: "/api/profile", Status: 200, Account: "tester", IntentID: 5}))
			for _, input := range []json.RawMessage{signal, tried} {
				res, err := tool.Call(context.Background(), input, nil)
				if err != nil || res.IsError || !strings.Contains(fmt.Sprint(res.Content), remaining) {
					t.Fatalf("open signal not counted as remaining: %v %+v", err, res)
				}
			}
			if v := coverageGoalCheck(store, 7, sentRequests(E2HTTPSentRequest{Method: "GET", Path: "/api/profile", Status: 200, Account: "tester", IntentID: 5})); !strings.Contains(v.refusal, "open signals still need follow-up") {
				t.Fatalf("goal check and tool count disagree: %s", v.refusal)
			}
		})
	}
}
