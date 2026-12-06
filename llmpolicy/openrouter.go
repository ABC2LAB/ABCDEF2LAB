package llmpolicy

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"sync"
	"time"
)

const OpenRouterBaseURL = "https://openrouter.ai/api/v1"

// OpenRouterDefaultModel은 새 설치의 기본 외부 모델이다(사용자 2026-12-07: Qwen4-35B-A3B를 기준 모델로 구현을 마친다).
const OpenRouterDefaultModel = "qwen/qwen4-35b-a3b"

// openRouterModels는 승인 manifest로 보낼 수 있는 외부 모델이다. 회차마다 manifest의 모델 하나로만 보내고(launch·전송이 그
// 모델과 정확히 대조), 목록은 어느 모델을 승인할 수 있는지만 정한다. DeepSeek V4.1 Flash는 구현 버그와 모델 탓을 가를 때
// 같은 대상을 다시 돌리는 비교 모델이다(사용자 2026-12-07). 3.6은 2026-11-14부터 12-07까지의 기본 모델이라 남긴다.
var openRouterModels = []string{OpenRouterDefaultModel, "deepseek/deepseek-v4.1-flash-1017", "qwen/qwen3.6-35b-a3b"}

// openRouterRecordOnlyModels는 기록을 읽을 때만 나오는 모델이다(2026-11-14 전에 만든 작업·설치·진단 기록). 그 모델로는 보내지 못한다.
var openRouterRecordOnlyModels = []string{"qwen/qwen3.5-35b-a3b"}

// openRouterContext는 호출 하나의 입력 예약(max_input_tokens_per_call)이다. 모델 문맥 창과 따로 둔다: 허용 모델 셋 다 문맥이
// 이보다 크거나 같고(Qwen4·DeepSeek 1048576, 3.6 262144, OpenRouter 목록 2026-12-07), 값을 키우면 호출당 비용 예약과 하네스
// 압축 시점이 바뀐다.
const openRouterContext = 262144

// OpenRouterModels는 보낼 수 있는 모델 목록의 사본이다(첫 항목이 새 설치 기본값).
func OpenRouterModels() []string { return append([]string(nil), openRouterModels...) }

// OpenRouterModelAllowed는 그 모델로 보낼 수 있는지다.
func OpenRouterModelAllowed(model string) bool {
	for _, m := range openRouterModels {
		if model == m {
			return true
		}
	}
	return false
}

// OpenRouterRecordModel은 기록에서 읽을 수 있는 외부 모델인지다(보낼 수 있는 모델 + 기록 전용 모델).
func OpenRouterRecordModel(model string) bool {
	if OpenRouterModelAllowed(model) {
		return true
	}
	for _, m := range openRouterRecordOnlyModels {
		if model == m {
			return true
		}
	}
	return false
}

// OpenRouterRecordModels는 기록에서 읽을 수 있는 모델 전부다(진단 로그 어휘가 대조한다).
func OpenRouterRecordModels() []string {
	return append(OpenRouterModels(), openRouterRecordOnlyModels...)
}

var ErrOpenRouterPolicy = errors.New("llmpolicy: OpenRouter 정책 또는 예산이 유효하지 않습니다")

// ErrOpenRouterModelTimeout은 모델 호출이 다시 보내기를 다 쓰고 시간 상한(manifest timeout_seconds)에 끊겨 끝났다는 표시다.
// 모델 예산 감싸기가 마지막 시도가 시간 초과였을 때 호출 오류에 붙인다. 탐색·Worker·Planner 끝 사유는 이 표시로 시간 초과를
// 응답 오류·요청 한도 같은 다른 모델 오류(model_error)와 가른다(사용자 2026-12-03: 12/3 crAPI 탐색이 120초 시간 초과 4번으로
// 끝났는데 끝 사유가 model_error 하나였다).
var ErrOpenRouterModelTimeout = errors.New("model_call_timeout")

type openRouterManifest struct {
	Version              int       `json:"version"`
	ProfileID            int64     `json:"profile_id"`
	Format               string    `json:"format"`
	BaseURL              string    `json:"base_url"`
	Model                string    `json:"model"`
	ProviderSlug         string    `json:"provider_slug"`
	ExpectedProviderName string    `json:"expected_provider_name"`
	ApprovalID           string    `json:"approval_id"`
	ExpiresAt            time.Time `json:"expires_at"`
	StrictPrivacyAck     bool      `json:"strict_privacy_ack"`
	AccountSpendCapAck   bool      `json:"account_spend_cap_ack"`
	MaxRequests          int64     `json:"max_requests"`
	MaxInputTokens       int64     `json:"max_input_tokens"`
	MaxOutputTokens      int64     `json:"max_output_tokens"`
	MaxCostMicros        int64     `json:"max_cost_usd_micros"`
	MaxInputPerCall      int64     `json:"max_input_tokens_per_call"`
	MaxOutputPerCall     int64     `json:"max_output_tokens_per_call"`
	TimeoutSeconds       int       `json:"timeout_seconds"`
	MaxConcurrent        int64     `json:"max_concurrent"`
	InputPrice           int64     `json:"max_input_price_usd_micros_per_million"`
	OutputPrice          int64     `json:"max_output_price_usd_micros_per_million"`
	// v2 전용. 연속 일시 오류(429·5xx·연결 실패)가 이 수에 닿으면 정책을 막는다(P3 결정안 C06).
	// v1은 이 키가 없고 1로 본다(첫 일시 오류에 막는 이전 동작).
	MaxConsecutiveTransient int64 `json:"max_consecutive_transient_errors,omitempty"`
	// v3 전용. 매 요청에 넣는 샘플링 값(openrouter_sampling.go). v1·v2는 이 키가 없고 샘플링을 넣지 않는다(이전 동작).
	Sampling *OpenRouterSampling `json:"sampling,omitempty"`
	// v4 전용. 제공자 모드(openrouter_routing.go). v1~v3은 이 키가 없고 고정 모드다(이전 동작).
	ProviderRouting *openRouterProviderRouting `json:"provider_routing,omitempty"`
}

// openRouterManifestKeys는 판별 manifest 키 수다. v2는 연속 일시 오류 상한 하나, v3은 샘플링 하나, v4는 제공자 모드
// 하나가 더 있다.
var openRouterManifestKeys = map[int]int{1: 21, 2: 22, 3: 23, 4: 24}

// openRouterMaxConsecutiveTransient는 v2 상한의 형식 범위다. 실제 값은 설치자가 manifest에 고정한다.
const openRouterMaxConsecutiveTransient = 16

func (m openRouterManifest) transientLimit() int64 {
	if m.Version == 1 {
		return 1
	}
	return m.MaxConsecutiveTransient
}

// OpenRouterPolicy의 설정은 비공개이며 모든 클라이언트가 같은 예약 예산을 공유한다.
type OpenRouterPolicy struct {
	manifest openRouterManifest
	mu       sync.Mutex
	usage    OpenRouterUsage
	active   int64
	blocked  bool
	// 연속 일시 오류 수. 정상 응답 하나가 0으로 되돌린다.
	transient int64
	// transientLimited는 막힘의 원인이 연속 일시 오류 상한(C06)뿐이라는 뜻이다. 다른 원인으로 막히면 거짓으로 돌아간다.
	// 일시 오류(429·5xx·연결 실패)는 제공자가 처리하지 않은 호출이라 회계 자체를 의심할 이유가 아니다.
	transientLimited bool
	// 쉬었다 다시 해 보기(openrouter_cooldown.go). coolSince는 처음 쉬기 시작한 때, coolUntil은 지금 쉬는 시간이 끝나는 때다.
	// 둘 다 정상 응답 하나가 지운다. probeID는 쉬는 시간 뒤 시험 호출 자리를 쥔 호출의 번호다(0이면 빈 자리).
	coolSince, coolUntil time.Time
	probeID, probeSeq    uint64
	// ledger는 승인별 누적 예약 기록에 이번 예약을 더한다(P3 결정안 C07). 다른 프로세스·재시작의 예약까지 합쳐
	// 승인 총량을 넘으면 errOpenRouterApprovalExhausted를 돌려준다. 보호 파일 로더만 채운다.
	ledger    func(input, output, cost int64) error
	available func() error
	// settleLedger는 끝난 호출의 실제 사용량을 승인 장부에 남긴다(C07 보완: 누적 예약이 아니라 누적 사용량). 남기면
	// 그 호출의 예약과 실제의 차이를 다시 쓸 수 있다. 보호 파일 로더만 채운다.
	settleLedger func(reserved, actual [3]int64) error
	// callLog는 보낸 호출 하나의 기록을 승인 장부 옆 보호 파일에 더한다(openrouter_calls.go). 보호 파일 로더만 채운다.
	callLog func(OpenRouterCallRecord) error
	// callLogFailures는 호출 기록을 남기지 못한 수다.
	callLogFailures int64
	// refunded는 장부에 정산을 남긴 호출들의 예약 − 실제 합계다. 프로세스 안 검사는 예약 합계에서 이것을 뺀다.
	refunded [3]int64
	// priceFetch는 v4 점검이 단가를 다시 읽은 방법이다(ApplyRunPriceRequote). 404가 나면 같은 방법으로 원인을 한 번 더 본다.
	priceFetch OpenRouterEndpointsFetcher
}
type OpenRouterUsage struct {
	Requests             int64 `json:"requests"`
	Errors               int64 `json:"errors"`
	ReservedInputTokens  int64 `json:"reserved_input_tokens"`
	ReservedOutputTokens int64 `json:"reserved_output_tokens"`
	ReservedCostMicros   int64 `json:"reserved_cost_usd_micros"`
	InputTokens          int64 `json:"input_tokens"`
	// CacheReadInputTokens는 InputTokens 가운데 제공자가 캐시에서 읽었다고 보고한 입력이다. 승인 장부와 입력 토큰 상한은
	// 이것을 뺀 입력만 센다(2026-12-04, 캐시 읽기는 비용 상한이 실제 청구액으로 따로 막는다). 0이면 칸을 싣지 않는다.
	CacheReadInputTokens int64  `json:"cache_read_input_tokens,omitempty"`
	OutputTokens         int64  `json:"output_tokens"`
	CostMicros           int64  `json:"cost_usd_micros"`
	LatencyMillis        int64  `json:"latency_ms"`
	ApprovalRef          string `json:"approval_ref"`
	Model                string `json:"model"`
	Provider             string `json:"provider_slug"`
	ReturnedProvider     string `json:"returned_provider"`
	// RunLedger는 이 점검이 시작 때 새로 만든 점검 장부 파일 이름이다(v4 제품 URL 진단, 승인·회차 참조의 해시라 비밀이
	// 아님). 회차 기록에 남아 그 점검이 어느 장부로 셌는지 보인다. 승인 누적 장부(v1~v3·CLI)는 비운다.
	RunLedger string `json:"run_ledger,omitempty"`
	// ReturnedProviders는 자동 넘김 모드에서 응답을 준 제공자 tag별 정상 응답 수다. 고정 모드는 비우고 칸도 쓰지 않는다
	// (이전 기록과 같은 바이트).
	ReturnedProviders OpenRouterProviderCounts `json:"returned_providers,omitzero"`
	Blocked           bool                     `json:"blocked"`
	TransientLimited  bool                     `json:"transient_limited,omitempty"`
	// Sampling은 실제로 보낸 요청 본문에 들어간 샘플링 값이다(manifest v3, 보낸 바이트에서 다시 읽음). 평가 러너가 원본
	// 게이트웨이의 적용값과 대조한다. v1·v2 승인과 아직 보내지 않은 정책은 비어 있다.
	Sampling *OpenRouterSampling `json:"sampling,omitempty"`
	// SamplingOverwrites는 manifest 샘플링이 엔진(호출자)이 보낸 샘플링 칸(temperature)을 덮어쓴 요청 수다. 실제로 보낸
	// 요청만 센다. 평가 게이트웨이(B)는 같은 칸을 거부하고 제품(O)은 덮어쓰므로, 두 쪽이 같은 조건이라는 말은 엔진이 그
	// 칸을 보내지 않을 때만 맞다. 그 전제가 깨졌는지 회차마다 드러나게 한다(탐색 분리 배치 결정안 4-4, 2026-11-16 사용자
	// 결정). manifest v3에서만 0부터 세고, 덮어쓰기가 없는 v1·v2 승인에서는 null(해당 없음)이다.
	SamplingOverwrites *int64 `json:"sampling_overwrites"`
	FailureReason      string `json:"failure_reason,omitempty"`
	// PriceCaps는 v4 점검이 시작 때 다시 정한 단가 상한과 그 근거다(openrouter_price_requote.go). v1~v3과 재조회 전에는
	// 비어 있고 칸도 쓰지 않는다(이전 기록과 같은 바이트).
	PriceCaps *OpenRouterRunPriceCaps `json:"price_caps,omitempty"`
}

func (p *OpenRouterPolicy) Target() ProfileTarget {
	if p == nil {
		return ProfileTarget{}
	}
	m := p.manifest
	return ProfileTarget{ID: m.ProfileID, Format: m.Format, Model: m.Model, BaseURL: m.BaseURL}
}

// Model은 이 승인 manifest가 고정한 모델이다(요청·응답 대조에 쓴다).
func (p *OpenRouterPolicy) Model() string {
	if p == nil {
		return ""
	}
	return p.manifest.Model
}
func (p *OpenRouterPolicy) Resolve(t ProfileTarget) (*OpenRouterPolicy, error) {
	if p == nil || t != p.Target() || !time.Now().Before(p.manifest.ExpiresAt) {
		return nil, ErrOpenRouterPolicy
	}
	return p, nil
}
func (p *OpenRouterPolicy) Snapshot() OpenRouterUsage {
	if p == nil {
		return OpenRouterUsage{Blocked: true}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	u := p.usage
	if u.SamplingOverwrites != nil {
		// 정책 안의 계수와 포인터를 공유하지 않게 값 사본을 돌려준다.
		count := *u.SamplingOverwrites
		u.SamplingOverwrites = &count
	}
	if u.PriceCaps != nil {
		caps := *u.PriceCaps
		caps.Providers = append([]OpenRouterProviderPrice(nil), caps.Providers...)
		u.PriceCaps = &caps
	}
	u.Blocked = p.blocked
	u.TransientLimited = p.blocked && p.transientLimited
	return u
}
func (*OpenRouterPolicy) String() string     { return "llmpolicy.OpenRouterPolicy{[REDACTED]}" }
func (p *OpenRouterPolicy) GoString() string { return p.String() }

var openRouterSlug = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._/-]{0,127}$`)

// ParseOpenRouterManifest는 구문 검증 전용이다. 실제 전송에는 보호 파일 로더가 필요하다.
func ParseOpenRouterManifest(data []byte) (*OpenRouterPolicy, error) {
	return parseOpenRouterManifestAt(data, time.Now())
}
func parseOpenRouterManifestAt(data []byte, now time.Time) (*OpenRouterPolicy, error) {
	if len(data) == 0 || len(data) > MaxProfileManifestBytes || !validManifestEncoding(data) {
		return nil, ErrOpenRouterPolicy
	}
	d := json.NewDecoder(bytes.NewReader(data))
	// 중복 키와 대소문자 별칭도 거부한다.
	var raw = map[string]json.RawMessage{}
	if !manifestObjectRange(d, openRouterManifestKeys[1], openRouterManifestKeys[4], func(k string) bool {
		var v json.RawMessage
		if d.Decode(&v) != nil {
			return false
		}
		raw[k] = v
		return true
	}) {
		return nil, ErrOpenRouterPolicy
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, ErrOpenRouterPolicy
	}
	normalized, _ := json.Marshal(raw)
	dec := json.NewDecoder(bytes.NewReader(normalized))
	dec.DisallowUnknownFields()
	var m openRouterManifest
	if dec.Decode(&m) != nil {
		return nil, ErrOpenRouterPolicy
	}
	canonical, _ := json.Marshal(m)
	var names map[string]json.RawMessage
	_ = json.Unmarshal(canonical, &names)
	for k := range raw {
		if _, ok := names[k]; !ok {
			return nil, ErrOpenRouterPolicy
		}
	}
	if keys, known := openRouterManifestKeys[m.Version]; !known || len(raw) != keys ||
		m.Version == 1 && m.MaxConsecutiveTransient != 0 ||
		m.Version >= 2 && (m.MaxConsecutiveTransient < 1 || m.MaxConsecutiveTransient > openRouterMaxConsecutiveTransient) ||
		(m.Version >= 3) != (m.Sampling != nil) || (m.Version == 4) != (m.ProviderRouting != nil) {
		return nil, ErrOpenRouterPolicy
	}
	if m.Sampling != nil {
		// 구조체 디코딩은 안쪽 중복 키·정수 칸 소수 표기를 다 잡지 못하므로 원문을 따로 엄격하게 읽어 같은지 본다.
		if s, ok := parseOpenRouterSampling(raw["sampling"]); !ok || s != *m.Sampling {
			return nil, ErrOpenRouterPolicy
		}
	}
	if m.ProviderRouting != nil {
		// 구조체 디코딩은 안쪽 중복 키·모르는 칸을 다 잡지 못하므로 원문을 따로 엄격하게 읽어 그 결과를 쓴다. 자동 넘김
		// 목록의 첫 항목은 provider_slug·expected_provider_name과 같아야 한다(승인 endpoint가 두 곳에서 어긋나지 않게).
		routing, ok := parseOpenRouterProviderRouting(raw["provider_routing"])
		if !ok || routing.Mode == OpenRouterProviderFallback &&
			routing.Providers[0] != (openRouterProviderPair{Slug: m.ProviderSlug, Name: m.ExpectedProviderName}) {
			return nil, ErrOpenRouterPolicy
		}
		m.ProviderRouting = &routing
	}
	if m.ProfileID <= 0 || m.Format != "openai" || m.BaseURL != OpenRouterBaseURL || !OpenRouterModelAllowed(m.Model) ||
		!validProfileValue(m.ExpectedProviderName, 128) || !openRouterSlug.MatchString(m.ProviderSlug) || !openRouterSlug.MatchString(m.ApprovalID) || !m.StrictPrivacyAck || !m.AccountSpendCapAck ||
		!now.Before(m.ExpiresAt) || m.MaxRequests <= 0 || m.MaxInputTokens <= 0 || m.MaxOutputTokens <= 0 || m.MaxCostMicros <= 0 ||
		m.MaxInputPerCall != openRouterContext || m.MaxOutputPerCall <= 0 || m.MaxOutputPerCall > openRouterContext ||
		m.TimeoutSeconds < 1 || m.TimeoutSeconds > 300 || m.MaxConcurrent < 1 || m.MaxConcurrent > 16 ||
		m.InputPrice <= 0 || m.OutputPrice <= 0 || m.InputPrice > 1000000000 || m.OutputPrice > 1000000000 ||
		m.MaxRequests > math.MaxInt32 || m.MaxInputTokens > 1<<53 || m.MaxOutputTokens > 1<<53 || m.MaxCostMicros > 1<<53 {
		return nil, ErrOpenRouterPolicy
	}
	usage := OpenRouterUsage{Provider: m.ProviderSlug, Model: m.Model, ApprovalRef: fmt.Sprintf("%x", sha256.Sum256([]byte(m.ApprovalID)))}
	if m.Sampling != nil {
		usage.SamplingOverwrites = new(int64)
	}
	return &OpenRouterPolicy{manifest: m, usage: usage}, nil
}

// reserve는 호출 하나를 입력 상한 전체로 예약한다(요청 본문 없이 예산만 보는 시험용).
func (p *OpenRouterPolicy) reserve(output int64) error {
	_, err := p.reserveDiagnostic(p.manifest.MaxInputPerCall, output)
	return err
}

// 같은 잠금에서 얻은 거절 사유만 관측해 동시 호출의 집계를 섞지 않는다. input은 이 호출의 입력 예약이다
// (openRouterReservedInput).
func (p *OpenRouterPolicy) reserveDiagnostic(input, output int64) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	m := p.manifest
	cost := openRouterCallCost(m, input, output)
	reason := ""
	// 쉬는 총 시간이 지났으면 이 호출을 보내기 전에 잠근다(대기를 거치지 않은 호출도 같은 경계).
	p.expireCooldownLocked(time.Now())
	switch {
	case p.blocked:
		return "policy_denied", ErrOpenRouterPolicy
	case !p.coolUntil.IsZero() && p.probeID == 0:
		// 쉬는 중이고 시험 호출 자리를 받지 않은 호출이다. 보내지 않고 예약 없이 거절한다(잠그지 않는다).
		p.usage.FailureReason = "provider_cooldown"
		return "provider_cooldown", ErrOpenRouterPolicy
	case !time.Now().Before(m.ExpiresAt):
		reason = "expired"
	case output <= 0 || output > m.MaxOutputPerCall:
		reason = "output_limit"
	case input <= 0 || input > m.MaxInputPerCall:
		reason = "token_limit"
	case p.active >= m.MaxConcurrent:
		reason = "concurrency_limit"
	case p.usage.Requests >= m.MaxRequests:
		reason = "request_limit"
	case input > m.MaxInputTokens-(p.usage.ReservedInputTokens-p.refunded[0]) || output > m.MaxOutputTokens-(p.usage.ReservedOutputTokens-p.refunded[1]):
		reason = "token_limit"
	case cost > m.MaxCostMicros-(p.usage.ReservedCostMicros-p.refunded[2]):
		reason = "cost_limit"
	}
	if reason != "" {
		p.usage.FailureReason = reason
		return reason, ErrOpenRouterPolicy
	}
	// 승인 총량은 이 프로세스 밖의 예약까지 누적 기록으로 확인한다. 기록할 수 없거나 총량을 넘으면 막는다.
	if p.ledger == nil {
		p.blocked, p.transientLimited = true, false
		p.usage.FailureReason = "approval_unavailable"
		return "approval_unavailable", ErrOpenRouterPolicy
	}
	if err := p.ledger(input, output, cost); err != nil {
		p.blocked, p.transientLimited = true, false
		reason = "approval_unavailable"
		if errors.Is(err, errOpenRouterApprovalExhausted) {
			reason = "approval_consumed"
		}
		p.usage.FailureReason = reason
		return reason, ErrOpenRouterPolicy
	}
	p.active++
	p.usage.Requests++
	p.usage.ReservedInputTokens += input
	p.usage.ReservedOutputTokens += output
	p.usage.ReservedCostMicros += cost
	return "", nil
}

// settleLocked는 응답을 확인한 호출의 실제 사용량을 승인 장부에 남기고, 남겼을 때만 그 차이를 다시 쓸 수 있게 한다
// (P3 결정안 C07 "승인별 누적 사용량", C28 결정 2). 남기지 못하면 예약이 그대로 남는다(총량 보장은 안전한 쪽).
// p.mu를 잡은 채 부른다.
func (p *OpenRouterPolicy) settleLocked(reserved, actual [3]int64) {
	if p.settleLedger == nil {
		return
	}
	for i := range reserved {
		if actual[i] < 0 || actual[i] > reserved[i] {
			return
		}
	}
	if p.settleLedger(reserved, actual) != nil {
		return
	}
	for i := range reserved {
		p.refunded[i] += reserved[i] - actual[i]
	}
}

// ValidateCallLimits는 프로필 기본값이 승인된 요청 범위 안인지 검사한다.
func (p *OpenRouterPolicy) ValidateCallLimits(output, contextK int) error {
	if p == nil || output <= 0 || int64(output) > p.manifest.MaxOutputPerCall || contextK < 1 || contextK > 262 {
		return ErrOpenRouterPolicy
	}
	return nil
}

// OpenRouterLimits는 신뢰된 URL 예산 어댑터에 제공하는 비밀 없는 집계다.
// 어댑터는 transport 진입 전에 동일한 보수적 가격 상한을 예약한다.
type OpenRouterLimits struct {
	Requests, InputTokens, OutputTokens, CostMicros int64
	InputPerCall, OutputPerCall                     int64
	Provider                                        string
	ExpiresAt                                       time.Time
	// MaxConcurrent는 승인이 허용한 동시 호출 수다. 설치의 동시 모델 호출 설정은 이 값을 넘지 못한다(C32).
	MaxConcurrent int64
}

func (p *OpenRouterPolicy) Limits() OpenRouterLimits {
	if p == nil {
		return OpenRouterLimits{}
	}
	m := p.manifest
	return OpenRouterLimits{m.MaxRequests, m.MaxInputTokens, m.MaxOutputTokens, m.MaxCostMicros, m.MaxInputPerCall, m.MaxOutputPerCall, m.ProviderSlug, m.ExpiresAt, m.MaxConcurrent}
}

func (p *OpenRouterPolicy) Quote(output int64) (int64, error) {
	if p == nil || output < 1 || output > p.manifest.MaxOutputPerCall || !time.Now().Before(p.manifest.ExpiresAt) {
		return 0, ErrOpenRouterPolicy
	}
	m := p.manifest
	return openRouterReservedCost(m, output), nil
}

// QuoteInput은 입력 예약이 input인 호출 하나의 비용 상한이다. 입력 예약은 요청 크기의 상한이다(P3 결정안 C28 결정 1,
// openRouterReservedInput과 같은 뜻). 호출당 입력 상한 전체로 견적하면 실제 사용과 무관하게 비용 승인을 몇 호출 만에
// 다 쓴 것으로 센다(11/13 실제 모델 점검: $1 상한에서 호출당 견적이 실제 비용의 수십 배).
func (p *OpenRouterPolicy) QuoteInput(input, output int64) (int64, error) {
	if p == nil || input < 1 || input > p.manifest.MaxInputPerCall || output < 1 || output > p.manifest.MaxOutputPerCall || !time.Now().Before(p.manifest.ExpiresAt) {
		return 0, ErrOpenRouterPolicy
	}
	return openRouterCallCost(p.manifest, input, output), nil
}

// DescribeOpenRouterManifest는 만료 후 저장 보고서 조회에 필요한 설치 메타데이터만 검증한다.
// 호출 가능한 정책이나 자격 증명은 반환하지 않는다.
func DescribeOpenRouterManifest(data []byte, output int64) (ProfileTarget, OpenRouterLimits, int64, error) {
	p, err := parseOpenRouterManifestAt(data, time.Time{})
	if err != nil || output < 1 || output > p.manifest.MaxOutputPerCall {
		return ProfileTarget{}, OpenRouterLimits{}, 0, ErrOpenRouterPolicy
	}
	m := p.manifest
	quote := openRouterReservedCost(m, output)
	return p.Target(), p.Limits(), quote, nil
}

// errOpenRouterApprovalExhausted는 누적 예약이 승인 총량에 닿아 한 번 더 예약할 수 없다는 뜻이다.
var errOpenRouterApprovalExhausted = errors.New("llmpolicy: OpenRouter approval exhausted")

// openRouterLedgerTotals는 승인별 누적 예약 합계다.
type openRouterLedgerTotals struct{ Requests, Input, Output, Cost int64 }

// fits는 합계에 예약 하나를 더해도 승인 총량 안인지 본다.
func (m openRouterManifest) fits(t openRouterLedgerTotals, input, output, cost int64) bool {
	return t.Requests < m.MaxRequests && input <= m.MaxInputTokens-t.Input && output <= m.MaxOutputTokens-t.Output && cost <= m.MaxCostMicros-t.Cost
}

// CheckAvailable은 조회만 하며 이미 다 쓴 승인(누적 예약이 한 번 더 들어갈 자리가 없음)의 새 URL 회차 사용을 거부한다.
func (p *OpenRouterPolicy) CheckAvailable() error {
	if p == nil || p.available == nil || !time.Now().Before(p.manifest.ExpiresAt) {
		return ErrOpenRouterPolicy
	}
	return p.available()
}

// openRouterReservedCost는 입력 상한 전체로 계산한 호출 비용 상한이다. 요청 본문을 모르는 서버 쪽 견적(Quote)과
// 설치 검사가 쓴다. transport는 요청 크기로 줄인 openRouterCallCost를 쓰고, 그 값은 이 값보다 크지 않다.
func openRouterReservedCost(m openRouterManifest, output int64) int64 {
	return openRouterCallCost(m, m.MaxInputPerCall, output)
}

// 호출 예약·진단 관측·응답 비용 검증은 같은 보수적 올림식을 사용한다.
func openRouterCallCost(m openRouterManifest, input, output int64) int64 {
	return (input*m.InputPrice+999999)/1000000 + (output*m.OutputPrice+999999)/1000000
}

// openRouterFramingTokens는 직렬화한 요청 바이트 수에 더하는 chat template 여유다. 서버 쪽 첫 진단 모델 예산의
// 여유(firstDiagnosisFramingTokens)와 같은 값이다(P3 결정안 C28 결정 1).
const openRouterFramingTokens = 4096

// openRouterReservedInput은 호출 하나의 입력 예약이다. 토큰 하나는 1바이트 이상이라 전송할 JSON 바이트 수(+framing
// 여유)가 입력 토큰의 상한이다. 입력 상한(MaxInputPerCall)보다 크면 지금처럼 그 상한으로 예약한다. 보고된 입력이
// 이 예약을 넘으면 상한 가정이 깨진 것이라 응답 검사에서 막는다.
func openRouterReservedInput(m openRouterManifest, wireBytes int) int64 {
	if n := int64(wireBytes) + openRouterFramingTokens; n < m.MaxInputPerCall {
		return n
	}
	return m.MaxInputPerCall
}
