package server

import (
	"errors"
	"testing"
)

// 멈춤 셈: 의도 0개 라운드 뒤 바로 다시 보고, '멈춤' 머리말 라운드가 연달아 plannerStallRoundLimit번 0개면 닫는다. 진행 중 일,
// 목표 결론, 쌓인 트리거, 그래프 읽기 실패, 라운드 오류는 닫지 않는다.
func TestPlannerStallStep(t *testing.T) {
	idle := plannerIdle{ok: true, openGoal: true}
	stalled := plannerRoundResult{stalledLead: true}
	changed := plannerRoundResult{}
	type step struct {
		r              plannerRoundResult
		idle           plannerIdle
		recheck, close bool
	}
	for _, tc := range []struct {
		name  string
		steps []step
	}{
		{"changed round then stalled rounds close", []step{{changed, idle, true, false}, {stalled, idle, true, false}, {stalled, idle, false, true}}},
		{"stalled rounds close", []step{{stalled, idle, true, false}, {stalled, idle, false, true}}},
		{"changed zero round between stalled rounds resets count", []step{{stalled, idle, true, false}, {changed, idle, true, false}, {stalled, idle, true, false}, {stalled, idle, false, true}}},
		{"running intent resets", []step{{stalled, idle, true, false}, {stalled, plannerIdle{ok: true, openGoal: true, active: true}, false, false}, {stalled, idle, true, false}}},
		{"produced and closed intent resets", []step{{stalled, idle, true, false}, {plannerRoundResult{stalledLead: true, produced: true}, idle, false, false}, {stalled, idle, true, false}}},
		{"produced intent with pending notify resets", []step{{stalled, idle, true, false}, {plannerRoundResult{stalledLead: true, produced: true}, plannerIdle{ok: true, openGoal: true, pending: true}, false, false}, {stalled, idle, true, false}}},
		{"met resets", []step{{stalled, idle, true, false}, {plannerRoundResult{met: true, stalledLead: true}, idle, false, false}, {stalled, idle, true, false}}},
		{"no open goal resets", []step{{stalled, idle, true, false}, {stalled, plannerIdle{ok: true}, false, false}, {stalled, idle, true, false}}},
		{"pending trigger waits without counting", []step{{stalled, idle, true, false}, {stalled, plannerIdle{ok: true, openGoal: true, pending: true}, false, false}, {stalled, idle, false, true}}},
		{"unreadable graph waits without counting", []step{{stalled, idle, true, false}, {stalled, plannerIdle{}, false, false}, {stalled, idle, false, true}}},
		{"round error waits without counting", []step{{stalled, idle, true, false}, {plannerRoundResult{err: errors.New("model"), stalledLead: true}, idle, false, false}, {stalled, idle, false, true}}},
		{"count restarts after close", []step{{stalled, idle, true, false}, {stalled, idle, false, true}, {stalled, idle, true, false}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var s plannerStall
			for i, st := range tc.steps {
				recheck, close := s.step(st.r, st.idle)
				if recheck != st.recheck || close != st.close {
					t.Fatalf("step %d: recheck=%v close=%v, want %v %v", i, recheck, close, st.recheck, st.close)
				}
			}
		})
	}
	if plannerStallRoundLimit != 2 {
		t.Fatalf("table assumes a limit of 2, got %d", plannerStallRoundLimit)
	}
}
