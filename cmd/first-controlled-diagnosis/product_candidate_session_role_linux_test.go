//go:build linux

package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Autumn-27/artex/db"
)

func sessionHex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// sessionFixture는 설치 GRANT를 적용한 역할로 llm/v2 세션 표를 직접 다룬다. 실행기·API(PR3)가 없어도 저장 경계 규칙만 본다.
type sessionFixture struct {
	t         *testing.T
	roles     *productRoleDB
	task      int64
	candidate int64
	runRef    string
	digest    string
	steps     map[int64]int
	rounds    map[int64]int
}

func newSessionFixture(t *testing.T) *sessionFixture {
	t.Helper()
	roles := newProductRoleDB(t, "candidate_session")
	ctx := t.Context()
	original, err := roles.installer.CreateTask("synthetic session role", "storage only", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	store := roles.installer.Exploration(original.ExplorationID)
	intent, err := store.AddIntent(map[string]any{"description": "synthetic header read"}, 1, nil, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	const runRef = "run-candidate-session-role"
	evidence, err := json.Marshal(map[string]any{"trusted": map[string]any{
		"classification": "completed",
		"execution":      map[string]any{"scope": map[string]string{"TaskRef": strconv.FormatInt(original.ID, 10), "RunRef": runRef}, "intent_id": intent},
		"call":           map[string]any{"call_ref": "candidate-session-call", "intent_id": intent},
	}})
	if err != nil {
		t.Fatal(err)
	}
	candidate := db.DiagnosticCandidate{TaskID: original.ID, IntentID: intent, RunRef: runRef, CallRef: "candidate-session-call",
		VulnClass: "unlisted_behavior", Name: "synthetic claim", Summary: "synthetic", Classification: "completed",
		Verification: "manual_review_required", EvidenceVersion: 1, Evidence: string(evidence),
		EvidenceDigest: db.DiagnosticEvidenceDigest(string(evidence)), ObservedAt: time.Now().UTC()}
	candidateID, err := store.RecordDiagnosticCandidate(ctx, candidate)
	if err != nil {
		t.Fatal(err)
	}
	return &sessionFixture{t: t, roles: roles, task: original.ID, candidate: candidateID, runRef: runRef,
		digest: candidate.EvidenceDigest, steps: map[int64]int{}, rounds: map[int64]int{}}
}

// request는 관리 API 역할로 요청과 1단계 사건을 남긴다.
func (f *sessionFixture) request(method, key string) int64 {
	f.t.Helper()
	var id int64
	if err := f.roles.api.QueryRowContext(f.t.Context(), `INSERT INTO diagnostic_candidate_verification_requests
		(task_id,candidate_id,original_run_ref,original_evidence_version,original_evidence_digest,requester,request_key,method)
		VALUES($1,$2,$3,1,$4,'operator-a',$5,$6) RETURNING id`, f.task, f.candidate, f.runRef, f.digest, key, method).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	if method == "llm/v2" {
		f.mustEvent(f.roles.api, id, "requested", 0, "", "", "")
	}
	return id
}

// event는 다음 단계 사건을 남기고 성공하면 단계를 센다.
func (f *sessionFixture) event(pool *sql.DB, id int64, state string, round int, execRef, approvalRef, verdict string) (int64, error) {
	var eventID int64
	var v any
	if verdict != "" {
		v = verdict
	}
	err := pool.QueryRowContext(f.t.Context(), `INSERT INTO diagnostic_candidate_verification_events
		(request_id,step,process_state,verdict,reason,sources,sources_digest,rule_version,execution_ref,approval_ref,round)
		VALUES($1,$2,$3,$4,$5,'[]'::json,$6,'selected/llm-v2',$7,$8,$9) RETURNING id`,
		id, f.steps[id]+1, state, v, "session_"+state, sessionHex("[]"), execRef, approvalRef, round).Scan(&eventID)
	if err == nil {
		f.steps[id]++
		f.rounds[id] = round
	}
	return eventID, err
}

func (f *sessionFixture) mustEvent(pool *sql.DB, id int64, state string, round int, execRef, approvalRef, verdict string) int64 {
	f.t.Helper()
	eventID, err := f.event(pool, id, state, round, execRef, approvalRef, verdict)
	if err != nil {
		f.t.Fatalf("event %s(round %d): %v", state, round, err)
	}
	return eventID
}

func hypothesisJSON(revision int, questions ...string) string {
	h := map[string]any{"version": "claimverify/hypothesis-v1", "revision": revision, "claim": "c", "normal_hypothesis": "n", "facts": []any{}}
	if len(questions) > 0 {
		h["business_questions"] = questions
	}
	b, _ := json.Marshal(h)
	return string(b)
}

func (f *sessionFixture) hypothesis(pool *sql.DB, id int64, revision, seq int, body string) error {
	_, err := pool.ExecContext(f.t.Context(), `INSERT INTO diagnostic_candidate_verification_hypotheses
		(request_id,revision,review_seq,hypothesis,hypothesis_digest) VALUES($1,$2,$3,$4::jsonb,$5)`,
		id, revision, seq, body, sessionHex(body))
	return err
}

// review는 모델 검토 행을 남기고 그 전이 digest를 돌려준다.
func (f *sessionFixture) review(pool *sql.DB, id int64, seq, round, revision int, next string, profile int64) (string, error) {
	proposal := fmt.Sprintf(`{"version":"claimverify/round-v1","candidate_id":%d,"decision":"x"}`, f.candidate)
	transition := fmt.Sprintf(`{"next":%q,"decision":"x","seq":%d}`, next, seq)
	_, err := pool.ExecContext(f.t.Context(), `INSERT INTO diagnostic_candidate_verification_reviews
		(request_id,seq,round,hypothesis_revision,proposal,proposal_digest,transition,transition_digest,next,profile_id,
		 model_requests,input_tokens,output_tokens,cost_usd_micros)
		VALUES($1,$2,$3,$4,$5::jsonb,$6,$7::jsonb,$8,$9,$10,1,100,20,5)`,
		id, seq, round, revision, proposal, sessionHex(proposal), transition, sessionHex(transition), next, profile)
	return sessionHex(transition), err
}

func (f *sessionFixture) plan(pool *sql.DB, id int64, round, seq int, reviewDigest string, expires time.Time) (string, error) {
	body := fmt.Sprintf(`{"version":"candidate-round-plan/v1","task_id":%d,"candidate_id":%d,"evidence_digest":%q,"original_run_ref":%q,`+
		`"round":%d,"review_digest":%q,"target_id":"target-a","target_revision":3}`, f.task, f.candidate, f.digest, f.runRef, round, reviewDigest)
	_, err := pool.ExecContext(f.t.Context(), `INSERT INTO diagnostic_candidate_verification_round_plans
		(request_id,round,review_seq,plan,plan_digest,target_id,target_revision,expires_at) VALUES($1,$2,$3,$4::jsonb,$5,'target-a',3,$6)`,
		id, round, seq, body, sessionHex(body), expires)
	return sessionHex(body), err
}

func (f *sessionFixture) decide(pool *sql.DB, id int64, round int, digest, decision, by string) error {
	_, err := pool.ExecContext(f.t.Context(), `INSERT INTO diagnostic_candidate_verification_round_decisions
		(request_id,round,plan_digest,decision,decided_by) VALUES($1,$2,$3,$4,$5)`, id, round, digest, decision, by)
	return err
}

func (f *sessionFixture) followupTask() int64 {
	f.t.Helper()
	task, err := f.roles.installer.CreateTask("synthetic session followup", "no target send", nil, 0, 0)
	if err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.roles.installer.ExecContext(f.t.Context(), `UPDATE tasks SET paused=true,queued=false WHERE id=$1`, task.ID); err != nil {
		f.t.Fatal(err)
	}
	return task.ID
}

func (f *sessionFixture) execution(pool *sql.DB, id int64, round int, task, approvalEvent int64, digest, runRef string) error {
	_, err := pool.ExecContext(f.t.Context(), `INSERT INTO diagnostic_candidate_verification_round_executions
		(request_id,round,followup_task_id,approval_event_id,plan_digest,run_ref,scope_digest) VALUES($1,$2,$3,$4,$5,$6,$7)`,
		id, round, task, approvalEvent, digest, runRef, sessionHex("scope"))
	return err
}

func (f *sessionFixture) answer(pool *sql.DB, id int64, index, seq, revision int, question, answer, by string) error {
	_, err := pool.ExecContext(f.t.Context(), `INSERT INTO diagnostic_candidate_verification_round_answers
		(request_id,question_index,review_seq,hypothesis_revision,question_digest,answer,answer_digest,answered_by)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8)`, id, index, seq, revision, sessionHex(question), answer, sessionHex(answer), by)
	return err
}

func (f *sessionFixture) verdict(pool *sql.DB, id int64, reviewDigest string, modelRequests int, profile int64) error {
	_, err := pool.ExecContext(f.t.Context(), `INSERT INTO diagnostic_candidate_verification_verdicts
		(request_id,result,result_digest,profile_id,model_requests,input_tokens,output_tokens,cost_usd_micros)
		VALUES($1,$2::jsonb,$3,$4,$5,0,0,0)`, id, fmt.Sprintf(`{"verdict":"insufficient","review_digest":%q}`, reviewDigest),
		sessionHex(reviewDigest), profile, modelRequests)
	return err
}

// reject는 그 단계의 의도한 거절(SQLSTATE)을 표에 따로 세고, 다른 결과면 실패한다.
func (f *sessionFixture) reject(step, code string, run func() error) {
	f.t.Helper()
	f.roles.trace.setStep(step)
	f.roles.trace.expect(step, code)
	err := run()
	var pg *pgconn.PgError
	if !errors.As(err, &pg) || pg.Code != code {
		f.t.Fatalf("%s: want SQLSTATE %s, got %v", step, code, err)
	}
	f.roles.trace.setStep("")
}

// llm/v2를 위해 판정 열 CHECK를 (0,1)로 푼 뒤에도 llm/v1의 모델 호출 1회 결속은 트리거가 지켜야 한다.
func TestCandidateSessionKeepsV1VerdictModelRequest(t *testing.T) {
	f := newSessionFixture(t)
	runtime := f.roles.runtime
	id := f.request("llm/v1", "session-v1-verdict-model-request")
	for _, event := range []struct {
		step          int
		state, reason string
	}{
		{1, "requested", "selected_by_user"},
		{2, "checking_stored_evidence", "analysis_started"},
	} {
		pool := runtime
		if event.step == 1 {
			pool = f.roles.api
		}
		if _, err := pool.ExecContext(t.Context(), `INSERT INTO diagnostic_candidate_verification_events
			(request_id,step,process_state,reason,sources,sources_digest,rule_version)
			VALUES($1,$2,$3,$4,'[]'::json,$5,'selected/llm-v1')`,
			id, event.step, event.state, event.reason, sessionHex("[]")); err != nil {
			t.Fatalf("llm/v1 event %d: %v", event.step, err)
		}
	}
	const profile = 7
	if _, err := runtime.ExecContext(t.Context(), `INSERT INTO diagnostic_candidate_verification_analyses
		(request_id,proposal,proposal_digest,profile_id,model_requests,input_tokens,output_tokens,cost_usd_micros)
		VALUES($1,'{}'::jsonb,$2,$3,1,0,0,0)`, id, sessionHex("{}"), profile); err != nil {
		t.Fatalf("llm/v1 analysis: %v", err)
	}
	for _, event := range []struct {
		step          int
		state, reason string
	}{
		{3, "analysis_ready", "analysis_available"},
		{4, "assessing", "model_assessing"},
	} {
		if _, err := runtime.ExecContext(t.Context(), `INSERT INTO diagnostic_candidate_verification_events
			(request_id,step,process_state,reason,sources,sources_digest,rule_version)
			VALUES($1,$2,$3,$4,'[]'::json,$5,'selected/llm-v1')`,
			id, event.step, event.state, event.reason, sessionHex("[]")); err != nil {
			t.Fatalf("llm/v1 event %d: %v", event.step, err)
		}
	}
	f.reject("llm/v1 verdict without model request", "23514", func() error {
		return f.verdict(runtime, id, sessionHex("review"), 0, profile)
	})
	if err := f.verdict(runtime, id, sessionHex("review"), 1, profile); err != nil {
		t.Fatalf("llm/v1 verdict with model request: %v", err)
	}
	f.roles.requireNoRoleFailures(t)
}

// 세션 하나가 두 라운드(실행·운영자 답 뒤 재검토)를 거쳐 결론까지 가는 정상 경로를 설치 역할로 저장한다.
func TestCandidateSessionStorageInstalledRoles(t *testing.T) {
	f := newSessionFixture(t)
	api, runtime := f.roles.api, f.roles.runtime
	const profile = 7
	id := f.request("llm/v2", "session-request-0001")

	f.reject("api checks stored evidence", "23514", func() error {
		_, err := f.event(api, id, "checking_stored_evidence", 0, "", "", "")
		return err
	})
	f.mustEvent(runtime, id, "checking_stored_evidence", 0, "", "", "")
	f.reject("api writes model review", "42501", func() error {
		_, err := f.review(api, id, 1, 0, 1, "plan_round", profile)
		return err
	})
	f.reject("hypothesis skips revision", "23514", func() error { return f.hypothesis(runtime, id, 2, 1, hypothesisJSON(2)) })
	if err := f.hypothesis(runtime, id, 1, 1, hypothesisJSON(1)); err != nil {
		t.Fatal(err)
	}
	f.reject("analysis ready before review", "23514", func() error {
		_, err := f.event(runtime, id, "analysis_ready", 0, "", "", "")
		return err
	})
	review1, err := f.review(runtime, id, 1, 0, 1, "plan_round", profile)
	if err != nil {
		t.Fatal(err)
	}
	f.reject("second review for one model call", "23514", func() error {
		_, err := f.review(runtime, id, 2, 0, 1, "plan_round", profile)
		return err
	})
	f.mustEvent(runtime, id, "analysis_ready", 0, "", "", "")

	// 라운드 1 계획: 검토 digest·라운드 번호에 묶이고 관리 API만 쓴다.
	expires := time.Now().Add(time.Hour)
	f.reject("runtime writes round plan", "42501", func() error {
		_, err := f.plan(runtime, id, 1, 1, review1, expires)
		return err
	})
	f.reject("plan bound to another review", "23514", func() error {
		_, err := f.plan(api, id, 1, 1, sessionHex("other"), expires)
		return err
	})
	f.reject("plan skips a round", "23514", func() error {
		_, err := f.plan(api, id, 2, 1, review1, expires)
		return err
	})
	plan1, err := f.plan(api, id, 1, 1, review1, expires)
	if err != nil {
		t.Fatal(err)
	}
	f.mustEvent(api, id, "awaiting_approval", 1, "", "", "")
	f.reject("decision by another operator", "23514", func() error { return f.decide(api, id, 1, plan1, "approved", "operator-b") })
	f.reject("decision on another digest", "23514", func() error { return f.decide(api, id, 1, sessionHex("x"), "approved", "operator-a") })
	if err := f.decide(api, id, 1, plan1, "approved", "operator-a"); err != nil {
		t.Fatal(err)
	}
	f.reject("cancel after decision", "23514", func() error {
		_, err := f.event(api, id, "cancelled", 1, "", "", "")
		return err
	})
	approval := f.mustEvent(api, id, "approved", 1, "", "approval-round-1", "")

	// 실행 결속: 새 후속 task 하나, 원본 task 재사용 금지, 실행 역할만.
	f.reject("execution reuses original task", "23514", func() error {
		return f.execution(runtime, id, 1, f.task, approval, plan1, "run-session-1")
	})
	followup := f.followupTask()
	f.reject("api binds execution", "42501", func() error {
		return f.execution(api, id, 1, followup, approval, plan1, "run-session-1")
	})
	f.reject("running before execution binding", "23514", func() error {
		_, err := f.event(runtime, id, "running", 1, "run-session-1", "", "")
		return err
	})
	if err := f.execution(runtime, id, 1, followup, approval, plan1, "run-session-1"); err != nil {
		t.Fatal(err)
	}
	f.mustEvent(runtime, id, "running", 1, "run-session-1", "", "")
	f.reject("api cancels running round", "23514", func() error {
		_, err := f.event(api, id, "cancelled", 1, "run-session-1", "", "")
		return err
	})
	f.mustEvent(runtime, id, "evidence_ready", 1, "run-session-1", "", "")
	f.mustEvent(runtime, id, "assessing", 1, "run-session-1", "", "")

	// 재검토가 질문을 더하고 운영자를 기다린다. 답은 그 검토에 묶이고 질문·답 digest를 저장 경계에서 다시 맞춘다.
	const question = "Is this endpoint meant to be public?"
	if err := f.hypothesis(runtime, id, 2, 2, hypothesisJSON(2, question)); err != nil {
		t.Fatal(err)
	}
	review2, err := f.review(runtime, id, 2, 1, 2, "await_operator", profile)
	if err != nil {
		t.Fatal(err)
	}
	f.mustEvent(runtime, id, "analysis_ready", 1, "", "", "")
	f.reject("plan while waiting for operator", "23514", func() error {
		_, err := f.plan(api, id, 2, 2, review2, expires)
		return err
	})
	f.reject("reassess without answer", "23514", func() error {
		_, err := f.event(runtime, id, "assessing", 1, "", "", "")
		return err
	})
	f.reject("answer with another question digest", "23514", func() error {
		_, err := api.ExecContext(t.Context(), `INSERT INTO diagnostic_candidate_verification_round_answers
			(request_id,question_index,review_seq,hypothesis_revision,question_digest,answer,answer_digest,answered_by)
			VALUES($1,1,2,2,$2,'yes',$3,'operator-a')`, id, sessionHex("another question"), sessionHex("yes"))
		return err
	})
	f.reject("answer by another operator", "23514", func() error { return f.answer(api, id, 1, 2, 2, question, "yes", "operator-b") })
	f.reject("answer to missing question", "23514", func() error { return f.answer(api, id, 2, 2, 2, question, "yes", "operator-a") })
	if err := f.answer(api, id, 1, 2, 2, question, "No, it should require a session.", "operator-a"); err != nil {
		t.Fatal(err)
	}
	f.mustEvent(runtime, id, "assessing", 1, "", "", "")

	// 결론: 판정 행은 결론 검토에 묶이고 사용량은 검토 행에만 둔다.
	f.reject("review with another model profile", "23514", func() error {
		_, err := f.review(runtime, id, 3, 1, 2, "conclude", profile+1)
		return err
	})
	review3, err := f.review(runtime, id, 3, 1, 2, "conclude", profile)
	if err != nil {
		t.Fatal(err)
	}
	f.reject("completed without verdict", "23514", func() error {
		_, err := f.event(runtime, id, "completed", 1, "", "", "insufficient")
		return err
	})
	f.reject("v2 verdict counts the model call twice", "23514", func() error { return f.verdict(runtime, id, review3, 1, profile) })
	f.reject("verdict bound to another review", "23514", func() error { return f.verdict(runtime, id, review2, 0, profile) })
	if err := f.verdict(runtime, id, review3, 0, profile); err != nil {
		t.Fatal(err)
	}
	f.reject("completed with unsupported verdict", "23514", func() error {
		_, err := f.event(runtime, id, "completed", 1, "", "", "unsupported")
		return err
	})
	f.mustEvent(runtime, id, "completed", 1, "", "", "insufficient")
	f.reject("event after completion", "23514", func() error {
		_, err := f.event(runtime, id, "failed", 1, "", "", "")
		return err
	})

	var calls, rounds int
	var tokens int64
	if err := api.QueryRowContext(t.Context(), `SELECT diagnostic_candidate_session_model_calls($1),
		(SELECT count(*) FROM diagnostic_candidate_verification_round_executions WHERE request_id=$1),
		(SELECT sum(input_tokens+output_tokens) FROM diagnostic_candidate_verification_reviews WHERE request_id=$1)`, id).Scan(&calls, &rounds, &tokens); err != nil {
		t.Fatal(err)
	}
	if calls != 3 || rounds != 1 || tokens != 360 {
		t.Fatalf("session usage: calls=%d rounds=%d tokens=%d", calls, rounds, tokens)
	}
	f.roles.requireNoRoleFailures(t)
}

// 끝 상태·역할 경계: 거절·만료·실패·취소, 라운드 칸은 llm/v2에만.
func TestCandidateSessionTerminalStatesInstalledRoles(t *testing.T) {
	f := newSessionFixture(t)
	api, runtime := f.roles.api, f.roles.runtime
	const profile = 7

	// llm/v1 사건에는 라운드 칸이 없고 llm/v2 사건에는 꼭 있다.
	v1 := f.request("llm/v1", "session-request-v1-01")
	f.reject("v1 event with round", "23514", func() error {
		_, err := api.ExecContext(t.Context(), `INSERT INTO diagnostic_candidate_verification_events
			(request_id,step,process_state,reason,sources,sources_digest,rule_version,round)
			VALUES($1,1,'requested','selected_by_user','[]'::json,$2,'selected/llm-v1',0)`, v1, sessionHex("[]"))
		return err
	})
	if _, err := api.ExecContext(t.Context(), `INSERT INTO diagnostic_candidate_verification_events
		(request_id,step,process_state,reason,sources,sources_digest,rule_version)
		VALUES($1,1,'requested','selected_by_user','[]'::json,$2,'selected/llm-v1')`, v1, sessionHex("[]")); err != nil {
		t.Fatal("v1 event unchanged:", err)
	}

	// 요청 직후: 실행 역할은 요청을 쓰지 못하고, 관리 API는 시작 전 취소만.
	rejected := f.request("llm/v2", "session-request-0002")
	f.reject("runtime writes request step", "23514", func() error {
		_, err := runtime.ExecContext(t.Context(), `INSERT INTO diagnostic_candidate_verification_events
			(request_id,step,process_state,reason,sources,sources_digest,rule_version,round)
			VALUES($1,2,'requested','x','[]'::json,$2,'selected/llm-v2',0)`, rejected, sessionHex("[]"))
		return err
	})
	f.reject("v2 event without round", "23514", func() error {
		_, err := runtime.ExecContext(t.Context(), `INSERT INTO diagnostic_candidate_verification_events
			(request_id,step,process_state,reason,sources,sources_digest,rule_version)
			VALUES($1,2,'checking_stored_evidence','x','[]'::json,$2,'selected/llm-v2')`, rejected, sessionHex("[]"))
		return err
	})
	f.mustEvent(runtime, rejected, "checking_stored_evidence", 0, "", "", "")
	if err := f.hypothesis(runtime, rejected, 1, 1, hypothesisJSON(1)); err != nil {
		t.Fatal(err)
	}
	review, err := f.review(runtime, rejected, 1, 0, 1, "plan_round", profile)
	if err != nil {
		t.Fatal(err)
	}
	f.mustEvent(runtime, rejected, "analysis_ready", 0, "", "", "")
	plan, err := f.plan(api, rejected, 1, 1, review, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	f.mustEvent(api, rejected, "awaiting_approval", 1, "", "", "")
	f.reject("rejected without decision", "23514", func() error {
		_, err := f.event(api, rejected, "rejected", 1, "", "", "")
		return err
	})
	if err := f.decide(api, rejected, 1, plan, "rejected", "operator-a"); err != nil {
		t.Fatal(err)
	}
	f.reject("approved event on rejected decision", "23514", func() error {
		_, err := f.event(api, rejected, "approved", 1, "", "approval-x", "")
		return err
	})
	f.mustEvent(api, rejected, "rejected", 1, "", "", "")
	f.reject("event after rejection", "23514", func() error {
		_, err := f.event(runtime, rejected, "failed", 1, "", "", "")
		return err
	})

	// 계획 만료는 만료 시각 뒤에만 관리 API가 쓴다.
	expiring := f.request("llm/v2", "session-request-0003")
	f.mustEvent(runtime, expiring, "checking_stored_evidence", 0, "", "", "")
	if err := f.hypothesis(runtime, expiring, 1, 1, hypothesisJSON(1)); err != nil {
		t.Fatal(err)
	}
	review, err = f.review(runtime, expiring, 1, 0, 1, "plan_round", profile)
	if err != nil {
		t.Fatal(err)
	}
	f.mustEvent(runtime, expiring, "analysis_ready", 0, "", "", "")
	if _, err := f.plan(api, expiring, 1, 1, review, time.Now().Add(1500*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	f.mustEvent(api, expiring, "awaiting_approval", 1, "", "", "")
	f.reject("plan expiry before deadline", "23514", func() error {
		_, err := f.event(api, expiring, "expired", 1, "", "", "")
		return err
	})
	time.Sleep(1600 * time.Millisecond)
	f.mustEvent(api, expiring, "expired", 1, "", "", "")

	// 모델 호출 중 끊김: 실행 역할이 실패로 끝낸다(다시 보내지 않음). 관리 API는 실패를 쓰지 못한다.
	interrupted := f.request("llm/v2", "session-request-0004")
	f.mustEvent(runtime, interrupted, "checking_stored_evidence", 0, "", "", "")
	f.reject("api writes failure", "23514", func() error {
		_, err := f.event(api, interrupted, "failed", 0, "", "", "")
		return err
	})
	f.mustEvent(runtime, interrupted, "failed", 0, "", "", "")

	// 세션 예산은 시작 때 한 번 예약한다(라운드마다 새로 받지 않음). 시작 전 취소는 관리 API가 쓴다.
	cancelled := f.request("llm/v2", "session-request-0005")
	if _, err := runtime.ExecContext(t.Context(), `INSERT INTO diagnostic_candidate_budget_reservations
		(request_id,task_id,evidence_digest,delegation_ref,installation_digest,requests,model_requests,input_tokens,output_tokens,
		 cost_usd_micros,duration_seconds) VALUES($1,$2,$3,'delegation-session',$4,9,6,1000,1000,10,900)`,
		cancelled, f.task, f.digest, sessionHex("installation")); err != nil {
		t.Fatal("v2 session budget reservation:", err)
	}
	f.mustEvent(api, cancelled, "cancelled", 0, "", "", "")
	f.roles.requireNoRoleFailures(t)
}

// 저장 시각과 결론 값은 호출자가 제공한 필드만 믿으면 세션의 종료 의미가 뒤집힌다.
func TestCandidateSessionExpiryAndVerdictBindingInstalledRoles(t *testing.T) {
	f := newSessionFixture(t)
	api, runtime := f.roles.api, f.roles.runtime
	const profile = 7

	concluding := f.request("llm/v2", "session-binding-conclude")
	f.mustEvent(runtime, concluding, "checking_stored_evidence", 0, "", "", "")
	if err := f.hypothesis(runtime, concluding, 1, 1, hypothesisJSON(1)); err != nil {
		t.Fatal(err)
	}
	digest, err := f.review(runtime, concluding, 1, 0, 1, "conclude", profile)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.ExecContext(t.Context(), `INSERT INTO diagnostic_candidate_verification_verdicts
		(request_id,result,result_digest,profile_id,model_requests,input_tokens,output_tokens,cost_usd_micros)
		VALUES($1,$2::jsonb,$3,$4,0,0,0,0)`, concluding,
		fmt.Sprintf(`{"verdict":"confirmed","review_digest":%q}`, digest), sessionHex(digest), profile); err != nil {
		t.Fatal(err)
	}
	f.reject("completed verdict differs from stored result", "23514", func() error {
		_, err := f.event(runtime, concluding, "completed", 0, "", "", "insufficient")
		return err
	})
	f.mustEvent(runtime, concluding, "completed", 0, "", "", "confirmed")

	expiring := f.request("llm/v2", "session-binding-expiry")
	f.mustEvent(runtime, expiring, "checking_stored_evidence", 0, "", "", "")
	if err := f.hypothesis(runtime, expiring, 1, 1, hypothesisJSON(1)); err != nil {
		t.Fatal(err)
	}
	review, err := f.review(runtime, expiring, 1, 0, 1, "plan_round", profile)
	if err != nil {
		t.Fatal(err)
	}
	f.mustEvent(runtime, expiring, "analysis_ready", 0, "", "", "")
	plan, err := f.plan(api, expiring, 1, 1, review, time.Now().Add(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	f.mustEvent(api, expiring, "awaiting_approval", 1, "", "", "")
	f.reject("future event timestamp expires live plan", "23514", func() error {
		_, err := api.ExecContext(t.Context(), `INSERT INTO diagnostic_candidate_verification_events
			(request_id,step,process_state,reason,sources,sources_digest,rule_version,execution_ref,approval_ref,round,event_at)
			VALUES($1,$2,'expired','session_expired','[]'::json,$3,'selected/llm-v2','','',1,$4)`,
			expiring, f.steps[expiring]+1, sessionHex("[]"), time.Now().Add(time.Hour))
		return err
	})
	time.Sleep(2200 * time.Millisecond)
	f.reject("backdated decision after plan expiry", "23514", func() error {
		_, err := api.ExecContext(t.Context(), `INSERT INTO diagnostic_candidate_verification_round_decisions
			(request_id,round,plan_digest,decision,decided_by,decided_at)
			VALUES($1,1,$2,'approved','operator-a',$3)`, expiring, plan, time.Now().Add(-time.Minute))
		return err
	})
	f.mustEvent(api, expiring, "expired", 1, "", "", "")
	f.roles.requireNoRoleFailures(t)
}

// 승인 행의 미커밋 삽입과 만료 사건이 서로를 못 본 채 함께 확정되면 같은 라운드에 상반된 결론이 남는다.
func TestCandidateSessionConcurrentDecisionAndExpiryInstalledRoles(t *testing.T) {
	f := newSessionFixture(t)
	api, runtime := f.roles.api, f.roles.runtime
	id := f.request("llm/v2", "session-concurrent-expiry")
	f.mustEvent(runtime, id, "checking_stored_evidence", 0, "", "", "")
	if err := f.hypothesis(runtime, id, 1, 1, hypothesisJSON(1)); err != nil {
		t.Fatal(err)
	}
	review, err := f.review(runtime, id, 1, 0, 1, "plan_round", 7)
	if err != nil {
		t.Fatal(err)
	}
	f.mustEvent(runtime, id, "analysis_ready", 0, "", "", "")
	plan, err := f.plan(api, id, 1, 1, review, time.Now().Add(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	f.mustEvent(api, id, "awaiting_approval", 1, "", "", "")

	tx, err := api.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(t.Context(), `INSERT INTO diagnostic_candidate_verification_round_decisions
		(request_id,round,plan_digest,decision,decided_by)
		VALUES($1,1,$2,'approved','operator-a')`, id, plan); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2200 * time.Millisecond)
	f.roles.trace.setStep("expiry racing uncommitted decision")
	f.roles.trace.expect("expiry racing uncommitted decision", "23514")
	done := make(chan error, 1)
	go func() {
		_, err := f.event(api, id, "expired", 1, "", "", "")
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("expiry ran before the pending decision committed: %v", err)
	case <-time.After(250 * time.Millisecond):
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || pg.Code != "23514" {
			t.Fatalf("expiry after approved decision: want 23514, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("expiry remained blocked after the decision committed")
	}
	f.roles.trace.setStep("")
	f.mustEvent(api, id, "approved", 1, "", "approval-concurrent", "")
	f.roles.requireNoRoleFailures(t)
}

func TestCandidateSessionExecutionTaskNotReusedByActiveV1InstalledRoles(t *testing.T) {
	f := newSessionFixture(t)
	api, runtime := f.roles.api, f.roles.runtime
	v2 := f.request("llm/v2", "session-task-reuse-v2")
	f.mustEvent(runtime, v2, "checking_stored_evidence", 0, "", "", "")
	if err := f.hypothesis(runtime, v2, 1, 1, hypothesisJSON(1)); err != nil {
		t.Fatal(err)
	}
	review, err := f.review(runtime, v2, 1, 0, 1, "plan_round", 7)
	if err != nil {
		t.Fatal(err)
	}
	f.mustEvent(runtime, v2, "analysis_ready", 0, "", "", "")
	plan, err := f.plan(api, v2, 1, 1, review, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	f.mustEvent(api, v2, "awaiting_approval", 1, "", "", "")
	if err := f.decide(api, v2, 1, plan, "approved", "operator-a"); err != nil {
		t.Fatal(err)
	}
	approval := f.mustEvent(api, v2, "approved", 1, "", "approval-v2-task", "")
	sharedTask := f.followupTask()
	if err := f.execution(runtime, v2, 1, sharedTask, approval, plan, "run-v2-task"); err != nil {
		t.Fatal(err)
	}

	active := f.request("active/v1", "session-task-reuse-active")
	activeBody := fmt.Sprintf(`{"version":"candidate-active/v1","task_id":%d,"candidate_id":%d,"evidence_digest":%q,"original_run_ref":%q,"target_id":"target-a","target_revision":3}`,
		f.task, f.candidate, f.digest, f.runRef)
	activePlan := sessionHex(activeBody)
	if _, err := api.ExecContext(t.Context(), `INSERT INTO diagnostic_candidate_verification_plans
		(request_id,plan,plan_digest,target_id,target_revision,expires_at)
		VALUES($1,$2::jsonb,$3,'target-a',3,$4)`, active, activeBody, activePlan, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := api.ExecContext(t.Context(), `INSERT INTO diagnostic_candidate_verification_events
		(request_id,step,process_state,reason,sources,sources_digest,rule_version)
		VALUES($1,1,'awaiting_approval','plan_available','[]'::json,$2,'candidate-active/v1')`, active, sessionHex("[]")); err != nil {
		t.Fatal(err)
	}
	if _, err := api.ExecContext(t.Context(), `INSERT INTO diagnostic_candidate_verification_decisions
		(request_id,plan_digest,decision,decided_by)
		VALUES($1,$2,'approved','operator-a')`, active, activePlan); err != nil {
		t.Fatal(err)
	}
	var activeApproval int64
	if err := api.QueryRowContext(t.Context(), `INSERT INTO diagnostic_candidate_verification_events
		(request_id,step,process_state,reason,sources,sources_digest,rule_version,approval_ref)
		VALUES($1,2,'approved','approved','[]'::json,$2,'candidate-active/v1','approval-active-task') RETURNING id`,
		active, sessionHex("[]")).Scan(&activeApproval); err != nil {
		t.Fatal(err)
	}
	insertActive := func(task int64) error {
		_, err := runtime.ExecContext(t.Context(), `INSERT INTO diagnostic_candidate_verification_executions
			(request_id,followup_task_id,approval_event_id,plan_digest,run_ref)
			VALUES($1,$2,$3,$4,'run-active-task')`, active, task, activeApproval, activePlan)
		return err
	}
	f.reject("active v1 reuses v2 followup task", "23514", func() error { return insertActive(sharedTask) })
	if err := insertActive(f.followupTask()); err != nil {
		t.Fatal(err)
	}
	f.roles.requireNoRoleFailures(t)
}
