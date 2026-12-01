package server

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/diagnosisflow"
	"github.com/Autumn-27/artex/exploration"
)

// 탐색 작업자의 도구 호출 도중 경계가 요청 상한에서 세션을 먼저 닫으면, 그 직후 관찰 싣기는 닫힌 세션을 읽지 못한다. 이것은
// 관찰 실패가 아니라 상한 마감이다: 탐색은 PARTIAL·cap_exhausted로 끝나고 진단으로 이어진다(2026-12-01 NodeGoat 2회차는 이
// 경합으로 탐색 boundary_unavailable → planning_exploration_failed였다).
func TestExplorationPipelineWorkerBoundaryCapContinuesToDiagnosis(t *testing.T) {
	server, task, o, b, browser, http, _ := pipelineFixture(t)
	audited, finalized := false, false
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
		reader := host.Reader.(*pipelinePrivateReader)
		sequences := host.Sequences
		stopped := false
		host.Sequences = func(ctx context.Context, fb diagnosisflow.ExplorationBinding) ([]uint64, error) {
			if http.navigate.Load() > 0 && !stopped {
				// 도구가 끝낸 두 관찰을 발견에 싣기 전에 경계가 상한으로 닫힌다.
				reader.mu.Lock()
				reader.add("/read/last-one", diagnosisflow.SourceBrowserXHR, nil)
				reader.add("/read/last-two", diagnosisflow.SourceBrowserXHR, nil)
				reader.mu.Unlock()
				b.lease.stop(exploration.CapExhausted)
				stopped = true
			}
			return sequences(ctx, fb)
		}
		finalize := host.Session.Finalize
		host.Session.Finalize = func(call context.Context, binding exploration.Binding) error {
			finalized = true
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
	for _, ep := range snapshot.Endpoints {
		if ep.Path == "/read/last-one" || ep.Path == "/read/last-two" {
			t.Fatalf("마감 후 관찰이 자동 진단 발견에 들어감: %+v", ep)
		}
	}
	if !result.Charge.Known || b.lease.closed() != 1 || browser.closes.Load() != 1 || http.deleted.Load() != 1 {
		t.Fatal("pipeline lost the confirmed charge or left exploration resources alive", result.Charge)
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
