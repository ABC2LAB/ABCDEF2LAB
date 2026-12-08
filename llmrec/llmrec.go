// Package llmrec implements a recording decorator for llm.Provider. It meters
// every model call and, when recording is on, persists the prompt and response
// the provider actually answered to PostgreSQL (llm_records). 기록 칸 규칙은
// record.go, 회차당 상한은 budget.go에 있다(DLP 폐기 ⑥-2c).
package llmrec

import (
	"context"
	"iter"
	"log"
	"strings"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/diagnosticlog"
	"github.com/Autumn-27/artex/llmpolicy"
	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/transcript"
)

type taskIDContextKey struct{}
type workerContextKey struct{}
type recordSessionContextKey struct{}

// WithTaskID attaches the owning task registry id to an LLM call. Session ids
// are based on exploration ids, which are not interchangeable with task ids.
func WithTaskID(ctx context.Context, taskID string) context.Context {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return ctx
	}
	return context.WithValue(ctx, taskIDContextKey{}, taskID)
}

// TaskIDFrom returns the explicit task registry id attached by the task runtime.
func TaskIDFrom(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	taskID, _ := ctx.Value(taskIDContextKey{}).(string)
	return strings.TrimSpace(taskID)
}

// WithWorker overrides the agent-lane ("worker") label for an LLM call. The lane
// is normally parsed from the transcript session id (exp<N>-<role>); calls made
// outside the engine's worker/planner sessions — e.g. the intercept fallback judge
// — carry no such session, so they attach their lane explicitly here. This lets the
// usage ledger single out that spend (worker='judge') for the config page.
func WithWorker(ctx context.Context, worker string) context.Context {
	worker = strings.TrimSpace(worker)
	if worker == "" {
		return ctx
	}
	return context.WithValue(ctx, workerContextKey{}, worker)
}

// WithRecordSession은 llm_records 행의 session_id만 정한다. transcript 세션(transcript.WithSessionID)과 달리 제공자
// 요청에 실리지 않는다(세션 헤더 키가 있는 프로필도 wire가 그대로다). 회차 밖 호출(선택 후보 검증)이 어느 검증 실행에 속하는지를
// 기록 행에서 가르려고 쓴다. transcript 세션이 있으면 그 값이 이긴다.
func WithRecordSession(ctx context.Context, session string) context.Context {
	session = strings.TrimSpace(session)
	if session == "" {
		return ctx
	}
	return context.WithValue(ctx, recordSessionContextKey{}, session)
}

// rowSession은 행의 session_id다. transcript 세션이 없을 때만 WithRecordSession 값을 쓴다.
func rowSession(ctx context.Context, transcriptSession string) string {
	if transcriptSession != "" || ctx == nil {
		return transcriptSession
	}
	session, _ := ctx.Value(recordSessionContextKey{}).(string)
	return session
}

// workerFrom returns the explicit lane override, or "" when none is set.
func workerFrom(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	worker, _ := ctx.Value(workerContextKey{}).(string)
	return strings.TrimSpace(worker)
}

// Recorder wraps an llm.Provider and records every completion call.
type Recorder struct {
	inner llm.Provider
	pg    *db.DB
	model string // model name (from config, not in CompletionRequest)
	prof  string // LLM profile name (from llm_profiles)
	// thinkingType / reasoningEffort 是配置级思考参数(思考开关 / 思考强度)。它们在
	// norma 的 buildBody() 里从 provider 配置注入真正的 HTTP body,不出现在
	// CompletionRequest 上,故 Recorder 需在此单独带一份,序列化时写进录制。
	thinkingType    string
	reasoningEffort string
	enabled         func() bool // reports whether recording is currently on; nil = always record
	// recordsOnly는 기록 칸만 쓰는 감싸기다(WrapRecordsOnly). 사용량 행·진단 사건·Capture·역할 문맥을 건드리지 않아
	// 감싼 제공자의 호출 경로·관측이 감싸기 전과 같다.
	recordsOnly bool
	// statusFromCapture는 기록 전용 감싸기가 HTTP 상태를 숫자만 담는 Capture(NewMetadataCapture)에서 읽는지다. 로컬 모델
	// transport는 OpenRouter 상태 칸을 채우지 않고 Capture 시도 기록만 남기므로 회차 밖 로컬 호출에서 켠다(WrapOutOfRunRecords).
	statusFromCapture bool
	// refreshTaskBytes는 행을 쓰기 전에 회차 기록량을 DB에서 다시 읽는지다. 회차 밖 호출은 같은 회차의 다른 프로세스(실행
	// 단계)가 쓴 뒤에 오므로, 이 프로세스가 앞서 읽어 둔 양만 믿으면 회차 상한을 넘을 수 있다.
	refreshTaskBytes bool
}

// Wrap returns a Provider that records calls to pg when enabled() reports true.
// profName is the LLM profile name (e.g. "default"); may be empty. thinkingType /
// reasoningEffort are the config-level thinking params actually sent to the API
// (empty = not sent). A nil enabled predicate records unconditionally.
func Wrap(inner llm.Provider, pg *db.DB, model, profName, thinkingType, reasoningEffort string, enabled func() bool) *Recorder {
	return &Recorder{
		inner: inner, pg: pg, model: model, prof: profName,
		thinkingType: thinkingType, reasoningEffort: reasoningEffort, enabled: enabled,
	}
}

// WrapRecordsOnly는 llm_records 칸만 쓰는 Recorder다. 제품 OpenRouter 설치에서 기록을 켠 회차에만 쓴다(설치 입력
// llm_records). 사용량·진단은 OpenRouter 정책이 따로 남기므로 여기서는 세지 않고, 문맥(Capture·역할)도 바꾸지 않는다.
func WrapRecordsOnly(inner llm.Provider, pg *db.DB, model, profName string) *Recorder {
	return &Recorder{inner: inner, pg: pg, model: model, prof: profName, recordsOnly: true}
}

// WrapOutOfRunRecords는 회차 밖에서 따로 만든 제공자(선택 후보 분석·최종 판정)의 기록 칸 전용 감싸기다. 기록을 켠 회차에서만
// 쓴다. WrapRecordsOnly처럼 사용량 행·진단 사건·역할 문맥을 건드리지 않는다(사용량은 호출자 예산이 따로 저장한다). local이면
// HTTP 상태를 숫자만 담는 Capture에서, 아니면 OpenRouter 상태 칸에서 읽는다. 행을 쓰기 전마다 회차 기록량을 DB에서 다시 읽는다.
func WrapOutOfRunRecords(inner llm.Provider, pg *db.DB, model, profName string, local bool) *Recorder {
	return WrapOutOfRunRecordsWithThinking(inner, pg, model, profName, local, "", "")
}

// WrapOutOfRunRecordsWithThinking은 제공자가 프로필에서 받은 사고 설정도 기록 봉투에 싣는다. 요청의 Thinking 값은
// 프로필의 사고 유형보다 우선하며, 실제 제공자에 전달한 설정과 같은 값을 사용한다.
func WrapOutOfRunRecordsWithThinking(inner llm.Provider, pg *db.DB, model, profName string, local bool, thinkingType, reasoningEffort string) *Recorder {
	return &Recorder{inner: inner, pg: pg, model: model, prof: profName, thinkingType: thinkingType, reasoningEffort: reasoningEffort,
		recordsOnly: true, statusFromCapture: local, refreshTaskBytes: true}
}

// parseSession extracts task id and worker role from session strings like
// "exp1-worker-i3" → ("1", "worker") or "exp2-planner" → ("2", "planner").
func parseSession(s string) (taskID, worker string) {
	// format: exp<N>-<role>[-suffix]
	if !strings.HasPrefix(s, "exp") {
		return "", ""
	}
	rest := s[3:] // after "exp"
	// split task number
	i := strings.IndexByte(rest, '-')
	if i < 0 {
		return rest, ""
	}
	taskID = rest[:i]
	rest = rest[i+1:]
	// worker role is up to the next '-' (e.g. "worker" from "worker-i3")
	if j := strings.IndexByte(rest, '-'); j >= 0 {
		worker = rest[:j]
	} else {
		worker = rest
	}
	return taskID, worker
}

// Stream forwards provider events. With recording on it also accumulates the
// answered response and stores one llm_records row when the stream ends.
//
// The session identifier (e.g. "exp1-worker-i3") is carried on ctx by the norma
// harness via transcript.WithSessionID; reading it per-call is race-free even when
// planner and multiple workers share one Recorder instance.
func (r *Recorder) Stream(ctx context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	// Trace recording is gated by the llm_record setting. Lightweight usage
	// metering always runs — it powers token stats and must be complete even for
	// interrupted/failed runs, so it is NOT gated. Only trace accumulation and the
	// llm_records row are skipped when off.
	recordBodies := r.enabled == nil || r.enabled()
	start := time.Now()
	session := transcript.SessionIDFrom(ctx)
	parsedID, worker := parseSession(session)
	if ov := workerFrom(ctx); ov != "" {
		worker = ov
	}
	expID := db.ParseExpID(parsedID)
	taskID := TaskIDFrom(ctx)
	if taskID == "" {
		// Backward compatibility for non-task callers. For task calls, the task
		// runtime always supplies the registry id explicitly.
		taskID = parsedID
	}

	// Capture stays metadata-only: persistence reads only attempt status and
	// presence, never wire bodies.
	capt, httpStatus := (*Capture)(nil), (*llmpolicy.OpenRouterStatus)(nil)
	if !r.recordsOnly {
		ctx = diagnosticlog.WithRole(ctx, diagnosticCallRole(ctx, worker))
		if recordBodies || diagnosticlog.From(ctx) != nil {
			ctx, capt = NewMetadataCapture(ctx)
		}
	} else if recordBodies && r.statusFromCapture {
		ctx, capt = NewMetadataCapture(ctx)
	} else if recordBodies {
		ctx, httpStatus = withRecordedHTTPStatus(ctx)
	}

	return func(yield func(llm.StreamEvent, error) bool) {
		diagnosticFinish := func(llm.Usage, error, bool, string) {}
		if !r.recordsOnly {
			diagnosticFinish = r.startDiagnostic(ctx, capt)
		}
		var acc *llm.Accumulator
		if recordBodies {
			acc = llm.NewAccumulator()
		}
		streamComplete := false
		// answered는 제공자가 응답 사건을 하나라도 돌려줬는지다. 응답이 없던 호출(보내기 전 거부 포함)은 본문을 남기지 않는다.
		answered := false
		var (
			usage      llm.Usage
			stopReason string
			streamErr  error
		)

		finished := false
		finish := func(err error) {
			if finished {
				return
			}
			finished = true
			status := "ok"
			if err != nil {
				status = "error"
			}
			if !r.recordsOnly {
				diagnosticFinish(usage, err, streamComplete, stopReason)
				// Lightweight metering row — always written.
				r.recordUsage(taskID, expID, worker, usage, int(time.Since(start).Milliseconds()), status)
			}
			// Heavy trace row — only when body recording is on.
			if recordBodies {
				call := recordedCall{session: rowSession(ctx, session), taskID: taskID, worker: worker, start: start, usage: usage, stopReason: stopReason, err: err,
					errorCode: recordErrorCode(ctx, err, answered, lastHTTPStatus(capt, httpStatus))}
				if answered {
					msg := acc.Message()
					call.request, call.response = &req, &msg
				}
				r.record(call)
			}
		}
		defer func() { finish(ctx.Err()) }()

		for ev, err := range r.inner.Stream(ctx, req) {
			if err != nil {
				streamErr = err
				finish(streamErr)
				if !yield(ev, err) {
					return
				}
				return
			}
			answered = true
			if acc != nil {
				acc.Add(ev)
			}
			// Anthropic (and the other providers) split token usage across events:
			// message_start carries ONLY the input side (input + cache), message_delta
			// ONLY the output. They must be FOLDED with Add — overwriting on delta
			// would zero out the input already counted at start (mirrors the SDK's own
			// llm.Accumulator; see norma/llm/accumulate.go).
			switch ev.Type {
			case llm.SEMessageStart:
				usage.Add(ev.Usage)
			case llm.SEMessageDelta:
				if ev.StopReason != "" {
					stopReason = ev.StopReason
				}
				usage.Add(ev.Usage)
			}
			if !yield(ev, err) {
				return
			}
		}

		// Stream completed normally.
		streamComplete = true
		finish(streamErr)
	}
}

// Complete implements the atomic completion path while preserving the same
// usage metering and recording rules as Stream.
func (r *Recorder) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	recordBodies := r.enabled == nil || r.enabled()
	start := time.Now()
	session := transcript.SessionIDFrom(ctx)
	parsedID, worker := parseSession(session)
	if ov := workerFrom(ctx); ov != "" {
		worker = ov
	}
	expID := db.ParseExpID(parsedID)
	taskID := TaskIDFrom(ctx)
	if taskID == "" {
		taskID = parsedID
	}

	capt, httpStatus := (*Capture)(nil), (*llmpolicy.OpenRouterStatus)(nil)
	if !r.recordsOnly {
		ctx = diagnosticlog.WithRole(ctx, diagnosticCallRole(ctx, worker))
		if recordBodies || diagnosticlog.From(ctx) != nil {
			ctx, capt = NewMetadataCapture(ctx)
		}
	} else if recordBodies && r.statusFromCapture {
		ctx, capt = NewMetadataCapture(ctx)
	} else if recordBodies {
		ctx, httpStatus = withRecordedHTTPStatus(ctx)
	}

	diagnosticFinish := func(llm.Usage, error, bool, string) {}
	if !r.recordsOnly {
		diagnosticFinish = r.startDiagnostic(ctx, capt)
	}
	msg, stopReason, usage, err := r.inner.Complete(ctx, req)
	if !r.recordsOnly {
		diagnosticFinish(usage, err, true, stopReason)
		status := "ok"
		if err != nil {
			status = "error"
		}
		r.recordUsage(taskID, expID, worker, usage, int(time.Since(start).Milliseconds()), status)
	}
	if recordBodies {
		// 원자 호출은 오류 없이 돌아온 것만 응답을 받은 것으로 본다(오류와 같이 온 부분 응답은 본문으로 남기지 않는다).
		answered := err == nil
		call := recordedCall{session: rowSession(ctx, session), taskID: taskID, worker: worker, start: start, usage: usage, stopReason: stopReason, err: err,
			errorCode: recordErrorCode(ctx, err, answered, lastHTTPStatus(capt, httpStatus))}
		if answered {
			call.request, call.response = &req, &msg
		}
		r.record(call)
	}
	return msg, stopReason, usage, err
}

// recordUsage appends one lightweight metering row to llm_usage (no bodies). Skips
// zero-token calls with no model, which carry nothing worth metering.
func (r *Recorder) recordUsage(taskID string, expID int64, worker string, usage llm.Usage, latencyMs int, status string) {
	if r.pg == nil {
		return
	}
	if r.model == "" && usage.InputTokens == 0 && usage.OutputTokens == 0 &&
		usage.CacheReadTokens == 0 && usage.CacheWriteTokens == 0 {
		return
	}
	err := r.pg.InsertLLMUsage(&db.LLMUsage{
		TaskID:        taskID,
		ExplorationID: expID,
		Worker:        worker,
		Model:         r.model,
		ProfileName:   r.prof,
		LatencyMs:     latencyMs,
		InputTokens:   usage.InputTokens,
		OutputTokens:  usage.OutputTokens,
		CacheRead:     usage.CacheReadTokens,
		CacheWrite:    usage.CacheWriteTokens,
		Status:        status,
	})
	if err != nil {
		log.Print("[llmusage] insert failed")
	}
}

// recordedCall은 llm_records 한 행의 재료다. request·response는 제공자가 응답한 호출에만 있다.
type recordedCall struct {
	session, taskID, worker string
	start                   time.Time
	usage                   llm.Usage
	stopReason              string
	err                     error
	errorCode               string
	request                 *llm.CompletionRequest
	response                *llm.Message
}

// record persists one LLM call to PostgreSQL before the provider stream returns.
// Keeping the write inside the owning task operation means task deletion can
// drain calls and then remove records without a late async insert recreating one.
//
// 본문(프롬프트·응답)은 제공자가 응답한 호출(call.request != nil)만 싣는다. 응답이 없던 호출은 메타데이터와 고정 사유
// 코드(error 칸)만 남는다. 프롬프트 직렬화도 이 갈래 안에서만 한다.
func (r *Recorder) record(call recordedCall) {
	if r.pg == nil {
		return
	}
	// 사유 코드가 있으면(응답이 없던 호출 — 오류 없이 응답 사건 0개로 끝난 스트림 포함) error다. 사유 코드는 응답하고
	// 오류 없이 끝난 호출만 비어 있다(recordErrorCode).
	status := "ok"
	if call.errorCode != "" {
		status = "error"
	}
	rec := &db.LLMRecord{
		SessionID:    call.session,
		TaskID:       call.taskID,
		Worker:       call.worker,
		Model:        r.model,
		ProfileName:  r.prof,
		LatencyMs:    int(time.Since(call.start).Milliseconds()),
		InputTokens:  call.usage.InputTokens,
		OutputTokens: call.usage.OutputTokens,
		CacheRead:    call.usage.CacheReadTokens,
		CacheWrite:   call.usage.CacheWriteTokens,
		Status:       status,
	}
	reserved := r.fitRecordText(rec, call)
	if err := r.pg.InsertLLMRecord(rec); err != nil {
		runRecordBudget.release(call.taskID, reserved)
		log.Print("[llmrec] insert failed")
		return
	}
	runRecordBudget.commit(call.taskID, reserved)
}

// recordTexts는 한 행의 글 칸(error·request_body·response_body)이다. 회차 상한은 이 칸들의 바이트 합으로 센다.
type recordTexts struct {
	errorCode, request, response string
}

func (t recordTexts) bytes() int64 {
	return int64(len(t.errorCode) + len(t.request) + len(t.response))
}

// fitRecordText는 글 칸을 회차 상한 안에서 채우고 상한에서 잡은 바이트를 돌려준다. 고를 수 있는 모양을 큰 것부터 잡아
// 본다: 본문 → 글 없이 크기·해시·까닭만 남긴 표지 → 본문 칸 비움(사유 코드만) → 글 칸 모두 비움. 표지와 사유 코드도
// 상한 안에서 잡으므로 회차 총량은 상한을 넘지 않는다. 이미 쓴 양을 읽지 못하면 글 칸을 모두 비운다(상한을 지킬 수
// 없음). 행(토큰·상태·지연)은 어느 경우에도 남는다.
func (r *Recorder) fitRecordText(rec *db.LLMRecord, call recordedCall) int64 {
	load := func() (int64, error) { return r.pg.LLMRecordBytesForTask(call.taskID) }
	if r.refreshTaskBytes && runRecordBudget.refresh(call.taskID, load) != nil {
		rec.Error, rec.RequestBody, rec.ResponseBody = "", "", ""
		return 0
	}
	for _, choice := range append(r.bodyChoices(call), recordTexts{errorCode: call.errorCode}) {
		n := choice.bytes()
		ok, err := runRecordBudget.reserve(call.taskID, n, load)
		if err != nil {
			break
		}
		if ok {
			rec.Error, rec.RequestBody, rec.ResponseBody = choice.errorCode, choice.request, choice.response
			return n
		}
	}
	rec.Error, rec.RequestBody, rec.ResponseBody = "", "", ""
	return 0
}

// bodyChoices는 응답한 호출의 본문 모양을 큰 것부터 돌려준다(본문, 그다음 상한 표지). 직렬화하지 못하면 크기·해시 없는
// 표지 하나다. 응답이 없던 호출은 없다.
func (r *Recorder) bodyChoices(call recordedCall) []recordTexts {
	if call.request == nil || call.response == nil {
		return nil
	}
	reqText, reqErr := r.requestText(*call.request)
	respText, respErr := responseText(*call.response, call.stopReason, call.usage)
	if reqErr != nil || respErr != nil {
		log.Print("[llmrec] 본문을 직렬화하지 못해 크기·해시 없이 표지만 남김")
		marker := recordedText{Format: recordFormat, Dropped: droppedSerializeError}
		return envelopeChoice(call.errorCode, marker, marker)
	}
	prompt := clipText(reqText, promptHeadBytes, promptTailBytes)
	answer := clipText(respText, responseHeadBytes, responseTailBytes)
	return append(envelopeChoice(call.errorCode, prompt, answer),
		envelopeChoice(call.errorCode, droppedText(prompt, droppedRunLimit), droppedText(answer, droppedRunLimit))...)
}

// envelopeChoice는 두 본문 칸의 봉투다. 봉투를 만들지 못하면 그 모양은 고르지 않는다.
func envelopeChoice(errorCode string, prompt, answer recordedText) []recordTexts {
	request, reqErr := recordJSON(prompt)
	response, respErr := recordJSON(answer)
	if reqErr != nil || respErr != nil {
		log.Print("[llmrec] 본문 칸 봉투를 만들지 못해 그 모양을 건너뜀")
		return nil
	}
	return []recordTexts{{errorCode: errorCode, request: request, response: response}}
}
