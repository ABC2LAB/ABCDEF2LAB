package agent

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// 진단 Planner에 회차의 남은 요청·시간을 알린다(작업 84 1바퀴, 2026-12-12). 예전 Planner 상황 입력에는 둘 다 없어서, 12/12
// crAPI 회차에서 Planner가 넓은 훑기 의도를 계속 쌓는 동안 공유 요청 예산(탐색·로그인·진단 합계 800)이 바닥나, 이미 관찰한
// 신호를 이어 확인할 의도 18개가 Worker를 한 번도 받지 못한 채 끝났다. 예산 집행은 E②가 하고 이 안내는 계획 판단에만 쓴다.

// E2HTTPRequestsLeft는 이 회차 E② 공유 요청 예산에서 남은 요청 수를 읽는다. 모르면 ok가 거짓이다.
type E2HTTPRequestsLeft func() (left uint64, ok bool)

type e2HTTPRequestsLeftKey struct{}

// WithE2HTTPRequestsLeft는 진단 Planner 문맥에 남은 요청 수 함수를 싣는다.
func WithE2HTTPRequestsLeft(ctx context.Context, read E2HTTPRequestsLeft) context.Context {
	return context.WithValue(ctx, e2HTTPRequestsLeftKey{}, read)
}

// E2HTTPRequestsLeftFrom은 진단 Planner 문맥의 남은 요청 수 함수다. 없으면 nil이다.
func E2HTTPRequestsLeftFrom(ctx context.Context) E2HTTPRequestsLeft {
	read, _ := ctx.Value(e2HTTPRequestsLeftKey{}).(E2HTTPRequestsLeft)
	return read
}

// E2HTTPModelCallsLeft는 이 회차 모델 호출 상한에서 남은 호출 수를 읽는다. 모르면 ok가 거짓이다. 12/12 crAPI 2바퀴는
// 공유 요청이 57건 남은 채 모델 호출 상한(1000)에 먼저 닿아 마감했는데, Planner는 남은 요청만 보고 있었다(작업 84 2바퀴).
type E2HTTPModelCallsLeft func() (left uint64, ok bool)

type e2HTTPModelCallsLeftKey struct{}

// WithE2HTTPModelCallsLeft는 진단 Planner 문맥에 남은 모델 호출 수 함수를 싣는다.
func WithE2HTTPModelCallsLeft(ctx context.Context, read E2HTTPModelCallsLeft) context.Context {
	return context.WithValue(ctx, e2HTTPModelCallsLeftKey{}, read)
}

// E2HTTPModelCallsLeftFrom은 진단 Planner 문맥의 남은 모델 호출 수 함수다. 없으면 nil이다.
func E2HTTPModelCallsLeftFrom(ctx context.Context) E2HTTPModelCallsLeft {
	read, _ := ctx.Value(e2HTTPModelCallsLeftKey{}).(E2HTTPModelCallsLeft)
	return read
}

// e2HTTPRunBudgetGuide는 남은 요청·시간 아래 붙는 계획 안내다. 특정 대상·경로가 아니라 예산이 모자랄 때 무엇을 먼저 끝낼지만 말한다.
const e2HTTPRunBudgetGuide = "When what is left cannot cover every open intent, first finish intents that follow up a signal already observed in this run " +
	"(a recorded candidate, an error or a response difference), then start new broad sweeps; keep each sweep small enough for what is left."

// renderE2HTTPRunBudget는 Planner 상황 입력의 회차 예산 안내다. 세 상한을 모두 모르면 빈 문자열이다(입력 바이트 불변).
func renderE2HTTPRunBudget(read E2HTTPRequestsLeft, calls E2HTTPModelCallsLeft, deadlineUnix int64, now time.Time) string {
	var parts []string
	if read != nil {
		if left, ok := read(); ok {
			parts = append(parts, fmt.Sprintf("requests left in this run's shared request budget: %d (exploration, logins and every Worker request draw from it; "+
				"once it is used up no request is sent and intents that have not started never run)", left))
		}
	}
	if calls != nil {
		if left, ok := calls(); ok {
			parts = append(parts, fmt.Sprintf("model calls left in this run: %d (each model request during exploration or a Planner or Worker turn uses one, including resubmissions after refusals; "+
				"when none remain, the next model request is denied and the run closes even if HTTP requests remain)", left))
		}
	}
	if deadlineUnix > 0 {
		left := time.Unix(deadlineUnix, 0).Sub(now)
		if left < 0 {
			left = 0
		}
		parts = append(parts, fmt.Sprintf("time left before this run closes: about %d minutes", int(left.Minutes())))
	}
	if len(parts) == 0 {
		return ""
	}
	return "\n\n[Run budget] " + strings.Join(parts, "; ") + ". " + e2HTTPRunBudgetGuide
}
