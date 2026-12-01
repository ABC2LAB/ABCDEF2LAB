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

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/oracle"
)

type followupRequestTestEndpoint struct{ verificationOwnerEndpoint }

func (e *followupRequestTestEndpoint) Call(ctx context.Context, req diagnosisprep.Request) (diagnosisprep.Response, error) {
	if req.Command == diagnosisprep.ProductControl && req.Product != nil && req.Product.Operation == "policy_source" {
		return diagnosisprep.Response{Version: req.Version, RequestID: req.RequestID,
			Product: &diagnosisprep.ProductResponse{PolicySource: matchedProductSource(), Confirmation: &diagnosisprep.ProductConfirmationState{}}}, nil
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
	endpoint := &followupRequestTestEndpoint{verificationOwnerEndpoint: verificationOwnerEndpoint{task: strconv.FormatInt(taskID, 10)}}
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
	first := call(http.MethodPost, path, body)
	if first.Code != 200 {
		t.Fatalf("request status=%d body=%s", first.Code, first.Body.String())
	}
	var saved db.FollowupRequest
	if json.Unmarshal(first.Body.Bytes(), &saved) != nil || saved.ID <= 0 || saved.Latest.State != "requested" {
		t.Fatal("stored request missing")
	}
	repeat := call(http.MethodPost, path, body)
	if repeat.Code != 200 || !strings.Contains(repeat.Body.String(), fmt.Sprintf(`"id":%d`, saved.ID)) {
		t.Fatalf("idempotent request changed: %d", repeat.Code)
	}
	got := call(http.MethodGet, path+"?request_id=synthetic-followup-api-001", nil)
	if got.Code != 200 || !strings.Contains(got.Body.String(), fmt.Sprintf(`"id":%d`, saved.ID)) {
		t.Fatalf("history status=%d", got.Code)
	}
	denied := &followupRequestTestEndpoint{verificationOwnerEndpoint: verificationOwnerEndpoint{task: "other-task"}}
	w := httptest.NewRecorder()
	remediationFollowupExecutionHTTP(w, httptest.NewRequest(http.MethodGet, path+"?request_id=synthetic-followup-api-001", nil),
		s.m.pg.DB, auth, denied)
	if w.Code != http.StatusForbidden {
		t.Fatalf("other task read history: %d", w.Code)
	}
}
