package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"time"

	"github.com/Autumn-27/artex/followup"
)

var ErrRemediationFollowupInput = errors.New("remediation_followup_input_invalid")
var ErrRemediationFollowupConflict = errors.New("remediation_followup_request_conflict")

var followupRequestKeyPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{7,127}$`)

// followupEntryPattern은 이행점검 입력 항목이다: 원래 회차 제품 판정(product-verdict-N) 또는 사용자가 고른 후속 검토가 확정한 원본
// 후보 항목(candidate-N). 후보 항목이 정말 후속 확정인지는 항목 추가 트리거(remediation_followup_access_review_verdict)가 본다.
var followupEntryPattern = regexp.MustCompile(`^(product-verdict|candidate)-[1-9][0-9]{0,18}$`)
var followupDigestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
var followupReasonPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,127}$`)
var followupAuditRefPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

// FollowupSelection binds a saved remediation bundle to one product E③ verdict:
// the original run's own verdict, or the selected access review verdict that the
// original candidate entry projects. A model candidate or an eval verdict cannot
// be promoted to an execution input.
type FollowupSelection struct {
	RecordID       int64  `json:"record_id"`
	EntryID        string `json:"entry_id"`
	OriginalDigest string `json:"original_digest"`
}

type FollowupRequest struct {
	ID          int64               `json:"id"`
	SourceTask  int64               `json:"source_task"`
	Requester   string              `json:"requester"`
	RequestKey  string              `json:"request_key"`
	RequestedAt time.Time           `json:"requested_at"`
	Items       []FollowupSelection `json:"items"`
	Latest      FollowupEvent       `json:"latest"`
	Events      []FollowupEvent     `json:"events,omitempty"`
	Plan        *FollowupPlan       `json:"plan,omitempty"`
	Results     []FollowupResult    `json:"results,omitempty"`
}

type FollowupPlan struct {
	Digest           string    `json:"plan_digest"`
	ScopeDigest      string    `json:"scope_digest"`
	MaxRequests      int       `json:"max_requests"`
	RequestTimeoutMS int64     `json:"request_timeout_ms"`
	ExpiresAt        time.Time `json:"expires_at"`
}

type FollowupEvent struct {
	Step          int       `json:"step"`
	State         string    `json:"state"`
	Reason        string    `json:"reason"`
	PlanDigest    string    `json:"plan_digest,omitempty"`
	ApprovalRef   string    `json:"approval_ref,omitempty"`
	ExecutionTask int64     `json:"execution_task,omitempty"`
	RunRef        string    `json:"run_ref,omitempty"`
	At            time.Time `json:"at"`
}

type FollowupResult struct {
	Position       int                `json:"position"`
	Outcome        string             `json:"outcome"`
	Reason         string             `json:"reason"`
	RuleVersion    string             `json:"rule_version"`
	EvidenceDigest string             `json:"evidence_digest"`
	AuditRefs      []FollowupAuditRef `json:"audit_refs"`
	CompletedAt    time.Time          `json:"completed_at"`
}

type FollowupAuditRef struct {
	CallRef    string `json:"call_ref"`
	AttemptRef string `json:"attempt_ref"`
}

func validFollowupSelections(items []FollowupSelection) bool {
	if len(items) == 0 || len(items) > 8 {
		return false
	}
	seen := map[int64]bool{}
	for _, item := range items {
		if item.RecordID <= 0 || seen[item.RecordID] || !followupEntryPattern.MatchString(item.EntryID) ||
			!followupDigestPattern.MatchString(item.OriginalDigest) {
			return false
		}
		seen[item.RecordID] = true
	}
	return true
}

// CreateRemediationFollowupRequest is an idempotent, no-transmission write.
// A repeated key is accepted only with the exact original selection.
func (d *DB) CreateRemediationFollowupRequest(ctx context.Context, sourceTask int64, requester, key string, items []FollowupSelection) (FollowupRequest, error) {
	var out FollowupRequest
	if d == nil || ctx == nil || sourceTask <= 0 || len(requester) == 0 || len(requester) > 128 ||
		!followupRequestKeyPattern.MatchString(key) || !validFollowupSelections(items) {
		return out, ErrRemediationFollowupInput
	}
	tx, err := d.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	var task int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM tasks WHERE id=$1 AND deleted_at IS NULL FOR UPDATE`, sourceTask).Scan(&task); err != nil {
		return out, err
	}
	var id int64
	err = tx.QueryRowContext(ctx, `INSERT INTO remediation_followup_execution_requests(source_task,requester,request_key)
		VALUES($1,$2,$3) ON CONFLICT (source_task,requester,request_key) DO NOTHING RETURNING id`, sourceTask, requester, key).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		existing, readErr := readFollowupRequest(ctx, tx, sourceTask, requester, key)
		if readErr != nil {
			return out, readErr
		}
		if len(existing.Items) != len(items) {
			return out, ErrRemediationFollowupConflict
		}
		for n := range items {
			if existing.Items[n] != items[n] {
				return out, ErrRemediationFollowupConflict
			}
		}
		return existing, tx.Commit()
	}
	if err != nil {
		return out, err
	}
	for position, item := range items {
		if _, err := tx.ExecContext(ctx, `INSERT INTO remediation_followup_execution_items
			(request_id,position,record_id,entry_id,original_digest) VALUES($1,$2,$3,$4,$5)`,
			id, position+1, item.RecordID, item.EntryID, item.OriginalDigest); err != nil {
			return out, err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO remediation_followup_execution_events(request_id,step,state,reason)
		VALUES($1,1,'requested','requested')`, id); err != nil {
		return out, err
	}
	out, err = readFollowupRequest(ctx, tx, sourceTask, requester, key)
	if err != nil {
		return FollowupRequest{}, err
	}
	return out, tx.Commit()
}

func readFollowupRequest(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, sourceTask int64, requester, key string) (FollowupRequest, error) {
	var out FollowupRequest
	var planDigest sql.NullString
	var approvalRef, runRef string
	var executionTask sql.NullInt64
	err := q.QueryRowContext(ctx, `SELECT r.id,r.source_task,r.requester,r.request_key,r.requested_at,
		e.step,e.state,e.reason,e.plan_digest,e.approval_ref,e.execution_task,e.run_ref,e.event_at
		FROM remediation_followup_execution_requests r
		JOIN LATERAL (SELECT * FROM remediation_followup_execution_events WHERE request_id=r.id ORDER BY step DESC LIMIT 1) e ON true
		WHERE r.source_task=$1 AND r.requester=$2 AND r.request_key=$3`, sourceTask, requester, key).
		Scan(&out.ID, &out.SourceTask, &out.Requester, &out.RequestKey, &out.RequestedAt,
			&out.Latest.Step, &out.Latest.State, &out.Latest.Reason, &planDigest, &approvalRef,
			&executionTask, &runRef, &out.Latest.At)
	if err != nil {
		return out, err
	}
	if planDigest.Valid {
		out.Latest.PlanDigest = planDigest.String
	}
	out.Latest.ApprovalRef, out.Latest.RunRef = approvalRef, runRef
	if executionTask.Valid {
		out.Latest.ExecutionTask = executionTask.Int64
	}
	eventRows, err := q.QueryContext(ctx, `SELECT step,state,reason,plan_digest,approval_ref,execution_task,run_ref,event_at
		FROM remediation_followup_execution_events WHERE request_id=$1 ORDER BY step LIMIT 257`, out.ID)
	if err != nil {
		return FollowupRequest{}, err
	}
	for eventRows.Next() {
		var event FollowupEvent
		var digest sql.NullString
		var task sql.NullInt64
		if err := eventRows.Scan(&event.Step, &event.State, &event.Reason, &digest, &event.ApprovalRef,
			&task, &event.RunRef, &event.At); err != nil {
			eventRows.Close()
			return FollowupRequest{}, err
		}
		if digest.Valid {
			event.PlanDigest = digest.String
		}
		if task.Valid {
			event.ExecutionTask = task.Int64
		}
		out.Events = append(out.Events, event)
	}
	err = eventRows.Err()
	eventRows.Close()
	if err != nil || len(out.Events) == 0 || len(out.Events) > 256 || out.Events[len(out.Events)-1] != out.Latest {
		return FollowupRequest{}, ErrRemediationFollowupInput
	}
	rows, err := q.QueryContext(ctx, `SELECT record_id,entry_id,original_digest FROM remediation_followup_execution_items
		WHERE request_id=$1 ORDER BY position`, out.ID)
	if err != nil {
		return FollowupRequest{}, err
	}
	for rows.Next() {
		var item FollowupSelection
		if err := rows.Scan(&item.RecordID, &item.EntryID, &item.OriginalDigest); err != nil {
			rows.Close()
			return FollowupRequest{}, err
		}
		out.Items = append(out.Items, item)
	}
	err = rows.Err()
	rows.Close()
	if err != nil || !validFollowupSelections(out.Items) {
		return FollowupRequest{}, ErrRemediationFollowupInput
	}
	rows, err = q.QueryContext(ctx, `SELECT position,outcome,reason,rule_version,evidence_digest,audit_refs::text,completed_at
		FROM remediation_followup_execution_results WHERE request_id=$1 ORDER BY position`, out.ID)
	if err != nil {
		return FollowupRequest{}, err
	}
	for rows.Next() {
		var result FollowupResult
		var refs []byte
		if err := rows.Scan(&result.Position, &result.Outcome, &result.Reason, &result.RuleVersion,
			&result.EvidenceDigest, &refs, &result.CompletedAt); err != nil || json.Unmarshal(refs, &result.AuditRefs) != nil {
			rows.Close()
			return FollowupRequest{}, ErrRemediationFollowupInput
		}
		out.Results = append(out.Results, result)
	}
	err = rows.Err()
	rows.Close()
	if err != nil || len(out.Results) > len(out.Items) {
		return FollowupRequest{}, ErrRemediationFollowupInput
	}
	var plan FollowupPlan
	err = q.QueryRowContext(ctx, `SELECT plan_digest,scope_digest,max_requests,request_timeout_ms,expires_at
		FROM remediation_followup_execution_plans WHERE request_id=$1`, out.ID).
		Scan(&plan.Digest, &plan.ScopeDigest, &plan.MaxRequests, &plan.RequestTimeoutMS, &plan.ExpiresAt)
	if err == nil {
		out.Plan = &plan
	} else if !errors.Is(err, sql.ErrNoRows) {
		return FollowupRequest{}, err
	}
	return out, nil
}

// RemediationFollowupRequest returns one request after the caller has checked task ownership.
func (d *DB) RemediationFollowupRequest(ctx context.Context, sourceTask int64, requester, key string) (FollowupRequest, error) {
	if d == nil || ctx == nil || sourceTask <= 0 || !followupRequestKeyPattern.MatchString(key) {
		return FollowupRequest{}, ErrRemediationFollowupInput
	}
	return readFollowupRequest(ctx, d.DB, sourceTask, requester, key)
}

// ListRemediationFollowupRequests reads durable attempts for one authorized
// task. It does not plan, admit, or send a target request.
func (d *DB) ListRemediationFollowupRequests(ctx context.Context, sourceTask int64, requester string) ([]FollowupRequest, error) {
	if d == nil || ctx == nil || sourceTask <= 0 || requester == "" || len(requester) > 128 {
		return nil, ErrRemediationFollowupInput
	}
	rows, err := d.QueryContext(ctx, `SELECT request_key FROM remediation_followup_execution_requests
		WHERE source_task=$1 AND requester=$2 ORDER BY id DESC LIMIT 1025`, sourceTask, requester)
	if err != nil {
		return nil, err
	}
	var keys []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			rows.Close()
			return nil, err
		}
		keys = append(keys, key)
	}
	err = rows.Err()
	rows.Close()
	if err != nil || len(keys) > 1024 {
		return nil, ErrRemediationFollowupInput
	}
	out := make([]FollowupRequest, 0, len(keys))
	for _, key := range keys {
		request, err := readFollowupRequest(ctx, d.DB, sourceTask, requester, key)
		if err != nil {
			return nil, err
		}
		out = append(out, request)
	}
	return out, nil
}

// RemediationFollowupRequestByID is for the private preparation service. The
// caller still has to authorize the source task and check its immutable input.
func (d *DB) RemediationFollowupRequestByID(ctx context.Context, id int64) (FollowupRequest, error) {
	if d == nil || ctx == nil || id <= 0 {
		return FollowupRequest{}, ErrRemediationFollowupInput
	}
	var task int64
	var requester, key string
	if err := d.QueryRowContext(ctx, `SELECT source_task,requester,request_key
		FROM remediation_followup_execution_requests WHERE id=$1`, id).Scan(&task, &requester, &key); err != nil {
		return FollowupRequest{}, err
	}
	return readFollowupRequest(ctx, d.DB, task, requester, key)
}

// PlanRemediationFollowup stores the exact approved scope budget, then enters approval wait.
// It never grants transmission authority; the subsequent decision and fresh E② lease are separate.
func (d *DB) PlanRemediationFollowup(ctx context.Context, requestID int64, plan FollowupPlan) error {
	if d == nil || ctx == nil || requestID <= 0 || !followupDigestPattern.MatchString(plan.Digest) ||
		!followupDigestPattern.MatchString(plan.ScopeDigest) || plan.RequestTimeoutMS != 10000 ||
		plan.MaxRequests < 10 || plan.MaxRequests > 80 || plan.MaxRequests%10 != 0 || !plan.ExpiresAt.After(time.Now()) {
		return ErrRemediationFollowupInput
	}
	tx, err := d.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var state string
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT e.state FROM remediation_followup_execution_requests q
		JOIN LATERAL (SELECT state FROM remediation_followup_execution_events WHERE request_id=q.id ORDER BY step DESC LIMIT 1) e ON true
		WHERE q.id=$1 FOR UPDATE OF q`, requestID).Scan(&state); err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM remediation_followup_execution_items WHERE request_id=$1`, requestID).Scan(&count); err != nil {
		return err
	}
	if state != "requested" || plan.MaxRequests != count*followup.MaxRequestsPerItem {
		return ErrRemediationFollowupConflict
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO remediation_followup_execution_plans
		(request_id,plan_digest,scope_digest,max_requests,request_timeout_ms,expires_at)
		VALUES($1,$2,$3,$4,$5,$6)`, requestID, plan.Digest, plan.ScopeDigest,
		plan.MaxRequests, plan.RequestTimeoutMS, plan.ExpiresAt); err != nil {
		return err
	}
	for step, state := range []string{"planned", "awaiting_approval"} {
		if _, err := tx.ExecContext(ctx, `INSERT INTO remediation_followup_execution_events
			(request_id,step,state,reason,plan_digest) VALUES($1,$2,$3,$3,$4)`,
			requestID, step+2, state, plan.Digest); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// AppendRemediationFollowupEvent adds one lifecycle decision. The DB trigger enforces
// the transition and plan binding; callers must recheck approval and target state before send.
func (d *DB) AppendRemediationFollowupEvent(ctx context.Context, requestID int64, state, reason, approvalRef string, executionTask int64, runRef string) error {
	if d == nil || ctx == nil || requestID <= 0 || !followupReasonPattern.MatchString(reason) ||
		(state != "approved" && state != "rejected" && state != "running" && state != "failed" && state != "cancelled" && state != "expired") ||
		len(approvalRef) > 128 || len(runRef) > 128 || executionTask < 0 {
		return ErrRemediationFollowupInput
	}
	tx, err := d.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var step int
	var planDigest sql.NullString
	var previousApproval, previousRun string
	var previousTask sql.NullInt64
	err = tx.QueryRowContext(ctx, `SELECT e.step,e.plan_digest,e.approval_ref,e.execution_task,e.run_ref
		FROM remediation_followup_execution_requests q
		JOIN LATERAL (SELECT * FROM remediation_followup_execution_events WHERE request_id=q.id ORDER BY step DESC LIMIT 1) e ON true
		WHERE q.id=$1 FOR UPDATE OF q`, requestID).
		Scan(&step, &planDigest, &previousApproval, &previousTask, &previousRun)
	if err != nil {
		return err
	}
	if state != "approved" && state != "running" {
		approvalRef = previousApproval
	}
	if state != "running" {
		executionTask, runRef = 0, previousRun
		if previousTask.Valid {
			executionTask = previousTask.Int64
		}
	}
	var task any
	if executionTask > 0 {
		task = executionTask
	}
	var digest any
	if planDigest.Valid {
		digest = planDigest.String
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO remediation_followup_execution_events
		(request_id,step,state,reason,plan_digest,approval_ref,execution_task,run_ref)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8)`, requestID, step+1, state, reason, digest, approvalRef, task, runRef)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// CompleteRemediationFollowup atomically stores all item verdicts and the terminal event.
// The caller must derive evidence and audit references from the new E② run, never user JSON.
func (d *DB) CompleteRemediationFollowup(ctx context.Context, requestID int64, results []FollowupResult) error {
	if d == nil || ctx == nil || requestID <= 0 || len(results) == 0 || len(results) > followup.MaxItemsPerRun {
		return ErrRemediationFollowupInput
	}
	for i, result := range results {
		if result.Position != i+1 || result.RuleVersion != followup.Version || !followupDigestPattern.MatchString(result.EvidenceDigest) ||
			!followupReasonPattern.MatchString(result.Reason) || len(result.AuditRefs) > 80 {
			return ErrRemediationFollowupInput
		}
		switch result.Outcome {
		case followup.Fixed:
			if result.Reason != followup.ReasonCrossReadDenied || len(result.AuditRefs) == 0 {
				return ErrRemediationFollowupInput
			}
		case followup.Reproduced:
			if !slices.Contains(followup.ReproducedReasons, result.Reason) || len(result.AuditRefs) == 0 {
				return ErrRemediationFollowupInput
			}
		case followup.Inconclusive:
			valid := false
			for _, reason := range followup.InconclusiveReasons {
				valid = valid || result.Reason == reason
			}
			if !valid {
				return ErrRemediationFollowupInput
			}
		default:
			return ErrRemediationFollowupInput
		}
		seen := map[string]bool{}
		for _, ref := range result.AuditRefs {
			key := ref.CallRef + "\x00" + ref.AttemptRef
			if !followupAuditRefPattern.MatchString(ref.CallRef) || !followupAuditRefPattern.MatchString(ref.AttemptRef) || seen[key] {
				return ErrRemediationFollowupInput
			}
			seen[key] = true
		}
	}
	tx, err := d.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var step, count int
	var state, approval, run string
	var planDigest sql.NullString
	var executionTask sql.NullInt64
	err = tx.QueryRowContext(ctx, `SELECT e.step,e.state,e.plan_digest,e.approval_ref,e.execution_task,e.run_ref,
		(SELECT count(*) FROM remediation_followup_execution_items WHERE request_id=q.id)
		FROM remediation_followup_execution_requests q
		JOIN LATERAL (SELECT * FROM remediation_followup_execution_events WHERE request_id=q.id ORDER BY step DESC LIMIT 1) e ON true
		WHERE q.id=$1 FOR UPDATE OF q`, requestID).
		Scan(&step, &state, &planDigest, &approval, &executionTask, &run, &count)
	if err != nil {
		return err
	}
	if state != "running" || !planDigest.Valid || !executionTask.Valid || count != len(results) {
		return ErrRemediationFollowupConflict
	}
	for _, result := range results {
		refs, err := json.Marshal(result.AuditRefs)
		if err != nil {
			return ErrRemediationFollowupInput
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO remediation_followup_execution_results
			(request_id,position,outcome,reason,rule_version,evidence_digest,audit_refs)
			VALUES($1,$2,$3,$4,$5,$6,$7::jsonb)`, requestID, result.Position, result.Outcome,
			result.Reason, result.RuleVersion, result.EvidenceDigest, string(refs)); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO remediation_followup_execution_events
		(request_id,step,state,reason,plan_digest,approval_ref,execution_task,run_ref)
		VALUES($1,$2,'completed','completed',$3,$4,$5,$6)`, requestID, step+1, planDigest.String, approval, executionTask.Int64, run)
	if err != nil {
		return err
	}
	return tx.Commit()
}
