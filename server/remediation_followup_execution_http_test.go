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
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/followup"
	"github.com/Autumn-27/artex/oracle"
	"github.com/Autumn-27/artex/report"
)

type followupRequestTestEndpoint struct {
	verificationOwnerEndpoint
	store    *db.DB
	executes int
}

type followupSourceOverrideEndpoint struct {
	diagnosisprep.Endpoint
	sources diagnosisprep.ProductFollowupSources
}

func (e followupSourceOverrideEndpoint) Call(ctx context.Context, req diagnosisprep.Request) (diagnosisprep.Response, error) {
	if req.Command == diagnosisprep.ProductControl && req.Product != nil && req.Product.Operation == "followup_sources" {
		return diagnosisprep.Response{Version: req.Version, RequestID: req.RequestID,
			Product: &diagnosisprep.ProductResponse{FollowupSources: &e.sources}}, nil
	}
	return e.Endpoint.Call(ctx, req)
}

func TestRemediationFollowupReportProjectsLatestWithoutRewritingE3(t *testing.T) {
	s, recorded, _ := trafficEvidenceServer(t)
	finding, err := s.m.pg.GetFinding(recorded.FindingID)
	if err != nil || finding.TaskID == nil {
		t.Fatal(err)
	}
	taskID := *finding.TaskID
	verdict := storeProductVerdictKind(t, s.m.pg, taskID, "document", "revision-1", oracle.Confirmed)
	if err := saveDiagnosisVerificationPolicy(t.Context(), s.m.pg.DB, taskID, "synthetic-report-run"); err != nil {
		t.Fatal(err)
	}
	state := requestApprovalRunState{RunRef: "synthetic-report-run", Phase: "closed", Outcome: "completed", DrainComplete: true}
	if err := saveDiagnosisRunRecordGoal(t.Context(), s.m.pg.DB, taskID, state, nil, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	entry := "product-verdict-" + strconv.FormatInt(verdict.VerdictID, 10)
	source, err := db.LoadDiagnosticRemediationSource(t.Context(), s.m.pg.DB, taskID, entry)
	if err != nil {
		t.Fatal(err)
	}
	record, err := s.m.pg.SaveDiagnosticRemediation(t.Context(), taskID, entry, source.SourceDigest, nil)
	if err != nil {
		t.Fatal(err)
	}
	item := db.FollowupSelection{RecordID: record.ID, EntryID: entry, OriginalDigest: record.Bundle.InputDigest}
	makeRequest := func(key string) db.FollowupRequest {
		t.Helper()
		request, err := s.m.pg.CreateRemediationFollowupRequest(t.Context(), taskID, "ARTEX", key, []db.FollowupSelection{item})
		if err != nil {
			t.Fatal(err)
		}
		plan := db.FollowupPlan{Digest: strings.Repeat("a", 64), ScopeDigest: strings.Repeat("b", 64), MaxRequests: 10,
			RequestTimeoutMS: 10000, ExpiresAt: time.Now().Add(time.Minute)}
		if err := s.m.pg.PlanRemediationFollowup(t.Context(), request.ID, plan); err != nil {
			t.Fatal(err)
		}
		if err := s.m.pg.AppendRemediationFollowupEvent(t.Context(), request.ID, "approved", "operator_approved", "approval-synthetic", 0, ""); err != nil {
			t.Fatal(err)
		}
		return request
	}
	makeTask := func() int64 {
		t.Helper()
		prepared, err := s.m.pg.CreateTask("synthetic remediation followup", "synthetic read", nil, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		return prepared.ID
	}
	first := makeRequest("synthetic-followup-report-001")
	if err := s.m.pg.AppendRemediationFollowupEvent(t.Context(), first.ID, "running", "execution_started", "approval-synthetic", makeTask(), "run-synthetic-001"); err != nil {
		t.Fatal(err)
	}
	result := db.FollowupResult{Position: 1, Outcome: followup.Fixed, Reason: followup.ReasonCrossReadDenied,
		RuleVersion: followup.Version, EvidenceDigest: strings.Repeat("c", 64), AuditRefs: []db.FollowupAuditRef{{CallRef: "call-synthetic", AttemptRef: "attempt-synthetic"}}}
	if err := s.m.pg.CompleteRemediationFollowup(t.Context(), first.ID, []db.FollowupResult{result}); err != nil {
		t.Fatal(err)
	}
	second := makeRequest("synthetic-followup-report-002")
	if err := s.m.pg.AppendRemediationFollowupEvent(t.Context(), second.ID, "running", "execution_started", "approval-synthetic", makeTask(), "run-synthetic-002"); err != nil {
		t.Fatal(err)
	}
	if err := s.m.pg.AppendRemediationFollowupEvent(t.Context(), second.ID, "failed", "execution_interrupted", "", 0, ""); err != nil {
		t.Fatal(err)
	}
	endpoint := &followupRequestTestEndpoint{verificationOwnerEndpoint: verificationOwnerEndpoint{task: strconv.FormatInt(taskID, 10)}}
	ctx := WithDiagnosticProductReport(t.Context(), strconv.FormatInt(taskID, 10), productListJob, endpoint)
	data, err := loadDiagnosticReportWithCaptures(ctx, s.m.pg, taskID, time.Now(), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(data.ProductConfirmed) != 1 || len(data.RemediationFollowups) != 1 || data.RemediationFollowups[0].State != "failed" ||
		data.RemediationFollowups[0].Outcome != "" || data.RemediationFollowups[0].PreviousOutcome != followup.Fixed {
		t.Fatalf("latest attempt rewrote original verdict: %+v", data.RemediationFollowups)
	}
	view := httptest.NewRecorder()
	s.diagnosticReport(view, httptest.NewRequest(http.MethodGet,
		fmt.Sprintf("/api/report/diagnostic?task=%d&audience=internal&format=followup-json", taskID), nil).WithContext(ctx))
	var projection struct {
		Version              string                                 `json:"version"`
		RemediationFollowups []report.DiagnosticRemediationFollowup `json:"remediation_followups"`
	}
	if view.Code != http.StatusOK || json.Unmarshal(view.Body.Bytes(), &projection) != nil ||
		projection.Version != "remediation-followup-report/v1" || len(projection.RemediationFollowups) != 1 ||
		projection.RemediationFollowups[0].State != "failed" || projection.RemediationFollowups[0].PreviousOutcome != followup.Fixed {
		t.Fatalf("followup JSON projection unavailable: %d %s", view.Code, view.Body.String())
	}
	for _, field := range []string{`"outcome":""`, `"previous_outcome":"fixed"`, `"stale":false`} {
		if !strings.Contains(view.Body.String(), field) {
			t.Fatalf("followup JSON field %s missing", field)
		}
	}
	if view.Header().Get("Content-Type") != "application/json; charset=utf-8" || view.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("followup JSON response headers missing")
	}
	denied := httptest.NewRecorder()
	s.diagnosticReport(denied, httptest.NewRequest(http.MethodGet,
		fmt.Sprintf("/api/report/diagnostic?task=%d&format=followup-json", taskID), nil).WithContext(ctx))
	if denied.Code != http.StatusBadRequest {
		t.Fatal("followup JSON without internal audience accepted")
	}
	unverified, err := loadDiagnosticReportWithCaptures(t.Context(), s.m.pg, taskID, time.Now(), false)
	if err != nil || len(unverified.RemediationFollowups) != 1 || !unverified.RemediationFollowups[0].Stale ||
		unverified.RemediationFollowups[0].Outcome != "" || unverified.RemediationFollowups[0].Reason != "original_verdict_unverified" {
		t.Fatalf("unverified E3 source retained current followup claim: %+v err=%v", unverified.RemediationFollowups, err)
	}
}

func (e *followupRequestTestEndpoint) Call(ctx context.Context, req diagnosisprep.Request) (diagnosisprep.Response, error) {
	if req.Command == diagnosisprep.ProductControl && req.Product != nil && req.Product.Operation == "followup_plan" {
		id, err := strconv.ParseInt(req.Product.JobID, 10, 64)
		if err != nil {
			return diagnosisprep.Response{}, err
		}
		plan := db.FollowupPlan{Digest: strings.Repeat("a", 64), ScopeDigest: strings.Repeat("b", 64),
			MaxRequests: 10, RequestTimeoutMS: 10000, ExpiresAt: time.Now().Add(time.Minute)}
		if err := e.store.PlanRemediationFollowup(ctx, id, plan); err != nil {
			return diagnosisprep.Response{}, err
		}
		return diagnosisprep.Response{Version: req.Version, RequestID: req.RequestID,
			Product: &diagnosisprep.ProductResponse{Reason: "planned"}}, nil
	}
	if req.Command == diagnosisprep.ProductControl && req.Product != nil && req.Product.Operation == "followup_execute" {
		e.executes++
		return diagnosisprep.Response{Version: req.Version, RequestID: req.RequestID,
			Product: &diagnosisprep.ProductResponse{Reason: "scheduled"}}, nil
	}
	if req.Command == diagnosisprep.ProductControl && req.Product != nil && req.Product.Operation == "followup_cancel" {
		return diagnosisprep.Response{Version: req.Version, RequestID: req.RequestID,
			Product: &diagnosisprep.ProductResponse{Reason: "cancelled"}}, nil
	}
	if req.Command == diagnosisprep.ProductControl && req.Product != nil && req.Product.Operation == "policy_source" {
		return diagnosisprep.Response{Version: req.Version, RequestID: req.RequestID,
			Product: &diagnosisprep.ProductResponse{PolicySource: matchedProductSource(), Confirmation: &diagnosisprep.ProductConfirmationState{}}}, nil
	}
	if req.Command == diagnosisprep.ProductControl && req.Product != nil && req.Product.Operation == "followup_sources" {
		if e.store == nil || req.Product.JobID != productListJob {
			return diagnosisprep.Response{}, diagnosisprep.ErrProtocol
		}
		taskID, err := strconv.ParseInt(e.task, 10, 64)
		if err != nil {
			return diagnosisprep.Response{}, err
		}
		sources, err := ReadRemediationFollowupSources(ctx, e.store.DB, taskID, productListJob, e)
		if err != nil {
			return diagnosisprep.Response{}, err
		}
		return diagnosisprep.Response{Version: req.Version, RequestID: req.RequestID,
			Product: &diagnosisprep.ProductResponse{FollowupSources: &sources}}, nil
	}
	out, err := e.verificationOwnerEndpoint.Call(ctx, req)
	if out.Job != nil {
		out.Job.ID = productListJob
	}
	return out, err
}

func TestRemediationFollowupRequestProductAPI(t *testing.T) {
	s, recorded, _ := trafficEvidenceServer(t)
	finding, err := s.m.pg.GetFinding(recorded.FindingID)
	if err != nil || finding.TaskID == nil {
		t.Fatal("fixture task missing", err)
	}
	taskID := *finding.TaskID
	verdict := storeProductVerdictKind(t, s.m.pg, taskID, "document", "revision-1", oracle.Confirmed)
	storeProductVerdictKind(t, s.m.pg, taskID, "note", "revision-1", oracle.Undecidable)
	if err := saveDiagnosisVerificationPolicy(t.Context(), s.m.pg.DB, taskID, "synthetic-report-run"); err != nil {
		t.Fatal(err)
	}
	state := requestApprovalRunState{RunRef: "synthetic-report-run", Phase: "closed", Outcome: "completed", DrainComplete: true}
	if err := saveDiagnosisRunRecordGoal(t.Context(), s.m.pg.DB, taskID, state, nil, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	entry := "product-verdict-" + strconv.FormatInt(verdict.VerdictID, 10)
	source, err := db.LoadDiagnosticRemediationSource(t.Context(), s.m.pg.DB, taskID, entry)
	if err != nil {
		t.Fatal(err)
	}
	record, err := s.m.pg.SaveDiagnosticRemediation(t.Context(), taskID, entry, source.SourceDigest, nil)
	if err != nil {
		t.Fatal(err)
	}
	endpoint := &followupRequestTestEndpoint{verificationOwnerEndpoint: verificationOwnerEndpoint{task: strconv.FormatInt(taskID, 10)}, store: s.m.pg}
	auth := func(*http.Request) (string, error) { return "ARTEX", nil }
	path := fmt.Sprintf("/api/product/tasks/%d/remediation-followups", taskID)
	body, _ := json.Marshal(map[string]any{"request_id": "synthetic-followup-api-001", "items": []db.FollowupSelection{{
		RecordID: record.ID, EntryID: entry, OriginalDigest: record.Bundle.InputDigest}}})
	call := func(method, url string, raw []byte) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, url, strings.NewReader(string(raw)))
		if method == http.MethodPost {
			req.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		remediationFollowupExecutionHTTP(w, req, s.m.pg.DB, auth, endpoint)
		return w
	}
	for _, tc := range []struct {
		name    string
		sources diagnosisprep.ProductFollowupSources
		status  int
	}{
		{"other task", diagnosisprep.ProductFollowupSources{TaskID: strconv.FormatInt(taskID+1, 10), RunCompleted: true, ConfirmedEntries: []string{entry}}, 503},
		{"unfinished", diagnosisprep.ProductFollowupSources{TaskID: strconv.FormatInt(taskID, 10), ConfirmedEntries: []string{}}, 409},
		{"not confirmed", diagnosisprep.ProductFollowupSources{TaskID: strconv.FormatInt(taskID, 10), RunCompleted: true, ConfirmedEntries: []string{}}, 409},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(body)))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			remediationFollowupExecutionHTTP(w, req, s.m.pg.DB, auth,
				followupSourceOverrideEndpoint{Endpoint: endpoint, sources: tc.sources})
			if w.Code != tc.status {
				t.Fatalf("source boundary: status=%d body=%s", w.Code, w.Body.String())
			}
		})
	}
	first := call(http.MethodPost, path, body)
	if first.Code != http.StatusCreated {
		t.Fatalf("request status=%d body=%s", first.Code, first.Body.String())
	}
	var saved db.FollowupRequest
	if json.Unmarshal(first.Body.Bytes(), &saved) != nil || saved.ID <= 0 || saved.Latest.State != "requested" {
		t.Fatal("stored request missing")
	}
	repeat := call(http.MethodPost, path, body)
	if repeat.Code != http.StatusCreated || !strings.Contains(repeat.Body.String(), fmt.Sprintf(`"id":%d`, saved.ID)) {
		t.Fatalf("idempotent request changed: %d", repeat.Code)
	}
	got := call(http.MethodGet, path+"?request_id=synthetic-followup-api-001", nil)
	if got.Code != 200 || !strings.Contains(got.Body.String(), fmt.Sprintf(`"id":%d`, saved.ID)) {
		t.Fatalf("history status=%d", got.Code)
	}
	listed := call(http.MethodGet, path, nil)
	if listed.Code != 200 || !strings.Contains(listed.Body.String(), fmt.Sprintf(`"id":%d`, saved.ID)) ||
		!strings.Contains(listed.Body.String(), `"events":[{"step":1`) {
		t.Fatalf("history list status=%d", listed.Code)
	}
	planned := call(http.MethodPost, path+"/synthetic-followup-api-001/plan", nil)
	if planned.Code != 200 || !strings.Contains(planned.Body.String(), `"state":"awaiting_approval"`) ||
		!strings.Contains(planned.Body.String(), `"max_requests":10`) {
		t.Fatalf("plan status=%d body=%s", planned.Code, planned.Body.String())
	}
	decision, _ := json.Marshal(map[string]string{"plan_digest": strings.Repeat("a", 64)})
	bad := call(http.MethodPost, path+"/synthetic-followup-api-001/approve", []byte(`{"plan_digest":"wrong"}`))
	if bad.Code != 409 || endpoint.executes != 0 {
		t.Fatalf("changed plan approved: %d", bad.Code)
	}
	approved := call(http.MethodPost, path+"/synthetic-followup-api-001/approve", decision)
	if approved.Code != 200 || !strings.Contains(approved.Body.String(), `"state":"approved"`) || endpoint.executes != 1 {
		t.Fatalf("approval did not schedule: %d", approved.Code)
	}
	duplicate := call(http.MethodPost, path+"/synthetic-followup-api-001/approve", decision)
	if duplicate.Code != 409 || endpoint.executes != 1 {
		t.Fatalf("approval repeated: %d", duplicate.Code)
	}
	cancelled := call(http.MethodPost, path+"/synthetic-followup-api-001/cancel", decision)
	if cancelled.Code != 200 || !strings.Contains(cancelled.Body.String(), `"state":"cancelled"`) {
		t.Fatalf("cancellation not durable: %d", cancelled.Code)
	}
	denied := &followupRequestTestEndpoint{verificationOwnerEndpoint: verificationOwnerEndpoint{task: "other-task"}}
	w := httptest.NewRecorder()
	remediationFollowupExecutionHTTP(w, httptest.NewRequest(http.MethodGet, path+"?request_id=synthetic-followup-api-001", nil),
		s.m.pg.DB, auth, denied)
	if w.Code != http.StatusForbidden {
		t.Fatalf("other task read history: %d", w.Code)
	}
}
