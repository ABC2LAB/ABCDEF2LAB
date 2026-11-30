package server

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Autumn-27/artex/diagnosis"
)

// 보내기 전 검사가 회차를 멈춘 실행은 사용자 중지가 아니다. 초안(cancelled + model_input_protected_value)과 같게, 진단 로그
// 사유는 model_input_protected_value이고(사용자 중지 user_cancelled와 구별) 실행 오류는 취소이면서 그 원인을 싣는다
// (사용자 2026-11-30, 러너 #1011 §7 관찰).
func protectedStopContext(t *testing.T) context.Context {
	t.Helper()
	ctx, stop := context.WithCancelCause(t.Context())
	stop(ErrModelInputProtectedValue)
	return ctx
}

func TestDiagnosisLogOutcomeNamesProtectedValueStop(t *testing.T) {
	stopped := protectedStopContext(t)
	planning := firstDiagnosisFailure(errors.New("planning model call refused"))
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		name           string
		ctx            context.Context
		err            error
		status, reason string
	}{
		{"run cut by the presend check", stopped, planning, "cancelled", ModelInputProtectedValueReason},
		{"wrapped stop error", t.Context(), protectedValueStopError(stopped, planning), "cancelled", ModelInputProtectedValueReason},
		{"refused call without a run stop", t.Context(), ErrModelInputProtectedValue, "failed", ModelInputProtectedValueReason},
		{"operator cancel stays user_cancelled", cancelled, planning, "cancelled", "user_cancelled"},
		{"plain failure", t.Context(), planning, "failed", "planner_failed"},
	} {
		if status, reason := diagnosisLogOutcome(tc.ctx, tc.err, "planner_failed"); status != tc.status || reason != tc.reason {
			t.Fatalf("%s: %s/%s, want %s/%s", tc.name, status, reason, tc.status, tc.reason)
		}
	}
}

func TestProtectedValueStopErrorIsCancelWithCause(t *testing.T) {
	original := errors.New("planning model call refused")
	err := protectedValueStopError(protectedStopContext(t), original)
	if !errors.Is(err, context.Canceled) || !errors.Is(err, ErrModelInputProtectedValue) || !errors.Is(err, original) {
		t.Fatalf("stop error lost cancel, cause or original: %v", err)
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, ctx := range []context.Context{t.Context(), cancelled} {
		if got := protectedValueStopError(ctx, original); got != original {
			t.Fatal("other contexts must keep the run error as is")
		}
	}
	if protectedValueStopError(protectedStopContext(t), nil) != nil {
		t.Fatal("a finished run must stay successful")
	}
}

// 진단 실행 상태(게이트웨이 스냅샷)는 실행기가 돌려준 오류로 상태를 정한다. 보호 값 중지 오류는 취소라 cancelled이고,
// 같은 원래 오류만이면 failed다.
type protectedStopRunner struct{ err error }

func (r protectedStopRunner) Run(context.Context) error { return r.err }
func (protectedStopRunner) Close(context.Context) (diagnosis.Closure, error) {
	return diagnosis.Closure{DrainComplete: true, ResultReady: true}, nil
}

func TestDiagnosisServiceCancelsProtectedValueStop(t *testing.T) {
	original := firstDiagnosisFailure(errors.New("planning model call refused"))
	for _, tc := range []struct {
		name string
		err  error
		want diagnosis.State
	}{
		{"protected value stop", protectedValueStopError(protectedStopContext(t), original), diagnosis.Cancelled},
		{"same error without the stop", original, diagnosis.Failed},
	} {
		s, err := diagnosis.NewPrepared(t.Context(), "23", "operator-prepared", protectedStopRunner{err: tc.err}, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		start := diagnosis.Request{Version: diagnosis.Version, RequestID: "start", Command: diagnosis.Start, TaskID: "23", PreparationRef: "operator-prepared", IdempotencyKey: "start-once"}
		if _, err := s.Call(t.Context(), start); err != nil {
			t.Fatal(err)
		}
		var state diagnosis.State
		for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
			response, err := s.Call(t.Context(), diagnosis.Request{Version: diagnosis.Version, RequestID: "status", Command: diagnosis.Status, TaskID: "23", PreparationRef: "operator-prepared"})
			if err == nil && response.Snapshot != nil && response.Snapshot.State != diagnosis.Running && response.Snapshot.State != diagnosis.Prepared {
				state = response.Snapshot.State
				break
			}
		}
		if state != tc.want {
			t.Fatalf("%s: state %q, want %q", tc.name, state, tc.want)
		}
	}
}

// 감독자 실행 문맥이 회차 문맥의 원인을 받기 전에 다른 취소로 먼저 끊겨도(원인 없는 취소), 감독자 문맥이 보내기 전 검사의
// 원인을 갖고 있으면 감독자 오류 · 진단 로그 사유는 보호 값 중지다(#1024 러너 §7: 초안만 맞고 감독자는 user_cancelled).
// 두 문맥이 모두 그 원인이면 한 번만 감싼다. 감독자 문맥이 다른 원인이면 그대로 사용자 중지다.
func TestProtectedRunStopErrorReadsSupervisorContext(t *testing.T) {
	runCtx, cancelRun := context.WithCancel(t.Context())
	cancelRun()
	original := firstDiagnosisFailure(context.Canceled)

	err := protectedRunStopError(runCtx, protectedStopContext(t), original)
	if !errors.Is(err, ErrModelInputProtectedValue) || !errors.Is(err, context.Canceled) || !errors.Is(err, original) {
		t.Fatalf("supervisor context cause was not carried: %v", err)
	}
	if status, reason := diagnosisLogOutcome(runCtx, err, "execution_failed"); status != "cancelled" || reason != ModelInputProtectedValueReason {
		t.Fatalf("log outcome = %s/%s", status, reason)
	}

	both := protectedStopContext(t)
	once := protectedValueStopError(both, original)
	if got := protectedRunStopError(both, protectedStopContext(t), original); got.Error() != once.Error() {
		t.Fatalf("wrapped twice: %q, want %q", got, once)
	}

	otherCtx, stopOther := context.WithCancelCause(t.Context())
	stopOther(errors.New("other stop"))
	if got := protectedRunStopError(runCtx, otherCtx, original); got != original {
		t.Fatalf("unrelated supervisor cause changed the error: %v", got)
	}
	if status, reason := diagnosisLogOutcome(runCtx, original, "execution_failed"); status != "cancelled" || reason != "user_cancelled" {
		t.Fatalf("plain cancel outcome = %s/%s", status, reason)
	}
}
