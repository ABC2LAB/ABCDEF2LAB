package server

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
)

// 목표 결론은 달성 · 미결(사유별) · 열린 수로 센다. 목표가 없어도 빈 사유 묶음을 실어 화면이 '목표 없음'과 '못 읽음'을 가른다.
func TestDiagnosisRunGoalsOf(t *testing.T) {
	got := diagnosisRunGoalsOf([]taskGoalConclusion{
		{state: "met"},
		{state: db.GoalStateAbandoned, reason: unresolvedReasonTestAccounts},
		{state: db.GoalStateAbandoned, reason: unresolvedReasonTestAccounts},
		{state: db.GoalStateAbandoned, reason: "unknown"},
		{state: "open"},
	})
	want := &diagnosisRunGoals{Total: 5, Met: 1, Unresolved: 3, Open: 1, UnresolvedReasons: map[string]int{unresolvedReasonTestAccounts: 2, "unknown": 1}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v want %+v", got, want)
	}
	raw, err := json.Marshal(diagnosisRunResponse{diagnosisRunRecord: diagnosisRunRecord{Version: 1, TaskID: 7}, Goals: diagnosisRunGoalsOf(nil)})
	if err != nil {
		t.Fatal(err)
	}
	var shape map[string]any
	if err := json.Unmarshal(raw, &shape); err != nil {
		t.Fatal(err)
	}
	// 저장 기록 칸은 그대로 맨 위에 펼쳐지고, 목표 결론은 옆 칸이다.
	if shape["task_id"] != float64(7) || shape["version"] != float64(1) {
		t.Fatalf("record fields not promoted: %s", raw)
	}
	goals, ok := shape["goals"].(map[string]any)
	if !ok || goals["total"] != float64(0) || goals["unresolved_reasons"] == nil {
		t.Fatalf("empty goals shape: %s", raw)
	}
	if _, ok := shape["goals_unavailable"]; ok {
		t.Fatalf("goals_unavailable should be omitted: %s", raw)
	}
}

// 시험 범위 하한(D11) 미결 목록은 회차 기록(unresolved_coverage)과 보고서 묶음에 같이 실린다. 하한 목록이 없는 옛 기록은 칸이
// 빠진다(omitempty, 판 그대로).
func TestCoverageGapsCarryFloorLists(t *testing.T) {
	raw := `{"version":"coverage-gaps/v1","reason":"coverage_record_incomplete","repeats":3,` +
		`"object_no_session":[{"asset_id":11,"method":"GET","path":"/api/items/42"}],"object_no_session_total":4,` +
		`"object_single_probe":[{"asset_id":15,"method":"GET","path":"/api/orders/7"}],"object_single_probe_total":1,` +
		`"injection_no_baseline":[{"asset_id":14,"method":"POST","path":"/api/coupon/validate"}],"injection_no_baseline_total":2}`
	gaps := readCoverageGaps(7, "coverage_record_incomplete", raw)
	if gaps == nil || gaps.ObjectNoSessionTotal != 4 || len(gaps.ObjectNoSession) != 1 {
		t.Fatalf("gap record not read: %+v", gaps)
	}
	rep := reportCoverageGaps("other", "coverage_record_incomplete", gaps)
	if rep.ObjectNoSessionTotal != 4 || len(rep.ObjectNoSession) != 1 || rep.ObjectNoSession[0].Method != "GET" || rep.ObjectNoSession[0].Path != "/api/items/42" {
		t.Fatalf("report projection: %+v", rep)
	}
	if rep.ObjectSingleProbeTotal != 1 || rep.ObjectSingleProbe[0].Path != "/api/orders/7" || rep.InjectionNoBaselineTotal != 2 || rep.InjectionNoBaseline[0].Method != "POST" {
		t.Fatalf("depth lists: %+v", rep)
	}
	run, err := json.Marshal(diagnosisRunGoalsOf([]taskGoalConclusion{{state: db.GoalStateAbandoned, reason: "coverage_record_incomplete", class: "other", gaps: gaps}}))
	if err != nil {
		t.Fatal(err)
	}
	var shape struct {
		Coverage []map[string]any `json:"unresolved_coverage"`
	}
	if err := json.Unmarshal(run, &shape); err != nil || len(shape.Coverage) != 1 || shape.Coverage[0]["object_no_session_total"] != float64(4) {
		t.Fatalf("run record: %s", run)
	}
	old := readCoverageGaps(7, "coverage_record_incomplete", `{"version":"coverage-gaps/v1","reason":"coverage_record_incomplete","repeats":3}`)
	if old == nil {
		t.Fatal("old record without floor lists not read")
	}
	if b, err := json.Marshal(old); err != nil || strings.Contains(string(b), "object_") || strings.Contains(string(b), "injection_no_baseline") {
		t.Fatalf("empty floor list must be omitted: %s", b)
	}
}
