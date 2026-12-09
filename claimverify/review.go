package claimverify

import (
	"slices"
	"strconv"
)

// FactReviewVersion은 사실 검토 형식이다.
const FactReviewVersion = "claimverify/fact-review-v1"

// 사실 평가 상태다.
const (
	OutcomeHolds        = "holds"
	OutcomeNotHolds     = "not_holds"
	OutcomeInconsistent = "inconsistent"
	OutcomeUnknown      = "unknown"
	OutcomeNotEvaluated = "not_evaluated"
	OutcomeModelOnly    = "model_only"
)

// 사실이 주장에 대해 갖는 뜻이다.
const (
	BearingSupports    = "supports_claim"
	BearingContradicts = "contradicts_claim"
	BearingUnresolved  = "unresolved"
	BearingModelOnly   = "model_only"
)

// 결정적 권고를 막는 사유다. 프로그램 고정 사유이고 취약점 유형과 무관하다.
const (
	ReasonReproductionUnavailable = "reproduction_unavailable"
	ReasonFactContradicted        = "claim_fact_contradicted"
	ReasonFactInconsistent        = "claim_fact_inconsistent"
	ReasonFactUnresolved          = "claim_fact_unresolved"
	ReasonFactUnobserved          = "claim_fact_unobserved"
	ReasonNotDiscriminated        = "claim_not_discriminated"
	ReasonRefutationUnobserved    = "refutation_unobserved"
)

// FactOutcome은 사실 하나의 평가다. Sources는 평가에 쓴 관찰 출처다.
type FactOutcome struct {
	FactID  string `json:"fact_id"`
	State   string `json:"state"`
	Bearing string `json:"bearing"`
	Reason  string `json:"reason,omitempty"`
	Sources []Ref  `json:"sources,omitempty"`
	// Evaluated는 평가에 쓴 관찰(쌍) 수다.
	Evaluated int `json:"evaluated"`
}

// FactReview는 가설의 사실을 실제 관찰로 평가한 결과와 결정적 권고 허용 여부다. 취약점 판정이 아니다. 같은 입력이면 같은
// 결과를 내므로 저장 뒤 재조회에서도 다시 계산할 수 있다.
type FactReview struct {
	Version         string        `json:"version"`
	Revision        int           `json:"hypothesis_revision"`
	Facts           []FactOutcome `json:"facts"`
	WithdrawnFacts  []FactOutcome `json:"withdrawn_facts,omitempty"`
	Supported       []string      `json:"supported,omitempty"`
	Discriminating  []string      `json:"discriminating,omitempty"`
	Contradicted    []string      `json:"contradicted,omitempty"`
	Unresolved      []string      `json:"unresolved,omitempty"`
	ConfirmAllowed  bool          `json:"confirm_allowed"`
	NegativeAllowed bool          `json:"negative_allowed"`
	ConfirmReason   string        `json:"confirm_blocked_reason,omitempty"`
	NegativeReason  string        `json:"negative_blocked_reason,omitempty"`
}

// eligible은 사실을 평가할 관찰이다: 원본(있으면)과 FromRound 이후 재현. 사전 등록을 지키려고 사실보다 먼저 있던 재현은 쓰지
// 않는다. 원본은 주장의 바탕이라 늘 함께 맞아야 한다.
func eligible(f Fact, observations []Observed, role Role) []Observed {
	var out []Observed
	for _, o := range observations {
		if o.Role == role && (role == RoleOriginal || o.Round >= f.FromRound) {
			out = append(out, o)
		}
	}
	return out
}

// evaluateFact는 사실 하나를 평가한다.
func evaluateFact(f Fact, observations []Observed, answered map[int]bool) FactOutcome {
	out := FactOutcome{FactID: f.ID}
	switch {
	case f.Predicate.Kind == PredModelJudgment:
		out.State, out.Bearing = OutcomeModelOnly, BearingModelOnly
		return out
	case f.Predicate.Kind == PredOperatorStatement:
		n, _ := strconv.Atoi(f.Predicate.Field)
		if answered[n] {
			out.State, out.Bearing, out.Evaluated = OutcomeHolds, BearingSupports, 1
		} else {
			out.State, out.Bearing, out.Reason = OutcomeNotEvaluated, BearingUnresolved, "operator_answer_missing"
		}
		return out
	}
	originals := eligible(f, observations, RoleOriginal)
	reproductions := eligible(f, observations, RoleReproduction)
	var results []tri
	if pairPredicate(f.Predicate) {
		var lefts, rights []Observed
		if f.Predicate.Compare == CompareOriginalReproduction {
			lefts, rights = originals, reproductions
		} else {
			lefts, rights = reproductions, eligible(f, observations, RoleNormalControl)
		}
		for _, l := range lefts {
			for _, r := range rights {
				if !sameFunction(l, r) || f.Predicate.Compare == CompareReproductionControl && !differentCondition(l, r) {
					continue
				}
				results = append(results, evalPair(f.Predicate, l, r))
				out.Sources = appendRef(out.Sources, l.Ref, r.Ref)
			}
		}
	} else {
		if len(reproductions) > 0 {
			for _, o := range append(originals, reproductions...) {
				results = append(results, evalSingle(f.Predicate, o.Evidence))
				out.Sources = appendRef(out.Sources, o.Ref)
			}
		}
	}
	out.Evaluated = len(results)
	if len(results) == 0 {
		out.State, out.Bearing, out.Reason, out.Sources = OutcomeNotEvaluated, BearingUnresolved, "no_eligible_observation", nil
		return out
	}
	trues, falses := 0, 0
	for _, r := range results {
		switch {
		case !r.known:
			if out.Reason == "" {
				out.Reason = r.reason
			}
		case r.value:
			trues++
		default:
			falses++
		}
	}
	switch {
	case trues > 0 && falses > 0:
		out.State = OutcomeInconsistent
	case trues+falses < len(results):
		out.State = OutcomeUnknown
	case trues > 0:
		out.State = OutcomeHolds
	default:
		out.State = OutcomeNotHolds
	}
	if out.State != OutcomeUnknown {
		out.Reason = ""
	}
	switch {
	case out.State == OutcomeHolds && f.ExpectUnderClaim || out.State == OutcomeNotHolds && !f.ExpectUnderClaim:
		out.Bearing = BearingSupports
	case out.State == OutcomeHolds || out.State == OutcomeNotHolds:
		out.Bearing = BearingContradicts
	default:
		out.Bearing = BearingUnresolved
	}
	return out
}

func appendRef(refs []Ref, more ...Ref) []Ref {
	for _, r := range more {
		if !slices.Contains(refs, r) {
			refs = append(refs, r)
		}
	}
	return refs
}

// ReviewFacts는 현재 가설 판본의 사실과 빠진 사실을 관찰로 평가하고 결정적 권고를 허용할지 정한다.
//
// 확정(모델 판정 supported)에는 모두 필요하다: 재현 관찰, 어긋난 사실 없음(빠진 사실 포함), 관찰마다 다른 사실 없음, 남은
// 사실 중 확인 못 한 것 없음(모델 판단 사실은 제외), 관찰로 뒷받침된 사실 하나 이상, 그중 주장과 정상 동작을 가르는 사실 하나
// 이상(정상 대조와의 비교이거나, 관찰 전에 정상 기대를 다르게 밝힌 사실).
// 반박(모델 판정 refuted)에는 재현 관찰과, 현재 판본의 관찰 사실 중 주장과 어긋난 것이 하나 이상 필요하다. 확인하지 못한 것은
// 반박 근거가 아니다.
func ReviewFacts(h Hypothesis, observations []Observed, answered map[int]bool) FactReview {
	review := FactReview{Version: FactReviewVersion, Revision: h.Revision, Facts: []FactOutcome{}}
	hasReproduction := false
	for _, o := range observations {
		hasReproduction = hasReproduction || o.Role == RoleReproduction
	}
	inconsistent, activeContradicted := false, false
	for _, f := range h.Facts {
		outcome := evaluateFact(f, observations, answered)
		review.Facts = append(review.Facts, outcome)
		switch outcome.Bearing {
		case BearingSupports:
			if observable(f.Predicate) {
				review.Supported = append(review.Supported, f.ID)
				if f.discriminating() || pairPredicate(f.Predicate) && f.Predicate.Compare == CompareReproductionControl {
					review.Discriminating = append(review.Discriminating, f.ID)
				}
			}
		case BearingContradicts:
			review.Contradicted = append(review.Contradicted, f.ID)
			activeContradicted = activeContradicted || observable(f.Predicate)
		case BearingUnresolved:
			review.Unresolved = append(review.Unresolved, f.ID)
			inconsistent = inconsistent || outcome.State == OutcomeInconsistent
		}
	}
	for _, w := range h.Withdrawn {
		outcome := evaluateFact(w.Fact, observations, answered)
		review.WithdrawnFacts = append(review.WithdrawnFacts, outcome)
		if outcome.Bearing == BearingContradicts {
			// 빠진 사실이라도 주장과 어긋난 관찰은 남는다. 판본을 고쳐 반대 관찰을 지우지 못한다.
			review.Contradicted = append(review.Contradicted, w.Fact.ID)
		}
	}
	block := func(confirm, negative string) {
		if confirm != "" && review.ConfirmReason == "" {
			review.ConfirmReason = confirm
		}
		if negative != "" && review.NegativeReason == "" {
			review.NegativeReason = negative
		}
	}
	if !hasReproduction {
		block(ReasonReproductionUnavailable, ReasonReproductionUnavailable)
	}
	switch {
	case len(review.Contradicted) > 0:
		block(ReasonFactContradicted, "")
	case inconsistent:
		block(ReasonFactInconsistent, "")
	case len(review.Unresolved) > 0:
		block(ReasonFactUnresolved, "")
	case len(review.Supported) == 0:
		block(ReasonFactUnobserved, "")
	case len(review.Discriminating) == 0:
		block(ReasonNotDiscriminated, "")
	}
	if !activeContradicted {
		block("", ReasonRefutationUnobserved)
	}
	review.ConfirmAllowed, review.NegativeAllowed = review.ConfirmReason == "", review.NegativeReason == ""
	return review
}

// openFacts는 새 관찰로 채울 수 있는 남은 관찰 사실이다(확인 못 함·아직 평가 안 함·관찰마다 다름). 이미 뒷받침되거나 어긋난
// 사실은 새 행동의 근거가 되지 못한다.
func openFacts(h Hypothesis, review FactReview) map[string]bool {
	open := map[string]bool{}
	byID := map[string]Fact{}
	for _, f := range h.Facts {
		byID[f.ID] = f
	}
	for _, o := range review.Facts {
		if f, ok := byID[o.FactID]; ok && observable(f.Predicate) && o.Bearing == BearingUnresolved {
			open[o.FactID] = true
		}
	}
	return open
}
