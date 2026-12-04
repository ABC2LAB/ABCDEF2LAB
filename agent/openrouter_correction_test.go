package agent

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Autumn-27/norma/llm"
)

// 버린 응답 뒤 다시 묻는 요청은 원래 요청에 안내 한 줄만 붙인 것이다: 버린 응답은 기록에 없고, 도구 결과 뒤 사용자 글로
// 보내지며, 원래 요청은 바뀌지 않는다(같은 요청 그대로 다시 보내지 않음).
func TestOpenRouterCorrectionRequestOnWire(t *testing.T) {
	note := (&OpenRouterResponseRejected{Reason: "tool_schema_invalid", Tool: "insert_assets", Field: "assets", ArgsError: "wrong_type"}).Correction()
	bash := []llm.ToolSchema{{Name: "Bash", InputSchema: map[string]any{"type": "object", "required": []string{"command"}, "properties": map[string]any{"command": map[string]any{"type": "string"}}}}}
	original := llm.CompletionRequest{MaxTokens: 10, Tools: bash, Messages: []llm.Message{
		llm.UserText("synthetic task"),
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.BlockToolUse, ID: "call-1", Name: "Bash", Input: json.RawMessage(`{"command":"id"}`)}}},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{llm.ToolResultText("call-1", "uid=0", false)}},
	}}
	before, _ := json.Marshal(original)
	corrected := WithOpenRouterCorrection(original, note)
	if after, _ := json.Marshal(original); string(after) != string(before) {
		t.Fatal("correction changed the original request")
	}
	if !validOpenRouterHistory(t.Context(), corrected) || len(corrected.Messages) != len(original.Messages) {
		t.Fatal("corrected request is not a valid history with the same turns")
	}
	type wireMessage struct {
		Role       string `json:"role"`
		ToolCallID string `json:"tool_call_id"`
		Content    string `json:"content"`
	}
	var sent []wireMessage
	c := &http.Client{Transport: openRouterSDKRT(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		var wire struct {
			Messages []wireMessage `json:"messages"`
		}
		if json.Unmarshal(raw, &wire) != nil {
			t.Fatal("invalid wire JSON")
		}
		sent = wire.Messages
		body := `{"choices":[{"message":{"content":"done"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":1}}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}
	provider, err := openRouterSDKConfig().newOpenRouterProviderWithClient(c)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := provider.Complete(context.Background(), corrected); err != nil {
		t.Fatal(err)
	}
	n := len(sent)
	if n < 2 || sent[n-2].Role != "tool" || sent[n-2].ToolCallID != "call-1" || sent[n-1].Role != "user" || sent[n-1].Content != note {
		t.Fatalf("correction not sent as the user text after the tool result: %+v", sent)
	}

	// 마지막이 사용자 글이면 그 글 뒤에 붙고, 마지막이 assistant면 사용자 메시지를 하나 더한다.
	text := WithOpenRouterCorrection(llm.CompletionRequest{Messages: []llm.Message{llm.UserText("synthetic")}}, note)
	if len(text.Messages) != 1 || text.Messages[0].Text() != "synthetic\n\n"+note {
		t.Fatalf("note after user text = %q", text.Messages[0].Text())
	}
	assistant := WithOpenRouterCorrection(llm.CompletionRequest{Messages: []llm.Message{llm.UserText("synthetic"), {Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock("x")}}}}, note)
	if len(assistant.Messages) != 3 || assistant.Messages[2].Role != llm.RoleUser || assistant.Messages[2].Text() != note {
		t.Fatal("note after an assistant turn is not a new user message")
	}
}

// 안내 글은 사유·도구·칸·인수 오류가 같으면 같고, 하나라도 다르면 다르다. 다시 보내는 쪽은 같은 안내를 두 번 보내지 않는다.
func TestOpenRouterCorrectionDistinguishesProblems(t *testing.T) {
	base := OpenRouterResponseRejected{Reason: "tool_schema_invalid", Tool: "TodoWrite", Field: "todos", ArgsError: "missing_required"}
	same := base
	if base.Correction() != same.Correction() {
		t.Fatal("same problem produced different notes")
	}
	for _, other := range []OpenRouterResponseRejected{
		{Reason: "tool_schema_invalid", Tool: "Bash", Field: "todos", ArgsError: "missing_required"},
		{Reason: "tool_schema_invalid", Tool: "TodoWrite", Field: "items", ArgsError: "missing_required"},
		{Reason: "tool_schema_invalid", Tool: "TodoWrite", Field: "todos", ArgsError: "wrong_type"},
		{Reason: "response_empty"},
	} {
		if other.Correction() == base.Correction() {
			t.Fatalf("different problem produced the same note: %+v", other)
		}
	}
}
