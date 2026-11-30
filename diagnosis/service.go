package diagnosis

import (
	"context"
	"errors"
	"sync"
	"time"
)

// Runner는 보호된 준비와 권위 검사를 끝낸 실행 한 개만 담는다.
type Closure struct {
	DrainComplete bool
	ResultReady   bool
	// Result는 실행이 정상 마감됐을 때의 결과다. 없거나 계약에 맞지 않으면 완료로 보이지 않는다.
	Result *RunResult
	// AccountAuth는 시험 계정별 인증 준비 결과다(계정을 결속하지 않은 실행은 nil). 형식이 틀리면 싣지 않는다.
	AccountAuth map[string]string
}

type Runner interface {
	Run(context.Context) error
	Close(context.Context) (Closure, error)
}
type Service struct {
	mu             sync.Mutex
	ctx            context.Context
	runner         Runner
	snapshot       Snapshot
	startKey       string
	cancel         context.CancelCauseFunc
	done           chan struct{}
	closed         bool
	closeOnce      sync.Once
	closeState     Closure
	closeErr       error
	cleanupTimeout time.Duration
}

// NewPrepared는 운영자가 기존 CLI 검사를 통과한 실행에만 사용한다.
// 입력 참조는 URL·파일 경로·모델 키나 실행 권위를 생성하지 않는다.
func NewPrepared(ctx context.Context, task, preparation string, runner Runner, cleanupTimeout time.Duration) (*Service, error) {
	if ctx == nil || ctx.Err() != nil || runner == nil || !validTask(task) || !reference.MatchString(preparation) || cleanupTimeout <= 0 {
		return nil, ErrProtocol
	}
	return &Service{ctx: ctx, runner: runner, cleanupTimeout: cleanupTimeout, snapshot: Snapshot{TaskID: task, PreparationRef: preparation, State: Prepared}}, nil
}
func (s *Service) Call(ctx context.Context, r Request) (Response, error) {
	if ctx == nil || ctx.Err() != nil {
		return Response{}, ErrUnavailable
	}
	if !validRequest(r) {
		return errorResponse(r, "invalid_request"), nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil {
		return Response{}, ErrUnavailable
	}
	if r.TaskID != s.snapshot.TaskID || r.PreparationRef != s.snapshot.PreparationRef {
		return errorResponse(r, "binding_mismatch"), nil
	}
	if s.ctx.Err() != nil || s.closed {
		return errorResponse(r, "service_closed"), nil
	}
	switch r.Command {
	case Start:
		if s.startKey != "" {
			if s.startKey != r.IdempotencyKey {
				return errorResponse(r, "already_started"), nil
			}
			break
		}
		if s.snapshot.State != Prepared {
			return errorResponse(r, "not_prepared"), nil
		}
		s.startKey = r.IdempotencyKey
		s.snapshot.Started, s.snapshot.State = true, Running
		runCtx, cancel := context.WithCancelCause(s.ctx)
		s.cancel, s.done = cancel, make(chan struct{})
		go s.execute(runCtx)
	case Stop:
		if s.snapshot.State == Prepared {
			return errorResponse(r, "not_started"), nil
		}
		if s.snapshot.State == Running {
			s.snapshot.State = Stopping
			s.cancel(context.Canceled)
		}
	case Result:
		if !s.snapshot.ResultReady {
			return errorResponse(r, "result_not_ready"), nil
		}
	}
	snapshot := s.snapshot
	return Response{Version: Version, RequestID: r.RequestID, Snapshot: &snapshot}, nil
}
func (s *Service) closeResources() (Closure, error) {
	s.closeOnce.Do(func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(s.ctx), s.cleanupTimeout)
		defer cancel()
		s.closeState, s.closeErr = s.runner.Close(cleanup)
	})
	return s.closeState, s.closeErr
}
func (s *Service) execute(ctx context.Context) {
	err := s.runner.Run(ctx)
	closure, closeErr := s.closeResources()
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case closeErr != nil || !closure.DrainComplete || !closure.ResultReady:
		s.snapshot.State = Unknown
		s.snapshot.ReasonCode = ReasonClosureUnconfirmed
	case s.snapshot.State == Stopping || errors.Is(err, context.Canceled):
		s.snapshot.State = Cancelled
		// 중지된 실행은 마감 때 읽은 intent 결과 개수만 싣는다(끝난 것·끊긴 것). 못 읽었으면 개수 없이 중지다.
		// 정상 마감 결과와 중지가 겹치면(중지 요청 직후 완료) outcome은 버리고 개수만 남긴다.
		if closure.Result != nil {
			if stopped := (RunResult{IntentOutcomes: closure.Result.IntentOutcomes}); stopped.StoppedValid() {
				s.snapshot.Result = &stopped
			}
		}
	case err != nil:
		s.snapshot.State = Failed
		// 실행이 분류한 실패 사유(진단 로그 run_finished와 같은 값)를 상태까지 싣는다. 없으면 사유 없이 실패다.
		s.snapshot.ReasonCode = ReasonOf(err)
	case closure.Result == nil || !closure.Result.Valid():
		// 마감은 확인됐지만 실행 결과를 모르면 완료라고 하지 않는다(절대 규칙 5).
		s.snapshot.State = Unknown
		s.snapshot.ReasonCode = ReasonResultUnconfirmed
	default:
		s.snapshot.State = Completed
		result := *closure.Result
		s.snapshot.Result = &result
	}
	// 계정별 인증 결과는 실행 결과와 따로 싣는다. 실패한 실행에도 싣는다(어느 계정으로 돌았는지). 상태를 정하지 않는다.
	if AccountAuthState(s.snapshot.State) {
		s.snapshot.AccountAuth = CloneAccountAuth(closure.AccountAuth)
	}
	// 실행 종료는 취약점 없음과 다르다. Close에는 기존 감사·저장 마감이 포함된다.
	s.snapshot.DrainComplete = closure.DrainComplete
	s.snapshot.ResultReady = closure.ResultReady
	close(s.done)
}

// Shutdown은 통신 종료도 신규 실행 차단·취소·마감으로 다룬다.
// shutdownCause는 종료가 실행 문맥을 끊을 때 실을 원인이다. 상위 문맥이 이미 끝났으면(상위가 원인과 함께 끊겨 이 종료가 불렸으면)
// 그 원인이다. 상위 문맥은 Done을 먼저 닫고 자식 문맥들을 차례로 끊으므로, 그 사이 이 종료가 원인 없는 취소로 실행 문맥을 먼저
// 끊으면 상위 원인이 실행 문맥에 닿지 못한다(#1024: 보내기 전 검사가 끊은 회차를 감독자가 사용자 중지로 기록). 상위가 살아
// 있으면(운영자 종료) 지금처럼 원인 없는 취소다.
func shutdownCause(parent context.Context) error {
	if parent.Err() == nil {
		return context.Canceled
	}
	return context.Cause(parent)
}
func (s *Service) Shutdown(ctx context.Context) error {
	if ctx == nil {
		return ErrUnavailable
	}
	cause := shutdownCause(s.ctx)
	s.mu.Lock()
	s.closed = true
	if s.cancel != nil {
		s.cancel(cause)
	}
	done := s.done
	if done == nil {
		s.snapshot.State = Stopping
	}
	s.mu.Unlock()
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			return ErrUnavailable
		}
	}
	closure, err := s.closeResources()
	s.mu.Lock()
	if done == nil {
		s.snapshot.State = Cancelled
		if err != nil {
			s.snapshot.State = Unknown
			s.snapshot.ReasonCode = ReasonClosureUnconfirmed
		}
		s.snapshot.DrainComplete = closure.DrainComplete
	}
	s.mu.Unlock()
	return err
}
