package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/norma/harness"
	"github.com/Autumn-27/norma/llm"
	"github.com/jackc/pgx/v5/pgconn"
)

// isFKViolation reports whether err is a Postgres foreign-key violation (SQLSTATE
// 23503) — e.g. an activity insert whose exploration_id has no parent row.
func isFKViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23503"
}

// dropReason classifies why an activity write was dropped, so the log can be
// grouped/analysed by cause rather than by raw error text.
func dropReason(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23503":
			return "fk_violation(23503, 상위 exploration 없음)"
		case "23505":
			return "unique_violation(23505)"
		default:
			return "pg_error(" + pgErr.Code + ")"
		}
	}
	return "write_error"
}

// bumpDrop increments and returns the running count of dropped (unpersistable)
// activity records for a task. Concurrent planner + worker emits race here, so the
// counter is an atomic behind sync.Map. The count in the log shows loss scale at a
// glance instead of forcing a grep-and-count.
func (e *Engine) bumpDrop(taskID string) int64 {
	v, _ := e.dropCnt.LoadOrStore(taskID, new(int64))
	return atomic.AddInt64(v.(*int64), 1)
}

// preview collapses newlines and trims s to a short rune-safe snippet for one-line
// log output (avoids dumping a multi-KB summary/detail into the log).
func preview(s string, n int) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return string(r)
}

// model_error（provider/API 故障：LLM 层瞬时重试耗尽，或流已开始后中途断流）
// 收场的 work 不是「试过没做完」也不是真失败，而是外部抖动。默认把它当永久
// blocked 会白丢一条意图，所以这里对该终态额外重跑几次，每次之间退避一下，给
// provider 恢复的时间；重试期间若被暂停/终止/取消则立即让位给对应分支处理。
const (
	modelErrorRetries      = 2               // model_error 收场后额外重试的次数
	modelErrorRetryBackoff = 3 * time.Second // 每次重试前的退避
	workControlWaitTimeout = 30 * time.Second
)

// 끝난 의도의 최종 상태 저장은 순간 DB 장애에 대비해 짧게 다시 시도한다. 시도마다 기다림을 이만큼씩 늘린다.
const (
	intentFinalStateAttempts = 3
	intentFinalStateBackoff  = 25 * time.Millisecond
)

var errWorkControlConflict = errors.New("work control conflict")

// 아래 네 상수는 controlIntent(HTTP 핸들러)와 sendWorkerMessage(의도 개입)가 writeErr 로
// 사용자에게 그대로 노출하는 작업 제어 오류 문구다. ControlWork 의 반환 오류는
// applyIntentControl(task_control.go) → controlIntent(server.go:1236) → writeErr 409 로,
// runDetachedIntent 의 반환 오류는 intent_intervention.go:147 → writeErr 로 사용자 화면에
// 뜬다. 두 경로 모두 에이전트 도구(actool) 입력에 닿지 않으므로 한국어로 바꾼다. 반대로
// 같은 파일의 SteerWork·KillWork(steer_work·kill_work 도구 결과) 문구는 모델이 읽어 영어이고,
// transitionIntentState 문구는 사람이 보는 로그·API 오류라 한국어다
// (각 지점 주석 참조). 의도가 더 이상 paused 상태가 아니라는 재개 충돌 문구는 task_control.go
// 의 errIntentCtrlStateConflictFmt 를 재사용해 단일 출처를 유지한다.
const (
	errWorkControlNoRunningWorkFmt = "%w: 의도 %d 에 실행 중인 Worker 가 없습니다 (이미 종료되었거나 아직 할당되지 않았을 수 있습니다)"
	errWorkControlBusyFmt          = "%w: 의도 %d 에 대해 이미 %s 제어가 진행 중입니다"
	errWorkControlWaitFmt          = "의도 %d 의 %s 마무리를 기다리는 중 오류가 발생했습니다: %w"
	errDetachedWorkerNotReady      = "Worker 가 아직 준비되지 않았습니다"
)

// retryableWorkerModelError는 회차의 승인 예산에 닿았거나 모델 라우터가 이미 처리한 실패를 다시 실행하지 않는다.
// 일부 스트림을 받은 뒤 라우터가 다음 호출의 모델을 바꿔도 같은 intent를 처음부터 다시 돌리지 않는다.
func (e *Engine) retryableWorkerModelError(reason harness.TerminalReason, err error) bool {
	return reason == harness.ReasonModelError && !isTaskLLMRuntimeError(err) && !e.firstModelBudget.LimitReached()
}

// Engine drives the event-driven exploration loop with real LLM agents
// (docs §4.3/§4.4): on asset/exploration-graph change (debounced) it wakes the
// planner, which reads the route, queries assets, judges goals and emits intents;
// N concurrent work agents claim intents and execute them. There is no
// simulation mode — an LLM provider is required. The planner/worker can be
// (re)installed at runtime (LLM configured from the UI); the loops always run
// but idle until an LLM is set.
type Engine struct {
	m                       *Manager
	debounce                time.Duration
	refusalWakeClock        refusalWakeClock       // 거절 깨움 시계(nil = 실제 시계, 시험만 넣음)
	controlledReads         *controlledReadRuntime // installed by Server before any task starts
	e2HTTP                  *E2HTTPRuntime         // 일반 HTTP는 등록 GET의 상태·승인과 분리한다.
	firstDiagnosis          bool
	firstModelBudget        *FirstDiagnosisModelBudget
	firstDiagnosisAdmission func(*Task) error
	controlledIdle          func(*Task) // parks a drained controlled task

	bc *Broadcaster // live activity pub/sub (SSE)

	started  sync.Map // taskID -> bool, so Run is idempotent per task
	lastAct  sync.Map // taskID -> int64 unix, last planner/worker activity (heartbeat)
	llmCalls sync.Map // taskID -> *int64, actual planner/worker/main-agent LLM calls
	paused   sync.Map // taskID -> bool, user-paused (planner + workers idle but loops alive)
	// pauseCauses는 일시정지 원인의 고정 코드다(agent 취소 사유 코드). 첫 진단 감독자가 일시정지를 중지로 바꿀 때 남긴다.
	pauseCauses sync.Map // taskID -> string
	deleting    sync.Map // taskID -> bool, delete barrier (no new task-owned writes)
	dropCnt     sync.Map // taskID -> *int64, running count of dropped (unpersistable) activity records

	// deleteMu makes installing the delete barrier atomic with registering a new
	// task operation. Once BeginDelete returns, every admitted writer is reflected
	// in inflight and every later writer is rejected.
	deleteMu sync.RWMutex

	// Every long-lived task goroutine (planner, workers and deadline coordinator)
	// runs under one task-scoped context. Successful deletion cancels that context,
	// waits for all goroutines, then releases every task-level Engine reference.
	runtimeMu sync.Mutex
	runtimes  map[string]*taskRuntime

	// per-task execution context: each planner.Plan / worker.Execute runs under it,
	// so pausing can CANCEL an in-flight run (not just skip the next one). Recreated
	// on resume since cancelling is one-shot. Every cancellation carries a named
	// cause so the activity trace can identify the initiating control path.
	execMu     sync.Mutex
	execCancel map[string]context.CancelCauseFunc
	execCtx    map[string]context.Context

	// Per-work control lets the planner kill a worker and lets the UI pause/cancel
	// one intent without pausing the whole task. The done channel closes only after
	// runWorkerStep has stopped writing and committed its final state.
	workMu sync.Mutex
	work   map[int64]*workExecution

	// steerBox queues planner course-corrections for a running work (keyed by intent
	// id). The worker's PreToolUse hook drains it before its next tool call and hands
	// the message to the model (blocking that call) so it re-plans — no kill needed.
	steerMu  sync.Mutex
	steerBox map[int64][]string

	plannerRound sync.Map // taskID -> int, planner round counter (for UI round separators)

	// 任务级超时(见 docs/任务级超时与收尾设计.md):
	settling     sync.Map // taskID -> bool, 任务已进入收尾时序(停止派/领新意图)
	deadline     sync.Map // taskID -> int64 unix, 绝对截止时刻(首次运行时盖章;0/缺省=不限)
	stamped      sync.Map // taskID -> bool, first_run_at 是否已盖章(本进程内只盖一次)
	inflight     sync.Map // taskID -> *int64, 在跑的 planner.Plan + worker.Execute 计数(用于 drain)
	coordStarted sync.Map // taskID -> bool, deadline 协调器是否已启动(Run/reload 去重)

	// resolve returns a task's dedicated planner/worker (wired by the server as the
	// authoritative task-router). nil,nil means this task is deliberately unavailable
	// (for example an exhausted failover chain) — there is no global-pair fallback.
	resolve              func(t *Task) (*agent.Planner, *agent.Worker)
	resolveAuthoritative bool
	// readiness reports whether a global LLM provider is configured — the signal behind
	// Ready()/the llm_configured indicator. Wired once at startup; nil → not ready.
	readiness    func() bool
	runtimeHooks *agent.RuntimeHooks // nil for standalone engines; assigned before startup
}

type taskRuntime struct {
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

type workExecution struct {
	cancel            context.CancelCauseFunc
	done              chan error
	action            string // user action: pause | cancel
	completionClaimed bool   // guarded by workMu; late cancellation cannot change this disposition
}

// nextPlannerRound returns the next planner round number for a task (1-based).
func (e *Engine) nextPlannerRound(taskID string) int {
	v, _ := e.plannerRound.LoadOrStore(taskID, 0)
	n := v.(int) + 1
	e.plannerRound.Store(taskID, n)
	return n
}

// Pause stops a task: marks it paused AND cancels any in-flight planner/worker run
// for it (a long worker.Execute would otherwise keep going until it finishes).
func (e *Engine) Pause(taskID string, cause error) {
	e.paused.Store(taskID, true)
	e.pauseCauses.Store(taskID, pauseCauseCode(cause))
	e.cancelExec(taskID, cause)
}

// pauseCauseCode는 일시정지 원인의 고정 코드다. 정해진 취소 사유가 아니면 unknown이다.
func pauseCauseCode(cause error) string {
	var abort *agent.AbortCause
	if errors.As(cause, &abort) && abort.Code != "" {
		return abort.Code
	}
	return "unknown"
}

// PauseCause는 이 작업을 일시정지한 원인의 고정 코드다(일시정지가 아니면 빈 값).
func (e *Engine) PauseCause(taskID string) string {
	if !e.IsPaused(taskID) {
		return ""
	}
	if code, ok := e.pauseCauses.Load(taskID); ok {
		return code.(string)
	}
	return "unknown"
}

// BeginDelete installs an execution barrier before task data/files are removed.
// The temporary pause is not a user pause. The server serializes this transition
// with lifecycle admission and tells AbortDelete whether the persisted task is
// paused/queued if cleanup fails.
func (e *Engine) BeginDelete(taskID string) bool {
	e.deleteMu.Lock()
	if _, loaded := e.deleting.LoadOrStore(taskID, true); loaded {
		e.deleteMu.Unlock()
		return false
	}
	e.paused.Store(taskID, true)
	e.deleteMu.Unlock()
	e.cancelExec(taskID, agent.AbortTaskDeleted)
	return true
}

func (e *Engine) AbortDelete(taskID string, keepPaused bool) {
	e.deleteMu.Lock()
	if !e.IsDeleting(taskID) {
		e.deleteMu.Unlock()
		return
	}
	e.deleting.Delete(taskID)
	if !keepPaused {
		e.paused.Delete(taskID)
		e.pauseCauses.Delete(taskID)
	}
	e.deleteMu.Unlock()
	if !keepPaused && e.m != nil {
		if t, ok := e.m.Task(taskID); ok {
			t.Notify()
		}
	}
}

func (e *Engine) IsDeleting(taskID string) bool {
	_, ok := e.deleting.Load(taskID)
	return ok
}

// registerTaskRoutines reserves count goroutines in the task runtime. Callers
// hold deleteMu for reading so StopTask cannot race WaitGroup.Add with Wait.
func (e *Engine) registerTaskRoutines(parent context.Context, taskID string, count int) *taskRuntime {
	e.runtimeMu.Lock()
	defer e.runtimeMu.Unlock()
	rt := e.runtimes[taskID]
	if rt == nil {
		ctx, cancel := context.WithCancel(parent)
		rt = &taskRuntime{ctx: ctx, cancel: cancel}
		e.runtimes[taskID] = rt
	}
	rt.wg.Add(count)
	return rt
}

func runTaskRoutine(rt *taskRuntime, fn func(context.Context)) {
	go func() {
		defer rt.wg.Done()
		fn(rt.ctx)
	}()
}

// StopTask permanently stops every long-lived goroutine and removes all Engine
// state for a successfully deleted task. The delete barrier remains installed
// until cleanup finishes, so no new task operation can race the teardown.
func (e *Engine) StopTask(taskID string) {
	e.deleteMu.Lock()
	e.deleting.Store(taskID, true)
	e.deleteMu.Unlock()

	e.cancelExec(taskID, agent.AbortTaskDeleted)
	e.runtimeMu.Lock()
	rt := e.runtimes[taskID]
	if rt != nil {
		rt.cancel()
	}
	e.runtimeMu.Unlock()
	if rt != nil {
		rt.wg.Wait()
	}
	if e.controlledReads != nil {
		e.controlledReads.discardTask(taskID)
	}

	e.execMu.Lock()
	if cancel := e.execCancel[taskID]; cancel != nil {
		cancel(agent.AbortTaskDeleted)
	}
	delete(e.execCancel, taskID)
	delete(e.execCtx, taskID)
	e.execMu.Unlock()

	e.runtimeMu.Lock()
	if e.runtimes[taskID] == rt {
		delete(e.runtimes, taskID)
	}
	e.runtimeMu.Unlock()

	e.started.Delete(taskID)
	e.lastAct.Delete(taskID)
	e.llmCalls.Delete(taskID)
	e.paused.Delete(taskID)
	e.pauseCauses.Delete(taskID)
	e.dropCnt.Delete(taskID)
	e.plannerRound.Delete(taskID)
	e.settling.Delete(taskID)
	e.deadline.Delete(taskID)
	e.stamped.Delete(taskID)
	e.inflight.Delete(taskID)
	e.coordStarted.Delete(taskID)
	e.deleteMu.Lock()
	e.deleting.Delete(taskID)
	e.deleteMu.Unlock()
}

// cancelExec cancels a task's current per-task exec context (any in-flight
// planner.Plan / worker.Execute), if present. Shared by Pause and the settle
// sequence's hard-drain backstop.
func (e *Engine) cancelExec(taskID string, cause error) {
	// 취소는 모델 단계(Worker·Planner)만 멈춘다. E②에서는 모델 단계를 마감해 진행 중 모델 단계 요청을 끊고 그 뒤 요청을
	// 거부한다(CloseModelStage, 확정 단계 요청만 열림). E② 실행 전체를 닫는 것(FenceTask)은 감독자 한 곳에서만 한다:
	// 확정 단계를 돌리는 마감이면 확정 단계 뒤에, 그 밖의 마감은 마감 정리에서. 취소 사유마다 E②를 닫으면 새 마감
	// 경로가 생길 때마다 확정 단계 전에 E②가 닫히는 결함이 다시 났다(#809 목표 달성, 2026-11-20 시간 상한 마감).
	if e.e2HTTP != nil {
		e.e2HTTP.CloseModelStage(taskID)
	}
	// A task cancellation and controlled completion cannot pass one another's
	// execution decision unnoticed. No registry/DB work is performed here.
	e.workMu.Lock()
	e.execMu.Lock()
	if cancel := e.execCancel[taskID]; cancel != nil {
		cancel(cause)
	}
	e.execMu.Unlock()
	e.workMu.Unlock()
	if e.controlledReads != nil {
		e.controlledReads.discardTask(taskID)
	}
}

// Resume un-pauses a task and nudges a fresh planning round. The next exec under
// it gets a fresh (uncancelled) context.
func (e *Engine) Resume(t *Task) {
	// BeginDelete owns the pause barrier once deletion starts. A concurrent
	// resume must never clear it and let a planner/worker re-enter while cleanup
	// is waiting for task operations to drain.
	if t == nil {
		return
	}
	e.deleteMu.RLock()
	defer e.deleteMu.RUnlock()
	if e.IsDeleting(t.ID) {
		return
	}
	e.paused.Delete(t.ID)
	e.pauseCauses.Delete(t.ID)
	t.Notify()
}

// execContextFor returns a live per-task context derived from parent, recreating
// it if a prior pause cancelled it.
func (e *Engine) execContextFor(parent context.Context, taskID string) context.Context {
	e.execMu.Lock()
	defer e.execMu.Unlock()
	if e.IsPaused(taskID) {
		// never hand out a live context while paused (guards the claim→Execute race)
		c, cancel := context.WithCancelCause(parent)
		cancel(agent.AbortPausedRaceGuard)
		return c
	}
	if c := e.execCtx[taskID]; c != nil && c.Err() == nil {
		return c
	}
	c, cancel := context.WithCancelCause(parent)
	e.execCtx[taskID] = c
	e.execCancel[taskID] = cancel
	return c
}

// IsPaused reports whether a task is user-paused.
func (e *Engine) IsPaused(taskID string) bool {
	v, ok := e.paused.Load(taskID)
	return ok && v.(bool)
}

// Started reports whether the engine loops are running for a task.
func (e *Engine) Started(taskID string) bool {
	_, ok := e.started.Load(taskID)
	return ok
}

// LastActivity returns the unix time of the last planner/worker activity for a
// task (0 if none yet).
func (e *Engine) LastActivity(taskID string) int64 {
	if v, ok := e.lastAct.Load(taskID); ok {
		return v.(int64)
	}
	return 0
}

// BeginLLMCall/EndLLMCall track actual provider calls separately from the
// scheduler's task-operation counter. A task can have live loops while all of
// them are waiting for a trigger; that state must remain idle in the UI.
func (e *Engine) BeginLLMCall(taskID string) {
	v, _ := e.llmCalls.LoadOrStore(taskID, new(int64))
	atomic.AddInt64(v.(*int64), 1)
}

func (e *Engine) EndLLMCall(taskID string) {
	if v, ok := e.llmCalls.Load(taskID); ok {
		p := v.(*int64)
		if atomic.AddInt64(p, -1) <= 0 {
			atomic.StoreInt64(p, 0)
		}
	}
}

func (e *Engine) ActiveLLMCalls(taskID string) int64 {
	if v, ok := e.llmCalls.Load(taskID); ok {
		return atomic.LoadInt64(v.(*int64))
	}
	return 0
}

func (e *Engine) touch(taskID string) { e.lastAct.Store(taskID, time.Now().Unix()) }

func NewEngine(m *Manager) *Engine {
	return &Engine{m: m, debounce: 800 * time.Millisecond, bc: NewBroadcaster(),
		execCancel: map[string]context.CancelCauseFunc{}, execCtx: map[string]context.Context{},
		work: map[int64]*workExecution{}, steerBox: map[int64][]string{},
		runtimes: map[string]*taskRuntime{}}
}

// registerWork records the cancel for the work currently running intentID.
func (e *Engine) registerWork(intentID int64, cancel context.CancelCauseFunc) *workExecution {
	e.workMu.Lock()
	run := &workExecution{cancel: cancel, done: make(chan error, 1)}
	e.work[intentID] = run
	e.workMu.Unlock()
	return run
}

// detachWork removes the live control handle once Execute has returned. complete
// must be called after the final intent state write so a waiting cancel handler can
// safely delete the worker's blackboard output without racing a late write.
func (e *Engine) detachWork(intentID int64) (action string, complete func(error)) {
	e.workMu.Lock()
	run := e.work[intentID]
	if run != nil {
		delete(e.work, intentID)
		action = run.action
		run.cancel(agent.AbortWorkFinished) // release resources (no-op if already cancelled)
	}
	e.workMu.Unlock()
	e.steerMu.Lock()
	delete(e.steerBox, intentID) // drop any undelivered steering for a finished work
	e.steerMu.Unlock()
	if run == nil {
		return action, func(error) {}
	}
	return action, func(err error) { run.done <- err }
}

// ControlWork requests a user-visible pause or cancellation and waits until the
// worker has fully stopped writing. Cancellation cleanup is performed by the API
// handler after this returns; pause state is committed by runWorkerStep itself.
func (e *Engine) ControlWork(ctx context.Context, intentID int64, action string) error {
	if action != "pause" && action != "cancel" {
		return fmt.Errorf("unsupported work action %q", action)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	e.workMu.Lock()
	run := e.work[intentID]
	if run == nil {
		e.workMu.Unlock()
		return fmt.Errorf(trMsg(errWorkControlNoRunningWorkFmt), errWorkControlConflict, intentID)
	}
	if run.completionClaimed {
		e.workMu.Unlock()
		return fmt.Errorf(trMsg(errWorkControlBusyFmt), errWorkControlConflict, intentID, "completed")
	}
	if run.action != "" {
		e.workMu.Unlock()
		return fmt.Errorf(trMsg(errWorkControlBusyFmt), errWorkControlConflict, intentID, run.action)
	}
	run.action = action
	done := run.done
	cause := error(agent.AbortWorkPausedByUser)
	if action == "cancel" {
		cause = agent.AbortWorkCancelledByUser
	}
	run.cancel(cause)
	e.workMu.Unlock()

	timer := time.NewTimer(workControlWaitTimeout)
	defer timer.Stop()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		e.releaseWorkControl(intentID, run, action)
		return fmt.Errorf(trMsg(errWorkControlWaitFmt), intentID, action, ctx.Err())
	case <-timer.C:
		e.releaseWorkControl(intentID, run, action)
		return fmt.Errorf(trMsg(errWorkControlWaitFmt), intentID, action, context.DeadlineExceeded)
	}
}

// releaseWorkControl drops only this caller's reservation after its wait is
// cancelled. The work context stays cancelled; runWorkerStep recognizes the
// named cancellation cause and settles the intent into the recoverable paused
// state even if the HTTP caller has gone away.
func (e *Engine) releaseWorkControl(intentID int64, run *workExecution, action string) {
	e.workMu.Lock()
	if current := e.work[intentID]; current == run && current.action == action {
		current.action = ""
	}
	e.workMu.Unlock()
}

func transitionIntentState(store *db.ExplorationStore, intentID int64, expected, state string) error {
	changed, err := store.CompareAndSetIntentState(intentID, expected, state)
	if err != nil {
		return err
	}
	if !changed {
		// 이 CAS 충돌 오류는 log.Printf 로 남거나, controlErr 로 ControlWork 를 거쳐
		// controlIntent 의 writeErr 409 로 사람에게 간다. 에이전트 도구(actool)로는 나가지
		// 않으므로 한국어다.
		return fmt.Errorf("%w: 의도 %d 는 더 이상 %s 상태가 아니다", db.ErrIntentStateConflict, intentID, expected)
	}
	return nil
}

func transitionIntentBlockedReason(store *db.ExplorationStore, intentID int64, reason string) error {
	changed, err := store.CompareAndSetIntentBlockedReason(intentID, "running", reason)
	if err != nil {
		return err
	}
	if !changed {
		return fmt.Errorf("%w: 의도 %d 는 더 이상 running 상태가 아니다", db.ErrIntentStateConflict, intentID)
	}
	return nil
}

// SteerWork queues a mid-run course-correction for the work running intentID (the
// planner's steer_work tool). The worker delivers it before its next tool call and
// re-plans — no kill. Errors if no work is currently running that intent.
func (e *Engine) SteerWork(intentID int64, msg string) error {
	// SteerWork 는 planner·mainagent 의 steer_work 도구(agent/tools.go)로 배선되어, 아래 두
	// 오류가 actool.Errorf(err.Error()) 로 에이전트에게 되돌아간다. 모델이 읽는 글이라 영어다.
	if strings.TrimSpace(msg) == "" {
		return fmt.Errorf("steering message must not be empty")
	}
	e.workMu.Lock()
	running := e.work[intentID] != nil
	e.workMu.Unlock()
	if !running {
		return fmt.Errorf("intent %d has no running work right now (it may have ended or not been claimed)", intentID)
	}
	e.steerMu.Lock()
	e.steerBox[intentID] = append(e.steerBox[intentID], msg)
	e.steerMu.Unlock()
	return nil
}

// drainSteer pops the oldest queued steering message for intentID (FIFO), if any.
func (e *Engine) drainSteer(intentID int64) (string, bool) {
	e.steerMu.Lock()
	defer e.steerMu.Unlock()
	q := e.steerBox[intentID]
	if len(q) == 0 {
		return "", false
	}
	msg := q[0]
	if len(q) == 1 {
		delete(e.steerBox, intentID)
	} else {
		e.steerBox[intentID] = q[1:]
	}
	return msg, true
}

// steerHooks wraps the guard's hook runner so the planner can steer a running work:
// before each tool call it drains a queued course-correction (if any) and blocks the
// call, handing the message back to the model — which re-plans its next step instead
// of running the tool. No queued message → the guard behaves exactly as before.
// 它同时负责「空转回合」的续跑，见 Stop。
type steerHooks struct {
	inner harness.HookRunner
	drain func() (string, bool)
	// nudges 是本条意图已注入的空转续跑次数，上限 limit。指针:harness 持有的是
	// steerHooks 的值拷贝，计数必须共享同一份。
	nudges *atomic.Int64
	// limit 是空转续跑的次数上限，由 Engine.emptyTurnNudgeLimit() 从「空响应重试
	// 次数」解析而来。<=0 = 不介入(用户显式关掉了这层)。
	limit int
	// label 形如 "worker-1 · #42"，只用于日志。
	label string
}

// 空转回合(只有思考、既无正文也无工具调用)续跑次数的默认值，与 SDK 空响应重试的
// 内置默认(norma/llm/openai.go 的 emptyResponseRetries)保持一致——两层共用同一个
// 旋钮，不配置时的行为也该对齐。解析见 Engine.emptyTurnNudgeLimit。
//
// 注意这个数是「一条意图的总量」，不是「连续几次」:harness 自身的 stopHookActive
// 已经限死了连续空转只推一次——推完那一轮若还是空转，Stop 钩子不会再被调到，run 直接
// 收场;只有真正发生过一次工具回合，配额才刷新(norma/harness/query.go:534)。所以这个
// 闸挡的是「工具 → 空转 → 推 → 工具 → 空转」这种病态循环，别让它把意图预算耗光。
const defaultEmptyTurnNudges = 2

// emptyTurnNudge 是空转回合注入的续跑指令。
//
// 这种回合在 harness 眼里是一次自然结束(stop_reason=end_turn 且无 tool_use)，五层
// LLM 重试一层都不适用——它不是错误，是模型「想完了但没动手」。SDK 的空响应重试也
// 够不着:它以「有没有 yield 过事件」判空，而思考增量本身就是事件(norma/llm/openai.go
// 的 SEThinkingDelta)，所以 thinking-only 不算空。何况那层是原样重发整个 prompt，
// 对这种由上下文形状决定的空转，重发只会让模型再想一遍。这里换成追加一条指令，让它
// 带着已经产出的思考继续，输入变了才有理由给出不同的行为。
//
// 12/11 gpt-oss 회차: 모델 서버 5xx 두 번 뒤 사고조차 없는 완전히 빈 응답(내용 블록 0개, end_turn)이 왔다. 그래서 문구를 사고만
// 있는 턴과 완전히 빈 턴에 다 맞게 쓴다.
const emptyTurnNudge = "[Empty-turn reminder] Your last turn had no text reply and no tool call (at most some thinking), " +
	"so that turn produced nothing. Go straight to the next step: either call a tool or give your conclusion as text. Don't repeat your thinking."

// isThinkingOnlyTurn reports whether the latest assistant turn produced neither
// text nor a tool call — i.e. the model spent the whole round thinking.
func isThinkingOnlyTurn(messages []llm.Message) bool {
	for i := len(messages) - 1; i >= 0; i-- {
		m := messages[i]
		if m.Role != llm.RoleAssistant {
			continue
		}
		return strings.TrimSpace(m.Text()) == "" && len(m.ToolUses()) == 0
	}
	return false
}

func (h steerHooks) PreToolUse(ctx context.Context, name string, input []byte) (bool, string, []byte) {
	if msg, ok := h.drain(); ok {
		return true, "[Planner real-time steering] " + msg +
			"\n(This is the planner's immediate instruction for this intent. This tool call was not executed; adjust your next step accordingly. If it conflicts with what you currently plan, this instruction takes precedence.)", nil
	}
	if h.inner != nil {
		return h.inner.PreToolUse(ctx, name, input)
	}
	return false, "", nil
}

func (h steerHooks) PostToolUse(ctx context.Context, name string, input, result []byte, isErr bool) {
	if h.inner != nil {
		h.inner.PostToolUse(ctx, name, input, result, isErr)
	}
}

// Stop 在 guard 原有语义之上补一层「空转回合」续跑:模型只输出了思考、既没给正文
// 也没调工具时，harness 会把它当成自然结束并以空 summary 收场(query.go 的
// ReasonCompleted + asst.Text())，一条本来还没做完的意图就这样断在半路。此时注入
// 一条续跑指令，让模型带着已有思考接着走。
func (h steerHooks) Stop(ctx context.Context, messages []llm.Message) (bool, []string, string) {
	var (
		prevent  bool
		blocking []string
		msg      string
	)
	if h.inner != nil {
		prevent, blocking, msg = h.inner.Stop(ctx, messages)
	}
	// inner 已经决定硬停、或已经要注入自己的续跑消息 → 尊重它，不再叠加。
	if prevent || len(blocking) > 0 {
		return prevent, blocking, msg
	}
	if nudge := emptyTurnStop(h.nudges, h.limit, "work "+h.label, messages); nudge != nil {
		return false, nudge, ""
	}
	return prevent, blocking, msg
}

// emptyTurnStop은 빈 턴이면 재개 지시를 돌려준다. 상한을 넘었거나 빈 턴이 아니면 nil이다. Worker(steerHooks)와
// 탐색(explorationHooks)이 같은 판단·같은 상한 설정을 쓴다. limit<=0은 사용자가
// LLMRetryPolicy().Empty.Attempts(빈 응답 재시도 횟수)를 -1로 둔 것(끔)이다.
func emptyTurnStop(nudges *atomic.Int64, limit int, label string, messages []llm.Message) []string {
	if nudges == nil || limit <= 0 || !isThinkingOnlyTurn(messages) {
		return nil
	}
	n := nudges.Add(1)
	if n > int64(limit) {
		log.Printf("[%s] 빈 턴(본문·도구 호출 없음)이 재개 상한 %d 에 도달해 종료를 허용한다", label, limit)
		return nil
	}
	log.Printf("[%s] 빈 턴(본문·도구 호출 없음), 재개 지시 주입 (%d/%d)", label, n, limit)
	return []string{emptyTurnNudge}
}

// explorationHooks는 탐색 세션의 훅이다. 탐색 세션에는 Worker의 감시 훅(Guard)·Planner 조정이 없고, 빈 턴 재개만 한다.
// 12/11 gpt-oss 회차: 탐색 모델이 브라우저 3걸음 뒤 빈 응답을 내자 원본 루프가 이를 탐색 완료로 받아, 진단이 관찰 2개만
// 가지고 경로를 추측했다. 상한은 Worker와 같은 빈 응답 재시도 횟수 설정이고, 이 탐색 실행 전체의 총량이다.
type explorationHooks struct {
	nudges *atomic.Int64
	limit  int
	label  string
}

func (explorationHooks) PreToolUse(context.Context, string, []byte) (bool, string, []byte) {
	return false, "", nil
}

func (explorationHooks) PostToolUse(context.Context, string, []byte, []byte, bool) {}

func (h explorationHooks) Stop(_ context.Context, messages []llm.Message) (bool, []string, string) {
	return false, emptyTurnStop(h.nudges, h.limit, h.label, messages), ""
}

// KillWork cancels the in-flight work running intentID (planner's kill_work tool).
// The work's agent-core session honors ctx cancellation and aborts promptly.
func (e *Engine) KillWork(intentID int64) error {
	e.workMu.Lock()
	defer e.workMu.Unlock()
	run := e.work[intentID]
	if run == nil {
		// KillWork 는 planner 의 kill_work 도구(agent/tools.go)로 배선되어, 이 오류가
		// actool.Errorf(err.Error()) 로 에이전트에게 되돌아간다. SteerWork 와 같은 이유로 영어다.
		return fmt.Errorf("intent %d has no running work right now (it may have ended or not been claimed)", intentID)
	}
	if run.completionClaimed {
		return fmt.Errorf(trMsg(errWorkControlBusyFmt), errWorkControlConflict, intentID, "completed")
	}
	// Planner cancellation and completion use the same decision boundary.
	run.cancel(agent.AbortKilledByPlanner)
	return nil
}

// Broadcaster exposes the engine's live activity pub/sub (used by the SSE handler).
func (e *Engine) Broadcaster() *Broadcaster { return e.bc }

// emitActivity persists one captured step AND fans it out to live subscribers,
// from a single point so storage and the SSE stream never diverge.
// 표시 전용 활동 요약(작업 단위·node_id 없음). 대시보드 전사에만 노출되며 어떤
// 에이전트의 컨텍스트로도 되읽히지 않는다 — 되먹임 경로(planner.workerOutput·
// get_worker_output 도구)는 intent 범위(node_id)로 'result'/'text' 활동만 고르는데,
// 이 요약들은 node_id 를 달지 않는다. 그래서 한국어화해도 두뇌 입력(BRIEF 경계 #1)을
// 건드리지 않는다. 포맷 인자(%d)는 원형 보존. [[G132]]
const (
	goallessTaskDoneSummary = "모든 목표를 달성했고 직접 투입한 의도의 실행도 끝나, 작업을 종료합니다"
	// 프로그램이 이룰 수 없다고 닫은 목표(abandoned)가 섞여 있으면 '모든 목표 달성'이 아니다(절대 규칙 5, 계약
	// model-login-attempts §5-1). 목표를 읽지 못하면 달성 여부를 말하지 않는다.
	goallessTaskSettledSummaryFmt = "열린 목표가 없고(달성 %d · 판단 불가 %d) 직접 투입한 의도의 실행도 끝나, 작업을 종료합니다. 판단 불가는 시험하지 못했다는 뜻이며 취약점이 없다는 뜻이 아닙니다"
	goallessTaskUnknownSummary    = "열린 목표가 없고 직접 투입한 의도의 실행도 끝나, 작업을 종료합니다"
	plannerRoundSummaryFmt        = "%d차 계획 수립"
)

// goallessTaskDoneText는 목표 없음 분기가 작업을 끝낼 때 남기는 활동 요약이다. 목표가 모두 met일 때만 '모든 목표 달성'이다.
func goallessTaskDoneText(store *db.ExplorationStore) string {
	goals, err := store.ListByKind(db.KindGoal, 1000)
	if err != nil {
		return goallessTaskUnknownSummary
	}
	met, abandoned := 0, 0
	for _, g := range goals {
		switch g.State {
		case "met":
			met++
		case db.GoalStateAbandoned:
			abandoned++
		}
	}
	if abandoned == 0 && met == len(goals) {
		return goallessTaskDoneSummary
	}
	if met+abandoned != len(goals) {
		return goallessTaskUnknownSummary
	}
	return fmt.Sprintf(goallessTaskSettledSummaryFmt, met, abandoned)
}

func (e *Engine) emitActivity(t *Task, r db.Activity) db.Activity {
	id, err := e.appendActivity(t, r)
	if err != nil {
		// NO LONGER SILENT: dropping a record breaks command↔result pairing in the
		// trace — a tool_use whose tool_result was lost shows as "执行中" forever, and
		// a lost 'result'/'round' record leaves the session with no summary ("无总结").
		// Everything needed to分析根因 goes into ONE error-level line: reason class,
		// summary preview, running drop count for this task, and — on the FK case — a
		// live probe of WHY the parent exploration is unreachable.
		n := e.bumpDrop(t.ID)
		diag := ""
		// On the FK-parent failure (23503) probe the live DB so the log records WHY the
		// exploration is unreachable (row gone / wrong expID) instead of just that it is.
		if isFKViolation(err) {
			storeID := t.Store.ID()
			if exists, refs, maxID, dErr := e.m.pg.ExplorationDiag(storeID); dErr != nil {
				diag = fmt.Sprintf(" | FK 진단 조회 실패(store.expID=%d task.ExpID=%d): %v", storeID, t.ExpID, dErr)
			} else {
				diag = fmt.Sprintf(" | FK 진단: store.expID=%d task.ExpID=%d exploration 존재=%v 참조 task 수=%d MAX(exploration.id)=%d",
					storeID, t.ExpID, exists, refs, maxID)
			}
		}
		log.Printf("[activity] task %s 활동 기록 폐기(이 작업 누적 %d 번째) worker=%s kind=%s tool=%s tuid=%s reason=%s summary=%q: %v%s",
			t.ID, n, r.Worker, r.Kind, r.Tool, r.ToolUseID, dropReason(err), preview(r.Summary, 80), err, diag)
		e.touch(t.ID)
		return r
	}
	r.ID = id
	if r.CreatedAt.IsZero() {
		r.CreatedAt = time.Now()
	}
	e.bc.Publish(t.ID, r)
	e.touch(t.ID)
	return r
}

// appendActivity persists one activity row, retrying briefly on write failure.
// Concurrent planner + worker inserts into the same exploration's activity log
// occasionally fail; a couple of quick retries recover most. Crucially, every
// failure is now LOGGED (it used to be swallowed by an `if err == nil`), so the
// underlying DB error is finally visible for diagnosis.
func (e *Engine) appendActivity(t *Task, r db.Activity) (int64, error) {
	var id int64
	var err error
	for attempt := 1; attempt <= 3; attempt++ {
		if id, err = t.Store.AppendActivity(r); err == nil {
			if attempt > 1 {
				log.Printf("[activity] task %s 기록 %d 번째 재시도 성공 (worker=%s kind=%s tool=%s)",
					t.ID, attempt, r.Worker, r.Kind, r.Tool)
			}
			return id, nil
		}
		log.Printf("[activity] task %s 기록 실패 (%d/3 번째, worker=%s kind=%s tool=%s expID=%d): %v",
			t.ID, attempt, r.Worker, r.Kind, r.Tool, t.Store.ID(), err)
		time.Sleep(time.Duration(attempt) * 25 * time.Millisecond)
	}
	return 0, err
}

// SetReadiness wires the global "an LLM provider is configured" predicate (read by
// Ready() / the llm_configured indicator). Called once at startup.
func (e *Engine) SetReadiness(fn func() bool) { e.readiness = fn }

// SetAgentResolver installs a per-task planner/worker resolver (wired by the server).
// Called once at startup before any task loop runs, so no lock is needed on reads.
func (e *Engine) SetAgentResolver(fn func(t *Task) (*agent.Planner, *agent.Worker)) {
	e.resolve = fn
	e.resolveAuthoritative = false
}

// SetAuthoritativeAgentResolver installs a resolver whose nil result must not
// fall through to the global provider. Task-level failover chains use this so a
// fully exhausted chain cannot silently bypass its configured boundary.
func (e *Engine) SetAuthoritativeAgentResolver(fn func(t *Task) (*agent.Planner, *agent.Worker)) {
	e.resolve = fn
	e.resolveAuthoritative = true
}

// snapshotFor returns the planner/worker a task should run on, from the task-router
// resolver. nil,nil means the task is deliberately unavailable (e.g. an exhausted
// failover chain); there is no global-pair fallback.
func (e *Engine) snapshotFor(t *Task) (*agent.Planner, *agent.Worker) {
	if e.resolve != nil {
		p, w := e.resolve(t)
		if (p != nil && w != nil) || e.resolveAuthoritative {
			return p, w
		}
	}
	return nil, nil
}

// Ready reports whether a global LLM provider is configured (via the readiness
// predicate wired at startup).
func (e *Engine) Ready() bool {
	return e.readiness != nil && e.readiness()
}

// ReadyFor reports whether a specific task can resolve a planner/worker pair.
// An explicit task profile chain can be runnable even when no global default
// provider is configured, so task status must not rely on Ready alone.
func (e *Engine) ReadyFor(t *Task) bool {
	p, w := e.snapshotFor(t)
	return p != nil && w != nil
}

func (e *Engine) withRuntimeHooks(ctx context.Context) context.Context {
	if e.runtimeHooks != nil {
		return agent.WithRuntimeHooks(ctx, *e.runtimeHooks)
	}
	return ctx
}

// Run starts the planner loop + N worker loops for a task. The loops always run
// but no-op until an LLM is configured (so a task created while idle picks up
// automatically once LLM is set from the UI).
func (e *Engine) Run(ctx context.Context, t *Task) {
	if t == nil || (e.firstDiagnosis && (e.firstDiagnosisAdmission == nil || e.firstDiagnosisAdmission(t) != nil)) {
		return
	}
	workers := e.m.Workers()
	if e.e2HTTP != nil && e.e2HTTP.admitTaskWithWorkers(ctx, t, workers) != nil {
		return
	}
	ctx = e.withRuntimeHooks(ctx)
	e.deleteMu.RLock()
	if e.IsDeleting(t.ID) {
		e.deleteMu.RUnlock()
		return
	}
	if _, loaded := e.started.LoadOrStore(t.ID, true); loaded {
		e.deleteMu.RUnlock()
		t.Notify() // already running — just nudge a planning round
		return
	}
	rt := e.registerTaskRoutines(ctx, t.ID, 1+workers)
	t.workerSlots.Store(int32(workers))
	e.deleteMu.RUnlock()
	e.touch(t.ID)
	runTaskRoutine(rt, func(loopCtx context.Context) { e.plannerLoop(loopCtx, t) })
	for i := 0; i < workers; i++ {
		name := fmt.Sprintf("work#%d", i+1)
		runTaskRoutine(rt, func(loopCtx context.Context) { e.workerLoop(loopCtx, t, name) })
	}
	e.startDeadlineCoordinator(ctx, t) // 任务级超时定时器(仅 timeout>0;去重)
	// 仅在「完全没有活动意图(open+running)」时才 kick 首轮规划。带种子意图的任务:种子已
	// 是 open,或已被上面刚起的 worker 抢先 claim 成 running——两种都算「有活干」,一律跳过
	// 首轮 planner,worker 直接领种子意图开跑,跑完由 NotifyDone/心跳唤醒 planner。
	// ⚠️ 不能用 Frontier(只数 open):worker 领取(open→running)与本检查存在竞态,会误 kick。
	// 重启自动恢复时也可能只剩 running 意图,同样应跳过。
	if has, _ := t.Store.HasActiveIntent(); !has {
		t.Notify() // kick the first planning round (acted on once LLM is ready)
	}
}

// plannerHeartbeatInterval 解析任务的 planner 心跳间隔。db.CreateTask 已归一
// (低于 600 一律抬到 600);这里再兜一次底,防内存态异常值。
func plannerHeartbeatInterval(t *Task) time.Duration {
	sec := t.PlanHeartbeatSeconds
	if sec < db.MinPlanHeartbeatSeconds { // 下限=默认=600(10min)
		sec = db.MinPlanHeartbeatSeconds
	}
	return time.Duration(sec) * time.Second
}

// resetPlannerTimer 安全重臂一个可能已触发的 Timer(标准 Stop→drain→Reset 模式)。
func resetPlannerTimer(timer *time.Timer, d time.Duration) {
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
	timer.Reset(d)
}

// activeIntentsBlockCompletion은 이 작업에 open·running 의도가 남아 있는지 본다. 읽지 못하면 끝내지 않는 쪽으로 본다(진행 중
// 의도를 취소해 근거 없이 complete로 마감하는 것보다, 목표 없음 분기·시간 상한이 마감하는 편이 안전하다).
func (e *Engine) activeIntentsBlockCompletion(t *Task) bool {
	active, err := t.Store.HasActiveIntent()
	if err != nil {
		log.Printf("[planner] task %s 진행 중 의도 확인 실패, 완료 판정 보류: %v", t.ID, err)
		return true
	}
	return active
}

// prepareE2HTTPPlanningContext는 E② 계획 준비 뒤 회차의 남은 모델 호출 수도 Planner 문맥에 싣는다.
func (e *Engine) prepareE2HTTPPlanningContext(ctx context.Context, task *Task) (context.Context, error) {
	planning, err := e.e2HTTP.PreparePlanning(ctx, task)
	if err != nil {
		return planning, err
	}
	return agent.WithE2HTTPModelCallsLeft(planning, e.firstModelBudget.CallsLeft), nil
}

func (e *Engine) plannerLoop(ctx context.Context, t *Task) {
	interval := plannerHeartbeatInterval(t)
	// 心跳定时器在 loop 入口臂 = 从任务 start 计时:即使是跳过首轮 planner 的 seed 任务
	// (Run 里 frontier 非空不 kick 首轮)、这里一直阻塞,心跳也会在「任务 start + interval」
	// 触发第一轮规划。之后每次唤醒(边沿/心跳)都重臂 = 距上次任意规划触发的时长。
	heartbeat := time.NewTimer(interval)
	defer heartbeat.Stop()
	// prove_goal 거절 깨움(그 밖 유형 목표의 시험 범위 거절만). 정기 깨움 타이머와 하한은 그대로다.
	refusals := newPlannerRefusalWaker(e.refusalWakeClock, plannerRefusalWakeSpacing, t, func() bool { return refusalWakeIntentsActive(t) })
	defer refusals.stop()
	// 진단 Planner 멈춤(planner_stall.go): 의도 0개 라운드 뒤 바로 다시 보고, '멈춤' 라운드도 0개면 열린 목표를 미결로 닫는다.
	var stall plannerStall
	recheckSoon := false
	// 이번 깨움을 라운드 없이 미뤘는지(planner_round_defer.go). 미룬 깨움은 계획 깨움이 아니라 정기 깨움 타이머를 다시 걸지 않는다.
	roundDeferred := false

	// runRound 跑一轮规划(含 debounce 合并 + 各 guard)。src 仅用于日志区分触发来源。
	runRound := func(src string) {
		roundDeferred = false
		recheckSoon = false
		// debounce: coalesce a burst of changes into one planning round
		timer := time.NewTimer(e.debounce)
	drain:
		for {
			select {
			case <-t.notify:
			case <-timer.C:
				break drain
			}
		}
		planner, _ := e.snapshotFor(t)
		if planner == nil {
			return // idle until LLM configured
		}
		if e.IsPaused(t.ID) {
			return // user-paused: don't plan
		}
		if e.IsDeleting(t.ID) {
			return
		}
		if e.controlledTask(t.ID) {
			return // controlled tasks execute registered reads; no autonomous tool path
		}
		// terminal task (goals all met → done, or failed): the run is over. A
		// resume/nudge — e.g. auto-resume of the active task on restart — must NOT
		// re-plan (it would burn an LLM round and re-confirm a settled result).
		if isTerminalStatus(t.lifecycleSnapshot().Status) {
			return
		}
		// 任务级超时收尾中:丢弃普通唤醒——worker 收尾写回、Resume 的 Notify 都不再
		// 触发常规规划轮;终局那一轮由协调器(settleTask)直接驱动,不走这里。
		if e.isSettling(t.ID) || e.firstModelBudget.LimitReached() {
			return
		}
		// goalless（人工直投）分支：任务已无 open 目标时 planner 不跑——跑了会重判
		// met→cancelExec 杀掉用户经主 agent 直投的意图。是否结束改由 frontier 决定：
		// 还有 open/running 意图 → 保持 running、静默等待；意图已全部跑干 → 落 done。
		// 整段纯 Go、不触发任何 LLM 调用，也不打规划轮 marker。
		if open, err := t.Store.HasOpenGoal(); err == nil && !open {
			t.drainTriggers() // 丢弃累积的 done/finding 触发，避免 goalless 长会话里无界增长
			if active, err := t.Store.HasActiveIntent(); err == nil && !active {
				// frontier 抽干且无在跑意图 → 收尾。用 Guarded 版做 CAS，避免踩到并发的
				// pause/delete/超时收尾的状态转换。
				if won, err := e.m.SetTaskStatusGuarded(t.ID, "done"); err != nil {
					log.Printf("[goalless] task %s 마무리 done 저장 실패: %v", t.ID, err)
				} else if won {
					e.emitActivity(t, db.Activity{Worker: "system", Kind: "text",
						Summary: goallessTaskDoneText(t.Store)})
				}
			}
			return // goalless 分支永不进入 planner.Plan
		}
		// 진단 회차: Worker 결과로만 깨었고 쉬는 Worker가 가져가도 열린 의도가 남으면 이 라운드는 열지 않고 깨운 까닭을
		// 다음 라운드에 모은다(planner_round_defer.go).
		if e.deferPlannerRound(t, src) {
			roundDeferred = true
			return
		}
		if !e.beginTaskOperation(t.ID) {
			return
		}
		defer e.decInflight(t.ID)
		e.stampFirstRun(t) // 首次真正规划 → 盖 first_run_at + 算 deadline(仅带 timeout 的任务)
		e.touch(t.ID)
		emit := func(r db.Activity) { e.emitActivity(t, r) }
		ectx := e.clockCtx(e.execContextFor(ctx, t.ID), t, false) // cancellable by Pause; 带任务 deadline
		ectx = agent.WithGoalRefusalHook(ectx, refusals)
		if ectx.Err() != nil || e.IsDeleting(t.ID) {
			return
		}
		if e.e2HTTP != nil {
			var bindingErr error
			ectx, bindingErr = e.prepareE2HTTPPlanningContext(ectx, t)
			if errors.Is(bindingErr, ErrE2HTTPBusy) {
				return
			}
			if errors.Is(bindingErr, ErrE2HTTPBudgetLimited) {
				// 실행 상한은 실패가 아니다. 진행 중 작업이 끝나면 감독자가 budget_limited로 마감한다.
				e.touch(t.ID)
				return
			}
			if bindingErr != nil {
				t.recordFirstDiagnosisFailure(bindingErr)
				_ = e.m.SetTaskStatus(t.ID, "failed")
				e.cancelExec(t.ID, bindingErr)
				return
			}
		}
		log.Printf("[planner] task %s 계획 중...(%s 트리거)", t.ID, src)
		// round marker: each Plan() is one planner round; emit a boundary so the
		// UI can separate rounds in the transcript (kind='round').
		e.emitActivity(t, db.Activity{Worker: "planner", Kind: "round",
			Summary: fmt.Sprintf(plannerRoundSummaryFmt, e.nextPlannerRound(t.ID))})
		// what fired this round (worker done / finding; may be several — debounce
		// coalesces a burst; empty for time/heartbeat wakes).
		triggers := t.drainTriggers()
		// '멈춤' 머리말 라운드인지(agent planner.go와 같은 식). 진단 회차에서만 멈춤 셈에 쓴다.
		stalledLead := false
		if e.e2HTTP != nil && len(triggers) == 0 {
			active, activeErr := t.Store.HasActiveIntent()
			stalledLead = activeErr == nil && !active
		}
		taskIDInt, _ := strconv.ParseInt(t.ID, 10, 64)
		lastIntent, observed := e.plannerLogStart(ectx, t)
		planStarted := time.Now()
		e.BeginLLMCall(t.ID)
		goal := t.Goal
		targetData := ""
		planCtx := ectx
		if e.e2HTTP != nil && e.e2HTTP.options.Workflow != nil {
			var instructions string
			instructions, targetData = e.e2HTTP.plannerWorkflowInput(t.ID, e.e2HTTP.options.Workflow)
			goal += instructions
			planCtx = e.workflowPlanContext(ectx, t.ID, taskIDInt)
		}
		met, reason, err := planner.Plan(planCtx, taskIDInt, e.m.assets, t.Store, goal, triggers, emit, targetData)
		e.EndLLMCall(t.ID)
		newIntents, intentsCounted := e.plannerLogFinish(ectx, t, lastIntent, observed, err, planStarted)
		if err != nil {
			// 이 라운드는 끝내지 못했다(모델 오류, 일시정지로 끊김 등). 비운 트리거를 되돌려 다음 라운드가 다시 본다. 원본은
			// 버려서 다음 라운드가 어떤 의도가 끝났는지, 사람이 무엇을 바꿨는지 모른 채 계획했다. 라운드가 중간까지 그 트리거를
			// 보고 움직였다면 다음 라운드에 같은 변화를 한 번 더 보지만, 상황 요약이 현재 상태를 함께 주니 놓치는 것보다 낫다.
			t.requeueTriggers(triggers)
		}
		switch {
		case err != nil && ectx.Err() == nil:
			log.Printf("[planner] task %s 계획 오류: %v", t.ID, err)
		case met && e.activeIntentsBlockCompletion(t):
			// 목표가 다 met이어도 엔진이 아는 진행 중·열린 의도가 남아 있으면 작업을 끝내지 않는다(사용자 결정 2026-12-03:
			// 12/3 최종 체인에서 세 대상 모두 약한 근거 prove_goal로 열린 의도를 남긴 채 complete). 그 의도를 취소하지 않고
			// 그대로 돌린다. 목표가 모두 met이면 다음 라운드부터 목표 없음 분기가 의도가 다 끝날 때 done으로 마감한다.
			// TodoWrite 대기(Planner 메모)는 엔진이 모르는 것이라 보지 않는다.
			log.Printf("[planner] task %s 목표 달성 판정이지만 진행 중·열린 의도가 남아 계속: %s", t.ID, reason)
		case met:
			log.Printf("[planner] task %s 목표 달성 판정: %s", t.ID, reason)
			// 所有目标达成 → 持久化任务状态为 done（前端 DTO 会优先展示该终态）。
			if err := e.m.SetTaskStatus(t.ID, "done"); err != nil {
				// 회차는 아직 running이다. 여기서 취소하면 그 사이 잡힌 의도가 종료된 회차의 stopped가 아니라 blocked로
				// 정리된다(원본은 그래도 취소했다). 취소하지 않고 둔다: 목표가 다 met이면 다음 라운드의 목표 없음 분기가 의도가
				// 다 끝날 때 done으로 마감하고(모델 호출 없음), goal_met 선언뿐이면 다음 라운드에 Planner가 다시 판단한다.
				log.Printf("[planner] task %s 완료 표시 저장 실패, 실행 중 작업을 취소하지 않고 다음 라운드에 다시 마감: %s", t.ID, dropReason(err))
				break
			}
			// 任务已判完成 → 立刻取消在跑的 worker：它们手头的意图跑出来也没意义了。
			// 下一轮 worker 循环撞终态门就不再领新意图;被取消的这批走下方"任务已完成"分支
			// 归为 stopped(而非 blocked)。
			e.cancelExec(t.ID, agent.AbortGoalMet)
		default:
			log.Printf("[planner] task %s 계획 완료", t.ID)
		}
		e.touch(t.ID)
		if e.e2HTTP != nil {
			if intentsCounted {
				recheckSoon = e.settlePlannerStall(ectx, t, refusals, &stall, plannerRoundResult{err: err, met: met, stalledLead: stalledLead, produced: newIntents > 0})
			} else {
				log.Printf("[planner] task %s 의도 수를 읽지 못해 멈춤 판정을 건너뜀", t.ID)
			}
		}
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-t.notify:
			runRound("edge") // worker 结束 / finding / kill / resume / seed 首轮
		case <-heartbeat.C:
			// 周期兜底:死锁兜底 + 唤醒去监督飞行中的 worker(steer/kill) + 周期复查。
			runRound("heartbeat")
		}
		// 미룬 깨움은 계획하지 않았으니 앞서 건 정기 깨움(멈춤 재확인 포함)을 그대로 둔다. Worker가 자주 끝나도 정기 깨움이
		// 마지막 실제 라운드부터 재는 안전망으로 남고, 대기 의도를 미리 채운다(5차 Juice Shop 회차에서 정기 라운드 6번이 Worker가
		// 돌린 의도 절반을 냈고 Worker 사이 빈 시간은 0초였다).
		if roundDeferred {
			continue
		}
		// 每次唤醒(边沿或心跳)后重臂心跳:任意规划触发都重算这段静置计时。진단 Planner가 의도 0개로 멈췄으면 정기 깨움을
		// 기다리지 않고 바로 다시 본다(planner_stall.go).
		next := interval
		if recheckSoon {
			next = plannerStallRecheckDelay
		}
		resetPlannerTimer(heartbeat, next)
	}
}

func (e *Engine) workerLoop(ctx context.Context, t *Task, name string) {
	var claimLog claimFailureLog
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		_, worker := e.snapshotFor(t)
		if worker == nil {
			if sleepCtx(ctx, 1500*time.Millisecond) {
				return
			}
			continue
		}
		if e.IsPaused(t.ID) {
			if sleepCtx(ctx, 1000*time.Millisecond) {
				return
			}
			continue // user-paused: don't claim/execute intents
		}
		if e.IsDeleting(t.ID) {
			return
		}
		if e.isSettling(t.ID) {
			if sleepCtx(ctx, 1000*time.Millisecond) {
				return
			}
			continue // 任务超时收尾中:不再领新意图(在跑的自行收尾,协调器等其 drain)
		}
		if isTerminalStatus(e.m.TaskStatus(t.ID)) {
			if sleepCtx(ctx, 1000*time.Millisecond) {
				return
			}
			continue // 任务已终态(done/failed/timeout):停止领取遗留意图,别在完成后空跑 frontier
		}
		if !e.beginTaskOperation(t.ID) {
			return
		}
		claimed := e.runWorkerStep(ctx, t, name, worker, &claimLog)
		e.decInflight(t.ID)
		e.maybeParkControlledTask(t)
		if !claimed && sleepCtx(ctx, 800*time.Millisecond) {
			return
		}
	}
}

// runWorkerStep claims one intent from the frontier and fully settles it via
// runIntent. Returns false when nothing was claimable. The pool worker loop is its
// only caller. claimLog는 그 Worker의 할 일 조회 실패 로그 상태다(nil이면 실패마다 남긴다).
func (e *Engine) runWorkerStep(ctx context.Context, t *Task, name string, worker *agent.Worker, claimLog *claimFailureLog) bool {
	if e.firstModelBudget.LimitReached() {
		return false
	}
	ctx = e.withRuntimeHooks(ctx)
	intent, err := e.claimNext(t, name)
	claimLog.observe(name, t.ID, err)
	if intent == nil {
		return false
	}
	log.Printf("[worker %s] task %s 의도 #%d 할당받음", name, t.ID, intent.ID)
	return e.runIntent(ctx, t, name, worker, intent, "", "")
}

// runIntent executes and fully settles one already-claimed (state=running) intent.
// Both the pool worker loop (via runWorkerStep) and the human-message handler (via
// runDetachedIntent, a dedicated goroutine outside the worker pool) call it, so the
// execute/retry/state-write logic lives in exactly one place. A non-empty message
// is injected as this turn's input through ExecuteWithMessage; requestID keys the
// transcript marker that dedups re-injection across model_error retries. The caller
// must already hold one task-operation admission for the whole sequence so a delete
// cannot observe quiescence between the LLM return and the final DB writes.
func (e *Engine) runIntent(ctx context.Context, t *Task, name string, worker *agent.Worker, intent *db.Node, requestID, message string) bool {
	hasChatMessage := message != ""
	// 배정 직후 다른 호출이 승인 예산에 닿았으면 실행하지 않은 intent를 이전 상태로 돌린다.
	if e.firstModelBudget.LimitReached() {
		state := "open"
		if hasChatMessage {
			state = "paused"
		}
		if err := transitionIntentState(t.Store, intent.ID, "running", state); err != nil {
			log.Printf("[worker %s] task %s 의도 #%d 예산 상한 뒤 할당 되돌리기 실패: %v", name, t.ID, intent.ID, err)
		}
		return true
	}
	e.stampFirstRun(t) // 首次真正执行 → 盖 first_run_at + 算 deadline(仅带 timeout 的任务)
	e.touch(t.ID)
	emit := func(r db.Activity) { e.emitActivity(t, r) }
	ectx := e.clockCtx(e.execContextFor(ctx, t.ID), t, false) // cancellable by Pause; 带任务 deadline
	if ectx.Err() != nil || e.IsDeleting(t.ID) {
		if err := transitionIntentState(t.Store, intent.ID, "running", "open"); err != nil {
			log.Printf("[worker %s] task %s 의도 #%d 할당 후 되돌리기 실패: %v", name, t.ID, intent.ID, err)
		}
		return true
	}
	// per-work child context so the planner's kill_work can stop just this work.
	workCtx, workCancel := context.WithCancelCause(ectx)
	runHandle := e.registerWork(intent.ID, workCancel)
	workCtx = context.WithValue(workCtx, controlledReadCompletionClaimKey{}, func() bool {
		return e.claimControlledReadCompletion(t.ID, intent.ID, runHandle, workCtx, ectx)
	})
	// wrap the guard hooks so steer_work can inject a mid-run course-correction
	// for THIS intent (drained before the worker's next tool call).
	iid := intent.ID
	taskEmit := func(a db.Activity) {
		nid := iid
		a.NodeID, a.Worker = &nid, name
		emit(a)
	}
	label := fmt.Sprintf("%s · #%d", name, iid)
	workCtx = intercept.WithTaskContext(workCtx, t.ID, label, taskEmit)
	// Acquire once for this whole work, including provider retries. A controlled
	// tombstone without a fresh server registration must never use legacy tools.
	var finishControlled func(...bool) error
	var finishHTTP func() error
	var controlledErr error
	if e.e2HTTP != nil {
		workCtx, finishHTTP, controlledErr = e.e2HTTP.PrepareWork(workCtx, t, intent)
	} else {
		workCtx, finishControlled, controlledErr = e.prepareControlledRead(workCtx, t, intent)
	}
	// nudges 有意建在 model_error 重跑循环之外:空转续跑的上限是「这条意图」的总量，
	// 重跑一轮不该把额度清零重来。
	hooks := steerHooks{
		inner:  t.Guard.Hooks(),
		drain:  func() (string, bool) { return e.drainSteer(iid) },
		nudges: &atomic.Int64{},
		limit:  e.emptyTurnNudgeLimit(),
		label:  label,
	}
	wTaskID, _ := strconv.ParseInt(t.ID, 10, 64)
	var reason harness.TerminalReason
	var wrote agent.WriteCounts
	var err error
	if controlledErr != nil {
		if e.e2HTTP != nil && !errors.Is(controlledErr, ErrE2HTTPBusy) {
			log.Printf("[E2] task %s 의도 #%d 작업 준비 거부", t.ID, intent.ID)
		}
		reason, err = harness.ReasonHookStopped, controlledErr
	} else {
		e.BeginLLMCall(t.ID)
		if hasChatMessage {
			reason, wrote, err = worker.ExecuteWithMessage(workCtx, name, wTaskID, e.m.assets, t.Store, intent, hooks, emit, e.m.enrich, t.NotifyFinding, requestID, message)
		} else {
			reason, wrote, err = worker.Execute(workCtx, name, wTaskID, e.m.assets, t.Store, intent, hooks, emit, e.m.enrich, t.NotifyFinding)
		}
		e.EndLLMCall(t.ID)
	}
	// model_error 收场 → 额外重跑几次（退避后再试）。仅在意图仍属本 work、任务
	// 未暂停/未终止/未取消【且未进入收尾】时重试；否则让位给对应分支处理(收尾期不
	// 再重试,避免退避挤占其他 worker 的优雅收尾窗口)。
	maxRetries, retryBackoff := e.modelErrorRetryPolicy()
	for attempt := 1; attempt <= maxRetries &&
		e.retryableWorkerModelError(reason, err) &&
		workCtx.Err() == nil && ectx.Err() == nil && !e.IsPaused(t.ID) && !e.isSettling(t.ID); attempt++ {
		log.Printf("[worker %s] task %s 의도 #%d model_error 로 종료, %v 뒤 재시도 (%d/%d)",
			name, t.ID, intent.ID, retryBackoff, attempt, maxRetries)
		// 대기하는 동안 다른 Worker나 Planner가 승인 예산에 닿을 수 있다.
		if sleepCtx(workCtx, retryBackoff) || e.firstModelBudget.LimitReached() {
			break
		}
		e.BeginLLMCall(t.ID)
		if hasChatMessage {
			reason, wrote, err = worker.ExecuteWithMessage(workCtx, name, wTaskID, e.m.assets, t.Store, intent, hooks, emit, e.m.enrich, t.NotifyFinding, requestID, message)
		} else {
			reason, wrote, err = worker.Execute(workCtx, name, wTaskID, e.m.assets, t.Store, intent, hooks, emit, e.m.enrich, t.NotifyFinding)
		}
		e.EndLLMCall(t.ID)
	}
	var finalizeErr error
	if finishHTTP != nil {
		finalizeErr = finishHTTP()
		if finalizeErr != nil {
			log.Printf("[E2] task %s 의도 #%d HTTP 감사 마감 실패", t.ID, intent.ID)
			err = errors.Join(err, finalizeErr)
			reason = harness.ReasonHookStopped
		}
	}
	if finishControlled != nil {
		completed := err == nil && reason == harness.ReasonCompleted && workCtx.Err() == nil && ectx.Err() == nil && !e.IsPaused(t.ID) && !e.IsDeleting(t.ID)
		finalizeErr = finishControlled(completed)
		if finalizeErr != nil {
			log.Printf("[E2] task %s intent #%d execution audit finalization failed: %v", t.ID, intent.ID, finalizeErr)
			err = errors.Join(err, finalizeErr)
			reason = harness.ReasonHookStopped
		}
	}
	e.workMu.Lock()
	completedControlled := runHandle.completionClaimed && finalizeErr == nil
	e.workMu.Unlock()
	// Capture kill state before detachWork cancels workCtx. kill = this work's
	// ctx was cancelled (planner kill_work) while the TASK ctx kept running; a
	// pause cancels the task ctx (ectx) instead. Checking workCtx.Err() AFTER
	// unregister would always be true (unregister cancels it) → every completed
	// work would be wrongly marked stopped.
	workCause := context.Cause(workCtx)
	killed := !completedControlled && workCtx.Err() != nil && ectx.Err() == nil
	action, completeWork := e.detachWork(intent.ID)
	// A caller may stop waiting and release its in-memory reservation before the
	// agent honors cancellation. The named context cause remains authoritative and
	// still settles the stopped run into a recoverable state.
	if !completedControlled && action == "" {
		switch {
		case errors.Is(workCause, agent.AbortWorkPausedByUser):
			action = "pause"
		case errors.Is(workCause, agent.AbortWorkCancelledByUser):
			action = "cancel"
		}
	}
	// An interrupted read is an execution failure, not a failure to pause or
	// cancel. The controller still needs the persisted state and cleanup result.
	var controlErr error
	defer func() { completeWork(controlErr) }()
	// 전송 불명은 재개 가능한 open/paused가 아니다. 감사 상태와 함께 그래프에도 고정한다.
	// 막힌 뒤에도 Planner를 깨운다: 다른 Worker가 없으면 Planner가 heartbeat까지 쉬었다(12/10 NodeGoat 3차: 7~8분 공백 4번).
	// 막힘 저장에 실패하면 의도가 running으로 남으므로 정상 끝의 저장 실패처럼 막힘 알림 없이 깨우기만 한다.
	if e.e2HTTP != nil && errors.Is(err, agent.ErrE2HTTPUnknown) {
		controlErr = t.Store.SetIntentBlockedReason(intent.ID, "e2_http_result_unknown")
		e.touch(t.ID)
		if controlErr != nil {
			log.Printf("[E2] task %s 의도 #%d 전송 불명 상태 저장 실패", t.ID, intent.ID)
			t.Notify()
			return true
		}
		log.Printf("[E2] task %s 의도 #%d 전송 결과 불명으로 차단", t.ID, intent.ID)
		t.NotifyResultUnknown(intent.ID)
		return true
	}
	if action == "pause" {
		controlErr = errors.Join(controlErr, transitionIntentState(t.Store, intent.ID, "running", "paused"))
		if controlErr != nil {
			log.Printf("[worker %s] task %s 의도 #%d 일시정지 상태 저장 실패: %v", name, t.ID, intent.ID, controlErr)
			return true
		}
		log.Printf("[worker %s] task %s 의도 #%d 일시정지됨", name, t.ID, intent.ID)
		e.touch(t.ID)
		return true
	}
	if action == "cancel" {
		// Park the stopped run in paused before handing cleanup to the API. If the
		// request disconnects after cancellation, the intent remains recoverable and
		// a later cancel can finish cleanup instead of leaving a phantom running row.
		controlErr = errors.Join(controlErr, transitionIntentState(t.Store, intent.ID, "running", "paused"))
		if controlErr != nil {
			log.Printf("[worker %s] task %s 의도 #%d 취소 펜스 저장 실패: %v", name, t.ID, intent.ID, controlErr)
			return true
		}
		log.Printf("[worker %s] task %s 의도 #%d 중지됨, 취소 정리 대기", name, t.ID, intent.ID)
		e.touch(t.ID)
		return true
	}
	// if a pause cancelled this run mid-flight, return the intent to the frontier
	// so it is re-claimed on resume — the worker will resume the prior LLM
	// conversation from its transcript instead of restarting from scratch.
	if !completedControlled && ectx.Err() != nil && taskExecutionPaused(context.Cause(ectx)) {
		if err := transitionIntentState(t.Store, intent.ID, "running", "open"); err != nil {
			log.Printf("[worker %s] task %s 의도 #%d 작업 일시정지 되돌리기 실패: %v", name, t.ID, intent.ID, err)
		}
		return true
	}
	// 任务超时收尾的硬兜底 cancel(非 pause、非 kill)取消了本 run → 归为 exhausted(已收尾),
	// 不要误标 blocked。此时 worker 通常已在 settlement 阶段把结果写回。
	if !completedControlled && ectx.Err() != nil && e.isSettling(t.ID) {
		if err := transitionIntentState(t.Store, intent.ID, "running", "exhausted"); err != nil {
			log.Printf("[worker %s] task %s 의도 #%d 시간 초과 마무리 상태 저장 실패: %v", name, t.ID, intent.ID, err)
		}
		log.Printf("[worker %s] task %s 의도 #%d 작업 시간 초과 마무리로 종료(exhausted), 기록 %s", name, t.ID, intent.ID, wrote)
		e.touch(t.ID)
		return true
	}
	// 任务已判完成(done via 常规路径)→ 上面 cancelExec 取消了本 run。意图结果已无意义,
	// 标 stopped(不是 blocked),别污染已完成任务的意图状态。
	if !completedControlled && ectx.Err() != nil && isTerminalStatus(e.m.TaskStatus(t.ID)) {
		// Planner가 목표 달성으로 끝내며 취소한 것(취소 원인 goal_met)이면 사유를 남겨 실행 결과에서 미완료로 세지 않는다
		// (#875 발견 6). 그 밖의 종료 뒤 취소는 지금처럼 사유 없이 stopped다.
		reason := ""
		if code, _, _, _ := agent.AbortReason(ectx); code == db.IntentStopReasonGoalMet {
			reason = db.IntentStopReasonGoalMet
		}
		if changed, err := t.Store.CompareAndSetIntentStopped(intent.ID, "running", reason); err != nil || !changed {
			log.Printf("[worker %s] task %s 의도 #%d 최종 상태 stopped 저장 실패: changed=%v err=%v", name, t.ID, intent.ID, changed, err)
		}
		log.Printf("[worker %s] task %s 의도 #%d 작업이 이미 완료되어 취소(stopped)", name, t.ID, intent.ID)
		e.touch(t.ID)
		return true
	}
	// killed by the planner: mark stopped (don't write back results, don't auto-reclaim).
	if killed {
		if err := transitionIntentState(t.Store, intent.ID, "running", "stopped"); err != nil {
			log.Printf("[worker %s] task %s 의도 #%d planner 중지 저장 실패: %v", name, t.ID, intent.ID, err)
		}
		log.Printf("[worker %s] task %s 의도 #%d 강제 종료됨(stopped)", name, t.ID, intent.ID)
		e.touch(t.ID)
		t.Notify()
		return true
	}
	if err != nil {
		log.Printf("[worker %s] intent %d: %v", name, intent.ID, err)
	}
	// terminal分流：撞步数上限 ≠ 完成。max_turns→exhausted（规划者据此知道这个方向
	// 试过但没真正做完、需换角度，而非当成已覆盖永久跳过）；出错→blocked；正常→done。
	state := "done"
	switch {
	case err != nil:
		state = "blocked"
	case reason == harness.ReasonMaxTurns:
		state = "exhausted"
		log.Printf("[worker %s] intent %d 단계 수 상한 도달(exhausted), 이번 기록 %s", name, intent.ID, wrote)
	case reason == harness.ReasonTimeout:
		state = "exhausted"
		log.Printf("[worker %s] intent %d 실행 시간 초과(exhausted), 마무리 뒤 기록 %s", name, intent.ID, wrote)
	}
	writeState := func() error { return transitionIntentState(t.Store, intent.ID, "running", state) }
	if state == "blocked" && e.e2HTTP != nil && (errors.Is(err, agent.ErrE2HTTPPolicyLimited) || errors.Is(err, agent.ErrE2HTTPUnsupported)) {
		// 프로그램이 확인한 미실행 사유를 보존한다. 일반 blocked나 결과 불명과 섞지 않는다.
		blockedReason := "e2_http_policy_limited"
		if errors.Is(err, agent.ErrE2HTTPUnsupported) {
			blockedReason = "e2_http_unsupported"
		}
		writeState = func() error { return transitionIntentBlockedReason(t.Store, intent.ID, blockedReason) }
	} else if state == "blocked" && isTaskLLMChainExhausted(err) {
		// 할당량 사유가 저장돼야 할당량을 다시 채운 뒤 ReopenIntentsByBlockedReason이 이 의도를 다시 연다.
		writeState = func() error { return transitionIntentBlockedReason(t.Store, intent.ID, db.IntentBlockedLLMQuota) }
	}
	settled, stateErr := saveIntentFinalState(writeState)
	if stateErr != nil && !settled {
		log.Printf("[worker %s] task %s 의도 #%d 최종 상태 %s 저장 실패: %s", name, t.ID, intent.ID, state, dropReason(stateErr))
	}
	e.touch(t.ID)
	if !settled {
		// 최종 상태를 저장하지 못했다. 끝났다고 알리면 Planner는 끝난 의도로 읽는데 DB에는 running으로 남는다(원본은 그래도
		// 알렸다). 완료 트리거 없이 깨우기만 한다: 이 작업이 남긴 관찰·발견은 이미 그래프에 있다. 의도는 running으로 남아
		// 완료 판정을 막고, 재시작 때 ResetRunningIntents가 원본대로 다시 open으로 돌린다.
		log.Printf("[worker %s] task %s 의도 #%d 종료(%s)를 저장하지 못해 완료 알림 없이 Planner만 깨움 (기록 %s)", name, t.ID, intent.ID, state, wrote)
		t.Notify()
		return true
	}
	if errors.Is(stateErr, db.ErrIntentStateConflict) {
		log.Printf("[worker %s] task %s 의도 #%d 다른 경로가 상태를 변경해 종료 상태 재기록 생략 (기록 %s)", name, t.ID, intent.ID, wrote)
	} else {
		log.Printf("[worker %s] task %s 의도 #%d 종료: %s (기록 %s)", name, t.ID, intent.ID, state, wrote)
	}
	t.NotifyDone(intent.ID) // results changed the graph -> wake the planner (with the just-finished intent id)
	return true
}

// saveIntentFinalState는 끝난 의도의 최종 상태를 저장한다. 저장했거나 다른 쪽이 이미 running에서 바꿔 놓았으면(CAS 충돌)
// settled다. 충돌은 다시 시도해도 같으니 바로 끝낸다. 그 밖의 오류는 순간 장애일 수 있어 짧게 다시 시도하고, 끝내 저장하지
// 못하면 settled=false와 마지막 오류다. 마지막 이전 시도가 커밋됐는데 응답만 잃었다면 다음 CAS가 충돌로 끝난다.
// 마지막 시도의 응답을 잃으면 완료를 확신할 수 없으므로 호출자가 완료 트리거 없이 깨우기만 한다.
func saveIntentFinalState(write func() error) (settled bool, err error) {
	for attempt := 1; ; attempt++ {
		err = write()
		if err == nil || errors.Is(err, db.ErrIntentStateConflict) {
			return true, err
		}
		if attempt >= intentFinalStateAttempts {
			return false, err
		}
		time.Sleep(time.Duration(attempt) * intentFinalStateBackoff)
	}
}

// runDetachedIntent runs one paused intent OUTSIDE the worker pool in its own
// goroutine — the human-message path. It transitions the intent paused->running
// itself (never through 'open'), so the pool, which only claims 'open', can never
// race it; the "at most one run per intent" invariant still holds because winning
// the CAS is the sole entry and work[intentID] was cleared when the pause settled.
// Because it does not compete for a frontier slot, a user message continues the
// worker immediately even when all pool slots are busy (mirroring how the
// main-agent chat handler starts its run directly). The spawned goroutine owns one
// task-operation admission for the whole run and roots its context at ctx (pass the
// server root, never the HTTP request, so a disconnect cannot strand the run while
// task pause/delete/shutdown still stops it). Returns an error if the run could not
// be started; the intent is left untouched in that case.
func (e *Engine) runDetachedIntent(ctx context.Context, t *Task, intentID int64, requestID, message, agentMessage string) error {
	if e.firstModelBudget.LimitReached() {
		return ErrFirstDiagnosisModelBudget
	}
	ctx = e.withRuntimeHooks(ctx)
	if !e.beginTaskOperation(t.ID) {
		return fmt.Errorf("task is being deleted")
	}
	release := true
	defer func() {
		if release {
			e.decInflight(t.ID)
		}
	}()
	_, worker := e.snapshotFor(t)
	if worker == nil {
		return errors.New(errDetachedWorkerNotReady)
	}
	node, err := t.Store.GetNode(intentID)
	if err != nil {
		return err
	}
	if node == nil || node.Kind != db.KindIntent {
		return fmt.Errorf("intent not found")
	}
	// 라운드 미루기가 풀 밖 실행을 풀 Worker 자리로 세지 않게, running으로 바꾸기 전에 세고 실행이 끝난 뒤 뺀다
	// (planner_round_defer.go). 세는 동안 DB보다 크게 잡혀 미루기 쪽이 아니라 바로 계획하는 쪽으로 틀린다.
	t.detachedRuns.Add(1)
	detached := true
	defer func() {
		if detached {
			t.detachedRuns.Add(-1)
		}
	}()
	changed, err := t.Store.CompareAndSetIntentState(intentID, "paused", "running")
	if err != nil {
		return err
	}
	if !changed {
		// 재개 CAS 충돌: controlIntent·sendWorkerMessage 의 재개 경로와 의미가 같으므로
		// task_control.go 의 errIntentCtrlStateConflictFmt 를 재사용해 단일 출처를 유지한다.
		return fmt.Errorf(errIntentCtrlStateConflictFmt, db.ErrIntentStateConflict)
	}
	node.State, node.Owner = "running", "chat"
	// Record the human turn as a visible activity BEFORE the run starts, so it is
	// ordered ahead of any worker step and never appears without the run happening.
	// Keep the UI copy concise; ExecuteWithMessage writes the server-resolved
	// reference snapshot into the intent transcript as the LLM input.
	uid := intentID
	e.emitActivity(t, db.Activity{NodeID: &uid, Worker: "user", Kind: "user", Summary: message, Detail: message})
	release = false  // ownership of the admission passes to the goroutine
	detached = false // 풀 밖 실행 수도 goroutine이 실행을 마친 뒤 뺀다
	go func() {
		defer func() {
			t.detachedRuns.Add(-1)
			e.decInflight(t.ID)
			e.maybeParkControlledTask(t)
		}()
		e.runIntent(ctx, t, "chat", worker, node, requestID, agentMessage)
	}()
	return nil
}

func taskExecutionPaused(cause error) bool {
	var abort *agent.AbortCause
	if !errors.As(cause, &abort) {
		return false
	}
	switch abort.Code {
	case "paused_by_user", "paused_by_orchestrator", "paused_on_reload", "paused_race_guard",
		"queued_for_admission", "llm_unavailable_queued", "task_deleted":
		return true
	default:
		return false
	}
}

func sleepCtx(ctx context.Context, d time.Duration) (done bool) {
	select {
	case <-ctx.Done():
		return true
	case <-time.After(d):
		return false
	}
}

// claimFrontierLimit는 Worker가 한 번에 훑는 열린 의도 수다(원본 값).
const claimFrontierLimit = 20

// claimNext는 열린 의도 하나를 잡는다. 잡을 것이 없으면 nil, nil이다. 조회나 잡기가 실패하면 그 오류를 돌려줘 "할 일 없음"과
// 구별한다(원본은 오류를 버려 DB 장애가 조용히 할 일 없음으로 보였다). 한 의도를 잡다 실패해도 다음 의도는 시도한다.
func (e *Engine) claimNext(t *Task, name string) (*db.Node, error) {
	fr, err := t.Store.Frontier(claimFrontierLimit)
	if err != nil {
		return nil, err
	}
	var claimErr error
	for _, in := range fr {
		ok, err := t.Store.ClaimIntent(in.ID, name)
		if err != nil {
			claimErr = err
			continue
		}
		if ok {
			return in, nil
		}
	}
	return nil, claimErr
}

// claimFailureLog는 Worker 하나의 할 일 조회 실패를 처음 실패할 때와 회복할 때만 로그로 남긴다. Worker 루프는 할 일이 없으면
// 짧게 쉬고 다시 돌아, 매번 남기면 DB 장애 동안 로그가 넘친다. Worker 루프 하나가 혼자 쓰므로 잠금이 없다.
type claimFailureLog struct{ failing bool }

func (l *claimFailureLog) observe(worker, taskID string, err error) {
	if l == nil {
		if err != nil {
			log.Printf("[worker %s] task %s 할 일 조회 실패: %s", worker, taskID, dropReason(err))
		}
		return
	}
	switch {
	case err != nil && !l.failing:
		l.failing = true
		log.Printf("[worker %s] task %s 할 일 조회 실패, 회복할 때까지 다시 남기지 않음: %s", worker, taskID, dropReason(err))
	case err == nil && l.failing:
		l.failing = false
		log.Printf("[worker %s] task %s 할 일 조회 회복", worker, taskID)
	}
}
