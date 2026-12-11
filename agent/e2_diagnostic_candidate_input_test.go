package agent

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
)

// 후보 입력 형식 오류는 빠진 칸·모르는 칸을 이름으로 알린다(작업 84 1바퀴). 12/12 Qwen4 회차에서 코드만 받은 모델이 같은
// 실수를 되풀이해 후보 묶음 6개를 저장하지 못했다.
func TestCandidateInputProblemNamesFields(t *testing.T) {
	f := newClaimFixtureWithoutLog(t)
	call := func(input string) (bool, string) {
		t.Helper()
		result, err := f.tool.Call(f.ctx, json.RawMessage(input), nil)
		if err != nil {
			t.Fatal(err)
		}
		return result.IsError, result.Flatten()
	}
	cases := []struct {
		name, input string
		want        []string
	}{
		{"필수 칸 둘 빠짐", `{"call_ref":"multi-call","vulnclass":"SQL injection"}`,
			[]string{"diagnostic_candidate_input_invalid: missing required fields name, summary.", "Nothing was recorded"}},
		{"모르는 칸", `{"call_ref":"multi-call","vulnclass":"SQL injection","name":"합성 후보","summary":"관찰","summary_note":"x"}`,
			[]string{`unknown field "summary_note"`, "allowed fields: access_kind, call_ref, claimed_attempt_ref"}},
		{"형식 틀림", `{"call_ref":"multi-call","vulnclass":7,"name":"합성 후보","summary":"관찰"}`,
			[]string{"vulnclass: expected string"}},
		{"call_ref 빔·시도 없음", `{"vulnclass":"SQL injection","name":"합성 후보","summary":"관찰"}`,
			[]string{"missing required field call_ref.", "call_ref is the call_ref of the Bash call of this intent"}},
		// 두 호출에 같은 시도 참조가 있으면 어느 호출인지 정할 수 없어 채우지 않는다.
		{"call_ref 빔·시도 모호", `{"vulnclass":"SQL injection","name":"합성 후보","summary":"관찰","claimed_attempt_ref":"attempt-/books/v1/quartz-atlas"}`,
			[]string{"missing required field call_ref."}},
		{"call_ref 빔·시도 없는 참조", `{"call_ref":" ","vulnclass":"SQL injection","name":"합성 후보","summary":"관찰","claimed_attempt_ref":"attempt-none"}`,
			[]string{"missing required field call_ref."}},
		{"필수 칸 null과 공백", `{"call_ref":null,"vulnclass":" ","name":"합성 후보","summary":"관찰"}`,
			[]string{"missing required fields call_ref, vulnclass."}},
		{"JSON 객체 아님", `["call_ref"]`, []string{"must be one JSON object"}},
	}
	for _, c := range cases {
		isErr, text := call(c.input)
		if !isErr {
			t.Fatalf("%s: 거절되지 않음: %s", c.name, text)
		}
		for _, w := range c.want {
			if !strings.Contains(text, w) {
				t.Fatalf("%s: 거절 글에 %q 없음: %s", c.name, w, text)
			}
		}
		if strings.Contains(text, "관찰") || strings.Contains(text, "합성 후보") {
			t.Fatalf("%s: 거절 글이 입력 값을 되풀이함: %s", c.name, text)
		}
	}
	if len(f.store.candidates) != 0 {
		t.Fatalf("거절한 제출이 저장됨: %d건", len(f.store.candidates))
	}
}

// 다른 의도의 신뢰 결과와 도구 출력 문장은 이 의도의 근거 호출로 등록되지 않아야 한다.
func TestCandidateCallRefFromAttemptStaysWithinIntent(t *testing.T) {
	f := newClaimFixtureWithoutLog(t)
	otherAttempt := "attempt-other-intent"
	f.state.observeDiagnostic(f.execution, f.binding.IntentID, "curl", e2runner.Result{
		ToolOutput: `{"trusted":{"call":{"observations":[{"attempt_ref":"` + otherAttempt + `"}]}}}`,
		Trusted: e2runner.TrustedResult{
			Execution: f.execution.SnapshotForIntent(f.binding.IntentID + 1),
			Call:      e2proxy.CallResult{IntentID: f.binding.IntentID + 1, CallRef: "other-intent", Observations: []e2proxy.HTTPObservation{{AttemptRef: otherAttempt}}},
		},
	})
	if _, ok := f.state.observations["other-intent"]; ok {
		t.Fatal("다른 의도의 호출이 근거로 등록됨")
	}
	f.state.observeDiagnostic(f.execution, f.binding.IntentID, "curl", e2runner.Result{
		ToolOutput: `{"trusted":{"call":{"observations":[{"attempt_ref":"` + otherAttempt + `"}]}}}`,
		Trusted: e2runner.TrustedResult{
			Execution: f.execution.SnapshotForIntent(f.binding.IntentID),
			Call:      e2proxy.CallResult{IntentID: f.binding.IntentID, CallRef: "untrusted-output"},
		},
	})
	input := json.RawMessage(`{"vulnclass":"IDOR","name":"합성 후보","summary":"관찰","claimed_attempt_ref":"` + otherAttempt + `"}`)
	result, err := f.tool.Call(f.ctx, input, nil)
	if err != nil || !result.IsError || !strings.Contains(result.Flatten(), "missing required field call_ref") {
		t.Fatalf("다른 의도의 시도로 call_ref를 채움: %v %s", err, result.Flatten())
	}
	if len(f.store.candidates) != 0 {
		t.Fatal("다른 의도의 시도로 후보가 저장됨")
	}
}

// call_ref 없이 지목한 시도만 준 제출은, 그 시도가 이 의도의 근거 호출 하나에만 있으면 그 호출로 저장한다. 시도 참조는 호스트가
// 기록한 관찰에서만 찾으므로 모델이 없는 호출을 가리킬 수 없다.
func TestCandidateCallRefFromAttemptRef(t *testing.T) {
	f := newClaimFixtureWithoutLog(t)
	for i, input := range []string{
		`{"vulnclass":"IDOR","name":"합성 후보","summary":"관찰","access_kind":"object_level","claimed_attempt_ref":"attempt-/books/v1/other-book"}`,
		`{"call_ref":"","vulnclass":"IDOR two","name":"합성 후보","summary":"관찰","access_kind":"object_level","claimed_attempt_ref":"attempt-/books/v1/other-book"}`,
		`{"call_ref":"  ","vulnclass":"IDOR three","name":"합성 후보","summary":"관찰","access_kind":"object_level","claimed_attempt_ref":"attempt-/books/v1/other-book"}`,
	} {
		result, err := f.tool.Call(f.ctx, json.RawMessage(input), nil)
		if err != nil || result.IsError {
			t.Fatalf("%d: 시도로 call_ref를 채우지 않음: %v %s", i, err, result.Flatten())
		}
		if !strings.Contains(result.Flatten(), "call_ref was missing, so it was taken from the call of this intent that holds claimed_attempt_ref") {
			t.Fatalf("%d: 채운 사실을 알리지 않음: %s", i, result.Flatten())
		}
		c := f.saved(i + 1)
		if c.CallRef != "multi-call" || c.ClaimedAttemptRef != "attempt-/books/v1/other-book" || c.ClaimedPath != "/books/v1/other-book" {
			t.Fatalf("%d: 채운 근거 호출·주장이 다름: %+v", i, c)
		}
	}
	// call_ref를 준 제출은 시도로 바꾸지 않는다(안내도 없음).
	result, err := f.tool.Call(f.ctx, json.RawMessage(`{"call_ref":"single-call","vulnclass":"IDOR four","name":"합성 후보","summary":"관찰","access_kind":"object_level","claimed_attempt_ref":"attempt-/books/v1/other-book"}`), nil)
	if err != nil || result.IsError || strings.Contains(result.Flatten(), "call_ref was missing") {
		t.Fatalf("call_ref를 준 제출을 바꿈: %v %s", err, result.Flatten())
	}
	if c := f.saved(4); c.CallRef != "single-call" {
		t.Fatalf("준 call_ref를 시도로 바꿈: %+v", c)
	}
}
