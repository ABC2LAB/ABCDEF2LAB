package loginattempt

import "testing"

// 두 계정의 로그인이 같은 이름·값의 공통 쿠키(lang)를 같이 받고, 세션 쿠키(sid)는 계정마다 다르다(2026-12-04). 공통 쿠키만 실은
// 요청은 어느 계정으로도 귀속하지 않고, 세션 쿠키를 실으면 그 계정이다. 고치기 전에는 A만 성공했을 때 공통 쿠키만 실은 요청이
// A로 귀속됐다(성공 로그인의 쿠키 하나만 맞으면 귀속).
func TestAccountOfIgnoresCookieSharedWithOtherAccount(t *testing.T) {
	tr, _ := newTracker(t, false)
	tr.Observe(get("/dashboard"), redirect("/login"))
	a := formLogin("user1@owned.test", "alpha-pass-1")
	p := tr.Prepare(a, true)
	tr.Complete(p, "1", a, redirect("/dashboard", "Set-Cookie", "sid=session-a-0001; Path=/", "Set-Cookie", "lang=common-value-01; Path=/"))
	tr.Observe(get("/dashboard", "Cookie", "sid=session-a-0001; lang=common-value-01"), html(200, "<html>a</html>"))
	if got := tr.AccountOf(hdr("Cookie", "lang=common-value-01")); got != "tester-a" {
		t.Fatalf("다른 계정이 그 쿠키를 받기 전에는 A만의 쿠키다: %q", got)
	}
	// B의 실패한 로그인도 같은 공통 쿠키를 받는다.
	failed := formLogin("user2", "bravo-pass-2")
	p = tr.Prepare(failed, true)
	tr.Complete(p, "2", failed, html(200, loginPage, "Set-Cookie", "sid=session-b-anon-0002; Path=/", "Set-Cookie", "lang=common-value-01; Path=/"))
	for name, tc := range map[string]struct {
		cookie, want string
	}{
		"common only":          {"lang=common-value-01", ""},
		"common and other":     {"lang=common-value-01; theme=dark", ""},
		"session a":            {"sid=session-a-0001", "tester-a"},
		"session a and common": {"lang=common-value-01; sid=session-a-0001", "tester-a"},
		"failed b session":     {"sid=session-b-anon-0002", ""},
	} {
		if got := tr.AccountOf(hdr("Cookie", tc.cookie)); got != tc.want {
			t.Fatalf("B 실패 뒤 %s: %q want %q", name, got, tc.want)
		}
	}
	b := formLogin("user2", "bravo-pass-2")
	p = tr.Prepare(b, true)
	tr.Complete(p, "3", b, redirect("/dashboard", "Set-Cookie", "sid=session-b-0003; Path=/", "Set-Cookie", "lang=common-value-01; Path=/"))
	tr.Observe(get("/dashboard", "Cookie", "sid=session-b-0003; lang=common-value-01"), html(200, "<html>b</html>"))
	for name, tc := range map[string]struct {
		cookie, want string
	}{
		"common only":          {"lang=common-value-01", ""},
		"session a and common": {"lang=common-value-01; sid=session-a-0001", "tester-a"},
		"session b and common": {"lang=common-value-01; sid=session-b-0003", "tester-b"},
		"session b":            {"sid=session-b-0003", "tester-b"},
	} {
		if got := tr.AccountOf(hdr("Cookie", tc.cookie)); got != tc.want {
			t.Fatalf("B 성공 뒤 %s: %q want %q", name, got, tc.want)
		}
	}
}

// 세션 쿠키가 하나인 대상과 계정만의 쿠키가 둘인 대상(요청마다 바뀌는 CSRF 쿠키)은 그대로다: 계정만의 쿠키 하나만 맞아도 귀속한다.
func TestAccountOfSingleSessionCookieUnchanged(t *testing.T) {
	tr, _ := newTracker(t, false)
	tr.Observe(get("/dashboard"), redirect("/login"))
	a := formLogin("user1@owned.test", "alpha-pass-1")
	p := tr.Prepare(a, true)
	tr.Complete(p, "1", a, redirect("/dashboard", "Set-Cookie", "connect.sid=s%3Asession-only-0001; Path=/"))
	tr.Observe(get("/dashboard", "Cookie", "connect.sid=s%3Asession-only-0001"), html(200, "<html>a</html>"))
	for cookie, want := range map[string]string{
		"connect.sid=s%3Asession-only-0001":             "tester-a",
		"theme=dark; connect.sid=s%3Asession-only-0001": "tester-a",
		"connect.sid=s%3Aother":                         "",
	} {
		if got := tr.AccountOf(hdr("Cookie", cookie)); got != want {
			t.Fatalf("%s: %q want %q", cookie, got, want)
		}
	}
	b := formLogin("user2", "bravo-pass-2")
	p = tr.Prepare(b, true)
	tr.Complete(p, "2", b, redirect("/dashboard", "Set-Cookie", "sid=session-b-0002; Path=/", "Set-Cookie", "csrf=csrf-rotating-0002; Path=/"))
	tr.Observe(get("/dashboard", "Cookie", "sid=session-b-0002; csrf=csrf-rotating-0002"), html(200, "<html>b</html>"))
	if got := tr.AccountOf(hdr("Cookie", "sid=session-b-0002; csrf=csrf-rotating-0099")); got != "tester-b" {
		t.Fatalf("CSRF 쿠키가 바뀐 세션 요청: %q", got)
	}
}

// 세션 없는 응답 둘 이상이 같은 값을 준 쿠키(theme)는 대상이 누구에게나 주는 쿠키라 귀속에 쓰지 않는다. 세션 고정 대상(로그인이
// 세션 ID를 바꾸지 않음)에서 세션 없는 응답이 한 번 준 세션 쿠키를 로그인 요청이 그대로 실으면(session_source continued) 그
// 값은 로그인 뒤 그 계정의 세션이라 귀속한다.
func TestAccountOfIgnoresCookieGivenToEveryAnonymousResponse(t *testing.T) {
	tr, rec := newTracker(t, false)
	tr.Observe(get("/dashboard"), redirect("/login", "Set-Cookie", "sid=fixed-anon-0001; Path=/", "Set-Cookie", "theme=dark; Path=/"))
	tr.Observe(get("/"), redirect("/login", "Set-Cookie", "sid=fixed-anon-0002; Path=/", "Set-Cookie", "theme=dark; Path=/"))
	a := formLogin("user1@owned.test", "alpha-pass-1", "Cookie", "sid=fixed-anon-0001; theme=dark")
	p := tr.Prepare(a, true)
	tr.Complete(p, "1", a, redirect("/dashboard"))
	tr.Observe(get("/dashboard", "Cookie", "sid=fixed-anon-0001; theme=dark"), html(200, "<html>a</html>"))
	if r := rec.last("exploration-1"); r.Outcome != OutcomeSucceeded || r.SessionSource != SourceContinued {
		t.Fatalf("세션 고정 로그인: %+v", r)
	}
	for cookie, want := range map[string]string{
		"theme=dark":                      "",
		"sid=fixed-anon-0001":             "tester-a",
		"theme=dark; sid=fixed-anon-0001": "tester-a",
		"sid=fixed-anon-0002; theme=dark": "",
	} {
		if got := tr.AccountOf(hdr("Cookie", cookie)); got != want {
			t.Fatalf("%s: %q want %q", cookie, got, want)
		}
	}
}

// 다시 로그인(미확인) 세션 귀속(#1120)도 공통 쿠키를 뺀다: 성공 대조 요청이 실은 쿠키 가운데 다른 계정과 같은 값인 쿠키는
// 요구하지 않고, 남은 쿠키가 모두 실려야 한다. 공통 쿠키만 실린 요청은 귀속하지 않는다.
func TestAccountOfReloginIgnoresSharedContrastCookie(t *testing.T) {
	tr, rec := newTracker(t, false)
	tr.Observe(get("/dashboard"), redirect("/login"))
	other := formLogin("user1@owned.test", "alpha-pass-1")
	p := tr.Prepare(other, true)
	tr.Complete(p, "1", other, html(200, loginPage, "Set-Cookie", "lang=common-value-01; Path=/"))
	first := formLogin("user2", "bravo-pass-2")
	p = tr.Prepare(first, true)
	tr.Complete(p, "2", first, redirect("/dashboard", "Set-Cookie", "sid=session-first-0001; Path=/", "Set-Cookie", "lang=common-value-01; Path=/"))
	tr.Observe(get("/dashboard", "Cookie", "sid=session-first-0001; lang=common-value-01"), html(200, "<html>home</html>"))
	if r := rec.last("exploration-2"); r.Outcome != OutcomeSucceeded {
		t.Fatalf("첫 로그인 대조: %+v", r)
	}
	again := formLogin("user2", "bravo-pass-2")
	p = tr.Prepare(again, true)
	tr.Complete(p, "3", again, redirect("/dashboard", "Set-Cookie", "sid=session-again-0002; Path=/", "Set-Cookie", "lang=common-value-01; Path=/"))
	for cookie, want := range map[string]string{
		"sid=session-again-0002":                       "tester-b",
		"sid=session-again-0002; lang=common-value-01": "tester-b",
		"lang=common-value-01":                         "",
	} {
		if got := tr.AccountOf(hdr("Cookie", cookie)); got != want {
			t.Fatalf("%s: %q want %q", cookie, got, want)
		}
	}
}

// 같은 계정의 다른 로그인 시도와 등록 안 된 아이디의 로그인 시도는 공통 쿠키 판단에 넣지 않는다. 같은 계정이 같은 세션
// 쿠키로 다시 로그인하거나, 등록 안 된 아이디 로그인이 받은 세션을 등록 계정 로그인이 그대로 실어(세션 고정) 성공하면 그
// 세션은 그 계정 것이다.
func TestAccountOfSharedCookieIgnoresSameAccountAndUnregisteredLogins(t *testing.T) {
	tr, _ := newTracker(t, false)
	tr.Observe(get("/dashboard"), redirect("/login"))
	stranger := formLogin("nobody-registered", "guess-pass-0")
	p := tr.Prepare(stranger, true)
	tr.Complete(p, "1", stranger, html(200, loginPage, "Set-Cookie", "sid=fixed-session-0001; Path=/"))
	a := formLogin("user1@owned.test", "alpha-pass-1", "Cookie", "sid=fixed-session-0001")
	p = tr.Prepare(a, true)
	tr.Complete(p, "2", a, redirect("/dashboard"))
	tr.Observe(get("/dashboard", "Cookie", "sid=fixed-session-0001"), html(200, "<html>a</html>"))
	again := formLogin("user1@owned.test", "alpha-pass-1", "Cookie", "sid=fixed-session-0001")
	p = tr.Prepare(again, true)
	tr.Complete(p, "3", again, redirect("/dashboard"))
	if got := tr.AccountOf(hdr("Cookie", "sid=fixed-session-0001")); got != "tester-a" {
		t.Fatalf("같은 계정·등록 안 된 아이디가 받은 세션을 공통으로 봄: %q", got)
	}
}

// 모델이 A의 쿠키 통을 그대로 실은 채 B로 로그인했는데 실패(401·403·200 로그인 화면, Set-Cookie 없음)하면, B 시도의 쿠키는
// A의 세션 값(continued)일 뿐이라 공통 쿠키가 아니다(#1125 윤재상 봇·이동찬 P2 재현). A의 세션 요청은 그대로 A다. 같은 쿠키 통으로
// B가 성공하면(세션 고정) 그 값은 두 계정의 것이라 귀속하지 않는다.
func TestAccountOfIgnoresFailedLoginCarryingOtherSession(t *testing.T) {
	jar := "sid=session-a-0001"
	for name, tc := range map[string]struct {
		resp Response
		want string
	}{
		"401":             {Response{Status: 401, Header: hdr("Content-Type", "application/json"), Body: []byte(`{"error":"denied"}`)}, "tester-a"},
		"403":             {Response{Status: 403, Header: hdr("Content-Type", "application/json"), Body: []byte(`{"error":"denied"}`)}, "tester-a"},
		"200 login page":  {html(200, loginPage), "tester-a"},
		"continued login": {redirect("/dashboard"), ""},
	} {
		t.Run(name, func(t *testing.T) {
			tr, _ := newTracker(t, false)
			tr.Observe(get("/dashboard"), redirect("/login"))
			a := formLogin("user1@owned.test", "alpha-pass-1")
			p := tr.Prepare(a, true)
			tr.Complete(p, "1", a, redirect("/dashboard", "Set-Cookie", jar+"; Path=/"))
			tr.Observe(get("/dashboard", "Cookie", jar), html(200, "<html>a</html>"))
			if got := tr.AccountOf(hdr("Cookie", jar)); got != "tester-a" {
				t.Fatalf("B 로그인 전 A 세션: %q", got)
			}
			b := formLogin("user2", "bravo-pass-2", "Cookie", jar)
			p = tr.Prepare(b, true)
			tr.Complete(p, "2", b, tc.resp)
			if got := tr.AccountOf(hdr("Cookie", jar)); got != tc.want {
				t.Fatalf("B 로그인 뒤 A 세션: %q want %q", got, tc.want)
			}
		})
	}
}
