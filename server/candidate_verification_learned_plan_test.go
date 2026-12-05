package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/learnedlogin"
	"github.com/Autumn-27/artex/loginattempt"
	"github.com/Autumn-27/artex/report"
)

// 인증 준비 변경과 로그인 실패는 실행 사건으로 보존된다. 조회 검증기가 이 사유를 거부하면
// 정상 기록된 선택 이력도 제품 API에서 503이 된다(S04 회귀).
func TestSelectedCandidateHistoryAcceptsAuthFailureReasons(t *testing.T) {
	now := time.Date(2026, 11, 27, 9, 0, 0, 0, time.UTC)
	plan, _, _, _ := learnedPlanFixture(now, CandidateLearnedAuthPreparation(CandidateLearnedLogin{
		Method: selectedTokenMethod(), Trust: CandidateLoginTrustVerified, VerifiedRef: testVerifiedRef,
	}))
	digest, err := candidateLLMPlanDigest(plan)
	if err != nil {
		t.Fatal(err)
	}
	candidate := db.DiagnosticCandidate{ID: plan.CandidateID, TaskID: plan.TaskID, RunRef: plan.OriginalRunRef,
		EvidenceVersion: 1, EvidenceDigest: plan.EvidenceDigest}
	row := candidateVerificationAttempt{ID: "8", CandidateID: fmt.Sprint(candidate.ID), RequestKey: "learned-failure",
		Method: "llm/v1", OriginalDigest: candidate.EvidenceDigest, OriginalVersion: candidate.EvidenceVersion,
		OriginalRunRef: candidate.RunRef, RequestedAt: now.Add(-time.Second), LLMPlan: &plan, PlanDigest: digest,
		Latest: candidateVerificationEvent{State: "failed", RuleVersion: diagnosisVerificationSelected, Sources: json.RawMessage(`[]`),
			SourcesDigest: "4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945", At: now}}
	binding := candidateVerificationBinding{Decision: sql.NullString{String: "approved", Valid: true},
		DecisionDigest: sql.NullString{String: digest, Valid: true}}
	for _, step := range []int{6, 7} {
		for _, reason := range []string{"candidate_auth_preparation_changed", "candidate_auth_failed", CandidateAuthEndpointRejected, "candidate_auth_result_unknown", "candidate_auth_not_sent",
			"candidate_login_in_progress", "candidate_login_unresolved"} {
			row.Latest.Reason = reason
			if err := validateCandidateVerificationAttempt(row, step, binding, candidate, report.CandidateAssessment{}); err != nil {
				t.Errorf("step %d reason %s rejected: %v", step, reason, err)
			}
		}
	}
	// 대조 전 로그인 경로 리다이렉트는 단계 6·7 실패 사유다. 대조 미성립은 실행 결속이 있는 단계 7에서만 받는다.
	for _, step := range []int{6, 7} {
		row.Latest.Reason = CandidateFirstReadLoginRedirect
		if err := validateCandidateVerificationAttempt(row, step, binding, candidate, report.CandidateAssessment{}); err != nil {
			t.Errorf("step %d login redirect rejected: %v", step, err)
		}
	}
	row.Latest.Reason = CandidateAuthContrastMissing
	if validateCandidateVerificationAttempt(row, 7, binding, candidate, report.CandidateAssessment{}) == nil {
		t.Error("contrast missing without execution binding accepted")
	}
	bound := binding
	bound.FollowupTask, bound.RunRef = sql.NullInt64{Int64: 99, Valid: true}, sql.NullString{String: "followup-run", Valid: true}
	unconfirmed := row
	unconfirmed.Latest.ExecutionRef = "followup-run"
	unconfirmed.Latest.Sources = json.RawMessage(`[{"call_ref":"c","attempt_ref":"a","observation_digest":"d"}]`)
	sum := sha256.Sum256(unconfirmed.Latest.Sources)
	unconfirmed.Latest.SourcesDigest = hex.EncodeToString(sum[:])
	if err := validateCandidateVerificationAttempt(unconfirmed, 7, bound, candidate, report.CandidateAssessment{}); err != nil {
		t.Errorf("contrast missing with sources rejected: %v", err)
	}
	for _, step := range []int{6, 8} {
		if validateCandidateVerificationAttempt(unconfirmed, step, bound, candidate, report.CandidateAssessment{}) == nil {
			t.Errorf("contrast missing accepted at step %d", step)
		}
	}
	unconfirmed.Latest.Reason = "candidate_auth_failed"
	if validateCandidateVerificationAttempt(unconfirmed, 7, bound, candidate, report.CandidateAssessment{}) == nil {
		t.Error("other failure with sources accepted")
	}
	row.Latest.Reason = "arbitrary_failure"
	if validateCandidateVerificationAttempt(row, 6, binding, candidate, report.CandidateAssessment{}) == nil {
		t.Fatal("unknown failure reason accepted")
	}
}

// testVerifiedRef는 시험용 E③ 검증 사건 참조다(실제 값은 제품 계층이 계정 저널의 verified 줄로 만든다).
var testVerifiedRef = strings.Repeat("7", 64)

func learnedPlanFixture(now time.Time, a *CandidateLLMAuthPreparation) (CandidateLLMPlan, diagnosisprep.Input, diagnosisprep.Scope, diagnosisprep.ProductTarget) {
	if a != nil {
		copied := *a
		a = &copied
	}
	approved := now.Add(-time.Minute)
	origin := "https://synthetic.test:9443"
	target := diagnosisprep.ProductTarget{ID: "owned-target", Origin: origin, State: "approved", Revision: 3,
		PathPrefixes: []string{"/api", "/session", "/signin", "=/rest/items"}, Methods: []string{"GET", "HEAD", "POST"},
		ApprovedAt: approved, ExpiresAt: now.Add(time.Hour)}
	scope := diagnosisprep.Scope{TargetRef: target.ID, Origin: origin, PathPrefixes: []string{"=/rest/items"},
		Methods: []string{"GET", "HEAD"}, ExpiresAt: target.ExpiresAt}
	plan := CandidateLLMPlan{Version: candidateLLMPlanV2, TaskID: 1, CandidateID: 5,
		EvidenceDigest: strings.Repeat("a", 64), AnalysisDigest: strings.Repeat("b", 64),
		OriginalRunRef: "original-run", AccountRef: strings.Repeat("c", 64),
		TargetID: target.ID, TargetRevision: target.Revision, Origin: origin,
		ApprovedAt: approved, ExpiresAt: now.Add(10 * time.Minute), DurationSeconds: 90, MaxRequests: 1 + CandidateLLMAuthRequests(a),
		AuthPreparation: a,
		Actions:         []CandidateLLMPlanAction{{Purpose: "Repeat authenticated read", Method: "GET", ExactPath: "/rest/items"}}}
	if a != nil && a.Kind != "" {
		// 학습 로그인 계획은 인증 대조 요청 상한(서로 다른 GET URL 수)을 싣고 총상한에 더한다(§1, 2026-12-04).
		a.ContrastRequests = CandidateContrastRequests(plan.Actions)
		plan.MaxRequests += a.ContrastRequests
	}
	return plan, diagnosisprep.Input{TargetURL: origin + "/rest/items"}, scope, target
}

// 기존 v1 계획(9칸)의 JSON·digest는 새 칸이 생겨도 바뀌지 않는다(저장·승인된 계획이 재조회만으로 다른 뜻이 되지 않음).
func TestSelectedLLMPlanV1DigestUnchanged(t *testing.T) {
	type legacyAuth struct {
		Method      string `json:"method"`
		ExactPath   string `json:"exact_path"`
		LoginDigest string `json:"login_digest"`
	}
	type legacyPlan struct {
		Version         string                   `json:"version"`
		TaskID          int64                    `json:"task_id"`
		CandidateID     int64                    `json:"candidate_id"`
		EvidenceDigest  string                   `json:"evidence_digest"`
		OriginalRunRef  string                   `json:"original_run_ref"`
		AnalysisDigest  string                   `json:"analysis_digest"`
		AccountRef      string                   `json:"account_ref,omitempty"`
		AuthPreparation *legacyAuth              `json:"auth_preparation,omitempty"`
		TargetID        string                   `json:"target_id"`
		TargetRevision  uint64                   `json:"target_revision"`
		Origin          string                   `json:"origin"`
		ExcludedPaths   []string                 `json:"excluded_paths,omitempty"`
		Actions         []CandidateLLMPlanAction `json:"actions"`
		MaxRequests     int                      `json:"max_requests"`
		DurationSeconds int                      `json:"duration_seconds"`
		ApprovedAt      time.Time                `json:"target_approved_at"`
		ExpiresAt       time.Time                `json:"expires_at"`
	}
	now := time.Date(2026, 11, 27, 9, 0, 0, 0, time.UTC)
	plan, _, _, _ := learnedPlanFixture(now, &CandidateLLMAuthPreparation{Method: "POST", ExactPath: "/signin", LoginDigest: strings.Repeat("d", 64)})
	plan.Version = candidateLLMPlanV1
	legacy := legacyPlan{plan.Version, plan.TaskID, plan.CandidateID, plan.EvidenceDigest, plan.OriginalRunRef, plan.AnalysisDigest, plan.AccountRef,
		&legacyAuth{"POST", "/signin", strings.Repeat("d", 64)}, plan.TargetID, plan.TargetRevision, plan.Origin, plan.ExcludedPaths, plan.Actions,
		plan.MaxRequests, plan.DurationSeconds, plan.ApprovedAt, plan.ExpiresAt}
	raw, _ := json.Marshal(legacy)
	sum := sha256.Sum256(raw)
	got, err := candidateLLMPlanDigest(plan)
	if err != nil || got != hex.EncodeToString(sum[:]) {
		t.Fatal("기존 v1 계획 digest가 바뀜")
	}
	var anonymous = plan
	anonymous.AccountRef, anonymous.AuthPreparation, anonymous.MaxRequests = "", nil, 1
	encoded, _ := json.Marshal(anonymous)
	for _, key := range []string{"kind", "prep_method", "prep_path", "requests", "trust", "auth_preparation", "contrast_requests"} {
		if strings.Contains(string(encoded), `"`+key+`"`) {
			t.Fatalf("익명 v1 계획에 새 칸 %s가 생김", key)
		}
	}
}

// 학습 방법마다 인증 준비 유형·준비 요청이 정해진다: 같은 경로 준비(v1), 별도 경로 CSRF(v2), 준비 없음(v1, POST 1).
// 방법 digest가 login_digest이고 값은 없다.
func TestSelectedLearnedAuthPreparationShapes(t *testing.T) {
	for _, tc := range []struct {
		name           string
		method         learnedlogin.Method
		kind, prepPath string
		requests       int
	}{
		{"same path form", selectedFormCSRFMethod(), CandidateAuthLearnedV1, "/signin", 2},
		{"separate JSON CSRF", selectedJSONCSRFMethod(), CandidateAuthLearnedV2, "/api/csrf", 2},
		{"separate hidden CSRF", selectedHiddenCSRFMethod(), CandidateAuthLearnedV2, "/session/new", 2},
		{"token", selectedTokenMethod(), CandidateAuthLearnedV1, "", 1},
	} {
		a := CandidateLearnedAuthPreparation(CandidateLearnedLogin{Method: tc.method, Trust: CandidateLoginTrustVerified, VerifiedRef: testVerifiedRef})
		if a == nil || a.Kind != tc.kind || a.PrepPath != tc.prepPath || a.Requests != tc.requests || a.LoginDigest != tc.method.Digest() ||
			a.ExactPath != tc.method.Path || (a.PrepPath != "") != (a.PrepMethod == "GET") {
			t.Errorf("%s: %+v", tc.name, a)
		}
		now := time.Now().UTC()
		plan, original, scope, target := learnedPlanFixture(now, a)
		if !candidateLLMPlanStillApproved(now, plan, original, scope, target) {
			t.Errorf("%s: 승인 범위 안 계획을 거부", tc.name)
		}
		raw, _ := json.Marshal(plan)
		if strings.Contains(string(raw), "seeded") || strings.Contains(string(raw), "csrf-token") {
			t.Errorf("%s: 계획에 값이 들어감", tc.name)
		}
	}
	// G01: verified만 계획에 묶는다. 출처 재대조 수준(e2_audited·exploration_observed)·learned·검증 사건 참조 없는 verified는 받지 않는다.
	for _, l := range []CandidateLearnedLogin{{Method: selectedTokenMethod(), Trust: "learned", VerifiedRef: testVerifiedRef},
		{Method: selectedTokenMethod(), Trust: CandidateLoginTrustE2Audited, VerifiedRef: testVerifiedRef},
		{Method: selectedTokenMethod(), Trust: CandidateLoginTrustExplorationObserved, VerifiedRef: testVerifiedRef},
		{Method: selectedTokenMethod(), Trust: CandidateLoginTrustVerified}} {
		if CandidateLearnedAuthPreparation(l) != nil {
			t.Fatalf("verified 아닌 방법으로 계획을 만듦: %s %q", l.Trust, l.VerifiedRef)
		}
	}
	bad := selectedTokenMethod()
	bad.Method = "PUT"
	if CandidateLearnedAuthPreparation(CandidateLearnedLogin{Method: bad, Trust: CandidateLoginTrustVerified, VerifiedRef: testVerifiedRef}) != nil {
		t.Fatal("재현할 수 없는 방법으로 계획을 만듦")
	}
}

// AN07·AN08·AN13: 송신 직전마다 보는 계획 재검사는 준비 GET·로그인 POST의 정확한 경로·메서드·제외 경로·대상 승인 경로·위험
// 단어·요청 수를 지금 대상 승인으로 다시 본다.
func TestSelectedLearnedPlanStillApprovedRechecksPreparation(t *testing.T) {
	now := time.Now().UTC()
	base := CandidateLearnedAuthPreparation(CandidateLearnedLogin{Method: selectedJSONCSRFMethod(), Trust: CandidateLoginTrustVerified, VerifiedRef: testVerifiedRef})
	for name, change := range map[string]func(*CandidateLLMPlan, *diagnosisprep.Input, *diagnosisprep.ProductTarget){
		"prep excluded": func(p *CandidateLLMPlan, in *diagnosisprep.Input, _ *diagnosisprep.ProductTarget) {
			p.ExcludedPaths, in.ExcludedPaths = []string{"/api/csrf"}, "/api/csrf"
		},
		"login excluded": func(p *CandidateLLMPlan, in *diagnosisprep.Input, _ *diagnosisprep.ProductTarget) {
			p.ExcludedPaths, in.ExcludedPaths = []string{"/api/login"}, "/api/login"
		},
		"prep outside target": func(_ *CandidateLLMPlan, _ *diagnosisprep.Input, t *diagnosisprep.ProductTarget) {
			t.PathPrefixes = []string{"=/api/login", "=/rest/items"}
		},
		"target without POST": func(_ *CandidateLLMPlan, _ *diagnosisprep.Input, t *diagnosisprep.ProductTarget) {
			t.Methods = []string{"GET", "HEAD"}
		},
		"risky login path": func(p *CandidateLLMPlan, _ *diagnosisprep.Input, _ *diagnosisprep.ProductTarget) {
			p.AuthPreparation.ExactPath = "/api/account/delete"
		},
		"budget mismatch": func(p *CandidateLLMPlan, _ *diagnosisprep.Input, _ *diagnosisprep.ProductTarget) { p.MaxRequests-- },
		"budget without contrast": func(p *CandidateLLMPlan, _ *diagnosisprep.Input, _ *diagnosisprep.ProductTarget) {
			p.MaxRequests -= p.AuthPreparation.ContrastRequests
			p.AuthPreparation.ContrastRequests = 0
		},
		"contrast above distinct get urls": func(p *CandidateLLMPlan, _ *diagnosisprep.Input, _ *diagnosisprep.ProductTarget) {
			p.AuthPreparation.ContrastRequests++
			p.MaxRequests++
		},
		"unplanned prep": func(p *CandidateLLMPlan, _ *diagnosisprep.Input, _ *diagnosisprep.ProductTarget) {
			p.AuthPreparation.Requests, p.AuthPreparation.PrepMethod, p.AuthPreparation.PrepPath = 1, "", ""
			p.MaxRequests--
		},
		"v2 prep on login path": func(p *CandidateLLMPlan, _ *diagnosisprep.Input, _ *diagnosisprep.ProductTarget) {
			p.AuthPreparation.PrepPath = p.AuthPreparation.ExactPath
		},
		"untrusted": func(p *CandidateLLMPlan, _ *diagnosisprep.Input, _ *diagnosisprep.ProductTarget) {
			p.AuthPreparation.Trust = "learned"
		},
		"source provenance only": func(p *CandidateLLMPlan, _ *diagnosisprep.Input, _ *diagnosisprep.ProductTarget) {
			p.AuthPreparation.Trust = CandidateLoginTrustE2Audited
		},
		"verified without event ref": func(p *CandidateLLMPlan, _ *diagnosisprep.Input, _ *diagnosisprep.ProductTarget) {
			p.AuthPreparation.VerifiedRef = ""
		},
		"v1 version with learned": func(p *CandidateLLMPlan, _ *diagnosisprep.Input, _ *diagnosisprep.ProductTarget) {
			p.Version = candidateLLMPlanV1
		},
		"v2 version with configured": func(p *CandidateLLMPlan, _ *diagnosisprep.Input, _ *diagnosisprep.ProductTarget) {
			p.AuthPreparation = &CandidateLLMAuthPreparation{Method: "POST", ExactPath: "/api/login", LoginDigest: strings.Repeat("d", 64)}
			p.MaxRequests = 2
		},
		"configured with contrast": func(p *CandidateLLMPlan, _ *diagnosisprep.Input, _ *diagnosisprep.ProductTarget) {
			p.Version = candidateLLMPlanV1
			p.AuthPreparation = &CandidateLLMAuthPreparation{Method: "POST", ExactPath: "/api/login", LoginDigest: strings.Repeat("d", 64), ContrastRequests: 1}
			p.MaxRequests = 3
		},
		"target reapproved": func(_ *CandidateLLMPlan, _ *diagnosisprep.Input, t *diagnosisprep.ProductTarget) { t.Revision++ },
	} {
		a := *base
		plan, original, scope, target := learnedPlanFixture(now, &a)
		change(&plan, &original, &target)
		if candidateLLMPlanStillApproved(now, plan, original, scope, target) {
			t.Errorf("%s: 계획을 받음", name)
		}
	}
}

func TestSelectedCandidateConsecutiveAuthFailures(t *testing.T) {
	for _, tc := range []struct {
		reasons []string
		want    int
	}{
		{nil, 0},
		{[]string{"candidate_auth_failed", "candidate_auth_result_unknown", "candidate_auth_failed"}, 3},
		{[]string{"candidate_auth_failed", "execution_started", "candidate_auth_failed"}, 1},
		{[]string{"model_supported", "candidate_auth_failed"}, 0},
		{[]string{"candidate_auth_not_sent", "candidate_auth_failed"}, 0},
		// 로그인 POST의 404·405는 세지도 되돌리지도 않는다(#1135 규칙, #1002 리뷰 2026-12-05).
		{[]string{CandidateAuthEndpointRejected, "candidate_auth_failed", CandidateAuthEndpointRejected, "candidate_auth_failed"}, 2},
		{[]string{CandidateAuthEndpointRejected, CandidateAuthEndpointRejected, CandidateAuthEndpointRejected, CandidateAuthEndpointRejected}, 0},
	} {
		if got := consecutiveCandidateAuthFailures(tc.reasons); got != tc.want {
			t.Errorf("%v: %d, want %d", tc.reasons, got, tc.want)
		}
	}
}

// 계획 API는 보호 준비 서비스의 인증 준비 원천을 그대로 옮긴다: 학습 방법(출처 수준 포함), 9칸, 막힘 사유. 계약에 맞지 않는
// 응답(정책 밖 출처 수준)은 계획하지 않는다.
func TestSelectedCandidatePlanAuthLookup(t *testing.T) {
	m := selectedJSONCSRFMethod()
	login := diagnosisprep.TargetLogin{Method: "POST", Path: "/login", Format: "form", UsernameField: "email", PasswordField: "password", Cookies: []string{"session"}}
	ref := strings.Repeat("c", 64)
	for _, tc := range []struct {
		name    string
		choice  diagnosisprep.ProductCandidateLogin
		learned bool
		config  bool
		reason  string
	}{
		{"learned", diagnosisprep.ProductCandidateLogin{Source: diagnosisprep.CandidateLoginLearned, Trust: CandidateLoginTrustVerified, VerifiedRef: testVerifiedRef, Method: &m}, true, false, ""},
		{"source provenance only", diagnosisprep.ProductCandidateLogin{Source: diagnosisprep.CandidateLoginLearned, Trust: CandidateLoginTrustExplorationObserved, VerifiedRef: testVerifiedRef, Method: &m}, false, false, ""},
		{"verified without event ref", diagnosisprep.ProductCandidateLogin{Source: diagnosisprep.CandidateLoginLearned, Trust: CandidateLoginTrustVerified, Method: &m}, false, false, ""},
		{"unverified", diagnosisprep.ProductCandidateLogin{Source: diagnosisprep.CandidateLoginNone, Reason: "learned_login_unverified"}, false, false, "learned_login_unverified"},
		{"configured", diagnosisprep.ProductCandidateLogin{Source: diagnosisprep.CandidateLoginConfigured, Login: &login}, false, true, ""},
		{"untrusted", diagnosisprep.ProductCandidateLogin{Source: diagnosisprep.CandidateLoginNone, Reason: "learned_login_transport_unverified"}, false, false, "learned_login_transport_unverified"},
		{"invalid trust", diagnosisprep.ProductCandidateLogin{Source: diagnosisprep.CandidateLoginLearned, Trust: "learned", Method: &m}, false, false, ""},
	} {
		endpoint := candidateLoginEndpoint{choice: tc.choice, ref: ref}
		auth, reason := readCandidatePlanAuth(t.Context(), endpoint, "ARTEX", "owned-target", ref)
		if (auth != nil && auth.Learned != nil) != tc.learned || (auth != nil && auth.Configured != nil) != tc.config || reason != tc.reason {
			t.Errorf("%s: %+v %q", tc.name, auth, reason)
		}
	}
}

type candidateLoginEndpoint struct {
	choice diagnosisprep.ProductCandidateLogin
	ref    string
}

func (e candidateLoginEndpoint) Call(_ context.Context, req diagnosisprep.Request) (diagnosisprep.Response, error) {
	if req.Product == nil || req.Product.Operation != "target_login_candidate" || req.Product.AccountRef != e.ref {
		return diagnosisprep.Response{Version: req.Version, RequestID: req.RequestID, Error: "invalid_request"}, nil
	}
	choice := e.choice
	return diagnosisprep.Response{Version: req.Version, RequestID: req.RequestID, Product: &diagnosisprep.ProductResponse{CandidateLogin: &choice}}, nil
}

// 연속 실패 집계 질의는 실제 스키마(계획 jsonb의 account_ref·실행·최근 사건)에서 돈다. 실행이 없으면 0이다.
func TestSelectedCandidateRecentAuthFailuresQueryPostgres(t *testing.T) {
	s, _, _ := trafficEvidenceServer(t)
	missingAccount := fmt.Sprintf("missing-%d", time.Now().UnixNano())
	tx, err := s.m.pg.DB.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if n, err := candidateRecentAuthFailures(t.Context(), tx, "owned-target", missingAccount, candidateSelectedLoginMaxFailures); err != nil || n != 0 {
		t.Fatalf("집계 질의: %d %v", n, err)
	}
	// 404·405 거절 수 질의(같은 로그인 경로)와 두 상한을 합친 판단도 실제 스키마에서 돈다. 실행이 없으면 막지 않는다.
	if n, err := candidateEndpointRejections(t.Context(), tx, "owned-target", missingAccount, "POST", "/login"); err != nil || n != 0 {
		t.Fatalf("거절 수 질의: %d %v", n, err)
	}
	if reason, err := candidateLoginRefusal(t.Context(), tx, "owned-target", missingAccount, &CandidateLLMAuthPreparation{Method: "POST", ExactPath: "/login"}); err != nil || reason != "" {
		t.Fatalf("상한 판단: %q %v", reason, err)
	}
}

// 실제 결속된 실행 행을 쌓아 404·405가 연속 실패 LIMIT을 잠식하지 않고, 경로별 10회 거절은 다른 종료 뒤에도 남는지 본다.
func TestSelectedCandidateLoginRefusalWithStoredExecutionsPostgres(t *testing.T) {
	s, f, _ := trafficEvidenceServer(t)
	stored, err := s.m.pg.GetFinding(f.FindingID)
	if err != nil || stored.TaskID == nil {
		t.Fatal(err)
	}
	taskID := *stored.TaskID
	if err := saveDiagnosisSelectedVerificationPolicy(t.Context(), s.m.pg.DB, taskID, passiveRunRef); err != nil {
		t.Fatal(err)
	}
	storePassiveCandidate(t, s, taskID, "", "", "")
	candidates, err := s.m.ResolveTask(fmt.Sprint(taskID)).Store.ListDiagnosticCandidates(taskID, passiveRunRef, 2)
	if err != nil || len(candidates) != 1 {
		t.Fatalf("후보: %v, %d", err, len(candidates))
	}
	candidate := candidates[0]
	const empty = "4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945"
	accountRef, analysisDigest, planDigest := strings.Repeat("c", 64), strings.Repeat("b", 64), strings.Repeat("a", 64)
	targetID := fmt.Sprintf("limit-target-%d", time.Now().UnixNano())
	auth := &CandidateLLMAuthPreparation{Method: "POST", ExactPath: "/login"}
	insert := func(index int, reason string) {
		t.Helper()
		var requestID, approvalID int64
		key := fmt.Sprintf("%s-%02d", targetID, index)
		if err := s.m.pg.QueryRowContext(t.Context(), `INSERT INTO diagnostic_candidate_verification_requests(task_id,candidate_id,original_run_ref,original_evidence_version,original_evidence_digest,requester,request_key,method)
VALUES($1,$2,$3,$4,$5,'ARTEX',$6,'llm/v1') RETURNING id`, taskID, candidate.ID, candidate.RunRef, candidate.EvidenceVersion, candidate.EvidenceDigest, key).Scan(&requestID); err != nil {
			t.Fatalf("요청 %d: %v", index, err)
		}
		exec := func(step string, query string, args ...any) {
			t.Helper()
			if _, err := s.m.pg.ExecContext(t.Context(), query, args...); err != nil {
				t.Fatalf("실행 %d %s: %v", index, step, err)
			}
		}
		exec("1", `INSERT INTO diagnostic_candidate_verification_events(request_id,step,process_state,reason,sources_digest,rule_version) VALUES($1,1,'requested','selected_by_user',$2,'selected/llm-v1')`, requestID, empty)
		exec("2", `INSERT INTO diagnostic_candidate_verification_events(request_id,step,process_state,reason,sources_digest,rule_version) VALUES($1,2,'checking_stored_evidence','analysis_started',$2,'selected/llm-v1')`, requestID, empty)
		exec("analysis", `INSERT INTO diagnostic_candidate_verification_analyses(request_id,proposal,proposal_digest,profile_id,model_requests,input_tokens,output_tokens,cost_usd_micros) VALUES($1,'{}'::jsonb,$2,1,1,0,0,0)`, requestID, analysisDigest)
		exec("3", `INSERT INTO diagnostic_candidate_verification_events(request_id,step,process_state,reason,sources_digest,rule_version) VALUES($1,3,'analysis_ready','analysis_available',$2,'selected/llm-v1')`, requestID, empty)
		plan, err := json.Marshal(map[string]any{"version": candidateLLMPlanV2, "task_id": taskID, "candidate_id": candidate.ID,
			"evidence_digest": candidate.EvidenceDigest, "original_run_ref": candidate.RunRef, "analysis_digest": analysisDigest,
			"target_id": targetID, "target_revision": 3, "account_ref": accountRef,
			"auth_preparation": map[string]string{"method": auth.Method, "exact_path": auth.ExactPath}})
		if err != nil {
			t.Fatal(err)
		}
		exec("plan", `INSERT INTO diagnostic_candidate_verification_plans(request_id,plan,plan_digest,target_id,target_revision,expires_at) VALUES($1,$2::jsonb,$3,$4,3,$5)`, requestID, plan, planDigest, targetID, time.Now().Add(10*time.Minute))
		exec("4", `INSERT INTO diagnostic_candidate_verification_events(request_id,step,process_state,reason,sources_digest,rule_version) VALUES($1,4,'awaiting_approval','plan_available',$2,'selected/llm-v1')`, requestID, empty)
		exec("decision", `INSERT INTO diagnostic_candidate_verification_decisions(request_id,plan_digest,decision,decided_by) VALUES($1,$2,'approved','ARTEX')`, requestID, planDigest)
		if err := s.m.pg.QueryRowContext(t.Context(), `INSERT INTO diagnostic_candidate_verification_events(request_id,step,process_state,reason,sources_digest,rule_version,approval_ref) VALUES($1,5,'approved','user_approved',$2,'selected/llm-v1',$3) RETURNING id`, requestID, empty, key).Scan(&approvalID); err != nil {
			t.Fatalf("승인 %d: %v", index, err)
		}
		followup, err := s.m.pg.CreateTask(key, "synthetic read only", nil, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		exec("pause", `UPDATE tasks SET paused=true WHERE id=$1`, followup.ID)
		runRef := "run-" + key
		exec("execution", `INSERT INTO diagnostic_candidate_verification_executions(request_id,followup_task_id,approval_event_id,plan_digest,run_ref) VALUES($1,$2,$3,$4,$5)`, requestID, followup.ID, approvalID, planDigest, runRef)
		exec("6", `INSERT INTO diagnostic_candidate_verification_events(request_id,step,process_state,reason,sources_digest,rule_version,execution_ref) VALUES($1,6,'running','execution_started',$2,'selected/llm-v1',$3)`, requestID, empty, runRef)
		exec("7", `INSERT INTO diagnostic_candidate_verification_events(request_id,step,process_state,reason,sources_digest,rule_version,execution_ref) VALUES($1,7,'failed',$2,$3,'selected/llm-v1',$4)`, requestID, reason, empty, runRef)
	}
	for i := 0; i < loginattempt.MaxEndpointRejections; i++ {
		insert(i, CandidateAuthEndpointRejected)
	}
	// 다른 끝 사유가 연속 실패를 끊어도 거절 상한은 누적된다.
	insert(10, "candidate_execution_unavailable")
	check := func(wantFailure, wantRejected int, wantRefusal string) {
		t.Helper()
		tx, err := s.m.pg.DB.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if n, err := candidateEndpointRejections(t.Context(), tx, targetID, accountRef, "POST", "/login"); err != nil || n != wantRejected {
			t.Fatalf("거절 수 %d: %v", n, err)
		}
		if n, err := candidateEndpointRejections(t.Context(), tx, targetID, accountRef, "POST", "/other"); err != nil || n != 0 {
			t.Fatalf("다른 경로 거절 수 %d: %v", n, err)
		}
		if n, err := candidateRecentAuthFailures(t.Context(), tx, targetID, accountRef, candidateSelectedLoginMaxFailures); err != nil || n != wantFailure {
			t.Fatalf("연속 실패 %d, 원함 %d: %v", n, wantFailure, err)
		}
		if got, err := candidateLoginRefusal(t.Context(), tx, targetID, accountRef, auth); err != nil || got != wantRefusal {
			t.Fatalf("거절 사유 %q, 원함 %q: %v", got, wantRefusal, err)
		}
	}
	check(0, loginattempt.MaxEndpointRejections, loginattempt.RefusalEndpointRejections)
	insert(11, "candidate_auth_failed")
	insert(12, CandidateAuthEndpointRejected)
	insert(13, "candidate_auth_failed")
	insert(14, CandidateAuthEndpointRejected)
	insert(15, "candidate_auth_failed")
	check(3, loginattempt.MaxEndpointRejections+2, string(learnedlogin.ReasonAttemptsExhausted))
}

// 인증 준비가 계정을 인증하지 못한 실행의 끝 사유: 로그인 POST가 404·405를 받았으면 인증 실패와 나눈다(연속 실패에 세지 않음).
// 결과 불명·미전송은 그 표시와 상관없이 지금처럼 남는다.
func TestCandidateAuthFailureReasonSeparatesEndpointRejection(t *testing.T) {
	for _, tc := range []struct {
		err  CandidateAuthPreparationError
		want string
	}{
		{CandidateAuthPreparationError{Result: E2HTTPAuthLoginFailed}, "candidate_auth_failed"},
		{CandidateAuthPreparationError{Result: E2HTTPAuthSessionNotFound}, "candidate_auth_failed"},
		{CandidateAuthPreparationError{Result: E2HTTPAuthLoginFailed, EndpointRejected: true}, CandidateAuthEndpointRejected},
		{CandidateAuthPreparationError{Result: E2HTTPAuthSessionNotFound, EndpointRejected: true}, CandidateAuthEndpointRejected},
		{CandidateAuthPreparationError{Result: E2HTTPAuthResultUnknown, EndpointRejected: true}, "candidate_auth_result_unknown"},
		{CandidateAuthPreparationError{Result: E2HTTPAuthNotSent, EndpointRejected: true}, "candidate_auth_not_sent"},
	} {
		err := tc.err
		if got := CandidateAuthFailureReason(&err); got != tc.want {
			t.Errorf("%+v: %s, want %s", tc.err, got, tc.want)
		}
	}
}

// 화면 인계용 합성 fixture(docs/contracts/fixtures/selected-candidate-learned-login.json)는 실제 코드로 만든 값과 같아야
// 한다. ARTEX_UPDATE_CONTRACT_FIXTURE=1이면 다시 쓴다.
func TestSelectedCandidateLearnedLoginFixture(t *testing.T) {
	now := time.Date(2026, 11, 27, 9, 0, 0, 0, time.UTC)
	learned := CandidateLearnedAuthPreparation(CandidateLearnedLogin{Method: selectedJSONCSRFMethod(), Trust: CandidateLoginTrustVerified, VerifiedRef: testVerifiedRef})
	plan, _, _, _ := learnedPlanFixture(now, learned)
	digest, err := candidateLLMPlanDigest(plan)
	if err != nil {
		t.Fatal(err)
	}
	token := CandidateLearnedAuthPreparation(CandidateLearnedLogin{Method: selectedTokenMethod(), Trust: CandidateLoginTrustVerified, VerifiedRef: testVerifiedRef})
	fixture := map[string]any{
		"schema":      "jindo.selected-candidate-learned-login.fixture/v1",
		"note":        "합성 예시다. 값(아이디·비밀번호·세션·CSRF)은 계획·이력·모델 입력에 없다.",
		"plan_v2":     plan,
		"plan_digest": digest,
		"auth_preparation_examples": map[string]any{
			"learned_login_v2_separate_csrf": learned,
			"learned_login_v1_token":         token,
			"configured_login_v1":            CandidateLLMAuthPreparation{Method: "POST", ExactPath: "/login", LoginDigest: strings.Repeat("d", 64)},
		},
		"plan_errors": []map[string]string{
			{"error": "candidate_auth_preparation_unavailable"},
			{"error": "candidate_learned_login_unusable", "reason": "learned_login_transport_unverified"},
			{"error": "candidate_learned_login_unusable", "reason": "login_attempts_exhausted"},
			{"error": "candidate_learned_login_unusable", "reason": loginattempt.RefusalEndpointRejections},
			{"error": "verification_plan_changed"},
		},
		"execution_failure_reasons": []string{"candidate_auth_preparation_changed", "candidate_auth_failed", CandidateAuthEndpointRejected, "candidate_auth_result_unknown", "candidate_auth_not_sent",
			CandidateFirstReadLoginRedirect, CandidateAuthContrastMissing},
	}
	raw, err := json.MarshalIndent(fixture, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	raw = append(raw, '\n')
	path := filepath.Join("..", "docs", "contracts", "fixtures", "selected-candidate-learned-login.json")
	if os.Getenv("ARTEX_UPDATE_CONTRACT_FIXTURE") == "1" {
		if err := os.WriteFile(path, raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	stored, err := os.ReadFile(path)
	if err != nil || string(stored) != string(raw) {
		t.Fatal("계약 fixture가 실제 코드 값과 다름(ARTEX_UPDATE_CONTRACT_FIXTURE=1로 다시 만들기)")
	}
}

// 계획 결속 트리거는 llm/v1 요청에 v1(9칸)과 v2(학습 로그인) 계획만 받는다. 다른 판본은 거부한다(제품 S11에서 v2가 막혔던
// 결함의 회귀 시험).
func TestCandidateLLMPlanBindAcceptsLearnedV2Postgres(t *testing.T) {
	s, f, _ := trafficEvidenceServer(t)
	stored, err := s.m.pg.GetFinding(f.FindingID)
	if err != nil || stored.TaskID == nil {
		t.Fatal(err)
	}
	taskID := *stored.TaskID
	if err := saveDiagnosisSelectedVerificationPolicy(t.Context(), s.m.pg.DB, taskID, passiveRunRef); err != nil {
		t.Fatal(err)
	}
	storePassiveCandidate(t, s, taskID, "", "", "")
	rows, err := s.m.ResolveTask(fmt.Sprint(taskID)).Store.ListDiagnosticCandidates(taskID, passiveRunRef, 2)
	if err != nil || len(rows) != 1 {
		t.Fatal(err)
	}
	candidate := rows[0]
	const empty = "4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945"
	analysisDigest := strings.Repeat("b", 64)
	var requestID int64
	if err := s.m.pg.QueryRowContext(t.Context(), `INSERT INTO diagnostic_candidate_verification_requests(task_id,candidate_id,original_run_ref,original_evidence_version,original_evidence_digest,requester,request_key,method)
VALUES($1,$2,$3,$4,$5,'ARTEX','synthetic-llm-plan-v2','llm/v1') RETURNING id`, taskID, candidate.ID, candidate.RunRef, candidate.EvidenceVersion, candidate.EvidenceDigest).Scan(&requestID); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO diagnostic_candidate_verification_events(request_id,step,process_state,reason,sources_digest,rule_version) VALUES($1,1,'requested','selected_by_user',$2,'selected/llm-v1')`, []any{requestID, empty}},
		{`INSERT INTO diagnostic_candidate_verification_events(request_id,step,process_state,reason,sources_digest,rule_version) VALUES($1,2,'checking_stored_evidence','analysis_started',$2,'selected/llm-v1')`, []any{requestID, empty}},
		{`INSERT INTO diagnostic_candidate_verification_analyses(request_id,proposal,proposal_digest,profile_id,model_requests,input_tokens,output_tokens,cost_usd_micros) VALUES($1,'{}'::jsonb,$2,1,1,0,0,0)`, []any{requestID, analysisDigest}},
		{`INSERT INTO diagnostic_candidate_verification_events(request_id,step,process_state,reason,sources_digest,rule_version) VALUES($1,3,'analysis_ready','analysis_available',$2,'selected/llm-v1')`, []any{requestID, empty}},
	} {
		if _, err := s.m.pg.ExecContext(t.Context(), step.sql, step.args...); err != nil {
			t.Fatal(err)
		}
	}
	insert := func(version string) error {
		plan, _ := json.Marshal(map[string]any{"version": version, "task_id": taskID, "candidate_id": candidate.ID, "evidence_digest": candidate.EvidenceDigest,
			"original_run_ref": candidate.RunRef, "analysis_digest": analysisDigest, "target_id": "owned-target", "target_revision": 3})
		_, err := s.m.pg.ExecContext(t.Context(), `INSERT INTO diagnostic_candidate_verification_plans(request_id,plan,plan_digest,target_id,target_revision,expires_at)
VALUES($1,$2::jsonb,$3,'owned-target',3,$4)`, requestID, plan, strings.Repeat("c", 64), time.Now().Add(10*time.Minute))
		return err
	}
	if err := insert("candidate-llm-plan/v9"); err == nil {
		t.Fatal("알 수 없는 계획 판본을 받음")
	}
	if err := insert(candidateLLMPlanV2); err != nil {
		t.Fatalf("학습 로그인 계획 v2를 거부: %v", err)
	}
}
