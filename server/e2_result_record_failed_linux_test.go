//go:build linux

package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"os"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
	"github.com/Autumn-27/artex/internal/diagnosticlog"
)

// 회차 결과 기록 실패(resultsFailed)를 켠 분기는 진단 로그 result_record_failed에 사유로 남고, 서버 로그는 처음 켜질 때 한 번만
// 남는다(2026-12-12 gemma4 VAmPI 회차: 사유 없이 closure_results_unavailable로 끝나 분기를 기록으로 가를 수 없었다).
// 미송신 영수증 확인 실패·중복은 D-101(#1359)부터 그 intent만 결과 불명이다: 진단 로그 사유는 같고, 서버 로그는 매번 거짓이 된 조건(check)을 남긴다.
func TestE2HTTPResultRecordFailureLogsBranch(t *testing.T) {
	for _, c := range []struct {
		mode, reason, check string
	}{
		{"not-sent-forged", reasonResultNotSentUnverified, notSentCheckProducer},
		// 원격 미송신 영수증은 한 번만 쓰인다(takeAdmissionNotSent): 두 번째 관찰은 검증 실패로 잡힌다.
		{"not-sent-duplicate", reasonResultNotSentUnverified, notSentCheckProducer},
		{"not-sent-known-duplicate", reasonResultNotSentDuplicate, notSentCheckSeen},
		{"not-sent-limit", reasonResultNotSentLimit, ""},
		{"not-sent-observer", reasonResultObserverFailed, ""},
		// 같은 호출의 내용만 다르면 그 intent만 결과 불명이다(C09). 모르는 호출이어야 회차 기록 실패다.
		{"call-unknown", reasonResultCallNotFound, ""},
		{"call-scope", reasonResultScopeInvalid, ""},
		{"call-duplicate", reasonResultDuplicate, ""},
		{"call-limit", reasonResultLimit, ""},
		{"call-observer", reasonResultObserverFailed, ""},
		{"lease-missing", reasonResultLeaseMissing, ""},
		{"without-call", reasonResultWithoutCall, ""},
	} {
		t.Run(c.mode, func(t *testing.T) {
			f := startE2RemoteFixture(t)
			run := f.acquire(t)
			r, task := e2HTTPRuntimeFixture(t, nil)
			task.ID = "11"
			task.ExpID = 23
			task.Store = (&db.DB{}).Exploration(23)
			if r.AdmitTask(t.Context(), task) != nil {
				t.Fatal("owned admission failed")
			}
			dlog, err := diagnosticlog.Create(t.TempDir(), "run", 11, "run-ref")
			if err != nil {
				t.Fatal(err)
			}
			ctx := diagnosticlog.With(t.Context(), dlog)
			var serverLog bytes.Buffer
			log.SetOutput(&serverLog)
			t.Cleanup(func() { log.SetOutput(os.Stderr) })
			lease := &E2HTTPRunOptions{Runner: run}
			var result e2runner.Result
			if strings.HasPrefix(c.mode, "not-sent") {
				cancelled, cancel := context.WithCancel(t.Context())
				cancel()
				result, _ = run.RunForIntent(cancelled, 17, "printf must-not-start")
				if !e2runner.AdmissionNotSent(result) {
					t.Fatal("미송신 영수증이 아님")
				}
			} else {
				result, err = run.RunForIntent(t.Context(), 17, "printf ok")
				if err != nil || result.Trusted.Call.CallRef == "" {
					t.Fatal("실제 호출 결과를 못 만듦", err)
				}
			}
			switch c.mode {
			case "not-sent-forged":
				result.Trusted.AdmissionNotSent.CommandRef = "forged"
			case "not-sent-known-duplicate":
				r.task.notSentCommands = map[string]bool{result.Trusted.AdmissionNotSent.CommandRef: true}
			case "not-sent-limit":
				r.task.notSentCommands = map[string]bool{"one": true, "two": true, "three": true}
			case "not-sent-observer", "call-observer":
				lease.ObserveResult = func(context.Context, e2runner.Result) error { return errors.New("observer failed") }
			case "not-sent-duplicate", "call-duplicate":
				if r.observeResult(ctx, r.task, lease, 17, result) != nil || r.task.resultsFailed {
					t.Fatal("처음 관찰이 실패함")
				}
			case "call-unknown":
				result.Trusted.Call = e2proxy.CloneCallResult(result.Trusted.Call)
				result.Trusted.Call.CallRef = "call_00000000000000000000000000000000"
			case "call-scope":
				result.Trusted.Execution.PolicyRevision += "-other"
			case "call-limit":
				r.task.results = make([]e2runner.TrustedResult, r.options.MaxToolCalls)
			case "lease-missing":
				lease = nil
			case "without-call":
				result.Trusted.Call = e2proxy.CloneCallResult(result.Trusted.Call)
				result.Trusted.Call.CallRef = ""
			}
			err = r.observeResult(ctx, r.task, lease, 17, result)
			if c.check != "" {
				if err != agent.ErrE2HTTPResultUntrusted || r.task.resultsFailed || r.Results(task.ID) == nil || !r.UntrustedIntents(task.ID)[17] {
					t.Fatal("미송신 확인 실패가 그 intent만의 결과 불명이 아님", err)
				}
			} else if err == nil || !r.task.resultsFailed || r.Results(task.ID) != nil {
				t.Fatal("결과 기록 실패가 켜지지 않음")
			}
			// 두 번째 실패는 진단 로그에만 남고 서버 로그는 늘지 않는다(회차 기록 실패). 그 intent만의 결과 불명은 매번 남는다.
			_ = r.observeResult(ctx, r.task, lease, 17, result)
			if c.check != "" {
				if want := "사유=" + c.reason + ", 조건=" + c.check + ")"; !strings.Contains(serverLog.String(), want) || strings.Contains(serverLog.String(), "실행 결과 기록 실패") {
					t.Fatalf("서버 로그에 %q 없음: %q", want, serverLog.String())
				}
			} else if got := strings.Count(serverLog.String(), "실행 결과 기록 실패"); got != 1 || !strings.Contains(serverLog.String(), "사유="+c.reason) {
				t.Fatalf("서버 로그 %d줄: %q", got, serverLog.String())
			}
			if err := dlog.Close(); err != nil || dlog.Err() != nil || dlog.Incomplete() {
				t.Fatal("진단 로그 상태", err, dlog.Err(), dlog.Incomplete())
			}
			raw, err := os.ReadFile(dlog.Path())
			if err != nil {
				t.Fatal(err)
			}
			var reasons []string
			for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
				var e diagnosticlog.Event
				if json.Unmarshal([]byte(line), &e) != nil {
					t.Fatal("진단 로그 줄이 JSON이 아님")
				}
				if e.Event == "result_record_failed" {
					wantCallRef := ""
					if result.Trusted.Call.CallRef != "" {
						sum := sha256.Sum256([]byte(result.Trusted.Call.CallRef))
						wantCallRef = hex.EncodeToString(sum[:])
					}
					if e.Stage != "result_storage" || e.Status != "failed" || e.IntentID != 17 || e.CallRef != wantCallRef {
						t.Fatalf("result_record_failed 줄: %+v", e)
					}
					reasons = append(reasons, e.ReasonCode)
				}
			}
			if len(reasons) == 0 || reasons[0] != c.reason {
				t.Fatalf("사유 %v, 기대 %s", reasons, c.reason)
			}
		})
	}
}
