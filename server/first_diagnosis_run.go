package server

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/candidateverify"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/diagnosis"
	"github.com/Autumn-27/artex/e2runner"
	"github.com/Autumn-27/artex/internal/diagnosticlog"
	"github.com/Autumn-27/artex/llmpolicy"
	"github.com/golang-jwt/jwt/v5"
)

const diagnosisRunOrigin = "first_diagnosis_run_v1"

type diagnosisRunRecord struct {
	Version          int                         `json:"version"`
	TaskID           int64                       `json:"task_id"`
	SavedAt          time.Time                   `json:"saved_at"`
	Model            *llmpolicy.OpenRouterUsage  `json:"model,omitempty"`
	ModelPreparation []diagnosisModelPreparation `json:"model_preparation,omitempty"`
	Run              requestApprovalRunState     `json:"run"`
	// Result는 실행 결과 칸이다(실행 결과 상태 값 계약 §5-5). completed는 outcome·intent 결과, cancelled는 intent 결과
	// 개수만 있다. 이 칸 이전에 저장된 기록이나 결과를 확인하지 못한 실행에는 없다.
	Result *diagnosis.RunResult `json:"result,omitempty"`
	// Goal은 작업 목표 문장의 공통 부분·제품 전용 부분 SHA다. 이 칸 이전 기록과 목표를 정하지 않은 실행에는 없다.
	Goal *diagnosisGoalDigests `json:"goal,omitempty"`
	// Language는 이 실행의 진단 후보에서 한국어 칸 언어 섞임으로 다시 쓰게 한 횟수와 '다른 언어 섞임' 표시가 붙은 후보
	// 수다(2026-11-24, agent/e2_diagnostic_candidate_lang.go). 이 칸 이전 기록에는 없다.
	Language     *diagnosisLanguageCounts     `json:"language,omitempty"`
	Verification *diagnosisVerificationRecord `json:"verification,omitempty"`
}

type diagnosisVerificationRecord struct {
	Version             string `json:"version"`
	SourceUnavailable   bool   `json:"source_unavailable,omitempty"`
	ObservationsStored  bool   `json:"observations_stored,omitempty"`
	ObservationsCount   int    `json:"observations_count,omitempty"`
	ObservationsDigest  string `json:"observations_digest,omitempty"`
	NonIDORConfirmed    int    `json:"non_idor_confirmed"`
	NonIDORNegative     int    `json:"non_idor_negative"`
	VerificationPending int    `json:"verification_pending"`
	// StopReviewable은 사용자 선택형 회차가 운영자 중지로 끝나고 송신 마감까지 확인돼 정상 완료처럼 근거 시도를 고른 기록이다
	// (diagnosisStopDrained, 사용자 2026-12-15). 이 칸 이전의 중지 회차에는 없고 그 회차는 재현 검증의 원본이 되지 않는다.
	StopReviewable bool                           `json:"stop_reviewable,omitempty"`
	Candidates     []diagnosisCandidateAssessment `json:"candidates"`
}
type diagnosisCandidateAssessment struct {
	StoredReviewUnavailable bool                   `json:"stored_review_unavailable,omitempty"`
	CandidateID             int64                  `json:"candidate_id"`
	EvidenceDigest          string                 `json:"evidence_digest"`
	Result                  candidateverify.Result `json:"result"`
	// CrossAccountReference는 선택 검증 회차에서 객체 수준 후보의 근거 시도를 고르지 못한 까닭이 '그 호출에 다른 계정 객체를
	// 가리킨 요청이 없음'일 때만 crossAccountReferenceAbsent다(candidateverify.CrossAccountReferenceAbsent, 사용자 결정
	// 2026-12-09). 그 밖은 비어 있고, 이 칸이 생기기 전 기록에도 없다(지금처럼 관찰 없음으로 읽힌다).
	CrossAccountReference string `json:"cross_account_reference,omitempty"`
	// FunctionClaim은 선택 검증 회차에서 기능 수준 후보의 근거 시도를 고르지 못한 까닭이 '주장 요청 없음'(absent)이나 '주장 요청이
	// 성공하지 않음'(unsuccessful)일 때만 그 값이다(candidateverify.FunctionClaimUnavailable). 그 밖은 비어 있고, 이 칸이 생기기
	// 전 기록에도 없다(지금처럼 관찰 없음으로 읽힌다). CrossAccountReference와 함께 붙지 않는다(객체·기능 수준이 다름).
	FunctionClaim string `json:"function_claim,omitempty"`
	// PreparationGap은 선택 검증 회차에서 접근통제 후보의 근거 시도를 고르지 못한 까닭이 호출 공유·주장 요청 없음·응답 실패·계정
	// 귀속 없음일 때만 그 값이다(candidateverify.PreparationGaps, 작업 73 A3). CrossAccountReference·FunctionClaim이 있으면 비어
	// 있고(그쪽이 먼저), 그 밖과 이 칸이 생기기 전 기록에도 없다(지금처럼 관찰 없음으로 읽힌다).
	PreparationGap string `json:"preparation_gap,omitempty"`
}

// crossAccountReferenceAbsent는 diagnosisCandidateAssessment.CrossAccountReference가 받는 유일한 값이다.
const crossAccountReferenceAbsent = "absent"

// validFunctionClaimRecord는 diagnosisCandidateAssessment.FunctionClaim이 받는 값인지다.
func validFunctionClaimRecord(v string) bool {
	return v == candidateverify.FunctionClaimAbsent || v == candidateverify.FunctionClaimUnsuccessful
}

// diagnosisLanguageCounts는 저장된 진단 후보 기준이다. 다시 쓰라고 했지만 모델이 다시 내지 않은 요청은 진단 로그
// (candidate_language_mixed)에만 있다.
type diagnosisLanguageCounts struct {
	Rewrites int `json:"rewrites"`
	Mixed    int `json:"mixed"`
}

const diagnosisGoalDigestVersion = "goal-digest/v1"

// diagnosisGoalDigests는 목표 문장 두 부분의 SHA-256이다. 원문은 실행 기록에 싣지 않는다(task 목표에 이미 있음).
type diagnosisGoalDigests struct {
	Version       string `json:"version"`
	CommonSHA256  string `json:"common_sha256"`
	ProductSHA256 string `json:"product_sha256"`
}

var sha256HexPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// PersistRunOutcome는 drain 뒤의 감독자 상태만 저장한다. 조회 서버는 이 상태로 실행 권한을 복구하지 않는다.
func (s *FirstDiagnosisSupervisor) PersistRunOutcome(ctx context.Context, closureErr error) error {
	_, err := s.PersistRunOutcomeStored(ctx, closureErr)
	return err
}

// PersistRunOutcomeStored는 일반 HTTP 종료 기록을 실제 저장하거나 동일 기록을 확인한 경우만 true다.
// 시작 전과 등록 GET은 이 종류의 종료 기록을 만들지 않으므로 false를 반환한다.
func (s *FirstDiagnosisSupervisor) PersistRunOutcomeStored(ctx context.Context, closureErr error) (bool, error) {
	return s.PersistRunOutcomeStoredStop(ctx, closureErr, false)
}

// PersistRunOutcomeStoredStop은 PersistRunOutcomeStored와 같고, operatorStop이면 실행 문맥 취소로 끝난 실행을 운영자
// 중지(cancelled)로 남긴다. 진단 준비의 중지·대상 철회는 요청 승인 API를 거치지 않고 문맥 취소로 끝나기 때문이다.
// 취소 원인은 호출자가 확인한다(설치·위임 검사 실패, 상태 조회 실패, 시간 상한 같은 다른 문맥 취소는 failed 그대로,
// 실행 결과 상태 값 계약 §3.1).
func (s *FirstDiagnosisSupervisor) PersistRunOutcomeStoredStop(ctx context.Context, closureErr error, operatorStop bool) (bool, error) {
	if s == nil || ctx == nil || ctx.Err() != nil {
		return false, ErrFirstDiagnosisOutcome
	}
	s.mu.Lock()
	started, running, registered, task, server, runErr := s.runStarted, s.running, s.registered, s.runTask, s.server, s.runErr
	s.mu.Unlock()
	if !started || registered {
		return false, nil
	}
	if running || server == nil || server.requestApprovals == nil || s.m == nil || s.m.pg == nil {
		return false, ErrFirstDiagnosisOutcome
	}
	ctx = diagnosisLogContext(ctx, s.ctx)
	state := server.requestApprovals.runState(mustFirstDiagnosisTaskNumber(task))
	if logger := diagnosticlog.From(ctx); logger != nil {
		_ = logger.BindTask(mustFirstDiagnosisTaskNumber(task))
		if state.RunRef != "" {
			_ = logger.BindRun(state.RunRef)
		}
	}
	// 실행 실패 자체는 자원 마감 실패와 구별한다.
	if closureErr != nil {
		state.Phase, state.ClosureFailed, state.DrainComplete = "failed", true, false
	}
	// 운영자 중지로 확인된 문맥 취소는 마감이 확인됐을 때만 저장 기록에 중지(cancelled)로 남긴다. 그러지 않으면 화면은
	// 중지, 저장 기록·보고서는 실패로 갈린다. 보내기 전 검사가 끊은 회차(protectedValueStopError)도 초안처럼 중지다.
	stopped := operatorStop || errors.Is(runErr, ErrModelInputProtectedValue)
	if stopped && closureErr == nil && state.Outcome == "failed" && !state.ClosureFailed && errors.Is(runErr, context.Canceled) {
		state.Phase, state.Outcome, state.DrainComplete = "closed", "cancelled", true
	}
	_ = diagnosticlog.Emit(ctx, diagnosticlog.Event{Component: "server", Event: "result_save_started", TaskID: mustFirstDiagnosisTaskNumber(task), RunRef: state.RunRef, Stage: "result_storage", Status: "started"})
	startedAt := time.Now()
	// 마감 결과는 실행 종료 상태와 맞을 때만 싣는다(마감 실패·실패 실행에는 싣지 않는다).
	result := s.ClosureResult()
	if !validDiagnosisRunResult(state, result) {
		result = nil
	}
	var trusted []e2runner.TrustedResult
	if server.engine != nil && server.engine.e2HTTP != nil {
		trusted = server.engine.e2HTTP.Results(task)
	}
	err := s.saveRunRecord(ctx, s.m.pg.DB, mustFirstDiagnosisTaskNumber(task), state, server.FirstDiagnosisModelUsage(), result, trusted)
	status, reason := diagnosisLogOutcome(ctx, err, "result_storage_failed")
	stored := err == nil
	_ = diagnosticlog.Emit(ctx, diagnosticlog.Event{Component: "server", Event: "result_save_finished", TaskID: mustFirstDiagnosisTaskNumber(task), RunRef: state.RunRef, Stage: "result_storage", Status: status, ReasonCode: reason, DurationMS: time.Since(startedAt).Milliseconds(), ResultStored: &stored})
	budgetCause := ""
	if result != nil && result.ClosingReason == diagnosis.ClosingBudgetLimited {
		s.mu.Lock()
		budgetCause = s.budgetCause
		s.mu.Unlock()
	}
	s.logRunSummary(ctx, mustFirstDiagnosisTaskNumber(task), state, stored, budgetCause)
	return stored, err
}

// diagnosisStopDrained는 운영자 중지(보내기 전 검사가 끊은 회차 포함)로 끝났고 감독자가 송신 마감과 자원 종료를 확인한 실행이다
// (finishStop · 운영자 중지 문맥 취소). 실패 · 마감 실패와 달리 그때까지 보낸 진단 요청의 결과가 모두 기록돼 있다.
func diagnosisStopDrained(state requestApprovalRunState) bool {
	return state.Outcome == "cancelled" && state.Phase == "closed" && state.DrainComplete && !state.ClosureFailed
}

// validStopReviewable은 종료 기록의 중지 재현 검증 표시(verification.stop_reviewable)가 사용자 선택형 회차의 송신 마감 확인된
// 운영자 중지에만 붙었는지다. 표시가 없으면 맞다. 재현 검증 원본 읽기와 실행 종료 조회가 같은 규칙으로 손상을 가린다.
func validStopReviewable(record diagnosisRunRecord) bool {
	v := record.Verification
	return v == nil || !v.StopReviewable || v.Version == diagnosisVerificationSelected && diagnosisStopDrained(record.Run)
}

func validDiagnosisRun(state requestApprovalRunState) bool {
	if state.RunRef == "" || (state.Phase != "closed" && state.Phase != "failed") {
		return false
	}
	switch state.Outcome {
	case "completed", "failed", "cancelled":
	default:
		return false
	}
	if state.Phase == "closed" && (!state.DrainComplete || state.ClosureFailed) {
		return false
	}
	if state.Outcome == "completed" && state.Phase != "closed" && !state.ClosureFailed {
		return false
	}
	if state.ClosureFailed && (state.Phase != "failed" || state.DrainComplete) {
		return false
	}
	return true
}

// validDiagnosisRunResult는 저장 기록의 결과 칸이 실행 종료 상태와 맞는지 본다. 결과가 없으면 맞다(옛 기록·확인 못 한
// 결과). completed는 대조식이 맞는 결과, cancelled는 intent 결과 개수만, 마감 실패·failed에는 결과가 없어야 한다.
func validDiagnosisRunResult(state requestApprovalRunState, result *diagnosis.RunResult) bool {
	if result == nil {
		return true
	}
	if state.ClosureFailed {
		return false
	}
	switch state.Outcome {
	case "completed":
		return result.Valid()
	case "cancelled":
		return result.StoppedValid()
	}
	return false
}

func saveDiagnosisRun(ctx context.Context, pool *sql.DB, task int64, state requestApprovalRunState) error {
	return saveDiagnosisRunWithModel(ctx, pool, task, state, nil)
}
func saveDiagnosisRunWithModel(ctx context.Context, pool *sql.DB, task int64, state requestApprovalRunState, model *llmpolicy.OpenRouterUsage) error {
	return saveDiagnosisRunRecord(ctx, pool, task, state, model, nil)
}
func saveDiagnosisRunRecord(ctx context.Context, pool *sql.DB, task int64, state requestApprovalRunState, model *llmpolicy.OpenRouterUsage, result *diagnosis.RunResult) error {
	return saveDiagnosisRunRecordGoal(ctx, pool, task, state, model, result, nil)
}

// saveDiagnosisRunRecordGoal은 saveDiagnosisRunRecord에 목표 SHA 칸을 더한다. 같은 task의 기록이 이미 있으면 목표 칸까지
// 같아야 같은 기록으로 본다.
func saveDiagnosisRunRecordGoal(ctx context.Context, pool *sql.DB, task int64, state requestApprovalRunState, model *llmpolicy.OpenRouterUsage, result *diagnosis.RunResult, goal *diagnosisGoalDigests, trusted ...[]e2runner.TrustedResult) error {
	return saveDiagnosisRunRecordDeclared(ctx, pool, task, state, model, result, goal, nil, trusted...)
}

// saveDiagnosisRunRecordDeclared는 saveDiagnosisRunRecordGoal에 회차 시작 때 받은 선언 객체 조회 틀(objectPaths)을 더한다. 짝이
// 없는 객체 수준 후보의 주장 요청은 그 틀에 맞아 객체 ID가 뽑힐 때만 원본으로 고른다(최민준 리뷰 2026-12-09). 틀이 없으면 고르지 않는다.
func saveDiagnosisRunRecordDeclared(ctx context.Context, pool *sql.DB, task int64, state requestApprovalRunState, model *llmpolicy.OpenRouterUsage, result *diagnosis.RunResult, goal *diagnosisGoalDigests, objectPaths []string, trusted ...[]e2runner.TrustedResult) error {
	if ctx == nil || pool == nil || task <= 0 || !validDiagnosisRun(state) || !validDiagnosisRunResult(state, result) {
		return ErrFirstDiagnosisOutcome
	}
	tx, err := pool.BeginTx(ctx, nil)
	if err != nil {
		return ErrFirstDiagnosisOutcome
	}
	defer tx.Rollback()
	var exploration int64
	// 동일 task의 중복 종료 호출은 같은 기록 하나로 수렴하며 다른 결과로 덮어쓰지 않는다.
	if tx.QueryRowContext(ctx, `SELECT exploration_id FROM tasks WHERE id=$1 AND deleted_at IS NULL FOR UPDATE`, task).Scan(&exploration) != nil {
		return ErrFirstDiagnosisOutcome
	}
	policy, err := readDiagnosisVerificationPolicy(ctx, tx, task)
	if err != nil || policy != nil && policy.RunRef != state.RunRef {
		return ErrFirstDiagnosisOutcome
	}
	language := &diagnosisLanguageCounts{}
	if language.Rewrites, language.Mixed, err = db.CountDiagnosticCandidateLanguage(ctx, tx, exploration, state.RunRef); err != nil {
		return ErrFirstDiagnosisOutcome
	}
	candidates, candidateReadErr := db.ListDiagnosticCandidatesQuery(ctx, tx, exploration, task, state.RunRef, db.MaxDiagnosticCandidates+1)
	version := "passive/v1"
	if policy != nil {
		version = policy.Version
	}
	verification := &diagnosisVerificationRecord{Version: version, Candidates: make([]diagnosisCandidateAssessment, 0, len(candidates))}
	var durableObservations []candidateverify.StoredObservationV2
	// noCrossReference는 근거 시도를 못 고른 까닭이 '다른 계정 객체를 가리킨 요청 없음'인 객체 수준 후보다(선택 검증만).
	var noCrossReference map[int64]bool
	// functionClaim은 근거 시도를 못 고른 까닭이 '주장 요청 없음'·'주장 요청이 성공하지 않음'인 기능 수준 후보다(선택 검증만).
	var functionClaim map[int64]string
	// preparationGap은 근거 시도를 못 고른 접근통제 후보의 그 밖 까닭(호출 공유·주장 요청 없음·응답 실패·계정 귀속 없음)이다.
	var preparationGap map[int64]string
	// 사용자 선택형 회차는 송신 마감까지 확인한 운영자 중지도 정상 완료처럼 근거 시도를 골라 저장한다. 그때까지 보낸 진단 요청의
	// 결과가 모두 기록돼 있어 재현 검증의 원본이 된다(사용자 2026-12-15 "그냥 종료된 점검에서도"). v2 자동 검증은 그대로 정상 완료만.
	verification.StopReviewable = policy != nil && version == diagnosisVerificationSelected && diagnosisStopDrained(state)
	reviewable := state.Outcome == "completed" || verification.StopReviewable
	if candidateReadErr == nil && policy != nil && reviewable && len(trusted) != 0 && trusted[0] != nil {
		if version == diagnosisVerificationSelected {
			// 요청이 여러 건인 호출은 접근통제 후보의 근거 시도 하나만 남긴다. 객체 수준: 주장 자원과 같은 E② 짝의 B 쪽 요청(사용자
			// 결정 2026-12-07), 짝이 없으면 주장 자원이 선언한 객체 조회 틀에 맞을 때 그와 같은 귀속 2xx 요청(2026-12-09, 소유는 후속
			// 검토가 확인). 기능 수준: 객체 수준 후보가 없는 호출에서 주장과 같은 귀속 2xx 요청(역할 정책은 후속 검토가 확인). 못 고르면
			// 그 호출은 지금처럼 저장하지 않는다.
			picks := candidateverify.SelectedEvidenceAttempts(candidates, trusted[0], candidateObjectLevel, candidateverify.FunctionLevelCandidate,
				candidateverify.DeclaredObjectPath(objectPaths))
			noCrossReference = candidateverify.CrossAccountReferenceAbsent(candidates, trusted[0], picks, candidateObjectLevel)
			functionClaim = candidateverify.FunctionClaimUnavailable(candidates, trusted[0], picks, candidateObjectLevel, candidateverify.FunctionLevelCandidate)
			preparationGap = candidateverify.PreparationGaps(candidates, trusted[0], picks, candidateObjectLevel, candidateverify.FunctionLevelCandidate)
			// 종류 칸과 값 주인 기록이 어긋난 후보를 센다(결정안 access-review-followup-decision §2). 종류는 칸 값 그대로이고
			// 저장·판정에는 쓰지 않는다. 기록을 남기지 못해도 회차 마감을 막지 않는다.
			for _, c := range candidateverify.AccessKindValueOwnerMismatches(candidates, trusted[0]) {
				_ = diagnosticlog.Emit(ctx, diagnosticlog.Event{Component: "server", Event: "candidate_access_kind_checked", TaskID: task, RunRef: state.RunRef,
					Stage: "result_storage", Status: "completed", ReasonCode: "candidate_access_kind_value_owner_mismatch", IntentID: c.IntentID, CallRef: c.CallRef})
			}
			durableObservations, err = candidateverify.ProjectTrustedSelectedPicked(task, state.RunRef, trusted[0], picks)
		} else {
			durableObservations, err = candidateverify.ProjectTrustedV2(task, state.RunRef, trusted[0])
		}
		if err != nil {
			return ErrFirstDiagnosisOutcome
		}
		verification.ObservationsStored = len(durableObservations) != 0
		if verification.ObservationsStored {
			verification.ObservationsCount = len(durableObservations)
			verification.ObservationsDigest, err = candidateObservationsDigest(durableObservations)
			if err != nil {
				return ErrFirstDiagnosisOutcome
			}
		}
	}
	if candidateReadErr != nil || len(candidates) > db.MaxDiagnosticCandidates {
		// 후보 근거 손상 때문에 정본 종료 기록을 잃지 않는다.
		verification.SourceUnavailable = true
		candidates = nil
	}
	for _, candidate := range candidates {
		var result candidateverify.Result
		if policy == nil {
			result = candidateverify.Assess(candidate)
		} else if version == diagnosisVerificationSelected {
			result = candidateverify.Result{Status: candidateverify.Insufficient, Reason: "selected_verification_required"}
			if !reviewable || state.ClosureFailed {
				result.Reason = "run_not_completed"
			} else if len(trusted) == 0 || trusted[0] == nil {
				verification.SourceUnavailable = true
				result.Reason = "source_unavailable"
			}
		} else {
			if !candidateverify.SupportedV2(candidate) {
				result = candidateverify.Result{Status: candidateverify.Unsupported, Reason: "type_not_supported"}
			} else if state.Outcome != "completed" || state.ClosureFailed {
				result = candidateverify.Result{Status: candidateverify.Insufficient, Reason: "run_not_completed"}
			} else if len(trusted) == 0 || trusted[0] == nil {
				verification.SourceUnavailable = true
				result = candidateverify.Result{Status: candidateverify.Insufficient, Reason: "source_unavailable"}
			} else {
				result = candidateverify.AssessV2(candidate, trusted[0])
			}
		}
		row := diagnosisCandidateAssessment{CandidateID: candidate.ID, EvidenceDigest: candidate.EvidenceDigest, Result: result}
		if version == diagnosisVerificationSelected && result.Reason == "selected_verification_required" {
			if noCrossReference[candidate.ID] {
				row.CrossAccountReference = crossAccountReferenceAbsent
			} else if reason := functionClaim[candidate.ID]; validFunctionClaimRecord(reason) {
				row.FunctionClaim = reason
			} else if gap := preparationGap[candidate.ID]; candidateverify.ValidPreparationGap(gap) {
				row.PreparationGap = gap
			}
		}
		if version == diagnosisVerificationV2 && verification.ObservationsStored && candidateverify.SupportedV2(candidate) {
			stored := candidateverify.AssessStoredV2(candidate, durableObservations)
			if stored.Status != result.Status || stored.Reason != result.Reason || !reflect.DeepEqual(stored.Attempts, result.Attempts) || !reflect.DeepEqual(stored.Sources, result.Sources) {
				// Keep the immutable automatic assessment. Other candidates may still
				// have a complete set of observations in the same run.
				row.StoredReviewUnavailable = true
			}
		}
		verification.Candidates = append(verification.Candidates, row)
		switch result.Status {
		case candidateverify.Confirmed:
			verification.NonIDORConfirmed++
		case candidateverify.Negative:
			verification.NonIDORNegative++
		default:
			verification.VerificationPending++
		}
	}
	var existing []byte
	err = tx.QueryRowContext(ctx, `SELECT payload FROM exploration_nodes WHERE exploration_id=$1 AND kind='fact' AND state='confirmed' AND origin=$2 AND payload->>'task_id'=$3 ORDER BY id DESC LIMIT 1`, exploration, diagnosisRunOrigin, strconv.FormatInt(task, 10)).Scan(&existing)
	if err == nil {
		var old diagnosisRunRecord
		a, marshalErr := json.Marshal(state)
		if marshalErr != nil {
			return ErrFirstDiagnosisOutcome
		}
		if json.Unmarshal(existing, &old) != nil || old.Version != 1 || old.TaskID != task || old.SavedAt.IsZero() || !validDiagnosisRun(old.Run) || !validDiagnosisRunResult(old.Run, old.Result) {
			return ErrFirstDiagnosisOutcome
		}
		b, marshalErr := json.Marshal(old.Run)
		if marshalErr != nil {
			return ErrFirstDiagnosisOutcome
		}
		modelA, errA := json.Marshal(model)
		modelB, errB := json.Marshal(old.Model)
		resultA, errC := json.Marshal(result)
		resultB, errD := json.Marshal(old.Result)
		goalA, errE := json.Marshal(goal)
		goalB, errF := json.Marshal(old.Goal)
		languageA, errG := json.Marshal(language)
		languageB, errH := json.Marshal(old.Language)
		verificationA, errI := json.Marshal(verification)
		verificationB, errJ := json.Marshal(old.Verification)
		if !bytes.Equal(a, b) || errA != nil || errB != nil || !bytes.Equal(modelA, modelB) || errC != nil || errD != nil || !bytes.Equal(resultA, resultB) || errE != nil || errF != nil || !bytes.Equal(goalA, goalB) || errG != nil || errH != nil || !bytes.Equal(languageA, languageB) || errI != nil || errJ != nil || !bytes.Equal(verificationA, verificationB) {
			return ErrFirstDiagnosisOutcome
		}
		return tx.Commit()
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return ErrFirstDiagnosisOutcome
	}
	payload, err := json.Marshal(diagnosisRunRecord{Version: 1, TaskID: task, SavedAt: time.Now().UTC(), Run: state, Model: model, Result: result, Goal: goal, Language: language, Verification: verification})
	if err != nil {
		return ErrFirstDiagnosisOutcome
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO exploration_nodes(exploration_id,kind,state,origin,payload) VALUES($1,'fact','confirmed',$2,$3::jsonb)`, exploration, diagnosisRunOrigin, string(payload)); err != nil {
		return ErrFirstDiagnosisOutcome
	}
	if verification.ObservationsStored {
		if err := storeCandidateObservations(ctx, tx, task, state.RunRef, durableObservations); err != nil {
			return ErrFirstDiagnosisOutcome
		}
	}
	if tx.Commit() != nil {
		return ErrFirstDiagnosisOutcome
	}
	return nil
}

func diagnosisRunRequestTask(r *http.Request) (int64, bool) {
	if r.Method != http.MethodGet || r.URL.RawQuery != "" {
		return 0, false
	}
	tail, ok := strings.CutPrefix(r.URL.Path, "/api/tasks/")
	if !ok {
		return 0, false
	}
	raw, ok := strings.CutSuffix(tail, "/diagnosis-run")
	if !ok {
		return 0, false
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	return id, err == nil && id > 0 && strconv.FormatInt(id, 10) == raw
}

func (s *Server) diagnosisRun(w http.ResponseWriter, r *http.Request) {
	s.firstModelMu.RLock()
	var task int64
	if s.firstModel != nil {
		task = s.firstModel.TaskNumber
	}
	s.firstModelMu.RUnlock()
	s.serveDiagnosisRun(w, r, task)
}

func (s *Server) serveDiagnosisRun(w http.ResponseWriter, r *http.Request, boundTask int64) {
	// 일반 인증 미들웨어의 쿠키·query token fallback을 이 경로에서 허용하지 않는다.
	header := r.Header.Get("Authorization")
	if !strings.HasPrefix(header, "Bearer ") || len(header) <= 7 {
		writeErr(w, 401, authErrUnauthorized)
		return
	}
	hash, err := s.reloadPassHash()
	if err != nil {
		writeErr(w, 503, authErrDataSourceUnavailable)
		return
	}
	claims := &jwt.RegisteredClaims{}
	token, err := jwt.ParseWithClaims(strings.TrimPrefix(header, "Bearer "), claims, func(t *jwt.Token) (any, error) { return s.signingKey(hash), nil }, jwt.WithValidMethods([]string{"HS256"}), jwt.WithExpirationRequired())
	if err != nil || !token.Valid || claims.Subject != "ARTEX" {
		writeErr(w, 401, authErrTokenInvalid)
		return
	}
	task, ok := diagnosisRunRequestTask(r)
	if !ok || task != boundTask || boundTask <= 0 {
		writeErr(w, 403, "선택한 작업의 실행 결과만 사용할 수 있습니다")
		return
	}
	ctx, cancel := context.WithTimeout(diagnosisLogContext(r.Context(), s.ctx), 5*time.Second)
	defer cancel()
	queryStartedAt := time.Now()
	querySucceeded := false
	defer func() {
		status, reason := "failed", "report_query_failed"
		if querySucceeded {
			status, reason = "succeeded", ""
		}
		_ = diagnosticlog.Emit(ctx, diagnosticlog.Event{Component: "server", Event: "report_queried", TaskID: task, Stage: "report_query", Status: status, ReasonCode: reason, DurationMS: time.Since(queryStartedAt).Milliseconds()})
	}()
	var raw []byte
	err = s.m.pg.QueryRowContext(ctx, `SELECT n.payload FROM tasks t JOIN exploration_nodes n ON n.exploration_id=t.exploration_id WHERE t.id=$1 AND t.deleted_at IS NULL AND n.kind='fact' AND n.state='confirmed' AND n.origin=$2 AND n.payload->>'task_id'=$3 ORDER BY n.id DESC LIMIT 1`, task, diagnosisRunOrigin, strconv.FormatInt(task, 10)).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		preparation, readErr := readDiagnosisPreparationUsage(ctx, s.m.pg.DB, task)
		if readErr != nil {
			writeErr(w, 503, "저장된 모델 사용량을 확인할 수 없습니다")
			return
		}
		if len(preparation) > 0 {
			// 유료 준비 실패를 실행 성공이나 완료 회차로 합성하지 않는다.
			querySucceeded = true
			writeJSON(w, 200, map[string]any{"version": 1, "task_id": task, "run": nil, "execution": "NOT_RUN", "model_preparation": preparation})
			return
		}
		writeErr(w, 404, "저장된 실행 종료 결과가 없습니다")
		return
	}
	var result diagnosisRunRecord
	if err != nil || json.Unmarshal(raw, &result) != nil || result.Version != 1 || result.TaskID != task || !validDiagnosisRun(result.Run) || !validDiagnosisRunResult(result.Run, result.Result) || result.SavedAt.IsZero() || !validStopReviewable(result) {
		writeErr(w, 503, "저장된 실행 종료 결과를 확인할 수 없습니다")
		return
	}
	result.ModelPreparation, err = readDiagnosisPreparationUsage(ctx, s.m.pg.DB, task)
	if err != nil {
		writeErr(w, 503, "저장된 모델 사용량을 확인할 수 없습니다")
		return
	}
	response := diagnosisRunResponse{diagnosisRunRecord: result}
	// 목표 결론을 못 읽어도 실행 기록은 보인다. 못 읽은 것은 '목표 없음'이 아니라 goals_unavailable로 따로 알린다.
	if goals, goalErr := readTaskGoalConclusions(ctx, s.m.pg.DB, task); goalErr != nil {
		log.Printf("[diagnosis-run] task %d 목표 결론을 읽지 못함: %v", task, goalErr)
		response.GoalsUnavailable = true
	} else {
		response.Goals = diagnosisRunGoalsOf(goals)
	}
	querySucceeded = true
	writeJSON(w, 200, response)
}

// diagnosisRunResponse는 저장된 실행 기록에 조회 때 읽은 목표 결론을 붙인 응답이다. 목표 결론은 저장 기록이 아니라 지금
// 그래프에서 읽는다(목표는 회차가 끝난 뒤 바뀌지 않는다). 화면이 '목표 달성'과 '판단 불가'를 가르는 근거다(#1139).
type diagnosisRunResponse struct {
	diagnosisRunRecord
	Goals            *diagnosisRunGoals `json:"goals,omitempty"`
	GoalsUnavailable bool               `json:"goals_unavailable,omitempty"`
}

// diagnosisRunGoals는 목표 결론별 수다. 달성은 계획자 판단, 미결은 프로그램이 이룰 수 없다고 닫은 목표(판단 불가),
// 열린 목표는 결론이 나지 않은 목표다. 미결 사유는 고정 어휘(test_accounts_unavailable·coverage_record_incomplete·coverage_check_unavailable·planner_no_direction·unknown)별 수다.
type diagnosisRunGoals struct {
	Total             int            `json:"total"`
	Met               int            `json:"met"`
	Unresolved        int            `json:"unresolved"`
	Open              int            `json:"open"`
	UnresolvedReasons map[string]int `json:"unresolved_reasons"`
	// UnresolvedCoverage는 시험 범위 반복 거절로 미결이 된 목표의 "시험하지 못한 것" 목록이다(작업 54, 최민준 #1240).
	UnresolvedCoverage []diagnosisRunCoverageGaps `json:"unresolved_coverage,omitempty"`
}

// diagnosisRunCoverageGaps는 미결 목표 하나(유형)와 그 목록이다.
type diagnosisRunCoverageGaps struct {
	Class string `json:"class"`
	agent.CoverageGapRecord
}

func diagnosisRunGoalsOf(goals []taskGoalConclusion) *diagnosisRunGoals {
	out := &diagnosisRunGoals{Total: len(goals), UnresolvedReasons: map[string]int{}}
	for _, g := range goals {
		switch g.state {
		case "met":
			out.Met++
		case db.GoalStateAbandoned:
			out.Unresolved++
			out.UnresolvedReasons[g.reason]++
			if g.gaps != nil {
				out.UnresolvedCoverage = append(out.UnresolvedCoverage, diagnosisRunCoverageGaps{Class: g.class, CoverageGapRecord: *g.gaps})
			}
		default:
			out.Open++
		}
	}
	return out
}

// goalDigests는 실행 기록에 실을 목표 SHA 사본이다(정하지 않았으면 nil).
// saveRunRecord는 이 감독자가 회차 시작 때 받은 목표 SHA·선언 객체 조회 틀로 회차 끝 기록을 쓴다.
func (s *FirstDiagnosisSupervisor) saveRunRecord(ctx context.Context, pool *sql.DB, task int64, state requestApprovalRunState, model *llmpolicy.OpenRouterUsage, result *diagnosis.RunResult, trusted []e2runner.TrustedResult) error {
	return saveDiagnosisRunRecordDeclared(ctx, pool, task, state, model, result, s.goalDigests(), s.declaredObjectPaths(), trusted)
}

func (s *FirstDiagnosisSupervisor) declaredObjectPaths() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.objectPaths...)
}

func (s *FirstDiagnosisSupervisor) goalDigests() *diagnosisGoalDigests {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.goal == nil {
		return nil
	}
	copy := *s.goal
	return &copy
}
