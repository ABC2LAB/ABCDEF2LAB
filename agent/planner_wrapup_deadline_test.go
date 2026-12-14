//go:build linux

package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"iter"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/diagnosticlog"
	"github.com/Autumn-27/norma/llm"
)

// wrapupDeadlineProbe는 첫 호출에 도구 하나를 부르고(그 뒤 턴 상한으로 마무리), 마무리 호출은 문맥이 끝날 때까지
// 응답하지 않는다(12/3 VAmPI 회차의 느린 마무리 호출 모양).
type wrapupDeadlineProbe struct {
	mu             sync.Mutex
	tools          [][]string
	cause          error
	hold           bool
	cancelOnWrapup func()
}

func (p *wrapupDeadlineProbe) Stream(ctx context.Context, r llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	p.mu.Lock()
	names := make([]string, 0, len(r.Tools))
	for _, t := range r.Tools {
		names = append(names, t.Name)
	}
	p.tools = append(p.tools, names)
	call := len(p.tools)
	p.mu.Unlock()
	return func(yield func(llm.StreamEvent, error) bool) {
		if call == 1 {
			yield(llm.StreamEvent{Type: llm.SEToolUseStart, ToolID: "call-1", ToolName: "list_goals"}, nil)
			yield(llm.StreamEvent{Type: llm.SEToolInputJSON, Text: `{}`}, nil)
			yield(llm.StreamEvent{Type: llm.SEMessageDelta, StopReason: "tool_use", Usage: llm.Usage{InputTokens: 10, OutputTokens: 5}}, nil)
			return
		}
		if !p.hold {
			yield(llm.StreamEvent{Type: llm.SETextDelta, Text: "Round wrapped up."}, nil)
			yield(llm.StreamEvent{Type: llm.SEMessageDelta, StopReason: "end_turn", Usage: llm.Usage{InputTokens: 10, OutputTokens: 5}}, nil)
			return
		}
		if p.cancelOnWrapup != nil {
			p.cancelOnWrapup()
		}
		<-ctx.Done()
		p.mu.Lock()
		p.cause = context.Cause(ctx)
		p.mu.Unlock()
		yield(llm.StreamEvent{}, ctx.Err())
	}
}
func (p *wrapupDeadlineProbe) Complete(context.Context, llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	panic("streaming probe only")
}

// 진단 Planner 라운드(사용자 2026-12-03, 12/3 VAmPI 회차 Plan 상한 170초 라운드가 1116초):
// Plan 상한 마무리 요청의 도구 목록에 prove_goal이 없고(일반 턴에는 있음), 마무리 호출이 늦으면 상한 + 마무리 시간에
// 진행 중인 호출까지 끊고 계획 실패가 아니라 시간 상한으로 끝낸다. 원래 문맥이 끊기면 그대로 오류다.
func TestE2HTTPPlannerWrapUpHidesProveGoalAndEndsAtDeadline(t *testing.T) {
	dsn := os.Getenv("ARTEX_PG_DSN")
	if dsn == "" {
		t.Skip("owned synthetic PostgreSQL required")
	}
	pool, err := db.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	old := e2HTTPPlannerWrapUpWindow
	e2HTTPPlannerWrapUpWindow = 300 * time.Millisecond
	t.Cleanup(func() { e2HTTPPlannerWrapUpWindow = old })
	limits := E2HTTPPlannerLimits{MaxTurns: 1, MaxDuration: 400 * time.Millisecond}

	for _, tc := range []struct {
		name         string
		hold, cancel bool
	}{{"wrapup-answers", false, false}, {"wrapup-deadline", true, false}, {"parent-cancelled", true, true}} {
		t.Run(tc.name, func(t *testing.T) {
			task, err := pool.CreateTask("planner wrap-up deadline", "Observe only approved owned scope.", nil, 0, 0)
			if err != nil {
				t.Fatal(err)
			}
			log, err := diagnosticlog.Create(t.TempDir(), "run", task.ID, "synthetic-run")
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(diagnosticlog.WithRole(diagnosticlog.With(t.Context(), log), "planner"))
			defer cancel()
			probe := &wrapupDeadlineProbe{hold: tc.hold}
			runLimits := limits
			if tc.cancel {
				// 시작 지연에 흔들리지 않도록 마무리 호출이 시작된 뒤 부모를 취소한다.
				runLimits.MaxDuration = 3 * time.Second
				probe.cancelOnWrapup = cancel
			}
			planner := NewPlanner(probe, "owned-probe", t.TempDir(), nil, 8192, 1)
			started := time.Now()
			_, _, err = planner.Plan(WithE2HTTPPlannerLimits(WithE2HTTPPlanning(ctx), runLimits), task.ID, nil, pool.Exploration(task.ExplorationID), "Observe only approved owned scope.", nil, nil)
			elapsed := time.Since(started)
			if tc.cancel != (err != nil) {
				t.Fatalf("plan error %v", err)
			}
			if elapsed > 5*time.Second {
				t.Fatalf("round not bounded: %v", elapsed)
			}
			if len(probe.tools) != 2 || !slices.Contains(probe.tools[0], "prove_goal") || slices.Contains(probe.tools[1], "prove_goal") || !slices.Contains(probe.tools[1], "add_intent") {
				t.Fatalf("tool lists by request: %v", probe.tools)
			}
			if tc.hold && !tc.cancel && probe.cause != errE2HTTPPlannerRoundClosed {
				t.Fatalf("wrap-up call not cut by the round deadline: %v", probe.cause)
			}
			if err := log.Close(); err != nil {
				t.Fatal(err)
			}
			f, err := os.Open(log.Path())
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			var session *diagnosticlog.Event
			for sc := bufio.NewScanner(f); sc.Scan(); {
				var e diagnosticlog.Event
				if json.Unmarshal(sc.Bytes(), &e) == nil && e.Event == "planner_session_finished" {
					session = &e
				}
			}
			want := map[string][2]string{"wrapup-answers": {"failed", "max_turns"}, "wrapup-deadline": {"timeout", "planner_round_wrapup_deadline"}, "parent-cancelled": {"cancelled", "aborted_streaming"}}[tc.name]
			if session == nil || session.Status != want[0] || session.ReasonCode != want[1] {
				t.Fatalf("planner session event %+v", session)
			}
		})
	}
}
