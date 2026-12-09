package server

import (
	"net/http"
	"testing"

	"github.com/Autumn-27/artex/claimverify"
)

func sessionGateContext(t *testing.T, class string, facts []claimverify.Fact, roles []claimverify.Role, c CandidateAssessmentContext) CandidateAssessmentContext {
	t.Helper()
	h, err := claimverify.CommitInitial(claimverify.Hypothesis{Version: claimverify.HypothesisVersion, Claim: "claim", NormalHypothesis: "normal", Facts: facts})
	if err != nil {
		t.Fatal(err)
	}
	c.Original.Candidate.VulnClass = class
	c.EvidenceGate = candidateEvidenceGateV3
	c.Session = &CandidateSessionEvidence{Hypothesis: h, Roles: map[candidateVerificationSourceRef]claimverify.Role{}, Rounds: map[candidateVerificationSourceRef]int{}}
	for i, row := range c.Followup {
		c.Session.Roles[sourceRefOf(row)] = roles[i]
		c.Session.Rounds[sourceRefOf(row)] = 1
	}
	return c
}

func expectFalse() *bool { v := false; return &v }

// 게이트 v3은 v1 비교·v2 검사·사전 등록 사실 검토를 모두 지나야 허용한다. 어느 층도 허용을 더하지 못한다.
func TestCandidateEvidenceGateV3Layers(t *testing.T) {
	stack := gateEvidence(500, "application/json", `{"error":"x","trace":"Traceback (most recent call last):\n  File \"/srv/a.py\", line 1"}`, http.Header{})
	ok := gateEvidence(200, "application/json", `{"rows":[{"id":1}]}`, http.Header{})
	signal := claimverify.Fact{ID: "trace", Statement: "s", Why: "w", ExpectUnderClaim: true, ExpectUnderNormal: expectFalse(),
		Predicate: claimverify.Predicate{Kind: claimverify.PredErrorSignal, Field: "stack_trace"}}
	repro := []claimverify.Role{claimverify.RoleReproduction}

	// 모든 층 통과: 이름 목록과 무관한 새 유형 낱말이어도 같은 경로로 허용된다.
	c := sessionGateContext(t, "unlisted_new_behavior", []claimverify.Fact{signal}, repro, gateV2Context(t, "x", stack, []v2Followup{{ev: stack}}))
	if r := reviewCandidateEvidence(c); r == nil || !r.ConfirmAllowed || r.Version != candidateEvidenceGateV3 || r.Facts == nil {
		t.Fatalf("all layers pass: %+v", r)
	}
	// 사실이 어긋나면 v2가 허용해도 막는다.
	c = sessionGateContext(t, "unlisted_new_behavior", []claimverify.Fact{signal}, repro, gateV2Context(t, "x", ok, []v2Followup{{ev: ok}}))
	if r := reviewCandidateEvidence(c); r.ConfirmAllowed || r.ConfirmReason != claimverify.ReasonFactContradicted || !r.NegativeAllowed {
		t.Fatalf("contradicted fact must block confirm and allow observed refutation: %+v", r)
	}
	// 옛 범주 하한은 막기만 한다: 입력 처리 낱말 후보는 구체 신호·입력 대비 없이 확정할 수 없다(사실 검토가 허용해도).
	status := claimverify.Fact{ID: "ok", Statement: "s", Why: "w", ExpectUnderClaim: true, ExpectUnderNormal: expectFalse(),
		Predicate: claimverify.Predicate{Kind: claimverify.PredJSONFieldPresent, Field: "rows[].id"}}
	c = sessionGateContext(t, "sql_injection", []claimverify.Fact{status}, repro, gateV2Context(t, "x", ok, []v2Followup{{ev: ok}}))
	if r := reviewCandidateEvidence(c); r.ConfirmAllowed || r.Facts == nil || !r.Facts.ConfirmAllowed {
		t.Fatalf("legacy floor must still block a known category: %+v", r)
	}
	// 역할은 세션 기록이 정한다: 대조로 정해진 관찰은 재현이 아니다.
	c = sessionGateContext(t, "unlisted_new_behavior", []claimverify.Fact{signal}, []claimverify.Role{claimverify.RoleNormalControl},
		gateV2Context(t, "x", stack, []v2Followup{{ev: stack}}))
	if r := reviewCandidateEvidence(c); r.ConfirmAllowed || r.NegativeAllowed {
		t.Fatalf("control must not count as reproduction: %+v", r)
	}
	// 세션 자료 없이 v3 판본을 쓰면 막는다(옛 문맥 예외 없음).
	c.Session = nil
	if r := reviewCandidateEvidence(c); r.ConfirmAllowed || r.NegativeAllowed {
		t.Fatalf("v3 without session must block: %+v", r)
	}
}

func TestCandidateEvidenceGateV3RequiresCitedReproduction(t *testing.T) {
	stack := gateEvidence(500, "application/json", `{"error":"x","trace":"Traceback (most recent call last):\n  File \"/srv/a.py\", line 1"}`, http.Header{})
	fact := claimverify.Fact{ID: "trace", Statement: "s", Why: "w", ExpectUnderClaim: true, ExpectUnderNormal: expectFalse(),
		Predicate: claimverify.Predicate{Kind: claimverify.PredErrorSignal, Field: "stack_trace"}}
	c := sessionGateContext(t, "unlisted_new_behavior", []claimverify.Fact{fact},
		[]claimverify.Role{claimverify.RoleReproduction, claimverify.RoleNormalControl},
		gateV2Context(t, "x", stack, []v2Followup{{ev: stack}, {kind: "normal_control", query: "different", ev: stack}}))
	original, reproduction, control := sourceRefOf(*c.Original.OriginalObservation), sourceRefOf(c.Followup[0]), sourceRefOf(c.Followup[1])
	if got := parseWithSources(t, c, "confirmed", []candidateVerificationSourceRef{original, reproduction}); got.Verdict != "confirmed" {
		t.Fatalf("v3 full citation: %+v", got)
	}
	if got := parseWithSources(t, c, "confirmed", []candidateVerificationSourceRef{original, control}); got.Verdict != "insufficient" || got.Reason != evidenceReasonReproUncited {
		t.Fatalf("v3 control cannot replace reproduction: %+v", got)
	}
	if got := parseWithSources(t, c, "confirmed", []candidateVerificationSourceRef{reproduction, control}); got.Verdict != "insufficient" || got.Reason != evidenceReasonOriginalUncited {
		t.Fatalf("v3 requires original citation: %+v", got)
	}
}

func TestCandidateEvidenceGateV3ProbeCannotSatisfyLegacyContrast(t *testing.T) {
	plain := gateEvidence(200, "application/json", `{"rows":[{"id":1}]}`, http.Header{})
	changed := gateEvidence(200, "application/json", `{"rows":[{"id":1}],"extra":true}`, http.Header{})
	fact := claimverify.Fact{ID: "rows", Statement: "s", Why: "w", ExpectUnderClaim: true, ExpectUnderNormal: expectFalse(),
		Predicate: claimverify.Predicate{Kind: claimverify.PredJSONFieldPresent, Field: "rows[].id"}}
	c := sessionGateContext(t, "sql_injection", []claimverify.Fact{fact},
		[]claimverify.Role{claimverify.RoleReproduction, claimverify.RoleProbe},
		gateV2Context(t, "x", plain, []v2Followup{{ev: plain}, {kind: "normal_control", query: "different", ev: changed}}))
	r := reviewCandidateEvidence(c)
	if r.Facts == nil || !r.Facts.ConfirmAllowed || r.ConfirmAllowed {
		t.Fatalf("unbound probe must not satisfy the old input contrast: %+v", r)
	}
}

func TestCandidateEvidenceGateV3OperatorAnswerMatchesQuestion(t *testing.T) {
	stack := gateEvidence(500, "application/json", `{"error":"x","trace":"Traceback (most recent call last):\n  File \"/srv/a.py\", line 1"}`, http.Header{})
	c := gateV2Context(t, "unlisted_new_behavior", stack, []v2Followup{{ev: stack}}, "yes")
	question := "Is this detail permitted for this caller?"
	h, err := claimverify.CommitInitial(claimverify.Hypothesis{Version: claimverify.HypothesisVersion, Claim: "claim",
		NormalHypothesis: "normal", Questions: []string{question}, Facts: []claimverify.Fact{
			{ID: "trace", Statement: "s", Why: "w", ExpectUnderClaim: true, ExpectUnderNormal: expectFalse(),
				Predicate: claimverify.Predicate{Kind: claimverify.PredErrorSignal, Field: "stack_trace"}},
			{ID: "rule", Statement: "s", Why: "w", ExpectUnderClaim: true,
				Predicate: claimverify.Predicate{Kind: claimverify.PredOperatorStatement, Field: "1"}},
		}})
	if err != nil {
		t.Fatal(err)
	}
	c.EvidenceGate = candidateEvidenceGateV3
	c.Session = &CandidateSessionEvidence{Hypothesis: h, Roles: map[candidateVerificationSourceRef]claimverify.Role{},
		Rounds: map[candidateVerificationSourceRef]int{}}
	ref := sourceRefOf(c.Followup[0])
	c.Session.Roles[ref], c.Session.Rounds[ref] = claimverify.RoleReproduction, 1
	if r := reviewCandidateEvidence(c); r.ConfirmAllowed || r.Facts == nil || r.Facts.ConfirmReason != claimverify.ReasonFactUnresolved {
		t.Fatalf("answer to another question must not satisfy this fact: %+v", r)
	}
	c.Answers[0].Question = question
	if r := reviewCandidateEvidence(c); !r.ConfirmAllowed {
		t.Fatalf("exactly bound answer should satisfy the fact: %+v", r)
	}
}
