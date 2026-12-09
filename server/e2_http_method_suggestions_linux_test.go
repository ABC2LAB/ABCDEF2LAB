//go:build linux

package server

import (
	"slices"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/diagnosisflow"
)

// 진단 Planner 문맥은 회차 흐름 통제가 있을 때만 메서드 제안(B 12번)을 싣고, 그 제안은 흐름 통제의 범위 규칙 그대로다(읽기만
// 승인한 회차는 GET만). 흐름 통제가 없는 실행(원격 평가 등)은 제안이 없어 method_gaps 블록도 없다. 전송 요청 목록은 늘 싣는다.
func TestPlanningRecordsCarryMethodSuggestions(t *testing.T) {
	runtime, task := e2HTTPRuntimeFixture(t, nil)
	if err := runtime.AdmitTask(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	plain := runtime.planningRecords(t.Context(), task.ID)
	if agent.E2HTTPMethodSuggestionsFrom(plain) != nil || agent.E2HTTPSentRequestsFrom(plain) == nil {
		t.Fatal("흐름 통제 없는 실행의 계획 문맥")
	}
	flow, err := diagnosisflow.New(t.Context(), diagnosisflow.Binding{JobID: "method-gaps", TaskID: task.ID, RunRef: "owned", SourceDigest: strings.Repeat("a", 64),
		Owner: "ARTEX", Mode: diagnosisflow.Auto, TargetURL: "https://owned.test/read", PathPrefixes: []string{"/read"}, ReadonlyPrefixes: []string{"/read"},
		Methods: []string{"GET", "HEAD", "POST"}, Limits: diagnosisflow.Limits{Format: diagnosisflow.Version, MaxPages: 1, MaxEndpoints: 1, MaxResponseBytes: 4096},
		Current: func() error { return nil }}, workflowLoopStore{})
	if err != nil {
		t.Fatal(err)
	}
	runtime.options.Workflow = flow
	planning := runtime.planningRecords(t.Context(), task.ID)
	suggest := agent.E2HTTPMethodSuggestionsFrom(planning)
	if suggest == nil || agent.E2HTTPSentRequestsFrom(planning) == nil {
		t.Fatal("흐름 통제 실행의 계획 문맥에 제안·전송 요청 목록이 없음")
	}
	if got := suggest("/read/7"); !slices.Equal(got, []string{"GET"}) {
		t.Fatalf("읽기 회차 제안: %v", got)
	}
	if got := suggest("/other"); got != nil {
		t.Fatalf("접두 밖 제안: %v", got)
	}
	manual, err := diagnosisflow.New(t.Context(), diagnosisflow.Binding{JobID: "method-gaps-manual", TaskID: task.ID, RunRef: "owned", SourceDigest: strings.Repeat("b", 64),
		Owner: "ARTEX", Mode: diagnosisflow.Manual, TargetURL: "https://owned.test/read", PathPrefixes: []string{"/read"}, ReadonlyPrefixes: []string{"/read"},
		Methods: []string{"GET", "HEAD"}, Limits: diagnosisflow.Limits{Format: diagnosisflow.Version, MaxPages: 1, MaxEndpoints: 1, MaxResponseBytes: 4096},
		Current: func() error { return nil }}, workflowLoopStore{})
	if err != nil {
		t.Fatal(err)
	}
	runtime.options.Workflow = manual
	if got := agent.E2HTTPMethodSuggestionsFrom(runtime.planningRecords(t.Context(), task.ID)); got != nil {
		t.Fatal("사용자 승인 모드에 제안 훅이 실림")
	}
}
