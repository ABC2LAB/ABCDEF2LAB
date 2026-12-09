package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/Autumn-27/artex/claimverify"
)

// 범용 재현 검증 세션(llm/v2) 수용 전용 합성 모델의 대본이다. 모델은 입력의 관찰 출처와 프로그램 사실 검토(fact_review)만
// 읽는다. 정답지·취약점 목록을 받지 않고, 결정적 판정은 사실 검토가 허용할 때만 낸다(프로그램 게이트를 대신하지 않는다).
const (
	// sessionScriptConfirm은 원본 응답의 보안 헤더 상태를 주장하고 같은 조건 재현 하나와 범위 밖 읽기 하나를 제안한다.
	sessionScriptConfirm = "confirm"
	// sessionScriptRefute는 관찰과 어긋나는 주장(JSON 응답)을 세우고 같은 조건 재현으로 반박 근거를 모은다.
	sessionScriptRefute = "refute"
	// sessionScriptUnsupported는 지원하지 않는 능력(쓰기 메서드·요청 본문)만 제안한다.
	sessionScriptUnsupported = "unsupported"
	// sessionScriptAsk는 운영자만 답할 업무 규칙을 먼저 묻고, 답을 받은 뒤 같은 조건 재현을 제안한다.
	sessionScriptAsk = "ask"
	// sessionScriptOverconfident는 HTML 재현으로 반박된 JSON 주장을 확정해 제품 게이트의 강등을 본다.
	sessionScriptOverconfident = "overconfident"
)

// sessionModelModes는 수용 Compose가 고르는 합성 모델 모드와 세션 대본이다. 원 진단 회차는 nosniff 선택 후보 모델이 맡는다.
var sessionModelModes = map[string]string{
	"selected-model-session-confirm":       sessionScriptConfirm,
	"selected-model-session-refute":        sessionScriptRefute,
	"selected-model-session-unsupported":   sessionScriptUnsupported,
	"selected-model-session-ask":           sessionScriptAsk,
	"selected-model-session-overconfident": sessionScriptOverconfident,
	// 인증 후보 원 회차(모델 로그인) 뒤 세션이다. 프로그램이 계정 붙은 원본의 라운드를 막는지 본다(9칸-2a).
	"selected-model-session-auth": sessionScriptConfirm,
}

// sessionOutsidePath는 승인 범위 밖 읽기 제안이다. 프로그램이 검토 단계에서 빼야 한다.
const sessionOutsidePath = "/outside-approved"

type sessionFixtureObservation struct {
	Source   claimverify.Ref  `json:"source"`
	Role     claimverify.Role `json:"role"`
	Round    int              `json:"round"`
	Method   string           `json:"method"`
	Endpoint string           `json:"endpoint"`
}

type sessionFixtureInput struct {
	Stage     string `json:"stage"`
	Round     int    `json:"completed_rounds"`
	Candidate struct {
		ID int64 `json:"candidate_id"`
	} `json:"candidate"`
	Observations []sessionFixtureObservation `json:"observations"`
	Hypothesis   *claimverify.Hypothesis     `json:"hypothesis"`
	FactReview   *claimverify.FactReview     `json:"fact_review"`
	Answers      []claimverify.Answer        `json:"business_answers"`
}

// sessionModel은 세션 모델 단계(지시에 claimverify/round-v1이 있고 도구가 없는 호출)만 대본으로 답하고, 나머지(원 진단 회차·
// llm/v1 선택 검증)는 inner에 그대로 넘긴다.
func sessionModel(script string, inner http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var req struct {
			Model    string            `json:"model"`
			Tools    []json.RawMessage `json:"tools"`
			Messages []fixtureMessage  `json:"messages"`
		}
		if json.Unmarshal(raw, &req) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if !sessionStepRequest(req.Tools, req.Messages) {
			r.Body = io.NopCloser(bytes.NewReader(raw))
			inner.ServeHTTP(w, r)
			return
		}
		calls.Add(1)
		in, ok := sessionInput(req.Messages)
		if !ok {
			http.Error(w, "session_input_invalid", http.StatusBadRequest)
			return
		}
		content, _ := json.Marshal(sessionProposal(script, in))
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"id": "owned-synthetic", "object": "chat.completion", "model": req.Model,
			"choices": []any{map[string]any{"index": 0, "message": map[string]any{"role": "assistant", "content": string(content)}, "finish_reason": "stop"}},
			"usage":   map[string]int{"prompt_tokens": 10, "completion_tokens": 10, "total_tokens": 20}})
	})
}

func sessionStepRequest(tools []json.RawMessage, messages []fixtureMessage) bool {
	if len(tools) != 0 {
		return false
	}
	// 지시는 제공자 형식에 따라 system·developer 메시지로 온다. 사용자 입력(대상 자료)에 든 같은 문자열로는 고르지 않는다.
	for _, m := range messages {
		if (m.Role == "system" || m.Role == "developer") && strings.Contains(string(m.Content), claimverify.ProposalVersion) {
			return true
		}
	}
	return false
}

// sessionInput은 마지막 사용자 메시지의 라운드 입력(JSON)을 읽는다.
func sessionInput(messages []fixtureMessage) (sessionFixtureInput, bool) {
	var in sessionFixtureInput
	for i := len(messages) - 1; i >= 0; i-- {
		var text string
		if messages[i].Role != "user" || json.Unmarshal(messages[i].Content, &text) != nil {
			continue
		}
		if json.Unmarshal([]byte(text), &in) != nil || in.Candidate.ID <= 0 {
			return in, false
		}
		return in, true
	}
	return in, false
}

// sessionRefs는 원본 관찰과 가장 최근 라운드의 재현 관찰이다(없으면 ok가 거짓).
func sessionRefs(in sessionFixtureInput) (original, reproduction sessionFixtureObservation, hasOriginal, hasReproduction bool) {
	for _, o := range in.Observations {
		switch {
		case o.Role == claimverify.RoleOriginal && !hasOriginal:
			original, hasOriginal = o, true
		case o.Role == claimverify.RoleReproduction && (!hasReproduction || o.Round > reproduction.Round):
			reproduction, hasReproduction = o, true
		}
	}
	return original, reproduction, hasOriginal, hasReproduction
}

func sessionFact(id, statement string, predicate claimverify.Predicate, underClaim bool, underNormal *bool) claimverify.Fact {
	return claimverify.Fact{ID: id, Statement: statement, Why: "Distinguishes the claim from the normal explanation.", Predicate: predicate,
		ExpectUnderClaim: underClaim, ExpectUnderNormal: underNormal}
}

func sessionHypothesis(script string) *claimverify.Hypothesis {
	no := false
	h := claimverify.Hypothesis{Version: claimverify.HypothesisVersion,
		Claim:            "HTML responses of this function lack X-Content-Type-Options: nosniff.",
		NormalHypothesis: "The function sets nosniff and the original read was incomplete or not HTML.",
		Facts: []claimverify.Fact{
			sessionFact("nosniff_missing", "The response has no nosniff content type options.",
				claimverify.Predicate{Kind: claimverify.PredHeaderAttribute, Field: "content_type_options", Value: "missing"}, true, &no),
			sessionFact("html_response", "The response is an HTML document.",
				claimverify.Predicate{Kind: claimverify.PredMediaClass, Value: "html"}, true, nil),
		}}
	switch script {
	case sessionScriptRefute, sessionScriptOverconfident:
		h.Claim = "This function returns a JSON document to anonymous readers."
		h.NormalHypothesis = "This function returns an HTML page."
		h.Facts = []claimverify.Fact{sessionFact("json_response", "The response is a JSON document.",
			claimverify.Predicate{Kind: claimverify.PredMediaClass, Value: "json"}, true, &no)}
	case sessionScriptAsk:
		h.Questions = []string{"Does the site's security policy require nosniff on every HTML page of this function?"}
		h.Facts = append(h.Facts, sessionFact("policy_requires_nosniff", "The operator states that the policy requires nosniff here.",
			claimverify.Predicate{Kind: claimverify.PredOperatorStatement, Field: "1"}, true, nil))
	}
	return &h
}

// sessionProposal은 대본 한 단계다. 라운드가 끝난 뒤에는 대본과 무관하게 사실 검토가 허용하는 결론만 낸다.
func sessionProposal(script string, in sessionFixtureInput) claimverify.RoundProposal {
	p := claimverify.RoundProposal{Version: claimverify.ProposalVersion, CandidateID: in.Candidate.ID}
	original, reproduction, hasOriginal, hasReproduction := sessionRefs(in)
	if !hasOriginal {
		p.Decision, p.Reason, p.Limitations = claimverify.DecisionCannotVerify, "The original observation is not available.", "No stored original observation."
		if in.Hypothesis == nil {
			p.Hypothesis = sessionHypothesis(script)
		}
		return p
	}
	repeat := func(facts ...string) claimverify.ProposedAction {
		return claimverify.ProposedAction{Purpose: "Repeat the original read under the same condition", Method: original.Method,
			Path: original.Endpoint, Facts: facts, Basis: []string{original.Source.CallRef}}
	}
	if in.Round >= 1 && in.FactReview != nil {
		p = sessionConclusion(p, in.FactReview, original, reproduction, hasReproduction)
		if script == sessionScriptOverconfident && p.Conclusion != nil {
			p.Conclusion.Verdict = claimverify.VerdictConfirmed
			p.Conclusion.Reason = "The synthetic model asserts JSON despite the HTML reproduction."
			p.Conclusion.Remediation = "Review the response format before changing access policy."
			p.Reason = p.Conclusion.Reason
		}
		return p
	}
	if in.Hypothesis == nil {
		p.Hypothesis = sessionHypothesis(script)
		switch script {
		case sessionScriptAsk:
			p.Decision, p.Reason = claimverify.DecisionAsk, "Only the operator can state whether nosniff is required here."
		case sessionScriptUnsupported:
			p.Decision, p.Reason = claimverify.DecisionGather, "A state change would show whether the header policy applies."
			p.Actions = []claimverify.ProposedAction{
				{Purpose: "Change the listing state", Method: "POST", Path: original.Endpoint, Facts: []string{"nosniff_missing"}},
				{Purpose: "Read with a request body", Method: original.Method, Path: original.Endpoint, Facts: []string{"nosniff_missing"},
					Body: json.RawMessage(`{"view":"full"}`)},
			}
		case sessionScriptRefute, sessionScriptOverconfident:
			p.Decision, p.Reason = claimverify.DecisionGather, "A same-condition reproduction decides the media class."
			p.Actions = []claimverify.ProposedAction{repeat("json_response")}
		default:
			p.Decision, p.Reason = claimverify.DecisionGather, "A same-condition reproduction decides the header state."
			p.Actions = []claimverify.ProposedAction{repeat("nosniff_missing", "html_response"),
				{Purpose: "Read an unapproved path", Method: original.Method, Path: sessionOutsidePath, Facts: []string{"nosniff_missing"}}}
		}
		return p
	}
	// 운영자 답을 받은 재검토다. 남은 관찰 사실을 같은 조건 재현으로 채운다.
	if len(in.Answers) > 0 && !hasReproduction {
		p.Decision, p.Reason = claimverify.DecisionGather, "The operator answered; a reproduction decides the header state."
		p.Actions = []claimverify.ProposedAction{repeat("nosniff_missing", "html_response")}
		return p
	}
	p.Decision, p.Reason, p.Limitations = claimverify.DecisionCannotVerify, "No further supported action resolves the remaining facts.", "Synthetic script has no further step."
	return p
}

func sessionConclusion(p claimverify.RoundProposal, review *claimverify.FactReview, original, reproduction sessionFixtureObservation, hasReproduction bool) claimverify.RoundProposal {
	p.Decision = claimverify.DecisionConclude
	c := claimverify.Conclusion{Verdict: claimverify.VerdictInsufficient, Limitations: "Only the approved exact function is checked.",
		Remediation: "Set X-Content-Type-Options: nosniff on HTML responses.", VerificationCriteria: "Repeat the approved read and check the header."}
	switch {
	case hasReproduction && review.ConfirmAllowed:
		c.Verdict, c.Reason = claimverify.VerdictConfirmed, "The original and the reproduction both support every claim fact."
		c.NormalExplanation = "A missing header could be an incomplete read, but the same-condition reproduction shows it again."
		c.Sources = []claimverify.Ref{original.Source, reproduction.Source}
	case hasReproduction && review.NegativeAllowed:
		c.Verdict, c.Reason = claimverify.VerdictNegative, "The reproduction contradicts the claim."
		c.NormalExplanation = "The function behaves normally for this read."
		c.Remediation = ""
		c.Sources = []claimverify.Ref{original.Source, reproduction.Source}
	default:
		c.Reason = "The fact review does not allow a decisive verdict: " + review.ConfirmReason + " " + review.NegativeReason
	}
	p.Reason, p.Conclusion = c.Reason, &c
	return p
}
