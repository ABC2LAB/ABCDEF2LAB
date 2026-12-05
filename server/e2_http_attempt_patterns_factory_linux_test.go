//go:build linux

package server

import (
	"context"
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
	"github.com/Autumn-27/artex/modelguard"
)

// 제품 실행(평가 문맥 없음)은 실제로 보낸 시도마다 상태 디렉터리의 표시용 경로 파일에 실제 요청 경로 원문을 남긴다
// (작업대 e2-flow path_pattern·요청 목록 path, display_version 3).
func TestE2HTTPFactoryRecordsProductAttemptPatterns(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "owned") }))
	defer target.Close()
	cfg, _, policy := e2HostPolicyFixture(t)
	if policy.Evaluation != nil {
		t.Fatal("fixture is not a product policy")
	}
	policy.Rules[0].Origin = target.URL
	policy.Rules[0].PathPrefix = "/allowed"
	raw, err := json.Marshal(policy)
	if err != nil || os.WriteFile(cfg.PolicyFile, raw, 0600) != nil {
		t.Fatal("합성 정책 준비 실패")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	options, err := LoadE2HTTPRuntimeOptions(ctx, E2HTTPFileOptions{PolicyFile: cfg.PolicyFile, Authority: &e2HTTPPolicyAuthorityFixture{ctx: ctx}, Supervisor: &e2HTTPSupervisorFixture{}})
	if err != nil {
		t.Fatal("호스트 준비 실패", err)
	}
	lease, err := options.Acquire(ctx, E2HTTPRequest{TaskID: "11", TaskIDNumber: 11, ExplorationID: 27, IntentID: 31})
	if err != nil {
		t.Fatal("실제 실행 획득 실패", err)
	}
	t.Cleanup(func() {
		cleanup, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		if lease.Runner != nil {
			_ = lease.Runner.Close(cleanup)
		}
		if lease.Execution != nil {
			_ = lease.Execution.Stop(cleanup)
		}
		if lease.Release != nil {
			_ = lease.Release(cleanup)
		}
	})
	call, err := lease.Execution.BeginCall(ctx, "attempt-pattern-regression")
	if err != nil {
		t.Fatal(err)
	}
	request, _ := http.NewRequest("GET", target.URL+"/allowed/48151623", nil)
	response, receipt, err := call.Do(ctx, request)
	if err != nil || response == nil || !receipt.ResponseComplete {
		t.Fatalf("양성 요청 실패: %+v %v", receipt, err)
	}
	response.Body.Close()
	closeCtx, done := context.WithTimeout(context.Background(), time.Second)
	defer done()
	_, _ = call.Close(closeCtx)
	data, err := os.ReadFile(filepath.Join(policy.StateDir, E2AttemptPatternsFile))
	if err != nil {
		t.Fatal("product attempt pattern file not written", err)
	}
	var row E2AttemptPatternRow
	if json.Unmarshal([]byte(strings.TrimSpace(string(data))), &row) != nil || row != (E2AttemptPatternRow{AttemptID: receipt.AttemptID, ObservedPath: "/allowed/48151623", QueryAbsent: true, DisplayVersion: E2AttemptObservedDisplayVersion,
		RequestAuthContext: "none"}) {
		t.Fatalf("pattern row: %q", data)
	}
}

// 시험 계정 실행에서 발급 세션·계정 사용자명·등록 비밀번호가 경로 조각에 들어가면 화면용 경로에 그대로 남는다(절대 규칙 2,
// 2026-11-26 DLP 폐기: 제품 기록은 시험 계정 자격·세션 값을 가리지 않는다). 우리 제어 비밀(회차 보호 값 목록)이 원문이나
// percent 인코딩 모양으로 든 경로는 원문 없이 사유만 남는다.
func TestE2HTTPFactoryAttemptPathsKeepAccountValuesWithholdControlSecrets(t *testing.T) {
	const control = "Synthetic-Admin-Pass-77"
	guard := modelguard.NewList()
	if err := guard.Add(modelguard.SourceAdminPasswordEnv, []byte(control)); err != nil {
		t.Fatal(err)
	}
	const session, username = "lowercasesessiontoken", "plainuser"
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/login" {
			_ = r.ParseForm()
			if r.PostForm.Get("email") != username || r.PostForm.Get("password") != "seeded-pass-88ff" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "session", Value: session})
			io.WriteString(w, "ok")
			return
		}
		io.WriteString(w, "owned")
	}))
	defer target.Close()
	cfg, _, policy := e2HostPolicyFixture(t)
	policy.Rules[0].Origin = target.URL
	policy.Rules[0].PathPrefix = "/allowed"
	policy.Rules = append(policy.Rules, E2HTTPFileRule{Ref: "auth-login", Origin: target.URL, ConnectIP: "127.0.0.1", PathPrefix: "/login", PathScopeRef: "auth-login", Methods: []string{"POST"}, Purpose: e2proxy.PurposeAuthPrep})
	policy.HeaderMode = e2proxy.HeaderTestAccountPassthrough
	policy.Limits.MaxAttempts, policy.Limits.MaxCalls, policy.MaxRequests = 64, 64, 64
	auth := cookieAuth(E2HTTPFileAuthAccount{Label: "tester-a", Credential: authCredentialPin(t, cfg.AuthorityRoot, "tester-a.json", username, "seeded-pass-88ff")})
	auth.PasswordResponse = e2proxy.PasswordResponseModelVisible
	policy.Auth = &auth
	raw, err := json.Marshal(policy)
	if err != nil || os.WriteFile(cfg.PolicyFile, raw, 0600) != nil {
		t.Fatal("합성 정책 준비 실패")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	options, err := LoadE2HTTPRuntimeOptions(ctx, E2HTTPFileOptions{PolicyFile: cfg.PolicyFile, Authority: &e2HTTPPolicyAuthorityFixture{ctx: ctx}, Supervisor: &e2HTTPSupervisorFixture{}, ModelGuard: guard})
	if err != nil {
		t.Fatal("호스트 준비 실패", err)
	}
	lease, err := options.Acquire(ctx, E2HTTPRequest{TaskID: "11", TaskIDNumber: 11, ExplorationID: 27, IntentID: 31})
	if err != nil || lease.AccountAuth["tester-a"] != E2HTTPAuthAuthenticated {
		t.Fatal("시험 계정 인증 준비 실패", err, lease.AccountAuth)
	}
	defer func() {
		cleanup, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		_ = lease.Runner.Close(cleanup)
		_ = lease.Execution.Stop(cleanup)
		_ = lease.Release(cleanup)
	}()
	call, err := lease.Execution.BeginCall(ctx, "attempt-pattern-sensitive")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/allowed/" + session + "/items", "/allowed/users/" + username} {
		request, _ := http.NewRequest("GET", target.URL+path, nil)
		response, _, err := call.Do(ctx, request)
		if err != nil || response == nil {
			t.Fatal("요청 실패", path, err)
		}
		response.Body.Close()
	}
	// 모델이 등록 비밀번호를 경로에 넣어도 E②는 그 이유로 막지 않는다(모델 직접 로그인, 2026-11-26).
	for _, path := range []string{"/allowed/seeded-pass-88ff", "/allowed/" + control, "/allowed/Synthetic%2DAdmin%2DPass%2D77"} {
		if response, _, err := call.Do(ctx, mustRequest(t, "GET", target.URL+path)); err == nil && response != nil {
			response.Body.Close()
		}
	}
	closeCtx, done := context.WithTimeout(context.Background(), time.Second)
	defer done()
	_, _ = call.Close(closeCtx)
	data, err := os.ReadFile(filepath.Join(policy.StateDir, E2AttemptPatternsFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"observed_path":"/allowed/` + session + `/items"`, `"observed_path":"/allowed/users/` + username + `"`, `"observed_path":"/allowed/seeded-pass-88ff"`} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("display paths dropped an account value: missing %s", want)
		}
	}
	if strings.Contains(string(data), control) || strings.Contains(string(data), "Synthetic%2DAdmin") ||
		strings.Count(string(data), `"path_withheld":"protected"`) != 2 {
		t.Fatalf("display paths kept a control secret or missed withheld rows")
	}
}

func mustRequest(t *testing.T, method, url string) *http.Request {
	t.Helper()
	request, err := http.NewRequest(method, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	return request
}
