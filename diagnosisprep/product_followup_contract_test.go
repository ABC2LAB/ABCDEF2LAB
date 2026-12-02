package diagnosisprep

import "testing"

func TestFollowupPlanPrivateControlContract(t *testing.T) {
	base := ProductRequest{Operation: "followup_plan", JobID: "17"}
	if !validProductRequest(&base) {
		t.Fatal("private plan request rejected")
	}
	for name, mutate := range map[string]func(*ProductRequest){
		"noncanonical id": func(r *ProductRequest) { r.JobID = "017" },
		"user scope":      func(r *ProductRequest) { r.TargetID = "target-other" },
		"command key":     func(r *ProductRequest) { r.CommandKey = "unexpected" },
		"selected ids":    func(r *ProductRequest) { r.SelectedIDs = []string{"another"} },
	} {
		t.Run(name, func(t *testing.T) {
			request := base
			mutate(&request)
			if validProductRequest(&request) {
				t.Fatal("extra authority accepted")
			}
		})
	}
}
