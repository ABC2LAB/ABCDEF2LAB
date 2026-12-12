package e2proxy

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	pathpkg "path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/responseevidence"
)

// HTTPObservation은 실제 통제 경로의 제한된 비민감 projection이다. 본문·쿠키·계정 값은 없다.
// 응답 코드·제품 헤더의 관찰은 취약점 확정이나 실제 백엔드 구현의 증명이 아니다.
type HTTPObservation struct {
	Sequence   uint64 `json:"sequence"`
	AttemptRef string `json:"attempt_ref"`
	Method     string `json:"method"`
	Endpoint   string `json:"endpoint"`
	// ExactFunction is true only for an exact approved path and either no query
	// or an exact query pinned by the rule. Masked paths are never exact.
	ExactFunction    bool   `json:"exact_function,omitempty"`
	RuleRef          string `json:"rule_ref"`
	Decision         string `json:"decision"`
	Reason           Reason `json:"reason"`
	StatusCode       int    `json:"status_code,omitempty"`
	ResponseComplete bool   `json:"response_complete"`
	// ResponseTruncated는 본문 상한 때문에 앞부분만 도구에 준 응답이다(사유 withheld).
	ResponseTruncated bool      `json:"response_truncated,omitempty"`
	ForwardAttempted  bool      `json:"forward_attempted"`
	AuditComplete     bool      `json:"audit_complete"`
	ObservedAt        time.Time `json:"observed_at"`
	// RequestAuthContext records only the presence of target credential
	// header names. It never contains header values or cookie names.
	RequestAuthContext string `json:"request_auth_context,omitempty"`
	// RequestAccountRef is a non-secret revision of a protected test account.
	// Empty means the actual sent credential could not be bound to one account.
	RequestAccountRef string `json:"request_account_ref,omitempty"`
	// RequestPath is the bounded actual EscapedPath for this attempt, only when
	// neither encoded nor decoded form contains our protected values. It has no
	// query, host, headers or body. Empty covers older and withheld observations.
	RequestPath string `json:"request_path,omitempty"`
	// RequestComparePath는 보낸 시도의 실제 EscapedPath에서 질의만 뺀 비교용 경로다(이슈 #1214, 2026-12-09). RequestPath와 같은
	// 보호 값·길이 검사를 거치고, 질의가 없으면 RequestPath와 같다. 질의가 붙은 객체 요청도 후보 주장과 맞춰 회차 끝 근거를
	// 고를 수 있게 하려는 칸이라, 회차 끝 근거 고르기·기록에만 쓰고 모델 입력에는 싣지 않는다(ModelObservations가 비움).
	RequestComparePath string `json:"request_compare_path,omitempty"`
	// ResponseRedirectPath는 3xx 응답의 Location이 같은 origin의 절대 경로를 가리킬 때 그 경로만 담는다(질의·조각·호스트 없음,
	// path.Clean). 다른 origin·상대 경로·우리 보호 값이 든 경로·상한 초과면 비운다. 선택 후보 검증이 로그인 화면 경로로의
	// 리다이렉트를 가리는 데 쓴다(docs/contracts/selected-candidate-learned-login.md §9, 모델 로그인 계약 §4 막힘·열림).
	ResponseRedirectPath string `json:"response_redirect_path,omitempty"`
	// RequestPathDigest detects inconsistent path projections on later reads.
	RequestPathDigest string `json:"request_path_digest,omitempty"`
	// RequestTarget은 화면·보고서 표시 전용 요청 대상 원문이다: 실제 요청의 EscapedPath + ("?" + RawQuery). 승인 origin 밖으로
	// 가려다 막힌 시도는 scheme://host를 앞에 붙인다. 보낸 시도와 보내지 않은(거부·미지원) 시도 모두 남긴다. 경로·질의·호스트에
	// (인코딩을 푼 모양까지) 우리 제어 비밀·E③ 표식이 들었거나, MaxRequestTargetBytes를 넘거나, 표시할 수 없는 문자가 있으면
	// 비운다(ValidRequestTarget). 허용 판정·비교·결속·IDOR 대조에는 쓰지 않는다(그 키는 RequestPath와 digest들이다).
	// 관찰의 한 칸이라 워커 도구 결과·후보 근거에도 그대로 실린다. 대상 값은 가리지 않는다(절대규칙 2, 2026-11-26 DLP 폐기).
	RequestTarget string `json:"request_target,omitempty"`
	// 입력 유무만 남긴다. 값·본문은 저장하지 않는다. 응답 오류의 후속 시험 유형을 가르는 데 쓴다.
	RequestQueryPresent bool   `json:"request_query_present,omitempty"`
	RequestBodyPresent  bool   `json:"request_body_present,omitempty"`
	RequestQueryDigest  string `json:"request_query_digest,omitempty"`
	RequestHeaderDigest string `json:"request_header_digest,omitempty"`
	// RequestQueryKeys는 실제로 보낸 요청의 쿼리 키 이름이다(값·digest 없음, 오름차순·중복 없음). E③ 쿼리 ID 조회 종류의
	// 후보 연결 근거다(docs/contracts/e3-read-query-id-decision.md §3.4). 선언 키 모양(e3contract.ValidQueryKey)이 아니거나
	// 제어 비밀·표식이 든 이름은 싣지 않고, MaxRequestQueryKeys개까지만 싣는다.
	RequestQueryKeys []string `json:"request_query_keys,omitempty"`
	// ResponseMediaClass is a bounded content-type category, never a raw
	// target-controlled header value or response body.
	ResponseMediaClass string           `json:"response_media_class,omitempty"`
	Technologies       []HTTPTechnology `json:"technologies,omitempty"`
	// HTMLSecurity는 성공한 HTML 응답의 비밀 없는 헤더 속성만 담는다.
	HTMLSecurity string `json:"html_security,omitempty"`
	// LoginAttempt는 이 요청을 모델 로그인 시도로 판정했을 때 그 판정이다(docs/contracts/model-login-attempts.md §6-4).
	// 계정 라벨·결과·거부 사유·연속 실패 수만 싣고 아이디·비밀번호·세션 값은 싣지 않는다.
	LoginAttempt *LoginAttemptObservation `json:"login_attempt,omitempty"`
	// RequestURLDigest는 실제로 보낸 경로·질의(EscapedPath + "?" + RawQuery)의 SHA-256이다. 두 계정이 같은 객체 URL을 요청했는지
	// 맞춰 보는 데 쓴다(IDOR 목표 근거, 사용자 결정 2026-12-03). 우리 제어 비밀·E③ 표식이 든 URL이면 비운다.
	RequestURLDigest string `json:"request_url_digest,omitempty"`
	// URLValueAccountRefs는 이 요청 URL의 경로 조각·질의 값에 다른 시험 계정의 트래픽(그 계정의 요청 본문, 그 계정이 받은 응답
	// 본문)에서 먼저 나온 값이 들어 있을 때 그 계정 판이다(object_values.go). 값은 싣지 않는다.
	URLValueAccountRefs []string `json:"url_value_account_refs,omitempty"`
	// ResponseValueAccountRefs는 이 요청이 받은 응답 본문에 다른 시험 계정의 값이 통째로 나왔을 때 그 계정 판이다(응답 속 다른
	// 계정 값 신호, object_values.go). 그 계정의 값은 등록 로그인 아이디와 그 계정이 자기 요청 본문에 처음 쓴 값이다. 같은 요청에
	// 실은 값과 자격 없이 받은 값(공개)은 세지 않는다. 증명이 아니라 신호라 목표 증명·E③ 판정에 쓰지 않는다. 값은 싣지 않는다.
	ResponseValueAccountRefs []string `json:"response_value_account_refs,omitempty"`
}

// LoginAttemptObservation은 Worker에게 돌려주는 로그인 시도 판정이다(사용자 결정 2026-12-01).
type LoginAttemptObservation struct {
	Account             string `json:"account,omitempty"`
	Outcome             string `json:"outcome"`
	Refusal             string `json:"refusal,omitempty"`
	ConsecutiveFailures int    `json:"consecutive_failures,omitempty"`
}
type HTTPTechnology struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Header  string `json:"header"`
}

// MaxRequestTargetBytes는 RequestTarget의 상한이다. 작업대 요청 목록이 경로 원문을 싣는 상한(server.ObservedPathMaxBytes)과
// 같은 2048바이트로 맞춘다. 넘는 시도는 표시가 일반화 경로로 남는다.
const MaxRequestTargetBytes = 2048

// ValidRequestTarget은 RequestTarget의 모양 검사다. 기록할 때와 읽을 때 같은 규칙을 쓴다. "/"로 시작하는 origin-form이나
// http(s) 절대 형식만 받고, 제어·형식 문자, 공백, '#', 잘못된 UTF-8은 받지 않는다(보고서·화면에 그대로 찍히는 값이다).
func ValidRequestTarget(target string) bool {
	if target == "" || len(target) > MaxRequestTargetBytes || !utf8.ValidString(target) ||
		!strings.HasPrefix(target, "/") && !strings.HasPrefix(target, "http://") && !strings.HasPrefix(target, "https://") {
		return false
	}
	for _, r := range target {
		if r == '#' || unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return false
		}
	}
	return true
}

// requestTarget은 RequestTarget 값을 만든다(표시 전용). 승인 origin이면 origin-form, 아니면 scheme://host를 앞에 붙인다.
// 보호 검사는 requestURLDigest와 같은 requestURLUnprotected에 호스트 검사를 더한다. 만들 수 없으면 ""다.
func (c *Call) requestTarget(u *url.URL, approvedOrigin bool) string {
	target := u.EscapedPath()
	if !strings.HasPrefix(target, "/") || !c.requestURLUnprotected(u) {
		return ""
	}
	if u.RawQuery != "" {
		target += "?" + u.RawQuery
	}
	if !approvedOrigin {
		if u.Scheme != "http" && u.Scheme != "https" || u.Host == "" || !c.diagnosticPathUnprotected(u.Host) {
			return ""
		}
		target = u.Scheme + "://" + u.Host + target
	}
	if !ValidRequestTarget(target) {
		return ""
	}
	return target
}

var diagnosticPathPart = regexp.MustCompile(`^[a-zA-Z][a-zA-Z-]{0,30}$`)
var diagnosticProduct = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9._+-]{0,31})(?:/([0-9]+(?:\.[0-9]+){0,3}))?$`)

// The protected-value guard must also see percent-encoded and nested encoded
// forms before an exact target path is copied to a diagnostic observation.
// maxRedirectPathBytes는 관찰에 남기는 리다이렉트 경로 상한이다(RequestPath와 같음).
const maxRedirectPathBytes = maxRequestPathBytes

// maxRequestPathBytes는 관찰에 남기는 실제 요청 경로(RequestPath·RequestComparePath) 상한이다.
const maxRequestPathBytes = 1024

// ModelObservations는 관찰을 모델 입력에 실을 사본이다. 회차 끝 근거 고르기·프로그램 신호 전용 칸을 비운다. 원본
// 슬라이스는 바꾸지 않는다(같은 신뢰 결과를 회차 끝 근거 고르기가 다시 읽는다).
func ModelObservations(in []HTTPObservation) []HTTPObservation {
	if in == nil {
		return nil
	}
	out := slices.Clone(in)
	for i := range out {
		out[i].RequestComparePath = ""
		out[i].RequestQueryPresent = false
		out[i].RequestBodyPresent = false
	}
	return out
}

// sameOriginRedirectPath는 Location이 요청과 같은 origin의 절대 경로이면 정리한 경로를 돌려준다. 모델 로그인 판정의
// learnedlogin.RedirectPath와 같은 기준이다(상대 경로는 로그인 화면과 비교하지 않음). 보호 값이 든 경로는 남기지 않는다.
func (c *Call) sameOriginRedirectPath(base *url.URL, location string) string {
	if base == nil || location == "" || len(location) > 2*maxRedirectPathBytes {
		return ""
	}
	u, err := url.Parse(location)
	if err != nil {
		return ""
	}
	if u.Host != "" || u.Scheme != "" {
		if !strings.EqualFold(u.Host, base.Host) || u.Scheme != "" && !strings.EqualFold(u.Scheme, base.Scheme) {
			return ""
		}
	}
	p := u.EscapedPath()
	if !strings.HasPrefix(p, "/") {
		return ""
	}
	p = pathpkg.Clean(p)
	if len(p) > maxRedirectPathBytes || !c.diagnosticPathUnprotected(p) {
		return ""
	}
	return p
}

func (c *Call) diagnosticPathUnprotected(path string) bool {
	for i := 0; i < 8; i++ {
		if string(c.e.RedactRecord([]byte(path))) != path {
			return false
		}
		decoded, err := url.PathUnescape(path)
		if err != nil {
			return false
		}
		if decoded == path {
			return true
		}
		path = decoded
	}
	return false
}

func cloneHTTPObservations(in []HTTPObservation) []HTTPObservation {
	out := append([]HTTPObservation(nil), in...)
	for i := range out {
		out[i].Technologies = append([]HTTPTechnology(nil), out[i].Technologies...)
		out[i].RequestQueryKeys = append([]string(nil), out[i].RequestQueryKeys...)
		out[i].URLValueAccountRefs = append([]string(nil), out[i].URLValueAccountRefs...)
		out[i].ResponseValueAccountRefs = append([]string(nil), out[i].ResponseValueAccountRefs...)
		if login := out[i].LoginAttempt; login != nil {
			copied := *login
			out[i].LoginAttempt = &copied
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Sequence < out[j].Sequence })
	return out
}

// observeHTTP는 진단 관찰 한 건을 남기고, 그 관찰의 계정 귀속(RequestAuthContext·RequestAccountRef)을 돌려준다. 화면용
// 시도 기록(AttemptObserver)이 같은 값을 쓴다. 관찰을 남기지 않으면 둘 다 빈 값이다.
func (c *Call) observeHTTP(req *http.Request, sentHeaders http.Header, resp *http.Response, r Receipt, evidence *responseevidence.Evidence, login *LoginAttemptObservation, traffic objectTraffic, bodyPresent bool) (authContext, accountRef string) {
	if req == nil || req.URL == nil {
		return "", ""
	}
	// Endpoint는 승인된 prefix로 일반화한다. 정확한 요청 경로는 아래의
	// 별도 보호 검사를 통과한 경우에만 RequestPath(비교 키)와 RequestTarget(표시 전용)에 남긴다.
	prefix := ""
	var ruleHeaders http.Header
	exactQuery := ""
	// 승인 origin 판단은 표시 전용 RequestTarget의 모양(origin-form/절대 형식)에만 쓴다.
	authority, authorityErr := canonicalAuthority(req.URL)
	approvedOrigin, ruleFound := false, false
	c.e.mu.Lock()
	for _, rule := range c.e.rules {
		if authorityErr == nil && rule.origin != nil && req.URL.Scheme == rule.origin.Scheme && authority == rule.authority {
			approvedOrigin = true
		}
		if rule.Ref == r.RuleRef && !ruleFound {
			ruleFound = true
			prefix = rule.PathPrefix
			exactQuery = rule.ExactQuery
			ruleHeaders = rule.Headers
		}
	}
	c.e.mu.Unlock()
	endpoint := ""
	if prefix != "" {
		parts := strings.Split(strings.Trim(prefix, "/"), "/")
		for i, p := range parts {
			if !diagnosticPathPart.MatchString(p) {
				parts[i] = "{segment}"
			}
		}
		endpoint = "/" + strings.Join(parts, "/")
		if req.URL.Path != strings.TrimSuffix(prefix, "/") && req.URL.Path != prefix {
			endpoint = strings.TrimSuffix(endpoint, "/") + "/{resource}"
		}
		// 우리 제어 비밀 · E③ 표식이 든 경로 틀만 숨긴다(RedactRecord). 대상 값 가림(DLP)은 걷었다(절대규칙 2, 2026-11-26).
		if string(c.e.RedactRecord([]byte(endpoint))) != endpoint {
			endpoint = "/{protected}"
		}
	}
	method := r.Method
	if !supportedMethod(method) {
		method = "UNSUPPORTED"
	}
	exactInput := req.URL.RawQuery == "" || exactQuery != "" && req.URL.RawQuery == exactQuery
	obs := HTTPObservation{Sequence: r.Sequence, AttemptRef: r.AttemptID, Method: method, Endpoint: endpoint, ExactFunction: prefix != "" && req.URL.EscapedPath() == prefix && exactInput && !strings.Contains(endpoint, "{"), RuleRef: r.RuleRef, Decision: r.Decision, Reason: r.Reason, StatusCode: r.StatusCode, ResponseComplete: r.ResponseComplete, ResponseTruncated: r.ResponseTruncated, ForwardAttempted: r.ForwardAttempted, AuditComplete: r.AuditComplete, ObservedAt: r.At, LoginAttempt: login}
	obs.RequestTarget = c.requestTarget(req.URL, approvedOrigin)
	obs.RequestQueryPresent = req.URL.RawQuery != ""
	obs.RequestBodyPresent = bodyPresent
	if r.ForwardAttempted {
		path := req.URL.EscapedPath()
		if strings.HasPrefix(path, "/") && len(path) <= maxRequestPathBytes && c.diagnosticPathUnprotected(path) {
			obs.RequestComparePath = path
			if req.URL.RawQuery == "" {
				sum := sha256.Sum256([]byte(path))
				obs.RequestPath = path
				obs.RequestPathDigest = hex.EncodeToString(sum[:])
			}
		}
		if exactQuery != "" && req.URL.RawQuery == exactQuery {
			sum := sha256.Sum256([]byte(exactQuery))
			obs.RequestQueryDigest = hex.EncodeToString(sum[:])
		}
		if len(ruleHeaders) != 0 {
			encoded, err := json.Marshal(ruleHeaders)
			if err == nil {
				sum := sha256.Sum256(encoded)
				obs.RequestHeaderDigest = hex.EncodeToString(sum[:])
			}
		}
		obs.RequestAuthContext = requestAuthContext(sentHeaders, c.e.cfg.TargetCredentialHeader)
		obs.RequestQueryKeys = requestQueryKeys(req.URL.RawQuery, c.e.RedactRecord)
		// 알 수 없는 헤더는 다른 자격일 수 있다. 알려진 세션 하나가 맞더라도 혼합 가능성을 버리지 않는다.
		if obs.RequestAuthContext != "unknown" && c.e.cfg.ResolveSentAccount != nil {
			obs.RequestAccountRef = c.e.cfg.ResolveSentAccount(sentHeaders)
		}
		obs.RequestURLDigest = c.requestURLDigest(req.URL)
		traffic.accountRef = obs.RequestAccountRef
		// 귀속할 수 없는 요청도 값의 첫 출처는 비워 둔 채 기억한다. 완전히 건너뛰면 그 값이 나중에
		// 다른 계정에서 다시 나왔을 때 그 계정을 첫 출처로 잘못 기록한다. 관찰의 unknown 분류는 유지한다.
		traffic.anonymous = obs.RequestAccountRef == ""
		traffic.sessionless = obs.RequestAuthContext == "none"
		traffic.urlComponents, traffic.urlScoped = urlObjectComponentsScoped(req.URL)
		traffic.scopes = requestScopes(req.URL)
		traffic.base = req.URL
		traffic.origin = requestOrigin(req.URL)
		traffic.page = requestPageKey(method, req.URL)
		traffic.shape = requestPageShapeKey(method, req.URL)
		// 끊긴 요청은 URL도 출처 순서에 끼우지 않는다. 판정에 쓰는 것은 완결 요청뿐이다.
		traffic.modelRequest = traffic.modelRequest && traffic.order != 0 && r.ResponseComplete && r.StatusCode != 0
		traffic.requestUsable = traffic.requestUsable && r.ResponseComplete
		traffic.responseUsable = traffic.responseUsable && r.ResponseComplete
		// 값 키는 지금 뽑는다. 늦은 귀속도 본문 대신 이것만 든다(#1230 이동찬 P1). 로그인 요청·미송신 등 기억하지 않는 요청은
		// 여기서 빠진다.
		if prepared, ok := prepareObjectValues(&obs, traffic); ok {
			// 아직 확인되지 않은 등록 계정 로그인 세션을 실은 요청이면 값 기억을 그 로그인 결과까지 미룬다(attributeLater). 요청
			// 순번을 여기서 쥐어야 이 함수를 부른 쪽이 놓아도 그 뒤 기록(이 요청이 쓰고 응답을 받는 사이 끝난 다른 요청 포함)이
			// 굳지 않는다. 응답 순번은 요청 순번보다 늘 뒤라 따로 쥐지 않는다(굳는 경계는 진행 중 가장 이른 순번). 기다리는 쪽은
			// 값 키와 손잡이(헤더 값 digest)만 들고, 기다림 상한을 넘으면 가장 오래된 것부터 귀속 없이 기억한다(deferOrder). 미루는
			// 일은 관찰을 목록에 넣은 뒤 시작한다(defer).
			var pending PendingSession
			if obs.RequestAccountRef == "" && obs.RequestAuthContext != "unknown" && c.e.cfg.PendingSentAccount != nil {
				pending = c.e.cfg.PendingSentAccount(sentHeaders)
			}
			var waiting *deferredAttribution
			if pending != nil {
				waiting = c.e.objectValues.deferOrder(traffic.order, prepared)
			}
			if waiting != nil {
				defer c.attributeLater(obs.AttemptRef, pending, waiting)
			} else {
				obs.URLValueAccountRefs, obs.ResponseValueAccountRefs = c.e.objectValues.commit(prepared, traffic.accountRef, traffic.anonymous)
			}
		}
	}
	if resp != nil && r.ResponseReceived && r.StatusCode >= 300 && r.StatusCode <= 399 {
		obs.ResponseRedirectPath = c.sameOriginRedirectPath(req.URL, resp.Header.Get("Location"))
	}
	// 관찰 목록이 상한에 걸려도 화면용 시도 기록은 같은 계정 귀속을 받는다.
	authContext, accountRef = obs.RequestAuthContext, obs.RequestAccountRef
	if resp != nil && r.ResponseReceived && r.ResponseComplete {
		obs.ResponseMediaClass = diagnosticMediaClass(resp.Header.Get("Content-Type"))
		if (method == http.MethodGet || method == http.MethodHead) && r.StatusCode == http.StatusOK {
			mediaType, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
			if err == nil && strings.EqualFold(mediaType, "text/html") {
				values := resp.Header.Values("X-Content-Type-Options")
				if len(values) == 0 {
					obs.HTMLSecurity = "nosniff_missing"
				} else if len(values) == 1 && strings.EqualFold(strings.TrimSpace(values[0]), "nosniff") {
					obs.HTMLSecurity = "nosniff_present"
				}
			}
		}
		for _, header := range []string{"Server", "X-Powered-By"} {
			// 값이 여럿이면 하나를 골라 확인된 배너로 쓰지 않는다.
			if len(resp.Header.Values(header)) != 1 {
				continue
			}
			value := strings.TrimSpace(resp.Header.Get(header))
			if string(c.e.RedactRecord([]byte(value))) != value {
				continue
			}
			match := diagnosticProduct.FindStringSubmatch(value)
			if match != nil {
				obs.Technologies = append(obs.Technologies, HTTPTechnology{Name: match[1], Version: match[2], Header: header})
			}
		}
	}
	var attached *ResponseEvidence
	encodedBytes := 0
	if evidence != nil && obs.ResponseComplete && obs.ForwardAttempted && !obs.ResponseTruncated {
		// 근거 하나와 실행 전체의 크기를 묶는다. 넘으면 근거를 붙이지 않는다(없음 = 기록 안 함, 저장 쪽이 not_recorded로 읽음).
		if fitted, ok := responseevidence.Fit(*evidence, MaxResponseEvidenceBytes); ok {
			if raw, err := json.Marshal(fitted); err == nil {
				attached, encodedBytes = &ResponseEvidence{AttemptRef: r.AttemptID, Sequence: r.Sequence, Evidence: fitted}, len(raw)
			}
		}
	}
	c.e.mu.Lock()
	defer c.e.mu.Unlock()
	if len(c.diagnostics) >= 32 {
		c.diagnosticsTruncated = true
		return
	}
	c.diagnostics = append(c.diagnostics, obs)
	if attached != nil && c.e.responseEvidenceBytes+encodedBytes <= MaxExecutionResponseEvidenceBytes {
		c.e.responseEvidenceBytes += encodedBytes
		c.responseEvidence = append(c.responseEvidence, *attached)
	}
	return authContext, accountRef
}

// MaxRequestQueryKeys는 관찰 하나에 싣는 쿼리 키 이름 수 상한이다(e3contract.MaxCandidateQueryKeys와 같다).
const MaxRequestQueryKeys = e3contract.MaxCandidateQueryKeys

// requestQueryKeys는 보낸 쿼리의 키 이름만 오름차순·중복 없이 돌려준다. 키는 대상이 읽는 대로 한 번 풀고('&'로 나눔), 선언 키
// 모양이 아니거나 우리 제어 비밀·E③ 표식이 든 이름은 뺀다. 상한을 넘는 키는 뒤에서 버린다(빠진 키는 연결 근거가 되지 않아
// link_none 쪽으로만 기운다).
func requestQueryKeys(raw string, redact func([]byte) []byte) []string {
	if raw == "" {
		return nil
	}
	seen := map[string]bool{}
	var keys []string
	for _, part := range strings.Split(raw, "&") {
		name, _, _ := strings.Cut(part, "=")
		key, err := url.QueryUnescape(name)
		if err != nil || seen[key] || !e3contract.ValidQueryKey(key) || string(redact([]byte(key))) != key {
			continue
		}
		seen[key] = true
		keys = append(keys, key)
	}
	sort.Strings(keys)
	if len(keys) > MaxRequestQueryKeys {
		keys = keys[:MaxRequestQueryKeys]
	}
	return keys
}

// 응답 근거 크기 상한이다. 근거 하나는 저장 관찰 행(4096바이트)에 Host 증빙과 같이 들어가야 하고, 실행 전체 근거는 원격 실행
// 조회 봉투(8 MiB)에 관찰과 함께 들어가야 한다.
const (
	MaxResponseEvidenceBytes          = 1024
	MaxExecutionResponseEvidenceBytes = 2 << 20
)

// ResponseEvidence는 시도 하나의 응답 구조 근거다.
type ResponseEvidence struct {
	AttemptRef string                    `json:"attempt_ref"`
	Sequence   uint64                    `json:"sequence"`
	Evidence   responseevidence.Evidence `json:"evidence"`
}

// cloneResponseEvidence는 반환된 결과와 실행 내부 근거 사이의 모든 별칭을 끊는다.
func cloneResponseEvidence(in []ResponseEvidence) []ResponseEvidence {
	if len(in) == 0 {
		return nil
	}
	out := append([]ResponseEvidence(nil), in...)
	for i := range out {
		out[i].Evidence = responseevidence.Clone(in[i].Evidence)
	}
	return out
}

// extractResponseEvidence는 완결 본문에서 구조 근거를 만든다. 제어 비밀·E③ 표식·출력 가림 값이 든 이름·값은 남기지 않는다.
// 호출자는 e.mu를 잡지 않은 상태여야 한다(가림 검사가 잠근다).
func (e *Execution) extractResponseEvidence(method string, resp *http.Response, body []byte) *responseevidence.Evidence {
	if resp == nil {
		return nil
	}
	protected := func(s string) bool { return string(e.redact([]byte(s), false)) != s }
	ev := responseevidence.Extract(responseevidence.Response{Received: true, Complete: true, StatusCode: resp.StatusCode, Method: method,
		ContentType: resp.Header.Get("Content-Type"), ContentEncoding: resp.Header.Get("Content-Encoding"), Header: resp.Header, Body: body},
		responseevidence.DefaultLimits(), protected)
	return &ev
}

func diagnosticMediaClass(raw string) string {
	media, _, err := mime.ParseMediaType(raw)
	if err != nil {
		return "unknown"
	}
	switch strings.ToLower(media) {
	case "text/html":
		return "html"
	case "application/json":
		return "json"
	case "text/plain":
		return "plain_text"
	case "application/xml", "text/xml":
		return "xml"
	case "application/octet-stream":
		return "binary"
	default:
		return "other"
	}
}

// This bounded category is the only credential information retained in an
// observation. Header values and cookie names never enter the projection.
func requestAuthContext(headers http.Header, custom ...string) string {
	// A target may use a nonstandard credential header. If its meaning is
	// unknown, never record the request as anonymous or comparable to one.
	for name := range headers {
		if knownOrdinaryObservationHeader(name) || strings.EqualFold(name, "Authorization") || strings.EqualFold(name, "Cookie") ||
			len(custom) == 1 && custom[0] != "" && strings.EqualFold(name, custom[0]) {
			continue
		}
		return "unknown"
	}
	switch {
	case headerPresent(headers, "Authorization") && headerPresent(headers, "Cookie"):
		return "authorization_and_cookie"
	case headerPresent(headers, "Authorization"):
		return "authorization"
	case headerPresent(headers, "Cookie"):
		return "cookie"
	case len(custom) == 1 && custom[0] != "" && headerPresent(headers, custom[0]):
		return "custom"
	default:
		return "none"
	}
}

func knownOrdinaryObservationHeader(name string) bool {
	if reservedAttributionHeader(name) {
		return true
	}
	// 표준 전송·조건·Fetch Metadata 헤더는 계정 신원이 아니다. 임의 X-*·Sec-*는 자격을 실을 수 있으므로 계속 unknown으로 둔다.
	switch http.CanonicalHeaderKey(name) {
	case "Accept", "Accept-Encoding", "Accept-Language", "User-Agent", "Content-Type", "Content-Length", "Origin", "Referer", "Cache-Control", "Pragma", "If-Match", "If-None-Match", "If-Modified-Since", "If-Unmodified-Since", "Range", "Sec-Fetch-Dest", "Sec-Fetch-Mode", "Sec-Fetch-Site", "Sec-Fetch-User", "X-Requested-With":
		return true
	}
	return false
}
func (o HTTPObservation) Summary() string {
	return o.SummaryWithPath(o.Endpoint)
}

// SummaryWithPath는 Summary와 같은 관찰 요약을 주어진 경로로 쓴다. 표시용 사본이 일반화 경로 대신 요청 대상 원문으로 같은
// 글을 만들 때 쓴다(저장 맥락·입력 해시·AI 프롬프트는 Summary 그대로).
func (o HTTPObservation) SummaryWithPath(path string) string {
	return fmt.Sprintf("실제 통제 요청 %s %s: 전송 시도=%t, HTTP 상태=%d, 응답 완료=%t, 승인 판단=%s, 결과=%s. 이 관찰만으로 취약점이나 구현 기술을 확정하지 않는다.", o.Method, path, o.ForwardAttempted, o.StatusCode, o.ResponseComplete, o.Decision, o.Reason)
}

// attributeLater는 미확인 로그인 세션을 실은 요청의 계정 귀속을 그 로그인 결과까지 기다렸다가 값 기억에 넣는다(사용자 2026-12-09,
// M3). 같은 세션의 로그인 성공이 뒤에 확인되면 그 계정으로, 실패하거나 호출 상한 시간 안에 확인되지 않거나 실행이 끝나면 지금처럼
// 귀속 없이 넣는다. 기다림 상한(MaxDeferredAttributions·MaxDeferredKeys)에서 밀려나도 귀속 없이 넣는다. 기다리는 동안 든 것은
// 시도 참조·값 키·손잡이(헤더 값 digest)뿐이고 본문·자격 값 원문은 들지 않는다(#1230 이동찬 P1·민준 2026-12-09). 성공은 판정기의 대조(세션 없는 같은 요청이 막힘)로만 서고, 이 요청이 받은 응답(5xx·공개 응답 등)만으로는
// 귀속하지 않는다. 호출이 아직 닫히지 않았으면 그 관찰의 계정 귀속도 고친다. 닫힌 호출 결과는 이미 Worker·러너에 넘어갔으므로
// 바꾸지 않는다.
func (c *Call) attributeLater(attempt string, pending PendingSession, waiting *deferredAttribution) {
	go func() {
		ref := c.e.awaitSentAccount(pending, waiting.evicted)
		// 그 사이 밀려났으면 이미 귀속 없이 기억됐다(settleDeferred가 거짓). 관찰의 계정도 고치지 않는다.
		if !c.e.objectValues.settleDeferred(waiting, ref) || ref == "" {
			return
		}
		c.e.mu.Lock()
		defer c.e.mu.Unlock()
		if c.finalized {
			return
		}
		for i := range c.diagnostics {
			if c.diagnostics[i].AttemptRef == attempt {
				c.diagnostics[i].RequestAccountRef = ref
			}
		}
	}()
}

// awaitSentAccount는 손잡이가 가리키는 미확인 세션의 로그인이 확인되면 그 계정 판을, 실패하거나(더는 미확인 세션이 아님) 호출
// 상한 시간이 지나거나 기다림 상한에서 밀려나거나(evicted) 실행이 끝나면 빈 값을 준다. 귀속 규칙은 서버 손잡이가 ResolveSentAccount의
// 판정기 갈래와 같게 정한다.
func (e *Execution) awaitSentAccount(pending PendingSession, evicted <-chan struct{}) string {
	timer := time.NewTimer(e.cfg.Limits.CallTimeout)
	defer timer.Stop()
	for {
		var changed <-chan struct{}
		if e.cfg.SentAccountChanged != nil {
			changed = e.cfg.SentAccountChanged()
		}
		ref, waiting := pending.Resolve()
		if ref != "" {
			return ref
		}
		if !waiting {
			return ""
		}
		select {
		case <-changed:
		case <-timer.C:
			return ""
		case <-evicted:
			return ""
		case <-e.ctx.Done():
			return ""
		}
	}
}
