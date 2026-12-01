//go:build linux

package diagnosisprep

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// hostAdmissionBackend는 E② 감사 Host 상태를 바꿔 끼우는 backend다.
type hostAdmissionBackend struct {
	*fakeBackend
	reason   atomic.Value
	recovery atomic.Bool
	asked    atomic.Int64
}

func (b *hostAdmissionBackend) E2HostAdmission(context.Context, Execution) string {
	b.asked.Add(1)
	reason, _ := b.reason.Load().(string)
	return reason
}
func (b *hostAdmissionBackend) E2HostRecoveryRequired(context.Context) bool { return b.recovery.Load() }

func newHostAdmissionFixture(t *testing.T) (*Service, *hostAdmissionBackend) {
	t.Helper()
	inner := &fakeBackend{inspection: fixtureInspection()}
	b := &hostAdmissionBackend{fakeBackend: inner}
	b.reason.Store("")
	s, err := New(context.Background(), privateDir(t), b)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Shutdown(context.Background()) })
	return s, b
}

// E② 감사 Host가 새 실행을 열 수 없으면 시작을 바로 거절한다(2026-12-01 사용자 결정, VAmPI 4·5회차). 거절은 실행을
// 부르지 않고, 작업은 그대로 시작할 수 있는 상태로 남으며 실행 횟수도 쓰지 않는다. Host가 풀리면 같은 작업을 시작한다.
func TestStartRefusedWhileE2HostBlocked(t *testing.T) {
	for _, reason := range []string{BusyE2HostRecoveryRequired, BusyE2HostUnavailable} {
		t.Run(reason, func(t *testing.T) {
			s, b := newHostAdmissionFixture(t)
			b.reason.Store(reason)
			startBlocked(t, s, b.fakeBackend, "blocked", reason)
			if b.asked.Load() != 1 {
				t.Fatalf("Host 확인 %d번, 1번이어야 함", b.asked.Load())
			}
			job := create(t, s, "retry")
			before := job.Revision
			if res := start(t, s, job, "retry-start"); res.Error != "busy" || res.BusyReason != reason {
				t.Fatalf("두 번째 시작: %#v", res)
			}
			if got := status(t, s, job.ID); got.State != job.State || got.Revision != before || got.PreparationStarted {
				t.Fatalf("거절된 시작이 작업을 바꿈: %#v", got)
			}
			// Host가 풀리면 같은 작업이 시작된다(거절이 실행 횟수를 쓰지 않음).
			b.reason.Store("")
			if res := start(t, s, job, "retry-after-recovery"); res.Error != "" || res.Job == nil {
				t.Fatalf("Host 복구 뒤 시작 실패: %#v", res)
			}
			// 실행은 시작 응답 뒤 따로 돈다. 불릴 때까지 기다린다.
			deadline := time.Now().Add(5 * time.Second)
			for b.calls.Load() == 0 && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
			if b.calls.Load() == 0 {
				t.Fatal("Host 복구 뒤 실행이 불리지 않음")
			}
		})
	}
}

// 멈춘 작업 해제 상태에 "E② 복구 남음"이 실린다(해제는 준비 서비스만 다시 띄우고 Host 기록은 풀지 않음).
func TestReleaseStatusCarriesE2HostRecovery(t *testing.T) {
	s, b := newHostAdmissionFixture(t)
	if view := releaseStatus(t, s); view.E2HostRecoveryRequired {
		t.Fatalf("Host 복구가 없는데 칸이 참: %#v", view)
	}
	b.recovery.Store(true)
	if view := releaseStatus(t, s); !view.E2HostRecoveryRequired || view.Refusal != ReleaseNotStuck {
		t.Fatalf("Host 복구 남음이 해제 상태에 없음: %#v", view)
	}
}

func (b *releaseBackend) E2HostRecoveryRequired(context.Context) bool { return b.hostRecovery.Load() }

// 멈춘 작업 해제 결과에도 "E② 복구 남음"이 실린다. 해제는 기록되지만 Host 기록은 그대로라 새 시작은 따로 막힌다.
func TestReleaseResultCarriesE2HostRecovery(t *testing.T) {
	f := unknownFixture(t)
	f.clock.Advance(DefaultReleaseQuiet)
	f.b.hostRecovery.Store(true)
	res := release(t, f.s, f.job, "운영자 확인")
	if res.Error != "" || res.Release == nil || !res.Release.E2HostRecoveryRequired || res.Release.Record == nil {
		t.Fatalf("해제 결과에 E② 복구 남음이 없음: %#v", res)
	}
}
