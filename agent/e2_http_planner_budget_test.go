package agent

import (
	"strings"
	"testing"
	"time"
)

// Planner 상황 입력의 회차 예산 안내(작업 84): 남은 요청과 남은 시간을 아는 만큼만 적고, 둘 다 모르면 입력을 바꾸지 않는다.
func TestRenderE2HTTPRunBudget(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	left := func(n uint64, ok bool) E2HTTPRequestsLeft { return func() (uint64, bool) { return n, ok } }
	if got := renderE2HTTPRunBudget(nil, 0, now); got != "" {
		t.Fatalf("모르는데 안내를 붙임: %q", got)
	}
	if got := renderE2HTTPRunBudget(left(0, false), 0, now); got != "" {
		t.Fatalf("읽지 못한 예산으로 안내를 붙임: %q", got)
	}
	got := renderE2HTTPRunBudget(left(122, true), now.Add(37*time.Minute+20*time.Second).Unix(), now)
	for _, w := range []string{"[Run budget] requests left in this run's shared request budget: 122", "time left before this run closes: about 37 minutes", "first finish intents that follow up a signal already observed"} {
		if !strings.Contains(got, w) {
			t.Fatalf("안내에 %q 없음: %q", w, got)
		}
	}
	if got := renderE2HTTPRunBudget(nil, now.Add(-time.Minute).Unix(), now); !strings.Contains(got, "about 0 minutes") || strings.Contains(got, "requests left") {
		t.Fatalf("지난 마감·모르는 요청 처리 틀림: %q", got)
	}
	if got := renderE2HTTPRunBudget(left(0, true), 0, now); !strings.Contains(got, "budget: 0 (") || strings.Contains(got, "time left") {
		t.Fatalf("바닥난 예산 안내 틀림: %q", got)
	}
}
