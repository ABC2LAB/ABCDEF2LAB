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
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e2runner"
	"github.com/Autumn-27/artex/oracle"
	"github.com/Autumn-27/artex/report"
	"github.com/Autumn-27/artex/transmit"
)

// 작업 16 회귀: 최초 회차는 E③를 돌리지 않으므로 표식 확정은 사용자가 고른 후속 검토(별도 task·별도 job)에만 있다. 그 확정이
// (1) 자동 이행점검 입력(candidate-N)으로 이어지고 (2) 원래 작업의 제품 지도에서 후속 회차 지도로 보이는지 본다.

type confirmedAccessReview struct {
	server                    *Server
	taskID, candidate         int64
	requestID, followupTaskID int64
	runRef, jobID, digest     string
	invoke                    func(candidate int64, body string) *httptest.ResponseRecorder
}

// seedAccessReview는 원래 작업의 IDOR 후보 하나를 e3/v1로 고르고, 후속 task 실행 결속을 남긴 뒤 completed·verdict로 끝낸다.
func seedAccessReview(t *testing.T, verdict string) confirmedAccessReview {
	t.Helper()
	s, finding, _ := trafficEvidenceServer(t)
	stored, err := s.m.pg.GetFinding(finding.FindingID)
	if err != nil || stored.TaskID == nil {
		t.Fatal(err)
	}
	taskID := *stored.TaskID
	if err := saveDiagnosisSelectedVerificationPolicy(t.Context(), s.m.pg.DB, taskID, passiveRunRef); err != nil {
		t.Fatal(err)
	}
	access := storeObjectAccessCandidate(t, s, taskID)
	rows, err := s.m.ResolveTask(fmt.Sprint(taskID)).Store.ListDiagnosticCandidates(taskID, passiveRunRef, 4)
	if err != nil || len(rows) != 1 {
		t.Fatalf("candidate read: count=%d err=%v", len(rows), err)
	}
	var envelope struct {
		Trusted e2runner.TrustedResult `json:"trusted"`
	}
	if err := json.Unmarshal([]byte(rows[0].Evidence), &envelope); err != nil {
		t.Fatal(err)
	}
	trusted := envelope.Trusted
	trusted.ProcessDrained, trusted.ProxyDrained, trusted.Execution.AuditComplete = true, true, true
	state := requestApprovalRunState{RunRef: passiveRunRef, Phase: "closed", Outcome: "completed", DrainComplete: true}
	if err := saveDiagnosisRunRecordGoal(t.Context(), s.m.pg.DB, taskID, state, nil, nil, nil, []e2runner.TrustedResult{trusted}); err != nil {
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
	out := confirmedAccessReview{server: s, taskID: taskID, candidate: access, invoke: invoke, digest: rows[0].EvidenceDigest}
	out.requestID = out.selectReview(t, "access-review-link-1")
	out.followupTaskID, out.jobID, out.runRef = out.startExecution(t, out.requestID)
	reason := AccessReviewReasonConfirmed
	if verdict != "confirmed" {
		reason = AccessReviewReasonUndecidable
	}
	if err := FinishAccessReview(t.Context(), s.m.pg.DB, out.requestID, out.runRef, "completed", verdict, reason, testAccessResult("completed", reason)); err != nil {
		t.Fatal("bound verdict rejected:", err)
	}
	return out
}

// startExecution은 그 선택 요청에 새 후속 task와 실행 결속(객체 수준·owner_only)을 남긴다(준비 서비스가 실행을 열 때의 모양).
func (c confirmedAccessReview) startExecution(t *testing.T, requestID int64) (followupTask int64, jobID, runRef string) {
	t.Helper()
	applied := AccessReviewApplied{Class: report.AccessClassBOLA, DirectObjectReference: true, PolicyChoice: "owner_only",
		PolicyOrigin: report.AccessPolicyOriginOperator, PolicyStatedBy: "ARTEX", PolicyStatedAt: time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC), ReadDirection: report.AccessReadDirectionDeclaration, OwnerAccountLabel: "tester-a", CrossAccountLabel: "tester-b"}
	return c.startExecutionApplied(t, requestID, applied)
}

// startExecutionApplied는 startExecution과 같되 실행 결속의 적용 분류·정책 요약을 받는다.
func (c confirmedAccessReview) startExecutionApplied(t *testing.T, requestID int64, applied AccessReviewApplied) (followupTask int64, jobID, runRef string) {
	t.Helper()
	created, err := c.server.m.CreateTask("synthetic access review followup", "synthetic", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if followupTask, err = strconv.ParseInt(created.ID, 10, 64); err != nil {
		t.Fatal(err)
	}
	if _, err := c.server.m.pg.ExecContext(t.Context(), `UPDATE tasks SET paused=true WHERE id=$1`, followupTask); err != nil {
		t.Fatal(err)
	}
	jobID = fmt.Sprintf("e3-review-%d-%s", requestID, c.digest[:16])
	runRef = "run-" + jobID
	scope := transmit.Scope{TaskRef: created.ID, RunRef: runRef, CaseRef: c.digest, PolicyRef: "policy-" + jobID}
	scopeRaw, _ := json.Marshal(scope)
	if err := StartAccessReviewExecution(t.Context(), c.server.m.pg.DB, requestID, followupTask, runRef, db.DiagnosticEvidenceDigest(string(scopeRaw)),
		productMapSource().SHA256, strings.Repeat("c", 64), applied); err != nil {
		t.Fatal("bound follow-up execution rejected:", err)
	}
	return followupTask, jobID, runRef
}

func (c confirmedAccessReview) selectReview(t *testing.T, key string) int64 {
	t.Helper()
	got := c.invoke(c.candidate, fmt.Sprintf(`{"request_id":"%s","evidence_digest":"%s","method":"e3/v1"}`, key, c.digest))
	var page candidateVerificationPage
	if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &page) != nil || len(page.Verifications) == 0 {
		t.Fatalf("selection: status=%d body=%s", got.Code, got.Body.String())
	}
	id, err := strconv.ParseInt(page.Verifications[0].ID, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// reviewReadVerdict는 객체 수준 후속 검토가 실제로 내는 읽기 기반 판정이다(합성 입력을 판정기에 넣은 출력). 확정은 모든 사실이
// 참인 경우, 판단 불가는 소유 확인만 모르는 경우다.
func reviewReadVerdict(t *testing.T, value oracle.VerdictValue) oracle.OracleVerdict {
	t.Helper()
	at := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	c := oracle.ReadCase{
		Policy: oracle.PolicyAssertion{ExpectedAccess: oracle.AccessDeny, Sharing: oracle.ResolvedNone, Delegation: oracle.ResolvedNone,
			HasRegisteredSource: true, HintMatchesCanonical: true, ValidFrom: at.Add(-time.Hour), ValidUntil: at.Add(time.Hour)},
		Subjects: oracle.ReadSubjects{Subjects: oracle.SubjectContext{OwnerStatus: oracle.SubjectVerified, EvaluatedStatus: oracle.SubjectVerified,
			OwnerRef: "subject-a", EvaluatedRef: "subject-b"}, OwnerMember: oracle.StateYes, CrossMember: oracle.StateYes, SessionBound: oracle.StateYes},
		Facts: oracle.ReadFacts{SameObject: oracle.StateYes, OwnerNormal: oracle.StateYes, Ownership: oracle.StateYes, CrossOpened: oracle.StateYes,
			CrossOwnerIsOwner: oracle.StateYes, OwnerDataMatch: oracle.StateYes, AnonymousDenied: oracle.StateYes, ReflectionExcluded: oracle.StateYes,
			TemplateExcluded: oracle.StateYes, ErrorExcluded: oracle.StateYes, AuditComplete: oracle.StateYes}}
	if value != oracle.Confirmed {
		c.Facts.Ownership = oracle.StateUnknown
	}
	judged := oracle.EvaluateRead(c, at)
	if judged.Value != value {
		t.Fatalf("합성 읽기 판정 %s, 기대 %s", judged.Value, value)
	}
	return judged
}

// recordReviewVerdict는 후속 task에 그 후속 job·run 결속의 제품 판정 하나를 저장한다(실제 확정 단계가 남기는 모양: 값·검사·사유는
// 판정기 출력 그대로).
func (c confirmedAccessReview) recordReviewVerdictKind(t *testing.T, kind string, value oracle.VerdictValue, candidateRefs []string) db.ProductVerdictResult {
	t.Helper()
	return c.recordReviewVerdictRoles(t, kind, value, candidateRefs, false)
}

// recordReviewVerdictRoles는 recordReviewVerdictKind와 같되 읽기 기반 비교가 역할을 바꿨는지(read_roles_swapped)를 받는다.
func (c confirmedAccessReview) recordReviewVerdictRoles(t *testing.T, kind string, value oracle.VerdictValue, candidateRefs []string, swapped bool) db.ProductVerdictResult {
	t.Helper()
	judged := reviewReadVerdict(t, value)
	v := db.ProductVerdict{TaskID: c.followupTaskID,
		Binding: db.ProductBinding{JobRef: c.jobID, RunRef: c.runRef, E2PolicyRef: "e2-policy-synthetic", GenerationRef: "generation-synthetic",
			InstanceRef: "instance-synthetic", Policy: db.ProductPolicySource{Ref: "declaration-" + c.jobID,
				DigestSHA256: productListDeclaration(), TargetApprovalRevision: "target-revision-1"}},
		Checkpoint:   &db.ProductCheckpoint{JournalID: "journal-synthetic", Sequence: 12, MAC: strings.Repeat("c", 64)},
		ResourceType: kind, ResourceRef: kind + ":" + strings.Repeat("b", 64), ModelTag: "synthetic-model",
		Value: judged.Value, PolicyCheck: judged.PolicyCheck, IdentityCheck: judged.IdentityCheck, DataCheck: judged.DataCheck,
		OracleReasons:  judged.ReasonCodes,
		ProductReasons: []string{}, CandidateRefs: candidateRefs,
		Evidence:   []db.ProductEvidence{{CallRef: "call-" + kind, AttemptID: "attempt-" + kind, Sequence: 1}},
		ObservedAt: time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC), ReadRolesSwapped: swapped}
	out, err := c.server.m.pg.RecordProductVerdict(t.Context(), v)
	if err != nil || !out.Created {
		t.Fatal("follow-up product verdict:", err)
	}
	return out
}

func TestFollowupAccessReviewVerdictResolvesConfirmedCandidatePostgres(t *testing.T) {
	c := seedAccessReview(t, "confirmed")
	pool := c.server.m.pg.DB
	resolve := func() (FollowupAccessReviewVerdict, error) {
		return ResolveFollowupAccessReviewVerdict(t.Context(), pool, c.taskID, c.candidate)
	}
	// 확정 사건만 있고 후속 task에 제품 판정이 없으면 잇지 않는다(보고서 상태 문자열만으로 실행 원본이 되지 않는다).
	if _, err := resolve(); !errors.Is(err, ErrFollowupProductVerdictUnavailable) {
		t.Fatalf("resolved without a product verdict: %v", err)
	}
	// 다른 후보를 가리키는 판정은 이 후보의 원본이 아니다.
	c.recordReviewVerdictKind(t, "document", oracle.Confirmed, []string{"candidate-" + strconv.FormatInt(c.candidate+1000, 10)})
	if _, err := resolve(); !errors.Is(err, ErrFollowupProductVerdictUnavailable) {
		t.Fatalf("resolved through another candidate's verdict: %v", err)
	}
	if _, err := ResolveFollowupAccessReviewVerdict(t.Context(), pool, c.followupTaskID, c.candidate); !errors.Is(err, ErrFollowupProductVerdictUnavailable) {
		t.Fatalf("follow-up task accepted as the source task: %v", err)
	}
	// 같은 회차·종류의 두 번째 판정은 저장이 거부하므로, 이 후보를 가리키는 확정은 다른 종류로 남긴다.
	got := c.recordReviewVerdictKind(t, "note", oracle.Confirmed, []string{"candidate-" + strconv.FormatInt(c.candidate, 10)})
	review, err := resolve()
	if err != nil || review != (FollowupAccessReviewVerdict{ReviewTask: c.followupTaskID, VerdictID: got.VerdictID, JobID: c.jobID}) {
		t.Fatalf("confirmed follow-up not resolved: %+v err=%v", review, err)
	}
	// 같은 SQL 함수를 이행점검 항목 추가 트리거가 쓴다.
	var fromSQL *int64
	if err := pool.QueryRowContext(t.Context(), `SELECT remediation_followup_access_review_verdict($1,$2)`, c.taskID, c.candidate).Scan(&fromSQL); err != nil ||
		fromSQL == nil || *fromSQL != got.VerdictID {
		t.Fatalf("SQL resolver: %v err=%v", fromSQL, err)
	}
	// 이행점검 항목 추가 트리거가 후보 항목을 받는다(원본 조치 기록·같은 digest).
	entry := "candidate-" + strconv.FormatInt(c.candidate, 10)
	digest := strings.Repeat("d", 64)
	var exploration, record int64
	if err := pool.QueryRowContext(t.Context(), `SELECT exploration_id FROM tasks WHERE id=$1`, c.taskID).Scan(&exploration); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRowContext(t.Context(), `INSERT INTO exploration_nodes(exploration_id,kind,state,origin,payload)
		VALUES($1,'fact','confirmed','diagnostic_remediation_v1',$2::jsonb) RETURNING id`, exploration,
		`{"diagnostic_remediation_v1":{"task_id":`+strconv.FormatInt(c.taskID, 10)+`,"entry_id":"`+entry+`","bundle":{"input_digest":"`+digest+`"}}}`).Scan(&record); err != nil {
		t.Fatal(err)
	}
	addItem := func(key string) error {
		t.Helper()
		var request int64
		if err := pool.QueryRowContext(t.Context(), `INSERT INTO remediation_followup_execution_requests(source_task,requester,request_key)
			VALUES($1,'ARTEX',$2) RETURNING id`, c.taskID, key).Scan(&request); err != nil {
			t.Fatal(err)
		}
		_, err := pool.ExecContext(t.Context(), `INSERT INTO remediation_followup_execution_items(request_id,position,record_id,entry_id,original_digest)
			VALUES($1,1,$2,$3,$4)`, request, record, entry, digest)
		return err
	}
	if err := addItem("followup-candidate-1"); err != nil {
		t.Fatal("follow-up confirmed candidate entry rejected by the item trigger:", err)
	}
	// 그 후보를 다시 골라도 대상을 다시 보기 전(대기)에는 현재 판정 근거가 그대로다(팀 결정 2026-12-02, 보고서 투영과 같음).
	retry := c.selectReview(t, "access-review-link-2")
	if review, err := resolve(); err != nil || review.VerdictID != got.VerdictID {
		t.Fatalf("pending re-selection dropped the confirmed source: %+v err=%v", review, err)
	}
	if err := addItem("followup-candidate-2"); err != nil {
		t.Fatal("confirmed candidate entry rejected while a re-selection is pending:", err)
	}
	// 재시도가 대상을 실제로 다시 보고(접근 거부) 끝나면 그 시도가 현재 판정이라 더는 확정 원본이 아니다.
	_, _, retryRun := c.startExecution(t, retry)
	if err := FinishAccessReview(t.Context(), pool, retry, retryRun, "completed", "insufficient", AccessReviewReasonAccessDenied, testAccessResult("completed", AccessReviewReasonAccessDenied)); err != nil {
		t.Fatal(err)
	}
	if _, err := resolve(); !errors.Is(err, ErrFollowupProductVerdictUnavailable) {
		t.Fatalf("superseded follow-up still resolved: %v", err)
	}
	if err := addItem("followup-candidate-3"); err == nil {
		t.Fatal("superseded candidate entry accepted by the item trigger")
	}
}

func TestFollowupAccessReviewVerdictRejectsNonConfirmedPostgres(t *testing.T) {
	c := seedAccessReview(t, "insufficient")
	ref := "candidate-" + strconv.FormatInt(c.candidate, 10)
	c.recordReviewVerdictKind(t, "document", oracle.Undecidable, []string{ref})
	if _, err := ResolveFollowupAccessReviewVerdict(t.Context(), c.server.m.pg.DB, c.taskID, c.candidate); !errors.Is(err, ErrFollowupProductVerdictUnavailable) {
		t.Fatalf("undecidable follow-up resolved as a remediation source: %v", err)
	}
	// 지도에는 확정이 아니어도 끝까지 마친 후속 회차가 보인다(판정 불가도 근거다).
	endpoint := &verdictDetailTestEndpoint{source: productMapSource(), confirmation: productMapCompleted()}
	out, status, _ := readProductAccessMapFollowups(t.Context(), c.server.m.pg.DB, c.taskID, func(job string) productVerdictContextReader {
		return productPolicySourceReader{endpoint: endpoint, principal: "ARTEX", jobID: job}
	})
	if status != http.StatusOK || len(out.Followups) != 1 || out.Followups[0].Map == nil {
		t.Fatalf("follow-up map: %d %+v", status, out)
	}
	if cell := findProductMapCell(t, *out.Followups[0].Map, "tester-b", "document"); cell.State != "unknown" || cell.VerdictID == nil {
		t.Fatalf("undecidable cell: %+v", cell)
	}
}

func TestProductAccessMapFollowupsPostgres(t *testing.T) {
	c := seedAccessReview(t, "confirmed")
	ref := "candidate-" + strconv.FormatInt(c.candidate, 10)
	got := c.recordReviewVerdictKind(t, "document", oracle.Confirmed, []string{ref})
	endpoint := &verdictDetailTestEndpoint{source: productMapSource(), confirmation: productMapCompleted()}
	read := func() (productAccessMapFollowupsEnvelope, int) {
		out, status, _ := readProductAccessMapFollowups(t.Context(), c.server.m.pg.DB, c.taskID, func(job string) productVerdictContextReader {
			return productPolicySourceReader{endpoint: endpoint, principal: "ARTEX", jobID: job}
		})
		return out, status
	}
	out, status := read()
	if status != http.StatusOK || out.Format != productAccessMapFollowupsFormat || out.TaskID != strconv.FormatInt(c.taskID, 10) || out.Truncated ||
		len(out.Followups) != 1 {
		t.Fatalf("followups: %d %+v", status, out)
	}
	f := out.Followups[0]
	if f.CandidateRef != ref || f.FollowupTaskID != strconv.FormatInt(c.followupTaskID, 10) || f.Map == nil || f.Error != nil ||
		f.Map.TaskID != f.FollowupTaskID {
		t.Fatalf("follow-up item: %+v", f)
	}
	cell := findProductMapCell(t, *f.Map, "tester-b", "document")
	if cell.State != "confirmed" || cell.VerdictID == nil || *cell.VerdictID != strconv.FormatInt(got.VerdictID, 10) {
		t.Fatalf("confirmed follow-up cell: %+v", cell)
	}
	// 정책 원본은 후속 job으로 묻는다(원래 job이 아니다). 후속 job 소유는 준비 서비스가 다시 확인한다.
	if len(endpoint.calls) != 1 || endpoint.calls[0].Product == nil || endpoint.calls[0].Product.JobID != c.jobID {
		t.Fatalf("policy source request: %+v", endpoint.calls)
	}
	// 후속 회차 하나의 정책 원본을 못 읽으면 그 항목만 오류다.
	endpoint.source, endpoint.confirmation, endpoint.reason = nil, nil, "not_found"
	out, status = read()
	if status != http.StatusOK || len(out.Followups) != 1 || out.Followups[0].Map != nil || out.Followups[0].Error == nil ||
		*out.Followups[0].Error != productAccessMapUnavailable {
		t.Fatalf("unreadable follow-up: %d %+v", status, out)
	}
	// 새 선택이 열려(실행 결속 전) 최신 요청이 끝나지 않았어도 지도는 마지막으로 끝까지 마친 후속 회차를 보인다.
	c.selectReview(t, "access-review-link-2")
	endpoint.source, endpoint.confirmation, endpoint.reason = productMapSource(), productMapCompleted(), ""
	if out, status = read(); status != http.StatusOK || len(out.Followups) != 1 || out.Followups[0].Map == nil {
		t.Fatalf("pending reselection hid the completed follow-up map: %d %+v", status, out)
	}
	// 원래 작업 자체에는 후속 회차가 아닌 다른 작업이 없다: 후속 task로 물으면 빈 목록이다.
	empty, status, _ := readProductAccessMapFollowups(t.Context(), c.server.m.pg.DB, c.followupTaskID, func(job string) productVerdictContextReader {
		return productPolicySourceReader{endpoint: endpoint, principal: "ARTEX", jobID: job}
	})
	if status != http.StatusOK || len(empty.Followups) != 0 {
		t.Fatalf("follow-up task listed follow-ups: %+v", empty)
	}
	// 실행 기록과 동결 선언의 digest가 어긋나면 같은 라벨 짝이어도 주체 방향을 투영하지 않는다.
	if _, err := c.server.m.pg.ExecContext(t.Context(), `UPDATE diagnostic_candidate_access_review_executions SET declaration_digest=$1
		WHERE request_id=$2`, strings.Repeat("b", 64), c.requestID); err != nil {
		t.Fatal(err)
	}
	brokenDigest, status := read()
	if status != http.StatusOK || len(brokenDigest.Followups) != 1 || brokenDigest.Followups[0].Map != nil ||
		brokenDigest.Followups[0].Error == nil || *brokenDigest.Followups[0].Error != productAccessMapIntegrityFailed {
		t.Fatalf("bad declaration digest must be an item error: %d %+v", status, brokenDigest)
	}
	if _, err := c.server.m.pg.ExecContext(t.Context(), `UPDATE diagnostic_candidate_access_review_executions SET declaration_digest=$1
		WHERE request_id=$2`, productMapSource().SHA256, c.requestID); err != nil {
		t.Fatal(err)
	}
	// 실행 참조가 깨진 한 회차는 목록 전체를 막지 않고 그 항목의 진위 오류로 남긴다.
	if _, err := c.server.m.pg.ExecContext(t.Context(), `UPDATE diagnostic_candidate_access_review_executions SET run_ref='run-invalid'
		WHERE request_id=$1`, c.requestID); err != nil {
		t.Fatal(err)
	}
	broken, status := read()
	if status != http.StatusOK || len(broken.Followups) != 1 || broken.Followups[0].Map != nil ||
		broken.Followups[0].Error == nil || *broken.Followups[0].Error != productAccessMapIntegrityFailed {
		t.Fatalf("bad run ref must be an item error: %d %+v", status, broken)
	}
}

func TestProductAccessMapFollowupsRoute(t *testing.T) {
	c := seedAccessReview(t, "confirmed")
	c.recordReviewVerdictKind(t, "document", oracle.Confirmed, []string{"candidate-" + strconv.FormatInt(c.candidate, 10)})
	taskRef := strconv.FormatInt(c.taskID, 10)
	for name, tc := range map[string]struct {
		job    *diagnosisprep.Job
		status int
		calls  int
	}{
		"ok":        {job: &diagnosisprep.Job{ID: "job-original", TaskID: taskRef}, status: 200, calls: 1},
		"not_owned": {status: 403},
	} {
		t.Run(name, func(t *testing.T) {
			endpoint := &verdictDetailTestEndpoint{source: productMapSource(), confirmation: productMapCompleted()}
			bridge := &diagnosisManagementBridge{
				authenticate:      func(*http.Request) (string, error) { return "ARTEX", nil },
				readPool:          c.server.m.pg.DB,
				candidateJob:      func(_ context.Context, _, _ string) (*diagnosisprep.Job, error) { return tc.job, nil },
				candidateEndpoint: endpoint,
			}
			w := httptest.NewRecorder()
			bridge.serveProductAccessMap(w, httptest.NewRequest(http.MethodGet, "/api/tasks/"+taskRef+"/product-access-map/followups", nil))
			if w.Code != tc.status || w.Header().Get("Cache-Control") != "no-store" || len(endpoint.calls) != tc.calls {
				t.Fatalf("상태 %d·IPC %d: %s", w.Code, len(endpoint.calls), w.Body.String())
			}
			if tc.status == http.StatusOK {
				var body productAccessMapFollowupsEnvelope
				if json.Unmarshal(w.Body.Bytes(), &body) != nil || len(body.Followups) != 1 || body.Followups[0].Map == nil {
					t.Fatalf("응답: %s", w.Body.String())
				}
			}
		})
	}
}
