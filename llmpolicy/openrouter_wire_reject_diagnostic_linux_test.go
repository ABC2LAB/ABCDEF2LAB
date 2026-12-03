//go:build linux

package llmpolicy

import (
	"fmt"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/internal/diagnosticlog"
)

// transport가 HTTP 200 응답을 버리면(도구 호출 계약·회계 검사) 어느 검사에 걸렸는지, finish_reason, 응답 모양, 응답이 밝힌
// 제공자 이름을 진단 로그에 남긴다(사용자 2026-12-03: 12/3 밤 NodeGoat response_invalid 2건이 어느 조건인지 기록이 없었다).
// 응답 글·추론·인수 값·모델이 고른 이름은 남기지 않는다.
func TestOpenRouterWireRejectionDiagnostic(t *testing.T) {
	const secret = "private-wire-marker"
	request := func() *http.Request {
		r, _ := http.NewRequest("POST", openRouterEndpoint, strings.NewReader(`{"model":"qwen/qwen3.6-35b-a3b","messages":[{"role":"user","content":"synthetic"}],"max_tokens":100,"stream":false,"tools":[{"type":"function","function":{"name":"Bash","parameters":{"type":"object"}}}]}`))
		return r
	}
	reply := func(message, finish string) string {
		return `{"model":"qwen/qwen3.6-35b-a3b","provider":"Fixture","choices":[{"message":` + message + `,"finish_reason":` + finish + `}],"usage":{"prompt_tokens":10,"completion_tokens":2,"cost":0.000012}}`
	}
	call := func(id, name, args string) string {
		return `{"id":"` + id + `","type":"function","function":{"name":"` + name + `","arguments":"` + args + `"}}`
	}
	bash := func(args string) diagnosticlog.ToolCallShape {
		return diagnosticlog.ToolCallShape{Name: "Bash", ArgsError: args}
	}
	for _, tc := range []struct {
		name, body, reason, check, finish string
		shape                             *diagnosticlog.ResponseShape
	}{
		{"accepted", reply(`{"content":"done"}`, `"stop"`), "", "", "stop", nil},
		{"finish null with text", reply(`{"content":"`+secret+`","reasoning":"`+secret+`"}`, `null`), "response_invalid", "finish_reason_invalid", "none",
			&diagnosticlog.ResponseShape{Text: true, Thinking: true}},
		{"finish length", reply(`{"tool_calls":[`+call("c1", "Bash", `{\"command\":\"`+secret)+`]}`, `"length"`), "response_invalid", "finish_reason_invalid", "length",
			&diagnosticlog.ResponseShape{ToolCalls: 1, Tools: []diagnosticlog.ToolCallShape{bash("not_json")}}},
		{"reasoning object", reply(`{"content":"","reasoning":{"text":"`+secret+`"},"reasoning_content":[]}`, `null`), "response_invalid", "finish_reason_invalid", "none",
			&diagnosticlog.ResponseShape{Thinking: true}},
		{"empty reasoning", reply(`{"content":null,"reasoning":[],"reasoning_content":{ }}`, `null`), "response_invalid", "finish_reason_invalid", "none",
			&diagnosticlog.ResponseShape{}},
		{"finish unknown", reply(`{"content":"x"}`, `"`+secret+`"`), "response_invalid", "finish_reason_invalid", "other", &diagnosticlog.ResponseShape{Text: true}},
		{"tool id missing", reply(`{"tool_calls":[`+call("", "Bash", `{}`)+`]}`, `"tool_calls"`), "response_invalid", "tool_id_invalid", "tool_calls",
			&diagnosticlog.ResponseShape{ToolCalls: 1, Tools: []diagnosticlog.ToolCallShape{{Name: "Bash", IDInvalid: true}}}},
		{"tool unknown", reply(`{"tool_calls":[`+call("c1", "Bash_"+secret, `{}`)+`]}`, `"tool_calls"`), "response_invalid", "tool_unknown", "tool_calls",
			&diagnosticlog.ResponseShape{ToolCalls: 1, Tools: []diagnosticlog.ToolCallShape{{Name: "unregistered"}}}},
		{"tool type", reply(`{"tool_calls":[{"id":"c1","type":"`+secret+`","function":{"name":"Bash","arguments":"{}"}}]}`, `"tool_calls"`), "response_invalid", "tool_type_invalid", "tool_calls",
			&diagnosticlog.ResponseShape{ToolCalls: 1, Tools: []diagnosticlog.ToolCallShape{{Name: "Bash"}}}},
		{"args not object", reply(`{"tool_calls":[`+call("c1", "Bash", `[\"`+secret+`\"]`)+`]}`, `"tool_calls"`), "response_invalid", "tool_args_invalid", "tool_calls",
			&diagnosticlog.ResponseShape{ToolCalls: 1, Tools: []diagnosticlog.ToolCallShape{bash("not_object")}}},
		{"finish without tools", reply(`{"content":"x"}`, `"tool_calls"`), "response_invalid", "finish_tool_mismatch", "tool_calls", &diagnosticlog.ResponseShape{Text: true}},
		{"choice error", reply(`{"content":"x"}`, `"stop","error":{"message":"`+secret+`"}`), "response_invalid", "choice_error", "stop", &diagnosticlog.ResponseShape{Text: true}},
		{"two choices", strings.Replace(reply(`{"content":"x"}`, `"stop"`), `"choices":[`, `"choices":[{"message":{"content":"y"},"finish_reason":"stop"},`, 1), "response_invalid", "choices_invalid", "none",
			&diagnosticlog.ResponseShape{}},
		{"model mismatch", strings.Replace(reply(`{"content":"x"}`, `"stop"`), `"model":"qwen/qwen3.6-35b-a3b"`, `"model":"other/model"`, 1), "accounting_unknown", "model_mismatch", "stop", nil},
		{"usage missing", strings.Replace(reply(`{"content":"x"}`, `"stop"`), `"cost":0.000012`, `"cost":null`, 1), "accounting_unknown", "usage_invalid", "stop", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, log := routerDiagnosticFixture(t)
			slot := &OpenRouterCall{}
			ctx = WithOpenRouterCall(ctx, slot)
			p := samplingPolicy(t, routingManifest(t, 4, pinnedRoutingJSON))
			c := openRouterClient(p, openRouterRT(func(*http.Request) (*http.Response, error) { return openRouterResponse(tc.body), nil }))
			resp, err := c.Do(request().WithContext(ctx))
			if (err == nil) != (tc.reason == "") {
				t.Fatalf("accepted=%v want %v", err == nil, tc.reason == "")
			}
			if resp != nil {
				_ = resp.Body.Close()
			}
			var finished []diagnosticlog.Event
			for _, e := range routerDiagnosticEvents(t, log) {
				if e.Event == "model_request_finished" {
					finished = append(finished, e)
				}
			}
			if raw, err := os.ReadFile(log.Path()); err != nil || strings.Contains(string(raw), secret) {
				t.Fatal("response text, argument value or model-chosen name persisted")
			}
			if len(finished) != 1 {
				t.Fatalf("finished events %d", len(finished))
			}
			e := finished[0]
			wantProvider := "Fixture"
			if tc.reason == "" {
				wantProvider = ""
			}
			if e.ReasonCode != tc.reason || e.ResponseCheck != tc.check || e.FinishReason != tc.finish || e.ProviderName != wantProvider || !reflect.DeepEqual(e.ResponseShape, tc.shape) {
				t.Fatalf("event reason=%q check=%q finish=%q provider=%q shape=%+v", e.ReasonCode, e.ResponseCheck, e.FinishReason, e.ProviderName, e.ResponseShape)
			}
			// 모델 출력 계약 위반만 호출 칸에 검사 이름·모양을 남긴다(모델 예산이 고칠 점을 붙여 다시 묻는 근거). 제공자 쪽
			// 실패(응답·선택지 error, finish_reason 이상, 선택지 수)와 회계 검사는 칸을 비워 지금처럼 다시 보낸다.
			wantSlot := map[string]bool{"tool_id_invalid": true, "tool_type_invalid": true, "tool_unknown": true, "tool_args_invalid": true, "finish_tool_mismatch": true}[tc.check]
			got := slot.Result()
			if wantSlot != (got.ResponseCheck != "") || wantSlot && (got.ResponseCheck != tc.check || !reflect.DeepEqual(got.ResponseShape, tc.shape)) {
				t.Fatalf("call slot check=%q shape=%+v", got.ResponseCheck, got.ResponseShape)
			}
			if encoded := fmt.Sprintf("%+v", got); strings.Contains(encoded, secret) {
				t.Fatal("call slot carries response text, argument value or model-chosen name")
			}
		})
	}
}
