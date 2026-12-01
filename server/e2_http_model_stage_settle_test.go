package server

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/artex/loginattempt"
)

// contrastTracker는 로그인 성공 뒤 세션으로 연 URL에 세션 없는 응답이 없어 대조 요청 하나가 쌓인 판정기다.
func contrastTracker(t *testing.T) *loginattempt.Tracker {
	t.Helper()
	return contrastTrackerWithSink(t, nil)
}

func contrastTrackerWithSink(t *testing.T, sink func(loginattempt.Row)) *loginattempt.Tracker {
	t.Helper()
	origin, _ := url.Parse("http://target.test:4000")
	tracker, err := loginattempt.New(loginattempt.Config{RunRef: "run-1", Stage: loginattempt.StageDiagnosis, Origin: origin, Sink: sink,
		Accounts:               []loginattempt.Account{{Label: "tester-b", Username: "user2", Password: "bravo-pass-2"}},
		MaxConsecutiveFailures: 3, MaxContrastProbes: 3, TokenMinBytes: 16})
	if err != nil {
		t.Fatal(err)
	}
	login := loginattempt.Request{Method: "POST", Path: "/login", ContentType: "application/x-www-form-urlencoded",
		Body: []byte("userName=user2&password=bravo-pass-2"), Header: http.Header{}}
	plan := tracker.Prepare(login, true)
	tracker.Complete(plan, "1", login, loginattempt.Response{Status: http.StatusFound,
		Header: http.Header{"Location": {"/dashboard"}, "Set-Cookie": {"sid=user-session-0004"}}})
	tracker.Observe(loginattempt.Request{Method: "GET", Path: "/dashboard", Header: http.Header{"Cookie": {"sid=user-session-0004"}}},
		loginattempt.Response{Status: http.StatusOK, Header: http.Header{"Content-Type": {"text/html"}}, Body: []byte("<p>hi</p>")})
	return tracker
}

// 확정 단계 전 대조 요청 마감(2026-12-01): 진행 중 대조 요청이 판정기에 결과를 돌려줄 때까지 기다리고, 그 뒤로는 새 요청을
// 꺼내지 않으며, 쌓여 있던 요청은 보내지 않은 것으로 판정기에 돌려준다(대조가 안 섰으므로 로그인됨이 되지 않음).
func TestLoginContrastProberSettleWaitsAndStops(t *testing.T) {
	if _, ok := contrastTracker(t).NextProbe(); !ok {
		t.Fatal("fixture에 대조 요청이 쌓이지 않음")
	}
	// 진행 중 요청이 없으면 바로 끝나고, 쌓인 요청은 보내지 않은 것으로 돌려준다.
	idle := newLoginContrastProber(nil)
	idle.tracker = contrastTracker(t)
	if err := idle.settle(t.Context()); err != nil {
		t.Fatal("진행 중 요청이 없는데 마감 대기 실패", err)
	}
	if _, ok := idle.tracker.NextProbe(); ok {
		t.Fatal("쌓인 대조 요청이 판정기에 남음")
	}
	if idle.tracker.AccountAuth()["tester-b"] == loginattempt.AuthAuthenticated {
		t.Fatal("보내지 않은 대조 요청으로 로그인됨이 섬")
	}
	if idle.begin() {
		t.Fatal("멈춘 뒤 새 대조 요청을 꺼냄")
	}
	// 진행 중 요청이 있으면 끝날 때까지 기다린다. 시한이 먼저면 오류이고 쌓인 요청은 건드리지 않는다.
	busy := newLoginContrastProber(nil)
	busy.tracker = contrastTracker(t)
	if !busy.begin() {
		t.Fatal("멈추기 전 대조 요청 시작이 거부됨")
	}
	short, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := busy.settle(short); err == nil {
		t.Fatal("진행 중 대조 요청이 있는데 마감 대기가 끝남")
	}
	if busy.begin() {
		t.Fatal("멈춘 뒤 새 대조 요청을 꺼냄")
	}
	settled := make(chan error, 1)
	go func() { settled <- busy.settle(t.Context()) }()
	select {
	case err := <-settled:
		t.Fatal("진행 중 요청이 끝나기 전에 마감 대기가 끝남", err)
	case <-time.After(50 * time.Millisecond):
	}
	if _, ok := busy.tracker.NextProbe(); !ok {
		t.Fatal("진행 중 요청을 기다리는 동안 쌓인 요청을 건드림")
	}
	busy.end()
	select {
	case err := <-settled:
		if err != nil {
			t.Fatal("진행 중 요청이 끝났는데 마감 대기 실패", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("진행 중 요청이 끝났는데 마감 대기가 안 끝남")
	}
}

// 감독자 쪽 마감 대기: 모델 단계를 마감하고 진행 중 대조 요청을 기다린다. 시한(DrainTimeout)이 넘으면 마감 오류다.
func TestSettleModelStageWaitsForContrastProbe(t *testing.T) {
	p := newLoginContrastProber(nil)
	runtime := &E2HTTPRuntime{options: E2HTTPRuntimeOptions{DrainTimeout: 50 * time.Millisecond},
		task: &e2HTTPRuntimeTask{id: "7", lease: &E2HTTPRunOptions{loginContrast: p}}}
	if !p.begin() {
		t.Fatal("대조 요청 시작")
	}
	if err := runtime.SettleModelStage(t.Context(), "7"); !errors.Is(err, ErrE2HTTPClosure) {
		t.Fatal("진행 중 대조 요청이 있는데 마감 대기가 끝남", err)
	}
	if !runtime.task.modelClosed {
		t.Fatal("모델 단계가 마감되지 않음")
	}
	p.end()
	if err := runtime.SettleModelStage(t.Context(), "7"); err != nil {
		t.Fatal("진행 중 요청이 끝났는데 마감 대기 실패", err)
	}
	if err := runtime.SettleModelStage(t.Context(), "8"); err != nil {
		t.Fatal("다른 작업이면 할 일 없음", err)
	}
}

// 실제 run 루프가 대조 요청을 보내는 도중에 마감하면, settle은 그 요청이 판정기에 결과를 돌려줄 때까지 기다리고 그 뒤 쌓인
// 요청은 꺼내지 않는다(#1047 윤재상 P3: run의 begin/end 연결을 지키는 시험).
func TestLoginContrastProberSettleWaitsForRunLoopSend(t *testing.T) {
	p := newLoginContrastProber(nil)
	p.tracker = contrastTracker(t)
	entered, release := make(chan struct{}), make(chan struct{})
	var sent atomic.Int64
	p.sendProbe = func(_ context.Context, probe loginattempt.Probe) {
		sent.Add(1)
		close(entered)
		<-release
		p.tracker.ProbeDone(probe, nil)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go p.run(ctx)
	p.notify()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("run 루프가 대조 요청을 보내지 않음")
	}
	settled := make(chan error, 1)
	go func() { settled <- p.settle(t.Context()) }()
	select {
	case err := <-settled:
		t.Fatal("보내는 중인 대조 요청을 기다리지 않음", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	select {
	case err := <-settled:
		if err != nil {
			t.Fatal("보낸 요청이 끝났는데 마감 대기 실패", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("보낸 요청이 끝났는데 마감 대기가 안 끝남")
	}
	p.notify()
	time.Sleep(20 * time.Millisecond)
	if sent.Load() != 1 {
		t.Fatal("마감 뒤 run 루프가 새 대조 요청을 보냄", sent.Load())
	}
}
