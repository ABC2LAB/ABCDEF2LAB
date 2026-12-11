package server

import (
	"net/http"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/candidateverify"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
)

// 진단 Planner의 인가 목표 prove_goal 거절 문장이다. 모델이 읽는 글이라 영어다. 직접 가입한 계정·앞선 URL 규칙은 IDOR 목표
// 문장(cmd/first-controlled-diagnosis goalIDORValueRules)과 같은 E② 값 주인 판정이다(12/9 NodeGoat에서 모델이 몰라 거절 10번).
// 세션 없는 대조 문장은 목표 문장(goalIDORRecordedProof·goalAccessControlRecordedProof)과 같은 규칙이다(D9, 2026-12-11).
const (
	e2HTTPIDORGoalNoCrossAccount = "prove_goal refused for the IDOR goal: this run's E2 request records show no cross-account object request. " +
		"It counts only when one test account's request URL (a path segment or a query value) carries a value that first appeared in another test account's traffic " +
		"(that account's request body or a response it received), that other account also requested the same URL, and both responses were 2xx. " +
		"Values first seen without a session or in the requesting account's own traffic do not count, and pages without an object ID (dashboard, profile, lists) never count. " +
		"A session issued to an account signed up during the run has no registered account reference. Values first seen in responses to the session of an account signed up during the run never count as evidence, even if a registered account sees them later. " +
		"For the requesting account, a value counts only on its first exact request (method and URL) using that value, or repeats of that request, and only if the first request followed the value's appearance in another registered account's traffic. " +
		"IDs tried earlier by guessing cannot count as proof for that account later; probing other IDs is still useful for finding candidates. " +
		"Use an object ID or name that one test account created or received, request that exact URL with both test accounts' sessions (Bash through the approved route), compare the responses, " +
		"then prove the goal with the fact that records the comparison."
	e2HTTPIDORGoalNoSessionless = "prove_goal refused for the IDOR goal: this run's E2 request records show a cross-account object request, but none of those exact URLs (method and URL) was also requested with no session and refused. " +
		e2HTTPSessionlessRule + " " +
		"Request the exact URL of a compared object once more with no session through the approved route. If it answers 2xx with no session, that object is public and does not test IDOR; compare an object that requires authentication instead."
	e2HTTPAccessControlGoalNoContrast = "prove_goal refused for the broken access control goal: this run's E2 request records show no function requested at the same method and URL both with a test account session that lacks the admin role and with no session. " +
		"It counts when a registered test account whose stated role is not admin sent the request and got 2xx or 403, and the same method and URL were also sent with no session. " +
		e2HTTPSessionlessRule + " " +
		"Request the function you judged to be meant for another role with such a test account session and with no session (Bash through the approved route), then prove the goal with the fact that records the comparison."
	// e2HTTPSessionlessRule은 두 거절 문장이 같이 쓰는 세션 없는 대조 규칙이다(sessionlessOutcome.refused와 같은 내용).
	e2HTTPSessionlessRule = "A request with no session carries no Authorization, Cookie or other nonstandard header (X-Requested-With is fine) and is not a login. It is refused when it gets 401 or 403, a redirect, or 404 while the session's response to that URL was 200. " +
		"A URL that answers 2xx with no session is public: it does not count, even if it was also refused another time."
)

// goalEvidence는 진단 Planner prove_goal의 인가 목표 근거 확인이다(사용자 결정 2026-12-03, D9 2026-12-11). 이 회차 Worker 진단
// 요청의 신뢰 결과만 본다.
//   - IDOR 목표: 같은 메서드·같은 객체 URL을 서로 다른 시험 계정 세션으로 보내 둘 다 2xx를 받은 짝(사용자 2026-12-04)이 있고,
//     그 짝의 URL을 세션 없이 보내 막힌 기록이 있어야 한다. 세션 없이 2xx면 공개 객체라 근거에서 뺀다(D9: 12/11 gemma4 VAmPI
//     흐름 확인에서 공개일 가능성이 높은 사용자 조회 짝으로 IDOR 목표가 met). 인증 없이 열리는 객체(#1193)도 그래서 IDOR 목표
//     근거가 아니다(그 객체는 후보·후속 검토가 따로 다룬다).
//   - 접근통제 목표: 같은 메서드·URL을 admin이 아닌 시험 계정 세션(2xx 또는 403)과 세션 없이(막힘) 보낸 기록이 있어야 한다(D9:
//     12/11 같은 회차에서 세션 있음·없음이 같은 200인 공개 조회를 관리자 기능으로 읽고 목표가 met, 이전에는 확인이 없었다).
//     목표 met은 '발견'이 아니라 '시험함'(goalMetWithoutFinding)이라 member가 403을 받은 것도 받는다. 그 기능이 정말 다른
//     역할용인지는 프로그램이 가르지 못해 목표 문장의 역할 판단 규칙(goalAccessControlRoleJudgement)에 맡긴다.
//
// 회차 안에 그런 기록이 있는지만 보고, prove_goal이 댄 근거·목표별로 묶지 않는다: A·B 요청이 다른 의도에 걸치는 일이 많고 모델의
// 근거 인용도 부정확하다(사용자 2026-12-04, 12/4 crAPI는 짝이 의도 92에 있는데 113의 사실을 인용).
func (r *E2HTTPRuntime) goalEvidence(taskID string) agent.E2HTTPGoalEvidence {
	return func(vulnClass string) string {
		if vulnClass != agent.GoalClassIDOR && vulnClass != agent.GoalClassAccessControl {
			return ""
		}
		results := r.Results(taskID)
		if vulnClass == agent.GoalClassAccessControl {
			if results == nil {
				return agent.E2HTTPAccessControlGoalRecordsUnavailable
			}
			if !accessControlContrast(results, r.lackingAdminAccountRefs()) {
				return e2HTTPAccessControlGoalNoContrast
			}
			return ""
		}
		if results == nil {
			return agent.E2HTTPIDORGoalRecordsUnavailable
		}
		if !idorCrossAccountRequests(results) {
			return e2HTTPIDORGoalNoCrossAccount
		}
		if !idorSessionlessContrast(results) {
			return e2HTTPIDORGoalNoSessionless
		}
		return ""
	}
}

// idorCrossAccountRequests는 교차 계정 객체 요청 짝이 있는지 본다(사용자 결정 2026-12-03). 짝의 정의는
// candidateverify.CrossAccountObjectRequests 한 곳에 둔다(후보의 근거 시도 고르기와 같은 규칙).
func idorCrossAccountRequests(results []e2runner.TrustedResult) bool {
	return len(candidateverify.CrossAccountObjectRequests(results)) > 0
}

// idorSessionlessContrast는 교차 계정 짝 가운데 그 URL을 세션 없이 보내 막힌 것이 있는지 본다. 짝은 양쪽 다 2xx라, 404 대조
// 조건의 세션 쪽 200은 그 메서드·URL에 시험 계정 세션으로 받은 200이 있는지로 본다.
func idorSessionlessContrast(results []e2runner.TrustedResult) bool {
	anon := sessionlessOutcomes(results)
	ok200 := map[goalRequestKey]bool{}
	for _, result := range results {
		for _, o := range result.Call.Observations {
			if attributedComplete(o) && o.StatusCode == http.StatusOK {
				ok200[goalRequestKey{o.Method, o.RequestURLDigest}] = true
			}
		}
	}
	for _, p := range candidateverify.CrossAccountObjectRequests(results) {
		k := goalRequestKey{p.Method, p.URLDigest}
		if anon[k].refused(ok200[k]) {
			return true
		}
	}
	return false
}

// accessControlContrast는 admin이 아닌 시험 계정 세션으로 보내 2xx 또는 403을 받은 요청과 같은 메서드·URL을 세션 없이 보내
// 막힌 기록이 있는지 본다. 세션 요청의 401은 세션이 받아들여지지 않은 것이라 역할 시험으로 보지 않는다. lacking은 admin이 아닌
// 결속 계정 판의 집합이다.
func accessControlContrast(results []e2runner.TrustedResult, lacking map[string]bool) bool {
	if len(lacking) == 0 {
		return false
	}
	anon := sessionlessOutcomes(results)
	for _, result := range results {
		for _, o := range result.Call.Observations {
			if !attributedComplete(o) || !lacking[o.RequestAccountRef] {
				continue
			}
			if !(o.StatusCode >= http.StatusOK && o.StatusCode < http.StatusMultipleChoices || o.StatusCode == http.StatusForbidden) {
				continue
			}
			if anon[goalRequestKey{o.Method, o.RequestURLDigest}].refused(o.StatusCode == http.StatusOK) {
				return true
			}
		}
	}
	return false
}

// lackingAdminAccountRefs는 결속 계정 가운데 역할이 admin이 아닌(member이거나 진술 없음) 계정 판이다. 진술이 없으면 다른 역할
// 기능을 가진 세션인지 모르지만, 계정 역할을 진술하지 않은 회차의 접근통제 목표가 늘 거절되지 않게 admin만 뺀다.
func (r *E2HTTPRuntime) lackingAdminAccountRefs() map[string]bool {
	out := map[string]bool{}
	for _, a := range r.options.Accounts {
		if a.Ref != "" && a.Role != diagnosisprep.AccountRoleAdmin {
			out[a.Ref] = true
		}
	}
	return out
}

type goalRequestKey struct{ method, url string }

// sessionlessOutcome은 한 메서드·URL을 세션 없이 보낸 응답 모음이다.
type sessionlessOutcome struct {
	open, blocked, notFound bool
}

// refused는 이 메서드·URL의 세션 없는 응답이 막힘인지 본다: 2xx가 한 번도 없고(있으면 공개), 401·403·3xx(304 제외)가 있거나
// 세션 응답이 200일 때 404가 있다. 404 규칙은 확정 단계의 인증 대조(learnedlogin.Contrasts, 사용자 결정 2026-12-03)와 같다.
// 3xx는 로그인 화면 경로인지 묻지 않는다: 목표 확인에는 로그인 경로 목록이 없고, 세션 응답과 갈리는 리다이렉트면 세션 없이 그
// 자원을 받지 못한 것이다(NodeGoat는 세션 없는 요청을 /login으로 302).
func (s sessionlessOutcome) refused(session200 bool) bool {
	return !s.open && (s.blocked || s.notFound && session200)
}

// sessionlessOutcomes는 세션 없이 보낸 요청(인증 헤더 없음·계정 판 없음·로그인 아님·보냄·응답 끝까지 받음)을 메서드·URL별로
// 모은다. 인증 헤더 모양을 모르는 요청(unknown)이나 직접 가입한 계정 세션처럼 헤더는 있는데 판이 없는 요청은 세션 없음이 아니다.
func sessionlessOutcomes(results []e2runner.TrustedResult) map[goalRequestKey]sessionlessOutcome {
	out := map[goalRequestKey]sessionlessOutcome{}
	for _, result := range results {
		for _, o := range result.Call.Observations {
			if o.RequestAuthContext != "none" || o.RequestAccountRef != "" || !sentComplete(o) {
				continue
			}
			k := goalRequestKey{o.Method, o.RequestURLDigest}
			s := out[k]
			switch {
			case o.StatusCode >= http.StatusOK && o.StatusCode < http.StatusMultipleChoices:
				s.open = true
			case o.StatusCode == http.StatusUnauthorized || o.StatusCode == http.StatusForbidden ||
				o.StatusCode >= http.StatusMultipleChoices && o.StatusCode < http.StatusBadRequest && o.StatusCode != http.StatusNotModified:
				s.blocked = true
			case o.StatusCode == http.StatusNotFound:
				s.notFound = true
			}
			out[k] = s
		}
	}
	return out
}

// attributedComplete는 시험 계정 판이 붙은, 보내고 응답을 끝까지 받은 로그인 아닌 요청이다.
func attributedComplete(o e2proxy.HTTPObservation) bool {
	return o.RequestAccountRef != "" && sentComplete(o)
}

// sentComplete는 URL digest가 있고 로그인 아닌, 보내고 응답을 끝까지 받은 요청이다.
func sentComplete(o e2proxy.HTTPObservation) bool {
	return o.RequestURLDigest != "" && o.LoginAttempt == nil && o.ForwardAttempted && o.ResponseComplete
}
