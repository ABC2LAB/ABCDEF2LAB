//go:build linux

package e2host

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// 회차 시작 전 확인(2026-12-01 사용자 결정): 이전 실행이 결과 불명 시도와 함께 끊겨 열린 저널이 남으면 Admission이
// RecoveryRequired를 알리고, 새 Open도 같은 오류(ErrRecoveryRequired, ErrUnavailable로도 보임)로 막힌다. 운영자 복구
// 기록이 생기면 다시 열 수 있다. 활성 실행이 있는 동안은 복구 필요가 아니라 열 수 없음(ActiveRuns)이다.
func TestHostAdmissionReportsRecoveryRequired(t *testing.T) {
	host, _, scope := fixture(t)
	if got, err := host.Admission(t.Context()); err != nil || got != (AdmissionStatus{OpenAllowed: true}) {
		t.Fatalf("fresh Host admission = %+v, %v", got, err)
	}
	session, err := host.Open(t.Context(), scope, "revision-host", testProofLimit)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := host.Admission(t.Context()); err != nil || got != (AdmissionStatus{ActiveRuns: 1}) {
		t.Fatalf("admission during an active run = %+v, %v", got, err)
	}
	intent, _ := hostSentEvents(scope)
	if err := session.Record(t.Context(), intent); err != nil {
		t.Fatal(err)
	}
	if err := session.Abort(); err != nil {
		t.Fatal(err)
	}
	if got, err := host.Admission(t.Context()); err != nil || got != (AdmissionStatus{RecoveryRequired: true}) {
		t.Fatalf("admission with an unrecovered open journal = %+v, %v", got, err)
	}
	next := scope
	next.RunRef = "run-blocked-by-open-journal"
	if _, err := host.Open(t.Context(), next, "revision-host", testProofLimit); !errors.Is(err, ErrRecoveryRequired) || !errors.Is(err, ErrUnavailable) {
		t.Fatal("open with an unrecovered journal did not report recovery required", err)
	}
	before, err := host.InspectUnfinished(t.Context(), scope.RunRef)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := host.RecoverUnfinished(t.Context(), RecoveryRequest{RunRef: scope.RunRef, ExpectedRevision: before.Head.Revision,
		ExpectedCheckpoint: before.Head.Checkpoint.MAC, Operator: "operator-1"}, dockerFixture(t, "exited"), "testproject", testSelfID); err != nil {
		t.Fatal("operator recovery", err)
	}
	if got, err := host.Admission(t.Context()); err != nil || got != (AdmissionStatus{OpenAllowed: true}) {
		t.Fatalf("admission after operator recovery = %+v, %v", got, err)
	}
}

// 다른 무결성 문제(head와 저널이 어긋남)는 복구 필요가 아니라 오류다. 화면이 'E② 복구 필요'로 잘못 안내하지 않게 한다.
func TestHostAdmissionIntegrityFailureIsNotRecoveryRequired(t *testing.T) {
	host, _, scope := fixture(t)
	session, err := host.Open(t.Context(), scope, "revision-host", testProofLimit)
	if err != nil {
		t.Fatal(err)
	}
	if err := session.Seal(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got, err := host.Admission(t.Context()); err != nil || got != (AdmissionStatus{OpenAllowed: true}) {
		t.Fatalf("admission after a sealed run = %+v, %v", got, err)
	}
	digest := sha256.Sum256([]byte(scope.RunRef))
	if err := os.WriteFile(filepath.Join(host.root, hex.EncodeToString(digest[:]), "events.jsonl"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := host.Admission(t.Context())
	if err == nil || errors.Is(err, ErrRecoveryRequired) || got.RecoveryRequired || got.OpenAllowed {
		t.Fatalf("damaged head admission = %+v, %v", got, err)
	}
}

// status 연산은 세션 없이 한 번 답하고 연결을 닫는다. 실행 세션을 열지 않으므로 Host 활성 실행 수가 바뀌지 않는다.
func TestQueryAdmissionOverSocket(t *testing.T) {
	host, _, scope := fixture(t)
	path := filepath.Join(t.TempDir(), "audit.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	go func() {
		for {
			conn, err := listener.AcceptUnix()
			if err != nil {
				return
			}
			go host.serveConn(ctx, conn, uint32(os.Geteuid()))
		}
	}()
	if got, err := QueryAdmission(ctx, path); err != nil || got != (AdmissionStatus{OpenAllowed: true}) {
		t.Fatalf("socket admission = %+v, %v", got, err)
	}
	session, err := host.Open(ctx, scope, "revision-host", testProofLimit)
	if err != nil {
		t.Fatal(err)
	}
	intent, _ := hostSentEvents(scope)
	if err := session.Record(ctx, intent); err != nil {
		t.Fatal(err)
	}
	if err := session.Abort(); err != nil {
		t.Fatal(err)
	}
	if got, err := QueryAdmission(ctx, path); err != nil || got != (AdmissionStatus{RecoveryRequired: true}) {
		t.Fatalf("socket admission with an unrecovered journal = %+v, %v", got, err)
	}
	// 같은 연결에서 status 뒤 다른 연산을 받지 않는다(한 번 묻고 닫음).
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Write([]byte("{\"operation\":\"status\"}\n{\"operation\":\"status\"}\n")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4096)
	n, _ := conn.Read(buf)
	for {
		m, err := conn.Read(buf[n:])
		n += m
		if err != nil {
			break
		}
	}
	if lines := countLines(buf[:n]); lines != 1 {
		t.Fatalf("status connection answered %d lines, want 1", lines)
	}
	if _, err := QueryAdmission(ctx, filepath.Join(t.TempDir(), "missing.sock")); !errors.Is(err, ErrUnavailable) {
		t.Fatal("missing socket not unavailable", err)
	}
}

func countLines(b []byte) int {
	n := 0
	for _, c := range b {
		if c == '\n' {
			n++
		}
	}
	return n
}

// #1046 이동찬 P2: 복구 기록 없는 열린 저널이라도 운영자 복구가 풀 수 없는 경우(저널 손상, 결과 없는 시도 없음)는 복구 필요가
// 아니라 오류다. 'E② 복구 필요'로 안내하면 운영자 복구가 그 저널을 검증하지 못해 풀리지 않는다.
func TestHostAdmissionOpenJournalNotRecoverableIsNotRecoveryRequired(t *testing.T) {
	for _, mode := range []string{"damaged", "no-pending"} {
		t.Run(mode, func(t *testing.T) {
			host, _, scope := fixture(t)
			session, err := host.Open(t.Context(), scope, "revision-host", testProofLimit)
			if err != nil {
				t.Fatal(err)
			}
			intent, result := hostSentEvents(scope)
			if err := session.Record(t.Context(), intent); err != nil {
				t.Fatal(err)
			}
			if mode == "no-pending" {
				if err := session.Record(t.Context(), result); err != nil {
					t.Fatal(err)
				}
			}
			if err := session.Abort(); err != nil {
				t.Fatal(err)
			}
			if mode == "damaged" {
				digest := sha256.Sum256([]byte(scope.RunRef))
				if err := os.WriteFile(filepath.Join(host.root, hex.EncodeToString(digest[:]), "events.jsonl"), []byte("{}"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			got, err := host.Admission(t.Context())
			if err == nil || errors.Is(err, ErrRecoveryRequired) || got.RecoveryRequired || got.OpenAllowed {
				t.Fatalf("풀 수 없는 열린 저널 admission = %+v, %v", got, err)
			}
			next := scope
			next.RunRef = "run-after-unrecoverable-journal"
			if _, err := host.Open(t.Context(), next, "revision-host", testProofLimit); err == nil || errors.Is(err, ErrRecoveryRequired) {
				t.Fatal("풀 수 없는 열린 저널인데 Open이 복구 필요로 안내함", err)
			}
		})
	}
}
