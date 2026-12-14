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
