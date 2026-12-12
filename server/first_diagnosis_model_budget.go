package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/internal/diagnosticlog"
	"github.com/Autumn-27/artex/llmpolicy"
	"github.com/Autumn-27/artex/modelguard"
	"github.com/Autumn-27/norma/llm"
)

var ErrFirstDiagnosisModelBudget = errors.New("first_diagnosis_model_budget_unavailable")

// 대상의 정상 철회·만료는 신규 작업을 막되 이미 예약한 모델 사용량은 마감한다.
var ErrFirstDiagnosisTargetEnded = errors.New("first_diagnosis_target_approval_ended")

type firstDiagnosisTargetDrain struct {
	hard  context.Context
	grace time.Duration
	admit func() error
}

// 입력은 직렬화한 요청 바이트 수에 framing 여유를 더한 값으로 예약한다(P3 결정안 C28 결정 1). 토큰 하나는 1바이트
// 이상이라 이 값이 입력 토큰의 상한이다. 설치자가 고정한 context보다 크면 context로 예약하고 보낸다(모델이 처리하는 입력은
// context를 넘지 못한다). 바이트가 context보다 크다는 이유로 거부하지 않는다: 실제 토큰은 바이트의 1/3쯤이라, 대화 압축이
// 실제 토큰 수로 아직 여유를 보는 요청을 우리 쪽이 보내기 전에 거부했다(2026-12-01 crAPI 탐색, 입력 74,920토큰 다음 호출).
// transport 예약(llmpolicy openRouterReservedInput)과 같은 규칙이다. 출력은 max_tokens로 예약한다.
// 예산 검사는 정산한 사용량과 진행 중 예약으로 한다(P3 결정안 C28 결정 2). 정산한 호출의 남은 예약은 다시 쓸 수 있다.
// Reserved*는 기록용 누적 예약 합계라 줄이지 않는다.
// firstDiagnosisFramingTokens는 요청 JSON 바이트에 더하는 provider framing 여유다. 대화 템플릿의 특수 토큰은
// 메시지마다 몇 개뿐이고 JSON의 역할·구분 바이트가 그보다 많으므로, 이 여유는 템플릿 머리말과 시스템 토큰 몫이다.
const firstDiagnosisFramingTokens = 4096

type FirstDiagnosisModelBudget struct {
	mu       sync.Mutex
	callGate chan struct{}
	// cooldown은 시험이 외부 정책의 쉬는 상태를 바꿔 끼울 때만 채운다.
	cooldown      firstDiagnosisProviderCooldown
	limits        diagnosisprep.Budget
	inputPerCall  int64
	outputPerCall int64
	usage         diagnosisprep.ModelUsage
	blocked       bool
	observe       func(diagnosisprep.ModelUsage) error
	external      *llmpolicy.OpenRouterPolicy
	// externalBase는 이 예산을 만들 때의 transport 누적 값, externalSum은 호출 칸으로 정산한 합계다. 진행 중 호출이
	// 없을 때 transport 누적 값의 늘어난 양이 정산 합계와 같아야 한다(C28 결정 2).
	externalBase llmpolicy.OpenRouterUsage
	externalSum  llmpolicy.OpenRouterUsage
	// externalUsage는 transport 누적 값을 읽는다(시험이 바꿔 끼운다). nil이면 external.Snapshot이다.
	externalUsage func() llmpolicy.OpenRouterUsage
	manifestPath  string
	// inflight는 정산 전 예약 수다. 사용량이 모두 정산됐는지(UsageKnown)는 진행 중 예약이 없고 막힘이 없을 때다.
	inflight int
	// inflightInput·inflightOutput·inflightCost는 정산 전 예약의 합계다. 예산 검사는 정산 사용량 + 이 합계로 한다.
	inflightInput, inflightOutput, inflightCost int64
	targetDrain                                 *firstDiagnosisTargetDrain
	admission                                   func(context.Context) error
	// limitReached는 승인 예산이 남지 않아 새 호출을 받지 못한 적이 있거나 외부 승인이 연속 일시 오류 상한으로 잠겨 더 받을 수
	// 없게 됐다는 뜻이다(budget_limited).
	limitReached bool
	// limitReason·limitAt은 처음 닿은 승인 예산 칸(진단 로그 사유 request_limit·token_limit·output_limit·cost_limit, 외부
	// 승인의 연속 일시 오류 상한 model_transient_limit)과 그 시각이다. 실행 마감 기록이 budget_limited의 원인을 E② 요청
	// 예산·시간 상한과 가를 때 쓴다(12/2 NodeGoat).
	limitReason string
	limitAt     time.Time
	// retryDelays는 실패한 모델 호출을 다시 보내기 전 기다리는 간격이다(기본 firstDiagnosisModelRetryDelays). 비어 있으면
	// 다시 보내지 않는다.
	retryDelays []time.Duration
	// rateLimitDelays는 마지막 실패가 요청 한도(429)일 때의 간격이다(기본 firstDiagnosisRateLimitRetryDelays).
	rateLimitDelays []time.Duration
	// rateLimitedCall은 호출이 요청 한도로 처리되지 않았는지 본다(시험이 바꿔 끼운다). nil이면 호출 칸의 표시다.
	rateLimitedCall func(*firstDiagnosisModelCall) bool
	// rejectedCall은 호출이 요청 내용 거부로 끝났는지 본다(시험이 바꿔 끼운다). nil이면 호출 칸의 표시다.
	rejectedCall func(*firstDiagnosisModelCall) bool
	// overflowCall은 호출이 context 초과 거부로 끝났는지 본다(시험이 바꿔 끼운다). nil이면 호출 칸의 표시다.
	overflowCall func(*firstDiagnosisModelCall) bool
	// responseRejectedCall은 transport가 이 호출의 응답을 모델 출력 계약 위반으로 버렸는지 본다(시험이 바꿔 끼운다). nil이면
	// 호출 칸의 검사 이름·응답 모양이다.
	responseRejectedCall func(*firstDiagnosisModelCall) *agent.OpenRouterResponseRejected
	// timedOutCall은 호출이 시간 상한에 끊겼는지 본다(시험이 바꿔 끼운다). nil이면 호출 칸의 표시다.
	timedOutCall func(*firstDiagnosisModelCall) bool
	// guard는 이 회차 모델 입력의 보호 값 목록이다(보내기 전 검사, model_input_guard.go). 늘 있다.
	guard *modelguard.List
	// protectedStop은 보호 값이 든 요청을 막았을 때 회차를 멈추는 함수다(ConfigureProtectedValueStop). 없으면 그 호출만 거부한다.
	protectedStop func()
	// protectedHit은 보호 값이 든 요청을 한 번 막았다는 표시다. 그 뒤 모델 요청은 받지 않는다.
	protectedHit bool
}

// callRateLimited는 정산한 호출이 요청 한도(429)로 처리되지 않았는지 본다.
func (b *FirstDiagnosisModelBudget) callRateLimited(call *firstDiagnosisModelCall) bool {
	if b != nil && b.rateLimitedCall != nil {
		return b.rateLimitedCall(call)
	}
	return call.rateLimited()
}

// firstDiagnosisModelCall은 호출 하나의 예약이다(P3 결정안 C28 결정 2). reserve가 만들고 settle이 한 번 닫는다.
// 정산은 이 예약만 보고 다른 진행 중 호출의 예약·정산은 건드리지 않는다.
type firstDiagnosisModelCall struct {
	input, output, cost int64
	// slot은 OpenRouter 호출 칸이다. 요청 문맥에 붙여 transport가 이 호출의 예약·사용량을 여기에만 남긴다.
	// 그래서 겹친 호출도 각자 자기 칸으로 정산한다. 로컬 모델 경로에는 없다.
	slot *llmpolicy.OpenRouterCall
	// result는 이 호출 칸의 transport 결과를 읽는다(시험이 바꿔 끼운다).
	result func() llmpolicy.OpenRouterCallResult
	closed bool
}

// rateLimited는 이 호출이 제공자 요청 한도(429)로 처리되지 않았다고 transport가 확인했는지 본다.
func (c *firstDiagnosisModelCall) rateLimited() bool {
	return c != nil && c.result != nil && c.result().NotBilled
}

// retryAfter는 이 호출의 요청 한도(429) 응답에 있던 Retry-After다. 없으면 false다.
func (c *firstDiagnosisModelCall) retryAfter() (time.Duration, bool) {
	if c == nil || c.result == nil {
		return 0, false
	}
	r := c.result()
	return r.RetryAfter, r.HasRetryAfter
}

// callRejected는 호출이 요청 내용 거부로 끝났는지다.
func (b *FirstDiagnosisModelBudget) callRejected(call *firstDiagnosisModelCall) bool {
	if b != nil && b.rejectedCall != nil {
		return b.rejectedCall(call)
	}
	return call.requestRejected()
}

// callContextOverflow는 이 호출이 context 초과 거부로 끝났는지다(OpenRouter transport가 호출 칸에 남긴 고정 표시).
func (b *FirstDiagnosisModelBudget) callContextOverflow(call *firstDiagnosisModelCall) bool {
	if b != nil && b.overflowCall != nil {
		return b.overflowCall(call)
	}
	return call != nil && call.result != nil && call.result().ContextOverflow
}

// callResponseRejected는 transport가 이 호출의 응답을 모델 출력 계약 위반으로 버렸으면 그 사유로 만든 오류다(호출 칸의
// 검사 이름·응답 모양). 아니면 nil이다.
func (b *FirstDiagnosisModelBudget) callResponseRejected(call *firstDiagnosisModelCall) *agent.OpenRouterResponseRejected {
	if b != nil && b.responseRejectedCall != nil {
		return b.responseRejectedCall(call)
	}
	if call == nil || call.result == nil {
		return nil
	}
	r := call.result()
	if r.ResponseCheck == "" || r.ResponseShape == nil {
		return nil
	}
	return agent.NewOpenRouterResponseRejected(r.ResponseCheck, *r.ResponseShape)
}

// callTimedOut은 이 호출이 시간 상한에 끊겼는지다(OpenRouter transport가 호출 칸에 남긴 고정 표시).
func (b *FirstDiagnosisModelBudget) callTimedOut(call *firstDiagnosisModelCall) bool {
	if b != nil && b.timedOutCall != nil {
		return b.timedOutCall(call)
	}
	return call.timedOut()
}

// timedOut은 transport가 이 호출을 시간 상한으로 끊겼다고 남겼는지다. 호출 문맥이 먼저 끝난 경우는 호출자가 가른다.
func (c *firstDiagnosisModelCall) timedOut() bool {
	return c != nil && c.result != nil && c.result().TimedOut
}

// requestRejected는 이 호출이 제공자의 요청 내용 거부(400·413·422)로 끝났는지다. 같은 요청을 다시 보내도 같은
// 결과라 다시 보내지 않는다(P3 결정안 C06 보완).
func (c *firstDiagnosisModelCall) requestRejected() bool {
	return c != nil && c.result != nil && c.result().Rejected
}

// requestContext는 모델 요청 문맥에 이 호출의 칸을 붙인다.
func (c *firstDiagnosisModelCall) requestContext(ctx context.Context) context.Context {
	if c == nil || c.slot == nil {
		return ctx
	}
	return llmpolicy.WithOpenRouterCall(ctx, c.slot)
}

// 실행 전에 한 번만 설정한다. 사용자 중단·시간 상한·감사 실패는 hard context로 즉시 취소한다.
func (b *FirstDiagnosisModelBudget) ConfigureTargetDrain(hard context.Context, grace time.Duration, admit func() error) error {
	if b == nil || hard == nil || hard.Err() != nil || grace <= 0 || grace > 30*time.Second || admit == nil {
		return ErrFirstDiagnosisModelBudget
	}
	if _, ok := hard.Deadline(); !ok {
		return ErrFirstDiagnosisModelBudget
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.targetDrain != nil || b.usage.Requests != 0 {
		return ErrFirstDiagnosisModelBudget
	}
	b.targetDrain = &firstDiagnosisTargetDrain{hard: hard, grace: grace, admit: admit}
	return nil
}

// 준비 전 설치된 워크플로가 일시정지 때 새 모델 예약을 기다리게 한다.
func (b *FirstDiagnosisModelBudget) ConfigureAdmission(wait func(context.Context) error) error {
	if b == nil || wait == nil {
		return ErrFirstDiagnosisModelBudget
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.admission != nil || b.usage.Requests != 0 {
		return ErrFirstDiagnosisModelBudget
	}
	b.admission = wait
	return nil
}

// 원래 deadline을 유지하며 정상 대상 종료만 제한된 시간 동안 응답 수신을 허용한다.
func (b *FirstDiagnosisModelBudget) modelCallContext(ctx context.Context) (context.Context, context.CancelFunc) {
	d := b.targetDrain
	if d == nil {
		return context.WithCancel(ctx)
	}
	deadline, ok := ctx.Deadline()
	hardDeadline, _ := d.hard.Deadline()
	if !ok || hardDeadline.Before(deadline) {
		deadline = hardDeadline
	}
	call, cancel := context.WithDeadline(context.WithoutCancel(ctx), deadline)
	var mu sync.Mutex
	var timer *time.Timer
	closed := false
	stopHard := context.AfterFunc(d.hard, cancel)
	stopCall := context.AfterFunc(ctx, func() {
		mu.Lock()
		defer mu.Unlock()
		if closed {
			return
		}
		if errors.Is(context.Cause(ctx), ErrFirstDiagnosisTargetEnded) {
			timer = time.AfterFunc(d.grace, cancel)
		} else {
			cancel()
		}
	})
	return call, func() {
		stopHard()
		stopCall()
		mu.Lock()
		closed = true
		if timer != nil {
			timer.Stop()
		}
		mu.Unlock()
		cancel()
	}
}

func NewFirstDiagnosisModelBudget(limits diagnosisprep.Budget, inputPerCall, outputPerCall int64, observe func(diagnosisprep.ModelUsage) error) (*FirstDiagnosisModelBudget, error) {
	if limits.ModelRequests < 1 || limits.InputTokens < 1 || limits.OutputTokens < 1 || limits.CostUSDMicros != 0 ||
		inputPerCall < 4096 || inputPerCall > 4<<20 || outputPerCall < 1 || outputPerCall > inputPerCall ||
		inputPerCall > limits.InputTokens || outputPerCall > limits.OutputTokens || observe == nil {
		return nil, ErrFirstDiagnosisModelBudget
	}
	return &FirstDiagnosisModelBudget{callGate: make(chan struct{}, 1), limits: limits, inputPerCall: inputPerCall, outputPerCall: outputPerCall, usage: diagnosisprep.ModelUsage{UsageKnown: true}, observe: observe, retryDelays: firstDiagnosisModelRetryDelays, rateLimitDelays: firstDiagnosisRateLimitRetryDelays, guard: modelguard.NewList()}, nil
}

// 준비에서 실행으로 넘어가도 정책과 호출 gate 하나를 공유한다.
// URL 저널은 위임 총량에서 회차 전체를 이미 예약한 상태다.
// transport가 승인 원장을 소유하고, 이 어댑터는 송신 전 회차 예약을 저장한다.
// 검증된 실제 비용만 복사하며 두 원장의 금액을 더하지 않는다.
func NewFirstDiagnosisOpenRouterBudget(limits diagnosisprep.Budget, inputPerCall, outputPerCall int64, manifestPath string, observe func(diagnosisprep.ModelUsage) error) (*FirstDiagnosisModelBudget, error) {
	p, err := llmpolicy.LoadOpenRouterManifestFile(manifestPath)
	return newFirstDiagnosisOpenRouterBudget(limits, inputPerCall, outputPerCall, manifestPath, p, err, observe)
}

// NewFirstDiagnosisOpenRouterRunBudget은 제품 URL 진단 회차 하나의 예산이다. v4 승인은 점검(run = 회차 참조)마다
// 장부를 따로 세고(llmpolicy.LoadOpenRouterManifestFileForRun), v1~v3 승인은 위와 같이 승인 하나를 누적해 센다.
func NewFirstDiagnosisOpenRouterRunBudget(limits diagnosisprep.Budget, inputPerCall, outputPerCall int64, manifestPath, run string, observe func(diagnosisprep.ModelUsage) error) (*FirstDiagnosisModelBudget, error) {
	if run == "" {
		return nil, ErrFirstDiagnosisModelBudget
	}
	p, err := llmpolicy.LoadOpenRouterManifestFileForRun(manifestPath, run)
	if err == nil && p.PerRunTotals() {
		// 제품 설치(v4) 점검은 첫 호출 전에 단가 상한을 재조회 단가 × 1.5로 다시 정한다. 다시 읽지 못하면 설치 상한으로
		// 진행하고 그 사실이 회차 기록(price_caps)에 남는다(llmpolicy/openrouter_price_requote.go). v1~v3은 부르지 않는다.
		ctx, cancel := context.WithTimeout(context.Background(), firstDiagnosisPriceRequoteTimeout)
		requoteErr := p.ApplyRunPriceRequote(ctx, firstDiagnosisOpenRouterEndpoints, time.Now())
		cancel()
		if requoteErr != nil {
			return nil, ErrFirstDiagnosisModelBudget
		}
	}
	return newFirstDiagnosisOpenRouterBudget(limits, inputPerCall, outputPerCall, manifestPath, p, err, observe)
}

// firstDiagnosisOpenRouterEndpoints는 v4 점검의 단가 재조회 방법이다(시험이 바꾼다).
var firstDiagnosisOpenRouterEndpoints llmpolicy.OpenRouterEndpointsFetcher = llmpolicy.FetchOpenRouterEndpoints

// firstDiagnosisPriceRequoteTimeout은 점검 시작 때 단가 재조회 전체 시간 상한이다. 넘으면 설치 상한으로 진행한다.
const firstDiagnosisPriceRequoteTimeout = 15 * time.Second

func newFirstDiagnosisOpenRouterBudget(limits diagnosisprep.Budget, inputPerCall, outputPerCall int64, manifestPath string, p *llmpolicy.OpenRouterPolicy, err error, observe func(diagnosisprep.ModelUsage) error) (*FirstDiagnosisModelBudget, error) {
	if err != nil || p.CheckAvailable() != nil {
		return nil, ErrFirstDiagnosisModelBudget
	}
	m := p.Limits()
	if limits.CostUSDMicros <= 0 || limits.CostUSDMicros > m.CostMicros || limits.ModelRequests > m.Requests || limits.InputTokens > m.InputTokens || limits.OutputTokens > m.OutputTokens || inputPerCall != m.InputPerCall || outputPerCall > m.OutputPerCall {
		return nil, ErrFirstDiagnosisModelBudget
	}
	localLimits := limits
	localLimits.CostUSDMicros = 0
	b, err := NewFirstDiagnosisModelBudget(localLimits, inputPerCall, outputPerCall, observe)
	if err != nil {
		return nil, err
	}
	b.limits, b.external, b.manifestPath, b.externalBase = limits, p, manifestPath, p.Snapshot()
	return b, nil
}

// 같은 회차의 Planner/Worker가 겹쳐도 미확인 사용량을 실패로 오인하지 않는다.
// 예약 전부터 결과 사용량의 동기 영속 확인까지 한 호출만 gate를 보유한다.
// 대기 취소는 예약이나 모델 호출을 만들지 않으며 실제 unknown latch는 해제하지 않는다.
// ConfigureConcurrency는 동시 모델 호출 수를 정한다(C32, P3 결정안 C28 결정 2). 첫 호출 전에 한 번만 바꾼다.
// 호출별 예약·정산과 호출 칸 대조가 있어 gate를 넓혀도 회계가 갈리지 않는다. OpenRouter는 승인 max_concurrent를
// 넘지 못하고, 로컬 모델은 코드에 동시 호출 상한이 없어 1만 받는다(설치 결정안 2-4).
func (b *FirstDiagnosisModelBudget) ConfigureConcurrency(n int) error {
	if b == nil || n < 1 {
		return ErrFirstDiagnosisModelBudget
	}
	if b.external == nil && n != 1 || b.external != nil && int64(n) > b.external.Limits().MaxConcurrent {
		return ErrFirstDiagnosisModelBudget
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.usage.Requests != 0 || b.inflight != 0 || len(b.callGate) != 0 {
		return ErrFirstDiagnosisModelBudget
	}
	b.callGate = make(chan struct{}, n)
	return nil
}

// firstDiagnosisProviderCooldown은 쉬는 상태를 읽고 기다리는 데 쓰는 외부 정책의 두 함수다(시험이 바꿔 끼운다).
type firstDiagnosisProviderCooldown interface {
	CooldownUntil() time.Time
	AwaitCooldown(context.Context) (func(), error)
}

// awaitProviderCooldown은 외부 제공자 정책이 연속 일시 오류로 쉬는 중이면 쉬는 시간이 끝날 때까지 기다린다
// (llmpolicy/openrouter_cooldown.go). 돌려준 release는 호출이 끝나면 부른다. 기다리다 문맥이 끝나면 오류를 돌려주고,
// 아직 쉬는 중이면 쉬는 시간이 끝나는 때에 wake를 한 번 부른다: 그 호출을 낸 Planner가 다음 알림·heartbeat(600초)까지
// 쉬지 않게 한다. 로컬 모델 경로(external 없음)는 쉬지 않는다.
func (b *FirstDiagnosisModelBudget) awaitProviderCooldown(ctx context.Context, wake func()) (func(), error) {
	if b == nil || b.external == nil && b.cooldown == nil {
		return func() {}, nil
	}
	var provider firstDiagnosisProviderCooldown = b.external
	if b.cooldown != nil {
		provider = b.cooldown
	}
	if until := provider.CooldownUntil(); !until.IsZero() {
		log.Printf("[first-diagnosis] 모델 제공자 연속 일시 오류로 쉬는 중, 약 %d초 뒤 시험 호출", int(time.Until(until).Seconds())+1)
	}
	release, err := provider.AwaitCooldown(ctx)
	if err != nil {
		if until := provider.CooldownUntil(); !until.IsZero() && wake != nil {
			time.AfterFunc(time.Until(until), wake)
		}
		return func() {}, err
	}
	return release, nil
}

func (b *FirstDiagnosisModelBudget) acquireCall(ctx context.Context) (func(), error) {
	if b == nil || b.callGate == nil || ctx == nil {
		return nil, ErrFirstDiagnosisModelBudget
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case b.callGate <- struct{}{}:
	}
	release := func() { <-b.callGate }
	if err := ctx.Err(); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

func (*FirstDiagnosisModelBudget) String() string {
	return "server.FirstDiagnosisModelBudget[protected]"
}

// retryable은 실패한 호출을 새 예약으로 다시 보내도 되는지다: 이 예산과 외부 승인 정책이 막히지 않았다(일시 오류는
// 정산 뒤에도 막히지 않고, 설정 오류·회계 불일치·연속 일시 오류 상한은 막힌다).
func (b *FirstDiagnosisModelBudget) retryable() bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	// transport 상태는 예약·대조와 같은 출처로 읽는다(externalSnapshot).
	return !b.blocked && (b.external == nil || !b.externalSnapshot().Blocked)
}

// closesExploration은 탐색의 모델 호출 실패를 예산 종료로 다룰지 본다: 승인 예산 한도에 닿았거나 회계가 막혔다.
// 예산이 없는 경로(nil)는 예전처럼 예산 종료 판정에 맡긴다.
func (b *FirstDiagnosisModelBudget) closesExploration() bool {
	if b == nil {
		return true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.limitReached || b.blocked
}

// LimitReached는 이 회차에서 승인 모델 예산으로 다음 호출을 더 받을 수 없게 됐는지 본다: 승인 예산 칸이 모자라 예약을 거부한
// 적이 있거나, 외부 승인이 연속 일시 오류 상한으로 잠겼다(noteTransientLockLocked). 막힘(사용량 불명·정책 차단)은 들지 않는다.
func (b *FirstDiagnosisModelBudget) LimitReached() bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.limitReached && !b.blocked
}

// LimitCause는 처음 닿은 승인 예산 칸의 진단 로그 사유와 그 시각이다. 닿지 않았거나 회계가 막혔으면 빈 값이다.
func (b *FirstDiagnosisModelBudget) LimitCause() (string, time.Time) {
	if b == nil {
		return "", time.Time{}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.limitReached || b.blocked {
		return "", time.Time{}
	}
	return b.limitReason, b.limitAt
}

// firstDiagnosisModelTransientLimitCause는 외부 모델 승인이 연속 일시 오류 상한(C06, 설치 승인 max_consecutive_transient_errors)
// 으로 잠겨 이 회차에서 모델을 더 부를 수 없게 된 실행 상한의 원인(진단 로그 사유)이다. 마감 사유는 다른 승인 예산 칸처럼
// budget_limited다. 취약점 없음이 아니고, 끝내지 못한 intent·목표는 미완료·미결로 남는다.
const firstDiagnosisModelTransientLimitCause = "model_transient_limit"

// noteTransientLockLocked는 외부 승인이 연속 일시 오류 상한만으로 잠겼는지 본다(b.mu를 쥔 채). 잠겼으면 참이다. 잠김은 풀리지
// 않으므로(잠긴 뒤 새 호출은 예약 전에 거절되어 정상 응답이 올 길이 없다) 처음 본 때 승인 예산 한도처럼 실행 상한으로
// 표시한다. 이미 다른 칸에 닿았으면 먼저 닿은 원인을 그대로 둔다. 다른 원인의 막힘(회계·정책)은 실행 상한이 아니다.
//
// 왜(D 회차 2026-12-12 VAmPI): 잠긴 뒤 Planner가 심장박동마다 깨어 예약 전에 사건 없이 거절됐고, 실행 상한이 아니라서 마감
// 길이 없어 시간 상한(7200초)까지 100분 서 있었다.
func (b *FirstDiagnosisModelBudget) noteTransientLockLocked() bool {
	if b.external == nil {
		return false
	}
	if snap := b.externalSnapshot(); !snap.Blocked || !snap.TransientLimited {
		return false
	}
	if !b.limitReached {
		b.limitReached, b.limitReason, b.limitAt = true, firstDiagnosisModelTransientLimitCause, time.Now()
	}
	return true
}

// modelBudgetLimitReason은 예약을 받지 못한 승인 예산 칸이다. 여러 칸이 함께 모자라면 요청 수 → 입력 → 출력 → 비용 순으로 하나다.
func modelBudgetLimitReason(requests, input, output, cost bool) string {
	switch {
	case requests:
		return "request_limit"
	case input:
		return "token_limit"
	case output:
		return "output_limit"
	case cost:
		return "cost_limit"
	}
	return ""
}

// CallsLeft는 이 회차 모델 호출 상한에서 남은 호출 수다(예약한 호출도 쓴 것으로 센다). 진단 Planner 상황 입력의 회차 예산
// 안내에만 쓴다(작업 84 2바퀴). 예산이 없거나 상한이 없으면 모른다.
func (b *FirstDiagnosisModelBudget) CallsLeft() (uint64, bool) {
	if b == nil {
		return 0, false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.limits.ModelRequests <= 0 {
		return 0, false
	}
	return uint64(max(b.limits.ModelRequests-b.usage.Requests, 0)), true
}

func (b *FirstDiagnosisModelBudget) Snapshot() diagnosisprep.ModelUsage {
	if b == nil {
		return diagnosisprep.ModelUsage{}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.usage
}

// 기본 SDK 재시도를 끄고 같은 정책을 준비·실행의 모든 provider가 공유한다.
func (b *FirstDiagnosisModelBudget) checkConfig(c agent.Config) error {
	if b == nil {
		return nil
	}
	if c.Format != llm.FormatOpenAI || c.Stream || c.ContextWindowK <= 0 || int64(c.ContextWindowK)*1024 != b.inputPerCall ||
		c.MaxTokens <= 0 || int64(c.MaxTokens) > b.outputPerCall || c.Proxy != "" ||
		(c.MaxTokensField != "" && c.MaxTokensField != "max_tokens") {
		return ErrFirstDiagnosisModelBudget
	}
	return nil
}

// firstDiagnosisReservedInput은 호출 하나의 입력 예약이다. 텍스트·도구 JSON의 바이트 수에 provider framing 여유를 더한
// 값(입력 토큰의 상한)과 모델 context(provider의 context pin, 설치자가 검증한 실제 서버 상한) 중 작은 값이다. 모델이 처리해
// 청구하는 입력은 context를 넘지 못하므로 이 값도 실제 사용의 상한이다. context를 넘는 요청인지는 제공자가 판정한다(대화 압축이
// 실제 토큰 수로 그 전에 줄인다).
func firstDiagnosisReservedInput(wireBytes int, inputPerCall int64) int64 {
	if n := int64(wireBytes) + firstDiagnosisFramingTokens; n < inputPerCall {
		return n
	}
	return inputPerCall
}

// reserve는 호출 하나를 예약한다. 예산 검사는 정산 사용량이 아니라 예약 합계(정산된 호출과 진행 중 호출의 예약)로
// 하므로 진행 중 호출이 있다는 이유만으로는 거부하지 않는다. 거부는 예산 부족·막힘(C05에 남긴 경우)·설정 위반이다.
func (b *FirstDiagnosisModelBudget) reserve(ctx context.Context, cfg agent.Config, req *llm.CompletionRequest) (*firstDiagnosisModelCall, error) {
	if ctx == nil || b == nil {
		return nil, ErrFirstDiagnosisModelBudget
	}
	if b.admission != nil {
		if err := b.admission(ctx); err != nil {
			return nil, err
		}
	}
	if ctx.Err() != nil || req == nil || b.checkConfig(cfg) != nil {
		return nil, ErrFirstDiagnosisModelBudget
	}
	if req.MaxTokens <= 0 || int64(req.MaxTokens) > b.outputPerCall {
		req.MaxTokens = int(b.outputPerCall)
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return nil, ErrFirstDiagnosisModelBudget
	}
	reserveInput := firstDiagnosisReservedInput(len(raw), b.inputPerCall)
	// 보내기 전 검사: 보낼 요청(system · messages · tools)에 보호 값이 있으면 예약하지 않고 보내지 않는다. 기록기(llmrec)
	// 켜짐과 상관없이 돈다.
	if err := b.screenModelInput(ctx, raw); err != nil {
		clear(raw)
		return nil, err
	}
	clear(raw)
	var cost int64
	if b.external != nil {
		// 비용 예약도 입력 예약(요청 크기 상한)으로 견적한다(C28 결정 1).
		cost, err = b.external.QuoteInput(reserveInput, int64(req.MaxTokens))
		if err != nil {
			return nil, ErrFirstDiagnosisModelBudget
		}
	}
	// 승인 예산에 닿아 거절한 예약은 보내기 전이라 transport 기록(model_request_started·denied)이 없다. 잠금을 푼 뒤 사유를
	// 진단 로그에 남긴다(12/2 NodeGoat: 비용 상한 뒤 거절 9번이 기록 없이 model_error로만 보였다). 내용은 남기지 않는다.
	var denied string
	defer func() {
		if denied != "" {
			_ = diagnosticlog.Emit(ctx, diagnosticlog.Event{Component: "server", Event: "model_request_denied", Stage: "model_call", Status: "denied", ReasonCode: denied, Role: diagnosticlog.RoleFrom(ctx), ReservedInputTokens: reserveInput, ReservedOutputTokens: int64(req.MaxTokens), ReservedCostMicros: cost})
		}
	}()
	b.mu.Lock()
	defer b.mu.Unlock()
	if ctx.Err() != nil || b.targetDrain != nil && b.targetDrain.admit() != nil {
		return nil, ErrFirstDiagnosisModelBudget
	}
	if b.blocked {
		return nil, ErrFirstDiagnosisModelBudget
	}
	// 연속 일시 오류 상한으로 잠긴 승인은 새 호출을 보내지 않는다. 예약하지 않고 거절하므로 회계는 그대로 알고 있다.
	// 그대로 보내면 transport가 정책 거부로 돌려주고 그 호출이 회계 막힘으로 남아 실행 전체가 결과 불명이 된다.
	// 잠김은 풀리지 않으므로 승인 예산 한도처럼 실행 상한으로 다룬다(noteTransientLockLocked).
	if b.noteTransientLockLocked() {
		denied = firstDiagnosisModelTransientLimitCause
		return nil, fmt.Errorf("%w: %w", ErrFirstDiagnosisModelBudget, agent.ErrE2HTTPModelBudgetLimited)
	}
	if reason := modelBudgetLimitReason(b.usage.Requests >= b.limits.ModelRequests,
		reserveInput > b.limits.InputTokens-uncachedInput(b.usage)-b.inflightInput,
		int64(req.MaxTokens) > b.limits.OutputTokens-b.usage.OutputTokens-b.inflightOutput,
		cost > b.limits.CostUSDMicros-b.usage.CostUSDMicros-b.inflightCost); reason != "" {
		// 승인 예산이 다음 호출을 받을 만큼 남지 않았다. 막힘(불명·정책)과 달리 실행 실패가 아니라 마감 사유다. Worker가 이
		// 거절을 일반 실패가 아니라 모델 예산 마감으로 남기게 agent 사유를 함께 싣는다.
		if !b.limitReached {
			b.limitReason, b.limitAt = reason, time.Now()
		}
		b.limitReached = true
		denied = reason
		return nil, fmt.Errorf("%w: %w", ErrFirstDiagnosisModelBudget, agent.ErrE2HTTPModelBudgetLimited)
	}
	call := &firstDiagnosisModelCall{input: reserveInput, output: int64(req.MaxTokens), cost: cost}
	b.usage.Requests++
	b.usage.ReservedInputTokens += call.input
	b.usage.ReservedOutputTokens += call.output
	b.usage.ReservedCostUSDMicros += call.cost
	b.inflightInput += call.input
	b.inflightOutput += call.output
	b.inflightCost += call.cost
	if b.external != nil {
		call.slot = &llmpolicy.OpenRouterCall{}
		call.result = call.slot.Result
	}
	b.inflight++
	b.usage.UsageKnown = false
	// 진행 중 예약을 포함한 합계를 남긴다. 재시작 때 닫히지 않은 예약은 예약한 양을 쓴 것으로 센다.
	if b.observe(b.usage) != nil {
		b.blocked = true
		return nil, ErrFirstDiagnosisModelBudget
	}
	return call, nil
}

// failedCallBounded는 실패한 호출을 예약 상한으로 정산해도 되는지 본다. 호출이 성공했는데 사용량이 예약을
// 넘거나 형식이 틀리면 상한을 믿을 수 없어 막는다. 로컬 모델 정책이 막은 요청과 외부 제공자 정책이 막힌 상태도
// 막는다(통제 경계 사건이지 일시 실패가 아니다). 외부 제공자의 일시 오류 구분은 C06에서 한다.
// externalAccountingBlocked는 외부 승인이 회계를 믿을 수 없는 원인으로 막혔는지 본다. 연속 일시 오류 상한(C06)만으로
// 잠긴 것은 제공자가 처리하지 않은 호출이 이어진 것이라 실패 호출을 예약량으로 정산할 수 있다.
func (b *FirstDiagnosisModelBudget) externalAccountingBlocked() bool {
	if b.external == nil {
		return false
	}
	snap := b.externalSnapshot()
	return snap.Blocked && !snap.TransientLimited
}

// externalSnapshot은 transport 상태를 읽는다(externalUsage가 있으면 그것, 대조와 같은 출처).
func (b *FirstDiagnosisModelBudget) externalSnapshot() llmpolicy.OpenRouterUsage {
	if b.externalUsage != nil {
		return b.externalUsage()
	}
	return b.external.Snapshot()
}

func failedCallBounded(callErr error, externalBlocked bool) bool {
	if callErr == nil || externalBlocked || errors.Is(callErr, llmpolicy.ErrRequestBlocked) || errors.Is(callErr, llmpolicy.ErrClientOptions) {
		return false
	}
	return true
}

// uncachedInput은 회차 입력 토큰 상한이 세는 입력이다: 정산한 입력에서 캐시 읽기 몫을 뺀 값.
// 왜 캐시 읽기를 빼는가(2026-12-04 사용자 결정 뒤 민준 판단): 이 상한은 #323(d978293a, 11/08)이 OpenRouter 승인
// manifest의 요청 수·출력·비용 상한과 함께 둔 사용량 예산이다. 캐시 읽기는 제공자가 앞 요청의 같은 앞부분을 다시 계산하지
// 않은 입력이고, 그 청구는 비용 상한(max_cost_usd_micros)이 제공자가 보고한 실제 비용으로 이미 센다. 가중치(캐시 몫 × 비율)로
// 남기면 제공자·날마다 다른 캐시 단가 비율을 상수로 박아 비용 상한을 한 번 더 근사하게 된다. 그래서 캐시 읽기는 빼고 비캐시
// 입력만 센다(12/4 crAPI: 입력 1,986만 중 캐시 읽기가 93%라 비용 상한보다 먼저 20M 상한에 닿아 끝남).
// 예약(진행 중 호출)은 캐시 몫을 미리 알 수 없어 지금처럼 요청 전체 크기로 잡는다.
func uncachedInput(u diagnosisprep.ModelUsage) int64 { return u.InputTokens - u.CacheReadInputTokens }

// reportedWithinReservation은 실패한 호출이 함께 보고한 사용량이 예약 안인지 본다. 보고 값이 예약보다 크면
// 예약을 상한으로 쓴 근거(요청 크기·max_tokens)가 깨진 것이므로 예약량으로 정산하지 않고 막는다.
// 보고 값이 없으면(0) 예약량으로 정산한다.
func reportedWithinReservation(usage llm.Usage, reservedInput int64, outputLimit int) bool {
	return usage.InputTokens >= 0 && usage.OutputTokens >= 0 && usage.CacheReadTokens >= 0 && usage.CacheWriteTokens >= 0 &&
		int64(usage.InputTokens) <= reservedInput && usage.OutputTokens <= outputLimit
}

// addExternal은 호출 칸 하나의 transport 결과를 정산 합계에 더한다. 예약 전에 거부된 호출은 transport도 세지 않는다.
func (b *FirstDiagnosisModelBudget) addExternal(r llmpolicy.OpenRouterCallResult) {
	s := &b.externalSum
	if r.Reserved {
		s.Requests++
		s.ReservedInputTokens += r.ReservedInputTokens
		s.ReservedOutputTokens += r.ReservedOutputTokens
		s.ReservedCostMicros += r.ReservedCostMicros
	}
	if r.Succeeded {
		s.InputTokens += r.InputTokens
		s.CacheReadInputTokens += r.CacheReadInputTokens
		s.OutputTokens += r.OutputTokens
		s.CostMicros += r.CostMicros
	}
}

// externalReconciled는 이 예산을 만든 뒤 transport에서 늘어난 예약·사용량이 호출 칸으로 정산한 합계와 같은지 본다.
func (b *FirstDiagnosisModelBudget) externalReconciled() bool {
	read := b.external.Snapshot
	if b.externalUsage != nil {
		read = b.externalUsage
	}
	now, base, sum := read(), b.externalBase, b.externalSum
	return now.Requests-base.Requests == sum.Requests &&
		now.ReservedInputTokens-base.ReservedInputTokens == sum.ReservedInputTokens &&
		now.ReservedOutputTokens-base.ReservedOutputTokens == sum.ReservedOutputTokens &&
		now.ReservedCostMicros-base.ReservedCostMicros == sum.ReservedCostMicros &&
		now.InputTokens-base.InputTokens == sum.InputTokens &&
		now.CacheReadInputTokens-base.CacheReadInputTokens == sum.CacheReadInputTokens &&
		now.OutputTokens-base.OutputTokens == sum.OutputTokens &&
		now.CostMicros-base.CostMicros == sum.CostMicros
}

// settle은 호출 하나의 예약을 닫는다. 뒤에 시작한 호출이 먼저 끝나도 각자 자기 예약으로 정산한다.
func (b *FirstDiagnosisModelBudget) settle(call *firstDiagnosisModelCall, usage llm.Usage, callErr error) error {
	if b == nil || call == nil {
		return ErrFirstDiagnosisModelBudget
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if call.closed {
		// 같은 예약을 두 번 닫으면 회계를 믿을 수 없다.
		b.blocked = true
		b.usage.UsageKnown = false
		return ErrFirstDiagnosisModelBudget
	}
	call.closed = true
	b.inflight--
	b.inflightInput -= call.input
	b.inflightOutput -= call.output
	b.inflightCost -= call.cost
	outputLimit := int(call.output)
	known := callErr == nil && usage.InputTokens > 0 && usage.OutputTokens >= 0 &&
		int64(usage.InputTokens) <= call.input && usage.OutputTokens <= outputLimit &&
		usage.CacheReadTokens >= 0 && usage.CacheReadTokens <= usage.InputTokens && usage.CacheWriteTokens >= 0
	// cached는 정산할 입력 가운데 캐시 읽기 몫이다. 외부 모델은 transport가 확인한 값, 로컬 모델은 SDK가 받은 값이다.
	cached := int64(usage.CacheReadTokens)
	unbilled := false
	// reportedFailure는 SDK 쪽에서 실패했지만 transport가 정상 응답의 사용량을 확인한 호출이다(reported가 그 값).
	reportedFailure := false
	var reported llmpolicy.OpenRouterCallResult
	if b.external != nil {
		var r llmpolicy.OpenRouterCallResult
		if call.result != nil {
			r = call.result()
		}
		b.addExternal(r)
		// 보내지 않았거나(transport가 예약하지 않음: 보내기 전 거부) 제공자가 처리하지 않았다고 응답으로 확인한(429)
		// 실패 호출은 청구가 없다. 예약량을 쓴 것으로 세지 않는다(C05 보완, 2026-11-14 실측).
		unbilled = callErr != nil && !r.Succeeded && (!r.Reserved || r.NotBilled)
		// 이 SDK 응답은 이 호출 칸에 남은 transport 결과(정상 응답 하나)와 정확히 같아야 한다. 다른 호출의 누적 값은
		// 보지 않는다.
		known = known && r.Succeeded && r.InputTokens == int64(usage.InputTokens) && r.OutputTokens == int64(usage.OutputTokens) && r.CostMicros >= 0 && r.CostMicros <= call.cost &&
			r.CacheReadInputTokens >= 0 && r.CacheReadInputTokens <= r.InputTokens
		cached = r.CacheReadInputTokens
		if known {
			b.usage.CostUSDMicros += r.CostMicros
		}
		// 실패한 호출이라도 transport가 이 호출 칸의 정상 응답 사용량을 확인했고 예약 안이면 실제 사용량을 안다.
		reportedFailure = callErr != nil && r.Succeeded && r.InputTokens >= 0 && r.InputTokens <= call.input &&
			r.CacheReadInputTokens >= 0 && r.CacheReadInputTokens <= r.InputTokens && r.OutputTokens >= 0 && r.OutputTokens <= call.output && r.CostMicros >= 0 && r.CostMicros <= call.cost
		reported = r
	}
	switch {
	case known:
		b.usage.InputTokens += int64(usage.InputTokens)
		b.usage.CacheReadInputTokens += cached
		b.usage.OutputTokens += int64(usage.OutputTokens)
	case reportedFailure && failedCallBounded(callErr, b.externalAccountingBlocked()):
		// transport가 정상 응답의 사용량·비용을 확인했는데 SDK 쪽에서 실패한 호출(응답 해석·도구 호출 검사 실패 등)은
		// 실제 사용량이 알려져 있다. 예약량이 아니라 그 값으로 정산한다(12/2 NodeGoat: 200 응답 두 건을 예약량으로 세어
		// 약 $0.065를 더 셈 → 비용 상한에 그만큼 먼저 닿음). 호출 자체는 실패라 아래에서 예산 오류를 돌려준다.
		b.usage.InputTokens += reported.InputTokens
		b.usage.CacheReadInputTokens += reported.CacheReadInputTokens
		b.usage.OutputTokens += reported.OutputTokens
		b.usage.CostUSDMicros += reported.CostMicros
	case unbilled && !b.externalAccountingBlocked() && usage == (llm.Usage{}):
		// 사용량 0으로 닫는다. 예약만 풀리고 사용량을 모르는 호출로 세지 않는다.
	case failedCallBounded(callErr, b.externalAccountingBlocked()) && reportedWithinReservation(usage, call.input, outputLimit):
		// 실패한 호출은 예약한 양을 쓴 것으로 센다(P3 결정안 C05). 재시도가 꺼져 있어 예약 하나에 HTTP 요청은
		// 하나이고, 입력 크기·max_tokens·가격 상한을 호출 전에 검사했으므로 이 값이 실제 사용의 상한이다.
		// 예약량을 정산 사용량에 넣으므로 다음 호출의 예산 검사(정산 사용량 + 진행 중 예약)에서 상한은 넓어지지 않는다.
		b.usage.InputTokens += call.input
		b.usage.OutputTokens += call.output
		b.usage.CostUSDMicros += call.cost
		b.usage.UnknownUsageCalls++
	default:
		b.blocked = true
	}
	// 진행 중 호출이 없으면 transport 누적 값이 호출 칸으로 정산한 합계와 같아야 한다. 칸 없이 나간 요청이나 어긋난
	// 회계가 있으면 예산 보장이 깨진 것이라 이 승인으로 새 호출을 막는다(C28 결정 2).
	if b.external != nil && b.inflight == 0 && !b.externalReconciled() {
		b.blocked = true
	}
	// 이 호출로 외부 승인이 연속 일시 오류 상한에 잠겼으면 다음 예약을 기다리지 않고 지금 실행 상한으로 표시한다. 그래야 Worker가
	// 같은 intent를 모델 오류 재시도로 다시 돌리지 않고, Planner가 새 라운드를 시작하지 않으며, 감독자가 진행 중 작업이 끝나는
	// 대로 budget_limited로 마감한다.
	if !b.blocked {
		b.noteTransientLockLocked()
	}
	// 모든 예약이 정산됐고 막힘이 없을 때만 사용량을 안다. 진행 중 호출이 남아 있으면 아직 모른다.
	b.usage.UsageKnown = !b.blocked && b.inflight == 0
	if b.observe(b.usage) != nil {
		b.blocked = true
		b.usage.UsageKnown = false
		return ErrFirstDiagnosisModelBudget
	}
	if !known {
		return ErrFirstDiagnosisModelBudget
	}
	return nil
}
