//go:build linux

package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/artex/candidateverify"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/learnedlogin"
	"golang.org/x/crypto/bcrypt"
)

// 학습 로그인 실행의 인증 대조(G13 3·4, 2026-12-04)를 실제 러너·E²·PG로 본다. 로그인은 한 번, 대조 요청은 세션 없이 계획
// GET과 같은 URL로만 나가고(대상이 받은 요청으로 확인), 첫 읽기 401·403은 남은 행동을 보낸다. 대조가 서지 않으면 승인 관찰을
// 모두 돌려주고 대조 미성립으로 끝난다. 대조 전 첫 읽기가 로그인 경로로 리다이렉트되면 남은 행동을 보내지 않는다.
func TestSelectedLearnedContrastRealE2Postgres(t *testing.T) {
	for _, tc := range []struct {
		name string
		// session은 n번째(1부터) 세션 읽기의 상태·Location이다.
		session func(n int64) (int, string)
		// anonymous는 세션 없는 GET의 상태다.
		anonymous   int
		wantReads   int64
		wantAnon    int64
		wantReason  string
		wantCheck   CandidateAuthCheck
		wantObserve int
	}{
		{name: "contrast established", session: func(int64) (int, string) { return 200, "" }, anonymous: 401,
			wantReads: 3, wantAnon: 1, wantCheck: CandidateAuthCheck{Contrast: true, ContrastRequests: 1}, wantObserve: 3},
		{name: "anonymous 404 api", session: func(int64) (int, string) { return 200, "" }, anonymous: 404,
			wantReads: 3, wantAnon: 1, wantCheck: CandidateAuthCheck{Contrast: true, ContrastRequests: 1}, wantObserve: 3},
		{name: "first read 403 continues then contrast", session: func(n int64) (int, string) {
			if n == 1 {
				return 403, ""
			}
			return 200, ""
		}, anonymous: 401, wantReads: 3, wantAnon: 1, wantCheck: CandidateAuthCheck{Contrast: true, ContrastRequests: 1}, wantObserve: 3},
		{name: "public pages contrast missing", session: func(int64) (int, string) { return 200, "" }, anonymous: 200,
			wantReads: 3, wantAnon: 3, wantReason: CandidateAuthContrastMissing, wantCheck: CandidateAuthCheck{ContrastRequests: 3}, wantObserve: 3},
		{name: "first read redirects to login", session: func(int64) (int, string) { return 302, "/login" }, anonymous: 401,
			wantReads: 1, wantAnon: 0, wantReason: CandidateFirstReadLoginRedirect, wantObserve: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := runSelectedLearnedContrastFixture(t, tc.session, tc.anonymous, 0)
			if run.logins != 1 || run.reads != tc.wantReads || run.anonymous != tc.wantAnon {
				t.Fatalf("logins %d reads %d anonymous %d, want 1/%d/%d (paths %v)", run.logins, run.reads, run.anonymous, tc.wantReads, tc.wantAnon, run.anonPaths)
			}
			for _, path := range run.anonPaths {
				if path != "/documents" && path != "/records" && path != "/summary" {
					t.Fatalf("contrast went outside planned GET urls: %v", run.anonPaths)
				}
			}
			if got := CandidateFirstReadReason(run.err); got != tc.wantReason {
				t.Fatalf("reason %q want %q (err %v)", got, tc.wantReason, run.err)
			}
			if tc.wantReason == "" && run.err != nil {
				t.Fatalf("unexpected error: %v", run.err)
			}
			if len(run.observations) != tc.wantObserve {
				t.Fatalf("observations %d want %d", len(run.observations), tc.wantObserve)
			}
			for _, o := range run.observations {
				if o.Source.Observation.RequestAuthContext == "none" || o.Source.Observation.RequestAccountRef == "" {
					t.Fatalf("contrast request leaked into plan observations: %+v", o.Source.Observation)
				}
			}
			if tc.wantReason != CandidateFirstReadLoginRedirect && run.check != tc.wantCheck {
				t.Fatalf("auth check %+v want %+v", run.check, tc.wantCheck)
			}
		})
	}
}

// 학습 로그인 POST가 404·405면 재현 행동·대조를 보내지 않고 candidate_auth_endpoint_rejected로 끝난다(연속 실패에 세지 않는 사유,
// #1135 규칙). 401은 지금처럼 candidate_auth_failed다. 실제 러너·E²·PG로 로그인 결과 → 임대 → 실행 끝 사유 연결을 본다.
func TestSelectedLearnedLoginEndpointRejectedRealE2Postgres(t *testing.T) {
	for _, tc := range []struct {
		login int
		want  string
	}{{http.StatusNotFound, CandidateAuthEndpointRejected}, {http.StatusMethodNotAllowed, CandidateAuthEndpointRejected}, {http.StatusUnauthorized, "candidate_auth_failed"}} {
		t.Run(http.StatusText(tc.login), func(t *testing.T) {
			run := runSelectedLearnedContrastFixture(t, func(int64) (int, string) { return 200, "" }, 401, tc.login)
			if run.logins != 1 || run.reads != 0 || run.anonymous != 0 || len(run.observations) != 0 {
				t.Fatalf("logins %d reads %d anonymous %d observations %d, want 1/0/0/0", run.logins, run.reads, run.anonymous, len(run.observations))
			}
			if got := CandidateAuthFailureReason(run.err); got != tc.want {
				t.Fatalf("reason %q want %q (err %v)", got, tc.want, run.err)
			}
		})
	}
}

type selectedLearnedContrastRun struct {
	logins, reads, anonymous int64
	anonPaths                []string
	observations             []candidateverify.StoredObservationV2
	check                    CandidateAuthCheck
	err                      error
}

// login이 0이 아니면 로그인 POST가 그 상태로만 답한다(자격과 상관없이).
func runSelectedLearnedContrastFixture(t *testing.T, session func(int64) (int, string), anonymous, login int) selectedLearnedContrastRun {
	t.Helper()
	helper := firstDiagnosisNativeHelper(t)
	f := newControlledLocalDatabaseFixture(t)
	installer := &db.DB{DB: f.Installer}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	manager, err := NewFirstDiagnosisManager(ctx, t.TempDir(), f.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	task, err := manager.CreateTask("synthetic selected contrast", "bounded reads", nil, 60, 60)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := installer.ExecContext(ctx, `UPDATE tasks SET paused=true,queued=false WHERE id=$1`, task.ID); err != nil {
		t.Fatal(err)
	}
	task.updateLifecycle(func(s *taskLifecycleState) { s.Paused = true; s.Queued = false })
	hash, err := bcrypt.GenerateFromPassword([]byte("synthetic-candidate-login"), bcrypt.MinCost)
	if err != nil || installer.SetSetting(authPassKey, string(hash)) != nil {
		t.Fatal("synthetic login setting unavailable")
	}
	const sessionValue, password = "synthetic-contrast-session-value", "seeded-pass-73bc"
	var out selectedLearnedContrastRun
	var reads, logins, anon atomic.Int64
	var mu sync.Mutex
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/login" && r.Method == http.MethodPost {
			logins.Add(1)
			if login != 0 {
				w.WriteHeader(login)
				return
			}
			if r.ParseForm() != nil || r.Form.Get("email") != "tester@owned.test" || r.Form.Get("password") != password {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "sid", Value: sessionValue, Path: "/"})
			_, _ = io.WriteString(w, "signed in")
			return
		}
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusTeapot)
			return
		}
		if r.Header.Get("Cookie") == "" && r.Header.Get("Authorization") == "" {
			anon.Add(1)
			mu.Lock()
			out.anonPaths = append(out.anonPaths, r.URL.RequestURI())
			mu.Unlock()
			w.WriteHeader(anonymous)
			return
		}
		if r.Header.Get("Cookie") != "sid="+sessionValue {
			w.WriteHeader(http.StatusTeapot)
			return
		}
		status, location := session(reads.Add(1))
		if location != "" {
			w.Header().Set("Location", location)
		}
		if status >= 300 {
			w.WriteHeader(status)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"items":[1,2]}`)
	}))
	defer target.Close()
	cfg, grant, policy := e2HostPolicyFixture(t)
	grant.TaskID, grant.ExplorationID = mustFirstDiagnosisTaskNumber(task.ID), task.ExpID
	binary, err := os.ReadFile(helper)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(binary)
	policy.Helper, policy.HelperSHA256 = helper, hex.EncodeToString(digest[:])
	policy.StateDir = filepath.Join(firstDiagnosisPrivateTemp(t), "state")
	if os.Mkdir(policy.StateDir, 0700) != nil {
		t.Fatal("synthetic E2 state unavailable")
	}
	policy.OwnerRef = "ARTEX"
	policy.ApprovalMode = e2proxy.ApprovalPreauthorizedScope
	actions := []CandidateLLMPlanAction{
		{Purpose: "Reproduce", Method: "GET", ExactPath: "/documents"},
		{Purpose: "Reproduce again", Method: "GET", ExactPath: "/records"},
		{Purpose: "Normal control", Method: "GET", ExactPath: "/summary", Kind: "normal_control"},
	}
	policy.Rules = nil
	for i, a := range actions {
		policy.Rules = append(policy.Rules, E2HTTPFileRule{Ref: "candidate-llm-" + string(rune('1'+i)), Origin: target.URL, ConnectIP: "127.0.0.1",
			PathPrefix: a.ExactPath, PathMatch: "exact", StrictHeaders: true, PathScopeRef: "candidate-llm-" + string(rune('1'+i)), Methods: []string{"GET"}})
	}
	method := learnedlogin.Method{Method: "POST", Path: "/login", Format: learnedlogin.FormatForm, IdentifierField: "email", PasswordField: "password",
		OtherFields: []string{}, FieldsFromResponse: []string{}, SessionSource: learnedlogin.SourceSetCookie, SessionNames: []string{"sid"},
		SessionSentAs: learnedlogin.SentAsCookie}
	policy.Rules = append(policy.Rules, E2HTTPFileRule{Ref: "auth-login", Origin: target.URL, ConnectIP: "127.0.0.1", PathPrefix: method.Path,
		PathScopeRef: "auth-login-path", Methods: []string{"POST"}, Purpose: e2proxy.PurposeAuthPrep})
	pin := authCredentialPin(t, cfg.AuthorityRoot, "selected-contrast-account.json", "tester@owned.test", password)
	policy.Auth = &E2HTTPFileAuth{RuleRef: "auth-login", LearnedMethod: &method, Accounts: []E2HTTPFileAuthAccount{{Label: "tester-a", Credential: pin}}}
	policy.HeaderMode = e2proxy.HeaderTestAccountPassthrough
	policy.SelectedAccountRef = CandidateAccountRevision("tester-a", pin.SHA256)
	plan := CandidateLLMPlan{Version: candidateLLMPlanV2, Origin: target.URL, Actions: actions, AccountRef: policy.SelectedAccountRef,
		AuthPreparation: &CandidateLLMAuthPreparation{Method: "POST", ExactPath: method.Path, LoginDigest: method.Digest(), Kind: CandidateAuthLearnedV1,
			Requests: 1, Trust: CandidateLoginTrustVerified, VerifiedRef: strings.Repeat("7", 64), ContrastRequests: CandidateContrastRequests(actions)}}
	plan.MaxRequests = CandidateLLMPlanRequests(plan)
	policy.MaxRequests, policy.Limits.MaxAttempts, policy.Limits.MaxCalls = uint64(plan.MaxRequests), uint64(plan.MaxRequests), plan.MaxRequests
	policy.Limits.MaxConcurrent = 1
	policy.Limits.CallTimeoutMS, policy.Limits.RequestTimeoutMS, policy.Proxy.RequestTimeoutMS = 20000, 15000, 15000
	policy.Runtime.WorkerTimeoutMS = 30000
	raw, err := json.Marshal(policy)
	if err != nil || os.WriteFile(cfg.PolicyFile, raw, 0600) != nil {
		t.Fatal("synthetic E2 policy unavailable")
	}
	if _, _, err := ValidateE2HTTPRunPolicyDocument(raw); err != nil {
		t.Fatal("synthetic E2 policy invalid", err)
	}
	digest = sha256.Sum256(raw)
	grant.PolicySHA256 = hex.EncodeToString(digest[:])
	e2HostWriteApproval(t, cfg, grant)
	skillDir, dataDir, keyDir := firstDiagnosisPrivateTemp(t), firstDiagnosisPrivateTemp(t), firstDiagnosisPrivateTemp(t)
	if os.WriteFile(filepath.Join(keyDir, jwtKeyFilename), []byte("synthetic-candidate-jwt-material"), 0600) != nil {
		t.Fatal("synthetic JWT unavailable")
	}
	manifest := firstDiagnosisSupervisorModelManifest(t, installer)
	_ = firstDiagnosisPinFixtureTaskProfile(t, installer, task)
	var checkMu sync.Mutex
	observations, err := ExecuteSelectedCandidateActions(ctx, manager, FirstDiagnosisHTTPStartOptions{
		Host: cfg, SkillDir: skillDir, DataDir: dataDir, KeyDir: keyDir,
		LocalLLMManifestPath: manifest, Supervisor: &candidateGETTestSupervisor{taskID: task.ID}, CleanupTimeout: 5 * time.Second,
		Hooks: FirstDiagnosisHTTPHooks{SelectedAuthCheck: func(c CandidateAuthCheck) { checkMu.Lock(); out.check = c; checkMu.Unlock() }},
	}, mustFirstDiagnosisTaskNumber(task.ID), policy.RunRef, plan)
	var authErr *CandidateAuthPreparationError
	authFailed := errors.As(err, &authErr)
	if err != nil && CandidateFirstReadReason(err) == "" && !errors.Is(err, ErrCandidateExecutionBinding) && !authFailed {
		t.Fatalf("unexpected error kind: %v", err)
	}
	if err != nil && CandidateFirstReadReason(err) == "" && !authFailed {
		t.Fatalf("execution failed: %v", err)
	}
	out.logins, out.reads, out.anonymous, out.observations, out.err = logins.Load(), reads.Load(), anon.Load(), observations, err
	return out
}
