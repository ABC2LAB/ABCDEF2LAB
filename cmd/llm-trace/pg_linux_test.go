package main

import (
	"bufio"
	"context"
	"encoding/json"
	"iter"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/llmrec"
	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/transcript"
	"github.com/google/uuid"
)

// scriptedProvider는 호출마다 정해 둔 답(추론 + 도구 호출)을 돌려준다.
type scriptedProvider struct{ answers []llm.Message }

func (p *scriptedProvider) Complete(context.Context, llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	answer := p.answers[0]
	p.answers = p.answers[1:]
	return answer, "tool_use", llm.Usage{InputTokens: 100, OutputTokens: 20}, nil
}

func (p *scriptedProvider) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(func(llm.StreamEvent, error) bool) {}
}

func traceDSN(t *testing.T) string {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ARTEX_PG_DSN"))
	if dsn == "" {
		t.Skip("requires isolated ARTEX_PG_DSN")
	}
	return dsn
}

func answerWith(reasoning string) llm.Message {
	return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
		{Type: llm.BlockThinking, Thinking: reasoning},
		{Type: llm.BlockToolUse, ID: "call-1", Name: "bash", Input: json.RawMessage(`{"command":"curl -s /api/users/2"}`)},
	}}
}

// 실제 llmrec Recorder가 쓴 행을 읽어, 추론·새 입력(도구 오류 결과)·반복 표시가 분석 파일에 나오는지 본다.
func TestTraceReadsRecorderRows(t *testing.T) {
	dsn := traceDSN(t)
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
	task := "trace-" + uuid.NewString()
	t.Cleanup(func() { _, _ = pg.Exec(`DELETE FROM llm_records WHERE task_id=$1`, task) })
	provider := &scriptedProvider{answers: []llm.Message{answerWith("first-think: try user 2"), answerWith("second-think: retry same")}}
	recorder := llmrec.Wrap(provider, pg, "fixture-model", "trace-"+uuid.NewString(), "", "", func() bool { return true })
	ctx := transcript.WithSessionID(llmrec.WithTaskID(t.Context(), task), "exp7-worker-i1")

	history := []llm.Message{llm.UserText("check access to /api/users/{id}")}
	first, _, _, err := recorder.Complete(ctx, llm.CompletionRequest{System: []string{"system"}, Messages: history, MaxTokens: 256})
	if err != nil {
		t.Fatal(err)
	}
	history = append(history, first, llm.Message{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.BlockToolResult, ToolUseID: "call-1", IsError: true,
		Content: []llm.ContentBlock{llm.TextBlock("blocked: method not approved")}}}})
	if _, _, _, err := recorder.Complete(ctx, llm.CompletionRequest{System: []string{"system"}, Messages: history, MaxTokens: 256}); err != nil {
		t.Fatal(err)
	}

	env := func(key string) string {
		if key == dsnEnvironment {
			return dsn
		}
		return ""
	}
	var listOut, listErr strings.Builder
	if code := run(t.Context(), []string{"--list"}, env, &listOut, &listErr); code != 0 || !strings.Contains(listOut.String(), `"task_id":"`+task+`","calls":2`) {
		t.Fatalf("list: code=%d out=%s err=%s", code, listOut.String(), listErr.String())
	}
	out := filepath.Join(t.TempDir(), "trace")
	var stdout, stderr strings.Builder
	if code := run(t.Context(), []string{"--task-id", task, "--out", out}, env, &stdout, &stderr); code != 0 {
		t.Fatalf("trace: code=%d err=%s", code, stderr.String())
	}
	var summary traceSummary
	if err := json.Unmarshal([]byte(stdout.String()), &summary); err != nil || summary.Calls != 2 || summary.Sessions != 1 || summary.Flags[flagRepeatToolCall] != 1 || summary.Flags[flagToolError] != 1 {
		t.Fatalf("summary = %s (%v)", stdout.String(), err)
	}
	f, err := os.Open(filepath.Join(out, "calls.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var calls []call
	scanner := bufio.NewScanner(f)
	scanner.Buffer(nil, 1<<20)
	for scanner.Scan() {
		var c call
		if err := json.Unmarshal(scanner.Bytes(), &c); err != nil {
			t.Fatal(err)
		}
		calls = append(calls, c)
	}
	if len(calls) != 2 {
		t.Fatalf("calls = %d", len(calls))
	}
	if calls[0].Reasoning != "first-think: try user 2" || calls[0].Worker != "worker" || calls[0].NewInput[0].Blocks[0].Text != "check access to /api/users/{id}" {
		t.Fatalf("first call = %+v", calls[0])
	}
	second := calls[1]
	if second.Reasoning != "second-think: retry same" || len(second.NewInput) != 1 || second.NewInput[0].Blocks[0].Text != "blocked: method not approved" ||
		!second.NewInput[0].Blocks[0].IsError || second.RepeatOf != calls[0].ID {
		t.Fatalf("second call = %+v", second)
	}
	// 같은 출력 경로로 다시 돌리면 덮어쓰지 않는다.
	stderr.Reset()
	if code := run(t.Context(), []string{"--task-id", task, "--out", out}, env, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "output_exists") {
		t.Fatalf("rerun: code=%d err=%s", code, stderr.String())
	}
	// 기록이 없는 회차는 디렉터리를 만들지 않는다.
	empty := filepath.Join(t.TempDir(), "empty")
	stderr.Reset()
	if code := run(t.Context(), []string{"--task-id", "no-such-" + task, "--out", empty}, env, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "no_records") {
		t.Fatalf("empty: code=%d err=%s", code, stderr.String())
	}
	if _, err := os.Stat(empty); !os.IsNotExist(err) {
		t.Fatalf("empty run left %s", empty)
	}
}
