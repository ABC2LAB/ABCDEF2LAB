package diagnosticlog

import "testing"

// 입력 토큰의 캐시 읽기·비캐시 칸은 둘 다 비었거나 합이 input_tokens와 같아야 한다.
func TestCacheInputTokenFields(t *testing.T) {
	event := func(input, cached, uncached int64) Event {
		return Event{Component: "supervisor", Event: "run_summary", Stage: "result_storage", Status: "succeeded", InputTokens: input, CacheReadInputTokens: cached, UncachedInputTokens: uncached}
	}
	for _, e := range []Event{event(10, 0, 0), event(10, 7, 3), event(10, 0, 10), event(10, 10, 0)} {
		if !valid(e) {
			t.Fatalf("valid split refused: %+v", e)
		}
	}
	for _, e := range []Event{event(10, 7, 2), event(10, 11, -1), event(10, -1, 11), event(0, 1, 0)} {
		if valid(e) {
			t.Fatalf("bad split accepted: %+v", e)
		}
	}
}
