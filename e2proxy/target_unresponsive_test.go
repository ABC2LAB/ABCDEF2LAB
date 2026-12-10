package e2proxy

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// unresponsiveTarget은 /allowed/hang 요청에 답하지 않고(요청이 끊길 때까지 쥠) 그 밖의 /allowed 요청에는 200으로 답하는
// 시험 대상이다. 받은 요청 수를 경로별로 센다.
type unresponsiveTarget struct {
	server         *httptest.Server
	hung, answered atomic.Int64
}

func newUnresponsiveTarget(t *testing.T) *unresponsiveTarget {
	t.Helper()
	u := &unresponsiveTarget{}
	u.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/allowed/hang" {
			u.hung.Add(1)
			<-r.Context().Done()
			return
		}
		u.answered.Add(1)
	}))
	t.Cleanup(u.server.Close)
	return u
}

func unresponsiveConfig(t *testing.T, target *unresponsiveTarget, rec Recorder, maxUnanswered uint64) Config {
	t.Helper()
	cfg := coreConfig(t, target.server.URL, rec, 100)
	cfg.Limits.RequestTimeout = 40 * time.Millisecond
	cfg.Limits.MaxUnansweredCalls = maxUnanswered
	return cfg
}

func beginTestCall(t *testing.T, e *Execution, ref string) *Call {
	t.Helper()
	c, err := e.BeginCall(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_, _ = c.Close(ctx)
	})
	return c
}

func sendHang(t *testing.T, c *Call, target *unresponsiveTarget) {
	t.Helper()
	_, r, err := c.Do(context.Background(), coreRequest(t, "GET", target.server.URL+"/allowed/hang"))
	if err == nil || r.Reason != Unknown || !r.ForwardAttempted || r.ResponseReceived {
		t.Fatalf("무응답 요청은 결과 불명이어야 함: %+v %v", r, err)
	}
}

// 응답 하나 없이 서로 다른 call 상한 개에서 무응답이 이어지면 그 뒤 새 요청은 target_unresponsive로 보내지 않는다. 한 call
// 안의 거듭된 무응답은 한 번만 센다. 실행은 감사·확정 단계를 위해 active로 남고 표시만 켠다. 거부는 감사 기록에 남는다.
func TestTargetUnresponsiveStopsSendsAfterDistinctCalls(t *testing.T) {
	target := newUnresponsiveTarget(t)
	rec := &coreRecorder{}
	e, first := coreOpen(t, unresponsiveConfig(t, target, rec, 2))
	sendHang(t, first, target)
	sendHang(t, first, target)
	if e.TargetUnresponsive() {
		t.Fatal("한 call 안의 무응답 두 건으로 멈추면 안 됨")
	}
	sendHang(t, beginTestCall(t, e, "command-2"), target)
	if !e.TargetUnresponsive() {
		t.Fatal("서로 다른 call 두 개가 연달아 무응답이면 멈춰야 함")
	}
	view := e.Snapshot()
	if !view.TargetUnresponsive || view.State != "active" || view.Reason != Complete {
		t.Fatalf("실행 스냅숏 %+v", view)
	}
	before := target.answered.Load()
	_, r, err := beginTestCall(t, e, "command-3").Do(context.Background(), coreRequest(t, "GET", target.server.URL+"/allowed"))
	if err == nil || r.Reason != TargetUnresponsive || r.Decision != "denied" || !r.NotSent || r.ForwardAttempted {
		t.Fatalf("멈춘 뒤 요청 %+v %v", r, err)
	}
	if target.answered.Load() != before || target.hung.Load() != 3 {
		t.Fatalf("멈춘 뒤 대상에 요청이 감: answered=%d hung=%d", target.answered.Load(), target.hung.Load())
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	refused := 0
	for _, ev := range rec.events {
		if !validJournalRecordEvent(ev, ev.Version) {
			t.Fatalf("감사 검증 실패: %+v", ev)
		}
		if ev.Stage == "result" && ev.Reason == TargetUnresponsive {
			refused++
		}
	}
	if refused != 1 {
		t.Fatalf("target_unresponsive 거부 감사 행 %d개", refused)
	}
}

// 사이에 응답을 하나라도 받으면 연속 구간을 비운다. 느린 요청이 드문드문 섞인 살아 있는 대상은 멈추지 않는다.
func TestTargetUnresponsiveStreakResetsOnResponse(t *testing.T) {
	target := newUnresponsiveTarget(t)
	e, first := coreOpen(t, unresponsiveConfig(t, target, &coreRecorder{}, 2))
	sendHang(t, first, target)
	if _, _, err := beginTestCall(t, e, "command-2").Do(context.Background(), coreRequest(t, "GET", target.server.URL+"/allowed")); err != nil {
		t.Fatal(err)
	}
	sendHang(t, beginTestCall(t, e, "command-3"), target)
	if e.TargetUnresponsive() {
		t.Fatal("응답 뒤 무응답 한 건으로 멈추면 안 됨")
	}
	sendHang(t, beginTestCall(t, e, "command-4"), target)
	if !e.TargetUnresponsive() {
		t.Fatal("응답 뒤 다시 서로 다른 call 두 개가 무응답이면 멈춰야 함")
	}
}

// 우리가 끊은 요청(호출자 취소·모델 단계 마감)은 대상 무응답 근거가 아니다. 상한이 1이어도 멈추지 않는다.
func TestTargetUnresponsiveIgnoresOurCancellation(t *testing.T) {
	for _, tc := range []struct {
		name string
		cut  func(e *Execution, cancel context.CancelFunc)
	}{
		{"caller_cancel", func(_ *Execution, cancel context.CancelFunc) { cancel() }},
		{"model_stage_closed", func(e *Execution, _ context.CancelFunc) { e.CloseModelStage() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := newUnresponsiveTarget(t)
			cfg := unresponsiveConfig(t, target, &coreRecorder{}, 1)
			cfg.Limits.RequestTimeout = 5 * time.Second
			e, c := coreOpen(t, cfg)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan Receipt, 1)
			go func() {
				_, r, _ := c.Do(ctx, coreRequest(t, "GET", target.server.URL+"/allowed/hang"))
				done <- r
			}()
			deadline := time.Now().Add(2 * time.Second)
			for target.hung.Load() == 0 {
				if time.Now().After(deadline) {
					t.Fatal("요청이 대상에 닿지 않음")
				}
				time.Sleep(5 * time.Millisecond)
			}
			tc.cut(e, cancel)
			select {
			case r := <-done:
				if !r.ForwardAttempted || r.ResponseReceived {
					t.Fatalf("끊긴 요청 %+v", r)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("끊긴 요청이 끝나지 않음")
			}
			if e.TargetUnresponsive() {
				t.Fatal("우리가 끊은 요청으로 멈추면 안 됨")
			}
		})
	}
}

// 호출자 기한은 송신 뒤 요청을 끊지 않으므로, 그 뒤 E② 요청 시간 상한에 걸린 무응답은 대상 무응답 근거다.
// 반대로 call 기한이 먼저 끊은 요청은 우리가 끊은 것이므로 세지 않는다.
func TestTargetUnresponsiveDistinguishesCallerAndCallDeadlines(t *testing.T) {
	t.Run("caller_deadline_does_not_cut_sent_request", func(t *testing.T) {
		target := newUnresponsiveTarget(t)
		cfg := unresponsiveConfig(t, target, &coreRecorder{}, 1)
		cfg.Limits.RequestTimeout = 200 * time.Millisecond
		e, c := coreOpen(t, cfg)
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		_, r, err := c.Do(ctx, coreRequest(t, "GET", target.server.URL+"/allowed/hang"))
		if err == nil || r.Reason != Unknown || target.hung.Load() != 1 || !e.TargetUnresponsive() {
			t.Fatalf("호출자 기한 뒤 E② 요청 기한의 무응답을 세지 않음 receipt=%+v err=%v", r, err)
		}
	})
	t.Run("call_deadline_cuts_request", func(t *testing.T) {
		target := newUnresponsiveTarget(t)
		cfg := unresponsiveConfig(t, target, &coreRecorder{}, 1)
		cfg.Limits.RequestTimeout = 5 * time.Second
		cfg.Limits.CallTimeout = 300 * time.Millisecond
		e, c := coreOpen(t, cfg)
		_, r, err := c.Do(context.Background(), coreRequest(t, "GET", target.server.URL+"/allowed/hang"))
		if err == nil || r.Reason != Unknown || target.hung.Load() != 1 || e.TargetUnresponsive() {
			t.Fatalf("call 기한으로 끊은 요청을 대상 무응답으로 셈 receipt=%+v err=%v", r, err)
		}
	})
}

// 상한을 정하지 않은 정책(0)은 판정하지 않는다. 이 칸이 생기기 전 정책과 같다.
func TestTargetUnresponsiveOffWhenUnset(t *testing.T) {
	target := newUnresponsiveTarget(t)
	e, first := coreOpen(t, unresponsiveConfig(t, target, &coreRecorder{}, 0))
	sendHang(t, first, target)
	for i := 2; i <= 4; i++ {
		sendHang(t, beginTestCall(t, e, fmt.Sprintf("command-%d", i)), target)
	}
	if e.TargetUnresponsive() || e.Snapshot().TargetUnresponsive {
		t.Fatal("상한 0이면 판정하지 않아야 함")
	}
	if _, _, err := beginTestCall(t, e, "command-5").Do(context.Background(), coreRequest(t, "GET", target.server.URL+"/allowed")); err != nil || target.answered.Load() != 1 {
		t.Fatalf("상한 0이면 계속 보내야 함: %v answered=%d", err, target.answered.Load())
	}
}
