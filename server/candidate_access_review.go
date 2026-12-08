package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/report"
	"github.com/Autumn-27/artex/transmit"
)

// 사용자 선택형 접근통제 후속 검토(계약 docs/contracts/selected-access-review.md). 최초 회차는 E③ 확정을 하지 않고, 운영자가 고른
// 객체 수준 접근통제 후보만 새 실행(새 task/run·E② 권한·예산·감사)에서 E③ 수평 확정을 돈다. 이 파일은 선택 요청·실행 결속·판정
// 사건의 저장과 모델 없는 프로그램 실행 틀이다. 요청 저장 자체는 대상 송신·모델 호출 권한을 주지 않는다.
const (
	AccessReviewMethod      = "e3/v1"
	accessReviewRuleVersion = "selected/e3-v1"
)

// ErrAccessReview는 후속 검토 저장·실행 결속을 확인하지 못했다는 뜻이다(사유는 부르는 쪽이 고정 어휘로 남긴다).
var ErrAccessReview = errors.New("access_review_unavailable")

// errAccessReviewPhase는 실행 틀이 멈춘 단계(고정 어휘, 값 없음)다. 로그·시험이 어디서 멈췄는지 가른다.
func errAccessReviewPhase(phase string) error { return errors.New("access_review_phase_" + phase) }

var emptyAccessReviewSourcesDigest = func() string {
	sum := sha256.Sum256([]byte("[]"))
	return hex.EncodeToString(sum[:])
}()

// AccessReviewCandidate는 후속 검토를 받을 수 있는 후보인지다: 객체 수준(E③ 수평 확정)과 기능 수준(BFLA, 사용자 결정 D1의 읽기
// 전용 수직 비교) 접근통제 후보다(계약 access-policy-confirmation §2, selected-access-review §5). 그 밖은 모델 선택 검증(llm/v1)이다.
func AccessReviewCandidate(c db.DiagnosticCandidate) bool {
	kind := CandidateAccessPolicyKind(c)
	return kind == AccessPolicyObject || kind == AccessPolicyFunction
}

// createCandidateAccessReview는 운영자 선택(step 1 requested)을 남긴다. 같은 요청 키는 같은 방법이면 그대로 받고(멱등), 다른 방법이면
// 충돌이다. 같은 후보의 다른 진행 중 요청이 있으면 받지 않는다.
func createCandidateAccessReview(ctx context.Context, tx *sql.Tx, route candidateVerificationRoute, candidate db.DiagnosticCandidate, owner, requestKey string) error {
	var existingMethod string
	err := tx.QueryRowContext(ctx, `SELECT method FROM diagnostic_candidate_verification_requests WHERE task_id=$1 AND candidate_id=$2 AND requester=$3 AND request_key=$4`,
		route.task, route.candidate, owner, requestKey).Scan(&existingMethod)
	if err == nil {
		if existingMethod != AccessReviewMethod {
			return errCandidateVerificationConflict
		}
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var pending int64
	err = tx.QueryRowContext(ctx, `SELECT q.id FROM diagnostic_candidate_verification_requests q JOIN LATERAL (SELECT process_state FROM diagnostic_candidate_verification_events WHERE request_id=q.id ORDER BY step DESC LIMIT 1) e ON true WHERE q.task_id=$1 AND q.candidate_id=$2 AND e.process_state IN ('requested','checking_stored_evidence','analysis_ready','awaiting_approval','approved','running','evidence_ready','assessing') LIMIT 1`,
		route.task, route.candidate).Scan(&pending)
	if err == nil {
		return errCandidateVerificationPending
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var id int64
	err = tx.QueryRowContext(ctx, `INSERT INTO diagnostic_candidate_verification_requests(task_id,candidate_id,original_run_ref,original_evidence_version,original_evidence_digest,requester,request_key,method) VALUES($1,$2,$3,$4,$5,$6,$7,$8) RETURNING id`,
		route.task, route.candidate, candidate.RunRef, candidate.EvidenceVersion, candidate.EvidenceDigest, owner, requestKey, AccessReviewMethod).Scan(&id)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO diagnostic_candidate_verification_events(request_id,step,process_state,reason,sources,sources_digest,rule_version) VALUES($1,1,'requested','selected_by_user','[]'::json,$2,$3)`,
		id, emptyAccessReviewSourcesDigest, accessReviewRuleVersion)
	return err
}

// AccessReviewRequest는 후속 검토 요청 하나와 그 최신 사건이다.
type AccessReviewRequest struct {
	ID             int64
	TaskID         int64
	CandidateID    int64
	OriginalRunRef string
	EvidenceDigest string
	Requester      string
	Step           int
	State          string
	ExecutionRef   string
	// 후속 실행 task(실행 결속이 있을 때만, 복구용).
	FollowupTaskID        int64
	FollowupExplorationID int64
}

// ReadAccessReviewRequest는 e3/v1 요청 하나를 읽는다. 없거나 다른 방법이면 found가 거짓이다.
func ReadAccessReviewRequest(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, id int64) (AccessReviewRequest, bool, error) {
	var r AccessReviewRequest
	err := q.QueryRowContext(ctx, `SELECT q.id,q.task_id,q.candidate_id,q.original_run_ref,q.original_evidence_digest,q.requester,e.step,e.process_state,e.execution_ref
FROM diagnostic_candidate_verification_requests q
JOIN LATERAL (SELECT step,process_state,execution_ref FROM diagnostic_candidate_verification_events WHERE request_id=q.id ORDER BY step DESC LIMIT 1) e ON true
WHERE q.id=$1 AND q.method=$2`, id, AccessReviewMethod).Scan(&r.ID, &r.TaskID, &r.CandidateID, &r.OriginalRunRef, &r.EvidenceDigest, &r.Requester, &r.Step, &r.State, &r.ExecutionRef)
	if errors.Is(err, sql.ErrNoRows) {
		return AccessReviewRequest{}, false, nil
	}
	if err != nil {
		return AccessReviewRequest{}, false, ErrAccessReview
	}
	return r, true, nil
}

// ReadAccessReviewCandidate는 요청의 원본 후보와 원본 회차 종료 기록을 다시 확인한다: 같은 task·run·evidence digest, 정상 완료된
// selected 회차, 후보 판정 selected_verification_required, 객체 수준 접근통제 후보. 하나라도 어긋나면 ErrAccessReview다.
func ReadAccessReviewCandidate(ctx context.Context, pool *sql.DB, r AccessReviewRequest) (db.DiagnosticCandidate, error) {
	tx, err := pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return db.DiagnosticCandidate{}, ErrAccessReview
	}
	defer tx.Rollback()
	var exploration int64
	if tx.QueryRowContext(ctx, `SELECT exploration_id FROM tasks WHERE id=$1 AND deleted_at IS NULL`, r.TaskID).Scan(&exploration) != nil {
		return db.DiagnosticCandidate{}, ErrAccessReview
	}
	candidate, found, err := db.ReadDiagnosticCandidate(ctx, tx, exploration, r.TaskID, r.CandidateID)
	if err != nil || !found || candidate.Validate() != nil || candidate.EvidenceDigest != r.EvidenceDigest || candidate.RunRef != r.OriginalRunRef ||
		!AccessReviewCandidate(candidate) {
		return db.DiagnosticCandidate{}, ErrAccessReview
	}
	run, err := readDiagnosticRun(ctx, tx, r.TaskID)
	if err != nil || run == nil || run.State != report.DiagnosticRunCompleted || run.VerificationVersion != diagnosisVerificationSelected || run.RunRef != r.OriginalRunRef {
		return db.DiagnosticCandidate{}, ErrAccessReview
	}
	assessed := false
	for _, a := range run.CandidateAssessments {
		if a.CandidateID == candidate.ID && a.EvidenceDigest == candidate.EvidenceDigest && a.Reason == "selected_verification_required" {
			assessed = true
		}
	}
	if !assessed || tx.Commit() != nil {
		return db.DiagnosticCandidate{}, ErrAccessReview
	}
	return candidate, nil
}

var accessReviewRef = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,255}$`)
var accessReviewDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

// AccessReviewApplied는 후속 실행을 열 때 함께 남기는 적용 분류와 적용 정책 요약이다(보고서 D4, 계약 selected-access-review §6).
// 분류는 이 실행이 실제로 비교하는 종류다: 객체 수평 확정은 BOLA(그 객체를 {id} 경로로 읽으므로 세부 IDOR), 기능 수직 비교는 BFLA.
// 정책은 그때 적용한 판의 요약일 뿐 송신 승인·확정이 아니다.
type AccessReviewApplied struct {
	Class                        string
	DirectObjectReference        bool
	PolicyChoice, PolicyOrigin   string
	PolicyReadOnly, PolicyReused bool
	PolicyStatedBy               string
	PolicyStatedAt               time.Time
	// 객체 수준(bola)만: 비교 방향(declaration·observation)과 소유·교차 계정 라벨(결정안 §1). 기능 수준은 비운다.
	ReadDirection                        string
	OwnerAccountLabel, CrossAccountLabel string
}

func (a AccessReviewApplied) review() report.DiagnosticAccessReview {
	return report.DiagnosticAccessReview{FollowupTaskID: 1, PolicyChoice: a.PolicyChoice, PolicyOrigin: a.PolicyOrigin,
		PolicyReadOnly: a.PolicyReadOnly, PolicyReused: a.PolicyReused, PolicyStatedBy: a.PolicyStatedBy, PolicyStatedAt: a.PolicyStatedAt, Recorded: true,
		ReadDirection: a.ReadDirection, OwnerAccountLabel: a.OwnerAccountLabel, CrossAccountLabel: a.CrossAccountLabel}
}

// valid는 새로 남기는 적용 기록 모양이다. 객체 수준은 비교 방향이 늘 있어야 한다(옛 행만 방향 없이 읽힌다).
func (a AccessReviewApplied) valid() bool {
	class := report.DiagnosticAccessClass{Class: a.Class, DirectObjectReference: a.DirectObjectReference, Source: report.AccessClassFromProgram}
	return class.Valid() && a.review().Valid(class) && (a.Class != report.AccessClassBOLA || a.ReadDirection != "")
}

func nullableText(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// StartAccessReviewExecution은 후속 실행 결속(적용 분류·정책 포함)과 step 2 running을 한 트랜잭션에 남긴다. 요청이 선택(step 1)
// 상태가 아니면 실패한다(저장소 트리거도 같은 조건을 강제한다). 남긴 뒤에만 송신을 연다.
func StartAccessReviewExecution(ctx context.Context, pool *sql.DB, requestID, followupTask int64, runRef, scopeDigest, declarationDigest, policyDigest string, applied AccessReviewApplied) error {
	if pool == nil || requestID <= 0 || followupTask <= 0 || !accessReviewRef.MatchString(runRef) || !accessReviewDigest.MatchString(scopeDigest) ||
		!accessReviewDigest.MatchString(declarationDigest) || !accessReviewDigest.MatchString(policyDigest) || !applied.valid() {
		return ErrAccessReview
	}
	tx, err := pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return ErrAccessReview
	}
	defer tx.Rollback()
	var locked int64
	if tx.QueryRowContext(ctx, `SELECT id FROM diagnostic_candidate_verification_requests WHERE id=$1 AND method=$2 FOR UPDATE`, requestID, AccessReviewMethod).Scan(&locked) != nil {
		return ErrAccessReview
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO diagnostic_candidate_access_review_executions(request_id,followup_task_id,run_ref,scope_digest,declaration_digest,policy_digest,
access_class,direct_object_reference,policy_choice,policy_read_only,policy_reused,policy_origin,policy_stated_by,policy_stated_at,
read_direction,owner_account_label,cross_account_label) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17)`,
		requestID, followupTask, runRef, scopeDigest, declarationDigest, policyDigest, applied.Class, applied.DirectObjectReference, applied.PolicyChoice,
		applied.PolicyReadOnly, applied.PolicyReused, applied.PolicyOrigin, applied.PolicyStatedBy, applied.PolicyStatedAt.UTC(),
		nullableText(applied.ReadDirection), nullableText(applied.OwnerAccountLabel), nullableText(applied.CrossAccountLabel)); err != nil {
		return ErrAccessReview
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO diagnostic_candidate_verification_events(request_id,step,process_state,reason,sources,sources_digest,rule_version,execution_ref) VALUES($1,2,'running','execution_started','[]'::json,$2,$3,$4)`,
		requestID, emptyAccessReviewSourcesDigest, accessReviewRuleVersion, runRef); err != nil {
		return ErrAccessReview
	}
	if tx.Commit() != nil {
		return ErrAccessReview
	}
	return nil
}

// 후속 검토 종료 사유(고정 어휘).
const (
	AccessReviewReasonConfirmed   = "e3_confirmed"
	AccessReviewReasonAllowed     = "e3_allowed"
	AccessReviewReasonUndecidable = "e3_undecidable"
	AccessReviewReasonNotRun      = "e3_not_run"
	AccessReviewReasonInterrupted = "execution_interrupted"
	AccessReviewReasonFailed      = "execution_failed"
	// AccessReviewReasonUnlinked는 확정 단계가 끝났지만 고른 후보가 선언 종류 하나와 이어지지 않아 그 후보 판정이 없는 경우다.
	AccessReviewReasonUnlinked = "e3_candidate_unlinked"
	// AccessReviewReasonAccessDenied는 확정 단계가 끝났고 일반 사용자 문맥의 기능 접근이 거부로 관찰된 경우다(BFLA D1, 오라클
	// function_access_denied). 판정은 insufficient다: 접근 거부 관찰은 '취약점 없음'의 증명이 아니다(절대 규칙 5).
	AccessReviewReasonAccessDenied = "e3_access_denied"
	// AccessReviewReasonRecheckSessionExpired·AccessReviewReasonRecheckUnverified는 확정 단계가 끝났고 B 쪽 비교 조회가 거부로
	// 관찰됐지만, 그 뒤 B 신원 재확인이 세션 만료(401·403)로 끝났거나 확인하지 못한 경우다. 거부가 대상 때문인지 세션 때문인지
	// 모르므로 대상을 다시 본 것으로 치지 않고(e3_not_run과 같은 비결정 완료) 앞선 판정을 유지한다. 이유가 보고서·작업대에
	// 보이게 사유를 따로 둔다(#1103 리뷰 2026-12-05).
	AccessReviewReasonRecheckSessionExpired = "e3_recheck_session_expired"
	AccessReviewReasonRecheckUnverified     = "e3_recheck_unverified"
	// AccessReviewReasonUserCancelled는 운영자가 후속 검토를 취소한 경우다(R3). 선택 대기면 step 2, 실행 중이면 step 3 cancelled에 붙는다.
	AccessReviewReasonUserCancelled = "user_cancelled"
	// AccessReviewReasonApprovalModeUnsupported는 원본 회차의 승인 방식이 이 후속 검토 계획을 지원하지 않아 시작하지 않은 step 2
	// 실패다(예산 예약 전, 계약 selected-access-review §4). 제품에서는 사용자 승인 원본의 표식 확정(쓰기)이다. 사용자 승인 원본의
	// 읽기 계획(D1·R1)은 연다(사용자 결정 2026-12-07).
	AccessReviewReasonApprovalModeUnsupported = "approval_mode_unsupported"
)

// AccessReviewVerdict는 E③ 오라클 값(판정 행이 여럿이면 후보와 이은 행)의 요약이다(계약 selected-access-review §2). 판정 근거는 E③ 판정
// 저장소의 후속 task 행에 있고, 이 값은 선택 이력의 요약일 뿐이다.
func AccessReviewVerdict(oracleValue string) (verdict, reason string) {
	switch oracleValue {
	case "confirmed":
		return "confirmed", AccessReviewReasonConfirmed
	case "allowed":
		return "negative", AccessReviewReasonAllowed
	}
	return "insufficient", AccessReviewReasonUndecidable
}

// FinishAccessReview는 step 3을 남긴다. state completed면 verdict가 있어야 하고, 그 밖(failed·cancelled·expired)은 verdict가 없다.
// step 2 running이 아니면(이미 끝났거나 다른 실행) 저장소가 거절한다. result는 완료의 E③ 결과 요약이다(결정안 §5): 후보가 선언
// 종류와 이어진 완료는 늘 싣고(e3_not_run은 송신 0일 때만 싣는다), 후보 미연결·꺼짐 완료와 완료가 아닌 종료는 nil이다. 결과는
// 사유와 같이 저장소 트리거도 다시 확인한다.
func FinishAccessReview(ctx context.Context, pool *sql.DB, requestID int64, runRef, state, verdict, reason string, result *report.DiagnosticAccessResult) error {
	if pool == nil || requestID <= 0 || !accessReviewRef.MatchString(runRef) || len(reason) < 1 || len(reason) > 128 ||
		(state == "completed") != (verdict != "") || result != nil && (state != "completed" || !result.ValidFor(reason)) {
		return ErrAccessReview
	}
	var verdictValue, observed, detail any
	if verdict != "" {
		verdictValue = verdict
	}
	if result != nil {
		raw, err := json.Marshal(accessReviewResultDetailOf(*result))
		if err != nil {
			return ErrAccessReview
		}
		observed, detail = result.TargetObserved, string(raw)
	}
	if _, err := pool.ExecContext(ctx, `INSERT INTO diagnostic_candidate_verification_events(request_id,step,process_state,verdict,reason,sources,sources_digest,rule_version,execution_ref,e3_target_observed,e3_result) VALUES($1,3,$2,$3,$4,'[]'::json,$5,$6,$7,$8,$9::jsonb)`,
		requestID, state, verdictValue, reason, emptyAccessReviewSourcesDigest, accessReviewRuleVersion, runRef, observed, detail); err != nil {
		return ErrAccessReview
	}
	return nil
}

// accessReviewResultDetail은 완료 행 e3_result 칸의 JSON 모양이다(관찰 여부는 e3_target_observed 칸에 따로 있다). 값·응답 원문은 없다.
type accessReviewResultDetail struct {
	OracleValue    string   `json:"oracle_value"`
	TargetSent     bool     `json:"target_sent"`
	OracleReasons  []string `json:"oracle_reasons"`
	ProductReasons []string `json:"product_reasons"`
}

func accessReviewResultDetailOf(r report.DiagnosticAccessResult) accessReviewResultDetail {
	return accessReviewResultDetail{OracleValue: r.OracleValue, TargetSent: r.TargetSent,
		OracleReasons: append([]string{}, r.OracleReasons...), ProductReasons: append([]string{}, r.ProductReasons...)}
}

// readAccessReviewResult는 완료 행의 두 결과 칸을 읽는다. 둘 다 비었으면 nil이고, 하나만 있거나 모양·어휘가 틀리면 오류다(사유와
// 맞는지는 validateAccessReviewAttempt가 본다).
func readAccessReviewResult(observed sql.NullBool, raw []byte) (*candidateAccessResultView, error) {
	if !observed.Valid && raw == nil {
		return nil, nil
	}
	var detail accessReviewResultDetail
	if !observed.Valid || raw == nil || strictJSON(raw, &detail) != nil || detail.OracleReasons == nil || detail.ProductReasons == nil {
		return nil, db.ErrDiagnosticCandidate
	}
	return &candidateAccessResultView{OracleValue: detail.OracleValue, TargetObserved: observed.Bool, TargetSent: detail.TargetSent,
		OracleReasons: detail.OracleReasons, ProductReasons: detail.ProductReasons}, nil
}

// candidateAccessResultView는 작업대 선택 이력의 e3/v1 완료 결과다(결정안 §5). 화면은 사유 코드를 닫힌 목록 문구로 보인다.
type candidateAccessResultView struct {
	OracleValue    string   `json:"oracle_value"`
	TargetObserved bool     `json:"target_observed"`
	TargetSent     bool     `json:"target_sent"`
	OracleReasons  []string `json:"oracle_reasons"`
	ProductReasons []string `json:"product_reasons"`
}

func (v *candidateAccessResultView) report() *report.DiagnosticAccessResult {
	if v == nil {
		return nil
	}
	return &report.DiagnosticAccessResult{OracleValue: v.OracleValue, TargetObserved: v.TargetObserved, TargetSent: v.TargetSent,
		OracleReasons: append([]string(nil), v.OracleReasons...), ProductReasons: append([]string(nil), v.ProductReasons...)}
}

// FailAccessReviewBeforeStart는 실행을 열기 전에 끝난 요청을 step 2 failed로 닫는다(송신 없음).
func FailAccessReviewBeforeStart(ctx context.Context, pool *sql.DB, requestID int64, reason string) error {
	if pool == nil || requestID <= 0 || len(reason) < 1 || len(reason) > 128 {
		return ErrAccessReview
	}
	if _, err := pool.ExecContext(ctx, `INSERT INTO diagnostic_candidate_verification_events(request_id,step,process_state,reason,sources,sources_digest,rule_version) VALUES($1,2,'failed',$2,'[]'::json,$3,$4)`,
		requestID, reason, emptyAccessReviewSourcesDigest, accessReviewRuleVersion); err != nil {
		return ErrAccessReview
	}
	return nil
}

// InterruptedAccessReviews는 재시작 때 끝나지 않은 후속 실행(step 2 running) 요청이다. 복구는 다시 보내지 않고 failed로 닫는다.
func InterruptedAccessReviews(ctx context.Context, pool *sql.DB) ([]AccessReviewRequest, error) {
	rows, err := pool.QueryContext(ctx, `SELECT q.id,q.task_id,q.candidate_id,q.original_run_ref,q.original_evidence_digest,q.requester,e.step,e.process_state,e.execution_ref,
x.followup_task_id,t.exploration_id
FROM diagnostic_candidate_verification_requests q
JOIN LATERAL (SELECT step,process_state,execution_ref FROM diagnostic_candidate_verification_events WHERE request_id=q.id ORDER BY step DESC LIMIT 1) e ON true
JOIN diagnostic_candidate_access_review_executions x ON x.request_id=q.id
JOIN tasks t ON t.id=x.followup_task_id
WHERE q.method=$1 AND e.step=2 AND e.process_state='running' ORDER BY q.id LIMIT 256`, AccessReviewMethod)
	if err != nil {
		return nil, ErrAccessReview
	}
	defer rows.Close()
	var out []AccessReviewRequest
	for rows.Next() {
		var r AccessReviewRequest
		if rows.Scan(&r.ID, &r.TaskID, &r.CandidateID, &r.OriginalRunRef, &r.EvidenceDigest, &r.Requester, &r.Step, &r.State, &r.ExecutionRef,
			&r.FollowupTaskID, &r.FollowupExplorationID) != nil {
			return nil, ErrAccessReview
		}
		out = append(out, r)
	}
	if rows.Err() != nil {
		return nil, ErrAccessReview
	}
	return out, nil
}

// AccessReviewHandle은 후속 실행이 잡은 E² 임대의 실행·계정 결속이다(E③ 확정 단계 브리지 입력). Store는 판정 행 저장(실행 역할,
// INSERT만), AccountAuth는 확정 단계 직전 계정별 인증 상태다(값 없음).
type AccessReviewHandle struct {
	Execution   *e2proxy.Execution
	Accounts    E2HTTPAccountBindings
	Store       func(context.Context, db.ProductVerdict) (db.ProductVerdictResult, error)
	AccountAuth func() map[string]string
}

// ExecuteSelectedAccessReview는 모델 없이 프로그램 intent 하나로 E² 임대를 잡고 run에 그 실행·계정 결속을 넘긴다(계약 §4). 실행을
// 열고 닫는 틀은 선택 후보 행동 실행(ExecuteSelectedCandidateActions)과 같다. run이 끝나면 임대를 닫고 마감 결과를 돌려준다.
func ExecuteSelectedAccessReview(ctx context.Context, manager *Manager, options FirstDiagnosisHTTPStartOptions, taskID int64,
	run func(context.Context, string, AccessReviewHandle) error) error {
	if ctx == nil || ctx.Err() != nil || manager == nil || taskID <= 0 || run == nil {
		return ErrAccessReview
	}
	if options.CleanupTimeout <= 0 {
		options.CleanupTimeout = 30 * time.Second
	}
	options.Shutdown = ControlledReadAssemblyShutdown{
		BlockAdmission: func(_ context.Context, s *Server) error {
			if s == nil || s.engine == nil {
				return ErrAccessReview
			}
			s.firstDiagnosisAdmissionStopped.Store(true)
			return nil
		},
		CancelAndDrain: func(_ context.Context, s *Server) error {
			if s == nil || s.engine == nil {
				return ErrAccessReview
			}
			started := false
			s.engine.started.Range(func(_, _ any) bool { started = true; return false })
			if started {
				return ErrAccessReview
			}
			return nil
		},
		CheckResults: func(context.Context, *Server) error { return nil },
	}
	runtime, err := StartFirstDiagnosisHTTP(ctx, manager, options)
	if err != nil {
		if runtime != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), options.CleanupTimeout)
			_ = runtime.Close(cleanup)
			cancel()
		}
		return errors.Join(ErrAccessReview, errAccessReviewPhase("runtime_start"), err)
	}
	id := strconv.FormatInt(taskID, 10)
	completed := false
	defer func() {
		if !runtime.ResourcesClosed() {
			_ = manager.SetTaskPaused(id, true)
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), options.CleanupTimeout)
			_ = runtime.Close(cleanup)
			cancel()
		}
		if !completed {
			state := "failed"
			if errors.Is(ctx.Err(), context.Canceled) {
				state = "cancelled"
			}
			_, _ = manager.SetTaskStatusGuarded(id, state)
		}
	}()
	if runtime.TaskID() != taskID {
		return errors.Join(ErrAccessReview, errAccessReviewPhase("task_mismatch"))
	}
	task := manager.ResolveTask(id)
	if task == nil || task.Store == nil {
		return errors.Join(ErrAccessReview, errAccessReviewPhase("task_missing"))
	}
	intentID, err := task.Store.AddIntent(map[string]any{"summary": "Confirm one user-selected access-control candidate with the frozen E3 declaration"}, 0, nil, "access_review_e3_v1")
	if err != nil || intentID <= 0 {
		return errors.Join(ErrAccessReview, errAccessReviewPhase("intent"), err)
	}
	if _, err := manager.StampTaskFirstRun(id); err != nil || manager.SetTaskPaused(id, false) != nil || manager.SetTaskStatus(id, "running") != nil {
		return errors.Join(ErrAccessReview, errAccessReviewPhase("task_start"))
	}
	runErr := runtime.runAccessReview(ctx, intentID, func(bound context.Context, h AccessReviewHandle) error { return run(bound, id, h) })
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), options.CleanupTimeout)
	defer cancel()
	// 마감 확인(CheckTaskQuiescent)은 멈춘 task를 본다. 닫기 전에 멈춘다(선택 후보 행동 실행과 같은 순서).
	pauseErr := manager.SetTaskPaused(id, true)
	closeErr := runtime.Close(cleanup)
	if runErr != nil || pauseErr != nil || closeErr != nil {
		return errors.Join(ErrAccessReview, runErr, pauseErr, closeErr)
	}
	// 작업 생명주기의 정상 종료 값은 done이다(선택 후보 행동 실행과 같음). 다른 종료가 먼저 이겼으면 실패로 본다.
	if won, err := manager.SetTaskStatusGuarded(id, "done"); err != nil || !won {
		return errors.Join(ErrAccessReview, errAccessReviewPhase("task_finish"), err)
	}
	completed = true
	return nil
}

// runAccessReview는 실행 runtime의 프로그램 intent로 임대를 잡고(PrepareWork) 그 로컬 실행·계정 결속을 run에 넘긴다.
func (r *FirstDiagnosisHTTPRuntime) runAccessReview(ctx context.Context, intentID int64, run func(context.Context, AccessReviewHandle) error) error {
	if r == nil || r.server == nil || r.server.m == nil || r.host == nil || r.closing.Load() || r.closed.Load() || intentID <= 0 || r.host.CheckRoot(ctx) != nil {
		return errors.Join(ErrAccessReview, errAccessReviewPhase("runtime_unavailable"))
	}
	task := r.server.m.ResolveTask(strconv.FormatInt(r.TaskID(), 10))
	if task == nil || task.Store == nil {
		return errors.Join(ErrAccessReview, errAccessReviewPhase("task_missing"))
	}
	intent, err := task.Store.GetNode(intentID)
	if err != nil || intent == nil || intent.Kind != db.KindIntent {
		return errors.Join(ErrAccessReview, errAccessReviewPhase("intent_missing"))
	}
	rt := r.host.runtime
	bound, finish, err := rt.PrepareWork(ctx, task, intent)
	if err != nil || finish == nil {
		return errors.Join(ErrAccessReview, errAccessReviewPhase("lease"), err)
	}
	var runErr error
	if exec, accounts, reason := rt.E3HandleReason(task.ID); reason != "" {
		runErr = errors.Join(ErrAccessReview, errors.New(strings.ReplaceAll(reason, " ", "_")))
	} else {
		runErr = run(bound, AccessReviewHandle{Execution: exec, Accounts: accounts, Store: r.RecordProductVerdict, AccountAuth: r.AccountAuthForE3})
	}
	// 임대는 run이 끝난 뒤 늘 닫는다(실패해도). 마감 오류는 실행 결과에 합친다.
	return errors.Join(runErr, finish())
}

// AccessReviewSupervisor는 후속 검토 실행의 송신마다 선택·실행 결속을 저장소에서 다시 본다(계약 selected-access-review §4): 요청이
// e3/v1이고 최신 사건이 step 2 running이며, 실행 행의 후속 task·run_ref·scope digest가 지금 E② 범위와 같고, 후속 task가 끝나지
// 않았으며, current(원본 작업 소유·대상 승인)가 통과할 때만 송신을 연다.
type AccessReviewSupervisor struct {
	mu                        sync.Mutex
	ctx                       context.Context
	pool                      *sql.DB
	requestID, followupTaskID int64
	caseRef                   string
	current                   func(context.Context) error
	server                    *Server
}

// NewAccessReviewSupervisor는 후속 검토 감독자를 만든다. caseRef는 원본 후보 evidence digest다(실행 범위 CaseRef).
func NewAccessReviewSupervisor(ctx context.Context, pool *sql.DB, requestID, followupTaskID int64, caseRef string, current func(context.Context) error) (*AccessReviewSupervisor, error) {
	if ctx == nil || ctx.Err() != nil || pool == nil || requestID <= 0 || followupTaskID <= 0 || !accessReviewDigest.MatchString(caseRef) || current == nil {
		return nil, ErrAccessReview
	}
	return &AccessReviewSupervisor{ctx: ctx, pool: pool, requestID: requestID, followupTaskID: followupTaskID, caseRef: caseRef, current: current}, nil
}

func (s *AccessReviewSupervisor) Attach(server *Server) error {
	if s == nil || server == nil || server.m == nil || server.m.pg == nil || server.m.pg.DB != s.pool || !server.firstDiagnosis || server.firstDiagnosisPreparation {
		return ErrAccessReview
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil || s.server != nil {
		return ErrAccessReview
	}
	s.server = server
	return nil
}

func (s *AccessReviewSupervisor) check(ctx context.Context, scope transmit.Scope, intentID int64, paused, requireCurrent bool) error {
	if s == nil || ctx == nil || ctx.Err() != nil || requireCurrent && s.ctx.Err() != nil ||
		scope.TaskRef != strconv.FormatInt(s.followupTaskID, 10) || scope.CaseRef != s.caseRef || scope.RunRef == "" || intentID < 0 {
		return ErrAccessReview
	}
	s.mu.Lock()
	attached := s.server != nil
	s.mu.Unlock()
	if !attached {
		return ErrAccessReview
	}
	tx, err := s.pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return ErrAccessReview
	}
	defer tx.Rollback()
	var originalTask, followupTask, explorationID int64
	var originalDigest, method, latestState, runRef, scopeDigest, taskStatus string
	var latestStep int
	var taskPaused, queued, fresh bool
	err = tx.QueryRowContext(ctx, `SELECT q.task_id,q.original_evidence_digest,q.method,latest.step,latest.process_state,x.followup_task_id,x.run_ref,x.scope_digest,
t.exploration_id,t.paused,t.queued,t.status,t.deleted_at IS NULL AND t.completed_at IS NULL
FROM diagnostic_candidate_verification_requests q
JOIN LATERAL (SELECT step,process_state FROM diagnostic_candidate_verification_events WHERE request_id=q.id ORDER BY step DESC LIMIT 1) latest ON true
JOIN diagnostic_candidate_access_review_executions x ON x.request_id=q.id
JOIN tasks t ON t.id=x.followup_task_id WHERE q.id=$1`, s.requestID).Scan(&originalTask, &originalDigest, &method, &latestStep, &latestState,
		&followupTask, &runRef, &scopeDigest, &explorationID, &taskPaused, &queued, &taskStatus, &fresh)
	if err != nil || method != AccessReviewMethod || followupTask != s.followupTaskID || originalDigest != s.caseRef || runRef != scope.RunRef ||
		!fresh || queued || taskPaused != paused || originalTask == followupTask || db.IsTerminal(taskStatus) ||
		requireCurrent && (latestStep != 2 || latestState != "running") {
		return ErrAccessReview
	}
	if requireCurrent {
		rawScope, err := json.Marshal(scope)
		if err != nil || db.DiagnosticEvidenceDigest(string(rawScope)) != scopeDigest || s.current(ctx) != nil {
			return ErrAccessReview
		}
	}
	if intentID > 0 {
		var payload []byte
		var state string
		if tx.QueryRowContext(ctx, `SELECT payload,state FROM exploration_nodes WHERE id=$1 AND exploration_id=$2 AND kind='intent'`, intentID, explorationID).Scan(&payload, &state) != nil ||
			state != "open" && state != "running" {
			return ErrAccessReview
		}
	}
	if tx.Commit() != nil {
		return ErrAccessReview
	}
	return nil
}

func (s *AccessReviewSupervisor) AuthorizeExecution(ctx context.Context, scope transmit.Scope, intentID int64) error {
	if intentID <= 0 {
		return ErrAccessReview
	}
	return s.check(ctx, scope, intentID, false, true)
}

func (s *AccessReviewSupervisor) CheckTaskQuiescent(ctx context.Context, taskID int64) error {
	if s == nil || taskID != s.followupTaskID {
		return ErrAccessReview
	}
	var runRef string
	_ = s.pool.QueryRowContext(ctx, `SELECT run_ref FROM diagnostic_candidate_access_review_executions WHERE request_id=$1 AND followup_task_id=$2`, s.requestID, s.followupTaskID).Scan(&runRef)
	return s.check(ctx, transmit.Scope{TaskRef: strconv.FormatInt(taskID, 10), CaseRef: s.caseRef, RunRef: runRef}, 0, true, false)
}

// validateAccessReviewAttempt는 선택 이력 화면·보고서가 읽는 e3/v1 요청 행의 모양을 다시 본다(저장소 트리거와 같은 단계 규칙). 계획·
// 결정·LLM 실행 결속이 없어야 하고, 근거 목록은 비어 있다(판정 근거는 후속 task의 E③ 판정 행에 있다).
func validateAccessReviewAttempt(row candidateVerificationAttempt, step int, binding candidateVerificationBinding, candidate db.DiagnosticCandidate) error {
	if row.Plan != nil || row.LLMPlan != nil || row.PlanDigest != "" || binding.Decision.Valid || binding.DecisionDigest.Valid ||
		binding.FollowupTask.Valid || binding.RunRef.Valid || row.Latest.RuleVersion != accessReviewRuleVersion || row.Latest.ApprovalRef != "" ||
		string(row.Latest.Sources) != "[]" || !AccessReviewCandidate(candidate) || row.Latest.Reason == "" || len(row.Latest.Reason) > 128 {
		return db.ErrDiagnosticCandidate
	}
	verdict := ""
	if row.Latest.Verdict != nil {
		verdict = *row.Latest.Verdict
	}
	state, ref := row.Latest.State, row.Latest.ExecutionRef
	switch step {
	case 1:
		if state != "requested" || ref != "" || verdict != "" || row.Latest.Reason != "selected_by_user" {
			return db.ErrDiagnosticCandidate
		}
	case 2:
		if verdict != "" || state == "running" && (ref == "" || row.Latest.Reason != "execution_started") ||
			(state == "failed" || state == "cancelled") && ref != "" || state != "running" && state != "failed" && state != "cancelled" {
			return db.ErrDiagnosticCandidate
		}
	case 3:
		if ref == "" {
			return db.ErrDiagnosticCandidate
		}
		switch state {
		case "completed":
			if !accessReviewCompletedReason(verdict, row.Latest.Reason) ||
				row.Latest.AccessResult != nil && !row.Latest.AccessResult.report().ValidFor(row.Latest.Reason) {
				return db.ErrDiagnosticCandidate
			}
		case "failed", "cancelled", "expired":
			if verdict != "" || row.Latest.Reason != AccessReviewReasonFailed && row.Latest.Reason != AccessReviewReasonInterrupted &&
				!(state == "cancelled" && row.Latest.Reason == AccessReviewReasonUserCancelled) {
				return db.ErrDiagnosticCandidate
			}
		default:
			return db.ErrDiagnosticCandidate
		}
	default:
		return db.ErrDiagnosticCandidate
	}
	return nil
}

// accessReviewCompletedReason은 완료 판정 요약과 사유의 짝이 계약 어휘인지다(AccessReviewVerdict·accessReviewOutcome).
func accessReviewCompletedReason(verdict, reason string) bool {
	switch verdict {
	case "confirmed":
		return reason == AccessReviewReasonConfirmed
	case "negative":
		return reason == AccessReviewReasonAllowed
	case "insufficient":
		return reason == AccessReviewReasonUndecidable || reason == AccessReviewReasonNotRun || reason == AccessReviewReasonUnlinked ||
			reason == AccessReviewReasonAccessDenied || reason == AccessReviewReasonRecheckSessionExpired ||
			reason == AccessReviewReasonRecheckUnverified
	}
	return false
}
