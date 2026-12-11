package server

import (
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Autumn-27/norma/llm"
)

// 탐색 훅은 Worker와 같은 빈 턴 판단·상한으로 재개 지시를 준다. 상한은 이 탐색 실행 전체의 총량이고, 값 복사본끼리 센다.
func TestExplorationHooksNudgeEmptyTurnWithinLimit(t *testing.T) {
	empty := []llm.Message{llm.UserText("go"), {Role: llm.RoleAssistant}}
	thinking := []llm.Message{llm.UserText("go"), {Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.BlockThinking, Thinking: "plan"}}}}
	text := []llm.Message{llm.UserText("go"), {Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock("done")}}}
	h := explorationHooks{nudges: &atomic.Int64{}, limit: 2, label: "exploration task 1"}
	copyOf := h
	for i, msgs := range [][]llm.Message{empty, thinking} {
		prevent, blocking, msg := copyOf.Stop(t.Context(), msgs)
		if prevent || msg != "" || len(blocking) != 1 || blocking[0] != emptyTurnNudge {
			t.Fatalf("turn %d: %v %v %q", i, prevent, blocking, msg)
		}
	}
	if _, blocking, _ := h.Stop(t.Context(), empty); blocking != nil {
		t.Fatal("nudged past the limit", blocking)
	}
	if _, blocking, _ := (explorationHooks{nudges: &atomic.Int64{}, limit: 2}).Stop(t.Context(), text); blocking != nil {
		t.Fatal("nudged a turn with text", blocking)
	}
	for _, off := range []explorationHooks{{nudges: &atomic.Int64{}, limit: 0}, {nudges: &atomic.Int64{}, limit: -1}, {limit: 2}} {
		if _, blocking, _ := off.Stop(t.Context(), empty); blocking != nil || off.nudges != nil && off.nudges.Load() != 0 {
			t.Fatal("nudged or counted while disabled", off.limit, blocking)
		}
	}
	if block, message, updated := h.PreToolUse(t.Context(), "Bash", []byte("{}")); block || message != "" || updated != nil {
		t.Fatal("exploration hooks changed a tool call")
	}
	// 재개 지시는 사고만 있는 턴과 완전히 빈 턴(12/11 gpt-oss 회차) 모두에 맞는 문구다.
	if !strings.Contains(emptyTurnNudge, "no text reply and no tool call (at most some thinking)") {
		t.Fatal(emptyTurnNudge)
	}
}

// 제품 탐색 파이프라인은 탐색 세션에 빈 턴 재개 훅을 건다. 모델이 빈 응답(내용 블록 0개, end_turn)을 내도 탐색이 끝나지 않고
// 재개 지시를 받은 다음 호출로 이어진다(12/11 gpt-oss 회차: 원본 루프가 빈 응답을 탐색 완료로 받았다).
func TestExplorationPipelineResumesAfterEmptyTurn(t *testing.T) {
	server, task, o, _, _, _, p := pipelineFixture(t)
	p.empty = 3
	result, err := server.RunExplorationPipeline(t.Context(), task, o)
	if err != nil || result.Status != "COMPLETED" || p.calls.Load() != 4 {
		t.Fatal("exploration ended on the empty turn", err, result.Status, p.calls.Load())
	}
	p.mu.Lock()
	last := p.seen[len(p.seen)-1]
	p.mu.Unlock()
	if len(last) == 0 || last[len(last)-1].Role != llm.RoleUser || last[len(last)-1].Text() != emptyTurnNudge {
		t.Fatal("resumed call did not carry the empty-turn nudge")
	}
}
