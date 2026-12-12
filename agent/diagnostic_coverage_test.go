package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/diagnosticlog"
	"github.com/Autumn-27/norma/llm"
	actool "github.com/Autumn-27/norma/tool"
)

// fakeCoverageStore는 record_coverage·목표 확인 단위 시험용 저장소다.
type fakeCoverageStore struct {
	endpoints          []db.EndpointAsset
	endpointsTruncated bool
	endpointsErr       error
	facts              []*db.Node
	factsTruncated     bool
	factsErr           error
	added              []map[string]any
	anchors            [][]int64
	intents            []int64
	addErr             error
}

func (s *fakeCoverageStore) TaskEndpointAssets(taskID int64, limit int) ([]db.EndpointAsset, bool, error) {
	return s.endpoints, s.endpointsTruncated, s.endpointsErr
}

func (s *fakeCoverageStore) ListFactsWithPayloadKey(key string, limit int) ([]*db.Node, bool, error) {
	var out []*db.Node
	for _, n := range s.facts {
		var p map[string]json.RawMessage
		if json.Unmarshal(n.Payload, &p) == nil && p[key] != nil {
			out = append(out, n)
		}
	}
	return out, s.factsTruncated, s.factsErr
}

func (s *fakeCoverageStore) add(payload map[string]any, anchors []int64, intent int64) (int64, error) {
	if s.addErr != nil {
		return 0, s.addErr
	}
	raw, _ := json.Marshal(payload)
	id := int64(100 + len(s.facts))
	s.facts = append(s.facts, &db.Node{ID: id, Kind: db.KindFact, Payload: raw})
	s.added = append(s.added, payload)
	s.anchors = append(s.anchors, anchors)
	s.intents = append(s.intents, intent)
	return id, nil
}

func (s *fakeCoverageStore) AddTaskFact(taskID int64, payload map[string]any, origin string, anchors []int64) (int64, error) {
	return s.add(payload, anchors, 0)
}

func (s *fakeCoverageStore) AddTaskFactFromIntent(taskID int64, payload map[string]any, origin string, anchors []int64, intentID int64) (int64, error) {
	return s.add(payload, anchors, intentID)
}

func coverageTestEndpoints() []db.EndpointAsset {
	return []db.EndpointAsset{
		{ID: 11, URL: "http://target.invalid/api/items/42", Method: "GET"},
		{ID: 12, URL: "http://target.invalid/api/login", Method: "POST"},
		{ID: 13, URL: "http://target.invalid/static/app.js", Method: "GET"},
	}
}

func callCoverageTool(t *testing.T, store coverageStore, intent int64, input string) (bool, string) {
	t.Helper()
	tool := newCoverageTool(store, 7, intent, "worker-1", nil)
	if tool == nil || tool.Name() != coverageToolName {
		t.Fatal("record_coverage tool not built")
	}
	result, err := tool.Call(context.Background(), json.RawMessage(input), nil)
	if err != nil {
		t.Fatal(err)
	}
	return result.IsError, fmt.Sprint(result.Content)
}

// record_coverage는 고정 유형 목록을 항목마다 빠짐없이 한 번씩, 해당 없음에는 이유를, 자산은 작업 범위 endpoint만 받는다.
func TestRecordCoverageValidatesEntries(t *testing.T) {
	allNA := `"not_applicable":[{"kinds":["injection","stored_script","ssrf_redirect","path_traversal","user_enumeration","mass_assignment","numeric_and_replay","token_handling","known_versions","session_handling","request_forgery","security_config","data_exposure"],"reason":"static file"}]`
	for name, tc := range map[string]struct {
		input, want string
	}{
		"unknown kind":     {`{"entries":[{"asset_ids":[13],"tried":["xss"],` + allNA + `}]}`, `unknown kind "xss"`},
		"kind twice":       {`{"entries":[{"asset_ids":[13],"tried":["injection"],` + allNA + `}]}`, `kind "injection" appears more than once`},
		"kind missing":     {`{"entries":[{"asset_ids":[11],"tried":["injection"],"not_applicable":[{"kinds":["stored_script"],"reason":"no stored value"}]}]}`, "missing: ssrf_redirect, path_traversal"},
		"empty reason":     {`{"entries":[{"asset_ids":[13],"tried":[],"not_applicable":[{"kinds":["injection","stored_script","ssrf_redirect","path_traversal","user_enumeration","mass_assignment","numeric_and_replay","token_handling","known_versions","session_handling","request_forgery","security_config","data_exposure"],"reason":"  "}]}]}`, "needs a non-empty reason"},
		"not endpoint":     {`{"entries":[{"asset_ids":[99],"tried":[],` + allNA + `}]}`, "asset 99 is not an endpoint asset of this task"},
		"bad id":           {`{"entries":[{"asset_ids":["x"],"tried":[],` + allNA + `}]}`, "positive integer asset ids"},
		"no assets":        {`{"entries":[{"asset_ids":[],"tried":[],` + allNA + `}]}`, "asset_ids must have 1 to"},
		"no entries":       {`{"entries":[]}`, "entries must have 1 to"},
		"na without kinds": {`{"entries":[{"asset_ids":[13],"tried":[],"not_applicable":[{"kinds":[],"reason":"static"}]}]}`, "needs kinds"},
	} {
		t.Run(name, func(t *testing.T) {
			store := &fakeCoverageStore{endpoints: coverageTestEndpoints()}
			isErr, text := callCoverageTool(t, store, 5, tc.input)
			if !isErr || !strings.Contains(text, tc.want) || len(store.added) != 0 {
				t.Fatalf("want refusal %q, got err=%v %s (stored %d)", tc.want, isErr, text, len(store.added))
			}
		})
	}
	t.Run("stored", func(t *testing.T) {
		store := &fakeCoverageStore{endpoints: coverageTestEndpoints()}
		isErr, text := callCoverageTool(t, store, 5, `{"entries":[{"asset_ids":[13],"tried":[],`+allNA+`},{"asset_ids":[11,11],"tried":["injection","mass_assignment"],"not_applicable":[{"kinds":["stored_script","ssrf_redirect","path_traversal","user_enumeration","numeric_and_replay","token_handling","known_versions","session_handling","request_forgery","security_config","data_exposure"],"reason":"read-only JSON lookup"}]}]}`)
		if isErr || len(store.added) != 1 || !strings.Contains(text, "coverage recorded for 2 endpoint assets") || !strings.Contains(text, "1 of 3 endpoint assets of this task still lack") {
			t.Fatalf("stored: err=%v %s", isErr, text)
		}
		if !slices.Equal(store.anchors[0], []int64{13, 11}) || store.intents[0] != 5 {
			t.Fatalf("anchors %v intent %v", store.anchors[0], store.intents[0])
		}
		record := store.added[0][coveragePayloadKey].(coverageRecord)
		if record.Version != coverageRecordVersion || len(record.Entries) != 2 || !slices.Equal(record.Entries[1].AssetIDs, []int64{11}) {
			t.Fatalf("record %+v", record)
		}
	})
	// 상한을 넘는 이유는 거절하지 않고 줄여 저장하고, 결과에 줄였다고 알린다(12/9 VAmPI: 한국어 이유 301~711바이트로 5번 거절).
	t.Run("long reason is shortened", func(t *testing.T) {
		store := &fakeCoverageStore{endpoints: coverageTestEndpoints()}
		long := strings.Repeat("가", coverageMaxReasonBytes)
		isErr, text := callCoverageTool(t, store, 5, `{"entries":[{"asset_ids":[13],"tried":[],"not_applicable":[{"kinds":["injection","stored_script","ssrf_redirect","path_traversal","user_enumeration"],"reason":"`+long+`"},{"kinds":["mass_assignment","numeric_and_replay","token_handling","known_versions","session_handling","request_forgery","security_config","data_exposure"],"reason":"static file"}]}]}`)
		if isErr || len(store.added) != 1 || !strings.Contains(text, "1 not_applicable or untested reasons were longer than 300 bytes and were cut") {
			t.Fatalf("long reason: err=%v %s", isErr, text)
		}
		got := store.added[0][coveragePayloadKey].(coverageRecord).Entries[0].NotApplicable
		if len(got[0].Reason) > coverageMaxReasonBytes || !utf8.ValidString(got[0].Reason) || !strings.HasSuffix(got[0].Reason, "…") || got[1].Reason != "static file" {
			t.Fatalf("stored reasons %q", got)
		}
	})
	t.Run("planner without intent", func(t *testing.T) {
		store := &fakeCoverageStore{endpoints: coverageTestEndpoints()}
		if isErr, text := callCoverageTool(t, store, 0, `{"entries":[{"asset_ids":[13],"tried":[],`+allNA+`}]}`); isErr || store.intents[0] != 0 {
			t.Fatalf("planner record: %v %s", isErr, text)
		}
	})
	t.Run("store errors", func(t *testing.T) {
		for _, store := range []*fakeCoverageStore{
			{endpointsErr: errors.New("db down")},
			{endpoints: coverageTestEndpoints(), endpointsTruncated: true},
			{endpoints: coverageTestEndpoints(), addErr: errors.New("db down")},
			{endpoints: coverageTestEndpoints(), addErr: db.ErrFactAssetReference},
		} {
			if isErr, text := callCoverageTool(t, store, 5, `{"entries":[{"asset_ids":[13],"tried":[],`+allNA+`}]}`); !isErr || strings.Contains(text, "db down") {
				t.Fatalf("store error accepted or leaked: %v %s", isErr, text)
			}
		}
	})
}

// clampCoverageReason은 상한 안이면 그대로 두고, 넘으면 글자 중간을 자르지 않고 표시를 붙여 상한 안으로 줄인다.
func TestClampCoverageReason(t *testing.T) {
	for name, tc := range map[string]struct {
		in      string
		cut     bool
		wantLen int
	}{
		"short":         {"static file", false, len("static file")},
		"exact limit":   {strings.Repeat("x", coverageMaxReasonBytes), false, coverageMaxReasonBytes},
		"ascii over":    {strings.Repeat("x", coverageMaxReasonBytes+1), true, coverageMaxReasonBytes},
		"korean over":   {strings.Repeat("가", 120), true, 99*3 + len("…")},
		"mixed width":   {"a" + strings.Repeat("가", 120), true, 1 + 98*3 + len("…")},
		"space at edge": {strings.Repeat("x", coverageMaxReasonBytes-len("…")-1) + "  tail", true, coverageMaxReasonBytes - 1},
	} {
		t.Run(name, func(t *testing.T) {
			got, cut := clampCoverageReason(tc.in)
			if cut != tc.cut || len(got) != tc.wantLen || len(got) > coverageMaxReasonBytes || !utf8.ValidString(got) {
				t.Fatalf("clamp(%d bytes) = %d bytes cut=%v %q", len(tc.in), len(got), cut, got)
			}
			if cut && !strings.HasSuffix(got, "…") {
				t.Fatalf("cut reason lacks mark: %q", got)
			}
		})
	}
}

func coverageFact(t *testing.T, record coverageRecord) *db.Node {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"summary": "coverage", coveragePayloadKey: record})
	if err != nil {
		t.Fatal(err)
	}
	return &db.Node{Kind: db.KindFact, Payload: raw}
}

func allKindsExcept(tried ...string) []coverageNotApplicable {
	var rest []string
	for _, k := range coverageKinds {
		if !slices.Contains(tried, k) {
			rest = append(rest, k)
		}
	}
	if len(rest) == 0 {
		return nil
	}
	return []coverageNotApplicable{{Kinds: rest, Reason: "does not apply"}}
}

func sentRequests(requests ...E2HTTPSentRequest) E2HTTPSentRequests {
	return func() ([]E2HTTPSentRequest, bool) { return requests, true }
}

// prove_goal의 그 밖 유형 목표 확인: endpoint마다 유형이 다 기록됐는지, 시도함 endpoint에 이 회차 요청이 있는지 본다.
func TestCoverageGoalRefusal(t *testing.T) {
	withoutCoverageProvenance(t)
	full := coverageRecord{Version: coverageRecordVersion, Entries: []coverageEntry{
		{AssetIDs: []int64{11}, Tried: []string{"injection", "mass_assignment"}, NotApplicable: allKindsExcept("injection", "mass_assignment")},
		{AssetIDs: []int64{12}, Tried: []string{"user_enumeration"}, NotApplicable: allKindsExcept("user_enumeration")},
		{AssetIDs: []int64{13}, Tried: []string{}, NotApplicable: allKindsExcept()},
	}}
	sent := sentRequests(E2HTTPSentRequest{Method: "GET", Path: "/api/items/7"}, E2HTTPSentRequest{Method: "post", Path: "/api/login"})
	for name, tc := range map[string]struct {
		store       *fakeCoverageStore
		sent        E2HTTPSentRequests
		want        []string
		wantAccept  bool
		notContains []string
		unavailable bool
	}{
		"all covered and requested": {store: &fakeCoverageStore{endpoints: coverageTestEndpoints(), facts: []*db.Node{coverageFact(t, full)}}, sent: sent, wantAccept: true},
		// endpoint 자산과 이 회차 진단 요청이 둘 다 0일 때만 받는다(최민준 #1240 조건 2).
		"no endpoints and no requests": {store: &fakeCoverageStore{}, sent: sentRequests(), wantAccept: true},
		"no endpoints but requests": {store: &fakeCoverageStore{}, sent: sent,
			want: []string{"sent diagnostic requests to 2 method and path pairs", "GET /api/items/7;", "POST /api/login;", "insert_assets"}},
		"no endpoints but protected path request": {store: &fakeCoverageStore{}, sent: sentRequests(E2HTTPSentRequest{Method: "PUT"}),
			want: []string{"sent diagnostic requests to 1 method and path pairs", "PUT [path unavailable]", "insert_assets"}},
		"no endpoints, requests unreadable": {store: &fakeCoverageStore{}, sent: func() ([]E2HTTPSentRequest, bool) { return nil, false },
			want: []string{"cannot be confirmed that nothing was tested"}, unavailable: true},
		"no endpoints, no request hook": {store: &fakeCoverageStore{}, want: []string{"request records could not be read"}, unavailable: true},
		"no record": {store: &fakeCoverageStore{endpoints: coverageTestEndpoints()}, sent: sent,
			want: []string{"3 of 3 endpoint assets", "asset 11 GET /api/items/42 (missing: injection, stored_script"}},
		// record_coverage는 항목마다 모든 유형을 받으므로 저장된 불완전 항목은 깨진 기록이다. 일부만 세지 않고 버린다.
		"incomplete stored entry ignored": {store: &fakeCoverageStore{endpoints: coverageTestEndpoints()[:1], facts: []*db.Node{coverageFact(t, coverageRecord{Version: coverageRecordVersion, Entries: []coverageEntry{
			{AssetIDs: []int64{11}, Tried: []string{"injection"}, NotApplicable: []coverageNotApplicable{{Kinds: []string{"stored_script"}, Reason: "x"}}},
		}})}}, sent: sent, want: []string{"1 of 1 endpoint assets", "missing: injection, stored_script, ssrf_redirect"}},
		"union of records covers": {store: &fakeCoverageStore{endpoints: coverageTestEndpoints()[:1], facts: []*db.Node{
			coverageFact(t, coverageRecord{Version: coverageRecordVersion, Entries: []coverageEntry{{AssetIDs: []int64{11}, Tried: []string{"injection"}, NotApplicable: allKindsExcept("injection")}}}),
			coverageFact(t, coverageRecord{Version: coverageRecordVersion, Entries: []coverageEntry{{AssetIDs: []int64{11}, Tried: []string{"mass_assignment"}, NotApplicable: allKindsExcept("mass_assignment")}}}),
		}}, sent: sent, wantAccept: true},
		"tried without request": {store: &fakeCoverageStore{endpoints: coverageTestEndpoints(), facts: []*db.Node{coverageFact(t, full)}},
			sent: sentRequests(E2HTTPSentRequest{Method: "GET", Path: "/api/items/7"}), want: []string{"1 endpoint assets are recorded as tried", "asset 12 POST /api/login"},
			notContains: []string{"asset 11", "asset 13", "lack a coverage record"}},
		// 형식 거절(400·415·422)만 받은 시도함 자산은 시험이 닿지 않았다(작업 68 R7). 거절 글은 요청 없음과 따로 알리고 고쳐
		// 다시 보내거나 untested로 적으라고 한다.
		"tried but every request rejected as malformed": {store: &fakeCoverageStore{endpoints: coverageTestEndpoints(), facts: []*db.Node{coverageFact(t, full)}},
			sent:        sentRequests(E2HTTPSentRequest{Method: "GET", Path: "/api/items/7"}, E2HTTPSentRequest{Method: "POST", Path: "/api/login", Status: 422}, E2HTTPSentRequest{Method: "POST", Path: "/api/login", Status: 400}, E2HTTPSentRequest{Method: "POST", Path: "/api/login", Status: 415}),
			want:        []string{"1 endpoint assets are recorded as tried, but every diagnostic request to them in this run was rejected as malformed", "asset 12 POST /api/login", "send it again, or record those kinds as untested"},
			notContains: []string{"show no diagnostic request", "asset 11", "lack a coverage record"}},
		"rejected then accepted": {store: &fakeCoverageStore{endpoints: coverageTestEndpoints(), facts: []*db.Node{coverageFact(t, full)}},
			sent: sentRequests(E2HTTPSentRequest{Method: "GET", Path: "/api/items/7"}, E2HTTPSentRequest{Method: "POST", Path: "/api/login", Status: 422}, E2HTTPSentRequest{Method: "POST", Path: "/api/login", Status: 500}), wantAccept: true},
		// 401·403은 시험 결과일 수 있고(토큰 처리), 상태를 모르는 요청은 닿은 것으로 친다.
		"auth rejection counts as reached": {store: &fakeCoverageStore{endpoints: coverageTestEndpoints(), facts: []*db.Node{coverageFact(t, full)}},
			sent: sentRequests(E2HTTPSentRequest{Method: "GET", Path: "/api/items/7", Status: 401}, E2HTTPSentRequest{Method: "POST", Path: "/api/login", Status: 403}), wantAccept: true},
		"method differs": {store: &fakeCoverageStore{endpoints: coverageTestEndpoints(), facts: []*db.Node{coverageFact(t, full)}},
			sent: sentRequests(E2HTTPSentRequest{Method: "DELETE", Path: "/api/items/7"}, E2HTTPSentRequest{Method: "POST", Path: "/api/login"}), want: []string{"asset 11 GET /api/items/42"}},
		"wrong version ignored": {store: &fakeCoverageStore{endpoints: coverageTestEndpoints()[2:], facts: []*db.Node{coverageFact(t, coverageRecord{Version: "coverage/v0", Entries: full.Entries})}},
			sent: sent, want: []string{"1 of 1 endpoint assets"}},
		"broken entry ignored": {store: &fakeCoverageStore{endpoints: coverageTestEndpoints()[2:], facts: []*db.Node{coverageFact(t, coverageRecord{Version: coverageRecordVersion, Entries: []coverageEntry{
			{AssetIDs: []int64{13}, Tried: []string{"injection", "injection"}, NotApplicable: allKindsExcept("injection")},
		}})}}, sent: sent, want: []string{"1 of 1 endpoint assets"}},
		"requests unreadable":  {store: &fakeCoverageStore{endpoints: coverageTestEndpoints(), facts: []*db.Node{coverageFact(t, full)}}, sent: func() ([]E2HTTPSentRequest, bool) { return nil, false }, want: []string{"request records could not be read"}, unavailable: true},
		"no request hook":      {store: &fakeCoverageStore{endpoints: coverageTestEndpoints()}, want: []string{"request records could not be read"}, unavailable: true},
		"endpoints truncated":  {store: &fakeCoverageStore{endpoints: coverageTestEndpoints(), endpointsTruncated: true}, sent: sent, want: []string{"more than 5000 endpoint assets"}, unavailable: true},
		"endpoints unreadable": {store: &fakeCoverageStore{endpointsErr: errors.New("secret db detail")}, sent: sent, want: []string{"could not be read"}, notContains: []string{"secret db detail"}, unavailable: true},
		"records truncated":    {store: &fakeCoverageStore{endpoints: coverageTestEndpoints(), facts: []*db.Node{coverageFact(t, full)}, factsTruncated: true}, sent: sent, want: []string{"more than 2000 coverage records"}, unavailable: true},
		"records unreadable":   {store: &fakeCoverageStore{endpoints: coverageTestEndpoints(), factsErr: errors.New("secret db detail")}, sent: sent, want: []string{"coverage records could not be read"}, notContains: []string{"secret db detail"}, unavailable: true},
	} {
		t.Run(name, func(t *testing.T) {
			var store coverageStore
			if tc.store != nil {
				store = tc.store
			}
			v := coverageGoalCheck(store, 7, tc.sent)
			got := v.refusal
			if tc.wantAccept {
				if got != "" || v.signature != "" {
					t.Fatalf("refused: %s", got)
				}
				return
			}
			if !strings.HasPrefix(got, "prove_goal refused for this coverage goal: ") || v.signature == "" || v.unavailable != tc.unavailable {
				t.Fatalf("not refused as expected: %q unavailable=%v", got, v.unavailable)
			}
			for _, w := range tc.want {
				if !strings.Contains(got, w) {
					t.Fatalf("refusal %q lacks %q", got, w)
				}
			}
			for _, w := range tc.notContains {
				if strings.Contains(got, w) {
					t.Fatalf("refusal %q contains %q", got, w)
				}
			}
		})
	}
	t.Run("lists at most ten", func(t *testing.T) {
		var endpoints []db.EndpointAsset
		for i := range 12 {
			endpoints = append(endpoints, db.EndpointAsset{ID: int64(i + 1), URL: fmt.Sprintf("http://target.invalid/p%d", i), Method: "GET"})
		}
		got := coverageGoalCheck(&fakeCoverageStore{endpoints: endpoints}, 7, sent).refusal
		if !strings.Contains(got, "asset 10 ") || strings.Contains(got, "asset 11 ") || !strings.Contains(got, "and 2 more") {
			t.Fatalf("listing: %s", got)
		}
	})
}

// 같은 거절은 결정적으로 센다: 빠진 (자산, 유형) 전체 목록·요청 없는 시도함 목록·전송 수가 같아야 같은 거절이다.
// 그 사이 빠진 목록을 줄이는 기록이나 새 전송이 있으면, 또는 받으면 다시 1부터 센다. 빠진 목록을 그대로 두는 기록은 진전이 아니다. 상한(3번째)에서 사유를 정하고, 확인하지 못한 거절은 사유가 다르다.
func TestCoverageRefusalStreaks(t *testing.T) {
	store := &fakeCoverageStore{endpoints: coverageTestEndpoints()}
	var requests []E2HTTPSentRequest
	sent := func() ([]E2HTTPSentRequest, bool) { return requests, true }
	var streaks coverageRefusalStreaks
	decide := func(goal int64) coverageGoalDecision {
		return decideCoverageGoal(&streaks, goal, coverageGoalCheck(store, 7, sent))
	}
	expect := func(step string, d coverageGoalDecision, repeats int, unresolved string) {
		t.Helper()
		if d.refusal == "" || d.repeats != repeats || d.unresolved != unresolved {
			t.Fatalf("%s: repeats=%d unresolved=%q refusal=%q", step, d.repeats, d.unresolved, d.refusal)
		}
	}
	expect("first", decide(1), 1, "")
	expect("same", decide(1), 2, "")
	expect("other goal counted apart", decide(2), 1, "")
	// 빠진 목록을 줄이는 기록이 생기면 같은 거절이 아니다.
	store.facts = append(store.facts, coverageFact(t, coverageRecord{Version: coverageRecordVersion, Entries: []coverageEntry{
		{AssetIDs: []int64{11}, Tried: []string{}, NotApplicable: allKindsExcept()},
	}}))
	expect("progress record resets", decide(1), 1, "")
	// 빠진 목록을 그대로 두는 기록(모양이 틀려 버려지는 기록 포함)은 기록 수가 늘어도 같은 거절이다(#1268 리뷰).
	store.facts = append(store.facts, coverageFact(t, coverageRecord{Version: coverageRecordVersion, Entries: []coverageEntry{
		{AssetIDs: []int64{11}, Tried: []string{"injection"}, NotApplicable: []coverageNotApplicable{{Kinds: []string{"stored_script"}, Reason: "x"}}},
	}}))
	expect("record without progress counts on", decide(1), 2, "")
	requests = append(requests, E2HTTPSentRequest{Method: "GET", Path: "/unrelated"})
	expect("new request resets", decide(1), 1, "")
	expect("again", decide(1), 2, "")
	expect("limit", decide(1), coverageRefusalRepeatLimit, GoalUnresolvedCoverageIncomplete)
	// 받으면 지운다.
	full := coverageRecord{Version: coverageRecordVersion}
	for _, ep := range coverageTestEndpoints() {
		full.Entries = append(full.Entries, coverageEntry{AssetIDs: []int64{ep.ID}, Tried: []string{}, NotApplicable: allKindsExcept()})
	}
	store.facts = append(store.facts, coverageFact(t, full))
	if d := decide(1); d.refusal != "" || d.repeats != 0 || d.unresolved != "" {
		t.Fatalf("accepted decision: %+v", d)
	}
	store.facts = store.facts[:1]
	expect("after accept", decide(1), 1, "")
	// 확인하지 못한 거절은 coverage_check_unavailable이다.
	store.endpointsErr = errors.New("db down")
	expect("unavailable first", decide(3), 1, "")
	expect("unavailable", decide(3), 2, "")
	expect("unavailable limit", decide(3), coverageRefusalRepeatLimit, GoalUnresolvedCoverageUnavailable)
	// 읽지 못한 거절도 그 사이 전송이 늘면 다시 센다.
	requests = append(requests, E2HTTPSentRequest{Method: "GET", Path: "/more"})
	expect("unavailable new request resets", decide(3), 1, "")
}

// signature는 거절 문장처럼 앞 10개로 자르지 않는다: 11번째 뒤 자산만 다른 두 거절은 문장이 같아도 다른 거절이다. 같은 입력은
// 같은 signature다.
func TestCoverageRefusalSignatureUsesFullList(t *testing.T) {
	endpoints := func(last int64) []db.EndpointAsset {
		var out []db.EndpointAsset
		for i := range int64(11) {
			out = append(out, db.EndpointAsset{ID: i + 1, URL: fmt.Sprintf("http://target.invalid/p%d", i), Method: "GET"})
		}
		return append(out, db.EndpointAsset{ID: last, URL: "http://target.invalid/hidden", Method: "GET"})
	}
	sent := sentRequests()
	a := coverageGoalCheck(&fakeCoverageStore{endpoints: endpoints(12)}, 7, sent)
	again := coverageGoalCheck(&fakeCoverageStore{endpoints: endpoints(12)}, 7, sent)
	b := coverageGoalCheck(&fakeCoverageStore{endpoints: endpoints(13)}, 7, sent)
	if a.signature == "" || a.signature != again.signature {
		t.Fatal("signature not deterministic")
	}
	if a.refusal != b.refusal || a.signature == b.signature {
		t.Fatalf("signature ignores assets past the listing: same text=%v same signature=%v", a.refusal == b.refusal, a.signature == b.signature)
	}
}

// 미결로 닫을 때 남기는 목록: 빠진 표면(메서드·경로·유형)·요청 없는 시도함·자산 없는 요청을 상한까지 싣고 전체 수를 남긴다.
// 확인하지 못한 거절은 원인만 남긴다. 상한 전에는 목록을 만들지 않는다.
func TestCoverageGapRecordAtLimit(t *testing.T) {
	var endpoints []db.EndpointAsset
	for i := range coverageGapRecordLimit + 5 {
		endpoints = append(endpoints, db.EndpointAsset{ID: int64(i + 1), URL: fmt.Sprintf("http://target.invalid/p/%d?q=secret", i), Method: "GET"})
	}
	endpoints = append(endpoints, db.EndpointAsset{ID: 9999, URL: "http://[bad", Method: "POST"})
	var streaks coverageRefusalStreaks
	var d coverageGoalDecision
	for range coverageRefusalRepeatLimit {
		if d.gaps != nil {
			t.Fatal("gaps before the limit")
		}
		d = decideCoverageGoal(&streaks, 1, coverageGoalCheck(&fakeCoverageStore{endpoints: endpoints}, 7, sentRequests()))
	}
	g := d.gaps
	if g == nil || g.Version != CoverageGapVersion || g.Reason != GoalUnresolvedCoverageIncomplete || g.Repeats != coverageRefusalRepeatLimit ||
		g.UncoveredTotal != len(endpoints) || len(g.Uncovered) != coverageGapRecordLimit || g.UnsentTotal != 0 || len(g.Unsent) != 0 {
		t.Fatalf("gap record %+v", g)
	}
	first := g.Uncovered[0]
	if first.AssetID != 1 || first.Method != "GET" || first.Path != "/p/0" || len(first.Missing) != len(coverageKinds) {
		t.Fatalf("first surface %+v", first)
	}
	raw, _ := json.Marshal(g)
	if strings.Contains(string(raw), "secret") {
		t.Fatal("query value stored")
	}
	// 자산 없는 요청
	streaks = coverageRefusalStreaks{}
	for range coverageRefusalRepeatLimit {
		d = decideCoverageGoal(&streaks, 2, coverageGoalCheck(&fakeCoverageStore{}, 7, sentRequests(E2HTTPSentRequest{Method: "put", Path: "/api/orders/7"}, E2HTTPSentRequest{Method: "PUT", Path: "/api/orders/7"})))
	}
	if d.gaps == nil || d.gaps.UnregisteredTotal != 1 || d.gaps.Unregistered[0] != (CoverageGapRequest{Method: "PUT", Path: "/api/orders/7"}) {
		t.Fatalf("unregistered %+v", d.gaps)
	}
	// 보호 값 검사로 경로를 남기지 못한 송신도 송신이다: endpoint 0개여도 받지 않고, 거절 글에는 경로 대신 고정 표시를 쓴다.
	withheld := coverageGoalCheck(&fakeCoverageStore{}, 7, sentRequests(E2HTTPSentRequest{Method: "POST"}))
	if withheld.refusal == "" || withheld.unavailable || !strings.Contains(withheld.refusal, "POST [path unavailable];") || len(withheld.unregistered) != 1 || withheld.unregistered[0].Path != "" {
		t.Fatalf("withheld path send: %+v", withheld)
	}
	withheldRecord := coverageGapRecordOf(withheld, GoalUnresolvedCoverageIncomplete, coverageRefusalRepeatLimit)
	if withheldRecord.UnregisteredTotal != 1 || len(withheldRecord.Unregistered) != 1 || withheldRecord.Unregistered[0] != (CoverageGapRequest{Method: "POST", Path: ""}) {
		t.Fatalf("withheld path record: %+v", withheldRecord)
	}
	withheldJSON, err := json.Marshal(withheldRecord)
	if err != nil || !strings.Contains(string(withheldJSON), `"path":""`) || strings.Contains(string(withheldJSON), "[path unavailable]") {
		t.Fatalf("withheld path JSON: %s, err=%v", withheldJSON, err)
	}
	// 확인하지 못한 거절
	streaks = coverageRefusalStreaks{}
	for range coverageRefusalRepeatLimit {
		d = decideCoverageGoal(&streaks, 3, coverageGoalCheck(&fakeCoverageStore{endpoints: endpoints, factsErr: errors.New("down")}, 7, sentRequests()))
	}
	if d.gaps == nil || d.gaps.Reason != GoalUnresolvedCoverageUnavailable || d.gaps.Cause != "records_unreadable" || d.gaps.UncoveredTotal != 0 {
		t.Fatalf("unavailable %+v", d.gaps)
	}
}

// 모델에 주는 목표 사본에서 미결 목록 칸만 뺀다. 다른 노드·칸은 그대로다.
func TestWithoutCoverageGaps(t *testing.T) {
	goal := &db.Node{ID: 5, Kind: db.KindGoal, Payload: json.RawMessage(`{"text":"t","vulnclass":"x","unresolved_coverage":{"uncovered_total":3}}`)}
	got := withoutCoverageGaps(goal)
	if got == goal || strings.Contains(string(got.Payload), CoverageGapPayloadKey) || !strings.Contains(string(got.Payload), `"text":"t"`) || !strings.Contains(string(goal.Payload), CoverageGapPayloadKey) {
		t.Fatalf("filtered %s / original %s", got.Payload, goal.Payload)
	}
	fact := &db.Node{ID: 6, Kind: db.KindFact, Payload: json.RawMessage(`{"unresolved_coverage":1}`)}
	if withoutCoverageGaps(fact) != fact || withoutCoverageGaps(nil) != nil {
		t.Fatal("non-goal node changed")
	}
}

func TestCoveragePathMatches(t *testing.T) {
	for _, tc := range []struct {
		asset, sent string
		want        bool
	}{
		{"/api/items/42", "/api/items/42", true},
		{"/api/items/42", "/api/items/7", true},
		{"/api/users/0b9c0f2e-5a1d-4c7e-9f00-1a2b3c4d5e6f", "/api/users/7d1f0000-0000-4000-8000-000000000001", true},
		{"/orders/5f8d0d55b54764421b7156c3", "/orders/5f8d0d55b54764421b7156c9", true},
		{"/api/users/alice%40example.com", "/api/users/bob%40example.com", true},
		{"/api/items/%7Bid%7D", "/api/items/abc", true},
		{"/api/items/:id", "/api/items/abc", true},
		{"/api/items/42", "/api/items/abc", false},
		// 자산 쪽 조각도 ID여야 한다: 고정 조각(me)을 시도함으로 적고 ID만 보냈으면 그 자산 요청이 아니다(jsang01 #1240 P3).
		{"/api/users/me", "/api/users/42", false},
		{"/api/items/42", "/api/items/42/edit", false},
		{"/api/items", "/api/users", false},
		{"/api/items/:id", "/api/items/", false},
		{"/", "/", true},
	} {
		if got := coveragePathMatches(tc.asset, tc.sent); got != tc.want {
			t.Fatalf("coveragePathMatches(%q, %q) = %v", tc.asset, tc.sent, got)
		}
	}
	if endpointReachOf(db.EndpointAsset{URL: "http://target.invalid/a/1?x=1"}, []E2HTTPSentRequest{{Method: "PUT", Path: "/a/2"}}) != reachReached {
		t.Fatal("asset without method should match any method, query ignored")
	}
	if endpointReachOf(db.EndpointAsset{URL: "http://target.invalid/a/1", Method: "GET"}, []E2HTTPSentRequest{{Method: "PUT", Path: "/a/2"}}) != reachNone {
		t.Fatal("method must match")
	}
	// 형식 거절만 받았으면 닿지 않았고, 하나라도 다른 응답(상태 모름 포함)이면 닿았다(작업 68 R7).
	if endpointReachOf(db.EndpointAsset{URL: "http://target.invalid/a/1", Method: "POST"}, []E2HTTPSentRequest{{Method: "POST", Path: "/a/1", Status: 400}, {Method: "POST", Path: "/a/2", Status: 422}}) != reachRejected {
		t.Fatal("malformed-only requests must not count as reached")
	}
	// 같은 경로의 다른 메서드 응답은 POST 자산의 형식 거절을 뒤집지 않는다(jsang01 #1274 P3).
	if endpointReachOf(db.EndpointAsset{URL: "http://target.invalid/coupon/validate", Method: "POST"}, []E2HTTPSentRequest{{Method: "POST", Path: "/coupon/validate", Status: 422}, {Method: "GET", Path: "/coupon/validate", Status: 405}}) != reachRejected {
		t.Fatal("different-method 405 must not mark rejected POST asset as reached")
	}
	if endpointReachOf(db.EndpointAsset{URL: "http://target.invalid/a/1", Method: "POST"}, []E2HTTPSentRequest{{Method: "POST", Path: "/a/1", Status: 415}, {Method: "POST", Path: "/a/1"}}) != reachReached {
		t.Fatal("a request with an unknown status counts as reached")
	}
}

func TestCoverageGoalNoEndpointsAndSafeRefusalLabel(t *testing.T) {
	// 끝점이 없어도 전송 기록 훅이 없으면 이 회차 진단 요청이 0인지 알 수 없어 거절한다(최민준 #1240 조건 2). 둘 다 0일 때만
	// 받는 것은 TestCoverageGoalRefusal이 본다.
	if got := coverageGoalCheck(&fakeCoverageStore{}, 7, nil); got.refusal == "" || !got.unavailable {
		t.Fatalf("zero endpoints accepted without request records: %+v", got)
	}
	// 자산 URL 파싱 오류의 원문에는 보호 값이 있을 수 있다. 거절 문장에는 내보내지 않는다.
	const secret = "private-value"
	store := &fakeCoverageStore{endpoints: []db.EndpointAsset{{ID: 11, URL: "http://" + secret + ":%zz@target.invalid/path", Method: "GET"}}}
	got := coverageGoalCheck(store, 7, sentRequests())
	if got.refusal == "" || strings.Contains(got.refusal, secret) || !strings.Contains(got.refusal, "[invalid endpoint URL]") {
		t.Fatalf("unsafe refusal label: %+v", got)
	}
}

// coverageGoalFixture는 실제 PostgreSQL 작업 하나에 endpoint 자산 둘(읽기·정적 파일)과 IDOR·그 밖 유형 고정 목표를 만들고,
// 진단 Planner처럼 확인 함수를 단 ToolSet을 준다. requests는 E② 전송 요청 목록이다.
type coverageGoalFixture struct {
	pg                   *db.DB
	assets               *db.AssetStore
	store                *db.ExplorationStore
	taskID               int64
	read, static         int64
	idor, other, session int64
	fact                 int64
	tools                *ToolSet
	coverage             coverageStore
	requests             []E2HTTPSentRequest
	streaks              coverageRefusalStreaks
}

func newCoverageGoalFixture(t *testing.T, pg *db.DB, ctx context.Context, extra ...GoalSpec) *coverageGoalFixture {
	t.Helper()
	task, err := pg.CreateTask("coverage goal", "synthetic only", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	f := &coverageGoalFixture{pg: pg, assets: pg.Assets(), store: pg.Exploration(task.ExplorationID), taskID: task.ID}
	domain := fmt.Sprintf("coverage-%d.invalid", task.ID)
	if _, err := f.assets.AddAgentScope(task.ID, "root_domain", domain, "test", "agent"); err != nil {
		t.Fatal(err)
	}
	if f.read, err = f.assets.UpsertEndpoint(db.UpsertEndpointReq{URL: "http://" + domain + "/api/items/42", Method: "GET", TaskID: task.ID}); err != nil {
		t.Fatal(err)
	}
	if f.static, err = f.assets.UpsertEndpoint(db.UpsertEndpointReq{URL: "http://" + domain + "/static/app.js", Method: "GET", TaskID: task.ID}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = pg.DeleteTask(task.ID)
		_, _ = f.assets.DeleteByIDs([]int64{f.read, f.static})
		_, _ = pg.Exec("DELETE FROM explorations WHERE id=$1", task.ExplorationID)
	})
	specs := append([]GoalSpec{
		{VulnClass: GoalClassIDOR, Text: "Test IDOR with the test accounts."},
		{VulnClass: GoalClassOtherTypes, Text: "Test other web vulnerability types."},
	}, extra...)
	goals := DecomposeWithFixedGoals(ctx, nil, "", "synthetic task goal", "", nil, f.store, task.ID, false, 0, nil, specs)
	if len(goals) != len(specs) {
		t.Fatalf("fixed goals stored %d", len(goals))
	}
	nodes, _ := f.store.ListByKind(db.KindGoal, 10)
	for _, n := range nodes {
		switch goalVulnClass(n.Payload) {
		case GoalClassIDOR:
			f.idor = n.ID
		case GoalClassOtherTypes:
			f.other = n.ID
		case GoalClassSessionConfig:
			f.session = n.ID
		}
	}
	if f.fact, err = f.store.AddNode(db.KindFact, map[string]any{"summary": "other types tested"}, 5, "confirmed", "worker", nil); err != nil {
		t.Fatal(err)
	}
	f.tools = NewToolSet(f.store, "planner")
	f.tools.SetAssetStore(f.assets, nil)
	f.tools.SetTaskID(task.ID)
	f.tools.goalEvidence = func(string) string { return "" }
	f.coverage = newCoverageDBStore(f.store, f.assets)
	sent := func() ([]E2HTTPSentRequest, bool) { return f.requests, true }
	f.tools.coverageGoal = func(goalID int64) coverageGoalDecision {
		return decideCoverageGoal(&f.streaks, goalID, coverageGoalCheck(f.coverage, task.ID, sent))
	}
	return f
}

func (f *coverageGoalFixture) prove(t *testing.T, ctx context.Context, goal int64) (bool, string) {
	t.Helper()
	input, _ := json.Marshal(map[string]any{"goal_id": goal, "evidence_id": f.fact, "reason": "tested"})
	result, err := f.tools.proveGoal().Call(ctx, input, nil)
	if err != nil {
		t.Fatal(err)
	}
	return result.IsError, fmt.Sprint(result.Content)
}

func (f *coverageGoalFixture) goal(t *testing.T, id int64) (state, reason string) {
	t.Helper()
	if err := f.pg.QueryRow("SELECT state, COALESCE(blocked_reason,'') FROM exploration_nodes WHERE id=$1", id).Scan(&state, &reason); err != nil {
		t.Fatal(err)
	}
	return state, reason
}

func (f *coverageGoalFixture) record(t *testing.T, entries []map[string]any) {
	f.recordFromIntent(t, 0, entries)
}

func (f *coverageGoalFixture) recordFromIntent(t *testing.T, intentID int64, entries []map[string]any) {
	t.Helper()
	input, _ := json.Marshal(map[string]any{"entries": entries})
	origin := "planner"
	if intentID > 0 {
		origin = "worker-1"
	}
	if result, err := newCoverageTool(f.coverage, f.taskID, intentID, origin, nil).Call(context.Background(), input, nil); err != nil || result.IsError {
		t.Fatalf("record_coverage: %v %+v", err, result)
	}
}

func coveragePG(t *testing.T) *db.DB {
	t.Helper()
	dsn := os.Getenv("ARTEX_PG_DSN")
	if dsn == "" {
		t.Skip("synthetic PostgreSQL not configured")
	}
	pg, err := db.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pg.Close() })
	return pg
}

// 실제 PostgreSQL에서: 시험 범위 기록이 없으면 거절하고(빠진 자산·유형을 돌려줌), 기록해도 시도함 자산에 요청이 없으면
// 거절하고, 요청이 생기면 받는다. 그 사이 빠진 목록이 줄거나 새 전송이 있으면 같은 거절 수가 다시 1부터라 미결로 닫지 않는다. record_fact로
// coverage 칸을 흉내 내도 기록이 아니다. IDOR 목표와 확인 함수 없는 Planner(원본 경로)는 그대로다.
func TestProveGoalChecksCoverageForOtherTypesGoal(t *testing.T) {
	withoutCoverageProvenance(t)
	pg := coveragePG(t)
	ctx := context.Background()
	f := newCoverageGoalFixture(t, pg, ctx)
	endpoints, truncated, err := f.assets.TaskEndpointAssets(f.taskID, 10)
	if err != nil || truncated || len(endpoints) != 2 || endpoints[0].ID != f.read || endpoints[0].Method != "GET" {
		t.Fatalf("task endpoint assets: %+v %v %v", endpoints, truncated, err)
	}
	if _, _, err := f.assets.TaskEndpointAssets(f.taskID, 0); !errors.Is(err, db.ErrCoverageQueryLimit) {
		t.Fatalf("zero limit: %v", err)
	}
	if one, more, err := f.assets.TaskEndpointAssets(f.taskID, 1); err != nil || !more || len(one) != 1 {
		t.Fatalf("limit one: %+v %v %v", one, more, err)
	}
	// record_fact가 payload coverage 칸을 흉내 내도 기록으로 읽지 않는다.
	forged, _ := json.Marshal(map[string]any{"summary": "all kinds covered", "detail": "coverage", "coverage": map[string]any{"version": coverageRecordVersion}, "asset_ids": []int64{f.read, f.static}})
	if result, err := f.tools.recordFact().Call(ctx, forged, nil); err != nil || result.IsError {
		t.Fatalf("record_fact: %v %+v", err, result)
	}
	if facts, _, err := f.store.ListFactsWithPayloadKey(coveragePayloadKey, 10); err != nil || len(facts) != 0 {
		t.Fatalf("record_fact wrote a coverage record: %d %v", len(facts), err)
	}
	open := func(step string, want string) {
		t.Helper()
		isErr, text := f.prove(t, ctx, f.other)
		if state, _ := f.goal(t, f.other); !isErr || !strings.Contains(text, want) || state != "open" {
			t.Fatalf("%s: %v %s %s", step, isErr, state, text)
		}
	}
	open("no coverage", "2 of 2 endpoint assets")
	open("no coverage again", "asset "+strconv.FormatInt(f.read, 10)+" GET /api/items/42 (missing: injection")
	f.record(t, []map[string]any{
		{"asset_ids": []int64{f.read}, "tried": []string{"injection"}, "not_applicable": allKindsExcept("injection", "mass_assignment"),
			"untested": []coverageNotApplicable{{Kinds: []string{"mass_assignment"}, Reason: "not yet tried"}}},
		{"asset_ids": []int64{f.static}, "tried": []string{}, "not_applicable": allKindsExcept()},
	})
	open("untested does not close", "missing: mass_assignment")
	f.record(t, []map[string]any{
		// 입력이 있는 자산이라 주입을 해당 없음으로 적을 수 없다(작업 74). 앞 기록의 시도함은 미시험으로 지워지지 않는다.
		{"asset_ids": []int64{f.read}, "tried": []string{"mass_assignment"}, "not_applicable": allKindsExcept("injection", "mass_assignment"),
			"untested": []coverageNotApplicable{{Kinds: []string{"injection"}, Reason: "recorded in the earlier entry"}}},
	})
	open("tried without request", "recorded as tried, but this run's request records show no diagnostic request")
	open("tried without request again", "recorded as tried")
	f.requests = []E2HTTPSentRequest{{Method: "GET", Path: "/static/other.js"}}
	open("unrelated request", "recorded as tried")
	open("unrelated request again", "recorded as tried")
	// IDOR 목표는 이 확인을 거치지 않는다.
	if isErr, text := f.prove(t, ctx, f.idor); isErr {
		t.Fatalf("IDOR goal affected: %s", text)
	}
	f.requests = append(f.requests, E2HTTPSentRequest{Method: "GET", Path: "/api/items/7"})
	if isErr, text := f.prove(t, ctx, f.other); isErr || !f.tools.GoalMet {
		t.Fatalf("covered goal refused: %s", text)
	}
	if state, _ := f.goal(t, f.other); state != "met" {
		t.Fatalf("covered goal state %s", state)
	}
	// 확인 함수가 없는 Planner(원본 경로)는 그대로다.
	plain := NewToolSet(f.store, "planner")
	in, _ := json.Marshal(map[string]any{"goal_id": f.other, "evidence_id": f.fact})
	if result, err := plain.proveGoal().Call(ctx, in, nil); err != nil || result.IsError {
		t.Fatal("원본 prove_goal이 바뀜")
	}
}

// 같은 거절이 그 사이 빠진 목록 변화·새 전송 없이 상한만큼 이어지면 그 밖 유형 목표를 미결(abandoned)로 닫는다. 사유 코드가
// blocked_reason과 진단 로그 goal_closed에 남고, 다른 목표가 다 결론이면 작업을 끝낸다. 닫힌 목표는 다시 증명하지 않는다.
func TestProveGoalClosesOtherTypesGoalAfterRepeatedRefusal(t *testing.T) {
	pg := coveragePG(t)
	logger, err := diagnosticlog.Create(t.TempDir(), "run", 7, "run")
	if err != nil {
		t.Fatal(err)
	}
	ctx := diagnosticlog.With(context.Background(), logger)
	f := newCoverageGoalFixture(t, pg, ctx)
	if isErr, text := f.prove(t, ctx, f.idor); isErr {
		t.Fatalf("IDOR goal: %s", text)
	}
	for i := 1; i < coverageRefusalRepeatLimit; i++ {
		if isErr, _ := f.prove(t, ctx, f.other); !isErr || f.tools.GoalMet {
			t.Fatalf("refusal %d closed the goal", i)
		}
		if state, _ := f.goal(t, f.other); state != "open" {
			t.Fatalf("refusal %d state %s", i, state)
		}
	}
	isErr, text := f.prove(t, ctx, f.other)
	state, reason := f.goal(t, f.other)
	if isErr || state != db.GoalStateAbandoned || reason != GoalUnresolvedCoverageIncomplete || !f.tools.GoalMet ||
		!strings.Contains(text, "closed goal") || !strings.Contains(text, "not a no-vulnerability result") || !strings.Contains(text, "2 of 2 endpoint assets") {
		t.Fatalf("goal not closed unresolved: err=%v state=%s reason=%s met=%v %s", isErr, state, reason, f.tools.GoalMet, text)
	}
	if isErr, text := f.prove(t, ctx, f.other); !isErr || !strings.Contains(text, "closed as unresolved by the host") {
		t.Fatalf("closed goal proved again: %s", text)
	}
	// 닫을 때 시험하지 못한 것 목록이 목표에 남는다(회차 기록·보고서가 읽음). 모델에 주는 list_goals·node_detail에는 없다.
	node, err := f.store.GetNode(f.other)
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]json.RawMessage
	_ = json.Unmarshal(node.Payload, &payload)
	var gaps CoverageGapRecord
	if err := json.Unmarshal(payload[CoverageGapPayloadKey], &gaps); err != nil || gaps.Reason != GoalUnresolvedCoverageIncomplete || gaps.UncoveredTotal != 2 || len(gaps.Uncovered) != 2 ||
		gaps.Uncovered[0].AssetID != f.read || gaps.Uncovered[0].Path != "/api/items/42" || len(gaps.Uncovered[0].Missing) != len(coverageKinds) || payload["text"] == nil {
		t.Fatalf("gap record not stored: %v %s", err, node.Payload)
	}
	for name, tool := range map[string]actool.CoreTool{"list_goals": f.tools.listGoals(), "node_detail": f.tools.nodeDetail()} {
		in, _ := json.Marshal(map[string]any{"id": f.other})
		result, err := tool.Call(ctx, in, nil)
		if out := fmt.Sprint(result.Content); err != nil || result.IsError || strings.Contains(out, CoverageGapPayloadKey) || !strings.Contains(out, "abandoned") {
			t.Fatalf("%s shows the gap record: %v %s", name, err, out)
		}
	}
	if err := logger.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(logger.Path())
	if err != nil {
		t.Fatal(err)
	}
	closed := 0
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var e diagnosticlog.Event
		if json.Unmarshal([]byte(line), &e) != nil {
			t.Fatal("invalid event")
		}
		if e.Event == "goal_closed" {
			closed++
			if e.Component != "agent" || e.ReasonCode != GoalUnresolvedCoverageIncomplete || e.GoalClass != "other" || e.Count != coverageRefusalRepeatLimit || e.Status != "blocked" {
				t.Fatalf("goal_closed event: %+v", e)
			}
		}
	}
	if closed != 1 {
		t.Fatalf("goal_closed events %d", closed)
	}
}

// coverageProofOnce는 첫 요청에 prove_goal 하나를 부르고, 받은 도구 이름을 남긴다.
type coverageProofOnce struct {
	goalProofOnce
	tools []string
}

func (p *coverageProofOnce) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	p.mu.Lock()
	if p.tools == nil {
		for _, tool := range req.Tools {
			p.tools = append(p.tools, tool.Name)
		}
	}
	p.mu.Unlock()
	return p.goalProofOnce.Complete(ctx, req)
}

// 실제 진단 Planner(Plan)가 그 밖 유형 목표 확인과 record_coverage를 싣는다. 자산 저장소·전송 기록이 없는 진단 문맥은 그
// 목표를 받지 않고, 있으면(작업 범위 endpoint 없음) 받는다.
func TestPlannerProveGoalChecksCoverage(t *testing.T) {
	dsn := os.Getenv("ARTEX_PG_DSN")
	if dsn == "" {
		t.Skip("synthetic PostgreSQL not configured")
	}
	pg, err := db.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Close()
	for _, wired := range []bool{false, true} {
		task, err := pg.CreateTask("coverage goal planner", "synthetic only", nil, 0, 0)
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
		provider := &coverageProofOnce{goalProofOnce: goalProofOnce{input: input}}
		planner := NewPlanner(provider, "owned-probe", t.TempDir(), nil, 8192, 4)
		planner.SetNonStreaming(func() bool { return true })
		ctx := WithE2HTTPGoalEvidence(WithE2HTTPPlanning(t.Context()), func(string) string { return "" })
		var assets *db.AssetStore
		if wired {
			assets = pg.Assets()
			ctx = WithE2HTTPSentRequests(ctx, func() ([]E2HTTPSentRequest, bool) { return nil, true })
		}
		met, _, err := planner.Plan(ctx, task.ID, assets, store, "synthetic task goal", nil, nil)
		if err != nil || provider.calls < 2 {
			t.Fatalf("planner round not run: %v calls=%d", err, provider.calls)
		}
		goal, _ := store.GetNode(nodes[0].ID)
		if wired != (met && goal.State == "met") {
			t.Fatalf("wired=%v: met=%v state=%s", wired, met, goal.State)
		}
		if wired != slices.Contains(provider.tools, coverageToolName) {
			t.Fatalf("wired=%v: planner tools %v", wired, provider.tools)
		}
	}
}

// 세 번째 같은 거절 전에 목표가 이미 결론 났으면(예: 다른 prove_goal이 먼저 met으로 닫음) 닫지 못한다. 거절 글만 돌려주고,
// "호스트가 미결로 닫았다"는 글·goal_closed 사건·작업 끝냄이 없다(jsang01 #1240 P3).
func TestProveGoalDoesNotReportCloseOfConcludedGoal(t *testing.T) {
	pg := coveragePG(t)
	logger, err := diagnosticlog.Create(t.TempDir(), "run", 7, "run")
	if err != nil {
		t.Fatal(err)
	}
	ctx := diagnosticlog.With(context.Background(), logger)
	f := newCoverageGoalFixture(t, pg, ctx)
	for i := 1; i < coverageRefusalRepeatLimit; i++ {
		if isErr, _ := f.prove(t, ctx, f.other); !isErr {
			t.Fatalf("refusal %d accepted", i)
		}
	}
	if err := f.store.ProveGoal(f.fact, f.other); err != nil {
		t.Fatal(err)
	}
	isErr, text := f.prove(t, ctx, f.other)
	state, reason := f.goal(t, f.other)
	if !isErr || strings.Contains(text, "closed goal") || !strings.Contains(text, "prove_goal refused") || state != "met" || reason != "" || f.tools.GoalMet {
		t.Fatalf("concluded goal reported closed: err=%v state=%s reason=%s met=%v %s", isErr, state, reason, f.tools.GoalMet, text)
	}
	if err := logger.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(logger.Path())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"goal_closed"`) {
		t.Fatal("goal_closed event for a goal the host did not close")
	}
}

// Planner는 라운드(Plan 호출)를 넘어 같은 거절을 센다: 라운드마다 prove_goal을 한 번씩 거절당하면 상한 라운드에서 목표를
// 미결로 닫고 작업을 끝낸다.
func TestPlannerCountsCoverageRefusalsAcrossRounds(t *testing.T) {
	pg := coveragePG(t)
	task, err := pg.CreateTask("coverage goal rounds", "synthetic only", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	assets := pg.Assets()
	domain := fmt.Sprintf("coverage-rounds-%d.invalid", task.ID)
	if _, err := assets.AddAgentScope(task.ID, "root_domain", domain, "test", "agent"); err != nil {
		t.Fatal(err)
	}
	endpoint, err := assets.UpsertEndpoint(db.UpsertEndpointReq{URL: "http://" + domain + "/api/items/42", Method: "GET", TaskID: task.ID})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = pg.DeleteTask(task.ID)
		_, _ = assets.DeleteByIDs([]int64{endpoint})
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
	ctx := WithE2HTTPSentRequests(WithE2HTTPGoalEvidence(WithE2HTTPPlanning(t.Context()), func(string) string { return "" }), func() ([]E2HTTPSentRequest, bool) { return nil, true })
	for round := 1; round <= coverageRefusalRepeatLimit; round++ {
		provider.mu.Lock()
		provider.calls = 0
		provider.mu.Unlock()
		met, _, err := planner.Plan(ctx, task.ID, assets, store, "synthetic task goal", nil, nil)
		if err != nil || provider.calls < 2 {
			t.Fatalf("round %d not run: %v calls=%d", round, err, provider.calls)
		}
		var state, reason string
		if err := pg.QueryRow("SELECT state, COALESCE(blocked_reason,'') FROM exploration_nodes WHERE id=$1", nodes[0].ID).Scan(&state, &reason); err != nil {
			t.Fatal(err)
		}
		last := round == coverageRefusalRepeatLimit
		if last != (state == db.GoalStateAbandoned && reason == GoalUnresolvedCoverageIncomplete && met) || !last && state != "open" {
			t.Fatalf("round %d: state=%s reason=%s met=%v", round, state, reason, met)
		}
	}
}

// 두 진단 프로필은 record_coverage를 bound 판으로만 채운다. Worker는 후보 도구 다음, Planner는 prove_goal 다음이다. 저장소가
// 없으면 도구를 만들지 않는다.
func TestDiagnosisProfilesPlaceRecordCoverage(t *testing.T) {
	if newCoverageTool(nil, 7, 0, "planner", nil) != nil || newCoverageTool(&fakeCoverageStore{}, 0, 0, "planner", nil) != nil || newCoverageTool(&fakeCoverageStore{}, 7, 0, "", nil) != nil {
		t.Fatal("record_coverage built without store, task or origin")
	}
	record := newCoverageTool(&fakeCoverageStore{}, 7, 0, "planner", nil)
	for _, tc := range []struct {
		profile toolProfile
		bound   map[string]actool.CoreTool
		after   string
	}{
		{diagnosisWorkerProfile, map[string]actool.CoreTool{"Bash": e2WorkerFixtureTool("Bash", nil), "submit_diagnostic_candidate": e2WorkerFixtureTool("submit_diagnostic_candidate", nil), coverageToolName: record}, "submit_diagnostic_candidate"},
		{diagnosisPlannerProfile, map[string]actool.CoreTool{coverageToolName: record}, "prove_goal"},
	} {
		base := []actool.CoreTool{e2WorkerFixtureTool("prove_goal", nil), e2WorkerFixtureTool(coverageToolName, nil)}
		tools, err := tc.profile.selectTools(base, tc.bound, nil)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, tool := range tools {
			names = append(names, tool.Name())
		}
		i := slices.Index(names, coverageToolName)
		if i < 1 || names[i-1] != tc.after || tools[i] != record {
			t.Fatalf("%s: tools %v", tc.profile.name, names)
		}
		without, err := tc.profile.selectTools(base, map[string]actool.CoreTool{"Bash": e2WorkerFixtureTool("Bash", nil)}, nil)
		if tc.profile.name == diagnosisPlannerProfile.name {
			without, err = tc.profile.selectTools(base, nil, nil)
		}
		if err != nil {
			t.Fatal(err)
		}
		for _, tool := range without {
			if tool.Name() == coverageToolName {
				t.Fatalf("%s: base record_coverage selected", tc.profile.name)
			}
		}
	}
}

// withoutCoverageProvenance는 tried 출처 하한(작업 84 3바퀴)을 끈다. 이 묶음을 쓰는 시험은 출처와 무관한 규칙(하한·제외·거절
// 글)을 보고, 기록·요청에 의도를 싣지 않는다. 출처 하한은 diagnostic_coverage_provenance_test.go가 본다.
func withoutCoverageProvenance(t *testing.T) {
	t.Helper()
	t.Setenv(CoverageTriedProvenanceEnv, "off")
}
