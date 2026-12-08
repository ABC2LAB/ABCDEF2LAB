package llmrec

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"unicode/utf8"

	"github.com/Autumn-27/artex/llmpolicy"
	"github.com/Autumn-27/norma/llm"
)

// 기록 칸 규칙(DLP 폐기 ⑥-2c, 사용자 결정 2026-11-30). 바이트 수는 칸에 넣기 전 원래 글 기준이다.
// 한도는 모델 동작 분석(헤매는 지점 찾기)에 맞춘다(사용자 결정 2026-12-08). 기록은 켠 설치에서만 남는다.
const (
	// recordFormat은 request_body·response_body 칸의 봉투 형식 이름이다. 형식을 바꾸면 이름도 바꾼다.
	recordFormat = "llmrec_text_v1"
	// 프롬프트 칸은 앞(지침·처음 문맥)과 뒤(가장 최근 대화)를 남긴다. 뒤는 Planner 라운드 입력(그래프 전체)이나 큰 도구
	// 결과처럼 한 번에 들어온 입력이 통째로 남을 만큼 둔다. 그보다 앞의 대화는 같은 세션의 이전 행에 있다.
	promptHeadBytes = 32 << 10
	promptTailBytes = 224 << 10
	// 응답 칸은 앞(도구 호출·답 글·추론 시작)과 뒤(추론 끝)를 남긴다. 응답은 출력 토큰 상한에 묶여 보통 다 들어간다.
	responseHeadBytes = 192 << 10
	responseTailBytes = 64 << 10
	// runRecordLimitBytes는 회차(task) 하나가 llm_records 본문 칸에 쓸 수 있는 총량이다. 긴 회차도 끝까지 남게 둔다.
	runRecordLimitBytes = 1 << 30
)

// 본문을 남기지 못한 까닭. 고정 값만 쓴다(원문·오류 글을 넣지 않는다).
const (
	droppedRunLimit       = "run_record_limit"
	droppedSerializeError = "serialize_failed"
)

// recordedText는 본문 칸 하나다. 다 들어가면 text, 잘리면 head(+tail)와 omitted_bytes가 실린다. bytes·sha256은 자르기
// 전 원래 글 전체의 값이다. dropped면 글 없이 크기·해시만 남는다.
type recordedText struct {
	Format       string `json:"format"`
	Bytes        int    `json:"bytes"`
	SHA256       string `json:"sha256"`
	OmittedBytes int    `json:"omitted_bytes"`
	Text         string `json:"text,omitempty"`
	Head         string `json:"head,omitempty"`
	Tail         string `json:"tail,omitempty"`
	Dropped      string `json:"dropped,omitempty"`
}

// clipText는 글의 앞 headMax·뒤 tailMax 바이트만 남긴다. 자르는 자리는 UTF-8 글자 경계로 물린다(입력은 json 직렬화
// 결과라 늘 올바른 UTF-8이다). 잘린 바이트 수는 실제로 뺀 만큼이다.
func clipText(s string, headMax, tailMax int) recordedText {
	sum := sha256.Sum256([]byte(s))
	out := recordedText{Format: recordFormat, Bytes: len(s), SHA256: hex.EncodeToString(sum[:])}
	if len(s) <= headMax+tailMax {
		out.Text = s
		return out
	}
	head := headMax
	for head > 0 && !utf8.RuneStart(s[head]) {
		head--
	}
	tail := len(s) - tailMax
	for tail < len(s) && !utf8.RuneStart(s[tail]) {
		tail++
	}
	out.Head, out.Tail = s[:head], s[tail:]
	out.OmittedBytes = len(s) - len(out.Head) - len(out.Tail)
	return out
}

// droppedText는 글 없이 크기·해시와 까닭만 남긴 칸이다.
func droppedText(full recordedText, reason string) recordedText {
	return recordedText{Format: recordFormat, Bytes: full.Bytes, SHA256: full.SHA256, OmittedBytes: full.Bytes, Dropped: reason}
}

// recordJSON은 HTML 이스케이프 없이 직렬화한다(기록은 사람이 읽는 원문이고, sha256도 이 바이트로 잰다).
func recordJSON(v any) (string, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return string(bytes.TrimSuffix(b.Bytes(), []byte("\n"))), nil
}

type recordedThinking struct {
	Type   string `json:"type"`
	Effort string `json:"effort"`
}

// recordedRequest는 프롬프트 칸의 직렬화 순서다. 작은 설정 칸과 지침(system)을 앞에, 대화(messages)를 뒤에 둬서 앞
// 32 KiB에 지침·처음 문맥이, 뒤 224 KiB에 가장 최근 대화가 남는다. 도구는 이름만 싣는다(전체 schema는 빌드마다 같다).
type recordedRequest struct {
	MaxTokens   int               `json:"max_tokens"`
	Temperature *float64          `json:"temperature,omitempty"`
	Thinking    *recordedThinking `json:"thinking,omitempty"`
	Stop        []string          `json:"stop,omitempty"`
	ToolsCount  int               `json:"tools_count,omitempty"`
	Tools       []string          `json:"tools,omitempty"`
	System      []string          `json:"system"`
	Messages    []llm.Message     `json:"messages"`
}

// requestView는 원본 ARTEX의 serializeRequest와 같은 칸을 같은 의미로 싣는다(thinking은 실제로 보낸 유효값). 대화 안의
// 이전 턴 추론 블록은 싣지 않는다. 그 추론은 그 턴을 답한 행의 응답 칸(reasoning)에 이미 있다.
func (r *Recorder) requestView(req llm.CompletionRequest) recordedRequest {
	view := recordedRequest{MaxTokens: req.MaxTokens, Temperature: req.Temperature, Stop: req.Stop, System: req.System, Messages: messagesWithoutThinking(req.Messages)}
	effType := r.thinkingType
	if req.Thinking != "" {
		effType = req.Thinking
	}
	if effType != "" || r.reasoningEffort != "" {
		view.Thinking = &recordedThinking{Type: effType, Effort: r.reasoningEffort}
	}
	if len(req.Tools) > 0 {
		view.ToolsCount = len(req.Tools)
		view.Tools = make([]string, len(req.Tools))
		for i, tool := range req.Tools {
			view.Tools[i] = tool.Name
		}
	}
	return view
}

// recordedResponse는 응답 칸의 직렬화 순서다. 끝난 까닭·사용량·도구 호출·답 글을 앞에, 모델 추론 글(reasoning)을 맨
// 뒤에 둬서 칸이 잘려도 행동과 추론의 시작·끝이 남는다. 추론 블록이 여럿이면 순서대로 빈 줄로 잇는다. thinking_bytes는
// 잇기 전 추론 글 바이트 합이다.
type recordedResponse struct {
	StopReason    string             `json:"stop_reason"`
	Usage         llm.Usage          `json:"usage"`
	ThinkingBytes int                `json:"thinking_bytes,omitempty"`
	Content       []llm.ContentBlock `json:"content"`
	Reasoning     string             `json:"reasoning,omitempty"`
}

// marshalRecord는 v를 직렬화한다. 메시지 안의 도구 입력(json.RawMessage)이 올바른 JSON이 아니면 직렬화가 실패하므로,
// 그때만 깊은 사본에서 그 입력을 JSON 문자열로 바꿔 다시 한다. 원래 요청·응답은 바꾸지 않는다.
func marshalRecord(v any, fix func() any) (string, error) {
	text, err := recordJSON(v)
	if err == nil {
		return text, nil
	}
	return recordJSON(fix())
}

func (r *Recorder) requestText(req llm.CompletionRequest) (string, error) {
	view := r.requestView(req)
	return marshalRecord(view, func() any {
		view.Messages = recordableMessages(view.Messages)
		return view
	})
}

func responseText(msg llm.Message, stopReason string, usage llm.Usage) (string, error) {
	content, thinking := withoutThinking(msg.Content)
	view := recordedResponse{StopReason: stopReason, Usage: usage, ThinkingBytes: thinking, Content: responseBlocks(content), Reasoning: reasoningText(msg.Content)}
	return marshalRecord(view, func() any {
		view.Content = recordableBlocks(view.Content)
		return view
	})
}

// responseBlocks는 도구 호출을 앞으로 옮긴다(응답 칸은 앞만 남기므로). 같은 종류 안의 순서는 그대로다.
func responseBlocks(blocks []llm.ContentBlock) []llm.ContentBlock {
	out := make([]llm.ContentBlock, 0, len(blocks))
	for _, block := range blocks {
		if block.Type == llm.BlockToolUse {
			out = append(out, block)
		}
	}
	for _, block := range blocks {
		if block.Type != llm.BlockToolUse {
			out = append(out, block)
		}
	}
	return out
}

// reasoningText는 추론 블록의 글을 순서대로 빈 줄로 이은 것이다. 서명(Signature)은 제공자 검증용이라 싣지 않는다.
func reasoningText(blocks []llm.ContentBlock) string {
	var parts []string
	for _, block := range blocks {
		if block.Type == llm.BlockThinking && block.Thinking != "" {
			parts = append(parts, block.Thinking)
		}
	}
	return strings.Join(parts, "\n\n")
}

// withoutThinking은 추론 블록을 뺀 사본과 뺀 추론 글 바이트 수다. 추론 블록이 없으면 원래 조각을 그대로 돌려준다.
func withoutThinking(blocks []llm.ContentBlock) ([]llm.ContentBlock, int) {
	dropped, found := 0, false
	for _, block := range blocks {
		if block.Type == llm.BlockThinking {
			found = true
			dropped += len(block.Thinking)
		}
	}
	if !found {
		return blocks, 0
	}
	out := make([]llm.ContentBlock, 0, len(blocks))
	for _, block := range blocks {
		if block.Type != llm.BlockThinking {
			out = append(out, block)
		}
	}
	return out, dropped
}

func messagesWithoutThinking(messages []llm.Message) []llm.Message {
	var out []llm.Message
	for i, message := range messages {
		content, dropped := withoutThinking(message.Content)
		if dropped == 0 && len(content) == len(message.Content) {
			if out != nil {
				out[i] = message
			}
			continue
		}
		if out == nil {
			out = make([]llm.Message, len(messages))
			copy(out, messages[:i])
		}
		out[i] = llm.Message{Role: message.Role, Content: content}
	}
	if out == nil {
		return messages
	}
	return out
}

func recordableMessages(messages []llm.Message) []llm.Message {
	out := make([]llm.Message, len(messages))
	for i, message := range messages {
		out[i] = llm.Message{Role: message.Role, Content: recordableBlocks(message.Content)}
	}
	return out
}

func recordableBlocks(blocks []llm.ContentBlock) []llm.ContentBlock {
	if blocks == nil {
		return nil
	}
	out := make([]llm.ContentBlock, len(blocks))
	for i, block := range blocks {
		if len(block.Input) > 0 && !json.Valid(block.Input) {
			quoted, _ := json.Marshal(string(block.Input))
			block.Input = quoted
		}
		block.Content = recordableBlocks(block.Content)
		out[i] = block
	}
	return out
}

// recordErrorCode는 error 칸의 고정 사유다. 오류 글은 싣지 않는다(제공자 응답·보호 값이 섞일 수 있다). 진단 기록
// (diagnostic.go)과 같은 갈래로 나눈다. httpStatus는 이 호출이 받은 마지막 HTTP 상태 숫자다(lastHTTPStatus, 없으면 0).
func recordErrorCode(ctx context.Context, err error, answered bool, httpStatus int) string {
	switch {
	case err == nil && answered:
		return ""
	case err == nil:
		return "no_response"
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled):
		return "cancelled"
	}
	var timeout net.Error
	if errors.As(err, &timeout) && timeout.Timeout() {
		return "timeout"
	}
	switch {
	case httpStatus == 401:
		return "http_unauthorized"
	case httpStatus == 429:
		return "http_rate_limited"
	case httpStatus >= 500 && httpStatus <= 599:
		return "http_server_error"
	case httpStatus >= 400 && httpStatus <= 499:
		return "http_client_error"
	}
	return "model_error"
}

// lastHTTPStatus는 이 호출이 받은 마지막 HTTP 상태다. 기록기가 감싼 로컬 모델은 Capture의 시도 기록에서, 기록 전용
// 감싸기(OpenRouter)는 transport가 남긴 상태 칸에서 읽는다. OpenRouter 제공자 감싸기는 HTTP 오류를 오류 하나로 바꾸고
// Capture도 없으므로 상태 칸이 없으면 401·429·5xx를 가를 수 없다. 둘 다 숫자뿐이다(본문·헤더·오류 글 없음).
func lastHTTPStatus(capture *Capture, status *llmpolicy.OpenRouterStatus) int {
	if attempts := capture.Metadata(); len(attempts) > 0 {
		return attempts[len(attempts)-1].Status
	}
	return status.HTTPStatus()
}

// withRecordedHTTPStatus는 기록 전용 감싸기가 호출 문맥에 상태 칸을 붙인다(기록을 켠 호출만).
func withRecordedHTTPStatus(ctx context.Context) (context.Context, *llmpolicy.OpenRouterStatus) {
	status := &llmpolicy.OpenRouterStatus{}
	return llmpolicy.WithOpenRouterStatus(ctx, status), status
}
