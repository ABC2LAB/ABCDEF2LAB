package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/artex/candidateverify"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/diagnosisflow"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/internal/pathscope"
	"github.com/Autumn-27/artex/learnedlogin"
)

var ErrCandidateLLMPlan = errors.New("candidate_llm_plan_unavailable")
var selectedExactPath = regexp.MustCompile(`^/[A-Za-z0-9._~/-]{0,255}$`)

func ownershipIDORCandidate(candidate db.DiagnosticCandidate) bool {
	for _, label := range []string{candidate.VulnClass, candidate.VerificationClaim, candidate.Name} {
		value := strings.ToLower(label)
		if strings.Contains(value, "idor") || strings.Contains(value, "bola") || strings.Contains(value, "object-level authorization") ||
			strings.Contains(value, "object level authorization") {
			return true
		}
	}
	return false
}

// E③'s product issuance is a second, structured fence. A candidate already
// claimed by an E③ issuance cannot acquire an LLM verdict even if its model
// supplied name and class avoid the usual IDOR words.
func candidateClaimedByE3(ctx context.Context, tx *sql.Tx, taskID, candidateID int64) (bool, error) {
	if ctx == nil || tx == nil || taskID <= 0 || candidateID <= 0 {
		return false, ErrCandidateLLMPlan
	}
	ref, _ := json.Marshal([]string{"candidate-" + strconv.FormatInt(candidateID, 10)})
	var linked bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM e3_verdict_issuances
WHERE task_id=$1 AND source_kind='product' AND candidate_refs @> $2::jsonb)`, taskID, ref).Scan(&linked)
	if err != nil {
		return false, ErrCandidateLLMPlan
	}
	return linked, nil
}

// CandidateAccountVerificationUnavailable은 계정 붙은 후보를 선택 검증(#950)에서 검증하지 않는다는 고정 사유다(9칸-2a,
// 2026-11-29). 계획 API · 승인 API 의 409 와 실행 종료 이벤트가 같은 이름을 쓴다(사유 이름 목록 하나). 대상 로그인 방식(9칸)이
// 있어도 같고, 모델 로그인 연결(D · A) 전까지다. 대상에는 아무것도 보내지 않는다.
const CandidateAccountVerificationUnavailable = "candidate_account_verification_unavailable"

// candidateLLMPlanAccountBound는 계획이 계정 결속(계정 참조 또는 로그인 준비)을 요구하는지다.
func candidateLLMPlanAccountBound(plan CandidateLLMPlan) bool {
	return plan.AccountRef != "" || plan.AuthPreparation != nil
}

type CandidateLLMPlanAction struct {
	Purpose   string            `json:"purpose"`
	Method    string            `json:"method"`
	ExactPath string            `json:"exact_path"`
	Kind      string            `json:"kind,omitempty"`
	Query     map[string]string `json:"query,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
}

// CandidateLLMAuthPreparation은 승인 계획의 인증 준비 구조다. 값(아이디·비밀번호·세션·CSRF)은 없다.
//   - candidate-llm-plan/v1(로그인 설정 9칸): method·exact_path·login_digest(9칸 전체 digest)만. 칸 모양·digest는 그대로다.
//   - candidate-llm-plan/v2(학습 로그인, docs/contracts/selected-candidate-learned-login.md): kind가 learned_login/v1(같은 경로
//     준비) 또는 learned_login/v2(별도 경로 CSRF), login_digest는 학습 방법의 method_sha256, prep_*는 준비 GET 하나(필요할 때),
//     requests는 인증 준비 요청 수(1 또는 2), trust는 계획을 만들 때 확인한 방법의 검증 수준(verified만, 2026-11-27 팀 결정),
//     verified_ref는 그 검증 사건(E③ login_method_verified 줄)의 비밀 없는 참조다. 검증이 해제되거나 다른 검증 사건으로
//     바뀌면 승인 계획과 달라져 실행·송신 직전 대조에서 멈춘다.
type CandidateLLMAuthPreparation struct {
	Method      string `json:"method"`
	ExactPath   string `json:"exact_path"`
	LoginDigest string `json:"login_digest"`
	Kind        string `json:"kind,omitempty"`
	PrepMethod  string `json:"prep_method,omitempty"`
	PrepPath    string `json:"prep_path,omitempty"`
	Requests    int    `json:"requests,omitempty"`
	Trust       string `json:"trust,omitempty"`
	VerifiedRef string `json:"verified_ref,omitempty"`
	// ContrastRequests는 학습 로그인 실행의 인증 대조 요청 상한이다(docs/contracts/selected-candidate-learned-login.md §4-1).
	// 세션을 실어 '열림'인 계획 GET과 같은 URL로 세션 없는 GET을 URL마다 하나, 서로 다른 GET URL 수만큼(최대 3) 보낸다.
	// 로그인 설정(9칸) 계획에는 없다.
	ContrastRequests int `json:"contrast_requests,omitempty"`
}

const (
	candidateLLMPlanV1 = "candidate-llm-plan/v1"
	candidateLLMPlanV2 = "candidate-llm-plan/v2"
	// 학습 로그인 준비 유형. v1은 로그인 경로의 준비 GET(또는 준비 없음), v2는 출처가 결속된 별도 경로 준비 GET이다.
	CandidateAuthLearnedV1 = "learned_login/v1"
	CandidateAuthLearnedV2 = "learned_login/v2"
	// 선택 후보 검증이 쓰는 학습 방법의 검증 수준이다. #950은 verified 방법만 쓴다(2026-11-27 팀 결정, 개발 계획 "#950 학습
	// 방법 로그인과 9칸-1 후속": learned는 가입·탈퇴 POST를 거르지 못함). verified: 같은 방법·지금 대상 판·자격 판의 E③
	// 다시 로그인 성공(login_method_verified)이 그 방법이 지금 것이 된 뒤에 있고 해제되지 않음.
	CandidateLoginTrustVerified = "verified"
	// 아래 둘은 원본 회차 기록 재대조의 출처 수준이다. 계획 신뢰 수준으로 쓰지 않고(verified를 대신하지 않음), verified
	// 방법의 원본 시도가 지금도 보호 기록과 맞는지 다시 볼 때의 결과로만 쓴다. exploration_observed: 탐색 경계 근거 v2로 대조함.
	// e2_audited: 진단 단계 원본 시도가 원본 회차 E② 감사 저널(실행 감사 키로 끝까지 검증한 사본)의 같은 호출·시도 결과와 맞음.
	CandidateLoginTrustExplorationObserved = "exploration_observed"
	CandidateLoginTrustE2Audited           = "e2_audited"
)

// CandidateLearnedLogin은 제품 계층이 고른, 선택 후보 검증에 쓸 학습 방법이다(값 없음). VerifiedRef는 그 방법을 검증한
// E③ 사건의 참조다.
type CandidateLearnedLogin struct {
	Method      learnedlogin.Method
	Trust       string
	VerifiedRef string
}

// CandidatePlanAuth는 인증된 원본 후보의 인증 준비 원천이다. 둘 중 하나만 있다.
type CandidatePlanAuth struct {
	Configured *diagnosisprep.TargetLogin
	Learned    *CandidateLearnedLogin
}

// validCandidateLoginTrust는 계획에 묶을 수 있는 학습 방법 검증 수준이다. verified만 받는다(출처 재대조 수준은 계획 신뢰가 아님).
func validCandidateLoginTrust(trust string) bool {
	return trust == CandidateLoginTrustVerified
}

// CandidateLLMAuthRequests는 계획의 인증 준비 요청 수다(없음 0, 9칸 POST 1, 학습 로그인 1 또는 2).
func CandidateLLMAuthRequests(a *CandidateLLMAuthPreparation) int {
	switch {
	case a == nil:
		return 0
	case a.Kind == "":
		return 1
	}
	return a.Requests
}

// candidateLLMMaxContrastRequests는 학습 로그인 실행의 인증 대조 요청 상한이다(모델 로그인 계약 §4의 시도당 대조 URL 기본
// 3과 같음, 2026-12-04 사용자 결정).
const candidateLLMMaxContrastRequests = 3

// CandidateContrastRequests는 계획 행동에서 대조 요청 상한을 센다: 서로 다른 GET URL(경로·질의 값) 수, 최대 3이다. HEAD는
// 본문·대조 규칙이 없어 세지 않는다.
func CandidateContrastRequests(actions []CandidateLLMPlanAction) int {
	seen := map[string]bool{}
	for _, action := range actions {
		if action.Method == http.MethodGet {
			seen[action.ExactPath+"?"+selectedActionQuery(action.Query)] = true
		}
	}
	return min(len(seen), candidateLLMMaxContrastRequests)
}

// CandidateLLMPlanRequests는 승인 계획의 실행당 총 요청 상한이다: 행동 + 인증 준비 요청 + 인증 대조 요청.
func CandidateLLMPlanRequests(p CandidateLLMPlan) int {
	total := len(p.Actions) + CandidateLLMAuthRequests(p.AuthPreparation)
	if p.AuthPreparation != nil {
		total += p.AuthPreparation.ContrastRequests
	}
	return total
}

// CandidateLearnedAuthPreparation은 학습 방법에서 v2 계획의 인증 준비 구조를 만든다. 방법을 재현할 수 없거나 출처 수준이
// 정책 밖이면 nil이다.
func CandidateLearnedAuthPreparation(l CandidateLearnedLogin) *CandidateLLMAuthPreparation {
	m := l.Method.Clone()
	if m.Validate() != "" || m.Method != "POST" || !validCandidateLoginTrust(l.Trust) || !candidateVerificationDigest.MatchString(l.VerifiedRef) {
		return nil
	}
	a := &CandidateLLMAuthPreparation{Method: m.Method, ExactPath: m.Path, LoginDigest: m.Digest(), Kind: CandidateAuthLearnedV1, Requests: 1, Trust: l.Trust,
		VerifiedRef: l.VerifiedRef}
	if len(m.FieldSources) > 0 {
		a.Kind = CandidateAuthLearnedV2
	}
	if m.NeedsPrep() {
		a.PrepMethod, a.PrepPath, a.Requests = "GET", m.PrepPath(), 2
	}
	return a
}

// candidateRiskyLoginPath는 학습 로그인 경로의 위험 동작 단어 검사다(원래 경로와 한 번 푼 경로, E③ 재사용과 같음).
func candidateRiskyLoginPath(method, raw string) bool {
	decoded, err := url.PathUnescape(raw)
	return err != nil || diagnosisflow.RiskyRequest(method, raw) || diagnosisflow.RiskyRequest(method, decoded)
}

// The login contract has no credential values. Binding its complete shape
// prevents a changed token extractor or cookie name from silently changing
// the approved verification request.
func candidateLoginDigest(login diagnosisprep.TargetLogin) string {
	if !diagnosisprep.ValidTargetLogin(login) {
		return ""
	}
	raw, err := json.Marshal(login)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func CandidateLoginDigest(login diagnosisprep.TargetLogin) string {
	return candidateLoginDigest(login)
}

// CandidateLLMPlan is a reviewable proposal for one selected candidate. The
// protected executor must recheck every field; this object is never a lease.
type CandidateLLMPlan struct {
	Version         string                       `json:"version"`
	TaskID          int64                        `json:"task_id"`
	CandidateID     int64                        `json:"candidate_id"`
	EvidenceDigest  string                       `json:"evidence_digest"`
	OriginalRunRef  string                       `json:"original_run_ref"`
	AnalysisDigest  string                       `json:"analysis_digest"`
	AccountRef      string                       `json:"account_ref,omitempty"`
	AuthPreparation *CandidateLLMAuthPreparation `json:"auth_preparation,omitempty"`
	TargetID        string                       `json:"target_id"`
	TargetRevision  uint64                       `json:"target_revision"`
	Origin          string                       `json:"origin"`
	ExcludedPaths   []string                     `json:"excluded_paths,omitempty"`
	Actions         []CandidateLLMPlanAction     `json:"actions"`
	MaxRequests     int                          `json:"max_requests"`
	DurationSeconds int                          `json:"duration_seconds"`
	// FirstReadStatus는 인증 계획의 첫 행동이 원본 인증 관찰과 같은 재현일 때 그 원본의 응답 상태다(값 없음). 실행기는 첫 인증
	// 읽기가 2xx가 아니면 이 상태와 같을 때만 같은 인증 문맥의 응답으로 보고 다음 행동을 보낸다. 0이면 비교할 원본이 없다.
	FirstReadStatus int       `json:"first_read_status,omitempty"`
	ApprovedAt      time.Time `json:"target_approved_at"`
	ExpiresAt       time.Time `json:"expires_at"`
}

func candidateLLMPlanDigest(p CandidateLLMPlan) (string, error) {
	raw, err := json.Marshal(p)
	if err != nil || len(raw) > 4096 {
		return "", ErrCandidateLLMPlan
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func candidateLLMPlanMatchesAnalysis(p CandidateLLMPlan, analysis candidateAnalysisView) bool {
	if p.AnalysisDigest != analysis.Digest || len(p.Actions) != len(analysis.Proposal.Actions) {
		return false
	}
	for i, action := range p.Actions {
		proposal := analysis.Proposal.Actions[i]
		if action.Purpose != proposal.Purpose || action.Method != proposal.Method || action.ExactPath != proposal.PathHint || action.Kind != proposal.Kind ||
			!maps.Equal(action.Query, proposal.Query) || !maps.Equal(action.Headers, proposal.Headers) {
			return false
		}
	}
	return true
}

func validSelectedExactPath(path string) bool {
	if !selectedExactPath.MatchString(path) || strings.Contains(path, "//") {
		return false
	}
	for _, segment := range strings.Split(path, "/") {
		if segment == "." || segment == ".." {
			return false
		}
	}
	return pathscope.Allows(path, false, "="+path)
}

func candidateLLMPlanStillApproved(now time.Time, p CandidateLLMPlan, original diagnosisprep.Input, scope diagnosisprep.Scope, target diagnosisprep.ProductTarget) bool {
	expectedExcluded := []string(nil)
	if original.ExcludedPaths != "" {
		expectedExcluded = strings.Split(original.ExcludedPaths, "\n")
	}
	if p.Version != candidateLLMPlanV1 && p.Version != candidateLLMPlanV2 || p.TaskID <= 0 || p.CandidateID <= 0 || !candidateVerificationDigest.MatchString(p.EvidenceDigest) ||
		!candidateVerificationDigest.MatchString(p.AnalysisDigest) || (p.AccountRef != "" && !candidateAccountRevision.MatchString(p.AccountRef)) || p.OriginalRunRef == "" ||
		p.TargetID != target.ID || p.TargetRevision != target.Revision || p.Origin != target.Origin || p.ApprovedAt != target.ApprovedAt ||
		target.State != "approved" || !now.Before(p.ExpiresAt) || !now.Before(target.ExpiresAt) || !now.Before(scope.ExpiresAt) ||
		scope.TargetRef != target.ID || scope.Origin != target.Origin || !slices.Equal(p.ExcludedPaths, expectedExcluded) ||
		len(p.Actions) < 1 || len(p.Actions) > 3 || p.MaxRequests != CandidateLLMPlanRequests(p) || p.DurationSeconds != 90 ||
		(p.AccountRef == "") != (p.AuthPreparation == nil) {
		return false
	}
	// v1은 로그인 설정(9칸) 인증 준비만, v2는 학습 로그인 인증 준비만 담는다. 저장된 v1 계획의 의미·digest는 그대로다.
	learned := p.AuthPreparation != nil && p.AuthPreparation.Kind != ""
	if p.Version == candidateLLMPlanV2 != learned || learned && !candidateLearnedPreparationApproved(*p.AuthPreparation, p.ExcludedPaths, target) ||
		learned && p.AuthPreparation.ContrastRequests != CandidateContrastRequests(p.Actions) {
		return false
	}
	if p.AuthPreparation != nil && !learned && (p.AuthPreparation.PrepMethod != "" || p.AuthPreparation.PrepPath != "" || p.AuthPreparation.Requests != 0 ||
		p.AuthPreparation.Trust != "" || p.AuthPreparation.VerifiedRef != "" || p.AuthPreparation.ContrastRequests != 0) {
		return false
	}
	if p.AuthPreparation != nil && (p.AuthPreparation.Method != "POST" || !validSelectedExactPath(p.AuthPreparation.ExactPath) ||
		!candidateVerificationDigest.MatchString(p.AuthPreparation.LoginDigest) ||
		pathscope.ExcludedAny(p.AuthPreparation.ExactPath, p.ExcludedPaths) ||
		!pathWithinAny(p.AuthPreparation.ExactPath, target.PathPrefixes) ||
		!slices.Contains(target.Methods, "POST")) {
		return false
	}
	parsed, err := url.Parse(original.TargetURL)
	if err != nil || parsed.Scheme+"://"+parsed.Host != p.Origin {
		return false
	}
	reproductions := 0
	for _, action := range p.Actions {
		if !candidateActionApproved(action, p.ExcludedPaths, scope, target) {
			return false
		}
		if action.Kind == "" {
			reproductions++
		}
	}
	return reproductions > 0
}

// candidateActionApproved는 계획 행동 하나가 지금 작업 범위·대상 승인 안의 정확한 읽기인지다. llm/v1 계획과 llm/v2 라운드
// 계획이 같은 검사를 쓴다(만들 때·승인할 때·송신 직전).
func candidateActionApproved(action CandidateLLMPlanAction, excluded []string, scope diagnosisprep.Scope, target diagnosisprep.ProductTarget) bool {
	if action.Purpose == "" || len(action.Purpose) > 1024 || action.Method != "GET" && action.Method != "HEAD" ||
		!validSelectedExactPath(action.ExactPath) || action.Kind != "" && action.Kind != "normal_control" ||
		!validSelectedActionInputs(action.Query, action.Headers) ||
		pathscope.ExcludedAny(action.ExactPath, excluded) ||
		!slices.Contains(scope.Methods, action.Method) || !slices.Contains(target.Methods, action.Method) {
		return false
	}
	for _, prefixes := range [][]string{scope.PathPrefixes, target.PathPrefixes} {
		allowed := false
		for _, prefix := range prefixes {
			if pathscope.Allows(action.ExactPath, false, prefix) {
				allowed = true
				break
			}
		}
		if !allowed {
			return false
		}
	}
	return true
}

// candidateLearnedPreparationApproved는 학습 로그인 준비 요청이 지금 대상 승인 안인지다: 정확한 로그인 POST와 (있으면)
// 준비 GET 하나가 같은 origin의 정확한 경로이고, 제외 경로·위험 동작 단어 밖이며, 대상 승인 경로 접두 안이고, 대상이 그
// 메서드를 허용한다.
func candidateLearnedPreparationApproved(a CandidateLLMAuthPreparation, excluded []string, target diagnosisprep.ProductTarget) bool {
	if a.Kind != CandidateAuthLearnedV1 && a.Kind != CandidateAuthLearnedV2 || !validCandidateLoginTrust(a.Trust) ||
		!candidateVerificationDigest.MatchString(a.VerifiedRef) || candidateRiskyLoginPath("POST", a.ExactPath) {
		return false
	}
	switch a.Requests {
	case 1:
		if a.PrepMethod != "" || a.PrepPath != "" || a.Kind == CandidateAuthLearnedV2 {
			return false
		}
	case 2:
		if a.PrepMethod != "GET" || !validSelectedExactPath(a.PrepPath) || pathscope.ExcludedAny(a.PrepPath, excluded) ||
			!pathWithinAny(a.PrepPath, target.PathPrefixes) || !slices.Contains(target.Methods, "GET") || candidateRiskyLoginPath("GET", a.PrepPath) ||
			a.Kind == CandidateAuthLearnedV1 && a.PrepPath != a.ExactPath || a.Kind == CandidateAuthLearnedV2 && a.PrepPath == a.ExactPath {
			return false
		}
	default:
		return false
	}
	return true
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func pathWithinAny(path string, prefixes []string) bool {
	for _, prefix := range prefixes {
		if pathscope.Allows(path, false, prefix) {
			return true
		}
	}
	return false
}

func CandidateLLMPlanStillApproved(now time.Time, p CandidateLLMPlan, original diagnosisprep.Input, scope diagnosisprep.Scope, target diagnosisprep.ProductTarget) bool {
	return candidateLLMPlanStillApproved(now, p, original, scope, target)
}

func makeCandidateLLMPlan(now time.Time, candidate db.DiagnosticCandidate, originalObservation *candidateverify.StoredObservationV2, analysis candidateAnalysisView,
	original diagnosisprep.Input, scope diagnosisprep.Scope, target diagnosisprep.ProductTarget, auth *CandidatePlanAuth) (CandidateLLMPlan, string, error) {
	if candidate.Validate() != nil || ownershipIDORCandidate(candidate) || analysis.Proposal.CandidateID != candidate.ID ||
		analysis.Proposal.Version != "selected/analysis-v1" || target.State != "approved" || target.Revision == 0 || target.ApprovedAt.IsZero() ||
		!now.Before(target.ExpiresAt) || !now.Before(scope.ExpiresAt) || len(analysis.Proposal.Actions) == 0 ||
		originalObservation == nil || !candidateverify.ValidSelectedStoredObservation(candidate.TaskID, candidate.RunRef, *originalObservation) ||
		originalObservation.Source.CallRef != candidate.CallRef {
		return CandidateLLMPlan{}, "", ErrCandidateLLMPlan
	}
	accountRef := originalObservation.Source.Observation.RequestAccountRef
	if originalObservation.Source.Observation.RequestAuthContext == "none" && accountRef != "" ||
		originalObservation.Source.Observation.RequestAuthContext != "none" && !candidateAccountRevision.MatchString(accountRef) ||
		(accountRef == "") != (auth == nil) || auth != nil && (auth.Configured == nil) == (auth.Learned == nil) {
		return CandidateLLMPlan{}, "", ErrCandidateLLMPlan
	}
	until := now.Add(10 * time.Minute)
	if target.ExpiresAt.Before(until) {
		until = target.ExpiresAt
	}
	if scope.ExpiresAt.Before(until) {
		until = scope.ExpiresAt
	}
	if until.Sub(now) < time.Minute {
		return CandidateLLMPlan{}, "", ErrCandidateLLMPlan
	}
	p := CandidateLLMPlan{Version: candidateLLMPlanV1, TaskID: candidate.TaskID, CandidateID: candidate.ID,
		EvidenceDigest: candidate.EvidenceDigest, OriginalRunRef: candidate.RunRef, AnalysisDigest: analysis.Digest,
		AccountRef: accountRef,
		TargetID:   target.ID, TargetRevision: target.Revision, Origin: target.Origin, MaxRequests: len(analysis.Proposal.Actions),
		DurationSeconds: 90, ApprovedAt: target.ApprovedAt, ExpiresAt: until}
	switch {
	case auth != nil && auth.Configured != nil:
		login := auth.Configured
		p.AuthPreparation = &CandidateLLMAuthPreparation{Method: login.Method, ExactPath: login.Path, LoginDigest: candidateLoginDigest(*login)}
		p.MaxRequests++
	case auth != nil:
		p.AuthPreparation = CandidateLearnedAuthPreparation(*auth.Learned)
		if p.AuthPreparation == nil {
			return CandidateLLMPlan{}, "", ErrCandidateLLMPlan
		}
		p.Version = candidateLLMPlanV2
		p.MaxRequests += p.AuthPreparation.Requests
	}
	if original.ExcludedPaths != "" {
		p.ExcludedPaths = strings.Split(original.ExcludedPaths, "\n")
	}
	for _, proposal := range analysis.Proposal.Actions {
		p.Actions = append(p.Actions, CandidateLLMPlanAction{Purpose: proposal.Purpose, Method: proposal.Method, ExactPath: proposal.PathHint,
			Kind: proposal.Kind, Query: proposal.Query, Headers: proposal.Headers})
	}
	if p.AuthPreparation != nil && p.AuthPreparation.Kind != "" {
		p.AuthPreparation.ContrastRequests = CandidateContrastRequests(p.Actions)
		p.MaxRequests += p.AuthPreparation.ContrastRequests
	}
	comparableReproduction := false
	for _, action := range p.Actions {
		if action.Kind == "" && selectedActionMatchesObservation(action, originalObservation.Source.Observation) {
			comparableReproduction = true
			break
		}
	}
	if !comparableReproduction {
		return CandidateLLMPlan{}, "", ErrCandidateLLMPlan
	}
	if accountRef != "" {
		first := p.Actions[0]
		// 학습 로그인 계획의 첫 인증 읽기는 로그인 화면 복귀를 응답 본문 구조로 본다. HEAD가 첫 행동이면 늘 확인할 수 없어
		// 실행하면 verified만 해제되므로 계획하지 않는다(새 요청을 더하거나 순서를 바꾸지 않음, 분석 제안 순서 그대로).
		if p.AuthPreparation != nil && p.AuthPreparation.Kind != "" && first.Method == http.MethodHead {
			return CandidateLLMPlan{}, "", ErrCandidateLLMPlan
		}
		if first.Kind == "" && selectedActionMatchesObservation(first, originalObservation.Source.Observation) {
			p.FirstReadStatus = originalObservation.Source.Observation.StatusCode
		}
	}
	if !candidateLLMPlanStillApproved(now, p, original, scope, target) {
		return CandidateLLMPlan{}, "", ErrCandidateLLMPlan
	}
	digest, err := candidateLLMPlanDigest(p)
	return p, digest, err
}
