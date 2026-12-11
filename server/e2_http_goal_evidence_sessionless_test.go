package server

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/e2proxy"
)

func goalEvidenceWith(o e2proxy.HTTPObservation, f func(*e2proxy.HTTPObservation)) e2proxy.HTTPObservation {
	f(&o)
	return o
}

func goalEvidenceStatus(o e2proxy.HTTPObservation, code int) e2proxy.HTTPObservation {
	return goalEvidenceWith(o, func(o *e2proxy.HTTPObservation) { o.StatusCode = code })
}

// IDOR 목표의 세션 없는 대조(D9, 2026-12-11): 교차 계정 짝(둘 다 2xx)의 URL을 세션 없이 보내 막혀야 한다. 막힘은 401·403·3xx(304
// 제외), 또는 그 URL의 세션 응답이 200일 때 404다(확정 단계 learnedlogin.Contrasts와 같은 404 규칙). 같은 메서드·URL에 세션
// 없는 2xx가 하나라도 있으면 공개로 보고 뺀다. 세션 없는 요청은 인증 헤더가 없고(none) 계정 판이 없고 로그인이 아니며 보내서
// 응답을 끝까지 받은 것만이다.
func TestIDORSessionlessContrast(t *testing.T) {
	const book = "url-book-a"
	pair := []e2proxy.HTTPObservation{goalEvidenceObs("GET", book, "acct-a"), goalEvidenceObs("GET", book, "acct-b", "acct-a")}
	pair204 := []e2proxy.HTTPObservation{goalEvidenceStatus(goalEvidenceObs("GET", book, "acct-a"), http.StatusNoContent), goalEvidenceStatus(goalEvidenceObs("GET", book, "acct-b", "acct-a"), http.StatusNoContent)}
	anon := func(code int) e2proxy.HTTPObservation { return goalEvidenceAnon("GET", book, code) }
	for _, tc := range []struct {
		name string
		pair []e2proxy.HTTPObservation
		anon []e2proxy.HTTPObservation
		want bool
	}{
		{"401", pair, []e2proxy.HTTPObservation{anon(http.StatusUnauthorized)}, true},
		{"403", pair, []e2proxy.HTTPObservation{anon(http.StatusForbidden)}, true},
		{"NodeGoat shape: 302 to login", pair, []e2proxy.HTTPObservation{anon(http.StatusFound)}, true},
		{"301", pair, []e2proxy.HTTPObservation{anon(http.StatusMovedPermanently)}, true},
		{"307", pair, []e2proxy.HTTPObservation{anon(http.StatusTemporaryRedirect)}, true},
		{"304 is not a refusal", pair, []e2proxy.HTTPObservation{anon(http.StatusNotModified)}, false},
		{"404 while the session got 200", pair, []e2proxy.HTTPObservation{anon(http.StatusNotFound)}, true},
		{"404 while the session got 204", pair204, []e2proxy.HTTPObservation{anon(http.StatusNotFound)}, false},
		// 404 짝의 '세션 200'은 등록 계정으로 귀속된 요청만 센다. 인증 헤더는 실었지만 계정 판이 없는 200(직접 가입한 계정·위조
		// 토큰 등)은 시험 계정의 세션 응답이 아니다(감독 #1322 변이 G19).
		{"404 while only an unattributed session got 200", pair204, []e2proxy.HTTPObservation{anon(http.StatusNotFound),
			goalEvidenceWith(goalEvidenceObs("GET", book, ""), func(o *e2proxy.HTTPObservation) { o.RequestAuthContext = "authorization" })}, false},
		{"204 pair, 401", pair204, []e2proxy.HTTPObservation{anon(http.StatusUnauthorized)}, true},
		// 12/11 gemma4 VAmPI 모양: 세션 없이도 같은 200이면 공개 조회라 근거가 아니다.
		{"public: 200 with no session", pair, []e2proxy.HTTPObservation{anon(http.StatusOK)}, false},
		// 인증 없이 열리는 객체(#1193 anonymous_open)는 IDOR 목표 근거가 아니다. 다른 때 막혔어도 2xx가 하나라도 있으면 공개다.
		{"public: refused once and open once", pair, []e2proxy.HTTPObservation{anon(http.StatusUnauthorized), anon(http.StatusOK)}, false},
		{"public: 204 with no session", pair, []e2proxy.HTTPObservation{anon(http.StatusNoContent)}, false},
		{"400 is not a refusal", pair, []e2proxy.HTTPObservation{anon(http.StatusBadRequest)}, false},
		{"405 is not a refusal", pair, []e2proxy.HTTPObservation{anon(http.StatusMethodNotAllowed)}, false},
		{"429 is not a refusal", pair, []e2proxy.HTTPObservation{anon(http.StatusTooManyRequests)}, false},
		{"500 is not a refusal", pair, []e2proxy.HTTPObservation{anon(http.StatusInternalServerError)}, false},
		{"no session request", pair, nil, false},
		{"other URL refused", pair, []e2proxy.HTTPObservation{goalEvidenceAnon("GET", "url-book-b", http.StatusUnauthorized)}, false},
		{"other method refused", pair, []e2proxy.HTTPObservation{goalEvidenceAnon("HEAD", book, http.StatusUnauthorized)}, false},
		{"cookie sent", pair, []e2proxy.HTTPObservation{goalEvidenceWith(anon(http.StatusUnauthorized), func(o *e2proxy.HTTPObservation) { o.RequestAuthContext = "cookie" })}, false},
		{"auth context not recorded", pair, []e2proxy.HTTPObservation{goalEvidenceWith(anon(http.StatusUnauthorized), func(o *e2proxy.HTTPObservation) { o.RequestAuthContext = "" })}, false},
		{"unknown credential header", pair, []e2proxy.HTTPObservation{goalEvidenceWith(anon(http.StatusUnauthorized), func(o *e2proxy.HTTPObservation) { o.RequestAuthContext = "unknown" })}, false},
		{"target credential header", pair, []e2proxy.HTTPObservation{goalEvidenceWith(anon(http.StatusUnauthorized), func(o *e2proxy.HTTPObservation) { o.RequestAuthContext = "custom" })}, false},
		{"attributed to an account", pair, []e2proxy.HTTPObservation{goalEvidenceWith(anon(http.StatusUnauthorized), func(o *e2proxy.HTTPObservation) { o.RequestAccountRef = "acct-a" })}, false},
		{"login request", pair, []e2proxy.HTTPObservation{goalEvidenceWith(anon(http.StatusUnauthorized), func(o *e2proxy.HTTPObservation) {
			o.LoginAttempt = &e2proxy.LoginAttemptObservation{Outcome: "failed"}
		})}, false},
		{"not sent", pair, []e2proxy.HTTPObservation{goalEvidenceWith(anon(http.StatusUnauthorized), func(o *e2proxy.HTTPObservation) { o.ForwardAttempted = false })}, false},
		{"response cut", pair, []e2proxy.HTTPObservation{goalEvidenceWith(anon(http.StatusUnauthorized), func(o *e2proxy.HTTPObservation) { o.ResponseComplete = false })}, false},
		{"public 200 not sent does not hide a refusal", pair, []e2proxy.HTTPObservation{anon(http.StatusUnauthorized), goalEvidenceWith(anon(http.StatusOK), func(o *e2proxy.HTTPObservation) { o.ForwardAttempted = false })}, true},
		{"no cross-account pair", []e2proxy.HTTPObservation{goalEvidenceObs("GET", book, "acct-a"), goalEvidenceObs("GET", book, "acct-b")}, []e2proxy.HTTPObservation{anon(http.StatusUnauthorized)}, false},
	} {
		results := goalEvidenceResults(tc.pair, tc.anon)
		if got := idorSessionlessContrast(results); got != tc.want {
			t.Errorf("%s: got %v want %v", tc.name, got, tc.want)
		}
	}
	// 짝이 둘이면 하나의 URL만 막혀도 된다(회차 안에 하나, 목표·의도별로 묶지 않음).
	two := goalEvidenceResults(pair, []e2proxy.HTTPObservation{goalEvidenceObs("GET", "url-book-b", "acct-a", "acct-b"), goalEvidenceObs("GET", "url-book-b", "acct-b"),
		goalEvidenceAnon("GET", book, http.StatusOK), goalEvidenceAnon("GET", "url-book-b", http.StatusForbidden)})
	if !idorSessionlessContrast(two) {
		t.Fatal("public pair hid a refused pair")
	}
}

// 접근통제 목표의 대조(D9, 2026-12-11): admin이 아닌 시험 계정 세션으로 보내 2xx 또는 403을 받은 요청과 같은 메서드·URL을 세션
// 없이 보내 막혔어야 한다. 목표는 '시험함'이라 403도 받는다. 세션 요청의 401(세션이 안 받아들여짐)·404·3xx는 역할 시험이 아니다.
func TestAccessControlContrast(t *testing.T) {
	const fn = "url-users-admin"
	lacking := map[string]bool{"acct-a": true}
	member := func(code int) e2proxy.HTTPObservation {
		return goalEvidenceStatus(goalEvidenceObs("GET", fn, "acct-a"), code)
	}
	anon := func(code int) e2proxy.HTTPObservation { return goalEvidenceAnon("GET", fn, code) }
	for _, tc := range []struct {
		name string
		obs  []e2proxy.HTTPObservation
		want bool
	}{
		{"member 200, no session 401", []e2proxy.HTTPObservation{member(http.StatusOK), anon(http.StatusUnauthorized)}, true},
		{"member 403, no session 401", []e2proxy.HTTPObservation{member(http.StatusForbidden), anon(http.StatusUnauthorized)}, true},
		{"member 204, no session 403", []e2proxy.HTTPObservation{member(http.StatusNoContent), anon(http.StatusForbidden)}, true},
		{"member 200, no session 302", []e2proxy.HTTPObservation{member(http.StatusOK), anon(http.StatusFound)}, true},
		{"member 200, no session 404", []e2proxy.HTTPObservation{member(http.StatusOK), anon(http.StatusNotFound)}, true},
		{"member 204, no session 404", []e2proxy.HTTPObservation{member(http.StatusNoContent), anon(http.StatusNotFound)}, false},
		{"member 403, no session 404", []e2proxy.HTTPObservation{member(http.StatusForbidden), anon(http.StatusNotFound)}, false},
		// 12/11 gemma4 VAmPI #101·#103: 세션 있음·없음이 같은 200이면 공개 조회다.
		{"public: member 200, no session 200", []e2proxy.HTTPObservation{member(http.StatusOK), anon(http.StatusOK)}, false},
		{"public: refused once and open once", []e2proxy.HTTPObservation{member(http.StatusOK), anon(http.StatusUnauthorized), anon(http.StatusOK)}, false},
		{"member 401 is not a role test", []e2proxy.HTTPObservation{member(http.StatusUnauthorized), anon(http.StatusUnauthorized)}, false},
		{"member 404", []e2proxy.HTTPObservation{member(http.StatusNotFound), anon(http.StatusUnauthorized)}, false},
		{"member 302", []e2proxy.HTTPObservation{member(http.StatusFound), anon(http.StatusFound)}, false},
		{"member 405", []e2proxy.HTTPObservation{member(http.StatusMethodNotAllowed), anon(http.StatusUnauthorized)}, false},
		{"member 500", []e2proxy.HTTPObservation{member(http.StatusInternalServerError), anon(http.StatusUnauthorized)}, false},
		{"admin session only", []e2proxy.HTTPObservation{goalEvidenceObs("GET", fn, "acct-admin"), anon(http.StatusUnauthorized)}, false},
		{"unattributed session", []e2proxy.HTTPObservation{goalEvidenceObs("GET", fn, ""), anon(http.StatusUnauthorized)}, false},
		{"no session request", []e2proxy.HTTPObservation{member(http.StatusOK)}, false},
		{"no session on another URL", []e2proxy.HTTPObservation{member(http.StatusOK), goalEvidenceAnon("GET", "url-other", http.StatusUnauthorized)}, false},
		{"no session with another method", []e2proxy.HTTPObservation{member(http.StatusOK), goalEvidenceAnon("POST", fn, http.StatusUnauthorized)}, false},
		{"member login request", []e2proxy.HTTPObservation{goalEvidenceWith(member(http.StatusOK), func(o *e2proxy.HTTPObservation) {
			o.LoginAttempt = &e2proxy.LoginAttemptObservation{Account: "tester-a", Outcome: "succeeded"}
		}), anon(http.StatusUnauthorized)}, false},
		{"member not sent", []e2proxy.HTTPObservation{goalEvidenceWith(member(http.StatusOK), func(o *e2proxy.HTTPObservation) { o.ForwardAttempted = false }), anon(http.StatusUnauthorized)}, false},
		{"member response cut", []e2proxy.HTTPObservation{goalEvidenceWith(member(http.StatusOK), func(o *e2proxy.HTTPObservation) { o.ResponseComplete = false }), anon(http.StatusUnauthorized)}, false},
		{"member without URL digest", []e2proxy.HTTPObservation{goalEvidenceWith(member(http.StatusOK), func(o *e2proxy.HTTPObservation) { o.RequestURLDigest = "" }),
			goalEvidenceWith(anon(http.StatusUnauthorized), func(o *e2proxy.HTTPObservation) { o.RequestURLDigest = "" })}, false},
		{"no session with cookie", []e2proxy.HTTPObservation{member(http.StatusOK), goalEvidenceWith(anon(http.StatusUnauthorized), func(o *e2proxy.HTTPObservation) { o.RequestAuthContext = "cookie" })}, false},
	} {
		if got := accessControlContrast(goalEvidenceResults(tc.obs), lacking); got != tc.want {
			t.Errorf("%s: got %v want %v", tc.name, got, tc.want)
		}
	}
	if accessControlContrast(goalEvidenceResults([]e2proxy.HTTPObservation{member(http.StatusOK), anon(http.StatusUnauthorized)}), nil) {
		t.Fatal("accepted without a non-admin account")
	}
}

// 거절 문장은 세션 없는 대조 규칙(막힘 상태·공개 빼기)을 알린다. 모르면 모델이 같은 모양으로 거절을 되풀이한다.
func TestAuthorizationGoalRefusalsStateSessionlessRule(t *testing.T) {
	for name, text := range map[string]string{"idor": e2HTTPIDORGoalNoSessionless, "access control": e2HTTPAccessControlGoalNoContrast} {
		for _, want := range []string{"no Authorization, Cookie or other nonstandard header", "401 or 403, a redirect, or 404 while the session's response to that URL was 200", "answers 2xx with no session is public"} {
			if !strings.Contains(text, want) {
				t.Errorf("%s refusal misses %q: %q", name, want, text)
			}
		}
	}
	if !strings.Contains(e2HTTPAccessControlGoalNoContrast, "stated role is not admin") || !strings.Contains(e2HTTPAccessControlGoalNoContrast, "got 2xx or 403") {
		t.Errorf("access control refusal misses the session side: %q", e2HTTPAccessControlGoalNoContrast)
	}
	if strings.Contains(e2HTTPIDORGoalNoCrossAccount, "no session and refused") {
		t.Errorf("cross-account refusal mixes the session-less rule: %q", e2HTTPIDORGoalNoCrossAccount)
	}
}
