package e2proxy

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/oracle"
	"github.com/Autumn-27/artex/responseevidence"
)

// E3FunctionReadInput은 사용자 선택형 BFLA 후속 검토(D1)의 기능 조회 GET 하나다(계약 docs/contracts/selected-access-review.md §5).
// 관리자(privileged)·일반 사용자(unprivileged) 문맥은 그 계정의 현재 C14 세션 하나만 붙이고, 세션 없음(anonymous) 문맥은 아무
// 세션도 붙이지 않는다. 경로와 쿼리는 목적 규칙의 정확한 요청 하나이고 본문은 없다.
type E3FunctionReadInput struct {
	Binding      e3contract.RunBinding
	Role         e3contract.Role
	AccountLabel string
	Spec         e3contract.FunctionSpec
	Marker       e3contract.Marker
	Accounts     E3AccountBindings
	DigestKey    []byte
	Timeout      time.Duration
}

// e3FunctionDataDomain은 데이터 위치 값 digest의 영역 구분이다(신원 digest와 섞이지 않게).
const e3FunctionDataDomain = "e3-function-data\x00"

// SendE3FunctionRead는 기능 조회 GET 한 건을 기존 E② 전송 경계에 보낸다. 결과 행만 반환하고 응답 원문은 반환하지 않는다.
func (e *Execution) SendE3FunctionRead(ctx context.Context, in E3FunctionReadInput) (Event, error) {
	anonymous := in.Role == e3contract.RoleAnonymous
	if e == nil || ctx == nil || ctx.Err() != nil || in.Binding.Validate() != nil ||
		in.Binding.Policy.ValidateProduct() != nil || in.Accounts == nil || !in.Marker.Valid() ||
		(in.Role != e3contract.RolePrivileged && in.Role != e3contract.RoleUnprivileged && !anonymous) ||
		anonymous && in.AccountLabel != "" || !anonymous && !validJournalRef(in.AccountLabel) ||
		!in.Spec.Valid() || !validE3RulePath(in.Spec.Path, false, "") ||
		(in.Spec.DataPath != "." && !e3SubjectPathPattern.MatchString(in.Spec.DataPath)) ||
		len(in.DigestKey) != sha256.Size || in.Timeout <= 0 {
		return Event{}, ErrConfig
	}
	marker := in.Marker.Reveal()
	defer clear(marker)
	e.mu.Lock()
	bound := e.cfg.AuditVersion == JournalVersionV3 && e.cfg.E3Verifier != nil && e.cfg.E3ConfirmationRequests > 0 &&
		e.cfg.Scope.RunRef == in.Binding.RunRef && e.cfg.Scope.TaskRef == in.Binding.TaskRef &&
		e.cfg.Scope.PolicyRef == in.Binding.E2PolicyRef && bytes.Equal(e.marker, marker) && !e.stopped && !e.auditFailed
	var origin string
	for _, rule := range e.rules {
		if rule.Purpose == PurposeE3FunctionRead && rule.PathPrefix == in.Spec.Path && rule.ExactQuery == in.Spec.Query && rule.methods["GET"] {
			origin = rule.origin.Scheme + "://" + rule.authority
			break
		}
	}
	e.mu.Unlock()
	if !bound {
		return Event{}, ErrE3JournalUnavailable
	}
	if origin == "" {
		return Event{}, ErrDenied
	}
	var ref string
	var session http.Header
	if !anonymous {
		var ok bool
		ref, ok = in.Accounts.AccountBindingRef(in.Binding.RunRef, in.AccountLabel)
		if !ok || !validJournalRef(ref) {
			return Event{}, ErrDenied
		}
		current, err := in.Accounts.BoundSession(in.Binding.RunRef, in.AccountLabel, ref)
		if err != nil {
			return Event{}, ErrDenied
		}
		session, err = cloneHeaderClass(current, true)
		if err != nil || len(session) == 0 || !e.authSessionSafe(session) {
			return Event{}, ErrDenied
		}
		for name, values := range session {
			if e3contract.ContainsMarker([]byte(name), in.Marker) {
				return Event{}, ErrDenied
			}
			for _, value := range values {
				if e3contract.ContainsMarker([]byte(value), in.Marker) {
					return Event{}, ErrDenied
				}
			}
		}
	}
	target := origin + in.Spec.Path
	if in.Spec.Query != "" {
		target += "?" + in.Spec.Query
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil || e3contract.ContainsMarker([]byte(request.URL.String()), in.Marker) || request.URL.RawQuery != in.Spec.Query {
		return Event{}, ErrConfig
	}
	// 쿼리가 있는 기능(R4)은 응답 데이터가 요청 쿼리 값을 되돌린 것인지 본다(반사면 데이터 근거로 쓰지 않는다).
	var queryValues []string
	if values, err := url.ParseQuery(in.Spec.Query); err == nil {
		for _, v := range values {
			queryValues = append(queryValues, v...)
		}
	}
	call, err := e.beginCall(ctx, 0, ProgramE3FunctionRead, "", false, false)
	if err != nil {
		return Event{}, err
	}
	metadata := &e3ProgramCall{kind: ProgramE3FunctionRead, audit: E3Audit{Role: in.Role, AccountLabel: in.AccountLabel,
		AccountBindingRef: ref, FunctionRef: in.Spec.Ref, E3: E3Binding{JobRef: in.Binding.JobRef,
			GenerationRef: in.Binding.GenerationRef, InstanceRef: in.Binding.InstanceRef, Policy: in.Binding.Policy}},
		session: session, marker: bytes.Clone(marker), digestKey: bytes.Clone(in.DigestKey), timeout: in.Timeout,
		accounts: in.Accounts, runRef: in.Binding.RunRef, label: in.AccountLabel, accountRef: ref,
		dataPath: in.Spec.DataPath, anonymous: anonymous, queryValues: queryValues}
	defer clear(metadata.marker)
	defer clear(metadata.digestKey)
	requestCtx, cancel := context.WithTimeout(ctx, in.Timeout)
	defer cancel()
	_, _, receipt, sendErr := call.doWithE3(requestCtx, request, PurposeE3FunctionRead, nil, metadata)
	return e.e3Result(ctx, requestCtx, call, receipt, sendErr, metadata)
}

// inspectFunctionRead는 기능 조회 응답을 구조화 사실로 줄인다. 2xx가 아니면 비정상(거부 여부는 상태 코드로 E③가 가른다),
// JSON이 아니거나 해석하지 못한 2xx는 모름이다(공통 HTML 틀을 정상 데이터로 보지 않는다). 데이터 위치에 비지 않은 값이 있으면
// 그 정본 JSON의 실행별 키 digest를 남긴다. 값 원문은 남기지 않는다.
func (c *e3ProgramCall) inspectFunctionRead(response *http.Response, body []byte) {
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		c.audit.Normal = oracle.StateNo
	} else {
		c.audit.Normal = oracle.StateYes
	}
	mediaType, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		if c.audit.Normal == oracle.StateYes {
			c.audit.Normal = oracle.StateUnknown
		}
		return
	}
	// 원본 후보와 같이 완전한 JSON 구조만 비교한다. 실행 응답이 중복 키나 2xx 오류 봉투로 바뀌면 JSON 디코더가 고른
	// 마지막 값 하나를 관리자 데이터로 간주하지 않는다.
	shape := responseevidence.Extract(responseevidence.Response{Received: true, Complete: true, StatusCode: response.StatusCode,
		Method: http.MethodGet, ContentType: response.Header.Get("Content-Type"), ContentEncoding: response.Header.Get("Content-Encoding"),
		Header: response.Header, Body: body}, responseevidence.DefaultLimits(), nil)
	if shape.State != responseevidence.StateComplete || shape.JSON == nil || shape.JSON.ErrorShape || shape.JSON.DuplicateKeys {
		return
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var root any
	if decoder.Decode(&root) != nil || decoder.Decode(new(any)) != io.EOF {
		if c.audit.Normal == oracle.StateYes {
			c.audit.Normal = oracle.StateUnknown
		}
		return
	}
	data := root
	if c.dataPath != "." {
		var ok bool
		if data, ok = e3JSONPath(root, c.dataPath); !ok {
			return
		}
	}
	// 공통 성공 표시만 있는 객체·배열, bool, 요청 쿼리의 반사 값은 데이터 근거가 아니다.
	if !functionDataEvidence(data, c.queryValues, c.dataPath) {
		return
	}
	canonical, err := json.Marshal(data)
	if err != nil {
		return
	}
	h := hmac.New(sha256.New, c.digestKey)
	_, _ = h.Write([]byte(e3FunctionDataDomain))
	_, _ = h.Write(canonical)
	c.audit.DataDigest = hex.EncodeToString(h.Sum(nil))
	c.audit.DataPresent = true
}

// nonEmptyJSON은 데이터 위치 값이 비지 않았는지다(null·빈 문자열·빈 배열·빈 객체는 데이터가 아니다).
func nonEmptyJSON(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case string:
		return x != ""
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	}
	return true
}

// functionDataEvidence는 위치의 실제 값 안에 비교할 데이터가 있는지 본다. 성공 여부만 담은 JSON 객체도 nonEmptyJSON은
// 참이므로, 공통 상태 칸과 반사 값만 남은 경우에는 digest를 만들지 않는다.
func functionDataEvidence(v any, queryValues []string, path string) bool {
	if !nonEmptyJSON(v) {
		return false
	}
	if path != "." {
		path = path[strings.LastIndex(path, ".")+1:]
	}
	switch value := v.(type) {
	case bool:
		return false
	case string:
		return !functionCommonStatusField(path) && !functionCommonSuccessValue(value) && !functionDataReflected(value, queryValues)
	case json.Number:
		return !functionCommonStatusField(path) && !functionDataReflected(value, queryValues)
	case []any:
		for _, item := range value {
			if functionDataEvidence(item, queryValues, "") {
				return true
			}
		}
	case map[string]any:
		for key, item := range value {
			if !functionCommonStatusField(key) && functionDataEvidence(item, queryValues, key) {
				return true
			}
		}
	}
	return false
}

func functionCommonStatusField(field string) bool {
	switch strings.ToLower(field) {
	case "success", "ok", "status", "message", "code":
		return true
	}
	return false
}

func functionCommonSuccessValue(value string) bool {
	value = strings.ToLower(strings.TrimSpace(value))
	if strings.HasPrefix(value, "<html") || strings.HasPrefix(value, "<!doctype html") {
		return true
	}
	switch value {
	case "ok", "success", "true":
		return true
	}
	return false
}

// functionDataReflected는 데이터 위치의 스칼라 값(문자열·숫자)이 요청 쿼리 값과 같은지다. 같으면 서버가 요청 값을 되돌린 것일 수
// 있어 관리자 전용 데이터 근거로 쓰지 않는다. 숫자는 표기가 달라도(1 · 1.0 · 1e0) 같은 값이면 같다고 본다(e3JSONPath는 숫자를
// 표기 그대로 문자열로 돌려준다).
func functionDataReflected(data any, queryValues []string) bool {
	var text string
	switch v := data.(type) {
	case string:
		text = v
	case json.Number:
		text = string(v)
	default:
		return false
	}
	number, numberErr := strconv.ParseFloat(text, 64)
	for _, q := range queryValues {
		if q == "" {
			continue
		}
		if q == text {
			return true
		}
		if other, err := strconv.ParseFloat(q, 64); (numberErr == nil && err == nil ||
			errors.Is(numberErr, strconv.ErrRange) && errors.Is(err, strconv.ErrRange)) && other == number {
			return true
		}
	}
	return false
}
