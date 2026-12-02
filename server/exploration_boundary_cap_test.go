package server

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/diagnosisflow"
	"github.com/Autumn-27/artex/exploration"
)

// 탐색 작업자의 도구 호출 도중 경계가 요청 상한에서 세션을 먼저 닫으면, 그 직후 관찰 싣기는 닫힌 세션을 읽지 못한다. 이것은
// 관찰 실패가 아니라 상한 마감이다: 탐색은 PARTIAL·cap_exhausted로 끝나고 진단으로 이어진다(2026-12-01 NodeGoat 2회차는 이
// 경합으로 탐색 boundary_unavailable → planning_exploration_failed였다).
//
// 상한이 닫히기 전에 끝난 승인 대상 관찰(경계의 상한 마감 행)은 마감 때 같은 결속으로 다시 읽어 observed 발견으로 싣는다(#1049
// 후속, 사용자 결정 2026-12-01: #1038 뒤로 거의 모든 회차가 상한에 닿아 매번 마지막 관찰이 진단에서 빠졌다). 같은 경로면 기존
// 발견에 합치고, 마감 뒤에 끝난 요청은 싣지 않는다. 흐름 탐색 수는 실은 만큼 늘고(경계 수와 맞춤) 예산에 쓰는 경계 몫은 그대로다.
func TestExplorationPipelineWorkerBoundaryCapContinuesToDiagnosis(t *testing.T) {
	// variant: none(상한 마감 순번 통로 없음, 지금 동작), with(통로 있음), error(통로가 실패), paused(통로 있음 + 상한 직전 일시정지),
	// slow(순번 조회가 문맥이 끝날 때까지 멈춤), late(문맥이 끝난 뒤에야 순번을 돌려줘 관찰 저장이 다 쓴 시간 위에서 돎).
	run := func(t *testing.T, variant string) (diagnosisflow.Snapshot, ExplorationPipelineResult) {
		server, task, o, b, browser, http, _ := pipelineFixture(t)
		audited, finalized := false, false
		var capDeadline, finalizeDeadline time.Time
		o.RecordCapClose = func(context.Context) {
			if audited || finalized {
				t.Error("종료 기록을 중복 호출했거나 마감 순서가 바뀜")
			}
			audited = true
		}
		factory := o.OpenHost
		o.OpenHost = func(ctx context.Context, binding exploration.Binding, w *agent.Worker) (ExplorationPipelineHost, error) {
			host, err := factory(ctx, binding, w)
			// 상태 조회가 먼저 닫힘을 보는 길(원래도 cap_exhausted)과 섞이지 않게 조회 간격을 늘린다.
			host.Session.StatusInterval = time.Second
			if variant == "slow" || variant == "late" {
				// 마감 몫을 짧게 해서 멈춘 순번 조회가 Finalize 몫을 다 쓰는지 빨리 본다(#1063 이동찬 P2).
				host.Session.CloseTimeout = 2 * time.Second
			}
			reader := host.Reader.(*pipelinePrivateReader)
			sequences := host.Sequences
			stopped := false
			var capClose []uint64
			host.Sequences = func(ctx context.Context, fb diagnosisflow.ExplorationBinding) ([]uint64, error) {
				if http.navigate.Load() > 0 && !stopped {
					if variant == "paused" {
						// 운영자가 탐색 중에 멈춰 둔 채 상한에 닿는 경우(#1063 재상 봇 P2). 마감은 일시정지를 기다리지 않는다.
						snap, err := o.Workflow.Snapshot()
						if err != nil {
							t.Fatal(err)
						}
						if _, err := o.Workflow.Command(ctx, "ARTEX", "pause", "pause-before-cap", snap.Revision, nil); err != nil {
							t.Fatal(err)
						}
					}
					// 도구가 끝낸 관찰 셋을 발견에 싣기 전에 경계가 상한으로 닫힌다. 셋째는 이미 발견에 있는 경로다(합침).
					// 닫힌 뒤에 끝난 요청(after-close)은 상한 마감 행에 없다.
					reader.mu.Lock()
					// 넷째는 검증에 걸리는 관찰(모르는 출처)이다: 그것만 빠지고 뒤 순번은 실린다.
					capClose = append(capClose, reader.add("/read/last-one", diagnosisflow.SourceBrowserXHR, nil),
						reader.add("/read/last-two", diagnosisflow.SourceBrowserXHR, nil), reader.add("/read/item", diagnosisflow.SourceBrowserXHR, nil))
					bad := reader.add("/read/bad-source", diagnosisflow.SourceBrowserXHR, nil)
					row := reader.rows[bad]
					row.Source = "unknown_source"
					reader.rows[bad] = row
					capClose = append(capClose, bad, reader.add("/read/after-bad", diagnosisflow.SourceBrowserXHR, nil))
					// 순번 1은 크롤이 이미 실은 관찰이다(흐름 커서 안). 다시 싣지 않고 건너뛴다(다시 싣으면 순번 충돌로 뒤가 빠진다).
					capClose = append(capClose, 1)
					b.lease.stop(exploration.CapExhausted)
					reader.add("/read/after-close", diagnosisflow.SourceBrowserXHR, nil)
					reader.mu.Unlock()
					stopped = true
				}
				return sequences(ctx, fb)
			}
			switch variant {
			case "error":
				host.CapCloseSequences = func(context.Context, diagnosisflow.ExplorationBinding) ([]uint64, error) {
					return nil, diagnosisflow.ErrUnavailable
				}
			case "with", "paused":
				host.CapCloseSequences = func(_ context.Context, fb diagnosisflow.ExplorationBinding) ([]uint64, error) {
					if fb != reader.binding {
						return nil, diagnosisflow.ErrExplorationBinding
					}
					return append([]uint64(nil), capClose...), nil
				}
			case "slow", "late":
				host.CapCloseSequences = func(ctx context.Context, _ diagnosisflow.ExplorationBinding) ([]uint64, error) {
					capDeadline, _ = ctx.Deadline()
					<-ctx.Done()
					if variant == "slow" {
						return nil, ctx.Err()
					}
					return append([]uint64(nil), capClose...), nil
				}
			}
			finalize := host.Session.Finalize
			host.Session.Finalize = func(call context.Context, binding exploration.Binding) error {
				finalized = true
				finalizeDeadline, _ = call.Deadline()
				if !audited {
					t.Error("종료 기록을 비우기 전에 마감함")
				}
				if finalize != nil {
					return finalize(call, binding)
				}
				return nil
			}
			return host, err
		}
		result, err := server.RunExplorationPipeline(t.Context(), task, o)
		snapshot, _ := o.Workflow.Snapshot()
		if err != nil || result.Status != "PARTIAL" || result.Reason != "cap_exhausted" || snapshot.Stage != "diagnosing" || !snapshot.InitialCompleted {
			t.Fatal("boundary cap during a worker tool call was treated as an observation failure", err, result.Status, result.Reason, snapshot.Stage)
		}
		if !audited || !finalized {
			t.Fatal("운영자 종료 기록 또는 마감 누락")
		}
		if variant == "slow" || variant == "late" {
			// 상한 마감 관찰 싣기는 Finalize 몫의 앞 절반에서 끝나야 흐름 마감 몫이 남는다.
			if capDeadline.IsZero() || finalizeDeadline.IsZero() || !capDeadline.Before(finalizeDeadline) {
				t.Fatalf("상한 마감 관찰 싣기 기한 %v가 마감 기한 %v 앞이 아님", capDeadline, finalizeDeadline)
			}
		}
		if !result.Charge.Known || b.lease.closed() != 1 || browser.closes.Load() != 1 || http.deleted.Load() != 1 {
			t.Fatal("pipeline lost the confirmed charge or left exploration resources alive", result.Charge)
		}
		return snapshot, result
	}
	count := func(s diagnosisflow.Snapshot, path string) (n int, observed bool) {
		for _, ep := range s.Endpoints {
			if ep.Path == path {
				n++
				observed = ep.DiscoveryConfidence == "observed"
			}
		}
		return n, observed
	}
	without, withoutResult := run(t, "none")
	with, withResult := run(t, "with")
	failing, _ := run(t, "error")
	// 일시정지 중 상한 마감: 이 PR 전처럼 PARTIAL·cap_exhausted로 진단에 넘어가고(run이 확인), 상한 직전 관찰은 싣지 않는다.
	paused, pausedResult := run(t, "paused")
	// 순번 조회가 멈추거나 늦어 상한 마감 관찰 싣기가 제 몫을 다 써도 흐름 마감은 남은 몫으로 끝나 PARTIAL·cap_exhausted로
	// 진단에 넘어간다(run이 확인). 늦게 받은 순번은 이미 끝난 문맥이라 싣지 않는다.
	slow, slowResult := run(t, "slow")
	late, lateResult := run(t, "late")
	if slowResult.Charge != withoutResult.Charge || lateResult.Charge != withoutResult.Charge {
		t.Fatalf("늦은 상한 마감에서 경계 몫이 바뀜: %+v %+v", slowResult.Charge, lateResult.Charge)
	}
	if pausedResult.Charge != withoutResult.Charge {
		t.Fatalf("일시정지 마감에서 경계 몫이 바뀜: %+v", pausedResult.Charge)
	}
	for _, path := range []string{"/read/last-one", "/read/last-two", "/read/after-bad"} {
		if n, _ := count(failing, path); n != 0 {
			t.Fatalf("상한 마감 순번을 못 읽었는데 %s가 발견에 들어감", path)
		}
		if n, _ := count(paused, path); n != 0 {
			t.Fatalf("일시정지 중 마감에서 %s를 실음", path)
		}
		if n, _ := count(slow, path); n != 0 {
			t.Fatalf("멈춘 순번 조회 뒤 %s가 발견에 들어감", path)
		}
		if n, _ := count(late, path); n != 0 {
			t.Fatalf("시간이 끝난 뒤 받은 순번 %s를 실음", path)
		}
		if n, _ := count(without, path); n != 0 {
			t.Fatalf("상한 마감 순번 없이 %s가 발견에 들어감", path)
		}
		if n, observed := count(with, path); n != 1 || !observed {
			t.Fatalf("상한 직전 관찰 %s: 발견 %d개 observed=%v", path, n, observed)
		}
	}
	// 크롤이 먼저 실은 경로와 같은 관찰은 그 발견에 합친다(겹친 줄 없음).
	if before, _ := count(without, "/read/item"); before != 1 {
		t.Fatalf("고정 회차 전제: /read/item 발견 %d개", before)
	}
	if n, observed := count(with, "/read/item"); n != 1 || !observed {
		t.Fatalf("이미 있는 경로가 겹침: %d개 observed=%v", n, observed)
	}
	if n, _ := count(with, "/read/after-close"); n != 0 {
		t.Fatal("마감 뒤에 끝난 요청이 발견에 들어감")
	}
	if n, _ := count(with, "/read/bad-source"); n != 0 {
		t.Fatal("검증에 걸린 관찰이 발견에 들어감")
	}
	// 흐름 화면의 탐색 수는 실제로 보낸 요청이라 실은 관찰만큼 늘어 경계 수와 맞는다(사용자 결정 2026-12-01): last-one·
	// last-two·item(합침)·after-bad 넷. 검증에 걸린 관찰과 이미 실은 순번은 세지 않는다. 예산·요청 상한은 흐름 수가 아니라 경계
	// 몫(Charge → E2HTTPRuntime.diagnosisAllowanceLocked)으로 계산하므로 그대로다.
	if with.Counts.ExplorationRequests != without.Counts.ExplorationRequests+4 {
		t.Fatalf("흐름 탐색 수: %d→%d, 기대 +4", without.Counts.ExplorationRequests, with.Counts.ExplorationRequests)
	}
	if withResult.Charge != withoutResult.Charge || !withResult.Charge.Known {
		t.Fatalf("예산 계산에 쓰는 경계 몫이 바뀜: %+v→%+v", withoutResult.Charge, withResult.Charge)
	}
}

// 모델이 스스로 끝냈는데 경계가 이미 상한으로 닫혀 있으면 상한 마감으로 남긴다. 닫힌 세션은 관찰 싣기가 읽지 못하므로,
// 그대로 두면 마감(Finalize)이 남은 관찰을 싣다 실패한다.
func TestExplorationSessionCloseAdoptsBoundaryCap(t *testing.T) {
	for _, reason := range []exploration.Reason{exploration.Completed, exploration.ModelError, exploration.RuntimeUnavailable} {
		t.Run(string(reason), func(t *testing.T) {
			o, b, _, _, _ := explorationSessionFixture(t, exploration.BrowserToolNames())
			// 상태 조회가 먼저 닫힘을 보지 않게 한다.
			o.StatusInterval = time.Second
			var session *ExplorationSession
			var seen exploration.Reason
			o.Finalize = func(context.Context, exploration.Binding) error {
				seen = session.ClosedReason()
				return nil
			}
			var err error
			session, err = OpenExplorationSession(t.Context(), o)
			if err != nil {
				t.Fatal(err)
			}
			b.lease.stop(exploration.CapExhausted)
			if err := session.Close(t.Context(), reason); err != nil {
				t.Fatal(err)
			}
			if seen != exploration.CapExhausted || session.ClosedReason() != exploration.CapExhausted {
				t.Fatalf("closed as %s (finalize saw %s), want cap_exhausted", session.ClosedReason(), seen)
			}
		})
	}
	// 경계가 다른 사유로 닫혔거나 아직 열려 있으면 요청한 사유 그대로다.
	o, b, _, _, _ := explorationSessionFixture(t, exploration.BrowserToolNames())
	o.StatusInterval = time.Second
	session, err := OpenExplorationSession(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	b.lease.stop(exploration.TargetEnded)
	if err := session.Close(t.Context(), exploration.Completed); err != nil || session.ClosedReason() != exploration.Completed {
		t.Fatalf("non-cap boundary close was relabeled: %s err=%v", session.ClosedReason(), err)
	}
}

// 가상 시계로 잠금 대기와 상한 종료 기록이 받는 몫, 마지막 정리 단계의 공통 마감 시각을 확인한다.
func TestExplorationSessionCapCloseTimeBudget(t *testing.T) {
	for _, tc := range []struct {
		reason exploration.Reason
		steps  int
	}{
		{exploration.Completed, 8},    // 경계 상한 재확인과 종료 기록을 모두 거친다.
		{exploration.CapExhausted, 7}, // 이미 상한이 확인됐으면 재확인을 건너뛴다.
	} {
		t.Run(string(tc.reason), func(t *testing.T) {
			o, boundary, browser, _, _ := explorationSessionFixture(t, nil)
			boundary.lease.stop(exploration.CapExhausted)
			synctest.Test(t, func(t *testing.T) {
				const timeout = 84 * time.Millisecond
				start := time.Now()
				end := start.Add(timeout)
				share := timeout / time.Duration(tc.steps)
				o.CloseTimeout = timeout
				audited, finalized := false, false
				o.RecordCapClose = func(ctx context.Context) {
					audited = true
					deadline, ok := ctx.Deadline()
					if !ok || !time.Now().Equal(start.Add(share)) || !deadline.Equal(time.Now().Add(share)) {
						t.Errorf("잠금 대기 %v, 종료 기록 몫 %v, 각 단계의 예상 몫 %v", time.Since(start), time.Until(deadline), share)
					}
					// 디스크 작업이 늦게 돌아와 전체 마감까지 한 틱만 남은 상황이다.
					time.Sleep(time.Until(end) - time.Millisecond)
				}
				o.Finalize = func(ctx context.Context, _ exploration.Binding) error {
					finalized = true
					if deadline, ok := ctx.Deadline(); !ok || !deadline.Equal(end) {
						t.Errorf("마감 시각 %v, 예상 %v", deadline, end)
					}
					<-ctx.Done()
					return ctx.Err()
				}
				s := &ExplorationSession{options: o, boundary: boundary.lease, browser: browser, finalizeReady: true, cancel: func() {}, done: make(chan struct{})}
				s.switchMu.RLock()
				defer s.switchMu.RUnlock()
				parent, cancel := context.WithCancel(t.Context())
				cancel()
				if err := s.Close(parent, tc.reason); !errors.Is(err, ErrExplorationClosure) || !time.Now().Equal(end) {
					t.Fatalf("종료 소요 시간 %v, 예상 %v, 오류 %v", time.Since(start), timeout, err)
				}
				if !audited || !finalized || boundary.lease.closed() != 1 || browser.closes.Load() != 1 {
					t.Fatal("상한 마감 중 운영자 기록 또는 자원 정리가 빠짐")
				}
			})
		})
	}
}

// readableClosedReader는 경계가 닫힌 뒤에도 세션을 읽는 reader다(닫힌 세션도 다음 세션 전까지 읽게 하는 수정 뒤의 모양).
type readableClosedReader struct{ *pipelinePrivateReader }

func (r readableClosedReader) Session(context.Context) (diagnosisflow.ExplorationBinding, error) {
	return r.binding, nil
}

// failingReader는 표시가 서면 세션을 못 읽는 reader다(경계는 열려 있는데 사적 자료 채널이 끊긴 경우).
type failingReader struct {
	*pipelinePrivateReader
	fail *atomic.Bool
}

func (r failingReader) Session(ctx context.Context) (diagnosisflow.ExplorationBinding, error) {
	if r.fail.Load() {
		return diagnosisflow.ExplorationBinding{}, diagnosisflow.ErrExplorationClosed
	}
	return r.pipelinePrivateReader.Session(ctx)
}

// 경계가 상한으로 닫히는 같은 경합에서도, 닫힌 세션을 못 읽은 실패가 아니면 관찰 오류로 남는다(#1039 이동찬 리뷰 P2):
// 순번 0(결속 오류)과, 세션은 읽히는데 관찰 검증이 실패하는 경우를 상한 마감으로 덮지 않는다. 세션을 못 읽었어도 경계가
// 상한으로 닫힌 것이 아니면(경계는 열려 있음) 관찰 오류다.
func TestExplorationPipelineBoundaryCapDoesNotHideObservationErrors(t *testing.T) {
	for _, mode := range []string{"zero-sequence", "invalid-observation", "reader-error-boundary-open"} {
		t.Run(mode, func(t *testing.T) {
			server, task, o, b, _, http, _ := pipelineFixture(t)
			factory := o.OpenHost
			o.OpenHost = func(ctx context.Context, binding exploration.Binding, w *agent.Worker) (ExplorationPipelineHost, error) {
				host, err := factory(ctx, binding, w)
				host.Session.StatusInterval = time.Second
				reader := host.Reader.(*pipelinePrivateReader)
				var fail atomic.Bool
				switch mode {
				case "invalid-observation":
					host.Reader = readableClosedReader{reader}
				case "reader-error-boundary-open":
					host.Reader = failingReader{reader, &fail}
				}
				sequences := host.Sequences
				stopped := false
				host.Sequences = func(ctx context.Context, fb diagnosisflow.ExplorationBinding) ([]uint64, error) {
					if http.navigate.Load() == 0 || stopped {
						return sequences(ctx, fb)
					}
					stopped = true
					reader.mu.Lock()
					seq := reader.add("/read/last", diagnosisflow.SourceBrowserXHR, nil)
					if mode == "invalid-observation" {
						row := reader.rows[seq]
						row.Method = "DELETE"
						reader.rows[seq] = row
					}
					reader.mu.Unlock()
					if mode == "reader-error-boundary-open" {
						fail.Store(true)
					} else {
						b.lease.stop(exploration.CapExhausted)
					}
					seqs, err := sequences(ctx, fb)
					if mode == "zero-sequence" {
						seqs = append(seqs, 0)
					}
					return seqs, err
				}
				return host, err
			}
			_, err := server.RunExplorationPipeline(t.Context(), task, o)
			if !errors.Is(err, ErrExplorationObservation) {
				t.Fatal("observation error was hidden as a boundary cap close", err)
			}
		})
	}
}
