//go:build linux

package server

import (
	"bytes"
	"context"
	"log"
	"os"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
)

// D-101(#1359): 한 intent가 보내지 않았다는 영수증을 엔진이 확인하지 못해도 그 intent만 결과 불명이고, 다른 intent의 실제 호출
// 결과는 마감 대조(Results)에 그대로 읽힌다. 바꾸기 전에는 회차 결과 기록 전체가 꺼져(Results nil) 마감이
// closure_results_unavailable로 실패했다(12/13 비교표 Juice Shop 1회차: Worker 시한 직후 미송신 하나, 결과 186건이 안 읽힘).
func TestE2RemoteUnverifiedNotSentKeepsOtherIntentResults(t *testing.T) {
	f := startE2RemoteFixture(t)
	run := f.acquire(t)
	if err := run.RegisterIntent(t.Context(), 18); err != nil {
		t.Fatal(err)
	}
	r, task := e2HTTPRuntimeFixture(t, nil)
	task.ID = "11"
	task.ExpID = 23
	task.Store = (&db.DB{}).Exploration(23)
	if r.AdmitTask(t.Context(), task) != nil {
		t.Fatal("owned admission failed")
	}
	var serverLog bytes.Buffer
	log.SetOutput(&serverLog)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	lease := &E2HTTPRunOptions{Runner: run}
	// intent 17의 실제 호출 결과가 먼저 저장된다.
	sent, err := run.RunForIntent(t.Context(), 17, "printf ok")
	if err != nil || sent.Trusted.Call.CallRef == "" {
		t.Fatal("실제 호출 결과를 못 만듦", err)
	}
	if err := r.observeResult(t.Context(), r.task, lease, 17, sent); err != nil {
		t.Fatal("실제 호출 결과 저장 실패", err)
	}
	// intent 18: Worker 시한이 지난 뒤 시작한 명령(끊긴 문맥)은 Host가 보내지 않고 미송신을 기록한다. 그 영수증이 E② 감사 ACK와
	// 맞지 않는 경우다(명령 참조를 바꿈).
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	notSent, _ := run.RunForIntent(cancelled, 18, "printf must-not-start")
	if !e2runner.AdmissionNotSent(notSent) {
		t.Fatal("미송신 영수증이 아님")
	}
	notSent.Trusted.AdmissionNotSent.CommandRef = "command_unverified"
	err = r.observeResult(t.Context(), r.task, lease, 18, notSent)
	results := r.Results(task.ID)
	// 바꾸기 전: err=e2_http_host_unavailable, resultsFailed=true, Results nil → 마감 closure_results_unavailable.
	if err != agent.ErrE2HTTPResultUntrusted || r.task.resultsFailed || len(results) != 1 || results[0].Call.CallRef != sent.Trusted.Call.CallRef || results[0].Call.IntentID != 17 {
		t.Fatalf("확인 못 한 미송신 하나가 다른 intent 결과까지 막음: err=%v resultsFailed=%v results=%d(nil=%v)", err, r.task.resultsFailed, len(results), results == nil)
	}
	if untrusted := r.UntrustedIntents(task.ID); len(untrusted) != 1 || !untrusted[18] {
		t.Fatalf("결과 불명 intent 표시 %v", untrusted)
	}
	for _, call := range run.Calls() {
		if call.IntentID == 18 {
			t.Fatal("보내지 않은 명령이 호출로 남음")
		}
	}
	logged := serverLog.String()
	if !strings.Contains(logged, "의도 #18 미송신 영수증 확인 실패(사유=result_not_sent_unverified, 조건=producer_ack)") || strings.Contains(logged, "이후 결과 조회 불가") {
		t.Fatalf("서버 로그: %q", logged)
	}
	// 같은 task에서 미송신 확인 실패 뒤 C09(같은 호출 내용 불일치)가 와도 그 intent만 결과 불명이고 회차 결과 기록은 켜지지 않는다.
	// 미송신 갈래가 대조 실패 맵을 하나만 만들면 여기서 패닉이 난다(C09 갈래는 untrusted가 nil일 때만 두 맵을 만든다).
	// 원격 fixture는 lease 하나에 실제 명령을 셋까지만 받으므로, 다음 명령 하나로 이 경우를 본다.
	mismatch, err := run.RunForIntent(t.Context(), 17, "printf mismatch")
	if err != nil {
		t.Fatal(err)
	}
	mismatch.Trusted.Call = e2proxy.CloneCallResult(mismatch.Trusted.Call)
	mismatch.Trusted.Call.Counts.Unknown++
	if err := r.observeResult(t.Context(), r.task, lease, 17, mismatch); err != agent.ErrE2HTTPResultUntrusted || r.task.resultsFailed || len(r.Results(task.ID)) != 1 {
		t.Fatal("미송신 확인 실패 뒤 C09가 그 intent만의 결과 불명이 아님", err)
	}
	if untrusted := r.UntrustedIntents(task.ID); len(untrusted) != 2 || !untrusted[17] || !untrusted[18] {
		t.Fatalf("결과 불명 intent 표시 %v", untrusted)
	}
}

// 다른 intent의 미송신 영수증(모양은 맞음)은 범위 검사(scope)에서 그 intent만 결과 불명으로 거절된다. 원격 영수증은 한 번만
// 꺼내지므로(takeAdmissionNotSent) 범위가 다르면 꺼내지 않아야, 영수증 주인 intent가 그 영수증을 그대로 확인받는다(#1360 변이 N13).
func TestE2RemoteNotSentOtherIntentReceiptRejectedByScope(t *testing.T) {
	f := startE2RemoteFixture(t)
	run := f.acquire(t)
	if err := run.RegisterIntent(t.Context(), 18); err != nil {
		t.Fatal(err)
	}
	r, task := e2HTTPRuntimeFixture(t, nil)
	task.ID = "11"
	task.ExpID = 23
	task.Store = (&db.DB{}).Exploration(23)
	if r.AdmitTask(t.Context(), task) != nil {
		t.Fatal("owned admission failed")
	}
	var serverLog bytes.Buffer
	log.SetOutput(&serverLog)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	lease := &E2HTTPRunOptions{Runner: run}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	notSent, _ := run.RunForIntent(cancelled, 18, "printf must-not-start")
	if !e2runner.AdmissionNotSent(notSent) || notSent.Trusted.Execution.IntentID != 18 {
		t.Fatal("intent 18 미송신 영수증이 아님")
	}
	// intent 17이 intent 18의 영수증을 내민다.
	if err := r.observeResult(t.Context(), r.task, lease, 17, notSent); err != agent.ErrE2HTTPResultUntrusted {
		t.Fatalf("다른 intent의 영수증이 받아짐: %v", err)
	}
	if !strings.Contains(serverLog.String(), "의도 #17 미송신 영수증 확인 실패(사유=result_not_sent_unverified, 조건=scope)") {
		t.Fatalf("서버 로그: %q", serverLog.String())
	}
	// 영수증 주인 intent 18은 그 영수증을 그대로 확인받는다(앞 거절이 원격 영수증을 꺼내 쓰지 않았다).
	if err := r.observeResult(t.Context(), r.task, lease, 18, notSent); err != nil {
		t.Fatal("범위 거절이 원격 영수증을 꺼내 써 버림", err)
	}
	if untrusted := r.UntrustedIntents(task.ID); len(untrusted) != 1 || !untrusted[17] || r.task.resultsFailed {
		t.Fatalf("결과 불명 intent 표시 %v resultsFailed=%v", untrusted, r.task.resultsFailed)
	}
}
