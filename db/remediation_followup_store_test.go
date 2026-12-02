package db

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/followup"
	"github.com/Autumn-27/artex/oracle"
)

func TestCreateRemediationFollowupRequestIdempotenceAndBinding(t *testing.T) {
	d := e3TestDB(t)
	f := e3FixtureFor(t, d, oracle.Confirmed, true)
	verdict, err := d.RecordProductVerdict(t.Context(), productVerdictFor(f.taskID, "followup-request-run", "book", oracle.Confirmed))
	if err != nil {
		t.Fatal(err)
	}
	entry := "product-verdict-" + strconv.FormatInt(verdict.VerdictID, 10)
	source, err := LoadDiagnosticRemediationSource(t.Context(), d.DB, f.taskID, entry)
	if err != nil {
		t.Fatal(err)
	}
	record, err := d.SaveDiagnosticRemediation(t.Context(), f.taskID, entry, source.SourceDigest, nil)
	if err != nil {
		t.Fatal(err)
	}
	selection := FollowupSelection{RecordID: record.ID, EntryID: entry, OriginalDigest: record.Bundle.InputDigest}
	created, err := d.CreateRemediationFollowupRequest(t.Context(), f.taskID, "ARTEX", "synthetic-followup-001", []FollowupSelection{selection})
	if err != nil || created.ID <= 0 || created.Latest.State != "requested" || len(created.Items) != 1 || created.Items[0] != selection {
		t.Fatalf("request missing or unbound: %+v err=%v", created, err)
	}
	replayed, err := d.CreateRemediationFollowupRequest(t.Context(), f.taskID, "ARTEX", "synthetic-followup-001", []FollowupSelection{selection})
	if err != nil || replayed.ID != created.ID {
		t.Fatalf("idempotent request changed: %+v err=%v", replayed, err)
	}
	if _, err := d.CreateRemediationFollowupRequest(t.Context(), f.taskID, "ARTEX", "synthetic-followup-001",
		[]FollowupSelection{{RecordID: record.ID, EntryID: entry, OriginalDigest: "bad"}}); !errors.Is(err, ErrRemediationFollowupInput) {
		t.Fatalf("invalid digest accepted: %v", err)
	}
	other, err := d.CreateTask("other source", "synthetic only", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.CreateRemediationFollowupRequest(t.Context(), other.ID, "ARTEX", "synthetic-followup-002", []FollowupSelection{selection}); err == nil {
		t.Fatal("cross-task original record accepted")
	}
	read, err := d.RemediationFollowupRequest(t.Context(), f.taskID, "ARTEX", "synthetic-followup-001")
	if err != nil || read.ID != created.ID || read.Latest.Step != 1 {
		t.Fatalf("history not readable: %+v err=%v", read, err)
	}
	plan := FollowupPlan{Digest: strings.Repeat("a", 64), ScopeDigest: strings.Repeat("b", 64),
		MaxRequests: 10, RequestTimeoutMS: 10000, ExpiresAt: time.Now().Add(time.Hour)}
	if err := d.PlanRemediationFollowup(t.Context(), created.ID, plan); err != nil {
		t.Fatal(err)
	}
	if err := d.AppendRemediationFollowupEvent(t.Context(), created.ID, "approved", "approved", "approval-synthetic", 0, ""); err != nil {
		t.Fatal(err)
	}
	if err := d.AppendRemediationFollowupEvent(t.Context(), created.ID, "running", "running", "approval-synthetic", other.ID, "run-followup-synthetic"); err != nil {
		t.Fatal(err)
	}
	result := FollowupResult{Position: 1, Outcome: followup.Fixed, Reason: followup.ReasonCrossReadDenied,
		RuleVersion: followup.Version, EvidenceDigest: strings.Repeat("c", 64),
		AuditRefs: []FollowupAuditRef{{CallRef: "call_synthetic", AttemptRef: "attempt_synthetic"}}}
	if err := d.CompleteRemediationFollowup(t.Context(), created.ID, []FollowupResult{result}); err != nil {
		t.Fatal(err)
	}
	if err := d.CompleteRemediationFollowup(t.Context(), created.ID, []FollowupResult{result}); !errors.Is(err, ErrRemediationFollowupConflict) {
		t.Fatalf("terminal verdict overwritten: %v", err)
	}
	read, err = d.RemediationFollowupRequest(t.Context(), f.taskID, "ARTEX", "synthetic-followup-001")
	if err != nil || read.Latest.State != "completed" || read.Plan == nil || len(read.Results) != 1 || read.Results[0].Outcome != followup.Fixed ||
		len(read.Events) != 6 || read.Events[0].State != "requested" || read.Events[5] != read.Latest {
		t.Fatalf("completed result unavailable: %+v err=%v", read, err)
	}
	listed, err := d.ListRemediationFollowupRequests(t.Context(), f.taskID, "ARTEX")
	if err != nil || len(listed) != 1 || listed[0].ID != created.ID || len(listed[0].Events) != 6 {
		t.Fatalf("history list unavailable: %+v err=%v", listed, err)
	}
	if foreign, err := d.ListRemediationFollowupRequests(t.Context(), f.taskID, "other"); err != nil || len(foreign) != 0 {
		t.Fatalf("foreign requester read history: %+v err=%v", foreign, err)
	}
}

func TestRemediationFollowupOriginalCannotBeApprovedTwice(t *testing.T) {
	d := e3TestDB(t)
	f := e3FixtureFor(t, d, oracle.Confirmed, true)
	verdict, err := d.RecordProductVerdict(t.Context(), productVerdictFor(f.taskID, "followup-exclusive-run", "book", oracle.Confirmed))
	if err != nil {
		t.Fatal(err)
	}
	entry := "product-verdict-" + strconv.FormatInt(verdict.VerdictID, 10)
	source, err := LoadDiagnosticRemediationSource(t.Context(), d.DB, f.taskID, entry)
	if err != nil {
		t.Fatal(err)
	}
	record, err := d.SaveDiagnosticRemediation(t.Context(), f.taskID, entry, source.SourceDigest, nil)
	if err != nil {
		t.Fatal(err)
	}
	item := FollowupSelection{RecordID: record.ID, EntryID: entry, OriginalDigest: record.Bundle.InputDigest}
	plan := FollowupPlan{Digest: strings.Repeat("a", 64), ScopeDigest: strings.Repeat("b", 64),
		MaxRequests: 10, RequestTimeoutMS: 10000, ExpiresAt: time.Now().Add(time.Hour)}
	request := func(key string) FollowupRequest {
		q, err := d.CreateRemediationFollowupRequest(t.Context(), f.taskID, "ARTEX", key, []FollowupSelection{item})
		if err != nil {
			t.Fatal(err)
		}
		if err := d.PlanRemediationFollowup(t.Context(), q.ID, plan); err != nil {
			t.Fatal(err)
		}
		return q
	}
	first, second := request("synthetic-exclusive-001"), request("synthetic-exclusive-002")
	type approval struct {
		id  int64
		err error
	}
	start := make(chan struct{})
	out := make(chan approval, 2)
	for _, id := range []int64{first.ID, second.ID} {
		go func(id int64) {
			<-start
			out <- approval{id: id, err: d.AppendRemediationFollowupEvent(t.Context(), id,
				"approved", "operator_approved", "approval-synthetic", 0, "")}
		}(id)
	}
	close(start)
	a, b := <-out, <-out
	if (a.err == nil) == (b.err == nil) {
		t.Fatalf("concurrent approvals must have one winner: %v / %v", a.err, b.err)
	}
	winner, loser := a.id, b.id
	if a.err != nil {
		winner, loser = b.id, a.id
	}
	if err := d.AppendRemediationFollowupEvent(t.Context(), winner, "cancelled", "operator_cancelled", "", 0, ""); err != nil {
		t.Fatal(err)
	}
	if err := d.AppendRemediationFollowupEvent(t.Context(), loser, "approved", "operator_approved", "approval-synthetic", 0, ""); err != nil {
		t.Fatal("terminal request did not release original", err)
	}
}
