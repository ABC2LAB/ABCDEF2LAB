package remediation

import (
	"encoding/json"
	"strings"
	"testing"
)

// 표시 사본에만 실제 요청 경로가 붙고, 원본 맥락·입력 해시·모델 입력·상충 검사 값(Endpoint)은 그대로다.
func TestWithObservedPathsIsDisplayOnly(t *testing.T) {
	in := sample()
	in.Context = Context{Source: "observed", Observations: []ContextObservation{
		{Method: "GET", Endpoint: "GET /api/users/{resource}", Source: "observed", EvidenceRef: "candidate-call-c1-attempt-1", RunID: "run-1", CallID: "c1", StepID: "attempt-1", DependsOn: []string{"attempt-0"}},
		{Method: "GET", Endpoint: "GET /api/{segment}/{resource}", Source: "observed", EvidenceRef: "candidate-call-c1-attempt-2", RunID: "run-1", CallID: "c1", StepID: "attempt-2"},
		{Source: "inferred", Observation: "모델 해석", EvidenceRef: "candidate-call-c1-attempt-1", StepID: "candidate-interpretation"},
	}}
	before, err := Build(in)
	if err != nil {
		t.Fatal(err)
	}
	in.ObservedPaths = map[string]ObservedDisplay{"candidate-call-c1-attempt-1": {Path: "/api/users/42", Observation: "표시 글", Replaces: "저장 글"}}
	after, err := Build(in)
	if err != nil {
		t.Fatal(err)
	}
	if before.InputDigest != after.InputDigest || before.AIPrompt != after.AIPrompt {
		t.Fatal("표시 전용 경로가 입력 해시나 모델 입력에 들어감")
	}
	raw, _ := json.Marshal(in)
	if strings.Contains(string(raw), "/api/users/42") {
		t.Fatal("표시 전용 경로가 저장 직렬화에 들어감")
	}

	shown := in.Context.WithObservedPaths(in.ObservedPaths)
	if got := shown.Observations[0]; got.ObservedEndpoint != "GET /api/users/42" || got.Endpoint != "GET /api/users/{resource}" || got.ShownEndpoint() != "GET /api/users/42" {
		t.Fatalf("관측 행 표시 경로: %+v", got)
	}
	if got := shown.Observations[1]; got.ObservedEndpoint != "" || got.ShownEndpoint() != "GET /api/{segment}/{resource}" {
		t.Fatalf("원문 없는 행은 일반화 경로 그대로여야 함: %+v", got)
	}
	if shown.Observations[2].ObservedEndpoint != "" {
		t.Fatal("추정 행에 실제 경로가 붙음")
	}
	if in.Context.Observations[0].ObservedEndpoint != "" {
		t.Fatal("원본 맥락이 바뀜")
	}
	shown.Observations[0].DependsOn[0] = "changed"
	if in.Context.Observations[0].DependsOn[0] != "attempt-0" {
		t.Fatal("사본이 원본 슬라이스를 공유함")
	}
	if c := in.Context.WithObservedPaths(nil); len(c.Observations) != 3 || c.Observations[0].ObservedEndpoint != "" {
		t.Fatal("경로가 없으면 원본 그대로여야 함")
	}
}

// 관찰 글은 저장 글이 E②가 만든 일반화 요약과 정확히 같을 때만 원문 경로로 쓴 같은 요약으로 보인다. 다른 글은 그대로다.
func TestWithObservedPathsShowsSameSummaryWithTarget(t *testing.T) {
	generalized := "실제 통제 요청 GET /api/users/{resource}: 전송 시도=true, HTTP 상태=200."
	c := Context{Observations: []ContextObservation{
		{Method: "GET", Endpoint: "GET /api/users/{resource}", Observation: generalized, Source: "observed", EvidenceRef: "r1"},
		{Method: "GET", Endpoint: "GET /api/users/{resource}", Observation: "사람이 고친 글", Source: "observed", EvidenceRef: "r2"},
	}}
	display := ObservedDisplay{Path: "/api/users/42?x=1", Observation: "실제 통제 요청 GET /api/users/42?x=1: 전송 시도=true, HTTP 상태=200.", Replaces: generalized}
	shown := c.WithObservedPaths(map[string]ObservedDisplay{"r1": display, "r2": display})
	if got := shown.Observations[0]; got.Observation != display.Observation || got.ObservedEndpoint != "GET /api/users/42?x=1" {
		t.Fatalf("원문 요약: %+v", got)
	}
	if got := shown.Observations[1]; got.Observation != "사람이 고친 글" || got.ObservedEndpoint != "GET /api/users/42?x=1" {
		t.Fatalf("다른 글을 바꿈: %+v", got)
	}
	if c.Observations[0].Observation != generalized {
		t.Fatal("원본 관찰 글이 바뀜")
	}
	if (ObservedDisplay{Path: "/x", Observation: "새 글"}).ShownObservation("") != "" {
		t.Fatal("바꿀 글(Replaces) 없이 바꿈")
	}
}
