package server

import (
	"context"
	"database/sql"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// 후속 검토 지도(계약 product-access-map §2.5, 작업 16). 최초 회차는 E③를 돌리지 않으므로 수평 판정은 사용자가 고른 후속 검토
// 회차(별도 task·별도 job)에만 있다. 원래 작업 지도는 그 회차들의 지도를 후보마다 하나씩 같이 보인다. 지도 하나하나는 기존
// readProductAccessMap 투영 그대로다(축은 그 후속 회차 동결본에서만, 진위 확인 같음). 새 표·새 판정·대상 송신이 없다.

const (
	productAccessMapFollowupsFormat = "jindo.workbench-product-access-map-followups/v1"
	// productAccessMapMaxFollowups는 한 응답에 싣는 후속 회차 지도 수 상한이다. 지도 하나마다 준비 서비스 IPC 한 번과 읽기
	// transaction 하나가 들므로 조회 제한 시간 안에 끝나는 수로 둔다. 넘으면 앞쪽(후보 ID 오름차순)만 싣고 truncated다.
	productAccessMapMaxFollowups = 16
)

type productAccessMapFollowup struct {
	CandidateRef   string                    `json:"candidate_ref"`
	FollowupTaskID string                    `json:"followup_task_id"`
	RequestedAt    string                    `json:"requested_at"`
	Map            *productAccessMapEnvelope `json:"map"`
	Error          *string                   `json:"error"`
}

type productAccessMapFollowupsEnvelope struct {
	Format    string                     `json:"format"`
	TaskID    string                     `json:"task_id"`
	Followups []productAccessMapFollowup `json:"followups"`
	Truncated bool                       `json:"truncated"`
}

// productAccessMapFollowupsSQL은 원래 작업 후보마다 현재 판정 근거 시도(대상을 실제로 다시 본 마지막 후속 검토 — 보고서 현재 판정과
// 같은 DB 함수 diagnostic_candidate_access_review_decisive)가 객체 수준(bola)이면 그 회차 하나를 고른다. 관찰 없이 끝났거나 진행 중인
// 뒤 시도는 지도를 바꾸지 않고, 결정 시도가 없는 후보와 기능 수준(bfla) 비교는 수평 지도에 없다.
const productAccessMapFollowupsSQL = `SELECT c.candidate_id, x.followup_task_id, x.run_ref, q.requested_at
	FROM (SELECT DISTINCT candidate_id FROM diagnostic_candidate_verification_requests WHERE task_id=$1 AND method='e3/v1' ORDER BY candidate_id) c
	JOIN diagnostic_candidate_verification_requests q ON q.id=diagnostic_candidate_access_review_decisive($1, c.candidate_id, NULL)
	JOIN diagnostic_candidate_access_review_executions x ON x.request_id=q.id AND x.access_class='bola'
	ORDER BY c.candidate_id
	LIMIT $2`

type productAccessMapFollowupRow struct {
	candidate, task int64
	job             string
	requestedAt     time.Time
}

// readProductAccessMapFollowups는 원래 작업 승인을 통과한 뒤에만 부른다. 후속 회차 하나의 지도 실패는 그 항목의 오류 코드로만
// 남기고 다른 회차 지도를 막지 않는다. 목록 자체를 읽지 못하면 전체가 실패다.
func readProductAccessMapFollowups(ctx context.Context, pool *sql.DB, taskID int64,
	reader func(jobID string) productVerdictContextReader) (productAccessMapFollowupsEnvelope, int, string) {
	out := productAccessMapFollowupsEnvelope{Format: productAccessMapFollowupsFormat, TaskID: strconv.FormatInt(taskID, 10),
		Followups: []productAccessMapFollowup{}}
	if ctx == nil || pool == nil || taskID <= 0 || reader == nil {
		_, status, code := productAccessMapFail("followups-input", http.StatusBadRequest, productAccessMapInvalidRequest)
		return out, status, code
	}
	rows, err := pool.QueryContext(ctx, productAccessMapFollowupsSQL, taskID, productAccessMapMaxFollowups+1)
	if err != nil {
		_, status, code := productAccessMapFail("followups-list", http.StatusServiceUnavailable, productAccessMapUnavailable)
		return out, status, code
	}
	var found []productAccessMapFollowupRow
	for rows.Next() {
		var row productAccessMapFollowupRow
		var runRef string
		if err := rows.Scan(&row.candidate, &row.task, &runRef, &row.requestedAt); err != nil {
			rows.Close()
			_, status, code := productAccessMapFail("followups-scan", http.StatusServiceUnavailable, productAccessMapUnavailable)
			return out, status, code
		}
		job, ok := strings.CutPrefix(runRef, "run-")
		if row.candidate <= 0 || row.task <= 0 {
			rows.Close()
			_, status, code := productAccessMapFail("followups-binding", http.StatusUnprocessableEntity, productAccessMapIntegrityFailed)
			return out, status, code
		}
		if ok && followupReviewJob.MatchString(job) {
			row.job = job
		}
		found = append(found, row)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		_, status, code := productAccessMapFail("followups-rows", http.StatusServiceUnavailable, productAccessMapUnavailable)
		return out, status, code
	}
	if len(found) > productAccessMapMaxFollowups {
		found, out.Truncated = found[:productAccessMapMaxFollowups], true
	}
	for _, row := range found {
		item := productAccessMapFollowup{CandidateRef: FollowupCandidateEntryPrefix + strconv.FormatInt(row.candidate, 10),
			FollowupTaskID: strconv.FormatInt(row.task, 10), RequestedAt: row.requestedAt.UTC().Format(time.RFC3339Nano)}
		if row.job == "" {
			code := productAccessMapIntegrityFailed
			item.Error = &code
			out.Followups = append(out.Followups, item)
			continue
		}
		env, status, code := readProductAccessMap(ctx, pool, row.task, row.job, reader(row.job))
		if status == http.StatusOK {
			item.Map = &env
		} else {
			item.Error = &code
		}
		out.Followups = append(out.Followups, item)
	}
	return out, http.StatusOK, ""
}
