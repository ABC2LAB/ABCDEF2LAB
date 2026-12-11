package e2proxy

import (
	"net/http"
	"strings"
)

// SessionOrigin은 요청이 실은 세션의 출처 가운데 호스트가 E②에 알리는 값이다(Config.SentSessionOrigin,
// docs/contracts/session-origin-writes.md).
type SessionOrigin string

const (
	// SessionOriginNone은 호스트가 따로 알리는 출처가 없다는 뜻이다(세션 없음·등록 일반 계정 세션·모름).
	SessionOriginNone SessionOrigin = ""
	// SessionOriginUnregistered는 등록 계정이 아닌 아이디의 로그인(가입 포함)에서 대상이 준 세션 값을 실었다는 뜻이다.
	SessionOriginUnregistered SessionOrigin = "unregistered"
	// SessionOriginAdmin은 운영자가 관리자(admin)로 진술한 등록 계정의 세션(확인 전 포함)을 실었다는 뜻이다.
	SessionOriginAdmin SessionOrigin = "admin"
)

// writeSessionDenial은 모델 진단 쓰기 요청이 실은 세션의 출처로 막을 세부 사유다. 막지 않으면 빈 값이다. 쓰기는 등록 시험
// 계정 가운데 관리자가 아닌 계정의 세션이나 세션 없이만 보낸다(민준 D8, 2026-12-11). 대상에서 얻은 다른 자격·위조 토큰으로 대상
// 상태를 바꾸면 시험 계정 밖 사용자의 데이터를 바꿀 수 있고, 관리자 세션의 쓰기는 관리 기능 상태 변경이다.
//
// 자격 헤더(Authorization, 대상 자격 헤더)는 세션 없는 방문자가 싣지 않는 값이라, 등록 계정 세션으로 귀속되지도 확인을 기다리지도
// 않으면 등록 밖 자격으로 본다. 쿠키는 세션 없는 방문자도 받으므로(CSRF·화면 설정·로그인 전 세션) 호스트가 등록 밖 로그인
// 세션으로 알린 값만 막는다. sent는 실제로 보낼 헤더다(넘기기 규칙·보호 세션 주입 뒤).
func (e *Execution) writeSessionDenial(sent http.Header) Denial {
	if e.cfg.SentSessionOrigin != nil {
		switch e.cfg.SentSessionOrigin(sent) {
		case SessionOriginUnregistered:
			return DenialWriteUnregisteredSession
		case SessionOriginAdmin:
			return DenialWriteAdminSession
		}
	}
	credential := headerPresent(sent, "Authorization") ||
		e.cfg.TargetCredentialHeader != "" && headerPresent(sent, e.cfg.TargetCredentialHeader)
	if credential && !e.registeredSession(sent) {
		return DenialWriteUnregisteredSession
	}
	return ""
}

// registeredSession은 요청 세션이 등록 계정으로 귀속되거나 등록 계정 로그인의 확인을 기다리는지다.
func (e *Execution) registeredSession(sent http.Header) bool {
	if e.cfg.ResolveSentAccount != nil && e.cfg.ResolveSentAccount(sent) != "" {
		return true
	}
	return e.cfg.PendingSentAccount != nil && e.cfg.PendingSentAccount(sent) != nil
}

// writeMethod는 상태를 바꿀 수 있는 메서드인지다. 진단 흐름 경계(diagnosisflow)의 쓰기 메서드 기준과 같다.
func writeMethod(method string) bool {
	method = strings.ToUpper(method)
	return method != http.MethodGet && method != http.MethodHead && method != http.MethodOptions
}
