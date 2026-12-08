//go:build linux

package llmrec

import (
	"context"
	"errors"
	"io"
	"iter"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/transcript"
	"github.com/google/uuid"
)

// captureStatusProvider는 로컬 모델 transport처럼 문맥의 Capture에 HTTP 상태만 남기고 거절하거나 응답한다.
type captureStatusProvider struct {
	recordProvider
	status            int
	transcriptSession string
	rawCapture        bool
}

func (p *captureStatusProvider) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	p.transcriptSession = transcript.SessionIDFrom(ctx)
	if capt := CaptureFrom(ctx); capt != nil {
		capt.MarkRequest()
		capt.SetRequestSnapshot(func() string { p.rawCapture = true; return "raw" })
		if p.status != 0 {
			_ = capt.TeeResponse(p.status, io.NopCloser(strings.NewReader("provider body "+recordProtected))).Close()
		}
	}
	return p.recordProvider.Complete(ctx, req)
}

func (p *captureStatusProvider) Stream(ctx context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return p.recordProvider.Stream(ctx, req)
}

func outOfRunContext(t *testing.T, task, session string) context.Context {
	t.Helper()
	ctx := WithTaskID(t.Context(), task)
	ctx = WithWorker(ctx, "candidate_analysis")
	return WithRecordSession(ctx, session)
}

// 회차 밖 감싸기는 사용량 행·진단 사건·역할 문맥을 건드리지 않고, 행에 회차·일꾼·행 전용 session을 남긴다. 행 전용 session은
// 제공자 문맥의 transcript 세션이 아니다(세션 헤더로 나가지 않음).
func TestOutOfRunRecorderBindsRowWithoutTouchingWireOrMetering(t *testing.T) {
	pg := recordPG(t)
	for _, local := range []bool{true, false} {
		profile := recordProfile(t, pg)
		task, session := "out-of-run-"+uuid.NewString(), "candidate-7-analysis"
		provider := &captureStatusProvider{}
		recorder := WrapOutOfRunRecords(provider, pg, "fixture-model", profile, local)
		if err := runRecorder(t, recorder, outOfRunContext(t, task, session), false, recordRequest("")); err != nil {
			t.Fatal(err)
		}
		if provider.transcriptSession != "" || provider.role != "" || provider.rawCapture {
			t.Fatalf("local=%v: wire context changed session=%q role=%q raw=%v", local, provider.transcriptSession, provider.role, provider.rawCapture)
		}
		if provider.sawCapture != local {
			t.Fatalf("local=%v: metadata capture attached=%v", local, provider.sawCapture)
		}
		if usageRows(t, pg, profile) != 0 {
			t.Fatalf("local=%v: out-of-run recorder wrote a metering row", local)
		}
		count, rec, _ := storedRecords(t, pg, profile, recordPrompt)
		if count != 1 || rec.TaskID != task || rec.Worker != "candidate_analysis" || rec.SessionID != session || rec.Status != "ok" || rec.Error != "" {
			t.Fatalf("local=%v: row = %+v count=%d", local, rec, count)
		}
		req, resp := decodeRecorded(t, rec.RequestBody), decodeRecorded(t, rec.ResponseBody)
		if !strings.Contains(req.Text, recordPrompt) || !strings.Contains(resp.Text, recordAnswer) || !strings.Contains(resp.Text, `"reasoning":"thinking-`+recordAnswer+`"`) || strings.Contains(req.Text, "thinking-"+recordAnswer) {
			t.Fatalf("local=%v: bodies not recorded by the llmrec_text_v1 rules", local)
		}
	}
	// transcript 세션이 있으면 그 값이 행 session이다(기존 회차 호출 의미 그대로).
	profile := recordProfile(t, pg)
	ctx := transcript.WithSessionID(outOfRunContext(t, "out-of-run-"+uuid.NewString(), "candidate-8-analysis"), "exp909-planner")
	if err := runRecorder(t, WrapOutOfRunRecords(&captureStatusProvider{}, pg, "fixture-model", profile, true), ctx, false, recordRequest("")); err != nil {
		t.Fatal(err)
	}
	if _, rec, _ := storedRecords(t, pg, profile, recordPrompt); rec == nil || rec.SessionID != "exp909-planner" {
		t.Fatalf("transcript session did not win: %+v", rec)
	}
}

// 회차 밖 로컬 호출은 숫자만 담는 Capture의 마지막 상태로 401·429·5xx를 가른다. 본문·오류 글은 싣지 않는다.
func TestOutOfRunRecorderClassifiesLocalCaptureStatus(t *testing.T) {
	pg := recordPG(t)
	for _, tc := range []struct {
		status int
		want   string
	}{
		{401, "http_unauthorized"}, {429, "http_rate_limited"}, {503, "http_server_error"}, {404, "http_client_error"}, {0, "model_error"},
	} {
		profile := recordProfile(t, pg)
		provider := &captureStatusProvider{recordProvider: recordProvider{refuse: true}, status: tc.status}
		recorder := WrapOutOfRunRecords(provider, pg, "fixture-model", profile, true)
		err := runRecorder(t, recorder, outOfRunContext(t, "out-of-run-"+uuid.NewString(), "candidate-9-verdict"), false, recordRequest(" "+recordProtected))
		if !errors.Is(err, errRecordRefused) {
			t.Fatalf("status=%d: provider error changed: %v", tc.status, err)
		}
		count, rec, leaked := storedRecords(t, pg, profile, recordProtected)
		if count != 1 || leaked != 0 || rec.Status != "error" || rec.Error != tc.want || rec.RequestBody != "" || rec.ResponseBody != "" {
			t.Fatalf("status=%d: row = %+v leaked=%d", tc.status, rec, leaked)
		}
		if usageRows(t, pg, profile) != 0 {
			t.Fatalf("status=%d: out-of-run recorder wrote a metering row", tc.status)
		}
	}
}

// 이 프로세스가 회차 기록량을 읽어 둔 뒤 다른 프로세스(실행 단계)가 같은 회차에 썼다. 회차 밖 감싸기는 쓰기 전에 다시 읽어
// 회차 총량이 상한을 넘지 않는다. 다시 읽지 않는 감싸기라면 넘었을 양이다(캐시만 믿은 경우).
func TestOutOfRunRecorderRefreshesRunBytesWrittenByAnotherProcess(t *testing.T) {
	pg := recordPG(t)
	const limit = 8 << 10
	saved := runRecordBudget
	runRecordBudget = newRecordBudget(limit)
	t.Cleanup(func() { runRecordBudget = saved })

	profile := recordProfile(t, pg)
	task := "out-of-run-" + uuid.NewString()
	ctx := WithTaskID(t.Context(), task)
	if err := runRecorder(t, WrapRecordsOnly(&recordProvider{}, pg, "fixture-model", profile), ctx, false, recordRequest("")); err != nil {
		t.Fatal(err)
	}
	cached := runRecordBudget.used[task]
	// 다른 프로세스의 행: 이 프로세스 캐시에는 없다.
	other := strings.Repeat("x", limit-int(cached)-64)
	if err := pg.InsertLLMRecord(&db.LLMRecord{Model: "fixture-model", ProfileName: profile, TaskID: task, Status: "ok", RequestBody: other}); err != nil {
		t.Fatal(err)
	}
	if err := runRecorder(t, WrapOutOfRunRecords(&recordProvider{}, pg, "fixture-model", profile, true), outOfRunContext(t, task, "candidate-10-analysis"), false, recordRequest("")); err != nil {
		t.Fatal(err)
	}
	total, err := pg.LLMRecordBytesForTask(task)
	if err != nil {
		t.Fatal(err)
	}
	if total > limit {
		t.Fatalf("run bytes %d exceed limit %d after another process wrote", total, limit)
	}
	var rows int
	if err := pg.QueryRow(`SELECT count(*) FROM llm_records WHERE task_id=$1 AND session_id='candidate-10-analysis' AND input_tokens=11`, task).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("out-of-run row (metadata) must still be written: rows=%d err=%v", rows, err)
	}
	if runRecordBudget.pending[task] != 0 {
		t.Fatalf("pending bytes left after stored rows: %d", runRecordBudget.pending[task])
	}
}
