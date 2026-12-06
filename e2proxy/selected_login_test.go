package e2proxy

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
)

// selectedLoginFixture는 선택 후보 검증 실행이다: 계획 행동 규칙(/allowed GET), 승인 계획에 결속한 로그인 POST 규칙
// (/login, auth_prep)과 준비 GET 규칙(/csrf, login_prep). max는 실행 요청 예산이다.
func selectedLoginFixture(t *testing.T, max uint64, excluded ...string) (*Execution, *httptest.Server, func() []string) {
	t.Helper()
	return selectedLoginFixtureWith(t, max, true, excluded...)
}

// selectedLoginFixtureWith는 준비 GET 규칙을 둘지(prep, A단계) 고른다. 없으면 D단계(로그인 POST 규칙 하나)다.
func selectedLoginFixtureWith(t *testing.T, max uint64, prep bool, excluded ...string) (*Execution, *httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var seen []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		seen = append(seen, r.Method+" "+r.URL.RequestURI()+" "+r.Header.Get("Cookie")+" "+string(body))
		mu.Unlock()
		switch {
		case r.URL.Path == "/csrf" && r.Method == http.MethodGet:
			http.SetCookie(w, &http.Cookie{Name: "pre", Value: "prelogin-cookie", Path: "/"})
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"csrf":"synthetic-csrf-token"}`)
		case r.URL.Path == "/login" && r.Method == http.MethodPost:
			http.SetCookie(w, &http.Cookie{Name: "sid", Value: "selected-login-session", Path: "/"})
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	t.Cleanup(server.Close)
	cfg := coreConfig(t, server.URL, &coreRecorder{}, max)
	cfg.ExcludedPaths = excluded
	cfg.HeaderMode = HeaderTestAccountPassthrough
	cfg.SelectedAccountRef = strings.Repeat("a", 64)
	cfg.ResolveSentAccount = func(http.Header) string { return "" }
	cfg.SelectedSessionHeaders = func() (http.Header, bool) { return nil, false }
	cfg.Rules = append(cfg.Rules,
		Rule{Ref: "auth-login", Purpose: PurposeAuthPrep, Origin: server.URL, ConnectIP: netip.MustParseAddr("127.0.0.1"),
			PathPrefix: "/login", PathScopeRef: "auth-login-path", Methods: []string{"POST"}})
	if prep {
		cfg.Rules = append(cfg.Rules, Rule{Ref: "auth-login-prep", Purpose: PurposeLoginPrep, Origin: server.URL, ConnectIP: netip.MustParseAddr("127.0.0.1"),
			PathPrefix: "/csrf", PathScopeRef: "auth-login-prep-path", Methods: []string{"GET"}})
	}
	e, err := NewExecution(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	return e, server, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), seen...)
	}
}

func selectedLoginCall(t *testing.T, e *Execution) *Call {
	t.Helper()
	c, err := e.BeginSelectedLoginCall(t.Context(), "selected-learned-login")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = c.Close(t.Context()) })
	return c
}

// 선택 실행의 학습 로그인은 계획에 결속한 준비 GET·로그인 POST 규칙으로만 나가고, 인증 준비 귀속으로 실행 예산을 쓴다.
func TestSelectedLoginUsesPlanBoundRulesAndRunBudget(t *testing.T) {
	e, server, seen := selectedLoginFixture(t, 2)
	c := selectedLoginCall(t, e)
	prep, _ := http.NewRequest(http.MethodGet, server.URL+"/csrf", nil)
	var page string
	got, r, err := c.LearnedLogin(t.Context(), prep, PurposeLoginPrep, func(resp *http.Response, body []byte) (http.Header, error) {
		page = string(body)
		return http.Header{"Cookie": {"pre=" + resp.Cookies()[0].Value}}, nil
	})
	if err != nil || r.Reason != Complete || r.RuleRef != "auth-login-prep" || r.Program != ProgramAuthPrep || !strings.Contains(page, "synthetic-csrf-token") ||
		got.Get("Cookie") != "pre=prelogin-cookie" {
		t.Fatalf("준비 GET: %v %+v %q %v", err, r, page, got)
	}
	login, _ := http.NewRequest(http.MethodPost, server.URL+"/login", strings.NewReader(`{"csrf":"synthetic-csrf-token"}`))
	login.Header.Set("Content-Type", "application/json")
	login.Header.Set("Cookie", "pre=prelogin-cookie")
	session, r, err := c.LearnedLogin(t.Context(), login, PurposeLearnedLogin, func(resp *http.Response, _ []byte) (http.Header, error) {
		return http.Header{"Cookie": {"sid=" + resp.Cookies()[0].Value}}, nil
	})
	if err != nil || r.Reason != Complete || r.RuleRef != "auth-login" || session.Get("Cookie") != "sid=selected-login-session" {
		t.Fatalf("로그인 POST: %v %+v %v", err, r, session)
	}
	// 계획에 없는 세 번째 요청(로그인 뒤 준비 GET)은 나가지 않는다(횟수·순서 가드가 예산보다 먼저 막는다).
	again, _ := http.NewRequest(http.MethodGet, server.URL+"/csrf", nil)
	if _, r, _ := c.LearnedLogin(t.Context(), again, PurposeLoginPrep, passHeader(http.Header{})); r.Reason != PolicyDenied || r.ForwardAttempted {
		t.Fatalf("계획 밖 요청을 보냄: %+v", r)
	}
	if got := seen(); len(got) != 2 || got[1] != `POST /login pre=prelogin-cookie {"csrf":"synthetic-csrf-token"}` {
		t.Fatalf("대상이 받은 요청: %v", got)
	}
}

// 전용 호출도 계획 밖 경로·메서드·질의·제외 경로·Worker 행동 규칙으로는 보내지 않는다. 다른 목적은 쓰지 못한다.
func TestSelectedLoginRefusesOutsidePlan(t *testing.T) {
	e, server, seen := selectedLoginFixture(t, 20, "/csrf/private")
	c := selectedLoginCall(t, e)
	get := func(path string) *http.Request {
		r, _ := http.NewRequest(http.MethodGet, server.URL+path, nil)
		return r
	}
	post := func(path string) *http.Request {
		r, _ := http.NewRequest(http.MethodPost, server.URL+path, strings.NewReader("u=a"))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return r
	}
	for name, tc := range map[string]struct {
		req     *http.Request
		purpose string
	}{
		"worker rule as prep":  {get("/allowed"), PurposeLoginPrep},
		"worker rule as login": {post("/allowed"), PurposeLearnedLogin},
		"prep query":           {get("/csrf?next=/"), PurposeLoginPrep},
		"prep other path":      {get("/csrf/other"), PurposeLoginPrep},
		"login as prep":        {get("/login"), PurposeLoginPrep},
		"prep as login":        {post("/csrf"), PurposeLearnedLogin},
		"login query":          {post("/login?x=1"), PurposeLearnedLogin},
		"excluded":             {get("/csrf/private"), PurposeLoginPrep},
	} {
		if _, r, err := c.LearnedLogin(t.Context(), tc.req, tc.purpose, passHeader(http.Header{})); err == nil || r.ForwardAttempted ||
			r.Reason != PolicyDenied && r.Reason != Unsupported {
			t.Errorf("%s 보냄: %v %+v", name, err, r)
		}
	}
	if _, _, err := c.AuthPrep(t.Context(), post("/login"), passHeader(http.Header{})); !errors.Is(err, ErrConfig) {
		t.Errorf("선택 로그인 호출이 설정 로그인(auth_prep)을 보냄: %v", err)
	}
	if got := seen(); len(got) != 0 {
		t.Fatalf("계획 밖 요청이 대상에 닿음: %v", got)
	}
}

// 계획에 결속한 로그인 POST·준비 GET 경로가 운영자 제외 경로에 들면 그 요청을 보내지 않는다. 설정 시점 검사는 E③ 목적
// 규칙만 보므로 이 경로를 막는 곳은 송신 직전 제외 경로 검사 하나다(#1002 재상 리뷰).
func TestSelectedLoginRefusesExcludedPlanPaths(t *testing.T) {
	for _, excluded := range []string{"/csrf", "/login"} {
		e, server, seen := selectedLoginFixture(t, 20, excluded)
		c := selectedLoginCall(t, e)
		prep, _ := http.NewRequest(http.MethodGet, server.URL+"/csrf", nil)
		login, _ := http.NewRequest(http.MethodPost, server.URL+"/login", strings.NewReader("u=a"))
		login.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		for _, tc := range []struct {
			req     *http.Request
			purpose string
			path    string
		}{{prep, PurposeLoginPrep, "/csrf"}, {login, PurposeLearnedLogin, "/login"}} {
			_, r, err := c.LearnedLogin(t.Context(), tc.req, tc.purpose, passHeader(http.Header{}))
			if tc.path != excluded {
				continue
			}
			if err == nil || r.ForwardAttempted || r.Reason != PolicyDenied && r.Reason != Unsupported {
				t.Errorf("제외 경로 %s의 %s를 보냄: %v %+v", excluded, tc.purpose, err, r)
			}
		}
		for _, got := range seen() {
			if strings.Contains(got, " "+excluded+" ") {
				t.Fatalf("제외 경로 %s가 대상에 닿음: %v", excluded, seen())
			}
		}
	}
}

// 전용 호출·준비 GET 규칙은 선택 실행에서만 있다. 다른 호출(Worker·인증 준비·Worker refresh_session·확정 단계 다시 로그인)은
// 전용 규칙으로 학습 로그인을 보내지 못한다.
func TestSelectedLoginOnlyForSelectedRun(t *testing.T) {
	plain := coreConfig(t, "https://selected.test", &coreRecorder{}, 5)
	open, err := NewExecution(t.Context(), plain)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := open.BeginSelectedLoginCall(t.Context(), "selected-learned-login"); !errors.Is(err, ErrConfig) {
		t.Fatalf("선택 실행이 아닌데 전용 호출을 엶: %v", err)
	}
	plain.Rules = append(plain.Rules, Rule{Ref: "auth-login-prep", Purpose: PurposeLoginPrep, Origin: "https://selected.test",
		ConnectIP: netip.MustParseAddr("127.0.0.1"), PathPrefix: "/csrf", PathScopeRef: "auth-login-prep-path", Methods: []string{"GET"}})
	if _, err := NewExecution(t.Context(), plain); !errors.Is(err, ErrConfig) {
		t.Fatalf("선택 실행이 아닌 실행이 준비 GET 규칙을 받음: %v", err)
	}
	e, server, seen := selectedLoginFixture(t, 20)
	prep, _ := http.NewRequest(http.MethodGet, server.URL+"/csrf", nil)
	for _, kind := range []ProgramCallKind{ProgramAuthPrep, ProgramRefreshSession} {
		call, err := e.BeginProgramCall(t.Context(), kind, "not-selected-login")
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := call.LearnedLogin(t.Context(), prep, PurposeLoginPrep, passHeader(http.Header{})); !errors.Is(err, ErrConfig) {
			t.Errorf("%s 호출이 학습 로그인 목적을 씀: %v", kind, err)
		}
		_, _ = call.Close(t.Context())
	}
	model, err := e.BeginCall(t.Context(), "model")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := model.LearnedLogin(t.Context(), prep, PurposeLoginPrep, passHeader(http.Header{})); !errors.Is(err, ErrConfig) {
		t.Errorf("모델 호출이 학습 로그인 목적을 씀: %v", err)
	}
	_, _ = model.Close(t.Context())
	relogin, err := e.BeginE3ReloginCall(t.Context(), "e3-relogin")
	if err != nil {
		t.Fatal(err)
	}
	if _, r, err := relogin.LearnedLogin(t.Context(), prep, PurposeLoginPrep, passHeader(http.Header{})); err == nil || r.ForwardAttempted {
		t.Errorf("확정 단계 다시 로그인이 선택 실행 전용 규칙으로 보냄: %v %+v", err, r)
	}
	_, _ = relogin.Close(t.Context())
	if got := seen(); len(got) != 0 {
		t.Fatalf("대상에 닿음: %v", got)
	}
}

func TestSelectedLoginRejectsAmbiguousPurposeRules(t *testing.T) {
	for _, purpose := range []string{PurposeAuthPrep, PurposeLoginPrep} {
		t.Run(purpose, func(t *testing.T) {
			cfg := coreConfig(t, "https://selected.test", &coreRecorder{}, 5)
			cfg.HeaderMode = HeaderTestAccountPassthrough
			cfg.SelectedAccountRef = strings.Repeat("a", 64)
			cfg.ResolveSentAccount = func(http.Header) string { return "" }
			cfg.SelectedSessionHeaders = func() (http.Header, bool) { return nil, false }
			cfg.Rules = append(cfg.Rules,
				Rule{Ref: "login", Purpose: PurposeAuthPrep, Origin: "https://selected.test", ConnectIP: netip.MustParseAddr("127.0.0.1"), PathPrefix: "/login", PathScopeRef: "login-path", Methods: []string{"POST"}},
				Rule{Ref: "prep", Purpose: PurposeLoginPrep, Origin: "https://selected.test", ConnectIP: netip.MustParseAddr("127.0.0.1"), PathPrefix: "/csrf", PathScopeRef: "prep-path", Methods: []string{"GET"}})
			if _, err := NewExecution(t.Context(), cfg); err != nil {
				t.Fatalf("단일 목적 규칙 거부: %v", err)
			}
			extra := cfg.Rules[len(cfg.Rules)-1]
			extra.Purpose = purpose
			extra.Ref = "extra"
			extra.PathPrefix = "/extra"
			extra.Methods = []string{"GET"}
			if purpose == PurposeAuthPrep {
				extra.Methods = []string{"POST"}
			}
			cfg.Rules = append(cfg.Rules, extra)
			if _, err := NewExecution(t.Context(), cfg); !errors.Is(err, ErrConfig) {
				t.Fatalf("중복 목적 규칙을 받음: %v", err)
			}
		})
	}
}

// 횟수·순서 가드: 실행 하나에 선택 로그인 호출 하나, 호출 하나에 준비 GET 하나·로그인 POST 하나, 준비 규칙이 있으면 준비 GET이
// 먼저다. 정상 순서(A: GET→POST, D: POST)는 그대로 나가고, 반례는 대상에 닿지 않는다.
func TestSelectedLoginCountAndOrderGuard(t *testing.T) {
	post := func(url string) *http.Request {
		req, _ := http.NewRequest(http.MethodPost, url+"/login", strings.NewReader(`{"u":"x"}`))
		req.Header.Set("Content-Type", "application/json")
		return req
	}
	get := func(url string) *http.Request {
		req, _ := http.NewRequest(http.MethodGet, url+"/csrf", nil)
		return req
	}
	session := func(resp *http.Response, _ []byte) (http.Header, error) { return http.Header{"Cookie": {"sid=x"}}, nil }
	t.Run("second selected login call", func(t *testing.T) {
		e, _, _ := selectedLoginFixture(t, 8)
		_ = selectedLoginCall(t, e)
		if _, err := e.BeginSelectedLoginCall(t.Context(), "selected-learned-login"); !errors.Is(err, ErrConfig) {
			t.Fatalf("선택 로그인 호출을 두 번 엶: %v", err)
		}
	})
	t.Run("A post without prep", func(t *testing.T) {
		e, server, seen := selectedLoginFixture(t, 8)
		c := selectedLoginCall(t, e)
		if _, r, _ := c.LearnedLogin(t.Context(), post(server.URL), PurposeLearnedLogin, session); r.Reason != PolicyDenied || r.ForwardAttempted || len(seen()) != 0 {
			t.Fatalf("준비 GET 없이 로그인 POST: %+v %v", r, seen())
		}
	})
	t.Run("A failed prep cannot authorize post or retry", func(t *testing.T) {
		e, server, seen := selectedLoginFixture(t, 8)
		c := selectedLoginCall(t, e)
		parseFailure := func(*http.Response, []byte) (http.Header, error) { return nil, errors.New("invalid prep response") }
		if _, r, err := c.LearnedLogin(t.Context(), get(server.URL), PurposeLoginPrep, parseFailure); !errors.Is(err, ErrAuthSession) || r.Reason != Complete || !r.ForwardAttempted {
			t.Fatalf("준비 응답 파싱 실패: err=%v receipt=%+v", err, r)
		}
		if _, r, _ := c.LearnedLogin(t.Context(), post(server.URL), PurposeLearnedLogin, session); r.Reason != PolicyDenied || r.ForwardAttempted {
			t.Fatalf("실패한 준비 GET 뒤 로그인 POST: %+v", r)
		}
		if _, r, _ := c.LearnedLogin(t.Context(), get(server.URL), PurposeLoginPrep, passHeader(http.Header{})); r.Reason != PolicyDenied || r.ForwardAttempted {
			t.Fatalf("실패한 준비 GET 재전송: %+v", r)
		}
		if got := seen(); len(got) != 1 || !strings.HasPrefix(got[0], "GET /csrf") {
			t.Fatalf("대상이 받은 요청: %v", got)
		}
	})
	t.Run("A second prep and second post", func(t *testing.T) {
		e, server, seen := selectedLoginFixture(t, 8)
		c := selectedLoginCall(t, e)
		if _, r, _ := c.LearnedLogin(t.Context(), get(server.URL), PurposeLoginPrep, passHeader(http.Header{})); r.Reason != Complete {
			t.Fatalf("준비 GET: %+v", r)
		}
		if _, r, _ := c.LearnedLogin(t.Context(), get(server.URL), PurposeLoginPrep, passHeader(http.Header{})); r.Reason != PolicyDenied || r.ForwardAttempted {
			t.Fatalf("준비 GET 두 번: %+v", r)
		}
		if _, r, _ := c.LearnedLogin(t.Context(), post(server.URL), PurposeLearnedLogin, session); r.Reason != Complete {
			t.Fatalf("로그인 POST: %+v", r)
		}
		if _, r, _ := c.LearnedLogin(t.Context(), post(server.URL), PurposeLearnedLogin, session); r.Reason != PolicyDenied || r.ForwardAttempted {
			t.Fatalf("로그인 POST 두 번: %+v", r)
		}
		if got := seen(); len(got) != 2 || !strings.HasPrefix(got[0], "GET /csrf") || !strings.HasPrefix(got[1], "POST /login") {
			t.Fatalf("대상이 받은 요청: %v", got)
		}
	})
	t.Run("D single post", func(t *testing.T) {
		e, server, seen := selectedLoginFixtureWith(t, 8, false)
		c := selectedLoginCall(t, e)
		if _, r, _ := c.LearnedLogin(t.Context(), post(server.URL), PurposeLearnedLogin, session); r.Reason != Complete {
			t.Fatalf("D단계 로그인 POST: %+v", r)
		}
		if _, r, _ := c.LearnedLogin(t.Context(), post(server.URL), PurposeLearnedLogin, session); r.Reason != PolicyDenied || r.ForwardAttempted {
			t.Fatalf("D단계 로그인 POST 두 번: %+v", r)
		}
		if got := seen(); len(got) != 1 {
			t.Fatalf("대상이 받은 요청: %v", got)
		}
	})
	t.Run("budget exhausted before post", func(t *testing.T) {
		e, server, seen := selectedLoginFixture(t, 1)
		c := selectedLoginCall(t, e)
		if _, r, _ := c.LearnedLogin(t.Context(), get(server.URL), PurposeLoginPrep, passHeader(http.Header{})); r.Reason != Complete {
			t.Fatalf("준비 GET: %+v", r)
		}
		if _, r, _ := c.LearnedLogin(t.Context(), post(server.URL), PurposeLearnedLogin, session); r.Reason != BudgetExhausted || r.ForwardAttempted || len(seen()) != 1 {
			t.Fatalf("예산을 넘겨 로그인 POST: %+v %v", r, seen())
		}
	})
}
