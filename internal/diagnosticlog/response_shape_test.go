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
