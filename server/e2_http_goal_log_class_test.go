package server

import (
	"testing"

	"github.com/Autumn-27/artex/agent"
)

// 고정 목표 유형마다 진단 로그 유형이 따로 있다. 세션·설정 목표(작업 73 A4)를 other로 줄이면 그 밖 유형 목표와 미결 목록에서
// 겹친다. 진단 로그 어휘가 이 값들을 받는지는 diagnosticlog 시험(TestGoalFieldsBounded)이 본다.
func TestGoalLogClassPerFixedGoal(t *testing.T) {
	want := map[string]string{agent.GoalClassIDOR: "idor", agent.GoalClassAccessControl: "access_control",
		agent.GoalClassOtherTypes: "other", agent.GoalClassSessionConfig: "session_config", "unknown class": "other"}
	for class, logClass := range want {
		if got := goalLogClass(class); got != logClass {
			t.Fatalf("goalLogClass(%q) = %q, want %q", class, got, logClass)
		}
	}
}
