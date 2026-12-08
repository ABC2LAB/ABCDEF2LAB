package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// 표시 이름. 헤매는 지점을 찾는 실마리이고 판정이 아니다.
const (
	flagRepeatToolCall = "repeat_tool_call" // 같은 세션에서 같은 도구·같은 입력을 다시 부름
	flagToolError      = "tool_error"       // 직전 도구 결과가 오류로 돌아옴
	flagCallError      = "call_error"       // 모델 호출 자체가 실패함
	flagMaxTokens      = "max_tokens"       // 출력 토큰 상한에 걸려 끊김
	flagNoAction       = "no_action"        // 도구 호출도 답 글도 없음
	flagInputClipped   = "input_clipped"    // 새 입력이 프롬프트 칸 뒤 몫보다 커서 일부만 남음
	flagReasonClipped  = "reasoning_clipped"
	flagBodyMissing    = "body_missing" // 응답한 호출인데 본문을 읽지 못함(상한·다른 형식 등)
)

var flagLegend = []struct{ name, text string }{
	{flagRepeatToolCall, "같은 세션에서 같은 도구를 같은 입력으로 다시 부름(첫 호출 번호를 같이 적음)"},
	{flagToolError, "직전 도구 결과가 오류(is_error)로 돌아옴"},
	{flagCallError, "모델 호출 자체가 실패함(상태·오류 코드)"},
	{flagMaxTokens, "출력 토큰 상한에 걸려 답이 끊김"},
	{flagNoAction, "도구 호출도 답 글도 없음"},
	{flagInputClipped, "새 입력이 기록 한도보다 커서 뒤쪽만 남음"},
	{flagReasonClipped, "추론이 기록 한도보다 길어 가운데가 잘림"},
	{flagBodyMissing, "응답한 호출인데 본문을 읽지 못함(회차 상한·다른 형식 등)"},
}

// 사람이 읽는 파일에서 글을 줄이는 한도(글자 수). calls.jsonl은 줄이지 않는다.
const (
	inputHead, inputTail         = 1500, 700
	reasoningHead, reasoningTail = 2000, 1200
	answerHead, answerTail       = 1200, 500
	toolInputHead, toolInputTail = 700, 200
	timelineArgChars             = 140
	flaggedListLimit             = 60
	sessionNameChars             = 80
)

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

type sessionInfo struct {
	index        int
	name         string
	worker       string
	calls        []*callView
	inputTokens  int
	outputTokens int
	flags        map[string]int
	seen         map[string]int64
}

// callView는 사람이 읽는 파일에 쓸 줄인 모양이다. 전체 값은 calls.jsonl에 있다.
type callView struct {
	call
	session *sessionInfo
}

type report struct {
	taskID     string
	dir        string
	jsonl      *os.File
	jsonlBuf   *bufio.Writer
	calls      int
	sessions   map[string]*sessionInfo
	order      []*sessionInfo
	all        []*callView
	flagCounts map[string]int
	workers    map[string]int
}

func newReport(taskID, dir string) (*report, error) {
	if err := os.Mkdir(filepath.Join(dir, "sessions"), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "calls.jsonl"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	return &report{taskID: taskID, dir: dir, jsonl: f, jsonlBuf: bufio.NewWriter(f), sessions: map[string]*sessionInfo{},
		flagCounts: map[string]int{}, workers: map[string]int{}}, nil
}

func (r *report) close() { _ = r.jsonl.Close() }

// add는 호출 하나에 표시를 달고 calls.jsonl에 전체를, 메모리에는 사람이 읽을 줄인 모양을 남긴다.
func (r *report) add(c call) error {
	s := r.sessions[c.Session]
	if s == nil {
		s = &sessionInfo{index: len(r.order) + 1, name: c.Session, worker: c.Worker, flags: map[string]int{}, seen: map[string]int64{}}
		r.sessions[c.Session] = s
		r.order = append(r.order, s)
	}
	markFlags(&c, s)
	encoded, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if _, err := r.jsonlBuf.Write(append(encoded, '\n')); err != nil {
		return err
	}
	view := &callView{call: shorten(c), session: s}
	s.calls = append(s.calls, view)
	s.inputTokens += c.InputTokens
	s.outputTokens += c.OutputTokens
	for _, f := range c.Flags {
		s.flags[f]++
		r.flagCounts[f]++
	}
	r.workers[c.Worker]++
	r.all = append(r.all, view)
	r.calls++
	return nil
}

func markFlags(c *call, s *sessionInfo) {
	add := func(name string) { c.Flags = append(c.Flags, name) }
	if (c.Status != "" && c.Status != "ok") || c.Error != "" {
		add(flagCallError)
	}
	for _, message := range c.NewInput {
		if hasErrorResult(message) {
			add(flagToolError)
			break
		}
	}
	for _, tc := range c.ToolCalls {
		key := tc.Name + "\x00" + compactJSON(tc.Input)
		if first, ok := s.seen[key]; ok {
			if c.RepeatOf == 0 {
				c.RepeatOf = first
				add(flagRepeatToolCall)
			}
			continue
		}
		s.seen[key] = c.ID
	}
	if c.StopReason == "max_tokens" || c.StopReason == "length" {
		add(flagMaxTokens)
	}
	answered := c.Status == "ok" && c.Error == ""
	if answered && c.Response.Problem == "" && len(c.ToolCalls) == 0 && strings.TrimSpace(c.Text) == "" {
		add(flagNoAction)
	}
	if c.NewInputPartial {
		add(flagInputClipped)
	}
	if c.ReasoningPartial {
		add(flagReasonClipped)
	}
	if answered && (c.Response.Problem != "" || c.Response.Dropped != "" || c.Prompt.Dropped != "") {
		add(flagBodyMissing)
	}
}

func hasErrorResult(message inputMessage) bool {
	for _, b := range message.Blocks {
		if b.Kind == "tool_result" && b.IsError {
			return true
		}
	}
	return false
}

func compactJSON(raw json.RawMessage) string {
	var buf bytes.Buffer
	if json.Compact(&buf, raw) != nil {
		return string(raw)
	}
	return buf.String()
}

// shorten은 사람이 읽는 파일용으로 긴 글을 앞뒤만 남긴다.
func shorten(c call) call {
	out := c
	out.Reasoning = clip(c.Reasoning, reasoningHead, reasoningTail)
	out.Text = clip(c.Text, answerHead, answerTail)
	out.NewInput = make([]inputMessage, len(c.NewInput))
	for i, message := range c.NewInput {
		blocks := make([]block, len(message.Blocks))
		for j, b := range message.Blocks {
			b.Text = clip(b.Text, inputHead, inputTail)
			if len(b.Input) > 0 {
				b.Text = clip(compactJSON(b.Input), toolInputHead, toolInputTail)
				b.Input = nil
			}
			blocks[j] = b
		}
		out.NewInput[i] = inputMessage{Role: message.Role, Blocks: blocks}
	}
	out.ToolCalls = make([]toolCall, len(c.ToolCalls))
	for i, tc := range c.ToolCalls {
		short := clip(compactJSON(tc.Input), toolInputHead, toolInputTail)
		encoded, _ := json.Marshal(short)
		out.ToolCalls[i] = toolCall{ID: tc.ID, Name: tc.Name, Input: encoded}
	}
	return out
}

// clip은 글자(rune) 기준으로 앞 head·뒤 tail만 남기고 가운데 잘린 글자 수를 적는다.
func clip(s string, head, tail int) string {
	runes := []rune(s)
	if len(runes) <= head+tail {
		return s
	}
	return string(runes[:head]) + fmt.Sprintf("\n…(가운데 %d자 줄임)…\n", len(runes)-head-tail) + string(runes[len(runes)-tail:])
}

func (r *report) finish() error {
	if err := r.jsonlBuf.Flush(); err != nil {
		r.close()
		return err
	}
	if err := r.jsonl.Close(); err != nil {
		return err
	}
	if err := writeFile(filepath.Join(r.dir, "overview.md"), r.overview()); err != nil {
		return err
	}
	if err := writeFile(filepath.Join(r.dir, "timeline.md"), r.timeline()); err != nil {
		return err
	}
	for _, s := range r.order {
		if err := writeFile(filepath.Join(r.dir, "sessions", s.fileName()), r.sessionDetail(s)); err != nil {
			return err
		}
	}
	return nil
}

func writeFile(path, body string) error {
	return os.WriteFile(path, []byte(body), 0o600)
}

func (s *sessionInfo) label() string { return fmt.Sprintf("s%d", s.index) }

func (s *sessionInfo) fileName() string {
	name := unsafeName.ReplaceAllString(s.name, "_")
	if name == "" {
		name = "no-session"
	}
	if len(name) > sessionNameChars {
		name = name[:sessionNameChars]
	}
	return fmt.Sprintf("%03d-%s.md", s.index, name)
}

func displayName(name string) string {
	if name == "" {
		return "(세션 없음)"
	}
	return name
}

func clock(t time.Time) string { return t.UTC().Format("15:04:05.000") }

func (r *report) overview() string {
	var b strings.Builder
	fmt.Fprintf(&b, "# 모델 호출 흐름 — 회차 %s\n\n", r.taskID)
	first, last := r.all[0].Time, r.all[len(r.all)-1].Time
	var in, out int
	for _, c := range r.all {
		in += c.InputTokens
		out += c.OutputTokens
	}
	fmt.Fprintf(&b, "- 호출 %d개 · 세션 %d개 · %s ~ %s (UTC)\n", r.calls, len(r.order), first.Format(time.RFC3339), last.Format(time.RFC3339))
	fmt.Fprintf(&b, "- 토큰: 입력 %d · 출력 %d\n", in, out)
	fmt.Fprintf(&b, "- 역할별 호출: %s\n", joinCounts(r.workers))
	fmt.Fprintf(&b, "- 표시: %s\n\n", joinCounts(r.flagCounts))
	b.WriteString("파일: `timeline.md`(호출마다 한 줄), `sessions/`(세션별 새 입력·추론·답·도구 호출, 긴 글은 앞뒤만), `calls.jsonl`(자르지 않은 전체, 호출 번호로 찾기).\n\n")
	b.WriteString("## 표시 설명\n\n")
	for _, item := range flagLegend {
		fmt.Fprintf(&b, "- `%s`: %s\n", item.name, item.text)
	}
	b.WriteString("\n## 세션\n\n| 세션 | 이름 | 역할 | 호출 | 호출 번호 | 시각(UTC) | 입력/출력 토큰 | 표시 |\n|---|---|---|---|---|---|---|---|\n")
	for _, s := range r.order {
		firstCall, lastCall := s.calls[0], s.calls[len(s.calls)-1]
		fmt.Fprintf(&b, "| %s | `%s` | %s | %d | #%d~#%d | %s~%s | %d/%d | %s |\n", s.label(), displayName(s.name), s.worker, len(s.calls),
			firstCall.ID, lastCall.ID, clock(firstCall.Time), clock(lastCall.Time), s.inputTokens, s.outputTokens, joinCounts(s.flags))
	}
	b.WriteString("\n## 표시된 호출\n")
	for _, item := range flagLegend {
		var hits []*callView
		for _, c := range r.all {
			if hasFlag(c.Flags, item.name) {
				hits = append(hits, c)
			}
		}
		if len(hits) == 0 {
			continue
		}
		fmt.Fprintf(&b, "\n### %s (%d)\n\n", item.name, len(hits))
		for i, c := range hits {
			if i == flaggedListLimit {
				fmt.Fprintf(&b, "- … 나머지 %d개는 `timeline.md`에서 찾는다\n", len(hits)-i)
				break
			}
			fmt.Fprintf(&b, "- %s\n", r.lineFor(c))
		}
	}
	return b.String()
}

func (r *report) timeline() string {
	var b strings.Builder
	fmt.Fprintf(&b, "# 호출 순서 — 회차 %s\n\n세션 이름은 `overview.md` 표, 상세는 `sessions/` 파일.\n\n", r.taskID)
	for _, c := range r.all {
		fmt.Fprintf(&b, "- %s\n", r.lineFor(c))
	}
	return b.String()
}

// lineFor는 호출 하나를 한 줄로 쓴다: 번호·시각·세션·역할·끝난 까닭·토큰·도구 호출(입력 앞부분)·표시.
func (r *report) lineFor(c *callView) string {
	parts := []string{fmt.Sprintf("#%d %s %s %s", c.ID, clock(c.Time), c.session.label(), c.Worker)}
	if c.StopReason != "" {
		parts = append(parts, "stop="+c.StopReason)
	}
	parts = append(parts, fmt.Sprintf("%d/%d", c.InputTokens, c.OutputTokens))
	if c.Error != "" {
		parts = append(parts, "error="+c.Error)
	}
	for _, tc := range c.ToolCalls {
		var short string
		_ = json.Unmarshal(tc.Input, &short)
		parts = append(parts, fmt.Sprintf("%s(%s)", tc.Name, oneLine(short, timelineArgChars)))
	}
	if len(c.ToolCalls) == 0 && c.Text != "" {
		parts = append(parts, "답: "+oneLine(c.Text, timelineArgChars))
	}
	if len(c.Flags) > 0 {
		flags := strings.Join(c.Flags, ",")
		if c.RepeatOf > 0 {
			flags += fmt.Sprintf(" (첫 호출 #%d)", c.RepeatOf)
		}
		parts = append(parts, "⚑ "+flags)
	}
	return strings.Join(parts, " · ")
}

func (r *report) sessionDetail(s *sessionInfo) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s `%s` — %s, 호출 %d개\n\n", s.label(), displayName(s.name), s.worker, len(s.calls))
	if tools := s.calls[0].Tools; len(tools) > 0 {
		fmt.Fprintf(&b, "첫 호출의 제공 도구: %s\n\n", strings.Join(tools, ", "))
	}
	for _, c := range s.calls {
		fmt.Fprintf(&b, "## #%d · %s · stop=%s · 입력 %d / 출력 %d 토큰 · %.1f초", c.ID, clock(c.Time), c.StopReason, c.InputTokens, c.OutputTokens, float64(c.LatencyMs)/1000)
		if len(c.Flags) > 0 {
			fmt.Fprintf(&b, " · ⚑ %s", strings.Join(c.Flags, ","))
			if c.RepeatOf > 0 {
				fmt.Fprintf(&b, " (첫 호출 #%d)", c.RepeatOf)
			}
		}
		b.WriteString("\n\n")
		if c.Error != "" || c.Status != "ok" {
			fmt.Fprintf(&b, "상태 %s, 오류 %s\n\n", c.Status, c.Error)
		}
		if c.Prompt.Problem != "" || c.Response.Problem != "" {
			fmt.Fprintf(&b, "본문 읽기: 프롬프트 %s, 응답 %s\n\n", orDash(c.Prompt.Problem), orDash(c.Response.Problem))
		}
		if len(c.NewInput) > 0 {
			b.WriteString("**새 입력**\n\n")
			for _, message := range c.NewInput {
				for _, blk := range message.Blocks {
					fmt.Fprintf(&b, "- %s/%s%s\n\n%s\n", message.Role, blk.Kind, blockTag(blk), fence(blk.Text))
				}
			}
		}
		if c.Reasoning != "" {
			fmt.Fprintf(&b, "**추론** (%d바이트)\n\n%s\n", c.ThinkingBytes, fence(c.Reasoning))
		}
		if c.Text != "" {
			fmt.Fprintf(&b, "**답 글**\n\n%s\n", fence(c.Text))
		}
		if len(c.ToolCalls) > 0 {
			b.WriteString("**도구 호출**\n\n")
			for _, tc := range c.ToolCalls {
				var short string
				_ = json.Unmarshal(tc.Input, &short)
				fmt.Fprintf(&b, "- `%s` (%s)\n\n%s\n", tc.Name, tc.ID, fence(short))
			}
		}
	}
	return b.String()
}

func blockTag(b block) string {
	var tags []string
	if b.Name != "" {
		tags = append(tags, b.Name)
	}
	if b.ToolUseID != "" {
		tags = append(tags, b.ToolUseID)
	}
	if b.IsError {
		tags = append(tags, "오류")
	}
	if len(tags) == 0 {
		return ""
	}
	return " (" + strings.Join(tags, ", ") + ")"
}

// fence는 글을 코드 블록으로 감싼다. 글 안의 펜스보다 긴 펜스를 쓴다.
func fence(text string) string {
	marker := "````"
	for strings.Contains(text, marker) {
		marker += "`"
	}
	return marker + "\n" + text + "\n" + marker + "\n"
}

func oneLine(s string, limit int) string {
	s = strings.Join(strings.Fields(s), " ")
	runes := []rune(s)
	if len(runes) > limit {
		return string(runes[:limit]) + "…"
	}
	return s
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func hasFlag(flags []string, name string) bool {
	for _, f := range flags {
		if f == name {
			return true
		}
	}
	return false
}

func joinCounts(counts map[string]int) string {
	if len(counts) == 0 {
		return "없음"
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		name := k
		if name == "" {
			name = "(없음)"
		}
		parts[i] = fmt.Sprintf("%s %d", name, counts[k])
	}
	return strings.Join(parts, " · ")
}

// checkOutputDir는 --out이 아직 없는 새 경로이고, 부모 디렉터리가 있으며, git 작업 트리 밖인지 본다(결과물에는 대상
// 응답·시험 계정 값이 그대로 들어가 커밋하면 안 된다).
func checkOutputDir(out string) (string, error) {
	abs, err := filepath.Abs(strings.TrimSpace(out))
	if err != nil || strings.TrimSpace(out) == "" {
		return "", failure("invalid_arguments")
	}
	if _, err := os.Lstat(abs); err == nil {
		return "", failure("output_exists")
	} else if !os.IsNotExist(err) {
		return "", failure("output_failed")
	}
	parent := parentDir(abs)
	if info, err := os.Stat(parent); err != nil || !info.IsDir() {
		return "", failure("output_parent_missing")
	}
	real, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return "", failure("output_failed")
	}
	for dir := real; ; dir = filepath.Dir(dir) {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return "", failure("output_inside_repository")
		}
		if filepath.Dir(dir) == dir {
			break
		}
	}
	return abs, nil
}

func parentDir(path string) string { return filepath.Dir(filepath.Clean(path)) }
