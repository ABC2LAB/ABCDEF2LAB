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

	"github.com/Autumn-27/artex/candidateverify"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2proxy"
	"golang.org/x/crypto/bcrypt"
)

// 첫 인증 읽기 즉시 차단(#1002 P0): 승인 행동이 셋인 계정 계획에서 로그인 뒤 첫 인증 읽기가 401·403이면, 실제 러너·E²는 그 읽기
// 하나만 보내고 남은 행동을 보내지 않는다. 첫 읽기 관찰(감사 완료)은 돌려주고 실행은 첫 읽기 거절 오류로 끝난다. 다시
// 로그인하지 않는다. 첫 읽기가 통하면 셋 다 보낸다(양성 대조).
func TestSelectedCandidateFirstReadStopsRemainingActionsRealE2Postgres(t *testing.T) {
	for _, tc := range []struct {
		name       string
		firstRead  int
		wantSent   int64
		wantReason string
	}{
		{"first-read-ok", http.StatusOK, 3, ""},
		{"first-read-401", http.StatusUnauthorized, 1, CandidateFirstReadDenied},
		{"first-read-403", http.StatusForbidden, 1, CandidateFirstReadDenied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sent, logins, observations, err := runSelectedFirstReadFixture(t, tc.firstRead)
			if logins != 1 {
				t.Fatalf("login count=%d (재로그인 금지)", logins)
			}
			if sent != tc.wantSent {
				t.Fatalf("target received %d authenticated reads, want %d", sent, tc.wantSent)
			}
			if tc.wantReason == "" {
				if err != nil || len(observations) != 3 {
					t.Fatalf("positive control: %v observations=%d", err, len(observations))
				}
				return
			}
			if got := CandidateFirstReadReason(err); got != tc.wantReason || CandidateAuthFailureReason(err) != tc.wantReason {
				t.Fatalf("first read refusal reason %q (err %v)", got, err)
			}
			if len(observations) != 1 || observations[0].Source.Observation.StatusCode != tc.firstRead ||
				!observations[0].Source.Observation.AuditComplete || observations[0].ResponseEvidence == nil {
				t.Fatalf("first read observation not preserved: %+v", observations)
			}
		})
	}
}

func runSelectedFirstReadFixture(t *testing.T, firstRead int) (int64, int64, []candidateverify.StoredObservationV2, error) {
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
	task, err := manager.CreateTask("synthetic selected first read", "three bounded reads", nil, 60, 60)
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
	const session, password = "synthetic-first-read-session", "seeded-pass-91aa"
	var reads, logins atomic.Int64
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/login" && r.Method == http.MethodPost {
			logins.Add(1)
			if r.ParseForm() != nil || r.Form.Get("email") != "tester@owned.test" || r.Form.Get("password") != password {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "session", Value: session})
			_, _ = io.WriteString(w, "signed in")
			return
		}
		if r.Header.Get("Cookie") != "session="+session || r.Method != http.MethodGet {
			w.WriteHeader(http.StatusTeapot)
			return
		}
		n := reads.Add(1)
		if n == 1 && firstRead != http.StatusOK {
			// 로그인은 성공했지만 세션이 곧바로 막힌다(만료·철회·정당한 거부를 가릴 근거 없음).
			w.WriteHeader(firstRead)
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
	login := cookieAuth().Login
	policy.Rules = append(policy.Rules, E2HTTPFileRule{Ref: "auth-login", Origin: target.URL, ConnectIP: "127.0.0.1", PathPrefix: login.Path,
		PathScopeRef: "auth-login-path", Methods: []string{login.Method}, Purpose: e2proxy.PurposeAuthPrep})
	pin := authCredentialPin(t, cfg.AuthorityRoot, "selected-first-read-account.json", "tester@owned.test", password)
	auth := cookieAuth(E2HTTPFileAuthAccount{Label: "tester-a", Credential: pin})
	auth.PasswordResponse, auth.ModelLogin = e2proxy.PasswordResponseModelVisible, true
	policy.Auth, policy.HeaderMode = &auth, e2proxy.HeaderTestAccountPassthrough
	policy.LoginAttempts = &E2HTTPLoginAttemptLimits{MaxConsecutiveFailures: 3, MaxContrastProbes: 3, TokenMinBytes: 16}
	policy.SelectedAccountRef = CandidateAccountRevision("tester-a", pin.SHA256)
	policy.MaxRequests, policy.Limits.MaxAttempts, policy.Limits.MaxCalls = 4, 4, 4
	policy.Limits.MaxConcurrent = 1
	policy.Limits.CallTimeoutMS, policy.Limits.RequestTimeoutMS, policy.Proxy.RequestTimeoutMS = 20000, 15000, 15000
	policy.Runtime.WorkerTimeoutMS = 30000
	plan := CandidateLLMPlan{Version: "candidate-llm-plan/v1", Origin: target.URL, Actions: actions, MaxRequests: 4, AccountRef: policy.SelectedAccountRef,
		AuthPreparation: &CandidateLLMAuthPreparation{Method: login.Method, ExactPath: login.Path, LoginDigest: CandidateLoginDigest(*login)}}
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
	observations, err := ExecuteSelectedCandidateActions(ctx, manager, FirstDiagnosisHTTPStartOptions{
		Host: cfg, SkillDir: skillDir, DataDir: dataDir, KeyDir: keyDir,
		LocalLLMManifestPath: manifest, Supervisor: &candidateGETTestSupervisor{taskID: task.ID}, CleanupTimeout: 5 * time.Second,
	}, mustFirstDiagnosisTaskNumber(task.ID), policy.RunRef, plan)
	if err != nil && CandidateFirstReadReason(err) == "" && !errors.Is(err, ErrCandidateExecutionBinding) {
		t.Fatalf("unexpected error kind: %v", err)
	}
	return reads.Load(), logins.Load(), observations, err
}
