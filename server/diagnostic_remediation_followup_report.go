package server

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strconv"
	"strings"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/followup"
	"github.com/Autumn-27/artex/report"
)

var followupReportDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

// A stored execution cannot keep claiming a current fix when its original
// E③ product issuance no longer passes the report's trusted projection.
func reconcileRemediationFollowupProductVerdicts(out *report.DiagnosticReport) {
	if out == nil || len(out.RemediationFollowups) == 0 {
		return
	}
	confirmed := make(map[string]bool, len(out.ProductConfirmed))
	for _, verdict := range out.ProductConfirmed {
		confirmed["product-verdict-"+verdict.VerdictID] = true
	}
	// 후속 검토가 확정해 후보 항목에 투영된 판정도 원본이다(작업 16). 지금 투영이 확정이 아니면(뒤 시도·원본 변경) 같은 규칙으로 낡음이다.
	for _, e := range out.Entries {
		if e.Kind == "candidate" && e.Verification == report.AccessReviewVerification && e.Outcome == "confirmed" && !e.SourceLoadFailed && !e.Stale {
			confirmed[e.ID] = true
		}
	}
	for i := range out.RemediationFollowups {
		row := &out.RemediationFollowups[i]
		id, ok := strings.CutPrefix(row.EntryID, "product-verdict-")
		if !ok {
			id, ok = strings.CutPrefix(row.EntryID, FollowupCandidateEntryPrefix)
		}
		parsed, err := strconv.ParseInt(id, 10, 64)
		if !ok || err != nil || parsed <= 0 || !confirmed[row.EntryID] {
			row.Stale, row.Outcome, row.Reason = true, "", "original_verdict_unverified"
		}
	}
}

// The report is a projection over immutable executions. The original E③
// confirmation and the saved diagnostic run remain untouched.
func readDiagnosticRemediationFollowups(ctx context.Context, tx *sql.Tx, taskID int64, out *report.DiagnosticReport) error {
	if ctx == nil || tx == nil || taskID <= 0 || out == nil {
		return report.ErrExportBlocked
	}
	rows, err := tx.QueryContext(ctx, `SELECT i.entry_id,i.record_id,i.original_digest,q.id,
		e.state,e.reason,e.plan_digest,p.plan_digest,r.outcome,r.reason,r.rule_version,r.evidence_digest,
		jsonb_array_length(r.audit_refs)
		FROM remediation_followup_execution_requests q
		JOIN remediation_followup_execution_items i ON i.request_id=q.id
		JOIN LATERAL (SELECT * FROM remediation_followup_execution_events WHERE request_id=q.id ORDER BY step DESC LIMIT 1) e ON true
		LEFT JOIN remediation_followup_execution_plans p ON p.request_id=q.id
		LEFT JOIN remediation_followup_execution_results r ON r.request_id=q.id AND r.position=i.position
		WHERE q.source_task=$1 ORDER BY i.entry_id,q.id DESC LIMIT 4097`, taskID)
	if err != nil {
		return err
	}
	type item struct {
		entry                                                                   string
		record                                                                  int64
		digest                                                                  string
		request                                                                 int64
		state, reason                                                           string
		eventDigest, planDigest, resultOutcome, resultReason, version, evidence sql.NullString
		auditCount                                                              sql.NullInt64
	}
	var items []item
	for rows.Next() {
		var p item
		if err := rows.Scan(&p.entry, &p.record, &p.digest, &p.request, &p.state, &p.reason,
			&p.eventDigest, &p.planDigest, &p.resultOutcome, &p.resultReason, &p.version, &p.evidence, &p.auditCount); err != nil {
			rows.Close()
			return err
		}
		items = append(items, p)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if len(items) > 4096 {
		return report.ErrExportBlocked
	}
	index := map[string]int{}
	for _, p := range items {
		if !followupReportDigest.MatchString(p.digest) || p.record <= 0 || p.request <= 0 || p.reason == "" ||
			p.eventDigest.Valid && (!p.planDigest.Valid || p.eventDigest.String != p.planDigest.String) {
			return report.ErrExportBlocked
		}
		if p.state == "completed" {
			if !p.resultOutcome.Valid || !p.resultReason.Valid || !p.version.Valid || !p.evidence.Valid ||
				p.version.String != followup.Version || !followupReportDigest.MatchString(p.evidence.String) ||
				((p.resultOutcome.String == followup.Fixed || p.resultOutcome.String == followup.Reproduced) && (!p.auditCount.Valid || p.auditCount.Int64 < 1)) {
				return report.ErrExportBlocked
			}
		} else if p.resultOutcome.Valid {
			return report.ErrExportBlocked
		}
		if n, exists := index[p.entry]; exists {
			if p.state == "completed" && out.RemediationFollowups[n].PreviousOutcome == "" {
				out.RemediationFollowups[n].PreviousOutcome = p.resultOutcome.String
			}
			continue
		}
		if len(out.RemediationFollowups) >= report.MaxFindings {
			return report.ErrExportBlocked
		}
		row := report.DiagnosticRemediationFollowup{EntryID: p.entry, RequestID: p.request, State: p.state, Reason: p.reason}
		if p.state == "completed" {
			row.Outcome, row.Reason = p.resultOutcome.String, p.resultReason.String
		}
		record, err := db.GetDiagnosticRemediationRecord(ctx, tx, taskID, p.entry)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if record == nil || record.Stale || record.ID != p.record || record.Bundle.InputDigest != p.digest {
			row.Stale = true
			row.Outcome = ""
			row.Reason = "original_changed"
		}
		index[p.entry] = len(out.RemediationFollowups)
		out.RemediationFollowups = append(out.RemediationFollowups, row)
	}
	return nil
}
