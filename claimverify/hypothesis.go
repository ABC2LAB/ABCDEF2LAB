package claimverify

import (
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"unicode/utf8"
)

// HypothesisVersion은 가설 판본 형식이다.
const HypothesisVersion = "claimverify/hypothesis-v1"

// 가설 표현 상한이다. 모델 출력·저장 크기를 묶는다.
const (
	MaxFacts          = 8
	MaxQuestions      = 4
	maxClaimBytes     = 4096
	maxStatementBytes = 1024
	maxReasonBytes    = 1024
)

var factIDPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

// ErrHypothesis는 가설이나 판본 변경이 규칙을 어겼다는 뜻이다. 세부 사유는 감싼 오류에 있다.
var ErrHypothesis = errors.New("claim_hypothesis_invalid")

// Fact는 주장을 가르는 데 필요한 사실 하나다. 모델이 제안하고 프로그램이 관찰로 평가한다. 제안 자체는 증거가 아니다.
type Fact struct {
	ID        string    `json:"id"`
	Statement string    `json:"statement"`
	Why       string    `json:"why"`
	Predicate Predicate `json:"predicate"`
	// ExpectUnderClaim은 주장이 맞을 때 술어가 성립하는지다. 관찰 전에 정해 두고 결과를 본 뒤 바꾸지 못한다.
	ExpectUnderClaim bool `json:"expect_under_claim"`
	// ExpectUnderNormal은 정상 동작일 때 술어가 성립하는지다. 모르면 비운다. 주장과 다르면 그 사실이 둘을 가른다.
	ExpectUnderNormal *bool `json:"expect_under_normal,omitempty"`
	// FromRound는 이 사실을 평가할 첫 라운드다(프로그램이 정함). 0이면 원본 회차 저장 관찰부터 쓴다.
	FromRound int `json:"from_round"`
	// Revision은 이 사실을 처음 등록한 가설 판본이다(프로그램이 정함).
	Revision int `json:"revision"`
}

// Withdrawal은 판본에서 빠진 사실과 이유다. 빠진 사실도 평가를 계속하고, 주장과 어긋났던 관찰은 확정을 계속 막는다.
type Withdrawal struct {
	Fact     Fact   `json:"fact"`
	Reason   string `json:"reason"`
	Revision int    `json:"revision"`
}

// Hypothesis는 검증 목표의 한 판본이다. 판본은 추가만 되고 이전 판본은 바뀌지 않는다.
type Hypothesis struct {
	Version          string       `json:"version"`
	Revision         int          `json:"revision"`
	Claim            string       `json:"claim"`
	NormalHypothesis string       `json:"normal_hypothesis"`
	Facts            []Fact       `json:"facts"`
	Questions        []string     `json:"business_questions,omitempty"`
	Withdrawn        []Withdrawal `json:"withdrawn,omitempty"`
}

func validText(s string, maxBytes int, required bool) bool {
	return len(s) <= maxBytes && utf8.ValidString(s) && !strings.ContainsRune(s, 0) && (!required || strings.TrimSpace(s) != "")
}

func hypothesisErr(reason string) error { return fmt.Errorf("%w: %s", ErrHypothesis, reason) }

// validateShape는 프로그램 칸(판본·라운드)을 빼고 모델이 쓴 모양을 검사한다.
func validateShape(h Hypothesis) error {
	if h.Version != HypothesisVersion {
		return hypothesisErr("version")
	}
	if !validText(h.Claim, maxClaimBytes, true) || !validText(h.NormalHypothesis, maxClaimBytes, true) {
		return hypothesisErr("claim_text")
	}
	if len(h.Facts) < 1 || len(h.Facts) > MaxFacts || len(h.Questions) > MaxQuestions {
		return hypothesisErr("fact_count")
	}
	for _, q := range h.Questions {
		if !validText(q, maxStatementBytes, true) {
			return hypothesisErr("question_text")
		}
	}
	seen := map[string]bool{}
	for _, f := range h.Facts {
		if !factIDPattern.MatchString(f.ID) || seen[f.ID] {
			return hypothesisErr("fact_id")
		}
		seen[f.ID] = true
		if !validText(f.Statement, maxStatementBytes, true) || !validText(f.Why, maxStatementBytes, true) {
			return hypothesisErr("fact_text")
		}
		if err := validatePredicate(f.Predicate, len(h.Questions)); err != nil {
			return hypothesisErr(err.Error())
		}
		// 운영자 진술은 답이 있을 때만 참이다. 진술이 없어야 주장이 맞는다는 기대는 관찰로 확인할 수 없다.
		if f.Predicate.Kind == PredOperatorStatement && !f.ExpectUnderClaim {
			return hypothesisErr("operator_statement_expectation")
		}
	}
	return nil
}

// CommitInitial은 처음 가설을 판본 1로 확정한다. 처음 사실은 원본 회차의 저장 관찰부터 평가한다.
func CommitInitial(h Hypothesis) (Hypothesis, error) {
	if len(h.Withdrawn) != 0 {
		return Hypothesis{}, hypothesisErr("initial_withdrawal")
	}
	if err := validateShape(h); err != nil {
		return Hypothesis{}, err
	}
	out := cloneHypothesis(h)
	out.Revision = 1
	for i := range out.Facts {
		out.Facts[i].FromRound, out.Facts[i].Revision = 0, 1
	}
	return out, nil
}

// CommitRevision은 다음 판본을 검사해 확정한다. 규칙:
//   - 이전 판본의 사실은 술어·기대를 그대로 남기거나(문구만 다듬을 수 있음) 이유와 함께 뺀다. 조용히 바꾸지 못한다.
//   - 이미 빠진 사실 기록은 그대로 이어진다. 한 번 쓴 사실 ID는 다시 쓰지 못한다.
//   - 새 사실은 nextRound부터의 관찰로만 평가한다(결과를 본 뒤 맞춘 사실을 이미 본 관찰로 채우지 못함, 사전 등록).
//   - 질문은 늘리기만 한다. 이전 질문 번호의 문구는 바뀌지 않는다(답의 뜻이 바뀌지 않게).
func CommitRevision(prev, next Hypothesis, nextRound int) (Hypothesis, error) {
	if prev.Revision < 1 || nextRound < 1 {
		return Hypothesis{}, hypothesisErr("revision_base")
	}
	if err := validateShape(next); err != nil {
		return Hypothesis{}, err
	}
	if len(next.Questions) < len(prev.Questions) {
		return Hypothesis{}, hypothesisErr("question_removed")
	}
	for i, q := range prev.Questions {
		if next.Questions[i] != q {
			return Hypothesis{}, hypothesisErr("question_changed")
		}
	}
	used, alreadyWithdrawn := map[string]bool{}, map[string]bool{}
	for _, w := range prev.Withdrawn {
		used[w.Fact.ID], alreadyWithdrawn[w.Fact.ID] = true, true
	}
	prevFacts := map[string]Fact{}
	for _, f := range prev.Facts {
		prevFacts[f.ID] = f
		used[f.ID] = true
	}
	out := cloneHypothesis(next)
	out.Revision = prev.Revision + 1
	// 이전 빠짐 기록은 모델이 다시 적었든 안 적었든 프로그램 기록을 그대로 잇는다. 새 빠짐만 모델 글에서 받는다.
	out.Withdrawn = append([]Withdrawal(nil), prev.Withdrawn...)
	newlyWithdrawn := map[string]bool{}
	for _, w := range next.Withdrawn {
		if alreadyWithdrawn[w.Fact.ID] {
			// 모델이 이전 빠짐 기록을 다시 적은 것이다. 프로그램 기록을 이미 이었으므로 넘긴다.
			continue
		}
		old, ok := prevFacts[w.Fact.ID]
		if !ok || newlyWithdrawn[w.Fact.ID] || !validText(w.Reason, maxReasonBytes, true) {
			return Hypothesis{}, hypothesisErr("withdrawal_invalid")
		}
		newlyWithdrawn[w.Fact.ID] = true
		out.Withdrawn = append(out.Withdrawn, Withdrawal{Fact: old, Reason: w.Reason, Revision: out.Revision})
	}
	kept := map[string]bool{}
	for i, f := range out.Facts {
		old, existed := prevFacts[f.ID]
		switch {
		case existed && newlyWithdrawn[f.ID]:
			return Hypothesis{}, hypothesisErr("fact_kept_and_withdrawn")
		case existed:
			if !reflect.DeepEqual(old.Predicate, f.Predicate) || old.ExpectUnderClaim != f.ExpectUnderClaim ||
				!reflect.DeepEqual(old.ExpectUnderNormal, f.ExpectUnderNormal) {
				return Hypothesis{}, hypothesisErr("fact_changed_without_withdrawal")
			}
			out.Facts[i].FromRound, out.Facts[i].Revision = old.FromRound, old.Revision
			kept[f.ID] = true
		case used[f.ID]:
			return Hypothesis{}, hypothesisErr("fact_id_reused")
		default:
			out.Facts[i].FromRound, out.Facts[i].Revision = nextRound, out.Revision
		}
	}
	for id := range prevFacts {
		if !kept[id] && !newlyWithdrawn[id] {
			return Hypothesis{}, hypothesisErr("fact_dropped_without_reason")
		}
	}
	return out, nil
}

func cloneHypothesis(h Hypothesis) Hypothesis {
	out := h
	out.Facts = append([]Fact(nil), h.Facts...)
	for i := range out.Facts {
		if h.Facts[i].ExpectUnderNormal != nil {
			v := *h.Facts[i].ExpectUnderNormal
			out.Facts[i].ExpectUnderNormal = &v
		}
	}
	out.Questions = append([]string(nil), h.Questions...)
	out.Withdrawn = append([]Withdrawal(nil), h.Withdrawn...)
	return out
}

// discriminating은 사실이 주장과 정상 동작을 가른다고 미리 밝혔는지다.
func (f Fact) discriminating() bool {
	return f.ExpectUnderNormal != nil && *f.ExpectUnderNormal != f.ExpectUnderClaim
}
