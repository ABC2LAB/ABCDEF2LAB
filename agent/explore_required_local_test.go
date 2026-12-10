package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
)

// countingCallTool은 하네스가 도구 Call까지 갔는지 센다. 실행 전 스키마 검사에서 막히면 0이다.
type countingCallTool struct {
	actool.CoreTool
	calls int
}

func (t *countingCallTool) Call(ctx context.Context, input json.RawMessage, tc *actool.ToolContext) (actool.Result, error) {
	t.calls++
	return t.CoreTool.Call(ctx, input, tc)
}

// localToolRoundTrip은 OpenRouter가 아닌 제공자로 실제 SDK 하네스를 지나 도구 호출 하나를 보낸다. Call 횟수, 모델에 돌아간
// 결과 글, 오류 표시를 낸다.
func localToolRoundTrip(t *testing.T, tool actool.CoreTool, input string) (int, string, bool) {
	t.Helper()
	counted := &countingCallTool{CoreTool: tool}
	provider := &requiredLocalProvider{tool: tool.Name(), input: input}
	session := agentcore.NewSession(agentcore.Options{
		Provider: provider, Tools: []actool.CoreTool{counted},
		PermissionMode: permission.ModeBypass, DisableBackgroundTasks: true, MaxTurns: 3, MaxDuration: 3 * time.Second,
	})
	defer session.Close()
	for range session.Prompt(t.Context(), "synthetic exploration") {
	}
	result, isError := provider.toolResult(t)
	return counted.calls, result, isError
}

// 탐색 도구 둘은 required를 스키마에 직접 적는다. obj()와 같은 까닭으로(#1279) SDK 검사기가 읽는 []any여야 로컬·합성
// 모델 경로에서 필수 칸이 빠진 호출이 도구 Call 전에 막힌다. 고치기 전에는 Call까지 가서 도구 자체 검사가 거절했다.
func TestExploreToolsRejectMissingRequiredBeforeCall(t *testing.T) {
	switched := 0
	switchTool := func() actool.CoreTool {
		return newExploreSwitchTool([]string{"tester-a"}, func(context.Context, string) error {
			switched++
			return nil
		})
	}
	reporter := &recordingDiscoveryReporter{n: 1}
	discoveryTool := func() actool.CoreTool { return newExploreDiscoveryTool(reporter) }
	for name, tc := range map[string]struct {
		tool    func() actool.CoreTool
		input   string
		blocked string
	}{
		"switch without account":      {switchTool, `{}`, `missing required property "account"`},
		"discovery without list":      {discoveryTool, `{}`, `missing required property "discoveries"`},
		"discovery item without path": {discoveryTool, `{"discoveries":[{"method":"GET"}]}`, `missing required property "path"`},
		"discovery item without method": {discoveryTool, `{"discoveries":[{"method":"GET","path":"/a"},{"path":"/b"}]}`,
			`missing required property "method"`},
	} {
		t.Run(name, func(t *testing.T) {
			switched, reporter.calls = 0, nil
			calls, result, isError := localToolRoundTrip(t, tc.tool(), tc.input)
			if calls != 0 || switched != 0 || len(reporter.calls) != 0 {
				t.Fatalf("필수 칸이 빠진 호출이 도구까지 감: calls=%d switched=%d reports=%d result=%q", calls, switched, len(reporter.calls), result)
			}
			if !isError || !strings.Contains(result, "invalid tool input") || !strings.Contains(result, tc.blocked) {
				t.Fatalf("실행 전 거절 결과가 아님: error=%v result=%q", isError, result)
			}
		})
	}
	// 필수 칸이 다 있으면 하네스 검사를 지나 도구가 실행된다.
	t.Run("complete calls run", func(t *testing.T) {
		switched, reporter.calls = 0, nil
		if calls, result, isError := localToolRoundTrip(t, switchTool(), `{"account":"tester-a"}`); calls != 1 || switched != 1 || isError {
			t.Fatalf("계정 전환이 실행되지 않음: calls=%d switched=%d error=%v result=%q", calls, switched, isError, result)
		}
		if calls, result, isError := localToolRoundTrip(t, discoveryTool(), `{"discoveries":[{"method":"GET","path":"/a"}]}`); calls != 1 || len(reporter.calls) != 1 || isError {
			t.Fatalf("발견 보고가 실행되지 않음: calls=%d reports=%d error=%v result=%q", calls, len(reporter.calls), isError, result)
		}
	})
}

// 모델에 보내는 스키마 JSON은 required를 []string으로 적었을 때와 글자 그대로 같다.
func TestExploreToolSchemasKeepRequiredJSON(t *testing.T) {
	for _, tc := range []struct {
		tool actool.CoreTool
		want []string
	}{
		{newExploreSwitchTool([]string{"tester-a"}, func(context.Context, string) error { return nil }), []string{`"required":["account"]`}},
		{newExploreDiscoveryTool(&recordingDiscoveryReporter{}), []string{`"required":["method","path"]`, `"required":["discoveries"]`}},
	} {
		raw, err := json.Marshal(tc.tool.InputSchema())
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range tc.want {
			if strings.Count(string(raw), want) != 1 {
				t.Fatalf("%s 스키마 JSON에 %s 없음: %s", tc.tool.Name(), want, raw)
			}
		}
	}
}
