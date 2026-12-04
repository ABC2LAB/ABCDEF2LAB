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
	in.ObservedPaths = map[string]string{"candidate-call-c1-attempt-1": "/api/users/42"}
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
