package llmpolicy

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/Autumn-27/artex/internal/diagnosticlog"
)

// OpenRouterCall은 호출 하나의 transport 결과 칸이다(P3 결정안 C28 결정 2). 모델 예산이 호출마다 만들어 요청
// 문맥에 붙이면 transport가 그 호출의 예약·실제 사용량을 여기에만 남긴다. 공유 누적 값의 차이로 대조하지 않으므로
// 겹친 호출도 호출별로 가른다. 한 칸은 HTTP 요청 하나에만 쓴다(재시도가 꺼져 있어 예약 하나에 요청 하나다).
type OpenRouterCall struct {
	mu     sync.Mutex
	used   bool
	result OpenRouterCallResult
}

// OpenRouterCallResult는 호출 하나의 transport 결과다.
type OpenRouterCallResult struct {
	// Reserved는 transport가 승인 예약을 만들고 송신을 시도했다는 뜻이다. 예약 전에 거부됐으면 false다.
	Reserved bool
	// Succeeded는 사용량·비용을 확인한 정상 응답이다.
	Succeeded bool
	// NotBilled는 제공자가 처리하지 않았다고 응답으로 확인한 실패(요청 한도 429)다. 사용량 0으로 정산했다.
	NotBilled bool
	// Rejected는 제공자가 요청 내용을 거부한 실패(400·413·422)다. 같은 요청을 다시 보내도 같은 결과라 다시 보내지 않는다.
	// 청구는 확인하지 않았으므로 예약량을 쓴 것으로 둔다.
	Rejected bool
	// ContextOverflow는 그 거부가 요청이 모델 context를 넘는다는 뜻이라는 표시다(413, 또는 거부 본문의 오류 문구가 context
	// 초과). 원문은 남기지 않는다. 모델 예산이 이 표시를 보고 하네스에 압축 뒤 다시 보낼 수 있는 오류를 넘긴다.
	ContextOverflow bool
	// TimedOut은 송신 뒤 응답을 다 받기 전에 시간 상한(호출 시간 상한 또는 요청 문맥 기한)으로 끊겼다는 표시다. 누가 끊었는지는
	// 호출자가 자기 문맥으로 가른다(호출자가 먼저 끝냈으면 시간 초과가 아니라 취소다).
	TimedOut bool
	// RetryAfter는 요청 한도(429) 응답의 Retry-After 값이다(HasRetryAfter일 때만). 다시 보낼 때 기다릴 시간의 근거다.
	// ResponseCheck는 transport가 받은 200 응답을 모델 출력의 도구 호출 계약 위반으로 버렸을 때 그 검사 이름이고,
	// ResponseShape는 그 응답 모양이다(이름·모양만, 응답 글·인수 값·모델이 고른 이름은 싣지 않음). 모델 예산이 이 칸을 보고
	// 같은 요청을 다시 보내지 않고 고칠 점을 붙여 다시 묻는다(#1114가 agent 층 거부만 덮어 12/3 NodeGoat에서 transport가 버린
	// 응답 뒤 같은 요청이 그대로 다시 나갔다). 제공자 쪽 오류(응답·선택지 error, finish_reason 이상)는 싣지 않는다.
	ResponseCheck                                                 string
	ResponseShape                                                 *diagnosticlog.ResponseShape
	RetryAfter                                                    time.Duration
	HasRetryAfter                                                 bool
	ReservedInputTokens, ReservedOutputTokens, ReservedCostMicros int64
	InputTokens, OutputTokens, CostMicros                         int64
	// CacheReadInputTokens는 InputTokens 가운데 제공자가 캐시에서 읽었다고 보고한 입력이다(usage.prompt_tokens_details.cached_tokens).
	CacheReadInputTokens int64
}

type openRouterCallKey struct{}

// WithOpenRouterCall은 요청 문맥에 호출 칸을 붙인다.
func WithOpenRouterCall(ctx context.Context, c *OpenRouterCall) context.Context {
	return context.WithValue(ctx, openRouterCallKey{}, c)
}

func openRouterCallFrom(ctx context.Context) *OpenRouterCall {
	if ctx == nil {
		return nil
	}
	c, _ := ctx.Value(openRouterCallKey{}).(*OpenRouterCall)
	return c
}

// Result는 지금까지 남은 결과다.
func (c *OpenRouterCall) Result() OpenRouterCallResult {
	if c == nil {
		return OpenRouterCallResult{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.result
}

// claim은 칸을 첫 요청에만 내준다. 같은 칸으로 두 번째 요청이 오면 거부한다.
func (c *OpenRouterCall) claim() bool {
	if c == nil {
		return true
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.used {
		return false
	}
	c.used = true
	return true
}

func (c *OpenRouterCall) reserved(input, output, cost int64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.result.Reserved = true
	c.result.ReservedInputTokens, c.result.ReservedOutputTokens, c.result.ReservedCostMicros = input, output, cost
}

func (c *OpenRouterCall) notBilled() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.result.NotBilled = true
}

func (c *OpenRouterCall) retryAfter(d time.Duration) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.result.RetryAfter, c.result.HasRetryAfter = d, true
}

func (c *OpenRouterCall) rejected() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.result.Rejected = true
}

func (c *OpenRouterCall) contextOverflow() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.result.ContextOverflow = true
}

func (c *OpenRouterCall) responseRejected(check string, shape diagnosticlog.ResponseShape) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	shape.Tools = slices.Clone(shape.Tools)
	c.result.ResponseCheck, c.result.ResponseShape = check, &shape
}

func (c *OpenRouterCall) timedOut() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.result.TimedOut = true
}

func (c *OpenRouterCall) succeeded(input, cached, output, cost int64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.result.Succeeded = true
	c.result.InputTokens, c.result.OutputTokens, c.result.CostMicros, c.result.CacheReadInputTokens = input, output, cost, cached
}
