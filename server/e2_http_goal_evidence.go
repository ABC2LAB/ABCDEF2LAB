package server

import (
	"net/http"
	"slices"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/e2runner"
)

// 진단 Planner의 IDOR 목표 prove_goal 거절 문장이다. 모델이 읽는 글이라 영어다.
const (
	e2HTTPIDORGoalNoCrossAccount = "prove_goal refused for the IDOR goal: the requests made by the intent that recorded the cited evidence (and the intents whose facts that intent was derived from) show no cross-account object request. " +
		"It counts only when, in those intents' E2 requests, one test account's request URL (a path segment or a query value) carries a value that first appeared in another test account's traffic " +
		"(that account's request body or a response it received), that other account also requested the same URL, and both responses were 2xx. " +
		"Values first seen without a session or in the requesting account's own traffic do not count, and pages without an object ID (dashboard, profile, lists) never count. " +
		"Use an object ID or name that one test account created or received, request that exact URL with both test accounts' sessions (Bash through the approved route) in one intent, compare the responses, " +
		"record the comparison as a fact of that intent, then prove the goal with that fact."
	e2HTTPIDORGoalEvidenceNoIntent = "prove_goal refused for the IDOR goal: the cited evidence was not recorded by an intent of this task, so its E2 requests cannot be checked. " +
		"Prove the goal with the fact that the Worker recorded (record_fact with its intent_id) for the cross-account comparison."
)

// goalEvidence는 진단 Planner prove_goal의 목표 근거 확인이다(사용자 결정 2026-12-03·12-04). IDOR 목표만 본다: prove_goal이 댄
// 근거(evidence_id)를 만든 의도(와 그 의도가 이어받은 부모를 만든 의도, 한 단계)의 Worker 진단 요청 신뢰 결과에, 같은 메서드·같은 객체 URL을 서로 다른 시험 계정 세션으로 보내
// 둘 다 2xx를 받은 짝이 있어야 한다. 접근통제 근거 확인은 역할 정보(묶음) 뒤에 한다.
func (r *E2HTTPRuntime) goalEvidence(taskID string) agent.E2HTTPGoalEvidence {
	return func(vulnClass string, evidenceIntents []int64) string {
		if vulnClass != agent.GoalClassIDOR {
			return ""
		}
		results := r.Results(taskID)
		if results == nil {
			return agent.E2HTTPIDORGoalRecordsUnavailable
		}
		if len(evidenceIntents) == 0 {
			return e2HTTPIDORGoalEvidenceNoIntent
		}
		if !idorCrossAccountRequests(results, evidenceIntents) {
			return e2HTTPIDORGoalNoCrossAccount
		}
		return ""
	}
}

// idorCrossAccountRequests는 근거를 만든 의도들(intents)에 교차 계정 객체 요청 짝이 있는지 본다(사용자 결정 2026-12-03·12-04).
//   - B의 요청: 근거 의도의 E② 호출(CallResult.IntentID)에서, E②가 그 URL의 경로 조각·질의 값에 A 계정 트래픽(A의 요청
//     본문, A가 받은 응답 본문)에서 먼저 나온 값이 있다고 실은 관찰(URLValueAccountRefs에 A). 세션 없는 트래픽이나 B 자기
//     트래픽에 먼저 나온 값은 E②가 싣지 않는다. 다른 의도의 짝은 이 근거의 짝이 아니다(다른 목표의 짝으로 이 목표를 닫지 않음).
//   - A의 요청: 같은 메서드·같은 URL(RequestURLDigest)을 A의 세션으로 보낸 관찰. 이 회차 어느 의도든 되고, 순서는 묻지 않는다
//     (A가 앞 의도에서 만든·본 객체를 B가 이 의도에서 요청하는 모양).
//   - 둘 다 응답이 2xx여야 한다. 거부(401·403·404)·메서드 없음(405)은 객체를 읽은 근거가 아니다(12/4 crAPI 405·405 짝).
//   - 계정(RequestAccountRef)은 E②가 실제로 보낸 인증 값으로 정한 시험 계정 판이다. 비었으면 어느 계정인지 모른다.
//   - 로그인 요청은 객체 조회가 아니라 빼고, 보내지 않았거나 응답을 끝까지 받지 못한 요청도 뺀다.
func idorCrossAccountRequests(results []e2runner.TrustedResult, intents []int64) bool {
	type request struct{ method, url, account string }
	sent := map[request]bool{}
	var claims []request // 근거 의도에서 B의 요청을 A 계정으로 바꿔 쓴 것: A가 같은 URL을 요청했으면 짝이다.
	for _, result := range results {
		evidenceCall := slices.Contains(intents, result.Call.IntentID)
		for _, o := range result.Call.Observations {
			if o.RequestURLDigest == "" || o.RequestAccountRef == "" || o.LoginAttempt != nil || !o.ForwardAttempted || !o.ResponseComplete ||
				o.StatusCode < http.StatusOK || o.StatusCode >= http.StatusMultipleChoices {
				continue
			}
			sent[request{o.Method, o.RequestURLDigest, o.RequestAccountRef}] = true
			if !evidenceCall {
				continue
			}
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
