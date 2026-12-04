package e2host

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/transmit"
)

// inFlightEvents는 끝난 호출 A(intent·result)와 그 뒤 송신 중인 다른 호출 B의 시도(intent만, 결과는 나중)다.
func inFlightEvents(scope transmit.Scope) (aIntent, aResult, bIntent, bResult e2proxy.Event) {
	aIntent, aResult = hostSentEvents(scope)
	bIntent, bResult = hostSentEvents(scope)
	for _, e := range []*e2proxy.Event{&bIntent, &bResult} {
		e.IntentID, e.CallRef, e.AttemptID, e.Sequence = 2, "call-other", "fedcba9876543210fedcba9876543210", 2
	}
	bIntent.Index, bResult.Index = 3, 4
	return aIntent, aResult, bIntent, bResult
}

// 다른 호출의 시도가 송신 중이어도(intent만 기록) 끝난 일반 결과의 근거 조회는 된다. 2026-12-01 crAPI 실제 회차는 이
// 조회가 거부돼 Host가 기록 연결을 끊었고, 송신 중이던 시도의 결과 기록이 실패해 감사 잠금으로 회차 마감을 확인하지
// 못했다(다음 회차 시작도 막힘).
func TestHostObservedAtWhileOtherAttemptInFlight(t *testing.T) {
	host, _, scope := fixture(t)
	session, err := host.Open(t.Context(), scope, "revision-host", testProofLimit)
	if err != nil {
		t.Fatal(err)
	}
	aIntent, aResult, bIntent, bResult := inFlightEvents(scope)
	for _, e := range []e2proxy.Event{aIntent, aResult, bIntent} {
		if err := session.Record(t.Context(), e); err != nil {
			t.Fatal(err)
		}
	}
	verified, err := session.ObservedAt(t.Context(), ObservationRef{CallRef: aResult.CallRef, AttemptID: aResult.AttemptID, Sequence: aResult.Sequence})
	if err != nil || verified.Event.CallRef != aResult.CallRef || verified.Checkpoint.Sequence != 3 {
		t.Fatal("finished result was not attested while another attempt was in flight", err, verified.Checkpoint.Sequence)
	}
	// 송신 중인 시도 자체의 결과는 아직 없다.
	if _, err := session.ObservedAt(t.Context(), ObservationRef{CallRef: bIntent.CallRef, AttemptID: bIntent.AttemptID, Sequence: bIntent.Sequence}); err == nil {
		t.Fatal("unfinished attempt attested")
	}
	if err := session.Record(t.Context(), bResult); err != nil {
		t.Fatal("in-flight result could not be recorded after attestation", err)
	}
	seal, err := session.SealChecked(t.Context())
	if err != nil || seal == nil || len(seal.Checks) != 1 || seal.Checks[0] != (SealCheck{Sequence: verified.Checkpoint.Sequence, MAC: verified.Checkpoint.MAC, Included: true}) {
		t.Fatal("mid-send checkpoint was not included in the sealed journal", err, seal)
	}
}

// 소켓을 거쳐도 같다: 근거 조회가 연결을 끊지 않아 송신 중이던 시도의 결과를 기록하고 봉인한다.
func TestClientObservedAtWhileOtherAttemptInFlightKeepsRecording(t *testing.T) {
	host, _, scope := fixture(t)
	path := filepath.Join(t.TempDir(), "audit.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := listener.AcceptUnix()
		if err == nil {
			host.serveConn(ctx, conn, uint32(os.Geteuid()))
		}
	}()
	client, err := OpenClient(ctx, path, scope, "revision-host", testProofLimit)
	if err != nil {
		t.Fatal(err)
	}
	aIntent, aResult, bIntent, bResult := inFlightEvents(scope)
	for _, e := range []e2proxy.Event{aIntent, aResult, bIntent} {
		if err := client.Record(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	verified, err := client.ObservedAt(ctx, ObservationRef{CallRef: aResult.CallRef, AttemptID: aResult.AttemptID, Sequence: aResult.Sequence})
	if err != nil || verified.Event.CallRef != aResult.CallRef {
		t.Fatal("IPC attestation refused while another attempt was in flight", err)
	}
	if err := client.Record(ctx, bResult); err != nil {
		t.Fatal("IPC connection lost after attestation", err)
	}
	seal, err := client.SealChecked(ctx)
	if err != nil || seal == nil || len(seal.Checks) != 1 || !seal.Checks[0].Included {
		t.Fatal("IPC seal after in-flight attestation", err, seal)
	}
	client.Abort()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("Host socket did not close")
	}
}
