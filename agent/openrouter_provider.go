package agent

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"net/http"
	"regexp"
	"strings"

	"github.com/Autumn-27/artex/internal/diagnosticlog"
	"github.com/Autumn-27/artex/llmpolicy"
	"github.com/Autumn-27/norma/llm"
	actool "github.com/Autumn-27/norma/tool"
)

var ErrOpenRouterProvider = errors.New("llm: OpenRouter 요청이 차단되었거나 실패했습니다")

// NewOpenRouterProvider는 로컬 팩터리와 분리된 명시적 외부 송신 경로다.
func (c Config) NewOpenRouterProvider(policy *llmpolicy.OpenRouterPolicy) (llm.Provider, error) {
	if policy == nil || c.Format != llm.FormatOpenAI || c.BaseURL != llmpolicy.OpenRouterBaseURL || c.Model != llmpolicy.OpenRouterModel ||
		c.Proxy != "" || c.Stream || strings.TrimSpace(c.APIKey) == "" || c.SessionHeaderKey != "" || c.ThinkingType != "" || c.ReasoningEffort != "" ||
		(c.MaxTokensField != "" && c.MaxTokensField != "max_tokens") {
		return nil, ErrOpenRouterProvider
	}
	if policy.ValidateCallLimits(c.MaxTokens, c.ContextWindowK) != nil {
		return nil, ErrOpenRouterProvider
	}
	target := policy.Target()
	if target.Format != string(c.Format) || target.BaseURL != c.BaseURL || target.Model != c.Model {
		return nil, ErrOpenRouterProvider
	}
	client, err := llmpolicy.NewOpenRouterClient(policy)
	if err != nil {
		return nil, ErrOpenRouterProvider
	}
	return c.newOpenRouterProviderWithClient(client)
}

func (c Config) newOpenRouterProviderWithClient(client *http.Client) (llm.Provider, error) {
	c.Retry.ConnectAttempts = -1
	c.Retry.EmptyAttempts = -1
	inner, err := c.newProviderWithClient(client)
	if err != nil {
		return nil, ErrOpenRouterProvider
	}
	return openRouterProvider{inner: inner}, nil
}

type openRouterProvider struct{ inner llm.Provider }

func (p openRouterProvider) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) { yield(llm.StreamEvent{}, ErrOpenRouterProvider) }
}
func (p openRouterProvider) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	if !validOpenRouterHistory(req) {
		// 보내기 전 거부는 transport에 닿지 않아 다른 기록이 없다. 모델 예산은 이 실패를 예산 오류로 돌려주므로,
		// 진단 로그에 사유를 남겨 원인을 찾을 수 있게 한다(내용은 남기지 않는다).
		_ = diagnosticlog.Emit(ctx, diagnosticlog.Event{Component: "openrouter", Event: "model_request_denied", Stage: "model_call", Status: "denied", ReasonCode: "history_invalid", Model: llmpolicy.OpenRouterModel, Role: diagnosticlog.RoleFrom(ctx)})
		return llm.Message{}, "", llm.Usage{}, ErrOpenRouterProvider
	}
	msg, stop, usage, err := p.inner.Complete(ctx, req)
	if ctx.Err() != nil {
		return llm.Message{}, "", llm.Usage{}, ctx.Err()
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return llm.Message{}, "", llm.Usage{}, err
	}
	if err != nil {
		return llm.Message{}, "", llm.Usage{}, ErrOpenRouterProvider
	}
	if reason, shape := inspectOpenRouterResponse(msg, req.Tools); reason != "" {
		// transport는 이 응답을 성공(200·출력 토큰)으로 남겼다. 여기서 버리면 다른 기록이 없어, 사유와 응답 모양을 진단 로그에
		// 남긴다(12/3 최종 체인 crAPI·NodeGoat 탐색: 200 응답 셋을 버리고 같은 요청을 다시 보냈는데 왜 버렸는지 남지 않음).
		// 응답 글·추론·인수 값은 남기지 않는다.
		_ = diagnosticlog.Emit(ctx, diagnosticlog.Event{Component: "openrouter", Event: "model_response_rejected", Stage: "model_call", Status: "failed", ReasonCode: reason,
			Model: llmpolicy.OpenRouterModel, Role: diagnosticlog.RoleFrom(ctx), OutputTokens: int64(max(usage.OutputTokens, 0)), ResponseShape: &shape})
		return llm.Message{}, "", llm.Usage{}, ErrOpenRouterProvider
	}
	return msg, stop, usage, nil
}
func validOpenRouterObject(raw json.RawMessage) bool {
	return llmpolicy.ValidOpenRouterToolArguments(raw)
}

func validOpenRouterTools(msg llm.Message, tools []llm.ToolSchema) bool {
	reason, _ := inspectOpenRouterResponse(msg, tools)
	return reason == ""
}

// inspectOpenRouterResponse는 받은 응답을 받을지 본다. 버리면 사유(첫 문제 하나)와 응답 모양을 돌려준다. 글도 도구 호출도
// 없으면 response_empty, 도구 호출은 ID 빠짐·겹침 tool_id_invalid → 등록 안 된 이름 tool_unknown → 인수가 JSON 객체가
// 아님 tool_args_invalid → 등록 스키마와 안 맞음 tool_schema_invalid 순서로 본다. 모양에는 모든 도구 호출을 남긴다.
func inspectOpenRouterResponse(msg llm.Message, tools []llm.ToolSchema) (string, diagnosticlog.ResponseShape) {
	names := map[string]map[string]any{}
	for _, t := range tools {
		names[t.Name] = t.InputSchema
		if names[t.Name] == nil {
			names[t.Name] = map[string]any{}
		}
	}
	var shape diagnosticlog.ResponseShape
	reason := ""
	fail := func(r string) {
		if reason == "" {
			reason = r
		}
	}
	ids := map[string]bool{}
	for _, b := range msg.Content {
		switch b.Type {
		case llm.BlockText:
			shape.Text = shape.Text || strings.TrimSpace(b.Text) != ""
		case llm.BlockThinking:
			shape.Thinking = shape.Thinking || strings.TrimSpace(b.Thinking) != ""
		case llm.BlockToolUse:
			shape.ToolCalls++
			call := diagnosticlog.ToolCallShape{Name: diagnosticlog.UnregisteredToolName}
			schema, registered := names[b.Name]
			if registered && openRouterShapeName.MatchString(b.Name) {
				call.Name = b.Name
			}
			if b.ID == "" || ids[b.ID] {
				call.IDInvalid = true
				fail("tool_id_invalid")
			}
			ids[b.ID] = true
			switch {
			case !registered:
				fail("tool_unknown")
			case !validOpenRouterObject(b.Input):
				call.ArgsError = openRouterArgsShapeError(b.Input)
				fail("tool_args_invalid")
			case !validOpenRouterSchemaInput(schema, b.Input):
				call.ArgsError, call.ArgsField = openRouterSchemaShapeError(schema, b.Input)
				fail("tool_schema_invalid")
			}
			if len(shape.Tools) < diagnosticlog.MaxResponseShapeTools {
				shape.Tools = append(shape.Tools, call)
			}
		}
	}
	if !shape.Text && shape.ToolCalls == 0 {
		fail("response_empty")
	}
	return reason, shape
}

// 진단 로그 모양 칸이 받는 이름·스키마 칸 형식이다(diagnosticlog 검사와 같다). 맞지 않으면 남기지 않는다.
var (
	openRouterShapeName  = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
	openRouterShapeField = regexp.MustCompile(`^[A-Za-z0-9_.\[\]-]{1,128}$`)
	// 스키마 검사기(norma tool.ValidateInput)의 오류 문장이다. 칸 이름은 스키마의 properties·required에서 온다.
	openRouterMissingRequired = regexp.MustCompile(`^(.+): missing required property "(.+)"$`)
	openRouterWrongType       = regexp.MustCompile(`^(.+): expected [a-z]+$`)
)

func openRouterArgsShapeError(raw json.RawMessage) string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return "not_json"
	}
	return "not_object"
}

// openRouterSchemaShapeError는 스키마 불일치의 종류와 칸을 고른다. 칸 이름은 스키마에 있는 이름일 때만 남긴다.
func openRouterSchemaShapeError(schema map[string]any, raw json.RawMessage) (string, string) {
	encoded, err := json.Marshal(schema)
	if err != nil {
		return "", ""
	}
	var canonical map[string]any
	if json.Unmarshal(encoded, &canonical) != nil {
		return "", ""
	}
	verr := actool.ValidateInput(canonical, raw)
	if verr == nil {
		return "", ""
	}
	kind, field := "", ""
	if m := openRouterMissingRequired.FindStringSubmatch(verr.Error()); m != nil {
		kind, field = "missing_required", m[2]
		if m[1] != "input" {
			field = m[1] + "." + m[2]
		}
	} else if m := openRouterWrongType.FindStringSubmatch(verr.Error()); m != nil {
		kind, field = "wrong_type", m[1]
	}
	if kind == "" || !openRouterShapeField.MatchString(field) || !openRouterSchemaHasField(canonical, field) {
		return kind, ""
	}
	return kind, field
}

// openRouterSchemaHasField는 칸 이름(점·[i]로 이은 경로)이 스키마 properties로 닿는 이름인지 본다. 모델이 쓴 키는 남기지 않는다.
func openRouterSchemaHasField(schema map[string]any, field string) bool {
	if field == "input" {
		return true
	}
	cur := schema
	for _, part := range strings.Split(field, ".") {
		name, rest, _ := strings.Cut(part, "[")
		props, _ := cur["properties"].(map[string]any)
		next, ok := props[name].(map[string]any)
		if !ok {
			return false
		}
		cur = next
		for ; rest != ""; _, rest, _ = strings.Cut(rest, "[") {
			items, ok := cur["items"].(map[string]any)
			if !ok {
				return false
			}
			cur = items
		}
	}
	return true
}
func validOpenRouterHistory(req llm.CompletionRequest) bool {
	names := map[string]map[string]any{}
	for _, t := range req.Tools {
		if t.Name == "" || names[t.Name] != nil {
			return false
		}
		names[t.Name] = t.InputSchema
		if names[t.Name] == nil {
			names[t.Name] = map[string]any{}
		}
	}
	pending := map[string]bool{}
	seen := map[string]bool{}
	for _, msg := range req.Messages {
		for _, b := range msg.Content {
			switch b.Type {
			case llm.BlockToolUse:
				if msg.Role != llm.RoleAssistant || b.ID == "" || seen[b.ID] || b.Name == "" || !validOpenRouterObject(b.Input) {
					return false
				}
				// 마무리 턴(settlement)은 일부 도구를 요청에서 숨기지만(예: Worker의 Bash, 탐색의 Bash·브라우저), 앞 턴의
				// 호출은 기록에 남는다. 지금 요청에 있는 도구만 스키마로 검사하고, 숨긴 도구의 지난 호출은 객체인지까지만 본다.
				// 이걸 거부하면 턴 상한에 닿은 모든 세션이 마무리 요청을 보내기도 전에 실패한다(2026-11-14 실제 회차). 모델 응답이
				// 숨긴 도구를 부르면 transport의 등록 도구 이름 검사가 막는다.
				if schema := names[b.Name]; schema != nil && !validOpenRouterSchemaInput(schema, b.Input) {
					return false
				}
				seen[b.ID] = true
				pending[b.ID] = true
			case llm.BlockToolResult:
				if msg.Role != llm.RoleUser || !pending[b.ToolUseID] {
					return false
				}
				delete(pending, b.ToolUseID)
				for _, part := range b.Content {
					if part.Type != llm.BlockText {
						return false
					}
				}
			case llm.BlockThinking:
				// 추론 모델(Qwen3.5·Qwen3.6 등)이 앞 턴에 낸 추론이다. SDK는 이를 assistant 메시지의 reasoning_content로
				// 돌려보낸다(원본 동작). 이걸 거부하면 첫 응답 뒤 모든 호출이 보내기도 전에 실패한다(11/13 실제 모델 점검).
				// 모델이 쓴 자기 출력이라 assistant 메시지에만 둔다.
				if msg.Role != llm.RoleAssistant {
					return false
				}
			case llm.BlockText:
			default:
				return false
			}
		}
	}
	return len(pending) == 0
}

// SDK 검증기는 JSON 디코딩된 required 배열을 기대한다. 프로그램의 []string도 같은 의미로 정규화한다.
func validOpenRouterSchemaInput(schema map[string]any, raw json.RawMessage) bool {
	encoded, err := json.Marshal(schema)
	if err != nil {
		return false
	}
	var canonical map[string]any
	if json.Unmarshal(encoded, &canonical) != nil {
		return false
	}
	return actool.ValidateInput(canonical, raw) == nil
}
