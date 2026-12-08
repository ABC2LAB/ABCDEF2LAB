package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func toolCallOf(name, input string) toolCall {
	return toolCall{Name: name, Input: json.RawMessage(input)}
}

func TestMarkFlagsFindsRepeatsWithinASessionOnly(t *testing.T) {
	s, other := &sessionInfo{seen: map[string]int64{}}, &sessionInfo{seen: map[string]int64{}}
	first := call{ID: 10, Status: "ok", ToolCalls: []toolCall{toolCallOf("bash", `{"command": "id"}`)}}
	markFlags(&first, s)
	again := call{ID: 11, Status: "ok", ToolCalls: []toolCall{toolCallOf("bash", `{"command":"id"}`)}}
	markFlags(&again, s)
	if len(first.Flags) != 0 || again.RepeatOf != 10 || !hasFlag(again.Flags, flagRepeatToolCall) {
		t.Fatalf("first=%v again=%v repeatOf=%d", first.Flags, again.Flags, again.RepeatOf)
	}
	elsewhere := call{ID: 12, Status: "ok", ToolCalls: []toolCall{toolCallOf("bash", `{"command":"id"}`)}}
	markFlags(&elsewhere, other)
	if len(elsewhere.Flags) != 0 {
		t.Fatalf("repeat across sessions flagged: %v", elsewhere.Flags)
	}
	differentInput := call{ID: 13, Status: "ok", ToolCalls: []toolCall{toolCallOf("bash", `{"command":"whoami"}`)}}
	markFlags(&differentInput, s)
	if len(differentInput.Flags) != 0 {
		t.Fatalf("different input flagged: %v", differentInput.Flags)
	}
}

func TestMarkFlagsMarksStuckSignals(t *testing.T) {
	cases := []struct {
		name string
		call call
		want []string
	}{
		{"tool error", call{Status: "ok", Text: "retry", NewInput: []inputMessage{{Role: "user", Blocks: []block{{Kind: "tool_result", IsError: true}}}}}, []string{flagToolError}},
		{"call error", call{Status: "error", Error: "timeout"}, []string{flagCallError}},
		{"max tokens", call{Status: "ok", StopReason: "max_tokens", Text: "cut"}, []string{flagMaxTokens}},
		{"no action", call{Status: "ok", StopReason: "stop"}, []string{flagNoAction}},
		{"clipped", call{Status: "ok", Text: "x", NewInputPartial: true, ReasoningPartial: true}, []string{flagInputClipped, flagReasonClipped}},
		{"missing body", call{Status: "ok", Response: bodyState{Dropped: "run_record_limit"}}, []string{flagNoAction, flagBodyMissing}},
		{"plain answer", call{Status: "ok", StopReason: "stop", Text: "done"}, nil},
	}
	for _, tc := range cases {
		c := tc.call
		markFlags(&c, &sessionInfo{seen: map[string]int64{}})
		if strings.Join(c.Flags, ",") != strings.Join(tc.want, ",") {
			t.Fatalf("%s: flags=%v want %v", tc.name, c.Flags, tc.want)
		}
	}
}

func TestReportWritesAllFiles(t *testing.T) {
	dir := t.TempDir()
	rep, err := newReport("42", dir)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 8, 3, 0, 0, 0, time.UTC)
	longReasoning := "think-start " + strings.Repeat("x", reasoningHead+reasoningTail) + " think-end"
	calls := []call{
		{ID: 1, Time: at, Session: "exp7-planner", Worker: "planner", Status: "ok", StopReason: "tool_use", Reasoning: longReasoning,
			ToolCalls: []toolCall{toolCallOf("add_intent", `{"title":"check /api/users/{id}"}`)}, NewInput: []inputMessage{{Role: "user", Blocks: []block{{Kind: "text", Text: "round input"}}}}},
		{ID: 2, Time: at.Add(time.Second), Session: "exp7-worker-i1", Worker: "worker", Status: "ok", StopReason: "tool_use", ToolCalls: []toolCall{toolCallOf("bash", `{"command":"id"}`)}},
		{ID: 3, Time: at.Add(2 * time.Second), Session: "exp7-worker-i1", Worker: "worker", Status: "ok", StopReason: "tool_use", ToolCalls: []toolCall{toolCallOf("bash", `{"command":"id"}`)}},
	}
	for _, c := range calls {
		if err := rep.add(c); err != nil {
			t.Fatal(err)
		}
	}
	if err := rep.finish(); err != nil {
		t.Fatal(err)
	}
	overview := readFile(t, filepath.Join(dir, "overview.md"))
	for _, want := range []string{"호출 3개 · 세션 2개", "planner 1 · worker 2", "repeat_tool_call 1", "(첫 호출 #2)"} {
		if !strings.Contains(overview, want) {
			t.Fatalf("overview lacks %q:\n%s", want, overview)
		}
	}
	timeline := readFile(t, filepath.Join(dir, "timeline.md"))
	if !strings.Contains(timeline, `#1 03:00:00.000 s1 planner · stop=tool_use · 0/0 · add_intent({"title":"check /api/users/{id}"})`) {
		t.Fatalf("timeline:\n%s", timeline)
	}
	planner := readFile(t, filepath.Join(dir, "sessions", "001-exp7-planner.md"))
	if !strings.Contains(planner, "think-start") || !strings.Contains(planner, "think-end") || !strings.Contains(planner, "자 줄임") || !strings.Contains(planner, "round input") {
		t.Fatalf("planner session:\n%s", planner)
	}
	lines := 0
	f, err := os.Open(filepath.Join(dir, "calls.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	scanner.Buffer(nil, 1<<20)
	for scanner.Scan() {
		var c call
		if err := json.Unmarshal(scanner.Bytes(), &c); err != nil {
			t.Fatal(err)
		}
		if c.ID == 1 && c.Reasoning != longReasoning {
			t.Fatal("calls.jsonl shortened the reasoning")
		}
		lines++
	}
	if lines != len(calls) {
		t.Fatalf("calls.jsonl lines=%d", lines)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestCheckOutputDirRefusesUnsafeTargets(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	existing := filepath.Join(root, "existing")
	if err := os.Mkdir(existing, 0o700); err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		filepath.Join(repo, "sub", "out"):     "output_inside_repository",
		existing:                              "output_exists",
		filepath.Join(root, "missing", "out"): "output_parent_missing",
	}
	for path, want := range cases {
		_, err := checkOutputDir(path)
		var got failure
		if !errors.As(err, &got) || string(got) != want {
			t.Fatalf("%s: err=%v want %s", path, err, want)
		}
	}
	ok, err := checkOutputDir(filepath.Join(root, "new"))
	if err != nil || ok != filepath.Join(root, "new") {
		t.Fatalf("new dir: %q %v", ok, err)
	}
}

func TestPublishOutputRefusesExistingTarget(t *testing.T) {
	root := t.TempDir()
	work := filepath.Join(root, "work")
	target := filepath.Join(root, "target")
	if err := os.Mkdir(work, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	var got failure
	if err := publishOutput(work, target); !errors.As(err, &got) || got != "output_exists" {
		t.Fatalf("existing target: %v", err)
	}
	for _, path := range []string{work, target} {
		if info, err := os.Stat(path); err != nil || !info.IsDir() {
			t.Fatalf("%s disappeared: %v", path, err)
		}
	}
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if err := publishOutput(work, target); err != nil {
		t.Fatalf("new target: %v", err)
	}
	if _, err := os.Stat(work); !os.IsNotExist(err) {
		t.Fatalf("work still present after publish: %v", err)
	}
	if info, err := os.Stat(target); err != nil || !info.IsDir() {
		t.Fatalf("published target absent: %v", err)
	}
}

func TestRunRejectsBadArguments(t *testing.T) {
	env := func(string) string { return "" }
	for _, args := range [][]string{{}, {"--list", "--task-id", "1"}, {"--task-id", "1"}, {"--list", "--out", "/tmp/x"}, {"--task-id", "1", "--out", "/tmp/x", "--timeout", "0s"}} {
		var out, errOut strings.Builder
		if code := run(t.Context(), args, env, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "invalid_arguments") {
			t.Fatalf("%v: code=%d err=%s", args, code, errOut.String())
		}
	}
	var out, errOut strings.Builder
	if code := run(t.Context(), []string{"--list"}, env, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "dsn_required") {
		t.Fatalf("missing dsn: code=%d err=%s", code, errOut.String())
	}
}
