package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
)

func TestCreateGoalsNilTask(t *testing.T) {
	if got := (&Server{}).createGoals(context.Background(), nil, nil); len(got) != 0 {
		t.Fatalf("nil task produced goals: %+v", got)
	}
}

// 미결 목표만 사유를 싣고, 저장 사유가 어휘 밖이면 unknown으로 줄인다. 다른 상태는 사유 칸이 비어 JSON에서 빠진다.
func TestGoalDTOUnresolvedReason(t *testing.T) {
	cases := []struct {
		state, stored, want string
	}{
		{db.GoalStateAbandoned, unresolvedReasonTestAccounts, unresolvedReasonTestAccounts},
		{db.GoalStateAbandoned, "", unresolvedReasonUnknown},
		{db.GoalStateAbandoned, "something_else", unresolvedReasonUnknown},
		{"met", unresolvedReasonTestAccounts, ""},
		{"open", "", ""},
	}
	for _, c := range cases {
		got := goalDTO(&db.Node{State: c.state, BlockedReason: c.stored, Payload: []byte(`{"text":"t"}`)})
		if got.UnresolvedReason != c.want {
			t.Fatalf("state=%s stored=%q: got %q want %q", c.state, c.stored, got.UnresolvedReason, c.want)
		}
		raw, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		if has := strings.Contains(string(raw), `"unresolved_reason"`); has != (c.want != "") {
			t.Fatalf("state=%s: unresolved_reason in JSON = %v: %s", c.state, has, raw)
		}
	}
}
