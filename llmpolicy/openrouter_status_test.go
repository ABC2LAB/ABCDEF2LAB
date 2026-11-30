package llmpolicy

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

// 호출 기록(llmrec 기록 전용 감싸기)이 붙인 상태 칸에는 받은 HTTP 상태 숫자만 남고, 칸이 없으면 transport 결과가 같다.
func TestOpenRouterTransportObservesHTTPStatusOnlyIntoAttachedSlot(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		reply  string
		err    error
		want   int
	}{
		{name: "success", status: 200, reply: openRouterReply, want: 200},
		{name: "unauthorized", status: 401, want: 401},
		{name: "rate_limit", status: 429, want: 429},
		{name: "server_error", status: 503, want: 503},
		{name: "client_error", status: 400, want: 400},
		{name: "no_response", err: errors.New("connection reset"), want: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			send := func(ctx context.Context) error {
				tr := &openRouterTransport{policy: openRouterFixture(t), base: openRouterRT(func(*http.Request) (*http.Response, error) {
					if tc.err != nil {
						return nil, tc.err
					}
					reply := tc.reply
					if reply == "" {
						reply = "fixture-provider-error-body"
					}
					return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(reply)), Header: make(http.Header)}, nil
				})}
				resp, err := tr.RoundTrip(openRouterRequest().WithContext(ctx))
				if resp != nil {
					_ = resp.Body.Close()
				}
				return err
			}
			slot := &OpenRouterStatus{}
			withSlot := send(WithOpenRouterStatus(t.Context(), slot))
			if got := slot.HTTPStatus(); got != tc.want {
				t.Fatalf("observed status %d, want %d", got, tc.want)
			}
			// 칸이 없는 호출(llm_records 꺼진 설치)은 같은 결과다.
			if without := send(t.Context()); (without == nil) != (withSlot == nil) || (without != nil && !errors.Is(without, ErrOpenRouterPolicy)) {
				t.Fatalf("result changed by status slot: with=%v without=%v", withSlot, without)
			}
		})
	}
	var nilSlot *OpenRouterStatus
	nilSlot.observe(429)
	if nilSlot.HTTPStatus() != 0 {
		t.Fatal("nil slot must be inert")
	}
	ObserveOpenRouterHTTPStatus(context.Background(), 429)
}
