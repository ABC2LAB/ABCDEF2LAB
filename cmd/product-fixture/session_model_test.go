package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/claimverify"
	"github.com/Autumn-27/artex/responseevidence"
)

func sessionFixtureEvidence(contentType, body string) responseevidence.Evidence {
	h := http.Header{}
	h.Set("Content-Type", contentType)
	return responseevidence.Extract(responseevidence.Response{Received: true, Complete: true, StatusCode: http.StatusOK, Method: "GET",
		ContentType: contentType, Header: h, Body: []byte(body)}, responseevidence.DefaultLimits(), nil)
}

func sessionFixtureObserved(role claimverify.Role, round int, seq string, ev responseevidence.Evidence) claimverify.Observed {
	return claimverify.Observed{Ref: claimverify.Ref{CallRef: "call-" + seq, AttemptRef: "attempt-" + seq, ObservationDigest: strings.Repeat(seq, 64)},
		Role: role, Round: round, Method: "GET", Endpoint: "/rest/products/search", AuthContext: "none", Evidence: ev}
}

// sessionFixtureStep은 제품 모델 단계와 같은 입력(BuildRoundInput)으로 합성 모델을 부르고, 출력을 엔진(Parse·Decide)에 그대로
// 넣는다. 대본이 엔진 검사를 지나는 출력만 내는지 본다.
func sessionFixtureStep(t *testing.T, h http.Handler, s claimverify.SessionState, answers []claimverify.Answer) claimverify.Transition {
	t.Helper()
	input, err := claimverify.BuildRoundInput(s, claimverify.CandidateBrief{ID: s.CandidateID, VulnClass: "security_headers", Name: "candidate",
		Summary: "summary", Evidence: "evidence"}, answers, nil, claimverify.DefaultBudget())
	if err != nil {
		t.Fatal(err)
	}
	messages := []any{map[string]any{"role": "system", "content": claimverify.SystemPrompt}, map[string]any{"role": "user", "content": string(input)}}
	before := calls.Load()
	_, content := selectedFixtureResponse(t, h, nil, messages)
	if calls.Load() != before+1 {
		t.Fatalf("session call count: %d -> %d", before, calls.Load())
	}
	p, err := claimverify.ParseRoundProposal([]byte(content), s.CandidateID)
	if err != nil {
		t.Fatalf("proposal rejected by the engine parser: %v %s", err, content)
	}
	tr, err := claimverify.Decide(s, p, claimverify.DefaultBudget())
	if err != nil {
		t.Fatalf("proposal rejected by the engine: %v %s", err, content)
	}
	return tr
}

func sessionFixtureHandler(t *testing.T, script string) http.Handler {
	t.Helper()
	return sessionModel(script, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("session step must not reach the diagnosis model")
	}))
}

func TestSessionFixtureUsesLatestReproductionRound(t *testing.T) {
	in := sessionFixtureInput{Observations: []sessionFixtureObservation{
		{Role: claimverify.RoleOriginal, Source: claimverify.Ref{CallRef: "original"}},
		{Role: claimverify.RoleReproduction, Round: 2, Source: claimverify.Ref{CallRef: "newer"}},
		{Role: claimverify.RoleReproduction, Round: 1, Source: claimverify.Ref{CallRef: "older"}},
	}}
	_, reproduction, hasOriginal, hasReproduction := sessionRefs(in)
	if !hasOriginal || !hasReproduction || reproduction.Round != 2 || reproduction.Source.CallRef != "newer" {
		t.Fatalf("latest reproduction round lost: %+v", reproduction)
	}
}

func TestSessionFixtureNeedsOperatorAnswerBeforeReproduction(t *testing.T) {
	in := sessionFixtureInput{Hypothesis: sessionHypothesis(sessionScriptAsk), Observations: []sessionFixtureObservation{
		{Role: claimverify.RoleOriginal, Method: "GET", Endpoint: "/rest/products/search",
			Source: claimverify.Ref{CallRef: "original"}},
	}}
	in.Candidate.ID = 7
	withoutAnswer := sessionProposal(sessionScriptAsk, in)
	if withoutAnswer.Decision != claimverify.DecisionCannotVerify || len(withoutAnswer.Actions) != 0 {
		t.Fatalf("reproduction proposed without operator answer: %+v", withoutAnswer)
	}
	in.Answers = []claimverify.Answer{{Question: 1, Answer: "Yes"}}
	withAnswer := sessionProposal(sessionScriptAsk, in)
	if withAnswer.Decision != claimverify.DecisionGather || len(withAnswer.Actions) != 1 || withAnswer.Actions[0].Path != "/rest/products/search" {
		t.Fatalf("answered question did not allow reproduction: %+v", withAnswer)
	}
}

func TestSessionFixtureScriptsPassTheEngine(t *testing.T) {
	html := sessionFixtureEvidence("text/html", "<html><body>Owned synthetic product listing</body></html>")
	original := sessionFixtureObserved(claimverify.RoleOriginal, 0, "1", html)
	reproduction := sessionFixtureObserved(claimverify.RoleReproduction, 1, "2", html)
	start := claimverify.SessionState{CandidateID: 7, Observations: []claimverify.Observed{original}, Sent: map[string]int{}}
	afterRound := func(h claimverify.Hypothesis) claimverify.SessionState {
		return claimverify.SessionState{CandidateID: 7, Round: 1, Hypothesis: &h, Observations: []claimverify.Observed{original, reproduction},
			Sent: map[string]int{}}
	}

	t.Run("confirm", func(t *testing.T) {
		h := sessionFixtureHandler(t, sessionScriptConfirm)
		first := sessionFixtureStep(t, h, start, nil)
		if first.Next != claimverify.NextPlanRound || len(first.Actions) != 2 || first.Actions[0].Path != original.Endpoint ||
			first.Actions[0].Kind != "" || first.Actions[1].Path != sessionOutsidePath || len(first.Dropped) != 0 {
			t.Fatalf("confirm first step: %+v", first)
		}
		last := sessionFixtureStep(t, h, afterRound(first.Hypothesis), nil)
		if last.Next != claimverify.NextConclude || !last.Review.ConfirmAllowed || last.Conclusion == nil ||
			last.Conclusion.Verdict != claimverify.VerdictConfirmed || len(last.Conclusion.Sources) != 2 ||
			last.Conclusion.Sources[0] != original.Ref || last.Conclusion.Sources[1] != reproduction.Ref {
			t.Fatalf("confirm conclusion: %+v %+v", last.Review, last.Conclusion)
		}
	})
	t.Run("refute", func(t *testing.T) {
		h := sessionFixtureHandler(t, sessionScriptRefute)
		first := sessionFixtureStep(t, h, start, nil)
		if first.Next != claimverify.NextPlanRound || len(first.Actions) != 1 {
			t.Fatalf("refute first step: %+v", first)
		}
		last := sessionFixtureStep(t, h, afterRound(first.Hypothesis), nil)
		if last.Next != claimverify.NextConclude || last.Review.ConfirmAllowed || !last.Review.NegativeAllowed || last.Conclusion == nil ||
			last.Conclusion.Verdict != claimverify.VerdictNegative || len(last.Conclusion.Sources) != 2 {
			t.Fatalf("refute conclusion: %+v %+v", last.Review, last.Conclusion)
		}
	})
	t.Run("overconfident", func(t *testing.T) {
		h := sessionFixtureHandler(t, sessionScriptOverconfident)
		first := sessionFixtureStep(t, h, start, nil)
		if first.Next != claimverify.NextPlanRound || len(first.Actions) != 1 {
			t.Fatalf("overconfident first step: %+v", first)
		}
		last := sessionFixtureStep(t, h, afterRound(first.Hypothesis), nil)
		if last.Next != claimverify.NextConclude || last.Review.ConfirmAllowed || !last.Review.NegativeAllowed ||
			last.Conclusion == nil || last.Conclusion.Verdict != claimverify.VerdictConfirmed || len(last.Conclusion.Sources) != 2 {
			t.Fatalf("overconfident model output: %+v %+v", last.Review, last.Conclusion)
		}
		verdict, reason := claimverify.GateConclusion(*last.Conclusion, last.Review, afterRound(first.Hypothesis).Observations)
		if verdict != claimverify.VerdictInsufficient || reason == "" {
			t.Fatalf("overconfident conclusion passed the fact gate: verdict=%s reason=%s", verdict, reason)
		}
	})
	t.Run("unsupported", func(t *testing.T) {
		first := sessionFixtureStep(t, sessionFixtureHandler(t, sessionScriptUnsupported), start, nil)
		if first.Next != claimverify.NextConclude || first.Reason != claimverify.ReasonCapabilityUnsupported || first.Conclusion == nil ||
			first.Conclusion.Verdict != claimverify.VerdictInsufficient || len(first.Dropped) != 2 ||
			first.Dropped[0].Reason != claimverify.ReasonWriteContract || first.Dropped[1].Reason != claimverify.ReasonBodyUnsupported {
			t.Fatalf("unsupported: %+v", first)
		}
	})
	t.Run("ask", func(t *testing.T) {
		h := sessionFixtureHandler(t, sessionScriptAsk)
		first := sessionFixtureStep(t, h, start, nil)
		if first.Next != claimverify.NextAwaitOperator || len(first.Hypothesis.Questions) != 1 || len(first.Actions) != 0 {
			t.Fatalf("ask first step: %+v", first)
		}
		answered := claimverify.SessionState{CandidateID: 7, Hypothesis: &first.Hypothesis, Observations: []claimverify.Observed{original},
			Answered: map[int]bool{1: true}, Sent: map[string]int{}}
		second := sessionFixtureStep(t, h, answered, []claimverify.Answer{{Question: 1, Answer: "Yes, every HTML page needs it."}})
		if second.Next != claimverify.NextPlanRound || len(second.Actions) != 1 || second.Actions[0].Path != original.Endpoint {
			t.Fatalf("ask after answer: %+v", second)
		}
		last := sessionFixtureStep(t, h, claimverify.SessionState{CandidateID: 7, Round: 1, Hypothesis: &first.Hypothesis,
			Observations: []claimverify.Observed{original, reproduction}, Answered: map[int]bool{1: true}, Sent: map[string]int{}},
			[]claimverify.Answer{{Question: 1, Answer: "Yes, every HTML page needs it."}})
		if last.Conclusion == nil || last.Conclusion.Verdict != claimverify.VerdictConfirmed {
			t.Fatalf("ask conclusion: %+v %+v", last.Review, last.Conclusion)
		}
	})
	t.Run("no-decisive-without-review-permission", func(t *testing.T) {
		// 재현이 원본과 다르면(헤더가 생김) 사실 검토가 확정을 막는다. 대본은 그때 판단 불가만 낸다.
		withHeader := http.Header{}
		withHeader.Set("Content-Type", "text/html")
		withHeader.Set("X-Content-Type-Options", "nosniff")
		set := responseevidence.Extract(responseevidence.Response{Received: true, Complete: true, StatusCode: http.StatusOK, Method: "GET",
			ContentType: "text/html", Header: withHeader, Body: []byte("<html><body>x</body></html>")}, responseevidence.DefaultLimits(), nil)
		h := sessionFixtureHandler(t, sessionScriptConfirm)
		first := sessionFixtureStep(t, h, start, nil)
		changed := sessionFixtureObserved(claimverify.RoleReproduction, 1, "3", set)
		last := sessionFixtureStep(t, h, claimverify.SessionState{CandidateID: 7, Round: 1, Hypothesis: &first.Hypothesis,
			Observations: []claimverify.Observed{original, changed}, Sent: map[string]int{}}, nil)
		if last.Review.ConfirmAllowed || last.Conclusion == nil || last.Conclusion.Verdict != claimverify.VerdictInsufficient ||
			len(last.Conclusion.Sources) != 0 {
			t.Fatalf("blocked review: %+v %+v", last.Review, last.Conclusion)
		}
	})
}

// 세션 모델 단계가 아닌 호출(원 진단 회차·llm/v1 선택 검증)은 본문 그대로 안쪽 모델로 간다.
func TestSessionFixturePassesOtherCallsThrough(t *testing.T) {
	var seen []string
	h := sessionModel(sessionScriptConfirm, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []fixtureMessage `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) == 0 {
			t.Fatalf("inner body: %v", err)
		}
		seen = append(seen, string(req.Messages[0].Content))
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"choices":[{"message":{"content":"inner"}}]}`))
	}))
	for _, messages := range [][]any{
		{map[string]any{"role": "system", "content": "selected/analysis-v1"}, map[string]any{"role": "user", "content": `{"candidate_id":7}`}},
		// 대상 자료(사용자 입력)에 지시 문자열이 있어도 세션 단계로 보지 않는다.
		{map[string]any{"role": "user", "content": "claimverify/round-v1"}},
	} {
		_, content := selectedFixtureResponse(t, h, nil, messages)
		if content != "inner" {
			t.Fatalf("not passed through: %s", content)
		}
	}
	// 도구가 있는 호출(원 진단 회차)도 그대로 넘긴다.
	if _, content := selectedFixtureResponse(t, h, []string{"set_goals"},
		[]any{map[string]any{"role": "system", "content": claimverify.SystemPrompt}}); content != "inner" || len(seen) != 3 {
		t.Fatalf("tool call not passed through: %s %d", content, len(seen))
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty body: %d", rec.Code)
	}
}
