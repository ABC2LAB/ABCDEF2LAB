package server

import (
	"log"

	"github.com/Autumn-27/artex/agent"
)

// e2HTTPRequestsLeft는 계획 문맥에 싣는 남은 요청 수다(작업 84, Planner 상황 입력의 회차 예산 안내). E② 실행을 잡기 전
// 라운드나 예산을 읽지 못하면 모른다고 답한다(안내에서 뺀다). 확정 몫을 뗀 값이라 모델 단계가 실제로 쓸 수 있는 수다.
func e2HTTPRequestsLeft(t *e2HTTPRuntimeTask) agent.E2HTTPRequestsLeft {
	return func() (uint64, bool) {
		t.mu.Lock()
		lease := t.lease
		t.mu.Unlock()
		if lease == nil || lease.Runner == nil {
			return 0, false
		}
		left, err := lease.Runner.BudgetRemaining()
		if err != nil {
			log.Printf("[E2] Planner 남은 요청 예산 조회 실패: %v", err)
			return 0, false
		}
		return left, true
	}
}
