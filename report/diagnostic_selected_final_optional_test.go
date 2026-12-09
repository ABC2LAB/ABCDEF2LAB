package report

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
	"time"
)

func TestSelectedModelFinalRequiredFieldsByMethod(t *testing.T) {
	evidence := "{}"
	sum := sha256.Sum256([]byte(evidence))
	digest := hex.EncodeToString(sum[:])
	now := time.Now().UTC()
	base := DiagnosticReport{TaskID: 81, GeneratedAt: now, Run: &DiagnosticRun{VerificationVersion: "selected/llm-v1"},
		Entries: []DiagnosticEntry{{
			ID: "candidate-1", Kind: "candidate", VulnClass: "information_disclosure", Title: "Synthetic selected candidate",
			Evidence: evidence, Digest: digest, EvidenceVersion: 1, Outcome: "model_supported",
			Verification: "selected_model_review_v1", AssessmentStatus: "model_supported", AssessmentReason: "selected_model_evidence_checked",
			LatestVerification: &DiagnosticLatestVerification{
				State: "completed", Verdict: "model_supported", Reason: "model_evidence_checked",
				Method: "llm/v1", EvidenceDigest: digest, RequestedAt: now,
				Sources: []DiagnosticVerificationSourceRef{
					{"original-call", "original-attempt", strings.Repeat("a", 64)},
					{"followup-call", "followup-attempt", strings.Repeat("b", 64)},
				},
				Final: &DiagnosticFinalReview{Claim: "Observed disclosure", Reason: "Independent observations support the concern",
					NormalExplanation: "A public example could be expected", Limitations: "Only approved read path checked",
					Remediation: "Remove the disclosure", VerificationCriteria: "Repeat the approved read after fixing"},
			},
		}}}
	if _, err := PrepareDiagnostic(base); err != nil {
		t.Fatalf("complete llm/v1 final rejected: %v", err)
	}
	for _, method := range []string{"llm/v1", "llm/v2"} {
		t.Run(method, func(t *testing.T) {
			report := base
			report.Entries = append([]DiagnosticEntry(nil), base.Entries...)
			latest := *base.Entries[0].LatestVerification
			final := *latest.Final
			final.NormalExplanation, final.Limitations, final.Remediation, final.VerificationCriteria = "", "", "", ""
			latest.Method, latest.Final = method, &final
			report.Entries[0].LatestVerification = &latest
			_, err := PrepareDiagnostic(report)
			if method == "llm/v1" && err != ErrExportBlocked {
				t.Fatalf("llm/v1 accepted a missing normal explanation and other final fields: %v", err)
			}
			if method == "llm/v2" && err != nil {
				t.Fatalf("llm/v2 rejected claim and reason with optional fields empty: %v", err)
			}
		})
	}
}

func TestSelectedModelBusinessQuestionLimit(t *testing.T) {
	latest := &DiagnosticLatestVerification{BusinessQuestions: make([]DiagnosticBusinessQuestion, 5)}
	size := 0
	if validSelectedModelReview(latest, &size, true) {
		t.Fatal("accepted more than four business questions")
	}
}
