package claimverify

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/responseevidence"
)

// 시험은 실제 응답 근거 추출기(responseevidence.Extract)로 만든 근거만 쓴다. 엔진이 손으로 맞춘 근거에만 통하지 않게 한다.

func extract(status int, contentType, body string, headers map[string]string) responseevidence.Evidence {
	h := http.Header{}
	h.Set("Content-Type", contentType)
	for k, v := range headers {
		h.Set(k, v)
	}
	return responseevidence.Extract(responseevidence.Response{Received: true, Complete: true, StatusCode: status, Method: "GET",
		ContentType: contentType, Header: h, Body: []byte(body)}, responseevidence.DefaultLimits(), nil)
}

var obsSeq int

func obs(role Role, round int, method, endpoint, query string, ev responseevidence.Evidence) Observed {
	obsSeq++
	return Observed{Ref: Ref{CallRef: fmt.Sprintf("call-%d", obsSeq), AttemptRef: fmt.Sprintf("attempt-%d", obsSeq),
		ObservationDigest: strings.Repeat(fmt.Sprintf("%x", obsSeq%16), 64)}, Role: role, Round: round, Method: method, Endpoint: endpoint,
		QueryDigest: query, AuthContext: "none", Evidence: ev}
}

func boolp(v bool) *bool { return &v }

func fact(id, kind, field, value, compare string, claim bool, normal *bool) Fact {
	return Fact{ID: id, Statement: "statement " + id, Why: "why " + id, Predicate: Predicate{Kind: kind, Field: field, Value: value, Compare: compare},
		ExpectUnderClaim: claim, ExpectUnderNormal: normal}
}

func hyp(t *testing.T, facts []Fact, questions ...string) Hypothesis {
	t.Helper()
	h, err := CommitInitial(Hypothesis{Version: HypothesisVersion, Claim: "claim", NormalHypothesis: "normal", Facts: facts, Questions: questions})
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	return h
}

// S1·S2·S3·S8: 서로 다른 주장(이름 목록에 없는 새 주장 포함)과 서로 다른 응답 구조를 같은 평가기·같은 술어 목록으로 다룬다.
// 시험 안에서도 취약점 이름으로 갈래를 만들지 않는다: 사례는 주장 문장과 사실 목록만 다르다.
func TestSameEngineDifferentClaimsAndServices(t *testing.T) {
	jsonErr := extract(500, "application/json", `{"error":"x","trace":"Traceback (most recent call last):\n  File \"/srv/app.py\", line 3"}`, nil)
	htmlErr := extract(500, "text/html", `<html><body><pre>java.lang.IllegalStateException: boom
	at com.example.Foo.bar(Foo.java:10)</pre></body></html>`, nil)
	jsonOK := extract(200, "application/json", `{"items":[{"id":1,"name":"a"}],"build":{"commit":"abc","debug":true}}`, nil)
	jsonPlain := extract(200, "application/json", `{"items":[{"id":1,"name":"a"}]}`, nil)
	noFrame := extract(200, "text/html", `<html><body>hi</body></html>`, nil)
	cases := []struct {
		name  string
		facts []Fact
		obs   []Observed
	}{
		{"configuration header absent", []Fact{fact("frame_header", PredHeaderPresent, "X-Frame-Options", "", "", false, boolp(true))},
			[]Observed{obs(RoleOriginal, 0, "GET", "/a", "q0", noFrame), obs(RoleReproduction, 1, "GET", "/a", "q0", noFrame)}},
		{"error detail on json service", []Fact{fact("trace", PredErrorSignal, responseevidence.SignalStackTrace, "", "", true, boolp(false))},
			[]Observed{obs(RoleOriginal, 0, "GET", "/api/x", "q1", jsonErr), obs(RoleReproduction, 1, "GET", "/api/x", "q1", jsonErr)}},
		{"same kind of claim on html service", []Fact{fact("trace", PredErrorSignal, responseevidence.SignalStackTrace, "", "", true, boolp(false))},
			[]Observed{obs(RoleOriginal, 0, "GET", "/page", "q2", htmlErr), obs(RoleReproduction, 2, "GET", "/page", "q2", htmlErr)}},
		{"unregistered claim: input toggles hidden build metadata", []Fact{
			fact("meta", PredJSONFieldPresent, "build.commit", "", "", true, boolp(false)),
			fact("toggle", PredStructureDiffers, "build", "", CompareReproductionControl, true, boolp(false))},
			[]Observed{obs(RoleOriginal, 0, "GET", "/list", "q-debug", jsonOK), obs(RoleReproduction, 1, "GET", "/list", "q-debug", jsonOK),
				obs(RoleNormalControl, 1, "GET", "/list", "q-plain", jsonPlain)}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := ReviewFacts(hyp(t, c.facts), c.obs, nil)
			if !r.ConfirmAllowed || len(r.Discriminating) == 0 {
				t.Fatalf("confirm should be allowed: %+v", r)
			}
			if r.NegativeAllowed {
				t.Fatalf("negative must need an observed contradiction: %+v", r)
			}
		})
	}
}

// S5: 정상 동작이 취약점처럼 보인 사례는 실제 비교 관찰로 반박되거나 판단 불가로 남는다.
func TestNormalBehaviorRefutedOnlyByObservation(t *testing.T) {
	same := extract(200, "application/json", `{"items":[{"id":1}]}`, nil)
	facts := []Fact{fact("varies", PredStructureDiffers, "", "", CompareReproductionControl, true, boolp(false))}
	r := ReviewFacts(hyp(t, facts), []Observed{obs(RoleOriginal, 0, "GET", "/s", "a", same), obs(RoleReproduction, 1, "GET", "/s", "a", same),
		obs(RoleNormalControl, 1, "GET", "/s", "b", same)}, nil)
	if r.ConfirmAllowed || !r.NegativeAllowed || r.ConfirmReason != ReasonFactContradicted {
		t.Fatalf("observed identical structure must refute, not confirm: %+v", r)
	}
	// 대조가 실패 응답이면 비교할 수 없다: 반박도 확정도 하지 않는다(요청 실패는 반박이 아님).
	failed := extract(500, "text/plain", "Internal Server Error", nil)
	r = ReviewFacts(hyp(t, facts), []Observed{obs(RoleOriginal, 0, "GET", "/s", "a", same), obs(RoleReproduction, 1, "GET", "/s", "a", same),
		obs(RoleNormalControl, 1, "GET", "/s", "b", failed)}, nil)
	if r.ConfirmAllowed || r.NegativeAllowed || r.ConfirmReason != ReasonFactUnresolved {
		t.Fatalf("unsuccessful control must stay unresolved: %+v", r)
	}
}

// 구조가 상한으로 잘렸으면 필드가 없다고 말하지 않는다(모름 → 확정·반박 둘 다 막음).
func TestTruncatedStructureIsUnknownNotAbsent(t *testing.T) {
	var b strings.Builder
	b.WriteString("{")
	for i := 0; i < 80; i++ {
		fmt.Fprintf(&b, `"f%02d":%d,`, i, i)
	}
	b.WriteString(`"zz":1}`)
	big := extract(200, "application/json", b.String(), nil)
	if big.JSON == nil || big.JSON.FieldsOmitted == 0 {
		t.Fatalf("fixture must exceed the field limit: %+v", big.JSON)
	}
	facts := []Fact{fact("secret", PredJSONFieldPresent, "password_hash", "", "", false, boolp(true))}
	r := ReviewFacts(hyp(t, facts), []Observed{obs(RoleOriginal, 0, "GET", "/u", "a", big), obs(RoleReproduction, 1, "GET", "/u", "a", big)}, nil)
	if r.Facts[0].State != OutcomeUnknown || r.ConfirmAllowed || r.NegativeAllowed {
		t.Fatalf("absence under truncation must be unknown: %+v", r)
	}
}

func TestPartialResponseCannotConfirmOrRefuteStatusOrHeaders(t *testing.T) {
	complete := extract(200, "application/json", `{"ok":true}`, nil)
	partial := responseevidence.Extract(responseevidence.Response{Received: true, Truncated: true, StatusCode: 200,
		Method: "GET", ContentType: "application/json", Header: http.Header{"X-Frame-Options": {"DENY"}}},
		responseevidence.DefaultLimits(), nil)
	for _, predicate := range []Predicate{
		{Kind: PredStatusClass, Value: "2xx"},
		{Kind: PredHeaderPresent, Field: "X-Frame-Options"},
	} {
		for _, want := range []bool{true, false} {
			h := hyp(t, []Fact{{ID: "partial", Statement: "s", Why: "w", Predicate: predicate,
				ExpectUnderClaim: want, ExpectUnderNormal: boolp(!want)}})
			r := ReviewFacts(h, []Observed{obs(RoleOriginal, 0, "GET", "/r", "a", complete),
				obs(RoleReproduction, 1, "GET", "/r", "a", partial)}, nil)
			if r.Facts[0].State != OutcomeUnknown || r.ConfirmAllowed || r.NegativeAllowed {
				t.Fatalf("partial response used as evidence for %s=%v: %+v", predicate.Kind, want, r)
			}
		}
	}
	h := hyp(t, []Fact{fact("changed", PredStatusDiffers, "", "", CompareOriginalReproduction, true, boolp(false))})
	r := ReviewFacts(h, []Observed{obs(RoleOriginal, 0, "GET", "/r", "a", complete),
		obs(RoleReproduction, 1, "GET", "/r", "a", partial)}, nil)
	if r.Facts[0].State != OutcomeUnknown || r.ConfirmAllowed || r.NegativeAllowed {
		t.Fatalf("partial response used in pair comparison: %+v", r)
	}
}

func TestBodyLimitCannotProveMissingStructure(t *testing.T) {
	for _, tc := range []struct {
		name, media, body string
		predicate         Predicate
	}{
		{"json field", "application/json", `{"padding":"` + strings.Repeat("x", 200) + `","late":true}`,
			Predicate{Kind: PredJSONFieldPresent, Field: "late"}},
		{"json error", "application/json", `{"padding":"` + strings.Repeat("x", 200) + `","error":"oops"}`,
			Predicate{Kind: PredJSONErrorShape}},
		{"html input", "text/html", `<html><body>` + strings.Repeat("x", 200) + `<form><input name="late"></form></body></html>`,
			Predicate{Kind: PredHTMLInputPresent, Field: "late"}},
		{"html password", "text/html", `<html><body>` + strings.Repeat("x", 200) + `<form><input type="password"></form></body></html>`,
			Predicate{Kind: PredHTMLPasswordInput}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ev := responseevidence.Extract(responseevidence.Response{Received: true, Complete: true, StatusCode: 200,
				Method: "GET", ContentType: tc.media, Body: []byte(tc.body)}, responseevidence.Limits{MaxBodyBytes: 64}, nil)
			if ev.State != responseevidence.StateLimited || len(ev.Limits) == 0 {
				t.Fatalf("fixture is not body-limited: %+v", ev)
			}
			for _, expected := range []bool{true, false} {
				h := hyp(t, []Fact{{ID: "late", Statement: "s", Why: "w", Predicate: tc.predicate,
					ExpectUnderClaim: expected, ExpectUnderNormal: boolp(!expected)}})
				r := ReviewFacts(h, []Observed{obs(RoleOriginal, 0, "GET", "/r", "a", ev),
					obs(RoleReproduction, 1, "GET", "/r", "a", ev)}, nil)
				if r.Facts[0].State != OutcomeUnknown || r.ConfirmAllowed || r.NegativeAllowed {
					t.Fatalf("limited body proved missing structure (%v): %+v", expected, r)
				}
			}
		})
	}
}

// 업무 규칙은 운영자 진술로만 채워진다. 답이 오기 전에는 확정할 수 없다.
func TestOperatorStatementRequiredBeforeConfirm(t *testing.T) {
	user := extract(200, "application/json", `{"user":{"email":"a@example.test","role":"member"}}`, nil)
	facts := []Fact{fact("exposed", PredJSONFieldNonEmpty, "user.email", "", "", true, nil),
		fact("rule", PredOperatorStatement, "1", "", "", true, nil)}
	h := hyp(t, facts, "Should anonymous callers see user email addresses?")
	observations := []Observed{obs(RoleOriginal, 0, "GET", "/p", "a", user), obs(RoleReproduction, 1, "GET", "/p", "a", user)}
	if r := ReviewFacts(h, observations, nil); r.ConfirmAllowed || r.ConfirmReason != ReasonFactUnresolved {
		t.Fatalf("unanswered business rule must block: %+v", r)
	}
	// 답이 와도 정상 기대를 밝힌 관찰 사실이 없으면 주장과 정상 동작을 가르지 못한다.
	if r := ReviewFacts(h, observations, map[int]bool{1: true}); r.ConfirmAllowed || r.ConfirmReason != ReasonNotDiscriminated {
		t.Fatalf("answer alone must not discriminate: %+v", r)
	}
	facts[0].ExpectUnderNormal = boolp(false)
	if r := ReviewFacts(hyp(t, facts, h.Questions[0]), observations, map[int]bool{1: true}); !r.ConfirmAllowed {
		t.Fatalf("stated rule with discriminating observation should allow: %+v", r)
	}
}

// S4: 첫 관찰이 가설과 어긋나면 판본을 고친다. 빠진 사실의 반대 관찰은 확정을 계속 막고, 새 사실은 이후 라운드 관찰로만 평가한다.
func TestRevisionCannotLowerRequirements(t *testing.T) {
	plain := extract(200, "application/json", `{"ok":true}`, nil)
	withField := extract(200, "application/json", `{"ok":true,"debug":{"sql":"select"}}`, nil)
	h1 := hyp(t, []Fact{fact("leak", PredJSONFieldPresent, "debug", "", "", true, boolp(false))})
	round1 := []Observed{obs(RoleOriginal, 0, "GET", "/r", "a", plain), obs(RoleReproduction, 1, "GET", "/r", "a", plain)}
	if r := ReviewFacts(h1, round1, nil); r.ConfirmReason != ReasonFactContradicted {
		t.Fatalf("first hypothesis should be contradicted: %+v", r)
	}
	next := Hypothesis{Version: HypothesisVersion, Claim: "revised", NormalHypothesis: "normal",
		Facts:     []Fact{fact("ok_true", PredJSONFieldPresent, "ok", "", "", true, boolp(false))},
		Withdrawn: []Withdrawal{{Fact: Fact{ID: "leak"}, Reason: "field name was a guess"}}}
	h2, err := CommitRevision(h1, next, 2)
	if err != nil {
		t.Fatal(err)
	}
	if h2.Revision != 2 || h2.Facts[0].FromRound != 2 || len(h2.Withdrawn) != 1 || h2.Withdrawn[0].Fact.Predicate.Kind != PredJSONFieldPresent {
		t.Fatalf("revision bookkeeping wrong: %+v", h2)
	}
	// 새 사실은 라운드 1(판본 전) 재현으로 채워지지 않는다.
	if r := ReviewFacts(h2, round1, nil); r.Facts[0].State != OutcomeNotEvaluated {
		t.Fatalf("new fact must wait for a later round: %+v", r)
	}
	// 라운드 2 재현으로 새 사실이 뒷받침돼도, 빠진 사실의 반대 관찰이 남아 확정을 막는다.
	round2 := append(round1, obs(RoleReproduction, 2, "GET", "/r", "a", plain))
	r := ReviewFacts(h2, round2, nil)
	if r.Facts[0].Bearing != BearingSupports || r.ConfirmAllowed || r.ConfirmReason != ReasonFactContradicted {
		t.Fatalf("withdrawal must not erase a contradiction: %+v", r)
	}
	// 반대로 원래 사실이 맞았던 다른 세션에서는 같은 판본 흐름이 확정을 허용한다(규칙이 결과만 보고 막지 않음).
	h1b := hyp(t, []Fact{fact("leak", PredJSONFieldPresent, "debug", "", "", true, boolp(false))})
	good := []Observed{obs(RoleOriginal, 0, "GET", "/r", "a", withField), obs(RoleReproduction, 1, "GET", "/r", "a", withField)}
	if r := ReviewFacts(h1b, good, nil); !r.ConfirmAllowed {
		t.Fatalf("supported pre-registered fact should allow: %+v", r)
	}
}

func TestRevisionRulesRejectSilentChanges(t *testing.T) {
	base := hyp(t, []Fact{fact("a", PredStatusClass, "", "2xx", "", true, nil), fact("b", PredBodyEmpty, "", "", "", false, boolp(true))}, "Q1?")
	mk := func(facts []Fact, w []Withdrawal, q ...string) Hypothesis {
		return Hypothesis{Version: HypothesisVersion, Claim: "c", NormalHypothesis: "n", Facts: facts, Withdrawn: w, Questions: q}
	}
	keepA, keepB := base.Facts[0], base.Facts[1]
	changedB := keepB
	changedB.ExpectUnderClaim = true
	for name, next := range map[string]Hypothesis{
		"dropped silently":       mk([]Fact{keepA}, nil, "Q1?"),
		"expectation flipped":    mk([]Fact{keepA, changedB}, nil, "Q1?"),
		"withdrawn id reused":    mk([]Fact{keepA, fact("b", PredMediaClass, "", "json", "", true, nil)}, []Withdrawal{{Fact: Fact{ID: "b"}, Reason: "r"}}, "Q1?"),
		"question rewritten":     mk([]Fact{keepA, keepB}, nil, "Q1 changed?"),
		"question removed":       mk([]Fact{keepA, keepB}, nil),
		"withdrawal no reason":   mk([]Fact{keepA}, []Withdrawal{{Fact: Fact{ID: "b"}}}, "Q1?"),
		"withdraw unknown fact":  mk([]Fact{keepA, keepB}, []Withdrawal{{Fact: Fact{ID: "zz"}, Reason: "r"}}, "Q1?"),
		"untracked header":       mk([]Fact{keepA, keepB, fact("h", PredHeaderPresent, "X-Custom", "", "", true, nil)}, nil, "Q1?"),
		"unknown predicate kind": mk([]Fact{keepA, keepB, fact("k", "regex_match", "x", "", "", true, nil)}, nil, "Q1?"),
	} {
		if _, err := CommitRevision(base, next, 1); !errors.Is(err, ErrHypothesis) {
			t.Errorf("%s: want rejection, got %v", name, err)
		}
	}
	if _, err := CommitRevision(base, mk([]Fact{keepA, keepB, fact("c", PredMediaClass, "", "json", "", true, nil)}, nil, "Q1?", "Q2?"), 1); err != nil {
		t.Fatalf("adding a fact and a question is allowed: %v", err)
	}
}

func session(t *testing.T, h *Hypothesis, observations ...Observed) SessionState {
	t.Helper()
	return SessionState{CandidateID: 7, Hypothesis: h, Observations: observations, Sent: map[string]int{}}
}

func proposal(decision string) RoundProposal {
	return RoundProposal{Version: ProposalVersion, CandidateID: 7, Decision: decision, Reason: "because"}
}

// S7·Q6: 저장 관찰로 충분하면 새 요청 없이 결론을 내고, 이미 풀린 사실을 위한 행동은 계획되지 않는다.
func TestStoredEvidenceConcludesWithoutNewRequests(t *testing.T) {
	ev := extract(200, "text/html", `<html><body>x</body></html>`, nil)
	o := obs(RoleOriginal, 0, "GET", "/a", "q", ev)
	r := obs(RoleReproduction, 0, "GET", "/a", "q", ev)
	p := proposal(DecisionGather)
	p.Hypothesis = &Hypothesis{Version: HypothesisVersion, Claim: "c", NormalHypothesis: "n",
		Facts: []Fact{fact("hdr", PredHeaderPresent, "Content-Security-Policy", "", "", false, boolp(true))}}
	p.Actions = []ProposedAction{{Purpose: "again", Method: "GET", Path: "/a", Facts: []string{"hdr"}}}
	tr, err := Decide(session(t, nil, o, r), p, DefaultBudget())
	if err != nil {
		t.Fatal(err)
	}
	if tr.Next != NextConclude || tr.Reason != ReasonNoUsefulAction || !tr.Review.ConfirmAllowed || len(tr.Dropped) != 1 || tr.Dropped[0].Reason != ReasonNotBound {
		t.Fatalf("resolved fact must not justify a new request: %+v", tr)
	}
	c := proposal(DecisionConclude)
	c.Hypothesis = p.Hypothesis
	c.Conclusion = &Conclusion{Verdict: VerdictConfirmed, Reason: "r", NormalExplanation: "n", Sources: []Ref{o.Ref, r.Ref}}
	tr, err = Decide(session(t, nil, o, r), c, DefaultBudget())
	if err != nil || tr.Next != NextConclude {
		t.Fatalf("conclude: %v %+v", err, tr)
	}
	if v, reason := GateConclusion(*tr.Conclusion, tr.Review, []Observed{o, r}); v != VerdictConfirmed || reason != "" {
		t.Fatalf("stored-only confirmation should pass: %s %s", v, reason)
	}
	only := *tr.Conclusion
	only.Sources = []Ref{o.Ref}
	if v, reason := GateConclusion(only, tr.Review, []Observed{o, r}); v != VerdictInsufficient || reason != ReasonReproductionUncited {
		t.Fatalf("uncited reproduction must downgrade: %s %s", v, reason)
	}
}

// S4·피드백: 관찰 결과가 다음 행동을 바꾼다. 처음엔 재현을, 재현 뒤 남은 대조 사실엔 대조 행동만 계획된다.
func TestNextActionsFollowObservations(t *testing.T) {
	ok := extract(200, "application/json", `{"rows":[{"id":1}],"total":1}`, nil)
	h := hyp(t, []Fact{fact("shape", PredStructureDiffers, "", "", CompareReproductionControl, true, boolp(false)),
		fact("ok", PredStatusClass, "", "2xx", "", true, nil)})
	s := session(t, &h, obs(RoleOriginal, 0, "GET", "/q", "a", ok))
	p := proposal(DecisionGather)
	p.Actions = []ProposedAction{{Purpose: "repeat", Method: "GET", Path: "/q", Query: map[string]string{"x": "1"}, Facts: []string{"ok", "shape"}},
		{Purpose: "control", Method: "GET", Path: "/q", Kind: "normal_control", Query: map[string]string{"x": "2"}, Facts: []string{"shape"}}}
	tr, err := Decide(s, p, DefaultBudget())
	if err != nil || tr.Next != NextPlanRound || len(tr.Actions) != 2 {
		t.Fatalf("round 1 should plan both: %v %+v", err, tr)
	}
	// 라운드 1 결과: 재현만 성공 응답, 대조는 실패 → status 사실은 풀렸고 shape만 남는다.
	s.Round = 1
	s.Usage = Usage{Rounds: 1, TargetRequests: 2, ModelCalls: 2}
	s.Observations = append(s.Observations, obs(RoleReproduction, 1, "GET", "/q", "a", ok),
		obs(RoleNormalControl, 1, "GET", "/q", "b", extract(502, "text/plain", "bad gateway", nil)))
	s.Sent = map[string]int{p.Actions[0].Key(): 1, p.Actions[1].Key(): 1}
	tr, err = Decide(s, p, DefaultBudget())
	if err != nil || tr.Next != NextPlanRound || len(tr.Actions) != 1 || tr.Actions[0].Kind != "normal_control" {
		t.Fatalf("round 2 should keep only the control: %v %+v", err, tr)
	}
	// 같은 대조를 상한까지 보냈으면 더 보내지 않는다.
	s.Sent[p.Actions[1].Key()] = DefaultMaxSameRequest
	tr, err = Decide(s, p, DefaultBudget())
	if err != nil || tr.Next != NextConclude || tr.Reason != ReasonNoUsefulAction {
		t.Fatalf("same request limit must stop repetition: %v %+v", err, tr)
	}
}

// S9: 지원하지 않는 능력만 필요한 주장은 허위 확정 없이 정확한 사유로 판단 불가다.
func TestUnsupportedCapabilityEndsInsufficient(t *testing.T) {
	ev := extract(200, "application/json", `{"a":1}`, nil)
	h := hyp(t, []Fact{fact("changed", PredValueDiffers, "a", "", CompareOriginalReproduction, true, boolp(false))})
	s := session(t, &h, obs(RoleOriginal, 0, "GET", "/w", "a", ev))
	p := proposal(DecisionGather)
	p.Actions = []ProposedAction{{Purpose: "write", Method: "POST", Path: "/w", Facts: []string{"changed"}},
		{Purpose: "body", Method: "GET", Path: "/w", Facts: []string{"changed"}, Body: []byte(`{"a":2}`)},
		{Purpose: "chain", Method: "GET", Path: "/w", Facts: []string{"changed"}, InputFrom: []byte(`{"ref":"call-1","path":"a"}`)}}
	tr, err := Decide(s, p, DefaultBudget())
	if err != nil {
		t.Fatal(err)
	}
	if tr.Next != NextConclude || tr.Conclusion.Verdict != VerdictInsufficient || tr.Reason != ReasonCapabilityUnsupported || len(tr.Dropped) != 3 ||
		tr.Dropped[0].Reason != ReasonWriteContract || tr.Dropped[1].Reason != ReasonBodyUnsupported || tr.Dropped[2].Reason != ReasonDynamicUnsupported {
		t.Fatalf("unsupported actions must end insufficient with exact reasons: %+v", tr)
	}
	cv := proposal(DecisionCannotVerify)
	cv.Limitations = "needs a state change"
	tr, err = Decide(s, cv, DefaultBudget())
	if err != nil || tr.Conclusion.Verdict != VerdictInsufficient || tr.Reason != ReasonUnverifiable {
		t.Fatalf("cannot_verify: %v %+v", err, tr)
	}
}

// 예산은 세션 전체에 누적된다. 남은 요청보다 많은 행동은 잘리고, 라운드·모델 호출 상한에 닿으면 결론으로 끝난다.
func TestCumulativeBudget(t *testing.T) {
	ev := extract(200, "application/json", `{"a":1}`, nil)
	h := hyp(t, []Fact{fact("x", PredJSONFieldPresent, "b", "", "", true, boolp(false))})
	s := session(t, &h, obs(RoleOriginal, 0, "GET", "/b", "a", ev))
	p := proposal(DecisionGather)
	for i := 0; i < 3; i++ {
		p.Actions = append(p.Actions, ProposedAction{Purpose: "p", Method: "GET", Path: fmt.Sprintf("/b%d", i), Facts: []string{"x"}})
	}
	b := DefaultBudget()
	s.Usage = Usage{Rounds: 1, TargetRequests: b.MaxTargetRequests - 2, ModelCalls: 2}
	tr, err := Decide(s, p, b)
	if err != nil || tr.Next != NextPlanRound || len(tr.Actions) != 2 || tr.Dropped[len(tr.Dropped)-1].Reason != ReasonRequestBudget {
		t.Fatalf("actions must be trimmed to the remaining requests: %v %+v", err, tr)
	}
	s.Usage = Usage{Rounds: b.MaxRounds, TargetRequests: 1, ModelCalls: 2}
	if tr, _ := Decide(s, p, b); tr.Next != NextConclude || tr.Reason != ReasonRoundBudget {
		t.Fatalf("round budget: %+v", tr)
	}
	s.Usage = Usage{Rounds: 1, TargetRequests: 1, ModelCalls: b.MaxModelCalls}
	if tr, _ := Decide(s, p, b); tr.Next != NextConclude || tr.Reason != ReasonModelBudget {
		t.Fatalf("model budget: %+v", tr)
	}
	s.Usage = Usage{ElapsedSeconds: b.MaxDurationSeconds}
	if tr, _ := Decide(s, p, b); tr.Next != NextConclude || tr.Reason != ReasonTimeBudget {
		t.Fatalf("time budget: %+v", tr)
	}
}

func TestBudgetFromLookup(t *testing.T) {
	env := map[string]string{EnvMaxRounds: "4", EnvMaxTargetRequests: " 12 "}
	b, err := BudgetFromLookup(func(k string) (string, bool) { v, ok := env[k]; return v, ok })
	if err != nil || b.MaxRounds != 4 || b.MaxTargetRequests != 12 || b.MaxModelCalls != DefaultMaxModelCalls {
		t.Fatalf("lookup: %v %+v", err, b)
	}
	for _, bad := range []map[string]string{{EnvMaxRounds: "x"}, {EnvMaxRounds: "0"}, {EnvMaxTargetRequests: "999"}, {EnvMaxModelCalls: "1"}} {
		if _, err := BudgetFromLookup(func(k string) (string, bool) { v, ok := bad[k]; return v, ok }); !errors.Is(err, ErrBudgetConfig) {
			t.Errorf("%v: want config error, got %v", bad, err)
		}
	}
}

// 모델 출력은 데이터다: 없는 관찰 인용·모르는 칸·후보 바꿔치기는 출력 전체를 버린다.
func TestProposalParsingAndBinding(t *testing.T) {
	ev := extract(200, "application/json", `{"a":1}`, nil)
	o := obs(RoleOriginal, 0, "GET", "/c", "a", ev)
	if _, err := ParseRoundProposal([]byte(`{"version":"claimverify/round-v1","candidate_id":7,"decision":"conclude","reason":"r","grant":"all"}`), 7); !errors.Is(err, ErrProposal) {
		t.Fatalf("unknown field must be rejected: %v", err)
	}
	if _, err := ParseRoundProposal([]byte(`{"version":"claimverify/round-v1","candidate_id":8,"decision":"conclude","reason":"r"}`), 7); !errors.Is(err, ErrProposal) {
		t.Fatalf("other candidate must be rejected: %v", err)
	}
	h := hyp(t, []Fact{fact("x", PredBodyEmpty, "", "", "", true, nil)})
	c := proposal(DecisionConclude)
	c.Conclusion = &Conclusion{Verdict: VerdictConfirmed, Reason: "r", NormalExplanation: "n", Sources: []Ref{{CallRef: "invented", AttemptRef: "a", ObservationDigest: o.Ref.ObservationDigest}}}
	if _, err := Decide(session(t, &h, o), c, DefaultBudget()); !errors.Is(err, ErrProposal) {
		t.Fatalf("invented source must be rejected: %v", err)
	}
	g := proposal(DecisionGather)
	g.Actions = []ProposedAction{{Purpose: "p", Method: "GET", Path: "/c", Facts: []string{"x"}, Basis: []string{"call-unknown"}}}
	if tr, err := Decide(session(t, &h, o), g, DefaultBudget()); err != nil || tr.Dropped[0].Reason != ReasonBasisUnknown {
		t.Fatalf("unknown basis must drop the action: %v %+v", err, tr)
	}
	ask := proposal(DecisionAsk)
	if _, err := Decide(session(t, &h, o), ask, DefaultBudget()); !errors.Is(err, ErrProposal) {
		t.Fatalf("ask without open question must be rejected: %v", err)
	}
}

func TestRoundInputCarriesCatalogAndStaysBounded(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{"rows":[`)
	for i := 0; i < 40; i++ {
		fmt.Fprintf(&b, `{"field_%02d_with_a_long_name":"%s"},`, i, strings.Repeat("v", 20))
	}
	b.WriteString(`{"end":1}]}`)
	big := extract(200, "application/json", b.String(), nil)
	h := hyp(t, []Fact{fact("x", PredJSONFieldPresent, "rows[].end", "", "", true, boolp(false))})
	var observations []Observed
	observations = append(observations, obs(RoleOriginal, 0, "GET", "/big", "a", big))
	for i := 0; i < 60; i++ {
		observations = append(observations, obs(RoleProbe, 0, "GET", fmt.Sprintf("/p%d", i), "a", big))
	}
	s := session(t, &h, observations...)
	raw, err := BuildRoundInput(s, CandidateBrief{ID: 7, VulnClass: "anything", Name: "n", Summary: "s", Evidence: strings.Repeat("e", 20000)}, nil, nil, DefaultBudget())
	if err != nil || len(raw) > MaxInputBytes {
		t.Fatalf("input must fit: %v %d", err, len(raw))
	}
	text := string(raw)
	for _, want := range []string{`"predicate_catalog"`, `"action_capabilities"`, `"fact_review"`, `"response_evidence_omitted":true`, `"evidence_truncated":true`, PredStructureDiffers} {
		if !strings.Contains(text, want) {
			t.Errorf("input lacks %s", want)
		}
	}
	if strings.Index(text, `"role":"original"`) > strings.Index(text, `"role":"probe"`) {
		t.Fatal("original must come first")
	}
}

// 모델이 이전 빠짐 기록을 판본 번호 없이 다시 적어도 새 빠짐으로 오해하지 않는다.
func TestRevisionToleratesEchoedWithdrawal(t *testing.T) {
	h1 := hyp(t, []Fact{fact("a", PredBodyEmpty, "", "", "", true, nil), fact("b", PredCookieIssued, "", "", "", true, nil)})
	h2, err := CommitRevision(h1, Hypothesis{Version: HypothesisVersion, Claim: "c", NormalHypothesis: "n", Facts: []Fact{h1.Facts[0]},
		Withdrawn: []Withdrawal{{Fact: Fact{ID: "b"}, Reason: "not relevant"}}}, 1)
	if err != nil {
		t.Fatal(err)
	}
	h3, err := CommitRevision(h2, Hypothesis{Version: HypothesisVersion, Claim: "c", NormalHypothesis: "n", Facts: []Fact{h1.Facts[0]},
		Withdrawn: []Withdrawal{{Fact: Fact{ID: "b"}, Reason: "echo"}}}, 2)
	if err != nil || len(h3.Withdrawn) != 1 || h3.Withdrawn[0].Reason != "not relevant" || h3.Withdrawn[0].Revision != 2 {
		t.Fatalf("echoed withdrawal must keep the program record: %v %+v", err, h3.Withdrawn)
	}
}
