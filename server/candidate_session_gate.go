package server

import (
	"github.com/Autumn-27/artex/candidateverify"
	"github.com/Autumn-27/artex/claimverify"
)

// candidateEvidenceGateV3은 범용 검증 세션(llm/v2)의 판정 게이트다. 세 층을 모두 지나야 결정적 권고가 남는다:
//  1. v1 비교 검사(유형 무관): 원본·재현 근거 사용 가능, 비교 가능, 인증 문맥 유지, 재현 일관성, 구조 범위.
//  2. v2 검사 그대로: 재현 인용 규칙, 일반 오류만 있는 관찰 차단, 그리고 옛 주장 범주 하한. 범주 하한은 후보 유형 낱말로 정해지는
//     옛 규칙이라 새 엔진의 실행·계획에는 쓰지 않고, 알려진 범주에서 v2보다 약해지지 않게 막기만 한다(새 낱말은 더하지 않음).
//  3. 사전 등록 사실 검토(claimverify.ReviewFacts): 모델이 관찰 전에 정한 사실·기대를 프로그램이 관찰로 평가한다.
//
// 어느 층도 허용을 더하지 못하고 막기만 한다. 판정에 판본을 적어 재조회 때 같은 판본을 쓴다.
const candidateEvidenceGateV3 = "selected/evidence-gate-v3"

// CandidateSessionEvidence는 게이트 v3에 필요한 세션 자료다. 역할과 라운드는 승인된 라운드 계획·저장 기록에서 프로그램이 정한다.
type CandidateSessionEvidence struct {
	Hypothesis claimverify.Hypothesis
	Roles      map[candidateVerificationSourceRef]claimverify.Role
	Rounds     map[candidateVerificationSourceRef]int
}

// claimObserved는 봉인된 저장 관찰을 엔진 관찰로 바꾼다. 원문 없이 비민감 요청 조건 digest와 구조 근거만 넘긴다.
func claimObserved(row candidateverify.StoredObservationV2, role claimverify.Role, round int) claimverify.Observed {
	ref := sourceRefOf(row)
	o := row.Source.Observation
	return claimverify.Observed{Ref: claimverify.Ref{CallRef: ref.CallRef, AttemptRef: ref.AttemptRef, ObservationDigest: ref.ObservationDigest},
		Role: role, Round: round, Method: o.Method, Endpoint: o.Endpoint, QueryDigest: o.RequestQueryDigest, HeaderDigest: o.RequestHeaderDigest,
		AuthContext: o.RequestAuthContext, AccountRef: o.RequestAccountRef, Evidence: candidateverify.RowResponseEvidence(row)}
}

// candidateSessionObservations는 게이트 v3이 평가할 관찰이다: 원본(라운드 0)과 역할이 정해진 후속 관찰.
func candidateSessionObservations(c CandidateAssessmentContext) []claimverify.Observed {
	var out []claimverify.Observed
	if c.Original.OriginalObservation != nil {
		out = append(out, claimObserved(*c.Original.OriginalObservation, claimverify.RoleOriginal, 0))
	}
	if c.Session == nil {
		return out
	}
	for _, row := range c.Followup {
		ref := sourceRefOf(row)
		role, ok := c.Session.Roles[ref]
		if !ok {
			role = claimverify.RoleProbe
		}
		round, roundKnown := c.Session.Rounds[ref]
		if !roundKnown || round < 1 {
			role = claimverify.RoleProbe
		}
		out = append(out, claimObserved(row, role, round))
	}
	return out
}

func reviewCandidateEvidenceV3(c CandidateAssessmentContext) *CandidateEvidenceReview {
	if c.Session == nil {
		review := &CandidateEvidenceReview{Version: candidateEvidenceGateV3, Requirement: candidateEvidenceStructure,
			Comparisons: []candidateEvidenceComparison{}, ConfirmReason: evidenceReasonUnavailable, NegativeReason: evidenceReasonUnavailable}
		return finishReview(review)
	}
	// An unbound probe is neither an independent reproduction nor an approved
	// normal control. In particular it must not satisfy the old v2 input-effect
	// floor through a comparison with a reproduction.
	bound := c
	bound.Followup = nil
	for _, row := range c.Followup {
		ref := sourceRefOf(row)
		role := c.Session.Roles[ref]
		if round, ok := c.Session.Rounds[ref]; ok && round > 0 &&
			(role == claimverify.RoleReproduction || role == claimverify.RoleNormalControl) {
			bound.Followup = append(bound.Followup, row)
		}
	}
	review := reviewCandidateEvidenceV2(bound)
	review.Version = candidateEvidenceGateV3
	// 답한 질문은 v2 층이 읽는 같은 답변 기록에서 만든다(두 층이 서로 다른 답변을 보지 않게).
	answered := map[int]bool{}
	for _, a := range c.Answers {
		if a.QuestionIndex > 0 && a.QuestionIndex <= len(c.Session.Hypothesis.Questions) &&
			a.Question == c.Session.Hypothesis.Questions[a.QuestionIndex-1] {
			answered[a.QuestionIndex] = true
		}
	}
	facts := claimverify.ReviewFacts(c.Session.Hypothesis, candidateSessionObservations(bound), answered)
	review.Facts = &facts
	if !facts.ConfirmAllowed && review.ConfirmReason == "" {
		review.ConfirmReason = facts.ConfirmReason
	}
	if !facts.NegativeAllowed && review.NegativeReason == "" {
		review.NegativeReason = facts.NegativeReason
	}
	return finishReview(review)
}
