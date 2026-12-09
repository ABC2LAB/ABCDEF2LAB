package server

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/Autumn-27/artex/loginattempt"
)

// 진단 요청의 계정 귀속(#1055 재상 리뷰 P3): 선택 후보 검증의 계획·근거 대조가 이 값(request_account_ref)을 그대로 쓴다.
// 성공 세션 A와 미확인 세션 B를 함께 실은 요청, 미확인 세션만 실은 요청은 귀속하지 않고 보호 세션 저장소 대조로도 넘어가지 않는다.
func TestResolveSentAccountRefRefusesMixedAndUnconfirmedSessions(t *testing.T) {
	run := "synthetic-run"
	origin, _ := url.Parse("http://target.test:4000")
	tracker, err := loginattempt.New(loginattempt.Config{RunRef: run, Stage: loginattempt.StageDiagnosis, Origin: origin,
		Accounts:               []loginattempt.Account{{Label: "tester-a", Username: "user-a", Password: "alpha-pass-1"}, {Label: "tester-b", Username: "user-b", Password: "bravo-pass-2"}},
		MaxConsecutiveFailures: 3, MaxContrastProbes: 3, TokenMinBytes: 16})
	if err != nil {
		t.Fatal(err)
	}
	get := func(path string, kv ...string) loginattempt.Request {
		h := http.Header{}
		for i := 0; i+1 < len(kv); i += 2 {
			h.Set(kv[i], kv[i+1])
		}
		return loginattempt.Request{Method: "GET", Path: path, Header: h}
	}
	// A: 쿠키 세션으로 로그인하고, 세션 없는 /dashboard 302와 세션 있는 /dashboard 200으로 대조가 선다.
	tracker.Observe(get("/dashboard"), loginattempt.Response{Status: 302, Header: http.Header{"Location": {"/login"}}})
	loginA := loginattempt.Request{Method: "POST", Path: "/login", ContentType: "application/x-www-form-urlencoded",
		Body: []byte("username=user-a&password=alpha-pass-1"), Header: http.Header{}}
	plan := tracker.Prepare(loginA, true)
	tracker.Complete(plan, "1", loginA, loginattempt.Response{Status: 302, Header: http.Header{"Location": {"/dashboard"}, "Set-Cookie": {"sid=session-a-0001; Path=/"}}})
	tracker.Observe(get("/dashboard", "Cookie", "sid=session-a-0001"), loginattempt.Response{Status: 200, Header: http.Header{"Content-Type": {"text/html"}}, Body: []byte("<p>a</p>")})
	// B: 토큰 로그인 응답만 있고 대조 전이라 미확인이다.
	tokenB := "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1c2VyLWIifQ.c2lnbmF0dXJlLWI"
	loginB := loginattempt.Request{Method: "POST", Path: "/api/login", ContentType: "application/json",
		Body: []byte(`{"username":"user-b","password":"bravo-pass-2"}`), Header: http.Header{}}
	plan = tracker.Prepare(loginB, true)
	tracker.Complete(plan, "2", loginB, loginattempt.Response{Status: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: []byte(`{"token":"` + tokenB + `"}`)})
	if got := tracker.AccountOf(http.Header{"Cookie": {"sid=session-a-0001"}}); got != "tester-a" {
		t.Fatalf("A 대조가 서지 않음: %q", got)
	}
	// 저장소에는 B 세션이 그대로 있어, 판정기를 건너뛰면 B로 귀속된다.
	store := newE2HTTPSessionStore(E2HTTPSessions{"tester-b": {"Authorization": {"Bearer " + tokenB}}}, run, nil)
	if label, ok := store.matchSentAccount(http.Header{"Authorization": {"Bearer " + tokenB}}, ""); !ok || label != "tester-b" {
		t.Fatalf("저장소가 B 세션을 대조하지 못함(시험 전제): %q %t", label, ok)
	}
	refs := map[string]string{"tester-a": "ref-a", "tester-b": "ref-b"}
	for name, tc := range map[string]struct {
		sent http.Header
		want string
	}{
		"confirmed a":                 {http.Header{"Cookie": {"sid=session-a-0001"}}, "ref-a"},
		"confirmed a + unconfirmed b": {http.Header{"Cookie": {"sid=session-a-0001"}, "Authorization": {"Bearer " + tokenB}}, ""},
		"unconfirmed b only":          {http.Header{"Authorization": {"Bearer " + tokenB}}, ""},
		"no account session":          {http.Header{"Cookie": {"theme=dark"}}, ""},
	} {
		if got := resolveSentAccountRef(tracker, store, "", refs, tc.sent); got != tc.want {
			t.Fatalf("%s: %q want %q", name, got, tc.want)
		}
	}
	// 판정기가 없는 회차(프로그램 로그인 결속)는 저장소 대조로 정한다.
	if got := resolveSentAccountRef(nil, store, "", refs, http.Header{"Authorization": {"Bearer " + tokenB}}); got != "ref-b" {
		t.Fatalf("판정기 없는 회차의 저장소 대조: %q", got)
	}
}

// 미확인 로그인 세션을 실은 요청의 늦은 귀속(사용자 2026-12-09, M3): 같은 토큰의 로그인 성공이 뒤에 대조로 확인되어야만 그 계정이
// 된다. 그 세션으로 받은 5xx나 세션 없이도 열리는 공개 응답만으로는 확인되지 않고, 확인 전까지 pendingSentSession이 손잡이를
// 주며 그 손잡이는 기다림이다. 두 계정 세션이 섞인 요청은 기다리지 않는다. outcome이 바뀌면 Changed 채널이 닫힌다. 확인 전에 받은
// 손잡이는 헤더 원문 없이(digest만) 확인 뒤 그 계정을 준다.
func TestPendingSentAccountRefWaitsForContrast(t *testing.T) {
	origin, _ := url.Parse("http://target.test:4000")
	tracker, err := loginattempt.New(loginattempt.Config{RunRef: "synthetic-run", Stage: loginattempt.StageDiagnosis, Origin: origin,
		Accounts:               []loginattempt.Account{{Label: "tester-a", Username: "user-a", Password: "alpha-pass-1"}, {Label: "tester-b", Username: "user-b", Password: "bravo-pass-2"}},
		MaxConsecutiveFailures: 3, MaxContrastProbes: 0, TokenMinBytes: 16})
	if err != nil {
		t.Fatal(err)
	}
	refs := map[string]string{"tester-a": "ref-a", "tester-b": "ref-b"}
	login := func(user, password, token, ref string) {
		req := loginattempt.Request{Method: "POST", Path: "/api/login", ContentType: "application/json",
			Body: []byte(`{"username":"` + user + `","password":"` + password + `"}`), Header: http.Header{}}
		plan := tracker.Prepare(req, true)
		tracker.Complete(plan, ref, req, loginattempt.Response{Status: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: []byte(`{"token":"` + token + `"}`)})
	}
	observe := func(path, token string, status int) {
		h := http.Header{}
		if token != "" {
			h.Set("Authorization", "Bearer "+token)
		}
		tracker.Observe(loginattempt.Request{Method: "GET", Path: path, Header: h},
			loginattempt.Response{Status: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: []byte(`{"ok":true}`)})
	}
	tokenA := "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1c2VyLWEifQ.c2lnbmF0dXJlLWE"
	tokenB := "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1c2VyLWIifQ.c2lnbmF0dXJlLWI"
	sentA := http.Header{"Authorization": {"Bearer " + tokenA}}
	sentB := http.Header{"Authorization": {"Bearer " + tokenB}}
	login("user-a", "alpha-pass-1", tokenA, "1")
	login("user-b", "bravo-pass-2", tokenB, "2")
	check := func(step string, sent http.Header, pending bool, want string) {
		t.Helper()
		handle := pendingSentSession(tracker, refs, sent)
		if got := handle != nil; got != pending {
			t.Fatalf("%s: pending=%t want %t", step, got, pending)
		}
		if handle != nil {
			if ref, waiting := handle.Resolve(); ref != "" || !waiting {
				t.Fatalf("%s: 손잡이 %q %t", step, ref, waiting)
			}
		}
		if got := resolveSentAccountRef(tracker, nil, "", refs, sent); got != want {
			t.Fatalf("%s: ref=%q want %q", step, got, want)
		}
	}
	check("unconfirmed a", sentA, true, "")
	handleA, handleB := pendingSentSession(tracker, refs, sentA), pendingSentSession(tracker, refs, sentB)
	check("mixed a+b", http.Header{"Authorization": {"Bearer " + tokenA}, "Cookie": {"x=" + tokenB}}, false, "")
	check("no session", http.Header{}, false, "")
	if pendingSentSession(nil, refs, sentA) != nil {
		t.Fatal("판정기 없는 회차에서 기다림")
	}
	changed := tracker.Changed()
	// 5xx와 세션 없이도 열리는 공개 응답은 대조가 아니다.
	observe("/api/broken", tokenA, http.StatusInternalServerError)
	observe("/api/public", "", http.StatusOK)
	observe("/api/public", tokenA, http.StatusOK)
	check("a after 5xx and public", sentA, true, "")
	select {
	case <-changed:
		t.Fatal("outcome이 안 바뀌었는데 Changed가 닫힘")
	default:
	}
	// 세션 없는 /api/me 401과 A 토큰의 /api/me 200이 대조를 세운다.
	observe("/api/me", "", http.StatusUnauthorized)
	observe("/api/me", tokenA, http.StatusOK)
	select {
	case <-changed:
	default:
		t.Fatal("A 로그인 성공에 Changed가 닫히지 않음")
	}
	check("confirmed a", sentA, false, "ref-a")
	check("b still unconfirmed", sentB, true, "")
	if ref, waiting := handleA.Resolve(); ref != "ref-a" || waiting {
		t.Fatalf("확인 전 손잡이가 확인 뒤 A를 못 줌: %q %t", ref, waiting)
	}
	if ref, waiting := handleB.Resolve(); ref != "" || !waiting {
		t.Fatalf("B 손잡이: %q %t", ref, waiting)
	}
}
