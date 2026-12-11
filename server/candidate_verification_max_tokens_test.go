package server

import (
	"context"
	"iter"
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/norma/llm"
)

// candidateFinalMaxTokens는 시험이 요청을 만들 때 넘기는 출력 상한이다(제품 호출은 설치 프로필 값).
const candidateFinalMaxTokens = 2048

// candidateMaxTokensProvider는 후보 검증 호출이 제공자에 보낸 출력 상한만 남긴다.
type candidateMaxTokensProvider struct{ sent []int }

func (p *candidateMaxTokensProvider) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) { yield(llm.StreamEvent{}, ErrCandidateModelUnavailable) }
}

func (p *candidateMaxTokensProvider) Complete(_ context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	p.sent = append(p.sent, req.MaxTokens)
	return llm.Message{Content: []llm.ContentBlock{llm.TextBlock("{}")}}, "end_turn", llm.Usage{InputTokens: 10, OutputTokens: 5}, nil
}

// llm/v1 분석(Analyze)·최종 판정(Assess) 호출의 출력 상한은 본 흐름과 같은 설치 프로필 값이다. 2048로 따로 자르지 않는다(감독
// D-56: 12/11 B2 다시 돌리기에서 따로 낮춘 상한의 세션 호출이 추론 모델의 답 글 없는 끝으로 실패). 예산의 호출당 상한은 프로필
// 값보다 크게 둬서, 상한을 비워 보내 예산이 호출당 상한으로 채우는 경우와 가른다. 출력 해석 결과는 보지 않는다.
func TestCandidateVerificationCallsUseProfileMaxTokens(t *testing.T) {
	model := func(t *testing.T, maxTokens int) (*SelectedCandidateModel, *candidateMaxTokensProvider) {
		perCall := int64(maxTokens) * 2
		budget, err := NewFirstDiagnosisModelBudget(diagnosisprep.Budget{ModelRequests: 1, InputTokens: 65536, OutputTokens: perCall}, 65536, perCall,
			func(diagnosisprep.ModelUsage) error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		provider := &candidateMaxTokensProvider{}
		return &SelectedCandidateModel{provider: provider, budget: budget,
			config: agent.Config{Format: llm.FormatOpenAI, ContextWindowK: 64, MaxTokens: maxTokens}}, provider
	}
	admit := func(context.Context) error { return nil }
	for _, maxTokens := range []int{512, 8192, 16384} {
		analyze, sent := model(t, maxTokens)
		_, _ = analyze.Analyze(t.Context(), analysisContext(t, "information_disclosure", analysisRowSpec{call: "orig", attempt: "a-orig", sequence: 5}), admit)
		if len(sent.sent) != 1 || sent.sent[0] != maxTokens {
			t.Fatalf("profile %d: analysis call sent max_tokens %v", maxTokens, sent.sent)
		}
		assess, sent := model(t, maxTokens)
		_, _ = assess.Assess(t.Context(), syntheticCandidateAssessmentContext(t), admit)
		if len(sent.sent) != 1 || sent.sent[0] != maxTokens {
			t.Fatalf("profile %d: final call sent max_tokens %v", maxTokens, sent.sent)
		}
	}
}

// 요청 함수 둘은 0 이하 출력 상한을 거부한다(위 상한 검사를 뺀 뒤 남은 아래 상한, 감독 #1333 변이: 이 줄이 시험에 안 닿았음).
// 같은 문맥에 양수를 넘기면 만들어져서, 거부가 출력 상한 때문임을 가른다.
func TestCandidateVerificationRequestsRejectNonPositiveMaxTokens(t *testing.T) {
	analysis := analysisContext(t, "information_disclosure", analysisRowSpec{call: "orig", attempt: "a-orig", sequence: 5})
	final := syntheticCandidateAssessmentContext(t)
	if _, err := BuildCandidateAnalysisRequest(analysis, 1); err != nil {
		t.Fatal("analysis request with a positive cap", err)
	}
	if _, err := BuildCandidateFinalRequest(final, 1); err != nil {
		t.Fatal("final request with a positive cap", err)
	}
	for _, maxTokens := range []int{0, -1} {
		if _, err := BuildCandidateAnalysisRequest(analysis, maxTokens); err == nil {
			t.Fatalf("analysis request accepted max_tokens %d", maxTokens)
		}
		if _, err := BuildCandidateFinalRequest(final, maxTokens); err == nil {
			t.Fatalf("final request accepted max_tokens %d", maxTokens)
		}
	}
}
