package server

import (
	"regexp"
	"strings"

	"github.com/Autumn-27/artex/e2proxy"
)

var e2HTTPFollowupCase = regexp.MustCompile(`^followup-[0-9a-f]{64}$`)

// A follow-up policy is a distinct program-only E② authority. Existing
// diagnosis and selected-candidate policies retain their original contract.
func validE2HTTPFollowupPolicy(p E2HTTPFilePolicy) bool {
	if !p.FollowupOnly {
		return true
	}
	if !e2HTTPFollowupCase.MatchString(p.CaseRef) || p.Workflow != nil || p.Evaluation != nil ||
		p.ApprovalMode != e2proxy.ApprovalPreauthorizedScope || p.HeaderMode != e2proxy.HeaderTestAccountPassthrough ||
		p.Auth == nil || !p.Auth.ModelLogin || p.Auth.Login != nil || p.Auth.RuleRef != "" || len(p.Auth.Accounts) < 2 ||
		p.LoginAttempts != nil || p.SelectedAccountRef != "" || p.E3WriteConsent || p.E3Resettable ||
		p.MaxRequests < 10 || p.MaxRequests > 80 || p.Limits.MaxAttempts < 10 || p.Limits.MaxAttempts > 80 ||
		p.Limits.MaxCalls < 1 || p.Limits.MaxCalls > 80 || p.Limits.MaxConcurrent != 1 ||
		(p.Limits.E3ConfirmationRequests != nil && *p.Limits.E3ConfirmationRequests != 0) ||
		(p.Limits.E3ConfirmationTimeoutMS != nil && *p.Limits.E3ConfirmationTimeoutMS != 0) ||
		len(p.Rules) < 2 || len(p.Rules) > 64 {
		return false
	}
	get, post := false, false
	for _, rule := range p.Rules {
		if rule.Purpose != "" || rule.PathMatch != "exact" || !strings.HasPrefix(rule.PathPrefix, "/") ||
			rule.ExactQuery != "" || rule.Credentials != nil || len(rule.RequestHeaders) != 0 || len(rule.Methods) != 1 ||
			(rule.Methods[0] != "GET" && rule.Methods[0] != "POST") {
			return false
		}
		get = get || rule.Methods[0] == "GET"
		post = post || rule.Methods[0] == "POST"
	}
	return get && post
}
