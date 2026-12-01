package server

import (
	"net/url"
	"testing"

	"github.com/Autumn-27/artex/loginattempt"
)

// 모델 로그인 회차에서 탐색 중 모델이 로그인에 성공한 계정은 세션이 진단으로 넘어오지 않는다(기록 행만 인계). 화면 상태는
// 판정기 값(model-login-attempts.md §4 표) 그대로 authenticated이고, 확정 단계용은 결속된 세션이 없으니 session_not_found다
// (2026-12-01 NodeGoat 실제 회차: user1이 진단 시작부터 끝까지 session_not_found로 보였다). 프로그램 인증 준비 결과가 있는
// 계정은 지금처럼 세션이 없으면 session_not_found다.
func TestAccountAuthNowKeepsModelLoginJudgement(t *testing.T) {
	run := "synthetic-run"
	origin, _ := url.Parse("http://target.test:4000")
	tracker, err := loginattempt.New(loginattempt.Config{RunRef: run, Stage: loginattempt.StageDiagnosis, Origin: origin,
		Accounts:               []loginattempt.Account{{Label: "tester-a", Username: "user-a", Password: "alpha-pass-1"}, {Label: "tester-b", Username: "user-b", Password: "bravo-pass-2"}},
		MaxConsecutiveFailures: 3, MaxContrastProbes: 3, TokenMinBytes: 16})
	if err != nil {
		t.Fatal(err)
	}
	tracker.Seed([]loginattempt.Row{{Schema: loginattempt.Schema, AttemptRef: "exploration-1", RunRef: run, Stage: loginattempt.StageExploration,
		AccountLabel: "tester-a", Identifier: "user-a", Outcome: loginattempt.OutcomeSucceeded}})
	runtime := &E2HTTPRuntime{
		options:       E2HTTPRuntimeOptions{Expected: E2HTTPExpectedBinding{RunRef: run}},
		loginAttempts: tracker,
		task:          &e2HTTPRuntimeTask{lease: &E2HTTPRunOptions{sessionStore: newE2HTTPSessionStore(nil, run, nil)}, validLease: true},
	}
	auth, ok := runtime.AccountAuthNow()
	if !ok || auth["tester-a"] != E2HTTPAuthAuthenticated || auth["tester-b"] != loginattempt.AuthNotAttempted {
		t.Fatalf("모델 로그인 판정이 덮임: %v %t", auth, ok)
	}
	if got := runtime.AccountAuthForE3()["tester-a"]; got != E2HTTPAuthSessionNotFound {
		t.Fatalf("확정 단계는 결속된 세션이 없으면 쓰지 않아야 함: %s", got)
	}
	runtime.accountAuth = map[string]string{"tester-b": E2HTTPAuthAuthenticated}
	if auth, ok := runtime.AccountAuthNow(); !ok || auth["tester-b"] != E2HTTPAuthSessionNotFound || auth["tester-a"] != E2HTTPAuthAuthenticated {
		t.Fatalf("프로그램 인증 준비 계정의 세션 덮기가 바뀜: %v", auth)
	}
}

// 모델 로그인 판정기가 없는 회차(프로그램 로그인 결속·선택 후보 검증·판정 설정 없는 정책)는 지금처럼 세션을 잃은 계정을
// session_not_found로 덮는다(#936, #1042 재상 봇·동찬 P2: 처음 authenticated → 지금 세션 없음).
func TestAccountAuthNowWithoutTrackerStillDowngradesLostSession(t *testing.T) {
	run := "synthetic-run"
	runtime := &E2HTTPRuntime{
		options:     E2HTTPRuntimeOptions{Expected: E2HTTPExpectedBinding{RunRef: run}},
		accountAuth: map[string]string{"tester-a": E2HTTPAuthAuthenticated, "tester-b": E2HTTPAuthLoginFailed},
		task:        &e2HTTPRuntimeTask{lease: &E2HTTPRunOptions{sessionStore: newE2HTTPSessionStore(nil, run, nil)}, validLease: true},
	}
	auth, ok := runtime.AccountAuthNow()
	if !ok || auth["tester-a"] != E2HTTPAuthSessionNotFound || auth["tester-b"] != E2HTTPAuthLoginFailed {
		t.Fatalf("판정기 없는 회차의 세션 상실이 덮이지 않음: %v %t", auth, ok)
	}
	if got := runtime.AccountAuthForE3()["tester-a"]; got != E2HTTPAuthSessionNotFound {
		t.Fatalf("확정 단계도 세션 없음이어야 함: %s", got)
	}
}
