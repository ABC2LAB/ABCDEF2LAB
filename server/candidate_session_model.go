package server

import (
	"context"
	"errors"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/Autumn-27/artex/claimverify"
	"github.com/Autumn-27/norma/llm"
)

const (
	// candidateSessionRecordWorker는 범용 검증 세션 모델 호출의 llm_records 일꾼 이름이다.
	candidateSessionRecordWorker = "candidate_session"
	// CandidateSessionStepModelRequests는 세션 단계 하나가 제공자에 보낼 수 있는 요청 수다: 처음 하나 + 요청 한도(429) 뒤 다시
	// 보내기 하나(D-57 (가), 2026-12-15). 단계 예산·저장 검사·DB CHECK가 같은 값을 쓴다.
	CandidateSessionStepModelRequests = 2
)

// Round는 범용 검증 세션의 모델 단계 하나다: 예약·제공자 호출·정산을 하고, 마지막 실패가 제공자 요청 한도(429, 청구 없음)일
// 때만 같은 요청을 한 번 다시 보낸다(본 흐름 firstDiagnosisRetryModelCall의 첫 429 간격·Retry-After 규칙). 길이 초과·응답
// 해석 실패·5xx·연결 실패는 다시 보내지 않는다: 같은 출력 상한에 또 닿거나 청구될 수 있어 비용만 는다. 다시 보낸 요청도 예약
// 하나로 세어 단계 사용량(Requests)에 남는다. 입력은 claimverify.BuildRoundInput이 만든 JSON, 지시는 모든 후보에 같은
// claimverify.SystemPrompt다. 돌려주는 값은 모델 출력 원문이고, 해석·검사는 부르는 쪽(claimverify.ParseRoundProposal·Decide)이 한다.
func (m *SelectedCandidateModel) Round(ctx context.Context, taskID, requestID int64, input []byte, admit func(context.Context) error) ([]byte, error) {
	if m == nil || m.provider == nil || m.budget == nil || admit == nil || ctx == nil || ctx.Err() != nil ||
		taskID <= 0 || requestID <= 0 || len(input) == 0 || len(input) > claimverify.MaxInputBytes || !utf8.Valid(input) {
		return nil, ErrCandidateModelUnavailable
	}
	// 출력 상한은 본 흐름(Planner·Worker)과 같은 설치 프로필 값이다(만들 때 예산 checkConfig가 0보다 크고 호출당 상한 안인지
	// 봄). 따로 낮춰 두면 추론 모델이 추론만 하다 상한에 닿아 답 글 없이 끝나고(OpenRouter 감싸기 response_empty), 길이 초과는
	// 다시 보내지 않으므로 그 단계가 실패로 끝난다(12/11 B2 다시 돌리기: 4096 상한에서 세션 호출 6건 중 4건).
	request := llm.CompletionRequest{System: []string{claimverify.SystemPrompt}, Messages: []llm.Message{llm.UserText(string(input))}, MaxTokens: m.config.MaxTokens}
	release, err := m.budget.acquireCall(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	for attempt := 1; ; attempt++ {
		raw, limited, retryAfter, err := m.roundOnce(ctx, taskID, requestID, request, admit)
		if err == nil {
			return raw, nil
		}
		if !limited || attempt >= CandidateSessionStepModelRequests || ctx.Err() != nil {
			return nil, err
		}
		if !m.waitRateLimit(ctx, retryAfter) {
			return nil, err
		}
	}
}

// roundOnce는 세션 단계의 제공자 요청 하나다: 송신 직전 확인(admit)·예약·호출·정산. limited는 이 요청이 정산에서 요청 한도(429,
// 청구 없음)로 처리됐는지이고, retryAfter는 그 응답의 Retry-After(있을 때만)다. request는 값으로 받아 시도마다 같은 요청에서
// 예약한다.
func (m *SelectedCandidateModel) roundOnce(ctx context.Context, taskID, requestID int64, request llm.CompletionRequest, admit func(context.Context) error) ([]byte, bool, *time.Duration, error) {
	// 다시 보낼 때도 송신 직전 확인을 다시 한다(기다리는 사이 세션 취소·시간 소진·소유 철회가 있었을 수 있다).
	if err := admit(ctx); err != nil {
		return nil, false, nil, err
	}
	reserved, err := m.budget.reserve(ctx, m.config, &request)
	if err != nil {
		return nil, false, nil, err
	}
	call, cancel := m.budget.modelCallContext(ctx)
	defer cancel()
	call = m.recordContext(call, taskID, requestID, candidateSessionRecordWorker)
	response, _, usage, callErr := m.provider.Complete(reserved.requestContext(call), request)
	settleErr := m.budget.settle(reserved, usage, callErr)
	if callErr == nil && settleErr == nil {
		return []byte(response.Text()), false, nil, nil
	}
	limited := callErr != nil && m.budget.callRateLimited(reserved)
	var retryAfter *time.Duration
	if limited {
		if hint, ok := reserved.retryAfter(); ok {
			retryAfter = &hint
		}
	}
	return nil, limited, retryAfter, errors.Join(ErrCandidateModelUnavailable, callErr, settleErr)
}

// waitRateLimit은 요청 한도 뒤 다시 보내기 전 기다린다. 간격은 본 흐름의 첫 요청 한도 간격이고, Retry-After가 있으면 그 값과
// 간격 중 큰 쪽을 쓰되 요청 한도 간격표의 가장 긴 간격을 넘지 않는다(2026-11-27 사용자 결정 (나)와 같은 규칙). 문맥이 끝나면
// 다시 보내지 않는다.
func (m *SelectedCandidateModel) waitRateLimit(ctx context.Context, retryAfter *time.Duration) bool {
	schedule := m.budget.rateLimitDelays
	if len(schedule) == 0 {
		return false
	}
	wait := schedule[0]
	if retryAfter != nil {
		wait = min(max(*retryAfter, wait), slices.Max(schedule))
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
