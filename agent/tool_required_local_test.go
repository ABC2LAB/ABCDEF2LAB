package agent

import (
	"context"
	"encoding/json"
	"iter"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/diagnosticlog"
	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
)

// requiredLocalProvider는 OpenRouter가 아닌 제공자다(로컬·합성 모델 경로). 우리 OpenRouter 응답 검사를 지나지 않으므로
// 도구 입력은 SDK 하네스의 실행 전 스키마 검사만 받는다. 첫 턴에 도구 호출 하나를 내고, 받은 요청을 남긴다.
type requiredLocalProvider struct {
	tool     string
	input    string
	requests []llm.CompletionRequest
}

func (p *requiredLocalProvider) Stream(_ context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	p.requests = append(p.requests, req)
	events := []llm.StreamEvent{{Type: llm.SETextDelta, Text: "done"}, {Type: llm.SEMessageDelta, StopReason: "end_turn"}}
	if len(p.requests) == 1 {
		events = []llm.StreamEvent{
			{Type: llm.SEToolUseStart, ToolID: "local-call", ToolName: p.tool},
			{Type: llm.SEToolInputJSON, Text: p.input},
			{Type: llm.SEMessageDelta, StopReason: "tool_use"},
		}
	}
	return func(yield func(llm.StreamEvent, error) bool) {
		for _, event := range events {
			if !yield(event, nil) {
				return
			}
		}
	}
}

func (p *requiredLocalProvider) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	acc := llm.NewAccumulator()
	for ev, err := range p.Stream(ctx, req) {
		if err != nil {
			return llm.Message{}, "", llm.Usage{}, err
		}
		acc.Add(ev)
	}
	return acc.Message(), acc.StopReason, acc.Usage, nil
}

// toolResult는 두 번째 요청에 실린 그 호출의 도구 결과 글과 오류 표시다.
func (p *requiredLocalProvider) toolResult(t *testing.T) (string, bool) {
	t.Helper()
	if len(p.requests) != 2 {
		t.Fatalf("도구 왕복 미완료: 요청 %d", len(p.requests))
	}
	for _, m := range p.requests[1].Messages {
		for _, b := range m.Content {
			if b.Type != llm.BlockToolResult || b.ToolUseID != "local-call" {
				continue
			}
			var text strings.Builder
			for _, c := range b.Content {
				text.WriteString(c.Text)
			}
			return text.String(), b.IsError
		}
	}
	t.Fatal("두 번째 요청에 도구 결과 없음")
	return "", false
}

// countingCoverageStore는 record_coverage 실행이 처음 부르는 자산 읽기를 센다. 0이면 도구 본문이 실행되지 않은 것이다.
type countingCoverageStore struct {
	*fakeCoverageStore
	reads int
}

func (s *countingCoverageStore) TaskEndpointAssets(taskID int64, limit int) ([]db.EndpointAsset, bool, error) {
	s.reads++
	return s.fakeCoverageStore.TaskEndpointAssets(taskID, limit)
}

const coverageAllNotApplicable = `"not_applicable":[{"kinds":["injection","stored_script","ssrf_redirect","path_traversal","user_enumeration","mass_assignment","numeric_and_replay","token_handling","known_versions","session_handling","request_forgery","security_config","data_exposure"],"reason":"static file"}]`

// 로컬·합성 모델 경로(OpenRouter 아님)에서 필수 칸이 빠진 도구 입력은 실행 전에 막힌다(#1279). 도구 본문은 불리지 않고,
// 모델에는 빠진 칸 이름이 든 오류 결과가 돌아간다. 고치기 전에는 obj()가 required를 []string으로 넣어 SDK 검사기
// (toStrings가 []any만 읽음)가 필수 칸 검사를 건너뛰었고, tried 없는 record_coverage가 그대로 실행됐다.
func TestLocalPathRejectsMissingRequiredBeforeToolRuns(t *testing.T) {
	for name, tc := range map[string]struct {
		input   string
		blocked string
	}{
		"entry without tried":     {`{"entries":[{"asset_ids":[13],` + coverageAllNotApplicable + `}]}`, `missing required property "tried"`},
		"entry without asset_ids": {`{"entries":[{"tried":[],` + coverageAllNotApplicable + `}]}`, `missing required property "asset_ids"`},
		"no entries":              {`{}`, `missing required property "entries"`},
		"nested reason missing":   {`{"entries":[{"asset_ids":[13],"tried":[],"not_applicable":[{"kinds":["injection"]}]}]}`, `missing required property "reason"`},
		// 필수 칸이 다 있으면 하네스 검사를 지나 도구 본문이 실행된다(검사가 모든 호출을 막는 것이 아님을 고정).
		"complete": {`{"entries":[{"asset_ids":[13],"tried":[],` + coverageAllNotApplicable + `}]}`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			store := &countingCoverageStore{fakeCoverageStore: &fakeCoverageStore{endpoints: coverageTestEndpoints()}}
			tool := newCoverageTool(store, 7, 3, "worker-1", nil)
			provider := &requiredLocalProvider{tool: coverageToolName, input: tc.input}
			session := agentcore.NewSession(agentcore.Options{
				Provider: provider, Tools: []actool.CoreTool{&diagnosticTool{CoreTool: tool}},
				PermissionMode: permission.ModeBypass, DisableBackgroundTasks: true, MaxTurns: 3, MaxDuration: 3 * time.Second,
			})
			defer session.Close()
			for range session.Prompt(t.Context(), "synthetic coverage") {
			}
			result, isError := provider.toolResult(t)
			if tc.blocked == "" {
				if store.reads != 1 || len(store.added) != 1 || isError {
					t.Fatalf("필수 칸이 다 있는 호출이 실행되지 않음: reads=%d added=%d error=%v result=%q", store.reads, len(store.added), isError, result)
				}
				return
			}
			if store.reads != 0 || len(store.added) != 0 {
				t.Fatalf("필수 칸이 빠진 호출이 실행됨: reads=%d added=%d result=%q", store.reads, len(store.added), result)
			}
			if !isError || !strings.Contains(result, "invalid tool input") || !strings.Contains(result, tc.blocked) {
				t.Fatalf("실행 전 거절 결과가 아님: error=%v result=%q", isError, result)
			}
		})
	}
}

// 진단 로그의 tool_schema_checked도 같은 검사기를 쓴다. 필수 칸이 빠진 입력은 failed·schema_invalid로 남는다(#1279).
func TestDiagnosticSchemaEventFailsOnMissingRequired(t *testing.T) {
	l, err := diagnosticlog.Create(t.TempDir(), "run", 42, "run")
	if err != nil {
		t.Fatal(err)
	}
	ctx := WithRunInfo(diagnosticlog.With(context.Background(), l), RunInfo{TaskID: 42, IntentID: 7})
	tool := newCoverageTool(&fakeCoverageStore{endpoints: coverageTestEndpoints()}, 42, 7, "worker-1", nil)
	ctx, _ = withDiagnosticTools(ctx, []actool.CoreTool{tool}, "planner")
	observeDiagnosticToolUse(ctx, coverageToolName, json.RawMessage(`{"entries":[{"asset_ids":[13],`+coverageAllNotApplicable+`}]}`))
	observeDiagnosticToolUse(ctx, coverageToolName, json.RawMessage(`{"entries":[{"asset_ids":[13],"tried":[],`+coverageAllNotApplicable+`}]}`))
	if err = l.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(l.Path())
	if err != nil {
		t.Fatal(err)
	}
	var checked []diagnosticlog.Event
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var e diagnosticlog.Event
		if json.Unmarshal([]byte(line), &e) != nil {
			t.Fatal("invalid event")
		}
		if e.Event == "tool_schema_checked" {
			checked = append(checked, e)
		}
	}
	if len(checked) != 2 || checked[0].Status != "failed" || checked[0].ReasonCode != "schema_invalid" || checked[0].Tool != coverageToolName ||
		checked[1].Status != "succeeded" || checked[1].ReasonCode != "" {
		t.Fatalf("tool_schema_checked가 필수 칸 누락을 가르지 못함: %+v", checked)
	}
}

// obj()가 만든 스키마의 required는 SDK 검사기가 읽는 []any다. 필수 칸이 없으면 required 키를 두지 않는다.
func TestObjRequiredIsReadableBySDKValidator(t *testing.T) {
	schema := obj(map[string]any{"a": str("a"), "b": obj(map[string]any{"c": intp("c")}, "c")}, "a", "b")
	required, ok := schema["required"].([]any)
	if !ok || len(required) != 2 || required[0] != "a" || required[1] != "b" {
		t.Fatalf("required 모양: %#v", schema["required"])
	}
	if _, has := obj(map[string]any{"a": str("a")})["required"]; has {
		t.Fatal("필수 칸 없는 스키마에 required 키")
	}
	for input, want := range map[string]string{
		`{"a":"x","b":{"c":1}}`: "",
		`{"b":{"c":1}}`:         `missing required property "a"`,
		`{"a":"x"}`:             `missing required property "b"`,
		`{"a":"x","b":{}}`:      `missing required property "c"`,
	} {
		err := actool.ValidateInput(schema, json.RawMessage(input))
		if (want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), want)) {
			t.Fatalf("%s: err=%v, want %q", input, err, want)
		}
	}
	// 모델에 보내는 스키마 JSON은 []string일 때와 글자 그대로 같다.
	got, err := json.Marshal(schema)
	if err != nil {
		t.Fatal(err)
	}
	legacy := map[string]any{"type": "object", "required": []string{"a", "b"}, "properties": map[string]any{
		"a": str("a"), "b": map[string]any{"type": "object", "required": []string{"c"}, "properties": map[string]any{"c": intp("c")}},
	}}
	want, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("스키마 JSON이 달라짐:\n got %s\nwant %s", got, want)
	}
}
