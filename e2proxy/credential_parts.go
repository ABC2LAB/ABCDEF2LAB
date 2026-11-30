package e2proxy

import (
	"encoding/base64"
	"net/http"
	"strings"
)

// CredentialPartKind는 규칙 자격 헤더에서 꺼낸 값의 자리다. 모델 입력 보내기 전 검사(modelguard)가 자리마다 하한을 다르게
// 건다(2026-11-27 최민준 결정 (나): Bearer 등 인증 토큰 · Basic 비밀번호는 짧으면 시작 거부, Basic 아이디 · 쿠키 값은 짧으면
// 검사에서 뺌, 헤더 원문 전체는 늘 검사).
type CredentialPartKind string

const (
	// CredentialHeaderValue는 헤더 값 원문 전체다.
	CredentialHeaderValue CredentialPartKind = "header"
	// CredentialAuthToken은 Authorization의 방식 뒤 부분이다(Bearer 토큰, Basic이면 base64 덩어리).
	CredentialAuthToken CredentialPartKind = "auth_token"
	// CredentialBasicPair는 Basic을 푼 "아이디:비밀번호" 전체다.
	CredentialBasicPair CredentialPartKind = "basic_pair"
	// CredentialBasicUser는 Basic을 푼 아이디다.
	CredentialBasicUser CredentialPartKind = "basic_user"
	// CredentialBasicPassword는 Basic을 푼 비밀번호다.
	CredentialBasicPassword CredentialPartKind = "basic_password"
	// CredentialCookieValue는 Cookie 헤더의 쿠키 값 하나다(표준 해석 값과 '이름=값' 쪼갠 값).
	CredentialCookieValue CredentialPartKind = "cookie_value"
)

// CredentialPart는 규칙 자격 헤더에서 꺼낸 값 하나와 그 자리다. 값은 보호 값이라 로그 · 기록에 싣지 않는다.
type CredentialPart struct {
	Kind  CredentialPartKind
	Value []byte
}

func (CredentialPart) String() string   { return "e2proxy.CredentialPart[protected]" }
func (CredentialPart) GoString() string { return "e2proxy.CredentialPart[protected]" }

// RuleCredentialParts는 정책 규칙들의 자격 헤더에서 E②가 보호 값으로 보는 값을 자리와 함께 꺼낸다. E② 실행의 보호 값
// 목록(credentialValues)도 이 함수로 만들므로 두 목록의 값 집합이 같다. 빈 값은 뺀다.
func RuleCredentialParts(rules []Rule) []CredentialPart {
	var out []CredentialPart
	for _, r := range rules {
		out = append(out, CredentialHeaderParts(r.CredentialHeaders)...)
	}
	return out
}

// CredentialHeaderParts는 자격 헤더 하나 묶음에서 보호 값을 자리와 함께 꺼낸다(RuleCredentialParts).
func CredentialHeaderParts(headers http.Header) []CredentialPart {
	var out []CredentialPart
	add := func(kind CredentialPartKind, v string) {
		if v != "" {
			out = append(out, CredentialPart{Kind: kind, Value: []byte(v)})
		}
	}
	for k, vs := range headers {
		for _, v := range vs {
			add(CredentialHeaderValue, v)
			switch strings.ToLower(k) {
			case "authorization":
				fields := strings.Fields(v)
				if len(fields) >= 2 {
					add(CredentialAuthToken, strings.Join(fields[1:], " "))
					if strings.EqualFold(fields[0], "Basic") {
						if decoded, err := base64.StdEncoding.DecodeString(fields[1]); err == nil {
							add(CredentialBasicPair, string(decoded))
							parts := strings.SplitN(string(decoded), ":", 2)
							add(CredentialBasicUser, parts[0])
							if len(parts) == 2 {
								add(CredentialBasicPassword, parts[1])
							}
						}
					}
				}
			case "cookie":
				// Include the standard effective value (notably quoted cookies)
				// without changing the protected field sent to the target.
				request := &http.Request{Header: http.Header{"Cookie": {v}}}
				for _, cookie := range request.Cookies() {
					add(CredentialCookieValue, cookie.Value)
				}
				for _, p := range strings.Split(v, ";") {
					pair := strings.SplitN(strings.TrimSpace(p), "=", 2)
					if len(pair) == 2 {
						add(CredentialCookieValue, pair[1])
					}
				}
			}
		}
	}
	return out
}
