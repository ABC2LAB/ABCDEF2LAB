//go:build linux

package llmrec

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"iter"
	"os"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/diagnosticlog"
	"github.com/Autumn-27/artex/llmpolicy"
	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/transcript"
	"github.com/google/uuid"
)

const (
	recordPrompt = "fixture-record-prompt-3b1d"
	recordAnswer = "fixture-record-answer-9c2e"
	// recordProtected는 보내기 전 검사가 막는 보호 값 자리다. 응답이 없던 호출의 기록에 나오면 안 된다.
	recordProtected = "fixture-protected-value-51aa"
)

var errRecordRefused = errors.New("refused before send: " + recordProtected)

// recordProvider는 보내기 전에 거절하는 호출(응답 사건 없이 오류만)과 응답한 호출을 흉내 낸다.
type recordProvider struct {
	refuse, failMid bool
	// empty는 오류 없이 응답 사건 0개로 끝나는 스트림이다.
	empty bool
	// httpStatus는 거절 전에 OpenRouter transport처럼 상태 칸에 남길 HTTP 상태다(0이면 남기지 않음).
	httpStatus int
	calls      int
	sawCapture bool
	role       string
}

func (p *recordProvider) observe(ctx context.Context) {
	p.calls++
	p.sawCapture = CaptureFrom(ctx) != nil
	p.role = diagnosticlog.RoleFrom(ctx)
}

func (p *recordProvider) answer() llm.Message {
	return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
		{Type: llm.BlockThinking, Thinking: "thinking-" + recordAnswer},
		llm.TextBlock(recordAnswer),
		{Type: llm.BlockToolUse, ID: "call-1", Name: "bash", Input: json.RawMessage(`{"command":"id"}`)},
	}}
}

func (p *recordProvider) Complete(ctx context.Context, _ llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	p.observe(ctx)
	if p.refuse {
		if p.httpStatus != 0 {
			llmpolicy.ObserveOpenRouterHTTPStatus(ctx, p.httpStatus)
		}
		return llm.Message{}, "", llm.Usage{}, errRecordRefused
	}
	return p.answer(), "tool_use", llm.Usage{InputTokens: 11, OutputTokens: 5}, nil
}

func (p *recordProvider) Stream(ctx context.Context, _ llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		p.observe(ctx)
		if p.empty {
			return
		}
		if p.refuse {
			if p.httpStatus != 0 {
				llmpolicy.ObserveOpenRouterHTTPStatus(ctx, p.httpStatus)
			}
			yield(llm.StreamEvent{}, errRecordRefused)
			return
		}
		for _, ev := range []llm.StreamEvent{
			{Type: llm.SEMessageStart, Usage: llm.Usage{InputTokens: 11}},
			{Type: llm.SEThinkingDelta, Text: "thinking-" + recordAnswer},
			{Type: llm.SETextDelta, Text: recordAnswer},
			{Type: llm.SEToolUseStart, ToolID: "call-1", ToolName: "bash"},
			{Type: llm.SEToolInputJSON, Text: `{"command":"id"}`},
			{Type: llm.SEMessageDelta, StopReason: "tool_use", Usage: llm.Usage{OutputTokens: 5}},
		} {
			if !yield(ev, nil) {
				return
			}
		}
		if p.failMid {
			yield(llm.StreamEvent{}, errors.New("stream broke"))
			return
		}
		yield(llm.StreamEvent{Type: llm.SEMessageStop}, nil)
	}
}

func recordRequest(extra string) llm.CompletionRequest {
	return llm.CompletionRequest{
		System:    []string{"system " + recordPrompt + extra},
		Messages:  []llm.Message{{Role: llm.RoleUser, Content: []llm.ContentBlock{llm.TextBlock("user " + recordPrompt + extra)}}},
		Tools:     []llm.ToolSchema{{Name: "bash", Description: "run", InputSchema: map[string]any{"type": "object"}}},
		MaxTokens: 256,
	}
}

func recordPG(t *testing.T) *db.DB {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ARTEX_PG_DSN"))
	if dsn == "" {
		t.Skip("requires isolated ARTEX_PG_DSN")
	}
	pg, err := db.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pg.Close() })
	if err := pg.EnsureLLMRecordsTable(); err != nil {
		t.Fatal(err)
	}
	if err := pg.EnsureLLMUsageTable(); err != nil {
		t.Fatal(err)
	}
	return pg
}

func recordProfile(t *testing.T, pg *db.DB) string {
	t.Helper()
	profile := "llmrec-record-" + uuid.NewString()
	t.Cleanup(func() {
		if _, err := pg.Exec(`DELETE FROM llm_records WHERE profile_name=$1`, profile); err != nil {
			t.Error("record cleanup failed")
		}
		if _, err := pg.Exec(`DELETE FROM llm_usage WHERE profile_name=$1`, profile); err != nil {
			t.Error("usage cleanup failed")
		}
	})
	return profile
}

func runRecorder(t *testing.T, recorder *Recorder, ctx context.Context, stream bool, req llm.CompletionRequest) error {
	t.Helper()
	if !stream {
		_, _, _, err := recorder.Complete(ctx, req)
		return err
	}
	var returned error
	for _, err := range recorder.Stream(ctx, req) {
		if err != nil {
			returned = err
		}
	}
	return returned
}

// storedRecords는 이 프로필의 행 수와 마지막 행, 그리고 행 전체(JSON)에 needle이 든 행 수다.
func storedRecords(t *testing.T, pg *db.DB, profile, needle string) (int, *db.LLMRecord, int) {
	t.Helper()
	var count, leaked int
	if err := pg.QueryRow(`SELECT count(*), count(*) FILTER (WHERE strpos(row_to_json(r)::text,$2)>0) FROM llm_records r WHERE profile_name=$1`, profile, needle).Scan(&count, &leaked); err != nil {
		t.Fatal(err)
	}
	if count == 0 {
		return 0, nil, leaked
	}
	var id int64
	if err := pg.QueryRow(`SELECT max(id) FROM llm_records WHERE profile_name=$1`, profile).Scan(&id); err != nil {
		t.Fatal(err)
	}
	rec, err := pg.GetLLMRecord(id)
	if err != nil {
		t.Fatal(err)
	}
	return count, rec, leaked
}

func usageRows(t *testing.T, pg *db.DB, profile string) int {
	t.Helper()
	var n int
	if err := pg.QueryRow(`SELECT count(*) FROM llm_usage WHERE profile_name=$1`, profile).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func decodeRecorded(t *testing.T, field string) recordedText {
	t.Helper()
	var out recordedText
	if err := json.Unmarshal([]byte(field), &out); err != nil || out.Format != recordFormat {
		t.Fatalf("body field is not a %s envelope: %v", recordFormat, err)
	}
	return out
}

func TestRecorderStoresAnsweredPromptAndResponse(t *testing.T) {
	pg := recordPG(t)
	for _, stream := range []bool{false, true} {
		profile := recordProfile(t, pg)
		provider := &recordProvider{}
		recorder := Wrap(provider, pg, "fixture-model", profile, "", "", func() bool { return true })
		ctx := transcript.WithSessionID(t.Context(), "exp901-worker-"+uuid.NewString())
		if err := runRecorder(t, recorder, ctx, stream, recordRequest("")); err != nil {
			t.Fatal(err)
		}
		count, rec, _ := storedRecords(t, pg, profile, recordPrompt)
		if count != 1 || rec.Status != "ok" || rec.Error != "" || rec.RawRequest != "" || rec.RawResponse != "" || rec.InputTokens != 11 || rec.OutputTokens != 5 {
			t.Fatalf("stream=%v: answered row = %+v", stream, rec)
		}
		prompt, answer := decodeRecorded(t, rec.RequestBody), decodeRecorded(t, rec.ResponseBody)
		for _, field := range []recordedText{prompt, answer} {
			sum := sha256.Sum256([]byte(field.Text))
			if field.Text == "" || field.Bytes != len(field.Text) || field.SHA256 != hex.EncodeToString(sum[:]) || field.OmittedBytes != 0 {
				t.Fatalf("stream=%v: body size/hash wrong: %+v", stream, field)
			}
		}
		if !strings.Contains(prompt.Text, "system "+recordPrompt) || !strings.Contains(prompt.Text, "user "+recordPrompt) {
			t.Fatalf("stream=%v: prompt not recorded: %s", stream, prompt.Text)
		}
		if !strings.Contains(answer.Text, recordAnswer) || !strings.Contains(answer.Text, `"input":{"command":"id"}`) || !strings.Contains(answer.Text, `"thinking_bytes":35`) {
			t.Fatalf("stream=%v: response not recorded: %s", stream, answer.Text)
		}
		// 이번 턴 추론은 응답 칸에 싣는다(스트림이면 조각을 모은 글).
		if !strings.Contains(answer.Text, `"reasoning":"thinking-`+recordAnswer+`"`) || strings.Contains(prompt.Text, "thinking-"+recordAnswer) {
			t.Fatalf("stream=%v: reasoning not recorded in the response only: %s", stream, answer.Text)
		}
	}
}

// 보내기 전 검사에 걸린 호출 모양(응답 사건 없이 오류)은 본문을 남기지 않고 고정 사유만 남긴다.
func TestRecorderStoresNoBodyForUnansweredCall(t *testing.T) {
	pg := recordPG(t)
	for _, stream := range []bool{false, true} {
		profile := recordProfile(t, pg)
		provider := &recordProvider{refuse: true}
		recorder := Wrap(provider, pg, "fixture-model", profile, "", "", func() bool { return true })
		ctx := transcript.WithSessionID(t.Context(), "exp902-worker-"+uuid.NewString())
		if err := runRecorder(t, recorder, ctx, stream, recordRequest(" "+recordProtected)); !errors.Is(err, errRecordRefused) {
			t.Fatalf("stream=%v: provider refusal changed: %v", stream, err)
		}
		count, rec, leaked := storedRecords(t, pg, profile, recordProtected)
		if count != 1 || leaked != 0 || rec.Status != "error" || rec.Error != "model_error" || rec.RequestBody != "" || rec.ResponseBody != "" || rec.RawRequest != "" || rec.RawResponse != "" {
			t.Fatalf("stream=%v: unanswered row = %+v leaked=%d", stream, rec, leaked)
		}
		if _, _, promptLeak := storedRecords(t, pg, profile, recordPrompt); promptLeak != 0 {
			t.Fatalf("stream=%v: unanswered prompt stored", stream)
		}
		if usageRows(t, pg, profile) != 1 {
			t.Fatalf("stream=%v: metering row missing", stream)
		}
	}
}

func TestRecorderMidStreamFailureKeepsAnsweredBodies(t *testing.T) {
	pg := recordPG(t)
	profile := recordProfile(t, pg)
	recorder := Wrap(&recordProvider{failMid: true}, pg, "fixture-model", profile, "", "", func() bool { return true })
	ctx := transcript.WithSessionID(t.Context(), "exp903-worker-"+uuid.NewString())
	if err := runRecorder(t, recorder, ctx, true, recordRequest("")); err == nil {
		t.Fatal("mid-stream failure was swallowed")
	}
	count, rec, _ := storedRecords(t, pg, profile, recordPrompt)
	if count != 1 || rec.Status != "error" || rec.Error != "model_error" || !strings.Contains(decodeRecorded(t, rec.ResponseBody).Text, recordAnswer) {
		t.Fatalf("answered-then-failed row = %+v", rec)
	}
}

// 꺼져 있으면 기록 행이 없고 사용량·문맥은 기록 기능 전과 같다.
func TestRecorderOffWritesNoRecordAndKeepsMetering(t *testing.T) {
	pg := recordPG(t)
	for _, stream := range []bool{false, true} {
		profile := recordProfile(t, pg)
		provider := &recordProvider{}
		recorder := Wrap(provider, pg, "fixture-model", profile, "", "", func() bool { return false })
		ctx := transcript.WithSessionID(t.Context(), "exp904-worker-"+uuid.NewString())
		if err := runRecorder(t, recorder, ctx, stream, recordRequest("")); err != nil {
			t.Fatal(err)
		}
		if count, _, _ := storedRecords(t, pg, profile, recordPrompt); count != 0 || usageRows(t, pg, profile) != 1 {
			t.Fatalf("stream=%v: off recorder rows=%d", stream, count)
		}
		if provider.sawCapture || provider.role != "worker" {
			t.Fatalf("stream=%v: off context changed capture=%v role=%q", stream, provider.sawCapture, provider.role)
		}
	}
}

// 기록 전용 감싸기는 사용량 행·진단 사건·Capture·역할 문맥을 건드리지 않고 기록 행만 쓴다.
func TestRecordsOnlyRecorderLeavesMeteringAndContextAlone(t *testing.T) {
	pg := recordPG(t)
	for _, stream := range []bool{false, true} {
		profile := recordProfile(t, pg)
		log, err := diagnosticlog.Create(t.TempDir(), "run", 42, "synthetic-run")
		if err != nil {
			t.Fatal(err)
		}
		ctx := diagnosticlog.WithRole(diagnosticlog.With(WithTaskID(t.Context(), "42"), log), "planner")
		ctx = transcript.WithSessionID(ctx, "exp905-worker-"+uuid.NewString())
		provider := &recordProvider{}
		recorder := WrapRecordsOnly(provider, pg, "fixture-model", profile)
		if err := runRecorder(t, recorder, ctx, stream, recordRequest("")); err != nil {
			t.Fatal(err)
		}
		if err := log.Close(); err != nil {
			t.Fatal(err)
		}
		if provider.sawCapture || provider.role != "planner" {
			t.Fatalf("stream=%v: records-only changed context capture=%v role=%q", stream, provider.sawCapture, provider.role)
		}
		if usageRows(t, pg, profile) != 0 {
			t.Fatalf("stream=%v: records-only wrote a metering row", stream)
		}
		if count, rec, _ := storedRecords(t, pg, profile, recordPrompt); count != 1 || rec.TaskID != "42" || !strings.Contains(decodeRecorded(t, rec.RequestBody).Text, recordPrompt) {
			t.Fatalf("stream=%v: records-only row missing: %+v", stream, rec)
		}
		f, err := os.Open(log.Path())
		if err != nil {
			t.Fatal(err)
		}
		scanner := bufio.NewScanner(f)
		for scanner.Scan() {
			if strings.Contains(scanner.Text(), `"component":"llmrec"`) {
				t.Fatalf("stream=%v: records-only emitted a diagnostic event", stream)
			}
		}
		_ = f.Close()
	}
}

// 오류 없이 응답 사건 0개로 끝난 스트림은 응답이 없던 호출이다: status=error, error=no_response, 본문 없음(동찬 리뷰 P2).
func TestRecorderEmptyStreamIsUnansweredError(t *testing.T) {
	pg := recordPG(t)
	for _, recordsOnly := range []bool{false, true} {
		profile := recordProfile(t, pg)
		provider := &recordProvider{empty: true}
		recorder := Wrap(provider, pg, "fixture-model", profile, "", "", func() bool { return true })
		if recordsOnly {
			recorder = WrapRecordsOnly(provider, pg, "fixture-model", profile)
		}
		ctx := transcript.WithSessionID(t.Context(), "exp907-worker-"+uuid.NewString())
		if err := runRecorder(t, recorder, ctx, true, recordRequest("")); err != nil {
			t.Fatalf("recordsOnly=%v: empty stream returned %v", recordsOnly, err)
		}
		count, rec, leaked := storedRecords(t, pg, profile, recordPrompt)
		if provider.calls != 1 || count != 1 || leaked != 0 || rec.Status != "error" || rec.Error != "no_response" || rec.RequestBody != "" || rec.ResponseBody != "" {
			t.Fatalf("recordsOnly=%v: empty stream row = %+v leaked=%d", recordsOnly, rec, leaked)
		}
	}
}

// 제품 OpenRouter 설치의 기록 전용 감싸기는 Capture가 없고 제공자 감싸기가 HTTP 오류를 오류 하나로 바꾼다. transport가
// 상태 칸에 남긴 숫자로 401·429·5xx를 가르고, 오류 글·본문은 싣지 않는다(동찬 리뷰 P2).
func TestRecordsOnlyRecorderClassifiesOpenRouterHTTPStatus(t *testing.T) {
	pg := recordPG(t)
	for _, stream := range []bool{false, true} {
		for _, tc := range []struct {
			status int
			want   string
		}{
			{401, "http_unauthorized"}, {429, "http_rate_limited"}, {502, "http_server_error"}, {400, "http_client_error"}, {0, "model_error"},
		} {
			profile := recordProfile(t, pg)
			provider := &recordProvider{refuse: true, httpStatus: tc.status}
			recorder := WrapRecordsOnly(provider, pg, "fixture-model", profile)
			ctx := transcript.WithSessionID(t.Context(), "exp908-worker-"+uuid.NewString())
			if err := runRecorder(t, recorder, ctx, stream, recordRequest(" "+recordProtected)); !errors.Is(err, errRecordRefused) {
				t.Fatalf("stream=%v status=%d: provider error changed: %v", stream, tc.status, err)
			}
			count, rec, leaked := storedRecords(t, pg, profile, recordProtected)
			if provider.sawCapture || count != 1 || leaked != 0 || rec.Status != "error" || rec.Error != tc.want || rec.RequestBody != "" || rec.ResponseBody != "" {
				t.Fatalf("stream=%v status=%d: row = %+v leaked=%d capture=%v", stream, tc.status, rec, leaked, provider.sawCapture)
			}
			if usageRows(t, pg, profile) != 0 {
				t.Fatalf("stream=%v status=%d: records-only wrote a metering row", stream, tc.status)
			}
		}
	}
}

// 회차 상한은 표지·사유 코드까지 센다: 본문이 안 들어가면 표지, 표지도 안 들어가면 본문 칸을 비우고, 사유 코드도 안
// 들어가면 비운다. 상한에 닿은 뒤 호출이 이어져도 회차 총량(LLMRecordBytesForTask)은 상한을 넘지 않는다(동찬 리뷰 P2).
func TestRecorderRunLimitCountsMarkersAndNeverExceedsLimit(t *testing.T) {
	pg := recordPG(t)
	const limit = 8 << 10
	saved := runRecordBudget
	runRecordBudget = newRecordBudget(limit)
	t.Cleanup(func() { runRecordBudget = saved })

	profile := recordProfile(t, pg)
	recorder := WrapRecordsOnly(&recordProvider{}, pg, "fixture-model", profile)
	req, msg := recordRequest(""), (&recordProvider{}).answer()
	choices := recorder.bodyChoices(recordedCall{request: &req, response: &msg, stopReason: "tool_use", usage: llm.Usage{InputTokens: 11, OutputTokens: 5}})
	if len(choices) != 2 {
		t.Fatalf("answered call choices = %d, want body and marker", len(choices))
	}
	full, marker := choices[0].bytes(), choices[1].bytes()
	if full >= limit || marker >= full || marker == 0 {
		t.Fatalf("fixture sizes do not test the boundary: full=%d marker=%d", full, marker)
	}

	run := func(task string, provider *recordProvider) *db.LLMRecord {
		t.Helper()
		ctx := WithTaskID(transcript.WithSessionID(t.Context(), "exp906-worker-"+uuid.NewString()), task)
		_ = runRecorder(t, WrapRecordsOnly(provider, pg, "fixture-model", profile), ctx, false, req)
		var id int64
		if err := pg.QueryRow(`SELECT max(id) FROM llm_records WHERE task_id=$1`, task).Scan(&id); err != nil {
			t.Fatal(err)
		}
		rec, err := pg.GetLLMRecord(id)
		if err != nil {
			t.Fatal(err)
		}
		return rec
	}
	stored := func(task string) int64 {
		t.Helper()
		n, err := pg.LLMRecordBytesForTask(task)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	prefill := func(n int) string {
		t.Helper()
		task := "limit-" + uuid.NewString()
		if err := pg.InsertLLMRecord(&db.LLMRecord{TaskID: task, ProfileName: profile, Status: "ok", RequestBody: strings.Repeat("x", n)}); err != nil {
			t.Fatal(err)
		}
		return task
	}

	// 상한 아래 회차는 본문 그대로.
	fresh := "limit-fresh-" + uuid.NewString()
	if rec := run(fresh, &recordProvider{}); !strings.Contains(decodeRecorded(t, rec.RequestBody).Text, recordPrompt) || stored(fresh) != full {
		t.Fatalf("a run under the limit lost its body: stored=%d full=%d", stored(fresh), full)
	}

	// 다른 프로세스가 표지 하나만큼 남기고 쓴 회차: 표지가 딱 들어가고 총량이 상한과 같다.
	exact := prefill(limit - int(marker))
	rec := run(exact, &recordProvider{})
	for _, field := range []recordedText{decodeRecorded(t, rec.RequestBody), decodeRecorded(t, rec.ResponseBody)} {
		if field.Dropped != droppedRunLimit || field.Text != "" || field.Head != "" || field.Bytes == 0 || field.OmittedBytes != field.Bytes || len(field.SHA256) != sha256.Size*2 {
			t.Fatalf("over-limit body = %+v", field)
		}
	}
	if rec.Status != "ok" || rec.InputTokens != 11 || stored(exact) != limit {
		t.Fatalf("marker row = %+v stored=%d", rec, stored(exact))
	}
	// 상한에 닿은 회차에 호출이 이어져도 글 칸은 비고 행(토큰·상태)은 남는다.
	for i := 0; i < 3; i++ {
		rec = run(exact, &recordProvider{})
		if rec.RequestBody != "" || rec.ResponseBody != "" || rec.Error != "" || rec.Status != "ok" || rec.InputTokens != 11 {
			t.Fatalf("call %d after the limit = %+v", i, rec)
		}
	}
	rec = run(exact, &recordProvider{refuse: true, httpStatus: 429})
	if rec.Error != "" || rec.Status != "error" || stored(exact) != limit {
		t.Fatalf("unanswered call after the limit = %+v stored=%d", rec, stored(exact))
	}

	// 표지가 1바이트 모자란 회차: 본문 칸을 비운다.
	short := prefill(limit - int(marker) + 1)
	if rec := run(short, &recordProvider{}); rec.RequestBody != "" || rec.ResponseBody != "" || stored(short) > limit {
		t.Fatalf("marker over the limit was stored: %+v stored=%d", rec, stored(short))
	}

	// 사유 코드만 남는 호출도 상한 안에서: 들어가면 남기고, 안 들어가면 비운다(status는 error 그대로).
	room := prefill(limit - len("http_rate_limited"))
	if rec := run(room, &recordProvider{refuse: true, httpStatus: 429}); rec.Error != "http_rate_limited" || stored(room) != limit {
		t.Fatalf("error code that fits was not kept: %+v stored=%d", rec, stored(room))
	}
	tight := prefill(limit - len("http_rate_limited") + 1)
	if rec := run(tight, &recordProvider{refuse: true, httpStatus: 429}); rec.Error != "" || rec.Status != "error" || stored(tight) > limit {
		t.Fatalf("error code over the limit was stored: %+v stored=%d", rec, stored(tight))
	}
}
