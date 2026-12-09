package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/candidateverify"
	"github.com/Autumn-27/artex/claimverify"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
	"github.com/Autumn-27/artex/transmit"
)

// sealedOriginalCandidate는 Host 봉인 검사가 있는 원본 관찰 하나를 가진 선택 후보를 만든다(계정 칸은 account).
// TestCandidateAccountBoundSkipsStoredAssessmentPostgres와 같은 합성 기록이다.
func sealedOriginalCandidate(t *testing.T, s *Server, finding *db.RecordedFinding, account string) (int64, db.DiagnosticCandidate) {
	t.Helper()
	stored, err := s.m.pg.GetFinding(finding.FindingID)
	if err != nil || stored.TaskID == nil {
		t.Fatal(err)
	}
	taskID := *stored.TaskID
	if err := saveDiagnosisSelectedVerificationPolicy(t.Context(), s.m.pg.DB, taskID, passiveRunRef); err != nil {
		t.Fatal(err)
	}
	task := s.m.ResolveTask(fmt.Sprint(taskID))
	intent, err := task.Store.AddIntent(map[string]any{"description": "synthetic session read"}, 5, nil, "test")
	if err != nil {
		t.Fatal(err)
	}
	scope := transmit.Scope{TaskRef: fmt.Sprint(taskID), RunRef: passiveRunRef}
	rawScope, _ := json.Marshal(scope)
	at := time.Now().UTC()
	const policyRevision, journal = "synthetic-policy", "journal-session-round"
	mac := strings.Repeat("a", 64)
	obs := e2proxy.HTTPObservation{Sequence: 1, AttemptRef: "session-attempt-a", Method: "GET", Endpoint: "/documents", ExactFunction: true,
		RequestAuthContext: "none", RuleRef: "approved-rule", Decision: "allowed", Reason: e2proxy.Complete, StatusCode: 200,
		ResponseComplete: true, ForwardAttempted: true, AuditComplete: true, ObservedAt: at}
	headerMode := e2proxy.HeaderPreserve
	if account != "" {
		obs.RequestAuthContext, obs.RequestAccountRef = "cookie", account
		headerMode = e2proxy.HeaderTestAccountPassthrough
	}
	event := e2proxy.Event{Index: 2, Stage: "result", Receipt: e2proxy.Receipt{Version: e2proxy.JournalVersionV3, Scope: scope,
		IntentID: intent, PolicyRevision: policyRevision, CallRef: "session-call-a", AttemptID: obs.AttemptRef, Sequence: 1, Method: "GET",
		RuleRef: "approved-rule", Decision: "allowed", Reason: e2proxy.Complete, ForwardAttempted: true, RequestWritten: true,
		ResponseReceived: true, ResponseComplete: true, AuditComplete: true, StatusCode: 200, At: at.Add(25 * time.Millisecond)}}
	checkpoint := e2proxy.JournalCheckpoint{Version: e2proxy.JournalVersionV3, JournalID: journal, Sequence: 2, MAC: mac, Scope: scope}
	primary := e2runner.TrustedResult{Classification: "completed", Final: true, ProcessDrained: true, ProxyDrained: true,
		Execution:     e2proxy.ExecutionView{Scope: scope, IntentID: intent, PolicyRevision: policyRevision},
		Call:          e2proxy.CallResult{CallRef: "session-call-a", IntentID: intent, Final: true, AuditComplete: true, Observations: []e2proxy.HTTPObservation{obs}},
		SelectedProof: &e2runner.SelectedAuditProof{Event: event, Checkpoint: checkpoint}}
	primary.Execution.HeaderMode, primary.Execution.AuditComplete = headerMode, true
	evidenceCall := primary
	evidenceCall.SelectedProof = nil
	evidence, err := json.Marshal(map[string]any{"trusted": evidenceCall})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := task.Store.RecordDiagnosticCandidateWithFence(t.Context(), db.DiagnosticCandidate{TaskID: taskID, IntentID: intent,
		RunRef: passiveRunRef, CallRef: primary.Call.CallRef, VulnClass: "unlisted_new_behavior", Name: "합성 관찰", Summary: "모델 주장",
		Classification: "completed", Verification: "manual_review_required", EvidenceVersion: 1, Evidence: string(evidence),
		EvidenceDigest: db.DiagnosticEvidenceDigest(string(evidence)), ObservedAt: at},
		func() (db.DiagnosticCandidateSaveFence, error) {
			return db.DiagnosticCandidateSaveFence{AttemptHighWater: 1, TaskRef: scope.TaskRef, RunRef: passiveRunRef,
				ScopeDigest: db.DiagnosticEvidenceDigest(string(rawScope)), PolicyRevision: policyRevision}, nil
		}); err != nil {
		t.Fatal(err)
	}
	state := requestApprovalRunState{RunRef: passiveRunRef, Phase: "closed", Outcome: "completed", DrainComplete: true}
	if err := saveDiagnosisRunRecordGoal(t.Context(), s.m.pg.DB, taskID, state, nil, nil, nil, []e2runner.TrustedResult{primary}); err != nil {
		t.Fatal(err)
	}
	if err := s.m.pg.RecordSealCheck(t.Context(), db.SealCheckRecord{Limit: 128, TaskID: taskID, RunRef: passiveRunRef,
		Head: db.ProductCheckpoint{JournalID: journal, Sequence: 2, MAC: mac}, Checks: []db.SealCheck{{Sequence: 2, MAC: mac, Included: true}}}); err != nil {
		t.Fatal(err)
	}
	rows, err := task.Store.ListDiagnosticCandidates(taskID, passiveRunRef, 2)
	if err != nil || len(rows) != 1 {
		t.Fatal(err)
	}
	return taskID, rows[0]
}

// 라운드 계획·결정·실행 결속을 실제 저장 경계로 지나고, 송신 직전 감독이 라운드 표를 읽는지 본다. 계정 붙은 원본은 라운드를
// 계획하지 않고 판단 불가로 끝난다(9칸-2a).
func TestCandidateSessionRoundBindingPostgres(t *testing.T) {
	gather := func(candidateID int64) claimverify.RoundProposal {
		return claimverify.RoundProposal{Version: claimverify.ProposalVersion, CandidateID: candidateID, Decision: claimverify.DecisionGather,
			Reason: "need an independent read", Hypothesis: sessionHypothesis(),
			Actions: []claimverify.ProposedAction{{Purpose: "repeat original", Method: "GET", Path: "/documents", Facts: []string{"trace"}}}}
	}
	t.Run("account-bound", func(t *testing.T) {
		s, finding, _ := trafficEvidenceServer(t)
		taskID, candidate := sealedOriginalCandidate(t, s, finding, strings.Repeat("a1", 32))
		model := newSessionModelFixture(t, s, gather(candidate.ID))
		id := insertSessionRequest(t, s.m.pg.DB, taskID, candidate, "session-round-account")
		step, err := BeginCandidateSessionStep(t.Context(), s.m.pg.DB, id)
		if err != nil {
			t.Fatal(err)
		}
		_, out, usage := model.call(t, s, step)
		if err := CompleteCandidateSessionStep(t.Context(), s.m.pg.DB, step, out, model.profileID, usage); err != nil {
			t.Fatal(err)
		}
		if _, state, reason, verdict := latestSessionEvent(t, s.m.pg.DB, id); state != "completed" || reason != CandidateAccountVerificationUnavailable ||
			verdict.String != claimverify.VerdictInsufficient {
			t.Fatalf("account session: %s %s %v", state, reason, verdict)
		}
	})

	s, finding, _ := trafficEvidenceServer(t)
	pool := s.m.pg.DB
	taskID, candidate := sealedOriginalCandidate(t, s, finding, "")
	model := newSessionModelFixture(t, s, gather(candidate.ID))
	id := insertSessionRequest(t, pool, taskID, candidate, "session-round-anonymous")
	step, err := BeginCandidateSessionStep(t.Context(), pool, id)
	if err != nil {
		t.Fatal(err)
	}
	view, out, usage := model.call(t, s, step)
	if view.Original.OriginalObservation == nil || out.Next() != claimverify.NextPlanRound {
		t.Fatalf("anonymous gather: %+v", out.Transition)
	}
	if err := CompleteCandidateSessionStep(t.Context(), pool, step, out, model.profileID, usage); err != nil {
		t.Fatal(err)
	}
	view, err = ReadCandidateSession(t.Context(), pool, id)
	if err != nil {
		t.Fatal(err)
	}
	review := view.latestReview()
	now := time.Now().UTC()
	input, scope, target := roundPlanScope(now)
	plan, digest, dropped, err := makeCandidateRoundPlan(now, view.Original, 1, review.TransitionDigest, review.Transition.Actions, input, scope, target)
	if err != nil || len(dropped) != 0 || plan.Actions[0].Role != claimverify.RoleReproduction {
		t.Fatalf("round plan: %+v %v", plan, err)
	}
	raw, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	// 관리 API가 쓸 계획·승인 대기·결정·승인 사건(PR3b)을 같은 저장 경계로 넣는다.
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.ExecContext(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO diagnostic_candidate_verification_round_plans(request_id,round,review_seq,plan,plan_digest,target_id,target_revision,expires_at)
VALUES($1,1,$2,$3::jsonb,$4,$5,$6,$7)`, id, review.Seq, raw, digest, plan.TargetID, plan.TargetRevision, plan.ExpiresAt)
	exec(`INSERT INTO diagnostic_candidate_verification_events(request_id,step,process_state,reason,sources,sources_digest,rule_version,round)
VALUES($1,4,'awaiting_approval','round_plan_ready','[]'::json,$2,'selected/llm-v2',1)`, id, candidateSessionEmptySources)
	exec(`INSERT INTO diagnostic_candidate_verification_round_decisions(request_id,round,plan_digest,decision,decided_by) VALUES($1,1,$2,'approved','ARTEX')`, id, digest)
	exec(`INSERT INTO diagnostic_candidate_verification_events(request_id,step,process_state,reason,sources,sources_digest,rule_version,round,approval_ref)
VALUES($1,5,'approved','operator_approved','[]'::json,$2,'selected/llm-v2',1,$3)`, id, candidateSessionEmptySources, digest)

	followup, err := s.m.CreateTask("synthetic session round", "one bounded read", nil, 60, 60)
	if err != nil {
		t.Fatal(err)
	}
	followupID := mustFirstDiagnosisTaskNumber(followup.ID)
	exec(`UPDATE tasks SET paused=true,queued=false WHERE id=$1`, followupID)
	runRef := "run-candidate-session-round-test"
	issued := transmit.Scope{TaskRef: fmt.Sprint(followupID), RunRef: runRef, CaseRef: digest}
	scopeRaw, _ := json.Marshal(issued)
	scopeDigest := db.DiagnosticEvidenceDigest(string(scopeRaw))
	bind := func() error {
		tx, err := pool.BeginTx(t.Context(), &sql.TxOptions{Isolation: sql.LevelReadCommitted})
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if _, err := tx.ExecContext(t.Context(), `SELECT id FROM diagnostic_candidate_verification_requests WHERE id=$1 FOR UPDATE`, id); err != nil {
			t.Fatal(err)
		}
		read, approval, err := ReadApprovedCandidateRoundPlan(t.Context(), tx, id, digest)
		if err != nil {
			return err
		}
		if read.ReviewDigest != review.TransitionDigest || approval.Round != 1 {
			t.Fatalf("approved plan: %+v %+v", read, approval)
		}
		if err := BindCandidateRoundExecution(t.Context(), tx, id, approval, followupID, digest, runRef, scopeDigest); err != nil {
			return err
		}
		return tx.Commit()
	}
	if err := bind(); err != nil {
		t.Fatal(err)
	}
	// 같은 승인으로 두 번째 실행을 결속할 수 없다.
	if err := bind(); err == nil {
		t.Fatal("approved round bound twice")
	}
	if _, state, _, _ := latestSessionEvent(t, pool, id); state != "running" {
		t.Fatalf("after bind: %s", state)
	}
	view, err = ReadCandidateSession(t.Context(), pool, id)
	if err != nil {
		t.Fatal(err)
	}
	if u := view.Usage(time.Now()); u.Rounds != 1 || u.TargetRequests != 1 || len(view.Rounds[0].Observations) != 0 {
		t.Fatalf("bound round usage: %+v", u)
	}

	current := 0
	guard, err := NewCandidateSessionExecutionSupervisor(t.Context(), pool, id, followupID, 1, digest, func(context.Context, CandidateRoundPlan) error {
		current++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	guard.server = s
	if err := guard.check(t.Context(), issued, 0, true, true); err != nil || current != 1 {
		t.Fatalf("current round refused: %v (current=%d)", err, current)
	}
	if err := guard.CheckTaskQuiescent(t.Context(), followupID); err != nil {
		t.Fatalf("quiescent check: %v", err)
	}
	wrong := issued
	wrong.CaseRef = strings.Repeat("0", 64)
	if guard.check(t.Context(), wrong, 0, true, true) == nil {
		t.Fatal("other plan digest admitted")
	}
	// 봉인되지 않은 관찰은 근거로 받지 않고 상태도 그대로다.
	fake := candidateverify.StoredObservationV2{Revision: 2, HeaderMode: e2proxy.HeaderPreserve, Source: candidateverify.SourceV2{CallRef: "fake-call",
		Digest: strings.Repeat("d", 64), Observation: e2proxy.HTTPObservation{AttemptRef: "fake-attempt", Method: "GET", Endpoint: "/documents"}}}
	if err := CompleteCandidateSessionEvidence(t.Context(), pool, id, followupID, digest, runRef, []candidateverify.StoredObservationV2{fake}); err == nil {
		t.Fatal("unsealed observation accepted")
	}
	// 실행 중 취소는 저장을 먼저 닫는다. 그 뒤 송신 직전 감독은 막는다.
	if err := EndCandidateSession(t.Context(), pool, id, 6, "cancelled", "candidate_session_cancelled"); err != nil {
		t.Fatal(err)
	}
	if _, state, _, _ := latestSessionEvent(t, pool, id); state != "cancelled" {
		t.Fatalf("cancel: %s", state)
	}
	if err := guard.check(t.Context(), issued, 0, true, true); err == nil {
		t.Fatal("cancelled round still admitted")
	}
	if _, err := BeginCandidateSessionStep(t.Context(), pool, id); !errors.Is(err, ErrCandidateSessionMoved) {
		t.Fatalf("cancelled session resumed: %v", err)
	}
}
