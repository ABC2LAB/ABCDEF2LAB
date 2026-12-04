package agent

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/artex/sidequestion"
	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/harness"
	"github.com/Autumn-27/norma/llm"
)

// captureRun drives one agent turn-to-completion over Session.Prompt and emits a
// coalesced ActivityRecord per execution step (tool_use / tool_result / text /
// thinking / result). It is shared by every LLM agent in the system (worker,
// planner, …) so their execution is visible instead of a black box — the old
// agentcore.Run discarded every event. The emitted records carry only
// Kind/Tool/ToolUseID/IsError/Summary/Detail; the caller's emit fills in
// IntentID/Worker. Returns the final assistant text + terminal error.
//
// KindText/KindThinking arrive as streaming deltas (one event per fragment); a
// contiguous run is coalesced into a single record so the trace shows whole
// messages, not dozens of fragments.
func captureRun(ctx context.Context, opts agentcore.Options, stage, input string, emit func(db.Activity)) (string, harness.TerminalReason, error) {
	return captureRunWith(ctx, opts, stage, input, nil, emit)
}

// captureRunWith는 captureRun과 같되, 활동 기록의 글을 redact로 먼저 가린 뒤 요약을 만든다(redact가 nil이면 captureRun).
// stage는 세션 도구 경계의 진단 로그 단계 이름이다(newAgentSession).
func captureRunWith(ctx context.Context, opts agentcore.Options, stage, input string, redact func(string) string, emit func(db.Activity)) (string, harness.TerminalReason, error) {
	s := newAgentSession(opts, stage)
	defer s.Close() // release the session's background-task manager (temp dir + processes)
	return captureRunSessionWith(ctx, s, input, redact, emit)
}

// captureRunSession is captureRun over an existing session, so a caller can run
// multiple prompts on the SAME conversation (e.g. a settlement round that reuses
// the worker's accumulated context after the main run hit max_turns).
func captureRunSession(ctx context.Context, s *agentcore.Session, input string, emit func(db.Activity)) (string, harness.TerminalReason, error) {
	return captureRunSessionWith(ctx, s, input, nil, emit)
}

// captureRunSessionWith는 활동 기록에 넣을 글(모델 글·도구 입력·도구 결과·최종 답)을 redact로 먼저 가리고, 가린 글에서
// 요약(첫 줄 앞부분)을 자른다. 요약을 먼저 자르고 나중에 가리면 잘린 보호 값(예: 시험 계정 세션 토큰 앞부분)이 정확한 값
// 가림에 걸리지 않고 남는다(2026-11-14 Qwen3.6 소유 Juice Shop 점검 회차: 명령 첫 줄 TOKEN="…"이 200자에서 잘려 활동
// 요약 4줄에 토큰 머리와 내용 일부가 남음). 반환하는 최종 답은 원문 그대로다. 감사 추적(auditTrace)·승인 대기 기록의 글(도구 입력·결과·사용자 글)은 가린 글이고,
// 승인 훅과의 대조 키인 입력 digest만 원문으로 계산한다.
func captureRunSessionWith(ctx context.Context, s *agentcore.Session, input string, redact func(string) string, emit func(db.Activity)) (string, harness.TerminalReason, error) {
	shown := func(text string) string {
		if redact == nil {
			return text
		}
		return redact(text)
	}
	// 감사 추적·승인 대기 기록도 저장 기록이다. 가림이 있는 세션은 그 가림을 감사 문맥에 단다(도구 입력 digest는 원문, #886).
	if redact != nil {
		ctx = intercept.WithRecordRedaction(ctx, redact)
	}
	ctx, auditTrace := intercept.WithTrace(ctx, input, approvalHistory(s.Messages()))
	defer auditTrace.Finish()
	var reason harness.TerminalReason
	rec := func(r db.Activity) {
		if r.Kind == "text" || r.Kind == "tool_result" {
			auditTrace.Append(db.InterceptContextEntry{Kind: r.Kind, Tool: r.Tool, ToolUseID: r.ToolUseID, Text: r.Detail, IsError: r.IsError})
		}
		if emit != nil {
			emit(r)
		}
	}
	toolNames := map[string]string{} // tool_use id -> name, to label results

	var tbuf strings.Builder
	var tkind string
	flush := func() {
		if tbuf.Len() == 0 {
			return
		}
		s := shown(strings.TrimSpace(tbuf.String()))
		k := tkind
		tbuf.Reset()
		tkind = ""
		if s != "" {
			rec(db.Activity{Kind: k, Summary: firstLine(s, 200), Detail: s})
		}
	}
	addDelta := func(kind, text string) {
		if text == "" {
			return
		}
		if tkind != "" && tkind != kind {
			flush()
		}
		tkind = kind
		tbuf.WriteString(text)
	}
	lastTool := &runTrace{startedAt: time.Now()}
	var lastUsage *llm.Usage

	var finalText string
	var rerr error
	for ev, err := range s.Prompt(ctx, input) {
		if err != nil {
			// 지금 SDK(harness.Query)는 오류를 반복자로 넘기지 않고 종료 사건에 싣는다. 이 분기는 방어용이고 같은 가림을 쓴다.
			flush()
			if ctx.Err() != nil { // engine/user cancellation, not a provider failure
				record := terminalText(ctx, redactedTerminal(&harness.Terminal{Reason: reason, Err: ctx.Err()}, redact), lastTool)
				rec(activityWithUsage(record.activity(db.Activity{Kind: "result"}), lastUsage))
				return finalText, reason, ctx.Err()
			}
			rec(activityWithUsage(executionErrorActivity(redactedError(err, redact)), lastUsage))
			return finalText, reason, err
		}
		switch ev.Kind {
		case harness.KindToolUse:
			if ev.ToolUse == nil {
				continue
			}
			flush()
			observeDiagnosticToolUse(ctx, ev.ToolUse.Name, ev.ToolUse.Input)
			toolNames[ev.ToolUse.ID] = ev.ToolUse.Name
			in := shown(string(ev.ToolUse.Input))
			lastTool.start(ev.ToolUse.ID, ev.ToolUse.Name, in)
			auditTrace.Start(ev.ToolUse.ID, ev.ToolUse.Name, ev.ToolUse.Input)
			rec(db.Activity{Kind: "tool_use", Tool: ev.ToolUse.Name, ToolUseID: ev.ToolUse.ID,
				Summary: ev.ToolUse.Name + " " + firstLine(in, 200), Detail: in})
		case harness.KindToolResult:
			if ev.ToolResult == nil {
				continue
			}
			flush()
			out := shown(blocksText(ev.ToolResult.Content))
			lastTool.done(ev.ToolResult.ToolUseID)
			// 감사 추적도 저장 기록이다. 가림이 있는 세션(E② 진단)은 가린 글을 남긴다(모델이 받은 비밀번호를 기록에 남기지 않음).
			auditTrace.Complete(ev.ToolResult.ToolUseID, out, ev.ToolResult.IsError)
			rec(db.Activity{Kind: "tool_result", Tool: toolNames[ev.ToolResult.ToolUseID], ToolUseID: ev.ToolResult.ToolUseID,
				IsError: ev.ToolResult.IsError, Summary: firstLine(out, 200), Detail: out})
		case harness.KindText:
			addDelta("text", ev.Text)
		case harness.KindThinking:
			// 내부 추론은 활동 기록에 남기지 않는다. 앞서 모은 글은 메시지 경계를 지키려고 먼저 내보낸다.
			flush()
		case harness.KindUsage:
			// live cumulative token usage (per model turn). Emitted as a non-rendered
			// "usage" activity carrying only the token fields; the UI uses the latest
			// one for a running session's live token count. Don't flush() here — the
			// buffered final-answer text must stay for the KindResult de-dup.
			if ev.Usage != nil {
				u := *ev.Usage
				lastUsage = &u
				rec(db.Activity{Kind: "usage",
					InputTokens: &u.InputTokens, OutputTokens: &u.OutputTokens,
					CacheReadTokens: &u.CacheReadTokens, CacheWriteTokens: &u.CacheWriteTokens})
			}
		case harness.KindResult:
			if ev.Terminal != nil {
				observeDiagnosticTerminal(ctx, ev.Terminal)
				if ev.Terminal.Reason != harness.ReasonAbortedStreaming {
					sidequestion.Finish(ctx, ev.Terminal.Messages)
				}
				finalText = ev.Terminal.Text
				reason = ev.Terminal.Reason
				// the buffered tail text usually equals Terminal.Text (final answer);
				// drop it to avoid a duplicate record, the result row carries it.
				if tkind == "text" && strings.TrimSpace(tbuf.String()) == strings.TrimSpace(ev.Terminal.Text) {
					tbuf.Reset()
					tkind = ""
				}
				flush() // flush any trailing thinking / non-final text
				answer := shown(ev.Terminal.Text)
				result := db.Activity{Kind: "result", IsError: ev.Terminal.Err != nil,
					Summary: firstLine(answer, resultSummaryRunes), Detail: answer}
				if ev.Terminal.Text == "" || ev.Terminal.Reason == harness.ReasonAbortedTools || ev.Terminal.Reason == harness.ReasonAbortedStreaming {
					result = terminalText(ctx, redactedTerminal(ev.Terminal, redact), lastTool).activity(result)
				}
				u := ev.Terminal.Usage // cumulative token usage for this session
				result.InputTokens, result.OutputTokens = &u.InputTokens, &u.OutputTokens
				result.CacheReadTokens, result.CacheWriteTokens = &u.CacheReadTokens, &u.CacheWriteTokens
				rec(result)
				if ev.Terminal.Err != nil {
					rerr = ev.Terminal.Err
				}
			}
		}
	}
	flush() // safety: any unflushed text if the stream ended without KindResult
	return finalText, reason, rerr
}

// 결과 행의 화면용 글(metadata)은 JSON으로 직렬화되므로, 넣기 전에 오류·중단 직전 글을 가린다. 직렬화한 뒤 정확한 값으로
// 가리면 이스케이프된 값을 놓칠 수 있다.
//
// redactedError는 기록·화면에 넣을 글만 가린 오류다. 반환·판정(errors.Is)에는 원래 오류를 쓴다.
type redactedErrorText string

func (e redactedErrorText) Error() string { return string(e) }

func redactedError(err error, redact func(string) string) error {
	if err == nil || redact == nil {
		return err
	}
	return redactedErrorText(redact(err.Error()))
}

// redactedTerminal은 결과 행을 만들 종료 사건의 사본이다. 중단 직전 모델 글과 오류 글을 가리고 나머지(사유·턴·사용량)는 그대로다.
func redactedTerminal(term *harness.Terminal, redact func(string) string) *harness.Terminal {
	if term == nil || redact == nil {
		return term
	}
	shown := *term
	shown.Text = redact(term.Text)
	shown.Err = redactedError(term.Err, redact)
	return &shown
}

func activityWithUsage(activity db.Activity, usage *llm.Usage) db.Activity {
	if usage == nil {
		return activity
	}
	u := *usage
	activity.InputTokens = &u.InputTokens
	activity.OutputTokens = &u.OutputTokens
	activity.CacheReadTokens = &u.CacheReadTokens
	activity.CacheWriteTokens = &u.CacheWriteTokens
	return activity
}

// blocksText concatenates the text of a tool-result's content blocks.
func blocksText(blocks []llm.ContentBlock) string {
	var b strings.Builder
	for _, bl := range blocks {
		if bl.Type == llm.BlockText && bl.Text != "" {
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(bl.Text)
		}
	}
	return b.String()
}

// executionErrorActivity 는 세션이 Terminal 이벤트 없이 오류로 끝난 경우의 결과 행이다.
func executionErrorActivity(err error) db.Activity {
	return db.Activity{Kind: "result", IsError: true, Summary: "Execution error: " + err.Error(), Detail: err.Error(),
		Metadata: db.DisplayMetadata("실행 오류: "+err.Error(), err.Error())}
}

// firstLine returns a single-line, rune-capped preview for the summary column.
func firstLine(s string, max int) string {
	s = strings.TrimSpace(s)
	if before, _, found := strings.Cut(s, "\n"); found {
		s = before
	}
	if utf8.RuneCountInString(s) > max {
		s = string([]rune(s)[:max]) + "…"
	}
	return s
}

// Preserve the recorded session's visible messages, excluding thinking blocks.
// This is audit context; the judge receives only bounded, paired execution
// evidence selected from it, never assistant prose or thinking blocks.
func approvalHistory(messages []llm.Message) []db.InterceptContextEntry {
	var entries []db.InterceptContextEntry
	for _, message := range messages {
		for _, block := range message.Content {
			entry := db.InterceptContextEntry{Kind: string(message.Role)}
			switch block.Type {
			case llm.BlockText:
				entry.Text = block.Text
			case llm.BlockToolUse:
				entry.Kind, entry.Tool, entry.ToolUseID, entry.Text = "tool_use", block.Name, block.ID, string(block.Input)
			case llm.BlockToolResult:
				entry.Kind, entry.ToolUseID, entry.Text, entry.IsError = "tool_result", block.ToolUseID, blocksText(block.Content), block.IsError
			default:
				continue
			}
			entries = append(entries, entry)
		}
	}
	return entries
}
