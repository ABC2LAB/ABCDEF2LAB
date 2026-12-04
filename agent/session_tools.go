package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"slices"
	"sync"

	"github.com/Autumn-27/artex/internal/diagnosticlog"
	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/llm"
	actool "github.com/Autumn-27/norma/tool"
)

// 세션 도구 경계(12/4). 원본 norma 하네스는 모델이 등록부에 없는 이름을 부르면 `Error: unknown tool` 오류 결과를 돌려주고
// 루프를 계속 돈다(harness/tools.go:31). 마무리 턴에 숨긴 도구(Settlement.DisabledTools)는 모델에 보내는 목록에서만 빠지고
// 실행은 전체 등록부에서 찾으므로, 부르면 그대로 실행된다(harness/query.go filterToolSchemas, tools.go:29).
//
// 우리는 모르는 이름을 원본처럼 하네스의 오류 결과에 맡기고(예전에는 OpenRouter 층이 응답을 통째로 버렸다), 숨긴 도구는
// 원본과 달리 실행하지 않고 "이번 턴에는 쓸 수 없는 도구" 오류 결과로 돌려준다. 그러려면 도구가 "이번 요청 목록에 내 이름이
// 실렸는지"를 알아야 해서, 세션마다 모델 제공자를 감싸 요청 목록을 기록하고 숨길 수 있는 도구를 감싼다.

// 세션 단계 이름이다(진단 로그 stage 어휘). 빈 값이면 단계를 남기지 않는다.
const (
	sessionStageExploration = "exploration"
	sessionStageWorker      = "worker"
	sessionStagePlanning    = "planning"
	sessionStageGoals       = "goal_creation"
)

// 오류 결과로 돌려준 도구 호출의 진단 로그 사유다.
const (
	toolErrorUnknown = "tool_unknown"
	toolErrorHidden  = "tool_hidden"
	toolErrorSchema  = "tool_schema_invalid"
)

// sessionTools는 한 세션의 도구 경계 정보다. 세션 하나에서 모델 호출은 차례로 일어나고 도구 실행은 그 호출의 응답 뒤라,
// 기록한 요청 목록은 실행 중인 도구가 속한 턴의 목록이다.
type sessionTools struct {
	stage string
	// hidden은 마무리 턴에 숨길 수 있는 도구 이름(별칭 포함)이다.
	hidden map[string]bool
	// raw는 하네스 스키마 검사를 건너뛰고 스스로 입력을 검사하는 도구 이름이다(norma tool.Spec.RawInput).
	raw map[string]bool
	// deferred는 스키마를 요청에 싣지 않지만 등록부에 있어 실행되는 도구 이름이다(원본 경로의 별칭·지연 도구).
	deferred map[string]bool

	mu      sync.RWMutex
	offered map[string]bool
}

type sessionToolsKey struct{}

func withSessionTools(ctx context.Context, st *sessionTools) context.Context {
	if ctx == nil || st == nil {
		return ctx
	}
	return context.WithValue(ctx, sessionToolsKey{}, st)
}

func sessionToolsFrom(ctx context.Context) *sessionTools {
	if ctx == nil {
		return nil
	}
	st, _ := ctx.Value(sessionToolsKey{}).(*sessionTools)
	return st
}

func (st *sessionTools) record(tools []llm.ToolSchema) {
	// 도구 없는 요청(대화 압축 요약 등)은 턴의 도구 목록이 아니다.
	if st == nil || len(tools) == 0 {
		return
	}
	offered := make(map[string]bool, len(tools))
	for _, t := range tools {
		offered[t.Name] = true
	}
	st.mu.Lock()
	st.offered = offered
	st.mu.Unlock()
}

func (st *sessionTools) isOffered(name string) bool {
	st.mu.RLock()
	defer st.mu.RUnlock()
	// 요청 전에는 도구가 불릴 수 없다. 기록이 없으면 막지 않는다.
	return st.offered == nil || st.offered[name]
}

func (st *sessionTools) isHidden(name string) bool { return st != nil && st.hidden[name] }
func (st *sessionTools) isRaw(name string) bool    { return st != nil && st.raw[name] }
func (st *sessionTools) isDeferred(name string) bool {
	return st != nil && st.deferred[name]
}

func (st *sessionTools) stageName() string {
	if st == nil {
		return ""
	}
	return st.stage
}

// newAgentSession은 세션 도구 경계를 건 agentcore 세션이다. 이 패키지의 세션은 모두 이걸로 만든다.
func newAgentSession(opts agentcore.Options, stage string) *agentcore.Session {
	return agentcore.NewSession(guardSessionTools(opts, stage))
}

func guardSessionTools(opts agentcore.Options, stage string) agentcore.Options {
	if opts.Provider == nil {
		return opts
	}
	st := &sessionTools{stage: stage, hidden: map[string]bool{}, raw: map[string]bool{}, deferred: map[string]bool{}}
	for _, name := range opts.DeferredTools {
		st.deferred[name] = true
	}
	if opts.Settlement != nil {
		for _, name := range opts.Settlement.DisabledTools {
			st.hidden[name] = true
		}
	}
	if opts.Tools != nil {
		tools := make([]actool.CoreTool, 0, len(opts.Tools))
		for _, t := range opts.Tools {
			if t == nil || isNilCoreTool(t) {
				tools = append(tools, t)
				continue
			}
			name, canonical := t.Name(), hiddenAliasTarget(t, st.hidden)
			if toolAcceptsRawInput(t) {
				st.raw[name] = true
			}
			if st.hidden[canonical] {
				st.hidden[name] = true
				t = &settlementHiddenTool{CoreTool: t, canonical: canonical, st: st}
			}
			tools = append(tools, t)
		}
		opts.Tools = tools
	}
	opts.Provider = sessionToolsProvider{inner: opts.Provider, st: st}
	return opts
}

// hiddenAliasTarget은 도구 t가 숨길 수 있는 도구의 별칭(bash 등)이면 그 원래 이름을, 아니면 t의 이름을 돌려준다. 별칭은 원래
// 도구가 숨으면 같이 막는다. 별칭은 요청 목록에 실리지 않으므로 원래 이름으로 본다.
//
// 실제 조립에서 별칭은 guardPanic·diagnosticTool 등으로 감싸여 바깥 타입이 aliasTool이 아니다(#1122 동찬 리뷰 P1: 숨긴
// Bash의 별칭 bash가 마무리 턴에 실행됨). 그래서 감싸개를 풀어 보고(toolAliasTarget), 다른 패키지 감싸개처럼 풀 수 없는
// 경우를 위해 이름 대응표(toolAliasNames: 소문자·snake_case·대문자)로도 본다. 이름 대응표로 잡은 도구가 실제로 그 이름의
// 등록 도구라면 요청 목록에 자기 이름이 실려 그대로 실행된다(settlementHiddenTool.Call).
func hiddenAliasTarget(t actool.CoreTool, hidden map[string]bool) string {
	name := t.Name()
	if hidden[name] {
		return name
	}
	if target, ok := toolAliasTarget(t); ok && hidden[target] {
		return target
	}
	for target := range hidden {
		if slices.Contains(toolAliasNames(target), name) {
			return target
		}
	}
	return name
}

// sessionToolsProvider는 요청마다 도구 목록을 기록하고, 안쪽 제공자가 이 세션의 도구 경계를 보게 문맥에 싣는다.
type sessionToolsProvider struct {
	inner llm.Provider
	st    *sessionTools
}

func (p sessionToolsProvider) Stream(ctx context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	p.st.record(req.Tools)
	return p.inner.Stream(withSessionTools(ctx, p.st), req)
}

func (p sessionToolsProvider) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	p.st.record(req.Tools)
	return p.inner.Complete(withSessionTools(ctx, p.st), req)
}

// settlementHiddenTool은 마무리 턴에 숨길 수 있는 도구다. 이번 요청 목록에 (원래) 이름이 없으면 실행하지 않고 오류 결과를
// 돌려준다. 그 밖에는 원래 도구 그대로다.
type settlementHiddenTool struct {
	actool.CoreTool
	canonical string
	st        *sessionTools
}

func (t *settlementHiddenTool) Call(ctx context.Context, in json.RawMessage, tc *actool.ToolContext) (actool.Result, error) {
	if !t.st.isOffered(t.canonical) && !t.st.isOffered(t.CoreTool.Name()) {
		emitToolErrorReturned(ctx, t.st, toolErrorHidden)
		// 모델이 읽는 글이다. 이름은 등록된 도구 이름이다.
		return actool.Errorf(fmt.Sprintf("Error: tool %q is not available in this turn. Use only the tools listed in this request.", t.CoreTool.Name())), nil
	}
	return t.CoreTool.Call(ctx, in, tc)
}

// emitToolErrorReturned는 모델의 도구 호출을 실행하지 않고 오류 결과로 돌려줬다는 진단 사건이다. 모델이 고른 이름·인수는
// 남기지 않는다(다음 요청 기록에 남는다).
func emitToolErrorReturned(ctx context.Context, st *sessionTools, reason string) {
	diagnosticAgentEvent(ctx, diagnosticlog.Event{Event: "model_tool_error_returned", Stage: st.stageName(), Status: "failed", ReasonCode: reason, Role: diagnosticlog.RoleFrom(ctx)})
}
