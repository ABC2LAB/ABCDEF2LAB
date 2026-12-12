package agent

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/llm"
)

// 진단 Planner가 문맥의 남은 요청 수를 실제 모델 라운드 입력에 싣는다.
func TestPlannerRoundInputCarriesRunBudget(t *testing.T) {
	dsn := os.Getenv("ARTEX_PG_DSN")
	if dsn == "" {
		t.Skip("owned synthetic PostgreSQL required")
	}
	pool, err := db.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	task, err := pool.CreateTask("run budget planner input", "Observe only approved owned scope.", nil, 0, 0)
	if err != nil {
		_ = pool.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = pool.DeleteTask(task.ID)
		_, _ = pool.Exec("DELETE FROM explorations WHERE id=$1", task.ExplorationID)
		_ = pool.Close()
	})
	probe := &workflowPlannerProbe{}
	planner := NewPlanner(probe, "owned-probe", t.TempDir(), nil, 8192, 1)
	ctx := WithE2HTTPRequestsLeft(WithE2HTTPPlanning(t.Context()), func() (uint64, bool) { return 37, true })
	ctx = WithE2HTTPModelCallsLeft(ctx, func() (uint64, bool) { return 12, true })
	if _, _, err := planner.Plan(ctx, task.ID, nil, pool.Exploration(task.ExplorationID),
		"Observe only approved owned scope.", nil, nil); err != nil || probe.calls == 0 {
		t.Fatalf("actual Planner round did not run: %v calls=%d", err, probe.calls)
	}
	for _, message := range probe.request.Messages {
		if message.Role == llm.RoleUser && strings.Contains(message.Text(), "[Run budget]") &&
			strings.Contains(message.Text(), "requests left in this run's shared request budget: 37") &&
			strings.Contains(message.Text(), "model calls left in this run: 12") {
			return
		}
	}
	t.Fatal("actual Planner model request omitted the run budget")
}

// Planner 상황 입력의 회차 예산 안내(작업 84): 남은 요청과 남은 시간을 아는 만큼만 적고, 둘 다 모르면 입력을 바꾸지 않는다.
func TestRenderE2HTTPRunBudget(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	left := func(n uint64, ok bool) E2HTTPRequestsLeft { return func() (uint64, bool) { return n, ok } }
	calls := func(n uint64, ok bool) E2HTTPModelCallsLeft { return func() (uint64, bool) { return n, ok } }
	if got := renderE2HTTPRunBudget(nil, nil, 0, now); got != "" {
		t.Fatalf("모르는데 안내를 붙임: %q", got)
	}
	if got := renderE2HTTPRunBudget(left(0, false), calls(0, false), 0, now); got != "" {
		t.Fatalf("읽지 못한 예산으로 안내를 붙임: %q", got)
	}
	got := renderE2HTTPRunBudget(left(122, true), calls(57, true), now.Add(37*time.Minute+20*time.Second).Unix(), now)
	for _, w := range []string{"[Run budget] requests left in this run's shared request budget: 122", "time left before this run closes: about 37 minutes", "model calls left in this run: 57 (", "each model request during exploration or a Planner or Worker turn uses one", "next model request is denied", "first finish intents that follow up a signal already observed"} {
		if !strings.Contains(got, w) {
			t.Fatalf("안내에 %q 없음: %q", w, got)
		}
	}
	if got := renderE2HTTPRunBudget(nil, nil, now.Add(-time.Minute).Unix(), now); !strings.Contains(got, "about 0 minutes") || strings.Contains(got, "requests left") {
		t.Fatalf("지난 마감·모르는 요청 처리 틀림: %q", got)
	}
	if got := renderE2HTTPRunBudget(left(0, true), nil, 0, now); !strings.Contains(got, "budget: 0 (") || strings.Contains(got, "time left") {
		t.Fatalf("바닥난 예산 안내 틀림: %q", got)
	}
	if got := renderE2HTTPRunBudget(nil, calls(3, true), 0, now); !strings.Contains(got, "model calls left in this run: 3 (") || strings.Contains(got, "requests left") {
		t.Fatalf("모델 호출만 아는 안내 틀림: %q", got)
	}
}
