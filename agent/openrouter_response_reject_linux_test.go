package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/internal/diagnosticlog"
	"github.com/Autumn-27/norma/llm"
)

// 12/3 최종 체인 crAPI·NodeGoat 탐색: transport가 200·출력 토큰으로 남긴 응답을 provider가 버렸는데, 왜 버렸는지 남지 않아
// 추론만 온 응답인지 인수가 스키마와 안 맞는지 가를 수 없었다. 버린 응답마다 사유와 모양(글·추론 유무, 등록된 도구 이름,
// 인수 오류 종류·스키마 칸, 출력 토큰)을 남기고 응답 글·추론·인수 값·모델이 고른 이름은 남기지 않는다.
func TestOpenRouterResponseRejectionDiagnosticEvent(t *testing.T) {
	const secret = "private-response-marker"
	schema := map[string]any{"type": "object", "required": []string{"command"}, "properties": map[string]any{
		"command": map[string]any{"type": "string"}, "timeout_ms": map[string]any{"type": "integer"},
	}}
	tools := []llm.ToolSchema{{Name: "Bash", InputSchema: schema}, {Name: "report_discovery"}}
	call := func(id, name, args string) string {
		b, _ := json.Marshal(map[string]any{"id": id, "type": "function", "function": map[string]any{"name": name, "arguments": args}})
		return string(b)
	}
	const head = "Your previous response was discarded and not added to the conversation: "
	for _, tc := range []struct {
		name, message, reason string
		shape                 diagnosticlog.ResponseShape
		// correction은 다음 요청에 붙일 안내의 가운데 문장이다(모델 글·인수 값·모델이 고른 이름 없음).
		correction string
	}{
		{"reasoning only", `{"reasoning":"` + secret + `","content":""}`, "response_empty",
			diagnosticlog.ResponseShape{Thinking: true}, "it contained neither text nor a tool call."},
		{"nothing", `{"content":"  "}`, "response_empty", diagnosticlog.ResponseShape{}, "it contained neither text nor a tool call."},
		{"args not json", `{"tool_calls":[` + call("c1", "Bash", `{"command":"`+secret) + `]}`, "tool_args_invalid",
			diagnosticlog.ResponseShape{ToolCalls: 1, Tools: []diagnosticlog.ToolCallShape{{Name: "Bash", ArgsError: "not_json"}}},
			"the arguments of the Bash tool call were not valid JSON."},
		{"args not object", `{"tool_calls":[` + call("c1", "Bash", `["`+secret+`"]`) + `]}`, "tool_args_invalid",
			diagnosticlog.ResponseShape{ToolCalls: 1, Tools: []diagnosticlog.ToolCallShape{{Name: "Bash", ArgsError: "not_object"}}},
			"the arguments of the Bash tool call were not a JSON object."},
		{"missing required", `{"reasoning":"x","tool_calls":[` + call("c1", "report_discovery", `{}`) + `,` + call("c2", "Bash", `{"`+secret+`":1}`) + `]}`, "tool_schema_invalid",
			diagnosticlog.ResponseShape{Thinking: true, ToolCalls: 2, Tools: []diagnosticlog.ToolCallShape{{Name: "report_discovery"}, {Name: "Bash", ArgsError: "missing_required", ArgsField: "command"}}},
			`the arguments of the Bash tool call were missing the required field "command".`},
		{"duplicate id", `{"tool_calls":[` + call("c1", "report_discovery", `{}`) + `,` + call("c1", "report_discovery", `{}`) + `]}`, "tool_id_invalid",
			diagnosticlog.ResponseShape{ToolCalls: 2, Tools: []diagnosticlog.ToolCallShape{{Name: "report_discovery"}, {Name: "report_discovery", IDInvalid: true}}},
			"it contained tool calls with a missing or repeated call id; make each tool call once."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log, err := diagnosticlog.Create(t.TempDir(), "run", 42, "synthetic-run")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = log.Close() })
			ctx := diagnosticlog.WithRole(diagnosticlog.With(context.Background(), log), "worker")
			c := &http.Client{Transport: openRouterSDKRT(func(*http.Request) (*http.Response, error) {
				body := `{"choices":[{"message":` + tc.message + `,"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":1066}}`
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
			})}
			provider, err := openRouterSDKConfig().newOpenRouterProviderWithClient(c)
			if err != nil {
				t.Fatal(err)
			}
			_, _, _, err = provider.Complete(ctx, llm.CompletionRequest{MaxTokens: 10, Tools: tools, Messages: []llm.Message{llm.UserText("synthetic")}})
			var rejected *OpenRouterResponseRejected
			if !errors.Is(err, ErrOpenRouterProvider) || !errors.As(err, &rejected) || rejected.Reason != tc.reason {
				t.Fatalf("rejected response accepted or reason lost: %v", err)
			}
			note := rejected.Correction()
			if !strings.HasPrefix(note, head+tc.correction+" ") || strings.Contains(note, secret) {
				t.Fatalf("correction note = %q", note)
			}
			if err := log.Close(); err != nil || log.Incomplete() {
				t.Fatal("response rejection broke the diagnostic logger", err)
			}
			f, err := os.Open(log.Path())
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			var got []diagnosticlog.Event
			scanner := bufio.NewScanner(f)
			for scanner.Scan() {
				if strings.Contains(scanner.Text(), secret) {
					t.Fatal("rejected response content persisted")
				}
				var e diagnosticlog.Event
				if json.Unmarshal(scanner.Bytes(), &e) != nil {
					t.Fatal("invalid event JSON")
				}
				if e.Event == "model_response_rejected" {
					got = append(got, e)
				}
			}
			if len(got) != 1 {
				t.Fatalf("rejection events %d", len(got))
			}
			e := got[0]
			if e.Component != "openrouter" || e.Stage != "model_call" || e.Status != "failed" || e.ReasonCode != tc.reason || e.Role != "worker" || e.OutputTokens != 1066 || e.ResponseShape == nil || !reflect.DeepEqual(*e.ResponseShape, tc.shape) {
				t.Fatalf("event %+v shape %+v", e, e.ResponseShape)
			}
		})
	}
}

// 이번 요청 목록에 없는 이름·하네스 스키마 검사에 걸리는 인수는 응답을 버리지 않는다(원본 norma 하네스가 실행하지 않고
// 오류 결과로 돌려준다). 거부 사건 대신 "오류 결과로 돌려줌" 사건을 사유·단계만으로 남기고, 모델이 고른 이름·글·인수 값은
// 남기지 않는다.
func TestOpenRouterReturnedToolErrorDiagnosticEvent(t *testing.T) {
	const secret = "private-response-marker"
	schema := map[string]any{"type": "object", "required": []string{"command"}, "properties": map[string]any{
		"command": map[string]any{"type": "string"}, "timeout_ms": map[string]any{"type": "integer"},
	}}
	tools := []llm.ToolSchema{{Name: "Bash", InputSchema: schema}, {Name: "report_discovery"}}
	call := func(id, name, args string) string {
		b, _ := json.Marshal(map[string]any{"id": id, "type": "function", "function": map[string]any{"name": name, "arguments": args}})
		return string(b)
	}
	for _, tc := range []struct {
		name, message string
		stage         string
		reasons       []string
	}{
		{"unknown tool", `{"content":"` + secret + `","tool_calls":[` + call("c1", "Bash_"+secret, `{}`) + `]}`, sessionStageExploration, []string{toolErrorUnknown}},
		{"wrong type", `{"tool_calls":[` + call("c1", "Bash", `{"command":"`+secret+`","timeout_ms":"`+secret+`"}`) + `]}`, sessionStageWorker, []string{toolErrorSchema}},
		{"unknown and valid", `{"tool_calls":[` + call("c1", "report_discovery", `{}`) + `,` + call("c2", secret, `{}`) + `]}`, "", []string{toolErrorUnknown}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log, err := diagnosticlog.Create(t.TempDir(), "run", 42, "synthetic-run")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = log.Close() })
			ctx := diagnosticlog.WithRole(diagnosticlog.With(context.Background(), log), "worker")
			c := &http.Client{Transport: openRouterSDKRT(func(*http.Request) (*http.Response, error) {
				body := `{"choices":[{"message":` + tc.message + `,"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":10,"completion_tokens":7}}`
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
			})}
			inner, err := openRouterSDKConfig().newOpenRouterProviderWithClient(c)
			if err != nil {
				t.Fatal(err)
			}
			// 세션 도구 경계를 거친 제공자다(단계 이름이 사건에 실린다).
			provider := sessionToolsProvider{inner: inner, st: &sessionTools{stage: tc.stage, hidden: map[string]bool{}, raw: map[string]bool{}, deferred: map[string]bool{}}}
			msg, _, _, err := provider.Complete(ctx, llm.CompletionRequest{MaxTokens: 10, Tools: tools, Messages: []llm.Message{llm.UserText("synthetic")}})
			if err != nil || len(msg.ToolUses()) == 0 {
				t.Fatalf("response with a tool error result was discarded: %v", err)
			}
			if err := log.Close(); err != nil || log.Incomplete() {
				t.Fatal("returned tool error broke the diagnostic logger", err)
			}
			f, err := os.Open(log.Path())
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			var reasons []string
			scanner := bufio.NewScanner(f)
			for scanner.Scan() {
				if strings.Contains(scanner.Text(), secret) {
					t.Fatal("model-chosen name or argument persisted")
				}
				var e diagnosticlog.Event
				if json.Unmarshal(scanner.Bytes(), &e) != nil {
					t.Fatal("invalid event JSON")
				}
				switch e.Event {
				case "model_response_rejected":
					t.Fatalf("rejection event for a returned tool error: %+v", e)
				case "model_tool_error_returned":
					if e.Component != "agent" || e.Stage != tc.stage || e.Status != "failed" || e.Role != "worker" || e.Tool != "" || e.ResponseShape != nil {
						t.Fatalf("event %+v", e)
					}
					reasons = append(reasons, e.ReasonCode)
				}
			}
			if !reflect.DeepEqual(reasons, tc.reasons) {
				t.Fatalf("returned reasons %v want %v", reasons, tc.reasons)
			}
		})
	}
}

// 받는 응답(글만, 등록된 도구의 맞는 인수)에는 거부 사건을 남기지 않는다.
func TestOpenRouterAcceptedResponseNoRejectionEvent(t *testing.T) {
	tools := []llm.ToolSchema{{Name: "fixture", InputSchema: map[string]any{"type": "object", "required": []string{"value"}, "properties": map[string]any{"value": map[string]any{"type": "integer"}}}}}
	for _, msg := range []llm.Message{
		{Content: []llm.ContentBlock{llm.TextBlock("No further authorized actions.")}},
		{Content: []llm.ContentBlock{{Type: llm.BlockToolUse, ID: "c1", Name: "fixture", Input: json.RawMessage(`{"value":7}`)}}},
	} {
		if reason, _, _ := inspectOpenRouterResponse(msg, tools, nil); reason != "" {
			t.Fatalf("accepted response rejected: %s", reason)
		}
	}
}

// 스키마 칸 이름은 스키마 properties로 닿는 이름만 남긴다(모델이 쓴 키는 남기지 않는다).
func TestOpenRouterSchemaShapeFieldFromSchemaOnly(t *testing.T) {
	schema := map[string]any{"type": "object", "properties": map[string]any{
		"items": map[string]any{"type": "array", "items": map[string]any{"type": "object", "required": []string{"id"}, "properties": map[string]any{"id": map[string]any{"type": "integer"}}}},
	}}
	if kind, field := openRouterSchemaShapeError(schema, json.RawMessage(`{"items":[{"id":1},{"x":2}]}`)); kind != "missing_required" || field != "items[1].id" {
		t.Fatalf("nested field %s %s", kind, field)
	}
	if !openRouterSchemaHasField(schema, "items[0].id") || openRouterSchemaHasField(schema, "items[0].other") || openRouterSchemaHasField(schema, "other") {
		t.Fatal("schema field check")
	}
}
