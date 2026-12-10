//go:build linux

package server

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/internal/diagnosticlog"
)

// 빌린 형제 검증 방법으로 한 학습 로그인은 성공·실패 모두 진단 로그 account_auth_checked에 출처 라벨(login_method_from)이
// 붙어 자기 방법 로그인과 구별된다(민준 #1270 조건 3, 계약 model-login-attempts §6-2). 출처 라벨은 송신에 쓰지 않는다.
func TestLearnedReloginLogsBorrowedMethodSource(t *testing.T) {
	target := &csrfTarget{csrf: map[string]string{}, sessions: map[string]bool{}}
	srv := httptest.NewServer(target.handler(t))
	defer srv.Close()
	lease, clock, base := learnedLease(t, srv, 8, "GET", "POST")
	logger, err := diagnosticlog.Create(t.TempDir(), "run", 1, "synthetic-run")
	if err != nil {
		t.Fatal(err)
	}
	ctx := diagnosticlog.With(base, logger)
	learned, ok := lease.AccountBindings().(E2HTTPLearnedRelogin)
	if !ok {
		t.Fatal("세션 저장소가 학습 로그인 재사용을 주지 않음")
	}
	steps := []struct {
		label, from, result string
	}{
		{"tester-a", "tester-b", E2HTTPAuthAuthenticated}, // 빌린 방법 성공
		{"tester-b", "tester-a", E2HTTPAuthLoginFailed},   // 빌린 방법 실패(등록 자격이 틀림)
		{"tester-a", "", E2HTTPAuthAuthenticated},         // 자기 방법
	}
	for i, step := range steps {
		clock.Advance(minSessionRefreshInterval)
		before := len(target.requests())
		res := learned.LearnedRelogin(ctx, E2HTTPLearnedLoginRequest{Label: step.label, Method: csrfMethod(), MaxFailures: 3, MethodFrom: step.from})
		if res.Result != step.result {
			t.Fatalf("로그인 %d 결과 %+v", i, res)
		}
		if got := target.requests()[before:]; len(got) != 2 || got[1] != "POST /allowed/signin" {
			t.Fatalf("로그인 %d 대상 요청 %v(빌린 방법도 그 방법 경로·메서드 그대로)", i, got)
		}
	}
	if logger.Close() != nil {
		t.Fatal("진단 로그 닫기 실패")
	}
	raw, err := os.ReadFile(logger.Path())
	if err != nil {
		t.Fatal(err)
	}
	var events []diagnosticlog.Event
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var event diagnosticlog.Event
		if json.Unmarshal([]byte(line), &event) != nil {
			t.Fatal("invalid diagnostic event")
		}
		if event.Event == "account_auth_checked" {
			events = append(events, event)
		}
	}
	want := []struct{ label, from, status string }{{"tester-a", "tester-b", "succeeded"}, {"tester-b", "tester-a", "failed"}, {"tester-a", "", "succeeded"}}
	if len(events) != len(want) {
		t.Fatalf("계정 인증 이벤트 %d개 %+v", len(events), events)
	}
	for i, w := range want {
		if e := events[i]; e.AccountLabel != w.label || e.LoginMethodFrom != w.from || e.Status != w.status || e.Stage != "e3_confirmation" {
			t.Fatalf("계정 인증 이벤트 %d %+v, 기대 %+v", i, e, w)
		}
	}
}
