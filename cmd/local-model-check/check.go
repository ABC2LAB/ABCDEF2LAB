package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/llmpolicy"
	"github.com/Autumn-27/norma/llm"
)

// 제품 상수의 사본이다. 원본이 바뀌면 같이 바꾼다(시험이 앞의 하나를 대조한다).
const (
	// server.LocalModelAPIKeyPlaceholder: 설치가 로컬 프로필에 넣는 자리표시 키. SDK가 Bearer로 보낸다.
	localModelAPIKey = "local-managed"
	// server/first_diagnosis_model_budget.go firstDiagnosisFramingTokens: 요청 JSON 바이트에 더하는 여유.
	productFramingBytes = 4096
	// 설치 프로필 ID. 점검은 manifest 하나만 만들므로 값은 결과에 영향이 없다.
	checkProfileID = 1
	// url_preparation_config.go의 회차 입력 상한(InputTokensPerCall 4096…4 MiB, 1024 배수)을 K로 바꾼 값.
	minContextWindowK = 4
	maxContextWindowK = 4096
)

// 원문 응답에서 읽는 상한. 모델 목록·오류 본문만 읽는다.
const maxRawResponseBytes = 1 << 20

// 큰 요청 점검의 단어 하나당 최소 토큰 수 비율. 공백으로 나뉜 영어 단어는 토크나이저에서 보통 1토큰 이상이므로,
// 보고된 입력 토큰이 단어 수의 이 비율보다 작으면 서버가 프롬프트를 잘랐다고 본다.
const truncationWordRatio = 0.9

const (
	stateCompatible   = "compatible"
	stateModelLimited = "model_limited"
	stateIncompatible = "incompatible"

	resultPass  = "pass"
	resultFail  = "fail"
	resultModel = "model"
	resultWarn  = "warn"
	resultSkip  = "skip"
)

type localModel struct {
	Model          string   `json:"model"`
	BaseURL        string   `json:"base_url"`
	Addresses      []string `json:"addresses"`
	ContextWindowK int      `json:"context_window_k"`
	MaxTokens      int      `json:"max_tokens"`
}

type options struct {
	LocalModel  localModel
	CallTimeout time.Duration
	SkipContext bool
	// lookupIP는 시험용 resolver다. nil이면 제품과 같은 기본 resolver를 쓴다.
	lookupIP llmpolicy.LookupIPFunc
}

type checkResult struct {
	Name      string `json:"name"`
	Result    string `json:"result"`
	Code      string `json:"code"`
	Message   string `json:"message"`
	LatencyMS int64  `json:"latency_ms,omitempty"`
	// 숫자 근거. 모델 출력·오류 원문은 싣지 않는다.
	HTTPStatus   int   `json:"http_status,omitempty"`
	InputTokens  int   `json:"input_tokens,omitempty"`
	OutputTokens int   `json:"output_tokens,omitempty"`
	RequestBytes int64 `json:"request_bytes,omitempty"`
	MinTokens    int64 `json:"expected_min_input_tokens,omitempty"`
}

type report struct {
	State  string        `json:"state"`
	Checks []checkResult `json:"checks"`
	// 제품이 이 설정으로 보낼 수 있는 가장 큰 요청(예약 상한)과 그때 서버가 센 입력 토큰. 컨텍스트 중 실제로 쓰는 몫의 근거다.
	ProductMaxRequestBytes int64 `json:"product_max_request_bytes"`
	MaxRequestInputTokens  int   `json:"max_request_input_tokens,omitempty"`
}

type checker struct {
	opts     options
	cfg      agent.Config
	policy   *llmpolicy.Policy
	provider llm.Provider
	raw      *http.Client
	report   report
}

func check(opts options) report {
	c := &checker{opts: opts}
	m := opts.LocalModel
	c.report.ProductMaxRequestBytes = int64(m.ContextWindowK) * 1024
	if !c.checkInput() || !c.checkPolicy() {
		return c.finish()
	}
	c.checkModels()
	if !c.checkChat() {
		return c.finish()
	}
	c.checkTools()
	c.checkJSON()
	c.checkContext()
	c.checkUnknownModel()
	return c.finish()
}

func (c *checker) add(r checkResult) { c.report.Checks = append(c.report.Checks, r) }

func (c *checker) finish() report {
	c.report.State = stateCompatible
	for _, r := range c.report.Checks {
		switch r.Result {
		case resultFail:
			c.report.State = stateIncompatible
			return c.report
		case resultModel:
			c.report.State = stateModelLimited
		}
	}
	return c.report
}

// checkInput은 설치가 받는 값의 범위와, 설치 manifest(입력 그대로)와 실행 경로(ConfigFrom 정규화)의 base_url이 같은지 본다.
// 다르면 설치는 통과해도 실행 때 프로필 결속이 어긋나 모든 모델 호출이 막힌다.
func (c *checker) checkInput() bool {
	m := c.opts.LocalModel
	r := checkResult{Name: "input", Result: resultPass, Code: "input_valid", Message: "설치 입력 범위가 맞습니다"}
	u, err := url.Parse(m.BaseURL)
	switch {
	case err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "":
		r.Result, r.Code, r.Message = resultFail, "base_url_invalid", "base_url은 http(s)://주소[:포트]/경로 형식이어야 합니다"
	case agent.ConfigFrom("openai", m.Model, m.BaseURL, localModelAPIKey, "").BaseURL != m.BaseURL:
		r.Result, r.Code, r.Message = resultFail, "base_url_not_normalized", "base_url 끝의 '/'나 '/chat/completions'를 빼야 합니다(예: http://주소:포트/v1). 그대로 설치하면 실행 때 프로필 결속이 어긋납니다"
	case strings.TrimSpace(m.Model) != m.Model || m.Model == "":
		r.Result, r.Code, r.Message = resultFail, "model_invalid", "model은 앞뒤 공백 없는 서버의 모델 이름이어야 합니다"
	case m.ContextWindowK < minContextWindowK || m.ContextWindowK > maxContextWindowK:
		r.Result, r.Code, r.Message = resultFail, "context_window_out_of_range", fmt.Sprintf("context_window_k는 %d…%d여야 합니다", minContextWindowK, maxContextWindowK)
	case m.MaxTokens < 1 || int64(m.MaxTokens) > int64(m.ContextWindowK)*1024:
		r.Result, r.Code, r.Message = resultFail, "max_tokens_out_of_range", "max_tokens는 1 이상, context_window_k×1024 이하여야 합니다"
	case u.Scheme == "https":
		r.Result, r.Code, r.Message = resultWarn, "https_system_ca_only", "https는 제품 이미지의 시스템 CA로만 검증합니다. 사설 CA 인증서는 지금 지원하지 않습니다"
	}
	c.add(r)
	return r.Result != resultFail
}

// checkPolicy는 설치기와 같은 모양의 manifest로 연결 정책을 만들고 실행 경로의 프로필 대상으로 해석한다.
func (c *checker) checkPolicy() bool {
	m := c.opts.LocalModel
	manifest, err := json.Marshal(map[string]any{"version": 1, "profiles": []any{map[string]any{
		"profile_id": checkProfileID, "format": "openai", "model": m.Model, "base_url": m.BaseURL, "addresses": m.Addresses,
	}}})
	if err != nil {
		c.add(checkResult{Name: "policy", Result: resultFail, Code: "policy_invalid", Message: "연결 정책을 만들 수 없습니다"})
		return false
	}
	resolver, err := llmpolicy.ParseProfileManifest(manifest)
	if err != nil {
		c.add(checkResult{Name: "policy", Result: resultFail, Code: "policy_invalid", Message: "addresses는 사설·루프백 IP(10/8·172.16/12·192.168/16·127/8·::1·fc00::/7)여야 하고, base_url이 IP면 그 IP와 같아야 합니다"})
		return false
	}
	c.cfg = agent.ConfigFrom("openai", m.Model, m.BaseURL, localModelAPIKey, "")
	c.cfg.ContextWindowK, c.cfg.MaxTokens, c.cfg.Stream = m.ContextWindowK, m.MaxTokens, false
	// 제품 진단 경로와 같이 SDK 재시도를 끈다(결과 불명 응답을 다시 보내지 않음).
	c.cfg.Retry = agent.RetryConfig{ConnectAttempts: -1, EmptyAttempts: -1, StreamAttempts: -1}
	policy, err := resolver.Resolve(llmpolicy.ProfileTarget{ID: checkProfileID, Format: string(c.cfg.Format), Model: c.cfg.Model, BaseURL: c.cfg.BaseURL})
	if err != nil {
		c.add(checkResult{Name: "policy", Result: resultFail, Code: "profile_binding_mismatch", Message: "실행 경로의 프로필 대상이 설치 manifest와 맞지 않습니다"})
		return false
	}
	c.policy = policy
	options := llmpolicy.ClientOptions{DisableRedirects: true, LookupIP: c.opts.lookupIP}
	if c.provider, err = c.cfg.NewLocalProvider(policy, options); err != nil {
		c.add(checkResult{Name: "policy", Result: resultFail, Code: "provider_unavailable", Message: "로컬 provider를 만들 수 없습니다"})
		return false
	}
	options.Timeout = c.opts.CallTimeout
	if c.raw, err = llmpolicy.NewClient(policy, options); err != nil {
		c.add(checkResult{Name: "policy", Result: resultFail, Code: "provider_unavailable", Message: "연결 정책 클라이언트를 만들 수 없습니다"})
		return false
	}
	c.add(checkResult{Name: "policy", Result: resultPass, Code: "policy_valid", Message: "설치 manifest와 실행 경로의 프로필 결속이 맞습니다"})
	return true
}

// checkModels는 모델 목록에 설치할 이름이 있는지 본다. 제품은 목록을 부르지 않으므로 경로가 없으면 참고로만 남긴다.
func (c *checker) checkModels() {
	r := checkResult{Name: "models"}
	start := time.Now()
	req, err := http.NewRequest(http.MethodGet, c.cfg.BaseURL+"/models", nil)
	if err != nil {
		r.Result, r.Code, r.Message = resultFail, "request_invalid", "모델 목록 요청을 만들 수 없습니다"
		c.add(r)
		return
	}
	req.Header.Set("Authorization", "Bearer "+localModelAPIKey)
	status, body, err := c.do(req)
	r.LatencyMS, r.HTTPStatus = time.Since(start).Milliseconds(), status
	switch {
	case err != nil:
		// 목록 GET은 제품 실행 경로에 없다. 같은 서버의 chat POST가 이어서 확인된다.
		r.Result, r.Code, r.Message = resultWarn, transportCode(err), transportMessage(err)
	case status == http.StatusNotFound:
		r.Result, r.Code, r.Message = resultWarn, "models_endpoint_absent", "모델 목록 경로가 없습니다(제품은 부르지 않음)"
	case status != http.StatusOK:
		r.Result, r.Code, r.Message = resultWarn, "models_status_unexpected", "모델 목록 응답 상태가 200이 아닙니다"
	default:
		var list struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		found := false
		if json.Unmarshal(body, &list) == nil {
			for _, item := range list.Data {
				found = found || item.ID == c.cfg.Model
			}
		}
		if found {
			r.Result, r.Code, r.Message = resultPass, "model_listed", "모델 목록에 설치할 이름이 있습니다"
		} else {
			// 제품은 모델 목록을 부르지 않는다. 서버가 별칭을 받아도 목록에는 다른 이름을 낼 수 있다.
			r.Result, r.Code, r.Message = resultWarn, "model_not_listed", "모델 목록에 설치할 이름이 없습니다. 실제 chat 호출의 모델 이름을 확인하세요"
		}
	}
	c.add(r)
}

// checkChat은 제품 예산 정산(settle)이 받는 응답인지 본다: 입력 토큰 > 0, 출력 ≤ max_tokens, 입력 ≤ 요청 바이트 예약.
func (c *checker) checkChat() bool {
	req := llm.CompletionRequest{
		System:    []string{"This is a connectivity check. Answer briefly."},
		Messages:  []llm.Message{llm.UserText("Reply with the single word OK.")},
		MaxTokens: c.cfg.MaxTokens,
	}
	r := checkResult{Name: "chat"}
	msg, stop, use, reserved, latency, err := c.complete(req)
	r.LatencyMS, r.InputTokens, r.OutputTokens, r.RequestBytes = latency, use.InputTokens, use.OutputTokens, reserved
	text := msg.Text()
	switch {
	case err != nil:
		r.Result, r.Code, r.Message = resultFail, transportCode(err), transportMessage(err)
	case !settleUsage(&r, use, reserved, req.MaxTokens):
	case hasInlineReasoning(text):
		r.Result, r.Code, r.Message = resultFail, "reasoning_in_content", "사고 과정(<think>)이 본문에 섞여 옵니다. 서버의 reasoning 분리 설정을 켜세요"
	case strings.TrimSpace(text) == "" && stop == "length":
		r.Result, r.Code, r.Message = resultModel, "reasoning_exhausted_max_tokens", "모델이 max_tokens 안에 본문을 내지 못했습니다(사고에 다 씀). max_tokens를 늘리거나 사고를 줄이세요"
	case strings.TrimSpace(text) == "":
		r.Result, r.Code, r.Message = resultModel, "empty_text", "모델이 본문 없이 응답했습니다"
	default:
		r.Result, r.Code, r.Message = resultPass, "chat_completed", "비스트리밍 응답·사용량이 제품 정산 조건에 맞습니다"
	}
	c.add(r)
	return r.Result != resultFail
}

// checkTools는 도구 호출 → 결과 반환 → 두 번째 도구 호출 → 최종 답의 연속 흐름을 본다. SDK·서버 오류는 fail,
// 모델이 도구를 부르지 않거나 인자를 잘못 만들면 model이다.
func (c *checker) checkTools() {
	tool := llm.ToolSchema{
		Name:        "lookup_marker",
		Description: "Returns the marker value stored for a key.",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{"key": map[string]any{"type": "string"}}, "required": []string{"key"}},
	}
	values := map[string]string{"alpha": "MARKER-7341", "bravo": "MARKER-2958"}
	messages := []llm.Message{llm.UserText(`Call lookup_marker with key "alpha". After you receive the result, call lookup_marker with key "bravo". After both results, reply with the two marker values separated by a space and nothing else.`)}
	r := checkResult{Name: "tools"}
	asked := map[string]bool{}
	var total int64
	for round := 0; round < 4; round++ {
		request := llm.CompletionRequest{
			System:    []string{"You are a tool-calling check. Use the provided tool exactly as instructed."},
			Messages:  messages,
			Tools:     []llm.ToolSchema{tool},
			MaxTokens: c.cfg.MaxTokens,
		}
		msg, _, use, reserved, latency, err := c.complete(request)
		total += latency
		r.LatencyMS, r.InputTokens, r.OutputTokens = total, use.InputTokens, use.OutputTokens
		if err != nil {
			r.Result, r.Code, r.Message = resultFail, transportCode(err), transportMessage(err)
			if r.Code == "request_failed" {
				r.Code, r.Message = "tools_rejected", "도구를 넣은 요청을 서버가 처리하지 못했습니다. vLLM은 --enable-auto-tool-choice와 --tool-call-parser가 필요합니다"
				if round > 0 {
					r.Code, r.Message = "tool_result_rejected", "도구 결과를 돌려준 요청을 서버가 처리하지 못했습니다"
				}
			}
			c.add(r)
			return
		}
		if !settleUsage(&r, use, reserved, request.MaxTokens) {
			c.add(r)
			return
		}
		uses := msg.ToolUses()
		if len(uses) == 0 {
			text := msg.Text()
			switch {
			case len(asked) == 0:
				r.Result, r.Code, r.Message = resultModel, "tool_not_called", "모델이 도구를 부르지 않았습니다(도구 호출 템플릿 또는 모델 능력)"
				if hasInlineReasoning(text) || strings.Contains(text, "<tool_call>") {
					r.Result, r.Code, r.Message = resultFail, "tool_call_in_content", "도구 호출이 본문 글로 옵니다. 서버의 도구 호출 해석(tool parser) 설정이 필요합니다"
				}
			case !asked["bravo"]:
				r.Result, r.Code, r.Message = resultModel, "sequential_tool_not_called", "첫 도구 호출은 됐지만 이어지는 두 번째 호출을 하지 않았습니다"
			case strings.Contains(text, values["alpha"]) && strings.Contains(text, values["bravo"]):
				r.Result, r.Code, r.Message = resultPass, "tool_round_trip_completed", "도구 호출·결과 반환·연속 호출·최종 답이 이어졌습니다"
			default:
				r.Result, r.Code, r.Message = resultModel, "tool_result_not_used", "도구 결과를 최종 답에 쓰지 않았습니다"
			}
			c.add(r)
			return
		}
		results := llm.Message{Role: llm.RoleUser}
		for _, u := range uses {
			var in struct {
				Key string `json:"key"`
			}
			value, known := "", false
			if u.Name == tool.Name && json.Unmarshal(u.Input, &in) == nil {
				value, known = values[in.Key]
			}
			if !known {
				r.Result, r.Code, r.Message = resultModel, "tool_arguments_invalid", "모델이 도구 이름이나 인자를 잘못 만들었습니다"
				c.add(r)
				return
			}
			asked[in.Key] = true
			results.Content = append(results.Content, llm.ToolResultText(u.ID, value, false))
		}
		messages = append(messages, msg, results)
	}
	r.Result, r.Code, r.Message = resultModel, "tool_loop_unfinished", "도구 호출이 끝나지 않고 계속됐습니다"
	c.add(r)
}

// checkJSON은 선택 후보 분석처럼 본문 JSON 하나를 요구할 때 그대로 해석되는지 본다.
func (c *checker) checkJSON() {
	r := checkResult{Name: "json"}
	request := llm.CompletionRequest{
		System:    []string{"Respond with exactly one JSON object and nothing else: no prose, no code fences."},
		Messages:  []llm.Message{llm.UserText(`Return this object: {"status": "ok", "count": 3}`)},
		MaxTokens: c.cfg.MaxTokens,
	}
	msg, _, use, reserved, latency, err := c.complete(request)
	r.LatencyMS, r.InputTokens, r.OutputTokens = latency, use.InputTokens, use.OutputTokens
	text := strings.TrimSpace(msg.Text())
	var out struct {
		Status string `json:"status"`
		Count  int    `json:"count"`
	}
	dec := json.NewDecoder(strings.NewReader(text))
	dec.DisallowUnknownFields()
	switch {
	case err != nil:
		r.Result, r.Code, r.Message = resultFail, transportCode(err), transportMessage(err)
	case !settleUsage(&r, use, reserved, request.MaxTokens):
	case hasInlineReasoning(text):
		r.Result, r.Code, r.Message = resultFail, "reasoning_in_content", "사고 과정(<think>)이 본문에 섞여 JSON을 해석할 수 없습니다. 서버의 reasoning 분리 설정을 켜세요"
	case !oneJSONValue(dec, &out) || out.Status != "ok" || out.Count != 3:
		r.Result, r.Code, r.Message = resultModel, "json_not_followed", "모델이 요구한 JSON 하나만 내지 않았습니다"
		if strings.HasPrefix(text, "```") {
			r.Code, r.Message = "json_fenced", "모델이 JSON을 코드 블록으로 감쌌습니다"
		}
	default:
		r.Result, r.Code, r.Message = resultPass, "json_followed", "본문 JSON이 그대로 해석됩니다"
	}
	c.add(r)
}

// checkContext는 제품이 이 설정으로 보낼 수 있는 가장 큰 영어 단어 요청과 설치한 출력 상한을 보낸다.
// 서버가 거부하거나 보고한 입력 토큰이 단어 수보다 적으면 서버 설정·잘림을 점검해야 한다.
// 한 요청만으로 서버의 실제 최대 컨텍스트를 증명할 수는 없다.
func (c *checker) checkContext() {
	r := checkResult{Name: "context"}
	if c.opts.SkipContext {
		r.Result, r.Code, r.Message = resultSkip, "context_skipped", "큰 요청 점검을 건너뛰었습니다"
		c.add(r)
		return
	}
	limit := int64(c.cfg.ContextWindowK) * 1024
	build := func(words int) llm.CompletionRequest {
		return llm.CompletionRequest{
			System:    []string{"This is a context length check. Ignore the filler text and reply with the single word OK."},
			Messages:  []llm.Message{llm.UserText(filler(words) + "\nReply with the single word OK.")},
			MaxTokens: c.cfg.MaxTokens,
		}
	}
	// 단어 하나는 바이트 수가 일정하지 않아 예약 상한 아래에서 가장 큰 단어 수를 이분 탐색한다.
	lo, hi := 0, int(limit)
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if requestBytes(build(mid)) <= limit {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	if lo == 0 {
		r.Result, r.Code, r.Message = resultFail, "context_window_too_small", "context_window_k가 너무 작아 제품 요청이 들어가지 않습니다"
		c.add(r)
		return
	}
	request := build(lo)
	_, _, use, reserved, latency, err := c.complete(request)
	r.LatencyMS, r.InputTokens, r.OutputTokens, r.RequestBytes = latency, use.InputTokens, use.OutputTokens, reserved
	r.MinTokens = int64(float64(lo) * truncationWordRatio)
	c.report.MaxRequestInputTokens = use.InputTokens
	switch {
	case err != nil:
		r.Result, r.Code, r.Message = resultFail, "context_rejected", "제품의 최대 요청을 서버가 처리하지 못했습니다. 서버 컨텍스트(vLLM --max-model-len, Ollama OLLAMA_CONTEXT_LENGTH)를 늘리거나 context_window_k를 줄이세요"
		if errors.Is(err, context.DeadlineExceeded) {
			r.Code, r.Message = "context_timeout", "제품의 최대 요청이 시간 상한 안에 끝나지 않았습니다"
		}
	case !settleUsage(&r, use, reserved, request.MaxTokens):
	case int64(use.InputTokens) < r.MinTokens:
		r.Result, r.Code, r.Message = resultFail, "context_truncated", "서버가 시험 프롬프트를 자른 것으로 보입니다. 서버 컨텍스트 설정을 확인하세요(Ollama는 OLLAMA_CONTEXT_LENGTH)"
	default:
		r.Result, r.Code, r.Message = resultPass, "context_accepted", "제품 상한 크기의 영어 단어 요청을 처리했습니다(서버의 전체 컨텍스트 설정은 별도 확인)"
	}
	c.add(r)
}

// checkUnknownModel은 서버가 요청의 모델 이름을 지키는지 본다. 없는 이름도 성공하면 설치에 고정한 모델 이름이
// 실제로 쓰이는 모델을 보장하지 않는다.
func (c *checker) checkUnknownModel() {
	r := checkResult{Name: "unknown_model"}
	body, err := json.Marshal(map[string]any{
		"model":      c.cfg.Model + "-local-model-check-absent",
		"messages":   []map[string]string{{"role": "user", "content": "Reply with OK."}},
		"max_tokens": 1,
		"stream":     false,
	})
	if err != nil {
		r.Result, r.Code, r.Message = resultFail, "request_invalid", "요청을 만들 수 없습니다"
		c.add(r)
		return
	}
	req, err := http.NewRequest(http.MethodPost, c.cfg.BaseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		r.Result, r.Code, r.Message = resultFail, "request_invalid", "요청을 만들 수 없습니다"
		c.add(r)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+localModelAPIKey)
	start := time.Now()
	status, _, err := c.do(req)
	r.LatencyMS, r.HTTPStatus = time.Since(start).Milliseconds(), status
	switch {
	case err != nil:
		r.Result, r.Code, r.Message = resultWarn, transportCode(err), transportMessage(err)
	case status >= 200 && status < 300:
		r.Result, r.Code, r.Message = resultWarn, "model_name_not_enforced", "서버가 없는 모델 이름에도 응답합니다. 서버에 올린 모델을 운영자가 따로 확인해야 합니다"
	case status >= 400 && status < 500:
		r.Result, r.Code, r.Message = resultPass, "unknown_model_rejected", "서버가 없는 모델 이름을 거부합니다"
	default:
		r.Result, r.Code, r.Message = resultWarn, "unknown_model_status_unexpected", "없는 모델 이름에 예상하지 못한 상태로 응답했습니다"
	}
	c.add(r)
}

// complete는 제품 예산과 같은 방식으로 요청 크기를 재고(요청 JSON 바이트 + 여유) 호출 하나를 보낸다.
func (c *checker) complete(req llm.CompletionRequest) (llm.Message, string, llm.Usage, int64, int64, error) {
	reserved := requestBytes(req)
	if reserved > int64(c.cfg.ContextWindowK)*1024 {
		return llm.Message{}, "", llm.Usage{}, reserved, 0, errRequestTooLarge
	}
	ctx, cancel := context.WithTimeout(context.Background(), c.opts.CallTimeout)
	defer cancel()
	start := time.Now()
	msg, stop, use, err := c.provider.Complete(ctx, req)
	return msg, stop, use, reserved, time.Since(start).Milliseconds(), err
}

var errRequestTooLarge = errors.New("request exceeds product reservation")

// requestBytes는 server FirstDiagnosisModelBudget.reserve의 입력 예약과 같은 계산이다.
func requestBytes(req llm.CompletionRequest) int64 {
	raw, err := json.Marshal(req)
	if err != nil {
		return 1 << 62
	}
	return int64(len(raw)) + productFramingBytes
}

// settleUsage는 제품 FirstDiagnosisModelBudget.settle의 성공 응답 정산 조건을 확인한다.
func settleUsage(r *checkResult, use llm.Usage, reserved int64, outputLimit int) bool {
	switch {
	case use.InputTokens <= 0:
		r.Result, r.Code, r.Message = resultFail, "usage_missing", "응답에 양수 usage.prompt_tokens가 없습니다. 제품은 회차 모델 호출을 막습니다"
	case use.OutputTokens < 0 || use.OutputTokens > outputLimit || use.CacheReadTokens < 0 || use.CacheWriteTokens < 0:
		r.Result, r.Code, r.Message = resultFail, "usage_over_limit", "보고된 사용량이 출력·캐시 상한을 벗어났습니다. 제품은 회차 모델 호출을 막습니다"
	case int64(use.InputTokens) > reserved:
		r.Result, r.Code, r.Message = resultFail, "usage_over_reservation", "보고된 입력 토큰이 요청 바이트 예약보다 큽니다"
	default:
		return true
	}
	return false
}

func oneJSONValue(dec *json.Decoder, out any) bool {
	if dec.Decode(out) != nil {
		return false
	}
	var extra any
	return errors.Is(dec.Decode(&extra), io.EOF)
}

func (c *checker) do(req *http.Request) (int, []byte, error) {
	resp, err := c.raw.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxRawResponseBytes))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, body, nil
}

func transportCode(err error) string {
	switch {
	case errors.Is(err, llmpolicy.ErrRequestBlocked):
		return "policy_blocked"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, errRequestTooLarge):
		return "request_too_large"
	}
	return "request_failed"
}

func transportMessage(err error) string {
	switch transportCode(err) {
	case "policy_blocked":
		return "연결 정책이 막았습니다. 서버 주소가 addresses와 같은지, DNS 이름이면 해석 결과가 모두 addresses 안인지 확인하세요"
	case "timeout":
		return "시간 상한 안에 응답이 없습니다"
	case "request_too_large":
		return "요청이 제품 예약 상한을 넘습니다. context_window_k를 늘리세요"
	}
	return "요청이 실패했습니다(연결 거부·서버 오류·응답 형식 불일치). 서버 로그를 확인하세요"
}

func hasInlineReasoning(text string) bool {
	return strings.Contains(text, "<think>") || strings.Contains(text, "</think>")
}

// filler는 서로 다른 짧은 영어 단어를 n개 잇는다. 단어 하나는 대부분의 토크나이저에서 1토큰 이상이다.
func filler(n int) string {
	words := [...]string{"river", "stone", "cloud", "maple", "orbit", "piano", "lemon", "tiger", "candle", "harbor",
		"violet", "copper", "meadow", "falcon", "garden", "silver", "anchor", "breeze", "canyon", "dragon",
		"ember", "forest", "glacier", "hollow", "island", "jungle", "kettle", "lantern", "marble", "needle",
		"oasis", "pepper", "quartz", "ribbon", "saddle", "thunder", "umbrella", "valley", "willow", "yonder"}
	var b strings.Builder
	b.Grow(n * 8)
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(words[i%len(words)])
	}
	return b.String()
}
