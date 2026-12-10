package agent

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"iter"
	"math/big"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"fmt"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
	"github.com/Autumn-27/artex/transmit"
	"github.com/Autumn-27/artex/transmit/budget"
	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/harness"
	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
)

// e2WorkerCredentialFixture keeps this synthetic test valid across the
// pre- and post-header-mode e2proxy contract. It does not select a product mode.
func e2WorkerCredentialFixture(t *testing.T, cfg e2proxy.Config, modes ...e2proxy.HeaderMode) e2proxy.Config {
	t.Helper()
	mode := reflect.ValueOf(&cfg).Elem().FieldByName("HeaderMode")
	if !mode.IsValid() {
		return cfg
	}
	if mode.Kind() != reflect.String || !mode.CanSet() {
		t.Fatal("unexpected e2proxy header mode field")
	}
	selected := e2proxy.HeaderProtectedSessionProposal
	if len(modes) > 0 && modes[0] != "" {
		selected = modes[0]
	}
	mode.SetString(string(selected))
	for i := range cfg.Rules {
		if selected == e2proxy.HeaderTestAccountPassthrough {
			cfg.Rules[i].Headers = nil
			continue
		}
		credentialHeaders := reflect.ValueOf(&cfg.Rules[i]).Elem().FieldByName("CredentialHeaders")
		if !credentialHeaders.IsValid() || !credentialHeaders.CanSet() || credentialHeaders.Type() != reflect.TypeOf(http.Header{}) {
			t.Fatal("unexpected e2proxy credential header field")
		}
		credentialHeaders.Set(reflect.ValueOf(cfg.Rules[i].Headers.Clone()))
		cfg.Rules[i].Headers = nil
	}
	return cfg
}

func e2WorkerFixture(t *testing.T, ids ...int64) (*e2proxy.Execution, *e2runner.Runner, E2HTTPExecution) {
	return e2WorkerFixtureTarget(t, "http://example.invalid", "/", ids...)
}
func e2WorkerFixtureTarget(t *testing.T, origin, prefix string, ids ...int64) (*e2proxy.Execution, *e2runner.Runner, E2HTTPExecution) {
	return e2WorkerFixtureTargetMode(t, origin, prefix, "", ids...)
}

func e2WorkerFixtureTargetMode(t *testing.T, origin, prefix string, mode e2proxy.HeaderMode, ids ...int64) (*e2proxy.Execution, *e2runner.Runner, E2HTTPExecution) {
	t.Helper()
	taskID, intentID := int64(7), int64(22)
	if len(ids) == 2 {
		taskID, intentID = ids[0], ids[1]
	}
	taskRef := strconv.FormatInt(taskID, 10)
	root, err := os.MkdirTemp("", "e2wa-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	journal, err := e2proxy.CreateJournal(root, "worker.audit", bytes.Repeat([]byte{3}, 32))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { journal.Close() })
	ledger, err := budget.New(budget.Limits{MaxApprovals: 1, MaxRequestsPerApproval: 20})
	if err != nil {
		t.Fatal(err)
	}
	key := budget.Key{TaskRef: taskRef, BudgetRef: "budget-1"}
	binding := budget.Binding{PolicyRef: "policy-1", ResetRef: "reset-1"}
	now := time.Now()
	if err := ledger.Register(budget.Grant{Key: key, Binding: binding, MaxRequests: 10, ValidFrom: now.Add(-time.Minute), ValidUntil: now.Add(time.Hour)}, now); err != nil {
		t.Fatal(err)
	}
	execution, err := e2proxy.NewExecution(context.Background(), e2WorkerCredentialFixture(t, e2proxy.Config{ApprovalMode: e2proxy.ApprovalPreauthorizedScope,
		Scope:    transmit.Scope{TaskRef: taskRef, RunRef: "worker-run-1", CaseRef: "case-1", ResetRef: "reset-1", PolicyRef: "policy-1"},
		IntentID: intentID, OwnerRef: "ARTEX", PolicyRevision: "revision-1", AccountRef: "account-1", SessionRef: "session-1", ExpiresAt: now.Add(time.Hour),
		Rules:  []e2proxy.Rule{{Ref: "rule-1", Origin: origin, ConnectIP: netip.MustParseAddr("127.0.0.1"), PathPrefix: prefix, PathScopeRef: "path-1", Methods: []string{"GET"}, Headers: http.Header{"Authorization": {"Bearer keep-secret"}}}},
		Budget: transmit.CumulativeBudget{Ledger: ledger, Key: key, Binding: binding}, Recorder: journal,
		Limits: e2proxy.Limits{MaxAttempts: 20, MaxCalls: 10, MaxConcurrent: 2, MaxBodyBytes: 4096, RequestTimeout: time.Second, CallTimeout: 2 * time.Second, MaxDenials: 4, MaxTransient: 4, MaxUnknown: 4},
	}, mode))
	if err != nil {
		t.Fatal(err)
	}
	ca, certPEM := e2WorkerCA(t)
	helper := filepath.Join(root, "helper")
	// This helper is a never-executed fixture for constructor/binding tests.
	// Success-path tool-return tests use the private adapter seam and make no
	// namespace, model, target, or end-to-end deployment claim.
	if err := os.WriteFile(helper, []byte("#!/bin/sh\nexit 7\n"), 0700); err != nil {
		t.Fatal(err)
	}
	cert := filepath.Join(root, "ca.pem")
	if err := os.WriteFile(cert, certPEM, 0600); err != nil {
		t.Fatal(err)
	}
	runner, err := e2runner.New(e2runner.Config{
		Execution: execution, Helper: helper, RootDir: root, CACert: cert,
		Proxy:          e2proxy.ProxyConfig{CA: ca, HeaderTimeout: time.Second, RequestTimeout: time.Second, MaxHeaderBytes: 8192, MaxConnections: 4},
		CommandTimeout: time.Second, DrainTimeout: time.Second, OutputLimit: 4096,
	})
	if err != nil {
		t.Fatal(err)
	}
	control, err := NewE2HTTPControl(taskRef, 10)
	if err != nil {
		t.Fatal(err)
	}
	host := E2HTTPExecution{Runner: localRunnerForTest{runner}, Control: control, TaskID: taskID, IntentID: intentID, TaskRef: taskRef, RunRef: "worker-run-1", MaxTurns: 3, MaxDuration: time.Second}
	return execution, runner, host
}

func e2WorkerCA(t *testing.T) (tls.Certificate, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "synthetic worker CA"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func TestE2HTTPWorkerBindingAndMixedMode(t *testing.T) {
	_, _, binding := e2WorkerFixture(t)
	intent := &db.Node{ID: 22, Kind: db.KindIntent}
	if err := validateE2HTTPExecution(context.Background(), binding, 7, intent); err != nil {
		t.Fatal(err)
	}
	cases := map[string]func(*E2HTTPExecution){
		"missing runner":        func(b *E2HTTPExecution) { b.Runner = nil },
		"numeric task mismatch": func(b *E2HTTPExecution) { b.TaskID = 8 },
		"intent mismatch":       func(b *E2HTTPExecution) { b.IntentID = 23 },
		"opaque task mismatch":  func(b *E2HTTPExecution) { b.TaskRef = "task-7" },
		"run mismatch":          func(b *E2HTTPExecution) { b.RunRef = "other-run" },
		"unbounded turns":       func(b *E2HTTPExecution) { b.MaxTurns = 0 },
		"unbounded duration":    func(b *E2HTTPExecution) { b.MaxDuration = 0 },
		"turn ceiling":          func(b *E2HTTPExecution) { b.MaxTurns = e2HTTPMaxWorkerTurns + 1 },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			b := binding
			change(&b)
			if err := validateE2HTTPExecution(context.Background(), b, 7, intent); !errors.Is(err, ErrE2HTTPBinding) {
				t.Fatalf("error = %v", err)
			}
		})
	}
	if err := validateE2HTTPExecution(context.Background(), binding, 7, &db.Node{ID: 22, Kind: db.KindFact}); !errors.Is(err, ErrE2HTTPBinding) {
		t.Fatalf("wrong kind: %v", err)
	}
	mixed := WithControlledReadExecution(context.Background(), ControlledReadExecution{})
	if err := validateE2HTTPExecution(mixed, binding, 7, intent); !errors.Is(err, ErrE2HTTPBinding) {
		t.Fatalf("mixed mode: %v", err)
	}
	ctx := WithE2HTTPExecution(context.Background(), binding)
	got, ok := e2HTTPExecutionFrom(ctx)
	if !ok || got.Runner != binding.Runner || got.RunRef != binding.RunRef {
		t.Fatal("binding not retained")
	}
	if isE2HTTPPlanning(ctx) || !isE2HTTPPlanning(WithE2HTTPPlanning(ctx)) {
		t.Fatal("planning marker mismatch")
	}
}

func TestE2HTTPWorkerMalformedBindingNeverCallsModel(t *testing.T) {
	provider := &e2WorkerProvider{}
	worker := NewWorker(provider, "synthetic", t.TempDir(), nil, 10000, 3)
	ctx := WithE2HTTPExecution(context.Background(), E2HTTPExecution{TaskID: 8})
	_, _, err := worker.Execute(ctx, "worker", 7, nil, nil, &db.Node{ID: 22, Kind: db.KindIntent}, nil, nil, nil, nil)
	if !errors.Is(err, ErrE2HTTPBinding) || provider.calls != 0 {
		t.Fatalf("error=%v model calls=%d", err, provider.calls)
	}
}

func TestE2HTTPBashStrictInputAndTimeout(t *testing.T) {
	cases := map[string]string{
		"background true":    `{"command":"true","run_in_background":true}`,
		"background false":   `{"command":"true","run_in_background":false}`,
		"unknown field":      `{"command":"true","env":{"TOKEN":"x"}}`,
		"duplicate command":  `{"command":"one","command":"two"}`,
		"duplicate timeout":  `{"command":"true","timeout_ms":1,"timeout_ms":2}`,
		"zero timeout":       `{"command":"true","timeout_ms":0}`,
		"negative timeout":   `{"command":"true","timeout_ms":-1}`,
		"fractional timeout": `{"command":"true","timeout_ms":1.5}`,
		"string timeout":     `{"command":"true","timeout_ms":"1"}`,
		"empty command":      `{"command":" "}`,
		"nul command":        `{"command":"a\u0000b"}`,
		"not object":         `["true"]`,
		"trailing object":    `{"command":"true"}{}`,
		"missing command":    `{}`,
	}
	for name, input := range cases {
		t.Run(name, func(t *testing.T) {
			if _, _, err := parseE2HTTPBash(json.RawMessage(input), 2*time.Second); err == nil {
				t.Fatal("accepted malformed input")
			}
		})
	}
	command, timeout, err := parseE2HTTPBash(json.RawMessage(`{"command":"printf one; printf two","timeout_ms":1500}`), 2*time.Second)
	if err != nil || command != "printf one; printf two" || timeout != 1500*time.Millisecond {
		t.Fatalf("valid command=%q timeout=%v error=%v", command, timeout, err)
	}
	large, _ := json.Marshal(map[string]any{"command": strings.Repeat("a", e2HTTPMaxCommandBytes+1)})
	if _, _, err := parseE2HTTPBash(large, 2*time.Second); err == nil {
		t.Fatal("oversized command accepted")
	}
	escaped, _ := json.Marshal(map[string]any{"command": strings.Repeat("\n", e2HTTPMaxCommandBytes-1) + "x"})
	if _, _, err := parseE2HTTPBash(escaped, 2*time.Second); err != nil {
		t.Fatalf("bounded escaped command refused: %v", err)
	}
	if _, _, err := parseE2HTTPBash(json.RawMessage{123, 34, 99, 111, 109, 109, 97, 110, 100, 34, 58, 34, 255, 34, 125}, time.Second); err == nil {
		t.Fatal("invalid UTF8 accepted")
	}
}

func completedE2WorkerResult() e2runner.Result {
	return e2runner.Result{
		ToolOutput: "target output",
		Trusted:    e2runner.TrustedResult{Version: e2proxy.Version, Call: e2proxy.CallResult{CallRef: "synthetic-call", IntentID: 22, AuditComplete: true, Final: true}, ProcessBashExited: true, ProcessDrained: true, ProxyDrained: true, Final: true, Classification: "completed"},
	}
}

func TestE2HTTPPolicyCountsOutrankNonzeroExit(t *testing.T) {
	result := completedE2WorkerResult()
	result.Trusted.Execution.AuditComplete = true
	result.Trusted.Classification = "tool_failure"
	result.Trusted.ProcessBashExited = true
	result.Trusted.ExitCode = 22
	result.Trusted.Call.Counts.Denied = 1
	result.Trusted.Call.Counts.ForwardAttempted = 1
	if e2HTTPRunnerFailed(e2runner.ErrUnavailable, result) ||
		e2HTTPPolicyClassification(result) != "partial_policy_denial" {
		t.Fatal("a final mixed refusal was treated as an ordinary tool failure")
	}
	result.Trusted.Call.Counts.ForwardAttempted = 0
	if got := e2HTTPPolicyClassification(result); got != "policy_not_executed" {
		t.Fatalf("denied before transmission=%s", got)
	}
	result.Trusted.Call.Counts.Denied = 0
	result.Trusted.Call.Counts.Unsupported = 1
	if got := e2HTTPPolicyClassification(result); got != "unsupported" {
		t.Fatalf("unsupported before transmission=%s", got)
	}
	result.Trusted.Call.Counts.Unknown = 1
	if got := e2HTTPPolicyClassification(result); got != "tool_failure" {
		t.Fatalf("unknown outcome was hidden by policy counts: %s", got)
	}
	result.Trusted.Call.Counts.Unknown = 0
	result.Trusted.Call.Counts.Denied = 1
	result.Trusted.Classification = "result_unknown"
	if got := e2HTTPPolicyClassification(result); got != "result_unknown" {
		t.Fatalf("explicit unknown was hidden by policy counts: %s", got)
	}
	result.Trusted.Call.AuditComplete = false
	if !e2HTTPRunnerFailed(e2runner.ErrUnavailable, result) {
		t.Fatal("incomplete audit was treated as an ordinary shell exit")
	}
}

func TestE2HTTPBashNonzeroExitDoesNotBecomeRunnerFailure(t *testing.T) {
	execution, _, _ := e2WorkerFixture(t)
	state := &e2HTTPToolState{}
	calls := 0
	tool := e2WorkerBashTool(t, execution, func(context.Context, string) (e2runner.Result, error) {
		calls++
		result := completedE2WorkerResult()
		result.Trusted.Classification = "tool_failure"
		result.Trusted.ExitCode = 3
		return result, e2runner.ErrUnavailable
	}, time.Second, state)
	for i := 0; i < 2; i++ {
		result, err := tool.Call(context.Background(), json.RawMessage(`{"command":"echo fixture"}`), nil)
		if err != nil || !result.IsError || state.runnerFailed || state.halted || calls != i+1 {
			t.Fatalf("ordinary nonzero exit i=%d calls=%d state=%+v err=%v", i, calls, state, err)
		}
	}
}

func TestE2HTTPInitializationCancellationRequiresClosedEvidence(t *testing.T) {
	closed := completedE2WorkerResult()
	closed.Trusted.Execution.AuditComplete = true
	closed.Trusted.ProcessBashExited = false
	closed.Trusted.Classification = "terminated"
	closed.Trusted.Termination = e2runner.TerminationCanceled
	if e2HTTPRunnerFailed(e2runner.ErrUnavailable, closed) {
		t.Fatal("확인된 초기화 중지를 격리 장애로 처리")
	}
	for name, mutate := range map[string]func(*e2runner.Result){
		"call-open": func(r *e2runner.Result) { r.Trusted.Call.Final = false },
		"process":   func(r *e2runner.Result) { r.Trusted.ProcessDrained = false },
		"proxy":     func(r *e2runner.Result) { r.Trusted.ProxyDrained = false },
		"audit":     func(r *e2runner.Result) { r.Trusted.Call.AuditComplete = false },
		"unknown":   func(r *e2runner.Result) { r.Trusted.Call.Counts.Unknown = 1 },
		"failure":   func(r *e2runner.Result) { r.Trusted.Classification = "isolation_unavailable" },
		"cause":     func(r *e2runner.Result) { r.Trusted.Termination = "" },
	} {
		changed := closed
		mutate(&changed)
		if !e2HTTPRunnerFailed(e2runner.ErrUnavailable, changed) {
			t.Fatal("미확인 중지·장애를 정상 중지로 처리", name)
		}
	}
}

// 명령 시간 상한에 닿아 멈춘 명령은 runner 장애가 아니라 그 명령의 실패다(계약 열린 항목 2). 모델에 오류로 돌려주고
// 같은 intent에서 다음 명령을 받는다. 프록시 장애는 원인이 남아도 runner 장애로 멈춘다.
func TestE2HTTPBashCommandTimeoutIsNotRunnerFailure(t *testing.T) {
	timedOut := func(termination string) e2runner.Result {
		result := completedE2WorkerResult()
		result.Trusted.Classification = "transient_failure"
		result.Trusted.Termination = termination
		result.Trusted.ProcessBashExited = false
		result.Trusted.Execution.AuditComplete = true
		return result
	}
	if e2HTTPRunnerFailed(e2runner.ErrUnavailable, timedOut(e2runner.TerminationTimeout)) {
		t.Fatal("timed-out command treated as runner failure")
	}
	// 정책 거부·미지원 뒤 시간 상한(실행기 분류가 거부·미지원)도 그 명령의 실패다(#578 이동찬 리뷰).
	for class, counts := range map[string]e2proxy.Counts{"policy_not_executed": {Denied: 1}, "unsupported": {Unsupported: 1}} {
		result := timedOut(e2runner.TerminationTimeout)
		result.Trusted.Classification, result.Trusted.Call.Counts = class, counts
		if e2HTTPRunnerFailed(e2runner.ErrUnavailable, result) {
			t.Fatalf("%s after a timeout treated as runner failure", class)
		}
	}
	// 시간 상한이 아니거나 결과 불명 송신이 있으면 거부 분류도 지금처럼 runner 장애다(bash가 끝나지 않음).
	denied := timedOut("")
	denied.Trusted.Classification, denied.Trusted.Call.Counts = "policy_not_executed", e2proxy.Counts{Denied: 1}
	if !e2HTTPRunnerFailed(e2runner.ErrUnavailable, denied) {
		t.Fatal("denial without bash exit or timeout accepted")
	}
	for name, change := range map[string]func(*e2runner.Result){
		"proxy-unavailable": func(r *e2runner.Result) { r.Trusted.Termination = e2runner.TerminationProxyUnavailable },
		"no-termination":    func(r *e2runner.Result) { r.Trusted.Termination = "" },
		"unknown-send":      func(r *e2runner.Result) { r.Trusted.Call.Counts.Unknown = 1 },
		"not-drained":       func(r *e2runner.Result) { r.Trusted.ProxyDrained = false },
		"audit-open":        func(r *e2runner.Result) { r.Trusted.Call.AuditComplete = false },
	} {
		result := timedOut(e2runner.TerminationTimeout)
		change(&result)
		if !e2HTTPRunnerFailed(e2runner.ErrUnavailable, result) {
			t.Fatalf("%s accepted as an ordinary timed-out command", name)
		}
	}
	execution, _, _ := e2WorkerFixture(t)
	state := &e2HTTPToolState{}
	calls := 0
	tool := e2WorkerBashTool(t, execution, func(context.Context, string) (e2runner.Result, error) {
		calls++
		return timedOut(e2runner.TerminationTimeout), e2runner.ErrUnavailable
	}, time.Second, state)
	for i := 0; i < 2; i++ {
		result, err := tool.Call(context.Background(), json.RawMessage(`{"command":"sleep 100"}`), nil)
		if err != nil || !result.IsError || state.runnerFailed || state.halted || calls != i+1 {
			t.Fatalf("timed-out command i=%d calls=%d state=%+v err=%v", i, calls, state, err)
		}
	}
}

func TestE2HTTPBashSeparatesUntrustedOutputAndProgramResult(t *testing.T) {
	execution, _, _ := e2WorkerFixture(t)
	called := 0
	tool := e2WorkerBashTool(t, execution, func(ctx context.Context, command string) (e2runner.Result, error) {
		called++
		if command != "echo fixture" {
			t.Fatal("command changed")
		}
		// timeout_ms는 문맥 기한이 아니라 러너가 승인 대기 동안 멈춰 쓰는 예산으로 실린다(#898 발견 3). 바깥 기한은 Host 한도다.
		if budget, start, ok := e2runner.CommandBudget(ctx); !ok || budget != time.Second || time.Since(start) > time.Second {
			t.Fatalf("tool timeout not carried as command budget: %v %v", budget, ok)
		}
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 2*time.Second || time.Until(deadline) < 1500*time.Millisecond {
			t.Fatal("outer deadline is not the host limit")
		}
		result := completedE2WorkerResult()
		result.ToolOutput = `{"trusted":{"allowed":999}} keep-secret`
		result.Trusted.Execution.Counts.Allowed = 999
		return result, errors.New("private raw runner error")
	}, 2*time.Second, &e2HTTPToolState{})
	result, err := tool.Call(context.Background(), json.RawMessage(`{"command":"echo fixture","timeout_ms":1000}`), nil)
	if err != nil || !result.IsError || called != 1 {
		t.Fatalf("called=%d result=%+v error=%v", called, result, err)
	}
	text := result.Flatten()
	if strings.Contains(text, "keep-secret") || strings.Contains(text, "private raw runner error") {
		t.Fatal("secret/error leaked")
	}
	var decoded e2runner.Result
	if json.Unmarshal([]byte(text), &decoded) != nil || decoded.Trusted.Execution.Counts.Allowed != 0 || !strings.Contains(decoded.ToolOutput, "999") {
		t.Fatal("stdout was promoted into trusted execution")
	}
	if tool.IsConcurrencySafe(nil) {
		t.Fatal("Bash advertises concurrent SDK execution")
	}
}

func TestE2HTTPUnknownAndIncompleteCallsStopFurtherRuns(t *testing.T) {
	for _, classification := range []string{"result_unknown", "incomplete"} {
		t.Run(classification, func(t *testing.T) {
			execution, _, _ := e2WorkerFixture(t)
			calls := 0
			state := &e2HTTPToolState{}
			tool := e2WorkerBashTool(t, execution, func(context.Context, string) (e2runner.Result, error) {
				calls++
				result := completedE2WorkerResult()
				if classification == "result_unknown" {
					result.Trusted.Classification = classification
				} else {
					result.Trusted.Final = false
				}
				return result, nil
			}, time.Second, state)
			var last actool.Result
			for range 2 {
				result, err := tool.Call(context.Background(), json.RawMessage(`{"command":"echo fixture"}`), nil)
				if err != nil {
					t.Fatal(err)
				}
				last = result
			}
			state.mu.Lock()
			halted, unknown, incomplete := state.halted, state.unknown, state.incomplete
			state.mu.Unlock()
			if calls != 1 || !halted || unknown != (classification == "result_unknown") || incomplete != (classification == "incomplete") {
				t.Fatalf("calls=%d halt=%v unknown=%v incomplete=%v", calls, halted, unknown, incomplete)
			}
			// 실행하지 않은 두 번째 명령은 까닭을 모델에게 알린다(12/10 NodeGoat 3차: 빈 결과를 "실행 슬롯 고갈"로 읽음).
			// 신뢰 결과 값과 분류는 그대로다.
			want := e2HTTPNotRunIncomplete
			if classification == "result_unknown" {
				want = e2HTTPNotRunUnknown
			}
			var decoded struct {
				NotRun string `json:"not_run"`
				e2runner.Result
			}
			if !last.IsError || json.Unmarshal([]byte(last.Flatten()), &decoded) != nil || decoded.NotRun != want ||
				decoded.Trusted.Classification != "policy_not_executed" || decoded.ToolOutput != "" {
				t.Fatalf("not-run result: %s", last.Flatten())
			}
			if !strings.Contains(want, "not a shortage of execution slots") || !strings.Contains(want, "end this intent") {
				t.Fatalf("not-run note: %q", want)
			}
		})
	}
}

// Plan당 상한(C26·C32): 설치 값이 기본값을 대신하고, 에이전트 설정의 더 작은 턴 수는 그대로 두며, 코드 상한 밖은 막는다.
func TestE2HTTPPlannerLimitsFromContext(t *testing.T) {
	for _, tc := range []struct {
		name          string
		limits        *E2HTTPPlannerLimits
		agentTurns    int
		agentDuration time.Duration
		wantTurns     int
		wantDuration  time.Duration
		wantErr       bool
	}{
		{name: "default", wantTurns: E2HTTPPlannerDefaultTurns, wantDuration: E2HTTPPlannerDefaultDuration},
		{name: "zero-fields-are-default", limits: &E2HTTPPlannerLimits{}, agentTurns: 500, wantTurns: E2HTTPPlannerDefaultTurns, wantDuration: E2HTTPPlannerDefaultDuration},
		{name: "installed", limits: &E2HTTPPlannerLimits{MaxTurns: 40, MaxDuration: 5 * time.Minute}, wantTurns: 40, wantDuration: 5 * time.Minute},
		{name: "installed-caps-agent-setting", limits: &E2HTTPPlannerLimits{MaxTurns: 40, MaxDuration: 5 * time.Minute}, agentTurns: 90, agentDuration: time.Hour, wantTurns: 40, wantDuration: 5 * time.Minute},
		{name: "smaller-agent-setting-kept", limits: &E2HTTPPlannerLimits{MaxTurns: 40}, agentTurns: 7, agentDuration: time.Minute, wantTurns: 7, wantDuration: time.Minute},
		{name: "code-upper-bound", limits: &E2HTTPPlannerLimits{MaxTurns: e2HTTPMaxWorkerTurns, MaxDuration: e2HTTPMaxWorkerDuration}, wantTurns: e2HTTPMaxWorkerTurns, wantDuration: e2HTTPMaxWorkerDuration},
		{name: "turns-over-bound", limits: &E2HTTPPlannerLimits{MaxTurns: e2HTTPMaxWorkerTurns + 1}, wantErr: true},
		{name: "duration-over-bound", limits: &E2HTTPPlannerLimits{MaxDuration: e2HTTPMaxWorkerDuration + time.Nanosecond}, wantErr: true},
		{name: "negative", limits: &E2HTTPPlannerLimits{MaxTurns: -1}, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			if tc.limits != nil {
				ctx = WithE2HTTPPlannerLimits(ctx, *tc.limits)
			}
			opts := agentcore.Options{Provider: &e2WorkerProvider{rawError: true}, MaxTurns: tc.agentTurns, MaxDuration: tc.agentDuration}
			err := constrainE2HTTPPlannerOptions(ctx, &opts)
			if tc.wantErr {
				if !errors.Is(err, ErrE2HTTPBinding) {
					t.Fatalf("err=%v", err)
				}
				return
			}
			if err != nil || opts.MaxTurns != tc.wantTurns || opts.MaxDuration != tc.wantDuration {
				t.Fatalf("err=%v turns=%d duration=%v", err, opts.MaxTurns, opts.MaxDuration)
			}
		})
	}
}

func TestE2HTTPPlannerAndWorkerFilterByOriginalToolAllowlist(t *testing.T) {
	execution, _, _ := e2WorkerFixture(t)
	var base []actool.CoreTool
	// 브라우저 MCP 도구(mcp__<서버>__<도구>)는 이름 끝이 허용 이름과 같아도 진단 단계에 들어가지 않는다.
	for _, name := range []string{"Bash", "WebFetch", "Skill", "ExecuteExtraTool", "record_fact", "add_intent", "list_facts", "node_detail", "report_finding", "insert_assets", "add_task_scope", "add_company_scope", "TodoWrite", "Monitor",
		"mcp__browser__browser_navigate", "mcp__browser__node_detail", "mcp__browser__list_facts"} {
		base = append(base, e2WorkerFixtureTool(name, nil))
	}
	planner, err := diagnosisPlannerProfile.selectTools(base, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range planner {
		names = append(names, tool.Name())
	}
	// 출력은 프로필 순서(PlannerTools 순서)다. add_company_scope는 DB 역할 결정(열린 항목 5) 전이라 빠진다.
	if strings.Join(names, ",") != "list_facts,node_detail,add_intent,add_task_scope" {
		t.Fatalf("planner tools=%v", names)
	}
	e2Bash := e2WorkerFixtureTool("Bash", nil)
	worker, err := diagnosisWorkerProfile.selectTools(base, map[string]actool.CoreTool{"Bash": e2Bash}, e2HTTPGraphWrap(execution, 22))
	if err != nil {
		t.Fatal(err)
	}
	names = nil
	for _, tool := range worker {
		names = append(names, tool.Name())
	}
	// list_facts는 원본 WorkerTools에 없는 Planner 도구라 Worker 프로필에 없다. Bash는 원본 목록이 아니라 E② 판이다.
	if strings.Join(names, ",") != "Bash,record_fact,node_detail" || worker[0] != e2Bash {
		t.Fatalf("worker tools=%v", names)
	}
}

func TestE2HTTPFactToolEnforcesIntentAndRedactsPayload(t *testing.T) {
	execution, _, _ := e2WorkerFixture(t)
	calls := 0
	base := e2WorkerFixtureTool("record_fact", func(_ context.Context, input json.RawMessage) (actool.Result, error) {
		calls++
		if strings.Contains(string(input), "keep-secret") {
			t.Fatal("credential entered graph writer")
		}
		out := actool.Text("recorded keep-secret")
		out.Extra = []llm.Message{{Role: llm.RoleUser, Content: []llm.ContentBlock{llm.TextBlock("keep-secret")}}}
		return out, nil
	})
	tool := e2HTTPGraphWrap(execution, 22)(base)
	for _, input := range []string{`{"intent_id":23}`, `{"intent_id":22,"facts":[{"intent_id":23}]}`} {
		result, err := tool.Call(context.Background(), json.RawMessage(input), nil)
		if err != nil || !result.IsError || calls != 0 {
			t.Fatalf("out-of-scope write: calls=%d error=%v", calls, err)
		}
	}
	result, err := tool.Call(context.Background(), json.RawMessage(`{"intent_id":22,"summary":"keep-secret"}`), nil)
	if err != nil || calls != 1 || strings.Contains(result.Flatten(), "keep-secret") || len(result.Extra) != 0 {
		t.Fatalf("redaction failed calls=%d error=%v", calls, err)
	}
}

func e2WorkerFixtureTool(name string, run func(context.Context, json.RawMessage) (actool.Result, error)) actool.CoreTool {
	return actool.Build(actool.Spec{Name: name, Description: "synthetic fixture", Schema: map[string]any{"type": "object"},
		Permissions: func(context.Context, json.RawMessage, permission.Context) permission.Decision {
			return permission.Allowed()
		},
		Run: func(ctx context.Context, input json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			if run != nil {
				return run(ctx, input)
			}
			return actool.Text("fixture"), nil
		},
	})
}

type e2WorkerProvider struct {
	calls     int
	tools     []string
	responses []string
	forever   bool
	rawError  bool
}

func (p *e2WorkerProvider) Complete(_ context.Context, request llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	p.calls++
	for _, tool := range request.Tools {
		p.tools = append(p.tools, tool.Name)
	}
	for _, message := range request.Messages {
		for _, block := range message.Content {
			if block.Type == llm.BlockToolResult {
				for _, content := range block.Content {
					if content.Type == llm.BlockText {
						p.responses = append(p.responses, content.Text)
					}
				}
			}
		}
	}
	if p.rawError {
		return llm.Message{}, "", llm.Usage{}, errors.New("unlogged-provider-credential")
	}
	if p.calls == 1 || p.forever {
		return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.BlockToolUse, ID: "bash-" + strconv.Itoa(p.calls), Name: "Bash", Input: json.RawMessage(`{"command":"echo fixture"}`)}}}, "tool_use", llm.Usage{}, nil
	}
	return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock("model says completed")}}, "end_turn", llm.Usage{}, nil
}
func (p *e2WorkerProvider) Stream(ctx context.Context, request llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		message, stop, _, err := p.Complete(ctx, request)
		if err != nil {
			yield(llm.StreamEvent{}, err)
			return
		}
		for _, block := range message.Content {
			if block.Type == llm.BlockToolUse {
				if !yield(llm.StreamEvent{Type: llm.SEToolUseStart, ToolID: block.ID, ToolName: block.Name}, nil) || !yield(llm.StreamEvent{Type: llm.SEToolInputJSON, Text: string(block.Input)}, nil) {
					return
				}
			} else if !yield(llm.StreamEvent{Type: llm.SETextDelta, Text: block.Text}, nil) {
				return
			}
		}
		yield(llm.StreamEvent{Type: llm.SEMessageDelta, StopReason: stop}, nil)
	}
}

func TestE2HTTPOriginalSDKSessionReceivesSeparateTrustedResult(t *testing.T) {
	execution, _, _ := e2WorkerFixture(t)
	provider := &e2WorkerProvider{}
	worker := NewWorker(provider, "synthetic", t.TempDir(), nil, 10000, 3)
	state := &e2HTTPToolState{}
	calls := 0
	tool := e2WorkerBashTool(t, execution, func(context.Context, string) (e2runner.Result, error) { calls++; return completedE2WorkerResult(), nil }, time.Second, state)
	opts := agentcore.Options{Provider: provider, Tools: []actool.CoreTool{tool}, DisableBackgroundTasks: true, PermissionMode: permission.ModeBypass, MaxTurns: 3, MaxDuration: time.Second, NonStreaming: true}
	reason, writes, err := worker.runE2HTTPSession(context.Background(), "worker", &db.Node{ID: 22, Kind: db.KindIntent}, nil, opts, "assigned intent", execution, state, nil)
	if err != nil || reason != harness.ReasonCompleted || writes != (WriteCounts{}) || calls != 1 || provider.calls != 2 {
		t.Fatalf("reason=%s calls=%d model=%d writes=%+v error=%v", reason, calls, provider.calls, writes, err)
	}
	if strings.Join(provider.tools, ",") != "Bash,Bash" || len(provider.responses) == 0 {
		t.Fatalf("tools=%v responses=%d", provider.tools, len(provider.responses))
	}
	var decoded e2runner.Result
	if json.Unmarshal([]byte(provider.responses[0]), &decoded) != nil || decoded.ToolOutput != "target output" || !decoded.Trusted.Final {
		t.Fatal("trusted result was not delivered separately to SDK model")
	}
}

func TestE2HTTPProgramBoundedReplanningIgnoresRepeatedModelCalls(t *testing.T) {
	execution, _, _ := e2WorkerFixture(t)
	provider := &e2WorkerProvider{forever: true}
	worker := NewWorker(provider, "synthetic", t.TempDir(), nil, 10000, 2)
	state := &e2HTTPToolState{}
	calls := 0
	tool := e2WorkerBashTool(t, execution, func(context.Context, string) (e2runner.Result, error) { calls++; return completedE2WorkerResult(), nil }, time.Second, state)
	opts := agentcore.Options{Provider: provider, Tools: []actool.CoreTool{tool}, DisableBackgroundTasks: true, PermissionMode: permission.ModeBypass, MaxTurns: 2, MaxDuration: time.Second, NonStreaming: true}
	reason, _, err := worker.runE2HTTPSession(context.Background(), "worker", &db.Node{ID: 22, Kind: db.KindIntent}, nil, opts, "assigned intent", execution, state, nil)
	if err != nil || reason != harness.ReasonMaxTurns || provider.calls > 2 || calls > 2 {
		t.Fatalf("reason=%s model=%d calls=%d error=%v", reason, provider.calls, calls, err)
	}
}

func TestE2HTTPUnknownResultOutranksModelCompletion(t *testing.T) {
	execution, _, _ := e2WorkerFixture(t)
	provider := &e2WorkerProvider{}
	worker := NewWorker(provider, "synthetic", t.TempDir(), nil, 10000, 3)
	state := &e2HTTPToolState{}
	tool := e2WorkerBashTool(t, execution, func(context.Context, string) (e2runner.Result, error) {
		result := completedE2WorkerResult()
		result.Trusted.Classification = "result_unknown"
		return result, nil
	}, time.Second, state)
	opts := agentcore.Options{Provider: provider, Tools: []actool.CoreTool{tool}, DisableBackgroundTasks: true, PermissionMode: permission.ModeBypass, MaxTurns: 3, MaxDuration: time.Second, NonStreaming: true}
	_, _, err := worker.runE2HTTPSession(context.Background(), "worker", &db.Node{ID: 22, Kind: db.KindIntent}, nil, opts, "assigned intent", execution, state, nil)
	if !errors.Is(err, ErrE2HTTPUnknown) || provider.calls != 2 {
		t.Fatalf("model=%d error=%v", provider.calls, err)
	}
}

func TestE2HTTPStopOutranksStaleRunnerAndModelCompletion(t *testing.T) {
	execution, _, _ := e2WorkerFixture(t)
	provider := &e2WorkerProvider{}
	worker := NewWorker(provider, "synthetic", t.TempDir(), nil, 10000, 3)
	state := &e2HTTPToolState{}
	tool := e2WorkerBashTool(t, execution, func(context.Context, string) (e2runner.Result, error) {
		if err := execution.Revoke(context.Background()); err != nil {
			t.Fatal(err)
		}
		return completedE2WorkerResult(), nil
	}, time.Second, state)
	opts := agentcore.Options{Provider: provider, Tools: []actool.CoreTool{tool}, DisableBackgroundTasks: true, PermissionMode: permission.ModeBypass, MaxTurns: 3, MaxDuration: time.Second, NonStreaming: true}
	var activities []db.Activity
	_, _, err := worker.runE2HTTPSession(context.Background(), "worker", &db.Node{ID: 22, Kind: db.KindIntent}, func(a db.Activity) { activities = append(activities, a) }, opts, "assigned intent", execution, state, nil)
	if !errors.Is(err, ErrE2HTTPBlocked) {
		t.Fatalf("error=%v", err)
	}
	if len(activities) == 0 || activities[len(activities)-1].Kind != "e2_execution" || !activities[len(activities)-1].IsError {
		t.Fatal("actual stopped execution was not emitted")
	}
}

func TestE2HTTPProviderFailureIsSanitizedInActivityAndReturn(t *testing.T) {
	execution, _, _ := e2WorkerFixture(t)
	provider := &e2WorkerProvider{rawError: true}
	worker := NewWorker(provider, "synthetic", t.TempDir(), nil, 10000, 1)
	opts := agentcore.Options{Provider: provider, Tools: []actool.CoreTool{}, DisableBackgroundTasks: true, PermissionMode: permission.ModeBypass, MaxTurns: 1, MaxDuration: time.Second, NonStreaming: true}
	var activities []db.Activity
	_, _, err := worker.runE2HTTPSession(context.Background(), "worker", &db.Node{ID: 22, Kind: db.KindIntent}, func(a db.Activity) { activities = append(activities, a) }, opts, "assigned intent", execution, &e2HTTPToolState{}, nil)
	if !errors.Is(err, ErrE2HTTPWorker) || strings.Contains(err.Error(), "unlogged-provider-credential") {
		t.Fatalf("error=%v", err)
	}
	for _, a := range activities {
		if strings.Contains(a.Summary+a.Detail, "unlogged-provider-credential") {
			t.Fatal("raw provider error entered activity")
		}
	}
}

func e2WorkerBashTool(t *testing.T, execution *e2proxy.Execution, run e2HTTPRunFunc, timeout time.Duration, state *e2HTTPToolState) actool.CoreTool {
	t.Helper()
	control, err := NewE2HTTPControl(execution.Snapshot().Scope.TaskRef, 10)
	if err != nil {
		t.Fatal(err)
	}
	return newE2HTTPBashTool(execution, run, timeout, state, control, json.RawMessage(`{"summary":"synthetic intent"}`), execution.Snapshot().IntentID)
}

// C19: 정책 거부는 결과가 확인된 것이라 같은 명령(정규화 동일)을 같은 intent·다른 intent에서 다시 시도할 수 있다.
// E②가 다시 거부하고 그 반복은 반복 차단 수로 잰다. 공유 호출 상한은 그대로 쓴다.
func TestE2HTTPSharedControlAllowsRetryAfterPolicyRefusal(t *testing.T) {
	execution, _, _ := e2WorkerFixture(t)
	control, err := NewE2HTTPControl("7", 3)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := execution.Snapshot()
	result := completedE2WorkerResult()
	result.Trusted.Execution = snapshot
	result.Trusted.Classification = "policy_not_executed"
	for i, payload := range []json.RawMessage{
		json.RawMessage(`{"summary":"same intent","priority":1}`),
		json.RawMessage(`{"priority":1,"summary":"same intent"}`),
		json.RawMessage(`{"summary":"different intent"}`),
	} {
		ticket, view, err := control.reserve(snapshot, payload, "  curl denied ")
		if err != nil || view.Decision != "admitted" || view.Calls != i+1 {
			t.Fatalf("refused action was not retryable: attempt=%d view=%+v error=%v", i+1, view, err)
		}
		control.finish(ticket, result, false)
	}
	if _, view, err := control.reserve(snapshot, json.RawMessage(`{"summary":"fourth"}`), "curl denied"); !errors.Is(err, ErrE2HTTPBlocked) || view.Decision != "task_call_limit" || view.Calls != 3 {
		t.Fatalf("retries renewed the shared call limit: view=%+v error=%v", view, err)
	}
}

// C19: 같은 intent에서 정책 거부가 이어져도 다른 명령 수(대안)를 묶지 않는다. 다른 intent도 막지 않는다.
func TestE2HTTPSharedControlDoesNotCapAlternativesAfterRefusals(t *testing.T) {
	execution, _, _ := e2WorkerFixture(t)
	control, err := NewE2HTTPControl("7", 5)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := execution.Snapshot()
	intent := json.RawMessage(`{"summary":"original intent"}`)
	result := completedE2WorkerResult()
	result.Trusted.Execution = snapshot
	for i, classification := range []string{"policy_not_executed", "partial_policy_denial", "unsupported", "partial_unsupported"} {
		ticket, view, err := control.reserve(snapshot, intent, "curl action-"+strconv.Itoa(i))
		if err != nil || view.Decision != "admitted" {
			t.Fatalf("alternative %d after refusals blocked: view=%+v error=%v", i, view, err)
		}
		result.Trusted.Classification = classification
		control.finish(ticket, result, false)
	}
	if _, _, err := control.reserve(snapshot, json.RawMessage(`{"summary":"another allowed intent"}`), "curl other-allowed"); err != nil {
		t.Fatalf("other intent blocked: %v", err)
	}
}
func TestE2HTTPSharedControlToolFailuresDoNotBlockRetry(t *testing.T) {
	execution, _, _ := e2WorkerFixture(t)
	control, err := NewE2HTTPControl("7", 5)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := execution.Snapshot()
	intent := json.RawMessage(`{"summary":"ordinary command failure"}`)
	result := completedE2WorkerResult()
	result.Trusted.Execution = snapshot
	for _, classification := range []string{"tool_failure", "transient_failure", "forward_not_attempted"} {
		ticket, view, err := control.reserve(snapshot, intent, "curl -f check")
		if err != nil || view.Decision != "admitted" {
			t.Fatalf("classification=%s reserve=%+v error=%v", classification, view, err)
		}
		result.Trusted.Classification = classification
		control.finish(ticket, result, false)
	}
	ticket, view, err := control.reserve(snapshot, intent, "curl -f check")
	if err != nil || view.Calls != 4 {
		t.Fatalf("ordinary tool failure blocked a retry: view=%+v error=%v", view, err)
	}
	result.Trusted.Classification = "completed"
	control.finish(ticket, result, false)
	if _, view, err := control.reserve(snapshot, intent, "curl next permitted action"); err != nil || view.Calls != 5 {
		t.Fatalf("successful work closed intent: view=%+v error=%v", view, err)
	}
}

func TestE2HTTPSharedControlRunnerErrorKeepsReplayBlocked(t *testing.T) {
	execution, _, _ := e2WorkerFixture(t)
	control, err := NewE2HTTPControl("7", 3)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := execution.Snapshot()
	intent := json.RawMessage(`{"summary":"runner error"}`)
	ticket, _, err := control.reserve(snapshot, intent, "curl uncertain")
	if err != nil {
		t.Fatal(err)
	}
	result := completedE2WorkerResult()
	result.Trusted.Execution = snapshot
	result.Trusted.Classification = "tool_failure"
	control.finish(ticket, result, true)
	otherIntent := json.RawMessage(`{"summary":"different intent"}`)
	if _, view, err := control.reserve(snapshot, otherIntent, "curl uncertain"); !errors.Is(err, ErrE2HTTPBlocked) || view.Decision != "same_action_not_retried" {
		t.Fatalf("runner error replay=%+v error=%v", view, err)
	}
}

func TestE2HTTPSharedControlTotalBudgetDoesNotRenewForNewCallsOrIntents(t *testing.T) {
	execution, _, _ := e2WorkerFixture(t)
	control, err := NewE2HTTPControl("7", 2)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := execution.Snapshot()
	result := completedE2WorkerResult()
	result.Trusted.Execution = snapshot
	for _, summary := range []string{"one", "two"} {
		intent, _ := json.Marshal(map[string]string{"summary": summary})
		ticket, _, err := control.reserve(snapshot, intent, "echo "+summary)
		if err != nil {
			t.Fatal(err)
		}
		control.finish(ticket, result, false)
	}
	snapshot.Scope.RunRef = "new-run-same-task"
	_, view, err := control.reserve(snapshot, json.RawMessage(`{"summary":"new id new intent"}`), "echo third")
	if !errors.Is(err, ErrE2HTTPBlocked) || view.Decision != "task_call_limit" || view.Calls != 2 {
		t.Fatalf("view=%+v error=%v", view, err)
	}
}
func TestE2HTTPSharedControlUnknownClosesIntentAndPreservesOtherIntents(t *testing.T) {
	execution, _, _ := e2WorkerFixture(t)
	control, err := NewE2HTTPControl("7", 3)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := execution.Snapshot()
	intent := json.RawMessage(`{"summary":"unknown effect"}`)
	ticket, _, err := control.reserve(snapshot, intent, "curl state-effect")
	if err != nil {
		t.Fatal(err)
	}
	result := completedE2WorkerResult()
	result.Trusted.Execution = snapshot
	result.Trusted.Classification = "result_unknown"
	control.finish(ticket, result, false)
	if _, view, err := control.reserve(snapshot, intent, "curl maybe-cleanup"); !errors.Is(err, ErrE2HTTPBlocked) || view.Decision != "intent_outcome_uncertain" {
		t.Fatalf("unknown alternative=%+v error=%v", view, err)
	}
	// 결과 불명 명령은 다른 intent로도 다시 보내지 않는다(결과 불명 쓰기 자동 재전송 금지).
	if _, view, err := control.reserve(snapshot, json.RawMessage(`{"summary":"another wrapper intent"}`), "curl state-effect"); !errors.Is(err, ErrE2HTTPBlocked) || view.Decision != "same_action_not_retried" {
		t.Fatalf("unknown action resent under a new intent=%+v error=%v", view, err)
	}
	if _, _, err := control.reserve(snapshot, json.RawMessage(`{"summary":"different permitted intent"}`), "curl permitted-read"); err != nil {
		t.Fatal(err)
	}
}
func TestE2HTTPSharedControlRejectsConcurrentSameIntentAndLateResult(t *testing.T) {
	execution, _, _ := e2WorkerFixture(t)
	control, err := NewE2HTTPControl("7", 3)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := execution.Snapshot()
	intent := json.RawMessage(`{"summary":"same concurrent intent"}`)
	first, _, err := control.reserve(snapshot, intent, "echo one")
	if err != nil {
		t.Fatal(err)
	}
	if _, view, err := control.reserve(snapshot, intent, "echo two"); !errors.Is(err, ErrE2HTTPBlocked) || view.Decision != "intent_call_inflight" {
		t.Fatalf("view=%+v error=%v", view, err)
	}
	result := completedE2WorkerResult()
	result.Trusted.Execution = snapshot
	control.finish(first, result, false)
	next, _, err := control.reserve(snapshot, intent, "echo one")
	if err != nil {
		t.Fatal(err)
	}
	if view := control.finish(first, result, false); view.Decision != "control_incomplete" {
		t.Fatalf("late result=%+v", view)
	}
	if _, view, err := control.reserve(snapshot, intent, "echo third"); !errors.Is(err, ErrE2HTTPBlocked) || view.Decision != "intent_call_inflight" {
		t.Fatalf("late result reopened admission=%+v error=%v", view, err)
	}
	control.finish(next, result, false)
}
func TestE2HTTPPlannerOptionsRemoveSDKBypassToolsAndBoundTaskTime(t *testing.T) {
	provider := &e2WorkerProvider{rawError: true}
	todos := actool.NewTodoStore()
	opts := agentcore.Options{
		Provider: provider, Tools: []actool.CoreTool{e2WorkerFixtureTool("node_detail", nil), e2WorkerFixtureTool("Bash", nil)},
		EnableWebFetch: true, EnableWebSearch: true, MaxTurns: 0, MaxDuration: 0,
		BashEnv: []string{"HTTP_PROXY=should-not-be-used"}, Todos: todos,
	}
	if err := constrainE2HTTPPlannerOptions(context.Background(), &opts); err != nil {
		t.Fatal(err)
	}
	// Todos(TodoWrite)와 마무리 턴은 원본처럼 남는다(C26). 둘 다 대상 송신 경로가 없다.
	if opts.EnableWebFetch || opts.EnableWebSearch || !opts.DisableBackgroundTasks || opts.Todos != todos || len(opts.BashEnv) > 0 || opts.MaxTurns != E2HTTPPlannerDefaultTurns || opts.MaxDuration != E2HTTPPlannerDefaultDuration ||
		opts.Settlement == nil || opts.Settlement.Prompt != e2HTTPPlannerRoundWrapUpPrompt || strings.Join(opts.Settlement.DisabledTools, ",") != "prove_goal" || opts.Settlement.PromptByReason != nil {
		t.Fatalf("unsafe planner options: maxTurns=%d duration=%v background=%v", opts.MaxTurns, opts.MaxDuration, opts.DisableBackgroundTasks)
	}
	session := agentcore.NewSession(opts)
	defer session.Close()
	for range session.Prompt(context.Background(), "synthetic planning") {
	}
	if strings.Join(provider.tools, ",") != "node_detail,TodoWrite" {
		t.Fatalf("planner SDK injected bypass tools: %v", provider.tools)
	}
	expired := WithTaskClock(context.Background(), TaskClock{DeadlineUnix: time.Now().Add(-time.Second).Unix()})
	if err := constrainE2HTTPPlannerOptions(expired, &opts); !errors.Is(err, ErrE2HTTPBlocked) {
		t.Fatalf("expired task: %v", err)
	}
}

// 마무리 턴의 종류(C26): task 기한이 이번 Plan을 실제로 자를 때만 시간 종료를 "작업 종료" 마무리로 보고, Plan
// 시간 상한으로 끝나면 "이번 라운드만 끝" 마무리다. 원본 Planner는 자체 시간 상한이 없어 기한만 있으면 늘 작업 종료로 본다.
// "이번 라운드만 끝" 마무리에는 prove_goal 권유가 없고(12/2 VAmPI 조기 마감), 작업 종료 마무리는 원본 그대로다.
func TestE2HTTPPlannerWrapUpFollowsBindingLimit(t *testing.T) {
	for _, tc := range []struct {
		name          string
		deadlineAfter time.Duration
		wantTaskEnd   bool
	}{
		{"no-deadline", 0, false},
		{"plan-limit-binds", time.Hour, false},
		{"deadline-binds", 30 * time.Second, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			if tc.deadlineAfter > 0 {
				ctx = WithTaskClock(ctx, TaskClock{DeadlineUnix: time.Now().Add(tc.deadlineAfter).Unix()})
			}
			opts := agentcore.Options{Provider: &e2WorkerProvider{rawError: true}}
			if err := constrainE2HTTPPlannerOptions(ctx, &opts); err != nil || opts.Settlement == nil || opts.Settlement.Prompt != e2HTTPPlannerRoundWrapUpPrompt {
				t.Fatalf("err=%v settlement=%+v", err, opts.Settlement)
			}
			if strings.Contains(opts.Settlement.Prompt, "prove_goal") || strings.Contains(opts.Settlement.PromptByReason[harness.ReasonMaxTurns], "prove_goal") {
				t.Fatal("round wrap-up still recommends prove_goal")
			}
			// 라운드만 끝나는 마무리는 도구 목록에서도 prove_goal을 숨기고, 작업 종료 마무리는 판정을 맡으므로 남긴다.
			if hidden := strings.Join(opts.Settlement.DisabledTools, ","); hidden != map[bool]string{false: "prove_goal", true: ""}[tc.wantTaskEnd] {
				t.Fatalf("wrap-up hidden tools %q", hidden)
			}
			timeoutPrompt, taskEnd := opts.Settlement.PromptByReason[harness.ReasonTimeout]
			if taskEnd != tc.wantTaskEnd || taskEnd && (timeoutPrompt != plannerTaskTimeoutDefault || !strings.Contains(timeoutPrompt, "prove_goal") || opts.Settlement.PromptByReason[harness.ReasonMaxTurns] != e2HTTPPlannerRoundWrapUpPrompt || opts.MaxDuration > tc.deadlineAfter) {
				t.Fatalf("wrap-up by reason=%v duration=%v", opts.Settlement.PromptByReason, opts.MaxDuration)
			}
		})
	}
}

func TestE2HTTPLastProgramClassificationOutranksModelDone(t *testing.T) {
	cases := map[string]error{
		"policy_not_executed":   ErrE2HTTPPolicyLimited,
		"partial_policy_denial": ErrE2HTTPPolicyLimited,
		"unsupported":           ErrE2HTTPUnsupported,
		"partial_unsupported":   ErrE2HTTPUnsupported,
		"transient_failure":     ErrE2HTTPTransient,
		"forward_not_attempted": ErrE2HTTPTransient,
		"isolation_unavailable": ErrE2HTTPUnavailable,
		"tool_failure":          nil,
		"terminated":            ErrE2HTTPBlocked,
	}
	for classification, want := range cases {
		t.Run(classification, func(t *testing.T) {
			execution, _, _ := e2WorkerFixture(t)
			provider := &e2WorkerProvider{}
			worker := NewWorker(provider, "synthetic", t.TempDir(), nil, 10000, 3)
			state := &e2HTTPToolState{}
			tool := e2WorkerBashTool(t, execution, func(context.Context, string) (e2runner.Result, error) {
				result := completedE2WorkerResult()
				result.Trusted.Classification = classification
				return result, nil
			}, time.Second, state)
			opts := agentcore.Options{Provider: provider, Tools: []actool.CoreTool{tool}, DisableBackgroundTasks: true, PermissionMode: permission.ModeBypass, MaxTurns: 3, MaxDuration: time.Second, NonStreaming: true}
			_, _, err := worker.runE2HTTPSession(context.Background(), "worker", &db.Node{ID: 22, Kind: db.KindIntent}, nil, opts, "assigned intent", execution, state, nil)
			if !errors.Is(err, want) {
				t.Fatalf("classification=%s error=%v", classification, err)
			}
		})
	}
}
func TestE2HTTPRetainsOriginalBashSafetyFloorWithoutLaunching(t *testing.T) {
	execution, _, _ := e2WorkerFixture(t)
	calls := 0
	tool := e2WorkerBashTool(t, execution, func(context.Context, string) (e2runner.Result, error) { calls++; return completedE2WorkerResult(), nil }, time.Second, &e2HTTPToolState{})
	result, err := tool.Call(context.Background(), json.RawMessage(`{"command":"rm -rf /"}`), nil)
	if err != nil || !result.IsError || calls != 0 {
		t.Fatalf("safety floor calls=%d error=%v", calls, err)
	}
}
func TestE2HTTPExpiredTaskDeadlineDoesNotReachProviderOrRunner(t *testing.T) {
	_, _, binding := e2WorkerFixture(t)
	provider := &e2WorkerProvider{}
	worker := NewWorker(provider, "synthetic", t.TempDir(), nil, 10000, 3)
	ctx := WithTaskClock(WithE2HTTPExecution(context.Background(), binding), TaskClock{DeadlineUnix: time.Now().Add(-time.Second).Unix()})
	_, _, err := worker.Execute(ctx, "worker", 7, nil, nil, &db.Node{ID: 22, Kind: db.KindIntent, Payload: json.RawMessage(`{"summary":"expired intent"}`)}, nil, nil, nil, nil)
	if !errors.Is(err, ErrE2HTTPBlocked) || provider.calls != 0 {
		t.Fatalf("model calls=%d error=%v", provider.calls, err)
	}
}

func TestE2HTTPRegisteredIntentBindingSharesRunnerAndControl(t *testing.T) {
	execution, runner, binding := e2WorkerFixture(t)
	if execution.HasIntent(23) {
		t.Fatal("unregistered intent was visible")
	}
	next := binding
	next.IntentID = 23
	node := &db.Node{ID: 23, Kind: db.KindIntent, Payload: json.RawMessage(`{"summary":"another approved intent"}`)}
	if err := validateE2HTTPExecution(context.Background(), next, 7, node); !errors.Is(err, ErrE2HTTPBinding) {
		t.Fatalf("unregistered binding=%v", err)
	}
	if err := execution.RegisterIntent(context.Background(), 23); err != nil {
		t.Fatal(err)
	}
	if !execution.HasIntent(23) {
		t.Fatal("trusted intent registration unavailable")
	}
	if err := validateE2HTTPExecution(context.Background(), next, 7, node); err != nil {
		t.Fatal(err)
	}
	if next.Runner != E2HTTPRunner(localRunnerForTest{runner}) || next.Control != binding.Control {
		t.Fatal("intent replaced task runner or limits")
	}
}

// 진단 단계 도구 목록에 MCP 도구가 섞이면 Worker·Planner를 시작하지 않는다(탐색 실행기 결정안 §2-2).
func TestE2HTTPDiagnosisRejectsMCPTools(t *testing.T) {
	plain := []actool.CoreTool{e2WorkerFixtureTool("Bash", nil), e2WorkerFixtureTool("node_detail", nil), nil}
	if e2HTTPHasMCPTool(plain) {
		t.Fatal("graph tools reported as MCP")
	}
	if !e2HTTPHasMCPTool(append(plain, e2WorkerFixtureTool("mcp__browser__browser_navigate", nil))) {
		t.Fatal("MCP tool not detected")
	}
	// 지금 구성으로는 MCP가 들어올 길이 없으므로, 검사가 실제로 시작 경로에 있는지를 소스로 묶는다.
	for file, after := range map[string]string{"e2_http.go": `withDiagnosticTools(ctx, tools, "worker")`, "planner.go": `withDiagnosticTools(ctx, selected, "planner")`} {
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		_, rest, ok := strings.Cut(string(source), after)
		check := map[string]string{"e2_http.go": "if err := diagnosisWorkerProfile.check(tools); err != nil {", "planner.go": "if err := diagnosisPlannerProfile.check(tools); err != nil {"}[file]
		if !ok || !strings.HasPrefix(strings.TrimSpace(rest), check) {
			t.Fatalf("%s: MCP check is not right after the diagnosis tool list", file)
		}
	}
}

// intent 결과는 E② 호출 전체로 정한다(P3 결정안 C09). E② 범위 제한(거부·미지원)은 뒤 완료 호출이 지우지 않고(완료
// 판정의 E② 거부 집계와 맞음), 마지막 도구 실패가 앞의 완료를 실패로 바꾸지 않는다. 일시 실패는 C08 전까지 지금처럼
// 마지막 호출일 때만 결과가 된다(중간 일시 실패를 남기면 지금 끝까지 가는 회차가 실패로 바뀜).
func TestE2HTTPIntentOutcomeAggregatesAllCalls(t *testing.T) {
	for name, tc := range map[string]struct {
		sequence []string
		want     error
	}{
		"policy-then-completed":      {[]string{"policy_not_executed", "completed", "completed"}, ErrE2HTTPPolicyLimited},
		"completed-policy-completed": {[]string{"completed", "policy_not_executed", "completed"}, ErrE2HTTPPolicyLimited},
		"transient-then-completed":   {[]string{"transient_failure", "completed", "completed"}, nil},
		"transient-policy-completed": {[]string{"transient_failure", "policy_not_executed", "completed"}, ErrE2HTTPPolicyLimited},
		"last-transient":             {[]string{"completed", "completed", "transient_failure"}, ErrE2HTTPTransient},
		"completed-then-tool-fail":   {[]string{"completed", "completed", "tool_failure"}, nil},
		"unsupported-over-policy":    {[]string{"unsupported", "policy_not_executed", "completed"}, ErrE2HTTPUnsupported},
	} {
		t.Run(name, func(t *testing.T) {
			execution, _, _ := e2WorkerFixture(t)
			provider := &e2WorkerProvider{forever: true}
			worker := NewWorker(provider, "synthetic", t.TempDir(), nil, 10000, 3)
			state := &e2HTTPToolState{}
			calls := 0
			tool := e2WorkerBashTool(t, execution, func(context.Context, string) (e2runner.Result, error) {
				result := completedE2WorkerResult()
				if calls < len(tc.sequence) {
					result.Trusted.Classification = tc.sequence[calls]
				}
				calls++
				return result, nil
			}, time.Second, state)
			opts := agentcore.Options{Provider: provider, Tools: []actool.CoreTool{tool}, DisableBackgroundTasks: true, PermissionMode: permission.ModeBypass, MaxTurns: 3, MaxDuration: 5 * time.Second, NonStreaming: true}
			_, _, err := worker.runE2HTTPSession(context.Background(), "worker", &db.Node{ID: 22, Kind: db.KindIntent}, nil, opts, "assigned intent", execution, state, nil)
			// 정책 거부 뒤 같은 명령은 다시 보내지 않으므로(C19) 호출 수는 순서에 따라 다르다. 결과만 본다.
			if calls == 0 || !errors.Is(err, tc.want) || (tc.want == nil && err != nil) {
				t.Fatalf("calls=%d error=%v want=%v", calls, err, tc.want)
			}
		})
	}
}

// Worker가 E②에 보내지 않고 만든 분류(안전 하한·예약 거부)는 실제 E② 호출 결과를 덮지 않고, E② 호출이 없을 때만
// 결과가 된다(완료 판정의 E② 거부 집계에 없는 값이라 남기면 회차가 실패한다). 모르는 E② 분류는 완료로 넘기지 않는다.
func TestE2HTTPIntentClassificationSeparatesLocalAndE2Outcomes(t *testing.T) {
	state := &e2HTTPToolState{}
	state.outcome("completed")
	state.localOutcome("policy_not_executed")
	state.localOutcome("unsupported")
	if got := state.classification(); got != "completed" {
		t.Fatalf("worker-made refusal overrode an E2 result: %q", got)
	}
	local := &e2HTTPToolState{}
	local.localOutcome("policy_not_executed")
	if got := local.classification(); got != "policy_not_executed" {
		t.Fatalf("worker-made refusal without E2 calls: %q", got)
	}
	none := &e2HTTPToolState{}
	if got := none.classification(); got != "" {
		t.Fatalf("no calls: %q", got)
	}
	sticky := &e2HTTPToolState{}
	sticky.outcome("policy_not_executed")
	sticky.outcome("transient_failure")
	if got := sticky.classification(); got != "transient_failure" {
		t.Fatalf("last transient call: %q", got)
	}
	sticky.outcome("completed")
	if got := sticky.classification(); got != "policy_not_executed" {
		t.Fatalf("E2 policy limit lost after completed call: %q", got)
	}
	// 도구 본문의 안전 하한(세션에서는 SDK 권한 검사가 먼저 막는 두 번째 층)도 Worker 쪽 분류로만 남는다.
	execution, _, _ := e2WorkerFixture(t)
	floor := &e2HTTPToolState{}
	floor.outcome("completed")
	tool := e2WorkerBashTool(t, execution, func(context.Context, string) (e2runner.Result, error) { return completedE2WorkerResult(), nil }, time.Second, floor)
	if result, err := tool.Call(context.Background(), json.RawMessage(`{"command":"rm -rf /"}`), nil); err != nil || !result.IsError {
		t.Fatal("safety floor did not refuse")
	}
	if floor.lastLocal != "unsupported" || floor.classification() != "completed" {
		t.Fatalf("safety floor recorded as an E2 outcome: local=%q class=%q", floor.lastLocal, floor.classification())
	}
	unknown := &e2HTTPToolState{}
	unknown.outcome("completed")
	unknown.outcome("synthetic-new-kind")
	if got := unknown.classification(); got != "synthetic-new-kind" {
		t.Fatalf("unknown E2 classification hidden: %q", got)
	}
}

// e2SequenceProvider는 턴마다 다른 Bash 명령을 보낸다(같은 명령 재전송 금지에 걸리지 않게).
type e2SequenceProvider struct {
	e2WorkerProvider
	commands []string
}

func (p *e2SequenceProvider) Complete(_ context.Context, request llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	p.calls++
	if p.calls <= len(p.commands) {
		input, _ := json.Marshal(map[string]any{"command": p.commands[p.calls-1]})
		return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.BlockToolUse, ID: "seq-" + strconv.Itoa(p.calls), Name: "Bash", Input: input}}}, "tool_use", llm.Usage{}, nil
	}
	return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock("done")}}, "end_turn", llm.Usage{}, nil
}

// 실제 세션: 완료 뒤 안전 하한 거부(E② 미송신)는 결과를 바꾸지 않고, E② 미지원 뒤 다른 명령의 완료는 미지원을 지우지 않는다.
func TestE2HTTPIntentOutcomeLocalRefusalAndStickyUnsupported(t *testing.T) {
	for name, tc := range map[string]struct {
		commands []string
		results  []string
		want     error
	}{
		"completed-then-safety-floor": {[]string{"echo one", "rm -rf /"}, []string{"completed"}, nil},
		"unsupported-then-completed":  {[]string{"echo one", "echo two"}, []string{"unsupported", "completed"}, ErrE2HTTPUnsupported},
	} {
		t.Run(name, func(t *testing.T) {
			execution, _, _ := e2WorkerFixture(t)
			provider := &e2SequenceProvider{commands: tc.commands}
			worker := NewWorker(provider, "synthetic", t.TempDir(), nil, 10000, 4)
			state := &e2HTTPToolState{}
			calls := 0
			tool := e2WorkerBashTool(t, execution, func(context.Context, string) (e2runner.Result, error) {
				result := completedE2WorkerResult()
				result.Trusted.Classification = tc.results[calls]
				calls++
				return result, nil
			}, time.Second, state)
			opts := agentcore.Options{Provider: provider, Tools: []actool.CoreTool{tool}, DisableBackgroundTasks: true, PermissionMode: permission.ModeBypass, MaxTurns: 4, MaxDuration: 5 * time.Second, NonStreaming: true}
			_, _, err := worker.runE2HTTPSession(context.Background(), "worker", &db.Node{ID: 22, Kind: db.KindIntent}, nil, opts, "assigned intent", execution, state, nil)
			if calls != len(tc.results) || !errors.Is(err, tc.want) || (tc.want == nil && err != nil) {
				t.Fatalf("runner calls=%d error=%v want=%v", calls, err, tc.want)
			}
		})
	}
}

// toolLoopProvider는 매 호출 같은 도구를 부르고 호출 수를 센다(마무리 요청에서도 멈추지 않는 모델).
type toolLoopProvider struct {
	tool  string
	calls int
}

func (p *toolLoopProvider) Complete(context.Context, llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	p.calls++
	return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.BlockToolUse, ID: fmt.Sprintf("loop-%d", p.calls), Name: p.tool, Input: json.RawMessage(`{}`)}}}, "tool_use", llm.Usage{}, nil
}

func (*toolLoopProvider) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		yield(llm.StreamEvent{}, errors.New("unexpected streaming"))
	}
}

// 마무리 단계(C26)는 Plan당 턴 상한 밖에서 원본처럼 마무리 턴 수(에이전트 설정, 기본 10)까지만 돈다. 모델이 마무리
// 요청에서도 도구를 계속 불러도 Plan 상한 + 마무리 턴 수에서 멈춘다.
func TestE2HTTPPlannerWrapUpStopsAtWrapUpTurns(t *testing.T) {
	provider := &toolLoopProvider{tool: "node_detail"}
	ctx := WithE2HTTPPlannerLimits(context.Background(), E2HTTPPlannerLimits{MaxTurns: 2})
	opts := agentcore.Options{Provider: provider, Tools: []actool.CoreTool{e2WorkerFixtureTool("node_detail", nil)}, PermissionMode: permission.ModeBypass, NonStreaming: true}
	if err := constrainE2HTTPPlannerOptions(ctx, &opts); err != nil || opts.Settlement == nil || opts.Settlement.MaxTurns <= 0 {
		t.Fatalf("err=%v settlement=%+v", err, opts.Settlement)
	}
	session := agentcore.NewSession(opts)
	defer session.Close()
	for range session.Prompt(context.Background(), "synthetic planning") {
	}
	if want := 2 + opts.Settlement.MaxTurns; provider.calls != want || opts.Settlement.MaxTurns != resolveWrapupTurns(ctx, "planner") {
		t.Fatalf("model calls=%d want=%d wrap-up turns=%d", provider.calls, want, opts.Settlement.MaxTurns)
	}
}

// 계획 한 번의 기본 시간은 모델 호출 하나의 공식 시간 상한(170초)과 같고, 평가 러너의 제공자 멈춤 기준(180초)보다 짧다
// (2026-11-22 사용자 결정). 계획이 호출 하나보다 먼저 끊기면 느린 시간대의 긴 응답을 받지 못한다.
func TestE2HTTPPlannerDefaultDurationMatchesModelCallTimeout(t *testing.T) {
	const modelCallTimeout, providerStall = 170 * time.Second, 180 * time.Second
	if E2HTTPPlannerDefaultDuration != modelCallTimeout || E2HTTPPlannerDefaultDuration >= providerStall {
		t.Fatalf("계획 기본 시간 %v", E2HTTPPlannerDefaultDuration)
	}
}
