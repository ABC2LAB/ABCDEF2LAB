package server

import (
	"context"
	"database/sql"
	"errors"
	"strconv"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/report"
)

// 보고서 D4(계약 selected-access-review §6): 사용자가 고른 접근통제 후속 검토(e3/v1)를 원본 후보 항목 하나에 투영한다. 후속 실행이
// 실제로 비교한 분류·적용 정책은 실행 결속 행에서 읽고, 완료 판정은 그 항목의 현재 판정이 된다(최초 판정은 InitialVerdict로 따로
// 남긴다). 같은 발견은 원본 보고서의 이 항목 하나로만 세고, 후속 task의 보고서는 원본을 가리키는 안내만 더한다.

// projectAccessReview는 e3/v1 선택 이력 하나를 원본 후보 항목에 투영한다. 실행 결속이 없으면(대기·시작 전 종료) 분류는 후보 표기
// 그대로이고 판정도 바꾸지 않는다.
func projectAccessReview(ctx context.Context, tx *sql.Tx, requestRef, state, verdict, reason string, assessment report.CandidateAssessment,
	entry *report.DiagnosticEntry, latest *report.DiagnosticLatestVerification) error {
	requestID, err := strconv.ParseInt(requestRef, 10, 64)
	if err != nil || requestID <= 0 || entry.Access == nil {
		return ErrAccessReview
	}
	var followup int64
	var class, choice, origin, statedBy sql.NullString
	var direct, readOnly, reused sql.NullBool
	var statedAt sql.NullTime
	var direction accessReviewDirectionColumns
	err = tx.QueryRowContext(ctx, `SELECT followup_task_id,access_class,direct_object_reference,policy_choice,policy_read_only,policy_reused,policy_origin,policy_stated_by,policy_stated_at,
x.read_direction,x.owner_account_label,x.cross_account_label,`+accessReviewRolesSwappedSQL+`
FROM diagnostic_candidate_access_review_executions x WHERE x.request_id=$1`, requestID).Scan(&followup, &class, &direct, &choice, &readOnly, &reused, &origin, &statedBy, &statedAt,
		&direction.direction, &direction.owner, &direction.cross, &direction.swapped)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if state == "running" || state == "completed" {
			return ErrAccessReview
		}
		return nil
	case err != nil:
		return err
	}
	if !class.Valid && (direct.Valid || choice.Valid || readOnly.Valid || reused.Valid || origin.Valid || statedBy.Valid || statedAt.Valid) ||
		class.Valid && (!direct.Valid || !choice.Valid || !readOnly.Valid || !reused.Valid || !origin.Valid || !statedBy.Valid || !statedAt.Valid) {
		return ErrAccessReview
	}
	if !direction.consistent() {
		return ErrAccessReview
	}
	review := &report.DiagnosticAccessReview{FollowupTaskID: followup}
	if class.Valid {
		review.Recorded = true
		review.PolicyChoice, review.PolicyOrigin, review.PolicyStatedBy = choice.String, origin.String, statedBy.String
		review.PolicyReadOnly, review.PolicyReused, review.PolicyStatedAt = readOnly.Bool, reused.Bool, statedAt.Time.UTC()
		direction.apply(review)
		entry.Access = &report.DiagnosticAccessClass{Class: class.String, DirectObjectReference: direct.Bool, Source: report.AccessClassFromProgram}
	}
	entry.AccessReview = review
	if state != "completed" || verdict == "" {
		return nil
	}
	latest.InitialVerdict, latest.InitialReason = assessment.Status, assessment.Reason
	entry.AssessmentStatus, entry.AssessmentReason = verdict, reason
	switch verdict {
	case "confirmed":
		// E③ 판정 행은 finding 등급이 없어 위험도는 미평가로 둔다(계약 diagnostic-candidate-severity). 모델 예상 등급을 확정 등급으로 쓰지 않는다.
		entry.Outcome, entry.Verification = "confirmed", report.AccessReviewVerification
		entry.Severity, entry.SeveritySource, entry.SeverityRationale = "미평가", "", ""
	case "negative":
		entry.Outcome = "negative"
	case "insufficient":
		entry.Outcome = "review"
	default:
		return ErrAccessReview
	}
	return nil
}

// loadAccessReviewFollowupOrigin은 이 작업이 어느 원본 후보의 후속 검토 작업인지다(아니면 nil).
func loadAccessReviewFollowupOrigin(ctx context.Context, tx *sql.Tx, taskID int64) (*report.DiagnosticFollowupOrigin, error) {
	var origin report.DiagnosticFollowupOrigin
	err := tx.QueryRowContext(ctx, `SELECT q.task_id,q.candidate_id FROM diagnostic_candidate_access_review_executions x
JOIN diagnostic_candidate_verification_requests q ON q.id=x.request_id WHERE x.followup_task_id=$1`, taskID).Scan(&origin.TaskID, &origin.CandidateID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &origin, nil
}

// accessReviewDirectionColumns는 실행 결속 행의 비교 방향 칸이다(결정안 §1). 셋이 같이 있거나 같이 없다(저장소 CHECK와 같다).
type accessReviewDirectionColumns struct {
	direction, owner, cross sql.NullString
	// swapped는 accessReviewRolesSwappedSQL 값이다(그 실행의 판정이 역할을 바꿈).
	swapped bool
}

// consistent는 방향 세 칸이 같이 있거나 같이 없고, 역할을 바꾼 판정은 방향 기록이 있는 실행에만 있는지다.
func (c accessReviewDirectionColumns) consistent() bool {
	return c.direction.Valid == c.owner.Valid && c.owner.Valid == c.cross.Valid && (!c.swapped || c.direction.Valid)
}

// labels는 실제로 비교한 소유·교차 라벨이다. 역할을 바꿨으면 실행 행 라벨을 뒤집는다.
func (c accessReviewDirectionColumns) labels() (owner, cross string) {
	if c.swapped {
		return c.cross.String, c.owner.String
	}
	return c.owner.String, c.cross.String
}

func (c accessReviewDirectionColumns) apply(r *report.DiagnosticAccessReview) {
	r.ReadDirection, r.RolesSwapped = c.direction.String, c.swapped
	r.OwnerAccountLabel, r.CrossAccountLabel = c.labels()
}

// candidateAccessDirectionView는 객체 수준 후속 검토가 비교한 계정 방향이다(보고서 '비교한 계정 방향'과 같은 값).
type candidateAccessDirectionView struct {
	Direction         string `json:"direction"`
	OwnerAccountLabel string `json:"owner_account_label"`
	CrossAccountLabel string `json:"cross_account_label"`
	// RolesSwapped는 대상 응답의 소유자 칸을 보고 역할을 바꿨을 때만 있다(라벨은 바꾼 뒤 짝).
	RolesSwapped bool `json:"roles_swapped,omitempty"`
}

// candidateAccessClassView는 작업대 선택 검증 칸의 분류다(보고서 항목에 보이는 분류와 같은 값, report.AccessClassShown). 현재 판정
// 근거 시도의 오라클 사유에 인증 없이 열림 사유가 있으면 Class는 결속 분류(bola)가 아니라 anonymous_open이다. ReadDirection은
// 프로그램 출처 객체 수준 결속에 방향 기록이 있을 때만 있다(보이는 분류가 anonymous_open이어도 비교한 방향은 그대로 보인다).
type candidateAccessClassView struct {
	Class                 string                        `json:"class"`
	DirectObjectReference bool                          `json:"direct_object_reference"`
	Source                string                        `json:"source"`
	ReadDirection         *candidateAccessDirectionView `json:"read_direction,omitempty"`
}

// candidateAccessClass는 보고서와 같은 규칙으로 후보의 분류를 정한다: 현재 판정 근거 시도(결정 시도, 없으면 가장 최근 선택 이력)가
// e3/v1이고 그 후속 실행이 적용 분류를 남겼으면 그 분류(프로그램이 실제로 비교한 종류), 아니면 최초 후보 표기다. 접근통제 후보가
// 아니면 nil이다.
func candidateAccessClass(ctx context.Context, tx *sql.Tx, taskID int64, c db.DiagnosticCandidate) (*candidateAccessClassView, error) {
	derived := accessClassOfCandidate(c)
	if derived == nil {
		return nil, nil
	}
	view := &candidateAccessClassView{Class: derived.Class, DirectObjectReference: derived.DirectObjectReference, Source: derived.Source}
	var method string
	var followup sql.NullInt64
	var class, choice, origin, statedBy sql.NullString
	var direct, readOnly, reused sql.NullBool
	var statedAt sql.NullTime
	var direction accessReviewDirectionColumns
	var observed sql.NullBool
	var result []byte
	err := tx.QueryRowContext(ctx, `SELECT q.method,x.followup_task_id,x.access_class,x.direct_object_reference,x.policy_choice,
x.policy_read_only,x.policy_reused,x.policy_origin,x.policy_stated_by,x.policy_stated_at,x.read_direction,x.owner_account_label,x.cross_account_label,
`+accessReviewRolesSwappedSQL+`,e.e3_target_observed,e.e3_result
FROM diagnostic_candidate_verification_requests q
LEFT JOIN diagnostic_candidate_access_review_executions x ON x.request_id=q.id
LEFT JOIN LATERAL (SELECT v.e3_target_observed,v.e3_result FROM diagnostic_candidate_verification_events v
	WHERE v.request_id=q.id ORDER BY v.step DESC LIMIT 1) e ON true WHERE q.task_id=$1 AND q.candidate_id=$2
AND q.id=COALESCE(diagnostic_candidate_access_review_decisive($1,$2,NULL),
	(SELECT max(r.id) FROM diagnostic_candidate_verification_requests r WHERE r.task_id=$1 AND r.candidate_id=$2))`,
		taskID, c.ID).Scan(&method, &followup, &class, &direct, &choice, &readOnly, &reused, &origin, &statedBy, &statedAt,
		&direction.direction, &direction.owner, &direction.cross, &direction.swapped, &observed, &result)
	if errors.Is(err, sql.ErrNoRows) {
		return view, nil
	}
	if err != nil {
		return nil, err
	}
	if method == AccessReviewMethod && followup.Valid {
		if !class.Valid && (direct.Valid || choice.Valid || readOnly.Valid || reused.Valid || origin.Valid || statedBy.Valid || statedAt.Valid) {
			return nil, ErrAccessReview
		}
		if class.Valid && (!direct.Valid || !choice.Valid || !readOnly.Valid || !reused.Valid || !origin.Valid || !statedBy.Valid || !statedAt.Valid) {
			return nil, ErrAccessReview
		}
		selected := *derived
		if class.Valid {
			selected = report.DiagnosticAccessClass{Class: class.String, DirectObjectReference: direct.Bool, Source: report.AccessClassFromProgram}
		}
		review := report.DiagnosticAccessReview{FollowupTaskID: followup.Int64, Recorded: class.Valid,
			PolicyChoice: choice.String, PolicyReadOnly: readOnly.Bool, PolicyReused: reused.Bool, PolicyOrigin: origin.String,
			PolicyStatedBy: statedBy.String, PolicyStatedAt: statedAt.Time.UTC()}
		if !direction.consistent() {
			return nil, ErrAccessReview
		}
		direction.apply(&review)
		if !selected.Valid() || !review.Valid(selected) {
			return nil, ErrAccessReview
		}
		accessResult, err := readAccessReviewResult(observed, result)
		if err != nil {
			return nil, err
		}
		var reasons []string
		if accessResult != nil {
			reasons = accessResult.OracleReasons
		}
		shown := report.AccessClassShown(&selected, reasons)
		view.Class, view.DirectObjectReference, view.Source = shown.Class, shown.DirectObjectReference, shown.Source
		if review.ReadDirection != "" {
			view.ReadDirection = &candidateAccessDirectionView{Direction: review.ReadDirection,
				OwnerAccountLabel: review.OwnerAccountLabel, CrossAccountLabel: review.CrossAccountLabel, RolesSwapped: review.RolesSwapped}
		}
	} else if direction.direction.Valid || direction.owner.Valid || direction.cross.Valid || direction.swapped {
		return nil, ErrAccessReview
	}
	return view, nil
}

// 현재 판정 근거 시도(팀 결정 2026-12-02, 계약 selected-access-review §6). 대상을 실제로 다시 본 시도(결정 시도)만 현재 판정을
// 바꾼다. 최근 요청이 관찰 없이 끝났거나 아직 진행 중이면 그 앞의 결정 시도가 현재 판정이고 최근 요청은 따로 보인다. 고르는 규칙은
// DB 함수 diagnostic_candidate_access_review_decisive 하나다(자동 이행점검 입력·후속 검토 지도·분류 조회와 같음).

// accessReviewAttemptSQL은 e3/v1 요청 하나를 보고서 최근 요청과 같은 열로 읽는다.
const accessReviewAttemptSQL = `SELECT q.id,q.candidate_id,q.request_key,q.method,q.original_evidence_digest,q.original_evidence_version,q.original_run_ref,q.requested_at,e.step,e.process_state,e.verdict,e.reason,e.sources,e.sources_digest,e.rule_version,e.execution_ref,e.approval_ref,e.event_at,e.e3_target_observed,e.e3_result,p.plan,p.plan_digest,d.decision,d.plan_digest,x.followup_task_id,x.run_ref
FROM diagnostic_candidate_verification_requests q
JOIN LATERAL (SELECT * FROM diagnostic_candidate_verification_events WHERE request_id=q.id ORDER BY step DESC LIMIT 1) e ON true
LEFT JOIN diagnostic_candidate_verification_plans p ON p.request_id=q.id
LEFT JOIN diagnostic_candidate_verification_decisions d ON d.request_id=q.id
LEFT JOIN diagnostic_candidate_verification_executions x ON x.request_id=q.id AND x.plan_digest=p.plan_digest
WHERE q.id=$1 AND q.task_id=$2 AND q.candidate_id=$3 AND q.method='e3/v1'`

type accessReviewCurrent struct {
	row             candidateVerificationAttempt
	step            int
	binding         candidateVerificationBinding
	retry, previous *report.DiagnosticAccessAttempt
}

// accessReviewDecisive는 그 후보의 결정 시도 요청 ID다(before가 0보다 크면 그 요청보다 앞선 것). 없으면 0이다.
func accessReviewDecisive(ctx context.Context, q followupRowQueryer, taskID, candidateID, before int64) (int64, error) {
	bound := sql.NullInt64{Int64: before, Valid: before > 0}
	var id sql.NullInt64
	if err := q.QueryRowContext(ctx, `SELECT diagnostic_candidate_access_review_decisive($1,$2,$3)`, taskID, candidateID, bound).Scan(&id); err != nil {
		return 0, err
	}
	if id.Valid && id.Int64 <= 0 {
		return 0, ErrAccessReview
	}
	return id.Int64, nil
}

// currentAccessReviewAttempt는 e3/v1 최근 요청 latest(이미 검증됨)에서 현재 판정 근거 시도와 그 뒤 최근 시도·앞 결정 시도를 고른다.
// 결정 시도가 없으면 최근 요청 그대로다(지금까지와 같음).
func currentAccessReviewAttempt(ctx context.Context, tx *sql.Tx, taskID, candidateID int64, latest candidateVerificationAttempt, step int,
	binding candidateVerificationBinding, candidate db.DiagnosticCandidate, assessment report.CandidateAssessment) (accessReviewCurrent, error) {
	out := accessReviewCurrent{row: latest, step: step, binding: binding}
	latestID, err := strconv.ParseInt(latest.ID, 10, 64)
	if err != nil || latestID <= 0 {
		return out, ErrAccessReview
	}
	decisive, err := accessReviewDecisive(ctx, tx, taskID, candidateID, 0)
	if err != nil {
		return out, err
	}
	switch {
	case decisive > latestID, report.AccessDecisive(latest.Latest.State, latest.Latest.Reason, latest.Latest.AccessResult.report()) && decisive != latestID:
		return out, ErrAccessReview
	case decisive != 0 && decisive != latestID:
		if out.retry, err = accessReviewAttemptSummary(ctx, tx, latestID, latest); err != nil {
			return out, err
		}
		if out.row, out.step, out.binding, err = readAccessReviewAttempt(ctx, tx, taskID, candidateID, decisive, candidate, assessment); err != nil {
			return out, err
		}
	}
	if !report.AccessDecisive(out.row.Latest.State, out.row.Latest.Reason, out.row.Latest.AccessResult.report()) {
		return out, nil
	}
	currentID, err := strconv.ParseInt(out.row.ID, 10, 64)
	if err != nil {
		return out, ErrAccessReview
	}
	previous, err := accessReviewDecisive(ctx, tx, taskID, candidateID, currentID)
	if err != nil || previous == 0 {
		return out, err
	}
	if previous >= currentID {
		return out, ErrAccessReview
	}
	prevRow, _, _, err := readAccessReviewAttempt(ctx, tx, taskID, candidateID, previous, candidate, assessment)
	if err != nil {
		return out, err
	}
	out.previous, err = accessReviewAttemptSummary(ctx, tx, previous, prevRow)
	return out, err
}

func readAccessReviewAttempt(ctx context.Context, tx *sql.Tx, taskID, candidateID, requestID int64, candidate db.DiagnosticCandidate,
	assessment report.CandidateAssessment) (candidateVerificationAttempt, int, candidateVerificationBinding, error) {
	row, step, binding, err := scanCandidateVerificationAttempt(tx.QueryRowContext(ctx, accessReviewAttemptSQL, requestID, taskID, candidateID))
	if err != nil {
		return row, 0, binding, err
	}
	if validateCandidateVerificationAttempt(row, step, binding, candidate, assessment) != nil {
		return row, 0, binding, ErrAccessReview
	}
	return row, step, binding, nil
}

// accessReviewAttemptSummary는 현재 판정 근거가 아닌 시도 한 건 요약이다. 실행을 열었으면 그 후속 작업 번호를 붙인다.
func accessReviewAttemptSummary(ctx context.Context, tx *sql.Tx, requestID int64, row candidateVerificationAttempt) (*report.DiagnosticAccessAttempt, error) {
	summary := &report.DiagnosticAccessAttempt{State: row.Latest.State, Reason: row.Latest.Reason, RequestedAt: row.RequestedAt.UTC(),
		AccessResult: row.Latest.AccessResult.report()}
	if row.Latest.Verdict != nil {
		summary.Verdict = *row.Latest.Verdict
	}
	var followup int64
	err := tx.QueryRowContext(ctx, `SELECT followup_task_id FROM diagnostic_candidate_access_review_executions WHERE request_id=$1`, requestID).Scan(&followup)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return nil, err
	case followup <= 0:
		return nil, ErrAccessReview
	default:
		summary.FollowupTaskID = followup
	}
	return summary, nil
}
