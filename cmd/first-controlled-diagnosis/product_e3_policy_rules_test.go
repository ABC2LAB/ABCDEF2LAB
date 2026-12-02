package main

import (
	"context"
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/oracle"
	"github.com/Autumn-27/artex/server"
)

func TestProductE3PolicyRulesRequireFrozenDeclarationAndWorkerScope(t *testing.T) {
	registry, _, target, _ := declarationTestTarget(t)
	stored, err := registry.putDeclaration("ARTEX", target.ID, target.Revision, declarationTestInput())
	if err != nil {
		t.Fatal(err)
	}
	rec := productTargetRecord{Target: target, SelectedIP: "10.200.1.10", ReversibleWrites: true, WriteConsent: productWriteConsentAuto}
	policy := server.E2HTTPFilePolicy{Auth: &server.E2HTTPFileAuth{Accounts: []server.E2HTTPFileAuthAccount{{Label: "tester-a"}, {Label: "tester-b"}}},
		Rules: []server.E2HTTPFileRule{{Ref: "worker", Origin: target.Origin, ConnectIP: rec.SelectedIP, TLSSPKISHA256: target.TLSSPKISHA256, PathPrefix: "/app", Methods: []string{"GET", "POST"}}}}
	got, types := productE3PolicyRules(policy, rec, *stored.Declaration)
	if types != 1 || len(got.Rules) != 4 || !got.E3WriteConsent || !got.E3Resettable ||
		got.Rules[1].PathPrefix != "/app/me" || got.Rules[2].PathPrefix != "/app/notes" ||
		got.Rules[3].PathPrefix != "/app/notes/{id}" {
		t.Fatalf("목적 규칙 발급 실패: kinds=%d rules=%d", types, len(got.Rules))
	}
	for name, change := range map[string]func(*server.E2HTTPFilePolicy, *productTargetRecord){
		"write not approved for Worker": func(p *server.E2HTTPFilePolicy, _ *productTargetRecord) { p.Rules[0].Methods = []string{"GET"} },
		"rule ref collision":            func(p *server.E2HTTPFilePolicy, _ *productTargetRecord) { p.Rules[0].Ref = "e3-0-create" },
		"wrong path":                    func(p *server.E2HTTPFilePolicy, _ *productTargetRecord) { p.Rules[0].PathPrefix = "/outside" },
		"missing account":               func(p *server.E2HTTPFilePolicy, _ *productTargetRecord) { p.Auth.Accounts = p.Auth.Accounts[:1] },
		"no write consent":              func(_ *server.E2HTTPFilePolicy, r *productTargetRecord) { r.WriteConsent = "" },
	} {
		t.Run(name, func(t *testing.T) {
			p := policy
			p.Rules = append([]server.E2HTTPFileRule(nil), policy.Rules...)
			auth := *policy.Auth
			auth.Accounts = append([]server.E2HTTPFileAuthAccount(nil), policy.Auth.Accounts...)
			p.Auth = &auth
			r := rec
			change(&p, &r)
			result, count := productE3PolicyRules(p, r, *stored.Declaration)
			if count != 0 || len(result.Rules) != 1 || result.E3WriteConsent || result.E3Resettable {
				t.Fatalf("승인 범위 밖 목적 규칙 발급: count=%d rules=%d", count, len(result.Rules))
			}
		})
	}
}

// 목적 규칙이 한 조건이라도 범위를 벗어나면 기존 Worker 규칙은 보존하고 확정 몫만 닫는다.
func TestProductE3PolicyRulesKeepWorkerScopeWhenPurposeIsNotCovered(t *testing.T) {
	registry, _, target, _ := declarationTestTarget(t)
	stored, err := registry.putDeclaration("ARTEX", target.ID, target.Revision, declarationTestInput())
	if err != nil {
		t.Fatal(err)
	}
	base := server.E2HTTPFilePolicy{Auth: &server.E2HTTPFileAuth{Accounts: []server.E2HTTPFileAuthAccount{{Label: "tester-a"}, {Label: "tester-b"}}},
		Rules: []server.E2HTTPFileRule{
			{Ref: "worker-identity", Origin: target.Origin, ConnectIP: "10.200.1.10", TLSSPKISHA256: target.TLSSPKISHA256, PathPrefix: "/app/me", Methods: []string{"GET"}},
			{Ref: "worker-create", Origin: target.Origin, ConnectIP: "10.200.1.10", TLSSPKISHA256: target.TLSSPKISHA256, PathPrefix: "/app/notes", Methods: []string{"POST"}},
			{Ref: "worker-read", Origin: target.Origin, ConnectIP: "10.200.1.10", TLSSPKISHA256: target.TLSSPKISHA256, PathPrefix: "/app/notes", Methods: []string{"GET"}},
		}}
	rec := productTargetRecord{Target: target, SelectedIP: "10.200.1.10", ReversibleWrites: true, WriteConsent: productWriteConsentAuto}
	if got, count := productE3PolicyRules(base, rec, *stored.Declaration); count != 1 || len(got.Rules) != 6 {
		t.Fatalf("세 Worker 규칙의 정상 확정 발급 실패: count=%d rules=%d", count, len(got.Rules))
	}
	for name, change := range map[string]func(*server.E2HTTPFilePolicy, *e3contract.Declaration){
		"identity path": func(p *server.E2HTTPFilePolicy, _ *e3contract.Declaration) { p.Rules[0].PathPrefix = "/app/other" },
		"read path":     func(p *server.E2HTTPFilePolicy, _ *e3contract.Declaration) { p.Rules[2].PathPrefix = "/app/other" },
		"origin": func(p *server.E2HTTPFilePolicy, _ *e3contract.Declaration) {
			p.Rules[0].Origin = "https://other.example.test"
		},
		"ip": func(p *server.E2HTTPFilePolicy, _ *e3contract.Declaration) { p.Rules[0].ConnectIP = "10.200.1.20" },
		"spki": func(p *server.E2HTTPFilePolicy, _ *e3contract.Declaration) {
			p.Rules[0].TLSSPKISHA256 = strings.Repeat("b", 64)
		},
		"identity ref": func(p *server.E2HTTPFilePolicy, _ *e3contract.Declaration) { p.Rules[0].Ref = "e3-identity" },
		"read ref":     func(p *server.E2HTTPFilePolicy, _ *e3contract.Declaration) { p.Rules[2].Ref = "e3-0-read" },
		"privilege":    func(_ *server.E2HTTPFilePolicy, d *e3contract.Declaration) { d.AccountsSamePrivilege = false },
	} {
		t.Run(name, func(t *testing.T) {
			p := base
			p.Rules = append([]server.E2HTTPFileRule(nil), base.Rules...)
			d := *stored.Declaration
			change(&p, &d)
			got, count := productE3PolicyRules(p, rec, d)
			if count != 0 || got.E3WriteConsent || got.E3Resettable || !reflect.DeepEqual(got.Rules, p.Rules) {
				t.Fatalf("범위 밖 확정 규칙이 발급되거나 Worker 규칙이 바뀜: count=%d rules=%d", count, len(got.Rules))
			}
		})
	}
}

func TestIssueE3RulesUseCurrentConnectionPin(t *testing.T) {
	registry, _, target, _ := declarationTestTarget(t)
	if _, err := registry.putDeclaration("ARTEX", target.ID, target.Revision, declarationTestInput()); err != nil {
		t.Fatal(err)
	}
	rec, err := registry.lookup("ARTEX", target.Origin+"/app", "")
	if err != nil {
		t.Fatal(err)
	}
	registry.lookupIP = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("10.200.1.20")}, nil
	}
	registry.probe = func(context.Context, string, string, int) (string, time.Time, error) {
		return strings.Repeat("b", 64), time.Now().Add(time.Hour), nil
	}
	loaded := connectionTestProfile(registry, rec)
	loaded.policy.Rules[0].PathPrefix = "/app"
	loaded.policy.Rules[0].Methods = []string{"GET", "POST"}
	loaded.policy.MaxRequests = 100
	loaded.policy.Auth = &server.E2HTTPFileAuth{Accounts: []server.E2HTTPFileAuthAccount{{Label: "tester-a"}, {Label: "tester-b"}}}
	loaded.launch.E2HostSocket = "/run/e2-host/audit.sock"
	loaded.launch.ShutdownTimeoutSeconds = 1
	loaded.profile = urlPreparationProfile{ValidFrom: time.Now().Add(-time.Minute), ValidUntil: time.Now().Add(time.Hour), Budget: diagnosisprep.Budget{DurationSeconds: 600}}
	if err := loaded.prepareTargetConnection(t.Context(), nil, "job-e3-live"); err != nil {
		t.Fatal(err)
	}
	runs := t.TempDir()
	if err := os.Chmod(runs, 0700); err != nil {
		t.Fatal(err)
	}
	runtime := &urlPreparationRuntime{config: urlPreparationInstallation{RunsDir: runs}}
	// E③ 목적 규칙은 운영자가 고른 후보의 후속 검토 실행에만 있다(계약 selected-access-review §1).
	if _, err := runtime.issueAccessReview(loaded, "job-e3-live", server.FirstDiagnosisPreparedTask{TaskID: 42, ExplorationID: 43}, &accessReviewPlan{kind: accessPolicyObject}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(runs, "job-e3-live", "policy.json"))
	if err != nil {
		t.Fatal(err)
	}
	var issued server.E2HTTPFilePolicy
	if err := json.Unmarshal(raw, &issued); err != nil {
		t.Fatal(err)
	}
	if len(issued.Rules) != 4 || issued.Limits.E3ConfirmationRequests == nil || *issued.Limits.E3ConfirmationRequests != uint64(server.E3ConfirmationFixedRequests+server.E3ConfirmationRequestsPerType) ||
		!issued.E3WriteConsent || !issued.E3Resettable {
		t.Fatalf("확정 규칙 또는 몫 미발급: rules=%d", len(issued.Rules))
	}
	for _, rule := range issued.Rules {
		if rule.ConnectIP != "10.200.1.20" || rule.TLSSPKISHA256 != strings.Repeat("b", 64) {
			t.Fatal("회차 연결 pin과 다른 목적 규칙")
		}
	}
}

// 기능 수준 후속 비교(BFLA D1)의 목적 규칙은 신원 GET과 고른 기능의 정확한 GET 둘뿐이고 쓰기 표시가 없다. 쓰기 동의가 없어도
// 발급하지만, Worker 승인 범위 밖·계정 미결속·참조 충돌이면 확정 몫 0이다.
func TestProductE3FunctionRulesReadOnly(t *testing.T) {
	registry, _, target, _ := declarationTestTarget(t)
	stored, err := registry.putDeclaration("ARTEX", target.ID, target.Revision, declarationTestInput())
	if err != nil {
		t.Fatal(err)
	}
	rec := productTargetRecord{Target: target, SelectedIP: "10.200.1.10"}
	policy := server.E2HTTPFilePolicy{Auth: &server.E2HTTPFileAuth{Accounts: []server.E2HTTPFileAuthAccount{{Label: "admin-a"}, {Label: "tester-a"}}},
		Rules: []server.E2HTTPFileRule{{Ref: "worker", Origin: target.Origin, ConnectIP: rec.SelectedIP, TLSSPKISHA256: target.TLSSPKISHA256, PathPrefix: "/app", Methods: []string{"GET"}}}}
	plan := &accessReviewPlan{kind: accessPolicyFunction, privileged: "admin-a", unprivileged: "tester-a",
		function:  e3contract.FunctionSpec{Ref: "candidate-11", Path: "/app/admin/users", DataPath: "."},
		candidate: e3contract.Candidate{Ref: "candidate-11", Method: "GET", PathPattern: "/app/admin/users"},
		vertical:  e3contract.VerticalPolicy{MemberAccess: oracle.AccessDeny, ReadOnly: true, Registered: true}}
	got, count := productE3FunctionRules(policy, rec, *stored.Declaration, plan)
	if count != 1 || len(got.Rules) != 3 || got.E3WriteConsent || got.E3Resettable ||
		got.Rules[1].Purpose != "e3_identity" || got.Rules[1].PathPrefix != "/app/me" ||
		got.Rules[2].Purpose != "e3_function_read" || got.Rules[2].PathPrefix != "/app/admin/users" ||
		!reflect.DeepEqual(got.Rules[2].Methods, []string{"GET"}) {
		t.Fatalf("기능 비교 규칙: count=%d rules=%+v", count, got.Rules)
	}
	for name, change := range map[string]func(*server.E2HTTPFilePolicy, *accessReviewPlan){
		"function outside worker scope": func(_ *server.E2HTTPFilePolicy, p *accessReviewPlan) { p.function.Path = "/outside/users" },
		"worker without GET":            func(p *server.E2HTTPFilePolicy, _ *accessReviewPlan) { p.Rules[0].Methods = []string{"POST"} },
		"admin not bound":               func(p *server.E2HTTPFilePolicy, _ *accessReviewPlan) { p.Auth.Accounts = p.Auth.Accounts[1:] },
		"same account":                  func(_ *server.E2HTTPFilePolicy, p *accessReviewPlan) { p.unprivileged = "admin-a" },
		"object plan":                   func(_ *server.E2HTTPFilePolicy, p *accessReviewPlan) { p.kind = accessPolicyObject },
		"variable path":                 func(_ *server.E2HTTPFilePolicy, p *accessReviewPlan) { p.function.Path = "/app/admin/{id}" },
		"read only missing":             func(_ *server.E2HTTPFilePolicy, p *accessReviewPlan) { p.vertical.ReadOnly = false },
		"policy missing":                func(_ *server.E2HTTPFilePolicy, p *accessReviewPlan) { p.vertical.Registered = false },
		"member allowed":                func(_ *server.E2HTTPFilePolicy, p *accessReviewPlan) { p.vertical.MemberAccess = oracle.AccessAllow },
		"candidate path changed":        func(_ *server.E2HTTPFilePolicy, p *accessReviewPlan) { p.candidate.PathPattern = "/app/other" },
		"rule ref collision":            func(p *server.E2HTTPFilePolicy, _ *accessReviewPlan) { p.Rules[0].Ref = "e3-function" },
		"write consent present":         func(p *server.E2HTTPFilePolicy, _ *accessReviewPlan) { p.E3WriteConsent = true },
		"prior create purpose": func(p *server.E2HTTPFilePolicy, _ *accessReviewPlan) {
			p.Rules[0].Purpose = "e3_create"
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := policy
			p.Rules = append([]server.E2HTTPFileRule(nil), policy.Rules...)
			auth := *policy.Auth
			auth.Accounts = append([]server.E2HTTPFileAuthAccount(nil), policy.Auth.Accounts...)
			p.Auth = &auth
			pl := *plan
			change(&p, &pl)
			result, n := productE3FunctionRules(p, rec, *stored.Declaration, &pl)
			if n != 0 || len(result.Rules) != len(p.Rules) {
				t.Fatalf("범위 밖 기능 비교 규칙 발급: count=%d rules=%d", n, len(result.Rules))
			}
		})
	}
}

// 쿼리가 있는 기능(R4)은 정준 쿼리 원문 하나를 정확 쿼리로 싣는 목적 규칙이다. 쿼리가 붙은 경로는 접두 Worker 규칙이 덮어야 하고,
// 정준 모양이 아닌 쿼리는 계획이 유효하지 않아 몫 0이다.
func TestProductE3FunctionRulesExactQuery(t *testing.T) {
	registry, _, target, _ := declarationTestTarget(t)
	stored, err := registry.putDeclaration("ARTEX", target.ID, target.Revision, declarationTestInput())
	if err != nil {
		t.Fatal(err)
	}
	rec := productTargetRecord{Target: target, SelectedIP: "10.200.1.10"}
	policy := server.E2HTTPFilePolicy{Auth: &server.E2HTTPFileAuth{Accounts: []server.E2HTTPFileAuthAccount{{Label: "admin-a"}, {Label: "tester-a"}}},
		Rules: []server.E2HTTPFileRule{{Ref: "worker", Origin: target.Origin, ConnectIP: rec.SelectedIP, TLSSPKISHA256: target.TLSSPKISHA256, PathPrefix: "/app", Methods: []string{"GET"}}}}
	plan := &accessReviewPlan{kind: accessPolicyFunction, privileged: "admin-a", unprivileged: "tester-a",
		function:  e3contract.FunctionSpec{Ref: "candidate-11", Path: "/app/admin/report", Query: "scope=all&view=full", DataPath: "report"},
		candidate: e3contract.Candidate{Ref: "candidate-11", Method: "GET", PathPattern: "/app/admin/report"},
		vertical:  e3contract.VerticalPolicy{MemberAccess: oracle.AccessDeny, ReadOnly: true, Registered: true}}
	got, count := productE3FunctionRules(policy, rec, *stored.Declaration, plan)
	if count != 1 || len(got.Rules) != 3 || got.Rules[2].Purpose != "e3_function_read" || got.Rules[2].PathPrefix != "/app/admin/report" ||
		got.Rules[2].ExactQuery != "scope=all&view=full" || got.Rules[2].IDQuery != "" || got.Rules[1].ExactQuery != "" {
		t.Fatalf("쿼리 기능 규칙: count=%d rules=%+v", count, got.Rules)
	}
	exact := policy
	exact.Rules = []server.E2HTTPFileRule{policy.Rules[0], policy.Rules[0]}
	exact.Rules[0].PathMatch, exact.Rules[0].PathPrefix = "exact", "/app/admin/report"
	exact.Rules[1].Ref, exact.Rules[1].PathPrefix, exact.Rules[1].PathMatch = "worker-me", "/app/me", "exact"
	if _, n := productE3FunctionRules(exact, rec, *stored.Declaration, plan); n != 0 {
		t.Fatal("쿼리 기능을 정확 경로 Worker 규칙만으로 덮음")
	}
	bad := *plan
	bad.function.Query = "view=full&scope=all"
	if _, n := productE3FunctionRules(policy, rec, *stored.Declaration, &bad); n != 0 {
		t.Fatal("정준 모양이 아닌 기능 쿼리 규칙 발급")
	}
}
