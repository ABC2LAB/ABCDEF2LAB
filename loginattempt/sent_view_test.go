package loginattempt

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// SessionOfDigest는 헤더 원문 대신 digest로 물어도 SessionOf와 같은 답이다(확인 전·후, 쿠키·토큰 자리, 두 계정 혼합, 다른
// 자리에 실린 토큰, 값이 덧붙은 토큰, 빈 값 쿠키). digest는 값 원문을 들지 않는다.
func TestSessionOfDigestMatchesRaw(t *testing.T) {
	origin, _ := url.Parse("http://target.test:4000")
	tr, err := New(Config{RunRef: "run-1", Stage: StageDiagnosis, Origin: origin, Accounts: testAccounts, MaxConsecutiveFailures: 3, MaxContrastProbes: 3, TokenMinBytes: 16})
	if err != nil {
		t.Fatal(err)
	}
	tok := "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1c2VyMSJ9.c2lnbmF0dXJlLWE"
	headers := map[string]http.Header{
		"cookie":           hdr("Cookie", "sid=user-session-0004"),
		"cookie extra":     hdr("Cookie", "theme=dark; sid=user-session-0004"),
		"other cookie":     hdr("Cookie", "sid=other"),
		"empty cookie":     hdr("Cookie", "sid="),
		"bearer":           hdr("Authorization", "Bearer "+tok),
		"token prefix":     hdr("Authorization", "Token "+tok),
		"bare token":       hdr("Authorization", tok),
		"metadata header":  hdr("X-Trace-Context", "Bearer "+tok),
		"token in header":  hdr("X-Api-Token", tok),
		"token in cookie":  hdr("Cookie", "jwt="+tok),
		"suffixed token":   hdr("Authorization", "Bearer "+tok+"x"),
		"mixed":            hdr("Authorization", "Bearer "+tok, "Cookie", "sid=user-session-0004"),
		"lowercase header": {"authorization": {"Bearer " + tok}},
		"lowercase cookie": {"cookie": {"sid=user-session-0004"}},
		"lowercase other":  {"x-api-token": {tok}},
		"none":             hdr("Accept", "application/json"),
	}
	check := func(stage string) {
		t.Helper()
		for name, h := range headers {
			raw, digest := tr.SessionOf(h), tr.SessionOfDigest(DigestSent(h))
			if raw != digest {
				t.Fatalf("%s %s: 원문 %+v, digest %+v", stage, name, raw, digest)
			}
		}
	}
	check("before login")
	tr.Observe(get("/home"), redirect("/login"))
	login := formLogin("user2", "bravo-pass-2")
	tr.Complete(tr.Prepare(login, true), "1", login, redirect("/home", "Set-Cookie", "sid=user-session-0004", "Set-Cookie", "csrf=csrf-cookie-value-1"))
	tr.Observe(get("/api/me"), Response{Status: 401, Header: http.Header{}})
	jl := Request{Method: "POST", Path: "/api/login", ContentType: "application/json", Body: []byte(`{"email":"user1@owned.test","password":"alpha-pass-1"}`), Header: http.Header{}}
	tr.Complete(tr.Prepare(jl, true), "2", jl, Response{Status: 200, Header: hdr("Content-Type", "application/json"), Body: []byte(`{"token":"` + tok + `"}`)})
	if use := tr.SessionOf(headers["cookie"]); use.Label != "tester-b" || use.Confirmed {
		t.Fatalf("시험 전제(미확인 세션): %+v", use)
	}
	// 미확인 토큰은 Authorization의 Token 접두로 실리거나 쿠키 값으로 실려도 그 계정 세션으로 센다(원래 표지 규칙).
	for _, name := range []string{"token prefix", "token in cookie", "token in header"} {
		if use := tr.SessionOf(headers[name]); use.Label != "tester-a" || use.Confirmed {
			t.Fatalf("미확인 토큰 %s: %+v", name, use)
		}
	}
	check("unconfirmed")
	tr.Observe(get("/home", "Cookie", "sid=user-session-0004; theme=dark"), html(200, "<p>home</p>"))
	tr.Observe(get("/api/me", "Authorization", "Bearer "+tok), Response{Status: 200, Header: http.Header{}})
	if use := tr.SessionOf(headers["bearer"]); use.Label != "tester-a" || !use.Confirmed {
		t.Fatalf("시험 전제(확인된 세션): %+v", use)
	}
	check("confirmed")
	d := DigestSent(headers["mixed"])
	for _, set := range d.headers {
		for key := range set {
			if strings.Contains(string(key[:]), tok) {
				t.Fatal("digest에 값 원문이 남음")
			}
		}
	}
}

// 원문 비교(rawSent)와 digest 비교(SentDigest)는 비교 함수마다 같은 답이다(정규화하지 않은 키, 없는 쿠키와 빈 값, Cookie 헤더
// 통째 값, 여러 값).
func TestSentViewMethodsMatch(t *testing.T) {
	headers := []http.Header{
		{},
		hdr("Cookie", "sid=abc; theme=dark", "Authorization", "Bearer tok-1"),
		{"authorization": {"Token tok-2"}, "X-Api-Token": {"tok-3", "tok-4"}},
		{"cookie": {"sid=lower"}, "Cookie": {"sid="}},
		hdr("X-Trace", "sid=abc; theme=dark"),
	}
	values := []string{"", "abc", "dark", "lower", "tok-1", "Bearer tok-1", "Token tok-2", "tok-3", "tok-4", "sid=abc; theme=dark", "sid=lower", "sid="}
	names := []string{"Cookie", "cookie", "Authorization", "authorization", "X-Api-Token", "X-Trace", "sid", "theme", "missing"}
	for i, h := range headers {
		raw, digest := newRawSent(h), DigestSent(h)
		for _, v := range values {
			if raw.otherHeaderHas(v) != digest.otherHeaderHas(v) || raw.anyCookieIs(v) != digest.anyCookieIs(v) {
				t.Fatalf("헤더 %d 값 %q: 원문·digest 다름", i, v)
			}
			for _, name := range names {
				if raw.headerHas(name, v) != digest.headerHas(name, v) || raw.cookieIs(name, v) != digest.cookieIs(name, v) {
					t.Fatalf("헤더 %d %s=%q: headerHas·cookieIs 다름", i, name, v)
				}
				canonical := http.CanonicalHeaderKey(name)
				if raw.anyNamedHas(canonical, v) != digest.anyNamedHas(canonical, v) {
					t.Fatalf("헤더 %d %s=%q: anyNamedHas 다름", i, name, v)
				}
			}
		}
	}
}
