package llmpolicy

import (
	"errors"
	"fmt"
	"net/http"
	"testing"
)

// openRouterCachedReply는 prompt_tokens 가운데 cached만큼을 캐시 읽기로 보고하는 정상 응답이다(cached < 0이면 칸 없음).
func openRouterCachedReply(prompt, cached int64) string {
	details := ""
	if cached >= 0 {
		details = fmt.Sprintf(`,"prompt_tokens_details":{"cached_tokens":%d}`, cached)
	}
	return fmt.Sprintf(`{"model":"qwen/qwen3.6-35b-a3b","provider":"Fixture","choices":[{"message":{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":%d,"completion_tokens":2,"cost":0.000012%s}}`, prompt, details)
}

// 승인 장부의 입력 상한은 캐시 읽기를 뺀 입력만 센다(2026-12-04). 같은 입력 크기라도 캐시 읽기가 대부분이면 상한 안에서
// 훨씬 많은 호출이 나가고, 캐시가 없으면 지금처럼 상한에서 막힌다.
func TestOpenRouterInputCapCountsUncachedInput(t *testing.T) {
	const prompt = 4000
	for _, tc := range []struct {
		name   string
		cached int64
		sent   int
	}{
		// 예약(요청 바이트 + 4096)은 캐시를 모르니 전체로 잡고, 정산 뒤 캐시 아닌 몫만 남는다. 상한 5 × 4400 안에서
		// 캐시 없는 호출은 정산 4000씩이라 다섯 번 나간 뒤 여섯 번째 예약에서 막힌다.
		{"uncached", 0, 5},
		{"missing-details", -1, 5},
		{"mostly-cached", prompt - 100, 12},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := openRouterFixture(t)
			p.settleLedger = func(reserved, actual [3]int64) error { return nil }
			p.manifest.MaxRequests = 12
			p.manifest.MaxCostMicros = 10000000
			reserve := openRouterRequest().ContentLength + openRouterFramingTokens
			p.manifest.MaxInputTokens = 5 * (reserve + 100)
			hits := 0
			client := openRouterClient(p, openRouterRT(func(*http.Request) (*http.Response, error) {
				hits++
				return openRouterResponse(openRouterCachedReply(prompt, tc.cached)), nil
			}))
			var last error
			for i := 0; i < 12; i++ {
				resp, err := client.Do(openRouterRequest())
				if err != nil {
					last = err
					break
				}
				resp.Body.Close()
			}
			if hits != tc.sent {
				t.Fatalf("sent %d calls, want %d (last error %v)", hits, tc.sent, last)
			}
			if tc.sent < 12 && (!errors.Is(last, ErrOpenRouterPolicy) || p.Snapshot().FailureReason != "token_limit") {
				t.Fatalf("input cap not the stop reason: %v %q", last, p.Snapshot().FailureReason)
			}
			u := p.Snapshot()
			wantCached := int64(0)
			if tc.cached > 0 {
				wantCached = tc.cached * int64(tc.sent)
			}
			if u.InputTokens != prompt*int64(tc.sent) || u.CacheReadInputTokens != wantCached {
				t.Fatalf("usage input %d cached %d", u.InputTokens, u.CacheReadInputTokens)
			}
		})
	}
}

// 장부에는 캐시를 뺀 입력이 실제값으로 남는다. 캐시 몫이 prompt_tokens보다 크거나 음수면 사용량을 믿을 수 없어 받지 않는다.
func TestOpenRouterCachedInputSettlementAndInvalid(t *testing.T) {
	p := openRouterFixture(t)
	var settled [][2][3]int64
	p.settleLedger = func(reserved, actual [3]int64) error {
		settled = append(settled, [2][3]int64{reserved, actual})
		return nil
	}
	client := openRouterClient(p, openRouterRT(func(*http.Request) (*http.Response, error) {
		return openRouterResponse(openRouterCachedReply(10, 7)), nil
	}))
	resp, err := client.Do(openRouterRequest())
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if len(settled) != 1 || settled[0][1][0] != 3 || p.Snapshot().InputTokens != 10 || p.Snapshot().CacheReadInputTokens != 7 {
		t.Fatalf("settled %v usage %+v", settled, p.Snapshot())
	}
	for _, cached := range []int64{11, -1} {
		p := openRouterFixture(t)
		body := fmt.Sprintf(`{"model":"qwen/qwen3.6-35b-a3b","provider":"Fixture","choices":[{"message":{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2,"cost":0.000012,"prompt_tokens_details":{"cached_tokens":%d}}}`, cached)
		client := openRouterClient(p, openRouterRT(func(*http.Request) (*http.Response, error) { return openRouterResponse(body), nil }))
		if resp, err := client.Do(openRouterRequest()); !errors.Is(err, ErrOpenRouterPolicy) || resp != nil {
			t.Fatalf("cached %d accepted: %v", cached, err)
		}
		if u := p.Snapshot(); u.InputTokens != 0 || u.CacheReadInputTokens != 0 {
			t.Fatalf("cached %d counted: %+v", cached, u)
		}
	}
}
