package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Autumn-27/norma/llm"
)

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// fullEnvelope·clippedEnvelope는 llmrec 본문 칸 봉투 모양을 만든다(잘린 칸은 앞 head·뒤 tail 바이트).
func fullEnvelope(t *testing.T, text string) string {
	return mustJSON(t, envelope{Format: recordFormat, Bytes: len(text), Text: text})
}

func clippedEnvelope(t *testing.T, text string, head, tail int) string {
	return mustJSON(t, envelope{Format: recordFormat, Bytes: len(text), OmittedBytes: len(text) - head - tail, Head: text[:head], Tail: text[len(text)-tail:]})
}

func requestJSON(t *testing.T, messages []llm.Message) string {
	return mustJSON(t, struct {
		MaxTokens int           `json:"max_tokens"`
		Tools     []string      `json:"tools"`
		System    []string      `json:"system"`
		Messages  []llm.Message `json:"messages"`
	}{256, []string{"bash", "record_fact"}, []string{"system prompt"}, messages})
}

func conversation(result string, isError bool) []llm.Message {
	return []llm.Message{
		llm.UserText("round input"),
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock("checking"), {Type: llm.BlockToolUse, ID: "call-1", Name: "bash", Input: json.RawMessage(`{"command":"id"}`)}}},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.BlockToolResult, ToolUseID: "call-1", IsError: isError, Content: []llm.ContentBlock{llm.TextBlock(result)}}}},
	}
}

func TestParseRequestTakesMessagesAfterLastAnswer(t *testing.T) {
	c := parseCall(recordRow{Status: "ok", Request: fullEnvelope(t, requestJSON(t, conversation("permission denied", true)))})
	if c.Prompt.Problem != "" || strings.Join(c.Tools, ",") != "bash,record_fact" {
		t.Fatalf("prompt = %+v tools=%v", c.Prompt, c.Tools)
	}
	if len(c.NewInput) != 1 || len(c.NewInput[0].Blocks) != 1 {
		t.Fatalf("new input = %+v", c.NewInput)
	}
	got := c.NewInput[0].Blocks[0]
	if c.NewInput[0].Role != "user" || got.Kind != "tool_result" || got.ToolUseID != "call-1" || !got.IsError || got.Text != "permission denied" {
		t.Fatalf("tool result = %+v", got)
	}
	// 세션 첫 호출(모델 답이 아직 없음)은 대화 전체가 새 입력이다.
	first := parseCall(recordRow{Status: "ok", Request: fullEnvelope(t, requestJSON(t, conversation("x", false)[:1]))})
	if len(first.NewInput) != 1 || first.NewInput[0].Blocks[0].Text != "round input" {
		t.Fatalf("first call input = %+v", first.NewInput)
	}
}

func TestParseClippedRequestReadsTail(t *testing.T) {
	messages := append([]llm.Message{llm.UserText(strings.Repeat("old history ", 5000))}, conversation("tail result", false)...)
	text := requestJSON(t, messages)
	c := parseCall(recordRow{Status: "ok", Request: clippedEnvelope(t, text, 200, 2000)})
	if c.NewInputPartial || len(c.NewInput) != 1 || c.NewInput[0].Blocks[0].Text != "tail result" {
		t.Fatalf("clipped input = %+v partial=%v", c.NewInput, c.NewInputPartial)
	}
	if strings.Join(c.Tools, ",") != "bash,record_fact" || c.Prompt.OmittedBytes <= 0 {
		t.Fatalf("tools=%v prompt=%+v", c.Tools, c.Prompt)
	}
	// 새 입력이 뒤 몫보다 크면 모델 답이 뒤 조각에 없다: 뒤 조각 글을 그대로 싣고 표시한다.
	huge := requestJSON(t, conversation(strings.Repeat("z", 5000)+"END", false))
	partial := parseCall(recordRow{Status: "ok", Request: clippedEnvelope(t, huge, 100, 1000)})
	if !partial.NewInputPartial || len(partial.NewInput) != 1 || !strings.Contains(partial.NewInput[0].Blocks[0].Text, "END") {
		t.Fatalf("oversized input = %+v partial=%v", partial.NewInput, partial.NewInputPartial)
	}
}

func responseJSON(t *testing.T, reasoning string) string {
	return mustJSON(t, struct {
		StopReason    string             `json:"stop_reason"`
		Usage         llm.Usage          `json:"usage"`
		ThinkingBytes int                `json:"thinking_bytes,omitempty"`
		Content       []llm.ContentBlock `json:"content"`
		Reasoning     string             `json:"reasoning,omitempty"`
	}{"tool_use", llm.Usage{}, len(reasoning), []llm.ContentBlock{
		{Type: llm.BlockToolUse, ID: "call-2", Name: "bash", Input: json.RawMessage(`{"command":"curl -s /api/users/2"}`)},
		llm.TextBlock("trying another account"),
	}, reasoning})
}

func TestParseResponseKeepsReasoningAndActions(t *testing.T) {
	c := parseCall(recordRow{Status: "ok", Response: fullEnvelope(t, responseJSON(t, "user 2 belongs to account B"))})
	if c.Response.Problem != "" || c.StopReason != "tool_use" || c.Reasoning != "user 2 belongs to account B" || c.ThinkingBytes != len("user 2 belongs to account B") {
		t.Fatalf("response = %+v", c)
	}
	if len(c.ToolCalls) != 1 || c.ToolCalls[0].Name != "bash" || c.Text != "trying another account" {
		t.Fatalf("actions = %+v text=%q", c.ToolCalls, c.Text)
	}
}

func TestParseClippedResponseJoinsReasoningEnds(t *testing.T) {
	reasoning := "START é " + strings.Repeat("r", 4000) + " \"quoted\" END"
	text := responseJSON(t, reasoning)
	at := strings.Index(text, reasoningKey) + len(reasoningKey) + 40
	c := parseCall(recordRow{Status: "ok", Response: clippedEnvelope(t, text, at, 300)})
	if c.Response.Problem != "" || !c.ReasoningPartial || len(c.ToolCalls) != 1 || c.Text != "trying another account" {
		t.Fatalf("clipped response = %+v", c)
	}
	if !strings.HasPrefix(c.Reasoning, "START é ") || !strings.HasSuffix(c.Reasoning, `"quoted" END`) || !strings.Contains(c.Reasoning, "바이트 잘림") {
		t.Fatalf("clipped reasoning = %q", c.Reasoning)
	}
}

func TestParseClippedResponseWithLongContentKeepsAvailableActionsAndReasoning(t *testing.T) {
	for _, reasoning := range []string{"short-think", "think-start " + strings.Repeat("r", 100000) + " think-end"} {
		text := responseJSON(t, reasoning)
		text = strings.Replace(text, "trying another account", strings.Repeat("answer ", 40000), 1)
		c := parseCall(recordRow{Status: "ok", Response: clippedEnvelope(t, text, 2000, 1000)})
		if c.Response.Problem != "clipped_content" || c.StopReason != "tool_use" || len(c.ToolCalls) != 1 || c.ToolCalls[0].Name != "bash" {
			t.Fatalf("long content lost metadata or tool call: %+v", c)
		}
		if !strings.HasSuffix(c.Reasoning, "think-end") && c.Reasoning != "short-think" {
			t.Fatalf("long content lost reasoning end: %q", c.Reasoning)
		}
		if (reasoning == "short-think") == c.ReasoningPartial {
			t.Fatalf("wrong reasoning partial state: %t for %d bytes", c.ReasoningPartial, len(reasoning))
		}
	}

	plain := responseJSON(t, "")
	plain = strings.Replace(plain, "trying another account", strings.Repeat("answer ", 40000), 1)
	c := parseCall(recordRow{Status: "ok", Response: clippedEnvelope(t, plain, 2000, 1000)})
	markFlags(&c, &sessionInfo{seen: map[string]int64{}})
	if c.Response.Problem != "clipped_content" || c.Reasoning != "" || c.ReasoningPartial || hasFlag(c.Flags, flagNoAction) {
		t.Fatalf("plain long content misread as reasoning or no action: %+v", c)
	}
}

func TestPartialJSONStringDropsCutEscape(t *testing.T) {
	if got := partialJSONString(`abc\u00`, false); got != "abc" {
		t.Fatalf("cut tail escape = %q", got)
	}
	if got := partialJSONString(`00e9 done`, true); got != "00e9 done" {
		t.Fatalf("plain start = %q", got)
	}
	// 뒤 조각이 \" 의 따옴표에서 시작하면(역슬래시가 잘림) 그 따옴표를 버린다.
	if got := partialJSONString(`" done`, true); got != ` done` {
		t.Fatalf("cut start escape = %q", got)
	}
}

func TestParseCallReportsUnreadableBodies(t *testing.T) {
	cases := map[string]struct {
		body string
		want bodyState
	}{
		"empty":   {"", bodyState{Problem: "empty"}},
		"invalid": {"{", bodyState{Bytes: 1, Problem: "invalid_envelope"}},
		"format":  {mustJSON(t, envelope{Format: "other", Bytes: 3, Text: "abc"}), bodyState{Bytes: 3, Problem: "unknown_format"}},
		"dropped": {mustJSON(t, envelope{Format: recordFormat, Bytes: 9, OmittedBytes: 9, Dropped: "run_record_limit"}), bodyState{Bytes: 9, OmittedBytes: 9, Dropped: "run_record_limit"}},
	}
	for name, tc := range cases {
		c := parseCall(recordRow{Status: "ok", Request: tc.body, Response: tc.body})
		if c.Prompt != tc.want || c.Response != tc.want {
			t.Fatalf("%s: prompt=%+v response=%+v", name, c.Prompt, c.Response)
		}
	}
}
