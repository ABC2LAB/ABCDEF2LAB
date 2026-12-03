package server

import (
	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/e2runner"
)

// 진단 Planner의 IDOR 목표 prove_goal 거절 문장이다. 모델이 읽는 글이라 영어다.
const (
	e2HTTPIDORGoalNoCrossAccount = "prove_goal refused for the IDOR goal: this run's E2 request records have no object URL that was requested with two different test accounts' sessions. " +
		"Request the same object URL with each test account's session (Bash through the approved route; only URLs without a query string are matched), compare the responses, then prove the goal with the fact that records the comparison."
)

// goalEvidence는 진단 Planner prove_goal의 목표 근거 확인이다(사용자 결정 2026-12-03). IDOR 목표만 본다: 이 회차 Worker 진단
// 요청의 신뢰 결과에 같은 메서드·같은 객체 URL을 서로 다른 시험 계정 세션으로 보내 응답을 받은 기록이 있어야 한다. 접근통제
// 근거 확인은 역할 정보(묶음) 뒤에 한다.
func (r *E2HTTPRuntime) goalEvidence(taskID string) agent.E2HTTPGoalEvidence {
	return func(vulnClass string) string {
		if vulnClass != agent.GoalClassIDOR {
			return ""
		}
		results := r.Results(taskID)
		if results == nil {
			return agent.E2HTTPIDORGoalRecordsUnavailable
		}
		if !idorCrossAccountRequests(results) {
			return e2HTTPIDORGoalNoCrossAccount
		}
		return ""
	}
}

// idorCrossAccountRequests는 같은 메서드·같은 요청 경로를 서로 다른 시험 계정으로 보내 완결된 응답을 받은 짝이 있는지 본다.
//   - 요청 경로(RequestPath)는 E②가 질의 없는 요청에만, 보호 값이 없을 때만 남기므로 경로가 같으면 URL 전체가 같다. 질의로
//     객체를 고르는 URL은 맞춰 볼 값이 없어 근거로 세지 않는다.
//   - 계정(RequestAccountRef)은 E②가 실제로 보낸 인증 값으로 정한 시험 계정 판이다. 비었으면 어느 계정인지 모른다.
//   - 로그인 요청은 객체 조회가 아니라 빼고, 보내지 않았거나 응답을 끝까지 받지 못한 요청도 뺀다.
func idorCrossAccountRequests(results []e2runner.TrustedResult) bool {
	type object struct{ method, path string }
	first := map[object]string{}
	for _, result := range results {
		for _, o := range result.Call.Observations {
			if o.RequestPath == "" || o.RequestAccountRef == "" || o.LoginAttempt != nil || !o.ForwardAttempted || !o.ResponseComplete || o.StatusCode == 0 {
				continue
			}
			key := object{o.Method, o.RequestPath}
			account, seen := first[key]
			if !seen {
				first[key] = o.RequestAccountRef
				continue
			}
			if account != o.RequestAccountRef {
				return true
			}
		}
	}
	return false
}
