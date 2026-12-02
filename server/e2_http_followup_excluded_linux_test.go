//go:build linux

package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/diagnosisflow"
	"github.com/Autumn-27/artex/e2proxy"
)

// 워크플로 없는 실행이 이어받은 운영자 제외 경로(최상위 excluded_paths, 작업 16 — 워크플로 원본 회차의 사용자 선택형 후속
// 검토)는 실행 정책에서만, 워크플로 칸 없이, 비지 않은 유효 패턴 목록으로 받고 지문에 들어간다. 워크플로 칸과 함께 쓰거나
// null·빈 배열·평가 단독 정책이면 거부한다.
func TestE2HTTPRunPolicyDocumentTopLevelExcludedPaths(t *testing.T) {
	_, _, base := e2HostPolicyFixture(t)
	encode := func(p E2HTTPFilePolicy) []byte {
		raw, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	_, plainFP, err := ValidateE2HTTPRunPolicyDocument(encode(base))
	if err != nil {
		t.Fatal(err)
	}
	carried := base
	carried.ExcludedPaths = []string{"/read/admin", "/read/*/secret"}
	got, carriedFP, err := ValidateE2HTTPRunPolicyDocument(encode(carried))
	if err != nil {
		t.Fatal("valid carried exclusions rejected:", err)
	}
	if carriedFP == plainFP || len(got.ExcludedPathList()) != 2 || got.Workflow != nil {
		t.Fatal("이어받은 제외 경로가 지문·정책에 실리지 않음")
	}
	both := carried
	both.Workflow = &E2HTTPWorkflowPolicy{Format: diagnosisflow.Version, Mode: "ai_auto_v1", InputSHA256: strings.Repeat("a", 64)}
	if _, _, err := ValidateE2HTTPRunPolicyDocument(encode(both)); err == nil {
		t.Fatal("워크플로 칸과 최상위 제외 경로를 함께 받음")
	}
	bad := carried
	bad.ExcludedPaths = []string{"/read/a*"}
	if _, _, err := ValidateE2HTTPRunPolicyDocument(encode(bad)); err == nil {
		t.Fatal("잘못된 제외 패턴을 받음")
	}
	var doc map[string]any
	_ = json.Unmarshal(encode(carried), &doc)
	for _, empty := range []any{nil, []string{}} {
		doc["excluded_paths"] = empty
		raw, _ := json.Marshal(doc)
		if _, _, err := ValidateE2HTTPRunPolicyDocument(raw); err == nil {
			t.Fatalf("%v exclusions accepted as no exclusions", empty)
		}
	}
	delete(doc, "excluded_paths")
	doc["Excluded_Paths"] = []string{"/read/admin"}
	raw, _ := json.Marshal(doc)
	if _, _, err := ValidateE2HTTPRunPolicyDocument(raw); err == nil {
		t.Fatal("excluded_paths case alias accepted")
	}
	if _, err := ValidateE2HTTPPolicyDocument(encode(carried), true); err == nil {
		t.Fatal("평가 단독 정책이 최상위 제외 경로를 받음")
	}
}

func TestE2HTTPFactoryExcludedPathsFieldRejectsBypasses(t *testing.T) {
	_, _, base := e2HostPolicyFixture(t)
	encode := func(p E2HTTPFilePolicy) map[string]json.RawMessage {
		t.Helper()
		raw, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]json.RawMessage
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		return doc
	}
	check := func(name string, doc map[string]json.RawMessage) {
		t.Helper()
		raw, _ := json.Marshal(doc)
		var policy E2HTTPFilePolicy
		if err := json.Unmarshal(raw, &policy); err != nil {
			t.Fatal(err)
		}
		if e2HTTPExcludedPathsField(raw, policy) {
			t.Errorf("%s accepted", name)
		}
	}
	carried := base
	carried.ExcludedPaths = []string{"/read/admin"}
	doc := encode(carried)
	doc["workflow"] = json.RawMessage("null")
	check("workflow null with top-level exclusions", doc)
	doc = encode(carried)
	doc["Excluded_Paths"] = doc["excluded_paths"]
	delete(doc, "excluded_paths")
	check("top-level case alias", doc)
	carried.Evaluation = &e2proxy.EvaluationCallerContext{RunRef: carried.RunRef, LLMBackend: e2proxy.EvaluationLLMBackendLocal, TargetKind: e2proxy.EvaluationPublicPractice}
	check("evaluation policy with top-level exclusions", encode(carried))
	workflow := base
	workflow.Workflow = &E2HTTPWorkflowPolicy{Format: diagnosisflow.Version, Mode: diagnosisflow.Auto, InputSHA256: strings.Repeat("a", 64)}
	doc = encode(workflow)
	var nested map[string]json.RawMessage
	_ = json.Unmarshal(doc["workflow"], &nested)
	for name, value := range map[string]json.RawMessage{"null": json.RawMessage("null"), "empty": json.RawMessage("[]")} {
		nested["excluded_paths"] = value
		doc["workflow"], _ = json.Marshal(nested)
		check("workflow exclusions "+name, doc)
	}
	delete(nested, "excluded_paths")
	nested["Excluded_Paths"] = json.RawMessage(`["/read/admin"]`)
	doc["workflow"], _ = json.Marshal(nested)
	check("workflow case alias", doc)
}

// 실제 factory가 워크플로 없는 실행 정책의 최상위 제외 경로를 E② 실행에 넘긴다: 제외 경로(인코딩 표기 포함)는 대상에 닿지 않고
// 제외 밖 경로는 닿는다. 워크플로 칸과 함께 쓰거나 빈 목록이면 factory가 정책을 받지 않는다.
func TestE2HTTPFactoryEnforcesCarriedExcludedPaths(t *testing.T) {
	var mu sync.Mutex
	received := map[string]int{}
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		received[r.URL.Path]++
		mu.Unlock()
		io.WriteString(w, "owned ordinary body")
	}))
	defer target.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cfg, _, policy := e2HostPolicyFixture(t)
	policy.Rules[0].Origin = target.URL
	policy.Rules[0].PathPrefix = "/read"
	policy.Rules[0].Methods = []string{"GET"}
	policy.Limits.MaxDenials = 16
	write := func(p E2HTTPFilePolicy) {
		t.Helper()
		raw, err := json.Marshal(p)
		if err != nil || os.WriteFile(cfg.PolicyFile, raw, 0o600) != nil {
			t.Fatal("owned policy write failed", err)
		}
	}
	load := func() (E2HTTPRuntimeOptions, error) {
		return LoadE2HTTPRuntimeOptions(ctx, E2HTTPFileOptions{PolicyFile: cfg.PolicyFile, Authority: &e2HTTPPolicyAuthorityFixture{ctx: ctx}, Supervisor: &e2HTTPSupervisorFixture{}})
	}
	both := policy
	both.ExcludedPaths = []string{"/read/admin"}
	both.Workflow = &E2HTTPWorkflowPolicy{Format: diagnosisflow.Version, Mode: diagnosisflow.Auto, InputSHA256: strings.Repeat("b", 64)}
	write(both)
	if _, err := load(); err == nil {
		t.Fatal("factory accepted workflow and carried exclusions together")
	}
	var doc map[string]any
	raw, _ := json.Marshal(policy)
	_ = json.Unmarshal(raw, &doc)
	doc["excluded_paths"] = []string{}
	raw, _ = json.Marshal(doc)
	if os.WriteFile(cfg.PolicyFile, raw, 0o600) != nil {
		t.Fatal("owned policy write failed")
	}
	if _, err := load(); err == nil {
		t.Fatal("factory accepted an empty carried exclusion list")
	}
	policy.ExcludedPaths = []string{"/read/admin"}
	write(policy)
	options, err := load()
	if err != nil {
		t.Fatal(err)
	}
	raw, err = os.ReadFile(cfg.PolicyFile)
	if err != nil {
		t.Fatal(err)
	}
	_, documentFP, err := ValidateE2HTTPRunPolicyDocument(raw)
	if err != nil || options.PolicyFingerprintSHA256 != documentFP || options.Workflow != nil {
		t.Fatalf("factory and document fingerprint or workflow differ: %v", err)
	}
	acquired, err := options.Acquire(ctx, E2HTTPRequest{TaskID: "17", TaskIDNumber: 17, ExplorationID: 1, IntentID: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer acquired.Release(context.Background())
	call, err := acquired.Execution.BeginCall(ctx, "command-ref")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = call.Close(context.Background()) }()
	for _, path := range []string{"/read/admin", "/read/%61dmin/7", "/read/admin;x"} {
		req, _ := http.NewRequestWithContext(ctx, "GET", target.URL+path, nil)
		if resp, r, err := call.Do(ctx, req); err == nil || resp != nil || !r.NotSent || r.Reason != e2proxy.PolicyDenied {
			t.Fatalf("%s: carried excluded path not denied by E2: %v %s", path, err, r.Reason)
		}
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", target.URL+"/read/item", nil)
	resp, r, err := call.Do(ctx, req)
	if err != nil || r.Reason != e2proxy.Complete {
		t.Fatalf("ordinary path denied: %v %s", err, r.Reason)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	mu.Lock()
	defer mu.Unlock()
	if received["/read/item"] != 1 || len(received) != 1 {
		t.Fatalf("target received %v", received)
	}
}

// 이행점검 후속(followup_only) 정책도 원본 워크플로 회차의 운영자 제외 경로를 최상위 칸으로 이어받는다(작업 16 종단 발견 —
// 워크플로 칸을 지우면 제외 경로 집행이 빠졌다). 후속 정책 검사는 이어받은 목록을 받고, 워크플로 칸은 여전히 거부한다.
func TestFollowupOnlyPolicyCarriesExcludedPaths(t *testing.T) {
	cfg, _, policy := e2HostPolicyFixture(t)
	policy.FollowupOnly = true
	policy.CaseRef = "followup-" + strings.Repeat("a", 64)
	policy.ApprovalMode = e2proxy.ApprovalPreauthorizedScope
	policy.HeaderMode = e2proxy.HeaderTestAccountPassthrough
	policy.Auth = &E2HTTPFileAuth{ModelLogin: true, PasswordResponse: e2proxy.PasswordResponseModelVisible,
		Accounts: []E2HTTPFileAuthAccount{
			{Label: "acct-a", Credential: authCredentialPin(t, cfg.AuthorityRoot, "acct-a.json", "a", "p-a")},
			{Label: "acct-b", Credential: authCredentialPin(t, cfg.AuthorityRoot, "acct-b.json", "b", "p-b")},
		}}
	origin := "https://example.invalid"
	policy.Rules = []E2HTTPFileRule{
		{Ref: "followup-login", Origin: origin, ConnectIP: "127.0.0.1", PathPrefix: "/login", PathMatch: "exact", PathScopeRef: "followup-login", Methods: []string{"POST"}},
		{Ref: "followup-object", Origin: origin, ConnectIP: "127.0.0.1", PathPrefix: "/read/item", PathMatch: "exact", PathScopeRef: "followup-object", Methods: []string{"GET"}},
	}
	policy.MaxRequests, policy.Limits.MaxAttempts, policy.Limits.MaxCalls = 10, 10, 10
	policy.Limits.MaxConcurrent = 1
	policy.ExcludedPaths = []string{"/logout", "/read/admin"}
	raw, err := json.Marshal(policy)
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := ValidateE2HTTPRunPolicyDocument(raw)
	if err != nil || !validE2HTTPFollowupPolicy(got) || len(got.ExcludedPathList()) != 2 {
		t.Fatalf("followup policy with carried exclusions rejected: %v", err)
	}
	policy.Workflow = &E2HTTPWorkflowPolicy{Format: diagnosisflow.Version, Mode: "ai_auto_v1", InputSHA256: strings.Repeat("a", 64)}
	policy.ExcludedPaths = nil
	if validE2HTTPFollowupPolicy(policy) {
		t.Fatal("followup policy accepted a workflow block")
	}
}
