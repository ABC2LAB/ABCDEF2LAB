package report

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Autumn-27/artex/diagnosisflow"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/remediation"
	"github.com/Autumn-27/artex/reportcapture"
	"github.com/Autumn-27/artex/reproduction"
	"html/template"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const MaxDiagnosticReportBytes = 16 << 20

// 이미지에는 별도 예산을 적용하며 생략하더라도 텍스트 내보내기는 보존한다.
const MaxDiagnosticCaptureBytes = 4 << 20
const MaxDiagnosticExportBytes = MaxDiagnosticReportBytes + MaxDiagnosticCaptureBytes
const MaxDiagnosticModelRecords = 64

// MaxWorkflowApprovals는 보고서에 싣는 저장 승인 이력의 상한이다.
const MaxWorkflowApprovals = 100

// DiagnosticReport는 선택한 task의 저장 결과만 표현한다. 판정과 처리 상태는 별개다.
type WorkflowApproval struct{ Method, Path, State, ExecutionState, Attempt string }
type DiagnosticModelRecord struct {
	Model, Worker string
	Records       int64
}
type DiagnosticModelAccounting struct {
	Phase, PhaseText, CostText                              string
	Requests, Errors, InputTokens, OutputTokens, CostMicros int64
}

type DiagnosticProductConfirmation struct {
	VerdictID, ResourceType string
	EvidenceCalls           int
	SealUnconfirmedReason   string
	// OracleReasons는 그 판정의 오라클 사유다. 인증 없이 열림 사유가 있으면 BOLA가 아니라 그 분류로 센다(AccessClassShown).
	OracleReasons []string
}

// DiagnosticRemediationFollowup is a current, read-only projection of a later
// program run. It does not change the original E③ verdict or its counts.
type DiagnosticRemediationFollowup struct {
	EntryID         string `json:"entry_id"`
	RequestID       int64  `json:"request_id"`
	State           string `json:"state"`
	Outcome         string `json:"outcome"`
	Reason          string `json:"reason"`
	PreviousOutcome string `json:"previous_outcome"`
	Stale           bool   `json:"stale"`
}
type DiagnosticReport struct {
	SourceFailures        int
	TaskTitle             string
	TaskCreatedAt         time.Time
	ApprovedScope         *diagnosisprep.Scope
	ModelRecords          []DiagnosticModelRecord
	ModelAccounting       []DiagnosticModelAccounting
	ModelRecordState      string
	ModelRecordsOmitted   int64
	Workflow              *diagnosisflow.Snapshot
	WorkflowApprovals     []WorkflowApproval
	WorkflowApprovalTotal int64
	// Run은 저장된 실행 종료 기록이다(없으면 nil). RunText는 PrepareDiagnostic이 채우는 요약 한 줄이다.
	Run     *DiagnosticRun
	RunText string
	// Goals는 작업 목표의 결론별 수다(없으면 nil). GoalText는 PrepareDiagnostic이 채우는 요약 한 줄이고, GoalGaps는 미결 목표의
	// 시험하지 못한 것 목록이다(DiagnosticCoverageGapSections).
	Goals                                             *DiagnosticGoals
	GoalText                                          string
	GoalGaps                                          []DiagnosticGapSection
	TaskID                                            int64
	GeneratedAt                                       time.Time
	Entries                                           []DiagnosticEntry
	ProductConfirmed                                  []DiagnosticProductConfirmation
	RemediationFollowups                              []DiagnosticRemediationFollowup
	ProductSuspected, ProductUndecidable              int
	ProductUnverified                                 int
	ProductSourceUnavailable                          int
	ProductUnreadable                                 int
	ProductSealUnconfirmed                            int
	Confirmed, Review, NotExecuted, Unknown, Negative int
	ModelSupported, ModelRefuted                      int
	Suspected, Inconclusive, Unsupported              int
	BySeverity, ByType                                map[string]int
	// AccessClassCounts는 접근통제 분류(D4)별 원본 후보 수다. 원본 후보 하나를 한 번만 센다(PrepareDiagnostic이 채운다).
	AccessClassCounts []DiagnosticAccessClassCount
	// FollowupOf는 이 작업이 사용자 선택형 후속 검토 작업일 때 그 원본 후보다(판정은 원본 보고서에서 센다).
	FollowupOf *DiagnosticFollowupOrigin
}

// BusinessRuleReview는 저장 관찰에 대한 업무 규칙 검토 안내다.
type BusinessRuleReview struct {
	Status      string `json:"status"`
	Reason      string `json:"reason"`
	Observation string `json:"observation"`
	Question    string `json:"question"`
}

type DiagnosticEntry struct {
	BusinessRuleReview                                        *BusinessRuleReview
	LatestVerification                                        *DiagnosticLatestVerification
	Steps                                                     []reproduction.Step
	StepsTruncated                                            bool
	SourceLoadFailed                                          bool
	CurrentSource                                             *remediation.Input
	ID, Kind, Run                                             string
	IntentID                                                  int64
	Title, VulnClass, Severity, Status, Verification, Outcome string
	AssessmentStatus, AssessmentReason                        string
	SeveritySource, SeverityRationale                         string
	Summary, Remediation, Evidence                            string
	EvidenceVersion                                           int64
	Digest                                                    string
	ObservedAt                                                time.Time
	Report                                                    string
	RemediationArtifactID                                     int64
	RemediationCreatedAt                                      time.Time
	RemediationStale                                          bool
	RemediationBundle                                         *remediation.Bundle
	RemediationSource                                         *remediation.Input
	Stale, Truncated                                          bool
	// LanguageMixed는 모델이 쓴 이름·설명·조치·근거에 한자·가나가 섞인 채 저장된 후보다(다시 쓰게 했지만 남음, 2026-11-24).
	LanguageMixed bool
	// Access는 접근통제 후보의 분류 하나(D4)이고, AccessReview는 사용자가 고른 후속 검토(e3/v1)가 실제로 연 실행의 결속·적용 정책이다.
	Access       *DiagnosticAccessClass
	AccessReview *DiagnosticAccessReview
	// ClaimedRequest는 후보를 낸 모델이 "이 후보는 이 요청에 관한 것"이라고 적은 메서드·실제 경로이고(후보 주장 칸), OriginalRequest는
	// 후속 검토가 시험 대상으로 쓰는 저장 원본 관찰 하나의 메서드·경로다. 없으면 빈 값이다(호출의 다른 요청으로 채우지 않는다).
	// 표시일 뿐 판정 입력이 아니다. 평가 채점이 후보가 가리킨 요청을 이 두 칸에서 읽는다.
	ClaimedRequest, OriginalRequest string
	// OriginalPickReason은 세션 없는 시도를 지목한 후보에서 귀속 원본을 고른 까닭이다. 판정 입력은 아니다.
	OriginalPickReason string
}

// DiagnosticLatestVerification은 원본 자동 판정과 구별되는 최근 사용자 요청의
// 처리 상태다. 최초 판정과 종료 기록의 수치를 변경하지 않는다.
type DiagnosticLatestVerification struct {
	State, Verdict, Reason, Method, EvidenceDigest string
	InitialVerdict, InitialReason                  string
	Sources                                        []DiagnosticVerificationSourceRef
	RequestedAt                                    time.Time
	EarlierVerdict, EarlierReason                  string
	EarlierSuperseded                              bool
	EarlierSources                                 []DiagnosticVerificationSourceRef
	EarlierRequestedAt                             time.Time
	BusinessQuestions                              []DiagnosticBusinessQuestion
	Final                                          *DiagnosticFinalReview
	// AccessRetry·AccessPrevious는 e3/v1 전용이다. 이 구조가 접근통제 후속 검토의 현재 판정 근거 시도(결정 시도)일 때, AccessRetry는
	// 그 뒤 대상을 다시 보지 못하고 끝났거나 아직 진행 중인 최근 시도(현재 판정을 바꾸지 않음)이고 AccessPrevious는 그 앞의 마지막
	// 결정 시도(이후 결정 시도로 현재 집계에서 빠짐)다(계약 selected-access-review §6, 팀 결정 2026-12-02).
	AccessRetry, AccessPrevious *DiagnosticAccessAttempt
	// AccessResult는 e3/v1 완료 기록에 함께 남긴 E③ 결과 요약이다(결정안 §5). 이 칸이 생기기 전 완료·후보 미연결 완료는 nil이다.
	AccessResult *DiagnosticAccessResult
}

type DiagnosticFinalReview struct {
	Claim, NormalExplanation, Reason, Limitations, Remediation, VerificationCriteria string
}

type DiagnosticBusinessQuestion struct {
	QuestionIndex int
	Question      string
	Answer        string
	Answered      bool
	AnsweredAt    time.Time
}

type DiagnosticVerificationSourceRef struct {
	CallRef, AttemptRef, ObservationDigest string
}

var diagnosticID = regexp.MustCompile(`^(candidate|finding|verdict)-[1-9][0-9]*$`)

// WorkflowApprovalSummary는 승인 이력 일부만 실었을 때 저장된 전체 건수와 표시 건수를 알린다.
func (r DiagnosticReport) WorkflowApprovalSummary() string {
	if r.WorkflowApprovalTotal <= int64(len(r.WorkflowApprovals)) {
		return ""
	}
	return fmt.Sprintf("승인 이력 %d건 중 앞 %d건을 표시합니다.", r.WorkflowApprovalTotal, len(r.WorkflowApprovals))
}

// 템플릿 자동 이스케이프만 사용하며 링크·스크립트·외부 리소스를 만들지 않는다.
func PrepareDiagnostic(in DiagnosticReport) (DiagnosticReport, error) {
	if in.TaskID <= 0 || in.GeneratedAt.IsZero() || len(in.Entries)+len(in.ProductConfirmed) > MaxFindings {
		return DiagnosticReport{}, ErrExportBlocked
	}
	if len(in.RemediationFollowups) > MaxFindings {
		return DiagnosticReport{}, ErrExportBlocked
	}
	for _, row := range in.RemediationFollowups {
		if row.RequestID <= 0 || !strings.HasPrefix(row.EntryID, "product-verdict-") && !strings.HasPrefix(row.EntryID, "candidate-") || len(row.EntryID) > 64 ||
			(row.Outcome != "" && row.Outcome != "fixed" && row.Outcome != "reproduced" && row.Outcome != "inconclusive") ||
			(row.PreviousOutcome != "" && row.PreviousOutcome != "fixed" && row.PreviousOutcome != "reproduced" && row.PreviousOutcome != "inconclusive") ||
			len(row.Reason) > 128 || len(row.State) > 32 {
			return DiagnosticReport{}, ErrExportBlocked
		}
	}
	if in.Workflow != nil {
		if in.Workflow.Format != diagnosisflow.Version || in.Workflow.TaskID != strconv.FormatInt(in.TaskID, 10) || len(in.Workflow.Endpoints) > diagnosisflow.MaxWorkflowEndpoints {
			return DiagnosticReport{}, ErrExportBlocked
		}
		raw, _ := json.Marshal(in.Workflow)
		var flow diagnosisflow.Snapshot
		if json.Unmarshal(raw, &flow) != nil {
			return DiagnosticReport{}, ErrExportBlocked
		}
		flow = diagnosisflow.Project(flow)
		in.Workflow = &flow
	}
	approvalRows := int64(len(in.WorkflowApprovals))
	if approvalRows > MaxWorkflowApprovals || in.WorkflowApprovalTotal < 0 ||
		in.WorkflowApprovalTotal != 0 && in.WorkflowApprovalTotal < approvalRows ||
		in.WorkflowApprovalTotal > approvalRows && approvalRows != MaxWorkflowApprovals {
		return DiagnosticReport{}, ErrExportBlocked
	}
	// 보고서 글은 가리지 않는다(제품 기록은 내부 담당자만 봄, CLAUDE.md 절대규칙 2 · DLP 폐기 ⑥-2a, 공유용 사본 없음).
	// 입력을 바꾸지 않게 사본에만 쓴다.
	in.WorkflowApprovals = append([]WorkflowApproval(nil), in.WorkflowApprovals...)
	if in.ApprovedScope != nil {
		scope := *in.ApprovedScope
		scope.PathPrefixes = append([]string{}, scope.PathPrefixes...)
		scope.Methods = append([]string{}, scope.Methods...)
		if scope.Model != nil {
			model := *scope.Model
			scope.Model = &model
		}
		in.ApprovedScope = &scope
	}
	in.RunText = DiagnosticRunText(in.Run)
	in.GoalText = DiagnosticGoalText(in.Goals)
	in.GoalGaps = DiagnosticCoverageGapSections(in.Goals)
	records := append([]DiagnosticModelRecord{}, in.ModelRecords...)
	if len(records) > MaxDiagnosticModelRecords {
		in.ModelRecordsOmitted += int64(len(records) - MaxDiagnosticModelRecords)
		records = records[:MaxDiagnosticModelRecords]
	}
	in.ModelRecords = records
	in.Confirmed, in.Review, in.NotExecuted, in.Unknown, in.Negative = 0, 0, 0, 0, 0
	in.ModelSupported, in.ModelRefuted = 0, 0
	in.Suspected, in.Inconclusive, in.Unsupported = 0, 0, 0
	in.SourceFailures = 0
	in.BySeverity = map[string]int{}
	in.ByType = map[string]int{}
	entries := make([]DiagnosticEntry, len(in.Entries))
	copy(entries, in.Entries)
	in.Entries = entries
	seen := map[string]bool{}
	size := 0
	captureBytes := 0
	for i := range in.Entries {
		e := &in.Entries[i]
		if e.SourceLoadFailed {
			in.SourceFailures++
		}
		if !diagnosticID.MatchString(e.ID) || seen[e.ID] || e.EvidenceVersion < 0 {
			return DiagnosticReport{}, ErrExportBlocked
		}
		seen[e.ID] = true
		if (e.Kind != "candidate" && e.Kind != "finding" && e.Kind != "verdict") || !strings.HasPrefix(e.ID, e.Kind+"-") || (e.Verification != "stored_verification" && e.Verification != "manual_review_required" && e.Verification != "passive_observation_v1" && e.Verification != "passive_observation_v2" && e.Verification != "active_observation_v1" && e.Verification != "selected_model_review_v1" && e.Verification != AccessReviewVerification) {
			return DiagnosticReport{}, ErrExportBlocked
		}
		if (e.Verification == "passive_observation_v1" || e.Verification == "passive_observation_v2" || e.Verification == "active_observation_v1") && e.Outcome != "confirmed" || e.Verification == "selected_model_review_v1" && e.Outcome != "model_supported" ||
			e.Verification == AccessReviewVerification && e.Outcome != "confirmed" {
			return DiagnosticReport{}, ErrExportBlocked
		}
		if e.AssessmentStatus != "" {
			if e.Kind != "candidate" || e.AssessmentReason == "" {
				return DiagnosticReport{}, ErrExportBlocked
			}
			switch e.AssessmentStatus {
			case "model_supported":
				if e.Outcome != "model_supported" || e.Verification != "selected_model_review_v1" {
					return DiagnosticReport{}, ErrExportBlocked
				}
			case "model_refuted":
				if e.Outcome != "model_refuted" {
					return DiagnosticReport{}, ErrExportBlocked
				}
			case "confirmed":
				if e.Outcome != "confirmed" {
					return DiagnosticReport{}, ErrExportBlocked
				}
			case "negative":
				if e.Outcome != "negative" {
					return DiagnosticReport{}, ErrExportBlocked
				}
			case "insufficient":
				if e.Outcome != "review" && !(e.Outcome == "unknown" && e.AssessmentReason == "source_unavailable") {
					return DiagnosticReport{}, ErrExportBlocked
				}
			case "unsupported":
				if e.Outcome != "review" {
					return DiagnosticReport{}, ErrExportBlocked
				}
			default:
				return DiagnosticReport{}, ErrExportBlocked
			}
		} else if e.AssessmentReason != "" {
			return DiagnosticReport{}, ErrExportBlocked
		}
		// 접근통제 분류(D4)는 후보에만, 프로그램 출처 분류는 적용 칸이 저장된 후속 실행 결속과 함께만 온다.
		if e.Access != nil {
			class := *e.Access
			if e.Kind != "candidate" || in.Run == nil || in.Run.VerificationVersion != "selected/llm-v1" || !class.Valid() ||
				class.Source == AccessClassFromProgram && (e.AccessReview == nil || !e.AccessReview.Recorded) {
				return DiagnosticReport{}, ErrExportBlocked
			}
			e.Access = &class
		}
		if e.AccessReview != nil {
			review := *e.AccessReview
			if e.Access == nil || e.LatestVerification == nil || e.LatestVerification.Method != "e3/v1" || !review.Valid(*e.Access) ||
				(e.Access.Source == AccessClassFromProgram) != review.Recorded || !utf8.ValidString(review.PolicyStatedBy) ||
				strings.ContainsRune(review.PolicyStatedBy, 0) {
				return DiagnosticReport{}, ErrExportBlocked
			}
			e.AccessReview = &review
		}
		if e.LatestVerification != nil {
			latest := *e.LatestVerification
			latest.BusinessQuestions = append([]DiagnosticBusinessQuestion(nil), latest.BusinessQuestions...)
			if latest.Final != nil {
				copy := *latest.Final
				latest.Final = &copy
			}
			if latest.AccessRetry != nil {
				copy := *latest.AccessRetry
				latest.AccessRetry = &copy
			}
			if latest.AccessPrevious != nil {
				copy := *latest.AccessPrevious
				copy.AccessResult = cloneAccessResult(copy.AccessResult)
				latest.AccessPrevious = &copy
			}
			if latest.AccessRetry != nil {
				latest.AccessRetry.AccessResult = cloneAccessResult(latest.AccessRetry.AccessResult)
			}
			latest.AccessResult = cloneAccessResult(latest.AccessResult)
			if latest.Method != "e3/v1" && (latest.AccessRetry != nil || latest.AccessPrevious != nil || latest.AccessResult != nil) {
				return DiagnosticReport{}, ErrExportBlocked
			}
			if e.Kind != "candidate" || in.Run == nil ||
				(in.Run.VerificationVersion != "passive/v2" && in.Run.VerificationVersion != "selected/llm-v1") ||
				latest.EvidenceDigest != e.Digest || latest.RequestedAt.IsZero() || latest.Reason == "" {
				return DiagnosticReport{}, ErrExportBlocked
			}
			if latest.EarlierVerdict != "" {
				if (latest.EarlierVerdict != "confirmed" && latest.EarlierVerdict != "negative" && latest.EarlierVerdict != "model_supported" && latest.EarlierVerdict != "model_refuted") || latest.EarlierReason == "" || latest.EarlierRequestedAt.IsZero() ||
					len(latest.EarlierSources) < 2 || len(latest.EarlierSources) > 8 || latest.EarlierRequestedAt.After(latest.RequestedAt) {
					return DiagnosticReport{}, ErrExportBlocked
				}
			} else if latest.EarlierSuperseded || latest.EarlierReason != "" || !latest.EarlierRequestedAt.IsZero() || len(latest.EarlierSources) != 0 {
				return DiagnosticReport{}, ErrExportBlocked
			}
			switch latest.Method {
			case "llm/v1":
				if in.Run.VerificationVersion != "selected/llm-v1" ||
					(latest.State != "requested" && latest.State != "checking_stored_evidence" && latest.State != "analysis_ready" && latest.State != "awaiting_approval" && latest.State != "approved" && latest.State != "rejected" && latest.State != "running" && latest.State != "evidence_ready" && latest.State != "assessing" && latest.State != "completed" && latest.State != "expired" && latest.State != "failed" && latest.State != "cancelled") ||
					latest.InitialVerdict != "" || latest.InitialReason != "" {
					return DiagnosticReport{}, ErrExportBlocked
				}
				if latest.State == "completed" {
					if (latest.Reason != "model_evidence_checked" && latest.Reason != "stored_model_evidence_checked") ||
						latest.Verdict != e.AssessmentStatus || e.AssessmentReason != "selected_model_evidence_checked" ||
						latest.Final == nil ||
						(latest.Verdict != "model_supported" && latest.Verdict != "model_refuted" && latest.Verdict != "insufficient") ||
						(latest.Verdict == "model_supported" && (e.Verification != "selected_model_review_v1" || e.Outcome != "model_supported")) ||
						(latest.Verdict == "model_refuted" && e.Outcome != "model_refuted") ||
						(latest.Verdict == "insufficient" && e.Outcome != "review") || len(latest.Sources) > 8 {
						return DiagnosticReport{}, ErrExportBlocked
					}
				} else if latest.Final != nil || latest.Verdict != "" || len(latest.Sources) != 0 || e.AssessmentStatus != "insufficient" ||
					(e.AssessmentReason != "selected_verification_required" && e.AssessmentReason != "source_unavailable") ||
					(e.Outcome != "review" && e.Outcome != "unknown") {
					return DiagnosticReport{}, ErrExportBlocked
				}
				if latest.State != "analysis_ready" && latest.State != "awaiting_approval" && latest.State != "approved" && latest.State != "rejected" && latest.State != "running" && latest.State != "evidence_ready" && latest.State != "assessing" && latest.State != "completed" && latest.State != "expired" && latest.State != "cancelled" && len(latest.BusinessQuestions) != 0 {
					return DiagnosticReport{}, ErrExportBlocked
				}
				if !validSelectedModelReview(&latest, &size, false) {
					return DiagnosticReport{}, ErrExportBlocked
				}
			case "llm/v2":
				// 범용 검증 세션(계약 selected-candidate-generic-verification). 판정은 모델 권고이고(E③ 확정 아님) 게이트 v3과 결론 출처
				// 검사를 지나야 결정적 값이 남는다. 프로그램이 끝낸 판단 불가 결론은 고정 사유를 남기고 설명 칸이 비어 있을 수 있다.
				// 업무 질문은 세션 중 어느 상태에서나 남을 수 있다.
				if in.Run.VerificationVersion != "selected/llm-v1" || !selectedSessionStates[latest.State] || len(latest.Reason) > 128 ||
					latest.InitialVerdict != "" || latest.InitialReason != "" {
					return DiagnosticReport{}, ErrExportBlocked
				}
				if latest.State == "completed" {
					if latest.Final == nil || latest.Verdict != e.AssessmentStatus || e.AssessmentReason != "selected_model_evidence_checked" ||
						(latest.Verdict != "model_supported" && latest.Verdict != "model_refuted" && latest.Verdict != "insufficient") ||
						(latest.Verdict == "model_supported" && (e.Verification != "selected_model_review_v1" || e.Outcome != "model_supported")) ||
						(latest.Verdict == "model_refuted" && e.Outcome != "model_refuted") ||
						(latest.Verdict == "insufficient" && e.Outcome != "review") || len(latest.Sources) > 8 {
						return DiagnosticReport{}, ErrExportBlocked
					}
				} else if latest.Final != nil || latest.Verdict != "" || len(latest.Sources) != 0 || e.AssessmentStatus != "insufficient" ||
					(e.AssessmentReason != "selected_verification_required" && e.AssessmentReason != "source_unavailable") ||
					(e.Outcome != "review" && e.Outcome != "unknown") {
					return DiagnosticReport{}, ErrExportBlocked
				}
				if !validSelectedModelReview(&latest, &size, true) {
					return DiagnosticReport{}, ErrExportBlocked
				}
			case "e3/v1":
				// 사용자 선택형 접근통제 후속 검토(계약 selected-access-review §2·§5·§6). 완료 판정은 원본 후보 항목의 현재 판정으로
				// 투영한다(보고서 D4): 최초 판정은 InitialVerdict로 따로 남고, 같은 발견은 이 항목 하나로만 센다. 이 구조는 현재 판정 근거
				// 시도다 — 결정 시도가 있으면 그것이고 그 뒤 관찰 없는 시도는 AccessRetry로 따로 온다(팀 결정 2026-12-02). 결정 시도가 없을
				// 때만 실행 중·대기·판정 없는 종료가 여기 오고 최초 회차 결과(검토 필요) 그대로다. 실행을 열었으면(진행·완료) 그 실행 결속이
				// 있어야 한다.
				if in.Run.VerificationVersion != "selected/llm-v1" || e.Access == nil ||
					(latest.State != "requested" && latest.State != "running" && latest.State != "completed" && latest.State != "failed" && latest.State != "cancelled" && latest.State != "expired") ||
					latest.Final != nil || len(latest.Sources) != 0 || len(latest.BusinessQuestions) != 0 ||
					(latest.State == "completed") != (latest.Verdict != "") ||
					latest.Verdict != "" && latest.Verdict != "confirmed" && latest.Verdict != "negative" && latest.Verdict != "insufficient" ||
					(latest.State == "running" || latest.State == "completed") && e.AccessReview == nil || latest.State == "requested" && e.AccessReview != nil {
					return DiagnosticReport{}, ErrExportBlocked
				}
				if latest.State == "completed" {
					if latest.InitialVerdict != "insufficient" ||
						(latest.InitialReason != "selected_verification_required" && latest.InitialReason != "source_unavailable") ||
						latest.Verdict != e.AssessmentStatus || latest.Reason != e.AssessmentReason ||
						(latest.Verdict == "confirmed") != (e.Outcome == "confirmed" && e.Verification == AccessReviewVerification) ||
						latest.Verdict == "confirmed" && (e.Severity != "미평가" || e.SeveritySource != "" || e.SeverityRationale != "") ||
						(latest.Verdict == "negative") != (e.Outcome == "negative") ||
						latest.Verdict != "confirmed" && e.Verification != "manual_review_required" ||
						latest.Verdict == "insufficient" && e.Outcome != "review" {
						return DiagnosticReport{}, ErrExportBlocked
					}
				} else if latest.InitialVerdict != "" || latest.InitialReason != "" || e.AssessmentStatus != "insufficient" ||
					(e.AssessmentReason != "selected_verification_required" && e.AssessmentReason != "source_unavailable") ||
					(e.Outcome != "review" && e.Outcome != "unknown") {
					return DiagnosticReport{}, ErrExportBlocked
				}
				if !validAccessAttempts(latest) {
					return DiagnosticReport{}, ErrExportBlocked
				}
			case "stored/v1":
				if in.Run.VerificationVersion != "passive/v2" {
					return DiagnosticReport{}, ErrExportBlocked
				}
				current := latest.Verdict
				if latest.EarlierVerdict != "" && !latest.EarlierSuperseded {
					current = latest.EarlierVerdict
				}
				if latest.State != "completed" || latest.InitialVerdict != "" || latest.InitialReason != "" || len(latest.Sources) != 0 || current != e.AssessmentStatus {
					return DiagnosticReport{}, ErrExportBlocked
				}
			case "active/v1":
				if in.Run.VerificationVersion != "passive/v2" {
					return DiagnosticReport{}, ErrExportBlocked
				}
				if latest.EarlierSuperseded || latest.InitialVerdict == "" || latest.InitialReason == "" || len(latest.Sources) > 2 {
					return DiagnosticReport{}, ErrExportBlocked
				}
				if latest.State == "completed" {
					if latest.Verdict != e.AssessmentStatus ||
						((latest.Verdict == "confirmed" || latest.Verdict == "negative") && len(latest.Sources) != 2) ||
						(latest.Verdict == "confirmed" && (e.Verification != "active_observation_v1" || e.Outcome != "confirmed")) ||
						(latest.Verdict == "negative" && e.Outcome != "negative") ||
						(latest.Verdict == "insufficient" && e.Outcome != "review") {
						return DiagnosticReport{}, ErrExportBlocked
					}
				} else if latest.Verdict != "" || len(latest.Sources) != 0 || e.Outcome == "confirmed" && e.Verification == "active_observation_v1" {
					return DiagnosticReport{}, ErrExportBlocked
				}
				seenCalls, seenAttempts := map[string]bool{}, map[string]bool{}
				for _, source := range latest.Sources {
					if source.CallRef == "" || source.AttemptRef == "" || len(source.ObservationDigest) != 64 || seenCalls[source.CallRef] || seenAttempts[source.AttemptRef] {
						return DiagnosticReport{}, ErrExportBlocked
					}
					seenCalls[source.CallRef], seenAttempts[source.AttemptRef] = true, true
				}
				seenCalls, seenAttempts = map[string]bool{}, map[string]bool{}
				for _, source := range latest.EarlierSources {
					if source.CallRef == "" || source.AttemptRef == "" || len(source.ObservationDigest) != 64 || seenCalls[source.CallRef] || seenAttempts[source.AttemptRef] {
						return DiagnosticReport{}, ErrExportBlocked
					}
					seenCalls[source.CallRef], seenAttempts[source.AttemptRef] = true, true
				}
			default:
				return DiagnosticReport{}, ErrExportBlocked
			}
			e.LatestVerification = &latest
		}
		switch e.Outcome {
		case "confirmed":
			legacyFinding := e.Kind == "finding" && e.Verification == "stored_verification"
			verificationReason := e.Status
			if e.AssessmentStatus != "" {
				verificationReason = e.AssessmentReason
			}
			legacyPassiveCandidate := ((e.Verification == "passive_observation_v1" && in.Run != nil && in.Run.VerificationVersion == "passive/v1") ||
				(e.Verification == "passive_observation_v2" && in.Run != nil && in.Run.VerificationVersion == "passive/v2")) &&
				((verificationReason == "html_nosniff_missing_twice" && e.VulnClass == "security_headers") ||
					(verificationReason == "server_version_banner_twice" && e.VulnClass == "information_disclosure"))
			activeCandidate := e.Verification == "active_observation_v1" && in.Run != nil && in.Run.VerificationVersion == "passive/v2" &&
				e.LatestVerification != nil &&
				(e.LatestVerification.State == "completed" && e.LatestVerification.Verdict == "confirmed" && e.LatestVerification.Method == "active/v1" ||
					e.LatestVerification.Method == "stored/v1" && !e.LatestVerification.EarlierSuperseded && e.LatestVerification.EarlierVerdict == "confirmed" && e.LatestVerification.EarlierReason == verificationReason) &&
				((verificationReason == "html_nosniff_missing_followup_twice" && e.VulnClass == "security_headers") ||
					(verificationReason == "server_version_banner_followup_twice" && e.VulnClass == "information_disclosure"))
			// 사용자가 고른 접근통제 후속 검토(e3/v1)의 프로그램 확정(D4 투영). 위 e3/v1 검사가 실행 결속·완료 판정을 이미 대조했다.
			accessCandidate := e.Verification == AccessReviewVerification && e.LatestVerification != nil &&
				e.LatestVerification.Method == "e3/v1" && e.AccessReview != nil && e.Access != nil
			passiveCandidate := e.Kind == "candidate" && (legacyPassiveCandidate || activeCandidate || accessCandidate)
			if !legacyFinding && !passiveCandidate || e.Stale {
				return DiagnosticReport{}, ErrExportBlocked
			}
			if passiveCandidate {
				sum := sha256.Sum256([]byte(e.Evidence))
				if e.Digest != hex.EncodeToString(sum[:]) {
					return DiagnosticReport{}, ErrExportBlocked
				}
			}
			in.Confirmed++
		case "review":
			in.Review++
			if e.AssessmentStatus == "insufficient" && e.AssessmentReason != "selected_verification_required" {
				in.Inconclusive++
			} else {
				in.Suspected++
				if e.AssessmentStatus == "unsupported" {
					in.Unsupported++
				}
			}
		case "not_executed":
			in.NotExecuted++
		case "unknown":
			in.Unknown++
		case "negative":
			in.Negative++
		case "model_supported":
			if e.Kind != "candidate" || e.LatestVerification == nil || !selectedModelMethod(e.LatestVerification.Method) || e.LatestVerification.State != "completed" || e.Stale {
				return DiagnosticReport{}, ErrExportBlocked
			}
			sum := sha256.Sum256([]byte(e.Evidence))
			if e.Digest != hex.EncodeToString(sum[:]) {
				return DiagnosticReport{}, ErrExportBlocked
			}
			in.ModelSupported++
		case "model_refuted":
			if e.Kind != "candidate" || e.LatestVerification == nil || !selectedModelMethod(e.LatestVerification.Method) || e.LatestVerification.State != "completed" {
				return DiagnosticReport{}, ErrExportBlocked
			}
			in.ModelRefuted++
		default:
			return DiagnosticReport{}, ErrExportBlocked
		}
		for _, p := range []*string{&e.ID, &e.Kind, &e.Run, &e.Title, &e.VulnClass, &e.Severity, &e.SeverityRationale, &e.Status, &e.Verification, &e.AssessmentStatus, &e.AssessmentReason, &e.Summary, &e.Remediation, &e.Evidence, &e.Digest, &e.Report} {
			if !utf8.ValidString(*p) || strings.ContainsRune(*p, 0) {
				return DiagnosticReport{}, ErrExportBlocked
			}
			size += len(*p)
			if size > MaxDiagnosticReportBytes {
				return DiagnosticReport{}, ErrExportBlocked
			}
		}
		// 등급은 판정을 바꾸지 않는다.
		validEstimate := e.Kind == "candidate" && e.Outcome == "review" && e.Status == "completed" && !e.SourceLoadFailed && !e.Truncated && e.SeveritySource == "worker_estimate" && e.SeverityRationale != "" && knownSeverity(e.Severity)
		if !validEstimate {
			e.SeveritySource, e.SeverityRationale = "", ""
		}
		if e.Outcome != "confirmed" && !validEstimate {
			e.Severity = "미평가"
		}
		if e.SourceLoadFailed {
			e.Severity = "미평가"
		}

		if e.Outcome == "confirmed" {
			sev := e.Severity
			if sev != "critical" && sev != "high" && sev != "medium" && sev != "low" && sev != "info" {
				sev = "미평가"
			}
			in.BySeverity[sev]++
			in.ByType[e.VulnClass]++
		}
		if e.RemediationBundle != nil {
			if e.RemediationSource == nil || e.RemediationStale || e.RemediationBundle.FindingID != e.ID || e.RemediationBundle.EvidenceVersion != strconv.FormatInt(e.EvidenceVersion, 10) || remediation.IsStale(*e.RemediationBundle, *e.RemediationSource) {
				return DiagnosticReport{}, ErrExportBlocked
			}
			raw, err := json.Marshal(e.RemediationBundle)
			if err != nil {
				return DiagnosticReport{}, ErrExportBlocked
			}
			size += len(raw)
			if size > MaxDiagnosticReportBytes {
				return DiagnosticReport{}, ErrExportBlocked
			}
			// 저장본 결속을 먼저 확인한 뒤 출력 사본을 만든다(글은 그대로). 해시·원본은 바꾸지 않는다.
			e.RemediationBundle, err = diagnosticBundleCopy(raw)
			if err != nil {
				return DiagnosticReport{}, ErrExportBlocked
			}
			// 출력 사본의 관측 행에만 실제 요청 경로 원문을 넣는다. 결속 확인은 위에서 저장본 그대로 끝났다.
			if e.CurrentSource != nil {
				e.RemediationBundle.Context = e.RemediationBundle.Context.WithObservedPaths(e.CurrentSource.ObservedPaths)
			}
		}
		if len(e.Steps) > 32 {
			return DiagnosticReport{}, ErrExportBlocked
		}
		steps := append([]reproduction.Step{}, e.Steps...)
		e.Steps = steps
		for j := range steps {
			step := &e.Steps[j]
			if reproduction.Validate(*step, e.EvidenceVersion, e.Digest) != nil || step.TaskID != in.TaskID || step.EntryID != e.ID || step.Number != j+1 || step.RunRef != e.Run {
				return DiagnosticReport{}, ErrExportBlocked
			}
			if step.Capture.Status == "captured" {
				if step.Capture.Ref != "shot-"+step.BindingDigest[:24] || reportcapture.Verify(step.Capture) != nil {
					return DiagnosticReport{}, ErrExportBlocked
				}
				imageBytes := ((len(step.Capture.PNG) + 2) / 3) * 4
				if captureBytes+imageBytes > MaxDiagnosticCaptureBytes {
					step.Capture = reproduction.Capture{Status: "capacity_omitted"}
				} else {
					captureBytes += imageBytes
				}
			} else if len(step.Capture.PNG) != 0 {
				return DiagnosticReport{}, ErrExportBlocked
			}
			for _, v := range []*string{&step.Title, &step.Method, &step.Path, &step.Prerequisites, &step.Observation} {
				size += len(*v)
			}
		}
		if size > MaxDiagnosticReportBytes {
			return DiagnosticReport{}, ErrExportBlocked
		}
	}
	in.ProductConfirmed = append([]DiagnosticProductConfirmation(nil), in.ProductConfirmed...)
	in.ProductSealUnconfirmed = 0
	for i := range in.ProductConfirmed {
		row := &in.ProductConfirmed[i]
		id, err := strconv.ParseInt(row.VerdictID, 10, 64)
		if err != nil || id <= 0 || strconv.FormatInt(id, 10) != row.VerdictID || row.EvidenceCalls <= 0 {
			return DiagnosticReport{}, ErrExportBlocked
		}
		if row.SealUnconfirmedReason != "" {
			if row.SealUnconfirmedReason != "seal_not_recorded" && row.SealUnconfirmedReason != "evidence_checkpoint_missing" {
				return DiagnosticReport{}, ErrExportBlocked
			}
			in.ProductSealUnconfirmed++
		}
		in.Confirmed++
		in.BySeverity["미평가"]++
		// 제품 E③ 판정 행의 분류(D4): 기능 수준 비교(자원 종류 function)는 BFLA, 객체 수평 확정은 {id} 경로로 읽으므로 BOLA·세부 IDOR다.
		class := DiagnosticAccessClass{Class: AccessClassBOLA, DirectObjectReference: true}
		if row.ResourceType == ProductFunctionResourceType {
			class = DiagnosticAccessClass{Class: AccessClassBFLA}
		}
		in.ByType["제품 접근통제 "+AccessClassShown(&class, row.OracleReasons).Label()]++
	}
	if in.FollowupOf != nil && (in.FollowupOf.TaskID <= 0 || in.FollowupOf.TaskID == in.TaskID || in.FollowupOf.CandidateID <= 0) {
		return DiagnosticReport{}, ErrExportBlocked
	}
	// 접근통제 분류별 집계: 원본 후보 항목 하나를 한 번만 센다(BOLA와 세부 IDOR를 따로 세지 않음). 확정은 프로그램 확정 결과만 센다.
	counts := map[string]*DiagnosticAccessClassCount{}
	in.AccessClassCounts = nil
	for _, e := range in.Entries {
		shown := e.AccessShown()
		if shown == nil {
			continue
		}
		label := shown.Label()
		c := counts[label]
		if c == nil {
			c = &DiagnosticAccessClassCount{Label: label}
			counts[label] = c
		}
		c.Total++
		if e.Outcome == "confirmed" {
			c.Confirmed++
		}
	}
	for _, c := range counts {
		in.AccessClassCounts = append(in.AccessClassCounts, *c)
	}
	sort.Slice(in.AccessClassCounts, func(i, j int) bool { return in.AccessClassCounts[i].Label < in.AccessClassCounts[j].Label })
	return in, nil
}

func DiagnosticHTML(in DiagnosticReport) ([]byte, error) {
	var err error
	in, err = PrepareDiagnostic(in)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := diagnosticTemplate.Execute(&out, in); err != nil {
		return nil, errors.New("diagnostic report unavailable")
	}
	if out.Len() > MaxDiagnosticExportBytes {
		return nil, ErrExportBlocked
	}
	return out.Bytes(), nil
}

// diagnosticBundleCopy는 출력용 사본이다. 닫힌 JSON 스키마의 중첩 문자열까지 UTF-8·NUL을 검사한다(글은 가리지 않음).
func diagnosticBundleCopy(raw []byte) (*remediation.Bundle, error) {
	var data any
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, err
	}
	var check func(any) (any, error)
	check = func(value any) (any, error) {
		switch v := value.(type) {
		case string:
			if !utf8.ValidString(v) || strings.ContainsRune(v, 0) {
				return nil, ErrExportBlocked
			}
			return v, nil
		case []any:
			for i := range v {
				item, err := check(v[i])
				if err != nil {
					return nil, err
				}
				v[i] = item
			}
		case map[string]any:
			for key := range v {
				item, err := check(v[key])
				if err != nil {
					return nil, err
				}
				v[key] = item
			}
		}
		return value, nil
	}
	data, err := check(data)
	if err != nil {
		return nil, err
	}
	clean, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	var bundle remediation.Bundle
	if err := json.Unmarshal(clean, &bundle); err != nil {
		return nil, err
	}
	return &bundle, nil
}

func remediationSourceLabel(source string) string {
	switch source {
	case "observed":
		return "실행 관측"
	case "inferred":
		return "모델·분석기 추정"
	case "user_provided":
		return "사용자 제공·수동 검토"
	default:
		return "미확인"
	}
}
func remediationKnown(value string) bool {
	return value != "" && value != "unknown" && !strings.HasPrefix(value, "미확인")
}
func remediationContextConflicts(c remediation.Context) []string {
	if c.Source != "user_provided" {
		return nil
	}
	labels := []string{"영향 컴포넌트", "엔드포인트 경로 템플릿", "재현 사전 조건", "실제 관찰의 비민감 요약", "유지할 정상 동작", "차단할 취약 동작"}
	values := []string{c.Component, c.Endpoint, c.Prerequisites, c.Observation, c.ExpectedBehavior, c.ProhibitedBehavior}
	conflicts := []string{}
	for i, value := range values {
		if !remediationKnown(value) {
			continue
		}
		for _, o := range c.Observations {
			original := []string{o.Component, o.Endpoint, o.Prerequisites, o.Observation, o.ExpectedBehavior, o.ProhibitedBehavior}[i]
			if remediationKnown(original) && original != value {
				conflicts = append(conflicts, labels[i])
				break
			}
		}
	}
	return conflicts
}
func remediationTechnologyConflicts(technologies []remediation.Technology) []string {
	groups := map[string]map[string]bool{}
	order := []string{}
	for _, t := range technologies {
		if !remediationKnown(t.Component) || !remediationKnown(t.Name) {
			continue
		}
		key := t.Component + " / " + t.ComponentRole + " / " + t.Kind
		if groups[key] == nil {
			groups[key] = map[string]bool{}
			order = append(order, key)
		}
		value := t.Name
		if remediationKnown(t.Version) {
			value += " " + t.Version
		}
		groups[key][value] = true
	}
	conflicts := []string{}
	for _, key := range order {
		if len(groups[key]) > 1 {
			conflicts = append(conflicts, key)
		}
	}
	return conflicts
}

var diagnosticTemplate = template.Must(template.New("diagnostic").Funcs(template.FuncMap{
	"sourceLabel":   remediationSourceLabel,
	"captureStatus": captureStatusLabel,
	"captureURI": func(step reproduction.Step) template.URL {
		if reportcapture.Verify(step.Capture) != nil {
			return ""
		}
		return template.URL("data:image/png;base64," + base64.StdEncoding.EncodeToString(step.Capture.PNG))
	},
	"join":                strings.Join,
	"contextConflicts":    remediationContextConflicts,
	"technologyConflicts": remediationTechnologyConflicts,
}).Parse(`<!doctype html>
<html lang="ko"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src data:; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'">
<title>진단 종합 보고서</title><style>
body{font:16px/1.65 system-ui,sans-serif;max-width:1080px;margin:40px auto;padding:0 24px;color:#17283a;background:#f5f7fa}
h1{font-size:32px}h2{margin-top:36px;border-bottom:2px solid #b8cadd;padding-bottom:8px}
article{background:white;border:1px solid #ccd7e4;border-radius:8px;padding:24px;margin:20px 0;break-inside:avoid}
pre{white-space:pre-wrap;overflow-wrap:anywhere;background:#eef2f6;padding:16px;border-radius:4px;font:14px/1.65 monospace}
table{width:100%;border-collapse:collapse;background:white}th,td{border:1px solid #ccd7e4;padding:12px;text-align:left}
dt{font-weight:700}dd{margin-left:0;margin-bottom:8px;overflow-wrap:anywhere}
@media print{body{background:white;margin:0;max-width:none}article{break-inside:auto}h2{break-after:avoid}}
</style></head><body>
<h1>웹 취약점 진단 결과보고서</h1><p>진단 종합 보고서 · 문서 형식 diagnostic-report/v2</p><h2>목차</h2><ol><li>취약점 진단 개요</li><li>진단 방법 및 수행 현황</li><li>진단 결과 요약</li><li>취약점별 상세 결과</li><li>증적 부록</li></ol><p>작업 #{{.TaskID}} · 전체 저장 회차 · 생성 {{.GeneratedAt}}</p>
<p>인증된 관리자용 상세 사본. 대상 응답과 시험 계정 자격·세션 값을 가리지 않습니다(내부 담당자용). 외부에 내보내기 전에 별도로 검토하세요.</p>
<h2>1장. 취약점 진단 개요</h2><p>작업 {{.TaskTitle}} · 작업 생성 {{.TaskCreatedAt}}</p>{{with .ApprovedScope}}<h3>해당 회차의 저장 승인 범위</h3><dl><dt>대상</dt><dd>{{.Origin}}</dd><dt>경로·메서드</dt><dd>{{join .PathPrefixes ", "}} · {{join .Methods ", "}}</dd><dt>승인 방식·만료</dt><dd>{{.ApprovalMode}} · {{.ExpiresAt}}</dd><dt>요청·모델 요청 상한</dt><dd>{{.Budget.Requests}} · {{.Budget.ModelRequests}}</dd>{{with .Model}}<dt>승인 모델 정책</dt><dd>{{.Model}} · {{.Provider}}</dd>{{end}}</dl>{{else}}<p>저장된 승인 범위 상세 미확보. 작업 목표를 승인 범위로 간주하지 않습니다.</p>{{end}}<h3>저장된 모델·실행 정보</h3>{{if .ModelAccounting}}<p>저장된 준비·진단 단계별 모델 사용량입니다. 비용 수치는 미확정 호출이 있으면 실제 청구액과 다를 수 있으며 단계 합계나 최종 청구액으로 단정하지 않습니다.</p><ul>{{range .ModelAccounting}}<li>{{.PhaseText}} · 호출 {{.Requests}}건 · 오류 {{.Errors}}건 · 입력 {{.InputTokens}}토큰 · 출력 {{.OutputTokens}}토큰 · 기록 비용 {{.CostText}}</li>{{end}}</ul>{{else}}<p>저장된 준비·진단 단계 모델 정산 기록이 없습니다. 모델 미실행을 뜻하지 않습니다.</p>{{end}}<p>작업별 LLM 세부 사용량 행 상태 {{.ModelRecordState}}. 이 상태는 위 단계별 정산 기록과 별개입니다.</p>{{if .ModelRecordsOmitted}}<p>추가 모델 사용량 묶음 {{.ModelRecordsOmitted}}개 생략. 저장된 원본 기록은 유지합니다.</p>{{end}}<ul>{{range .ModelRecords}}<li>{{.Model}} · {{.Worker}} · 사용량 기록 {{.Records}}행</li>{{end}}</ul><h3>진단 범위와 한계</h3><p>선택한 작업에 직접 속한 저장 결과만 포함합니다. 연결된 다른 작업·전체 자산·모든 검사항목의 검사 완료를 의미하지 않습니다.
실행 허용 범위·계정 준비·대상·기간은 각 실행 기록에서 확인해야 합니다. 기록되지 않은 관찰, 캡처, 원인이나 검증 성공을 생성하지 않습니다.
새 대상 요청·로그인·재현·외부 리소스 조회 없이 저장 자료만 사용했습니다.</p>
<h2>2장. 진단 방법 및 수행 현황</h2><p>아래 내용은 실제 저장한 실행·탐색 기록입니다. 목록에 없는 검사나 환경·모델은 수행·확인한 것으로 추정하지 않습니다.</p>{{with .Workflow}}<h3>실제 탐색·선택 기록</h3><p>모드 {{.Mode}} · 저장 단계 {{.Stage}} · 마지막 저장 {{.UpdatedAt}}. 이 기록은 재실행 권한 또는 현재 실행 중임의 증거가 아닙니다.</p><p>발견 {{.Counts.Found}} · 응답 관찰 {{.Counts.Visited}} · 요청 쓰기 {{.Counts.Sent}} · 전송 시도 {{.Counts.Attempted}} · 차단 {{.Counts.Blocked}} · 불명 {{.Counts.Unknown}}</p><table><thead><tr><th>메서드</th><th>경로</th><th>실제 방문</th><th>선택</th><th>응답</th><th>증거 call</th></tr></thead><tbody>{{range .Endpoints}}<tr><td>{{.Method}}</td><td>{{.Path}}</td><td>{{.Visited}}</td><td>{{.Selected}}</td><td>{{.Status}}</td><td>{{.CallRef}}</td></tr>{{end}}</tbody></table><p>제한된 정적 탐색입니다. 미방문·미선택 항목을 검사 완료로 표시하지 않습니다. 엔드포인트 선택과 개별 송신 승인은 별개입니다.</p>{{end}}
{{if .WorkflowApprovals}}<h3>저장된 요청 승인 이력</h3>{{with .WorkflowApprovalSummary}}<p>{{.}}</p>{{end}}<table><thead><tr><th>메서드</th><th>경로</th><th>결정</th><th>전송 결과</th><th>attempt</th></tr></thead><tbody>{{range .WorkflowApprovals}}<tr><td>{{.Method}}</td><td>{{.Path}}</td><td>{{.State}}</td><td>{{.ExecutionState}}</td><td>{{.Attempt}}</td></tr>{{end}}</tbody></table>{{end}}
<h2>3장. 진단 결과 요약</h2><h3>관리자 요약</h3><p>실행 결과: {{.RunText}}. 실행 결과는 취약점이 없다는 뜻이 아닙니다.</p>{{if .GoalText}}<p>{{.GoalText}}</p>{{end}}{{range .GoalGaps}}<p>{{.Title}}</p>{{if .Items}}<ul>{{range .Items}}<li>{{.}}</li>{{end}}</ul>{{end}}{{if .Omitted}}<p>이 밖에 {{.Omitted}}개는 기록 상한을 넘어 이름을 남기지 않았습니다.</p>{{end}}{{end}}{{if .SourceFailures}}<p>근거 불러오기 실패: {{.SourceFailures}}건. 해당 항목의 재현·캡처·프롬프트는 제공하지 않습니다.</p>{{end}}
{{with .FollowupOf}}<p>이 작업은 원본 작업 #{{.TaskID}} candidate-{{.CandidateID}}의 사용자가 고른 재현 검증입니다. 판정은 원본 보고서의 그 후보 항목에 한 번만 집계됩니다. 이 보고서의 수치는 근거 확인용이며 원본 보고서와 더하지 않습니다.</p>{{end}}
<p>원본 발견 항목 {{len .Entries}}건 · 별도 E③ 확정 {{len .ProductConfirmed}}건. 발견 0건은 검사 범위 전체의 안전을 뜻하지 않습니다.</p>
<table><thead><tr><th>의심</th><th>프로그램 확정</th><th>관찰 확인됨(모델 판정)</th><th>판단 불가</th><th>검증 미지원(의심에 포함)</th><th>미실행</th><th>확인 실패·결과 불명</th><th>프로그램 부정</th><th>아님(모델 판정)</th></tr></thead>
<tbody><tr><td>{{.Suspected}}</td><td>{{.Confirmed}}</td><td>{{.ModelSupported}}</td><td>{{.Inconclusive}}</td><td>{{.Unsupported}}</td><td>{{.NotExecuted}}</td><td>{{.Unknown}}</td><td>{{.Negative}}</td><td>{{.ModelRefuted}}</td></tr></tbody></table>
{{if or .ProductConfirmed .ProductSuspected .ProductUndecidable .ProductUnverified .ProductSourceUnavailable .ProductUnreadable}}<h3>제품 E③ 확정 단계</h3>
<p>독립 확정 {{len .ProductConfirmed}}건{{if .ProductSealUnconfirmed}} · 그중 근거 봉인 미확인 {{.ProductSealUnconfirmed}}건{{end}}{{if or .ProductSuspected .ProductUndecidable}} · 의심 {{.ProductSuspected}}건 · 판정 불가 {{.ProductUndecidable}}건(확정에 세지 않음){{end}}{{if .ProductUnverified}} · 확인 실패 {{.ProductUnverified}}건(확정에 안 셈){{end}}{{if .ProductSourceUnavailable}} · 당시 원본 미확인 {{.ProductSourceUnavailable}}건(확정에 세지 않음){{end}}{{if .ProductUnreadable}} · 제품 확정 단계 판정을 읽지 못함({{.ProductUnreadable}}건, 확정에 세지 않음){{end}}</p>
<ul>{{range .ProductConfirmed}}<li>제품 판정 {{.VerdictID}} · 자원 종류 {{.ResourceType}} · 근거 호출 {{.EvidenceCalls}}건{{if .SealUnconfirmedReason}} · 근거 봉인 미확인({{.SealUnconfirmedReason}}){{end}}</li>{{end}}</ul>{{end}}
{{if .RemediationFollowups}}<h3>별도 프로그램 이행점검</h3><p>아래 결과는 원본 E③ 판정을 변경하지 않습니다. 최근 시도가 실패하거나 근거가 오래됐으면 현재 조치 성공으로 표시하지 않습니다. v1은 표식 기반 확정만 자동 재현합니다. 읽기 기반·기능 비교로 확정한 항목은 아직 자동 재현하지 않습니다.</p><table><thead><tr><th>원본 판정</th><th>후속 요청</th><th>처리 상태</th><th>현재 결과</th><th>사유</th><th>이전 완료 결과</th></tr></thead><tbody>{{range .RemediationFollowups}}<tr><td>{{.EntryID}}</td><td>{{.RequestID}}</td><td>{{.State}}{{if .Stale}} (원본 변경){{end}}</td><td>{{.Outcome}}</td><td>{{.Reason}}</td><td>{{.PreviousOutcome}}</td></tr>{{end}}</tbody></table>{{end}}
<p>실행 completed는 취약점 확정이 아닙니다. 후보는 실제 관찰을 가진 검토 대상이며 자동 검증 또는 권한 있는 사람의 근거 있는 판단이 더 필요합니다.
심각도·처리 상태·판정·실행 결과를 따로 표시합니다. 모델 판정은 프로그램 확정·부정과 별도 집계하며 확정 심각도에 포함하지 않습니다. 유사 제목끼리 합치지 않으며 원래 ID를 유지합니다.</p>
<h3>확정 결과 심각도별 집계</h3><ul>{{range $key, $count := .BySeverity}}<li>{{$key}}: {{$count}}</li>{{end}}</ul>
<h3>확정 결과 유형별 집계</h3><ul>{{range $key, $count := .ByType}}<li>{{$key}}: {{$count}}</li>{{end}}</ul>
{{if .AccessClassCounts}}<h3>접근통제 분류별 집계</h3><p>원본 후보 하나를 한 번만 셉니다(BOLA와 세부 IDOR를 따로 세지 않음). 확정은 사용자가 고른 재현 검증의 프로그램 판정만 셉니다.</p><ul>{{range .AccessClassCounts}}<li>{{.Label}}: 후보 {{.Total}}건 · 프로그램 확정 {{.Confirmed}}건</li>{{end}}</ul>{{end}}
<h2>4장. 취약점별 상세 결과</h2><p>확정 항목과 검토 필요·미실행·불명·비취약 항목은 결과 구분을 기준으로 분리해서 검토하세요.</p>
{{range .Entries}}<article id="{{.ID}}"><h3>{{.ID}} · {{.Title}}</h3>
<dl><dt>유형</dt><dd>{{.VulnClass}}</dd>{{with .ClaimedRequest}}<dt>후보 주장 요청</dt><dd>{{.}}</dd>{{end}}{{with .OriginalRequest}}<dt>원본 관찰 요청</dt><dd>{{.}}</dd>{{end}}{{with .OriginalPickReason}}<dt>원본 선택 근거</dt><dd>{{.}}</dd>{{end}}{{with .AccessShown}}<dt>접근통제 분류</dt><dd>{{.Text}}</dd>{{end}}{{if .Access}}<dt>접근통제 검토 상태</dt><dd>{{.AccessStateText}}</dd><dt>재현 요청</dt><dd>{{.AccessSendText}}</dd>{{with .AccessReview}}<dt>적용한 서비스 권한 규칙 (송신 승인·확정 아님)</dt><dd>{{.PolicyText}}</dd>{{end}}{{with .AccessDirectionText}}<dt>비교한 계정 방향</dt><dd>{{.}}</dd>{{end}}{{with .AccessReasonText}}<dt>재현 검증 사유</dt><dd>{{.}}</dd>{{end}}{{with .AccessResultText}}<dt>재현 검증 근거 (E③)</dt><dd>{{.}}</dd>{{end}}{{with .AccessRetryText}}<dt>그 뒤 재현 검증 (현재 판정 안 바꿈)</dt><dd>{{.}}</dd>{{end}}{{with .AccessPreviousText}}<dt>이전 재현 검증 판정</dt><dd>{{.}}</dd>{{end}}{{end}}<dt>현재 판정</dt><dd>{{.VerdictText}}</dd><dt>원본 결과 구분</dt><dd>{{.Outcome}}</dd>
<dt>검증 방법</dt><dd>{{.Verification}}</dd><dt>검증 결과·사유</dt><dd>{{if .AssessmentStatus}}{{.AssessmentStatus}} / {{.AssessmentReason}}{{else}}추가 검증 기록 없음{{end}}</dd><dt>심각도</dt><dd>{{.SeverityText}}</dd>{{if .SeverityRationale}}<dt>예상 심각도 근거 · 모델 제안</dt><dd>{{.SeverityRationale}}</dd>{{end}}<dt>원본 처리/실행 상태</dt><dd>{{.Status}}</dd>
{{with .LatestVerification}}<dt>{{if eq .Method "e3/v1"}}현재 판정 근거 시도{{else}}최근 선택 검증{{end}}</dt><dd>{{.State}} · {{if .Verdict}}{{.Verdict}}{{else}}판정 없음{{end}} · {{.Reason}} · {{.Method}} · 요청 {{.RequestedAt}}</dd>{{range .BusinessQuestions}}<dt>업무 사실 질문 {{.QuestionIndex}}</dt><dd>{{.Question}}</dd>{{if .Answered}}<dt>사용자 답변 (송신 승인 아님)</dt><dd>{{.Answer}}</dd>{{end}}{{end}}{{with .Final}}<dt>검증 주장</dt><dd>{{.Claim}}</dd><dt>가능한 정상 설명</dt><dd>{{.NormalExplanation}}</dd><dt>판정 근거</dt><dd>{{.Reason}}</dd><dt>판정 한계</dt><dd>{{.Limitations}}</dd><dt>수정 요청</dt><dd>{{.Remediation}}</dd><dt>수정 후 확인</dt><dd>{{.VerificationCriteria}}</dd>{{end}}{{if .InitialVerdict}}<dt>최초 자동 검증</dt><dd>{{.InitialVerdict}} · {{.InitialReason}}</dd>{{end}}{{range .Sources}}<dt>추가 감사 관찰</dt><dd>호출 {{.CallRef}} · 시도 {{.AttemptRef}} · digest {{.ObservationDigest}}</dd>{{end}}{{if .EarlierVerdict}}<dt>이전 유효 추가 검증</dt><dd>{{.EarlierVerdict}} · {{.EarlierReason}} · 요청 {{.EarlierRequestedAt}}{{if .EarlierSuperseded}} · 이후 추가 검증으로 현재 집계에서 제외{{end}}</dd>{{range .EarlierSources}}<dt>이전 감사 관찰</dt><dd>호출 {{.CallRef}} · 시도 {{.AttemptRef}} · digest {{.ObservationDigest}}</dd>{{end}}{{end}}{{end}}
<dt>회차 / intent</dt><dd>{{if .Run}}{{.Run}}{{else}}회차 미기록{{end}} / {{if .IntentID}}{{.IntentID}}{{else}}intent 미기록{{end}}</dd><dt>관찰 시각</dt><dd>{{if .ObservedAt.IsZero}}미기록{{else}}{{.ObservedAt}}{{end}}</dd>
<dt>증거 버전 / digest</dt><dd>{{.EvidenceVersion}} / {{.Digest}}</dd></dl>
{{if .LanguageMixed}}<p>다른 언어 섞임: 모델이 쓴 이름·설명·조치·근거에 한자·가나가 섞여 있습니다. 섞인 부분을 짚어 한국어로 다시 쓰게 했지만 남았습니다.</p>{{end}}
{{if .Stale}}<p>주의: 증거와 상세 보고서 버전이 달라 확정 집계에서 제외했습니다. 갱신이 필요합니다.</p>{{end}}
{{if .Truncated}}<p>주의: 실제 도구 출력이 잘렸습니다. 완전한 재현 증거가 아닙니다.</p>{{end}}
<h4>① 판정과 영향</h4>
{{with .BusinessRuleReview}}<h5>업무 규칙 미확인 · 판정 보류</h5><p>{{.Observation}}</p><p>검토 질문(선택): {{.Question}}</p>{{end}}
<h5>관찰과 주장</h5><pre>{{if .Summary}}{{.Summary}}{{else}}추가 설명 미기록{{end}}</pre><h4>저장된 상세 설명</h4><pre>{{if .Report}}{{.Report}}{{else}}별도 상세 보고서 미작성{{end}}</pre>
<h4>② 재현 절차 및 스크린샷</h4>{{if .SourceLoadFailed}}<p>근거 불러오기 실패. 현재 결속을 확인할 수 없어 재현 단계를 제공하지 않습니다.</p>{{end}}
{{if .StepsTruncated}}<p>실행 관측 목록이 잘렸습니다. 전체 재현 절차로 해석하지 마세요.</p>{{end}}
{{range .Steps}}<section><h5>Step {{.Number}}. {{.Title}}</h5><p>{{.Method}} {{if .Path}}{{.Path}}{{else}}비민감 경로 미기록{{end}}</p><p>사전 조건: {{.Prerequisites}}</p><pre>{{.Observation}}</pre>{{if .Truncated}}<p>이 단계의 관측이 잘렸습니다.</p>{{end}}<p>시각 {{.ObservedAt}} · 원본 단계 {{.SourceStepID}} · 실행 {{.RunRef}} · 호출 {{.CallRef}} · 근거 {{.EvidenceRef}} · 증거 {{.EvidenceVersion}} / {{.EvidenceDigest}}</p>{{if eq .Capture.Status "captured"}}<figure><img src="{{captureURI .}}" alt="실행 당시 수집한 비민감 영역 캡처" style="max-width:100%;height:auto"><figcaption>캡처 {{.Capture.CapturedAt}} · SHA256 {{.Capture.Digest}}</figcaption></figure>{{else}}<p>스크린샷 미확보 — 저장된 요청 시도와 관찰 기록을 확인하세요 · 상태 {{captureStatus .Capture.Status}}</p>{{end}}</section>{{else}}<p>구조화된 실제 재현 단계 미확보. 아래 저장 근거를 확인하세요. 실행하지 않은 절차를 생성하지 않습니다.</p>{{end}}
<h4>실제 관찰 증거</h4><pre>{{if .Evidence}}{{.Evidence}}{{else}}추가 증거 본문 미기록{{end}}</pre>
<p>위 자료는 저장된 도구 출력 또는 증거 설명입니다. 실제 웹페이지 캡처가 아니며, 요청·응답 전문이나 실행 단계가 없으면 재현 완료로 해석하지 마세요.
스크린샷 부재는 결과 누락 사유가 아닙니다. 임의 HTML과 외부 링크는 실행되지 않습니다.</p>
<h4>③ 보안 조치</h4><h5>저장된 수정 제안 · 후속 검증</h5><pre>{{if .Remediation}}{{.Remediation}}{{else}}유형·관찰·대상 기술에 맞는 수정 방안 검토가 필요합니다.{{end}}</pre>
{{if .RemediationStale}}<p>저장 조치와 프롬프트의 근거 또는 생성기 버전이 바뀌었습니다. 오래된 프롬프트는 출력하지 않습니다. 다시 생성하세요.</p>{{end}}
{{with .RemediationBundle}}
<h4>기술 맞춤형 보안 설정·코드 조치</h4>
<p>조치 버전 {{.RemediationVersion}} · 입력 {{.InputDigest}} · 보고서 {{.ReportVersion}} · 증거 버전 {{.EvidenceVersion}} · 기술 정보 {{.TechnologyDigest}}</p>
<h5>수정 작업의 독립 맥락</h5><p>출처 {{sourceLabel .Context.Source}} · 컴포넌트 {{.Context.Component}} · 역할 {{.Context.ComponentRole}}</p><dl><dt>기능·엔드포인트</dt><dd>{{.Context.Endpoint}}</dd><dt>재현 사전 조건</dt><dd>{{.Context.Prerequisites}}</dd><dt>실제 관찰의 비민감 요약</dt><dd>{{.Context.Observation}}</dd><dt>유지할 정상 동작</dt><dd>{{.Context.ExpectedBehavior}}</dd><dt>차단할 취약 동작</dt><dd>{{.Context.ProhibitedBehavior}}</dd></dl><p>사용자 제공 요약은 자동 검증된 관찰이 아닙니다. 미확인 항목은 저장소와 승인된 근거에서 먼저 확인하세요.</p>
{{with contextConflicts .Context}}<p>사용자 보완과 원본 상충 가능·대조 필요: {{join . ", "}}</p>{{end}}
{{if .Context.ObservationsTruncated}}<p>관측 또는 기술 목록이 잘렸습니다. 전체 단계 연결은 미확인입니다.</p>{{end}}
{{range .Context.Observations}}<h5>보존된 원본 맥락 · {{sourceLabel .Source}}</h5>
<p>근거 {{.EvidenceRef}} · 관측 시각 {{.ObservedAt}} · 실행 {{.RunID}} · 호출 {{.CallID}} · 단계 {{.StepID}} · 선행 단계 {{join .DependsOn ", "}}</p>
<dl><dt>컴포넌트 / 역할</dt><dd>{{.Component}} / {{.ComponentRole}}</dd><dt>기능·엔드포인트</dt><dd>{{.ShownEndpoint}}</dd>
<dt>재현 전제</dt><dd>{{.Prerequisites}}</dd><dt>관측·추정 내용</dt><dd>{{.Observation}}</dd>
<dt>유지할 정상 동작</dt><dd>{{.ExpectedBehavior}}</dd><dt>차단할 취약 동작</dt><dd>{{.ProhibitedBehavior}}</dd></dl>
{{if .Truncated}}<p>이 관측 출력 또는 단계가 잘렸습니다. 완전한 재현으로 해석하지 마세요.</p>{{end}}{{end}}
{{with .MissingContextFields}}<p>보완이 필요한 맥락: {{join . ", "}}. 수정 전에 확인하세요.</p>{{end}}
<ul>{{range .Technologies}}<li>{{.Kind}}: {{.Name}} {{.Version}} · 컴포넌트 {{.Component}} / {{.ComponentRole}} · 출처 {{sourceLabel .Source}} · 확인 수준 {{.Confidence}} · 근거 {{.EvidenceRef}} · 관측 시각 {{.ObservedAt}}</li>{{else}}<li>기술 스택 미확인. 실제 저장소에서 추가 확인하세요.</li>{{end}}</ul>
<p>출처와 확인 수준은 별개입니다. 사용자 제공·수동 검토는 프로그램의 실행 관측 또는 취약점 확정이 아닙니다.</p>
{{with technologyConflicts .Technologies}}<p>기술 상충 가능·대조 필요: {{join . ", "}}. 여러 기술이 함께 쓰이는지 확인하세요.</p>{{end}}
<h5>수정해야 할 보안 조건</h5><ul>{{range .SecurityCondition}}<li>{{.}}</li>{{end}}</ul>
<h5>즉시 완화책</h5><ul>{{range .ImmediateMitigation}}<li>{{.}}</li>{{end}}</ul>
<h5>근본 수정</h5><ul>{{range .RootFix}}<li>{{.}}</li>{{end}}</ul>
<h5>설정 변경</h5><ul>{{range .Configuration}}<li>{{.}}</li>{{end}}</ul>
<h5>조건부 코드 예시</h5>{{range .CodeExample}}<pre>{{.}}</pre>{{end}}
<h5>적용 전제·정상 기능 영향</h5><ul>{{range .Assumptions}}<li>{{.}}</li>{{end}}</ul>
<h5>수정 후 검증·회귀 시험</h5><ul>{{range .Verification}}<li>{{.}}</li>{{end}}</ul>
<h5>남은 위험·확인 사항</h5><ul>{{range .ResidualRisk}}<li>{{.}}</li>{{end}}</ul>
<h4>④ AI 수정 작업용 프롬프트</h4>
<p>기본 작업 방식: 실제 수정 실행형. 저장소 확인 후 실제 코드·설정 수정과 시험을 수행하도록 지시하는 프롬프트입니다. 실행 범위는 전달받는 AI 세션의 권한을 따릅니다.</p><pre>{{.AIPrompt}}</pre>
<p>생성·복사 자체는 고객 코드를 실행하거나 수정하지 않습니다. 근거·권한 부족, 구현 불일치와 운영 작업은 별도 확인이 필요합니다.
고객이 검토만 요청한 세션의 제한을 따르며, 원격 push·PR·배포·운영 재현 권한은 이 보고서가 부여하지 않습니다.</p>
{{else}}{{if not .RemediationStale}}<p>이 출력에 유효한 저장 조치·AI 프롬프트가 없습니다. 내부 상세에서 명시적으로 생성하거나 현재 버전을 확인하세요.</p>{{end}}{{end}}
<p>모델 제안과 검증된 원인은 별개입니다. 서버 소스 위치·실제 영향 확대는 확인되지 않았습니다.
수정 후 재검증은 이 보고서 생성으로 수행되지 않습니다. 별도 승인된 실행에서 사전 조건·예상 결과·실제 결과를 대조하세요.</p>
</article>{{else}}<p>선택 범위에 저장된 결과가 없습니다. 안전 또는 검사 완료를 뜻하지 않습니다.</p>{{end}}
<h2>5장. 증적 부록</h2><p>이 파일은 증거 텍스트를 자체 포함하며 숨은 첨부 링크가 없습니다. 비밀값·원문 요청/응답·브라우저 캡처는 별도 보호 저장소에서 권한을 확인하여 열람해야 합니다.
자동 검증기가 지원하지 않는 유형은 확정으로 승격하지 않습니다. 실제 모델 탐지 성능은 이 출력 시험과 별도입니다.</p></body></html>`))

func captureStatusLabel(status string) string {
	switch status {
	case "capacity_omitted":
		return "용량 초과로 생략"
	case "binding_invalid":
		return "현재 결속·이미지 검증 실패"
	default:
		return status
	}
}

// VerdictText는 원본 처리 상태와 검증 판정을 혼합하지 않는 보고서용 표현이다.
func (e DiagnosticEntry) VerdictText() string {
	switch e.Outcome {
	case "confirmed":
		return "확정"
	case "model_supported":
		return "관찰 확인됨(모델 판정)"
	case "model_refuted":
		return "아님(모델 판정)"
	case "negative":
		return "부정"
	case "unknown":
		return "판단 불가(확인 실패·결과 불명)"
	case "not_executed":
		return "의심(미실행)"
	case "review":
		// 선택 검증 전 후보는 집계(의심)와 같은 말로 보인다(보고서 상태 '취약 의심·미재현').
		if e.AssessmentStatus == "insufficient" && e.AssessmentReason == "selected_verification_required" {
			return "의심(재현 검증 전)"
		}
		if e.AssessmentStatus == "insufficient" {
			return "판단 불가"
		}
		if e.AssessmentStatus == "unsupported" {
			return "의심(검증 미지원)"
		}
		return "의심"
	default:
		return "판정 확인 불가"
	}
}

func knownSeverity(s string) bool {
	switch s {
	case "critical", "high", "medium", "low", "info":
		return true
	}
	return false
}

// SeverityText는 예상 평가와 확정 심각도를 같은 등급 딱지로 오해하지 않게 한다.
func (e DiagnosticEntry) SeverityText() string {
	labels := map[string]string{"critical": "심각", "high": "높음", "medium": "중간", "low": "낮음", "info": "정보성"}
	label, ok := labels[e.Severity]
	if !ok || e.SourceLoadFailed || e.Outcome == "unknown" || e.Outcome == "not_executed" || e.Outcome == "negative" {
		return "위험도 미평가"
	}
	if e.Outcome == "confirmed" {
		return label
	}
	if e.Kind == "candidate" && e.Outcome == "review" && e.Status == "completed" && e.SeveritySource == "worker_estimate" && e.SeverityRationale != "" && !e.Truncated {
		return "예상 " + label
	}
	return "위험도 미평가"
}

// validAccessAttempts는 e3/v1 현재 판정 근거 시도에 붙은 최근 시도·이전 결정 시도가 결정 규칙과 맞는지다. 둘 다 현재 판정 근거가
// 결정 시도일 때만 붙고, 최근 시도는 관찰 없는 시도로 근거보다 뒤, 이전 시도는 결정 시도로 근거보다 앞이다.
func validAccessAttempts(latest DiagnosticLatestVerification) bool {
	if latest.State == "completed" && !accessCompletedVerdictMatchesReason(latest.Verdict, latest.Reason) ||
		!validAccessResult(latest.State, latest.Reason, latest.AccessResult) {
		return false
	}
	if latest.AccessRetry == nil && latest.AccessPrevious == nil {
		return true
	}
	if !AccessDecisive(latest.State, latest.Reason, latest.AccessResult) {
		return false
	}
	if r := latest.AccessRetry; r != nil {
		switch r.State {
		case "requested":
			if r.Verdict != "" || r.FollowupTaskID != 0 || r.Reason != "selected_by_user" {
				return false
			}
		case "running", "failed", "cancelled", "expired":
			if r.Verdict != "" || r.AccessResult != nil || AccessDecisive("completed", r.Reason, nil) ||
				r.State == "running" && (r.FollowupTaskID == 0 || r.Reason != "execution_started") {
				return false
			}
		case "completed":
			if r.Verdict != "insufficient" || !accessUnobservedCompletion(r.Reason, r.AccessResult) || r.FollowupTaskID == 0 ||
				!validAccessResult(r.State, r.Reason, r.AccessResult) {
				return false
			}
		default:
			return false
		}
		if r.Reason == "" || r.FollowupTaskID < 0 || r.RequestedAt.IsZero() || r.RequestedAt.Before(latest.RequestedAt) {
			return false
		}
	}
	if p := latest.AccessPrevious; p != nil {
		if !AccessDecisive(p.State, p.Reason, p.AccessResult) || !accessVerdictMatchesReason(p.Verdict, p.Reason) || p.FollowupTaskID <= 0 ||
			!validAccessResult(p.State, p.Reason, p.AccessResult) ||
			p.RequestedAt.IsZero() || p.RequestedAt.After(latest.RequestedAt) {
			return false
		}
	}
	return true
}

func accessCompletedVerdictMatchesReason(verdict, reason string) bool {
	return accessVerdictMatchesReason(verdict, reason) || verdict == "insufficient" && accessUnobservedCompletion(reason, nil)
}

// validAccessResult는 완료 기록의 E③ 결과가 그 상태·사유와 맞는지다. 결과는 완료에만 있고, 결정 시도 사유(e3_confirmed 등)와
// 재확인 실패 사유는 이 칸이 생긴 뒤 늘 결과를 갖지만, 그 전 완료 기록은 결과 없이도 받는다(nil).
func validAccessResult(state, reason string, result *DiagnosticAccessResult) bool {
	return result == nil || state == "completed" && result.ValidFor(reason)
}

func cloneAccessResult(r *DiagnosticAccessResult) *DiagnosticAccessResult {
	if r == nil {
		return nil
	}
	copy := *r
	copy.OracleReasons = append([]string(nil), r.OracleReasons...)
	copy.ProductReasons = append([]string(nil), r.ProductReasons...)
	return &copy
}

// accessUnobservedCompletion은 완료했지만 대상을 다시 보지 못한 사유(비결정 완료)인지다: 확정 단계가 대상 응답을 관찰하지 못함,
// 요청을 보냈지만 B 비교까지 가지 못한 판단 불가(e3_undecidable이고 결과의 TargetObserved 거짓, 결정안 §5),
// 후보가 선언과 안 이어짐, B 거부 뒤 신원 재확인 실패(#1103 리뷰 2026-12-05). 이 완료는 현재 판정을 바꾸지 않는다.
func accessUnobservedCompletion(reason string, result *DiagnosticAccessResult) bool {
	if reason == "e3_undecidable" && result != nil && !result.TargetObserved {
		return true
	}
	switch reason {
	case "e3_not_run", "e3_candidate_unlinked", "e3_recheck_session_expired", "e3_recheck_unverified":
		return true
	}
	return false
}

func accessVerdictMatchesReason(verdict, reason string) bool {
	switch verdict {
	case "confirmed":
		return reason == "e3_confirmed"
	case "negative":
		return reason == "e3_allowed"
	case "insufficient":
		return reason == "e3_access_denied" || reason == "e3_undecidable"
	}
	return false
}

// selectedSessionStates는 범용 검증 세션(llm/v2) 사건 상태다.
var selectedSessionStates = map[string]bool{"requested": true, "checking_stored_evidence": true, "analysis_ready": true, "awaiting_approval": true,
	"approved": true, "rejected": true, "running": true, "evidence_ready": true, "assessing": true, "completed": true, "expired": true, "failed": true,
	"cancelled": true}

// selectedModelMethod는 모델 권고 판정(model_supported·model_refuted)을 낼 수 있는 선택 검증 방법이다.
func selectedModelMethod(method string) bool { return method == "llm/v1" || method == "llm/v2" }

// validSelectedModelReview는 모델 권고 검증의 업무 질문·감사 관찰·결론 칸을 본다. finalOptional이면 결론의 주장·근거 말고는 빈
// 칸을 받는다(세션이 프로그램 사유로 끝낸 판단 불가 결론).
func validSelectedModelReview(latest *DiagnosticLatestVerification, size *int, finalOptional bool) bool {
	if len(latest.BusinessQuestions) > 4 {
		return false
	}
	for i := range latest.BusinessQuestions {
		q := &latest.BusinessQuestions[i]
		if q.QuestionIndex != i+1 || q.Question == "" || len(q.Question) > 1024 || len(q.Answer) > 4096 ||
			(q.Answered && (q.Answer == "" || q.AnsweredAt.IsZero()) || !q.Answered && (q.Answer != "" || !q.AnsweredAt.IsZero())) {
			return false
		}
		*size += len(q.Question) + len(q.Answer)
		if *size > MaxDiagnosticReportBytes {
			return false
		}
	}
	seenCalls, seenAttempts := map[string]bool{}, map[string]bool{}
	for _, source := range latest.Sources {
		if source.CallRef == "" || source.AttemptRef == "" || len(source.ObservationDigest) != 64 ||
			seenCalls[source.CallRef] || seenAttempts[source.AttemptRef] {
			return false
		}
		seenCalls[source.CallRef], seenAttempts[source.AttemptRef] = true, true
	}
	if latest.Final != nil {
		fields := []*string{&latest.Final.Claim, &latest.Final.Reason, &latest.Final.NormalExplanation,
			&latest.Final.Limitations, &latest.Final.Remediation, &latest.Final.VerificationCriteria}
		for i, field := range fields {
			if *field == "" && (!finalOptional || i < 2) || len(*field) > 4096 {
				return false
			}
			*size += len(*field)
			if *size > MaxDiagnosticReportBytes {
				return false
			}
		}
	}
	return true
}
