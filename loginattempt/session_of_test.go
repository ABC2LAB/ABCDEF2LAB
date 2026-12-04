package loginattempt

import (
	"net/http"
	"testing"
)

// SessionOf(계약 multi-account-authorization §3): 요청이 실은 등록 계정 세션을 계정별 탐색 범위로 센다. 성공 전 세션은
// 미확인으로, 성공 뒤 확인한 방식은 확인으로, 두 계정 세션은 섞임으로, 실패한 로그인의 세션·관계없는 쿠키는 귀속하지 않는다.
func TestSessionOfAttributesAccountSessions(t *testing.T) {
	tr, _ := newTracker(t, false)
	tr.Observe(get("/home"), redirect("/login"))
	login := formLogin("user2", "bravo-pass-2")
	p := tr.Prepare(login, true)
	tr.Complete(p, "1", login, redirect("/home", "Set-Cookie", "sid=user-session-0004"))
	if got := tr.SessionOf(hdr("Cookie", "sid=user-session-0004")); got != (SessionUse{Label: "tester-b"}) {
		t.Fatalf("미확인 세션: %+v", got)
	}
	tr.Observe(get("/home", "Cookie", "sid=user-session-0004"), html(200, "<p>home</p>"))
	if got := tr.SessionOf(hdr("Cookie", "theme=dark; sid=user-session-0004")); got != (SessionUse{Label: "tester-b", Confirmed: true}) {
		t.Fatalf("확인된 세션: %+v", got)
	}
	if got := tr.SessionOf(hdr("Cookie", "sid=other")); got != (SessionUse{}) {
		t.Fatalf("관계없는 쿠키: %+v", got)
	}
	if got := tr.SessionOf(http.Header{}); got != (SessionUse{}) {
		t.Fatalf("세션 없음: %+v", got)
	}
	// 틀린 비밀번호(로그인 화면 다시 줌)는 실패라 그 쿠키를 귀속하지 않는다.
	bad := formLogin("user1", "wrong-pass")
	p = tr.Prepare(bad, true)
	tr.Complete(p, "2", bad, html(200, loginPage, "Set-Cookie", "sid=failed-session-0001"))
	if got := tr.SessionOf(hdr("Cookie", "sid=failed-session-0001")); got != (SessionUse{}) {
		t.Fatalf("실패 세션 귀속: %+v", got)
	}
	tok := "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1c2VyMSJ9.c2lnbmF0dXJlLWE"
	jl := Request{Method: "POST", Path: "/api/login", ContentType: "application/json", Body: []byte(`{"email":"user1@owned.test","password":"alpha-pass-1"}`), Header: http.Header{}}
	p = tr.Prepare(jl, true)
	tr.Complete(p, "3", jl, Response{Status: 200, Header: hdr("Content-Type", "application/json"), Body: []byte(`{"token":"` + tok + `"}`)})
	if got := tr.SessionOf(hdr("Authorization", "Bearer "+tok)); got != (SessionUse{Label: "tester-a"}) {
		t.Fatalf("미확인 토큰 세션: %+v", got)
	}
	for _, h := range []http.Header{
		hdr("X-Debug", "trace="+tok+"-suffix"),
		hdr("Authorization", "Bearer "+tok+"-suffix"),
		hdr("X-Debug", "unrelated "+tok),
	} {
		if got := tr.SessionOf(h); got != (SessionUse{}) {
			t.Fatalf("부분 문자열을 세션으로 귀속함: %+v", got)
		}
	}
	if got := tr.SessionOf(hdr("X-Auth-Token", tok)); got != (SessionUse{Label: "tester-a"}) {
		t.Fatalf("정확한 토큰 헤더: %+v", got)
	}
	// 관리자 세션과 일반 사용자 세션을 한 요청에 실으면 어느 계정에도 귀속하지 않는다(세션 섞임).
	if got := tr.SessionOf(hdr("Authorization", "Bearer "+tok, "Cookie", "sid=user-session-0004")); got != (SessionUse{Mixed: true}) {
		t.Fatalf("섞인 세션: %+v", got)
	}
}

// 두 로그인 응답이 같은 보조 쿠키를 주어도 고유 세션 쿠키가 있는 요청을 혼합 세션으로 잘못 세지 않는다.
func TestSessionOfIgnoresCookieSharedByAccounts(t *testing.T) {
	tr, _ := newTracker(t, false)
	tr.Observe(get("/home"), redirect("/login"))
	for i, tc := range []struct{ user, password, sid string }{
		{"user1@owned.test", "alpha-pass-1", "sid-a"},
		{"user2", "bravo-pass-2", "sid-b"},
	} {
		login := formLogin(tc.user, tc.password)
		plan := tr.Prepare(login, true)
		tr.Complete(plan, string(rune('1'+i)), login, Response{Status: 302, Header: http.Header{
			"Location": {"/home"}, "Set-Cookie": {"sid=" + tc.sid + "; Path=/", "theme=shared; Path=/"},
		}})
		if i == 0 {
			tr.Observe(get("/home", "Cookie", "sid=sid-a; theme=shared"), html(200, "<p>home</p>"))
		}
	}
	if got := tr.SessionOf(hdr("Cookie", "theme=shared")); got != (SessionUse{}) {
		t.Fatalf("공유 쿠키만으로 계정을 귀속함: %+v", got)
	}
	if got := tr.SessionOf(hdr("Cookie", "sid=sid-a; theme=shared")); got != (SessionUse{Label: "tester-a", Confirmed: true}) {
		t.Fatalf("고유 쿠키 A를 혼합으로 셈: %+v", got)
	}
	if got := tr.SessionOf(hdr("Cookie", "sid=sid-b; theme=shared")); got != (SessionUse{Label: "tester-b"}) {
		t.Fatalf("고유 쿠키 B를 혼합으로 셈: %+v", got)
	}
}

// 로그인 응답이 쿠키와 토큰을 함께 줘도 쿠키로 대조한 성공 세션은 토큰만 실은 요청에 귀속하지 않는다.
func TestSessionOfConfirmedCookieRejectsTokenOnly(t *testing.T) {
	tr, rec := newTracker(t, false)
	tr.Observe(get("/home"), redirect("/login"))
	login := formLogin("user2", "bravo-pass-2")
	plan := tr.Prepare(login, true)
	tok := "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1c2VyMiJ9.c2lnbmF0dXJlLXZhbHVl"
	tr.Complete(plan, "1", login, Response{Status: 200, Header: hdr("Content-Type", "application/json", "Set-Cookie", "sid=confirmed-cookie-1"),
		Body: []byte(`{"token":"` + tok + `"}`)})
	if got := tr.SessionOf(hdr("Authorization", "Bearer "+tok)); got != (SessionUse{Label: "tester-b"}) {
		t.Fatalf("대조 전 토큰 표지가 시험에 포함되지 않음: %+v", got)
	}
	tr.Observe(get("/home", "Cookie", "sid=confirmed-cookie-1"), html(200, "<p>home</p>"))
	if row := rec.last("exploration-1"); row.Outcome != OutcomeSucceeded || row.SessionSentAs != "cookie" {
		t.Fatalf("쿠키 대조가 성립하지 않음: %+v", row)
	}
	if got := tr.SessionOf(hdr("Authorization", "Bearer "+tok)); got != (SessionUse{}) {
		t.Fatalf("확인하지 않은 토큰 전송 방식으로 귀속함: %+v", got)
	}
	if got := tr.SessionOf(hdr("Cookie", "sid=confirmed-cookie-1")); got != (SessionUse{Label: "tester-b", Confirmed: true}) {
		t.Fatalf("확인된 쿠키 전송 방식을 잃음: %+v", got)
	}
}

// 탐색 집계의 확인 여부는 AccountOf와 같은 기준이다(#1120·#1125 반영). 같은 모양 다시 로그인 세션을 확인된 방식으로 실으면
// 확인으로 세고, 다른 방식으로 실으면 계정에는 세되 확인으로 세지 않는다. 고치기 전에는 다시 로그인 세션을 늘 미확인으로 셌다.
func TestSessionOfConfirmedFollowsReloginInheritance(t *testing.T) {
	tr, rec := newTracker(t, false)
	login := Request{Method: "POST", Path: "/users/v1/login", ContentType: "application/json",
		Body: []byte(`{"username":"user2","password":"bravo-pass-2"}`), Header: http.Header{}}
	jsonResp := func(s string) Response {
		return Response{Status: 200, Header: hdr("Content-Type", "application/json"), Body: []byte(s)}
	}
	tok := func(n string) string { return "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1c2VyMiJ9." + n + "c2lnbmF0dXJl" }
	tr.Observe(get("/users/v1/me"), Response{Status: 401, Header: http.Header{}})
	p := tr.Prepare(login, true)
	tr.Complete(p, "1", login, jsonResp(`{"auth_token":"`+tok("one")+`"}`))
	tr.Observe(get("/users/v1/me", "Authorization", "Bearer "+tok("one")), jsonResp(`{"data":{}}`))
	p = tr.Prepare(login, true)
	tr.Complete(p, "2", login, jsonResp(`{"auth_token":"`+tok("two")+`"}`))
	if r := rec.last("exploration-2"); r.Outcome != OutcomeUnconfirmed {
		t.Fatalf("다시 로그인 판정: %+v", r)
	}
	for name, tc := range map[string]struct {
		h    http.Header
		want SessionUse
	}{
		"confirmed way": {hdr("Authorization", "Bearer "+tok("two")), SessionUse{Label: "tester-b", Confirmed: true}},
		"other header":  {hdr("X-Auth-Token", tok("two")), SessionUse{Label: "tester-b"}},
	} {
		if got := tr.SessionOf(tc.h); got != tc.want {
			t.Fatalf("%s: %+v want %+v", name, got, tc.want)
		}
		if confirmed := tr.AccountOf(tc.h) == "tester-b"; confirmed != tc.want.Confirmed {
			t.Fatalf("%s: AccountOf와 확인 기준이 다름", name)
		}
	}
}

// 세션 없는 응답이 여러 번 준 공통 쿠키는 계정 표지가 아니다. 그 쿠키만 실은 요청은 어느 계정에도 세지 않는다. 고치기 전에는
// 성공 로그인 응답에도 그 쿠키가 있으면 확인된 계정 요청으로 셌다(AccountOf는 귀속하지 않음).
func TestSessionOfIgnoresAnonymousCommonCookie(t *testing.T) {
	tr, _ := newTracker(t, false)
	tr.Observe(get("/dashboard"), redirect("/login", "Set-Cookie", "lang=common-value-01; Path=/"))
	tr.Observe(get("/"), redirect("/login", "Set-Cookie", "lang=common-value-01; Path=/"))
	a := formLogin("user1@owned.test", "alpha-pass-1")
	p := tr.Prepare(a, true)
	tr.Complete(p, "1", a, redirect("/dashboard", "Set-Cookie", "sid=session-a-0001; Path=/", "Set-Cookie", "lang=common-value-01; Path=/"))
	tr.Observe(get("/dashboard", "Cookie", "sid=session-a-0001; lang=common-value-01"), html(200, "<html>a</html>"))
	for name, tc := range map[string]struct {
		cookie string
		want   SessionUse
	}{
		"common only":          {"lang=common-value-01", SessionUse{}},
		"session a and common": {"lang=common-value-01; sid=session-a-0001", SessionUse{Label: "tester-a", Confirmed: true}},
	} {
		h := hdr("Cookie", tc.cookie)
		if got := tr.SessionOf(h); got != tc.want {
			t.Fatalf("%s: %+v want %+v", name, got, tc.want)
		}
		if confirmed := tr.AccountOf(h) == "tester-a"; confirmed != tc.want.Confirmed {
			t.Fatalf("%s: AccountOf와 확인 기준이 다름", name)
		}
	}
}
