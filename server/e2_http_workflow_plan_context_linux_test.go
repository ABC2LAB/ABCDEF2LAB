//go:build linux

package server

import (
	"strings"
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/diagnosisflow"
)

// 흐름 모드 계획 라운드 문맥에는 그 밖 유형 목표 확인이 분모를 채우는 함수가 실린다. 고른 끝점이 없으면(범위 선택 전) 채울
// 것이 없어 참이다. 흐름이 없는 원본 경로 문맥에는 싣지 않는다(작업 68).
func TestWorkflowPlanContextCarriesCoverageInventory(t *testing.T) {
	ctx := t.Context()
	if agent.E2HTTPCoverageInventoryFrom((&Engine{}).workflowPlanContext(ctx, "1", 1)) != nil {
		t.Fatal("non-workflow planning must not carry the coverage inventory hook")
	}
	flow, err := diagnosisflow.New(ctx, diagnosisflow.Binding{JobID: "plan-context", TaskID: "1", RunRef: "owned", SourceDigest: strings.Repeat("a", 64), Owner: "ARTEX", Mode: diagnosisflow.Auto, TargetURL: "https://owned.test/read", PathPrefixes: []string{"/read"}, ReadonlyPrefixes: []string{"/read"}, Methods: []string{"GET"}, Limits: diagnosisflow.Limits{Format: diagnosisflow.Version, MaxPages: 1, MaxEndpoints: 1, MaxResponseBytes: 4096}, Current: func() error { return nil }}, workflowLoopStore{})
	if err != nil {
		t.Fatal(err)
	}
	e := &Engine{e2HTTP: &E2HTTPRuntime{options: E2HTTPRuntimeOptions{Workflow: flow}}, m: &Manager{}}
	ensure := agent.E2HTTPCoverageInventoryFrom(e.workflowPlanContext(ctx, "1", 1))
	if ensure == nil || !ensure() {
		t.Fatal("workflow planning must carry a coverage inventory hook that succeeds when nothing is selected")
	}
}
