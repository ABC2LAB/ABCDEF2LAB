package server

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/loginattempt"
)

// 세션 출처(docs/contracts/session-origin-writes.md): 로그인 판정기가 등록 밖 아이디 로그인의 세션을 찾으면 unregistered,
// 판정기(확인 전 포함)나 보호 세션 저장소가 찾은 계정 가운데 관리자 진술 계정이 있으면 admin이다. 일반 계정·세션 없음은 알리지 않는다.
func TestSentSessionOrigin(t *testing.T) {
	run := "synthetic-run"
	origin, _ := url.Parse("http://target.test:4000")
	tracker, err := loginattempt.New(loginattempt.Config{RunRef: run, Stage: loginattempt.StageDiagnosis, Origin: origin,
		Accounts:               []loginattempt.Account{{Label: "member-a", Username: "user-a", Password: "alpha-pass-1"}, {Label: "admin-r", Username: "root", Password: "root-pass-1"}},
		MaxConsecutiveFailures: 3, MaxContrastProbes: 3, TokenMinBytes: 16})
	if err != nil {
		t.Fatal(err)
	}
	login := func(ref, user, pass, cookie string) {
		t.Helper()
		req := loginattempt.Request{Method: "POST", Path: "/login", ContentType: "application/x-www-form-urlencoded",
			Body: []byte("username=" + user + "&password=" + pass), Header: http.Header{}}
		plan := tracker.Prepare(req, true)
		tracker.Complete(plan, ref, req, loginattempt.Response{Status: 302, Header: http.Header{"Location": {"/home"}, "Set-Cookie": {"sid=" + cookie + "; Path=/"}}})
	}
	login("1", "user-a", "alpha-pass-1", "member-session-0001")
	login("2", "root", "root-pass-1", "admin-session-0002")
	login("3", "leaked-user", "leaked-pass-9", "leaked-session-0003")
	roles := map[string]string{"member-a": "member", "admin-r": "admin"}
	cookie := func(v string) http.Header { return http.Header{"Cookie": {v}} }
	for name, tc := range map[string]struct {
		sent http.Header
		want e2proxy.SessionOrigin
	}{
		"member session":       {cookie("sid=member-session-0001"), e2proxy.SessionOriginNone},
		"admin session":        {cookie("sid=admin-session-0002"), e2proxy.SessionOriginAdmin},
		"unregistered session": {cookie("sid=leaked-session-0003"), e2proxy.SessionOriginUnregistered},
		"no session":           {http.Header{}, e2proxy.SessionOriginNone},
	} {
		if got := sentSessionOrigin(tracker, nil, "", roles, tc.sent); got != tc.want {
			t.Errorf("%s: %q, 기대 %q", name, got, tc.want)
		}
	}
	// 두 계정 세션을 한 쿠키 이름으로 섞을 수는 없으니 다른 자리로 싣는다: 관리자 토큰을 Authorization으로, 일반 쿠키와 함께.
	tokenR := "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJyb290In0.c2lnbmF0dXJlLXI"
	tokenLogin := loginattempt.Request{Method: "POST", Path: "/api/login", ContentType: "application/json", Body: []byte(`{"username":"root","password":"root-pass-1"}`), Header: http.Header{}}
	tracker.Complete(tracker.Prepare(tokenLogin, true), "4", tokenLogin, loginattempt.Response{Status: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: []byte(`{"token":"` + tokenR + `"}`)})
	mixed := http.Header{"Cookie": {"sid=member-session-0001"}, "Authorization": {"Bearer " + tokenR}}
	if got := sentSessionOrigin(tracker, nil, "", roles, mixed); got != e2proxy.SessionOriginAdmin {
		t.Fatalf("일반·관리자 섞임: %q", got)
	}
	// 쿠키만 보고 일반 계정에 귀속하면, 대상이 우선하는 미등록 Authorization으로 쓰기를 보내게 된다.
	if got := sentSessionOrigin(tracker, nil, "", roles, http.Header{"Cookie": {"sid=member-session-0001"}, "Authorization": {"Bearer unknown-token-0001"}}); got != e2proxy.SessionOriginUnregistered {
		t.Fatalf("일반 쿠키와 미등록 Authorization 섞임: %q", got)
	}
	if got := sentSessionOrigin(tracker, nil, "X-Session", roles, http.Header{"Cookie": {"sid=member-session-0001"}, "X-Session": {"unknown-token-0002"}}); got != e2proxy.SessionOriginUnregistered {
		t.Fatalf("일반 쿠키와 미등록 대상 자격 헤더 섞임: %q", got)
	}
	memberToken := "registered-member-token-0001"
	memberLogin := loginattempt.Request{Method: "POST", Path: "/api/login", ContentType: "application/json", Body: []byte(`{"username":"user-a","password":"alpha-pass-1"}`), Header: http.Header{}}
	tracker.Complete(tracker.Prepare(memberLogin, true), "5", memberLogin, loginattempt.Response{Status: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: []byte(`{"token":"` + memberToken + `"}`)})
	if got := sentSessionOrigin(tracker, nil, "", roles, http.Header{"Cookie": {"sid=member-session-0001"}, "Authorization": {"Bearer " + memberToken}}); got != e2proxy.SessionOriginNone {
		t.Fatalf("일반 쿠키와 등록 Authorization 섞임: %q", got)
	}
	if got := sentSessionOrigin(tracker, nil, "", roles, http.Header{"Authorization": {"Bearer " + memberToken, "Bearer unknown-token-0003"}}); got != e2proxy.SessionOriginUnregistered {
		t.Fatalf("등록·미등록 Authorization 두 값: %q", got)
	}
	// 미등록 세션이 섞이면 관리자보다 먼저 미등록이다.
	if got := sentSessionOrigin(tracker, nil, "", roles, http.Header{"Cookie": {"sid=leaked-session-0003"}, "Authorization": {"Bearer " + tokenR}}); got != e2proxy.SessionOriginUnregistered {
		t.Fatalf("미등록·관리자 섞임: %q", got)
	}
	// 판정기가 없는 회차(프로그램 로그인 결속)는 보호 저장소 대조로 관리자 세션을 찾는다.
	store := newE2HTTPSessionStore(E2HTTPSessions{"admin-r": {"Authorization": {"Bearer stored-admin-token-01"}}, "member-a": {"Authorization": {"Bearer stored-member-token-1"}}}, run, nil)
	if got := sentSessionOrigin(nil, store, "", roles, http.Header{"Authorization": {"Bearer stored-admin-token-01"}}); got != e2proxy.SessionOriginAdmin {
		t.Fatalf("저장소 관리자 세션: %q", got)
	}
	if got := sentSessionOrigin(nil, store, "", roles, http.Header{"Authorization": {"Bearer stored-member-token-1"}}); got != e2proxy.SessionOriginNone {
		t.Fatalf("저장소 일반 세션: %q", got)
	}
	joined := newE2HTTPSessionStore(E2HTTPSessions{"member-a": {"Cookie": {"sid=stored-member-01"}, "Authorization": {"Bearer stored-member-token-2"}}}, run, nil)
	if got := sentSessionOrigin(nil, joined, "", roles, http.Header{"Cookie": {"sid=stored-member-01"}, "Authorization": {"Bearer stored-member-token-2"}}); got != e2proxy.SessionOriginNone {
		t.Fatalf("저장소의 복합 등록 세션: %q", got)
	}
	if got := sentSessionOrigin(nil, nil, "", roles, http.Header{"Authorization": {"Bearer stored-admin-token-01"}}); got != e2proxy.SessionOriginUnregistered {
		t.Fatalf("판정기·저장소 없는 자격 헤더: %q", got)
	}
}
