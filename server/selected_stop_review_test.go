package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
	"github.com/Autumn-27/artex/report"
)

// 재현 검증의 원본 회차: 정상 완료, 또는 송신 마감까지 확인하고 근거 시도를 저장한 운영자 중지(사용자 2026-12-15). 실패 · 마감
// 실패 · 끊긴 실행 · 이 기록 전 중지 회차 · v2 회차는 받지 않는다.
func TestSelectedReviewRun(t *testing.T) {
	for name, tc := range map[string]struct {
		run  *report.DiagnosticRun
		want bool
	}{
		"nil":                {nil, false},
		"completed":          {&report.DiagnosticRun{State: report.DiagnosticRunCompleted, VerificationVersion: diagnosisVerificationSelected}, true},
		"drained stop":       {&report.DiagnosticRun{State: report.DiagnosticRunCancelled, StopDrained: true, VerificationVersion: diagnosisVerificationSelected}, true},
		"stop before record": {&report.DiagnosticRun{State: report.DiagnosticRunCancelled, VerificationVersion: diagnosisVerificationSelected}, false},
		"failed":             {&report.DiagnosticRun{State: report.DiagnosticRunFailed, VerificationVersion: diagnosisVerificationSelected}, false},
		"closure failed":     {&report.DiagnosticRun{State: report.DiagnosticRunClosureFailed, VerificationVersion: diagnosisVerificationSelected}, false},
		"interrupted":        {&report.DiagnosticRun{State: report.DiagnosticRunInterrupted, VerificationVersion: diagnosisVerificationSelected}, false},
		"running":            {&report.DiagnosticRun{State: report.DiagnosticRunRunning, VerificationVersion: diagnosisVerificationSelected}, false},
		"v2 completed":       {&report.DiagnosticRun{State: report.DiagnosticRunCompleted, VerificationVersion: diagnosisVerificationV2}, false},
		"v2 stop":            {&report.DiagnosticRun{State: report.DiagnosticRunCancelled, StopDrained: true, VerificationVersion: diagnosisVerificationV2}, false},
	} {
		if got := selectedReviewRun(tc.run); got != tc.want {
			t.Errorf("%s: %v, 기대 %v", name, got, tc.want)
		}
	}
	for name, tc := range map[string]struct {
		state requestApprovalRunState
		want  bool
	}{
		"drained stop":     {requestApprovalRunState{Phase: "closed", Outcome: "cancelled", DrainComplete: true}, true},
		"stop not drained": {requestApprovalRunState{Phase: "failed", Outcome: "cancelled", ClosureFailed: true}, false},
		"stop open phase":  {requestApprovalRunState{Phase: "failed", Outcome: "cancelled"}, false},
		"completed":        {requestApprovalRunState{Phase: "closed", Outcome: "completed", DrainComplete: true}, false},
		"failed":           {requestApprovalRunState{Phase: "failed", Outcome: "failed"}, false},
	} {
		if got := diagnosisStopDrained(tc.state); got != tc.want {
			t.Errorf("%s: %v, 기대 %v", name, got, tc.want)
		}
	}
}

// selectedStopServer는 사용자 선택형 회차 하나에 후보 하나를 두고 state로 회차를 마감한다.
func selectedStopServer(t *testing.T, state requestApprovalRunState) (s *Server, taskID, candidateID int64, digest string) {
	t.Helper()
	s, finding, _ := trafficEvidenceServer(t)
	stored, err := s.m.pg.GetFinding(finding.FindingID)
	if err != nil || stored.TaskID == nil {
		t.Fatal(err)
	}
	taskID = *stored.TaskID
	if err := saveDiagnosisSelectedVerificationPolicy(t.Context(), s.m.pg.DB, taskID, passiveRunRef); err != nil {
		t.Fatal(err)
	}
	candidateID = storePassiveCandidate(t, s, taskID, "html_nosniff_missing", "nosniff_missing", "")
	rows, err := s.m.ResolveTask(fmt.Sprint(taskID)).Store.ListDiagnosticCandidates(taskID, passiveRunRef, 2)
	if err != nil || len(rows) != 1 {
		t.Fatalf("candidate read: count=%d err=%v", len(rows), err)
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
	state.RunRef = passiveRunRef
	if err := saveDiagnosisRunRecordGoal(t.Context(), s.m.pg.DB, taskID, state, nil, nil, nil, []e2runner.TrustedResult{primary, second}); err != nil {
		t.Fatal(err)
	}
	return s, taskID, candidateID, rows[0].EvidenceDigest
}

func selectedStopRecord(t *testing.T, s *Server, taskID int64) (diagnosisRunRecord, map[string]any) {
	t.Helper()
	var raw []byte
	if err := s.m.pg.QueryRowContext(t.Context(), `SELECT payload FROM exploration_nodes WHERE exploration_id=(SELECT exploration_id FROM tasks WHERE id=$1) AND origin=$2`,
		taskID, diagnosisRunOrigin).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var record diagnosisRunRecord
	var payload map[string]any
	if err := json.Unmarshal(raw, &record); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	return record, payload
}

func writeSelectedStopRecord(t *testing.T, s *Server, taskID int64, payload map[string]any) {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.m.pg.DB.ExecContext(t.Context(), `UPDATE exploration_nodes SET payload=$3::jsonb WHERE exploration_id=(SELECT exploration_id FROM tasks WHERE id=$1) AND origin=$2`,
		taskID, diagnosisRunOrigin, string(raw)); err != nil {
		t.Fatal(err)
	}
}

func selectedStopVerifications(t *testing.T, s *Server, taskID, candidateID int64, method, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, fmt.Sprintf("/api/product/tasks/%d/candidates/%d/verifications", taskID, candidateID), strings.NewReader(body))
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	response := httptest.NewRecorder()
	candidateVerificationHTTP(response, req, s.m.pg.DB, func(*http.Request) (string, error) { return "ARTEX", nil }, &verificationOwnerEndpoint{task: fmt.Sprint(taskID)})
	return response
}

// 송신 마감까지 확인한 운영자 중지 회차는 정상 완료처럼 근거 시도를 저장하고 재현 검증 요청을 받는다(사용자 2026-12-15).
func TestSelectedVerificationAcceptsDrainedStopPostgres(t *testing.T) {
	s, taskID, candidateID, digest := selectedStopServer(t, requestApprovalRunState{Phase: "closed", Outcome: "cancelled", DrainComplete: true})
	record, _ := selectedStopRecord(t, s, taskID)
	if record.Verification == nil || !record.Verification.StopReviewable || record.Verification.ObservationsCount != 2 ||
		len(record.Verification.Candidates) != 1 || record.Verification.Candidates[0].Result.Reason != "selected_verification_required" {
		t.Fatalf("중지 회차가 근거를 저장하지 않음: %+v", record.Verification)
	}
	tx, err := s.m.pg.DB.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	run, err := readDiagnosticRun(t.Context(), tx, taskID)
	_ = tx.Rollback()
	if err != nil || run == nil || run.State != report.DiagnosticRunCancelled || !run.StopDrained || !selectedReviewRun(run) {
		t.Fatalf("중지 회차 읽기: run=%+v err=%v", run, err)
	}
	if got := selectedStopVerifications(t, s, taskID, candidateID, http.MethodGet, ""); got.Code != 200 {
		t.Fatalf("중지 회차 재현 검증 이력: status=%d body=%s", got.Code, got.Body.String())
	}
	got := selectedStopVerifications(t, s, taskID, candidateID, http.MethodPost, fmt.Sprintf(`{"request_id":"stop-review-1","evidence_digest":"%s"}`, digest))
	var page candidateVerificationPage
	if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &page) != nil || len(page.Verifications) != 1 || page.Verifications[0].Latest.State != "requested" {
		t.Fatalf("중지 회차 재현 검증 요청: status=%d body=%s", got.Code, got.Body.String())
	}
	// 보고서 자료에도 정상 완료 회차처럼 최근 재현 검증 이력이 붙는다(E③가 확정하면 그 항목이 중지 회차 보고서에 들어가는 길).
	data, err := loadDiagnosticReport(t.Context(), s.m.pg, taskID, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	attached := false
	for _, entry := range data.Entries {
		if entry.ID == fmt.Sprintf("candidate-%d", candidateID) && entry.LatestVerification != nil && entry.LatestVerification.State == "requested" {
			attached = true
		}
	}
	if !attached {
		t.Fatal("중지 회차 보고서 자료에 재현 검증 이력이 붙지 않음")
	}
}

// 마감을 확인하지 못한 중지와 이 기록 전의 중지 회차는 그대로 막고(409), 중지 재현 검증 표시가 맞지 않는 기록은 손상으로 본다.
func TestSelectedVerificationRejectsUnreviewableStopPostgres(t *testing.T) {
	t.Run("closure failed stop", func(t *testing.T) {
		s, taskID, candidateID, _ := selectedStopServer(t, requestApprovalRunState{Phase: "failed", Outcome: "cancelled", ClosureFailed: true})
		record, _ := selectedStopRecord(t, s, taskID)
		if record.Verification == nil || record.Verification.StopReviewable || record.Verification.ObservationsStored ||
			len(record.Verification.Candidates) != 1 || record.Verification.Candidates[0].Result.Reason != "run_not_completed" {
			t.Fatalf("마감 실패 중지가 근거를 저장함: %+v", record.Verification)
		}
		if got := selectedStopVerifications(t, s, taskID, candidateID, http.MethodGet, ""); got.Code != 409 || !strings.Contains(got.Body.String(), "diagnosis_not_completed") {
			t.Fatalf("마감 실패 중지: status=%d body=%s", got.Code, got.Body.String())
		}
	})
	t.Run("stop before record", func(t *testing.T) {
		s, taskID, candidateID, _ := selectedStopServer(t, requestApprovalRunState{Phase: "closed", Outcome: "cancelled", DrainComplete: true})
		_, payload := selectedStopRecord(t, s, taskID)
		delete(payload["verification"].(map[string]any), "stop_reviewable")
		writeSelectedStopRecord(t, s, taskID, payload)
		if got := selectedStopVerifications(t, s, taskID, candidateID, http.MethodGet, ""); got.Code != 409 || !strings.Contains(got.Body.String(), "diagnosis_not_completed") {
			t.Fatalf("이 기록 전 중지 회차: status=%d body=%s", got.Code, got.Body.String())
		}
	})
	t.Run("marked but failed", func(t *testing.T) {
		s, taskID, candidateID, _ := selectedStopServer(t, requestApprovalRunState{Phase: "closed", Outcome: "cancelled", DrainComplete: true})
		_, payload := selectedStopRecord(t, s, taskID)
		payload["run"].(map[string]any)["outcome"] = "failed"
		writeSelectedStopRecord(t, s, taskID, payload)
		if got := selectedStopVerifications(t, s, taskID, candidateID, http.MethodGet, ""); got.Code != 503 || !strings.Contains(got.Body.String(), "verification_run_invalid") {
			t.Fatalf("실패 회차에 붙은 중지 표시: status=%d body=%s", got.Code, got.Body.String())
		}
	})
}

// 중지 재현 검증 표시는 판을 가리기 전에, 재현 검증 원본 읽기와 실행 종료 조회가 같은 규칙으로 본다(Codex 리뷰 낮음 2건).
func TestValidStopReviewable(t *testing.T) {
	drained := requestApprovalRunState{Phase: "closed", Outcome: "cancelled", DrainComplete: true}
	completed := requestApprovalRunState{Phase: "closed", Outcome: "completed", DrainComplete: true}
	for name, tc := range map[string]struct {
		record diagnosisRunRecord
		want   bool
	}{
		"no verification":     {diagnosisRunRecord{Run: completed}, true},
		"no mark":             {diagnosisRunRecord{Run: drained, Verification: &diagnosisVerificationRecord{Version: diagnosisVerificationSelected}}, true},
		"selected drained":    {diagnosisRunRecord{Run: drained, Verification: &diagnosisVerificationRecord{Version: diagnosisVerificationSelected, StopReviewable: true}}, true},
		"selected completed":  {diagnosisRunRecord{Run: completed, Verification: &diagnosisVerificationRecord{Version: diagnosisVerificationSelected, StopReviewable: true}}, false},
		"v2 drained":          {diagnosisRunRecord{Run: drained, Verification: &diagnosisVerificationRecord{Version: diagnosisVerificationV2, StopReviewable: true}}, false},
		"unknown version":     {diagnosisRunRecord{Run: drained, Verification: &diagnosisVerificationRecord{Version: "future/v9", StopReviewable: true}}, false},
		"closure failed stop": {diagnosisRunRecord{Run: requestApprovalRunState{Phase: "failed", Outcome: "cancelled", ClosureFailed: true}, Verification: &diagnosisVerificationRecord{Version: diagnosisVerificationSelected, StopReviewable: true}}, false},
	} {
		if got := validStopReviewable(tc.record); got != tc.want {
			t.Errorf("%s: %v, 기대 %v", name, got, tc.want)
		}
	}
}
