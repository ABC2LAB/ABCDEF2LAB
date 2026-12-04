package exploreboundary

import (
	"net/http"
	"testing"

	"github.com/Autumn-27/artex/exploration"
)

// 계정별 탐색 범위(계약 multi-account-authorization §3): 승인 대상으로 전달한 요청만, 실은 계정 세션별로 센다. 성공 전 세션은
// 미확인, 성공 뒤는 확인으로 세고, 401·403과 서로 다른 경로 수를 따로 센다. 막힌 요청은 세지 않는다.
func TestAccountCoverageCountsForwardedRequestsPerAccount(t *testing.T) {
	s := loginSession(t, exploration.ReadOnly)
	send := func(r Request, res Result) {
		t.Helper()
		d, ticket := s.Admit(t.Context(), r)
		if !d.Forward {
			t.Fatalf("not forwarded: %+v", d)
		}
		ticket.Done(res)
	}
	anon := approved("GET", "/app/home")
	anon.Header = http.Header{}
	send(anon, Result{Status: 302, ResponseReceived: true, ResponseHeader: http.Header{"Location": {"/app/login"}}})
	send(loginPost("user1", "alpha-pass-1"), Result{Status: 302, ResponseReceived: true, ResponseHeader: http.Header{"Location": {"/app/home"}, "Set-Cookie": {"sid=user-session-77; Path=/"}}})
	withSession := func(path string) Request {
		r := approved("GET", path)
		r.Header = http.Header{"Cookie": {"sid=user-session-77"}}
		return r
	}
	// 대조 전 첫 세션 요청이 /app/home 열림이라 이 응답으로 성공이 선다. 성공을 세운 이 요청은 미확인으로 센다(로그인 직후
	// 한 건만으로 explored가 되지 않게, #1052 민준 리뷰 P3-1).
	send(withSession("/app/home"), Result{Status: 200, ResponseReceived: true, ResponseHeader: http.Header{}})
	if got := s.AccountCoverage().Accounts; len(got) != 2 || got[1].Label != "tester-a" || got[1].Requests != 1 || got[1].ConfirmedRequests != 0 {
		t.Fatalf("login contrast request counted as confirmed: %+v", got)
	}
	send(withSession("/app/orders"), Result{Status: 200, ResponseReceived: true, ResponseHeader: http.Header{}})
	send(withSession("/app/settings"), Result{Status: 403, ResponseReceived: true, ResponseHeader: http.Header{}})
	send(withSession("/app/orders"), Result{Status: 200, ResponseReceived: true, ResponseHeader: http.Header{}})
	// 범위 밖 요청은 전달하지 않아 세지 않는다.
	outside := approved("GET", "/outside")
	outside.Header = http.Header{"Cookie": {"sid=user-session-77"}}
	if d, _ := s.Admit(t.Context(), outside); d.Forward {
		t.Fatal("outside request forwarded")
	}
	report := s.AccountCoverage()
	byLabel := map[string]AccountCoverage{}
	for _, a := range report.Accounts {
		byLabel[a.Label] = a
	}
	if got := byLabel["tester-a"]; got.Requests != 4 || got.ConfirmedRequests != 3 || got.Paths != 3 || got.Denied != 1 {
		t.Fatalf("tester-a coverage: %+v", got)
	}
	// 익명 GET과 (세션 없이 보낸) 로그인 POST는 등록 계정 세션이 없다.
	if got := byLabel[""]; got.Requests != 2 || got.ConfirmedRequests != 0 || got.Paths != 2 {
		t.Fatalf("anonymous coverage: %+v", got)
	}
	if report.MixedSessions != 0 || len(report.Accounts) != 2 {
		t.Fatalf("report: %+v", report)
	}
}

// 제어 소켓 account_coverage: 세션의 집계를 그대로 돌려주고, 읽는 쪽은 모순된 수(확인 > 전체 등)를 받지 않는다.
func TestAccountCoverageControlOp(t *testing.T) {
	s := loginSession(t, exploration.ReadOnly)
	m := &Manager{}
	m.current = s
	resp := m.Handle(t.Context(), ControlRequest{Op: OpAccountCoverage, SessionRef: s.binding.SessionRef})
	if !resp.OK || resp.AccountCoverage == nil || len(resp.AccountCoverage.Accounts) != 0 {
		t.Fatalf("control response: %+v", resp)
	}
	if bad := m.Handle(t.Context(), ControlRequest{Op: OpAccountCoverage, SessionRef: "session-other"}); bad.OK {
		t.Fatal("other session answered")
	}
}
