package loginattempt

import (
	"net/http"
	"net/url"
	"testing"
	"time"
)

func availability(tr *Tracker) map[string]AccountAvailability {
	out := map[string]AccountAvailability{}
	for _, a := range tr.AccountAvailability() {
		out[a.Label] = a
	}
	return out
}

// 계정 가용성(이룰 수 없는 목표 닫기의 입력, 계약 §5-1): 세션을 한 번 얻은 계정은 그 뒤 잠겨도 인증 가능으로 센다. 잠김은
// 같은 아이디 연속 실패 상한 또는 등록 비밀번호 404·405 상한이고, 처음 잠긴 순간에만 한 번 알린다.
func TestAccountAvailabilityKeepsEverAuthenticated(t *testing.T) {
	origin, _ := url.Parse("http://target.test:4000")
	locks := 0
	tr, err := New(Config{RunRef: "run-1", Stage: StageDiagnosis, Origin: origin, Accounts: testAccounts, MaxConsecutiveFailures: 3,
		MaxContrastProbes: 3, TokenMinBytes: 16, Now: func() time.Time { return time.Unix(1700000000, 0) }, Sink: func(Row) {},
		OnAccountLocked: func() { locks++ }})
	if err != nil {
		t.Fatal(err)
	}
	if got := availability(tr); len(got) != 2 || !got["tester-a"].Authenticatable() || !got["tester-b"].Authenticatable() || got["tester-a"].Locked || got["tester-a"].EverAuthenticated {
		t.Fatalf("처음 가용성 %+v", got)
	}
	// tester-b: 로그인 성공(토큰 대조)
	jsonResp := func(s string) Response {
		return Response{Status: 200, Header: hdr("Content-Type", "application/json"), Body: []byte(s)}
	}
	good := jsonLoginAt("/users/v1/login", "user2", "bravo-pass-2")
	p := tr.Prepare(good, true)
	tok := "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1c2VyMiJ9.c2lnbmF0dXJlLXZhbHVl"
	tr.Complete(p, "1", good, jsonResp(`{"auth_token":"`+tok+`","status":"success"}`))
	tr.Observe(get("/users/v1/me", "Authorization", "Bearer "+tok), jsonResp(`{"data":{}}`))
	tr.Observe(get("/users/v1/me"), Response{Status: 401, Header: http.Header{}})
	if got := availability(tr)["tester-b"]; !got.EverAuthenticated || got.Locked {
		t.Fatalf("성공 뒤 tester-b %+v", got)
	}
	// 그 뒤 tester-b가 틀린 결과로 세 번 실패해 잠겨도 인증 가능으로 센다.
	for i := 0; i < 3; i++ {
		bad := jsonLoginAt("/users/v1/login", "user2", "bravo-pass-2")
		p := tr.Prepare(bad, true)
		tr.Complete(p, "b"+itoa(i), bad, status(401))
	}
	if got := availability(tr)["tester-b"]; !got.EverAuthenticated || !got.Locked || !got.Authenticatable() {
		t.Fatalf("성공 뒤 잠긴 tester-b %+v", got)
	}
	if locks != 1 {
		t.Fatalf("tester-b 잠김 알림 %d번", locks)
	}
	// tester-a: 세션 없이 연속 실패 세 번이면 잠기고 인증 불가다. 알림은 처음 잠긴 순간 한 번이다.
	for i := 0; i < 3; i++ {
		bad := jsonLoginAt("/users/v1/login", "user1@owned.test", "alpha-pass-1")
		p := tr.Prepare(bad, true)
		tr.Complete(p, "a"+itoa(i), bad, status(401))
	}
	if got := availability(tr)["tester-a"]; got.EverAuthenticated || !got.Locked || got.Authenticatable() {
		t.Fatalf("잠긴 tester-a %+v", got)
	}
	if locks != 2 {
		t.Fatalf("tester-a 잠김 알림: 모두 %d번", locks)
	}
	// 잠긴 뒤 보내기 전 거부는 새 잠김이 아니다.
	refused := jsonLoginAt("/users/v1/login", "user1@owned.test", "alpha-pass-1")
	tr.Complete(tr.Prepare(refused, true), "a9", refused, status(401))
	if locks != 2 {
		t.Fatalf("이미 잠긴 계정을 다시 알림: %d번", locks)
	}
}

// 등록 비밀번호로 보낸 404·405가 상한(MaxEndpointRejections)에 닿아도 잠김이다. 상한 전에는 잠김이 아니다.
func TestAccountAvailabilityEndpointRejectionLock(t *testing.T) {
	origin, _ := url.Parse("http://target.test:4000")
	locks := 0
	tr, err := New(Config{RunRef: "run-1", Stage: StageDiagnosis, Origin: origin, Accounts: testAccounts, MaxConsecutiveFailures: 3,
		MaxContrastProbes: 3, TokenMinBytes: 16, Now: func() time.Time { return time.Unix(1700000000, 0) }, Sink: func(Row) {},
		OnAccountLocked: func() { locks++ }})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < MaxEndpointRejections; i++ {
		if got := availability(tr)["tester-b"]; got.Locked || locks != 0 {
			t.Fatalf("%d번째 404 전에 잠김 %+v (알림 %d)", i+1, got, locks)
		}
		login := jsonLoginAt("/guess"+itoa(i), "user2", "bravo-pass-2")
		tr.Complete(tr.Prepare(login, true), "r"+itoa(i), login, status(404))
	}
	if got := availability(tr)["tester-b"]; !got.Locked || got.Authenticatable() || locks != 1 {
		t.Fatalf("404 상한 뒤 %+v (알림 %d)", got, locks)
	}
	if got := availability(tr)["tester-a"]; got.Locked {
		t.Fatalf("다른 계정까지 잠김 %+v", got)
	}
}

// 탐색 단계 기록을 이어받아(Seed) 이미 잠긴 계정·성공한 계정도 가용성에 들어간다.
func TestAccountAvailabilitySeededRows(t *testing.T) {
	origin, _ := url.Parse("http://target.test:4000")
	var rows []Row
	explore, err := New(Config{RunRef: "run-1", Stage: StageExploration, Origin: origin, Accounts: testAccounts, MaxConsecutiveFailures: 3,
		MaxContrastProbes: 3, TokenMinBytes: 16, Now: func() time.Time { return time.Unix(1700000000, 0) }, Sink: func(r Row) { rows = append(rows, r) }})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		bad := jsonLoginAt("/users/v1/login", "user1@owned.test", "alpha-pass-1")
		explore.Complete(explore.Prepare(bad, true), "a"+itoa(i), bad, status(401))
	}
	// tester-b는 탐색에서 로그인에 성공한 뒤 세 번 실패해 잠겼다. 이어받아도 세션을 얻은 적이 있어 인증 가능이다.
	jsonResp := func(s string) Response {
		return Response{Status: 200, Header: hdr("Content-Type", "application/json"), Body: []byte(s)}
	}
	good := jsonLoginAt("/users/v1/login", "user2", "bravo-pass-2")
	tok := "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1c2VyMiJ9.c2lnbmF0dXJlLXZhbHVl"
	explore.Complete(explore.Prepare(good, true), "b0", good, jsonResp(`{"auth_token":"`+tok+`","status":"success"}`))
	explore.Observe(get("/users/v1/me", "Authorization", "Bearer "+tok), jsonResp(`{"data":{}}`))
	explore.Observe(get("/users/v1/me"), Response{Status: 401, Header: http.Header{}})
	for i := 1; i <= 3; i++ {
		bad := jsonLoginAt("/users/v1/login", "user2", "bravo-pass-2")
		explore.Complete(explore.Prepare(bad, true), "b"+itoa(i), bad, status(401))
	}
	if got := availability(explore)["tester-b"]; !got.EverAuthenticated || !got.Locked {
		t.Fatalf("탐색 tester-b %+v", got)
	}
	locks := 0
	diag, err := New(Config{RunRef: "run-1", Stage: StageDiagnosis, Origin: origin, Accounts: testAccounts, MaxConsecutiveFailures: 3,
		MaxContrastProbes: 3, TokenMinBytes: 16, Now: func() time.Time { return time.Unix(1700000001, 0) }, Sink: func(Row) {},
		OnAccountLocked: func() { locks++ }})
	if err != nil {
		t.Fatal(err)
	}
	diag.Seed(rows)
	if got := availability(diag)["tester-a"]; !got.Locked || got.Authenticatable() || locks != 1 {
		t.Fatalf("이어받은 잠김 %+v (알림 %d)", got, locks)
	}
	if got := availability(diag)["tester-b"]; !got.EverAuthenticated || !got.Locked || !got.Authenticatable() {
		t.Fatalf("이어받은 성공 뒤 잠김 %+v", got)
	}
}
