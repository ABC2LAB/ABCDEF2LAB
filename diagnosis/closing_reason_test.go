package diagnosis

import "testing"

// 실행 결과 마감 사유는 계약 §3.2의 값만 받는다. target_unresponsive는 2026-12-10에 더했다.
func TestRunResultClosingReasons(t *testing.T) {
	outcomes := IntentOutcomes{Done: 1, Incomplete: 1}
	for reason, want := range map[string]bool{
		"":                        true,
		ClosingBudgetLimited:      true,
		ClosingTargetUnresponsive: true,
		"time_limited":            false,
		"target_unresponsive ":    false,
	} {
		r := RunResult{Outcome: outcomes.Outcome(), ClosingReason: reason, IntentOutcomes: outcomes}
		if r.Valid() != want || ValidClosingReason(reason) != want {
			t.Fatalf("closing_reason=%q valid=%v want %v", reason, r.Valid(), want)
		}
	}
}
