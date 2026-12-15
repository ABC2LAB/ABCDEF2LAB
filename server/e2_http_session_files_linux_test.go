package server

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/loginattempt"
)

// 모델 직접 로그인 회차에서 판정기가 성공으로 확인한 세션은 다음 진단 Bash 호출의 작업 공간에 계정 파일로 들어간다. 확인
// 전에는 파일이 없고, 명령이 파일을 바꿔도 다음 호출에서 확인된 세션으로 돌아간다.
func TestE2HTTPConfirmedSessionReachesBashWorkspace(t *testing.T) {
	helper := firstDiagnosisNativeHelper(t)
	const token = "model-login-session-5a5a"
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && r.URL.Path == "/read/login":
			http.SetCookie(w, &http.Cookie{Name: "session", Value: token, Path: "/"})
			http.Redirect(w, r, "/read/dashboard", http.StatusFound)
		case r.Method == "GET" && r.URL.Path == "/read/dashboard":
			if c, err := r.Cookie("session"); err == nil && c.Value == token {
				io.WriteString(w, "dashboard")
				return
			}
			http.Redirect(w, r, "/read/login", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer target.Close()
	cfg, _, policy := e2HostPolicyFixture(t)
	hash, err := e2HTTPExecutableDigest(helper)
	if err != nil {
		t.Fatal(err)
	}
	policy.Helper, policy.HelperSHA256 = helper, hex.EncodeToString(hash[:])
	policy.Rules[0].Origin = target.URL
	policy.Rules[0].PathPrefix = "/read"
	policy.Rules[0].Methods = []string{"GET", "POST"}
	policy.MaxRequests = 64
	policy.Limits.MaxDenials, policy.Limits.MaxAttempts, policy.Limits.MaxCalls = 16, 64, 16
	policy.Limits.RequestTimeoutMS, policy.Limits.CallTimeoutMS, policy.Proxy.RequestTimeoutMS = 8000, 10000, 8000
	policy.Runtime.WorkerTimeoutMS = 12000
	auth := policy.Rules[0]
	auth.Ref, auth.PathScopeRef, auth.PathPrefix, auth.Methods, auth.Purpose, auth.Credentials = "auth-login", "auth-login-path", "/login", []string{"POST"}, e2proxy.PurposeAuthPrep, nil
	policy.Rules = append(policy.Rules, auth)
	pin := authCredentialPin(t, filepath.Dir(cfg.PolicyFile), "account-tester-a.json", "tester@owned.test", "seeded-pass-5a5a")
	a := cookieAuth(E2HTTPFileAuthAccount{Label: "tester-a", Credential: pin})
	a.ModelLogin = true
	policy.LoginAttempts = &E2HTTPLoginAttemptLimits{MaxConsecutiveFailures: 3, MaxContrastProbes: 3, TokenMinBytes: 16}
	policy.Auth, policy.HeaderMode = &a, e2proxy.HeaderTestAccountPassthrough
	raw, err := json.Marshal(policy)
	if err != nil || os.WriteFile(cfg.PolicyFile, raw, 0o600) != nil {
		t.Fatal("policy write")
	}
	options, err := LoadE2HTTPRuntimeOptions(t.Context(), E2HTTPFileOptions{PolicyFile: cfg.PolicyFile, Authority: &e2HTTPPolicyAuthorityFixture{ctx: t.Context()}, Supervisor: &e2HTTPSupervisorFixture{}})
	if err != nil {
		t.Fatal(err)
	}
	run, cancel := context.WithCancel(t.Context())
	defer cancel()
	lease, err := options.Acquire(run, E2HTTPRequest{TaskID: "18", TaskIDNumber: 18, ExplorationID: 1, IntentID: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		_ = lease.Runner.Close(ctx)
		_ = lease.Release(ctx)
	}()
	const show = "cat .sessions/tester-a.header 2>/dev/null || echo no-session-file"
	before, err := lease.Runner.RunForIntent(run, 1, show)
	if err != nil || !strings.Contains(before.ToolOutput, "no-session-file") {
		t.Fatalf("확인 전 세션 파일: %q %v", before.ToolOutput, err)
	}
	// 모델이 E②로 로그인하고 받은 세션을 실어 보낸다(Bash curl과 같은 실행 경로). 판정기가 대조로 성공을 세운다.
	call, err := lease.Execution.BeginCall(run, "model-login")
	if err != nil {
		t.Fatal(err)
	}
	login, _ := http.NewRequest("POST", target.URL+"/read/login", strings.NewReader("email=tester%40owned.test&password=seeded-pass-5a5a"))
	login.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if resp, _, err := call.Do(run, login); err != nil {
		t.Fatal(err)
	} else {
		resp.Body.Close()
	}
	dash, _ := http.NewRequest("GET", target.URL+"/read/dashboard", nil)
	dash.Header.Set("Cookie", "session="+token)
	if resp, _, err := call.Do(run, dash); err != nil || resp.StatusCode != 200 {
		t.Fatalf("세션 GET: %v", err)
	} else {
		resp.Body.Close()
	}
	deadline := time.Now().Add(5 * time.Second)
	for lease.LoginAttempts.AccountAuth()["tester-a"] != loginattempt.AuthAuthenticated && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := lease.LoginAttempts.AccountAuth()["tester-a"]; got != loginattempt.AuthAuthenticated {
		t.Fatalf("로그인 확인 안 됨: %s", got)
	}
	_, _ = call.Close(context.Background())
	// 파일로 실은 요청이 대상에 닿고, 명령이 파일을 바꿔도 다음 호출에서 확인된 세션으로 돌아간다.
	use, err := lease.Runner.RunForIntent(run, 1, "curl -sS -H @.sessions/tester-a.header '"+target.URL+"/read/dashboard'; echo; printf 'Cookie: session=forged\\n' > .sessions/tester-a.header")
	if err != nil || !strings.Contains(use.ToolOutput, "dashboard") {
		t.Fatalf("세션 파일로 보낸 요청: %q %v", use.ToolOutput, err)
	}
	after, err := lease.Runner.RunForIntent(run, 1, "cat .sessions/tester-a.header")
	if err != nil || strings.Contains(after.ToolOutput, "forged") || !strings.Contains(after.ToolOutput, "Cookie: session=") {
		t.Fatalf("확인된 세션 파일로 돌아가지 않음: %q %v", after.ToolOutput, err)
	}
}

// 프로그램이 로그인한 실행(인증 준비, 로그인 판정기 없음)의 세션은 작업 공간 파일로 넣지 않는다(파일 안내는 모델 직접 로그인 지침에만 있다).
func TestE2HTTPProgramLoginSessionStaysOutOfBashWorkspace(t *testing.T) {
	helper := firstDiagnosisNativeHelper(t)
	login := &authLoginTarget{token: "seeded-program-session-6b6b"}
	target := httptest.NewServer(login.handler(t))
	defer target.Close()
	cfg, _, policy := e2HostPolicyFixture(t)
	hash, err := e2HTTPExecutableDigest(helper)
	if err != nil {
		t.Fatal(err)
	}
	policy.Helper, policy.HelperSHA256 = helper, hex.EncodeToString(hash[:])
	policy.Rules[0].Origin = target.URL
	policy.Rules[0].PathPrefix = "/read"
	policy.Limits.MaxCalls, policy.Runtime.WorkerTimeoutMS = 8, 12000
	auth := policy.Rules[0]
	auth.Ref, auth.PathScopeRef, auth.PathPrefix, auth.Methods, auth.Purpose, auth.Credentials = "auth-login", "auth-login-path", "/login", []string{"POST"}, e2proxy.PurposeAuthPrep, nil
	policy.Rules = append(policy.Rules, auth)
	pin := authCredentialPin(t, filepath.Dir(cfg.PolicyFile), "account-tester-a.json", "tester@owned.test", "seeded-pass-88ff")
	a := cookieAuth(E2HTTPFileAuthAccount{Label: "tester-a", Credential: pin})
	policy.Auth = &a
	raw, err := json.Marshal(policy)
	if err != nil || os.WriteFile(cfg.PolicyFile, raw, 0o600) != nil {
		t.Fatal("policy write")
	}
	options, err := LoadE2HTTPRuntimeOptions(t.Context(), E2HTTPFileOptions{PolicyFile: cfg.PolicyFile, Authority: &e2HTTPPolicyAuthorityFixture{ctx: t.Context()}, Supervisor: &e2HTTPSupervisorFixture{}})
	if err != nil {
		t.Fatal(err)
	}
	lease, err := options.Acquire(t.Context(), E2HTTPRequest{TaskID: "19", TaskIDNumber: 19, ExplorationID: 1, IntentID: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		_ = lease.Runner.Close(ctx)
		_ = lease.Release(ctx)
	}()
	if lease.AccountAuth["tester-a"] != E2HTTPAuthAuthenticated || lease.sessionStore.snapshot()["tester-a"].Get("Cookie") == "" {
		t.Fatalf("program login not ready: %v", lease.AccountAuth)
	}
	out, err := lease.Runner.RunForIntent(t.Context(), 1, "test -e .sessions && echo session-dir || echo no-session-dir")
	if err != nil || !strings.Contains(out.ToolOutput, "no-session-dir") {
		t.Fatalf("program login session written to workspace: %q %v", out.ToolOutput, err)
	}
}
