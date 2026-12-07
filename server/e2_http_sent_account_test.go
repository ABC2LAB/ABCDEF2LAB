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
		if got := resolveSentAccountRef(tracker, store, "", refs, tc.sent, false); got != tc.want {
			t.Fatalf("%s: %q want %q", name, got, tc.want)
		}
	}
	// 판정기가 없는 회차(프로그램 로그인 결속)는 저장소 대조로 정한다.
	if got := resolveSentAccountRef(nil, store, "", refs, http.Header{"Authorization": {"Bearer " + tokenB}}, false); got != "ref-b" {
		t.Fatalf("판정기 없는 회차의 저장소 대조: %q", got)
	}
}

// 토큰 접두 표기만 다른 다시 로그인 세션(#1154): 응답을 받았고 대상이 자격을 거부하지 않은 요청의 관찰 귀속(accepted)에서만 그
// 계정이다. 보내기 전 검사·거부된 응답(accepted 아님)은 지금처럼 귀속하지 않는다. 앞선 성공이 없는 계정의 미확인 세션은 accepted여도
// 귀속하지 않는다.
func TestResolveSentAccountRefTokenNotationNeedsAcceptedResponse(t *testing.T) {
	origin, _ := url.Parse("http://target.test:4000")
	tracker, err := loginattempt.New(loginattempt.Config{RunRef: "synthetic-run", Stage: loginattempt.StageDiagnosis, Origin: origin,
		Accounts:               []loginattempt.Account{{Label: "tester-a", Username: "user-a", Password: "alpha-pass-1"}, {Label: "tester-b", Username: "user-b", Password: "bravo-pass-2"}},
		MaxConsecutiveFailures: 3, MaxContrastProbes: 3, TokenMinBytes: 16})
	if err != nil {
		t.Fatal(err)
	}
	token := func(n string) string { return "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1c2VyLWEifQ." + n + "c2lnbmF0dXJl" }
	login := func(ref, user, pass, tok string) {
		req := loginattempt.Request{Method: "POST", Path: "/api/login", ContentType: "application/json",
			Body: []byte(`{"username":"` + user + `","password":"` + pass + `"}`), Header: http.Header{}}
		plan := tracker.Prepare(req, true)
		tracker.Complete(plan, ref, req, loginattempt.Response{Status: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: []byte(`{"token":"` + tok + `"}`)})
	}
	me := func(auth string) loginattempt.Request {
		h := http.Header{}
		if auth != "" {
			h.Set("Authorization", auth)
		}
		return loginattempt.Request{Method: "GET", Path: "/api/me", Header: h}
	}
	// A: 접두 없는 표기로 대조가 선 뒤 다시 로그인한다(새 토큰은 미확인). B: 처음 로그인만 했다(미확인, 앞선 성공 없음).
	tracker.Observe(me(""), loginattempt.Response{Status: 401, Header: http.Header{}})
	login("1", "user-a", "alpha-pass-1", token("one"))
	tracker.Observe(me(token("one")), loginattempt.Response{Status: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: []byte(`{}`)})
	login("2", "user-a", "alpha-pass-1", token("two"))
	login("3", "user-b", "bravo-pass-2", token("bee"))
	refs := map[string]string{"tester-a": "ref-a", "tester-b": "ref-b"}
	for name, tc := range map[string]struct {
		sent           http.Header
		sentRef, okRef string // 응답 근거 없음 / 거부 아닌 응답
	}{
		"확인된 표기 그대로":         {http.Header{"Authorization": {token("two")}}, "ref-a", "ref-a"},
		"Bearer 표기":          {http.Header{"Authorization": {"Bearer " + token("two")}}, "", "ref-a"},
		"Token 표기":           {http.Header{"Authorization": {"Token " + token("two")}}, "", ""},
		"앞선 성공 없는 B의 Bearer": {http.Header{"Authorization": {"Bearer " + token("bee")}}, "", ""},
		"A 확인 세션 + B 미확인":    {http.Header{"Authorization": {token("one"), "Bearer " + token("bee")}}, "", ""},
	} {
		if got := resolveSentAccountRef(tracker, nil, "", refs, tc.sent, false); got != tc.sentRef {
			t.Fatalf("%s(응답 근거 없음): %q, 기대 %q", name, got, tc.sentRef)
		}
		if got := resolveSentAccountRef(tracker, nil, "", refs, tc.sent, true); got != tc.okRef {
			t.Fatalf("%s(거부 아닌 응답): %q, 기대 %q", name, got, tc.okRef)
		}
	}
}
