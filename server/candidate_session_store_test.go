package server

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/artex/claimverify"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/llmpolicy"
)

// sessionModelFixture는 고정 엔드포인트 합성 모델이다. 호출마다 다음 제안을 돌려준다.
type sessionModelFixture struct {
	profileID int64
	manifest  string
	calls     atomic.Int64
}

func newSessionModelFixture(t *testing.T, s *Server, proposals ...claimverify.RoundProposal) *sessionModelFixture {
	t.Helper()
	f := &sessionModelFixture{}
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := int(f.calls.Add(1))
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" || n > len(proposals) {
			t.Errorf("synthetic session model misuse: %s %s call=%d", r.Method, r.URL.Path, n)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var request struct {
			Messages []struct {
				Role    string `json:"role"`
				Content any    `json:"content"`
			} `json:"messages"`
		}
		if json.NewDecoder(r.Body).Decode(&request) != nil || len(request.Messages) < 2 {
			t.Error("session model request malformed")
		}
		content, _ := json.Marshal(proposals[n-1])
		_ = json.NewEncoder(w).Encode(map[string]any{"id": fmt.Sprintf("synthetic-session-%d", n), "object": "chat.completion", "model": "local:session-test",
			"choices": []any{map[string]any{"index": 0, "message": map[string]any{"role": "assistant", "content": string(content)}, "finish_reason": "stop"}},
			"usage":   map[string]int{"prompt_tokens": 100 * n, "completion_tokens": 10 * n, "total_tokens": 110 * n}})
	}))
	t.Cleanup(host.Close)
	profile := &db.LLMProfile{Name: fmt.Sprintf("selected-session-test-%d", time.Now().UnixNano()), Format: "openai", Model: "local:session-test",
		BaseURL: host.URL + "/v1", APIKey: "synthetic-local-key", ContextWindowK: 128, MaxTokens: 512}
	id, err := s.m.pg.SaveProfile(profile)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.m.pg.DeleteProfile(id) })
	dir := t.TempDir()
	if os.Chmod(dir, 0700) != nil {
		t.Fatal("manifest directory unavailable")
	}
	f.profileID, f.manifest = id, filepath.Join(dir, "models.json")
	manifest := fmt.Sprintf(`{"version":1,"profiles":[{"profile_id":%d,"format":"openai","model":"local:session-test","base_url":%q,"addresses":["127.0.0.1"]}]}`, id, profile.BaseURL)
	if _, err := llmpolicy.ParseProfileManifest([]byte(manifest)); err != nil || os.WriteFile(f.manifest, []byte(manifest), 0600) != nil {
		t.Fatal("synthetic manifest unavailable", err)
	}
	return f
}

// call은 런타임 단계와 같은 순서로 한 번 묻는다: 세션 재구성 → 입력 → 모델 호출 하나(새 호출 예산) → 결정.
func (f *sessionModelFixture) call(t *testing.T, s *Server, step CandidateSessionStep) (CandidateSessionView, CandidateSessionOutcome, diagnosisprep.ModelUsage) {
	t.Helper()
	pool := s.m.pg.DB
	view, err := ReadCandidateSession(t.Context(), pool, step.RequestID)
	if err != nil {
		t.Fatal(err)
	}
	budget, ok := view.Budget()
	if !ok {
		budget = claimverify.DefaultBudget()
	}
	input, err := claimverify.BuildRoundInput(view.State(time.Now()), view.Brief(), view.ModelAnswers(), view.Dropped(), budget)
	if err != nil {
		t.Fatal(err)
	}
	callBudget, err := NewFirstDiagnosisModelBudget(diagnosisprep.Budget{ModelRequests: 1, InputTokens: 131072, OutputTokens: 512, DurationSeconds: 180}, 131072, 512,
		func(diagnosisprep.ModelUsage) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	model, err := NewSelectedCandidateModel(t.Context(), pool, f.profileID, FirstDiagnosisModelOptions{Mode: "local_only", LocalManifestPath: f.manifest, Budget: callBudget})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := model.Round(t.Context(), view.Original.TaskID, step.RequestID, input, func(ctx context.Context) error {
		return CandidateSessionCurrent(ctx, pool, step)
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err := DecideCandidateSessionStep(view, raw, budget, sessionScope(time.Now()), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return view, out, callBudget.Snapshot()
}

func insertSessionRequest(t *testing.T, pool *sql.DB, taskID int64, candidate db.DiagnosticCandidate, key string) int64 {
	t.Helper()
	var id int64
	if err := pool.QueryRowContext(t.Context(), `INSERT INTO diagnostic_candidate_verification_requests
(task_id,candidate_id,original_run_ref,original_evidence_version,original_evidence_digest,requester,request_key,method)
VALUES($1,$2,$3,$4,$5,'ARTEX',$6,'llm/v2') RETURNING id`, taskID, candidate.ID, candidate.RunRef, candidate.EvidenceVersion, candidate.EvidenceDigest, key).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.ExecContext(t.Context(), `INSERT INTO diagnostic_candidate_verification_events
(request_id,step,process_state,reason,sources,sources_digest,rule_version,round) VALUES($1,1,'requested','selected_by_user','[]'::json,$2,'selected/llm-v2',0)`,
		id, candidateSessionEmptySources); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.ExecContext(t.Context(), `INSERT INTO diagnostic_candidate_budget_reservations
(request_id,task_id,evidence_digest,delegation_ref,installation_digest,requests,model_requests,input_tokens,output_tokens,cost_usd_micros,duration_seconds)
VALUES($1,$2,$3,'delegation-session-test',$4,9,6,1000000,1000000,0,900)`, id, taskID, candidate.EvidenceDigest, candidate.EvidenceDigest); err != nil {
		t.Fatal(err)
	}
	return id
}

func latestSessionEvent(t *testing.T, pool *sql.DB, id int64) (int, string, string, sql.NullString) {
	t.Helper()
	var step int
	var state, reason string
	var verdict sql.NullString
	if err := pool.QueryRowContext(t.Context(), `SELECT step,process_state,reason,verdict FROM diagnostic_candidate_verification_events
WHERE request_id=$1 ORDER BY step DESC LIMIT 1`, id).Scan(&step, &state, &reason, &verdict); err != nil {
		t.Fatal(err)
	}
	return step, state, reason, verdict
}

// 저장 근거 검토 → 운영자 질문 → 답 → 재검토 → 결론을 실제 저장 경계와 고정 합성 모델로 돈다. 호출 하나에 검토 하나, 결과는
// 트랜잭션 하나로 남고, 결론은 게이트를 지나며(원본 관찰 없음 → 판단 불가), 판정 행은 검토 전이에 묶이고 사용량 0이다.
func TestCandidateSessionStepStoresReviewsPostgres(t *testing.T) {
	s, finding, _ := trafficEvidenceServer(t)
	stored, err := s.m.pg.GetFinding(finding.FindingID)
	if err != nil || stored.TaskID == nil {
		t.Fatal(err)
	}
	taskID := *stored.TaskID
	if err := saveDiagnosisSelectedVerificationPolicy(t.Context(), s.m.pg.DB, taskID, passiveRunRef); err != nil {
		t.Fatal(err)
	}
	storePassiveCandidate(t, s, taskID, "", "", "")
	if err := saveDiagnosisRunRecordGoal(t.Context(), s.m.pg.DB, taskID,
		requestApprovalRunState{RunRef: passiveRunRef, Phase: "closed", Outcome: "completed", DrainComplete: true}, nil, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	rows, err := s.m.ResolveTask(fmt.Sprint(taskID)).Store.ListDiagnosticCandidates(taskID, passiveRunRef, 2)
	if err != nil || len(rows) != 1 {
		t.Fatal(err)
	}
	candidate := rows[0]
	pool := s.m.pg.DB
	question := "Is a stack trace on this endpoint intended?"
	hypothesis := sessionHypothesis()
	hypothesis.Questions = []string{question}
	ask := claimverify.RoundProposal{Version: claimverify.ProposalVersion, CandidateID: candidate.ID, Decision: claimverify.DecisionAsk,
		Reason: "business rule unknown", Hypothesis: hypothesis}
	conclude := claimverify.RoundProposal{Version: claimverify.ProposalVersion, CandidateID: candidate.ID, Decision: claimverify.DecisionConclude,
		Reason: "operator says unintended", Conclusion: &claimverify.Conclusion{Verdict: claimverify.VerdictConfirmed, Reason: "r",
			NormalExplanation: "n", Sources: []claimverify.Ref{}}}
	model := newSessionModelFixture(t, s, ask, conclude)
	id := insertSessionRequest(t, pool, taskID, candidate, "session-store-test-1")

	first, err := BeginCandidateSessionStep(t.Context(), pool, id)
	if err != nil || first.State != "checking_stored_evidence" || first.Step != 2 || first.Round != 0 {
		t.Fatalf("first step: %+v %v", first, err)
	}
	if _, err := BeginCandidateSessionStep(t.Context(), pool, id); !errors.Is(err, ErrCandidateSessionMoved) {
		t.Fatalf("model call fence replayed: %v", err)
	}
	_, out, usage := model.call(t, s, first)
	if out.Next() != claimverify.NextAwaitOperator || out.Transition.Usage.ModelCalls != 1 {
		t.Fatalf("ask outcome: %+v", out.Transition)
	}
	if err := CompleteCandidateSessionStep(t.Context(), pool, first, out, model.profileID, usage); err != nil {
		t.Fatal(err)
	}
	if err := CompleteCandidateSessionStep(t.Context(), pool, first, out, model.profileID, usage); !errors.Is(err, ErrCandidateSessionMoved) {
		t.Fatalf("review stored twice: %v", err)
	}
	if step, state, reason, _ := latestSessionEvent(t, pool, id); step != 3 || state != "analysis_ready" || reason != claimverify.NextAwaitOperator {
		t.Fatalf("after ask: %d %s %s", step, state, reason)
	}
	// 답 없이는 재검토 모델 호출을 시작하지 않는다.
	if _, err := BeginCandidateSessionStep(t.Context(), pool, id); !errors.Is(err, ErrCandidateSessionMoved) {
		t.Fatalf("reassess without answer: %v", err)
	}
	answer := "No, it must never be shown."
	if _, err := pool.ExecContext(t.Context(), `INSERT INTO diagnostic_candidate_verification_round_answers
(request_id,question_index,review_seq,hypothesis_revision,question_digest,answer,answer_digest,answered_by) VALUES($1,1,1,1,$2,$3,$4,'ARTEX')`,
		id, candidateTextDigest(question), answer, candidateTextDigest(answer)); err != nil {
		t.Fatal(err)
	}
	second, err := BeginCandidateSessionStep(t.Context(), pool, id)
	if err != nil || second.State != "assessing" || second.Step != 4 || second.Round != 0 {
		t.Fatalf("reassess step: %+v %v", second, err)
	}
	view, out, usage := model.call(t, s, second)
	if len(view.ModelAnswers()) != 1 || view.ModelAnswers()[0].Answer != answer || view.ProfileID() != model.profileID {
		t.Fatalf("answer not in the session: %+v", view.ModelAnswers())
	}
	if out.Verdict == nil || out.Verdict.Verdict != claimverify.VerdictInsufficient || out.Verdict.ModelVerdict != claimverify.VerdictConfirmed ||
		out.Verdict.BlockedReason != claimverify.ReasonOriginalUnavailable {
		t.Fatalf("stored-only confirmation passed the gate: %+v", out.Verdict)
	}
	if err := CompleteCandidateSessionStep(t.Context(), pool, second, out, model.profileID, usage); err != nil {
		t.Fatal(err)
	}
	step, state, reason, verdict := latestSessionEvent(t, pool, id)
	if step != 5 || state != "completed" || reason != claimverify.ReasonOriginalUnavailable || verdict.String != claimverify.VerdictInsufficient {
		t.Fatalf("completion: %d %s %s %v", step, state, reason, verdict)
	}
	var requests, reviews, hypotheses int
	var reviewDigest string
	if err := pool.QueryRowContext(t.Context(), `SELECT v.model_requests,v.result->>'review_digest',
(SELECT count(*) FROM diagnostic_candidate_verification_reviews WHERE request_id=$1),
(SELECT count(*) FROM diagnostic_candidate_verification_hypotheses WHERE request_id=$1)
FROM diagnostic_candidate_verification_verdicts v WHERE v.request_id=$1`, id).Scan(&requests, &reviewDigest, &reviews, &hypotheses); err != nil ||
		requests != 0 || reviewDigest != out.Verdict.ReviewDigest || reviews != 2 || hypotheses != 1 {
		t.Fatalf("verdict binding: requests=%d reviews=%d hypotheses=%d %v", requests, reviews, hypotheses, err)
	}
	final, err := ReadCandidateSession(t.Context(), pool, id)
	if err != nil {
		t.Fatal(err)
	}
	if u := final.Usage(time.Now()); u.ModelCalls != 2 || u.InputTokens != 300 || u.OutputTokens != 30 || u.Rounds != 0 {
		t.Fatalf("session usage: %+v", u)
	}
	if err := EndCandidateSession(t.Context(), pool, id, 0, "failed", CandidateSessionModelInterrupted); err != nil {
		t.Fatal(err)
	}
	if step, _, _, _ := latestSessionEvent(t, pool, id); step != 5 || model.calls.Load() != 2 {
		t.Fatalf("finished session changed: step=%d calls=%d", step, model.calls.Load())
	}

	// 모델 호출 중 끊긴 세션은 실패로 끝나고 다시 묻지 않는다. 다른 단계를 기대한 실패 기록은 덮어쓰지 않는다.
	other := insertSessionRequest(t, pool, taskID, candidate, "session-store-test-2")
	started, err := BeginCandidateSessionStep(t.Context(), pool, other)
	if err != nil {
		t.Fatal(err)
	}
	if err := EndCandidateSession(t.Context(), pool, other, started.Step+1, "failed", CandidateSessionModelInterrupted); err != nil {
		t.Fatal(err)
	}
	if _, state, _, _ := latestSessionEvent(t, pool, other); state != "checking_stored_evidence" {
		t.Fatalf("stale failure applied: %s", state)
	}
	if err := EndCandidateSession(t.Context(), pool, other, started.Step, "failed", CandidateSessionModelInterrupted); err != nil {
		t.Fatal(err)
	}
	if _, state, reason, _ := latestSessionEvent(t, pool, other); state != "failed" || reason != CandidateSessionModelInterrupted {
		t.Fatalf("interrupted: %s %s", state, reason)
	}
	if _, err := BeginCandidateSessionStep(t.Context(), pool, other); !errors.Is(err, ErrCandidateSessionMoved) {
		t.Fatalf("failed session resumed: %v", err)
	}
	if err := CandidateSessionCurrent(t.Context(), pool, started); !errors.Is(err, ErrCandidateSessionMoved) {
		t.Fatalf("model admission after failure: %v", err)
	}
}

// sessionConnectCounter는 연결 시도만 세고 늘 실패하는 DB 연결기다. 저장 검사가 DB에 닿기 전에 거절했는지 가른다.
type sessionConnectCounter struct{ connects atomic.Int64 }

func (c *sessionConnectCounter) Connect(context.Context) (driver.Conn, error) {
	c.connects.Add(1)
	return nil, errors.New("synthetic database unavailable")
}

func (c *sessionConnectCounter) Driver() driver.Driver { return sessionConnectDriver{} }

type sessionConnectDriver struct{}

func (sessionConnectDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("synthetic database unavailable")
}

// 단계 사용량 요청 수가 1~2 밖이면(0·3·음수) 저장은 DB에 닿기 전에 거절한다. DB CHECK도 같은 값을 막지만, 앞단 검사가 빠져도
// 같은 오류로 보이므로 연결 시도가 없는지로 가른다. 1·2는 검사를 지나 DB 연결까지 간다(연결 실패로 끝남).
func TestCandidateSessionStepRejectsRequestsOutOfRangeBeforeDatabase(t *testing.T) {
	step := CandidateSessionStep{RequestID: 1, Step: 2, State: "checking_stored_evidence"}
	for requests, wantConnect := range map[int64]bool{-1: false, 0: false, 1: true, CandidateSessionStepModelRequests: true, CandidateSessionStepModelRequests + 1: false} {
		counter := &sessionConnectCounter{}
		pool := sql.OpenDB(counter)
		usage := diagnosisprep.ModelUsage{UsageKnown: true, Requests: requests, InputTokens: 10, OutputTokens: 5}
		err := CompleteCandidateSessionStep(t.Context(), pool, step, CandidateSessionOutcome{}, 1, usage)
		_ = pool.Close()
		if !errors.Is(err, ErrCandidateSession) {
			t.Fatalf("requests %d: %v", requests, err)
		}
		if got := counter.connects.Load() > 0; got != wantConnect {
			t.Fatalf("requests %d: database contacted=%v, want %v", requests, got, wantConnect)
		}
	}
}

// 429 뒤 다시 보낸 단계는 검토 행 model_requests 2로 남고(D-57 (가)), 세션 예약의 남은 요청 수는 검토 행 합으로 준다. 단계 하나에
// 요청 0·3은 받지 않고, 예약을 넘는 누적 요청이면 저장하지 않는다.
func TestCandidateSessionStepStoresRetriedRequestsPostgres(t *testing.T) {
	s, finding, _ := trafficEvidenceServer(t)
	stored, err := s.m.pg.GetFinding(finding.FindingID)
	if err != nil || stored.TaskID == nil {
		t.Fatal(err)
	}
	taskID := *stored.TaskID
	if err := saveDiagnosisSelectedVerificationPolicy(t.Context(), s.m.pg.DB, taskID, passiveRunRef); err != nil {
		t.Fatal(err)
	}
	storePassiveCandidate(t, s, taskID, "", "", "")
	if err := saveDiagnosisRunRecordGoal(t.Context(), s.m.pg.DB, taskID,
		requestApprovalRunState{RunRef: passiveRunRef, Phase: "closed", Outcome: "completed", DrainComplete: true}, nil, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	rows, err := s.m.ResolveTask(fmt.Sprint(taskID)).Store.ListDiagnosticCandidates(taskID, passiveRunRef, 2)
	if err != nil || len(rows) != 1 {
		t.Fatal(err)
	}
	candidate := rows[0]
	pool := s.m.pg.DB
	question := "Is a stack trace on this endpoint intended?"
	hypothesis := sessionHypothesis()
	hypothesis.Questions = []string{question}
	ask := claimverify.RoundProposal{Version: claimverify.ProposalVersion, CandidateID: candidate.ID, Decision: claimverify.DecisionAsk,
		Reason: "business rule unknown", Hypothesis: hypothesis}
	conclude := claimverify.RoundProposal{Version: claimverify.ProposalVersion, CandidateID: candidate.ID, Decision: claimverify.DecisionConclude,
		Reason: "operator says unintended", Conclusion: &claimverify.Conclusion{Verdict: claimverify.VerdictConfirmed, Reason: "r",
			NormalExplanation: "n", Sources: []claimverify.Ref{}}}
	model := newSessionModelFixture(t, s, ask, conclude)
	id := insertSessionRequest(t, pool, taskID, candidate, "session-store-retried-1")
	left := func() int64 {
		t.Helper()
		n, err := CandidateSessionModelRequestsLeft(t.Context(), pool, id)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := left(); n != 6 {
		t.Fatalf("requests left before any step: %d", n)
	}
	// 예약을 요청 셋으로 줄여, 둘을 쓴 다음 단계가 다시 둘을 쓰면 넘게 한다.
	if _, err := pool.ExecContext(t.Context(), `UPDATE diagnostic_candidate_budget_reservations SET model_requests=3 WHERE request_id=$1`, id); err != nil {
		t.Fatal(err)
	}

	first, err := BeginCandidateSessionStep(t.Context(), pool, id)
	if err != nil {
		t.Fatal(err)
	}
	_, out, usage := model.call(t, s, first)
	for _, requests := range []int64{0, CandidateSessionStepModelRequests + 1} {
		bad := usage
		bad.Requests = requests
		if err := CompleteCandidateSessionStep(t.Context(), pool, first, out, model.profileID, bad); !errors.Is(err, ErrCandidateSession) {
			t.Fatalf("step with %d model requests stored: %v", requests, err)
		}
	}
	retried := usage
	retried.Requests = CandidateSessionStepModelRequests
	if err := CompleteCandidateSessionStep(t.Context(), pool, first, out, model.profileID, retried); err != nil {
		t.Fatalf("retried step not stored: %v", err)
	}
	var stepRequests int
	if err := pool.QueryRowContext(t.Context(), `SELECT model_requests FROM diagnostic_candidate_verification_reviews WHERE request_id=$1 AND seq=1`, id).
		Scan(&stepRequests); err != nil || stepRequests != CandidateSessionStepModelRequests {
		t.Fatalf("review model_requests=%d %v", stepRequests, err)
	}
	if n := left(); n != 1 {
		t.Fatalf("requests left after a retried step: %d", n)
	}

	answer := "No, it must never be shown."
	if _, err := pool.ExecContext(t.Context(), `INSERT INTO diagnostic_candidate_verification_round_answers
(request_id,question_index,review_seq,hypothesis_revision,question_digest,answer,answer_digest,answered_by) VALUES($1,1,1,1,$2,$3,$4,'ARTEX')`,
		id, candidateTextDigest(question), answer, candidateTextDigest(answer)); err != nil {
		t.Fatal(err)
	}
	second, err := BeginCandidateSessionStep(t.Context(), pool, id)
	if err != nil {
		t.Fatal(err)
	}
	_, out, usage = model.call(t, s, second)
	over := usage
	over.Requests = CandidateSessionStepModelRequests
	if err := CompleteCandidateSessionStep(t.Context(), pool, second, out, model.profileID, over); !errors.Is(err, ErrCandidateSession) {
		t.Fatalf("step over the session reservation stored: %v", err)
	}
	if err := CompleteCandidateSessionStep(t.Context(), pool, second, out, model.profileID, usage); err != nil {
		t.Fatalf("step within the reservation not stored: %v", err)
	}
	if n := left(); n != 0 {
		t.Fatalf("requests left at the end: %d", n)
	}
}

// 모델 호출 뒤 후보가 E③ 발급에 묶이면 늦게 온 모델 결론은 저장하지 않는다. 다음 모델 송신 입구도 같은 결속을 거절한다.
func TestCandidateSessionRejectsLateE3BindingPostgres(t *testing.T) {
	s, finding, _ := trafficEvidenceServer(t)
	pool := s.m.pg.DB
	taskID, candidate := sealedOriginalCandidate(t, s, finding, "")
	id := insertSessionRequest(t, pool, taskID, candidate, "session-late-e3-binding")
	model := newSessionModelFixture(t, s, claimverify.RoundProposal{Version: claimverify.ProposalVersion, CandidateID: candidate.ID,
		Decision: claimverify.DecisionGather, Reason: "need independent read", Hypothesis: sessionHypothesis(),
		Actions: []claimverify.ProposedAction{{Purpose: "repeat original", Method: "GET", Path: "/documents", Facts: []string{"trace"}}}})
	step, err := BeginCandidateSessionStep(t.Context(), pool, id)
	if err != nil {
		t.Fatal(err)
	}
	_, out, usage := model.call(t, s, step)
	storeCandidateProductVerdict(t, s.m.pg, taskID, candidate.RunRef, "document", []string{"candidate-" + fmt.Sprint(candidate.ID)})
	if err := CandidateSessionCurrent(t.Context(), pool, step); !errors.Is(err, ErrCandidateSessionBoundary) {
		t.Fatalf("model admission after E3 binding: %v", err)
	}
	if _, err := ReadCandidateSession(t.Context(), pool, id); err != nil {
		t.Fatalf("historical session unreadable after E3 binding: %v", err)
	}
	if err := CompleteCandidateSessionStep(t.Context(), pool, step, out, model.profileID, usage); !errors.Is(err, ErrCandidateSessionBoundary) {
		t.Fatalf("late model review stored after E3 binding: %v", err)
	}
	// 실제 일꾼의 실패 종료와 같은 기대 단계 CAS: 이동 오류와 달리 경계 거절은 진행 상태를 닫아야 한다.
	if err := EndCandidateSession(t.Context(), pool, id, step.Step, "failed", CandidateSessionScopeChanged); err != nil {
		t.Fatal(err)
	}
	if _, state, reason, _ := latestSessionEvent(t, pool, id); state != "failed" || reason != CandidateSessionScopeChanged {
		t.Fatalf("late E3 session remained pending: %s %s", state, reason)
	}
}
