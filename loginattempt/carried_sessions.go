package loginattempt

import (
	"net/http"
	"sort"
)

// CarriedSessions는 요청 하나가 실은 대상 세션의 출처다(docs/contracts/session-origin-writes.md). E②가 모델 진단 쓰기
// 요청을 세션 출처로 거를 때 쓴다. 귀속 근거(SessionOf·AccountOf)를 바꾸지 않는다.
type CarriedSessions struct {
	// Accounts는 요청이 고유 세션 표지를 실은 등록 계정 라벨이다(정렬). SessionOf와 같은 기준이라 아직 확인되지 않은 로그인
	// 세션도 들고, 두 계정 이상이면 모두 든다.
	Accounts []string
	// Unregistered는 등록 계정이 아닌 아이디의 로그인(비밀번호 칸이 있는 가입 본문도 로그인으로 분류된다)에서 대상이 준
	// 세션 값을 실었다는 뜻이다.
	Unregistered bool
}

// CarriedSessionsOf는 요청 헤더가 실은 세션의 출처를 준다.
func (t *Tracker) CarriedSessionsOf(h http.Header) CarriedSessions {
	t.mu.Lock()
	defer t.mu.Unlock()
	sent := newRawSent(h)
	labels := t.carriedLabelsLocked(sent)
	out := CarriedSessions{Unregistered: t.carriesUnregisteredLocked(sent)}
	for label := range labels {
		out.Accounts = append(out.Accounts, label)
	}
	sort.Strings(out.Accounts)
	return out
}

// carriesUnregisteredLocked는 요청이 등록 밖 아이디 로그인에서 대상이 준 세션 값을 실었는지 본다. 보낸 뒤 실패하지 않은
// 시도(성공·미확인)만 본다.
//
// 쿠키는 그 시도의 세션 쿠키다. 응답이 Set-Cookie를 주면 그 값이고, 응답이 쿠키도 토큰도 주지 않았으면 그 로그인이 실어 보낸
// 쿠키다(세션 고정 대상은 로그인 뒤 그 값이 그 아이디의 세션이 된다). 공통 쿠키(sharedCookieLocked: 등록 계정 로그인도 받았거나
// 실은 값, 세션 없는 응답이 여러 번 준 값)는 뺀다. 등록 계정 A로 로그인한 쿠키 통을 실은 채 가입하면 그 가입 시도의 실어 보낸
// 쿠키는 A의 세션이라 A의 요청을 미등록 세션으로 보면 안 되기 때문이다.
//
// 토큰은 그 시도의 응답이 준 값이 어느 헤더 값이나 쿠키 값에 그대로 실렸는지 본다(미확인 로그인 귀속과 같은 자리). 등록 계정
// 로그인 응답도 준 값은 뺀다.
func (t *Tracker) carriesUnregisteredLocked(h sentView) bool {
	for _, a := range t.attempts {
		if !a.done || a.seeded || a.cand.AccountLabel != "" || a.row.Transport != TransportSent ||
			a.row.Outcome != OutcomeSucceeded && a.row.Outcome != OutcomeUnconfirmed {
			continue
		}
		for name, value := range a.cookies {
			// 이어 쓴 쿠키는 빈 값일 수 있다. cookieIs는 없는 쿠키를 빈 값으로 보므로 빈 값은 표지가 아니다.
			if value != "" && h.cookieIs(name, value) && !t.sharedCookieLocked(a, name, value) {
				return true
			}
		}
		for _, tk := range a.tokens {
			if t.registeredTokenLocked(tk.value) {
				continue
			}
			if h.otherHeaderHas(tk.value) || h.anyNamedHas("Authorization", "Bearer "+tk.value) ||
				h.anyNamedHas("Authorization", "Token "+tk.value) || h.anyCookieIs(tk.value) {
				return true
			}
		}
	}
	return false
}

// registeredTokenLocked는 등록 계정 로그인 응답이 준 토큰 값인지다.
func (t *Tracker) registeredTokenLocked(value string) bool {
	for _, b := range t.attempts {
		if b.seeded || b.cand.AccountLabel == "" {
			continue
		}
		for _, tk := range b.tokens {
			if tk.value == value {
				return true
			}
		}
	}
	return false
}

// RegisteredLogin은 이 계획이 등록 계정 하나의 아이디·등록 비밀번호를 그대로 실은 로그인이라는 뜻이다(Candidate.Pair). 세션
// 출처별 쓰기 권한은 이런 로그인만 쓰기 검사에서 뺀다. 등록 밖 아이디의 본문(가입·사용자 만들기·등록 밖 자격 로그인)은 비밀번호
// 칸이 있어 로그인으로 분류돼도 쓰기로 본다.
func (p Plan) RegisteredLogin() bool { return p.Login && p.attempt != nil && p.attempt.cand.Pair }
