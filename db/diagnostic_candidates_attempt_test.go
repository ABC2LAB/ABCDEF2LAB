package db

import (
	"errors"
	"fmt"
	"testing"
)

func TestCandidateClaimMatchesAttemptRejectsUnicodeSpaceAndControl(t *testing.T) {
	for _, ref := range []string{"attempt\u00a042", "attempt\u008542"} {
		observations := []candidateClaimObservation{{AttemptRef: ref, Method: "GET", RequestPath: "/books/42"}}
		if candidateClaimMatchesAttempt(observations, ref, "GET", "/books/42") {
			t.Errorf("공백·제어 문자가 든 시도 참조를 받음: %q", ref)
		}
	}
}

func TestDiagnosticCandidateAttemptRefPostgres(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	task, err := d.CreateTask("synthetic attempt reference", "synthetic only", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Exec("DELETE FROM tasks WHERE id=$1", task.ID)
	defer d.Exec("DELETE FROM explorations WHERE id=$1", task.ExplorationID)
	store := d.Exploration(task.ExplorationID)
	intent, err := store.AddIntent(map[string]any{"summary": "synthetic"}, 5, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	c := syntheticDiagnosticCandidate(task.ID, intent, "call-attempt")
	c.Evidence = fmt.Sprintf(`{"trusted":{"classification":"completed","execution":{"scope":{"TaskRef":"%d","RunRef":"synthetic-run"},"intent_id":%d},"call":{"call_ref":"call-attempt","intent_id":%d,"observations":[{"attempt_ref":"a1","method":"GET","request_path":"/books/42"},{"attempt_ref":"a2","method":"GET","request_path":"/books/42"}]},"output_truncated":false}}`, task.ID, intent, intent)
	c.EvidenceDigest = DiagnosticEvidenceDigest(c.Evidence)
	c.ClaimedMethod, c.ClaimedPath, c.ClaimedAttemptRef = "GET", "/books/42", "a1"
	for _, tc := range []struct {
		name   string
		method string
		path   string
	}{
		{name: "different method", method: "POST", path: "/books/42"},
		{name: "different path", method: "GET", path: "/books/43"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mismatch := c
			mismatch.ClaimedMethod, mismatch.ClaimedPath = tc.method, tc.path
			if id, err := store.RecordDiagnosticCandidate(t.Context(), mismatch); id != 0 || !errors.Is(err, ErrDiagnosticCandidate) {
				t.Fatalf("시도 a1과 다른 주장 저장: id=%d err=%v", id, err)
			}
		})
	}
	id, err := store.RecordDiagnosticCandidate(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	late := c
	late.ClaimedAttemptRef = "a2"
	if again, err := store.RecordDiagnosticCandidate(t.Context(), late); err != nil || again != id {
		t.Fatalf("다른 시도의 중복 저장: id=%d err=%v", again, err)
	}
	if method, path, ref, err := store.DiagnosticCandidateClaim(t.Context(), task.ID, id); err != nil || method != "GET" || path != "/books/42" || ref != "a1" {
		t.Fatalf("첫 시도 참조가 보관되지 않음: %q %q %q %v", method, path, ref, err)
	}
}
