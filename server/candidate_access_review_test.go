package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
	"github.com/Autumn-27/artex/transmit"
)

// storeObjectAccessCandidate는 계정 세션으로 관찰한 객체 조회 후보(IDOR 의심) 하나를 남긴다. 판정은 모델 몫이 아니므로 확인 주장은 없다.
func storeObjectAccessCandidate(t *testing.T, s *Server, taskID int64) int64 {
	t.Helper()
	return storeAccessCandidate(t, s, taskID, accessCandidateFixture{vulnClass: "idor", name: "주문 객체 교차 조회 의심", endpoint: "/api/orders/12",
		attempt: "access-attempt-a", call: "access-call-a", sequence: 2})
}

// accessCandidateFixture는 접근통제 후보 하나의 관찰 모양이다(후보마다 시도·호출 참조와 순번이 달라야 한다).
type accessCandidateFixture struct {
	vulnClass, name, endpoint, attempt, call string
	sequence                                 uint64
}

func storeAccessCandidate(t *testing.T, s *Server, taskID int64, f accessCandidateFixture) int64 {
	t.Helper()
	task := s.m.ResolveTask(fmt.Sprint(taskID))
	intent, err := task.Store.AddIntent(map[string]any{"description": "synthetic cross-account object read"}, 5, nil, "test")
	if err != nil {
		t.Fatal(err)
	}
	observation := e2proxy.HTTPObservation{Sequence: f.sequence, AttemptRef: f.attempt, Method: "GET", Endpoint: f.endpoint, ExactFunction: true,
		RequestAuthContext: "cookie", RuleRef: "approved-rule", Decision: "allowed", StatusCode: 200, ResponseComplete: true, ForwardAttempted: true,
		AuditComplete: true, ObservedAt: time.Now().UTC()}
	primary := map[string]any{"trusted": map[string]any{"classification": "completed", "final": true, "output_truncated": false,
		"execution": map[string]any{"scope": map[string]string{"TaskRef": fmt.Sprint(taskID), "RunRef": passiveRunRef}, "intent_id": intent, "policy_revision": "synthetic-policy", "header_mode": "preserve"},
		"call":      map[string]any{"call_ref": f.call, "intent_id": intent, "final": true, "audit_complete": true, "observations": []e2proxy.HTTPObservation{observation}},
	}}
	raw, err := json.Marshal(primary)
	if err != nil {
		t.Fatal(err)
	}
	c := db.DiagnosticCandidate{TaskID: taskID, IntentID: intent, RunRef: passiveRunRef, CallRef: f.call, VulnClass: f.vulnClass,
		Name: f.name, Summary: "다른 계정 권한으로 보일 수 있음", Classification: "completed", Verification: "manual_review_required",
		EvidenceVersion: 1, Evidence: string(raw), EvidenceDigest: db.DiagnosticEvidenceDigest(string(raw)), ObservedAt: time.Now().UTC()}
	scope, err := json.Marshal(map[string]string{"TaskRef": fmt.Sprint(taskID), "RunRef": passiveRunRef})
	if err != nil {
		t.Fatal(err)
	}
	id, err := task.Store.RecordDiagnosticCandidateWithFence(t.Context(), c, func() (db.DiagnosticCandidateSaveFence, error) {
		return db.DiagnosticCandidateSaveFence{AttemptHighWater: 1, TaskRef: fmt.Sprint(taskID), RunRef: passiveRunRef, ScopeDigest: db.DiagnosticEvidenceDigest(string(scope)), PolicyRevision: "synthetic-policy"}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// 선택형 후속 검토(e3/v1): 객체 접근통제 후보만 받고, 선택은 송신 없이 기록만 남기며, 사건 단계는 저장소가 강제하고(실행 결속 없는
// 시작·실행 없는 판정·판정 없는 완료 거부), 이력·보고서는 그 기록으로 막히지 않는다. 고르지 않은 후보는 행이 없다.
func TestSelectedAccessReviewRequestAndEventsPostgres(t *testing.T) {
	s, finding, request := trafficEvidenceServer(t)
	stored, err := s.m.pg.GetFinding(finding.FindingID)
	if err != nil || stored.TaskID == nil {
		t.Fatal(err)
	}
	taskID := *stored.TaskID
	if err := saveDiagnosisSelectedVerificationPolicy(t.Context(), s.m.pg.DB, taskID, passiveRunRef); err != nil {
		t.Fatal(err)
	}
	other := storePassiveCandidate(t, s, taskID, "html_nosniff_missing", "nosniff_missing", "")
	access := storeObjectAccessCandidate(t, s, taskID)
	function := storeAccessCandidate(t, s, taskID, accessCandidateFixture{vulnClass: "bfla", name: "관리자 사용자 목록 일반 회원 조회 의심",
		endpoint: "/api/admin/users", attempt: "access-attempt-f", call: "access-call-f", sequence: 3})
	rows, err := s.m.ResolveTask(fmt.Sprint(taskID)).Store.ListDiagnosticCandidates(taskID, passiveRunRef, 4)
	if err != nil || len(rows) != 3 {
		t.Fatalf("candidate read: count=%d err=%v", len(rows), err)
	}
	digest := map[int64]string{}
	var trusted []e2runner.TrustedResult
	for _, row := range rows {
		digest[row.ID] = row.EvidenceDigest
		var envelope struct {
			Trusted e2runner.TrustedResult `json:"trusted"`
		}
		if err := json.Unmarshal([]byte(row.Evidence), &envelope); err != nil {
			t.Fatal(err)
		}
		r := envelope.Trusted
		r.ProcessDrained, r.ProxyDrained, r.Execution.AuditComplete = true, true, true
		trusted = append(trusted, r)
	}
	state := requestApprovalRunState{RunRef: passiveRunRef, Phase: "closed", Outcome: "completed", DrainComplete: true}
	if err := saveDiagnosisRunRecordGoal(t.Context(), s.m.pg.DB, taskID, state, nil, nil, nil, trusted); err != nil {
		t.Fatal(err)
	}
	owner := &verificationOwnerEndpoint{task: fmt.Sprint(taskID)}
	invoke := func(candidate int64, body string) *httptest.ResponseRecorder {
		method := http.MethodGet
		if body != "" {
			method = http.MethodPost
		}
		req := httptest.NewRequest(method, fmt.Sprintf("/api/product/tasks/%d/candidates/%d/verifications", taskID, candidate), strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		response := httptest.NewRecorder()
		candidateVerificationHTTP(response, req, s.m.pg.DB, func(*http.Request) (string, error) { return "ARTEX", nil }, owner)
		return response
	}
	body := func(key string, candidate int64) string {
		return fmt.Sprintf(`{"request_id":"%s","evidence_digest":"%s","method":"e3/v1"}`, key, digest[candidate])
	}
	if got := invoke(other, body("access-review-0", other)); got.Code != 409 || !strings.Contains(got.Body.String(), "access_review_not_applicable") {
		t.Fatalf("non access-control candidate accepted for program review: status=%d body=%s", got.Code, got.Body.String())
	}
	if got := invoke(access, fmt.Sprintf(`{"request_id":"access-review-x","evidence_digest":"%s","method":"e3/v1"}`, strings.Repeat("0", 64))); got.Code != 409 {
		t.Fatalf("stale evidence digest accepted: status=%d", got.Code)
	}
	selected := invoke(access, body("access-review-1", access))
	var page candidateVerificationPage
	if selected.Code != 200 || json.Unmarshal(selected.Body.Bytes(), &page) != nil || len(page.Verifications) != 1 ||
		page.Verifications[0].Method != AccessReviewMethod || page.Verifications[0].Latest.State != "requested" || page.Verifications[0].Latest.Verdict != nil {
		t.Fatalf("selection not stored as an unassessed e3/v1 request: status=%d body=%s", selected.Code, selected.Body.String())
	}
	if retry := invoke(access, body("access-review-1", access)); retry.Code != 200 {
		t.Fatalf("idempotent selection retry status=%d", retry.Code)
	}
	if again := invoke(access, body("access-review-2", access)); again.Code != 409 || !strings.Contains(again.Body.String(), "verification_already_pending") {
		t.Fatalf("second open selection accepted: status=%d", again.Code)
	}
	// 모델 선택 검증으로 같은 IDOR 후보를 돌리는 길은 여전히 닫혀 있다.
	if llm := invoke(access, fmt.Sprintf(`{"request_id":"access-review-3","evidence_digest":"%s"}`, digest[access])); llm.Code != 409 {
		t.Fatalf("model verification opened for an IDOR candidate: status=%d", llm.Code)
	}
	var unselected int
	if err := s.m.pg.QueryRowContext(t.Context(), `SELECT count(*) FROM diagnostic_candidate_verification_requests WHERE candidate_id=$1`, other).Scan(&unselected); err != nil || unselected != 0 {
		t.Fatalf("unselected candidate gained a request row: count=%d err=%v", unselected, err)
	}
	// 기능 수준(BFLA) 후보도 사용자가 고르면 e3/v1 선택 기록만 남는다(D1 읽기 전용 수직 비교는 준비 서비스가 조건을 다시 본 뒤 연다).
	if err := s.m.pg.QueryRowContext(t.Context(), `SELECT count(*) FROM diagnostic_candidate_verification_requests WHERE candidate_id=$1`, function).Scan(&unselected); err != nil || unselected != 0 {
		t.Fatalf("function candidate gained a request row before selection: count=%d err=%v", unselected, err)
	}
	var functionPage candidateVerificationPage
	if got := invoke(function, body("function-review-1", function)); got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &functionPage) != nil ||
		len(functionPage.Verifications) != 1 || functionPage.Verifications[0].Method != AccessReviewMethod ||
		functionPage.Verifications[0].Latest.State != "requested" || functionPage.Verifications[0].Latest.Verdict != nil {
		t.Fatalf("function candidate selection not stored as e3/v1 request: status=%d body=%s", got.Code, got.Body.String())
	}
	reportOK := func(stage string) {
		t.Helper()
		for _, suffix := range []string{"&audience=internal", "", "&audience=internal&format=docx"} {
			if response := request("GET", fmt.Sprintf("/api/report/diagnostic?task=%d%s", taskID, suffix), ""); response.Code != 200 {
				t.Fatalf("%s: e3/v1 history blocked report %s: status=%d body=%s", stage, suffix, response.Code, response.Body.String())
			}
		}
	}
	reportOK("selected")
	requestID, err := strconv.ParseInt(page.Verifications[0].ID, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	req, found, err := ReadAccessReviewRequest(t.Context(), s.m.pg.DB, requestID)
	if err != nil || !found || req.Step != 1 || req.State != "requested" || req.CandidateID != access {
		t.Fatalf("request read: %+v found=%v err=%v", req, found, err)
	}
	if _, err := ReadAccessReviewCandidate(t.Context(), s.m.pg.DB, req); err != nil {
		t.Fatal("selected original candidate rejected:", err)
	}
	// 실행 결속 없이 시작·판정하는 사건은 저장소가 거부한다.
	if _, err := s.m.pg.ExecContext(t.Context(), `INSERT INTO diagnostic_candidate_verification_events(request_id,step,process_state,reason,sources,sources_digest,rule_version,execution_ref) VALUES($1,2,'running','execution_started','[]'::json,$2,'selected/e3-v1','run-unbound')`,
		requestID, emptyAccessReviewSourcesDigest); err == nil {
		t.Fatal("running event without an execution binding accepted")
	}
	if FinishAccessReview(t.Context(), s.m.pg.DB, requestID, "run-unbound", "completed", "confirmed", AccessReviewReasonConfirmed) == nil {
		t.Fatal("verdict without a started execution accepted")
	}
	if StartAccessReviewExecution(t.Context(), s.m.pg.DB, requestID, taskID, "run-e3-review-original", strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)) == nil {
		t.Fatal("original task reused as the follow-up execution")
	}
	created, err := s.m.CreateTask("synthetic access review followup", "synthetic", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	followupID, err := strconv.ParseInt(created.ID, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	followup := struct{ ID int64 }{followupID}
	if _, err := s.m.pg.ExecContext(t.Context(), `UPDATE tasks SET paused=true WHERE id=$1`, followup.ID); err != nil {
		t.Fatal(err)
	}
	runRef := "run-e3-review-synthetic"
	scope := transmit.Scope{TaskRef: strconv.FormatInt(followup.ID, 10), RunRef: runRef, CaseRef: digest[access], PolicyRef: "policy-e3-review-synthetic"}
	scopeRaw, _ := json.Marshal(scope)
	if err := StartAccessReviewExecution(t.Context(), s.m.pg.DB, requestID, followup.ID, runRef, db.DiagnosticEvidenceDigest(string(scopeRaw)), strings.Repeat("b", 64), strings.Repeat("c", 64)); err != nil {
		t.Fatal("bound follow-up execution rejected:", err)
	}
	// 송신마다 감독자가 선택·실행 결속을 다시 본다: 붙기 전·멈춘 task·다른 run·다른 후보 digest·현재 확인 실패는 거부.
	currentErr := error(nil)
	guard, err := NewAccessReviewSupervisor(t.Context(), s.m.pg.DB, requestID, followup.ID, digest[access], func(context.Context) error { return currentErr })
	if err != nil {
		t.Fatal(err)
	}
	intent, err := created.Store.AddIntent(map[string]any{"summary": "program"}, 0, nil, "access_review_e3_v1")
	if err != nil {
		t.Fatal(err)
	}
	if guard.AuthorizeExecution(t.Context(), scope, intent) == nil {
		t.Fatal("unattached supervisor authorized a send")
	}
	guard.server = s
	if guard.AuthorizeExecution(t.Context(), scope, intent) == nil {
		t.Fatal("paused follow-up task authorized a send")
	}
	if _, err := s.m.pg.ExecContext(t.Context(), `UPDATE tasks SET paused=false WHERE id=$1`, followup.ID); err != nil {
		t.Fatal(err)
	}
	if err := guard.AuthorizeExecution(t.Context(), scope, intent); err != nil {
		t.Fatal("bound send rejected:", err)
	}
	for name, bad := range map[string]transmit.Scope{
		"other run":    {TaskRef: scope.TaskRef, RunRef: "run-other", CaseRef: scope.CaseRef, PolicyRef: scope.PolicyRef},
		"other case":   {TaskRef: scope.TaskRef, RunRef: runRef, CaseRef: strings.Repeat("0", 64), PolicyRef: scope.PolicyRef},
		"other policy": {TaskRef: scope.TaskRef, RunRef: runRef, CaseRef: scope.CaseRef, PolicyRef: "policy-other"},
		"other task":   {TaskRef: strconv.FormatInt(taskID, 10), RunRef: runRef, CaseRef: scope.CaseRef, PolicyRef: scope.PolicyRef},
	} {
		if guard.AuthorizeExecution(t.Context(), bad, intent) == nil {
			t.Fatalf("%s authorized", name)
		}
	}
	currentErr = ErrAccessReview
	if guard.AuthorizeExecution(t.Context(), scope, intent) == nil {
		t.Fatal("send authorized after owner/target check failed")
	}
	currentErr = nil
	if _, err := s.m.pg.ExecContext(t.Context(), `UPDATE tasks SET paused=true WHERE id=$1`, followup.ID); err != nil {
		t.Fatal(err)
	}
	if err := guard.CheckTaskQuiescent(t.Context(), followup.ID); err != nil {
		t.Fatal("paused follow-up not quiescent:", err)
	}
	if StartAccessReviewExecution(t.Context(), s.m.pg.DB, requestID, followup.ID, runRef, strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)) == nil {
		t.Fatal("second execution for one selection accepted")
	}
	pendingRecovery := func() *AccessReviewRequest {
		t.Helper()
		list, err := InterruptedAccessReviews(t.Context(), s.m.pg.DB)
		if err != nil {
			t.Fatal(err)
		}
		for i := range list {
			if list[i].ID == requestID {
				return &list[i]
			}
		}
		return nil
	}
	if r := pendingRecovery(); r == nil || r.FollowupTaskID != followup.ID || r.FollowupExplorationID <= 0 || r.ExecutionRef != runRef {
		t.Fatalf("running follow-up not reported for recovery: %+v", r)
	}
	reportOK("running")
	if FinishAccessReview(t.Context(), s.m.pg.DB, requestID, runRef, "completed", "", AccessReviewReasonConfirmed) == nil {
		t.Fatal("completion without a verdict accepted")
	}
	if _, err := s.m.pg.ExecContext(t.Context(), `INSERT INTO diagnostic_candidate_verification_events(request_id,step,process_state,verdict,reason,sources,sources_digest,rule_version,execution_ref) VALUES($1,3,'completed','unsupported','x','[]'::json,$2,'selected/e3-v1',$3)`,
		requestID, emptyAccessReviewSourcesDigest, runRef); err == nil {
		t.Fatal("unsupported verdict accepted")
	}
	if FinishAccessReview(t.Context(), s.m.pg.DB, requestID, "run-other", "completed", "confirmed", AccessReviewReasonConfirmed) == nil {
		t.Fatal("verdict for another execution accepted")
	}
	if err := FinishAccessReview(t.Context(), s.m.pg.DB, requestID, runRef, "completed", "confirmed", AccessReviewReasonConfirmed); err != nil {
		t.Fatal("bound verdict rejected:", err)
	}
	if _, err := s.m.pg.ExecContext(t.Context(), `UPDATE tasks SET paused=false WHERE id=$1`, followup.ID); err != nil {
		t.Fatal(err)
	}
	if guard.AuthorizeExecution(t.Context(), scope, intent) == nil {
		t.Fatal("send authorized after the review finished")
	}
	history := invoke(access, "")
	page = candidateVerificationPage{}
	if history.Code != 200 || json.Unmarshal(history.Body.Bytes(), &page) != nil || len(page.Verifications) != 1 ||
		page.Verifications[0].Latest.State != "completed" || page.Verifications[0].Latest.Verdict == nil || *page.Verifications[0].Latest.Verdict != "confirmed" {
		t.Fatalf("completed review not shown: status=%d body=%s", history.Code, history.Body.String())
	}
	reportOK("completed")
	if r := pendingRecovery(); r != nil {
		t.Fatalf("finished review still reported as interrupted: %+v", r)
	}
}

func TestAccessReviewVerdictSummary(t *testing.T) {
	for in, want := range map[string][2]string{
		"confirmed":   {"confirmed", AccessReviewReasonConfirmed},
		"allowed":     {"negative", AccessReviewReasonAllowed},
		"suspected":   {"insufficient", AccessReviewReasonUndecidable},
		"undecidable": {"insufficient", AccessReviewReasonUndecidable},
		"":            {"insufficient", AccessReviewReasonUndecidable},
	} {
		if v, r := AccessReviewVerdict(in); v != want[0] || r != want[1] || !accessReviewCompletedReason(v, r) {
			t.Fatalf("%q -> %s/%s", in, v, r)
		}
	}
	if accessReviewCompletedReason("confirmed", AccessReviewReasonAllowed) || accessReviewCompletedReason("unsupported", AccessReviewReasonNotRun) {
		t.Fatal("mismatched verdict reason accepted")
	}
	// 접근 거부 관찰은 판단 불가 안에서만 남는다(취약점 없음이 아니다).
	if !accessReviewCompletedReason("insufficient", AccessReviewReasonAccessDenied) || accessReviewCompletedReason("negative", AccessReviewReasonAccessDenied) {
		t.Fatal("access-denied reason must stay insufficient")
	}
	for _, c := range []struct {
		labels []string
		want   bool
	}{
		{[]string{"idor", "", "주문"}, true},
		{[]string{"broken_access_control", "", ""}, true},
		// 기능 수준(BFLA)도 사용자 선택형 후속 검토(D1 읽기 전용 수직 비교)를 받는다.
		{[]string{"bfla", "", "관리자 기능"}, true},
		{[]string{"security_headers", "html_nosniff_missing", ""}, false},
	} {
		got := AccessReviewCandidate(db.DiagnosticCandidate{VulnClass: c.labels[0], VerificationClaim: c.labels[1], Name: c.labels[2]})
		if got != c.want {
			t.Fatalf("%v -> %v", c.labels, got)
		}
	}
}
