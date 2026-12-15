package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/Autumn-27/artex/candidateverify"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/llmpolicy"
	"github.com/Autumn-27/artex/report"
)

// selectedReviewRun은 사용자 선택형 재현 검증(접근통제 후속 검토 · 후보 세션)의 원본 회차가 될 수 있는 실행 종료 기록이다: 정상
// 완료, 또는 송신 마감까지 확인하고 근거 시도를 저장한 운영자 중지(StopDrained, 사용자 2026-12-15). 실패 · 마감 실패 · 끊긴 실행과
// 이 기록 전의 중지 회차는 받지 않는다.
func selectedReviewRun(run *report.DiagnosticRun) bool {
	return run != nil && run.VerificationVersion == diagnosisVerificationSelected &&
		(run.State == report.DiagnosticRunCompleted || run.State == report.DiagnosticRunCancelled && run.StopDrained)
}

// readDiagnosticRun은 저장된 실행 종료 기록의 상태·실행 결과를 보고서와 같은 스냅샷에서 읽는다(실행 결과 상태 값
// 계약 §5-5). 기록이 없으면 nil이다. v2 정책에 결속된 손상 기록은 오류로 거부한다.
// 이전 회차의 손상 기록은 기존의 상태 없음 표시를 유지한다.
func readDiagnosticRun(ctx context.Context, tx *sql.Tx, task int64) (*report.DiagnosticRun, error) {
	policy, policyErr := readDiagnosisVerificationPolicy(ctx, tx, task)
	if policyErr != nil {
		return nil, policyErr
	}
	var raw []byte
	var kind, nodeState string
	// A task owns its exploration. For v2, locate any completion record there
	// before validating its task/run binding, so damaged payload keys cannot
	// turn a completed run into a missing (running) record.
	v2 := policy != nil
	err := tx.QueryRowContext(ctx, `SELECT n.payload,n.kind,n.state FROM tasks t JOIN exploration_nodes n ON n.exploration_id=t.exploration_id WHERE t.id=$1 AND t.deleted_at IS NULL AND n.origin=$2 AND ($4 OR (n.kind='fact' AND n.state='confirmed' AND n.payload->>'task_id'=$3)) ORDER BY n.id DESC LIMIT 1`, task, diagnosisRunOrigin, strconv.FormatInt(task, 10), v2).Scan(&raw, &kind, &nodeState)
	if errors.Is(err, sql.ErrNoRows) {
		interrupted, interruptedErr := readDiagnosticInterrupted(ctx, tx, task)
		if interruptedErr != nil || interrupted != nil {
			return interrupted, interruptedErr
		}
		if policy != nil {
			return &report.DiagnosticRun{State: report.DiagnosticRunRunning, RunRef: policy.RunRef, VerificationVersion: policy.Version}, nil
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var record diagnosisRunRecord
	if kind != "fact" || nodeState != "confirmed" || json.Unmarshal(raw, &record) != nil || record.Version != 1 || record.TaskID != task || record.SavedAt.IsZero() || !validDiagnosisRun(record.Run) || !validDiagnosisRunResult(record.Run, record.Result) {
		if policy != nil {
			return nil, ErrFirstDiagnosisOutcome
		}
		return &report.DiagnosticRun{}, nil
	}
	state := record.Run.Outcome
	if record.Run.ClosureFailed {
		state = report.DiagnosticRunClosureFailed
	}
	run := &report.DiagnosticRun{State: state, RunRef: record.Run.RunRef, Result: record.Result}
	if policy != nil && (policy.RunRef != record.Run.RunRef || record.Verification == nil || record.Verification.Version != policy.Version) {
		return nil, ErrFirstDiagnosisOutcome
	}
	if record.Verification != nil && (record.Verification.Version == "passive/v1" || record.Verification.Version == diagnosisVerificationV2 || record.Verification.Version == diagnosisVerificationSelected) {
		if record.Verification.Version == diagnosisVerificationSelected &&
			(record.Verification.NonIDORConfirmed != 0 || record.Verification.NonIDORNegative != 0 ||
				record.Verification.VerificationPending != len(record.Verification.Candidates)) {
			return nil, ErrFirstDiagnosisOutcome
		}
		if record.Verification.ObservationsStored && (record.Verification.ObservationsCount <= 0 || record.Verification.ObservationsCount > candidateverify.MaxStoredObservationsV2 || !candidateVerificationDigest.MatchString(record.Verification.ObservationsDigest)) ||
			!record.Verification.ObservationsStored && (record.Verification.ObservationsCount != 0 || record.Verification.ObservationsDigest != "") {
			return nil, ErrFirstDiagnosisOutcome
		}
		// 중지 재현 검증 표시는 사용자 선택형 회차가 송신 마감까지 확인한 운영자 중지일 때만 맞다. 그 밖은 기록 손상이다.
		if record.Verification.StopReviewable && (record.Verification.Version != diagnosisVerificationSelected || !diagnosisStopDrained(record.Run)) {
			return nil, ErrFirstDiagnosisOutcome
		}
		run.StopDrained = record.Verification.StopReviewable
		run.VerificationVersion = record.Verification.Version
		run.VerificationSourceUnavailable = record.Verification.SourceUnavailable
		run.VerificationObservationsStored = record.Verification.ObservationsStored
		run.VerificationObservationsCount = record.Verification.ObservationsCount
		run.VerificationObservationsDigest = record.Verification.ObservationsDigest
		for _, row := range record.Verification.Candidates {
			if row.StoredReviewUnavailable && !record.Verification.ObservationsStored {
				return nil, ErrFirstDiagnosisOutcome
			}
			if record.Verification.Version == diagnosisVerificationV2 && !candidateverify.ValidSourcesV2(row.Result) {
				return nil, ErrFirstDiagnosisOutcome
			}
			if record.Verification.Version == diagnosisVerificationSelected &&
				(row.Result.Status != candidateverify.Insufficient || len(row.Result.Sources) != 0 || len(row.Result.Attempts) != 0 ||
					(row.Result.Reason != "selected_verification_required" && row.Result.Reason != "run_not_completed" && row.Result.Reason != "source_unavailable") || row.StoredReviewUnavailable) {
				return nil, ErrFirstDiagnosisOutcome
			}
			// 다른 계정 참조 없음 기록은 선택 검증 회차가 근거를 기다리는(selected_verification_required) 후보에만, 정한 값 하나로
			// 붙는다. 그 밖의 모양은 기록 손상이다.
			if row.CrossAccountReference != "" && (row.CrossAccountReference != crossAccountReferenceAbsent ||
				record.Verification.Version != diagnosisVerificationSelected || row.Result.Reason != "selected_verification_required") {
				return nil, ErrFirstDiagnosisOutcome
			}
			// 주장 요청 까닭 기록도 같은 자리에만, 정한 값 가운데 하나로 붙는다. 다른 계정 참조 없음과 함께 붙으면 기록 손상이다.
			if row.FunctionClaim != "" && (!validFunctionClaimRecord(row.FunctionClaim) || row.CrossAccountReference != "" ||
				record.Verification.Version != diagnosisVerificationSelected || row.Result.Reason != "selected_verification_required") {
				return nil, ErrFirstDiagnosisOutcome
			}
			// 그 밖 까닭 기록(작업 73 A3)도 같은 자리에만, 정한 값 가운데 하나로, 앞 두 까닭이 없을 때만 붙는다.
			if row.PreparationGap != "" && (!candidateverify.ValidPreparationGap(row.PreparationGap) || row.CrossAccountReference != "" || row.FunctionClaim != "" ||
				record.Verification.Version != diagnosisVerificationSelected || row.Result.Reason != "selected_verification_required") {
				return nil, ErrFirstDiagnosisOutcome
			}
			run.CandidateAssessments = append(run.CandidateAssessments, report.CandidateAssessment{StoredReviewUnavailable: row.StoredReviewUnavailable, CandidateID: row.CandidateID, EvidenceDigest: row.EvidenceDigest, Status: row.Result.Status, Reason: row.Result.Reason, AttemptRefs: append([]string(nil), row.Result.Attempts...), Sources: append([]candidateverify.SourceV2(nil), row.Result.Sources...),
				CrossAccountReferenceAbsent: row.CrossAccountReference == crossAccountReferenceAbsent, FunctionClaimUnavailable: row.FunctionClaim, PreparationGap: row.PreparationGap})
		}
	}
	return run, nil
}

// readDiagnosticInterrupted는 종료 기록이 없는 작업의 끊김 표지(ReleaseInterruptedFirstDiagnosisTasks)를 읽는다. 표지가
// 없으면 nil(종료 기록 없음)이고, 형식이 맞지 않으면 상태 없는 값(확인할 수 없음)이다. 진행 중이나 완료로 바꾸지 않는다.
func readDiagnosticInterrupted(ctx context.Context, tx *sql.Tx, task int64) (*report.DiagnosticRun, error) {
	var raw []byte
	err := tx.QueryRowContext(ctx, `SELECT n.payload FROM tasks t JOIN exploration_nodes n ON n.exploration_id=t.exploration_id WHERE t.id=$1 AND t.deleted_at IS NULL AND n.kind='fact' AND n.state='confirmed' AND n.origin=$2 AND n.payload->>'task_id'=$3 ORDER BY n.id DESC LIMIT 1`, task, FirstDiagnosisInterruptedOrigin, strconv.FormatInt(task, 10)).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var record firstDiagnosisInterruptedRecord
	if json.Unmarshal(raw, &record) != nil || record.Version != 1 || record.TaskID != task || record.Reason != FirstDiagnosisInterruptedReason || record.RecordedAt.IsZero() {
		return &report.DiagnosticRun{}, nil
	}
	return &report.DiagnosticRun{State: report.DiagnosticRunInterrupted}, nil
}

// 저장된 준비·실행 정산을 출처별로 표시한다. 두 단계를 합산하거나 미확정 비용을 0으로 단정하지 않는다.
func readDiagnosticModelAccounting(ctx context.Context, tx *sql.Tx, task int64) ([]report.DiagnosticModelAccounting, error) {
	preparation, err := readDiagnosisPreparationUsage(ctx, tx, task)
	if err != nil {
		return nil, err
	}
	project := func(phase, phaseText string, usage llmpolicy.OpenRouterUsage) (report.DiagnosticModelAccounting, error) {
		if usage.Requests <= 0 || usage.Errors < 0 || usage.Errors > usage.Requests || usage.InputTokens < 0 || usage.OutputTokens < 0 || usage.CostMicros < 0 {
			return report.DiagnosticModelAccounting{}, ErrFirstDiagnosisOutcome
		}
		costText := "0 또는 미확인"
		if usage.CostMicros > 0 {
			costText = fmt.Sprintf("$%d.%06d", usage.CostMicros/1_000_000, usage.CostMicros%1_000_000)
		}
		return report.DiagnosticModelAccounting{Phase: phase, PhaseText: phaseText, Requests: usage.Requests, Errors: usage.Errors,
			InputTokens: usage.InputTokens, OutputTokens: usage.OutputTokens, CostMicros: usage.CostMicros, CostText: costText}, nil
	}
	out := make([]report.DiagnosticModelAccounting, 0, len(preparation)+1)
	for _, entry := range preparation {
		result := "실패"
		if entry.Succeeded {
			result = "성공"
		}
		phaseText := fmt.Sprintf("준비 (%s · 준비 작업 %s)", entry.SavedAt.UTC().Format(time.RFC3339Nano), result)
		row, err := project("preparation", phaseText, entry.Usage)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	var raw []byte
	err = tx.QueryRowContext(ctx, `SELECT n.payload FROM tasks t JOIN exploration_nodes n ON n.exploration_id=t.exploration_id WHERE t.id=$1 AND t.deleted_at IS NULL AND n.kind='fact' AND n.state='confirmed' AND n.origin=$2 AND n.payload->>'task_id'=$3 ORDER BY n.id DESC LIMIT 1`, task, diagnosisRunOrigin, strconv.FormatInt(task, 10)).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	var record diagnosisRunRecord
	if json.Unmarshal(raw, &record) != nil || record.Version != 1 || record.TaskID != task || record.SavedAt.IsZero() || !validDiagnosisRun(record.Run) || !validDiagnosisRunResult(record.Run, record.Result) {
		return nil, ErrFirstDiagnosisOutcome
	}
	if record.Model != nil && record.Model.Requests == 0 && (record.Model.Errors != 0 || record.Model.InputTokens != 0 || record.Model.OutputTokens != 0 || record.Model.CostMicros != 0) {
		return nil, ErrFirstDiagnosisOutcome
	}
	if record.Model != nil && record.Model.Requests < 0 {
		return nil, ErrFirstDiagnosisOutcome
	}
	if record.Model != nil && record.Model.Requests > 0 {
		row, err := project("execution", "진단", *record.Model)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, nil
}

type diagnosticScopeContext struct{}
type diagnosticScopeValue struct {
	task  string
	scope diagnosisprep.Scope
}

// 비공개 preparation의 AuthorizeTask 결과만 이 문맥을 설정한다. HTTP 입력에서는 받지 않는다.
func WithDiagnosticReportScope(ctx context.Context, task string, scope diagnosisprep.Scope) context.Context {
	scope.PathPrefixes = append([]string(nil), scope.PathPrefixes...)
	scope.Methods = append([]string(nil), scope.Methods...)
	if scope.Model != nil {
		model := *scope.Model
		scope.Model = &model
	}
	return context.WithValue(ctx, diagnosticScopeContext{}, diagnosticScopeValue{task: task, scope: scope})
}
func readDiagnosticOverview(ctx context.Context, tx *sql.Tx, task int64, out *report.DiagnosticReport) error {
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(name,''),created_at FROM tasks WHERE id=$1 AND deleted_at IS NULL`, task).Scan(&out.TaskTitle, &out.TaskCreatedAt); err != nil {
		return err
	}
	if v, ok := ctx.Value(diagnosticScopeContext{}).(diagnosticScopeValue); ok && v.task == strconv.FormatInt(task, 10) {
		scope := v.scope
		out.ApprovedScope = &scope
	}
	run, err := readDiagnosticRun(ctx, tx, task)
	if err != nil {
		return err
	}
	out.Run = run
	goals, err := readTaskGoalConclusions(ctx, tx, task)
	if err != nil {
		return err
	}
	out.Goals = reportGoals(goals)
	out.ModelAccounting, err = readDiagnosticModelAccounting(ctx, tx, task)
	if err != nil {
		return err
	}
	var readable bool
	if err := tx.QueryRowContext(ctx, `SELECT CASE WHEN to_regclass('llm_usage') IS NULL THEN false ELSE has_table_privilege(current_user,to_regclass('llm_usage'),'SELECT') END`).Scan(&readable); err != nil {
		return err
	}
	out.ModelRecordState = "storage_unavailable"
	if !readable {
		return nil
	}
	out.ModelRecordState = "not_recorded"
	rows, err := tx.QueryContext(ctx, `SELECT COALESCE(model,''),COALESCE(worker,''),count(*),count(*) OVER() FROM llm_usage WHERE task_id=$1 GROUP BY model,worker ORDER BY model,worker LIMIT $2`, strconv.FormatInt(task, 10), report.MaxDiagnosticModelRecords)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var model, worker string
		var n, total int64
		if err := rows.Scan(&model, &worker, &n, &total); err != nil {
			return err
		}
		if total > report.MaxDiagnosticModelRecords {
			out.ModelRecordsOmitted = total - report.MaxDiagnosticModelRecords
		}
		out.ModelRecords = append(out.ModelRecords, report.DiagnosticModelRecord{Model: model, Worker: worker, Records: n})
		out.ModelRecordState = "recorded"
	}
	return rows.Err()
}
