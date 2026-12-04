package server

import (
	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/e2runner"
)

// 진단 Planner의 IDOR 목표 prove_goal 거절 문장이다. 모델이 읽는 글이라 영어다.
const (
	e2HTTPIDORGoalNoCrossAccount = "prove_goal refused for the IDOR goal: this run's E2 request records show no cross-account object request. " +
		"It counts only when one test account's request URL (a path segment or a query value) carries a value that first appeared in another test account's traffic " +
		"(that account's request body or a response it received), and that other account also requested the same URL. " +
		"Values first seen without a session or in the requesting account's own traffic do not count, and pages without an object ID (dashboard, profile, lists) never count. " +
		"Use an object ID or name that one test account created or received, request that exact URL with both test accounts' sessions (Bash through the approved route), compare the responses, " +
		"then prove the goal with the fact that records the comparison."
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

// idorCrossAccountRequests는 교차 계정 객체 요청 짝이 있는지 본다(사용자 결정 2026-12-03).
//   - B의 요청: E②가 그 URL의 경로 조각·질의 값에 A 계정 트래픽(A의 요청 본문, A가 받은 응답 본문)에서 먼저 나온 값이 있다고
//     실은 관찰(URLValueAccountRefs에 A). 세션 없는 트래픽이나 B 자기 트래픽에 먼저 나온 값은 E②가 싣지 않는다.
//   - A의 요청: 같은 메서드·같은 URL(RequestURLDigest)을 A의 세션으로 보낸 관찰. 순서는 묻지 않는다.
//   - 계정(RequestAccountRef)은 E②가 실제로 보낸 인증 값으로 정한 시험 계정 판이다. 비었으면 어느 계정인지 모른다.
//   - 로그인 요청은 객체 조회가 아니라 빼고, 보내지 않았거나 응답을 끝까지 받지 못한 요청도 뺀다. 응답 상태는 묻지 않는다
//     (403도 '요청한 기록'이다).
func idorCrossAccountRequests(results []e2runner.TrustedResult) bool {
	type request struct{ method, url, account string }
	sent := map[request]bool{}
	var claims []request // B의 요청을 A 계정으로 바꿔 쓴 것: A가 같은 URL을 요청했으면 짝이다.
	for _, result := range results {
		for _, o := range result.Call.Observations {
			if o.RequestURLDigest == "" || o.RequestAccountRef == "" || o.LoginAttempt != nil || !o.ForwardAttempted || !o.ResponseComplete || o.StatusCode == 0 {
				continue
			}
			sent[request{o.Method, o.RequestURLDigest, o.RequestAccountRef}] = true
			for _, owner := range o.URLValueAccountRefs {
				if owner != "" && owner != o.RequestAccountRef {
					claims = append(claims, request{o.Method, o.RequestURLDigest, owner})
				}
			}
		}
	}
	for _, c := range claims {
		if sent[c] {
			return true
		}
	}
	return false
}
