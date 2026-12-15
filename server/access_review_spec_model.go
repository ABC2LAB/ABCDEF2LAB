package server

import (
	"context"
	"errors"

	"github.com/Autumn-27/norma/llm"
)

// accessReviewSpecRecordWorker는 후속 검토 명세 제안 호출의 llm_records 일꾼 이름이다(계약 selected-access-review §4-3).
const accessReviewSpecRecordWorker = "access_review_spec"

// accessReviewSpecMaxTokens는 명세 제안 출력 토큰 상한이다(선택 후보 분석과 같은 크기 — 추론형 모델의 생각 토큰까지 담는다).
const accessReviewSpecMaxTokens = 2048

// AccessReviewSpec은 고른 접근통제 후보 하나의 검토 명세 제안을 모델에 한 번 묻는다. 입력 글과 출력 해석·대조는 부르는 쪽
// (준비 서비스)이 맡고, 여기서는 예산·보내기 전 보호 값 검사·기록 결속·admit만 한다. 다시 보내지 않는다(결과 불명 호출을
// 되풀이하지 않음). 출력은 데이터다: 송신·계정·정책·판정을 정하지 못한다.
func (m *SelectedCandidateModel) AccessReviewSpec(ctx context.Context, taskID, requestID int64, system, input string, admit func(context.Context) error) (string, error) {
	if m == nil || m.provider == nil || m.budget == nil || admit == nil || ctx == nil || ctx.Err() != nil || taskID <= 0 || requestID <= 0 ||
		system == "" || input == "" {
		return "", ErrCandidateModelUnavailable
	}
	request := llm.CompletionRequest{System: []string{system}, Messages: []llm.Message{llm.UserText(input)},
		MaxTokens: min(m.config.MaxTokens, accessReviewSpecMaxTokens)}
	if request.MaxTokens <= 0 {
		request.MaxTokens = accessReviewSpecMaxTokens
	}
	release, err := m.budget.acquireCall(ctx)
	if err != nil {
		return "", err
	}
	defer release()
	if err := admit(ctx); err != nil {
		return "", err
	}
	reserved, err := m.budget.reserve(ctx, m.config, &request)
	if err != nil {
		return "", err
	}
	call, cancel := m.budget.modelCallContext(ctx)
	defer cancel()
	call = m.recordContext(call, taskID, requestID, accessReviewSpecRecordWorker)
	response, _, usage, callErr := m.provider.Complete(reserved.requestContext(call), request)
	settleErr := m.budget.settle(reserved, usage, callErr)
	if callErr != nil || settleErr != nil {
		return "", errors.Join(ErrCandidateModelUnavailable, callErr, settleErr)
	}
	return response.Text(), nil
}
