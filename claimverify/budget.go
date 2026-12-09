package claimverify

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// 검증 세션 전체 기본 상한이다. 임시값이다: 실측과 팀 합의로 바꾼다(계약 §예산). 설치 설정으로 덮어쓸 수 있고, 아래 최대값을
// 넘기지 못한다. 토큰·비용은 이 표에 두지 않고 기존 설치 예산 예약·장부가 막는다.
const (
	DefaultMaxRounds          = 3
	DefaultMaxTargetRequests  = 9
	DefaultMaxModelCalls      = 6
	DefaultMaxDurationSeconds = 900
	DefaultMaxSameRequest     = 2

	ceilingRounds          = 8
	ceilingTargetRequests  = 24
	ceilingModelCalls      = 16
	ceilingDurationSeconds = 3600
	ceilingSameRequest     = 4
)

// 설치 설정 이름이다(.env). 비우면 기본값이다.
const (
	EnvMaxRounds          = "JINDO_SELECTED_VERIFY_MAX_ROUNDS"
	EnvMaxTargetRequests  = "JINDO_SELECTED_VERIFY_MAX_TARGET_REQUESTS"
	EnvMaxModelCalls      = "JINDO_SELECTED_VERIFY_MAX_MODEL_CALLS"
	EnvMaxDurationSeconds = "JINDO_SELECTED_VERIFY_MAX_DURATION_SECONDS"
	EnvMaxSameRequest     = "JINDO_SELECTED_VERIFY_MAX_SAME_REQUEST"
)

// 예산이 막은 사유다.
const (
	ReasonRoundBudget   = "round_budget_exhausted"
	ReasonRequestBudget = "request_budget_exhausted"
	ReasonModelBudget   = "model_budget_exhausted"
	ReasonTimeBudget    = "time_budget_exhausted"
)

var ErrBudgetConfig = errors.New("claim_verification_budget_invalid")

// Budget은 검증 세션 하나의 누적 상한이다. 라운드마다 새로 받지 않는다. 대상 요청에는 인증 준비·대조 요청도 들어간다.
type Budget struct {
	MaxRounds          int `json:"max_rounds"`
	MaxTargetRequests  int `json:"max_target_requests"`
	MaxModelCalls      int `json:"max_model_calls"`
	MaxDurationSeconds int `json:"max_duration_seconds"`
	MaxSameRequest     int `json:"max_same_request"`
}

// Usage는 세션이 지금까지 쓴 양이다. 결과 불명 송신·모델 호출도 쓴 것으로 센다(되돌리지 않음).
type Usage struct {
	Rounds         int   `json:"rounds"`
	TargetRequests int   `json:"target_requests"`
	ModelCalls     int   `json:"model_calls"`
	InputTokens    int64 `json:"input_tokens"`
	OutputTokens   int64 `json:"output_tokens"`
	CostMicros     int64 `json:"cost_usd_micros"`
	ElapsedSeconds int   `json:"elapsed_seconds"`
}

// DefaultBudget은 기본 상한이다.
func DefaultBudget() Budget {
	return Budget{MaxRounds: DefaultMaxRounds, MaxTargetRequests: DefaultMaxTargetRequests, MaxModelCalls: DefaultMaxModelCalls,
		MaxDurationSeconds: DefaultMaxDurationSeconds, MaxSameRequest: DefaultMaxSameRequest}
}

// Valid는 상한이 1 이상 최대값 이하인지다.
func (b Budget) Valid() bool {
	return b.MaxRounds >= 1 && b.MaxRounds <= ceilingRounds && b.MaxTargetRequests >= 1 && b.MaxTargetRequests <= ceilingTargetRequests &&
		b.MaxModelCalls >= 2 && b.MaxModelCalls <= ceilingModelCalls && b.MaxDurationSeconds >= 60 && b.MaxDurationSeconds <= ceilingDurationSeconds &&
		b.MaxSameRequest >= 1 && b.MaxSameRequest <= ceilingSameRequest
}

// BudgetFromLookup은 설치 설정에서 상한을 읽는다. 잘못된 값은 조용히 기본값으로 바꾸지 않고 오류를 낸다.
func BudgetFromLookup(lookup func(string) (string, bool)) (Budget, error) {
	b := DefaultBudget()
	fields := []struct {
		name string
		dst  *int
	}{{EnvMaxRounds, &b.MaxRounds}, {EnvMaxTargetRequests, &b.MaxTargetRequests}, {EnvMaxModelCalls, &b.MaxModelCalls},
		{EnvMaxDurationSeconds, &b.MaxDurationSeconds}, {EnvMaxSameRequest, &b.MaxSameRequest}}
	for _, f := range fields {
		raw, ok := lookup(f.name)
		if !ok || strings.TrimSpace(raw) == "" {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil {
			return Budget{}, fmt.Errorf("%w: %s", ErrBudgetConfig, f.name)
		}
		*f.dst = n
	}
	if !b.Valid() {
		return Budget{}, ErrBudgetConfig
	}
	return b, nil
}

// Remaining은 남은 양이다(음수 없음).
func (b Budget) Remaining(u Usage) Usage {
	return Usage{Rounds: max(0, b.MaxRounds-u.Rounds), TargetRequests: max(0, b.MaxTargetRequests-u.TargetRequests),
		ModelCalls: max(0, b.MaxModelCalls-u.ModelCalls), ElapsedSeconds: max(0, b.MaxDurationSeconds-u.ElapsedSeconds)}
}

// RoundBlocked는 새 라운드(대상 요청 planned개와 그 뒤 검토 모델 호출 하나)를 시작할 수 없는 사유다. 비면 시작할 수 있다.
func (b Budget) RoundBlocked(u Usage, planned int) string {
	switch {
	case u.ElapsedSeconds >= b.MaxDurationSeconds:
		return ReasonTimeBudget
	case u.Rounds >= b.MaxRounds:
		return ReasonRoundBudget
	case planned < 1 || u.TargetRequests+planned > b.MaxTargetRequests:
		return ReasonRequestBudget
	case u.ModelCalls+1 > b.MaxModelCalls:
		return ReasonModelBudget
	}
	return ""
}

// ModelCallBlocked는 대상 요청 없이 모델을 한 번 더 부를 수 없는 사유다(운영자 답 뒤 재검토 등).
func (b Budget) ModelCallBlocked(u Usage) string {
	switch {
	case u.ElapsedSeconds >= b.MaxDurationSeconds:
		return ReasonTimeBudget
	case u.ModelCalls+1 > b.MaxModelCalls:
		return ReasonModelBudget
	}
	return ""
}
