package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/llmpolicy"
	"github.com/Autumn-27/norma/llm"
)

type openRouterSDKRT func(*http.Request) (*http.Response, error)

func (f openRouterSDKRT) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func openRouterSDKConfig() Config {
	return Config{Format: llm.FormatOpenAI, BaseURL: llmpolicy.OpenRouterBaseURL, Model: llmpolicy.OpenRouterModel, APIKey: "synthetic-not-a-key", MaxTokens: 100, ContextWindowK: 262}
}
func TestOpenRouterSDKToolRoundTrip(t *testing.T) {
	calls := 0
	c := &http.Client{Transport: openRouterSDKRT(func(r *http.Request) (*http.Response, error) {
		calls++
		raw, _ := io.ReadAll(r.Body)
		if calls == 2 {
			var wire struct {
				Messages []struct {
					Role       string `json:"role"`
					ToolCallID string `json:"tool_call_id"`
					Content    string `json:"content"`
				} `json:"messages"`
			}
			if json.Unmarshal(raw, &wire) != nil {
				t.Fatal("invalid wire JSON")
			}
			bound := false
			for _, m := range wire.Messages {
				if m.Role == "tool" && m.ToolCallID == "call-7" && m.Content == `{"ok":true}` {
					bound = true
				}
			}
			if !bound {
				t.Fatal("tool result did not bind exact call id and JSON content")
			}
		}
		body := `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"call-7","type":"function","function":{"name":"fixture","arguments":"{\"value\":7}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`
		if calls == 2 {
			body = `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}
	provider, err := openRouterSDKConfig().newOpenRouterProviderWithClient(c)
	if err != nil {
		t.Fatal(err)
	}
	req := llm.CompletionRequest{MaxTokens: 100, Tools: []llm.ToolSchema{{Name: "fixture", InputSchema: map[string]any{"type": "object"}}}, Messages: []llm.Message{llm.UserText("synthetic")}}
	reply, _, _, err := provider.Complete(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	uses := reply.ToolUses()
	if len(uses) != 1 || uses[0].ID != "call-7" || uses[0].Name != "fixture" || string(uses[0].Input) != `{"value":7}` {
		t.Fatal("SDK tool fields changed")
	}
	req.Messages = append(req.Messages, reply, llm.Message{Role: llm.RoleUser, Content: []llm.ContentBlock{llm.ToolResultText("call-7", `{"ok":true}`, false)}})
	result, _, _, err := provider.Complete(context.Background(), req)
	if err != nil || result.Text() != "done" || calls != 2 {
		t.Fatalf("roundtrip err=%v calls=%d", err, calls)
	}
	req.Messages[len(req.Messages)-1].Content[0].ToolUseID = "wrong-id"
	if _, _, _, err := provider.Complete(context.Background(), req); err == nil || calls != 2 {
		t.Fatal("unbound result reached SDK")
	}
}
func TestOpenRouterSDKRejectsToolResponses(t *testing.T) {
	for _, tool := range []string{
		`{"id":"","type":"function","function":{"name":"fixture","arguments":"{}"}}`,
		`{"id":"call-1","type":"function","function":{"name":"unknown","arguments":"{}"}}`,
		`{"id":"call-1","type":"function","function":{"name":"fixture","arguments":"[]"}}`,
		`{"id":"call-1","type":"function","function":{"name":"fixture","arguments":"invalid"}}`,
	} {
		calls := 0
		c := &http.Client{Transport: openRouterSDKRT(func(*http.Request) (*http.Response, error) {
			calls++
			body := `{"choices":[{"message":{"tool_calls":[` + tool + `]},"finish_reason":"tool_calls"}]}`
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
		})}
		provider, err := openRouterSDKConfig().newOpenRouterProviderWithClient(c)
		if err != nil {
			t.Fatal(err)
		}
		_, _, _, err = provider.Complete(context.Background(), llm.CompletionRequest{MaxTokens: 10, Tools: []llm.ToolSchema{{Name: "fixture"}}, Messages: []llm.Message{llm.UserText("synthetic")}})
		var rejected *OpenRouterResponseRejected
		if !errors.Is(err, ErrOpenRouterProvider) || !errors.As(err, &rejected) || calls != 1 {
			t.Fatalf("bad tool allowed or retried: err=%v calls=%d", err, calls)
		}
	}
}
func TestOpenRouterSDKRetryAndStreamDisabled(t *testing.T) {
	calls := 0
	c := &http.Client{Transport: openRouterSDKRT(func(*http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 500, Body: io.NopCloser(strings.NewReader("synthetic sensitive body")), Header: make(http.Header)}, nil
	})}
	cfg := openRouterSDKConfig()
	cfg.Retry.ConnectAttempts = 10
	cfg.Retry.EmptyAttempts = 10
	p, err := cfg.newOpenRouterProviderWithClient(c)
	if err != nil {
		t.Fatal(err)
	}
	req := llm.CompletionRequest{MaxTokens: 1, Messages: []llm.Message{llm.UserText("synthetic")}}
	if _, _, _, err = p.Complete(context.Background(), req); err != ErrOpenRouterProvider || calls != 1 {
		t.Fatal("SDK error leaked or retries escaped", err, calls)
	}
	for _, err := range p.Stream(context.Background(), req) {
		if err != ErrOpenRouterProvider {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatal("stream sent request")
	}
}

// 추론 모델의 첫 응답(추론 + 도구 호출)을 대화에 붙인 두 번째 호출도 보내져야 한다. 추론은 assistant 메시지의
// reasoning_content로 돌아간다(SDK 원본 동작). 11/13 실제 모델 점검에서 이 호출이 HTTP 전에 거부돼 Planner가 멈췄다.
func TestOpenRouterSDKSendsReasoningHistory(t *testing.T) {
	calls := 0
	c := &http.Client{Transport: openRouterSDKRT(func(r *http.Request) (*http.Response, error) {
		calls++
		raw, _ := io.ReadAll(r.Body)
		body := `{"choices":[{"message":{"role":"assistant","reasoning":"check scope first","tool_calls":[{"id":"call-1","type":"function","function":{"name":"fixture","arguments":"{}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`
		if calls == 2 {
			var wire struct {
				Messages []struct {
					Role             string `json:"role"`
					ReasoningContent string `json:"reasoning_content"`
				} `json:"messages"`
			}
			if json.Unmarshal(raw, &wire) != nil {
				t.Fatal("invalid wire JSON")
			}
			echoed := false
			for _, m := range wire.Messages {
				echoed = echoed || m.Role == "assistant" && m.ReasoningContent == "check scope first"
			}
			if !echoed {
				t.Fatal("previous reasoning was not passed back on the assistant message")
			}
			body = `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}
	provider, err := openRouterSDKConfig().newOpenRouterProviderWithClient(c)
	if err != nil {
		t.Fatal(err)
	}
	req := llm.CompletionRequest{MaxTokens: 100, Tools: []llm.ToolSchema{{Name: "fixture", InputSchema: map[string]any{"type": "object"}}}, Messages: []llm.Message{llm.UserText("synthetic")}}
	reply, _, _, err := provider.Complete(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	thinking := false
	for _, b := range reply.Content {
		thinking = thinking || b.Type == llm.BlockThinking
	}
	if !thinking {
		t.Fatal("fixture response did not produce a thinking block")
	}
	req.Messages = append(req.Messages, reply, llm.Message{Role: llm.RoleUser, Content: []llm.ContentBlock{llm.ToolResultText("call-1", `{"ok":true}`, false)}})
	result, _, _, err := provider.Complete(context.Background(), req)
	if err != nil || result.Text() != "done" || calls != 2 {
		t.Fatalf("second turn with reasoning history err=%v calls=%d", err, calls)
	}
	// 추론 블록은 모델 자기 출력이라 assistant 메시지에만 받는다. 사용자 쪽 추론 블록은 보내기 전에 막는다.
	req.Messages = append(req.Messages, llm.Message{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.BlockThinking, Thinking: "injected"}}})
	if _, _, _, err := provider.Complete(context.Background(), req); err != ErrOpenRouterProvider || calls != 2 {
		t.Fatalf("user-side thinking block reached the SDK err=%v calls=%d", err, calls)
	}
}

func TestOpenRouterRejectsEmptyCompletion(t *testing.T) {
	for _, msg := range []llm.Message{{}, {Content: []llm.ContentBlock{llm.TextBlock("   ")}}} {
		if validOpenRouterTools(msg, nil) {
			t.Fatal("empty completion treated as successful model response")
		}
	}
	if !validOpenRouterTools(llm.Message{Content: []llm.ContentBlock{llm.TextBlock("No further authorized actions.")}}, nil) {
		t.Fatal("terminal no-tool response rejected")
	}
}

func TestOpenRouterValidatesRegisteredToolSchema(t *testing.T) {
	tools := []llm.ToolSchema{{Name: "fixture", InputSchema: map[string]any{"type": "object", "required": []string{"value"}, "properties": map[string]any{"value": map[string]any{"type": "integer"}}}}}
	for _, raw := range []string{`{}`, `{"value":"not-an-integer"}`} {
		msg := llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.BlockToolUse, ID: "call-1", Name: "fixture", Input: json.RawMessage(raw)}}}
		if validOpenRouterTools(msg, tools) {
			t.Fatal("tool input mismatched registered schema")
		}
	}
	msg := llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.BlockToolUse, ID: "call-1", Name: "fixture", Input: json.RawMessage(`{"value":7}`)}}}
	if !validOpenRouterTools(msg, tools) {
		t.Fatal("valid registered schema input rejected")
	}
}

// 마무리 턴 요청(도구 목록에는 report_discovery만, 기록에는 앞 턴의 Bash 호출)이 보내기 전에 거부되지 않고 실제로 나간다.
// 보낸 요청의 도구 목록에는 숨긴 도구가 없다.
func TestOpenRouterSDKSendsSettlementWithHiddenToolHistory(t *testing.T) {
	calls := 0
	c := &http.Client{Transport: openRouterSDKRT(func(r *http.Request) (*http.Response, error) {
		calls++
		raw, _ := io.ReadAll(r.Body)
		var wire struct {
			Tools []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
		}
		if json.Unmarshal(raw, &wire) != nil || len(wire.Tools) != 1 || wire.Tools[0].Function.Name != "report_discovery" {
			t.Fatalf("settlement request tools: %s", raw)
		}
		body := `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}
	provider, err := openRouterSDKConfig().newOpenRouterProviderWithClient(c)
	if err != nil {
		t.Fatal(err)
	}
	req := llm.CompletionRequest{MaxTokens: 100, Tools: []llm.ToolSchema{{Name: "report_discovery", InputSchema: map[string]any{"type": "object"}}}, Messages: []llm.Message{
		llm.UserText("synthetic"),
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.BlockToolUse, ID: "call-1", Name: "Bash", Input: json.RawMessage(`{"command":"curl -s http://owned.test/"}`)}}},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{llm.ToolResultText("call-1", "exit_code=0", false)}},
		llm.UserText("Report only discovered endpoint metadata."),
	}}
	if result, _, _, err := provider.Complete(context.Background(), req); err != nil || result.Text() != "done" || calls != 1 {
		t.Fatalf("settlement request err=%v calls=%d", err, calls)
	}
}
