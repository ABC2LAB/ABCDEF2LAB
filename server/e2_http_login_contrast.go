package server

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/url"
	"sync"

	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/loginattempt"
)

// 프로그램 대조 요청(docs/contracts/model-login-attempts.md §4). 모델이 로그인 세션으로 연 URL에 세션 없는 응답이 이 회차에
// 없으면, 그 정확한 URL을 세션 없이 한 번 다시 열어 막힘이면 로그인 성공을 세운다. E② 프로그램 호출(login_contrast)로
// 보내므로 승인 규칙 범위·제외 경로·예산·감사를 그대로 받고, 작업대 target_requests의 login 칸에 든다.

// loginContrastProber는 판정기가 쌓은 대조 요청을 하나씩 보낸다.
type loginContrastProber struct {
	execution *e2proxy.Execution
	tracker   *loginattempt.Tracker
	calls     *e2HTTPProgramCalls
	origin    *url.URL
	signal    chan struct{}

	// 진행 중 대조 요청(꺼낸 뒤 결과를 판정기에 돌려줄 때까지)과 멈춤. 확정 단계는 모델 단계를 마감한 뒤 이 수가 0이 되기를
	// 기다린다. 대조 요청은 엔진 작업 밖이라 엔진의 진행 중 수에 안 잡힌다(2026-12-01).
	mu      sync.Mutex
	active  int
	idle    chan struct{}
	stopped bool
	// sendProbe는 대조 요청 하나를 보내고 결과를 판정기에 돌려준다(시험이 바꿔 끼운다). nil이면 send다.
	sendProbe func(context.Context, loginattempt.Probe)
}

func newLoginContrastProber(origin *url.URL) *loginContrastProber {
	idle := make(chan struct{})
	close(idle)
	return &loginContrastProber{origin: origin, signal: make(chan struct{}, 1), idle: idle}
}

// begin은 대조 요청 하나를 꺼내기 전에 진행 중으로 센다. 멈췄으면 거짓이다.
func (p *loginContrastProber) begin() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped {
		return false
	}
	if p.active == 0 {
		p.idle = make(chan struct{})
	}
	p.active++
	return true
}

func (p *loginContrastProber) end() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.active--
	if p.active == 0 {
		close(p.idle)
	}
}

// settle은 새 대조 요청을 멈추고, 진행 중인 요청이 결과를 판정기에 돌려줄 때까지 기다린다. 그 뒤 쌓여 있던 요청은 보내지
// 않은 것으로 판정기에 돌려준다(모델 단계 마감 뒤 E②가 거부하던 때와 같은 결과). ctx가 먼저 끝나면 오류이고, 그때 진행 중인
// 요청은 결과 불명으로 남는다(다시 보내지 않음). 여러 번 불러도 같다.
func (p *loginContrastProber) settle(ctx context.Context) error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	p.stopped = true
	idle := p.idle
	p.mu.Unlock()
	select {
	case <-idle:
	case <-ctx.Done():
		return ctx.Err()
	}
	if p.tracker != nil {
		for {
			probe, ok := p.tracker.NextProbe()
			if !ok {
				break
			}
			p.tracker.ProbeDone(probe, nil)
		}
	}
	return nil
}

// notify는 판정기 잠금 안에서 불린다. 막지 않는다.
func (p *loginContrastProber) notify() {
	select {
	case p.signal <- struct{}{}:
	default:
	}
}

// run은 문맥이 끝날 때까지 알림마다 쌓인 대조 요청을 보낸다. 모델 단계가 마감되면 E²가 새 프로그램 호출을 열지 않으므로
// 그 뒤 요청은 보내지 않은 것으로 끝난다.
func (p *loginContrastProber) run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-p.signal:
		}
		for {
			if !p.begin() {
				return
			}
			probe, ok := p.tracker.NextProbe()
			if !ok {
				p.end()
				break
			}
			if p.sendProbe != nil {
				p.sendProbe(ctx, probe)
			} else {
				p.send(ctx, probe)
			}
			p.end()
		}
	}
}

func (p *loginContrastProber) send(ctx context.Context, probe loginattempt.Probe) {
	call, err := p.execution.BeginProgramCall(ctx, e2proxy.ProgramLoginContrast, "login-contrast")
	if err != nil {
		p.tracker.ProbeDone(probe, nil)
		return
	}
	p.calls.add(call.Ref())
	defer func() {
		if _, closeErr := call.Close(context.WithoutCancel(ctx)); closeErr != nil {
			log.Print("[e2-http] 로그인 대조 요청 호출을 닫지 못함")
		}
	}()
	target := *p.origin
	target.RawPath, target.Path = "", ""
	full := target.String() + probe.Path
	if probe.RawQuery != "" {
		full += "?" + probe.RawQuery
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, full, nil)
	if err != nil {
		p.tracker.ProbeDone(probe, nil)
		return
	}
	resp, _, err := call.Do(ctx, req)
	if err != nil || resp == nil {
		p.tracker.ProbeDone(probe, nil)
		return
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, loginattempt.MaxObservedBodyBytes))
	if closeErr := resp.Body.Close(); closeErr != nil {
		log.Print("[e2-http] 로그인 대조 요청 응답을 닫지 못함")
	}
	if readErr != nil {
		body = nil
	}
	p.tracker.ProbeDone(probe, &loginattempt.Response{Status: resp.StatusCode, Header: resp.Header.Clone(), Body: body})
}
