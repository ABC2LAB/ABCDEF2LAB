package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2runner"
	"github.com/Autumn-27/artex/report"
	"github.com/Autumn-27/artex/transmit"
)

// 후속 검토 취소(R3, 계약 selected-access-review §4-2): 선택 대기는 관리 API가 송신 없이 step 2 cancelled로 닫고(이후 실행 시작 거절),
// 실행 중이면 준비 서비스에 끊으라고만 보내 실행 역할이 step 3 cancelled·user_cancelled로 마감한다. 취소는 멱등이고, 끝난 검토는
// 취소할 수 없다. 보고서는 취소를 판정으로 쓰지 않고 취약 의심을 유지한다.
func TestAccessReviewCancelPostgres(t *testing.T) {
	s, finding, request := trafficEvidenceServer(t)
	stored, err := s.m.pg.GetFinding(finding.FindingID)
	if err != nil || stored.TaskID == nil {
		t.Fatal(err)
	}
	taskID := *stored.TaskID
	if err := saveDiagnosisSelectedVerificationPolicy(t.Context(), s.m.pg.DB, taskID, passiveRunRef); err != nil {
		t.Fatal(err)
	}
	access := storeObjectAccessCandidate(t, s, taskID)
	rows, err := s.m.ResolveTask(fmt.Sprint(taskID)).Store.ListDiagnosticCandidates(taskID, passiveRunRef, 4)
	if err != nil || len(rows) != 1 {
		t.Fatalf("candidate read: count=%d err=%v", len(rows), err)
	}
	evidence := rows[0].EvidenceDigest
	var envelope struct {
		Trusted e2runner.TrustedResult `json:"trusted"`
	}
	if err := json.Unmarshal([]byte(rows[0].Evidence), &envelope); err != nil {
		t.Fatal(err)
	}
	trusted := envelope.Trusted
	trusted.ProcessDrained, trusted.ProxyDrained, trusted.Execution.AuditComplete = true, true, true
	state := requestApprovalRunState{RunRef: passiveRunRef, Phase: "closed", Outcome: "completed", DrainComplete: true}
	if err := saveDiagnosisRunRecordGoal(t.Context(), s.m.pg.DB, taskID, state, nil, nil, nil, []e2runner.TrustedResult{trusted}); err != nil {
		t.Fatal(err)
	}
	owner := &verificationOwnerEndpoint{task: fmt.Sprint(taskID)}
	auth := func(*http.Request) (string, error) { return "ARTEX", nil }
	selectReview := func(key string) int64 {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/product/tasks/%d/candidates/%d/verifications", taskID, access),
			strings.NewReader(fmt.Sprintf(`{"request_id":"%s","evidence_digest":"%s","method":"e3/v1"}`, key, evidence)))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		candidateVerificationHTTP(w, req, s.m.pg.DB, auth, owner)
		var page candidateVerificationPage
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil || len(page.Verifications) == 0 || page.Verifications[0].Latest.State != "requested" {
			t.Fatalf("select %s: status=%d body=%s", key, w.Code, w.Body.String())
		}
		id, err := strconv.ParseInt(page.Verifications[0].ID, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	cancel := func(id int64, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/product/tasks/%d/candidates/%d/verifications/%d/cancel", taskID, access, id), strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		candidateVerificationCancelHTTP(w, req, s.m.pg.DB, auth, owner)
		return w
	}
	latest := func(id int64) (step int, state, reason string) {
		t.Helper()
		if err := s.m.pg.QueryRowContext(t.Context(), `SELECT step,process_state,reason FROM diagnostic_candidate_verification_events WHERE request_id=$1 ORDER BY step DESC LIMIT 1`, id).
			Scan(&step, &state, &reason); err != nil {
			t.Fatal(err)
		}
		return step, state, reason
	}
	pageOK := func(stage string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/product/tasks/%d/candidates/%d/verifications", taskID, access), nil)
		w := httptest.NewRecorder()
		candidateVerificationHTTP(w, req, s.m.pg.DB, auth, owner)
		if w.Code != 200 {
			t.Fatalf("%s: verification page rejected the cancelled history: status=%d body=%s", stage, w.Code, w.Body.String())
		}
	}
	statedAt := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	applied := AccessReviewApplied{Class: report.AccessClassBOLA, DirectObjectReference: true, PolicyChoice: "owner_only",
		PolicyOrigin: report.AccessPolicyOriginOperator, PolicyStatedBy: "ARTEX", PolicyStatedAt: statedAt, ReadDirection: report.AccessReadDirectionDeclaration, OwnerAccountLabel: "tester-a", CrossAccountLabel: "tester-b"}
	start := func(id int64, label string) (string, error) {
		t.Helper()
		created, err := s.m.CreateTask("synthetic access review followup "+label, "synthetic", nil, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		followup, err := strconv.ParseInt(created.ID, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.m.pg.ExecContext(t.Context(), `UPDATE tasks SET paused=true WHERE id=$1`, followup); err != nil {
			t.Fatal(err)
		}
		runRef := "run-e3-review-cancel-" + label
		raw, _ := json.Marshal(transmit.Scope{TaskRef: created.ID, RunRef: runRef, CaseRef: evidence, PolicyRef: "policy-e3-review-cancel-" + label})
		return runRef, StartAccessReviewExecution(t.Context(), s.m.pg.DB, id, followup, runRef, db.DiagnosticEvidenceDigest(string(raw)),
			strings.Repeat("b", 64), strings.Repeat("c", 64), applied)
	}

	// 1) 선택 대기 취소: 다른 판본이면 거절, 맞으면 step 2 cancelled·user_cancelled, 준비 서비스에는 남은 예약 작업을 끊으라고 보낸다.
	first := selectReview("cancel-review-1")
	if got := cancel(first, fmt.Sprintf(`{"plan_digest":"%s"}`, strings.Repeat("0", 64))); got.Code != 409 || !strings.Contains(got.Body.String(), "verification_plan_changed") {
		t.Fatalf("stale digest cancel: status=%d body=%s", got.Code, got.Body.String())
	}
	if got := cancel(first, `{}`); got.Code != 200 || !strings.Contains(got.Body.String(), `"process_state":"cancelled"`) {
		t.Fatalf("waiting cancel: status=%d body=%s", got.Code, got.Body.String())
	}
	if step, st, reason := latest(first); step != 2 || st != "cancelled" || reason != AccessReviewReasonUserCancelled {
		t.Fatalf("waiting cancel event: %d %s %s", step, st, reason)
	}
	if owner.accessCancels.Load() != 1 {
		t.Fatalf("runtime cancel calls after waiting cancel: %d", owner.accessCancels.Load())
	}
	if got := cancel(first, `{}`); got.Code != 200 || !strings.Contains(got.Body.String(), `"process_state":"cancelled"`) {
		t.Fatalf("repeated cancel not idempotent: status=%d body=%s", got.Code, got.Body.String())
	}
	if step, _, _ := latest(first); step != 2 {
		t.Fatalf("repeated cancel wrote another event: step %d", step)
	}
	// 취소된 선택으로는 실행을 열 수 없다(다시 고르려면 새 선택).
	if _, err := start(first, "after-cancel"); err == nil {
		t.Fatal("execution started after the selection was cancelled")
	}
	pageOK("waiting cancelled")
	for _, suffix := range []string{"&audience=internal", "&audience=internal&format=docx"} {
		response := request("GET", fmt.Sprintf("/api/report/diagnostic?task=%d%s", taskID, suffix), "")
		if response.Code != 200 {
			t.Fatalf("report with cancelled review %s: status=%d body=%s", suffix, response.Code, response.Body.String())
		}
		if suffix == "&audience=internal" {
			body := response.Body.String()
			for _, want := range []string{"취약 의심 · 미재현(운영자가 재현 검증을 취소함)", "운영자가 재현 검증을 취소함", "새 재현 요청 없음"} {
				if !strings.Contains(body, report.NoMiddleDot(want)) {
					t.Fatalf("report missing %q", want)
				}
			}
			if strings.Contains(body, report.NoMiddleDot("확정 · 프로그램(E③)")) {
				t.Fatal("cancelled review reported as a program verdict")
			}
		}
	}

	// 2) 실행 중 취소: 저장은 그대로 두고 준비 서비스에 끊으라고 보낸다. 실행 역할이 step 3 cancelled·user_cancelled로 마감한다.
	second := selectReview("cancel-review-2")
	runRef, err := start(second, "running")
	if err != nil {
		t.Fatal("follow-up execution rejected:", err)
	}
	owner.accessCancelReason = "not_cancellable"
	if got := cancel(second, `{}`); got.Code != 409 || !strings.Contains(got.Body.String(), "verification_cancel_unavailable") {
		t.Fatalf("finished between API and runtime was accepted: status=%d body=%s", got.Code, got.Body.String())
	}
	owner.accessCancelReason = ""
	if got := cancel(second, `{}`); got.Code != 200 || !strings.Contains(got.Body.String(), `"process_state":"cancelling"`) {
		t.Fatalf("running cancel: status=%d body=%s", got.Code, got.Body.String())
	}
	if step, st, _ := latest(second); step != 2 || st != "running" || owner.accessCancels.Load() != 3 {
		t.Fatalf("running cancel changed storage or skipped runtime: %d %s calls=%d", step, st, owner.accessCancels.Load())
	}
	if err := FinishAccessReview(t.Context(), s.m.pg.DB, second, runRef, "cancelled", "", AccessReviewReasonUserCancelled, testAccessResult("cancelled", AccessReviewReasonUserCancelled)); err != nil {
		t.Fatal("user-cancelled finish rejected:", err)
	}
	pageOK("running cancelled")
	if got := cancel(second, `{}`); got.Code != 200 || !strings.Contains(got.Body.String(), `"process_state":"cancelled"`) {
		t.Fatalf("cancel after the runtime closed: status=%d body=%s", got.Code, got.Body.String())
	}

	// 3) 끝난 검토는 취소할 수 없다.
	third := selectReview("cancel-review-3")
	runRef, err = start(third, "done")
	if err != nil {
		t.Fatal(err)
	}
	if err := FinishAccessReview(t.Context(), s.m.pg.DB, third, runRef, "completed", "insufficient", AccessReviewReasonUndecidable, testAccessResult("completed", AccessReviewReasonUndecidable)); err != nil {
		t.Fatal(err)
	}
	if got := cancel(third, `{}`); got.Code != 409 || !strings.Contains(got.Body.String(), "verification_cancel_unavailable") {
		t.Fatalf("completed review cancelled: status=%d body=%s", got.Code, got.Body.String())
	}
	if owner.accessCancels.Load() != 3 {
		t.Fatalf("finished review reached the runtime: calls=%d", owner.accessCancels.Load())
	}
}
