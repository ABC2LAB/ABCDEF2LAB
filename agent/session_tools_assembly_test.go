package agent

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/internal/diagnosticlog"
	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/harness"
	"github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
)

var settlementBashSchema = map[string]any{"type": "object", "required": []any{"command"}, "properties": map[string]any{"command": map[string]any{"type": "string"}}}

// 실제 원본 조립(AugmentTools: 별칭 등록 → 모든 도구 guardPanic) 위에 진단 감싸개(withDiagnosticTools)까지 씌운 도구로
// 마무리 턴을 돌린다(#1122 동찬 리뷰 P1). 감싼 별칭 bash·BASH도 숨긴 Bash로 알아봐 마무리 턴에는 실행하지 않고 오류 결과를
// 돌려준다. 일반 턴에는 Bash·별칭 모두 원래대로 실행된다. 고치기 전(바깥 타입만 aliasTool로 확인)에는 마무리 턴 bash가 실행됐다.
func TestSettlementHidesWrappedAliasInRealAssembly(t *testing.T) {
	logger, err := diagnosticlog.Create(t.TempDir(), "run", 1, "synthetic-run")
	if err != nil {
		t.Fatal(err)
	}
	defer logger.Close()
	ctx := diagnosticlog.With(t.Context(), logger)
	bash, report := &countingTool{}, &countingTool{}
	base := []actool.CoreTool{bash.build("Bash", settlementBashSchema), report.build("report", map[string]any{"type": "object"})}
	tools, def, cleanup := AugmentTools(ctx, "worker", base)
	defer cleanup()
	var wrappedAlias bool
	for _, tool := range tools {
		if tool.Name() == "bash" {
			_, direct := tool.(*aliasTool)
			_, ok := toolAliasTarget(tool)
			wrappedAlias = !direct && ok
		}
	}
	if !wrappedAlias {
		t.Fatal("실제 조립의 별칭이 감싸여 있지 않음(시험 전제)")
	}
	ctx, tools = withDiagnosticTools(ctx, tools, "worker")
	fake := &scriptedOpenRouter{responses: []string{
		toolCallsReply([3]string{"call-1", "Bash", `{"command":"true"}`}, [3]string{"call-2", "bash", `{"command":"true"}`}),
		toolCallsReply([3]string{"call-3", "Bash", `{"command":"true"}`}, [3]string{"call-4", "bash", `{"command":"true"}`},
			[3]string{"call-5", "BASH", `{"command":"true"}`}, [3]string{"call-6", "report", `{}`}),
	}}
	opts := agentcore.Options{Provider: fake.provider(t), PermissionMode: permission.ModeBypass, NonStreaming: true, MaxTurns: 1, DisableBackgroundTasks: true,
		Tools: tools, DeferredTools: def.Deferred, Settlement: &harness.Settlement{Prompt: "Wrap up.", MaxTurns: 2, DisabledTools: []string{"Bash"}}}
	if _, _, err := captureRun(ctx, opts, sessionStageWorker, "synthetic", nil); err != nil {
		t.Fatal(err)
	}
	if len(fake.requests) != 3 || fake.requests[1].offers("Bash") || fake.requests[1].offers("bash") {
		t.Fatalf("requests %d", len(fake.requests))
	}
	// 일반 턴의 Bash·별칭 bash는 실행됐고(2번), 마무리 턴의 Bash·bash·BASH는 실행되지 않았다.
	if bash.count() != 2 || report.count() != 1 {
		t.Fatalf("bash ran %d times, report %d", bash.count(), report.count())
	}
	for _, id := range []string{"call-1", "call-2"} {
		if got, _ := fake.requests[1].toolResult(id); got != "fixture ran" {
			t.Fatalf("일반 턴 %s 결과 = %q", id, got)
		}
	}
	for _, id := range []string{"call-3", "call-4", "call-5"} {
		if got, ok := fake.requests[2].toolResult(id); !ok || !strings.Contains(got, "is not available in this turn") {
			t.Fatalf("마무리 턴 %s 결과 = %q", id, got)
		}
	}
}

// 제품 경로(진단 Worker·Planner, 탐색)는 별칭 없이 도구 목록을 직접 만들고(selectTools·explorationTools, addToolAliases는
// AugmentTools에서만 부름) 그 위에 E②·진단·탐색 감싸개를 씌운다. 목표 분해는 마무리 숨김이 없다. 경로마다 숨기는 도구를
// 그 경로의 감싸개 모양 그대로 두고 같은 결과(일반 턴 실행, 마무리 턴 오류 결과·실행 안 함)인지 본다.
func TestSettlementHidesWrappedToolsInProductAssemblies(t *testing.T) {
	for name, tc := range map[string]struct {
		hidden string
		wrap   func(actool.CoreTool) actool.CoreTool
	}{
		// 진단 Worker의 Bash는 E② 결속 도구를 그대로 쓰고(selectTools bound) 진단 감싸개만 씌운다.
		"diagnosis worker Bash": {"Bash", func(t actool.CoreTool) actool.CoreTool { return &diagnosticTool{CoreTool: t} }},
		// 진단 Planner의 기본 도구는 프로필 설명(DecorateTool)을 입고 진단 감싸개를 쓴다.
		"diagnosis planner prove_goal": {e2HTTPPlannerProveGoalTool, func(t actool.CoreTool) actool.CoreTool {
			return &diagnosticTool{CoreTool: DecorateTool(t, "profile description", nil)}
		}},
		"exploration browser tool": {"browser_navigate", func(t actool.CoreTool) actool.CoreTool {
			return &explorationTool{CoreTool: t, check: func(context.Context) error { return nil }, redact: func(b []byte) []byte { return b }}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			hidden, report := &countingTool{}, &countingTool{}
			call := `{"command":"true"}`
			fake := &scriptedOpenRouter{responses: []string{
				toolCallsReply([3]string{"call-1", tc.hidden, call}),
				toolCallsReply([3]string{"call-2", tc.hidden, call}, [3]string{"call-3", "report", `{}`}),
			}}
			opts := agentcore.Options{Provider: fake.provider(t), PermissionMode: permission.ModeBypass, NonStreaming: true, MaxTurns: 1, DisableBackgroundTasks: true,
				Tools:      []actool.CoreTool{tc.wrap(hidden.build(tc.hidden, settlementBashSchema)), report.build("report", map[string]any{"type": "object"})},
				Settlement: &harness.Settlement{Prompt: "Wrap up.", MaxTurns: 2, DisabledTools: []string{tc.hidden}}}
			if _, _, err := captureRun(t.Context(), opts, sessionStageWorker, "synthetic", nil); err != nil {
				t.Fatal(err)
			}
			if hidden.count() != 1 || report.count() != 1 || len(fake.requests) != 3 {
				t.Fatalf("hidden ran %d, report %d, requests %d", hidden.count(), report.count(), len(fake.requests))
			}
			if got, ok := fake.requests[2].toolResult("call-2"); !ok || !strings.Contains(got, "is not available in this turn") {
				t.Fatalf("마무리 턴 결과 = %q", got)
			}
		})
	}
}

// 감싸개는 안쪽 도구의 입력 검사 방식(RawInput)을 그대로 알린다. 실제 조립의 guardPanic·진단 감싸개 밖에서 하네스·진단
// 기록·세션 경계가 모두 같은 답을 얻는다.
func TestWrappersForwardRawInput(t *testing.T) {
	raw := actool.Build(actool.Spec{Name: "submit", Schema: map[string]any{"type": "object"}, RawInput: true, Run: func(context.Context, json.RawMessage, *actool.ToolContext) (actool.Result, error) {
		return actool.Text("ok"), nil
	}})
	plain := (&countingTool{}).build("plain", map[string]any{"type": "object"})
	for name, wrap := range map[string]func(actool.CoreTool) actool.CoreTool{
		"guard":      guardPanic,
		"diagnostic": func(t actool.CoreTool) actool.CoreTool { return &diagnosticTool{CoreTool: guardPanic(t)} },
		"graph": func(t actool.CoreTool) actool.CoreTool {
			return &diagnosticTool{CoreTool: e2HTTPGraphWrap(nil, 1)(t)}
		},
		"alias":       func(t actool.CoreTool) actool.CoreTool { return guardPanic(&aliasTool{CoreTool: t, name: "alias"}) },
		"exploration": func(t actool.CoreTool) actool.CoreTool { return &explorationTool{CoreTool: t} },
		"overridden":  func(t actool.CoreTool) actool.CoreTool { return &overriddenTool{CoreTool: t} },
	} {
		outer, ok := wrap(raw).(rawInputTool)
		if !ok || !outer.AcceptsRawInput() || !toolAcceptsRawInput(wrap(raw)) {
			t.Fatalf("%s: 감싼 RawInput 도구를 하네스가 못 알아봄", name)
		}
		if toolAcceptsRawInput(wrap(plain)) {
			t.Fatalf("%s: 일반 도구를 RawInput으로 봄", name)
		}
	}
	opts := guardSessionTools(agentcore.Options{Provider: &explorationProvider{}, Tools: []actool.CoreTool{guardPanic(raw)}}, sessionStageWorker)
	if !sessionToolsFrom(withSessionTools(t.Context(), opts.Provider.(sessionToolsProvider).st)).isRaw("submit") {
		t.Fatal("세션 경계가 감싼 RawInput 도구를 못 알아봄")
	}
}

// foreignWrapper는 다른 패키지(server 등)의 감싸개처럼 풀 수 없는 감싸개다.
type foreignWrapper struct{ actool.CoreTool }

// 풀 수 없는 감싸개 안의 별칭도 이름 대응표로 숨긴 도구의 별칭으로 본다. 별칭이 아닌 진짜 등록 도구 bash(Bash가 숨어도
// 자기 이름이 요청 목록에 실림)는 마무리 턴에도 그대로 실행된다.
func TestSettlementHiddenAliasNameTable(t *testing.T) {
	for name, tc := range map[string]struct {
		lower   func(bash actool.CoreTool, own actool.CoreTool) actool.CoreTool
		ownRuns int
	}{
		"foreign-wrapped alias": {func(bash, _ actool.CoreTool) actool.CoreTool {
			return &foreignWrapper{CoreTool: &aliasTool{CoreTool: bash, name: "bash"}}
		}, 0},
		"real lowercase tool": {func(_, own actool.CoreTool) actool.CoreTool { return guardPanic(own) }, 1},
	} {
		t.Run(name, func(t *testing.T) {
			bash, own := &countingTool{}, &countingTool{}
			bashTool := bash.build("Bash", settlementBashSchema)
			fake := &scriptedOpenRouter{responses: []string{
				toolCallsReply([3]string{"call-1", "report", `{}`}),
				toolCallsReply([3]string{"call-2", "bash", `{"command":"true"}`}),
			}}
			opts := agentcore.Options{Provider: fake.provider(t), PermissionMode: permission.ModeBypass, NonStreaming: true, MaxTurns: 1, DisableBackgroundTasks: true,
				Tools:      []actool.CoreTool{guardPanic(bashTool), tc.lower(bashTool, own.build("bash", settlementBashSchema)), (&countingTool{}).build("report", map[string]any{"type": "object"})},
				Settlement: &harness.Settlement{Prompt: "Wrap up.", MaxTurns: 2, DisabledTools: []string{"Bash"}}}
			if tc.ownRuns == 0 {
				opts.DeferredTools = []string{"bash"}
			}
			if _, _, err := captureRun(t.Context(), opts, sessionStageWorker, "synthetic", nil); err != nil {
				t.Fatal(err)
			}
			if bash.count() != 0 || own.count() != tc.ownRuns {
				t.Fatalf("Bash ran %d, own bash ran %d", bash.count(), own.count())
			}
			got, _ := fake.requests[2].toolResult("call-2")
			if hidden := strings.Contains(got, "is not available in this turn"); hidden != (tc.ownRuns == 0) {
				t.Fatalf("마무리 턴 bash 결과 = %q", got)
			}
		})
	}
}

// 이름 대응표(toolAliasNames)에 없는 별칭도 감싸개를 벗겨 원래 도구로 알아본다. 대응표만으로는 못 잡는 이름이라 감싸개 벗기기
// 경로만 시험한다(대응표에 있는 bash는 벗기기를 빼도 대응표가 잡는다).
func TestSettlementHiddenAliasOutsideNameTable(t *testing.T) {
	const alias = "run_shell"
	if slices.Contains(toolAliasNames("Bash"), alias) {
		t.Fatal("시험 별칭이 이름 대응표에 있음(시험 전제)")
	}
	bash, report := &countingTool{}, &countingTool{}
	bashTool := bash.build("Bash", settlementBashSchema)
	ctx, tools := withDiagnosticTools(t.Context(), []actool.CoreTool{
		guardPanic(bashTool), guardPanic(&aliasTool{CoreTool: bashTool, name: alias}), guardPanic(report.build("report", map[string]any{"type": "object"})),
	}, "worker")
	fake := &scriptedOpenRouter{responses: []string{
		toolCallsReply([3]string{"call-1", alias, `{"command":"true"}`}),
		toolCallsReply([3]string{"call-2", alias, `{"command":"true"}`}, [3]string{"call-3", "report", `{}`}),
	}}
	opts := agentcore.Options{Provider: fake.provider(t), PermissionMode: permission.ModeBypass, NonStreaming: true, MaxTurns: 1, DisableBackgroundTasks: true,
		Tools: tools, DeferredTools: []string{alias}, Settlement: &harness.Settlement{Prompt: "Wrap up.", MaxTurns: 2, DisabledTools: []string{"Bash"}}}
	if _, _, err := captureRun(ctx, opts, sessionStageWorker, "synthetic", nil); err != nil {
		t.Fatal(err)
	}
	// 일반 턴의 별칭은 실행됐고(1번), 마무리 턴의 별칭은 실행되지 않았다.
	if bash.count() != 1 || report.count() != 1 || len(fake.requests) != 3 {
		t.Fatalf("bash ran %d, report %d, requests %d", bash.count(), report.count(), len(fake.requests))
	}
	if got, ok := fake.requests[2].toolResult("call-2"); !ok || !strings.Contains(got, "is not available in this turn") {
		t.Fatalf("마무리 턴 %s 결과 = %q", alias, got)
	}
}
