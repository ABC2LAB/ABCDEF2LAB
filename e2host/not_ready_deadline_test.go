package e2host

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/artex/transmit"
)

// slowNotReadyHost는 첫 근거 조회에 not_ready를 답하고, 그 뒤 조회에는 delay만큼 늦게 not_ready를 답하는 가짜 Host다.
// 그 밖의 연산(open)은 바로 성공으로 답한다. observed는 받은 근거 조회 수다.
func slowNotReadyHost(t *testing.T, delay time.Duration, disconnect bool) (string, *atomic.Int64) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "slow.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	t.Cleanup(func() { close(done); listener.Close() })
	observed := &atomic.Int64{}
	go func() {
		conn, err := listener.AcceptUnix()
		if err != nil {
			return
		}
		defer conn.Close()
		reader := bufio.NewReaderSize(conn, maxMessage)
		encoder := json.NewEncoder(conn)
		for {
			var request message
			if decodeLine(reader, &request) != nil {
				return
			}
			if request.Operation != "observed" {
				_ = encoder.Encode(reply{OK: true})
				continue
			}
			if observed.Add(1) > 1 {
				if disconnect {
					return
				}
				select {
				case <-time.After(delay):
				case <-done:
					return
				}
			}
			_ = encoder.Encode(reply{NotReady: true})
		}
	}()
	return path, observed
}

// #1043 이동찬 P2: not_ready 뒤 다시 묻는 조회에 Host 응답이 늦어도 근거 조회는 전체 시한(notReadyDeadline) 안에 끝난다.
// 응답을 다 못 읽은 연결은 실패 상태로 두고 다시 쓰지 않되, 근거 판정에는 ErrNotReady를 돌린다. 전에는 소켓 시한 20초까지
// 기다려 6초 넘게 걸렸고 그동안 확정 단계도 멈췄다. 정상 not_ready 뒤 같은 연결로 결과 기록이 이어지는 경우는
// TestClientVerificationNotReadyTimesOutWithoutFailingClient·TestClientVerificationRetriesNotReadyWhileResultIsRecorded가 본다.
func TestClientVerificationSlowRetryStopsAtDeadline(t *testing.T) {
	path, observed := slowNotReadyHost(t, notReadyDeadline+3*time.Second, false)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	client, err := OpenClient(ctx, path, transmit.Scope{RunRef: "run-slow-host"}, "revision-host", testProofLimit)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Abort()
	started := time.Now()
	_, err = client.ObservedAt(ctx, ObservationRef{CallRef: "call-slow", AttemptID: "attempt-slow", Sequence: 1})
	elapsed := time.Since(started)
	if !errors.Is(err, ErrNotReady) || errors.Is(err, ErrUnavailable) {
		t.Fatal("늦은 다시 묻기가 근거 확인 대기로 끝나지 않음", err)
	}
	if elapsed > notReadyDeadline+500*time.Millisecond {
		t.Fatalf("근거 조회가 시한을 넘김: %s", elapsed)
	}
	if observed.Load() < 2 {
		t.Fatal("다시 묻지 않음", observed.Load())
	}
	client.mu.Lock()
	failed := client.failed
	client.mu.Unlock()
	if !failed {
		t.Fatal("응답을 다 못 읽은 연결을 다시 쓸 수 있게 둠")
	}
}

// Host 연결이 실제로 끊어졌다면 전체 재조회 시한 전의 오류를 확인 대기로 숨기지 않는다.
func TestClientVerificationRetryDisconnectIsUnavailable(t *testing.T) {
	path, observed := slowNotReadyHost(t, 0, true)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	client, err := OpenClient(ctx, path, transmit.Scope{RunRef: "run-disconnect-host"}, "revision-host", testProofLimit)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Abort()
	started := time.Now()
	_, err = client.ObservedAt(ctx, ObservationRef{CallRef: "call-disconnect", AttemptID: "attempt-disconnect", Sequence: 1})
	if !errors.Is(err, ErrUnavailable) || errors.Is(err, ErrNotReady) {
		t.Fatal("연결 해제를 근거 확인 대기로 숨김", err)
	}
	if time.Since(started) >= notReadyDeadline {
		t.Fatal("연결 해제 처리가 전체 시한까지 지연됨")
	}
	if observed.Load() < 2 {
		t.Fatal("다시 묻지 않음", observed.Load())
	}
	client.mu.Lock()
	failed := client.failed
	client.mu.Unlock()
	if !failed {
		t.Fatal("끊긴 연결을 다시 쓸 수 있게 둠")
	}
}
