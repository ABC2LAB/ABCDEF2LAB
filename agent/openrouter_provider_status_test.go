package agent

import (
	"errors"
	"net/http"
	"testing"

	"github.com/Autumn-27/artex/llmpolicy"
	"github.com/Autumn-27/norma/llm"
)

// 제공자 감싸기는 HTTP 오류를 ErrOpenRouterProvider 하나로 바꾸지만, 호출 문맥의 상태 칸은 SDK를 지나 transport까지
// 간다. 기록 전용 감싸기(llmrec)가 401·429·5xx를 가르는 길이다(정책 transport는 상태 칸에 숫자를 남기고 거부한다).
func TestOpenRouterProviderKeepsHTTPStatusSlotThroughSDK(t *testing.T) {
	for _, status := range []int{401, 429, 503} {
		calls := 0
		c := &http.Client{Transport: openRouterSDKRT(func(r *http.Request) (*http.Response, error) {
			calls++
			llmpolicy.ObserveOpenRouterHTTPStatus(r.Context(), status)
			return nil, llmpolicy.ErrOpenRouterPolicy
		})}
		provider, err := openRouterSDKConfig().newOpenRouterProviderWithClient(c)
		if err != nil {
			t.Fatal(err)
		}
		slot := &llmpolicy.OpenRouterStatus{}
		ctx := llmpolicy.WithOpenRouterStatus(t.Context(), slot)
		_, _, _, err = provider.Complete(ctx, llm.CompletionRequest{MaxTokens: 100, Messages: []llm.Message{llm.UserText("synthetic")}})
		if !errors.Is(err, ErrOpenRouterProvider) || calls != 1 {
			t.Fatalf("status=%d: err=%v calls=%d", status, err, calls)
		}
		if got := slot.HTTPStatus(); got != status {
			t.Fatalf("status slot = %d, want %d", got, status)
		}
	}
}
