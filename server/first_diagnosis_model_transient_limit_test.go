package server

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/diagnosis"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/internal/diagnosticlog"
	"github.com/Autumn-27/artex/llmpolicy"
	"github.com/Autumn-27/norma/harness"
	"github.com/Autumn-27/norma/llm"
)

// transientLockFixture는 승인 예산이 여러 번의 실패 호출을 받을 만큼 큰 외부 승인 예산과, transport 누적 값을 흉내 내는
// 함수를 돌려준다. fail은 실패 호출 하나를 transport에 더하고, lockAt번째 실패에서 transport를 연속 일시 오류 상한으로
// 잠근다(llmpolicy가 max_consecutive_transient_errors에 닿았을 때의 Snapshot 모양: Blocked·TransientLimited).
// 잠그는 셈 자체는 llmpolicy 시험(TestOpenRouterToolContractViolationIsPerCall 등)이 실제 transport로 본다.
func transientLockFixture(t *testing.T, lockAt int, other bool) (*FirstDiagnosisModelBudget, agent.Config, func(*firstDiagnosisModelCall)) {
	t.Helper()
	b, _, cfg := urlExternalBudget(t, func(diagnosisprep.ModelUsage) error { return nil })
	b.limits.ModelRequests, b.limits.InputTokens, b.limits.OutputTokens, b.limits.CostUSDMicros = 64, 64*262144, 64*100, 64*600000
	var sum llmpolicy.OpenRouterUsage
	failures := 0
	b.externalUsage = func() llmpolicy.OpenRouterUsage {
		u := b.externalBase
		u.Requests += sum.Requests
		u.ReservedInputTokens += sum.ReservedInputTokens
		u.ReservedOutputTokens += sum.ReservedOutputTokens
		u.ReservedCostMicros += sum.ReservedCostMicros
		u.Errors += sum.Errors
		if lockAt > 0 && failures >= lockAt {
			u.Blocked, u.TransientLimited = true, !other
		}
		return u
	}
	fail := func(call *firstDiagnosisModelCall) {
		r := llmpolicy.OpenRouterCallResult{Reserved: true, ReservedInputTokens: call.input, ReservedOutputTokens: call.output, ReservedCostMicros: call.cost}
		call.result = func() llmpolicy.OpenRouterCallResult { return r }
		sum.Requests++
		sum.ReservedInputTokens += r.ReservedInputTokens
		sum.ReservedOutputTokens += r.ReservedOutputTokens
		sum.ReservedCostMicros += r.ReservedCostMicros
		sum.Errors++
		failures++
	}
	return b, cfg, fail
}

func modelDenialReasons(t *testing.T, logger *diagnosticlog.Logger) []string {
	t.Helper()
	raw, err := os.ReadFile(logger.Path())
	if err != nil {
		t.Fatal(err)
	}
	var reasons []string
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line == "" {
			continue
		}
		var event diagnosticlog.Event
		if json.Unmarshal([]byte(line), &event) != nil {
			t.Fatal("log line")
		}
		if event.Event == "model_request_denied" {
			if event.Component != "server" || event.Stage != "model_call" || event.Status != "denied" || event.Role != "worker" {
				t.Fatalf("denial event %+v", event)
			}
			reasons = append(reasons, event.ReasonCode)
		}
	}
	return reasons
}

// D 회차(2026-12-12 VAmPI): Worker 호출이 같은 길이 초과로 8번 연달아 실패해 외부 승인이 연속 일시 오류 상한(8)으로
// 잠겼다. 그 뒤 Planner가 심장박동마다 예약 전에 사건 없이 거절됐고, 실행 상한이 아니라 마감 길이 없어 시간 상한까지 서 있었다.
// 잠김은 풀리지 않으므로 잠근 호출을 정산하는 때에 실행 상한(budget_limited, 원인 model_transient_limit)으로 표시한다.
// 그 전 실패(1~7번)는 실행 상한이 아니다. 잠긴 뒤 거절은 진단 로그 model_request_denied로 남는다.
func TestFirstDiagnosisModelTransientLockIsRunLimit(t *testing.T) {
	const lockAt = 8
	logger, err := diagnosticlog.Create(t.TempDir(), "run", 1, "run")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = logger.Close() })
	ctx := diagnosticlog.WithRole(diagnosticlog.With(t.Context(), logger), "worker")
	b, cfg, fail := transientLockFixture(t, lockAt, false)
	engine := &Engine{firstModelBudget: b}
	req := llm.CompletionRequest{MaxTokens: 100}
	for i := 1; i <= lockAt; i++ {
		call, err := b.reserve(ctx, cfg, &req)
		if err != nil {
			t.Fatalf("call %d refused before the lock: %v", i, err)
		}
		fail(call)
		if err := b.settle(call, llm.Usage{}, errors.New("synthetic finish_reason length")); err == nil {
			t.Fatalf("call %d: failed call settled as success", i)
		}
		limited := i == lockAt
		if b.LimitReached() != limited || b.retryable() != !limited || b.closesExploration() != limited {
			t.Fatalf("call %d: limit=%v retryable=%v closes=%v", i, b.LimitReached(), b.retryable(), b.closesExploration())
		}
		// 잠기기 전 모델 오류는 지금처럼 Worker가 같은 intent를 다시 돌린다. 잠긴 뒤에는 다시 돌리지 않는다.
		if engine.retryableWorkerModelError(harness.ReasonModelError, errors.New("synthetic model error")) == limited {
			t.Fatalf("call %d: worker retry after lock=%v", i, limited)
		}
	}
	cause, at := b.LimitCause()
	if cause != firstDiagnosisModelTransientLimitCause || at.IsZero() {
		t.Fatalf("lock cause %q at %v", cause, at)
	}
	// 잠근 실패 호출은 예약량으로 닫고(C05) 회계는 계속 믿는다. 실행 상한이지 결과 불명이 아니다.
	u := b.Snapshot()
	if b.blocked || !u.UsageKnown || u.Requests != lockAt || u.UnknownUsageCalls != lockAt {
		t.Fatalf("lock accounting %+v blocked=%v", u, b.blocked)
	}
	// 잠긴 뒤 새 호출은 예약 없이 거절하고, Worker가 모델 예산 마감으로 남기게 agent 사유를 싣는다.
	for i := 0; i < 2; i++ {
		if _, err := b.reserve(ctx, cfg, &req); !errors.Is(err, ErrFirstDiagnosisModelBudget) || !errors.Is(err, agent.ErrE2HTTPModelBudgetLimited) {
			t.Fatalf("reservation after lock: %v", err)
		}
	}
	if after := b.Snapshot(); after.Requests != lockAt || !after.UsageKnown {
		t.Fatalf("refused call changed accounting: %+v", after)
	}
	// 저장소 없는 task로 부른다. 잠긴 뒤 Worker가 새 intent를 배정받으려 하면 시험이 실패한다(Planner 라운드·배정 되돌리기는
	// 모델 예산 상한 시험 TestFirstDiagnosisModelBudgetStopsPlannerRound·RestoresClaimedIntent가 본다).
	if engine.runWorkerStep(t.Context(), &Task{ID: "1"}, "worker", nil, nil) {
		t.Fatal("worker claimed a new intent after the lock")
	}
	// 진단 로그는 어휘 밖 사유를 받지 않으므로, 이 사건이 남았다는 것이 사유가 어휘에 있다는 확인이기도 하다.
	if reasons := modelDenialReasons(t, logger); strings.Join(reasons, ",") != "model_transient_limit,model_transient_limit" {
		t.Fatalf("denials %v", reasons)
	}
	// 마감: 실행 상한이라 감독자가 Planner를 기다리지 않고 진행 중 작업이 끝나면 마감한다. 마감 사유는 budget_limited, 원인은
	// run_summary reason_code의 model_transient_limit이다. 끝내지 못한 open intent는 incomplete로 센다(취약점 없음 아님).
	if !firstDiagnosisBudgetLimited(nil, b) || firstDiagnosisBudgetCause(nil, b) != firstDiagnosisModelTransientLimitCause ||
		firstDiagnosisClosingReason(firstDiagnosisModelTransientLimitCause) != diagnosis.ClosingBudgetLimited {
		t.Fatal("lock does not close the run as budget_limited")
	}
	outcomes, closed := firstDiagnosisClosingOutcomes(firstDiagnosisIntentCounts{outcomes: diagnosis.IntentOutcomes{Done: 3}, open: 2}, firstDiagnosisBudgetLimited(nil, b), nil)
	if !closed || outcomes.Incomplete != 2 || outcomes.Outcome() != diagnosis.OutcomePartial {
		t.Fatalf("closing outcomes %+v closed=%v", outcomes, closed)
	}
}

// 다른 호출이나 다른 예산이 잠근 승인도 다음 예약에서 실행 상한으로 표시하고 거절을 남긴다. 먼저 닿은 승인 예산 칸이 있으면 그
// 원인을 그대로 둔다. 회계·정책 원인의 막힘은 실행 상한이 아니다(지금처럼 막힘).
func TestFirstDiagnosisModelTransientLockCauses(t *testing.T) {
	req := llm.CompletionRequest{MaxTokens: 100}
	t.Run("seen-at-reservation", func(t *testing.T) {
		logger, err := diagnosticlog.Create(t.TempDir(), "run", 1, "run")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = logger.Close() })
		ctx := diagnosticlog.WithRole(diagnosticlog.With(t.Context(), logger), "worker")
		b, cfg, _ := transientLockFixture(t, 0, false)
		b.externalUsage = func() llmpolicy.OpenRouterUsage {
			u := b.externalBase
			u.Blocked, u.TransientLimited = true, true
			return u
		}
		if _, err := b.reserve(ctx, cfg, &req); !errors.Is(err, agent.ErrE2HTTPModelBudgetLimited) {
			t.Fatalf("reservation on a locked approval: %v", err)
		}
		if cause, _ := b.LimitCause(); !b.LimitReached() || cause != firstDiagnosisModelTransientLimitCause || b.Snapshot().Requests != 0 {
			t.Fatalf("lock at reservation: limit=%v cause=%q", b.LimitReached(), cause)
		}
		if reasons := modelDenialReasons(t, logger); strings.Join(reasons, ",") != "model_transient_limit" {
			t.Fatalf("denials %v", reasons)
		}
	})
	t.Run("earlier-limit-kept", func(t *testing.T) {
		b, cfg, fail := transientLockFixture(t, 1, false)
		call, err := b.reserve(context.Background(), cfg, &req)
		if err != nil {
			t.Fatal(err)
		}
		// 진행 중 호출이 있는 동안 비용 칸이 모자라 다음 예약을 거부했다(먼저 닿은 원인).
		b.limits.CostUSDMicros = call.cost
		if _, err := b.reserve(context.Background(), cfg, &req); !errors.Is(err, agent.ErrE2HTTPModelBudgetLimited) {
			t.Fatalf("cost refusal: %v", err)
		}
		first, firstAt := b.LimitCause()
		fail(call)
		_ = b.settle(call, llm.Usage{}, errors.New("synthetic 503"))
		if cause, at := b.LimitCause(); cause != "cost_limit" || first != "cost_limit" || !at.Equal(firstAt) {
			t.Fatalf("lock replaced the first cause: %q", cause)
		}
	})
	t.Run("other-block-is-not-a-limit", func(t *testing.T) {
		b, cfg, fail := transientLockFixture(t, 1, true)
		call, err := b.reserve(context.Background(), cfg, &req)
		if err != nil {
			t.Fatal(err)
		}
		fail(call)
		_ = b.settle(call, llm.Usage{}, errors.New("synthetic accounting failure"))
		if cause, _ := b.LimitCause(); !b.blocked || b.LimitReached() || cause != "" {
			t.Fatalf("accounting block read as run limit: blocked=%v limit=%v cause=%q", b.blocked, b.LimitReached(), cause)
		}
		if _, err := b.reserve(context.Background(), cfg, &req); !errors.Is(err, ErrFirstDiagnosisModelBudget) || errors.Is(err, agent.ErrE2HTTPModelBudgetLimited) {
			t.Fatalf("blocked budget refusal: %v", err)
		}
	})
	// transport가 일시 오류가 아닌 원인(설정 오류·401·크기 초과 등)으로 승인을 막았고 이 예산의 회계는 아직 막히지 않은 때의
	// 예약이다. 연속 일시 오류 상한이 아니므로 실행 상한으로 바꾸지 않는다(그러면 실패가 budget_limited 마감 사유로 숨는다).
	// 예약은 지금처럼 받고, 막힘은 보내는 때 transport가 거부해 정산에서 막힘으로 남는다(jsang01 #1350 리뷰).
	t.Run("transport-other-block-is-not-a-limit", func(t *testing.T) {
		logger, err := diagnosticlog.Create(t.TempDir(), "run", 1, "run")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = logger.Close() })
		ctx := diagnosticlog.WithRole(diagnosticlog.With(t.Context(), logger), "worker")
		b, cfg, _ := transientLockFixture(t, 0, false)
		b.externalUsage = func() llmpolicy.OpenRouterUsage {
			u := b.externalBase
			u.Blocked, u.TransientLimited = true, false
			return u
		}
		if _, err := b.reserve(ctx, cfg, &req); errors.Is(err, agent.ErrE2HTTPModelBudgetLimited) {
			t.Fatalf("transport block read as run limit: %v", err)
		}
		if cause, _ := b.LimitCause(); b.LimitReached() || cause != "" || b.closesExploration() {
			t.Fatalf("transport block marked as run limit: limit=%v cause=%q", b.LimitReached(), cause)
		}
		if reasons := modelDenialReasons(t, logger); len(reasons) != 0 {
			t.Fatalf("denials %v", reasons)
		}
	})
	t.Run("no-external-approval", func(t *testing.T) {
		count, countCfg := modelBudgetFixture(t, func(diagnosisprep.ModelUsage) error { return nil })
		if count.LimitReached() {
			t.Fatal("local budget limited without a refusal")
		}
		small := llm.CompletionRequest{MaxTokens: 128}
		if _, err := count.reserve(context.Background(), countCfg, &small); err != nil || count.LimitReached() {
			t.Fatalf("local reservation: %v limit=%v", err, count.LimitReached())
		}
	})
}
