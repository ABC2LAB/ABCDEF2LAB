package main

import (
	"slices"
	"testing"

	"github.com/Autumn-27/artex/diagnosisflow"
	"github.com/Autumn-27/artex/server"
)

// 작업 16 종단에서 발견: 원본 회차가 워크플로 모드면 후속 검토가 시작 전에 모두 실패했다. 후속 검토 정책은 워크플로 칸을 떼고
// 운영자 제외 경로만 최상위 칸으로 이어받는다(E②가 계속 송신마다 거부). 워크플로가 아닌 원본 회차는 그대로다.
func TestDetachAccessReviewWorkflowCarriesExcludedPaths(t *testing.T) {
	policy := server.E2HTTPFilePolicy{Workflow: &server.E2HTTPWorkflowPolicy{Format: diagnosisflow.Version, Mode: "ai_auto_v1",
		ExcludedPaths: []string{"/logout", "/users/v1/*/password"}}}
	excluded := detachAccessReviewWorkflow(&policy)
	if policy.Workflow != nil || !slices.Equal(policy.ExcludedPaths, []string{"/logout", "/users/v1/*/password"}) ||
		!slices.Equal(excluded, policy.ExcludedPaths) || !slices.Equal(policy.ExcludedPathList(), excluded) {
		t.Fatalf("workflow not detached with exclusions carried: %+v %v", policy, excluded)
	}
	// 돌려준 목록은 사본이다(정책 칸을 바꿔도 기대값이 바뀌지 않는다).
	policy.ExcludedPaths[0] = "/changed"
	if excluded[0] != "/logout" {
		t.Fatal("returned exclusions alias the policy field")
	}
	noExcluded := server.E2HTTPFilePolicy{Workflow: &server.E2HTTPWorkflowPolicy{Format: diagnosisflow.Version, Mode: "user_approval_v1"}}
	if got := detachAccessReviewWorkflow(&noExcluded); noExcluded.Workflow != nil || noExcluded.ExcludedPaths != nil || len(got) != 0 {
		t.Fatalf("workflow without exclusions: %+v %v", noExcluded, got)
	}
	plain := server.E2HTTPFilePolicy{}
	if got := detachAccessReviewWorkflow(&plain); plain.Workflow != nil || plain.ExcludedPaths != nil || len(got) != 0 {
		t.Fatalf("non-workflow policy changed: %+v %v", plain, got)
	}
}
