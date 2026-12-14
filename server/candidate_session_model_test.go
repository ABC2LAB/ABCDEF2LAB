package server

import (
	"context"
	"errors"
	"iter"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/norma/llm"
)

// sessionMaxTokensProvider는 세션 호출이 제공자에 보낸 출력 상한만 남긴다.
type sessionMaxTokensProvider struct{ sent []int }

func (p *sessionMaxTokensProvider) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) { yield(llm.StreamEvent{}, ErrCandidateModelUnavailable) }
}

func (p *sessionMaxTokensProvider) Complete(_ context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	p.sent = append(p.sent, req.MaxTokens)
	return llm.Message{Content: []llm.ContentBlock{llm.TextBlock("{}")}}, "end_turn", llm.Usage{InputTokens: 10, OutputTokens: 5}, nil
}

// sessionFlakyProvider는 처음 failures번은 실패하고 그 뒤 성공한다.
type sessionFlakyProvider struct {
	failures, calls int
}

func (p *sessionFlakyProvider) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) { yield(llm.StreamEvent{}, ErrCandidateModelUnavailable) }
}

func (p *sessionFlakyProvider) Complete(context.Context, llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	p.calls++
	if p.calls <= p.failures {
		return llm.Message{}, "", llm.Usage{}, errors.New("synthetic provider failure")
	}
	return llm.Message{Content: []llm.ContentBlock{llm.TextBlock("{}")}}, "end_turn", llm.Usage{InputTokens: 10, OutputTokens: 5}, nil
}

// 세션 단계는 요청 한도(429, 청구 없음)로 끝난 요청만 한 번 다시 보낸다(D-57 (가)). 429가 아닌 실패(길이 초과·5xx·연결 실패)는
// 다시 보내지 않고, 429가 두 번이어도 셋째는 보내지 않는다. 다시 보내기 전 송신 직전 확인을 다시 하고, 다시 보낸 요청도 단계
// 사용량 Requests에 센다.
func TestCandidateSessionRoundRetriesRateLimitOnce(t *testing.T) {
	for _, tc := range []struct {
		name               string
		failures           int
		rateLimited        bool
		admitFailsOnSecond bool
		wantCalls          int
		wantAdmits         int
		wantOK             bool
	}{
		{name: "rate_limited_then_ok", failures: 1, rateLimited: true, wantCalls: 2, wantAdmits: 2, wantOK: true},
		{name: "other_failure_not_resent", failures: 1, rateLimited: false, wantCalls: 1, wantAdmits: 1},
		{name: "rate_limited_twice_stops", failures: 2, rateLimited: true, wantCalls: 2, wantAdmits: 2},
		{name: "admit_refused_before_resend", failures: 1, rateLimited: true, admitFailsOnSecond: true, wantCalls: 1, wantAdmits: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 로컬 예산은 실패한 호출을 예약량으로 정산하므로 토큰은 두 번 예약할 만큼 둔다(외부 모델의 429는 0으로 정산된다).
			budget, err := NewFirstDiagnosisModelBudget(diagnosisprep.Budget{ModelRequests: 3, InputTokens: 3 * 65536, OutputTokens: 3 * 1024}, 65536, 1024,
				func(diagnosisprep.ModelUsage) error { return nil })
			if err != nil {
				t.Fatal(err)
			}
			budget.rateLimitDelays = []time.Duration{time.Millisecond, time.Millisecond}
			budget.rateLimitedCall = func(*firstDiagnosisModelCall) bool { return tc.rateLimited }
			provider := &sessionFlakyProvider{failures: tc.failures}
			model := &SelectedCandidateModel{provider: provider, budget: budget,
				config: agent.Config{Format: llm.FormatOpenAI, ContextWindowK: 64, MaxTokens: 512}}
			admits := 0
			raw, err := model.Round(t.Context(), 1, 1, []byte(`{"round":0}`), func(context.Context) error {
				admits++
				if tc.admitFailsOnSecond && admits == 2 {
					return ErrCandidateSessionMoved
				}
				return nil
			})
			if (err == nil) != tc.wantOK || tc.wantOK && string(raw) != "{}" {
				t.Fatalf("round: raw=%q err=%v want ok=%v", raw, err, tc.wantOK)
			}
			if provider.calls != tc.wantCalls || admits != tc.wantAdmits {
				t.Fatalf("provider calls=%d admits=%d, want %d/%d", provider.calls, admits, tc.wantCalls, tc.wantAdmits)
			}
			if got := budget.Snapshot().Requests; got != int64(tc.wantCalls) {
				t.Fatalf("step usage requests=%d, want %d", got, tc.wantCalls)
			}
		})
	}
}

// 429 뒤 기다림은 Retry-After가 길어도 요청 한도 간격표의 가장 긴 간격을 넘지 않는다(본 흐름과 같은 규칙). 간격표가 없으면
// 다시 보내지 않는다.
func TestCandidateSessionRateLimitWaitCapped(t *testing.T) {
	budget, err := NewFirstDiagnosisModelBudget(diagnosisprep.Budget{ModelRequests: 2, InputTokens: 65536, OutputTokens: 1024}, 65536, 1024,
		func(diagnosisprep.ModelUsage) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	budget.rateLimitDelays = []time.Duration{time.Millisecond, 20 * time.Millisecond}
	model := &SelectedCandidateModel{budget: budget}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	hint := time.Hour
	if !model.waitRateLimit(ctx, &hint) || !model.waitRateLimit(ctx, nil) {
		t.Fatal("rate-limit wait not capped by the schedule")
	}
	budget.rateLimitDelays = nil
	if model.waitRateLimit(ctx, nil) {
		t.Fatal("resend without a rate-limit schedule")
	}
}

// 세션 호출 출력 상한은 본 흐름과 같은 설치 프로필 값이다. 4096 같은 따로 낮춘 값으로 자르지 않는다(12/11 B2 다시 돌리기:
// 추론 모델이 4096에서 답 글 없이 끝나 세션 호출 6건 중 4건 실패, 같은 회차 본 흐름은 8192). 예산의 호출당 상한은 프로필 값보다
// 크게 둬서, 상한을 비워 보내 예산이 호출당 상한으로 채우는 경우와 가른다.
func TestCandidateSessionRoundUsesProfileMaxTokens(t *testing.T) {
	for _, maxTokens := range []int{512, 8192, 16384} {
		perCall := int64(maxTokens) * 2
		budget, err := NewFirstDiagnosisModelBudget(diagnosisprep.Budget{ModelRequests: 1, InputTokens: 65536, OutputTokens: perCall}, 65536, perCall,
			func(diagnosisprep.ModelUsage) error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		provider := &sessionMaxTokensProvider{}
		model := &SelectedCandidateModel{provider: provider, budget: budget,
			config: agent.Config{Format: llm.FormatOpenAI, ContextWindowK: 64, MaxTokens: maxTokens}}
		raw, err := model.Round(t.Context(), 1, 1, []byte(`{"round":0}`), func(context.Context) error { return nil })
		if err != nil || string(raw) != "{}" {
			t.Fatalf("profile %d: round failed: %v", maxTokens, err)
		}
		if len(provider.sent) != 1 || provider.sent[0] != maxTokens {
			t.Fatalf("profile %d: session call sent max_tokens %v", maxTokens, provider.sent)
		}
	}
}
