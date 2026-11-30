package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/norma/llm"
)

// 시험 계정 아이디 · 비밀번호와 대상이 발급한 세션은 보호 값이 아니다(계약 머리, CLAUDE.md 절대규칙 2). 계정이 결속된 제품
// 회차에서 모델이 그 값을 받아도 보내기 전 검사가 회차를 멈추면 안 된다. 제품 회차는 test_account_passthrough라 규칙 자격
// 헤더(e2_rule_credential)가 없고, 계정 자격은 실행 결속(lease)과 세션 저장소로만 간다. 같은 적재로 넣은 저널 키는 멈춘다(대조).
func TestModelInputGuardIgnoresBoundTestAccountValues(t *testing.T) {
	for _, modelLogin := range []bool{true, false} {
		name := "program_login"
		if modelLogin {
			name = "model_login"
		}
		t.Run(name, func(t *testing.T) {
			login := &authLoginTarget{token: "seeded-guard-session-55dd77"}
			target := httptest.NewServer(login.handler(t))
			defer target.Close()
			cfg, _, policy := e2HostPolicyFixture(t)
			policy.Rules[0].Origin = target.URL
			policy.Rules[0].PathPrefix = "/read"
			auth := policy.Rules[0]
			auth.Ref, auth.PathScopeRef, auth.PathPrefix, auth.Methods, auth.Purpose, auth.Credentials = "auth-login", "auth-login-path", "/login", []string{"POST"}, e2proxy.PurposeAuthPrep, nil
			policy.Rules = append(policy.Rules, auth)
			pin := authCredentialPin(t, filepath.Dir(cfg.PolicyFile), "account-tester-a.json", "tester@owned.test", "seeded-pass-88ff")
			a := cookieAuth(E2HTTPFileAuthAccount{Label: "tester-a", Credential: pin})
			if modelLogin {
				a.ModelLogin = true
				a.PasswordResponse = e2proxy.PasswordResponseModelVisible
				policy.LoginAttempts = &E2HTTPLoginAttemptLimits{MaxConsecutiveFailures: 3, MaxContrastProbes: 3, TokenMinBytes: 16}
			}
			policy.Auth, policy.HeaderMode = &a, e2proxy.HeaderTestAccountPassthrough
			raw, err := json.Marshal(policy)
			if err != nil || os.WriteFile(cfg.PolicyFile, raw, 0o600) != nil {
				t.Fatal("policy write")
			}
			b := guardTestBudget(t)
			stopped := false
			if err := b.ConfigureProtectedValueStop(func() { stopped = true }); err != nil {
				t.Fatal(err)
			}
			options, err := LoadE2HTTPRuntimeOptions(t.Context(), E2HTTPFileOptions{PolicyFile: cfg.PolicyFile, Authority: &e2HTTPPolicyAuthorityFixture{ctx: t.Context()},
				Supervisor: &e2HTTPSupervisorFixture{}, ModelGuard: b.ModelInputGuard()})
			if err != nil {
				t.Fatal(err)
			}
			run, cancel := context.WithCancel(t.Context())
			defer cancel()
			acquired, err := options.Acquire(run, E2HTTPRequest{TaskID: "17", TaskIDNumber: 17, ExplorationID: 1, IntentID: 1})
			if err != nil {
				t.Fatal(err)
			}
			defer acquired.Release(context.Background())
			// 모델이 받는 계정 값: 모델 로그인은 Worker 지침의 자격, 프로그램 로그인은 세션 헤더 · 대상이 준 토큰.
			seen := "account tester-a username tester@owned.test password seeded-pass-88ff; target replied session=" + login.token
			if modelLogin {
				if len(acquired.Credentials) != 1 || acquired.Credentials[0].Password != "seeded-pass-88ff" {
					t.Fatal("모델 로그인 회차에 Worker 자격이 없음")
				}
			} else if acquired.Sessions["tester-a"].Get("Cookie") != "session="+login.token {
				t.Fatal("프로그램 로그인 세션이 없음")
			}
			if _, found := b.ModelInputGuard().Find([]byte(`{"text":"` + seen + `"}`)); found {
				t.Fatal("시험 계정 값이 보호 목록에 들어감")
			}
			req := llm.CompletionRequest{System: []string{"Registered test account tester-a: username tester@owned.test, password seeded-pass-88ff"},
				Messages: []llm.Message{llm.UserText("tool output: " + seen)}}
			call, err := b.reserve(t.Context(), guardTestConfig, &req)
			if err != nil || stopped {
				t.Fatalf("시험 계정 값을 받은 모델 호출이 멈춤: %v stopped=%v", err, stopped)
			}
			if err := b.settle(call, llm.Usage{InputTokens: 1, OutputTokens: 1}, nil); err != nil {
				t.Fatal(err)
			}
			// 대조: 같은 적재가 넣은 저널 키가 든 요청은 회차를 멈춘다(목록이 이 회차에 연결돼 있다).
			auditKey, err := os.ReadFile(filepath.Join(cfg.AuthorityRoot, policy.AuditKey.File))
			if err != nil {
				t.Fatal(err)
			}
			dirty := llm.CompletionRequest{Messages: []llm.Message{llm.UserText("tool output: " + string(auditKey))}}
			if _, err := b.reserve(t.Context(), guardTestConfig, &dirty); !errors.Is(err, ErrModelInputProtectedValue) || !stopped {
				t.Fatalf("저널 키가 든 요청 = %v stopped=%v", err, stopped)
			}
		})
	}
}
