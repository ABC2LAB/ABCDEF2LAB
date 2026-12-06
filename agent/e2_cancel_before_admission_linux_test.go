//go:build linux

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
	"github.com/Autumn-27/artex/internal/diagnosticlog"
	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
)

// Worker 문맥이 끊긴 순간 시작한 Bash의 마감 표시(12/2 NodeGoat, 시간 상한 drain 시한). 실행기는 송신 허가 전에 끊긴
// 명령을 미송신으로 돌려준다(e2runner TestRunnerCancelledBeforeAdmissionRecordsNotSent). 그러면 Worker는 마감 미완료가 아니라
// 문맥 취소로 끝나고, 회차 진단 로그는 관찰 완료로 남고, 화면 결과 줄은 진단 로그 worker_finished와 같은 사유를 싣는다.
// 송신한 뒤 끊긴 명령은 지금처럼 마감 미완료·결과 불명이다.
func TestE2HTTPWorkerCancelledBeforeAdmissionEndsCancelled(t *testing.T) {
	for _, c := range []struct {
		name string
		// run은 Worker 문맥을 끊은 뒤 실행기가 돌려줄 결과를 만든다.
		run        func(t *testing.T, ctx context.Context, execution *e2proxy.Execution, intent int64) (e2runner.Result, error)
		want       error
		reason     string
		toolStatus string
		observed   bool // 도구가 마감 미완료·결과 불명을 붙이지 않았는지
		// logIncomplete는 회차 진단 로그가 관찰 미완료(observation_complete 거짓)가 되는지다. 결과 불명은 따로 센다.
		logIncomplete bool
	}{
		{"송신 허가 전 끊김: 미송신", func(t *testing.T, ctx context.Context, execution *e2proxy.Execution, intent int64) (e2runner.Result, error) {
			receipt, err := execution.RecordAdmissionNotSent(ctx, intent, "command_cancelled_before_admission")
			if err != nil {
				t.Fatal("끊긴 문맥에서 미송신 기록 실패", err)
			}
			return e2runner.Result{Trusted: e2runner.TrustedResult{Version: e2proxy.Version, Execution: execution.SnapshotForIntent(intent), AdmissionNotSent: &receipt, Final: true, ProcessDrained: true, ProxyDrained: true, Classification: "not_sent"}}, e2runner.ErrUnavailable
		}, context.Canceled, "cancelled", "failed", true, false},
		{"송신 뒤 끊김: 마감 미완료", func(t *testing.T, ctx context.Context, execution *e2proxy.Execution, intent int64) (e2runner.Result, error) {
			if _, err := execution.BeginCallForIntent(context.WithoutCancel(ctx), intent, "command_cancelled_after_send"); err != nil {
				t.Fatal(err)
			}
			return e2runner.Result{Trusted: e2runner.TrustedResult{Version: e2proxy.Version, Execution: execution.SnapshotForIntent(intent), Classification: "terminated"}}, e2runner.ErrUnavailable
		}, ErrE2HTTPIncomplete, "e2_http_execution_closure_incomplete", "incomplete", false, true},
		{"송신 뒤 끊김: 결과 불명", func(t *testing.T, ctx context.Context, execution *e2proxy.Execution, intent int64) (e2runner.Result, error) {
			return e2runner.Result{Trusted: e2runner.TrustedResult{Version: e2proxy.Version, Execution: execution.SnapshotForIntent(intent), Final: true, ProcessDrained: true, ProxyDrained: true, Classification: "result_unknown", Call: e2proxy.CallResult{IntentID: intent, CallRef: "synthetic-unknown", Final: true, AuditComplete: true, Counts: e2proxy.Counts{ForwardAttempted: 1, Unknown: 1}}}}, e2runner.ErrUnavailable
		}, ErrE2HTTPUnknown, "e2_http_execution_result_unknown", "unknown", false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			execution, _, binding := e2WorkerFixture(t)
			l, err := diagnosticlog.Create(t.TempDir(), "run", binding.TaskID, binding.RunRef)
			if err != nil {
				t.Fatal(err)
			}
			base := WithRunInfo(diagnosticlog.With(t.Context(), l), RunInfo{TaskID: binding.TaskID, IntentID: binding.IntentID})
			ctx, cancel := context.WithCancel(base)
			defer cancel()
			provider := &e2WorkerProvider{forever: true}
			worker := NewWorker(provider, "synthetic", t.TempDir(), nil, 10000, 4)
			state := &e2HTTPToolState{}
			calls := 0
			tool := e2WorkerBashTool(t, execution, func(callCtx context.Context, _ string) (e2runner.Result, error) {
				calls++
				// drain 시한이 Worker 문맥을 끊은 순간에 이 명령이 들어온 것과 같다.
				cancel()
				return c.run(t, callCtx, execution, binding.IntentID)
			}, time.Second, state)
			toolCtx, tools := withDiagnosticTools(ctx, []actool.CoreTool{tool}, "worker")
			opts := agentcore.Options{Provider: provider, Tools: tools, DisableBackgroundTasks: true, PermissionMode: permission.ModeBypass, MaxTurns: 4, MaxDuration: 5 * time.Second, NonStreaming: true}
			var activities []db.Activity
			terminal, _, outcome := worker.runE2HTTPSession(toolCtx, "worker", &db.Node{ID: binding.IntentID, Kind: db.KindIntent}, func(a db.Activity) { activities = append(activities, a) }, opts, "assigned intent", execution, state, nil)
			observeDiagnosticWorkerFinished(toolCtx, binding, terminal, outcome, time.Second)
			if calls != 1 || !errors.Is(outcome, c.want) || diagnosticWorkerReason(outcome) != c.reason {
				t.Fatalf("Worker 결과 %v(사유 %s), 기대 %v(%s), 호출 %d", outcome, diagnosticWorkerReason(outcome), c.want, c.reason, calls)
			}
			// 미송신이면 도구가 마감 미완료·결과 불명을 붙이지 않는다. 송신 뒤 끊긴 명령은 둘 중 하나가 붙는다.
			state.mu.Lock()
			flagged := state.incomplete || state.unknown
			state.mu.Unlock()
			if flagged == c.observed {
				t.Fatalf("도구 마감 미완료·결과 불명 표시 %v", flagged)
			}
			if l.Incomplete() != c.logIncomplete {
				t.Fatalf("회차 진단 로그 관찰 미완료 %v, 기대 %v", l.Incomplete(), c.logIncomplete)
			}
			// 화면 결과 줄은 진단 로그 worker_finished 사유와 같다.
			results := 0
			for _, a := range activities {
				if a.Kind == "result" && a.IsError {
					results++
					if a.Summary != c.reason || a.Detail != c.reason {
						t.Fatalf("결과 줄 %q/%q, 진단 로그 사유 %q", a.Summary, a.Detail, c.reason)
					}
				}
			}
			if results == 0 {
				t.Fatal("오류로 끝난 세션의 결과 줄이 없음")
			}
			if err = l.Close(); err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(l.Path())
			if err != nil {
				t.Fatal(err)
			}
			var observed, finished diagnosticlog.Event
			for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
				var e diagnosticlog.Event
				if json.Unmarshal([]byte(line), &e) != nil {
					t.Fatal("invalid JSONL")
				}
				switch e.Event {
				case "tool_result_observed":
					observed = e
				case "worker_finished":
					finished = e
				}
			}
			if observed.Status != c.toolStatus || finished.ReasonCode != c.reason {
				t.Fatalf("진단 로그 도구 결과 %s/%s, Worker 끝 %s/%s", observed.Status, observed.ReasonCode, finished.Status, finished.ReasonCode)
			}
		})
	}
}

// 하네스는 도구 문맥이 끊기면 도는 도구를 기다리지 않고 돌아온다(norma harness/streaming.go finish). 끊긴 뒤 실행기 마감
// 유예만큼 늦게 돌아온 명령의 결과 불명이 Worker 결과·진단 로그에 실려야 한다. 고치기 전에는 Worker가 취소로 끝나고
// 도구 결과 사건이 Worker 끝 뒤에 남거나 빠졌다(TestE2HTTPWorkerCancelledBeforeAdmissionEndsCancelled 간헐 실패의 원인).
func TestE2HTTPWorkerWaitsForInterruptedTool(t *testing.T) {
	const drain = 300 * time.Millisecond
	execution, _, binding := e2WorkerFixture(t)
	l, err := diagnosticlog.Create(t.TempDir(), "run", binding.TaskID, binding.RunRef)
	if err != nil {
		t.Fatal(err)
	}
	base := WithRunInfo(diagnosticlog.With(t.Context(), l), RunInfo{TaskID: binding.TaskID, IntentID: binding.IntentID})
	ctx, cancel := context.WithCancel(base)
	defer cancel()
	provider := &e2WorkerProvider{forever: true}
	worker := NewWorker(provider, "synthetic", t.TempDir(), nil, 10000, 4)
	state := &e2HTTPToolState{}
	tool := e2WorkerBashTool(t, execution, func(callCtx context.Context, _ string) (e2runner.Result, error) {
		cancel()
		<-callCtx.Done()
		time.Sleep(drain) // 실행기가 끊긴 명령을 마감하는 동안
		return e2runner.Result{Trusted: e2runner.TrustedResult{Version: e2proxy.Version, Execution: execution.SnapshotForIntent(binding.IntentID), Final: true, ProcessDrained: true, ProxyDrained: true, Classification: "result_unknown", Call: e2proxy.CallResult{IntentID: binding.IntentID, CallRef: "synthetic-late-unknown", Final: true, AuditComplete: true, Counts: e2proxy.Counts{ForwardAttempted: 1, Unknown: 1}}}}, e2runner.ErrUnavailable
	}, time.Second, state)
	toolCtx, tools := withDiagnosticTools(ctx, []actool.CoreTool{tool}, "worker")
	opts := agentcore.Options{Provider: provider, Tools: tools, DisableBackgroundTasks: true, PermissionMode: permission.ModeBypass, MaxTurns: 4, MaxDuration: 5 * time.Second, NonStreaming: true}
	terminal, _, outcome := worker.runE2HTTPSession(toolCtx, "worker", &db.Node{ID: binding.IntentID, Kind: db.KindIntent}, func(db.Activity) {}, opts, "assigned intent", execution, state, nil)
	observeDiagnosticWorkerFinished(toolCtx, binding, terminal, outcome, time.Second)
	if !errors.Is(outcome, ErrE2HTTPUnknown) {
		t.Fatalf("Worker 결과 %v, 기대 결과 불명", outcome)
	}
	if err = l.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(l.Path())
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var e diagnosticlog.Event
		if json.Unmarshal([]byte(line), &e) != nil {
			t.Fatal("invalid JSONL")
		}
		switch e.Event {
		case "tool_result_observed":
			order = append(order, e.Event+"/"+e.Status)
		case "worker_finished":
			order = append(order, e.Event+"/"+e.ReasonCode)
		}
	}
	if strings.Join(order, ",") != "tool_result_observed/unknown,worker_finished/e2_http_execution_result_unknown" {
		t.Fatalf("진단 로그 순서 %v", order)
	}
}

// 세션이 끝난 뒤에는 새 도구를 실행하지 않고, 상한 안에 돌아오지 않는 도구는 마감 미완료로 본다.
func TestE2HTTPToolSettle(t *testing.T) {
	state := &e2HTTPToolState{}
	if !state.beginTool() {
		t.Fatal("세션 중 도구 거부")
	}
	if state.settleTools(10 * time.Millisecond) {
		t.Fatal("도는 도구가 있는데 기다림이 끝남")
	}
	state.mu.Lock()
	incomplete, halted := state.incomplete, state.halted
	state.mu.Unlock()
	if !incomplete || !halted {
		t.Fatalf("상한에 닿은 뒤 마감 미완료 %v·멈춤 %v", incomplete, halted)
	}
	if state.beginTool() {
		t.Fatal("세션 끝난 뒤 새 도구를 실행함")
	}
	state.endTool()
	done := &e2HTTPToolState{}
	done.beginTool()
	go func() { time.Sleep(20 * time.Millisecond); done.endTool() }()
	if !done.settleTools(time.Second) {
		t.Fatal("돌아온 도구를 기다리지 못함")
	}
	done.mu.Lock()
	defer done.mu.Unlock()
	if done.incomplete || done.halted {
		t.Fatal("제때 돌아온 도구를 마감 미완료로 봄")
	}
}
