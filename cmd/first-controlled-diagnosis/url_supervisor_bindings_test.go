package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/server"
)

// 실행 단계 감독자는 준비 때 만든 목표 SHA 둘과, 제품 E③ 확정 훅이 있으면 그 훅을 받는다(없으면 받지 않는다). 감독자 설정
// 함수는 한 번만 받으므로(두 번째는 거절) 그 거절로 실제로 넘겼는지 본다. 넘기지 않으면 회차 기록에 목표 SHA가 빠지거나 E③
// 확정 단계 없이 마감한다(준비 단계 감독자 설정만으로는 실행 기록에 닿지 않는다).
func TestURLExecutionSupervisorBindsGoalDigestsAndE3Hooks(t *testing.T) {
	common, product := strings.Repeat("a", 64), strings.Repeat("b", 64)
	hooks := server.FirstDiagnosisE3Hooks{Run: func(context.Context, string, func()) error { return nil },
		Stopped: func(context.Context, string) error { return nil }}
	// 시험 전제: 새 감독자는 같은 값을 받는다(아래 거절이 값 오류가 아니라 이미 받았다는 뜻이 되게).
	if fresh := (&server.FirstDiagnosisSupervisor{}); fresh.SetGoalDigests(common, product) != nil || fresh.SetE3Confirmation(hooks) != nil {
		t.Fatal("새 감독자가 목표 SHA·E③ 훅을 받지 않음")
	}
	for name, tc := range map[string]struct {
		hooks  server.FirstDiagnosisE3Hooks
		wantE3 bool
	}{
		"product e3": {hooks, true},
		"no e3":      {server.FirstDiagnosisE3Hooks{}, false},
	} {
		t.Run(name, func(t *testing.T) {
			supervisor := &server.FirstDiagnosisSupervisor{}
			d := &launchedDiagnosis{supervisor: supervisor}
			bindings := urlSupervisorBindings{goalCommonSHA: common, goalProductSHA: product}
			if err := bindings.configureExecutionSupervisor(d, time.Now().Add(time.Minute), 0, tc.hooks); err != nil {
				t.Fatalf("실행 감독자 설정: %v", err)
			}
			if supervisor.SetGoalDigests(common, product) == nil {
				t.Fatal("실행 감독자가 목표 SHA를 받지 않음")
			}
			if got := supervisor.SetE3Confirmation(hooks) != nil; got != tc.wantE3 {
				t.Fatalf("실행 감독자 E③ 확정 훅 받음=%t, 기대 %t", got, tc.wantE3)
			}
		})
	}
}
