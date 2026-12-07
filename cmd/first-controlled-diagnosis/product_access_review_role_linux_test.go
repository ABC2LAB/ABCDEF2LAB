//go:build linux

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/report"
	"github.com/Autumn-27/artex/server"
)

// 설치 GRANT를 적용한 product_runtime이 새 완료 결과 칸을 실제로 INSERT할 수 있는지 본다.
func TestAccessReviewResultInstalledRuntimeInsert(t *testing.T) {
	roles := newProductRoleDB(t, "access_review_result")
	ctx := t.Context()
	original, err := roles.installer.CreateTask("synthetic access review role", "stored result only", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	store := roles.installer.Exploration(original.ExplorationID)
	intent, err := store.AddIntent(map[string]any{"description": "synthetic object read"}, 1, nil, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	const runRef = "run-access-review-role"
	evidence, err := json.Marshal(map[string]any{"trusted": map[string]any{
		"classification": "completed",
		"execution":      map[string]any{"scope": map[string]string{"TaskRef": strconv.FormatInt(original.ID, 10), "RunRef": runRef}, "intent_id": intent},
		"call":           map[string]any{"call_ref": "access-review-role-call", "intent_id": intent},
	}})
	if err != nil {
		t.Fatal(err)
	}
	candidate := db.DiagnosticCandidate{TaskID: original.ID, IntentID: intent, RunRef: runRef, CallRef: "access-review-role-call",
		VulnClass: "idor", Name: "synthetic object access", Summary: "synthetic", Classification: "completed",
		Verification: "manual_review_required", EvidenceVersion: 1, Evidence: string(evidence),
		EvidenceDigest: db.DiagnosticEvidenceDigest(string(evidence)), ObservedAt: time.Now().UTC()}
	candidateID, err := store.RecordDiagnosticCandidate(ctx, candidate)
	if err != nil {
		t.Fatal(err)
	}
	var requestID int64
	err = roles.installer.QueryRowContext(ctx, `INSERT INTO diagnostic_candidate_verification_requests
		(task_id,candidate_id,original_run_ref,original_evidence_version,original_evidence_digest,requester,request_key,method)
		VALUES($1,$2,$3,1,$4,'fixture','role-result-request-001','e3/v1') RETURNING id`,
		original.ID, candidateID, runRef, candidate.EvidenceDigest).Scan(&requestID)
	if err != nil {
		t.Fatal(err)
	}
	empty := sha256.Sum256([]byte("[]"))
	if _, err := roles.installer.ExecContext(ctx, `INSERT INTO diagnostic_candidate_verification_events
		(request_id,step,process_state,reason,sources,sources_digest,rule_version)
		VALUES($1,1,'requested','selected_by_user','[]'::json,$2,'selected/e3-v1')`, requestID, hex.EncodeToString(empty[:])); err != nil {
		t.Fatal(err)
	}
	followup, err := roles.installer.CreateTask("synthetic access review followup", "no target send", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := roles.installer.ExecContext(ctx, `UPDATE tasks SET paused=true,queued=false WHERE id=$1`, followup.ID); err != nil {
		t.Fatal(err)
	}
	roles.trace.setStep("접근통제 완료 결과 저장(제품 실행 역할)")
	if err := server.StartAccessReviewExecution(ctx, roles.runtime, requestID, followup.ID, runRef,
		strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64), server.AccessReviewApplied{
			Class: report.AccessClassBOLA, DirectObjectReference: true, PolicyChoice: "owner_only",
			PolicyOrigin: report.AccessPolicyOriginOperator, PolicyStatedBy: "fixture", PolicyStatedAt: time.Now().UTC(),
			ReadDirection: report.AccessReadDirectionObservation, OwnerAccountLabel: "tester-b", CrossAccountLabel: "tester-a",
		}); err != nil {
		t.Fatal("runtime start:", err)
	}
	result := &report.DiagnosticAccessResult{OracleValue: "undecidable", TargetSent: true,
		OracleReasons: []string{"object_ownership_unverified"}, ProductReasons: []string{}}
	if err := server.FinishAccessReview(ctx, roles.runtime, requestID, runRef, "completed", "insufficient", server.AccessReviewReasonUndecidable, result); err != nil {
		t.Fatal("runtime finish:", err)
	}
	var observed bool
	var detail []byte
	if err := roles.api.QueryRowContext(ctx, `SELECT e3_target_observed,e3_result FROM diagnostic_candidate_verification_events
		WHERE request_id=$1 AND step=3`, requestID).Scan(&observed, &detail); err != nil || observed {
		t.Fatalf("stored result: observed=%v err=%v", observed, err)
	}
	var saved struct {
		TargetSent    bool     `json:"target_sent"`
		OracleReasons []string `json:"oracle_reasons"`
	}
	if json.Unmarshal(detail, &saved) != nil || !saved.TargetSent || len(saved.OracleReasons) != 1 || saved.OracleReasons[0] != "object_ownership_unverified" {
		t.Fatalf("stored result differs from closed codes: %+v", saved)
	}
	roles.requireNoRoleFailures(t)
}
