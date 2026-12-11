package agent

import (
	"context"
	"log"
	"reflect"
	"sync/atomic"

	"github.com/Autumn-27/norma/harness"
	"github.com/Autumn-27/norma/llm"
)

// explorationEarlyStopPercent는 탐색 모델이 스스로 끝내려 할 때 "일찍 끝냄"으로 보는 턴 사용 비율(턴 상한 대비, %)이다.
// 12/11 gpt-oss 회차: 브라우저 3걸음 뒤 끝나 진단이 관찰 2개로 경로를 추측했다. 발견 수 기준은 정적 자원·관찰·보고가 섞여
// 대상마다 임계값이 달라지므로, 대상과 무관한 예산 사용 비율로 본다.
const explorationEarlyStopPercent = 50

// explorationEarlyStopNudge는 일찍 끝내려는 탐색 모델에게 한 번 주는 점검 지시다(모델이 읽는 글이라 영어).
const explorationEarlyStopNudge = "[Exploration check] You are ending exploration while most of your turn budget is unused. " +
	"Before you stop, make sure you opened every start point, followed the links, forms and scripts you saw, " +
	"looked for API documents that the pages or scripts reference, and reported the endpoints you inferred with report_discovery. " +
	"If you already did all of that, say so in one sentence and stop."

// explorationStopHooks는 탐색 세션의 Stop 훅이다. 호스트 훅(inner, 빈 턴 재개)을 먼저 따르고, 모델이 턴 상한의
// explorationEarlyStopPercent%보다 적게 쓰고 끝내려 하면 이 실행에서 한 번만 점검 지시를 더한다. 같은 실행의 다음 종료는
// 막지 않으므로 턴·시간 상한과 마무리 단계는 그대로다.
type explorationStopHooks struct {
	inner    harness.HookRunner
	maxTurns int
	checked  *atomic.Bool
}

func newExplorationStopHooks(inner harness.HookRunner, maxTurns int) explorationStopHooks {
	if isNilHookRunner(inner) {
		inner = nil
	}
	return explorationStopHooks{inner: inner, maxTurns: maxTurns, checked: &atomic.Bool{}}
}

func (h explorationStopHooks) PreToolUse(ctx context.Context, name string, input []byte) (bool, string, []byte) {
	if h.inner == nil {
		return false, "", nil
	}
	return h.inner.PreToolUse(ctx, name, input)
}

func (h explorationStopHooks) PostToolUse(ctx context.Context, name string, input, result []byte, isErr bool) {
	if h.inner != nil {
		h.inner.PostToolUse(ctx, name, input, result, isErr)
	}
}

func (h explorationStopHooks) Stop(ctx context.Context, messages []llm.Message) (bool, []string, string) {
	var blocking []string
	if h.inner != nil {
		prevent, inner, msg := h.inner.Stop(ctx, messages)
		if prevent {
			return true, nil, msg
		}
		blocking = inner
	}
	if h.checked == nil {
		return false, blocking, ""
	}
	turns := 0
	for _, m := range messages {
		if m.Role == llm.RoleAssistant {
			turns++
		}
	}
	// 대화 압축 뒤에는 남은 메시지로 세어 적게 셀 수 있다. 그래도 지시는 실행당 한 번이라 상한을 넘기지 않는다. 턴 상한이 0 이하면
	// 아래 비교가 늘 참이라 지시하지 않는다.
	// 빈 턴 재개(inner)와 겹쳐도 점검 지시를 같이 준다. 빈 턴 재개 뒤의 다음 종료에는 Stop 훅이 불리지 않는다(harness
	// stopHookActive, 도구 턴이 있어야 풀림).
	if turns*100 >= h.maxTurns*explorationEarlyStopPercent || h.checked.Swap(true) {
		return false, blocking, ""
	}
	log.Printf("[탐색] 턴 상한 %d 중 %d턴에서 끝내려 해 점검 지시를 한 번 넣는다", h.maxTurns, turns)
	return false, append(blocking, explorationEarlyStopNudge), ""
}

// isNilHookRunner는 타입이 있는 nil 훅을 가린다. harness는 인터페이스가 nil이 아니면 훅을 부르므로 타입 있는 nil이면 패닉한다.
func isNilHookRunner(h harness.HookRunner) bool {
	if h == nil {
		return true
	}
	v := reflect.ValueOf(h)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return v.IsNil()
	}
	return false
}
