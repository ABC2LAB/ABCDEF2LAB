package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/candidateverify"
	"github.com/Autumn-27/artex/claimverify"
	"github.com/Autumn-27/artex/diagnosisprep"
)

func roundPlanScope(now time.Time) (diagnosisprep.Input, diagnosisprep.Scope, diagnosisprep.ProductTarget) {
	input := diagnosisprep.Input{TargetURL: "https://owned.example/", ProfileID: "target"}
	scope := diagnosisprep.Scope{TargetRef: "target-synthetic", Origin: "https://owned.example", PathPrefixes: []string{"/documents"},
		Methods: []string{"GET", "HEAD"}, ExpiresAt: now.Add(time.Hour)}
	target := diagnosisprep.ProductTarget{ID: "target-synthetic", Origin: scope.Origin, State: "approved", Revision: 3,
		PathPrefixes: []string{"/documents"}, Methods: []string{"GET", "HEAD"}, ApprovedAt: now.Add(-time.Hour), ExpiresAt: now.Add(time.Hour)}
	return input, scope, target
}

var roundReviewDigest = strings.Repeat("c", 64)

func sessionScope(now time.Time) CandidateSessionScope {
	input, scope, target := roundPlanScope(now)
	return CandidateSessionScope{Input: input, Scope: scope, Target: target}
}

// 라운드 계획은 최신 검토 전이의 행동만 쓴다. 역할은 프로그램이 정하고(원본과 같은 조건 = 재현, 정상 대조 종류 = 대조, 그 밖 =
// 보조), 지금 범위 밖 행동은 빼고 사유를 남긴다. 계정 붙은 원본은 계획하지 않는다(9칸-2a).
func TestCandidateRoundPlanRolesAndScope(t *testing.T) {
	now := time.Now().UTC()
	input, scope, target := roundPlanScope(now)
	selected := syntheticCandidateAssessmentContext(t).Original
	actions := []claimverify.ProposedAction{
		{Purpose: "repeat original", Method: "GET", Path: "/documents", Facts: []string{"f1"}},
		{Purpose: "contrast", Method: "GET", Path: "/documents", Kind: "normal_control", Query: map[string]string{"mode": "plain"}, Facts: []string{"f1"}},
		{Purpose: "outside", Method: "GET", Path: "/admin", Facts: []string{"f1"}},
	}
	plan, digest, dropped, err := makeCandidateRoundPlan(now, selected, 1, roundReviewDigest, actions, input, scope, target)
	if err != nil || len(digest) != 64 || plan.MaxRequests != 2 || len(plan.Actions) != 2 || plan.Round != 1 || plan.ReviewDigest != roundReviewDigest {
		t.Fatalf("plan: %+v %q %v", plan, digest, err)
	}
	if plan.Actions[0].Role != claimverify.RoleReproduction || plan.Actions[1].Role != claimverify.RoleNormalControl {
		t.Fatalf("roles: %+v", plan.Actions)
	}
	if len(dropped) != 1 || dropped[0].Index != 2 || dropped[0].Reason != ReasonActionOutsideScope {
		t.Fatalf("dropped: %+v", dropped)
	}
	if !plan.ExpiresAt.After(now) || plan.ExpiresAt.After(now.Add(candidateRoundPlanTTL)) {
		t.Fatalf("expiry: %v", plan.ExpiresAt)
	}
	again, err := candidateRoundPlanDigest(plan)
	if err != nil || again != digest {
		t.Fatal("plan digest unstable")
	}
	exec := plan.ExecutionPlan()
	if exec.Version != candidateRoundPlanV1 || exec.AccountRef != "" || exec.AuthPreparation != nil || len(exec.Actions) != 2 ||
		exec.Actions[1].Kind != "normal_control" || exec.MaxRequests != CandidateLLMPlanRequests(exec) {
		t.Fatalf("execution view: %+v", exec)
	}
	// 같은 경로라도 질의가 다르면 원본 재현이 아니라 보조 관찰이다.
	probe, _, _, err := makeCandidateRoundPlan(now, selected, 2, roundReviewDigest,
		[]claimverify.ProposedAction{{Purpose: "page", Method: "GET", Path: "/documents", Query: map[string]string{"page": "2"}, Facts: []string{"f1"}}}, input, scope, target)
	if err != nil || probe.Actions[0].Role != claimverify.RoleProbe {
		t.Fatalf("probe role: %+v %v", probe.Actions, err)
	}

	for name, mutate := range map[string]func(*CandidateRoundPlan){
		"control-as-reproduction": func(p *CandidateRoundPlan) { p.Actions[1].Role = claimverify.RoleReproduction },
		"duplicate-action":        func(p *CandidateRoundPlan) { p.Actions[1] = p.Actions[0]; p.Actions[1].Facts = []string{"f1"} },
		"no-facts":                func(p *CandidateRoundPlan) { p.Actions[0].Facts = nil },
		"target-revision":         func(p *CandidateRoundPlan) { p.TargetRevision++ },
		"request-count":           func(p *CandidateRoundPlan) { p.MaxRequests++ },
		"expired":                 func(p *CandidateRoundPlan) { p.ExpiresAt = now.Add(-time.Second) },
		"round-out-of-range":      func(p *CandidateRoundPlan) { p.Round = candidateRoundMaxNumber + 1 },
		"write-method":            func(p *CandidateRoundPlan) { p.Actions[0].Method = "POST" },
	} {
		changed := plan
		changed.Actions = append([]CandidateRoundPlanAction(nil), plan.Actions...)
		mutate(&changed)
		if candidateRoundPlanStillApproved(now, changed, input, scope, target) {
			t.Errorf("%s accepted", name)
		}
	}
	if !candidateRoundPlanStillApproved(now, plan, input, scope, target) {
		t.Fatal("unchanged plan rejected")
	}
	revoked := target
	revoked.State = "revoked"
	if candidateRoundPlanStillApproved(now, plan, input, scope, revoked) {
		t.Fatal("revoked target still approved")
	}

	// 범위 밖만 남으면 계획이 없다.
	if _, _, dropped, err := makeCandidateRoundPlan(now, selected, 1, roundReviewDigest, actions[2:], input, scope, target); err == nil || len(dropped) != 1 {
		t.Fatalf("empty plan: %v %+v", err, dropped)
	}
	// 계정 붙은 원본은 계획하지 않는다(익명 실행으로 대신하지 않음).
	account := selected
	obs := *selected.OriginalObservation
	obs.Source.Observation.RequestAuthContext, obs.Source.Observation.RequestAccountRef = "cookie", strings.Repeat("a", 64)
	account.OriginalObservation = &obs
	if got := CandidateSessionPlanBlocked(account); got != CandidateAccountVerificationUnavailable {
		t.Fatalf("account-bound original admitted at execution: %s", got)
	}
	if _, _, _, err := makeCandidateRoundPlan(now, account, 1, roundReviewDigest, actions[:1], input, scope, target); !errors.Is(err, ErrCandidateSessionScope) {
		t.Fatalf("account original planned: %v", err)
	}
	unknown := selected
	obs.Source.Observation.RequestAuthContext = "unknown"
	obs.Source.Observation.RequestAccountRef = ""
	unknown.OriginalObservation = &obs
	if got := CandidateSessionPlanBlocked(unknown); got != CandidateAccountVerificationUnavailable {
		t.Fatalf("unknown authentication admitted at execution: %s", got)
	}
}

func sessionEvents(start time.Time, steps ...struct {
	state  string
	offset time.Duration
}) []candidateSessionEvent {
	var out []candidateSessionEvent
	for i, s := range steps {
		out = append(out, candidateSessionEvent{Step: i + 1, State: s.state, At: start.Add(s.offset)})
	}
	return out
}

type sessionStep = struct {
	state  string
	offset time.Duration
}

// 세션 시간은 모델 호출·송신·봉인 중인 시간만 센다. 운영자 대기와 실행 시작 대기는 세지 않는다.
func TestCandidateSessionUsageCountsActiveTimeOnly(t *testing.T) {
	start := time.Now().UTC()
	v := CandidateSessionView{Original: syntheticCandidateAssessmentContext(t).Original, Events: sessionEvents(start,
		sessionStep{"requested", 0}, sessionStep{"checking_stored_evidence", time.Second}, sessionStep{"analysis_ready", 11 * time.Second},
		sessionStep{"awaiting_approval", 100 * time.Second}, sessionStep{"approved", 200 * time.Second}, sessionStep{"running", 260 * time.Second},
		sessionStep{"evidence_ready", 290 * time.Second}, sessionStep{"assessing", 291 * time.Second}, sessionStep{"analysis_ready", 301 * time.Second}),
		Reviews: []candidateSessionReview{{Seq: 1, InputTokens: 10, OutputTokens: 5, CostMicros: 2}, {Seq: 2, InputTokens: 20, OutputTokens: 7, CostMicros: 3}}}
	row := syntheticCandidateAssessmentContext(t).Followup[0]
	action := CandidateRoundPlanAction{CandidateLLMPlanAction: CandidateLLMPlanAction{Purpose: "p", Method: "GET", ExactPath: "/documents"},
		Role: claimverify.RoleReproduction, Facts: []string{"f1"}}
	v.Rounds = []candidateSessionRound{{Round: 1, Plan: CandidateRoundPlan{MaxRequests: 1, Actions: []CandidateRoundPlanAction{action}},
		Observations: []candidateverify.StoredObservationV2{row}}}
	v.roles = map[candidateVerificationSourceRef]claimverify.Role{sourceRefOf(row): claimverify.RoleReproduction}
	v.rounds = map[candidateVerificationSourceRef]int{sourceRefOf(row): 1}
	u := v.Usage(start.Add(time.Hour))
	if u.ElapsedSeconds != 51 || u.ModelCalls != 2 || u.Rounds != 1 || u.TargetRequests != 1 || u.InputTokens != 30 || u.OutputTokens != 12 || u.CostMicros != 5 {
		t.Fatalf("usage: %+v", u)
	}
	s := v.State(start.Add(time.Hour))
	if s.Round != 1 || len(s.Observations) != 2 || s.Observations[1].Role != claimverify.RoleReproduction || s.Observations[1].Round != 1 ||
		s.Sent[candidateRoundActionKey(action.CandidateLLMPlanAction)] != 1 {
		t.Fatalf("state: %+v", s)
	}
	// 지금 모델 호출 중이면 그 시간도 센다.
	v.Events = append(v.Events, candidateSessionEvent{Step: 10, State: "assessing", At: start.Add(400 * time.Second)})
	if got := v.Usage(start.Add(409 * time.Second)).ElapsedSeconds; got != 60 {
		t.Fatalf("current activity: %d", got)
	}
}

func sessionView(t *testing.T, selected CandidateSelectedContext) CandidateSessionView {
	start := time.Now().UTC().Add(-time.Minute)
	return CandidateSessionView{Original: selected, Requester: "ARTEX",
		Events: sessionEvents(start, sessionStep{"requested", 0}, sessionStep{"checking_stored_evidence", time.Second}),
		roles:  map[candidateVerificationSourceRef]claimverify.Role{}, rounds: map[candidateVerificationSourceRef]int{}}
}

func roundProposalJSON(t *testing.T, p claimverify.RoundProposal) []byte {
	t.Helper()
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func sessionHypothesis() *claimverify.Hypothesis {
	return &claimverify.Hypothesis{Version: claimverify.HypothesisVersion, Claim: "stack trace exposed", NormalHypothesis: "generic error page",
		Facts: []claimverify.Fact{{ID: "trace", Statement: "s", Why: "w", ExpectUnderClaim: true, ExpectUnderNormal: expectFalse(),
			Predicate: claimverify.Predicate{Kind: claimverify.PredErrorSignal, Field: "stack_trace"}}}}
}

func TestDecideCandidateSessionStep(t *testing.T) {
	selected := syntheticCandidateAssessmentContext(t).Original
	budget := claimverify.DefaultBudget()
	now := time.Now().UTC()
	v := sessionView(t, selected)
	if _, err := DecideCandidateSessionStep(v, []byte(`{"version":"claimverify/round-v1"`), budget, sessionScope(now), now); !errors.Is(err, ErrCandidateSessionOutput) {
		t.Fatalf("malformed output: %v", err)
	}
	revise := claimverify.RoundProposal{Version: claimverify.ProposalVersion, CandidateID: selected.Candidate.ID, Decision: claimverify.DecisionRevise, Reason: "r"}
	if _, err := DecideCandidateSessionStep(v, roundProposalJSON(t, revise), budget, sessionScope(now), now); !errors.Is(err, ErrCandidateSessionProposal) {
		t.Fatalf("rule-breaking proposal: %v", err)
	}
	gather := claimverify.RoundProposal{Version: claimverify.ProposalVersion, CandidateID: selected.Candidate.ID, Decision: claimverify.DecisionGather,
		Reason: "need a reproduction", Hypothesis: sessionHypothesis(),
		Actions: []claimverify.ProposedAction{{Purpose: "repeat", Method: "GET", Path: "/documents", Facts: []string{"trace"}}}}
	out, err := DecideCandidateSessionStep(v, roundProposalJSON(t, gather), budget, sessionScope(now), now)
	if err != nil || out.Next() != claimverify.NextPlanRound || out.Verdict != nil || out.Transition.Budget != budget ||
		out.Transition.Usage.ModelCalls != 1 || out.Transition.Hypothesis.Revision != 1 || len(out.Transition.Actions) != 1 {
		t.Fatalf("gather: %+v %v", out, err)
	}
	// 지금 대상 범위 밖 행동은 검토 단계에서 빠지고 사유가 전이에 남는다(다음 모델 입력이 본다). 다 빠지면 판단 불가로 끝난다.
	mixed := gather
	mixed.Actions = append([]claimverify.ProposedAction{{Purpose: "outside", Method: "GET", Path: "/admin", Facts: []string{"trace"}}}, gather.Actions...)
	out, err = DecideCandidateSessionStep(v, roundProposalJSON(t, mixed), budget, sessionScope(now), now)
	if err != nil || out.Next() != claimverify.NextPlanRound || len(out.Transition.Actions) != 1 || out.Transition.Actions[0].Path != "/documents" ||
		len(out.Transition.Dropped) != 1 || out.Transition.Dropped[0].Index != 0 || out.Transition.Dropped[0].Reason != ReasonActionOutsideScope {
		t.Fatalf("partial scope drop: %+v %v", out.Transition, err)
	}
	outside := gather
	outside.Actions = mixed.Actions[:1]
	out, err = DecideCandidateSessionStep(v, roundProposalJSON(t, outside), budget, sessionScope(now), now)
	if err != nil || out.Next() != claimverify.NextConclude || out.Verdict == nil || out.Verdict.Verdict != claimverify.VerdictInsufficient ||
		out.Verdict.BlockedReason != ReasonActionOutsideScope || len(out.Transition.Actions) != 0 {
		t.Fatalf("all actions outside scope: %+v %v", out.Verdict, err)
	}
	// 계정 붙은 원본은 다음 라운드 대신 판단 불가로 끝난다.
	account := selected
	obs := *selected.OriginalObservation
	obs.Source.Observation.RequestAuthContext, obs.Source.Observation.RequestAccountRef = "cookie", strings.Repeat("a", 64)
	account.OriginalObservation = &obs
	out, err = DecideCandidateSessionStep(sessionView(t, account), roundProposalJSON(t, gather), budget, sessionScope(now), now)
	if err != nil || out.Next() != claimverify.NextConclude || out.Verdict == nil || out.Verdict.Verdict != claimverify.VerdictInsufficient ||
		out.Verdict.BlockedReason != CandidateAccountVerificationUnavailable || len(out.Transition.Actions) != 0 {
		t.Fatalf("account session planned a round: %+v %v", out, err)
	}
	// 첫 검토의 결정적 결론은 재현 관찰이 없어 판단 불가로 바뀐다(모델 권고는 남김).
	originalRef := claimverify.Ref{CallRef: "original-call", AttemptRef: "original-attempt", ObservationDigest: strings.Repeat("a", 64)}
	conclude := claimverify.RoundProposal{Version: claimverify.ProposalVersion, CandidateID: selected.Candidate.ID, Decision: claimverify.DecisionConclude,
		Reason: "looks real", Hypothesis: sessionHypothesis(), Conclusion: &claimverify.Conclusion{Verdict: claimverify.VerdictConfirmed,
			Reason: "trace", NormalExplanation: "considered", Sources: []claimverify.Ref{originalRef}}}
	out, err = DecideCandidateSessionStep(v, roundProposalJSON(t, conclude), budget, sessionScope(now), now)
	if err != nil || out.Verdict == nil || out.Verdict.Verdict != claimverify.VerdictInsufficient || out.Verdict.ModelVerdict != claimverify.VerdictConfirmed ||
		out.Verdict.BlockedReason == "" || len(out.Verdict.Sources) != 1 || out.Verdict.EvidenceGate != candidateEvidenceGateV3 {
		t.Fatalf("stored-only confirmation: %+v %v", out.Verdict, err)
	}
	if _, digest, err := candidateSessionDigest(out.Transition, candidateSessionTransitionBytes); err != nil || out.Verdict.ReviewDigest != digest {
		t.Fatal("verdict not bound to its review transition")
	}
}

// 결정적 결론은 게이트 v3과 결론 출처 검사를 모두 지나야 남는다. 어긋난 사실은 모델 확정을 판단 불가로 바꾼다.
func TestCandidateSessionVerdictAppliesGateV3(t *testing.T) {
	stack := gateEvidence(500, "application/json", `{"error":"x","trace":"Traceback (most recent call last):\n  File \"/srv/a.py\", line 1"}`, http.Header{})
	ok := gateEvidence(200, "application/json", `{"rows":[{"id":1}]}`, http.Header{})
	for _, tc := range []struct {
		name      string
		ev        func() CandidateAssessmentContext
		want      string
		wantBlock string
	}{
		{name: "supported", ev: func() CandidateAssessmentContext {
			return gateV2Context(t, "unlisted_new_behavior", stack, []v2Followup{{ev: stack}})
		},
			want: claimverify.VerdictConfirmed},
		{name: "contradicted", ev: func() CandidateAssessmentContext {
			return gateV2Context(t, "unlisted_new_behavior", ok, []v2Followup{{ev: ok}})
		},
			want: claimverify.VerdictInsufficient, wantBlock: claimverify.ReasonFactContradicted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := tc.ev()
			row := c.Followup[0]
			ref := sourceRefOf(row)
			v := CandidateSessionView{Original: c.Original,
				roles:  map[candidateVerificationSourceRef]claimverify.Role{ref: claimverify.RoleReproduction},
				rounds: map[candidateVerificationSourceRef]int{ref: 1},
				Rounds: []candidateSessionRound{{Round: 1, Observations: []candidateverify.StoredObservationV2{row}}}}
			h, err := claimverify.CommitInitial(*sessionHypothesis())
			if err != nil {
				t.Fatal(err)
			}
			original := sourceRefOf(*c.Original.OriginalObservation)
			transition := claimverify.Transition{Next: claimverify.NextConclude, Decision: claimverify.DecisionConclude, Hypothesis: h,
				Conclusion: &claimverify.Conclusion{Verdict: claimverify.VerdictConfirmed, Reason: "r", NormalExplanation: "n", Sources: []claimverify.Ref{
					{CallRef: original.CallRef, AttemptRef: original.AttemptRef, ObservationDigest: original.ObservationDigest},
					{CallRef: ref.CallRef, AttemptRef: ref.AttemptRef, ObservationDigest: ref.ObservationDigest}}}}
			got, err := candidateSessionVerdict(v, transition, roundReviewDigest)
			if err != nil || got.Verdict != tc.want || got.BlockedReason != tc.wantBlock || got.ModelVerdict != claimverify.VerdictConfirmed ||
				got.EvidenceReview == nil || got.EvidenceReview.Version != candidateEvidenceGateV3 {
				t.Fatalf("verdict: %+v %v", got, err)
			}
			// 같은 관찰을 대조로 정하면 재현이 없어 확정할 수 없다.
			v.roles[ref] = claimverify.RoleNormalControl
			if got, err := candidateSessionVerdict(v, transition, roundReviewDigest); err != nil || got.Verdict != claimverify.VerdictInsufficient {
				t.Fatalf("control counted as reproduction: %+v %v", got, err)
			}
		})
	}
}
