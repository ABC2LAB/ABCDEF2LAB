package e2live

import (
	"errors"
	"fmt"
	"testing"

	"github.com/Autumn-27/artex/e2host"
	"github.com/Autumn-27/artex/e3contract"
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
