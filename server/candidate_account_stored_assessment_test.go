package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
	"github.com/Autumn-27/artex/transmit"
)

// 계정 붙은 후보(#950 계정 결속 회차)는 같은 계정 참조로 봉인된 독립 관찰이 있어도 저장 관찰 판정을 타지 않는다(9칸-2a,
// #1027 동찬 리뷰 P2). 같은 fixture에서 익명 대조는 저장 관찰 판정이 열려(계획 요청 409 stored_evidence_assessment_pending)
// fixture가 그 경로에 닿음을 보이고, 계정 붙은 후보는
//   - 저장 관찰 판정 입구(ReadCandidateStoredAssessmentContext: 분석 뒤 자동 예약 · 재시작 복구 · 실행이 모델을 부르기 전에
//     읽는 곳)가 거부하고,
//   - 계획 요청은 고정 409 candidate_account_verification_unavailable이고,
//   - 이력은 analysis_ready 그대로(계획 · 판정 없음)이고,
//   - 분석 근거 요약은 저장 관찰 평가 예정이 아니며,
//   - 설치 모델에는 요청이 가지 않는다.
func TestCandidateAccountBoundSkipsStoredAssessmentPostgres(t *testing.T) {
	for _, tc := range []struct {
		name, account string
	}{
		{"anonymous-control", ""},
		{"account-bound", strings.Repeat("a1", 32)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, finding, _ := trafficEvidenceServer(t)
			stored, err := s.m.pg.GetFinding(finding.FindingID)
			if err != nil || stored.TaskID == nil {
				t.Fatal(err)
			}
			taskID := *stored.TaskID
			if err := saveDiagnosisSelectedVerificationPolicy(t.Context(), s.m.pg.DB, taskID, passiveRunRef); err != nil {
				t.Fatal(err)
			}
			task := s.m.ResolveTask(fmt.Sprint(taskID))
			intent, err := task.Store.AddIntent(map[string]any{"description": "synthetic account read"}, 5, nil, "test")
			if err != nil {
				t.Fatal(err)
			}
			scope := transmit.Scope{TaskRef: fmt.Sprint(taskID), RunRef: passiveRunRef}
			rawScope, _ := json.Marshal(scope)
			at := time.Now().UTC()
			const policyRevision, journal = "synthetic-policy", "journal-account-stored"
			mac := strings.Repeat("a", 64)
			// 원래 호출(순번 1)과 저장 뒤 독립 호출(순번 2). 둘 다 Host v3 결과 사건 · 봉인 검사가 있는 같은 기능 · 같은 인증 문맥이다.
			result := func(sequence uint64, callRef, attemptRef string) e2runner.TrustedResult {
				obs := e2proxy.HTTPObservation{Sequence: sequence, AttemptRef: attemptRef, Method: "GET", Endpoint: "/documents", ExactFunction: true,
					RequestAuthContext: "none", RuleRef: "approved-rule", Decision: "allowed", Reason: e2proxy.Complete, StatusCode: 200,
					ResponseComplete: true, ForwardAttempted: true, AuditComplete: true, ObservedAt: at}
				headerMode := e2proxy.HeaderPreserve
				if tc.account != "" {
					obs.RequestAuthContext, obs.RequestAccountRef = "cookie", tc.account
					headerMode = e2proxy.HeaderTestAccountPassthrough
				}
				event := e2proxy.Event{Index: sequence * 2, Stage: "result", Receipt: e2proxy.Receipt{Version: e2proxy.JournalVersionV3, Scope: scope,
					IntentID: intent, PolicyRevision: policyRevision, CallRef: callRef, AttemptID: attemptRef, Sequence: sequence, Method: "GET",
					RuleRef: "approved-rule", Decision: "allowed", Reason: e2proxy.Complete, ForwardAttempted: true, RequestWritten: true,
					ResponseReceived: true, ResponseComplete: true, AuditComplete: true, StatusCode: 200, At: at.Add(25 * time.Millisecond)}}
				checkpoint := e2proxy.JournalCheckpoint{Version: e2proxy.JournalVersionV3, JournalID: journal, Sequence: sequence * 2, MAC: mac, Scope: scope}
				out := e2runner.TrustedResult{Classification: "completed", Final: true, ProcessDrained: true, ProxyDrained: true,
					Execution:     e2proxy.ExecutionView{Scope: scope, IntentID: intent, PolicyRevision: policyRevision},
					Call:          e2proxy.CallResult{CallRef: callRef, IntentID: intent, Final: true, AuditComplete: true, Observations: []e2proxy.HTTPObservation{obs}},
					SelectedProof: &e2runner.SelectedAuditProof{Event: event, Checkpoint: checkpoint}}
				out.Execution.HeaderMode, out.Execution.AuditComplete = headerMode, true
				return out
			}
			primary, followup := result(1, "account-call-a", "account-attempt-a"), result(2, "account-call-b", "account-attempt-b")
			evidenceCall := primary
			evidenceCall.SelectedProof = nil
			evidence, err := json.Marshal(map[string]any{"trusted": evidenceCall})
			if err != nil {
				t.Fatal(err)
			}
			candidateID, err := task.Store.RecordDiagnosticCandidateWithFence(t.Context(), db.DiagnosticCandidate{TaskID: taskID, IntentID: intent,
				RunRef: passiveRunRef, CallRef: primary.Call.CallRef, VulnClass: "security_headers", Name: "합성 관찰", Summary: "모델 주장",
				Classification: "completed", Verification: "manual_review_required", EvidenceVersion: 1, Evidence: string(evidence),
				EvidenceDigest: db.DiagnosticEvidenceDigest(string(evidence)), ObservedAt: at},
				func() (db.DiagnosticCandidateSaveFence, error) {
					return db.DiagnosticCandidateSaveFence{AttemptHighWater: 1, TaskRef: scope.TaskRef, RunRef: passiveRunRef,
						ScopeDigest: db.DiagnosticEvidenceDigest(string(rawScope)), PolicyRevision: policyRevision}, nil
				})
			if err != nil {
				t.Fatal(err)
			}
			state := requestApprovalRunState{RunRef: passiveRunRef, Phase: "closed", Outcome: "completed", DrainComplete: true}
			if err := saveDiagnosisRunRecordGoal(t.Context(), s.m.pg.DB, taskID, state, nil, nil, nil, []e2runner.TrustedResult{primary, followup}); err != nil {
				t.Fatal(err)
			}
			if err := s.m.pg.RecordSealCheck(t.Context(), db.SealCheckRecord{Limit: 128, TaskID: taskID, RunRef: passiveRunRef,
				Head:   db.ProductCheckpoint{JournalID: journal, Sequence: 4, MAC: mac},
				Checks: []db.SealCheck{{Sequence: 2, MAC: mac, Included: true}, {Sequence: 4, MAC: mac, Included: true}}}); err != nil {
				t.Fatal(err)
			}
			rows, err := task.Store.ListDiagnosticCandidates(taskID, passiveRunRef, 2)
			if err != nil || len(rows) != 1 {
				t.Fatal(err)
			}

			owner := &verificationOwnerEndpoint{task: fmt.Sprint(taskID)}
			auth := func(*http.Request) (string, error) { return "ARTEX", nil }
			path := fmt.Sprintf("/api/product/tasks/%d/candidates/%d/verifications", taskID, candidateID)
			history := func() candidateVerificationPage {
				t.Helper()
				w := httptest.NewRecorder()
				candidateVerificationHTTP(w, httptest.NewRequest(http.MethodGet, path, nil), s.m.pg.DB, auth, owner)
				var page candidateVerificationPage
				if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil || len(page.Verifications) != 1 {
					t.Fatalf("history %d: %s", w.Code, w.Body.String())
				}
				return page
			}
			selectReq := httptest.NewRequest(http.MethodPost, path, strings.NewReader(fmt.Sprintf(`{"request_id":"account-stored-1","evidence_digest":%q}`, rows[0].EvidenceDigest)))
			selectReq.Header.Set("Content-Type", "application/json")
			selected := httptest.NewRecorder()
			candidateVerificationHTTP(selected, selectReq, s.m.pg.DB, auth, owner)
			var page candidateVerificationPage
			if selected.Code != 200 || json.Unmarshal(selected.Body.Bytes(), &page) != nil || len(page.Verifications) != 1 {
				t.Fatalf("selection %d: %s", selected.Code, selected.Body.String())
			}
			requestID, err := strconv.ParseInt(page.Verifications[0].ID, 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			selectedContext, err := ReadCandidateSelectedContext(t.Context(), s.m.pg.DB, requestID)
			if err != nil || selectedContext.OriginalObservation == nil || selectedContext.SourceUnavailable ||
				selectedContext.OriginalObservation.Source.Observation.RequestAccountRef != tc.account {
				t.Fatalf("sealed original observation not bound: %v", err)
			}

			// 분석은 기록된 제안으로 끝낸다(분석 모델 호출은 이 시험의 대상이 아니다). 그 뒤 설치 모델에 가는 요청을 센다.
			var modelCalls atomic.Int64
			modelHost := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				modelCalls.Add(1)
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			defer modelHost.Close()
			profileID, err := s.m.pg.SaveProfile(&db.LLMProfile{Name: fmt.Sprintf("account-stored-%d", time.Now().UnixNano()), Format: "openai",
				Model: "local:account-stored", BaseURL: modelHost.URL + "/v1", APIKey: "synthetic-local-key", ContextWindowK: 64, MaxTokens: 512})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = s.m.pg.DeleteProfile(profileID) })
			if err := BeginCandidateAnalysis(t.Context(), s.m.pg.DB, selectedContext); err != nil {
				t.Fatal(err)
			}
			proposal := CandidateAnalysisProposal{Version: "selected/analysis-v1", CandidateID: candidateID, Claim: "Synthetic concern",
				NormalExplanation: "A normal explanation remains possible", BusinessQuestions: []string{"Is this access intended?"},
				Actions: []CandidateProposedAction{{Purpose: "Compare a bounded read", Method: "GET", PathHint: "/documents"}}, Limitations: "Synthetic"}
			if err := CompleteCandidateAnalysis(t.Context(), s.m.pg.DB, selectedContext, profileID, proposal,
				diagnosisprep.ModelUsage{UsageKnown: true, Requests: 1, InputTokens: 10, OutputTokens: 10}); err != nil {
				t.Fatal(err)
			}
			page = history()
			if page.Verifications[0].Latest.State != "analysis_ready" || page.Verifications[0].Analysis == nil {
				t.Fatalf("analysis not ready: %+v", page.Verifications[0].Latest)
			}
			if got := candidateAnalysisEvidence(selectedContext, selectedContext.OriginalObservation); got.StoredReproductions != 1 ||
				got.StoredAssessmentPending != (tc.account == "") {
				t.Fatalf("analysis summary stored=%d expected=%v", got.StoredReproductions, got.StoredAssessmentPending)
			}

			storedContext, storedErr := ReadCandidateStoredAssessmentContext(t.Context(), s.m.pg.DB, requestID)
			now := time.Now().UTC()
			owner.scope = &diagnosisprep.Scope{TargetRef: "target-synthetic", ScopeRef: "scope-synthetic", AttestationRef: "attestation-synthetic",
				Origin: "https://owned.example", PathPrefixes: []string{"/documents"}, Methods: []string{"GET"},
				QueryPolicy: "any", BodyPolicy: "bounded", ApprovalMode: "installed_delegation", ExpiresAt: now.Add(time.Hour)}
			owner.target = &diagnosisprep.ProductTarget{ID: "target-synthetic", Origin: "https://owned.example", State: "approved", Revision: 3,
				PathPrefixes: []string{"/documents"}, Methods: []string{"GET"}, ApprovedAt: now.Add(-time.Hour), ExpiresAt: now.Add(time.Hour)}
			planReq := httptest.NewRequest(http.MethodPost, path+"/"+page.Verifications[0].ID+"/plan",
				strings.NewReader(fmt.Sprintf(`{"analysis_digest":%q}`, page.Verifications[0].Analysis.Digest)))
			planReq.Header.Set("Content-Type", "application/json")
			planned := httptest.NewRecorder()
			candidateVerificationLLMPlanHTTP(planned, planReq, s.m.pg.DB, auth, owner)
			planCode := candidateErrorCode(t, planned)

			if tc.account == "" {
				if storedErr != nil || len(storedContext.Followup) != 1 || planned.Code != 409 || planCode != "stored_evidence_assessment_pending" {
					t.Fatalf("anonymous control did not reach the stored path: err=%v followup=%d plan=%d %s", storedErr, len(storedContext.Followup), planned.Code, planCode)
				}
				return
			}
			if !errors.Is(storedErr, ErrCandidateStoredLLMEvidence) || !errors.Is(storedErr, errCandidateAccountBoundStored) {
				t.Fatalf("account-bound candidate entered stored assessment: %v", storedErr)
			}
			if planned.Code != 409 || planCode != CandidateAccountVerificationUnavailable {
				t.Fatalf("plan %d %s", planned.Code, planCode)
			}
			page = history()
			if page.Verifications[0].Latest.State != "analysis_ready" || page.Verifications[0].LLMPlan != nil || page.Verifications[0].Latest.Verdict != nil {
				t.Fatalf("history changed: %+v", page.Verifications[0].Latest)
			}
			if modelCalls.Load() != 0 {
				t.Fatalf("installed model called %d times", modelCalls.Load())
			}
		})
	}
}
