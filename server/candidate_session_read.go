package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/Autumn-27/artex/candidateverify"
	"github.com/Autumn-27/artex/claimverify"
	"github.com/Autumn-27/artex/db"
)

var ErrCandidateSession = errors.New("candidate_session_unavailable")

// candidateSessionRuleVersion은 llm/v2 사건 규칙 판본이다(저장 경계가 같은 값을 요구한다).
const candidateSessionRuleVersion = "selected/llm-v2"

// candidateSessionActiveStates는 세션 시간 예산이 세는 상태다: 모델 호출 중과 대상 송신·봉인 중. 운영자 대기(승인·답)와
// 실행 시작 대기(approved)는 세지 않는다(승인 대기는 계획 만료가, 답 대기는 아무것도 돌지 않음).
var candidateSessionActiveStates = map[string]bool{"checking_stored_evidence": true, "assessing": true, "running": true, "evidence_ready": true}

// candidateSessionTerminalStates는 뒤에 사건이 올 수 없는 상태다(저장 경계와 같음).
var candidateSessionTerminalStates = map[string]bool{"completed": true, "failed": true, "cancelled": true, "expired": true, "rejected": true}

// candidateSessionTransition은 검토 행에 남기는 프로그램 전이다. 세션 상한은 첫 검토에 고정하고 매 검토에 같이 적어
// 상한 설정이 세션 중에 바뀌어도 기록된 상한으로 진행한다.
type candidateSessionTransition struct {
	claimverify.Transition
	Budget claimverify.Budget `json:"budget"`
	Usage  claimverify.Usage  `json:"usage"`
}

func candidateSessionDigest(v any, limit int) ([]byte, string, error) {
	raw, err := json.Marshal(v)
	if err != nil || len(raw) > limit {
		return nil, "", ErrCandidateSession
	}
	sum := sha256.Sum256(raw)
	return raw, hex.EncodeToString(sum[:]), nil
}

type candidateSessionEvent struct {
	ID           int64
	Step         int
	State        string
	Round        int
	Reason       string
	ExecutionRef string
	Sources      []byte
	At           time.Time
}

type candidateSessionReview struct {
	Seq, Round, HypothesisRevision int
	Next                           string
	TransitionDigest               string
	Transition                     candidateSessionTransition
	ProfileID                      int64
	InputTokens, OutputTokens      int64
	CostMicros                     int64
}

type candidateSessionRound struct {
	Round          int
	Plan           CandidateRoundPlan
	PlanDigest     string
	FollowupTaskID int64
	RunRef         string
	ScopeDigest    string
	// Observations는 봉인된 관찰이다(근거 사건이 있는 라운드만). 실행 도중 끝난 라운드는 비어 있다.
	Observations []candidateverify.StoredObservationV2
}

// CandidateSessionView는 저장 기록에서 다시 만든 세션이다. 모델이 정하는 값은 없다. 읽기만 하며 대상·모델 권한을 주지 않는다.
type CandidateSessionView struct {
	Original   CandidateSelectedContext
	Requester  string
	Events     []candidateSessionEvent
	Reviews    []candidateSessionReview
	Hypothesis *claimverify.Hypothesis
	Answers    []candidateBusinessAnswer
	Rounds     []candidateSessionRound
	roles      map[candidateVerificationSourceRef]claimverify.Role
	rounds     map[candidateVerificationSourceRef]int
}

// Latest는 최신 사건이다.
func (v CandidateSessionView) Latest() candidateSessionEvent {
	if len(v.Events) == 0 {
		return candidateSessionEvent{}
	}
	return v.Events[len(v.Events)-1]
}

func (v CandidateSessionView) latestReview() *candidateSessionReview {
	if len(v.Reviews) == 0 {
		return nil
	}
	return &v.Reviews[len(v.Reviews)-1]
}

// ModelCalls는 모델 호출 상태 사건 수다(저장 경계 diagnostic_candidate_session_model_calls와 같은 계산).
func (v CandidateSessionView) ModelCalls() int {
	n := 0
	for _, e := range v.Events {
		if e.State == "checking_stored_evidence" || e.State == "assessing" {
			n++
		}
	}
	return n
}

// Budget은 첫 검토에 고정한 세션 상한이다. 첫 검토 전이면 거짓이다.
func (v CandidateSessionView) Budget() (claimverify.Budget, bool) {
	if len(v.Reviews) == 0 {
		return claimverify.Budget{}, false
	}
	return v.Reviews[0].Transition.Budget, true
}

// ProfileID는 이 세션 검토가 쓴 모델 설정이다(한 세션은 한 설정으로만 돈다). 첫 검토 전이면 0이다.
func (v CandidateSessionView) ProfileID() int64 {
	if len(v.Reviews) == 0 {
		return 0
	}
	return v.Reviews[0].ProfileID
}

// Usage는 세션 누적 사용량이다. 결과 불명 송신·모델 호출도 쓴 것으로 센다. 대상 요청은 실행 결속이 생긴 라운드 계획의 요청
// 상한 합이다(실제 보낸 수보다 크거나 같음). 시간은 활동 상태에 머문 시간의 합이다(지금 활동 중이면 now까지).
func (v CandidateSessionView) Usage(now time.Time) claimverify.Usage {
	u := claimverify.Usage{Rounds: len(v.Rounds), ModelCalls: v.ModelCalls()}
	for _, r := range v.Rounds {
		u.TargetRequests += r.Plan.MaxRequests
	}
	for _, r := range v.Reviews {
		u.InputTokens += r.InputTokens
		u.OutputTokens += r.OutputTokens
		u.CostMicros += r.CostMicros
	}
	var active time.Duration
	for i, e := range v.Events {
		if !candidateSessionActiveStates[e.State] {
			continue
		}
		end := now
		if i+1 < len(v.Events) {
			end = v.Events[i+1].At
		}
		if end.After(e.At) {
			active += end.Sub(e.At)
		}
	}
	u.ElapsedSeconds = int(math.Ceil(active.Seconds()))
	return u
}

// answered는 지금 가설의 질문 문구와 맞는 답만 센다(게이트 v3과 같은 규칙).
func (v CandidateSessionView) answered() map[int]bool {
	out := map[int]bool{}
	if v.Hypothesis == nil {
		return out
	}
	for _, a := range v.Answers {
		if a.QuestionIndex > 0 && a.QuestionIndex <= len(v.Hypothesis.Questions) && a.Question == v.Hypothesis.Questions[a.QuestionIndex-1] {
			out[a.QuestionIndex] = true
		}
	}
	return out
}

// ModelAnswers는 모델 입력에 싣는 운영자 답이다.
func (v CandidateSessionView) ModelAnswers() []claimverify.Answer {
	answered := v.answered()
	var out []claimverify.Answer
	for _, a := range v.Answers {
		if answered[a.QuestionIndex] {
			out = append(out, claimverify.Answer{Question: a.QuestionIndex, Answer: a.Answer})
		}
	}
	return out
}

// Dropped는 바로 앞 검토가 뺀 행동이다(다음 입력에 사유와 함께 싣는다).
func (v CandidateSessionView) Dropped() []claimverify.DroppedAction {
	if r := v.latestReview(); r != nil {
		return append([]claimverify.DroppedAction(nil), r.Transition.Dropped...)
	}
	return nil
}

// Observations는 엔진이 보는 관찰이다: 원본(라운드 0)과 승인 라운드 계획이 역할을 정한 봉인 관찰.
func (v CandidateSessionView) Observations() []claimverify.Observed {
	var out []claimverify.Observed
	if v.Original.OriginalObservation != nil {
		out = append(out, claimObserved(*v.Original.OriginalObservation, claimverify.RoleOriginal, 0))
	}
	for _, r := range v.Rounds {
		for _, row := range r.Observations {
			ref := sourceRefOf(row)
			out = append(out, claimObserved(row, v.roles[ref], v.rounds[ref]))
		}
	}
	return out
}

// State는 claimverify가 쓰는 세션 상태다.
func (v CandidateSessionView) State(now time.Time) claimverify.SessionState {
	s := claimverify.SessionState{CandidateID: v.Original.Candidate.ID, Round: len(v.Rounds), Observations: v.Observations(),
		Answered: v.answered(), Usage: v.Usage(now), Sent: map[string]int{}}
	if v.Hypothesis != nil {
		h := *v.Hypothesis
		s.Hypothesis = &h
	}
	for _, r := range v.Rounds {
		if len(r.Observations) == 0 {
			continue
		}
		for _, a := range r.Plan.Actions {
			s.Sent[candidateRoundActionKey(a.CandidateLLMPlanAction)]++
		}
	}
	return s
}

// Brief는 후보 원문이다(유형 칸도 데이터로만 준다).
func (v CandidateSessionView) Brief() claimverify.CandidateBrief {
	c := v.Original.Candidate
	return claimverify.CandidateBrief{ID: c.ID, VulnClass: c.VulnClass, Name: c.Name, Summary: c.Summary, Evidence: c.Evidence}
}

// AssessmentContext는 게이트 v3에 넘기는 문맥이다. 가설은 결론을 낸 전이의 것(hypothesis)을 쓴다.
func (v CandidateSessionView) AssessmentContext(hypothesis claimverify.Hypothesis) CandidateAssessmentContext {
	c := CandidateAssessmentContext{Original: v.Original, Answers: v.Answers, EvidenceGate: candidateEvidenceGateV3,
		Session: &CandidateSessionEvidence{Hypothesis: hypothesis, Roles: map[candidateVerificationSourceRef]claimverify.Role{},
			Rounds: map[candidateVerificationSourceRef]int{}}}
	for _, r := range v.Rounds {
		for _, row := range r.Observations {
			ref := sourceRefOf(row)
			c.Followup = append(c.Followup, row)
			c.EvidenceRefs = append(c.EvidenceRefs, ref)
			c.Session.Roles[ref], c.Session.Rounds[ref] = v.roles[ref], v.rounds[ref]
		}
	}
	return c
}

// ReadCandidateSession은 llm/v2 요청의 저장 기록을 읽어 세션을 다시 만든다. 행 사이 결속(가설·검토 digest, 계획 digest, 실행
// 결속, 봉인 관찰과 근거 사건 출처)이 하나라도 어긋나면 오류이고, 그때 세션은 진행하지 않는다.
func ReadCandidateSession(ctx context.Context, pool *sql.DB, requestID int64) (CandidateSessionView, error) {
	original, err := readCandidateSessionOriginal(ctx, pool, requestID)
	if err != nil {
		return CandidateSessionView{}, ErrCandidateSession
	}
	tx, err := pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return CandidateSessionView{}, ErrCandidateSession
	}
	defer tx.Rollback()
	v, err := readCandidateSessionTx(ctx, tx, requestID, original)
	if err != nil || tx.Commit() != nil {
		return CandidateSessionView{}, ErrCandidateSession
	}
	return v, nil
}

func readCandidateSessionTx(ctx context.Context, tx *sql.Tx, requestID int64, original CandidateSelectedContext) (CandidateSessionView, error) {
	v := CandidateSessionView{Original: original, roles: map[candidateVerificationSourceRef]claimverify.Role{}, rounds: map[candidateVerificationSourceRef]int{}}
	var method, digest string
	var taskID, candidateID int64
	if tx.QueryRowContext(ctx, `SELECT method,task_id,candidate_id,original_evidence_digest,requester FROM diagnostic_candidate_verification_requests WHERE id=$1`, requestID).
		Scan(&method, &taskID, &candidateID, &digest, &v.Requester) != nil || method != "llm/v2" || taskID != original.TaskID ||
		candidateID != original.Candidate.ID || digest != original.Candidate.EvidenceDigest {
		return v, ErrCandidateSession
	}
	if err := v.readEvents(ctx, tx, requestID); err != nil {
		return v, err
	}
	if err := v.readHypothesis(ctx, tx, requestID); err != nil {
		return v, err
	}
	if err := v.readReviews(ctx, tx, requestID); err != nil {
		return v, err
	}
	if err := v.readAnswers(ctx, tx, requestID); err != nil {
		return v, err
	}
	if err := v.readRounds(ctx, tx, requestID); err != nil {
		return v, err
	}
	return v, nil
}

func (v *CandidateSessionView) readEvents(ctx context.Context, tx *sql.Tx, requestID int64) error {
	rows, err := tx.QueryContext(ctx, `SELECT id,step,process_state,round,reason,execution_ref,sources::text,rule_version,event_at
FROM diagnostic_candidate_verification_events WHERE request_id=$1 ORDER BY step`, requestID)
	if err != nil {
		return ErrCandidateSession
	}
	defer rows.Close()
	for rows.Next() {
		var e candidateSessionEvent
		var round sql.NullInt64
		var sources, rule string
		if rows.Scan(&e.ID, &e.Step, &e.State, &round, &e.Reason, &e.ExecutionRef, &sources, &rule, &e.At) != nil ||
			!round.Valid || rule != candidateSessionRuleVersion || e.Step != len(v.Events)+1 {
			return ErrCandidateSession
		}
		e.Round, e.Sources = int(round.Int64), []byte(sources)
		v.Events = append(v.Events, e)
	}
	if rows.Err() != nil || len(v.Events) == 0 || v.Events[0].State != "requested" {
		return ErrCandidateSession
	}
	return nil
}

func (v *CandidateSessionView) readHypothesis(ctx context.Context, tx *sql.Tx, requestID int64) error {
	var raw []byte
	var revision int
	var digest string
	err := tx.QueryRowContext(ctx, `SELECT revision,hypothesis,hypothesis_digest FROM diagnostic_candidate_verification_hypotheses
WHERE request_id=$1 ORDER BY revision DESC LIMIT 1`, requestID).Scan(&revision, &raw, &digest)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	var h claimverify.Hypothesis
	if err != nil || strictJSON(raw, &h) != nil || h.Revision != revision {
		return ErrCandidateSession
	}
	if _, sum, err := candidateSessionDigest(h, candidateSessionHypothesisBytes); err != nil || sum != digest {
		return ErrCandidateSession
	}
	v.Hypothesis = &h
	return nil
}

func (v *CandidateSessionView) readReviews(ctx context.Context, tx *sql.Tx, requestID int64) error {
	rows, err := tx.QueryContext(ctx, `SELECT seq,round,hypothesis_revision,next,transition,transition_digest,profile_id,input_tokens,output_tokens,cost_usd_micros
FROM diagnostic_candidate_verification_reviews WHERE request_id=$1 ORDER BY seq`, requestID)
	if err != nil {
		return ErrCandidateSession
	}
	defer rows.Close()
	for rows.Next() {
		var r candidateSessionReview
		var raw []byte
		if rows.Scan(&r.Seq, &r.Round, &r.HypothesisRevision, &r.Next, &raw, &r.TransitionDigest, &r.ProfileID, &r.InputTokens, &r.OutputTokens, &r.CostMicros) != nil ||
			r.Seq != len(v.Reviews)+1 || strictJSON(raw, &r.Transition) != nil || r.Transition.Next != r.Next ||
			r.Transition.Hypothesis.Revision != r.HypothesisRevision || !r.Transition.Budget.Valid() {
			return ErrCandidateSession
		}
		if _, sum, err := candidateSessionDigest(r.Transition, candidateSessionTransitionBytes); err != nil || sum != r.TransitionDigest {
			return ErrCandidateSession
		}
		if len(v.Reviews) > 0 && (r.ProfileID != v.Reviews[0].ProfileID || r.Transition.Budget != v.Reviews[0].Transition.Budget) {
			return ErrCandidateSession
		}
		v.Reviews = append(v.Reviews, r)
	}
	if rows.Err() != nil {
		return ErrCandidateSession
	}
	if (v.Hypothesis == nil) != (len(v.Reviews) == 0) ||
		v.Hypothesis != nil && v.Reviews[len(v.Reviews)-1].HypothesisRevision != v.Hypothesis.Revision {
		return ErrCandidateSession
	}
	return nil
}

func (v *CandidateSessionView) readAnswers(ctx context.Context, tx *sql.Tx, requestID int64) error {
	rows, err := tx.QueryContext(ctx, `SELECT question_index,question_digest,answer,answer_digest,answered_at
FROM diagnostic_candidate_verification_round_answers WHERE request_id=$1 ORDER BY question_index`, requestID)
	if err != nil {
		return ErrCandidateSession
	}
	defer rows.Close()
	for rows.Next() {
		var a candidateBusinessAnswer
		var questionDigest, answerDigest string
		if rows.Scan(&a.QuestionIndex, &questionDigest, &a.Answer, &answerDigest, &a.AnsweredAt) != nil ||
			v.Hypothesis == nil || a.QuestionIndex < 1 || a.QuestionIndex > len(v.Hypothesis.Questions) ||
			candidateTextDigest(a.Answer) != answerDigest {
			return ErrCandidateSession
		}
		a.Question = v.Hypothesis.Questions[a.QuestionIndex-1]
		// 질문 문구는 판본 규칙상 바뀌지 않는다. 다르면 저장 기록이 어긋난 것이다.
		if candidateTextDigest(a.Question) != questionDigest {
			return ErrCandidateSession
		}
		v.Answers = append(v.Answers, a)
	}
	if rows.Err() != nil {
		return ErrCandidateSession
	}
	return nil
}

func (v *CandidateSessionView) readRounds(ctx context.Context, tx *sql.Tx, requestID int64) error {
	rows, err := tx.QueryContext(ctx, `SELECT x.round,x.followup_task_id,x.run_ref,x.scope_digest,x.plan_digest,p.plan,p.plan_digest
FROM diagnostic_candidate_verification_round_executions x
JOIN diagnostic_candidate_verification_round_plans p ON p.request_id=x.request_id AND p.round=x.round
WHERE x.request_id=$1 ORDER BY x.round`, requestID)
	if err != nil {
		return ErrCandidateSession
	}
	var out []candidateSessionRound
	for rows.Next() {
		var r candidateSessionRound
		var planRaw []byte
		var planDigest string
		if rows.Scan(&r.Round, &r.FollowupTaskID, &r.RunRef, &r.ScopeDigest, &r.PlanDigest, &planRaw, &planDigest) != nil ||
			r.Round != len(out)+1 || planDigest != r.PlanDigest || strictJSON(planRaw, &r.Plan) != nil || r.Plan.Round != r.Round {
			rows.Close()
			return ErrCandidateSession
		}
		if sum, err := candidateRoundPlanDigest(r.Plan); err != nil || sum != r.PlanDigest {
			rows.Close()
			return ErrCandidateSession
		}
		out = append(out, r)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return ErrCandidateSession
	}
	for i := range out {
		r := &out[i]
		var evidence *candidateSessionEvent
		for j := range v.Events {
			e := v.Events[j]
			if e.State == "evidence_ready" && e.Round == r.Round {
				if evidence != nil || e.ExecutionRef != r.RunRef {
					return ErrCandidateSession
				}
				evidence = &v.Events[j]
			}
		}
		if evidence == nil {
			continue
		}
		observations, err := readCandidateObservations(ctx, tx, r.FollowupTaskID, r.RunRef)
		if err != nil {
			return ErrCandidateSession
		}
		indexes, sources, err := checkCandidateRoundObservations(ctx, tx, r.Plan, r.FollowupTaskID, r.RunRef, r.ScopeDigest, observations)
		if err != nil {
			return ErrCandidateSession
		}
		raw, err := json.Marshal(candidateVerificationSourceRefs(sources))
		if err != nil || !candidateSessionSourcesEqual(raw, evidence.Sources) {
			return ErrCandidateSession
		}
		r.Observations = observations
		for k, row := range observations {
			ref := sourceRefOf(row)
			if _, dup := v.roles[ref]; dup {
				return ErrCandidateSession
			}
			v.roles[ref], v.rounds[ref] = r.Plan.Actions[indexes[k]].Role, r.Round
		}
	}
	v.Rounds = out
	return nil
}

// candidateSessionSourcesEqual은 근거 사건의 출처(json 칸)가 다시 계산한 출처와 같은지다. json 칸은 원문을 그대로 두므로
// 공백 차이만 정규화해 비교한다.
func candidateSessionSourcesEqual(want, stored []byte) bool {
	var a, b []candidateVerificationSourceRef
	if json.Unmarshal(want, &a) != nil || json.Unmarshal(stored, &b) != nil || len(a) != len(b) {
		return false
	}
	ra, errA := json.Marshal(a)
	rb, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(ra, rb)
}

// checkCandidateRoundObservations는 라운드 실행의 봉인 관찰이 승인 계획과 정확히 맞는지 검사한다(llm/v1 근거 저장과 같은
// 검사): 선택 저장 관찰 형식, 실행 범위 digest, 봉인 확인, 익명 요청 헤더 방식, 정확한 함수·허용·응답·감사 완료, 행동마다
// 관찰 하나(정책 규칙 이름과 요청 조건 대조). 각 관찰이 맞은 행동 순서 번호와 출처를 돌려준다.
func checkCandidateRoundObservations(ctx context.Context, tx *sql.Tx, plan CandidateRoundPlan, followupTaskID int64, runRef, scopeDigest string,
	observations []candidateverify.StoredObservationV2) ([]int, []candidateverify.SourceV2, error) {
	exec := plan.ExecutionPlan()
	if followupTaskID <= 0 || runRef == "" || !candidateVerificationDigest.MatchString(scopeDigest) ||
		len(observations) != len(exec.Actions) || len(observations) < 1 {
		return nil, nil, ErrCandidateExecutionBinding
	}
	var status string
	var paused bool
	var finished sql.NullTime
	if tx.QueryRowContext(ctx, `SELECT status,paused,completed_at FROM tasks WHERE id=$1 AND deleted_at IS NULL`, followupTaskID).
		Scan(&status, &paused, &finished) != nil || status != "done" || !paused || !finished.Valid {
		return nil, nil, ErrCandidateExecutionBinding
	}
	seal, ok, err := db.ReadSealCheck(ctx, tx, followupTaskID, runRef)
	if err != nil || !ok {
		return nil, nil, ErrCandidateExecutionBinding
	}
	matched := make([]bool, len(exec.Actions))
	indexes := make([]int, 0, len(observations))
	sources := make([]candidateverify.SourceV2, 0, len(observations))
	for _, row := range observations {
		obs := row.Source.Observation
		if !candidateverify.ValidSelectedStoredObservation(followupTaskID, runRef, row) || row.Source.ScopeDigest != scopeDigest ||
			!selectedObservationSealed(row, seal) || !selectedPlanObservationMatches(exec, row) ||
			!obs.ExactFunction || obs.Decision != "allowed" || !obs.ResponseComplete || !obs.AuditComplete || obs.RuleRef == "" {
			return nil, nil, ErrCandidateExecutionBinding
		}
		found := -1
		for i, action := range exec.Actions {
			if !matched[i] && obs.RuleRef == fmt.Sprintf("candidate-llm-%d", i+1) && selectedActionMatchesObservation(action, obs) {
				found = i
				break
			}
		}
		if found < 0 {
			return nil, nil, ErrCandidateExecutionBinding
		}
		matched[found] = true
		indexes = append(indexes, found)
		sources = append(sources, row.Source)
	}
	return indexes, sources, nil
}

const (
	// 저장 표 CHECK와 같은 크기 상한이다.
	candidateSessionHypothesisBytes = 16 << 10
	candidateSessionProposalBytes   = 32 << 10
	candidateSessionTransitionBytes = 32 << 10
)
