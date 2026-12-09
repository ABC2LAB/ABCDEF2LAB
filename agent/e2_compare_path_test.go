package agent

import (
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
)

// 비교용 경로 칸(RequestComparePath)은 회차 끝 근거 고르기·기록 전용이다(이슈 #1214). 원본 진단 워커 모델 입력과 후보 근거
// 원문에는 실리지 않고, 회차 끝에 다시 읽는 신뢰 결과에는 그대로 남아야 한다.
func TestRequestComparePathStaysOutOfWorkerModelAndCandidateEvidence(t *testing.T) {
	execution, _, binding := e2WorkerFixture(t)
	const comparePath = "/orders/compare-only-marker"
	obs := e2proxy.HTTPObservation{Sequence: 1, AttemptRef: "compare-attempt", Method: "GET", Endpoint: "/orders/{resource}", Decision: "allowed",
		StatusCode: 200, ResponseComplete: true, ForwardAttempted: true, AuditComplete: true, ObservedAt: time.Now().UTC(),
		RequestComparePath: comparePath}
	result := e2runner.Result{ToolOutput: "synthetic", Trusted: e2runner.TrustedResult{Execution: execution.SnapshotForIntent(binding.IntentID),
		Final: true, ProcessBashExited: true, ProcessDrained: true, ProxyDrained: true, Classification: "completed",
		Call: e2proxy.CallResult{IntentID: binding.IntentID, CallRef: "compare-call", Final: true, AuditComplete: true,
			Observations: []e2proxy.HTTPObservation{obs}}}}
	encoded := encodeE2HTTPResult(result, false).Flatten()
	if strings.Contains(encoded, "request_compare_path") || strings.Contains(encoded, "compare-only-marker") {
		t.Fatalf("worker model result carries the compare path: %s", encoded)
	}
	if result.Trusted.Call.Observations[0].RequestComparePath != comparePath {
		t.Fatal("encoding must not modify the trusted result kept for finalization")
	}
	state := &e2HTTPToolState{}
	state.observeDiagnostic(execution, binding.IntentID, "synthetic fixture", result)
	saved := state.observations["compare-call"].Evidence
	if saved == "" || strings.Contains(saved, "request_compare_path") || strings.Contains(saved, "compare-only-marker") {
		t.Fatalf("candidate evidence carries the compare path: %q", saved)
	}
	if result.Trusted.Call.Observations[0].RequestComparePath != comparePath {
		t.Fatal("candidate evidence must not modify the trusted result kept for finalization")
	}
}
