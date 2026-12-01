//go:build linux

package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/loginattempt"
)

// 진단 Worker 지침에 넣을 탐색 로그인 모양은 같은 회차 인계 기록에서 탐색 단계·등록 계정·성공(시도마다 마지막 행)만
// 고르고 계정마다 마지막 성공 하나다(계약 docs/contracts/model-login-attempts.md §6-4). 값 칸(아이디)은 옮기지 않는다.
func TestE2HTTPExplorationLearnedLoginsPickLastSucceededPerAccount(t *testing.T) {
	dir := t.TempDir()
	row := func(ref, stage, label, outcome, path string) loginattempt.Row {
		return loginattempt.Row{Schema: loginattempt.Schema, AttemptRef: ref, Stage: stage, AccountLabel: label, Identifier: label + "@owned.test",
			Method: "POST", Path: path, Format: loginattempt.FormatForm, IdentifierField: "userName", PasswordField: "password",
			OtherFields: []string{"_csrf"}, FieldsFromResponse: []string{"_csrf"}, Outcome: outcome}
	}
	rows := []loginattempt.Row{
		row("exploration-1", loginattempt.StageExploration, "user1", loginattempt.OutcomeUnconfirmed, "/login"),
		row("exploration-1", loginattempt.StageExploration, "user1", loginattempt.OutcomeSucceeded, "/login"),
		// 시도마다 마지막 행만 본다: 성공했다가 대조로 실패가 된 시도는 고르지 않는다.
		row("exploration-2", loginattempt.StageExploration, "user2", loginattempt.OutcomeSucceeded, "/login"),
		row("exploration-2", loginattempt.StageExploration, "user2", loginattempt.OutcomeFailed, "/login"),
		row("exploration-3", loginattempt.StageExploration, "ghost", loginattempt.OutcomeSucceeded, "/login"),
		row("diagnosis-1", loginattempt.StageDiagnosis, "user2", loginattempt.OutcomeSucceeded, "/login"),
		row("exploration-4", loginattempt.StageExploration, "user1", loginattempt.OutcomeSucceeded, "/session"),
	}
	var b strings.Builder
	for _, r := range rows {
		raw, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(raw)
		b.WriteByte('\n')
	}
	if err := os.WriteFile(filepath.Join(dir, E2HTTPLoginAttemptsFile), []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	credentials := []agent.E2HTTPAccountCredential{{Label: "user1"}, {Label: "user2"}}
	got := e2HTTPExplorationLearnedLogins(dir, credentials)
	if len(got) != 1 || got[0].Account != "user1" || got[0].Path != "/session" || got[0].IdentifierField != "userName" ||
		got[0].PasswordField != "password" || got[0].Format != loginattempt.FormatForm || strings.Join(got[0].FieldsFromResponse, ",") != "_csrf" {
		t.Fatalf("탐색 로그인 모양: %+v", got)
	}
	if got := e2HTTPExplorationLearnedLogins(dir, nil); got != nil {
		t.Fatalf("등록 계정 없는 회차: %+v", got)
	}
	if got := e2HTTPExplorationLearnedLogins(t.TempDir(), credentials); len(got) != 0 {
		t.Fatalf("인계 기록 없는 회차: %+v", got)
	}
	// 불완전한 인계(#1062 이동찬 리뷰 P2): 성공 행 뒤의 결과 정정 행이 손상되면 그 성공이 마지막 판정인지 모르므로 넘기지 않는다.
	broken := t.TempDir()
	if err := os.WriteFile(filepath.Join(broken, E2HTTPLoginAttemptsFile), []byte(b.String()+"{\"schema\":\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := e2HTTPExplorationLearnedLogins(broken, credentials); len(got) != 0 {
		t.Fatalf("손상된 줄이 있는 인계에서 넘김: %+v", got)
	}
	// 인계 불가 표지가 있으면 기록이 온전해 보여도 넘기지 않는다(판정기도 로그인 송신을 막는다).
	if err := os.WriteFile(filepath.Join(dir, E2HTTPLoginHistoryUnavailableFile), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := e2HTTPExplorationLearnedLogins(dir, credentials); len(got) != 0 {
		t.Fatalf("인계 불가 표지가 있는데 넘김: %+v", got)
	}
}

// 실제 공장 연결: 같은 회차 탐색이 남긴 성공 행이 있으면 획득한 실행에 탐색 로그인 모양이 실리고, Worker에게는 시험 계정
// 실행(자격 헤더 통과)일 때만 간다.
func TestE2HTTPFactoryCarriesExplorationLearnedLogin(t *testing.T) {
	target := httptest.NewServer(http.NotFoundHandler())
	defer target.Close()
	cfg, _, policy := e2HostPolicyFixture(t)
	policy.Rules[0].Origin = target.URL
	policy.Rules[0].PathPrefix = "/read"
	policy.Rules[0].Methods = []string{"GET", "POST"}
	policy.MaxRequests = 64
	policy.Limits.MaxDenials, policy.Limits.MaxAttempts = 16, 64
	auth := policy.Rules[0]
	auth.Ref, auth.PathScopeRef, auth.PathPrefix, auth.Methods, auth.Purpose, auth.Credentials = "auth-login", "auth-login-path", "/login", []string{"POST"}, e2proxy.PurposeAuthPrep, nil
	policy.Rules = append(policy.Rules, auth)
	pin := authCredentialPin(t, filepath.Dir(cfg.PolicyFile), "account-tester-a.json", "tester@owned.test", "seeded-pass-88ff")
	a := cookieAuth(E2HTTPFileAuthAccount{Label: "tester-a", Credential: pin})
	a.ModelLogin = true
	policy.LoginAttempts = &E2HTTPLoginAttemptLimits{MaxConsecutiveFailures: 3, MaxContrastProbes: 3, TokenMinBytes: 16}
	policy.Auth, policy.HeaderMode = &a, e2proxy.HeaderTestAccountPassthrough
	raw, err := json.Marshal(policy)
	if err != nil || os.WriteFile(cfg.PolicyFile, raw, 0o600) != nil {
		t.Fatal("policy write")
	}
	seed := loginattempt.Row{Schema: loginattempt.Schema, AttemptRef: "exploration-1", Stage: loginattempt.StageExploration, AccountLabel: "tester-a",
		Method: "POST", Path: "/read/login", Format: loginattempt.FormatForm, IdentifierField: "email", PasswordField: "password",
		OtherFields: []string{}, FieldsFromResponse: []string{}, Outcome: loginattempt.OutcomeSucceeded}
	line, err := json.Marshal(seed)
	if err != nil || os.MkdirAll(policy.StateDir, 0o700) != nil || os.WriteFile(filepath.Join(policy.StateDir, E2HTTPLoginAttemptsFile), append(line, '\n'), 0o600) != nil {
		t.Fatal("seed write")
	}
	options, err := LoadE2HTTPRuntimeOptions(t.Context(), E2HTTPFileOptions{PolicyFile: cfg.PolicyFile, Authority: &e2HTTPPolicyAuthorityFixture{ctx: t.Context()}, Supervisor: &e2HTTPSupervisorFixture{}})
	if err != nil {
		t.Fatal(err)
	}
	lease, err := options.Acquire(t.Context(), E2HTTPRequest{TaskID: "17", TaskIDNumber: 17, ExplorationID: 1, IntentID: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release(context.Background())
	got := e2HTTPWorkerLearnedLogins(e2proxy.HeaderTestAccountPassthrough, &lease)
	if len(got) != 1 || got[0].Account != "tester-a" || got[0].Path != "/read/login" || got[0].IdentifierField != "email" {
		t.Fatalf("Worker에게 가는 탐색 로그인 모양: %+v", got)
	}
	if other := e2HTTPWorkerLearnedLogins(e2proxy.HeaderPreserve, &lease); other != nil {
		t.Fatalf("시험 계정 실행이 아닌데 줌: %+v", other)
	}
}
