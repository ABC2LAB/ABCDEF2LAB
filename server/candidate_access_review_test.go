package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
	"github.com/Autumn-27/artex/report"
	"github.com/Autumn-27/artex/transmit"
)

// storeObjectAccessCandidate는 계정 세션으로 관찰한 객체 조회 후보(IDOR 의심) 하나를 남긴다. 판정은 모델 몫이 아니므로 확인 주장은 없다.
func storeObjectAccessCandidate(t *testing.T, s *Server, taskID int64) int64 {
	t.Helper()
	return storeAccessCandidate(t, s, taskID, accessCandidateFixture{vulnClass: "idor", name: "주문 객체 교차 조회 의심", endpoint: "/api/orders/12",
		attempt: "access-attempt-a", call: "access-call-a", sequence: 2})
}

// accessCandidateFixture는 접근통제 후보 하나의 관찰 모양이다(후보마다 시도·호출 참조와 순번이 달라야 한다).
type accessCandidateFixture struct {
	vulnClass, name, endpoint, attempt, call string
	sequence                                 uint64
}

func storeAccessCandidate(t *testing.T, s *Server, taskID int64, f accessCandidateFixture) int64 {
	t.Helper()
	task := s.m.ResolveTask(fmt.Sprint(taskID))
	intent, err := task.Store.AddIntent(map[string]any{"description": "synthetic cross-account object read"}, 5, nil, "test")
	if err != nil {
		t.Fatal(err)
	}
	observation := e2proxy.HTTPObservation{Sequence: f.sequence, AttemptRef: f.attempt, Method: "GET", Endpoint: f.endpoint, ExactFunction: true,
		RequestAuthContext: "cookie", RuleRef: "approved-rule", Decision: "allowed", StatusCode: 200, ResponseComplete: true, ForwardAttempted: true,
		AuditComplete: true, ObservedAt: time.Now().UTC()}
	primary := map[string]any{"trusted": map[string]any{"classification": "completed", "final": true, "output_truncated": false,
		"execution": map[string]any{"scope": map[string]string{"TaskRef": fmt.Sprint(taskID), "RunRef": passiveRunRef}, "intent_id": intent, "policy_revision": "synthetic-policy", "header_mode": "preserve"},
		"call":      map[string]any{"call_ref": f.call, "intent_id": intent, "final": true, "audit_complete": true, "observations": []e2proxy.HTTPObservation{observation}},
	}}
	raw, err := json.Marshal(primary)
	if err != nil {
		t.Fatal(err)
	}
	c := db.DiagnosticCandidate{TaskID: taskID, IntentID: intent, RunRef: passiveRunRef, CallRef: f.call, VulnClass: f.vulnClass,
		Name: f.name, Summary: "다른 계정 권한으로 보일 수 있음", Classification: "completed", Verification: "manual_review_required",
		EvidenceVersion: 1, Evidence: string(raw), EvidenceDigest: db.DiagnosticEvidenceDigest(string(raw)), ObservedAt: time.Now().UTC()}
	scope, err := json.Marshal(map[string]string{"TaskRef": fmt.Sprint(taskID), "RunRef": passiveRunRef})
	if err != nil {
		t.Fatal(err)
	}
	id, err := task.Store.RecordDiagnosticCandidateWithFence(t.Context(), c, func() (db.DiagnosticCandidateSaveFence, error) {
		return db.DiagnosticCandidateSaveFence{AttemptHighWater: 1, TaskRef: fmt.Sprint(taskID), RunRef: passiveRunRef, ScopeDigest: db.DiagnosticEvidenceDigest(string(scope)), PolicyRevision: "synthetic-policy"}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// 선택형 후속 검토(e3/v1): 객체 접근통제 후보만 받고, 선택은 송신 없이 기록만 남기며, 사건 단계는 저장소가 강제하고(실행 결속 없는
// 시작·실행 없는 판정·판정 없는 완료 거부), 이력·보고서는 그 기록으로 막히지 않는다. 고르지 않은 후보는 행이 없다.
func TestSelectedAccessReviewRequestAndEventsPostgres(t *testing.T) {
	s, finding, request := trafficEvidenceServer(t)
	stored, err := s.m.pg.GetFinding(finding.FindingID)
	if err != nil || stored.TaskID == nil {
		t.Fatal(err)
	}
	taskID := *stored.TaskID
	if err := saveDiagnosisSelectedVerificationPolicy(t.Context(), s.m.pg.DB, taskID, passiveRunRef); err != nil {
		t.Fatal(err)
	}
	other := storePassiveCandidate(t, s, taskID, "html_nosniff_missing", "nosniff_missing", "")
	access := storeObjectAccessCandidate(t, s, taskID)
	function := storeAccessCandidate(t, s, taskID, accessCandidateFixture{vulnClass: "bfla", name: "관리자 사용자 목록 일반 회원 조회 의심",
		endpoint: "/api/admin/users", attempt: "access-attempt-f", call: "access-call-f", sequence: 3})
	rows, err := s.m.ResolveTask(fmt.Sprint(taskID)).Store.ListDiagnosticCandidates(taskID, passiveRunRef, 4)
	if err != nil || len(rows) != 3 {
		t.Fatalf("candidate read: count=%d err=%v", len(rows), err)
	}
	digest := map[int64]string{}
	var trusted []e2runner.TrustedResult
	for _, row := range rows {
		digest[row.ID] = row.EvidenceDigest
		var envelope struct {
			Trusted e2runner.TrustedResult `json:"trusted"`
		}
		if err := json.Unmarshal([]byte(row.Evidence), &envelope); err != nil {
			t.Fatal(err)
		}
		r := envelope.Trusted
		r.ProcessDrained, r.ProxyDrained, r.Execution.AuditComplete = true, true, true
		trusted = append(trusted, r)
	}
	state := requestApprovalRunState{RunRef: passiveRunRef, Phase: "closed", Outcome: "completed", DrainComplete: true}
	if err := saveDiagnosisRunRecordGoal(t.Context(), s.m.pg.DB, taskID, state, nil, nil, nil, trusted); err != nil {
		t.Fatal(err)
	}
	owner := &verificationOwnerEndpoint{task: fmt.Sprint(taskID)}
	invoke := func(candidate int64, body string) *httptest.ResponseRecorder {
		method := http.MethodGet
		if body != "" {
			method = http.MethodPost
		}
		req := httptest.NewRequest(method, fmt.Sprintf("/api/product/tasks/%d/candidates/%d/verifications", taskID, candidate), strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		response := httptest.NewRecorder()
		candidateVerificationHTTP(response, req, s.m.pg.DB, func(*http.Request) (string, error) { return "ARTEX", nil }, owner)
		return response
	}
	body := func(key string, candidate int64) string {
		return fmt.Sprintf(`{"request_id":"%s","evidence_digest":"%s","method":"e3/v1"}`, key, digest[candidate])
	}
	if got := invoke(other, body("access-review-0", other)); got.Code != 409 || !strings.Contains(got.Body.String(), "access_review_not_applicable") {
		t.Fatalf("non access-control candidate accepted for program review: status=%d body=%s", got.Code, got.Body.String())
	}
	if got := invoke(other, ""); got.Code != 200 || strings.Contains(got.Body.String(), "access_class") {
		t.Fatalf("non access-control candidate gained an access class: status=%d body=%s", got.Code, got.Body.String())
	}
	assertAccessDecisiveOmitted(t, "no access review request", invoke(access, ""))
	if got := invoke(access, fmt.Sprintf(`{"request_id":"access-review-x","evidence_digest":"%s","method":"e3/v1"}`, strings.Repeat("0", 64))); got.Code != 409 {
		t.Fatalf("stale evidence digest accepted: status=%d", got.Code)
	}
	selected := invoke(access, body("access-review-1", access))
	var page candidateVerificationPage
	if selected.Code != 200 || json.Unmarshal(selected.Body.Bytes(), &page) != nil || len(page.Verifications) != 1 ||
		page.Verifications[0].Method != AccessReviewMethod || page.Verifications[0].Latest.State != "requested" || page.Verifications[0].Latest.Verdict != nil {
		t.Fatalf("selection not stored as an unassessed e3/v1 request: status=%d body=%s", selected.Code, selected.Body.String())
	}
	// 작업대 분류(D4)는 보고서와 같은 규칙: 실행 전에는 후보 표기(idor → BOLA·세부 IDOR)다.
	if c := page.AccessClass; c == nil || *c != (candidateAccessClassView{Class: report.AccessClassBOLA, DirectObjectReference: true, Source: report.AccessClassFromCandidate}) {
		t.Fatalf("selection page access class: %+v", c)
	}
	assertAccessDecisiveOmitted(t, "access review requested but not observed", selected)
	if retry := invoke(access, body("access-review-1", access)); retry.Code != 200 {
		t.Fatalf("idempotent selection retry status=%d", retry.Code)
	}
	if again := invoke(access, body("access-review-2", access)); again.Code != 409 || !strings.Contains(again.Body.String(), "verification_already_pending") {
		t.Fatalf("second open selection accepted: status=%d", again.Code)
	}
	// 모델 선택 검증으로 같은 IDOR 후보를 돌리는 길은 여전히 닫혀 있다.
	if llm := invoke(access, fmt.Sprintf(`{"request_id":"access-review-3","evidence_digest":"%s"}`, digest[access])); llm.Code != 409 {
		t.Fatalf("model verification opened for an IDOR candidate: status=%d", llm.Code)
	}
	// 기능 수준(BFLA) 후보도 모델 검증으로 넘기지 않는다: 접근통제 후보는 E③ 판정기만 판정한다(작업 지시 §3.4).
	if llm := invoke(function, fmt.Sprintf(`{"request_id":"function-review-llm","evidence_digest":"%s"}`, digest[function])); llm.Code != 409 ||
		!strings.Contains(llm.Body.String(), "access_control_requires_e3") {
		t.Fatalf("model verification opened for a BFLA candidate: status=%d body=%s", llm.Code, llm.Body.String())
	}
	var unselected int
	if err := s.m.pg.QueryRowContext(t.Context(), `SELECT count(*) FROM diagnostic_candidate_verification_requests WHERE candidate_id=$1`, other).Scan(&unselected); err != nil || unselected != 0 {
		t.Fatalf("unselected candidate gained a request row: count=%d err=%v", unselected, err)
	}
	// 기능 수준(BFLA) 후보도 사용자가 고르면 e3/v1 선택 기록만 남는다(D1 읽기 전용 수직 비교는 준비 서비스가 조건을 다시 본 뒤 연다).
	if err := s.m.pg.QueryRowContext(t.Context(), `SELECT count(*) FROM diagnostic_candidate_verification_requests WHERE candidate_id=$1`, function).Scan(&unselected); err != nil || unselected != 0 {
		t.Fatalf("function candidate gained a request row before selection: count=%d err=%v", unselected, err)
	}
	var functionPage candidateVerificationPage
	if got := invoke(function, body("function-review-1", function)); got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &functionPage) != nil ||
		len(functionPage.Verifications) != 1 || functionPage.Verifications[0].Method != AccessReviewMethod ||
		functionPage.Verifications[0].Latest.State != "requested" || functionPage.Verifications[0].Latest.Verdict != nil ||
		functionPage.AccessClass == nil || *functionPage.AccessClass != (candidateAccessClassView{Class: report.AccessClassBFLA, Source: report.AccessClassFromCandidate}) {
		t.Fatalf("function candidate selection not stored as e3/v1 request: status=%d body=%s", got.Code, got.Body.String())
	}
	// reportOK는 세 형식이 모두 나오는지 보고, 내부 HTML 본문과 접근통제 분류(D4) 문구 포함을 대조한다.
	reportOK := func(stage string, want ...string) {
		t.Helper()
		for _, suffix := range []string{"&audience=internal", "", "&audience=internal&format=docx"} {
			response := request("GET", fmt.Sprintf("/api/report/diagnostic?task=%d%s", taskID, suffix), "")
			if response.Code != 200 {
				t.Fatalf("%s: e3/v1 history blocked report %s: status=%d body=%s", stage, suffix, response.Code, response.Body.String())
			}
			if suffix != "&audience=internal" {
				continue
			}
			for _, text := range want {
				if !strings.Contains(response.Body.String(), report.NoMiddleDot(text)) {
					t.Fatalf("%s: report lacks %q", stage, text)
				}
			}
		}
	}
	reportOK("selected", "BOLA(객체 수준 권한 위반 의심) · 세부 IDOR(직접 객체 참조) — 최초 후보 표기(미검증)",
		"BFLA(기능 수준 권한 위반 의심) — 최초 후보 표기(미검증)", "검토 중 · 정책·조건 확인 대기", "접근통제 분류별 집계",
		"새 재현 요청 없음(후속 실행을 열지 않음)")
	functionRequestID, err := strconv.ParseInt(functionPage.Verifications[0].ID, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	if err := FailAccessReviewBeforeStart(t.Context(), s.m.pg.DB, functionRequestID, AccessReviewReasonApprovalModeUnsupported); err != nil {
		t.Fatal("approval-mode refusal was not stored:", err)
	}
	refusalRequest, found, err := ReadAccessReviewRequest(t.Context(), s.m.pg.DB, functionRequestID)
	if err != nil || !found || refusalRequest.Step != 2 || refusalRequest.State != "failed" {
		t.Fatalf("approval-mode refusal did not close step 2: %+v found=%v err=%v", refusalRequest, found, err)
	}
	var refused candidateVerificationPage
	if got := invoke(function, ""); got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &refused) != nil || len(refused.Verifications) != 1 ||
		refused.Verifications[0].Latest.State != "failed" ||
		refused.Verifications[0].Latest.Reason != AccessReviewReasonApprovalModeUnsupported || refused.Verifications[0].Latest.Verdict != nil {
		t.Fatalf("approval-mode refusal was not readable as step 2 failed: status=%d body=%s", got.Code, got.Body.String())
	}
	requestID, err := strconv.ParseInt(page.Verifications[0].ID, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	req, found, err := ReadAccessReviewRequest(t.Context(), s.m.pg.DB, requestID)
	if err != nil || !found || req.Step != 1 || req.State != "requested" || req.CandidateID != access {
		t.Fatalf("request read: %+v found=%v err=%v", req, found, err)
	}
	if _, err := ReadAccessReviewCandidate(t.Context(), s.m.pg.DB, req); err != nil {
		t.Fatal("selected original candidate rejected:", err)
	}
	// 실행 결속 없이 시작·판정하는 사건은 저장소가 거부한다.
	if _, err := s.m.pg.ExecContext(t.Context(), `INSERT INTO diagnostic_candidate_verification_events(request_id,step,process_state,reason,sources,sources_digest,rule_version,execution_ref) VALUES($1,2,'running','execution_started','[]'::json,$2,'selected/e3-v1','run-unbound')`,
		requestID, emptyAccessReviewSourcesDigest); err == nil {
		t.Fatal("running event without an execution binding accepted")
	}
	if FinishAccessReview(t.Context(), s.m.pg.DB, requestID, "run-unbound", "completed", "confirmed", AccessReviewReasonConfirmed, testAccessResult("completed", AccessReviewReasonConfirmed)) == nil {
		t.Fatal("verdict without a started execution accepted")
	}
	statedAt := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	applied := AccessReviewApplied{Class: report.AccessClassBOLA, DirectObjectReference: true, PolicyChoice: "owner_only",
		PolicyOrigin: report.AccessPolicyOriginOperator, PolicyStatedBy: "ARTEX", PolicyStatedAt: statedAt,
		ReadDirection: report.AccessReadDirectionObservation, OwnerAccountLabel: "tester-b", CrossAccountLabel: "tester-a"}
	if StartAccessReviewExecution(t.Context(), s.m.pg.DB, requestID, taskID, "run-e3-review-original", strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64), applied) == nil {
		t.Fatal("original task reused as the follow-up execution")
	}
	created, err := s.m.CreateTask("synthetic access review followup", "synthetic", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	followupID, err := strconv.ParseInt(created.ID, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	followup := struct{ ID int64 }{followupID}
	if _, err := s.m.pg.ExecContext(t.Context(), `UPDATE tasks SET paused=true WHERE id=$1`, followup.ID); err != nil {
		t.Fatal(err)
	}
	runRef := "run-e3-review-synthetic"
	scope := transmit.Scope{TaskRef: strconv.FormatInt(followup.ID, 10), RunRef: runRef, CaseRef: digest[access], PolicyRef: "policy-e3-review-synthetic"}
	scopeRaw, _ := json.Marshal(scope)
	// 적용 분류·정책 요약이 어긋나면 실행 결속을 남기지 않는다(BFLA에 IDOR 세부 표시, 선언 출처인데 소유자 전용이 아님, 확인자 없음,
	// 객체 수준에 조회 전용 진술, 모름 정책).
	for name, bad := range map[string]func(*AccessReviewApplied){
		"bfla idor": func(a *AccessReviewApplied) { a.Class = report.AccessClassBFLA },
		"declaration other": func(a *AccessReviewApplied) {
			a.PolicyOrigin, a.PolicyChoice = report.AccessPolicyOriginDeclaration, "public"
		},
		"no stater":        func(a *AccessReviewApplied) { a.PolicyStatedBy = "" },
		"object read only": func(a *AccessReviewApplied) { a.PolicyReadOnly = true },
		"function not read only": func(a *AccessReviewApplied) {
			a.Class, a.DirectObjectReference, a.PolicyChoice = report.AccessClassBFLA, false, "admin_only"
			a.PolicyReadOnly = false
		},
		"unknown policy": func(a *AccessReviewApplied) { a.PolicyChoice = "unknown" },
		"no class":       func(a *AccessReviewApplied) { a.Class = "" },
		// 결정안 §1: 객체 수준은 비교 방향이 늘 있고, 방향은 닫힌 값·서로 다른 두 시험 계정 라벨이다. 기능 수준에는 없다.
		"object without direction": func(a *AccessReviewApplied) { a.ReadDirection, a.OwnerAccountLabel, a.CrossAccountLabel = "", "", "" },
		"unknown direction":        func(a *AccessReviewApplied) { a.ReadDirection = "guess" },
		"direction same labels":    func(a *AccessReviewApplied) { a.CrossAccountLabel = a.OwnerAccountLabel },
		"direction missing label":  func(a *AccessReviewApplied) { a.CrossAccountLabel = "" },
		"direction label shape":    func(a *AccessReviewApplied) { a.OwnerAccountLabel = "Tester B" },
		"function with direction": func(a *AccessReviewApplied) {
			a.Class, a.DirectObjectReference, a.PolicyChoice, a.PolicyReadOnly = report.AccessClassBFLA, false, "admin_only", true
		},
	} {
		b := applied
		bad(&b)
		if StartAccessReviewExecution(t.Context(), s.m.pg.DB, requestID, followup.ID, runRef, db.DiagnosticEvidenceDigest(string(scopeRaw)), strings.Repeat("b", 64), strings.Repeat("c", 64), b) == nil {
			t.Fatalf("%s: inconsistent applied classification accepted", name)
		}
	}
	// 저장소도 분류·정책 칸이 빠진 실행 결속 행을 받지 않는다.
	if _, err := s.m.pg.ExecContext(t.Context(), `INSERT INTO diagnostic_candidate_access_review_executions(request_id,followup_task_id,run_ref,scope_digest,declaration_digest,policy_digest) VALUES($1,$2,$3,$4,$4,$4)`,
		requestID, followup.ID, runRef, strings.Repeat("a", 64)); err == nil {
		t.Fatal("execution binding without applied classification accepted")
	}
	// CHECK는 UNKNOWN도 통과시키므로, 적용 칸 일부가 NULL인 직접 INSERT를 각각 막아야 한다.
	for name, fields := range map[string]struct{ choice, origin, statedBy any }{
		"missing choice":     {nil, "operator", "ARTEX"},
		"missing origin":     {"owner_only", nil, "ARTEX"},
		"missing stated by":  {"owner_only", "operator", nil},
		"wrong class choice": {"admin_only", "operator", "ARTEX"},
	} {
		if _, err := s.m.pg.ExecContext(t.Context(), `INSERT INTO diagnostic_candidate_access_review_executions
(request_id,followup_task_id,run_ref,scope_digest,declaration_digest,policy_digest,access_class,direct_object_reference,
policy_choice,policy_read_only,policy_reused,policy_origin,policy_stated_by,policy_stated_at)
VALUES($1,$2,$3,$4,$4,$4,'bola',true,$5,false,false,$6,$7,$8)`, requestID, followup.ID, runRef,
			strings.Repeat("a", 64), fields.choice, fields.origin, fields.statedBy, statedAt); err == nil {
			t.Fatalf("%s: incomplete or mismatched applied policy accepted", name)
		}
	}
	if _, err := s.m.pg.ExecContext(t.Context(), `INSERT INTO diagnostic_candidate_access_review_executions
(request_id,followup_task_id,run_ref,scope_digest,declaration_digest,policy_digest,access_class,direct_object_reference,
policy_choice,policy_read_only,policy_reused,policy_origin,policy_stated_by,policy_stated_at)
VALUES($1,$2,$3,$4,$4,$4,'bfla',false,'admin_only',false,false,'operator','ARTEX',$5)`, requestID, followup.ID, runRef,
		strings.Repeat("a", 64), statedAt); err == nil {
		t.Fatal("function review without read-only policy accepted by storage")
	}
	// 저장소도 비교 방향(결정안 §1)을 Go와 같은 규칙으로 막는다: 새 bola 행은 방향 필수, 셋이 같이, 닫힌 값·라벨 모양·서로 다름,
	// bfla에는 없음.
	for name, fields := range map[string]struct {
		class            string
		direct, readOnly bool
		choice           string
		direction        any
		owner, cross     any
	}{
		"bola without direction":   {"bola", true, false, "owner_only", nil, nil, nil},
		"direction without labels": {"bola", true, false, "owner_only", "observation", nil, nil},
		"unknown direction":        {"bola", true, false, "owner_only", "guess", "tester-b", "tester-a"},
		"same labels":              {"bola", true, false, "owner_only", "observation", "tester-a", "tester-a"},
		"label shape":              {"bola", true, false, "owner_only", "declaration", "Tester A", "tester-b"},
		"bfla with direction":      {"bfla", false, true, "admin_only", "declaration", "tester-a", "tester-b"},
	} {
		if _, err := s.m.pg.ExecContext(t.Context(), `INSERT INTO diagnostic_candidate_access_review_executions
(request_id,followup_task_id,run_ref,scope_digest,declaration_digest,policy_digest,access_class,direct_object_reference,
policy_choice,policy_read_only,policy_reused,policy_origin,policy_stated_by,policy_stated_at,read_direction,owner_account_label,cross_account_label)
VALUES($1,$2,$3,$4,$4,$4,$5,$6,$7,$8,false,'operator','ARTEX',$9,$10,$11,$12)`, requestID, followup.ID, runRef,
			strings.Repeat("a", 64), fields.class, fields.direct, fields.choice, fields.readOnly, statedAt,
			fields.direction, fields.owner, fields.cross); err == nil {
			t.Fatalf("%s: invalid read direction accepted by storage", name)
		}
	}
	if err := StartAccessReviewExecution(t.Context(), s.m.pg.DB, requestID, followup.ID, runRef, db.DiagnosticEvidenceDigest(string(scopeRaw)), strings.Repeat("b", 64), strings.Repeat("c", 64), applied); err != nil {
		t.Fatal("bound follow-up execution rejected:", err)
	}
	// 후속 회차 지도·판정 목록은 그 task의 실행 기록 방향을 읽는다(결정안 §1).
	if p, err := loadAccessReviewPrincipals(t.Context(), s.m.pg.DB, followup.ID); err != nil || !p.present || p.broken ||
		p.direction != report.AccessReadDirectionObservation || p.owner != "tester-b" || p.cross != "tester-a" {
		t.Fatalf("follow-up principals not read back: %+v %v", p, err)
	}
	if p, err := loadAccessReviewPrincipals(t.Context(), s.m.pg.DB, taskID); err != nil || p.present || p.broken {
		t.Fatalf("original task has review principals: %+v %v", p, err)
	}
	// 이행점검 준비도 같은 실행 기록에서 방향·라벨·선언 digest를 읽는다(읽기 기반 확정 후보를 같은 방향으로 다시 조회).
	if d, found, err := ReadAccessReviewDirection(t.Context(), s.m.pg.DB, followup.ID); err != nil || !found ||
		d.Direction != report.AccessReadDirectionObservation || d.OwnerLabel != "tester-b" || d.CrossLabel != "tester-a" ||
		d.DeclarationDigest != strings.Repeat("b", 64) {
		t.Fatalf("follow-up direction not read back: %+v %v %v", d, found, err)
	}
	if d, found, err := ReadAccessReviewDirection(t.Context(), s.m.pg.DB, taskID); err != nil || found || d != (AccessReviewDirection{}) {
		t.Fatalf("original task has a review direction: %+v %v %v", d, found, err)
	}
	for name, read := range map[string]func() (AccessReviewDirection, bool, error){
		"no pool": func() (AccessReviewDirection, bool, error) {
			return ReadAccessReviewDirection(t.Context(), nil, followup.ID)
		},
		"zero task": func() (AccessReviewDirection, bool, error) {
			return ReadAccessReviewDirection(t.Context(), s.m.pg.DB, 0)
		},
	} {
		if d, found, err := read(); !errors.Is(err, ErrAccessReviewDirection) || found || d != (AccessReviewDirection{}) {
			t.Fatalf("%s: direction read accepted: %+v %v %v", name, d, found, err)
		}
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if d, found, err := ReadAccessReviewDirection(cancelled, s.m.pg.DB, followup.ID); err == nil || found || d != (AccessReviewDirection{}) {
		t.Fatalf("cancelled direction read returned a record: %+v %v %v", d, found, err)
	}
	// 송신마다 감독자가 선택·실행 결속을 다시 본다: 붙기 전·멈춘 task·다른 run·다른 후보 digest·현재 확인 실패는 거부.
	currentErr := error(nil)
	guard, err := NewAccessReviewSupervisor(t.Context(), s.m.pg.DB, requestID, followup.ID, digest[access], func(context.Context) error { return currentErr })
	if err != nil {
		t.Fatal(err)
	}
	intent, err := created.Store.AddIntent(map[string]any{"summary": "program"}, 0, nil, "access_review_e3_v1")
	if err != nil {
		t.Fatal(err)
	}
	if guard.AuthorizeExecution(t.Context(), scope, intent) == nil {
		t.Fatal("unattached supervisor authorized a send")
	}
	guard.server = s
	if guard.AuthorizeExecution(t.Context(), scope, intent) == nil {
		t.Fatal("paused follow-up task authorized a send")
	}
	if _, err := s.m.pg.ExecContext(t.Context(), `UPDATE tasks SET paused=false WHERE id=$1`, followup.ID); err != nil {
		t.Fatal(err)
	}
	if err := guard.AuthorizeExecution(t.Context(), scope, intent); err != nil {
		t.Fatal("bound send rejected:", err)
	}
	for name, bad := range map[string]transmit.Scope{
		"other run":    {TaskRef: scope.TaskRef, RunRef: "run-other", CaseRef: scope.CaseRef, PolicyRef: scope.PolicyRef},
		"other case":   {TaskRef: scope.TaskRef, RunRef: runRef, CaseRef: strings.Repeat("0", 64), PolicyRef: scope.PolicyRef},
		"other policy": {TaskRef: scope.TaskRef, RunRef: runRef, CaseRef: scope.CaseRef, PolicyRef: "policy-other"},
		"other task":   {TaskRef: strconv.FormatInt(taskID, 10), RunRef: runRef, CaseRef: scope.CaseRef, PolicyRef: scope.PolicyRef},
	} {
		if guard.AuthorizeExecution(t.Context(), bad, intent) == nil {
			t.Fatalf("%s authorized", name)
		}
	}
	currentErr = ErrAccessReview
	if guard.AuthorizeExecution(t.Context(), scope, intent) == nil {
		t.Fatal("send authorized after owner/target check failed")
	}
	currentErr = nil
	if _, err := s.m.pg.ExecContext(t.Context(), `UPDATE tasks SET paused=true WHERE id=$1`, followup.ID); err != nil {
		t.Fatal(err)
	}
	if err := guard.CheckTaskQuiescent(t.Context(), followup.ID); err != nil {
		t.Fatal("paused follow-up not quiescent:", err)
	}
	if StartAccessReviewExecution(t.Context(), s.m.pg.DB, requestID, followup.ID, runRef, strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64), applied) == nil {
		t.Fatal("second execution for one selection accepted")
	}
	pendingRecovery := func() *AccessReviewRequest {
		t.Helper()
		list, err := InterruptedAccessReviews(t.Context(), s.m.pg.DB)
		if err != nil {
			t.Fatal(err)
		}
		for i := range list {
			if list[i].ID == requestID {
				return &list[i]
			}
		}
		return nil
	}
	if r := pendingRecovery(); r == nil || r.FollowupTaskID != followup.ID || r.FollowupExplorationID <= 0 || r.ExecutionRef != runRef {
		t.Fatalf("running follow-up not reported for recovery: %+v", r)
	}
	reportOK("running", "BOLA(객체 수준 권한 위반) · 세부 IDOR(직접 객체 참조) — 재현 검증이 실제로 비교한 종류", "검토 중 · 후속 실행 진행",
		fmt.Sprintf("후속 작업 #%d에서 새 실행으로 다시 확인", followup.ID), "소유자만 볼 수 있음 · 확인 ARTEX 2026-12-01T09:00:00Z")
	if FinishAccessReview(t.Context(), s.m.pg.DB, requestID, runRef, "completed", "", AccessReviewReasonConfirmed, testAccessResult("completed", AccessReviewReasonConfirmed)) == nil {
		t.Fatal("completion without a verdict accepted")
	}
	if _, err := s.m.pg.ExecContext(t.Context(), `INSERT INTO diagnostic_candidate_verification_events(request_id,step,process_state,verdict,reason,sources,sources_digest,rule_version,execution_ref) VALUES($1,3,'completed','unsupported','x','[]'::json,$2,'selected/e3-v1',$3)`,
		requestID, emptyAccessReviewSourcesDigest, runRef); err == nil {
		t.Fatal("unsupported verdict accepted")
	}
	if FinishAccessReview(t.Context(), s.m.pg.DB, requestID, "run-other", "completed", "confirmed", AccessReviewReasonConfirmed, testAccessResult("completed", AccessReviewReasonConfirmed)) == nil {
		t.Fatal("verdict for another execution accepted")
	}
	if err := FinishAccessReview(t.Context(), s.m.pg.DB, requestID, runRef, "completed", "confirmed", AccessReviewReasonConfirmed, testAccessResult("completed", AccessReviewReasonConfirmed)); err != nil {
		t.Fatal("bound verdict rejected:", err)
	}
	if _, err := s.m.pg.ExecContext(t.Context(), `UPDATE tasks SET paused=false WHERE id=$1`, followup.ID); err != nil {
		t.Fatal(err)
	}
	if guard.AuthorizeExecution(t.Context(), scope, intent) == nil {
		t.Fatal("send authorized after the review finished")
	}
	history := invoke(access, "")
	page = candidateVerificationPage{}
	if history.Code != 200 || json.Unmarshal(history.Body.Bytes(), &page) != nil || len(page.Verifications) != 1 ||
		page.Verifications[0].Latest.State != "completed" || page.Verifications[0].Latest.Verdict == nil || *page.Verifications[0].Latest.Verdict != "confirmed" ||
		page.AccessClass == nil || page.AccessClass.Class != report.AccessClassBOLA || !page.AccessClass.DirectObjectReference ||
		page.AccessClass.Source != report.AccessClassFromProgram || page.AccessClass.ReadDirection == nil ||
		*page.AccessClass.ReadDirection != (candidateAccessDirectionView{Direction: report.AccessReadDirectionObservation,
			OwnerAccountLabel: "tester-b", CrossAccountLabel: "tester-a"}) {
		t.Fatalf("completed review not shown: status=%d body=%s", history.Code, history.Body.String())
	}
	reportOK("completed", "확정 · 프로그램(E③)", "프로그램 확정 단계가 정책상 허용되지 않은 계정의 실제 접근을 확인함 (e3_confirmed)",
		"후보 1건 · 프로그램 확정 1건", "비교한 계정 방향",
		"원본 관찰 방향 · 소유 계정 tester-b(원본 요청 URL 값의 주인) · 교차 계정 tester-a(원본 요청 계정)")
	// 같은 발견은 원본 후보 항목 하나로만 센다: 프로그램 확정 1건, 최초 판정은 따로 남고, BOLA·IDOR를 두 번 세지 않는다.
	data, err := loadDiagnosticReport(t.Context(), s.m.pg, taskID, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := report.PrepareDiagnostic(data)
	if err != nil {
		t.Fatal(err)
	}
	var projected *report.DiagnosticEntry
	for i := range prepared.Entries {
		if prepared.Entries[i].ID == fmt.Sprintf("candidate-%d", access) {
			projected = &prepared.Entries[i]
		}
	}
	bola := report.DiagnosticAccessClass{Class: report.AccessClassBOLA, DirectObjectReference: true}.Label()
	bfla := report.DiagnosticAccessClass{Class: report.AccessClassBFLA}.Label()
	if projected == nil || projected.Outcome != "confirmed" || projected.Verification != report.AccessReviewVerification || projected.Severity != "미평가" ||
		projected.LatestVerification.InitialVerdict != "insufficient" || projected.LatestVerification.InitialReason != "selected_verification_required" ||
		projected.Access == nil || projected.Access.Source != report.AccessClassFromProgram || prepared.Confirmed != 1 ||
		len(prepared.AccessClassCounts) != 2 ||
		prepared.AccessClassCounts[0] != (report.DiagnosticAccessClassCount{Label: bfla, Total: 1}) ||
		prepared.AccessClassCounts[1] != (report.DiagnosticAccessClassCount{Label: bola, Total: 1, Confirmed: 1}) {
		t.Fatalf("follow-up verdict not projected once onto the original candidate: entry=%+v confirmed=%d counts=%+v", projected, prepared.Confirmed, prepared.AccessClassCounts)
	}
	// 후속 작업의 보고서는 원본 후보를 가리킨다(판정은 원본에서 센다).
	// 후속 작업은 제품 준비 서비스만 만들므로 원본 안내는 제품 보고서 결속이 있을 때만 찾는다.
	if plain, err := loadDiagnosticReport(t.Context(), s.m.pg, followup.ID, time.Now()); err != nil || plain.FollowupOf != nil {
		t.Fatalf("follow-up origin read outside the product report binding: %+v err=%v", plain.FollowupOf, err)
	}
	productCtx := context.WithValue(t.Context(), diagnosticProductContextKey{}, diagnosticProductBinding{taskID: strconv.FormatInt(followup.ID, 10), jobID: "job-followup"})
	followupData, err := loadDiagnosticReport(productCtx, s.m.pg, followup.ID, time.Now())
	if err != nil || followupData.FollowupOf == nil || followupData.FollowupOf.TaskID != taskID || followupData.FollowupOf.CandidateID != access {
		t.Fatalf("follow-up report does not point at its original candidate: %+v err=%v", followupData.FollowupOf, err)
	}
	if _, err := s.m.pg.ExecContext(t.Context(), `UPDATE diagnostic_candidate_access_review_executions SET access_class=NULL WHERE request_id=$1`, requestID); err == nil {
		t.Fatal("partial legacy execution row accepted by CHECK")
	}
	// 비교 방향(결정안 §1)은 객체 수준 적용 칸과 같이만 있다. 적용 칸만 비우고 방향을 남긴 행은 받지 않는다.
	if _, err := s.m.pg.ExecContext(t.Context(), `UPDATE diagnostic_candidate_access_review_executions SET
access_class=NULL,direct_object_reference=NULL,policy_choice=NULL,policy_read_only=NULL,policy_reused=NULL,
policy_origin=NULL,policy_stated_by=NULL,policy_stated_at=NULL WHERE request_id=$1`, requestID); err == nil {
		t.Fatal("read direction without applied classification accepted by CHECK")
	}
	// 적용 칸 도입 전의 실행 행은 NULL 그대로 읽는다. 완료 판정은 유지하고 분류 출처만 후보 표기로 되돌린다.
	if _, err := s.m.pg.ExecContext(t.Context(), `UPDATE diagnostic_candidate_access_review_executions SET
access_class=NULL,direct_object_reference=NULL,policy_choice=NULL,policy_read_only=NULL,policy_reused=NULL,
policy_origin=NULL,policy_stated_by=NULL,policy_stated_at=NULL,read_direction=NULL,owner_account_label=NULL,cross_account_label=NULL
WHERE request_id=$1`, requestID); err != nil {
		t.Fatal(err)
	}
	legacy := invoke(access, "")
	page = candidateVerificationPage{}
	if legacy.Code != 200 || json.Unmarshal(legacy.Body.Bytes(), &page) != nil || page.AccessClass == nil ||
		*page.AccessClass != (candidateAccessClassView{Class: report.AccessClassBOLA, DirectObjectReference: true, Source: report.AccessClassFromCandidate}) {
		t.Fatalf("legacy execution class: status=%d body=%s", legacy.Code, legacy.Body.String())
	}
	legacyReport, err := loadDiagnosticReport(t.Context(), s.m.pg, taskID, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	legacyPrepared, err := report.PrepareDiagnostic(legacyReport)
	if err != nil || legacyPrepared.Confirmed != 1 {
		t.Fatalf("legacy completed verdict lost: confirmed=%d err=%v", legacyPrepared.Confirmed, err)
	}
	var legacyEntry *report.DiagnosticEntry
	for i := range legacyPrepared.Entries {
		if legacyPrepared.Entries[i].ID == fmt.Sprintf("candidate-%d", access) {
			legacyEntry = &legacyPrepared.Entries[i]
		}
	}
	if legacyEntry == nil || legacyEntry.AccessReview == nil || legacyEntry.AccessReview.Recorded || legacyEntry.Outcome != "confirmed" {
		t.Fatalf("legacy execution classification or verdict: %+v", legacyEntry)
	}
	reportOK("legacy execution", "최초 후보 표기(미검증)", "적용 정책 기록 없음(이 칸이 생기기 전 실행)", "확정 · 프로그램(E③)")
	if r := pendingRecovery(); r != nil {
		t.Fatalf("finished review still reported as interrupted: %+v", r)
	}
}

func TestAccessReviewVerdictSummary(t *testing.T) {
	for in, want := range map[string][2]string{
		"confirmed":   {"confirmed", AccessReviewReasonConfirmed},
		"allowed":     {"negative", AccessReviewReasonAllowed},
		"suspected":   {"insufficient", AccessReviewReasonUndecidable},
		"undecidable": {"insufficient", AccessReviewReasonUndecidable},
		"":            {"insufficient", AccessReviewReasonUndecidable},
	} {
		if v, r := AccessReviewVerdict(in); v != want[0] || r != want[1] || !accessReviewCompletedReason(v, r) {
			t.Fatalf("%q -> %s/%s", in, v, r)
		}
	}
	if accessReviewCompletedReason("confirmed", AccessReviewReasonAllowed) || accessReviewCompletedReason("unsupported", AccessReviewReasonNotRun) {
		t.Fatal("mismatched verdict reason accepted")
	}
	// 접근 거부 관찰은 판단 불가 안에서만 남는다(취약점 없음이 아니다).
	if !accessReviewCompletedReason("insufficient", AccessReviewReasonAccessDenied) || accessReviewCompletedReason("negative", AccessReviewReasonAccessDenied) {
		t.Fatal("access-denied reason must stay insufficient")
	}
	// B 거부 뒤 신원 재확인 실패는 판단 불가 안의 비결정 완료다(#1103 리뷰 2026-12-05).
	for _, reason := range []string{AccessReviewReasonRecheckSessionExpired, AccessReviewReasonRecheckUnverified} {
		if !accessReviewCompletedReason("insufficient", reason) || accessReviewCompletedReason("confirmed", reason) ||
			accessReviewCompletedReason("negative", reason) {
			t.Fatalf("%s must stay insufficient", reason)
		}
	}
	for _, c := range []struct {
		labels []string
		want   bool
	}{
		{[]string{"idor", "", "주문"}, true},
		{[]string{"broken_access_control", "", ""}, true},
		// 기능 수준(BFLA)도 사용자 선택형 후속 검토(D1 읽기 전용 수직 비교)를 받는다.
		{[]string{"bfla", "", "관리자 기능"}, true},
		{[]string{"security_headers", "html_nosniff_missing", ""}, false},
	} {
		got := AccessReviewCandidate(db.DiagnosticCandidate{VulnClass: c.labels[0], VerificationClaim: c.labels[1], Name: c.labels[2]})
		if got != c.want {
			t.Fatalf("%v -> %v", c.labels, got)
		}
	}
}
