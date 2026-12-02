//go:build linux

package main

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/followup"
	"github.com/Autumn-27/artex/learnedlogin"
	"github.com/Autumn-27/artex/server"
)

// 실제 이행점검 정책 모양 만들기가 원본 워크플로의 제외 경로를 보존하는지 본다. 단순히
// Workflow만 지우던 회귀는 이 시험에서 ExcludedPathList가 비어 실패한다.
func TestShapeProductFollowupPolicyCarriesExcludedPaths(t *testing.T) {
	for _, tc := range []struct {
		name     string
		workflow bool
		excluded []string
	}{
		{name: "workflow", workflow: true, excluded: []string{"/logout", "/read/admin"}},
		{name: "plain"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l, _, _ := candidateAccountProfile()
			now := time.Now()
			l.productTarget = &productTargetRecord{Target: diagnosisprep.ProductTarget{Origin: "https://owned.invalid"}}
			l.productConnection = &productTargetConnection{IP: "127.0.0.1"}
			l.profile.ValidUntil = now.Add(5 * time.Minute)
			l.profile.Budget = diagnosisprep.Budget{Requests: 20, DurationSeconds: 200}
			l.policy.MaxRequests = 20
			l.policy.Limits.MaxAttempts = 20
			l.policy.Limits.MaxCalls = 20
			l.policy.Limits.CallTimeoutMS = 30000
			if tc.workflow {
				l.policy.Workflow = &server.E2HTTPWorkflowPolicy{ExcludedPaths: tc.excluded}
			}
			prepared := productFollowupPrepared{
				plans: []followup.Plan{{OwnerLabel: "tester-a", CrossLabel: "tester-b", Identity: e3contract.IdentitySpec{Path: "/identity"}, Path: "/read/item"}},
				methods: map[string]learnedlogin.Method{
					"tester-a": {Method: "POST", Path: "/login"},
					"tester-b": {Method: "POST", Path: "/signin"},
				},
				allowMethod: func(_, _ string) bool { return true },
			}
			stored := db.FollowupPlan{Digest: strings.Repeat("c", 64), MaxRequests: 10, RequestTimeoutMS: 10000, ExpiresAt: now.Add(3 * time.Minute)}
			if _, err := shapeProductFollowupPolicy(l, prepared, stored); err != nil {
				t.Fatal(err)
			}
			if !l.policy.FollowupOnly || l.policy.Workflow != nil || !slices.Equal(l.policy.ExcludedPathList(), tc.excluded) ||
				!slices.Equal(l.policy.ExcludedPaths, tc.excluded) {
				t.Fatalf("followup exclusions: workflow=%v excluded=%v", l.policy.Workflow, l.policy.ExcludedPathList())
			}
		})
	}
}
