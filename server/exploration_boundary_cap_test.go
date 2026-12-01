package server

import (
	"context"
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
				// 상한에 닿은 마지막 요청을 경계가 세고 세션을 닫는다.
				reader.mu.Lock()
				reader.add("/read/last", diagnosisflow.SourceBrowserXHR, nil)
				reader.mu.Unlock()
				b.lease.stop(exploration.CapExhausted)
				stopped = true
			}
			return sequences(ctx, fb)
		}
		return host, err
	}
	result, err := server.RunExplorationPipeline(t.Context(), task, o)
	snapshot, _ := o.Workflow.Snapshot()
	if err != nil || result.Status != "PARTIAL" || result.Reason != "cap_exhausted" || snapshot.Stage != "diagnosing" || !snapshot.InitialCompleted {
		t.Fatal("boundary cap during a worker tool call was treated as an observation failure", err, result.Status, result.Reason, snapshot.Stage)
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
