package server

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/Autumn-27/artex/followup"
)

// anonymousFollowupTarget은 readFollowupTarget에 세션 없는 조회 응답을 더한 합성 대상이다. 세션 없는 /orders/17 요청이 받은
// 자격 헤더를 적는다.
type anonymousFollowupTarget struct {
	readFollowupTarget
	anonymous  func() (int, string)
	mu         sync.Mutex
	anonHeader []http.Header
}

func (f *anonymousFollowupTarget) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if _, err := r.Cookie("sid"); err != nil && r.Method == http.MethodGet && r.URL.Path == "/orders/17" {
		f.readFollowupTarget.mu.Lock()
		f.seen = append(f.seen, "ANON GET "+r.URL.Path)
		f.readFollowupTarget.mu.Unlock()
		f.mu.Lock()
		f.anonHeader = append(f.anonHeader, r.Header.Clone())
		f.mu.Unlock()
		status, body := f.anonymous()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
		return
	}
	f.readFollowupTarget.ServeHTTP(w, r)
}

func anonymousFollowupPlan() followup.Plan {
	p := readFollowupPlan()
	p.AnonymousRead = true
	return p
}

// 결정안 docs/unauthenticated-owner-data-decision.md §3-6·§10 시험 6(실행 틀): 인증 없이 열림 계획은 소유 조회 뒤 같은 경로를
// 자격 헤더 없이 한 번 보내고, 막혔을 때만 교차 조회로 간다. 세션 없음 막힘 + 교차 막힘 + 소유 읽힘 → 고쳐짐, 세션 없음 열림 →
// 재현됨, 세션 없음 막힘 + 교차 열림 → 재현됨 + 새 사유, 소유 조회 실패 → 확인 못 함(세션 없는 조회도 안 보냄).
func TestRemediationFollowupAnonymousOpenExecution(t *testing.T) {
	const aOrder = `{"id":17,"user":{"name":"a"},"payment":{"card_number":"4111-synthetic"}}`
	ok := func(body string) func() (int, string) { return func() (int, string) { return 200, body } }
	status := func(code int) func() (int, string) { return func() (int, string) { return code, `{"detail":"no"}` } }
	for name, tc := range map[string]struct {
		owner, anonymous, cross func() (int, string)
		outcome, reason         string
		// seen은 대상이 받은 요청 차례다.
		seen []string
	}{
		"anonymous and cross denied": {ok(aOrder), status(401), status(403), followup.Fixed, followup.ReasonCrossReadDenied,
			[]string{"GET /me", "GET /me", "GET /orders/17", "ANON GET /orders/17", "GET /orders/17", "GET /me"}},
		"anonymous still open": {ok(aOrder), ok(aOrder), status(403), followup.Reproduced, followup.ReasonAnonymousReadExposed,
			[]string{"GET /me", "GET /me", "GET /orders/17", "ANON GET /orders/17"}},
		"anonymous denied, cross open": {ok(aOrder), status(401), ok(aOrder), followup.Reproduced, followup.ReasonCrossReadExposedAfterAnonymousDenied,
			[]string{"GET /me", "GET /me", "GET /orders/17", "ANON GET /orders/17", "GET /orders/17"}},
		"anonymous public summary": {ok(aOrder), ok(`{"id":17,"user":{"name":"a"}}`), status(403), followup.Inconclusive, followup.ReasonAnonymousResponseAmbiguous,
			[]string{"GET /me", "GET /me", "GET /orders/17", "ANON GET /orders/17"}},
		"owner object gone": {status(404), status(401), status(403), followup.Inconclusive, followup.ReasonObjectMissing,
			[]string{"GET /me", "GET /me", "GET /orders/17"}},
		"owner denied": {status(403), status(401), status(403), followup.Inconclusive, followup.ReasonOwnerReadFailed,
			[]string{"GET /me", "GET /me", "GET /orders/17"}},
	} {
		t.Run(name, func(t *testing.T) {
			fake := &anonymousFollowupTarget{readFollowupTarget: readFollowupTarget{owner: tc.owner, cross: tc.cross}, anonymous: tc.anonymous}
			target := httptest.NewServer(fake)
			defer target.Close()
			lease, auth, key := readFollowupLease(t, target.URL)
			got := runRemediationFollowupItem(t.Context(), lease, target.URL, anonymousFollowupPlan(), auth, key)
			seen := fake.requests()
			if got.Outcome != tc.outcome || got.Reason != tc.reason || got.RuleVersion != followup.Version {
				t.Fatalf("판정 %s/%s, 기대 %s/%s (요청 %v)", got.Outcome, got.Reason, tc.outcome, tc.reason, seen)
			}
			if len(seen) != len(tc.seen) {
				t.Fatalf("대상 요청 %v, 기대 %v", seen, tc.seen)
			}
			for i := range seen {
				if seen[i] != tc.seen[i] {
					t.Fatalf("대상 요청 %v, 기대 %v", seen, tc.seen)
				}
			}
			if len(got.AuditRefs) != len(tc.seen) {
				t.Fatalf("감사 참조 %d건, 요청 %d건", len(got.AuditRefs), len(tc.seen))
			}
			// 세션 없는 조회는 자격 헤더 없이 나간다.
			fake.mu.Lock()
			defer fake.mu.Unlock()
			for _, h := range fake.anonHeader {
				if h.Get("Cookie") != "" || h.Get("Authorization") != "" {
					t.Fatalf("세션 없는 조회에 자격 헤더: %v", h)
				}
			}
		})
	}
}

// 조치 하나 10건 상한에 여유가 없다. 예산이 세션 없는 조회 앞에서 바닥나면 고쳐짐이 아니라 budget_exhausted(확인 못 함)다.
func TestRemediationFollowupAnonymousOpenBudgetExhausted(t *testing.T) {
	const aOrder = `{"id":17,"user":{"name":"a"},"payment":{"card_number":"4111-synthetic"}}`
	for name, requests := range map[string]uint64{"before anonymous read": 3, "before cross read": 4, "before cross recheck": 5} {
		t.Run(name, func(t *testing.T) {
			fake := &anonymousFollowupTarget{readFollowupTarget: readFollowupTarget{
				owner: func() (int, string) { return 200, aOrder }, cross: func() (int, string) { return 403, `{}` }},
				anonymous: func() (int, string) { return 401, `{}` }}
			target := httptest.NewServer(fake)
			defer target.Close()
			lease, auth, key := readFollowupLeaseBudget(t, target.URL, requests)
			got := runRemediationFollowupItem(t.Context(), lease, target.URL, anonymousFollowupPlan(), auth, key)
			if got.Outcome != followup.Inconclusive || got.Reason != followup.ReasonBudgetExhausted {
				t.Fatalf("판정 %s/%s (요청 %v)", got.Outcome, got.Reason, fake.requests())
			}
			if uint64(len(fake.requests())) != requests {
				t.Fatalf("대상 요청 %v, 예산 %d", fake.requests(), requests)
			}
		})
	}
}

// 로그인을 뺀 몫(조치 하나 10건 − 계정별 CSRF GET·로그인 POST 4건 = 6건)이면 고쳐짐까지 간다. 요청이 하나라도 늘면 이 시험이
// 깨져서, 조치 하나일 때 상한 여유 0건(10건 유지, 이동찬 리뷰 2026-12-09)이 무너진 것을 알린다.
func TestRemediationFollowupAnonymousOpenFixedWithinLoginFreeBudget(t *testing.T) {
	const aOrder = `{"id":17,"user":{"name":"a"},"payment":{"card_number":"4111-synthetic"}}`
	const loginFree = followupRequestsPerItem - 4
	fake := &anonymousFollowupTarget{readFollowupTarget: readFollowupTarget{
		owner: func() (int, string) { return 200, aOrder }, cross: func() (int, string) { return 403, `{}` }},
		anonymous: func() (int, string) { return 401, `{}` }}
	target := httptest.NewServer(fake)
	defer target.Close()
	lease, auth, key := readFollowupLeaseBudget(t, target.URL, loginFree)
	got := runRemediationFollowupItem(t.Context(), lease, target.URL, anonymousFollowupPlan(), auth, key)
	if got.Outcome != followup.Fixed || got.Reason != followup.ReasonCrossReadDenied {
		t.Fatalf("판정 %s/%s (요청 %v)", got.Outcome, got.Reason, fake.requests())
	}
	if len(fake.requests()) != loginFree {
		t.Fatalf("대상 요청 %v, 기대 %d건", fake.requests(), loginFree)
	}
}

// 세션 없는 조회 계획은 읽기 기반 계획만 받는다.
func TestFollowupPlanComparableAnonymous(t *testing.T) {
	if !followupPlanComparable(anonymousFollowupPlan()) {
		t.Fatal("인증 없이 열림 읽기 기반 계획을 받지 않음")
	}
	marker := budgetPlan()
	marker.AnonymousRead = true
	if followupPlanComparable(marker) {
		t.Fatal("세션 없는 조회가 실린 표식 계획을 받음")
	}
}
