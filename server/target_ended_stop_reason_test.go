package server

import (
	"context"
	"errors"
	"testing"
)

// 대상 승인 철회·만료로 멈춘 회차는 운영자 중지가 아니다. 진단 로그 사유는 초안 사유(target_ended)와 같고, 사용자 중지
// (user_cancelled)와 구별된다(D2).
func targetEndedContext(t *testing.T) context.Context {
	t.Helper()
	ctx, stop := context.WithCancelCause(t.Context())
	stop(ErrFirstDiagnosisTargetEnded)
	return ctx
}

func TestDiagnosisLogOutcomeNamesTargetEnded(t *testing.T) {
	ended := targetEndedContext(t)
	cancelledErr := firstDiagnosisFailure(context.Canceled)
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		name           string
		ctx            context.Context
		err            error
		status, reason string
	}{
		{"run cut by target end", ended, cancelledErr, "cancelled", "target_ended"},
		{"wrapped stop error", t.Context(), targetEndedStopError(t.Context(), ended, cancelledErr), "cancelled", "target_ended"},
		{"operator cancel stays user_cancelled", cancelled, cancelledErr, "cancelled", "user_cancelled"},
		{"failure is not a stop", t.Context(), errors.New("planning failed"), "failed", "planner_failed"},
	} {
		if status, reason := diagnosisLogOutcome(tc.ctx, tc.err, "planner_failed"); status != tc.status || reason != tc.reason {
			t.Fatalf("%s: %s/%s, want %s/%s", tc.name, status, reason, tc.status, tc.reason)
		}
	}
}

func TestTargetEndedStopErrorReadsEitherContext(t *testing.T) {
	original := firstDiagnosisFailure(context.Canceled)
	for _, tc := range []struct {
		name            string
		run, supervisor context.Context
	}{
		{"run context", targetEndedContext(t), t.Context()},
		{"supervisor context", t.Context(), targetEndedContext(t)},
	} {
		got := targetEndedStopError(tc.run, tc.supervisor, original)
		if !errors.Is(got, ErrFirstDiagnosisTargetEnded) || !errors.Is(got, original) || !errors.Is(got, context.Canceled) {
			t.Fatalf("%s: 원인이나 원래 오류를 잃음: %v", tc.name, got)
		}
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if got := targetEndedStopError(cancelled, t.Context(), original); got != original {
		t.Fatal("다른 취소는 그대로 둬야 함")
	}
	if targetEndedStopError(targetEndedContext(t), nil, nil) != nil {
		t.Fatal("끝난 실행은 그대로 성공이어야 함")
	}
}
