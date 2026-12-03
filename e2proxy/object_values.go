package e2proxy

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"mime"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"
)

// 계정별 값 기억(IDOR 근거, 사용자 결정 2026-12-03). 진단 Planner의 IDOR 목표 증명은 "같은 메서드·같은 경로를 두 계정이
// 요청"만으로는 받지 않는다 — 객체 ID 없는 경로(/dashboard·/me·목록)도 짝이 되기 때문이다(12/3 최종 체인 crAPI). 그래서 E②가
// 이 회차에 모델 요청이 주고받은 값마다 처음 나온 출처를 기억하고, B 계정 요청의 URL 경로 조각·질의 값에 A 계정 트래픽(A의
// 요청 본문, A가 받은 응답 본문)에서 처음 나온 값이 들어 있으면 그 관찰에 A의 계정 판을 싣는다(URLValueAccountRefs). 처음
// 출처만 보므로 A가 만든 객체가 나중에 B의 목록이나 세션 없는 목록에 나와도 A의 값이다. 세션 없는 트래픽·요청 URL에 처음 나온
// 값, B가 앞서 보낸 URL의 값, B가 A와 같은 요청에서 본 값(페이지 장식)은 세지 않는다.
//
// 값 원문은 어디에도 남기지 않는다: 회차 메모리에는 값의 SHA-256만 두고, 관찰에는 계정 판만 싣는다.
//
// 값과 URL digest는 요청 origin(scheme·host·port)에 묶는다(#1111 이동찬 P2). 승인 origin이 여럿이면 origin A의 /books/1과
// origin B의 /books/1은 다른 객체라 짝이 되지 않고, 한 origin 트래픽에 나온 값이 다른 origin 요청의 근거가 되지도 않는다.
const (
	// MaxObjectValueBytes는 기억하는 값 하나의 길이 상한(바이트)이다. 넘는 값은 객체 ID로 보지 않는다.
	MaxObjectValueBytes = 128
	// MaxObjectValues는 실행 하나가 기억하는 값 개수 상한이다. 다 차면 새 값은 기억하지 않는다(이미 기억한 값의 출처는 계속 더한다).
	MaxObjectValues = 65536
	// MaxObjectValuesPerMessage는 본문 하나에서 뽑는 값 개수 상한이다.
	MaxObjectValuesPerMessage = 4096
	// MaxObjectValueAccounts는 값 하나에 기억하는 계정 수 상한이다.
	MaxObjectValueAccounts = 8
	// MaxURLValueAccountRefs는 관찰 하나에 싣는 다른 계정 판 수 상한이다.
	MaxURLValueAccountRefs = 4
)

// objectValueRun은 본문에서 뽑는 낱말 모양이다(경로 조각·ID·이메일·UUID가 끊기지 않게 . _ @ - 를 넣는다).
var objectValueRun = regexp.MustCompile(`[A-Za-z0-9_.@-]+`)

type objectValueSources struct {
	// first는 값이 처음 나온 출처 계정 판이다. 비어 있으면 근거가 되지 않는 출처다: 세션 없는 트래픽(요청 본문·받은 응답·URL)
	// 이거나, 어느 계정이든 요청 URL에 처음 나온 값(경로 단어·이미 아는 ID). 출처는 처음 한 번만 정하고 바꾸지 않는다
	// (사용자 2026-12-03: A가 만든 객체가 나중에 B의 목록·세션 없는 목록에 나와도 A의 값이다).
	first string
	// firstPage는 first 계정이 값을 처음 본 요청(메서드·origin·경로·질의)의 키다.
	firstPage [sha256.Size]byte
	// samePage는 first가 아닌 계정 가운데 그 값을 firstPage와 같은 요청에서 본 계정이다. 모든 페이지에 붙는 메뉴 링크처럼
	// 계정마다 같은 페이지에 나오는 장식 낱말을 거른다(사용자 2026-12-03, NodeGoat /contributions 모양).
	samePage []string
	// requestedBy는 그 값을 요청 URL에 실은 계정이다. 그 계정이 앞서 보낸 URL의 값은 그 계정 요청의 근거에서 뺀다(정적 경로 단어 거르기).
	requestedBy []string
}

type objectValues struct {
	mu   sync.Mutex
	seen map[[sha256.Size]byte]*objectValueSources
}

// objectTraffic은 요청 하나가 주고받은 본문이다. 관찰 기록 뒤 바로 버린다.
type objectTraffic struct {
	request        []byte
	requestType    string
	response       []byte
	responseType   string
	responseUsable bool
	requestUsable  bool
	modelRequest   bool
	anonymous      bool
	accountRef     string
	// origin은 요청 URL의 정규화한 origin이다(requestOrigin). 값 기억과 판정을 이 origin 안으로 묶는다.
	origin string
	// page는 이 요청의 메서드·origin·경로·질의 키다(requestPageKey). 같은 페이지 장식을 거르는 데 쓴다.
	page          [sha256.Size]byte
	urlComponents []string
}

// crossAccountRefs는 URL 조각 가운데 다른 계정 트래픽(요청 본문·받은 응답)에서 처음 나온 값의 계정 판을 고른다. 아래는 뺀다.
//   - 처음 나온 곳이 세션 없는 트래픽이거나 요청 URL인 값.
//   - 이 요청을 보낸 계정 자신이 처음 출처인 값.
//   - 이 계정이 앞서 보낸 요청 URL에 실린 값.
//   - 이 계정이 처음 출처 계정과 같은 요청(firstPage)에서 이미 본 값(페이지 장식).
func (m *objectValues) crossAccountRefs(origin string, components []string, account string) []string {
	if account == "" || len(components) == 0 {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	refs := map[string]bool{}
	for _, c := range components {
		src := m.seen[objectValueKey(origin, c)]
		if src == nil || src.first == "" || src.first == account || containsString(src.requestedBy, account) || containsString(src.samePage, account) {
			continue
		}
		refs[src.first] = true
	}
	out := make([]string, 0, len(refs))
	for a := range refs {
		out = append(out, a)
	}
	sort.Strings(out)
	if len(out) > MaxURLValueAccountRefs {
		out = out[:MaxURLValueAccountRefs]
	}
	return out
}

// remember는 값이 나온 출처를 더한다. 처음 보는 값이면 출처를 정한다: 계정 요청의 본문·받은 응답이면 그 계정, 세션 없는
// 트래픽이거나 요청 URL이면 근거 아님. 이미 본 값이면 URL은 requestedBy에, 다른 계정이 처음 출처와 같은 요청에서 본 것은
// samePage에 더한다.
func (m *objectValues) remember(origin string, page [sha256.Size]byte, values []string, account string, anonymous, url bool) {
	if len(values) == 0 || account == "" && !anonymous {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.seen == nil {
		m.seen = map[[sha256.Size]byte]*objectValueSources{}
	}
	for _, v := range values {
		key := objectValueKey(origin, v)
		src := m.seen[key]
		if src == nil {
			if len(m.seen) >= MaxObjectValues {
				continue
			}
			src = &objectValueSources{}
			if !anonymous && !url {
				src.first, src.firstPage = account, page
			}
			m.seen[key] = src
		}
		switch {
		case anonymous:
		case url:
			if !containsString(src.requestedBy, account) && len(src.requestedBy) < MaxObjectValueAccounts {
				src.requestedBy = append(src.requestedBy, account)
			}
		case src.first != "" && account != src.first && page == src.firstPage && !containsString(src.samePage, account) && len(src.samePage) < MaxObjectValueAccounts:
			src.samePage = append(src.samePage, account)
		}
	}
}

// observe는 관찰 하나에 URL 값의 다른 계정 판을 싣고, 이 요청이 주고받은 값을 기억한다. URL 값은 이 요청의 값을 기억하기
// 전에 본다(같은 요청 안의 값은 '먼저 나온' 값이 아니다). URL을 본문보다 먼저 기억하므로, 요청 URL과 받은 응답에 같이 처음
// 나온 값(자기 링크)은 URL이 처음 출처다.
//
// 모델 로그인 시도(LoginAttempt)는 세지 않는다. 로그인 요청은 세션 없이 나가 세션 없는 트래픽으로 잡히는데, 그 본문에는 그 계정
// 아이디가 들어 있어 그 아이디가 늘 '세션 없는 값'이 되기 때문이다(아이디로 객체를 고르는 /users/{username} 모양을 못 셈).
func (m *objectValues) observe(obs *HTTPObservation, t objectTraffic) {
	if !t.modelRequest || !obs.ForwardAttempted || obs.LoginAttempt != nil {
		return
	}
	if obs.RequestURLDigest != "" {
		obs.URLValueAccountRefs = m.crossAccountRefs(t.origin, t.urlComponents, t.accountRef)
	}
	m.remember(t.origin, t.page, t.urlComponents, t.accountRef, t.anonymous, true)
	if t.requestUsable {
		m.remember(t.origin, t.page, objectValuesFrom(t.request, t.requestType), t.accountRef, t.anonymous, false)
	}
	if t.responseUsable {
		m.remember(t.origin, t.page, objectValuesFrom(t.response, t.responseType), t.accountRef, t.anonymous, false)
	}
}

// objectValueKey는 origin에 묶은 값의 키다(값 원문은 두지 않는다). 0 바이트로 나눠 origin·값 경계가 섞이지 않게 한다.
func objectValueKey(origin, value string) [sha256.Size]byte {
	return sha256.Sum256([]byte(origin + "\x00" + value))
}

// requestPageKey는 요청 하나의 메서드·origin·경로·질의 키다(계정과 상관없다). 값 원문은 두지 않는다.
func requestPageKey(method string, u *url.URL) [sha256.Size]byte {
	target := u.EscapedPath()
	if u.RawQuery != "" {
		target += "?" + u.RawQuery
	}
	return sha256.Sum256([]byte(method + " " + requestOrigin(u) + target))
}

// requestOrigin은 요청 URL의 정규화한 origin이다: 소문자 scheme·host, 포트는 늘 적는다(생략이면 scheme 기본 포트).
func requestOrigin(u *url.URL) string {
	scheme, host, port := strings.ToLower(u.Scheme), strings.ToLower(u.Hostname()), u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[scheme]
	}
	return scheme + "://" + net.JoinHostPort(host, port)
}

// urlObjectComponents는 URL 경로 조각(한 번 푼 값)과 질의 값이다. 질의 키는 객체가 아니라 뺀다.
func urlObjectComponents(u *url.URL) []string {
	var out []string
	for _, part := range strings.Split(u.EscapedPath(), "/") {
		if part == "" {
			continue
		}
		if decoded, err := url.PathUnescape(part); err == nil {
			part = decoded
		}
		out = appendObjectValue(out, part)
	}
	if q, err := url.ParseQuery(u.RawQuery); err == nil {
		for _, values := range q {
			for _, v := range values {
				out = appendObjectValue(out, v)
			}
		}
	}
	return out
}

func appendObjectValue(out []string, v string) []string {
	if v == "" || len(v) > MaxObjectValueBytes || !utf8.ValidString(v) {
		return out
	}
	return append(out, v)
}

// objectValuesFrom은 본문에서 값을 뽑는다. JSON은 키를 빼고 값만(문자열은 통째와 낱말, 수는 그 표기), 폼은 값만(통째와 낱말),
// 그 밖(HTML·글)은 낱말만 뽑는다. 겹치는 값은 한 번만 낸다.
func objectValuesFrom(body []byte, contentType string) []string {
	if len(body) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	add := func(v string) bool {
		if len(out) >= MaxObjectValuesPerMessage {
			return false
		}
		if v == "" || len(v) > MaxObjectValueBytes || !utf8.ValidString(v) || seen[v] {
			return true
		}
		seen[v] = true
		out = append(out, v)
		return true
	}
	addText := func(s string) bool {
		if !add(s) {
			return false
		}
		for _, run := range objectValueRun.FindAllString(s, -1) {
			if !add(run) {
				return false
			}
		}
		return true
	}
	mediaType, _, _ := mime.ParseMediaType(contentType)
	trimmed := bytes.TrimSpace(body)
	if json.Valid(trimmed) && len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[') {
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.UseNumber()
		var v any
		if dec.Decode(&v) == nil {
			walkJSONValues(v, addText)
			return out
		}
	}
	if strings.EqualFold(mediaType, "application/x-www-form-urlencoded") {
		if q, err := url.ParseQuery(string(body)); err == nil {
			for _, values := range q {
				for _, v := range values {
					if !addText(v) {
						return out
					}
				}
			}
			return out
		}
	}
	for _, run := range objectValueRun.FindAll(body, -1) {
		if !add(string(run)) {
			break
		}
	}
	return out
}

func walkJSONValues(v any, add func(string) bool) bool {
	switch x := v.(type) {
	case map[string]any:
		for _, child := range x {
			if !walkJSONValues(child, add) {
				return false
			}
		}
	case []any:
		for _, child := range x {
			if !walkJSONValues(child, add) {
				return false
			}
		}
	case string:
		return add(x)
	case json.Number:
		return add(x.String())
	}
	return true
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// requestURLDigest는 실제로 보낸 origin·경로·질의의 SHA-256이다(값 원문은 남기지 않는다). origin이 다르면 경로가 같아도 digest가
// 다르다. 우리 제어 비밀·E③ 표식이 든 URL은 비운다.
func (c *Call) requestURLDigest(u *url.URL) string {
	target := u.EscapedPath()
	if u.RawQuery != "" {
		target += "?" + u.RawQuery
	}
	if !strings.HasPrefix(target, "/") || !c.diagnosticPathUnprotected(u.EscapedPath()) || string(c.e.RedactRecord([]byte(u.RawQuery))) != u.RawQuery {
		return ""
	}
	sum := sha256.Sum256([]byte(requestOrigin(u) + target))
	return hex.EncodeToString(sum[:])
}

func responseContentType(resp *http.Response) string {
	if resp == nil {
		return ""
	}
	return resp.Header.Get("Content-Type")
}
