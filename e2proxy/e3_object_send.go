package e2proxy

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/oracle"
)

// E3ObjectReadInput은 읽기 기반 수평 확정(R1)의 객체 조회 GET 하나다(계약 docs/contracts/selected-access-review.md §4-1). A(owner)·
// B(cross) 문맥은 그 계정의 현재 C14 세션 하나만 붙이고, 세션 없음(anonymous) 문맥은 아무 세션도 붙이지 않는다. 경로는 목적 규칙의
// 정확한 객체 경로 하나다. 쿼리 ID 종류는 정준 <키>=<ID> 하나만 붙이고 본문은 없다.
type E3ObjectReadInput struct {
	Binding      e3contract.RunBinding
	Role         e3contract.Role
	AccountLabel string
	Spec         e3contract.ObjectSpec
	Marker       e3contract.Marker
	Accounts     E3AccountBindings
	DigestKey    []byte
	Timeout      time.Duration
}

// e3ObjectDataDomain은 소유자 전용 값 digest의 영역 구분이다(신원·기능 데이터 digest와 섞이지 않게). 소유자 칸 digest는 신원
// digest와 비교해야 하므로 신원과 같은 영역(e3-subject)을 쓴다.
const (
	e3ObjectDataDomain  = "e3-object-data\x00"
	e3SubjectDigestTail = "e3-subject\x00"
)

// SendE3ObjectRead는 객체 조회 GET 한 건을 기존 E② 전송 경계에 보낸다. 결과 행만 반환하고 응답 원문은 반환하지 않는다.
func (e *Execution) SendE3ObjectRead(ctx context.Context, in E3ObjectReadInput) (Event, error) {
	anonymous := in.Role == e3contract.RoleAnonymous
	if e == nil || ctx == nil || ctx.Err() != nil || in.Binding.Validate() != nil ||
		in.Binding.Policy.ValidateProduct() != nil || in.Accounts == nil || !in.Marker.Valid() ||
		(in.Role != e3contract.RoleOwner && in.Role != e3contract.RoleCross && !anonymous) ||
		anonymous && in.AccountLabel != "" || !anonymous && !validJournalRef(in.AccountLabel) ||
		!in.Spec.Valid() || !validObjectRequestPath(in.Spec) ||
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
		if rule.Purpose == PurposeE3ObjectRead && rule.PathPrefix == in.Spec.Path && rule.IDQuery == in.Spec.IDQuery && rule.methods["GET"] {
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
	// 보낼 바이트는 후보 관찰의 이스케이프 경로 그대로다(디코드 모양 Path와 같은 객체를 가리키는지는 validObjectRequestPath가 봤다).
	// 쿼리 ID는 <키>=<url.QueryEscape(ID)> 한 모양뿐이다.
	target := origin + in.Spec.RawPath
	if in.Spec.IDQuery != "" {
		target += "?" + in.Spec.IDQuery + "=" + url.QueryEscape(in.Spec.ObjectID)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err == nil && (request.URL.EscapedPath() != in.Spec.RawPath || request.URL.Path != in.Spec.Path) {
		// 표준 라이브러리가 경로를 다르게 해석하면(겹 인코딩 등) 보내지 않는다.
		return Event{}, ErrConfig
	}
	if err != nil || e3contract.ContainsMarker([]byte(request.URL.String()), in.Marker) {
		return Event{}, ErrConfig
	}
	call, err := e.beginCall(ctx, 0, ProgramE3ObjectRead, "", false, false)
	if err != nil {
		return Event{}, err
	}
	metadata := &e3ProgramCall{kind: ProgramE3ObjectRead, audit: E3Audit{Role: in.Role, AccountLabel: in.AccountLabel,
		AccountBindingRef: ref, ResourceType: in.Spec.ResourceType, FunctionRef: in.Spec.Ref, E3: E3Binding{JobRef: in.Binding.JobRef,
			GenerationRef: in.Binding.GenerationRef, InstanceRef: in.Binding.InstanceRef, Policy: in.Binding.Policy}},
		session: session, marker: bytes.Clone(marker), digestKey: bytes.Clone(in.DigestKey), timeout: in.Timeout,
		accounts: in.Accounts, runRef: in.Binding.RunRef, label: in.AccountLabel, accountRef: ref,
		dataPath: in.Spec.DataPath, statusPath: in.Spec.StatusPath, normalValue: in.Spec.NormalValue, objectID: in.Spec.ObjectID,
		ownerPath: in.Spec.OwnerPath, ownerOnlyFields: append([]string(nil), in.Spec.OwnerOnlyFields...), anonymous: anonymous,
		itemPath: in.Spec.ItemPath, itemIDField: in.Spec.ItemIDField}
	defer clear(metadata.marker)
	defer clear(metadata.digestKey)
	requestCtx, cancel := context.WithTimeout(ctx, in.Timeout)
	defer cancel()
	_, _, receipt, sendErr := call.doWithE3(requestCtx, request, PurposeE3ObjectRead, nil, metadata)
	return e.e3Result(ctx, requestCtx, call, receipt, sendErr, metadata)
}

// inspectObjectRead는 객체 조회 응답을 구조화 사실로 줄인다. 2xx가 아니면 비정상(거부 여부는 상태 코드로 E③가 가른다), JSON이
// 아니거나 해석하지 못한 2xx는 모름이다(공통 HTML 틀을 정상 데이터로 보지 않는다). 상태 칸이 선언됐으면 표식 조회와 같이 그 값으로
// 정상을 정한다. 정상 응답에서만 소유자 칸 값의 신원 digest와, 소유자 전용 칸이 모두 비지 않았을 때 그 값 전체의 digest·반사 여부를
// 남긴다. 값 원문은 남기지 않는다.
func (c *e3ProgramCall) inspectObjectRead(response *http.Response, body []byte) {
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
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var root any
	if decoder.Decode(&root) != nil || decoder.Decode(new(any)) != io.EOF {
		if c.audit.Normal == oracle.StateYes {
			c.audit.Normal = oracle.StateUnknown
		}
		return
	}
	if c.statusPath != "" && c.audit.Normal == oracle.StateYes {
		value, ok := e3JSONPath(root, c.statusPath)
		switch {
		case !ok:
			c.audit.Normal = oracle.StateUnknown
		case value != c.normalValue:
			c.audit.Normal = oracle.StateNo
		}
	}
	if c.audit.Normal != oracle.StateYes {
		// 거부·오류·모름 응답의 본문 값은 소유·데이터 근거로 쓰지 않는다.
		return
	}
	data := root
	if c.dataPath != "." {
		var ok bool
		if data, ok = e3JSONPath(root, c.dataPath); !ok {
			return
		}
	}
	// 2xx JSON 오류 봉투에도 소유자·데이터 칸이 섞여 있을 수 있다. 명시적인 오류 칸이 있으면 정상 객체 근거로 쓰지 않는다.
	if objectErrorEnvelope(root) || objectErrorEnvelope(data) {
		c.audit.Normal = oracle.StateNo
		return
	}
	if c.itemPath != "" {
		// 배열 응답(R1): 요청 ID와 원소 ID 칸이 같은 원소가 정확히 하나일 때만 그 원소를 객체로 본다. 0개·2개 이상이면 소유·데이터
		// 근거를 남기지 않는다(배열 순서나 다른 원소의 소유자를 근거로 쓰지 않는다).
		item, ok := selectObjectItem(data, c.itemPath, c.itemIDField, c.objectID)
		if !ok {
			return
		}
		data = item
		if objectErrorEnvelope(data) {
			c.audit.Normal = oracle.StateNo
			return
		}
	}
	if owner, ok := e3JSONPath(data, c.ownerPath); ok {
		// 신원 확인은 문자열과 JSON 숫자를 같은 텍스트로 digest한다. 소유자 칸도 정확히 같은 규칙을 쓴다.
		var subject string
		switch value := owner.(type) {
		case string:
			subject = value
		case json.Number:
			subject = string(value)
		}
		if subject != "" {
			h := hmac.New(sha256.New, c.digestKey)
			_, _ = h.Write([]byte(e3SubjectDigestTail))
			_, _ = h.Write([]byte(subject))
			c.audit.OwnerDigest = hex.EncodeToString(h.Sum(nil))
		}
	}
	values := make(map[string]any, len(c.ownerOnlyFields))
	reflected := false
	for _, field := range c.ownerOnlyFields {
		value, ok := e3JSONPath(data, field)
		if !ok || !nonEmptyJSON(value) {
			return
		}
		values[field] = value
		if objectIDReflected(value, c.objectID) {
			reflected = true
		}
	}
	canonical, err := json.Marshal(values)
	if err != nil {
		return
	}
	h := hmac.New(sha256.New, c.digestKey)
	_, _ = h.Write([]byte(e3ObjectDataDomain))
	_, _ = h.Write(canonical)
	c.audit.DataDigest = hex.EncodeToString(h.Sum(nil))
	c.audit.DataPresent = true
	c.audit.DataReflected = reflected
}

func objectErrorEnvelope(value any) bool {
	object, ok := value.(map[string]any)
	if !ok {
		return false
	}
	for _, field := range []string{"error", "errors"} {
		if v, present := object[field]; present && nonEmptyJSON(v) {
			return true
		}
	}
	return false
}

// objectIDReflected는 소유자 전용 칸이 요청 ID만 되돌린 경우를 배제한다. JSON 숫자 및 중첩 값에서도 같은 ID를 찾는다.
func objectIDReflected(value any, id string) bool {
	switch v := value.(type) {
	case string:
		return v == id
	case json.Number:
		return string(v) == id
	case []any:
		for _, item := range v {
			if objectIDReflected(item, id) {
				return true
			}
		}
	case map[string]any:
		for _, item := range v {
			if objectIDReflected(item, id) {
				return true
			}
		}
	}
	return false
}

// validObjectRequestPath는 객체 조회 경로 모양이다. 쿼리 ID면 고정 경로(=RawPath)와 쿼리 키 규칙, 경로 ID면 디코드한 정확 경로(Path)가
// 객체 규칙 경로이고 RawPath를 한 번 풀면 Path와 같으며 위험 인코딩(%2f·%5c·%2e·%25·%00)이 없어야 한다.
func validObjectRequestPath(s e3contract.ObjectSpec) bool {
	if s.IDQuery != "" {
		return s.RawPath == s.Path && validE3RulePath(s.Path, true, s.IDQuery)
	}
	if !validE3ObjectPath(s.Path) || len(s.RawPath) > 2048 {
		return false
	}
	lower := strings.ToLower(s.RawPath)
	for _, hazard := range encodedPathHazards {
		if strings.Contains(lower, hazard) {
			return false
		}
	}
	decoded, err := url.PathUnescape(s.RawPath)
	return err == nil && decoded == s.Path
}

// selectObjectItem은 데이터 위치의 배열에서 ID 칸이 요청 ID와 같은 원소를 정확히 하나 고른다. 원소 ID는 문자열·JSON 숫자만 본다.
func selectObjectItem(data any, itemPath, idField, id string) (any, bool) {
	list, ok := e3JSONPath(data, itemPath)
	if !ok {
		return nil, false
	}
	items, ok := list.([]any)
	if !ok {
		return nil, false
	}
	var found any
	count := 0
	for _, item := range items {
		value, ok := e3JSONPath(item, idField)
		if !ok {
			continue
		}
		var text string
		switch v := value.(type) {
		case string:
			text = v
		case json.Number:
			text = string(v)
		default:
			continue
		}
		if text == id {
			found = item
			count++
		}
	}
	return found, count == 1
}
