package server

import (
	"errors"
	"time"
)

// 후속 이행점검은 원본 객체를 다시 읽는 별도 실행이다. 이 상한은 원본
// 진단의 E③ 몫과 무관하며, 계획 승인과 새 E② 권한에 그대로 결속한다.
const (
	followupMaxItems              = 8
	followupRequestsPerItem       = 10
	followupModelCostMicros int64 = 0
)

var errFollowupExecutionBudget = errors.New("followup_execution_budget_unavailable")

type followupExecutionBudget struct {
	Items          int
	MaxRequests    int
	RequestTimeout time.Duration
	ReservedTime   time.Duration
	MaxModelMicros int64
}

// 후속 실행에서 CSRF 준비 GET·계정별 로그인·신원 확인·A/B 조회·세션 없는 조회(인증 없이 열림만)·
// B 거부 뒤 신원 재확인을 모두 셀 수 있도록 10건씩 예약한다(인증 없이 열림 조치 하나면 여유 0건).
// 실제 E② 시도는 성공 여부와 관계없이 이 별도 몫에서 차감하며 재전송하지 않는다.
func newFollowupExecutionBudget(items int, requestTimeout time.Duration) (followupExecutionBudget, error) {
	if items < 1 || items > followupMaxItems || requestTimeout <= 0 ||
		requestTimeout > time.Duration(1<<63-1)/time.Duration(items*followupRequestsPerItem) {
		return followupExecutionBudget{}, errFollowupExecutionBudget
	}
	requests := items * followupRequestsPerItem
	return followupExecutionBudget{
		Items: items, MaxRequests: requests, RequestTimeout: requestTimeout,
		ReservedTime:   time.Duration(requests) * requestTimeout,
		MaxModelMicros: followupModelCostMicros,
	}, nil
}

// NewRemediationFollowupBudget is the preparation service's fixed v1 budget.
// The plan, fresh E② policy and result store must all use this bound.
func NewRemediationFollowupBudget(items int) (followupExecutionBudget, error) {
	return newFollowupExecutionBudget(items, 10*time.Second)
}

// 승인·lease·예약 시간 중 가장 이른 시각까지만 실행한다. 어느 하나라도
// 이미 만료된 경우에는 새 요청을 시작하지 않는다.
func (b followupExecutionBudget) deadline(now, approvalExpires, leaseExpires time.Time) (time.Time, error) {
	if b.Items < 1 || b.Items > followupMaxItems || b.MaxRequests != b.Items*followupRequestsPerItem ||
		b.RequestTimeout <= 0 || b.RequestTimeout > time.Duration(1<<63-1)/time.Duration(b.MaxRequests) ||
		b.ReservedTime != time.Duration(b.MaxRequests)*b.RequestTimeout || b.MaxModelMicros != 0 ||
		now.IsZero() || !approvalExpires.After(now) || !leaseExpires.After(now) {
		return time.Time{}, errFollowupExecutionBudget
	}
	end := now.Add(b.ReservedTime)
	if approvalExpires.Before(end) {
		end = approvalExpires
	}
	if leaseExpires.Before(end) {
		end = leaseExpires
	}
	return end, nil
}
