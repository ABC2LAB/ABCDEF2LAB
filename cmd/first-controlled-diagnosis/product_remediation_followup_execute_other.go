//go:build !linux

package main

import (
	"context"
	"database/sql"
)

// Product E② follow-up execution requires the Linux Host and sandbox.
// Non-Linux builds preserve the API shape without granting transmission.
func (*urlPreparationRuntime) scheduleRemediationFollowup(context.Context, string, string) (string, error) {
	return "", errPreparation
}

func (*urlPreparationRuntime) cancelRemediationFollowup(context.Context, string, string) (string, error) {
	return "", errPreparation
}

func (*urlPreparationRuntime) recoverRemediationFollowups(ctx context.Context, pool *sql.DB) error {
	if ctx == nil || pool == nil {
		return errPreparation
	}
	var running bool
	err := pool.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM remediation_followup_execution_requests q
		JOIN LATERAL (SELECT state FROM remediation_followup_execution_events
			WHERE request_id=q.id ORDER BY step DESC LIMIT 1) e ON true
		WHERE e.state='running')`).Scan(&running)
	if err != nil || running {
		// A Linux Host must resolve an interrupted run before this service starts.
		return errPreparation
	}
	return nil
}
