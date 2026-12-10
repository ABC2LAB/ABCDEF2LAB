// Package diagnosticlog는 감사 정본과 분리된 최소 진단 메타데이터를 기록한다.
package diagnosticlog

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const MaxBytes int64 = 16 << 20
const MaxEvents = 20000

// 해시 전 참조 길이를 제한해 원문 식별자가 메모리를 무제한 점유하지 않게 한다.
const maxReferenceBytes = 4096

var (
	ErrCreate = errors.New("diagnostic_log_create_failed")
	ErrWrite  = errors.New("diagnostic_log_write_failed")
	ErrLimit  = errors.New("diagnostic_log_limit")
	ErrEvent  = errors.New("diagnostic_log_event_invalid")
	ErrClosed = errors.New("diagnostic_log_closed")
)

// Event에는 요청·모델 원문을 담는 필드가 없다. 자유 텍스트는 모델 제공자의 요청 한도(429) 응답 본문에서 읽은 제공자
// 이름(ProviderName)과 원문 오류(ProviderError)뿐이다(사용자 결정 2026-11-26, 429 원인 분석). 둘 다 길이를 자르고 제어
// 문자를 빼며, 전송이 이 호출의 API 키를 가린 뒤에만 싣는다.
// 식별자는 실제 호출자가 제공하며 외부 참조는 기록 직전에 해시한다.
type Event struct {
	CountKnown           bool      `json:"count_known,omitempty"`
	AttemptRef           string    `json:"attempt_ref,omitempty"`
	CandidateID          int64     `json:"candidate_id,omitempty"`
	Version              int       `json:"version"`
	Timestamp            time.Time `json:"timestamp"`
	Sequence             uint64    `json:"sequence"`
	Level                string    `json:"level"`
	Component            string    `json:"component"`
	Event                string    `json:"event"`
	TaskID               int64     `json:"task_id,omitempty"`
	RunRef               string    `json:"run_ref,omitempty"`
	IntentID             int64     `json:"intent_id,omitempty"`
	CallRef              string    `json:"call_ref,omitempty"`
	AccountLabel         string    `json:"account_label,omitempty"`
	Stage                string    `json:"stage,omitempty"`
	Status               string    `json:"status,omitempty"`
	ReasonCode           string    `json:"reason_code,omitempty"`
	Tool                 string    `json:"tool,omitempty"`
	Role                 string    `json:"role,omitempty"`
	Model                string    `json:"model,omitempty"`
	ProviderRef          string    `json:"provider_ref,omitempty"`
	ModelRef             string    `json:"model_ref,omitempty"`
	ReservedInputTokens  int64     `json:"reserved_input_tokens,omitempty"`
	ReservedOutputTokens int64     `json:"reserved_output_tokens,omitempty"`
	ReservedCostMicros   int64     `json:"reserved_cost_micros,omitempty"`
	CostMicros           int64     `json:"cost_micros,omitempty"`
	AuditComplete        *bool     `json:"audit_complete,omitempty"`
	ExecutionClosed      *bool     `json:"execution_closed,omitempty"`
	ResultStored         *bool     `json:"result_stored,omitempty"`
	ObservationComplete  *bool     `json:"observation_complete,omitempty"`
	TargetRequests       int       `json:"target_requests,omitempty"`
	Approved             int       `json:"approved,omitempty"`
	Denied               int       `json:"denied,omitempty"`
	Blocked              int       `json:"blocked,omitempty"`
	Candidates           int       `json:"candidates,omitempty"`
	Provider             string    `json:"provider,omitempty"`
	DurationMS           int64     `json:"duration_ms,omitempty"`
	Count                int       `json:"count,omitempty"`
	HTTPStatus           int       `json:"http_status,omitempty"`
	RetryAfterMS         int64     `json:"retry_after_ms,omitempty"`
	ProviderName         string    `json:"provider_name,omitempty"`
	ProviderError        string    `json:"provider_error,omitempty"`
	InputTokens          int64     `json:"input_tokens,omitempty"`
	// CacheReadInputTokens는 InputTokens 가운데 제공자가 캐시에서 읽었다고 보고한 입력이고, UncachedInputTokens는 나머지다
	// (InputTokens = 둘의 합). 회차 입력 토큰 상한은 캐시 아닌 입력만 센다(2026-12-04). 둘 다 0이면 칸을 싣지 않는다.
	CacheReadInputTokens int64   `json:"cache_read_input_tokens,omitempty"`
	UncachedInputTokens  int64   `json:"uncached_input_tokens,omitempty"`
	OutputTokens         int64   `json:"output_tokens,omitempty"`
	ReservedTokens       int64   `json:"reserved_tokens,omitempty"`
	ReservedCostUSD      float64 `json:"reserved_cost_usd,omitempty"`
	ReportedCostUSD      float64 `json:"reported_cost_usd,omitempty"`
	CostUncertain        bool    `json:"cost_uncertain,omitempty"`
	Complete             *bool   `json:"complete,omitempty"`
	// ProtectedKind는 모델 입력 보내기 전 검사가 걸었거나 시작 전에 거부한 보호 값의 종류다(값 · 값 일부 · 해시는 남기지 않는다).
	ProtectedKind string `json:"protected_kind,omitempty"`
	// RequestSplit은 회차 대상 요청 수를 탐색·진단·확정이 나눈 상한과 쓴 수다(cli run_summary).
	RequestSplit *RequestSplit `json:"request_split,omitempty"`
	// ResponseShape는 받았지만 버린 모델 응답의 모양이다(openrouter model_response_rejected, transport가 response_invalid로
	// 버린 model_request_finished). 응답 원문은 남기지 않는다.
	ResponseShape *ResponseShape `json:"response_shape,omitempty"`
	// ResponseCheck는 transport가 HTTP 200 응답을 버린 검사 이름이다(reason_code response_invalid·accounting_unknown의 세부).
	ResponseCheck string `json:"response_check,omitempty"`
	// FinishReason은 제공자가 돌려준 finish_reason을 고정 어휘로 줄인 값이다(없으면 none, 어휘 밖이면 other).
	FinishReason string `json:"finish_reason,omitempty"`
	// GoalClass는 프로그램이 닫은 목표의 유형이다(goal_closed: server 계정 부족 idor·access_control, agent 시험 범위 반복 거절 other·session_config).
	GoalClass string `json:"goal_class,omitempty"`
	// Goals는 회차 목표의 결론별 수다(supervisor run_summary). 목표를 못 읽었으면 싣지 않는다.
	Goals *GoalSummary `json:"goals,omitempty"`
	// LoginMethodFrom은 account_auth_checked가 형제 검증 방법을 빌린 로그인일 때 그 방법을 verified로 세운 계정 라벨이다
	// (계약 model-login-attempts §6-2). 다른 이벤트에는 없다.
	LoginMethodFrom string `json:"login_method_from,omitempty"`
}

// GoalSummary는 회차 목표를 결론별로 센 것이다. 달성(met)은 계획자(모델) 판단이고, 미결(unresolved)은 프로그램이 이룰 수
// 없다고 닫은 목표(abandoned)다. 미결은 '취약점 없음'이 아니다. UnresolvedGoals는 미결 목표마다 유형과 사유다.
type GoalSummary struct {
	Total           int              `json:"total"`
	Met             int              `json:"met"`
	Unresolved      int              `json:"unresolved"`
	Open            int              `json:"open"`
	UnresolvedGoals []UnresolvedGoal `json:"unresolved_goals,omitempty"`
}

// UnresolvedGoal은 미결 목표 하나의 유형(idor·access_control·other)과 사유(사유 어휘, 모르면 unknown)다.
type UnresolvedGoal struct {
	Class  string `json:"class"`
	Reason string `json:"reason"`
}

// MaxGoalSummaryGoals는 목표 요약에 싣는 미결 목표 수 상한이다(넘는 목표는 unresolved로만 센다).
const MaxGoalSummaryGoals = 16

func validGoalSummary(g *GoalSummary) bool {
	if g == nil {
		return true
	}
	if g.Met < 0 || g.Unresolved < 0 || g.Open < 0 || g.Total != g.Met+g.Unresolved+g.Open || len(g.UnresolvedGoals) > g.Unresolved || len(g.UnresolvedGoals) > MaxGoalSummaryGoals {
		return false
	}
	for _, u := range g.UnresolvedGoals {
		if !allowed(goalClasses, u.Class, false) || !allowed(reasons, u.Reason, false) {
			return false
		}
	}
	return true
}

// ResponseShape는 받았지만 버린 모델 응답의 모양이다. 글·추론은 있는지만, 도구 호출은 이름(요청에 등록된 이름만, 아니면
// unregistered)과 인수 오류의 종류·스키마 칸 이름(스키마에서 온 이름만)만 남긴다. 글·추론·인수 값은 남기지 않는다.
type ResponseShape struct {
	Text      bool            `json:"text"`
	Thinking  bool            `json:"thinking"`
	ToolCalls int             `json:"tool_calls"`
	Tools     []ToolCallShape `json:"tools,omitempty"`
}

// ToolCallShape는 버린 응답의 도구 호출 하나다. ArgsError는 not_json·not_object·missing_required·wrong_type, ArgsField는
// 그 오류가 난 스키마 칸(최상위면 input)이다.
type ToolCallShape struct {
	Name      string `json:"name"`
	IDInvalid bool   `json:"id_invalid,omitempty"`
	ArgsError string `json:"args_error,omitempty"`
	ArgsField string `json:"args_field,omitempty"`
}

// MaxResponseShapeTools는 응답 모양에 남기는 도구 호출 수 상한이다(넘는 호출은 tool_calls로만 센다).
const MaxResponseShapeTools = 16

// UnregisteredToolName은 요청에 등록되지 않은 도구 이름 대신 남기는 값이다(모델이 고른 이름은 남기지 않는다).
const UnregisteredToolName = "unregistered"

var shapeName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
var shapeField = regexp.MustCompile(`^[A-Za-z0-9_.\[\]-]{1,128}$`)

func validResponseShape(s *ResponseShape) bool {
	if s == nil {
		return true
	}
	if s.ToolCalls < 0 || len(s.Tools) > MaxResponseShapeTools || len(s.Tools) > s.ToolCalls {
		return false
	}
	for _, t := range s.Tools {
		if !shapeName.MatchString(t.Name) || !allowed(argsErrors, t.ArgsError, true) || t.ArgsField != "" && (t.ArgsError == "" || !shapeField.MatchString(t.ArgsField)) {
			return false
		}
	}
	return true
}

// RequestSplit은 회차 대상 요청 수 N(run_requests)을 탐색·진단·확정이 나눈 상한과 실제로 쓴 수다. 확정 몫(confirmation_cap)을
// 먼저 떼고, 탐색 상한(exploration_cap)은 나머지의 설치 비율이다. 진단은 N에서 탐색이 쓴 수를 뺀 나머지를 받고 그 안에서 확정
// 몫은 쓰지 못한다(2026-12-01 사용자 결정). 모르는 칸은 비운다(0으로 바꾸지 않는다). 진단 수는 모델·로그인 요청이다.
type RequestSplit struct {
	RunRequests          uint64  `json:"run_requests"`
	ConfirmationCap      uint64  `json:"confirmation_cap"`
	ExplorationCap       *uint64 `json:"exploration_cap,omitempty"`
	ExplorationRequests  *uint64 `json:"exploration_requests,omitempty"`
	DiagnosisRequests    *uint64 `json:"diagnosis_requests,omitempty"`
	ConfirmationRequests *uint64 `json:"confirmation_requests,omitempty"`
}

type writer interface {
	io.Writer
	Sync() error
	Close() error
	Truncate(int64) error
}
type Logger struct {
	failed     chan struct{}
	incomplete bool
	// dropped는 기록 장애 때문에 남지 못한 기록 수다(장애를 낸 기록 포함). 경고에 누락 건수로 남긴다(P3 결정안 C10).
	dropped uint64
	mu      sync.Mutex
	writer  writer
	path    string
	task    int64
	run     string
	size    int64
	count   uint64
	err     error
	closed  bool
	check   func() error
	release func() error
}

func (*Logger) String() string   { return "diagnosticlog.Logger[protected]" }
func (*Logger) GoString() string { return "diagnosticlog.Logger[protected]" }

type contextKey struct{}

func With(ctx context.Context, l *Logger) context.Context {
	return context.WithValue(ctx, contextKey{}, l)
}
func From(ctx context.Context) *Logger {
	if ctx == nil {
		return nil
	}
	l, _ := ctx.Value(contextKey{}).(*Logger)
	return l
}
func Emit(ctx context.Context, e Event) error {
	if l := From(ctx); l != nil {
		return l.Record(e)
	}
	return nil
}
func (l *Logger) BindTask(id int64) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.err != nil {
		return l.err
	}
	if l.closed {
		return ErrClosed
	}
	if id <= 0 || l.task != 0 && l.task != id {
		return l.failLocked(ErrEvent)
	}
	l.task = id
	return nil
}
func (l *Logger) BindRun(ref string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.err != nil {
		return l.err
	}
	if l.closed {
		return ErrClosed
	}
	if ref == "" || len(ref) > maxReferenceBytes || l.run != "" && l.run != ref {
		return l.failLocked(ErrEvent)
	}
	l.run = ref
	return nil
}
func (l *Logger) Path() string     { l.mu.Lock(); defer l.mu.Unlock(); return l.path }
func (l *Logger) Incomplete() bool { l.mu.Lock(); defer l.mu.Unlock(); return l.incomplete }
func (l *Logger) Dropped() uint64  { l.mu.Lock(); defer l.mu.Unlock(); return l.dropped }
func (l *Logger) Err() error       { l.mu.Lock(); defer l.mu.Unlock(); return l.err }

// Failed는 최초의 기록 장애에서 한 번 닫힌다. 호출자 작업을 잠금 안에서 실행하지 않는다.
func (l *Logger) Failed() <-chan struct{} {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failed == nil {
		l.failed = make(chan struct{})
		if l.err != nil {
			close(l.failed)
		}
	}
	return l.failed
}

// 호출자는 mu를 보유해야 한다. 원래 오류가 후속 오류로 바뀌지 않는다.
func (l *Logger) failLocked(err error) error {
	if l.err == nil {
		l.err = err
		if l.failed != nil {
			close(l.failed)
		}
	}
	return l.err
}
func digest(s string) string {
	if s == "" {
		return ""
	}
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}
func (l *Logger) Record(e Event) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.err != nil {
		l.dropped++
		return l.err
	}
	if l.closed {
		return ErrClosed
	}
	// 이 기록을 남기지 못하고 장애로 바뀌는 경로다. 남지 못한 기록으로 센다.
	fail := func(err error) error { l.dropped++; return l.failLocked(err) }
	if !valid(e) {
		return fail(ErrEvent)
	}
	if e.Status == "incomplete" || e.ObservationComplete != nil && !*e.ObservationComplete {
		l.incomplete = true
	}
	if l.task != 0 {
		if e.TaskID != 0 && e.TaskID != l.task {
			return fail(ErrEvent)
		}
		e.TaskID = l.task
	}
	if l.run != "" && e.RunRef != "" && l.run != e.RunRef {
		return fail(ErrEvent)
	}
	if e.RunRef == "" {
		e.RunRef = l.run
	}
	e.RunRef = digest(e.RunRef)
	e.CallRef = digest(e.CallRef)
	e.AttemptRef = digest(e.AttemptRef)
	e.ModelRef = digest(e.ModelRef)
	e.ProviderRef = digest(e.ProviderRef)
	e.Version = 1
	e.Timestamp = time.Now().UTC()
	e.Sequence = l.count + 1
	if e.Level == "" {
		e.Level = "INFO"
	}
	body, err := json.Marshal(e)
	if err != nil {
		return fail(ErrEvent)
	}
	body = append(body, '\n')
	if l.count >= MaxEvents || l.size+int64(len(body)) > MaxBytes {
		return fail(ErrLimit)
	}
	if l.check != nil && l.check() != nil {
		return fail(ErrWrite)
	}
	n, err := l.writer.Write(body)
	if err != nil || n != len(body) {
		// 단일 소유 파일의 불완전한 마지막 행만 되돌린다. 기존 기록은 삭제하지 않는다.
		_ = l.writer.Truncate(l.size)
		_ = l.writer.Sync()
		return fail(ErrWrite)
	}
	l.size += int64(n)
	l.count++
	if l.writer.Sync() != nil {
		return fail(ErrWrite)
	}
	return nil
}
func (l *Logger) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return l.err
	}
	l.closed = true
	if l.check != nil && l.check() != nil && l.err == nil {
		l.failLocked(ErrWrite)
	}
	if l.writer.Sync() != nil && l.err == nil {
		l.failLocked(ErrWrite)
	}
	if l.writer.Close() != nil && l.err == nil {
		l.failLocked(ErrWrite)
	}
	if l.release != nil && l.release() != nil && l.err == nil {
		l.failLocked(ErrWrite)
	}
	return l.err
}
func valid(e Event) bool {
	return allowed(responseChecks, e.ResponseCheck, true) && allowed(finishReasons, e.FinishReason, true) && allowed(components, e.Component, false) && allowed(events, e.Event, false) && allowed(stages, e.Stage, true) && allowed(statuses, e.Status, true) && allowed(reasons, e.ReasonCode, true) && allowed(tools, e.Tool, true) && allowed(roles, e.Role, true) && allowed(models, e.Model, true) && allowed(providers, e.Provider, true) && allowed(protectedKinds, e.ProtectedKind, true) && allowed(levels, e.Level, true) && e.CandidateID >= 0 && len(e.AttemptRef) <= maxReferenceBytes && validAccountLabel(e.AccountLabel) && (e.AccountLabel == "") == (e.Event != "account_auth_checked") &&
		validAccountLabel(e.LoginMethodFrom) && (e.LoginMethodFrom == "" || e.Event == "account_auth_checked" && e.LoginMethodFrom != e.AccountLabel) && e.TaskID >= 0 && e.IntentID >= 0 && e.DurationMS >= 0 && e.Count >= 0 && e.HTTPStatus >= 0 && e.HTTPStatus <= 599 && e.RetryAfterMS >= 0 && ProviderNameText(e.ProviderName) == e.ProviderName && ProviderErrorText(e.ProviderError) == e.ProviderError && e.InputTokens >= 0 && e.OutputTokens >= 0 && e.CacheReadInputTokens >= 0 && e.UncachedInputTokens >= 0 &&
		(e.CacheReadInputTokens == 0 && e.UncachedInputTokens == 0 || e.CacheReadInputTokens+e.UncachedInputTokens == e.InputTokens) && e.ReservedTokens >= 0 && finite(e.ReservedCostUSD) && finite(e.ReportedCostUSD) && e.TargetRequests >= 0 && e.Approved >= 0 && e.Denied >= 0 && e.Blocked >= 0 && e.Candidates >= 0 && e.ReservedInputTokens >= 0 && e.ReservedOutputTokens >= 0 && e.ReservedCostMicros >= 0 && e.CostMicros >= 0 && len(e.ModelRef) <= maxReferenceBytes && len(e.ProviderRef) <= maxReferenceBytes && len(e.RunRef) <= maxReferenceBytes && len(e.CallRef) <= maxReferenceBytes && validResponseShape(e.ResponseShape) && allowed(goalClasses, e.GoalClass, true) && validGoalSummary(e.Goals)
}
func validAccountLabel(label string) bool                    { return label == "" || accountLabel.MatchString(label) }
func finite(n float64) bool                                  { return n >= 0 && !math.IsNaN(n) && !math.IsInf(n, 0) }
func allowed(set map[string]bool, s string, empty bool) bool { return empty && s == "" || set[s] }

type roleKey struct{}

func WithRole(ctx context.Context, role string) context.Context {
	if !roles[role] {
		role = "unknown"
	}
	return context.WithValue(ctx, roleKey{}, role)
}
func RoleFrom(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	role, _ := ctx.Value(roleKey{}).(string)
	return role
}

// 제공자 이름·원문 오류의 길이 상한(바이트)이다.
const (
	maxProviderNameBytes  = 64
	maxProviderErrorBytes = 512
)

// ProviderNameText는 제공자 이름을 기록 형식으로 다듬는다: 영문·숫자·공백과 ._/- 만 남기고 64바이트로 자른다.
func ProviderNameText(name string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(name) {
		if b.Len() >= maxProviderNameBytes {
			break
		}
		if r < 0x80 && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune(" ._/-", r)) {
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

// ProviderErrorText는 원문 오류를 기록 형식으로 다듬는다: 올바른 UTF-8만, 제어 문자는 공백으로, 512바이트 안에서 글자
// 단위로 자른다.
func ProviderErrorText(text string) string {
	var b strings.Builder
	for _, r := range strings.ToValidUTF8(text, "") {
		if unicode.IsControl(r) {
			r = ' '
		}
		if b.Len()+utf8.RuneLen(r) > maxProviderErrorBytes {
			break
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}
