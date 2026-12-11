package server

import (
	"context"
	"iter"
	"testing"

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
