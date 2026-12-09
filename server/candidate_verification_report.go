package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/report"
)

var errCandidateVerificationHistory = errors.New("candidate verification history invalid")

// 완료 보고서는 같은 PostgreSQL snapshot에서 최근 요청의 처리 상태만 투영한다(접근통제 후속 검토 e3/v1은 대상을 실제로 다시 본
// 마지막 시도가 현재 판정이다 — currentAccessReviewAttempt). 최초 자동 판정과 원본 종료 기록을 덮어쓰지 않는다.
func attachLatestCandidateVerifications(ctx context.Context, tx *sql.Tx, taskID int64, candidates []db.DiagnosticReportCandidate, automatic map[int64]report.CandidateAssessment, out *report.DiagnosticReport) error {
	byID := make(map[int64]db.DiagnosticReportCandidate, len(candidates))
	entryIndex := make(map[int64]int, len(candidates))
	for _, row := range candidates {
		if _, exists := byID[row.Candidate.ID]; exists {
			return errCandidateVerificationHistory
		}
		byID[row.Candidate.ID] = row
	}
	for i, entry := range out.Entries {
		if entry.Kind != "candidate" {
			continue
		}
		var id int64
		if _, err := fmt.Sscanf(entry.ID, "candidate-%d", &id); err != nil || id <= 0 {
			return errCandidateVerificationHistory
		}
		entryIndex[id] = i
	}
	rows, err := tx.QueryContext(ctx, `SELECT q.id,q.candidate_id,q.request_key,q.method,q.original_evidence_digest,q.original_evidence_version,q.original_run_ref,q.requested_at,e.step,e.process_state,e.verdict,e.reason,e.sources,e.sources_digest,e.rule_version,e.execution_ref,e.approval_ref,e.event_at,e.e3_target_observed,e.e3_result,p.plan,p.plan_digest,d.decision,d.plan_digest,x.followup_task_id,x.run_ref
FROM (SELECT DISTINCT ON (candidate_id) * FROM diagnostic_candidate_verification_requests WHERE task_id=$1 ORDER BY candidate_id,id DESC) q
LEFT JOIN LATERAL (SELECT * FROM diagnostic_candidate_verification_events WHERE request_id=q.id ORDER BY step DESC LIMIT 1) e ON true
LEFT JOIN diagnostic_candidate_verification_plans p ON p.request_id=q.id
LEFT JOIN diagnostic_candidate_verification_decisions d ON d.request_id=q.id
LEFT JOIN diagnostic_candidate_verification_executions x ON x.request_id=q.id AND x.plan_digest=p.plan_digest
ORDER BY q.candidate_id LIMIT $2`, taskID, report.MaxFindings+1)
	if err != nil {
		return err
	}
	type pendingVerification struct {
		row     candidateVerificationAttempt
		step    int
		binding candidateVerificationBinding
	}
	pending := make([]pendingVerification, 0)
	count := 0
	for rows.Next() {
		count++
		if count > report.MaxFindings {
			rows.Close()
			return report.ErrExportBlocked
		}
		row, step, binding, err := scanCandidateVerificationAttempt(rows)
		if err != nil {
			rows.Close()
			return err
		}
		pending = append(pending, pendingVerification{row, step, binding})
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, item := range pending {
		row, step, binding := item.row, item.step, item.binding
		var candidateID int64
		if _, err := fmt.Sscanf(row.CandidateID, "%d", &candidateID); err != nil {
			return errCandidateVerificationHistory
		}
		candidateRow, found := byID[candidateID]
		assessment, assessed := automatic[candidateID]
		index, included := entryIndex[candidateID]
		if !found || !included || !assessed || candidateRow.Unavailable ||
			!validStoredAutomaticCandidateAssessment(candidateRow.Candidate, assessment) ||
			validateCandidateVerificationAttempt(row, step, binding, candidateRow.Candidate, assessment) != nil ||
			validateCandidateActiveEvidence(ctx, tx, row, binding, candidateRow.Candidate) != nil ||
			validateCandidateLLMEvidence(ctx, tx, row, binding) != nil {
			return errCandidateVerificationHistory
		}
		// 접근통제 후속 검토는 대상을 실제로 다시 본 시도(결정 시도)만 현재 판정을 바꾼다. 최근 요청이 관찰 없이 끝났거나 진행 중이면
		// 앞선 결정 시도를 현재 판정으로 투영하고 최근 요청은 따로 남긴다(팀 결정 2026-12-02).
		var accessRetry, accessPrevious *report.DiagnosticAccessAttempt
		if row.Method == AccessReviewMethod {
			current, err := currentAccessReviewAttempt(ctx, tx, taskID, candidateID, row, step, binding, candidateRow.Candidate, assessment)
			if errors.Is(err, ErrAccessReview) {
				return errCandidateVerificationHistory
			}
			if err != nil {
				return err
			}
			row, step, binding = current.row, current.step, current.binding
			accessRetry, accessPrevious = current.retry, current.previous
		}
		var analysis *candidateAnalysisView
		var answers []candidateBusinessAnswer
		var session *candidateSessionSummary
		if row.Method == candidateSessionMethod {
			var readErr error
			session, readErr = readCandidateSessionSummary(ctx, tx, row)
			if readErr != nil || (row.Latest.State == "completed") != (session.Final != nil) {
				return errCandidateVerificationHistory
			}
		}
		if row.Method == "llm/v1" {
			requestID, parseErr := strconv.ParseInt(row.ID, 10, 64)
			if parseErr != nil {
				return errCandidateVerificationHistory
			}
			var readErr error
			analysis, readErr = readCandidateAnalysis(ctx, tx, requestID, candidateID)
			if readErr != nil || (step >= 3 && !(step == 3 && row.Latest.State != "analysis_ready")) != (analysis != nil) {
				return errCandidateVerificationHistory
			}
			if row.LLMPlan != nil && (analysis == nil || !candidateLLMPlanMatchesAnalysis(*row.LLMPlan, *analysis)) {
				return errCandidateVerificationHistory
			}
			if analysis != nil {
				answers, readErr = readCandidateBusinessAnswers(ctx, tx, requestID, *analysis)
				if readErr != nil {
					return errCandidateVerificationHistory
				}
			}
			row.Final, readErr = readCandidateFinalVerdict(ctx, tx, row, binding, candidateRow.Candidate)
			if readErr != nil || (row.Latest.State == "completed") != (row.Final != nil) {
				return errCandidateVerificationHistory
			}
		}
		verdict := ""
		if row.Latest.Verdict != nil {
			verdict = *row.Latest.Verdict
		}
		latest := &report.DiagnosticLatestVerification{
			State: row.Latest.State, Verdict: verdict, Reason: row.Latest.Reason,
			Method: row.Method, EvidenceDigest: row.OriginalDigest, RequestedAt: row.RequestedAt,
			AccessRetry: accessRetry, AccessPrevious: accessPrevious, AccessResult: row.Latest.AccessResult.report(),
		}
		if row.Method == "llm/v1" || row.Method == candidateSessionMethod {
			latest.Verdict = displayModelVerdict(verdict)
		}
		if session != nil {
			byIndex := make(map[int]candidateBusinessAnswer, len(session.Answers))
			for _, answer := range session.Answers {
				byIndex[answer.QuestionIndex] = answer
			}
			for i, question := range session.Questions {
				item := report.DiagnosticBusinessQuestion{QuestionIndex: i + 1, Question: question}
				if answer, found := byIndex[i+1]; found {
					item.Answer, item.Answered, item.AnsweredAt = answer.Answer, true, answer.AnsweredAt
				}
				latest.BusinessQuestions = append(latest.BusinessQuestions, item)
			}
		}
		if analysis != nil {
			byIndex := make(map[int]candidateBusinessAnswer, len(answers))
			for _, answer := range answers {
				byIndex[answer.QuestionIndex] = answer
			}
			for i, question := range analysis.Proposal.BusinessQuestions {
				item := report.DiagnosticBusinessQuestion{QuestionIndex: i + 1, Question: question}
				if answer, found := byIndex[i+1]; found {
					item.Answer, item.Answered, item.AnsweredAt = answer.Answer, true, answer.AnsweredAt
				}
				latest.BusinessQuestions = append(latest.BusinessQuestions, item)
			}
		}
		entry := &out.Entries[index]
		var latestID int64
		if _, err := fmt.Sscanf(row.ID, "%d", &latestID); err != nil || latestID <= 0 {
			return errCandidateVerificationHistory
		}
		// A later stored review or failed run does not erase a prior sealed
		// confirmation. Read and validate the previous completed active event,
		// then display it separately from the most recent attempt.
		var superseded bool
		earlier, earlierStep, earlierBinding, earlierErr := scanCandidateVerificationAttempt(tx.QueryRowContext(ctx, priorCandidateVerdictSQL, taskID, candidateID, latestID), &superseded)
		if earlierErr != nil && !errors.Is(earlierErr, sql.ErrNoRows) {
			return errCandidateVerificationHistory
		}
		if earlierErr == nil {
			if err := validateCandidateVerificationAttempt(earlier, earlierStep, earlierBinding, candidateRow.Candidate, assessment); err != nil {
				return errCandidateVerificationHistory
			}
			if earlier.Latest.Verdict == nil {
				return errCandidateVerificationHistory
			}
			switch earlier.Method {
			case "active/v1":
				if validateCandidateActiveEvidence(ctx, tx, earlier, earlierBinding, candidateRow.Candidate) != nil {
					return errCandidateVerificationHistory
				}
			case "llm/v1":
				var err error
				earlier.Final, err = readCandidateFinalVerdict(ctx, tx, earlier, earlierBinding, candidateRow.Candidate)
				if err != nil || earlier.Final == nil {
					return errCandidateVerificationHistory
				}
			case candidateSessionMethod:
				summary, err := readCandidateSessionSummary(ctx, tx, earlier)
				if err != nil || summary.Final == nil {
					return errCandidateVerificationHistory
				}
			default:
				return errCandidateVerificationHistory
			}
			latest.EarlierSuperseded = superseded
			latest.EarlierVerdict, latest.EarlierReason, latest.EarlierRequestedAt = *earlier.Latest.Verdict, earlier.Latest.Reason, earlier.RequestedAt
			if earlier.Method == "llm/v1" || earlier.Method == candidateSessionMethod {
				latest.EarlierVerdict = displayModelVerdict(latest.EarlierVerdict)
			}
			var refs []candidateVerificationSourceRef
			if json.Unmarshal(earlier.Latest.Sources, &refs) != nil || len(refs) < 2 || len(refs) > 8 {
				return errCandidateVerificationHistory
			}
			for _, ref := range refs {
				latest.EarlierSources = append(latest.EarlierSources, report.DiagnosticVerificationSourceRef{CallRef: ref.CallRef, AttemptRef: ref.AttemptRef, ObservationDigest: ref.ObservationDigest})
			}
		}
		if row.Method == "active/v1" {
			latest.InitialVerdict, latest.InitialReason = assessment.Status, assessment.Reason
		}
		activeRow := row
		applyActive := row.Method == "active/v1" && row.Latest.State == "completed"
		if row.Method == "stored/v1" && earlierErr == nil && earlier.Method == "active/v1" && !latest.EarlierSuperseded {
			activeRow, applyActive = earlier, true
		}
		if applyActive {
			var refs []candidateVerificationSourceRef
			if err := json.Unmarshal(activeRow.Latest.Sources, &refs); err != nil {
				return errCandidateVerificationHistory
			}
			if row.Method == "active/v1" {
				for _, ref := range refs {
					latest.Sources = append(latest.Sources, report.DiagnosticVerificationSourceRef{
						CallRef: ref.CallRef, AttemptRef: ref.AttemptRef, ObservationDigest: ref.ObservationDigest,
					})
				}
			}
			entry.AssessmentStatus, entry.AssessmentReason = *activeRow.Latest.Verdict, activeRow.Latest.Reason
			switch *activeRow.Latest.Verdict {
			case "confirmed":
				entry.Outcome, entry.Verification = "confirmed", "active_observation_v1"
				entry.Severity, entry.SeveritySource, entry.SeverityRationale = "info", "", ""
				if candidateRow.Candidate.VerificationClaim == "html_nosniff_missing" {
					entry.Title = "HTML 문서 보안 헤더 누락"
					entry.Summary = "사용자가 승인한 추가 검증에서 동일한 정확한 HTML 경로를 독립적으로 두 번 조회해 X-Content-Type-Options: nosniff 설정 누락을 확인했습니다. 악용 가능성은 별도 판단 대상입니다."
					entry.Remediation = "해당 HTML 응답에 X-Content-Type-Options: nosniff를 설정하고 배포 범위를 확인하세요."
					entry.Report = "수정 후 해당 경로의 정상 HTML 응답에서 nosniff 헤더가 일관되게 반환되는지 확인하세요."
				} else {
					entry.Title = "Server 응답 헤더의 버전 노출"
					entry.Summary = "사용자가 승인한 추가 검증에서 동일한 정확한 경로의 독립 응답 두 건에서 Server 헤더의 소프트웨어 버전 표기를 확인했습니다. 해당 버전의 취약성은 주장하지 않습니다."
					entry.Remediation = "Server 응답 헤더에서 상세 버전 표기를 제거할지 운영 정책에 따라 검토하고 설정을 적용하세요."
					entry.Report = "수정 후 해당 경로의 정상 응답에서 Server 헤더에 상세 버전이 남지 않는지 확인하세요."
				}
			case "negative":
				entry.Outcome = "negative"
			case "insufficient":
				entry.Outcome = "review"
			default:
				return errCandidateVerificationHistory
			}
		}
		if row.Method == "llm/v1" && row.Final != nil {
			latest.Final = &report.DiagnosticFinalReview{Claim: row.Final.Claim, NormalExplanation: row.Final.NormalExplanation,
				Reason: row.Final.Reason, Limitations: row.Final.Limitations, Remediation: row.Final.Remediation,
				VerificationCriteria: row.Final.VerificationCriteria}
			entry.AssessmentStatus, entry.AssessmentReason = displayModelVerdict(row.Final.Verdict), "selected_model_evidence_checked"
			entry.Summary = row.Final.Claim + "\n" + row.Final.Reason
			entry.Remediation = row.Final.Remediation
			entry.Report = row.Final.VerificationCriteria
			latest.Sources = make([]report.DiagnosticVerificationSourceRef, 0, len(row.Final.Sources))
			for _, ref := range row.Final.Sources {
				latest.Sources = append(latest.Sources, report.DiagnosticVerificationSourceRef{CallRef: ref.CallRef,
					AttemptRef: ref.AttemptRef, ObservationDigest: ref.ObservationDigest})
			}
			switch row.Final.Verdict {
			case "confirmed":
				entry.Outcome, entry.Verification = "model_supported", "selected_model_review_v1"
			case "negative":
				entry.Outcome = "model_refuted"
			case "insufficient":
				entry.Outcome = "review"
			default:
				return errCandidateVerificationHistory
			}
		}
		if session != nil && session.Final != nil {
			// 세션 결론도 모델 권고다. 게이트를 지난 판정(final.Verdict)만 항목 판정으로 투영하고, 모델 원래 판정은 보고서에 따로 싣지 않는다.
			final := session.Final
			latest.Final = &report.DiagnosticFinalReview{Claim: final.Claim, NormalExplanation: final.NormalExplanation,
				Reason: final.Reason, Limitations: final.Limitations, Remediation: final.Remediation,
				VerificationCriteria: final.VerificationCriteria}
			entry.AssessmentStatus, entry.AssessmentReason = displayModelVerdict(final.Verdict), "selected_model_evidence_checked"
			entry.Summary = final.Claim + "\n" + final.Reason
			if final.Remediation != "" {
				entry.Remediation = final.Remediation
			}
			if final.VerificationCriteria != "" {
				entry.Report = final.VerificationCriteria
			}
			latest.Sources = make([]report.DiagnosticVerificationSourceRef, 0, len(final.Sources))
			for _, ref := range final.Sources {
				latest.Sources = append(latest.Sources, report.DiagnosticVerificationSourceRef{CallRef: ref.CallRef,
					AttemptRef: ref.AttemptRef, ObservationDigest: ref.ObservationDigest})
			}
			switch final.Verdict {
			case "confirmed":
				entry.Outcome, entry.Verification = "model_supported", "selected_model_review_v1"
			case "negative":
				entry.Outcome = "model_refuted"
			case "insufficient":
				entry.Outcome = "review"
			default:
				return errCandidateVerificationHistory
			}
		}
		if row.Method == AccessReviewMethod {
			if err := projectAccessReview(ctx, tx, row.ID, row.Latest.State, verdict, row.Latest.Reason, assessment, entry, latest); err != nil {
				return errCandidateVerificationHistory
			}
		}
		entry.LatestVerification = latest
	}
	return nil
}

// LLM conclusions are recommendations, never program or E3 confirmations.
func displayModelVerdict(verdict string) string {
	switch verdict {
	case "confirmed":
		return "model_supported"
	case "negative":
		return "model_refuted"
	default:
		return verdict
	}
}

// Return the last decisive verdict and whether a newer active request
// supersedes it. A failed or inconclusive request can only set the latter.
const priorCandidateVerdictSQL = `SELECT q.id,q.candidate_id,q.request_key,q.method,q.original_evidence_digest,q.original_evidence_version,q.original_run_ref,q.requested_at,e.step,e.process_state,e.verdict,e.reason,e.sources,e.sources_digest,e.rule_version,e.execution_ref,e.approval_ref,e.event_at,e.e3_target_observed,e.e3_result,p.plan,p.plan_digest,d.decision,d.plan_digest,x.followup_task_id,x.run_ref,
EXISTS (SELECT 1 FROM diagnostic_candidate_verification_requests newer
        WHERE newer.task_id=q.task_id AND newer.candidate_id=q.candidate_id AND newer.method IN ('active/v1','llm/v1','llm/v2') AND newer.id>q.id AND newer.id<$3)
FROM diagnostic_candidate_verification_requests q
JOIN LATERAL (SELECT * FROM diagnostic_candidate_verification_events WHERE request_id=q.id ORDER BY step DESC LIMIT 1) e ON e.process_state='completed' AND e.verdict IN ('confirmed','negative')
LEFT JOIN diagnostic_candidate_verification_plans p ON p.request_id=q.id
LEFT JOIN diagnostic_candidate_verification_decisions d ON d.request_id=q.id AND d.plan_digest=p.plan_digest
LEFT JOIN diagnostic_candidate_verification_executions x ON x.request_id=q.id AND x.plan_digest=p.plan_digest
WHERE q.task_id=$1 AND q.candidate_id=$2 AND q.id<$3 AND q.method IN ('active/v1','llm/v1','llm/v2')
ORDER BY q.id DESC LIMIT 1`
