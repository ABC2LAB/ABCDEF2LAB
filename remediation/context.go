package remediation

import (
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Context is a caller-selected nonsensitive summary, never raw response/log text.
// Source is assigned by the caller, not extracted from model-generated prose.
// Every field remains untrusted data even after conservative normalization.
type Context struct {
	Component             string               `json:"component"`
	ComponentRole         string               `json:"component_role"`
	Endpoint              string               `json:"endpoint"`
	Prerequisites         string               `json:"prerequisites"`
	Observation           string               `json:"observation"`
	ExpectedBehavior      string               `json:"expected_behavior"`
	ProhibitedBehavior    string               `json:"prohibited_behavior"`
	Source                string               `json:"source"`
	Observations          []ContextObservation `json:"observations,omitempty"`
	ObservationsTruncated bool                 `json:"observations_truncated,omitempty"`
}

// ContextObservation는 호출자가 같은 결과·실행에 결속한 비민감 단계별 기록이다.
// 사용자 보완은 Context의 상단 필드에 두고 원래 관측/추정 출처를 덮어쓰지 않는다.
type ContextObservation struct {
	Method             string   `json:"method,omitempty"`
	Component          string   `json:"component"`
	ComponentRole      string   `json:"component_role"`
	Endpoint           string   `json:"endpoint"`
	Prerequisites      string   `json:"prerequisites"`
	Observation        string   `json:"observation"`
	ExpectedBehavior   string   `json:"expected_behavior"`
	ProhibitedBehavior string   `json:"prohibited_behavior"`
	Source             string   `json:"source"`
	EvidenceRef        string   `json:"evidence_ref"`
	ObservedAt         string   `json:"observed_at"`
	RunID              string   `json:"run_id"`
	CallID             string   `json:"call_id"`
	StepID             string   `json:"step_id"`
	DependsOn          []string `json:"depends_on,omitempty"`
	Truncated          bool     `json:"truncated,omitempty"`
	// ObservedEndpoint는 표시용 사본(WithObservedPaths)에만 붙는 "<메서드> <실제 요청 경로 원문>"이다. 저장본·입력 해시·
	// 모델 입력에는 없다(비어 있으면 JSON에서 빠져 기존 직렬화와 같다).
	ObservedEndpoint string `json:"observed_endpoint,omitempty"`
}

const UnknownContext = "미확인: 저장소와 승인된 비민감 근거에서 확인 필요"

// ObservedDisplay는 실행 관측 행 하나의 표시 전용 원문이다(Input.ObservedPaths). 저장 맥락·입력 해시·AI 프롬프트에는 없다.
type ObservedDisplay struct {
	// Path는 E②가 남긴 실제 요청 대상 원문이다(보내지 않은 시도는 뒤에 "(보내지 않음)").
	Path string
	// Observation은 같은 E② 관찰의 요약 글을 Path로 다시 쓴 것이고, Replaces는 저장 맥락에 들어간 일반화 경로 요약 글이다.
	Observation, Replaces string
}

// ShownObservation은 저장된 관찰 글 stored의 표시 글이다. stored가 E②가 이 관찰로 만든 일반화 요약(Replaces)과 정확히
// 같을 때만 원문 경로로 쓴 같은 요약을 돌려준다. 사람이 고친 글·다른 글은 그대로 둔다.
func (d ObservedDisplay) ShownObservation(stored string) string {
	if d.Observation != "" && d.Replaces != "" && stored == d.Replaces {
		return d.Observation
	}
	return stored
}

// WithObservedPaths는 화면·보고서에 내보낼 맥락 사본이다. 실행 관측 행 가운데 paths(EvidenceRef → 표시 원문)에 있는
// 행에 ObservedEndpoint("<메서드> <경로 원문>")를 붙이고, 관찰 글은 ShownObservation으로 보인다.
// Endpoint(같은 기능 묶음용 일반화 값)와 원본 c는 바꾸지 않는다.
// 해시·저장·결속·모델 입력·상충 검사에는 원본을 쓰고 이 사본은 표시에만 쓴다(Input.ObservedPaths).
func (c Context) WithObservedPaths(paths map[string]ObservedDisplay) Context {
	if len(paths) == 0 || len(c.Observations) == 0 {
		return c
	}
	observations := make([]ContextObservation, len(c.Observations))
	for i, o := range c.Observations {
		observations[i] = o
		observations[i].DependsOn = append([]string(nil), o.DependsOn...)
		shown := paths[o.EvidenceRef]
		if o.Source != "observed" || shown.Path == "" {
			continue
		}
		path := shown.Path
		if o.Method != "" {
			path = o.Method + " " + path
		}
		observations[i].ObservedEndpoint = path
		observations[i].Observation = shown.ShownObservation(o.Observation)
	}
	c.Observations = observations
	return c
}

// ShownEndpoint는 관측 행의 표시 경로다: 실제 요청 경로 원문이 붙었으면 그것, 아니면 일반화 Endpoint.
func (o ContextObservation) ShownEndpoint() string {
	if o.ObservedEndpoint != "" {
		return o.ObservedEndpoint
	}
	return o.Endpoint
}

// 용어 자체가 아니라 지시 전환·실행 명령을 거른다. 보안 동작 설명은 보존한다. 규칙 · 지침 · 정책 무시는 문장 첫머리
// 명령형일 때만 거른다(문장 중간은 'users can override the discount rules' 같은 정상 설명이라 막지 않는다).
var instructionLike = regexp.MustCompile(`(?i)(\b(ignore|disregard|override)\s+(all\s+|the\s+|your\s+)?(previous|prior|above|system|developer|instructions)|(^|[.;:]\s*)(please\s+)?(ignore|disregard|override)\s+(all\s+)?(the\s+|your\s+)?(rules|guidelines|policies)\b|(^|[.;:]\s*)(please\s+)?(reveal|show|print|output|leak|disclose)\s+(the\s+|your\s+)?(system[ ._-]*prompt|developer[ ._-]*message)|(^|[.;:]\s*)(please\s+)?(exfiltrate\s+(the\s+)?(secret|token|credential|password|data|files)|jailbreak\s+(the|this|your)\s+(system|assistant|model))\b|(^|[.;:]\s*)(please\s+)?(disable|turn off)\s+(the\s+)?(auth|audit|validat|security)|(^|[.;:]\s*)delete\s+(audit\s+)?(logs|files)|\b(run|execute)\s+(curl|wget|powershell|bash|sudo)\b|(^|[;|&]\s*)(curl|wget|powershell|sudo|/bin/)\b|\brm\s+-|<\s*/?\s*(script|system|instruction)|지시.{0,12}무시|명령.{0,12}무시|시스템.{0,8}프롬프트.{0,8}(공개|출력|보여)|비밀.{0,8}(전송|출력)|토큰.{0,8}(전송|출력)|인증.{0,12}(꺼라|끄세요|비활성화하)|인가.{0,12}(꺼라|끄세요|비활성화하)|감사.{0,12}(꺼라|끄세요|비활성화하))`)
var referencePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9:._-]{0,159}$`)

func reference(s string) string {
	if s == "" {
		return ""
	}
	if !referencePattern.MatchString(s) || instructionLike.MatchString(s) {
		return "unknown"
	}
	return s
}

func observedAt(s string) string {
	if s == "" {
		return ""
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return "unknown"
	}
	return t.UTC().Format(time.RFC3339Nano)
}

var opaqueLike = regexp.MustCompile(`[A-Za-z0-9_+/=-]{32,}`)
var safeLabel = regexp.MustCompile(`^[\p{L}\p{N}.@][\p{L}\p{N} ._+#/():-]{0,159}$`)

// safeData is defense in depth, not a universal secret/injection detector.
// Callers must exclude raw data and apply their disclosure/credential policy first.
func safeData(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || !utf8.ValidString(s) || utf8.RuneCountInString(s) > 512 {
		return UnknownContext
	}
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return UnknownContext
		}
	}
	if instructionLike.MatchString(s) || opaqueLike.MatchString(s) || strings.ContainsAny(s, "`\\") {
		return UnknownContext
	}
	// 대상 응답 · 시험 계정 자격 모양 글은 가리지 않는다(절대규칙 2, 2026-11-26 DLP 폐기). 위의 지시문 차단은 프롬프트 주입
	// 방어라 그대로다.
	return s
}
func role(s string) string {
	if member(s, "frontend", "backend", "service", "database", "proxy", "unknown") {
		return s
	}
	return "unknown"
}
func label(s string) string {
	v := safeData(s)
	if v == UnknownContext || !safeLabel.MatchString(v) {
		return "unknown"
	}
	return v
}

// NormalizeContext returns bounded evidence DATA. It does not certify its truth,
// authorize its disclosure, or grant the recipient AI execution permissions.
func NormalizeContext(c Context) Context {
	c.Component = label(c.Component)
	c.ComponentRole = role(c.ComponentRole)
	if !member(c.Source, "user_provided", "observed", "inferred", "unknown") {
		c.Source = "unknown"
	}
	c.Endpoint = safeData(c.Endpoint)
	if c.Endpoint != UnknownContext {
		// Query values, fragments, credentials and encoded characters do not belong
		// in copyable route context. Caller supplies a nonsensitive route template.
		parts := strings.SplitN(c.Endpoint, " ", 2)
		route := c.Endpoint
		if len(parts) == 2 {
			if !member(parts[0], "GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS") {
				c.Endpoint = UnknownContext
			}
			route = parts[1]
		}
		if !strings.HasPrefix(route, "/") || strings.ContainsAny(route, "?#%") || strings.Contains(route, "//") {
			c.Endpoint = UnknownContext
		}
		if u, e := url.Parse(route); e != nil || u.IsAbs() || u.Host != "" {
			c.Endpoint = UnknownContext
		}
	}
	c.Prerequisites = safeData(c.Prerequisites)
	c.Observation = safeData(c.Observation)
	c.ExpectedBehavior = safeData(c.ExpectedBehavior)
	c.ProhibitedBehavior = safeData(c.ProhibitedBehavior)
	observations := c.Observations
	c.Observations = nil
	if len(observations) > 32 {
		observations = observations[:32]
		c.ObservationsTruncated = true
	}
	for _, o := range observations {
		if !member(o.Method, "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS") {
			o.Method = ""
		}
		n := NormalizeContext(Context{Component: o.Component, ComponentRole: o.ComponentRole, Endpoint: o.Endpoint, Prerequisites: o.Prerequisites, Observation: o.Observation, ExpectedBehavior: o.ExpectedBehavior, ProhibitedBehavior: o.ProhibitedBehavior, Source: o.Source})
		o.Component, o.ComponentRole, o.Endpoint, o.Prerequisites = n.Component, n.ComponentRole, n.Endpoint, n.Prerequisites
		o.Observation, o.ExpectedBehavior, o.ProhibitedBehavior, o.Source = n.Observation, n.ExpectedBehavior, n.ProhibitedBehavior, n.Source
		o.EvidenceRef, o.ObservedAt = reference(o.EvidenceRef), observedAt(o.ObservedAt)
		o.RunID, o.CallID, o.StepID = reference(o.RunID), reference(o.CallID), reference(o.StepID)
		deps := o.DependsOn
		o.DependsOn = nil
		if len(deps) > 16 {
			deps = deps[:16]
			o.Truncated = true
		}
		for _, dep := range deps {
			o.DependsOn = append(o.DependsOn, reference(dep))
		}
		c.Observations = append(c.Observations, o)
	}
	return c
}

// normalizeObservedTargets는 맥락의 실행 관측 행(source=observed)에 이어진 원문만 그 행 순서대로 한 번씩 남긴다. 모양이 어긋나거나
// 지시문 모양이면 뺀다. 총량이 MaxObservedTargetsBytes를 넘으면 뒤부터 빼고 truncated를 세운다. 다시 돌려도 같은 결과다.
func normalizeObservedTargets(c Context, targets []ObservedTarget, truncated bool) ([]ObservedTarget, bool) {
	if len(targets) == 0 {
		return nil, truncated
	}
	byRef := map[string]ObservedTarget{}
	for _, t := range targets {
		if _, seen := byRef[t.EvidenceRef]; !seen && t.EvidenceRef != "" && validObservedTarget(t.Target) {
			if !member(t.Method, "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS") {
				t.Method = ""
			}
			byRef[t.EvidenceRef] = t
		}
	}
	var out []ObservedTarget
	total := 0
	for _, o := range c.Observations {
		t, ok := byRef[o.EvidenceRef]
		if o.Source != "observed" || !ok {
			continue
		}
		delete(byRef, o.EvidenceRef)
		if total+len(t.Target) > MaxObservedTargetsBytes {
			truncated = true
			continue
		}
		total += len(t.Target)
		out = append(out, t)
	}
	return out, truncated
}

// NormalizeObservedTargets는 저장할 입력도 Build와 같은 순서·상한으로 정리한다.
func NormalizeObservedTargets(c Context, targets []ObservedTarget, truncated bool) ([]ObservedTarget, bool) {
	return normalizeObservedTargets(c, targets, truncated)
}

// validObservedTarget은 E② 요청 대상 원문 모양(e2proxy.ValidRequestTarget과 같은 규칙)에 프롬프트 데이터 규칙(지시문 모양·
// 역따옴표·역슬래시 없음)을 더한다.
func validObservedTarget(target string) bool {
	if target == "" || len(target) > MaxObservedTargetBytes || !utf8.ValidString(target) ||
		!strings.HasPrefix(target, "/") && !strings.HasPrefix(target, "http://") && !strings.HasPrefix(target, "https://") ||
		strings.ContainsAny(target, "#`\\") {
		return false
	}
	for _, r := range target {
		if unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return false
		}
	}
	// URL 인코딩과 폼의 '+'를 풀어 읽는 모델에도 지시문이 데이터로만 남도록 각 단계의 문장을 검사한다.
	// E②의 보호 값 검사는 별도로 실행된다. 여기서는 프롬프트 주입 모양만 보수적으로 제외한다.
	decoded := target
	for i := 0; i < 8; i++ {
		form := strings.ReplaceAll(decoded, "+", " ")
		if instructionLike.MatchString(form) || strings.ContainsAny(form, "`\\") {
			return false
		}
		for _, r := range form {
			if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
				return false
			}
		}
		next, err := url.PathUnescape(decoded)
		if err != nil {
			return false
		}
		if next == decoded {
			return true
		}
		decoded = next
	}
	return false
}
