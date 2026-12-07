package loginattempt

import (
	"net/http"
	"testing"
)

// 12/7 체인(d15dae17) VAmPI 책 BOLA 후보 19의 모양(합성): 계정의 앞선 성공 로그인은 토큰을 `Authorization: <토큰>`(접두 없음)으로
// 실어 확인됐고, 같은 계정이 다시 로그인해 받은 새 토큰은 `Authorization: Bearer <토큰>`으로 실었다. 같은 헤더에 같은 토큰
// 자리인데 표기(접두 유무)만 달라 다시 로그인 귀속에서 빠졌고, 그 세션으로 보낸 생성·조회 요청이 계정에 붙지 않아 다른 계정
// 조회에 교차 계정 짝 표시가 실리지 않았다(사용자 결정 2026-12-07).
//
// 표기만 다른 접두는 대상이 그 요청의 자격을 거부하지 않았을 때(SessionOfAccepted)만 귀속한다. 응답을 모르는 판정(AccountOf·
// SessionOf, 보내기 전 검사 포함)은 지금처럼 글자 그대로 같은 접두만 받는다(#1154 이동찬 리뷰).
func TestReloginTokenNotationNeedsAcceptedResponse(t *testing.T) {
	login := func(user, pass string) Request {
		return Request{Method: "POST", Path: "/users/v1/login", ContentType: "application/json", Body: []byte(`{"username":"` + user + `","password":"` + pass + `"}`), Header: http.Header{}}
	}
	jsonResp := func(s string) Response {
		return Response{Status: 200, Header: hdr("Content-Type", "application/json"), Body: []byte(s)}
	}
	tok := func(n string) string { return "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1c2VyMiJ9." + n + "c2lnbmF0dXJl" }
	for _, tc := range []struct {
		name      string
		confirmed string          // 앞선 성공이 토큰 앞에 붙인 접두
		notation  map[string]bool // 표기만 다른 접두로 보는지(글자 그대로 같은 접두는 따로 본다)
	}{
		{"앞선 성공은 접두 없음", "", map[string]bool{
			"Bearer ": true,
			"bearer ": false, "BEARER ": false, "Token ": false, "Basic ": false, "JWT ": false, "X-Anything ": false,
			"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6 ": false, "Bearer  ": false, "Bearer": false, "token=": false, "Bearer x ": false, " ": false,
		}},
		{"앞선 성공은 Bearer", "Bearer ", map[string]bool{
			"":        true,
			"bearer ": false, "BEARER ": false, "Token ": false, "JWT ": false, "Basic ": false, "Bearer  ": false, "token=": false, "Bearer-x": false,
		}},
		{"앞선 성공은 Token", "Token ", map[string]bool{
			"": false, "token ": false, "TOKEN ": false, "Bearer ": false, "Token  ": false,
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr, rec := newTracker(t, false)
			tr.Observe(get("/users/v1/me"), Response{Status: 401, Header: http.Header{}})
			first := login("user2", "bravo-pass-2")
			p := tr.Prepare(first, true)
			tr.Complete(p, "1", first, jsonResp(`{"auth_token":"`+tok("one")+`"}`))
			tr.Observe(get("/users/v1/me", "Authorization", tc.confirmed+tok("one")), jsonResp(`{"data":{}}`))
			if r := rec.last("exploration-1"); r.Outcome != OutcomeSucceeded || r.SessionSentAs != "Authorization:"+tc.confirmed {
				t.Fatalf("첫 로그인 대조: %+v", r)
			}
			again := login("user2", "bravo-pass-2")
			p = tr.Prepare(again, true)
			tr.Complete(p, "2", again, jsonResp(`{"auth_token":"`+tok("two")+`"}`))
			if r := rec.last("exploration-2"); r.Outcome != OutcomeUnconfirmed {
				t.Fatalf("다시 로그인 판정이 바뀜: %+v", r)
			}
			confirmed := func(use SessionUse) bool { return use.Label == "tester-b" && use.Confirmed && !use.Mixed }
			// 글자 그대로 같은 접두: 응답과 상관없이 지금처럼 귀속한다.
			exact := hdr("Authorization", tc.confirmed+tok("two"))
			if tr.AccountOf(exact) != "tester-b" || !confirmed(tr.SessionOf(exact)) || !confirmed(tr.SessionOfAccepted(exact)) {
				t.Fatal("확인된 방식 그대로 실린 다시 로그인 세션이 귀속 안 됨")
			}
			for prefix, want := range tc.notation {
				h := hdr("Authorization", prefix+tok("two"))
				// 응답을 모르거나 대상이 자격을 거부한 요청: 표기가 다르면 귀속하지 않는다.
				if got := tr.AccountOf(h); got != "" {
					t.Fatalf("접두 %q: 응답 근거 없이 귀속함 %q", prefix, got)
				}
				if use := tr.SessionOf(h); use.Confirmed {
					t.Fatalf("접두 %q: 응답 근거 없이 확인함 %+v", prefix, use)
				}
				// 대상이 자격을 거부하지 않은 요청: 표기만 다른 접두일 때만 귀속한다.
				if got := confirmed(tr.SessionOfAccepted(h)); got != want {
					t.Fatalf("접두 %q: 거부 아닌 응답에서 귀속=%v, 기대 %v", prefix, got, want)
				}
			}
			// 헤더가 다르면 접두가 같아도, 응답이 거부가 아니어도 귀속하지 않는다. 쿠키로 실은 토큰도 같다.
			for name, h := range map[string]http.Header{
				"다른 헤더":      hdr("X-Auth-Token", tc.confirmed+tok("two")),
				"메타데이터 헤더":   hdr("X-Trace-Context", "Bearer "+tok("two")),
				"쿠키":         hdr("Cookie", "auth_token="+tok("two")),
				"토큰 뒤 덧붙은 값": hdr("Authorization", tc.confirmed+tok("two")+"x"),
				"다른 토큰":      hdr("Authorization", "Bearer "+tok("other")),
			} {
				if use := tr.SessionOfAccepted(h); use.Confirmed {
					t.Fatalf("%s: 귀속함 %+v", name, use)
				}
			}
			// 귀속은 다시 로그인 시도의 판정을 바꾸지 않는다.
			if r := rec.last("exploration-2"); r.Outcome != OutcomeUnconfirmed || r.ConsecutiveFailures != 0 {
				t.Fatalf("귀속 뒤 행이 바뀜: %+v", r)
			}
		})
	}
}

// 앞선 성공이 없는 계정의 미확인 세션은 접두 표기·응답과 상관없이 귀속하지 않는다(다시 로그인 예외의 조건은 그대로).
func TestTokenNotationNeedsEarlierSuccess(t *testing.T) {
	tr, rec := newTracker(t, false)
	tok := "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1c2VyMiJ9.Zmlyc3Rjb250YWN0"
	req := Request{Method: "POST", Path: "/users/v1/login", ContentType: "application/json", Body: []byte(`{"username":"user2","password":"bravo-pass-2"}`), Header: http.Header{}}
	p := tr.Prepare(req, true)
	tr.Complete(p, "1", req, Response{Status: 200, Header: hdr("Content-Type", "application/json"), Body: []byte(`{"auth_token":"` + tok + `"}`)})
	if r := rec.last("exploration-1"); r.Outcome != OutcomeUnconfirmed {
		t.Fatalf("첫 로그인: %+v", r)
	}
	for _, prefix := range []string{"", "Bearer "} {
		h := hdr("Authorization", prefix+tok)
		if got := tr.AccountOf(h); got != "" || tr.SessionOfAccepted(h).Confirmed {
			t.Fatalf("접두 %q: 성공 없는 계정의 미확인 세션을 귀속함 %q", prefix, got)
		}
	}
}

// Refused는 대상이 자격을 거부한 응답(401·403·로그인 화면으로 돌려보냄·로그인 화면)을 가른다.
func TestRefusedResponse(t *testing.T) {
	tr, _ := newTracker(t, false)
	// 세션 없는 /login 응답에 비밀번호 칸이 있어 로그인 화면 경로로 알려진다.
	tr.Observe(get("/login"), html(200, loginPage))
	for name, tc := range map[string]struct {
		resp Response
		want bool
	}{
		"401":        {Response{Status: 401, Header: http.Header{}}, true},
		"403":        {Response{Status: 403, Header: http.Header{}}, true},
		"로그인 화면으로":   {redirect("/login"), true},
		"로그인 화면 본문":  {html(200, loginPage), true},
		"200":        {Response{Status: 200, Header: hdr("Content-Type", "application/json"), Body: []byte(`{"ok":true}`)}, false},
		"404":        {Response{Status: 404, Header: http.Header{}}, false},
		"500":        {Response{Status: 500, Header: http.Header{}}, false},
		"다른 곳으로 302": {redirect("/dashboard"), false},
	} {
		if got := tr.Refused(get("/books/v1/x"), tc.resp); got != tc.want {
			t.Fatalf("%s: Refused=%v, 기대 %v", name, got, tc.want)
		}
	}
}

func TestSameTokenNotation(t *testing.T) {
	for _, tc := range []struct {
		confirmed, sent string
		want            bool
	}{
		{"", "Bearer ", true}, {"Bearer ", "", true},
		// 글자 그대로 같은 접두는 표기 차이가 아니다(부르는 쪽이 따로 본다).
		{"", "", false}, {"Bearer ", "Bearer ", false}, {"token=", "token=", false},
		{"Bearer ", "bearer ", false}, {"", "bearer ", false}, {"", "BEARER ", false}, {"bearer ", "", false},
		{"", "Token ", false}, {"Token ", "", false}, {"Token ", "token ", false}, {"", "Basic ", false}, {"", "JWT ", false},
		{"", "X-Anything ", false}, {"", "a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6 ", false},
		{"Bearer ", "Token ", false}, {"Bearer ", "Bearer  ", false}, {"", "Bearer", false}, {"", "token=", false}, {"token=", "", false},
		{"", " ", false}, {"", "Bearer\t", false},
	} {
		if got := sameTokenNotation(tc.confirmed, tc.sent); got != tc.want {
			t.Fatalf("sameTokenNotation(%q, %q) = %v, 기대 %v", tc.confirmed, tc.sent, got, tc.want)
		}
	}
}
