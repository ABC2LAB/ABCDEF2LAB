package server

import (
	"log"

	"github.com/Autumn-27/artex/agent"
)

// 진단 Planner 라운드 미루기(2026-12-15 사용자 결정, 4차 Juice Shop 회차).
//
// Worker 하나가 끝날 때마다 Planner 라운드가 1초 뒤 새로 열렸다. 진단 중 라운드 8번 가운데 대부분이 아직 아무 Worker도
// 잡지 않은 의도가 남아 있을 때 열렸고 뒤쪽 세 라운드는 새 의도를 0개 만들었다. 라운드마다 새 대화로 처음부터 상황을 다시
// 읽어(첫 호출 평균 121초, 생각 출력 수천 토큰) Planner가 진단 모델 시간의 40%를 썼고, 그동안 같은 모델 서버를 쓰는 Worker는
// 절반 속도로 돌았다. workers 값과 상관없는 트리거 규칙의 문제다.
//
// 그래서 Worker 끝남·발견·결과 불명·목표 거절로만 깨었고, 쉬는 Worker가 하나씩 가져가도 열린 의도가 남으면 이 라운드를 열지
// 않는다. 깨운 까닭(트리거)은 비우지 않고 쌓아 두어, 대기 의도가 쉬는 Worker 수 아래로 줄어 열리는 다음 라운드가 한 번에 본다.
// 사람이 바꾼 것(목표·힌트·의도 삭제)과 까닭 없는 깨움, 주기 깨움(heartbeat)은 그대로 바로 계획한다.

// deferrablePlannerTriggers는 다음 라운드로 미뤄 모아도 되는 깨움 종류다. 모두 Worker 결과라 대기 의도가 남아 있는 동안은
// Worker가 계속 일하고, 바뀐 내용은 쌓인 트리거로 다음 라운드에 그대로 간다.
var deferrablePlannerTriggers = map[string]bool{
	"done":                     true,
	"finding":                  true,
	agent.TriggerResultUnknown: true,
	goalRefusedTrigger:         true,
}

// onlyDeferrableTriggers는 쌓인 트리거가 하나 이상이고 모두 미룰 수 있는 종류인지 본다. 비우지 않고 읽기만 한다.
func (t *Task) onlyDeferrableTriggers() bool {
	t.trigMu.Lock()
	defer t.trigMu.Unlock()
	if len(t.pendingTriggers) == 0 {
		return false
	}
	for _, ev := range t.pendingTriggers {
		if !deferrablePlannerTriggers[ev.Kind] {
			return false
		}
	}
	return true
}

// spareOpenIntents는 쉬는 Worker가 하나씩 가져간 뒤에도 남는 열린 의도 수다. 쉬는 Worker 수는 실행 중 의도 수로 센다:
// Worker가 방금 끝난 의도 다음 것을 잡기 전과 뒤에 같은 값이 나온다(잡으면 열림 -1, 실행 중 +1).
func spareOpenIntents(open, running, workers int) int {
	idle := max(workers-max(running, 0), 0)
	return open - idle
}

// deferPlannerRound는 이번 깨움의 라운드를 미룰지 정한다. 진단 회차(E2 HTTP)의 의도 끝 깨움(edge)만 본다. 이 작업의 Worker
// 루프 수나 의도 수를 모르면 미루지 않는다(계획을 거르는 쪽보다 원래대로 계획하는 쪽이 안전하다).
func (e *Engine) deferPlannerRound(t *Task, src string) bool {
	if e.e2HTTP == nil || src != "edge" || !t.onlyDeferrableTriggers() {
		return false
	}
	// 설정이 아니라 이 작업에 실제로 띄운 Worker 루프 수다(설정 변경은 뒤에 시작하는 작업부터).
	slots := int(t.workerSlots.Load())
	if slots <= 0 {
		return false
	}
	open, running, err := t.Store.CountOpenAndRunningIntents()
	if err != nil {
		log.Printf("[planner] task %s 의도 수를 읽지 못해 라운드를 미루지 않음: %v", t.ID, err)
		return false
	}
	// 풀 밖(사람 메시지) 실행은 풀 자리가 아니다. DB를 센 뒤에 읽는다: 그 사이 끝난 풀 밖 실행은 자기 끝남 깨움(NotifyDone)이
	// 남아 다음 깨움에서 다시 본다.
	pool := running - int(t.detachedRuns.Load())
	spare := spareOpenIntents(open, pool, slots)
	if spare < 1 {
		return false
	}
	log.Printf("[planner] task %s 쉬는 Worker가 가져가고도 열린 의도 %d개가 남아 라운드를 미룸(깨운 까닭은 다음 라운드에 모아 봄)", t.ID, spare)
	return true
}
