//go:build linux

package diagnosisflow

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/internal/diagnosticlog"
)

// 관찰 하나에 남긴 사유 코드는 진단 로그에도 남는다(결정안 docs/exploration-observation-failure-decision.md §3). 건너뛴 관찰은
// 사유 코드만, 미래 시각 관찰은 어긋난 크기(관찰 시각 − 읽은 시각, 밀리초 올림)와 함께 한 번씩이다. 정상 관찰·다시 읽은 순번·
// 형식 밖 경로 건너뛰기(2026-11-26)·범위 밖 관찰 오류에는 남기지 않는다.
func TestObservationReasonsReachDiagnosticLog(t *testing.T) {
	c, _, r, b := explorationFixture(t, Manual)
	log, err := diagnosticlog.Create(t.TempDir(), "run", 1, "run-owned")
	if err != nil {
		t.Fatal(err)
	}
	ctx := diagnosticlog.With(t.Context(), log)
	change := func(seq uint64, path string, edit func(*ExplorationObservation)) ExplorationObservation {
		o := observationFor(b, seq, path)
		if edit != nil {
			edit(&o)
		}
		r.rows[seq] = o
		return o
	}
	change(1, "/read/normal", nil)
	change(2, "/read/no-time", func(o *ExplorationObservation) { o.At = time.Time{} })
	change(3, "/read/denied", func(o *ExplorationObservation) { o.Forwarded = false })
	change(4, "/read/source", func(o *ExplorationObservation) { o.Source = "model" })
	change(5, "/read/api/*", nil)
	for seq := uint64(1); seq <= 5; seq++ {
		if _, err := c.ReportObserved(ctx, b, seq); err != nil {
			t.Fatal(seq, err)
		}
	}
	// 같은 순번을 다시 읽어도 사유를 두 번 남기지 않는다.
	if n, err := c.ReportObserved(ctx, b, 5); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	// 읽은 때를 정해 주려고 싣기 함수를 직접 부른다: 어긋난 크기는 밀리초로 올림한다.
	for i, ahead := range []time.Duration{1035*time.Millisecond + 300*time.Microsecond, 2 * time.Millisecond, time.Nanosecond} {
		seq := uint64(6 + i)
		o := observationFor(b, seq, "/read/ahead")
		c.mu.Lock()
		_, err := c.recordObservedLocked(ctx, b, seq, observationRead{o: o, readAt: o.At.Add(-ahead)})
		c.mu.Unlock()
		if err != nil {
			t.Fatal(seq, err)
		}
	}
	// 범위 밖 관찰은 모양이 틀렸어도 관찰 오류이고 사유를 남기지 않는다.
	change(9, "/other", func(o *ExplorationObservation) { o.Source = "model" })
	if _, err := c.ReportObserved(ctx, b, 9); !errors.Is(err, ErrExplorationObservation) {
		t.Fatal("범위 밖 관찰", err)
	}
	if err := log.Close(); err != nil || log.Err() != nil || log.Incomplete() {
		t.Fatalf("진단 로그 상태: close=%v err=%v incomplete=%v", err, log.Err(), log.Incomplete())
	}
	raw, err := os.ReadFile(log.Path())
	if err != nil {
		t.Fatal(err)
	}
	type note struct {
		reason string
		ms     int64
	}
	var got []note
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var e diagnosticlog.Event
		if json.Unmarshal([]byte(line), &e) != nil {
			t.Fatal("진단 로그 줄이 JSON이 아님")
		}
		if e.Event != "exploration_observation_checked" {
			continue
		}
		if e.Component != "server" || e.Stage != "exploration" || e.Status != "completed" || e.Level != "WARN" || e.TaskID != 1 {
			t.Fatalf("exploration_observation_checked 줄: %+v", e)
		}
		got = append(got, note{e.ReasonCode, e.DurationMS})
	}
	want := []note{{ObservationTimeMissing, 0}, {ObservationNotForwarded, 0}, {ObservationShapeInvalid, 0}, {ObservationTimeAhead, 1036}, {ObservationTimeAhead, 2}, {ObservationTimeAhead, 1}}
	if len(got) != len(want) {
		t.Fatalf("사유 기록 %v, 기대 %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("사유 기록 %d번째 %v, 기대 %v (전체 %v)", i, got[i], want[i], got)
		}
	}
}
