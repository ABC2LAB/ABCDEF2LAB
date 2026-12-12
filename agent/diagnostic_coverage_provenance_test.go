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

// provenanceEndpoints는 입력 없는 끝점 둘이다(주입 not_applicable 금지·D11 주입 대조와 섞이지 않게).
func provenanceEndpoints() []db.EndpointAsset {
	return []db.EndpointAsset{
		{ID: 21, URL: "http://target.invalid/api/profile", Method: "GET"},
		{ID: 22, URL: "http://target.invalid/api/orders", Method: "POST"},
	}
}

func provenanceRecord(intent int64, entries ...coverageEntry) coverageRecord {
	return coverageRecord{Version: coverageRecordVersion, IntentID: intent, Entries: entries}
}

func provenanceEntry(asset int64, tried ...string) coverageEntry {
	return coverageEntry{AssetIDs: []int64{asset}, Tried: tried, NotApplicable: allKindsExcept(tried...)}
}

// provenanceEntryRestUntested는 시험한 유형 밖을 untested로 남긴 항목이다(다른 의도로 넘김).
func provenanceEntryRestUntested(asset int64, tried ...string) coverageEntry {
	e := coverageEntry{AssetIDs: []int64{asset}, Tried: tried}
	for _, n := range allKindsExcept(tried...) {
		e.Untested = append(e.Untested, coverageNotApplicable{Kinds: n.Kinds, Reason: "left to another intent"})
	}
	return e
}

func provenanceCheck(t *testing.T, sent E2HTTPSentRequests, records ...coverageRecord) coverageVerdict {
	t.Helper()
	store := &fakeCoverageStore{endpoints: provenanceEndpoints()}
	for _, r := range records {
		store.facts = append(store.facts, coverageFact(t, r))
	}
	return coverageGoalCheck(store, 7, sent)
}

// 3바퀴 VAmPI 모양: 요청을 보낸 의도가 자기 기록으로 시험한 유형은 세고, 요청을 보내지 않은 정산 의도가 적은 tried는 세지 않는다.
func TestCoverageProvenanceSettlementIntentDoesNotCount(t *testing.T) {
	sent := sentRequests(
		E2HTTPSentRequest{Method: "GET", Path: "/api/profile", IntentID: 5},
		E2HTTPSentRequest{Method: "POST", Path: "/api/orders", IntentID: 6},
	)
	tested := provenanceRecord(5, provenanceEntryRestUntested(21, "mass_assignment"))
	ordersByOwner := provenanceRecord(6, provenanceEntryRestUntested(22, "numeric_and_replay"))
	// 정산 의도는 앞 기록을 모아 남은 유형을 정리하면서 injection·stored_script를 시험 없이 tried로 적는다.
	settlement := provenanceRecord(9, provenanceEntry(21, "mass_assignment", "injection"), provenanceEntry(22, "numeric_and_replay", "stored_script"))

	if v := provenanceCheck(t, sent, provenanceRecord(5, provenanceEntry(21, "mass_assignment")), provenanceRecord(6, provenanceEntry(22, "numeric_and_replay"))); v.refusal != "" {
		t.Fatalf("own-tested records refused: %s", v.refusal)
	}
	v := provenanceCheck(t, sent, tested, ordersByOwner, settlement)
	for _, want := range []string{
		"asset 21 GET /api/profile (missing: injection)",
		"asset 22 POST /api/orders (missing: stored_script)",
		"2 intent-and-asset coverage groups do not count",
		"asset 21 GET /api/profile (by intent 9, 0 of its own requests; not counted: injection)",
		"asset 22 POST /api/orders (by intent 9, 0 of its own requests; not counted: stored_script)",
	} {
		if !strings.Contains(v.refusal, want) {
			t.Fatalf("refusal lacks %q:\n%s", want, v.refusal)
		}
	}
	// 정산 의도가 같은 유형을 겹쳐 적었어도 직접 시험한 의도의 기록은 그대로 센다(mass_assignment·numeric_and_replay는 빠지지 않음).
	if strings.Contains(v.refusal, "not counted: mass_assignment") || strings.Contains(v.refusal, "not counted: numeric_and_replay") {
		t.Fatalf("drop already covered by the testing intent listed:\n%s", v.refusal)
	}
	// 같은 설정이 끄면 예전처럼 회차 전체 요청으로 받는다.
	t.Setenv(CoverageTriedProvenanceEnv, "off")
	if v := provenanceCheck(t, sent, tested, ordersByOwner, settlement); v.refusal != "" {
		t.Fatalf("provenance off still refused: %s", v.refusal)
	}
}

// 능동 유형마다 그 의도의 요청이 하나 이상 있어야 한다. 응답에서 읽는 유형은 요청 하나로 된다.
func TestCoverageProvenanceCountsActiveKinds(t *testing.T) {
	one := sentRequests(E2HTTPSentRequest{Method: "GET", Path: "/api/profile", IntentID: 5}, E2HTTPSentRequest{Method: "POST", Path: "/api/orders", IntentID: 5})
	record := provenanceRecord(5,
		provenanceEntry(21, "path_traversal", "stored_script", "security_config", "data_exposure", "known_versions"),
		provenanceEntry(22, "session_handling"),
	)
	v := provenanceCheck(t, one, record)
	for _, want := range []string{
		"asset 21 GET /api/profile (missing: stored_script, path_traversal)",
		"asset 21 GET /api/profile (by intent 5, 1 of its own requests; not counted: stored_script, path_traversal)",
	} {
		if !strings.Contains(v.refusal, want) {
			t.Fatalf("refusal lacks %q:\n%s", want, v.refusal)
		}
	}
	if strings.Contains(v.refusal, "asset 22") {
		t.Fatalf("response kinds with one request were not counted:\n%s", v.refusal)
	}
	// 같은 의도가 기록을 둘로 나눠 적어도 요청 수와 합한 능동 유형 수를 견준다.
	split := provenanceRecord(5, provenanceEntryRestUntested(21, "path_traversal"))
	split2 := provenanceRecord(5, provenanceEntryRestUntested(21, "stored_script"))
	if v := provenanceCheck(t, one, split, split2, provenanceRecord(5, provenanceEntry(22))); !strings.Contains(v.refusal, "not counted: stored_script, path_traversal") {
		t.Fatalf("split records counted the same request twice:\n%s", v.refusal)
	}
	two := sentRequests(
		E2HTTPSentRequest{Method: "GET", Path: "/api/profile", IntentID: 5},
		E2HTTPSentRequest{Method: "GET", Path: "/api/profile", Status: 400, IntentID: 5},
		E2HTTPSentRequest{Method: "POST", Path: "/api/orders", IntentID: 5},
	)
	if v := provenanceCheck(t, two, record); v.refusal != "" {
		t.Fatalf("two own requests for two active kinds refused: %s", v.refusal)
	}
	// 다른 의도의 요청이나 다른 메서드의 요청은 이 의도의 시험으로 세지 않는다.
	others := sentRequests(
		E2HTTPSentRequest{Method: "GET", Path: "/api/profile", IntentID: 5},
		E2HTTPSentRequest{Method: "GET", Path: "/api/profile", IntentID: 6},
		E2HTTPSentRequest{Method: "POST", Path: "/api/profile", IntentID: 5},
		E2HTTPSentRequest{Method: "POST", Path: "/api/orders", IntentID: 5},
	)
	if v := provenanceCheck(t, others, record); !strings.Contains(v.refusal, "1 of its own requests") {
		t.Fatalf("other intents' or other methods' requests counted:\n%s", v.refusal)
	}
}

// Planner 기록(의도 0)과 옛 기록(의도 칸 없음)의 tried는 세지 않는다. not_applicable·untested 정리는 그대로 센다.
func TestCoverageProvenancePlannerRecordTriedDoesNotCount(t *testing.T) {
	sent := sentRequests(E2HTTPSentRequest{Method: "GET", Path: "/api/profile", IntentID: 5}, E2HTTPSentRequest{Method: "POST", Path: "/api/orders", IntentID: 5})
	planner := provenanceRecord(0, provenanceEntry(21, "data_exposure"), provenanceEntry(22))
	v := provenanceCheck(t, sent, planner)
	if !strings.Contains(v.refusal, "asset 21 GET /api/profile (missing: data_exposure)") || !strings.Contains(v.refusal, "(by a Planner record, 0 of its own requests; not counted: data_exposure)") {
		t.Fatalf("planner tried counted:\n%s", v.refusal)
	}
	if strings.Contains(v.refusal, "asset 22") {
		t.Fatalf("planner not_applicable record not counted:\n%s", v.refusal)
	}
	worker := provenanceRecord(5, provenanceEntry(21, "data_exposure"))
	if v := provenanceCheck(t, sent, planner, worker); v.refusal != "" {
		t.Fatalf("worker's own tried with planner not_applicable refused: %s", v.refusal)
	}
}

// 세지 않은 tried가 바뀌면 같은 거절이 아니다(같은 거절 셈·미결 닫기가 그대로 동작).
func TestCoverageProvenanceSignature(t *testing.T) {
	sent := sentRequests(E2HTTPSentRequest{Method: "GET", Path: "/api/profile", IntentID: 5})
	a := provenanceCheck(t, sent, provenanceRecord(9, provenanceEntry(21, "injection")), provenanceRecord(5, provenanceEntry(22)))
	b := provenanceCheck(t, sent, provenanceRecord(9, provenanceEntry(21, "injection")), provenanceRecord(5, provenanceEntry(22)))
	c := provenanceCheck(t, sent, provenanceRecord(8, provenanceEntry(21, "injection")), provenanceRecord(5, provenanceEntry(22)))
	if a.refusal == "" || a.signature != b.signature {
		t.Fatalf("same state, different signature: %q %q", a.signature, b.signature)
	}
	if a.signature == c.signature {
		t.Fatal("different recording intent, same signature")
	}
}

// 한 항목을 자산별로 나눌 때 not_applicable·기존 untested를 보존하고, 같은 자산의 기록 순서도 유지한다.
// D11은 모델이 적은 마지막 untested만 철회로 본다. 출처 부족으로 프로그램이 옮긴 항목은 철회가 아니다.
func TestCoverageProvenanceSplitPreservesKindsAndInjectionOrder(t *testing.T) {
	untested := coverageNotApplicable{Kinds: []string{"token_handling"}, Reason: "later intent"}
	grouped := coverageEntry{
		AssetIDs: []int64{21, 22}, Tried: []string{"injection", "path_traversal"},
		NotApplicable: allKindsExcept("injection", "path_traversal", "token_handling"),
		Untested:      []coverageNotApplicable{untested},
	}
	records := []coverageRecord{
		provenanceRecord(5, provenanceEntry(21, "injection")),
		provenanceRecord(9, grouped),
	}
	sent := []E2HTTPSentRequest{
		{Method: "GET", Path: "/api/profile", IntentID: 5},
		{Method: "POST", Path: "/api/orders", IntentID: 9},
		{Method: "POST", Path: "/api/orders", IntentID: 9},
	}
	filtered, drops := coverageWithProvenance(records, provenanceEndpoints(), sent)
	if len(drops) != 1 || drops[0].asset.ID != 21 || !slices.Equal(drops[0].kinds, []string{"injection", "path_traversal"}) {
		t.Fatalf("wrong dropped kinds: %+v", drops)
	}
	split := filtered[1].Entries
	if len(split) != 2 || !slices.Equal(split[0].AssetIDs, []int64{21}) || !slices.Equal(split[1].AssetIDs, []int64{22}) {
		t.Fatalf("wrong split: %+v", split)
	}
	if len(split[0].Tried) != 0 || !slices.Equal(split[1].Tried, grouped.Tried) ||
		!slices.Equal(split[0].NotApplicable[0].Kinds, grouped.NotApplicable[0].Kinds) ||
		!slices.Equal(split[1].NotApplicable[0].Kinds, grouped.NotApplicable[0].Kinds) ||
		len(split[0].Untested) != 2 || len(split[1].Untested) != 1 ||
		!slices.Equal(split[0].Untested[0].Kinds, untested.Kinds) || split[0].Untested[0].Reason != untested.Reason ||
		!slices.Equal(split[0].Untested[1].Kinds, grouped.Tried) || !slices.Equal(split[1].Untested[0].Kinds, untested.Kinds) {
		t.Fatalf("split lost a kind or reason: %+v", split)
	}
	byID := coverageByEndpoint(filtered)
	if byID[21].injectionUntestedLast || byID[22].injectionUntestedLast {
		t.Fatalf("program-moved untested withdrew injection: %+v", byID)
	}
}

// 뒤의 정산 의도가 출처 부족으로 옮긴 untested는 앞 Worker의 주입 시도를 철회하지 않는다.
// 정상 처리 응답이 0건이면 깊이 하한 ②의 대조 요청 안내가 그대로 나와야 한다.
func TestCoverageProvenanceDropKeepsInjectionBaselineInstruction(t *testing.T) {
	t.Setenv(CoverageTriedProvenanceEnv, "on")
	t.Setenv(CoverageDepthFloorEnv, "on")
	t.Setenv(CoverageObjectSessionFloorEnv, "off")
	coupon := db.EndpointAsset{ID: 14, URL: "http://target.invalid/api/coupon/validate", Method: "POST", Params: []db.EndpointAssetParam{{Name: "coupon_code", Location: "body"}}}
	entry := provenanceEntry(14, "injection")
	store := &fakeCoverageStore{endpoints: []db.EndpointAsset{coupon}, facts: []*db.Node{
		coverageFact(t, provenanceRecord(5, entry)),
		coverageFact(t, provenanceRecord(9, entry)),
	}}
	sent := sentRequests(E2HTTPSentRequest{Method: "POST", Path: "/api/coupon/validate", Status: 500, IntentID: 5})
	v := coverageGoalCheck(store, 7, sent)
	if !strings.Contains(v.refusal, "injection recorded as tried, but no diagnostic request") ||
		!strings.Contains(v.refusal, "asset 14 POST /api/coupon/validate") ||
		strings.Contains(v.refusal, "(missing: injection)") {
		t.Fatalf("program-moved untested hid the baseline instruction: %s", v.refusal)
	}
}

// record_coverage는 세어지지 않을 tried를 저장은 하되 바로 알린다. 기록에는 쓴 의도를 프로그램이 남긴다.
func TestCoverageToolNotesProvenance(t *testing.T) {
	sent := sentRequests(E2HTTPSentRequest{Method: "GET", Path: "/api/profile", IntentID: 5})
	input := func(tried string) string {
		entry := map[string]any{"asset_ids": []int64{21}, "tried": []string{tried}, "not_applicable": allKindsExcept(tried)}
		raw, _ := json.Marshal(map[string]any{"entries": []any{entry}})
		return string(raw)
	}
	call := func(intent int64, in string) (string, *fakeCoverageStore) {
		t.Helper()
		store := &fakeCoverageStore{endpoints: provenanceEndpoints()}
		res, err := newCoverageTool(store, 7, intent, "worker-1", sent).Call(context.Background(), json.RawMessage(in), nil)
		if err != nil || res.IsError {
			t.Fatalf("record refused: %v %+v", err, res)
		}
		return fmt.Sprint(res.Content), store
	}
	if text, store := call(5, input("path_traversal")); strings.Contains(text, "do not count") {
		t.Fatalf("own request noted: %s", text)
	} else if rec := store.added[0][coveragePayloadKey].(coverageRecord); rec.IntentID != 5 {
		t.Fatalf("record intent: %+v", rec)
	}
	text, store := call(9, input("path_traversal"))
	if !strings.Contains(text, "this intent has tried or signal kinds that do not count") || !strings.Contains(text, "assets 21 (path_traversal)") || len(store.added) != 1 {
		t.Fatalf("missing note or not saved: %s", text)
	}
	text, store = call(0, input("data_exposure"))
	if !strings.Contains(text, "tried or signals in this Planner record do not count") || store.added[0][coveragePayloadKey].(coverageRecord).IntentID != 0 {
		t.Fatalf("planner note: %s", text)
	}
	if !strings.Contains(newCoverageTool(&fakeCoverageStore{}, 7, 5, "worker-1", nil).Description(), "tried counts for the goals only when the intent that writes the record sent its own diagnostic requests") {
		t.Fatal("description lacks provenance note")
	}
	t.Setenv(CoverageTriedProvenanceEnv, "off")
	if text, _ := call(9, input("path_traversal")); strings.Contains(text, "do not count") {
		t.Fatalf("note with provenance off: %s", text)
	}
	if strings.Contains(newCoverageTool(&fakeCoverageStore{}, 7, 5, "worker-1", nil).Description(), "tried counts for the goals only when") {
		t.Fatal("description note with provenance off")
	}
}

// 도구 응답도 같은 의도의 이전 기록까지 합산한다. 두 번째 기록만 보면 요청 하나로 충분해 보이지만 목표 확인은 두 유형을 뺀다.
func TestCoverageToolNotesCumulativeProvenance(t *testing.T) {
	store := &fakeCoverageStore{endpoints: provenanceEndpoints()[:1]}
	sent := sentRequests(E2HTTPSentRequest{Method: "GET", Path: "/api/profile", IntentID: 5})
	tool := newCoverageTool(store, 7, 5, "worker-1", sent)
	call := func(kind string) string {
		t.Helper()
		other := "stored_script"
		if kind == other {
			other = "path_traversal"
		}
		entry := coverageEntry{AssetIDs: []int64{21}, Tried: []string{kind},
			NotApplicable: allKindsExcept("path_traversal", "stored_script"),
			Untested:      []coverageNotApplicable{{Kinds: []string{other}, Reason: "another intent"}}}
		in, _ := json.Marshal(map[string]any{"entries": []any{entry}})
		res, err := tool.Call(context.Background(), in, nil)
		if err != nil || res.IsError {
			t.Fatalf("record_coverage: %v %+v", err, res)
		}
		return fmt.Sprint(res.Content)
	}
	if first := call("path_traversal"); !strings.Contains(first, "1 of 1 endpoint assets") || strings.Contains(first, "do not count") {
		t.Fatalf("first record: %s", first)
	}
	if second := call("stored_script"); !strings.Contains(second, "1 of 1 endpoint assets") ||
		!strings.Contains(second, "this intent has tried or signal kinds that do not count") ||
		!strings.Contains(second, "stored_script, path_traversal") {
		t.Fatalf("cumulative record: %s", second)
	}
	if len(store.added) != 2 {
		t.Fatalf("record not saved: %d", len(store.added))
	}
}
