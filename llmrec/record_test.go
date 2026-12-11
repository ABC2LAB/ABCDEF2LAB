package llmrec

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Autumn-27/artex/llmpolicy"
	"github.com/Autumn-27/norma/llm"
)

func TestClipTextKeepsWholeTextUnderLimit(t *testing.T) {
	text := strings.Repeat("a", promptHeadBytes+promptTailBytes)
	got := clipText(text, promptHeadBytes, promptTailBytes)
	sum := sha256.Sum256([]byte(text))
	if got.Text != text || got.Head != "" || got.Tail != "" || got.OmittedBytes != 0 || got.Bytes != len(text) || got.SHA256 != hex.EncodeToString(sum[:]) || got.Format != recordFormat {
		t.Fatalf("limit-sized text changed: bytes=%d omitted=%d head=%d tail=%d", got.Bytes, got.OmittedBytes, len(got.Head), len(got.Tail))
	}
}

func TestClipTextKeepsPromptHeadAndTailOnRuneBoundaries(t *testing.T) {
	// "가"는 3바이트라 32 KiB·224 KiB 자리가 글자 한가운데에 걸린다.
	text := "<" + strings.Repeat("가", (promptHeadBytes+promptTailBytes)/3+1000) + ">"
	got := clipText(text, promptHeadBytes, promptTailBytes)
	sum := sha256.Sum256([]byte(text))
	if got.Text != "" || got.SHA256 != hex.EncodeToString(sum[:]) || got.Bytes != len(text) {
		t.Fatal("clipped text lost full-size identity")
	}
	if len(got.Head) > promptHeadBytes || len(got.Head) < promptHeadBytes-utf8.UTFMax || len(got.Tail) > promptTailBytes || len(got.Tail) < promptTailBytes-utf8.UTFMax {
		t.Fatalf("head=%d tail=%d outside limits", len(got.Head), len(got.Tail))
	}
	if !utf8.ValidString(got.Head) || !utf8.ValidString(got.Tail) || !strings.HasPrefix(got.Head, "<") || !strings.HasSuffix(got.Tail, ">") {
		t.Fatal("clip split a rune or lost the ends")
	}
	if got.OmittedBytes != len(text)-len(got.Head)-len(got.Tail) || got.OmittedBytes <= 0 {
		t.Fatalf("omitted=%d does not match removed bytes", got.OmittedBytes)
	}
}

// 응답 칸이 넘치면 앞(도구 호출·답 글·추론 시작)과 뒤(추론 끝)를 남긴다.
func TestResponseClipKeepsActionsAndReasoningEnd(t *testing.T) {
	reasoning := "reasoning-start " + strings.Repeat("r", responseHeadBytes+responseTailBytes) + " reasoning-end"
	answer := llm.Message{Content: []llm.ContentBlock{
		{Type: llm.BlockThinking, Thinking: reasoning},
		llm.TextBlock("answer-text"),
		{Type: llm.BlockToolUse, ID: "call-1", Name: "bash", Input: json.RawMessage(`{"command":"id"}`)},
	}}
	choices := (&Recorder{}).bodyChoices(recordedCall{request: &llm.CompletionRequest{}, response: &answer, stopReason: "tool_use"})
	if len(choices) == 0 {
		t.Fatal("no body choice for an answered call")
	}
	var got recordedText
	if err := json.Unmarshal([]byte(choices[0].response), &got); err != nil {
		t.Fatal(err)
	}
	if got.OmittedBytes <= 0 || len(got.Head) > responseHeadBytes || len(got.Tail) > responseTailBytes {
		t.Fatalf("response not clipped to head+tail: head=%d tail=%d omitted=%d", len(got.Head), len(got.Tail), got.OmittedBytes)
	}
	for _, want := range []string{`"name":"bash"`, "answer-text", "reasoning-start"} {
		if !strings.Contains(got.Head, want) {
			t.Fatalf("response head lost %q", want)
		}
	}
	if !strings.Contains(got.Tail, "reasoning-end") {
		t.Fatal("response tail lost the end of the reasoning")
	}
}

func TestRequestTextOrdersSettingsSystemThenMessages(t *testing.T) {
	temperature := 0.5
	r := &Recorder{thinkingType: "enabled", reasoningEffort: "high"}
	text, err := r.requestText(llm.CompletionRequest{
		System:      []string{"system-prompt"},
		Messages:    []llm.Message{{Role: llm.RoleUser, Content: []llm.ContentBlock{llm.TextBlock("user-turn")}}},
		Tools:       []llm.ToolSchema{{Name: "bash", Description: "schema-description", InputSchema: map[string]any{"type": "object"}}},
		MaxTokens:   256,
		Temperature: &temperature,
		Stop:        []string{"STOP"},
	})
	if err != nil {
		t.Fatal(err)
	}
	system, messages := strings.Index(text, `"system"`), strings.Index(text, `"messages"`)
	if system < 0 || messages < system || !strings.HasPrefix(text, `{"max_tokens":256,"temperature":0.5,"thinking":{"type":"enabled","effort":"high"},"stop":["STOP"],"tools_count":1,"tools":["bash"]`) {
		t.Fatalf("request order changed: %s", text)
	}
	if strings.Contains(text, "schema-description") {
		t.Fatal("tool schema should be recorded by name only")
	}
}

func TestRecordTextFallsBackForInvalidToolInput(t *testing.T) {
	r := &Recorder{}
	invalid := json.RawMessage("not json {")
	text, err := r.requestText(llm.CompletionRequest{Messages: []llm.Message{{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
		{Type: llm.BlockToolUse, ID: "t1", Name: "bash", Input: invalid},
		{Type: llm.BlockToolResult, ToolUseID: "t1", Content: []llm.ContentBlock{{Type: llm.BlockToolUse, Input: invalid}}},
	}}}})
	if err != nil || !strings.Contains(text, `"input":"not json {"`) {
		t.Fatalf("invalid tool input not recorded as string: %v %s", err, text)
	}
	if string(invalid) != "not json {" {
		t.Fatal("caller request was changed")
	}
	response, err := responseText(llm.Message{Content: []llm.ContentBlock{llm.TextBlock("answer"), {Type: llm.BlockToolUse, Name: "bash", Input: invalid}}}, "tool_use", llm.Usage{})
	toolAt, textAt := strings.Index(response, `"type":"tool_use"`), strings.Index(response, `"type":"text"`)
	if err != nil || toolAt < 0 || textAt < 0 || toolAt > textAt {
		t.Fatalf("response tool call not first or not recorded: %v %s", err, response)
	}
}

func TestRecordErrorCodeIsFixedVocabulary(t *testing.T) {
	secret := errors.New("provider said fixture-secret-in-error")
	for _, tc := range []struct {
		err      error
		answered bool
		status   int
		want     string
	}{
		{nil, true, 0, ""}, {nil, false, 0, "no_response"}, {secret, false, 0, "model_error"}, {secret, true, 0, "model_error"},
		{secret, false, 401, "http_unauthorized"}, {secret, false, 429, "http_rate_limited"}, {secret, false, 503, "http_server_error"},
		{secret, false, 404, "http_client_error"}, {secret, false, 200, "model_error"},
		{fmt.Errorf("wrapped: %w", context.DeadlineExceeded), false, 429, "timeout"},
		{fmt.Errorf("wrapped: %w", llmpolicy.ErrResponseTimeout), false, 0, "timeout"},
	} {
		if got := recordErrorCode(t.Context(), tc.err, tc.answered, tc.status); got != tc.want {
			t.Fatalf("err=%v answered=%v status=%d code=%q want %q", tc.err, tc.answered, tc.status, got, tc.want)
		}
	}
}

// 기록 전용 감싸기(OpenRouter)는 Capture가 없으므로 transport가 남긴 상태 칸에서 읽는다. Capture가 있으면 그 시도 기록이다.
func TestLastHTTPStatusReadsCaptureThenOpenRouterSlot(t *testing.T) {
	ctx, slot := withRecordedHTTPStatus(t.Context())
	if lastHTTPStatus(nil, slot) != 0 {
		t.Fatal("status before any response")
	}
	llmpolicy.ObserveOpenRouterHTTPStatus(ctx, 429)
	if got := lastHTTPStatus(nil, slot); got != 429 {
		t.Fatalf("OpenRouter slot status = %d, want 429", got)
	}
	_, capt := NewMetadataCapture(t.Context())
	_ = capt.TeeResponse(503, io.NopCloser(strings.NewReader("")))
	if got := lastHTTPStatus(capt, slot); got != 503 {
		t.Fatalf("capture status = %d, want 503", got)
	}
	if lastHTTPStatus(nil, nil) != 0 {
		t.Fatal("no capture and no slot must be 0")
	}
}

func TestRecordBudgetLimitsPerRunAndFailsClosedOnLoadError(t *testing.T) {
	b := newRecordBudget(100)
	loads := 0
	load := func() (int64, error) { loads++; return 40, nil }
	reserve := func(task string, n int64, load func() (int64, error)) bool {
		t.Helper()
		ok, err := b.reserve(task, n, load)
		if err != nil {
			t.Fatalf("unexpected load error: %v", err)
		}
		return ok
	}
	if !reserve("task-1", 60, load) || reserve("task-1", 1, load) {
		t.Fatal("stored bytes from the database were not counted toward the run limit")
	}
	if !reserve("task-1", 0, load) {
		t.Fatal("an empty row must fit a run at its limit")
	}
	if loads != 1 {
		t.Fatalf("stored bytes loaded %d times, want once", loads)
	}
	b.release("task-1", 60)
	if !reserve("task-1", 60, load) {
		t.Fatal("released bytes were not returned")
	}
	if !reserve("task-2", 100, func() (int64, error) { return 0, nil }) {
		t.Fatal("runs must not share one limit")
	}
	if ok, err := b.reserve("task-3", 1, func() (int64, error) { return 0, errors.New("db down") }); ok || err == nil {
		t.Fatal("unknown stored bytes must not allow recording")
	}
	if !reserve("task-3", 1, func() (int64, error) { return 0, nil }) {
		t.Fatal("a failed load must be retried on the next call")
	}
	// DB가 이미 상한을 넘긴 회차(옛 행 등)는 빈 행도 잡지 않는다.
	if reserve("task-4", 0, func() (int64, error) { return 101, nil }) {
		t.Fatal("a run already over the limit accepted more bytes")
	}
}

// 응답 칸은 이번 턴의 모델 추론을 싣고, 요청 칸은 이전 턴 추론을 뺀다(그 추론은 이전 행의 응답 칸에 있다).
func TestRecordTextKeepsReasoningOnlyInResponse(t *testing.T) {
	history := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.ContentBlock{llm.TextBlock("question")}},
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.BlockThinking, Thinking: "earlier-reasoning", Signature: "sig"}, llm.TextBlock("earlier-answer")}},
	}
	r := &Recorder{}
	text, err := r.requestText(llm.CompletionRequest{Messages: history})
	if err != nil || strings.Contains(text, "earlier-reasoning") || strings.Contains(text, `"sig"`) || !strings.Contains(text, "earlier-answer") || !strings.Contains(text, "question") {
		t.Fatalf("request reasoning not omitted: %v %s", err, text)
	}
	if history[1].Content[0].Thinking != "earlier-reasoning" {
		t.Fatal("caller history was changed")
	}
	response, err := responseText(llm.Message{Content: []llm.ContentBlock{
		{Type: llm.BlockThinking, Thinking: "now-reasoning", Signature: "now-sig"},
		llm.TextBlock("now-answer"),
		{Type: llm.BlockThinking, Thinking: "more-reasoning"},
	}}, "stop", llm.Usage{})
	if err != nil {
		t.Fatal(err)
	}
	var view recordedResponse
	if err := json.Unmarshal([]byte(response), &view); err != nil {
		t.Fatal(err)
	}
	if view.Reasoning != "now-reasoning\n\nmore-reasoning" || view.ThinkingBytes != len("now-reasoning")+len("more-reasoning") {
		t.Fatalf("response reasoning = %q bytes=%d", view.Reasoning, view.ThinkingBytes)
	}
	if len(view.Content) != 1 || view.Content[0].Text != "now-answer" || strings.Contains(response, "now-sig") {
		t.Fatalf("response content kept thinking blocks or signature: %s", response)
	}
	if strings.Index(response, `"content"`) > strings.Index(response, `"reasoning"`) {
		t.Fatalf("reasoning is not after the content: %s", response)
	}
	// 추론이 없는 응답은 reasoning 칸이 없다.
	plain, err := responseText(llm.Message{Content: []llm.ContentBlock{llm.TextBlock("plain")}}, "stop", llm.Usage{})
	if err != nil || strings.Contains(plain, `"reasoning"`) || strings.Contains(plain, "thinking_bytes") {
		t.Fatalf("plain response has reasoning fields: %v %s", err, plain)
	}
}

// refresh는 다른 프로세스가 쓴 양을 DB에서 다시 읽되, 이 프로세스가 잡고 아직 쓰지 않은 몫(pending)은 잃지 않는다.
func TestRecordBudgetRefreshKeepsPendingAndFailsClosed(t *testing.T) {
	b := newRecordBudget(100)
	stored := int64(10)
	load := func() (int64, error) { return stored, nil }
	if ok, err := b.reserve("task-1", 20, load); !ok || err != nil {
		t.Fatal("first reservation refused")
	}
	// 20바이트는 아직 DB에 없다(진행 중). 다른 프로세스가 50바이트를 썼다.
	stored = 60
	if err := b.refresh("task-1", load); err != nil {
		t.Fatal(err)
	}
	if b.used["task-1"] != 80 {
		t.Fatalf("refreshed bytes = %d, want stored 60 + pending 20", b.used["task-1"])
	}
	if ok, _ := b.reserve("task-1", 21, load); ok {
		t.Fatal("refresh lost the other process's bytes or the pending reservation")
	}
	b.commit("task-1", 20)
	stored = 80
	if err := b.refresh("task-1", load); err != nil || b.used["task-1"] != 80 || b.pending["task-1"] != 0 {
		t.Fatalf("committed bytes counted twice: used=%d pending=%d err=%v", b.used["task-1"], b.pending["task-1"], err)
	}
	if b.refresh("task-1", func() (int64, error) { return 0, errors.New("db down") }) == nil {
		t.Fatal("unknown stored bytes must fail the refresh")
	}
	if _, cached := b.used["task-1"]; cached {
		t.Fatal("a failed refresh must make the next call read the database again")
	}
	if ok, err := b.reserve("task-1", 20, load); !ok || err != nil || b.used["task-1"] != 100 {
		t.Fatalf("reload after failed refresh: ok=%v err=%v used=%d", ok, err, b.used["task-1"])
	}
	b.release("task-1", 20)
	if b.pending["task-1"] != 0 || b.used["task-1"] != 80 {
		t.Fatalf("release left pending=%d used=%d", b.pending["task-1"], b.used["task-1"])
	}
}
