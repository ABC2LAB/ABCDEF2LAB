package diagnosticlog

import "testing"

// 버린 응답 모양은 고정 값·형식만 받는다. 모델이 고른 이름·글이 칸에 들어오면 사건을 받지 않는다.
func TestResponseShapeValidation(t *testing.T) {
	event := func(s *ResponseShape) Event {
		return Event{Component: "openrouter", Event: "model_response_rejected", Stage: "model_call", Status: "failed", ReasonCode: "tool_schema_invalid", ResponseShape: s}
	}
	ok := &ResponseShape{Thinking: true, ToolCalls: 2, Tools: []ToolCallShape{{Name: "Bash", ArgsError: "missing_required", ArgsField: "items[1].id"}, {Name: UnregisteredToolName, IDInvalid: true}}}
	if !valid(event(ok)) || !valid(event(nil)) {
		t.Fatal("valid shape refused")
	}
	many := &ResponseShape{ToolCalls: MaxResponseShapeTools + 1}
	for range MaxResponseShapeTools + 1 {
		many.Tools = append(many.Tools, ToolCallShape{Name: "Bash"})
	}
	for name, s := range map[string]*ResponseShape{
		"name with text":        {ToolCalls: 1, Tools: []ToolCallShape{{Name: "Bash now"}}},
		"empty name":            {ToolCalls: 1, Tools: []ToolCallShape{{}}},
		"unknown args error":    {ToolCalls: 1, Tools: []ToolCallShape{{Name: "Bash", ArgsError: "value was x"}}},
		"field without error":   {ToolCalls: 1, Tools: []ToolCallShape{{Name: "Bash", ArgsField: "command"}}},
		"field with text":       {ToolCalls: 1, Tools: []ToolCallShape{{Name: "Bash", ArgsError: "wrong_type", ArgsField: "a b"}}},
		"more tools than calls": {ToolCalls: 0, Tools: []ToolCallShape{{Name: "Bash"}}},
		"negative calls":        {ToolCalls: -1},
		"too many tools":        many,
	} {
		if valid(event(s)) {
			t.Fatalf("%s accepted", name)
		}
	}
}

// transport 거부 세부(response_check)와 finish_reason은 고정 어휘만 받는다. 제공자가 준 원문 값이 칸에 들어오면 사건을 받지 않는다.
func TestResponseCheckAndFinishReasonVocabulary(t *testing.T) {
	event := func(check, finish string) Event {
		return Event{Component: "openrouter", Event: "model_request_finished", Stage: "model_call", Status: "failed", ReasonCode: "response_invalid", ResponseCheck: check, FinishReason: finish}
	}
	if !valid(event("finish_reason_invalid", "length")) || !valid(event("", "")) || !valid(event("model_mismatch", "none")) {
		t.Fatal("valid check or finish refused")
	}
	for _, e := range []Event{event("finish was weird", "stop"), event("tool_unknown", "eos_token"), event("", "length because")} {
		if valid(e) {
			t.Fatalf("raw value accepted: %+v", e)
		}
	}
	for raw, want := range map[string]string{"": "none", "stop": "stop", "tool_calls": "tool_calls", "length": "length", "none": "other", "other": "other", "eos": "other"} {
		if got := FinishReasonText(raw); got != want {
			t.Fatalf("FinishReasonText(%q) = %q", raw, got)
		}
	}
}
