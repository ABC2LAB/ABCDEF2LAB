package server

import (
	"context"
	"errors"
	"log"
	"strconv"
	"sync"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/diagnosis"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/internal/diagnosticlog"
	"github.com/Autumn-27/artex/transmit"
)

var ErrFirstDiagnosisSupervisor = errors.New("첫 통합 진단의 실행·마감 상태를 확인하지 못했습니다")
var ErrFirstDiagnosisOutcome = errors.New("첫 통합 진단 실행 결과가 실패하거나 저장 완료를 확인하지 못했습니다")

var ErrFirstDiagnosisPreparation = errors.New("첫 통합 진단의 계획 준비를 완료하지 못했습니다")

// 원인은 errors.Is/Unwrap으로 보존하며 사람이 보는 출력에는 공급자 원문을 섞지 않는다.
type firstDiagnosisOperationFailure struct{ cause error }

func (firstDiagnosisOperationFailure) Error() string    { return ErrFirstDiagnosisSupervisor.Error() }
func (e firstDiagnosisOperationFailure) String() string { return e.Error() }
func (firstDiagnosisOperationFailure) GoString() string {
	return "server.firstDiagnosisOperationFailure[protected]"
}
func (firstDiagnosisOperationFailure) MarshalJSON() ([]byte, error) { return []byte(`{}`), nil }
func (e firstDiagnosisOperationFailure) Unwrap() error              { return e.cause }
func (firstDiagnosisOperationFailure) Is(target error) bool {
	return target == ErrFirstDiagnosisSupervisor
}
func firstDiagnosisFailure(cause error) error {
	if cause == nil {
		return ErrFirstDiagnosisSupervisor
	}
	return firstDiagnosisOperationFailure{cause: cause}
}

type firstDiagnosisOutcomeFailure struct{ cause error }

func (firstDiagnosisOutcomeFailure) Error() string    { return ErrFirstDiagnosisOutcome.Error() }
func (e firstDiagnosisOutcomeFailure) String() string { return e.Error() }
func (firstDiagnosisOutcomeFailure) GoString() string {
	return "server.firstDiagnosisOutcomeFailure[protected]"
}
func (firstDiagnosisOutcomeFailure) MarshalJSON() ([]byte, error) { return []byte(`{}`), nil }
func (e firstDiagnosisOutcomeFailure) Unwrap() error              { return e.cause }
func (firstDiagnosisOutcomeFailure) Is(target error) bool         { return target == ErrFirstDiagnosisOutcome }

// firstDiagnosisCheckFailure는 감독자의 어느 검사가 실행을 멈췄는지 고정 사유 코드로 싣는다. 진단 로그의 실패 행이
// 단계의 일반 사유(execution_failed 등) 대신 이 코드를 남긴다(11/16 실제 회차: 마감 실패 사유가 남지 않음). 호출자에게는
// 감싼 원래 오류(감독 실패·결과 실패)로 보인다. 사유 코드는 진단 로그 어휘에 있어야 한다.
type firstDiagnosisCheckFailure struct {
	reason string
	err    error
}

func (e firstDiagnosisCheckFailure) Error() string { return e.err.Error() }
func (e firstDiagnosisCheckFailure) Unwrap() error { return e.err }

func firstDiagnosisCheckFailed(reason string, err error) error {
	return firstDiagnosisCheckFailure{reason: reason, err: err}
}

// diagnosisCheckReason은 오류에 실린 검사 실패 사유 코드다. 없으면 false다.
func diagnosisCheckReason(err error) (string, bool) {
	var failure firstDiagnosisCheckFailure
	if errors.As(err, &failure) && failure.reason != "" {
		return failure.reason, true
	}
	return "", false
}

type firstDiagnosisRegistrationKey struct{}
type firstDiagnosisRegistrationTicket struct{ taskID string }

// 이 ticket은 등록의 배타 busy 검사가 끝난 서버 내부에서만 발급한다.
func firstDiagnosisRegistrationContext(ctx context.Context, taskID string) context.Context {
	return context.WithValue(ctx, firstDiagnosisRegistrationKey{}, firstDiagnosisRegistrationTicket{taskID: taskID})
}

// FirstDiagnosisSupervisor는 한 서버의 실제 task·writer·실행 종료를 감독한다.
// 운영자 승인이나 대상 권한은 별도 호스트 공급자가 검사하며 이 타입이 생성하지 않는다.
type FirstDiagnosisSupervisor struct {
	// goal은 작업 목표 문장의 공통 부분·제품 전용 부분 SHA다(SetGoalDigests). 실행 기록에 남겨 평가 러너가 원본(B)
	// 본문의 공통 부분과 대조한다(평가 결정안 exploration-split-decision §6). 없으면 기록에 싣지 않는다.
	goal *diagnosisGoalDigests
	// objectPaths는 회차 시작 때 대상의 유효 선언에서 받은 경로 ID 조회 틀이다(SetDeclaredObjectPaths). 회차 마감이 짝 없는 객체 수준
	// 후보의 주장 요청을 원본으로 고를지 이 틀로 정한다. 모델 입력이 아니라 감독자 메모리에만 둔다. 없으면 그 고르기를 하지 않는다.
	objectPaths []string
	ctx         context.Context
	m           *Manager
	mu          sync.Mutex
	server      *Server
	closing     bool
	closed      bool
	running     bool
	preparing   bool
	runStarted  bool
	// e2Closed는 회차 실행이 E② 실행 닫기(audit_close 단계 또는 작업대 중지 마감)를 이미 기록했는지다. 아니면 게이트웨이 마감
	// (cancelAndDrain)이 E②를 닫으며 audit_close 단계를 남긴다(제품 화면 중지·대상 승인 만료·실패로 끝난 회차, D2).
	e2Closed bool
	// e3Recorded는 이 감독자의 E③ 훅(확정 단계 또는 중지 기록)을 이미 불렀는지다. 결과 파일은 회차마다 하나다.
	e3Recorded       bool
	admissionGranted bool
	permit           string
	runTask          string
	runIntent        int64
	registered       bool
	runErr           error
	runLogErr        error
	// budgetCause는 budget_limited로 마감할 때 먼저 닿은 상한의 진단 로그 사유다(run_summary reason_code, 12/2 NodeGoat).
	budgetCause string
	completed   bool
	// result는 감사가 닫힌 실행의 결과다(실행 결과 상태 값 계약). completed일 때만 밖에 보인다.
	result *diagnosis.RunResult
	// stopped는 정상 마감하지 못한 실행의 마감 때 intent 결과 개수다(중지된 실행에 싣는다).
	stopped         *diagnosis.IntentOutcomes
	operations      sync.WaitGroup
	ownedTask       string
	operationCancel context.CancelFunc
	joinDone        chan struct{}
	// timeCloseAt·timeDrain은 회차 실행 시간 상한의 마감 시작 시각과 진행 중 작업 마무리 유예다(SetTimeBudget).
	// 0이면 시간 마감을 하지 않는다(엔진 자체 기한과 실행 문맥만 남음).
	timeCloseAt time.Time
	timeDrain   time.Duration
	// e3Confirmation은 일반 HTTP 실행의 E③ 확정 단계 훅이다(SetE3Confirmation). 비어 있으면 확정 단계 없이 지금처럼 마감한다.
	e3Confirmation FirstDiagnosisE3Hooks
}

// FirstDiagnosisE3Hooks는 일반 HTTP 실행의 E③ 확정 단계 훅 둘이다(E③ 확정 경로 결정 §5).
type FirstDiagnosisE3Hooks struct {
	// Run은 모델 단계가 정상 마감에 닿았을 때 E② 마감 전에 한 번 부른다(확정 단계).
	Run func(ctx context.Context, taskID string, begin func()) error
	// Stopped는 Run을 부르지 못하고 실행이 끝날 때(중지·취소·실패·시간 초과 상태) 한 번 부른다. 요청 없이 그 회차의 확정
	// 단계 상태(비활성 근거 또는 중단)만 기록한다(#738 이동찬 리뷰: 공식 평가가 읽는 결과 파일이 중지 마감에서 빠지지 않게).
	Stopped func(ctx context.Context, taskID string) error
}

// SetE3Confirmation은 일반 HTTP 실행의 E③ 확정 단계를 정한다(E③ 확정 경로 결정 §5). 감독자는 모델 활동이 모두 끝난 뒤
// (진행 중 작업·모델 호출 0, 실행 허가 닫힘) E② 마감(fence) 전에 한 번 부른다. 등록 GET(평가) 경로는 부르지 않는다.
// 확정 단계의 결과는 따로 기록하고, 실패해도 모델 단계의 실행 결과를 바꾸지 않는다. Run 전에 한 번만 정한다.
// begin은 확정 단계가 실제로 대상 요청을 시작할 때만 훅이 부른다(e3contract.Deps.Started). 그때만 엔진을 정리 상태로 두고
// 단계를 기록한다. 꺼진 회차(선언 없음·연결 없음 등)는 begin을 부르지 않아 감독자 흐름이 E③가 없을 때와 같다(Go 조건 2).
// begin은 감독자 실행 흐름의 지역 상태를 바꾸므로 훅 안에서 같은 고루틴으로만 부른다.
// 둘 다 있어야 받는다. Stopped는 확정 단계가 불리지 않은 채 끝나는 모든 경로에서 한 번 불린다.
func (s *FirstDiagnosisSupervisor) SetE3Confirmation(hooks FirstDiagnosisE3Hooks) error {
	if s == nil || hooks.Run == nil || hooks.Stopped == nil {
		return ErrFirstDiagnosisSupervisor
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing || s.closed || s.running || s.runStarted || s.e3Confirmation.Run != nil {
		return ErrFirstDiagnosisSupervisor
	}
	s.e3Confirmation = hooks
	return nil
}

// FirstDiagnosisTimeBudgetDrain은 시간 상한 마감 때 진행 중 작업을 기다리는 유예의 상한이다. 엔진 원래 정리 순서의
// 유예(settleDrainGrace)와 같다. 호출자는 회차 실행 시간 안에 마감이 끝나도록 이보다 짧게 줄 수 있다.
const FirstDiagnosisTimeBudgetDrain = settleDrainGrace

// SetTimeBudget은 회차 실행 시간 상한의 마감을 정한다(실행 결과 상태 값 계약 §3.4). closeAt부터 새 계획·새 intent를
// 시작하지 않고(budget_limited), 진행 중 작업은 drain 동안 마무리한 뒤 끝나지 않았으면 멈춘다. 진행 중 작업이 끝나면
// 실행을 budget_limited로 마감한다. Run 전에 한 번만 부른다.
// SetGoalDigests는 이 실행의 목표 문장 공통 부분·제품 전용 부분 SHA-256(소문자 16진 64자)을 정한다. 실행 시작 전에
// 한 번만 정할 수 있고, 형식이 틀리거나 다시 정하면 거부한다.
func (s *FirstDiagnosisSupervisor) SetGoalDigests(common, product string) error {
	if s == nil || !sha256HexPattern.MatchString(common) || !sha256HexPattern.MatchString(product) {
		return ErrFirstDiagnosisSupervisor
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.goal != nil || s.runStarted {
		return ErrFirstDiagnosisSupervisor
	}
	s.goal = &diagnosisGoalDigests{Version: diagnosisGoalDigestVersion, CommonSHA256: common, ProductSHA256: product}
	return nil
}

// SetDeclaredObjectPaths는 이 회차의 선언 객체 조회 틀을 회차 시작 전에 한 번 정한다. 틀 하나하나의 모양은 고를 때
// e3contract.ObjectIDFromPath가 다시 확인한다(무효 틀은 아무 경로에도 맞지 않음).
func (s *FirstDiagnosisSupervisor) SetDeclaredObjectPaths(templates []string) error {
	if s == nil || len(templates) == 0 || len(templates) > e3contract.MaxDeclarationTypes {
		return ErrFirstDiagnosisSupervisor
	}
	for _, t := range templates {
		if t == "" || len(t) > maxDeclaredObjectPathBytes {
			return ErrFirstDiagnosisSupervisor
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.objectPaths != nil || s.runStarted {
		return ErrFirstDiagnosisSupervisor
	}
	s.objectPaths = append([]string(nil), templates...)
	return nil
}

// maxDeclaredObjectPathBytes는 선언 객체 조회 틀 하나의 상한이다. 틀은 선언 검증을 지난 경로라 짧다. 넘으면 감독자가 받지 않는다.
const maxDeclaredObjectPathBytes = 2 << 10

// firstDiagnosisDeadlineDrain은 엔진 기한을 시간 상한으로 쓰는 실행의 진행 중 작업 유예다. 엔진 정리 유예 상한과 작업
// 시간의 1/4 중 작은 값이라, 짧은 작업도 3/4 이상을 작업에 쓴다.
func firstDiagnosisDeadlineDrain(timeoutSeconds int) time.Duration {
	return min(FirstDiagnosisTimeBudgetDrain, time.Duration(timeoutSeconds)*time.Second/firstDiagnosisDeadlineDrainShare)
}

// FirstDiagnosisPreparationTimeout은 준비 단계(모델 결속·목표 만들기·첫 계획) 전체 상한이다. 원래 2분이었는데,
// 2026-11-23 화면 VAmPI 점검(외부 모델)에서 목표 만들기와 첫 계획이 합쳐 100.5초 걸렸고 앞선 두 시도는 2분 안에 계획
// 호출을 끝내지 못해 계획 실패로 끝났다. 목표 만들기와 첫 계획은 같은 준비 문맥에서 차례로 돈다. 그래서 목표 만들기 전체를
// 따로 묶고(firstDiagnosisGoalCreationLimit, 여러 모델 턴 포함), 준비 상한은 '목표 만들기 상한 + 계획 한 번의 상한 +
// 결속·처리 여유'로 계산한다(170 + 170 + 60 = 400초, 2026-11-23 사용자 결정·#879 리뷰). 원본 ARTEX(B)에는 이 단계가 없어
// B 조건은 바뀌지 않는다.
const (
	// firstDiagnosisGoalCreationLimit은 목표 만들기(목표 분해, 모델 턴 여러 번) 전체의 상한이다. 넘으면 분해만 끊고
	// 원래 작업 목표로 계획을 계속한다(P3 결정안 C11 결정 1과 같은 길). 계획 한 번의 상한과 같은 170초로 둔다.
	firstDiagnosisGoalCreationLimit = agent.E2HTTPPlannerDefaultDuration
	// firstDiagnosisPreparationMargin은 모델 결속·작업 확인·목표 저장 같은 호출 밖 처리에 남기는 여유다.
	firstDiagnosisPreparationMargin  = time.Minute
	FirstDiagnosisPreparationTimeout = firstDiagnosisGoalCreationLimit + agent.E2HTTPPlannerDefaultDuration + firstDiagnosisPreparationMargin
)

// firstDiagnosisGoalCreationTimeout은 실제로 쓰는 목표 만들기 상한이다(통합 시험만 짧게 바꾼다).
var firstDiagnosisGoalCreationTimeout = firstDiagnosisGoalCreationLimit

// firstDiagnosisPreparationContext는 준비 단계 하나의 문맥이다(기한 FirstDiagnosisPreparationTimeout).
func firstDiagnosisPreparationContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, FirstDiagnosisPreparationTimeout)
}

// firstDiagnosisDeadlineDrainShare는 엔진 기한 마감 유예가 작업 시간에서 차지할 수 있는 몫의 분모다.
const firstDiagnosisDeadlineDrainShare = 4

func (s *FirstDiagnosisSupervisor) SetTimeBudget(closeAt time.Time, drain time.Duration) error {
	if s == nil || closeAt.IsZero() || drain < 0 || drain > FirstDiagnosisTimeBudgetDrain {
		return ErrFirstDiagnosisSupervisor
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing || s.closed || s.running || s.runStarted || !s.timeCloseAt.IsZero() {
		return ErrFirstDiagnosisSupervisor
	}
	s.timeCloseAt, s.timeDrain = closeAt, drain
	return nil
}

func (*FirstDiagnosisSupervisor) String() string { return "server.FirstDiagnosisSupervisor[protected]" }
func (*FirstDiagnosisSupervisor) GoString() string {
	return "server.FirstDiagnosisSupervisor[protected]"
}

func NewFirstDiagnosisSupervisor(ctx context.Context, m *Manager) (*FirstDiagnosisSupervisor, error) {
	if ctx == nil || ctx.Err() != nil || m == nil || m.pg == nil || m.pg.DB == nil || m.tasks == nil {
		return nil, ErrFirstDiagnosisSupervisor
	}
	if err := m.pg.PingContext(ctx); err != nil {
		return nil, ErrFirstDiagnosisSupervisor
	}
	return &FirstDiagnosisSupervisor{ctx: ctx, m: m}, nil
}

func (s *FirstDiagnosisSupervisor) Attach(server *Server) error {
	if s == nil || server == nil || server.ctx == nil || server.ctx.Err() != nil || !server.firstDiagnosis || server.m != s.m || server.engine == nil || server.engine.m != s.m || !server.engine.firstDiagnosis {
		return ErrFirstDiagnosisSupervisor
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil || s.closing || s.closed || s.server != nil {
		return ErrFirstDiagnosisSupervisor
	}
	busy := false
	server.engine.started.Range(func(_, _ any) bool { busy = true; return false })
	for _, task := range s.m.List() {
		state := task.lifecycleSnapshot()
		busy = busy || state.Queued || (!state.Paused && !db.IsTerminal(state.Status))
	}
	if busy || server.engine.firstDiagnosisAdmission != nil {
		return ErrFirstDiagnosisSupervisor
	}
	// 생성자는 아직 task loop를 시작하지 않는다. 이 callback 설치 뒤에만 admission을 허용한다.
	server.engine.firstDiagnosisAdmission = func(task *Task) error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if task == nil || s.ctx.Err() != nil || s.closing || s.closed || !s.running || !s.admissionGranted || s.ownedTask != task.ID || s.permit != task.ID || s.server != server || server.firstDiagnosisPreparation || server.firstDiagnosisAdmissionStopped.Load() {
			return ErrFirstDiagnosisSupervisor
		}
		current, ok := s.m.Task(task.ID)
		if !ok || current != task || task.Store == nil || task.ExpID <= 0 || task.Store.ID() != task.ExpID {
			return ErrFirstDiagnosisSupervisor
		}
		return nil
	}
	s.server = server
	return nil
}

func (s *FirstDiagnosisSupervisor) task(ctx context.Context, id string, load bool) (*Task, error) {
	if s == nil || ctx == nil || ctx.Err() != nil || id == "" {
		return nil, ErrFirstDiagnosisSupervisor
	}
	number, err := strconv.ParseInt(id, 10, 64)
	if err != nil || number <= 0 || strconv.FormatInt(number, 10) != id {
		return nil, ErrFirstDiagnosisSupervisor
	}
	task, ok := s.m.Task(id)
	if !ok && load {
		row, readErr := s.m.pg.GetTask(number)
		if readErr != nil || row == nil || row.ID != number || row.ExplorationID <= 0 {
			return nil, ErrFirstDiagnosisSupervisor
		}
		s.m.mu.Lock()
		task = s.m.tasks[id]
		if task == nil {
			task = taskFromPG(row, s.m.pg.Exploration(row.ExplorationID), s.m.interceptor)
			s.m.tasks[id] = task
		}
		s.m.mu.Unlock()
	}
	if task == nil || task.ID != id || task.ExpID <= 0 || task.Store == nil || task.Store.ID() != task.ExpID {
		return nil, ErrFirstDiagnosisSupervisor
	}
	var actualExp int64
	if err := s.m.pg.QueryRowContext(ctx, "SELECT exploration_id FROM tasks WHERE id=$1 AND deleted_at IS NULL", number).Scan(&actualExp); err != nil || actualExp != task.ExpID {
		return nil, ErrFirstDiagnosisSupervisor
	}
	return task, nil
}

func (s *FirstDiagnosisSupervisor) CheckTaskQuiescent(ctx context.Context, taskID int64) error {
	if s == nil || ctx == nil || ctx.Err() != nil || taskID <= 0 {
		return ErrFirstDiagnosisSupervisor
	}
	task, err := s.task(ctx, strconv.FormatInt(taskID, 10), true)
	if err != nil {
		return err
	}
	state := task.lifecycleSnapshot()
	if !state.Paused || state.Queued {
		return ErrFirstDiagnosisSupervisor
	}
	var paused, queued bool
	if err := s.m.pg.QueryRowContext(ctx, "SELECT paused,queued FROM tasks WHERE id=$1 AND deleted_at IS NULL", taskID).Scan(&paused, &queued); err != nil || !paused || queued {
		return ErrFirstDiagnosisSupervisor
	}
	s.mu.Lock()
	server := s.server
	closed := s.closed
	preparing := s.preparing
	s.mu.Unlock()
	if closed || preparing {
		return ErrFirstDiagnosisSupervisor
	}
	if server == nil {
		return s.pinTask(task.ID)
	} // Attach 이전에는 이 감독자에게 실행 admission이 없다.
	expected := int64(0)
	if ticket, ok := ctx.Value(firstDiagnosisRegistrationKey{}).(firstDiagnosisRegistrationTicket); ok && ticket.taskID == task.ID {
		expected = 1
	}
	if !server.engine.IsPaused(task.ID) || server.engine.inflightCount(task.ID) != expected || server.engine.ActiveLLMCalls(task.ID) != 0 {
		return ErrFirstDiagnosisSupervisor
	}
	server.engine.workMu.Lock()
	busy := len(server.engine.work) != 0
	server.engine.workMu.Unlock()
	server.chatMu.Lock()
	for _, active := range server.chatBusy {
		busy = busy || active
	}
	server.chatMu.Unlock()
	if busy {
		return ErrFirstDiagnosisSupervisor
	}
	return s.pinTask(task.ID)
}

func (s *FirstDiagnosisSupervisor) pinTask(taskID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ownedTask != "" && s.ownedTask != taskID {
		return ErrFirstDiagnosisSupervisor
	}
	s.ownedTask = taskID
	return nil
}
func (s *FirstDiagnosisSupervisor) owned() (*Task, error) {
	s.mu.Lock()
	id := s.ownedTask
	s.mu.Unlock()
	if id == "" {
		return nil, nil
	}
	task, ok := s.m.Task(id)
	if !ok || task == nil {
		return nil, ErrFirstDiagnosisSupervisor
	}
	return task, nil
}
func (s *FirstDiagnosisSupervisor) trackCancel(cancel context.CancelFunc) {
	s.mu.Lock()
	s.operationCancel = cancel
	closing := s.closing
	s.mu.Unlock()
	if closing {
		cancel()
	}
}

func (s *FirstDiagnosisSupervisor) AuthorizeExecution(ctx context.Context, scope transmit.Scope, intentID int64) error {
	if s == nil || ctx == nil || ctx.Err() != nil || s.ctx.Err() != nil || intentID <= 0 || scope.RunRef == "" || scope.ResetRef == "" || scope.PolicyRef == "" || scope.CaseRef == "" {
		return ErrFirstDiagnosisSupervisor
	}
	s.mu.Lock()
	server := s.server
	permitted := s.running && s.admissionGranted && !s.closing && !s.closed && s.permit == scope.TaskRef && s.ownedTask == scope.TaskRef
	s.mu.Unlock()
	if !permitted || server == nil || server.firstDiagnosisPreparation || server.firstDiagnosisAdmissionStopped.Load() {
		return ErrFirstDiagnosisSupervisor
	}
	task, err := s.task(ctx, scope.TaskRef, false)
	if err != nil || server.engine.IsPaused(task.ID) || server.engine.IsDeleting(task.ID) {
		return ErrFirstDiagnosisSupervisor
	}
	state := task.lifecycleSnapshot()
	if state.Paused || state.Queued || db.IsTerminal(state.Status) {
		return ErrFirstDiagnosisSupervisor
	}
	intent, err := task.Store.GetNode(intentID)
	if err != nil || intent == nil || intent.Kind != db.KindIntent || (intent.State != "open" && intent.State != "running") {
		return ErrFirstDiagnosisSupervisor
	}
	return nil
}

// 준비는 실행 권한을 만들지 않는다. 캐시와 실제 SQL 행이 모두 준비 상태여야 한다.
func (s *FirstDiagnosisSupervisor) checkPreparationTask(ctx context.Context, task *Task) error {
	if s == nil || ctx == nil || ctx.Err() != nil || s.ctx.Err() != nil || task == nil || task.Store == nil || task.Store.ID() != task.ExpID {
		return ErrFirstDiagnosisPreparation
	}
	state := task.lifecycleSnapshot()
	if !state.Paused || state.Queued || state.FirstRunAt != 0 || state.CompletedAt != 0 || db.IsTerminal(state.Status) {
		return ErrFirstDiagnosisPreparation
	}
	var explorationID int64
	var paused, queued, neverRun bool
	var status string
	err := s.m.pg.QueryRowContext(ctx, `SELECT exploration_id,paused,queued,status,first_run_at IS NULL AND completed_at IS NULL
 FROM tasks WHERE id=$1 AND deleted_at IS NULL`, task.ID).Scan(&explorationID, &paused, &queued, &status, &neverRun)
	if err != nil || explorationID != task.ExpID || !paused || queued || !neverRun || db.IsTerminal(status) || ctx.Err() != nil || s.ctx.Err() != nil {
		return ErrFirstDiagnosisPreparation
	}
	return nil
}

func (s *FirstDiagnosisSupervisor) PrepareIntents(ctx context.Context, taskID string) (resultErr error) {
	started := time.Now()
	preparationStage := "task_binding"
	var observedContextErr error
	defer func() {
		loggedErr := resultErr
		if observedContextErr != nil {
			loggedErr = observedContextErr
		}
		reason := "planner_failed"
		if preparationStage == "task_binding" {
			reason = "task_binding_failed"
		}
		if preparationStage == "model_profile" {
			reason = "model_profile_invalid"
		}
		diagnosisStage(ctx, mustFirstDiagnosisTaskNumber(taskID), preparationStage, loggedErr, reason, started)
	}()
	if s == nil || ctx == nil || ctx.Err() != nil || s.ctx.Err() != nil {
		return ErrFirstDiagnosisPreparation
	}
	s.mu.Lock()
	server := s.server
	if server == nil || !server.firstDiagnosisPreparation || s.closing || s.closed || s.running || s.preparing {
		s.mu.Unlock()
		return ErrFirstDiagnosisPreparation
	}
	s.preparing = true
	s.operations.Add(1)
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.preparing = false; s.mu.Unlock(); s.operations.Done() }()
	prepare, cancel := firstDiagnosisPreparationContext(ctx)
	s.trackCancel(cancel)
	defer cancel()
	defer captureDiagnosisContextError(prepare, &observedContextErr)
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	task, err := s.task(prepare, taskID, true)
	if err != nil {
		return ErrFirstDiagnosisPreparation
	}
	if s.checkPreparationTask(prepare, task) != nil {
		return ErrFirstDiagnosisPreparation
	}
	server.engine.Pause(task.ID, agent.AbortPausedRaceGuard)
	if server.engine.inflightCount(task.ID) != 0 || server.engine.ActiveLLMCalls(task.ID) != 0 {
		return ErrFirstDiagnosisPreparation
	}
	if active, err := task.Store.HasActiveIntent(); err != nil || active {
		return ErrFirstDiagnosisPreparation
	}
	if err := s.pinTask(task.ID); err != nil {
		return ErrFirstDiagnosisPreparation
	}
	preparationStage = "model_profile"
	if err := server.bindFirstDiagnosisModel(prepare, task); err != nil {
		return ErrFirstDiagnosisPreparation
	}
	planner, _ := server.engine.snapshotFor(task)
	if planner == nil {
		return ErrFirstDiagnosisPreparation
	}
	if !server.engine.beginTaskOperation(task.ID) {
		return ErrFirstDiagnosisPreparation
	}
	defer server.engine.decInflight(task.ID)
	preparationStage = "planning"
	planning := server.firstDiagnosisPlanningContext(server.engine.withRuntimeHooks(prepare))
	emit := func(activity db.Activity) { server.engine.emitActivity(task, activity) }
	// 분해가 실패해도 계속하므로(C11), 분해 중 task 상태가 바뀌었는지 계획 전에 다시 본다.
	if err := server.createFirstDiagnosisGoals(planning, task, emit); err != nil || planning.Err() != nil || s.checkPreparationTask(planning, task) != nil {
		return ErrFirstDiagnosisPreparation
	}
	lastIntent, observed := s.plannerLogStart(planning, task)
	planStarted := time.Now()
	server.engine.BeginLLMCall(task.ID)
	_, _, planErr := planner.Plan(planning, mustFirstDiagnosisTaskNumber(task.ID), server.m.Assets(), task.Store, task.Goal, nil, emit)
	server.engine.EndLLMCall(task.ID)
	server.engine.plannerLogFinish(planning, task, lastIntent, observed, planErr, planStarted)
	// 첫 계획에서 intent가 0개여도 실패가 아니다. 실행 단계의 Planner가 알림·심장박동 때 다시 계획하고, 실행이 상한·목표
	// 달성으로 끝날 때까지 없으면 no_intents로 마감한다(C11 결정 2). 저장소에서 못 읽은 경우만 실패다.
	_, readErr := task.Store.HasActiveIntent()
	if readErr != nil {
		_ = diagnosticlog.Emit(ctx, diagnosticlog.Event{Component: "planner", Event: "stage_finished", TaskID: mustFirstDiagnosisTaskNumber(taskID), Stage: "planning", Status: "failed", ReasonCode: "intent_storage_failed"})
	}
	if planErr != nil || planning.Err() != nil || readErr != nil || s.checkPreparationTask(planning, task) != nil || server.checkFirstDiagnosisModel(planning, task) != nil {
		return ErrFirstDiagnosisPreparation
	}
	return nil
}

func mustFirstDiagnosisTaskNumber(id string) int64 { n, _ := strconv.ParseInt(id, 10, 64); return n }

// e3StoppedBeforeEntry는 Run이 실행에 들어가지 못하고 중지로 끝날 때 E③ 중지 기록을 한 번 부른다. 등록 GET 경로, 훅이
// 없을 때, 이미 다른 Run이 시작했거나 기록했을 때는 부르지 않는다. 실행 문맥이 취소돼도 기록은 끝까지 한다(대상 요청 없음).
func (s *FirstDiagnosisSupervisor) e3StoppedBeforeEntry(ctx context.Context, taskID, snapshotRef string) {
	if snapshotRef != "" {
		return
	}
	s.mu.Lock()
	hooks := s.e3Confirmation
	// 준비 서버·서버 없음은 확정 단계가 없는 설정이고, 다른 Run이 도는 중이거나 이미 시작했으면 그쪽이 기록한다.
	skip := hooks.Stopped == nil || s.server == nil || s.server.firstDiagnosisPreparation || s.running || s.preparing ||
		s.runStarted || s.e3Recorded
	if !skip {
		s.e3Recorded = true
	}
	s.mu.Unlock()
	if skip {
		return
	}
	if err := hooks.Stopped(context.WithoutCancel(ctx), taskID); err != nil {
		log.Printf(logT("[first-diagnosis] task %s E③ 중지 기록 실패"), taskID)
	}
}

func (s *FirstDiagnosisSupervisor) Run(ctx context.Context, taskID string, intentID int64, snapshotRef string) (err error) {
	if s == nil || ctx == nil || intentID < 0 || (snapshotRef != "" && intentID == 0) {
		return ErrFirstDiagnosisSupervisor
	}
	// 실행에 들어가기 전에 중지된 경우(실행 문맥·감독자 문맥 취소, 감독자 종료 중)에도 E③ 중지 기록을 한 번 남긴다(#738 이동찬
	// 리뷰). 다른 Run이 이미 돌았거나 도는 중이면 그쪽이 기록한다.
	if ctx.Err() != nil {
		s.e3StoppedBeforeEntry(ctx, taskID, snapshotRef)
		return firstDiagnosisFailure(ctx.Err())
	}
	if s.ctx.Err() != nil {
		s.e3StoppedBeforeEntry(ctx, taskID, snapshotRef)
		return firstDiagnosisFailure(s.ctx.Err())
	}
	s.mu.Lock()
	server := s.server
	if server == nil || server.firstDiagnosisPreparation || s.closing || s.closed || s.running || s.preparing || s.runStarted {
		stoppedBeforeEntry := s.closing || s.closed
		s.mu.Unlock()
		if stoppedBeforeEntry {
			s.e3StoppedBeforeEntry(ctx, taskID, snapshotRef)
		}
		return ErrFirstDiagnosisSupervisor
	}
	stage := "admission"
	var observedRunErr error
	runStartedAt := time.Now()
	stageStartedAt := runStartedAt
	setStage := func(next string) {
		diagnosisStage(ctx, mustFirstDiagnosisTaskNumber(taskID), diagnosisLogStage(stage), nil, "execution_failed", stageStartedAt)
		stage, stageStartedAt = next, time.Now()
		_ = diagnosticlog.Emit(ctx, diagnosticlog.Event{Component: "supervisor", Event: "stage_started", TaskID: mustFirstDiagnosisTaskNumber(taskID), Stage: diagnosisLogStage(stage), Status: "started"})
	}
	s.running = true
	s.runStarted = true
	s.permit = taskID
	s.runTask = taskID
	s.runIntent = intentID
	s.registered = snapshotRef != ""
	timeCloseAt, timeDrain := s.timeCloseAt, s.timeDrain
	e3Confirmation := s.e3Confirmation
	if s.e3Recorded {
		// 진입 전 중지로 이미 기록했다. 결과 파일은 회차마다 하나라 이 실행은 E③ 훅을 부르지 않는다.
		e3Confirmation = FirstDiagnosisE3Hooks{}
	}
	s.e3Recorded = s.e3Recorded || e3Confirmation.Stopped != nil && snapshotRef == ""
	s.operations.Add(1)
	s.mu.Unlock()
	// 확정 단계(Run)를 부르지 못하고 끝나는 모든 경로(중지·취소·실패·시간 초과 상태·준비 거부)에서 중지 기록을 남긴다. 등록 GET
	// 경로는 확정 단계가 없다. 실행 문맥이 취소됐어도 기록은 끝까지 한다(대상 요청은 없다).
	e3Handled := false
	if e3Confirmation.Stopped != nil && snapshotRef == "" {
		defer func() {
			if e3Handled {
				return
			}
			if stopErr := e3Confirmation.Stopped(context.WithoutCancel(ctx), taskID); stopErr != nil {
				log.Printf(logT("[first-diagnosis] task %s E③ 중지 기록 실패"), taskID)
			}
		}()
	}
	_ = diagnosticlog.Emit(ctx, diagnosticlog.Event{Component: "supervisor", Event: "run_started", TaskID: mustFirstDiagnosisTaskNumber(taskID), IntentID: intentID, Stage: "admission", Status: "started"})
	defer func() {
		// 보내기 전 검사가 끊은 회차인지는 실행 문맥과 감독자 문맥 둘에서 본다(protectedRunStopError, #1024 러너 §7: 초안만
		// 중지 사유를 받고 감독자는 user_cancelled였다).
		protectedStop := func(e error) error { return protectedRunStopError(ctx, s.ctx, e) }
		err = protectedStop(err)
		loggedErr := err
		if observedRunErr != nil {
			loggedErr = protectedStop(observedRunErr)
		}
		loggedErr = targetEndedStopError(ctx, s.ctx, loggedErr)
		fallback := diagnosisFailureReason(stage, loggedErr)
		diagnosisStage(ctx, mustFirstDiagnosisTaskNumber(taskID), diagnosisLogStage(stage), loggedErr, fallback, stageStartedAt)
		status, reason := diagnosisLogOutcome(ctx, loggedErr, fallback)
		_ = diagnosticlog.Emit(ctx, diagnosticlog.Event{Component: "supervisor", Event: "run_finished", TaskID: mustFirstDiagnosisTaskNumber(taskID), IntentID: intentID, Stage: diagnosisLogStage(stage), Status: status, ReasonCode: reason, DurationMS: time.Since(runStartedAt).Milliseconds()})
		if err != nil {
			log.Printf("[first-diagnosis] task %s 단계 %s 실패", taskID, stage)
		}
		// 실패·시간 초과로 끝난 실행은 run_finished와 같은 고정 사유를 오류에 싣는다. 진단 실행 상태(diagnosis
		// Snapshot.reason_code)가 이 사유를 싣는다(B1). 마감 검사(checkResults)가 원인으로 싣는 runErr도 같은 값이어야 한다:
		// 게이트웨이는 마감 오류가 Run이 돌려준 오류와 같은 값일 때만 실행 결과로 보고, 다르면 별도 마감 실패(unknown)로
		// 본다(#979 동찬 리뷰 P1). 감싼 오류는 errors.Is로 원래 오류와 같게 보인다.
		if status == "failed" || status == "timeout" {
			err = diagnosis.WithReason(err, reason)
		}
		s.mu.Lock()
		s.running = false
		s.admissionGranted = false
		s.operationCancel = nil
		s.permit = ""
		s.runErr = err
		s.runLogErr = loggedErr
		s.completed = err == nil
		s.mu.Unlock()
		s.operations.Done()
	}()
	run, cancel := firstDiagnosisRunContext(ctx)
	s.trackCancel(cancel)
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	setStage("task")
	task, err := s.task(run, taskID, false)
	if err != nil {
		return err
	}
	number := mustFirstDiagnosisTaskNumber(taskID)
	if logger := diagnosticlog.From(ctx); logger != nil {
		_ = logger.BindTask(number)
		if snapshotRef == "" {
			state := server.requestApprovals.runState(number)
			if state.RunRef != "" {
				_ = logger.BindRun(state.RunRef)
			}
		}
	}
	if snapshotRef == "" {
		state := server.requestApprovals.runState(number)
		if err := saveDiagnosisSelectedVerificationPolicy(run, s.m.pg.DB, number, state.RunRef); err != nil {
			return firstDiagnosisFailure(err)
		}
		server.requestApprovals.runStarted(number)
	}
	// 획득 전 중지도 동일한 감독자 마감 경로를 거친다.
	defer func() {
		if snapshotRef != "" || !server.requestApprovals.runFinished(number, err, stage == "audit-close" || stage == "drain") {
			return
		}
		stage, stageStartedAt = "user-stop", time.Now()
		s.mu.Lock()
		s.admissionGranted = false
		s.mu.Unlock()
		cleanup, finish := context.WithTimeout(context.WithoutCancel(run), 30*time.Second)
		defer finish()
		drainErr := s.drainTask(cleanup, server, task)
		closeErr := server.engine.e2HTTP.CloseTask(cleanup, taskID)
		s.markE2Closed()
		server.requestApprovals.finishStop(number, errors.Join(drainErr, closeErr))
		err = firstDiagnosisFailure(errors.Join(err, context.Canceled, drainErr, closeErr))
	}()
	if snapshotRef == "" && server.requestApprovals.userStopped(number) {
		return firstDiagnosisFailure(context.Canceled)
	}
	setStage("quiescence")
	if err = s.CheckTaskQuiescent(run, number); err != nil {
		return err
	}
	setStage("model")
	if err := server.bindFirstDiagnosisModel(run, task); err != nil {
		return firstDiagnosisFailure(err)
	}
	setStage("intent-binding")
	var node *db.Node
	if intentID > 0 {
		node, err = task.Store.GetNode(intentID)
		if err != nil || node == nil || node.Kind != db.KindIntent || node.State != "open" {
			return ErrFirstDiagnosisSupervisor
		}
	}
	setStage("e2-policy")
	registered := snapshotRef != ""
	if registered {
		if !safeSnapshotRef.MatchString(snapshotRef) || server.engine.controlledReads == nil || server.engine.e2HTTP != nil {
			return ErrFirstDiagnosisSupervisor
		}
		if !server.engine.beginControlledReadRegistration(taskID) {
			return ErrFirstDiagnosisSupervisor
		}
		registrationErr := server.engine.registerControlledReadMode(run, task, intentID, snapshotRef, node.State)
		server.engine.decInflight(taskID)
		if registrationErr != nil {
			return ErrFirstDiagnosisSupervisor
		}
	} else if server.engine.e2HTTP == nil || server.engine.controlledReads != nil {
		return ErrFirstDiagnosisSupervisor
	}
	s.mu.Lock()
	s.admissionGranted = true
	s.mu.Unlock()
	setStage("admission")
	queued, admissionErr := server.admitPausedTask(task)
	if admissionErr != nil || queued {
		return ErrFirstDiagnosisSupervisor
	}
	setStage("execution")
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	var timeClosing, timeStopped bool
	var drainUntil time.Time
	// unresponsiveClosing·unresponsiveStopped·unresponsiveUntil은 대상 무응답 마감의 시작·유예 끝 취소·유예 끝 시각이다.
	var unresponsiveClosing, unresponsiveStopped bool
	var unresponsiveUntil time.Time
	// modelLockLogged는 외부 모델 승인 잠김(연속 일시 오류 상한)으로 마감을 시작한 사건을 남겼는지다.
	var modelLockLogged bool
	for {
		if !registered && server.requestApprovals.userStopped(number) {
			return firstDiagnosisFailure(context.Canceled)
		}
		if run.Err() != nil {
			// 실행 문맥 취소(서버 종료 등)를 엔진 일시정지보다 먼저 본다. 감독자 종료는 실행 문맥을 끊은 뒤 경쟁 방지 일시정지를
			// 걸므로, 순서가 바뀌면 그 일시정지가 아래 엔진 일시정지 마감으로 잘못 기록된다.
			server.engine.Pause(taskID, agent.AbortPausedRaceGuard)
			return firstDiagnosisFailure(run.Err())
		}
		if !registered && server.engine.IsPaused(taskID) {
			// 운영자 일시정지는 엔진 일시정지를 거치지 않는다(control pause는 firstDiagnosisControl이 운영자 중지로 기록하고 위의
			// userStopped가 받는다, 사용자 결정 2026-11-20 분기점 1). 그러니 회차 도중 엔진 일시정지는 운영자 중지가 아니다.
			// 운영자 중지와 섞지 않고 감독 실패(engine_paused)로 끝내 정상 완료로 읽히지 않게 하고, 원인 고정 코드를 남긴다.
			// 지금 첫 진단 서버에서 회차 도중 엔진 일시정지가 생기는 경로는 없다(계약 §7.3 일시정지 원인 표·시험 고정). 방어 경로다.
			log.Printf(logT("[first-diagnosis] task %s 회차 도중 엔진 일시정지(원인=%s)로 마감"), taskID, server.engine.PauseCause(taskID))
			return firstDiagnosisCheckFailed(reasonEnginePaused, ErrFirstDiagnosisSupervisor)
		}
		if !registered && timeCloseAt.IsZero() {
			// 시간 상한을 정하지 않은 실행(CLI 단발 실행)은 엔진 기한(작업 시간 상한)을 시간 상한으로 쓴다. 계획이 비어도
			// 마감하지 않으므로(원본과 같은 끝 규칙) 엔진 기한 정리(timeout 상태 = 감독 실패)보다 먼저 같은 시간 상한 마감을
			// 켠다. 기한은 엔진이 첫 실행 때 정한다.
			if deadline := server.engine.taskDeadline(task); deadline > 0 {
				timeDrain = firstDiagnosisDeadlineDrain(task.TimeoutSeconds)
				timeCloseAt = time.Unix(deadline, 0).Add(-timeDrain)
			}
		}
		if !registered && !timeCloseAt.IsZero() {
			now := time.Now()
			if !timeClosing && !unresponsiveClosing && !now.Before(timeCloseAt) {
				// 시간 상한(계약 §3.4): 엔진의 원래 정리 순서를 켜서 새 계획·새 intent를 시작하지 않고, 실행 상한으로
				// 표시해 진행 중 작업이 끝나면 budget_limited로 마감한다. 엔진 자체 기한의 정리는 이미 켜져 있으면 하지 않는다.
				timeClosing, drainUntil = true, now.Add(timeDrain)
				server.engine.markSettling(taskID)
				task.markFirstDiagnosisBudgetLimited("time_budget_reached")
				_ = diagnosticlog.Emit(ctx, diagnosticlog.Event{Component: "supervisor", Event: "stage_started", TaskID: mustFirstDiagnosisTaskNumber(taskID), Stage: "drain", Status: "started", ReasonCode: "time_budget_reached"})
			}
			if timeClosing && !timeStopped && !now.Before(drainUntil) && server.engine.inflightCount(taskID) > 0 {
				// 유예 안에 끝나지 않은 작업은 엔진 정리 순서의 마지막 단계처럼 멈춘다. 그 intent는 exhausted(미완료)로 남는다.
				timeStopped = true
				// E②는 여기서 닫지 않는다(AbortTimeBudgetDrain): 아래 마감에서 E③ 확정 단계 뒤에 닫는다.
				server.engine.cancelExec(taskID, agent.AbortTimeBudgetDrain)
			}
		}
		if !registered && !unresponsiveClosing && !timeClosing && server.engine.e2HTTP.TargetUnresponsive(taskID) {
			// 대상 무응답(계약 §3.2, 2026-12-10 검토안): E②가 이미 새 송신을 멈췄다. 시간 상한과 같은 정리 순서로 새 계획·
			// 새 intent를 멈추고, 진행 중 작업은 유예 안에 마무리(후보 제출)하게 둔 뒤 target_unresponsive로 마감한다. 이미
			// 시간 상한 마감 중이면 그 마감(budget_limited)을 그대로 둔다. E②는 그때도 새 송신을 받지 않는다.
			grace := timeDrain
			if grace <= 0 {
				grace = FirstDiagnosisTimeBudgetDrain
			}
			unresponsiveClosing, unresponsiveUntil = true, time.Now().Add(grace)
			server.engine.markSettling(taskID)
			task.markFirstDiagnosisBudgetLimited(firstDiagnosisTargetUnresponsiveCause)
			_ = diagnosticlog.Emit(ctx, diagnosticlog.Event{Component: "supervisor", Event: "stage_started", TaskID: mustFirstDiagnosisTaskNumber(taskID), Stage: "drain", Status: "started", ReasonCode: firstDiagnosisTargetUnresponsiveCause})
		}
		if unresponsiveClosing && !unresponsiveStopped && !time.Now().Before(unresponsiveUntil) && server.engine.inflightCount(taskID) > 0 {
			// 유예 안에 끝나지 않은 작업은 시간 상한처럼 멈춘다. E②는 여기서 닫지 않고 아래 마감에서 닫는다.
			unresponsiveStopped = true
			server.engine.cancelExec(taskID, agent.AbortTargetUnresponsiveDrain)
		}
		if !registered && !modelLockLogged && !timeClosing && !unresponsiveClosing {
			if cause, _ := server.firstModelBudget.LimitCause(); cause == firstDiagnosisModelTransientLimitCause {
				// 외부 모델 승인이 연속 일시 오류 상한으로 잠겼다. 모델 예산 한도처럼 Planner·Worker는 새 작업을 시작하지 않고
				// (LimitReached), 진행 중 작업이 끝나면 아래 마감 판정이 budget_limited로 마감한다. 잠겨서 마감을 시작한 때를
				// 진단 로그에 남긴다(D 회차 2026-12-12 VAmPI: 잠김이 사건 없이 지나가 회차 중에 원인을 못 봄).
				modelLockLogged = true
				_ = diagnosticlog.Emit(ctx, diagnosticlog.Event{Component: "supervisor", Event: "stage_started", TaskID: mustFirstDiagnosisTaskNumber(taskID), Stage: "drain", Status: "started", ReasonCode: cause})
			}
		}
		intentState := ""
		if intentID > 0 {
			latest, readErr := task.Store.GetNode(intentID)
			if readErr != nil || latest == nil {
				return ErrFirstDiagnosisSupervisor
			}
			intentState = latest.State
		}
		state := task.lifecycleSnapshot()
		if (registered && (intentState == "failed" || intentState == "blocked" || intentState == "timeout")) || state.Status == "failed" || state.Status == "timeout" {
			observed := ErrFirstDiagnosisSupervisor
			if state.Status == "failed" {
				// 엔진이 작업을 실패로 표시했다(Planner 준비 거부 등). 감독자의 마감 판정 실패와 나눠 보인다.
				// 엔진이 실패로 표시하며 분류한 사유(계획 준비 실패 등)가 있으면 그 사유를, 없으면 일반 엔진 실패 사유를 쓴다(B1).
				observed = firstDiagnosisCheckFailed(task.firstDiagnosisFailure(), ErrFirstDiagnosisSupervisor)
			}
			observedRunErr = diagnosisRunObservedError(observed, state.Status, intentState)
			return ErrFirstDiagnosisSupervisor
		}
		terminal := registered && intentState == "done"
		if !registered && server.engine.inflightCount(taskID) == 0 && server.engine.ActiveLLMCalls(taskID) == 0 {
			var completionErr error
			terminal, _, completionErr = s.generalCompletion(run, server, task)
			if completionErr != nil {
				return completionErr
			}
		}
		if terminal && server.engine.inflightCount(taskID) == 0 && server.engine.ActiveLLMCalls(taskID) == 0 {
			s.mu.Lock()
			s.admissionGranted = false
			s.mu.Unlock()
			if !registered {
				// 모델 단계가 스스로 끝났다(목표 달성·시간 상한·예산 소진 등). 확정 단계 전에 모델 단계를 마감해 그 뒤로는
				// 확정 단계 요청만 E②를 지나게 한다(모델 단계 마감 뒤 모델 단계 송신 0). E② 실행 전체는 확정 단계 뒤에 닫는다.
				// 마감하며 끊은 모델 단계 호출과 로그인 대조 요청(엔진 밖)의 결과 기록까지 기다린 뒤 확정 단계를 시작한다. 시한이
				// 넘으면 남은 시도는 결과 불명으로 두고(다시 보내지 않음) 확정 단계는 그대로 돈다: 확정 근거 조회가 그 시도를
				// 아직 못 답함으로 보고 그 근거만 없는 것으로 친다(#1043).
				if settleErr := server.engine.e2HTTP.SettleModelStage(run, taskID); settleErr != nil {
					log.Printf(logT("[first-diagnosis] task %s 모델 단계 마감 대기가 시한 안에 끝나지 않음, 남은 요청은 결과 불명으로 둔다"), taskID)
				}
				if e3Confirmation.Run != nil {
					e3Handled = true
					// E③ 확정 단계(결정 §5)는 모델 활동이 모두 끝난 뒤에만 돈다. 여기서는 진행 중 작업·모델 호출이 0이고
					// 실행 허가를 닫았다. 확정 단계가 실제로 요청을 시작할 때만(begin) 엔진 정리 상태로 두어 그동안 새 계획·새
					// intent가 시작되지 않게 하고 단계를 기록한다(E②는 확정 요청에 쓰므로 아직 마감하지 않는다). 꺼진 회차는
					// begin이 불리지 않아 E③가 없을 때와 같은 흐름이다. 확정 단계 결과는 따로 기록하고 모델 단계 결과를 바꾸지 않는다.
					begin := func() {
						server.engine.markSettling(taskID)
						setStage("e3-confirmation")
					}
					if hookErr := e3Confirmation.Run(run, taskID, begin); hookErr != nil {
						log.Printf(logT("[first-diagnosis] task %s 단계 e3-confirmation 실패, 모델 단계 결과로 마감을 이어 간다"), taskID)
					}
				}
				setStage("fence")
				if err = server.engine.e2HTTP.FenceTask(taskID); err != nil {
					return firstDiagnosisFailure(err)
				}
			}
			setStage("drain")
			if err = s.drainTask(run, server, task); err != nil {
				return err
			}
			if registered {
				setStage("registered-result")
				if err = s.checkRegisteredResult(run, task, intentID); err != nil {
					return err
				}
				// 등록 경로는 intent 하나가 done이어야 마감된다.
				s.setRunResult(diagnosis.RunResult{Outcome: diagnosis.OutcomeComplete, IntentOutcomes: diagnosis.IntentOutcomes{Done: 1}})
			} else {
				ready, result, completionErr := s.generalCompletion(run, server, task)
				if completionErr != nil || !ready {
					// 정지·드레인 뒤 다시 본 마감 판정이다. 실패한 검사의 사유를 남기고, 호출자에게는 지금처럼 감독 실패다.
					reason, ok := diagnosisCheckReason(completionErr)
					if !ok {
						reason = reasonClosureNotReady
					}
					return firstDiagnosisCheckFailed(reason, ErrFirstDiagnosisSupervisor)
				}
				setStage("audit-close")
				s.markE2Closed()
				if err = server.engine.e2HTTP.CloseTask(run, taskID); err != nil {
					return firstDiagnosisFailure(err)
				}
				s.setRunResult(result)
			}
			return nil
		}
		select {
		case <-run.Done():
		case <-ticker.C:
		}
	}
}

// firstDiagnosisProgramCall은 호출이 서버가 연 호출(인증 준비 등)인지와, 그렇다면 마감해도 되는지(최종·감사 완료이고
// Worker 신뢰 결과가 붙지 않음) 본다.
func firstDiagnosisProgramCall(call e2proxy.CallResult, program map[string]bool, observed map[string]e2proxy.CallResult) (settled, isProgram bool) {
	if !program[call.CallRef] && call.Program == "" {
		return false, false
	}
	// 서버가 연 호출(인증 준비·세션 다시 받기)은 서버 등록부에 있어야 한다. E③ 확정 단계 호출은 제품 확정 단계가 E② 실행에
	// 직접 보내 등록부에 없고, Program 칸은 신뢰 경로(SendE3*)에서만 정해진다(Worker가 정하지 못함).
	known := program[call.CallRef] && call.Program.Valid() || !program[call.CallRef] && firstDiagnosisE3ProgramCall(call.Program)
	return known && call.IntentID == 0 && call.Final && call.AuditComplete && observed[call.CallRef].CallRef == "", true
}

// firstDiagnosisE3ProgramCall은 E③ 확정 단계의 프로그램 호출 종류다(신원·생성·조회·후속 검토 기능 조회).
func firstDiagnosisE3ProgramCall(kind e2proxy.ProgramCallKind) bool {
	return kind.IsE3()
}

// 일반 HTTP의 마감 판정이다. ready는 감사가 닫힌 실행 마감을 할 수 있다는 뜻이며 목표 충족이나 E③ 판정이 아니다.
// intent 결과는 실행 결과 상태 값 계약 §2로 센다. incomplete·stopped·unknown intent는 실패가 아니라 부분 완료다(C08).
// 결과 불명 송신은 그 intent만 멈추므로(C01) 결과 불명 intent도 부분 완료로 센다(계약 §6.3). 단 결과 불명 intent
// 수는 E②가 결과 불명 송신을 기록한 intent 수와 같아야 한다.
// 실행 상한(Planner 라운드·도구 호출·승인 모델 예산)에 닿았으면 실행 중 intent가 끝나는 대로 마감하고, 시작하지
// 못한 intent는 incomplete로 센다(closing_reason budget_limited).
func (s *FirstDiagnosisSupervisor) generalCompletion(ctx context.Context, server *Server, task *Task) (bool, diagnosis.RunResult, error) {
	var none diagnosis.RunResult
	// 어느 검사가 마감을 막았는지 사유 코드로 싣는다(진단 로그). 호출자에게는 지금처럼 감독 실패·결과 실패다.
	fail := func(reason string) (bool, diagnosis.RunResult, error) {
		return false, none, firstDiagnosisCheckFailed(reason, ErrFirstDiagnosisSupervisor)
	}
	failOutcome := func(reason string) (bool, diagnosis.RunResult, error) {
		return false, none, firstDiagnosisCheckFailed(reason, ErrFirstDiagnosisOutcome)
	}
	if flow := server.engine.e2HTTP.options.Workflow; flow != nil && flow.Failed() {
		return failOutcome(reasonClosureWorkflowFailed)
	}
	counts, err := firstDiagnosisIntentOutcomes(ctx, s.m.pg.DB, task.ExpID)
	outcomes := counts.outcomes
	if err != nil {
		return fail(reasonClosureIntentReadFailed)
	}
	budgetLimited := firstDiagnosisBudgetLimited(task, server.firstModelBudget)
	closingReason := ""
	if budgetLimited {
		cause := firstDiagnosisBudgetCause(task, server.firstModelBudget)
		closingReason = firstDiagnosisClosingReason(cause)
		s.mu.Lock()
		s.budgetCause = cause
		s.mu.Unlock()
	}
	// 실행 상한(예산·시간)이나 목표 달성일 때만, 실행 중 intent가 끝나는 대로 마감한다. 계획이 비어도 마감하지 않는다(원본과
	// 같은 끝 규칙). 마감 사유 budget_limited는 실행 상한일 때만 붙는다.
	outcomes, closing := firstDiagnosisClosingOutcomes(counts, budgetLimited, task)
	if !closing {
		return false, none, nil
	}
	// 탐색 원장이 예산을 실제 소진하고 진단 권위를 획득하지 않은 종료만 별도로 마감한다.
	// DeepRuns/receipt/Execution을 합성하지 않으며 기존 진단의 E②·감사 검증은 아래 그대로 둔다.
	if result, ok := server.engine.e2HTTP.explorationBudgetOutcome(task, server.firstModelBudget, outcomes); ok {
		return true, result, nil
	}
	settled := outcomes.Total()
	// programCallsOnly는 이 실행의 E② 호출이 모두 서버가 연 프로그램 호출(인증 준비 등)이고 하나도 빠짐없이 등록됐는지 본다.
	// 진단 Worker가 돌지 않은 마감(intent 0, 범위 선택 전 시간 상한)은 대조할 Worker 결과가 없으므로 이것만 확인한다.
	programCallsOnly := func() (bool, string) {
		execution, ok := server.engine.e2HTTP.Execution(task.ID)
		if !ok || execution == nil {
			return true, ""
		}
		program := server.engine.e2HTTP.ProgramCalls(task.ID)
		calls := execution.Calls()
		if len(calls) > 0 {
			if results := server.engine.e2HTTP.Results(task.ID); results == nil || len(results) != 0 {
				return false, reasonClosureResultsUnavailable
			}
		}
		registered := 0
		for _, call := range calls {
			if settled, isProgram := firstDiagnosisProgramCall(call, program, nil); !settled || !isProgram {
				return false, reasonClosureCallsWithoutIntents
			}
			if program[call.CallRef] {
				registered++
			}
		}
		if len(program) != registered {
			return false, reasonClosureCallCountMismatch
		}
		return true, ""
	}
	if flow := server.engine.e2HTTP.options.Workflow; flow != nil {
		if firstDiagnosisSelectionWaitClosure(server.engine.e2HTTP.planningStoppedByTimeBudget(task.ID), flow.DeepReady(), flow.NoDeepRuns(), outcomes) {
			// 범위 선택(흐름 진단 단계)을 기다리다 시간 상한 마감으로 계획 준비가 멈췄고, 진단 Worker가 한 번도 돌지 않았다. 계획이
			// 범위 선택 전에 만든 intent는 실행되지 않아 미완료로 남는다. 실패가 아니라 실행 상한 마감이다(#830 시간 상한, #964,
			// 2026-11-26 NodeGoat 회차 2 발견 5). 탐색 결과는 흐름에 그대로 남는다.
			if ok, reason := programCallsOnly(); !ok {
				return fail(reason)
			}
			return true, diagnosis.RunResult{Outcome: outcomes.Outcome(), IntentOutcomes: outcomes, ClosingReason: closingReason}, nil
		}
		if firstDiagnosisWorkflowNotReady(flow.DeepReady(), flow.NoDeepRuns(), settled, server.engine.e2HTTP.lastPlanSucceeded(task.ID)) {
			return failOutcome(reasonClosureWorkflowNotReady)
		}
	}
	if settled == 0 {
		// 실행이 상한·목표 달성으로 끝날 때까지 intent가 하나도 없었다. 실패가 아니라 no_intents로 마감한다(C11 결정 2).
		// 작업이 없으므로 대조할 E② 호출도 없어야 한다.
		if ok, reason := programCallsOnly(); !ok {
			return fail(reason)
		}
		result := diagnosis.RunResult{Outcome: diagnosis.OutcomeNoIntents, ClosingReason: closingReason}
		return true, result, nil
	}
	execution, ok := server.engine.e2HTTP.Execution(task.ID)
	if !ok || execution == nil {
		return fail(reasonClosureExecutionMissing)
	}
	calls := execution.Calls()
	// 끝낸(done)·정책 제한 intent가 있으면 실제 E② 호출이 있어야 한다. 모두 불완전·중지면 호출이 없을 수 있다.
	if len(calls) == 0 && outcomes.Done+outcomes.PolicyLimited > 0 {
		return fail(reasonClosureCallsMissing)
	}
	results := server.engine.e2HTTP.Results(task.ID)
	// 신뢰 결과가 같은 호출의 E② 기록과 맞지 않았던 intent다(C09). 그 호출에는 저장된 신뢰 결과가 없다.
	untrusted := server.engine.e2HTTP.UntrustedIntents(task.ID)
	if results == nil && len(calls) != 0 {
		return fail(reasonClosureResultsUnavailable)
	}
	observed := make(map[string]e2proxy.CallResult, len(results))
	limited := make(map[int64]map[string]bool)
	// 시도 단위 기록으로 받은 멈춘 명령 중 대상에 전달됐는데 응답을 끝까지 받지 못한 시도가 있는 호출이다. 그 intent는 결과 불명이어야
	// 한다(아래 호출 대조). 시도 기록은 기존 분류 검사가 받지 않은 결과가 있을 때만 읽는다.
	attemptUnknown := make(map[string]bool)
	var attempts map[string][]e2proxy.Receipt
	for _, result := range results {
		if !result.Final || !result.Call.Final || !result.Call.AuditComplete || !result.ProcessDrained || !result.ProxyDrained {
			return fail(reasonClosureResultNotClosed)
		}
		accepted := firstDiagnosisClosedToolOutcome(result)
		unknownByAttempt := false
		if !accepted {
			if attempts == nil {
				attempts = firstDiagnosisCallAttempts(execution)
			}
			accepted, unknownByAttempt = firstDiagnosisStoppedToolOutcome(result, attempts[result.Call.CallRef])
		}
		switch {
		case !accepted:
			return fail(reasonClosureToolOutcomeInvalid)
		case result.Execution.Scope.TaskRef != task.ID || observed[result.Call.CallRef].CallRef != "":
			return fail(reasonClosureResultMismatch)
		}
		observed[result.Call.CallRef] = result.Call
		if unknownByAttempt {
			// 결과 불명 근거다. 거부 수가 있어도 정책 제한 근거로 쓰지 않는다(그 intent는 정책 제한으로 마감하지 않는다).
			attemptUnknown[result.Call.CallRef] = true
			continue
		}
		if result.Call.Counts.Denied > 0 || result.Call.Counts.Unsupported > 0 {
			if limited[result.Call.IntentID] == nil {
				limited[result.Call.IntentID] = make(map[string]bool)
			}
			reason := "e2_http_policy_limited"
			if result.Call.Counts.Denied == 0 {
				reason = "e2_http_unsupported"
			}
			limited[result.Call.IntentID][reason] = true
		}
	}
	// 결과 불명 송신을 E②가 기록한 intent와 신뢰 결과 대조가 깨진 intent(미송신 영수증을 확인하지 못한 intent 포함, D-101)다.
	// 그 intent는 결과 불명으로 끝나야 하고(다시 보내지 않음, C01·C09), 결과 불명 intent는 모두 여기 있어야 한다.
	unknownIntents := make(map[int64]bool)
	for id := range untrusted {
		intent, err := task.Store.GetNode(id)
		if err != nil || intent == nil || intent.Kind != db.KindIntent || firstDiagnosisIntentOutcome(intent.State, intent.BlockedReason) != intentOutcomeUnknown || intent.BlockedReason != "e2_http_result_unknown" {
			return fail(reasonClosureUntrustedIntentMismatch)
		}
		unknownIntents[id] = true
	}
	// 서버가 연 호출(인증 준비 등)은 Worker Bash 결과가 없다. E② 기록이 최종·감사 완료인지만 보고 intent 결과 대조에서
	// 뺀다(C14: 시험 계정을 결속한 실행이 마감 대조에서 늘 실패하던 것, 11/13 S07 실제 회차).
	program := server.engine.e2HTTP.ProgramCalls(task.ID)
	programCalls, registeredCalls := 0, 0
	missing := 0
	for _, call := range calls {
		if settled, isProgram := firstDiagnosisProgramCall(call, program, observed); isProgram {
			if !settled {
				return fail(reasonClosureProgramCallOpen)
			}
			programCalls++
			if program[call.CallRef] {
				registeredCalls++
			}
			continue
		}
		result, ok := observed[call.CallRef]
		if !call.Final || !call.AuditComplete || ok && !e2proxy.EqualCallResults(result, call) || !ok && !untrusted[call.IntentID] {
			return fail(reasonClosureCallMismatch)
		}
		if !ok {
			// 대조가 깨진 호출이다. 그 intent는 위에서 결과 불명인지 확인했다. E② 실행 기록은 위처럼 최종·감사 완료여야 한다.
			missing++
			continue
		}
		intent, err := task.Store.GetNode(call.IntentID)
		if err != nil || intent == nil || intent.Kind != db.KindIntent {
			return fail(reasonClosureIntentReadFailed)
		}
		outcome := firstDiagnosisIntentOutcome(intent.State, intent.BlockedReason)
		if call.Counts.Unknown != 0 || attemptUnknown[call.CallRef] {
			if outcome != intentOutcomeUnknown || intent.BlockedReason != "e2_http_result_unknown" {
				return fail(reasonClosureUnknownIntentMismatch)
			}
			unknownIntents[intent.ID] = true
			continue
		}
		switch outcome {
		case intentOutcomeDone, intentOutcomeIncomplete, intentOutcomeStopped, intentOutcomeGoalMet:
		case intentOutcomePolicyLimited:
			// 정책 제한 사유는 E②가 실제로 거부·미지원한 호출로 뒷받침돼야 한다.
			if !limited[intent.ID][intent.BlockedReason] {
				return fail(reasonClosurePolicyLimitedUnmatched)
			}
		case intentOutcomeUnknown:
			// 결과 불명 송신·대조 실패 앞의 호출이다. 결과 불명 근거는 아래에서 intent 단위로 대조한다. 모르는 그래프 상태는 받지 않는다.
			if intent.BlockedReason != "e2_http_result_unknown" {
				return fail(reasonClosureUnknownIntentMismatch)
			}
		default:
			return fail(reasonClosureIntentStateInvalid)
		}
	}
	// 저장된 신뢰 결과는 모두 서로 다른 실제 호출이어야 한다.
	if len(program) != registeredCalls || len(results)+missing+programCalls != len(calls) {
		return fail(reasonClosureCallCountMismatch)
	}
	// 결과 불명 intent 수가 E② 근거로 확인한 수와 같아야 한다. 근거는 결과 불명 송신 수와, 멈춘 명령의 시도 단위 기록에서
	// 대상에 전달됐는데 응답을 끝까지 받지 못한 시도다. 근거 없이 결과 불명으로 표시된 intent(모르는 그래프 상태 포함)는 마감하지 않는다.
	if int64(len(unknownIntents)) != outcomes.Unknown {
		return fail(reasonClosureUnknownIntentMismatch)
	}
	// 정책 제한으로 표시된 intent 수가 E② 근거로 확인한 수와 같아야 한다.
	var matched int64
	for intentID := range limited {
		intent, readErr := task.Store.GetNode(intentID)
		if readErr != nil {
			return fail(reasonClosureIntentReadFailed)
		}
		if intent != nil && firstDiagnosisIntentOutcome(intent.State, intent.BlockedReason) == intentOutcomePolicyLimited && limited[intentID][intent.BlockedReason] {
			matched++
		}
	}
	if matched != outcomes.PolicyLimited {
		return fail(reasonClosurePolicyLimitedUnmatched)
	}
	result := diagnosis.RunResult{Outcome: outcomes.Outcome(), IntentOutcomes: outcomes, ClosingReason: closingReason}
	return true, result, nil
}

// 감사가 닫힌 호출 결과가 마감할 수 있는 분류인지 본다. 정책 제한은 진단 범위의 제한이고, 결과 불명 송신·연결 실패는
// 그 호출과 intent의 결과다(C01·C02). 미완료·알 수 없는 분류는 마감 실패다.
// 실행 전체 누계(Execution.Counts)의 결과 불명은 다른 intent의 것이라 보지 않는다(C03). 이 intent의 앞선 호출에
// 결과 불명이 있었다면 그 intent는 더 보내지 않으므로(C01) 이 호출도 결과 불명이어야 한다.
// 여기서 받지 않는 멈춘 명령·닫힘 사유는 firstDiagnosisStoppedToolOutcome이 시도 단위 기록으로 다시 본다.
func firstDiagnosisClosedToolOutcome(result e2runner.TrustedResult) bool {
	c := result.Call.Counts
	if result.Call.Program != "" || !result.Execution.AuditComplete {
		return false
	}
	if result.Classification == "result_unknown" {
		// 최종 호출의 결과 불명 분류는 결과 불명 송신 수로만 생긴다. 사유는 마지막 요청의 것이다.
		switch result.Call.Reason {
		case e2proxy.Complete, e2proxy.Withheld, e2proxy.PolicyDenied, e2proxy.Unsupported, e2proxy.Unknown, e2proxy.TransportFailed, e2proxy.BudgetExhausted, e2proxy.AttemptLimit, e2proxy.TargetUnresponsive:
			return c.Unknown > 0
		}
		return false
	}
	if c.Unknown != 0 || result.Execution.IntentCounts.Unknown != 0 {
		return false
	}
	if result.Classification == "terminated" {
		// 호스트가 명령을 멈췄다(Planner의 kill_work 등). bash가 끝나기 전에 끊겼지만 프로세스·프록시 드레인과 감사는
		// 위·호출자가 확인한다. 결과 불명 송신은 없으므로 그 intent의 미완료다(C27).
		switch result.Call.Reason {
		case e2proxy.Complete, e2proxy.Withheld, e2proxy.PolicyDenied, e2proxy.Unsupported, e2proxy.TransportFailed, e2proxy.BudgetExhausted, e2proxy.AttemptLimit, e2proxy.TargetUnresponsive:
			return !result.ProcessBashExited
		}
		return false
	}
	if result.Classification == "transient_failure" && result.Termination == e2runner.TerminationTimeout {
		// 명령 시간 상한에 닿아 호스트가 멈춘 명령이다(계약 열린 항목 2). 결과 불명 송신은 위에서 걸렀고 프로세스·프록시
		// 드레인과 감사는 위·호출자가 확인하므로 그 intent의 미완료다. 프록시 장애(proxy_unavailable)는 집행 장애라
		// 그대로 마감 실패다.
		switch result.Call.Reason {
		case e2proxy.Complete, e2proxy.Withheld, e2proxy.PolicyDenied, e2proxy.Unsupported, e2proxy.TransportFailed, e2proxy.BudgetExhausted, e2proxy.AttemptLimit, e2proxy.TargetUnresponsive:
			return true
		}
		return false
	}
	// 아래 분류는 bash가 끝까지 실행돼 종료 코드가 있는 명령에만 붙는다. 예외: 정책 거부·미지원 뒤 명령 시간 상한에 닿은
	// 명령은 실행기가 거부·미지원 분류를 먼저 붙인다(종료 원인 timeout). 그 분류는 종료 코드가 아니라 E② 수로 정해지므로
	// 아래에서 같은 수 대조로 받는다(#578 이동찬 리뷰).
	if !result.ProcessBashExited && !(result.Termination == e2runner.TerminationTimeout && (result.Classification == "policy_not_executed" || result.Classification == "unsupported")) {
		return false
	}
	if result.Classification == "transient_failure" {
		// 대상 연결을 맺지 못한 송신 실패만 받는다. 송신 실패 수가 없는 transient_failure(프록시 장애·명령 시간 초과)는
		// 신뢰 결과에서 원인을 나눌 수 없어 마감 실패로 둔다.
		switch result.Call.Reason {
		case e2proxy.Complete, e2proxy.Withheld, e2proxy.PolicyDenied, e2proxy.Unsupported, e2proxy.TransportFailed, e2proxy.BudgetExhausted, e2proxy.AttemptLimit, e2proxy.TargetUnresponsive:
			return c.Transient > 0
		}
		return false
	}
	// 예산 소진·송신 시도 상한·대상 무응답 멈춤은 그 요청을 보내지 않은 거부다(C01 뒤 실행을 멈추지 않음). 마지막 요청의
	// 사유가 이것이면 거부 수가 있어야 하고, 아래 정책 제한 분류로만 받는다.
	requestLimit := result.Call.Reason == e2proxy.BudgetExhausted || result.Call.Reason == e2proxy.AttemptLimit || result.Call.Reason == e2proxy.TargetUnresponsive
	// 보류(withheld)는 대상이 답한 응답이고 표현만 주지 않은 것이라 완료와 같이 본다(C16).
	answered := result.Call.Reason == e2proxy.Complete || result.Call.Reason == e2proxy.Withheld
	if requestLimit && c.Denied == 0 || !requestLimit && !answered && result.Call.Reason != e2proxy.PolicyDenied && result.Call.Reason != e2proxy.Unsupported {
		return false
	}
	switch result.Classification {
	case "completed":
		return result.ExitCode == 0 && c.Denied == 0 && c.Unsupported == 0 && answered
	case "tool_failure":
		// 실행기는 종료 코드를 거부·미지원보다 먼저 본다(e2runner). 그래서 거부된 요청이 섞인 명령도 종료 코드가 0이
		// 아니면 tool_failure다(curl --fail로 거부 응답을 받음, 파이프 뒤 파서가 거부 본문에서 실패 등). 거부·미지원은
		// 그 호출의 정책 제한 근거이고 명령 실패는 도구 결과라 둘 다 마감할 수 있다(전에는 이 호출 하나로 실행 전체가 마감
		// 실패였다). 마지막 요청의 사유가 거부·미지원이면 그 수가 있어야 한다. 예산 소진·시도 상한은 위에서 거부 수를 확인했다.
		return result.ExitCode != 0 && (answered || requestLimit || result.Call.Reason == e2proxy.PolicyDenied && c.Denied > 0 || result.Call.Reason == e2proxy.Unsupported && c.Unsupported > 0)
	case "policy_not_executed":
		return c.Denied > 0 && c.ForwardAttempted == 0
	case "partial_policy_denial":
		return c.Denied > 0 && c.ForwardAttempted > 0
	case "unsupported":
		return c.Denied == 0 && c.Unsupported > 0 && c.ForwardAttempted == 0
	case "partial_unsupported":
		return c.Denied == 0 && c.Unsupported > 0 && c.ForwardAttempted > 0
	default:
		return false
	}
}

func (s *FirstDiagnosisSupervisor) drainTask(ctx context.Context, server *Server, task *Task) error {
	server.engine.Pause(task.ID, agent.AbortPausedRaceGuard)
	server.cancelTaskChat(task.ID, agent.AbortPausedRaceGuard)
	server.engine.runtimeMu.Lock()
	rt := server.engine.runtimes[task.ID]
	if rt != nil {
		rt.cancel()
	}
	server.engine.runtimeMu.Unlock()
	if rt != nil {
		done := make(chan struct{})
		go func() { rt.wg.Wait(); close(done) }()
		select {
		case <-ctx.Done():
			return firstDiagnosisFailure(ctx.Err())
		case <-done:
		}
	}
	if _, err := s.m.pg.ExecContext(ctx, "UPDATE tasks SET paused=true,queued=false WHERE id=$1 AND deleted_at IS NULL", task.ID); err != nil {
		return ErrFirstDiagnosisSupervisor
	}
	task.updateLifecycle(func(state *taskLifecycleState) { state.Paused = true; state.Queued = false })
	return s.CheckTaskQuiescent(ctx, mustFirstDiagnosisTaskNumber(task.ID))
}

// 저장 완료는 취약점 confirmed와 별개다. nonconfirmed에는 finding을 합성하지 않는다.
func (s *FirstDiagnosisSupervisor) checkRegisteredResult(ctx context.Context, task *Task, intentID int64) error {
	var total, consistent int
	err := s.m.pg.QueryRowContext(ctx, `SELECT count(*),count(*) FILTER (WHERE
   (v.oracle_value='confirmed' AND l.id IS NOT NULL AND f.id IS NOT NULL AND f.evidence_version=l.evidence_version)
   OR (v.oracle_value IN ('suspected','undecidable','allowed') AND l.id IS NULL AND f.id IS NULL))
 FROM evidence_revision_initials r
 JOIN e3_evidence_manifests m ON m.task_id=r.task_id AND m.execution_ref=r.execution_ref AND m.evidence_revision=r.revision
 JOIN e3_verdict_issuances i ON i.manifest_id=m.id AND i.task_id=r.task_id AND i.exploration_id=r.exploration_id AND i.intent_id=r.intent_id AND i.mode_version=r.mode_version AND i.execution_ref=r.execution_ref AND i.eval_run_id IS NULL AND i.source_kind='eval'
 JOIN e3_oracle_verdicts v ON v.id=i.verdict_id
 LEFT JOIN e3_verdict_links l ON l.issuance_id=i.id AND l.task_id=i.task_id AND l.purpose='initial'
 LEFT JOIN findings f ON f.id=l.finding_id AND f.task_id=l.task_id
 WHERE r.task_id=$1 AND r.exploration_id=$2 AND r.intent_id=$3`, task.ID, task.ExpID, intentID).Scan(&total, &consistent)
	if err != nil || total != 1 || consistent != 1 {
		return ErrFirstDiagnosisSupervisor
	}
	return nil
}

func (s *FirstDiagnosisSupervisor) Shutdown() ControlledReadAssemblyShutdown {
	return ControlledReadAssemblyShutdown{BlockAdmission: s.blockAdmission, CancelAndDrain: s.cancelAndDrain, CheckResults: s.checkResults}
}

func (s *FirstDiagnosisSupervisor) blockAdmission(ctx context.Context, server *Server) error {
	if s == nil || ctx == nil || ctx.Err() != nil {
		return ErrFirstDiagnosisSupervisor
	}
	s.mu.Lock()
	if server == nil || s.server != server {
		s.mu.Unlock()
		return ErrFirstDiagnosisSupervisor
	}
	s.closing = true
	cancel := s.operationCancel
	server.firstDiagnosisAdmissionStopped.Store(true)
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if server.engine.e2HTTP != nil {
		if err := server.engine.e2HTTP.Fence(); err != nil {
			return ErrFirstDiagnosisSupervisor
		}
	}
	task, err := s.owned()
	if err != nil {
		return err
	}
	server.engine.deleteMu.Lock()
	if task != nil {
		server.engine.deleting.Store(task.ID, true)
	}
	server.engine.deleteMu.Unlock()
	return nil
}

func (s *FirstDiagnosisSupervisor) cancelAndDrain(ctx context.Context, server *Server) error {
	if s == nil || ctx == nil || ctx.Err() != nil {
		return ErrFirstDiagnosisSupervisor
	}
	s.mu.Lock()
	if server == nil || s.server != server || !s.closing {
		s.mu.Unlock()
		return ErrFirstDiagnosisSupervisor
	}
	if s.joinDone == nil {
		s.joinDone = make(chan struct{})
		done := s.joinDone
		taskID := s.ownedTask
		if taskID != "" {
			server.engine.Pause(taskID, agent.AbortPausedRaceGuard)
			server.cancelTaskChat(taskID, agent.AbortPausedRaceGuard)
		}
		server.engine.runtimeMu.Lock()
		runtimes := make([]*taskRuntime, 0, 1)
		if rt := server.engine.runtimes[taskID]; rt != nil {
			rt.cancel()
			runtimes = append(runtimes, rt)
		}
		server.engine.runtimeMu.Unlock()
		go func() {
			s.operations.Wait()
			for _, rt := range runtimes {
				rt.wg.Wait()
			}
			close(done)
		}()
	}
	done := s.joinDone
	s.mu.Unlock()
	select {
	case <-ctx.Done():
		return firstDiagnosisFailure(ctx.Err())
	case <-done:
	}
	task, err := s.owned()
	if err != nil {
		return err
	}
	if task != nil {
		if err := s.drainTask(ctx, server, task); err != nil {
			return err
		}
		if server.engine.e2HTTP != nil {
			if err := s.closeE2AfterRun(ctx, server, task.ID); err != nil {
				return firstDiagnosisFailure(err)
			}
		}
	}
	return nil
}

func (s *FirstDiagnosisSupervisor) markE2Closed() {
	s.mu.Lock()
	s.e2Closed = true
	s.mu.Unlock()
}

// closeE2AfterRun은 게이트웨이 마감이 E② 실행을 닫는다. 회차 실행이 이미 닫으며 기록했으면 다시 기록하지 않는다(CloseTask는
// 그대로 부른다). 아니면 audit_close 단계를 남긴다: 제품 화면 중지·대상 승인 만료는 실행 문맥이 끊겨 회차가 E②를 닫지 않고
// 끝나므로, 전에는 E② 감사 마감이 여기서 기록 없이 일어났다(12/4 NodeGoat 대상 승인 만료 회차, D2). 회차를 시작하지 않은
// 감독자는 남기지 않는다.
func (s *FirstDiagnosisSupervisor) closeE2AfterRun(ctx context.Context, server *Server, taskID string) error {
	s.mu.Lock()
	record := s.runStarted && !s.e2Closed
	s.e2Closed = true
	s.mu.Unlock()
	if !record {
		return server.engine.e2HTTP.CloseTask(ctx, taskID)
	}
	logCtx := diagnosisLogContext(ctx, s.ctx)
	number := mustFirstDiagnosisTaskNumber(taskID)
	started := time.Now()
	_ = diagnosticlog.Emit(logCtx, diagnosticlog.Event{Component: "supervisor", Event: "stage_started", TaskID: number, Stage: "audit_close", Status: "started"})
	err := server.engine.e2HTTP.CloseTask(ctx, taskID)
	diagnosisStage(logCtx, number, "audit_close", err, diagnosisLogStageReason("audit-close"), started)
	return err
}

func (s *FirstDiagnosisSupervisor) checkResults(ctx context.Context, server *Server) error {
	if s == nil || ctx == nil || ctx.Err() != nil {
		return ErrFirstDiagnosisSupervisor
	}
	s.mu.Lock()
	if server == nil || s.server != server || !s.closing || s.running || s.preparing {
		s.mu.Unlock()
		return ErrFirstDiagnosisSupervisor
	}
	started, completed, runErr, registered, taskID, intentID := s.runStarted, s.completed, s.runErr, s.registered, s.runTask, s.runIntent
	s.mu.Unlock()
	task, err := s.owned()
	if err != nil {
		return err
	}
	if task != nil {
		if err := s.CheckTaskQuiescent(ctx, mustFirstDiagnosisTaskNumber(task.ID)); err != nil {
			return err
		}
	}
	if started && (!completed || runErr != nil) {
		if task != nil {
			s.recordStopped(ctx, task)
		}
		return firstDiagnosisOutcomeFailure{cause: runErr}
	}
	if started && registered {
		task, err := s.task(ctx, taskID, false)
		if err != nil {
			return err
		}
		if err := s.checkRegisteredResult(ctx, task, intentID); err != nil {
			return firstDiagnosisOutcomeFailure{cause: err}
		}
	}
	return nil
}

// firstDiagnosisPlanningContext는 준비 Planner 문맥이다. 준비 서버에는 E② 실행 Runtime이 없어 준비 설정의 Plan당 상한과
// 검색 설정(루프 복원 결정안 §2-1)을 싣는다. 실행 계획은 Runtime.PreparePlanning이 싣는다.
func (s *Server) firstDiagnosisPlanningContext(ctx context.Context) context.Context {
	return agent.WithE2HTTPWebSearch(agent.WithE2HTTPPlannerLimits(agent.WithE2HTTPPlanning(ctx), s.firstPlannerLimits), s.firstWebSearch)
}

// firstDiagnosisRunContext는 감독자 Run 하나의 문맥이다(뒷받침 기한 FirstDiagnosisRunTimeout).
func firstDiagnosisRunContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, FirstDiagnosisRunTimeout)
}

// firstDiagnosisWorkflowNotReady는 흐름 모드 실행을 마감할 수 없는지 본다. 진단 Worker가 모두 끝났으면(deepReady) 마감한다.
// 진단 Worker가 한 번도 없었던 실행은 의도가 하나도 없고(settled 0) 마지막 계획이 오류 없이 끝났을 때만 마감해서
// 아래의 no_intents 정상 마감으로 간다(2026-11-22 사용자 결정). 계획 호출이 실패해 의도가 없는 경우는 지금처럼 실패다:
// 모델 고장을 '시도한 계획 없음'으로 숨기지 않는다.
// firstDiagnosisSelectionWaitClosure는 흐름 모드 회차가 범위 선택 전에 시간 상한 마감으로 끝났는지다: 계획 준비가 시간
// 상한으로 멈췄고(stoppedByTimeBudget), 진단 단계가 열리지 않아 진단 Worker가 한 번도 돌지 않았고, 끝낸·정책 제한 intent가
// 없다. 이때 남은 intent(계획이 범위 선택 전에 만든 것)는 실행되지 않은 미완료다.
func firstDiagnosisSelectionWaitClosure(stoppedByTimeBudget, deepReady, noDeepRuns bool, outcomes diagnosis.IntentOutcomes) bool {
	return stoppedByTimeBudget && !deepReady && noDeepRuns && outcomes.Done+outcomes.PolicyLimited == 0
}

func firstDiagnosisWorkflowNotReady(deepReady, noDeepRuns bool, settled int64, lastPlanSucceeded bool) bool {
	if deepReady {
		return false
	}
	return !(noDeepRuns && settled == 0 && lastPlanSucceeded)
}
