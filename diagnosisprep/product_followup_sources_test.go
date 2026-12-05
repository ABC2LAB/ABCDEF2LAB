package diagnosisprep

import (
	"strconv"
	"testing"
)

func TestProductFollowupSourcesIPCRejectsUnboundOrPromotedEntries(t *testing.T) {
	req := Request{Version: Version, RequestID: "followup-sources-test", Command: ProductControl, Principal: "ARTEX",
		Product: &ProductRequest{Operation: "followup_sources", JobID: "job-synthetic"}}
	if ValidateRequest(req) != nil {
		t.Fatal("bound source request rejected")
	}
	base := Response{Version: Version, RequestID: req.RequestID,
		Product: &ProductResponse{FollowupSources: &ProductFollowupSources{TaskID: "42", RunCompleted: true,
			ConfirmedEntries: []string{"product-verdict-7", "product-verdict-8"}}}}
	if ValidateResponse(req, base) != nil {
		t.Fatal("verified source list rejected")
	}
	// 사용자가 고른 후속 검토가 확정한 원본 후보 항목도 원본이다(작업 16). 후보 상한은 원래 회차 판정 상한과 따로 센다.
	withCandidates := base
	withCandidates.Product = &ProductResponse{FollowupSources: &ProductFollowupSources{TaskID: "42", RunCompleted: true,
		ConfirmedEntries: []string{"product-verdict-7", "candidate-30", "candidate-52"}}}
	for i := 100; len(withCandidates.Product.FollowupSources.ConfirmedEntries) < 1+MaxProductFollowupCandidateEntries; i++ {
		withCandidates.Product.FollowupSources.ConfirmedEntries = append(withCandidates.Product.FollowupSources.ConfirmedEntries, "candidate-"+strconv.Itoa(i))
	}
	if ValidateResponse(req, withCandidates) != nil {
		t.Fatal("follow-up confirmed candidate entries rejected")
	}
	for name, mutate := range map[string]func(*Response){
		"missing":             func(r *Response) { r.Product.FollowupSources = nil },
		"wrong operation":     func(r *Response) { r.Product.FollowupSources = nil; r.Product.PolicySource = &ProductPolicySource{} },
		"uncanonical task":    func(r *Response) { r.Product.FollowupSources.TaskID = "042" },
		"uncompleted entries": func(r *Response) { r.Product.FollowupSources.RunCompleted = false },
		"forged entry":        func(r *Response) { r.Product.FollowupSources.ConfirmedEntries[0] = "finding-7" },
		"eval verdict":        func(r *Response) { r.Product.FollowupSources.ConfirmedEntries[0] = "verdict-7" },
		"uncanonical candidate": func(r *Response) {
			r.Product.FollowupSources.ConfirmedEntries[0] = "candidate-07"
		},
		"duplicate": func(r *Response) { r.Product.FollowupSources.ConfirmedEntries[1] = "product-verdict-7" },
		"too many candidates": func(r *Response) {
			for i := 1; i <= MaxProductFollowupCandidateEntries+1; i++ {
				r.Product.FollowupSources.ConfirmedEntries = append(r.Product.FollowupSources.ConfirmedEntries, "candidate-"+strconv.Itoa(i))
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			copy := base
			product := *base.Product
			copy.Product = &product
			sources := *base.Product.FollowupSources
			sources.ConfirmedEntries = append([]string(nil), sources.ConfirmedEntries...)
			copy.Product.FollowupSources = &sources
			mutate(&copy)
			if ValidateResponse(req, copy) == nil {
				t.Fatal("unbound source list accepted")
			}
		})
	}
	bad := req
	product := *req.Product
	bad.Product = &product
	bad.Product.TargetID = "other-target"
	if ValidateRequest(bad) == nil {
		t.Fatal("source request selected a target outside the job")
	}
}
