package llmpolicy

import (
	"context"
	"sync"
)

// OpenRouterStatus는 호출 하나가 OpenRouter에서 받은 HTTP 상태 숫자만 담는 칸이다. 제공자 감싸기가 HTTP 오류를
// ErrOpenRouterProvider 하나로 바꾸므로, 호출 기록(llmrec 기록 전용 감싸기)이 401·429·5xx를 가르려면 상태가 따로 와야
// 한다. 본문·헤더·오류 글은 담지 않는다. 칸을 붙인 문맥에서만 쓰이고, 없으면 transport는 아무것도 하지 않는다.
type OpenRouterStatus struct {
	mu     sync.Mutex
	status int
}

type openRouterStatusKey struct{}

// WithOpenRouterStatus는 요청 문맥에 상태 칸을 붙인다.
func WithOpenRouterStatus(ctx context.Context, s *OpenRouterStatus) context.Context {
	return context.WithValue(ctx, openRouterStatusKey{}, s)
}

// ObserveOpenRouterHTTPStatus는 문맥에 상태 칸이 있으면 받은 HTTP 상태를 남긴다. 없으면 아무것도 하지 않는다.
// OpenRouter transport가 응답을 받을 때 부른다.
func ObserveOpenRouterHTTPStatus(ctx context.Context, status int) {
	if ctx == nil {
		return
	}
	s, _ := ctx.Value(openRouterStatusKey{}).(*OpenRouterStatus)
	s.observe(status)
}

// observe는 받은 응답의 상태를 남긴다(재시도가 꺼져 있어 호출 하나에 요청 하나지만, 여럿이면 마지막 것).
func (s *OpenRouterStatus) observe(status int) {
	if s == nil || status < 100 || status > 599 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status = status
}

// HTTPStatus는 받은 HTTP 상태다. 응답을 받지 못했으면 0이다.
func (s *OpenRouterStatus) HTTPStatus() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}
