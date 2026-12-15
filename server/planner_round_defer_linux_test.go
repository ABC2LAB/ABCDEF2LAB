//go:build linux

package server

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
)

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
	task.workerSlots.Store(1) // Engine.Run이 Worker 루프 하나를 띄운 작업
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

// 진단 회차가 아닌 엔진(원본 ARTEX 경로), 주기 깨움, Worker 결과 아닌 깨움, Worker 루프 수를 모르는 작업은 미루지 않는다.
// 쉬는 자리는 설정이 아니라 이 작업에 띄운 Worker 루프 수로 세고, 사람 메시지로 풀 밖에서 도는 의도는 풀 자리로 세지 않는다.
func TestDeferPlannerRoundOnlyForDiagnosisEdgeWakesOwnedPostgres(t *testing.T) {
	manager, task, fixture := firstDiagnosisActualTask(t)
	if manager.Workers() <= 1 {
		t.Fatalf("fixture workers setting must differ from the task's one loop: %d", manager.Workers())
	}
	queued, err := task.Store.AddIntent(map[string]any{"summary": "queued"}, 1, nil, "synthetic")
	if err != nil {
		t.Fatal(err)
	}
	if open, running, err := task.Store.CountOpenAndRunningIntents(); err != nil || open != 2 || running != 0 {
		t.Fatalf("open/running %d/%d %v", open, running, err)
	}
	task.NotifyDone(1)
	engine := NewEngine(manager)
	engine.e2HTTP = &E2HTTPRuntime{}
	if engine.deferPlannerRound(task, "edge") {
		t.Fatal("task with unknown worker loops deferred a round")
	}
	// 설정(기본 3)이 아니라 이 작업의 루프 1개로 센다: 열린 의도 2개 중 하나가 남는다.
	task.workerSlots.Store(1)
	if !engine.deferPlannerRound(task, "edge") {
		t.Fatal("diagnosis edge wake with a queued intent beyond the task's worker loops not deferred")
	}
	if engine.deferPlannerRound(task, "heartbeat") {
		t.Fatal("heartbeat round deferred")
	}
	nonDiagnosis := NewEngine(manager)
	if nonDiagnosis.deferPlannerRound(task, "edge") {
		t.Fatal("non-diagnosis engine deferred a round")
	}
	// 사람 메시지로 풀 밖에서 도는 의도는 풀 자리를 차지하지 않는다: 풀 Worker가 남은 열린 의도 하나를 가져가면 대기 의도가 없다.
	if err := task.Store.SetNodeState(fixture.ID, "running"); err != nil {
		t.Fatal(err)
	}
	task.detachedRuns.Store(1)
	if engine.deferPlannerRound(task, "edge") {
		t.Fatal("detached run counted as a pool worker")
	}
	task.detachedRuns.Store(0)
	if !engine.deferPlannerRound(task, "edge") {
		t.Fatal("pool worker running, one open intent left: round not deferred")
	}
	if err := task.Store.SetNodeState(queued, "running"); err != nil {
		t.Fatal(err)
	}
	if engine.deferPlannerRound(task, "edge") {
		t.Fatal("no open intent left but round deferred")
	}
	task.drainTriggers()
	if engine.deferPlannerRound(task, "edge") {
		t.Fatal("wake without a worker trigger deferred")
	}
}

// 풀 밖 실행 수는 재개가 시작되지 못하면(멈춤 상태가 아님) 바로 되돌린다. 남으면 그 뒤 깨움마다 풀 자리를 잘못 늘려 센다.
func TestDetachedRunCountReturnsWhenResumeConflictsOwnedPostgres(t *testing.T) {
	manager, task, intent := firstDiagnosisActualTask(t)
	engine := NewEngine(manager)
	engine.SetAuthoritativeAgentResolver(func(*Task) (*agent.Planner, *agent.Worker) { return nil, &agent.Worker{} })
	if err := engine.runDetachedIntent(t.Context(), task, intent.ID, "request", "continue", "continue"); !errors.Is(err, db.ErrIntentStateConflict) {
		t.Fatalf("open intent resumed as detached run: %v", err)
	}
	if n := task.detachedRuns.Load(); n != 0 {
		t.Fatalf("detached run count after a failed resume: %d", n)
	}
}
