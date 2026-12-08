package server

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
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
	"github.com/Autumn-27/artex/followup"
)

const remediationFollowupExecutionPrefix = "/api/product/tasks/"
const remediationFollowupExecutionSuffix = "/remediation-followups"

func parseRemediationFollowupExecutionRoute(r *http.Request) (int64, string, string, bool) {
	if r.URL.RawPath != "" || r.URL.ForceQuery || !strings.HasPrefix(r.URL.Path, remediationFollowupExecutionPrefix) {
		return 0, "", "", false
	}
	path := strings.TrimPrefix(r.URL.Path, remediationFollowupExecutionPrefix)
	if r.Method == http.MethodPost && r.URL.RawQuery == "" &&
		strings.Contains(path, remediationFollowupExecutionSuffix+"/") {
		prefix, action, found := strings.Cut(path, remediationFollowupExecutionSuffix+"/")
		if !found {
			return 0, "", "", false
		}
		key, operation, found := strings.Cut(action, "/")
		if found && candidateVerificationKey.MatchString(key) &&
			(operation == "plan" || operation == "approve" || operation == "reject" || operation == "execute" || operation == "cancel") {
			task, err := strconv.ParseInt(prefix, 10, 64)
			if err == nil && task > 0 && strconv.FormatInt(task, 10) == prefix {
				return task, key, operation, true
			}
		}
		return 0, "", "", false
	}
	id, ok := strings.CutSuffix(path, remediationFollowupExecutionSuffix)
	if !ok || id == "" {
		return 0, "", "", false
	}
	task, err := strconv.ParseInt(id, 10, 64)
	if err != nil || task <= 0 || strconv.FormatInt(task, 10) != id {
		return 0, "", "", false
	}
	if r.Method == http.MethodPost {
		return task, "", "create", r.URL.RawQuery == ""
	}
	if r.Method == http.MethodGet && strings.HasPrefix(r.URL.RawQuery, "request_id=") {
		key := strings.TrimPrefix(r.URL.RawQuery, "request_id=")
		return task, key, "read", candidateVerificationKey.MatchString(key)
	}
	if r.Method == http.MethodGet && r.URL.RawQuery == "" {
		return task, "", "list", true
	}
	return 0, "", "", false
}

// remediationFollowupExecutionHTTP accepts only an immutable selection. Planning,
// approval and sending are later transitions; POST cannot transmit a request.
func remediationFollowupExecutionHTTP(w http.ResponseWriter, r *http.Request, pool *sql.DB, authenticate diagnosisapi.Authenticate, endpoint diagnosisprep.Endpoint) {
	taskID, key, action, ok := parseRemediationFollowupExecutionRoute(r)
	if !ok || (r.Method != http.MethodGet && r.Method != http.MethodPost) ||
		(action == "plan" && (r.ContentLength != 0 || len(r.TransferEncoding) != 0)) ||
		((action == "read" || action == "list") && (r.ContentLength != 0 || len(r.TransferEncoding) != 0)) {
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
		if action == "list" {
			stored, err := store.ListRemediationFollowupRequests(ctx, taskID, owner)
			if err != nil {
				candidateVerificationError(w, 503, "followup_storage_unavailable")
				return
			}
			writeJSON(w, 200, stored)
			return
		}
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
	if action == "plan" {
		stored, err := store.RemediationFollowupRequest(ctx, taskID, owner, key)
		if errors.Is(err, sql.ErrNoRows) {
			candidateVerificationError(w, 404, "followup_not_found")
			return
		}
		if err != nil {
			candidateVerificationError(w, 503, "followup_storage_unavailable")
			return
		}
		control := diagnosisprep.Request{Version: diagnosisprep.Version, RequestID: "remediation-followup-plan",
			Command: diagnosisprep.ProductControl, Principal: owner,
			Product: &diagnosisprep.ProductRequest{Operation: "followup_plan", JobID: strconv.FormatInt(stored.ID, 10)}}
		response, err := endpoint.Call(ctx, control)
		if err != nil || diagnosisprep.ValidateResponse(control, response) != nil || response.Error != "" || response.Product == nil {
			candidateVerificationError(w, 503, "followup_plan_unavailable")
			return
		}
		if response.Product.Reason != "planned" {
			// 계획 거절 사유는 닫힌 목록에 있는 것만 운영자에게 그대로 돌려준다(계획 전용 사유 포함).
			for _, reason := range followup.PlanReasons {
				if response.Product.Reason == reason {
					candidateVerificationError(w, 409, reason)
					return
				}
			}
			candidateVerificationError(w, 503, "followup_plan_unavailable")
			return
		}
		stored, err = store.RemediationFollowupRequest(ctx, taskID, owner, key)
		if err != nil || stored.Plan == nil || stored.Latest.State != "awaiting_approval" {
			candidateVerificationError(w, 503, "followup_storage_unavailable")
			return
		}
		writeJSON(w, 200, stored)
		return
	}
	if action == "approve" || action == "reject" || action == "execute" || action == "cancel" {
		stored, err := store.RemediationFollowupRequest(ctx, taskID, owner, key)
		if errors.Is(err, sql.ErrNoRows) {
			candidateVerificationError(w, 404, "followup_not_found")
			return
		}
		if err != nil || stored.Plan == nil {
			candidateVerificationError(w, 409, "followup_plan_unavailable")
			return
		}
		media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		var input struct {
			PlanDigest string `json:"plan_digest"`
		}
		raw, readErr := io.ReadAll(http.MaxBytesReader(w, r.Body, 1024))
		if err != nil || media != "application/json" || readErr != nil || strictJSON(raw, &input) != nil ||
			input.PlanDigest != stored.Plan.Digest {
			candidateVerificationError(w, 409, "followup_plan_changed")
			return
		}
		if action == "approve" || action == "reject" {
			if stored.Latest.State != "awaiting_approval" {
				candidateVerificationError(w, 409, "followup_decision_closed")
				return
			}
			state, reason, approvalRef := "rejected", "operator_rejected", ""
			if action == "approve" {
				if !time.Now().Before(stored.Plan.ExpiresAt) {
					candidateVerificationError(w, 409, "followup_plan_expired")
					return
				}
				ref := make([]byte, 16)
				if _, err := rand.Read(ref); err != nil {
					candidateVerificationError(w, 503, "followup_approval_unavailable")
					return
				}
				state, reason, approvalRef = "approved", "operator_approved", "approval-"+hex.EncodeToString(ref)
			}
			if err := store.AppendRemediationFollowupEvent(ctx, stored.ID, state, reason, approvalRef, 0, ""); err != nil {
				candidateVerificationError(w, 409, "followup_decision_closed")
				return
			}
		} else if action == "cancel" {
			if stored.Latest.State != "approved" && stored.Latest.State != "running" {
				candidateVerificationError(w, 409, "followup_decision_closed")
				return
			}
			if err := store.AppendRemediationFollowupEvent(ctx, stored.ID, "cancelled", "operator_cancelled", "", 0, ""); err != nil {
				candidateVerificationError(w, 409, "followup_decision_closed")
				return
			}
		}
		if action == "approve" || action == "execute" || action == "cancel" {
			operation := "followup_execute"
			if action == "cancel" {
				operation = "followup_cancel"
			}
			control := diagnosisprep.Request{Version: diagnosisprep.Version, RequestID: "remediation-followup-" + operation,
				Command: diagnosisprep.ProductControl, Principal: owner,
				Product: &diagnosisprep.ProductRequest{Operation: operation, JobID: strconv.FormatInt(stored.ID, 10), CommandKey: stored.Plan.Digest}}
			response, err := endpoint.Call(ctx, control)
			if err != nil || diagnosisprep.ValidateResponse(control, response) != nil || response.Error != "" || response.Product == nil {
				candidateVerificationError(w, 503, "followup_execution_unavailable")
				return
			}
			if operation == "followup_execute" && response.Product.Reason != "scheduled" ||
				operation == "followup_cancel" && response.Product.Reason != "cancelled" {
				candidateVerificationError(w, 503, "followup_execution_unavailable")
				return
			}
		}
		stored, err = store.RemediationFollowupRequest(ctx, taskID, owner, key)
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
	// 보고서 전체의 workflow·승인 기록은 product_api 역할에서 읽지 않는다.
	// 준비 서비스가 product_runtime으로 같은 보고서 정본을 확인한 뒤
	// 정상 종료 여부와 유효한 E③ 확정 항목 ID만 비공개 IPC에 싣는다.
	sourcesRequest := diagnosisprep.Request{Version: diagnosisprep.Version, RequestID: "remediation-followup-sources",
		Command: diagnosisprep.ProductControl, Principal: owner,
		Product: &diagnosisprep.ProductRequest{Operation: "followup_sources", JobID: auth.Job.ID}}
	sourcesResponse, err := endpoint.Call(ctx, sourcesRequest)
	if err != nil || diagnosisprep.ValidateResponse(sourcesRequest, sourcesResponse) != nil || sourcesResponse.Error != "" ||
		sourcesResponse.Product == nil || sourcesResponse.Product.Reason != "" || sourcesResponse.Product.FollowupSources == nil ||
		sourcesResponse.Product.FollowupSources.TaskID != taskRef {
		candidateVerificationError(w, 503, "followup_source_unavailable")
		return
	}
	sources := sourcesResponse.Product.FollowupSources
	if !sources.RunCompleted {
		candidateVerificationError(w, 409, "diagnosis_not_completed")
		return
	}
	confirmed := map[string]bool{}
	for _, entry := range sources.ConfirmedEntries {
		confirmed[entry] = true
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
	writeJSON(w, http.StatusCreated, stored)
}
