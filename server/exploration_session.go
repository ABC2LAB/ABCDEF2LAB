package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/exploration"
	"github.com/Autumn-27/artex/exploresandbox"
	"github.com/Autumn-27/artex/llmpolicy"
	"github.com/Autumn-27/norma/harness"
	actool "github.com/Autumn-27/norma/tool"
)

var ErrExplorationClosure = errors.New("exploration_cleanup_incomplete")
var ErrExplorationObservation = errors.New("exploration_observation_unavailable")

// errExplorationReaderClosed는 관찰 싣기가 경계 세션을 읽지 못해 실패한 경우다(diagnosisflow.ErrExplorationReaderClosed). 그 밖의
// 관찰 싣기 실패와 같이 exploration.ErrUnavailable로도 보인다. 경계가 상한으로 닫힌 경합인지 가르는 데만 쓴다.
var errExplorationReaderClosed = fmt.Errorf("%w: exploration reader session closed", exploration.ErrUnavailable)

type explorationMCPContextKey struct{}

func isExplorationMCPContext(ctx context.Context) bool {
	v, _ := ctx.Value(explorationMCPContextKey{}).(bool)
	return v
}

// BrowserInfo는 서버가 직접 만든 브라우저 컨테이너 lease의 attestation이다. 모델/공개 JSON이 발급하지 않는다.
// host는 실제 이미지·패키지 판·no-webmcp·caps 없음·file URL 차단을 따로 증명해야 한다(호스트 의무 문서).
type ExplorationBrowserInfo struct {
	Binding        exploration.Binding
	PackageVersion string
	MCP            db.MCPServer
}

// Close는 해당 세션의 브라우저 프로필·컨테이너·자식 프로세스를 실제 정리해야 한다.
// 현재 제품에는 이 인터페이스를 자동 활성화하는 Docker/경계 구현을 설치하지 않는다.
type ExplorationBrowserLease interface {
	Info() ExplorationBrowserInfo
	Close(context.Context) error
}
type ExplorationSessionOptions struct {
	Worker       *agent.Worker
	Binding      exploration.Binding
	Boundary     exploration.Boundary
	StartBrowser func(context.Context, exploration.Binding) (ExplorationBrowserLease, error)
	// DirectBash는 회차에 결속된 탐색 직접 Bash다(직접 입구 하나만 잇는 격리 실행, exploresandbox). 없으면 셸 없이 돈다.
	DirectBash *exploresandbox.DirectBash
	// APIRecon은 원본 스크립트를 일반 Skill로 여는 경로라 아직 지원하지 않는다. non-nil이면 I/O 전에 거부한다.
	APIRecon actool.CoreTool
	Redact   func([]byte) []byte
	// RedactRecord는 저장 기록에만 Redact 뒤에 더 거는 가림이다(agent.ExplorationRunOptions.RedactRecord). nil이면 Redact만 쓴다.
	RedactRecord func([]byte) []byte
	// RecordCapClose는 같은 결속 경계에서 상한 전에 완료된 행을 운영자 기록에 옮긴다.
	RecordCapClose func(context.Context)
	// Finalize는 모델/도구와 브라우저 폐쇄 뒤 보호 저장소의 기존 관찰만 배출한다. 새 송신·모델 호출·원문 로그를 만들지 않으며 문맥 상한을 지킨다.
	Finalize func(context.Context, exploration.Binding) error
	// Observe는 각 경계 도구 결과 뒤 private 관찰만 저장하고 다음 모델 호출 전에 돌아온다.
	Observe        func(context.Context, exploration.Binding) error
	CloseTimeout   time.Duration
	StatusInterval time.Duration
}

type ExplorationSession struct {
	options ExplorationSessionOptions
	ctx     context.Context
	cancel  context.CancelFunc
	// cancelCause는 세션 문맥을 이름 붙은 원인으로 닫는다(agent.AbortCause). 탐색 작업자 취소 기록이 원인을 보인다.
	cancelCause context.CancelCauseFunc
	boundary    exploration.Lease
	browser     ExplorationBrowserLease
	client      mcpClient
	tools       []actool.CoreTool
	// mcp는 브라우저 MCP 연결 정보다. 계정을 바꿀 때 같은 정보로 새 연결(새 문맥)을 연다.
	mcp db.MCPServer
	// switchMu는 브라우저 문맥 바꾸기(쓰기)와 브라우저 도구 호출(읽기)을 가른다.
	switchMu          sync.RWMutex
	mu                sync.Mutex
	closed            bool
	ran               bool
	reason            exploration.Reason
	once              sync.Once
	closeErr          error
	done              chan struct{}
	finalizeReady     bool
	workerResult      agent.ExplorationRunResult
	workerErr         error
	observationFailed bool
	// boundaryClosed는 도구 호출 도중 경계가 상한으로 세션을 먼저 닫은 것을 관찰 싣기가 본 경우의 마감 사유다(cap_exhausted).
	// 관찰 실패(observationFailed)와 따로 둔다.
	boundaryClosed exploration.Reason
}

func OpenExplorationSession(parent context.Context, o ExplorationSessionOptions) (*ExplorationSession, error) {
	if parent == nil || parent.Err() != nil || !o.Worker.ExplorationReady() || o.Binding.Validate() != nil || o.Boundary == nil || o.StartBrowser == nil || o.Redact == nil || o.CloseTimeout < 4*time.Millisecond || o.CloseTimeout > time.Minute {
		return nil, exploration.ErrUnavailable
	}
	if o.StatusInterval <= 0 {
		o.StatusInterval = 250 * time.Millisecond
	}
	if o.StatusInterval > time.Second {
		return nil, exploration.ErrBinding
	}
	// 범용 Skill은 현재 지원하지 않는다. 직접 Bash는 typed adapter(exploresandbox)만 받는다.
	if o.APIRecon != nil {
		return nil, exploration.ErrUnavailable
	}
	timed, stopTimer := context.WithTimeoutCause(parent, time.Duration(o.Binding.Limits.TimeBudgetSeconds)*time.Second, agent.AbortExplorationTimeBudget)
	ctx, cancelCause := context.WithCancelCause(timed)
	cancel := func() {
		cancelCause(agent.AbortExplorationSessionClosed)
		stopTimer()
	}
	s := &ExplorationSession{options: o, ctx: ctx, cancel: cancel, cancelCause: cancelCause, done: make(chan struct{})}
	fail := func() (*ExplorationSession, error) {
		closeErr := s.Close(context.Background(), exploration.BoundaryUnavailable)
		if closeErr != nil {
			exploration.ReportFailure("open_cleanup", closeErr)
			return nil, errors.Join(exploration.ErrUnavailable, ErrExplorationClosure, closeErr)
		}
		return nil, exploration.ErrUnavailable
	}
	lease, err := o.Boundary.Open(ctx, o.Binding)
	if err != nil || lease == nil {
		exploration.ReportFailure("boundary_open", err)
		cancel()
		if lease != nil {
			s.boundary = lease
			return fail()
		}
		return nil, exploration.ErrUnavailable
	}
	s.boundary = lease
	if s.Check(ctx) != nil {
		return fail()
	}
	browser, err := o.StartBrowser(ctx, o.Binding)
	s.browser = browser
	if err != nil || browser == nil {
		exploration.ReportFailure("browser_start", err)
		return fail()
	}
	info := browser.Info()
	if !validExplorationBrowser(info, o.Binding) {
		exploration.ReportFailure("browser_start", exploration.ErrBinding)
		return fail()
	}
	s.mcp = info.MCP
	client, err := connectMCP(context.WithValue(ctx, explorationMCPContextKey{}, true), &info.MCP)
	s.client = client
	if err != nil || client == nil {
		exploration.ReportFailure("mcp_connect", err)
		return fail()
	}
	tools, err := agentMCPTools(ctx, &info.MCP, client)
	if err != nil || !completeExplorationCatalog(tools) {
		exploration.ReportFailure("catalog", exploration.ErrBinding)
		return fail()
	}
	s.tools = tools
	if s.Check(ctx) != nil {
		return fail()
	}
	s.finalizeReady = true
	go s.watch()
	return s, nil
}
func validExplorationBrowser(info ExplorationBrowserInfo, b exploration.Binding) bool {
	if info.Binding != b || info.PackageVersion != exploration.MCPPackageVersion || info.MCP.Name != exploration.MCPServerName || info.MCP.Transport != "http" || info.MCP.Insecure || info.MCP.Command != "" || !emptyExplorationArgs(info.MCP.Args) || !emptyExplorationEnv(info.MCP.Env) {
		return false
	}
	u, e := url.Parse(info.MCP.URL)
	return e == nil && u.Scheme == "http" && u.Hostname() != "" && u.Port() != "" && u.User == nil && u.RawQuery == "" && u.Fragment == "" && (u.Path == "" || u.Path == "/" || u.Path == "/mcp")
}
func emptyExplorationArgs(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return true
	}
	var args []string
	return json.Unmarshal(raw, &args) == nil && len(args) == 0
}
func emptyExplorationEnv(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return true
	}
	var env map[string]string
	return json.Unmarshal(raw, &env) == nil && len(env) == 0
}
func nilExplorationTool(t actool.CoreTool) bool {
	v := reflect.ValueOf(t)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return v.IsNil()
	}
	return false
}
func completeExplorationCatalog(tools []actool.CoreTool) bool {
	seen := map[string]bool{}
	prefix := "mcp__" + exploration.MCPServerName + "__"
	for _, t := range tools {
		if t == nil || nilExplorationTool(t) {
			return false
		}
		base, ok := strings.CutPrefix(t.Name(), prefix)
		if !ok || !exploration.AllowedBrowserTool(base) || seen[base] {
			return false
		}
		seen[base] = true
	}
	return len(seen) == len(exploration.BrowserToolNames())
}
func (s *ExplorationSession) Binding() exploration.Binding { return s.options.Binding }
func (s *ExplorationSession) Context() context.Context     { return s.ctx }
func (s *ExplorationSession) Check(ctx context.Context) error {
	if s == nil || ctx == nil || ctx.Err() != nil || s.ctx.Err() != nil {
		return exploration.ErrClosed
	}
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return exploration.ErrClosed
	}
	state, err := s.boundary.Status(ctx)
	if err != nil || state.Validate(s.options.Binding) != nil {
		if err == nil {
			err = exploration.ErrBinding
		}
		exploration.ReportFailure("status", err)
		return exploration.ErrUnavailable
	}
	if !state.Active {
		return exploration.ErrClosed
	}
	s.mu.Lock()
	closed = s.closed
	s.mu.Unlock()
	if closed || s.ctx.Err() != nil {
		return exploration.ErrClosed
	}
	return nil
}
func (s *ExplorationSession) watch() {
	ticker := time.NewTicker(s.options.StatusInterval)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			reason := exploration.Cancelled
			if errors.Is(s.ctx.Err(), context.DeadlineExceeded) {
				reason = exploration.CapExhausted
			}
			s.mu.Lock()
			if s.observationFailed {
				reason = exploration.BoundaryUnavailable
			} else if s.boundaryClosed != "" {
				reason = s.boundaryClosed
			}
			s.mu.Unlock()
			s.closeAndReport(reason, "watch_close")
			return
		case <-ticker.C:
			state, err := s.boundary.Status(s.ctx)
			if err != nil || state.Validate(s.options.Binding) != nil {
				if s.ctx.Err() != nil {
					continue
				}
				if err == nil {
					err = exploration.ErrBinding
				}
				exploration.ReportFailure("status", err)
				s.closeAndReport(exploration.BoundaryUnavailable, "watch_close")
				return
			}
			if !state.Active {
				s.closeAndReport(state.ClosedReason, "watch_close")
				return
			}
		}
	}
}

// Run은 제품 단계 callback이 호출한다. 같은 세션을 다시 실행해 모델/도구 상한을 갱신하지 않는다.
func (s *ExplorationSession) Run(ctx context.Context, w *agent.Worker, o agent.ExplorationRunOptions, emit func(db.Activity)) (result agent.ExplorationRunResult, err error) {
	if s == nil || ctx == nil || ctx.Err() != nil || w != s.options.Worker {
		return result, exploration.ErrClosed
	}
	s.mu.Lock()
	if s.closed || s.ran {
		s.mu.Unlock()
		return result, exploration.ErrClosed
	}
	s.ran = true
	s.mu.Unlock()
	runCtx, cancel := context.WithCancelCause(s.ctx)
	// 호출자(제품 단계)가 끝나면 그 원인을 그대로 넘긴다(운영자 중지·회차 마감 등).
	stop := context.AfterFunc(ctx, func() { cancel(context.Cause(ctx)) })
	defer func() { stop(); cancel(nil) }()
	o.Binding = s.options.Binding
	o.BrowserTools = s.browserTools()
	if len(o.Credentials) > 0 {
		o.SwitchBrowser = s.switchBrowser
	}
	if s.options.Observe != nil {
		wrap := func(tool actool.CoreTool) actool.CoreTool {
			if tool == nil {
				return nil
			}
			return &explorationObservedTool{CoreTool: tool, observe: func(ctx context.Context) error {
				if observeErr := s.options.Observe(ctx, s.options.Binding); observeErr != nil {
					// 관찰 싣기는 활성 경계 세션에서만 읽는다. 도구 호출 도중 경계가 상한으로 먼저 닫아 관찰을 못 읽었으면 관찰 실패가
					// 아니라 상한 마감이다(1초 상태 조회보다 도구가 먼저 끝난 경우, 2026-12-01 NodeGoat 2회차 planning_exploration_failed).
					// 닫힌 세션을 못 읽은 실패만 그렇게 본다. 순번 0·중복, 관찰·저장 검증 실패는 같은 경합이어도 관찰 오류다(#1039 리뷰).
					if ctx.Err() == nil && errors.Is(observeErr, errExplorationReaderClosed) && s.boundaryCapClosed(ctx) {
						s.mu.Lock()
						s.boundaryClosed = exploration.CapExhausted
						s.mu.Unlock()
						s.cancelCause(agent.AbortExplorationSessionClosed)
						return exploration.ErrUnavailable
					}
					if ctx.Err() == nil {
						s.mu.Lock()
						s.observationFailed = true
						s.mu.Unlock()
					}
					s.cancelCause(agent.AbortExplorationObservation)
					return exploration.ErrUnavailable
				}
				return nil
			}}
		}
		for i, tool := range o.BrowserTools {
			o.BrowserTools[i] = wrap(tool)
		}
		o.ObserveBoundaryTool = wrap
		o.APIRecon = wrap(s.options.APIRecon)
	} else {
		o.APIRecon = s.options.APIRecon
	}
	o.DirectBash = s.options.DirectBash
	o.Redact = s.options.Redact
	o.RedactRecord = s.options.RedactRecord
	o.Check = s.Check
	defer func() {
		reason := exploration.Completed

		if runCtx.Err() != nil {
			reason = exploration.Cancelled
			if errors.Is(s.ctx.Err(), context.DeadlineExceeded) {
				reason = exploration.CapExhausted
			}
		}
		if runCtx.Err() == nil {
			switch {
			case result.Reason == harness.ReasonModelError && errors.Is(err, llmpolicy.ErrOpenRouterModelTimeout):
				reason = exploration.ModelTimeout
			case result.Reason == harness.ReasonModelError:
				reason = exploration.ModelError
			case err != nil:
				reason = exploration.RuntimeUnavailable
			case result.Reason == harness.ReasonMaxTurns || result.Reason == harness.ReasonTimeout:
				reason = exploration.CapExhausted
			case result.Reason != harness.ReasonCompleted:
				reason = exploration.RuntimeUnavailable
			}
		}
		s.mu.Lock()
		if s.observationFailed {
			reason = exploration.BoundaryUnavailable
		} else if s.boundaryClosed != "" {
			reason = s.boundaryClosed
		}
		s.mu.Unlock()
		if err != nil {
			exploration.ReportFailure("worker_run", err)
		}
		if closeErr := s.Close(context.Background(), reason); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	result, err = w.ExecuteExploration(runCtx, o, emit)
	s.mu.Lock()
	if s.observationFailed {
		err = errors.Join(err, ErrExplorationObservation)
	}
	s.workerResult = result
	s.workerErr = err
	s.mu.Unlock()
	return result, err
}

// Close는 모델 도구를 먼저 폐쇄하고, 실행 취소·MCP·브라우저 소유 자원·경계 세션을 순서대로 정리한다.
func (s *ExplorationSession) Close(parent context.Context, reason exploration.Reason) error {
	if s == nil {
		return nil
	}
	if parent == nil || !reason.Valid() {
		return exploration.ErrBinding
	}
	s.once.Do(func() {
		base, stopClose := context.WithTimeout(context.WithoutCancel(parent), s.options.CloseTimeout)
		defer stopClose()
		s.mu.Lock()
		s.closed = true
		s.reason = reason
		s.mu.Unlock()
		s.cancel()
		checkCap := reason == exploration.Completed || reason == exploration.ModelError || reason == exploration.ModelTimeout || reason == exploration.RuntimeUnavailable
		// 문맥 잠금 대기, 브라우저 종료, MCP 연결 삭제, 브라우저·경계 lease 반환에 한 몫씩 둔다.
		steps := 5
		if checkCap {
			steps++
		}
		if s.options.RecordCapClose != nil && (reason == exploration.CapExhausted || checkCap) {
			// 마감 중 상한을 채택할 때도 마지막 기록을 쓸 시간이 필요하다.
			steps++
		}
		if s.finalizeReady && s.options.Finalize != nil {
			steps++
		}
		budget := s.options.CloseTimeout / time.Duration(steps)
		var errs []error
		clean := func(stage string, fn func(context.Context) error) {
			ctx, cancel := context.WithTimeout(base, budget)
			defer cancel()
			err := fn(ctx)
			if ctx.Err() != nil {
				err = ctx.Err()
			}
			if err != nil {
				errs = append(errs, exploration.ReportFailure(stage, err))
			}
		}
		// 문맥 바꾸기가 끝난 뒤의 지금 연결을 닫는다. 바꾸기·도구 호출이 끝나기를 마감 몫만큼만 기다린다(멈춘 도구 호출이
		// 마감을 막지 않게). 기다리지 못하면 그 순간의 연결을 닫는다.
		lockCtx, cancelLock := context.WithTimeout(base, budget)
		locked := s.tryLockSwitch(lockCtx)
		cancelLock()
		s.mu.Lock()
		client, tools := s.client, s.tools
		s.mu.Unlock()
		if locked {
			s.switchMu.Unlock()
		}
		if client != nil {
			clean("browser_close", func(ctx context.Context) error {
				for _, tool := range tools {
					if tool.Name() == "mcp__"+exploration.MCPServerName+"__browser_close" {
						result, err := tool.Call(ctx, json.RawMessage(`{}`), nil)
						if err != nil {
							return err
						}
						if result.IsError {
							return exploration.ErrToolResult
						}
						break
					}
				}
				return nil
			})
		}
		// 모델이 스스로 끝났거나 실패로 닫는데 경계가 이미 상한으로 닫혀 있으면 상한 마감으로 남긴다. 닫힌 세션은 관찰
		// 싣기가 읽지 못하므로, 그대로 두면 Finalize가 남은 관찰을 싣다 실패한다.
		if checkCap {
			ctx, cancel := context.WithTimeout(base, budget)
			if s.boundaryCapClosed(ctx) {
				reason = exploration.CapExhausted
				s.mu.Lock()
				s.reason = reason
				s.mu.Unlock()
			}
			cancel()
		}
		// 경계가 먼저 닫았으면 발견을 마감하기 전에 완료 행을 별도 운영자 기록에 남긴다.
		if reason == exploration.CapExhausted && s.options.RecordCapClose != nil {
			ctx, cancel := context.WithTimeout(base, budget)
			s.options.RecordCapClose(ctx)
			cancel()
		}
		// 브라우저의 정상 종료가 끝난 뒤 기존 관찰을 읽는다. 이 동안 경계의 private reader는 닫지 않는다.
		if s.finalizeReady && s.options.Finalize != nil {
			clean("finalize", func(ctx context.Context) error { return s.options.Finalize(ctx, s.options.Binding) })
		}
		if client != nil {
			clean("mcp_delete", func(ctx context.Context) error {
				if cl, ok := client.(interface{ CloseContext(context.Context) error }); ok {
					return cl.CloseContext(ctx)
				}
				return client.Close()
			})
		}
		if s.browser != nil {
			clean("browser_lease", s.browser.Close)
		}
		if s.boundary != nil {
			clean("boundary_close", func(ctx context.Context) error {
				state, err := s.boundary.Close(ctx, reason)
				if err != nil {
					return err
				}
				if state.Validate(s.options.Binding) != nil || state.Active || (reason != exploration.Completed && state.ClosedReason == exploration.Completed) {
					return exploration.ErrBinding
				}
				// Close와 대상 철회가 경합하면 경계가 실제로 확정한 마감 사유를 남긴다.
				s.mu.Lock()
				s.reason = state.ClosedReason
				s.mu.Unlock()
				return nil
			})
		}
		if len(errs) > 0 {
			s.closeErr = errors.Join(ErrExplorationClosure, errors.Join(errs...))
		}
		close(s.done)
	})
	return s.closeErr
}

// boundaryCapClosed는 경계가 상한(요청 수·시간)으로 세션을 이미 닫았는지 본다. 상태를 못 읽거나 결속이 다르면 아니다.
func (s *ExplorationSession) boundaryCapClosed(ctx context.Context) bool {
	if s.boundary == nil {
		return false
	}
	state, err := s.boundary.Status(ctx)
	return err == nil && state.Validate(s.options.Binding) == nil && !state.Active && state.ClosedReason == exploration.CapExhausted
}

func (s *ExplorationSession) ClosedReason() exploration.Reason {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reason
}

// WorkerResult는 마감 callback이 모델 오류를 탐색 완료와 구별할 때만 쓰는 호스트 자료다.
func (s *ExplorationSession) WorkerResult() (agent.ExplorationRunResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := s.workerResult
	result.Tools = append([]string{}, result.Tools...)
	return result, s.workerErr
}

type explorationObservedTool struct {
	actool.CoreTool
	observe func(context.Context) error
}

func (t *explorationObservedTool) Call(ctx context.Context, in json.RawMessage, tc *actool.ToolContext) (actool.Result, error) {
	result, err := t.CoreTool.Call(ctx, in, tc)
	if ctx.Err() == nil && t.observe(ctx) != nil {
		return actool.Errorf("exploration_observation_unavailable"), nil
	}
	return result, err
}
func (s *ExplorationSession) closeAndReport(reason exploration.Reason, stage string) {
	if err := s.Close(context.Background(), reason); err != nil {
		exploration.ReportFailure(stage, err)
	}
}
