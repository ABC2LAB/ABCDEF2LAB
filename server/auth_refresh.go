package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// 새로고침해도 관리 화면 로그인을 잇는 갱신 쿠키(#29 C안, 2026-12-02).
//
// 관리 API는 지금처럼 Authorization: Bearer 만 받는다. 쿠키로 인증하는 API 경로가 없으므로 CSRF 구조는 그대로다.
// 접근 토큰은 화면 탭 메모리에만 있고, 새로고침한 화면은 HttpOnly 갱신 쿠키로 POST /api/auth/refresh 에서 접근 토큰을
// 다시 받는다. 화면 스크립트는 이 쿠키를 읽지 못하고, 쿠키는 갱신 경로에만 실린다(Path).
//
// 갱신 토큰은 접근 토큰과 다른 키(접근 서명 키에서 한 번 더 유도)로 서명한다. 원본 ARTEX 검증기(verifyJWT)는 Subject 를
// 보지 않으므로 키를 나눠야 갱신 토큰을 Bearer 로 넣어도 어느 API 검증기에서도 통과하지 않는다. 접근 서명 키가 비밀번호
// 해시에 묶여 있어 비밀번호를 바꾸면 갱신 토큰도 함께 무효가 된다.
const (
	// 쿠키 이름은 원본 ARTEX extractToken 이 읽는 artex_token 과 달라야 한다. 같으면 원본 경로가 쿠키 인증을 받아 CSRF 가 열린다.
	refreshCookieName = "abc2lab_refresh"
	refreshCookiePath = "/api/auth/refresh"
	refreshSubject    = "ABC2LAB-refresh"
	refreshKeyLabel   = "abc2lab-refresh-v1"
	// 갱신 토큰 수명은 지금 접근 토큰 수명과 같게 둔다. 로그인 뒤 이 시간이 지나면 다시 로그인한다(연장하지 않음).
	refreshTTL = jwtTTL

	authErrCrossSite = "같은 화면에서 보낸 요청만 받습니다"
)

// refreshSigningKey 는 갱신 토큰 서명 키다. 접근 서명 키(signingKey)와 겹치지 않게 이름표를 붙여 한 번 더 유도한다.
func (s *Server) refreshSigningKey(hash string) []byte {
	m := hmac.New(sha256.New, s.signingKey(hash))
	m.Write([]byte(refreshKeyLabel))
	return m.Sum(nil)
}

func signRefreshJWT(key []byte) (string, error) {
	now := time.Now()
	return jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.RegisteredClaims{
		Subject:   refreshSubject,
		ExpiresAt: jwt.NewNumericDate(now.Add(refreshTTL)),
		IssuedAt:  jwt.NewNumericDate(now),
	}).SignedString(key)
}

func verifyRefreshJWT(tok string, key []byte) bool {
	claims := &jwt.RegisteredClaims{}
	t, err := jwt.ParseWithClaims(tok, claims, func(*jwt.Token) (any, error) { return key, nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}), jwt.WithExpirationRequired())
	return err == nil && t.Valid && claims.Subject == refreshSubject
}

// requestIsHTTPS 는 Secure 속성을 붙일지 정한다. 기본 설치는 http://127.0.0.1:8787 이고 원격은 운영자 HTTPS 역방향 프록시를
// 거친다(deploy/product/README.md). X-Forwarded-Proto 를 꾸며도 쿠키가 더 엄격해질 뿐이다.
func requestIsHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	proto, _, _ := strings.Cut(r.Header.Get("X-Forwarded-Proto"), ",")
	return strings.EqualFold(strings.TrimSpace(proto), "https")
}

func refreshCookie(r *http.Request, value string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name:     refreshCookieName,
		Value:    value,
		Path:     refreshCookiePath,
		MaxAge:   maxAge,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   requestIsHTTPS(r),
	}
}

// setRefreshCookie 는 로그인(authLoginWithRefresh)·초기 설정·비밀번호 변경 응답에 갱신 쿠키를 심는다. hash 는 방금 확인하거나 저장한 비밀번호 해시다.
func (s *Server) setRefreshCookie(w http.ResponseWriter, r *http.Request, hash string) error {
	tok, err := signRefreshJWT(s.refreshSigningKey(hash))
	if err != nil {
		return err
	}
	http.SetCookie(w, refreshCookie(r, tok, int(refreshTTL/time.Second)))
	return nil
}

// authLoginWithRefresh 는 로그인 경로에 등록하는 핸들러다. authLogin 본문은 평가 추출기 형식 가드
// (scripts/eval/tests/test_runner_engine.py DTO_SHAPES)가 baseline 과 같은 로그인 계약으로 고정하므로 고치지 않고,
// 성공(200) 응답이 나가기 직전에 갱신 쿠키만 덧붙인다.
func (s *Server) authLoginWithRefresh(w http.ResponseWriter, r *http.Request) {
	s.authLogin(&loginRefreshWriter{ResponseWriter: w, s: s, r: r}, r)
}

// loginRefreshWriter 는 로그인 성공 응답 머리에 갱신 쿠키를 심는다. authLogin 은 성공 직전에 확인한 해시를
// setPassHash 로 캐시에 넣으므로 그 값으로 서명한다.
type loginRefreshWriter struct {
	http.ResponseWriter
	s           *Server
	r           *http.Request
	wroteHeader bool
}

func (lw *loginRefreshWriter) WriteHeader(code int) {
	if !lw.wroteHeader {
		lw.wroteHeader = true
		if code == http.StatusOK {
			lw.s.authMu.Lock()
			hash := lw.s.passHash
			lw.s.authMu.Unlock()
			// 쿠키를 못 심어도 로그인 자체는 성공이다. 새로고침 때 다시 로그인하게 될 뿐이라 기록만 남긴다.
			if hash == "" {
				log.Print(logT("[auth] 로그인 성공 뒤 비밀번호 해시가 비어 갱신 쿠키를 심지 않았습니다"))
			} else if err := lw.s.setRefreshCookie(lw.ResponseWriter, lw.r, hash); err != nil {
				log.Printf(logT("[auth] 로그인 갱신 쿠키를 만들지 못했습니다: %v"), err)
			}
		}
	}
	lw.ResponseWriter.WriteHeader(code)
}

func (lw *loginRefreshWriter) Write(b []byte) (int, error) {
	if !lw.wroteHeader {
		lw.WriteHeader(http.StatusOK)
	}
	return lw.ResponseWriter.Write(b)
}

func (lw *loginRefreshWriter) Unwrap() http.ResponseWriter { return lw.ResponseWriter }

func clearRefreshCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, refreshCookie(r, "", -1))
}

// sameOriginBrowserRequest 는 다른 출처에서 부른 갱신·로그아웃을 막는다. SameSite 는 포트를 가리지 않아 같은 호스트의 다른
// 포트 페이지도 쿠키를 실어 보낼 수 있으므로, 브라우저가 붙이는 Sec-Fetch-Site 로 같은 출처만 받는다. 값이 없으면(브라우저
// 밖 도구·옛 브라우저) 통과시킨다. 다른 출처는 CORS 가 없어 응답(접근 토큰)을 읽지도 못한다.
func sameOriginBrowserRequest(r *http.Request) bool {
	site := r.Header.Get("Sec-Fetch-Site")
	return site == "" || site == "same-origin"
}

// managementSessionPath 는 관리 서버가 실행 서비스 없이도 열어 두는 로그인 경로다(상태 · 로그인 · 갱신 · 로그아웃).
func managementSessionPath(p string) bool {
	switch p {
	case "/api/auth/status", "/api/auth/login", "/api/auth/refresh", "/api/auth/logout":
		return true
	}
	return false
}

// POST /api/auth/refresh — 갱신 쿠키로 새 접근 토큰을 준다. 비밀번호 해시는 매번 DB 에서 다시 읽는다(바뀌었으면 거절).
func (s *Server) authRefresh(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !sameOriginBrowserRequest(r) {
		writeErr(w, http.StatusForbidden, authErrCrossSite)
		return
	}
	c, err := r.Cookie(refreshCookieName)
	if err != nil || c.Value == "" {
		writeErr(w, http.StatusUnauthorized, authErrUnauthorized)
		return
	}
	hash, err := s.reloadPassHash()
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, authErrDataSourceUnavailable)
		return
	}
	if hash == "" || !verifyRefreshJWT(c.Value, s.refreshSigningKey(hash)) {
		clearRefreshCookie(w, r)
		writeErr(w, http.StatusUnauthorized, authErrTokenInvalid)
		return
	}
	tok, err := signJWT(s.signingKey(hash))
	if err != nil {
		log.Printf(logT("[auth] 갱신 쿠키로 접근 토큰을 만들지 못했습니다: %v"), err)
		writeErr(w, http.StatusInternalServerError, authErrTokenGen)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"token": tok})
}

// POST /api/auth/logout — 갱신 쿠키를 지운다. 접근 토큰은 화면이 메모리에서 버린다. 서버에 세션 목록이 없어 이미 나간
// 토큰을 철회하지는 않는다(모두 끊으려면 비밀번호를 바꾼다).
func (s *Server) authLogout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !sameOriginBrowserRequest(r) {
		writeErr(w, http.StatusForbidden, authErrCrossSite)
		return
	}
	clearRefreshCookie(w, r)
	w.WriteHeader(http.StatusNoContent)
}
