package server

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/diagnosisapi"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/report"
)

const remediationFollowupExecutionPrefix = "/api/product/tasks/"
const remediationFollowupExecutionSuffix = "/remediation-followups"

func parseRemediationFollowupExecutionRoute(r *http.Request) (int64, string, bool) {
	if r.URL.RawPath != "" || r.URL.ForceQuery || !strings.HasPrefix(r.URL.Path, remediationFollowupExecutionPrefix) {
		return 0, "", false
	}
	path := strings.TrimPrefix(r.URL.Path, remediationFollowupExecutionPrefix)
	id, ok := strings.CutSuffix(path, remediationFollowupExecutionSuffix)
	if !ok || id == "" {
		return 0, "", false
	}
	task, err := strconv.ParseInt(id, 10, 64)
	if err != nil || task <= 0 || strconv.FormatInt(task, 10) != id {
		return 0, "", false
	}
	if r.Method == http.MethodPost {
		return task, "", r.URL.RawQuery == ""
	}
	if r.Method == http.MethodGet && strings.HasPrefix(r.URL.RawQuery, "request_id=") {
		key := strings.TrimPrefix(r.URL.RawQuery, "request_id=")
		return task, key, candidateVerificationKey.MatchString(key)
	}
	return 0, "", false
}

// remediationFollowupExecutionHTTP accepts only an immutable selection. Planning,
// approval and sending are later transitions; POST cannot transmit a request.
func remediationFollowupExecutionHTTP(w http.ResponseWriter, r *http.Request, pool *sql.DB, authenticate diagnosisapi.Authenticate, endpoint diagnosisprep.Endpoint) {
	taskID, key, ok := parseRemediationFollowupExecutionRoute(r)
	if !ok || (r.Method != http.MethodGet && r.Method != http.MethodPost) ||
		(r.Method == http.MethodGet && (r.ContentLength != 0 || len(r.TransferEncoding) != 0)) {
		candidateVerificationError(w, 400, "invalid_followup_request")
		return
	}
	owner, err := authenticate(r)
	if err != nil || owner == "" {
		candidateVerificationError(w, 401, "authentication_required")
		return
	}
	if pool == nil || endpoint == nil {
		candidateVerificationError(w, 503, "followup_storage_unavailable")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	taskRef := strconv.FormatInt(taskID, 10)
	req := diagnosisprep.Request{Version: diagnosisprep.Version, RequestID: "remediation-followup-owner",
		Command: diagnosisprep.AuthorizeTask, Principal: owner, TaskID: taskRef}
	auth, err := endpoint.Call(ctx, req)
	if err != nil || diagnosisprep.ValidateResponse(req, auth) != nil {
		candidateVerificationError(w, 503, "followup_owner_unavailable")
		return
	}
	if auth.Authorized == nil || !*auth.Authorized || auth.Job == nil || auth.Job.TaskID != taskRef {
		candidateVerificationError(w, 403, "followup_scope_denied")
		return
	}
	store := &db.DB{DB: pool}
	if r.Method == http.MethodGet {
		stored, err := store.RemediationFollowupRequest(ctx, taskID, owner, key)
		if errors.Is(err, sql.ErrNoRows) {
			candidateVerificationError(w, 404, "followup_not_found")
			return
		}
		if err != nil {
			candidateVerificationError(w, 503, "followup_storage_unavailable")
			return
		}
		writeJSON(w, 200, stored)
		return
	}
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		candidateVerificationError(w, 400, "invalid_followup_request")
		return
	}
	var input struct {
		RequestID string                 `json:"request_id"`
		Items     []db.FollowupSelection `json:"items"`
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<10))
	if err != nil || strictJSON(raw, &input) != nil || !candidateVerificationKey.MatchString(input.RequestID) ||
		len(input.Items) < 1 || len(input.Items) > followupMaxItems {
		candidateVerificationError(w, 400, "invalid_followup_request")
		return
	}
	// E③ 판정 권한은 보고서와 동일한 동결 정책·정본·봉인 확인에서만 온다.
	ctx = WithDiagnosticProductReport(ctx, taskRef, auth.Job.ID, endpoint)
	data, err := loadDiagnosticReportWithCaptures(ctx, store, taskID, time.Now(), false)
	if err != nil {
		candidateVerificationError(w, 503, "followup_source_unavailable")
		return
	}
	if data.Run == nil || data.Run.State != report.DiagnosticRunCompleted {
		candidateVerificationError(w, 409, "diagnosis_not_completed")
		return
	}
	confirmed := map[string]bool{}
	for _, row := range data.ProductConfirmed {
		confirmed["product-verdict-"+row.VerdictID] = true
	}
	for _, item := range input.Items {
		if !confirmed[item.EntryID] {
			candidateVerificationError(w, 409, "followup_original_unavailable")
			return
		}
		record, err := db.GetDiagnosticRemediationRecord(ctx, pool, taskID, item.EntryID)
		if err != nil || record == nil || record.Stale || record.ID != item.RecordID || record.Bundle.InputDigest != item.OriginalDigest {
			candidateVerificationError(w, 409, "followup_original_changed")
			return
		}
	}
	current, err := authenticate(r)
	if err != nil || current != owner {
		candidateVerificationError(w, 401, "authentication_required")
		return
	}
	stored, err := store.CreateRemediationFollowupRequest(ctx, taskID, owner, input.RequestID, input.Items)
	if errors.Is(err, db.ErrRemediationFollowupConflict) {
		candidateVerificationError(w, 409, "followup_request_conflict")
		return
	}
	if errors.Is(err, db.ErrRemediationFollowupInput) {
		candidateVerificationError(w, 400, "invalid_followup_request")
		return
	}
	if err != nil {
		candidateVerificationError(w, 503, "followup_storage_unavailable")
		return
	}
	writeJSON(w, 200, stored)
}
