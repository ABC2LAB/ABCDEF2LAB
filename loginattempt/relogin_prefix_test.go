package loginattempt

import (
	"net/http"
	"testing"
)

// 12/7 체인(d15dae17) VAmPI 책 BOLA 후보 19의 모양(합성): 계정의 앞선 성공 로그인은 토큰을 `Authorization: <토큰>`(접두 없음)으로
// 실어 확인됐고, 같은 계정이 다시 로그인해 받은 새 토큰은 `Authorization: Bearer <토큰>`으로 실었다. 같은 헤더에 같은 토큰
// 자리인데 표기(접두 유무)만 달라 다시 로그인 귀속에서 빠졌고, 그 세션으로 보낸 생성·조회 요청이 계정에 붙지 않아 다른 계정
// 조회에 교차 계정 짝 표시가 실리지 않았다(사용자 결정 2026-12-07).
func TestAccountOfReloginTokenPrefixNotation(t *testing.T) {
	login := func(user, pass string) Request {
		return Request{Method: "POST", Path: "/users/v1/login", ContentType: "application/json", Body: []byte(`{"username":"` + user + `","password":"` + pass + `"}`), Header: http.Header{}}
	}
	jsonResp := func(s string) Response {
		return Response{Status: 200, Header: hdr("Content-Type", "application/json"), Body: []byte(s)}
	}
	tok := func(n string) string { return "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1c2VyMiJ9." + n + "c2lnbmF0dXJl" }
	for _, tc := range []struct {
		name      string
		confirmed string // 앞선 성공이 토큰 앞에 붙인 접두
		sent      map[string]bool
	}{
		{"앞선 성공은 접두 없음", "", map[string]bool{
			"": true, "Bearer ": true, "bearer ": true, "BEARER ": true, "Token ": true,
			"Bearer  ": false, "Bearer": false, "token=": false, "Bearer x ": false, " ": false,
		}},
		{"앞선 성공은 Bearer", "Bearer ", map[string]bool{
			"Bearer ": true, "": true, "bearer ": true, "BEARER ": true,
			"Token ": false, "JWT ": false, "Bearer  ": false, "token=": false, "Bearer-x": false,
		}},
		{"앞선 성공은 방식 표기가 아닌 접두", "token=", map[string]bool{
			"token=": true, "": false, "Bearer ": false, "Token=": false,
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
			for prefix, want := range tc.sent {
				got := tr.AccountOf(hdr("Authorization", prefix+tok("two")))
				if (got == "tester-b") != want || got != "" && got != "tester-b" {
					t.Fatalf("접두 %q: 귀속 %q, 기대 귀속=%v", prefix, got, want)
				}
			}
			// 헤더가 다르면 접두가 같아도 귀속하지 않는다. 쿠키로 실은 토큰도 같다.
			for name, h := range map[string]http.Header{
				"다른 헤더":      hdr("X-Auth-Token", tc.confirmed+tok("two")),
				"메타데이터 헤더":   hdr("X-Trace-Context", "Bearer "+tok("two")),
				"쿠키":         hdr("Cookie", "auth_token="+tok("two")),
				"토큰 뒤 덧붙은 값": hdr("Authorization", tc.confirmed+tok("two")+"x"),
				"다른 토큰":      hdr("Authorization", "Bearer "+tok("other")),
			} {
				if got := tr.AccountOf(h); got != "" {
					t.Fatalf("%s: 귀속함 %q", name, got)
				}
			}
			// 귀속은 다시 로그인 시도의 판정을 바꾸지 않는다.
			if r := rec.last("exploration-2"); r.Outcome != OutcomeUnconfirmed || r.ConsecutiveFailures != 0 {
				t.Fatalf("귀속 뒤 행이 바뀜: %+v", r)
			}
		})
	}
}

// 앞선 성공이 없는 계정의 미확인 세션은 접두 표기와 상관없이 귀속하지 않는다(다시 로그인 예외의 조건은 그대로).
func TestAccountOfTokenPrefixNeedsEarlierSuccess(t *testing.T) {
	tr, rec := newTracker(t, false)
	tok := "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1c2VyMiJ9.Zmlyc3Rjb250YWN0"
	req := Request{Method: "POST", Path: "/users/v1/login", ContentType: "application/json", Body: []byte(`{"username":"user2","password":"bravo-pass-2"}`), Header: http.Header{}}
	p := tr.Prepare(req, true)
	tr.Complete(p, "1", req, Response{Status: 200, Header: hdr("Content-Type", "application/json"), Body: []byte(`{"auth_token":"` + tok + `"}`)})
	if r := rec.last("exploration-1"); r.Outcome != OutcomeUnconfirmed {
		t.Fatalf("첫 로그인: %+v", r)
	}
	for _, prefix := range []string{"", "Bearer "} {
		if got := tr.AccountOf(hdr("Authorization", prefix+tok)); got != "" {
			t.Fatalf("접두 %q: 성공 없는 계정의 미확인 세션을 귀속함 %q", prefix, got)
		}
	}
}

func TestSameTokenPrefix(t *testing.T) {
	for _, tc := range []struct {
		confirmed, sent string
		want            bool
	}{
		{"", "", true}, {"Bearer ", "Bearer ", true}, {"", "Bearer ", true}, {"Bearer ", "", true}, {"Bearer ", "bearer ", true},
		{"Token ", "token ", true}, {"token=", "token=", true}, {"X-1 ", "x-1 ", true},
		{"Bearer ", "Token ", false}, {"Bearer ", "Bearer  ", false}, {"", "token=", false}, {"token=", "", false},
		{"", " ", false}, {"", "1abc ", false}, {"", "a b ", false}, {"", "Bearer\t", false}, {"", "베어러 ", false},
	} {
		if got := sameTokenPrefix(tc.confirmed, tc.sent); got != tc.want {
			t.Fatalf("sameTokenPrefix(%q, %q) = %v, 기대 %v", tc.confirmed, tc.sent, got, tc.want)
		}
	}
}
