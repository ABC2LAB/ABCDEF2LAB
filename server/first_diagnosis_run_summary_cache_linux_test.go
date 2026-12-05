package server

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/internal/diagnosticlog"
	"github.com/Autumn-27/artex/llmpolicy"
)

// 동찬님 #1128 P2: 준비·실행이 같은 정책 예산을 쓰면 실행 사용량은 준비 단계 스냅숏을 뺀 값이다. 캐시 읽기도 같이 빼야
// 실행 몫이 입력보다 커지지 않고(준비 input 100·cache 90, 실행 뒤 누계 120·100 → 실행 20·10), 회차 요약 사건이 진단 로그에
// 받아진다. 저장 회차 사용량(FirstDiagnosisModelUsage → executionModelUsage)도 실행 몫만이다.
func TestRunSummaryCacheReadsExcludePreparation(t *testing.T) {
	preparation := llmpolicy.OpenRouterUsage{Requests: 2, InputTokens: 100, CacheReadInputTokens: 90, OutputTokens: 4, CostMicros: 3}
	afterRun := llmpolicy.OpenRouterUsage{Requests: 5, InputTokens: 120, CacheReadInputTokens: 100, OutputTokens: 9, CostMicros: 8}
	got := executionModelUsage(afterRun, preparation)
	if got.Requests != 3 || got.InputTokens != 20 || got.CacheReadInputTokens != 10 || got.OutputTokens != 5 {
		t.Fatalf("execution usage %+v", got)
	}

	emit := func(model *llmpolicy.OpenRouterUsage) diagnosticlog.Event {
		t.Helper()
		l, err := diagnosticlog.Create(t.TempDir(), "run", 1, "run")
		if err != nil {
			t.Fatal(err)
		}
		ctx := diagnosticlog.With(t.Context(), l)
		stored, closed := true, true
		event := diagnosticlog.Event{Component: "supervisor", Event: "run_summary", TaskID: 1, RunRef: "run", Stage: "result_storage", Status: "succeeded", ResultStored: &stored, ExecutionClosed: &closed, ObservationComplete: &closed}
		setRunSummaryModelUsage(&event, model)
		if err := diagnosticlog.Emit(ctx, event); err != nil {
			t.Fatalf("run summary refused: %v", err)
		}
		if err := l.Close(); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(l.Path())
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			var e diagnosticlog.Event
			if json.Unmarshal([]byte(line), &e) != nil {
				t.Fatal("invalid JSONL")
			}
			if e.Event == "run_summary" {
				return e
			}
		}
		t.Fatal("run summary not written")
		return diagnosticlog.Event{}
	}
	e := emit(&got)
	if e.InputTokens != 20 || e.CacheReadInputTokens != 10 || e.UncachedInputTokens != 10 || e.Count != 3 {
		t.Fatalf("summary input %d cache %d uncached %d count %d", e.InputTokens, e.CacheReadInputTokens, e.UncachedInputTokens, e.Count)
	}
	// 계수가 어긋나 캐시 몫이 입력보다 커도 요약 사건은 남고 캐시 두 칸만 빈다.
	bad := llmpolicy.OpenRouterUsage{Requests: 3, InputTokens: 20, CacheReadInputTokens: 100}
	if e := emit(&bad); e.InputTokens != 20 || e.CacheReadInputTokens != 0 || e.UncachedInputTokens != 0 {
		t.Fatalf("inconsistent cache summary %+v", e)
	}
}
