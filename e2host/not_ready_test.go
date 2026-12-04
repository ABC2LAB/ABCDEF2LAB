package e2host

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/transmit"
)

// 근거 조회가 아직 답할 수 없는 상태(찾는 시도 송신 중, 확정 조회 때 다른 시도 송신 중)는 ErrNotReady이고, 결과가 기록되면
// 같은 조회가 된다(2026-12-01 사용자 결정, crAPI 실제 회차 후속).
func TestHostVerificationNotReadyUntilResultRecorded(t *testing.T) {
	host, _, scope := fixture(t)
	session, err := host.Open(t.Context(), scope, "revision-host", testProofLimit)
	if err != nil {
		t.Fatal(err)
	}
	intent, result := hostSentEvents(scope)
	if err := session.Record(t.Context(), intent); err != nil {
		t.Fatal(err)
	}
	ref := ObservationRef{CallRef: result.CallRef, AttemptID: result.AttemptID, Sequence: result.Sequence}
	if _, err := session.ObservedAt(t.Context(), ref); !errors.Is(err, ErrNotReady) {
		t.Fatal("in-flight attempt was not reported as not ready", err)
	}
	if err := session.Record(t.Context(), result); err != nil {
		t.Fatal(err)
	}
	if _, err := session.ObservedAt(t.Context(), ref); err != nil {
		t.Fatal("recorded result not attested", err)
	}
}

func TestHostVerifiedNotReadyWhileOtherAttemptInFlight(t *testing.T) {
	host, _, scope := fixture(t)
	session, err := host.Open(t.Context(), scope, "revision-host", testProofLimit)
	if err != nil {
		t.Fatal(err)
	}
	binding, e3Intent, e3Result := hostE3Events(scope)
	other, otherResult := otherAttempt(scope, 3)
	for _, e := range []e2proxy.Event{e3Intent, e3Result, other} {
		if err := session.Record(t.Context(), e); err != nil {
			t.Fatal(err)
		}
	}
	ref := e3contract.CallRef{CallRef: e3Result.CallRef, AttemptID: e3Result.AttemptID, Sequence: e3Result.Sequence}
	if _, err := session.VerifiedAt(t.Context(), binding, ref); !errors.Is(err, ErrNotReady) {
		t.Fatal("confirmation lookup during another send was not reported as not ready", err)
	}
	if err := session.Record(t.Context(), otherResult); err != nil {
		t.Fatal(err)
	}
	if got, err := session.VerifiedAt(t.Context(), binding, ref); err != nil || got.Event.CallRef != e3Result.CallRef {
		t.Fatal("confirmation lookup failed after the send finished", err)
	}
}

// otherAttempt는 다른 호출의 일반 시도(intent·result)다. index는 intent의 저널 순번이다.
func otherAttempt(scope transmit.Scope, index uint64) (e2proxy.Event, e2proxy.Event) {
	intent, result := hostSentEvents(scope)
	for _, e := range []*e2proxy.Event{&intent, &result} {
		e.IntentID, e.CallRef, e.AttemptID, e.Sequence = 2, "call-other", "fedcba9876543210fedcba9876543210", 2
	}
	intent.Index, result.Index = index, index+1
	return intent, result
}

func serveTestHost(t *testing.T, host *Host) (string, context.Context, chan struct{}) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "audit.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := listener.AcceptUnix()
		if err == nil {
			host.serveConn(ctx, conn, uint32(os.Geteuid()))
		}
	}()
	return path, ctx, done
}

// 소켓을 거친 송신 중 조회: not_ready를 받는 동안 연결과 클라이언트가 살아 있어, 그 사이 같은 연결로 결과를 기록하고 다시
// 물은 조회가 성공한다. 조회가 연결 잠금을 계속 쥐지 않아야 기록이 들어간다.
func TestClientVerificationRetriesNotReadyWhileResultIsRecorded(t *testing.T) {
	host, _, scope := fixture(t)
	path, ctx, done := serveTestHost(t, host)
	client, err := OpenClient(ctx, path, scope, "revision-host", testProofLimit)
	if err != nil {
		t.Fatal(err)
	}
	intent, result := hostSentEvents(scope)
	if err := client.Record(ctx, intent); err != nil {
		t.Fatal(err)
	}
	ref := ObservationRef{CallRef: result.CallRef, AttemptID: result.AttemptID, Sequence: result.Sequence}
	type outcome struct {
		v   Verification
		err error
	}
	got := make(chan outcome, 1)
	go func() {
		v, err := client.ObservedAt(ctx, ref)
		got <- outcome{v, err}
	}()
	// 조회가 not_ready를 한 번 이상 받을 틈을 준 뒤 결과를 기록한다.
	time.Sleep(3 * notReadyFirstWait)
	if err := client.Record(ctx, result); err != nil {
		t.Fatal("result could not be recorded while the lookup was retrying", err)
	}
	out := <-got
	if out.err != nil || out.v.Event.CallRef != ref.CallRef {
		t.Fatal("lookup did not succeed after the result was recorded", out.err)
	}
	seal, err := client.SealChecked(ctx)
	if err != nil || seal == nil || len(seal.Checks) != 1 || !seal.Checks[0].Included {
		t.Fatal("client failed after not-ready replies", err, seal)
	}
	client.Abort()
	<-done
}

// 시한 안에 답을 못 받으면 ErrNotReady로 끝나고, 연결·클라이언트는 계속 쓸 수 있다.
func TestClientVerificationNotReadyTimesOutWithoutFailingClient(t *testing.T) {
	host, _, scope := fixture(t)
	path, ctx, done := serveTestHost(t, host)
	client, err := OpenClient(ctx, path, scope, "revision-host", testProofLimit)
	if err != nil {
		t.Fatal(err)
	}
	intent, result := hostSentEvents(scope)
	if err := client.Record(ctx, intent); err != nil {
		t.Fatal(err)
	}
	short, cancel := context.WithTimeout(ctx, 5*notReadyFirstWait)
	defer cancel()
	ref := ObservationRef{CallRef: result.CallRef, AttemptID: result.AttemptID, Sequence: result.Sequence}
	if _, err := client.ObservedAt(short, ref); !errors.Is(err, ErrNotReady) {
		t.Fatal("unanswered lookup did not end as not ready", err)
	}
	if err := client.Record(ctx, result); err != nil {
		t.Fatal("client failed after a not-ready lookup", err)
	}
	if err := client.Seal(ctx); err != nil {
		t.Fatal(err)
	}
	client.Abort()
	<-done
}

// 무결성 문제(저널 손상)는 지금처럼 연결을 끊고 클라이언트를 실패로 둔다. not_ready로 낮추지 않는다.
func TestClientVerificationIntegrityFailureStillDisconnects(t *testing.T) {
	host, _, scope := fixture(t)
	path, ctx, done := serveTestHost(t, host)
	client, err := OpenClient(ctx, path, scope, "revision-host", testProofLimit)
	if err != nil {
		t.Fatal(err)
	}
	intent, result := hostSentEvents(scope)
	for _, e := range []e2proxy.Event{intent, result} {
		if err := client.Record(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	host.mu.Lock()
	r := host.active[scope.RunRef]
	host.mu.Unlock()
	if r == nil {
		t.Fatal("no active run")
	}
	journal := filepath.Join(r.directory, "events.jsonl")
	info, err := os.Stat(journal)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(journal, info.Size()-1); err != nil {
		t.Fatal(err)
	}
	ref := ObservationRef{CallRef: result.CallRef, AttemptID: result.AttemptID, Sequence: result.Sequence}
	if _, err := client.ObservedAt(ctx, ref); !errors.Is(err, ErrUnavailable) || errors.Is(err, ErrNotReady) {
		t.Fatal("journal damage was not treated as an integrity failure", err)
	}
	other, _ := otherAttempt(scope, 3)
	if err := client.Record(ctx, other); !errors.Is(err, ErrUnavailable) {
		t.Fatal("client kept recording after an integrity failure", err)
	}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("Host kept the connection after an integrity failure")
	}
}

// 근거 상한(실행 상한)에 닿으면 그 근거만 거절하고(ErrProofLimit, 다시 묻지 않음) 연결은 살려 둔다. 같은 연결의 기록은
// 계속 된다. 긴 회차에서 상한에 닿아 연결이 끊기면 crAPI 회차와 같은 마감 실패가 난다.
func TestClientVerificationProofLimitKeepsRecording(t *testing.T) {
	host, _, scope := fixture(t)
	path, ctx, done := serveTestHost(t, host)
	client, err := OpenClient(ctx, path, scope, "revision-host", testProofLimit)
	if err != nil {
		t.Fatal(err)
	}
	intent, result := hostSentEvents(scope)
	for _, e := range []e2proxy.Event{intent, result} {
		if err := client.Record(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	host.mu.Lock()
	r := host.active[scope.RunRef]
	host.mu.Unlock()
	if r == nil {
		t.Fatal("no active run")
	}
	r.mu.Lock()
	r.issued = make([]e2proxy.JournalCheckpoint, testProofLimit)
	for i := range r.issued {
		r.issued[i].Sequence = uint64(1000 + i)
	}
	r.mu.Unlock()
	ref := ObservationRef{CallRef: result.CallRef, AttemptID: result.AttemptID, Sequence: result.Sequence}
	started := time.Now()
	if _, err := client.ObservedAt(ctx, ref); !errors.Is(err, ErrProofLimit) {
		t.Fatal("checkpoint limit was not reported as a limit", err)
	}
	if time.Since(started) >= notReadyFirstWait*2 {
		t.Fatal("limit refusal was retried like not ready")
	}
	other, otherResult := otherAttempt(scope, 3)
	for _, e := range []e2proxy.Event{other, otherResult} {
		if err := client.Record(ctx, e); err != nil {
			t.Fatal("client stopped recording after a limit refusal", err)
		}
	}
	client.Abort()
	<-done
}

// 이미 끝난 실행(마감·fence된 실행)의 근거 조회는 지금처럼 연결을 끊고 클라이언트를 실패로 둔다.
func TestClientVerificationFinishedRunStillDisconnects(t *testing.T) {
	host, _, scope := fixture(t)
	path, ctx, done := serveTestHost(t, host)
	client, err := OpenClient(ctx, path, scope, "revision-host", testProofLimit)
	if err != nil {
		t.Fatal(err)
	}
	intent, result := hostSentEvents(scope)
	for _, e := range []e2proxy.Event{intent, result} {
		if err := client.Record(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	host.mu.Lock()
	r := host.active[scope.RunRef]
	if r != nil {
		r.fenced = true
	}
	host.mu.Unlock()
	if r == nil {
		t.Fatal("no active run")
	}
	ref := ObservationRef{CallRef: result.CallRef, AttemptID: result.AttemptID, Sequence: result.Sequence}
	if _, err := client.ObservedAt(ctx, ref); !errors.Is(err, ErrUnavailable) || errors.Is(err, ErrNotReady) || errors.Is(err, ErrProofLimit) {
		t.Fatal("finished run lookup was not a disconnecting failure", err)
	}
	other, _ := otherAttempt(scope, 3)
	if err := client.Record(ctx, other); !errors.Is(err, ErrUnavailable) {
		t.Fatal("client kept recording after a finished-run refusal", err)
	}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("Host kept the connection for a finished run")
	}
}
