package claimverify

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"unicode/utf8"
)

// ProposalVersion은 모델 라운드 제안 형식이다.
const ProposalVersion = "claimverify/round-v1"

// 모델이 라운드 끝에 고르는 결정이다. 모든 후보에 같은 결정 목록을 쓴다.
const (
	DecisionGather       = "gather_evidence"
	DecisionRevise       = "revise_hypothesis"
	DecisionAsk          = "ask_operator"
	DecisionConclude     = "conclude"
	DecisionCannotVerify = "cannot_verify"
)

// 프로그램이 정하는 다음 단계다.
const (
	NextPlanRound     = "plan_round"
	NextAwaitOperator = "await_operator"
	NextConclude      = "conclude"
)

// 판정 값(모델 권고)이다. 공개 API·보고서에서는 model_supported·model_refuted·insufficient로 보인다.
const (
	VerdictConfirmed    = "confirmed"
	VerdictNegative     = "negative"
	VerdictInsufficient = "insufficient"
)

// 프로그램이 세션을 끝내거나 행동을 뺀 사유다.
const (
	ReasonCapabilityUnsupported = "required_capability_unsupported"
	ReasonNoUsefulAction        = "no_useful_action"
	ReasonUnverifiable          = "claim_unverifiable_with_supported_capabilities"
	ReasonNotBound              = "action_not_bound_to_open_fact"
	ReasonBasisUnknown          = "action_basis_unknown"
	ReasonSameRequestLimit      = "same_request_limit"
	ReasonDuplicateAction       = "duplicate_action"
	ReasonOriginalUncited       = "original_not_cited"
	ReasonReproductionUncited   = "reproduction_not_cited"
	ReasonOriginalUnavailable   = "original_unavailable"
	ReasonNoQuestionOpen        = "no_open_operator_question"
)

const (
	maxProposalBytes = 32 << 10
	maxActions       = 3
	maxSources       = 8
)

var ErrProposal = errors.New("claim_round_proposal_invalid")

func proposalErr(reason string) error { return fmt.Errorf("%w: %s", ErrProposal, reason) }

// ProposedAction은 모델이 제안한 대상 행동이다. 송신 권한이 아니다: 프로그램이 능력·결속·예산을 거르고, 서버가 승인 범위와
// 정확한 요청 조건을 검사해 계획으로 만든 뒤 운영자가 승인해야 E②를 지나 송신된다.
type ProposedAction struct {
	Purpose string            `json:"purpose"`
	Method  string            `json:"method"`
	Path    string            `json:"path"`
	Kind    string            `json:"kind,omitempty"`
	Query   map[string]string `json:"query,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	// Facts는 이 행동이 채우려는 남은 사실 ID다. 하나 이상 있어야 한다.
	Facts []string `json:"facts"`
	// Basis는 이 행동을 고른 근거가 된 앞 관찰의 call_ref다(관계 표시, 값 대입 아님).
	Basis []string `json:"basis,omitempty"`
	// Body·InputFrom은 표현만 받는다. 지금 지원하지 않으므로 행동을 빼고 사유를 남긴다(모르는 칸으로 출력 전체를 버리지 않게).
	Body      json.RawMessage `json:"body,omitempty"`
	InputFrom json.RawMessage `json:"input_from,omitempty"`
}

// Key는 같은 요청인지 가르는 열쇠다(목적 문구·사실 결속은 빼고 메서드·경로·종류·Query·Header).
func (a ProposedAction) Key() string {
	query, headers := a.Query, a.Headers
	if len(query) == 0 {
		query = nil
	}
	if len(headers) == 0 {
		headers = nil
	}
	raw, _ := json.Marshal(struct {
		Method, Path, Kind string
		Query, Headers     map[string]string
	}{a.Method, a.Path, a.Kind, query, headers})
	return string(raw)
}

// Conclusion은 모델의 결론이다. 결정적 판정은 프로그램 근거 검토를 지나야 남는다.
type Conclusion struct {
	Verdict              string `json:"verdict"`
	Reason               string `json:"reason"`
	NormalExplanation    string `json:"normal_explanation"`
	Limitations          string `json:"limitations"`
	Remediation          string `json:"remediation"`
	VerificationCriteria string `json:"verification_criteria"`
	Sources              []Ref  `json:"sources"`
}

// RoundProposal은 한 라운드 끝(또는 시작)의 모델 출력이다. 신뢰하지 않는 데이터다.
type RoundProposal struct {
	Version     string           `json:"version"`
	CandidateID int64            `json:"candidate_id"`
	Decision    string           `json:"decision"`
	Reason      string           `json:"reason"`
	Limitations string           `json:"limitations,omitempty"`
	Hypothesis  *Hypothesis      `json:"hypothesis,omitempty"`
	Actions     []ProposedAction `json:"actions,omitempty"`
	Conclusion  *Conclusion      `json:"conclusion,omitempty"`
}

// ParseRoundProposal은 모델 출력을 엄격하게 읽는다(모르는 칸·뒤에 붙은 값 거부). 의미 검사는 Decide가 한다.
func ParseRoundProposal(raw []byte, candidateID int64) (RoundProposal, error) {
	var out RoundProposal
	if len(raw) == 0 || len(raw) > maxProposalBytes || !utf8.Valid(raw) {
		return out, proposalErr("size")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&out) != nil || dec.Decode(new(any)) != io.EOF {
		return RoundProposal{}, proposalErr("json")
	}
	if out.Version != ProposalVersion || out.CandidateID != candidateID || candidateID <= 0 {
		return RoundProposal{}, proposalErr("binding")
	}
	return out, nil
}

// SessionState는 프로그램이 저장 기록에서 다시 만든 세션 상태다. 모델이 정하지 않는다.
type SessionState struct {
	CandidateID int64
	// Round는 실행을 마친 마지막 라운드다(0 = 아직 없음).
	Round        int
	Hypothesis   *Hypothesis
	Observations []Observed
	Answered     map[int]bool
	Usage        Usage
	// Sent는 이 세션에서 완료 관찰을 받은 요청 열쇠(ProposedAction.Key)별 수다.
	Sent map[string]int
}

// DroppedAction은 계획에서 뺀 행동과 사유다. 이력에 남겨 운영자가 본다.
type DroppedAction struct {
	Index  int    `json:"index"`
	Reason string `json:"reason"`
}

// Transition은 프로그램이 정한 다음 단계다.
type Transition struct {
	Next       string           `json:"next"`
	Decision   string           `json:"decision"`
	Hypothesis Hypothesis       `json:"hypothesis"`
	Review     FactReview       `json:"fact_review"`
	Actions    []ProposedAction `json:"actions,omitempty"`
	Dropped    []DroppedAction  `json:"dropped,omitempty"`
	Conclusion *Conclusion      `json:"conclusion,omitempty"`
	// Reason은 프로그램이 세션을 끝낸 고정 사유다(모델 결론이면 비어 있음).
	Reason string `json:"reason,omitempty"`
}

func (s SessionState) knownRefs() (map[Ref]Role, map[string]bool) {
	refs, calls := map[Ref]Role{}, map[string]bool{}
	for _, o := range s.Observations {
		refs[o.Ref] = o.Role
		calls[o.Ref.CallRef] = true
	}
	return refs, calls
}

func validConclusion(c *Conclusion, refs map[Ref]Role) error {
	if c == nil || c.Verdict != VerdictConfirmed && c.Verdict != VerdictNegative && c.Verdict != VerdictInsufficient {
		return proposalErr("conclusion_verdict")
	}
	// 결정적 판정은 정상 동작 설명이 있어야 한다. 판단 불가는 설명 없이도 정상 결과다.
	if !validText(c.Reason, maxClaimBytes, true) || !validText(c.NormalExplanation, maxClaimBytes, c.Verdict != VerdictInsufficient) {
		return proposalErr("conclusion_text")
	}
	for _, s := range []string{c.Limitations, c.Remediation, c.VerificationCriteria} {
		if !validText(s, maxClaimBytes, false) {
			return proposalErr("conclusion_text")
		}
	}
	if len(c.Sources) > maxSources {
		return proposalErr("conclusion_sources")
	}
	seen := map[Ref]bool{}
	for _, ref := range c.Sources {
		if _, ok := refs[ref]; !ok || seen[ref] {
			// 없는 관찰이나 같은 관찰을 두 번 인용하면 출력 전체를 버린다(모델 출력은 데이터, 존재 안 하는 참조는 버림).
			return proposalErr("conclusion_source_unknown")
		}
		seen[ref] = true
	}
	return nil
}

func conclude(t Transition, verdict, reason, limitations string) Transition {
	t.Next, t.Reason, t.Actions = NextConclude, reason, nil
	t.Conclusion = &Conclusion{Verdict: verdict, Reason: reason, NormalExplanation: t.Hypothesis.NormalHypothesis, Limitations: limitations, Sources: []Ref{}}
	return t
}

// Decide는 모델 제안을 검사하고 다음 단계를 정한다. 관찰 결과가 다음 행동을 정하는 피드백 루프의 프로그램 쪽이다:
//   - 가설은 처음이면 판본 1로, 고칠 때는 판본 규칙(CommitRevision)을 지나야 바뀐다.
//   - 새 행동은 지금 남은 사실(확인 못 함·아직 평가 안 함)에 결속돼야 하고, 지원·허용된 능력이어야 하며, 같은 요청 반복 상한과
//     세션 누적 예산 안이어야 한다. 남는 행동이 없으면 정확한 사유로 판단 불가 결론을 낸다.
//   - 결론의 출처는 세션에 실제 있는 관찰이어야 한다. 결정적 판정의 근거 검토는 GateConclusion이 한다.
//
// 오류는 모델 출력이 형식·결속 규칙을 어겼다는 뜻이다. 부르는 쪽은 다시 묻지 않고(재전송 없음) 실패로 기록한다.
func Decide(s SessionState, p RoundProposal, b Budget) (Transition, error) {
	if !b.Valid() || p.Version != ProposalVersion || p.CandidateID != s.CandidateID || s.CandidateID <= 0 {
		return Transition{}, proposalErr("binding")
	}
	if !validText(p.Reason, maxClaimBytes, true) || !validText(p.Limitations, maxClaimBytes, false) {
		return Transition{}, proposalErr("reason_text")
	}
	t := Transition{Decision: p.Decision}
	switch {
	case s.Hypothesis == nil:
		if p.Hypothesis == nil {
			return Transition{}, proposalErr("hypothesis_required")
		}
		h, err := CommitInitial(*p.Hypothesis)
		if err != nil {
			return Transition{}, err
		}
		t.Hypothesis = h
	case p.Hypothesis != nil:
		if p.Decision != DecisionRevise && p.Decision != DecisionAsk {
			return Transition{}, proposalErr("hypothesis_change_needs_revision")
		}
		h, err := CommitRevision(*s.Hypothesis, *p.Hypothesis, s.Round+1)
		if err != nil {
			return Transition{}, err
		}
		t.Hypothesis = h
	default:
		if p.Decision == DecisionRevise {
			return Transition{}, proposalErr("hypothesis_required")
		}
		t.Hypothesis = cloneHypothesis(*s.Hypothesis)
	}
	t.Review = ReviewFacts(t.Hypothesis, s.Observations, s.Answered)
	refs, calls := s.knownRefs()
	if p.Decision != DecisionConclude && p.Conclusion != nil {
		return Transition{}, proposalErr("conclusion_without_conclude")
	}
	switch p.Decision {
	case DecisionConclude:
		if len(p.Actions) != 0 {
			return Transition{}, proposalErr("conclude_with_actions")
		}
		if err := validConclusion(p.Conclusion, refs); err != nil {
			return Transition{}, err
		}
		c := *p.Conclusion
		c.Sources = append([]Ref{}, c.Sources...)
		t.Next, t.Conclusion = NextConclude, &c
		return t, nil
	case DecisionCannotVerify:
		if len(p.Actions) != 0 {
			return Transition{}, proposalErr("cannot_verify_with_actions")
		}
		return conclude(t, VerdictInsufficient, ReasonUnverifiable, p.Limitations), nil
	case DecisionAsk:
		if len(p.Actions) != 0 {
			return Transition{}, proposalErr("ask_with_actions")
		}
		open := false
		for i := range t.Hypothesis.Questions {
			open = open || !s.Answered[i+1]
		}
		if !open {
			return Transition{}, proposalErr(ReasonNoQuestionOpen)
		}
		if reason := b.ModelCallBlocked(s.Usage); reason != "" {
			return conclude(t, VerdictInsufficient, reason, p.Limitations), nil
		}
		t.Next = NextAwaitOperator
		return t, nil
	case DecisionGather, DecisionRevise:
	default:
		return Transition{}, proposalErr("decision")
	}
	if len(p.Actions) < 1 || len(p.Actions) > maxActions {
		return Transition{}, proposalErr("action_count")
	}
	open := openFacts(t.Hypothesis, t.Review)
	seenKeys := map[string]bool{}
	capabilityOnly := true
	for i, a := range p.Actions {
		if !validText(a.Purpose, maxStatementBytes, true) || !validText(a.Path, maxStatementBytes, true) ||
			a.Kind != "" && a.Kind != "normal_control" || len(a.Facts) < 1 || len(a.Facts) > MaxFacts || len(a.Basis) > maxSources {
			return Transition{}, proposalErr("action_shape")
		}
		drop := func(reason string) { t.Dropped = append(t.Dropped, DroppedAction{Index: i, Reason: reason}) }
		capability := MethodCapability(a.Method)
		switch {
		case len(a.Body) > 0:
			drop(ReasonBodyUnsupported)
			continue
		case len(a.InputFrom) > 0:
			drop(ReasonDynamicUnsupported)
			continue
		case !capability.Supported || !capability.Enabled:
			drop(capability.Reason)
			continue
		}
		capabilityOnly = false
		bound := true
		for _, id := range a.Facts {
			bound = bound && open[id]
		}
		basisKnown := true
		for _, ref := range a.Basis {
			basisKnown = basisKnown && calls[ref]
		}
		key := a.Key()
		switch {
		case !bound:
			drop(ReasonNotBound)
		case !basisKnown:
			drop(ReasonBasisUnknown)
		case seenKeys[key]:
			drop(ReasonDuplicateAction)
		case s.Sent[key] >= b.MaxSameRequest:
			drop(ReasonSameRequestLimit)
		default:
			seenKeys[key] = true
			kept := a
			kept.Query, kept.Headers = maps.Clone(a.Query), maps.Clone(a.Headers)
			kept.Facts, kept.Basis = slices.Clone(a.Facts), slices.Clone(a.Basis)
			t.Actions = append(t.Actions, kept)
		}
	}
	if len(t.Actions) == 0 {
		reason := ReasonNoUsefulAction
		if capabilityOnly {
			reason = ReasonCapabilityUnsupported
		}
		return conclude(t, VerdictInsufficient, reason, p.Limitations), nil
	}
	remaining := b.Remaining(s.Usage).TargetRequests
	for len(t.Actions) > remaining && len(t.Actions) > 0 {
		last := len(t.Actions) - 1
		for i := range p.Actions {
			if p.Actions[i].Key() == t.Actions[last].Key() {
				t.Dropped = append(t.Dropped, DroppedAction{Index: i, Reason: ReasonRequestBudget})
				break
			}
		}
		t.Actions = t.Actions[:last]
	}
	if reason := b.RoundBlocked(s.Usage, len(t.Actions)); reason != "" {
		return conclude(t, VerdictInsufficient, reason, p.Limitations), nil
	}
	t.Next = NextPlanRound
	return t, nil
}

// GateConclusion은 모델 결론에 프로그램 근거 검토를 적용한다. 결정적 판정은 원본과 재현 관찰을 실제로 인용하고 사실 검토가
// 허용할 때만 남고, 아니면 판단 불가와 고정 사유로 바뀐다. 판단 불가는 늘 남는다.
func GateConclusion(c Conclusion, review FactReview, observations []Observed) (string, string) {
	if c.Verdict == VerdictInsufficient {
		return VerdictInsufficient, ""
	}
	roles := map[Ref]Role{}
	hasOriginal := false
	for _, o := range observations {
		roles[o.Ref] = o.Role
		hasOriginal = hasOriginal || o.Role == RoleOriginal
	}
	citedOriginal, citedReproduction := false, false
	for _, ref := range c.Sources {
		citedOriginal = citedOriginal || roles[ref] == RoleOriginal
		citedReproduction = citedReproduction || roles[ref] == RoleReproduction
	}
	switch {
	case !hasOriginal:
		return VerdictInsufficient, ReasonOriginalUnavailable
	case !citedOriginal:
		return VerdictInsufficient, ReasonOriginalUncited
	case !citedReproduction:
		return VerdictInsufficient, ReasonReproductionUncited
	case c.Verdict == VerdictConfirmed && !review.ConfirmAllowed:
		return VerdictInsufficient, review.ConfirmReason
	case c.Verdict == VerdictNegative && !review.NegativeAllowed:
		return VerdictInsufficient, review.NegativeReason
	}
	return c.Verdict, ""
}
