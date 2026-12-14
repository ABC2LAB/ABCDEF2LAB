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
	if noted := timeAheadNotes(t, log, ahead); noted != 3 {
		t.Fatalf("시계 어긋남 기록 %d건, 기대 3건(크롤 2·작업자 도구 1)", noted)
	}
}

// 상한 마감 뒤 싣는 관찰도 미래 시각이면 그대로 싣고, 어긋난 크기를 회차 진단 로그에 남긴다. 마감은 세션 닫기가 새 문맥으로
// 부르므로 회차의 관측기를 따로 넘겨야 기록이 남는다.
func TestExplorationPipelineCapCloseObservationAheadOfHostClockIsLogged(t *testing.T) {
	const ahead = 10 * time.Minute
	server, task, o, b, _, http, _ := pipelineFixture(t)
	o.RecordCapClose = func(context.Context) {}
	factory := o.OpenHost
	o.OpenHost = func(ctx context.Context, binding exploration.Binding, w *agent.Worker) (ExplorationPipelineHost, error) {
		host, err := factory(ctx, binding, w)
		// 상태 조회가 먼저 닫힘을 보는 길과 섞이지 않게 조회 간격을 늘린다.
		host.Session.StatusInterval = time.Second
		// 경쟁 상태 검증과 무관한 정리 단계가 CI race 부하로 시간 초과되지 않게 한다.
		host.Session.CloseTimeout = 5 * time.Second
		reader := host.Reader.(*pipelinePrivateReader)
		sequences := host.Sequences
		stopped := false
		var capClose []uint64
		host.Sequences = func(ctx context.Context, fb diagnosisflow.ExplorationBinding) ([]uint64, error) {
			if http.navigate.Load() > 0 && !stopped {
				// 도구가 끝낸 관찰 하나를 발견에 싣기 전에 경계가 상한으로 닫힌다.
				reader.mu.Lock()
				capClose = append(capClose, reader.add("/read/last-one", diagnosisflow.SourceBrowserXHR, nil))
				b.lease.stop(exploration.CapExhausted)
				reader.mu.Unlock()
				stopped = true
			}
			return sequences(ctx, fb)
		}
		host.CapCloseSequences = func(context.Context, diagnosisflow.ExplorationBinding) ([]uint64, error) {
			return append([]uint64(nil), capClose...), nil
		}
		host.Reader = aheadObservationReader{ExplorationReader: reader, ahead: ahead}
		return host, err
	}
	log, err := diagnosticlog.Create(t.TempDir(), "run", 0, o.Binding.RunRef)
	if err != nil {
		t.Fatal(err)
	}
	result, err := server.RunExplorationPipeline(diagnosticlog.With(t.Context(), log), task, o)
	snapshot, _ := o.Workflow.Snapshot()
	if err != nil || result.Status != "PARTIAL" || result.Reason != "cap_exhausted" || snapshot.Stage != "diagnosing" {
		t.Fatal("상한 마감이 진단으로 넘어가지 않음", err, result.Status, result.Reason, snapshot.Stage)
	}
	loaded := false
	for _, fact := range o.Workflow.DiscoveryInventory() {
		if fact.Path == "/read/last-one" {
			loaded = fact.Confidence == "observed" && fact.At.After(time.Now().Add(ahead/2)) && fact.FirstAt.Before(time.Now().Add(ahead/2))
		}
	}
	if !loaded {
		t.Fatal("상한 마감 뒤 미래 시각 관찰이 원래 시각으로 실리지 않음")
	}
	if noted := timeAheadNotes(t, log, ahead); noted != 3 {
		t.Fatalf("시계 어긋남 기록 %d건, 기대 3건(크롤 2·상한 마감 1)", noted)
	}
}

// timeAheadNotes는 진단 로그를 닫고 시계 어긋남 기록(exploration_observation_checked) 수를 센다.
func timeAheadNotes(t *testing.T, log *diagnosticlog.Logger, ahead time.Duration) int {
	t.Helper()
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
		// 어긋난 크기는 밀리초다. 시험이 도는 동안 흐른 시간이나 벽시계 보정만큼만 달라진다.
		if e.ReasonCode != "observation_time_ahead" || e.Component != "server" || e.Stage != "exploration" || e.Status != "completed" || e.Level != "WARN" ||
			e.DurationMS > (ahead+time.Minute).Milliseconds() || e.DurationMS < (ahead-time.Minute).Milliseconds() {
			t.Fatalf("exploration_observation_checked 줄: %+v", e)
		}
		noted++
	}
	return noted
}
