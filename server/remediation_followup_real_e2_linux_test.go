//go:build linux

package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/followup"
	"github.com/Autumn-27/artex/learnedlogin"
	"golang.org/x/crypto/bcrypt"
)

// A program-only follow-up must refuse to send if the independent v3 Host is
// absent. The local target deliberately accepts login; zero sends proves the
// runtime cannot silently fall back to an unsigned v2 journal.
func TestRemediationFollowupRejectsMissingHostV3Postgres(t *testing.T) {
	helper := firstDiagnosisNativeHelper(t)
	f := newControlledLocalDatabaseFixture(t)
	installer := &db.DB{DB: f.Installer}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	manager, err := NewFirstDiagnosisManager(ctx, t.TempDir(), f.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	task, err := manager.CreateTask("synthetic remediation followup", "read original object", nil, 60, 60)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := installer.ExecContext(ctx, `UPDATE tasks SET paused=true,queued=false WHERE id=$1`, task.ID); err != nil {
		t.Fatal(err)
	}
	task.updateLifecycle(func(s *taskLifecycleState) { s.Paused = true; s.Queued = false })
	hash, err := bcrypt.GenerateFromPassword([]byte("synthetic-followup-login"), bcrypt.MinCost)
	if err != nil || installer.SetSetting(authPassKey, string(hash)) != nil {
		t.Fatal("synthetic login setting unavailable")
	}
	var mu sync.Mutex
	var seen []string
	const objectPath = "/books/v1/e3id-0123456789abcdef0123456789abcdef"
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Method+" "+r.URL.Path)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/login":
			if r.ParseForm() != nil {
				w.WriteHeader(400)
				return
			}
			user, pass := r.Form.Get("username"), r.Form.Get("password")
			if (user != "a" || pass != "p-a") && (user != "b" || pass != "p-b") {
				w.WriteHeader(401)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "sid", Value: user, Path: "/"})
			_, _ = w.Write([]byte(`{"ok":true}`))
		case r.Method == http.MethodGet && (r.URL.Path == "/me" || r.URL.Path == objectPath):
			cookie, err := r.Cookie("sid")
			if err != nil || (cookie.Value != "a" && cookie.Value != "b") {
				w.WriteHeader(401)
				return
			}
			if r.URL.Path == "/me" {
				_, _ = w.Write([]byte(`{"data":{"username":"` + cookie.Value + `"}}`))
				return
			}
			if cookie.Value == "b" {
				w.WriteHeader(404)
				return
			}
			_, _ = w.Write([]byte(`{"book_title":"e3id-0123456789abcdef0123456789abcdef","secret":"synthetic-marker"}`))
		default:
			w.WriteHeader(403)
		}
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
	policy.FollowupOnly = true
	policy.CaseRef = "followup-" + strings.Repeat("a", 64)
	policy.ApprovalMode = e2proxy.ApprovalPreauthorizedScope
	policy.HeaderMode = e2proxy.HeaderTestAccountPassthrough
	policy.Auth = &E2HTTPFileAuth{ModelLogin: true, PasswordResponse: e2proxy.PasswordResponseModelVisible,
		Accounts: []E2HTTPFileAuthAccount{
			{Label: "acct-a", Credential: authCredentialPin(t, cfg.AuthorityRoot, "acct-a.json", "a", "p-a")},
			{Label: "acct-b", Credential: authCredentialPin(t, cfg.AuthorityRoot, "acct-b.json", "b", "p-b")},
		}}
	policy.Rules = []E2HTTPFileRule{
		{Ref: "followup-login", Origin: target.URL, ConnectIP: "127.0.0.1", PathPrefix: "/login", PathMatch: "exact", PathScopeRef: "followup-login", Methods: []string{"POST"}},
		{Ref: "followup-identity", Origin: target.URL, ConnectIP: "127.0.0.1", PathPrefix: "/me", PathMatch: "exact", PathScopeRef: "followup-identity", Methods: []string{"GET"}},
		{Ref: "followup-object", Origin: target.URL, ConnectIP: "127.0.0.1", PathPrefix: objectPath, PathMatch: "exact", PathScopeRef: "followup-object", Methods: []string{"GET"}},
	}
	policy.MaxRequests, policy.Limits.MaxAttempts, policy.Limits.MaxCalls = 10, 10, 10
	policy.Limits.MaxConcurrent = 1
	policy.Limits.CallTimeoutMS, policy.Limits.RequestTimeoutMS, policy.Proxy.RequestTimeoutMS = 20000, 10000, 10000
	policy.Runtime.WorkerTimeoutMS = 30000
	raw, err := json.Marshal(policy)
	if err != nil || os.WriteFile(cfg.PolicyFile, raw, 0600) != nil {
		t.Fatal("synthetic E2 policy unavailable")
	}
	if _, _, err := ValidateE2HTTPRunPolicyDocument(raw); err != nil {
		t.Fatal("synthetic E2 policy invalid", err)
	}
	if _, err := LoadE2HTTPRuntimeOptions(ctx, E2HTTPFileOptions{PolicyFile: cfg.PolicyFile,
		Authority: &e2HTTPPolicyAuthorityFixture{ctx: ctx}, Supervisor: &e2HTTPSupervisorFixture{}}); err != nil {
		t.Fatal("synthetic E2 policy loader", err)
	}
	digest = sha256.Sum256(raw)
	grant.PolicySHA256 = hex.EncodeToString(digest[:])
	e2HostWriteApproval(t, cfg, grant)
	skillDir, dataDir, keyDir := firstDiagnosisPrivateTemp(t), firstDiagnosisPrivateTemp(t), firstDiagnosisPrivateTemp(t)
	if os.WriteFile(filepath.Join(keyDir, jwtKeyFilename), []byte("synthetic-followup-jwt-materialx"), 0600) != nil {
		t.Fatal("synthetic JWT unavailable")
	}
	manifest := firstDiagnosisSupervisorModelManifest(t, installer)
	_ = firstDiagnosisPinFixtureTaskProfile(t, installer, task)
	plan := followup.Plan{ResourceType: "book", OwnerLabel: "acct-a", CrossLabel: "acct-b",
		Identity: e3contract.IdentitySpec{Path: "/me", SubjectIDPath: "data.username"},
		Read:     e3contract.ReadSpec{PathTemplate: "/books/v1/{id}", DataPath: "."},
		ObjectID: "e3id-0123456789abcdef0123456789abcdef", Path: objectPath,
		MarkerField: "secret", PolicyDigest: strings.Repeat("b", 64), MaxRequests: 10}
	method := learnedlogin.Method{Method: "POST", Path: "/login", Format: learnedlogin.FormatForm,
		IdentifierField: "username", PasswordField: "password", SessionSource: learnedlogin.SourceSetCookie,
		SessionNames: []string{"sid"}, SessionSentAs: learnedlogin.SentAsCookie}
	if reason := method.Validate(); reason != "" {
		t.Fatal(reason)
	}
	supervisor := &candidateGETTestSupervisor{taskID: task.ID}
	results, err := ExecuteRemediationFollowup(ctx, manager, FirstDiagnosisHTTPStartOptions{
		Host: cfg, SkillDir: skillDir, DataDir: dataDir, KeyDir: keyDir,
		LocalLLMManifestPath: manifest, Supervisor: supervisor, CleanupTimeout: 5 * time.Second,
	}, mustFirstDiagnosisTaskNumber(task.ID), target.URL, []followup.Plan{plan},
		map[string]learnedlogin.Method{"acct-a": method, "acct-b": method}, nil)
	mu.Lock()
	observed := append([]string(nil), seen...)
	mu.Unlock()
	if err == nil || len(results) != 0 || len(observed) != 0 {
		var state string
		_ = f.Installer.QueryRowContext(ctx, `SELECT status FROM tasks WHERE id=$1`, task.ID).Scan(&state)
		t.Fatalf("followup E2: sends=%v results=%+v attached=%t task=%s err=%v", observed, results, supervisor.server != nil, state, err)
	}
	var status string
	var paused bool
	if err := f.Installer.QueryRowContext(ctx, `SELECT status,paused FROM tasks WHERE id=$1`, task.ID).Scan(&status, &paused); err != nil || status != "failed" || !paused {
		t.Fatal("followup without v3 Host did not fail closed", err)
	}
}
