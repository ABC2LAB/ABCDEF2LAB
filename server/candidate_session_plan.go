package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/Autumn-27/artex/candidateverify"
	"github.com/Autumn-27/artex/claimverify"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/report"
)

// candidateRoundPlanV1은 범용 검증 세션(llm/v2)의 라운드 계획 형식이다. 저장 경계(diagnostic_candidate_session_plan_bind)가 같은
// 판본 문자열과 결속 칸을 검사한다.
const candidateRoundPlanV1 = "candidate-round-plan/v1"

const (
	// candidateRoundPlanTTL은 라운드 계획의 승인 대기 시간이다(llm/v1 계획과 같음).
	candidateRoundPlanTTL = 10 * time.Minute
	// candidateRoundPlanMinTTL보다 짧게 남으면 계획을 만들지 않는다(승인할 시간이 없음).
	candidateRoundPlanMinTTL = time.Minute
	// candidateRoundPlanSeconds는 라운드 실행 시간 상한이다(llm/v1 계획과 같은 값, 설치 예산이 더 작으면 그 값).
	candidateRoundPlanSeconds = 90
	// candidateRoundPlanBytes는 저장 표 CHECK(octet_length ≤ 8192)와 같다.
	candidateRoundPlanBytes = 8 << 10
	// candidateRoundMaxActions는 라운드당 행동 상한이다(claimverify 제안 상한·llm/v1 계획 상한과 같음).
	candidateRoundMaxActions = 3
	// candidateRoundMaxNumber는 사건 표 라운드 상한(0~8)과 같다.
	candidateRoundMaxNumber = 8
)

// ReasonActionOutsideScope는 모델 행동이 지금 작업 범위·대상 승인 밖이라 라운드 계획에서 뺀 사유다.
const ReasonActionOutsideScope = "action_outside_approved_scope"

var (
	ErrCandidateRoundPlan    = errors.New("candidate_round_plan_unavailable")
	ErrCandidateSessionScope = errors.New(CandidateAccountVerificationUnavailable)
)

// CandidateRoundPlanAction은 라운드 계획 행동이다. 실행 칸(목적·메서드·정확한 경로·종류·질의·헤더)은 llm/v1 계획 행동과 같은
// 의미이고, 관찰 역할·사실·근거는 프로그램이 정해 승인 digest에 묶는다. 역할은 모델이 정하지 않는다.
type CandidateRoundPlanAction struct {
	CandidateLLMPlanAction
	Role  claimverify.Role `json:"role"`
	Facts []string         `json:"facts"`
	Basis []string         `json:"basis,omitempty"`
}

// CandidateRoundPlan은 라운드 하나의 불변 계획이다. 바로 앞 검토 전이 digest(review_digest)·원본 후보·대상 판본에 묶이고,
// 운영자가 이 정확한 digest를 승인해야 보호 실행기가 새 후속 task로 보낸다. 계정 칸은 없다(9칸-2a: 익명 원본만 계획한다).
type CandidateRoundPlan struct {
	Version         string                     `json:"version"`
	TaskID          int64                      `json:"task_id"`
	CandidateID     int64                      `json:"candidate_id"`
	EvidenceDigest  string                     `json:"evidence_digest"`
	OriginalRunRef  string                     `json:"original_run_ref"`
	Round           int                        `json:"round"`
	ReviewDigest    string                     `json:"review_digest"`
	TargetID        string                     `json:"target_id"`
	TargetRevision  uint64                     `json:"target_revision"`
	Origin          string                     `json:"origin"`
	ExcludedPaths   []string                   `json:"excluded_paths,omitempty"`
	Actions         []CandidateRoundPlanAction `json:"actions"`
	MaxRequests     int                        `json:"max_requests"`
	DurationSeconds int                        `json:"duration_seconds"`
	ApprovedAt      time.Time                  `json:"target_approved_at"`
	ExpiresAt       time.Time                  `json:"expires_at"`
}

func candidateRoundPlanDigest(p CandidateRoundPlan) (string, error) {
	raw, err := json.Marshal(p)
	if err != nil || len(raw) > candidateRoundPlanBytes {
		return "", ErrCandidateRoundPlan
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// ExecutionPlan은 보호 실행기가 읽는 실행 칸만 옮긴 보기다(정책 규칙 이름·관찰 대조는 llm/v1 그대로). 저장·승인 대상이 아니고
// digest는 늘 라운드 계획의 것을 쓴다.
func (p CandidateRoundPlan) ExecutionPlan() CandidateLLMPlan {
	out := CandidateLLMPlan{Version: candidateRoundPlanV1, TaskID: p.TaskID, CandidateID: p.CandidateID, EvidenceDigest: p.EvidenceDigest,
		OriginalRunRef: p.OriginalRunRef, AnalysisDigest: p.ReviewDigest, TargetID: p.TargetID, TargetRevision: p.TargetRevision,
		Origin: p.Origin, ExcludedPaths: slices.Clone(p.ExcludedPaths), MaxRequests: p.MaxRequests, DurationSeconds: p.DurationSeconds,
		ApprovedAt: p.ApprovedAt, ExpiresAt: p.ExpiresAt}
	for _, a := range p.Actions {
		action := a.CandidateLLMPlanAction
		action.Query, action.Headers = maps.Clone(a.Query), maps.Clone(a.Headers)
		out.Actions = append(out.Actions, action)
	}
	return out
}

// candidateRoundRole은 행동의 관찰 역할이다: 정상 대조 종류면 정상 대조, 원본과 같은 함수·요청 조건이면 재현, 아니면 보조다.
func candidateRoundRole(action CandidateLLMPlanAction, original *candidateverify.StoredObservationV2) claimverify.Role {
	switch {
	case action.Kind == "normal_control":
		return claimverify.RoleNormalControl
	case original != nil && selectedActionMatchesObservation(action, original.Source.Observation):
		return claimverify.RoleReproduction
	}
	return claimverify.RoleProbe
}

// candidateRoundPlanStillApproved는 라운드 계획이 지금도 작업 범위·대상 승인 안인지다. 계획을 만들 때·승인할 때·송신 직전에
// 같은 검사를 쓴다. 행동 하나 검사는 llm/v1 계획과 같은 함수다.
func candidateRoundPlanStillApproved(now time.Time, p CandidateRoundPlan, original diagnosisprep.Input, scope diagnosisprep.Scope, target diagnosisprep.ProductTarget) bool {
	expectedExcluded := []string(nil)
	if original.ExcludedPaths != "" {
		expectedExcluded = strings.Split(original.ExcludedPaths, "\n")
	}
	if p.Version != candidateRoundPlanV1 || p.TaskID <= 0 || p.CandidateID <= 0 || !candidateVerificationDigest.MatchString(p.EvidenceDigest) ||
		p.OriginalRunRef == "" || p.Round < 1 || p.Round > candidateRoundMaxNumber || !candidateVerificationDigest.MatchString(p.ReviewDigest) ||
		p.TargetID != target.ID || p.TargetRevision != target.Revision || p.Origin != target.Origin || p.ApprovedAt != target.ApprovedAt ||
		target.State != "approved" || !now.Before(p.ExpiresAt) || !now.Before(target.ExpiresAt) || !now.Before(scope.ExpiresAt) ||
		scope.TargetRef != target.ID || scope.Origin != target.Origin || !slices.Equal(p.ExcludedPaths, expectedExcluded) ||
		len(p.Actions) < 1 || len(p.Actions) > candidateRoundMaxActions || p.MaxRequests != len(p.Actions) ||
		p.DurationSeconds != candidateRoundPlanSeconds || !candidateVerificationOrigin.MatchString(p.Origin) {
		return false
	}
	if origin, ok := candidateInputOrigin(original); !ok || origin != p.Origin {
		return false
	}
	seen := map[string]bool{}
	for _, a := range p.Actions {
		if !candidateActionApproved(a.CandidateLLMPlanAction, p.ExcludedPaths, scope, target) ||
			a.Role != claimverify.RoleReproduction && a.Role != claimverify.RoleNormalControl && a.Role != claimverify.RoleProbe ||
			(a.Role == claimverify.RoleNormalControl) != (a.Kind == "normal_control") ||
			len(a.Facts) < 1 || len(a.Facts) > claimverify.MaxFacts || len(a.Basis) > candidateRoundMaxBasis {
			return false
		}
		key := candidateRoundActionKey(a.CandidateLLMPlanAction)
		if seen[key] {
			return false
		}
		seen[key] = true
	}
	return true
}

// candidateInputOrigin은 원본 작업 입력 URL의 origin이다(llm/v1 계획 검사와 같은 계산).
func candidateInputOrigin(original diagnosisprep.Input) (string, bool) {
	parsed, err := url.Parse(original.TargetURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", false
	}
	return parsed.Scheme + "://" + parsed.Host, true
}

// candidateRoundMaxBasis는 행동 근거(관찰 call_ref) 상한이다(claimverify 제안 출처 상한과 같음).
const candidateRoundMaxBasis = 8

// CandidateRoundPlanStillApproved는 보호 실행기가 실행 직전·송신 직전에 쓰는 같은 검사다.
func CandidateRoundPlanStillApproved(now time.Time, p CandidateRoundPlan, original diagnosisprep.Input, scope diagnosisprep.Scope, target diagnosisprep.ProductTarget) bool {
	return candidateRoundPlanStillApproved(now, p, original, scope, target)
}

// candidateRoundActionKey는 세션 반복 상한이 세는 요청 열쇠다(claimverify.ProposedAction.Key와 같은 칸).
func candidateRoundActionKey(a CandidateLLMPlanAction) string {
	return claimverify.ProposedAction{Method: a.Method, Path: a.ExactPath, Kind: a.Kind, Query: a.Query, Headers: a.Headers}.Key()
}

// CandidateRoundDropped는 라운드 계획을 만들 때 범위 검사로 뺀 행동이다(전이 행동 순서 번호).
type CandidateRoundDropped struct {
	Index  int    `json:"index"`
	Reason string `json:"reason"`
}

// makeCandidateRoundPlan은 최신 검토 전이의 행동(claimverify.Decide가 이미 거른 것)으로 라운드 계획을 만든다. 모델 출력을
// 다시 해석하지 않는다. 지금 범위 밖인 행동은 빼고 사유를 돌려준다. 원본 관찰에 계정이 붙어 있으면 만들지 않는다(9칸-2a).
func makeCandidateRoundPlan(now time.Time, selected CandidateSelectedContext, round int, reviewDigest string, actions []claimverify.ProposedAction,
	original diagnosisprep.Input, scope diagnosisprep.Scope, target diagnosisprep.ProductTarget) (CandidateRoundPlan, string, []CandidateRoundDropped, error) {
	candidate := selected.Candidate
	if candidate.Validate() != nil || ownershipIDORCandidate(candidate) || round < 1 || round > candidateRoundMaxNumber ||
		!candidateVerificationDigest.MatchString(reviewDigest) || len(actions) < 1 || len(actions) > candidateRoundMaxActions ||
		target.State != "approved" || target.Revision == 0 || target.ApprovedAt.IsZero() ||
		!now.Before(target.ExpiresAt) || !now.Before(scope.ExpiresAt) {
		return CandidateRoundPlan{}, "", nil, ErrCandidateRoundPlan
	}
	switch candidateSessionPlanBlocked(selected) {
	case "":
	case CandidateAccountVerificationUnavailable:
		return CandidateRoundPlan{}, "", nil, ErrCandidateSessionScope
	default:
		return CandidateRoundPlan{}, "", nil, ErrCandidateRoundPlan
	}
	until := now.Add(candidateRoundPlanTTL)
	if target.ExpiresAt.Before(until) {
		until = target.ExpiresAt
	}
	if scope.ExpiresAt.Before(until) {
		until = scope.ExpiresAt
	}
	if until.Sub(now) < candidateRoundPlanMinTTL {
		return CandidateRoundPlan{}, "", nil, ErrCandidateRoundPlan
	}
	p := CandidateRoundPlan{Version: candidateRoundPlanV1, TaskID: candidate.TaskID, CandidateID: candidate.ID, EvidenceDigest: candidate.EvidenceDigest,
		OriginalRunRef: candidate.RunRef, Round: round, ReviewDigest: reviewDigest, TargetID: target.ID, TargetRevision: target.Revision,
		Origin: target.Origin, DurationSeconds: candidateRoundPlanSeconds, ApprovedAt: target.ApprovedAt, ExpiresAt: until}
	if original.ExcludedPaths != "" {
		p.ExcludedPaths = strings.Split(original.ExcludedPaths, "\n")
	}
	var dropped []CandidateRoundDropped
	for i, a := range actions {
		action, ok := candidateRoundActionInScope(a, p.ExcludedPaths, scope, target)
		if !ok {
			dropped = append(dropped, CandidateRoundDropped{Index: i, Reason: ReasonActionOutsideScope})
			continue
		}
		p.Actions = append(p.Actions, CandidateRoundPlanAction{CandidateLLMPlanAction: action,
			Role: candidateRoundRole(action, selected.OriginalObservation), Facts: slices.Clone(a.Facts), Basis: slices.Clone(a.Basis)})
	}
	if len(p.Actions) == 0 {
		return CandidateRoundPlan{}, "", dropped, ErrCandidateRoundPlan
	}
	p.MaxRequests = len(p.Actions)
	if !candidateRoundPlanStillApproved(now, p, original, scope, target) {
		return CandidateRoundPlan{}, "", dropped, ErrCandidateRoundPlan
	}
	digest, err := candidateRoundPlanDigest(p)
	if err != nil {
		return CandidateRoundPlan{}, "", dropped, err
	}
	return p, digest, dropped, nil
}

// candidateRoundActionInScope는 제안 행동을 실행 행동 모양으로 바꾸고 지금 대상 범위(작업 범위·대상 승인 메서드·경로, 제외 경로)
// 안인지 본다. 검토 단계(범위 밖 미리 빼기)와 계획 만들기·실행 직전 재검사가 같은 검사를 쓴다.
func candidateRoundActionInScope(a claimverify.ProposedAction, excluded []string, scope diagnosisprep.Scope, target diagnosisprep.ProductTarget) (CandidateLLMPlanAction, bool) {
	action := CandidateLLMPlanAction{Purpose: a.Purpose, Method: a.Method, ExactPath: a.Path, Kind: a.Kind,
		Query: maps.Clone(a.Query), Headers: maps.Clone(a.Headers)}
	return action, len(a.Body) == 0 && len(a.InputFrom) == 0 && candidateActionApproved(action, excluded, scope, target)
}

// CandidateSessionScope는 지금 설치 대상 범위다(원본 작업 입력·작업 범위·제품 대상). 검토 단계가 범위 밖 행동을 미리 빼서 다음
// 모델 입력이 그 사유를 보게 한다. 송신 권한을 주지 않는다(계획 승인·실행 직전 재검사는 따로 한다).
type CandidateSessionScope struct {
	Input  diagnosisprep.Input
	Scope  diagnosisprep.Scope
	Target diagnosisprep.ProductTarget
}

func (s CandidateSessionScope) allows(a claimverify.ProposedAction) bool {
	var excluded []string
	if s.Input.ExcludedPaths != "" {
		excluded = strings.Split(s.Input.ExcludedPaths, "\n")
	}
	_, ok := candidateRoundActionInScope(a, excluded, s.Scope, s.Target)
	return ok
}

// candidateSessionPlanBlocked는 라운드를 계획할 수 없는 고정 사유다(비면 계획할 수 있음). 원본 관찰이 없으면 비교 기준이 없어
// 어떤 재현도 결정적 판정을 만들 수 없다(llm/v1 계획도 원본 관찰을 요구한다). 원본이 익명임을 증명하지 못하면(계정 붙음·인증
// 문맥 불명) 같은 계정 문맥을 재현할 수 없어 계획하지 않는다(9칸-2a, 익명 실행으로 대신하지 않음).
func candidateSessionPlanBlocked(selected CandidateSelectedContext) string {
	o := selected.OriginalObservation
	switch {
	case o == nil:
		return claimverify.ReasonOriginalUnavailable
	case o.Source.Observation.RequestAuthContext != "none" || o.Source.Observation.RequestAccountRef != "":
		return CandidateAccountVerificationUnavailable
	}
	return ""
}

// CandidateSessionPlanBlocked는 실행 역할이 저장된 원본을 다시 읽고 익명 라운드 허용 여부를 검사할 때 쓴다.
func CandidateSessionPlanBlocked(selected CandidateSelectedContext) string {
	return candidateSessionPlanBlocked(selected)
}

// CandidateRoundApproval은 승인된 라운드의 결속이다.
type CandidateRoundApproval struct {
	Round           int
	ApprovalEventID int64
}

// ReadApprovedCandidateRoundPlan은 최신 사건이 승인(approved)인 라운드의 계획을 읽어 저장 결속·원본 후보·회차를 다시 검사한다.
// 실행 결속이 이미 있으면(다른 일꾼이 시작함) 거부한다. 부르는 쪽은 요청 행을 잠근 트랜잭션을 넘긴다.
func ReadApprovedCandidateRoundPlan(ctx context.Context, tx *sql.Tx, requestID int64, requestedDigest string) (CandidateRoundPlan, CandidateRoundApproval, error) {
	if ctx == nil || ctx.Err() != nil || tx == nil || requestID <= 0 || !candidateVerificationDigest.MatchString(requestedDigest) {
		return CandidateRoundPlan{}, CandidateRoundApproval{}, ErrCandidateExecutionBinding
	}
	var taskID, candidateID, evidenceVersion, explorationID, approvalEvent int64
	var evidenceDigest, runRef, method, requester, storedDigest, decision, latestState, reviewDigest string
	var round, latestRound int
	var planJSON []byte
	var expiresAt time.Time
	var bound bool
	err := tx.QueryRowContext(ctx, `SELECT q.task_id,q.candidate_id,q.original_evidence_version,q.original_evidence_digest,q.original_run_ref,q.method,q.requester,
p.round,p.plan,p.plan_digest,p.expires_at,d.decision,r.transition_digest,latest.id,latest.process_state,latest.round,t.exploration_id,
EXISTS (SELECT 1 FROM diagnostic_candidate_verification_round_executions x WHERE x.request_id=q.id AND x.round=p.round)
FROM diagnostic_candidate_verification_requests q
JOIN LATERAL (SELECT id,process_state,round FROM diagnostic_candidate_verification_events WHERE request_id=q.id ORDER BY step DESC LIMIT 1) latest ON true
JOIN diagnostic_candidate_verification_round_plans p ON p.request_id=q.id AND p.round=latest.round
JOIN diagnostic_candidate_verification_round_decisions d ON d.request_id=q.id AND d.round=p.round AND d.plan_digest=p.plan_digest
JOIN diagnostic_candidate_verification_reviews r ON r.request_id=q.id AND r.seq=p.review_seq
JOIN tasks t ON t.id=q.task_id AND t.deleted_at IS NULL
WHERE q.id=$1`, requestID).Scan(&taskID, &candidateID, &evidenceVersion, &evidenceDigest, &runRef, &method, &requester,
		&round, &planJSON, &storedDigest, &expiresAt, &decision, &reviewDigest, &approvalEvent, &latestState, &latestRound, &explorationID, &bound)
	if err != nil || method != "llm/v2" || requester != "ARTEX" || storedDigest != requestedDigest || decision != "approved" ||
		latestState != "approved" || latestRound != round || bound || !time.Now().Before(expiresAt) {
		return CandidateRoundPlan{}, CandidateRoundApproval{}, ErrCandidateExecutionBinding
	}
	var plan CandidateRoundPlan
	if strictJSON(planJSON, &plan) != nil || plan.TaskID != taskID || plan.CandidateID != candidateID || plan.EvidenceDigest != evidenceDigest ||
		plan.OriginalRunRef != runRef || plan.Round != round || plan.ReviewDigest != reviewDigest ||
		plan.ExpiresAt.Sub(expiresAt).Abs() > time.Microsecond {
		return CandidateRoundPlan{}, CandidateRoundApproval{}, ErrCandidateExecutionBinding
	}
	if digest, err := candidateRoundPlanDigest(plan); err != nil || digest != requestedDigest {
		return CandidateRoundPlan{}, CandidateRoundApproval{}, ErrCandidateExecutionBinding
	}
	if err := candidateSessionOriginalCurrent(ctx, tx, explorationID, taskID, candidateID, evidenceVersion, evidenceDigest, runRef); err != nil {
		return CandidateRoundPlan{}, CandidateRoundApproval{}, err
	}
	return plan, CandidateRoundApproval{Round: round, ApprovalEventID: approvalEvent}, nil
}

// candidateSessionOriginalCurrent는 원본 후보가 그대로이고(울타리 안, 같은 근거 판본·digest), 접근통제 후보도 E③ 연결 후보도
// 아니며, 원본 회차가 선택 검증 판본으로 끝난 그 회차인지다.
func candidateSessionOriginalCurrent(ctx context.Context, tx *sql.Tx, explorationID, taskID, candidateID, evidenceVersion int64, evidenceDigest, runRef string) error {
	candidate, found, err := db.ReadDiagnosticCandidateWithFence(ctx, tx, explorationID, taskID, candidateID)
	linkedE3, linkErr := candidateClaimedByE3(ctx, tx, taskID, candidateID)
	if err != nil || !found || candidate.Validate() != nil || candidate.EvidenceVersion != evidenceVersion || candidate.EvidenceDigest != evidenceDigest ||
		candidate.RunRef != runRef || ownershipIDORCandidate(candidate) || CandidateAccessPolicyKind(candidate) != "" || linkErr != nil || linkedE3 {
		return ErrCandidateExecutionBinding
	}
	run, err := readDiagnosticRun(ctx, tx, taskID)
	if err != nil || run == nil || run.State != report.DiagnosticRunCompleted || run.RunRef != runRef ||
		run.VerificationVersion != diagnosisVerificationSelected {
		return ErrCandidateExecutionBinding
	}
	return nil
}
