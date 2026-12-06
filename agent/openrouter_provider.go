package agent

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/Autumn-27/artex/internal/diagnosticlog"
	"github.com/Autumn-27/artex/llmpolicy"
	"github.com/Autumn-27/norma/llm"
	actool "github.com/Autumn-27/norma/tool"
)

var ErrOpenRouterProvider = errors.New("llm: OpenRouter 요청이 차단되었거나 실패했습니다")

// NewOpenRouterProvider는 로컬 팩터리와 분리된 명시적 외부 송신 경로다.
func (c Config) NewOpenRouterProvider(policy *llmpolicy.OpenRouterPolicy) (llm.Provider, error) {
	if policy == nil || c.Format != llm.FormatOpenAI || c.BaseURL != llmpolicy.OpenRouterBaseURL || c.Model != policy.Model() ||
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
	return openRouterProvider{inner: inner, model: c.Model}, nil
}

type openRouterProvider struct {
	inner llm.Provider
	// model은 승인 manifest의 모델이다(진단 로그 모델 칸).
	model string
}

func (p openRouterProvider) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) { yield(llm.StreamEvent{}, ErrOpenRouterProvider) }
}
func (p openRouterProvider) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	if !validOpenRouterHistory(ctx, req) {
		// 보내기 전 거부는 transport에 닿지 않아 다른 기록이 없다. 모델 예산은 이 실패를 예산 오류로 돌려주므로,
		// 진단 로그에 사유를 남겨 원인을 찾을 수 있게 한다(내용은 남기지 않는다).
		_ = diagnosticlog.Emit(ctx, diagnosticlog.Event{Component: "openrouter", Event: "model_request_denied", Stage: "model_call", Status: "denied", ReasonCode: "history_invalid", Model: p.model, Role: diagnosticlog.RoleFrom(ctx)})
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
	st := sessionToolsFrom(ctx)
	reason, shape, returned := inspectOpenRouterResponse(msg, req.Tools, st)
	if reason != "" {
		// transport는 이 응답을 성공(200·출력 토큰)으로 남겼다. 여기서 버리면 다른 기록이 없어, 사유와 응답 모양을 진단 로그에
		// 남긴다(12/3 최종 체인 crAPI·NodeGoat 탐색: 200 응답 셋을 버리고 같은 요청을 다시 보냈는데 왜 버렸는지 남지 않음).
		// 응답 글·추론·인수 값은 남기지 않는다.
		_ = diagnosticlog.Emit(ctx, diagnosticlog.Event{Component: "openrouter", Event: "model_response_rejected", Stage: "model_call", Status: "failed", ReasonCode: reason,
			Model: p.model, Role: diagnosticlog.RoleFrom(ctx), OutputTokens: int64(max(usage.OutputTokens, 0)), ResponseShape: &shape})
		return llm.Message{}, "", llm.Usage{}, newOpenRouterResponseRejected(reason, shape)
	}
	// 받은 응답의 도구 호출 중 하네스가 실행하지 않고 오류 결과로 돌려줄 것을 남긴다(원본 norma harness/tools.go 동작).
	// 숨긴 도구는 그 도구가 불릴 때 따로 남긴다(settlementHiddenTool).
	for _, r := range returned {
		emitToolErrorReturned(ctx, st, r)
	}
	return msg, stop, usage, nil
}

// OpenRouterResponseRejected는 transport가 받은 응답을 이 층이 버렸다는 오류다(ErrOpenRouterProvider로도 걸린다). 같은 요청을
// 다시 보내면 같은 답이 오므로(12/3 오전 crAPI 탐색: 1066토큰 응답 셋), 다시 보내는 쪽은 Correction으로 고칠 점을 붙여 다시
// 묻는다. 칸은 모두 프로그램이 아는 값이다: 사유는 고정 어휘, 도구 이름은 이 요청에 등록된 도구, 칸 이름은 그 도구 스키마에서
// 찾은 칸, 인수 오류는 고정 어휘. 모델이 쓴 글·인수 값은 싣지 않는다.
type OpenRouterResponseRejected struct {
	Reason    string
	Tool      string
	Field     string
	ArgsError string
}

// NewOpenRouterResponseRejected는 transport가 호출 칸에 남긴 검사 이름·응답 모양으로 같은 오류를 만든다(모델 예산이 같은
// 안내 경로로 다시 묻게).
func NewOpenRouterResponseRejected(reason string, shape diagnosticlog.ResponseShape) *OpenRouterResponseRejected {
	return newOpenRouterResponseRejected(reason, shape)
}

func newOpenRouterResponseRejected(reason string, shape diagnosticlog.ResponseShape) *OpenRouterResponseRejected {
	out := &OpenRouterResponseRejected{Reason: reason}
	for _, call := range shape.Tools {
		if call.ArgsError == "" && !call.IDInvalid {
			continue
		}
		if call.Name != diagnosticlog.UnregisteredToolName {
			out.Tool = call.Name
		}
		out.Field, out.ArgsError = call.ArgsField, call.ArgsError
		break
	}
	return out
}

func (e *OpenRouterResponseRejected) Error() string { return ErrOpenRouterProvider.Error() }
func (e *OpenRouterResponseRejected) Unwrap() error { return ErrOpenRouterProvider }

// Correction은 다음 요청에 붙일 영어 안내 한 줄이다(모델이 읽는 글). 같은 사유·도구·칸이면 같은 글이라, 다시 보내는 쪽은 이
// 글이 앞에 보낸 안내와 같으면 같은 요청이 되므로 보내지 않는다.
func (e *OpenRouterResponseRejected) Correction() string {
	const head = "Your previous response was discarded and not added to the conversation: "
	const tail = " Respond again: call one of the available tools with arguments that match its input schema exactly, or reply in text."
	call := "a tool call"
	if e.Tool != "" {
		call = "the " + e.Tool + " tool call"
	}
	field := ""
	if e.Field != "" {
		field = " field \"" + e.Field + "\""
	}
	var why string
	switch e.Reason {
	case "response_empty":
		why = "it contained neither text nor a tool call."
	case "tool_id_invalid":
		why = "it contained tool calls with a missing or repeated call id; make each tool call once."
	case "tool_type_invalid":
		why = "it contained a tool call whose type was not \"function\"."
	case "finish_tool_mismatch":
		why = "its finish reason did not match whether it contained tool calls."
	case "tool_args_invalid":
		switch e.ArgsError {
		case "not_json":
			why = "the arguments of " + call + " were not valid JSON."
		default:
			why = "the arguments of " + call + " were not a JSON object."
		}
	case "tool_schema_invalid":
		switch e.ArgsError {
		case "missing_required":
			if field == "" {
				why = "the arguments of " + call + " were missing a required field."
			} else {
				why = "the arguments of " + call + " were missing the required" + field + "."
			}
		case "wrong_type":
			if field == "" {
				why = "the arguments of " + call + " had a field of the wrong type."
			} else {
				why = "the arguments of " + call + " had the wrong type for" + field + "."
			}
		default:
			why = "the arguments of " + call + " did not match its input schema."
		}
	default:
		why = "it could not be used."
	}
	return head + why + tail
}

// WithOpenRouterCorrection은 req에 안내 한 줄을 붙인 사본이다(req는 바꾸지 않는다). 마지막 메시지가 사용자 메시지면 그
// 메시지 끝에 글 조각으로 붙이고(도구 결과 뒤 사용자 글이 된다), 아니면 사용자 메시지를 하나 더한다. 버린 응답은 기록에
// 넣지 않는다(validOpenRouterHistory 규칙 그대로).
func WithOpenRouterCorrection(req llm.CompletionRequest, note string) llm.CompletionRequest {
	out := req
	out.Messages = slices.Clone(req.Messages)
	if n := len(out.Messages); n > 0 && out.Messages[n-1].Role == llm.RoleUser {
		last := out.Messages[n-1]
		text := note
		if slices.ContainsFunc(last.Content, func(b llm.ContentBlock) bool { return b.Type == llm.BlockText }) {
			text = "\n\n" + note
		}
		last.Content = append(slices.Clone(last.Content), llm.TextBlock(text))
		out.Messages[n-1] = last
		return out
	}
	out.Messages = append(out.Messages, llm.Message{Role: llm.RoleUser, Content: []llm.ContentBlock{llm.TextBlock(note)}})
	return out
}

func validOpenRouterObject(raw json.RawMessage) bool {
	return llmpolicy.ValidOpenRouterToolArguments(raw)
}

func validOpenRouterTools(msg llm.Message, tools []llm.ToolSchema) bool {
	reason, _, _ := inspectOpenRouterResponse(msg, tools, nil)
	return reason == ""
}

// inspectOpenRouterResponse는 받은 응답을 받을지 본다. 버리면 사유(첫 문제 하나)와 응답 모양을 돌려준다. 글도 도구 호출도
// 없으면 response_empty, 도구 호출은 ID 빠짐·겹침 tool_id_invalid → 인수가 JSON 객체가 아님 tool_args_invalid → 하네스가
// 못 잡는 스키마 불일치 tool_schema_invalid 순서로 본다. 모양에는 모든 도구 호출을 남긴다.
//
// 버리지 않는 도구 호출 문제는 원본 norma 하네스가 실행하지 않고 오류 결과로 돌려준다(harness/tools.go). 받은 응답에서 그렇게
// 될 호출의 사유를 returned로 돌려준다: 이번 요청 목록에 없는 이름(tool_unknown, 하네스 `Error: unknown tool`) · 하네스
// 스키마 검사에 걸리는 인수(tool_schema_invalid, `Error: invalid tool input`). 예전에는 둘 다 응답을 버렸다(#323, 11/08).
// 마무리 턴에 숨긴 도구·지연 도구는 등록부에 있어 하네스가 찾으므로 여기서 모르는 이름으로 세지 않는다(숨긴 도구는
// settlementHiddenTool이 오류 결과로 돌려준다).
//
// 하네스 스키마 검사(tool.ValidateInput)는 도구가 내놓은 스키마를 그대로 읽어서, Go 타입으로 적은 required([]string)는
// 읽지 못한다. 그래서 정규화한 스키마로만 걸리는 불일치(필수 칸 빠짐)는 도구까지 가므로 지금처럼 버린다. 스스로 입력을
// 검사하는 도구(RawInput)는 하네스 검사를 건너뛰고 도구가 오류 결과를 돌려주므로 버리지 않는다.
func inspectOpenRouterResponse(msg llm.Message, tools []llm.ToolSchema, st *sessionTools) (string, diagnosticlog.ResponseShape, []string) {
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
	var returned []string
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
			case !validOpenRouterObject(b.Input):
				call.ArgsError = openRouterArgsShapeError(b.Input)
				fail("tool_args_invalid")
			case !registered:
				if !st.isHidden(b.Name) && !st.isDeferred(b.Name) {
					returned = append(returned, toolErrorUnknown)
				}
			case st.isRaw(b.Name):
			case !validOpenRouterSchemaInput(schema, b.Input):
				if actool.ValidateInput(schema, b.Input) != nil {
					returned = append(returned, toolErrorSchema)
					break
				}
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
	return reason, shape, returned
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

// validOpenRouterHistory는 보낼 요청의 대화 기록이 도구 호출·결과 계약을 지키는지 본다. ctx의 세션 도구 경계(있으면)로 스스로
// 입력을 검사하는 도구를 가린다.
func validOpenRouterHistory(ctx context.Context, req llm.CompletionRequest) bool {
	st := sessionToolsFrom(ctx)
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
	// mustFail은 스키마와 안 맞는 지난 호출이다. 하네스가 실행하지 않고 오류 결과를 돌려줬어야 한다.
	mustFail := map[string]bool{}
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
				// 숨긴 도구를 부르면 settlementHiddenTool이 실행하지 않고 오류 결과를 돌려준다. 이번 요청 목록에 없는 이름의 호출도
				// 같다(하네스 `Error: unknown tool` 오류 결과).
				// 스키마와 안 맞는 호출은 하네스가 오류 결과로 돌려준 것만 받는다(스스로 입력을 검사하는 도구는 그 도구가 정한다).
				if schema := names[b.Name]; schema != nil && !st.isRaw(b.Name) && !validOpenRouterSchemaInput(schema, b.Input) {
					mustFail[b.ID] = true
				}
				seen[b.ID] = true
				pending[b.ID] = true
			case llm.BlockToolResult:
				if msg.Role != llm.RoleUser || !pending[b.ToolUseID] || (mustFail[b.ToolUseID] && !b.IsError) {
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
