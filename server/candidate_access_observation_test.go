package server

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
)

// 접근통제 정책 확인의 후보 원본 관찰(계약 access-policy-confirmation §2): 끝난 selected 회차의 저장 관찰 가운데 후보 call_ref와 같은
// 호출만 원본이다. 회차가 끝나기 전·없는 후보는 원본이 없다(범위를 지어내지 않는다). 읽기는 대상·모델 송신이 없다.
func TestReadCandidateAccessObservationPostgres(t *testing.T) {
	s, finding, _ := trafficEvidenceServer(t)
	stored, err := s.m.pg.GetFinding(finding.FindingID)
	if err != nil || stored.TaskID == nil {
		t.Fatal(err)
	}
	taskID := *stored.TaskID
	if err := saveDiagnosisSelectedVerificationPolicy(t.Context(), s.m.pg.DB, taskID, passiveRunRef); err != nil {
		t.Fatal(err)
	}
	id := storePassiveCandidate(t, s, taskID, "html_nosniff_missing", "nosniff_missing", "")
	// 회차 종료 기록 전: 후보는 있지만 원본 관찰은 없다
	before, found, err := ReadCandidateAccessObservation(t.Context(), s.m.pg.DB, taskID, id)
	if err != nil || !found || before.Original != nil || before.RunCompleted {
		t.Fatalf("before run record: %+v %v %v", before, found, err)
	}
	rows, err := s.m.ResolveTask(fmt.Sprint(taskID)).Store.ListDiagnosticCandidates(taskID, passiveRunRef, 2)
	if err != nil || len(rows) != 1 {
		t.Fatal(err)
	}
	var envelope struct {
		Trusted e2runner.TrustedResult `json:"trusted"`
	}
	if err := json.Unmarshal([]byte(rows[0].Evidence), &envelope); err != nil {
		t.Fatal(err)
	}
	primary := envelope.Trusted
	primary.ProcessDrained, primary.ProxyDrained, primary.Execution.AuditComplete = true, true, true
	second := primary
	second.Call = e2proxy.CloneCallResult(primary.Call)
	second.Call.CallRef = "selected-call-b"
	second.Call.Observations[0].AttemptRef = "selected-attempt-b"
	second.Call.Observations[0].Sequence = 2
	state := requestApprovalRunState{RunRef: passiveRunRef, Phase: "closed", Outcome: "completed", DrainComplete: true}
	if err := saveDiagnosisRunRecordGoal(t.Context(), s.m.pg.DB, taskID, state, nil, nil, nil, []e2runner.TrustedResult{primary, second}); err != nil {
		t.Fatal(err)
	}
	got, found, err := ReadCandidateAccessObservation(t.Context(), s.m.pg.DB, taskID, id)
	if err != nil || !found || !got.RunCompleted || got.Original == nil || got.Original.Source.CallRef != rows[0].CallRef ||
		got.Original.Source.Observation.AttemptRef != primary.Call.Observations[0].AttemptRef || got.Candidate.ID != id {
		t.Fatalf("original observation: %+v %v %v", got, found, err)
	}
	if _, found, err := ReadCandidateAccessObservation(t.Context(), s.m.pg.DB, taskID, id+1000); err != nil || found {
		t.Fatalf("missing candidate: %v %v", found, err)
	}
	if _, found, err := ReadCandidateAccessObservation(t.Context(), s.m.pg.DB, taskID+1000, id); err != nil || found {
		t.Fatalf("other task: %v %v", found, err)
	}
}
