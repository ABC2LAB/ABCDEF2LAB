package server

import (
	"testing"

	"github.com/Autumn-27/artex/agent"
)

// 결과 불명으로 막힌 의도는 막힘 깨움을 쌓고 Planner를 깨운다(12/10 NodeGoat 3차: 깨움이 없어 heartbeat까지 7~8분씩 비었다).
func TestNotifyResultUnknownQueuesTriggerAndWakes(t *testing.T) {
	task := &Task{ID: "1", notify: make(chan struct{}, 1)}
	task.NotifyResultUnknown(68)
	select {
	case <-task.notify:
	default:
		t.Fatal("Planner를 깨우지 않음")
	}
	got := task.drainTriggers()
	if len(got) != 1 || got[0].Kind != agent.TriggerResultUnknown || got[0].IntentID != 68 {
		t.Fatalf("triggers=%+v", got)
	}
	// 의도 번호가 없으면 깨우기만 한다(NotifyDone과 같음).
	task.NotifyResultUnknown(0)
	if len(task.drainTriggers()) != 0 {
		t.Fatal("의도 없는 깨움이 트리거로 쌓임")
	}
	select {
	case <-task.notify:
	default:
		t.Fatal("의도 번호 없이 깨우지 않음")
	}
}
