package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/Autumn-27/artex/candidateverify"
	"github.com/Autumn-27/artex/claimverify"
	"github.com/Autumn-27/artex/diagnosisprep"
)

// 세션이 실패로 끝난 고정 사유다(사건 reason, 128자 이내).
const (
	CandidateSessionModelInterrupted = "session_model_interrupted"
	CandidateSessionModelTimeout     = "session_model_timeout"
	CandidateSessionModelUnavailable = "session_model_unavailable"
	CandidateSessionOutputInvalid    = "session_model_output_invalid"
	CandidateSessionProposalRejected = "session_proposal_rejected"
	CandidateSessionStateUnavailable = "session_state_unavailable"
	CandidateSessionScopeChanged     = "session_scope_changed"
)

var (
	// ErrCandidateSessionMoved는 세션이 이 일꾼 밖에서 이미 다음 상태(취소 등)로 갔다는 뜻이다. 실패를 새로 쓰지 않는다.
	ErrCandidateSessionMoved = errors.New("candidate_session_moved")
	// ErrCandidateSessionBoundary는 현재 후보가 E③·접근통제 경계 밖으로 옮겨졌다는 뜻이다. 상태 자체는 아직 진행 중이므로 실패 사건으로 닫는다.
	ErrCandidateSessionBoundary = errors.New(CandidateSessionScopeChanged)
	// ErrCandidateSessionOutput은 모델 출력이 제안 형식이 아니라는 뜻이다(다시 묻지 않고 실패로 끝냄).
	ErrCandidateSessionOutput = errors.New(CandidateSessionOutputInvalid)
	// ErrCandidateSessionProposal은 제안이 판본·결속 규칙을 어겼다는 뜻이다(다시 묻지 않고 실패로 끝냄).
	ErrCandidateSessionProposal = errors.New(CandidateSessionProposalRejected)
)

const candidateSessionEmptySources = "4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945"

// CandidateSessionStep은 방금 쓴 모델 호출 상태 사건이다. 모델 송신 직전 확인과 결과 저장이 이 사건이 아직 최신인지 본다.
type CandidateSessionStep struct {
	RequestID    int64
	Step         int
	State        string
	Round        int
	ExecutionRef string
}

func lockCandidateSessionLatest(ctx context.Context, tx *sql.Tx, requestID int64) (candidateSessionEvent, string, error) {
	var e candidateSessionEvent
	var method string
	var round sql.NullInt64
	err := tx.QueryRowContext(ctx, `SELECT q.method,e.id,e.step,e.process_state,e.round,e.execution_ref FROM diagnostic_candidate_verification_requests q
JOIN LATERAL (SELECT id,step,process_state,round,execution_ref FROM diagnostic_candidate_verification_events WHERE request_id=q.id ORDER BY step DESC LIMIT 1) e ON true
WHERE q.id=$1 FOR UPDATE OF q`, requestID).Scan(&method, &e.ID, &e.Step, &e.State, &round, &e.ExecutionRef)
	if err != nil || method != "llm/v2" || !round.Valid {
		return e, "", ErrCandidateSession
	}
	e.Round = int(round.Int64)
	return e, method, nil
}

func insertCandidateSessionEvent(ctx context.Context, tx *sql.Tx, requestID int64, step int, state, reason string, round int, executionRef string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO diagnostic_candidate_verification_events
(request_id,step,process_state,reason,sources,sources_digest,rule_version,execution_ref,round)
VALUES($1,$2,$3,$4,'[]'::json,$5,$6,$7,$8)`, requestID, step, state, reason, candidateSessionEmptySources, candidateSessionRuleVersion, executionRef, round)
	return err
}

// BeginCandidateSessionStep은 모델 호출 상태 사건을 쓴다. 처음 저장 근거 검토(requested 뒤), 라운드 근거 검토(evidence_ready 뒤),
// 운영자 답 뒤 재검토(await_operator 검토에 묶인 답이 있을 때)만 된다. 그 밖이면 아무것도 쓰지 않는다.
func BeginCandidateSessionStep(ctx context.Context, pool *sql.DB, requestID int64) (CandidateSessionStep, error) {
	if ctx == nil || ctx.Err() != nil || pool == nil || requestID <= 0 {
		return CandidateSessionStep{}, ErrCandidateSession
	}
	tx, err := pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return CandidateSessionStep{}, ErrCandidateSession
	}
	defer tx.Rollback()
	latest, _, err := lockCandidateSessionLatest(ctx, tx, requestID)
	if err != nil {
		return CandidateSessionStep{}, err
	}
	next := CandidateSessionStep{RequestID: requestID, Step: latest.Step + 1, Round: latest.Round}
	reason := "session_review"
	switch latest.State {
	case "requested":
		if latest.Step != 1 || latest.Round != 0 {
			return CandidateSessionStep{}, ErrCandidateSession
		}
		next.State, reason = "checking_stored_evidence", "stored_evidence_review"
	case "evidence_ready":
		next.State, next.ExecutionRef = "assessing", latest.ExecutionRef
	case "analysis_ready":
		var reviewNext string
		var answered bool
		if tx.QueryRowContext(ctx, `SELECT r.next,EXISTS (SELECT 1 FROM diagnostic_candidate_verification_round_answers a WHERE a.request_id=r.request_id AND a.review_seq=r.seq)
FROM diagnostic_candidate_verification_reviews r WHERE r.request_id=$1 ORDER BY r.seq DESC LIMIT 1`, requestID).Scan(&reviewNext, &answered) != nil ||
			reviewNext != claimverify.NextAwaitOperator || !answered {
			return CandidateSessionStep{}, ErrCandidateSessionMoved
		}
		next.State, reason = "assessing", "operator_answer_review"
	default:
		return CandidateSessionStep{}, ErrCandidateSessionMoved
	}
	if insertCandidateSessionEvent(ctx, tx, requestID, next.Step, next.State, reason, next.Round, next.ExecutionRef) != nil || tx.Commit() != nil {
		return CandidateSessionStep{}, ErrCandidateSession
	}
	return next, nil
}

// CandidateSessionCurrent는 그 모델 호출 상태가 아직 최신인지다(모델 송신 직전 확인).
func CandidateSessionCurrent(ctx context.Context, pool *sql.DB, step CandidateSessionStep) error {
	var latest int
	var state string
	if ctx == nil || pool == nil || step.RequestID <= 0 {
		return ErrCandidateSession
	}
	tx, err := pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return ErrCandidateSession
	}
	defer tx.Rollback()
	if err := tx.QueryRowContext(ctx, `SELECT step,process_state FROM diagnostic_candidate_verification_events
WHERE request_id=$1 ORDER BY step DESC LIMIT 1`, step.RequestID).Scan(&latest, &state); err != nil {
		return ErrCandidateSession
	}
	if latest != step.Step || state != step.State {
		return ErrCandidateSessionMoved
	}
	if err := candidateSessionModelBoundaryCurrent(ctx, tx, step.RequestID); err != nil {
		return err
	}
	if tx.Commit() != nil {
		return ErrCandidateSession
	}
	return nil
}

// 모델 송신·결론 저장에는 현재 후보 경계를 다시 적용한다. 이력 재구성은 과거 기록을 읽을 수 있어야 하므로 이 검사는 실행
// 경계에만 둔다.
func candidateSessionModelBoundaryCurrent(ctx context.Context, tx *sql.Tx, requestID int64) error {
	original, err := readCandidateSessionOriginalTx(ctx, tx, requestID)
	if err != nil {
		return ErrCandidateSession
	}
	candidate := original.Candidate
	linkedE3, err := candidateClaimedByE3(ctx, tx, original.TaskID, candidate.ID)
	if err != nil {
		return ErrCandidateSession
	}
	if ownershipIDORCandidate(candidate) || CandidateAccessPolicyKind(candidate) != "" || linkedE3 {
		return ErrCandidateSessionBoundary
	}
	return nil
}

const candidateSessionVerdictV1 = "selected/session-verdict-v1"

// CandidateSessionVerdict는 세션 결론이다. 판정은 모델 권고이고(E③ 확정 아님) 게이트 v3과 결론 출처 검사를 모두 지나야
// 결정적 값이 남는다. BlockedReason은 프로그램이 모델 결론을 판단 불가로 바꾸거나 세션을 끝낸 고정 사유다.
type CandidateSessionVerdict struct {
	Version              string                           `json:"version"`
	CandidateID          int64                            `json:"candidate_id"`
	ReviewDigest         string                           `json:"review_digest"`
	Verdict              string                           `json:"verdict"`
	ModelVerdict         string                           `json:"model_verdict"`
	BlockedReason        string                           `json:"blocked_reason,omitempty"`
	Claim                string                           `json:"claim"`
	NormalExplanation    string                           `json:"normal_explanation"`
	Reason               string                           `json:"reason"`
	Limitations          string                           `json:"limitations"`
	Remediation          string                           `json:"remediation"`
	VerificationCriteria string                           `json:"verification_criteria"`
	Sources              []candidateVerificationSourceRef `json:"sources"`
	EvidenceGate         string                           `json:"evidence_gate"`
	EvidenceReview       *CandidateEvidenceReview         `json:"evidence_review,omitempty"`
}

// candidateSessionVerdictBytes는 판정 표 CHECK(octet_length ≤ 16384)와 같다.
const candidateSessionVerdictBytes = 16 << 10

// CandidateSessionOutcome은 모델 호출 하나의 프로그램 결과다(저장 전).
type CandidateSessionOutcome struct {
	Proposal   claimverify.RoundProposal
	Transition candidateSessionTransition
	Verdict    *CandidateSessionVerdict
}

// Next는 프로그램이 정한 다음 단계다.
func (o CandidateSessionOutcome) Next() string { return o.Transition.Next }

// DecideCandidateSessionStep은 모델 출력을 해석·검사해 다음 단계를 정한다(저장 없음). view는 이번 모델 호출 사건을 쓴 뒤 읽은
// 세션이라 사용량에 이번 호출이 들어 있다. 그래서 Decide의 예산 검사가 다음 검토 호출을 늘 남겨 둔다.
func DecideCandidateSessionStep(view CandidateSessionView, raw []byte, budget claimverify.Budget, scope CandidateSessionScope, now time.Time) (CandidateSessionOutcome, error) {
	proposal, err := claimverify.ParseRoundProposal(raw, view.Original.Candidate.ID)
	if err != nil {
		return CandidateSessionOutcome{}, ErrCandidateSessionOutput
	}
	state := view.State(now)
	t, err := claimverify.Decide(state, proposal, budget)
	if err != nil {
		return CandidateSessionOutcome{}, ErrCandidateSessionProposal
	}
	// 라운드를 계획할 수 없는 원본(관찰 없음, 9칸-2a 계정 붙음)은 다음 라운드 대신 판단 불가로 끝낸다. 익명 실행으로 대신하지
	// 않는다(저장 근거만으로 낸 결론은 그대로 받는다).
	if blocked := candidateSessionPlanBlocked(view.Original); t.Next == claimverify.NextPlanRound && blocked != "" {
		t.Next, t.Reason, t.Actions = claimverify.NextConclude, blocked, nil
		t.Conclusion = &claimverify.Conclusion{Verdict: claimverify.VerdictInsufficient, Reason: blocked,
			NormalExplanation: t.Hypothesis.NormalHypothesis, Limitations: proposal.Limitations, Sources: []claimverify.Ref{}}
	}
	// 지금 대상 범위 밖 행동은 검토 단계에서 빼고 사유를 전이에 남긴다. 다음 모델 입력이 그 사유를 보고 범위 안에서 다시 제안한다.
	// 다 빠지면 엔진의 쓸 행동 없음 규칙처럼 판단 불가로 끝낸다(같은 검토에서 모델을 다시 부르지 않는다: 호출 하나 = 검토 하나).
	if t.Next == claimverify.NextPlanRound {
		var kept []claimverify.ProposedAction
		for _, a := range t.Actions {
			if scope.allows(a) {
				kept = append(kept, a)
				continue
			}
			for i := range proposal.Actions {
				if proposal.Actions[i].Key() == a.Key() {
					t.Dropped = append(t.Dropped, claimverify.DroppedAction{Index: i, Reason: ReasonActionOutsideScope})
					break
				}
			}
		}
		t.Actions = kept
		if len(t.Actions) == 0 {
			t.Next, t.Reason = claimverify.NextConclude, ReasonActionOutsideScope
			t.Conclusion = &claimverify.Conclusion{Verdict: claimverify.VerdictInsufficient, Reason: ReasonActionOutsideScope,
				NormalExplanation: t.Hypothesis.NormalHypothesis, Limitations: proposal.Limitations, Sources: []claimverify.Ref{}}
		}
	}
	out := CandidateSessionOutcome{Proposal: proposal, Transition: candidateSessionTransition{Transition: t, Budget: budget, Usage: state.Usage}}
	if t.Next != claimverify.NextConclude {
		return out, nil
	}
	if t.Conclusion == nil {
		return CandidateSessionOutcome{}, ErrCandidateSessionProposal
	}
	_, digest, err := candidateSessionDigest(out.Transition, candidateSessionTransitionBytes)
	if err != nil {
		return CandidateSessionOutcome{}, ErrCandidateSessionProposal
	}
	verdict, err := candidateSessionVerdict(view, t, digest)
	if err != nil {
		return CandidateSessionOutcome{}, err
	}
	out.Verdict = &verdict
	return out, nil
}

// candidateSessionVerdict는 모델 결론에 게이트 v3(비교·v2 검사·사실 검토)과 결론 출처 검사(원본·재현 인용)를 적용한다. 둘 중
// 하나라도 막으면 판단 불가와 그 사유다. 어느 쪽도 허용을 더하지 못한다.
func candidateSessionVerdict(view CandidateSessionView, t claimverify.Transition, reviewDigest string) (CandidateSessionVerdict, error) {
	c := *t.Conclusion
	out := CandidateSessionVerdict{Version: candidateSessionVerdictV1, CandidateID: view.Original.Candidate.ID, ReviewDigest: reviewDigest,
		Verdict: c.Verdict, ModelVerdict: c.Verdict, BlockedReason: t.Reason, Claim: t.Hypothesis.Claim, NormalExplanation: c.NormalExplanation,
		Reason: c.Reason, Limitations: c.Limitations, Remediation: c.Remediation, VerificationCriteria: c.VerificationCriteria,
		Sources: []candidateVerificationSourceRef{}, EvidenceGate: candidateEvidenceGateV3}
	for _, ref := range c.Sources {
		out.Sources = append(out.Sources, candidateVerificationSourceRef{CallRef: ref.CallRef, AttemptRef: ref.AttemptRef, ObservationDigest: ref.ObservationDigest})
	}
	if c.Verdict != claimverify.VerdictInsufficient {
		gate := view.AssessmentContext(t.Hypothesis)
		review := reviewCandidateEvidence(gate)
		if review == nil || review.Facts == nil {
			return CandidateSessionVerdict{}, ErrCandidateSession
		}
		out.EvidenceReview = review
		verdict, reason := claimverify.GateConclusion(c, *review.Facts, candidateSessionObservations(gate))
		switch {
		case verdict != c.Verdict:
			out.Verdict, out.BlockedReason = claimverify.VerdictInsufficient, reason
		case c.Verdict == claimverify.VerdictConfirmed && !review.ConfirmAllowed:
			out.Verdict, out.BlockedReason = claimverify.VerdictInsufficient, review.ConfirmReason
		case c.Verdict == claimverify.VerdictNegative && !review.NegativeAllowed:
			out.Verdict, out.BlockedReason = claimverify.VerdictInsufficient, review.NegativeReason
		}
	}
	raw, err := json.Marshal(out)
	if err == nil && len(raw) > candidateSessionVerdictBytes && out.EvidenceReview != nil {
		// 사실 검토는 검토 행 전이에도 있다. 판정 행이 상한을 넘으면 게이트 결론만 남긴다.
		trimmed := *out.EvidenceReview
		trimmed.Facts, trimmed.Comparisons = nil, []candidateEvidenceComparison{}
		out.EvidenceReview = &trimmed
		raw, err = json.Marshal(out)
	}
	if err != nil || len(raw) > candidateSessionVerdictBytes {
		return CandidateSessionVerdict{}, ErrCandidateSession
	}
	return out, nil
}

// CandidateSessionModelRequestsLeft는 세션 설치 예산 예약에서 아직 쓰지 않은 모델 요청 수다(예약 − 검토 행 model_requests 합).
// 단계 예산이 이 값을 넘지 않아야 429 뒤 다시 보낸 요청이 예약 밖으로 나가지 않는다. 예약이 없으면 오류다.
func CandidateSessionModelRequestsLeft(ctx context.Context, pool *sql.DB, requestID int64) (int64, error) {
	if ctx == nil || ctx.Err() != nil || pool == nil || requestID <= 0 {
		return 0, ErrCandidateSession
	}
	var reserved, used int64
	if pool.QueryRowContext(ctx, `SELECT b.model_requests,
COALESCE((SELECT sum(model_requests) FROM diagnostic_candidate_verification_reviews WHERE request_id=$1),0)
FROM diagnostic_candidate_budget_reservations b WHERE b.request_id=$1`, requestID).Scan(&reserved, &used) != nil || used < 0 || reserved < used {
		return 0, ErrCandidateSession
	}
	return reserved - used, nil
}

// CompleteCandidateSessionStep은 모델 단계 하나의 결과를 트랜잭션 하나로 저장한다: (바뀐 경우) 가설 판본 → 검토(모델 출력·전이·
// 사용량) → 결론이면 판정과 완료 사건, 아니면 분석 준비 사건. 그 사이 세션이 다른 상태로 갔으면(취소 등) 쓰지 않는다. 설치 예산
// 예약을 넘는 누적 사용량이면 저장하지 않는다.
func CompleteCandidateSessionStep(ctx context.Context, pool *sql.DB, step CandidateSessionStep, out CandidateSessionOutcome,
	profileID int64, usage diagnosisprep.ModelUsage) error {
	if ctx == nil || ctx.Err() != nil || pool == nil || step.RequestID <= 0 || profileID <= 0 ||
		!usage.UsageKnown || usage.Requests < 1 || usage.Requests > CandidateSessionStepModelRequests || usage.InputTokens < 0 || usage.OutputTokens < 0 || usage.CostUSDMicros < 0 ||
		(out.Transition.Next == claimverify.NextConclude) != (out.Verdict != nil) {
		return ErrCandidateSession
	}
	proposalRaw, proposalDigest, err := candidateSessionDigest(out.Proposal, candidateSessionProposalBytes)
	if err != nil {
		return err
	}
	transitionRaw, transitionDigest, err := candidateSessionDigest(out.Transition, candidateSessionTransitionBytes)
	if err != nil {
		return err
	}
	hypothesisRaw, hypothesisDigest, err := candidateSessionDigest(out.Transition.Hypothesis, candidateSessionHypothesisBytes)
	if err != nil {
		return err
	}
	tx, err := pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return ErrCandidateSession
	}
	defer tx.Rollback()
	latest, _, err := lockCandidateSessionLatest(ctx, tx, step.RequestID)
	if err != nil {
		return err
	}
	if latest.Step != step.Step || latest.State != step.State || latest.Round != step.Round {
		return ErrCandidateSessionMoved
	}
	// 모델 호출 중 E③ 결속·후보 종류가 바뀌었으면 출력과 결론을 저장하지 않는다.
	if err := candidateSessionModelBoundaryCurrent(ctx, tx, step.RequestID); err != nil {
		return err
	}
	var calls, reviews, currentRevision int
	var usedRequests, usedInput, usedOutput, usedCost int64
	var reservedRequests, reservedInput, reservedOutput, reservedCost int64
	// 단계 하나가 제공자 요청을 둘까지 쓸 수 있어(429 뒤 다시 보내기) 요청 수는 검토 수가 아니라 검토 행 model_requests 합으로
	// 예약과 견준다.
	if tx.QueryRowContext(ctx, `SELECT diagnostic_candidate_session_model_calls($1),
(SELECT count(*) FROM diagnostic_candidate_verification_reviews WHERE request_id=$1),
COALESCE((SELECT max(revision) FROM diagnostic_candidate_verification_hypotheses WHERE request_id=$1),0),
COALESCE((SELECT sum(model_requests) FROM diagnostic_candidate_verification_reviews WHERE request_id=$1),0),
COALESCE((SELECT sum(input_tokens) FROM diagnostic_candidate_verification_reviews WHERE request_id=$1),0),
COALESCE((SELECT sum(output_tokens) FROM diagnostic_candidate_verification_reviews WHERE request_id=$1),0),
COALESCE((SELECT sum(cost_usd_micros) FROM diagnostic_candidate_verification_reviews WHERE request_id=$1),0),
b.model_requests,b.input_tokens,b.output_tokens,b.cost_usd_micros
FROM diagnostic_candidate_budget_reservations b WHERE b.request_id=$1`, step.RequestID).
		Scan(&calls, &reviews, &currentRevision, &usedRequests, &usedInput, &usedOutput, &usedCost, &reservedRequests, &reservedInput, &reservedOutput, &reservedCost) != nil ||
		calls != reviews+1 || int64(calls) > reservedRequests || usedRequests+usage.Requests > reservedRequests || usedInput+usage.InputTokens > reservedInput ||
		usedOutput+usage.OutputTokens > reservedOutput || usedCost+usage.CostUSDMicros > reservedCost {
		return ErrCandidateSession
	}
	revision := out.Transition.Hypothesis.Revision
	if revision != currentRevision && revision != currentRevision+1 {
		return ErrCandidateSession
	}
	if revision == currentRevision+1 {
		if _, err := tx.ExecContext(ctx, `INSERT INTO diagnostic_candidate_verification_hypotheses(request_id,revision,review_seq,hypothesis,hypothesis_digest)
VALUES($1,$2,$3,$4::jsonb,$5)`, step.RequestID, revision, calls, hypothesisRaw, hypothesisDigest); err != nil {
			return ErrCandidateSession
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO diagnostic_candidate_verification_reviews
(request_id,seq,round,hypothesis_revision,proposal,proposal_digest,transition,transition_digest,next,profile_id,model_requests,input_tokens,output_tokens,cost_usd_micros)
VALUES($1,$2,$3,$4,$5::jsonb,$6,$7::jsonb,$8,$9,$10,$11,$12,$13,$14)`, step.RequestID, calls, step.Round, revision, proposalRaw, proposalDigest,
		transitionRaw, transitionDigest, out.Transition.Next, profileID, usage.Requests, usage.InputTokens, usage.OutputTokens, usage.CostUSDMicros); err != nil {
		return ErrCandidateSession
	}
	if out.Verdict == nil {
		if insertCandidateSessionEvent(ctx, tx, step.RequestID, step.Step+1, "analysis_ready", out.Transition.Next, step.Round, "") != nil {
			return ErrCandidateSession
		}
		return tx.Commit()
	}
	if out.Verdict.ReviewDigest != transitionDigest {
		return ErrCandidateSession
	}
	verdictRaw, verdictDigest, err := candidateSessionDigest(out.Verdict, candidateSessionVerdictBytes)
	if err != nil {
		return err
	}
	sourcesRaw, err := json.Marshal(out.Verdict.Sources)
	if err != nil || len(sourcesRaw) > 16<<10 {
		return ErrCandidateSession
	}
	sourcesSum := sha256.Sum256(sourcesRaw)
	if _, err := tx.ExecContext(ctx, `INSERT INTO diagnostic_candidate_verification_verdicts
(request_id,result,result_digest,profile_id,model_requests,input_tokens,output_tokens,cost_usd_micros)
VALUES($1,$2::jsonb,$3,$4,0,0,0,0)`, step.RequestID, verdictRaw, verdictDigest, profileID); err != nil {
		return ErrCandidateSession
	}
	reason := "session_concluded"
	if out.Verdict.BlockedReason != "" && len(out.Verdict.BlockedReason) <= 128 {
		reason = out.Verdict.BlockedReason
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO diagnostic_candidate_verification_events
(request_id,step,process_state,verdict,reason,sources,sources_digest,rule_version,execution_ref,round)
VALUES($1,$2,'completed',$3,$4,$5,$6,$7,$8,$9)`, step.RequestID, step.Step+1, out.Verdict.Verdict, reason, sourcesRaw,
		hex.EncodeToString(sourcesSum[:]), candidateSessionRuleVersion, step.ExecutionRef, step.Round); err != nil {
		return ErrCandidateSession
	}
	return tx.Commit()
}

// EndCandidateSession은 실행 역할의 끝 사건(failed·cancelled·expired)을 쓴다. expectStep이 양수면 최신 사건이 그 단계일 때만
// 쓴다(다른 일꾼이나 관리 API가 이미 옮긴 세션을 덮지 않음). 이미 끝난 세션이면 아무것도 쓰지 않는다.
func EndCandidateSession(ctx context.Context, pool *sql.DB, requestID int64, expectStep int, state, reason string) error {
	if ctx == nil || pool == nil || requestID <= 0 || reason == "" || len(reason) > 128 ||
		state != "failed" && state != "cancelled" && state != "expired" {
		return ErrCandidateSession
	}
	tx, err := pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return ErrCandidateSession
	}
	defer tx.Rollback()
	latest, _, err := lockCandidateSessionLatest(ctx, tx, requestID)
	if err != nil {
		return err
	}
	if candidateSessionTerminalStates[latest.State] || expectStep > 0 && latest.Step != expectStep {
		return tx.Commit()
	}
	if insertCandidateSessionEvent(ctx, tx, requestID, latest.Step+1, state, reason, latest.Round, latest.ExecutionRef) != nil {
		return ErrCandidateSession
	}
	return tx.Commit()
}

// BindCandidateRoundExecution은 승인 라운드의 새 후속 task 결속과 실행 사건(running)을 쓴다. 부르는 쪽은 요청 행을 잠그고
// ReadApprovedCandidateRoundPlan으로 읽은 같은 트랜잭션을 넘긴다. 커밋은 부르는 쪽이 한다.
func BindCandidateRoundExecution(ctx context.Context, tx *sql.Tx, requestID int64, approval CandidateRoundApproval, followupTaskID int64,
	planDigest, runRef, scopeDigest string) error {
	if ctx == nil || tx == nil || requestID <= 0 || approval.Round < 1 || approval.ApprovalEventID <= 0 || followupTaskID <= 0 ||
		!candidateVerificationDigest.MatchString(planDigest) || runRef == "" || !candidateVerificationDigest.MatchString(scopeDigest) {
		return ErrCandidateExecutionBinding
	}
	var step int
	var state string
	var eventID int64
	if tx.QueryRowContext(ctx, `SELECT id,step,process_state FROM diagnostic_candidate_verification_events WHERE request_id=$1 ORDER BY step DESC LIMIT 1`, requestID).
		Scan(&eventID, &step, &state) != nil || eventID != approval.ApprovalEventID || state != "approved" {
		return ErrCandidateExecutionBinding
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO diagnostic_candidate_verification_round_executions
(request_id,round,followup_task_id,approval_event_id,plan_digest,run_ref,scope_digest) VALUES($1,$2,$3,$4,$5,$6,$7)`,
		requestID, approval.Round, followupTaskID, approval.ApprovalEventID, planDigest, runRef, scopeDigest); err != nil {
		return ErrCandidateExecutionBinding
	}
	if insertCandidateSessionEvent(ctx, tx, requestID, step+1, "running", "execution_started", approval.Round, runRef) != nil {
		return ErrCandidateExecutionBinding
	}
	return nil
}

// CompleteCandidateSessionEvidence는 라운드 실행의 봉인·감사된 E² 관찰만 저장하고 근거 사건(evidence_ready)을 쓴다. 판정을
// 만들지 않는다. 검사는 llm/v1 근거 저장과 같다(checkCandidateRoundObservations).
func CompleteCandidateSessionEvidence(ctx context.Context, pool *sql.DB, requestID, followupTaskID int64, planDigest, runRef string,
	observations []candidateverify.StoredObservationV2) error {
	if ctx == nil || ctx.Err() != nil || pool == nil || requestID <= 0 || followupTaskID <= 0 || !candidateVerificationDigest.MatchString(planDigest) ||
		runRef == "" || len(observations) < 1 || len(observations) > candidateRoundMaxActions {
		return ErrCandidateExecutionBinding
	}
	tx, err := pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return ErrCandidateExecutionBinding
	}
	defer tx.Rollback()
	latest, _, err := lockCandidateSessionLatest(ctx, tx, requestID)
	if err != nil || latest.State != "running" || latest.ExecutionRef != runRef {
		return ErrCandidateExecutionBinding
	}
	var taskID, candidateID, evidenceVersion, explorationID int64
	var evidenceDigest, originalRun, storedDigest, scopeDigest, reviewDigest, decision string
	var planJSON []byte
	if tx.QueryRowContext(ctx, `SELECT q.task_id,q.candidate_id,q.original_evidence_version,q.original_evidence_digest,q.original_run_ref,
p.plan,p.plan_digest,x.scope_digest,r.transition_digest,d.decision,t.exploration_id
FROM diagnostic_candidate_verification_requests q
JOIN diagnostic_candidate_verification_round_executions x ON x.request_id=q.id AND x.round=$2 AND x.run_ref=$3 AND x.followup_task_id=$4
JOIN diagnostic_candidate_verification_round_plans p ON p.request_id=q.id AND p.round=x.round AND p.plan_digest=x.plan_digest
JOIN diagnostic_candidate_verification_round_decisions d ON d.request_id=q.id AND d.round=x.round AND d.plan_digest=p.plan_digest
JOIN diagnostic_candidate_verification_reviews r ON r.request_id=q.id AND r.seq=p.review_seq
JOIN tasks t ON t.id=q.task_id AND t.deleted_at IS NULL
WHERE q.id=$1`, requestID, latest.Round, runRef, followupTaskID).Scan(&taskID, &candidateID, &evidenceVersion, &evidenceDigest, &originalRun,
		&planJSON, &storedDigest, &scopeDigest, &reviewDigest, &decision, &explorationID) != nil || storedDigest != planDigest || decision != "approved" {
		return ErrCandidateExecutionBinding
	}
	var plan CandidateRoundPlan
	if strictJSON(planJSON, &plan) != nil || plan.TaskID != taskID || plan.CandidateID != candidateID || plan.EvidenceDigest != evidenceDigest ||
		plan.OriginalRunRef != originalRun || plan.Round != latest.Round || plan.ReviewDigest != reviewDigest {
		return ErrCandidateExecutionBinding
	}
	if digest, err := candidateRoundPlanDigest(plan); err != nil || digest != planDigest {
		return ErrCandidateExecutionBinding
	}
	if err := candidateSessionOriginalCurrent(ctx, tx, explorationID, taskID, candidateID, evidenceVersion, evidenceDigest, originalRun); err != nil {
		return err
	}
	// 관찰을 먼저 검사하고(봉인·결속) 저장한 뒤 같은 트랜잭션에서 다시 읽어 같은지 본다.
	if _, _, err := checkCandidateRoundObservations(ctx, tx, plan, followupTaskID, runRef, scopeDigest, observations); err != nil {
		return err
	}
	if storeCandidateObservations(ctx, tx, followupTaskID, runRef, observations) != nil {
		return ErrCandidateExecutionBinding
	}
	stored, err := readCandidateObservations(ctx, tx, followupTaskID, runRef)
	if err != nil {
		return ErrCandidateExecutionBinding
	}
	_, sources, err := checkCandidateRoundObservations(ctx, tx, plan, followupTaskID, runRef, scopeDigest, stored)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(candidateVerificationSourceRefs(sources))
	if err != nil || len(raw) > 16<<10 {
		return ErrCandidateExecutionBinding
	}
	sum := sha256.Sum256(raw)
	if _, err := tx.ExecContext(ctx, `INSERT INTO diagnostic_candidate_verification_events
(request_id,step,process_state,reason,sources,sources_digest,rule_version,execution_ref,round)
VALUES($1,$2,'evidence_ready','sealed_observations_available',$3,$4,$5,$6,$7)`, requestID, latest.Step+1, raw, hex.EncodeToString(sum[:]),
		candidateSessionRuleVersion, runRef, latest.Round); err != nil {
		return ErrCandidateExecutionBinding
	}
	return tx.Commit()
}
