package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/followup"
	"github.com/Autumn-27/artex/learnedlogin"
	"github.com/Autumn-27/artex/transmit"
	"github.com/Autumn-27/artex/transmit/budget"
)

// followupBudgetExecution은 후속 전용(FollowupOnly) E② 실행이다. 실제 송신 상한은 attempts, 누적 예산 원장은 ledgerMax다.
func followupBudgetExecution(t *testing.T, origin string, attempts, ledgerMax uint64) *e2proxy.Execution {
	t.Helper()
	now := time.Now()
	ledger, err := budget.New(budget.Limits{MaxApprovals: 1, MaxRequestsPerApproval: 80})
	if err != nil {
		t.Fatal(err)
	}
	grant := budget.Grant{Key: budget.Key{TaskRef: "task", BudgetRef: "budget"}, Binding: budget.Binding{PolicyRef: "policy", ResetRef: "reset"},
		MaxRequests: ledgerMax, ValidFrom: now.Add(-time.Minute), ValidUntil: now.Add(time.Hour)}
	if err := ledger.Register(grant, now); err != nil {
		t.Fatal(err)
	}
	e, err := e2proxy.NewExecution(t.Context(), e2proxy.Config{AuditVersion: e2proxy.JournalVersionV3, FollowupOnly: true,
		HeaderMode: e2proxy.HeaderTestAccountPassthrough, ApprovalMode: e2proxy.ApprovalPreauthorizedScope,
		Scope:    transmit.Scope{TaskRef: "task", RunRef: "run", CaseRef: "followup-" + strings.Repeat("a", 64), ResetRef: "reset", PolicyRef: "policy"},
		IntentID: 1, OwnerRef: "ARTEX", PolicyRevision: "revision1", AccountRef: "anonymous", SessionRef: "anonymous-session", ExpiresAt: now.Add(time.Hour),
		CheckAuthority: func() error { return nil },
		ResolveSentAccount: func(h http.Header) string {
			if h.Get("Cookie") == "sid=a" {
				return "acct-a"
			}
			return ""
		},
		Rules: []e2proxy.Rule{{Ref: "object", Origin: origin, ConnectIP: netip.MustParseAddr("127.0.0.1"), PathPrefix: "/books/v1/one",
			PathMatch: "exact", PathScopeRef: "object", Methods: []string{"GET"}}},
		Budget: transmit.CumulativeBudget{Ledger: ledger, Key: grant.Key, Binding: grant.Binding}, Recorder: &authEventCounter{},
		Limits: e2proxy.Limits{MaxAttempts: attempts, MaxCalls: 10, MaxConcurrent: 1, MaxBodyBytes: 1 << 20, RequestTimeout: 2 * time.Second,
			CallTimeout: time.Minute, MaxDenials: 10, MaxTransient: 10, MaxUnknown: 10}})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// E②가 시도 상한·누적 예산으로 후속 조회를 보내지 않으면 근거 칸 BudgetExhausted가 참이 되고, 보낸 조회는 그대로 둔다.
// 상한·예산에 닿지 않은 거부(결속 없는 세션 등)는 예산 소진으로 올리지 않는다.
func TestFollowupReadStepMarksE2BudgetDenial(t *testing.T) {
	var seen atomic.Int64
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer target.Close()
	for name, tc := range map[string]struct {
		attempts  uint64
		ledgerMax uint64
	}{"attempt_limit": {1, 80}, "budget_exhausted": {80, 1}} {
		t.Run(name, func(t *testing.T) {
			before := seen.Load()
			store := newE2HTTPSessionStore(E2HTTPSessions{"acct-a": http.Header{"Cookie": {"sid=a"}}}, "run", nil)
			binding, ok := store.AccountBindingRef("run", "acct-a")
			if !ok {
				t.Fatal("binding")
			}
			lease := &E2HTTPRunOptions{Execution: followupBudgetExecution(t, target.URL, tc.attempts, tc.ledgerMax), sessionStore: store}
			var refs []db.FollowupAuditRef
			budgetHit := false
			first := followupReadStep(t.Context(), lease, target.URL, "acct-a", binding, "/books/v1/one", func(*http.Response, []byte) {}, &refs, &budgetHit)
			if !first.Sent || budgetHit || seen.Load() != before+1 {
				t.Fatalf("첫 조회 %+v 예산 %v 송신 %d", first, budgetHit, seen.Load()-before)
			}
			second := followupReadStep(t.Context(), lease, target.URL, "acct-a", binding, "/books/v1/one", func(*http.Response, []byte) {}, &refs, &budgetHit)
			if second.Sent || !budgetHit || seen.Load() != before+1 {
				t.Fatalf("상한 뒤 조회 %+v 예산 %v 송신 %d", second, budgetHit, seen.Load()-before)
			}
			if got := followup.Judge(budgetPlan(), followup.Evidence{BudgetExhausted: budgetHit}); got.Reason != followup.ReasonBudgetExhausted {
				t.Fatal(got)
			}
		})
	}
	t.Run("unbound_session_is_not_budget", func(t *testing.T) {
		store := newE2HTTPSessionStore(E2HTTPSessions{"acct-b": http.Header{"Cookie": {"sid=b"}}}, "run", nil)
		binding, _ := store.AccountBindingRef("run", "acct-b")
		lease := &E2HTTPRunOptions{Execution: followupBudgetExecution(t, target.URL, 80, 80), sessionStore: store}
		var refs []db.FollowupAuditRef
		budgetHit := false
		step := followupReadStep(t.Context(), lease, target.URL, "acct-b", binding, "/books/v1/one", func(*http.Response, []byte) {}, &refs, &budgetHit)
		if step.Sent || budgetHit {
			t.Fatalf("결속 밖 세션 %+v 예산 %v", step, budgetHit)
		}
	})
}

// 이행점검 로그인은 빌린 형제 검증 방법의 출처 라벨을 그 계정 요청에만 실어 진단 로그에 빌린 방법으로 남긴다(민준 #1270 조건 3).
func TestFollowupLoginCarriesBorrowedMethodSource(t *testing.T) {
	store := newE2HTTPSessionStore(nil, "run", nil)
	var got []E2HTTPLearnedLoginRequest
	store.learned = func(_ context.Context, req E2HTTPLearnedLoginRequest) (E2HTTPLearnedLoginResult, http.Header) {
		got = append(got, req)
		return E2HTTPLearnedLoginResult{Result: E2HTTPAuthLoginFailed, Reason: learnedlogin.ReasonRejected, Transport: learnedlogin.TransportSent}, nil
	}
	p := budgetPlan()
	method := budgetLearnedMethod(t)
	methods := map[string]learnedlogin.Method{p.OwnerLabel: method, p.CrossLabel: method}
	auth := prepareRemediationFollowupAuth(t.Context(), &E2HTTPRunOptions{sessionStore: store}, p, methods,
		map[string]string{p.OwnerLabel: "acct-z"}, []byte("followup-key"))
	if auth.ownerLogin == followup.LoginOK || len(got) != 1 || got[0].Label != p.OwnerLabel || got[0].MethodFrom != "acct-z" ||
		got[0].Method.Digest() != method.Digest() {
		t.Fatalf("borrowed followup login request %+v (auth %+v)", got, auth)
	}
}

// 학습 로그인 다시 로그인이 E② 예산·시도 상한으로 거부되면 그 조치는 계정 로그인 실패가 아니라 예산 소진이다.
func TestFollowupLoginBudgetDenialJudgedBudgetExhausted(t *testing.T) {
	for name, tc := range map[string]struct {
		reason learnedlogin.Reason
		want   string
	}{
		"budget":  {learnedlogin.ReasonBudgetExhausted, followup.ReasonBudgetExhausted},
		"refused": {learnedlogin.ReasonScopeDenied, followup.ReasonAccountLoginFailed},
	} {
		t.Run(name, func(t *testing.T) {
			store := newE2HTTPSessionStore(nil, "run", nil)
			store.learned = func(context.Context, E2HTTPLearnedLoginRequest) (E2HTTPLearnedLoginResult, http.Header) {
				return E2HTTPLearnedLoginResult{Result: E2HTTPAuthNotSent, Reason: tc.reason, Transport: learnedlogin.TransportNotSent}, nil
			}
			lease := &E2HTTPRunOptions{sessionStore: store}
			p := budgetPlan()
			method := budgetLearnedMethod(t)
			methods := map[string]learnedlogin.Method{p.OwnerLabel: method, p.CrossLabel: method}
			auth := prepareRemediationFollowupAuth(t.Context(), lease, p, methods, nil, []byte("followup-key"))
			if auth.unknown || auth.ownerLogin == followup.LoginOK {
				t.Fatalf("로그인 %+v", auth)
			}
			got := runRemediationFollowupItem(t.Context(), lease, "http://127.0.0.1:1", p, auth, []byte("followup-key"))
			if got.Outcome != followup.Inconclusive || got.Reason != tc.want {
				t.Fatalf("판정 %s/%s, 기대 %s", got.Outcome, got.Reason, tc.want)
			}
		})
	}
}

func budgetPlan() followup.Plan {
	return followup.Plan{ResourceType: "book", OwnerLabel: "acct-a", OwnerRevision: strings.Repeat("1", 64),
		CrossLabel: "acct-b", CrossRevision: strings.Repeat("2", 64),
		Identity: e3contract.IdentitySpec{Path: "/me", SubjectIDPath: "data.username"},
		Read:     e3contract.ReadSpec{PathTemplate: "/books/v1/{id}", DataPath: "."},
		ObjectID: "one", Path: "/books/v1/one", MarkerField: "secret", PolicyDigest: strings.Repeat("b", 64), MaxRequests: 10}
}

func budgetLearnedMethod(t *testing.T) learnedlogin.Method {
	t.Helper()
	method := learnedlogin.Method{Method: "POST", Path: "/login", Format: learnedlogin.FormatForm,
		IdentifierField: "username", PasswordField: "password", SessionSource: learnedlogin.SourceSetCookie,
		SessionNames: []string{"sid"}, SessionSentAs: learnedlogin.SentAsCookie}
	if reason := method.Validate(); reason != "" {
		t.Fatal(reason)
	}
	return method
}
