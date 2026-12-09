package server

import "github.com/Autumn-27/artex/agent"

// sentRequests는 계획 문맥에 싣는 이 회차 Worker 진단 요청 목록이다(작업 54, 처음 쓰는 곳은 그 밖 유형 목표 확인). 보낸 시도(forward_attempted)의 메서드와
// 질의를 뺀 경로(request_compare_path, 보호 값 검사를 통과한 것만 남음)만 넘긴다. 기록을 읽지 못하면 ok가 거짓이다.
func (r *E2HTTPRuntime) sentRequests(taskID string) agent.E2HTTPSentRequests {
	return func() ([]agent.E2HTTPSentRequest, bool) {
		results := r.Results(taskID)
		if results == nil {
			return nil, false
		}
		var out []agent.E2HTTPSentRequest
		for _, result := range results {
			for _, o := range result.Call.Observations {
				if o.ForwardAttempted && o.RequestComparePath != "" {
					out = append(out, agent.E2HTTPSentRequest{Method: o.Method, Path: o.RequestComparePath})
				}
			}
		}
		return out, true
	}
}
