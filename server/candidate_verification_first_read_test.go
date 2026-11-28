package server

import (
	"testing"

	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
	"github.com/Autumn-27/artex/learnedlogin"
	"github.com/Autumn-27/artex/responseevidence"
)

// 첫 인증 읽기 판정(#1002 P0): 새 요청 없이 검증된 영수증과 그 시도의 응답 구조 근거만 본다. 로그인 화면 복귀(학습 방법의
// 로그인 폼)·리다이렉트·근거 생략은 인증 성공으로 보지 않고, 비밀번호 변경 폼만 있는 인증 페이지는 성공으로 둔다.
func TestSelectedFirstReadRefusal(t *testing.T) {
	const account = "1111111111111111111111111111111111111111111111111111111111111111"
	login := &learnedlogin.Method{Method: "POST", Path: "/login", Format: learnedlogin.FormatForm, IdentifierField: "email", PasswordField: "password"}
	html := func(state responseevidence.State, forms ...responseevidence.HTMLForm) *responseevidence.Evidence {
		return &responseevidence.Evidence{State: state, MediaClass: "html", StatusCode: 200, HTML: &responseevidence.HTMLStructure{Forms: forms}}
	}
	loginForm := responseevidence.HTMLForm{Method: "post", Action: "/login", Inputs: []responseevidence.HTMLInput{{Name: "email", Type: "email"}, {Name: "password", Type: "password"}}}
	samePathLogin := responseevidence.HTMLForm{Method: "post", Action: "same_path", Inputs: []responseevidence.HTMLInput{{Name: "email", Type: "text"}, {Name: "password", Type: "password"}}}
	passwordChange := responseevidence.HTMLForm{Method: "post", Action: "/account/password",
		Inputs: []responseevidence.HTMLInput{{Name: "current", Type: "password"}, {Name: "password", Type: "password"}, {Name: "_csrf", Type: "hidden"}}}
	for _, tc := range []struct {
		name  string
		obs   func(*e2proxy.HTTPObservation)
		ev    *responseevidence.Evidence
		login *learnedlogin.Method
		want  string
		// first는 계획의 first_read_status(원본 인증 관찰 상태, 0이면 없음)다.
		first  int
		noEvid bool
	}{
		{name: "authenticated json", ev: &responseevidence.Evidence{State: responseevidence.StateComplete, MediaClass: "json", StatusCode: 200}, login: login, want: ""},
		{name: "authenticated html with password change form", ev: html(responseevidence.StateComplete, passwordChange), login: login, want: ""},
		{name: "200 login page form to login path", ev: html(responseevidence.StateComplete, loginForm), login: login, want: CandidateFirstReadLoginPage},
		{name: "200 login page same path identifier and password", ev: html(responseevidence.StateComplete, samePathLogin), login: login, want: CandidateFirstReadLoginPage},
		{name: "login page with anonymous session cookie", obs: func(o *e2proxy.HTTPObservation) { o.RequestAuthContext = "cookie" },
			ev: func() *responseevidence.Evidence {
				e := html(responseevidence.StateComplete, loginForm)
				e.Headers = &responseevidence.HeaderStructure{Cookies: &responseevidence.Cookies{Count: 1}}
				return e
			}(), login: login, want: CandidateFirstReadLoginPage},
		{name: "absolute action to login path", ev: html(responseevidence.StateComplete, responseevidence.HTMLForm{Method: "POST", Action: "absolute:/login"}), login: login, want: CandidateFirstReadLoginPage},
		{name: "inputs omitted", ev: html(responseevidence.StateComplete, responseevidence.HTMLForm{Method: "post", Action: "/search", InputsOmitted: 3}), login: login, want: CandidateFirstReadUnconfirmed},
		{name: "configured login inputs omitted", ev: html(responseevidence.StateComplete, responseevidence.HTMLForm{Method: "post", Action: "/search", InputsOmitted: 3}), want: CandidateFirstReadUnconfirmed},
		{name: "forms omitted", ev: func() *responseevidence.Evidence {
			e := html(responseevidence.StateComplete)
			e.HTML.FormsOmitted = 2
			return e
		}(), login: login, want: CandidateFirstReadUnconfirmed},
		{name: "html truncated", ev: html(responseevidence.StateTruncated, passwordChange), login: login, want: CandidateFirstReadUnconfirmed},
		{name: "html limited", ev: html(responseevidence.StateLimited), login: login, want: CandidateFirstReadUnconfirmed},
		{name: "json limited", ev: &responseevidence.Evidence{State: responseevidence.StateLimited, MediaClass: "json"}, login: login, want: CandidateFirstReadUnconfirmed},
		{name: "json truncated", ev: &responseevidence.Evidence{State: responseevidence.StateTruncated, MediaClass: "json"}, login: login, want: CandidateFirstReadUnconfirmed},
		{name: "unsupported media", ev: &responseevidence.Evidence{State: responseevidence.StateUnsupportedMedia, MediaClass: "other"}, login: login, want: CandidateFirstReadUnconfirmed},
		{name: "evidence missing", noEvid: true, login: login, want: CandidateFirstReadUnconfirmed},
		{name: "evidence not recorded", ev: &responseevidence.Evidence{State: responseevidence.StateNotRecorded, MediaClass: "json"}, login: login, want: CandidateFirstReadUnconfirmed},
		{name: "redirect", obs: func(o *e2proxy.HTTPObservation) { o.StatusCode = 302 }, ev: &responseevidence.Evidence{State: responseevidence.StateComplete, MediaClass: "html"}, login: login, want: CandidateFirstReadUnconfirmed},
		{name: "401", obs: func(o *e2proxy.HTTPObservation) { o.StatusCode = 401 }, login: login, want: CandidateFirstReadDenied},
		{name: "403", obs: func(o *e2proxy.HTTPObservation) { o.StatusCode = 403 }, login: login, want: CandidateFirstReadDenied},
		{name: "response incomplete", obs: func(o *e2proxy.HTTPObservation) { o.ResponseComplete = false }, login: login, want: CandidateFirstReadUnconfirmed},
		{name: "session not sent", obs: func(o *e2proxy.HTTPObservation) { o.RequestAuthContext, o.RequestAccountRef = "none", "" }, login: login, want: CandidateFirstReadUnconfirmed},
		{name: "unknown auth header", obs: func(o *e2proxy.HTTPObservation) { o.RequestAuthContext = "unknown" }, login: login, want: CandidateFirstReadUnconfirmed},
		{name: "other account session", obs: func(o *e2proxy.HTTPObservation) {
			o.RequestAccountRef = "2222222222222222222222222222222222222222222222222222222222222222"
		}, login: login, want: CandidateFirstReadUnconfirmed},
		{name: "head request without body evidence", obs: func(o *e2proxy.HTTPObservation) { o.Method = "HEAD" }, noEvid: true, login: login, want: CandidateFirstReadUnconfirmed},
		{name: "configured login has no learned form", ev: html(responseevidence.StateComplete, loginForm), want: ""},
		{name: "configured login head request", obs: func(o *e2proxy.HTTPObservation) { o.Method = "HEAD" }, noEvid: true, want: ""},
		{name: "404 without original status", obs: func(o *e2proxy.HTTPObservation) { o.StatusCode = 404 }, login: login, want: CandidateFirstReadUnconfirmed},
		{name: "500 differs from authenticated original 200", obs: func(o *e2proxy.HTTPObservation) { o.StatusCode = 500 }, first: 200, login: login,
			want: CandidateFirstReadUnconfirmed},
		{name: "500 same as authenticated original (error disclosure)", obs: func(o *e2proxy.HTTPObservation) { o.StatusCode = 500 }, first: 500, login: login,
			ev: &responseevidence.Evidence{State: responseevidence.StateComplete, MediaClass: "json", StatusCode: 500}, want: ""},
		{name: "json validation error same as original", obs: func(o *e2proxy.HTTPObservation) { o.StatusCode = 400 }, first: 400, login: login,
			ev: &responseevidence.Evidence{State: responseevidence.StateComplete, MediaClass: "json", StatusCode: 400}, want: ""},
		{name: "404 html login page same as original status", obs: func(o *e2proxy.HTTPObservation) { o.StatusCode = 404 }, first: 404, login: login,
			ev: html(responseevidence.StateComplete, loginForm), want: CandidateFirstReadLoginPage},
		{name: "200 when original was 500", first: 500, login: login, want: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := e2proxy.HTTPObservation{Sequence: 3, AttemptRef: "attempt-1", Method: "GET", StatusCode: 200, ResponseComplete: true,
				RequestAuthContext: "cookie", RequestAccountRef: account}
			if tc.obs != nil {
				tc.obs(&o)
			}
			trusted := e2runner.TrustedResult{}
			trusted.Call.Observations = []e2proxy.HTTPObservation{o}
			ev := tc.ev
			if ev == nil && !tc.noEvid {
				ev = &responseevidence.Evidence{State: responseevidence.StateComplete, MediaClass: "json"}
			}
			if ev != nil {
				trusted.Call.ResponseEvidence = []e2proxy.ResponseEvidence{{AttemptRef: "attempt-1", Sequence: 3, Evidence: *ev}}
			}
			if got := selectedFirstReadRefusal(trusted, account, tc.login, tc.first); got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}
	// 다른 시도의 근거는 이 읽기의 근거가 아니다.
	trusted := e2runner.TrustedResult{}
	trusted.Call.Observations = []e2proxy.HTTPObservation{{Sequence: 3, AttemptRef: "attempt-1", Method: "GET", StatusCode: 200, ResponseComplete: true,
		RequestAuthContext: "cookie", RequestAccountRef: account}}
	trusted.Call.ResponseEvidence = []e2proxy.ResponseEvidence{{AttemptRef: "attempt-2", Sequence: 4, Evidence: responseevidence.Evidence{State: responseevidence.StateComplete, MediaClass: "json"}}}
	if got := selectedFirstReadRefusal(trusted, account, login, 0); got != CandidateFirstReadUnconfirmed {
		t.Fatalf("other attempt evidence accepted: %q", got)
	}
}

// 첫 인증 읽기 거절 사유는 실행 실패 이력으로 읽힌다(이력 API가 모르는 사유로 503을 내지 않음). 인증 실패 연속 수에는
// 넣지 않는다(로그인 자체는 성공했음).
func TestCandidateFirstReadReasonsInHistory(t *testing.T) {
	for _, reason := range []string{CandidateFirstReadDenied, CandidateFirstReadLoginPage, CandidateFirstReadUnconfirmed} {
		if !candidateLLMExecutionFailureReason(reason) {
			t.Fatalf("history rejects %s", reason)
		}
		if consecutiveCandidateAuthFailures([]string{reason, "candidate_auth_failed"}) != 0 {
			t.Fatalf("%s counted as login failure", reason)
		}
	}
	if CandidateAuthFailureReason(&CandidateFirstReadError{Reason: CandidateFirstReadLoginPage}) != CandidateFirstReadLoginPage {
		t.Fatal("first read reason lost")
	}
}
