package e2proxy

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func followupProgramFixture(t *testing.T) (*Execution, string, *atomic.Int64) {
	t.Helper()
	seen := &atomic.Int64{}
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(target.Close)
	cfg := coreConfig(t, target.URL, &coreRecorder{}, 80)
	cfg.AuditVersion = JournalVersionV3
	cfg.FollowupOnly = true
	cfg.Scope.CaseRef = "followup-" + strings.Repeat("a", 64)
	cfg.HeaderMode = HeaderTestAccountPassthrough
	cfg.CheckAuthority = func() error { return nil }
	cfg.ResolveSentAccount = func(headers http.Header) string {
		if headers.Get("Cookie") == "sid=synthetic-session" {
			return "account-a"
		}
		return ""
	}
	cfg.Rules[0].PathPrefix = "/allowed/item"
	cfg.Rules[0].PathMatch = "exact"
	cfg.Limits.MaxAttempts = 80
	e, err := NewExecution(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	return e, target.URL, seen
}

func TestFollowupProgramRequiresSeparateAuthority(t *testing.T) {
	e, _, seen := followupProgramFixture(t)
	if _, err := e.BeginProgramCall(t.Context(), ProgramFollowupRead, "old-program"); !errors.Is(err, ErrDenied) {
		t.Fatalf("ordinary program opened followup call: %v", err)
	}
	if _, err := e.BeginCallForIntent(t.Context(), 1, "worker"); !errors.Is(err, ErrDenied) {
		t.Fatalf("worker opened a call under program-only authority: %v", err)
	}
	e.cfg.Scope.CaseRef = "case"
	if _, err := e.BeginFollowupCall(t.Context(), ProgramFollowupRead, "wrong-case"); !errors.Is(err, ErrDenied) {
		t.Fatalf("unbound authority opened followup call: %v", err)
	}
	e.cfg.Scope.CaseRef = "followup-" + strings.Repeat("a", 64)
	e.cfg.E3ConfirmationRequests = 1
	if _, err := e.BeginFollowupCall(t.Context(), ProgramFollowupRead, "e3-share"); !errors.Is(err, ErrDenied) {
		t.Fatalf("E③ share opened followup call: %v", err)
	}
	if seen.Load() != 0 || e.Snapshot().Counts.Attempts != 0 {
		t.Fatal("rejected followup transmitted or consumed attempts")
	}
}

func TestFollowupReadRequiresExactAuthorizedAccountGET(t *testing.T) {
	e, origin, seen := followupProgramFixture(t)
	call, err := e.BeginFollowupCall(t.Context(), ProgramFollowupRead, "followup-read")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = call.Close(t.Context()) }()
	for _, req := range []*http.Request{
		coreRequest(t, "GET", origin+"/allowed/item"),
		coreRequest(t, "GET", origin+"/allowed/other"),
		coreRequest(t, "POST", origin+"/allowed/item"),
	} {
		if receipt, err := call.FollowupRead(t.Context(), req, func(*http.Response, []byte) {}); !errors.Is(err, ErrDenied) || receipt.ForwardAttempted {
			t.Fatalf("invalid read sent: %+v %v", receipt, err)
		}
	}
	if seen.Load() != 0 {
		t.Fatal("read sent before bound account and exact scope")
	}
	req := coreRequest(t, "GET", origin+"/allowed/item")
	req.Header.Set("Cookie", "sid=synthetic-session")
	if _, _, err := call.Do(t.Context(), req); !errors.Is(err, ErrConfig) {
		t.Fatalf("raw followup read exposed body: %v", err)
	}
	var inspected string
	receipt, err := call.FollowupRead(t.Context(), req, func(_ *http.Response, body []byte) { inspected = string(body) })
	if err != nil || inspected != `{"ok":true}` || !receipt.ForwardAttempted || !receipt.AuditComplete || !receipt.ResponseComplete || seen.Load() != 1 {
		t.Fatalf("bound read failed: %+v %v", receipt, err)
	}
}
