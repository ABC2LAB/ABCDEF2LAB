package server

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/diagnosisflow"
	"github.com/Autumn-27/artex/exploration"
	"github.com/Autumn-27/artex/internal/diagnosticlog"
)

// aheadObservationReader는 경계가 찍은 관찰 시각이 읽는 쪽 벽시계보다 뒤인 호스트를 흉내 낸다(경계가 찍은 직후 벽시계가
// 뒤로 간 경우). 같은 순번은 다시 읽어도 같은 시각이다.
type aheadObservationReader struct {
	diagnosisflow.ExplorationReader
	ahead time.Duration
}

func (r aheadObservationReader) ReadObservation(ctx context.Context, b diagnosisflow.ExplorationBinding, seq uint64) (diagnosisflow.ExplorationObservation, error) {
	o, err := r.ExplorationReader.ReadObservation(ctx, b, seq)
	o.At = o.At.Add(r.ahead)
	return o, err
}

// 결정안 docs/exploration-observation-failure-decision.md §5 시험 9: 관찰 시각이 읽는 때보다 뒤인 관찰이 끼어도 탐색이 실패로
// 끝나지 않고 진단 단계로 넘어간다. 2026-12-07 VAmPI 회차는 호스트 벽시계가 뒤로 가서 1초 넘게 미래가 된 관찰 하나로 탐색이
// 38초 만에 planning_exploration_failed였다. 크롤 관찰과 작업자 도구 관찰 모두 실리고, 어긋난 크기가 진단 로그에 남는다.
func TestExplorationPipelineLoadsObservationsStampedAheadOfHostClock(t *testing.T) {
	const ahead = 10 * time.Minute
	server, task, o, _, _, _, _ := pipelineFixture(t)
	factory := o.OpenHost
	o.OpenHost = func(ctx context.Context, binding exploration.Binding, w *agent.Worker) (ExplorationPipelineHost, error) {
		host, err := factory(ctx, binding, w)
		host.Reader = aheadObservationReader{ExplorationReader: host.Reader, ahead: ahead}
		return host, err
	}
	log, err := diagnosticlog.Create(t.TempDir(), "run", 0, o.Binding.RunRef)
	if err != nil {
		t.Fatal(err)
	}
	result, err := server.RunExplorationPipeline(diagnosticlog.With(t.Context(), log), task, o)
	snapshot, _ := o.Workflow.Snapshot()
	if err != nil || result.Status != "COMPLETED" || result.Reason != "completed" || snapshot.Stage != "diagnosing" || !snapshot.InitialCompleted || snapshot.Counts.ExplorationRequests != 3 {
		t.Fatal("미래 시각 관찰로 탐색이 끝까지 가지 못함", err, result.Status, result.Reason, snapshot.Stage, snapshot.Counts)
	}
	observed := 0
	for _, fact := range o.Workflow.DiscoveryInventory() {
		if fact.Confidence != "observed" {
			continue
		}
		observed++
		// 관찰 시각은 경계가 찍은 값 그대로(읽은 때보다 뒤)이고, 처음 본 때만 읽은 시각이다.
		if !fact.At.After(time.Now().Add(ahead/2)) || !fact.FirstAt.Before(time.Now().Add(ahead/2)) {
			t.Fatal("관찰 시각·처음 본 때", fact.At, fact.FirstAt)
		}
	}
	if observed != 3 {
		t.Fatal("미래 시각 관찰이 발견 목록에 실리지 않음", observed)
	}
	if err := log.Close(); err != nil || log.Err() != nil || log.Incomplete() {
		t.Fatalf("진단 로그 상태: close=%v err=%v incomplete=%v", err, log.Err(), log.Incomplete())
	}
	raw, err := os.ReadFile(log.Path())
	if err != nil {
		t.Fatal(err)
	}
	noted := 0
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var e diagnosticlog.Event
		if json.Unmarshal([]byte(line), &e) != nil {
			t.Fatal("진단 로그 줄이 JSON이 아님")
		}
		if e.Event != "exploration_observation_checked" {
			continue
		}
		// 어긋난 크기는 밀리초다. 시험이 도는 동안 흐른 시간만큼만 줄어든다.
		if e.ReasonCode != "observation_time_ahead" || e.Component != "server" || e.Stage != "exploration" || e.Status != "completed" || e.Level != "WARN" ||
			e.DurationMS > ahead.Milliseconds() || e.DurationMS < (ahead-time.Minute).Milliseconds() {
			t.Fatalf("exploration_observation_checked 줄: %+v", e)
		}
		noted++
	}
	if noted != 3 {
		t.Fatalf("시계 어긋남 기록 %d건, 기대 3건(크롤 2·작업자 도구 1)", noted)
	}
}
