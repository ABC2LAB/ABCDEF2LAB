package server

import (
	"testing"

	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
	"github.com/Autumn-27/artex/learnedlogin"
	"github.com/Autumn-27/artex/responseevidence"
)

// 첫 인증 읽기 판정(#1002 P0, G13 3·4 2026-12-04): 새 요청 없이 검증된 영수증과 그 시도의 응답 구조 근거만 본다. 학습 로그인
// 실행은 귀속을 먼저 보고, 401·403과 로그인 경로 밖 3xx는 계속, 로그인 경로 3xx는 실패 신호, 로그인 폼은 멈춤이다. 9칸 실행은
// 기존 범위 그대로다.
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
		{name: "redirect without location", obs: func(o *e2proxy.HTTPObservation) { o.StatusCode = 302 }, ev: &responseevidence.Evidence{State: responseevidence.StateComplete, MediaClass: "html"}, login: login, want: CandidateFirstReadUnconfirmed},
		{name: "redirect to login path", obs: func(o *e2proxy.HTTPObservation) { o.StatusCode, o.ResponseRedirectPath = 302, "/login" }, login: login, want: CandidateFirstReadLoginRedirect},
		{name: "redirect to prep login screen", obs: func(o *e2proxy.HTTPObservation) { o.StatusCode, o.ResponseRedirectPath = 303, "/signin" }, login: login, want: CandidateFirstReadLoginRedirect},
		{name: "redirect elsewhere is open", obs: func(o *e2proxy.HTTPObservation) { o.StatusCode, o.ResponseRedirectPath = 302, "/dashboard" }, login: login, want: ""},
		{name: "redirect to login without attribution", obs: func(o *e2proxy.HTTPObservation) {
			o.StatusCode, o.ResponseRedirectPath, o.RequestAuthContext, o.RequestAccountRef = 302, "/login", "none", ""
		}, login: login, want: CandidateFirstReadUnconfirmed},
		{name: "401 continues", obs: func(o *e2proxy.HTTPObservation) { o.StatusCode = 401 }, login: login, want: ""},
		{name: "403 continues", obs: func(o *e2proxy.HTTPObservation) { o.StatusCode = 403 }, login: login, want: ""},
		{name: "403 without attribution", obs: func(o *e2proxy.HTTPObservation) {
			o.StatusCode, o.RequestAuthContext, o.RequestAccountRef = 403, "none", ""
		}, login: login, want: CandidateFirstReadUnconfirmed},
		{name: "403 incomplete", obs: func(o *e2proxy.HTTPObservation) { o.StatusCode, o.ResponseComplete = 403, false }, login: login, want: CandidateFirstReadUnconfirmed},
		{name: "configured 302", obs: func(o *e2proxy.HTTPObservation) { o.StatusCode, o.ResponseRedirectPath = 302, "/dashboard" }, want: CandidateFirstReadUnconfirmed},
		{name: "configured 401", obs: func(o *e2proxy.HTTPObservation) { o.StatusCode = 401 }, want: CandidateFirstReadDenied},
		{name: "configured 403 before attribution", obs: func(o *e2proxy.HTTPObservation) {
			o.StatusCode, o.RequestAuthContext, o.RequestAccountRef = 403, "none", ""
		}, want: CandidateFirstReadDenied},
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
		{name: "404 html login form same as original status", obs: func(o *e2proxy.HTTPObservation) { o.StatusCode = 404 }, first: 404, login: login,
			ev: html(responseevidence.StateComplete, loginForm), want: ""},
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
			paths := []string(nil)
			if tc.login != nil {
				paths = []string{"/login", "/signin"}
			}
			if got := selectedFirstReadRefusal(trusted, account, tc.login, paths, tc.first); got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}
	// 다른 시도의 근거는 이 읽기의 근거가 아니다.
	trusted := e2runner.TrustedResult{}
	trusted.Call.Observations = []e2proxy.HTTPObservation{{Sequence: 3, AttemptRef: "attempt-1", Method: "GET", StatusCode: 200, ResponseComplete: true,
		RequestAuthContext: "cookie", RequestAccountRef: account}}
	trusted.Call.ResponseEvidence = []e2proxy.ResponseEvidence{{AttemptRef: "attempt-2", Sequence: 4, Evidence: responseevidence.Evidence{State: responseevidence.StateComplete, MediaClass: "json"}}}
	if got := selectedFirstReadRefusal(trusted, account, login, []string{"/login"}, 0); got != CandidateFirstReadUnconfirmed {
		t.Fatalf("other attempt evidence accepted: %q", got)
	}
}

// 첫 인증 읽기 거절 사유는 실행 실패 이력으로 읽힌다(이력 API가 모르는 사유로 503을 내지 않음). 확인 불가는 인증 실패
// 연속 수에 넣지 않고 연속을 끊는다(이전과 같음). 대조 전 로그인 경로 리다이렉트는 §4 login_form이라 센다. 첫 읽기 로그인
// 화면과 대조 미성립은 인증 미확인이라 세지도 끊지도 않는다. 대조 미성립은 받은 관찰 참조가 있는 단계 7 실패로만 받는다.
func TestCandidateFirstReadReasonsInHistory(t *testing.T) {
	for _, reason := range []string{CandidateFirstReadDenied, CandidateFirstReadLoginPage, CandidateFirstReadUnconfirmed, CandidateFirstReadLoginRedirect} {
		if !candidateLLMExecutionFailureReason(reason) {
			t.Fatalf("history rejects %s", reason)
		}
		want := 0
		switch reason {
		case CandidateFirstReadLoginRedirect:
			want = 2
		case CandidateFirstReadLoginPage:
			want = 1
		}
		if got := consecutiveCandidateAuthFailures([]string{reason, "candidate_auth_failed"}); got != want {
			t.Fatalf("%s streak %d want %d", reason, got, want)
		}
	}
	if candidateLLMExecutionFailureReason(CandidateAuthContrastMissing) || candidateLLMStepReasonRejected(7, "failed", CandidateAuthContrastMissing) ||
		!candidateLLMStepReasonRejected(6, "failed", CandidateAuthContrastMissing) || !candidateLLMStepReasonRejected(8, "failed", CandidateAuthContrastMissing) {
		t.Fatal("contrast missing end must be step 7 only")
	}
	if got := consecutiveCandidateAuthFailures([]string{"candidate_auth_failed", CandidateAuthContrastMissing, "candidate_auth_result_unknown", "model_evidence_checked", "candidate_auth_failed"}); got != 2 {
		t.Fatalf("contrast missing must neither count nor reset: %d", got)
	}
	if CandidateAuthFailureReason(&CandidateFirstReadError{Reason: CandidateFirstReadLoginPage}) != CandidateFirstReadLoginPage {
		t.Fatal("first read reason lost")
	}
}
