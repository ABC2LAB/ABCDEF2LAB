package server

import (
	"sync"
	"time"

	"github.com/Autumn-27/artex/agent"
)

// plannerRefusalWakeSpacing은 같은 목표의 prove_goal 거절로 Planner를 다시 깨우는 최소 간격이다. 첫 거절은 바로 깨우고, 같은
// 목표의 다음 거절은 앞 깨움에서 이만큼 지난 때에 한 번 깨운다. 거절 뒤 정기 깨움(db.MinPlanHeartbeatSeconds = 600초)까지 쉬지
// 않게 하되(12/9 #1253 합성: 거절 뒤 600.9초 쉼), 모델이 같은 목표를 곧바로 되풀이해 부를 때 라운드가 쉬지 않고 이어지지 않게
// 한다(최민준 12/9 지시). 같은 거절이 이어지면 목표가 미결로 닫혀 목표 하나의 깨움은 끝이 있다(agent coverageRefusalRepeatLimit).
const plannerRefusalWakeSpacing = 30 * time.Second

// refusalWakeClock은 거절 깨움의 시계다. 시험은 가짜 시계를 넣는다.
type refusalWakeClock interface {
	Now() time.Time
	AfterFunc(d time.Duration, f func()) (stop func() bool)
}

type realRefusalWakeClock struct{}

func (realRefusalWakeClock) Now() time.Time { return time.Now() }
func (realRefusalWakeClock) AfterFunc(d time.Duration, f func()) func() bool {
	return time.AfterFunc(d, f).Stop
}

type pendingRefusalWake struct {
	stop    func() bool
	refusal string
}

// plannerRefusalWaker는 작업 하나의 Planner 루프 동안 사는 거절 깨움이다(agent.GoalRefusalHook). 정기 깨움 타이머는 건드리지
// 않는다: 깨움은 다른 깨움(의도 끝·발견)과 같은 신호(Task.Notify)로 Planner를 부른다.
type plannerRefusalWaker struct {
	clock   refusalWakeClock
	spacing time.Duration
	task    *Task

	mu       sync.Mutex
	stopped  bool
	lastWake map[int64]time.Time
	pending  map[int64]*pendingRefusalWake
}

var _ agent.GoalRefusalHook = (*plannerRefusalWaker)(nil)

func newPlannerRefusalWaker(clock refusalWakeClock, spacing time.Duration, t *Task) *plannerRefusalWaker {
	if clock == nil {
		clock = realRefusalWakeClock{}
	}
	return &plannerRefusalWaker{clock: clock, spacing: spacing, task: t, lastWake: map[int64]time.Time{}, pending: map[int64]*pendingRefusalWake{}}
}

// GoalRefused는 첫 거절이면(또는 앞 깨움에서 간격이 지났으면) 바로 깨우고, 아니면 간격이 차는 때에 한 번 깨운다. 이미 잡힌
// 지연 깨움이 있으면 새로 잡지 않고 거절 문장만 최신으로 바꾼다(타이머가 쌓이지 않게).
func (w *plannerRefusalWaker) GoalRefused(goalID int64, refusal string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.stopped {
		return
	}
	if p := w.pending[goalID]; p != nil {
		p.refusal = refusal
		return
	}
	now := w.clock.Now()
	if last, ok := w.lastWake[goalID]; ok {
		if wait := last.Add(w.spacing).Sub(now); wait > 0 {
			p := &pendingRefusalWake{refusal: refusal}
			p.stop = w.clock.AfterFunc(wait, func() { w.fire(goalID, p) })
			w.pending[goalID] = p
			return
		}
	}
	w.wakeLocked(goalID, refusal, now)
}

func (w *plannerRefusalWaker) fire(goalID int64, p *pendingRefusalWake) {
	w.mu.Lock()
	defer w.mu.Unlock()
	// 결론이 났거나 루프가 끝났으면(또는 거둔 뒤 같은 목표에 새로 잡혔으면) 이 깨움은 아무 일도 하지 않는다.
	if w.stopped || w.pending[goalID] != p {
		return
	}
	delete(w.pending, goalID)
	w.wakeLocked(goalID, p.refusal, w.clock.Now())
}

// wakeLocked는 거절 트리거를 남기고 Planner를 깨운다. 트리거가 있으면 다음 라운드 머리말이 '구체 변화'가 되고 거절 문장이
// 실린다(라운드마다 새 대화라 앞 라운드의 거절 문장이 남지 않는다). 결론과 섞이지 않게 w.mu 안에서 부른다(Task 쪽 잠금은
// w.mu를 잡지 않는다).
func (w *plannerRefusalWaker) wakeLocked(goalID int64, refusal string, at time.Time) {
	w.lastWake[goalID] = at
	w.task.notifyGoalRefused(goalID, refusal)
}

// GoalConcluded는 목표가 met이 됐거나 미결로 닫혔을 때 남은 지연 깨움과 아직 읽히지 않은 그 목표의 거절 트리거를 거둔다.
func (w *plannerRefusalWaker) GoalConcluded(goalID int64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if p := w.pending[goalID]; p != nil {
		p.stop()
		delete(w.pending, goalID)
	}
	delete(w.lastWake, goalID)
	w.task.dropGoalRefusedTriggers(goalID)
}

// stop은 Planner 루프가 끝날 때 남은 지연 깨움을 모두 거둔다. 그 뒤 알림은 아무 일도 하지 않는다.
func (w *plannerRefusalWaker) stop() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.stopped = true
	for id, p := range w.pending {
		p.stop()
		delete(w.pending, id)
	}
}

// notifyGoalRefused는 거절 트리거를 남기고 Planner를 깨운다. 같은 목표의 읽히지 않은 거절 트리거는 최신 하나로 바꾼다.
func (t *Task) notifyGoalRefused(goalID int64, refusal string) {
	t.trigMu.Lock()
	t.pendingTriggers = withoutGoalRefused(t.pendingTriggers, goalID)
	t.pendingTriggers = append(t.pendingTriggers, agent.TriggerEvent{Kind: goalRefusedTrigger, GoalID: goalID, Detail: refusal})
	t.trigMu.Unlock()
	t.Notify()
}

// dropGoalRefusedTriggers는 결론이 난 목표의 읽히지 않은 거절 트리거를 거둔다(되돌린 트리거 포함).
func (t *Task) dropGoalRefusedTriggers(goalID int64) {
	t.trigMu.Lock()
	t.pendingTriggers = withoutGoalRefused(t.pendingTriggers, goalID)
	t.trigMu.Unlock()
}

const goalRefusedTrigger = "goal_refused"

// withoutGoalRefused는 새 슬라이스로 거른다. 대기 트리거는 되돌린 라운드의 배열을 그대로 쓸 수 있어(requeueTriggers) 제자리에서
// 거르면 그 배열을 고치게 된다.
func withoutGoalRefused(ev []agent.TriggerEvent, goalID int64) []agent.TriggerEvent {
	var out []agent.TriggerEvent
	for _, e := range ev {
		if e.Kind == goalRefusedTrigger && e.GoalID == goalID {
			continue
		}
		out = append(out, e)
	}
	return out
}
