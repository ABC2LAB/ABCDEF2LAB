package e2live

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/Autumn-27/artex/e2host"
	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/transmit"
)

// 감사 Host의 "아직 못 답함"(시한 초과)·근거 상한은 무결성 실패가 아닌 따로 된 E③ 오류로 옮긴다. 그 밖의 오류는 지금처럼
// 무결성 실패 쪽이다(호출자가 ErrJournalIntegrity로 옮김).
func TestJournalPendingSeparatesHostStateFromIntegrity(t *testing.T) {
	if got := journalPending(fmt.Errorf("retry deadline: %w", e2host.ErrNotReady)); !errors.Is(got, e3contract.ErrJournalVerificationPending) || errors.Is(got, e3contract.ErrJournalIntegrity) {
		t.Fatal("not ready was not mapped to verification pending", got)
	}
	if got := journalPending(e2host.ErrProofLimit); !errors.Is(got, e3contract.ErrJournalProofLimit) || errors.Is(got, e3contract.ErrJournalIntegrity) {
		t.Fatal("proof limit was not mapped to its own error", got)
	}
	for _, err := range []error{e2host.ErrUnavailable, errors.New("journal read failed")} {
		if journalPending(err) != nil {
			t.Fatal("integrity-side error was treated as pending", err)
		}
	}
}

// 실제 소켓 조회가 첫 not_ready 뒤 느린 응답 때문에 시한에 끊겨도 E③에는
// 저널 무결성 오류가 아닌 근거 확인 대기로 전달된다.
func TestSlowHostRetryMapsToJournalVerificationPending(t *testing.T) {
	path := filepath.Join(t.TempDir(), "slow-host.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	t.Cleanup(func() { close(done); _ = listener.Close() })
	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			return
		}
		defer conn.Close()
		reader := bufio.NewScanner(conn)
		encoder := json.NewEncoder(conn)
		observed := 0
		for reader.Scan() {
			var request struct {
				Operation string `json:"operation"`
			}
			if json.Unmarshal(reader.Bytes(), &request) != nil {
				return
			}
			if request.Operation != "observed" {
				if encoder.Encode(map[string]any{"ok": true}) != nil {
					return
				}
				continue
			}
			observed++
			if observed > 1 {
				select {
				case <-time.After(8 * time.Second):
				case <-done:
					return
				}
			}
			if encoder.Encode(map[string]any{"not_ready": true}) != nil {
				return
			}
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	client, err := e2host.OpenClient(ctx, path, transmit.Scope{RunRef: "run-slow-pending"}, "revision-host", e2host.MaxProofLimit)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Abort()
	_, err = client.ObservedAt(ctx, e2host.ObservationRef{CallRef: "call-slow", AttemptID: "attempt-slow", Sequence: 1})
	mapped := journalPending(err)
	if !errors.Is(mapped, e3contract.ErrJournalVerificationPending) ||
		errors.Is(mapped, e3contract.ErrJournalIntegrity) {
		t.Fatal("느린 Host 재조회가 E③ 근거 확인 대기로 이어지지 않음", err)
	}
}
