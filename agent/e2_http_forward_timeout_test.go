package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/e2runner"
	"github.com/Autumn-27/artex/exploresandbox"
)

// 12/7 Qwen4 VAmPI intent 57: 정책이 허용했지만 전달 전에 끝난 명령(forward_not_attempted)이 Worker 전체를 멈췄다. 결과 불명
// 송신이 없고 드레인·감사가 끝났으면 그 명령만 실패하고, 같은 intent에서 다음 명령을 받는다.
func TestE2HTTPForwardNotAttemptedIsCommandFailure(t *testing.T) {
	notForwarded := func(termination string) e2runner.Result {
		result := completedE2WorkerResult()
		result.Trusted.Classification = e2runner.ClassificationForwardNotAttempted
		result.Trusted.Termination = termination
		result.Trusted.ProcessBashExited = termination == ""
		result.Trusted.ExitCode = 28
		result.Trusted.Call.Counts.Allowed = 1
		result.Trusted.Execution.AuditComplete = true
		return result
	}
	for _, termination := range []string{e2runner.TerminationTimeout, ""} {
		if e2HTTPRunnerFailed(e2runner.ErrUnavailable, notForwarded(termination)) {
			t.Fatalf("termination=%q: 전달 전에 끝난 명령을 runner 장애로 봄", termination)
		}
	}
	for name, change := range map[string]func(*e2runner.Result){
		"proxy-unavailable": func(r *e2runner.Result) { r.Trusted.Termination = e2runner.TerminationProxyUnavailable },
		// 프록시가 끊겨 셸이 스스로 끝나도 프록시 장애다(#1147 재상 봇 P3).
		"proxy-unavailable-bash-exited": func(r *e2runner.Result) {
			r.Trusted.Termination, r.Trusted.ProcessBashExited = e2runner.TerminationProxyUnavailable, true
		},
		"canceled": func(r *e2runner.Result) { r.Trusted.Termination = e2runner.TerminationCanceled },
		// 실행 중 취소: 러너는 종료 사유를 남기지 않고 셸 종료도 확인되지 않는다(#1147 이동찬 P2).
		"canceled-running": func(r *e2runner.Result) { r.Trusted.Termination, r.Trusted.ProcessBashExited = "", false },
		"bash-not-exited":  func(r *e2runner.Result) { r.Trusted.ProcessBashExited = false; r.Trusted.Termination = "" },
		"unknown-send":     func(r *e2runner.Result) { r.Trusted.Call.Counts.Unknown = 1 },
		"not-drained":      func(r *e2runner.Result) { r.Trusted.ProcessDrained = false },
		"proxy-open":       func(r *e2runner.Result) { r.Trusted.ProxyDrained = false },
		"call-open":        func(r *e2runner.Result) { r.Trusted.Call.Final = false },
		"audit-open":       func(r *e2runner.Result) { r.Trusted.Call.AuditComplete = false },
		"execution-audit":  func(r *e2runner.Result) { r.Trusted.Execution.AuditComplete = false },
		"not-final":        func(r *e2runner.Result) { r.Trusted.Final = false },
	} {
		result := notForwarded(e2runner.TerminationTimeout)
		change(&result)
		if !e2HTTPRunnerFailed(e2runner.ErrUnavailable, result) {
			t.Fatalf("%s: 닫히지 않았거나 장애로 끝난 미전달 명령을 그 명령의 실패로 봄", name)
		}
	}
	if !e2HTTPRunnerFailed(ErrE2HTTPResultUntrusted, notForwarded(e2runner.TerminationTimeout)) {
		t.Fatal("러너 결과를 믿을 수 없는 오류도 그 명령의 실패로 봄")
	}

	execution, _, _ := e2WorkerFixture(t)
	state := &e2HTTPToolState{}
	calls := 0
	tool := e2WorkerBashTool(t, execution, func(context.Context, string) (e2runner.Result, error) {
		calls++
		if calls == 1 {
			return notForwarded(e2runner.TerminationTimeout), e2runner.ErrUnavailable
		}
		result := completedE2WorkerResult()
		result.Trusted.Execution.AuditComplete = true
		return result, nil
	}, 2*time.Second, state)
	first, err := tool.Call(context.Background(), json.RawMessage(`{"command":"curl -s http://target/x"}`), nil)
	if err != nil || !first.IsError || state.halted || state.runnerFailed {
		t.Fatalf("첫 명령 err=%v isError=%v state=%+v", err, first.IsError, state)
	}
	second, err := tool.Call(context.Background(), json.RawMessage(`{"command":"curl -s http://target/x"}`), nil)
	if err != nil || second.IsError || calls != 2 || state.halted {
		t.Fatalf("다음 명령이 막힘 calls=%d err=%v isError=%v state=%+v", calls, err, second.IsError, state)
	}
	// 마지막 호출이 완료면 intent 결과도 완료다(중간 미전달은 남지 않는다).
	if got := state.classification(); got != "completed" {
		t.Fatalf("intent 결과=%q", got)
	}
}

// timeout_ms는 밀리초다. 1000보다 작으면 단위 실수로 보고 실행하지 않고 단위를 알려 준다(조용히 올리지 않는다).
func TestE2HTTPBashTimeoutBelowMinimumRejectedWithUnit(t *testing.T) {
	for _, ms := range []string{"1", "120", "999"} {
		if _, _, err := parseE2HTTPBash(json.RawMessage(`{"command":"true","timeout_ms":`+ms+`}`), 2*time.Second); err != errE2HTTPBashTimeoutTooSmall {
			t.Fatalf("timeout_ms %s: err=%v", ms, err)
		}
	}
	if _, timeout, err := parseE2HTTPBash(json.RawMessage(`{"command":"true","timeout_ms":1000}`), 2*time.Second); err != nil || timeout != time.Second {
		t.Fatalf("timeout_ms 1000: %v %v", timeout, err)
	}
	// 최솟값보다 작은 것과 다른 형식 오류는 섞지 않는다(0·음수·상한 초과는 지금처럼 형식 오류).
	for _, input := range []string{`{"command":"true","timeout_ms":0}`, `{"command":"true","timeout_ms":-5}`, `{"command":"true","timeout_ms":2001}`} {
		if _, _, err := parseE2HTTPBash(json.RawMessage(input), 2*time.Second); err != ErrE2HTTPBinding {
			t.Fatalf("%s: err=%v", input, err)
		}
	}

	execution, _, _ := e2WorkerFixture(t)
	state := &e2HTTPToolState{}
	calls := 0
	tool := e2WorkerBashTool(t, execution, func(context.Context, string) (e2runner.Result, error) {
		calls++
		return completedE2WorkerResult(), nil
	}, 2*time.Second, state)
	result, err := tool.Call(context.Background(), json.RawMessage(`{"command":"curl -s http://target/x","timeout_ms":120}`), nil)
	if err != nil || !result.IsError || calls != 0 || len(result.Content) != 1 ||
		result.Content[0].Text != "e2_http_bash_input_invalid: "+e2HTTPBashTimeoutHint {
		t.Fatalf("calls=%d err=%v result=%+v", calls, err, result)
	}
	// 입력 오류라 intent 결과를 정하지 않는다(C09).
	if got := state.classification(); got != "" || state.halted {
		t.Fatalf("입력 오류가 intent 결과를 바꿈: %q halted=%v", got, state.halted)
	}
	for _, text := range []string{e2HTTPSystemPrompt, e2HTTPBashTimeoutHint} {
		if !strings.Contains(text, "milliseconds") || !strings.Contains(text, "1000") {
			t.Fatalf("단위 안내 없음: %q", text)
		}
	}
	minimum := tool.InputSchema()["properties"].(map[string]any)["timeout_ms"].(map[string]any)["minimum"]
	if minimum != e2HTTPMinToolDuration.Milliseconds() || e2HTTPMinToolDuration != time.Second {
		t.Fatalf("스키마 최솟값=%v", minimum)
	}
}

// 탐색 Bash도 같은 입력 처리(parseE2HTTPBash)라 1000 미만이면 실행하지 않고 단위를 알려 준다(#1147 재상 봇 P3).
func TestExploreBashTimeoutBelowMinimumRejectedWithUnit(t *testing.T) {
	calls := 0
	tool := exploreBashTool(2*time.Second, func(context.Context, string, time.Duration) (exploresandbox.Result, error) {
		calls++
		return exploresandbox.Result{BashExited: true}, nil
	})
	result, err := tool.Call(context.Background(), json.RawMessage(`{"command":"curl -s http://target/x","timeout_ms":120}`), nil)
	if err != nil || !result.IsError || calls != 0 || len(result.Content) != 1 ||
		result.Content[0].Text != "exploration_bash_input_invalid: "+e2HTTPBashTimeoutHint {
		t.Fatalf("calls=%d err=%v result=%+v", calls, err, result)
	}
	if result, err = tool.Call(context.Background(), json.RawMessage(`{"command":"true","timeout_ms":1000}`), nil); err != nil || result.IsError || calls != 1 {
		t.Fatalf("timeout_ms 1000 calls=%d err=%v result=%+v", calls, err, result)
	}
	if minimum := tool.InputSchema()["properties"].(map[string]any)["timeout_ms"].(map[string]any)["minimum"]; minimum != e2HTTPMinToolDuration.Milliseconds() {
		t.Fatalf("스키마 최솟값=%v", minimum)
	}
}
