package agent

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
)

// 작업 63 R8: 적용되지만 이 기록에서 시험하지 않은 유형은 untested로 받고, 목표 확인에서는 빠진 유형으로 남긴다.
// 12/9 흐름 확인 체인(e612e872)에서 "다른 인텐트에서 다룸"·"고의 미실행"·정책 차단이 not_applicable로 들어가 목표가 닫혔다.

// untested도 not_applicable처럼 유형마다 한 곳만, 이유와 유형을 갖춰야 저장된다.
func TestRecordCoverageUntestedEntries(t *testing.T) {
	restNA := func(except ...string) string {
		raw, _ := json.Marshal(allKindsExcept(except...))
		return string(raw)
	}
	for name, tc := range map[string]struct{ input, want string }{
		"tried and untested": {`{"entries":[{"asset_ids":[11],"tried":["injection"],"untested":[{"kinds":["injection"],"reason":"later"}],"not_applicable":` + restNA("injection") + `}]}`,
			`kind "injection" appears more than once`},
		"not_applicable and untested": {`{"entries":[{"asset_ids":[11],"tried":[],"untested":[{"kinds":["ssrf_redirect"],"reason":"later"}],"not_applicable":` + restNA() + `}]}`,
			`kind "ssrf_redirect" appears more than once`},
		"untested empty reason": {`{"entries":[{"asset_ids":[11],"tried":["injection"],"untested":[{"kinds":["mass_assignment"],"reason":" "}],"not_applicable":` + restNA("injection", "mass_assignment") + `}]}`,
			"each untested item needs a non-empty reason"},
		"untested without kinds": {`{"entries":[{"asset_ids":[11],"tried":["injection"],"untested":[{"kinds":[],"reason":"later"}],"not_applicable":` + restNA("injection") + `}]}`,
			"each untested item needs kinds"},
	} {
		t.Run(name, func(t *testing.T) {
			store := &fakeCoverageStore{endpoints: coverageTestEndpoints()}
			isErr, text := callCoverageTool(t, store, 5, tc.input)
			if !isErr || !strings.Contains(text, tc.want) || len(store.added) != 0 {
				t.Fatalf("want refusal %q, got err=%v %s (stored %d)", tc.want, isErr, text, len(store.added))
			}
		})
	}

	t.Run("stored and still incomplete", func(t *testing.T) {
		store := &fakeCoverageStore{endpoints: coverageTestEndpoints()[:1]}
		long := strings.Repeat("나", coverageMaxReasonBytes)
		isErr, text := callCoverageTool(t, store, 5, `{"entries":[{"asset_ids":[11],"tried":["injection"],"untested":[{"kinds":["mass_assignment","numeric_and_replay"],"reason":"`+long+`"}],"not_applicable":`+restNA("injection", "mass_assignment", "numeric_and_replay")+`}]}`)
		// 저장은 되지만 untested 유형이 남아 그 endpoint는 아직 완전하지 않다.
		if isErr || len(store.added) != 1 || !strings.Contains(text, "1 of 1 endpoint assets of this task still lack") ||
			!strings.Contains(text, "1 reasons or signal notes were longer than 300 bytes") {
			t.Fatalf("stored: err=%v %s", isErr, text)
		}
		entry := store.added[0][coveragePayloadKey].(coverageRecord).Entries[0]
		if len(entry.Untested) != 1 || !slices.Equal(entry.Untested[0].Kinds, []string{"mass_assignment", "numeric_and_replay"}) ||
			len(entry.Untested[0].Reason) > coverageMaxReasonBytes || !strings.HasSuffix(entry.Untested[0].Reason, "…") {
			t.Fatalf("stored untested %+v", entry.Untested)
		}
	})
}

func TestRecordCoverageFillsOmittedKindsAsUntested(t *testing.T) {
	store := &fakeCoverageStore{endpoints: coverageTestEndpoints()[2:]}
	na, _ := json.Marshal(allKindsExcept("mass_assignment"))
	isErr, reply := callCoverageTool(t, store, 5, `{"entries":[{"asset_ids":[13],"tried":[],"not_applicable":`+string(na)+`}]}`)
	if isErr || !strings.Contains(reply, "entries[0]: mass_assignment") || len(store.added) != 1 {
		t.Fatalf("omitted kind: err=%v reply=%s stored=%d", isErr, reply, len(store.added))
	}
	entry := store.added[0][coveragePayloadKey].(coverageRecord).Entries[0]
	if len(entry.Untested) != 1 || !slices.Equal(entry.Untested[0].Kinds, []string{"mass_assignment"}) || entry.Untested[0].Reason != "not listed in this entry" {
		t.Fatalf("stored omission: %+v", entry)
	}
	v := coverageGoalCheck(store, 7, sentRequests())
	if len(v.uncovered) != 1 || !slices.Equal(v.uncovered[0].missing, []string{"mass_assignment"}) {
		t.Fatalf("omission closed goal: %+v", v)
	}
}

// 스키마가 untested 칸과 이유 상한을 모델에 보인다. 도구 설명은 not_applicable을 진짜 비적용으로 좁히고 untested를 빠진 유형으로 말한다.
func TestRecordCoverageSchemaShowsUntested(t *testing.T) {
	tool := newCoverageTool(&fakeCoverageStore{endpoints: coverageTestEndpoints()}, 7, 5, "worker-1", nil)
	raw, err := json.Marshal(tool.InputSchema())
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Properties struct {
			Entries struct {
				Items struct {
					Properties map[string]struct {
						Items struct {
							Properties map[string]struct {
								Description string `json:"description"`
							} `json:"properties"`
							Required []string `json:"required"`
						} `json:"items"`
					} `json:"properties"`
				} `json:"items"`
			} `json:"entries"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	untested, ok := schema.Properties.Entries.Items.Properties["untested"]
	if !ok || !slices.Equal(untested.Items.Required, []string{"kinds", "reason"}) ||
		!strings.Contains(untested.Items.Properties["reason"].Description, "at most 300 bytes") {
		t.Fatalf("untested schema: %s", raw)
	}
	if reason := untested.Items.Properties["reason"].Description; reason != coverageUntestedReasonDescription ||
		!strings.Contains(reason, "Why these applicable kinds were not tested in this record") {
		t.Fatalf("untested reason description %q", reason)
	}
	signals, ok := schema.Properties.Entries.Items.Properties["signals"]
	if !ok || !slices.Equal(signals.Items.Required, []string{"kinds", "note"}) ||
		signals.Items.Properties["note"].Description != coverageSignalNoteDescription {
		t.Fatalf("signals schema: %s", raw)
	}
	// 해당 없음은 목표 문장(goalOtherTypesCoverage: "does not occur on the discovered surface, or that the approved methods
	// cannot reach, needs no test")과 같은 두 경우다. 승인 범위가 막는 유형을 untested로 보내면 목표 문장과 어긋난다(#1268 리뷰).
	na := schema.Properties.Entries.Items.Properties["not_applicable"].Items.Properties["reason"].Description
	if na != coverageReasonDescription || !strings.Contains(na, "the approved methods cannot reach it") {
		t.Fatalf("not_applicable reason description %q", na)
	}
	for _, want := range []string{"not_applicable gives kinds that need no test on these endpoints", "the kind does not occur there, or the approved methods cannot reach it",
		"untested gives kinds that apply and the approved methods can reach but that this record did not test", "still counts as missing for the goal"} {
		if !strings.Contains(coverageToolDescription, want) {
			t.Fatalf("description lacks %q", want)
		}
	}
	if strings.Contains(coverageToolDescription, "blocked by the approval") {
		t.Fatalf("description still sends approval-blocked kinds to untested")
	}
}

// 목표 확인: untested 유형은 빠진 유형으로 거절 글·미결 목록에 남고, 뒤 기록이 tried로 적으면 채워진다. 옛 기록(칸 없음)은 그대로 읽힌다.
func TestCoverageGoalTreatsUntestedAsMissing(t *testing.T) {
	withoutCoverageProvenance(t)
	sent := sentRequests(E2HTTPSentRequest{Method: "GET", Path: "/api/items/7"})
	endpoints := coverageTestEndpoints()[:1]
	deferred := coverageRecord{Version: coverageRecordVersion, Entries: []coverageEntry{{AssetIDs: []int64{11}, Tried: []string{"injection"},
		Untested:      []coverageNotApplicable{{Kinds: []string{"mass_assignment"}, Reason: "left to another intent"}},
		NotApplicable: allKindsExcept("injection", "mass_assignment")}}}

	store := &fakeCoverageStore{endpoints: endpoints, facts: []*db.Node{coverageFact(t, deferred)}}
	v := coverageGoalCheck(store, 7, sent)
	if v.unavailable || !strings.Contains(v.refusal, "asset 11 GET /api/items/42 (missing: mass_assignment)") ||
		!strings.Contains(v.refusal, "Kinds recorded as untested are listed as missing") {
		t.Fatalf("untested accepted or not listed: %q", v.refusal)
	}
	if len(v.uncovered) != 1 || !slices.Equal(v.uncovered[0].missing, []string{"mass_assignment"}) {
		t.Fatalf("gap list %+v", v.uncovered)
	}
	if gap := coverageGapRecordOf(v, GoalUnresolvedCoverageIncomplete, coverageRefusalRepeatLimit); gap == nil || len(gap.Uncovered) != 1 ||
		!slices.Equal(gap.Uncovered[0].Missing, []string{"mass_assignment"}) {
		t.Fatalf("unresolved record %+v", gap)
	}
	var streaks coverageRefusalStreaks
	if d := decideCoverageGoal(&streaks, 5, v); d.repeats != 1 || d.unresolved != "" {
		t.Fatalf("first refusal %+v", d)
	}
	if d := decideCoverageGoal(&streaks, 5, coverageGoalCheck(store, 7, sent)); d.repeats != 2 || d.unresolved != "" {
		t.Fatalf("same refusal %+v", d)
	}
	// 빠진 유형을 그대로 두는 새 untested 기록은 진전이 아니다. 기록 수로 다시 1부터 세면 거절 → 깨움 → 또 untested가
	// 시간 상한까지 돈다(#1268 리뷰). 그래서 같은 거절로 이어 세어 세 번째에 미결로 닫는다.
	store.facts = append(store.facts, coverageFact(t, deferred))
	if d := decideCoverageGoal(&streaks, 5, coverageGoalCheck(store, 7, sent)); d.repeats != coverageRefusalRepeatLimit || d.unresolved != GoalUnresolvedCoverageIncomplete || d.gaps == nil ||
		!slices.Equal(d.gaps.Uncovered[0].Missing, []string{"mass_assignment"}) {
		t.Fatalf("untested-only record reset the refusal streak or did not close unresolved %+v", d)
	}
	// 새 E② 송신은 빠진 유형을 시험하러 간 Worker의 진전일 수 있어 여전히 다시 1부터 센다(계약 §5·§5-1).
	var fresh coverageRefusalStreaks
	if d := decideCoverageGoal(&fresh, 5, coverageGoalCheck(store, 7, sent)); d.repeats != 1 {
		t.Fatalf("first refusal %+v", d)
	}
	more := sentRequests(E2HTTPSentRequest{Method: "GET", Path: "/api/items/7"}, E2HTTPSentRequest{Method: "POST", Path: "/api/items/7"})
	if d := decideCoverageGoal(&fresh, 5, coverageGoalCheck(store, 7, more)); d.repeats != 1 || d.unresolved != "" {
		t.Fatalf("new E2 request did not reset refusal streak %+v", d)
	}

	later := coverageRecord{Version: coverageRecordVersion, Entries: []coverageEntry{{AssetIDs: []int64{11}, Tried: []string{"mass_assignment"},
		NotApplicable: allKindsExcept("mass_assignment")}}}
	if v := coverageGoalCheck(&fakeCoverageStore{endpoints: endpoints, facts: []*db.Node{coverageFact(t, deferred), coverageFact(t, later)}}, 7, sent); v.refusal != "" {
		t.Fatalf("later tried record did not fill untested: %q", v.refusal)
	}

	old := &db.Node{Kind: db.KindFact, Payload: json.RawMessage(`{"summary":"coverage","coverage":{"version":"coverage/v1","entries":[{"asset_ids":[11],"tried":["injection"],` +
		`"not_applicable":[{"kinds":["stored_script","ssrf_redirect","path_traversal","user_enumeration","mass_assignment","numeric_and_replay","token_handling","known_versions","session_handling","request_forgery","security_config","data_exposure"],"reason":"read-only lookup"}]}]}}`)}
	if v := coverageGoalCheck(&fakeCoverageStore{endpoints: endpoints, facts: []*db.Node{old}}, 7, sent); v.refusal != "" {
		t.Fatalf("record without untested field not read: %q", v.refusal)
	}
}

func TestCoverageStoredUntestedInvalidShapeIgnored(t *testing.T) {
	entry := coverageEntry{AssetIDs: []int64{11}, Tried: []string{"injection"},
		NotApplicable: allKindsExcept("injection"),
		Untested:      []coverageNotApplicable{{Kinds: []string{"mass_assignment"}, Reason: "later"}}}
	v := coverageGoalCheck(&fakeCoverageStore{endpoints: coverageTestEndpoints()[:1], facts: []*db.Node{
		coverageFact(t, coverageRecord{Version: coverageRecordVersion, Entries: []coverageEntry{entry}}),
	}}, 7, sentRequests(E2HTTPSentRequest{Method: "GET", Path: "/api/items/7"}))
	if len(v.uncovered) != 1 || !slices.Equal(v.uncovered[0].missing, coverageKinds) {
		t.Fatalf("invalid stored entry counted toward coverage: %+v", v.uncovered)
	}
}

// 다른 유형만 덧붙인 뒤 기록에서 빠진 주입은 모델의 명시적 철회가 아니다.
func TestCoverageOmittedInjectionDoesNotWithdrawPreviousTry(t *testing.T) {
	first, _ := normalizeCoverageEntry(coverageEntry{AssetIDs: []int64{11}, Tried: slices.Clone(coverageKinds)})
	later, _ := normalizeCoverageEntry(coverageEntry{AssetIDs: []int64{11}, Tried: []string{"stored_script"}})
	if len(later.Untested) != 1 || later.Untested[0].Reason != coverageOmittedReason ||
		!slices.Contains(later.Untested[0].Kinds, coverageInputKind) {
		t.Fatalf("omitted injection not recorded: %+v", later)
	}
	records := []coverageRecord{
		{Version: coverageRecordVersion, Entries: []coverageEntry{first}},
		{Version: coverageRecordVersion, Entries: []coverageEntry{later}},
	}
	if got := coverageByEndpoint(records)[11]; got == nil || got.injectionUntestedLast {
		t.Fatalf("omitted injection withdrew previous try: %+v", got)
	}

	explicit, _ := normalizeCoverageEntry(coverageEntry{
		AssetIDs: []int64{11}, Tried: []string{"stored_script"},
		Untested: []coverageNotApplicable{{Kinds: []string{coverageInputKind}, Reason: "deferred by model"}},
	})
	records[1].Entries[0] = explicit
	if got := coverageByEndpoint(records)[11]; got == nil || !got.injectionUntestedLast {
		t.Fatalf("explicit untested injection did not withdraw previous try: %+v", got)
	}
}
