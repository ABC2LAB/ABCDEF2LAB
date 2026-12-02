package server

import (
	"context"
	"database/sql"
	"errors"
	"log"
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
	// 사용자가 고른 후속 검토가 확정해 후보 항목에 투영된 판정(작업 16). 보고서 투영만 믿지 않고 항목 추가 트리거와 같은 DB 함수로
	// 그 후속 검토의 제품 확정 판정 하나에 이어지는 항목만 싣는다. 실제 재현 가능 여부(표식 쓰기 기록 등)는 계획이 다시 본다.
	candidates := 0
	for _, e := range data.Entries {
		if e.Kind != "candidate" || e.Verification != report.AccessReviewVerification || e.Outcome != "confirmed" || e.SourceLoadFailed || e.Stale {
			continue
		}
		candidateID, ok := FollowupCandidateEntryID(e.ID)
		if !ok {
			continue
		}
		if _, err := ResolveFollowupAccessReviewVerdict(ctx, pool, taskID, candidateID); err != nil {
			if errors.Is(err, ErrFollowupProductVerdictUnavailable) {
				continue
			}
			return diagnosisprep.ProductFollowupSources{}, errors.Join(ErrRemediationFollowupSources, err)
		}
		if candidates == diagnosisprep.MaxProductFollowupCandidateEntries {
			log.Printf(logT("[remediation-followup] 작업 %d 후속 검토 확정 후보가 상한 %d개를 넘어 나머지는 이행점검 원본 목록에서 뺌"), taskID,
				diagnosisprep.MaxProductFollowupCandidateEntries)
			break
		}
		candidates++
		out.ConfirmedEntries = append(out.ConfirmedEntries, e.ID)
	}
	if !diagnosisprep.ValidProductFollowupSources(out) {
		return diagnosisprep.ProductFollowupSources{}, ErrRemediationFollowupSources
	}
	return out, nil
}
