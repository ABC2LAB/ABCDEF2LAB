package loginattempt

import (
	"net/http"
	"reflect"
	"testing"
)

func jsonLogin(path, user, pass string, kv ...string) Request {
	return Request{Method: "POST", Path: path, ContentType: "application/json",
		Body: []byte(`{"username":"` + user + `","password":"` + pass + `"}`), Header: hdr(kv...)}
}

func jsonResponse(status int, body string, kv ...string) Response {
	return Response{Status: status, Header: hdr(append([]string{"Content-Type", "application/json"}, kv...)...), Body: []byte(body)}
}

// 등록 밖 아이디 로그인(가입 포함)에서 대상이 준 쿠키·토큰을 실은 요청은 미등록 세션이다. 등록 계정 세션은 계정 라벨로만 세고
// 미등록으로 보지 않는다(docs/contracts/session-origin-writes.md).
func TestCarriedSessionsUnregisteredLoginSession(t *testing.T) {
	tr, _ := newTracker(t, false)
	reg := formLogin("user1@owned.test", "alpha-pass-1")
	tr.Complete(tr.Prepare(reg, true), "1", reg, redirect("/home", "Set-Cookie", "sid=registered-session-a1"))
	other := formLogin("leaked-user", "leaked-pass-9")
	p := tr.Prepare(other, true)
	if !p.Login || p.RegisteredLogin() {
		t.Fatalf("등록 밖 아이디 로그인 분류: login=%v registered=%v", p.Login, p.RegisteredLogin())
	}
	tr.Complete(p, "2", other, redirect("/home", "Set-Cookie", "sid=leaked-session-x9"))

	if got := tr.CarriedSessionsOf(hdr("Cookie", "sid=leaked-session-x9")); !got.Unregistered || len(got.Accounts) != 0 {
		t.Fatalf("등록 밖 로그인 쿠키: %+v", got)
	}
	if got := tr.CarriedSessionsOf(hdr("Cookie", "sid=registered-session-a1")); got.Unregistered || !reflect.DeepEqual(got.Accounts, []string{"tester-a"}) {
		t.Fatalf("등록 계정 쿠키: %+v", got)
	}
	for _, h := range []http.Header{{}, hdr("Cookie", "sid=unrelated-value-01"), hdr("Cookie", "theme=leaked-session-x9")} {
		if got := tr.CarriedSessionsOf(h); got.Unregistered {
			t.Fatalf("관계없는 요청을 미등록 세션으로 봄: %+v", got)
		}
	}

	// 토큰 세션은 Authorization 접두·다른 헤더·쿠키 어디에 정확히 실려도 미등록이다. 부분 문자열은 아니다.
	tok := "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJzaWdudXAifQ.c2lnbmF0dXJlLXg"
	signup := jsonLogin("/api/signup", "new-user-7", "new-pass-7")
	tr.Complete(tr.Prepare(signup, true), "3", signup, jsonResponse(201, `{"token":"`+tok+`"}`))
	for _, h := range []http.Header{hdr("Authorization", "Bearer "+tok), hdr("Authorization", "Token "+tok), hdr("X-Auth-Token", tok), hdr("Cookie", "jwt="+tok)} {
		if got := tr.CarriedSessionsOf(h); !got.Unregistered {
			t.Fatalf("가입 토큰 %v: %+v", h, got)
		}
	}
	if got := tr.CarriedSessionsOf(hdr("Authorization", "Bearer "+tok+"-suffix")); got.Unregistered {
		t.Fatalf("부분 문자열 토큰: %+v", got)
	}
}

// 실패한 등록 밖 로그인이 준 쿠키는 세션이 아니다. 등록 계정 로그인 쿠키 통을 실은 채 가입해도(응답이 세션을 주지 않아 이어 쓴
// 쿠키) 그 계정 세션은 미등록이 되지 않는다. 빈 쿠키 값은 표지가 아니다.
func TestCarriedSessionsExcludesFailedSharedAndEmpty(t *testing.T) {
	tr, _ := newTracker(t, false)
	bad := formLogin("leaked-user", "wrong-pass-1")
	tr.Complete(tr.Prepare(bad, true), "1", bad, html(200, loginPage, "Set-Cookie", "sid=failed-session-01"))
	if got := tr.CarriedSessionsOf(hdr("Cookie", "sid=failed-session-01")); got.Unregistered {
		t.Fatalf("실패 로그인 쿠키: %+v", got)
	}

	reg := formLogin("user1@owned.test", "alpha-pass-1")
	tr.Complete(tr.Prepare(reg, true), "2", reg, redirect("/home", "Set-Cookie", "sid=registered-session-a1"))
	signup := jsonLogin("/api/signup", "new-user-7", "new-pass-7", "Cookie", "sid=registered-session-a1; pref=")
	tr.Complete(tr.Prepare(signup, true), "3", signup, jsonResponse(201, `{"created":true}`))
	if got := tr.CarriedSessionsOf(hdr("Cookie", "sid=registered-session-a1")); got.Unregistered || !reflect.DeepEqual(got.Accounts, []string{"tester-a"}) {
		t.Fatalf("등록 계정 쿠키를 실은 가입 뒤 그 계정 세션: %+v", got)
	}
	// 가입 시도는 빈 값 쿠키 pref도 이어 썼다. 그 쿠키를 싣지 않은 요청이 빈 값과 같다고 보면 모든 요청이 미등록이 된다.
	if got := tr.CarriedSessionsOf(hdr("Cookie", "other=1")); got.Unregistered {
		t.Fatalf("빈 값 이어 쓴 쿠키를 표지로 봄: %+v", got)
	}
}

// 세션 고정 대상: 세션 없는 응답이 한 번 준 쿠키를 등록 밖 로그인이 이어 쓰면(응답이 쿠키·토큰을 안 줌) 그 값이 그 아이디의
// 세션이 된다. 세션 없는 응답이 여러 번 준 같은 값(공통 쿠키)은 표지가 아니다.
func TestCarriedSessionsSessionFixation(t *testing.T) {
	tr, _ := newTracker(t, false)
	tr.Observe(get("/"), redirect("/login", "Set-Cookie", "connect.sid=anon-cookie-0001; Path=/"))
	tr.Observe(get("/about"), html(200, "<p>about</p>", "Set-Cookie", "lang=common-lang-value; Path=/"))
	tr.Observe(get("/help"), html(200, "<p>help</p>", "Set-Cookie", "lang=common-lang-value; Path=/"))
	other := formLogin("leaked-user", "leaked-pass-9", "Cookie", "connect.sid=anon-cookie-0001; lang=common-lang-value")
	tr.Complete(tr.Prepare(other, true), "1", other, redirect("/dashboard"))
	if got := tr.CarriedSessionsOf(hdr("Cookie", "connect.sid=anon-cookie-0001")); !got.Unregistered {
		t.Fatalf("세션 고정 등록 밖 세션: %+v", got)
	}
	if got := tr.CarriedSessionsOf(hdr("Cookie", "lang=common-lang-value")); got.Unregistered {
		t.Fatalf("공통 쿠키를 미등록 세션으로 봄: %+v", got)
	}
}

// 등록 계정 로그인 응답도 준 토큰 값은 등록 밖 로그인 응답에 또 나와도 미등록 표지가 아니다. 두 등록 계정 세션을 함께 실으면
// 두 라벨을 모두 준다(관리자 세션 섞임을 E②가 놓치지 않게).
func TestCarriedSessionsRegisteredTokenAndMixedAccounts(t *testing.T) {
	tr, _ := newTracker(t, false)
	shared := "csrf-shared-token-value-0001"
	reg := jsonLogin("/api/login", "user1@owned.test", "alpha-pass-1")
	tr.Complete(tr.Prepare(reg, true), "1", reg, jsonResponse(200, `{"token":"registered-token-a-000001","csrf":"`+shared+`"}`))
	other := jsonLogin("/api/login", "leaked-user", "leaked-pass-9")
	tr.Complete(tr.Prepare(other, true), "2", other, jsonResponse(200, `{"token":"leaked-token-x-000009","csrf":"`+shared+`"}`))
	if got := tr.CarriedSessionsOf(hdr("X-Csrf-Token", shared)); got.Unregistered {
		t.Fatalf("등록 계정도 받은 값: %+v", got)
	}
	if got := tr.CarriedSessionsOf(hdr("Authorization", "Bearer leaked-token-x-000009")); !got.Unregistered {
		t.Fatalf("등록 밖 토큰: %+v", got)
	}
	regB := formLogin("user2", "bravo-pass-2")
	tr.Complete(tr.Prepare(regB, true), "3", regB, redirect("/home", "Set-Cookie", "sid=registered-session-b2"))
	got := tr.CarriedSessionsOf(hdr("Authorization", "Bearer registered-token-a-000001", "Cookie", "sid=registered-session-b2"))
	if got.Unregistered || !reflect.DeepEqual(got.Accounts, []string{"tester-a", "tester-b"}) {
		t.Fatalf("두 계정 세션: %+v", got)
	}
}

// RegisteredLogin은 등록 계정 아이디·등록 비밀번호를 그대로 실은 로그인만 참이다.
func TestPlanRegisteredLogin(t *testing.T) {
	tr, _ := newTracker(t, false)
	if p := tr.Prepare(formLogin("user1@owned.test", "alpha-pass-1"), true); !p.RegisteredLogin() {
		t.Fatal("등록 계정 로그인")
	}
	if p := tr.Prepare(formLogin("someone-else", "alpha-pass-1"), true); p.RegisteredLogin() {
		t.Fatal("등록 밖 아이디")
	}
	if p := tr.Prepare(get("/home"), true); p.Login || p.RegisteredLogin() {
		t.Fatal("로그인 아님")
	}
	if (Plan{Login: true}).RegisteredLogin() {
		t.Fatal("시도 없는 계획")
	}
}
