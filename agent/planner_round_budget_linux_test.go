//go:build linux

package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"iter"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/diagnosticlog"
	"github.com/Autumn-27/norma/llm"
)

// slowFirstCallProbe는 첫 호출을 first만큼 끌다 도구 하나를 부르고(그 뒤 턴 상한으로 마무리 턴), 마무리 호출은 바로 끝낸다.
type slowFirstCallProbe struct {
	mu    sync.Mutex
	first time.Duration
	calls int
}

func (p *slowFirstCallProbe) Stream(ctx context.Context, _ llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	p.mu.Lock()
	p.calls++
	call := p.calls
	p.mu.Unlock()
	return func(yield func(llm.StreamEvent, error) bool) {
		if call == 1 {
			select {
			case <-time.After(p.first):
			case <-ctx.Done():
				yield(llm.StreamEvent{}, ctx.Err())
				return
			}
			yield(llm.StreamEvent{Type: llm.SEToolUseStart, ToolID: "call-1", ToolName: "list_goals"}, nil)
			yield(llm.StreamEvent{Type: llm.SEToolInputJSON, Text: `{}`}, nil)
			yield(llm.StreamEvent{Type: llm.SEMessageDelta, StopReason: "tool_use", Usage: llm.Usage{InputTokens: 10, OutputTokens: 5}}, nil)
			return
		}
		yield(llm.StreamEvent{Type: llm.SETextDelta, Text: "Round wrapped up."}, nil)
		yield(llm.StreamEvent{Type: llm.SEMessageDelta, StopReason: "end_turn", Usage: llm.Usage{InputTokens: 10, OutputTokens: 5}}, nil)
	}
}

func (p *slowFirstCallProbe) Complete(context.Context, llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	panic("streaming probe only")
}

// 진단 Planner 라운드 남은 시간 검사(2026-12-15 4차 Juice Shop): 첫 호출이 길어 끊길 시각까지 남은 시간이 그보다 짧으면 마무리
// 호출을 보내지 않고 라운드를 시간 상한으로 닫는다(계획 실패 아님). 남은 시간이 넉넉하면 마무리 호출을 그대로 보낸다.
func TestE2HTTPPlannerSkipsWrapUpCallThatCannotFinish(t *testing.T) {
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
	// 첫 도구가 끝나면 턴 상한으로 마무리에 들어간다. 모델 응답은 시간 상한 전에 끝내
	// 진행 중인 스트리밍 도구와 harness 마무리가 경합하는 별도 경로를 밟지 않는다.
	// 라운드는 상한 4초 + 마무리 300ms = 4.3초에 끊긴다.
	limits := E2HTTPPlannerLimits{MaxTurns: 1, MaxDuration: 4 * time.Second}

	for _, tc := range []struct {
		name      string
		first     time.Duration
		wantCalls int
		want      [2]string
	}{
		// 첫 호출 2.5초 뒤 남은 1.8초 < 2.5초: 마무리 호출을 거른다.
		{"skip-wrapup", 2500 * time.Millisecond, 1, [2]string{"timeout", "planner_round_no_time"}},
		// 첫 호출 0.35초 뒤 남은 3.95초 > 0.35초: 마무리 호출을 보낸다.
		{"wrapup-fits", 350 * time.Millisecond, 2, [2]string{"failed", "max_turns"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task, err := pool.CreateTask("planner round budget", "Observe only approved owned scope.", nil, 0, 0)
			if err != nil {
				t.Fatal(err)
			}
			log, err := diagnosticlog.Create(t.TempDir(), "run", task.ID, "synthetic-run")
			if err != nil {
				t.Fatal(err)
			}
			ctx := diagnosticlog.WithRole(diagnosticlog.With(t.Context(), log), "planner")
			probe := &slowFirstCallProbe{first: tc.first}
			planner := NewPlanner(probe, "owned-probe", t.TempDir(), nil, 8192, 1)
			if _, _, err = planner.Plan(WithE2HTTPPlannerLimits(WithE2HTTPPlanning(ctx), limits), task.ID, nil, pool.Exploration(task.ExplorationID), "Observe only approved owned scope.", nil, nil); err != nil {
				t.Fatalf("plan error %v", err)
			}
			if probe.calls != tc.wantCalls {
				t.Fatalf("model calls %d, want %d", probe.calls, tc.wantCalls)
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
			started := 0
			for sc := bufio.NewScanner(f); sc.Scan(); {
				var e diagnosticlog.Event
				if json.Unmarshal(sc.Bytes(), &e) != nil {
					continue
				}
				switch e.Event {
				case "planner_session_finished":
					session = &e
				case "model_call_started":
					started++
				}
			}
			if session == nil || session.Status != tc.want[0] || session.ReasonCode != tc.want[1] {
				t.Fatalf("planner session event %+v", session)
			}
			if started > tc.wantCalls {
				t.Fatalf("skipped call recorded as started: %d", started)
			}
		})
	}
}
