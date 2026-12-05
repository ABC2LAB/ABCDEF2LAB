package server

import (
	"context"
	"database/sql"
	"regexp"
	"strconv"
	"strings"
)

// 이행점검 입력의 후보 항목(작업 16). 최초 회차는 E③를 돌리지 않으므로 표식 확정은 사용자가 고른 후속 검토에서만 나오고, 그 확정은
// 원본 보고서의 후보 항목(candidate-N)에 투영된다(계약 selected-access-review §6). 이행점검은 그 항목을 받아 후속 검토 task의 제품
// 판정 하나로 잇는다. 고르는 규칙은 DB 함수 remediation_followup_access_review_verdict 하나다(항목 추가 트리거와 같은 판정).

// FollowupCandidateEntryPrefix는 원본 보고서 후보 항목 ID의 앞부분이다.
const FollowupCandidateEntryPrefix = "candidate-"

// followupReviewJob은 후속 검토 실행의 job 참조 모양이다(준비 서비스 executeAccessReview가 "e3-review-<요청>-<원본 digest 16자>"로 만든다).
var followupReviewJob = regexp.MustCompile(`^e3-review-[1-9][0-9]{0,18}-[0-9a-f]{16}$`)

// FollowupAccessReviewVerdict는 후보 항목이 가리키는 후속 검토의 제품 확정 판정 위치다. 값·객체 ID·자격은 없다.
type FollowupAccessReviewVerdict struct {
	ReviewTask int64
	VerdictID  int64
	JobID      string
}

type followupRowQueryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// FollowupCandidateEntryID는 후보 항목 ID에서 후보 노드 ID를 읽는다(정준 십진수만).
func FollowupCandidateEntryID(entry string) (int64, bool) {
	value, ok := strings.CutPrefix(entry, FollowupCandidateEntryPrefix)
	n, err := strconv.ParseInt(value, 10, 64)
	return n, ok && err == nil && n > 0 && strconv.FormatInt(n, 10) == value
}

// ResolveFollowupAccessReviewVerdict는 원래 task의 후보 하나를 그 후속 검토 task의 제품 확정 판정으로 잇는다. 이을 수 없으면
// ErrFollowupProductVerdictUnavailable이다. 판정 행의 진위·봉인·결속은 호출자가 ReadFollowupProductVerdict로 따로 본다 — 여기서
// 돌려주는 job은 실행 결속(run_ref)에서 읽은 값이라 판정 행 결속과 독립적으로 대조된다.
func ResolveFollowupAccessReviewVerdict(ctx context.Context, q followupRowQueryer, sourceTask, candidateID int64) (FollowupAccessReviewVerdict, error) {
	var out FollowupAccessReviewVerdict
	if ctx == nil || q == nil || sourceTask <= 0 || candidateID <= 0 {
		return out, ErrFollowupProductVerdictUnavailable
	}
	var verdictID, reviewTask sql.NullInt64
	var runRef sql.NullString
	err := q.QueryRowContext(ctx, `SELECT v.id,i.task_id,i.execution_ref
		FROM (SELECT remediation_followup_access_review_verdict($1,$2) AS id) v
		LEFT JOIN e3_verdict_issuances i ON i.verdict_id=v.id`, sourceTask, candidateID).Scan(&verdictID, &reviewTask, &runRef)
	if err != nil {
		// 저장소 장애는 '이을 수 없음'과 섞지 않는다(호출자가 서비스 장애로 처리).
		return out, err
	}
	if !verdictID.Valid || !reviewTask.Valid || reviewTask.Int64 <= 0 || !runRef.Valid {
		return out, ErrFollowupProductVerdictUnavailable
	}
	job, ok := strings.CutPrefix(runRef.String, "run-")
	if !ok || !followupReviewJob.MatchString(job) {
		return out, ErrFollowupProductVerdictUnavailable
	}
	return FollowupAccessReviewVerdict{ReviewTask: reviewTask.Int64, VerdictID: verdictID.Int64, JobID: job}, nil
}
