//go:build linux

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/claimverify"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/report"
)

// sessionAPIEndpoint는 관리 API가 부르는 준비 서비스 합성본이다. 실행 역할 작업(세션 단계·라운드 실행·취소)은 받은 것만 적고
// 대상·모델에 아무것도 보내지 않는다. 취소는 실행 역할처럼 저장을 닫는 hook을 부른다.
type sessionAPIEndpoint struct {
	mu       sync.Mutex
	task     string
	job      diagnosisprep.Job
	target   diagnosisprep.ProductTarget
	ops      []string
	onCancel func(requestID int64) string
}

func (e *sessionAPIEndpoint) Call(_ context.Context, r diagnosisprep.Request) (diagnosisprep.Response, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := diagnosisprep.Response{Version: r.Version, RequestID: r.RequestID}
	switch {
	case r.Command == diagnosisprep.AuthorizeTask:
		ok := r.TaskID == e.task
		out.Authorized = &ok
		if ok {
			job := e.job
			job.TaskID = r.TaskID
			out.Job = &job
		}
	case r.Command == diagnosisprep.ProductControl && r.Principal == "ARTEX" && r.Product != nil && r.Product.Operation == "target" && r.Product.TargetID == e.target.ID:
		target := e.target
		out.Product = &diagnosisprep.ProductResponse{Target: &target}
	case r.Command == diagnosisprep.ProductControl && r.Principal == "ARTEX" && r.Product != nil &&
		(r.Product.Operation == "candidate_session_step" || r.Product.Operation == "candidate_session_execute" ||
			r.Product.Operation == "candidate_session_cancel" || r.Product.Operation == "candidate_analyze"):
		e.ops = append(e.ops, r.Product.Operation+":"+r.Product.JobID+":"+r.Product.CommandKey)
		reason := "scheduled"
		if r.Product.Operation == "candidate_session_cancel" {
			id, _ := strconv.ParseInt(r.Product.JobID, 10, 64)
			reason = "cancelled"
			if e.onCancel != nil {
				reason = e.onCancel(id)
			}
		}
		out.Product = &diagnosisprep.ProductResponse{Reason: reason}
	default:
		return out, diagnosisprep.ErrProtocol
	}
	return out, nil
}

func (e *sessionAPIEndpoint) take() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := e.ops
	e.ops = nil
	return out
}

func (e *sessionAPIEndpoint) setTarget(target diagnosisprep.ProductTarget) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.target = target
}

// 범용 검증 세션 관리 API를 실제 저장 경계(트리거 포함)로 지난다: 켜기 설정, 요청 생성과 단계 예약, 검토 단계의 범위 밖 행동 빼기,
// 라운드 계획(digest 결속·재호출 같음), 승인·거절(되풀이 같음·덮어쓰기 거부), 운영자 답·재검토, 취소(송신 전 API, 승인 뒤 실행 역할),
// 이력 조회·보고서 최소 표시, llm/v1 경로 불변. 어느 처리도 대상 송신이나 모델 호출을 직접 하지 않는다.
func TestCandidateSessionAPIPostgres(t *testing.T) {
	s, finding, _ := trafficEvidenceServer(t)
	pool := s.m.pg.DB
	taskID, candidate := sealedOriginalCandidate(t, s, finding, "")
	now := time.Now().UTC()
	input, roundScope, target := roundPlanScope(now)
	// 저장된 원본 작업의 범위에 라운드 시험 대상(경로·메서드·만료)만 바꿔 끼운다(llm/v1 결정 시험과 같은 방식).
	base, _, _ := reportFixtureService(t, taskID)
	proof, err := base.Call(t.Context(), diagnosisprep.Request{Version: diagnosisprep.Version, RequestID: "synthetic", Command: diagnosisprep.AuthorizeTask,
		Principal: "ARTEX", TaskID: fmt.Sprint(taskID)})
	if err != nil || proof.Job == nil || proof.Job.Scope == nil {
		t.Fatal("original job unavailable", err)
	}
	job := *proof.Job
	scope := *job.Scope
	scope.TargetRef, scope.Origin, scope.PathPrefixes, scope.Methods, scope.ExpiresAt = roundScope.TargetRef, roundScope.Origin,
		roundScope.PathPrefixes, roundScope.Methods, roundScope.ExpiresAt
	job.Scope, job.Input.TargetURL = &scope, input.TargetURL
	endpoint := &sessionAPIEndpoint{task: fmt.Sprint(taskID), target: target, job: job}
	endpoint.onCancel = func(id int64) string {
		if err := EndCandidateSession(context.Background(), pool, id, 0, "cancelled", "candidate_session_cancelled"); err != nil {
			t.Errorf("runtime cancel: %v", err)
		}
		return "cancelled"
	}
	flag := "1"
	previous := candidateSessionLookupEnv
	candidateSessionLookupEnv = func(key string) (string, bool) {
		if key == CandidateSessionEnableEnv {
			return flag, true
		}
		return previous(key)
	}
	t.Cleanup(func() { candidateSessionLookupEnv = previous })

	principal := "ARTEX"
	auth := func(*http.Request) (string, error) { return principal, nil }
	path := fmt.Sprintf("/api/product/tasks/%d/candidates/%d/verifications", taskID, candidate.ID)
	invoke := func(method, uri, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, uri, strings.NewReader(body))
		if method == http.MethodPost {
			r.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		// 제품 경로 분기(product_http.go)와 같은 순서다.
		if candidateSessionDispatch(w, r, pool, auth, endpoint) {
			return w
		}
		switch {
		case strings.HasSuffix(uri, "/plan"):
			candidateVerificationLLMPlanHTTP(w, r, pool, auth, endpoint)
		case strings.HasSuffix(uri, "/decision"):
			candidateVerificationDecisionHTTP(w, r, pool, auth, endpoint)
		case strings.HasSuffix(uri, "/answers"):
			candidateVerificationAnswerHTTP(w, r, pool, auth, endpoint)
		case strings.HasSuffix(uri, "/cancel"):
			candidateVerificationCancelHTTP(w, r, pool, auth, endpoint)
		default:
			candidateVerificationHTTP(w, r, pool, auth, endpoint)
		}
		return w
	}
	decode := func(w *httptest.ResponseRecorder, v any) {
		t.Helper()
		if err := json.Unmarshal(w.Body.Bytes(), v); err != nil {
			t.Fatalf("response %d not JSON: %s", w.Code, w.Body.String())
		}
	}
	errorCode := func(w *httptest.ResponseRecorder) string {
		var body struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		return body.Error
	}
	expect := func(w *httptest.ResponseRecorder, status int, code string) {
		t.Helper()
		if w.Code != status || code != "" && errorCode(w) != code {
			t.Fatalf("want %d %s, got %d %s", status, code, w.Code, w.Body.String())
		}
	}
	create := func(key string) candidateVerificationAttempt {
		t.Helper()
		w := invoke(http.MethodPost, path, fmt.Sprintf(`{"request_id":%q,"evidence_digest":%q,"method":"llm/v2"}`, key, candidate.EvidenceDigest))
		var page candidateVerificationPage
		decode(w, &page)
		if w.Code != 200 || len(page.Verifications) == 0 || page.Verifications[0].RequestKey != key || page.Verifications[0].Session == nil ||
			page.Verifications[0].Latest.State != "requested" {
			t.Fatalf("create %s: %d %s", key, w.Code, w.Body.String())
		}
		id := page.Verifications[0].ID
		if ops := endpoint.take(); len(ops) != 1 || ops[0] != "candidate_session_step:"+id+":"+candidate.EvidenceDigest {
			t.Fatalf("session step not scheduled: %v", ops)
		}
		// 실행 역할의 예산 원장 예약(ReserveCandidateBudget)을 대신한다.
		if _, err := pool.ExecContext(t.Context(), `INSERT INTO diagnostic_candidate_budget_reservations
(request_id,task_id,evidence_digest,delegation_ref,installation_digest,requests,model_requests,input_tokens,output_tokens,cost_usd_micros,duration_seconds)
VALUES($1,$2,$3,'delegation-session-api-test',$4,9,6,1000000,1000000,0,900)`, id, taskID, candidate.EvidenceDigest, candidate.EvidenceDigest); err != nil {
			t.Fatal(err)
		}
		return page.Verifications[0]
	}
	sessionOf := func(id string) candidateVerificationAttempt {
		t.Helper()
		w := invoke(http.MethodGet, path, "")
		var page candidateVerificationPage
		decode(w, &page)
		if w.Code != 200 {
			t.Fatalf("history: %d %s", w.Code, w.Body.String())
		}
		for _, item := range page.Verifications {
			if item.ID == id {
				if item.Session == nil {
					t.Fatalf("session summary missing: %+v", item)
				}
				return item
			}
		}
		t.Fatalf("session %s missing from history", id)
		return candidateVerificationAttempt{}
	}

	gather := claimverify.RoundProposal{Version: claimverify.ProposalVersion, CandidateID: candidate.ID, Decision: claimverify.DecisionGather,
		Reason: "need an independent read", Hypothesis: sessionHypothesis(),
		Actions: []claimverify.ProposedAction{{Purpose: "outside", Method: "GET", Path: "/admin", Facts: []string{"trace"}},
			{Purpose: "repeat original", Method: "GET", Path: "/documents", Facts: []string{"trace"}}}}
	question := "Is a stack trace on this endpoint intended?"
	asking := sessionHypothesis()
	asking.Questions = []string{question}
	ask := claimverify.RoundProposal{Version: claimverify.ProposalVersion, CandidateID: candidate.ID, Decision: claimverify.DecisionAsk,
		Reason: "business rule unknown", Hypothesis: asking}
	conclude := claimverify.RoundProposal{Version: claimverify.ProposalVersion, CandidateID: candidate.ID, Decision: claimverify.DecisionConclude,
		Reason: "answer alone does not decide", Conclusion: &claimverify.Conclusion{Verdict: claimverify.VerdictInsufficient,
			Reason: "no new observation", Sources: []claimverify.Ref{}}}
	model := newSessionModelFixture(t, s, gather, ask, conclude, gather, gather)
	runStep := func(id string) {
		t.Helper()
		requestID, _ := strconv.ParseInt(id, 10, 64)
		step, err := BeginCandidateSessionStep(t.Context(), pool, requestID)
		if err != nil {
			t.Fatal(err)
		}
		_, out, usage := model.call(t, s, step)
		if err := CompleteCandidateSessionStep(t.Context(), pool, step, out, model.profileID, usage); err != nil {
			t.Fatal(err)
		}
	}

	// 켜기 설정: 꺼짐이면 새 요청 409, 정해지지 않은 값이면 503(조용히 켜거나 끄지 않음).
	body := fmt.Sprintf(`{"request_id":"session-api-a","evidence_digest":%q,"method":"llm/v2"}`, candidate.EvidenceDigest)
	flag = ""
	expect(invoke(http.MethodPost, path, body), 409, "candidate_session_disabled")
	flag = "yes"
	expect(invoke(http.MethodPost, path, body), 503, "candidate_session_config_invalid")
	flag = "1"
	if n := len(endpoint.take()); n != 0 {
		t.Fatalf("disabled create scheduled work: %d", n)
	}

	// A: 검토 → 계획 → 승인 → 승인 뒤 취소(실행 역할).
	a := create("session-api-a")
	// 이력은 요청자별로 거르지 않는다. 다른 요청자가 같은 키로 나중에 만든
	// llm/v1 시도가 앞에 와도 llm/v2 재요청은 자기 세션 ID만 예약해야 한다.
	var foreignID int64
	if err := pool.QueryRowContext(t.Context(), `INSERT INTO diagnostic_candidate_verification_requests
(task_id,candidate_id,original_run_ref,original_evidence_version,original_evidence_digest,requester,request_key,method)
VALUES($1,$2,$3,$4,$5,'OTHER','session-api-a','llm/v1') RETURNING id`,
		taskID, candidate.ID, candidate.RunRef, candidate.EvidenceVersion, candidate.EvidenceDigest).Scan(&foreignID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.ExecContext(t.Context(), `INSERT INTO diagnostic_candidate_verification_events
(request_id,step,process_state,reason,sources,sources_digest,rule_version)
VALUES($1,1,'requested','selected_by_user','[]','4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945','selected/llm-v1')`, foreignID); err != nil {
		t.Fatal(err)
	}
	expect(invoke(http.MethodPost, path, body), 200, "")
	if ops := endpoint.take(); len(ops) != 1 || ops[0] != "candidate_session_step:"+a.ID+":"+candidate.EvidenceDigest {
		t.Fatalf("same key with another method scheduled the wrong attempt: %v", ops)
	}
	if _, err := pool.ExecContext(t.Context(), `DELETE FROM diagnostic_candidate_verification_requests WHERE id=$1`, foreignID); err != nil {
		t.Fatal(err)
	}
	expect(invoke(http.MethodPost, path, fmt.Sprintf(`{"request_id":"session-api-other","evidence_digest":%q,"method":"llm/v2"}`, candidate.EvidenceDigest)),
		409, "verification_already_pending")
	_ = endpoint.take()
	runStep(a.ID)
	summary := sessionOf(a.ID).Session
	if summary.Next != claimverify.NextPlanRound || summary.ReviewDigest == "" || len(summary.Dropped) != 1 || summary.Dropped[0].Index != 0 ||
		summary.Dropped[0].Reason != ReasonActionOutsideScope || summary.Usage.ModelCalls != 1 || summary.Budget == nil || summary.PendingPlan != nil {
		t.Fatalf("reviewed session summary: %+v", summary)
	}
	sessionPath := path + "/" + a.ID
	expect(invoke(http.MethodPost, sessionPath+"/plan", fmt.Sprintf(`{"review_digest":%q}`, strings.Repeat("0", 64))), 409, "analysis_changed")
	expect(invoke(http.MethodPost, sessionPath+"/plan", `{"review_digest":"short"}`), 400, "invalid_verification_request")
	flag = "0"
	expect(invoke(http.MethodPost, sessionPath+"/plan", fmt.Sprintf(`{"review_digest":%q}`, summary.ReviewDigest)), 409, "candidate_session_disabled")
	flag = "1"
	planned := invoke(http.MethodPost, sessionPath+"/plan", fmt.Sprintf(`{"review_digest":%q}`, summary.ReviewDigest))
	var plan struct {
		State  string             `json:"process_state"`
		Round  int                `json:"round"`
		Plan   CandidateRoundPlan `json:"plan"`
		Digest string             `json:"plan_digest"`
	}
	decode(planned, &plan)
	if planned.Code != 200 || plan.State != "awaiting_approval" || plan.Round != 1 || len(plan.Plan.Actions) != 1 || plan.Plan.Actions[0].ExactPath != "/documents" ||
		plan.Plan.Actions[0].Role != claimverify.RoleReproduction || plan.Plan.ReviewDigest != summary.ReviewDigest {
		t.Fatalf("plan: %d %s", planned.Code, planned.Body.String())
	}
	again := invoke(http.MethodPost, sessionPath+"/plan", fmt.Sprintf(`{"review_digest":%q}`, summary.ReviewDigest))
	if again.Code != 200 || !strings.Contains(again.Body.String(), plan.Digest) {
		t.Fatalf("repeated plan: %d %s", again.Code, again.Body.String())
	}
	if got := sessionOf(a.ID).Session; got.PendingPlan == nil || got.PendingPlanDigest != plan.Digest {
		t.Fatalf("pending plan not shown: %+v", got)
	}
	// 요청자가 아닌 사용자는 같은 작업 권한이 있어도 세션을 움직이지 못한다.
	principal = "intruder"
	expect(invoke(http.MethodPost, sessionPath+"/decision", fmt.Sprintf(`{"plan_digest":%q,"decision":"approved"}`, plan.Digest)), 403, "verification_scope_denied")
	principal = "ARTEX"
	expect(invoke(http.MethodPost, sessionPath+"/decision", fmt.Sprintf(`{"plan_digest":%q,"decision":"approved"}`, strings.Repeat("0", 64))), 409, "verification_plan_changed")
	expect(invoke(http.MethodPost, sessionPath+"/decision", fmt.Sprintf(`{"plan_digest":%q,"decision":"maybe"}`, plan.Digest)), 400, "invalid_verification_request")
	revoked := target
	revoked.State = "revoked"
	endpoint.setTarget(revoked)
	expect(invoke(http.MethodPost, sessionPath+"/decision", fmt.Sprintf(`{"plan_digest":%q,"decision":"approved"}`, plan.Digest)), 409, "verification_plan_expired")
	endpoint.setTarget(target)
	if ops := endpoint.take(); len(ops) != 0 {
		t.Fatalf("refused decisions scheduled work: %v", ops)
	}
	// 승인 대기 중 설정을 끄면 결정도 실행 예약도 남기지 않는다.
	flag = "0"
	expect(invoke(http.MethodPost, sessionPath+"/decision", fmt.Sprintf(`{"plan_digest":%q,"decision":"approved"}`, plan.Digest)),
		409, "candidate_session_disabled")
	var decisionRows int
	if err := pool.QueryRowContext(t.Context(), `SELECT count(*) FROM diagnostic_candidate_verification_round_decisions
		WHERE request_id=$1 AND round=$2`, a.ID, plan.Round).Scan(&decisionRows); err != nil || decisionRows != 0 {
		t.Fatalf("disabled approval wrote a decision: %d %v", decisionRows, err)
	}
	if ops := endpoint.take(); len(ops) != 0 {
		t.Fatalf("disabled approval scheduled work: %v", ops)
	}
	if got := sessionOf(a.ID).Latest.State; got != "awaiting_approval" {
		t.Fatalf("disabled approval changed session state: %s", got)
	}
	flag = "1"
	approved := invoke(http.MethodPost, sessionPath+"/decision", fmt.Sprintf(`{"plan_digest":%q,"decision":"approved"}`, plan.Digest))
	if approved.Code != 200 || !strings.Contains(approved.Body.String(), `"execution_start":"scheduled"`) {
		t.Fatalf("approve: %d %s", approved.Code, approved.Body.String())
	}
	if ops := endpoint.take(); len(ops) != 1 || ops[0] != "candidate_session_execute:"+a.ID+":"+plan.Digest {
		t.Fatalf("execution not scheduled for the plan digest: %v", ops)
	}
	// 이미 승인된 계획의 같은 결정 재시도는 설정을 끈 뒤에도 같은 실행 키로 복구된다.
	flag = "0"
	if repeat := invoke(http.MethodPost, sessionPath+"/decision", fmt.Sprintf(`{"plan_digest":%q,"decision":"approved"}`, plan.Digest)); repeat.Code != 200 {
		t.Fatalf("idempotent approval: %d %s", repeat.Code, repeat.Body.String())
	}
	if ops := endpoint.take(); len(ops) != 1 || ops[0] != "candidate_session_execute:"+a.ID+":"+plan.Digest {
		t.Fatalf("approved retry changed execution key: %v", ops)
	}
	flag = "1"
	expect(invoke(http.MethodPost, sessionPath+"/decision", fmt.Sprintf(`{"plan_digest":%q,"decision":"rejected"}`, plan.Digest)), 409, "verification_already_decided")
	if got := sessionOf(a.ID); got.Latest.State != "approved" || got.Latest.ApprovalRef == "" {
		t.Fatalf("approved history: %+v", got.Latest)
	}
	var sent int
	if err := pool.QueryRowContext(t.Context(), `SELECT count(*) FROM diagnostic_candidate_verification_round_executions WHERE request_id=$1`, a.ID).Scan(&sent); err != nil || sent != 0 {
		t.Fatalf("approval executed a round itself: %d %v", sent, err)
	}
	cancelled := invoke(http.MethodPost, sessionPath+"/cancel", `{}`)
	if cancelled.Code != 200 || !strings.Contains(cancelled.Body.String(), `"process_state":"cancelled"`) {
		t.Fatalf("cancel after approval: %d %s", cancelled.Code, cancelled.Body.String())
	}
	if ops := endpoint.take(); len(ops) != 1 || ops[0] != "candidate_session_cancel:"+a.ID+":"+candidate.EvidenceDigest {
		t.Fatalf("approved cancel did not go to the runtime: %v", ops)
	}

	// B: 운영자 질문 → 답 → 재검토 → 결론. 보고서는 세션 결론을 모델 권고로 싣는다.
	b := create("session-api-b")
	runStep(b.ID)
	summary = sessionOf(b.ID).Session
	if summary.Next != claimverify.NextAwaitOperator || len(summary.Questions) != 1 || summary.Questions[0] != question {
		t.Fatalf("ask summary: %+v", summary)
	}
	bPath := path + "/" + b.ID
	expect(invoke(http.MethodPost, bPath+"/plan", fmt.Sprintf(`{"review_digest":%q}`, summary.ReviewDigest)), 409, "analysis_not_ready")
	expect(invoke(http.MethodPost, bPath+"/reassess", fmt.Sprintf(`{"review_digest":%q}`, summary.ReviewDigest)), 409, "business_answer_required")
	answer := func(index int, text string) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(map[string]any{"review_digest": summary.ReviewDigest, "question_index": index, "answer": text})
		return invoke(http.MethodPost, bPath+"/answers", string(raw))
	}
	expect(answer(2, "no such question"), 409, "analysis_changed")
	expect(answer(1, "   "), 400, "invalid_verification_request")
	if w := answer(1, "No, it must never be shown."); w.Code != 200 {
		t.Fatalf("answer: %d %s", w.Code, w.Body.String())
	}
	if w := answer(1, "No, it must never be shown."); w.Code != 200 {
		t.Fatalf("repeated answer: %d %s", w.Code, w.Body.String())
	}
	expect(answer(1, "Actually yes."), 409, "business_answer_conflict")
	if ops := endpoint.take(); len(ops) != 0 {
		t.Fatalf("answer scheduled work: %v", ops)
	}
	flag = "0"
	expect(invoke(http.MethodPost, bPath+"/reassess", fmt.Sprintf(`{"review_digest":%q}`, summary.ReviewDigest)), 409, "candidate_session_disabled")
	flag = "1"
	reassessed := invoke(http.MethodPost, bPath+"/reassess", fmt.Sprintf(`{"review_digest":%q}`, summary.ReviewDigest))
	if reassessed.Code != 200 || !strings.Contains(reassessed.Body.String(), `"review_start":"scheduled"`) {
		t.Fatalf("reassess: %d %s", reassessed.Code, reassessed.Body.String())
	}
	if ops := endpoint.take(); len(ops) != 1 || ops[0] != "candidate_session_step:"+b.ID+":"+candidate.EvidenceDigest {
		t.Fatalf("reassess not scheduled: %v", ops)
	}
	runStep(b.ID)
	done := sessionOf(b.ID)
	if done.Latest.State != "completed" || done.Latest.Verdict == nil || *done.Latest.Verdict != claimverify.VerdictInsufficient ||
		done.Session.Final == nil || done.Session.Final.Verdict != claimverify.VerdictInsufficient || len(done.Session.Answers) != 1 ||
		done.Session.Usage.ModelCalls != 2 {
		t.Fatalf("concluded session: %+v %+v", done.Latest, done.Session)
	}
	expect(invoke(http.MethodPost, bPath+"/cancel", `{}`), 409, "verification_cancel_unavailable")
	assertSessionReport(t, s, taskID, candidate.ID, "completed", 1)

	// C: 검토 뒤 대상 범위가 바뀌어 행동이 다 빠지면 계획을 만들지 않는다. 범위를 되돌린 뒤 계획 → 거절.
	c := create("session-api-c")
	runStep(c.ID)
	summary = sessionOf(c.ID).Session
	cPath := path + "/" + c.ID
	narrowed := target
	narrowed.PathPrefixes = []string{"/other"}
	endpoint.setTarget(narrowed)
	empty := invoke(http.MethodPost, cPath+"/plan", fmt.Sprintf(`{"review_digest":%q}`, summary.ReviewDigest))
	expect(empty, 409, "candidate_round_plan_empty")
	endpoint.setTarget(target)
	planned = invoke(http.MethodPost, cPath+"/plan", fmt.Sprintf(`{"review_digest":%q}`, summary.ReviewDigest))
	decode(planned, &plan)
	if planned.Code != 200 {
		t.Fatalf("plan C: %d %s", planned.Code, planned.Body.String())
	}
	flag = "0"
	rejected := invoke(http.MethodPost, cPath+"/decision", fmt.Sprintf(`{"plan_digest":%q,"decision":"rejected"}`, plan.Digest))
	flag = "1"
	if rejected.Code != 200 || !strings.Contains(rejected.Body.String(), `"process_state":"rejected"`) {
		t.Fatalf("reject while disabled: %d %s", rejected.Code, rejected.Body.String())
	}
	if ops := endpoint.take(); len(ops) != 0 {
		t.Fatalf("rejection scheduled work: %v", ops)
	}
	expect(invoke(http.MethodPost, cPath+"/decision", fmt.Sprintf(`{"plan_digest":%q,"decision":"approved"}`, plan.Digest)), 409, "verification_already_decided")

	// D: 승인 대기 계획은 관리 API가 바로 취소한다(실행 역할 호출 없음).
	d := create("session-api-d")
	runStep(d.ID)
	summary = sessionOf(d.ID).Session
	dPath := path + "/" + d.ID
	planned = invoke(http.MethodPost, dPath+"/plan", fmt.Sprintf(`{"review_digest":%q}`, summary.ReviewDigest))
	decode(planned, &plan)
	expect(invoke(http.MethodPost, dPath+"/cancel", fmt.Sprintf(`{"plan_digest":%q}`, strings.Repeat("1", 64))), 409, "verification_plan_changed")
	cancelled = invoke(http.MethodPost, dPath+"/cancel", fmt.Sprintf(`{"plan_digest":%q}`, plan.Digest))
	if cancelled.Code != 200 || !strings.Contains(cancelled.Body.String(), `"process_state":"cancelled"`) {
		t.Fatalf("pre-approval cancel: %d %s", cancelled.Code, cancelled.Body.String())
	}
	if ops := endpoint.take(); len(ops) != 0 {
		t.Fatalf("pre-approval cancel called the runtime: %v", ops)
	}
	if again := invoke(http.MethodPost, dPath+"/cancel", `{}`); again.Code != 200 {
		t.Fatalf("repeated cancel: %d %s", again.Code, again.Body.String())
	}
	expect(invoke(http.MethodPost, dPath+"/decision", fmt.Sprintf(`{"plan_digest":%q,"decision":"approved"}`, plan.Digest)), 409, "verification_not_awaiting_approval")
	if model.calls.Load() != 5 {
		t.Fatalf("model calls: %d", model.calls.Load())
	}

	// llm/v1 경로는 그대로다: 같은 경로의 /plan은 v1 처리가 받고, 이력에는 v1·v2가 함께 읽힌다.
	v1 := invoke(http.MethodPost, path, fmt.Sprintf(`{"request_id":"session-api-v1","evidence_digest":%q}`, candidate.EvidenceDigest))
	var page candidateVerificationPage
	decode(v1, &page)
	if v1.Code != 200 || page.Verifications[0].Method != "llm/v1" || page.Verifications[0].Session != nil || len(page.Verifications) != 5 {
		t.Fatalf("v1 create: %d %s", v1.Code, v1.Body.String())
	}
	if ops := endpoint.take(); len(ops) != 1 || !strings.HasPrefix(ops[0], "candidate_analyze:") {
		t.Fatalf("v1 scheduling changed: %v", ops)
	}
	r := httptest.NewRequest(http.MethodPost, path+"/"+page.Verifications[0].ID+"/plan", strings.NewReader(`{}`))
	r.Header.Set("Content-Type", "application/json")
	if candidateSessionDispatch(httptest.NewRecorder(), r, pool, auth, endpoint) {
		t.Fatal("v1 plan routed to the session API")
	}
	r = httptest.NewRequest(http.MethodPost, path+"/"+page.Verifications[0].ID+"/reassess", strings.NewReader(`{"review_digest":"`+strings.Repeat("0", 64)+`"}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	if !candidateSessionDispatch(w, r, pool, auth, endpoint) || w.Code != 404 {
		t.Fatalf("reassess on a v1 request: %d %s", w.Code, w.Body.String())
	}
	assertSessionReport(t, s, taskID, candidate.ID, "requested", 0)
}

// assertSessionReport는 보고서 내보내기(검사 포함)가 최근 선택 검증을 막지 않고 싣는지 본다.
func assertSessionReport(t *testing.T, s *Server, taskID, candidateID int64, state string, questions int) {
	t.Helper()
	current, err := loadDiagnosticReport(t.Context(), s.m.pg, taskID, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := report.PrepareDiagnostic(current); err != nil {
		t.Fatalf("report export blocked: %v", err)
	}
	for _, entry := range current.Entries {
		if entry.ID != fmt.Sprintf("candidate-%d", candidateID) {
			continue
		}
		latest := entry.LatestVerification
		if latest == nil || latest.State != state || len(latest.BusinessQuestions) != questions {
			t.Fatalf("report latest verification: %+v", latest)
		}
		if state == "completed" && (latest.Method != "llm/v2" || latest.Final == nil || entry.Outcome != "review" ||
			entry.AssessmentStatus != claimverify.VerdictInsufficient || !latest.BusinessQuestions[0].Answered) {
			t.Fatalf("session report entry: %+v %+v", entry, latest)
		}
		return
	}
	t.Fatal("candidate missing from report")
}
