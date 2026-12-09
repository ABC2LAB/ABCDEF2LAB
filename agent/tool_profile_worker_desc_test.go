package agent

import (
	"reflect"
	"regexp"
	"testing"

	actool "github.com/Autumn-27/norma/tool"
)

// 작업 63 R3: 진단 Worker에 보이는 원본 도구 설명은 Worker에 없는 도구를 쓰라고 하지 않는다. 12/9 체인(e612e872)에서
// 원본 list_findings 설명("use list_facts")대로 Worker가 list_facts를 불러 모르는 도구 오류가 났다.
func TestDiagnosisWorkerDescriptionsNameOnlyWorkerTools(t *testing.T) {
	ts := NewToolSet(nil, "")
	base := append(ts.WorkerTools(), defaultToolsExcept("MultiEdit", "Glob", "Grep")...)
	worker, err := diagnosisWorkerProfile.selectTools(base, map[string]actool.CoreTool{
		"Bash": e2WorkerFixtureTool("Bash", nil), "submit_diagnostic_candidate": e2WorkerFixtureTool("submit_diagnostic_candidate", nil),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for _, tool := range worker {
		have[tool.Name()] = true
	}
	// 원본 그래프 도구 이름 전체(Worker·Planner·사람용)에서 Worker에 없는 이름을 찾는다.
	missing := map[string]bool{"asset_neighbors": true, "list_worker_traces": true, "list_companies": true}
	for _, list := range [][]actool.CoreTool{ts.WorkerTools(), ts.PlannerTools(), ts.MainAgentTools()} {
		for _, tool := range list {
			if !have[tool.Name()] {
				missing[tool.Name()] = true
			}
		}
	}
	// 쓰라는 안내가 아니라 비교로만 이름을 드는 자리는 뺀다(get_worker_trace: "unlike get_worker_output, which gives only
	// the final conclusion"). 12/9 체인 세 대상의 모르는 도구 오류 8건은 모두 list_facts였다.
	comparison := regexp.MustCompile(`\(unlike get_worker_output, which gives only the final conclusion\)`)
	baseTools := map[string]bool{}
	for _, entry := range diagnosisWorkerProfile.entries {
		baseTools[entry.name] = entry.source == fromBase
	}
	for _, tool := range worker {
		if !baseTools[tool.Name()] {
			continue
		}
		desc := comparison.ReplaceAllString(tool.Description(), "")
		for name := range missing {
			if regexp.MustCompile(`\b` + regexp.QuoteMeta(name) + `\b`).MatchString(desc) {
				t.Errorf("worker %s description names %s, which the diagnosis worker does not have: %q", tool.Name(), name, tool.Description())
			}
		}
	}

	// 설명만 바뀌고 스키마·동작 메서드는 원본 그대로다. Planner 판은 원본 설명 그대로다.
	original := map[string]actool.CoreTool{}
	for _, tool := range ts.WorkerTools() {
		original[tool.Name()] = tool
	}
	for name, want := range map[string]string{"list_findings": diagnosisWorkerFindingsDescription, "node_detail": diagnosisWorkerNodeDetailDescription} {
		var got actool.CoreTool
		for _, tool := range worker {
			if tool.Name() == name {
				got = tool
			}
		}
		if got == nil || got.Description() != want || !reflect.DeepEqual(got.InputSchema(), original[name].InputSchema()) ||
			got.Prompt() != original[name].Prompt() || got.IsReadOnly(nil) != original[name].IsReadOnly(nil) ||
			len(scalarDefaults(got.InputSchema())) != 0 {
			t.Fatalf("worker %s: %v", name, got)
		}
	}
	planner, err := diagnosisPlannerProfile.selectTools(ts.PlannerTools(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range planner {
		if (tool.Name() == "list_findings" || tool.Name() == "node_detail") && tool.Description() != original[tool.Name()].Description() {
			t.Fatalf("planner %s description changed", tool.Name())
		}
	}
}
