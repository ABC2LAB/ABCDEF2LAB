package agent

import (
	"context"
	"errors"
	"iter"
	"testing"
	"time"

	"github.com/Autumn-27/norma/llm"
)

// budgetClockProbe는 호출마다 가짜 시계를 정해진 만큼 앞당기는 모델이다.
type budgetClockProbe struct {
	now   *time.Time
	took  []time.Duration
	fail  []bool
	calls int
}

func (p *budgetClockProbe) step() error {
	i := p.calls
	p.calls++
	*p.now = p.now.Add(p.took[i])
	if i < len(p.fail) && p.fail[i] {
		return errors.New("synthetic model failure")
	}
	return nil
}

func (p *budgetClockProbe) Complete(context.Context, llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	if err := p.step(); err != nil {
		return llm.Message{}, "", llm.Usage{}, err
	}
	return llm.Message{Role: llm.RoleAssistant}, "end_turn", llm.Usage{}, nil
}

func (p *budgetClockProbe) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		if err := p.step(); err != nil {
			yield(llm.StreamEvent{}, err)
			return
		}
		yield(llm.StreamEvent{Type: llm.SEMessageDelta, StopReason: "end_turn"}, nil)
	}
}

// 라운드 남은 시간 검사(2026-12-15 4차 Juice Shop): 이번 라운드 가장 긴 호출보다 남은 시간이 짧으면 새 호출을 보내지 않고
// 라운드 문맥을 닫는다. 첫 호출과 실패한 호출 시간은 재지 않고, 끊기는 시각이 없는 문맥은 거르지 않는다.
func TestPlannerRoundBudgetSkipsCallThatCannotFinish(t *testing.T) {
	for _, stream := range []bool{false, true} {
		call := func(prov llm.Provider, ctx context.Context) error {
			if !stream {
				_, _, _, err := prov.Complete(ctx, llm.CompletionRequest{})
				return err
			}
			for _, err := range prov.Stream(ctx, llm.CompletionRequest{}) {
				if err != nil {
					return err
				}
			}
			return nil
		}
		for _, tc := range []struct {
			name      string
			left      time.Duration // 첫 호출 전 남은 시간
			took      []time.Duration
			fail      []bool
			bounded   bool
			wantCalls int
		}{
			{"slow-call-then-skip", 100 * time.Second, []time.Duration{60 * time.Second, time.Second, time.Second}, nil, true, 1},
			{"fast-calls-fit", 100 * time.Second, []time.Duration{10 * time.Second, 10 * time.Second, 10 * time.Second}, nil, true, 3},
			{"first-call-always-sent", time.Second, []time.Duration{10 * time.Second, time.Second, time.Second}, nil, true, 1},
			{"failed-call-not-measured", 100 * time.Second, []time.Duration{60 * time.Second, 10 * time.Second, 10 * time.Second}, []bool{true}, true, 3},
			{"no-deadline", 100 * time.Second, []time.Duration{60 * time.Second, 60 * time.Second, 60 * time.Second}, nil, false, 3},
		} {
			t.Run(tc.name, func(t *testing.T) {
				parent := t.Context()
				var cancel context.CancelFunc = func() {}
				if tc.bounded {
					parent, cancel = context.WithDeadline(parent, time.Now().Add(time.Hour))
				}
				defer cancel()
				round, budget := withPlannerRoundBudget(parent)
				defer budget.release()
				now := budget.deadline.Add(-tc.left)
				if !tc.bounded {
					now = time.Now()
				}
				budget.now = func() time.Time { return now }
				probe := &budgetClockProbe{now: &now, took: tc.took, fail: tc.fail}
				prov := budget.wrap(probe)
				var last error
				for range tc.took {
					if last = call(prov, round); errors.Is(last, errE2HTTPPlannerRoundNoTime) {
						break
					}
				}
				if probe.calls != tc.wantCalls {
					t.Fatalf("stream=%v model calls %d, want %d", stream, probe.calls, tc.wantCalls)
				}
				skipped := tc.wantCalls < len(tc.took)
				if skipped != errors.Is(context.Cause(round), errE2HTTPPlannerRoundNoTime) || skipped != errors.Is(last, errE2HTTPPlannerRoundNoTime) {
					t.Fatalf("stream=%v round cause %v, last %v", stream, context.Cause(round), last)
				}
				closed, _, _ := budget.closedForTime(parent, round)
				if closed != skipped {
					t.Fatalf("stream=%v closedForTime %v", stream, closed)
				}
			})
		}
	}
}

// 원래 문맥(일시정지·kill·종료)이 먼저 끝났으면 남은 시간 닫힘으로 보지 않는다.
func TestPlannerRoundBudgetParentCancelIsNotNoTime(t *testing.T) {
	parent, cancel := context.WithDeadline(t.Context(), time.Now().Add(time.Hour))
	round, budget := withPlannerRoundBudget(parent)
	defer budget.release()
	if err := budget.admit(); err != nil {
		t.Fatal(err)
	}
	budget.observe(2 * time.Hour)
	if err := budget.admit(); !errors.Is(err, errE2HTTPPlannerRoundNoTime) {
		t.Fatalf("admit %v", err)
	}
	cancel()
	if closed, _, _ := budget.closedForTime(parent, round); closed {
		t.Fatal("parent cancel read as a no-time close")
	}
}
