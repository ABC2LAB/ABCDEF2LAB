package db

import (
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/oracle"
)

func TestProductVerdictRemediationSourceAndSave(t *testing.T) {
	d := e3TestDB(t)
	f := e3FixtureFor(t, d, oracle.Confirmed, true)
	confirmed, err := d.RecordProductVerdict(t.Context(), productVerdictFor(f.taskID, "product-remediation-run", "book", oracle.Confirmed))
	if err != nil {
		t.Fatal(err)
	}
	entry := "product-verdict-" + strconv.FormatInt(confirmed.VerdictID, 10)
	source, err := LoadDiagnosticRemediationSource(t.Context(), d.DB, f.taskID, entry)
	if err != nil || source.Status != "confirmed" || source.VulnClass != "idor" || source.SourceDigest == "" || source.EvidenceDigest == "" {
		t.Fatalf("product source not bound: status=%q class=%q err=%v", source.Status, source.VulnClass, err)
	}
	stored, err := d.SaveDiagnosticRemediation(t.Context(), f.taskID, entry, source.SourceDigest, nil)
	if err != nil || stored.ID <= 0 || stored.EntryID != entry || stored.Stale || stored.Bundle.InputDigest == "" {
		t.Fatalf("product remediation not saved: id=%d err=%v", stored.ID, err)
	}
	read, err := GetDiagnosticRemediationRecord(t.Context(), d.DB, f.taskID, entry)
	if err != nil || read == nil || read.ID != stored.ID || read.Stale {
		t.Fatalf("saved product remediation not readable: %+v err=%v", read, err)
	}
	undecidable, err := d.RecordProductVerdict(t.Context(), productVerdictFor(f.taskID, "product-remediation-run", "note", oracle.Undecidable))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := LoadDiagnosticRemediationSource(t.Context(), d.DB, f.taskID, "product-verdict-"+strconv.FormatInt(undecidable.VerdictID, 10)); !errors.Is(err, ErrDiagnosticRemediation) {
		t.Fatalf("undecidable product verdict accepted: %v", err)
	}
	seal := SealCheckRecord{Limit: 128, TaskID: f.taskID, RunRef: "product-remediation-run",
		Head:   ProductCheckpoint{JournalID: "journal-synthetic", Sequence: 20, MAC: strings.Repeat("e", 64)},
		Checks: []SealCheck{{Sequence: 12, MAC: strings.Repeat("c", 64), Included: false}}}
	if err := d.RecordSealCheck(t.Context(), seal); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadDiagnosticRemediationSource(t.Context(), d.DB, f.taskID, entry); !errors.Is(err, ErrDiagnosticRemediation) {
		t.Fatalf("failed seal accepted as remediation source: %v", err)
	}
	read, err = GetDiagnosticRemediationRecord(t.Context(), d.DB, f.taskID, entry)
	if err != nil || read == nil || !read.Stale {
		t.Fatalf("failed seal did not stale stored remediation: %+v err=%v", read, err)
	}
}
