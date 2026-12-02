package server

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/report"
)

var ErrRemediationFollowupSources = errors.New("remediation followup sources unavailable")

// ReadRemediationFollowupSources applies the same completed-run, frozen-policy
// and E③ integrity checks as the saved report. The preparation service calls
// it with product_runtime; the management API receives only entry IDs and no
// report rows, credentials, request paths or authority to send to the target.
func ReadRemediationFollowupSources(ctx context.Context, pool *sql.DB, taskID int64, jobID string,
	endpoint diagnosisprep.Endpoint) (diagnosisprep.ProductFollowupSources, error) {
	var out diagnosisprep.ProductFollowupSources
	if ctx == nil || pool == nil || taskID <= 0 || jobID == "" || endpoint == nil {
		return out, ErrRemediationFollowupSources
	}
	ctx = WithDiagnosticProductReport(ctx, strconv.FormatInt(taskID, 10), jobID, endpoint)
	data, err := loadDiagnosticReportWithCaptures(ctx, &db.DB{DB: pool}, taskID, time.Now(), false)
	if err != nil {
		return out, errors.Join(ErrRemediationFollowupSources, err)
	}
	out.TaskID = strconv.FormatInt(taskID, 10)
	out.ConfirmedEntries = make([]string, 0, len(data.ProductConfirmed))
	if data.Run == nil || data.Run.State != report.DiagnosticRunCompleted {
		return out, nil
	}
	out.RunCompleted = true
	for _, row := range data.ProductConfirmed {
		out.ConfirmedEntries = append(out.ConfirmedEntries, "product-verdict-"+row.VerdictID)
	}
	if !diagnosisprep.ValidProductFollowupSources(out) {
		return diagnosisprep.ProductFollowupSources{}, ErrRemediationFollowupSources
	}
	return out, nil
}
