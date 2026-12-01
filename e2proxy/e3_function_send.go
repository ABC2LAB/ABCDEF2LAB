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
	"time"

	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/oracle"
)

// E3FunctionReadInput은 사용자 선택형 BFLA 후속 검토(D1)의 기능 조회 GET 하나다(계약 docs/contracts/selected-access-review.md §5).
// 관리자(privileged)·일반 사용자(unprivileged) 문맥은 그 계정의 현재 C14 세션 하나만 붙이고, 세션 없음(anonymous) 문맥은 아무
// 세션도 붙이지 않는다. 경로는 목적 규칙의 정확한 경로 하나이고 질의·본문이 없다.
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
		if rule.Purpose == PurposeE3FunctionRead && rule.PathPrefix == in.Spec.Path && rule.methods["GET"] {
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
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+in.Spec.Path, nil)
	if err != nil || e3contract.ContainsMarker([]byte(request.URL.String()), in.Marker) {
		return Event{}, ErrConfig
	}
	call, err := e.beginCall(ctx, 0, ProgramE3FunctionRead, "", false)
	if err != nil {
		return Event{}, err
	}
	metadata := &e3ProgramCall{kind: ProgramE3FunctionRead, audit: E3Audit{Role: in.Role, AccountLabel: in.AccountLabel,
		AccountBindingRef: ref, FunctionRef: in.Spec.Ref, E3: E3Binding{JobRef: in.Binding.JobRef,
			GenerationRef: in.Binding.GenerationRef, InstanceRef: in.Binding.InstanceRef, Policy: in.Binding.Policy}},
		session: session, marker: bytes.Clone(marker), digestKey: bytes.Clone(in.DigestKey), timeout: in.Timeout,
		accounts: in.Accounts, runRef: in.Binding.RunRef, label: in.AccountLabel, accountRef: ref,
		dataPath: in.Spec.DataPath, anonymous: anonymous}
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
	if !nonEmptyJSON(data) {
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
