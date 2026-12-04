package server

import (
	"context"
	"errors"
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/llmpolicy"
	"github.com/Autumn-27/norma/llm"
)

// 회차 입력 토큰 상한은 캐시 읽기를 뺀 입력만 센다(2026-12-04). 12/4 crAPI처럼 입력 대부분이 캐시 읽기인 회차는 비용 상한에
// 먼저 닿아 끝나고, 캐시 아닌 입력이 많은 회차는 지금처럼 입력 토큰 상한에서 끝난다.
func TestFirstDiagnosisModelBudgetInputCapExcludesCacheReads(t *testing.T) {
	for _, tc := range []struct {
		name      string
		cachedPct int64
		calls     int
		reason    string
	}{
		{"cache-heavy", 90, 11, "cost_limit"},
		{"uncached", 0, 5, "token_limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, _, cfg := urlExternalBudget(t, func(diagnosisprep.ModelUsage) error { return nil })
			req := llm.CompletionRequest{MaxTokens: 100, Messages: []llm.Message{llm.UserText("owned synthetic input")}}
			reserve := reservedInputFor(t, req)
			quote := urlExternalRequestQuote(t, b, req)
			b.limits.ModelRequests, b.limits.OutputTokens = 100, 100*100
			b.limits.InputTokens = 5 * reserve
			// 비용 상한: 호출마다 예약 견적의 절반(내림)을 실제로 쓰면 열한 번째까지 나가고 열두 번째 예약(견적 하나)은 자리가 없다.
			b.limits.CostUSDMicros = quote + 10*(quote/2)
			var transport llmpolicy.OpenRouterUsage
			b.externalUsage = func() llmpolicy.OpenRouterUsage {
				u := b.externalBase
				u.Requests += transport.Requests
				u.ReservedInputTokens += transport.ReservedInputTokens
				u.ReservedOutputTokens += transport.ReservedOutputTokens
				u.ReservedCostMicros += transport.ReservedCostMicros
				u.InputTokens += transport.InputTokens
				u.CacheReadInputTokens += transport.CacheReadInputTokens
				u.OutputTokens += transport.OutputTokens
				u.CostMicros += transport.CostMicros
				return u
			}
			sent := 0
			for ; sent < 20; sent++ {
				call, err := b.reserve(context.Background(), cfg, &req)
				if err != nil {
					if !errors.Is(err, ErrFirstDiagnosisModelBudget) || !errors.Is(err, agent.ErrE2HTTPModelBudgetLimited) {
						t.Fatalf("call %d: not a budget limit: %v", sent, err)
					}
					break
				}
				input := call.input - 100
				cached := input * tc.cachedPct / 100
				r := llmpolicy.OpenRouterCallResult{Reserved: true, Succeeded: true, ReservedInputTokens: call.input, ReservedOutputTokens: call.output, ReservedCostMicros: call.cost,
					InputTokens: input, CacheReadInputTokens: cached, OutputTokens: 10, CostMicros: call.cost / 2}
				transport.Requests++
				transport.ReservedInputTokens += r.ReservedInputTokens
				transport.ReservedOutputTokens += r.ReservedOutputTokens
				transport.ReservedCostMicros += r.ReservedCostMicros
				transport.InputTokens += r.InputTokens
				transport.CacheReadInputTokens += r.CacheReadInputTokens
				transport.OutputTokens += r.OutputTokens
				transport.CostMicros += r.CostMicros
				call.result = func() llmpolicy.OpenRouterCallResult { return r }
				// 외부 모델의 캐시 몫은 transport가 확인한 값만 쓴다. SDK 사용량에는 일부러 싣지 않는다.
				if err := b.settle(call, llm.Usage{InputTokens: int(input), OutputTokens: 10}, nil); err != nil {
					t.Fatalf("call %d settle: %v", sent, err)
				}
			}
			u := b.Snapshot()
			if sent != tc.calls || b.limitReason != tc.reason {
				t.Fatalf("sent %d calls stopped by %q, want %d by %q (usage %+v, reserve %d)", sent, b.limitReason, tc.calls, tc.reason, u, reserve)
			}
			if !u.UsageKnown || u.InputTokens != int64(sent)*(reserve-100) || u.CacheReadInputTokens != int64(sent)*((reserve-100)*tc.cachedPct/100) {
				t.Fatalf("usage %+v", u)
			}
		})
	}
}

// 로컬 모델도 SDK가 받은 캐시 읽기 몫을 뺀다. 캐시 몫이 입력보다 크면 사용량을 믿을 수 없어 막는다.
func TestFirstDiagnosisModelBudgetLocalCacheRead(t *testing.T) {
	b, cfg := modelBudgetFixture(t, func(diagnosisprep.ModelUsage) error { return nil })
	req := llm.CompletionRequest{MaxTokens: 128}
	if b.before(context.Background(), cfg, &req) != nil || b.after(llm.Usage{InputTokens: 10, CacheReadTokens: 7, OutputTokens: 1}, 128, nil) != nil {
		t.Fatal("local call with cache read refused")
	}
	if u := b.Snapshot(); u.InputTokens != 10 || u.CacheReadInputTokens != 7 || uncachedInput(u) != 3 {
		t.Fatalf("usage %+v", u)
	}
	bad, cfg := modelBudgetFixture(t, func(diagnosisprep.ModelUsage) error { return nil })
	if bad.before(context.Background(), cfg, &req) != nil {
		t.Fatal("first call")
	}
	if bad.after(llm.Usage{InputTokens: 10, CacheReadTokens: 11, OutputTokens: 1}, 128, nil) == nil || bad.Snapshot().UsageKnown {
		t.Fatal("cache read above input accepted")
	}
}
