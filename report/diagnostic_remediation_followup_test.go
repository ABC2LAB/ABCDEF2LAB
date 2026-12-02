package report

import (
	"strings"
	"testing"
)

func TestDiagnosticRemediationFollowupKeepsOriginalAndRecentAttemptSeparate(t *testing.T) {
	in := diagnosticFixture()
	in.ProductConfirmed = []DiagnosticProductConfirmation{{VerdictID: "77", ResourceType: "document", EvidenceCalls: 1}}
	in.RemediationFollowups = []DiagnosticRemediationFollowup{{EntryID: "product-verdict-77", RequestID: 20,
		State: "failed", Reason: "execution_interrupted", PreviousOutcome: "fixed"}}
	prepared, err := PrepareDiagnostic(in)
	if err != nil || prepared.Confirmed < 1 || len(prepared.ProductConfirmed) != 1 || len(prepared.RemediationFollowups) != 1 ||
		prepared.RemediationFollowups[0].Outcome != "" {
		t.Fatalf("original and current result mixed: %v", err)
	}
	html, err := DiagnosticHTML(in)
	if err != nil || !strings.Contains(string(html), "execution_interrupted") || !strings.Contains(string(html), "product-verdict-77") {
		t.Fatalf("HTML followup missing: %v", err)
	}
	docx, err := DiagnosticDOCX(in)
	if err != nil || !strings.Contains(string(readWord(t, docx)["word/document.xml"]), "execution_interrupted") {
		t.Fatalf("DOCX followup missing: %v", err)
	}
}
