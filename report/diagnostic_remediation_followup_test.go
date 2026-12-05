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
	// v1 범위 안내(팀 결정 6B): 읽기 기반·기능 비교 확정은 아직 자동 재현하지 않는다고 HTML·DOCX 둘 다 적는다
	const v1Notice = "v1은 표식 기반 확정만 자동 재현합니다."
	html, err := DiagnosticHTML(in)
	if err != nil || !strings.Contains(string(html), "execution_interrupted") || !strings.Contains(string(html), "product-verdict-77") ||
		!strings.Contains(string(html), v1Notice) {
		t.Fatalf("HTML followup missing: %v", err)
	}
	docx, err := DiagnosticDOCX(in)
	if err != nil {
		t.Fatalf("DOCX followup missing: %v", err)
	}
	if doc := string(readWord(t, docx)["word/document.xml"]); !strings.Contains(doc, "execution_interrupted") || !strings.Contains(doc, v1Notice) {
		t.Fatal("DOCX followup missing")
	}
}
