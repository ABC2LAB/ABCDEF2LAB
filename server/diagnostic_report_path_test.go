package server

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestReportEvidenceOmitsExactAttemptPaths(t *testing.T) {
	raw := `{"tool_output":"request_path is a diagnostic label","trusted":{"call":{"observations":[{"endpoint":"/books/{id}","request_path":"/books/12","request_path_digest":"synthetic-digest","response_redirect_path":"/private/login"}]}},"related_calls":[{"trusted":{"call":{"observations":[{"request_path":"/books/27","request_path_digest":"another-digest","response_redirect_path":"/private/next"}]}}}]}`
	visible := withoutExactObservationPaths(raw)
	if strings.Contains(visible, "/books/12") || strings.Contains(visible, "/books/27") || strings.Contains(visible, "synthetic-digest") || strings.Contains(visible, "another-digest") ||
		strings.Contains(visible, "/private/login") || strings.Contains(visible, "/private/next") {
		t.Fatalf("exact path leaked in report evidence: %s", visible)
	}
	var object map[string]any
	if err := json.Unmarshal([]byte(visible), &object); err != nil || object["tool_output"] != "request_path is a diagnostic label" {
		t.Fatalf("report projection lost unrelated evidence: %v", err)
	}
	if withoutExactObservationPaths(`plain evidence`) != `plain evidence` {
		t.Fatal("plain legacy evidence changed")
	}
}
