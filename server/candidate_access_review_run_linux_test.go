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
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2proxy"
	"golang.org/x/crypto/bcrypt"
)

// 후속 검토 실행 틀을 실제 러너·E²·PostgreSQL로 돈다(합성 자격·소유 httptest 대상): 모델 없이 프로그램 intent 하나로 임대를 잡아
// 실행·계정 결속을 넘기고, run이 끝나면 임대·실행을 닫고 task를 done으로(실패면 failed로) 남긴다. run은 모델 단계를 닫은 뒤에만 돈다
// — 이 틀은 대상에 모델 단계 요청을 보내지 않는다.
func TestSelectedAccessReviewFrameRealE2SyntheticRunnerPostgres(t *testing.T) {
	for _, fail := range []bool{false, true} {
		name := "completed"
		if fail {
			name = "run-error"
		}
		t.Run(name, func(t *testing.T) { runAccessReviewFrameFixture(t, fail) })
	}
}

func runAccessReviewFrameFixture(t *testing.T, fail bool) {
	helper := firstDiagnosisNativeHelper(t)
	f := newControlledLocalDatabaseFixture(t)
	installer := &db.DB{DB: f.Installer}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	manager, err := NewFirstDiagnosisManager(ctx, t.TempDir(), f.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	task, err := manager.CreateTask("synthetic access review", "one program confirmation", nil, 60, 60)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := installer.ExecContext(ctx, `UPDATE tasks SET paused=true,queued=false WHERE id=$1`, task.ID); err != nil {
		t.Fatal(err)
	}
	task.updateLifecycle(func(s *taskLifecycleState) { s.Paused = true; s.Queued = false })
	hash, err := bcrypt.GenerateFromPassword([]byte("synthetic-access-review-login"), bcrypt.MinCost)
	if err != nil || installer.SetSetting(authPassKey, string(hash)) != nil {
		t.Fatal("synthetic login setting unavailable")
	}
	var other atomic.Int64
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/login" && r.Method == http.MethodPost {
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "synthetic-access-review-session"})
			_, _ = io.WriteString(w, "signed in")
			return
		}
		other.Add(1)
		w.WriteHeader(http.StatusForbidden)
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
	login := cookieAuth().Login
	policy.Rules = []E2HTTPFileRule{
		{Ref: "notes-read", Origin: target.URL, ConnectIP: "127.0.0.1", PathPrefix: "/app/notes", PathScopeRef: "notes-read", Methods: []string{"GET"}},
		{Ref: "auth-login", Origin: target.URL, ConnectIP: "127.0.0.1", PathPrefix: login.Path, PathScopeRef: "auth-login-path", Methods: []string{login.Method}, Purpose: e2proxy.PurposeAuthPrep},
	}
	pinA := authCredentialPin(t, cfg.AuthorityRoot, "review-a.json", "a@owned.test", "synthetic-a-pass")
	pinB := authCredentialPin(t, cfg.AuthorityRoot, "review-b.json", "b@owned.test", "synthetic-b-pass")
	auth := cookieAuth(E2HTTPFileAuthAccount{Label: "tester-a", Role: "member", Credential: pinA}, E2HTTPFileAuthAccount{Label: "tester-b", Role: "member", Credential: pinB})
	// 제품 결속과 같은 모양: 모델 로그인 표시·비밀번호 응답 정책은 원래 회차 결속 그대로다.
	auth.PasswordResponse, auth.ModelLogin = e2proxy.PasswordResponseModelVisible, true
	policy.Auth, policy.HeaderMode = &auth, e2proxy.HeaderTestAccountPassthrough
	policy.LoginAttempts = &E2HTTPLoginAttemptLimits{MaxConsecutiveFailures: 3, MaxContrastProbes: 3, TokenMinBytes: 16}
	policy.MaxRequests, policy.Limits.MaxAttempts, policy.Limits.MaxCalls = 4, 4, 4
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
	if os.WriteFile(filepath.Join(keyDir, jwtKeyFilename), []byte("synthetic-access-review-jwt-material-32"), 0600) != nil {
		t.Fatal("synthetic JWT unavailable")
	}
	manifest := firstDiagnosisSupervisorModelManifest(t, installer)
	_ = firstDiagnosisPinFixtureTaskProfile(t, installer, task)
	runErr := errors.New("synthetic confirmation failure")
	var called bool
	err = ExecuteSelectedAccessReview(ctx, manager, FirstDiagnosisHTTPStartOptions{
		Host: cfg, SkillDir: skillDir, DataDir: dataDir, KeyDir: keyDir,
		LocalLLMManifestPath: manifest, Supervisor: &candidateGETTestSupervisor{taskID: task.ID}, CleanupTimeout: 5 * time.Second,
	}, mustFirstDiagnosisTaskNumber(task.ID), func(bound context.Context, id string, h AccessReviewHandle) error {
		called = true
		if bound == nil || id != task.ID || h.Execution == nil || h.Accounts == nil || h.Store == nil || h.AccountAuth == nil {
			t.Error("program intent did not hand over the bound execution")
			return runErr
		}
		h.Execution.CloseModelStage()
		if !h.Execution.ModelStageClosed() {
			t.Error("model stage still open in the follow-up")
		}
		if fail {
			return runErr
		}
		return nil
	})
	if !called {
		t.Fatalf("run not called: %+v", err)
	}
	if fail != (err != nil) || fail && !errors.Is(err, runErr) {
		t.Fatalf("frame result: fail=%v err=%v", fail, err)
	}
	if other.Load() != 0 {
		t.Fatalf("follow-up frame sent %d non-login requests to the target", other.Load())
	}
	var status string
	var paused bool
	if err := installer.QueryRowContext(t.Context(), `SELECT status,paused FROM tasks WHERE id=$1`, task.ID).Scan(&status, &paused); err != nil {
		t.Fatal(err)
	}
	if want := map[bool]string{false: "done", true: "failed"}[fail]; status != want || !paused {
		t.Fatalf("follow-up task status=%s paused=%v want %s", status, paused, want)
	}
}
