package loginattempt

import (
	"net/http"
	"net/url"
	"testing"
	"time"
)

const cookieTok = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1c2VyMSJ9.c2lnbmF0dXJlLWE"

func newCookieTokenTracker(t *testing.T, onSucceeded func(string, http.Header)) (*Tracker, *recorder) {
	t.Helper()
	origin, _ := url.Parse("http://target.test:4000")
	rec := &recorder{}
	tr, err := New(Config{RunRef: "run-1", Stage: StageExploration, Origin: origin, Accounts: testAccounts, MaxConsecutiveFailures: 3,
		MaxContrastProbes: 3, TokenMinBytes: 16, Now: func() time.Time { return time.Unix(1700000000, 0) }, Sink: rec.sink,
		OnSucceeded: onSucceeded})
	if err != nil {
		t.Fatal(err)
	}
	return tr, rec
}

// jsonTokenLogin은 JSON 본문에 토큰을 주는 로그인(Juice Shop 모양) 하나를 마친다. 세션 없는 같은 URL은 401이다.
func jsonTokenLogin(tr *Tracker, ref string) {
	tr.Observe(get("/rest/basket/1"), Response{Status: 401, Header: http.Header{}})
	login := Request{Method: "POST", Path: "/api/login", ContentType: "application/json",
		Body: []byte(`{"email":"user1@owned.test","password":"alpha-pass-1"}`), Header: http.Header{}}
	p := tr.Prepare(login, true)
	tr.Complete(p, ref, login, Response{Status: 200, Header: hdr("Content-Type", "application/json"), Body: []byte(`{"authentication":{"token":"` + cookieTok + `"}}`)})
}

// 브라우저 앱이 토큰을 쿠키로만 실은 요청이 먼저 대조를 세우면, 전달 방식은 그 쿠키 이름이다(Cookie 헤더 앞부분이 아님).
// 뒤 요청에 다른 쿠키가 붙거나 순서가 바뀌어도 그 계정의 확인된 세션으로 귀속한다(qwen4 3차 탐색 B, 12/15).
func TestTokenCarriedInCookieKeepsAttribution(t *testing.T) {
	var stored http.Header
	tr, rec := newCookieTokenTracker(t, func(_ string, h http.Header) { stored = h })
	jsonTokenLogin(tr, "1")
	tr.Observe(get("/rest/basket/1", "Cookie", "language=en; welcomebanner_status=dismiss; token="+cookieTok), Response{Status: 200, Header: http.Header{}})
	r := rec.last("exploration-1")
	if r.Outcome != OutcomeSucceeded || r.SessionSentAs != "Cookie:token=" {
		t.Fatalf("쿠키로 실린 토큰 대조: %+v", r)
	}
	if got := stored.Get("Cookie"); got != "token="+cookieTok || len(stored) != 1 {
		t.Fatalf("성공 세션 헤더: %v", stored)
	}
	confirmed := SessionUse{Label: "tester-a", Confirmed: true}
	for _, h := range []http.Header{
		hdr("Cookie", "language=en; welcomebanner_status=dismiss; token="+cookieTok),
		hdr("Cookie", "token="+cookieTok+"; cookieconsent_status=dismiss; language=en; continueCode=abc"),
		hdr("Cookie", "token="+cookieTok, "Authorization", "Bearer "+cookieTok),
	} {
		if got := tr.SessionOf(h); got != confirmed {
			t.Fatalf("쿠키 토큰 세션 %v: %+v", h, got)
		}
		if got := tr.SessionOfDigest(DigestSent(h)); got != confirmed {
			t.Fatalf("digest 귀속 %v: %+v", h, got)
		}
		if got := tr.AccountOf(h); got != "tester-a" {
			t.Fatalf("계정 귀속 %v: %q", h, got)
		}
	}
	// 다른 이름 쿠키에 같은 값, 같은 이름 쿠키에 다른 값, 쿠키 값 안에 섞인 토큰, 쿠키 없이 Authorization만은 확인한 방식이 아니다.
	for _, h := range []http.Header{
		hdr("Cookie", "other="+cookieTok),
		hdr("Cookie", "token=someone-else-token-value"),
		hdr("Cookie", "token=x"+cookieTok),
		hdr("Authorization", "Bearer "+cookieTok),
	} {
		if got := tr.SessionOf(h); got.Confirmed {
			t.Fatalf("확인한 방식이 아닌 요청을 귀속함 %v: %+v", h, got)
		}
	}
}

// 토큰이 Authorization과 쿠키(그리고 다른 헤더)에 함께 실리면 늘 Authorization을 전달 방식으로 적는다(쿠키 아닌 헤더 이름
// 순 첫째). 헤더 맵 순서에 따라 실행마다 달라지면 같은 대상·같은 요청에서도 계정 귀속 결과가 흔들린다.
func TestTokenCarrierOrderIsDeterministic(t *testing.T) {
	for i := 0; i < 64; i++ {
		tr, rec := newCookieTokenTracker(t, nil)
		jsonTokenLogin(tr, "1")
		tr.Observe(get("/rest/basket/1", "Cookie", "language=en; token="+cookieTok, "Authorization", "Bearer "+cookieTok, "X-Auth-Token", cookieTok),
			Response{Status: 200, Header: http.Header{}})
		if r := rec.last("exploration-1"); r.Outcome != OutcomeSucceeded || r.SessionSentAs != "Authorization:Bearer " {
			t.Fatalf("%d번째 실행 전달 방식: %+v", i, r)
		}
	}
}

func TestTokenCookieOf(t *testing.T) {
	for sentAs, want := range map[string]string{"Cookie:token=": "token", "cookie:sid=": "sid"} {
		if got, ok := tokenCookieOf(sentAs); !ok || got != want {
			t.Fatalf("%q: %q %v", sentAs, got, ok)
		}
	}
	for _, sentAs := range []string{"cookie", "Authorization:Bearer ", "Cookie:language=en; wel", "Cookie:=", "Cookie:token", "Cookie:a b="} {
		if got, ok := tokenCookieOf(sentAs); ok {
			t.Fatalf("%q를 쿠키 토큰 방식으로 봄: %q", sentAs, got)
		}
	}
}

const cookieTokB = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1c2VyMiJ9.c2lnbmF0dXJlLWI"

// jsonLoginAs는 JSON 로그인 하나를 보내고 응답 본문 resp를 받는다.
func jsonLoginAs(tr *Tracker, ref, user, pass, resp string) {
	login := Request{Method: "POST", Path: "/api/login", ContentType: "application/json",
		Body: []byte(`{"email":"` + user + `","password":"` + pass + `"}`), Header: http.Header{}}
	p := tr.Prepare(login, true)
	tr.Complete(p, ref, login, Response{Status: 200, Header: hdr("Content-Type", "application/json"), Body: []byte(resp)})
}

// 같은 이름 쿠키가 다른 값으로 두 번 실리면(A 토큰·B 토큰) 대상이 어느 값을 쓰는지 몰라 어느 계정으로도 확인 귀속하지 않는다.
// 끝 값만 보면 첫 값을 쓰는 대상이 A로 처리한 요청이 B로 귀속된다(Codex Blue P1).
func TestDuplicateTokenCookieIsNotAttributed(t *testing.T) {
	tr, rec := newCookieTokenTracker(t, nil)
	tr.Observe(get("/rest/basket/1"), Response{Status: 401, Header: http.Header{}})
	jsonLoginAs(tr, "1", "user1@owned.test", "alpha-pass-1", `{"authentication":{"token":"`+cookieTok+`"}}`)
	tr.Observe(get("/rest/basket/1", "Cookie", "token="+cookieTok), Response{Status: 200, Header: http.Header{}})
	jsonLoginAs(tr, "2", "user2", "bravo-pass-2", `{"authentication":{"token":"`+cookieTokB+`"}}`)
	tr.Observe(get("/rest/basket/1", "Cookie", "token="+cookieTokB), Response{Status: 200, Header: http.Header{}})
	for _, ref := range []string{"exploration-1", "exploration-2"} {
		if r := rec.last(ref); r.Outcome != OutcomeSucceeded || r.SessionSentAs != "Cookie:token=" {
			t.Fatalf("%s 대조: %+v", ref, r)
		}
	}
	for _, h := range []http.Header{
		hdr("Cookie", "token="+cookieTok+"; token="+cookieTokB),
		hdr("Cookie", "token="+cookieTokB+"; token="+cookieTok),
		hdr("Cookie", "token="+cookieTok, "Cookie", "token="+cookieTokB),
	} {
		if got := tr.SessionOf(h); got.Confirmed || got.Label != "" && !got.Mixed {
			t.Fatalf("중복 쿠키 귀속 %v: %+v", h, got)
		}
		if got := tr.SessionOfDigest(DigestSent(h)); got.Confirmed || got.Label != "" && !got.Mixed {
			t.Fatalf("중복 쿠키 digest 귀속 %v: %+v", h, got)
		}
		if got := tr.AccountOf(h); got != "" {
			t.Fatalf("중복 쿠키 계정 %v: %q", h, got)
		}
	}
	same := hdr("Cookie", "token="+cookieTok+"; token="+cookieTok)
	if got := tr.SessionOf(same); got != (SessionUse{Label: "tester-a", Confirmed: true}) {
		t.Fatalf("같은 값 중복: %+v", got)
	}
}

// 로그인 응답에 토큰이 둘(access·refresh)이고 대조 요청이 access를 Authorization에, refresh를 쿠키에 실으면 늘 Authorization을
// 고른다. 토큰 순서(JSON 순회)에 따라 refresh 쿠키가 잡히면 refresh만 실은 미인증 요청이 확인 세션으로 붙는다(Codex Blue P1).
func TestTokenCarrierPrefersHeaderAcrossTokens(t *testing.T) {
	const refresh = "rfr-0123456789abcdef0123456789abcdef"
	for i := 0; i < 64; i++ {
		tr, rec := newCookieTokenTracker(t, nil)
		tr.Observe(get("/rest/basket/1"), Response{Status: 401, Header: http.Header{}})
		jsonLoginAs(tr, "1", "user1@owned.test", "alpha-pass-1", `{"refresh_token":"`+refresh+`","access_token":"`+cookieTok+`"}`)
		tr.Observe(get("/rest/basket/1", "Authorization", "Bearer "+cookieTok, "Cookie", "refresh="+refresh), Response{Status: 200, Header: http.Header{}})
		r := rec.last("exploration-1")
		if r.Outcome != OutcomeSucceeded || r.SessionSentAs != "Authorization:Bearer " || len(r.SessionNames) != 1 || r.SessionNames[0] != "access_token" {
			t.Fatalf("%d번째 실행 전달 방식: %+v", i, r)
		}
		if got := tr.SessionOf(hdr("Cookie", "refresh="+refresh)); got.Confirmed {
			t.Fatalf("refresh 쿠키만 실은 요청을 확인 귀속: %+v", got)
		}
	}
}

// 쿠키로 실은 토큰도 공통 쿠키(세션 없는 응답이 여러 번 준 같은 이름·값)면 계정 표지로 쓰지 않는다(계약 §3, Codex Blue P2).
func TestSharedTokenCookieIsNotAttributed(t *testing.T) {
	tr, rec := newCookieTokenTracker(t, nil)
	jsonTokenLogin(tr, "1")
	tr.Observe(get("/rest/basket/1", "Cookie", "token="+cookieTok), Response{Status: 200, Header: http.Header{}})
	if r := rec.last("exploration-1"); r.Outcome != OutcomeSucceeded || r.SessionSentAs != "Cookie:token=" {
		t.Fatalf("대조: %+v", r)
	}
	h := hdr("Cookie", "token="+cookieTok)
	if got := tr.SessionOf(h); !got.Confirmed {
		t.Fatalf("공통 되기 전: %+v", got)
	}
	for i := 0; i < 2; i++ {
		tr.Observe(get("/"), html(200, "<p>home</p>", "Set-Cookie", "token="+cookieTok+"; Path=/"))
	}
	if got := tr.SessionOf(h); got.Confirmed {
		t.Fatalf("공통 토큰 쿠키를 확인 귀속: %+v", got)
	}
}

// 토큰이 같은 이름 쿠키의 여러 값 가운데 하나로만 실린 요청으로는 대조를 세우지 않는다. Cookie 헤더 접두가 `Cookie:<이름>=`
// 모양이 되어 깨끗한 쿠키 전달 방식으로 오인되면, 대상이 다른 값을 쓴 요청으로 성공을 세운다.
func TestAmbiguousTokenCookieDoesNotConfirm(t *testing.T) {
	tr, rec := newCookieTokenTracker(t, nil)
	jsonTokenLogin(tr, "1")
	tr.Observe(get("/rest/basket/1", "Cookie", "token="+cookieTok+"; token=stale-token-value-0001"), Response{Status: 200, Header: http.Header{}})
	if r := rec.last("exploration-1"); r.Outcome == OutcomeSucceeded || r.SessionSentAs != "" {
		t.Fatalf("중복 쿠키로 대조: %+v", r)
	}
	tr.Observe(get("/rest/basket/1", "Cookie", "token="+cookieTok), Response{Status: 200, Header: http.Header{}})
	if r := rec.last("exploration-1"); r.Outcome != OutcomeSucceeded || r.SessionSentAs != "Cookie:token=" {
		t.Fatalf("깨끗한 쿠키 대조: %+v", r)
	}
}

// 같은 이름이 다른 값으로 여러 번 실린 쿠키는 원문·digest 모두 어느 값(빈 값 포함)과도 같지 않다고 본다. 같은 값만 겹치면 그 값이다.
func TestAmbiguousCookieSentViews(t *testing.T) {
	dup, same := hdr("Cookie", "sid=; sid=user-session-0004"), hdr("Cookie", "sid=user-session-0004; sid=user-session-0004")
	for name, v := range map[string]sentView{"raw": newRawSent(dup), "digest": DigestSent(dup)} {
		for _, value := range []string{"", "user-session-0004"} {
			if v.cookieIs("sid", value) {
				t.Fatalf("%s 중복 쿠키를 %q로 봄", name, value)
			}
		}
		if !v.anyCookieIs("user-session-0004") || !v.cookieIs("missing", "") {
			t.Fatalf("%s 다른 쿠키 판단이 바뀜", name)
		}
	}
	for name, v := range map[string]sentView{"raw": newRawSent(same), "digest": DigestSent(same)} {
		if !v.cookieIs("sid", "user-session-0004") {
			t.Fatalf("%s 같은 값 중복", name)
		}
	}
}
