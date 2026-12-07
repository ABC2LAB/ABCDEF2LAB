package server

import (
	"encoding/json"
	"reflect"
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
