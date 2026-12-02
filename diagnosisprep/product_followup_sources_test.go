package diagnosisprep

import "testing"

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
	for name, mutate := range map[string]func(*Response){
		"missing":             func(r *Response) { r.Product.FollowupSources = nil },
		"wrong operation":     func(r *Response) { r.Product.FollowupSources = nil; r.Product.PolicySource = &ProductPolicySource{} },
		"uncanonical task":    func(r *Response) { r.Product.FollowupSources.TaskID = "042" },
		"uncompleted entries": func(r *Response) { r.Product.FollowupSources.RunCompleted = false },
		"forged entry":        func(r *Response) { r.Product.FollowupSources.ConfirmedEntries[0] = "candidate-7" },
		"duplicate":           func(r *Response) { r.Product.FollowupSources.ConfirmedEntries[1] = "product-verdict-7" },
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
