package main

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/norma/llm"
)

// recordFormat은 llmrec이 본문 칸 봉투에 쓰는 형식 이름이다(llmrec/record.go). 다른 형식은 읽지 않고 표시만 한다.
const recordFormat = "llmrec_text_v1"

// assistantMarker는 직렬화된 대화에서 모델 메시지가 시작하는 자리다. JSON 글 안의 따옴표는 이스케이프되므로
// 이 문자열은 메시지 객체의 시작에서만 나온다(llm.Message는 role, content 순서로 직렬화된다).
const assistantMarker = `{"role":"assistant"`

// reasoningKey는 응답 칸 글에서 추론 글이 시작하는 자리다(llmrec recordedResponse의 마지막 칸).
const reasoningKey = `,"reasoning":"`

// maxEscapeTrim은 잘린 JSON 문자열 조각을 풀 때 잘린 쪽에서 버려 볼 최대 바이트 수다(\uXXXX 한 개 길이).
const maxEscapeTrim = 6

type recordRow struct {
	ID                                   int64
	Time                                 time.Time
	Model, Profile, Session, Worker      string
	LatencyMs, InputTokens, OutputTokens int
	Status, Error, Request, Response     string
}

// envelope는 llm_records 본문 칸 하나다(llmrec recordedText).
type envelope struct {
	Format       string `json:"format"`
	Bytes        int    `json:"bytes"`
	OmittedBytes int    `json:"omitted_bytes"`
	Text         string `json:"text"`
	Head         string `json:"head"`
	Tail         string `json:"tail"`
	Dropped      string `json:"dropped"`
}

// bodyState는 본문 칸을 얼마나 읽었는지다. problem은 읽지 못한 까닭(빈 칸·다른 형식·봉투 오류·글 해석 실패)이다.
type bodyState struct {
	Bytes        int    `json:"bytes"`
	OmittedBytes int    `json:"omitted_bytes,omitempty"`
	Dropped      string `json:"dropped,omitempty"`
	Problem      string `json:"problem,omitempty"`
}

// block은 대화 조각 하나를 사람이 읽을 모양으로 펼친 것이다.
type block struct {
	Kind      string          `json:"kind"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Name      string          `json:"name,omitempty"`
	IsError   bool            `json:"is_error,omitempty"`
	Text      string          `json:"text,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
}

type inputMessage struct {
	Role   string  `json:"role"`
	Blocks []block `json:"blocks"`
}

type toolCall struct {
	ID    string          `json:"id,omitempty"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input,omitempty"`
}

// call은 호출 하나의 분석 단위다. NewInput은 이 호출 직전 모델 답 뒤에 들어온 메시지(도구 결과·라운드 입력)이고,
// 세션 첫 호출이면 대화 전체다. 그보다 앞의 대화는 같은 세션의 이전 호출에 있다.
type call struct {
	ID               int64          `json:"id"`
	Time             time.Time      `json:"ts"`
	Session          string         `json:"session"`
	Worker           string         `json:"worker"`
	Model            string         `json:"model"`
	Profile          string         `json:"profile"`
	LatencyMs        int            `json:"latency_ms"`
	InputTokens      int            `json:"input_tokens"`
	OutputTokens     int            `json:"output_tokens"`
	Status           string         `json:"status"`
	Error            string         `json:"error,omitempty"`
	Prompt           bodyState      `json:"prompt"`
	Tools            []string       `json:"tools,omitempty"`
	NewInput         []inputMessage `json:"new_input,omitempty"`
	NewInputPartial  bool           `json:"new_input_partial,omitempty"`
	Response         bodyState      `json:"response"`
	StopReason       string         `json:"stop_reason,omitempty"`
	ThinkingBytes    int            `json:"thinking_bytes,omitempty"`
	Reasoning        string         `json:"reasoning,omitempty"`
	ReasoningPartial bool           `json:"reasoning_partial,omitempty"`
	Text             string         `json:"text,omitempty"`
	ToolCalls        []toolCall     `json:"tool_calls,omitempty"`
	Flags            []string       `json:"flags,omitempty"`
	RepeatOf         int64          `json:"repeat_of,omitempty"`
}

func parseCall(row recordRow) call {
	c := call{ID: row.ID, Time: row.Time.UTC(), Session: row.Session, Worker: row.Worker, Model: row.Model, Profile: row.Profile,
		LatencyMs: row.LatencyMs, InputTokens: row.InputTokens, OutputTokens: row.OutputTokens, Status: row.Status, Error: row.Error}
	if env, state, ok := readEnvelope(row.Request); ok {
		c.Prompt = state
		c.Prompt.Problem = parseRequest(env, &c)
	} else {
		c.Prompt = state
	}
	if env, state, ok := readEnvelope(row.Response); ok {
		c.Response = state
		c.Response.Problem = parseResponse(env, &c)
	} else {
		c.Response = state
	}
	return c
}

// readEnvelope는 본문 칸 봉투를 푼다. 글이 있는 봉투만 ok다.
func readEnvelope(raw string) (envelope, bodyState, bool) {
	if strings.TrimSpace(raw) == "" {
		return envelope{}, bodyState{Problem: "empty"}, false
	}
	var env envelope
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		return envelope{}, bodyState{Bytes: len(raw), Problem: "invalid_envelope"}, false
	}
	state := bodyState{Bytes: env.Bytes, OmittedBytes: env.OmittedBytes, Dropped: env.Dropped}
	if env.Format != recordFormat {
		state.Problem = "unknown_format"
		return env, state, false
	}
	if env.Dropped != "" {
		return env, state, false
	}
	return env, state, true
}

type requestView struct {
	Tools    []string      `json:"tools"`
	Messages []llm.Message `json:"messages"`
}

// parseRequest는 프롬프트 칸에서 제공 도구 이름과 새 입력을 꺼낸다. 잘린 칸은 앞 조각에서 도구 이름을, 뒤 조각에서
// 마지막 모델 메시지 뒤의 메시지를 읽는다. 뒤 조각에 모델 메시지가 없으면(새 입력이 뒤 몫보다 큼) 뒤 조각 글을 그대로
// 싣고 NewInputPartial로 표시한다.
func parseRequest(env envelope, c *call) string {
	if env.Text != "" {
		var view requestView
		if err := json.Unmarshal([]byte(env.Text), &view); err != nil {
			return "unparsed"
		}
		c.Tools = view.Tools
		c.NewInput = renderMessages(afterLastAssistant(view.Messages))
		return ""
	}
	c.Tools = toolsFromHead(env.Head)
	messages, ok := messagesAfterLastAssistantFragment(env.Tail)
	if !ok {
		c.NewInput = []inputMessage{{Role: "unknown", Blocks: []block{{Kind: "raw_tail", Text: env.Tail}}}}
		c.NewInputPartial = true
		return ""
	}
	c.NewInput = renderMessages(messages)
	return ""
}

func afterLastAssistant(messages []llm.Message) []llm.Message {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == llm.RoleAssistant {
			return messages[i+1:]
		}
	}
	return messages
}

// messagesAfterLastAssistantFragment는 잘린 대화 JSON 뒤 조각에서 마지막 모델 메시지를 찾아 그 뒤 메시지들을 읽는다.
func messagesAfterLastAssistantFragment(fragment string) ([]llm.Message, bool) {
	start := strings.LastIndex(fragment, assistantMarker)
	if start < 0 {
		return nil, false
	}
	rest := fragment[start:]
	var out []llm.Message
	first := true
	for {
		rest = strings.TrimLeft(rest, " \t\r\n,")
		if rest == "" || rest[0] != '{' {
			break
		}
		dec := json.NewDecoder(strings.NewReader(rest))
		var message llm.Message
		if err := dec.Decode(&message); err != nil {
			return nil, false
		}
		if !first {
			out = append(out, message)
		}
		first = false
		rest = rest[dec.InputOffset():]
	}
	return out, true
}

// toolsFromHead는 잘린 프롬프트 앞 조각의 "tools" 칸을 읽는다(설정 칸 다음, system 앞이라 보통 앞 조각에 있다).
func toolsFromHead(head string) []string {
	const key = `"tools":`
	i := strings.Index(head, key)
	if i < 0 {
		return nil
	}
	var tools []string
	if json.NewDecoder(strings.NewReader(head[i+len(key):])).Decode(&tools) != nil {
		return nil
	}
	return tools
}

func renderMessages(messages []llm.Message) []inputMessage {
	out := make([]inputMessage, 0, len(messages))
	for _, message := range messages {
		item := inputMessage{Role: string(message.Role)}
		for _, b := range message.Content {
			item.Blocks = append(item.Blocks, renderBlock(b))
		}
		out = append(out, item)
	}
	return out
}

func renderBlock(b llm.ContentBlock) block {
	switch b.Type {
	case llm.BlockText:
		return block{Kind: "text", Text: b.Text}
	case llm.BlockToolResult:
		parts := make([]string, 0, len(b.Content))
		for _, inner := range b.Content {
			if inner.Text != "" {
				parts = append(parts, inner.Text)
			}
		}
		return block{Kind: "tool_result", ToolUseID: b.ToolUseID, IsError: b.IsError, Text: strings.Join(parts, "\n")}
	case llm.BlockToolUse:
		return block{Kind: "tool_use", ToolUseID: b.ID, Name: b.Name, Input: b.Input}
	case llm.BlockThinking:
		return block{Kind: "thinking", Text: b.Thinking}
	default:
		return block{Kind: string(b.Type), Text: b.Text}
	}
}

type responseView struct {
	StopReason    string             `json:"stop_reason"`
	ThinkingBytes int                `json:"thinking_bytes"`
	Content       []llm.ContentBlock `json:"content"`
	Reasoning     string             `json:"reasoning"`
}

// parseResponse는 응답 칸에서 끝난 까닭·도구 호출·답 글·추론을 꺼낸다. 잘린 칸이면 앞 조각의 추론 칸 앞까지를 응답으로
// 읽고, 추론은 앞 조각의 시작과 뒤 조각의 끝을 이어 붙인다(ReasoningPartial).
func parseResponse(env envelope, c *call) string {
	var view responseView
	problem := ""
	if env.Text != "" {
		if err := json.Unmarshal([]byte(env.Text), &view); err != nil {
			return "unparsed"
		}
	} else {
		at := strings.LastIndex(env.Head, reasoningKey)
		if at >= 0 && json.Unmarshal([]byte(env.Head[:at]+"}"), &view) == nil {
			start := partialJSONString(env.Head[at+len(reasoningKey):], false)
			end := partialJSONString(strings.TrimSuffix(env.Tail, `"}`), true)
			view.Reasoning = start + "\n…(추론 가운데 " + strconv.Itoa(env.OmittedBytes) + "바이트 잘림)…\n" + end
			c.ReasoningPartial = true
		} else {
			// 긴 답 글이나 도구 입력이 앞 몫을 다 쓰면 reasoning 키가 앞 조각에 없다.
			// 완성된 content 블록은 보존하고, 뒤 조각에서 추론을 따로 읽는다.
			var ok bool
			view, ok = responsePrefix(env.Head)
			if !ok {
				c.Text = env.Head
				return "unparsed"
			}
			problem = "clipped_content"
			if end := strings.LastIndex(env.Tail, reasoningKey); end >= 0 {
				var suffix responseView
				if json.Unmarshal([]byte("{"+env.Tail[end+1:]), &suffix) == nil {
					view.Reasoning = suffix.Reasoning
				}
			} else if view.ThinkingBytes > 0 {
				view.Reasoning = "…(추론 앞부분 잘림)…\n" + partialJSONString(strings.TrimSuffix(env.Tail, `"}`), true)
				c.ReasoningPartial = true
			}
		}
	}
	c.StopReason, c.ThinkingBytes, c.Reasoning = view.StopReason, view.ThinkingBytes, view.Reasoning
	var texts []string
	for _, b := range view.Content {
		switch b.Type {
		case llm.BlockToolUse:
			c.ToolCalls = append(c.ToolCalls, toolCall{ID: b.ID, Name: b.Name, Input: b.Input})
		case llm.BlockText:
			if b.Text != "" {
				texts = append(texts, b.Text)
			}
		}
	}
	c.Text = strings.Join(texts, "\n")
	return problem
}

// responsePrefix는 잘린 content 앞 조각에서 완성된 블록과 메타데이터만 읽는다.
func responsePrefix(head string) (responseView, bool) {
	const contentKey = `,"content":[`
	at := strings.Index(head, contentKey)
	if at < 0 {
		return responseView{}, false
	}
	prefix := head[:at+len(contentKey)]
	rest := head[at+len(contentKey):]
	var blocks []json.RawMessage
	for {
		rest = strings.TrimLeft(rest, " \t\r\n,")
		if !strings.HasPrefix(rest, "{") {
			break
		}
		dec := json.NewDecoder(strings.NewReader(rest))
		var block json.RawMessage
		if dec.Decode(&block) != nil {
			break
		}
		blocks = append(blocks, block)
		rest = rest[dec.InputOffset():]
	}
	var view responseView
	if json.Unmarshal([]byte(prefix+strings.Join(rawStrings(blocks), ",")+"]}"), &view) != nil {
		return responseView{}, false
	}
	return view, true
}

func rawStrings(blocks []json.RawMessage) []string {
	out := make([]string, len(blocks))
	for i, block := range blocks {
		out[i] = string(block)
	}
	return out
}

// partialJSONString은 잘린 JSON 문자열 내용 조각을 푼다. 잘린 쪽(atStart면 앞, 아니면 뒤)에 걸친 이스케이프를 최대
// maxEscapeTrim 바이트까지 버려 보고, 그래도 풀리지 않으면 조각을 그대로 돌려준다.
func partialJSONString(fragment string, atStart bool) string {
	for trim := 0; trim <= maxEscapeTrim && trim <= len(fragment); trim++ {
		piece := fragment[:len(fragment)-trim]
		if atStart {
			piece = fragment[trim:]
		}
		var out string
		if json.Unmarshal([]byte(`"`+piece+`"`), &out) == nil {
			return out
		}
	}
	return fragment
}
