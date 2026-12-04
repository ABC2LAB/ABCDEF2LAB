package agent

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/harness"
	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
)

// scriptedOpenRouter는 OpenRouter 제공자(우리 응답·기록 검사 포함)에 차례로 응답을 돌려주는 가짜 HTTP다. 받은 요청 본문을 남긴다.
type scriptedOpenRouter struct {
	mu        sync.Mutex
	responses []string
	requests  []openRouterWireRequest
}

type openRouterWireRequest struct {
	Messages []struct {
		Role       string          `json:"role"`
		Content    json.RawMessage `json:"content"`
		ToolCallID string          `json:"tool_call_id"`
	} `json:"messages"`
	Tools []struct {
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	} `json:"tools"`
}

func (s *scriptedOpenRouter) provider(t *testing.T) llm.Provider {
	t.Helper()
	c := &http.Client{Transport: openRouterSDKRT(func(r *http.Request) (*http.Response, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		var req openRouterWireRequest
		body, _ := io.ReadAll(r.Body)
		if json.Unmarshal(body, &req) != nil {
			t.Error("request body is not JSON")
		}
		s.requests = append(s.requests, req)
		reply := `{"choices":[{"message":{"content":"done"},"finish_reason":"stop"}]}`
		if len(s.responses) > 0 {
			reply, s.responses = s.responses[0], s.responses[1:]
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(reply)), Header: make(http.Header)}, nil
	})}
	p, err := openRouterSDKConfig().newOpenRouterProviderWithClient(c)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// toolCallsReply는 도구 호출만 든 응답이다. calls는 (id, 이름, 인수 JSON) 셋씩이다.
func toolCallsReply(calls ...[3]string) string {
	out := make([]map[string]any, 0, len(calls))
	for _, c := range calls {
		out = append(out, map[string]any{"id": c[0], "type": "function", "function": map[string]any{"name": c[1], "arguments": c[2]}})
	}
	b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"tool_calls": out}, "finish_reason": "tool_calls"}}})
	return string(b)
}

// toolResult는 요청 기록에서 그 호출 ID의 도구 결과 글이다.
func (r openRouterWireRequest) toolResult(id string) (string, bool) {
	for _, m := range r.Messages {
		if m.Role != "tool" || m.ToolCallID != id {
			continue
		}
		var text string
		if json.Unmarshal(m.Content, &text) == nil {
			return text, true
		}
		var parts []struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(m.Content, &parts)
		var b strings.Builder
		for _, p := range parts {
			b.WriteString(p.Text)
		}
		return b.String(), true
	}
	return "", false
}

func (r openRouterWireRequest) offers(name string) bool {
	for _, t := range r.Tools {
		if t.Function.Name == name {
			return true
		}
	}
	return false
}

type countingTool struct {
	mu    sync.Mutex
	calls int
}

func (c *countingTool) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

func (c *countingTool) build(name string, schema map[string]any) actool.CoreTool {
	return actool.Build(actool.Spec{Name: name, Description: "owned fixture", Schema: schema, Run: func(context.Context, json.RawMessage, *actool.ToolContext) (actool.Result, error) {
		c.mu.Lock()
		c.calls++
		c.mu.Unlock()
		return actool.Text("fixture ran"), nil
	}})
}

// 이번 요청 목록에 없는 이름을 부르면 응답을 버리지 않고 하네스가 `Error: unknown tool` 오류 결과를 돌려주며, 그 호출과
// 오류 결과가 든 기록으로 다음 요청이 나가 루프가 이어진다(원본 norma harness/tools.go:31).
func TestUnknownToolNameReturnsHarnessErrorAndLoopContinues(t *testing.T) {
	fake := &scriptedOpenRouter{responses: []string{
		toolCallsReply([3]string{"call-1", "fixture_typo", `{}`}),
		toolCallsReply([3]string{"call-2", "fixture", `{"value":7}`}),
	}}
	fixture := &countingTool{}
	opts := agentcore.Options{Provider: fake.provider(t), PermissionMode: permission.ModeBypass, NonStreaming: true, MaxTurns: 5,
		DisableBackgroundTasks: true, Tools: []actool.CoreTool{fixture.build("fixture", map[string]any{"type": "object", "properties": map[string]any{"value": map[string]any{"type": "integer"}}})}}
	final, reason, err := captureRun(t.Context(), opts, sessionStageWorker, "synthetic", nil)
	if err != nil || reason != harness.ReasonCompleted || final != "done" {
		t.Fatalf("loop did not continue after unknown tool: final=%q reason=%v err=%v", final, reason, err)
	}
	if len(fake.requests) != 3 || fixture.count() != 1 {
		t.Fatalf("requests=%d fixture calls=%d", len(fake.requests), fixture.count())
	}
	if got, ok := fake.requests[1].toolResult("call-1"); !ok || !strings.Contains(got, `Error: unknown tool "fixture_typo"`) {
		t.Fatalf("unknown tool result = %q", got)
	}
}

// 탐색 세션에서 모르는 이름이 나와도 탐색이 끝나지 않고 다음 턴에 발견 보고까지 간다(12/3 crAPI 탐색: 같은 사유 안내 두 번 뒤
// 호출 실패로 탐색 PARTIAL).
func TestExplorationContinuesAfterUnknownToolName(t *testing.T) {
	fake := &scriptedOpenRouter{responses: []string{
		toolCallsReply([3]string{"call-1", "browser_navigate", `{"url":"https://owned.test/"}`}),
		toolCallsReply([3]string{"call-2", "report_discovery", `{"discoveries":[{"method":"GET","path":"/read/api"}]}`}),
	}}
	w := NewWorker(fake.provider(t), "owned", t.TempDir(), nil, 0, 10)
	w.SetNonStreaming(func() bool { return true })
	reporter := &recordingDiscoveryReporter{n: 1}
	result, err := w.ExecuteExploration(t.Context(), explorationOptions(reporter), nil)
	if err != nil || result.Reason != harness.ReasonCompleted || len(reporter.calls) != 1 || len(fake.requests) != 3 {
		t.Fatalf("exploration ended on unknown tool: reason=%v err=%v reports=%d requests=%d", result.Reason, err, len(reporter.calls), len(fake.requests))
	}
	if got, ok := fake.requests[1].toolResult("call-1"); !ok || !strings.Contains(got, `Error: unknown tool "browser_navigate"`) {
		t.Fatalf("unknown tool result = %q", got)
	}
}

// 마무리 턴에 숨긴 도구(그 별칭 포함)를 부르면 실행하지 않고 오류 결과를 돌려준다(원본은 실행한다). 일반 턴에서는 그대로
// 실행되고, 앞 턴 호출과 오류 결과가 든 기록으로 다음 마무리 요청이 나간다.
func TestSettlementHiddenToolReturnsErrorWithoutRunning(t *testing.T) {
	fake := &scriptedOpenRouter{responses: []string{
		toolCallsReply([3]string{"call-1", "Bash", `{"command":"true"}`}),
		toolCallsReply([3]string{"call-2", "Bash", `{"command":"true"}`}, [3]string{"call-3", "bash", `{"command":"true"}`}, [3]string{"call-4", "report", `{}`}),
	}}
	bash, report := &countingTool{}, &countingTool{}
	bashTool := bash.build("Bash", map[string]any{"type": "object", "required": []any{"command"}, "properties": map[string]any{"command": map[string]any{"type": "string"}}})
	// 원본 경로처럼 별칭은 지연 도구로 등록부에만 있다(addToolAliases).
	alias := &aliasTool{CoreTool: bashTool, name: "bash"}
	opts := agentcore.Options{Provider: fake.provider(t), PermissionMode: permission.ModeBypass, NonStreaming: true, MaxTurns: 1, DisableBackgroundTasks: true,
		Tools: []actool.CoreTool{bashTool, alias, report.build("report", map[string]any{"type": "object"})}, DeferredTools: []string{"bash"},
		Settlement: &harness.Settlement{Prompt: "Wrap up.", MaxTurns: 2, DisabledTools: []string{"Bash"}}}
	if _, _, err := captureRun(t.Context(), opts, sessionStageWorker, "synthetic", nil); err != nil {
		t.Fatal(err)
	}
	if len(fake.requests) != 3 {
		t.Fatalf("requests %d", len(fake.requests))
	}
	if !fake.requests[0].offers("Bash") || fake.requests[1].offers("Bash") || fake.requests[1].offers("bash") || !fake.requests[1].offers("report") {
		t.Fatal("settlement did not hide Bash from the request")
	}
	// 일반 턴의 Bash 1번만 실행됐다. 마무리 턴의 Bash·별칭은 실행되지 않았고, 숨기지 않은 도구는 실행됐다.
	if bash.count() != 1 || report.count() != 1 {
		t.Fatalf("bash ran %d times, report %d", bash.count(), report.count())
	}
	for _, id := range []string{"call-2", "call-3"} {
		if got, ok := fake.requests[2].toolResult(id); !ok || !strings.Contains(got, "is not available in this turn") {
			t.Fatalf("hidden tool %s result = %q", id, got)
		}
	}
	if got, _ := fake.requests[1].toolResult("call-1"); got != "fixture ran" {
		t.Fatalf("normal-turn Bash result = %q", got)
	}
}

// 하네스 스키마 검사에 걸리는 인수는 응답을 버리지 않고 하네스가 오류 결과로 돌려주며, 그 기록으로 다음 요청이 나간다.
// 같은 호출에 오류 아닌 결과가 붙은 기록은 여전히 거부한다(검사를 건너뛰고 실행된 호출).
func TestSchemaMismatchReturnsHarnessErrorAndHistoryRequiresIt(t *testing.T) {
	schema := map[string]any{"type": "object", "required": []any{"value"}, "properties": map[string]any{"value": map[string]any{"type": "integer"}}}
	fake := &scriptedOpenRouter{responses: []string{toolCallsReply([3]string{"call-1", "fixture", `{"value":"seven"}`})}}
	fixture := &countingTool{}
	opts := agentcore.Options{Provider: fake.provider(t), PermissionMode: permission.ModeBypass, NonStreaming: true, MaxTurns: 3,
		DisableBackgroundTasks: true, Tools: []actool.CoreTool{fixture.build("fixture", schema)}}
	if final, _, err := captureRun(t.Context(), opts, sessionStageWorker, "synthetic", nil); err != nil || final != "done" {
		t.Fatalf("final=%q err=%v", final, err)
	}
	if fixture.count() != 0 || len(fake.requests) != 2 {
		t.Fatalf("fixture ran %d, requests %d", fixture.count(), len(fake.requests))
	}
	if got, ok := fake.requests[1].toolResult("call-1"); !ok || !strings.Contains(got, "Error: invalid tool input") {
		t.Fatalf("schema mismatch result = %q", got)
	}
	tools := []llm.ToolSchema{{Name: "fixture", InputSchema: schema}}
	history := func(isError bool) llm.CompletionRequest {
		return llm.CompletionRequest{Tools: tools, Messages: []llm.Message{
			llm.UserText("synthetic"),
			{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.BlockToolUse, ID: "call-1", Name: "fixture", Input: json.RawMessage(`{"value":"seven"}`)}}},
			{Role: llm.RoleUser, Content: []llm.ContentBlock{llm.ToolResultText("call-1", "result", isError)}},
		}}
	}
	if !validOpenRouterHistory(t.Context(), history(true)) {
		t.Fatal("schema mismatch with an error result refused")
	}
	if validOpenRouterHistory(t.Context(), history(false)) {
		t.Fatal("schema mismatch with a successful result accepted")
	}
	// 스스로 입력을 검사하는 도구는 그 도구가 정한 결과를 받는다.
	raw := withSessionTools(t.Context(), &sessionTools{raw: map[string]bool{"fixture": true}})
	if !validOpenRouterHistory(raw, history(false)) {
		t.Fatal("raw-input tool result refused")
	}
}

// 세션 도구 경계는 숨길 도구와 그 별칭만 감싸고, 스스로 입력을 검사하는 도구 여부를 그대로 둔다.
func TestGuardSessionToolsWrapsOnlyHiddenTools(t *testing.T) {
	raw := actool.Build(actool.Spec{Name: "submit", Schema: map[string]any{"type": "object"}, RawInput: true, Run: func(context.Context, json.RawMessage, *actool.ToolContext) (actool.Result, error) {
		return actool.Text("ok"), nil
	}})
	bash := (&countingTool{}).build("Bash", map[string]any{"type": "object"})
	other := (&countingTool{}).build("other", map[string]any{"type": "object"})
	opts := guardSessionTools(agentcore.Options{Provider: &explorationProvider{}, Tools: []actool.CoreTool{raw, bash, &aliasTool{CoreTool: bash, name: "bash"}, other},
		Settlement: &harness.Settlement{DisabledTools: []string{"Bash"}}}, sessionStageWorker)
	if _, ok := opts.Tools[0].(*settlementHiddenTool); ok {
		t.Fatal("raw tool wrapped")
	}
	if _, ok := opts.Tools[3].(*settlementHiddenTool); ok {
		t.Fatal("visible tool wrapped")
	}
	for _, i := range []int{1, 2} {
		if _, ok := opts.Tools[i].(*settlementHiddenTool); !ok {
			t.Fatalf("hidden tool %d not wrapped", i)
		}
	}
	st := opts.Provider.(sessionToolsProvider).st
	if !st.isRaw("submit") || !st.isHidden("Bash") || !st.isHidden("bash") || st.isHidden("other") {
		t.Fatal("session tool classes")
	}
	// 요청이 기록되기 전에는 막지 않고, 목록에 없으면 막는다.
	if !st.isOffered("Bash") {
		t.Fatal("blocked before any request")
	}
	st.record([]llm.ToolSchema{{Name: "other"}})
	if st.isOffered("Bash") {
		t.Fatal("hidden tool offered")
	}
	// 도구 없는 요청(대화 압축 요약)은 턴 목록을 바꾸지 않는다. 일반 턴 중 압축이 끼어도 그 턴에 실린 도구는 막지 않는다.
	st.record([]llm.ToolSchema{{Name: "Bash"}, {Name: "other"}})
	st.record(nil)
	if !st.isOffered("Bash") || !st.isOffered("other") {
		t.Fatal("tool-less request reset the turn list")
	}
}
