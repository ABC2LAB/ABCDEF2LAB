//go:build linux

package server

import (
	"context"
	"errors"
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2runner"
)

func TestE2RemoteAdmissionNotSentMatchesProducerAck(t *testing.T) {
	for _, mode := range []string{"actual", "forged", "forged-receipt", "no-rpc-proof", "duplicate"} {
		t.Run(mode, func(t *testing.T) {
			f := startE2RemoteFixture(t)
			run := f.acquire(t)
			// Close the real runner alone; execution and its durable journal remain
			// open. A later RPC command is refused before any Call/process exists.
			if f.backend.acquired.Runner.Close(t.Context()) != nil {
				t.Fatal("owned runner close failed")
			}
			result, err := run.RunForIntent(t.Context(), 17, "printf must-not-start")
			if !errors.Is(err, e2runner.ErrUnavailable) || !e2runner.AdmissionNotSent(result) || len(f.backend.acquired.Execution.Calls()) != 0 || f.received.Load() != 0 {
				t.Fatal("실제 producer 미전송 감사 실패", err)
			}
			if !f.backend.acquired.Execution.HasAdmissionNotSent(*result.Trusted.AdmissionNotSent) {
				t.Fatal("producer 감사 ACK 누락")
			}
			r, task := e2HTTPRuntimeFixture(t, nil)
			task.ID = "11"
			task.ExpID = 23
			task.Store = (&db.DB{}).Exploration(23)
			if r.AdmitTask(t.Context(), task) != nil {
				t.Fatal("owned admission failed")
			}
			lease := &E2HTTPRunOptions{Runner: run}
			switch mode {
			case "forged":
				result.Trusted.AdmissionNotSent.CommandRef = "forged"
			case "forged-receipt":
				result.Trusted.AdmissionNotSent.At = result.Trusted.AdmissionNotSent.At.Add(1)
			case "no-rpc-proof":
				lease.Runner = &e2RemoteRun{client: run.client, ctx: run.ctx, q: run.q}
			case "duplicate":
				if r.observeResult(t.Context(), r.task, lease, 17, result) != nil {
					t.Fatal("valid remote receipt refused")
				}
			}
			err = r.observeResult(t.Context(), r.task, lease, 17, result)
			if (err == nil) != (mode == "actual") {
				t.Fatal("원격 미전송 영수증 검증 불일치", mode, err)
			}
			if len(r.Results(task.ID)) != 0 || len(f.backend.acquired.Execution.Calls()) != 0 {
				t.Fatal("원격 미전송이 닫힌 호출 계수로 섞임")
			}
			if mode == "actual" && (r.task.resultsFailed || len(r.UntrustedIntents(task.ID)) != 0) {
				t.Fatal("원격 감사된 미전송을 결과 불명/기록 실패로 처리")
			}
			// 확인하지 못한 영수증은 그 intent만 결과 불명이다(D-101, #1359).
			if mode != "actual" && (err != agent.ErrE2HTTPResultUntrusted || r.task.resultsFailed || !r.UntrustedIntents(task.ID)[17]) {
				t.Fatal("확인 못 한 원격 미전송이 그 intent만의 결과 불명이 아님", mode, err)
			}
		})
	}
}

// 엔진 쪽 명령 문맥이 송신 허가 전에 끊긴 원격 run(12/2 NodeGoat와 같은 모양). 끊긴 문맥으로는 Host에 닿지 못해 빈
// 결과(마감 미완료)가 되던 것을, 끊김 표시를 실어 끊기지 않는 짧은 시한으로 물어 Host 러너가 미송신을 기록하게 한다.
// Host는 명령을 실행하지 않고, 받은 영수증은 원격 미송신 검증(observeResult)을 통과한다. 끊김 표시는 run 요청에만 받는다.
func TestE2RemoteCancelledRunRecordsNotSent(t *testing.T) {
	f := startE2RemoteFixture(t)
	run := f.acquire(t)
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	result, err := run.RunForIntent(cancelled, 17, "printf must-not-start")
	if !errors.Is(err, e2runner.ErrUnavailable) || !e2runner.AdmissionNotSent(result) || len(f.backend.acquired.Execution.Calls()) != 0 || f.received.Load() != 0 {
		t.Fatal("끊긴 원격 run이 미송신 영수증 없이 끝나거나 실행됨", err)
	}
	if !f.backend.acquired.Execution.HasAdmissionNotSent(*result.Trusted.AdmissionNotSent) {
		t.Fatal("Host 미송신 감사 ACK 누락")
	}
	r, task := e2HTTPRuntimeFixture(t, nil)
	task.ID = "11"
	task.ExpID = 23
	task.Store = (&db.DB{}).Exploration(23)
	if r.AdmitTask(t.Context(), task) != nil {
		t.Fatal("owned admission failed")
	}
	if err := r.observeResult(t.Context(), r.task, &E2HTTPRunOptions{Runner: run}, 17, result); err != nil || r.task.resultsFailed {
		t.Fatal("끊긴 원격 run의 미송신 영수증을 검증하지 못함", err)
	}
	// 끊기지 않은 다음 명령은 그대로 실행된다.
	if next, err := run.RunForIntent(t.Context(), 17, "printf next"); err != nil || next.ToolOutput != "next" {
		t.Fatal("미송신 뒤 다음 원격 명령이 돌지 않음", err)
	}
	// 끊김 표시는 run 요청에만 받는다.
	request := run.identity(e2RemoteViewOp, 0)
	request.Cancelled = true
	if _, err := run.client.call(t.Context(), request); err == nil {
		t.Fatal("run 밖 요청의 끊김 표시를 받음")
	}
}
