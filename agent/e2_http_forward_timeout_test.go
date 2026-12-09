package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/e2runner"
	"github.com/Autumn-27/artex/exploresandbox"
	actool "github.com/Autumn-27/norma/tool"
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
	// 최솟값보다 작은 것과 다른 형식 오류는 섞지 않는다(0·음수는 지금처럼 형식 오류. 상한 초과는 아래 상한 줄임 시험).
	for _, input := range []string{`{"command":"true","timeout_ms":0}`, `{"command":"true","timeout_ms":-5}`} {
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

// 진단 Worker의 남은 시간이나 탐색 설치 상한이 1초 미만이면 timeout_ms에 유효한 스키마 값이 없다.
func TestE2HTTPBashTimeoutBelowSchemaMinimum(t *testing.T) {
	const short = 500 * time.Millisecond
	input := json.RawMessage(`{"command":"true","timeout_ms":180000}`)
	if _, timeout, err := parseE2HTTPBash(input, short); err != nil || timeout != short {
		t.Fatalf("짧은 상한으로 줄임: timeout=%v err=%v", timeout, err)
	}
	if _, timeout, err := parseE2HTTPBash(json.RawMessage(`{"command":"true"}`), short); err != nil || timeout != short {
		t.Fatalf("짧은 상한 생략: timeout=%v err=%v", timeout, err)
	}
	if _, _, err := parseE2HTTPBash(input, 0); err != ErrE2HTTPBinding {
		t.Fatalf("0 상한: err=%v", err)
	}

	execution, _, _ := e2WorkerFixture(t)
	diagnostic := e2WorkerBashTool(t, execution, func(context.Context, string) (e2runner.Result, error) {
		return completedE2WorkerResult(), nil
	}, short, &e2HTTPToolState{})
	explore := exploreBashTool(short, func(context.Context, string, time.Duration) (exploresandbox.Result, error) {
		return exploresandbox.Result{BashExited: true}, nil
	})
	for _, tool := range []actool.CoreTool{diagnostic, explore} {
		if _, ok := tool.InputSchema()["properties"].(map[string]any)["timeout_ms"]; ok {
			t.Errorf("짧은 상한의 스키마에 유효하지 않은 timeout_ms가 있음: %s", tool.Name())
		}
		if !strings.Contains(tool.Prompt(), "omit timeout_ms") {
			t.Errorf("짧은 상한 안내 없음: %s", tool.Name())
		}
	}
}

// 설치 상한보다 긴 timeout_ms는 거절하지 않고 상한으로 줄여 실행한다(2026-12-09 crAPI 탐색: 180000을 입력 오류로 9번 거절).
// 상한 자체는 그대로다. 아주 큰 값도 곱셈 넘침 없이 상한이 된다.
func TestE2HTTPBashTimeoutAboveHostLimitRunsWithHostLimit(t *testing.T) {
	const host = 2 * time.Second
	for input, want := range map[string]time.Duration{
		`{"command":"true","timeout_ms":1999}`:                host - time.Millisecond,
		`{"command":"true","timeout_ms":2000}`:                host,
		`{"command":"true","timeout_ms":2001}`:                host,
		`{"command":"true","timeout_ms":180000}`:              host,
		`{"command":"true","timeout_ms":600001}`:              host,
		`{"command":"true","timeout_ms":9223372036854775807}`: host,
	} {
		if _, timeout, err := parseE2HTTPBash(json.RawMessage(input), host); err != nil || timeout != want {
			t.Fatalf("%s: timeout=%v err=%v, 기대 %v", input, timeout, err, want)
		}
	}
	if _, timeout, err := parseE2HTTPBash(json.RawMessage(`{"command":"true","timeout_ms":2000}`), host+time.Nanosecond); err != nil || timeout != host {
		t.Fatalf("밀리초 정수 경계: timeout=%v err=%v, 기대 %v", timeout, err, host)
	}
	// 설치 상한이 도구 상한(e2HTTPMaxToolDuration)보다 길어도 도구 상한을 넘지 않는다.
	if _, timeout, err := parseE2HTTPBash(json.RawMessage(`{"command":"true","timeout_ms":9000000}`), time.Hour); err != nil || timeout != e2HTTPMaxToolDuration {
		t.Fatalf("도구 상한: timeout=%v err=%v", timeout, err)
	}
	// 정수가 아니거나 int64를 넘는 값은 지금처럼 형식 오류다.
	for _, input := range []string{`{"command":"true","timeout_ms":9223372036854775808}`, `{"command":"true","timeout_ms":1e20}`} {
		if _, _, err := parseE2HTTPBash(json.RawMessage(input), host); err != ErrE2HTTPBinding {
			t.Fatalf("%s: err=%v", input, err)
		}
	}

	execution, _, _ := e2WorkerFixture(t)
	state := &e2HTTPToolState{}
	calls := 0
	tool := e2WorkerBashTool(t, execution, func(ctx context.Context, _ string) (e2runner.Result, error) {
		calls++
		if budget, _, ok := e2runner.CommandBudget(ctx); !ok || budget != host {
			t.Errorf("진단 명령 예산=%v ok=%v, 기대 %v", budget, ok, host)
		}
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > host {
			t.Errorf("진단 호출 기한=%v ok=%v, 기대 설치 상한 이하", deadline, ok)
		}
		return completedE2WorkerResult(), nil
	}, host, state)
	if result, err := tool.Call(context.Background(), json.RawMessage(`{"command":"curl -s http://target/x","timeout_ms":180000}`), nil); err != nil || result.IsError || calls != 1 {
		t.Fatalf("진단 Bash 상한 초과: calls=%d err=%v result=%+v", calls, err, result)
	}
	if maximum := tool.InputSchema()["properties"].(map[string]any)["timeout_ms"].(map[string]any)["maximum"]; maximum != host.Milliseconds() {
		t.Fatalf("진단 Bash 스키마 최댓값=%v, 기대 설치 상한 %d", maximum, host.Milliseconds())
	}

	var got time.Duration
	explore := exploreBashTool(host, func(_ context.Context, _ string, timeout time.Duration) (exploresandbox.Result, error) {
		got = timeout
		return exploresandbox.Result{BashExited: true}, nil
	})
	if result, err := explore.Call(context.Background(), json.RawMessage(`{"command":"true","timeout_ms":180000}`), nil); err != nil || result.IsError || got != host {
		t.Fatalf("탐색 Bash 상한 초과: timeout=%v err=%v result=%+v", got, err, result)
	}
	for _, prompt := range []string{tool.Prompt(), explore.Prompt()} {
		if !strings.Contains(prompt, e2HTTPBashTimeoutRule) {
			t.Fatalf("도구 설명에 상한 규칙 없음: %q", prompt)
		}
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
