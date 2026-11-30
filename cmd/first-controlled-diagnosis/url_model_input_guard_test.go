package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/diagnosis"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/server"
)

// 보내기 전 검사가 회차를 멈추면(실행 문맥 원인 ErrModelInputProtectedValue) 중지 상태에 고정 사유
// model_input_protected_value가 붙고 운영자 중지가 아니다. 사유는 고정 낱말이라 실행 결과에 보호 값 · 종류가 실릴 자리가 없다.
func TestURLStopReasonForProtectedModelInput(t *testing.T) {
	hard, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	run, stopTarget := context.WithCancelCause(hard)
	urlProtectedValueStop(stopTarget)()
	if urlStopReason(run) != server.ModelInputProtectedValueReason || urlOperatorStop(context.Background(), run) {
		t.Fatalf("보내기 전 검사 중지 사유 %q", urlStopReason(run))
	}
	// 준비 계획 등 다른 단계 실패로 끝나도 보내기 전 검사 사유를 남긴다. 다른 원인이면 그 단계 사유 그대로다.
	if urlFailureReason(run, "planning_failed") != server.ModelInputProtectedValueReason || urlFailureReason(hard, "planning_failed") != "planning_failed" {
		t.Fatal("실패 사유 덮어쓰기가 틀림")
	}
	known := diagnosisprep.ModelUsage{UsageKnown: true}
	stopped := diagnosisprep.Update{}
	urlStoppedUpdate(run, &diagnosis.Closure{DrainComplete: true, ResultReady: true}, known, false)(&stopped)
	snapshot := diagnosisprep.Update{}
	urlSnapshotUpdate(run, diagnosis.Snapshot{State: diagnosis.Cancelled, DrainComplete: true, ResultReady: true}, known, nil)(&snapshot)
	for name, u := range map[string]diagnosisprep.Update{"중지 마감": stopped, "실행 끝": snapshot} {
		raw, err := json.Marshal(u)
		if err != nil {
			t.Fatal(err)
		}
		if u.State != diagnosisprep.Cancelled || u.ReasonCode != "model_input_protected_value" || strings.Contains(string(raw), "protected_kind") {
			t.Fatalf("%s: 상태 %q 사유 %q", name, u.State, u.ReasonCode)
		}
	}
}
