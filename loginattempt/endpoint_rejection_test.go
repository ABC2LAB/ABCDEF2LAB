package loginattempt

import (
	"net/http"
	"net/url"
	"testing"
)

// jsonLoginAt은 경로를 모르는 모델이 추측한 경로로 보내는 JSON 로그인이다(12/5 VAmPI 체인 모양).
func jsonLoginAt(path, user, pass string) Request {
	return Request{Method: "POST", Path: path, ContentType: "application/json",
		Body: []byte(`{"username":"` + user + `","password":"` + pass + `"}`), Header: http.Header{}}
}

func status(code int) Response { return Response{Status: code, Header: http.Header{}} }

// 404·405 로그인 응답은 실패로 남기되 연속 실패에 세지 않는다(사용자 결정 2026-12-05). 3번 받아도 계정이 잠기지 않고, 그 뒤
// 401은 지금처럼 1부터 센다.
func TestEndpointRejectionsDoNotLockAccount(t *testing.T) {
	tr, rec := newTracker(t, false)
	for i, c := range []struct {
		path string
		code int
	}{{"/login", 404}, {"/auth", 404}, {"/", 405}} {
		login := jsonLoginAt(c.path, "user2", "bravo-pass-2")
		p := tr.Prepare(login, true)
		if p.Refusal != "" {
			t.Fatalf("%d번째 추측 경로 로그인을 막음: %s", i+1, p.Refusal)
		}
		tr.Complete(p, "x", login, status(c.code))
		r := rec.last("exploration-" + itoa(i+1))
		if r.Outcome != OutcomeFailed || !r.EndpointRejected || r.ConsecutiveFailures != 0 || r.Status != c.code {
			t.Fatalf("%s %d 행 %+v", c.path, c.code, r)
		}
	}
	if got := tr.AccountAuth()["tester-b"]; got != AuthLoginFailed {
		t.Fatalf("로그인 못 한 계정 상태 %s", got)
	}
	login := jsonLoginAt("/users/v1/login", "user2", "bravo-pass-2")
	p := tr.Prepare(login, true)
	if p.Refusal != "" {
		t.Fatalf("404·405 세 번 뒤 계정이 잠김: %s", p.Refusal)
	}
	tr.Complete(p, "y", login, status(401))
	if r := rec.last("exploration-4"); r.EndpointRejected || r.ConsecutiveFailures != 1 {
		t.Fatalf("401 행 %+v", r)
	}
}

// 401은 지금처럼 센다: 같은 아이디 3번이면 넷째는 보내기 전에 막는다.
func TestUnauthorizedStillLocksAccount(t *testing.T) {
	tr, rec := newTracker(t, false)
	for i := 0; i < 3; i++ {
		login := jsonLoginAt("/users/v1/login", "user2", "bravo-pass-2")
		p := tr.Prepare(login, true)
		tr.Complete(p, "x", login, status(401))
		if r := rec.last("exploration-" + itoa(i+1)); r.EndpointRejected || r.ConsecutiveFailures != i+1 {
			t.Fatalf("%d번째 401 행 %+v", i+1, r)
		}
	}
	if p := tr.Prepare(jsonLoginAt("/users/v1/login", "user2", "bravo-pass-2"), true); p.Refusal != RefusalExhausted {
		t.Fatalf("401 세 번 뒤 거부 %q", p.Refusal)
	}
}

// 등록 비밀번호를 실은 요청이 404·405를 MaxEndpointRejections번 받으면 그 계정의 다음 등록 비밀번호 로그인은 보내기 전에
// 막는다. 성공해도 이 수는 0으로 돌리지 않고, 다른 계정·다른 아이디에는 걸리지 않는다. 연속 실패 수도 늘지 않는다.
func TestEndpointRejectionsCapPerAccount(t *testing.T) {
	tr, rec := newTracker(t, false)
	n := 0
	send := func(path, user, pass string, code int) Plan {
		t.Helper()
		login := jsonLoginAt(path, user, pass)
		p := tr.Prepare(login, true)
		n++
		if p.Refusal == "" {
			tr.Complete(p, "x", login, status(code))
		}
		return p
	}
	// 앞에 성공 한 번: 성공은 거절 수를 되돌리지 않는다.
	tr.Observe(get("/me"), status(401))
	ok := jsonLoginAt("/users/v1/login", "user2", "bravo-pass-2")
	p := tr.Prepare(ok, true)
	n++
	tr.Complete(p, "ok", ok, Response{Status: 200, Header: hdr("Content-Type", "application/json"), Body: []byte(`{"auth_token":"tok-abcdefghijklmnop-0001"}`)})
	tr.Observe(get("/me", "Authorization", "Bearer tok-abcdefghijklmnop-0001"), status(200))
	if r := rec.last("exploration-1"); r.Outcome != OutcomeSucceeded {
		t.Fatalf("성공 로그인 %+v", r)
	}
	for i := 0; i < MaxEndpointRejections; i++ {
		code := 404
		if i%2 == 1 {
			code = 405
		}
		if p := send("/guess/"+itoa(i), "user2", "bravo-pass-2", code); p.Refusal != "" {
			t.Fatalf("%d번째 거절 전에 막음: %s", i+1, p.Refusal)
		}
		if r := rec.last("exploration-" + itoa(n)); !r.EndpointRejected || r.ConsecutiveFailures != 0 {
			t.Fatalf("%d번째 거절 행 %+v", i+1, r)
		}
	}
	p = send("/users/v1/login", "user2", "bravo-pass-2", 200)
	if !p.Login || p.Refusal != RefusalEndpointRejections {
		t.Fatalf("%d번째 등록 비밀번호 로그인 판정 %+v", MaxEndpointRejections+1, p)
	}
	if r := rec.last("exploration-" + itoa(n)); r.Transport != TransportNotSent || r.Outcome != OutcomeNotSent ||
		r.Refusal != RefusalEndpointRejections || r.ConsecutiveFailures != 0 || r.AccountLabel != "tester-b" {
		t.Fatalf("거부 행 %+v", r)
	}
	if p := send("/users/v1/login", "user1@owned.test", "alpha-pass-1", 401); p.Refusal != "" {
		t.Fatalf("다른 계정까지 막음: %s", p.Refusal)
	}
	if p := send("/guess/x", "user9", "nope", 404); p.Refusal != "" {
		t.Fatalf("다른 아이디까지 막음: %s", p.Refusal)
	}
}

// 등록 안 된 아이디의 404·405도 연속 실패에 세지 않고(넷째도 보냄), 아이디마다 MaxEndpointRejections번이면 다음 로그인을
// 보내기 전에 막는다(#1135 동찬 리뷰 P2: 어느 상한에도 안 걸려 끝없이 보낼 수 있었음). 다른 아이디·등록 계정에는 걸리지 않고,
// 그 아이디의 401은 연속 실패로 센다.
func TestEndpointRejectionsCapUnregisteredIdentifier(t *testing.T) {
	tr, rec := newTracker(t, false)
	for i := 0; i < MaxEndpointRejections; i++ {
		code := 404
		if i == 3 {
			code = 405
		}
		login := jsonLoginAt("/guess/"+itoa(i), "admin", "admin")
		p := tr.Prepare(login, true)
		if p.Refusal != "" {
			t.Fatalf("등록 안 된 아이디 %d번째를 막음: %s", i+1, p.Refusal)
		}
		tr.Complete(p, "x", login, status(code))
		if r := rec.last("exploration-" + itoa(i+1)); !r.EndpointRejected || r.ConsecutiveFailures != 0 || r.AccountLabel != "" {
			t.Fatalf("%d번째 행 %+v", i+1, r)
		}
	}
	p := tr.Prepare(jsonLoginAt("/users/v1/login", "admin", "admin"), true)
	if !p.Login || p.Refusal != RefusalEndpointRejections {
		t.Fatalf("%d번째 판정 %+v", MaxEndpointRejections+1, p)
	}
	if r := rec.last("exploration-" + itoa(MaxEndpointRejections+1)); r.Transport != TransportNotSent || r.Refusal != RefusalEndpointRejections || r.ConsecutiveFailures != 0 {
		t.Fatalf("거부 행 %+v", r)
	}
	if p := tr.Prepare(jsonLoginAt("/users/v1/login", "user2", "bravo-pass-2"), true); p.Refusal != "" {
		t.Fatalf("등록 계정까지 막음: %s", p.Refusal)
	}
	for i := 0; i < 3; i++ {
		login := jsonLoginAt("/users/v1/login", "guest", "guest")
		p := tr.Prepare(login, true)
		if p.Refusal != "" {
			t.Fatalf("다른 아이디 %d번째를 막음: %s", i+1, p.Refusal)
		}
		tr.Complete(p, "y", login, status(401))
	}
	if p := tr.Prepare(jsonLoginAt("/users/v1/login", "guest", "guest"), true); p.Refusal != RefusalExhausted {
		t.Fatalf("등록 안 된 아이디 401 세 번 뒤 거부 %q", p.Refusal)
	}
}

// 탐색 단계의 404·405는 진단 단계에서도 연속 실패가 아니고, 계정의 거절 수는 이어진다(회차당).
func TestSeedCarriesEndpointRejections(t *testing.T) {
	explore, rec := newTracker(t, false)
	for i := 0; i < MaxEndpointRejections; i++ {
		login := jsonLoginAt("/guess/"+itoa(i), "user2", "bravo-pass-2")
		p := explore.Prepare(login, true)
		explore.Complete(p, "x", login, status(404))
	}
	for i := 0; i < 2; i++ {
		login := jsonLoginAt("/guess/"+itoa(i), "user1@owned.test", "alpha-pass-1")
		p := explore.Prepare(login, true)
		explore.Complete(p, "x", login, status(405))
	}
	origin, _ := url.Parse("http://target.test:4000")
	diag, err := New(Config{RunRef: "run-1", Stage: StageDiagnosis, Origin: origin, Accounts: testAccounts, MaxConsecutiveFailures: 3, MaxContrastProbes: 3, TokenMinBytes: 16})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < MaxEndpointRejections; i++ {
		login := jsonLoginAt("/guess/"+itoa(i), "admin", "admin")
		p := explore.Prepare(login, true)
		explore.Complete(p, "x", login, status(404))
	}
	// 한 시도의 행이 기록에 여러 번 있어도(결과가 바뀔 때마다 덧붙임) 거절 수는 시도마다 한 번이다. 같은 행을 두 번 넘겨도
	// 절반(5번)을 이어받은 아이디는 5번 더 보낸다.
	for i := 0; i < MaxEndpointRejections/2; i++ {
		login := jsonLoginAt("/guess/"+itoa(i), "guest", "guest")
		p := explore.Prepare(login, true)
		explore.Complete(p, "x", login, status(404))
	}
	diag.Seed(append(append([]Row{}, rec.rows...), rec.rows...))
	for i := 0; i < MaxEndpointRejections-MaxEndpointRejections/2; i++ {
		login := jsonLoginAt("/more/"+itoa(i), "guest", "guest")
		p := diag.Prepare(login, true)
		if p.Refusal != "" {
			t.Fatalf("이어받은 거절 수를 시도보다 많이 셈: %d번째 %s", i+1, p.Refusal)
		}
		diag.Complete(p, "z", login, status(404))
	}
	if p := diag.Prepare(jsonLoginAt("/users/v1/login", "guest", "guest"), true); p.Refusal != RefusalEndpointRejections {
		t.Fatalf("이어받은 거절 수와 합쳐 상한: %q", p.Refusal)
	}
	if p := diag.Prepare(jsonLoginAt("/users/v1/login", "admin", "admin"), true); p.Refusal != RefusalEndpointRejections {
		t.Fatalf("등록 안 된 아이디의 탐색 거절 수를 잇지 않음: %q", p.Refusal)
	}
	if p := diag.Prepare(jsonLoginAt("/users/v1/login", "user2", "bravo-pass-2"), true); p.Refusal != RefusalEndpointRejections {
		t.Fatalf("탐색 거절 수를 잇지 않음: %q", p.Refusal)
	}
	login := jsonLoginAt("/users/v1/login", "user1@owned.test", "alpha-pass-1")
	p := diag.Prepare(login, true)
	if p.Refusal != "" {
		t.Fatalf("거절 2번인 계정을 막음: %s", p.Refusal)
	}
	diag.Complete(p, "y", login, status(401))
	if r, ok := diag.Result(p); !ok || r.ConsecutiveFailures != 1 {
		t.Fatalf("탐색 405를 연속 실패로 이음: %+v", r)
	}
}
