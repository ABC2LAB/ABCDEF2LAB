package server

import (
	"context"
	"errors"
	"unicode/utf8"

	"github.com/Autumn-27/artex/claimverify"
	"github.com/Autumn-27/norma/llm"
)

const (
	// candidateSessionRecordWorker는 범용 검증 세션 모델 호출의 llm_records 일꾼 이름이다.
	candidateSessionRecordWorker = "candidate_session"
	// candidateSessionOutputTokens는 세션 호출 출력 토큰 상한이다(라운드 제안은 32 KiB까지라 분석 호출보다 크다). 설치
	// 프로필 상한이 더 작으면 그 값을 쓴다.
	candidateSessionOutputTokens = 4096
)

// Round는 범용 검증 세션의 모델 호출 하나다: 예약 하나·제공자 호출 하나·정산이고 다시 보내지 않는다(Analyze와 같은 틀).
// 입력은 claimverify.BuildRoundInput이 만든 JSON, 지시는 모든 후보에 같은 claimverify.SystemPrompt다. 돌려주는 값은 모델 출력
// 원문이고, 해석·검사는 부르는 쪽(claimverify.ParseRoundProposal·Decide)이 한다.
func (m *SelectedCandidateModel) Round(ctx context.Context, taskID, requestID int64, input []byte, admit func(context.Context) error) ([]byte, error) {
	if m == nil || m.provider == nil || m.budget == nil || admit == nil || ctx == nil || ctx.Err() != nil ||
		taskID <= 0 || requestID <= 0 || len(input) == 0 || len(input) > claimverify.MaxInputBytes || !utf8.Valid(input) {
		return nil, ErrCandidateModelUnavailable
	}
	maxTokens := candidateSessionOutputTokens
	if m.config.MaxTokens > 0 {
		maxTokens = min(m.config.MaxTokens, maxTokens)
	}
	request := llm.CompletionRequest{System: []string{claimverify.SystemPrompt}, Messages: []llm.Message{llm.UserText(string(input))}, MaxTokens: maxTokens}
	release, err := m.budget.acquireCall(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	if err := admit(ctx); err != nil {
		return nil, err
	}
	reserved, err := m.budget.reserve(ctx, m.config, &request)
	if err != nil {
		return nil, err
	}
	call, cancel := m.budget.modelCallContext(ctx)
	defer cancel()
	call = m.recordContext(call, taskID, requestID, candidateSessionRecordWorker)
	response, _, usage, callErr := m.provider.Complete(reserved.requestContext(call), request)
	settleErr := m.budget.settle(reserved, usage, callErr)
	if callErr != nil || settleErr != nil {
		return nil, errors.Join(ErrCandidateModelUnavailable, callErr, settleErr)
	}
	return []byte(response.Text()), nil
}
