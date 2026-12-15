package agent

import (
	"context"
	"errors"
	"iter"
	"sync"
	"time"

	"github.com/Autumn-27/norma/llm"
)

// 진단 Planner 라운드의 남은 시간 검사(2026-12-15 사용자 결정, 4차 Juice Shop 회차).
//
// 라운드 문맥은 Plan 상한에 마무리 시간을 더한 시각에 진행 중인 모델 호출을 끊는다(e2HTTPPlannerRoundContext). harness는
// Plan 상한을 턴 경계에서만 보므로, 상한 직전에 시작한 호출이나 마무리 턴 호출이 그 시각을 넘기면 출력이 통째로 버려졌다.
// 4차 회차에서 라운드 8번 중 4번이 그 시각에 닿아 호출 2개(남은 38초·157초)를 버렸고, 그동안 같은 모델 서버의 Worker가 느려졌다.
// 이번 라운드에서 가장 오래 걸린 호출보다 남은 시간이 짧으면 새 호출을 시작하지 않고 라운드를 닫는다(4차의 두 라운드는 가장 긴
// 호출이 145초·167초라 둘 다 걸렀을 것이다). 끊긴 라운드와 같이 계획 실패가 아니고, 다음 라운드(의도 끝·주기
// 깨움)가 이어서 계획한다. 라운드 첫 호출은 잴 값이 없어 그대로 보낸다.

// errE2HTTPPlannerRoundNoTime은 남은 시간이 모자라 라운드를 새 호출 없이 닫았다는 문맥 원인이다.
var errE2HTTPPlannerRoundNoTime = errors.New("planner_round_no_time")

// plannerRoundBudget은 한 라운드의 모델 호출 시간을 재고, 남은 시간이 모자라면 라운드 문맥을 닫는다.
type plannerRoundBudget struct {
	close    context.CancelCauseFunc
	now      func() time.Time
	deadline time.Time // 라운드가 끊기는 시각. 호출마다 붙는 더 짧은 시한과 섞이지 않게 만들 때 고정한다.
	bounded  bool
	mu       sync.Mutex
	slowest  time.Duration
	skipped  time.Duration // 닫을 때의 남은 시간(로그용)
}

// withPlannerRoundBudget은 라운드 문맥 위에 남은 시간 검사를 얹는다. 돌려준 문맥을 모델 호출에 써야 검사가 라운드를 닫는다.
func withPlannerRoundBudget(ctx context.Context) (context.Context, *plannerRoundBudget) {
	deadline, bounded := ctx.Deadline()
	ctx, close := context.WithCancelCause(ctx)
	return ctx, &plannerRoundBudget{close: close, now: time.Now, deadline: deadline, bounded: bounded}
}

// release는 라운드가 끝날 때 문맥 자원을 놓는다.
func (b *plannerRoundBudget) release() { b.close(nil) }

// admit은 새 호출을 시작해도 되는지 본다. 이번 라운드에서 가장 오래 걸린 호출보다 남은 시간이 짧으면 라운드 문맥을 닫는다.
func (b *plannerRoundBudget) admit() error {
	if !b.bounded {
		return nil
	}
	b.mu.Lock()
	slowest := b.slowest
	b.mu.Unlock()
	left := b.deadline.Sub(b.now())
	if slowest <= 0 || left >= slowest {
		return nil
	}
	b.mu.Lock()
	b.skipped = left
	b.mu.Unlock()
	b.close(errE2HTTPPlannerRoundNoTime)
	return errE2HTTPPlannerRoundNoTime
}

// observe는 끝난 호출 하나의 시간을 남긴다. 실패한 호출은 재지 않는다(끊긴 호출 시간은 실제 응답 시간이 아니다).
func (b *plannerRoundBudget) observe(d time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if d > b.slowest {
		b.slowest = d
	}
}

// closedForTime은 이 검사가 라운드를 닫았는지 본다. 원래 문맥(일시정지·kill·종료)이 먼저 끝났으면 아니다.
func (b *plannerRoundBudget) closedForTime(parent, round context.Context) (bool, time.Duration, time.Duration) {
	if parent.Err() != nil || !errors.Is(context.Cause(round), errE2HTTPPlannerRoundNoTime) {
		return false, 0, 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return true, b.skipped, b.slowest
}

// wrap은 Planner 제공자에 이 검사를 씌운다.
func (b *plannerRoundBudget) wrap(inner llm.Provider) llm.Provider {
	return &plannerRoundBudgetProvider{inner: inner, budget: b}
}

type plannerRoundBudgetProvider struct {
	inner  llm.Provider
	budget *plannerRoundBudget
}

func (p *plannerRoundBudgetProvider) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	if err := p.budget.admit(); err != nil {
		return llm.Message{}, "", llm.Usage{}, err
	}
	start := p.budget.now()
	msg, stop, usage, err := p.inner.Complete(ctx, req)
	if err == nil {
		p.budget.observe(p.budget.now().Sub(start))
	}
	return msg, stop, usage, err
}

func (p *plannerRoundBudgetProvider) Stream(ctx context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	if err := p.budget.admit(); err != nil {
		return func(yield func(llm.StreamEvent, error) bool) { yield(llm.StreamEvent{}, err) }
	}
	start := p.budget.now()
	events := p.inner.Stream(ctx, req)
	return func(yield func(llm.StreamEvent, error) bool) {
		failed := false
		for ev, err := range events {
			if err != nil {
				failed = true
			}
			if !yield(ev, err) {
				return
			}
		}
		if !failed {
			p.budget.observe(p.budget.now().Sub(start))
		}
	}
}
