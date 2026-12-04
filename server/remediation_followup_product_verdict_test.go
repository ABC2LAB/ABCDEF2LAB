package server

import (
	"errors"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/oracle"
)

func TestReadFollowupProductVerdictUsesVerifiedProductIssuance(t *testing.T) {
	s, _, _ := trafficEvidenceServer(t)
	task := productListTask(t, s.m.pg)
	confirmed := storeProductVerdictKind(t, s.m.pg, task, "document", "revision-1", oracle.Confirmed)
	unconfirmed := storeProductVerdictKind(t, s.m.pg, task, "note", "revision-1", oracle.Undecidable)
	got, err := ReadFollowupProductVerdict(t.Context(), s.m.pg.DB, task, confirmed.VerdictID, productListJob)
	if err != nil || got.Value != oracle.Confirmed || got.ResourceType != "document" ||
		got.Binding.JobRef != productListJob || got.Binding.RunRef != "product-run-list" ||
		got.Binding.Policy.DigestSHA256 != productListDeclaration() {
		t.Fatalf("confirmed product source: %+v, %v", got, err)
	}
	for name, tc := range map[string]struct {
		task, verdict int64
		job           string
	}{
		"other job":       {task, confirmed.VerdictID, "job-other"},
		"undecidable":     {task, unconfirmed.VerdictID, productListJob},
		"other task":      {task + 1, confirmed.VerdictID, productListJob},
		"missing verdict": {task, confirmed.VerdictID + unconfirmed.VerdictID + 100, productListJob},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ReadFollowupProductVerdict(t.Context(), s.m.pg.DB, tc.task, tc.verdict, tc.job); !errors.Is(err, ErrFollowupProductVerdictUnavailable) {
				t.Fatalf("unexpected source: %v", err)
			}
		})
	}
	seal := db.SealCheckRecord{Limit: 128, TaskID: task, RunRef: "product-run-list",
		Head: db.ProductCheckpoint{JournalID: "journal-synthetic", Sequence: 12,
			MAC: "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"},
		Checks: []db.SealCheck{{Sequence: 12,
			MAC: "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc", Included: false}}}
	if err := s.m.pg.RecordSealCheck(t.Context(), seal); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadFollowupProductVerdict(t.Context(), s.m.pg.DB, task, confirmed.VerdictID, productListJob); !errors.Is(err, ErrFollowupProductVerdictUnavailable) {
		t.Fatalf("seal inclusion failure promoted: %v", err)
	}
}
