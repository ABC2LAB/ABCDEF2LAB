package server

import (
	"testing"

	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
	"github.com/Autumn-27/artex/responseevidence"
)

// 학습 로그인 실행의 인증 대조(G13 3·4, 2026-12-04): 모델 로그인 계약 §4 authenticated_contrast만 성공이다. 세션 응답이
// 열림인 GET URL에만 대조 요청을 URL마다 하나, 서로 다른 GET URL 수(최대 3)까지 보내고, 대조가 서면 더 보내지 않는다.
func TestSelectedContrastStep(t *testing.T) {
	const account = "1111111111111111111111111111111111111111111111111111111111111111"
	loginPaths := []string{"/login"}
	session := func(status int, redirect string, ev *responseevidence.Evidence) e2runner.TrustedResult {
		o := e2proxy.HTTPObservation{Sequence: 1, AttemptRef: "a", Method: "GET", StatusCode: status, ResponseComplete: true,
			RequestAuthContext: "cookie", RequestAccountRef: account, ResponseRedirectPath: redirect}
		trusted := e2runner.TrustedResult{}
		trusted.Call.Observations = []e2proxy.HTTPObservation{o}
		if ev != nil {
			trusted.Call.ResponseEvidence = []e2proxy.ResponseEvidence{{AttemptRef: "a", Sequence: 1, Evidence: *ev}}
		}
		return trusted
	}
	jsonOK := &responseevidence.Evidence{State: responseevidence.StateComplete, MediaClass: "json"}
	passwordPage := &responseevidence.Evidence{State: responseevidence.StateComplete, MediaClass: "html", HTML: &responseevidence.HTMLStructure{
		Forms: []responseevidence.HTMLForm{{Method: "post", Action: "/account/password", Inputs: []responseevidence.HTMLInput{{Name: "p", Type: "password"}}}}}}
	get := func(path string) CandidateLLMPlanAction {
		return CandidateLLMPlanAction{Method: "GET", ExactPath: path}
	}
	blocked := selectedAnonResponse{sent: true, status: 401, blocked: true}
	public := selectedAnonResponse{sent: true, status: 200}

	for _, tc := range []struct {
		name     string
		actions  []CandidateLLMPlanAction
		sessions []e2runner.TrustedResult
		anon     []selectedAnonResponse
		want     CandidateAuthCheck
	}{
		{name: "open json then anonymous 401", actions: []CandidateLLMPlanAction{get("/api/me")}, sessions: []e2runner.TrustedResult{session(200, "", jsonOK)},
			anon: []selectedAnonResponse{blocked}, want: CandidateAuthCheck{Contrast: true, ContrastRequests: 1}},
		{name: "anonymous 404 with session 200", actions: []CandidateLLMPlanAction{get("/api/dashboard")}, sessions: []e2runner.TrustedResult{session(200, "", jsonOK)},
			anon: []selectedAnonResponse{{sent: true, status: 404}}, want: CandidateAuthCheck{Contrast: true, ContrastRequests: 1}},
		{name: "anonymous 404 with session redirect is not contrast", actions: []CandidateLLMPlanAction{get("/")}, sessions: []e2runner.TrustedResult{session(302, "/home", nil)},
			anon: []selectedAnonResponse{{sent: true, status: 404}}, want: CandidateAuthCheck{ContrastRequests: 1}},
		{name: "public page then second url blocked", actions: []CandidateLLMPlanAction{get("/"), get("/orders")},
			sessions: []e2runner.TrustedResult{session(200, "", jsonOK), session(302, "/dashboard", nil)},
			anon:     []selectedAnonResponse{public, blocked}, want: CandidateAuthCheck{Contrast: true, ContrastRequests: 2}},
		{name: "session 403 sends no contrast", actions: []CandidateLLMPlanAction{get("/admin")}, sessions: []e2runner.TrustedResult{session(403, "", nil)},
			want: CandidateAuthCheck{}},
		{name: "session password page is not open", actions: []CandidateLLMPlanAction{get("/account")}, sessions: []e2runner.TrustedResult{session(200, "", passwordPage)},
			want: CandidateAuthCheck{}},
		{name: "session limited evidence is not open", actions: []CandidateLLMPlanAction{get("/big")},
			sessions: []e2runner.TrustedResult{session(200, "", &responseevidence.Evidence{State: responseevidence.StateLimited, MediaClass: "html"})},
			want:     CandidateAuthCheck{}},
		{name: "unknown redirect is not open", actions: []CandidateLLMPlanAction{get("/sso")}, sessions: []e2runner.TrustedResult{session(302, "", nil)},
			want: CandidateAuthCheck{}},
		{name: "same url once", actions: []CandidateLLMPlanAction{get("/a"), get("/a")},
			sessions: []e2runner.TrustedResult{session(200, "", jsonOK), session(200, "", jsonOK)},
			anon:     []selectedAnonResponse{public}, want: CandidateAuthCheck{ContrastRequests: 1}},
		{name: "failed contrast is not retried", actions: []CandidateLLMPlanAction{get("/a"), get("/a")},
			sessions: []e2runner.TrustedResult{session(200, "", jsonOK), session(200, "", jsonOK)},
			anon:     []selectedAnonResponse{{}}, want: CandidateAuthCheck{ContrastRequests: 1}},
		{name: "stop after contrast and session ended on same url", actions: []CandidateLLMPlanAction{get("/a"), get("/b"), get("/a")},
			sessions: []e2runner.TrustedResult{session(200, "", jsonOK), session(200, "", jsonOK), session(302, "/login", nil)},
			anon:     []selectedAnonResponse{blocked}, want: CandidateAuthCheck{Contrast: true, ContrastRequests: 1, SessionEnded: true}},
		{name: "other url blocked after contrast is not session end", actions: []CandidateLLMPlanAction{get("/a"), get("/b")},
			sessions: []e2runner.TrustedResult{session(200, "", jsonOK), session(401, "", nil)},
			anon:     []selectedAnonResponse{blocked}, want: CandidateAuthCheck{Contrast: true, ContrastRequests: 1}},
		{name: "head is never contrasted", actions: []CandidateLLMPlanAction{{Method: "HEAD", ExactPath: "/a"}}, sessions: []e2runner.TrustedResult{session(200, "", jsonOK)},
			want: CandidateAuthCheck{}},
		{name: "other account session is not open", actions: []CandidateLLMPlanAction{get("/a")}, sessions: []e2runner.TrustedResult{func() e2runner.TrustedResult {
			r := session(200, "", jsonOK)
			r.Call.Observations[0].RequestAccountRef = "2222222222222222222222222222222222222222222222222222222222222222"
			return r
		}()}, want: CandidateAuthCheck{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sent := 0
			c := newSelectedContrast(tc.actions, loginPaths, func(CandidateLLMPlanAction) selectedAnonResponse {
				if sent >= len(tc.anon) {
					t.Fatal("unexpected contrast request")
				}
				sent++
				return tc.anon[sent-1]
			})
			for i, action := range tc.actions {
				c.step(action, tc.sessions[i], account)
			}
			if c.check != tc.want || sent != len(tc.anon) {
				t.Fatalf("check %+v sent %d, want %+v sent %d", c.check, sent, tc.want, len(tc.anon))
			}
		})
	}
}

// 대조 요청 상한은 서로 다른 GET URL(질의 값 포함) 수, 최대 3이다. HEAD는 세지 않는다. 계획 총상한은 행동 + 준비 + 대조다.
func TestCandidateContrastRequests(t *testing.T) {
	get := func(path string, query map[string]string) CandidateLLMPlanAction {
		return CandidateLLMPlanAction{Method: "GET", ExactPath: path, Query: query}
	}
	for _, tc := range []struct {
		actions []CandidateLLMPlanAction
		want    int
	}{
		{[]CandidateLLMPlanAction{get("/a", nil)}, 1},
		{[]CandidateLLMPlanAction{get("/a", nil), get("/a", nil)}, 1},
		{[]CandidateLLMPlanAction{get("/a", map[string]string{"id": "1"}), get("/a", map[string]string{"id": "2"})}, 2},
		{[]CandidateLLMPlanAction{get("/a", nil), {Method: "HEAD", ExactPath: "/b"}}, 1},
		{[]CandidateLLMPlanAction{get("/a", nil), get("/b", nil), get("/c", nil)}, 3},
		{[]CandidateLLMPlanAction{{Method: "HEAD", ExactPath: "/b"}}, 0},
	} {
		if got := CandidateContrastRequests(tc.actions); got != tc.want {
			t.Fatalf("%v: got %d want %d", tc.actions, got, tc.want)
		}
	}
	plan := CandidateLLMPlan{Actions: []CandidateLLMPlanAction{get("/a", nil), get("/b", nil)},
		AuthPreparation: &CandidateLLMAuthPreparation{Kind: CandidateAuthLearnedV2, Requests: 2, ContrastRequests: 2}}
	if got := CandidateLLMPlanRequests(plan); got != 6 {
		t.Fatalf("plan requests %d", got)
	}
	plan.AuthPreparation = &CandidateLLMAuthPreparation{Method: "POST", ExactPath: "/login"}
	if got := CandidateLLMPlanRequests(plan); got != 3 {
		t.Fatalf("configured plan requests %d", got)
	}
}
