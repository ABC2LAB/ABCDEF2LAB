package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/exploreboundary"
	"github.com/Autumn-27/artex/loginattempt"
)

// 탐색 로그인 요약 v2(계약 multi-account-authorization §3): 로그인 결과와 그 계정으로 실제 탐색했는지를 따로 적는다. 확인된 세션
// 요청이 있어야 탐색한 것이고, 범위를 못 읽거나 로그인 인계가 없으면 모르는 것으로 남긴다.
func TestBuildLoginSummaryAccountStates(t *testing.T) {
	creds := []agent.E2HTTPAccountCredential{
		{Label: "admin-user", Role: "admin"}, {Label: "member-a", Role: "member"}, {Label: "member-b", Role: "member"}, {Label: "plain-c"}, {Label: "failed-d"},
	}
	auth := map[string]string{"admin-user": loginattempt.AuthAuthenticated, "member-a": loginattempt.AuthAuthenticated,
		"member-b": loginattempt.AuthUnconfirmed, "plain-c": loginattempt.AuthAuthenticated, "failed-d": loginattempt.AuthLoginFailed}
	coverage := &exploreboundary.AccountCoverageReport{MixedSessions: 2, Accounts: []exploreboundary.AccountCoverage{
		{Label: "", Requests: 30, Paths: 12},
		{Label: "admin-user", Requests: 10, ConfirmedRequests: 9, Paths: 6, Denied: 0},
		{Label: "member-a", Requests: 8, ConfirmedRequests: 8, Paths: 5, Denied: 2},
		{Label: "member-b", Requests: 4, ConfirmedRequests: 0, Paths: 3},
	}}
	s := buildLoginSummary(auth, creds, coverage, explorationOutcome{Status: "COMPLETED", Reason: "completed"})
	want := map[string]struct{ role, auth, state string }{
		"admin-user": {"admin", loginattempt.AuthAuthenticated, explorationAccountExplored},
		"member-a":   {"member", loginattempt.AuthAuthenticated, explorationAccountExplored},
		"member-b":   {"member", loginattempt.AuthUnconfirmed, explorationAccountUnconfirmed},
		// 로그인은 성공했지만 그 세션으로 보낸 요청이 없다: 탐색 완료가 아니다.
		"plain-c":  {"", loginattempt.AuthAuthenticated, explorationAccountNotExplored},
		"failed-d": {"", loginattempt.AuthLoginFailed, explorationAccountNotExplored},
	}
	for label, w := range want {
		got := s.Accounts[label]
		if got.Role != w.role || got.Auth != w.auth || got.State != w.state {
			t.Errorf("%s: %+v", label, got)
		}
	}
	if s.Format != loginSummaryFormat || !s.CoverageKnown || s.MixedSessions != 2 || s.Anonymous == nil || s.Anonymous.Requests != 30 || s.Exploration["member-a"] != loginattempt.AuthAuthenticated {
		t.Fatalf("summary: %+v", s)
	}
	// 탐색이 상한으로 일찍 끝나면 탐색한 계정은 일부 탐색, 요청이 없던 계정은 예산 부족으로 미실행이다.
	capped := buildLoginSummary(auth, creds, coverage, explorationOutcome{Status: "PARTIAL", Reason: "cap_exhausted"})
	if capped.Accounts["admin-user"].State != explorationAccountPartial || capped.Accounts["plain-c"].State != explorationAccountBudget {
		t.Fatalf("capped: %+v", capped.Accounts)
	}
	// 범위를 못 읽으면 모름, 로그인 인계가 없으면 인증 결과도 모름이다.
	unknown := buildLoginSummary(nil, creds, nil, explorationOutcome{Status: "COMPLETED", Reason: "completed"})
	if a := unknown.Accounts["admin-user"]; unknown.CoverageKnown || a.State != explorationAccountUnknown || a.Auth != loginSummaryAuthUnavailable {
		t.Fatalf("unknown: %+v", unknown)
	}
	notRun := buildLoginSummary(auth, creds, &exploreboundary.AccountCoverageReport{}, explorationOutcome{Status: "NOT_RUN", Reason: "boundary_unavailable"})
	if notRun.Accounts["member-a"].State != explorationAccountNotRun {
		t.Fatalf("not run: %+v", notRun.Accounts)
	}
}

// 이전 요약 파일이 남아 있어도 새 인계가 실패하면 인증 상태를 그 파일에서 되살리지 않는다.
func TestLoginSummaryHandoverFailureDoesNotReuseStaleAuth(t *testing.T) {
	dir := t.TempDir()
	if err := writeLoginSummary(dir, loginSummary{Format: loginSummaryFormat, Exploration: map[string]string{"member-a": loginattempt.AuthAuthenticated}}); err != nil {
		t.Fatal(err)
	}
	ok, auth := handOverExplorationLogins(dir, func() ([]loginattempt.Row, uint64, error) {
		return nil, 0, errors.New("boundary unavailable")
	}, []string{"member-a"})
	if ok || auth != nil {
		t.Fatalf("실패 인계가 인증 결과를 냄: %v %+v", ok, auth)
	}
	creds := []agent.E2HTTPAccountCredential{{Label: "member-a", Role: "member"}}
	s := buildLoginSummary(auth, creds, nil, explorationOutcome{Status: "PARTIAL", Reason: "boundary_unavailable"})
	if a := s.Accounts["member-a"]; a.Auth != loginSummaryAuthUnavailable || a.State != explorationAccountUnknown || len(s.Exploration) != 0 {
		t.Fatalf("오래된 인증 요약 재사용: %+v", s)
	}
}

// 요약 파일은 0600이고 v2의 탐색 로그인 결과를 보존한다.
func TestLoginSummaryRoundTrip(t *testing.T) {
	dir := t.TempDir()
	if err := writeLoginSummary(dir, loginSummary{Format: loginSummaryFormat, Exploration: map[string]string{"member-a": loginattempt.AuthAuthenticated}}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, loginSummaryFile))
	if err != nil {
		t.Fatal(err)
	}
	var got loginSummary
	if err := json.Unmarshal(raw, &got); err != nil || got.Format != loginSummaryFormat || got.Exploration["member-a"] != loginattempt.AuthAuthenticated {
		t.Fatalf("summary: %+v %v", got, err)
	}
	info, err := os.Stat(filepath.Join(dir, loginSummaryFile))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode: %v %v", info, err)
	}
}
