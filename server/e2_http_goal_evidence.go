package server

import (
	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/candidateverify"
	"github.com/Autumn-27/artex/e2runner"
)

// 진단 Planner의 IDOR 목표 prove_goal 거절 문장이다. 모델이 읽는 글이라 영어다.
const (
	e2HTTPIDORGoalNoCrossAccount = "prove_goal refused for the IDOR goal: this run's E2 request records show no cross-account object request. " +
		"It counts only when one test account's request URL (a path segment or a query value) carries a value that first appeared in another test account's traffic " +
		"(that account's request body or a response it received), that other account also requested the same URL, and both responses were 2xx. " +
		"Values first seen without a session or in the requesting account's own traffic do not count, and pages without an object ID (dashboard, profile, lists) never count. " +
		"Use an object ID or name that one test account created or received, request that exact URL with both test accounts' sessions (Bash through the approved route), compare the responses, " +
		"then prove the goal with the fact that records the comparison."
)

// goalEvidence는 진단 Planner prove_goal의 목표 근거 확인이다(사용자 결정 2026-12-03). IDOR 목표만 본다: 이 회차 Worker 진단
// 요청의 신뢰 결과에 같은 메서드·같은 객체 URL을 서로 다른 시험 계정 세션으로 보내 둘 다 2xx를 받은 기록이 있어야 한다(사용자
// 2026-12-04). 회차 안에 그런 짝이 있는지만 보고, prove_goal이 댄 근거·목표별로 묶지 않는다: A·B 요청이 다른 의도에 걸치는 일이
// 많고 모델의 근거 인용도 부정확하다(12/4 crAPI는 짝이 의도 92에 있는데 113의 사실을 인용). 접근통제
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

// idorCrossAccountRequests는 교차 계정 객체 요청 짝이 있는지 본다(사용자 결정 2026-12-03). 짝의 정의는
// candidateverify.CrossAccountObjectRequests 한 곳에 둔다(후보의 근거 시도 고르기와 같은 규칙).
func idorCrossAccountRequests(results []e2runner.TrustedResult) bool {
	return len(candidateverify.CrossAccountObjectRequests(results)) > 0
}
