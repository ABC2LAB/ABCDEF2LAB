//go:build linux

package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"net/netip"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	pgdb "github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/internal/diagnosticlog"
	"github.com/Autumn-27/artex/llmpolicy"
	"github.com/Autumn-27/artex/modelguard"
	"github.com/Autumn-27/norma/compaction"
	"github.com/Autumn-27/norma/llm"
)

type budgetConcurrentProvider struct {
	calls   atomic.Int64
	entered chan struct{}
	release <-chan struct{}
	usage   llm.Usage
	err     error
}

func (p *budgetConcurrentProvider) Complete(ctx context.Context, _ llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	p.calls.Add(1)
	if p.entered != nil {
		close(p.entered)
	}
	if p.release != nil {
		select {
		case <-p.release:
		case <-ctx.Done():
			return llm.Message{}, "", llm.Usage{}, ctx.Err()
		}
	}
	return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock("owned synthetic completion")}}, "stop", p.usage, p.err
}
func (*budgetConcurrentProvider) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		yield(llm.StreamEvent{}, errors.New("합성 nonstreaming fixture"))
	}
}

// budgetScriptedProvider는 호출마다 script의 다음 오류를 돌려주고(nil이면 성공) 받은 요청을 남긴다.
type budgetScriptedProvider struct {
	script   []error
	requests []llm.CompletionRequest
	usage    llm.Usage
}

func (p *budgetScriptedProvider) Complete(_ context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	p.requests = append(p.requests, req)
	if err := p.script[len(p.requests)-1]; err != nil {
		return llm.Message{}, "", p.usage, err
	}
	return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock("owned synthetic completion")}}, "stop", p.usage, nil
}
func (*budgetScriptedProvider) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		yield(llm.StreamEvent{}, errors.New("합성 nonstreaming fixture"))
	}
}

// budgetFlakyProvider는 처음 failures번은 실패하고 그 뒤로 성공한다.
type budgetFlakyProvider struct {
	calls    atomic.Int64
	failures int64
	// failure는 실패 때 돌려줄 오류다(비우면 합성 요청 한도).
	failure error
	usage   llm.Usage
	// onCall은 호출마다 응답 전에 부른다(시험이 호출 도중 일어나는 일을 끼운다). nil이면 없다.
	onCall func(context.Context)
}

func (p *budgetFlakyProvider) Complete(ctx context.Context, _ llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	if p.onCall != nil {
		p.onCall(ctx)
	}
	if p.calls.Add(1) <= p.failures {
		if p.failure != nil {
			return llm.Message{}, "", llm.Usage{}, p.failure
		}
		return llm.Message{}, "", llm.Usage{}, errors.New("합성 요청 한도")
	}
	return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock("owned synthetic completion")}}, "stop", p.usage, nil
}
func (*budgetFlakyProvider) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		yield(llm.StreamEvent{}, errors.New("합성 nonstreaming fixture"))
	}
}

// Done 평가를 관측하여 두 번째 goroutine이 gate의 context select에 도착했음을 확인한다.
type budgetWaitingContext struct {
	context.Context
	observed chan struct{}
	once     sync.Once
}

func (c *budgetWaitingContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.observed) })
	return c.Context.Done()
}
func budgetAwaitSignal(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(3 * time.Second):
		t.Fatal("합성 호출 단계 대기 시간 초과")
	}
}
func budgetAwaitResult(t *testing.T, result <-chan error) error {
	t.Helper()
	select {
	case err := <-result:
		return err
	case <-time.After(3 * time.Second):
		t.Fatal("합성 호출 마감 시간 초과")
		return nil
	}
}
func budgetRequireWaiting(t *testing.T, result <-chan error, provider *budgetConcurrentProvider) {
	t.Helper()
	select {
	case <-result:
		t.Fatal("선행 호출이 끝나기 전에 대기 호출이 종료됨")
	case <-time.After(25 * time.Millisecond):
	}
	if provider.calls.Load() != 0 {
		t.Fatal("대기 호출이 모델에 진입함")
	}
}

// 서로 다른 Server/provider의 실제 wrapper가 하나의 회차 예산을 공유한다.
// 실제 PG task/profile 결속은 유지하되 합성 provider 이외의 모델·대상에는 송신하지 않는다.
func TestFirstDiagnosisModelBudgetConcurrentWrappersOwnedPostgres(t *testing.T) {
	f := newControlledLocalDatabaseFixture(t)
	installer := &pgdb.DB{DB: f.Installer}
	profile, err := installer.SaveProfile(&pgdb.LLMProfile{Name: "owned-concurrent-budget", Format: "openai", Model: "owned-budget-model", BaseURL: "http://127.0.0.1:1/v1", APIKey: "synthetic-budget-key", Streaming: false, ContextWindowK: 64, MaxTokens: 128})
	if err != nil || profile <= 0 {
		t.Fatal("합성 profile 설치 실패")
	}
	for _, role := range []string{"goals", "planner", "worker"} {
		row, readErr := installer.GetAgentByKey(role)
		if readErr != nil {
			t.Fatal("합성 역할 조회 실패")
		}
		if row == nil {
			if _, err := installer.CreateAgent(role, "합성 예산 역할", "Owned synthetic budget fixture"); err != nil {
				t.Fatal("합성 역할 생성 실패")
			}
		}
		if _, err := installer.ExecContext(f.Context, "UPDATE agents SET llm_profile_id=NULL WHERE key=$1", role); err != nil {
			t.Fatal("합성 역할 초기화 실패")
		}
	}
	manager, err := NewFirstDiagnosisManager(f.Context, t.TempDir(), f.Runtime)
	if err != nil {
		t.Fatal("합성 manager 생성 실패")
	}
	t.Cleanup(func() {
		if manager.Close() != nil {
			t.Error("합성 manager 마감 실패")
		}
	})
	actual, err := PrepareFirstDiagnosisTask(f.Context, f.Runtime, "합성 동시 예산", "Verify shared model admission", profile, 60)
	if err != nil {
		t.Fatal("합성 task 준비 실패")
	}
	row, err := manager.pg.GetTask(actual.TaskID)
	if err != nil || row == nil {
		t.Fatal("합성 task 조회 실패")
	}
	task := taskFromPG(row, manager.pg.Exploration(row.ExplorationID), manager.interceptor)
	manager.mu.Lock()
	manager.tasks[task.ID] = task
	manager.mu.Unlock()
	resolver, err := llmpolicy.NewProfileResolver([]llmpolicy.ProfilePin{{Target: llmpolicy.ProfileTarget{ID: profile, Format: "openai", Model: "owned-budget-model", BaseURL: "http://127.0.0.1:1/v1"}, Addresses: []netip.Addr{netip.MustParseAddr("127.0.0.1")}}})
	if err != nil {
		t.Fatal("합성 모델 pin 생성 실패")
	}
	wrap := func(t *testing.T, b *FirstDiagnosisModelBudget, inner llm.Provider) *firstDiagnosisModelProvider {
		t.Helper()
		s := &Server{ctx: f.Context, m: manager, firstDiagnosis: true, localResolver: resolver, firstModelBudget: b, provByProfile: map[int64]*provEntry{}}
		cfg, ok := s.loadProfileConfig(profile)
		if !ok || s.bindFirstDiagnosisModel(f.Context, task) != nil {
			t.Fatal("실제 task/model 결속 실패")
		}
		s.provByProfile[profile] = &provEntry{prov: inner, cfg: cfg}
		return &firstDiagnosisModelProvider{server: s, task: task, profileID: profile, config: cfg, inner: inner}
	}
	newBudget := func(t *testing.T, calls int64, observe func(diagnosisprep.ModelUsage) error) *FirstDiagnosisModelBudget {
		t.Helper()
		b, err := NewFirstDiagnosisModelBudget(diagnosisprep.Budget{ModelRequests: calls, InputTokens: 2 * 65536, OutputTokens: 256}, 65536, 128, observe)
		if err != nil {
			t.Fatal(err)
		}
		// 아래 시험들은 실패한 호출 하나의 정산(C05)과 대기를 본다. 다시 보내기는 provider_error_retried가 본다.
		b.retryDelays = nil
		return b
	}
	syntheticRequest := llm.CompletionRequest{MaxTokens: 128, Messages: []llm.Message{llm.UserText("owned synthetic request")}}
	reserve := reservedInputFor(t, syntheticRequest)
	call := func(ctx context.Context, p *firstDiagnosisModelProvider) <-chan error {
		result := make(chan error, 1)
		go func() {
			_, _, _, err := p.Complete(ctx, syntheticRequest)
			result <- err
		}()
		return result
	}
	knownUsage := llm.Usage{InputTokens: 10, OutputTokens: 20}
	noop := func(diagnosisprep.ModelUsage) error { return nil }

	t.Run("waits_through_usage_publication", func(t *testing.T) {
		ctx, cancel := context.WithCancel(f.Context)
		defer cancel()
		providerRelease := make(chan struct{})
		publicationEntered := make(chan struct{})
		publicationRelease := make(chan struct{})
		var observedRequests atomic.Int64
		b := newBudget(t, 2, func(u diagnosisprep.ModelUsage) error {
			observedRequests.Store(u.Requests)
			if u.Requests == 1 && u.UsageKnown {
				close(publicationEntered)
				select {
				case <-publicationRelease:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			return nil
		})
		first := &budgetConcurrentProvider{entered: make(chan struct{}), release: providerRelease, usage: knownUsage}
		second := &budgetConcurrentProvider{usage: knownUsage}
		r1 := call(ctx, wrap(t, b, first))
		budgetAwaitSignal(t, first.entered)
		waiter := &budgetWaitingContext{Context: ctx, observed: make(chan struct{})}
		r2 := call(waiter, wrap(t, b, second))
		budgetAwaitSignal(t, waiter.observed)
		budgetRequireWaiting(t, r2, second)
		close(providerRelease)
		budgetAwaitSignal(t, publicationEntered)
		budgetRequireWaiting(t, r2, second)
		if observedRequests.Load() != 1 {
			t.Fatal("사용량 영속화 전 새 예약이 생김")
		}
		close(publicationRelease)
		if budgetAwaitResult(t, r1) != nil || budgetAwaitResult(t, r2) != nil {
			t.Fatal("직렬 대기한 정상 호출이 실패함")
		}
		u := b.Snapshot()
		if first.calls.Load() != 1 || second.calls.Load() != 1 || u.Requests != 2 || !u.UsageKnown || u.InputTokens != 20 || u.OutputTokens != 40 || u.ReservedInputTokens != 2*reserve || u.ReservedOutputTokens != 256 {
			t.Fatal("공유 예산 정산 불일치")
		}
	})
	t.Run("cancelled_waiter_reserves_nothing", func(t *testing.T) {
		ctx, cancel := context.WithCancel(f.Context)
		defer cancel()
		release := make(chan struct{})
		b := newBudget(t, 2, noop)
		first := &budgetConcurrentProvider{entered: make(chan struct{}), release: release, usage: knownUsage}
		second := &budgetConcurrentProvider{usage: knownUsage}
		p2 := wrap(t, b, second)
		r1 := call(ctx, wrap(t, b, first))
		budgetAwaitSignal(t, first.entered)
		waitCtx, cancelWait := context.WithCancel(ctx)
		defer cancelWait()
		waiter := &budgetWaitingContext{Context: waitCtx, observed: make(chan struct{})}
		r2 := call(waiter, p2)
		budgetAwaitSignal(t, waiter.observed)
		cancelWait()
		if !errors.Is(budgetAwaitResult(t, r2), context.Canceled) || second.calls.Load() != 0 || b.Snapshot().Requests != 1 {
			t.Fatal("취소 대기가 예약 또는 모델 호출을 소비함")
		}
		close(release)
		if budgetAwaitResult(t, r1) != nil || budgetAwaitResult(t, call(ctx, p2)) != nil {
			t.Fatal("취소 대기가 정상 후속 호출을 막음")
		}
		if b.Snapshot().Requests != 2 || second.calls.Load() != 1 {
			t.Fatal("취소 대기 예산 누수")
		}
	})
	for _, tc := range []struct {
		name             string
		usage            llm.Usage
		callErr          error
		publicationFails bool
	}{
		{name: "missing_usage"},
		{name: "provider_error", callErr: errors.New("합성 전송 실패")},
		{name: "error_with_usage", usage: knownUsage, callErr: errors.New("합성 불명 응답")},
		{name: "usage_exceeds_limit", usage: llm.Usage{InputTokens: 65537, OutputTokens: 1}},
		{name: "usage_publication_failed", usage: knownUsage, publicationFails: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(f.Context)
			defer cancel()
			release := make(chan struct{})
			b := newBudget(t, 2, func(u diagnosisprep.ModelUsage) error {
				if tc.publicationFails && u.UsageKnown {
					return errors.New("합성 영속화 실패")
				}
				return nil
			})
			first := &budgetConcurrentProvider{entered: make(chan struct{}), release: release, usage: tc.usage, err: tc.callErr}
			second := &budgetConcurrentProvider{usage: knownUsage}
			r1 := call(ctx, wrap(t, b, first))
			budgetAwaitSignal(t, first.entered)
			waiter := &budgetWaitingContext{Context: ctx, observed: make(chan struct{})}
			r2 := call(waiter, wrap(t, b, second))
			budgetAwaitSignal(t, waiter.observed)
			budgetRequireWaiting(t, r2, second)
			close(release)
			if !errors.Is(budgetAwaitResult(t, r1), ErrFirstDiagnosisModelBudget) {
				t.Fatal("실패·불명 호출이 성공으로 보고됨")
			}
			if tc.callErr != nil {
				// 실패한 호출은 예약한 양으로 정산하고 다음 호출을 막지 않는다(P3 결정안 C05).
				secondErr := budgetAwaitResult(t, r2)
				u := b.Snapshot()
				if secondErr != nil || second.calls.Load() != 1 || u.Requests != 2 || !u.UsageKnown || u.UnknownUsageCalls != 1 || u.InputTokens != reserve+int64(knownUsage.InputTokens) {
					t.Fatalf("실패한 호출 하나가 다음 호출을 막거나 상한으로 정산되지 않음: %+v", u)
				}
				return
			}
			// 성공했는데 사용량이 없거나 예약을 넘거나 영속화가 실패하면 상한을 믿을 수 없어 막는다.
			if !errors.Is(budgetAwaitResult(t, r2), ErrFirstDiagnosisModelBudget) {
				t.Fatal("불명 결과 뒤 대기가 허용됨")
			}
			if second.calls.Load() != 0 || b.Snapshot().Requests != 1 || b.Snapshot().UsageKnown {
				t.Fatal("불명 결과가 새 모델 호출로 이어짐")
			}
		})
	}
	t.Run("provider_error_retried", func(t *testing.T) {
		// 실패한 호출은 예약량으로 정산하고, 새로 예약해서 다시 보낸다(P3 결정안 C06). 다시 보낸 호출이 성공하면 그 결과를 쓴다.
		ctx, cancel := context.WithCancel(f.Context)
		defer cancel()
		b, err := NewFirstDiagnosisModelBudget(diagnosisprep.Budget{ModelRequests: 3, InputTokens: 3 * 65536, OutputTokens: 384}, 65536, 128, noop)
		if err != nil {
			t.Fatal(err)
		}
		b.retryDelays = []time.Duration{time.Millisecond, time.Millisecond}
		flaky := &budgetFlakyProvider{failures: 1, usage: knownUsage}
		if err := budgetAwaitResult(t, call(ctx, wrap(t, b, flaky))); err != nil {
			t.Fatal("다시 보낸 호출이 성공했는데 실패로 보고됨", err)
		}
		u := b.Snapshot()
		if flaky.calls.Load() != 2 || u.Requests != 2 || !u.UsageKnown || u.UnknownUsageCalls != 1 || u.InputTokens != reserve+int64(knownUsage.InputTokens) || u.ReservedInputTokens != 2*reserve {
			t.Fatalf("다시 보내기 정산 불일치: calls=%d %+v", flaky.calls.Load(), u)
		}
	})
	t.Run("rejected_response_corrected_not_repeated", func(t *testing.T) {
		// OpenRouter 층이 응답을 버리면(스키마 안 맞는 도구 호출 등) 같은 요청을 다시 보내지 않고, 원래 요청에 고칠 점 한 줄을
		// 붙여 바로(간격 없이) 다시 묻는다. 같은 안내를 또 보내야 하면 멈추고, 다시 보내기 횟수는 간격표 길이 그대로다.
		// 버린 응답은 기록에 넣지 않는다(사용자 2026-12-03, 12/3 오전 crAPI 탐색: 같은 요청 셋에 같은 1066토큰 답).
		schema := &agent.OpenRouterResponseRejected{Reason: "tool_schema_invalid", Tool: "insert_assets", Field: "assets", ArgsError: "wrong_type"}
		todo := &agent.OpenRouterResponseRejected{Reason: "tool_schema_invalid", Tool: "TodoWrite", Field: "todos", ArgsError: "missing_required"}
		transient := errors.New("synthetic transport failure")
		for _, tc := range []struct {
			name    string
			script  []error
			calls   int
			success bool
			notes   []string
			// sent는 실제로 나간 안내 요청 수, failed는 안내 실패 사건 수다(있으면 Count = sent).
			sent, failed int
			fast         bool
			// requests는 예산의 모델 요청 상한이다(0이면 4).
			requests int64
		}{
			{"corrected", []error{schema, nil}, 2, true, []string{"", schema.Correction()}, 1, 0, false, 0},
			{"same_problem_stops", []error{schema, schema, nil}, 2, false, []string{"", schema.Correction()}, 1, 1, false, 0},
			{"new_problem_until_limit", []error{schema, todo, schema, nil}, 3, false, []string{"", schema.Correction(), todo.Correction()}, 2, 1, false, 0},
			{"transient_after_correction_keeps_note", []error{schema, transient, nil}, 3, true, []string{"", schema.Correction(), schema.Correction()}, 1, 0, true, 0},
			// 안내 요청이 일시 오류로 다시 보내기 횟수를 다 쓰고 끝나도 안내 실패로 남긴다(#1114 동찬 리뷰 반례).
			{"transient_exhausts_after_correction", []error{schema, transient, transient}, 3, false, []string{"", schema.Correction(), schema.Correction()}, 1, 1, true, 0},
			// 다시 물을 예산(모델 요청 1건)이 없으면 안내는 나가지 않았고, 실패는 예산 거부라 안내 실패로 남기지 않는다.
			{"budget_denied_before_correction", []error{schema, nil}, 1, false, []string{""}, 0, 0, false, 1},
			// 안내 하나를 보낸 뒤 둘째 안내는 예산에 막혀 못 나갔다: 실패 사건의 안내 수는 실제로 나간 1이다.
			{"budget_denied_after_correction", []error{schema, todo, nil}, 2, false, []string{"", schema.Correction()}, 1, 1, false, 2},
		} {
			t.Run(tc.name, func(t *testing.T) {
				log, err := diagnosticlog.Create(t.TempDir(), "run", 42, "synthetic-run")
				if err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithCancel(diagnosticlog.WithRole(diagnosticlog.With(f.Context, log), "worker"))
				defer cancel()
				requests := tc.requests
				if requests == 0 {
					requests = 4
				}
				b, err := NewFirstDiagnosisModelBudget(diagnosisprep.Budget{ModelRequests: requests, InputTokens: requests * 65536, OutputTokens: requests * 128}, 65536, 128, noop)
				if err != nil {
					t.Fatal(err)
				}
				// 일시 오류 간격은 길게 둔다: 버린 응답 뒤에는 기다리지 않아야 시험이 3초 안에 끝난다.
				b.retryDelays = []time.Duration{time.Millisecond, time.Millisecond}
				if !tc.fast {
					b.retryDelays = []time.Duration{time.Hour, time.Hour}
				}
				scripted := &budgetScriptedProvider{script: tc.script, usage: knownUsage}
				before, _ := json.Marshal(syntheticRequest)
				err = budgetAwaitResult(t, call(ctx, wrap(t, b, scripted)))
				if (err == nil) != tc.success || len(scripted.requests) != tc.calls {
					t.Fatalf("err=%v calls=%d", err, len(scripted.requests))
				}
				if after, _ := json.Marshal(syntheticRequest); string(after) != string(before) {
					t.Fatal("caller request changed")
				}
				seen := map[string]bool{}
				for i, req := range scripted.requests {
					last := req.Messages[len(req.Messages)-1].Text()
					want := "owned synthetic request"
					if tc.notes[i] != "" {
						want += "\n\n" + tc.notes[i]
					}
					if len(req.Messages) != len(syntheticRequest.Messages) || last != want {
						t.Fatalf("request %d last message = %q", i, last)
					}
					raw, _ := json.Marshal(req)
					if seen[string(raw)] && !tc.fast {
						t.Fatalf("request %d repeats an earlier request", i)
					}
					seen[string(raw)] = true
				}
				if err := log.Close(); err != nil || log.Incomplete() {
					t.Fatal("diagnostic log", err)
				}
				raw, err := os.ReadFile(log.Path())
				if err != nil {
					t.Fatal(err)
				}
				sent, failed := 0, 0
				for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
					var e diagnosticlog.Event
					if json.Unmarshal([]byte(line), &e) != nil {
						t.Fatal("bad log line")
					}
					switch e.Event {
					case "model_response_correction_sent":
						sent++
						if e.ReasonCode != "tool_schema_invalid" || e.Count != sent || e.Role != "worker" {
							t.Fatalf("correction event %+v", e)
						}
					case "model_response_correction_failed":
						failed++
						if e.ReasonCode != "tool_schema_invalid" || e.Count != tc.sent {
							t.Fatalf("correction failure event %+v", e)
						}
					}
				}
				if sent != tc.sent || failed != tc.failed {
					t.Fatalf("correction events sent=%d failed=%d", sent, failed)
				}
			})
		}
	})
	t.Run("transport_rejected_response_corrected_not_repeated", func(t *testing.T) {
		// transport 층이 버린 응답(도구 호출 계약 위반, 호출 칸의 검사 이름·모양)도 agent 층이 버린 응답처럼 같은 요청을 다시
		// 보내지 않고 고칠 점을 붙여 바로 다시 묻는다(12/3 NodeGoat 19:14:50Z: tool_unknown 뒤 2초 쉬고 같은 요청이 그대로
		// 나감). 칸이 빈 일시 오류(429·5xx·연결 실패)는 지금처럼 같은 요청을 다시 보낸다.
		rejectedByTransport := errors.New("synthetic transport-rejected response")
		transient := errors.New("synthetic transport failure")
		unknown := agent.NewOpenRouterResponseRejected("tool_id_invalid", diagnosticlog.ResponseShape{ToolCalls: 1, Tools: []diagnosticlog.ToolCallShape{{Name: diagnosticlog.UnregisteredToolName, IDInvalid: true}}})
		for _, tc := range []struct {
			name    string
			script  []error
			notes   []string
			sent    int
			fast    bool
			success bool
		}{
			{"corrected", []error{rejectedByTransport, nil}, []string{"", unknown.Correction()}, 1, false, true},
			{"same_problem_stops", []error{rejectedByTransport, rejectedByTransport, nil}, []string{"", unknown.Correction()}, 1, false, false},
			{"transient_resends_same", []error{transient, nil}, []string{"", ""}, 0, true, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				log, err := diagnosticlog.Create(t.TempDir(), "run", 42, "synthetic-run")
				if err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithCancel(diagnosticlog.WithRole(diagnosticlog.With(f.Context, log), "worker"))
				defer cancel()
				b, err := NewFirstDiagnosisModelBudget(diagnosisprep.Budget{ModelRequests: 4, InputTokens: 4 * 65536, OutputTokens: 4 * 128}, 65536, 128, noop)
				if err != nil {
					t.Fatal(err)
				}
				// 버린 응답 뒤에는 기다리지 않아야 한다: 일시 오류 간격을 한 시간으로 두면 기다린 순간 시험이 시간 초과로 걸린다.
				b.retryDelays = []time.Duration{time.Hour, time.Hour}
				if tc.fast {
					b.retryDelays = []time.Duration{time.Millisecond, time.Millisecond}
				}
				scripted := &budgetScriptedProvider{script: tc.script, usage: knownUsage}
				b.responseRejectedCall = func(*firstDiagnosisModelCall) *agent.OpenRouterResponseRejected {
					if errors.Is(scripted.script[len(scripted.requests)-1], rejectedByTransport) {
						return unknown
					}
					return nil
				}
				err = budgetAwaitResult(t, call(ctx, wrap(t, b, scripted)))
				if (err == nil) != tc.success || len(scripted.requests) != len(tc.notes) {
					t.Fatalf("err=%v calls=%d", err, len(scripted.requests))
				}
				seen := map[string]bool{}
				for i, req := range scripted.requests {
					want := "owned synthetic request"
					if tc.notes[i] != "" {
						want += "\n\n" + tc.notes[i]
					}
					if last := req.Messages[len(req.Messages)-1].Text(); len(req.Messages) != len(syntheticRequest.Messages) || last != want {
						t.Fatalf("request %d last message = %q", i, last)
					}
					raw, _ := json.Marshal(req)
					if seen[string(raw)] && !tc.fast {
						t.Fatalf("request %d repeats an earlier request after a transport rejection", i)
					}
					seen[string(raw)] = true
				}
				if err := log.Close(); err != nil || log.Incomplete() {
					t.Fatal("diagnostic log", err)
				}
				raw, err := os.ReadFile(log.Path())
				if err != nil {
					t.Fatal(err)
				}
				sent := 0
				for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
					var e diagnosticlog.Event
					if line == "" {
						continue
					}
					if json.Unmarshal([]byte(line), &e) != nil {
						t.Fatal("bad log line")
					}
					if e.Event == "model_response_correction_sent" {
						sent++
						if e.ReasonCode != "tool_id_invalid" || e.Role != "worker" {
							t.Fatalf("correction event %+v", e)
						}
					}
				}
				if sent != tc.sent {
					t.Fatalf("correction events sent=%d", sent)
				}
			})
		}
	})
	t.Run("rate_limited_retried_longer", func(t *testing.T) {
		// 요청 한도(429)로 처리되지 않은 호출은 더 긴 간격표로 더 여러 번 다시 보낸다. 실패 셋 뒤 넷째 시도가 성공한다
		// (짧은 간격표면 둘까지만 다시 보내 실패로 끝난다).
		ctx, cancel := context.WithCancel(f.Context)
		defer cancel()
		b, err := NewFirstDiagnosisModelBudget(diagnosisprep.Budget{ModelRequests: 4, InputTokens: 4 * 65536, OutputTokens: 512}, 65536, 128, noop)
		if err != nil {
			t.Fatal(err)
		}
		b.retryDelays = []time.Duration{time.Millisecond, time.Millisecond}
		b.rateLimitDelays = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond, time.Millisecond}
		b.rateLimitedCall = func(*firstDiagnosisModelCall) bool { return true }
		flaky := &budgetFlakyProvider{failures: 3, usage: knownUsage}
		if err := budgetAwaitResult(t, call(ctx, wrap(t, b, flaky))); err != nil || flaky.calls.Load() != 4 {
			t.Fatalf("rate-limited call not retried with the longer schedule: calls=%d err=%v", flaky.calls.Load(), err)
		}
	})
	t.Run("timeout_marked_only_when_last_attempt_timed_out", func(t *testing.T) {
		// 다시 보내기를 다 쓴 호출의 마지막 시도가 시간 상한에 끊겼으면 오류에 시간 초과 표시를 붙여 끝 사유가 model_error와
		// 가를 수 있게 한다(사용자 2026-12-03). 마지막 시도가 다른 실패였거나 호출자가 문맥을 끝냈으면 붙이지 않는다.
		// drain_cut: 회차 마감(대상 송신 hard 문맥)이 호출을 끊었으면 호출자 문맥이 살아 있어도 시간 초과가 아니다.
		for _, tc := range []struct {
			name             string
			timedOutFirst    int
			cancelled, drain bool
			want             bool
		}{{"all_timed_out", 3, false, false, true}, {"last_other_failure", 2, false, false, false}, {"caller_cancelled", 3, true, false, false}, {"drain_cut", 3, false, true, false}} {
			t.Run(tc.name, func(t *testing.T) {
				ctx, cancel := context.WithCancel(f.Context)
				defer cancel()
				b, err := NewFirstDiagnosisModelBudget(diagnosisprep.Budget{ModelRequests: 3, InputTokens: 3 * 65536, OutputTokens: 384}, 65536, 128, noop)
				if err != nil {
					t.Fatal(err)
				}
				b.retryDelays = []time.Duration{time.Millisecond, time.Millisecond}
				hard, stopHard := context.WithTimeout(context.Background(), time.Minute)
				defer stopHard()
				flaky := &budgetFlakyProvider{failures: 3, usage: knownUsage}
				if tc.drain {
					// 마감이 끊은 호출은 다시 보내지 않으므로 한 번만 보낸다(그 시도가 마지막 시도다).
					b.retryDelays = nil
					if err := b.ConfigureTargetDrain(hard, time.Second, func() error { return nil }); err != nil {
						t.Fatal(err)
					}
					// 마감 문맥을 끊고, 그 끊김이 이 호출 문맥에 닿을 때까지 기다린다(실제 전송도 그때 끊긴다).
					flaky.onCall = func(call context.Context) {
						stopHard()
						<-call.Done()
					}
				}
				seen := 0
				b.timedOutCall = func(*firstDiagnosisModelCall) bool {
					seen++
					if tc.cancelled && seen == 1 {
						cancel()
					}
					return seen <= tc.timedOutFirst
				}
				err = budgetAwaitResult(t, call(ctx, wrap(t, b, flaky)))
				if err == nil || errors.Is(err, llmpolicy.ErrOpenRouterModelTimeout) != tc.want {
					t.Fatalf("calls=%d err=%v", flaky.calls.Load(), err)
				}
			})
		}
	})
	t.Run("request_rejected_not_retried", func(t *testing.T) {
		// 제공자가 요청 내용을 거부한 호출(400 등)은 같은 요청을 다시 보내도 같은 결과라 다시 보내지 않는다. 실패 호출은
		// 예약량으로 정산하고 다음 호출을 막지 않는다(P3 결정안 C06 보완).
		ctx, cancel := context.WithCancel(f.Context)
		defer cancel()
		b, err := NewFirstDiagnosisModelBudget(diagnosisprep.Budget{ModelRequests: 3, InputTokens: 3 * 65536, OutputTokens: 384}, 65536, 128, noop)
		if err != nil {
			t.Fatal(err)
		}
		b.retryDelays = []time.Duration{time.Millisecond, time.Millisecond}
		b.rejectedCall = func(*firstDiagnosisModelCall) bool { return true }
		flaky := &budgetFlakyProvider{failures: 1, usage: knownUsage}
		if err := budgetAwaitResult(t, call(ctx, wrap(t, b, flaky))); !errors.Is(err, ErrFirstDiagnosisModelBudget) || flaky.calls.Load() != 1 {
			t.Fatalf("rejected call retried: calls=%d err=%v", flaky.calls.Load(), err)
		}
		u := b.Snapshot()
		if u.Requests != 1 || !u.UsageKnown || u.UnknownUsageCalls != 1 || u.InputTokens != reserve {
			t.Fatalf("rejected call accounting %+v", u)
		}
		// 다음 호출은 막히지 않는다.
		if err := budgetAwaitResult(t, call(ctx, wrap(t, b, &budgetFlakyProvider{usage: knownUsage}))); err != nil {
			t.Fatal("call after a rejected request blocked", err)
		}
	})
	// 바이트로는 창(65536)을 넘는 요청(JSON 70000바이트 남짓). 실제 토큰 수는 제공자만 안다.
	overWindowBytes := llm.CompletionRequest{MaxTokens: 128, Messages: []llm.Message{llm.UserText(strings.Repeat("a", 70000))}}
	if reservedInputFor(t, overWindowBytes) <= 65536 {
		t.Fatal("fixture 요청이 바이트로 창을 넘지 않음")
	}
	t.Run("request_larger_than_window_in_bytes_sent", func(t *testing.T) {
		// 바이트로는 창을 넘지만 실제 토큰은 창 안인 요청은 거부하지 않고 보낸다. 예약은 창만큼이고 정산은 실제 사용량이다
		// (2026-12-01 crAPI 탐색: 입력 74,920토큰 대화의 다음 호출을 바이트 기준으로 보내기 전에 거부해 탐색이 66건에서 끝났다).
		ctx, cancel := context.WithCancel(f.Context)
		defer cancel()
		b, err := NewFirstDiagnosisModelBudget(diagnosisprep.Budget{ModelRequests: 2, InputTokens: 2 * 65536, OutputTokens: 256}, 65536, 128, noop)
		if err != nil {
			t.Fatal(err)
		}
		provider := &budgetFlakyProvider{usage: llm.Usage{InputTokens: 20000, OutputTokens: 1}}
		if _, _, _, err := wrap(t, b, provider).Complete(ctx, overWindowBytes); err != nil || provider.calls.Load() != 1 {
			t.Fatalf("바이트로 창을 넘는 요청이 거부됨: calls=%d err=%v", provider.calls.Load(), err)
		}
		if u := b.Snapshot(); u.Requests != 1 || !u.UsageKnown || u.InputTokens != 20000 || u.ReservedInputTokens != 65536 {
			t.Fatalf("창 예약·실제 정산 불일치 %+v", u)
		}
	})
	t.Run("request_over_window_rejected_for_compaction", func(t *testing.T) {
		// 진짜로 창을 넘는 요청은 제공자가 판정한다(context 초과 거부). 같은 요청은 다시 보내지 않고 예약량(창)으로 정산하며,
		// 하네스가 대화를 압축한 뒤 다시 보낼 수 있게 context 초과 오류를 함께 돌려준다(제공자 원문은 싣지 않음). 다음 호출은
		// 막히지 않는다.
		ctx, cancel := context.WithCancel(f.Context)
		defer cancel()
		b, err := NewFirstDiagnosisModelBudget(diagnosisprep.Budget{ModelRequests: 3, InputTokens: 3 * 65536, OutputTokens: 384}, 65536, 128, noop)
		if err != nil {
			t.Fatal(err)
		}
		b.retryDelays = []time.Duration{time.Millisecond, time.Millisecond}
		provider := &budgetFlakyProvider{failures: 1, usage: knownUsage, failure: errors.New(
			`400 Bad Request: {"error":{"message":"This endpoint's maximum context length is 65536 tokens. However, you requested about 90000 tokens"}}`)}
		_, _, _, err = wrap(t, b, provider).Complete(ctx, overWindowBytes)
		if !errors.Is(err, ErrFirstDiagnosisModelBudget) || !errors.Is(err, ErrFirstDiagnosisModelContextOverflow) || !compaction.IsOverflow(err) || provider.calls.Load() != 1 {
			t.Fatalf("창 초과 거부 처리: calls=%d err=%v", provider.calls.Load(), err)
		}
		if strings.Contains(err.Error(), "90000") {
			t.Fatal("제공자 원문이 오류에 실림")
		}
		if u := b.Snapshot(); u.Requests != 1 || !u.UsageKnown || u.UnknownUsageCalls != 1 || u.InputTokens != 65536 {
			t.Fatalf("창 초과 거부 정산 %+v", u)
		}
		if _, _, _, err := wrap(t, b, provider).Complete(ctx, syntheticRequest); err != nil {
			t.Fatal("창 초과 거부 뒤 다음 호출이 막힘", err)
		}
		// 다른 실패(요청 한도)는 context 초과로 보이지 않는다.
		other := &budgetFlakyProvider{failures: 3, usage: knownUsage}
		if _, _, _, err := wrap(t, b, other).Complete(ctx, syntheticRequest); err == nil || compaction.IsOverflow(err) || errors.Is(err, ErrFirstDiagnosisModelContextOverflow) {
			t.Fatal("다른 실패가 context 초과로 보임", err)
		}
	})
	t.Run("openrouter_over_window_marked_on_slot", func(t *testing.T) {
		// 제품 OpenRouter 경로: transport는 거부 본문을 버리고 정책 오류만 돌려준다. 그래서 오류 문구가 아니라 호출 칸의 context
		// 초과 표시(transport가 남김, llmpolicy TestOpenRouterContextOverflowRejectionMarksSlot)로 압축 오류를 붙인다. 다른 요청
		// 내용 거부는 붙이지 않는다. 둘 다 다시 보내지 않는다(#1048 이동찬·윤재상 P2).
		policyErr := fmt.Errorf("Post %q: %w", llmpolicy.OpenRouterBaseURL+"/chat/completions", llmpolicy.ErrOpenRouterPolicy)
		if compaction.IsOverflow(policyErr) {
			t.Fatal("fixture 정책 오류 문구가 이미 context 초과로 보임")
		}
		for _, overflow := range []bool{true, false} {
			ctx, cancel := context.WithCancel(f.Context)
			b, err := NewFirstDiagnosisModelBudget(diagnosisprep.Budget{ModelRequests: 2, InputTokens: 2 * 65536, OutputTokens: 256}, 65536, 128, noop)
			if err != nil {
				cancel()
				t.Fatal(err)
			}
			b.retryDelays = []time.Duration{time.Millisecond, time.Millisecond}
			b.rejectedCall = func(*firstDiagnosisModelCall) bool { return true }
			b.overflowCall = func(*firstDiagnosisModelCall) bool { return overflow }
			provider := &budgetFlakyProvider{failures: 1, usage: knownUsage, failure: policyErr}
			_, _, _, err = wrap(t, b, provider).Complete(ctx, overWindowBytes)
			cancel()
			if !errors.Is(err, ErrFirstDiagnosisModelBudget) || provider.calls.Load() != 1 ||
				errors.Is(err, ErrFirstDiagnosisModelContextOverflow) != overflow || compaction.IsOverflow(err) != overflow {
				t.Fatalf("OpenRouter 거부(context 초과 %v): calls=%d err=%v", overflow, provider.calls.Load(), err)
			}
		}
	})
	t.Run("request_limit_after_wait", func(t *testing.T) {
		ctx, cancel := context.WithCancel(f.Context)
		defer cancel()
		release := make(chan struct{})
		b := newBudget(t, 1, noop)
		first := &budgetConcurrentProvider{entered: make(chan struct{}), release: release, usage: knownUsage}
		second := &budgetConcurrentProvider{usage: knownUsage}
		r1 := call(ctx, wrap(t, b, first))
		budgetAwaitSignal(t, first.entered)
		waiter := &budgetWaitingContext{Context: ctx, observed: make(chan struct{})}
		r2 := call(waiter, wrap(t, b, second))
		budgetAwaitSignal(t, waiter.observed)
		budgetRequireWaiting(t, r2, second)
		close(release)
		if budgetAwaitResult(t, r1) != nil || !errors.Is(budgetAwaitResult(t, r2), ErrFirstDiagnosisModelBudget) || second.calls.Load() != 0 || b.Snapshot().Requests != 1 || !b.Snapshot().UsageKnown {
			t.Fatal("대기 후 요청 예산이 지켜지지 않음")
		}
	})
	t.Run("binding_rechecked_after_wait", func(t *testing.T) {
		ctx, cancel := context.WithCancel(f.Context)
		defer cancel()
		release := make(chan struct{})
		b := newBudget(t, 2, noop)
		first := &budgetConcurrentProvider{entered: make(chan struct{}), release: release, usage: knownUsage}
		second := &budgetConcurrentProvider{usage: knownUsage}
		r1 := call(ctx, wrap(t, b, first))
		budgetAwaitSignal(t, first.entered)
		waiter := &budgetWaitingContext{Context: ctx, observed: make(chan struct{})}
		r2 := call(waiter, wrap(t, b, second))
		budgetAwaitSignal(t, waiter.observed)
		if _, err := installer.ExecContext(ctx, "UPDATE llm_profiles SET max_tokens=129 WHERE id=$1", profile); err != nil {
			t.Fatal("합성 결속 변경 실패")
		}
		defer func() {
			if _, err := installer.ExecContext(f.Context, "UPDATE llm_profiles SET max_tokens=128 WHERE id=$1", profile); err != nil {
				t.Error("합성 결속 복원 실패")
			}
		}()
		close(release)
		if budgetAwaitResult(t, r1) != nil || !errors.Is(budgetAwaitResult(t, r2), ErrFirstDiagnosisModel) || second.calls.Load() != 0 || b.Snapshot().Requests != 1 {
			t.Fatal("대기 중 바뀐 모델 결속이 허용됨")
		}
	})
	for _, mode := range []string{"revoke", "expiry", "user_stop", "audit_after_target_stop", "grace_timeout", "provider_error"} {
		t.Run("target_stop_"+mode, func(t *testing.T) {
			hard, hardStop := context.WithTimeout(f.Context, 5*time.Second)
			defer hardStop()
			ctx, stop := context.WithCancelCause(hard)
			defer stop(context.Canceled)
			var closed atomic.Bool
			var persisted []diagnosisprep.ModelUsage
			b := newBudget(t, 2, func(u diagnosisprep.ModelUsage) error { persisted = append(persisted, u); return nil })
			grace := time.Second
			if mode == "grace_timeout" {
				grace = 80 * time.Millisecond
			}
			if b.ConfigureTargetDrain(hard, grace, func() error {
				if closed.Load() {
					return ErrFirstDiagnosisTargetEnded
				}
				return nil
			}) != nil {
				t.Fatal("target drain setup")
			}
			release := make(chan struct{})
			first := &budgetConcurrentProvider{entered: make(chan struct{}), release: release, usage: knownUsage}
			if mode == "provider_error" {
				first.err = errors.New("owned provider error")
			}
			second := &budgetConcurrentProvider{usage: knownUsage}
			r1 := call(ctx, wrap(t, b, first))
			budgetAwaitSignal(t, first.entered)
			waiter := &budgetWaitingContext{Context: ctx, observed: make(chan struct{})}
			r2 := call(waiter, wrap(t, b, second))
			budgetAwaitSignal(t, waiter.observed)
			closed.Store(true)
			if mode == "user_stop" {
				stop(context.Canceled)
			} else {
				stop(ErrFirstDiagnosisTargetEnded)
			}
			if budgetAwaitResult(t, r2) == nil || second.calls.Load() != 0 {
				t.Fatal("new call after target stop")
			}
			// 대상 철회(revoke·expiry)는 진행 중 호출을 마치게 둔다. 중지·hard 정지·제공자 오류로 끝난 호출은
			// 실패지만 예약한 양으로 정산한다(P3 결정안 C05).
			known := mode == "revoke" || mode == "expiry"
			if known || mode == "provider_error" {
				budgetRequireWaiting(t, r1, second)
				close(release)
			} else if mode == "audit_after_target_stop" {
				hardStop()
			}
			err := budgetAwaitResult(t, r1)
			if (err == nil) != known {
				t.Fatal("incorrect drain result", err)
			}
			usage := b.Snapshot()
			bounded := int64(1)
			if known {
				bounded = 0
			}
			if !usage.UsageKnown || usage.UnknownUsageCalls != bounded || usage.Requests != 1 || usage.ReservedInputTokens != reserve || usage.ReservedOutputTokens != 128 || first.calls.Load() != 1 || len(persisted) != 2 || !persisted[1].UsageKnown {
				t.Fatal("usage not drained or reservation refunded", usage)
			}
		})
	}
	t.Run("target_admission_closed_before_context_watcher", func(t *testing.T) {
		hard, cancel := context.WithTimeout(f.Context, time.Second)
		defer cancel()
		b := newBudget(t, 2, noop)
		if b.ConfigureTargetDrain(hard, time.Second, func() error { return ErrFirstDiagnosisTargetEnded }) != nil {
			t.Fatal("target drain setup")
		}
		inner := &budgetConcurrentProvider{usage: knownUsage}
		if budgetAwaitResult(t, call(hard, wrap(t, b, inner))) == nil || inner.calls.Load() != 0 || b.Snapshot().Requests != 0 || !b.Snapshot().UsageKnown {
			t.Fatal("closed admission consumed a call")
		}
	})

	// 외부 모델(OpenRouter) 회차는 모델 결속 때 프로필 API 키를 회차 보내기 전 검사 목록에 넣는다. 짧은 키는 결속(=회차 시작)을
	// 거부하고, 로컬 자리표시 값은 넣지 않는다.
	t.Run("openrouter_key_bound_into_guard", func(t *testing.T) {
		path, _ := externalManifestFixture(t)
		_, external, err := FirstDiagnosisModelOptions{Mode: "openrouter", OpenRouterManifestPath: path}.load()
		if err != nil || external == nil {
			t.Fatal("합성 외부 정책 실패", err)
		}
		setKey := func(key string) {
			t.Helper()
			if _, err := installer.ExecContext(f.Context, "UPDATE llm_profiles SET api_key=$1 WHERE id=$2", key, profile); err != nil {
				t.Fatal("합성 키 바꾸기 실패")
			}
		}
		t.Cleanup(func() { setKey("synthetic-budget-key") })
		bind := func(key string) (*FirstDiagnosisModelBudget, error) {
			setKey(key)
			b := newBudget(t, 1, noop)
			s := &Server{ctx: f.Context, m: manager, firstDiagnosis: true, openRouterPolicy: external, firstModelBudget: b, provByProfile: map[int64]*provEntry{}}
			return b, s.bindFirstDiagnosisModel(f.Context, task)
		}
		b, err := bind("sk-or-v1-synthetic-bound-key")
		if err != nil {
			t.Fatal("외부 모델 결속 실패", err)
		}
		if kind, found := b.ModelInputGuard().Find([]byte(`{"t":"sk-or-v1-synthetic-bound-key"}`)); !found || kind != modelguard.KindLLMAPIKey {
			t.Fatal("API 키가 회차 목록에 없음")
		}
		if _, err := bind("sk-0001"); !errors.Is(err, ErrProtectedValueTooShort) {
			t.Fatalf("짧은 API 키 결속 = %v", err)
		}
		b, err = bind(LocalModelAPIKeyPlaceholder)
		if err != nil {
			t.Fatal("자리표시 키 결속 실패", err)
		}
		if _, found := b.ModelInputGuard().Find([]byte(`{"t":"` + LocalModelAPIKeyPlaceholder + `"}`)); found {
			t.Fatal("자리표시 키가 목록에 들어감")
		}
	})

	// 보내기 전 검사: Worker · Planner · Main이 지나는 실제 wrapper에서 보호 값이 든 요청은 모델에 닿지 않고, 회차 멈춤 함수가
	// 한 번 불리며, 예약 · 회계는 그대로다. 같은 예산의 다른 wrapper(다른 역할)도 그 뒤 요청을 보내지 않는다.
	t.Run("protected_value_never_reaches_model", func(t *testing.T) {
		b := newBudget(t, 2, noop)
		var stops atomic.Int32
		if b.ConfigureProtectedValueStop(func() { stops.Add(1) }) != nil || b.ModelInputGuard().Add(modelguard.SourceRuleCredential, []byte("owned synthetic request")) != nil {
			t.Fatal("보내기 전 검사 설정 실패")
		}
		inner, other := &budgetConcurrentProvider{usage: knownUsage}, &budgetConcurrentProvider{usage: knownUsage}
		if err := budgetAwaitResult(t, call(f.Context, wrap(t, b, inner))); !errors.Is(err, ErrModelInputProtectedValue) {
			t.Fatalf("보호 값이 든 요청 = %v", err)
		}
		clean := wrap(t, b, other)
		if _, _, _, err := clean.Complete(f.Context, llm.CompletionRequest{MaxTokens: 128, Messages: []llm.Message{llm.UserText("clean")}}); !errors.Is(err, ErrModelInputProtectedValue) {
			t.Fatalf("멈춘 뒤 다른 역할 요청 = %v", err)
		}
		if inner.calls.Load() != 0 || other.calls.Load() != 0 || stops.Load() != 1 || b.Snapshot().Requests != 0 || !b.Snapshot().UsageKnown {
			t.Fatalf("모델 호출 %d·%d, 멈춤 %d, 회계 %+v", inner.calls.Load(), other.calls.Load(), stops.Load(), b.Snapshot())
		}
	})

}

// 실제 wrapper 테스트와 별도로 초기화되지 않은 gate도 무한 대기 없이 닫는다.
func TestFirstDiagnosisModelBudgetUninitializedGateFailsClosed(t *testing.T) {
	for _, b := range []*FirstDiagnosisModelBudget{nil, {}} {
		if release, err := b.acquireCall(context.Background()); err == nil || release != nil {
			t.Fatal("초기화되지 않은 예산 gate 허용")
		}
	}
	b, _ := modelBudgetFixture(t, func(diagnosisprep.ModelUsage) error { return nil })
	if release, err := b.acquireCall(nil); err == nil || release != nil {
		t.Fatal("nil context 허용")
	}
}
