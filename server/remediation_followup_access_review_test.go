package server

import (
	"testing"

	"github.com/Autumn-27/artex/report"
)

func TestFollowupCandidateEntryID(t *testing.T) {
	for entry, want := range map[string]int64{"candidate-30": 30, "candidate-1": 1} {
		if got, ok := FollowupCandidateEntryID(entry); !ok || got != want {
			t.Fatalf("%s: %d %v", entry, got, ok)
		}
	}
	for _, entry := range []string{"candidate-0", "candidate-030", "candidate-", "candidate-x", "product-verdict-3", "finding-3", "candidate--3", "candidate-+3"} {
		if _, ok := FollowupCandidateEntryID(entry); ok {
			t.Fatalf("%s accepted", entry)
		}
	}
}

// 후속 검토가 확정해 후보 항목에 투영된 판정을 원본으로 한 이행점검 결과는, 지금 보고서 투영이 확정일 때만 현재 결과로 남는다.
func TestReconcileRemediationFollowupCandidateEntries(t *testing.T) {
	entry := func(id, verification, outcome string, stale bool) report.DiagnosticEntry {
		return report.DiagnosticEntry{ID: id, Kind: "candidate", Verification: verification, Outcome: outcome, Stale: stale}
	}
	out := report.DiagnosticReport{
		Entries: []report.DiagnosticEntry{
			entry("candidate-30", report.AccessReviewVerification, "confirmed", false),
			entry("candidate-31", report.AccessReviewVerification, "insufficient", false),
			entry("candidate-32", report.AccessReviewVerification, "confirmed", true),
			entry("candidate-33", "selected_model_review_v1", "confirmed", false),
		},
		RemediationFollowups: []report.DiagnosticRemediationFollowup{
			{EntryID: "candidate-30", RequestID: 1, State: "completed", Outcome: "fixed", Reason: "fixed"},
			{EntryID: "candidate-31", RequestID: 2, State: "completed", Outcome: "fixed", Reason: "fixed"},
			{EntryID: "candidate-32", RequestID: 3, State: "completed", Outcome: "fixed", Reason: "fixed"},
			{EntryID: "candidate-33", RequestID: 4, State: "completed", Outcome: "fixed", Reason: "fixed"},
			{EntryID: "candidate-34", RequestID: 5, State: "completed", Outcome: "fixed", Reason: "fixed"},
		},
	}
	reconcileRemediationFollowupProductVerdicts(&out)
	for i, row := range out.RemediationFollowups {
		current := i == 0
		if current != (!row.Stale && row.Outcome == "fixed") || !current && row.Reason != "original_verdict_unverified" {
			t.Fatalf("%s: %+v", row.EntryID, row)
		}
	}
}
