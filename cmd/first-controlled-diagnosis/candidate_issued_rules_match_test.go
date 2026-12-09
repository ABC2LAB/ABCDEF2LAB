package main

import (
	"testing"

	"github.com/Autumn-27/artex/server"
)

// 발급된 E② 정책의 앞 규칙들은 계획 행동과 하나씩 정확히 같아야 한다(llm/v1·llm/v2 선택 검증 실행이 같은 함수로 막는다).
// 규칙 하나라도 계획보다 넓거나 다르면(경로 접두·prefix 매치·질의·헤더·엄격 헤더 꺼짐·메서드·자격·목적·순서·개수) 실행하지
// 않는다. 계획 행동 뒤에 남는 규칙(인증 준비 규칙 등)은 이 함수가 보지 않는다.
func TestIssuedCandidateRulesMatchRejectsAnyDifference(t *testing.T) {
	actions := []server.CandidateLLMPlanAction{
		{Purpose: "cross_read", Method: "GET", ExactPath: "/api/orders/17", Query: map[string]string{"view": "full"},
			Headers: map[string]string{"Accept": "application/json"}},
		{Purpose: "owner_read", Method: "GET", ExactPath: "/api/orders/18"},
	}
	matching := func() server.E2HTTPFilePolicy {
		var p server.E2HTTPFilePolicy
		for _, a := range actions {
			var headers map[string]string
			if a.Headers != nil {
				headers = map[string]string{}
				for k, v := range a.Headers {
					headers[k] = v
				}
			}
			p.Rules = append(p.Rules, server.E2HTTPFileRule{Ref: "r", Origin: "http://target.test", PathMatch: "exact", PathPrefix: a.ExactPath,
				ExactQuery: server.CandidateActionQuery(a.Query), RequestHeaders: headers, StrictHeaders: true, Methods: []string{a.Method}})
		}
		return p
	}
	// 시험 전제: 계획과 똑같이 발급된 정책은 받고, 계획 뒤에 붙은 규칙은 보지 않는다.
	if !issuedCandidateRulesMatch(matching(), actions) {
		t.Fatal("계획과 같은 발급 규칙을 거절함")
	}
	withTrailing := matching()
	withTrailing.Rules = append(withTrailing.Rules, server.E2HTTPFileRule{Purpose: "auth_prep", PathMatch: "exact", PathPrefix: "/login", Methods: []string{"POST"}})
	if !issuedCandidateRulesMatch(withTrailing, actions) {
		t.Fatal("계획 뒤 인증 준비 규칙이 붙은 발급 규칙을 거절함")
	}
	for name, change := range map[string]func(p *server.E2HTTPFilePolicy){
		"fewer rules":            func(p *server.E2HTTPFilePolicy) { p.Rules = p.Rules[:1] },
		"rules swapped":          func(p *server.E2HTTPFilePolicy) { p.Rules[0], p.Rules[1] = p.Rules[1], p.Rules[0] },
		"purpose":                func(p *server.E2HTTPFilePolicy) { p.Rules[0].Purpose = "auth_prep" },
		"credentials":            func(p *server.E2HTTPFilePolicy) { p.Rules[1].Credentials = &server.E2HTTPFilePin{} },
		"prefix match":           func(p *server.E2HTTPFilePolicy) { p.Rules[0].PathMatch = "prefix" },
		"no path match":          func(p *server.E2HTTPFilePolicy) { p.Rules[1].PathMatch = "" },
		"parent path":            func(p *server.E2HTTPFilePolicy) { p.Rules[0].PathPrefix = "/api/orders" },
		"other path":             func(p *server.E2HTTPFilePolicy) { p.Rules[1].PathPrefix = "/api/orders/17" },
		"query dropped":          func(p *server.E2HTTPFilePolicy) { p.Rules[0].ExactQuery = "" },
		"query differs":          func(p *server.E2HTTPFilePolicy) { p.Rules[0].ExactQuery = "view=summary" },
		"query added":            func(p *server.E2HTTPFilePolicy) { p.Rules[1].ExactQuery = "view=full" },
		"header dropped":         func(p *server.E2HTTPFilePolicy) { p.Rules[0].RequestHeaders = nil },
		"header value differs":   func(p *server.E2HTTPFilePolicy) { p.Rules[0].RequestHeaders["Accept"] = "text/html" },
		"header added":           func(p *server.E2HTTPFilePolicy) { p.Rules[1].RequestHeaders = map[string]string{"X-Extra": "1"} },
		"strict headers off":     func(p *server.E2HTTPFilePolicy) { p.Rules[0].StrictHeaders = false },
		"other method":           func(p *server.E2HTTPFilePolicy) { p.Rules[1].Methods = []string{"DELETE"} },
		"extra method":           func(p *server.E2HTTPFilePolicy) { p.Rules[0].Methods = []string{"GET", "POST"} },
		"no method":              func(p *server.E2HTTPFilePolicy) { p.Rules[1].Methods = nil },
		"second rule strict off": func(p *server.E2HTTPFilePolicy) { p.Rules[1].StrictHeaders = false },
	} {
		t.Run(name, func(t *testing.T) {
			p := matching()
			change(&p)
			if issuedCandidateRulesMatch(p, actions) {
				t.Fatal("계획과 다른 발급 규칙을 받음")
			}
		})
	}
}
