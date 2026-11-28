//go:build linux

package server

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/candidateverify"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
	"github.com/Autumn-27/artex/transmit"
)

// 인증 계획의 첫 행동과 첫 인증 읽기 결속(#1002 G13 결정안): 첫 행동이 원본 인증 관찰과 같은 재현이면 그 원본 상태를
// first_read_status로 계획에 싣는다(분석 제안 순서 그대로, 요청 추가 없음). 학습 로그인 계획의 첫 행동이 HEAD면 계획하지
// 않는다(로그인 화면 복귀를 확인할 수 없어 실행하면 verified만 해제됨). 로그인 설정(9칸) 계획의 HEAD는 지금처럼 받는다.
func TestSelectedAuthenticatedPlanFirstReadBinding(t *testing.T) {
	now := time.Now().UTC()
	base := syntheticCandidateAssessmentContext(t)
	candidate := base.Original.Candidate
	scope := transmit.Scope{TaskRef: "42", RunRef: candidate.RunRef, CaseRef: "case", ResetRef: "reset", PolicyRef: "policy"}
	account := strings.Repeat("1", 64)
	original := func(status int, method string) *candidateverify.StoredObservationV2 {
		event := e2proxy.Event{Index: 2, Stage: "result", Receipt: e2proxy.Receipt{Version: e2proxy.JournalVersionV3, Scope: scope, IntentID: candidate.IntentID,
			PolicyRevision: "rev", CallRef: candidate.CallRef, AttemptID: "attempt-original", Sequence: 1, Method: method, RuleRef: "rule",
			Decision: "allowed", Reason: e2proxy.Complete, ForwardAttempted: true, RequestWritten: true, ResponseReceived: true, ResponseComplete: true,
			AuditComplete: true, StatusCode: status, At: now.Add(10 * time.Millisecond)}}
		o := e2proxy.HTTPObservation{Sequence: 1, AttemptRef: event.AttemptID, Method: method, Endpoint: "/rest/items", ExactFunction: true, RuleRef: event.RuleRef,
			Decision: event.Decision, Reason: event.Reason, StatusCode: status, ResponseComplete: true, ForwardAttempted: true, AuditComplete: true, ObservedAt: now,
			RequestAuthContext: "cookie", RequestAccountRef: account}
		rawScope, _ := json.Marshal(scope)
		rawObs, _ := json.Marshal(o)
		return &candidateverify.StoredObservationV2{Revision: 2, HeaderMode: e2proxy.HeaderTestAccountPassthrough,
			Source: candidateverify.SourceV2{CallRef: candidate.CallRef, IntentID: candidate.IntentID, TaskRef: scope.TaskRef, RunRef: scope.RunRef,
				ScopeDigest: db.DiagnosticEvidenceDigest(string(rawScope)), PolicyRevision: event.PolicyRevision, Observation: o, Digest: db.DiagnosticEvidenceDigest(string(rawObs))},
			SelectedProof: &e2runner.SelectedAuditProof{Event: event, Checkpoint: e2proxy.JournalCheckpoint{Version: e2proxy.JournalVersionV3, JournalID: "j", Sequence: 2,
				MAC: strings.Repeat("a", 64), Scope: scope}}}
	}
	_, input, planScope, target := learnedPlanFixture(now, nil)
	analysis := func(actions ...CandidateProposedAction) candidateAnalysisView {
		return candidateAnalysisView{Digest: strings.Repeat("b", 64), Proposal: CandidateAnalysisProposal{Version: "selected/analysis-v1", CandidateID: candidate.ID, Actions: actions}}
	}
	get := CandidateProposedAction{Purpose: "Repeat authenticated read", Method: "GET", PathHint: "/rest/items"}
	head := CandidateProposedAction{Purpose: "Check headers", Method: "HEAD", PathHint: "/rest/items"}
	control := get
	control.Kind = "normal_control"
	learned := &CandidatePlanAuth{Learned: &CandidateLearnedLogin{Method: selectedJSONCSRFMethod(), Trust: CandidateLoginTrustVerified, VerifiedRef: strings.Repeat("e", 64)}}
	configuredLogin := cookieAuth().Login
	configuredLogin.Path = "/signin"
	configured := &CandidatePlanAuth{Configured: &configuredLogin}
	for _, tc := range []struct {
		name   string
		obs    *candidateverify.StoredObservationV2
		auth   *CandidatePlanAuth
		acts   []CandidateProposedAction
		ok     bool
		status int
	}{
		{"learned get reproduction 200", original(200, "GET"), learned, []CandidateProposedAction{get}, true, 200},
		{"learned get reproduction 500 (error disclosure)", original(500, "GET"), learned, []CandidateProposedAction{get, head}, true, 500},
		{"normal control first does not inherit original status", original(500, "GET"), learned, []CandidateProposedAction{control, get}, true, 0},
		{"learned head first", original(200, "GET"), learned, []CandidateProposedAction{head, get}, false, 0},
		{"configured head first still planned", original(200, "GET"), configured, []CandidateProposedAction{head, get}, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, _, err := makeCandidateLLMPlan(now, candidate, tc.obs, analysis(tc.acts...), input, planScope, target, tc.auth)
			if tc.ok != (err == nil) {
				t.Fatalf("plan err=%v want ok=%t", err, tc.ok)
			}
			if err == nil && p.FirstReadStatus != tc.status {
				t.Fatalf("first_read_status=%d want %d", p.FirstReadStatus, tc.status)
			}
		})
	}
}
