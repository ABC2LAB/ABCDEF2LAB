package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Autumn-27/artex/llmpolicy"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/internal/diagnosticlog"
	"github.com/Autumn-27/norma/harness"
	"github.com/Autumn-27/norma/llm"
)

// reservedInputFor는 before가 예약하는 입력 토큰(요청 JSON 바이트 + framing 여유, C28 결정 1)이다.
func reservedInputFor(t *testing.T, req llm.CompletionRequest) int64 {
	t.Helper()
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	return int64(len(raw)) + firstDiagnosisFramingTokens
}

func modelBudgetFixture(t *testing.T, observe func(diagnosisprep.ModelUsage) error) (*FirstDiagnosisModelBudget, agent.Config) {
	t.Helper()
	b, err := NewFirstDiagnosisModelBudget(diagnosisprep.Budget{ModelRequests: 2, InputTokens: 2 * 65536, OutputTokens: 256}, 65536, 128, observe)
	if err != nil {
		t.Fatal(err)
	}
	return b, agent.Config{Format: llm.FormatOpenAI, ContextWindowK: 64, MaxTokens: 128}
}
func TestFirstDiagnosisModelBudgetSharesPreparationAndRun(t *testing.T) {
	var persisted []diagnosisprep.ModelUsage
	b, cfg := modelBudgetFixture(t, func(u diagnosisprep.ModelUsage) error { persisted = append(persisted, u); return nil })
	for phase := 0; phase < 2; phase++ {
		req := llm.CompletionRequest{MaxTokens: 128, Messages: []llm.Message{llm.UserText("owned synthetic input")}}
		if err := b.before(context.Background(), cfg, &req); err != nil {
			t.Fatal(err)
		}
		if persisted[len(persisted)-1].UsageKnown {
			t.Fatal("unconfirmed call reported known")
		}
		if err := b.after(llm.Usage{InputTokens: 10, OutputTokens: 20}, 128, nil); err != nil {
			t.Fatal(err)
		}
	}
	req := llm.CompletionRequest{MaxTokens: 128}
	if b.before(context.Background(), cfg, &req) == nil {
		t.Fatal("shared budget reset")
	}
	u := b.Snapshot()
	sample := llm.CompletionRequest{MaxTokens: 128, Messages: []llm.Message{llm.UserText("owned synthetic input")}}
	if u.Requests != 2 || u.ReservedInputTokens != 2*reservedInputFor(t, sample) || u.ReservedOutputTokens != 256 || u.InputTokens != 20 || u.OutputTokens != 40 || !u.UsageKnown {
		t.Fatalf("bad aggregate: %+v", u)
	}
}
func TestFirstDiagnosisModelBudgetUnknownStopsFurtherCalls(t *testing.T) {
	for _, usage := range []llm.Usage{{}, {InputTokens: 70000, OutputTokens: 1}, {InputTokens: 1, OutputTokens: 129}} {
		b, cfg := modelBudgetFixture(t, func(diagnosisprep.ModelUsage) error { return nil })
		req := llm.CompletionRequest{MaxTokens: 128}
		if b.before(context.Background(), cfg, &req) != nil {
			t.Fatal("first call denied")
		}
		if b.after(usage, 128, nil) == nil || b.Snapshot().UsageKnown {
			t.Fatal("unknown usage accepted")
		}
		if b.before(context.Background(), cfg, &req) == nil {
			t.Fatal("retry after unknown")
		}
	}
}
func TestFirstDiagnosisModelBudgetReservationMustPersist(t *testing.T) {
	b, cfg := modelBudgetFixture(t, func(diagnosisprep.ModelUsage) error { return errors.New("synthetic storage failure") })
	req := llm.CompletionRequest{MaxTokens: 128}
	if b.before(context.Background(), cfg, &req) == nil {
		t.Fatal("unpersisted reservation allowed")
	}
	if b.Snapshot().Requests != 1 || b.Snapshot().UsageKnown {
		t.Fatal("uncertain reservation lost")
	}
}
func TestFirstDiagnosisModelBudgetRejectsStreamingOrChangedContext(t *testing.T) {
	b, cfg := modelBudgetFixture(t, func(diagnosisprep.ModelUsage) error { return nil })
	for _, change := range []func(*agent.Config){func(c *agent.Config) { c.Stream = true }, func(c *agent.Config) { c.ContextWindowK = 128 }, func(c *agent.Config) { c.MaxTokens = 0 }, func(c *agent.Config) { c.Format = llm.FormatAnthropic }} {
		changed := cfg
		change(&changed)
		req := llm.CompletionRequest{MaxTokens: 128}
		if b.before(context.Background(), changed, &req) == nil {
			t.Fatal("unbounded provider accepted")
		}
	}
	if b.Snapshot().Requests != 0 {
		t.Fatal("validation consumed a model call")
	}
}

// 리다이렉트는 따라가지 않는다. 리다이렉트 금지는 연결 정책 거부라서(OpenRouter의 3xx 설정 오류와 같은 축, C06)
// 일시 실패처럼 예약량으로 정산하고 계속하지 않고 다음 호출을 막는다(C05).
func TestFirstDiagnosisModelBudgetRedirectIsNotFollowedAndBlocks(t *testing.T) {
	for _, status := range []int{307, 308} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var first, second atomic.Int64
			endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/second" {
					second.Add(1)
					w.WriteHeader(200)
					return
				}
				first.Add(1)
				w.Header().Set("Location", "/second")
				w.WriteHeader(status)
			}))
			defer endpoint.Close()
			b, cfg := modelBudgetFixture(t, func(diagnosisprep.ModelUsage) error { return nil })
			cfg.BaseURL = endpoint.URL
			cfg.Model = "owned-synthetic"
			cfg.Retry = agent.RetryConfig{ConnectAttempts: -1, EmptyAttempts: -1, StreamAttempts: -1}
			policy, err := llmpolicy.New([]llmpolicy.Endpoint{{Origin: endpoint.URL, Addresses: []netip.Addr{netip.MustParseAddr("127.0.0.1")}}})
			if err != nil {
				t.Fatal(err)
			}
			provider, err := cfg.NewLocalProvider(policy, llmpolicy.ClientOptions{DisableRedirects: true})
			if err != nil {
				t.Fatal(err)
			}
			req := llm.CompletionRequest{MaxTokens: 128, Messages: []llm.Message{llm.UserText("owned synthetic")}}
			if b.before(context.Background(), cfg, &req) != nil {
				t.Fatal("reservation")
			}
			_, _, usage, callErr := provider.Complete(context.Background(), req)
			if !errors.Is(callErr, llmpolicy.ErrRequestBlocked) || b.after(usage, 128, callErr) == nil || first.Load() != 1 || second.Load() != 0 {
				t.Fatal("redirect escaped budget or lost its policy classification")
			}
			if u := b.Snapshot(); u.UsageKnown || u.UnknownUsageCalls != 0 || u.Requests != 1 {
				t.Fatalf("policy rejection settled like a transient failure: %+v", u)
			}
			if b.before(context.Background(), cfg, &req) == nil || b.Snapshot().Requests != 1 {
				t.Fatal("call after a redirect rejection was admitted")
			}
		})
	}
}

func TestFirstDiagnosisModelBudgetHardStopInterruptsTargetGrace(t *testing.T) {
	hard, hardStop := context.WithTimeout(t.Context(), 10*time.Second)
	defer hardStop()
	target, stopTarget := context.WithCancelCause(hard)
	defer stopTarget(context.Canceled)
	b, _ := modelBudgetFixture(t, func(diagnosisprep.ModelUsage) error { return nil })
	if err := b.ConfigureTargetDrain(hard, 5*time.Second, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	call, finish := b.modelCallContext(target)
	defer finish()
	stopTarget(ErrFirstDiagnosisTargetEnded)
	select {
	case <-call.Done():
		t.Fatal("normal target stop cancelled active call before grace")
	case <-time.After(30 * time.Millisecond):
	}
	hardStop()
	select {
	case <-call.Done():
	case <-time.After(500 * time.Millisecond):
		t.Fatal("hard stop failed to interrupt target grace")
	}
}

// 실제 로컬 어댑터(Config.NewLocalProvider → SDK → budget.after) 경로에서 연결 정책 거부는 다음 예약을 막고, 정책과
// 무관한 일시 실패(서버 503)는 예약량으로 정산하고 계속한다(P3 결정안 C05). 정책 거부는 DNS 결속 위반이라 송신 0건이다.
func TestFirstDiagnosisModelBudgetLocalAdapterKeepsPolicyRejection(t *testing.T) {
	for _, tc := range []struct {
		name     string
		resolved string
		policy   bool
	}{
		{"dns-binding-violation", "127.0.0.2", true},
		{"server-503", "127.0.0.1", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var hits atomic.Int64
			endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			defer endpoint.Close()
			_, port, err := net.SplitHostPort(strings.TrimPrefix(endpoint.URL, "http://"))
			if err != nil {
				t.Fatal(err)
			}
			origin := "http://model.fixture.invalid:" + port
			b, cfg := modelBudgetFixture(t, func(diagnosisprep.ModelUsage) error { return nil })
			cfg.BaseURL = origin
			cfg.Model = "owned-synthetic"
			cfg.Retry = agent.RetryConfig{ConnectAttempts: -1, EmptyAttempts: -1, StreamAttempts: -1}
			policy, err := llmpolicy.New([]llmpolicy.Endpoint{{Origin: origin, Addresses: []netip.Addr{netip.MustParseAddr("127.0.0.1")}}})
			if err != nil {
				t.Fatal(err)
			}
			var lookups atomic.Int64
			lookup := func(context.Context, string) ([]netip.Addr, error) {
				lookups.Add(1)
				return []netip.Addr{netip.MustParseAddr(tc.resolved)}, nil
			}
			provider, err := cfg.NewLocalProvider(policy, llmpolicy.ClientOptions{DisableRedirects: true, LookupIP: lookup})
			if err != nil {
				t.Fatal(err)
			}
			req := llm.CompletionRequest{MaxTokens: 128, Messages: []llm.Message{llm.UserText("owned synthetic")}}
			if b.before(context.Background(), cfg, &req) != nil {
				t.Fatal("reservation")
			}
			_, _, usage, callErr := provider.Complete(context.Background(), req)
			if callErr == nil || errors.Is(callErr, llmpolicy.ErrRequestBlocked) != tc.policy || b.after(usage, 128, callErr) == nil || lookups.Load() == 0 {
				t.Fatalf("call error=%v policy=%v lookups=%d", callErr, errors.Is(callErr, llmpolicy.ErrRequestBlocked), lookups.Load())
			}
			u := b.Snapshot()
			next := b.before(context.Background(), cfg, &req) == nil
			if tc.policy {
				if hits.Load() != 0 || u.UsageKnown || u.UnknownUsageCalls != 0 || next {
					t.Fatalf("policy rejection: hits=%d usage=%+v next=%v", hits.Load(), u, next)
				}
				return
			}
			if hits.Load() != 1 || !u.UsageKnown || u.UnknownUsageCalls != 1 || !next {
				t.Fatalf("transient failure: hits=%d usage=%+v next=%v", hits.Load(), u, next)
			}
		})
	}
}

// 실패한 호출 하나가 실행 전체를 막지 않는다(P3 결정안 C05). 예약 상한으로 정산하고, 예산 소진·정책 차단은 계속 막는다.
func TestFirstDiagnosisModelBudgetFailedCallCountsReservation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		callErr error
		bounded bool
	}{
		{"transient", errors.New("synthetic 503"), true},
		{"cancelled", context.Canceled, true},
		{"local-policy-blocked", fmt.Errorf("post: %w", llmpolicy.ErrRequestBlocked), false},
		{"client-options", fmt.Errorf("client: %w", llmpolicy.ErrClientOptions), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var persisted []diagnosisprep.ModelUsage
			b, cfg := modelBudgetFixture(t, func(u diagnosisprep.ModelUsage) error { persisted = append(persisted, u); return nil })
			req := llm.CompletionRequest{MaxTokens: 100}
			if b.before(context.Background(), cfg, &req) != nil {
				t.Fatal("first call denied")
			}
			if b.after(llm.Usage{InputTokens: 3, OutputTokens: 4}, 100, tc.callErr) == nil {
				t.Fatal("failed call reported success")
			}
			u := b.Snapshot()
			if !tc.bounded {
				if u.UsageKnown || u.UnknownUsageCalls != 0 || b.before(context.Background(), cfg, &req) == nil {
					t.Fatalf("policy failure not blocking: %+v", u)
				}
				return
			}
			// 보고된 부분 사용량이 아니라 예약한 입력·출력으로 센다.
			if !u.UsageKnown || u.UnknownUsageCalls != 1 || u.InputTokens != reservedInputFor(t, req) || u.OutputTokens != 100 || u.Requests != 1 || persisted[len(persisted)-1] != u {
				t.Fatalf("bounded usage: %+v", u)
			}
			if b.before(context.Background(), cfg, &req) != nil {
				t.Fatal("failed call blocked the next call")
			}
			if b.after(llm.Usage{InputTokens: 10, OutputTokens: 20}, 100, nil) != nil {
				t.Fatal("next call")
			}
			u = b.Snapshot()
			if !u.UsageKnown || u.UnknownUsageCalls != 1 || u.InputTokens != reservedInputFor(t, req)+10 || u.OutputTokens != 120 {
				t.Fatalf("mixed usage: %+v", u)
			}
			// 승인 예산(호출 2회)은 넓어지지 않는다.
			if b.before(context.Background(), cfg, &req) == nil {
				t.Fatal("budget widened after a failed call")
			}
		})
	}
}

// 실패한 호출이 예약보다 큰 사용량을 보고하면 예약 상한의 근거가 깨진 것이라 예약량으로 정산하지 않고 막는다.
func TestFirstDiagnosisModelBudgetFailedCallOverReservationBlocks(t *testing.T) {
	for _, tc := range []struct {
		name  string
		usage func(reservedInput int) llm.Usage
		want  bool
	}{
		{"none-reported", func(int) llm.Usage { return llm.Usage{} }, true},
		{"at-reservation", func(in int) llm.Usage { return llm.Usage{InputTokens: in, OutputTokens: 100} }, true},
		{"input-over", func(in int) llm.Usage { return llm.Usage{InputTokens: in + 1} }, false},
		{"output-over", func(int) llm.Usage { return llm.Usage{OutputTokens: 101} }, false},
		{"negative", func(int) llm.Usage { return llm.Usage{CacheReadTokens: -1} }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, cfg := modelBudgetFixture(t, func(diagnosisprep.ModelUsage) error { return nil })
			req := llm.CompletionRequest{MaxTokens: 100}
			if b.before(context.Background(), cfg, &req) != nil {
				t.Fatal("first call denied")
			}
			reserved := reservedInputFor(t, req)
			if b.after(tc.usage(int(reserved)), 100, errors.New("synthetic 503")) == nil {
				t.Fatal("failed call reported success")
			}
			u := b.Snapshot()
			bounded := u.UsageKnown && u.UnknownUsageCalls == 1 && u.InputTokens == reserved && u.OutputTokens == 100
			next := b.before(context.Background(), cfg, &req) == nil
			if bounded != tc.want || next != tc.want {
				t.Fatalf("bounded=%v next=%v want=%v usage=%+v", bounded, next, tc.want, u)
			}
		})
	}
}

func TestFirstDiagnosisFailedCallBoundedClassification(t *testing.T) {
	for _, tc := range []struct {
		name     string
		err      error
		external bool
		want     bool
	}{
		{"succeeded", nil, false, false},
		{"transient", errors.New("synthetic 503"), false, true},
		{"cancelled", context.Canceled, false, true},
		{"external-policy-blocked", errors.New("synthetic 503"), true, false},
		{"local-policy-blocked", fmt.Errorf("post: %w", llmpolicy.ErrRequestBlocked), false, false},
		{"client-options", fmt.Errorf("client: %w", llmpolicy.ErrClientOptions), false, false},
	} {
		if got := failedCallBounded(tc.err, tc.external); got != tc.want {
			t.Fatalf("%s: bounded=%v", tc.name, got)
		}
	}
}

// 입력 예약은 컨텍스트 창 전체가 아니라 요청 크기의 상한이다(P3 결정안 C28 결정 1). 같은 승인 예산으로 작은 요청을
// 더 보낼 수 있고, 창보다 큰 요청과 예약을 넘는 보고 사용량은 지금처럼 막는다.
func TestFirstDiagnosisModelBudgetReservesRequestSize(t *testing.T) {
	cfg := agent.Config{Format: llm.FormatOpenAI, ContextWindowK: 8, MaxTokens: 128}
	req := llm.CompletionRequest{MaxTokens: 128, Messages: []llm.Message{llm.UserText("owned synthetic input")}}
	want := reservedInputFor(t, req)
	// 입력 예산을 작은 요청 3개 분량으로 딱 맞춘다(승인은 창 하나 이상이어야 한다). 창 전체(8192)로 예약하면
	// 두 번째 호출부터 거부된다.
	b, err := NewFirstDiagnosisModelBudget(diagnosisprep.Budget{ModelRequests: 4, InputTokens: 3 * want, OutputTokens: 4 * 128}, 8192, 128, func(diagnosisprep.ModelUsage) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	for call := int64(1); call <= 3; call++ {
		if err := b.before(context.Background(), cfg, &req); err != nil {
			t.Fatalf("small call %d denied: %v", call, err)
		}
		if u := b.Snapshot(); u.ReservedInputTokens != call*want || want >= 8192 {
			t.Fatalf("call %d reserved %d, want %d", call, u.ReservedInputTokens, call*want)
		}
		if err := b.after(llm.Usage{InputTokens: 10, OutputTokens: 20}, 128, nil); err != nil {
			t.Fatal(err)
		}
	}
	// 예산 검사는 정산한 사용량 + 진행 중 예약이다(C28 결정 2). 정산한 세 호출은 10토큰씩만 썼으므로 남은 예약을
	// 다시 써서 네 번째 호출을 받는다.
	if err := b.before(context.Background(), cfg, &req); err != nil || b.Snapshot().Requests != 4 {
		t.Fatal("settled reservations were not released for the next call", err)
	}
	if err := b.after(llm.Usage{InputTokens: 10, OutputTokens: 20}, 128, nil); err != nil {
		t.Fatal(err)
	}
	// 정산 사용량과 진행 중 예약이 상한을 채우면 거부한다: 입력 예산 2·want에서 첫 호출이 want를 다 쓰고(정산),
	// 두 번째는 남은 want로 받고, 그 예약이 진행 중인 동안 세 번째는 거부한다.
	b, err = NewFirstDiagnosisModelBudget(diagnosisprep.Budget{ModelRequests: 4, InputTokens: 2 * want, OutputTokens: 4 * 128}, 8192, 128, func(diagnosisprep.ModelUsage) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if err := b.ConfigureConcurrency(1); err != nil {
		t.Fatal(err)
	}
	first, err := b.reserve(context.Background(), cfg, &req)
	if err != nil || b.settle(first, llm.Usage{InputTokens: int(want), OutputTokens: 1}, nil) != nil {
		t.Fatal("first call", err)
	}
	second, err := b.reserve(context.Background(), cfg, &req)
	if err != nil {
		t.Fatal("remaining input budget not usable", err)
	}
	if _, err := b.reserve(context.Background(), cfg, &req); err == nil || !b.limitReached || b.Snapshot().Requests != 2 {
		t.Fatal("settled usage plus in-flight reservation exceeded the input budget")
	}
	if b.settle(second, llm.Usage{InputTokens: 1, OutputTokens: 1}, nil) != nil {
		t.Fatal("second call")
	}
	if _, err := b.reserve(context.Background(), cfg, &req); err == nil {
		t.Fatal("call accepted although settled usage leaves less than one reservation")
	}
	// 바이트에 framing 여유를 더하면 창(65536)을 넘어도 보내고, 창만큼 예약한다. 실제 토큰은 바이트보다 훨씬 적다
	// (2026-12-01 crAPI 탐색: 입력 74,920토큰인 대화의 다음 호출을 바이트 기준으로 보내기 전에 거부했다).
	b, cfg = modelBudgetFixture(t, func(diagnosisprep.ModelUsage) error { return nil })
	want = reservedInputFor(t, req)
	big := llm.CompletionRequest{MaxTokens: 128, Messages: []llm.Message{llm.UserText(strings.Repeat("a", 65536-firstDiagnosisFramingTokens))}}
	if reservedInputFor(t, big) <= 65536 {
		t.Fatal("fixture request does not exceed the window in bytes")
	}
	if b.before(context.Background(), cfg, &big) != nil || b.Snapshot().Requests != 1 || b.Snapshot().ReservedInputTokens != 65536 {
		t.Fatalf("request larger than the window in bytes not reserved at the window: %+v", b.Snapshot())
	}
	// 실제 입력(바이트의 1/4)은 예약 안이라 사용량을 안다.
	if b.after(llm.Usage{InputTokens: 16384, OutputTokens: 1}, 128, nil) != nil || !b.Snapshot().UsageKnown || b.Snapshot().InputTokens != 16384 {
		t.Fatalf("usage within the window reservation not settled: %+v", b.Snapshot())
	}
	b, cfg = modelBudgetFixture(t, func(diagnosisprep.ModelUsage) error { return nil })
	// 보고된 입력이 예약(요청 바이트 + 여유)을 넘으면 상한 가정이 깨진 것이라 막는다.
	if b.before(context.Background(), cfg, &req) != nil {
		t.Fatal("reservation")
	}
	if b.after(llm.Usage{InputTokens: int(want) + 1, OutputTokens: 1}, 128, nil) == nil || b.Snapshot().UsageKnown || b.before(context.Background(), cfg, &req) == nil {
		t.Fatal("usage above the reservation trusted")
	}
}

// 승인 예산이 다음 호출을 받을 만큼 남지 않으면 LimitReached다(budget_limited). 막힘(불명·정책)은 아니다.
func TestFirstDiagnosisModelBudgetLimitReachedOnlyForBudget(t *testing.T) {
	b, cfg := modelBudgetFixture(t, func(diagnosisprep.ModelUsage) error { return nil })
	req := llm.CompletionRequest{MaxTokens: 128}
	for i := 0; i < 2; i++ {
		if b.before(context.Background(), cfg, &req) != nil || b.after(llm.Usage{InputTokens: 1, OutputTokens: 1}, 128, nil) != nil {
			t.Fatal("call within budget")
		}
	}
	if b.LimitReached() {
		t.Fatal("limit reached before a refused reservation")
	}
	if b.before(context.Background(), cfg, &req) == nil || !b.LimitReached() {
		t.Fatal("refused reservation over the request budget not recorded as a limit")
	}
	// 사용량 불명으로 막힌 예산은 마감 사유가 아니다.
	blocked, cfg := modelBudgetFixture(t, func(diagnosisprep.ModelUsage) error { return nil })
	if blocked.before(context.Background(), cfg, &req) != nil {
		t.Fatal("first call")
	}
	if blocked.after(llm.Usage{}, 128, nil) == nil {
		t.Fatal("missing usage accepted")
	}
	if blocked.before(context.Background(), cfg, &req) == nil || blocked.LimitReached() {
		t.Fatal("blocked budget reported as a budget limit")
	}
	var none *FirstDiagnosisModelBudget
	if none.LimitReached() {
		t.Fatal("nil budget limit")
	}
	// 감독자의 실행 상한 판정은 E② 런타임 표시와 모델 예산 상한 둘 다 본다.
	task := &Task{}
	if firstDiagnosisBudgetLimited(task, blocked) || firstDiagnosisBudgetLimited(nil, nil) || !firstDiagnosisBudgetLimited(task, b) {
		t.Fatal("model budget limit not part of the run budget limit")
	}
	task.firstDiagnosisBudgetLimited.Store(true)
	if !firstDiagnosisBudgetLimited(task, nil) {
		t.Fatal("runtime budget limit ignored")
	}
}

// 승인 비용 거절을 받은 Worker는 같은 intent를 재실행하거나 다음 intent를 배정받지 않는다.
func TestFirstDiagnosisModelBudgetCostLimitStopsWorker(t *testing.T) {
	budget, _, cfg := urlExternalBudget(t, func(diagnosisprep.ModelUsage) error { return nil })
	req := llm.CompletionRequest{MaxTokens: 100}
	budget.limits.CostUSDMicros = urlExternalRequestQuote(t, budget, req) - 1
	engine := &Engine{firstModelBudget: budget}
	if !engine.retryableWorkerModelError(harness.ReasonModelError, ErrFirstDiagnosisModelBudget) {
		t.Fatal("a generic budget error before the approved limit should keep the existing retry policy")
	}
	if _, err := budget.reserve(t.Context(), cfg, &req); !errors.Is(err, ErrFirstDiagnosisModelBudget) || !budget.LimitReached() {
		t.Fatalf("approved cost limit not reached: %v", err)
	}
	if engine.retryableWorkerModelError(harness.ReasonModelError, ErrFirstDiagnosisModelBudget) {
		t.Fatal("worker would retry the intent after the approved cost limit")
	}
	// 저장소 없는 task로 호출한다. 배정이나 수동 재시작을 시도하면 시험이 실패한다.
	task := &Task{ID: "1"}
	if engine.runWorkerStep(t.Context(), task, "worker", nil, nil) {
		t.Fatal("worker claimed a new intent after the approved cost limit")
	}
	if err := engine.runDetachedIntent(t.Context(), task, 1, "request", "continue", "continue"); !errors.Is(err, ErrFirstDiagnosisModelBudget) {
		t.Fatalf("paused intent restart after the approved cost limit: %v", err)
	}
}

// 호출별 예약·정산(P3 결정안 C28 결정 2). 진행 중 호출이 있어도 예산 안이면 새 예약을 받고, 각 호출은 자기 예약만
// 닫는다. 역순으로 끝나도 각자 정산하고, 한 호출이 실패해도 다른 호출의 정산은 그대로다. 예산은 예약 합계로 본다.
func TestFirstDiagnosisModelBudgetPerCallReservations(t *testing.T) {
	type outcome struct {
		usage llm.Usage
		err   error
	}
	for _, tc := range []struct {
		name          string
		first, second outcome
		bounded       int64
	}{
		{"reverse-success", outcome{usage: llm.Usage{InputTokens: 10, OutputTokens: 20}}, outcome{usage: llm.Usage{InputTokens: 30, OutputTokens: 40}}, 0},
		{"first-fails", outcome{err: errors.New("synthetic 503")}, outcome{usage: llm.Usage{InputTokens: 30, OutputTokens: 40}}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var persisted []diagnosisprep.ModelUsage
			b, cfg := modelBudgetFixture(t, func(u diagnosisprep.ModelUsage) error { persisted = append(persisted, u); return nil })
			req := llm.CompletionRequest{MaxTokens: 128, Messages: []llm.Message{llm.UserText("owned synthetic")}}
			first, err := b.reserve(context.Background(), cfg, &req)
			if err != nil {
				t.Fatal(err)
			}
			second, err := b.reserve(context.Background(), cfg, &req)
			if err != nil {
				t.Fatal("in-flight call blocked a reservation within budget")
			}
			if u := persisted[len(persisted)-1]; u.UsageKnown || u.Requests != 2 || u.ReservedInputTokens != 2*first.input {
				t.Fatalf("in-flight reservations not persisted: %+v", u)
			}
			// 승인 예산(호출 2회)은 예약 수로 센다.
			if _, err := b.reserve(context.Background(), cfg, &req); err == nil {
				t.Fatal("third reservation exceeded the budget")
			}
			// 뒤에 시작한 호출이 먼저 끝난다.
			if b.settle(second, tc.second.usage, tc.second.err) != nil {
				t.Fatal("second settlement")
			}
			if u := b.Snapshot(); u.UsageKnown || u.InputTokens != 30 || u.OutputTokens != 40 {
				t.Fatalf("settled with a call still in flight: %+v", u)
			}
			if (b.settle(first, tc.first.usage, tc.first.err) == nil) != (tc.first.err == nil) {
				t.Fatal("first settlement result")
			}
			wantInput, wantOutput := int64(40), int64(60)
			if tc.first.err != nil {
				wantInput, wantOutput = first.input+30, first.output+40
			}
			if u := b.Snapshot(); !u.UsageKnown || u.InputTokens != wantInput || u.OutputTokens != wantOutput || u.UnknownUsageCalls != tc.bounded || u.Requests != 2 {
				t.Fatalf("per-call settlement: %+v", u)
			}
			// 같은 예약을 두 번 닫으면 회계를 믿을 수 없어 막는다.
			if b.settle(first, llm.Usage{InputTokens: 1}, nil) == nil || b.Snapshot().UsageKnown {
				t.Fatal("double settlement accepted")
			}
		})
	}
}

// 정책 차단은 진행 중인 다른 호출의 정산을 지우지 않는다. 막힌 뒤의 새 예약만 거부한다.
func TestFirstDiagnosisModelBudgetBlockedCallKeepsOtherSettlement(t *testing.T) {
	b, cfg := modelBudgetFixture(t, func(diagnosisprep.ModelUsage) error { return nil })
	req := llm.CompletionRequest{MaxTokens: 128}
	first, err := b.reserve(context.Background(), cfg, &req)
	if err != nil {
		t.Fatal(err)
	}
	second, err := b.reserve(context.Background(), cfg, &req)
	if err != nil {
		t.Fatal(err)
	}
	if b.settle(first, llm.Usage{}, fmt.Errorf("post: %w", llmpolicy.ErrRequestBlocked)) == nil {
		t.Fatal("policy rejection settled")
	}
	if b.settle(second, llm.Usage{InputTokens: 10, OutputTokens: 20}, nil) != nil {
		t.Fatal("in-flight call lost its own settlement")
	}
	if u := b.Snapshot(); u.UsageKnown || u.InputTokens != 10 || u.OutputTokens != 20 || u.UnknownUsageCalls != 0 {
		t.Fatalf("blocked budget usage: %+v", u)
	}
}

// 외부 제공자 경로도 진행 중 호출이 있다는 이유만으로 새 예약을 거부하지 않는다. 호출마다 칸을 받아 자기 칸의
// transport 결과로 정산하므로, 겹친 호출이 역순으로 끝나도 각자 정산되고 세 번째는 예산 부족으로만 거부된다
// (P3 결정안 C28 결정 2 완료 기준).
func TestFirstDiagnosisOpenRouterBudgetSettlesOverlappingCallsBySlot(t *testing.T) {
	b, _, cfg := urlExternalBudget(t, func(diagnosisprep.ModelUsage) error { return nil })
	req := llm.CompletionRequest{MaxTokens: 100}
	first, err := b.reserve(context.Background(), cfg, &req)
	if err != nil {
		t.Fatal(err)
	}
	second, err := b.reserve(context.Background(), cfg, &req)
	if err != nil || first.slot == nil || second.slot == nil || first.slot == second.slot {
		t.Fatal("overlapping external reservation rejected or slots shared", err)
	}
	if _, err := b.reserve(context.Background(), cfg, &req); err == nil || !b.LimitReached() {
		t.Fatal("third reservation accepted beyond the approved requests")
	}
	a := llmpolicy.OpenRouterCallResult{Reserved: true, Succeeded: true, ReservedInputTokens: 5000, ReservedOutputTokens: 100, ReservedCostMicros: 5100, InputTokens: 10, OutputTokens: 5, CostMicros: 30}
	c := llmpolicy.OpenRouterCallResult{Reserved: true, Succeeded: true, ReservedInputTokens: 6000, ReservedOutputTokens: 100, ReservedCostMicros: 6100, InputTokens: 20, OutputTokens: 6, CostMicros: 40}
	first.result = func() llmpolicy.OpenRouterCallResult { return a }
	second.result = func() llmpolicy.OpenRouterCallResult { return c }
	b.externalUsage = func() llmpolicy.OpenRouterUsage {
		u := b.externalBase
		u.Requests += 2
		u.ReservedInputTokens += a.ReservedInputTokens + c.ReservedInputTokens
		u.ReservedOutputTokens += a.ReservedOutputTokens + c.ReservedOutputTokens
		u.ReservedCostMicros += a.ReservedCostMicros + c.ReservedCostMicros
		u.InputTokens += a.InputTokens + c.InputTokens
		u.OutputTokens += a.OutputTokens + c.OutputTokens
		u.CostMicros += a.CostMicros + c.CostMicros
		return u
	}
	// 뒤에 시작한 호출이 먼저 끝난다.
	if err := b.settle(second, llm.Usage{InputTokens: 20, OutputTokens: 6}, nil); err != nil || b.Snapshot().UsageKnown {
		t.Fatal("second call settlement", err)
	}
	if err := b.settle(first, llm.Usage{InputTokens: 10, OutputTokens: 5}, nil); err != nil {
		t.Fatal("first call settlement", err)
	}
	u := b.Snapshot()
	if !u.UsageKnown || b.blocked || u.InputTokens != 30 || u.OutputTokens != 11 || u.CostUSDMicros != 70 || u.UnknownUsageCalls != 0 {
		t.Fatalf("per-call settlement: %+v blocked=%v", u, b.blocked)
	}
}

// 겹친 호출 하나가 실패해도 그 호출만 예약량으로 닫고(C05) 다른 호출은 자기 칸으로 정산한다. 칸의 값과 SDK가
// 보고한 사용량이 다르면 그 호출을 믿을 수 없어 막는다.
func TestFirstDiagnosisOpenRouterBudgetFailedSlotDoesNotTouchOther(t *testing.T) {
	b, _, cfg := urlExternalBudget(t, func(diagnosisprep.ModelUsage) error { return nil })
	req := llm.CompletionRequest{MaxTokens: 100}
	first, _ := b.reserve(context.Background(), cfg, &req)
	second, err := b.reserve(context.Background(), cfg, &req)
	if err != nil {
		t.Fatal(err)
	}
	failed := llmpolicy.OpenRouterCallResult{Reserved: true, ReservedInputTokens: 5000, ReservedOutputTokens: 100, ReservedCostMicros: 5100}
	ok := llmpolicy.OpenRouterCallResult{Reserved: true, Succeeded: true, ReservedInputTokens: 6000, ReservedOutputTokens: 100, ReservedCostMicros: 6100, InputTokens: 20, OutputTokens: 6, CostMicros: 40}
	first.result = func() llmpolicy.OpenRouterCallResult { return failed }
	second.result = func() llmpolicy.OpenRouterCallResult { return ok }
	b.externalUsage = func() llmpolicy.OpenRouterUsage {
		u := b.externalBase
		u.Requests += 2
		u.ReservedInputTokens += 11000
		u.ReservedOutputTokens += 200
		u.ReservedCostMicros += 11200
		u.InputTokens, u.OutputTokens, u.CostMicros = u.InputTokens+20, u.OutputTokens+6, u.CostMicros+40
		return u
	}
	if err := b.settle(first, llm.Usage{}, errors.New("synthetic transient transport failure")); err == nil {
		t.Fatal("failed call reported success")
	}
	if err := b.settle(second, llm.Usage{InputTokens: 20, OutputTokens: 6}, nil); err != nil {
		t.Fatal("other call disturbed by the failure", err)
	}
	u := b.Snapshot()
	if !u.UsageKnown || b.blocked || u.UnknownUsageCalls != 1 || u.InputTokens != first.input+20 || u.CostUSDMicros != first.cost+40 {
		t.Fatalf("failed slot settlement: %+v blocked=%v", u, b.blocked)
	}

	b2, _, cfg2 := urlExternalBudget(t, func(diagnosisprep.ModelUsage) error { return nil })
	call, _ := b2.reserve(context.Background(), cfg2, &req)
	call.result = func() llmpolicy.OpenRouterCallResult {
		return llmpolicy.OpenRouterCallResult{Reserved: true, Succeeded: true, InputTokens: 10, OutputTokens: 5, CostMicros: 30}
	}
	if err := b2.settle(call, llm.Usage{InputTokens: 11, OutputTokens: 5}, nil); err == nil || !b2.blocked {
		t.Fatal("SDK usage different from the transport slot accepted")
	}
}

// 진행 중 호출이 없을 때 transport 누적 값이 호출 칸으로 정산한 합계와 다르면(칸 없이 나간 요청 등) 그 승인으로 새
// 호출을 막는다.
func TestFirstDiagnosisOpenRouterBudgetReconcilesTransportTotals(t *testing.T) {
	b, _, cfg := urlExternalBudget(t, func(diagnosisprep.ModelUsage) error { return nil })
	req := llm.CompletionRequest{MaxTokens: 100}
	call, err := b.reserve(context.Background(), cfg, &req)
	if err != nil {
		t.Fatal(err)
	}
	r := llmpolicy.OpenRouterCallResult{Reserved: true, Succeeded: true, ReservedInputTokens: 5000, ReservedOutputTokens: 100, ReservedCostMicros: 5100, InputTokens: 10, OutputTokens: 5, CostMicros: 30}
	call.result = func() llmpolicy.OpenRouterCallResult { return r }
	b.externalUsage = func() llmpolicy.OpenRouterUsage {
		u := b.externalBase
		u.Requests += 2 // 칸 없이 나간 요청 하나가 더 있다.
		u.ReservedInputTokens += r.ReservedInputTokens
		u.ReservedOutputTokens += r.ReservedOutputTokens
		u.ReservedCostMicros += r.ReservedCostMicros
		u.InputTokens, u.OutputTokens, u.CostMicros = u.InputTokens+10, u.OutputTokens+5, u.CostMicros+30
		return u
	}
	if err := b.settle(call, llm.Usage{InputTokens: 10, OutputTokens: 5}, nil); err != nil {
		t.Fatal(err)
	}
	if !b.blocked || b.Snapshot().UsageKnown {
		t.Fatal("transport total mismatch not blocked")
	}
	if _, err := b.reserve(context.Background(), cfg, &req); err == nil {
		t.Fatal("new call accepted after a reconciliation mismatch")
	}
}

// 진행 중 예약은 출력·비용 검사에도 들어간다(C28 결정 2). 첫 예약이 진행 중이면 두 번째 예약은 남은 출력·비용이
// 예약 하나보다 작아 거부되고, 첫 호출을 정산하면 실제 사용분만 빼고 다시 받는다.
func TestFirstDiagnosisModelBudgetInFlightCountsOutputAndCost(t *testing.T) {
	req := llm.CompletionRequest{MaxTokens: 100}
	b, _, cfg := urlExternalBudget(t, func(diagnosisprep.ModelUsage) error { return nil })
	quote := urlExternalRequestQuote(t, b, req)
	for name, tighten := range map[string]func(){
		"output": func() { b.limits.OutputTokens = 2*100 - 1 },
		"cost":   func() { b.limits.CostUSDMicros = 2*quote - 1 },
	} {
		t.Run(name, func(t *testing.T) {
			b, _, cfg = urlExternalBudget(t, func(diagnosisprep.ModelUsage) error { return nil })
			tighten()
			first, err := b.reserve(context.Background(), cfg, &req)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := b.reserve(context.Background(), cfg, &req); err == nil || !b.limitReached {
				t.Fatal("second reservation ignored the in-flight one")
			}
			first.result = func() llmpolicy.OpenRouterCallResult {
				return llmpolicy.OpenRouterCallResult{Reserved: true, Succeeded: true, InputTokens: 10, OutputTokens: 5, CostMicros: 30}
			}
			b.externalUsage = func() llmpolicy.OpenRouterUsage {
				u := b.externalBase
				u.Requests++
				u.InputTokens, u.OutputTokens, u.CostMicros = u.InputTokens+10, u.OutputTokens+5, u.CostMicros+30
				return u
			}
			if err := b.settle(first, llm.Usage{InputTokens: 10, OutputTokens: 5}, nil); err != nil {
				t.Fatal(err)
			}
			b.limitReached = false
			if _, err := b.reserve(context.Background(), cfg, &req); err != nil {
				t.Fatal("settled call's unused reservation not released", err)
			}
		})
	}
}

// transport가 사용량을 정산했지만 도구 계약 위반으로 SDK에 오류를 준 호출(C06 보완)은 그 호출만 예약량으로 닫고
// (C05) 막지 않는다. 칸의 사용량이 transport 누적 값과 맞으므로 대조도 통과하고 다음 호출을 받는다.
func TestFirstDiagnosisOpenRouterBudgetRejectedResponseWithUsageIsPerCall(t *testing.T) {
	b, _, cfg := urlExternalBudget(t, func(diagnosisprep.ModelUsage) error { return nil })
	req := llm.CompletionRequest{MaxTokens: 100}
	call, err := b.reserve(context.Background(), cfg, &req)
	if err != nil {
		t.Fatal(err)
	}
	r := llmpolicy.OpenRouterCallResult{Reserved: true, Succeeded: true, ReservedInputTokens: 5000, ReservedOutputTokens: 100, ReservedCostMicros: 5100, InputTokens: 10, OutputTokens: 5, CostMicros: 30}
	call.result = func() llmpolicy.OpenRouterCallResult { return r }
	b.externalUsage = func() llmpolicy.OpenRouterUsage {
		u := b.externalBase
		u.Requests++
		u.ReservedInputTokens += r.ReservedInputTokens
		u.ReservedOutputTokens += r.ReservedOutputTokens
		u.ReservedCostMicros += r.ReservedCostMicros
		u.InputTokens, u.OutputTokens, u.CostMicros = u.InputTokens+10, u.OutputTokens+5, u.CostMicros+30
		u.Errors++
		return u
	}
	if err := b.settle(call, llm.Usage{}, llmpolicy.ErrOpenRouterPolicy); err == nil {
		t.Fatal("rejected response reported success")
	}
	// transport가 이 호출 칸의 정상 응답 사용량·비용을 확인했으므로 예약량이 아니라 그 값으로 정산한다(12/2 NodeGoat: 200
	// 응답인데 SDK 쪽에서 실패한 호출 두 건을 예약량으로 세어 비용 상한에 먼저 닿았다). 사용량을 아는 호출이라 불명으로 세지
	// 않는다. 호출은 실패라 예산 오류는 그대로다.
	u := b.Snapshot()
	if b.blocked || !u.UsageKnown || u.UnknownUsageCalls != 0 || u.CostUSDMicros != 30 || u.InputTokens != 10 || u.OutputTokens != 5 {
		t.Fatalf("rejected response with transport usage not settled at its actual usage: %+v blocked=%v", u, b.blocked)
	}
	if _, err := b.reserve(context.Background(), cfg, &req); err != nil {
		t.Fatal("next call refused after a per-call rejection", err)
	}
}

// transport가 확인한 사용량이 예약을 넘거나 비용이 예약 비용을 넘으면 그 값을 믿지 않는다. 지금처럼 예약량으로 정산하고
// 사용량 불명으로 센다. 정책 차단으로 끝난 호출은 실제 사용량이 있어도 막는다(통제 경계 사건).
func TestFirstDiagnosisOpenRouterBudgetFailedCallActualUsageBounds(t *testing.T) {
	req := llm.CompletionRequest{MaxTokens: 100}
	for _, tc := range []struct {
		name    string
		result  func(call *firstDiagnosisModelCall) llmpolicy.OpenRouterCallResult
		callErr error
		actual  bool
		blocked bool
	}{
		{"within", func(c *firstDiagnosisModelCall) llmpolicy.OpenRouterCallResult {
			return llmpolicy.OpenRouterCallResult{Reserved: true, Succeeded: true, InputTokens: c.input, OutputTokens: c.output, CostMicros: c.cost}
		}, errors.New("synthetic SDK response failure"), true, false},
		{"input_over", func(c *firstDiagnosisModelCall) llmpolicy.OpenRouterCallResult {
			return llmpolicy.OpenRouterCallResult{Reserved: true, Succeeded: true, InputTokens: c.input + 1, OutputTokens: 1, CostMicros: 1}
		}, errors.New("synthetic SDK response failure"), false, false},
		{"cost_over", func(c *firstDiagnosisModelCall) llmpolicy.OpenRouterCallResult {
			return llmpolicy.OpenRouterCallResult{Reserved: true, Succeeded: true, InputTokens: 1, OutputTokens: 1, CostMicros: c.cost + 1}
		}, errors.New("synthetic SDK response failure"), false, false},
		{"not_succeeded", func(c *firstDiagnosisModelCall) llmpolicy.OpenRouterCallResult {
			return llmpolicy.OpenRouterCallResult{Reserved: true, InputTokens: 1, OutputTokens: 1, CostMicros: 1}
		}, errors.New("synthetic transport failure"), false, false},
		{"policy_blocked", func(c *firstDiagnosisModelCall) llmpolicy.OpenRouterCallResult {
			return llmpolicy.OpenRouterCallResult{Reserved: true, Succeeded: true, InputTokens: 1, OutputTokens: 1, CostMicros: 1}
		}, llmpolicy.ErrRequestBlocked, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, _, cfg := urlExternalBudget(t, func(diagnosisprep.ModelUsage) error { return nil })
			call, err := b.reserve(context.Background(), cfg, &req)
			if err != nil {
				t.Fatal(err)
			}
			r := tc.result(call)
			call.result = func() llmpolicy.OpenRouterCallResult { return r }
			b.externalUsage = func() llmpolicy.OpenRouterUsage {
				u := b.externalBase
				u.Requests++
				if r.Succeeded {
					u.InputTokens, u.OutputTokens, u.CostMicros = u.InputTokens+r.InputTokens, u.OutputTokens+r.OutputTokens, u.CostMicros+r.CostMicros
				}
				return u
			}
			if err := b.settle(call, llm.Usage{}, tc.callErr); err == nil {
				t.Fatal("failed call reported success")
			}
			u := b.Snapshot()
			switch {
			case tc.blocked:
				if !b.blocked {
					t.Fatalf("policy-blocked call settled: %+v", u)
				}
			case tc.actual:
				if b.blocked || u.UnknownUsageCalls != 0 || u.InputTokens != r.InputTokens || u.OutputTokens != r.OutputTokens || u.CostUSDMicros != r.CostMicros {
					t.Fatalf("actual usage not used: %+v blocked=%v", u, b.blocked)
				}
			default:
				if b.blocked || u.UnknownUsageCalls != 1 || u.InputTokens != call.input || u.OutputTokens != call.output || u.CostUSDMicros != call.cost {
					t.Fatalf("untrusted usage not closed at the reservation: %+v blocked=%v", u, b.blocked)
				}
			}
		})
	}
}

// 승인 모델 예산이 예약을 거절하면 처음 닿은 칸을 사유로 남기고(진단 로그 model_request_denied), Worker가 모델 예산 마감으로
// 남길 수 있게 agent 사유를 감싸 돌려준다. 다른 거절(문맥 끝·막힘)은 상한 사유가 아니다.
func TestFirstDiagnosisModelBudgetLimitDenialRecorded(t *testing.T) {
	logger, err := diagnosticlog.Create(t.TempDir(), "run", 1, "run")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = logger.Close() })
	ctx := diagnosticlog.WithRole(diagnosticlog.With(t.Context(), logger), "worker")
	budget, _, cfg := urlExternalBudget(t, func(diagnosisprep.ModelUsage) error { return nil })
	req := llm.CompletionRequest{MaxTokens: 100}
	budget.limits.CostUSDMicros = urlExternalRequestQuote(t, budget, req) - 1
	if reason, at := budget.LimitCause(); reason != "" || !at.IsZero() {
		t.Fatal("limit cause before any refusal")
	}
	for i := 0; i < 2; i++ {
		if _, err := budget.reserve(ctx, cfg, &req); !errors.Is(err, ErrFirstDiagnosisModelBudget) || !errors.Is(err, agent.ErrE2HTTPModelBudgetLimited) {
			t.Fatalf("cost limit refusal: %v", err)
		}
	}
	first, firstAt := budget.LimitCause()
	if first != "cost_limit" || firstAt.IsZero() {
		t.Fatalf("limit cause %q", first)
	}
	// 뒤에 다른 칸이 모자라도 처음 닿은 칸이 원인이다.
	budget.limits.ModelRequests = 0
	if _, err := budget.reserve(ctx, cfg, &req); !errors.Is(err, agent.ErrE2HTTPModelBudgetLimited) {
		t.Fatal(err)
	}
	if reason, at := budget.LimitCause(); reason != "cost_limit" || !at.Equal(firstAt) {
		t.Fatalf("later limit replaced the first cause: %q", reason)
	}
	raw, err := os.ReadFile(logger.Path())
	if err != nil {
		t.Fatal(err)
	}
	var reasons []string
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var event diagnosticlog.Event
		if json.Unmarshal([]byte(line), &event) != nil {
			t.Fatal("log line")
		}
		if event.Event == "model_request_denied" {
			if event.Component != "server" || event.Stage != "model_call" || event.Status != "denied" || event.Role != "worker" || event.ReservedCostMicros <= 0 {
				t.Fatalf("denial event %+v", event)
			}
			reasons = append(reasons, event.ReasonCode)
		}
	}
	if strings.Join(reasons, ",") != "cost_limit,cost_limit,request_limit" {
		t.Fatalf("denials %v", reasons)
	}

	// 요청 수 칸, 그리고 막힌 예산의 거절은 상한이 아니다(사유·agent 사유 없음).
	count, countCfg := modelBudgetFixture(t, func(diagnosisprep.ModelUsage) error { return nil })
	small := llm.CompletionRequest{MaxTokens: 128}
	for i := 0; i < 2; i++ {
		if count.before(context.Background(), countCfg, &small) != nil || count.after(llm.Usage{InputTokens: 1, OutputTokens: 1}, 128, nil) != nil {
			t.Fatal("call within budget")
		}
	}
	if _, err := count.reserve(context.Background(), countCfg, &small); !errors.Is(err, agent.ErrE2HTTPModelBudgetLimited) {
		t.Fatal(err)
	}
	if reason, _ := count.LimitCause(); reason != "request_limit" {
		t.Fatalf("request limit cause %q", reason)
	}
	// 상한에 닿은 뒤 회계가 막히면(사용량 불명) 마감 원인도 LimitReached처럼 상한이 아니다.
	count.mu.Lock()
	count.blocked = true
	count.mu.Unlock()
	if reason, at := count.LimitCause(); reason != "" || !at.IsZero() || count.LimitReached() {
		t.Fatalf("blocked budget after a limit still reports cause %q", reason)
	}
	blocked, blockedCfg := modelBudgetFixture(t, func(diagnosisprep.ModelUsage) error { return nil })
	blocked.blocked = true
	if _, err := blocked.reserve(context.Background(), blockedCfg, &small); err == nil || errors.Is(err, agent.ErrE2HTTPModelBudgetLimited) {
		t.Fatalf("blocked budget refusal reported as a limit: %v", err)
	}
	if reason, _ := blocked.LimitCause(); reason != "" {
		t.Fatal("blocked budget has a limit cause")
	}
	var none *FirstDiagnosisModelBudget
	if reason, _ := none.LimitCause(); reason != "" {
		t.Fatal("nil budget cause")
	}
}

// budget_limited 마감의 원인은 실행 상한(E② 요청 예산·Planner 라운드·도구 호출·시간 상한)과 승인 모델 예산 중 먼저 닿은
// 것이다. 실행 상한 쪽도 처음 닿은 사유를 덮지 않는다.
func TestFirstDiagnosisBudgetCauseEarliest(t *testing.T) {
	budget, cfg := modelBudgetFixture(t, func(diagnosisprep.ModelUsage) error { return nil })
	task := &Task{}
	if firstDiagnosisBudgetCause(task, budget) != "" || firstDiagnosisBudgetCause(nil, nil) != "" {
		t.Fatal("cause without a limit")
	}
	task.markFirstDiagnosisBudgetLimited("planning_request_budget")
	task.markFirstDiagnosisBudgetLimited("time_budget_reached")
	if !task.firstDiagnosisBudgetLimited.Load() || firstDiagnosisBudgetCause(task, budget) != "planning_request_budget" {
		t.Fatalf("run limit cause %q", firstDiagnosisBudgetCause(task, budget))
	}
	req := llm.CompletionRequest{MaxTokens: 128}
	budget.limits.ModelRequests = 0
	if _, err := budget.reserve(context.Background(), cfg, &req); !errors.Is(err, agent.ErrE2HTTPModelBudgetLimited) {
		t.Fatal(err)
	}
	if firstDiagnosisBudgetCause(task, budget) != "planning_request_budget" {
		t.Fatal("later model limit replaced the earlier run limit")
	}
	modelFirst := &Task{}
	modelFirst.markFirstDiagnosisBudgetLimited("planning_request_budget")
	modelFirst.firstDiagnosisBudgetCause.Store(&firstDiagnosisLimitCause{reason: "planning_request_budget", at: time.Now().Add(time.Hour)})
	if firstDiagnosisBudgetCause(modelFirst, budget) != "request_limit" || firstDiagnosisBudgetCause(nil, budget) != "request_limit" {
		t.Fatal("earlier model limit not the cause")
	}
}

// 준비 단계 전체 상한은 차례로 도는 목표 만들기 전체(모델 턴 여러 번, 따로 170초로 묶음)와 첫 계획이 각자 자기 상한까지 걸려도 들어가야 한다. 짧으면 정상
// 응답 두 번(예: 각각 160초)으로 첫 계획이 계획 상한이 아니라 준비 단계 상한에 먼저 잘려 O 회차가 계획 실패로 끝난다
// (2026-11-23 화면 VAmPI, #879 리뷰). 결속·처리 여유 1분을 더 남긴다.
func TestFirstDiagnosisPreparationTimeoutCoversGoalAndPlan(t *testing.T) {
	sequential := firstDiagnosisGoalCreationLimit + agent.E2HTTPPlannerDefaultDuration
	if firstDiagnosisGoalCreationLimit < agent.E2HTTPPlannerDefaultDuration || FirstDiagnosisPreparationTimeout < sequential+time.Minute {
		t.Fatalf("준비 단계 상한 %s가 목표 만들기 %s + 계획 %s + 여유 1분보다 짧음", FirstDiagnosisPreparationTimeout, firstDiagnosisGoalCreationLimit, agent.E2HTTPPlannerDefaultDuration)
	}
	// 준비 단계 문맥이 이 상한을 기한으로 쓴다.
	before := time.Now()
	ctx, cancel := firstDiagnosisPreparationContext(t.Context())
	deadline, ok := ctx.Deadline()
	cancel()
	if !ok || deadline.Before(before.Add(FirstDiagnosisPreparationTimeout)) || deadline.After(time.Now().Add(FirstDiagnosisPreparationTimeout)) {
		t.Fatalf("준비 문맥 기한 %v (상한 %s)", deadline, FirstDiagnosisPreparationTimeout)
	}
	// 경계: 각각 상한까지 걸린 두 호출이 끝난 시점에도 준비 문맥이 남아 있어야 한다.
	if worst := 2 * agent.E2HTTPPlannerDefaultDuration; FirstDiagnosisPreparationTimeout-worst < time.Minute {
		t.Fatalf("두 호출 뒤 남는 시간 %s", FirstDiagnosisPreparationTimeout-worst)
	}
}

// 목표 만들기가 상한에 걸렸을 때: 저장된 목표가 없으면 원래 목표로(폴백), 있으면 저장된 목표로 계획한다(#879 리뷰).
func TestFirstDiagnosisGoalFallbackOnlyWithoutStoredGoals(t *testing.T) {
	if !firstDiagnosisGoalFallback(0) || firstDiagnosisGoalFallback(1) || firstDiagnosisGoalFallback(3) {
		t.Fatal("목표 만들기 상한 뒤 폴백 판단")
	}
}

// OpenRouter 호출 칸의 context 초과 표시를 모델 예산이 읽는다(그 표시는 transport가 거부 본문을 보고 남긴다).
func TestFirstDiagnosisModelCallContextOverflowReadsSlot(t *testing.T) {
	b, _, cfg := urlExternalBudget(t, func(diagnosisprep.ModelUsage) error { return nil })
	req := llm.CompletionRequest{MaxTokens: 100}
	call, err := b.reserve(context.Background(), cfg, &req)
	if err != nil {
		t.Fatal(err)
	}
	if b.callContextOverflow(call) {
		t.Fatal("빈 호출 칸이 context 초과로 보임")
	}
	call.result = func() llmpolicy.OpenRouterCallResult {
		return llmpolicy.OpenRouterCallResult{Reserved: true, Rejected: true, ContextOverflow: true}
	}
	if !b.callContextOverflow(call) || b.callContextOverflow(nil) {
		t.Fatal("호출 칸의 context 초과 표시를 읽지 않음")
	}
}

// transport가 호출 칸에 남긴 검사 이름·응답 모양은 agent 층이 버린 응답과 같은 오류로 바뀐다(같은 안내 문장). 칸이 비면
// (제공자 일시 오류·정상 응답) nil이다.
func TestFirstDiagnosisModelBudgetCallResponseRejected(t *testing.T) {
	shape := diagnosticlog.ResponseShape{ToolCalls: 1, Tools: []diagnosticlog.ToolCallShape{{Name: "Bash", ArgsError: "not_object"}}}
	for _, tc := range []struct {
		name   string
		result llmpolicy.OpenRouterCallResult
		want   *agent.OpenRouterResponseRejected
	}{
		{"args", llmpolicy.OpenRouterCallResult{Reserved: true, Succeeded: true, ResponseCheck: "tool_args_invalid", ResponseShape: &shape},
			&agent.OpenRouterResponseRejected{Reason: "tool_args_invalid", Tool: "Bash", ArgsError: "not_object"}},
		{"transient", llmpolicy.OpenRouterCallResult{Reserved: true}, nil},
		{"check_without_shape", llmpolicy.OpenRouterCallResult{Reserved: true, ResponseCheck: "tool_id_invalid"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := tc.result
			call := &firstDiagnosisModelCall{result: func() llmpolicy.OpenRouterCallResult { return r }}
			got := (*FirstDiagnosisModelBudget)(nil).callResponseRejected(call)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %+v want %+v", got, tc.want)
			}
			if got != nil && got.Correction() != tc.want.Correction() {
				t.Fatal("correction text differs from the agent-layer rejection")
			}
		})
	}
	if (*FirstDiagnosisModelBudget)(nil).callResponseRejected(nil) != nil {
		t.Fatal("nil call")
	}
}
