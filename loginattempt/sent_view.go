package loginattempt

import (
	"crypto/sha256"
	"net/http"
)

// sentView는 요청이 실은 헤더를 세션 귀속 비교에만 쓰는 모양이다. 귀속 비교(SessionOf·AccountOf)는 모두 '어느 자리에 정확히
// 같은 값이 실렸는가'라서, 원문(rawSent) 대신 값 digest(SentDigest)로도 같은 답을 낸다. 늦은 귀속처럼 요청 뒤에 다시 물어야
// 하는 쪽은 자격 값 원문을 들지 않고 digest만 든다(#1230 이동찬 P1, 민준 2026-12-09).
type sentView interface {
	// headerHas는 http.Header.Values(name) 값 가운데 value와 정확히 같은 것이 있는지다(정규화한 이름 키만 본다).
	headerHas(name, value string) bool
	// anyNamedHas는 이름을 정규화하면 name인 모든 키의 값 가운데 value가 있는지다(정규화하지 않은 키도 본다).
	anyNamedHas(name, value string) bool
	// otherHeaderHas는 Cookie가 아닌 헤더 값 가운데 value와 정확히 같은 것이 있는지다.
	otherHeaderHas(value string) bool
	// cookieIs는 실은 쿠키 name의 값이 value인지다. 그 이름 쿠키가 없으면 빈 값으로 본다(requestCookies 맵 조회와 같다).
	// 같은 이름이 서로 다른 값으로 여러 번 실렸으면 어느 값과도 같지 않다고 본다(soleCookie).
	cookieIs(name, value string) bool
	// anyCookieIs는 실은 쿠키 값(같은 이름이 여러 번이면 그 값 전부) 가운데 value가 있는지다.
	anyCookieIs(value string) bool
}

// rawSent는 원문 헤더 그대로의 비교다(지금 요청을 바로 귀속할 때).
type rawSent struct {
	h       http.Header
	cookies map[string][]string
}

func newRawSent(h http.Header) rawSent { return rawSent{h: h, cookies: requestCookieValues(h)} }

func (r rawSent) headerHas(name, value string) bool {
	for _, v := range r.h.Values(name) {
		if v == value {
			return true
		}
	}
	return false
}

func (r rawSent) anyNamedHas(name, value string) bool {
	for key, values := range r.h {
		if http.CanonicalHeaderKey(key) != name {
			continue
		}
		for _, v := range values {
			if v == value {
				return true
			}
		}
	}
	return false
}

func (r rawSent) otherHeaderHas(value string) bool {
	for name, values := range r.h {
		if http.CanonicalHeaderKey(name) == "Cookie" {
			continue
		}
		for _, v := range values {
			if v == value {
				return true
			}
		}
	}
	return false
}

func (r rawSent) cookieIs(name, value string) bool {
	values, ok := r.cookies[name]
	if !ok {
		return value == ""
	}
	v, ok := soleCookie(values)
	return ok && v == value
}

func (r rawSent) anyCookieIs(value string) bool {
	for _, values := range r.cookies {
		for _, v := range values {
			if v == value {
				return true
			}
		}
	}
	return false
}

type sentDigestKey [sha256.Size]byte

func sentValueDigest(v string) sentDigestKey { return sha256.Sum256([]byte(v)) }

// SentDigest는 요청이 실은 헤더 값의 digest만 든 모양이다(값 원문은 들지 않는다). 헤더 이름은 정규화한다. Tracker.SessionOfDigest가
// 원문으로 물은 SessionOf와 같은 답을 낸다.
type SentDigest struct {
	// headers는 원래 키 그대로(Values 조회와 같게), named는 정규화한 이름으로 모은 값이다.
	headers      map[string]map[sentDigestKey]bool
	named        map[string]map[sentDigestKey]bool
	others       map[sentDigestKey]bool
	cookies      map[string]sentDigestKey
	cookieValues map[sentDigestKey]bool
	// ambiguous는 서로 다른 값으로 여러 번 실린 쿠키 이름이다(cookieIs가 어느 값과도 같지 않다고 본다).
	ambiguous map[string]bool
}

// DigestSent는 요청 헤더에서 SentDigest를 만든다.
func DigestSent(h http.Header) SentDigest {
	d := SentDigest{headers: map[string]map[sentDigestKey]bool{}, named: map[string]map[sentDigestKey]bool{}, others: map[sentDigestKey]bool{},
		cookies: map[string]sentDigestKey{}, cookieValues: map[sentDigestKey]bool{}, ambiguous: map[string]bool{}}
	for name, values := range h {
		canonical := http.CanonicalHeaderKey(name)
		set, named := d.headers[name], d.named[canonical]
		if set == nil {
			set = map[sentDigestKey]bool{}
			d.headers[name] = set
		}
		if named == nil {
			named = map[sentDigestKey]bool{}
			d.named[canonical] = named
		}
		for _, v := range values {
			key := sentValueDigest(v)
			set[key], named[key] = true, true
			if canonical != "Cookie" {
				d.others[key] = true
			}
		}
	}
	for name, values := range requestCookieValues(h) {
		for _, value := range values {
			d.cookieValues[sentValueDigest(value)] = true
		}
		value, ok := soleCookie(values)
		if !ok {
			d.ambiguous[name] = true
			continue
		}
		d.cookies[name] = sentValueDigest(value)
	}
	return d
}

func (d SentDigest) headerHas(name, value string) bool {
	return d.headers[http.CanonicalHeaderKey(name)][sentValueDigest(value)]
}

func (d SentDigest) anyNamedHas(name, value string) bool {
	return d.named[name][sentValueDigest(value)]
}

func (d SentDigest) otherHeaderHas(value string) bool { return d.others[sentValueDigest(value)] }

func (d SentDigest) cookieIs(name, value string) bool {
	if d.ambiguous[name] {
		return false
	}
	key, ok := d.cookies[name]
	if !ok {
		return value == ""
	}
	return key == sentValueDigest(value)
}

func (d SentDigest) anyCookieIs(value string) bool { return d.cookieValues[sentValueDigest(value)] }
