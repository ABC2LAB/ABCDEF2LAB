//go:build linux

package server

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
)

// oneWorkerSetting은 공용 시험 DB의 Worker 수 설정을 1로 두고 시험이 끝나면 되돌린다(없었으면 기본값과 같은 값).
func oneWorkerSetting(t *testing.T, pg *db.DB) {
	t.Helper()
	old, ok, err := pg.GetSetting(settingWorkers)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		old = strconv.Itoa(defaultWorkers)
	}
	if err := pg.SetSetting(settingWorkers, "1"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := pg.SetSetting(settingWorkers, old); err != nil {
			t.Errorf("restore workers setting: %v", err)
		}
	})
}

// 쉬는 Worker 수는 실행 중 의도 수로 센다: Worker가 방금 끝난 의도 다음 것을 잡기 전과 뒤에 같은 값이어야 한다.
func TestSpareOpenIntentsIgnoresClaimTiming(t *testing.T) {
	for _, tc := range []struct{ open, running, workers, want int }{
		{2, 0, 1, 1}, // 끝난 직후, 다음 의도를 잡기 전
		{1, 1, 1, 1}, // 다음 의도를 잡은 뒤 — 같은 값
		{1, 0, 1, 0}, // 마지막 대기 의도를 아직 안 잡음 → 라운드를 연다
		{0, 1, 1, 0}, // 마지막 대기 의도를 잡음 → 라운드를 연다
		{3, 1, 3, 1},
		{2, 1, 3, 0},
		{1, 4, 3, 1}, // 실행 중이 설정보다 많아도 쉬는 Worker는 0
	} {
		if got := spareOpenIntents(tc.open, tc.running, tc.workers); got != tc.want {
			t.Fatalf("open=%d running=%d workers=%d: spare %d, want %d", tc.open, tc.running, tc.workers, got, tc.want)
		}
	}
}

// 진단 Planner 라운드 미루기(2026-12-15): Worker 결과로만 깬 라운드는 쉬는 Worker가 가져가고도 열린 의도가 남으면 열리지
// 않고, 깨운 까닭은 쌓아 두었다가 대기 의도가 줄어 열린 라운드가 한 번에 본다. 사람이 바꾼 것은 그대로 바로 계획한다.
func TestPlannerLoopDefersRoundWhileOpenIntentsQueuedOwnedPostgres(t *testing.T) {
	task, _, provider, _, ctx := startStallLoop(t, true, false)
	pg, err := db.Open(os.Getenv("ARTEX_FINALIZATION_SCOPE_TEST_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pg.Close() }) // 설정 되돌리기(아래 Cleanup)가 먼저 돈 뒤 닫는다
	oneWorkerSetting(t, pg)
	waitRounds := func(n int) {
		t.Helper()
		for len(provider.snapshot()) < n {
			if ctx.Err() != nil {
				t.Fatalf("planner round %d did not start", n)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	quiet := func(n int) {
		t.Helper()
		time.Sleep(300 * time.Millisecond)
		if got := len(provider.snapshot()); got != n {
			t.Fatalf("planner rounds %d, want %d", got, n)
		}
	}
	addIntent := func(summary, state string) int64 {
		t.Helper()
		id, err := task.Store.AddIntent(map[string]any{"summary": summary}, 1, nil, "synthetic")
		if err != nil {
			t.Fatal(err)
		}
		if state != "open" {
			if err := task.Store.SetNodeState(id, state); err != nil {
				t.Fatal(err)
			}
		}
		return id
	}
	// 열린 의도 2개(고정 의도 + 하나), Worker 1명: 하나를 가져가도 하나가 남는다.
	queued := addIntent("queued direction", "open")
	first := addIntent("finished first", "done")
	task.NotifyDone(first)
	quiet(0)
	if !task.onlyDeferrableTriggers() {
		t.Fatal("deferred round dropped its trigger")
	}
	// 사람이 목표를 더하면 대기 의도가 있어도 바로 계획한다(까닭은 쌓인 것까지 한 번에 본다).
	task.NotifyGoal([]string{"Human added goal."})
	waitRounds(1)
	if in := provider.snapshot()[0]; !strings.Contains(in, fmt.Sprintf("#%d", first)) || !strings.Contains(in, "Human added goal.") {
		t.Fatalf("human round must see the deferred trigger and the goal: %q", in)
	}
	// 다시 Worker 결과로만 깨움: 아직 열린 의도 2개라 미룬다.
	second := addIntent("finished second", "done")
	task.NotifyDone(second)
	quiet(1)
	// 대기 의도가 쉬는 Worker 수 아래로 줄면(하나만 열림, 실행 중 0) 연다. 미뤘던 까닭을 함께 본다.
	if err := task.Store.SetNodeState(queued, "running"); err != nil {
		t.Fatal(err)
	}
	if err := task.Store.SetNodeState(queued, "done"); err != nil {
		t.Fatal(err)
	}
	task.NotifyDone(queued)
	waitRounds(2)
	in := provider.snapshot()[1]
	for _, id := range []int64{second, queued} {
		if !strings.Contains(in, fmt.Sprintf("#%d", id)) {
			t.Fatalf("round after the queue drained must see deferred trigger #%d: %q", id, in)
		}
	}
	if task.onlyDeferrableTriggers() {
		t.Fatal("opened round left deferred triggers behind")
	}
}

// 진단 회차가 아닌 엔진(원본 ARTEX 경로)이나 주기 깨움은 미루지 않는다.
func TestDeferPlannerRoundOnlyForDiagnosisEdgeWakesOwnedPostgres(t *testing.T) {
	manager, task, _ := firstDiagnosisActualTask(t)
	oneWorkerSetting(t, manager.pg)
	for i := 0; i < 2; i++ {
		if _, err := task.Store.AddIntent(map[string]any{"summary": fmt.Sprintf("queued %d", i)}, 1, nil, "synthetic"); err != nil {
			t.Fatal(err)
		}
	}
	task.NotifyDone(1)
	engine := NewEngine(manager)
	if engine.deferPlannerRound(task, "edge") {
		t.Fatal("non-diagnosis engine deferred a round")
	}
	engine.e2HTTP = &E2HTTPRuntime{}
	if engine.deferPlannerRound(task, "heartbeat") {
		t.Fatal("heartbeat round deferred")
	}
	if !engine.deferPlannerRound(task, "edge") {
		t.Fatal("diagnosis edge wake with queued intents not deferred")
	}
	task.drainTriggers()
	if engine.deferPlannerRound(task, "edge") {
		t.Fatal("wake without a worker trigger deferred")
	}
}
