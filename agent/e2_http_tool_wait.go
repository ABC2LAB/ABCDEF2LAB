package agent

import "time"

// Worker 세션이 끝난 뒤에도 도는 Bash 도구 실행을 기다린다.
//
// norma 하네스(v0.4.3 harness/streaming.go finish)는 도구 문맥이 끊기면 아직 끝나지 않은 도구에 '중단됨' 결과를 지어
// 넣고 바로 돌아온다. 도구 고루틴은 기다리지 않는다. 그래서 끊긴 Bash 도구가 E② 결과(결과 불명·마감 미완료 표시)와 진단
// 로그 tool_result_observed를 Worker 결과를 정한 뒤에 남길 수 있었다. 송신 뒤 끊긴 명령이 결과 불명이 아니라 취소로
// 끝나거나, 도구 결과 사건이 진단 로그에서 빠졌다(TestE2HTTPWorkerCancelledBeforeAdmissionEndsCancelled 간헐 실패).
// Worker 결과는 도는 도구가 다 돌아온 뒤에 정한다.

// e2HTTPToolSettleTimeout은 세션이 끝난 뒤 도는 도구를 기다리는 상한이다. 도구 호출 하나의 바깥 상한과 같다. 끊긴 명령은
// 실행기 마감 유예(e2runner 최대 2분) 안에 돌아오므로 정상이면 닿지 않는다. 닿으면 마감을 확인하지 못한 것으로 본다.
const e2HTTPToolSettleTimeout = e2HTTPMaxToolDuration

// beginTool은 도구 실행 하나를 센다. 세션이 이미 끝났으면(settleTools 뒤) 거짓이고, 그 도구는 실행하지 않는다.
func (s *e2HTTPToolState) beginTool() bool {
	if s == nil {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sessionDone {
		return false
	}
	s.inflight++
	return true
}

func (s *e2HTTPToolState) endTool() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.inflight--
	if s.inflight == 0 && s.toolsIdle != nil {
		close(s.toolsIdle)
		s.toolsIdle = nil
	}
}

// settleTools는 새 도구 실행을 막고 도는 도구가 다 돌아올 때까지 기다린다. 상한에 닿으면 마감을 확인하지 못한 것으로
// 표시하고(마감 미완료, 이 intent의 새 송신 멈춤) 거짓을 돌려준다.
func (s *e2HTTPToolState) settleTools(timeout time.Duration) bool {
	if s == nil {
		return true
	}
	s.mu.Lock()
	s.sessionDone = true
	if s.inflight == 0 {
		s.mu.Unlock()
		return true
	}
	if s.toolsIdle == nil {
		s.toolsIdle = make(chan struct{})
	}
	idle := s.toolsIdle
	s.mu.Unlock()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-idle:
		return true
	case <-timer.C:
		s.mu.Lock()
		s.halted = true
		s.incomplete = true
		s.mu.Unlock()
		return false
	}
}
