package server

import (
	"database/sql"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
)

// fakeWakeClock은 거절 깨움의 가짜 시계다. Advance가 때가 된 타이머를 시계 잠금 밖에서 부른다.
type fakeWakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeWakeTimer
}

type fakeWakeTimer struct {
	at      time.Time
	f       func()
	stopped bool
	fired   bool
}

func newFakeWakeClock() *fakeWakeClock {
	return &fakeWakeClock{now: time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)}
}

func (c *fakeWakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeWakeClock) AfterFunc(d time.Duration, f func()) func() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	tm := &fakeWakeTimer{at: c.now.Add(d), f: f}
	c.timers = append(c.timers, tm)
	return func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		if tm.stopped || tm.fired {
			return false
		}
		tm.stopped = true
		return true
	}
}

func (c *fakeWakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	var due []*fakeWakeTimer
	for _, tm := range c.timers {
		if !tm.stopped && !tm.fired && !tm.at.After(c.now) {
			tm.fired = true
			due = append(due, tm)
		}
	}
	c.mu.Unlock()
	for _, tm := range due {
		tm.f()
	}
}

// live는 아직 울리지도 거두지도 않은 타이머 수다.
func (c *fakeWakeClock) live() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, tm := range c.timers {
		if !tm.stopped && !tm.fired {
			n++
		}
	}
	return n
}

// next는 가장 이른 살아 있는 타이머까지 남은 시간이다(없으면 거짓).
func (c *fakeWakeClock) next() (time.Duration, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var best time.Duration
	found := false
	for _, tm := range c.timers {
		if tm.stopped || tm.fired {
			continue
		}
		if d := tm.at.Sub(c.now); !found || d < best {
			best, found = d, true
		}
	}
	return best, found
}

func noIntents() bool { return false }

func refusalWakeTask() *Task {
	return &Task{ID: "t-refusal", notify: make(chan struct{}, 1)}
}

func woke(t *Task) bool {
	select {
	case <-t.notify:
		return true
	default:
		return false
	}
}

func refusedTriggers(evs []agent.TriggerEvent) []agent.TriggerEvent {
	var out []agent.TriggerEvent
	for _, ev := range evs {
		if ev.Kind == goalRefusedTrigger {
			out = append(out, ev)
		}
	}
	return out
}

// 정기 깨움 하한(600초)과 간격(30초)은 이 변경으로 바뀌지 않는다(최민준 12/9 지시: 하한은 planner 과호출 방지라 그대로).
func TestPlannerHeartbeatFloorAndRefusalSpacing(t *testing.T) {
	if db.MinPlanHeartbeatSeconds != 600 {
		t.Fatalf("정기 깨움 하한 %d초", db.MinPlanHeartbeatSeconds)
	}
	for _, tc := range []struct{ sec, want int }{{0, 600}, {30, 600}, {599, 600}, {600, 600}, {900, 900}} {
		task := &Task{}
		task.PlanHeartbeatSeconds = tc.sec
		if got := plannerHeartbeatInterval(task); got != time.Duration(tc.want)*time.Second {
			t.Fatalf("정기 깨움 %d초 → %v", tc.sec, got)
		}
	}
	if plannerRefusalWakeSpacing != 30*time.Second {
		t.Fatalf("거절 깨움 간격 %v", plannerRefusalWakeSpacing)
	}
}

// 첫 거절은 바로 깨우고 거절 문장을 트리거로 남긴다. 같은 목표의 다음 거절은 앞 깨움에서 30초가 지나기 전엔 깨우지 않고
// 30초 되는 때 한 번 깨운다(그 사이 거절이 더 와도 타이머는 하나, 문장은 최신). 간격이 지난 뒤 거절은 바로 깨운다.
func TestRefusalWakeSpacingPerGoal(t *testing.T) {
	clock, task := newFakeWakeClock(), refusalWakeTask()
	w := newPlannerRefusalWaker(clock, plannerRefusalWakeSpacing, task, noIntents)
	w.GoalRefused(7, "refusal one")
	if !woke(task) {
		t.Fatal("첫 거절이 바로 깨우지 않음")
	}
	if got := task.drainTriggers(); !reflect.DeepEqual(got, []agent.TriggerEvent{{Kind: goalRefusedTrigger, GoalID: 7, Detail: "refusal one"}}) {
		t.Fatalf("첫 거절 트리거 %+v", got)
	}
	clock.Advance(10 * time.Second)
	w.GoalRefused(7, "refusal two")
	w.GoalRefused(7, "refusal three")
	if woke(task) || len(task.drainTriggers()) != 0 {
		t.Fatal("30초 전에 깨움")
	}
	if clock.live() != 1 {
		t.Fatalf("지연 깨움 타이머 %d개", clock.live())
	}
	clock.Advance(19*time.Second + 999*time.Millisecond)
	if woke(task) {
		t.Fatal("30초 전에 깨움")
	}
	clock.Advance(time.Millisecond)
	if !woke(task) {
		t.Fatal("30초에 깨우지 않음")
	}
	if got := task.drainTriggers(); len(got) != 1 || got[0].Detail != "refusal three" {
		t.Fatalf("지연 깨움 트리거 %+v", got)
	}
	if clock.live() != 0 {
		t.Fatalf("깨운 뒤 남은 타이머 %d개", clock.live())
	}
	// 앞 깨움(30초)에서 30초가 지난 거절은 바로 깨운다.
	clock.Advance(plannerRefusalWakeSpacing)
	w.GoalRefused(7, "refusal four")
	if !woke(task) || clock.live() != 0 {
		t.Fatal("간격이 지난 거절이 바로 깨우지 않음")
	}
}

// 다른 목표의 거절은 그 목표의 첫 거절로 친다.
func TestRefusalWakeOtherGoalSeparate(t *testing.T) {
	clock, task := newFakeWakeClock(), refusalWakeTask()
	w := newPlannerRefusalWaker(clock, plannerRefusalWakeSpacing, task, noIntents)
	w.GoalRefused(7, "seven")
	woke(task)
	clock.Advance(time.Second)
	w.GoalRefused(8, "eight")
	if !woke(task) || clock.live() != 0 {
		t.Fatal("다른 목표의 첫 거절이 바로 깨우지 않음")
	}
	w.GoalRefused(7, "seven again")
	if woke(task) || clock.live() != 1 {
		t.Fatal("목표 7의 두 번째 거절이 바로 깨움")
	}
	if got := refusedTriggers(task.drainTriggers()); len(got) != 2 || got[0].GoalID != 7 || got[1].GoalID != 8 {
		t.Fatalf("트리거 %+v", got)
	}
}

// 목표에 결론이 나면(met·미결) 남은 지연 깨움과 읽히지 않은 그 목표의 거절 트리거를 거둔다. 거두기 직전에 울린 타이머도
// 아무 일도 하지 않는다. 결론 난 목표가 다시 열리면 첫 거절로 센다. 루프가 끝나면 남은 깨움을 모두 거두고 그 뒤 거절은
// 깨우지 않는다.
func TestRefusalWakeConcludedAndStopped(t *testing.T) {
	clock, task := newFakeWakeClock(), refusalWakeTask()
	w := newPlannerRefusalWaker(clock, plannerRefusalWakeSpacing, task, noIntents)
	w.GoalRefused(7, "seven")
	w.GoalRefused(8, "eight")
	woke(task)
	w.GoalRefused(7, "seven again")
	pending := w.pending[7]
	w.GoalConcluded(7)
	if clock.live() != 0 {
		t.Fatal("결론 뒤 지연 깨움이 남음")
	}
	if got := task.drainTriggers(); len(got) != 1 || got[0].GoalID != 8 {
		t.Fatalf("결론 뒤 트리거 %+v", got)
	}
	w.fire(7, pending) // 거두기 직전에 울린 타이머
	clock.Advance(time.Second)
	if woke(task) || len(task.drainTriggers()) != 0 {
		t.Fatal("결론 뒤 깨움")
	}
	// 앞 깨움에서 1초 뒤지만, 결론 난 목표가 다시 열렸으면 첫 거절이라 바로 깨운다(사람이 목표를 다시 여는 경우).
	w.GoalRefused(7, "seven reopened")
	if !woke(task) || clock.live() != 0 {
		t.Fatal("다시 열린 목표의 첫 거절이 바로 깨우지 않음")
	}
	task.drainTriggers()
	w.GoalRefused(7, "seven reopened again")
	if woke(task) || clock.live() != 1 {
		t.Fatal("다시 열린 목표의 둘째 거절")
	}
	w.stop()
	if clock.live() != 0 {
		t.Fatal("루프 끝 뒤 지연 깨움이 남음")
	}
	clock.Advance(time.Hour)
	w.GoalRefused(9, "nine")
	if woke(task) || len(task.drainTriggers()) != 0 {
		t.Fatal("루프 끝 뒤 깨움")
	}
}

// 끝내지 못한 라운드가 거절 트리거를 되돌리면 다음 라운드가 다시 본다. 같은 목표의 새 거절은 되돌린 트리거를 최신 하나로
// 바꾸고, 결론이 나면 되돌린 트리거도 거둔다. 다른 트리거는 그대로다.
func TestRefusalTriggerRequeue(t *testing.T) {
	clock, task := newFakeWakeClock(), refusalWakeTask()
	w := newPlannerRefusalWaker(clock, plannerRefusalWakeSpacing, task, noIntents)
	task.NotifyDone(41)
	w.GoalRefused(7, "seven")
	round := task.drainTriggers()
	if len(round) != 2 {
		t.Fatalf("라운드 트리거 %+v", round)
	}
	task.requeueTriggers(round)
	if got := task.drainTriggers(); !reflect.DeepEqual(got, round) {
		t.Fatalf("되돌린 뒤 %+v", got)
	}
	task.requeueTriggers(round) // 대기 트리거가 비어 있어 round 배열을 그대로 쓴다
	saved := slices.Clone(round)
	clock.Advance(plannerRefusalWakeSpacing)
	w.GoalRefused(7, "seven newer")
	if !reflect.DeepEqual(round, saved) {
		t.Fatalf("되돌린 라운드의 트리거 배열이 바뀜: %+v", round)
	}
	got := task.drainTriggers()
	if len(got) != 2 || got[0].Kind != "done" || got[1].Detail != "seven newer" {
		t.Fatalf("새 거절 뒤 %+v", got)
	}
	task.requeueTriggers(got)
	w.GoalConcluded(7)
	if got := task.drainTriggers(); len(got) != 1 || got[0].Kind != "done" {
		t.Fatalf("결론 뒤 %+v", got)
	}
}

// 그 밖 유형 목표 하나만 남았을 때: 모델이 라운드마다 prove_goal을 한 번 부르고(라운드 끝에), 같은 거절 둘 뒤 세 번째 호출이
// 목표를 미결로 닫는다(agent coverageRefusalRepeatLimit = 3 — agent 시험 TestProveGoalReportsCoverageRefusals가
// 거절·거절·닫힘 알림 순서를 고정한다). 첫 거절에서 닫힘까지 간격 하나 + 라운드 하나이고 정기 깨움(600초)에 기대지 않는다.
// 닫힌 뒤엔 라운드가 더 없다.
func TestRefusalWakeClosesWithoutHeartbeat(t *testing.T) {
	const round = 7 * time.Second
	clock, task := newFakeWakeClock(), refusalWakeTask()
	w := newPlannerRefusalWaker(clock, plannerRefusalWakeSpacing, task, noIntents)
	start := clock.Now()
	calls := 0
	var firstRefusal, closedAt time.Time
	var roundStarts []time.Duration
	runRound := func() {
		roundStarts = append(roundStarts, clock.Now().Sub(start))
		task.drainTriggers()
		clock.Advance(round)
		calls++
		if calls < 3 {
			if calls == 1 {
				firstRefusal = clock.Now()
			}
			w.GoalRefused(5, "prove_goal refused for the other-vulnerability-types goal")
			return
		}
		w.GoalConcluded(5)
		closedAt = clock.Now()
	}
	task.Notify() // 첫 라운드는 다른 깨움(의도 끝 등)
	for step := 0; step < 20 && closedAt.IsZero(); step++ {
		if woke(task) {
			runRound()
			continue
		}
		d, ok := clock.next()
		if !ok {
			t.Fatalf("깨움 없이 멈춤(라운드 %v)", roundStarts)
		}
		clock.Advance(d)
	}
	if closedAt.IsZero() {
		t.Fatal("미결로 닫히지 않음")
	}
	if got := closedAt.Sub(firstRefusal); got != plannerRefusalWakeSpacing+round {
		t.Fatalf("첫 거절에서 닫힘까지 %v, 기대 %v", got, plannerRefusalWakeSpacing+round)
	}
	heartbeat := time.Duration(db.MinPlanHeartbeatSeconds) * time.Second
	if total := closedAt.Sub(start); total >= heartbeat {
		t.Fatalf("닫힘까지 %v — 정기 깨움에 기댐", total)
	}
	if want := []time.Duration{0, round, round + plannerRefusalWakeSpacing}; !slices.Equal(roundStarts, want) {
		t.Fatalf("라운드 시작 %v, 기대 %v", roundStarts, want)
	}
	clock.Advance(2 * heartbeat)
	if woke(task) || clock.live() != 0 {
		t.Fatal("닫힌 뒤 라운드가 또 깨워짐")
	}
}

// 열린·진행 중 의도가 있으면 거절이 깨우지도 지연 깨움을 잡지도 않는다(재상 #1254 [P2]: 빠진 유형을 시험하러 보낸 Worker가
// E② 요청을 보내기 전에 같은 거절이 이어져 목표가 미결로 닫히지 않게). 잡은 지연 깨움이 울릴 때 의도가 생겼으면 그 깨움도
// 건너뛴다. 건너뛴 거절은 간격을 재는 앞 깨움으로 치지 않는다. 의도가 끝난 뒤의 거절은 다시 깨운다.
func TestRefusalWakeSkippedWhileIntentsActive(t *testing.T) {
	clock, task := newFakeWakeClock(), refusalWakeTask()
	active := true
	w := newPlannerRefusalWaker(clock, plannerRefusalWakeSpacing, task, func() bool { return active })
	w.GoalRefused(7, "one")
	if woke(task) || clock.live() != 0 || len(task.drainTriggers()) != 0 {
		t.Fatal("열린 의도가 있는데 깨움")
	}
	active = false // 의도 끝
	w.GoalRefused(7, "two")
	if !woke(task) || clock.live() != 0 {
		t.Fatal("의도가 끝난 뒤 거절이 바로 깨우지 않음")
	}
	if got := task.drainTriggers(); len(got) != 1 || got[0].Detail != "two" {
		t.Fatalf("트리거 %+v", got)
	}
	clock.Advance(5 * time.Second)
	w.GoalRefused(7, "three")
	if woke(task) || clock.live() != 1 {
		t.Fatal("간격 안 거절")
	}
	active = true // 같은 라운드에서 거절 뒤 의도를 냄
	clock.Advance(plannerRefusalWakeSpacing)
	if woke(task) || clock.live() != 0 || len(task.drainTriggers()) != 0 || w.pending[7] != nil {
		t.Fatal("의도가 생긴 뒤 지연 깨움이 깨움")
	}
	active = false // 의도 끝 뒤 다시 거절: 앞 깨움("two")에서 35초
	w.GoalRefused(7, "four")
	if !woke(task) || clock.live() != 0 {
		t.Fatal("의도 끝 뒤 거절이 바로 깨우지 않음")
	}
	if got := task.drainTriggers(); len(got) != 1 || got[0].Detail != "four" {
		t.Fatalf("트리거 %+v", got)
	}
}

// 진행 중 의도를 읽지 못하면 있는 쪽으로 본다(activeIntentsBlockCompletion과 같은 기준): 깨우지 않고 의도 끝·정기 깨움을 기다린다.
func TestRefusalWakeIntentsReadFailureSkips(t *testing.T) {
	sqlDB, err := sql.Open("pgx", "postgres://refusal-wake.invalid/none")
	if err != nil {
		t.Fatal(err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatal(err)
	}
	task := refusalWakeTask()
	task.Store = (&db.DB{DB: sqlDB}).Exploration(1)
	if !refusalWakeIntentsActive(task) {
		t.Fatal("의도를 못 읽었는데 없는 쪽으로 봄")
	}
}
