//go:build linux

package server

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Autumn-27/artex/diagnosis"
	"github.com/Autumn-27/artex/diagnosisapi"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/internal/diagnosticlog"
)

// D 회차(2026-12-12 VAmPI)를 가짜 제공자로 다시 만든다. Worker 호출이 출력 상한에서 잘린 응답(finish_reason length)으로
// 8번 연달아 실패하면 외부 승인이 연속 일시 오류 상한(manifest v2, 8)으로 잠긴다. 잠긴 승인으로는 모델을 더 부를 수
// 없으므로, 회차는 시간 상한(60초 회차의 끝 무렵)까지 서 있지 않고 진행 중 Worker가 끝나는 대로 budget_limited로 마감한다.
// 원인은 run_summary reason_code의 model_transient_limit이고, 감독자가 잠김으로 마감을 시작한 사건을 진단 로그에 남긴다.
// 잠긴 뒤에는 모델 호출이 하나도 없다(Planner 새 라운드·Worker intent 다시 돌리기 없음). '취약점 없음'이 아니라 partial이다.
func TestFirstDiagnosisURLModelTransientLockClosesRunOwnedPostgres(t *testing.T) {
	if os.Getenv("ARTEX_URL_DIAGNOSIS_TEST") != "1" {
		t.Skip("NOT_RUN: 소유 로컬 URL 프로세스 수용 시험 opt-in 필요")
	}
	const lockAt = 8
	f := newURLProcessFixtureMode(t, nil, true, func(f *urlProcessFixture) { f.externalFailure, f.transientLimit = "length", lockAt })
	f.startPreparation()
	f.startAPI()
	client := f.api()
	job := client.job("POST", diagnosisapi.URLBasePath+"/drafts", "owned-lock-create", map[string]any{"version": diagnosisapi.URLVersion, "input": diagnosisprep.Input{TargetURL: f.target + "/allowed", ProfileID: "owned-url", DisplayName: "URL 모델 승인 잠김 수용"}})
	job = client.job("POST", diagnosisapi.URLBasePath+"/drafts/"+job.ID+"/validate", "", map[string]any{"version": diagnosisapi.URLVersion, "expected_revision": job.Revision})
	if job.State != diagnosisprep.Ready {
		t.Fatalf("잠김 fixture 승인 실패 reason=%s", job.ReasonCode)
	}
	started := time.Now()
	client.job("POST", diagnosisapi.URLBasePath+"/drafts/"+job.ID+"/start", "owned-lock-start", urlStartBody(job.Revision, true))
	f.releaseOnce.Do(func() { close(f.releasePlanner) })
	var final diagnosisprep.Job
	for deadline := time.Now().Add(90 * time.Second); ; {
		final = client.job("GET", diagnosisapi.URLBasePath+"/drafts/"+job.ID+"/status", "", nil)
		if final.State == diagnosisprep.Completed || final.State == diagnosisprep.Cancelled || final.State == diagnosisprep.Failed || final.State == diagnosisprep.Unknown {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("잠긴 실행 마감 시간 초과 state=%s phase=%s worker=%d", final.State, final.Phase, f.workerCalls.Load())
		}
		time.Sleep(100 * time.Millisecond)
	}
	elapsed := time.Since(started)
	calls := f.modelCalls.Load()
	if final.State != diagnosisprep.Completed || !final.Started || !final.DrainComplete || !final.ResultReady ||
		final.ClosingReason != diagnosis.ClosingBudgetLimited || final.Outcome != diagnosis.OutcomePartial || final.IntentOutcomes == nil || final.IntentOutcomes.Done != 0 {
		t.Fatalf("잠긴 실행 마감 불일치 state=%s phase=%s reason=%s outcome=%s closing=%s worker=%d", final.State, final.Phase, final.ReasonCode, final.Outcome, final.ClosingReason, f.workerCalls.Load())
	}
	// 잠근 호출까지가 마지막 Worker 호출이다. 마감 뒤에도 더 부르지 않는다.
	time.Sleep(2 * time.Second)
	if f.workerCalls.Load() != lockAt || f.modelCalls.Load() != calls || f.allowed.Load() != 0 || f.denied.Load() != 0 {
		t.Fatalf("잠김 뒤 호출 worker=%d model=%d→%d allowed=%d denied=%d", f.workerCalls.Load(), calls, f.modelCalls.Load(), f.allowed.Load(), f.denied.Load())
	}
	// 실패 호출은 예약량으로 닫고(C05) 회계는 계속 믿는다. 결과 불명(unknown)이 아니다.
	if final.ModelUsage == nil || !final.ModelUsage.UsageKnown || final.ModelUsage.Requests != calls {
		t.Fatal("잠긴 실행 모델 사용량 불일치")
	}
	files, err := filepath.Glob(filepath.Join(f.dataDir, "diagnostic-logs", "*", "*.jsonl"))
	if err != nil || len(files) == 0 {
		t.Fatal("진단 JSONL 누락")
	}
	var lockDrains, invalid int
	summaryCause := ""
	for _, path := range files {
		file, err := os.Open(path)
		if err != nil {
			t.Fatal("진단 로그 열기 실패")
		}
		decoder := json.NewDecoder(io.LimitReader(file, diagnosticlog.MaxBytes+1))
		for {
			var event diagnosticlog.Event
			if err := decoder.Decode(&event); err == io.EOF {
				break
			} else if err != nil {
				_ = file.Close()
				t.Fatal("진단 로그 해석 실패")
			}
			switch {
			case event.Component == "supervisor" && event.Event == "stage_started" && event.Stage == "drain" && event.ReasonCode == firstDiagnosisModelTransientLimitCause:
				lockDrains++
			case event.Component == "supervisor" && event.Event == "run_summary":
				summaryCause = event.ReasonCode
			case event.Component == "openrouter" && event.Event == "model_request_finished" && event.ReasonCode == "response_invalid":
				invalid++
			}
		}
		if file.Close() != nil {
			t.Fatal("진단 로그 닫기 실패")
		}
	}
	if lockDrains != 1 || summaryCause != firstDiagnosisModelTransientLimitCause || invalid != lockAt {
		t.Fatalf("잠김 진단 로그 drain=%d summary=%q response_invalid=%d", lockDrains, summaryCause, invalid)
	}
	t.Logf("URL_MODEL_LOCK closing=budget_limited cause=%s worker_calls=%d model_calls=%d elapsed_ms=%d run_seconds=%d", summaryCause, f.workerCalls.Load(), calls, elapsed.Milliseconds(), urlProcessRunSeconds)
}
