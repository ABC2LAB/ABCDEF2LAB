package server

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/e2host"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/followup"
	"github.com/Autumn-27/artex/transmit"
	"github.com/Autumn-27/artex/transmit/budget"
)

// readFollowupTarget은 읽기 기반 이행점검이 다시 조회하는 합성 대상이다. 신원 확인(/me)과 주문 하나(/orders/17)만 있고, 받은
// 요청의 메서드·경로를 전부 적는다(쓰기 0건을 보려고).
type readFollowupTarget struct {
	mu   sync.Mutex
	seen []string
	// owner·cross는 계정 a·b가 주문을 조회했을 때의 응답(상태, 본문)이다.
	owner, cross func() (int, string)
}

func (f *readFollowupTarget) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.seen = append(f.seen, r.Method+" "+r.URL.Path)
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	cookie, err := r.Cookie("sid")
	if err != nil || (cookie.Value != "a" && cookie.Value != "b") {
		w.WriteHeader(401)
		return
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/me":
		_, _ = w.Write([]byte(`{"data":{"username":"` + cookie.Value + `"}}`))
	case r.Method == http.MethodGet && r.URL.Path == "/orders/17":
		respond := f.owner
		if cookie.Value == "b" {
			respond = f.cross
		}
		status, body := respond()
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	default:
		w.WriteHeader(405)
	}
}

func (f *readFollowupTarget) requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.seen...)
}

// readFollowupLease는 후속 전용 E② 실행과 두 계정 세션, 그리고 실행이 남긴 결과 사건으로 답하는 Host 검증 대역이다.
func readFollowupLease(t *testing.T, origin string) (*E2HTTPRunOptions, remediationFollowupAuth, []byte) {
	t.Helper()
	return readFollowupLeaseBudget(t, origin, 80)
}

// readFollowupLeaseBudget은 readFollowupLease와 같고 실행 예산(대상 요청 수)만 정한다.
func readFollowupLeaseBudget(t *testing.T, origin string, requests uint64) (*E2HTTPRunOptions, remediationFollowupAuth, []byte) {
	t.Helper()
	now := time.Now()
	ledger, err := budget.New(budget.Limits{MaxApprovals: 1, MaxRequestsPerApproval: 80})
	if err != nil {
		t.Fatal(err)
	}
	grant := budget.Grant{Key: budget.Key{TaskRef: "task", BudgetRef: "budget"}, Binding: budget.Binding{PolicyRef: "policy", ResetRef: "reset"},
		MaxRequests: requests, ValidFrom: now.Add(-time.Minute), ValidUntil: now.Add(time.Hour)}
	if err := ledger.Register(grant, now); err != nil {
		t.Fatal(err)
	}
	recorder := &authEventCounter{}
	rule := func(ref, path string) e2proxy.Rule {
		return e2proxy.Rule{Ref: ref, Origin: origin, ConnectIP: netip.MustParseAddr("127.0.0.1"), PathPrefix: path, PathMatch: "exact",
			PathScopeRef: ref, Methods: []string{"GET"}}
	}
	execution, err := e2proxy.NewExecution(t.Context(), e2proxy.Config{AuditVersion: e2proxy.JournalVersionV3, FollowupOnly: true,
		HeaderMode: e2proxy.HeaderTestAccountPassthrough, ApprovalMode: e2proxy.ApprovalPreauthorizedScope,
		Scope:    transmit.Scope{TaskRef: "task", RunRef: "run", CaseRef: "followup-" + strings.Repeat("a", 64), ResetRef: "reset", PolicyRef: "policy"},
		IntentID: 1, OwnerRef: "ARTEX", PolicyRevision: "revision1", AccountRef: "anonymous", SessionRef: "anonymous-session", ExpiresAt: now.Add(time.Hour),
		CheckAuthority: func() error { return nil },
		ResolveSentAccount: func(h http.Header) string {
			switch h.Get("Cookie") {
			case "sid=a":
				return "acct-a"
			case "sid=b":
				return "acct-b"
			}
			return ""
		},
		Rules:  []e2proxy.Rule{rule("followup-identity", "/me"), rule("followup-object", "/orders/17")},
		Budget: transmit.CumulativeBudget{Ledger: ledger, Key: grant.Key, Binding: grant.Binding}, Recorder: recorder,
		Limits: e2proxy.Limits{MaxAttempts: 10, MaxCalls: 10, MaxConcurrent: 1, MaxBodyBytes: 1 << 20, RequestTimeout: 2 * time.Second,
			CallTimeout: time.Minute, MaxDenials: 10, MaxTransient: 10, MaxUnknown: 10}})
	if err != nil {
		t.Fatal(err)
	}
	store := newE2HTTPSessionStore(E2HTTPSessions{"acct-a": http.Header{"Cookie": {"sid=a"}}, "acct-b": http.Header{"Cookie": {"sid=b"}}}, "run", nil)
	bindingA, okA := store.AccountBindingRef("run", "acct-a")
	bindingB, okB := store.AccountBindingRef("run", "acct-b")
	if !okA || !okB {
		t.Fatal("계정 결속")
	}
	// Host 검증 대역: 실행이 기록한 그 호출·시도의 결과 사건을 그대로 돌려준다(없으면 실패).
	verify := func(_ context.Context, ref e2host.ObservationRef) (e2host.Verification, error) {
		recorder.mu.Lock()
		defer recorder.mu.Unlock()
		for _, e := range recorder.events {
			if e.Stage == "result" && e.CallRef == ref.CallRef && e.AttemptID == ref.AttemptID && e.Sequence == ref.Sequence {
				return e2host.Verification{Event: e, Checkpoint: e2proxy.JournalCheckpoint{Version: e.Version, Scope: e.Scope, Sequence: e.Index}}, nil
			}
		}
		return e2host.Verification{}, errors.New("결과 사건 없음")
	}
	key := bytes.Repeat([]byte{9}, 32)
	auth := remediationFollowupAuth{ownerLogin: followup.LoginOK, crossLogin: followup.LoginOK, ownerBinding: bindingA, crossBinding: bindingB,
		ownerExpected: e2proxy.FollowupSubjectDigest(key, "a"), crossExpected: e2proxy.FollowupSubjectDigest(key, "b")}
	return &E2HTTPRunOptions{Execution: execution, sessionStore: store, VerifyFollowup: verify}, auth, key
}

func readFollowupPlan() followup.Plan {
	return followup.Plan{ResourceType: "order", OwnerLabel: "acct-a", OwnerRevision: strings.Repeat("1", 64),
		CrossLabel: "acct-b", CrossRevision: strings.Repeat("2", 64),
		Identity: e3contract.IdentitySpec{Path: "/me", SubjectIDPath: "data.username"},
		Read:     e3contract.ReadSpec{PathTemplate: "/orders/{id}", DataPath: ".", OwnerPath: "user.name"},
		ObjectID: "17", Path: "/orders/17", PolicyDigest: strings.Repeat("b", 64), MaxRequests: 10,
		ReadBased: true, OwnerOnlyFields: []string{"payment.card_number"}}
}

// 결정안 docs/remediation-followup-read-based-decision.md §5 시험 2·3·4·6(실행 틀): 읽기 기반 이행점검은 신원 확인 GET과 객체 조회
// GET만 보낸다. 소유 계정 조회가 여전히 성공하고(소유자 칸이 소유 계정, 소유자 전용 칸을 읽음) 교차 계정 조회가 막혔을 때만
// 고쳐짐이고, 소유 계정 조회가 실패하면 교차 조회를 보내지 않고 확인 못 함이다. 어떤 경우에도 대상에 쓰기는 0건이다.
func TestRemediationFollowupReadBasedExecution(t *testing.T) {
	const aOrder = `{"id":17,"user":{"name":"a"},"payment":{"card_number":"4111-synthetic"}}`
	ok := func(body string) func() (int, string) { return func() (int, string) { return 200, body } }
	status := func(code int) func() (int, string) { return func() (int, string) { return code, `{"detail":"no"}` } }
	for name, tc := range map[string]struct {
		owner, cross    func() (int, string)
		outcome, reason string
		// requests는 대상이 받은 요청 수다: 신원 2 + 소유 조회 1 (+ 교차 조회 1 (+ 교차 재확인 1)).
		requests int
	}{
		"cross denied":              {ok(aOrder), status(403), followup.Fixed, followup.ReasonCrossReadDenied, 5},
		"cross not found":           {ok(aOrder), status(404), followup.Fixed, followup.ReasonCrossReadDenied, 5},
		"cross reads owner's order": {ok(aOrder), ok(aOrder), followup.Reproduced, followup.ReasonCrossReadExposed, 4},
		"cross reads other data": {ok(aOrder), ok(`{"id":17,"user":{"name":"a"},"payment":{"card_number":"4222-synthetic"}}`),
			followup.Inconclusive, followup.ReasonCrossResponseAmbiguous, 4},
		"cross reads its own order": {ok(aOrder), ok(`{"id":17,"user":{"name":"b"},"payment":{"card_number":"4111-synthetic"}}`),
			followup.Inconclusive, followup.ReasonCrossResponseAmbiguous, 4},
		"cross gets public summary": {ok(aOrder), ok(`{"id":17,"user":{"name":"a"}}`), followup.Inconclusive, followup.ReasonCrossResponseAmbiguous, 4},
		// 소유 계정 조회가 실패하면 교차가 막혔더라도 고쳐짐이 아니다. 교차 조회는 보내지 않는다.
		"owner object gone":  {status(404), status(403), followup.Inconclusive, followup.ReasonObjectMissing, 3},
		"owner denied":       {status(403), status(403), followup.Inconclusive, followup.ReasonOwnerReadFailed, 3},
		"owner target error": {status(500), status(403), followup.Inconclusive, followup.ReasonTargetError, 3},
		"object now someone else's": {ok(`{"id":17,"user":{"name":"c"},"payment":{"card_number":"4111-synthetic"}}`), status(403),
			followup.Inconclusive, followup.ReasonProtectedDataUncomparable, 3},
		"owner only field hidden": {ok(`{"id":17,"user":{"name":"a"},"payment":{}}`), status(403),
			followup.Inconclusive, followup.ReasonProtectedDataUncomparable, 3},
		"owner only field echoes id": {ok(`{"id":17,"user":{"name":"a"},"payment":{"card_number":"17"}}`), status(403),
			followup.Inconclusive, followup.ReasonProtectedDataUncomparable, 3},
	} {
		t.Run(name, func(t *testing.T) {
			fake := &readFollowupTarget{owner: tc.owner, cross: tc.cross}
			target := httptest.NewServer(fake)
			defer target.Close()
			lease, auth, key := readFollowupLease(t, target.URL)
			got := runRemediationFollowupItem(t.Context(), lease, target.URL, readFollowupPlan(), auth, key)
			seen := fake.requests()
			if got.Outcome != tc.outcome || got.Reason != tc.reason || got.RuleVersion != followup.Version {
				t.Fatalf("판정 %s/%s, 기대 %s/%s (요청 %v)", got.Outcome, got.Reason, tc.outcome, tc.reason, seen)
			}
			if len(seen) != tc.requests {
				t.Fatalf("대상 요청 %d건 %v, 기대 %d건", len(seen), seen, tc.requests)
			}
			// 쓰기 0건: 대상이 받은 것은 신원 확인과 객체 조회 GET뿐이다.
			for _, request := range seen {
				if request != "GET /me" && request != "GET /orders/17" {
					t.Fatalf("읽기 기반 이행점검이 조회가 아닌 요청을 보냄: %q (전체 %v)", request, seen)
				}
			}
			if len(got.AuditRefs) != tc.requests {
				t.Fatalf("감사 참조 %d건, 요청 %d건", len(got.AuditRefs), tc.requests)
			}
		})
	}
}

// 실행 틀은 비교할 칸이 없는 계획을 받지 않는다. 읽기 기반 계획은 표식 칸 없이 소유자 칸·소유자 전용 칸이 있어야 하고, 계획
// 경로가 조회 틀과 객체 ID로 다시 만든 경로와 같아야 한다. 표식 계획은 지금처럼 표식 칸이 있어야 한다.
func TestFollowupPlanComparable(t *testing.T) {
	if !followupPlanComparable(budgetPlan()) || !followupPlanComparable(readFollowupPlan()) {
		t.Fatal("정상 계획을 받지 않음")
	}
	for name, edit := range map[string]func(*followup.Plan){
		"read plan with marker field":  func(p *followup.Plan) { p.MarkerField = "secret" },
		"read plan without owner path": func(p *followup.Plan) { p.Read.OwnerPath = "" },
		"read plan without owner only": func(p *followup.Plan) { p.OwnerOnlyFields = nil },
		"read plan with query id":      func(p *followup.Plan) { p.Read.IDQuery = "id" },
		"read plan path mismatch":      func(p *followup.Plan) { p.Path = "/orders/18" },
		"read plan id needs escaping":  func(p *followup.Plan) { p.ObjectID, p.Path = "a b", "/orders/a b" },
		// 보낼 경로(이스케이프 모양)만 맞고 정확한 경로(디코드 모양)와 다른 계획도 받지 않는다.
		"read plan escaped path":   func(p *followup.Plan) { p.ObjectID, p.Path = "a b", "/orders/a%20b" },
		"read plan other template": func(p *followup.Plan) { p.Read.PathTemplate = "/users/{id}" },
	} {
		p := readFollowupPlan()
		edit(&p)
		if followupPlanComparable(p) {
			t.Errorf("%s: 받음", name)
		}
	}
	marker := budgetPlan()
	marker.MarkerField = ""
	if followupPlanComparable(marker) {
		t.Error("표식 칸 없는 표식 계획을 받음")
	}
	marker = budgetPlan()
	marker.OwnerOnlyFields = []string{"secret"}
	if followupPlanComparable(marker) {
		t.Error("소유자 전용 칸이 실린 표식 계획을 받음")
	}
}
