package agent

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"strings"
	"testing"

	"github.com/Autumn-27/norma/harness"
	"github.com/Autumn-27/norma/llm"
)

// scriptedExplorationProvider는 정해 둔 응답을 차례로 돌려주고 받은 요청의 메시지를 남긴다. 응답이 떨어지면 끝 글을 준다.
type scriptedExplorationProvider struct {
	replies []llm.Message
	seen    [][]llm.Message
}

func (p *scriptedExplorationProvider) Complete(_ context.Context, r llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	p.seen = append(p.seen, r.Messages)
	if len(p.seen) > len(p.replies) {
		return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock("done")}}, "end_turn", llm.Usage{}, nil
	}
	m := p.replies[len(p.seen)-1]
	if len(m.ToolUses()) > 0 {
		return m, "tool_use", llm.Usage{}, nil
	}
	return m, "end_turn", llm.Usage{}, nil
}

func (p *scriptedExplorationProvider) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) { yield(llm.StreamEvent{}, errors.New("stream not used")) }
}

func explorationText(text string) llm.Message {
	return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock(text)}}
}

func explorationNavigate() llm.Message {
	return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.BlockToolUse, ID: "nav", Name: "mcp__explore_browser__browser_navigate", Input: json.RawMessage(`{"url":"https://owned.test/"}`)}}}
}

// trailingUserTexts는 마지막 요청 끝의 사용자 글들이다(Stop 훅이 넣은 지시는 사용자 메시지로 붙는다).
func trailingUserTexts(msgs []llm.Message) []string {
	var out []string
	for i := len(msgs) - 1; i >= 0 && msgs[i].Role == llm.RoleUser; i-- {
		out = append([]string{msgs[i].Text()}, out...)
	}
	return out
}

func runScriptedExploration(t *testing.T, maxTurns int, hooks harness.HookRunner, replies ...llm.Message) (*scriptedExplorationProvider, ExplorationRunResult) {
	t.Helper()
	provider := &scriptedExplorationProvider{replies: replies}
	w := NewWorker(provider, "owned", t.TempDir(), nil, 0, 10)
	w.SetNonStreaming(func() bool { return true })
	o := explorationOptions(&recordingDiscoveryReporter{n: 1})
	o.MaxTurns, o.Hooks = maxTurns, hooks
	result, err := w.ExecuteExploration(t.Context(), o, nil)
	if err != nil || result.Reason != harness.ReasonCompleted {
		t.Fatal(err, result.Reason)
	}
	return provider, result
}

// 턴 상한의 절반도 쓰지 않고 끝내려 하면 한 번 점검 지시를 받는다. 지시 뒤 다시 끝내면 그대로 끝난다(한 실행에 한 번).
func TestExplorationEarlyStopGetsOneCheck(t *testing.T) {
	p, _ := runScriptedExploration(t, 10, nil, explorationText("done"), explorationText("checked, done"))
	if len(p.seen) != 2 {
		t.Fatalf("calls = %d", len(p.seen))
	}
	if got := trailingUserTexts(p.seen[1]); len(got) != 1 || got[0] != explorationEarlyStopNudge {
		t.Fatalf("second call did not carry the check: %q", got)
	}
	// 지시 뒤 도구를 쓰고 다시 일찍 끝내도 두 번째 지시는 없다.
	p, _ = runScriptedExploration(t, 10, nil, explorationText("done"), explorationNavigate(), explorationText("done again"))
	if len(p.seen) != 3 {
		t.Fatalf("calls = %d, want 3 (one check per run)", len(p.seen))
	}
}

// 턴 상한의 절반 이상을 쓴 뒤의 종료와 상한이 없는 설정은 그대로 끝난다.
func TestExplorationLateStopIsNotChecked(t *testing.T) {
	if p, _ := runScriptedExploration(t, 2, nil, explorationText("done")); len(p.seen) != 1 {
		t.Fatalf("calls = %d", len(p.seen))
	}
	if p, _ := runScriptedExploration(t, 6, nil, explorationNavigate(), explorationNavigate(), explorationText("done")); len(p.seen) != 3 {
		t.Fatalf("calls = %d", len(p.seen))
	}
	h := newExplorationStopHooks(nil, 0)
	if prevent, blocking, _ := h.Stop(t.Context(), []llm.Message{explorationText("done")}); prevent || blocking != nil {
		t.Fatal("checked without a turn limit")
	}
}

type stubStopHooks struct {
	prevent  bool
	blocking []string
	pre      int
	post     int
	stops    int
}

func (h *stubStopHooks) PreToolUse(context.Context, string, []byte) (bool, string, []byte) {
	h.pre++
	return false, "", nil
}
func (h *stubStopHooks) PostToolUse(context.Context, string, []byte, []byte, bool) { h.post++ }
func (h *stubStopHooks) Stop(context.Context, []llm.Message) (bool, []string, string) {
	h.stops++
	return h.prevent, h.blocking, "stub"
}

// 도구 턴 상한 뒤에는 마무리 한 턴만 실행한다. SDK는 마무리 중 Stop 훅을 호출하지 않으므로 호스트 재개와
// 일찍 끝냄 점검이 마무리 지시를 덮지 않아야 한다.
func TestExplorationSettlementSkipsStopHooks(t *testing.T) {
	provider := &scriptedExplorationProvider{replies: []llm.Message{explorationNavigate(), explorationText("settled")}}
	w := NewWorker(provider, "owned", t.TempDir(), nil, 0, 10)
	w.SetNonStreaming(func() bool { return true })
	host := &stubStopHooks{blocking: []string{"resume"}}
	o := explorationOptions(&recordingDiscoveryReporter{n: 1})
	o.MaxTurns, o.Hooks = 1, host
	result, err := w.ExecuteExploration(t.Context(), o, nil)
	if err != nil || result.Reason != harness.ReasonMaxTurns || len(provider.seen) != 2 || host.stops != 0 {
		t.Fatalf("settlement: err=%v reason=%s calls=%d host stops=%d", err, result.Reason, len(provider.seen), host.stops)
	}
	last := strings.Join(trailingUserTexts(provider.seen[1]), "\n")
	if !strings.Contains(last, "Report only discovered endpoint metadata through report_discovery") || strings.Contains(last, explorationEarlyStopNudge) {
		t.Fatalf("settlement prompt was replaced by stop hook: %q", last)
	}
}

// 호스트 훅(빈 턴 재개)을 먼저 따른다: 호스트가 멈추면 멈추고, 호스트 지시가 있으면 점검 지시를 그 뒤에 붙인다.
// 도구 훅은 호스트에 그대로 넘긴다. 타입 있는 nil 호스트 훅은 없는 것으로 본다.
func TestExplorationStopHooksFollowHostHooks(t *testing.T) {
	turn := []llm.Message{{Role: llm.RoleAssistant}}
	prevent, blocking, msg := newExplorationStopHooks(&stubStopHooks{prevent: true}, 10).Stop(t.Context(), turn)
	if !prevent || blocking != nil || msg != "stub" {
		t.Fatal("host stop was not respected")
	}
	host := &stubStopHooks{blocking: []string{"resume"}}
	h := newExplorationStopHooks(host, 10)
	if _, blocking, _ := h.Stop(t.Context(), turn); len(blocking) != 2 || blocking[0] != "resume" || blocking[1] != explorationEarlyStopNudge {
		t.Fatal("host nudge and check were not combined", blocking)
	}
	if _, blocking, _ := h.Stop(t.Context(), turn); len(blocking) != 1 || blocking[0] != "resume" {
		t.Fatal("check repeated or host nudge dropped", blocking)
	}
	h.PreToolUse(t.Context(), "Bash", nil)
	h.PostToolUse(t.Context(), "Bash", nil, nil, false)
	if host.pre != 1 || host.post != 1 {
		t.Fatal("tool hooks were not forwarded")
	}
	var typedNil *stubStopHooks
	if h := newExplorationStopHooks(typedNil, 10); h.inner != nil {
		t.Fatal("typed nil host hooks kept")
	}
	// 실제 탐색 실행에서 호스트 훅이 빈 턴 재개를 주면 점검 지시와 함께 다음 호출로 이어진다.
	p, _ := runScriptedExploration(t, 10, &stubStopHooks{blocking: []string{"resume"}}, llm.Message{Role: llm.RoleAssistant}, explorationText("done"))
	// 내용 블록이 없는 응답은 대화 기록에 남지 않으므로 끝의 사용자 글 두 개만 본다.
	if got := trailingUserTexts(p.seen[1]); len(p.seen) != 2 || len(got) < 2 || got[len(got)-2] != "resume" || got[len(got)-1] != explorationEarlyStopNudge {
		t.Fatalf("host hooks not wired into exploration: %d %q", len(p.seen), got)
	}
}

// 점검 지시는 시작점·링크·폼·스크립트·페이지가 가리키는 API 문서를 다시 보고 report_discovery로 보고하게 하고, 이미 했으면 한 문장으로
// 끝내게 한다. 특정 대상의 경로·이름은 넣지 않는다.
func TestExplorationEarlyStopNudgeText(t *testing.T) {
	for _, want := range []string{"most of your turn budget is unused", "every start point", "links, forms and scripts", "API documents that the pages or scripts reference", "report_discovery", "say so in one sentence and stop"} {
		if !strings.Contains(explorationEarlyStopNudge, want) {
			t.Errorf("check lacks %q", want)
		}
	}
	if strings.Contains(explorationEarlyStopNudge, "/") {
		t.Error("check names a concrete path")
	}
}
